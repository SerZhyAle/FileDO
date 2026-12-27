//go:build windows

package engineclient

// Live conformance of engineclient against a real `filedo.exe engine serve`
// (WINDOWS-FILE-ENGINE 0.1, Rung 2 cases E7-E13).
//
// Every test skips unless FILEDO_LIVE_EXE names a filedo.exe that advertises
// `engine serve`. tests/prove-engine-serve.ps1 sets it and runs the cases.

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"io/fs"
	"os"
	"os/exec"
	"path/filepath"
	"strconv"
	"strings"
	"syscall"
	"testing"
	"time"
	"unsafe"

	"golang.org/x/sys/windows"
)

const (
	liveExeEnv   = "FILEDO_LIVE_EXE"
	liveCallsEnv = "FILEDO_LIVE_CALLS"
	liveHostEnv  = "ENGINECLIENT_LIVE_HOST"
)

type liveEnv struct {
	copy     ResolvedCopy
	stateDir string
	// localAppData stands in for the person's %LOCALAPPDATA%, so "the standalone
	// FileDO state is untouched" is provable while the real one is in use.
	localAppData string
	baseEnv      []string
	work         string
}

func liveCopy(t *testing.T) ResolvedCopy {
	t.Helper()
	exe := strings.TrimSpace(os.Getenv(liveExeEnv))
	if exe == "" {
		t.Skip(liveExeEnv + " is not set")
	}
	ctx, cancel := context.WithTimeout(context.Background(), DefaultProbeTimeout)
	defer cancel()
	raw, err := defaultProbeManifest(ctx, exe)
	if err != nil {
		t.Fatalf("probe %s: %v", exe, err)
	}
	m, err := ParseManifest(raw)
	if err != nil {
		t.Fatalf("manifest of %s: %v", exe, err)
	}
	if !m.HasOperation(DefaultResidentVerb) {
		t.Fatalf("%s does not advertise %q", exe, DefaultResidentVerb)
	}
	return ResolvedCopy{Exe: exe, Source: SourceCarried, Carried: true, Manifest: m}
}

func newLiveEnv(t *testing.T) liveEnv {
	t.Helper()
	cp := liveCopy(t)
	root := t.TempDir()
	e := liveEnv{
		copy:         cp,
		stateDir:     filepath.Join(root, "host-state"),
		localAppData: filepath.Join(root, "person-appdata"),
		work:         filepath.Join(root, "work"),
	}
	for _, d := range []string{e.stateDir, e.localAppData, e.work} {
		if err := os.MkdirAll(d, 0o700); err != nil {
			t.Fatal(err)
		}
	}
	e.baseEnv = removeEnvFold(os.Environ(), filedoStateDirEnv)
	e.baseEnv = setEnvFold(e.baseEnv, "LOCALAPPDATA", e.localAppData)
	// An agent or robot shell turns Recycle Bin undo off; a person's host app has it.
	e.baseEnv = setEnvFold(e.baseEnv, "FILEDO_NO_RECYCLE", "0")
	return e
}

func (e liveEnv) client(t *testing.T) *Client {
	t.Helper()
	c := New(Config{StateDir: e.stateDir})
	t.Cleanup(func() { _ = c.Close() })
	return c
}

func (e liveEnv) run(ctx context.Context, c *Client, req RunRequest) (*RunResult, error) {
	if req.Verb == "" && len(req.Args) > 0 {
		req.Verb = req.Args[0]
	}
	req.BaseEnv = e.baseEnv
	return c.RunWithCopy(ctx, e.copy, req)
}

func (e liveEnv) mustTierB(t *testing.T, c *Client, args ...string) *RunResult {
	t.Helper()
	res, err := e.run(context.Background(), c, RunRequest{Args: args})
	if err != nil || res == nil || res.Transport != TransportTierB || res.Response == nil {
		t.Fatalf("%v: tier=%+v err=%v", args, res, err)
	}
	return res
}

// assertNoPersonalState allows only the call statistics (FileDO\\callstat), which
// follow FILEDO_CALLSTAT_DIR and not FILEDO_STATE_DIR; history, undo and every
// other state file must stay out of the person's folder.
func (e liveEnv) assertNoPersonalState(t *testing.T) {
	t.Helper()
	var written []string
	_ = filepath.WalkDir(e.localAppData, func(p string, d fs.DirEntry, _ error) error {
		if d != nil && !d.IsDir() && !strings.EqualFold(filepath.Base(filepath.Dir(p)), "callstat") {
			written = append(written, strings.TrimPrefix(p, e.localAppData))
		}
		return nil
	})
	if len(written) != 0 {
		t.Errorf("the person's standalone FileDO state was written: %q", written)
	}
}

func liveWrite(t *testing.T, path, body string) {
	t.Helper()
	if err := os.MkdirAll(filepath.Dir(path), 0o700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(path, []byte(body), 0o600); err != nil {
		t.Fatal(err)
	}
}

// liveLock opens path with no sharing until the returned func is called.
func liveLock(t *testing.T, path string) func() {
	t.Helper()
	p, err := windows.UTF16PtrFromString(path)
	if err != nil {
		t.Fatal(err)
	}
	h, err := windows.CreateFile(p, windows.GENERIC_READ, 0, nil, windows.OPEN_EXISTING, windows.FILE_ATTRIBUTE_NORMAL, 0)
	if err != nil {
		t.Fatal(err)
	}
	return func() { _ = windows.CloseHandle(h) }
}

func residentPID(c *Client) int {
	c.sessionMu.Lock()
	s := c.session
	c.sessionMu.Unlock()
	if s == nil {
		return 0
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.proc == nil {
		return 0
	}
	return s.proc.sp.pid
}

// processGone reports whether pid has exited, waiting up to limit.
func processGone(pid int, limit time.Duration) bool {
	h, err := windows.OpenProcess(windows.SYNCHRONIZE, false, uint32(pid))
	if err != nil {
		return true
	}
	defer windows.CloseHandle(h)
	ev, err := windows.WaitForSingleObject(h, uint32(limit.Milliseconds()))
	return err == nil && ev == windows.WAIT_OBJECT_0
}

func workingSetBytes(t *testing.T, pid int) uint64 {
	t.Helper()
	h, err := windows.OpenProcess(windows.PROCESS_QUERY_LIMITED_INFORMATION, false, uint32(pid))
	if err != nil {
		t.Fatalf("open %d: %v", pid, err)
	}
	defer windows.CloseHandle(h)
	var pmc struct {
		cb, faults                                 uint32
		peakWS, ws, qpp, qp, qpnp, qnp, pf, peakPF uintptr
	}
	pmc.cb = uint32(unsafe.Sizeof(pmc))
	proc := windows.NewLazySystemDLL("kernel32.dll").NewProc("K32GetProcessMemoryInfo")
	if r, _, e := proc.Call(uintptr(h), uintptr(unsafe.Pointer(&pmc)), uintptr(pmc.cb)); r == 0 {
		t.Fatalf("memory of %d: %v", pid, e)
	}
	return uint64(pmc.ws)
}

var liveEnumPID, liveEnumFound uint32

var liveEnumCallback = syscall.NewCallback(func(hwnd windows.HWND, _ uintptr) uintptr {
	var pid uint32
	_, _ = windows.GetWindowThreadProcessId(hwnd, &pid)
	if pid == liveEnumPID && windows.IsWindowVisible(hwnd) {
		liveEnumFound++
	}
	return 1
})

func visibleWindows(pid int) uint32 {
	liveEnumPID, liveEnumFound = uint32(pid), 0
	_ = windows.EnumWindows(liveEnumCallback, nil)
	return liveEnumFound
}

// --- E7 ---------------------------------------------------------------------

func TestLiveEngine_E7_SequentialSmallCalls(t *testing.T) {
	e := newLiveEnv(t)
	c := e.client(t)
	calls := 1000
	if v, err := strconv.Atoi(os.Getenv(liveCallsEnv)); err == nil && v > 0 {
		calls = v
	}
	target := filepath.Join(e.work, "probe.txt")
	liveWrite(t, target, "x")

	e.mustTierB(t, c, "exists", target)
	pid := residentPID(c)
	if pid == 0 {
		t.Fatal("no resident child")
	}
	childBefore, hostBefore := workingSetBytes(t, pid), workingSetBytes(t, os.Getpid())
	start := time.Now()
	for i := 0; i < calls; i++ {
		res := e.mustTierB(t, c, "exists", target)
		if res.ExitCode != 0 {
			t.Fatalf("call %d: exit=%d", i, res.ExitCode)
		}
	}
	elapsed := time.Since(start)
	if got := residentPID(c); got != pid {
		t.Fatalf("resident child changed: %d -> %d", pid, got)
	}
	childAfter, hostAfter := workingSetBytes(t, pid), workingSetBytes(t, os.Getpid())
	windowsSeen := visibleWindows(pid)
	t.Logf("E7 calls=%d elapsedMs=%d perCallUs=%d childWorkingSet=%d->%d hostWorkingSet=%d->%d visibleWindows=%d",
		calls, elapsed.Milliseconds(), elapsed.Microseconds()/int64(calls),
		childBefore, childAfter, hostBefore, hostAfter, windowsSeen)
	if windowsSeen != 0 {
		t.Errorf("resident child owns %d visible windows", windowsSeen)
	}
	if _, err := os.Stat(filepath.Join(e.stateDir, "history.json")); !os.IsNotExist(err) {
		t.Errorf("history.json written despite default nohist (err=%v)", err)
	}
	e.assertNoPersonalState(t)
}

// --- E8 and the E9 host-termination helper ---------------------------------

// TestLiveEngineHost is a second host process, not a test of its own.
func TestLiveEngineHost(t *testing.T) {
	mode := os.Getenv(liveHostEnv)
	if mode == "" {
		return
	}
	cp := liveCopy(t)
	c := New(Config{StateDir: os.Getenv("LIVE_STATE_DIR")})
	defer c.Close()
	work := os.Getenv("LIVE_WORK")
	run := func(args ...string) *RunResult {
		res, err := c.RunWithCopy(context.Background(), cp, RunRequest{Verb: args[0], Args: args})
		if err != nil || res.Transport != TransportTierB || res.ExitCode != 0 {
			t.Fatalf("host %v: %+v err=%v", args, res, err)
		}
		return res
	}
	switch mode {
	case "moves":
		marker := os.Getenv("LIVE_MARKER")
		if err := os.MkdirAll(filepath.Join(work, "dst"), 0o700); err != nil {
			t.Fatal(err)
		}
		for i := 0; i < 10; i++ {
			name := fmt.Sprintf("%s-%02d.txt", marker, i)
			src := filepath.Join(work, "src", name)
			liveWrite(t, src, marker)
			run("move", src, filepath.Join(work, "dst"), "--yes")
		}
	case "hang":
		run("exists", work)
		fmt.Printf("RESIDENT %d\n", residentPID(c))
		_, _ = c.RunWithCopy(context.Background(), cp, RunRequest{
			Verb: "wait",
			Args: []string{"wait", filepath.Join(work, "never.flag"), "--exists", "--timeout", "30s"},
		})
	}
}

func liveHost(e liveEnv, mode, stateDir, work, marker string) *exec.Cmd {
	cmd := exec.Command(os.Args[0], "-test.run=^TestLiveEngineHost$", "-test.timeout=60s")
	env := setEnvFold(e.baseEnv, liveHostEnv, mode)
	env = setEnvFold(env, "LIVE_STATE_DIR", stateDir)
	env = setEnvFold(env, "LIVE_WORK", work)
	cmd.Env = setEnvFold(env, "LIVE_MARKER", marker)
	cmd.SysProcAttr = &syscall.SysProcAttr{CreationFlags: windows.CREATE_NO_WINDOW}
	return cmd
}

func treeMentions(t *testing.T, root, marker string) bool {
	t.Helper()
	found := false
	err := filepath.WalkDir(root, func(p string, d fs.DirEntry, err error) error {
		if err != nil || d.IsDir() {
			return err
		}
		b, rerr := os.ReadFile(p)
		if rerr != nil {
			return rerr
		}
		found = found || bytes.Contains(b, []byte(marker))
		return nil
	})
	if err != nil {
		t.Fatal(err)
	}
	return found
}

func TestLiveEngine_E8_ConcurrentHostsStayApart(t *testing.T) {
	e := newLiveEnv(t)
	markers := []string{"hostalpha", "hostbravo"}
	states := make([]string, len(markers))
	cmds := make([]*exec.Cmd, len(markers))
	outs := make([]*bytes.Buffer, len(markers))
	for i, m := range markers {
		states[i] = filepath.Join(e.work, m+"-state")
		outs[i] = &bytes.Buffer{}
		cmds[i] = liveHost(e, "moves", states[i], filepath.Join(e.work, m), m)
		cmds[i].Stdout, cmds[i].Stderr = outs[i], outs[i]
		if err := cmds[i].Start(); err != nil {
			t.Fatal(err)
		}
	}
	for i, cmd := range cmds {
		if err := cmd.Wait(); err != nil {
			t.Fatalf("host %s: %v\n%s", markers[i], err, outs[i])
		}
	}
	for i, m := range markers {
		if !treeMentions(t, states[i], m) {
			t.Errorf("state of %s does not record its own moves", m)
		}
		if other := markers[1-i]; treeMentions(t, states[i], other) {
			t.Errorf("state of %s mentions %s", m, other)
		}
	}
	e.assertNoPersonalState(t)
}

// --- E9 ---------------------------------------------------------------------

func TestLiveEngine_E9_EventsAndInBandCancel(t *testing.T) {
	e := newLiveEnv(t)
	c := e.client(t)
	src := filepath.Join(e.work, "many")
	body := strings.Repeat("A", 4096)
	for i := 0; i < 2000; i++ {
		liveWrite(t, filepath.Join(src, fmt.Sprintf("%04d.bin", i)), body)
	}
	e.mustTierB(t, c, "exists", src)
	pid := residentPID(c)

	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	var cancelledAt time.Time
	steps, progress, indeterminate := 0, 0, 0
	res, err := e.run(ctx, c, RunRequest{
		Args: []string{"copy", src, filepath.Join(e.work, "copied")},
		OnEvent: func(ev StreamEvent) {
			switch ev.Kind {
			case EventKindStep:
				steps++
			case EventKindProgress:
				progress++
				if ev.Progress != nil && ev.Progress.IsIndeterminate() {
					indeterminate++
				}
			default:
				return
			}
			if cancelledAt.IsZero() {
				cancelledAt = time.Now()
				cancel()
			}
		},
	})
	if err != nil {
		t.Fatalf("cancel: %v", err)
	}
	if cancelledAt.IsZero() {
		t.Fatalf("no step or progress event before the result: %+v", res)
	}
	stopTook := time.Since(cancelledAt)
	t.Logf("E9 steps=%d progress=%d indeterminate=%d stopMs=%d forced=%v", steps, progress, indeterminate, stopTook.Milliseconds(), res.ForcedTermination)
	if res.Transport != TransportTierB || res.Verdict != VerdictStopped || res.ExitCode != 16 || !res.Stopped {
		t.Fatalf("cancelled copy: %+v", res)
	}
	if res.ForcedTermination || stopTook > DefaultCancelGrace {
		t.Errorf("stop was not clean within the grace window: forced=%v took=%s", res.ForcedTermination, stopTook)
	}
	// The session stays usable and no trailing event of the stopped call reaches the next one.
	after := e.mustTierB(t, c, "exists", src)
	if after.EventCount != 0 || residentPID(c) != pid {
		t.Errorf("session after cancel: events=%d pid=%d want %d", after.EventCount, residentPID(c), pid)
	}
}

func TestLiveEngine_E9_HostTerminationLeavesNoChild(t *testing.T) {
	e := newLiveEnv(t)
	cmd := liveHost(e, "hang", e.stateDir, e.work, "")
	out, err := cmd.StdoutPipe()
	if err != nil {
		t.Fatal(err)
	}
	if err := cmd.Start(); err != nil {
		t.Fatal(err)
	}
	defer func() {
		_ = cmd.Process.Kill()
		_ = cmd.Wait()
	}()
	pid := 0
	if _, err := fmt.Fscanf(out, "RESIDENT %d\n", &pid); err != nil || pid == 0 {
		t.Fatalf("host did not report its resident child: pid=%d err=%v", pid, err)
	}
	if processGone(pid, 200*time.Millisecond) {
		t.Fatalf("resident child %d is not running before the host is killed", pid)
	}
	if err := cmd.Process.Kill(); err != nil {
		t.Fatal(err)
	}
	if !processGone(pid, 3*time.Second) {
		t.Errorf("resident child %d outlived its host", pid)
	}
}

// --- E10 --------------------------------------------------------------------

func TestLiveEngine_E10_LockedFileAndHolders(t *testing.T) {
	e := newLiveEnv(t)
	c := e.client(t)
	locked := filepath.Join(e.work, "locked.txt")
	liveWrite(t, locked, "locked")
	unlock := liveLock(t, locked)
	defer unlock()

	res := e.mustTierB(t, c, "hash", locked)
	if res.ExitCode != 2 || res.Outcome.Reason != "file-in-use" || res.Verdict != VerdictNotProven {
		t.Fatalf("locked hash: exit=%d reason=%q verdict=%q", res.ExitCode, res.Outcome.Reason, res.Verdict)
	}
	if res.Decision.AllowFallback || res.DowngradedFromTierB {
		t.Errorf("a busy file must not fall back in-process: %+v", res.Decision)
	}
	holders := e.mustTierB(t, c, "holders", locked)
	data, err := json.Marshal(holders.Response.Data)
	if err != nil {
		t.Fatal(err)
	}
	if holders.ExitCode != 0 || !strings.Contains(string(data), strconv.Itoa(os.Getpid())) {
		t.Errorf("holders does not name this process %d: exit=%d data=%s", os.Getpid(), holders.ExitCode, data)
	}
}

// --- E11 --------------------------------------------------------------------

func TestLiveEngine_E11_MoveDeleteUndo(t *testing.T) {
	e := newLiveEnv(t)
	c := e.client(t)
	dst := filepath.Join(e.work, "moved")
	if err := os.MkdirAll(dst, 0o700); err != nil {
		t.Fatal(err)
	}
	for _, verb := range []string{"move", "delete"} {
		for _, conflict := range []bool{false, true} {
			name := fmt.Sprintf("%s-conflict-%v.txt", verb, conflict)
			src := filepath.Join(e.work, name)
			liveWrite(t, src, "original")
			args := []string{verb, src, "--yes"}
			if verb == "move" {
				args = []string{verb, src, dst, "--yes"}
			}
			res := e.mustTierB(t, c, args...)
			if res.ExitCode != 0 || !res.Response.UndoAvailable || res.Response.UndoRunID == "" {
				t.Fatalf("%s: exit=%d undoAvailable=%v runId=%q", name, res.ExitCode, res.Response.UndoAvailable, res.Response.UndoRunID)
			}
			if conflict {
				liveWrite(t, src, "a newer file in the way")
			}
			undo := e.mustTierB(t, c, "undo", res.Response.UndoRunID)
			counts := undo.Response.SafeCounts()
			body, err := os.ReadFile(src)
			if err != nil {
				t.Fatalf("%s: %v", name, err)
			}
			if conflict {
				if counts["conflictCount"] != 1 || string(body) != "a newer file in the way" {
					t.Errorf("%s: conflict expected, counts=%v body=%q", name, counts, body)
				}
			} else if counts["restoredCount"] != 1 || string(body) != "original" {
				t.Errorf("%s: restore expected, exit=%d counts=%v body=%q", name, undo.ExitCode, counts, body)
			}
		}
	}
	e.assertNoPersonalState(t)
}

// --- E12 --------------------------------------------------------------------

func TestLiveEngine_E12_PartialFailureListsAndNoProse(t *testing.T) {
	e := newLiveEnv(t)
	c := e.client(t)
	src, dst := filepath.Join(e.work, "src"), filepath.Join(e.work, "dst")
	ok, busy := filepath.Join(src, "ok.txt"), filepath.Join(src, "busy.txt")
	liveWrite(t, ok, "ok")
	liveWrite(t, busy, "new")
	liveWrite(t, filepath.Join(dst, "busy.txt"), "old destination, other length")

	assertSafe := func(res *RunResult, err error) {
		t.Helper()
		text := res.SafeSummary()
		if err != nil {
			text += " " + err.Error()
		}
		for _, leak := range []string{e.work, "busy.txt", "ok.txt", `\`} {
			if strings.Contains(text, leak) {
				t.Errorf("diagnostic leaks %q: %q", leak, text)
			}
		}
		if res.Response.HasMessage && res.Response.rawMessage != "" && strings.Contains(text, res.Response.rawMessage) {
			t.Errorf("diagnostic carries the raw message: %q", text)
		}
	}

	clash, err := e.run(context.Background(), c, RunRequest{Args: []string{"copy", ok, busy, dst}})
	if clash == nil || clash.Response == nil {
		t.Fatalf("clash: %+v err=%v", clash, err)
	}
	if clash.Response.ClashList == "" || clash.Response.SafeCounts()["clashListItems"] != 1 {
		t.Errorf("clashList=%q counts=%v", clash.Response.ClashList, clash.Response.SafeCounts())
	}
	assertSafe(clash, err)

	unlock := liveLock(t, filepath.Join(dst, "busy.txt"))
	failed, err := e.run(context.Background(), c, RunRequest{Args: []string{"copy", ok, busy, dst, "replace"}})
	unlock()
	if failed == nil || failed.Response == nil {
		t.Fatalf("partial failure: %+v err=%v", failed, err)
	}
	if failed.ExitCode == 0 || failed.Response.FailedList == "" || len(failed.Response.Items) == 0 {
		t.Errorf("partial failure: exit=%d failedList=%q items=%d", failed.ExitCode, failed.Response.FailedList, len(failed.Response.Items))
	}
	t.Logf("E12 counts=%v", failed.Response.SafeCounts())
	assertSafe(failed, err)
}

// --- E13 --------------------------------------------------------------------

func TestLiveEngine_E13_KilledOrTimedOutChildDowngrades(t *testing.T) {
	e := newLiveEnv(t)
	c := e.client(t)

	e.mustTierB(t, c, "exists", e.work)
	pid := residentPID(c)
	h, err := windows.OpenProcess(windows.PROCESS_TERMINATE, false, uint32(pid))
	if err != nil {
		t.Fatal(err)
	}
	err = windows.TerminateProcess(h, 1)
	_ = windows.CloseHandle(h)
	if err != nil || !processGone(pid, 2*time.Second) {
		t.Fatalf("could not kill resident child %d: %v", pid, err)
	}
	res, err := e.run(context.Background(), c, RunRequest{Args: []string{"exists", e.work}})
	if err != nil || res.Transport != TransportTierA || !res.DowngradedFromTierB || res.ExitCode != 0 {
		t.Fatalf("after kill: %+v err=%v", res, err)
	}

	e.mustTierB(t, c, "exists", e.work)
	pid = residentPID(c)
	start := time.Now()
	res, err = e.run(context.Background(), c, RunRequest{
		Args:    []string{"wait", filepath.Join(e.work, "never.flag"), "--exists", "--timeout", "1s"},
		Timeout: 300 * time.Millisecond,
	})
	took := time.Since(start)
	if res == nil {
		t.Fatalf("after timeout: no result, err=%v", err)
	}
	t.Logf("E13 timeout: transport=%s code=%s exit=%d tookMs=%d err=%v", res.Transport, res.TierBDowngradeCode, res.ExitCode, took.Milliseconds(), err)
	if res.Transport != TransportTierA || !res.DowngradedFromTierB || res.TierBDowngradeCode != "tier-b-timeout" {
		t.Errorf("after timeout: %+v", res)
	}
	if took > 4*time.Second {
		t.Errorf("timeout path took %s", took)
	}
	if !processGone(pid, time.Second) {
		t.Errorf("timed-out resident child %d still runs", pid)
	}
}
