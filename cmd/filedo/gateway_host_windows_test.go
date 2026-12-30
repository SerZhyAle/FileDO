//go:build windows

package main

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"net"
	"os"
	"os/exec"
	"path/filepath"
	"strconv"
	"strings"
	"sync"
	"testing"
	"time"

	"filedo/gateway"
	"filedo/sessionhost"
	"filedo/statedir"
)

var gatewayTestSeq struct {
	sync.Mutex
	n int
}

// gatewayTestNames gives every test its own pipe and mutex, so no test ever
// meets the owner's running gateway or session host.
func gatewayTestNames() (pipe, mutex string) {
	gatewayTestSeq.Lock()
	gatewayTestSeq.n++
	n := gatewayTestSeq.n
	gatewayTestSeq.Unlock()
	tag := "FileDO_GWTest_" + strconv.Itoa(os.Getpid()) + "_" + strconv.Itoa(n)
	return `\\.\pipe\` + tag, `Local\` + tag
}

func startGatewayTestHost(t *testing.T, edit func(*gatewayHostOptions)) (*gatewayHost, chan error) {
	t.Helper()
	t.Setenv(statedir.EnvOverride, t.TempDir())
	cfg := gateway.DefaultConfig("")
	cfg.Enabled = true
	cfg.MaxIdleSpares = 1
	pipe, mutex := gatewayTestNames()
	ready := make(chan struct{})
	opts := gatewayHostOptions{Config: cfg, Exe: filedoExe, PipePath: pipe, MutexName: mutex, Idle: -1,
		OnReady: func() { close(ready) }}
	if edit != nil {
		edit(&opts)
	}
	h, err := newGatewayHost(opts)
	if err != nil {
		t.Fatal(err)
	}
	ctx, cancel := context.WithCancel(context.Background())
	done := make(chan error, 1)
	finished := make(chan struct{})
	go func() {
		done <- h.Run(ctx)
		close(finished)
	}()
	t.Cleanup(func() {
		cancel()
		select {
		case <-finished:
		case <-time.After(20 * time.Second):
			t.Error("the gateway host did not stop")
		}
	})
	select {
	case <-ready:
	case err := <-done:
		t.Fatalf("gateway host ended at start: %v", err)
	case <-time.After(10 * time.Second):
		t.Fatal("gateway host did not start")
	}
	return h, done
}

type gatewayTestClient struct {
	t    *testing.T
	conn net.Conn
	r    *gateway.FrameReader
	w    *gateway.FrameWriter
}

func dialGatewayTest(t *testing.T, h *gatewayHost, mode, cwd string, extra ...string) (*gatewayTestClient, gateway.HelloOKPayload) {
	t.Helper()
	opts, err := gateway.DefaultDialOptions()
	if err != nil {
		t.Fatal(err)
	}
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	conn, err := gateway.DialPipe(ctx, h.opts.PipePath, opts)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = conn.Close() })
	_ = conn.SetDeadline(time.Now().Add(60 * time.Second))
	c := &gatewayTestClient{t: t, conn: conn,
		r: gateway.NewFrameReader(conn, 0), w: gateway.NewFrameWriter(conn, 0)}
	c.send(gateway.Frame{Type: gateway.TypeHello, ID: "hello", Hello: &gateway.HelloPayload{
		Version: h.opts.Version, Mode: mode, Cwd: cwd, ClientPID: uint32(os.Getpid()),
		Elevated: gateway.CurrentElevated(), Env: gatewayEnvMap(mergeChildEnv(os.Environ(), extra))}})
	f := c.read()
	if f.Type != gateway.TypeHelloOK || f.OK == nil || !*f.OK || f.HelloOK == nil {
		t.Fatalf("hello answer: %+v", f)
	}
	return c, *f.HelloOK
}

func (c *gatewayTestClient) send(f gateway.Frame) {
	c.t.Helper()
	f.Protocol = gateway.ProtocolVersion
	if err := c.w.WriteFrame(f); err != nil {
		c.t.Errorf("send %s: %v", f.Type, err)
	}
}

func (c *gatewayTestClient) read() gateway.Frame {
	c.t.Helper()
	f, err := c.r.ReadFrame()
	if err != nil {
		c.t.Errorf("read: %v", err)
	}
	return f
}

func (c *gatewayTestClient) engine(id string, argv ...string) gateway.Frame {
	c.t.Helper()
	c.send(gateway.Frame{Type: gateway.TypeEngineCall, ID: id, EngineCall: &gateway.EngineCallPayload{Argv: argv}})
	f := c.read()
	if f.ID != id || f.Type != gateway.TypeEngineResult {
		c.t.Errorf("answer of %s: %+v", id, f)
	}
	return f
}

func gatewayTestOutput(t *testing.T, f gateway.Frame) string {
	t.Helper()
	if f.OK == nil || !*f.OK || f.EngineResult == nil {
		t.Errorf("call failed: %s %s", f.ErrorCode, f.Error)
		return ""
	}
	return f.EngineResult.Stdout + string(f.EngineResult.Result)
}

func TestGatewayHostKeepsAgentsApart(t *testing.T) {
	h, _ := startGatewayTestHost(t, nil)
	dirs := [2]string{t.TempDir(), t.TempDir()}
	var clients [2]*gatewayTestClient
	for i := range clients {
		name := fmt.Sprintf("only-in-%d.txt", i)
		if err := os.WriteFile(filepath.Join(dirs[i], name), []byte("x"), 0o600); err != nil {
			t.Fatal(err)
		}
		extra := []string{fmt.Sprintf("FILEDO_GW_MARK=agent%d", i)}
		if i == 0 {
			extra = append(extra, "FILEDO_GW_ONLY_FIRST=yes")
		}
		clients[i], _ = dialGatewayTest(t, h, gatewayModeRelay, dirs[i], extra...)
	}
	if n := h.agentCount(); n != 2 {
		t.Fatalf("connected agents = %d, want 2", n)
	}
	var wg sync.WaitGroup
	for i := range clients {
		wg.Add(1)
		go func(i int) {
			defer wg.Done()
			c := clients[i]
			for round := 0; round < 3; round++ {
				list := gatewayTestOutput(t, c.engine("l", "--json", "--no-history", "list", ".", "--type", "file"))
				if !strings.Contains(list, fmt.Sprintf("only-in-%d.txt", i)) ||
					strings.Contains(list, fmt.Sprintf("only-in-%d.txt", 1-i)) {
					t.Errorf("agent %d listed another folder: %s", i, list)
				}
				env := gatewayTestOutput(t, c.engine("e", "--json", "--no-history", "query", "env", "--match", "FILEDO_GW_", "--scope", "process"))
				if !strings.Contains(env, fmt.Sprintf("agent%d", i)) || strings.Contains(env, fmt.Sprintf("agent%d", 1-i)) {
					t.Errorf("agent %d saw another environment: %s", i, env)
				}
				if i == 1 && strings.Contains(env, "FILEDO_GW_ONLY_FIRST") {
					t.Errorf("a variable of the first agent reached the second: %s", env)
				}
			}
		}(i)
	}
	wg.Wait()
	status := h.status()
	if status.ConnectedAgents != 2 || status.Memory == nil || !strings.Contains(string(status.Caches), "warmStarts") {
		t.Fatalf("status: %+v", status)
	}
}

func TestGatewayHostAFailedCallStaysWithItsCaller(t *testing.T) {
	h, _ := startGatewayTestHost(t, func(o *gatewayHostOptions) {
		o.BeforeRun = func(argv []string) {
			if contains(argv, "panic-here") {
				panic("injected")
			}
		}
		o.OnWorker = func(argv []string, p *os.Process) {
			if contains(argv, "kill-me") {
				_ = p.Kill()
			}
		}
	})
	dir := t.TempDir()
	a, _ := dialGatewayTest(t, h, gatewayModeRelay, dir)
	b, _ := dialGatewayTest(t, h, gatewayModeRelay, dir)
	// b waits for a file while a's calls fail.
	b.send(gateway.Frame{Type: gateway.TypeEngineCall, ID: "wait", EngineCall: &gateway.EngineCallPayload{
		Argv: []string{"--json", "--no-history", "wait", "later.txt", "--exists", "--timeout", "20s"}}})
	if f := a.engine("p", "--json", "exists", "panic-here"); f.ErrorCode != gatewayInternal {
		t.Errorf("panic answer: %+v", f)
	}
	f := a.engine("k", "--json", "--no-history", "list", "kill-me")
	if f.EngineResult == nil || f.EngineResult.ExitCode == 0 || f.EngineResult.Stdout != "" {
		t.Errorf("killed worker answer: %+v", f.EngineResult)
	}
	if f := a.engine("m", "mcp"); f.ErrorCode != gatewayNotStarted {
		t.Errorf("a server inside the gateway must be refused: %+v", f)
	}
	a.send(gateway.Frame{Type: gateway.TypeEngineCall, ID: "cwd",
		EngineCall: &gateway.EngineCallPayload{Argv: []string{"--json", "list", "."}, WorkingDir: filepath.Join(dir, "gone")}})
	if f := a.read(); f.ErrorCode != gatewayNotStarted {
		t.Errorf("a missing folder must not run elsewhere: %+v", f)
	}
	a.send(gateway.Frame{Type: gateway.TypePing, ID: "ping"})
	if f := a.read(); f.Type != gateway.TypePong {
		t.Errorf("ping: %+v", f)
	}
	if err := os.WriteFile(filepath.Join(dir, "later.txt"), nil, 0o600); err != nil {
		t.Fatal(err)
	}
	if f := b.read(); f.ID != "wait" || f.EngineResult == nil || f.EngineResult.ExitCode != 0 {
		t.Errorf("the other agent's call: %+v %s", f, gatewayTestOutput(t, f))
	}
	// A cancel ends the call it names.
	stop := filepath.Join(t.TempDir(), "1.stop")
	b.send(gateway.Frame{Type: gateway.TypeEngineCall, ID: "long", EngineCall: &gateway.EngineCallPayload{
		Argv: []string{"--json", "--stop-file", stop, "--no-history", "wait", "never.txt", "--exists", "--timeout", "60s"}}})
	started := time.Now()
	b.send(gateway.Frame{Type: gateway.TypeCancel, ID: "long"})
	if f := b.read(); f.ID != "long" || time.Since(started) > 15*time.Second {
		t.Errorf("cancel: %+v after %s", f, time.Since(started))
	}
}

func TestGatewayHostEngineCallAndShutdown(t *testing.T) {
	h, done := startGatewayTestHost(t, nil)
	dir := t.TempDir()
	c, hello := dialGatewayTest(t, h, gatewayModeEngine, dir)
	if !hello.ForwardRemote {
		t.Error("the same environment must share the SSH connections")
	}
	_, other := dialGatewayTest(t, h, gatewayModeRelay, dir, "USERPROFILE="+dir)
	if other.ForwardRemote {
		t.Error("another home must not share the SSH connections")
	}
	f := c.engine("x", "exists", ".")
	if f.EngineResult == nil || !f.EngineResult.InProcess || !json.Valid(f.EngineResult.Result) {
		t.Errorf("engine_call: %+v", f)
	}
	c.send(gateway.Frame{Type: gateway.TypeShutdown, ID: "stop", Shutdown: &gateway.ShutdownPayload{}})
	if f := c.read(); f.Type != gateway.TypeShutdown || f.Shutdown == nil || !f.Shutdown.Stopping {
		t.Errorf("shutdown answer: %+v", f)
	}
	select {
	case err := <-done:
		if err != nil {
			t.Error(err)
		}
	case <-time.After(10 * time.Second):
		t.Fatal("the gateway did not stop")
	}
}

func TestGatewayHostHoldsTheSessionHostAndIdlesOut(t *testing.T) {
	sessionPipe, sessionMutex := gatewayTestNames()
	stateDir := t.TempDir()
	t.Setenv(statedir.EnvOverride, stateDir)
	sh, err := sessionhost.NewHost(sessionhost.HostOptions{PipePath: sessionPipe, MutexName: sessionMutex, IdleShutdown: -1,
		SessionsDir: filepath.Join(stateDir, "sessions"), MessagesDir: filepath.Join(stateDir, "messages")})
	if err != nil {
		t.Fatal(err)
	}
	h, done := startGatewayTestHost(t, func(o *gatewayHostOptions) {
		o.SessionHost = sh
		o.Idle = 400 * time.Millisecond
	})
	c, _ := dialGatewayTest(t, h, gatewayModeRelay, stateDir)
	deadline := time.Now().Add(5 * time.Second)
	for !h.unified() && time.Now().Before(deadline) {
		time.Sleep(20 * time.Millisecond)
	}
	if !h.unified() {
		t.Fatal("the session host is not served by this process")
	}
	off := false
	client, err := sessionhost.NewClient(sessionhost.ClientOptions{PipePath: sessionPipe, MutexName: sessionMutex, AutoStart: &off})
	if err != nil {
		t.Fatal(err)
	}
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	if err := client.EnsureRunning(ctx); err != nil {
		t.Fatalf("session host of the unified process: %v", err)
	}
	select {
	case <-done:
		t.Fatal("the process ended while an agent was connected")
	case <-time.After(900 * time.Millisecond):
	}
	_ = c.conn.Close()
	select {
	case err := <-done:
		if err != nil {
			t.Error(err)
		}
	case <-time.After(10 * time.Second):
		t.Fatal("the idle process did not end")
	}
	if sh.Listening() {
		t.Error("the session host outlived the process")
	}
}

func dialGatewayThinRaw(t *testing.T, h *gatewayHost, version, cwd string, elevated bool, noHistory bool, extra ...string) (*gatewayTestClient, gateway.Frame) {
	t.Helper()
	opts, err := gateway.DefaultDialOptions()
	if err != nil {
		t.Fatal(err)
	}
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	conn, err := gateway.DialPipe(ctx, h.opts.PipePath, opts)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = conn.Close() })
	_ = conn.SetDeadline(time.Now().Add(30 * time.Second))
	c := &gatewayTestClient{t: t, conn: conn,
		r: gateway.NewFrameReader(conn, 0), w: gateway.NewFrameWriter(conn, 0)}
	c.send(gateway.Frame{Type: gateway.TypeHello, ID: "hello", Hello: &gateway.HelloPayload{
		Version: version, Mode: gatewayModeThin, Cwd: cwd, ClientPID: uint32(os.Getpid()),
		Elevated: elevated, NoHistory: noHistory, Env: gatewayEnvMap(mergeChildEnv(os.Environ(), extra))}})
	return c, c.read()
}

func normalizeJSONAnswerBytes(t *testing.T, raw string) string {
	t.Helper()
	if !strings.HasSuffix(raw, "\n") {
		t.Errorf("JSON stdout missing trailing newline: %q", raw)
	}
	var obj map[string]interface{}
	dec := json.NewDecoder(strings.NewReader(raw))
	dec.UseNumber()
	if err := dec.Decode(&obj); err != nil {
		t.Fatalf("invalid JSON %q: %v", raw, err)
	}
	delete(obj, "elapsedMs")
	delete(obj, "startedAt")
	delete(obj, "finishedAt")
	if data, ok := obj["data"].(map[string]interface{}); ok {
		if idx, ok := data["index"].(map[string]interface{}); ok {
			delete(idx, "asOf")
		}
	}
	var buf bytes.Buffer
	enc := json.NewEncoder(&buf)
	enc.SetEscapeHTML(false)
	if err := enc.Encode(obj); err != nil {
		t.Fatal(err)
	}
	return buf.String()
}

func TestGatewayHostThinHappyPathByteParity(t *testing.T) {
	h, _ := startGatewayTestHost(t, func(o *gatewayHostOptions) {
		o.OnWorker = func(argv []string, p *os.Process) {
			t.Errorf("thin mode spawned worker for %v", argv)
		}
	})
	dir := t.TempDir()
	sample := filepath.Join(dir, "sample.txt")
	if err := os.WriteFile(sample, []byte("<tag>&\"quoted\"</tag>\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	c, hello := dialGatewayTest(t, h, gatewayModeThin, dir)
	if hello.Version != h.opts.Version {
		t.Fatalf("hello version = %q, want %q", hello.Version, h.opts.Version)
	}

	cases := [][]string{
		{"exists", "sample.txt", "--json", "--no-history"},
		{"read-text", "sample.txt", "--json", "--no-history"},
		{"list", ".", "--type", "file", "--json", "--no-history"},
	}
	for i, argv := range cases {
		f := c.engine(fmt.Sprintf("p%d", i), argv...)
		if f.OK == nil || !*f.OK || f.EngineResult == nil {
			t.Fatalf("thin call %v failed: %+v", argv, f)
		}
		if !f.EngineResult.InProcess || f.EngineResult.Stderr != "" || len(f.EngineResult.Result) != 0 {
			t.Fatalf("thin call %v unexpected result envelope: %+v", argv, f.EngineResult)
		}
		cmd := exec.Command(filedoExe, argv...)
		cmd.Dir = dir
		cmd.Env = os.Environ()
		cliOut, err := cmd.Output()
		cliCode := 0
		if err != nil {
			if ee, ok := err.(*exec.ExitError); ok {
				cliCode = ee.ExitCode()
			} else {
				t.Fatalf("cli %v failed: %v", argv, err)
			}
		}
		if f.EngineResult.ExitCode != cliCode {
			t.Fatalf("call %v exitCode = %d, want %d", argv, f.EngineResult.ExitCode, cliCode)
		}
		got := normalizeJSONAnswerBytes(t, f.EngineResult.Stdout)
		want := normalizeJSONAnswerBytes(t, string(cliOut))
		if got != want {
			t.Fatalf("call %v stdout mismatch:\n got: %s\nwant: %s", argv, got, want)
		}
		if argv[0] == "read-text" && (!strings.Contains(f.EngineResult.Stdout, "<tag>&") || strings.Contains(f.EngineResult.Stdout, `\u003c`)) {
			t.Fatalf("read-text HTML-escaped output: %s", f.EngineResult.Stdout)
		}
	}
	var caches gatewayStatusCaches
	if err := json.Unmarshal(h.status().Caches, &caches); err != nil {
		t.Fatal(err)
	}
	if caches.Workers.Warm != 0 || caches.Workers.Cold != 0 {
		t.Fatalf("thin mode used workers: warm=%d cold=%d", caches.Workers.Warm, caches.Workers.Cold)
	}
}

func TestGatewayHostThinHistoryParity(t *testing.T) {
	h, _ := startGatewayTestHost(t, func(o *gatewayHostOptions) {
		o.OnWorker = func(argv []string, p *os.Process) {
			t.Errorf("thin mode spawned worker for %v", argv)
		}
	})
	dir := t.TempDir()
	sample := filepath.Join(dir, "h.txt")
	if err := os.WriteFile(sample, []byte("ok"), 0o600); err != nil {
		t.Fatal(err)
	}
	histFile, err := historyFilePath()
	if err != nil {
		t.Fatal(err)
	}

	cNoHistHello, helloFrame := dialGatewayThinRaw(t, h, h.opts.Version, dir, gateway.CurrentElevated(), true)
	if helloFrame.OK == nil || !*helloFrame.OK {
		t.Fatalf("hello failed: %+v", helloFrame)
	}
	c, _ := dialGatewayTest(t, h, gatewayModeThin, dir)

	// None of these forms should write history.
	if f := c.engine("nh1", "exists", sample, "--json", "--no-history"); f.OK == nil || !*f.OK {
		t.Fatalf("nh1 failed: %+v", f)
	}
	if f := c.engine("nh2", "exists", sample, "--json", "nohist"); f.OK == nil || !*f.OK {
		t.Fatalf("nh2 failed: %+v", f)
	}
	if f := cNoHistHello.engine("nh3", "exists", sample, "--json"); f.OK == nil || !*f.OK {
		t.Fatalf("nh3 failed: %+v", f)
	}
	c.send(gateway.Frame{Type: gateway.TypeEngineCall, ID: "nh4", EngineCall: &gateway.EngineCallPayload{
		Argv: []string{"exists", sample, "--json"}, NoHistory: true}})
	if f := c.read(); f.ID != "nh4" || f.OK == nil || !*f.OK {
		t.Fatalf("nh4 failed: %+v", f)
	}
	entries, err := readMergedHistory(histFile)
	if err != nil {
		t.Fatal(err)
	}
	if len(entries) != 0 {
		t.Fatalf("expected 0 history entries with nohist, got %d: %+v", len(entries), entries)
	}

	// Without nohist, the run is recorded through saveToHistory.
	f := c.engine("rec", "exists", sample, "--json")
	if f.OK == nil || !*f.OK || f.EngineResult == nil || f.EngineResult.ExitCode != 0 {
		t.Fatalf("rec failed: %+v", f)
	}
	entries, err = readMergedHistory(histFile)
	if err != nil {
		t.Fatal(err)
	}
	if len(entries) != 1 {
		t.Fatalf("expected 1 history entry, got %d: %+v", len(entries), entries)
	}
	if entries[0].Command != "exists" || entries[0].ExitCode != 0 || entries[0].Verdict != string(VerdictDone) || !entries[0].Success {
		t.Fatalf("unexpected history entry: %+v", entries[0])
	}
}

func TestGatewayHostThinFallbacksNoWorker(t *testing.T) {
	h, _ := startGatewayTestHost(t, func(o *gatewayHostOptions) {
		o.OnWorker = func(argv []string, p *os.Process) {
			t.Errorf("thin mode must never spawn worker, got %v", argv)
		}
	})
	dir := t.TempDir()
	c, _ := dialGatewayTest(t, h, gatewayModeThin, dir)

	// Environment mismatch.
	cOtherEnv, _ := dialGatewayTest(t, h, gatewayModeThin, dir, "USERPROFILE="+dir)
	if f := cOtherEnv.engine("env1", "exists", ".", "--json"); f.OK == nil || *f.OK || f.ErrorCode != gatewayNotStarted {
		t.Errorf("USERPROFILE mismatch: %+v", f)
	}
	cOtherState, _ := dialGatewayTest(t, h, gatewayModeThin, dir, statedir.EnvOverride+"="+dir)
	if f := cOtherState.engine("env2", "exists", ".", "--json"); f.OK == nil || *f.OK || f.ErrorCode != gatewayNotStarted {
		t.Errorf("FILEDO_STATE_DIR mismatch: %+v", f)
	}

	// Unsupported verb, forbidden verb, missing --json, disallowed flag, StreamEvents, Stdin.
	calls := []struct {
		id   string
		call gateway.EngineCallPayload
	}{
		{"unsup-sys", gateway.EngineCallPayload{Argv: []string{"query", "system", "--json"}}},
		{"unsup-hist", gateway.EngineCallPayload{Argv: []string{"hist", "1", "--json"}}},
		{"forbid-mcp", gateway.EngineCallPayload{Argv: []string{"mcp", "--json"}}},
		{"no-json", gateway.EngineCallPayload{Argv: []string{"exists", "."}}},
		{"dry-run", gateway.EngineCallPayload{Argv: []string{"exists", ".", "--json", "--dry-run"}}},
		{"stream", gateway.EngineCallPayload{Argv: []string{"exists", ".", "--json"}, StreamEvents: true}},
		{"stdin", gateway.EngineCallPayload{Argv: []string{"exists", ".", "--json"}, Stdin: "x"}},
		{"run-id-env", gateway.EngineCallPayload{Argv: []string{"exists", ".", "--json"}, Env: map[string]string{"FILEDO_RUN_ID": "abc"}}},
	}
	for _, tc := range calls {
		c.send(gateway.Frame{Type: gateway.TypeEngineCall, ID: tc.id, EngineCall: &tc.call})
		f := c.read()
		if f.ID != tc.id || f.OK == nil || *f.OK || f.ErrorCode != gatewayNotStarted {
			t.Errorf("case %s: got %+v, want not_started", tc.id, f)
		}
	}
	var caches gatewayStatusCaches
	if err := json.Unmarshal(h.status().Caches, &caches); err != nil {
		t.Fatal(err)
	}
	if caches.Workers.Warm != 0 || caches.Workers.Cold != 0 {
		t.Fatalf("fallback cases spawned workers: warm=%d cold=%d", caches.Workers.Warm, caches.Workers.Cold)
	}
}

func TestGatewayHostThinVersionMismatchRefused(t *testing.T) {
	ran := make(chan []string, 4)
	h, _ := startGatewayTestHost(t, func(o *gatewayHostOptions) {
		o.Version = "2612291200"
		o.BeforeRun = func(argv []string) { ran <- argv }
	})
	dir := t.TempDir()

	for _, tc := range []struct {
		name     string
		ver      string
		elevated bool
		wantCode string
	}{
		{"wrong-version", "2612291100", gateway.CurrentElevated(), gatewayVersionMismatch},
		{"empty-version", "", gateway.CurrentElevated(), gatewayVersionMismatch},
		{"wrong-elevation", "2612291200", !gateway.CurrentElevated(), "unauthorized"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			c, f := dialGatewayThinRaw(t, h, tc.ver, dir, tc.elevated, true)
			if f.Type != gateway.TypeHelloOK || f.OK == nil || *f.OK || f.ErrorCode != tc.wantCode {
				t.Fatalf("hello reply = %+v, want errorCode=%q", f, tc.wantCode)
			}
			_ = c.w.WriteFrame(gateway.Frame{Protocol: gateway.ProtocolVersion, Type: gateway.TypeEngineCall, ID: "after",
				EngineCall: &gateway.EngineCallPayload{Argv: []string{"exists", ".", "--json"}}})
			select {
			case argv := <-ran:
				t.Fatalf("command ran after refused handshake: %v", argv)
			case <-time.After(100 * time.Millisecond):
			}
		})
	}
}

func TestGatewayHostThinCancelAndDisconnect(t *testing.T) {
	t.Run("cancel_frame", func(t *testing.T) {
		entered := make(chan struct{}, 1)
		h, _ := startGatewayTestHost(t, func(o *gatewayHostOptions) {
			o.ThinRunner = func(ctx context.Context, argv []string, dir string) (machineAnswer, bool) {
				entered <- struct{}{}
				<-ctx.Done()
				return tryInProcess(ctx, argv, dir)
			}
		})
		dir := t.TempDir()
		c, _ := dialGatewayTest(t, h, gatewayModeThin, dir)
		started := time.Now()
		c.send(gateway.Frame{Type: gateway.TypeEngineCall, ID: "c1", EngineCall: &gateway.EngineCallPayload{
			Argv: []string{"exists", ".", "--json", "--no-history"}}})
		select {
		case <-entered:
		case <-time.After(2 * time.Second):
			t.Fatal("thin call did not enter runner")
		}
		c.send(gateway.Frame{Type: gateway.TypeCancel, ID: "c1"})
		f := c.read()
		if time.Since(started) > 2*time.Second {
			t.Fatalf("cancel took too long: %s", time.Since(started))
		}
		if f.ID != "c1" || f.OK == nil || !*f.OK || f.EngineResult == nil || !f.EngineResult.InProcess {
			t.Fatalf("unexpected cancel reply: %+v", f)
		}
		if f.EngineResult.ExitCode != 16 || !strings.Contains(f.EngineResult.Stdout, `"status":"stopped"`) {
			t.Fatalf("expected stopped exit 16 answer, got: %+v", f.EngineResult)
		}
	})

	t.Run("disconnect", func(t *testing.T) {
		entered := make(chan struct{}, 1)
		cancelled := make(chan struct{}, 1)
		h, _ := startGatewayTestHost(t, func(o *gatewayHostOptions) {
			o.ThinRunner = func(ctx context.Context, argv []string, dir string) (machineAnswer, bool) {
				entered <- struct{}{}
				<-ctx.Done()
				cancelled <- struct{}{}
				return machineAnswer{}, false
			}
		})
		dir := t.TempDir()
		c, _ := dialGatewayTest(t, h, gatewayModeThin, dir)
		c.send(gateway.Frame{Type: gateway.TypeEngineCall, ID: "d1", EngineCall: &gateway.EngineCallPayload{
			Argv: []string{"exists", ".", "--json", "--no-history"}}})
		select {
		case <-entered:
		case <-time.After(2 * time.Second):
			t.Fatal("thin call did not enter runner")
		}
		_ = c.conn.Close()
		select {
		case <-cancelled:
		case <-time.After(2 * time.Second):
			t.Fatal("disconnect did not cancel in-flight thin call")
		}
		deadline := time.Now().Add(2 * time.Second)
		for time.Now().Before(deadline) {
			if h.status().ActiveOperations == 0 {
				return
			}
			time.Sleep(15 * time.Millisecond)
		}
		t.Fatalf("ActiveOperations = %d after disconnect, want 0", h.status().ActiveOperations)
	})
}

func TestGatewayHostThinSkipsForwardRemote(t *testing.T) {
	h, _ := startGatewayTestHost(t, nil)
	dir := t.TempDir()

	_, thinHello := dialGatewayTest(t, h, gatewayModeThin, dir)
	if thinHello.ForwardRemote {
		t.Fatalf("thin handshake ForwardRemote = true, want false")
	}
	if h.remoteEnvKey != "" {
		t.Fatalf("thin handshake populated remoteEnvKey = %q, want empty", h.remoteEnvKey)
	}

	_, engineHello := dialGatewayTest(t, h, gatewayModeEngine, dir)
	if !engineHello.ForwardRemote {
		t.Fatalf("engine handshake with matching env ForwardRemote = false, want true")
	}
	if h.remoteEnvKey == "" {
		t.Fatalf("engine handshake did not populate cached remoteEnvKey")
	}
}
