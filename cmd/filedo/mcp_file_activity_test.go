//go:build windows

package main

import (
	"bufio"
	"context"
	"encoding/json"
	"fmt"
	"io"
	"os"
	"os/exec"
	"path/filepath"
	"reflect"
	"strconv"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"filedo/servwire"
	"filedo/statedir"

	"golang.org/x/sys/windows"
)

const (
	testMcpActivityModeEnv = "FILEDO_TEST_MCP_ACTIVITY_MODE"
	testMcpActivityPipeEnv = "FILEDO_TEST_MCP_ACTIVITY_PIPE"
	testMcpActivityPIDEnv  = "FILEDO_TEST_MCP_ACTIVITY_PID"
)

// TestMcpFileActivityHelperProcess runs either a real mcpServer loop or the
// real CLI main() wired to a test servwire.ListenForTest pipe. Its name matches
// helperRunArg in fdsec_cli_test.go so TestMain skips rebuilding filedoExe.
func TestMcpFileActivityHelperProcess(t *testing.T) {
	mode := os.Getenv(testMcpActivityModeEnv)
	if mode == "" {
		return
	}
	pipe := os.Getenv(testMcpActivityPipeEnv)
	pid, _ := strconv.Atoi(os.Getenv(testMcpActivityPIDEnv))
	resetFileActivityBackoff()
	askIndexService = servwire.NewClientAt(pipe, func() (uint32, error) { return uint32(pid), nil }).Call

	switch mode {
	case "mcp":
		out := os.Stdout
		os.Stdout = os.Stderr
		stopDir, err := os.MkdirTemp("", ownerTempPattern(mcpTempPrefix))
		if err != nil {
			fmt.Fprintf(os.Stderr, "helper mcp temp dir: %v\n", err)
			os.Exit(2)
		}
		defer func() { _ = removeDirWithRetry(stopDir, tempDirRemoveRetry) }()
		s := &mcpServer{
			exe:             os.Args[0],
			stopDir:         stopDir,
			out:             out,
			slots:           make(chan struct{}, mcpParallel),
			running:         map[*mcpCall]bool{},
			noHistory:       true,
			gc:              startSessionGC(sessionGCIdleAfter),
			remoteDone:      make(chan struct{}),
			childArgsPrefix: []string{"-test.run=^TestMcpFileActivityHelperProcess$", "--"},
			childBaseEnv: []string{
				testMcpActivityModeEnv + "=cli",
				testMcpActivityPipeEnv + "=" + pipe,
				testMcpActivityPIDEnv + "=" + strconv.Itoa(pid),
			},
		}
		s.initFileActivitySessionLocked()
		code := s.serveStdio(os.Stdin)
		os.Exit(code)
	case "cli":
		idx := -1
		for i, a := range os.Args {
			if a == "--" {
				idx = i
				break
			}
		}
		if idx < 0 || idx+1 >= len(os.Args) {
			fmt.Fprintf(os.Stderr, "helper cli missing -- args: %v\n", os.Args)
			os.Exit(2)
		}
		os.Args = append([]string{os.Args[0]}, os.Args[idx+1:]...)
		main()
		os.Exit(globalExitCode)
	default:
		fmt.Fprintf(os.Stderr, "unknown helper mode %q\n", mode)
		os.Exit(2)
	}
}

func startMcpWithActivityPipe(t *testing.T, wd, pipe string, pipePID int, extraEnv ...string) *mcpClient {
	t.Helper()
	cmd := exec.Command(os.Args[0], "-test.run=^TestMcpFileActivityHelperProcess$")
	cmd.Dir = wd
	env := mergeChildEnv(os.Environ(), append([]string{
		statedir.EnvOverride + "=" + wd,
		testMcpActivityModeEnv + "=mcp",
		testMcpActivityPipeEnv + "=" + pipe,
		testMcpActivityPIDEnv + "=" + strconv.Itoa(pipePID),
	}, extraEnv...))
	cmd.Env = env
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
		done := make(chan struct{})
		go func() {
			_ = cmd.Wait()
			close(done)
		}()
		select {
		case <-done:
		case <-time.After(3 * time.Second):
			_ = cmd.Process.Kill()
			<-done
		}
	})
	return c
}

func mcpCallJSONToolWithClientInfo(t *testing.T, srv *mcpClient, id int, name string, args map[string]interface{}, clientName, clientVer string) (bool, map[string]interface{}, string) {
	t.Helper()
	argsJSON, err := json.Marshal(args)
	if err != nil {
		t.Fatal(err)
	}
	meta := fmt.Sprintf(`"_meta":{"io.modelcontextprotocol/protocolVersion":"2026-07-28","io.modelcontextprotocol/clientCapabilities":{},"io.modelcontextprotocol/clientInfo":{"name":%q,"version":%q}}`, clientName, clientVer)
	req := fmt.Sprintf(`{"jsonrpc":"2.0","id":%d,"method":"tools/call","params":{"name":%q,"arguments":%s,%s}}`, id, name, argsJSON, meta)
	res := srv.result(req)
	isErr, _ := res["isError"].(bool)
	var sc map[string]interface{}
	if rawSC, ok := res["structuredContent"].(map[string]interface{}); ok {
		sc = rawSC
	}
	var text string
	if items, ok := res["content"].([]interface{}); ok && len(items) > 0 {
		if first, ok := items[0].(map[string]interface{}); ok {
			text, _ = first["text"].(string)
		}
	}
	return isErr, sc, text
}

func TestMcpFileActivityTwoSessionsEndToEnd(t *testing.T) {
	start := time.Date(2026, 12, 29, 14, 0, 0, 0, time.UTC)
	srv := newFakeFileActivityServer(start)
	pipe := serveIndex(t, srv.handle)

	dir := t.TempDir()
	stateA := filepath.Join(t.TempDir(), "state-a")
	stateB := filepath.Join(t.TempDir(), "state-b")
	if err := os.MkdirAll(stateA, 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.MkdirAll(stateB, 0o755); err != nil {
		t.Fatal(err)
	}

	// Both servers share the exact same inherited host/agent env vars to prove
	// per-mcpServer session IDs remain distinct.
	sharedHostEnv := []string{
		"SZA_AGENT_ID=same-parent-host",
		defaultAgentIDEnv + "=same-parent-agent",
	}
	sessA := startMcpWithActivityPipe(t, stateA, pipe, os.Getpid(), sharedHostEnv...)
	sessB := startMcpWithActivityPipe(t, stateB, pipe, os.Getpid(), sharedHostEnv...)

	idA, idB := 0, 0
	callA := func(name string, args map[string]interface{}) (bool, map[string]interface{}, string) {
		idA++
		return mcpCallJSONToolWithClientInfo(t, sessA, idA, name, args, "claude-code", "1.0")
	}
	callB := func(name string, args map[string]interface{}) (bool, map[string]interface{}, string) {
		idB++
		return mcpCallJSONToolWithClientInfo(t, sessB, idB, name, args, "codex", "2.0")
	}
	readDisk := func(p string) string {
		t.Helper()
		b, err := os.ReadFile(p)
		if err != nil {
			t.Fatal(err)
		}
		return string(b)
	}
	assertNoHints := func(label string, sc map[string]interface{}) {
		t.Helper()
		data, _ := sc["data"].(map[string]interface{})
		if _, has := data["otherSessions"]; has {
			t.Fatalf("%s unexpectedly had otherSessions: %+v", label, data)
		}
		if _, has := data["otherSessionHint"]; has {
			t.Fatalf("%s unexpectedly had otherSessionHint: %+v", label, data)
		}
	}

	// Scenario 1: Session A write_text -> Session B read_text sees otherSessions + otherSessionHint.
	shared := filepath.Join(dir, "shared.txt")
	if isErr, _, txt := callA("write_text", map[string]interface{}{"path": shared, "text": "v1\n", "mode": "replace"}); isErr {
		t.Fatalf("session A write v1 failed: %s", txt)
	}
	srv.advance(40 * time.Second)
	isErr, sc, txt := callB("read_text", map[string]interface{}{"files": []map[string]string{{"path": shared}}})
	if isErr {
		t.Fatalf("session B read v1 failed: %s", txt)
	}
	data := sc["data"].(map[string]interface{})
	wantV1Hint := "another session (claude-code) wrote this version 40 seconds ago"
	if data["otherSessionHint"] != wantV1Hint {
		t.Fatalf("scenario 1 hint = %#v, want %q (data=%+v)", data["otherSessionHint"], wantV1Hint, data)
	}
	peers, ok := data["otherSessions"].([]interface{})
	if !ok || len(peers) != 1 {
		t.Fatalf("scenario 1 otherSessions = %#v, want 1 peer", data["otherSessions"])
	}
	p0 := peers[0].(map[string]interface{})
	if p0["action"] != servwire.FileActivityActionWrite || p0["program"] != "claude-code" ||
		int(p0["agoSeconds"].(float64)) != 40 || p0["version"] != fileVersionFromBytes([]byte("v1\n")) {
		t.Fatalf("scenario 1 peer = %+v", p0)
	}

	// Confirm A and B reported distinct session IDs to the pipe.
	var seenA, seenB string
	for _, req := range srv.requests() {
		switch req.Program {
		case "claude-code":
			seenA = req.Session
		case "codex":
			seenB = req.Session
		}
	}
	if seenA == "" || seenB == "" || seenA == seenB {
		t.Fatalf("expected distinct session IDs for A and B, got A=%q B=%q", seenA, seenB)
	}

	// Scenario 2: Session A updates file -> Session B stale write_text (via session version memory)
	// refused on disk with source-changed and peer hint.
	if isErr, _, txt := callA("write_text", map[string]interface{}{"path": shared, "text": "v2\n", "mode": "replace"}); isErr {
		t.Fatalf("session A write v2 failed: %s", txt)
	}
	srv.advance(15 * time.Second)
	isErr, sc, txt = callB("write_text", map[string]interface{}{"path": shared, "text": "stale-from-b\n", "mode": "replace"})
	if !isErr || int(sc["exitCode"].(float64)) != 12 || sc["reason"] != reasonSourceChanged {
		t.Fatalf("scenario 2 stale write: isErr=%v sc=%+v txt=%s", isErr, sc, txt)
	}
	wantV2Hint := "another session (claude-code) wrote this version 15 seconds ago"
	data = sc["data"].(map[string]interface{})
	if data["otherSessionHint"] != wantV2Hint {
		t.Fatalf("scenario 2 data.otherSessionHint = %#v, want %q", data["otherSessionHint"], wantV2Hint)
	}
	if msg, _ := sc["message"].(string); !strings.Contains(msg, wantV2Hint) {
		t.Fatalf("scenario 2 message %q missing %q", msg, wantV2Hint)
	}
	if next, _ := sc["next"].(map[string]interface{}); next == nil || !strings.Contains(fmt.Sprint(next["hint"]), wantV2Hint) {
		t.Fatalf("scenario 2 next.hint missing %q: %+v", wantV2Hint, sc["next"])
	}
	if _, ok := data["otherSessions"].([]interface{}); !ok {
		t.Fatalf("scenario 2 missing data.otherSessions: %+v", data)
	}
	if got := readDisk(shared); got != "v2\n" {
		t.Fatalf("scenario 2 disk overwritten: %q", got)
	}

	// Scenario 3: Session B re-reads and writes -> succeeds; follow-up write succeeds;
	// B's own operations never produce a self-hint.
	isErr, sc, txt = callB("read_text", map[string]interface{}{"files": []map[string]string{{"path": shared}}})
	if isErr {
		t.Fatalf("scenario 3 re-read failed: %s", txt)
	}
	if peers, ok := sc["data"].(map[string]interface{})["otherSessions"].([]interface{}); ok {
		for _, rawPeer := range peers {
			if rawPeer.(map[string]interface{})["session"] == seenB {
				t.Fatalf("scenario 3 self-session leaked into otherSessions: %+v", peers)
			}
		}
	}
	if isErr, _, txt := callB("write_text", map[string]interface{}{"path": shared, "text": "v3\n", "mode": "replace"}); isErr {
		t.Fatalf("scenario 3 write v3 failed: %s", txt)
	}
	if isErr, _, txt := callB("write_text", map[string]interface{}{"path": shared, "text": "v4\n", "mode": "replace"}); isErr {
		t.Fatalf("scenario 3 follow-up write v4 failed: %s", txt)
	}
	if got := readDisk(shared); got != "v4\n" {
		t.Fatalf("scenario 3 disk = %q, want v4", got)
	}

	solo := filepath.Join(dir, "only-b.txt")
	if isErr, sc, txt := callB("write_text", map[string]interface{}{"path": solo, "text": "hello\n", "mode": "replace"}); isErr {
		t.Fatalf("solo write failed: %s", txt)
	} else {
		assertNoHints("solo write", sc)
	}
	if isErr, sc, txt := callB("read_text", map[string]interface{}{"files": []map[string]string{{"path": solo}}}); isErr {
		t.Fatalf("solo read 1 failed: %s", txt)
	} else {
		assertNoHints("solo read 1", sc)
	}
	if isErr, sc, txt := callB("replace_text", map[string]interface{}{"paths": []string{solo}, "pairs": []map[string]string{{"old": "hello", "new": "world"}}}); isErr {
		t.Fatalf("solo replace failed: %s", txt)
	} else {
		assertNoHints("solo replace", sc)
	}
	if isErr, sc, txt := callB("read_text", map[string]interface{}{"files": []map[string]string{{"path": solo}}}); isErr {
		t.Fatalf("solo read 2 failed: %s", txt)
	} else {
		assertNoHints("solo read 2", sc)
	}
	if isErr, sc, txt := callB("write_text", map[string]interface{}{"path": solo, "text": "final\n", "mode": "replace"}); isErr {
		t.Fatalf("solo write 2 failed: %s", txt)
	} else {
		assertNoHints("solo write 2", sc)
	}

	// Scenario 4a: delete hint + stale write refusal.
	delFile := filepath.Join(dir, "del.txt")
	if err := os.WriteFile(delFile, []byte("gone-soon\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	if isErr, _, txt := callB("read_text", map[string]interface{}{"files": []map[string]string{{"path": delFile}}}); isErr {
		t.Fatalf("del read B failed: %s", txt)
	}
	srv.resetHistory()
	if isErr, _, txt := callA("delete", map[string]interface{}{"paths": []string{delFile}, "yes": true, "dry-run": true}); isErr {
		t.Fatalf("dry-run delete failed: %s", txt)
	}
	if len(srv.requests()) != 0 {
		t.Fatalf("dry-run delete unexpectedly emitted activity requests: %+v", srv.requests())
	}
	if isErr, _, txt := callA("delete", map[string]interface{}{"paths": []string{delFile}, "yes": true}); isErr {
		t.Fatalf("session A delete failed: %s", txt)
	}
	srv.advance(5 * time.Second)
	wantDelHint := "another session (claude-code) deleted this file 5 seconds ago"
	// Check stale write_text BEFORE re-reading with if-exists (which refreshes B's cache to "missing").
	isErr, sc, txt = callB("write_text", map[string]interface{}{"path": delFile, "text": "resurrect\n", "mode": "replace"})
	if !isErr || sc["reason"] != reasonSourceChanged || sc["data"].(map[string]interface{})["changeKind"] != versionChangeDeleted {
		t.Fatalf("stale write after delete: isErr=%v sc=%+v txt=%s", isErr, sc, txt)
	}
	if got := sc["data"].(map[string]interface{})["otherSessionHint"]; got != wantDelHint {
		t.Fatalf("stale write after delete hint = %#v, want %q", got, wantDelHint)
	}
	isErr, sc, txt = callB("read_text", map[string]interface{}{"files": []map[string]string{{"path": delFile}}, "if-exists": true})
	if isErr {
		t.Fatalf("session B read deleted file failed: %s", txt)
	}
	if got := sc["data"].(map[string]interface{})["otherSessionHint"]; got != wantDelHint {
		t.Fatalf("delete read hint = %#v, want %q", got, wantDelHint)
	}

	// Scenario 4b: move hint + stale write refusal.
	moveSrc := filepath.Join(dir, "move-src.txt")
	moveDst := filepath.Join(dir, "move-dst.txt")
	if err := os.WriteFile(moveSrc, []byte("move-me\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	if isErr, _, txt := callB("read_text", map[string]interface{}{"files": []map[string]string{{"path": moveSrc}}}); isErr {
		t.Fatalf("move-src read B failed: %s", txt)
	}
	srv.resetHistory()
	if isErr, _, txt := callA("move", map[string]interface{}{"sources": []string{moveSrc}, "to": moveDst, "yes": true, "dry-run": true}); isErr {
		t.Fatalf("dry-run move failed: %s", txt)
	}
	if len(srv.requests()) != 0 {
		t.Fatalf("dry-run move unexpectedly emitted activity requests: %+v", srv.requests())
	}
	if isErr, _, txt := callA("move", map[string]interface{}{"sources": []string{moveSrc}, "to": moveDst, "yes": true}); isErr {
		t.Fatalf("session A move failed: %s", txt)
	}
	srv.advance(8 * time.Second)
	isErr, sc, txt = callB("read_text", map[string]interface{}{"files": []map[string]string{{"path": moveDst}}})
	if isErr {
		t.Fatalf("session B read move-dst failed: %s", txt)
	}
	wantMoveHint := "another session (claude-code) moved this file 8 seconds ago"
	if got := sc["data"].(map[string]interface{})["otherSessionHint"]; got != wantMoveHint {
		t.Fatalf("move dst read hint = %#v, want %q", got, wantMoveHint)
	}
	isErr, sc, txt = callB("write_text", map[string]interface{}{"path": moveSrc, "text": "stale-move\n", "mode": "replace"})
	if !isErr || sc["reason"] != reasonSourceChanged || sc["data"].(map[string]interface{})["changeKind"] != versionChangeDeleted {
		t.Fatalf("stale write after move: isErr=%v sc=%+v txt=%s", isErr, sc, txt)
	}
	if got := sc["data"].(map[string]interface{})["otherSessionHint"]; got != wantMoveHint {
		t.Fatalf("stale write after move hint = %#v, want %q", got, wantMoveHint)
	}

	// Scenario 4c: move_batch hint.
	mbSrc := filepath.Join(dir, "mb-src.txt")
	mbDst := filepath.Join(dir, "mb-dst.txt")
	if err := os.WriteFile(mbSrc, []byte("batch-move\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	if isErr, _, txt := callA("move_batch", map[string]interface{}{
		"items": []map[string]string{{"src": mbSrc, "dst": mbDst}},
		"yes":   true,
	}); isErr {
		t.Fatalf("session A move_batch failed: %s", txt)
	}
	srv.advance(6 * time.Second)
	isErr, sc, txt = callB("read_text", map[string]interface{}{"files": []map[string]string{{"path": mbDst}}})
	if isErr {
		t.Fatalf("session B read mb-dst failed: %s", txt)
	}
	wantBatchMoveHint := "another session (claude-code) moved this file 6 seconds ago"
	if got := sc["data"].(map[string]interface{})["otherSessionHint"]; got != wantBatchMoveHint {
		t.Fatalf("move_batch dst read hint = %#v, want %q", got, wantBatchMoveHint)
	}

	// Scenario 5: external edit past FileDO still refused with no false version attribution.
	extFile := filepath.Join(dir, "ext.txt")
	if isErr, _, txt := callA("write_text", map[string]interface{}{"path": extFile, "text": "v1\n", "mode": "replace"}); isErr {
		t.Fatalf("ext write A failed: %s", txt)
	}
	if isErr, _, txt := callB("read_text", map[string]interface{}{"files": []map[string]string{{"path": extFile}}}); isErr {
		t.Fatalf("ext read B failed: %s", txt)
	}
	if err := os.WriteFile(extFile, []byte("external-v2\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	isErr, sc, txt = callB("write_text", map[string]interface{}{"path": extFile, "text": "stale-ext\n", "mode": "replace"})
	if !isErr || sc["reason"] != reasonSourceChanged {
		t.Fatalf("external edit stale write: isErr=%v sc=%+v txt=%s", isErr, sc, txt)
	}
	if got := readDisk(extFile); got != "external-v2\n" {
		t.Fatalf("external file overwritten: %q", got)
	}
	if msg, _ := sc["message"].(string); strings.Contains(msg, "wrote this version") {
		t.Fatalf("external edit falsely attributed newer version: %q", msg)
	}
	if hint, _ := sc["data"].(map[string]interface{})["otherSessionHint"].(string); !strings.Contains(hint, "wrote an earlier version") {
		t.Fatalf("external edit hint = %q, want wrote an earlier version", hint)
	}
}

func TestMcpFileActivityServiceStoppedAndOlderBuildBackoff(t *testing.T) {
	assertNoHints := func(t *testing.T, label string, sc map[string]interface{}) {
		t.Helper()
		data, _ := sc["data"].(map[string]interface{})
		if _, has := data["otherSessions"]; has {
			t.Fatalf("%s unexpectedly had otherSessions: %+v", label, data)
		}
		if _, has := data["otherSessionHint"]; has {
			t.Fatalf("%s unexpectedly had otherSessionHint: %+v", label, data)
		}
	}

	t.Run("service_stopped", func(t *testing.T) {
		dir := t.TempDir()
		target := filepath.Join(dir, "offline.txt")
		deadPipe := indexTestPipe()
		sessA := startMcpWithActivityPipe(t, t.TempDir(), deadPipe, os.Getpid())
		sessB := startMcpWithActivityPipe(t, t.TempDir(), deadPipe, os.Getpid())

		idA, idB := 0, 0
		callA := func(name string, args map[string]interface{}) (bool, map[string]interface{}, string) {
			idA++
			return mcpCallJSONToolWithClientInfo(t, sessA, idA, name, args, "claude-code", "1.0")
		}
		callB := func(name string, args map[string]interface{}) (bool, map[string]interface{}, string) {
			idB++
			return mcpCallJSONToolWithClientInfo(t, sessB, idB, name, args, "codex", "2.0")
		}

		for _, tc := range []struct {
			label string
			call  func(string, map[string]interface{}) (bool, map[string]interface{}, string)
			tool  string
			args  map[string]interface{}
		}{
			{"A write", callA, "write_text", map[string]interface{}{"path": target, "text": "one\n", "mode": "replace"}},
			{"B read", callB, "read_text", map[string]interface{}{"files": []map[string]string{{"path": target}}}},
			{"A replace", callA, "replace_text", map[string]interface{}{"paths": []string{target}, "pairs": []map[string]string{{"old": "one", "new": "two"}}}},
			{"B read 2", callB, "read_text", map[string]interface{}{"files": []map[string]string{{"path": target}}}},
			{"A read", callA, "read_text", map[string]interface{}{"files": []map[string]string{{"path": target}}}},
			{"B replace", callB, "replace_text", map[string]interface{}{"paths": []string{target}, "pairs": []map[string]string{{"old": "two", "new": "three"}}}},
		} {
			isErr, sc, txt := tc.call(tc.tool, tc.args)
			if isErr {
				t.Fatalf("%s failed: %s", tc.label, txt)
			}
			assertNoHints(t, tc.label, sc)
		}

		// External edit on disk is still refused even with service stopped.
		if err := os.WriteFile(target, []byte("disk-edit\n"), 0o644); err != nil {
			t.Fatal(err)
		}
		isErr, sc, txt := callB("write_text", map[string]interface{}{"path": target, "text": "stale\n", "mode": "replace"})
		if !isErr || sc["reason"] != reasonSourceChanged {
			t.Fatalf("offline stale write: isErr=%v sc=%+v txt=%s", isErr, sc, txt)
		}
		assertNoHints(t, "offline stale write", sc)
	})

	t.Run("older_service_backoff", func(t *testing.T) {
		var dials atomic.Int32
		oldPipe := serveIndex(t, func(context.Context, *servwire.Request, windows.Token) *servwire.Answer {
			dials.Add(1)
			return servwire.Refuse(servwire.RefusalBadRequest)
		})
		dir := t.TempDir()
		target := filepath.Join(dir, "older.txt")
		if err := os.WriteFile(target, []byte("alpha\n"), 0o644); err != nil {
			t.Fatal(err)
		}

		sessA := startMcpWithActivityPipe(t, t.TempDir(), oldPipe, os.Getpid())
		id := 0
		call := func(name string, args map[string]interface{}) (bool, map[string]interface{}, string) {
			id++
			return mcpCallJSONToolWithClientInfo(t, sessA, id, name, args, "claude-code", "1.0")
		}

		for i := 0; i < 3; i++ {
			isErr, sc, txt := call("read_text", map[string]interface{}{"files": []map[string]string{{"path": target}}})
			if isErr {
				t.Fatalf("older read %d failed: %s", i, txt)
			}
			assertNoHints(t, fmt.Sprintf("older read %d", i), sc)
		}
		isErr, sc, txt := call("replace_text", map[string]interface{}{
			"paths": []string{target},
			"pairs": []map[string]string{{"old": "alpha", "new": "beta"}},
		})
		if isErr {
			t.Fatalf("older replace failed: %s", txt)
		}
		assertNoHints(t, "older replace", sc)

		if got := dials.Load(); got != 1 {
			t.Fatalf("older service dial count = %d, want 1 (backoff must suppress repeated dials)", got)
		}
	})
}

func TestMcpFileActivityRemoteDeleteMoveSkipsLocalActivity(t *testing.T) {
	var calls atomic.Int32
	useFakeFileActivityHook(t, func(context.Context, servwire.Request) (*servwire.Answer, error) {
		calls.Add(1)
		return &servwire.Answer{OK: true, FileActivity: &servwire.FileActivityAnswer{}}, nil
	}, 200*time.Millisecond)

	s := &mcpServer{running: map[*mcpCall]bool{}}
	ci := &agentMCPClientInfo{Name: "claude-code", Version: "1.0"}

	// delete remote
	delArgs := map[string]json.RawMessage{"paths": json.RawMessage(`["D:\\remote\\a.txt"]`)}
	delRes := map[string]interface{}{
		"isError":           false,
		"structuredContent": json.RawMessage(`{"exitCode":0,"numbers":{"deletedFiles":1},"data":{}}`),
	}
	s.recordToolVersionResult("BoxA", "delete", delArgs, delRes, ci)

	// move remote
	mvArgs := map[string]json.RawMessage{
		"sources": json.RawMessage(`["D:\\remote\\a.txt"]`),
		"to":      json.RawMessage(`"D:\\remote\\b.txt"`),
	}
	mvRes := map[string]interface{}{
		"isError":           false,
		"structuredContent": json.RawMessage(`{"exitCode":0,"numbers":{"movedFiles":1},"artifacts":{"destination":"D:\\remote\\b.txt"},"data":{}}`),
	}
	s.recordToolVersionResult("BoxA", "move", mvArgs, mvRes, ci)

	// move_batch remote
	mbRes := map[string]interface{}{
		"isError":           false,
		"structuredContent": json.RawMessage(`{"exitCode":0,"data":{"files":[{"src":"D:\\remote\\c.txt","dst":"D:\\remote\\d.txt","status":"moved","sha256":"0123456789abcdef0123456789abcdef0123456789abcdef0123456789abcdef"}]}}`),
	}
	s.recordToolVersionResult("BoxA", "move_batch", nil, mbRes, ci)

	if got := calls.Load(); got != 0 {
		t.Fatalf("remote delete/move/move_batch made %d local file-activity calls, want 0", got)
	}
}

func TestMcpFileActivitySpareEnvPropagation(t *testing.T) {
	// 1. decodeMcpSpareLine handles both legacy array form and {args, env} payload.
	args, env, ok := decodeMcpSpareLine([]byte(`["--json","exists","C:\\tmp"]` + "\n"))
	if !ok || !reflect.DeepEqual(args, []string{"--json", "exists", `C:\tmp`}) || len(env) != 0 {
		t.Fatalf("legacy decode = (%v, %v, %v)", args, env, ok)
	}
	payloadLine, _ := json.Marshal(mcpSparePayload{
		Args: []string{"--json", "exists", `C:\tmp`},
		Env:  []string{fileActivitySessionHintEnv + "=spare-sess-1"},
	})
	args, env, ok = decodeMcpSpareLine(payloadLine)
	if !ok || !reflect.DeepEqual(args, []string{"--json", "exists", `C:\tmp`}) ||
		!reflect.DeepEqual(env, []string{fileActivitySessionHintEnv + "=spare-sess-1"}) {
		t.Fatalf("payload decode = (%v, %v, %v)", args, env, ok)
	}
	if _, _, ok := decodeMcpSpareLine([]byte(`{"args":[]}`)); ok {
		t.Fatalf("empty payload args unexpectedly decoded ok")
	}

	// 2. Real pre-started spare accepts {args, env} payload and executes command cleanly.
	dir := t.TempDir()
	p, err := startMcpSpare(filedoExe)
	if err != nil {
		t.Fatal(err)
	}
	if err := p.giveWithEnv([]string{"--json", "exists", dir, "nohist"}, []string{
		fileActivitySessionHintEnv + "=spare-e2e-session",
		agentMCPClientNameEnv + "=claude-code",
	}); err != nil {
		t.Fatal(err)
	}
	if err := p.cmd.Wait(); err != nil {
		t.Fatalf("spare wait failed: %v (out=%s)", err, p.out.String())
	}
	out, err := io.ReadAll(p.out)
	if err != nil {
		t.Fatal(err)
	}
	var ans map[string]interface{}
	if err := json.Unmarshal(out, &ans); err != nil {
		t.Fatalf("spare output not JSON: %v (%q)", err, out)
	}
	if ans["status"] != "done" || int(ans["exitCode"].(float64)) != 0 {
		t.Fatalf("spare answer = %+v", ans)
	}
}
