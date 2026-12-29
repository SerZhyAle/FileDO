//go:build windows

package main

import (
	"context"
	"encoding/json"
	"errors"
	"slices"
	"strings"
	"sync/atomic"
	"testing"
)

func assertNoLogcatClear(t *testing.T, args []string) {
	t.Helper()
	for i := 0; i < len(args); i++ {
		if args[i] == "logcat" {
			for j := i + 1; j < len(args); j++ {
				if args[j] == "-c" || args[j] == "--clear" {
					t.Fatalf("unexpected logcat -c invocation: %v", args)
				}
			}
		}
	}
}

func TestADBLog_ReadFiltersLimitAndClearGuard(t *testing.T) {
	host := remoteHost{Name: "pixel8", Kind: remoteHostKindAndroid, Serial: "SER-1"}
	sampleLog := strings.Join([]string{
		"--------- beginning of main",
		"12-27 18:30:01.001  1234  1234 V MyTag   : verbose line",
		"12-27 18:30:01.002  1234  1234 D MyTag   : debug line",
		"12-27 18:30:01.003  1234  1234 I MyTag   : info one",
		"12-27 18:30:01.004  5678  5678 W MyTag   : other app warn",
		"12-27 18:30:01.005  1234  1234 W OtherTag: wrong tag",
		"12-27 18:30:01.006  1234  1234 E MyTag   : error two",
		"12-27 18:30:01.007  1235  1235 F MyTag   : subprocess fatal",
		"12-27 18:30:01.008  1234  1234 I MyTag   : info three",
	}, "\n") + "\n"

	var recorded [][]string
	var clearCalls int
	r := &adbRunner{
		LookPath: func(string) (string, error) { return "adb.exe", nil },
		Sentinel: func() string { return testADBSentinel },
		Exec: func(_ context.Context, _ string, args []string) (adbExecResult, error) {
			assertNoForbiddenADBSubcommand(t, args)
			recorded = append(recorded, slices.Clone(args))
			expanded := expandExecOutTestArgs(t, args)
			if len(expanded) >= 3 && expanded[2] == "logcat" {
				if slices.Contains(expanded, "-c") {
					clearCalls++
					return adbExecResult{ExitCode: 0}, nil
				}
				return adbExecResult{Stdout: []byte(sampleLog), ExitCode: 0}, nil
			}
			if len(expanded) >= 7 && expanded[3] == "sh" && expanded[4] == "-c" {
				script := unquotePosixTestArg(expanded[5])
				if strings.Contains(script, "__FD_PID_FMT__:pidof") {
					pkg := unquotePosixTestArg(expanded[7])
					if pkg == "com.example.missing" {
						return wrapSentinel([]byte("__FD_PID_FMT__:pidof\n\n__FD_PID_FMT__:ps\nPID PPID UID USER RSS VSZ S NAME ARGS\n__FD_PS_FMT__:toybox_o\n"), 0), nil
					}
					return wrapSentinel([]byte(strings.Join([]string{
						"__FD_PID_FMT__:pidof",
						"1234",
						"__FD_PID_FMT__:ps",
						"PID PPID UID USER RSS VSZ S NAME ARGS",
						"1234 1 10123 u0_a123 65536 819200 S com.example.app com.example.app",
						"1235 1 10123 u0_a123 32768 409600 S com.example.app:bg com.example.app:bg",
						"__FD_PS_FMT__:toybox_o",
					}, "\n")), 0), nil
				}
			}
			t.Fatalf("unexpected adb call: %v", expanded)
			return adbExecResult{}, nil
		},
	}

	// Filtered read by app + tag + level + limit (keeps latest matching lines in order, never clears).
	ans := r.logcat(context.Background(), host, rawArgs(t, map[string]interface{}{
		"app":   "com.example.app",
		"tag":   []string{"MyTag"},
		"level": "info",
		"limit": 2,
	}))
	assertJSONEnvelopeHost(t, ans, "pixel8", "android log")
	if ans.ExitCode != 0 || ans.Verdict != string(VerdictDone) {
		t.Fatalf("logcat read failed: %+v", ans)
	}
	if clearCalls != 0 {
		t.Fatalf("logcat read unexpectedly ran logcat -c %d time(s)", clearCalls)
	}
	for _, call := range recorded {
		assertNoLogcatClear(t, call)
	}
	lines := ans.Data["lines"].([]string)
	if len(lines) != 2 || !strings.Contains(lines[0], "subprocess fatal") || !strings.Contains(lines[1], "info three") {
		t.Fatalf("unexpected filtered lines: %v", lines)
	}
	if ans.Data["truncated"] != true || ans.Data["totalMatched"] != 4 || ans.Data["dropped"] != 2 {
		t.Fatalf("unexpected truncation metadata: %+v", ans.Data)
	}
	pids := ans.Data["pids"].([]int)
	if !slices.Equal(pids, []int{1234, 1235}) {
		t.Fatalf("unexpected resolved pids: %v", pids)
	}
	lastLogcat := recorded[len(recorded)-1]
	if !slices.Contains(lastLogcat, "-d") || !slices.Contains(lastLogcat, "MyTag:I") || !slices.Contains(lastLogcat, "*:S") {
		t.Fatalf("unexpected logcat args: %v", lastLogcat)
	}

	// Limit above max (5000) is clamped.
	capAns := r.logcat(context.Background(), host, rawArgs(t, map[string]interface{}{"limit": 99999}))
	if capAns.ExitCode != 0 || capAns.Data["limit"] != maxADBLogcatLimit || capAns.Data["limitCapped"] != true {
		t.Fatalf("limit cap failed: %+v", capAns)
	}

	// Invalid package, level, tag, limit, and not-running package.
	if bad := r.logcat(context.Background(), host, rawArgs(t, map[string]interface{}{"app": "bad"})); bad.ExitCode != 10 {
		t.Fatalf("invalid app want 10, got %+v", bad)
	}
	if bad := r.logcat(context.Background(), host, rawArgs(t, map[string]interface{}{"level": "loud"})); bad.ExitCode != 10 {
		t.Fatalf("invalid level want 10, got %+v", bad)
	}
	if bad := r.logcat(context.Background(), host, rawArgs(t, map[string]interface{}{"tag": "bad:tag"})); bad.ExitCode != 10 {
		t.Fatalf("invalid tag want 10, got %+v", bad)
	}
	if bad := r.logcat(context.Background(), host, rawArgs(t, map[string]interface{}{"limit": 0})); bad.ExitCode != 10 {
		t.Fatalf("invalid limit want 10, got %+v", bad)
	}
	if clearCalls != 0 {
		t.Fatalf("validation errors must not invoke logcat -c")
	}
	if miss := r.logcat(context.Background(), host, rawArgs(t, map[string]interface{}{"app": "com.example.missing"})); miss.ExitCode != 11 || !strings.Contains(miss.Message, "com.example.missing") {
		t.Fatalf("not-running app want 11, got %+v", miss)
	}

	// Explicit clear: true alone clears buffer once and skips read.
	recorded = nil
	clrAns := r.logcat(context.Background(), host, rawArgs(t, map[string]interface{}{"clear": true}))
	if clrAns.ExitCode != 0 || clrAns.Data["cleared"] != true || clearCalls != 1 || len(recorded) != 1 {
		t.Fatalf("explicit clear failed: ans=%+v clearCalls=%d recorded=%v", clrAns, clearCalls, recorded)
	}
}

func TestADBLog_ContainsWaitMatchAllFromStartAndTimeout(t *testing.T) {
	host := remoteHost{Name: "pixel8", Kind: remoteHostKindAndroid, Serial: "SER-1"}

	// Streaming stop-immediately check for OR match and from-start flag handling.
	var seenArgs [][]string
	stoppedOnLine := false
	r := &adbRunner{
		LookPath: func(string) (string, error) { return "adb.exe", nil },
		Sentinel: func() string { return testADBSentinel },
		ExecStream: func(_ context.Context, _ string, args []string, onLine func(string) bool) ([]byte, int, error) {
			assertNoForbiddenADBSubcommand(t, args)
			assertNoLogcatClear(t, args)
			seenArgs = append(seenArgs, slices.Clone(args))
			lines := []string{
				"12-27 18:30:01.001  100  100 I Boot: starting",
				"12-27 18:30:01.002  100  100 I Boot: READY now",
				"12-27 18:30:01.003  100  100 I Boot: must not read after match",
			}
			for i, l := range lines {
				if onLine(l) {
					if i == 1 {
						stoppedOnLine = true
					}
					return nil, 0, nil
				}
			}
			return nil, 0, nil
		},
	}

	ans := r.logcat(context.Background(), host, rawArgs(t, map[string]interface{}{
		"contains": []string{"READY", "DONE"},
		"timeout":  "2s",
	}))
	assertJSONEnvelopeHost(t, ans, "pixel8", "android log")
	if ans.ExitCode != 0 || ans.Data["satisfied"] != true || ans.Data["matched"] != "READY" || !stoppedOnLine {
		t.Fatalf("OR wait failed: stopped=%v ans=%+v", stoppedOnLine, ans)
	}
	if !slices.Contains(seenArgs[0], "-T") || !slices.Contains(seenArgs[0], "1") {
		t.Fatalf("default wait (from-start=false) must pass -T 1, got %v", seenArgs[0])
	}

	// from-start: true with all: true waits until every pattern appears.
	seenArgs = nil
	r.ExecStream = func(_ context.Context, _ string, args []string, onLine func(string) bool) ([]byte, int, error) {
		assertNoForbiddenADBSubcommand(t, args)
		assertNoLogcatClear(t, args)
		seenArgs = append(seenArgs, slices.Clone(args))
		for _, l := range []string{
			"12-27 18:30:01.001  100  100 I App: phase one",
			"12-27 18:30:01.002  100  100 I App: phase two",
			"12-27 18:30:01.003  100  100 I App: trailing",
		} {
			if onLine(l) {
				return nil, 0, nil
			}
		}
		return nil, 0, nil
	}
	allAns := r.wait(context.Background(), host, rawArgs(t, map[string]interface{}{
		"contains":   []string{"phase one", "phase two"},
		"all":        true,
		"from-start": true,
		"timeout":    "2s",
	}))
	assertJSONEnvelopeHost(t, allAns, "pixel8", "wait")
	if allAns.ExitCode != 0 || allAns.Data["satisfied"] != true {
		t.Fatalf("all+from-start wait failed: %+v", allAns)
	}
	if slices.Contains(seenArgs[0], "-T") {
		t.Fatalf("from-start=true must omit -T 1, got %v", seenArgs[0])
	}
	if got := allAns.Data["matchedPatterns"].([]string); !slices.Equal(got, []string{"phase one", "phase two"}) {
		t.Fatalf("matchedPatterns = %v", got)
	}

	// Timeout returns exit 2 (not-proven, reason timeout, satisfied false) matching FileDO wait.
	r.ExecStream = func(_ context.Context, _ string, args []string, _ func(string) bool) ([]byte, int, error) {
		assertNoForbiddenADBSubcommand(t, args)
		assertNoLogcatClear(t, args)
		return nil, 0, nil
	}
	toAns := r.wait(context.Background(), host, rawArgs(t, map[string]interface{}{
		"contains": []string{"never-appears"},
		"timeout":  "80ms",
		"poll":     "20ms",
	}))
	if toAns.ExitCode != 2 || toAns.Status != "not-proven" || toAns.Reason != reasonTimeout || toAns.Data["satisfied"] != false {
		t.Fatalf("logcat wait timeout want exit 2 not-proven timeout, got %+v", toAns)
	}

	// Read timeout returns collected partial lines with timedOut: true.
	r.ExecStream = func(_ context.Context, _ string, _ []string, onLine func(string) bool) ([]byte, int, error) {
		onLine("12-27 18:30:01.001  100  100 I App: partial")
		return nil, 0, context.DeadlineExceeded
	}
	partialAns := r.logcat(context.Background(), host, rawArgs(t, map[string]interface{}{"timeout": "100ms"}))
	if partialAns.ExitCode != 0 || partialAns.Data["timedOut"] != true || partialAns.Data["truncated"] != true {
		t.Fatalf("partial read timeout unexpected: %+v", partialAns)
	}
	if got := partialAns.Data["lines"].([]string); len(got) != 1 || !strings.Contains(got[0], "partial") {
		t.Fatalf("partial read lines = %v", got)
	}
}

func TestADBLog_WaitDevicePathPIDAndRefusals(t *testing.T) {
	host := remoteHost{Name: "pixel8", Kind: remoteHostKindAndroid, Serial: "SER-1"}

	// 1. Device online wait transitions offline -> device.
	var devPolls atomic.Int32
	r := &adbRunner{
		LookPath: func(string) (string, error) { return "adb.exe", nil },
		Sentinel: func() string { return testADBSentinel },
		Exec: func(_ context.Context, _ string, args []string) (adbExecResult, error) {
			assertNoForbiddenADBSubcommand(t, args)
			if len(args) == 1 && args[0] == "devices" {
				if devPolls.Add(1) == 1 {
					return adbExecResult{Stdout: []byte("List of devices attached\nSER-1\toffline\n"), ExitCode: 0}, nil
				}
				return adbExecResult{Stdout: []byte("List of devices attached\nSER-1\tdevice\n"), ExitCode: 0}, nil
			}
			t.Fatalf("unexpected adb call: %v", args)
			return adbExecResult{}, nil
		},
	}
	onlineAns := r.wait(context.Background(), host, rawArgs(t, map[string]interface{}{
		"timeout": "500ms",
		"poll":    "15ms",
	}))
	assertJSONEnvelopeHost(t, onlineAns, "pixel8", "wait")
	if onlineAns.ExitCode != 0 || onlineAns.Data["satisfied"] != true || onlineAns.Data["condition"] != "host-online" || devPolls.Load() < 2 {
		t.Fatalf("device online wait failed: polls=%d ans=%+v", devPolls.Load(), onlineAns)
	}

	// Device absent wait transitions device -> absent.
	devPolls.Store(0)
	r.Exec = func(_ context.Context, _ string, args []string) (adbExecResult, error) {
		assertNoForbiddenADBSubcommand(t, args)
		if devPolls.Add(1) == 1 {
			return adbExecResult{Stdout: []byte("List of devices attached\nSER-1\tdevice\n"), ExitCode: 0}, nil
		}
		return adbExecResult{Stdout: []byte("List of devices attached\n"), ExitCode: 0}, nil
	}
	absentAns := r.wait(context.Background(), host, rawArgs(t, map[string]interface{}{
		"absent":  true,
		"timeout": "500ms",
		"poll":    "15ms",
	}))
	if absentAns.ExitCode != 0 || absentAns.Data["satisfied"] != true || absentAns.Data["condition"] != "host-absent" {
		t.Fatalf("device absent wait failed: %+v", absentAns)
	}

	// 2. Device path exists / absent polling.
	var pathPolls atomic.Int32
	r.Exec = func(_ context.Context, _ string, args []string) (adbExecResult, error) {
		assertNoForbiddenADBSubcommand(t, args)
		expanded := expandExecOutTestArgs(t, args)
		script := unquotePosixTestArg(expanded[5])
		if strings.Contains(script, "S\\0ok\\0") {
			if pathPolls.Add(1) == 1 {
				return wrapSentinel(nulJoin("S", "missing", "none", "0 0 0", "", "0"), 0), nil
			}
			return wrapSentinel(nulJoin("S", "ok", "file", "12 1735300000 644", "", "0"), 0), nil
		}
		t.Fatalf("unexpected shell script: %s", script)
		return adbExecResult{}, nil
	}
	pathAns := r.wait(context.Background(), host, rawArgs(t, map[string]interface{}{
		"path":    "/data/local/tmp/ready.flag",
		"exists":  true,
		"timeout": "500ms",
		"poll":    "15ms",
	}))
	if pathAns.ExitCode != 0 || pathAns.Data["matchedCondition"] != "exists" || pathPolls.Load() < 2 {
		t.Fatalf("path exists wait failed: polls=%d ans=%+v", pathPolls.Load(), pathAns)
	}

	// 3. Device PID exit wait: any, all, missing error, and allow-missing.
	var pidPolls atomic.Int32
	r.Exec = func(_ context.Context, _ string, args []string) (adbExecResult, error) {
		assertNoForbiddenADBSubcommand(t, args)
		expanded := expandExecOutTestArgs(t, args)
		script := unquotePosixTestArg(expanded[5])
		if strings.Contains(script, "/proc/$__pid/stat") {
			n := pidPolls.Add(1)
			if n == 1 {
				return wrapSentinel([]byte("100\trunning\n200\trunning\n"), 0), nil
			}
			if n == 2 {
				return wrapSentinel([]byte("100\tgone\n200\trunning\n"), 0), nil
			}
			return wrapSentinel([]byte("100\tgone\n200\tzombie\n"), 0), nil
		}
		t.Fatalf("unexpected shell script: %s", script)
		return adbExecResult{}, nil
	}
	anyPIDAns := r.wait(context.Background(), host, rawArgs(t, map[string]interface{}{
		"pid":     []int{100, 200},
		"any":     true,
		"timeout": "500ms",
		"poll":    "15ms",
	}))
	if anyPIDAns.ExitCode != 0 || anyPIDAns.Data["matchedCondition"] != "pid-exit" || anyPIDAns.Data["pid"] != 100 {
		t.Fatalf("pid --any wait failed: %+v", anyPIDAns)
	}

	pidPolls.Store(0)
	allPIDAns := r.wait(context.Background(), host, rawArgs(t, map[string]interface{}{
		"pid":     []int{100, 200},
		"all":     true,
		"timeout": "500ms",
		"poll":    "15ms",
	}))
	if allPIDAns.ExitCode != 0 || allPIDAns.Data["matchedCondition"] != "pid-exit" || pidPolls.Load() != 3 {
		t.Fatalf("pid --all wait failed: polls=%d ans=%+v", pidPolls.Load(), allPIDAns)
	}

	r.Exec = func(_ context.Context, _ string, _ []string) (adbExecResult, error) {
		return wrapSentinel([]byte("999\tgone\n"), 0), nil
	}
	if missPID := r.wait(context.Background(), host, rawArgs(t, map[string]interface{}{"pid": 999, "timeout": "200ms"})); missPID.ExitCode != 11 {
		t.Fatalf("missing pid without allow-missing want 11, got %+v", missPID)
	}
	allowAns := r.wait(context.Background(), host, rawArgs(t, map[string]interface{}{
		"pid":           999,
		"allow-missing": true,
		"timeout":       "200ms",
	}))
	if allowAns.ExitCode != 0 || allowAns.Data["matchedCondition"] != "pid-exit" {
		t.Fatalf("missing pid with allow-missing failed: %+v", allowAns)
	}

	// 4. Windows-only wait options and clear refused with exit 10 and zero adb calls.
	var calls atomic.Int32
	r.Exec = func(_ context.Context, _ string, _ []string) (adbExecResult, error) {
		calls.Add(1)
		return adbExecResult{}, errors.New("should not be called")
	}
	refusedCases := []map[string]interface{}{
		{"path": "/sdcard/a.txt", "unlocked": true, "timeout": "1s"},
		{"port": "127.0.0.1:8080", "timeout": "1s"},
		{"port": "8080", "while-pid": 100, "timeout": "1s"},
		{"while-pid": 100, "timeout": "1s"},
		{"listen-pid": 100, "timeout": "1s"},
		{"path": "/sdcard/a.txt", "stable": "1s", "timeout": "2s"},
		{"contains": "ready", "clear": true, "timeout": "1s"},
		{"path": "/sdcard/a.txt", "contains": "ready", "timeout": "1s"},
		{"path": "/sdcard/a.txt", "timeout": "1s"},
	}
	for _, tc := range refusedCases {
		ans := r.wait(context.Background(), host, rawArgs(t, tc))
		if ans.ExitCode != 10 || !strings.Contains(ans.Message, "pixel8") {
			t.Errorf("refused %v: want exit 10 naming pixel8, got %+v", tc, ans)
		}
	}
	if calls.Load() != 0 {
		t.Fatalf("refused wait options executed %d adb calls", calls.Load())
	}

	// Confirm remoteWaitArgs parses Windows-only flag payloads without error before Android refusal.
	var raw map[string]json.RawMessage
	_, _, _, _, _, _, raw, err := parseRemoteWaitArgs("pixel8", []string{"--port", "8080", "--timeout", "1s"})
	if err != nil {
		t.Fatalf("parseRemoteWaitArgs failed: %v", err)
	}
	if ans := r.wait(context.Background(), host, raw); ans.ExitCode != 10 || !strings.Contains(ans.Message, "pixel8") {
		t.Fatalf("CLI-parsed --port refusal failed: %+v", ans)
	}
}
