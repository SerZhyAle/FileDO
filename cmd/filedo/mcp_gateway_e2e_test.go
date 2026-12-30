//go:build windows

package main

// The owner's five observations of the resident gateway (FILEDO-1925 section 6),
// each on real `filedo mcp` processes of the built program, with private state
// folders so no test meets a running engine or session host of the user.

import (
	"context"
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"reflect"
	"strings"
	"sync"
	"testing"
	"time"
	"unsafe"

	"golang.org/x/sys/windows"

	"filedo/gateway"
	"filedo/sessionhost"
	"filedo/statedir"
)

const e2eAgents = 10

func e2eStateDir(t *testing.T, enabled bool) string {
	t.Helper()
	dir := t.TempDir()
	settings := fmt.Sprintf(`{"gateway":{"enabled":%t,"idleShutdownSeconds":30}}`, enabled)
	if err := os.WriteFile(filepath.Join(dir, gateway.CLISettingsFileName), []byte(settings), 0o600); err != nil {
		t.Fatal(err)
	}
	return dir
}

// e2eStopEngine stops the engine of a state folder and waits for its process.
func e2eStopEngine(t *testing.T, stateDir string) {
	t.Helper()
	status, err := gatewayTestControl(stateDir, false)
	if err != nil || status == nil {
		return
	}
	proc, perr := windows.OpenProcess(windows.SYNCHRONIZE|windows.PROCESS_TERMINATE, false, uint32(status.PID))
	_, _ = gatewayTestControl(stateDir, true)
	if perr == nil {
		defer windows.CloseHandle(proc)
		if wait, _ := windows.WaitForSingleObject(proc, 20000); wait != windows.WAIT_OBJECT_0 {
			_ = windows.TerminateProcess(proc, 1)
			t.Error("the engine did not end")
		}
	}
}

func e2eStart(t *testing.T, stateDir, cwd string, n int) []*relayProcess {
	t.Helper()
	out := make([]*relayProcess, n)
	var wg sync.WaitGroup
	for i := range out {
		wg.Add(1)
		go func(i int) {
			defer wg.Done()
			out[i] = startRelayProcess(t, stateDir, cwd, "FILEDO_GW_MARK=same")
		}(i)
	}
	wg.Wait()
	return out
}

func e2eEach(servers []*relayProcess, do func(*relayProcess)) {
	var wg sync.WaitGroup
	for _, s := range servers {
		wg.Add(1)
		go func(s *relayProcess) {
			defer wg.Done()
			do(s)
		}(s)
	}
	wg.Wait()
}

func e2ePIDs(servers []*relayProcess) map[uint32]bool {
	pids := map[uint32]bool{}
	for _, s := range servers {
		pids[uint32(s.cmd.Process.Pid)] = true
	}
	return pids
}

// e2eChildren lists the program's processes started by the given ones.
func e2eChildren(parents map[uint32]bool) (pids []uint32) {
	snap, err := windows.CreateToolhelp32Snapshot(windows.TH32CS_SNAPPROCESS, 0)
	if err != nil {
		return nil
	}
	defer windows.CloseHandle(snap)
	var e windows.ProcessEntry32
	e.Size = uint32(unsafe.Sizeof(e))
	for err := windows.Process32First(snap, &e); err == nil; err = windows.Process32Next(snap, &e) {
		if parents[e.ParentProcessID] && strings.EqualFold(windows.UTF16ToString(e.ExeFile[:]), filepath.Base(filedoExe)) {
			pids = append(pids, e.ProcessID)
		}
	}
	return pids
}

// e2ePrivateMB sums the private memory of the processes.
func e2ePrivateMB(t *testing.T, pids map[uint32]bool) (total uint64) {
	t.Helper()
	type counters struct {
		cb, faults                                                                            uint32
		peakWS, ws, peakPaged, paged, peakNonPaged, nonPaged, pagefile, peakPagefile, private uintptr
	}
	get := windows.NewLazySystemDLL("kernel32.dll").NewProc("K32GetProcessMemoryInfo")
	for pid := range pids {
		h, err := windows.OpenProcess(windows.PROCESS_QUERY_LIMITED_INFORMATION, false, pid)
		if err != nil {
			continue // ended meanwhile
		}
		var c counters
		c.cb = uint32(unsafe.Sizeof(c))
		if ok, _, _ := get.Call(uintptr(h), uintptr(unsafe.Pointer(&c)), uintptr(c.cb)); ok != 0 {
			total += uint64(c.private)
		}
		_ = windows.CloseHandle(h)
	}
	return total >> 20
}

// e2eChildTimes runs a command line in a child several times and returns the mean.
func e2eChildTimes(s *relayProcess) time.Duration {
	const calls = 20
	start := time.Now()
	for range calls {
		s.env()
	}
	return time.Since(start) / calls
}

// e2eStable drops what differs between two runs of the same call.
func e2eStable(v interface{}) interface{} {
	switch x := v.(type) {
	case map[string]interface{}:
		out := map[string]interface{}{}
		for k, val := range x {
			switch k {
			case "elapsedMs", "startedAt", "finishedAt", "pid", "parentPid", "runId":
				continue
			}
			out[k] = e2eStable(val)
		}
		return out
	case []interface{}:
		out := make([]interface{}, len(x))
		for i := range x {
			out[i] = e2eStable(x[i])
		}
		return out
	}
	return v
}

func e2eAnswer(s *relayProcess, name string, arguments map[string]interface{}) interface{} {
	answer := s.request("tools/call", map[string]interface{}{"name": name, "arguments": arguments})
	result, _ := answer["result"].(map[string]interface{})
	return e2eStableAnswer(name, result, answer["error"])
}

func e2eStableAnswer(name string, result map[string]interface{}, rpcError interface{}) interface{} {
	stable := e2eStable(map[string]interface{}{
		"isError": result["isError"], "content": result["structuredContent"], "error": rpcError,
	}).(map[string]interface{})
	if name == "read_text" {
		// The two calls can see different peers even when the file is identical.
		content, _ := stable["content"].(map[string]interface{})
		data, _ := content["data"].(map[string]interface{})
		delete(data, "otherSessions")
		delete(data, "otherSessionHint")
	}
	return stable
}

func TestGatewayE2EReadTextComparison(t *testing.T) {
	answer := func(name, text, version, peer string) interface{} {
		data := map[string]interface{}{"text": text, "version": version}
		if peer != "" {
			data["otherSessions"] = []interface{}{map[string]interface{}{"session": peer}}
			data["otherSessionHint"] = "Read by " + peer
		}
		result := map[string]interface{}{"structuredContent": map[string]interface{}{"data": data}}
		return e2eStableAnswer(name, result, nil)
	}
	want := answer("read_text", "note", "v1", "alone")
	for _, peer := range []string{"shared", ""} {
		if !reflect.DeepEqual(want, answer("read_text", "note", "v1", peer)) {
			t.Errorf("peer %q changed the read comparison", peer)
		}
	}
	if reflect.DeepEqual(want, answer("read_text", "changed", "v1", "alone")) ||
		reflect.DeepEqual(want, answer("read_text", "note", "v2", "alone")) {
		t.Error("read comparison lost text or version differences")
	}
	if reflect.DeepEqual(answer("list", "note", "v1", "alone"), answer("list", "note", "v1", "shared")) {
		t.Error("read normalization affected another tool")
	}
}

func e2eFixture(t *testing.T) string {
	t.Helper()
	dir := t.TempDir()
	if err := os.WriteFile(filepath.Join(dir, "note.txt"), []byte("marker one\nmarker two\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	return dir
}

func e2eRoundThroughEngine(t *testing.T, stateDir string, servers []*relayProcess) *gateway.StatusPayload {
	t.Helper()
	count := func() (uint64, *gateway.StatusPayload) {
		st, err := gatewayTestControl(stateDir, false)
		if err != nil || st == nil {
			t.Fatalf("status: %v", err)
		}
		var caches gatewayStatusCaches
		if err := json.Unmarshal(st.Caches, &caches); err != nil {
			t.Fatal(err)
		}
		return caches.Workers.Warm + caches.Workers.Cold, st
	}
	var st *gateway.StatusPayload
	waitFor(t, "a whole round through the engine", func() bool {
		before, _ := count()
		e2eEach(servers, func(s *relayProcess) { s.env() })
		var after uint64
		after, st = count()
		return t.Failed() || after >= before+uint64(len(servers))
	})
	return st
}

func TestGatewayE2EMemoryAndAnswers(t *testing.T) {
	work := e2eFixture(t)

	alone := e2eStart(t, e2eStateDir(t, false), work, e2eAgents)
	e2eEach(alone, func(s *relayProcess) { s.env() })
	waitFor(t, "the spares of standalone servers", func() bool { return len(e2eChildren(e2ePIDs(alone))) >= 2*e2eAgents })
	tree := e2ePIDs(alone)
	for _, pid := range e2eChildren(e2ePIDs(alone)) {
		tree[pid] = true
	}
	aloneProcesses, aloneMB := len(tree), e2ePrivateMB(t, tree)
	aloneTime := e2eChildTimes(alone[0])

	stateDir := e2eStateDir(t, true)
	t.Cleanup(func() { e2eStopEngine(t, stateDir) })
	shared := e2eStart(t, stateDir, work, e2eAgents)
	waitFor(t, "ten agents on one engine", func() bool {
		st, err := gatewayTestControl(stateDir, false)
		return err == nil && st != nil && st.ConnectedAgents == e2eAgents
	})
	// 1 and 2: one engine, ten agent servers without workers of their own.
	status := e2eRoundThroughEngine(t, stateDir, shared)
	engine := map[uint32]bool{uint32(status.PID): true}
	workers := e2eChildren(engine)
	for _, pid := range e2eChildren(e2ePIDs(shared)) {
		if int(pid) != status.PID {
			t.Errorf("an agent server keeps a worker of its own: %d", pid)
		}
	}
	tree = e2ePIDs(shared)
	tree[uint32(status.PID)] = true
	for _, pid := range workers {
		tree[pid] = true
	}
	sharedProcesses, sharedMB := len(tree), e2ePrivateMB(t, tree)
	sharedTime := e2eChildTimes(shared[0])
	t.Logf("%d agents standalone: %d processes, %d MB private, child call %s", e2eAgents, aloneProcesses, aloneMB, aloneTime)
	t.Logf("%d agents shared:     %d processes, %d MB private, child call %s", e2eAgents, sharedProcesses, sharedMB, sharedTime)
	if sharedMB >= aloneMB*2/3 || sharedProcesses >= aloneProcesses {
		t.Errorf("sharing saves too little: %d MB in %d processes against %d MB in %d", sharedMB, sharedProcesses, aloneMB, aloneProcesses)
	}
	out, code := gatewayCLI(t, stateDir, "gateway", "status", "--json", "nohist")
	for _, want := range []string{`"connectedAgents":10`, `"budgetMB":512`, `"privateMB":`, `"warmStarts":`, `"coldStarts":`} {
		if code != 0 || !strings.Contains(out, want) {
			t.Errorf("gateway status misses %s: %d %s", want, code, out)
		}
	}

	// 3: small operations start no process at all, here or in the engine.
	before, _ := gatewayTestControl(stateDir, false)
	note := map[string]interface{}{"path": "note.txt"}
	read := map[string]interface{}{"files": []interface{}{note}}
	start := time.Now()
	for range 5 {
		e2eEach(shared, func(s *relayProcess) {
			s.tool("list", map[string]interface{}{"path": "."})
			s.tool("file_info", note)
			s.tool("checksum", note)
			s.tool("read_text", read)
		})
	}
	t.Logf("200 small calls of ten agents: %s", time.Since(start))
	after, _ := gatewayTestControl(stateDir, false)
	if string(before.Caches) != string(after.Caches) {
		t.Errorf("a small call started a worker: %s -> %s", before.Caches, after.Caches)
	}
	for _, pid := range e2eChildren(e2ePIDs(shared)) {
		if int(pid) != status.PID {
			t.Errorf("a small call left a process: %d", pid)
		}
	}

	// 4: switched off, the answers are the same.
	for name, arguments := range map[string]map[string]interface{}{
		"list": {"path": "."}, "file_info": note, "checksum": note, "read_text": read,
		"find_text": {"paths": []interface{}{"."}, "pattern": []interface{}{"marker"}},
		"compare":   {"source": "note.txt", "destination": "note.txt"},
		"os_query":  {"action": "env", "args": map[string]interface{}{"match": "FILEDO_GW_MARK", "scope": "process"}},
		"exists":    {"paths": []interface{}{"note.txt", "absent.txt"}},
	} {
		want, got := e2eAnswer(alone[1], name, arguments), e2eAnswer(shared[1], name, arguments)
		if !reflect.DeepEqual(want, got) {
			t.Errorf("%s differs:\nalone  %v\nshared %v", name, want, got)
		}
	}

	// 5: a worker killed under a call disturbs nobody.
	waiting := make(chan interface{}, 1)
	go func() {
		waiting <- e2eAnswer(shared[2], "wait", map[string]interface{}{"path": "later.txt", "exists": true, "timeout": "30s"})
	}()
	waitFor(t, "the waiting worker", func() bool {
		st, err := gatewayTestControl(stateDir, false)
		return err == nil && st.ActiveOperations > 0
	})
	for _, pid := range e2eChildren(engine) {
		if proc, err := windows.OpenProcess(windows.PROCESS_TERMINATE, false, pid); err == nil {
			_ = windows.TerminateProcess(proc, 1)
			_ = windows.CloseHandle(proc)
		}
	}
	select {
	case got := <-waiting:
		t.Logf("the call of the killed worker answered: %v", got)
	case <-time.After(15 * time.Second):
		t.Fatal("the call of the killed worker never answered")
	}
	e2eEach(shared, func(s *relayProcess) {
		if got := s.env(); !strings.Contains(got, "same") {
			t.Errorf("after a killed worker: %s", got)
		}
	})
	if st, err := gatewayTestControl(stateDir, false); err != nil || st.PID != status.PID || st.ConnectedAgents != e2eAgents {
		t.Errorf("the engine after a killed worker: %v %+v", err, st)
	}

	// The session host is the same process, and stop ends it.
	t.Setenv(statedir.EnvOverride, stateDir)
	off := false
	client, err := sessionhost.NewClient(sessionhost.ClientOptions{AutoStart: &off})
	if err != nil {
		t.Fatal(err)
	}
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	// An elevated engine leaves the sessions to a host of their own.
	if ping, err := client.Ping(ctx); !gateway.CurrentElevated() && (err != nil || ping.HostPID != status.PID) {
		t.Errorf("session host: %v, process %d, engine %d", err, ping.HostPID, status.PID)
	}
	proc, err := windows.OpenProcess(windows.SYNCHRONIZE, false, uint32(status.PID))
	if err != nil {
		t.Fatal(err)
	}
	defer windows.CloseHandle(proc)
	if data := gatewayCLIData(t, stateDir, "gateway", "stop", "--json", "nohist"); data["processExited"] != true {
		t.Errorf("stop: %v", data)
	}
	if wait, _ := windows.WaitForSingleObject(proc, 1000); wait != windows.WAIT_OBJECT_0 {
		t.Error("the unified process is still there")
	}
	e2eEach(shared, func(s *relayProcess) {
		if got := s.env(); !strings.Contains(got, "same") {
			t.Errorf("after stop: %s", got)
		}
	})
}
