//go:build windows

package sessionhost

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
	sessionHostPrefix     = "FileDO_SessionHost_"
	sessionPipeBufferSize = 64 * 1024
	pipeAcceptEnd         = time.Second
	pipeBusyWait          = 20 * time.Millisecond

	securitySQOSPresent    = 0x00100000
	securityIdentification = 0x00010000
)

var (
	procWaitNamedPipe              = windows.NewLazySystemDLL("kernel32.dll").NewProc("WaitNamedPipeW")
	procImpersonateNamedPipeClient = windows.NewLazySystemDLL("advapi32.dll").NewProc("ImpersonateNamedPipeClient")
)

// CurrentUserSID returns the current process user SID as both string and *windows.SID.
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

// CurrentSessionID returns the Windows terminal-services session id of this process.
func CurrentSessionID() uint32 {
	var sessionID uint32
	_ = windows.ProcessIdToSessionId(windows.GetCurrentProcessId(), &sessionID)
	return sessionID
}

// stateDirScopeSuffix returns a short deterministic suffix isolating default
// pipe and mutex names when FILEDO_STATE_DIR is explicitly overridden. When
// unset, it returns "" so production names remain unchanged.
func stateDirScopeSuffix() string {
	override := strings.TrimSpace(os.Getenv(statedir.EnvOverride))
	if override == "" {
		return ""
	}
	norm := strings.ToLower(filepath.Clean(override))
	sum := sha256.Sum256([]byte(norm))
	return "_" + hex.EncodeToString(sum[:6])
}

// elevationScopeSuffix keeps the host of an elevated process apart from the
// ordinary one: neither may be started by, or run programs for, the other.
func elevationScopeSuffix() string {
	if windows.GetCurrentProcessToken().IsElevated() {
		return "_elevated"
	}
	return ""
}

// DefaultMutexName returns Local\FileDO_SessionHost_<userSid>_<sessionId>
// (plus "_elevated" in an elevated process, plus a deterministic hash suffix
// when FILEDO_STATE_DIR is set).
func DefaultMutexName() (string, error) {
	sid, _, err := CurrentUserSID()
	if err != nil {
		return "", err
	}
	return `Local\` + sessionHostPrefix + sid + "_" + strconv.FormatUint(uint64(CurrentSessionID()), 10) + elevationScopeSuffix() + stateDirScopeSuffix(), nil
}

// DefaultPipePath returns \\.\pipe\FileDO_SessionHost_<userSid>_<sessionId>
// with the suffixes of DefaultMutexName.
func DefaultPipePath() (string, error) {
	sid, _, err := CurrentUserSID()
	if err != nil {
		return "", err
	}
	return `\\.\pipe\` + sessionHostPrefix + sid + "_" + strconv.FormatUint(uint64(CurrentSessionID()), 10) + elevationScopeSuffix() + stateDirScopeSuffix(), nil
}

// UserPipeSDDL builds the private named-pipe security descriptor denying
// Network logon, granting SYSTEM full access, and granting read/write (GRGW,
// required so the same-user host process can accept multiple instances) solely
// to accountSID. The owner is named, because Windows makes the Administrators
// group the owner of what an elevated process creates and the client then
// refuses the pipe. An elevated host also takes the High label, so that an
// ordinary process of the same account cannot run programs through it.
func UserPipeSDDL(accountSID string) (string, error) {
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

// HostMutex holds ownership of the single-instance per-user per-session mutex.
// Ownership stays pinned to one dedicated OS thread so Release works safely
// from any goroutine and duplicate acquisitions inside the same process are
// rejected instead of succeeding re-entrantly.
type HostMutex struct {
	key       string
	releaseCh chan struct{}
	doneCh    chan error
	once      sync.Once
	releaseEr error
}

var (
	hostMutexRegistryMu sync.Mutex
	hostMutexRegistry   = map[string]struct{}{}
)

// AcquireHostMutex acquires the named Windows mutex without waiting. If another
// live process (or another HostMutex in this process) already owns it,
// ErrHostAlreadyRunning is returned.
func AcquireHostMutex(name string) (*HostMutex, error) {
	if name == "" {
		return nil, errors.New("mutex name must not be empty")
	}
	key := strings.ToLower(name)
	hostMutexRegistryMu.Lock()
	if _, exists := hostMutexRegistry[key]; exists {
		hostMutexRegistryMu.Unlock()
		return nil, ErrHostAlreadyRunning
	}
	hostMutexRegistry[key] = struct{}{}
	hostMutexRegistryMu.Unlock()

	releaseRegistry := func() {
		hostMutexRegistryMu.Lock()
		delete(hostMutexRegistry, key)
		hostMutexRegistryMu.Unlock()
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
			acquiredCh <- ErrHostAlreadyRunning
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
	return &HostMutex{
		key:       key,
		releaseCh: releaseCh,
		doneCh:    doneCh,
	}, nil
}

// Release releases mutex ownership and closes the handle. Calling it more than
// once is safe.
func (m *HostMutex) Release() error {
	if m == nil {
		return nil
	}
	m.once.Do(func() {
		close(m.releaseCh)
		m.releaseEr = <-m.doneCh
	})
	return m.releaseEr
}

// ListenUserPipe creates a private local Windows named pipe listener with
// same-user SDDL denying Network logon and wraps Close with a bounded timeout
// so go-winio v0.6.2 close races cannot hang shutdown.
func ListenUserPipe(pipePath, accountSID string) (net.Listener, error) {
	if pipePath == "" {
		return nil, errors.New("pipe path must not be empty")
	}
	sddl, err := UserPipeSDDL(accountSID)
	if err != nil {
		return nil, err
	}
	l, err := winio.ListenPipe(pipePath, &winio.PipeConfig{
		SecurityDescriptor: sddl,
		InputBufferSize:    sessionPipeBufferSize,
		OutputBufferSize:   sessionPipeBufferSize,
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

// acceptPipeWithContext accepts one pipe connection and returns soon after ctx
// is cancelled even if go-winio loses the listener close wakeup.
func acceptPipeWithContext(ctx context.Context, l net.Listener) (net.Conn, error) {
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

// dialUserPipe connects to a local named pipe with SECURITY_IDENTIFICATION SQOS
// (never go-winio's anonymous default) and verifies the pipe server owner before
// returning the connection.
func dialUserPipe(ctx context.Context, pipePath string, ownerCheck func(net.Conn) bool) (net.Conn, error) {
	name, err := windows.UTF16PtrFromString(pipePath)
	if err != nil {
		return nil, err
	}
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
			_, _, _ = procWaitNamedPipe.Call(uintptr(unsafe.Pointer(name)), uintptr(pipeBusyWait.Milliseconds()))
			continue
		}
		if err != nil {
			if errors.Is(err, windows.ERROR_FILE_NOT_FOUND) ||
				errors.Is(err, windows.ERROR_PATH_NOT_FOUND) ||
				errors.Is(err, os.ErrNotExist) {
				return nil, ErrHostNotRunning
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
		if ownerCheck != nil && !ownerCheck(conn) {
			_ = conn.Close()
			return nil, ErrWrongPipeOwner
		}
		return conn, nil
	}
}

func defaultOwnerCheck(expectedSID *windows.SID) func(net.Conn) bool {
	return func(conn net.Conn) bool {
		return servwire.PipeOwnerIs(conn, expectedSID)
	}
}

func pipeClientPID(conn net.Conn) uint32 {
	f, ok := conn.(interface{ Fd() uintptr })
	if !ok {
		return 0
	}
	var pid uint32
	if windows.GetNamedPipeClientProcessId(windows.Handle(f.Fd()), &pid) != nil {
		return 0
	}
	return pid
}

// verifyPipeClientSID impersonates the connected pipe client long enough to
// read its token SID and verify it matches expectedSID. Must be called only
// after at least one read from conn.
func verifyPipeClientSID(conn net.Conn, expectedSID *windows.SID) error {
	if expectedSID == nil {
		return errors.New("expected client SID is nil")
	}
	f, ok := conn.(interface{ Fd() uintptr })
	if !ok {
		return errors.New("connection exposes no pipe handle")
	}
	runtime.LockOSThread()
	if r, _, err := procImpersonateNamedPipeClient.Call(f.Fd()); r == 0 {
		runtime.UnlockOSThread()
		return fmt.Errorf("impersonate pipe client: %w", err)
	}
	var tok windows.Token
	openErr := windows.OpenThreadToken(windows.CurrentThread(), windows.TOKEN_QUERY, true, &tok)
	if err := windows.RevertToSelf(); err != nil {
		if openErr == nil {
			_ = tok.Close()
		}
		return fmt.Errorf("revert impersonation: %w", err)
	}
	runtime.UnlockOSThread()
	if openErr != nil {
		return fmt.Errorf("open client thread token: %w", openErr)
	}
	defer tok.Close()

	var level, n uint32
	if err := windows.GetTokenInformation(tok, windows.TokenImpersonationLevel, (*byte)(unsafe.Pointer(&level)), 4, &n); err != nil || level < windows.SecurityIdentification {
		return errors.New("client token does not allow identification")
	}
	u, err := tok.GetTokenUser()
	if err != nil {
		return fmt.Errorf("query client token user: %w", err)
	}
	if u.User.Sid == nil || !u.User.Sid.Equals(expectedSID) {
		return errors.New("client SID does not match host user")
	}
	return nil
}
