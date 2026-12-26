//go:build windows

package main

import (
	"bytes"
	"encoding/binary"
	"encoding/json"
	"os"
	"os/exec"
	"path/filepath"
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
	if err != nil || o.delay != 700*time.Millisecond || o.conditionLabel() != "delay" {
		t.Fatalf("--for: o=%+v err=%v", o, err)
	}
	for _, bad := range [][]string{
		{"--for", "1s", "--timeout", "2s"},
		{"--for", "1s", "--exists", "x"},
		{"--for", "1s", "x"},
		{"--for", "1s", "--pid", "1"},
		{"--for", "0"},
	} {
		if _, err := parseWaitArgs(bad); err == nil {
			t.Errorf("%v: want refusal", bad)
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
