//go:build windows

package main

import (
	"bufio"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"sync"
	"testing"
	"time"
	"unsafe"

	"golang.org/x/sys/windows"

	"filedo/gateway"
	"filedo/statedir"
)

func TestGatewayMayRun(t *testing.T) {
	for line, want := range map[string]bool{
		"--json --stop-file s list .":                  true,
		"--json --no-history copy a b":                 true,
		"--json C:\\x info":                            true,
		"--json query processes":                       true,
		"--json wait x --exists":                       true,
		"--json agents read":                           false,
		"--json devices claim x":                       false,
		"--json lock acquire x":                        false,
		"--json run -- cmd":                            false,
		"--json copy a b --host=pc":                    false,
		"--json wait x --message":                      false,
		"--json delete a --background":                 false,
		"--json --events e compare a b --from-host pc": false,
	} {
		if got := gatewayMayRun(strings.Fields(line)); got != want {
			t.Errorf("gatewayMayRun(%q) = %v, want %v", line, got, want)
		}
	}
	if newGatewayRelay(&mcpServer{}, gateway.DefaultConfig("")) != nil {
		t.Error("a switched-off gateway must leave the server alone")
	}
}

func relayTestServer(t *testing.T, pipe string, silence time.Duration) *mcpServer {
	t.Helper()
	s := &mcpServer{exe: filedoExe, stopDir: t.TempDir(), spares: make(chan *mcpSpare, mcpSpares)}
	s.relay = &gatewayRelay{s: s, pipePath: pipe, version: version, silence: silence}
	t.Cleanup(func() {
		s.relay.close()
		s.mu.Lock()
		s.stopping = true
		s.stopIdleTimer()
		s.want = 0
		s.trimSpares()
		s.mu.Unlock()
	})
	s.relay.start()
	waitFor(t, "the relay to settle", func() bool {
		s.relay.mu.Lock()
		defer s.relay.mu.Unlock()
		return !s.relay.connecting
	})
	return s
}

func waitFor(t *testing.T, what string, ok func() bool) {
	t.Helper()
	for deadline := time.Now().Add(15 * time.Second); !ok(); time.Sleep(20 * time.Millisecond) {
		if time.Now().After(deadline) {
			t.Fatal("timed out waiting for " + what)
		}
	}
}

func spareState(s *mcpServer) bool {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.noSpares
}

func TestGatewayRelayWorksAloneWithoutAMatchingEngine(t *testing.T) {
	h, _ := startGatewayTestHost(t, func(o *gatewayHostOptions) { o.Version = "another-build" })
	missing, _ := gatewayTestNames()
	for name, pipe := range map[string]string{"another version": h.opts.PipePath, "no engine": missing} {
		s := relayTestServer(t, pipe, relaySilence)
		if spareState(s) {
			t.Errorf("%s: the server must keep its own spares", name)
		}
		out, code, err := s.runChild([]string{"--json", "--no-history", "list", s.stopDir}, nil)
		if err != nil || code != 0 || !json.Valid(out) {
			t.Errorf("%s: %d %v %s", name, code, err, out)
		}
	}
}

func TestGatewayRelayNeverLosesAnAnswer(t *testing.T) {
	var drop sync.Map
	var h *gatewayHost
	h, _ = startGatewayTestHost(t, func(o *gatewayHostOptions) {
		o.OnWorker = func(argv []string, p *os.Process) {
			if _, ok := drop.Load("on"); ok {
				h.mu.Lock()
				defer h.mu.Unlock()
				for c := range h.conns {
					_ = c.conn.Close()
				}
			}
		}
	})
	dir := t.TempDir()
	if err := os.WriteFile(filepath.Join(dir, "a.txt"), []byte("a"), 0o600); err != nil {
		t.Fatal(err)
	}
	s := relayTestServer(t, h.opts.PipePath, relaySilence)
	if !spareState(s) {
		t.Fatal("a connected relay must keep no spare")
	}
	out, code, err, handled := s.relay.runChild([]string{"--json", "--no-history", "list", dir}, nil, nil)
	if !handled || err != nil || code != 0 || !strings.Contains(string(out), "a.txt") {
		t.Fatalf("through the engine: %v %d %v %s", handled, code, err, out)
	}
	// A read lost with the engine is run again here.
	drop.Store("on", true)
	out, code, err = s.runChild([]string{"--json", "--no-history", "list", dir}, nil)
	if err != nil || code != 0 || !strings.Contains(string(out), "a.txt") {
		t.Errorf("a lost read: %d %v %s", code, err, out)
	}
	if spareState(s) {
		t.Error("a relay without its engine must take its spares back")
	}
	drop.Delete("on")
	// A change lost with the engine is not run twice and says so.
	s2 := relayTestServer(t, h.opts.PipePath, relaySilence)
	drop.Store("on", true)
	_, _, err = s2.runChild([]string{"--json", "--no-history", "copy", filepath.Join(dir, "a.txt"), filepath.Join(dir, "b.txt")}, nil)
	if !errors.Is(err, errGatewayLost) {
		t.Errorf("a lost change: %v", err)
	}
}

func TestGatewayRelayGivesUpASilentEngine(t *testing.T) {
	id, err := gateway.CurrentIdentity()
	if err != nil {
		t.Fatal(err)
	}
	pipe, _ := gatewayTestNames()
	l, err := gateway.ListenPipe(pipe, id.UserSID)
	if err != nil {
		t.Fatal(err)
	}
	defer l.Close()
	go func() {
		for {
			conn, err := l.Accept()
			if err != nil {
				return
			}
			go func() {
				defer conn.Close()
				r := gateway.NewFrameReader(conn, 0)
				f, err := r.ReadFrame()
				if err != nil {
					return
				}
				_ = gateway.NewFrameWriter(conn, 0).WriteFrame(gateway.Frame{Protocol: gateway.ProtocolVersion,
					Type: gateway.TypeHelloOK, ID: f.ID, OK: gateway.BoolPtr(true),
					HelloOK: &gateway.HelloOKPayload{Version: version, Elevated: id.Elevated}})
				for err == nil {
					_, err = r.ReadFrame()
				}
			}()
		}
	}()
	s := relayTestServer(t, pipe, 600*time.Millisecond)
	start := time.Now()
	out, code, err := s.runChild([]string{"--json", "--no-history", "list", s.stopDir}, nil)
	if err != nil || code != 0 || !json.Valid(out) || time.Since(start) > 10*time.Second {
		t.Errorf("after %s: %d %v %s", time.Since(start), code, err, out)
	}
}

func TestGatewayRelaySharesRemoteConnections(t *testing.T) {
	h, _ := startGatewayTestHost(t, nil)
	if err := os.WriteFile(filepath.Join(os.Getenv(statedir.EnvOverride), cliSettingsFileName),
		[]byte(`{"hosts":[{"name":"BoxA","ssh":"box-a-alias"}]}`), 0o600); err != nil {
		t.Fatal(err)
	}
	shared := newRemoteMCPPool(remoteMCPPoolOptions{Launch: func(context.Context, remoteHost) (*remoteMCPProcess, error) {
		return startHelperProcess("FILEDO_TEST_REMOTE_MODE=serve", "FILEDO_TEST_REMOTE_VERSION=2612271500")
	}})
	h.mu.Lock()
	h.remote = shared // closed by the host
	h.mu.Unlock()
	s := relayTestServer(t, h.opts.PipePath, relaySilence)
	own := newRemoteMCPPool(remoteMCPPoolOptions{Launch: func(context.Context, remoteHost) (*remoteMCPProcess, error) {
		return nil, errors.New("the server's own pool must not connect")
	}})
	defer own.Close()
	args := map[string]json.RawMessage{"paths": json.RawMessage(`["C:\\temp"]`)}
	res, err := s.remoteCallTool(context.Background(), own, "BoxA", "exists", args, true)
	if err != nil || res.Host != "BoxA" || res.IsError || !strings.Contains(string(res.StructuredContent), "9007199254740993") {
		t.Fatalf("through the engine: %v %+v %s", err, res, res.StructuredContent)
	}
	if stats := shared.Stats(); stats.TotalCalls != 1 {
		t.Errorf("shared pool calls = %d", stats.TotalCalls)
	}
	_, err = s.remoteCallTool(context.Background(), own, "nowhere", "exists", args, true)
	var re *remoteMCPError
	if !errors.As(err, &re) || re.Kind != remoteErrUnknownHost {
		t.Errorf("an error must keep its kind: %v", err)
	}
}

// relayProcess is one real `filedo mcp` of the built program.
type relayProcess struct {
	t     *testing.T
	cmd   *exec.Cmd
	in    io.WriteCloser
	lines chan map[string]interface{}
	seq   int
}

func startRelayProcess(t *testing.T, stateDir, cwd string, extra ...string) *relayProcess {
	t.Helper()
	cmd := exec.Command(filedoExe, "mcp", "nohist")
	cmd.Dir = cwd
	cmd.Env = mergeChildEnv(os.Environ(), append(extra, statedir.EnvOverride+"="+stateDir))
	in, err := cmd.StdinPipe()
	if err != nil {
		t.Fatal(err)
	}
	out, err := cmd.StdoutPipe()
	if err != nil {
		t.Fatal(err)
	}
	p := &relayProcess{t: t, cmd: cmd, in: in, lines: make(chan map[string]interface{}, 16)}
	cmd.Stderr = os.Stderr
	if err := cmd.Start(); err != nil {
		t.Fatal(err)
	}
	go func() {
		r := bufio.NewReader(out)
		for {
			line, err := r.ReadBytes('\n')
			var m map[string]interface{}
			if json.Unmarshal(line, &m) == nil {
				p.lines <- m
			}
			if err != nil {
				close(p.lines)
				return
			}
		}
	}()
	t.Cleanup(func() {
		_ = p.in.Close()
		done := make(chan struct{})
		go func() { _ = cmd.Wait(); close(done) }()
		select {
		case <-done:
		case <-time.After(15 * time.Second):
			_ = cmd.Process.Kill()
			<-done
		}
	})
	p.request("initialize", map[string]interface{}{"protocolVersion": mcpLegacyVersion})
	return p
}

func (p *relayProcess) request(method string, params interface{}) map[string]interface{} {
	p.t.Helper()
	p.seq++
	line, _ := json.Marshal(map[string]interface{}{"jsonrpc": "2.0", "id": p.seq, "method": method, "params": params})
	if _, err := p.in.Write(append(line, '\n')); err != nil {
		p.t.Errorf("write: %v", err)
		return nil
	}
	select {
	case m := <-p.lines:
		return m
	case <-time.After(30 * time.Second):
		p.t.Errorf("no answer to %s", method)
		return nil
	}
}

func (p *relayProcess) tool(name string, arguments map[string]interface{}) string {
	p.t.Helper()
	answer := p.request("tools/call", map[string]interface{}{"name": name, "arguments": arguments})
	result, _ := answer["result"].(map[string]interface{})
	content, _ := result["structuredContent"].(map[string]interface{})
	data, _ := json.Marshal(content["data"])
	if content == nil || result["isError"] != false {
		p.t.Errorf("%s: %v", name, answer)
	}
	return string(data)
}

// find searches the server's own folder.
func (p *relayProcess) find(pattern string) string {
	p.t.Helper()
	return p.tool("find_text", map[string]interface{}{"paths": []string{"."}, "pattern": []string{pattern}})
}

// env reads the server's own variable through a command line that a child runs.
func (p *relayProcess) env() string {
	p.t.Helper()
	return p.tool("os_query", map[string]interface{}{"action": "env",
		"args": map[string]interface{}{"match": "FILEDO_GW_MARK", "scope": "process"}})
}

// childProcesses counts the program's processes started by the given ones,
// without the engine, whose parent is the relay that started it.
func childProcesses(parents map[uint32]bool, engine uint32) (n int) {
	snap, err := windows.CreateToolhelp32Snapshot(windows.TH32CS_SNAPPROCESS, 0)
	if err != nil {
		return -1
	}
	defer windows.CloseHandle(snap)
	var e windows.ProcessEntry32
	e.Size = uint32(unsafe.Sizeof(e))
	for err := windows.Process32First(snap, &e); err == nil; err = windows.Process32Next(snap, &e) {
		if parents[e.ParentProcessID] && e.ProcessID != engine && strings.EqualFold(windows.UTF16ToString(e.ExeFile[:]), filepath.Base(filedoExe)) {
			n++
		}
	}
	return n
}

// gatewayTestControl asks the engine of a state folder for its status, or stops it.
func gatewayTestControl(stateDir string, shutdown bool) (*gateway.StatusPayload, error) {
	id, err := gateway.CurrentIdentity()
	if err != nil {
		return nil, err
	}
	h := &gatewayHost{opts: gatewayHostOptions{Version: version,
		PipePath: gateway.PipePathFor(id.UserSID, id.SessionID, id.Elevated, stateDir)}}
	r := &gatewayRelay{s: &mcpServer{}, pipePath: h.opts.PipePath, version: version, mode: gatewayModeControl}
	link, err := r.dial()
	if err != nil {
		return nil, err
	}
	defer r.close1(link)
	f := gateway.Frame{Type: gateway.TypeStatus, ID: "c"}
	if shutdown {
		f = gateway.Frame{Type: gateway.TypeShutdown, ID: "c", Shutdown: &gateway.ShutdownPayload{Force: true}}
	}
	if err := link.write(f); err != nil {
		return nil, err
	}
	_ = link.conn.SetReadDeadline(time.Now().Add(10 * time.Second))
	reader := gateway.NewFrameReader(link.conn, 0)
	for {
		reply, err := reader.ReadFrame()
		if err != nil || reply.ID == "c" {
			return reply.Status, err
		}
	}
}

func TestGatewayRelayTenServersShareOneEngine(t *testing.T) {
	stateDir := t.TempDir()
	if err := os.WriteFile(filepath.Join(stateDir, gateway.CLISettingsFileName),
		[]byte(`{"gateway":{"enabled":true,"idleShutdownSeconds":5}}`), 0o600); err != nil {
		t.Fatal(err)
	}
	var enginePID int
	t.Cleanup(func() {
		_, _ = gatewayTestControl(stateDir, true)
		if proc, err := windows.OpenProcess(windows.SYNCHRONIZE|windows.PROCESS_TERMINATE, false, uint32(enginePID)); err == nil {
			defer windows.CloseHandle(proc)
			if wait, _ := windows.WaitForSingleObject(proc, 20000); wait != windows.WAIT_OBJECT_0 {
				_ = windows.TerminateProcess(proc, 1)
				t.Error("the engine did not end")
			}
		}
	})
	const agents = 10
	var relays [agents]*relayProcess
	var wg sync.WaitGroup
	for i := range relays {
		dir := t.TempDir()
		if err := os.WriteFile(filepath.Join(dir, "note.txt"), []byte(fmt.Sprintf("marker agent%d\n", i)), 0o600); err != nil {
			t.Fatal(err)
		}
		wg.Add(1)
		go func(i int) {
			defer wg.Done()
			relays[i] = startRelayProcess(t, stateDir, dir, fmt.Sprintf("FILEDO_GW_MARK=agent%d", i))
		}(i)
	}
	wg.Wait()
	var status *gateway.StatusPayload
	waitFor(t, "ten agents on one engine", func() bool {
		st, err := gatewayTestControl(stateDir, false)
		status = st
		return err == nil && st != nil && st.ConnectedAgents == agents
	})
	enginePID = status.PID
	parents := map[uint32]bool{}
	for _, p := range relays {
		parents[uint32(p.cmd.Process.Pid)] = true
	}
	starts := func() (gatewayWorkerStats, *gateway.StatusPayload) {
		st, err := gatewayTestControl(stateDir, false)
		if err != nil || st == nil || st.PID != enginePID {
			t.Fatalf("one engine: %v %+v", err, st)
		}
		var caches gatewayStatusCaches
		if err := json.Unmarshal(st.Caches, &caches); err != nil {
			t.Fatal(err)
		}
		return caches.Workers, st
	}
	var workers gatewayWorkerStats
	var after *gateway.StatusPayload
	// A server counts as connected a moment before it has read the answer to its
	// hello, and runs a command itself until then: repeat until a whole round of
	// ten went through the engine.
	waitFor(t, "a round of ten through the shared workers", func() bool {
		before, _ := starts()
		for i := range relays {
			wg.Add(1)
			go func(i int) {
				defer wg.Done()
				for _, got := range []string{relays[i].find("marker"), relays[i].env()} {
					if !strings.Contains(got, fmt.Sprintf("agent%d", i)) || strings.Contains(got, fmt.Sprintf("agent%d", (i+1)%agents)) {
						t.Errorf("agent %d: %s", i, got)
					}
				}
			}(i)
		}
		wg.Wait()
		workers, after = starts()
		return t.Failed() || workers.Warm+workers.Cold >= before.Warm+before.Cold+agents
	})
	if n := childProcesses(parents, uint32(enginePID)); n != 0 {
		t.Errorf("relays keep %d workers of their own", n)
	}
	t.Logf("engine: private %d MB, working set %d MB, budget %d MB, workers %+v",
		after.Memory.PrivateMB, after.Memory.WorkingSetMB, after.Memory.BudgetMB, workers)
	// One agent leaves; the others are not touched.
	_ = relays[0].in.Close()
	waitFor(t, "nine agents", func() bool {
		st, err := gatewayTestControl(stateDir, false)
		return err == nil && st != nil && st.ConnectedAgents == agents-1
	})
	if got := relays[1].env(); !strings.Contains(got, "agent1") {
		t.Errorf("after one left: %s", got)
	}
	// The engine is stopped; every agent keeps working alone.
	if _, err := gatewayTestControl(stateDir, true); err != nil {
		t.Errorf("stop: %v", err)
	}
	if got := relays[2].env(); !strings.Contains(got, "agent2") {
		t.Errorf("after the engine stopped: %s", got)
	}
}
