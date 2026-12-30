//go:build windows

package gateway

import (
	"context"
	"encoding/binary"
	"errors"
	"fmt"
	"net"
	"os"
	"os/exec"
	"strings"
	"sync/atomic"
	"testing"
	"time"
	"unsafe"

	"golang.org/x/sys/windows"

	"filedo/statedir"
)

const mutexHelperEnv = "FILEDO_GATEWAY_TEST_MUTEX_HELPER"

var testPipeSeq atomic.Uint64

func uniqueGatewayNames(t *testing.T) (pipePath, mutexName string) {
	t.Helper()
	seq := testPipeSeq.Add(1)
	tag := fmt.Sprintf("Test_%d_%d_%d", os.Getpid(), time.Now().UnixNano(), seq)
	return `\\.\pipe\FileDO_Gateway_` + tag, `Local\FileDO_Gateway_` + tag
}

func TestGatewayPipeNamingAndSDDL(t *testing.T) {
	sid := "S-1-5-21-1000-2000-3000-1001"
	p0 := PipePathFor(sid, 2, false, "")
	p1 := PipePathFor(sid, 2, true, "")
	if p0 != `\\.\pipe\FileDO_Gateway_S-1-5-21-1000-2000-3000-1001_2_e0` {
		t.Fatalf("unexpected non-elevated pipe path: %q", p0)
	}
	if p1 != `\\.\pipe\FileDO_Gateway_S-1-5-21-1000-2000-3000-1001_2_e1` {
		t.Fatalf("unexpected elevated pipe path: %q", p1)
	}
	if p0 == p1 {
		t.Fatal("e0 and e1 pipe paths must differ")
	}

	m0 := MutexNameFor(sid, 2, false, "")
	if m0 != `Local\FileDO_Gateway_S-1-5-21-1000-2000-3000-1001_2_e0` {
		t.Fatalf("unexpected mutex name: %q", m0)
	}

	pHashA := PipePathFor(sid, 2, false, `C:\Temp\StateA\`)
	pHashB := PipePathFor(sid, 2, false, `c:\temp\statea`)
	if pHashA != pHashB {
		t.Fatalf("state hash must normalize case/clean path: %q vs %q", pHashA, pHashB)
	}
	if !strings.HasPrefix(pHashA, p0+"_") {
		t.Fatalf("expected hash suffix on %q, got %q", p0, pHashA)
	}

	t.Setenv(statedir.EnvOverride, `C:\Custom\GatewayState`)
	dp, err := DefaultPipePath()
	if err != nil {
		t.Fatalf("DefaultPipePath failed: %v", err)
	}
	dm, err := DefaultMutexName()
	if err != nil {
		t.Fatalf("DefaultMutexName failed: %v", err)
	}
	if !strings.HasPrefix(dp, `\\.\pipe\FileDO_Gateway_`) || !strings.HasPrefix(dm, `Local\FileDO_Gateway_`) {
		t.Fatalf("unexpected default names: pipe=%q mutex=%q", dp, dm)
	}
	if !strings.HasSuffix(dp, StateDirScopeSuffix(`C:\Custom\GatewayState`)) {
		t.Fatalf("DefaultPipePath missing state hash suffix: %q", dp)
	}

	sddl, err := PipeSDDL(sid)
	if err != nil {
		t.Fatalf("PipeSDDL failed: %v", err)
	}
	wantSDDL := "O:" + sid + "D:P(D;;GA;;;NU)(A;;GA;;;SY)(A;;GRGW;;;" + sid + ")"
	if windows.GetCurrentProcessToken().IsElevated() {
		wantSDDL += "S:(ML;;NWNR;;;HI)"
	}
	if sddl != wantSDDL {
		t.Fatalf("SDDL=%q, want %q", sddl, wantSDDL)
	}
	if _, err := PipeSDDL("not-a-sid"); err == nil {
		t.Fatal("expected PipeSDDL to reject invalid SID")
	}
}

func TestAcquireMutexInProcessAndCrossProcess(t *testing.T) {
	if name := os.Getenv(mutexHelperEnv); name != "" {
		m, err := AcquireMutex(name)
		if errors.Is(err, ErrAlreadyRunning) {
			os.Exit(42)
		}
		if err != nil {
			fmt.Fprintf(os.Stderr, "helper unexpected error: %v\n", err)
			os.Exit(43)
		}
		_ = m.Release()
		os.Exit(0)
	}

	_, mutexName := uniqueGatewayNames(t)
	m, err := AcquireMutex(mutexName)
	if err != nil {
		t.Fatalf("first AcquireMutex failed: %v", err)
	}
	if _, err := AcquireMutex(mutexName); !errors.Is(err, ErrAlreadyRunning) {
		t.Fatalf("expected ErrAlreadyRunning in-process, got %v", err)
	}

	// Cross-process contention check via re-invoking this test binary.
	exe, err := os.Executable()
	if err != nil {
		t.Fatalf("os.Executable failed: %v", err)
	}
	cmd := exec.Command(exe, "-test.run=^TestAcquireMutexInProcessAndCrossProcess$")
	cmd.Env = append(os.Environ(), mutexHelperEnv+"="+mutexName)
	out, err := cmd.CombinedOutput()
	var exitErr *exec.ExitError
	if !errors.As(err, &exitErr) || exitErr.ExitCode() != 42 {
		t.Fatalf("expected helper exit 42 (ErrAlreadyRunning), got err=%v out=%s", err, string(out))
	}

	if err := m.Release(); err != nil {
		t.Fatalf("Release failed: %v", err)
	}
	// Release must be idempotent.
	if err := m.Release(); err != nil {
		t.Fatalf("second Release failed: %v", err)
	}
	// Re-acquire succeeds after release.
	m2, err := AcquireMutex(mutexName)
	if err != nil {
		t.Fatalf("re-acquire after release failed: %v", err)
	}
	if err := m2.Release(); err != nil {
		t.Fatalf("m2.Release failed: %v", err)
	}
}

func TestPipeRoundTripVerifyAndZeroNetworkPorts(t *testing.T) {
	id, err := CurrentIdentity()
	if err != nil {
		t.Fatalf("CurrentIdentity failed: %v", err)
	}
	pipePath, _ := uniqueGatewayNames(t)
	portsBefore := countListeningSocketsForPID(t, uint32(os.Getpid()))

	ln, err := ListenPipe(pipePath, id.UserSID)
	if err != nil {
		t.Fatalf("ListenPipe failed: %v", err)
	}
	defer func() { _ = ln.Close() }()

	if portsAfter := countListeningSocketsForPID(t, uint32(os.Getpid())); portsAfter != portsBefore {
		t.Fatalf("ListenPipe opened network sockets: before=%d after=%d", portsBefore, portsAfter)
	}

	ctx, cancel := context.WithTimeout(context.Background(), 3*time.Second)
	defer cancel()

	serverErr := make(chan error, 1)
	go func() {
		conn, err := AcceptWithContext(ctx, ln)
		if err != nil {
			serverErr <- err
			return
		}
		defer func() { _ = conn.Close() }()

		fr := NewFrameReader(conn, ControlMaxFrameBytes)
		fw := NewFrameWriter(conn, ControlMaxFrameBytes)

		hello, err := fr.ReadFrame()
		if err != nil {
			serverErr <- err
			return
		}
		if err := VerifyPipeClient(conn, id.SID, id.SessionID, id.Elevated); err != nil {
			serverErr <- err
			return
		}
		if err := fw.WriteFrame(Frame{
			Protocol: ProtocolVersion,
			Type:     TypeHelloOK,
			ID:       hello.ID,
			OK:       BoolPtr(true),
			HelloOK: &HelloOKPayload{
				Version:   "2612291200",
				ServerPID: uint32(os.Getpid()),
				Elevated:  id.Elevated,
			},
		}); err != nil {
			serverErr <- err
			return
		}
		ping, err := fr.ReadFrame()
		if err != nil {
			serverErr <- err
			return
		}
		if ping.Type != TypePing {
			serverErr <- fmt.Errorf("expected ping, got %s", ping.Type)
			return
		}
		serverErr <- fw.WriteFrame(Frame{
			Protocol:    ProtocolVersion,
			Type:        TypePong,
			ID:          ping.ID,
			OK:          BoolPtr(true),
			TimestampMs: ping.TimestampMs,
			ServerPID:   os.Getpid(),
		})
	}()

	opts, err := DefaultDialOptions()
	if err != nil {
		t.Fatalf("DefaultDialOptions failed: %v", err)
	}
	conn, err := DialPipe(ctx, pipePath, opts)
	if err != nil {
		t.Fatalf("DialPipe failed: %v", err)
	}
	defer func() { _ = conn.Close() }()

	okPayload, err := HandshakeClient(ctx, conn, HelloPayload{
		Version:   "2612291200",
		ClientPID: uint32(os.Getpid()),
		Elevated:  id.Elevated,
	}, "2612291200")
	if err != nil {
		t.Fatalf("HandshakeClient failed: %v", err)
	}
	if okPayload.ServerPID != uint32(os.Getpid()) || okPayload.Elevated != id.Elevated {
		t.Fatalf("unexpected helloOk: %+v", okPayload)
	}

	fw := NewFrameWriter(conn, ControlMaxFrameBytes)
	fr := NewFrameReader(conn, ControlMaxFrameBytes)
	if err := fw.WriteFrame(Frame{Protocol: ProtocolVersion, Type: TypePing, ID: "p1", TimestampMs: 42}); err != nil {
		t.Fatalf("WriteFrame(ping) failed: %v", err)
	}
	pong, err := fr.ReadFrame()
	if err != nil {
		t.Fatalf("ReadFrame(pong) failed: %v", err)
	}
	if pong.Type != TypePong || pong.ID != "p1" || pong.TimestampMs != 42 {
		t.Fatalf("unexpected pong: %+v", pong)
	}
	if err := <-serverErr; err != nil {
		t.Fatalf("server failed: %v", err)
	}
}

func TestPipeRejections(t *testing.T) {
	id, err := CurrentIdentity()
	if err != nil {
		t.Fatalf("CurrentIdentity failed: %v", err)
	}
	otherSID, err := windows.StringToSid("S-1-5-21-1-2-3-4")
	if err != nil {
		t.Fatalf("StringToSid failed: %v", err)
	}
	wrongElev := !id.Elevated
	wrongSess := id.SessionID + 999

	// Nonexistent pipe -> ErrNotRunning.
	missingPipe, _ := uniqueGatewayNames(t)
	opts, _ := DefaultDialOptions()
	if _, err := DialPipe(context.Background(), missingPipe, opts); !errors.Is(err, ErrNotRunning) {
		t.Fatalf("expected ErrNotRunning for missing pipe, got %v", err)
	}

	pipePath, _ := uniqueGatewayNames(t)
	ln, err := ListenPipe(pipePath, id.UserSID)
	if err != nil {
		t.Fatalf("ListenPipe failed: %v", err)
	}
	defer func() { _ = ln.Close() }()

	// Accept a few connections for rejection checks.
	ctx, cancel := context.WithTimeout(context.Background(), 3*time.Second)
	defer cancel()
	done := make(chan struct{})
	go func() {
		defer close(done)
		for {
			c, err := AcceptWithContext(ctx, ln)
			if err != nil {
				return
			}
			go func(conn net.Conn) {
				defer func() { _ = conn.Close() }()
				fr := NewFrameReader(conn, ControlMaxFrameBytes)
				fw := NewFrameWriter(conn, ControlMaxFrameBytes)
				f, err := fr.ReadFrame()
				if err != nil {
					return
				}
				_ = fw.WriteFrame(Frame{
					Protocol: ProtocolVersion,
					Type:     TypeHelloOK,
					ID:       f.ID,
					OK:       BoolPtr(true),
					HelloOK: &HelloOKPayload{
						Version:   "2612291200",
						ServerPID: uint32(os.Getpid()),
						Elevated:  id.Elevated,
					},
				})
			}(c)
		}
	}()

	// Dial rejections: wrong owner SID, wrong session, wrong elevation.
	badOwner := opts
	badOwner.OwnerCheck = func(net.Conn) bool { return false }
	if _, err := DialPipe(ctx, pipePath, badOwner); !errors.Is(err, ErrWrongPipeOwner) {
		t.Fatalf("expected ErrWrongPipeOwner, got %v", err)
	}
	badSess := opts
	badSess.ExpectedSessionID = &wrongSess
	if _, err := DialPipe(ctx, pipePath, badSess); !errors.Is(err, ErrSessionMismatch) {
		t.Fatalf("expected ErrSessionMismatch, got %v", err)
	}
	badElev := opts
	badElev.ExpectedElevated = &wrongElev
	if _, err := DialPipe(ctx, pipePath, badElev); !errors.Is(err, ErrElevationMismatch) {
		t.Fatalf("expected ErrElevationMismatch, got %v", err)
	}

	// Handshake version mismatch.
	conn, err := DialPipe(ctx, pipePath, opts)
	if err != nil {
		t.Fatalf("DialPipe failed: %v", err)
	}
	_, err = HandshakeClient(ctx, conn, HelloPayload{Version: "0000000000", Elevated: id.Elevated}, "0000000000")
	_ = conn.Close()
	if !errors.Is(err, ErrVersionMismatch) {
		t.Fatalf("expected ErrVersionMismatch, got %v", err)
	}

	// Handshake elevation mismatch.
	conn2, err := DialPipe(ctx, pipePath, opts)
	if err != nil {
		t.Fatalf("DialPipe(2) failed: %v", err)
	}
	_, err = HandshakeClient(ctx, conn2, HelloPayload{Version: "2612291200", Elevated: wrongElev}, "2612291200")
	_ = conn2.Close()
	if !errors.Is(err, ErrElevationMismatch) {
		t.Fatalf("expected ErrElevationMismatch from handshake, got %v", err)
	}

	// Server-side VerifyPipeClient rejections on a real connection.
	verifyPipe, _ := uniqueGatewayNames(t)
	ln2, err := ListenPipe(verifyPipe, id.UserSID)
	if err != nil {
		t.Fatalf("ListenPipe(2) failed: %v", err)
	}
	defer func() { _ = ln2.Close() }()

	srvRes := make(chan error, 1)
	go func() {
		sc, err := AcceptWithContext(ctx, ln2)
		if err != nil {
			srvRes <- err
			return
		}
		defer func() { _ = sc.Close() }()
		if _, err := NewFrameReader(sc, ControlMaxFrameBytes).ReadFrame(); err != nil {
			srvRes <- err
			return
		}
		if err := VerifyPipeClient(sc, otherSID, id.SessionID, id.Elevated); !errors.Is(err, ErrUnauthorizedClient) {
			srvRes <- fmt.Errorf("wrong SID got %v, want ErrUnauthorizedClient", err)
			return
		}
		if err := VerifyPipeClient(sc, id.SID, id.SessionID, wrongElev); !errors.Is(err, ErrElevationMismatch) {
			srvRes <- fmt.Errorf("wrong elev got %v, want ErrElevationMismatch", err)
			return
		}
		if err := VerifyPipeClient(sc, id.SID, wrongSess, id.Elevated); !errors.Is(err, ErrSessionMismatch) {
			srvRes <- fmt.Errorf("wrong sess got %v, want ErrSessionMismatch", err)
			return
		}
		srvRes <- nil
	}()

	cc, err := DialPipe(ctx, verifyPipe, opts)
	if err != nil {
		t.Fatalf("DialPipe(verify) failed: %v", err)
	}
	if err := NewFrameWriter(cc, ControlMaxFrameBytes).WriteFrame(Frame{Protocol: ProtocolVersion, Type: TypePing, ID: "v"}); err != nil {
		_ = cc.Close()
		t.Fatalf("WriteFrame(ping) failed: %v", err)
	}
	_ = cc.Close()
	if err := <-srvRes; err != nil {
		t.Fatalf("VerifyPipeClient checks failed: %v", err)
	}

	cancel()
	<-done
}

func countListeningSocketsForPID(t *testing.T, pid uint32) int {
	t.Helper()
	iphlpapi := windows.NewLazySystemDLL("iphlpapi.dll")
	getTCP := iphlpapi.NewProc("GetExtendedTcpTable")
	getUDP := iphlpapi.NewProc("GetExtendedUdpTable")

	const (
		afInet                = 2
		afInet6               = 23
		tcpTableOwnerPIDListn = 3
		udpTableOwnerPID      = 1
	)

	count := 0
	scan := func(proc *windows.LazyProc, af, class, rowSize, pidOffset int) {
		var size uint32
		r, _, _ := proc.Call(0, uintptr(unsafe.Pointer(&size)), 0, uintptr(af), uintptr(class), 0)
		if r != 0 && r != uintptr(windows.ERROR_INSUFFICIENT_BUFFER) {
			return
		}
		if size < 4 {
			return
		}
		buf := make([]byte, size)
		r, _, _ = proc.Call(uintptr(unsafe.Pointer(&buf[0])), uintptr(unsafe.Pointer(&size)), 0, uintptr(af), uintptr(class), 0)
		if r != 0 || len(buf) < 4 {
			return
		}
		num := int(binary.LittleEndian.Uint32(buf[:4]))
		for i := 0; i < num; i++ {
			off := 4 + i*rowSize + pidOffset
			if off+4 > len(buf) {
				break
			}
			if binary.LittleEndian.Uint32(buf[off:off+4]) == pid {
				count++
			}
		}
	}
	scan(getTCP, afInet, tcpTableOwnerPIDListn, 24, 20)
	scan(getTCP, afInet6, tcpTableOwnerPIDListn, 56, 52)
	scan(getUDP, afInet, udpTableOwnerPID, 12, 8)
	scan(getUDP, afInet6, udpTableOwnerPID, 28, 24)
	return count
}
