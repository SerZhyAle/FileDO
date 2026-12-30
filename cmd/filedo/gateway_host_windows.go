//go:build windows

package main

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"net"
	"os"
	"os/signal"
	"sort"
	"strconv"
	"strings"
	"sync"
	"syscall"
	"time"
	"unicode/utf8"

	"filedo/gateway"
	"filedo/sessionhost"
	"filedo/statedir"
)

// The resident gateway (FILEDO-1993, parent FILEDO-1925): one process per user,
// terminal session and elevation level that holds what many agent servers would
// otherwise each hold for themselves - the pre-started workers, the SSH
// connections - and the session host.
//
// It never reads an agent's tool call. The agent's own server resolves paths,
// identity and safety as a standalone server does, and sends a finished command
// line, its environment and its folder; the worker gets that environment and
// folder in place of the host's. So nothing of one agent is seen by another.

const (
	gatewayWord     = "gateway"
	gatewayHostWord = "_host"

	gatewayModeRelay   = gateway.ModeRelay
	gatewayModeEngine  = gateway.ModeEngine
	gatewayModeControl = gateway.ModeControl
	gatewayModeThin    = gateway.ModeThin

	// Error codes of a result frame. After gatewayNotStarted nothing has run.
	gatewayNotStarted      = "not_started"
	gatewayInternal        = "internal"
	gatewayCancelled       = "cancelled"
	gatewayVersionMismatch = "version_mismatch"

	gatewayHelloDeadline = 5 * time.Second
	gatewayWriteDeadline = 30 * time.Second
	gatewayInlineLimit   = 1 << 20
	gatewayBudgetEvery   = 5 * time.Second
	gatewayIdlePoll      = 200 * time.Millisecond
	gatewaySessionRetry  = 15 * time.Second
)

type gatewayHostOptions struct {
	Config    gateway.Config
	Version   string
	PipePath  string
	MutexName string
	Exe       string
	// SessionHost, when set, is hosted in this process; its own idle shutdown
	// must be off, since the gateway decides when the process ends.
	SessionHost  *sessionhost.Host
	SessionRetry time.Duration
	// Idle: 0 takes the configured idle shutdown, below 0 never ends for idleness.
	Idle             time.Duration
	ApplyMemoryLimit bool
	BeforeRun        func(argv []string)                                                        // test seam
	OnWorker         func(argv []string, p *os.Process)                                         // test seam
	ThinRunner       func(ctx context.Context, argv []string, dir string) (machineAnswer, bool) // test seam
	OnReady          func()
}

type gatewayHost struct {
	opts          gatewayHostOptions
	id            gateway.Identity
	env           []string // the host's own environment
	localEnvKey   string
	remoteEnvOnce sync.Once
	remoteEnvKey  string
	started       time.Time
	pool          *mcpServer // the shared workers
	budget  *gateway.BudgetController
	slots   chan struct{}
	cancel  context.CancelFunc

	calls sync.WaitGroup

	mu           sync.Mutex
	conns        map[*gatewayConn]bool
	activeOps    int
	lastActivity time.Time
	stopping     bool // the gateway part; the session host may live on
	stopListen   context.CancelFunc
	remote       *remoteMCPPool
	warm, cold   uint64
}

type gatewayConn struct {
	conn      net.Conn
	mode      string
	env       []string
	cwd       string
	noHistory bool
	ctx       context.Context
	cancel    context.CancelFunc

	wmu sync.Mutex

	mu    sync.Mutex
	calls map[string]context.CancelFunc
}

func newGatewayHost(opts gatewayHostOptions) (*gatewayHost, error) {
	id, err := gateway.CurrentIdentity()
	if err != nil {
		return nil, err
	}
	stateDir := os.Getenv(statedir.EnvOverride)
	if opts.PipePath == "" {
		opts.PipePath = gateway.PipePathFor(id.UserSID, id.SessionID, id.Elevated, stateDir)
	}
	if opts.MutexName == "" {
		opts.MutexName = gateway.MutexNameFor(id.UserSID, id.SessionID, id.Elevated, stateDir)
	}
	if opts.Version == "" {
		opts.Version = version
	}
	if opts.Exe == "" {
		if opts.Exe, err = os.Executable(); err != nil {
			return nil, err
		}
	}
	if opts.Idle == 0 {
		if opts.Idle = opts.Config.IdleShutdown(); opts.Idle == 0 {
			opts.Idle = -1
		}
	}
	if opts.SessionRetry <= 0 {
		opts.SessionRetry = gatewaySessionRetry
	}
	calls := opts.Config.MaxConcurrentCalls
	if calls <= 0 {
		calls = gateway.DefaultMaxConcurrentCalls
	}
	hostEnv := os.Environ()
	return &gatewayHost{
		opts:        opts,
		id:          id,
		env:         hostEnv,
		localEnvKey: gatewayLocalEnvKey(hostEnv),
		slots:       make(chan struct{}, calls),
		conns:       map[*gatewayConn]bool{},
	}, nil
}

// hostRemoteEnvKey lazily computes and caches the host's remote-tool env key.
func (h *gatewayHost) hostRemoteEnvKey() string {
	h.remoteEnvOnce.Do(func() {
		h.remoteEnvKey = gatewayRemoteEnvKey(h.env)
	})
	return h.remoteEnvKey
}

// Run serves until ctx ends, a shutdown is asked for or the process is idle. It
// returns gateway.ErrAlreadyRunning when another gateway owns the name.
func (h *gatewayHost) Run(ctx context.Context) error {
	mtx, err := gateway.AcquireMutex(h.opts.MutexName)
	if err != nil {
		return err
	}
	release := sync.OnceFunc(func() { _ = mtx.Release() })
	defer release()
	l, err := gateway.ListenPipe(h.opts.PipePath, h.id.UserSID)
	if err != nil {
		return fmt.Errorf("listen gateway pipe %s: %w", h.opts.PipePath, err)
	}
	ctx, cancel := context.WithCancel(ctx)
	defer cancel()
	listenCtx, stopListen := context.WithCancel(ctx)
	defer stopListen()

	h.started = time.Now()
	h.pool = &mcpServer{exe: h.opts.Exe, spareTarget: h.opts.Config.MaxIdleSpares,
		spares:    make(chan *mcpSpare, max(h.opts.Config.MaxIdleSpares, 0)),
		restAfter: mcpRestAfter, emptyAfter: mcpEmptyAfter, gc: startSessionGC(sessionGCIdleAfter)}
	defer h.pool.gc.stop()
	h.pool.startSpares()
	h.budget = gateway.NewBudgetController(gateway.BudgetOptions{
		BudgetMB: h.opts.Config.MemoryBudgetMB, ApplyMemoryLimit: h.opts.ApplyMemoryLimit})
	defer h.budget.Close()
	h.budget.RegisterTrimmer("workers", 1, h.trimWorkers)
	h.budget.RegisterTrimmer("ssh", 2, h.trimRemote)
	budgetDone := h.budget.Start(ctx, gatewayBudgetEvery)

	h.mu.Lock()
	h.cancel, h.stopListen, h.lastActivity = cancel, stopListen, time.Now()
	h.mu.Unlock()

	var background sync.WaitGroup
	if h.opts.SessionHost != nil {
		background.Add(1)
		go func() {
			defer background.Done()
			h.runSessionHost(ctx)
		}()
	}
	background.Add(1)
	go func() {
		defer background.Done()
		h.watchIdle(ctx)
	}()
	if h.opts.OnReady != nil {
		h.opts.OnReady()
	}

	var serveErr error
	for {
		conn, err := gateway.AcceptWithContext(listenCtx, l)
		if err != nil {
			if listenCtx.Err() == nil {
				serveErr = fmt.Errorf("accept gateway pipe: %w", err)
				cancel()
			}
			break
		}
		go h.serveConn(conn)
	}
	_ = l.Close()
	h.stopGateway()
	release() // a new gateway may start while sessions still run here
	<-ctx.Done()
	background.Wait()
	<-budgetDone
	return serveErr
}

// runSessionHost holds the session host in this process. Another process may
// hold its name; then this one takes over when that one has left.
func (h *gatewayHost) runSessionHost(ctx context.Context) {
	for ctx.Err() == nil {
		err := h.opts.SessionHost.Run(ctx)
		if ctx.Err() != nil {
			return
		}
		if err != nil && !errors.Is(err, sessionhost.ErrHostAlreadyRunning) {
			fmt.Fprintln(os.Stderr, "gateway host: session host:", err)
		}
		select {
		case <-ctx.Done():
		case <-time.After(h.opts.SessionRetry):
		}
	}
}

func (h *gatewayHost) activeSessions() int {
	if h.opts.SessionHost == nil {
		return 0
	}
	return h.opts.SessionHost.ActiveSessionCount()
}

func (h *gatewayHost) agentCount() int {
	h.mu.Lock()
	defer h.mu.Unlock()
	n := 0
	for c := range h.conns {
		if c.mode == gatewayModeRelay {
			n++
		}
	}
	return n
}

// watchIdle ends the process when no agent, call or session has been there for
// the idle time, and at once after a shutdown when the last session has ended.
func (h *gatewayHost) watchIdle(ctx context.Context) {
	poll := gatewayIdlePoll
	if h.opts.Idle > 0 && h.opts.Idle/4 < poll {
		poll = max(h.opts.Idle/4, 10*time.Millisecond)
	}
	ticker := time.NewTicker(poll)
	defer ticker.Stop()
	for {
		select {
		case <-ctx.Done():
			return
		case <-ticker.C:
		}
		sessions, agents := h.activeSessions(), h.agentCount()
		h.mu.Lock()
		busy := agents > 0 || h.activeOps > 0 || sessions > 0
		if busy {
			h.lastActivity = time.Now()
		}
		done := (h.stopping && sessions == 0 && h.activeOps == 0) ||
			(h.opts.Idle > 0 && !busy && time.Since(h.lastActivity) >= h.opts.Idle)
		cancel := h.cancel
		h.mu.Unlock()
		if done {
			cancel()
			return
		}
	}
}

// stopGateway ends the gateway part: no new call starts, running ones get the
// same grace a standalone server gives, then every connection is closed.
func (h *gatewayHost) stopGateway() {
	h.mu.Lock()
	h.stopping = true
	conns := make([]*gatewayConn, 0, len(h.conns))
	for c := range h.conns {
		conns = append(conns, c)
	}
	h.mu.Unlock()
	for _, c := range conns {
		if c.mode == gatewayModeRelay {
			_ = c.send(gateway.Frame{Type: gateway.TypeShutdown, Shutdown: &gateway.ShutdownPayload{Stopping: true}})
		}
	}
	done := make(chan struct{})
	go func() {
		h.calls.Wait()
		close(done)
	}()
	select {
	case <-done:
	case <-time.After(mcpStopGrace):
		for _, c := range conns {
			c.cancel()
		}
		select {
		case <-done:
		case <-time.After(mcpKillAfter + mcpStopGrace):
		}
	}
	for _, c := range conns {
		_ = c.conn.Close()
	}
	h.pool.mu.Lock()
	h.pool.stopping = true
	h.pool.want = 0
	h.pool.stopIdleTimer()
	h.pool.trimSpares()
	h.pool.mu.Unlock()
	h.mu.Lock()
	remote := h.remote
	h.remote = nil
	h.mu.Unlock()
	if remote != nil {
		_ = remote.Close()
	}
}

func (h *gatewayHost) trimWorkers(level gateway.PressureLevel) (int, error) {
	h.pool.mu.Lock()
	defer h.pool.mu.Unlock()
	before := len(h.pool.spares)
	if level == gateway.PressureHigh {
		h.pool.want = 0
	} else {
		h.pool.want = min(1, h.pool.want)
	}
	h.pool.trimSpares()
	return before - len(h.pool.spares), nil
}

func (h *gatewayHost) trimRemote(level gateway.PressureLevel) (int, error) {
	h.mu.Lock()
	remote := h.remote
	h.mu.Unlock()
	if remote == nil {
		return 0, nil
	}
	return remote.TrimForPressure(level)
}

func (h *gatewayHost) remotePool() (*remoteMCPPool, error) {
	h.mu.Lock()
	defer h.mu.Unlock()
	if h.stopping {
		return nil, errors.New("the gateway is stopping")
	}
	if h.remote == nil {
		h.remote = newRemoteMCPPool(remoteMCPPoolOptions{})
	}
	return h.remote, nil
}

func (c *gatewayConn) send(f gateway.Frame) error {
	f.Protocol = gateway.ProtocolVersion
	data, err := gateway.EncodeFrame(f, gateway.DefaultMaxFrameBytes)
	if err != nil {
		return err
	}
	c.wmu.Lock()
	defer c.wmu.Unlock()
	_ = c.conn.SetWriteDeadline(time.Now().Add(gatewayWriteDeadline))
	if _, err := c.conn.Write(data); err != nil {
		_ = c.conn.Close()
		return err
	}
	return nil
}

func (c *gatewayConn) sendError(resultType, id, code, message string) {
	_ = c.send(gateway.Frame{Type: resultType, ID: id, OK: gateway.BoolPtr(false), ErrorCode: code, Error: message})
}

func (c *gatewayConn) cancelCall(id string) {
	c.mu.Lock()
	cancel := c.calls[id]
	c.mu.Unlock()
	if cancel != nil {
		cancel()
	}
}

func (h *gatewayHost) serveConn(conn net.Conn) {
	defer conn.Close()
	defer func() {
		if r := recover(); r != nil {
			fmt.Fprintf(os.Stderr, "gateway host: connection: %v\n", r)
		}
	}()
	reader := gateway.NewFrameReader(conn, gateway.DefaultMaxFrameBytes)
	_ = conn.SetReadDeadline(time.Now().Add(gatewayHelloDeadline))
	first, err := reader.ReadFrame()
	if err != nil || first.Type != gateway.TypeHello {
		return
	}
	_ = conn.SetReadDeadline(time.Time{})

	c := &gatewayConn{conn: conn, mode: first.Hello.Mode, cwd: first.Hello.Cwd,
		noHistory: first.Hello.NoHistory,
		env:       gatewayEnvList(first.Hello.Env), calls: map[string]context.CancelFunc{}}
	// Windows permits impersonation only after a read from the client.
	if err := gateway.VerifyPipeClient(conn, h.id.SID, h.id.SessionID, h.id.Elevated); err != nil {
		c.sendError(gateway.TypeHelloOK, first.ID, "unauthorized", "client verification failed")
		return
	}
	if c.mode == gatewayModeThin {
		if first.Hello.Elevated != h.id.Elevated {
			c.sendError(gateway.TypeHelloOK, first.ID, "unauthorized", "elevation mismatch")
			return
		}
		if first.Hello.Version == "" || first.Hello.Version != h.opts.Version {
			c.sendError(gateway.TypeHelloOK, first.ID, gatewayVersionMismatch,
				fmt.Sprintf("version mismatch: client %q != server %q", first.Hello.Version, h.opts.Version))
			return
		}
	}
	c.ctx, c.cancel = context.WithCancel(context.Background())
	defer c.cancel() // a client that left takes its calls with it

	h.mu.Lock()
	if h.stopping {
		h.mu.Unlock()
		c.sendError(gateway.TypeHelloOK, first.ID, gatewayNotStarted, "the gateway is stopping")
		return
	}
	h.conns[c] = true
	h.lastActivity = time.Now()
	h.mu.Unlock()
	defer func() {
		h.mu.Lock()
		delete(h.conns, c)
		h.lastActivity = time.Now()
		h.mu.Unlock()
	}()

	forwardRemote := false
	if c.mode != gatewayModeThin {
		forwardRemote = gatewayRemoteEnvKey(c.env) == h.hostRemoteEnvKey()
	}
	if c.send(gateway.Frame{Type: gateway.TypeHelloOK, ID: first.ID, OK: gateway.BoolPtr(true), HelloOK: &gateway.HelloOKPayload{
		Version: h.opts.Version, ServerPID: uint32(os.Getpid()), Elevated: h.id.Elevated,
		UnifiedSessionHost: h.unified(),
		ForwardRemote:      forwardRemote,
	}}) != nil {
		return
	}
	// Another version is served status and stop only: an update begins by
	// stopping the engine of the version before.
	if first.Hello.Version != h.opts.Version && c.mode != gatewayModeControl {
		return
	}
	for {
		f, err := reader.ReadFrame()
		if err != nil {
			return
		}
		h.pool.gc.noteActivity()
		switch f.Type {
		case gateway.TypePing:
			_ = c.send(gateway.Frame{Type: gateway.TypePong, ID: f.ID})
		case gateway.TypeCancel:
			c.cancelCall(f.ID)
		case gateway.TypeEngineCall:
			h.dispatch(c, f, gateway.TypeEngineResult, h.runEngineCall)
		case gateway.TypeRemoteCall:
			if c.mode == gatewayModeThin {
				c.sendError(gateway.TypeRemoteResult, f.ID, gatewayNotStarted, "unsupported frame for thin mode")
				continue
			}
			h.dispatch(c, f, gateway.TypeRemoteResult, h.runRemoteCall)
		case gateway.TypeStatus:
			if c.mode == gatewayModeThin {
				c.sendError(f.Type, f.ID, gatewayNotStarted, "unsupported frame for thin mode")
				continue
			}
			status := h.status()
			_ = c.send(gateway.Frame{Type: gateway.TypeStatus, ID: f.ID, OK: gateway.BoolPtr(true), Status: &status})
		case gateway.TypeShutdown:
			if c.mode == gatewayModeThin {
				c.sendError(f.Type, f.ID, gatewayNotStarted, "unsupported frame for thin mode")
				continue
			}
			h.shutdownAsked(c, f)
		default:
			c.sendError(f.Type, f.ID, gatewayNotStarted, "unsupported frame")
		}
	}
}

// dispatch runs one call of a connection. A panic answers that call only.
func (h *gatewayHost) dispatch(c *gatewayConn, f gateway.Frame, resultType string, run func(context.Context, *gatewayConn, gateway.Frame)) {
	h.mu.Lock()
	if h.stopping {
		h.mu.Unlock()
		c.sendError(resultType, f.ID, gatewayNotStarted, "the gateway is stopping")
		return
	}
	h.activeOps++
	h.calls.Add(1)
	h.mu.Unlock()
	ctx, cancel := context.WithCancel(c.ctx)
	c.mu.Lock()
	c.calls[f.ID] = cancel
	c.mu.Unlock()
	go func() {
		defer func() {
			if r := recover(); r != nil {
				c.sendError(resultType, f.ID, gatewayInternal, fmt.Sprintf("internal error: %v", r))
			}
			c.mu.Lock()
			delete(c.calls, f.ID)
			c.mu.Unlock()
			cancel()
			h.mu.Lock()
			h.activeOps--
			h.lastActivity = time.Now()
			h.mu.Unlock()
			h.calls.Done()
		}()
		run(ctx, c, f)
	}()
}

func (h *gatewayHost) shutdownAsked(c *gatewayConn, f gateway.Frame) {
	force := f.Shutdown != nil && f.Shutdown.Force
	sessions, agents := h.activeSessions(), h.agentCount()
	reply := gateway.ShutdownPayload{Stopping: true, ActiveSessions: sessions, ConnectedAgents: agents}
	if sessions > 0 && !force {
		reply.Reason = "managed sessions keep running; the process ends after the last one"
	}
	_ = c.send(gateway.Frame{Type: gateway.TypeShutdown, ID: f.ID, OK: gateway.BoolPtr(true), Shutdown: &reply})
	h.mu.Lock()
	cancel, stopListen := h.cancel, h.stopListen
	h.mu.Unlock()
	if force {
		cancel()
		return
	}
	stopListen()
}

func (h *gatewayHost) unified() bool {
	return h.opts.SessionHost != nil && h.opts.SessionHost.Listening()
}

type gatewayWorkerStats struct {
	Idle int    `json:"idle"`
	Max  int    `json:"max"`
	Warm uint64 `json:"warmStarts"`
	Cold uint64 `json:"coldStarts"`
}

type gatewayStatusCaches struct {
	Workers gatewayWorkerStats  `json:"workers"`
	SSHPool *remoteMCPPoolStats `json:"sshPool,omitempty"`
}

func (h *gatewayHost) status() gateway.StatusPayload {
	memory, err := h.budget.Evaluate()
	if err != nil {
		memory = h.budget.Snapshot()
	}
	h.mu.Lock()
	ops, remote := h.activeOps, h.remote
	workers := gatewayWorkerStats{Idle: len(h.pool.spares), Max: cap(h.pool.spares), Warm: h.warm, Cold: h.cold}
	h.mu.Unlock()
	caches := gatewayStatusCaches{Workers: workers}
	if remote != nil {
		stats := remote.Stats()
		caches.SSHPool = &stats
	}
	raw, _ := json.Marshal(caches)
	config := h.opts.Config.Snapshot()
	return gateway.StatusPayload{
		Running: true, PID: os.Getpid(), Version: h.opts.Version, PipePath: h.opts.PipePath,
		Elevated: h.id.Elevated, UnifiedSessionHost: h.unified(), UptimeMs: time.Since(h.started).Milliseconds(),
		ConnectedAgents: h.agentCount(), ActiveOperations: ops, IdleSpares: workers.Idle,
		ActiveSessions: h.activeSessions(), Memory: &memory, Caches: raw, Config: &config,
	}
}

// gatewayVerb is the first word of a command line after the channel flags.
func gatewayVerb(argv []string) string {
	rest := gatewayCommandWords(argv)
	if len(rest) == 0 {
		return ""
	}
	return strings.ToLower(rest[0])
}

// gatewayCommandWords drops the leading channel flags a server puts before a
// command line.
func gatewayCommandWords(argv []string) []string {
	for len(argv) > 0 {
		switch low := strings.ToLower(argv[0]); {
		case low == "--json", low == "--no-history", low == "--quiet", isNoHistSwitch(argv[0]):
			argv = argv[1:]
		case (low == "--stop-file" || low == "--events") && len(argv) > 1:
			argv = argv[2:]
		default:
			return argv
		}
	}
	return argv
}

func (h *gatewayHost) runEngineCall(ctx context.Context, c *gatewayConn, f gateway.Frame) {
	p := *f.EngineCall
	refuse := func(code, message string) { c.sendError(gateway.TypeEngineResult, f.ID, code, message) }
	if isForbiddenEngineCallArgv(p.Argv) {
		refuse(gatewayNotStarted, "a server cannot be started through the gateway")
		return
	}
	dir := p.WorkingDir
	if dir == "" {
		dir = c.cwd
	}
	if dir != "" {
		if info, err := os.Stat(dir); err != nil || !info.IsDir() {
			refuse(gatewayNotStarted, "the working folder cannot be entered")
			return
		}
	}
	env := c.env
	if len(p.Env) > 0 {
		env = mergeChildEnv(c.env, gatewayEnvList(p.Env))
	}
	if p.TimeoutMs > 0 {
		var stop context.CancelFunc
		ctx, stop = context.WithTimeout(ctx, time.Duration(p.TimeoutMs)*time.Millisecond)
		defer stop()
	}
	argv := p.Argv
	if h.opts.BeforeRun != nil {
		h.opts.BeforeRun(argv)
	}
	if c.mode == gatewayModeThin {
		h.runThinEngineCall(ctx, c, f, argv, env, dir)
		return
	}
	// A client that is not an agent server has not tried its own process yet:
	// answer here what `engine serve` answers in process, but only when the
	// client's environment decides the same way the host's does.
	if c.mode == gatewayModeEngine && !p.StreamEvents {
		if gatewayLocalEnvKey(env) == h.localEnvKey {
			if ans, handled := tryInProcess(ctx, argv, dir); handled {
				raw, err := json.Marshal(ans)
				if err != nil {
					refuse(gatewayInternal, err.Error())
					return
				}
				_ = c.send(gateway.Frame{Type: gateway.TypeEngineResult, ID: f.ID, OK: gateway.BoolPtr(true),
					EngineResult: &gateway.EngineResultPayload{ExitCode: ans.ExitCode, Result: raw, InProcess: true}})
				return
			}
		}
		if p.InProcessOnly {
			refuse(gatewayNotStarted, "command not handled in process")
			return
		}
		argv = (&engineServer{}).prepareChildArgs(argv, "", "")
	}
	// A wait holds no slot: it may last for hours and does nothing meanwhile.
	if gatewayVerb(argv) != "wait" {
		select {
		case h.slots <- struct{}{}:
			defer func() { <-h.slots }()
		case <-ctx.Done():
			refuse(gatewayCancelled, "cancelled before it started")
			return
		}
	}
	if ctx.Err() != nil {
		refuse(gatewayCancelled, "cancelled before it started")
		return
	}
	out, code, started, err := h.runWorker(ctx, argv, env, dir)
	if err != nil {
		if started {
			refuse(gatewayInternal, err.Error())
		} else {
			refuse(gatewayNotStarted, err.Error())
		}
		return
	}
	result := &gateway.EngineResultPayload{ExitCode: code}
	if utf8.Valid(out) && len(out) <= gatewayInlineLimit {
		result.Stdout = string(out)
	} else if p.StdoutFile != "" {
		if err := os.WriteFile(p.StdoutFile, out, 0o600); err != nil {
			refuse(gatewayInternal, "cannot write the output: "+err.Error())
			return
		}
		result.StdoutFile = p.StdoutFile
	} else {
		result.Stdout = string(out)
	}
	if err := c.send(gateway.Frame{Type: gateway.TypeEngineResult, ID: f.ID, OK: gateway.BoolPtr(true), EngineResult: result}); err != nil {
		refuse(gatewayInternal, "cannot send the answer: "+err.Error())
	}
}

// runThinEngineCall executes one-shot thin-client calls strictly in process and
// returns CLI `--json` stdout bytes. Ineligible requests return not_started
// without spawning any worker so the native client falls back to filedo.exe.
func (h *gatewayHost) runThinEngineCall(ctx context.Context, c *gatewayConn, f gateway.Frame, argv, env []string, dir string) {
	p := *f.EngineCall
	refuse := func(code, message string) { c.sendError(gateway.TypeEngineResult, f.ID, code, message) }
	if p.StreamEvents {
		refuse(gatewayNotStarted, "streaming events are not supported in thin mode")
		return
	}
	if p.Stdin != "" {
		refuse(gatewayNotStarted, "stdin is not supported in thin mode")
		return
	}
	if !thinArgvWantsJSON(argv) {
		refuse(gatewayNotStarted, "thin mode requires --json")
		return
	}
	if gatewayLocalEnvKey(env) != h.localEnvKey {
		refuse(gatewayNotStarted, "environment differs from gateway host")
		return
	}
	if thinEnvHasRunIdentity(env) {
		refuse(gatewayNotStarted, "run identity overrides are not supported in thin mode")
		return
	}

	startedAt := time.Now()
	cmdName := commandNameFromArgv(argv)
	noHist := p.NoHistory || c.noHistory || thinArgvDisablesHistory(argv)

	var ans machineAnswer
	if ctx.Err() != nil {
		if c.ctx.Err() != nil {
			return
		}
		if errors.Is(ctx.Err(), context.DeadlineExceeded) {
			ans = engineTimeoutAnswer(cmdName, startedAt)
		} else {
			ans = engineStoppedAnswer(cmdName, startedAt)
		}
	} else {
		runner := h.opts.ThinRunner
		if runner == nil {
			runner = tryInProcess
		}
		var handled bool
		ans, handled = runner(ctx, argv, dir)
		if !handled {
			if c.ctx.Err() != nil {
				return
			}
			if ctx.Err() != nil {
				refuse(gatewayCancelled, "cancelled")
				return
			}
			refuse(gatewayNotStarted, "command not handled in process")
			return
		}
		if ctx.Err() != nil && ans.Verdict != string(VerdictFailed) && ans.Verdict != string(VerdictStopped) && !changesDisk(ans.Command) {
			if c.ctx.Err() != nil {
				return
			}
			if errors.Is(ctx.Err(), context.DeadlineExceeded) {
				ans = engineTimeoutAnswer(ans.Command, startedAt)
			} else {
				ans = engineStoppedAnswer(ans.Command, startedAt)
			}
		}
	}

	if !noHist {
		recordThinHistory(argv, ans, env)
	}
	out, err := encodeMachineAnswerLine(ans)
	if err != nil {
		refuse(gatewayInternal, "cannot encode answer: "+err.Error())
		return
	}
	if err := c.send(gateway.Frame{
		Type: gateway.TypeEngineResult,
		ID:   f.ID,
		OK:   gateway.BoolPtr(true),
		EngineResult: &gateway.EngineResultPayload{
			ExitCode:  ans.ExitCode,
			Stdout:    string(out),
			InProcess: true,
		},
	}); err != nil {
		if errors.Is(err, gateway.ErrFrameTooLarge) && !changesDisk(ans.Command) {
			refuse(gatewayNotStarted, "answer exceeds gateway frame limit")
			return
		}
		refuse(gatewayInternal, "cannot send the answer: "+err.Error())
	}
}

// encodeMachineAnswerLine serializes ans identically to emitMachineAnswerFull
// (UTF-8 JSON with HTML escaping disabled and one trailing newline).
func encodeMachineAnswerLine(ans machineAnswer) ([]byte, error) {
	var buf bytes.Buffer
	enc := json.NewEncoder(&buf)
	enc.SetEscapeHTML(false)
	if err := enc.Encode(ans); err != nil {
		return nil, err
	}
	return buf.Bytes(), nil
}

// thinArgvWantsJSON reports whether argv enables --json mode before "--".
func thinArgvWantsJSON(argv []string) bool {
	want := false
	for _, tok := range argv {
		if tok == "--" {
			break
		}
		low := strings.ToLower(tok)
		if low == "--json" {
			want = true
			continue
		}
		if strings.HasPrefix(low, "--json=") {
			switch strings.ToLower(tok[len("--json="):]) {
			case "true":
				want = true
			case "false":
				want = false
			default:
				return false
			}
		}
	}
	return want
}

// thinArgvDisablesHistory mirrors extractGlobalFlags and NewHistoryLogger
// without reading package-global noHistoryFlag.
func thinArgvDisablesHistory(argv []string) bool {
	endOpts := false
	for _, tok := range argv {
		if !endOpts && tok == "--" {
			endOpts = true
			continue
		}
		if (!endOpts && isNoHistSwitch(tok)) || isNoHistToken(tok) {
			return true
		}
	}
	return false
}

// thinEnvHasRunIdentity reports whether the caller set FILEDO_RUN_ID or
// FILEDO_ORIGIN, which bind run-card/history identity in main.go.
func thinEnvHasRunIdentity(env []string) bool {
	for k, v := range gatewayEnvMap(env) {
		if (strings.EqualFold(k, "FILEDO_RUN_ID") || strings.EqualFold(k, "FILEDO_ORIGIN")) && strings.TrimSpace(v) != "" {
			return true
		}
	}
	return false
}

func thinRunOrigin(env []string) string {
	for k, v := range gatewayEnvMap(env) {
		if contains(agentEnvVars, strings.ToUpper(k)) && strings.TrimSpace(v) != "" {
			return "agent"
		}
	}
	return "script"
}

func thinHistoryTarget(argv []string) string {
	rest := gatewayCommandWords(argv)
	if len(rest) < 2 {
		return ""
	}
	endOpts := false
	for _, tok := range rest[1:] {
		if !endOpts && tok == "--" {
			endOpts = true
			continue
		}
		if !endOpts && (strings.HasPrefix(tok, "-") || isNoHistSwitch(tok)) {
			continue
		}
		return tok
	}
	return ""
}

// recordThinHistory persists history for a thin-mode in-process call through
// saveToHistory without reading or mutating global noHistoryFlag or runIdentity.
func recordThinHistory(argv []string, ans machineAnswer, env []string) {
	cmdName := ans.Command
	if cmdName == "" {
		cmdName = commandNameFromArgv(argv)
	}
	fullArgs := append([]string{"filedo"}, argv...)
	hl := &HistoryLogger{
		enabled:      true,
		startTime:    time.Now(),
		originalArgs: fullArgs,
		entry: HistoryEntry{
			Timestamp:   time.Now(),
			FullCommand: strings.Join(redactCredentialArgs(fullArgs), " "),
			Parameters:  make(map[string]interface{}),
			Results:     make(map[string]interface{}),
		},
	}
	hl.SetCommand(cmdName, thinHistoryTarget(argv), cmdName)
	hl.ApplyOutcomeSnapshot(historyOutcomeSnapshot{
		command:      cmdName,
		verdict:      Verdict(ans.Verdict),
		exitCode:     ans.ExitCode,
		reason:       ans.Reason,
		errorMessage: ans.Message,
		elapsedMs:    ans.ElapsedMs,
		hasElapsed:   true,
		numbers:      ans.Numbers,
		artifacts:    ans.Artifacts,
		undo:         ans.Undo,
		detailFile:   ans.DetailFile,
	})
	if ans.ExitCode == 0 {
		hl.SetSuccess()
	}
	if hl.entry.ResultSummary == "" && hl.entry.Success {
		hl.entry.ResultSummary = hl.generateResultSummary()
	}
	if hl.entry.DetailFile != "" {
		hl.entry.Link = hl.entry.DetailFile
	}
	hl.entry.Origin = thinRunOrigin(env)
	if err := saveToHistory(hl.entry); err != nil {
		fmt.Fprintf(os.Stderr, "Warning: history not saved: %v\n", err)
	}
}

// runWorker runs one command line in a worker of the shared pool. started false
// means nothing ran.
func (h *gatewayHost) runWorker(ctx context.Context, argv, env []string, dir string) (out []byte, code int, started bool, err error) {
	h.pool.childStarted()
	defer h.pool.childDone()
	var p *mcpSpare
	select {
	case p = <-h.pool.spares:
	default:
	}
	h.pool.mu.Lock()
	h.pool.fillSpares()
	h.pool.mu.Unlock()
	warm := p != nil && p.giveIn(argv, env, dir) == nil
	if !warm {
		if p, err = startMcpSpare(h.opts.Exe); err != nil {
			return nil, 0, false, err
		}
		if err = p.giveIn(argv, env, dir); err != nil {
			return nil, 0, false, err
		}
	}
	h.mu.Lock()
	if warm {
		h.warm++
	} else {
		h.cold++
	}
	h.mu.Unlock()
	if h.opts.OnWorker != nil {
		h.opts.OnWorker(argv, p.cmd.Process)
	}

	stopFile, _ := extractFlagValueBeforeDoubleDash(argv, "--stop-file")
	done := make(chan struct{})
	go func() {
		select {
		case <-done:
			return
		case <-ctx.Done():
		}
		createEngineStopFile(stopFile)
		select {
		case <-done:
		case <-time.After(mcpKillAfter):
			_ = p.cmd.Process.Kill()
		}
	}()
	werr := p.cmd.Wait()
	close(done)
	if p.cmd.ProcessState == nil {
		return nil, 0, true, fmt.Errorf("the worker did not report an exit code: %v", werr)
	}
	return p.out.Bytes(), p.cmd.ProcessState.ExitCode(), true, nil
}

// gatewayRemoteRequest is the payload of a remote_call: one call of one remote
// computer on the shared SSH connections.
type gatewayRemoteRequest struct {
	Host       string                     `json:"host"`
	Tool       string                     `json:"tool,omitempty"`
	Arguments  map[string]json.RawMessage `json:"arguments,omitempty"`
	Idempotent bool                       `json:"idempotent,omitempty"`
	Probe      bool                       `json:"probe,omitempty"`
	ResultFile string                     `json:"resultFile,omitempty"`
}

type gatewayRemoteReply struct {
	Result     *remoteMCPResult    `json:"result,omitempty"`
	Probe      *remoteHostProbe    `json:"probe,omitempty"`
	Error      *gatewayRemoteError `json:"error,omitempty"`
	ResultFile string              `json:"resultFile,omitempty"`
}

// gatewayRemoteError carries what the client needs to treat a failure of the
// shared pool exactly as one of its own pool.
type gatewayRemoteError struct {
	Kind     remoteMCPErrorKind `json:"kind,omitempty"`
	Host     string             `json:"host,omitempty"`
	SSH      string             `json:"ssh,omitempty"`
	Version  string             `json:"version,omitempty"`
	Tool     string             `json:"tool,omitempty"`
	Detail   string             `json:"detail,omitempty"`
	Message  string             `json:"message"`
	Canceled bool               `json:"canceled,omitempty"`
	Deadline bool               `json:"deadline,omitempty"`
}

func newGatewayRemoteError(err error) *gatewayRemoteError {
	out := &gatewayRemoteError{Message: err.Error(),
		Canceled: errors.Is(err, context.Canceled), Deadline: errors.Is(err, context.DeadlineExceeded)}
	var re *remoteMCPError
	if errors.As(err, &re) {
		out.Kind, out.Host, out.SSH, out.Version, out.Tool, out.Detail = re.Kind, re.Host, re.SSH, re.Version, re.Tool, re.Detail
	}
	return out
}

// asError rebuilds the pool's error on the client side.
func (e *gatewayRemoteError) asError() error {
	var cause error
	switch {
	case e.Canceled:
		cause = context.Canceled
	case e.Deadline:
		cause = context.DeadlineExceeded
	}
	if e.Kind != "" {
		return &remoteMCPError{Kind: e.Kind, Host: e.Host, SSH: e.SSH, Version: e.Version, Tool: e.Tool,
			Detail: e.Detail, Message: e.Message, Err: cause}
	}
	if cause != nil {
		return cause
	}
	return errors.New(e.Message)
}

func (h *gatewayHost) runRemoteCall(ctx context.Context, c *gatewayConn, f gateway.Frame) {
	refuse := func(code, message string) { c.sendError(gateway.TypeRemoteResult, f.ID, code, message) }
	var req gatewayRemoteRequest
	if err := json.Unmarshal(f.Payload, &req); err != nil || req.Host == "" || (!req.Probe && req.Tool == "") {
		refuse(gatewayNotStarted, "malformed remote call")
		return
	}
	pool, err := h.remotePool()
	if err != nil {
		refuse(gatewayNotStarted, err.Error())
		return
	}
	var reply gatewayRemoteReply
	if req.Probe {
		probe, perr := pool.probe(ctx, req.Host)
		if perr != nil {
			reply.Error = newGatewayRemoteError(perr)
		} else {
			reply.Probe = &probe
		}
	} else {
		res, cerr := pool.callTool(ctx, req.Host, req.Tool, req.Arguments, req.Idempotent)
		if cerr != nil {
			reply.Error = newGatewayRemoteError(cerr)
		} else {
			reply.Result = &res
		}
	}
	raw, err := json.Marshal(reply)
	if err != nil {
		refuse(gatewayInternal, err.Error())
		return
	}
	if len(raw) > gatewayInlineLimit && req.ResultFile != "" {
		if err := os.WriteFile(req.ResultFile, raw, 0o600); err != nil {
			refuse(gatewayInternal, "cannot write the answer: "+err.Error())
			return
		}
		raw, _ = json.Marshal(gatewayRemoteReply{ResultFile: req.ResultFile})
	}
	if err := c.send(gateway.Frame{Type: gateway.TypeRemoteResult, ID: f.ID, OK: gateway.BoolPtr(true), Payload: raw}); err != nil {
		refuse(gatewayInternal, "cannot send the answer: "+err.Error())
	}
}

// gatewayEnvList spells a map of the environment as NAME=value, in one order.
func gatewayEnvList(env map[string]string) []string {
	out := make([]string, 0, len(env))
	for k, v := range env {
		if k == "" || strings.Contains(k, "=") {
			continue
		}
		out = append(out, k+"="+v)
	}
	sort.Strings(out)
	return out
}

// gatewayEnvMap is the environment of this process as a hello carries it.
func gatewayEnvMap(env []string) map[string]string {
	out := make(map[string]string, len(env))
	for _, kv := range env {
		// The "=C:=.." entries hold the folder of each drive; they are not variables.
		if k, v, ok := strings.Cut(kv, "="); ok && k != "" {
			out[k] = v
		}
	}
	return out
}

// gatewayPerAgentEnv names the variables that only say who is calling: they may
// differ between a client and the host without changing what a call does.
func gatewayPerAgentEnv(name string) bool {
	for _, n := range []string{fileActivitySessionHintEnv, agentMCPClientNameEnv, agentMCPClientVersionEnv} {
		if strings.EqualFold(name, n) {
			return true
		}
	}
	return false
}

// gatewayEnvKey reduces an environment to the variables with the given names or
// name prefixes, so two environments compare on what matters to the host.
func gatewayEnvKey(env, names, prefixes []string) string {
	var picked []string
	for k, v := range gatewayEnvMap(env) {
		up := strings.ToUpper(k)
		if gatewayPerAgentEnv(up) {
			continue
		}
		keep := contains(names, up)
		for _, p := range prefixes {
			keep = keep || strings.HasPrefix(up, p)
		}
		if keep {
			picked = append(picked, up+"="+v)
		}
	}
	sort.Strings(picked)
	return strings.Join(picked, "\x00")
}

// gatewayLocalEnvKey: what an answer given inside the host would depend on.
func gatewayLocalEnvKey(env []string) string {
	agent := false
	for k, v := range gatewayEnvMap(env) {
		agent = agent || (contains(agentEnvVars, strings.ToUpper(k)) && strings.TrimSpace(v) != "")
	}
	return strconv.FormatBool(agent) + "\x00" + gatewayEnvKey(env,
		[]string{"TEMP", "TMP", "USERPROFILE", "LOCALAPPDATA", "APPDATA"}, []string{"FILEDO_"})
}

// gatewayRemoteEnvKey: what reaching a remote computer depends on - the home the
// SSH client reads, its agent, the Android tools and which programs are found.
func gatewayRemoteEnvKey(env []string) string {
	path := ""
	for k, v := range gatewayEnvMap(env) {
		if strings.EqualFold(k, "PATH") {
			path = v
		}
	}
	return gatewayEnvKey(env, []string{"HOME", "HOMEDRIVE", "HOMEPATH", "USERPROFILE", "LOCALAPPDATA", "APPDATA"},
		[]string{"SSH_", "ANDROID_", "ADB", "FILEDO_"}) +
		"\x00" + gatewayFindProgram(path, "ssh.exe") + "\x00" + gatewayFindProgram(path, "adb.exe")
}

func gatewayFindProgram(path, name string) string {
	for _, dir := range strings.Split(path, ";") {
		if dir = strings.Trim(strings.TrimSpace(dir), `"`); dir == "" {
			continue
		}
		full := strings.TrimRight(dir, `\`) + `\` + name
		if info, err := os.Stat(full); err == nil && !info.IsDir() {
			return strings.ToLower(full)
		}
	}
	return ""
}

// isGatewayHostInternal matches the hidden entrypoint "filedo gateway _host".
func isGatewayHostInternal(args []string) bool {
	return len(args) >= 3 && strings.EqualFold(args[1], gatewayWord) && args[2] == gatewayHostWord
}

// gatewayHostInternalMain runs the resident gateway. With the gateway switched
// off, or one already running, it ends with code 0.
func gatewayHostInternalMain(args []string) int {
	if len(args) > 0 {
		fmt.Fprintf(os.Stderr, "gateway host: unknown option %q\n", args[0])
		return 2
	}
	cfg, err := gateway.LoadConfig()
	if err != nil {
		fmt.Fprintln(os.Stderr, "gateway host:", err)
		return 2
	}
	if !cfg.Enabled {
		return 0
	}
	opts := gatewayHostOptions{Config: cfg, ApplyMemoryLimit: true}
	if !gateway.CurrentElevated() {
		if opts.SessionHost, err = sessionhost.NewHost(sessionhost.HostOptions{IdleShutdown: -1}); err != nil {
			fmt.Fprintln(os.Stderr, "gateway host:", err)
			opts.SessionHost = nil
		}
	}
	code, _ := serveGateway(opts)
	return code
}

// serveUnifiedSessionHost makes "session _host" the gateway as well. served
// false: the gateway could not be taken here and the plain session host runs.
func serveUnifiedSessionHost(cfg gateway.Config, hostOpts sessionhost.HostOptions) (int, bool) {
	idle := cfg.IdleShutdown()
	if hostOpts.IdleShutdown > 0 {
		idle = hostOpts.IdleShutdown
	}
	if idle == 0 || hostOpts.IdleShutdown < 0 {
		idle = -1
	}
	hostOpts.IdleShutdown = -1
	host, err := sessionhost.NewHost(hostOpts)
	if err != nil {
		return 0, false
	}
	return serveGateway(gatewayHostOptions{Config: cfg, SessionHost: host, Idle: idle, ApplyMemoryLimit: true})
}

func serveGateway(opts gatewayHostOptions) (int, bool) {
	h, err := newGatewayHost(opts)
	if err == nil {
		err = mcpJoinJob() // the workers end with this process
	}
	if err != nil {
		fmt.Fprintln(os.Stderr, "gateway host:", err)
		return 1, false
	}
	// No caller's folder is held open by the resident process.
	if dir, err := statedir.Dir(); err == nil {
		_ = os.Chdir(dir)
	}
	ctx, stop := signal.NotifyContext(context.Background(), os.Interrupt, syscall.SIGTERM)
	defer stop()
	if err := h.Run(ctx); err != nil {
		if errors.Is(err, gateway.ErrAlreadyRunning) {
			return 0, false
		}
		fmt.Fprintln(os.Stderr, "gateway host:", err)
		return 1, false
	}
	return 0, true
}
