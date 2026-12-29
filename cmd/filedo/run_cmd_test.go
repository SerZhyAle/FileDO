//go:build windows

package main

import (
	"bufio"
	"bytes"
	"encoding/json"
	"os"
	"os/exec"
	"path/filepath"
	"strconv"
	"strings"
	"testing"
	"time"

	"golang.org/x/sys/windows"

	"filedo/statedir"
)

// The end-to-end tests of `filedo run` start the built filedo.exe (TestMain): a detached run re-launches its own
// executable, which in-process would be the test binary.

func runVerbForTest(t *testing.T, state string, args ...string) (map[string]interface{}, int) {
	t.Helper()
	cmd := exec.Command(filedoExe, append([]string{"run"}, args...)...)
	cmd.Env = append(os.Environ(), statedir.EnvOverride+"="+state)
	out, err := cmd.Output()
	if err != nil && cmd.ProcessState == nil {
		t.Fatalf("filedo did not start: %v", err)
	}
	var ans struct {
		Data map[string]interface{} `json:"data"`
	}
	if strings.HasPrefix(string(out), "{") {
		if jerr := json.Unmarshal([]byte(strings.TrimSpace(string(out))), &ans); jerr != nil {
			t.Fatalf("not one JSON answer: %v\n%s", jerr, out)
		}
	}
	return ans.Data, cmd.ProcessState.ExitCode()
}

func TestRunCmd_FailingProgramShowsLineAndKeepsFullLog(t *testing.T) {
	log := filepath.Join(t.TempDir(), "build.log")
	data, code := runVerbForTest(t, t.TempDir(), "--json", "--tail", "1", "--log", log, "--",
		"cmd", "/c", "echo first&echo error: boom&echo last&exit 3")
	if code != 1 || data["status"] != "failed" || data["exitCode"] != float64(3) || data["errorCount"] != float64(1) {
		t.Fatalf("code %d, answer %v", code, data)
	}
	line := data["errors"].([]interface{})[0].(map[string]interface{})
	if line["line"] != float64(2) || !strings.Contains(line["text"].(string), "boom") {
		t.Fatalf("error line %v", line)
	}
	full, err := os.ReadFile(log)
	if err != nil || !strings.Contains(string(full), "first") || !strings.Contains(string(full), "last") {
		t.Fatalf("log %q, %v", full, err)
	}
}

func TestRunCmd_HangingProcessLeavesNoDescendant(t *testing.T) {
	var data map[string]interface{}
	var code int
	for _, limit := range []string{"700ms", "3s", "10s"} { // on a busy PC cmd needs a while to start ping
		data, code = runVerbForTest(t, t.TempDir(), "--json", "--timeout", limit, "--",
			"cmd", "/c", "ping -n 30 127.0.0.1")
		if n, _ := data["killedCount"].(float64); n >= 2 {
			break
		}
	}
	if code != 1 || data["status"] != "timed-out" || data["killedDescendants"] != true || data["killedCount"].(float64) < 2 {
		t.Fatalf("code %d, answer %v", code, data)
	}
}

// The program starts a ping that keeps the output pipe and then exits 0.
func TestRunCmd_KeepDescendantsLeavesThemAfterANormalExit(t *testing.T) {
	for _, c := range []struct {
		flags []string
		kept  bool
	}{{[]string{"--keep-descendants"}, true}, {nil, false}} {
		args := append(append([]string{"--json", "--timeout", "40s"}, c.flags...), "--",
			"powershell", "-NoProfile", "-Command",
			"$p = Start-Process ping -ArgumentList '-n','30','127.0.0.1' -NoNewWindow -PassThru; 'pid=' + $p.Id")
		data, code := runVerbForTest(t, t.TempDir(), args...)
		pid := 0
		tail, _ := data["tail"].([]interface{})
		for _, line := range tail {
			if rest, ok := strings.CutPrefix(strings.TrimSpace(line.(string)), "pid="); ok {
				pid, _ = strconv.Atoi(rest)
			}
		}
		if code != 0 || data["status"] != "passed" || pid == 0 || data["killedDescendants"] != !c.kept {
			t.Fatalf("%v: code %d, answer %v", c.flags, code, data)
		}
		alive := false
		if h, err := windows.OpenProcess(windows.SYNCHRONIZE|windows.PROCESS_TERMINATE, false, uint32(pid)); err == nil {
			state, _ := windows.WaitForSingleObject(h, 0)
			if alive = state == uint32(windows.WAIT_TIMEOUT); alive {
				_ = windows.TerminateProcess(h, 1)
			}
			windows.CloseHandle(h)
		}
		if alive != c.kept {
			t.Fatalf("%v: the started process is alive: %v", c.flags, alive)
		}
	}
}

func TestRunCmd_FlagsAfterDashReachTheProgram(t *testing.T) {
	data, code := runVerbForTest(t, t.TempDir(), "--json", "nohist", "--",
		"cmd", "/c", "echo", "--json", "--background", "--dry-run", "--help")
	tail, _ := data["tail"].([]interface{})
	if code != 0 || len(tail) != 1 || strings.TrimSpace(tail[0].(string)) != "--json --background --dry-run --help" {
		t.Fatalf("code %d, answer %v", code, data)
	}
}

func TestRunCmd_DetachedOutlivesCallerAndIsWaitedAndCancelled(t *testing.T) {
	state := t.TempDir()
	data, code := runVerbForTest(t, state, "--detach", "--json", "--", "ping", "-n", "30", "127.0.0.1")
	if code != 0 || data["status"] != "running" {
		t.Fatalf("start: code %d, answer %v", code, data)
	}
	id := strconv.Itoa(int(data["id"].(float64)))
	t.Cleanup(func() {
		runVerbForTest(t, state, "cancel", id)
		waitForSupervisorExit(state, id)
	})
	if _, code := runVerbForTest(t, state, "wait", id, "--timeout", "300ms"); code != 2 {
		t.Fatalf("wait on a running run: code %d", code)
	}
	data, code = runVerbForTest(t, state, "cancel", id, "--json")
	if code != 0 || data["status"] != "cancelled" {
		t.Fatalf("cancel: code %d, answer %v", code, data)
	}
	if _, code := runVerbForTest(t, state, "wait", id); code != 16 {
		t.Fatalf("wait on a cancelled run: code %d", code)
	}
	if _, code := runVerbForTest(t, state, "status", "999"); code != 11 {
		t.Fatalf("unknown run: code %d", code)
	}
}

// waitForSupervisorExit keeps the temporary state folder removable: the supervisor still runs from it for a moment.
func waitForSupervisorExit(state, id string) {
	raw, err := os.ReadFile(filepath.Join(state, "runs", id+".json"))
	var rec struct {
		SupervisorPID uint32 `json:"supervisorPid"`
	}
	if err != nil || json.Unmarshal(raw, &rec) != nil {
		return
	}
	h, err := windows.OpenProcess(windows.SYNCHRONIZE, false, rec.SupervisorPID)
	if err != nil {
		return
	}
	defer windows.CloseHandle(h)
	_, _ = windows.WaitForSingleObject(h, uint32((3 * time.Second).Milliseconds()))
}

func TestRunCmd_BadWordsAndMissingProgram(t *testing.T) {
	for _, c := range []struct {
		code int
		args []string
	}{
		{10, []string{"--bogus", "--", "cmd"}},
		{10, []string{"--timeout", "soon", "--", "cmd"}},
		{10, []string{"--error-pattern", "(", "--", "cmd"}},
		{10, []string{"--"}},
		{11, []string{"--", "filedo-no-such-program"}},
		{11, []string{"--detach", "--", "filedo-no-such-program"}},
	} {
		if _, code := runVerbForTest(t, t.TempDir(), c.args...); code != c.code {
			t.Errorf("%q: code %d, want %d", c.args, code, c.code)
		}
	}
}

func TestRunCmd_ErrLogKeepsStdoutAlone(t *testing.T) {
	dir := t.TempDir()
	out, errOut := filepath.Join(dir, "out.log"), filepath.Join(dir, "err.log")
	data, code := runVerbForTest(t, t.TempDir(), "--json", "--log", out, "--err-log", errOut, "--",
		"cmd", "/c", "echo OUT&echo error: ERR 1>&2")
	if code != 0 || data["errLogPath"] != errOut || data["errorCount"] != float64(1) {
		t.Fatalf("code %d, answer %v", code, data)
	}
	if line := data["errors"].([]interface{})[0].(map[string]interface{}); line["stream"] != "stderr" || line["line"] != float64(1) {
		t.Fatalf("error line %v", line)
	}
	for path, want := range map[string]string{out: "OUT", errOut: "error: ERR"} {
		raw, err := os.ReadFile(path)
		if err != nil || strings.TrimSpace(string(raw)) != want {
			t.Errorf("%s holds %q, want %q (%v)", path, raw, want, err)
		}
	}
	if _, code := runVerbForTest(t, t.TempDir(), "--log", out, "--err-log", strings.ToUpper(out), "--", "cmd"); code != 10 {
		t.Errorf("one file for both logs: code %d", code)
	}
}

// Each run writes its start and end time; the second starts only after the first has ended.
func TestRunCmd_LockKeepsRunsApartAndIsReleased(t *testing.T) {
	dir := t.TempDir()
	lock := filepath.Join(dir, "work.lock")
	stamp := func(name string) []string {
		out := filepath.Join(dir, name)
		return []string{"--lock", lock, "--lock-wait", "20s", "--json", "--", "powershell", "-NoProfile", "-Command",
			"$s=[DateTime]::UtcNow.Ticks; Start-Sleep -Milliseconds 700; Set-Content -LiteralPath '" + out +
				"' -Value \"$s $([DateTime]::UtcNow.Ticks)\""}
	}
	codes := make(chan int, 2)
	for _, name := range []string{"a", "b"} {
		go func(args []string, state string) {
			_, code := runVerbForTest(t, state, args...)
			codes <- code
		}(stamp(name), t.TempDir())
	}
	for i := 0; i < 2; i++ {
		if code := <-codes; code != 0 {
			t.Fatalf("locked run: code %d", code)
		}
	}
	span := func(name string) (start, end int64) {
		raw, err := os.ReadFile(filepath.Join(dir, name))
		f := strings.Fields(string(raw))
		if err != nil || len(f) != 2 {
			t.Fatalf("%s: %q, %v", name, raw, err)
		}
		start, _ = strconv.ParseInt(f[0], 10, 64)
		end, _ = strconv.ParseInt(f[1], 10, 64)
		return start, end
	}
	as, ae := span("a")
	bs, be := span("b")
	if as < be && bs < ae {
		t.Fatalf("runs overlap: a %d-%d, b %d-%d", as, ae, bs, be)
	}
	for _, c := range []struct {
		code int
		args []string
	}{
		{1, []string{"--", "cmd", "/c", "exit 3"}},
		{1, []string{"--timeout", "500ms", "--", "ping", "-n", "30", "127.0.0.1"}},
		{11, []string{"--", "filedo-no-such-program"}},
	} {
		if _, code := runVerbForTest(t, t.TempDir(), append([]string{"--lock", lock}, c.args...)...); code != c.code {
			t.Errorf("%q: code %d, want %d", c.args, code, c.code)
		}
		if _, err := os.Stat(lock); !os.IsNotExist(err) {
			t.Fatalf("%q left the lock: %v", c.args, err)
		}
	}
}

func TestRunCmd_HeldLockDoesNotStartAndKilledHolderIsRecovered(t *testing.T) {
	dir := t.TempDir()
	lock, mark := filepath.Join(dir, "work.lock"), filepath.Join(dir, "started")
	holder := exec.Command(filedoExe, "run", "--lock", lock, "--", "ping", "-n", "30", "127.0.0.1")
	holder.Env = append(os.Environ(), statedir.EnvOverride+"="+t.TempDir())
	if err := holder.Start(); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = holder.Process.Kill(); _ = holder.Wait() })
	for deadline := time.Now().Add(5 * time.Second); ; time.Sleep(20 * time.Millisecond) {
		if _, err := os.Stat(lock); err == nil {
			break
		} else if time.Now().After(deadline) {
			t.Fatal("the holder took no lock")
		}
	}
	touch := []string{"--lock", lock, "--lock-wait", "300ms", "--json", "--", "cmd", "/c", "echo x>" + mark}
	if _, code := runVerbForTest(t, t.TempDir(), touch...); code != 2 {
		t.Fatalf("held lock: code %d", code)
	}
	if _, err := os.Stat(mark); !os.IsNotExist(err) {
		t.Fatalf("the program was started: %v", err)
	}
	if err := holder.Process.Kill(); err != nil {
		t.Fatal(err)
	}
	_ = holder.Wait()
	data, code := runVerbForTest(t, t.TempDir(), touch...)
	got, _ := data["lock"].(map[string]interface{})
	if code != 0 || got["recoveredFrom"] == nil {
		t.Fatalf("after the holder was killed: code %d, answer %v", code, data)
	}
}

func TestRunCmd_LockBadWords(t *testing.T) {
	for _, args := range [][]string{
		{"--lock", "x.lock", "--detach", "--", "cmd"},
		{"--lock-wait", "1s", "--", "cmd"},
		{"--lock-reason", "why", "--", "cmd"},
		{"list", "--lock", "x.lock"},
	} {
		if _, err := parseRunArgs(args); err == nil {
			t.Errorf("%q was accepted", args)
		}
	}
}

func runVerbStreamsForTest(t *testing.T, state string, args ...string) (stdout, stderr string, code int) {
	t.Helper()
	cmd := exec.Command(filedoExe, append([]string{"run"}, args...)...)
	cmd.Env = append(os.Environ(), statedir.EnvOverride+"="+state)
	var outBuf, errBuf bytes.Buffer
	cmd.Stdout = &outBuf
	cmd.Stderr = &errBuf
	err := cmd.Run()
	if err != nil && cmd.ProcessState == nil {
		t.Fatalf("filedo did not start: %v", err)
	}
	return outBuf.String(), errBuf.String(), cmd.ProcessState.ExitCode()
}

func TestRunCmd_EchoStreamsLiveAndMatchesLogAndOmitsLastLines(t *testing.T) {
	dir := t.TempDir()
	echoLog := filepath.Join(dir, "echo.log")
	plainLog := filepath.Join(dir, "plain.log")
	script := "echo first& ping -n 3 127.0.0.1 >nul& echo second"

	cmd := exec.Command(filedoExe, "run", "--echo", "--log", echoLog, "--", "cmd", "/c", script)
	cmd.Env = append(os.Environ(), statedir.EnvOverride+"="+t.TempDir())
	stdoutPipe, err := cmd.StdoutPipe()
	if err != nil {
		t.Fatal(err)
	}
	var errBuf bytes.Buffer
	cmd.Stderr = &errBuf
	if err := cmd.Start(); err != nil {
		t.Fatal(err)
	}

	var firstAt, secondAt time.Time
	var outLines []string
	scanner := bufio.NewScanner(stdoutPipe)
	for scanner.Scan() {
		line := scanner.Text()
		trimmed := strings.TrimSpace(line)
		now := time.Now()
		if trimmed == "first" && firstAt.IsZero() {
			firstAt = now
		}
		if trimmed == "second" && secondAt.IsZero() {
			secondAt = now
		}
		outLines = append(outLines, line)
	}
	if err := scanner.Err(); err != nil {
		t.Fatalf("scan stdout: %v", err)
	}
	if err := cmd.Wait(); err != nil {
		t.Fatalf("echo run failed: %v\nstdout:\n%s\nstderr:\n%s", err, strings.Join(outLines, "\n"), errBuf.String())
	}
	echoStdout := strings.Join(outLines, "\n")
	if firstAt.IsZero() || secondAt.IsZero() {
		t.Fatalf("missing live lines (first=%v, second=%v)\nstdout:\n%s", firstAt, secondAt, echoStdout)
	}
	if gap := secondAt.Sub(firstAt); gap < time.Second {
		t.Fatalf("expected live gap >= 1s, got %s\nstdout:\n%s", gap, echoStdout)
	}
	if strings.Contains(echoStdout, "Last lines:") {
		t.Fatalf("expected Last lines: omitted with --echo\nstdout:\n%s", echoStdout)
	}
	if !strings.Contains(echoStdout, "Status: passed") || !strings.Contains(echoStdout, "Log: "+echoLog) {
		t.Fatalf("missing compact summary with --echo\nstdout:\n%s", echoStdout)
	}

	plainStdout, plainStderr, plainCode := runVerbStreamsForTest(t, t.TempDir(), "--log", plainLog, "--", "cmd", "/c", script)
	if plainCode != 0 {
		t.Fatalf("plain run code %d\nstdout:\n%s\nstderr:\n%s", plainCode, plainStdout, plainStderr)
	}
	if !strings.Contains(plainStdout, "Last lines:") {
		t.Fatalf("expected Last lines: without --echo\nstdout:\n%s", plainStdout)
	}
	echoBytes, err := os.ReadFile(echoLog)
	if err != nil {
		t.Fatalf("read echo log: %v", err)
	}
	plainBytes, err := os.ReadFile(plainLog)
	if err != nil {
		t.Fatalf("read plain log: %v", err)
	}
	if !bytes.Equal(echoBytes, plainBytes) {
		t.Fatalf("log mismatch:\necho:  %q\nplain: %q", echoBytes, plainBytes)
	}
}

func TestRunCmd_EchoPreservesExitCodeAndErrorLines(t *testing.T) {
	log := filepath.Join(t.TempDir(), "fail.log")
	stdout, stderr, code := runVerbStreamsForTest(t, t.TempDir(), "--echo", "--log", log, "--",
		"cmd", "/c", "echo oops&echo error: boom&exit 3")
	if code != 1 {
		t.Fatalf("code %d, want 1\nstdout:\n%s\nstderr:\n%s", code, stdout, stderr)
	}
	if !strings.Contains(stdout, "oops") || !strings.Contains(stdout, "error: boom") {
		t.Fatalf("missing live output\nstdout:\n%s", stdout)
	}
	if !strings.Contains(stdout, "Status: failed, exit code 3") || !strings.Contains(stdout, "Error lines: 1") {
		t.Fatalf("missing failure summary\nstdout:\n%s", stdout)
	}
	if strings.Contains(stdout, "Last lines:") {
		t.Fatalf("expected Last lines: omitted with --echo\nstdout:\n%s", stdout)
	}
	full, err := os.ReadFile(log)
	if err != nil || !strings.Contains(string(full), "oops") || !strings.Contains(string(full), "error: boom") {
		t.Fatalf("log %q, %v", full, err)
	}
}

func TestRunCmd_EchoWithJSONStreamsToStderrAndKeepsSingleJSONStdout(t *testing.T) {
	for _, split := range []bool{false, true} {
		name := "combined"
		dir := t.TempDir()
		args := []string{"--echo", "--json", "--log", filepath.Join(dir, "out.log")}
		if split {
			name = "split"
			args = append(args, "--err-log", filepath.Join(dir, "err.log"))
		}
		args = append(args, "--", "cmd", "/c", "echo out-line&echo err-line>&2")
		t.Run(name, func(t *testing.T) {
			stdout, stderr, code := runVerbStreamsForTest(t, t.TempDir(), args...)
			if code != 0 {
				t.Fatalf("code %d\nstdout:\n%s\nstderr:\n%s", code, stdout, stderr)
			}
			oneLine := strings.TrimSpace(stdout)
			if strings.ContainsAny(oneLine, "\r\n") {
				t.Fatalf("expected strictly one JSON line on stdout, got %q", stdout)
			}
			var ans struct {
				Data map[string]interface{} `json:"data"`
			}
			if err := json.Unmarshal([]byte(oneLine), &ans); err != nil {
				t.Fatalf("invalid JSON on stdout: %v\n%s", err, oneLine)
			}
			if ans.Data["status"] != "passed" {
				t.Fatalf("status %v, want passed", ans.Data["status"])
			}
			tail, _ := ans.Data["tail"].([]interface{})
			joinedTail := make([]string, 0, len(tail))
			for _, item := range tail {
				joinedTail = append(joinedTail, item.(string))
			}
			tailText := strings.Join(joinedTail, "\n")
			if !strings.Contains(tailText, "out-line") {
				t.Fatalf("data.tail missing out-line: %v", tail)
			}
			if !split && !strings.Contains(tailText, "err-line") {
				t.Fatalf("combined data.tail missing err-line: %v", tail)
			}
			if !strings.Contains(stderr, "out-line") || !strings.Contains(stderr, "err-line") {
				t.Fatalf("stderr missing live output:\n%q", stderr)
			}
		})
	}
}

func TestRunCmd_EchoWithErrLogSplitsStreams(t *testing.T) {
	dir := t.TempDir()
	outLog, errLog := filepath.Join(dir, "out.log"), filepath.Join(dir, "err.log")
	stdout, stderr, code := runVerbStreamsForTest(t, t.TempDir(), "--echo", "--log", outLog, "--err-log", errLog, "--",
		"cmd", "/c", "echo ONLY_OUT&echo ONLY_ERR>&2")
	if code != 0 {
		t.Fatalf("code %d\nstdout:\n%s\nstderr:\n%s", code, stdout, stderr)
	}
	if !strings.Contains(stdout, "ONLY_OUT") || strings.Contains(stdout, "ONLY_ERR") {
		t.Fatalf("stdout stream mismatch:\n%q", stdout)
	}
	if strings.Contains(stdout, "Last lines:") {
		t.Fatalf("expected Last lines: omitted with --echo\nstdout:\n%s", stdout)
	}
	if !strings.Contains(stderr, "ONLY_ERR") || strings.Contains(stderr, "ONLY_OUT") {
		t.Fatalf("stderr stream mismatch:\n%q", stderr)
	}
	for path, want := range map[string]string{outLog: "ONLY_OUT", errLog: "ONLY_ERR"} {
		raw, err := os.ReadFile(path)
		if err != nil || strings.TrimSpace(string(raw)) != want {
			t.Errorf("%s holds %q, want %q (%v)", path, raw, want, err)
		}
	}
}

func TestRunCmd_EchoBadWords(t *testing.T) {
	cases := [][]string{
		{"--echo", "--detach", "--", "cmd"},
		{"--echo", "-d", "--", "cmd"},
		{"--echo", "--detached", "--", "cmd"},
		{"--echo=1", "--", "cmd"},
		{"--echo=true", "--", "cmd"},
		{"list", "--echo"},
		{"status", "1", "--echo"},
		{"wait", "1", "--echo"},
		{"cancel", "1", "--echo"},
		{"stop", "1", "--echo"},
	}
	for _, args := range cases {
		_, err := parseRunArgs(args)
		if err == nil {
			t.Errorf("parseRunArgs(%q) succeeded, want error", args)
			continue
		}
		if args[0] == "--echo" && args[1] == "--detach" && !strings.Contains(err.Error(), "run: --echo does not go with --detach") {
			t.Errorf("unexpected detach error: %v", err)
		}
		if _, code := runVerbForTest(t, t.TempDir(), args...); code != 10 {
			t.Errorf("CLI %q: code %d, want 10", args, code)
		}
	}
}
