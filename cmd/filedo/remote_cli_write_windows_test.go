//go:build windows

package main

import (
	"bufio"
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"strconv"
	"strings"
	"sync/atomic"
	"testing"

	"filedo/statedir"
)

// TestRemoteCLIWriteHelperProcess stands in for `ssh <alias> filedo mcp` for
// remote write/undo CLI tests when FILEDO_TEST_CLI_WRITE_MODE is set.
func TestRemoteCLIWriteHelperProcess(t *testing.T) {
	mode := os.Getenv("FILEDO_TEST_CLI_WRITE_MODE")
	if mode == "" {
		return
	}
	callLogFile := os.Getenv("FILEDO_TEST_CLI_WRITE_CALL_LOG")
	counterFile := os.Getenv("FILEDO_TEST_CLI_WRITE_COUNTER")
	attempt := 0
	if counterFile != "" {
		raw, _ := os.ReadFile(counterFile)
		attempt, _ = strconv.Atoi(strings.TrimSpace(string(raw)))
		attempt++
		_ = os.WriteFile(counterFile, []byte(strconv.Itoa(attempt)), 0o600)
	}
	recordCall := func(name string, args json.RawMessage) {
		if callLogFile == "" {
			return
		}
		line := fmt.Sprintf(`{"tool":%q,"arguments":%s}`+"\n", name, string(args))
		f, err := os.OpenFile(callLogFile, os.O_CREATE|os.O_APPEND|os.O_WRONLY, 0o600)
		if err != nil {
			return
		}
		_, _ = f.WriteString(line)
		_ = f.Close()
	}

	var resolveMap map[string]string
	if rawMap := os.Getenv("FILEDO_TEST_CLI_WRITE_RESOLVE_MAP"); rawMap != "" {
		_ = json.Unmarshal([]byte(rawMap), &resolveMap)
	}
	var undoPaths []string
	omitUndoPaths := os.Getenv("FILEDO_TEST_CLI_WRITE_OMIT_UNDO_PATHS") == "1"
	if rawUndo := os.Getenv("FILEDO_TEST_CLI_WRITE_UNDO_PATHS"); rawUndo != "" {
		_ = json.Unmarshal([]byte(rawUndo), &undoPaths)
	}
	dropTools := map[string]bool{}
	for _, s := range strings.Split(os.Getenv("FILEDO_TEST_CLI_WRITE_DROP_TOOLS"), ",") {
		if s = strings.TrimSpace(s); s != "" {
			dropTools[s] = true
		}
	}
	dropOnce := os.Getenv("FILEDO_TEST_CLI_WRITE_DROP_ONCE") == "1"

	tools := []string{
		"list", "sizes", "exists", "file_info", "read_text", "find_text",
		"read_archive", "checksum", "processes", "wait", "past",
		"replace_text", "write_text", "copy", "move", "copy_batch", "move_batch", "delete", "undo",
	}
	toolList := make([]map[string]interface{}, 0, len(tools))
	for _, name := range tools {
		toolList = append(toolList, map[string]interface{}{"name": name})
	}

	reader := bufio.NewReader(os.Stdin)
	writeResp := func(obj interface{}) {
		b, err := json.Marshal(obj)
		if err != nil {
			fmt.Fprintf(os.Stderr, "helper marshal error: %v\n", err)
			os.Exit(3)
		}
		if _, err := os.Stdout.Write(append(b, '\n')); err != nil {
			fmt.Fprintf(os.Stderr, "helper stdout write error: %v\n", err)
			os.Exit(3)
		}
	}

	for {
		rawLine, rerr := reader.ReadBytes('\n')
		line := strings.TrimSpace(string(rawLine))
		if line != "" {
			var req struct {
				ID     json.RawMessage `json:"id"`
				Method string          `json:"method"`
				Params json.RawMessage `json:"params"`
			}
			if err := json.Unmarshal([]byte(line), &req); err != nil {
				fmt.Fprintf(os.Stderr, "helper bad json: %v\n", err)
				continue
			}
			switch req.Method {
			case "initialize":
				writeResp(map[string]interface{}{
					"jsonrpc": "2.0",
					"id":      req.ID,
					"result": map[string]interface{}{
						"protocolVersion": "2025-11-25",
						"serverInfo":      map[string]interface{}{"name": "filedo", "version": "2612271500"},
						"capabilities": map[string]interface{}{
							"experimental": map[string]interface{}{"filedo/answerOnce": map[string]interface{}{}},
						},
					},
				})
			case "tools/list":
				writeResp(map[string]interface{}{
					"jsonrpc": "2.0",
					"id":      req.ID,
					"result":  map[string]interface{}{"tools": toolList},
				})
			case "ping":
				writeResp(map[string]interface{}{
					"jsonrpc": "2.0",
					"id":      req.ID,
					"result":  map[string]interface{}{},
				})
			case "tools/call":
				var p struct {
					Name      string          `json:"name"`
					Arguments json.RawMessage `json:"arguments"`
				}
				_ = json.Unmarshal(req.Params, &p)
				argsText := strings.TrimSpace(string(p.Arguments))
				if argsText == "" {
					argsText = "{}"
				}
				recordCall(p.Name, json.RawMessage(argsText))

				if dropTools[p.Name] && (!dropOnce || attempt == 1) {
					os.Exit(255)
				}

				if p.Name == "exists" {
					var a struct {
						Paths []string `json:"paths"`
					}
					_ = json.Unmarshal([]byte(argsText), &a)
					entries := make([]map[string]interface{}, 0, len(a.Paths))
					for _, q := range a.Paths {
						final := ""
						for k, v := range resolveMap {
							if strings.EqualFold(k, q) {
								final = v
								break
							}
						}
						if final != "" {
							entries = append(entries, map[string]interface{}{
								"path":      q,
								"exists":    true,
								"kind":      "dir",
								"finalPath": final,
							})
						} else if strings.Contains(strings.ToLower(q), "missing-only") || strings.HasSuffix(strings.ToLower(q), `\new.txt`) {
							entries = append(entries, map[string]interface{}{
								"path":   q,
								"exists": false,
								"kind":   "missing",
							})
						} else {
							entries = append(entries, map[string]interface{}{
								"path":      q,
								"exists":    true,
								"kind":      "dir",
								"finalPath": q,
							})
						}
					}
					ansBytes, _ := json.Marshal(map[string]interface{}{
						"schemaVersion": 1,
						"command":       "exists",
						"status":        "done",
						"verdict":       "Done",
						"exitCode":      0,
						"message":       "ok",
						"elapsedMs":     2,
						"data":          map[string]interface{}{"paths": entries},
					})
					writeResp(map[string]interface{}{
						"jsonrpc": "2.0",
						"id":      req.ID,
						"result": map[string]interface{}{
							"content":           []map[string]interface{}{{"type": "text", "text": "ok"}},
							"structuredContent": json.RawMessage(ansBytes),
							"isError":           false,
						},
					})
					continue
				}

				if p.Name == "undo" {
					var a map[string]interface{}
					_ = json.Unmarshal([]byte(argsText), &a)
					_, hasRunID := a["run-id"]
					isDry, _ := a["dry-run"].(bool)
					data := map[string]interface{}{"args": json.RawMessage(argsText)}
					msg := "remote undo ok"
					if !hasRunID {
						data["runs"] = []map[string]interface{}{{"runId": 7, "command": "move"}}
						msg = "remote undo list (1 run)"
					} else if isDry && !omitUndoPaths {
						data["affectedPaths"] = undoPaths
						msg = "remote undo dry-run"
					}
					ansBytes, _ := json.Marshal(map[string]interface{}{
						"schemaVersion": 1,
						"command":       "undo",
						"status":        "done",
						"verdict":       "Done",
						"exitCode":      0,
						"message":       msg,
						"elapsedMs":     3,
						"numbers":       map[string]interface{}{"affected": len(undoPaths)},
						"data":          data,
					})
					writeResp(map[string]interface{}{
						"jsonrpc": "2.0",
						"id":      req.ID,
						"result": map[string]interface{}{
							"content":           []map[string]interface{}{{"type": "text", "text": msg}},
							"structuredContent": json.RawMessage(ansBytes),
							"isError":           false,
						},
					})
					continue
				}

				ansBytes, _ := json.Marshal(map[string]interface{}{
					"schemaVersion": 1,
					"command":       p.Name,
					"status":        "done",
					"verdict":       "Done",
					"exitCode":      0,
					"message":       "remote write ok for " + p.Name,
					"elapsedMs":     5,
					"numbers":       map[string]interface{}{"changed": 1},
					"data":          map[string]interface{}{"tool": p.Name, "args": json.RawMessage(argsText)},
				})
				writeResp(map[string]interface{}{
					"jsonrpc": "2.0",
					"id":      req.ID,
					"result": map[string]interface{}{
						"content":           []map[string]interface{}{{"type": "text", "text": "ok"}},
						"structuredContent": json.RawMessage(ansBytes),
						"isError":           false,
					},
				})
			}
		}
		if rerr != nil {
			if rerr.Error() == "EOF" {
				os.Exit(0)
			}
			os.Exit(3)
		}
	}
}

func setupRemoteCLIWriteTestEnv(t *testing.T, hostsJSON string, env map[string]string) (stateDir string, launches *atomic.Int32, callLog string) {
	t.Helper()
	stateDir = t.TempDir()
	t.Setenv(statedir.EnvOverride, stateDir)
	if err := os.WriteFile(filepath.Join(stateDir, "cli-settings.json"), []byte(hostsJSON), 0o600); err != nil {
		t.Fatalf("write cli-settings.json: %v", err)
	}
	callLog = filepath.Join(t.TempDir(), "calls.jsonl")
	counterFile := filepath.Join(t.TempDir(), "counter.txt")
	var count atomic.Int32

	oldFactory := remoteCLIClientFactory
	remoteCLIClientFactory = func() *remoteMCPPool {
		return newRemoteMCPPool(remoteMCPPoolOptions{
			IdleTimeout: -1,
			Launch: func(_ context.Context, _ remoteHost) (*remoteMCPProcess, error) {
				count.Add(1)
				cmd := exec.Command(os.Args[0], "-test.run=^TestRemoteCLIWriteHelperProcess$")
				cmd.Env = append(os.Environ(),
					"FILEDO_TEST_CLI_WRITE_MODE=ok",
					"FILEDO_TEST_CLI_WRITE_CALL_LOG="+callLog,
					"FILEDO_TEST_CLI_WRITE_COUNTER="+counterFile,
				)
				for k, v := range env {
					cmd.Env = append(cmd.Env, k+"="+v)
				}
				return startRemoteMCPCmd(cmd, nil, false)
			},
		})
	}
	t.Cleanup(func() { remoteCLIClientFactory = oldFactory })
	return stateDir, &count, callLog
}

func runRemoteCLIWriteDispatch(t *testing.T, asJSON, withHistory bool, args ...string) (jsonOut, stdoutText string, exitCode int) {
	t.Helper()
	savedJSON, savedMode, savedOut, savedQuiet := jsonOutputMode, machineOutputMode, jsonAnswerOut, quietMode
	savedIH := globalInterruptHandler
	savedPending := pendingRunModes
	savedHist := activeHistoryLogger
	savedNoHistFlag := noHistoryFlag
	origStdout := os.Stdout
	defer func() {
		jsonOutputMode, machineOutputMode, jsonAnswerOut, quietMode = savedJSON, savedMode, savedOut, savedQuiet
		globalInterruptHandler = savedIH
		pendingRunModes = savedPending
		activeHistoryLogger = savedHist
		noHistoryFlag = savedNoHistFlag
		os.Stdout = origStdout
		resetRunOutcome()
	}()

	resetRunOutcome()
	globalInterruptHandler = newInterruptHandlerNoSignals()
	pendingRunModes = RunModes{}
	quietMode = false
	noHistoryFlag = !withHistory

	var jbuf bytes.Buffer
	if asJSON {
		jsonOutputMode = true
		machineOutputMode = true
		jsonAnswerOut = &jbuf
	} else {
		jsonOutputMode = false
		machineOutputMode = false
	}

	r, w, err := os.Pipe()
	if err != nil {
		t.Fatalf("pipe: %v", err)
	}
	os.Stdout = w
	hl := NewHistoryLogger(append([]string{"filedo"}, args...))
	if !withHistory {
		hl.enabled = false
	}
	activeHistoryLogger = hl
	_ = dispatchLine(args, hl, false)
	finishRun()
	hl.Finish()
	_ = w.Close()
	os.Stdout = origStdout
	var tbuf bytes.Buffer
	_, _ = tbuf.ReadFrom(r)
	_ = r.Close()
	return strings.TrimSpace(jbuf.String()), tbuf.String(), globalExitCode
}

func readRemoteCLIWriteHistory(t *testing.T, stateDir string) []HistoryEntry {
	t.Helper()
	histPath := filepath.Join(stateDir, "history.json")
	entries, err := readMergedHistory(histPath)
	if err != nil {
		t.Fatalf("readMergedHistory: %v", err)
	}
	return entries
}

func mutatingCallsOnly(recs []remoteCLICallRecord) []remoteCLICallRecord {
	var out []remoteCLICallRecord
	for _, r := range recs {
		if r.Tool == "exists" {
			continue
		}
		if r.Tool == "undo" {
			if _, hasRunID := r.Arguments["run-id"]; !hasRunID {
				continue
			}
			if dry, _ := r.Arguments["dry-run"].(bool); dry {
				continue
			}
		}
		out = append(out, r)
	}
	return out
}

func TestRemoteCLIWrite_AllCommandsAndAliases(t *testing.T) {
	dir := t.TempDir()
	pairsFile := filepath.Join(dir, "pairs.json")
	if err := os.WriteFile(pairsFile, []byte(`[{"old":"foo","new":"bar","expect":"all"}]`), 0o600); err != nil {
		t.Fatal(err)
	}
	mapFile := filepath.Join(dir, "map.jsonl")
	if err := os.WriteFile(mapFile, []byte(`{"src":"Z:\\a.txt","dst":"Z:\\b.txt"}`+"\n"+`{"src":"Z:\\c.txt","dst":"Z:\\d.txt"}`+"\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	writesFile := filepath.Join(dir, "writes.jsonl")
	if err := os.WriteFile(writesFile, []byte(`{"path":"Z:\\w1.txt","text":"one"}`+"\n"), 0o600); err != nil {
		t.Fatal(err)
	}

	undoPathsJSON, _ := json.Marshal([]string{`Z:\Work\ok.txt`})
	env := map[string]string{"FILEDO_TEST_CLI_WRITE_UNDO_PATHS": string(undoPathsJSON)}

	cases := []struct {
		name       string
		args       []string
		wantTool   string
		wantHistOp string
		checkArg   func(t *testing.T, a map[string]interface{})
	}{
		{
			name:       "replace_text_pairs_file",
			args:       []string{"replace-text", `Z:\Work\app.conf`, "--pairs", pairsFile, "--dry-run", "--host", "Box1"},
			wantTool:   "replace_text",
			wantHistOp: "replace-text",
			checkArg: func(t *testing.T, a map[string]interface{}) {
				if a["dry-run"] != true {
					t.Fatalf("expected dry-run=true: %+v", a)
				}
				pairs := a["pairs"].([]interface{})
				p0 := pairs[0].(map[string]interface{})
				if p0["old"] != "foo" || p0["new"] != "bar" || p0["expect"] != "all" {
					t.Fatalf("unexpected pair: %+v", p0)
				}
			},
		},
		{
			name:       "replace_text_alias_treplace",
			args:       []string{"treplace", `Z:\Work\app.conf`, "--old", "a", "--new", "b", "--regex", "--host", "Box1"},
			wantTool:   "replace_text",
			wantHistOp: "replace-text",
			checkArg: func(t *testing.T, a map[string]interface{}) {
				if a["regex"] != true {
					t.Fatalf("expected regex=true: %+v", a)
				}
			},
		},
		{
			name:       "replace_text_line_endings_only",
			args:       []string{"replace-text", `Z:\Work\app.conf`, "--line-endings", "crlf", "--host", "Box1"},
			wantTool:   "replace_text",
			wantHistOp: "replace-text",
			checkArg: func(t *testing.T, a map[string]interface{}) {
				if _, has := a["pairs"]; has || a["line-endings"] != "crlf" {
					t.Fatalf("expected line-endings alone: %+v", a)
				}
			},
		},
		{
			name:       "write_text_line_endings",
			args:       []string{"write-text", `Z:\Work\note.txt`, "--text", "hello\n", "--append", "--line-endings=auto", "--host", "Box1"},
			wantTool:   "write_text",
			wantHistOp: "write-text",
			checkArg: func(t *testing.T, a map[string]interface{}) {
				if a["line-endings"] != "auto" || a["mode"] != "append" {
					t.Fatalf("expected line-endings=auto with append: %+v", a)
				}
			},
		},
		{
			name:       "write_text_single",
			args:       []string{"write-text", `Z:\Work\note.txt`, "--text", "hello", "--replace", "--create-parents", "--host", "Box1"},
			wantTool:   "write_text",
			wantHistOp: "write-text",
			checkArg: func(t *testing.T, a map[string]interface{}) {
				if a["path"] != `Z:\Work\note.txt` || a["text"] != "hello" || a["mode"] != "replace" || a["create-parents"] != true {
					t.Fatalf("unexpected write_text args: %+v", a)
				}
			},
		},
		{
			name:       "write_text_alias_wtext_encoding",
			args:       []string{"wtext", `Z:\Work\enc.txt`, "--text", "hi", "--encoding", "utf-8", "--bom", "--host", "Box1"},
			wantTool:   "write_text",
			wantHistOp: "write-text",
			checkArg: func(t *testing.T, a map[string]interface{}) {
				writes := a["writes"].([]interface{})
				w0 := writes[0].(map[string]interface{})
				if w0["path"] != `Z:\Work\enc.txt` || w0["bom"] != true || w0["encoding"] != "utf-8" {
					t.Fatalf("unexpected writes[0]: %+v", w0)
				}
			},
		},
		{
			name:       "write_text_manifest",
			args:       []string{"writetext", "--writes-from", writesFile, "--replace", "--host", "Box1"},
			wantTool:   "write_text",
			wantHistOp: "write-text",
			checkArg: func(t *testing.T, a map[string]interface{}) {
				writes := a["writes"].([]interface{})
				if len(writes) != 1 || writes[0].(map[string]interface{})["mode"] != "replace" {
					t.Fatalf("unexpected writes manifest args: %+v", a)
				}
			},
		},
		{
			name:       "write_text_expect_version_single",
			args:       []string{"write-text", `Z:\Work\ver.txt`, "--text", "hi", "--replace", "--expect-version", "sha256:" + strings.Repeat("AB", 32), "--host", "Box1"},
			wantTool:   "write_text",
			wantHistOp: "write-text",
			checkArg: func(t *testing.T, a map[string]interface{}) {
				want := "sha256:" + strings.Repeat("ab", 32)
				if a["expect-version"] != want {
					t.Fatalf("expected expect-version=%q, got %+v", want, a)
				}
			},
		},
		{
			name:       "write_text_expect_version_encoding",
			args:       []string{"write-text", `Z:\Work\verenc.txt`, "--text", "hi", "--replace", "--encoding", "utf-8", "--expect-version", "missing", "--host", "Box1"},
			wantTool:   "write_text",
			wantHistOp: "write-text",
			checkArg: func(t *testing.T, a map[string]interface{}) {
				writes := a["writes"].([]interface{})
				w0 := writes[0].(map[string]interface{})
				if w0["expect-version"] != "missing" {
					t.Fatalf("expected writes[0].expect-version=missing, got %+v", w0)
				}
			},
		},
		{
			name: "write_text_expect_version_manifest",
			args: func() []string {
				m := filepath.Join(t.TempDir(), "ver-writes.jsonl")
				line := `{"path":"Z:\\Work\\m.txt","text":"ok","mode":"replace","expectVersion":"sha256:` + strings.Repeat("CD", 32) + `"}` + "\n"
				if err := os.WriteFile(m, []byte(line), 0o600); err != nil {
					t.Fatal(err)
				}
				return []string{"write-text", "--writes-from", m, "--host", "Box1"}
			}(),
			wantTool:   "write_text",
			wantHistOp: "write-text",
			checkArg: func(t *testing.T, a map[string]interface{}) {
				writes := a["writes"].([]interface{})
				w0 := writes[0].(map[string]interface{})
				want := "sha256:" + strings.Repeat("cd", 32)
				if w0["expect-version"] != want {
					t.Fatalf("expected manifest writes[0].expect-version=%q, got %+v", want, w0)
				}
			},
		},
		{
			name:       "copy_alias_cp",
			args:       []string{"cp", `Z:\Src\a.txt`, `Z:\Dst\a.txt`, "--replace", "--dry-run", "--host", "Box1"},
			wantTool:   "copy",
			wantHistOp: "copy",
			checkArg: func(t *testing.T, a map[string]interface{}) {
				if a["to"] != `Z:\Dst\a.txt` || a["replace"] != true || a["dry-run"] != true {
					t.Fatalf("unexpected copy args: %+v", a)
				}
			},
		},
		{
			name:       "copy_target_first",
			args:       []string{`Z:\Src\a.txt`, "copy", `Z:\Dst\`, "--host", "Box1"},
			wantTool:   "copy",
			wantHistOp: "copy",
			checkArg: func(t *testing.T, a map[string]interface{}) {
				if a["destination"] != `Z:\Dst\` {
					t.Fatalf("unexpected target-first copy args: %+v", a)
				}
			},
		},
		{
			name:       "copy_map_from_batch",
			args:       []string{"copy", "--map-from", mapFile, "--create-parents", "--verify-sha256", "--host", "Box1"},
			wantTool:   "copy_batch",
			wantHistOp: "copy",
			checkArg: func(t *testing.T, a map[string]interface{}) {
				items := a["items"].([]interface{})
				if len(items) != 2 || a["create-parents"] != true || a["verify-sha256"] != true {
					t.Fatalf("unexpected copy_batch args: %+v", a)
				}
			},
		},
		{
			name:       "move_alias_mv",
			args:       []string{"mv", `Z:\Src\a.txt`, `Z:\Dst\a.txt`, "--yes", "--replace", "--host", "Box1"},
			wantTool:   "move",
			wantHistOp: "move",
			checkArg: func(t *testing.T, a map[string]interface{}) {
				if a["yes"] != true || a["replace"] != true || a["to"] != `Z:\Dst\a.txt` {
					t.Fatalf("unexpected move args: %+v", a)
				}
			},
		},
		{
			name:       "move_with_to_connector",
			args:       []string{"move", `Z:\Src\a.txt`, "to", `Z:\Dst\a.txt`, "--yes", "--host", "Box1"},
			wantTool:   "move",
			wantHistOp: "move",
			checkArg: func(t *testing.T, a map[string]interface{}) {
				srcs, _ := a["sources"].([]interface{})
				if len(srcs) != 1 || srcs[0] != `Z:\Src\a.txt` || a["to"] != `Z:\Dst\a.txt` {
					t.Fatalf("move with 'to' connector sent wrong args: %+v", a)
				}
			},
		},
		{
			name:       "move_map_from_batch",
			args:       []string{"move", "--map-from", mapFile, "--yes", "--dry-run", "--host", "Box1"},
			wantTool:   "move_batch",
			wantHistOp: "move",
			checkArg: func(t *testing.T, a map[string]interface{}) {
				if a["yes"] != true || a["dry-run"] != true || len(a["items"].([]interface{})) != 2 {
					t.Fatalf("unexpected move_batch args: %+v", a)
				}
			},
		},
		{
			name:       "delete_alias_rm",
			args:       []string{"rm", `Z:\Tmp\old.log`, "--yes", "--allow-missing", "--dry-run", "--host", "Box1"},
			wantTool:   "delete",
			wantHistOp: "delete",
			checkArg: func(t *testing.T, a map[string]interface{}) {
				if a["yes"] != true || a["allow-missing"] != true || a["dry-run"] != true {
					t.Fatalf("unexpected delete args: %+v", a)
				}
			},
		},
		{
			name:       "undo_list",
			args:       []string{"undo", "--limit", "5", "--all", "--host", "Box1"},
			wantTool:   "undo",
			wantHistOp: "undo-list",
			checkArg: func(t *testing.T, a map[string]interface{}) {
				if a["limit"] != float64(5) || a["all"] != true {
					t.Fatalf("unexpected undo list args: %+v", a)
				}
				if _, hasID := a["run-id"]; hasID {
					t.Fatalf("undo list must not send run-id: %+v", a)
				}
			},
		},
		{
			name:       "undo_restore",
			args:       []string{"undo", "7", "--host", "Box1"},
			wantTool:   "undo",
			wantHistOp: "undo",
			checkArg: func(t *testing.T, a map[string]interface{}) {
				if a["run-id"] != float64(7) {
					t.Fatalf("unexpected undo restore args: %+v", a)
				}
			},
		},
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			stateDir, launches, callLog := setupRemoteCLIWriteTestEnv(t, testRemoteHostsSettings, env)
			j, _, code := runRemoteCLIWriteDispatch(t, true, true, tc.args...)
			if code != 0 {
				t.Fatalf("exit=%d json=%s", code, j)
			}
			if launches.Load() != 1 {
				t.Fatalf("launches=%d want 1", launches.Load())
			}
			var top map[string]interface{}
			if err := json.Unmarshal([]byte(j), &top); err != nil {
				t.Fatalf("bad JSON %q: %v", j, err)
			}
			if top["host"] != "Box1" {
				t.Fatalf("expected host=Box1, got %v in %s", top["host"], j)
			}
			recs := readRemoteCLICalls(t, callLog)
			if len(recs) != 1 || recs[0].Tool != tc.wantTool {
				t.Fatalf("calls=%+v want tool=%s", recs, tc.wantTool)
			}
			tc.checkArg(t, recs[0].Arguments)

			entries := readRemoteCLIWriteHistory(t, stateDir)
			if len(entries) != 1 {
				t.Fatalf("expected strictly 1 history entry, got %d: %+v", len(entries), entries)
			}
			e := entries[0]
			if e.Host != "Box1" || e.Operation != tc.wantHistOp || e.ExitCode != 0 || !e.Success {
				t.Fatalf("unexpected history entry: %+v", e)
			}
			if e.Target == "" || e.Target == e.Host {
				t.Fatalf("history target lost remote summary: %+v", e)
			}
		})
	}
}

func TestRemoteCLIWrite_ReadOnlyGuardAndNoBypassFlags(t *testing.T) {
	roDir := `D:\BackupsLongName`
	hostsJSON := fmt.Sprintf(`{"hosts":[{"name":"Box1","ssh":"box1-ssh","readOnly":[%q]}]}`, roDir)
	resolveMap := map[string]string{
		`D:\BACKU~1`:          roDir,
		`D:\BACKU~1\keep.txt`: roDir + `\keep.txt`,
		`D:\linkdir`:          roDir,
		`D:\linkdir\keep.txt`: roDir + `\keep.txt`,
		`D:\linkdir\sub`:      roDir + `\sub`,
	}
	resolveJSON, _ := json.Marshal(resolveMap)
	undoROJSON, _ := json.Marshal([]string{`D:\BackupsLongName\restored.txt`})
	env := map[string]string{
		"FILEDO_TEST_CLI_WRITE_RESOLVE_MAP": string(resolveJSON),
		"FILEDO_TEST_CLI_WRITE_UNDO_PATHS":  string(undoROJSON),
	}

	cases := []struct {
		name string
		args []string
	}{
		{"write_direct", []string{"write-text", `D:\BackupsLongName\a.txt`, "--text", "x", "--replace", "--create-parents", "--host", "Box1"}},
		{"write_dry_run_ro_still_refused", []string{"write-text", `D:\BackupsLongName\a.txt`, "--text", "x", "--dry-run", "--host", "Box1"}},
		{"write_case_slash_dotdot", []string{"write-text", `d:/work/../backupslongname/a.txt`, "--text", "x", "--host", "Box1"}},
		{"write_extended_prefix", []string{"write-text", `\\?\D:\BackupsLongName\a.txt`, "--text", "x", "--host", "Box1"}},
		{"write_8_3_short_name", []string{"write-text", `D:\BACKU~1\keep.txt`, "--text", "x", "--host", "Box1"}},
		{"write_symlink_junction", []string{"write-text", `D:\linkdir\sub\new.txt`, "--text", "x", "--host", "Box1"}},
		{"replace_direct_flags", []string{"replace-text", `D:\BackupsLongName\f.txt`, "--old", "a", "--new", "b", "--permanent", "--dry-run", "--host", "Box1"}},
		{"copy_dst_ro_replace", []string{"copy", `C:\tmp\a.txt`, `D:\BackupsLongName\a.txt`, "--yes", "--force", "--replace", "--permanent", "--dry-run", "--host", "Box1"}},
		{"move_src_ro", []string{"move", `D:\BackupsLongName\a.txt`, `C:\out\a.txt`, "--yes", "-y", "--force", "--replace", "--permanent", "--dry-run", "--host", "Box1"}},
		{"move_dst_ro", []string{"move", `C:\src\a.txt`, `D:\BackupsLongName\a.txt`, "--yes", "--replace", "--host", "Box1"}},
		{"move_parent_ro", []string{"move", `D:\`, `C:\out`, "--yes", "--host", "Box1"}},
		{"move_wildcard_ro", []string{"move", `D:\*`, `C:\out`, "--yes", "--host", "Box1"}},
		{"delete_direct_all_flags", []string{"delete", `D:\BackupsLongName\a.txt`, "--yes", "-y", "--force", "--permanent", "--dry-run", "--allow-missing", "--host", "Box1"}},
		{"delete_parent_ro", []string{"delete", `D:\`, "--yes", "--force", "--permanent", "--host", "Box1"}},
		{"delete_8_3_short_name", []string{"del", `D:\BACKU~1\keep.txt`, "--yes", "--host", "Box1"}},
		{"delete_link_junction", []string{"rm", `D:\linkdir\keep.txt`, "--yes", "--host", "Box1"}},
		{"undo_restore_ro", []string{"undo", "7", "--dry-run", "--host", "Box1"}},
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			stateDir, _, callLog := setupRemoteCLIWriteTestEnv(t, hostsJSON, env)
			j, _, code := runRemoteCLIWriteDispatch(t, true, true, tc.args...)
			if code != 10 {
				t.Fatalf("exit=%d want 10 json=%s", code, j)
			}
			if !strings.Contains(j, `"reason":"read-only"`) || !strings.Contains(j, `"host":"Box1"`) || !strings.Contains(j, "BackupsLongName") {
				t.Fatalf("refusal missing read-only/host/folder: %s", j)
			}
			recs := readRemoteCLICalls(t, callLog)
			if mut := mutatingCallsOnly(recs); len(mut) != 0 {
				t.Fatalf("read-only refusal leaked %d mutating remote RPC(s): %+v", len(mut), mut)
			}
			entries := readRemoteCLIWriteHistory(t, stateDir)
			if len(entries) != 1 || entries[0].Host != "Box1" || entries[0].ExitCode != 10 || entries[0].Reason != reasonRemoteReadOnly {
				t.Fatalf("expected 1 read-only refusal history entry, got %+v", entries)
			}
		})
	}

	// Copy FROM a read-only folder TO a writable folder is allowed (read-only source).
	t.Run("copy_from_ro_to_writable_allowed", func(t *testing.T) {
		stateDir, _, callLog := setupRemoteCLIWriteTestEnv(t, hostsJSON, env)
		j, _, code := runRemoteCLIWriteDispatch(t, true, true, "copy", `D:\BackupsLongName\a.txt`, `C:\out\a.txt`, "--host", "Box1")
		if code != 0 {
			t.Fatalf("expected copy from readOnly to succeed, exit=%d json=%s", code, j)
		}
		if mut := mutatingCallsOnly(readRemoteCLICalls(t, callLog)); len(mut) != 1 || mut[0].Tool != "copy" {
			t.Fatalf("expected 1 copy RPC, got %+v", mut)
		}
		if entries := readRemoteCLIWriteHistory(t, stateDir); len(entries) != 1 || entries[0].Host != "Box1" || entries[0].ExitCode != 0 {
			t.Fatalf("unexpected history: %+v", entries)
		}
	})

	// nohist and --no-history suppress local refusal recording too.
	t.Run("nohist_skips_local_history", func(t *testing.T) {
		stateDir, _, _ := setupRemoteCLIWriteTestEnv(t, hostsJSON, env)
		_, _, code := runRemoteCLIWriteDispatch(t, true, true, "delete", `D:\BackupsLongName\a.txt`, "--yes", "nohist", "--host", "Box1")
		if code != 10 {
			t.Fatalf("expected exit 10, got %d", code)
		}
		if entries := readRemoteCLIWriteHistory(t, stateDir); len(entries) != 0 {
			t.Fatalf("expected 0 history entries with nohist, got %+v", entries)
		}
		_, _, code = runRemoteCLIWriteDispatch(t, true, false, "delete", `D:\BackupsLongName\a.txt`, "--yes", "--host", "Box1")
		if code != 10 {
			t.Fatalf("expected exit 10, got %d", code)
		}
		if entries := readRemoteCLIWriteHistory(t, stateDir); len(entries) != 0 {
			t.Fatalf("expected 0 history entries with --no-history, got %+v", entries)
		}
	})
}

func TestRemoteCLIWrite_MidChangeDropIsUnknownAndNotRetried(t *testing.T) {
	stateDir, launches, callLog := setupRemoteCLIWriteTestEnv(t, testRemoteHostsSettings, map[string]string{
		"FILEDO_TEST_CLI_WRITE_DROP_TOOLS": "delete",
	})
	j, _, code := runRemoteCLIWriteDispatch(t, true, true, "delete", `Z:\Work\victim.txt`, "--yes", "--host", "Box1")
	if code != remoteUnknownDropExitCode {
		t.Fatalf("exit=%d want %d json=%s", code, remoteUnknownDropExitCode, j)
	}
	if launches.Load() != 1 {
		t.Fatalf("launches=%d want 1 (must not reconnect/retry)", launches.Load())
	}
	if mut := mutatingCallsOnly(readRemoteCLICalls(t, callLog)); len(mut) != 1 {
		t.Fatalf("expected strictly 1 mutating RPC, got %d: %+v", len(mut), mut)
	}
	var doc struct {
		Host     string                 `json:"host"`
		Status   string                 `json:"status"`
		Verdict  string                 `json:"verdict"`
		ExitCode int                    `json:"exitCode"`
		Reason   string                 `json:"reason"`
		Data     map[string]interface{} `json:"data"`
	}
	if err := json.Unmarshal([]byte(j), &doc); err != nil {
		t.Fatalf("bad JSON %q: %v", j, err)
	}
	if doc.Host != "Box1" || doc.Status != "unknown" || doc.Status == "done" ||
		doc.Verdict != "Not proven" || doc.ExitCode != 15 || doc.Reason != reasonRemoteConnectionLost ||
		doc.Data["retried"] != false || doc.Data["remoteState"] != "unknown" {
		t.Fatalf("unexpected unknown-drop JSON: %s", j)
	}
	entries := readRemoteCLIWriteHistory(t, stateDir)
	if len(entries) != 1 || entries[0].Host != "Box1" || entries[0].ExitCode != 15 ||
		entries[0].Reason != reasonRemoteConnectionLost || !strings.Contains(entries[0].Target, `Z:\Work\victim.txt`) {
		t.Fatalf("unexpected unknown-drop history: %+v", entries)
	}

	// Undo list (no run-id) uses retryOnDrop=true and recovers after one drop.
	t.Run("undo_list_retries_on_drop", func(t *testing.T) {
		_, listLaunches, listLog := setupRemoteCLIWriteTestEnv(t, testRemoteHostsSettings, map[string]string{
			"FILEDO_TEST_CLI_WRITE_DROP_TOOLS": "undo",
			"FILEDO_TEST_CLI_WRITE_DROP_ONCE":  "1",
		})
		lj, _, lcode := runRemoteCLIWriteDispatch(t, true, true, "undo", "list", "--host", "Box1")
		if lcode != 0 || listLaunches.Load() != 2 {
			t.Fatalf("undo list retry: exit=%d launches=%d json=%s", lcode, listLaunches.Load(), lj)
		}
		if recs := readRemoteCLICalls(t, listLog); len(recs) != 2 {
			t.Fatalf("expected 2 undo list RPC attempts, got %+v", recs)
		}
	})
}

func TestRemoteCLIWrite_DisallowedFlagsAndUnsupportedCommands(t *testing.T) {
	_, launches, _ := setupRemoteCLIWriteTestEnv(t, testRemoteHostsSettings, nil)
	refused := [][]string{
		{"write-text", `Z:\a.txt`, "--text", "x", "--dry-run", "--host", "Box1"},
		{"write-text", `Z:\a.txt`, "--text", "x", "--expect-version", "bad", "--host", "Box1"},
		{"write-text", "--writes-from", "m.jsonl", "--expect-version", "missing", "--host", "Box1"},
		{"undo", "list", "--dry-run", "--host", "Box1"},
		{"delete", `Z:\a.txt`, "--plan-out", filepath.Join(t.TempDir(), "p.json"), "--host", "Box1"},
		{"delete", `Z:\a.txt`, "--receipt", filepath.Join(t.TempDir(), "r.json"), "--host", "Box1"},
		{"delete", `Z:\a.txt`, "--atomic", "--host", "Box1"},
		{"delete", `Z:\a.txt`, "--resume", "--host", "Box1"},
		{"delete", `Z:\a.txt`, "--retry-locked", "5s", "--host", "Box1"},
		{"wipe", `Z:\a`, "--host", "Box1"},
		{"fill", `Z:\a`, "--host", "Box1"},
		{"test", `Z:\a`, "--host", "Box1"},
		{"fdsec", "list", `Z:\a`, "--host", "Box1"},
	}
	for _, argv := range refused {
		j, _, code := runRemoteCLIWriteDispatch(t, true, false, argv...)
		if code != 10 {
			t.Errorf("%v: exit=%d want 10 json=%s", argv, code, j)
		}
		if !strings.Contains(j, `"host":"Box1"`) {
			t.Errorf("%v: missing host attribution in %s", argv, j)
		}
	}
	if launches.Load() != 0 {
		t.Fatalf("refused invocations launched %d child process(es)", launches.Load())
	}
}

func TestRemoteCLIWrite_UndoMissingAffectedPathsFailsClosed(t *testing.T) {
	hostsJSON := `{"hosts":[{"name":"Box1","ssh":"box1-ssh","readOnly":["D:\\BackupsLongName"]}]}`
	stateDir, _, callLog := setupRemoteCLIWriteTestEnv(t, hostsJSON, map[string]string{
		"FILEDO_TEST_CLI_WRITE_OMIT_UNDO_PATHS": "1",
	})
	j, _, code := runRemoteCLIWriteDispatch(t, true, true, "undo", "7", "--host", "Box1")
	if code == 0 {
		t.Fatalf("expected undo restore without data.affectedPaths to fail closed, json=%s", j)
	}
	if mut := mutatingCallsOnly(readRemoteCLICalls(t, callLog)); len(mut) != 0 {
		t.Fatalf("fail-closed undo leaked mutating RPC: %+v", mut)
	}
	if entries := readRemoteCLIWriteHistory(t, stateDir); len(entries) != 1 || entries[0].Host != "Box1" || entries[0].ExitCode == 0 {
		t.Fatalf("expected 1 failed undo history entry, got %+v", entries)
	}
}

func TestRemoteCLIWrite_CopyIntoAndTo(t *testing.T) {
	// --into sets MCP destination (folder), even without a trailing backslash.
	spec, err := remoteBuildCopyMoveSpecFor(false, false, "BoxA", []string{`D:\src\a.txt`, `D:\dst`, "--into"})
	if err != nil {
		t.Fatalf("--into failed: %v", err)
	}
	if string(spec.toolArgs["destination"]) != `"D:\\dst"` || spec.toolArgs["to"] != nil {
		t.Fatalf("--into args = %+v, want destination", spec.toolArgs)
	}

	// --into=<dir> supplies destination inline.
	spec, err = remoteBuildCopyMoveSpecFor(false, false, "BoxA", []string{`D:\src\a.txt`, `--into=D:\dst2`})
	if err != nil {
		t.Fatalf("--into=<dir> failed: %v", err)
	}
	if string(spec.toolArgs["destination"]) != `"D:\\dst2"` || spec.toolArgs["to"] != nil {
		t.Fatalf("--into=<dir> args = %+v, want destination", spec.toolArgs)
	}

	// --to sets MCP to (exact path).
	spec, err = remoteBuildCopyMoveSpecFor(false, false, "BoxA", []string{`D:\src\a.txt`, `D:\dst\b.txt`, "--to"})
	if err != nil {
		t.Fatalf("--to failed: %v", err)
	}
	if string(spec.toolArgs["to"]) != `"D:\\dst\\b.txt"` || spec.toolArgs["destination"] != nil {
		t.Fatalf("--to args = %+v, want to", spec.toolArgs)
	}

	// --to=<path> supplies exact destination inline.
	spec, err = remoteBuildCopyMoveSpecFor(false, false, "BoxA", []string{`D:\src\a.txt`, `--to=D:\dst\c.txt`})
	if err != nil {
		t.Fatalf("--to=<path> failed: %v", err)
	}
	if string(spec.toolArgs["to"]) != `"D:\\dst\\c.txt"` || spec.toolArgs["destination"] != nil {
		t.Fatalf("--to=<path> args = %+v, want to", spec.toolArgs)
	}

	// Conflict --into + --to refused.
	if _, err := remoteBuildCopyMoveSpecFor(false, false, "BoxA", []string{`D:\a.txt`, `D:\b`, "--into", "--to"}); err == nil || !strings.Contains(err.Error(), "--to") {
		t.Fatalf("expected --into+--to refusal, got %v", err)
	}

	// --to with trailing backslash refused naming --into.
	if _, err := remoteBuildCopyMoveSpecFor(false, false, "BoxA", []string{`D:\a.txt`, `D:\dst\`, "--to"}); err == nil || !strings.Contains(err.Error(), "--into") {
		t.Fatalf("expected --to trailing-slash refusal naming --into, got %v", err)
	}

	// --into / --to on move refused with replacement hints.
	if _, err := remoteBuildCopyMoveSpecFor(true, false, "BoxA", []string{`D:\a.txt`, `D:\dst`, "--into"}); err == nil || !strings.Contains(err.Error(), "backslash") {
		t.Fatalf("expected move --into refusal hint, got %v", err)
	}
	if _, err := remoteBuildCopyMoveSpecFor(true, false, "BoxA", []string{`D:\a.txt`, `D:\b.txt`, "--to"}); err == nil || !strings.Contains(err.Error(), "--exact") {
		t.Fatalf("expected move --to refusal hint, got %v", err)
	}
}
