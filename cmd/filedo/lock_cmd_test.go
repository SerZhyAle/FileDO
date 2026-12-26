//go:build windows

package main

import (
	"bytes"
	"encoding/json"
	"os"
	"os/exec"
	"path/filepath"
	"strconv"
	"testing"
	"time"
)

// runLockJSONForTest runs `filedo lock <args..> --json` in-process. stopAfter
// above zero stops the run after that time.
func runLockJSONForTest(t *testing.T, stopAfter time.Duration, args ...string) (machineAnswer, int) {
	t.Helper()
	resetRunOutcome()
	oldJSON, oldOut, oldIH := jsonOutputMode, jsonAnswerOut, globalInterruptHandler
	var buf bytes.Buffer
	jsonOutputMode, jsonAnswerOut = true, &buf
	ih := newInterruptHandlerNoSignals()
	globalInterruptHandler = ih
	defer func() {
		jsonOutputMode, jsonAnswerOut, globalInterruptHandler = oldJSON, oldOut, oldIH
		resetRunOutcome()
	}()
	if stopAfter > 0 {
		timer := time.AfterFunc(stopAfter, ih.Interrupt)
		defer timer.Stop()
	}
	line := append([]string{"lock"}, args...)
	line = append(line, "nohist")
	hl := NewHistoryLogger(append([]string{"filedo"}, line...))
	_ = dispatchLine(line, hl, false)
	finishRun()
	var ans machineAnswer
	if err := json.Unmarshal(bytes.TrimSpace(buf.Bytes()), &ans); err != nil {
		t.Fatalf("invalid JSON %q: %v", buf.String(), err)
	}
	return ans, globalExitCode
}

// startLockOwner starts a process that lives until it is ended.
func startLockOwner(t *testing.T) (pid string, end func()) {
	t.Helper()
	cmd := exec.Command("ping", "-n", "60", "127.0.0.1")
	if err := cmd.Start(); err != nil {
		t.Fatal(err)
	}
	done := false
	end = func() {
		if !done {
			done = true
			_ = cmd.Process.Kill()
			_, _ = cmd.Process.Wait()
		}
	}
	t.Cleanup(end)
	return strconv.Itoa(cmd.Process.Pid), end
}

func TestLockCommand(t *testing.T) {
	dir := t.TempDir()
	lock := filepath.Join(dir, "a.lock")
	first, endFirst := startLockOwner(t)
	second, _ := startLockOwner(t)

	ans, code := runLockJSONForTest(t, 0, "acquire", lock, "--owner-pid", first, "--reason", "build")
	if code != 0 || ans.Data["token"] == "" {
		t.Fatalf("acquire: exit %d, %+v", code, ans)
	}

	ans, code = runLockJSONForTest(t, 0, "acquire", lock, "--owner-pid", second)
	holder, _ := ans.Data["holder"].(map[string]interface{})
	if code != 2 || ans.Reason != reasonTimeout || holder == nil || strconv.Itoa(int(holder["pid"].(float64))) != first {
		t.Fatalf("second acquire: exit %d, %+v", code, ans)
	}

	ans, code = runLockJSONForTest(t, 0, "status", lock)
	holder, _ = ans.Data["holder"].(map[string]interface{})
	if code != 0 || ans.Data["state"] != "held" || ans.Data["ownerState"] != "alive" || holder == nil || ans.Data["token"] != nil {
		t.Fatalf("status: exit %d, %+v", code, ans)
	}
	for _, k := range []string{"pid", "startedAt", "computer", "ageSeconds", "reason"} {
		if _, ok := holder[k]; !ok {
			t.Errorf("status lacks %q: %+v", k, holder)
		}
	}

	ans, code = runLockJSONForTest(t, 300*time.Millisecond, "acquire", lock, "--owner-pid", second, "--wait", "20s")
	if code != 16 {
		t.Fatalf("stopped wait: exit %d, %+v", code, ans)
	}
	if entries, err := os.ReadDir(dir); err != nil || len(entries) != 1 {
		t.Fatalf("stopped wait left something behind: %v %v", entries, err)
	}

	if ans, code = runLockJSONForTest(t, 0, "release", lock, "--token", "wrong"); code != 2 {
		t.Fatalf("release with a wrong token: exit %d, %+v", code, ans)
	}

	endFirst()
	ans, code = runLockJSONForTest(t, 0, "acquire", lock, "--owner-pid", second)
	from, _ := ans.Data["recoveredFrom"].(map[string]interface{})
	if code != 0 || from == nil || strconv.Itoa(int(from["pid"].(float64))) != first {
		t.Fatalf("takeover: exit %d, %+v", code, ans)
	}

	token, _ := ans.Data["token"].(string)
	if ans, code = runLockJSONForTest(t, 0, "release", lock, "--token", token); code != 0 {
		t.Fatalf("release: exit %d, %+v", code, ans)
	}
	if ans, code = runLockJSONForTest(t, 0, "release", lock, "--token", token); code != 11 {
		t.Fatalf("release of no lock: exit %d, %+v", code, ans)
	}
	if ans, code = runLockJSONForTest(t, 0, "status", lock); code != 0 || ans.Data["state"] != "free" {
		t.Fatalf("status after release: exit %d, %+v", code, ans)
	}
}

func TestLockCommandUsage(t *testing.T) {
	for _, args := range [][]string{
		{}, {"acquire"}, {"take", "x"}, {"status", "x", "--wait", "1s"}, {"acquire", "x", "--token", "t"},
		{"acquire", "x", "--owner-pid", "0"}, {"release", "x", "--force"},
	} {
		if _, err := parseLockArgs(args); err == nil || failureExitCode(err) != 10 {
			t.Errorf("%v: %v, want exit class 10", args, err)
		}
	}
}
