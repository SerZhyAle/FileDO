//go:build windows

package main

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"net"
	"os"
	"os/exec"
	"path/filepath"
	"strconv"
	"strings"
	"sync"
	"sync/atomic"
	"syscall"
	"time"

	"golang.org/x/sys/windows"

	"filedo/gateway"
	"filedo/statedir"
)

// The relay side of the resident gateway (FILEDO-1994). `filedo mcp` stays the
// server of its agent: it reads and answers every request itself, so paths,
// identity, safety checks, version tracking and cancel are those of a standalone
// server. Only two things go to the shared engine: a plain file or query command
// line runs in a shared worker, and a call of one remote computer uses the shared
// SSH connections. Whatever is in doubt stays here: switched off, no engine,
// another version, another elevation, a lost connection.

const (
	relayDialTimeout   = time.Second
	relayStartTimeout  = 5 * time.Second
	relayStartPoll     = 25 * time.Millisecond
	relayPingEvery     = 3 * time.Second
	relaySilence       = 20 * time.Second // an engine that answers no ping this long is gone
	relayWriteDeadline = 10 * time.Second
	relayRetryFirst    = 10 * time.Second
	relayRetryMax      = 5 * time.Minute
)

var (
	errGatewayLost    = errors.New("the shared FileDO engine was lost while the command ran: it may or may not have been done; check the result before repeating it")
	errGatewayNotSent = errors.New("the call did not reach the shared engine")
)

type gatewayRelay struct {
	s        *mcpServer
	pipePath string
	version  string
	launch   func() error // starts the engine; nil: never start one
	mutex    string       // the engine's mutex: while it exists, one is starting or running
	silence  time.Duration
	mode     string // "": gatewayModeRelay
	// anyVersion lets the status and stop verbs reach an engine of another
	// version: stopping it is how an update begins.
	anyVersion bool

	mu         sync.Mutex
	link       *relayLink
	connecting bool
	off        bool // never connect again
	retryAt    time.Time
	backoff    time.Duration
	seq        uint64
}

type relayLink struct {
	conn          net.Conn
	forwardRemote bool
	engine        gateway.HelloOKPayload
	down          chan struct{}
	once          sync.Once
	lastRead      atomic.Int64

	wmu sync.Mutex

	mu      sync.Mutex
	pending map[string]chan gateway.Frame
}

// newGatewayRelay returns nil when the gateway is switched off: the server then
// works alone, at no cost.
func newGatewayRelay(s *mcpServer, cfg gateway.Config) *gatewayRelay {
	if !cfg.Enabled {
		return nil
	}
	id, err := gateway.CurrentIdentity()
	if err != nil {
		return nil
	}
	stateDir := os.Getenv(statedir.EnvOverride)
	r := &gatewayRelay{s: s, version: version, silence: relaySilence,
		pipePath: gateway.PipePathFor(id.UserSID, id.SessionID, id.Elevated, stateDir),
		mutex:    gateway.MutexNameFor(id.UserSID, id.SessionID, id.Elevated, stateDir)}
	r.launch = func() error { return launchGatewayHost(s.exe) }
	return r
}

// start connects in the background, so the agent's first request never waits.
func (r *gatewayRelay) start() {
	r.s.setNoSpares(true)
	r.mu.Lock()
	r.connecting = true
	r.mu.Unlock()
	go r.connect()
}

func (r *gatewayRelay) connect() {
	link, err := r.dial()
	r.mu.Lock()
	defer r.mu.Unlock()
	r.connecting = false
	if err != nil {
		fmt.Fprintln(os.Stderr, "filedo mcp: working alone, without the shared engine:", err)
		// These do not mend by trying again.
		if errors.Is(err, gateway.ErrVersionMismatch) || errors.Is(err, gateway.ErrElevationMismatch) ||
			errors.Is(err, gateway.ErrWrongPipeOwner) || errors.Is(err, gateway.ErrProtocolMismatch) {
			r.off = true
		}
		r.retryLaterLocked()
		r.s.setNoSpares(false)
		return
	}
	if r.off {
		r.close1(link)
		return
	}
	r.link, r.backoff = link, 0
	r.s.setNoSpares(true)
	go r.read(link)
}

func (r *gatewayRelay) retryLaterLocked() {
	if r.backoff = max(r.backoff*2, relayRetryFirst); r.backoff > relayRetryMax {
		r.backoff = relayRetryMax
	}
	r.retryAt = time.Now().Add(r.backoff)
}

func (r *gatewayRelay) dial() (*relayLink, error) {
	opts, err := gateway.DefaultDialOptions()
	if err != nil {
		return nil, err
	}
	try := func() (net.Conn, error) {
		ctx, cancel := context.WithTimeout(context.Background(), relayDialTimeout)
		defer cancel()
		return gateway.DialPipe(ctx, r.pipePath, opts)
	}
	conn, err := try()
	if errors.Is(err, gateway.ErrNotRunning) && r.launch != nil {
		if !gatewayMutexExists(r.mutex) {
			if lerr := r.launch(); lerr != nil {
				return nil, lerr
			}
		}
		for deadline := time.Now().Add(relayStartTimeout); errors.Is(err, gateway.ErrNotRunning) && time.Now().Before(deadline); {
			time.Sleep(relayStartPoll)
			conn, err = try()
		}
	}
	if err != nil {
		return nil, err
	}
	link := &relayLink{conn: conn, down: make(chan struct{}), pending: map[string]chan gateway.Frame{}}
	if err := r.hello(link); err != nil {
		_ = conn.Close()
		return nil, err
	}
	return link, nil
}

// hello opens the session with the agent's environment and folder, and refuses
// an engine of another version or elevation.
func (r *gatewayRelay) hello(link *relayLink) error {
	_ = link.conn.SetDeadline(time.Now().Add(relayStartTimeout))
	defer func() { _ = link.conn.SetDeadline(time.Time{}) }()
	cwd, err := os.Getwd()
	if err != nil {
		return err
	}
	elevated := gateway.CurrentElevated()
	mode := r.mode
	if mode == "" {
		mode = gatewayModeRelay
	}
	if err := link.write(gateway.Frame{Type: gateway.TypeHello, ID: "hello", Hello: &gateway.HelloPayload{
		Version: r.version, Mode: mode, ClientPID: uint32(os.Getpid()), Elevated: elevated,
		Cwd: cwd, NoHistory: r.s.noHistory, Env: gatewayEnvMap(os.Environ())}}); err != nil {
		return err
	}
	f, err := gateway.NewFrameReader(&oneByteReader{link.conn}, gateway.ControlMaxFrameBytes).ReadFrame()
	if err != nil {
		return err
	}
	switch {
	case f.Type != gateway.TypeHelloOK || f.OK == nil:
		return gateway.ErrProtocolMismatch
	case !*f.OK || f.HelloOK == nil:
		return fmt.Errorf("the engine refused the connection: %s", f.Error)
	case f.HelloOK.Elevated != elevated:
		return gateway.ErrElevationMismatch
	case !r.anyVersion && f.HelloOK.Version != r.version:
		return fmt.Errorf("%w: engine %q, this server %q", gateway.ErrVersionMismatch, f.HelloOK.Version, r.version)
	}
	link.forwardRemote, link.engine = f.HelloOK.ForwardRemote, *f.HelloOK
	link.lastRead.Store(time.Now().UnixNano())
	return nil
}

// oneByteReader keeps the handshake reader from taking bytes of the frames that
// follow it.
type oneByteReader struct{ conn net.Conn }

func (o *oneByteReader) Read(p []byte) (int, error) {
	if len(p) > 1 {
		p = p[:1]
	}
	return o.conn.Read(p)
}

func (l *relayLink) write(f gateway.Frame) error {
	f.Protocol = gateway.ProtocolVersion
	data, err := gateway.EncodeFrame(f, gateway.DefaultMaxFrameBytes)
	if err != nil {
		return err
	}
	l.wmu.Lock()
	defer l.wmu.Unlock()
	_ = l.conn.SetWriteDeadline(time.Now().Add(relayWriteDeadline))
	_, err = l.conn.Write(data)
	return err
}

func (r *gatewayRelay) read(link *relayLink) {
	reader := gateway.NewFrameReader(link.conn, gateway.DefaultMaxFrameBytes)
	for {
		f, err := reader.ReadFrame()
		if err != nil {
			r.drop(link)
			return
		}
		link.lastRead.Store(time.Now().UnixNano())
		if f.Type == gateway.TypeShutdown && f.ID == "" {
			// Stopped on purpose (before an update): do not bring it back.
			r.mu.Lock()
			r.off = true
			r.mu.Unlock()
			continue
		}
		link.mu.Lock()
		ch := link.pending[f.ID]
		link.mu.Unlock()
		if ch != nil {
			select {
			case ch <- f:
			default:
			}
		}
	}
}

func (r *gatewayRelay) close1(link *relayLink) {
	link.once.Do(func() {
		_ = link.conn.Close()
		close(link.down)
	})
}

// drop gives up a connection: the server works alone until a new one stands.
func (r *gatewayRelay) drop(link *relayLink) {
	r.close1(link)
	r.mu.Lock()
	mine := r.link == link
	if mine {
		r.link = nil
		r.retryLaterLocked()
	}
	r.mu.Unlock()
	if mine {
		r.s.setNoSpares(false)
	}
}

// close ends the relay for good, with the server.
func (r *gatewayRelay) close() {
	r.mu.Lock()
	r.off = true
	link := r.link
	r.link = nil
	r.mu.Unlock()
	if link != nil {
		r.close1(link)
	}
}

// current is the standing connection, or nil; a lost engine is tried again in
// the background, never while a call waits.
func (r *gatewayRelay) current() *relayLink {
	r.mu.Lock()
	defer r.mu.Unlock()
	if r.link == nil && !r.off && !r.connecting && !time.Now().Before(r.retryAt) {
		r.connecting = true
		go r.connect()
	}
	return r.link
}

func (r *gatewayRelay) nextID() string {
	r.mu.Lock()
	defer r.mu.Unlock()
	r.seq++
	return strconv.FormatUint(r.seq, 10)
}

// exchange sends one call and waits for its answer. errGatewayNotSent: nothing
// ran. errGatewayLost: what ran is unknown. It never waits for a dead engine.
func (r *gatewayRelay) exchange(link *relayLink, f gateway.Frame, cancel <-chan struct{}) (gateway.Frame, error) {
	ch, pong := make(chan gateway.Frame, 1), make(chan gateway.Frame, 1)
	ping := "ping-" + f.ID
	link.mu.Lock()
	link.pending[f.ID], link.pending[ping] = ch, pong
	link.mu.Unlock()
	defer func() {
		link.mu.Lock()
		delete(link.pending, f.ID)
		delete(link.pending, ping)
		link.mu.Unlock()
	}()
	if err := link.write(f); err != nil {
		// A frame is one line, so a line cut short is never run.
		if !errors.Is(err, gateway.ErrFrameTooLarge) {
			r.drop(link)
		}
		return gateway.Frame{}, errGatewayNotSent
	}
	link.lastRead.Store(time.Now().UnixNano())
	ticker := time.NewTicker(min(relayPingEvery, r.silence/3))
	defer ticker.Stop()
	var giveUp <-chan time.Time
	for {
		select {
		case reply := <-ch:
			return reply, nil
		case <-link.down:
			select {
			case reply := <-ch:
				return reply, nil
			default:
				return gateway.Frame{}, errGatewayLost
			}
		case <-cancel:
			cancel = nil
			_ = link.write(gateway.Frame{Type: gateway.TypeCancel, ID: f.ID})
			giveUp = time.After(mcpKillAfter + mcpStopGrace)
		case <-giveUp:
			return gateway.Frame{}, errGatewayLost
		case <-ticker.C:
			if time.Since(time.Unix(0, link.lastRead.Load())) > r.silence {
				r.drop(link)
				continue
			}
			_ = link.write(gateway.Frame{Type: gateway.TypePing, ID: ping})
		}
	}
}

// gatewayIdentityVerbs act for whoever runs them, told by the parent processes:
// they run in the agent's own server.
var gatewayIdentityVerbs = []string{"agents", "devices", "lock", "session", "run", "job", "chain", "vd"}

var gatewaySharedVerbs = []string{"list", "sizes", "exists", "read-text", "info", "hash", "find-text", "compare",
	"query", "wait", "search", "copy", "move", "delete", "write-text", "replace-text", "mkdir", "archive"}

// The commands that change nothing: running one a second time is safe.
var gatewayRepeatableVerbs = []string{"list", "sizes", "exists", "read-text", "info", "hash", "find-text",
	"compare", "query", "wait", "search"}

func gatewayLineVerb(args []string, verbs []string) bool {
	rest := gatewayCommandWords(args)
	if len(rest) == 0 {
		return false
	}
	verb := strings.ToLower(rest[0])
	if contains(verbs, verb) {
		return true
	}
	// "<path> info" begins with the target.
	return len(rest) >= 2 && strings.EqualFold(rest[1], "info") && !contains(gatewayIdentityVerbs, verb)
}

// gatewayMayRun reports whether a command line gives the same result in a worker
// of the engine as in a child of this server.
func gatewayMayRun(args []string) bool {
	for _, a := range args {
		name, _, _ := strings.Cut(strings.ToLower(a), "=")
		switch name {
		case "--host", "--from-host", "--to-host", "--detach", "--background", "--message":
			return false
		}
	}
	return gatewayLineVerb(args, gatewaySharedVerbs)
}

// runChild runs a command line in a shared worker. handled false: nothing of it
// ran, or running it again is safe - the caller starts it itself.
func (r *gatewayRelay) runChild(args, extraEnv []string, cancel <-chan struct{}) (out []byte, code int, err error, handled bool) {
	if !gatewayMayRun(args) {
		return nil, 0, nil, false
	}
	link := r.current()
	if link == nil {
		return nil, 0, nil, false
	}
	cwd, err := os.Getwd()
	if err != nil {
		return nil, 0, nil, false
	}
	id := r.nextID()
	outFile := filepath.Join(r.s.stopDir, "gw-"+id+".out")
	defer func() { _ = os.Remove(outFile) }()
	lost := func() ([]byte, int, error, bool) {
		if gatewayLineVerb(args, gatewayRepeatableVerbs) {
			return nil, 0, nil, false
		}
		return nil, 0, errGatewayLost, true
	}
	reply, err := r.exchange(link, gateway.Frame{Type: gateway.TypeEngineCall, ID: id, EngineCall: &gateway.EngineCallPayload{
		Argv: args, WorkingDir: cwd, Env: gatewayEnvMap(extraEnv), StdoutFile: outFile}}, cancel)
	switch {
	case errors.Is(err, errGatewayNotSent):
		return nil, 0, nil, false
	case err != nil:
		return lost()
	case reply.OK != nil && *reply.OK && reply.EngineResult != nil:
		res := reply.EngineResult
		if res.StdoutFile == "" {
			return []byte(res.Stdout), res.ExitCode, nil, true
		}
		data, rerr := os.ReadFile(outFile)
		if rerr != nil {
			return lost()
		}
		return data, res.ExitCode, nil, true
	case reply.ErrorCode == gatewayNotStarted:
		return nil, 0, nil, false
	case reply.ErrorCode == gatewayCancelled:
		return nil, 0, errors.New(reply.Error), true
	}
	return lost()
}

// remoteCall makes one call of a remote computer on the shared SSH connections.
// handled false: the server uses its own connections.
func (r *gatewayRelay) remoteCall(ctx context.Context, host, tool string, args map[string]json.RawMessage, idempotent bool) (remoteMCPResult, error, bool) {
	none := remoteMCPResult{}
	link := r.current()
	if link == nil || !link.forwardRemote {
		return none, nil, false
	}
	id := r.nextID()
	resultFile := filepath.Join(r.s.stopDir, "gw-"+id+".remote")
	defer func() { _ = os.Remove(resultFile) }()
	payload, err := json.Marshal(gatewayRemoteRequest{Host: host, Tool: tool, Arguments: args,
		Idempotent: idempotent, ResultFile: resultFile})
	if err != nil {
		return none, nil, false
	}
	lost := func() (remoteMCPResult, error, bool) {
		if idempotent {
			return none, nil, false
		}
		return none, &remoteMCPError{Kind: remoteErrTransportDrop, Host: host, Tool: tool, Message: fmt.Sprintf(
			"the shared FileDO engine was lost while %q ran on %q: its state there is unknown", tool, host)}, true
	}
	reply, err := r.exchange(link, gateway.Frame{Type: gateway.TypeRemoteCall, ID: id, Payload: payload}, ctx.Done())
	if ctx.Err() != nil {
		return none, ctx.Err(), true
	}
	switch {
	case errors.Is(err, errGatewayNotSent):
		return none, nil, false
	case err != nil:
		return lost()
	case reply.OK == nil || !*reply.OK:
		if reply.ErrorCode == gatewayNotStarted {
			return none, nil, false
		}
		return lost()
	}
	var out gatewayRemoteReply
	if json.Unmarshal(reply.Payload, &out) != nil {
		return lost()
	}
	if out.ResultFile != "" {
		data, rerr := os.ReadFile(resultFile)
		out = gatewayRemoteReply{}
		if rerr != nil || json.Unmarshal(data, &out) != nil {
			return lost()
		}
	}
	if out.Error != nil {
		return none, out.Error.asError(), true
	}
	if out.Result == nil {
		return lost()
	}
	if string(out.Result.StructuredContent) == "null" {
		out.Result.StructuredContent = nil
	}
	return *out.Result, nil, true
}

// remoteCallTool is the one way a call of a single remote computer is made.
func (s *mcpServer) remoteCallTool(ctx context.Context, pool *remoteMCPPool, host, tool string, args map[string]json.RawMessage, idempotent bool) (remoteMCPResult, error) {
	if s.relay != nil {
		if res, err, handled := s.relay.remoteCall(ctx, host, tool, args, idempotent); handled {
			return res, err
		}
	}
	return pool.callTool(ctx, host, tool, args, idempotent)
}

func gatewayMutexExists(name string) bool {
	ptr, err := windows.UTF16PtrFromString(name)
	if err != nil {
		return false
	}
	h, err := windows.OpenMutex(windows.SYNCHRONIZE, false, ptr)
	if err != nil {
		return false
	}
	_ = windows.CloseHandle(h)
	return true
}

// launchGatewayHost starts the engine hidden and detached, with a clean
// environment of the user: no agent's variables become the engine's.
func launchGatewayHost(exe string) error {
	var env []string
	var token windows.Token
	if windows.OpenProcessToken(windows.CurrentProcess(), windows.TOKEN_QUERY|windows.TOKEN_DUPLICATE, &token) == nil {
		env, _ = token.Environ(false)
		_ = token.Close()
	}
	if len(env) == 0 {
		return errors.New("the user's environment cannot be read")
	}
	if dir := os.Getenv(statedir.EnvOverride); dir != "" {
		env = mergeChildEnv(env, []string{statedir.EnvOverride + "=" + dir})
	}
	var err error
	for _, breakaway := range []uint32{windows.CREATE_BREAKAWAY_FROM_JOB, 0} {
		cmd := exec.Command(exe, gatewayWord, gatewayHostWord)
		cmd.Env = env
		cmd.Dir = os.Getenv("SystemRoot")
		cmd.SysProcAttr = &syscall.SysProcAttr{CreationFlags: windows.CREATE_NO_WINDOW |
			windows.CREATE_NEW_PROCESS_GROUP | windows.CREATE_UNICODE_ENVIRONMENT | breakaway}
		if err = cmd.Start(); err == nil {
			return cmd.Process.Release()
		}
		if !errors.Is(err, windows.ERROR_ACCESS_DENIED) {
			break
		}
	}
	return fmt.Errorf("start the shared engine: %w", err)
}
