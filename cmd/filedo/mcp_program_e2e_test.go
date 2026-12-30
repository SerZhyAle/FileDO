//go:build windows

package main

import (
	"context"
	"encoding/json"
	"os"
	"path/filepath"
	"slices"
	"strconv"
	"strings"
	"testing"
	"time"

	"golang.org/x/sys/windows/registry"

	"filedo/statedir"
	"filedo/supervise"
)

// End-to-end checks of the program gateway (FILEDO-1970, child 6/6 of FILEDO-1920). Every step goes through the
// protocol: one JSON-RPC line into the server's handler, one answer line out, as an agent meets it. The server is
// in this process because the policy key can only be redirected here; the shipped program has no such switch.
// The narrow cases live in the tests of each part; these hold the owner's acceptance observations.

type e2eMCP struct {
	t        *testing.T
	s        *mcpServer
	ch       chan map[string]interface{}
	stateDir string
	runsDir  string
	id       int
}

func newE2EMCP(t *testing.T, pool func() *remoteMCPPool) *e2eMCP {
	t.Helper()
	stateDir := t.TempDir()
	t.Setenv(statedir.EnvOverride, stateDir)
	runsDir, err := supervise.RunsDir()
	if err != nil {
		t.Fatalf("RunsDir: %v", err)
	}
	s, ch := newTestInProcMcpServer(t, pool)
	s.exe = filedoExe
	return &e2eMCP{t: t, s: s, ch: ch, stateDir: stateDir, runsDir: runsDir}
}

// rpc sends one request line and returns the result of its answer.
func (c *e2eMCP) rpc(method string, params map[string]interface{}) map[string]interface{} {
	c.t.Helper()
	c.id++
	params["_meta"] = map[string]interface{}{mcpMetaVersion: mcpCurrentVersion, mcpMetaCapabilities: map[string]interface{}{}}
	line, err := json.Marshal(map[string]interface{}{"jsonrpc": "2.0", "id": c.id, "method": method, "params": params})
	if err != nil {
		c.t.Fatal(err)
	}
	c.s.handle(line)
	for {
		m := waitMcpMsg(c.t, c.ch)
		if m["id"] != float64(c.id) {
			continue
		}
		result, ok := m["result"].(map[string]interface{})
		if !ok {
			c.t.Fatalf("%s: no result in %v", method, m)
		}
		return result
	}
}

// call runs one function and returns its structured answer and the protocol's isError.
func (c *e2eMCP) call(name string, arguments map[string]interface{}) (map[string]interface{}, bool) {
	c.t.Helper()
	result := c.rpc("tools/call", map[string]interface{}{"name": name, "arguments": arguments})
	answer, ok := result["structuredContent"].(map[string]interface{})
	if !ok {
		c.t.Fatalf("%s: no structuredContent in %v", name, result)
	}
	isError, _ := result["isError"].(bool)
	return answer, isError
}

func (c *e2eMCP) toolNames() []string {
	c.t.Helper()
	var names []string
	for _, raw := range c.rpc("tools/list", map[string]interface{}{})["tools"].([]interface{}) {
		names = append(names, raw.(map[string]interface{})["name"].(string))
	}
	return names
}

// stream reads one output chunk of a background run through background_run.
func (c *e2eMCP) stream(id int, stream string, offset, maxBytes int, wait string) map[string]interface{} {
	c.t.Helper()
	args := map[string]interface{}{"id": id, "stream": stream, "offset": offset, "maxBytes": maxBytes}
	if wait != "" {
		args["wait"] = wait
	}
	answer, isError := c.call(mcpBackgroundRunToolName, args)
	if isError {
		c.t.Fatalf("background_run stream: %v", answer)
	}
	return answer
}

// startBackground starts the helper in one of its modes as a background run and returns its id.
func (c *e2eMCP) startBackground(work string, env map[string]interface{}) int {
	c.t.Helper()
	answer, isError := c.call(mcpProgramToolName, map[string]interface{}{
		"program": os.Args[0], "args": helperArgs(), "cwd": work, "env": env, "background": true,
	})
	if isError || answer["status"] != "running" {
		c.t.Fatalf("background start: isError=%v answer=%v", isError, answer)
	}
	id := int(answer["id"].(float64))
	c.t.Cleanup(func() {
		ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
		defer cancel()
		_, _ = supervise.CancelRun(ctx, id)
	})
	return id
}

func TestMcpProgramE2EDisabledByDefault(t *testing.T) {
	if mcpProgramHive != registry.LOCAL_MACHINE || mcpProgramKeyPath != `Software\FileDO\McpPrograms` {
		t.Fatalf("the shipped policy key is %q", mcpProgramKeyPath)
	}
	testMCPProgramKey(t, "") // a key without a Mode value is the state of a computer nobody has switched on
	testMCPScriptKey(t, false)
	c := newE2EMCP(t, nil)
	marker := filepath.Join(t.TempDir(), "ran")

	for _, name := range c.toolNames() {
		if name == mcpProgramToolName || name == mcpProgramChainToolName {
			t.Fatalf("%s is listed while the gateway is off", name)
		}
	}
	env := map[string]interface{}{mcpChainHelperEnv: "echo", mcpChainMarkerEnv: marker}
	program := map[string]interface{}{"program": os.Args[0], "args": chainHelperArgs(), "env": env}
	background := map[string]interface{}{"program": os.Args[0], "args": chainHelperArgs(), "env": env, "background": true}
	step := map[string]interface{}{"kind": "program", "program": os.Args[0], "args": chainHelperArgs(), "env": env}
	for _, tc := range []struct {
		tool string
		args map[string]interface{}
	}{
		{mcpProgramToolName, program},
		{mcpProgramToolName, background},
		{mcpProgramChainToolName, map[string]interface{}{"steps": []interface{}{step}}},
	} {
		answer, isError := c.call(tc.tool, tc.args)
		if !isError || answer["exitCode"] != float64(12) || answer["reason"] != reasonSwitchOff {
			t.Fatalf("%s: want switch-off exit 12, got isError=%v answer=%v", tc.tool, isError, answer)
		}
		message, _ := answer["message"].(string)
		for _, want := range []string{`HKLM\` + mcpProgramKeyPath, "disabled", "approved-list", "rules", "full-local"} {
			if !strings.Contains(message, want) {
				t.Errorf("%s: message %q misses %q", tc.tool, message, want)
			}
		}
	}
	assertFileNotExists(t, marker, "no process may start while the gateway is off")
	if left, _ := filepath.Glob(filepath.Join(c.runsDir, "*.json")); len(left) != 0 {
		t.Fatalf("a refused call left run records: %v", left)
	}
	if history := string(rawTestHistory(t, c.stateDir)); !strings.Contains(history, reasonSwitchOff) {
		t.Fatalf("the refusal is not in history: %s", history)
	}
}

func TestMcpProgramE2EEnabledModesRunAndMaskHistory(t *testing.T) {
	const secret = "E2eSecretValue31337"
	t.Setenv("FILEDO_TEST_E2E_SECRET", secret)
	testMCPScriptKey(t, false)
	work := t.TempDir()
	special := []string{"two words", `"two words"`, `&|<>^$()`, `%PATH%`, `trailing\`, secret}

	for _, mode := range []string{"approved-list", "rules", "full-local"} {
		t.Run(mode, func(t *testing.T) {
			key := testMCPProgramKey(t, mode)
			if mode != "full-local" {
				testMCPProgramAddRule(t, key, "helper", "allow", os.Args[0], 10, true, []string{work}, 30)
			}
			c := newE2EMCP(t, nil)
			names := c.toolNames()
			if !slices.Contains(names, mcpProgramToolName) || !slices.Contains(names, mcpProgramChainToolName) {
				t.Fatalf("the gateway functions are not listed: %v", names)
			}
			answer, isError := c.call(mcpProgramToolName, map[string]interface{}{
				"program": os.Args[0],
				"args":    helperArgs(special...),
				"cwd":     work,
				"stdin":   "first\nsecond",
				"env": map[string]interface{}{
					mcpProgramHelperEnv: "echo", mcpProgramExitEnv: "5", mcpProgramEnvKeysEnv: "FILEDO_TEST_E2E_SECRET",
				},
				"secretEnv": []string{"FILEDO_TEST_E2E_SECRET"},
			})
			data, _ := answer["data"].(map[string]interface{})
			if isError || answer["status"] != "defect" || data["exitCode"] != float64(5) {
				t.Fatalf("want the program's exit code 5, got isError=%v answer=%v", isError, answer)
			}
			var echoed struct {
				Args  []string          `json:"args"`
				Stdin string            `json:"stdin"`
				Env   map[string]string `json:"env"`
			}
			if err := json.Unmarshal([]byte(data["output"].(string)), &echoed); err != nil {
				t.Fatalf("helper output %q: %v", data["output"], err)
			}
			if !slices.Equal(echoed.Args, special) || echoed.Stdin != "first\nsecond" || echoed.Env["FILEDO_TEST_E2E_SECRET"] != secret {
				t.Fatalf("the program got args=%q stdin=%q env=%v", echoed.Args, echoed.Stdin, echoed.Env)
			}
			history := string(rawTestHistory(t, c.stateDir))
			if !strings.Contains(history, mcpProgramCommand) || !strings.Contains(history, "***") {
				t.Fatalf("the run is not in history with its secret masked: %s", history)
			}
			if strings.Contains(history, secret) {
				t.Fatalf("the secret is in history: %s", history)
			}
		})
	}
}

func TestMcpProgramE2EDetachedStreamAndCleanStop(t *testing.T) {
	testMCPProgramDetachedExe(t)
	testMCPProgramKey(t, "full-local")
	work := t.TempDir()
	c := newE2EMCP(t, nil)
	marker := filepath.Join(work, "release")
	want := "part-1\n" + strings.Repeat("S", 70*1024) + "\npart-2\n" // what the helper's "stream" mode prints

	id := c.startBackground(work, map[string]interface{}{mcpProgramHelperEnv: "stream", mcpProgramMarkerEnv: marker})
	t.Cleanup(func() { _ = os.WriteFile(marker, []byte("go"), 0o600) })

	// While the program waits for the marker: one capped chunk, then a small read at an offset of the caller's.
	var got strings.Builder
	first := c.stream(id, "stdout", 0, 128*1024, "10s")
	chunk := first["chunk"].(string)
	if chunk == "" || len(chunk) > supervise.MaxOutputChunkBytes || first["nextOffset"] != float64(len(chunk)) || first["eof"] == true {
		t.Fatalf("first chunk: len=%d nextOffset=%v eof=%v", len(chunk), first["nextOffset"], first["eof"])
	}
	got.WriteString(chunk)
	if middle := c.stream(id, "stdout", 3, 16, ""); middle["chunk"] != want[3:19] || middle["nextOffset"] != float64(19) {
		t.Fatalf("read at offset 3: %v", middle)
	}
	if err := os.WriteFile(marker, []byte("go"), 0o600); err != nil {
		t.Fatal(err)
	}
	for i, offset := 0, len(chunk); i < 40; i++ {
		next := c.stream(id, "stdout", offset, supervise.MaxOutputChunkBytes, "2s")
		got.WriteString(next["chunk"].(string))
		offset = int(next["nextOffset"].(float64))
		if next["eof"] == true && next["hasMore"] == false {
			break
		}
	}
	if got.String() != want {
		t.Fatalf("the chunks make %d bytes, want %d", got.Len(), len(want))
	}
	if errOut := c.stream(id, "stderr", 0, 4096, ""); errOut["chunk"] != "stream-err\n" {
		t.Fatalf("stderr chunk %q", errOut["chunk"])
	}

	id = c.startBackground(work, map[string]interface{}{mcpProgramHelperEnv: "grandchild"})
	line := strings.TrimSpace(c.stream(id, "stdout", 0, 4096, "10s")["chunk"].(string))
	grandchild, err := strconv.Atoi(strings.TrimPrefix(line, "GRANDCHILD_PID="))
	if err != nil || grandchild <= 0 || !isProcessAlive(uint32(grandchild)) {
		t.Fatalf("no live grandchild from %q: %v", line, err)
	}
	run, err := supervise.LoadRun(id)
	if err != nil {
		t.Fatal(err)
	}
	if stopped, _ := c.call(mcpBackgroundRunToolName, map[string]interface{}{"id": id, "cancel": true, "wait": "8s"}); stopped["status"] != "cancelled" {
		t.Fatalf("cancel answered %v", stopped)
	}
	alive := func() bool {
		return isProcessAlive(uint32(grandchild)) || (run.SupervisorPID > 0 && isProcessAlive(uint32(run.SupervisorPID)))
	}
	for deadline := time.Now().Add(3 * time.Second); alive() && time.Now().Before(deadline); {
		time.Sleep(25 * time.Millisecond)
	}
	if alive() {
		t.Fatalf("processes of the stopped run are left: grandchild=%d supervisor=%d", grandchild, run.SupervisorPID)
	}
}

func TestMcpProgramE2ETwoStepChain(t *testing.T) {
	testMCPProgramKey(t, "full-local")
	work := t.TempDir()
	c := newE2EMCP(t, nil)
	const payload = `two words & | < > ^ $ ( ) " '`
	step := func(id string, args []interface{}, env map[string]interface{}) map[string]interface{} {
		return map[string]interface{}{"id": id, "kind": "program", "program": os.Args[0], "args": args, "env": env}
	}

	second := step("second", chainHelperArgsWithRefs(map[string]interface{}{"from": "prev.stdout"}),
		map[string]interface{}{mcpChainHelperEnv: "echo"})
	second["stdinFrom"] = "prev.stdout"
	answer, isError := c.call(mcpProgramChainToolName, map[string]interface{}{"cwd": work, "steps": []interface{}{
		step("first", chainHelperArgs(), map[string]interface{}{mcpChainHelperEnv: "emit-raw", mcpChainPayloadEnv: payload}),
		second,
	}})
	if isError || answer["exitCode"] != float64(0) {
		t.Fatalf("chain: isError=%v answer=%v", isError, answer)
	}
	output := answer["data"].(map[string]interface{})["steps"].([]interface{})[1].(map[string]interface{})["output"].(string)
	var echoed struct {
		Args  []string `json:"args"`
		Stdin string   `json:"stdin"`
		PPID  int      `json:"ppid"`
	}
	if err := json.Unmarshal([]byte(output), &echoed); err != nil {
		t.Fatalf("step 2 output %q: %v", output, err)
	}
	if !slices.Equal(echoed.Args, []string{payload}) || echoed.Stdin != payload+"\n" {
		t.Fatalf("step 2 got args=%q stdin=%q", echoed.Args, echoed.Stdin)
	}
	if echoed.PPID != os.Getpid() {
		t.Fatalf("step 2 was started by process %d, not by the server %d: something stood between", echoed.PPID, os.Getpid())
	}

	marker := filepath.Join(work, "second-ran")
	answer, _ = c.call(mcpProgramChainToolName, map[string]interface{}{"cwd": work, "steps": []interface{}{
		step("first", chainHelperArgs(), map[string]interface{}{mcpChainHelperEnv: "emit-raw", mcpChainExitEnv: "3"}),
		step("second", chainHelperArgs(), map[string]interface{}{mcpChainHelperEnv: "echo", mcpChainMarkerEnv: marker}),
	}})
	data := answer["data"].(map[string]interface{})
	if answer["status"] != "defect" || data["failedStep"] != float64(1) || data["executedSteps"] != float64(1) {
		t.Fatalf("a failing first step: %v", answer)
	}
	assertFileNotExists(t, marker, "step 2 must not start after step 1 failed")
}

func TestMcpProgramE2ERemoteGuardsBeforeForwarding(t *testing.T) {
	now := time.Date(2026, 12, 29, 12, 0, 0, 0, time.UTC)
	testHostHookSetNow(t, now)
	testHostHookSetProbe(t, func(int) (deviceLeaseProcessProbe, error) {
		return deviceLeaseProcessProbe{Running: true, HasStart: true, StartedAt: now.Add(-5 * time.Minute), StartTicks: 111}, nil
	})
	t.Setenv("FILEDO_AGENT_ID", "sess-caller")
	testMCPProgramKey(t, "full-local")

	fake := &fakePipeRemote{tools: []string{"exists", "run_program", "run_chain", "background_run"}}
	c := newE2EMCP(t, func() *remoteMCPPool { return fake.newPool(t, resolveRemoteTarget) })
	leases := t.TempDir()
	testMCPProgramWriteSettings(t, c.stateDir, leases, "", []remoteHost{
		{Name: "BoxBusy", SSH: "box-busy", Kind: remoteHostKindWindows, LeaseKey: "node:BoxBusy"},
		{Name: "BoxGuarded", SSH: "box-guarded", Kind: remoteHostKindWindows, ReadOnly: []string{`D:\Protected`}},
		{Name: "BoxFree", SSH: "box-free", Kind: remoteHostKindWindows},
	})
	testHostHookWriteLease(t, leases, map[string]interface{}{
		"schema": 1, "id": "node:BoxBusy", "sessionId": "sess-other", "ownerPid": 9001, "ownerPidStartTicks": 111,
		"claimedAt": now.Add(-10 * time.Minute).UnixMilli(), "lastSeenAt": now.Add(-time.Minute).UnixMilli(),
	}, "node:BoxBusy")

	answer, isError := c.call(mcpProgramToolName, map[string]interface{}{"host": "BoxBusy", "program": "tool.exe"})
	if !isError || answer["reason"] != reasonConflict {
		t.Fatalf("another holder's lease: %v", answer)
	}
	answer, isError = c.call(mcpProgramToolName, map[string]interface{}{"host": "BoxGuarded", "program": "tool.exe", "cwd": `D:\Protected\Work`})
	if !isError || answer["reason"] != reasonRemoteReadOnly {
		t.Fatalf("a read-only working folder: %v", answer)
	}
	if n := fake.callCount(mcpProgramToolName); n != 0 {
		t.Fatalf("%d refused runs reached the remote computer", n)
	}

	args := []string{"two words", `&|<>^$()`}
	answer, isError = c.call(mcpProgramToolName, map[string]interface{}{"host": "BoxFree", "program": "tool.exe", "args": args})
	if isError || answer["host"] != "BoxFree" {
		t.Fatalf("a free computer: %v", answer)
	}
	forwarded, ok := fake.lastCall(mcpProgramToolName)
	var sent []string
	if !ok || json.Unmarshal(forwarded.Args["args"], &sent) != nil || !slices.Equal(sent, args) || forwarded.Args["host"] != nil {
		t.Fatalf("forwarded call: %v args=%q", forwarded.Args, sent)
	}
	if history := string(rawTestHistory(t, c.stateDir)); !strings.Contains(history, "BoxFree") || !strings.Contains(history, "BoxBusy") {
		t.Fatalf("history does not name the computers: %s", history)
	}
}

func TestMcpProgramE2EOlderFunctionsAreIntact(t *testing.T) {
	constant, err := mcpToolList()
	if err != nil {
		t.Fatal(err)
	}
	var want []string
	for _, tool := range constant {
		want = append(want, tool.name)
	}

	testMCPProgramKey(t, "disabled")
	testMCPScriptKey(t, false)
	c := newE2EMCP(t, nil)
	if names := c.toolNames(); !slices.Equal(names, want) {
		t.Fatalf("with both switches off the list is %v, want %v", names, want)
	}

	scripts := testMCPScriptKey(t, true)
	project, ran := testMCPScriptProject(t)
	testMCPScriptAdd(t, scripts, "demo", project, "echo.ps1", true, "fixed")
	want = append(want, mcpScriptToolName)
	if names := c.toolNames(); !slices.Equal(names, want) {
		t.Fatalf("with only scripts on the list is %v, want %v", names, want)
	}
	testMCPProgramKey(t, "full-local")
	want = append(want, mcpProgramToolName, mcpProgramChainToolName)
	if names := c.toolNames(); !slices.Equal(names, want) {
		t.Fatalf("with both switches on the list is %v, want %v", names, want)
	}

	answer, isError := c.call(mcpScriptToolName, map[string]interface{}{"action": "demo", "args": []string{"two words"}})
	data, _ := answer["data"].(map[string]interface{})
	if isError || data["exitCode"] != float64(3) || data["output"] != "arg=fixed\narg=two words" {
		t.Fatalf("run_script: isError=%v answer=%v", isError, answer)
	}
	if _, err := os.Stat(ran); err != nil {
		t.Fatalf("the approved script did not run: %v", err)
	}
	if answer, isError = c.call("exists", map[string]interface{}{"paths": []string{ran}}); isError || answer["exitCode"] != float64(0) {
		t.Fatalf("exists: %v", answer)
	}
}
