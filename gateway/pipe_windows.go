//go:build windows

package gateway

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"fmt"
	"io"
	"net"
	"os"
	"path/filepath"
	"runtime"
	"strconv"
	"strings"
	"sync"
	"time"
	"unsafe"

	winio "github.com/Microsoft/go-winio"
	"golang.org/x/sys/windows"

	"filedo/servwire"
	"filedo/statedir"
)

const (
	gatewayPipePrefix = "FileDO_Gateway_"
	pipeBufferSize    = 64 * 1024
	pipeAcceptEnd     = time.Second
	pipeBusyWait      = 20 * time.Millisecond

	securitySQOSPresent    = 0x00100000
	securityIdentification = 0x00010000
)

var (
	lazyWaitNamedPipe = sync.OnceValue(func() *windows.LazyProc {
		return windows.NewLazySystemDLL("kernel32.dll").NewProc("WaitNamedPipeW")
	})
	lazyGetNamedPipeServerProcessId = sync.OnceValue(func() *windows.LazyProc {
		return windows.NewLazySystemDLL("kernel32.dll").NewProc("GetNamedPipeServerProcessId")
	})
	lazyImpersonateNamedPipeClient = sync.OnceValue(func() *windows.LazyProc {
		return windows.NewLazySystemDLL("advapi32.dll").NewProc("ImpersonateNamedPipeClient")
	})
)

var (
	// ErrAlreadyRunning indicates another instance owns the gateway mutex.
	ErrAlreadyRunning = errors.New("gateway is already running")
	// ErrNotRunning indicates no gateway server is listening on the pipe.
	ErrNotRunning = errors.New("gateway is not running")
	// ErrWrongPipeOwner indicates the pipe server owner SID did not match.
	ErrWrongPipeOwner = errors.New("gateway pipe owner verification failed")
	// ErrElevationMismatch indicates the peer elevation level did not match.
	ErrElevationMismatch = errors.New("gateway elevation verification failed")
	// ErrSessionMismatch indicates the peer terminal session id did not match.
	ErrSessionMismatch = errors.New("gateway session verification failed")
	// ErrUnauthorizedClient indicates the connected client failed SID checks.
	ErrUnauthorizedClient = errors.New("gateway client SID verification failed")
	// ErrVersionMismatch indicates the server reported a different binary version.
	ErrVersionMismatch = errors.New("gateway version mismatch")
	// ErrProtocolMismatch indicates the server replied with an unsupported protocol.
	ErrProtocolMismatch = errors.New("gateway protocol mismatch")
	// ErrServerVerifyFailed indicates the server process identity could not be verified.
	ErrServerVerifyFailed = errors.New("gateway server verification failed")
)

// Identity captures the Windows user SID, session ID, and elevation bit that
// scope every gateway pipe and single-instance mutex.
type Identity struct {
	UserSID   string
	SID       *windows.SID
	SessionID uint32
	Elevated  bool
}

// CurrentUserSID returns the current process user SID as string and copy.
func CurrentUserSID() (string, *windows.SID, error) {
	tok := windows.GetCurrentProcessToken()
	if tok == 0 {
		return "", nil, errors.New("current process token is unavailable")
	}
	u, err := tok.GetTokenUser()
	if err != nil {
		return "", nil, fmt.Errorf("query token user: %w", err)
	}
	if u.User.Sid == nil {
		return "", nil, errors.New("current token user SID is nil")
	}
	sidCopy, err := u.User.Sid.Copy()
	if err != nil {
		return "", nil, fmt.Errorf("copy user SID: %w", err)
	}
	return sidCopy.String(), sidCopy, nil
}

// CurrentSessionID returns the terminal-services session id of this process.
func CurrentSessionID() uint32 {
	var sessionID uint32
	_ = windows.ProcessIdToSessionId(windows.GetCurrentProcessId(), &sessionID)
	return sessionID
}

// CurrentElevated reports whether the current process token is elevated.
func CurrentElevated() bool {
	return windows.GetCurrentProcessToken().IsElevated()
}

// CurrentIdentity reads the current process user SID, session id, and elevation.
func CurrentIdentity() (Identity, error) {
	sidStr, sid, err := CurrentUserSID()
	if err != nil {
		return Identity{}, err
	}
	return Identity{
		UserSID:   sidStr,
		SID:       sid,
		SessionID: CurrentSessionID(),
		Elevated:  CurrentElevated(),
	}, nil
}

// StateDirScopeSuffix returns a short deterministic hash suffix isolating
// gateway pipe and mutex names when FILEDO_STATE_DIR is explicitly overridden.
func StateDirScopeSuffix(stateDir string) string {
	trimmed := strings.TrimSpace(stateDir)
	if trimmed == "" {
		return ""
	}
	norm := strings.ToLower(filepath.Clean(trimmed))
	sum := sha256.Sum256([]byte(norm))
	return "_" + hex.EncodeToString(sum[:6])
}

func elevationTag(elevated bool) string {
	if elevated {
		return "e1"
	}
	return "e0"
}

func scopedBaseName(userSID string, sessionID uint32, elevated bool, stateDir string) string {
	return gatewayPipePrefix +
		userSID + "_" +
		strconv.FormatUint(uint64(sessionID), 10) + "_" +
		elevationTag(elevated) +
		StateDirScopeSuffix(stateDir)
}

// PipePathFor returns \\.\pipe\FileDO_Gateway_<userSid>_<sessionId>_e<0|1>[_<stateHash>].
func PipePathFor(userSID string, sessionID uint32, elevated bool, stateDir string) string {
	return `\\.\pipe\` + scopedBaseName(userSID, sessionID, elevated, stateDir)
}

// MutexNameFor returns Local\FileDO_Gateway_<userSid>_<sessionId>_e<0|1>[_<stateHash>].
func MutexNameFor(userSID string, sessionID uint32, elevated bool, stateDir string) string {
	return `Local\` + scopedBaseName(userSID, sessionID, elevated, stateDir)
}

// DefaultPipePath returns the current process's scoped gateway named pipe path,
// honoring FILEDO_STATE_DIR when set.
func DefaultPipePath() (string, error) {
	id, err := CurrentIdentity()
	if err != nil {
		return "", err
	}
	return PipePathFor(id.UserSID, id.SessionID, id.Elevated, os.Getenv(statedir.EnvOverride)), nil
}

// DefaultMutexName returns the current process's scoped single-instance mutex
// name, honoring FILEDO_STATE_DIR when set.
func DefaultMutexName() (string, error) {
	id, err := CurrentIdentity()
	if err != nil {
		return "", err
	}
	return MutexNameFor(id.UserSID, id.SessionID, id.Elevated, os.Getenv(statedir.EnvOverride)), nil
}

// PipeSDDL builds the private named-pipe security descriptor denying Network
// logon, granting SYSTEM full access, and granting read/write (GRGW, so the
// same-user host process can accept multiple instances) solely to accountSID.
// The owner is named, because Windows makes the Administrators group the owner
// of what an elevated process creates and the client then refuses the pipe. An
// elevated gateway also takes the High label, so that an ordinary process of the
// same account cannot run commands through it.
func PipeSDDL(accountSID string) (string, error) {
	sid, err := windows.StringToSid(accountSID)
	if err != nil {
		return "", fmt.Errorf("invalid account SID %q: %w", accountSID, err)
	}
	sddl := "O:" + sid.String() + "D:P(D;;GA;;;NU)(A;;GA;;;SY)(A;;GRGW;;;" + sid.String() + ")"
	if windows.GetCurrentProcessToken().IsElevated() {
		sddl += "S:(ML;;NWNR;;;HI)"
	}
	return sddl, nil
}

// InstanceMutex holds ownership of the per-user, per-session, per-elevation
// single-instance Windows mutex on a pinned OS thread.
type InstanceMutex struct {
	key       string
	releaseCh chan struct{}
	doneCh    chan error
	once      sync.Once
	releaseEr error
}

var (
	instanceMutexMu       sync.Mutex
	instanceMutexRegistry = map[string]struct{}{}
)

// AcquireMutex acquires the named Windows mutex without waiting. If another
// live process or another InstanceMutex in this process already owns it,
// ErrAlreadyRunning is returned.
func AcquireMutex(name string) (*InstanceMutex, error) {
	if name == "" {
		return nil, errors.New("mutex name must not be empty")
	}
	key := strings.ToLower(name)
	instanceMutexMu.Lock()
	if _, exists := instanceMutexRegistry[key]; exists {
		instanceMutexMu.Unlock()
		return nil, ErrAlreadyRunning
	}
	instanceMutexRegistry[key] = struct{}{}
	instanceMutexMu.Unlock()

	releaseRegistry := func() {
		instanceMutexMu.Lock()
		delete(instanceMutexRegistry, key)
		instanceMutexMu.Unlock()
	}

	ptr, err := windows.UTF16PtrFromString(name)
	if err != nil {
		releaseRegistry()
		return nil, fmt.Errorf("invalid mutex name: %w", err)
	}

	acquiredCh := make(chan error, 1)
	releaseCh := make(chan struct{})
	doneCh := make(chan error, 1)

	go func() {
		runtime.LockOSThread()
		defer runtime.UnlockOSThread()

		h, err := windows.CreateMutex(nil, false, ptr)
		if err != nil && !errors.Is(err, windows.ERROR_ALREADY_EXISTS) {
			releaseRegistry()
			acquiredCh <- fmt.Errorf("create mutex %s: %w", name, err)
			close(doneCh)
			return
		}
		if h == 0 {
			releaseRegistry()
			acquiredCh <- fmt.Errorf("create mutex %s returned null handle", name)
			close(doneCh)
			return
		}
		wait, werr := windows.WaitForSingleObject(h, 0)
		switch wait {
		case windows.WAIT_OBJECT_0, windows.WAIT_ABANDONED:
			acquiredCh <- nil
		case uint32(windows.WAIT_TIMEOUT):
			_ = windows.CloseHandle(h)
			releaseRegistry()
			acquiredCh <- ErrAlreadyRunning
			close(doneCh)
			return
		default:
			_ = windows.CloseHandle(h)
			releaseRegistry()
			if werr != nil {
				acquiredCh <- fmt.Errorf("wait on mutex %s: %w", name, werr)
			} else {
				acquiredCh <- fmt.Errorf("wait on mutex %s returned %d", name, wait)
			}
			close(doneCh)
			return
		}

		<-releaseCh
		rerr := windows.ReleaseMutex(h)
		cerr := windows.CloseHandle(h)
		releaseRegistry()
		doneCh <- errors.Join(rerr, cerr)
		close(doneCh)
	}()

	if err := <-acquiredCh; err != nil {
		return nil, err
	}
	return &InstanceMutex{
		key:       key,
		releaseCh: releaseCh,
		doneCh:    doneCh,
	}, nil
}

// Release releases mutex ownership and closes the handle. Calling it more than
// once is safe.
func (m *InstanceMutex) Release() error {
	if m == nil {
		return nil
	}
	m.once.Do(func() {
		close(m.releaseCh)
		m.releaseEr = <-m.doneCh
	})
	return m.releaseEr
}

// ListenPipe creates a private local Windows named pipe listener restricted to
// accountSID and wraps Close with a bounded timeout to avoid go-winio v0.6.2
// close hangs.
func ListenPipe(pipePath, accountSID string) (net.Listener, error) {
	if pipePath == "" {
		return nil, errors.New("pipe path must not be empty")
	}
	sddl, err := PipeSDDL(accountSID)
	if err != nil {
		return nil, err
	}
	l, err := winio.ListenPipe(pipePath, &winio.PipeConfig{
		SecurityDescriptor: sddl,
		InputBufferSize:    pipeBufferSize,
		OutputBufferSize:   pipeBufferSize,
	})
	if err != nil {
		return nil, err
	}
	return &boundedPipeListener{Listener: l, closeWait: pipeAcceptEnd}, nil
}

type boundedPipeListener struct {
	net.Listener
	closeWait time.Duration
	once      sync.Once
	closeErr  error
}

func (b *boundedPipeListener) Close() error {
	b.once.Do(func() {
		done := make(chan error, 1)
		go func() { done <- b.Listener.Close() }()
		timer := time.NewTimer(b.closeWait)
		defer timer.Stop()
		select {
		case b.closeErr = <-done:
		case <-timer.C:
		}
	})
	return b.closeErr
}

// AcceptWithContext accepts one pipe connection and returns soon after ctx is
// cancelled even if go-winio loses the listener close wakeup.
func AcceptWithContext(ctx context.Context, l net.Listener) (net.Conn, error) {
	type accepted struct {
		conn net.Conn
		err  error
	}
	ch := make(chan accepted, 1)
	go func() {
		conn, err := l.Accept()
		ch <- accepted{conn: conn, err: err}
	}()
	select {
	case a := <-ch:
		return a.conn, a.err
	case <-ctx.Done():
	}
	select {
	case a := <-ch:
		if a.err == nil {
			_ = a.conn.Close()
		}
	case <-time.After(pipeAcceptEnd):
	}
	return nil, ctx.Err()
}

type pipeFile interface {
	io.ReadWriteCloser
	SetReadDeadline(time.Time) error
	SetWriteDeadline(time.Time) error
	Fd() uintptr
}

type pipeAddr string

func (pipeAddr) Network() string  { return "pipe" }
func (a pipeAddr) String() string { return string(a) }

type pipeConn struct {
	pipeFile
	path string
}

func (c pipeConn) LocalAddr() net.Addr  { return pipeAddr(c.path) }
func (c pipeConn) RemoteAddr() net.Addr { return pipeAddr(c.path) }
func (c pipeConn) SetDeadline(t time.Time) error {
	return errors.Join(c.SetReadDeadline(t), c.SetWriteDeadline(t))
}

// DialOptions controls client-side verification when opening a gateway pipe.
type DialOptions struct {
	ExpectedSID       *windows.SID
	ExpectedSessionID *uint32
	ExpectedElevated  *bool
	OwnerCheck        func(net.Conn) bool
	ServerVerify      func(net.Conn) error
}

// DefaultDialOptions returns strict verification options matching the current
// process SID, session id, and elevation level.
func DefaultDialOptions() (DialOptions, error) {
	id, err := CurrentIdentity()
	if err != nil {
		return DialOptions{}, err
	}
	sess := id.SessionID
	elev := id.Elevated
	return DialOptions{
		ExpectedSID:       id.SID,
		ExpectedSessionID: &sess,
		ExpectedElevated:  &elev,
	}, nil
}

// DialPipe opens a local gateway named pipe with SECURITY_IDENTIFICATION SQOS
// and verifies the server pipe owner and server process identity before
// returning the connection.
func DialPipe(ctx context.Context, pipePath string, opts DialOptions) (net.Conn, error) {
	if ctx == nil {
		ctx = context.Background()
	}
	name, err := windows.UTF16PtrFromString(pipePath)
	if err != nil {
		return nil, err
	}
	waitNamedPipe := lazyWaitNamedPipe()
	for {
		if err := ctx.Err(); err != nil {
			return nil, err
		}
		h, err := windows.CreateFile(
			name,
			windows.GENERIC_READ|windows.GENERIC_WRITE,
			0,
			nil,
			windows.OPEN_EXISTING,
			windows.FILE_FLAG_OVERLAPPED|securitySQOSPresent|securityIdentification,
			0,
		)
		if errors.Is(err, windows.ERROR_PIPE_BUSY) {
			_, _, _ = waitNamedPipe.Call(uintptr(unsafe.Pointer(name)), uintptr(pipeBusyWait.Milliseconds()))
			continue
		}
		if err != nil {
			if errors.Is(err, windows.ERROR_FILE_NOT_FOUND) ||
				errors.Is(err, windows.ERROR_PATH_NOT_FOUND) ||
				errors.Is(err, os.ErrNotExist) {
				return nil, ErrNotRunning
			}
			return nil, fmt.Errorf("open pipe %s: %w", pipePath, err)
		}
		f, err := winio.NewOpenFile(h)
		if err != nil {
			_ = windows.CloseHandle(h)
			return nil, err
		}
		pf, ok := f.(pipeFile)
		if !ok {
			_ = f.Close()
			return nil, errors.New("pipe handle does not support deadlines")
		}
		conn := pipeConn{pipeFile: pf, path: pipePath}

		if opts.OwnerCheck != nil {
			if !opts.OwnerCheck(conn) {
				_ = conn.Close()
				return nil, ErrWrongPipeOwner
			}
		} else if opts.ExpectedSID != nil {
			if !servwire.PipeOwnerIs(conn, opts.ExpectedSID) {
				_ = conn.Close()
				return nil, ErrWrongPipeOwner
			}
		}

		if opts.ServerVerify != nil {
			if err := opts.ServerVerify(conn); err != nil {
				_ = conn.Close()
				return nil, err
			}
		} else if opts.ExpectedSID != nil && opts.ExpectedSessionID != nil && opts.ExpectedElevated != nil {
			if err := VerifyPipeServer(conn, opts.ExpectedSID, *opts.ExpectedSessionID, *opts.ExpectedElevated); err != nil {
				_ = conn.Close()
				return nil, err
			}
		}
		return conn, nil
	}
}

// PipeClientPID returns the PID of the connected named-pipe client.
func PipeClientPID(conn net.Conn) (uint32, error) {
	f, ok := conn.(interface{ Fd() uintptr })
	if !ok {
		return 0, errors.New("connection exposes no pipe handle")
	}
	var pid uint32
	if err := windows.GetNamedPipeClientProcessId(windows.Handle(f.Fd()), &pid); err != nil {
		return 0, fmt.Errorf("GetNamedPipeClientProcessId: %w", err)
	}
	return pid, nil
}

// PipeServerPID returns the PID of the named-pipe server process.
func PipeServerPID(conn net.Conn) (uint32, error) {
	f, ok := conn.(interface{ Fd() uintptr })
	if !ok {
		return 0, errors.New("connection exposes no pipe handle")
	}
	proc := lazyGetNamedPipeServerProcessId()
	var pid uint32
	r, _, err := proc.Call(f.Fd(), uintptr(unsafe.Pointer(&pid)))
	if r == 0 {
		return 0, fmt.Errorf("GetNamedPipeServerProcessId: %w", err)
	}
	return pid, nil
}

// VerifyPipeServer verifies the server process behind conn matches the
// expected SID, terminal session ID, and elevation bit. Fails closed on any
// inspection error.
func VerifyPipeServer(conn net.Conn, expectedSID *windows.SID, expectedSessionID uint32, expectedElevated bool) error {
	if expectedSID == nil {
		return fmt.Errorf("%w: expected server SID is nil", ErrServerVerifyFailed)
	}
	pid, err := PipeServerPID(conn)
	if err != nil {
		return fmt.Errorf("%w: %v", ErrServerVerifyFailed, err)
	}
	var sessID uint32
	if err := windows.ProcessIdToSessionId(pid, &sessID); err != nil {
		return fmt.Errorf("%w: query server session: %v", ErrServerVerifyFailed, err)
	}
	if sessID != expectedSessionID {
		return fmt.Errorf("%w: server session %d != %d", ErrSessionMismatch, sessID, expectedSessionID)
	}
	proc, err := windows.OpenProcess(windows.PROCESS_QUERY_LIMITED_INFORMATION, false, pid)
	if err != nil {
		return fmt.Errorf("%w: open server process %d: %v", ErrServerVerifyFailed, pid, err)
	}
	defer func() { _ = windows.CloseHandle(proc) }()

	var tok windows.Token
	if err := windows.OpenProcessToken(proc, windows.TOKEN_QUERY, &tok); err != nil {
		return fmt.Errorf("%w: open server token: %v", ErrServerVerifyFailed, err)
	}
	defer func() { _ = tok.Close() }()

	u, err := tok.GetTokenUser()
	if err != nil {
		return fmt.Errorf("%w: query server token user: %v", ErrServerVerifyFailed, err)
	}
	if u.User.Sid == nil || !u.User.Sid.Equals(expectedSID) {
		return ErrWrongPipeOwner
	}
	if tok.IsElevated() != expectedElevated {
		return fmt.Errorf("%w: server elevated=%v != %v", ErrElevationMismatch, tok.IsElevated(), expectedElevated)
	}
	return nil
}

// VerifyPipeClient impersonates the connected pipe client long enough to read
// its token SID and elevation bit, then verifies session ID via its client PID.
// Must be called only after at least one read from conn.
func VerifyPipeClient(conn net.Conn, expectedSID *windows.SID, expectedSessionID uint32, expectedElevated bool) error {
	if expectedSID == nil {
		return fmt.Errorf("%w: expected client SID is nil", ErrUnauthorizedClient)
	}
	f, ok := conn.(interface{ Fd() uintptr })
	if !ok {
		return fmt.Errorf("%w: connection exposes no pipe handle", ErrUnauthorizedClient)
	}
	impProc := lazyImpersonateNamedPipeClient()

	runtime.LockOSThread()
	if r, _, err := impProc.Call(f.Fd()); r == 0 {
		runtime.UnlockOSThread()
		return fmt.Errorf("%w: impersonate pipe client: %v", ErrUnauthorizedClient, err)
	}
	var tok windows.Token
	openErr := windows.OpenThreadToken(windows.CurrentThread(), windows.TOKEN_QUERY, true, &tok)
	if err := windows.RevertToSelf(); err != nil {
		if openErr == nil {
			_ = tok.Close()
		}
		// Keep thread locked so the runtime terminates it instead of reusing an impersonated thread.
		return fmt.Errorf("%w: revert impersonation: %v", ErrUnauthorizedClient, err)
	}
	runtime.UnlockOSThread()
	if openErr != nil {
		return fmt.Errorf("%w: open client thread token: %v", ErrUnauthorizedClient, openErr)
	}
	defer func() { _ = tok.Close() }()

	var level, n uint32
	if err := windows.GetTokenInformation(tok, windows.TokenImpersonationLevel, (*byte)(unsafe.Pointer(&level)), 4, &n); err != nil || level < windows.SecurityIdentification {
		return fmt.Errorf("%w: client token does not allow identification", ErrUnauthorizedClient)
	}
	u, err := tok.GetTokenUser()
	if err != nil {
		return fmt.Errorf("%w: query client token user: %v", ErrUnauthorizedClient, err)
	}
	if u.User.Sid == nil || !u.User.Sid.Equals(expectedSID) {
		return ErrUnauthorizedClient
	}
	if tok.IsElevated() != expectedElevated {
		return fmt.Errorf("%w: client elevated=%v != %v", ErrElevationMismatch, tok.IsElevated(), expectedElevated)
	}
	pid, err := PipeClientPID(conn)
	if err != nil {
		return fmt.Errorf("%w: %v", ErrSessionMismatch, err)
	}
	var sessID uint32
	if err := windows.ProcessIdToSessionId(pid, &sessID); err != nil {
		return fmt.Errorf("%w: query client session: %v", ErrSessionMismatch, err)
	}
	if sessID != expectedSessionID {
		return fmt.Errorf("%w: client session %d != %d", ErrSessionMismatch, sessID, expectedSessionID)
	}
	return nil
}

// HandshakeClient sends a hello frame and verifies the server's hello_ok reply
// matches ProtocolVersion, hello.Elevated, and expectedVersion (when non-empty).
func HandshakeClient(ctx context.Context, conn net.Conn, hello HelloPayload, expectedVersion string) (HelloOKPayload, error) {
	if ctx != nil {
		if deadline, ok := ctx.Deadline(); ok {
			_ = conn.SetDeadline(deadline)
			defer func() { _ = conn.SetDeadline(time.Time{}) }()
		}
	}
	w := NewFrameWriter(conn, ControlMaxFrameBytes)
	r := NewFrameReader(conn, ControlMaxFrameBytes)

	if err := w.WriteFrame(Frame{
		Protocol: ProtocolVersion,
		Type:     TypeHello,
		ID:       "hello",
		Hello:    &hello,
	}); err != nil {
		return HelloOKPayload{}, err
	}
	resp, err := r.ReadFrame()
	if err != nil {
		if errors.Is(err, ErrUnsupportedProtocol) {
			return HelloOKPayload{}, fmt.Errorf("%w: %v", ErrProtocolMismatch, err)
		}
		return HelloOKPayload{}, err
	}
	if resp.Protocol != ProtocolVersion {
		return HelloOKPayload{}, fmt.Errorf("%w: got %d, want %d", ErrProtocolMismatch, resp.Protocol, ProtocolVersion)
	}
	if resp.Type != TypeHelloOK || resp.OK == nil {
		return HelloOKPayload{}, fmt.Errorf("%w: unexpected handshake frame %q", ErrProtocolMismatch, resp.Type)
	}
	if !*resp.OK {
		if resp.Error != "" {
			return HelloOKPayload{}, fmt.Errorf("gateway handshake refused: %s", resp.Error)
		}
		return HelloOKPayload{}, errors.New("gateway handshake refused")
	}
	if resp.HelloOK == nil {
		return HelloOKPayload{}, fmt.Errorf("%w: missing helloOk payload", ErrProtocolMismatch)
	}
	if resp.HelloOK.Elevated != hello.Elevated {
		return HelloOKPayload{}, fmt.Errorf("%w: handshake elevated=%v != %v", ErrElevationMismatch, resp.HelloOK.Elevated, hello.Elevated)
	}
	if expectedVersion != "" && resp.HelloOK.Version != expectedVersion {
		return HelloOKPayload{}, fmt.Errorf("%w: server %q != client %q", ErrVersionMismatch, resp.HelloOK.Version, expectedVersion)
	}
	return *resp.HelloOK, nil
}
