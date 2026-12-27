//go:build windows

package main

import (
	"bytes"
	"encoding/json"
	"net"
	"strconv"
	"strings"
	"testing"
	"time"

	"filedo/netdiag"
)

func runProbeJSONForTest(t *testing.T, args []string) (machineAnswer, int) {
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

	hl := NewHistoryLogger(append([]string{"filedo", "probe"}, args...))
	hl.SetCommand("probe", "", "")
	_ = dispatchLine(append([]string{"probe"}, args...), hl, false)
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

func freeClosedLoopbackAddr(t *testing.T) string {
	t.Helper()
	ln, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatalf("reserve port: %v", err)
	}
	addr := ln.Addr().String()
	_ = ln.Close()
	return addr
}

func TestProbe_ParseArgs(t *testing.T) {
	if _, err := parseProbeArgs(nil); failureExitCode(err) != 10 {
		t.Fatalf("missing targets: want exit 10, got %v", err)
	}
	tooMany := make([]string, netdiag.MaxTargets+1)
	for i := range tooMany {
		tooMany[i] = "127.0.0.1:" + strconv.Itoa(10000+i)
	}
	if _, err := parseProbeArgs(tooMany); failureExitCode(err) != 10 {
		t.Fatalf(">64 targets: want exit 10, got %v", err)
	}
	for _, bad := range [][]string{
		{"bad:99999"},
		{":80"},
		{"127.0.0.1:80", "--timeout", "0s"},
		{"127.0.0.1:80", "--timeout", "nope"},
		{"127.0.0.1:80", "--concurrency", "0"},
		{"127.0.0.1:80", "--concurrency", strconv.Itoa(netdiag.MaxProbeConcurrency + 1)},
		{"127.0.0.1:80", "--bogus"},
	} {
		if _, err := parseProbeArgs(bad); failureExitCode(err) != 10 {
			t.Fatalf("%v: want exit 10, got %v", bad, err)
		}
	}

	opts, err := parseProbeArgs([]string{"8080", "127.0.0.1:9222", "--timeout", "1500ms", "--concurrency", "4", "nohist"})
	if err != nil {
		t.Fatalf("valid args failed: %v", err)
	}
	if len(opts.targets) != 2 || opts.targets[0].Host != "127.0.0.1" || opts.targets[0].Port != 8080 {
		t.Fatalf("unexpected targets: %+v", opts.targets)
	}
	if opts.timeout != 1500*time.Millisecond || opts.concurrency != 4 {
		t.Fatalf("unexpected opts: %+v", opts)
	}
}

func TestProbe_OpenAndRefusedParallelWithJSON(t *testing.T) {
	ln, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatalf("listen: %v", err)
	}
	defer ln.Close()
	openAddr := ln.Addr().String()
	closedAddr := freeClosedLoopbackAddr(t)

	// Single open target -> exit 0.
	ans, code := runProbeJSONForTest(t, []string{openAddr, "--timeout", "1s", "nohist"})
	if code != 0 {
		t.Fatalf("open target: want exit 0, got %d (%+v)", code, ans)
	}
	if ans.Verdict != string(VerdictPassed) {
		t.Fatalf("open target: want verdict Passed, got %q", ans.Verdict)
	}
	if ans.Data["allOpen"] != true {
		t.Fatalf("open target: want allOpen=true, got %+v", ans.Data)
	}

	// Parallel open + refused -> exit 1 (defect), exact input order and timings.
	ans, code = runProbeJSONForTest(t, []string{openAddr, closedAddr, "--timeout", "1s", "--concurrency", "2", "nohist"})
	if code != 1 {
		t.Fatalf("mixed targets: want exit 1, got %d (%+v)", code, ans)
	}
	if ans.Verdict != string(VerdictFailed) {
		t.Fatalf("mixed targets: want verdict Failed, got %q", ans.Verdict)
	}
	if ans.Data["openCount"] != float64(1) || ans.Data["failedCount"] != float64(1) || ans.Data["allOpen"] != false {
		t.Fatalf("unexpected counts in data: %+v", ans.Data)
	}
	rawTargets, ok := ans.Data["targets"].([]any)
	if !ok || len(rawTargets) != 2 {
		t.Fatalf("expected 2 target results, got %#v", ans.Data["targets"])
	}
	first := rawTargets[0].(map[string]any)
	second := rawTargets[1].(map[string]any)
	if first["target"] != openAddr || first["verdict"] != "open" {
		t.Fatalf("first target = %+v, want %s open", first, openAddr)
	}
	if second["target"] != closedAddr || second["verdict"] != "refused" {
		t.Fatalf("second target = %+v, want %s refused", second, closedAddr)
	}
	if _, ok := first["elapsedMs"].(float64); !ok {
		t.Fatalf("first target missing elapsedMs: %+v", first)
	}
	if _, ok := second["elapsedMs"].(float64); !ok {
		t.Fatalf("second target missing elapsedMs: %+v", second)
	}
}

func TestProbe_GuardsAndDiskProbeCompat(t *testing.T) {
	tooMany := make([]string, netdiag.MaxTargets+1)
	for i := range tooMany {
		tooMany[i] = "127.0.0.1:" + strconv.Itoa(12000+i)
	}
	if ans, code := runProbeJSONForTest(t, tooMany); code != 10 {
		t.Fatalf(">64 targets dispatch: want exit 10, got %d (%+v)", code, ans)
	}
	for _, flag := range []string{"--dry-run", "--atomic"} {
		if ans, code := runProbeJSONForTest(t, []string{"127.0.0.1:8080", flag}); code != 10 {
			t.Fatalf("%s: want exit 10, got %d (%+v)", flag, code, ans)
		}
	}
	if ans, code := runProbeJSONForTest(t, []string{"127.0.0.1:8080", "--plan-out", "plan.json"}); code != 10 {
		t.Fatalf("--plan-out: want exit 10, got %d (%+v)", code, ans)
	}

	// Ensure existing target-first disk probe dispatch stays untouched.
	if verbOf("probe") != "probe" || verbOf("probe-port") != "probe" {
		t.Fatalf("verbOf(probe/probe-port) mismatch")
	}
	if verbOf("D:") != "" || !isOperationWord("probe") {
		t.Fatalf("target-first D: probe routing broken")
	}
	if rw := readVerbFirst([]string{"D:", "probe"}); rw != nil {
		t.Fatalf("readVerbFirst rewrote D: probe to %v", rw)
	}
}

func TestProbe_PortFlagAlias(t *testing.T) {
	opts, err := parseProbeArgs([]string{"--port", "8080", "--port=9222", "nohist"})
	if err != nil {
		t.Fatalf("parseProbeArgs(--port) failed: %v", err)
	}
	if len(opts.targets) != 2 || opts.targets[0].Host != "127.0.0.1" || opts.targets[0].Port != 8080 || opts.targets[1].Port != 9222 {
		t.Fatalf("unexpected --port targets: %+v", opts.targets)
	}
	for _, bad := range [][]string{
		{"--port", "0"},
		{"--port", "99999"},
		{"--port", "abc"},
		{"--port", "127.0.0.1:8080"},
		{"--port"},
	} {
		if _, err := parseProbeArgs(bad); failureExitCode(err) != 10 {
			t.Fatalf("%v: want exit 10, got %v", bad, err)
		}
	}

	ln, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatalf("listen: %v", err)
	}
	defer ln.Close()
	_, openPort, _ := net.SplitHostPort(ln.Addr().String())
	_, closedPort, _ := net.SplitHostPort(freeClosedLoopbackAddr(t))

	// Dispatch via probe-port alias with --port flag.
	resetRunOutcome()
	oldJSON, oldOut, oldIH := jsonOutputMode, jsonAnswerOut, globalInterruptHandler
	var buf bytes.Buffer
	jsonOutputMode, jsonAnswerOut, globalInterruptHandler = true, &buf, newInterruptHandlerNoSignals()
	defer func() {
		jsonOutputMode, jsonAnswerOut, globalInterruptHandler = oldJSON, oldOut, oldIH
		resetRunOutcome()
	}()
	hl := NewHistoryLogger([]string{"filedo", "probe-port", "--port", openPort})
	_ = dispatchLine([]string{"probe-port", "--port", openPort, "--timeout", "1s", "nohist"}, hl, false)
	finishRun()
	if globalExitCode != 0 {
		t.Fatalf("probe-port --port %s: want exit 0, got %d (%s)", openPort, globalExitCode, buf.String())
	}

	resetRunOutcome()
	buf.Reset()
	_ = dispatchLine([]string{"probe-port", "--port", closedPort, "--timeout", "1s", "nohist"}, hl, false)
	finishRun()
	if globalExitCode != 1 {
		t.Fatalf("probe-port --port %s: want exit 1, got %d (%s)", closedPort, globalExitCode, buf.String())
	}
}
