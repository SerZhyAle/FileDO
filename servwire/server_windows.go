//go:build windows

package servwire

import (
	"bytes"
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net"
	"runtime"
	"sync"
	"time"
	"unsafe"

	winio "github.com/Microsoft/go-winio"
	"golang.org/x/sys/windows"
)

const (
	maxClients   = 8
	readTimeout  = 2 * time.Second
	writeTimeout = 30 * time.Second
	fileBlock    = 64 << 10
)

// SecurityDescriptor is the access list of the pipe in SDDL: no network logon,
// SYSTEM in full, and read and write without FILE_CREATE_PIPE_INSTANCE (0x4)
// for the one account. Administrators are deliberately not on it.
func SecurityDescriptor(accountSID string) (string, error) {
	sid, err := windows.StringToSid(accountSID)
	if err != nil {
		return "", fmt.Errorf("servwire: account SID %q: %w", accountSID, err)
	}
	// The parsed SID is written back, so nothing else can enter the text.
	return "D:P(D;;GA;;;NU)(A;;GA;;;SY)(A;;0x12019b;;;" + sid.String() + ")", nil
}

// userSecurityDescriptor is like SecurityDescriptor, except it keeps GRGW so a
// test server running as the account itself (not SYSTEM) can create further
// instances to accept more than one connection.
func userSecurityDescriptor(accountSID string) (string, error) {
	sid, err := windows.StringToSid(accountSID)
	if err != nil {
		return "", fmt.Errorf("servwire: account SID %q: %w", accountSID, err)
	}
	return "D:P(D;;GA;;;NU)(A;;GA;;;SY)(A;;GRGW;;;" + sid.String() + ")", nil
}

// Listen creates the pipe. It fails when the name already exists (first instance
// only), and remote clients are rejected.
func Listen(name, accountSID string) (net.Listener, error) {
	sddl, err := SecurityDescriptor(accountSID)
	if err != nil {
		return nil, err
	}
	return listenWithSDDL(name, sddl)
}

// ListenForTest creates a pipe whose descriptor keeps GRGW for the account, for
// tests whose server runs as the user rather than SYSTEM.
func ListenForTest(name, accountSID string) (net.Listener, error) {
	sddl, err := userSecurityDescriptor(accountSID)
	if err != nil {
		return nil, err
	}
	return listenWithSDDL(name, sddl)
}

func listenWithSDDL(name, sddl string) (net.Listener, error) {
	l, err := winio.ListenPipe(name, &winio.PipeConfig{
		SecurityDescriptor: sddl,
		InputBufferSize:    maxRequest,
		OutputBufferSize:   pipeBuffer,
	})
	if err != nil {
		return nil, err
	}
	return newBoundedListener(l, acceptEnd), nil
}

// boundedListener wraps a winio pipe listener so Close never waits without a
// limit. go-winio v0.6.2 can hang in win32PipeListener.Close when Close races
// with an in-flight ConnectNamedPipe in makeConnectedServerPipe.
type boundedListener struct {
	net.Listener
	closeWait time.Duration
	once      sync.Once
	closeErr  error
}

func newBoundedListener(l net.Listener, wait time.Duration) net.Listener {
	return &boundedListener{Listener: l, closeWait: wait}
}

func (b *boundedListener) Close() error {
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

// Handler answers one valid request. caller is the connected client's
// impersonation token; it is closed when the handler returns.
type Handler func(ctx context.Context, req *Request, caller windows.Token) *Answer

// Server answers the requests of a listener.
type Server struct {
	Handle Handler
	Log    func(format string, args ...any) // nil logs nothing
	// Refused is told of every request refused before Handle, ahead of the
	// answer. op is what the line named, unchecked; "" when it cannot be read.
	Refused func(ctx context.Context, op, refusal string, caller windows.Token)

	// Limits the tests lower; zero is the protocol's own.
	read   time.Duration
	answer int
}

// Serve answers up to 8 clients at a time until ctx ends, then closes the
// listener and waits for the running answers.
func (s *Server) Serve(ctx context.Context, l net.Listener) error {
	var running sync.WaitGroup
	defer running.Wait()
	stop := context.AfterFunc(ctx, func() { l.Close() })
	defer stop()
	slots := make(chan struct{}, maxClients)
	for {
		select {
		case slots <- struct{}{}:
		case <-ctx.Done():
			return nil
		}
		conn, err := accept(ctx, l)
		if err != nil {
			if ctx.Err() != nil {
				return nil
			}
			return fmt.Errorf("servwire: accept: %w", err)
		}
		running.Add(1)
		go func() {
			defer running.Done()
			defer func() { <-slots }()
			defer conn.Close()
			// One bad request must not end the service.
			defer func() {
				if r := recover(); r != nil {
					s.logf("servwire: answer failed: %v", r)
				}
			}()
			s.serveOne(ctx, conn)
		}()
	}
}

// acceptEnd is how long a stopped Serve waits for the listener to close.
const acceptEnd = time.Second

// accept takes the next connection and ends soon after ctx does. go-winio loses
// the close signal of a listener when a client connects and leaves in the same
// moment, and its Accept then waits for one more client: a service that relied
// on Close alone could not be stopped (FILEDO-1276).
func accept(ctx context.Context, l net.Listener) (net.Conn, error) {
	type taken struct {
		conn net.Conn
		err  error
	}
	next := make(chan taken, 1)
	go func() {
		conn, err := l.Accept()
		next <- taken{conn, err}
	}()
	select {
	case t := <-next:
		return t.conn, t.err
	case <-ctx.Done():
	}
	select {
	case t := <-next:
		if t.err == nil {
			t.conn.Close()
		}
	case <-time.After(acceptEnd):
	}
	return nil, ctx.Err()
}

func (s *Server) logf(format string, args ...any) {
	if s.Log != nil {
		s.Log(format, args...)
	}
}

func (s *Server) serveOne(ctx context.Context, conn net.Conn) {
	wait := s.read
	if wait == 0 {
		wait = readTimeout
	}
	if err := conn.SetReadDeadline(time.Now().Add(wait)); err != nil {
		return
	}
	line, err := readRequest(conn)
	bad := errors.Is(err, errBadLine)
	if err != nil && !bad {
		return // a silent or gone client
	}
	ctx = withClientPID(ctx, conn)
	// Impersonation is possible only after data was read from the pipe.
	caller, err := callerToken(conn)
	if bad {
		if err == nil {
			s.refused(ctx, "", RefusalBadRequest, caller)
			caller.Close()
		}
		s.write(conn, Refuse(RefusalBadRequest))
		return
	}
	if err != nil {
		s.logf("servwire: caller token: %v", err)
		return
	}
	defer caller.Close()
	req, refusal := parseRequest(line)
	if refusal != "" {
		s.refused(ctx, lineOp(line), refusal, caller)
		s.write(conn, Refuse(refusal))
		return
	}
	hCtx, stopWatch := ctx, func() {}
	if IsPastOp(req.Op) || IsAdminOp(req.Op) {
		hCtx, stopWatch = watchDisconnect(ctx, conn)
	}
	a := s.Handle(hCtx, req, caller)
	stopWatch()
	if a == nil {
		return
	}
	a.Protocol = Protocol
	if a.Body == nil {
		s.write(conn, a)
		return
	}
	defer a.Body.Close()
	if !a.OK || a.File == nil || a.File.Size < 0 {
		s.write(conn, Refuse(RefusalFailed))
		return
	}
	if s.write(conn, a) {
		s.stream(ctx, conn, a.Body, a.File.Size)
	}
}

// stream sends exactly size bytes and the line with their checksum. The write
// limit holds for each block. After an error nothing more is sent, so the
// client sees fewer bytes than the answer named.
func (s *Server) stream(ctx context.Context, conn net.Conn, body io.Reader, size int64) {
	sum := sha256.New()
	buf := make([]byte, fileBlock)
	for left := size; left > 0; {
		if ctx.Err() != nil {
			return
		}
		block := buf[:min(left, fileBlock)]
		if _, err := io.ReadFull(body, block); err != nil {
			s.logf("servwire: the file could not be read to its end")
			return
		}
		if conn.SetWriteDeadline(time.Now().Add(writeTimeout)) != nil {
			return
		}
		if _, err := conn.Write(block); err != nil {
			return // the caller has gone
		}
		sum.Write(block)
		left -= int64(len(block))
	}
	line, err := json.Marshal(Trailer{OK: true, SHA256: hex.EncodeToString(sum.Sum(nil))})
	if err != nil || conn.SetWriteDeadline(time.Now().Add(writeTimeout)) != nil {
		return
	}
	if _, err := conn.Write(append(line, '\n')); err != nil {
		s.logf("servwire: answer not sent: %v", err)
	}
}

func (s *Server) refused(ctx context.Context, op, refusal string, caller windows.Token) {
	if s.Refused != nil {
		s.Refused(ctx, op, refusal, caller)
	}
}

// lineOp is the operation a refused line names, "" when it names none.
func lineOp(line []byte) string {
	var head struct {
		Op string `json:"op"`
	}
	if json.Unmarshal(line, &head) != nil {
		return ""
	}
	return head.Op
}

type clientPIDKey struct{}

func withClientPID(ctx context.Context, conn net.Conn) context.Context {
	f, ok := conn.(interface{ Fd() uintptr })
	if !ok {
		return ctx
	}
	var pid uint32
	if windows.GetNamedPipeClientProcessId(windows.Handle(f.Fd()), &pid) != nil {
		return ctx
	}
	return context.WithValue(ctx, clientPIDKey{}, pid)
}

// ClientPID is the process number of the connected client in the context of a
// Handler or of Refused; 0 when the pipe did not tell it.
func ClientPID(ctx context.Context) uint32 {
	pid, _ := ctx.Value(clientPIDKey{}).(uint32)
	return pid
}

// watchDisconnect cancels the returned context when conn closes or errors, so a
// long read stops when its caller is gone. stop must be called before writing.
func watchDisconnect(parent context.Context, conn net.Conn) (context.Context, func()) {
	ctx, cancel := context.WithCancel(parent)
	done := make(chan struct{})
	go func() {
		defer close(done)
		var buf [1]byte
		_, err := conn.Read(buf[:])
		if err != nil {
			var ne net.Error
			if !errors.As(err, &ne) || !ne.Timeout() {
				cancel()
			}
		}
	}()
	return ctx, func() {
		_ = conn.SetReadDeadline(time.Unix(1, 0))
		<-done
		_ = conn.SetReadDeadline(time.Time{})
		cancel()
	}
}

// write sends the answer line and reports whether it was sent as given.
func (s *Server) write(conn net.Conn, a *Answer) bool {
	limit := s.answer
	if limit == 0 {
		limit = maxAnswer
	}
	data, whole, err := encodeAnswerBounded(a, limit)
	if err != nil {
		s.logf("servwire: answer: %v", err)
		return false
	}
	if !whole {
		if data, err = json.Marshal(Refuse(RefusalTooLarge)); err != nil {
			return false
		}
		data = append(data, '\n')
	}
	if err := conn.SetWriteDeadline(time.Now().Add(writeTimeout)); err != nil {
		return false
	}
	if _, err := conn.Write(data); err != nil {
		s.logf("servwire: answer not sent: %v", err)
		return false
	}
	return whole
}

// errBadLine is a request that is too long or has something after its line.
var errBadLine = errors.New("servwire: not one request line")

func readRequest(r io.Reader) ([]byte, error) {
	buf := make([]byte, maxRequest+1)
	n := 0
	for n < len(buf) {
		m, err := r.Read(buf[n:])
		if i := bytes.IndexByte(buf[n:n+m], '\n'); i >= 0 {
			end := n + i
			if end+1 != n+m || end+1 > maxRequest {
				return nil, errBadLine
			}
			return buf[:end], nil
		}
		n += m
		if err != nil {
			return nil, err
		}
	}
	return nil, errBadLine
}

func parseRequest(line []byte) (*Request, string) {
	// The number is read first: a newer request may carry members unknown here.
	var head struct {
		Protocol int `json:"protocol"`
	}
	if err := json.Unmarshal(line, &head); err != nil {
		return nil, RefusalBadRequest
	}
	if head.Protocol != Protocol {
		return nil, RefusalProtocol
	}
	dec := json.NewDecoder(bytes.NewReader(line))
	dec.DisallowUnknownFields()
	req := &Request{}
	if err := dec.Decode(req); err != nil {
		return nil, RefusalBadRequest
	}
	if _, err := dec.Token(); err != io.EOF {
		return nil, RefusalBadRequest
	}
	if !req.valid() {
		return nil, RefusalBadRequest
	}
	return req, ""
}

var procImpersonateNamedPipeClient = windows.NewLazySystemDLL("advapi32.dll").NewProc("ImpersonateNamedPipeClient")

// callerToken takes the connected client's token and reverts at once. A client
// that allows no identification yields an error.
func callerToken(conn net.Conn) (windows.Token, error) {
	f, ok := conn.(interface{ Fd() uintptr })
	if !ok {
		return 0, errors.New("the connection exposes no handle")
	}
	runtime.LockOSThread()
	if r, _, err := procImpersonateNamedPipeClient.Call(f.Fd()); r == 0 {
		runtime.UnlockOSThread()
		return 0, fmt.Errorf("impersonate: %w", err)
	}
	var token windows.Token
	openErr := windows.OpenThreadToken(windows.CurrentThread(),
		windows.TOKEN_QUERY|windows.TOKEN_DUPLICATE|windows.TOKEN_IMPERSONATE, true, &token)
	if err := windows.RevertToSelf(); err != nil {
		// The thread stays locked, so it ends with this goroutine.
		if openErr == nil {
			token.Close()
		}
		return 0, fmt.Errorf("revert: %w", err)
	}
	runtime.UnlockOSThread()
	if openErr != nil {
		return 0, fmt.Errorf("open thread token: %w", openErr)
	}
	// An anonymous or unidentified token answers no access question.
	var level, n uint32
	if err := windows.GetTokenInformation(token, windows.TokenImpersonationLevel, (*byte)(unsafe.Pointer(&level)), 4, &n); err != nil || level < windows.SecurityIdentification {
		token.Close()
		return 0, fmt.Errorf("the client allows no identification")
	}
	return token, nil
}
