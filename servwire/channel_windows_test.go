//go:build windows

package servwire

import (
	"context"
	"errors"
	"fmt"
	"io"
	"net"
	"os"
	"strings"
	"sync/atomic"
	"testing"
	"time"
	"unsafe"

	winio "github.com/Microsoft/go-winio"
	"golang.org/x/sys/windows"
)

var pipes atomic.Int32

func pipeName() string {
	return fmt.Sprintf(`\\.\pipe\servwire-test-%d-%d-%d`, os.Getpid(), time.Now().UnixNano(), pipes.Add(1))
}

func selfSID(t *testing.T) string {
	t.Helper()
	u, err := windows.GetCurrentProcessToken().GetTokenUser()
	if err != nil {
		t.Fatal(err)
	}
	return u.User.Sid.String()
}

// serve starts a server on a pipe of its own and returns the pipe's name.
func serve(t *testing.T, s *Server) string {
	t.Helper()
	name := pipeName()
	l, err := ListenForTest(name, selfSID(t))
	if err != nil {
		t.Fatal(err)
	}
	ctx, cancel := context.WithCancel(context.Background())
	done := make(chan error, 1)
	go func() { done <- s.Serve(ctx, l) }()
	t.Cleanup(func() {
		cancel()
		select {
		case err := <-done:
			if err != nil {
				t.Errorf("serve: %v", err)
			}
		case <-time.After(2 * time.Second):
			// go-winio v0.6.2 loses a close that races an accept (fmsworker tests).
			t.Log("the server did not stop within 2 s; left to process exit")
		}
	})
	return name
}

// closeListener closes a test pipe listener with a bounded wait. go-winio v0.6.2
// can hang in win32PipeListener.Close when Close races with ConnectNamedPipe.
// Each test uses a unique pipe name, so a stuck Close is logged and left to
// process exit instead of hanging the test run.
func closeListener(t *testing.T, l net.Listener) {
	t.Helper()
	done := make(chan struct{})
	go func() {
		_ = l.Close()
		close(done)
	}()
	timer := time.NewTimer(acceptEnd)
	defer timer.Stop()
	select {
	case <-done:
	case <-timer.C:
		t.Log("pipe listener Close did not return within 1 s (go-winio close race); left to process exit")
	}
}

// client is one whose machine facts say that this process is the service.
func client(name string) *Client {
	return &Client{pipe: name, facts: identity{
		pipePID:    pipeServerPID,
		servicePID: func() (uint32, error) { return uint32(os.Getpid()), nil },
	}}
}

func ctx(t *testing.T) context.Context {
	c, cancel := context.WithTimeout(context.Background(), 3*time.Second)
	t.Cleanup(cancel)
	return c
}

func status(t *testing.T) *Server {
	return &Server{Handle: func(_ context.Context, req *Request, caller windows.Token) *Answer {
		u, err := caller.GetTokenUser()
		if err != nil {
			t.Errorf("caller token: %v", err)
			return Refuse(RefusalBadRequest)
		}
		return &Answer{OK: true, Status: &Status{Volumes: []Volume{{Root: u.User.Sid.String(), State: req.Op}}}}
	}}
}

func goesOn(t *testing.T, name string) {
	t.Helper()
	a, err := client(name).Call(ctx(t), Request{Op: OpStatus})
	if err != nil {
		t.Fatalf("the server stopped serving: %v", err)
	}
	if v := a.Status.Volumes[0]; v.Root != selfSID(t) || v.State != OpStatus {
		t.Fatalf("answer %+v", v)
	}
}

func TestSecurityDescriptor(t *testing.T) {
	got, err := SecurityDescriptor("S-1-5-21-1-2-3-1001")
	if err != nil {
		t.Fatal(err)
	}
	if want := "D:P(D;;GA;;;NU)(A;;GA;;;SY)(A;;0x12019b;;;S-1-5-21-1-2-3-1001)"; got != want {
		t.Fatalf("got %s, want %s", got, want)
	}
	if _, err := SecurityDescriptor("S-1-5-21-1)(A;;GA;;;WD"); err == nil {
		t.Fatal("a text that is no SID was accepted")
	}
	gotTest, err := userSecurityDescriptor("S-1-5-21-1-2-3-1001")
	if err != nil {
		t.Fatal(err)
	}
	if want := "D:P(D;;GA;;;NU)(A;;GA;;;SY)(A;;GRGW;;;S-1-5-21-1-2-3-1001)"; gotTest != want {
		t.Fatalf("test descriptor got %s, want %s", gotTest, want)
	}
}

func TestSecondInstanceRefusedUnderServiceDescriptor(t *testing.T) {
	sid := selfSID(t)
	check := func(sddl string, wantRefused bool) {
		t.Helper()
		name := pipeName()
		l, err := winio.ListenPipe(name, &winio.PipeConfig{SecurityDescriptor: sddl})
		if err != nil {
			t.Fatal(err)
		}
		defer closeListener(t, l)
		p, err := windows.UTF16PtrFromString(name)
		if err != nil {
			t.Fatal(err)
		}
		// Plain CreateNamedPipe without FILE_FLAG_FIRST_PIPE_INSTANCE checks the DACL's 0x4 bit.
		h, err := windows.CreateNamedPipe(p,
			windows.PIPE_ACCESS_DUPLEX,
			windows.PIPE_TYPE_BYTE|windows.PIPE_READMODE_BYTE|windows.PIPE_WAIT,
			windows.PIPE_UNLIMITED_INSTANCES,
			4096, 4096, 0, nil)
		if wantRefused {
			if err == nil {
				windows.CloseHandle(h)
				t.Fatalf("second pipe instance was created under %s", sddl)
			}
			if !errors.Is(err, windows.ERROR_ACCESS_DENIED) {
				t.Fatalf("second pipe instance error = %v, want ERROR_ACCESS_DENIED", err)
			}
			return
		}
		if err != nil {
			t.Fatalf("second pipe instance under test descriptor failed: %v", err)
		}
		windows.CloseHandle(h)
	}
	sddl, err := SecurityDescriptor(sid)
	if err != nil {
		t.Fatal(err)
	}
	check(sddl, true)
	testSDDL, err := userSecurityDescriptor(sid)
	if err != nil {
		t.Fatal(err)
	}
	check(testSDDL, false)
}

func TestSecondListenerIsRefused(t *testing.T) {
	name := serve(t, status(t))
	if l, err := Listen(name, selfSID(t)); err == nil {
		closeListener(t, l)
		t.Fatal("the same name was opened twice")
	}
}

// send writes raw bytes as a client would and returns all the server said.
func send(t *testing.T, name, data string) string {
	t.Helper()
	conn, err := winio.DialPipeAccessImpLevel(ctx(t), name, windows.GENERIC_READ|windows.GENERIC_WRITE, winio.PipeImpLevelIdentification)
	if err != nil {
		t.Fatal(err)
	}
	defer conn.Close()
	if err := conn.SetDeadline(time.Now().Add(3 * time.Second)); err != nil {
		t.Fatal(err)
	}
	if data != "" {
		// A request over the limit is not read to its end, so the write runs aside.
		go conn.Write([]byte(data))
	}
	got, err := io.ReadAll(conn)
	if errors.Is(err, winio.ErrTimeout) {
		t.Fatal("the server neither answered nor cut off")
	}
	return string(got)
}

func TestBadRequestsAreRefused(t *testing.T) {
	s := status(t)
	s.read = 200 * time.Millisecond
	name := serve(t, s)
	ok := `{"protocol":1,"op":"status"}`
	cases := []struct{ title, data, want string }{
		{"unknown operation", `{"protocol":1,"op":"delete","path":"C:\\x"}` + "\n", RefusalBadRequest},
		{"unknown member", `{"protocol":1,"op":"status","command":"x"}` + "\n", RefusalBadRequest},
		{"member of another operation", `{"protocol":1,"op":"status","path":"C:\\"}` + "\n", RefusalBadRequest},
		{"unknown protocol", `{"protocol":2,"op":"status","new":1}` + "\n", RefusalProtocol},
		{"two values on the line", ok + ok + "\n", RefusalBadRequest},
		{"second line", ok + "\n" + ok + "\n", RefusalBadRequest},
		{"over 64 KiB", `{"protocol":1,"op":"sizes","path":"` + strings.Repeat("a", 70<<10) + "\"}\n", RefusalBadRequest},
		{"silent client", "", ""},
		{"half a line", ok, ""},
	}
	for _, c := range cases {
		t.Run(c.title, func(t *testing.T) {
			got := send(t, name, c.data)
			if c.want == "" && got != "" || c.want != "" && !strings.Contains(got, `"ok":false,"refusal":"`+c.want+`"`) {
				t.Fatalf("got %q, want refusal %q", got, c.want)
			}
			goesOn(t, name)
		})
	}
}

func TestAnonymousClientGetsNoAnswer(t *testing.T) {
	name := serve(t, status(t))
	conn, err := winio.DialPipeContext(ctx(t), name) // go-winio's default level is anonymous
	if err != nil {
		t.Fatal(err)
	}
	defer conn.Close()
	conn.SetDeadline(time.Now().Add(3 * time.Second))
	if _, err := conn.Write([]byte(`{"protocol":1,"op":"status"}` + "\n")); err != nil {
		t.Fatal(err)
	}
	got, err := io.ReadAll(conn)
	if len(got) != 0 || errors.Is(err, winio.ErrTimeout) {
		t.Fatalf("got %q, %v", got, err)
	}
	goesOn(t, name)
}

func TestAnswerTooLarge(t *testing.T) {
	s := status(t)
	s.answer = 40
	name := serve(t, s)
	a, err := client(name).Call(ctx(t), Request{Op: OpStatus})
	if !errors.Is(err, ErrRefused) || a == nil || a.Refusal != RefusalTooLarge {
		t.Fatalf("answer %+v, %v", a, err)
	}
}

func TestServerCheck(t *testing.T) {
	self := uint32(os.Getpid())
	unreadable := errors.New("access denied")
	cases := []struct {
		title   string
		service func() (uint32, error)
		pipe    func(net.Conn) (uint32, error)
		pass    bool
	}{
		{"the service's own process", func() (uint32, error) { return self, nil }, pipeServerPID, true},
		{"another process", func() (uint32, error) { return self + 4, nil }, pipeServerPID, false},
		{"no service", func() (uint32, error) { return 0, nil }, pipeServerPID, false},
		{"unreadable service", func() (uint32, error) { return self, unreadable }, pipeServerPID, false},
		{"unreadable pipe", func() (uint32, error) { return self, nil }, func(net.Conn) (uint32, error) { return 0, unreadable }, false},
	}
	for _, c := range cases {
		t.Run(c.title, func(t *testing.T) {
			name := pipeName()
			raw, err := winio.ListenPipe(name, nil)
			if err != nil {
				t.Fatal(err)
			}
			l := newBoundedListener(raw, acceptEnd)
			defer l.Close()
			read := make(chan int, 1)
			go func() {
				conn, err := l.Accept()
				if err != nil {
					read <- -1
					return
				}
				defer conn.Close()
				buf := make([]byte, 256)
				n, _ := conn.Read(buf)
				if n > 0 {
					conn.Write([]byte(`{"protocol":1,"ok":true}` + "\n"))
				}
				read <- n
			}()
			cl := &Client{pipe: name, facts: identity{pipePID: c.pipe, servicePID: c.service}}
			_, err = cl.Call(ctx(t), Request{Op: OpStatus})
			if c.pass != (err == nil) || !c.pass && !errors.Is(err, ErrUntrustedServer) {
				t.Fatalf("err = %v", err)
			}
			if !c.pass {
				// A client that left before the server took the connection is
				// skipped by Accept, which then waits for the next one.
				go l.Close()
			}
			select {
			case n := <-read:
				if !c.pass && n > 0 {
					t.Fatalf("%d bytes reached a server that failed the check", n)
				}
			case <-time.After(2 * time.Second):
				// go-winio can lose the close signal (see accept): then no
				// connection was taken, and nothing reached the server.
				if c.pass {
					t.Fatal("the server saw no end of the connection")
				}
			}
		})
	}
}

// A listener whose close signal was lost must not keep the service running.
type deafListener struct{ net.Listener }

func (deafListener) Accept() (net.Conn, error) { select {} }
func (deafListener) Close() error              { select {} }

func TestServeEndsWithADeafListener(t *testing.T) {
	stop, cancel := context.WithCancel(context.Background())
	ended := make(chan error, 1)
	go func() { ended <- (&Server{}).Serve(stop, deafListener{}) }()
	cancel()
	select {
	case err := <-ended:
		if err != nil {
			t.Fatal(err)
		}
	case <-time.After(acceptEnd + 2*time.Second):
		t.Fatal("Serve did not end")
	}
}

func TestBoundedListenerCloseDoesNotHang(t *testing.T) {
	const bound = 50 * time.Millisecond
	l := newBoundedListener(deafListener{}, bound)
	start := time.Now()
	if err := l.Close(); err != nil {
		t.Fatalf("first Close: %v", err)
	}
	if elapsed := time.Since(start); elapsed < bound/2 || elapsed > time.Second {
		t.Fatalf("first Close took %v, expected near %v", elapsed, bound)
	}
	start = time.Now()
	if err := l.Close(); err != nil {
		t.Fatalf("second Close: %v", err)
	}
	if elapsed := time.Since(start); elapsed > 50*time.Millisecond {
		t.Fatalf("second Close took %v, expected immediate return", elapsed)
	}
}

// A program without administrator rights cannot give its pipe the owner that the
// client takes for the service's.
func TestSystemOwned(t *testing.T) {
	name := pipeName()
	l, err := winio.ListenPipe(name, nil)
	if err != nil {
		t.Fatal(err)
	}
	defer closeListener(t, l)
	go func() {
		if conn, err := l.Accept(); err == nil {
			defer conn.Close()
			_, _ = conn.Read(make([]byte, 1))
		}
	}()
	conn, err := dial(ctx(t), name)
	if err != nil {
		t.Fatal(err)
	}
	defer conn.Close()
	if got, want := systemOwned(conn), windows.GetCurrentProcessToken().IsElevated(); got != want {
		t.Errorf("system owned = %v, elevated = %v", got, want)
	}
}

func TestOwnedBySystem(t *testing.T) {
	for sddl, want := range map[string]bool{"O:SY": true, "O:BA": true, "O:BAG:SYD:(A;;GA;;;WD)": true,
		"O:BU": false, "O:LS": false, "O:WD": false, "O:S-1-5-21-1-2-3-544": false, "G:SY": false, "O:S-1-5-180": false} {
		sd, err := windows.SecurityDescriptorFromString(sddl)
		if err != nil {
			t.Fatal(err)
		}
		b := make([]byte, 256)
		copy(b, unsafe.Slice((*byte)(unsafe.Pointer(sd)), sd.Length()))
		if got := ownedBySystem(b); got != want {
			t.Errorf("%s: %v", sddl, got)
		}
	}
}

func TestTrustedServiceDescriptor(t *testing.T) {
	cases := []struct {
		sddl string
		want bool
	}{
		{"O:SYD:P(D;;GA;;;NU)(A;;GA;;;SY)(A;;0x12019b;;;S-1-5-21-1-2-3-1001)", true},
		{"O:BAD:P(D;;GA;;;NU)(A;;GA;;;SY)(A;;0x12019b;;;S-1-5-21-1-2-3-1001)", true},
		{"O:SYD:P(D;;GA;;;NU)(A;;GA;;;SY)(A;;GRGW;;;S-1-5-21-1-2-3-1001)", false},
		{"O:SYD:P(A;;0x4;;;S-1-5-21-1-2-3-1001)", false},
		{"O:SYD:P(A;;GW;;;S-1-5-21-1-2-3-1001)", false},
		{"O:SYD:P(A;;GA;;;S-1-5-21-1-2-3-1001)", false},
		{"O:SYD:P(A;;GA;;;BA)(A;;0x12019b;;;WD)", true},
		{"O:SYD:P(D;;0x4;;;S-1-5-21-1-2-3-1001)(A;;0x12019b;;;S-1-5-21-1-2-3-1001)", true},
		{"O:SY", false},
		{"O:S-1-5-21-1-2-3-1001D:P(A;;0x12019b;;;S-1-5-21-1-2-3-1001)", false},
	}
	for _, c := range cases {
		sd, err := windows.SecurityDescriptorFromString(c.sddl)
		if err != nil {
			t.Fatalf("%s: %v", c.sddl, err)
		}
		b := make([]byte, 256)
		copy(b, unsafe.Slice((*byte)(unsafe.Pointer(sd)), sd.Length()))
		if got := trustedServiceDescriptor(b); got != c.want {
			t.Errorf("%s: got %v, want %v", c.sddl, got, c.want)
		}
	}
	// A NULL DACL (SE_DACL_PRESENT with offset 0) must not be trusted.
	sd, err := windows.SecurityDescriptorFromString("O:SY")
	if err != nil {
		t.Fatal(err)
	}
	nullDACL := make([]byte, 256)
	copy(nullDACL, unsafe.Slice((*byte)(unsafe.Pointer(sd)), sd.Length()))
	nullDACL[2] |= seDACLPresent
	if trustedServiceDescriptor(nullDACL) {
		t.Error("NULL DACL was trusted")
	}
	if trustedServiceDescriptor(nullDACL[:10]) {
		t.Error("truncated descriptor was trusted")
	}
}

func TestClientRejectsRogueSecondInstance(t *testing.T) {
	// With the old GRGW descriptor, trustedServiceDescriptor returns false so the
	// client falls back to the process check and rejects a rogue PID on both Call
	// and LockedFile.
	oldSD, err := windows.SecurityDescriptorFromString("O:SYD:P(D;;GA;;;NU)(A;;GA;;;SY)(A;;GRGW;;;S-1-5-21-1-2-3-1001)")
	if err != nil {
		t.Fatal(err)
	}
	raw := make([]byte, 256)
	copy(raw, unsafe.Slice((*byte)(unsafe.Pointer(oldSD)), oldSD.Length()))
	name := pipeName()
	l, err := ListenForTest(name, selfSID(t))
	if err != nil {
		t.Fatal(err)
	}
	defer closeListener(t, l)
	go func() {
		for {
			conn, err := l.Accept()
			if err != nil {
				return
			}
			conn.Close()
		}
	}()
	c := &Client{pipe: name, facts: identity{
		systemOwned: func(net.Conn) bool { return trustedServiceDescriptor(raw) },
		pipePID:     func(net.Conn) (uint32, error) { return uint32(os.Getpid()) + 4, nil },
		servicePID:  func() (uint32, error) { return uint32(os.Getpid()), nil },
	}}
	if _, err := c.Call(ctx(t), Request{Op: OpStatus}); !errors.Is(err, ErrUntrustedServer) {
		t.Fatalf("Call err = %v, want ErrUntrustedServer", err)
	}
	if _, _, err := c.LockedFile(ctx(t), lockedRequest()); !errors.Is(err, ErrUntrustedServer) {
		t.Fatalf("LockedFile err = %v, want ErrUntrustedServer", err)
	}
}

func TestPipeOwnerIs(t *testing.T) {
	u, err := windows.GetCurrentProcessToken().GetTokenUser()
	if err != nil {
		t.Fatal(err)
	}
	other, err := windows.StringToSid("S-1-5-21-1-2-3-9999")
	if err != nil {
		t.Fatal(err)
	}
	name := pipeName()
	l, err := ListenForTest(name, u.User.Sid.String())
	if err != nil {
		t.Fatal(err)
	}
	defer closeListener(t, l)
	go func() {
		if conn, err := l.Accept(); err == nil {
			defer conn.Close()
			_, _ = conn.Read(make([]byte, 1))
		}
	}()
	conn, err := dial(ctx(t), name)
	if err != nil {
		t.Fatal(err)
	}
	defer conn.Close()
	// An elevated process makes the pipe in the name of the Administrators group.
	admins, err := windows.CreateWellKnownSid(windows.WinBuiltinAdministratorsSid)
	if err != nil {
		t.Fatal(err)
	}
	if !PipeOwnerIs(conn, u.User.Sid, admins) {
		t.Error("PipeOwnerIs(conn, self, admins) = false, want true")
	}
	if PipeOwnerIs(conn, other) {
		t.Error("PipeOwnerIs(conn, other) = true, want false")
	}
	if PipeOwnerIs(conn) {
		t.Error("PipeOwnerIs(conn) with no SIDs = true, want false")
	}
}

// A pipe whose one end is taken is waited for, no longer than the context lives.
func TestDialWaitsForABusyPipe(t *testing.T) {
	name := pipeName()
	l, err := winio.ListenPipe(name, nil)
	if err != nil {
		t.Fatal(err)
	}
	defer closeListener(t, l)
	accept := make(chan struct{})
	go func() {
		for range accept {
			if conn, err := l.Accept(); err == nil {
				defer conn.Close()
			}
		}
	}()
	accept <- struct{}{}
	first, err := dial(ctx(t), name)
	if err != nil {
		t.Fatal(err)
	}
	defer first.Close()
	short, cancel := context.WithTimeout(ctx(t), 60*time.Millisecond)
	defer cancel()
	if _, err := dial(short, name); !errors.Is(err, context.DeadlineExceeded) {
		t.Errorf("busy: %v", err)
	}
	time.AfterFunc(30*time.Millisecond, func() { accept <- struct{}{} })
	second, err := dial(ctx(t), name)
	if err != nil {
		t.Fatal(err)
	}
	second.Close()
	close(accept)
}
