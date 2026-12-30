//go:build windows

package main

import (
	"bufio"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io/fs"
	"os"
	"os/exec"
	"path/filepath"
	"reflect"
	"slices"
	"strings"
	"testing"
	"time"

	"golang.org/x/sys/windows"

	"filedo/statedir"
	"filedo/supervise"
)

func testMCPBgServer(t *testing.T) (*mcpServer, string) {
	t.Helper()
	t.Setenv(statedir.EnvOverride, t.TempDir())
	runsDir, err := supervise.RunsDir()
	if err != nil {
		t.Fatalf("RunsDir: %v", err)
	}
	return &mcpServer{
		exe:        os.Args[0],
		stopDir:    t.TempDir(),
		slots:      make(chan struct{}, 2),
		running:    map[*mcpCall]bool{},
		remoteDone: make(chan struct{}),
	}, runsDir
}

func testMCPBgNewCall(id string) *mcpCall {
	return &mcpCall{
		key:    id,
		cancel: make(chan struct{}),
	}
}

func testMCPBgWriteRun(t *testing.T, rec supervise.Record, stdout, stderr string) supervise.Record {
	t.Helper()
	dir, err := supervise.RunsDir()
	if err != nil {
		t.Fatalf("RunsDir: %v", err)
	}
	if rec.Config.LogPath == "" {
		rec.Config.LogPath = filepath.Join(dir, fmt.Sprintf("%d.log", rec.ID))
	}
	if rec.Config.ErrLogPath == "" {
		rec.Config.ErrLogPath = filepath.Join(dir, fmt.Sprintf("%d.err.log", rec.ID))
	}
	if err := os.WriteFile(rec.Config.LogPath, []byte(stdout), 0o600); err != nil {
		t.Fatalf("write log: %v", err)
	}
	if stderr != "" {
		if err := os.WriteFile(rec.Config.ErrLogPath, []byte(stderr), 0o600); err != nil {
			t.Fatalf("write err log: %v", err)
		}
	}
	b, err := json.MarshalIndent(rec, "", "  ")
	if err != nil {
		t.Fatalf("marshal record: %v", err)
	}
	if err := os.WriteFile(filepath.Join(dir, fmt.Sprintf("%d.json", rec.ID)), b, 0o600); err != nil {
		t.Fatalf("write record: %v", err)
	}
	return rec
}

func TestMCPBackgroundSchemaAndRejections(t *testing.T) {
	tools := testMCPBgTools(t)
	wantBG := []string{"copy", "move", "copy_batch", "move_batch", "delete", "compare", "checksum", "sizes", "find_text"}
	for name, tool := range tools {
		props := tool.inputSchema["properties"].(map[string]interface{})
		prop, has := props["background"]
		if has != slices.Contains(wantBG, name) {
			t.Errorf("%s: background present=%v, want %v", name, has, slices.Contains(wantBG, name))
		}
		if has {
			m := prop.(map[string]interface{})
			if m["type"] != "boolean" {
				t.Errorf("%s: background type=%v, want boolean", name, m["type"])
			}
			if _, err := tool.arguments(json.RawMessage(`{"background":true}`)); err != nil {
				t.Errorf("%s: arguments rejected background:true: %v", name, err)
			}
		} else {
			if _, err := tool.arguments(json.RawMessage(`{"background":true}`)); !errors.Is(err, errMcpUnknownArgument) {
				t.Errorf("%s: arguments accepted background:true: %v", name, err)
			}
		}
	}
	for _, excluded := range []string{"write_text", "replace_text", "list", "read_text", "file_info", "undo", "wait", "background_run"} {
		if _, err := tools[excluded].arguments(json.RawMessage(`{"background":true}`)); !errors.Is(err, errMcpUnknownArgument) {
			t.Errorf("%s accepted background:true: %v", excluded, err)
		}
	}
}

func TestMCPBackgroundDispatchRefusalAndStrip(t *testing.T) {
	s, runsDir := testMCPBgServer(t)
	tools := testMCPBgTools(t)
	dir := t.TempDir()
	target := filepath.Join(dir, "file.txt")
	if err := os.WriteFile(target, []byte("hello"), 0o600); err != nil {
		t.Fatal(err)
	}

	// Refusal for delete without yes allocates no run id.
	res, err := s.callWithAnswerOnce(testMCPBgNewCall("1"), tools["delete"], testMCPBgArgs(t, map[string]interface{}{
		"paths":      []string{target},
		"background": true,
	}), false)
	if err != nil {
		t.Fatalf("unexpected error: %v", err)
	}
	ans := testMCPBgDecodeAnswer(t, res)
	if ans.ExitCode != 10 || ans.Reason != "needs-confirmation" {
		t.Fatalf("delete refusal = %+v, want exit 10 needs-confirmation", ans)
	}
	assertNoSuperviseRecords(t, runsDir)

	// Refusal for missing source allocates no run id.
	res, err = s.callWithAnswerOnce(testMCPBgNewCall("2"), tools["sizes"], testMCPBgArgs(t, map[string]interface{}{
		"path":       filepath.Join(dir, "missing"),
		"background": true,
	}), false)
	if err != nil {
		t.Fatalf("unexpected error: %v", err)
	}
	if isErr, _ := res["isError"].(bool); !isErr {
		t.Fatalf("missing sizes expected isError=true, got %v", res)
	}
	assertNoSuperviseRecords(t, runsDir)

	// background: false is stripped cleanly and runs ordinary in-process checksum.
	res, err = s.callWithAnswerOnce(testMCPBgNewCall("3"), tools["checksum"], testMCPBgArgs(t, map[string]interface{}{
		"path":       target,
		"background": false,
	}), false)
	if err != nil {
		t.Fatalf("checksum background:false err: %v", err)
	}
	if isErr, _ := res["isError"].(bool); isErr {
		t.Fatalf("checksum background:false failed: %v", res)
	}
	assertNoSuperviseRecords(t, runsDir)

	// background: true on non-allow-listed tool refuses synchronously with no run id.
	res, err = s.callWithAnswerOnce(testMCPBgNewCall("4"), tools["write_text"], testMCPBgArgs(t, map[string]interface{}{
		"path":       filepath.Join(dir, "out.txt"),
		"text":       "x",
		"background": true,
	}), false)
	if err != nil {
		t.Fatalf("write_text background:true err: %v", err)
	}
	if isErr, _ := res["isError"].(bool); !isErr {
		t.Fatalf("write_text background:true expected isError=true, got %v", res)
	}
	assertNoSuperviseRecords(t, runsDir)
}

func TestMCPBackgroundRunToolStatesAndParity(t *testing.T) {
	s, _ := testMCPBgServer(t)
	bgTool := testMCPBgTools(t)[mcpBackgroundRunToolName]

	// Unknown run id returns isError=true.
	res, err := s.callWithAnswerOnce(testMCPBgNewCall("1"), bgTool, testMCPBgArgs(t, map[string]interface{}{
		"id": 999,
	}), false)
	if err != nil || res["isError"] != true {
		t.Fatalf("unknown run id: res=%v err=%v", res, err)
	}

	// wait > 5m and invalid id refuse with errMcpUnknownArgument.
	for name, args := range map[string]map[string]interface{}{
		"missing id": {},
		"zero id":    {"id": 0},
		"string id":  {"id": "1"},
		"wait > 5m":  {"id": 1, "wait": "6m"},
		"wait zero":  {"id": 1, "wait": "0s"},
		"wait bad":   {"id": 1, "wait": "nope"},
	} {
		if _, err := s.callWithAnswerOnce(testMCPBgNewCall("bad"), bgTool, testMCPBgArgs(t, args), false); !errors.Is(err, errMcpUnknownArgument) {
			t.Errorf("%s: err=%v, want errMcpUnknownArgument", name, err)
		}
	}

	now := time.Now().UTC()
	// Passed run with stdout JSON: result: true returns exact parity + honors answerOnce.
	passJSON := `{"schemaVersion":1,"command":"sizes","exitCode":0,"verdict":"Done","numbers":{"files":3}}`
	testMCPBgWriteRun(t, supervise.Record{
		ID:         1,
		Status:     supervise.StatusPassed,
		CreatedAt:  now,
		FinishedAt: now.Add(time.Second),
		Result:     &supervise.Result{Status: supervise.StatusPassed, ExitCode: 0, DurationMs: 120},
		MCP:        &supervise.MCPMeta{Tool: "sizes"},
	}, "ignored banner\n"+passJSON+"\n", "")

	res, err = s.callWithAnswerOnce(testMCPBgNewCall("2"), bgTool, testMCPBgArgs(t, map[string]interface{}{
		"id":     1,
		"result": true,
	}), false)
	if err != nil || res["isError"] != false {
		t.Fatalf("result:true passed run: res=%v err=%v", res, err)
	}
	if !reflect.DeepEqual(res["content"], mcpText(passJSON)) {
		t.Fatalf("content mismatch: got %v want %v", res["content"], mcpText(passJSON))
	}
	if string(res["structuredContent"].(json.RawMessage)) != passJSON {
		t.Fatalf("structuredContent mismatch: got %s want %s", res["structuredContent"], passJSON)
	}

	// answerOnce shortens content on success while preserving structuredContent.
	resOnce, err := s.callWithAnswerOnce(testMCPBgNewCall("3"), bgTool, testMCPBgArgs(t, map[string]interface{}{
		"id":     1,
		"result": true,
	}), true)
	if err != nil || resOnce["isError"] != false {
		t.Fatalf("answerOnce passed run: res=%v err=%v", resOnce, err)
	}
	if !reflect.DeepEqual(resOnce["content"], mcpText(mcpAnswerOnceText)) {
		t.Fatalf("answerOnce content mismatch: got %v", resOnce["content"])
	}
	if string(resOnce["structuredContent"].(json.RawMessage)) != passJSON {
		t.Fatalf("answerOnce structuredContent mismatch: got %s", resOnce["structuredContent"])
	}

	// Exit code 1 (finding) keeps isError=false; exit code 10 (refusal) sets isError=true and keeps text with answerOnce.
	failJSON := `{"schemaVersion":1,"command":"delete","exitCode":10,"verdict":"NotProven","reason":"protected-target"}`
	testMCPBgWriteRun(t, supervise.Record{
		ID:         2,
		Status:     supervise.StatusFailed,
		CreatedAt:  now,
		FinishedAt: now.Add(time.Second),
		Result:     &supervise.Result{Status: supervise.StatusFailed, ExitCode: 10, DurationMs: 50},
		MCP:        &supervise.MCPMeta{Tool: "delete"},
	}, failJSON+"\n", "")
	resFail, err := s.callWithAnswerOnce(testMCPBgNewCall("4"), bgTool, testMCPBgArgs(t, map[string]interface{}{
		"id":     2,
		"result": true,
	}), true)
	if err != nil || resFail["isError"] != true {
		t.Fatalf("exit 10 run: res=%v err=%v", resFail, err)
	}
	if !reflect.DeepEqual(resFail["content"], mcpText(failJSON)) {
		t.Fatalf("answerOnce must keep error content: got %v", resFail["content"])
	}

	// Cancelled run clearly reports cancelled state even when result: true.
	testMCPBgWriteRun(t, supervise.Record{
		ID:         3,
		Status:     supervise.StatusCancelled,
		CreatedAt:  now,
		FinishedAt: now.Add(time.Second),
		Result:     &supervise.Result{Status: supervise.StatusCancelled, ExitCode: 16, DurationMs: 250},
		MCP:        &supervise.MCPMeta{Tool: "copy"},
	}, "", "")
	resCancelled, err := s.callWithAnswerOnce(testMCPBgNewCall("5"), bgTool, testMCPBgArgs(t, map[string]interface{}{
		"id":     3,
		"result": true,
	}), false)
	if err != nil || resCancelled["isError"] != false {
		t.Fatalf("cancelled run: res=%v err=%v", resCancelled, err)
	}
	var cancelledSC map[string]interface{}
	if err := json.Unmarshal(resCancelled["structuredContent"].(json.RawMessage), &cancelledSC); err != nil {
		t.Fatal(err)
	}
	if cancelledSC["status"] != "cancelled" || cancelledSC["cancelled"] != true {
		t.Fatalf("cancelled structuredContent = %v, want status=cancelled cancelled=true", cancelledSC)
	}

	// Failed run without valid JSON includes stderr snippet.
	testMCPBgWriteRun(t, supervise.Record{
		ID:         4,
		Status:     supervise.StatusFailed,
		CreatedAt:  now,
		FinishedAt: now.Add(time.Second),
		Result:     &supervise.Result{Status: supervise.StatusFailed, ExitCode: 2, DurationMs: 10},
		MCP:        &supervise.MCPMeta{Tool: "find_text"},
	}, "not json", "boom stderr")
	resBadLog, err := s.callWithAnswerOnce(testMCPBgNewCall("6"), bgTool, testMCPBgArgs(t, map[string]interface{}{
		"id":     4,
		"result": true,
	}), false)
	if err != nil || resBadLog["isError"] != true {
		t.Fatalf("bad log run: res=%v err=%v", resBadLog, err)
	}
	txt := resBadLog["content"].([]map[string]interface{})[0]["text"].(string)
	if !strings.Contains(txt, "boom stderr") || !strings.Contains(txt, "no valid JSON") {
		t.Fatalf("bad log message missing detail: %q", txt)
	}

	// Waiting on a running record respects MCP notifications/cancelled.
	testMCPBgWriteRun(t, supervise.Record{
		ID:        5,
		Status:    supervise.StatusRunning,
		CreatedAt: now,
		MCP:       &supervise.MCPMeta{Tool: "compare"},
	}, "", "")
	call := testMCPBgNewCall("7")
	go func() {
		time.Sleep(50 * time.Millisecond)
		close(call.cancel)
	}()
	start := time.Now()
	resWait, err := s.callWithAnswerOnce(call, bgTool, testMCPBgArgs(t, map[string]interface{}{
		"id":   5,
		"wait": "10s",
	}), false)
	if err != nil || resWait != nil {
		t.Fatalf("cancelled wait: res=%v err=%v, want nil, nil", resWait, err)
	}
	if time.Since(start) > 2*time.Second {
		t.Fatalf("cancelled wait did not abort promptly: %v", time.Since(start))
	}

	// cancel: true on already-passed run returns actual status without error.
	resCancelDone, err := s.callWithAnswerOnce(testMCPBgNewCall("8"), bgTool, testMCPBgArgs(t, map[string]interface{}{
		"id":     1,
		"cancel": true,
	}), false)
	if err != nil || resCancelDone["isError"] != false {
		t.Fatalf("cancel finished run: res=%v err=%v", resCancelDone, err)
	}
	var doneSC map[string]interface{}
	if err := json.Unmarshal(resCancelDone["structuredContent"].(json.RawMessage), &doneSC); err != nil {
		t.Fatal(err)
	}
	if doneSC["status"] != "passed" {
		t.Fatalf("cancel finished run status = %v, want passed", doneSC["status"])
	}
}

func TestMCPBackgroundSubprocessStartWaitResultCancel(t *testing.T) {
	dir := sizesTree(t)
	stateDir := t.TempDir()
	t.Setenv(statedir.EnvOverride, stateDir)
	c := startMcp(t, dir)

	// Start detached sizes run.
	rStart := c.result(`{"jsonrpc":"2.0","id":1,"method":"tools/call","params":{"name":"sizes","arguments":{"path":"tree","background":true},` + mcpTestMeta + `}}`)
	if rStart["isError"] != false {
		t.Fatalf("sizes background:true failed: %v", rStart)
	}
	sc := rStart["structuredContent"].(map[string]interface{})
	runID := int(sc["id"].(float64))
	if runID <= 0 || sc["status"] != "running" || sc["tool"] != "sizes" || sc["createdAt"] == "" || sc["logPath"] == "" {
		t.Fatalf("unexpected start response: %v", sc)
	}

	// Wait and read full result via background_run.
	rWait := c.result(fmt.Sprintf(`{"jsonrpc":"2.0","id":2,"method":"tools/call","params":{"name":"background_run","arguments":{"id":%d,"wait":"30s","result":true},%s}}`, runID, mcpTestMeta))
	if rWait["isError"] != false {
		t.Fatalf("background_run wait+result failed: %v", rWait)
	}
	gotSC := rWait["structuredContent"].(map[string]interface{})
	if gotSC["command"] != "sizes" || gotSC["exitCode"] != float64(0) {
		t.Fatalf("unexpected sizes result: %v", gotSC)
	}
	textStr := rWait["content"].([]interface{})[0].(map[string]interface{})["text"].(string)
	var textSC map[string]interface{}
	if err := json.Unmarshal([]byte(textStr), &textSC); err != nil {
		t.Fatalf("content text not JSON: %q: %v", textStr, err)
	}
	if !reflect.DeepEqual(textSC, gotSC) {
		t.Fatalf("content JSON != structuredContent")
	}

	// Cancel run id 1 (already finished) returns passed.
	rDone := c.result(fmt.Sprintf(`{"jsonrpc":"2.0","id":3,"method":"tools/call","params":{"name":"background_run","arguments":{"id":%d,"cancel":true},%s}}`, runID, mcpTestMeta))
	if rDone["isError"] != false {
		t.Fatalf("cancel done run failed: %v", rDone)
	}
	if rDone["structuredContent"].(map[string]interface{})["status"] != "passed" {
		t.Fatalf("unexpected status: %v", rDone["structuredContent"])
	}

	// Unknown id via MCP protocol.
	rUnk := c.result(`{"jsonrpc":"2.0","id":4,"method":"tools/call","params":{"name":"background_run","arguments":{"id":9999},` + mcpTestMeta + `}}`)
	if rUnk["isError"] != true {
		t.Fatalf("unknown run id expected isError=true: %v", rUnk)
	}
}

func envWithStateDir(stateDir string) []string {
	prefix := strings.ToUpper(statedir.EnvOverride) + "="
	env := make([]string, 0, len(os.Environ())+1)
	for _, kv := range os.Environ() {
		if len(kv) >= len(prefix) && strings.ToUpper(kv[:len(prefix)]) == prefix {
			continue
		}
		env = append(env, kv)
	}
	return append(env, statedir.EnvOverride+"="+stateDir)
}

func startMcpWithState(t *testing.T, wd, stateDir string) *mcpClient {
	t.Helper()
	cmd := exec.Command(filedoExe, "mcp")
	cmd.Dir = wd
	cmd.Env = envWithStateDir(stateDir)
	in, err := cmd.StdinPipe()
	if err != nil {
		t.Fatal(err)
	}
	out, err := cmd.StdoutPipe()
	if err != nil {
		t.Fatal(err)
	}
	if err := cmd.Start(); err != nil {
		t.Fatal(err)
	}
	c := &mcpClient{t: t, cmd: cmd, in: in, lines: make(chan []byte, 64)}
	go func() {
		defer close(c.lines)
		sc := bufio.NewScanner(out)
		sc.Buffer(make([]byte, 1<<20), 1<<24)
		for sc.Scan() {
			c.lines <- append([]byte(nil), sc.Bytes()...)
		}
	}()
	t.Cleanup(func() {
		_ = in.Close()
		if cmd.ProcessState != nil && cmd.ProcessState.Exited() {
			return
		}
		done := make(chan struct{})
		go func() {
			_ = cmd.Wait()
			close(done)
		}()
		select {
		case <-done:
		case <-time.After(2 * time.Second):
			if cmd.Process != nil {
				_ = cmd.Process.Kill()
			}
			<-done
		}
	})
	return c
}

func closeMcpSession(t *testing.T, c *mcpClient) {
	t.Helper()
	pid := 0
	if c.cmd.Process != nil {
		pid = c.cmd.Process.Pid
	}
	_ = c.in.Close()
	if c.cmd.ProcessState == nil || !c.cmd.ProcessState.Exited() {
		done := make(chan error, 1)
		go func() { done <- c.cmd.Wait() }()
		select {
		case <-done:
		case <-time.After(5 * time.Second):
			if c.cmd.Process != nil {
				_ = c.cmd.Process.Kill()
			}
			<-done
			t.Fatal("MCP session did not exit after stdin close")
		}
	}
	if pid > 0 {
		deadline := time.Now().Add(2 * time.Second)
		for isProcessAlive(uint32(pid)) && time.Now().Before(deadline) {
			time.Sleep(25 * time.Millisecond)
		}
		if isProcessAlive(uint32(pid)) {
			t.Fatalf("MCP session pid %d is still alive after close", pid)
		}
	}
}

func mcpCallJSONLine(t *testing.T, reqID int, toolName string, args map[string]interface{}) string {
	t.Helper()
	req := map[string]interface{}{
		"jsonrpc": "2.0",
		"id":      reqID,
		"method":  "tools/call",
		"params": map[string]interface{}{
			"name":      toolName,
			"arguments": args,
			"_meta": map[string]interface{}{
				"io.modelcontextprotocol/protocolVersion":    "2026-07-28",
				"io.modelcontextprotocol/clientCapabilities": map[string]interface{}{},
			},
		},
	}
	b, err := json.Marshal(req)
	if err != nil {
		t.Fatalf("marshal MCP request: %v", err)
	}
	return string(b)
}

func mcpCallTool(t *testing.T, c *mcpClient, reqID int, toolName string, args map[string]interface{}) map[string]interface{} {
	t.Helper()
	return c.result(mcpCallJSONLine(t, reqID, toolName, args))
}

func mcpCallToolErrCode(t *testing.T, c *mcpClient, reqID int, toolName string, args map[string]interface{}) int {
	t.Helper()
	return c.errorCode(mcpCallJSONLine(t, reqID, toolName, args))
}

func runFiledoRunListJSON(t *testing.T, wd, stateDir string) []map[string]interface{} {
	t.Helper()
	cmd := exec.Command(filedoExe, "run", "list", "--json")
	cmd.Dir = wd
	cmd.Env = envWithStateDir(stateDir)
	out, err := cmd.Output()
	if err != nil {
		t.Fatalf("filedo run list --json failed: %v (out=%s)", err, out)
	}
	var doc map[string]interface{}
	if err := json.Unmarshal(out, &doc); err != nil {
		t.Fatalf("unmarshal run list JSON: %v (out=%s)", err, out)
	}
	data, _ := doc["data"].(map[string]interface{})
	rawRuns, _ := data["runs"].([]interface{})
	runs := make([]map[string]interface{}, 0, len(rawRuns))
	for _, item := range rawRuns {
		if m, ok := item.(map[string]interface{}); ok {
			runs = append(runs, m)
		}
	}
	return runs
}

func findRunEntry(runs []map[string]interface{}, id int) map[string]interface{} {
	for _, r := range runs {
		if rid, ok := r["id"].(float64); ok && int(rid) == id {
			return r
		}
	}
	return nil
}

func assertSuperviseRunCount(t *testing.T, want int) {
	t.Helper()
	recs, err := supervise.ListRuns()
	if err != nil {
		t.Fatalf("supervise.ListRuns: %v", err)
	}
	if len(recs) != want {
		t.Fatalf("supervise.ListRuns count = %d, want %d (recs=%+v)", len(recs), want, recs)
	}
}

func makeMCPBgTree(t *testing.T, root string) {
	t.Helper()
	files := map[string]string{
		`a\one.txt`:         "alpha content line 1\nline 2\n",
		`a\nested\deep.bin`: strings.Repeat("0123456789abcdef", 64),
		`b\two.txt`:         "beta content",
		`top.txt`:           "top-level file",
	}
	for rel, body := range files {
		p := filepath.Join(root, rel)
		if err := os.MkdirAll(filepath.Dir(p), 0o755); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(p, []byte(body), 0o600); err != nil {
			t.Fatal(err)
		}
	}
}

func snapshotTree(t *testing.T, root string) map[string]string {
	t.Helper()
	snap := map[string]string{}
	err := filepath.WalkDir(root, func(p string, d fs.DirEntry, err error) error {
		if err != nil {
			return err
		}
		rel, err := filepath.Rel(root, p)
		if err != nil || rel == "." {
			return err
		}
		if d.IsDir() {
			snap["dir:"+rel] = ""
			return nil
		}
		b, err := os.ReadFile(p)
		if err != nil {
			return err
		}
		snap["file:"+rel] = string(b)
		return nil
	})
	if err != nil {
		t.Fatalf("snapshotTree(%s): %v", root, err)
	}
	return snap
}

func normalizeCopyAnswer(t *testing.T, doc map[string]interface{}, dstRoot string) map[string]interface{} {
	t.Helper()
	raw, err := json.Marshal(doc)
	if err != nil {
		t.Fatalf("marshal copy answer: %v", err)
	}
	var cloned map[string]interface{}
	if err := json.Unmarshal(raw, &cloned); err != nil {
		t.Fatalf("unmarshal copy answer: %v", err)
	}
	for _, k := range []string{"elapsedMs", "startedAt", "finishedAt", "durationMs"} {
		delete(cloned, k)
	}
	if nums, ok := cloned["numbers"].(map[string]interface{}); ok {
		delete(nums, "runId")
	}
	if data, ok := cloned["data"].(map[string]interface{}); ok {
		delete(data, "runId")
	}
	dstClean := filepath.Clean(dstRoot)
	dstSlash := filepath.ToSlash(dstClean)
	var scrub func(v interface{}) interface{}
	scrub = func(v interface{}) interface{} {
		switch x := v.(type) {
		case string:
			x = strings.ReplaceAll(x, dstClean, "<DST>")
			x = strings.ReplaceAll(x, dstSlash, "<DST>")
			return x
		case []interface{}:
			for i := range x {
				x[i] = scrub(x[i])
			}
			return x
		case map[string]interface{}:
			for k, val := range x {
				x[k] = scrub(val)
			}
			return x
		default:
			return v
		}
	}
	return scrub(cloned).(map[string]interface{})
}

func decodeStructuredJSON(t *testing.T, res map[string]interface{}) map[string]interface{} {
	t.Helper()
	sc, ok := res["structuredContent"].(map[string]interface{})
	if !ok {
		t.Fatalf("expected structuredContent map, got %T (%v)", res["structuredContent"], res)
	}
	return sc
}

func decodeTextJSON(t *testing.T, res map[string]interface{}) map[string]interface{} {
	t.Helper()
	content, ok := res["content"].([]interface{})
	if !ok || len(content) == 0 {
		t.Fatalf("expected non-empty content, got %v", res["content"])
	}
	item, ok := content[0].(map[string]interface{})
	if !ok {
		t.Fatalf("expected content[0] map, got %T", content[0])
	}
	txt, _ := item["text"].(string)
	var parsed map[string]interface{}
	if err := json.Unmarshal([]byte(txt), &parsed); err != nil {
		t.Fatalf("content text not JSON: %q: %v", txt, err)
	}
	return parsed
}

func TestMCPBackgroundE2ECopyParityAndRunList(t *testing.T) {
	work := t.TempDir()
	stateDir := t.TempDir()
	t.Setenv(statedir.EnvOverride, stateDir)

	srcTree := filepath.Join(work, "src")
	syncDst := filepath.Join(work, "sync-dst")
	bgDst := filepath.Join(work, "bg-dst")
	makeMCPBgTree(t, srcTree)
	if err := os.MkdirAll(syncDst, 0o700); err != nil {
		t.Fatal(err)
	}
	if err := os.MkdirAll(bgDst, 0o700); err != nil {
		t.Fatal(err)
	}

	c := startMcpWithState(t, work, stateDir)

	// Ordinary synchronous copy.
	rSync := mcpCallTool(t, c, 1, "copy", map[string]interface{}{
		"sources":     []string{srcTree},
		"destination": syncDst,
	})
	if rSync["isError"] != false {
		t.Fatalf("sync copy failed: %v", rSync)
	}
	syncSC := decodeStructuredJSON(t, rSync)

	// Background copy returns immediately with a run id.
	rStart := mcpCallTool(t, c, 2, "copy", map[string]interface{}{
		"sources":     []string{srcTree},
		"destination": bgDst,
		"background":  true,
	})
	if rStart["isError"] != false {
		t.Fatalf("background copy start failed: %v", rStart)
	}
	startSC := decodeStructuredJSON(t, rStart)
	runID := int(startSC["id"].(float64))
	if runID <= 0 || startSC["status"] != "running" || startSC["tool"] != "copy" || startSC["createdAt"] == "" || startSC["logPath"] == "" {
		t.Fatalf("unexpected start response: %v", startSC)
	}

	// `filedo run list --json` shows the run.
	listNow := runFiledoRunListJSON(t, work, stateDir)
	if findRunEntry(listNow, runID) == nil {
		t.Fatalf("filedo run list --json did not contain run %d: %v", runID, listNow)
	}

	// Wait and read full result via background_run.
	rDone := mcpCallTool(t, c, 3, mcpBackgroundRunToolName, map[string]interface{}{
		"id":     runID,
		"wait":   "30s",
		"result": true,
	})
	if rDone["isError"] != false {
		t.Fatalf("background_run wait+result failed: %v", rDone)
	}
	bgSC := decodeStructuredJSON(t, rDone)
	bgText := decodeTextJSON(t, rDone)
	if !reflect.DeepEqual(bgText, bgSC) {
		t.Fatalf("content JSON != structuredContent: text=%v sc=%v", bgText, bgSC)
	}

	wantAns := normalizeCopyAnswer(t, syncSC, syncDst)
	gotAns := normalizeCopyAnswer(t, bgSC, bgDst)
	if !reflect.DeepEqual(gotAns, wantAns) {
		t.Fatalf("background copy answer mismatch:\ngot:  %v\nwant: %v", gotAns, wantAns)
	}

	// Copied tree contents match exactly.
	if gotTree, wantTree := snapshotTree(t, bgDst), snapshotTree(t, syncDst); !reflect.DeepEqual(gotTree, wantTree) {
		t.Fatalf("copied tree mismatch: got keys=%d want keys=%d", len(gotTree), len(wantTree))
	}

	// `filedo run list --json` shows finished run as passed.
	listAfter := runFiledoRunListJSON(t, work, stateDir)
	entry := findRunEntry(listAfter, runID)
	if entry == nil || entry["status"] != "passed" {
		t.Fatalf("expected run %d passed in run list, got %v", runID, entry)
	}
}

func TestMCPBackgroundE2ECrossSessionSurvival(t *testing.T) {
	work := t.TempDir()
	stateDir := t.TempDir()
	t.Setenv(statedir.EnvOverride, stateDir)

	srcTree := filepath.Join(work, "src")
	dstDir := filepath.Join(work, "dst")
	makeMCPBgTree(t, srcTree)
	if err := os.MkdirAll(dstDir, 0o700); err != nil {
		t.Fatal(err)
	}

	// Session 1 starts the detached run and exits completely.
	c1 := startMcpWithState(t, work, stateDir)
	rStart := mcpCallTool(t, c1, 1, "copy", map[string]interface{}{
		"sources":     []string{srcTree},
		"destination": dstDir,
		"background":  true,
	})
	if rStart["isError"] != false {
		t.Fatalf("session 1 background copy failed: %v", rStart)
	}
	startSC := decodeStructuredJSON(t, rStart)
	runID := int(startSC["id"].(float64))
	if runID <= 0 || startSC["status"] != "running" {
		t.Fatalf("unexpected session 1 start response: %v", startSC)
	}
	closeMcpSession(t, c1)

	// Session 2 reads state and full final answer from the finished run.
	c2 := startMcpWithState(t, work, stateDir)
	rResult := mcpCallTool(t, c2, 1, mcpBackgroundRunToolName, map[string]interface{}{
		"id":     runID,
		"wait":   "30s",
		"result": true,
	})
	if rResult["isError"] != false {
		t.Fatalf("session 2 background_run result failed: %v", rResult)
	}
	resSC := decodeStructuredJSON(t, rResult)
	if (resSC["command"] != "copy" && resSC["command"] != "auto-copy") || resSC["exitCode"] != float64(0) {
		t.Fatalf("unexpected session 2 result: %v", resSC)
	}
	if !reflect.DeepEqual(decodeTextJSON(t, rResult), resSC) {
		t.Fatalf("session 2 content JSON != structuredContent")
	}

	rState := mcpCallTool(t, c2, 2, mcpBackgroundRunToolName, map[string]interface{}{
		"id": runID,
	})
	if rState["isError"] != false {
		t.Fatalf("session 2 background_run state failed: %v", rState)
	}
	stateSC := decodeStructuredJSON(t, rState)
	if stateSC["status"] != "passed" || stateSC["exitCode"] != float64(0) || stateSC["tool"] != "copy" || stateSC["finishedAt"] == "" {
		t.Fatalf("unexpected session 2 state: %v", stateSC)
	}

	gotTree := snapshotTree(t, filepath.Join(dstDir, "src"))
	wantTree := snapshotTree(t, srcTree)
	if !reflect.DeepEqual(gotTree, wantTree) {
		t.Fatalf("cross-session copied tree mismatch: got keys=%d want keys=%d", len(gotTree), len(wantTree))
	}

	listAfter := runFiledoRunListJSON(t, work, stateDir)
	if entry := findRunEntry(listAfter, runID); entry == nil || entry["status"] != "passed" {
		t.Fatalf("expected run %d passed in run list, got %v", runID, entry)
	}
}

func TestMCPBackgroundE2ECancelStopsProcess(t *testing.T) {
	dir := mcpManyFiles(t, 3000)
	stateDir := t.TempDir()
	t.Setenv(statedir.EnvOverride, stateDir)

	dstDir := filepath.Join(dir, "dst")
	if err := os.MkdirAll(dstDir, 0o700); err != nil {
		t.Fatal(err)
	}

	c := startMcpWithState(t, dir, stateDir)
	rStart := mcpCallTool(t, c, 1, "copy", map[string]interface{}{
		"sources":     []string{filepath.Join(dir, "src")},
		"destination": dstDir,
		"background":  true,
	})
	if rStart["isError"] != false {
		t.Fatalf("background copy start failed: %v", rStart)
	}
	runID := int(decodeStructuredJSON(t, rStart)["id"].(float64))
	rec, err := supervise.LoadRun(runID)
	if err != nil {
		t.Fatalf("LoadRun(%d): %v", runID, err)
	}
	t.Cleanup(func() {
		ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
		defer cancel()
		_, _ = supervise.CancelRun(ctx, runID)
	})

	childHandles := childrenOf(t, rec.SupervisorPID)
	defer func() {
		for _, h := range childHandles {
			_ = windows.CloseHandle(h)
		}
	}()

	rCancel := mcpCallTool(t, c, 2, mcpBackgroundRunToolName, map[string]interface{}{
		"id":     runID,
		"cancel": true,
		"wait":   "20s",
	})
	if rCancel["isError"] != false {
		t.Fatalf("background_run cancel failed: %v", rCancel)
	}
	cancelSC := decodeStructuredJSON(t, rCancel)
	if cancelSC["status"] != "cancelled" || cancelSC["cancelled"] != true {
		t.Fatalf("cancel response = %v, want status=cancelled cancelled=true", cancelSC)
	}

	// Reading the cancelled run with result: true also reports cancelled state.
	rRes := mcpCallTool(t, c, 3, mcpBackgroundRunToolName, map[string]interface{}{
		"id":     runID,
		"result": true,
	})
	if rRes["isError"] != false {
		t.Fatalf("background_run result on cancelled run failed: %v", rRes)
	}
	resSC := decodeStructuredJSON(t, rRes)
	if resSC["status"] != "cancelled" || resSC["cancelled"] != true {
		t.Fatalf("result on cancelled run = %v, want status=cancelled cancelled=true", resSC)
	}

	// Supervisor and all children must have exited.
	deadline := time.Now().Add(3 * time.Second)
	for rec.SupervisorPID > 0 && isProcessAlive(uint32(rec.SupervisorPID)) && time.Now().Before(deadline) {
		time.Sleep(25 * time.Millisecond)
	}
	if rec.SupervisorPID > 0 && isProcessAlive(uint32(rec.SupervisorPID)) {
		t.Fatalf("cancelled supervisor pid %d is still alive", rec.SupervisorPID)
	}
	for i, h := range childHandles {
		s, werr := windows.WaitForSingleObject(h, 3000)
		if werr != nil || s != windows.WAIT_OBJECT_0 {
			t.Fatalf("cancelled child handle %d still alive: status=%d err=%v", i, s, werr)
		}
	}
	if rec.SupervisorPID > 0 {
		remaining := childrenOf(t, rec.SupervisorPID)
		for _, h := range remaining {
			_ = windows.CloseHandle(h)
		}
		if len(remaining) != 0 {
			t.Fatalf("cancelled supervisor %d still has %d live child process(es)", rec.SupervisorPID, len(remaining))
		}
	}
}

func TestMCPBackgroundE2ERefusalsNoRunNumber(t *testing.T) {
	work := t.TempDir()
	stateDir := t.TempDir()
	t.Setenv(statedir.EnvOverride, stateDir)
	t.Setenv("FILEDO_AUTO_CONFIRM", "1")

	srcFile := filepath.Join(work, "a.txt")
	dstDir := filepath.Join(work, "dst")
	if err := os.WriteFile(srcFile, []byte("hello"), 0o600); err != nil {
		t.Fatal(err)
	}
	if err := os.MkdirAll(dstDir, 0o700); err != nil {
		t.Fatal(err)
	}
	missing := filepath.Join(work, "missing.txt")
	winDir := os.Getenv("SystemRoot")
	if winDir == "" {
		winDir = `C:\Windows`
	}

	c := startMcpWithState(t, work, stateDir)
	assertSuperviseRunCount(t, 0)

	// write_text and replace_text reject background: true as unknown argument (-32602).
	reqID := 1
	if code := mcpCallToolErrCode(t, c, reqID, "write_text", map[string]interface{}{
		"path":       filepath.Join(work, "out.txt"),
		"text":       "x",
		"background": true,
	}); code != mcpInvalidParams {
		t.Fatalf("write_text background:true error code = %d, want %d", code, mcpInvalidParams)
	}
	reqID++
	if code := mcpCallToolErrCode(t, c, reqID, "replace_text", map[string]interface{}{
		"paths":      []string{srcFile},
		"pairs":      []map[string]string{{"old": "hello", "new": "world"}},
		"background": true,
	}); code != mcpInvalidParams {
		t.Fatalf("replace_text background:true error code = %d, want %d", code, mcpInvalidParams)
	}
	reqID++

	// Immediate refusals allocate no run number.
	cases := []struct {
		name       string
		tool       string
		args       map[string]interface{}
		wantCode   float64
		wantReason string
	}{
		{"delete_no_yes", "delete", map[string]interface{}{"paths": []string{srcFile}, "background": true}, 10, reasonNeedsConfirmation},
		{"move_no_yes", "move", map[string]interface{}{"sources": []string{srcFile}, "destination": dstDir, "background": true}, 10, reasonNeedsConfirmation},
		{"move_batch_no_yes", "move_batch", map[string]interface{}{"items": []map[string]string{{"src": srcFile, "dst": filepath.Join(dstDir, "m.txt")}}, "background": true}, 10, reasonNeedsConfirmation},
		{"bad_arg_find_text", "find_text", map[string]interface{}{"paths": []string{srcFile}, "background": true}, 10, ""},
		{"bad_arg_copy_no_dst", "copy", map[string]interface{}{"sources": []string{srcFile}, "background": true}, 10, ""},
		{"missing_copy_src", "copy", map[string]interface{}{"sources": []string{missing}, "destination": dstDir, "background": true}, 11, ""},
		{"missing_sizes", "sizes", map[string]interface{}{"path": missing, "background": true}, 11, ""},
		{"protected_delete", "delete", map[string]interface{}{"paths": []string{winDir}, "yes": true, "background": true}, 12, reasonProtectedTarget},
		{"protected_copy_dst", "copy", map[string]interface{}{"sources": []string{srcFile}, "destination": winDir, "background": true}, 12, reasonProtectedTarget},
	}
	for _, tc := range cases {
		res := mcpCallTool(t, c, reqID, tc.tool, tc.args)
		reqID++
		if res["isError"] != true {
			t.Fatalf("%s: expected isError=true, got %v", tc.name, res)
		}
		sc := decodeStructuredJSON(t, res)
		if sc["exitCode"] != tc.wantCode {
			t.Fatalf("%s: exitCode=%v, want %v (sc=%v)", tc.name, sc["exitCode"], tc.wantCode, sc)
		}
		if tc.wantReason != "" && sc["reason"] != tc.wantReason {
			t.Fatalf("%s: reason=%v, want %q (sc=%v)", tc.name, sc["reason"], tc.wantReason, sc)
		}
	}
	assertSuperviseRunCount(t, 0)
	if runs := runFiledoRunListJSON(t, work, stateDir); len(runs) != 0 {
		t.Fatalf("expected empty run list after refusals, got %v", runs)
	}

	// Read-only remote host refusal via mock SSH MCP pool leaves run count unchanged.
	writePoolHosts(t, `{"hosts":[{"name":"BoxA","ssh":"box-a","readOnly":["D:\\Safe"]}]}`)
	trueVal := true
	existsJSON, _ := json.Marshal(map[string]remoteExistsEntry{
		`d:\safe`:       {Exists: &trueVal, Kind: "dir", Final: `D:\Safe`},
		`d:\work\a.txt`: {Exists: &trueVal, Kind: "file", Final: `D:\Work\a.txt`},
	})
	logA := filepath.Join(t.TempDir(), "boxa.log")
	s, _ := newTestInProcMcpServer(t, func() *remoteMCPPool {
		return newRemoteMCPPool(remoteMCPPoolOptions{
			Launch: func(_ context.Context, _ remoteHost) (*remoteMCPProcess, error) {
				return startMcpRemoteWriteHelper(
					"FILEDO_TEST_MCP_REMOTE_WRITE_MODE=serve",
					"FILEDO_TEST_MCP_REMOTE_LOG="+logA,
					"FILEDO_TEST_MCP_EXISTS_MAP="+string(existsJSON),
				)
			},
		})
	})
	tools := testMCPBgTools(t)
	res, err := s.callWithAnswerOnce(testMCPBgNewCall("ro"), tools["copy"], testMCPBgArgs(t, map[string]interface{}{
		"sources":     []string{`D:\Work\a.txt`},
		"destination": `D:\Safe`,
		"host":        "BoxA",
		"background":  true,
	}), false)
	if err != nil {
		t.Fatalf("read-only remote copy err: %v", err)
	}
	ans := testMCPBgDecodeAnswer(t, res)
	if ans.ExitCode != 10 || ans.Reason != reasonRemoteReadOnly {
		t.Fatalf("read-only remote copy = %+v, want exit 10 remote-read-only", ans)
	}
	assertSuperviseRunCount(t, 0)
}

func TestMCPBackgroundE2EDurableInputsAndSafetyParity(t *testing.T) {
	t.Run("copy_batch_survives_exit", func(t *testing.T) {
		work := t.TempDir()
		stateDir := t.TempDir()
		t.Setenv(statedir.EnvOverride, stateDir)

		f1 := filepath.Join(work, "one.txt")
		f2 := filepath.Join(work, "two.txt")
		d1 := filepath.Join(work, "out", "one-copy.txt")
		d2 := filepath.Join(work, "out", "two-copy.txt")
		if err := os.WriteFile(f1, []byte("batch copy 1"), 0o600); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(f2, []byte("batch copy 2"), 0o600); err != nil {
			t.Fatal(err)
		}

		c1 := startMcpWithState(t, work, stateDir)
		rStart := mcpCallTool(t, c1, 1, "copy_batch", map[string]interface{}{
			"create-parents": true,
			"items": []map[string]string{
				{"src": f1, "dst": d1},
				{"src": f2, "dst": d2},
			},
			"background": true,
		})
		if rStart["isError"] != false {
			t.Fatalf("copy_batch start failed: %v", rStart)
		}
		runID := int(decodeStructuredJSON(t, rStart)["id"].(float64))
		closeMcpSession(t, c1)

		c2 := startMcpWithState(t, work, stateDir)
		rDone := mcpCallTool(t, c2, 1, mcpBackgroundRunToolName, map[string]interface{}{
			"id":     runID,
			"wait":   "30s",
			"result": true,
		})
		if rDone["isError"] != false {
			t.Fatalf("copy_batch wait+result failed: %v", rDone)
		}
		if sc := decodeStructuredJSON(t, rDone); sc["exitCode"] != float64(0) {
			t.Fatalf("copy_batch exitCode = %v (sc=%v)", sc["exitCode"], sc)
		}
		for dst, want := range map[string]string{d1: "batch copy 1", d2: "batch copy 2"} {
			got, err := os.ReadFile(dst)
			if err != nil || string(got) != want {
				t.Fatalf("dst %s: got=%q err=%v, want %q", dst, got, err, want)
			}
		}
		for _, src := range []string{f1, f2} {
			if _, err := os.Stat(src); err != nil {
				t.Fatalf("copy_batch removed source %s: %v", src, err)
			}
		}
		rec, err := supervise.LoadRun(runID)
		if err != nil {
			t.Fatal(err)
		}
		runsDir, _ := supervise.RunsDir()
		wantInput := filepath.Join(runsDir, fmt.Sprintf("%d.input.pairs.jsonl", runID))
		if rec.MCP == nil || !slices.Contains(rec.MCP.InputFiles, wantInput) {
			t.Fatalf("expected durable input %s in rec.MCP.InputFiles, got %+v", wantInput, rec.MCP)
		}
		if _, err := os.Stat(wantInput); err != nil {
			t.Fatalf("durable input file missing: %v", err)
		}
	})

	t.Run("move_batch_survives_exit", func(t *testing.T) {
		work := t.TempDir()
		stateDir := t.TempDir()
		t.Setenv(statedir.EnvOverride, stateDir)

		m1 := filepath.Join(work, "m1.txt")
		m2 := filepath.Join(work, "m2.txt")
		md1 := filepath.Join(work, "moved", "m1-moved.txt")
		md2 := filepath.Join(work, "moved", "m2-moved.txt")
		if err := os.WriteFile(m1, []byte("batch move 1"), 0o600); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(m2, []byte("batch move 2"), 0o600); err != nil {
			t.Fatal(err)
		}

		c1 := startMcpWithState(t, work, stateDir)
		rStart := mcpCallTool(t, c1, 1, "move_batch", map[string]interface{}{
			"create-parents": true,
			"yes":            true,
			"items": []map[string]string{
				{"src": m1, "dst": md1},
				{"src": m2, "dst": md2},
			},
			"background": true,
		})
		if rStart["isError"] != false {
			t.Fatalf("move_batch start failed: %v", rStart)
		}
		runID := int(decodeStructuredJSON(t, rStart)["id"].(float64))
		closeMcpSession(t, c1)

		c2 := startMcpWithState(t, work, stateDir)
		rDone := mcpCallTool(t, c2, 1, mcpBackgroundRunToolName, map[string]interface{}{
			"id":     runID,
			"wait":   "30s",
			"result": true,
		})
		if rDone["isError"] != false {
			t.Fatalf("move_batch wait+result failed: %v", rDone)
		}
		if sc := decodeStructuredJSON(t, rDone); sc["exitCode"] != float64(0) {
			t.Fatalf("move_batch exitCode = %v (sc=%v)", sc["exitCode"], sc)
		}
		for dst, want := range map[string]string{md1: "batch move 1", md2: "batch move 2"} {
			got, err := os.ReadFile(dst)
			if err != nil || string(got) != want {
				t.Fatalf("dst %s: got=%q err=%v, want %q", dst, got, err, want)
			}
		}
		for _, src := range []string{m1, m2} {
			if _, err := os.Stat(src); !errors.Is(err, fs.ErrNotExist) {
				t.Fatalf("move_batch left source %s: err=%v", src, err)
			}
		}
		rec, err := supervise.LoadRun(runID)
		if err != nil {
			t.Fatal(err)
		}
		runsDir, _ := supervise.RunsDir()
		wantInput := filepath.Join(runsDir, fmt.Sprintf("%d.input.pairs.jsonl", runID))
		if rec.MCP == nil || !slices.Contains(rec.MCP.InputFiles, wantInput) {
			t.Fatalf("expected durable input %s in rec.MCP.InputFiles, got %+v", wantInput, rec.MCP)
		}
		if _, err := os.Stat(wantInput); err != nil {
			t.Fatalf("durable input file missing: %v", err)
		}
	})

	t.Run("checksum_multi_survives_exit", func(t *testing.T) {
		work := t.TempDir()
		stateDir := t.TempDir()
		t.Setenv(statedir.EnvOverride, stateDir)

		f1 := filepath.Join(work, "h1.txt")
		f2 := filepath.Join(work, "h2.txt")
		if err := os.WriteFile(f1, []byte("hash payload one"), 0o600); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(f2, []byte("hash payload two"), 0o600); err != nil {
			t.Fatal(err)
		}

		c1 := startMcpWithState(t, work, stateDir)
		rSync := mcpCallTool(t, c1, 1, "checksum", map[string]interface{}{
			"paths": []string{f1, f2},
		})
		if rSync["isError"] != false {
			t.Fatalf("sync checksum failed: %v", rSync)
		}
		wantSC := withoutTimes(t, decodeStructuredJSON(t, rSync))

		rStart := mcpCallTool(t, c1, 2, "checksum", map[string]interface{}{
			"paths":      []string{f1, f2},
			"background": true,
		})
		if rStart["isError"] != false {
			t.Fatalf("background checksum start failed: %v", rStart)
		}
		runID := int(decodeStructuredJSON(t, rStart)["id"].(float64))
		closeMcpSession(t, c1)

		c2 := startMcpWithState(t, work, stateDir)
		rDone := mcpCallTool(t, c2, 1, mcpBackgroundRunToolName, map[string]interface{}{
			"id":     runID,
			"wait":   "30s",
			"result": true,
		})
		if rDone["isError"] != false {
			t.Fatalf("background checksum wait+result failed: %v", rDone)
		}
		gotSC := withoutTimes(t, decodeStructuredJSON(t, rDone))
		rec, err := supervise.LoadRun(runID)
		if err != nil {
			t.Fatal(err)
		}
		runsDir, _ := supervise.RunsDir()
		wantInput := filepath.Join(runsDir, fmt.Sprintf("%d.input.items.txt", runID))
		if rec.MCP == nil || !slices.Contains(rec.MCP.InputFiles, wantInput) {
			t.Fatalf("expected durable input %s in rec.MCP.InputFiles, got %+v", wantInput, rec.MCP)
		}
		if _, err := os.Stat(wantInput); err != nil {
			t.Fatalf("durable input file missing: %v", err)
		}
		gotData, _ := gotSC["data"].(map[string]interface{})
		if gotData["target"] != wantInput {
			t.Fatalf("expected checksum data.target=%q (durable input), got %q", wantInput, gotData["target"])
		}
		delete(gotData, "target")
		if wantData, ok := wantSC["data"].(map[string]interface{}); ok {
			delete(wantData, "target")
		}
		if !reflect.DeepEqual(gotSC, wantSC) {
			t.Fatalf("checksum parity mismatch:\ngot:  %v\nwant: %v", gotSC, wantSC)
		}
	})

	t.Run("permanent_no_undo_parity", func(t *testing.T) {
		work := t.TempDir()
		stateDir := t.TempDir()
		t.Setenv(statedir.EnvOverride, stateDir)

		copySrc := filepath.Join(work, "copy-src.txt")
		moveSrc := filepath.Join(work, "move-src.txt")
		cbSrc := filepath.Join(work, "cb-src.txt")
		mbSrc := filepath.Join(work, "mb-src.txt")
		delSrc := filepath.Join(work, "del-src.txt")
		dstDir := filepath.Join(work, "dst")
		if err := os.MkdirAll(dstDir, 0o700); err != nil {
			t.Fatal(err)
		}
		for _, p := range []string{copySrc, moveSrc, cbSrc, mbSrc, delSrc} {
			if err := os.WriteFile(p, []byte("safety"), 0o600); err != nil {
				t.Fatal(err)
			}
		}

		c := startMcpWithState(t, work, stateDir)
		ops := []struct {
			name string
			tool string
			args map[string]interface{}
		}{
			{"copy", "copy", map[string]interface{}{"sources": []string{copySrc}, "destination": dstDir, "background": true}},
			{"move", "move", map[string]interface{}{"sources": []string{moveSrc}, "destination": dstDir, "yes": true, "background": true}},
			{"copy_batch", "copy_batch", map[string]interface{}{"items": []map[string]string{{"src": cbSrc, "dst": filepath.Join(dstDir, "cb.txt")}}, "background": true}},
			{"move_batch", "move_batch", map[string]interface{}{"items": []map[string]string{{"src": mbSrc, "dst": filepath.Join(dstDir, "mb.txt")}}, "yes": true, "background": true}},
			{"delete", "delete", map[string]interface{}{"paths": []string{delSrc}, "yes": true, "background": true}},
		}
		reqID := 1
		for _, op := range ops {
			rStart := mcpCallTool(t, c, reqID, op.tool, op.args)
			reqID++
			if rStart["isError"] != false {
				t.Fatalf("%s start failed: %v", op.name, rStart)
			}
			runID := int(decodeStructuredJSON(t, rStart)["id"].(float64))
			rDone := mcpCallTool(t, c, reqID, mcpBackgroundRunToolName, map[string]interface{}{
				"id":     runID,
				"wait":   "30s",
				"result": true,
			})
			reqID++
			if rDone["isError"] != false {
				t.Fatalf("%s wait+result failed: %v", op.name, rDone)
			}
			if sc := decodeStructuredJSON(t, rDone); sc["exitCode"] != float64(0) {
				t.Fatalf("%s exitCode=%v (sc=%v)", op.name, sc["exitCode"], sc)
			}
			rec, err := supervise.LoadRun(runID)
			if err != nil {
				t.Fatalf("LoadRun(%d): %v", runID, err)
			}
			if !slices.Contains(rec.Config.Args, "--permanent") {
				t.Fatalf("%s detached args missing --permanent: %v", op.name, rec.Config.Args)
			}
			for _, a := range rec.Config.Args {
				if a == "--background" || a == "-background" {
					t.Fatalf("%s detached args leaked CLI %s: %v", op.name, a, rec.Config.Args)
				}
			}
		}

		// Permanent delete/move leave sources gone and no undo journals.
		for _, gone := range []string{moveSrc, mbSrc, delSrc} {
			if _, err := os.Stat(gone); !errors.Is(err, fs.ErrNotExist) {
				t.Fatalf("expected %s gone after permanent op: err=%v", gone, err)
			}
		}
		if journals := listUndoJournalFiles(t, stateDir); len(journals) != 0 {
			t.Fatalf("permanent background ops left undo journals: %v", journals)
		}
		rUndo := mcpCallTool(t, c, reqID, "undo", map[string]interface{}{})
		if rUndo["isError"] != false {
			t.Fatalf("undo list failed: %v", rUndo)
		}
		undoSC := decodeStructuredJSON(t, rUndo)
		if data, ok := undoSC["data"].(map[string]interface{}); ok {
			if runs, ok := data["runs"].([]interface{}); ok && len(runs) != 0 {
				t.Fatalf("expected no undoable runs after permanent background ops, got %v", runs)
			}
		}
	})
}

func TestMCPBackgroundRunCursorStreaming(t *testing.T) {
	s, _ := testMCPBgServer(t)
	bgTool := testMCPBgTools(t)[mcpBackgroundRunToolName]

	stdoutData := strings.Repeat("O", 70*1024) + "END-OUT"
	stderrData := "err-line-1\nerr-line-2\n"
	now := time.Now().UTC()
	testMCPBgWriteRun(t, supervise.Record{
		ID:         11,
		Status:     supervise.StatusPassed,
		CreatedAt:  now,
		FinishedAt: now.Add(time.Second),
		Result:     &supervise.Result{Status: supervise.StatusPassed, ExitCode: 0, DurationMs: 42},
		MCP:        &supervise.MCPMeta{Tool: mcpProgramToolName},
	}, stdoutData, stderrData)

	// Invalid cursor arguments and stream+result conflict fail with errMcpUnknownArgument.
	for name, args := range map[string]map[string]interface{}{
		"bad stream":    {"id": 11, "stream": "stdin"},
		"neg offset":    {"id": 11, "offset": -1},
		"float offset":  {"id": 11, "offset": 1.5},
		"zero maxBytes": {"id": 11, "maxBytes": 0},
		"str maxBytes":  {"id": 11, "maxBytes": "64"},
		"with result":   {"id": 11, "stream": "stdout", "result": true},
	} {
		if _, err := s.callWithAnswerOnce(testMCPBgNewCall("bad"), bgTool, testMCPBgArgs(t, args), false); !errors.Is(err, errMcpUnknownArgument) {
			t.Errorf("%s: err=%v, want errMcpUnknownArgument", name, err)
		}
	}

	// First chunk clamps maxBytes above 65536 down to 65536.
	res1, err := s.callWithAnswerOnce(testMCPBgNewCall("c1"), bgTool, testMCPBgArgs(t, map[string]interface{}{
		"id":       11,
		"stream":   "stdout",
		"offset":   0,
		"maxBytes": 200000,
	}), false)
	if err != nil || res1["isError"] != false {
		t.Fatalf("chunk 1 failed: res=%v err=%v", res1, err)
	}
	var sc1 map[string]interface{}
	if err := json.Unmarshal(res1["structuredContent"].(json.RawMessage), &sc1); err != nil {
		t.Fatal(err)
	}
	chunk1 := sc1["chunk"].(string)
	if len(chunk1) != supervise.MaxOutputChunkBytes || sc1["hasMore"] != true || sc1["eof"] != false || sc1["nextOffset"] != float64(supervise.MaxOutputChunkBytes) {
		t.Fatalf("unexpected chunk 1 metadata: len=%d sc=%v", len(chunk1), sc1)
	}

	// Second chunk finishes stdout with answerOnce enabled.
	res2, err := s.callWithAnswerOnce(testMCPBgNewCall("c2"), bgTool, testMCPBgArgs(t, map[string]interface{}{
		"id":     11,
		"stream": "stdout",
		"offset": int(sc1["nextOffset"].(float64)),
	}), true)
	if err != nil || res2["isError"] != false {
		t.Fatalf("chunk 2 failed: res=%v err=%v", res2, err)
	}
	if !reflect.DeepEqual(res2["content"], mcpText(mcpAnswerOnceText)) {
		t.Fatalf("answerOnce content mismatch on chunk 2: %v", res2["content"])
	}
	var sc2 map[string]interface{}
	if err := json.Unmarshal(res2["structuredContent"].(json.RawMessage), &sc2); err != nil {
		t.Fatal(err)
	}
	if chunk1+sc2["chunk"].(string) != stdoutData || sc2["hasMore"] != false || sc2["eof"] != true {
		t.Fatalf("unexpected chunk 2: eof=%v hasMore=%v", sc2["eof"], sc2["hasMore"])
	}

	// stderr stream read with offset.
	resErr, err := s.callWithAnswerOnce(testMCPBgNewCall("ce"), bgTool, testMCPBgArgs(t, map[string]interface{}{
		"id":     11,
		"stream": "stderr",
		"offset": len("err-line-1\n"),
	}), false)
	if err != nil || resErr["isError"] != false {
		t.Fatalf("stderr chunk failed: res=%v err=%v", resErr, err)
	}
	var scErr map[string]interface{}
	if err := json.Unmarshal(resErr["structuredContent"].(json.RawMessage), &scErr); err != nil {
		t.Fatal(err)
	}
	if scErr["stream"] != "stderr" || scErr["chunk"] != "err-line-2\n" || scErr["eof"] != true {
		t.Fatalf("unexpected stderr chunk: %v", scErr)
	}
}
