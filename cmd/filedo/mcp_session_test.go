//go:build windows

package main

import (
	"bufio"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"reflect"
	"slices"
	"strconv"
	"strings"
	"sync"
	"testing"
	"time"

	"golang.org/x/sys/windows"

	"filedo/sessionhost"
	"filedo/statedir"
)

const mcpSessionHelperEnv = "GO_WANT_MCP_SESSION_HELPER"
const mcpSessionExeEnv = "MCP_SESSION_TEST_FILEDO_EXE"

// TestMcpSessionHelperProcess stands in for managed agent programs during
// MCP+CLI session E2E tests. Its name matches helperRunArg in fdsec_cli_test.go
// so TestMain skips rebuilding filedoExe inside helper subprocesses.
func TestMcpSessionHelperProcess(t *testing.T) {
	mode := os.Getenv(mcpSessionHelperEnv)
	if mode == "" {
		return
	}
	switch mode {
	case "raw":
		mcpHelperRaw()
	case "claude":
		mcpHelperClaude()
	case "codex":
		mcpHelperCodex()
	case "acp":
		mcpHelperACP()
	case "grandchild":
		mcpHelperGrandchild()
	case "sleep":
		time.Sleep(60 * time.Second)
	case "nested-child":
		mcpHelperNestedChild()
	default:
		fmt.Fprintf(os.Stderr, "unknown helper mode %q\n", mode)
		os.Exit(2)
	}
	os.Exit(0)
}

func mcpHelperEmitJSON(mu *sync.Mutex, v any) {
	b, err := json.Marshal(v)
	if err != nil {
		return
	}
	mu.Lock()
	defer mu.Unlock()
	fmt.Println(string(b))
}

func mcpHelperFlagVal(args []string, flag string) string {
	for i := 0; i < len(args); i++ {
		if args[i] == flag && i+1 < len(args) {
			return args[i+1]
		}
		if strings.HasPrefix(args[i], flag+"=") {
			return strings.TrimPrefix(args[i], flag+"=")
		}
	}
	return ""
}

func mcpHelperRaw() {
	fmt.Printf("READY pid=%d\n", os.Getpid())
	if v := os.Getenv("TEST_SECRET_TOKEN"); v != "" {
		fmt.Printf("SECRET=%s\n", v)
	}
	sc := bufio.NewScanner(os.Stdin)
	for sc.Scan() {
		line := sc.Text()
		fmt.Printf("ECHO:%s\n", line)
		if strings.TrimSpace(line) == "quit" {
			break
		}
	}
}

func mcpHelperGrandchild() {
	cmd := exec.Command(os.Args[0], "-test.run=^TestMcpSessionHelperProcess$")
	cmd.Env = append(os.Environ(), mcpSessionHelperEnv+"=sleep")
	if err := cmd.Start(); err != nil {
		fmt.Fprintf(os.Stderr, "grandchild start failed: %v\n", err)
		os.Exit(3)
	}
	fmt.Printf("CHILD_PID=%d\n", os.Getpid())
	fmt.Printf("GRANDCHILD_PID=%d\n", cmd.Process.Pid)
	// Ignore stdin EOF so polite stop times out and TerminateJobObject kills the tree.
	time.Sleep(60 * time.Second)
}

func mcpHelperNestedChild() {
	exe := os.Getenv(mcpSessionExeEnv)
	fmt.Printf("PARENT_ENV_ID=%s\n", os.Getenv(sessionhost.EnvSessionID))
	fmt.Printf("PARENT_ENV_DEPTH=%s\n", os.Getenv(sessionhost.EnvSessionDepth))
	cmd := exec.Command(exe, "session", "start", "--profile", "raw", "--title", "nested-child", "--env", mcpSessionHelperEnv+"=raw", "--json")
	cmd.Env = os.Environ()
	out, err := cmd.CombinedOutput()
	fmt.Printf("CHILD_START_ERR=%v\n", err)
	fmt.Printf("CHILD_START_JSON=%s\n", strings.TrimSpace(string(out)))

	// Try starting one more when maxDepth=1 or maxSessions is hit via stdin command.
	sc := bufio.NewScanner(os.Stdin)
	for sc.Scan() {
		line := strings.TrimSpace(sc.Text())
		if strings.HasPrefix(line, "spawn ") {
			prof := strings.TrimPrefix(line, "spawn ")
			c2 := exec.Command(exe, "session", "start", "--profile", prof, "--json")
			c2.Env = os.Environ()
			o2, e2 := c2.CombinedOutput()
			fmt.Printf("SPAWN_ERR=%v\n", e2)
			fmt.Printf("SPAWN_JSON=%s\n", strings.TrimSpace(string(o2)))
		} else if line == "quit" {
			break
		}
	}
}

func mcpHelperClaude() {
	var outMu sync.Mutex
	sid := mcpHelperFlagVal(os.Args[1:], "--session-id")
	if sid == "" {
		sid = "claude-e2e-01"
	}
	var mu sync.Mutex
	inTurn := false
	turnSeq := 0
	var midNotes []string
	var activeCancel chan struct{}

	sc := bufio.NewScanner(os.Stdin)
	sc.Buffer(make([]byte, 64*1024), 1024*1024)
	for sc.Scan() {
		var msg struct {
			Type      string `json:"type"`
			RequestID string `json:"request_id"`
			Message   struct {
				Content string `json:"content"`
			} `json:"message"`
			Request struct {
				Subtype string `json:"subtype"`
			} `json:"request"`
		}
		if json.Unmarshal(sc.Bytes(), &msg) != nil {
			continue
		}
		switch msg.Type {
		case "control_request":
			if msg.Request.Subtype == "interrupt" {
				mu.Lock()
				ch := activeCancel
				activeCancel = nil
				inTurn = false
				mu.Unlock()
				if ch != nil {
					close(ch)
				}
				mcpHelperEmitJSON(&outMu, map[string]any{
					"type":       "control_response",
					"session_id": sid,
					"response":   map[string]any{"subtype": "success", "request_id": msg.RequestID},
				})
				mcpHelperEmitJSON(&outMu, map[string]any{
					"type":        "result",
					"session_id":  sid,
					"stop_reason": "tool_use",
				})
			}
		case "user":
			content := msg.Message.Content
			mu.Lock()
			if inTurn {
				midNotes = append(midNotes, content)
				mu.Unlock()
				mcpHelperEmitJSON(&outMu, map[string]any{
					"type":       "user",
					"session_id": sid,
					"isReplay":   true,
					"message":    map[string]any{"role": "user", "content": content},
				})
				continue
			}
			inTurn = true
			turnSeq++
			thisTurn := turnSeq
			cancelCh := make(chan struct{})
			activeCancel = cancelCh
			midNotes = nil
			mu.Unlock()

			if thisTurn == 1 {
				mcpHelperEmitJSON(&outMu, map[string]any{
					"type":       "system",
					"subtype":    "init",
					"session_id": sid,
				})
			}
			mcpHelperEmitJSON(&outMu, map[string]any{
				"type":       "assistant",
				"session_id": sid,
				"message":    map[string]any{"content": "START:" + content},
			})

			switch {
			case strings.Contains(content, "HOLD_CANCEL"):
				// Wait for interrupt.
			case strings.Contains(content, "HOLD"):
				go func(base string, cch chan struct{}) {
					select {
					case <-cch:
						return
					case <-time.After(150 * time.Millisecond):
					}
					mu.Lock()
					if activeCancel != cch {
						mu.Unlock()
						return
					}
					notes := append([]string(nil), midNotes...)
					midNotes = nil
					inTurn = false
					activeCancel = nil
					mu.Unlock()
					reply := "DONE:" + base
					if len(notes) > 0 {
						reply += "|NOTES:" + strings.Join(notes, ";")
					}
					mcpHelperEmitJSON(&outMu, map[string]any{
						"type":       "assistant",
						"session_id": sid,
						"message":    map[string]any{"content": reply},
					})
					mcpHelperEmitJSON(&outMu, map[string]any{
						"type":        "result",
						"session_id":  sid,
						"stop_reason": "end_turn",
					})
				}(content, cancelCh)
			default:
				mu.Lock()
				inTurn = false
				activeCancel = nil
				mu.Unlock()
				mcpHelperEmitJSON(&outMu, map[string]any{
					"type":       "assistant",
					"session_id": sid,
					"message":    map[string]any{"content": "REPLY:" + content},
				})
				mcpHelperEmitJSON(&outMu, map[string]any{
					"type":        "result",
					"session_id":  sid,
					"stop_reason": "end_turn",
				})
			}
		}
	}
}

func mcpHelperCodex() {
	var outMu sync.Mutex
	threadID := "thread-e2e-01"
	var mu sync.Mutex
	turnSeq := 0
	activeTurnID := ""
	var steered []string
	var activeCancel chan struct{}

	extractText := func(raw json.RawMessage) string {
		var p struct {
			Input []struct {
				Text string `json:"text"`
			} `json:"input"`
		}
		_ = json.Unmarshal(raw, &p)
		var parts []string
		for _, it := range p.Input {
			parts = append(parts, it.Text)
		}
		return strings.Join(parts, " ")
	}

	sc := bufio.NewScanner(os.Stdin)
	sc.Buffer(make([]byte, 64*1024), 1024*1024)
	for sc.Scan() {
		var req struct {
			ID     json.RawMessage `json:"id"`
			Method string          `json:"method"`
			Params json.RawMessage `json:"params"`
		}
		if json.Unmarshal(sc.Bytes(), &req) != nil {
			continue
		}
		switch req.Method {
		case "initialize":
			mcpHelperEmitJSON(&outMu, map[string]any{"jsonrpc": "2.0", "id": req.ID, "result": map[string]any{"userAgent": "codex-e2e/1.0"}})
		case "thread/start":
			mcpHelperEmitJSON(&outMu, map[string]any{"jsonrpc": "2.0", "id": req.ID, "result": map[string]any{"thread": map[string]any{"id": threadID}}})
		case "turn/start":
			text := extractText(req.Params)
			mu.Lock()
			turnSeq++
			tid := fmt.Sprintf("turn-%d", turnSeq)
			activeTurnID = tid
			steered = nil
			cch := make(chan struct{})
			activeCancel = cch
			mu.Unlock()
			mcpHelperEmitJSON(&outMu, map[string]any{"jsonrpc": "2.0", "id": req.ID, "result": map[string]any{"turn": map[string]any{"id": tid}}})
			mcpHelperEmitJSON(&outMu, map[string]any{"jsonrpc": "2.0", "method": "turn/started", "params": map[string]any{"turn": map[string]any{"id": tid}}})
			switch {
			case strings.Contains(text, "HOLD_CANCEL"):
			case strings.Contains(text, "HOLD"):
				go func(turnID, base string, ch chan struct{}) {
					select {
					case <-ch:
						return
					case <-time.After(150 * time.Millisecond):
					}
					mu.Lock()
					if activeTurnID != turnID {
						mu.Unlock()
						return
					}
					extra := append([]string(nil), steered...)
					steered = nil
					activeTurnID = ""
					activeCancel = nil
					mu.Unlock()
					mcpHelperEmitJSON(&outMu, map[string]any{"jsonrpc": "2.0", "method": "item/completed", "params": map[string]any{"text": "DONE:" + base + "|STEER:" + strings.Join(extra, ";")}})
					mcpHelperEmitJSON(&outMu, map[string]any{"jsonrpc": "2.0", "method": "turn/completed", "params": map[string]any{"turn": map[string]any{"id": turnID, "status": "completed"}}})
				}(tid, text, cch)
			default:
				mu.Lock()
				activeTurnID = ""
				activeCancel = nil
				mu.Unlock()
				mcpHelperEmitJSON(&outMu, map[string]any{"jsonrpc": "2.0", "method": "item/completed", "params": map[string]any{"text": "REPLY:" + text}})
				mcpHelperEmitJSON(&outMu, map[string]any{"jsonrpc": "2.0", "method": "turn/completed", "params": map[string]any{"turn": map[string]any{"id": tid, "status": "completed"}}})
			}
		case "turn/steer":
			var p struct {
				ExpectedTurnID string `json:"expectedTurnId"`
			}
			_ = json.Unmarshal(req.Params, &p)
			text := extractText(req.Params)
			mu.Lock()
			if activeTurnID == "" || p.ExpectedTurnID != activeTurnID {
				got := activeTurnID
				mu.Unlock()
				mcpHelperEmitJSON(&outMu, map[string]any{"jsonrpc": "2.0", "id": req.ID, "error": map[string]any{"code": -32001, "message": fmt.Sprintf("turn mismatch: expected %q active %q", p.ExpectedTurnID, got)}})
				continue
			}
			tid := activeTurnID
			steered = append(steered, text)
			mu.Unlock()
			mcpHelperEmitJSON(&outMu, map[string]any{"jsonrpc": "2.0", "id": req.ID, "result": map[string]any{"turnId": tid}})
			mcpHelperEmitJSON(&outMu, map[string]any{"jsonrpc": "2.0", "method": "item/completed", "params": map[string]any{"type": "userMessage", "text": text}})
		case "turn/interrupt":
			var p struct {
				TurnID string `json:"turnId"`
			}
			_ = json.Unmarshal(req.Params, &p)
			mu.Lock()
			tid := p.TurnID
			if tid == "" {
				tid = activeTurnID
			}
			ch := activeCancel
			activeCancel = nil
			activeTurnID = ""
			mu.Unlock()
			if ch != nil {
				close(ch)
			}
			mcpHelperEmitJSON(&outMu, map[string]any{"jsonrpc": "2.0", "id": req.ID, "result": map[string]any{}})
			mcpHelperEmitJSON(&outMu, map[string]any{"jsonrpc": "2.0", "method": "turn/completed", "params": map[string]any{"turn": map[string]any{"id": tid, "status": "interrupted"}}})
		}
	}
}

func mcpHelperACP() {
	var outMu sync.Mutex
	sid := "acp-e2e-01"
	var mu sync.Mutex
	handoffActive := false
	handoffFirstID := json.RawMessage(nil)
	handoffFirstText := ""
	cancelActive := false
	cancelPromptID := json.RawMessage(nil)

	extractPrompt := func(raw json.RawMessage) string {
		var p struct {
			Prompt []struct {
				Text string `json:"text"`
			} `json:"prompt"`
		}
		_ = json.Unmarshal(raw, &p)
		var parts []string
		for _, it := range p.Prompt {
			parts = append(parts, it.Text)
		}
		return strings.Join(parts, " ")
	}

	sc := bufio.NewScanner(os.Stdin)
	sc.Buffer(make([]byte, 64*1024), 1024*1024)
	for sc.Scan() {
		var req struct {
			ID     json.RawMessage `json:"id"`
			Method string          `json:"method"`
			Params json.RawMessage `json:"params"`
		}
		if json.Unmarshal(sc.Bytes(), &req) != nil {
			continue
		}
		switch req.Method {
		case "initialize":
			mcpHelperEmitJSON(&outMu, map[string]any{"jsonrpc": "2.0", "id": req.ID, "result": map[string]any{"protocolVersion": 1}})
		case "session/new":
			mcpHelperEmitJSON(&outMu, map[string]any{"jsonrpc": "2.0", "id": req.ID, "result": map[string]any{"sessionId": sid, "configOptions": []map[string]any{{"id": "model"}}}})
		case "session/set_config_option":
			mcpHelperEmitJSON(&outMu, map[string]any{"jsonrpc": "2.0", "id": req.ID, "result": map[string]any{}})
		case "session/prompt":
			text := extractPrompt(req.Params)
			mu.Lock()
			if handoffActive {
				firstID := handoffFirstID
				firstText := handoffFirstText
				handoffActive = false
				handoffFirstID = nil
				handoffFirstText = ""
				mu.Unlock()
				mcpHelperEmitJSON(&outMu, map[string]any{"jsonrpc": "2.0", "id": firstID, "result": map[string]any{"stopReason": "end_turn"}})
				go func(secondID json.RawMessage, t1, t2 string) {
					time.Sleep(100 * time.Millisecond)
					mcpHelperEmitJSON(&outMu, map[string]any{"jsonrpc": "2.0", "method": "session/update", "params": map[string]any{"sessionId": sid, "update": map[string]any{"sessionUpdate": "tool_call_update", "toolCallId": "tc-1", "status": "completed"}}})
					mcpHelperEmitJSON(&outMu, map[string]any{"jsonrpc": "2.0", "method": "session/update", "params": map[string]any{"sessionId": sid, "update": map[string]any{"sessionUpdate": "agent_message_chunk", "content": map[string]any{"text": "COMBINED:" + t1 + "|" + t2}}}})
					mcpHelperEmitJSON(&outMu, map[string]any{"jsonrpc": "2.0", "id": secondID, "result": map[string]any{"stopReason": "end_turn"}})
				}(append(json.RawMessage(nil), req.ID...), firstText, text)
				continue
			}
			if strings.Contains(text, "HOLD_HANDOFF") {
				handoffActive = true
				handoffFirstID = append(json.RawMessage(nil), req.ID...)
				handoffFirstText = text
				mu.Unlock()
				mcpHelperEmitJSON(&outMu, map[string]any{"jsonrpc": "2.0", "method": "session/update", "params": map[string]any{"sessionId": sid, "update": map[string]any{"sessionUpdate": "tool_call", "toolCallId": "tc-1", "status": "in_progress"}}})
				continue
			}
			if strings.Contains(text, "HOLD_CANCEL") {
				cancelActive = true
				cancelPromptID = append(json.RawMessage(nil), req.ID...)
				mu.Unlock()
				mcpHelperEmitJSON(&outMu, map[string]any{"jsonrpc": "2.0", "method": "session/update", "params": map[string]any{"sessionId": sid, "update": map[string]any{"sessionUpdate": "tool_call", "toolCallId": "tc-2", "status": "in_progress"}}})
				continue
			}
			mu.Unlock()
			mcpHelperEmitJSON(&outMu, map[string]any{"jsonrpc": "2.0", "method": "session/update", "params": map[string]any{"sessionId": sid, "update": map[string]any{"sessionUpdate": "agent_message_chunk", "content": map[string]any{"text": "REPLY:" + text}}}})
			mcpHelperEmitJSON(&outMu, map[string]any{"jsonrpc": "2.0", "id": req.ID, "result": map[string]any{"stopReason": "end_turn"}})
		case "session/cancel":
			mu.Lock()
			if cancelActive {
				pid := cancelPromptID
				cancelActive = false
				cancelPromptID = nil
				mu.Unlock()
				mcpHelperEmitJSON(&outMu, map[string]any{"jsonrpc": "2.0", "method": "session/update", "params": map[string]any{"sessionId": sid, "update": map[string]any{"sessionUpdate": "tool_call_update", "toolCallId": "tc-2", "status": "failed"}}})
				mcpHelperEmitJSON(&outMu, map[string]any{"jsonrpc": "2.0", "id": pid, "result": map[string]any{"stopReason": "cancelled"}})
			} else {
				mu.Unlock()
			}
		}
	}
}

func mcpSessIsAlive(pid uint32) bool {
	if pid == 0 {
		return false
	}
	h, err := windows.OpenProcess(windows.PROCESS_QUERY_LIMITED_INFORMATION, false, pid)
	if err != nil {
		return false
	}
	defer windows.CloseHandle(h)
	var code uint32
	if err := windows.GetExitCodeProcess(h, &code); err != nil {
		return false
	}
	return code == 259
}

func mcpSessWaitDead(pid uint32, timeout time.Duration) bool {
	deadline := time.Now().Add(timeout)
	for time.Now().Before(deadline) {
		if !mcpSessIsAlive(pid) {
			return true
		}
		time.Sleep(15 * time.Millisecond)
	}
	return !mcpSessIsAlive(pid)
}

func mcpSessKillPID(pid uint32) {
	if pid == 0 || !mcpSessIsAlive(pid) {
		return
	}
	h, err := windows.OpenProcess(windows.PROCESS_TERMINATE, false, pid)
	if err != nil {
		return
	}
	defer windows.CloseHandle(h)
	_ = windows.TerminateProcess(h, 1)
}

func mcpSessHelperProfile(proto sessionhost.Protocol, extraArgs ...string) map[string]any {
	args := []string{"-test.run=^TestMcpSessionHelperProcess$"}
	if len(extraArgs) > 0 {
		args = append(args, "--")
		args = append(args, extraArgs...)
	}
	return map[string]any{
		"program":  os.Args[0],
		"args":     args,
		"protocol": string(proto),
		"envAllow": []string{mcpSessionHelperEnv, mcpSessionExeEnv, statedir.EnvOverride, "TEST_SECRET_TOKEN"},
		"model":    "fake-m1",
	}
}

func mcpSessWriteSettings(t *testing.T, stateDir string, sessions map[string]any) string {
	t.Helper()
	if err := os.MkdirAll(stateDir, 0o700); err != nil {
		t.Fatal(err)
	}
	raw, err := json.Marshal(map[string]any{"sessions": sessions})
	if err != nil {
		t.Fatal(err)
	}
	p := filepath.Join(stateDir, cliSettingsFileName)
	if err := os.WriteFile(p, raw, 0o600); err != nil {
		t.Fatal(err)
	}
	return p
}

func mcpSessStartClientWithInfo(t *testing.T, stateDir, name, ver string) *mcpClient {
	t.Helper()
	c := startMcp(t, stateDir)
	params := map[string]any{
		"protocolVersion": mcpLegacyVersion,
		"capabilities":    map[string]any{},
		"clientInfo":      map[string]any{"name": name, "version": ver},
	}
	b, _ := json.Marshal(params)
	c.result(fmt.Sprintf(`{"jsonrpc":"2.0","id":1,"method":"initialize","params":%s}`, b))
	c.send(`{"jsonrpc":"2.0","method":"notifications/initialized"}`)
	return c
}

func mcpSessCall(t *testing.T, c *mcpClient, id int, args map[string]any) (map[string]any, bool) {
	t.Helper()
	raw, err := json.Marshal(map[string]any{"name": mcpSessionToolName, "arguments": args})
	if err != nil {
		t.Fatal(err)
	}
	res := c.result(fmt.Sprintf(`{"jsonrpc":"2.0","id":%d,"method":"tools/call","params":%s}`, id, raw))
	isErr, _ := res["isError"].(bool)
	sc, _ := res["structuredContent"].(map[string]any)
	return sc, isErr
}

func mcpSessCallErrCode(t *testing.T, c *mcpClient, id int, args map[string]any) int {
	t.Helper()
	raw, err := json.Marshal(map[string]any{"name": mcpSessionToolName, "arguments": args})
	if err != nil {
		t.Fatal(err)
	}
	return c.errorCode(fmt.Sprintf(`{"jsonrpc":"2.0","id":%d,"method":"tools/call","params":%s}`, id, raw))
}

func mcpSessCLI(t *testing.T, stateDir string, args ...string) (map[string]any, int) {
	t.Helper()
	cmd := exec.Command(filedoExe, append(append([]string{"--json"}, "session"), args...)...)
	cmd.Dir = stateDir
	cmd.Env = append(os.Environ(), statedir.EnvOverride+"="+stateDir)
	out, err := cmd.CombinedOutput()
	code := 0
	if err != nil {
		if ee, ok := err.(*exec.ExitError); ok {
			code = ee.ExitCode()
		} else {
			t.Fatalf("cli %v failed to run: %v (%s)", args, err, out)
		}
	}
	trimmed := strings.TrimSpace(string(out))
	if i := strings.LastIndexByte(trimmed, '\n'); i >= 0 {
		trimmed = strings.TrimSpace(trimmed[i+1:])
	}
	var doc map[string]any
	if jerr := json.Unmarshal([]byte(trimmed), &doc); jerr != nil {
		t.Fatalf("cli %v invalid JSON (code=%d): %q (%v)", args, code, string(out), jerr)
	}
	return doc, code
}

func mcpSessRegisterCleanup(t *testing.T, stateDir string) {
	t.Helper()
	t.Cleanup(func() {
		doc, code := mcpSessCLI(t, stateDir, "list", "nohist")
		if code != 0 {
			return
		}
		data, _ := doc["data"].(map[string]any)
		running, _ := data["hostRunning"].(bool)
		if !running {
			return
		}
		var hostPID uint32
		if hp, ok := data["hostPid"].(float64); ok && hp > 0 {
			hostPID = uint32(hp)
		}
		if sessions, ok := data["sessions"].([]any); ok {
			for _, item := range sessions {
				m, _ := item.(map[string]any)
				if id, _ := m["id"].(string); id != "" {
					_, _ = mcpSessCLI(t, stateDir, "stop", "--grace=200ms", "--", id)
				}
			}
		}
		if hostPID > 0 && !mcpSessWaitDead(hostPID, 2500*time.Millisecond) {
			mcpSessKillPID(hostPID)
		}
	})
}

func mcpSessReadUntil(t *testing.T, stateDir, id, substr string, timeout time.Duration) string {
	t.Helper()
	return mcpSessReadUntilLine(t, stateDir, id, timeout, substr)
}

// mcpSessReadUntilLine reads the output of a session until one line contains every part.
func mcpSessReadUntilLine(t *testing.T, stateDir, id string, timeout time.Duration, parts ...string) string {
	t.Helper()
	found := func(text string) bool {
		for _, line := range strings.Split(text, "\n") {
			if !slices.ContainsFunc(parts, func(p string) bool { return !strings.Contains(line, p) }) {
				return true
			}
		}
		return false
	}
	deadline := time.Now().Add(timeout)
	var offset int64
	var buf strings.Builder
	for time.Now().Before(deadline) {
		rem := time.Until(deadline)
		if rem > 500*time.Millisecond {
			rem = 500 * time.Millisecond
		}
		doc, code := mcpSessCLI(t, stateDir, "output", "--offset="+strconv.FormatInt(offset, 10), "--max-bytes=65536", "--follow="+strconv.FormatInt(max(rem.Milliseconds(), 50), 10)+"ms", "nohist", "--", id)
		if code != 0 {
			t.Fatalf("output read %s failed: code=%d doc=%v", id, code, doc)
		}
		data, _ := doc["data"].(map[string]any)
		if s, _ := data["data"].(string); s != "" {
			buf.WriteString(s)
		}
		if next, ok := data["nextOffset"].(float64); ok {
			offset = int64(next)
		}
		if found(buf.String()) {
			return buf.String()
		}
	}
	t.Fatalf("timed out waiting for %q in session %s output; got %q", parts, id, buf.String())
	return ""
}

func mcpSessParseKV(text, key string) uint32 {
	prefix := key + "="
	for _, line := range strings.Split(text, "\n") {
		line = strings.TrimSpace(line)
		line = strings.TrimPrefix(line, "[stdout] ")
		line = strings.TrimPrefix(line, "[stderr] ")
		if strings.HasPrefix(line, prefix) {
			n, err := strconv.ParseUint(strings.TrimPrefix(line, prefix), 10, 32)
			if err == nil {
				return uint32(n)
			}
		}
	}
	return 0
}

func TestMcpSessionToolSchemaAndCommandLine(t *testing.T) {
	tool := mcpTestTools(t)[mcpSessionToolName]
	if tool.name != mcpSessionToolName {
		t.Fatalf("missing tool %q", mcpSessionToolName)
	}
	raw, _ := json.Marshal(map[string]any{
		"action":   "output",
		"id":       "-weird-id",
		"offset":   12,
		"maxBytes": 4096,
		"follow":   "2s",
	})
	args, err := tool.arguments(raw)
	if err != nil {
		t.Fatalf("arguments(output): %v", err)
	}
	line, err := mcpSessionCommandLine(args, nil)
	if err != nil {
		t.Fatalf("mcpSessionCommandLine(output): %v", err)
	}
	want := []string{"session", "output", "nohist", "--follow=2s", "--offset=12", "--max-bytes=4096", "--", "-weird-id"}
	if !reflect.DeepEqual(line, want) {
		t.Fatalf("output line = %q, want %q", line, want)
	}

	// Reject disallowed fields.
	for _, bad := range []string{"command", "program", "args", "enabled", "host", "background"} {
		if _, err := tool.arguments(json.RawMessage(`{"action":"start","` + bad + `":true}`)); err == nil {
			t.Errorf("session accepted forbidden field %q", bad)
		}
	}

	// Raw device cwd is refused.
	rawCwd, _ := json.Marshal(map[string]any{"action": "start", "profile": "p", "cwd": `\\.\PhysicalDrive0`})
	cwdArgs, err := tool.arguments(rawCwd)
	if err != nil {
		t.Fatalf("arguments(cwd): %v", err)
	}
	if _, err := mcpSessionCommandLine(cwdArgs, nil); err == nil || !strings.Contains(err.Error(), "device") {
		t.Fatalf("expected raw device error for cwd, got %v", err)
	}

	// Sender enrichment uses clientInfo and truncates cleanly to <= 128 bytes.
	t.Setenv(sessionhost.EnvSessionID, "")
	gotSender := mcpSessionSender("", &agentMCPClientInfo{Name: strings.Repeat("a", 120), Version: "1.2.3"})
	if len(gotSender) > mcpSessionMaxSender || !strings.HasPrefix(gotSender, "aaa") {
		t.Fatalf("unexpected truncated sender len=%d val=%q", len(gotSender), gotSender)
	}
	t.Setenv(sessionhost.EnvSessionID, "sess-parent-9")
	if got := mcpSessionSender("", &agentMCPClientInfo{Name: "my-mcp", Version: "1.0"}); got != "my-mcp:sess-parent-9" {
		t.Fatalf("sender with session id = %q, want my-mcp:sess-parent-9", got)
	}

	// resources action emits nohist.
	resArgs, err := tool.arguments(json.RawMessage(`{"action":"resources"}`))
	if err != nil {
		t.Fatalf("arguments(resources): %v", err)
	}
	resLine, err := mcpSessionCommandLine(resArgs, nil)
	if err != nil || !reflect.DeepEqual(resLine, []string{"session", "resources", "nohist"}) {
		t.Fatalf("mcpSessionCommandLine(resources) = %q err=%v, want [session resources nohist]", resLine, err)
	}

	// start with slots and waitSeconds:0 emits repeatable --slot and explicit --wait=0s.
	startArgs, err := tool.arguments(json.RawMessage(`{"action":"start","profile":"p","slots":["gpu","build"],"waitSeconds":0}`))
	if err != nil {
		t.Fatalf("arguments(start slots): %v", err)
	}
	startLine, err := mcpSessionCommandLine(startArgs, nil)
	if err != nil {
		t.Fatalf("mcpSessionCommandLine(start slots): %v", err)
	}
	for _, wantTok := range []string{"--slot=gpu", "--slot=build", "--wait=0s"} {
		if !contains(startLine, wantTok) {
			t.Errorf("start line %q missing %q", startLine, wantTok)
		}
	}

	// start with agent-id, project, ticket (and camelCase agentId) forwards identity flags.
	idArgs, err := tool.arguments(json.RawMessage(`{"action":"start","profile":"p","agent-id":"a-1","project":"proj-x","ticket":"T-7"}`))
	if err != nil {
		t.Fatalf("arguments(start identity): %v", err)
	}
	idLine, err := mcpSessionCommandLine(idArgs, nil)
	if err != nil {
		t.Fatalf("mcpSessionCommandLine(start identity): %v", err)
	}
	for _, wantTok := range []string{"--agent-id=a-1", "--project=proj-x", "--ticket=T-7"} {
		if !contains(idLine, wantTok) {
			t.Errorf("identity line %q missing %q", idLine, wantTok)
		}
	}
	idCamelArgs, err := tool.arguments(json.RawMessage(`{"action":"start","profile":"p","agentId":"a-2","project":"proj-y","ticket":"T-8"}`))
	if err != nil {
		t.Fatalf("arguments(start identity camelCase): %v", err)
	}
	idCamelLine, err := mcpSessionCommandLine(idCamelArgs, nil)
	if err != nil {
		t.Fatalf("mcpSessionCommandLine(start identity camelCase): %v", err)
	}
	for _, wantTok := range []string{"--agent-id=a-2", "--project=proj-y", "--ticket=T-8"} {
		if !contains(idCamelLine, wantTok) {
			t.Errorf("camelCase identity line %q missing %q", idCamelLine, wantTok)
		}
	}

	// Singular alias slot and snake_case wait_seconds normalize cleanly.
	aliasArgs, err := tool.arguments(json.RawMessage(`{"action":"start","profile":"p","slot":"gpu","wait_seconds":5}`))
	if err != nil {
		t.Fatalf("arguments(start alias): %v", err)
	}
	aliasLine, err := mcpSessionCommandLine(aliasArgs, nil)
	if err != nil {
		t.Fatalf("mcpSessionCommandLine(start alias): %v", err)
	}
	for _, wantTok := range []string{"--slot=gpu", "--wait=5s"} {
		if !contains(aliasLine, wantTok) {
			t.Errorf("alias line %q missing %q", aliasLine, wantTok)
		}
	}

	// Invalid waitSeconds and slots values fail with errMcpUnknownArgument.
	for _, badRaw := range []string{
		`{"action":"start","profile":"p","waitSeconds":-1}`,
		fmt.Sprintf(`{"action":"start","profile":"p","waitSeconds":%d}`, sessionhost.MaxAllowedSlotWaitSeconds+1),
		`{"action":"start","profile":"p","waitSeconds":"2"}`,
		`{"action":"start","profile":"p","slots":123}`,
		`{"action":"start","profile":"p","slots":[123]}`,
	} {
		args, aerr := tool.arguments(json.RawMessage(badRaw))
		if aerr != nil {
			if !errors.Is(aerr, errMcpUnknownArgument) {
				t.Errorf("%s: arguments error %v, want errMcpUnknownArgument", badRaw, aerr)
			}
			continue
		}
		if _, cerr := mcpSessionCommandLine(args, nil); !errors.Is(cerr, errMcpUnknownArgument) {
			t.Errorf("%s: commandLine error %v, want errMcpUnknownArgument", badRaw, cerr)
		}
	}
}

// Check 1: A started session continues running after the starting caller exits.
func TestMcpSessionE2E_SurvivesCallerExit(t *testing.T) {
	stateDir := t.TempDir()
	mcpSessRegisterCleanup(t, stateDir)
	mcpSessWriteSettings(t, stateDir, map[string]any{
		"enabled":             true,
		"idleShutdownSeconds": 1,
		"profiles": map[string]any{
			"raw": mcpSessHelperProfile(sessionhost.ProtocolRawStdio),
		},
	})

	c1 := mcpSessStartClientWithInfo(t, stateDir, "starter-mcp", "1.0")
	sc, isErr := mcpSessCall(t, c1, 2, map[string]any{
		"action":  "start",
		"profile": "raw",
		"title":   "survivor",
		"env":     map[string]string{mcpSessionHelperEnv: "raw"},
	})
	if isErr || sc["status"] != "done" {
		t.Fatalf("start failed: isErr=%v sc=%v", isErr, sc)
	}
	sess := sc["data"].(map[string]any)["session"].(map[string]any)
	sessID := sess["id"].(string)

	// Close caller #1 completely and wait for its process to exit.
	_ = c1.in.Close()
	if err := c1.cmd.Wait(); err != nil {
		t.Fatalf("c1 exit: %v", err)
	}

	// Verify session is still alive via CLI and a fresh MCP client #2.
	cliDoc, code := mcpSessCLI(t, stateDir, "status", "nohist", "--", sessID)
	if code != 0 || cliDoc["status"] != "done" {
		t.Fatalf("CLI status after c1 exit failed: code=%d doc=%v", code, cliDoc)
	}
	c2 := mcpSessStartClientWithInfo(t, stateDir, "observer-mcp", "2.0")
	mcpDoc, isErr := mcpSessCall(t, c2, 2, map[string]any{"action": "status", "id": sessID})
	if isErr || mcpDoc["status"] != "done" {
		t.Fatalf("MCP status after c1 exit failed: isErr=%v doc=%v", isErr, mcpDoc)
	}
	cliSess := cliDoc["data"].(map[string]any)["session"].(map[string]any)
	mcpSess := mcpDoc["data"].(map[string]any)["session"].(map[string]any)
	if cliSess["id"] != mcpSess["id"] || cliSess["profile"] != mcpSess["profile"] || cliSess["state"] != mcpSess["state"] {
		t.Fatalf("CLI/MCP status mismatch: cli=%v mcp=%v", cliSess, mcpSess)
	}

	// Send a message after caller #1 exited and verify echo.
	msgDoc, isErr := mcpSessCall(t, c2, 3, map[string]any{"action": "message", "id": sessID, "text": "still-here"})
	if isErr || msgDoc["exitCode"] != float64(0) {
		t.Fatalf("message failed: isErr=%v doc=%v", isErr, msgDoc)
	}
	gotOut := mcpSessReadUntil(t, stateDir, sessID, "ECHO:", 3*time.Second)
	if !strings.Contains(gotOut, "still-here") {
		t.Fatalf("expected still-here in output, got %q", gotOut)
	}
}

// Check 2: Two simultaneous callers read identical live output from an offset and saved log after exit.
func TestMcpSessionE2E_SimultaneousOutputAndSavedLog(t *testing.T) {
	stateDir := t.TempDir()
	mcpSessRegisterCleanup(t, stateDir)
	mcpSessWriteSettings(t, stateDir, map[string]any{
		"enabled":             true,
		"idleShutdownSeconds": 1,
		"profiles": map[string]any{
			"raw": mcpSessHelperProfile(sessionhost.ProtocolRawStdio),
		},
	})

	c1 := mcpSessStartClientWithInfo(t, stateDir, "reader-1", "1.0")
	c2 := mcpSessStartClientWithInfo(t, stateDir, "reader-2", "1.0")
	sc, isErr := mcpSessCall(t, c1, 2, map[string]any{
		"action":  "start",
		"profile": "raw",
		"env":     map[string]string{mcpSessionHelperEnv: "raw"},
	})
	if isErr || sc["status"] != "done" {
		t.Fatalf("start failed: %v", sc)
	}
	sessID := sc["data"].(map[string]any)["session"].(map[string]any)["id"].(string)
	initial := mcpSessReadUntil(t, stateDir, sessID, "READY", 3*time.Second)
	baseOff := int64(len(initial))

	// Two readers follow concurrently from the same offset while a message triggers output.
	type readRes struct {
		doc   map[string]any
		isErr bool
	}
	var r1, r2 readRes
	var wg sync.WaitGroup
	wg.Add(2)
	go func() {
		defer wg.Done()
		r1.doc, r1.isErr = mcpSessCall(t, c1, 3, map[string]any{"action": "output", "id": sessID, "offset": baseOff, "max-bytes": 65536, "follow": "2s"})
	}()
	go func() {
		defer wg.Done()
		r2.doc, r2.isErr = mcpSessCall(t, c2, 3, map[string]any{"action": "output", "id": sessID, "offset": baseOff, "max-bytes": 65536, "follow": "2s"})
	}()
	time.Sleep(150 * time.Millisecond)
	if _, code := mcpSessCLI(t, stateDir, "message", "--text", "dual-read-token", "--", sessID); code != 0 {
		t.Fatalf("message failed: code=%d", code)
	}
	wg.Wait()
	if r1.isErr || r2.isErr {
		t.Fatalf("concurrent reads failed: r1=%v(%v) r2=%v(%v)", r1.isErr, r1.doc, r2.isErr, r2.doc)
	}
	d1 := r1.doc["data"].(map[string]any)["data"].(string)
	d2 := r2.doc["data"].(map[string]any)["data"].(string)
	if d1 == "" || d1 != d2 || !strings.Contains(d1, "dual-read-token") {
		t.Fatalf("live outputs differ or missing token:\n r1=%q\n r2=%q", d1, d2)
	}

	// Stop session and wait for host to exit, then confirm saved log stays readable via MCP and CLI.
	listDoc, _ := mcpSessCLI(t, stateDir, "list", "nohist")
	hostPID := uint32(listDoc["data"].(map[string]any)["hostPid"].(float64))
	if _, isErr := mcpSessCall(t, c1, 4, map[string]any{"action": "stop", "id": sessID, "grace": "200ms"}); isErr {
		t.Fatalf("stop failed")
	}
	_ = mcpSessWaitDead(hostPID, 2500*time.Millisecond)

	savedMCP, isErr := mcpSessCall(t, c2, 4, map[string]any{"action": "output", "id": sessID, "offset": 0, "max-bytes": 65536})
	savedCLI, code := mcpSessCLI(t, stateDir, "output", "--offset=0", "--max-bytes=65536", "nohist", "--", sessID)
	if isErr || code != 0 {
		t.Fatalf("saved log read failed: mcpErr=%v cliCode=%d", isErr, code)
	}
	sm := savedMCP["data"].(map[string]any)["data"].(string)
	scStr := savedCLI["data"].(map[string]any)["data"].(string)
	if sm != scStr || !strings.Contains(sm, "dual-read-token") {
		t.Fatalf("saved log mismatch:\n mcp=%q\n cli=%q", sm, scStr)
	}
}

// Check 3: Messages across FILEDO-1915 adapter protocols report delivery mode, sender attribution (never owner), and redact secrets.
func TestMcpSessionE2E_ProtocolMessagesAndSenderAttribution(t *testing.T) {
	stateDir := t.TempDir()
	mcpSessRegisterCleanup(t, stateDir)
	const secretVal = "sk-ant-api03-1234567890abcdef1234567890abcdef"
	mcpSessWriteSettings(t, stateDir, map[string]any{
		"enabled":             true,
		"idleShutdownSeconds": 1,
		"maxSessions":         6,
		"profiles": map[string]any{
			"claude-replay":   mcpSessHelperProfile(sessionhost.ProtocolClaudeStreamJSON, "--replay-user-messages", "--session-id", "c-rep"),
			"claude-noreplay": mcpSessHelperProfile(sessionhost.ProtocolClaudeStreamJSON, "--session-id", "c-norep"),
			"codex":           mcpSessHelperProfile(sessionhost.ProtocolCodexAppServer),
			"acp":             mcpSessHelperProfile(sessionhost.ProtocolACPStdio),
			"raw":             mcpSessHelperProfile(sessionhost.ProtocolRawStdio),
		},
	})

	c := mcpSessStartClientWithInfo(t, stateDir, "coord-mcp", "3.1")
	reqID := 2
	start := func(profile string, extraEnv map[string]string) string {
		env := map[string]string{mcpSessionHelperEnv: "raw"}
		switch {
		case strings.HasPrefix(profile, "claude"):
			env[mcpSessionHelperEnv] = "claude"
		case profile == "codex":
			env[mcpSessionHelperEnv] = "codex"
		case profile == "acp":
			env[mcpSessionHelperEnv] = "acp"
		}
		for k, v := range extraEnv {
			env[k] = v
		}
		doc, isErr := mcpSessCall(t, c, reqID, map[string]any{"action": "start", "profile": profile, "env": env})
		reqID++
		if isErr || doc["status"] != "done" {
			t.Fatalf("start %s failed: isErr=%v doc=%v", profile, isErr, doc)
		}
		return doc["data"].(map[string]any)["session"].(map[string]any)["id"].(string)
	}
	sendMsg := func(id, text, explicitSender string) map[string]any {
		args := map[string]any{"action": "message", "id": id, "text": text}
		if explicitSender != "" {
			args["sender"] = explicitSender
		}
		doc, isErr := mcpSessCall(t, c, reqID, args)
		reqID++
		if isErr || doc["status"] != "done" {
			t.Fatalf("message %s failed: isErr=%v doc=%v", id, isErr, doc)
		}
		return doc["data"].(map[string]any)["record"].(map[string]any)
	}

	// Secret redaction check on raw session.
	rawID := start("raw", map[string]string{"TEST_SECRET_TOKEN": secretVal})
	rawOut := mcpSessReadUntil(t, stateDir, rawID, "SECRET=", 3*time.Second)
	if strings.Contains(rawOut, secretVal) {
		t.Fatalf("secret leaked in session output: %q", rawOut)
	}

	// Claude with replay: idle immediate, mid-turn mid_turn, explicit sender="owner" still role=agent.
	cRep := start("claude-replay", nil)
	r1 := sendMsg(cRep, "HOLD-turn1", "")
	if r1["deliveryMode"] != "immediate" || r1["senderRole"] != "agent" || !strings.Contains(r1["sender"].(string), "coord-mcp/3.1") {
		t.Fatalf("claude-replay idle rec = %v", r1)
	}
	mcpSessReadUntil(t, stateDir, cRep, "START:", 3*time.Second)
	r2 := sendMsg(cRep, "note-mid", "owner")
	if r2["deliveryMode"] != "mid_turn" || r2["senderRole"] != "agent" {
		t.Fatalf("claude-replay mid rec = %v", r2)
	}
	repOut := mcpSessReadUntil(t, stateDir, cRep, "NOTES:", 3*time.Second)
	if !strings.Contains(repOut, "(not the owner)") || !strings.Contains(repOut, "note-mid") {
		t.Fatalf("expected agent framing in claude-replay output, got %q", repOut)
	}

	// Claude without replay: mid-turn reports next_turn.
	cNoRep := start("claude-noreplay", nil)
	_ = sendMsg(cNoRep, "HOLD-turn2", "")
	mcpSessReadUntil(t, stateDir, cNoRep, "START:", 3*time.Second)
	rNR := sendMsg(cNoRep, "note-queued", "")
	if rNR["deliveryMode"] != "next_turn" || rNR["senderRole"] != "agent" {
		t.Fatalf("claude-noreplay mid rec = %v", rNR)
	}

	// Codex: mid-turn steer reports immediate.
	cx := start("codex", nil)
	_ = sendMsg(cx, "HOLD-codex", "")
	mcpSessReadUntil(t, stateDir, cx, "turn/started", 3*time.Second)
	rcx := sendMsg(cx, "steer-now", "owner")
	if rcx["deliveryMode"] != "immediate" || rcx["senderRole"] != "agent" {
		t.Fatalf("codex steer rec = %v", rcx)
	}
	cxOut := mcpSessReadUntil(t, stateDir, cx, "STEER:", 3*time.Second)
	if !strings.Contains(cxOut, "(not the owner)") || !strings.Contains(cxOut, "steer-now") {
		t.Fatalf("expected agent framing in codex output, got %q", cxOut)
	}

	// ACP: mid-turn handoff reports immediate.
	acp := start("acp", nil)
	_ = sendMsg(acp, "HOLD_HANDOFF-acp", "")
	mcpSessReadUntil(t, stateDir, acp, "tool_call", 3*time.Second)
	racp := sendMsg(acp, "handoff-now", "owner")
	if racp["deliveryMode"] != "immediate" || racp["senderRole"] != "agent" {
		t.Fatalf("acp handoff rec = %v", racp)
	}
	acpOut := mcpSessReadUntil(t, stateDir, acp, "COMBINED:", 3*time.Second)
	if !strings.Contains(acpOut, "(not the owner)") || !strings.Contains(acpOut, "handoff-now") {
		t.Fatalf("expected agent framing in acp output, got %q", acpOut)
	}
}

// Check 4: Interrupt ends the current turn while keeping the session alive for a follow-up turn.
func TestMcpSessionE2E_InterruptKeepsSessionAlive(t *testing.T) {
	stateDir := t.TempDir()
	mcpSessRegisterCleanup(t, stateDir)
	mcpSessWriteSettings(t, stateDir, map[string]any{
		"enabled":             true,
		"idleShutdownSeconds": 1,
		"maxSessions":         4,
		"profiles": map[string]any{
			"claude": mcpSessHelperProfile(sessionhost.ProtocolClaudeStreamJSON, "--session-id", "c-int"),
			"codex":  mcpSessHelperProfile(sessionhost.ProtocolCodexAppServer),
			"acp":    mcpSessHelperProfile(sessionhost.ProtocolACPStdio),
		},
	})
	c := mcpSessStartClientWithInfo(t, stateDir, "int-mcp", "1.0")
	reqID := 2
	for _, tc := range []struct {
		profile string
		helper  string
		waitFor string
	}{
		{"claude", "claude", "START:"},
		{"codex", "codex", "turn/started"},
		{"acp", "acp", "tool_call"},
	} {
		t.Run(tc.profile, func(t *testing.T) {
			doc, isErr := mcpSessCall(t, c, reqID, map[string]any{
				"action":  "start",
				"profile": tc.profile,
				"env":     map[string]string{mcpSessionHelperEnv: tc.helper},
			})
			reqID++
			if isErr {
				t.Fatalf("start %s failed: %v", tc.profile, doc)
			}
			id := doc["data"].(map[string]any)["session"].(map[string]any)["id"].(string)
			_, isErr = mcpSessCall(t, c, reqID, map[string]any{"action": "message", "id": id, "text": "HOLD_CANCEL"})
			reqID++
			if isErr {
				t.Fatalf("hold message failed")
			}
			mcpSessReadUntil(t, stateDir, id, tc.waitFor, 3*time.Second)

			intDoc, isErr := mcpSessCall(t, c, reqID, map[string]any{"action": "interrupt", "id": id})
			reqID++
			if isErr {
				t.Fatalf("interrupt failed: %v", intDoc)
			}
			idata := intDoc["data"].(map[string]any)
			if idata["supported"] != true {
				t.Fatalf("unexpected interrupt data: %v", idata)
			}
			// codex turn/interrupt returns its RPC ack before the asynchronous
			// turn/completed notification moves state to waiting_input.
			state, _ := idata["state"].(string)
			deadline := time.Now().Add(2 * time.Second)
			for state != "waiting_input" && time.Now().Before(deadline) {
				time.Sleep(25 * time.Millisecond)
				stDoc, stErr := mcpSessCall(t, c, reqID, map[string]any{"action": "status", "id": id})
				reqID++
				if !stErr {
					if sm, ok := stDoc["data"].(map[string]any)["session"].(map[string]any); ok {
						state, _ = sm["state"].(string)
					}
				}
			}
			if state != "waiting_input" {
				t.Fatalf("expected waiting_input after interrupt, got %q (initial=%v)", state, idata)
			}

			_, isErr = mcpSessCall(t, c, reqID, map[string]any{"action": "message", "id": id, "text": "after-interrupt"})
			reqID++
			if isErr {
				t.Fatalf("follow-up message failed")
			}
			out := mcpSessReadUntil(t, stateDir, id, "REPLY:", 3*time.Second)
			if !strings.Contains(out, "after-interrupt") {
				t.Fatalf("expected follow-up REPLY after interrupt, got %q", out)
			}
		})
	}
}

// Check 5: Stop kills the target session's full process tree (including grandchildren) without touching siblings.
func TestMcpSessionE2E_StopKillsTreeKeepsSibling(t *testing.T) {
	stateDir := t.TempDir()
	mcpSessRegisterCleanup(t, stateDir)
	mcpSessWriteSettings(t, stateDir, map[string]any{
		"enabled":             true,
		"idleShutdownSeconds": 1,
		"maxSessions":         4,
		"profiles": map[string]any{
			"gc":  mcpSessHelperProfile(sessionhost.ProtocolRawStdio),
			"raw": mcpSessHelperProfile(sessionhost.ProtocolRawStdio),
		},
	})
	c := mcpSessStartClientWithInfo(t, stateDir, "stop-mcp", "1.0")
	gcStart, isErr := mcpSessCall(t, c, 2, map[string]any{
		"action":  "start",
		"profile": "gc",
		"env":     map[string]string{mcpSessionHelperEnv: "grandchild"},
	})
	if isErr {
		t.Fatalf("start gc failed: %v", gcStart)
	}
	gcID := gcStart["data"].(map[string]any)["session"].(map[string]any)["id"].(string)

	sibStart, isErr := mcpSessCall(t, c, 3, map[string]any{
		"action":  "start",
		"profile": "raw",
		"env":     map[string]string{mcpSessionHelperEnv: "raw"},
	})
	if isErr {
		t.Fatalf("start sibling failed: %v", sibStart)
	}
	sibID := sibStart["data"].(map[string]any)["session"].(map[string]any)["id"].(string)

	gcOut := mcpSessReadUntil(t, stateDir, gcID, "GRANDCHILD_PID=", 3*time.Second)
	childPID := mcpSessParseKV(gcOut, "CHILD_PID")
	grandPID := mcpSessParseKV(gcOut, "GRANDCHILD_PID")
	if childPID == 0 || grandPID == 0 {
		t.Fatalf("missing PIDs in %q", gcOut)
	}
	sibOut := mcpSessReadUntil(t, stateDir, sibID, "READY", 3*time.Second)
	sibPID := mcpSessParseKV(sibOut, "pid")
	if !mcpSessIsAlive(childPID) || !mcpSessIsAlive(grandPID) || (sibPID > 0 && !mcpSessIsAlive(sibPID)) {
		t.Fatalf("expected all processes alive (child=%d grand=%d sib=%d)", childPID, grandPID, sibPID)
	}

	stopDoc, isErr := mcpSessCall(t, c, 4, map[string]any{"action": "stop", "id": gcID, "grace": "200ms"})
	if isErr || stopDoc["status"] != "done" {
		t.Fatalf("stop failed: isErr=%v doc=%v", isErr, stopDoc)
	}
	stopped := stopDoc["data"].(map[string]any)["session"].(map[string]any)
	if stopped["exitCode"] == nil || stopped["stopReason"] == nil || stopped["stopReason"] == "" {
		t.Fatalf("expected exitCode and stopReason recorded, got %v", stopped)
	}
	if !mcpSessWaitDead(childPID, 2*time.Second) || !mcpSessWaitDead(grandPID, 2*time.Second) {
		t.Fatalf("target process tree survived stop (child=%d alive=%v grand=%d alive=%v)", childPID, mcpSessIsAlive(childPID), grandPID, mcpSessIsAlive(grandPID))
	}

	// Sibling stays alive and responsive.
	if _, isErr := mcpSessCall(t, c, 5, map[string]any{"action": "message", "id": sibID, "text": "still-ok"}); isErr {
		t.Fatalf("sibling message failed after target stop")
	}
	got := mcpSessReadUntil(t, stateDir, sibID, "still-ok", 3*time.Second)
	if !strings.Contains(got, "ECHO:") {
		t.Fatalf("expected sibling ECHO, got %q", got)
	}
}

// Check 6: With sessions.enabled off/absent, every start is refused and no agent call can enable it.
func TestMcpSessionE2E_DisabledAndCannotEnable(t *testing.T) {
	stateDir := t.TempDir()
	mcpSessRegisterCleanup(t, stateDir)
	c := mcpSessStartClientWithInfo(t, stateDir, "disabled-mcp", "1.0")

	// Absent settings.
	mcpDoc, isErr := mcpSessCall(t, c, 2, map[string]any{"action": "start", "profile": "raw"})
	if !isErr || mcpDoc["exitCode"] != float64(10) || mcpDoc["reason"] != string(sessionhost.ReasonDisabled) {
		t.Fatalf("absent settings MCP start = isErr:%v doc:%v", isErr, mcpDoc)
	}
	cliDoc, code := mcpSessCLI(t, stateDir, "start", "--profile", "raw")
	if code != 10 || cliDoc["reason"] != string(sessionhost.ReasonDisabled) {
		t.Fatalf("absent settings CLI start = code:%d doc:%v", code, cliDoc)
	}

	// Explicit enabled:false.
	cfgPath := mcpSessWriteSettings(t, stateDir, map[string]any{
		"enabled":  false,
		"profiles": map[string]any{"raw": mcpSessHelperProfile(sessionhost.ProtocolRawStdio)},
	})
	before, err := os.ReadFile(cfgPath)
	if err != nil {
		t.Fatal(err)
	}
	mcpDoc2, isErr := mcpSessCall(t, c, 3, map[string]any{"action": "start", "profile": "raw"})
	if !isErr || mcpDoc2["exitCode"] != float64(10) || mcpDoc2["reason"] != string(sessionhost.ReasonDisabled) {
		t.Fatalf("disabled MCP start = isErr:%v doc:%v", isErr, mcpDoc2)
	}
	if code := mcpSessCallErrCode(t, c, 4, map[string]any{"action": "start", "profile": "raw", "enabled": true}); code != mcpInvalidParams {
		t.Fatalf("MCP enabled:true error code = %d, want %d", code, mcpInvalidParams)
	}
	if code := mcpSessCallErrCode(t, c, 5, map[string]any{"action": "enable"}); code != mcpInvalidParams {
		t.Fatalf("MCP action:enable error code = %d, want %d", code, mcpInvalidParams)
	}
	after, err := os.ReadFile(cfgPath)
	if err != nil {
		t.Fatal(err)
	}
	if string(before) != string(after) {
		t.Fatalf("settings file changed after rejected enable attempts")
	}
}

// Check 7: Starting any command not in a configured profile is refused.
func TestMcpSessionE2E_UnknownProfileAndCustomCommandRefused(t *testing.T) {
	stateDir := t.TempDir()
	mcpSessRegisterCleanup(t, stateDir)
	mcpSessWriteSettings(t, stateDir, map[string]any{
		"enabled":             true,
		"idleShutdownSeconds": 1,
		"profiles": map[string]any{
			"raw": mcpSessHelperProfile(sessionhost.ProtocolRawStdio),
		},
	})
	c := mcpSessStartClientWithInfo(t, stateDir, "profile-mcp", "1.0")

	mcpDoc, isErr := mcpSessCall(t, c, 2, map[string]any{"action": "start", "profile": "not-configured"})
	if !isErr || mcpDoc["exitCode"] != float64(10) || mcpDoc["reason"] != string(sessionhost.ReasonUnknownProfile) {
		t.Fatalf("unknown profile MCP = isErr:%v doc:%v", isErr, mcpDoc)
	}
	cliDoc, code := mcpSessCLI(t, stateDir, "start", "--profile", "not-configured")
	if code != 10 || cliDoc["reason"] != string(sessionhost.ReasonUnknownProfile) {
		t.Fatalf("unknown profile CLI = code:%d doc:%v", code, cliDoc)
	}
	for i, field := range []string{"command", "program", "args"} {
		val := any("cmd.exe")
		if field == "args" {
			val = []string{"/c", "echo hi"}
		}
		if ec := mcpSessCallErrCode(t, c, 3+i, map[string]any{"action": "start", "profile": "raw", field: val}); ec != mcpInvalidParams {
			t.Errorf("MCP custom %s error code = %d, want %d", field, ec, mcpInvalidParams)
		}
	}
	cliCmd, code := mcpSessCLI(t, stateDir, "start", "--profile", "raw", "--command", "cmd.exe")
	if code != 10 || cliCmd["reason"] != reasonBadArgument {
		t.Fatalf("CLI custom --command = code:%d doc:%v", code, cliCmd)
	}
}

// Check 8: Starting over maxDepth or maxSessions is refused, and parent session lineage is recorded.
func TestMcpSessionE2E_DepthSessionLimitsAndLineage(t *testing.T) {
	stateDir := t.TempDir()
	mcpSessRegisterCleanup(t, stateDir)
	mcpSessWriteSettings(t, stateDir, map[string]any{
		"enabled":             true,
		"idleShutdownSeconds": 1,
		"maxSessions":         2,
		"maxDepth":            1,
		"profiles": map[string]any{
			"parent": mcpSessHelperProfile(sessionhost.ProtocolRawStdio),
			"raw":    mcpSessHelperProfile(sessionhost.ProtocolRawStdio),
		},
	})
	c := mcpSessStartClientWithInfo(t, stateDir, "lineage-mcp", "1.0")
	pDoc, isErr := mcpSessCall(t, c, 2, map[string]any{
		"action":  "start",
		"profile": "parent",
		"env": map[string]string{
			mcpSessionHelperEnv:  "nested-child",
			mcpSessionExeEnv:     filedoExe,
			statedir.EnvOverride: stateDir,
		},
	})
	if isErr || pDoc["status"] != "done" {
		t.Fatalf("parent start failed: isErr=%v doc=%v", isErr, pDoc)
	}
	parentSess := pDoc["data"].(map[string]any)["session"].(map[string]any)
	parentID := parentSess["id"].(string)
	if parentSess["depth"] != float64(0) {
		t.Fatalf("expected parent depth 0, got %v", parentSess["depth"])
	}

	out := mcpSessReadUntil(t, stateDir, parentID, "CHILD_START_JSON=", 5*time.Second)
	var childResp map[string]any
	for _, line := range strings.Split(out, "\n") {
		line = strings.TrimSpace(line)
		line = strings.TrimPrefix(line, "[stdout] ")
		line = strings.TrimPrefix(line, "[stderr] ")
		if strings.HasPrefix(line, "CHILD_START_JSON=") {
			raw := strings.TrimSpace(strings.TrimPrefix(line, "CHILD_START_JSON="))
			if err := json.Unmarshal([]byte(raw), &childResp); err != nil {
				t.Fatalf("invalid child start json %q: %v", raw, err)
			}
			break
		}
	}
	if childResp == nil || childResp["status"] != "done" {
		t.Fatalf("nested child start failed: %v (out=%q)", childResp, out)
	}
	childSess := childResp["data"].(map[string]any)["session"].(map[string]any)
	if childSess["parentSessionId"] != parentID || childSess["depth"] != float64(1) {
		t.Fatalf("unexpected child lineage: parent=%s child=%v", parentID, childSess)
	}

	// maxSessions=2 is now full: third start must be refused with session-limit.
	fullDoc, isErr := mcpSessCall(t, c, 3, map[string]any{"action": "start", "profile": "raw"})
	if !isErr || fullDoc["exitCode"] != float64(10) || fullDoc["reason"] != string(sessionhost.ReasonSessionLimit) {
		t.Fatalf("session-limit MCP = isErr:%v doc:%v", isErr, fullDoc)
	}

	// Stop the child so a slot frees up, then confirm a depth=1 caller hitting maxDepth=1 is refused with depth-limit.
	childID := childSess["id"].(string)
	if _, isErr := mcpSessCall(t, c, 4, map[string]any{"action": "stop", "id": childID, "grace": "200ms"}); isErr {
		t.Fatalf("stop child failed")
	}
	cmd := exec.Command(filedoExe, "--json", "session", "start", "--profile", "raw")
	cmd.Dir = stateDir
	cmd.Env = append(os.Environ(), statedir.EnvOverride+"="+stateDir, sessionhost.EnvSessionID+"="+childID, sessionhost.EnvSessionDepth+"=1")
	rawDepth, _ := cmd.CombinedOutput()
	var depthDoc map[string]any
	if err := json.Unmarshal([]byte(strings.TrimSpace(string(rawDepth))), &depthDoc); err != nil {
		t.Fatalf("depth-limit JSON invalid: %q (%v)", string(rawDepth), err)
	}
	if depthDoc["exitCode"] != float64(10) || depthDoc["reason"] != string(sessionhost.ReasonDepthLimit) {
		t.Fatalf("depth-limit CLI = %v", depthDoc)
	}
}

func mcpSessFindSlot(t *testing.T, resourcesDoc map[string]any, slotName string) map[string]any {
	t.Helper()
	data, _ := resourcesDoc["data"].(map[string]any)
	slots, _ := data["slots"].([]any)
	for _, item := range slots {
		m, _ := item.(map[string]any)
		if m["name"] == slotName {
			return m
		}
	}
	t.Fatalf("slot %q not found in resources: %v", slotName, resourcesDoc)
	return nil
}

// FILEDO-1917 Check 1: Of two simultaneous starts for the last slot, exactly one wins
// and the other gets a normal structured full-slot answer naming the holder; bounded wait
// honors its timeout.
func TestMcpSessionE2E_SlotsContentionAndBoundedWait(t *testing.T) {
	stateDir := t.TempDir()
	mcpSessRegisterCleanup(t, stateDir)
	mcpSessWriteSettings(t, stateDir, map[string]any{
		"enabled":             true,
		"idleShutdownSeconds": 1,
		"maxSlotWaitSeconds":  5,
		"slots":               map[string]any{"last-slot": 1},
		"profiles": map[string]any{
			"raw": mcpSessHelperProfile(sessionhost.ProtocolRawStdio),
		},
	})

	c1 := mcpSessStartClientWithInfo(t, stateDir, "contender-a", "1.0")
	c2 := mcpSessStartClientWithInfo(t, stateDir, "contender-b", "1.0")

	// Warm up the resident host so both contenders race on SlotManager instead of host boot.
	warm, isErr := mcpSessCall(t, c1, 2, map[string]any{
		"action":  "start",
		"profile": "raw",
		"title":   "warmup",
		"env":     map[string]string{mcpSessionHelperEnv: "raw"},
	})
	if isErr || warm["status"] != "done" {
		t.Fatalf("warmup start failed: isErr=%v doc=%v", isErr, warm)
	}
	warmID := warm["data"].(map[string]any)["session"].(map[string]any)["id"].(string)
	if _, isErr := mcpSessCall(t, c1, 3, map[string]any{"action": "stop", "id": warmID, "grace": "200ms"}); isErr {
		t.Fatalf("warmup stop failed")
	}

	type startRes struct {
		title string
		doc   map[string]any
		isErr bool
	}
	gate := make(chan struct{})
	results := make([]startRes, 2)
	var wg sync.WaitGroup
	wg.Add(2)
	go func() {
		defer wg.Done()
		<-gate
		doc, err := mcpSessCall(t, c1, 4, map[string]any{
			"action":      "start",
			"profile":     "raw",
			"title":       "contender-1",
			"slots":       []string{"last-slot"},
			"waitSeconds": 0,
			"env":         map[string]string{mcpSessionHelperEnv: "raw"},
		})
		results[0] = startRes{title: "contender-1", doc: doc, isErr: err}
	}()
	go func() {
		defer wg.Done()
		<-gate
		doc, err := mcpSessCall(t, c2, 2, map[string]any{
			"action":      "start",
			"profile":     "raw",
			"title":       "contender-2",
			"slots":       []string{"last-slot"},
			"waitSeconds": 0,
			"env":         map[string]string{mcpSessionHelperEnv: "raw"},
		})
		results[1] = startRes{title: "contender-2", doc: doc, isErr: err}
	}()
	close(gate)
	wg.Wait()

	var winner, loser *startRes
	for i := range results {
		r := &results[i]
		if r.isErr || r.doc["status"] != "done" || r.doc["exitCode"] != float64(0) {
			t.Fatalf("unexpected non-normal start result for %s: isErr=%v doc=%v", r.title, r.isErr, r.doc)
		}
		st := r.doc["data"].(map[string]any)["status"]
		switch st {
		case "started":
			if winner != nil {
				t.Fatalf("both contenders won the last slot: %v and %v", winner.doc, r.doc)
			}
			winner = r
		case "slot-full":
			if loser != nil {
				t.Fatalf("both contenders got slot-full: %v and %v", loser.doc, r.doc)
			}
			loser = r
		default:
			t.Fatalf("unexpected data.status %q for %s: %v", st, r.title, r.doc)
		}
	}
	if winner == nil || loser == nil {
		t.Fatalf("expected 1 winner and 1 loser, got winner=%v loser=%v", winner, loser)
	}
	winnerID := winner.doc["data"].(map[string]any)["session"].(map[string]any)["id"].(string)

	sf := loser.doc["data"].(map[string]any)["slotFull"].(map[string]any)
	fullSlots := sf["fullSlots"].([]any)
	if len(fullSlots) != 1 {
		t.Fatalf("expected 1 full slot, got %v", sf)
	}
	fs := fullSlots[0].(map[string]any)
	holders := fs["holders"].([]any)
	if fs["name"] != "last-slot" || fs["used"] != float64(1) || fs["limit"] != float64(1) || len(holders) != 1 {
		t.Fatalf("unexpected fullSlots[0]: %v", fs)
	}
	h0 := holders[0].(map[string]any)
	if h0["sessionId"] != winnerID || h0["title"] != winner.title {
		t.Fatalf("slot-full holder mismatch: got %v, want id=%s title=%s", h0, winnerID, winner.title)
	}

	// CLI parity check.
	cliFull, cliCode := mcpSessCLI(t, stateDir, "start", "--profile", "raw", "--slot", "last-slot", "--wait", "0")
	if cliCode != 0 || cliFull["status"] != "done" || cliFull["data"].(map[string]any)["status"] != "slot-full" {
		t.Fatalf("CLI slot-full mismatch: code=%d doc=%v", cliCode, cliFull)
	}
	cliHolders := cliFull["data"].(map[string]any)["slotFull"].(map[string]any)["fullSlots"].([]any)[0].(map[string]any)["holders"].([]any)
	if len(cliHolders) != 1 || cliHolders[0].(map[string]any)["sessionId"] != winnerID {
		t.Fatalf("CLI slot-full holder mismatch: got %v, want %s", cliHolders, winnerID)
	}

	// Bounded wait honors timeout.
	waitDoc, isErr := mcpSessCall(t, c2, 3, map[string]any{
		"action":      "start",
		"profile":     "raw",
		"title":       "waiter",
		"slots":       []string{"last-slot"},
		"waitSeconds": 1,
	})
	if isErr || waitDoc["exitCode"] != float64(0) || waitDoc["data"].(map[string]any)["status"] != "slot-full" {
		t.Fatalf("bounded wait failed: isErr=%v doc=%v", isErr, waitDoc)
	}
	wsf := waitDoc["data"].(map[string]any)["slotFull"].(map[string]any)
	if wsf["timedOut"] != true || wsf["waitedMs"].(float64) <= 0 {
		t.Fatalf("expected timedOut=true and waitedMs>0, got %v", wsf)
	}

	// MCP and CLI session resources parity.
	resMCP, isErr := mcpSessCall(t, c1, 5, map[string]any{"action": "resources"})
	resCLI, cliCode := mcpSessCLI(t, stateDir, "resources", "nohist")
	if isErr || cliCode != 0 {
		t.Fatalf("resources failed: mcpErr=%v cliCode=%d", isErr, cliCode)
	}
	for label, doc := range map[string]map[string]any{"mcp": resMCP, "cli": resCLI} {
		data := doc["data"].(map[string]any)
		if data["hostRunning"] != true || data["slotsStatus"] != "ok" {
			t.Fatalf("%s resources unexpected host/slots state: %v", label, data)
		}
		sl := mcpSessFindSlot(t, doc, "last-slot")
		hs := sl["holders"].([]any)
		if sl["used"] != float64(1) || sl["free"] != float64(0) || len(hs) != 1 || hs[0].(map[string]any)["sessionId"] != winnerID {
			t.Fatalf("%s resources last-slot mismatch: %v (want holder %s)", label, sl, winnerID)
		}
	}
}

// FILEDO-1917 Check 2: Killing a running session frees its slot for immediate reuse.
func TestMcpSessionE2E_KillFreesSlotForReuse(t *testing.T) {
	stateDir := t.TempDir()
	mcpSessRegisterCleanup(t, stateDir)
	mcpSessWriteSettings(t, stateDir, map[string]any{
		"enabled":             true,
		"idleShutdownSeconds": 1,
		"maxSlotWaitSeconds":  5,
		"slots":               map[string]any{"reuse-slot": 1},
		"profiles": map[string]any{
			"raw": mcpSessHelperProfile(sessionhost.ProtocolRawStdio),
		},
	})

	c := mcpSessStartClientWithInfo(t, stateDir, "kill-mcp", "1.0")
	s1, isErr := mcpSessCall(t, c, 2, map[string]any{
		"action":  "start",
		"profile": "raw",
		"title":   "first",
		"slots":   []string{"reuse-slot"},
		"env":     map[string]string{mcpSessionHelperEnv: "raw"},
	})
	if isErr || s1["data"].(map[string]any)["status"] != "started" {
		t.Fatalf("s1 start failed: isErr=%v doc=%v", isErr, s1)
	}
	s1ID := s1["data"].(map[string]any)["session"].(map[string]any)["id"].(string)
	out := mcpSessReadUntil(t, stateDir, s1ID, "READY pid=", 3*time.Second)
	pid := mcpSessParseKV(strings.ReplaceAll(out, "READY pid=", "pid="), "pid")
	if pid == 0 {
		t.Fatalf("missing pid in output: %q", out)
	}

	res1, isErr := mcpSessCall(t, c, 3, map[string]any{"action": "resources"})
	if isErr {
		t.Fatalf("resources before kill failed: %v", res1)
	}
	sl1 := mcpSessFindSlot(t, res1, "reuse-slot")
	hs1 := sl1["holders"].([]any)
	if sl1["used"] != float64(1) || sl1["free"] != float64(0) || len(hs1) != 1 || hs1[0].(map[string]any)["sessionId"] != s1ID {
		t.Fatalf("expected reuse-slot held by %s, got %v", s1ID, sl1)
	}

	// Externally kill the session process.
	mcpSessKillPID(pid)
	if !mcpSessWaitDead(pid, 2*time.Second) {
		t.Fatalf("process %d did not exit after TerminateProcess", pid)
	}

	s2, isErr := mcpSessCall(t, c, 4, map[string]any{
		"action":      "start",
		"profile":     "raw",
		"title":       "second",
		"slots":       []string{"reuse-slot"},
		"waitSeconds": 2,
		"env":         map[string]string{mcpSessionHelperEnv: "raw"},
	})
	if isErr || s2["data"].(map[string]any)["status"] != "started" {
		t.Fatalf("s2 start after kill failed: isErr=%v doc=%v", isErr, s2)
	}
	s2ID := s2["data"].(map[string]any)["session"].(map[string]any)["id"].(string)
	if s2ID == s1ID {
		t.Fatalf("expected distinct session id after kill, got %s", s2ID)
	}

	res2, isErr := mcpSessCall(t, c, 5, map[string]any{"action": "resources"})
	if isErr {
		t.Fatalf("resources after reuse failed: %v", res2)
	}
	sl2 := mcpSessFindSlot(t, res2, "reuse-slot")
	hs2 := sl2["holders"].([]any)
	if sl2["used"] != float64(1) || sl2["free"] != float64(0) || len(hs2) != 1 || hs2[0].(map[string]any)["sessionId"] != s2ID {
		t.Fatalf("expected reuse-slot held by %s, got %v", s2ID, sl2)
	}

	if _, isErr := mcpSessCall(t, c, 6, map[string]any{"action": "stop", "id": s2ID, "grace": "200ms"}); isErr {
		t.Fatalf("stop s2 failed")
	}
	res3, isErr := mcpSessCall(t, c, 7, map[string]any{"action": "resources"})
	if isErr {
		t.Fatalf("resources after stop failed: %v", res3)
	}
	sl3 := mcpSessFindSlot(t, res3, "reuse-slot")
	if hs3, _ := sl3["holders"].([]any); sl3["used"] != float64(0) || sl3["free"] != float64(1) || len(hs3) != 0 {
		t.Fatalf("expected reuse-slot free after stop, got %v", sl3)
	}
}

// FILEDO-1917 Check 3: Under minFreeMemoryMB, a start is refused with the reason
// and exact memory numbers, claiming no slot.
func TestMcpSessionE2E_MemoryFloorRefusalNumbers(t *testing.T) {
	mem := sessionhost.SampleMemory()
	if mem.Status != sessionhost.MetricStatusOK || mem.TotalMB == nil || *mem.TotalMB == 0 {
		t.Fatalf("host memory unreadable for test setup: %+v", mem)
	}
	floor := *mem.TotalMB + 1048576
	floorStr := strconv.FormatUint(floor, 10)

	stateDir := t.TempDir()
	mcpSessRegisterCleanup(t, stateDir)
	mcpSessWriteSettings(t, stateDir, map[string]any{
		"enabled":             true,
		"idleShutdownSeconds": 1,
		"minFreeMemoryMB":     floor,
		"slots":               map[string]any{"guarded": 1},
		"profiles": map[string]any{
			"raw": mcpSessHelperProfile(sessionhost.ProtocolRawStdio),
		},
	})

	c := mcpSessStartClientWithInfo(t, stateDir, "memfloor-mcp", "1.0")
	mcpDoc, isErr := mcpSessCall(t, c, 2, map[string]any{
		"action":      "start",
		"profile":     "raw",
		"slots":       []string{"guarded"},
		"waitSeconds": 0,
	})
	if !isErr || mcpDoc["exitCode"] != float64(10) || mcpDoc["status"] != "refused" || mcpDoc["reason"] != string(sessionhost.ReasonMemoryFloor) {
		t.Fatalf("MCP memory-floor refusal unexpected: isErr=%v doc=%v", isErr, mcpDoc)
	}
	nums := mcpDoc["numbers"].(map[string]any)
	availMB := uint64(nums["availableMB"].(float64))
	if uint64(nums["minFreeMemoryMB"].(float64)) != floor || uint64(nums["totalMB"].(float64)) != *mem.TotalMB || availMB == 0 || availMB >= floor {
		t.Fatalf("MCP memory-floor numbers unexpected: %v (total=%d floor=%d)", nums, *mem.TotalMB, floor)
	}
	mf := mcpDoc["data"].(map[string]any)["memoryFloor"].(map[string]any)
	if mf["status"] != "below-floor" || !strings.Contains(mcpDoc["message"].(string), floorStr) {
		t.Fatalf("MCP memory-floor detail/message unexpected: detail=%v msg=%q", mf, mcpDoc["message"])
	}

	cliDoc, cliCode := mcpSessCLI(t, stateDir, "start", "--profile", "raw", "--slot", "guarded", "--wait", "0")
	if cliCode != 10 || cliDoc["status"] != "refused" || cliDoc["reason"] != string(sessionhost.ReasonMemoryFloor) {
		t.Fatalf("CLI memory-floor refusal unexpected: code=%d doc=%v", cliCode, cliDoc)
	}
	cliNums := cliDoc["numbers"].(map[string]any)
	if uint64(cliNums["minFreeMemoryMB"].(float64)) != floor || uint64(cliNums["totalMB"].(float64)) != *mem.TotalMB {
		t.Fatalf("CLI memory-floor numbers mismatch: cli=%v mcp=%v", cliNums, nums)
	}

	resDoc, isErr := mcpSessCall(t, c, 3, map[string]any{"action": "resources"})
	if isErr {
		t.Fatalf("resources failed: %v", resDoc)
	}
	sl := mcpSessFindSlot(t, resDoc, "guarded")
	if sl["used"] != float64(0) || sl["free"] != float64(1) {
		t.Fatalf("refused start must claim no slot, got %v", sl)
	}
}

// FILEDO-1917 Check 4: Any unreadable resource (RAM, CPU, host, or device lease folder)
// reports "unknown", never "free".
func TestMcpSessionE2E_ResourcesUnknownNeverFree(t *testing.T) {
	// Subpart A: live MCP + CLI subprocesses for unreadable lease folders and corrupt settings.
	regularFile := filepath.Join(t.TempDir(), "not-a-dir")
	if err := os.WriteFile(regularFile, []byte("x"), 0o600); err != nil {
		t.Fatal(err)
	}
	corruptDir := t.TempDir()
	if err := os.WriteFile(filepath.Join(corruptDir, "bad.json"), []byte("{bad"), 0o600); err != nil {
		t.Fatal(err)
	}
	missingDir := filepath.Join(t.TempDir(), "missing-leases")
	noADB := filepath.Join(t.TempDir(), "no-such-adb.exe")

	for _, tc := range []struct {
		name      string
		leasesDir string
	}{
		{"missing-leases", missingDir},
		{"file-as-leases", regularFile},
		{"corrupt-leases", corruptDir},
	} {
		t.Run(tc.name, func(t *testing.T) {
			stateDir := t.TempDir()
			mcpSessRegisterCleanup(t, stateDir)
			cfg := map[string]any{
				"adbPath": noADB,
				"devices": map[string]any{
					"leasesDir":       tc.leasesDir,
					"probeTimeoutMs":  500,
					"cacheTtlSeconds": 0,
				},
				"hosts": []map[string]any{
					{"name": "phone-test", "kind": "android", "serial": "FAKE-SER-1"},
				},
				"sessions": map[string]any{"enabled": false},
			}
			raw, err := json.Marshal(cfg)
			if err != nil {
				t.Fatal(err)
			}
			if err := os.WriteFile(filepath.Join(stateDir, cliSettingsFileName), raw, 0o600); err != nil {
				t.Fatal(err)
			}

			c := mcpSessStartClientWithInfo(t, stateDir, "unk-mcp", "1.0")
			mcpDoc, isErr := mcpSessCall(t, c, 2, map[string]any{"action": "resources"})
			cliDoc, cliCode := mcpSessCLI(t, stateDir, "resources", "nohist")
			if isErr || cliCode != 0 {
				t.Fatalf("resources failed: mcpErr=%v(%v) cliCode=%d(%v)", isErr, mcpDoc, cliCode, cliDoc)
			}
			for label, doc := range map[string]map[string]any{"mcp": mcpDoc, "cli": cliDoc} {
				data := doc["data"].(map[string]any)
				if data["leasesStatus"] != devicesLeasesStatusUnknown {
					t.Fatalf("%s leasesStatus = %v, want %q", label, data["leasesStatus"], devicesLeasesStatusUnknown)
				}
				devs := data["devices"].([]any)
				if len(devs) != 1 || devs[0].(map[string]any)["use"] != devicesUseUnknown {
					t.Fatalf("%s device use must be unknown (never free), got %v", label, devs)
				}
			}
		})
	}

	t.Run("corrupt-settings-stopped-host", func(t *testing.T) {
		stateDir := t.TempDir()
		mcpSessRegisterCleanup(t, stateDir)
		if err := os.WriteFile(filepath.Join(stateDir, cliSettingsFileName), []byte("{corrupt"), 0o600); err != nil {
			t.Fatal(err)
		}
		c := mcpSessStartClientWithInfo(t, stateDir, "unk-mcp", "1.0")
		mcpDoc, isErr := mcpSessCall(t, c, 2, map[string]any{"action": "resources"})
		cliDoc, cliCode := mcpSessCLI(t, stateDir, "resources", "nohist")
		if isErr || cliCode != 0 {
			t.Fatalf("resources failed: mcpErr=%v cliCode=%d", isErr, cliCode)
		}
		for label, doc := range map[string]map[string]any{"mcp": mcpDoc, "cli": cliDoc} {
			data := doc["data"].(map[string]any)
			slots, _ := data["slots"].([]any)
			if data["slotsStatus"] != "unknown" || len(slots) != 0 || data["slotsError"] == "" || data["slotsError"] == nil {
				t.Fatalf("%s corrupt settings must yield unknown empty slots, got %v", label, data)
			}
		}
	})

	// Subpart B: in-process MCP mcpSessionCommandLine -> runSessionJSONForTest with failing RAM, CPU, and host readers.
	t.Run("unreadable-ram-cpu-and-memory-floor", func(t *testing.T) {
		clearSessionAgentEnvForTest(t)
		stateDir := t.TempDir()
		startSessionCmdTestHostWithReaders(
			t,
			stateDir,
			map[string]any{
				"enabled":         true,
				"maxSessions":     4,
				"minFreeMemoryMB": 1024,
				"slots":           map[string]any{"gpu": 1},
				"profiles":        map[string]any{"worker": helperSessionProfileMap()},
			},
			func() sessionhost.MemorySample { return sessionhost.UnknownMemorySample("memory read denied") },
			func(context.Context, time.Duration) sessionhost.CPUSample {
				return sessionhost.UnknownCPUSample("cpu counter unavailable")
			},
		)

		resLine, err := mcpSessionCommandLine(map[string]json.RawMessage{"action": json.RawMessage(`"resources"`)}, nil)
		if err != nil {
			t.Fatalf("mcpSessionCommandLine(resources): %v", err)
		}
		resAns, code := runSessionJSONForTest(t, resLine[1:]...)
		if code != 0 {
			t.Fatalf("resources exit=%d ans=%+v", code, resAns)
		}
		memMap := resAns.Data["memory"].(map[string]any)
		if memMap["status"] != "unknown" {
			t.Fatalf("expected unknown memory, got %v", memMap)
		}
		if _, has := memMap["availableMB"]; has {
			t.Fatalf("unknown memory must omit availableMB: %v", memMap)
		}
		if _, has := memMap["totalMB"]; has {
			t.Fatalf("unknown memory must omit totalMB: %v", memMap)
		}
		cpuMap := resAns.Data["cpu"].(map[string]any)
		if cpuMap["status"] != "unknown" {
			t.Fatalf("expected unknown cpu, got %v", cpuMap)
		}
		if _, has := cpuMap["percent"]; has {
			t.Fatalf("unknown cpu must omit percent: %v", cpuMap)
		}

		startLine, err := mcpSessionCommandLine(map[string]json.RawMessage{
			"action":  json.RawMessage(`"start"`),
			"profile": json.RawMessage(`"worker"`),
			"slots":   json.RawMessage(`["gpu"]`),
		}, nil)
		if err != nil {
			t.Fatalf("mcpSessionCommandLine(start): %v", err)
		}
		startAns, code := runSessionJSONForTest(t, startLine[1:]...)
		if code != 10 || startAns.Reason != string(sessionhost.ReasonMemoryFloor) {
			t.Fatalf("expected memory-floor refusal, got exit=%d ans=%+v", code, startAns)
		}
		mf := startAns.Data["memoryFloor"].(map[string]any)
		if mf["status"] != "unknown" {
			t.Fatalf("expected memoryFloor.status=unknown, got %v", mf)
		}
		if _, has := mf["availableMB"]; has {
			t.Fatalf("unknown memoryFloor must omit availableMB: %v", mf)
		}

		resAfter, code := runSessionJSONForTest(t, resLine[1:]...)
		if code != 0 {
			t.Fatalf("resources after failed start exit=%d", code)
		}
		gpu := resAfter.Data["slots"].([]any)[0].(map[string]any)
		if gpu["used"] != float64(0) {
			t.Fatalf("gpu slot must remain unused after memory-floor refusal, got %v", gpu)
		}
	})

	t.Run("unreadable-host-ipc", func(t *testing.T) {
		clearSessionAgentEnvForTest(t)
		stateDir := t.TempDir()
		t.Setenv("FILEDO_STATE_DIR", stateDir)
		writeSessionTestSettings(t, stateDir, map[string]any{
			"enabled": true,
			"slots":   map[string]any{"gpu": 1},
		})
		oldClient, oldMem, oldCPU, oldDevs := sessionNewClient, sessionSampleMemory, sessionSampleCPU, sessionCollectDevices
		t.Cleanup(func() {
			sessionNewClient = oldClient
			sessionSampleMemory = oldMem
			sessionSampleCPU = oldCPU
			sessionCollectDevices = oldDevs
		})
		sessionNewClient = func() (*sessionhost.Client, error) {
			return nil, errors.New("pipe access denied")
		}
		sessionSampleMemory = func() sessionhost.MemorySample {
			return sessionhost.UnknownMemorySample("memory read denied")
		}
		sessionSampleCPU = func(context.Context, time.Duration) sessionhost.CPUSample {
			return sessionhost.UnknownCPUSample("cpu counter unavailable")
		}
		sessionCollectDevices = func(context.Context, DevicesSnapshotOptions) (DevicesSnapshot, error) {
			return DevicesSnapshot{}, errors.New("devices unreadable")
		}

		resLine, err := mcpSessionCommandLine(map[string]json.RawMessage{"action": json.RawMessage(`"resources"`)}, nil)
		if err != nil {
			t.Fatalf("mcpSessionCommandLine(resources): %v", err)
		}
		ans, code := runSessionJSONForTest(t, resLine[1:]...)
		if code != 0 {
			t.Fatalf("resources unreadable host exit=%d ans=%+v", code, ans)
		}
		slots, _ := ans.Data["slots"].([]any)
		if ans.Data["hostStatus"] != "unknown" || ans.Data["slotsStatus"] != "unknown" || len(slots) != 0 {
			t.Fatalf("unreadable host must report unknown empty slots, got %v", ans.Data)
		}
		if ans.Data["memory"].(map[string]any)["status"] != "unknown" ||
			ans.Data["cpu"].(map[string]any)["status"] != "unknown" ||
			ans.Data["devicesStatus"] != "unknown" ||
			ans.Data["leasesStatus"] != "unknown" {
			t.Fatalf("expected all unreadable resources to report unknown, got %v", ans.Data)
		}
	})
}
