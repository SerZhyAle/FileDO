//go:build windows

package main

import (
	"bytes"
	"encoding/json"
	"strconv"
	"strings"
	"testing"
	"time"

	"filedo/netdiag"
)

func runPingJSONForTest(t *testing.T, args []string) (machineAnswer, int) {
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

	hl := NewHistoryLogger(append([]string{"filedo", "ping"}, args...))
	hl.SetCommand("ping", "", "")
	_ = dispatchLine(append([]string{"ping"}, args...), hl, false)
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

func TestPing_ParseArgs(t *testing.T) {
	for _, bad := range [][]string{
		nil,
		{"127.0.0.1", "127.0.0.2"},
		{"127.0.0.1:80"},
		{"http://127.0.0.1"},
		{"127.0.0.1", "--count", "0"},
		{"127.0.0.1", "--count", strconv.Itoa(netdiag.MaxPingCount + 1)},
		{"127.0.0.1", "--count", "abc"},
		{"127.0.0.1", "--timeout", "0s"},
		{"127.0.0.1", "--timeout", "61s"},
		{"127.0.0.1", "--timeout", "nope"},
		{"127.0.0.1", "--bogus"},
	} {
		if _, err := parsePingArgs(bad); failureExitCode(err) != 10 {
			t.Fatalf("%v: want exit 10, got %v", bad, err)
		}
	}

	opts, err := parsePingArgs([]string{"127.0.0.1", "--count", "3", "--timeout", "1500ms", "nohist"})
	if err != nil {
		t.Fatalf("valid args failed: %v", err)
	}
	if opts.host != "127.0.0.1" || opts.count != 3 || opts.timeout != 1500*time.Millisecond {
		t.Fatalf("unexpected opts: %+v", opts)
	}

	opts6, err := parsePingArgs([]string{"[::1]", "-c", "2", "-t", "500ms"})
	if err != nil {
		t.Fatalf("valid IPv6 args failed: %v", err)
	}
	if opts6.host != "::1" || opts6.count != 2 || opts6.timeout != 500*time.Millisecond {
		t.Fatalf("unexpected IPv6 opts: %+v", opts6)
	}
}

func TestPing_LoopbackJSONAndMultiCount(t *testing.T) {
	ans, code := runPingJSONForTest(t, []string{"127.0.0.1", "--count", "2", "--timeout", "1s", "nohist"})
	if code != 0 {
		t.Fatalf("127.0.0.1: want exit 0, got %d (%+v)", code, ans)
	}
	if ans.Verdict != string(VerdictPassed) {
		t.Fatalf("127.0.0.1: want verdict Passed, got %q", ans.Verdict)
	}
	if ans.Data["reachable"] != true || ans.Data["verdict"] != "reachable" || ans.Data["family"] != "ipv4" {
		t.Fatalf("unexpected data: %+v", ans.Data)
	}
	if ans.Data["sent"] != float64(2) || ans.Data["received"] != float64(2) || ans.Data["lost"] != float64(0) {
		t.Fatalf("unexpected counts: %+v", ans.Data)
	}
	if _, ok := ans.Data["avgRttMs"].(float64); !ok {
		t.Fatalf("missing avgRttMs: %+v", ans.Data)
	}
	replies, ok := ans.Data["replies"].([]any)
	if !ok || len(replies) != 2 {
		t.Fatalf("expected 2 replies, got %#v", ans.Data["replies"])
	}

	ans6, code6 := runPingJSONForTest(t, []string{"::1", "--count", "1", "--timeout", "1s", "nohist"})
	if code6 != 0 {
		t.Fatalf("::1: want exit 0, got %d (%+v)", code6, ans6)
	}
	if ans6.Data["reachable"] != true || ans6.Data["family"] != "ipv6" || ans6.Data["address"] != "::1" {
		t.Fatalf("unexpected IPv6 data: %+v", ans6.Data)
	}
}

func TestPing_UnreachableDNSErrorAndGuards(t *testing.T) {
	// Reserved .invalid TLD guarantees DNS failure -> exit 1 (Failed) with verdict dns-error.
	ans, code := runPingJSONForTest(t, []string{"no-such-host.filedo.invalid", "--count", "1", "--timeout", "1s", "nohist"})
	if code != 1 {
		t.Fatalf("dns error: want exit 1, got %d (%+v)", code, ans)
	}
	if ans.Verdict != string(VerdictFailed) {
		t.Fatalf("dns error: want verdict Failed, got %q", ans.Verdict)
	}
	if ans.Data["reachable"] != false || ans.Data["verdict"] != "dns-error" {
		t.Fatalf("unexpected dns-error data: %+v", ans.Data)
	}

	for _, flag := range []string{"--dry-run", "--atomic"} {
		if ans, code := runPingJSONForTest(t, []string{"127.0.0.1", flag}); code != 10 {
			t.Fatalf("%s: want exit 10, got %d (%+v)", flag, code, ans)
		}
	}
	if ans, code := runPingJSONForTest(t, []string{"127.0.0.1", "--plan-out", "plan.json"}); code != 10 {
		t.Fatalf("--plan-out: want exit 10, got %d (%+v)", code, ans)
	}
	if verbOf("ping") != "ping" {
		t.Fatalf("verbOf(ping) = %q, want ping", verbOf("ping"))
	}
}
