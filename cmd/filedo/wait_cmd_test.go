//go:build windows

package main

import (
	"bytes"
	"context"
	"encoding/binary"
	"encoding/json"
	"os"
	"os/exec"
	"path/filepath"
	"slices"
	"strconv"
	"strings"
	"testing"
	"time"
	"unicode/utf16"

	"golang.org/x/sys/windows"
)

// runWaitJSONForTest executes `filedo wait <args...>` in-process with --json
// captured into a buffer and returns the parsed machineAnswer and exit code.
func runWaitJSONForTest(t *testing.T, args []string) (machineAnswer, int) {
	t.Helper()
	resetRunOutcome()
	oldJSON := jsonOutputMode
	oldOut := jsonAnswerOut
	oldIH := globalInterruptHandler
	var buf bytes.Buffer
	jsonOutputMode = true
	jsonAnswerOut = &buf
	globalInterruptHandler = newInterruptHandlerNoSignals()
	defer func() {
		jsonOutputMode = oldJSON
		jsonAnswerOut = oldOut
		globalInterruptHandler = oldIH
		resetRunOutcome()
	}()

	hl := NewHistoryLogger(append([]string{"filedo", "wait"}, args...))
	hl.SetCommand("wait", "", "")
	_ = dispatchLine(append([]string{"wait"}, args...), hl, false)
	finishRun()

	raw := strings.TrimSpace(buf.String())
	if raw == "" {
		t.Fatalf("expected one JSON line on stdout, got empty output")
	}
	if strings.Contains(raw, "\n") {
		t.Fatalf("expected exactly one JSON line, got multiple:\n%s", raw)
	}
	var ans machineAnswer
	if err := json.Unmarshal([]byte(raw), &ans); err != nil {
		t.Fatalf("invalid JSON %q: %v", raw, err)
	}
	return ans, globalExitCode
}

func TestWait_ParseArgs(t *testing.T) {
	// Missing --timeout must be refused (no accidental endless waiting).
	if _, err := parseWaitArgs([]string{"a.txt", "--exists"}); failureExitCode(err) != 10 {
		t.Fatalf("missing timeout: want exit 10, got %v (code %d)", err, failureExitCode(err))
	}
	// Invalid or non-positive timeout.
	for _, bad := range []string{"0s", "-5s", "notaduration"} {
		if _, err := parseWaitArgs([]string{"a.txt", "--exists", "--timeout", bad}); failureExitCode(err) != 10 {
			t.Fatalf("timeout %q: want exit 10, got %v", bad, err)
		}
	}
	// Missing condition.
	if _, err := parseWaitArgs([]string{"a.txt", "--timeout", "5s"}); failureExitCode(err) != 10 {
		t.Fatalf("missing condition: want exit 10, got %v", err)
	}
	// Contradictory file conditions.
	if _, err := parseWaitArgs([]string{"a.txt", "--exists", "--absent", "--timeout", "5s"}); failureExitCode(err) != 10 {
		t.Fatalf("contradictory conditions: want exit 10, got %v", err)
	}
	// --from-start without --contains.
	if _, err := parseWaitArgs([]string{"a.txt", "--exists", "--from-start", "--timeout", "5s"}); failureExitCode(err) != 10 {
		t.Fatalf("from-start without contains: want exit 10, got %v", err)
	}
	// Empty --contains.
	if _, err := parseWaitArgs([]string{"a.txt", "--contains", "", "--timeout", "5s"}); failureExitCode(err) != 10 {
		t.Fatalf("empty contains: want exit 10, got %v", err)
	}
	// Invalid PID.
	if _, err := parseWaitArgs([]string{"--pid", "0", "--timeout", "5s"}); failureExitCode(err) != 10 {
		t.Fatalf("pid 0: want exit 10, got %v", err)
	}

	// Valid forms.
	o, err := parseWaitArgs([]string{"out.bin", "--stable", "3s", "--timeout", "1m"})
	if err != nil || o.fileCond != waitCondStable || o.stableFor != 3*time.Second || o.timeout != time.Minute {
		t.Fatalf("stable with duration: got %+v, err=%v", o, err)
	}
	o, err = parseWaitArgs([]string{"--stable", "out.bin", "--timeout", "10"})
	if err != nil || o.fileCond != waitCondStable || o.stableFor != defaultWaitStableFor || o.timeout != 10*time.Second {
		t.Fatalf("stable before path: got %+v, err=%v", o, err)
	}
	o, err = parseWaitArgs([]string{"app.log", "--contains", "done", "--contains", "failed", "--from-start", "--pid", "42", "--timeout", "30s"})
	if err != nil || o.fileCond != waitCondContains || len(o.contains) != 2 || !o.fromStart || !o.hasPID || o.pid != 42 {
		t.Fatalf("combined contains+pid: got %+v, err=%v", o, err)
	}
}

func TestWait_ExistsAndAbsent(t *testing.T) {
	dir := t.TempDir()
	target := filepath.Join(dir, "appear.txt")

	go func() {
		time.Sleep(80 * time.Millisecond)
		_ = os.WriteFile(target, []byte("hello"), 0o644)
	}()

	ans, code := runWaitJSONForTest(t, []string{target, "--exists", "--timeout", "3s"})
	if code != 0 || ans.Status != "done" {
		t.Fatalf("--exists: want exit 0 done, got code=%d ans=%+v", code, ans)
	}
	if ans.Data["matchedCondition"] != "exists" || ans.Data["watchMode"] != "native" {
		t.Fatalf("--exists data: %+v", ans.Data)
	}

	go func() {
		time.Sleep(80 * time.Millisecond)
		_ = os.Remove(target)
	}()

	ans, code = runWaitJSONForTest(t, []string{target, "--absent", "--timeout", "3s"})
	if code != 0 || ans.Status != "done" || ans.Data["matchedCondition"] != "absent" {
		t.Fatalf("--absent: want exit 0 done absent, got code=%d ans=%+v", code, ans)
	}
}

func TestWait_StableWaitsForGrowthToEnd(t *testing.T) {
	dir := t.TempDir()
	target := filepath.Join(dir, "growing.bin")
	if err := os.WriteFile(target, []byte("part1"), 0o644); err != nil {
		t.Fatal(err)
	}

	doneWriting := make(chan time.Time, 1)
	go func() {
		for _, chunk := range []string{"-part2", "-part3", "-part4"} {
			time.Sleep(60 * time.Millisecond)
			f, err := os.OpenFile(target, os.O_APPEND|os.O_WRONLY, 0o644)
			if err == nil {
				_, _ = f.WriteString(chunk)
				_ = f.Close()
			}
		}
		doneWriting <- time.Now()
	}()

	ans, code := runWaitJSONForTest(t, []string{target, "--stable", "180ms", "--poll", "40ms", "--timeout", "3s"})
	finishedAt := time.Now()
	lastWriteAt := <-doneWriting

	if code != 0 || ans.Status != "done" || ans.Data["matchedCondition"] != "stable" {
		t.Fatalf("--stable: want exit 0 done stable, got code=%d ans=%+v", code, ans)
	}
	if finishedAt.Sub(lastWriteAt) < 120*time.Millisecond {
		t.Fatalf("--stable returned too early after last write: delta=%v", finishedAt.Sub(lastWriteAt))
	}
	// Final size should be len("part1-part2-part3-part4") = 23.
	if sz, ok := ans.Numbers["size"].(float64); !ok || int64(sz) != 23 {
		t.Fatalf("expected final size 23, got %v", ans.Numbers["size"])
	}
}

func TestWait_UnlockedReportsHolderAndEndsOnRelease(t *testing.T) {
	dir := t.TempDir()
	target := filepath.Join(dir, "held.dat")
	if err := os.WriteFile(target, []byte("payload"), 0o644); err != nil {
		t.Fatal(err)
	}

	// Open an exclusive handle in-process to create a real sharing violation,
	// and release it after 150 ms.
	ptr, err := windows.UTF16PtrFromString(target)
	if err != nil {
		t.Fatal(err)
	}
	h, err := windows.CreateFile(ptr, windows.GENERIC_READ|windows.GENERIC_WRITE, 0, nil, windows.OPEN_EXISTING, windows.FILE_ATTRIBUTE_NORMAL, 0)
	if err != nil {
		t.Fatalf("CreateFile exclusive: %v", err)
	}

	// Stub Restart Manager holder lookup so we deterministically verify holder propagation
	// (self-PID is filtered out by waitFindFileHolders).
	oldFind := waitFindHoldersFn
	waitFindHoldersFn = func(string) []waitHolder {
		return []waitHolder{{PID: 7777, Name: "TestEditor.exe"}}
	}
	defer func() { waitFindHoldersFn = oldFind }()

	go func() {
		time.Sleep(150 * time.Millisecond)
		_ = windows.CloseHandle(h)
	}()

	ans, code := runWaitJSONForTest(t, []string{target, "--unlocked", "--poll", "40ms", "--timeout", "3s"})
	if code != 0 || ans.Status != "done" || ans.Data["matchedCondition"] != "unlocked" {
		t.Fatalf("--unlocked: want exit 0 done unlocked, got code=%d ans=%+v", code, ans)
	}
	holders, _ := ans.Data["holders"].([]interface{})
	if len(holders) == 0 {
		t.Fatalf("expected observed holder to be recorded in data.holders, got %+v", ans.Data)
	}

	// Now hold until timeout and verify exit 2 + holder in lastState.
	h2, err := windows.CreateFile(ptr, windows.GENERIC_READ|windows.GENERIC_WRITE, 0, nil, windows.OPEN_EXISTING, windows.FILE_ATTRIBUTE_NORMAL, 0)
	if err != nil {
		t.Fatalf("CreateFile exclusive 2: %v", err)
	}
	defer windows.CloseHandle(h2)

	ans, code = runWaitJSONForTest(t, []string{target, "--unlocked", "--poll", "40ms", "--timeout", "180ms"})
	if code != 2 || ans.Status != "not-proven" || ans.Reason != "timeout" {
		t.Fatalf("--unlocked timeout: want exit 2 not-proven timeout, got code=%d ans=%+v", code, ans)
	}
	if !strings.Contains(ans.Message, "TestEditor.exe") {
		t.Fatalf("expected holder name in timeout message, got %q", ans.Message)
	}
}

func TestWait_ContainsTailFromStartAndOr(t *testing.T) {
	dir := t.TempDir()
	logPath := filepath.Join(dir, "job.log")
	if err := os.WriteFile(logPath, []byte("old line: done\r\n"), 0o644); err != nil {
		t.Fatal(err)
	}

	// Default mode ignores pre-existing "done" and matches newly appended "failed".
	go func() {
		time.Sleep(100 * time.Millisecond)
		f, err := os.OpenFile(logPath, os.O_APPEND|os.O_WRONLY, 0o644)
		if err == nil {
			_, _ = f.WriteString("step 2: failed with code 5\r\n")
			_ = f.Close()
		}
	}()

	ans, code := runWaitJSONForTest(t, []string{logPath, "--contains", "done", "--contains", "failed", "--timeout", "3s"})
	if code != 0 || ans.Status != "done" {
		t.Fatalf("--contains tail OR: want exit 0 done, got code=%d ans=%+v", code, ans)
	}
	if ans.Data["matched"] != "failed" {
		t.Fatalf("expected matched='failed', got %v", ans.Data["matched"])
	}
	if line, _ := ans.Data["matchedLine"].(string); !strings.Contains(line, "failed with code 5") {
		t.Fatalf("expected matchedLine to contain 'failed with code 5', got %q", line)
	}

	// --from-start matches pre-existing "done" immediately.
	ans, code = runWaitJSONForTest(t, []string{logPath, "--contains", "done", "--contains", "failed", "--from-start", "--timeout", "2s"})
	if code != 0 || ans.Data["matched"] != "done" {
		t.Fatalf("--from-start: want matched='done', got code=%d ans=%+v", code, ans)
	}

	// UTF-16 LE BOM log file.
	u16Path := filepath.Join(dir, "ps.log")
	var u16Buf bytes.Buffer
	u16Buf.Write([]byte{0xFF, 0xFE})
	for _, r := range utf16.Encode([]rune("starting\r\nbuild ready\r\n")) {
		_ = binary.Write(&u16Buf, binary.LittleEndian, r)
	}
	if err := os.WriteFile(u16Path, u16Buf.Bytes(), 0o644); err != nil {
		t.Fatal(err)
	}
	ans, code = runWaitJSONForTest(t, []string{u16Path, "--contains", "build ready", "--from-start", "--timeout", "2s"})
	if code != 0 || ans.Data["matched"] != "build ready" {
		t.Fatalf("UTF-16 LE contains: want matched='build ready', got code=%d ans=%+v", code, ans)
	}
}

func TestWait_PidExitAndMissingPid(t *testing.T) {
	cmd := exec.Command("cmd.exe", "/c", "ping -n 1 127.0.0.1 >nul & exit 7")
	if err := cmd.Start(); err != nil {
		t.Fatalf("start child: %v", err)
	}
	pid := cmd.Process.Pid
	defer func() { _ = cmd.Wait() }()

	ans, code := runWaitJSONForTest(t, []string{"--pid", strconv.Itoa(pid), "--timeout", "5s"})
	if code != 0 || ans.Status != "done" || ans.Data["matchedCondition"] != "pid-exit" {
		t.Fatalf("--pid: want exit 0 done pid-exit, got code=%d ans=%+v", code, ans)
	}
	if pc, ok := ans.Data["processExitCode"].(float64); !ok || int(pc) != 7 {
		t.Fatalf("expected processExitCode=7, got %v", ans.Data["processExitCode"])
	}

	// Non-existent PID returns exit 11 (unavailable target).
	ans, code = runWaitJSONForTest(t, []string{"--pid", "99999999", "--timeout", "1s"})
	if code != 11 {
		t.Fatalf("missing pid: want exit 11, got code=%d ans=%+v", code, ans)
	}
}

func TestWait_TimeoutAndNetworkPollMode(t *testing.T) {
	dir := t.TempDir()
	missing := filepath.Join(dir, "never-created.tmp")

	ans, code := runWaitJSONForTest(t, []string{missing, "--exists", "--timeout", "150ms"})
	if code != 2 || ans.Status != "not-proven" || ans.Reason != "timeout" {
		t.Fatalf("timeout: want exit 2 not-proven timeout, got code=%d ans=%+v", code, ans)
	}
	if el, ok := ans.Numbers["elapsedMs"].(float64); !ok || el < 100 {
		t.Fatalf("expected elapsedMs >= 100, got %v", ans.Numbers["elapsedMs"])
	}

	// Network path classification.
	if !waitIsNetworkPath(`\\server\share\file.txt`) {
		t.Fatal("UNC path must be classified as network")
	}
	if !waitIsNetworkPath(`\\?\UNC\server\share\file.txt`) {
		t.Fatal("extended UNC path must be classified as network")
	}
	if waitIsNetworkPath(dir) {
		t.Fatalf("local temp dir %q must not be classified as network", dir)
	}

	// Verify poll mode is selected when waitIsNetworkPathFn returns true.
	oldNet := waitIsNetworkPathFn
	waitIsNetworkPathFn = func(string) bool { return true }
	defer func() { waitIsNetworkPathFn = oldNet }()

	ans, code = runWaitJSONForTest(t, []string{missing, "--exists", "--timeout", "120ms", "--poll", "50ms"})
	if code != 2 || ans.Data["watchMode"] != "poll" {
		t.Fatalf("network watchMode: want exit 2 watchMode=poll, got code=%d data=%+v", code, ans.Data)
	}
}

func TestWait_StopCancelsImmediately(t *testing.T) {
	dir := t.TempDir()
	missing := filepath.Join(dir, "cancel-target.tmp")

	resetRunOutcome()
	oldJSON := jsonOutputMode
	oldOut := jsonAnswerOut
	oldIH := globalInterruptHandler
	var buf bytes.Buffer
	jsonOutputMode = true
	jsonAnswerOut = &buf
	ih := newInterruptHandlerNoSignals()
	globalInterruptHandler = ih
	defer func() {
		jsonOutputMode = oldJSON
		jsonAnswerOut = oldOut
		globalInterruptHandler = oldIH
		resetRunOutcome()
	}()

	go func() {
		time.Sleep(80 * time.Millisecond)
		ih.interrupted.Store(true)
		ih.cancel()
	}()

	start := time.Now()
	hl := NewHistoryLogger([]string{"filedo", "wait", missing, "--exists", "--timeout", "10s"})
	_ = dispatchLine([]string{"wait", missing, "--exists", "--timeout", "10s"}, hl, false)
	finishRun()
	elapsed := time.Since(start)

	if globalExitCode != 16 {
		t.Fatalf("stop: want exit 16, got %d (out=%s)", globalExitCode, buf.String())
	}
	if elapsed > 2*time.Second {
		t.Fatalf("stop took too long: %v", elapsed)
	}
}

func TestParseWaitArgsDelay(t *testing.T) {
	o, err := parseWaitArgs([]string{"--for", "700ms", "nohist"})
	if err != nil || !o.hasDelay || o.delay != 700*time.Millisecond || o.conditionLabel() != "delay" {
		t.Fatalf("--for: o=%+v err=%v", o, err)
	}
	for _, zero := range []string{"0", "0s", "0ms", "0m", "0d"} {
		o, err := parseWaitArgs([]string{"--for", zero})
		if err != nil || !o.hasDelay || o.delay != 0 || o.conditionLabel() != "delay" {
			t.Fatalf("--for %q: want zero delay, got o=%+v err=%v", zero, o, err)
		}
	}
	for _, bad := range [][]string{
		{"--for", "1s", "--timeout", "2s"},
		{"--for", "0s", "--timeout", "2s"},
		{"--for", "1s", "--exists", "x"},
		{"--for", "0s", "--any"},
		{"--for", "0s", "--all"},
		{"--for", "1s", "x"},
		{"--for", "1s", "--pid", "1"},
		{"--for", "-1s"},
		{"--for", "-500ms"},
		{"--for", "-0s"},
		{"--for", "-0"},
		{"--for", "0s", "--allow-missing"},
	} {
		if _, err := parseWaitArgs(bad); failureExitCode(err) != 10 {
			t.Errorf("%v: want exit 10 refusal, got %v", bad, err)
		}
	}
}

func TestWait_ZeroDelayNoOpAndStrictDurations(t *testing.T) {
	for _, zero := range []string{"0s", "0ms", "0", "0m"} {
		ans, code := runWaitJSONForTest(t, []string{"--for", zero})
		if code != 0 || ans.Status != "done" {
			t.Fatalf("--for %q: want exit 0 done, got code=%d ans=%+v", zero, code, ans)
		}
		if el, ok := ans.Data["elapsedMs"].(float64); !ok || int64(el) != 0 {
			t.Fatalf("--for %q: want elapsedMs=0, got %v", zero, ans.Data["elapsedMs"])
		}
		if dl, ok := ans.Data["delayMs"].(float64); !ok || int64(dl) != 0 {
			t.Fatalf("--for %q: want delayMs=0, got %v", zero, ans.Data["delayMs"])
		}
		if sat, ok := ans.Data["satisfied"].(bool); !ok || !sat {
			t.Fatalf("--for %q: want satisfied=true, got %v", zero, ans.Data["satisfied"])
		}
	}
	// Non-delay duration flags must remain strictly positive.
	for _, args := range [][]string{
		{"a.txt", "--exists", "--timeout", "0s"},
		{"a.txt", "--exists", "--timeout", "1s", "--poll", "0ms"},
		{"a.txt", "--stable", "0s", "--timeout", "1s"},
		{"a.txt", "--stable-for", "0ms", "--timeout", "1s"},
		{"--port", "8080", "--probe-timeout", "0s", "--timeout", "1s"},
		{"--url", "http://127.0.0.1:8080/health", "--request-timeout", "0s", "--timeout", "1s"},
		{"a.txt", "--exists", "--timeout", "-1s"},
	} {
		if _, err := parseWaitArgs(args); failureExitCode(err) != 10 {
			t.Errorf("%v: want exit 10, got %v", args, err)
		}
	}
}

func TestWait_MultiPidParseArgsAndAllCompat(t *testing.T) {
	o, err := parseWaitArgs([]string{"--pid", "30", "--pid", "10", "--pid", "30", "--pid", "20", "--timeout", "5s"})
	if err != nil {
		t.Fatalf("multi-pid parse failed: %v", err)
	}
	if !slices.Equal(o.pids, []uint32{30, 10, 20}) || o.pid != 30 || !o.hasPID || o.pidAny {
		t.Fatalf("unexpected dedup/order: pids=%v pid=%d pidAny=%v", o.pids, o.pid, o.pidAny)
	}
	if o.targetLabel() != "pids:30,10,20" || o.conditionLabel() != "pid-exit" {
		t.Fatalf("unexpected labels: target=%q cond=%q", o.targetLabel(), o.conditionLabel())
	}

	// --all with --contains alone (or with one PID) remains an alias for --from-start.
	o, err = parseWaitArgs([]string{"app.log", "--contains", "ok", "--all", "--timeout", "5s"})
	if err != nil || !o.fromStart {
		t.Fatalf("--contains --all: want fromStart=true, got o=%+v err=%v", o, err)
	}
	o, err = parseWaitArgs([]string{"app.log", "--contains", "ok", "--all", "--pid", "42", "--timeout", "5s"})
	if err != nil || !o.fromStart {
		t.Fatalf("--contains --all --pid 42: want fromStart=true, got o=%+v err=%v", o, err)
	}
	// With multiple PIDs, --all selects multi-PID wait-all without forcing --from-start.
	o, err = parseWaitArgs([]string{"app.log", "--contains", "ok", "--all", "--pid", "10", "--pid", "20", "--timeout", "5s"})
	if err != nil || o.fromStart || !o.pidAll {
		t.Fatalf("--contains --all multi-pid: want fromStart=false pidAll=true, got o=%+v err=%v", o, err)
	}

	for _, bad := range [][]string{
		{"--pid", "1", "--pid", "2", "--any", "--all", "--timeout", "5s"},
		{"a.txt", "--exists", "--any", "--timeout", "5s"},
		{"a.txt", "--exists", "--all", "--timeout", "5s"},
		{"--port", "8080", "--any", "--timeout", "5s"},
		{"--url", "http://127.0.0.1:8080", "--all", "--timeout", "5s"},
	} {
		if _, err := parseWaitArgs(bad); failureExitCode(err) != 10 {
			t.Errorf("%v: want exit 10, got %v", bad, err)
		}
	}
}

func TestWait_SinglePidIncludesProcessesArray(t *testing.T) {
	cmd := exec.Command("cmd.exe", "/c", "ping -n 1 127.0.0.1 >nul & exit 5")
	if err := cmd.Start(); err != nil {
		t.Fatalf("start child: %v", err)
	}
	pid := uint32(cmd.Process.Pid)
	defer func() { _ = cmd.Wait() }()

	ans, code := runWaitJSONForTest(t, []string{"--pid", strconv.FormatUint(uint64(pid), 10), "--timeout", "5s"})
	if code != 0 || ans.Data["matchedCondition"] != "pid-exit" {
		t.Fatalf("single pid: want exit 0 pid-exit, got code=%d ans=%+v", code, ans)
	}
	if got, _ := ans.Data["pid"].(float64); uint32(got) != pid {
		t.Fatalf("want data.pid=%d, got %v", pid, ans.Data["pid"])
	}
	if pc, _ := ans.Data["processExitCode"].(float64); int(pc) != 5 {
		t.Fatalf("want data.processExitCode=5, got %v", ans.Data["processExitCode"])
	}
	procs, _ := ans.Data["processes"].([]interface{})
	if len(procs) != 1 {
		t.Fatalf("want 1 process entry, got %+v", ans.Data["processes"])
	}
	row := procs[0].(map[string]interface{})
	if uint32(row["pid"].(float64)) != pid || row["status"] != "exited" || int(row["exitCode"].(float64)) != 5 {
		t.Fatalf("unexpected process row: %+v", row)
	}
}

func TestWait_MultiPidAllAnyMissingAndError(t *testing.T) {
	oldOpen := waitOpenProcessFn
	oldExit := waitProcessExitCodeFn
	oldClose := waitCloseHandleFn
	oldSleep := waitSleepOrSignalFn
	defer func() {
		waitOpenProcessFn = oldOpen
		waitProcessExitCodeFn = oldExit
		waitCloseHandleFn = oldClose
		waitSleepOrSignalFn = oldSleep
	}()
	waitCloseHandleFn = func(windows.Handle) error { return nil }

	// Helper to run deterministic handle states without spawning OS processes.
	type fakeProc struct {
		exitAfter int
		exitCode  int
		openErr   error
	}
	installTyped := func(procs map[uint32]*fakeProc, calls *int, maxHandles *int) {
		polls := map[windows.Handle]int{}
		byHandle := map[windows.Handle]*fakeProc{}
		waitOpenProcessFn = func(pid uint32) (windows.Handle, error) {
			fp, ok := procs[pid]
			if !ok {
				return 0, os.ErrNotExist
			}
			if fp.openErr != nil {
				return 0, fp.openErr
			}
			h := windows.Handle(0x10000 + uintptr(pid))
			byHandle[h] = fp
			return h, nil
		}
		waitProcessExitCodeFn = func(h windows.Handle) (bool, int, error) {
			fp := byHandle[h]
			polls[h]++
			if polls[h] >= fp.exitAfter {
				return true, fp.exitCode, nil
			}
			return false, 0, nil
		}
		waitSleepOrSignalFn = func(_ context.Context, _ *waitCancelEvent, handles []windows.Handle, _ time.Duration) (int, bool) {
			if calls != nil {
				*calls++
			}
			if maxHandles != nil && len(handles) > *maxHandles {
				*maxHandles = len(handles)
			}
			return -1, false
		}
	}

	// 1. Default (--all) waits until both PIDs exit and deduplicates caller order.
	installTyped(map[uint32]*fakeProc{
		11: {exitAfter: 1, exitCode: 3},
		22: {exitAfter: 3, exitCode: 9},
	}, nil, nil)
	ans, code := runWaitJSONForTest(t, []string{"--pid", "11", "--pid", "22", "--pid", "11", "--timeout", "5s"})
	if code != 0 || ans.Status != "done" || ans.Data["matchedCondition"] != "pid-exit" {
		t.Fatalf("multi-pid default all: code=%d ans=%+v", code, ans)
	}
	procs := ans.Data["processes"].([]interface{})
	if len(procs) != 2 {
		t.Fatalf("want 2 processes, got %+v", procs)
	}
	r0, r1 := procs[0].(map[string]interface{}), procs[1].(map[string]interface{})
	if uint32(r0["pid"].(float64)) != 11 || r0["status"] != "exited" || int(r0["exitCode"].(float64)) != 3 ||
		uint32(r1["pid"].(float64)) != 22 || r1["status"] != "exited" || int(r1["exitCode"].(float64)) != 9 {
		t.Fatalf("unexpected rows: %+v, %+v", r0, r1)
	}

	// 2. --any succeeds as soon as the first PID exits while the other is still running.
	installTyped(map[uint32]*fakeProc{
		11: {exitAfter: 10, exitCode: 0},
		22: {exitAfter: 2, exitCode: 7},
	}, nil, nil)
	ans, code = runWaitJSONForTest(t, []string{"--pid", "11", "--pid", "22", "--any", "--timeout", "5s"})
	if code != 0 || uint32(ans.Data["pid"].(float64)) != 22 || int(ans.Data["processExitCode"].(float64)) != 7 {
		t.Fatalf("multi-pid --any: code=%d ans=%+v", code, ans)
	}
	procs = ans.Data["processes"].([]interface{})
	if procs[0].(map[string]interface{})["status"] != "running" || procs[1].(map[string]interface{})["status"] != "exited" {
		t.Fatalf("multi-pid --any rows: %+v", procs)
	}

	// 3. Missing PIDs without --allow-missing fail with exit 11 naming the missing PIDs.
	installTyped(map[uint32]*fakeProc{
		11: {exitAfter: 1, exitCode: 0},
	}, nil, nil)
	ans, code = runWaitJSONForTest(t, []string{"--pid", "11", "--pid", "888", "--pid", "999", "--timeout", "5s"})
	if code != 11 || !strings.Contains(ans.Message, "888") || !strings.Contains(ans.Message, "999") {
		t.Fatalf("missing without --allow-missing: code=%d msg=%q", code, ans.Message)
	}
	procs = ans.Data["processes"].([]interface{})
	if len(procs) != 3 || procs[1].(map[string]interface{})["status"] != "already-gone" {
		t.Fatalf("missing rows: %+v", procs)
	}

	// 4. --allow-missing records already-gone and succeeds with --all and --any.
	installTyped(map[uint32]*fakeProc{
		11: {exitAfter: 2, exitCode: 4},
	}, nil, nil)
	ans, code = runWaitJSONForTest(t, []string{"--pid", "999", "--pid", "11", "--allow-missing", "--timeout", "5s"})
	if code != 0 || ans.Data["matchedCondition"] != "pid-exit" {
		t.Fatalf("allow-missing --all: code=%d ans=%+v", code, ans)
	}
	procs = ans.Data["processes"].([]interface{})
	if procs[0].(map[string]interface{})["status"] != "already-gone" || procs[1].(map[string]interface{})["status"] != "exited" {
		t.Fatalf("allow-missing --all rows: %+v", procs)
	}
	ans, code = runWaitJSONForTest(t, []string{"--pid", "999", "--pid", "888", "--allow-missing", "--timeout", "5s"})
	if code != 0 || ans.Data["matchedCondition"] != "pid-missing" {
		t.Fatalf("allow-missing all gone: code=%d ans=%+v", code, ans)
	}

	// 5. Open error in multi-PID mode records status="error" and fails non-zero under --all after runnable PIDs finish.
	installTyped(map[uint32]*fakeProc{
		11: {openErr: windows.ERROR_ACCESS_DENIED},
		22: {exitAfter: 2, exitCode: 0},
	}, nil, nil)
	ans, code = runWaitJSONForTest(t, []string{"--pid", "11", "--pid", "22", "--timeout", "5s"})
	if code == 0 {
		t.Fatalf("expected non-zero exit when one PID has open error in --all, got ans=%+v", ans)
	}
	procs = ans.Data["processes"].([]interface{})
	r0, r1 = procs[0].(map[string]interface{}), procs[1].(map[string]interface{})
	if r0["status"] != "error" || r0["error"] == "" || r1["status"] != "exited" {
		t.Fatalf("error rows: %+v, %+v", r0, r1)
	}

	// 6. > MAXIMUM_WAIT_OBJECTS (64) handles stay within 63 (+ cancel event = 64) and finish cleanly.
	many := map[uint32]*fakeProc{}
	args := make([]string, 0, 70*2+2)
	for i := uint32(1); i <= 70; i++ {
		many[i] = &fakeProc{exitAfter: 2, exitCode: 0}
		args = append(args, "--pid", strconv.FormatUint(uint64(i), 10))
	}
	args = append(args, "--timeout", "5s")
	maxHandles := 0
	installTyped(many, nil, &maxHandles)
	ans, code = runWaitJSONForTest(t, args)
	if code != 0 || len(ans.Data["processes"].([]interface{})) != 70 {
		t.Fatalf("70-pid wait: code=%d len=%d", code, len(ans.Data["processes"].([]interface{})))
	}
	if maxHandles == 0 || maxHandles >= waitMaximumObjects {
		t.Fatalf("expected batched handles in 1..%d, got maxHandles=%d", waitMaximumObjects-1, maxHandles)
	}
}

func TestWait_HandleBatchCoversAllHandles(t *testing.T) {
	handles := make([]windows.Handle, 130)
	for i := range handles {
		handles[i] = windows.Handle(i + 1)
	}
	seen := make([]bool, len(handles))
	start := 0
	for step := 0; step < 3; step++ {
		batch, idxs, next := waitHandleBatch(handles, start, 62)
		if len(batch) != 62 || len(idxs) != 62 {
			t.Fatalf("step %d: want batch size 62, got %d/%d", step, len(batch), len(idxs))
		}
		for _, idx := range idxs {
			seen[idx] = true
		}
		start = next
	}
	for i, ok := range seen {
		if !ok {
			t.Fatalf("handle index %d was not covered across rotating batches", i)
		}
	}
}

// A file written anew is new text also when its size stays the same or grows; the
// lines that did not change are not (FILEDO-1368).
func TestWaitTextScanner_FileWrittenAnew(t *testing.T) {
	utf16 := func(s string) string {
		b := []byte{0xFF, 0xFE}
		for _, r := range s {
			b = append(b, byte(r), byte(r>>8))
		}
		return string(b)
	}
	long := strings.Repeat("old line\n", 20000)
	for _, tc := range []struct{ name, before, after, line string }{
		{"same size", "state: WAIT\n", "state: DONE\n", "state: DONE"},
		{"same size without a line end", "state: WAIT", "state: DONE", "state: DONE"},
		{"longer", "x\nx\nx\n", "DONE\ny\ny\ny\ny\n", "DONE"},
		{"shorter", "a long first line\n", "DONE\n", "DONE"},
		{"longer than the window", long, "new DONE\n" + long + long, "new DONE"},
		{"UTF-16", utf16("a\nWAIT\n"), utf16("a\nDONE\n"), "DONE"},
		{"closing tag written over", "<l>\nDONE old\n</l>", "<l>\nDONE old\nother</l>", ""},
		{"new line over the closing tag", "<l>\nDONE old\n</l>", "<l>\nDONE old\nDONE new\n</l>", "DONE new"},
		{"appended", "DONE old\n", "DONE old\nother\n", ""},
	} {
		path := filepath.Join(t.TempDir(), "s.txt")
		if err := os.WriteFile(path, []byte(tc.before), 0o644); err != nil {
			t.Fatal(err)
		}
		s := newWaitTextScanner(path, false, []string{"DONE"})
		if ok, _, line, _, _, _, err := s.scan(path, []string{"DONE"}); ok || err != nil {
			t.Fatalf("%s: old text matched %q, %v", tc.name, line, err)
		}
		if err := os.WriteFile(path, []byte(tc.after), 0o644); err != nil {
			t.Fatal(err)
		}
		later := time.Now().Add(time.Second)
		if err := os.Chtimes(path, later, later); err != nil {
			t.Fatal(err)
		}
		ok, _, line, _, _, _, err := s.scan(path, []string{"DONE"})
		if err != nil || ok != (tc.line != "") || line != tc.line {
			t.Errorf("%s: matched %v %q, %v; want %q", tc.name, ok, line, err, tc.line)
		}
	}
}

// While a file does not change it stays closed, so another program can replace it.
func TestWaitTextScanner_LeavesAnUnchangedFileClosed(t *testing.T) {
	path := filepath.Join(t.TempDir(), "s.txt")
	if err := os.WriteFile(path, []byte("x\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	opened := 0
	open := waitOpenSharedReadFn
	waitOpenSharedReadFn = func(p string) (*os.File, error) { opened++; return open(p) }
	defer func() { waitOpenSharedReadFn = open }()
	s := newWaitTextScanner(path, true, []string{"DONE"})
	for range 20 {
		if ok, _, _, _, _, _, err := s.scan(path, []string{"DONE"}); ok || err != nil {
			t.Fatal(ok, err)
		}
	}
	if opened > 3 {
		t.Fatalf("an unchanged file was opened %d times in 20 looks", opened)
	}
}

func setupWaitMessageTestConfig(t *testing.T, messagesDir string) string {
	t.Helper()
	stateDir := t.TempDir()
	t.Setenv("FILEDO_STATE_DIR", stateDir)
	raw, err := json.Marshal(map[string]interface{}{
		"agents": map[string]interface{}{
			"messagesDir": messagesDir,
		},
	})
	if err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(stateDir, cliSettingsFileName), raw, 0o600); err != nil {
		t.Fatal(err)
	}
	return stateDir
}

func TestWait_MessageParseArgs(t *testing.T) {
	o, err := parseWaitArgs([]string{"--message", "--timeout", "5s"})
	if err != nil || !o.waitMessage || o.timeout != 5*time.Second {
		t.Fatalf("basic --message: got %+v, err=%v", o, err)
	}
	if o.conditionLabel() != "agent-message" || o.targetLabel() != "agent-message" {
		t.Fatalf("labels: cond=%q target=%q", o.conditionLabel(), o.targetLabel())
	}

	o, err = parseWaitArgs([]string{"--message", "--kind", "stop,pause", "--kind", "Attention", "--kind", "stop", "--agent-id", "a1", "--project", "p1", "--ticket", "T-1", "--poll", "50ms", "--timeout", "5s"})
	if err != nil || !o.waitMessage || !slices.Equal(o.msgKinds, []string{"stop", "pause", "attention"}) ||
		o.agentID != "a1" || o.agentProject != "p1" || o.agentTicket != "T-1" || o.poll != 50*time.Millisecond {
		t.Fatalf("full --message: got %+v, err=%v", o, err)
	}

	badCases := [][]string{
		{"--message"},
		{"--message=true", "--timeout", "5s"},
		{"--message", "--kind", "invalid", "--timeout", "5s"},
		{"--message", "--kind", "", "--timeout", "5s"},
		{"--message", "--kind", "stop,", "--timeout", "5s"},
		{"--kind", "stop", "--timeout", "5s"},
		{"--agent-id", "a1", "--timeout", "5s"},
		{"--project", "p1", "--timeout", "5s"},
		{"--ticket", "T-1", "--timeout", "5s"},
		{"--message", "somefile.txt", "--timeout", "5s"},
		{"--message", "somefile.txt", "--exists", "--timeout", "5s"},
		{"--message", "somefile.txt", "--absent", "--timeout", "5s"},
		{"--message", "somefile.txt", "--stable", "--timeout", "5s"},
		{"--message", "somefile.txt", "--unlocked", "--timeout", "5s"},
		{"--message", "somefile.txt", "--contains", "x", "--timeout", "5s"},
		{"--message", "--pid", "42", "--timeout", "5s"},
		{"--message", "--port", "80", "--timeout", "5s"},
		{"--message", "--listen-pid", "42", "--timeout", "5s"},
		{"--message", "--url", "http://127.0.0.1", "--timeout", "5s"},
		{"--message", "--device", "usb", "--timeout", "5s"},
		{"--message", "--name", "notepad.exe", "--timeout", "5s"},
		{"--message", "--for", "1s"},
		{"--message", "--agent-id", "   ", "--timeout", "5s"},
		{"--message", "--project", "bad\nkey", "--timeout", "5s"},
		{"--message", "--ticket", "", "--timeout", "5s"},
	}
	for _, args := range badCases {
		if _, err := parseWaitArgs(args); failureExitCode(err) != 10 {
			t.Errorf("parseWaitArgs(%v): want exit 10, got %v (code %d)", args, err, failureExitCode(err))
		}
	}
}

func TestWait_MessageNotConfiguredAndUnknown(t *testing.T) {
	// 1. Unconfigured messagesDir -> exit 10, refused, not-configured.
	t.Setenv("FILEDO_STATE_DIR", t.TempDir())
	ans, code := runWaitJSONForTest(t, []string{"--message", "--timeout", "500ms"})
	if code != 10 || ans.Status != "refused" || ans.Reason != reasonNotConfigured || ans.Data["status"] != agentsStatusNotConfigured {
		t.Fatalf("not-configured: code=%d ans=%+v", code, ans)
	}

	// 2. Nonexistent configured messagesDir -> exit 2, unreadable, unknown.
	missingDir := filepath.Join(t.TempDir(), "does-not-exist")
	setupWaitMessageTestConfig(t, missingDir)
	ans, code = runWaitJSONForTest(t, []string{"--message", "--timeout", "500ms"})
	if code != 2 || ans.Status != "not-proven" || ans.Reason != reasonUnreadable || ans.Data["status"] != agentsStatusUnknown {
		t.Fatalf("missing messagesDir: code=%d ans=%+v", code, ans)
	}

	// 3. Configured messagesDir is a regular file -> exit 2, unreadable, unknown.
	filePath := filepath.Join(t.TempDir(), "not-a-dir")
	if err := os.WriteFile(filePath, []byte("x"), 0o600); err != nil {
		t.Fatal(err)
	}
	setupWaitMessageTestConfig(t, filePath)
	ans, code = runWaitJSONForTest(t, []string{"--message", "--timeout", "500ms"})
	if code != 2 || ans.Status != "not-proven" || ans.Reason != reasonUnreadable || ans.Data["status"] != agentsStatusUnknown {
		t.Fatalf("file messagesDir: code=%d ans=%+v", code, ans)
	}

	// 4. Invalid JSON in cli-settings.json -> exit 2, unreadable, unknown.
	badState := t.TempDir()
	t.Setenv("FILEDO_STATE_DIR", badState)
	if err := os.WriteFile(filepath.Join(badState, cliSettingsFileName), []byte("{broken"), 0o600); err != nil {
		t.Fatal(err)
	}
	ans, code = runWaitJSONForTest(t, []string{"--message", "--timeout", "500ms"})
	if code != 2 || ans.Status != "not-proven" || ans.Reason != reasonUnreadable || ans.Data["status"] != agentsStatusUnknown {
		t.Fatalf("invalid settings JSON: code=%d ans=%+v", code, ans)
	}
}

func TestWait_MessageWakesPromptlyAndReadOnly(t *testing.T) {
	messagesDir := t.TempDir() // messages/ does not exist yet (proves ancestor watching)
	setupWaitMessageTestConfig(t, messagesDir)
	cfg := agentsConfig{MessagesDir: messagesDir}

	sentCh := make(chan string, 1)
	go func() {
		time.Sleep(80 * time.Millisecond)
		res := SendAgentMessage(cfg, agentSendRequest{
			Kind:    agentMsgKindAttention,
			ToAgent: "receiver-1",
			Sender:  agentIdentity{ID: "sender-1", Name: "SenderOne", Program: "cli-test"},
			Text:    "do not leak this secret body",
		})
		if res.Status == agentsStatusOK && res.Sent != nil {
			sentCh <- res.Sent.ID
		} else {
			sentCh <- ""
		}
	}()

	start := time.Now()
	ans, code := runWaitJSONForTest(t, []string{"--message", "--agent-id", "receiver-1", "--timeout", "3s"})
	elapsed := time.Since(start)
	sentID := <-sentCh
	if sentID == "" {
		t.Fatal("failed to send test message")
	}
	if code != 0 || ans.Status != "done" {
		t.Fatalf("wake: want exit 0 done, got code=%d ans=%+v", code, ans)
	}
	if elapsed > 1500*time.Millisecond {
		t.Fatalf("wake took too long: %v", elapsed)
	}
	if ans.Data["condition"] != "agent-message" || ans.Data["satisfied"] != true || ans.Data["watchMode"] != "native" {
		t.Fatalf("unexpected data: %+v", ans.Data)
	}
	msg, ok := ans.Data["message"].(map[string]interface{})
	if !ok {
		t.Fatalf("missing data.message: %+v", ans.Data)
	}
	if msg["id"] != sentID || msg["kind"] != agentMsgKindAttention || msg["readWith"] != mcpAgentsToolName || msg["at"] == "" {
		t.Fatalf("unexpected data.message: %+v", msg)
	}
	if _, hasText := msg["text"]; hasText {
		t.Fatalf("data.message must not leak message text: %+v", msg)
	}
	sender, ok := msg["sender"].(map[string]interface{})
	if !ok || sender["id"] != "sender-1" || sender["name"] != "SenderOne" {
		t.Fatalf("unexpected data.message.sender: %+v", msg["sender"])
	}
	target, ok := msg["target"].(map[string]interface{})
	if !ok || target["type"] != agentTargetAgent || target["value"] != "receiver-1" {
		t.Fatalf("unexpected data.message.target: %+v", msg["target"])
	}
	if _, err := os.Stat(filepath.Join(messagesDir, "acks")); !os.IsNotExist(err) {
		t.Fatalf("wait --message must be strictly read-only; acks/ should not exist, err=%v", err)
	}
}

func TestWait_MessageTimeoutWhenNoneArrives(t *testing.T) {
	messagesDir := t.TempDir()
	setupWaitMessageTestConfig(t, messagesDir)

	ans, code := runWaitJSONForTest(t, []string{"--message", "--agent-id", "receiver-1", "--timeout", "200ms", "--poll", "50ms"})
	if code != 2 || ans.Status != "not-proven" || ans.Reason != reasonTimeout {
		t.Fatalf("timeout: want exit 2 not-proven timeout, got code=%d ans=%+v", code, ans)
	}
	if ans.Data["condition"] != "agent-message" || ans.Data["satisfied"] != false {
		t.Fatalf("timeout data: %+v", ans.Data)
	}
}

func TestWait_MessageKindFilterAndOtherAgentsIgnored(t *testing.T) {
	messagesDir := t.TempDir()
	setupWaitMessageTestConfig(t, messagesDir)
	cfg := agentsConfig{MessagesDir: messagesDir}

	wantCh := make(chan string, 1)
	go func() {
		time.Sleep(50 * time.Millisecond)
		_ = SendAgentMessage(cfg, agentSendRequest{
			Kind:    agentMsgKindInfo,
			ToAgent: "receiver-1",
			Sender:  agentIdentity{ID: "sender-a", Name: "SenderA"},
			Text:    "filtered out by kind",
		})
		time.Sleep(40 * time.Millisecond)
		_ = SendAgentMessage(cfg, agentSendRequest{
			Kind:    agentMsgKindStop,
			ToAgent: "other-agent",
			Sender:  agentIdentity{ID: "sender-b", Name: "SenderB"},
			Text:    "for someone else",
		})
		time.Sleep(50 * time.Millisecond)
		res := SendAgentMessage(cfg, agentSendRequest{
			Kind:      agentMsgKindStop,
			ToProject: "proj-x",
			Sender:    agentIdentity{ID: "sender-c", Name: "SenderC"},
			Text:      "matching stop",
		})
		if res.Status == agentsStatusOK && res.Sent != nil {
			wantCh <- res.Sent.ID
		} else {
			wantCh <- ""
		}
	}()

	ans, code := runWaitJSONForTest(t, []string{"--message", "--agent-id", "receiver-1", "--project", "proj-x", "--kind", "stop,pause", "--timeout", "3s"})
	wantID := <-wantCh
	if wantID == "" {
		t.Fatal("failed to send matching stop message")
	}
	if code != 0 || ans.Status != "done" {
		t.Fatalf("filtered wake: code=%d ans=%+v", code, ans)
	}
	msg := ans.Data["message"].(map[string]interface{})
	if msg["id"] != wantID || msg["kind"] != agentMsgKindStop {
		t.Fatalf("expected message %s (stop), got %+v", wantID, msg)
	}
	target := msg["target"].(map[string]interface{})
	if target["type"] != agentTargetProject || target["value"] != "proj-x" {
		t.Fatalf("unexpected target: %+v", target)
	}
}

func TestWait_MessageIgnoresPreExistingUnconfirmedPauseAndNetworkPoll(t *testing.T) {
	messagesDir := t.TempDir()
	setupWaitMessageTestConfig(t, messagesDir)
	cfg := agentsConfig{MessagesDir: messagesDir}

	pauseRes := SendAgentMessage(cfg, agentSendRequest{
		Kind:       agentMsgKindPause,
		ToAgent:    "receiver-1",
		Sender:     agentIdentity{ID: "sender-p", Name: "SenderPause"},
		Text:       "pre-existing pause",
		TTLMinutes: 10,
	})
	if pauseRes.Status != agentsStatusOK {
		t.Fatalf("seed pause failed: %+v", pauseRes)
	}

	// Pre-existing unconfirmed pause must not wake wait --message.
	ans, code := runWaitJSONForTest(t, []string{"--message", "--agent-id", "receiver-1", "--timeout", "200ms", "--poll", "50ms"})
	if code != 2 || ans.Status != "not-proven" || ans.Reason != reasonTimeout {
		t.Fatalf("pre-existing pause should time out, got code=%d ans=%+v", code, ans)
	}

	// A new attention message arriving after start wakes even while old pause remains unconfirmed.
	newCh := make(chan string, 1)
	go func() {
		time.Sleep(80 * time.Millisecond)
		res := SendAgentMessage(cfg, agentSendRequest{
			Kind:    agentMsgKindAttention,
			ToAgent: "receiver-1",
			Sender:  agentIdentity{ID: "sender-new", Name: "SenderNew"},
			Text:    "new attention",
		})
		if res.Status == agentsStatusOK && res.Sent != nil {
			newCh <- res.Sent.ID
		} else {
			newCh <- ""
		}
	}()

	ans, code = runWaitJSONForTest(t, []string{"--message", "--agent-id", "receiver-1", "--timeout", "3s"})
	newID := <-newCh
	if newID == "" {
		t.Fatal("failed to send new attention message")
	}
	if code != 0 || ans.Status != "done" {
		t.Fatalf("new attention wake: code=%d ans=%+v", code, ans)
	}
	msg := ans.Data["message"].(map[string]interface{})
	if msg["id"] != newID || msg["kind"] != agentMsgKindAttention {
		t.Fatalf("expected new attention %s, got %+v", newID, msg)
	}

	// Network path stub uses watchMode="poll" and wakes on a new message.
	oldNet := waitIsNetworkPathFn
	waitIsNetworkPathFn = func(string) bool { return true }
	defer func() { waitIsNetworkPathFn = oldNet }()

	netCh := make(chan string, 1)
	go func() {
		time.Sleep(60 * time.Millisecond)
		res := SendAgentMessage(cfg, agentSendRequest{
			Kind:    agentMsgKindInfo,
			ToAgent: "receiver-1",
			Sender:  agentIdentity{ID: "sender-net", Name: "SenderNet"},
			Text:    "net poll info",
		})
		if res.Status == agentsStatusOK && res.Sent != nil {
			netCh <- res.Sent.ID
		} else {
			netCh <- ""
		}
	}()

	ans, code = runWaitJSONForTest(t, []string{"--message", "--agent-id", "receiver-1", "--poll", "40ms", "--timeout", "3s"})
	netID := <-netCh
	if netID == "" {
		t.Fatal("failed to send network poll message")
	}
	if code != 0 || ans.Status != "done" || ans.Data["watchMode"] != "poll" {
		t.Fatalf("network poll wake: code=%d ans=%+v", code, ans)
	}
	msg = ans.Data["message"].(map[string]interface{})
	if msg["id"] != netID {
		t.Fatalf("expected net message %s, got %+v", netID, msg)
	}
}
