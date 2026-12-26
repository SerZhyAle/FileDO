//go:build windows

package main

import (
	"context"
	"fmt"
	"net"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"filedo/netdiag"
)

func TestWaitNet_ParseArgsAndConflicts(t *testing.T) {
	badCases := [][]string{
		{"--port", "8080"},
		{"--url", "http://127.0.0.1:8080"},
		{"--port", "8080", "--url", "http://127.0.0.1:8080", "--timeout", "1s"},
		{"--port", "8080", "--exists", "--timeout", "1s"},
		{"--port", "8080", "--stable", "1s", "--timeout", "2s"},
		{"--port", "8080", "--unlocked", "--timeout", "1s"},
		{"--port", "8080", "--contains", "ok", "--timeout", "1s"},
		{"--port", "8080", "--pid", "1", "--timeout", "1s"},
		{"--port", "8080", "--name", "cmd.exe", "--timeout", "1s"},
		{"--port", "8080", "--device", "usb", "--timeout", "1s"},
		{"--port", "8080", "file.txt", "--timeout", "1s"},
		{"--url", "http://127.0.0.1:8080", "--exists", "--timeout", "1s"},
		{"--url", "http://127.0.0.1:8080", "--absent", "--timeout", "1s"},
		{"--url", "http://127.0.0.1:8080", "--stable", "1s", "--timeout", "2s"},
		{"--url", "http://127.0.0.1:8080", "--unlocked", "--timeout", "1s"},
		{"--url", "http://127.0.0.1:8080", "--contains", "ok", "--timeout", "1s"},
		{"--url", "http://127.0.0.1:8080", "--pid", "1", "--timeout", "1s"},
		{"--url", "http://127.0.0.1:8080", "--name", "cmd.exe", "--timeout", "1s"},
		{"--url", "http://127.0.0.1:8080", "--device", "usb", "--timeout", "1s"},
		{"--url", "http://127.0.0.1:8080", "file.txt", "--timeout", "1s"},
		{"--closed", "a.txt", "--exists", "--timeout", "1s"},
		{"--probe-timeout", "100ms", "a.txt", "--exists", "--timeout", "1s"},
		{"--status", "200", "a.txt", "--exists", "--timeout", "1s"},
		{"--method", "GET", "a.txt", "--exists", "--timeout", "1s"},
		{"--no-follow", "a.txt", "--exists", "--timeout", "1s"},
		{"--request-timeout", "100ms", "a.txt", "--exists", "--timeout", "1s"},
		{"--port", "0", "--timeout", "1s"},
		{"--port", "99999", "--timeout", "1s"},
		{"--port", "bad:abc", "--timeout", "1s"},
		{"--url", "ftp://127.0.0.1/file", "--timeout", "1s"},
		{"--url", "http://", "--timeout", "1s"},
		{"--url", "http://user:pass@127.0.0.1/", "--timeout", "1s"},
		{"--url", "http://127.0.0.1/", "--status", "99", "--timeout", "1s"},
		{"--url", "http://127.0.0.1/", "--status", "205-200", "--timeout", "1s"},
		{"--url", "http://127.0.0.1/", "--method", "POST", "--timeout", "1s"},
		{"--for", "500ms", "--port", "8080"},
		{"--for", "500ms", "--url", "http://127.0.0.1/"},
	}
	for _, tc := range badCases {
		if _, err := parseWaitArgs(tc); failureExitCode(err) != 10 {
			t.Errorf("%v: want exit 10, got %v (code %d)", tc, err, failureExitCode(err))
		}
	}

	o, err := parseWaitArgs([]string{"--port", "127.0.0.1:8080", "--closed", "--probe-timeout", "250ms", "--timeout", "2s", "--poll", "50ms"})
	if err != nil || o.conditionLabel() != "port-closed" || o.probeTimeout != 250*time.Millisecond {
		t.Fatalf("valid --port --closed: o=%+v err=%v", o, err)
	}
	o, err = parseWaitArgs([]string{"--url", "http://127.0.0.1:8080/health", "--status", "200,204", "--status", "301-302", "--method", "get", "--no-follow", "--request-timeout", "400ms", "--timeout", "3s"})
	if err != nil || o.conditionLabel() != "url-ready" || o.method != "GET" || !o.noFollow || len(o.statuses) != 4 || o.requestTimeout != 400*time.Millisecond {
		t.Fatalf("valid --url: o=%+v err=%v", o, err)
	}
}

func TestWaitNet_PortOpenClosedAndTimeout(t *testing.T) {
	// Reserve an ephemeral address, close it, then reopen after 100ms.
	addr := freeClosedLoopbackAddr(t)
	lnCh := make(chan net.Listener, 1)
	go func() {
		time.Sleep(100 * time.Millisecond)
		ln, err := net.Listen("tcp", addr)
		if err == nil {
			lnCh <- ln
		}
	}()

	ans, code := runWaitJSONForTest(t, []string{"--port", addr, "--timeout", "3s", "--poll", "30ms", "nohist"})
	if code != 0 || ans.Data["condition"] != "port-open" || ans.Data["satisfied"] != true {
		t.Fatalf("wait --port open: code=%d ans=%+v", code, ans)
	}
	lastState, _ := ans.Data["lastState"].(map[string]any)
	if lastState["exists"] != true {
		t.Fatalf("wait --port open lastState: %+v", lastState)
	}

	ln := <-lnCh
	go func() {
		time.Sleep(100 * time.Millisecond)
		_ = ln.Close()
	}()

	ans, code = runWaitJSONForTest(t, []string{"--port", addr, "--closed", "--timeout", "3s", "--poll", "30ms", "nohist"})
	if code != 0 || ans.Data["condition"] != "port-closed" || ans.Data["satisfied"] != true {
		t.Fatalf("wait --port --closed: code=%d ans=%+v", code, ans)
	}
	lastState, _ = ans.Data["lastState"].(map[string]any)
	if lastState["exists"] != false {
		t.Fatalf("wait --port --closed lastState: %+v", lastState)
	}

	// --absent synonym on already-closed port succeeds immediately.
	ans, code = runWaitJSONForTest(t, []string{"--port", addr, "--absent", "--timeout", "1s", "nohist"})
	if code != 0 || ans.Data["condition"] != "port-closed" {
		t.Fatalf("wait --port --absent: code=%d ans=%+v", code, ans)
	}

	// Timeout on closed port returns exit 2 with lastState populated.
	ans, code = runWaitJSONForTest(t, []string{"--port", addr, "--timeout", "180ms", "--poll", "40ms", "--probe-timeout", "80ms", "nohist"})
	if code != 2 || ans.Reason != reasonTimeout || ans.Data["satisfied"] != false {
		t.Fatalf("wait --port timeout: code=%d ans=%+v", code, ans)
	}
	lastState, _ = ans.Data["lastState"].(map[string]any)
	if sum, _ := lastState["summary"].(string); sum == "" {
		t.Fatalf("wait --port timeout missing lastState.summary: %+v", lastState)
	}
}

func TestWaitNet_URLDelayedReadyAndTimeout(t *testing.T) {
	var hits atomic.Int32
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		n := hits.Add(1)
		if n < 3 {
			w.WriteHeader(http.StatusServiceUnavailable)
			return
		}
		w.WriteHeader(http.StatusOK)
	}))
	defer srv.Close()

	ans, code := runWaitJSONForTest(t, []string{"--url", srv.URL, "--timeout", "3s", "--poll", "30ms", "nohist"})
	if code != 0 || ans.Data["condition"] != "url-ready" || ans.Data["satisfied"] != true {
		t.Fatalf("wait --url delayed ready: code=%d ans=%+v", code, ans)
	}
	probe, _ := ans.Data["probe"].(map[string]any)
	if probe["statusCode"] != float64(200) {
		t.Fatalf("wait --url expected status 200, got %+v", probe)
	}
	lastState, _ := ans.Data["lastState"].(map[string]any)
	if lastState["exists"] != true {
		t.Fatalf("wait --url lastState: %+v", lastState)
	}

	// Custom status + --no-follow + GET.
	redir := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Method != http.MethodGet {
			w.WriteHeader(http.StatusMethodNotAllowed)
			return
		}
		w.Header().Set("Location", "/next")
		w.WriteHeader(http.StatusFound)
	}))
	defer redir.Close()

	ans, code = runWaitJSONForTest(t, []string{"--url", redir.URL, "--method", "GET", "--no-follow", "--status", "302", "--timeout", "2s", "--poll", "30ms", "nohist"})
	if code != 0 || ans.Data["satisfied"] != true {
		t.Fatalf("wait --url --no-follow --status 302: code=%d ans=%+v", code, ans)
	}
	probe, _ = ans.Data["probe"].(map[string]any)
	if probe["statusCode"] != float64(302) || probe["method"] != "GET" {
		t.Fatalf("wait --url custom probe: %+v", probe)
	}

	// Always-503 server times out with exit 2 and lastState mentioning 503.
	unhealthy := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.WriteHeader(http.StatusServiceUnavailable)
	}))
	defer unhealthy.Close()

	ans, code = runWaitJSONForTest(t, []string{"--url", unhealthy.URL, "--timeout", "180ms", "--poll", "40ms", "--request-timeout", "100ms", "nohist"})
	if code != 2 || ans.Reason != reasonTimeout || ans.Data["satisfied"] != false {
		t.Fatalf("wait --url timeout: code=%d ans=%+v", code, ans)
	}
	lastState, _ = ans.Data["lastState"].(map[string]any)
	if sum, _ := lastState["summary"].(string); !strings.Contains(sum, "503") {
		t.Fatalf("wait --url timeout summary missing 503: %+v", lastState)
	}
}

// The last probe has only the rest of the wait for itself. When it hears nothing
// in that time, the port is not closed and the server is not silent.
func TestWaitNet_LastShortProbeSaysNothing(t *testing.T) {
	savedPorts, savedHTTP := waitProbePortsFn, waitProbeHTTPFn
	t.Cleanup(func() { waitProbePortsFn, waitProbeHTTPFn = savedPorts, savedHTTP })
	const full = 50 * time.Millisecond
	waitProbePortsFn = func(_ context.Context, _ []netdiag.Target, o netdiag.ProbeOptions) ([]netdiag.ProbeResult, error) {
		if o.Timeout < full {
			time.Sleep(o.Timeout)
			return []netdiag.ProbeResult{{Verdict: "timeout"}}, nil
		}
		return []netdiag.ProbeResult{{Verdict: "open"}}, nil
	}
	waitProbeHTTPFn = func(_ context.Context, url string, o netdiag.HTTPWaitProbeOptions) (netdiag.HTTPProbeResult, error) {
		if o.Timeout < full {
			time.Sleep(o.Timeout)
			return netdiag.HTTPProbeResult{}, fmt.Errorf("head: %w", context.DeadlineExceeded)
		}
		return netdiag.HTTPProbeResult{FinalURL: url, StatusCode: 503}, nil
	}
	for want, args := range map[string][]string{
		"is open": {"--port", "127.0.0.1:9", "--closed", "--probe-timeout", "50ms", "--timeout", "120ms", "--poll", "20ms", "nohist"},
		"503":     {"--url", "http://127.0.0.1:9", "--request-timeout", "50ms", "--timeout", "120ms", "--poll", "20ms", "nohist"},
	} {
		ans, code := runWaitJSONForTest(t, args)
		state, _ := ans.Data["lastState"].(map[string]any)
		if sum, _ := state["summary"].(string); code != 2 || ans.Data["satisfied"] != false || !strings.Contains(sum, want) {
			t.Errorf("%v: code=%d %+v", args[:2], code, ans.Data)
		}
	}
}
