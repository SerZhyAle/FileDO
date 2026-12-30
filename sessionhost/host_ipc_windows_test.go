//go:build windows

package sessionhost

import (
	"context"
	"encoding/binary"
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
	"testing"
	"time"
	"unsafe"

	"golang.org/x/sys/windows"

	"filedo/servwire"
	"filedo/statedir"
)

var testIPCSeq atomic.Uint64

func uniqueIPCNames(t *testing.T) (pipePath, mutexName string) {
	t.Helper()
	seq := testIPCSeq.Add(1)
	tag := fmt.Sprintf("Test_%d_%d_%d", os.Getpid(), time.Now().UnixNano(), seq)
	return `\\.\pipe\FileDO_SessionHost_` + tag, `Local\FileDO_SessionHost_` + tag
}

func writeTestSettings(t *testing.T, stateDir string, sessions map[string]any) {
	t.Helper()
	payload := map[string]any{"sessions": sessions}
	data, err := json.Marshal(payload)
	if err != nil {
		t.Fatalf("marshal settings: %v", err)
	}
	if err := os.MkdirAll(stateDir, 0o700); err != nil {
		t.Fatalf("mkdir stateDir: %v", err)
	}
	p := filepath.Join(stateDir, CLISettingsFileName)
	if err := os.WriteFile(p, data, 0o600); err != nil {
		t.Fatalf("write settings: %v", err)
	}
}

func startTestHost(t *testing.T, opts HostOptions) (*Host, context.CancelFunc, <-chan error) {
	t.Helper()
	if opts.PipePath == "" || opts.MutexName == "" {
		p, m := uniqueIPCNames(t)
		if opts.PipePath == "" {
			opts.PipePath = p
		}
		if opts.MutexName == "" {
			opts.MutexName = m
		}
	}
	if opts.StopGrace == 0 {
		opts.StopGrace = 300 * time.Millisecond
	}
	if opts.ShutdownGrace == 0 {
		opts.ShutdownGrace = 300 * time.Millisecond
	}
	if opts.IdleShutdown == 0 {
		opts.IdleShutdown = -1
	}
	ready := make(chan string, 1)
	prevOnReady := opts.OnReady
	opts.OnReady = func(p string) {
		if prevOnReady != nil {
			prevOnReady(p)
		}
		select {
		case ready <- p:
		default:
		}
	}
	host, err := NewHost(opts)
	if err != nil {
		t.Fatalf("NewHost failed: %v", err)
	}
	ctx, cancel := context.WithCancel(context.Background())
	done := make(chan error, 1)
	stopped := make(chan struct{})
	go func() {
		defer close(stopped)
		done <- host.Run(ctx)
	}()
	select {
	case <-ready:
	case err := <-done:
		cancel()
		t.Fatalf("Host.Run exited before ready: %v", err)
	case <-time.After(3 * time.Second):
		cancel()
		t.Fatalf("timed out waiting for host ready")
	}
	t.Cleanup(func() {
		cancel()
		select {
		case <-stopped:
		case <-time.After(3 * time.Second):
			t.Errorf("host did not shut down within 3 s")
		}
	})
	return host, cancel, done
}

func testClient(t *testing.T, pipePath, mutexName string, sessionsDir string) *Client {
	t.Helper()
	auto := false
	c, err := NewClient(ClientOptions{
		PipePath:    pipePath,
		MutexName:   mutexName,
		SessionsDir: sessionsDir,
		AutoStart:   &auto,
	})
	if err != nil {
		t.Fatalf("NewClient failed: %v", err)
	}
	return c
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
			off := 4 + i*rowSize
			if off+rowSize > len(buf) {
				break
			}
			owner := binary.LittleEndian.Uint32(buf[off+pidOffset : off+pidOffset+4])
			if owner == pid {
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

func killProcessByPID(pid int) {
	if pid <= 0 {
		return
	}
	h, err := windows.OpenProcess(windows.PROCESS_TERMINATE, false, uint32(pid))
	if err != nil {
		return
	}
	defer windows.CloseHandle(h)
	_ = windows.TerminateProcess(h, 1)
}

func TestHostIPC_SessionSurvivesCallerExit(t *testing.T) {
	stateDir := t.TempDir()
	t.Setenv(statedir.EnvOverride, stateDir)
	pipePath, mutexName := uniqueIPCNames(t)

	writeTestSettings(t, stateDir, map[string]any{
		"enabled":     true,
		"maxSessions": 4,
		"maxDepth":    2,
		"profiles": map[string]any{
			"raw": map[string]any{
				"program":  os.Args[0],
				"args":     []string{"-test.run=^TestHelperProcess$"},
				"protocol": string(ProtocolRawStdio),
				"envAllow": []string{helperEnvVar},
			},
		},
	})

	cmd := exec.Command(os.Args[0], "-test.run=^TestHelperProcess$")
	cmd.Env = append(os.Environ(),
		helperEnvVar+"=caller-start",
		"SESSIONHOST_TEST_PIPE="+pipePath,
		"SESSIONHOST_TEST_MUTEX="+mutexName,
		"SESSIONHOST_TEST_PROFILE=raw",
		statedir.EnvOverride+"="+stateDir,
	)
	out, err := cmd.Output()
	if err != nil {
		t.Fatalf("caller-start helper failed: %v (output=%q)", err, string(out))
	}
	callerPID := cmd.Process.Pid
	sessionID := strings.TrimSpace(string(out))
	if sessionID == "" {
		t.Fatalf("caller-start produced empty session id")
	}
	if !waitProcessDead(uint32(callerPID), 2*time.Second) {
		t.Fatalf("caller process %d still alive", callerPID)
	}

	client := testClient(t, pipePath, mutexName, filepath.Join(stateDir, "sessions"))
	ctx, cancel := context.WithTimeout(context.Background(), 4*time.Second)
	defer cancel()

	ping, err := client.Ping(ctx)
	if err != nil {
		t.Fatalf("Ping after caller exit failed: %v", err)
	}
	hostPID := ping.HostPID
	t.Cleanup(func() {
		killProcessByPID(hostPID)
	})
	if hostPID <= 0 || hostPID == callerPID || hostPID == os.Getpid() {
		t.Fatalf("unexpected detached host PID %d (caller=%d test=%d)", hostPID, callerPID, os.Getpid())
	}

	if sockets := countListeningSocketsForPID(t, uint32(hostPID)); sockets != 0 {
		t.Fatalf("detached session host PID %d opened %d listening TCP/UDP socket(s), want 0", hostPID, sockets)
	}

	listRes, err := client.List(ctx, false)
	if err != nil {
		t.Fatalf("List failed: %v", err)
	}
	if !listRes.HostRunning || len(listRes.Sessions) != 1 || listRes.Sessions[0].ID != sessionID {
		t.Fatalf("unexpected List result: %+v", listRes)
	}

	st, err := client.Status(ctx, sessionID)
	if err != nil {
		t.Fatalf("Status failed: %v", err)
	}
	if st.Session.Title != "survives-caller" {
		t.Errorf("Title = %q, want survives-caller", st.Session.Title)
	}

	msgRes, err := client.Message(ctx, sessionID, "owner", SenderRoleOwner, "hello-after-exit")
	if err != nil {
		t.Fatalf("Message failed: %v", err)
	}
	if msgRes.Record.DeliveryMode != DeliveryImmediate || msgRes.Record.SenderRole != SenderRoleOwner {
		t.Errorf("unexpected message record: %+v", msgRes.Record)
	}

	outRes, err := client.Output(ctx, IPCOutputParams{ID: sessionID, Offset: 0, FollowMs: 1500})
	if err != nil {
		t.Fatalf("Output failed: %v", err)
	}
	if !strings.Contains(outRes.Data, "ECHO:hello-after-exit") {
		t.Fatalf("Output data %q missing echoed message", outRes.Data)
	}

	intRes, err := client.Interrupt(ctx, sessionID)
	if err != nil {
		t.Fatalf("Interrupt failed: %v", err)
	}
	if intRes.Supported {
		t.Errorf("Interrupt.Supported = true for raw-stdio, want false")
	}

	stopped, err := client.Stop(ctx, sessionID, 300*time.Millisecond)
	if err != nil {
		t.Fatalf("Stop failed: %v", err)
	}
	if !stopped.State.IsTerminal() {
		t.Fatalf("stopped session state = %q, want terminal", stopped.State)
	}

	// Kill detached test host promptly and ensure no lingering process or pipe.
	killProcessByPID(hostPID)
	if !waitProcessDead(uint32(hostPID), 2*time.Second) {
		t.Fatalf("detached host PID %d did not exit after terminate", hostPID)
	}
	pipeDead := false
	deadline := time.Now().Add(2 * time.Second)
	for time.Now().Before(deadline) {
		if _, perr := client.Ping(ctx); errors.Is(perr, ErrHostNotRunning) {
			pipeDead = true
			break
		}
		time.Sleep(25 * time.Millisecond)
	}
	if !pipeDead {
		t.Fatalf("detached host pipe stayed reachable after PID %d exited", hostPID)
	}

	// Saved log must remain readable even after host exit.
	saved, err := client.Output(ctx, IPCOutputParams{ID: sessionID, Offset: 0})
	if err != nil {
		t.Fatalf("saved Output after host exit failed: %v", err)
	}
	if !strings.Contains(saved.Data, "ECHO:hello-after-exit") || !saved.Done {
		t.Fatalf("unexpected saved Output: %+v", saved)
	}

	// List without running host must return empty without auto-starting.
	emptyList, err := client.List(ctx, true)
	if err != nil {
		t.Fatalf("List with no host failed: %v", err)
	}
	if emptyList.HostRunning || len(emptyList.Sessions) != 0 {
		t.Fatalf("expected HostRunning=false and empty sessions, got %+v", emptyList)
	}
}

func TestHostIPC_TwoConcurrentClientsLiveAndPostExitOutput(t *testing.T) {
	stateDir := t.TempDir()
	sessionsDir := filepath.Join(stateDir, "sessions")
	t.Setenv(statedir.EnvOverride, stateDir)

	writeTestSettings(t, stateDir, map[string]any{
		"enabled":     true,
		"maxSessions": 4,
		"maxDepth":    2,
		"profiles": map[string]any{
			"claude": map[string]any{
				"program":  os.Args[0],
				"args":     []string{"-test.run=^TestHelperProcess$", "--", "--replay-user-messages"},
				"protocol": string(ProtocolClaudeStreamJSON),
				"envAllow": []string{helperEnvVar},
			},
		},
	})

	host, _, _ := startTestHost(t, HostOptions{SessionsDir: sessionsDir})
	client := testClient(t, host.PipePath(), host.MutexName(), sessionsDir)

	ctx, cancel := context.WithTimeout(context.Background(), 4*time.Second)
	defer cancel()

	info, err := client.Start(ctx, StartRequest{
		Profile: "claude",
		Prompt:  "HOLD first",
		Env:     map[string]string{helperEnvVar: "claude-fake"},
	}, "owner", SenderRoleOwner)
	if err != nil {
		t.Fatalf("Start failed: %v", err)
	}

	// Send an agent-attributed message mid-turn and verify framing/metadata.
	msgRes, err := client.Message(ctx, info.ID, "worker-2", SenderRoleAgent, "mid-turn-note")
	if err != nil {
		t.Fatalf("Message failed: %v", err)
	}
	if msgRes.Record.SenderRole != SenderRoleAgent || msgRes.Record.Sender != "worker-2" {
		t.Errorf("unexpected sender metadata: %+v", msgRes.Record)
	}
	if msgRes.Record.DeliveryMode != DeliveryMidTurn && msgRes.Record.DeliveryMode != DeliveryImmediate {
		t.Errorf("unexpected deliveryMode %q", msgRes.Record.DeliveryMode)
	}

	// Two concurrent clients follow live output from offset 0.
	readStream := func(id string, stopWhen string) (string, error) {
		var buf strings.Builder
		var offset int64
		deadline := time.Now().Add(3 * time.Second)
		for time.Now().Before(deadline) {
			chunk, err := client.Output(ctx, IPCOutputParams{
				ID:       id,
				Offset:   offset,
				FollowMs: 500,
			})
			if err != nil {
				return "", err
			}
			buf.WriteString(chunk.Data)
			offset = chunk.NextOffset
			if strings.Contains(buf.String(), stopWhen) || chunk.Done {
				break
			}
		}
		return buf.String(), nil
	}

	var (
		wg   sync.WaitGroup
		outA string
		outB string
		errA error
		errB error
	)
	wg.Add(2)
	go func() {
		defer wg.Done()
		outA, errA = readStream(info.ID, "DONE:HOLD first")
	}()
	go func() {
		defer wg.Done()
		outB, errB = readStream(info.ID, "DONE:HOLD first")
	}()
	wg.Wait()
	if errA != nil || errB != nil {
		t.Fatalf("concurrent readers failed: A=%v B=%v", errA, errB)
	}
	if !strings.Contains(outA, "DONE:HOLD first") || !strings.Contains(outB, "DONE:HOLD first") {
		t.Fatalf("concurrent outputs missing DONE line:\nA=%q\nB=%q", outA, outB)
	}
	if !strings.Contains(outA, "not the owner") || !strings.Contains(outB, "not the owner") {
		t.Fatalf("agent message framing missing in live output:\nA=%q\nB=%q", outA, outB)
	}

	// Interrupt keeps session alive for a follow-up turn.
	intRes, err := client.Interrupt(ctx, info.ID)
	if err != nil {
		t.Fatalf("Interrupt failed: %v", err)
	}
	if !intRes.Supported {
		t.Fatalf("Interrupt.Supported = false for claude-stream-json, want true")
	}
	if _, err := client.Message(ctx, info.ID, "owner", SenderRoleOwner, "second-turn"); err != nil {
		t.Fatalf("follow-up Message after Interrupt failed: %v", err)
	}
	if _, err := client.Stop(ctx, info.ID, 300*time.Millisecond); err != nil {
		t.Fatalf("Stop failed: %v", err)
	}

	// Post-exit reads from offset 0 and from a mid-stream offset must match identically.
	fullA, err := client.Output(ctx, IPCOutputParams{ID: info.ID, Offset: 0})
	if err != nil {
		t.Fatalf("post-exit Output A failed: %v", err)
	}
	fullB, err := client.Output(ctx, IPCOutputParams{ID: info.ID, Offset: 0})
	if err != nil {
		t.Fatalf("post-exit Output B failed: %v", err)
	}
	if fullA.Data != fullB.Data || !fullA.Done || !fullB.Done {
		t.Fatalf("post-exit full outputs differ or not done: lenA=%d lenB=%d doneA=%v doneB=%v",
			len(fullA.Data), len(fullB.Data), fullA.Done, fullB.Done)
	}
	mid := int64(len(fullA.Data) / 2)
	slice, err := client.Output(ctx, IPCOutputParams{ID: info.ID, Offset: mid})
	if err != nil {
		t.Fatalf("post-exit mid-offset Output failed: %v", err)
	}
	if slice.Data != fullA.Data[mid:] {
		t.Fatalf("mid-offset output mismatch: got %d bytes, want %d", len(slice.Data), len(fullA.Data)-int(mid))
	}
}

func TestHostIPC_SDDLAndSameUserGuards(t *testing.T) {
	sidStr, userSID, err := CurrentUserSID()
	if err != nil {
		t.Fatalf("CurrentUserSID failed: %v", err)
	}
	sddl, err := UserPipeSDDL(sidStr)
	if err != nil {
		t.Fatalf("UserPipeSDDL failed: %v", err)
	}
	want := "O:" + sidStr + "D:P(D;;GA;;;NU)(A;;GA;;;SY)(A;;GRGW;;;" + sidStr + ")"
	if windows.GetCurrentProcessToken().IsElevated() {
		want += "S:(ML;;NWNR;;;HI)"
	}
	if sddl != want {
		t.Fatalf("UserPipeSDDL = %q, want %q", sddl, want)
	}
	if _, err := UserPipeSDDL("not-a-sid"); err == nil {
		t.Fatalf("UserPipeSDDL accepted invalid SID")
	}

	pipePath, mutexName := uniqueIPCNames(t)
	l, err := ListenUserPipe(pipePath, sidStr)
	if err != nil {
		t.Fatalf("ListenUserPipe failed: %v", err)
	}
	defer l.Close()

	// Verify kernel security descriptor on the live pipe object.
	go func() {
		for {
			c, aerr := l.Accept()
			if aerr != nil {
				return
			}
			_ = c.Close()
		}
	}()
	dialCtx, dialCancel := context.WithTimeout(context.Background(), 2*time.Second)
	defer dialCancel()
	conn, err := dialUserPipe(dialCtx, pipePath, nil)
	if err != nil {
		t.Fatalf("open pipe for SD check: %v", err)
	}
	defer conn.Close()

	pf, ok := conn.(interface{ Fd() uintptr })
	if !ok {
		t.Fatalf("pipe conn does not expose Fd")
	}
	sd, err := windows.GetSecurityInfo(windows.Handle(pf.Fd()), windows.SE_KERNEL_OBJECT, windows.OWNER_SECURITY_INFORMATION|windows.DACL_SECURITY_INFORMATION)
	if err != nil {
		t.Fatalf("GetSecurityInfo failed: %v", err)
	}
	liveSDDL := sd.String()
	// Windows writes the built-in Administrator account as LA.
	liveSDDL = strings.ReplaceAll(liveSDDL, ";;;LA)", ";;;"+sidStr+")")
	// Windows maps generic pipe rights GA->FA and GRGW->0x12019f in the live kernel DACL.
	for _, needle := range []string{"D:P", "(D;;FA;;;NU)", "(A;;FA;;;SY)", "(A;;0x12019f;;;" + sidStr + ")"} {
		if !strings.Contains(liveSDDL, needle) {
			t.Errorf("live pipe SDDL %q missing %q", liveSDDL, needle)
		}
	}
	for _, forbidden := range []string{";;;WD)", ";;;AU)", ";;;BU)"} {
		if strings.Contains(liveSDDL, forbidden) {
			t.Errorf("live pipe SDDL %q unexpectedly grants %q", liveSDDL, forbidden)
		}
	}

	// Verify servwire.PipeOwnerIs accepts current user and rejects World SID.
	if !servwire.PipeOwnerIs(conn, userSID) {
		t.Errorf("PipeOwnerIs(currentUser) = false, want true")
	}
	worldSID, err := windows.CreateWellKnownSid(windows.WinWorldSid)
	if err != nil {
		t.Fatalf("CreateWellKnownSid: %v", err)
	}
	if servwire.PipeOwnerIs(conn, worldSID) {
		t.Errorf("PipeOwnerIs(World) = true, want false")
	}
	_ = conn.Close()

	// Verify client ownerCheck refusal sends zero requests to the server.
	var seen atomic.Int32
	host, _, _ := startTestHost(t, HostOptions{
		VerifyClient: func(c net.Conn, expected *windows.SID) error {
			seen.Add(1)
			return verifyPipeClientSID(c, expected)
		},
	})
	auto := false
	badOwnerClient, err := NewClient(ClientOptions{
		PipePath:  host.PipePath(),
		MutexName: mutexName,
		AutoStart: &auto,
		CheckPipeOwner: func(net.Conn) bool {
			return false
		},
	})
	if err != nil {
		t.Fatalf("NewClient failed: %v", err)
	}
	if _, err := badOwnerClient.Ping(context.Background()); !errors.Is(err, ErrWrongPipeOwner) {
		t.Fatalf("badOwnerClient.Ping err = %v, want ErrWrongPipeOwner", err)
	}
	time.Sleep(50 * time.Millisecond)
	if seen.Load() != 0 {
		t.Fatalf("server received %d requests after rejected pipe owner, want 0", seen.Load())
	}

	// Verify server-side mismatched SID rejection returns unauthorized.
	denyPipe, denyMutex := uniqueIPCNames(t)
	startTestHost(t, HostOptions{
		PipePath:  denyPipe,
		MutexName: denyMutex,
		VerifyClient: func(net.Conn, *windows.SID) error {
			return errors.New("sid mismatch")
		},
	})
	denyClient := testClient(t, denyPipe, denyMutex, t.TempDir())
	_, err = denyClient.Ping(context.Background())
	var he *HostError
	if !errors.As(err, &he) || he.Code != ErrCodeUnauthorized {
		t.Fatalf("mismatched SID Ping err = %v, want HostError{Code: %q}", err, ErrCodeUnauthorized)
	}
}

func TestHostIPC_SingleInstanceMutex(t *testing.T) {
	pipePath, mutexName := uniqueIPCNames(t)
	mtx, err := AcquireHostMutex(mutexName)
	if err != nil {
		t.Fatalf("first AcquireHostMutex failed: %v", err)
	}
	if _, err := AcquireHostMutex(mutexName); !errors.Is(err, ErrHostAlreadyRunning) {
		_ = mtx.Release()
		t.Fatalf("second AcquireHostMutex err = %v, want ErrHostAlreadyRunning", err)
	}

	host, err := NewHost(HostOptions{
		PipePath:     pipePath,
		MutexName:    mutexName,
		IdleShutdown: -1,
	})
	if err != nil {
		_ = mtx.Release()
		t.Fatalf("NewHost failed: %v", err)
	}
	if err := host.Run(context.Background()); !errors.Is(err, ErrHostAlreadyRunning) {
		_ = mtx.Release()
		t.Fatalf("Host.Run while mutex held err = %v, want ErrHostAlreadyRunning", err)
	}

	if err := mtx.Release(); err != nil {
		t.Fatalf("Release failed: %v", err)
	}
	mtx2, err := AcquireHostMutex(mutexName)
	if err != nil {
		t.Fatalf("AcquireHostMutex after release failed: %v", err)
	}
	_ = mtx2.Release()
}

func TestHostIPC_DynamicSettingsReloadAndRefusals(t *testing.T) {
	stateDir := t.TempDir()
	sessionsDir := filepath.Join(stateDir, "sessions")
	t.Setenv(statedir.EnvOverride, stateDir)

	// Start with sessions disabled.
	writeTestSettings(t, stateDir, map[string]any{
		"enabled":     false,
		"maxSessions": 1,
		"maxDepth":    1,
		"profiles": map[string]any{
			"gc": map[string]any{
				"program":  os.Args[0],
				"args":     []string{"-test.run=^TestHelperProcess$"},
				"protocol": string(ProtocolRawStdio),
				"envAllow": []string{helperEnvVar},
			},
		},
	})

	host, cancelHost, hostDone := startTestHost(t, HostOptions{
		SessionsDir: sessionsDir,
	})
	client := testClient(t, host.PipePath(), host.MutexName(), sessionsDir)
	ctx, cancel := context.WithTimeout(context.Background(), 4*time.Second)
	defer cancel()

	// Disabled refusal.
	if _, err := client.Start(ctx, StartRequest{Profile: "gc"}, "owner", SenderRoleOwner); RefusalReasonOf(err) != ReasonDisabled {
		t.Fatalf("disabled Start err = %v, want reason %q", err, ReasonDisabled)
	}

	// Enable WITHOUT restarting the host.
	writeTestSettings(t, stateDir, map[string]any{
		"enabled":     true,
		"maxSessions": 1,
		"maxDepth":    1,
		"profiles": map[string]any{
			"gc": map[string]any{
				"program":  os.Args[0],
				"args":     []string{"-test.run=^TestHelperProcess$"},
				"protocol": string(ProtocolRawStdio),
				"envAllow": []string{helperEnvVar},
			},
		},
	})

	if _, err := client.Start(ctx, StartRequest{Profile: "unknown"}, "owner", SenderRoleOwner); RefusalReasonOf(err) != ReasonUnknownProfile {
		t.Fatalf("unknown profile err = %v, want reason %q", err, ReasonUnknownProfile)
	}
	if _, err := client.Start(ctx, StartRequest{Profile: "gc", Command: "cmd.exe /c echo nope"}, "owner", SenderRoleOwner); RefusalReasonOf(err) != ReasonCustomCommand {
		t.Fatalf("custom command err = %v, want reason %q", err, ReasonCustomCommand)
	}
	if _, err := client.Start(ctx, StartRequest{
		Profile:   "gc",
		CallerEnv: []string{EnvSessionID + "=sess-parent", EnvSessionDepth + "=1"},
	}, "agent-1", SenderRoleAgent); RefusalReasonOf(err) != ReasonDepthLimit {
		t.Fatalf("depth limit err = %v, want reason %q", err, ReasonDepthLimit)
	}

	// Valid start spawns child + grandchild.
	info, err := client.Start(ctx, StartRequest{
		Profile: "gc",
		Env:     map[string]string{helperEnvVar: "spawn-grandchild"},
	}, "owner", SenderRoleOwner)
	if err != nil {
		t.Fatalf("valid Start failed: %v", err)
	}

	// Second concurrent start exceeds maxSessions=1.
	if _, err := client.Start(ctx, StartRequest{
		Profile: "gc",
		Env:     map[string]string{helperEnvVar: "raw-fake"},
	}, "owner", SenderRoleOwner); RefusalReasonOf(err) != ReasonSessionLimit {
		t.Fatalf("session limit err = %v, want reason %q", err, ReasonSessionLimit)
	}

	// Capture child and grandchild PIDs from output.
	var childPID, grandPID uint32
	deadline := time.Now().Add(2 * time.Second)
	for time.Now().Before(deadline) {
		out, oerr := client.Output(ctx, IPCOutputParams{ID: info.ID, Offset: 0, FollowMs: 250})
		if oerr == nil {
			for _, line := range strings.Split(out.Data, "\n") {
				if idx := strings.Index(line, "CHILD_PID="); idx >= 0 {
					if v, perr := strconv.ParseUint(strings.TrimSpace(line[idx+len("CHILD_PID="):]), 10, 32); perr == nil {
						childPID = uint32(v)
					}
				}
				if idx := strings.Index(line, "GRANDCHILD_PID="); idx >= 0 {
					if v, perr := strconv.ParseUint(strings.TrimSpace(line[idx+len("GRANDCHILD_PID="):]), 10, 32); perr == nil {
						grandPID = uint32(v)
					}
				}
			}
			if childPID != 0 && grandPID != 0 {
				break
			}
		}
	}
	if childPID == 0 || grandPID == 0 {
		t.Fatalf("did not capture PIDs (child=%d grand=%d)", childPID, grandPID)
	}

	// Turn enabled back to false WITHOUT restarting -> immediate refusal.
	writeTestSettings(t, stateDir, map[string]any{
		"enabled":     false,
		"maxSessions": 4,
		"maxDepth":    2,
		"profiles": map[string]any{
			"gc": map[string]any{
				"program":  os.Args[0],
				"args":     []string{"-test.run=^TestHelperProcess$"},
				"protocol": string(ProtocolRawStdio),
				"envAllow": []string{helperEnvVar},
			},
		},
	})
	if _, err := client.Start(ctx, StartRequest{Profile: "gc"}, "owner", SenderRoleOwner); RefusalReasonOf(err) != ReasonDisabled {
		t.Fatalf("re-disabled Start err = %v, want reason %q", err, ReasonDisabled)
	}

	// Host shutdown must stop and terminate the Job Object tree (child + grandchild).
	cancelHost()
	select {
	case err := <-hostDone:
		if err != nil {
			t.Fatalf("Host.Run returned error on shutdown: %v", err)
		}
	case <-time.After(3 * time.Second):
		t.Fatalf("host did not shut down within 3 s")
	}

	if !waitProcessDead(childPID, 2*time.Second) {
		t.Fatalf("child PID %d survived host shutdown", childPID)
	}
	if !waitProcessDead(grandPID, 2*time.Second) {
		t.Fatalf("grandchild PID %d survived host shutdown", grandPID)
	}
}

func TestDefaultPipeAndMutexStateDirScope(t *testing.T) {
	_, sid, err := CurrentUserSID()
	if err != nil {
		t.Fatalf("CurrentUserSID: %v", err)
	}
	sessStr := strconv.FormatUint(uint64(CurrentSessionID()), 10)
	if windows.GetCurrentProcessToken().IsElevated() {
		sessStr += "_elevated"
	}
	wantBasePipe := `\\.\pipe\` + sessionHostPrefix + sid.String() + "_" + sessStr
	wantBaseMutex := `Local\` + sessionHostPrefix + sid.String() + "_" + sessStr

	t.Setenv(statedir.EnvOverride, "")
	pipe, err := DefaultPipePath()
	if err != nil {
		t.Fatalf("DefaultPipePath (unset): %v", err)
	}
	mutex, err := DefaultMutexName()
	if err != nil {
		t.Fatalf("DefaultMutexName (unset): %v", err)
	}
	if pipe != wantBasePipe || mutex != wantBaseMutex {
		t.Fatalf("unset names = (%q, %q), want (%q, %q)", pipe, mutex, wantBasePipe, wantBaseMutex)
	}

	dirA := filepath.Join(t.TempDir(), "StateA")
	dirB := filepath.Join(t.TempDir(), "StateB")
	t.Setenv(statedir.EnvOverride, dirA)
	pipeA1, err := DefaultPipePath()
	if err != nil {
		t.Fatalf("DefaultPipePath (A1): %v", err)
	}
	mutexA1, err := DefaultMutexName()
	if err != nil {
		t.Fatalf("DefaultMutexName (A1): %v", err)
	}
	if !strings.HasPrefix(pipeA1, wantBasePipe+"_") || len(pipeA1) != len(wantBasePipe)+13 {
		t.Fatalf("scoped pipe = %q, want %s_<12 hex>", pipeA1, wantBasePipe)
	}
	if !strings.HasPrefix(mutexA1, wantBaseMutex+"_") || len(mutexA1) != len(wantBaseMutex)+13 {
		t.Fatalf("scoped mutex = %q, want %s_<12 hex>", mutexA1, wantBaseMutex)
	}
	suffixA := strings.TrimPrefix(pipeA1, wantBasePipe+"_")
	if strings.TrimPrefix(mutexA1, wantBaseMutex+"_") != suffixA {
		t.Fatalf("pipe/mutex suffixes differ: %q vs %q", pipeA1, mutexA1)
	}
	for i := 0; i < len(suffixA); i++ {
		c := suffixA[i]
		if !((c >= '0' && c <= '9') || (c >= 'a' && c <= 'f')) {
			t.Fatalf("suffix %q is not lowercase hex", suffixA)
		}
	}

	// Case and separator variants of the same directory yield identical names.
	t.Setenv(statedir.EnvOverride, strings.ToLower(strings.ReplaceAll(dirA, `\`, "/"))+"/")
	pipeA2, _ := DefaultPipePath()
	mutexA2, _ := DefaultMutexName()
	if pipeA2 != pipeA1 || mutexA2 != mutexA1 {
		t.Fatalf("normalized dirA names = (%q, %q), want (%q, %q)", pipeA2, mutexA2, pipeA1, mutexA1)
	}

	t.Setenv(statedir.EnvOverride, dirB)
	pipeB, _ := DefaultPipePath()
	mutexB, _ := DefaultMutexName()
	if pipeB == pipeA1 || mutexB == mutexA1 {
		t.Fatalf("distinct dirs produced identical names: pipe=%q mutex=%q", pipeB, mutexB)
	}
}
