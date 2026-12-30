//go:build windows

package main

import (
	"bytes"
	"encoding/json"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"golang.org/x/sys/windows/registry"

	"filedo/callstat"
)

func readMCPCallstatLines(t *testing.T, dir string) []map[string]any {
	t.Helper()
	entries, err := os.ReadDir(dir)
	if err != nil {
		t.Fatal(err)
	}
	var out []map[string]any
	for _, e := range entries {
		if !strings.HasPrefix(e.Name(), "calls-") {
			continue
		}
		data, err := os.ReadFile(filepath.Join(dir, e.Name()))
		if err != nil {
			t.Fatal(err)
		}
		for _, raw := range strings.Split(strings.TrimSpace(string(data)), "\n") {
			if raw == "" {
				continue
			}
			for _, forbidden := range []string{"Private", "secret_path", "secret_unknown_tool"} {
				if strings.Contains(raw, forbidden) {
					t.Fatalf("privacy leak (%q) in callstat line: %s", forbidden, raw)
				}
			}
			var m map[string]any
			if err := json.Unmarshal([]byte(raw), &m); err != nil {
				t.Fatalf("invalid json line %q: %v", raw, err)
			}
			out = append(out, m)
		}
	}
	return out
}

func TestMCPCallstatHandleRecordsAllPaths(t *testing.T) {
	statDir := t.TempDir()
	t.Setenv(callstat.EnvSwitch, "1")
	t.Setenv(callstat.EnvDir, statDir)

	// Point run_script at a missing HKCU scratch key so switch is deterministically off.
	oldHive, oldKey := mcpScriptHive, mcpScriptKeyPath
	mcpScriptHive = registry.CURRENT_USER
	mcpScriptKeyPath = `Software\FileDO_Test_Missing_Callstat_2054`
	t.Cleanup(func() { mcpScriptHive, mcpScriptKeyPath = oldHive, oldKey })

	callstat.BecomeResident("filedo", "test", catalogWord)
	t.Cleanup(callstat.EndResident)

	var out bytes.Buffer
	s := &mcpServer{
		stopDir: t.TempDir(),
		out:     &out,
		slots:   make(chan struct{}, 2),
		running: map[*mcpCall]bool{},
	}

	send := func(msg string) {
		t.Helper()
		s.handle([]byte(msg))
		s.calls.Wait()
	}

	// Legacy initialize sets server-wide clientInfo.
	send(`{"jsonrpc":"2.0","id":1,"method":"initialize","params":{"protocolVersion":"2025-11-25","clientInfo":{"name":"claude-code","version":"2.1.0"}}}`)
	// 1. In-process exists with a path that must never leak.
	send(`{"jsonrpc":"2.0","id":2,"method":"tools/call","params":{"name":"exists","arguments":{"paths":["C:\\Private\\secret_path.txt"]}}}`)
	// 2. Grouped tool help action (answered in server, no verb).
	send(`{"jsonrpc":"2.0","id":3,"method":"tools/call","params":{"name":"os_query","arguments":{"action":"help"}}}`)
	// 3. Grouped tool with unknown path action (must strip action, keep tool, exit 1).
	send(`{"jsonrpc":"2.0","id":4,"method":"tools/call","params":{"name":"os_query","arguments":{"action":"C:\\Private\\secret_path"}}}`)
	// 4. Server-only run_script while switch is off.
	send(`{"jsonrpc":"2.0","id":5,"method":"tools/call","params":{"name":"run_script","arguments":{"action":"C:\\Private\\secret_path"}}}`)
	// 5. Server-only background_run with invalid arguments (exit 1).
	send(`{"jsonrpc":"2.0","id":6,"method":"tools/call","params":{"name":"background_run","arguments":{"id":"bad"}}}`)
	// 6. Unknown tool name (must emit NO callstat line).
	send(`{"jsonrpc":"2.0","id":7,"method":"tools/call","params":{"name":"secret_unknown_tool","arguments":{}}}`)
	// 7. Current 2026-07-28 protocol with _meta clientInfo overriding initialize client.
	send(`{"jsonrpc":"2.0","id":8,"method":"tools/call","params":{"name":"exists","arguments":{"paths":["C:\\Private\\secret_path.txt"]},"_meta":{"io.modelcontextprotocol/protocolVersion":"2026-07-28","io.modelcontextprotocol/clientCapabilities":{},"io.modelcontextprotocol/clientInfo":{"name":"codex-cli","version":"0.9.1"}}}}`)

	callstat.EndResident()
	lines := readMCPCallstatLines(t, statDir)
	if len(lines) != 6 {
		t.Fatalf("expected 6 callstat lines (no double-count, unknown tool dropped), got %d: %v", len(lines), lines)
	}

	// 1. exists
	if lines[0]["route"] != callstat.RouteMCP || lines[0]["tool"] != "exists" || lines[0]["verb"] != "exists" ||
		lines[0]["client"] != "claude-code" || lines[0]["clientVersion"] != "2.1.0" || lines[0]["exit"] != float64(0) {
		t.Errorf("line 0 (exists): %v", lines[0])
	}
	// 2. os_query help
	if lines[1]["route"] != callstat.RouteMCP || lines[1]["tool"] != "os_query" || lines[1]["action"] != "help" ||
		lines[1]["client"] != "claude-code" || lines[1]["exit"] != float64(0) {
		t.Errorf("line 1 (os_query help): %v", lines[1])
	}
	if _, hasVerb := lines[1]["verb"]; hasVerb {
		t.Errorf("line 1 (os_query help) should omit verb: %v", lines[1])
	}
	// 3. os_query bad path action
	if lines[2]["route"] != callstat.RouteMCP || lines[2]["tool"] != "os_query" || lines[2]["exit"] != float64(1) {
		t.Errorf("line 2 (os_query bad action): %v", lines[2])
	}
	if _, hasAction := lines[2]["action"]; hasAction {
		t.Errorf("line 2 should strip unknown action: %v", lines[2])
	}
	// 4. run_script switch-off
	if lines[3]["route"] != callstat.RouteMCP || lines[3]["tool"] != "run_script" || lines[3]["exit"] != float64(1) {
		t.Errorf("line 3 (run_script): %v", lines[3])
	}
	if _, hasAction := lines[3]["action"]; hasAction {
		t.Errorf("line 3 should strip unapproved action: %v", lines[3])
	}
	// 5. background_run invalid params
	if lines[4]["route"] != callstat.RouteMCP || lines[4]["tool"] != "background_run" || lines[4]["exit"] != float64(1) {
		t.Errorf("line 4 (background_run): %v", lines[4])
	}
	// 6. _meta client override
	if lines[5]["route"] != callstat.RouteMCP || lines[5]["tool"] != "exists" || lines[5]["verb"] != "exists" ||
		lines[5]["client"] != "codex-cli" || lines[5]["clientVersion"] != "0.9.1" || lines[5]["exit"] != float64(0) {
		t.Errorf("line 5 (_meta override): %v", lines[5])
	}
}

func TestMCPCallstatActions(t *testing.T) {
	tools, err := mcpToolList()
	if err != nil {
		t.Fatal(err)
	}
	byName := map[string]mcpTool{}
	for _, tool := range tools {
		byName[tool.name] = tool
	}
	byName[mcpPrivOpsToolName] = mcpPrivOpsTool()

	rawArgs := func(m map[string]any) map[string]json.RawMessage {
		out := make(map[string]json.RawMessage, len(m))
		for k, v := range m {
			b, err := json.Marshal(v)
			if err != nil {
				t.Fatal(err)
			}
			out[k] = b
		}
		return out
	}

	cases := []struct {
		tool string
		args map[string]any
		want string
	}{
		{"power", map[string]any{"action": "STATUS"}, "status"},
		{"power", map[string]any{"action": "bogus"}, ""},
		{"devices", map[string]any{}, "list"},
		{"devices", map[string]any{"action": "claim"}, "claim"},
		{"devices", map[string]any{"action": "wipe"}, ""},
		{"agents", map[string]any{"action": "send"}, "send"},
		{"agents", map[string]any{"action": "bad"}, ""},
		{"session", map[string]any{"action": "output"}, "output"},
		{"session", map[string]any{"action": "bad"}, ""},
		{"privileged", map[string]any{"operation": "status"}, "status"},
		{"privileged", map[string]any{"operation": "service", "action": "startup"}, "service.set-startup"},
		{"privileged", map[string]any{"operation": "service", "action": "unknown"}, "service"},
		{"privileged", map[string]any{"operation": "rollback"}, "rollback.list"},
		{"privileged", map[string]any{"operation": "rollback", "snapshotId": "s1"}, "rollback.restore"},
		{"privileged", map[string]any{"operation": "evil"}, ""},
		{"os_query", map[string]any{"action": "ports"}, "ports"},
		{"os_query", map[string]any{"action": "help"}, "help"},
		{"os_query", map[string]any{"action": "C:\\bad"}, ""},
		{"read_text", map[string]any{"files": []string{"a.txt"}}, ""},
	}
	for _, tc := range cases {
		tool, ok := byName[tc.tool]
		if !ok {
			t.Fatalf("missing tool %q", tc.tool)
		}
		if got := mcpCallAction(tool, rawArgs(tc.args)); got != tc.want {
			t.Errorf("mcpCallAction(%s, %v) = %q, want %q", tc.tool, tc.args, got, tc.want)
		}
	}
}
