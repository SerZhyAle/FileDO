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
	"slices"
	"strconv"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"filedo/statedir"
)

// TestRemoteCLIHelperProcess stands in for `ssh <alias> filedo mcp` when
// FILEDO_TEST_CLI_REMOTE_MODE is set. It returns immediately in normal runs.
func TestRemoteCLIHelperProcess(t *testing.T) {
	mode := os.Getenv("FILEDO_TEST_CLI_REMOTE_MODE")
	if mode == "" {
		return
	}
	counterFile := os.Getenv("FILEDO_TEST_CLI_COUNTER")
	attempt := 0
	if counterFile != "" {
		raw, _ := os.ReadFile(counterFile)
		attempt, _ = strconv.Atoi(strings.TrimSpace(string(raw)))
		attempt++
		_ = os.WriteFile(counterFile, []byte(strconv.Itoa(attempt)), 0o600)
	}
	callLogFile := os.Getenv("FILEDO_TEST_CLI_CALL_LOG")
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

	switch mode {
	case "unreachable":
		_, _ = os.Stderr.WriteString("ssh: connect to host box port 22: Connection refused\n")
		os.Exit(255)
	case "no_filedo":
		_, _ = os.Stderr.WriteString("'filedo' is not recognized as an internal or external command\n")
		os.Exit(1)
	case "no_mcp":
		_, _ = os.Stderr.WriteString("Unknown command mcp\n")
		os.Exit(1)
	case "online_after":
		need, _ := strconv.Atoi(os.Getenv("FILEDO_TEST_CLI_AFTER"))
		if attempt < need {
			_, _ = os.Stderr.WriteString("ssh: connect to host box port 22: Connection timed out\n")
			os.Exit(255)
		}
	case "absent_after":
		need, _ := strconv.Atoi(os.Getenv("FILEDO_TEST_CLI_AFTER"))
		if attempt >= need {
			_, _ = os.Stderr.WriteString("ssh: connect to host box port 22: Connection refused\n")
			os.Exit(255)
		}
	}

	ver := os.Getenv("FILEDO_TEST_CLI_VERSION")
	if ver == "" {
		ver = "2612271300"
	}
	toolsRaw := os.Getenv("FILEDO_TEST_CLI_TOOLS")
	if toolsRaw == "" {
		toolsRaw = "list,sizes,exists,file_info,read_text,find_text,read_archive,checksum,processes,wait,past"
	}
	var toolList []map[string]interface{}
	for _, name := range strings.Split(toolsRaw, ",") {
		name = strings.TrimSpace(name)
		if name != "" {
			toolList = append(toolList, map[string]interface{}{"name": name})
		}
	}
	exitOverride, _ := strconv.Atoi(os.Getenv("FILEDO_TEST_CLI_EXIT_CODE"))
	isErrorOverride := os.Getenv("FILEDO_TEST_CLI_IS_ERROR") == "1"
	verdictOverride := os.Getenv("FILEDO_TEST_CLI_VERDICT")
	messageOverride := os.Getenv("FILEDO_TEST_CLI_MESSAGE")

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
						"serverInfo":      map[string]interface{}{"name": "filedo", "version": ver},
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
				if mode == "absent_after" {
					need, _ := strconv.Atoi(os.Getenv("FILEDO_TEST_CLI_AFTER"))
					nextAttempt := attempt + 1
					if counterFile != "" {
						_ = os.WriteFile(counterFile, []byte(strconv.Itoa(nextAttempt)), 0o600)
					}
					attempt = nextAttempt
					if attempt >= need {
						_, _ = os.Stderr.WriteString("ssh: connect to host box port 22: Connection reset\n")
						os.Exit(255)
					}
				}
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

				verdict := "Done"
				status := "done"
				code := exitOverride
				isErr := isErrorOverride
				if verdictOverride != "" {
					verdict = verdictOverride
				}
				if code == 1 {
					status = "failed"
					if verdictOverride == "" {
						verdict = "Failed"
					}
				} else if code >= 2 {
					status = "unverified"
					if verdictOverride == "" {
						verdict = "Not proven"
					}
					isErr = true
				}
				msg := messageOverride
				if msg == "" {
					msg = "remote ok for " + p.Name
				}
				ans := fmt.Sprintf(
					`{"schemaVersion":1,"command":%q,"status":%q,"verdict":%q,"exitCode":%d,"message":%q,"elapsedMs":7,"data":{"tool":%q,"exactInt":9007199254740993,"args":%s}}`,
					p.Name, status, verdict, code, msg, p.Name, argsText,
				)
				writeResp(map[string]interface{}{
					"jsonrpc": "2.0",
					"id":      req.ID,
					"result": map[string]interface{}{
						"content":           []map[string]interface{}{{"type": "text", "text": "The answer is in structuredContent."}},
						"structuredContent": json.RawMessage(ans),
						"isError":           isErr,
					},
				})
			}
		}
		if rerr != nil {
			if rerr.Error() == "EOF" {
				os.Exit(0)
			}
			fmt.Fprintf(os.Stderr, "helper stdin error: %v\n", rerr)
			os.Exit(3)
		}
	}
}

type remoteCLICallRecord struct {
	Tool      string                 `json:"tool"`
	Arguments map[string]interface{} `json:"arguments"`
}

func setupRemoteCLITestEnv(t *testing.T, hostsJSON string, env map[string]string, verProbe string) (launchCount *atomic.Int32, callLog string) {
	t.Helper()
	stateDir := t.TempDir()
	t.Setenv(statedir.EnvOverride, stateDir)
	if err := os.WriteFile(filepath.Join(stateDir, "cli-settings.json"), []byte(hostsJSON), 0o600); err != nil {
		t.Fatalf("write cli-settings.json: %v", err)
	}
	callLog = filepath.Join(t.TempDir(), "calls.jsonl")
	counterFile := filepath.Join(t.TempDir(), "counter.txt")
	var launches atomic.Int32

	oldFactory := remoteCLIClientFactory
	remoteCLIClientFactory = func() *remoteMCPPool {
		return newRemoteMCPPool(remoteMCPPoolOptions{
			IdleTimeout: -1,
			Launch: func(_ context.Context, host remoteHost) (*remoteMCPProcess, error) {
				launches.Add(1)
				cmd := exec.Command(os.Args[0], "-test.run=^TestRemoteCLIHelperProcess$")
				cmd.Env = append(os.Environ(),
					"FILEDO_TEST_CLI_REMOTE_MODE=ok",
					"FILEDO_TEST_CLI_CALL_LOG="+callLog,
					"FILEDO_TEST_CLI_COUNTER="+counterFile,
				)
				for k, v := range env {
					cmd.Env = append(cmd.Env, k+"="+v)
				}
				return startRemoteMCPCmd(cmd, nil, false)
			},
			VersionProbe: func(context.Context, remoteHost) string {
				return verProbe
			},
		})
	}
	t.Cleanup(func() { remoteCLIClientFactory = oldFactory })
	return &launches, callLog
}

func readRemoteCLICalls(t *testing.T, path string) []remoteCLICallRecord {
	t.Helper()
	raw, err := os.ReadFile(path)
	if err != nil {
		if os.IsNotExist(err) {
			return nil
		}
		t.Fatalf("read call log: %v", err)
	}
	var out []remoteCLICallRecord
	for _, line := range strings.Split(strings.TrimSpace(string(raw)), "\n") {
		if strings.TrimSpace(line) == "" {
			continue
		}
		var rec remoteCLICallRecord
		if err := json.Unmarshal([]byte(line), &rec); err != nil {
			t.Fatalf("parse call log line %q: %v", line, err)
		}
		out = append(out, rec)
	}
	return out
}

func runRemoteCLIDispatch(t *testing.T, asJSON bool, args ...string) (jsonOut string, stdoutText string, exitCode int) {
	t.Helper()
	savedJSON, savedMode, savedOut, savedQuiet := jsonOutputMode, machineOutputMode, jsonAnswerOut, quietMode
	savedIH := globalInterruptHandler
	savedPending := pendingRunModes
	savedHist := activeHistoryLogger
	origStdout := os.Stdout
	defer func() {
		jsonOutputMode, machineOutputMode, jsonAnswerOut, quietMode = savedJSON, savedMode, savedOut, savedQuiet
		globalInterruptHandler = savedIH
		pendingRunModes = savedPending
		activeHistoryLogger = savedHist
		os.Stdout = origStdout
		resetRunOutcome()
	}()

	resetRunOutcome()
	globalInterruptHandler = newInterruptHandlerNoSignals()
	pendingRunModes = RunModes{}
	quietMode = false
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
	hl := &HistoryLogger{}
	activeHistoryLogger = hl
	_ = dispatchLine(append(append([]string{}, args...), "nohist"), hl, false)
	finishRun()
	_ = w.Close()
	os.Stdout = origStdout
	var tbuf bytes.Buffer
	_, _ = tbuf.ReadFrom(r)
	_ = r.Close()
	return strings.TrimSpace(jbuf.String()), tbuf.String(), globalExitCode
}

const testRemoteHostsSettings = `{"hosts":[{"name":"Box1","ssh":"box1-ssh"},{"name":"Box2","ssh":"box2-ssh"}]}`

func TestRemoteCLI_ExtractHostFlags(t *testing.T) {
	filtered, opts, err := extractHostFlags([]string{"list", `D:\a`, "--host", "Box1"})
	if err != nil || !opts.Present || opts.Name != "Box1" || strings.Join(filtered, "|") != `list|D:\a` {
		t.Fatalf("space form: filtered=%v opts=%+v err=%v", filtered, opts, err)
	}
	filtered, opts, err = extractHostFlags([]string{"--host=Box2", "exists", "x"})
	if err != nil || !opts.Present || opts.Name != "Box2" || strings.Join(filtered, "|") != "exists|x" {
		t.Fatalf("eq form: filtered=%v opts=%+v err=%v", filtered, opts, err)
	}
	filtered, opts, err = extractHostFlags([]string{"list", "--", "--host", "literal"})
	if err != nil || opts.Present || strings.Join(filtered, "|") != "list|--|--host|literal" {
		t.Fatalf("after --: filtered=%v opts=%+v err=%v", filtered, opts, err)
	}
	for _, bad := range [][]string{
		{"list", "a", "--host"},
		{"list", "a", "--host="},
		{"list", "a", "--host", "p:secret"},
		{"list", "a", "--host", "Box1", "--host", "Box2"},
		{"list", "a", "--host", "bad\nname"},
	} {
		if _, _, err := extractHostFlags(bad); err == nil {
			t.Errorf("expected error for %v, got nil", bad)
		}
	}
}

func TestRemoteCLI_ReadCommandsForwardingAndAttribution(t *testing.T) {
	cases := []struct {
		name     string
		args     []string
		wantTool string
		checkArg func(t *testing.T, a map[string]interface{})
	}{
		{
			name:     "list",
			args:     []string{"list", `Z:\OnlyRemote\dir`, "--host", "box1", "--name", "*.go", "--depth", "2", "--dirs", "--summary-only"},
			wantTool: "list",
			checkArg: func(t *testing.T, a map[string]interface{}) {
				if a["path"] != `Z:\OnlyRemote\dir` || a["type"] != "dir" || a["summary-only"] != true || a["depth"] != float64(2) {
					t.Fatalf("unexpected list args: %+v", a)
				}
			},
		},
		{
			name:     "list_alias_dir",
			args:     []string{"dir", "rel/sub", "--host=Box1"},
			wantTool: "list",
			checkArg: func(t *testing.T, a map[string]interface{}) {
				if a["path"] != "rel/sub" {
					t.Fatalf("relative remote path was resolved locally: %+v", a)
				}
			},
		},
		{
			name:     "sizes",
			args:     []string{"sizes", `Z:\data`, "--host", "Box1", "--depth", "3", "--limit", "10"},
			wantTool: "sizes",
			checkArg: func(t *testing.T, a map[string]interface{}) {
				if a["path"] != `Z:\data` || a["depth"] != float64(3) || a["limit"] != float64(10) {
					t.Fatalf("unexpected sizes args: %+v", a)
				}
			},
		},
		{
			name:     "exists",
			args:     []string{"exists", `Z:\a`, `Z:\b`, "--resolve", "--host", "Box1"},
			wantTool: "exists",
			checkArg: func(t *testing.T, a map[string]interface{}) {
				if a["resolve"] != true || len(a["paths"].([]interface{})) != 2 {
					t.Fatalf("unexpected exists args: %+v", a)
				}
			},
		},
		{
			name:     "info_word_first",
			args:     []string{"info", `Z:\file.bin`, "--hash", "--only", "size,modTime", "--allow-missing", "--host", "Box1"},
			wantTool: "file_info",
			checkArg: func(t *testing.T, a map[string]interface{}) {
				if a["path"] != `Z:\file.bin` || a["hash"] != "sha256" || a["only"] != "size,modTime" || a["allow-missing"] != true {
					t.Fatalf("unexpected info args: %+v", a)
				}
			},
		},
		{
			name:     "info_target_first",
			args:     []string{`Z:\file.bin`, "info", "--text", "--host", "Box1"},
			wantTool: "file_info",
			checkArg: func(t *testing.T, a map[string]interface{}) {
				if a["path"] != `Z:\file.bin` || a["text"] != true {
					t.Fatalf("unexpected target-first info args: %+v", a)
				}
			},
		},
		{
			name:     "read_text_lines",
			args:     []string{"read-text", `Z:\notes.txt`, "--lines", "10-20", "--max-bytes", "4KB", "--if-exists", "--host", "Box1"},
			wantTool: "read_text",
			checkArg: func(t *testing.T, a map[string]interface{}) {
				files := a["files"].([]interface{})
				f0 := files[0].(map[string]interface{})
				if f0["path"] != `Z:\notes.txt` || f0["lines"] != "10-20" || a["max-bytes"] != "4KB" || a["if-exists"] != true {
					t.Fatalf("unexpected read_text args: %+v", a)
				}
			},
		},
		{
			name:     "read_text_from_dir",
			args:     []string{"read-text", "--from-dir", `Z:\logs`, "--name", "*.log", "--max-files", "5", "--host", "Box1"},
			wantTool: "read_text",
			checkArg: func(t *testing.T, a map[string]interface{}) {
				if len(a["from-dir"].([]interface{})) != 1 || a["max-files"] != float64(5) {
					t.Fatalf("unexpected read_text from-dir args: %+v", a)
				}
			},
		},
		{
			name:     "find_text",
			args:     []string{"find-text", `Z:\src`, "--pattern", "needle", "-i", "--context", "2", "--host", "Box1"},
			wantTool: "find_text",
			checkArg: func(t *testing.T, a map[string]interface{}) {
				if a["ignore-case"] != true || a["context"] != float64(2) {
					t.Fatalf("unexpected find_text args: %+v", a)
				}
			},
		},
		{
			name:     "archive_extract_text",
			args:     []string{"archive", "extract", `Z:\pkg.zip`, "--entry", "README.md", "--text", "--max-bytes", "8KB", "--host", "Box1"},
			wantTool: "read_archive",
			checkArg: func(t *testing.T, a map[string]interface{}) {
				if a["path"] != `Z:\pkg.zip` || a["max-bytes"] != "8KB" {
					t.Fatalf("unexpected read_archive args: %+v", a)
				}
			},
		},
		{
			name:     "archive_extract_base64",
			args:     []string{"archive", "extract", `Z:\pkg.zip`, "--entry", "icon.png", "--base64", "--host", "Box1"},
			wantTool: "read_archive",
			checkArg: func(t *testing.T, a map[string]interface{}) {
				if a["base64"] != true {
					t.Fatalf("expected base64=true: %+v", a)
				}
			},
		},
		{
			name:     "hash",
			args:     []string{"hash", `Z:\iso.bin`, "--md5", "--expect", "deadbeef", "--host", "Box1"},
			wantTool: "checksum",
			checkArg: func(t *testing.T, a map[string]interface{}) {
				if a["algo"] != "md5" || a["expect"] != "deadbeef" {
					t.Fatalf("unexpected hash args: %+v", a)
				}
			},
		},
		{
			name:     "query_processes",
			args:     []string{"query", "processes", "--name", "ssh.exe", "--pid", "42", "--details", "--host", "Box1"},
			wantTool: "processes",
			checkArg: func(t *testing.T, a map[string]interface{}) {
				if a["details"] != true || len(a["pid"].([]interface{})) != 1 {
					t.Fatalf("unexpected processes args: %+v", a)
				}
			},
		},
		{
			name:     "processes_alias",
			args:     []string{"processes", "--name", "pwsh.exe", "--host", "Box1"},
			wantTool: "processes",
			checkArg: func(t *testing.T, a map[string]interface{}) {
				if len(a["name"].([]interface{})) != 1 {
					t.Fatalf("unexpected processes alias args: %+v", a)
				}
			},
		},
		{
			name:     "query_past",
			args:     []string{"query", "past", "folders", "--path", `Z:\work`, "--last", "2h", "--limit", "5", "--host", "Box1"},
			wantTool: "past",
			checkArg: func(t *testing.T, a map[string]interface{}) {
				if a["topic"] != "folders" || a["path"] != `Z:\work` || a["last"] != "2h" || a["limit"] != float64(5) {
					t.Fatalf("unexpected past args: %+v", a)
				}
			},
		},
		{
			name:     "query_load_alias",
			args:     []string{"query", "load", "--last", "1h", "--host", "Box1"},
			wantTool: "past",
			checkArg: func(t *testing.T, a map[string]interface{}) {
				if a["topic"] != "load" || a["last"] != "1h" {
					t.Fatalf("unexpected query load alias args: %+v", a)
				}
			},
		},
		{
			name:     "wait_forward_path",
			args:     []string{"wait", `Z:\ready.flag`, "--exists", "--timeout", "10s", "--poll", "200ms", "--host", "Box1"},
			wantTool: "wait",
			checkArg: func(t *testing.T, a map[string]interface{}) {
				if a["path"] != `Z:\ready.flag` || a["exists"] != true || a["timeout"] != "10s" || a["poll"] != "200ms" {
					t.Fatalf("unexpected wait forward args: %+v", a)
				}
			},
		},
		{
			name:     "wait_forward_port",
			args:     []string{"wait", "--port", "127.0.0.1:8080", "--timeout", "5s", "--host", "Box1"},
			wantTool: "wait",
			checkArg: func(t *testing.T, a map[string]interface{}) {
				if a["port"] != "127.0.0.1:8080" || a["timeout"] != "5s" {
					t.Fatalf("unexpected wait port args: %+v", a)
				}
			},
		},
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			launches, callLog := setupRemoteCLITestEnv(t, testRemoteHostsSettings, nil, "")
			jsonLine, _, code := runRemoteCLIDispatch(t, true, tc.args...)
			if code != 0 {
				t.Fatalf("exit=%d json=%s", code, jsonLine)
			}
			if launches.Load() != 1 {
				t.Fatalf("expected 1 launch, got %d", launches.Load())
			}
			if !strings.Contains(jsonLine, `"exactInt":9007199254740993`) {
				t.Fatalf("lost int64 precision in JSON output: %s", jsonLine)
			}
			var top map[string]interface{}
			if err := json.Unmarshal([]byte(jsonLine), &top); err != nil {
				t.Fatalf("invalid JSON output %q: %v", jsonLine, err)
			}
			if top["host"] != "Box1" {
				t.Fatalf("expected host=Box1, got %v in %s", top["host"], jsonLine)
			}
			recs := readRemoteCLICalls(t, callLog)
			if len(recs) != 1 || recs[0].Tool != tc.wantTool {
				t.Fatalf("calls=%+v want tool=%s", recs, tc.wantTool)
			}
			tc.checkArg(t, recs[0].Arguments)
		})
	}

	// Verify human-readable output names the host.
	t.Run("human_output_names_host", func(t *testing.T) {
		setupRemoteCLITestEnv(t, testRemoteHostsSettings, nil, "")
		_, text, code := runRemoteCLIDispatch(t, false, "exists", `Z:\a`, "--host", "box1")
		if code != 0 {
			t.Fatalf("exit=%d text=%s", code, text)
		}
		if !strings.Contains(text, "Box1") {
			t.Fatalf("human output does not name host Box1:\n%s", text)
		}
	})
}

func TestRemoteCLI_PreservesRemoteExitCode(t *testing.T) {
	setupRemoteCLITestEnv(t, testRemoteHostsSettings, map[string]string{
		"FILEDO_TEST_CLI_EXIT_CODE": "1",
		"FILEDO_TEST_CLI_MESSAGE":   "checksum mismatch",
	}, "")
	jsonLine, _, code := runRemoteCLIDispatch(t, true, "hash", `Z:\file`, "--expect", "00", "--host", "Box1")
	if code != 1 {
		t.Fatalf("expected exit 1, got %d (json=%s)", code, jsonLine)
	}
	if !strings.Contains(jsonLine, `"host":"Box1"`) || !strings.Contains(jsonLine, `"exitCode":1`) {
		t.Fatalf("unexpected JSON: %s", jsonLine)
	}
}

func TestRemoteCLI_UnknownHostAndUnsupportedRefusals(t *testing.T) {
	launches, _ := setupRemoteCLITestEnv(t, testRemoteHostsSettings, nil, "")

	// Unknown host: exit 10 listing configured names, zero launches.
	jsonLine, _, code := runRemoteCLIDispatch(t, true, "exists", `Z:\a`, "--host", "NoSuchBox")
	if code != 10 {
		t.Fatalf("unknown host exit=%d want 10 json=%s", code, jsonLine)
	}
	if !strings.Contains(jsonLine, "Box1") || !strings.Contains(jsonLine, "Box2") || !strings.Contains(jsonLine, `"host":"NoSuchBox"`) {
		t.Fatalf("unknown host JSON missing names or host: %s", jsonLine)
	}

	refused := [][]string{
		{"wipe", `Z:\a`, "--host", "Box1"},
		{"fill", `Z:\a`, "--host", "Box1"},
		{"test", `Z:\a`, "--host", "Box1"},
		{"fdsec", "list", `Z:\a`, "--host", "Box1"},
		{"mkdir", `Z:\d`, "--host", "Box1"},
		{"query", "system", "--host", "Box1"},
		{"archive", "test", `Z:\a.zip`, "--host", "Box1"},
		{"help", "--host", "Box1"},
		{`Z:\a`, "wipe", "--host", "Box1"},
		{`Z:\a`, "short", "--host", "Box1"},
		{"hash", `Z:\a`, "--write", `Z:\out.sha`, "--host", "Box1"},
		{"find-text", `Z:\a`, "--pattern", "x", "--list-out", `Z:\hits.txt`, "--host", "Box1"},
		{"archive", "extract", `Z:\a.zip`, "to", `Z:\dir`, "--host", "Box1"},
		{"archive", "extract", `Z:\a.zip`, "--entry", "x", "--out", `Z:\x`, "--host", "Box1"},
		{"archive", "extract", `Z:\a.zip`, "--entry", "x", "--host", "Box1"},
		{"list", `Z:\a`, "--max-bytes", "10KB", "--host", "Box1"},
		{"exists", `Z:\a`, "--dry-run", "--host", "Box1"},
		{"exists", `Z:\a`, "--atomic", "--host", "Box1"},
		{"exists", `Z:\a`, "--resume", "--host", "Box1"},
		{"exists", `Z:\a`, "--receipt", filepath.Join(t.TempDir(), "r.json"), "--host", "Box1"},
	}
	for _, argv := range refused {
		j, _, c := runRemoteCLIDispatch(t, true, argv...)
		if c != 10 {
			t.Errorf("%v: exit=%d want 10 json=%s", argv, c, j)
		}
		if !strings.Contains(j, `"host":"Box1"`) {
			t.Errorf("%v: missing host attribution in %s", argv, j)
		}
	}
	if launches.Load() != 0 {
		t.Fatalf("refused commands launched %d child process(es)", launches.Load())
	}
}

func TestRemoteCLI_RemoteErrorsNeverFallbackLocally(t *testing.T) {
	localFile := filepath.Join(t.TempDir(), "local.txt")
	if err := os.WriteFile(localFile, []byte("LOCAL-CONTENT"), 0o600); err != nil {
		t.Fatalf("write local file: %v", err)
	}
	cases := []struct {
		name     string
		mode     string
		verProbe string
		wantCode int
		wantSub  string
	}{
		{"unreachable", "unreachable", "", 15, "Box1"},
		{"no_filedo", "no_filedo", "", 11, "not installed"},
		{"no_mcp", "no_mcp", "2610010000", 2, "2610010000"},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			setupRemoteCLITestEnv(t, testRemoteHostsSettings, map[string]string{
				"FILEDO_TEST_CLI_REMOTE_MODE": tc.mode,
			}, tc.verProbe)
			j, _, code := runRemoteCLIDispatch(t, true, "read-text", localFile, "--host", "Box1")
			if code != tc.wantCode {
				t.Fatalf("exit=%d want %d json=%s", code, tc.wantCode, j)
			}
			if strings.Contains(j, "LOCAL-CONTENT") {
				t.Fatalf("fell back locally: %s", j)
			}
			if !strings.Contains(j, tc.wantSub) || !strings.Contains(j, `"host":"Box1"`) {
				t.Fatalf("missing %q or host in %s", tc.wantSub, j)
			}
		})
	}
}

func TestRemoteCLI_LocalBehaviorUnchangedWithoutHost(t *testing.T) {
	localFile := filepath.Join(t.TempDir(), "present.txt")
	if err := os.WriteFile(localFile, []byte("ok"), 0o600); err != nil {
		t.Fatalf("write: %v", err)
	}
	j, _, code := runRemoteCLIDispatch(t, true, "exists", localFile)
	if code != 0 {
		t.Fatalf("local exists exit=%d json=%s", code, j)
	}
	if strings.Contains(j, `"host"`) {
		t.Fatalf("local exists unexpectedly included host key: %s", j)
	}
	if !argsTargetQueryPorts([]string{"query", "ports", "--free", "--host", "127.0.0.1"}) {
		t.Fatalf("query ports --free --host must not be intercepted")
	}
	if argsTargetQueryPorts([]string{"--host", "Box1", "query", "ports", "--free"}) {
		t.Fatalf("leading --host before query ports must be intercepted")
	}
	if argsTargetQueryPorts([]string{"query", "processes", "--host", "Box1"}) {
		t.Fatalf("query processes --host must be intercepted")
	}
}

func TestRemoteCLI_WaitOnlineRecoveryAndAbsent(t *testing.T) {
	t.Run("online_after_two_failures", func(t *testing.T) {
		setupRemoteCLITestEnv(t, testRemoteHostsSettings, map[string]string{
			"FILEDO_TEST_CLI_REMOTE_MODE": "online_after",
			"FILEDO_TEST_CLI_AFTER":       "3",
			"FILEDO_TEST_CLI_VERSION":     "2612271430",
		}, "")
		j, _, code := runRemoteCLIDispatch(t, true, "wait", "--host", "Box1", "--timeout", "10s", "--poll", "10ms")
		if code != 0 {
			t.Fatalf("exit=%d json=%s", code, j)
		}
		var top struct {
			Host string                 `json:"host"`
			Data map[string]interface{} `json:"data"`
		}
		if err := json.Unmarshal([]byte(j), &top); err != nil {
			t.Fatalf("bad JSON: %v", err)
		}
		if top.Host != "Box1" || top.Data["condition"] != "host-online" || top.Data["satisfied"] != true ||
			top.Data["remoteVersion"] != "2612271430" || top.Data["attempts"] != float64(3) {
			t.Fatalf("unexpected wait online result: %s", j)
		}
	})

	t.Run("online_fails_fast_on_no_mcp", func(t *testing.T) {
		launches, _ := setupRemoteCLITestEnv(t, testRemoteHostsSettings, map[string]string{
			"FILEDO_TEST_CLI_REMOTE_MODE": "no_mcp",
		}, "2609010000")
		start := time.Now()
		j, _, code := runRemoteCLIDispatch(t, true, "wait", "--host", "Box1", "--timeout", "5s", "--poll", "10ms")
		if code != 2 || launches.Load() != 1 || time.Since(start) > 2*time.Second {
			t.Fatalf("expected fast fail exit 2 with 1 launch, got code=%d launches=%d elapsed=%v json=%s", code, launches.Load(), time.Since(start), j)
		}
		if !strings.Contains(j, "2609010000") || !strings.Contains(j, `"host":"Box1"`) {
			t.Fatalf("unexpected JSON: %s", j)
		}
	})

	t.Run("online_timeout", func(t *testing.T) {
		setupRemoteCLITestEnv(t, testRemoteHostsSettings, map[string]string{
			"FILEDO_TEST_CLI_REMOTE_MODE": "unreachable",
		}, "")
		j, _, code := runRemoteCLIDispatch(t, true, "wait", "--host", "Box1", "--timeout", "80ms", "--poll", "15ms")
		if code != 2 {
			t.Fatalf("expected exit 2, got %d json=%s", code, j)
		}
		if !strings.Contains(j, `"reason":"timeout"`) || !strings.Contains(j, `"host":"Box1"`) {
			t.Fatalf("unexpected timeout JSON: %s", j)
		}
	})

	t.Run("absent_after_online_probes", func(t *testing.T) {
		setupRemoteCLITestEnv(t, testRemoteHostsSettings, map[string]string{
			"FILEDO_TEST_CLI_REMOTE_MODE": "absent_after",
			"FILEDO_TEST_CLI_AFTER":       "3",
			"FILEDO_TEST_CLI_VERSION":     "2612271430",
		}, "")
		j, _, code := runRemoteCLIDispatch(t, true, "wait", "--host", "Box1", "--absent", "--timeout", "10s", "--poll", "10ms")
		if code != 0 {
			t.Fatalf("exit=%d json=%s", code, j)
		}
		var top struct {
			Host string                 `json:"host"`
			Data map[string]interface{} `json:"data"`
		}
		if err := json.Unmarshal([]byte(j), &top); err != nil {
			t.Fatalf("bad JSON: %v", err)
		}
		if top.Host != "Box1" || top.Data["condition"] != "host-absent" || top.Data["satisfied"] != true ||
			top.Data["attempts"] != float64(3) || top.Data["remoteVersion"] != "2612271430" {
			t.Fatalf("unexpected wait absent result: %s", j)
		}
	})

	t.Run("absent_timeout_when_staying_online", func(t *testing.T) {
		setupRemoteCLITestEnv(t, testRemoteHostsSettings, nil, "")
		j, _, code := runRemoteCLIDispatch(t, true, "wait", "--host", "Box1", "--absent", "--timeout", "80ms", "--poll", "15ms")
		if code != 2 || !strings.Contains(j, `"reason":"timeout"`) || !strings.Contains(j, `"host":"Box1"`) {
			t.Fatalf("expected timeout exit 2, got code=%d json=%s", code, j)
		}
	})

	t.Run("wait_unknown_host_no_launch", func(t *testing.T) {
		launches, _ := setupRemoteCLITestEnv(t, testRemoteHostsSettings, nil, "")
		j, _, code := runRemoteCLIDispatch(t, true, "wait", "--host", "Ghost", "--timeout", "5s")
		if code != 10 || launches.Load() != 0 || !strings.Contains(j, "Box1") {
			t.Fatalf("expected exit 10 with 0 launches listing Box1, got code=%d launches=%d json=%s", code, launches.Load(), j)
		}
	})
}

func TestRemoteCLI_FindTextTypeAndGitignoreAndListGitignore(t *testing.T) {
	ftArgs, _, err := remoteBuildFindTextArgs("find-text", "Box1", []string{"src", "--pattern", "x", "-t", "go", "--file-type", "ts", "-file-type", "md", "-type", "yaml", "--gitignore"})
	if err != nil {
		t.Fatalf("remoteBuildFindTextArgs: %v", err)
	}
	if string(ftArgs["type"]) != `["go","ts","md","yaml"]` {
		t.Fatalf("type = %s, want [\"go\",\"ts\",\"md\",\"yaml\"]", ftArgs["type"])
	}
	if string(ftArgs["gitignore"]) != "true" {
		t.Fatalf("gitignore = %s, want true", ftArgs["gitignore"])
	}

	ftArgsOff, _, err := remoteBuildFindTextArgs("find-text", "Box1", []string{"src", "--pattern", "x", "-gitignore=false"})
	if err != nil {
		t.Fatalf("remoteBuildFindTextArgs off: %v", err)
	}
	if string(ftArgsOff["gitignore"]) != "false" {
		t.Fatalf("gitignore off = %s, want false", ftArgsOff["gitignore"])
	}

	listArgs, _, err := remoteBuildListArgs("list", "Box1", []string{"src", "--gitignore"})
	if err != nil {
		t.Fatalf("remoteBuildListArgs: %v", err)
	}
	if string(listArgs["gitignore"]) != "true" {
		t.Fatalf("list gitignore = %s, want true", listArgs["gitignore"])
	}

	listArgsOff, _, err := remoteBuildListArgs("list", "Box1", []string{"src", "-gitignore=false"})
	if err != nil {
		t.Fatalf("remoteBuildListArgs off: %v", err)
	}
	if string(listArgsOff["gitignore"]) != "false" {
		t.Fatalf("list gitignore off = %s, want false", listArgsOff["gitignore"])
	}
}

// The other computer may run an older FileDO, so a path glob goes there spelled
// out, and a malformed one goes nowhere.
func TestRemoteCLI_PathGlobsAreSpelledOut(t *testing.T) {
	type build func(command, host string, args []string) (map[string]json.RawMessage, bool, error)
	for _, c := range []struct {
		command string
		build   build
		args    []string
		flags   []string
	}{
		{"list", remoteBuildListArgs, []string{"src"}, []string{"--name", "--glob", "-glob"}},
		{"find-text", remoteBuildFindTextArgs, []string{"src", "--pattern", "x"}, []string{"--name", "--glob", "-glob"}},
		{"read-text", remoteBuildReadTextArgs, []string{"--from-dir", "src"}, []string{"--name"}},
	} {
		for _, flag := range c.flags {
			for pattern, want := range map[string]string{
				"*.Go":              `["*.Go"]`,
				"src/**/*.{ts,tsx}": `["src/*.ts","src/*.tsx"]`,
				"src/**/a.ts":       `["src/a.ts","src/*/a.ts"]`,
			} {
				out, _, err := c.build(c.command, "Box1", append(slices.Clone(c.args), flag, pattern))
				if err != nil || string(out["name"]) != want {
					t.Errorf("%s %s %s: name = %s (%v), want %s", c.command, flag, pattern, out["name"], err, want)
				}
			}
			if _, _, err := c.build(c.command, "Box1", append(slices.Clone(c.args), flag, "{a,b")); failureExitCode(err) != 10 {
				t.Errorf("%s %s takes an unclosed brace: %v", c.command, flag, err)
			}
		}
	}
	for _, tool := range []string{"list", "find_text", "read_text", "processes"} {
		a := map[string]json.RawMessage{"name": json.RawMessage(`["*.Go","**/{a,b}.ts"]`)}
		want := `["*.Go","a.ts","b.ts"]`
		if tool == "processes" {
			want = `["*.Go","**/{a,b}.ts"]`
		}
		if err := mcpForwardNameGlobs(tool, a); err != nil || string(a["name"]) != want {
			t.Errorf("%s: name = %s (%v), want %s", tool, a["name"], err, want)
		}
	}
	if err := mcpForwardNameGlobs("list", map[string]json.RawMessage{"name": json.RawMessage(`["{a"]`)}); failureExitCode(err) != 10 {
		t.Errorf("an unclosed brace goes to the other computer: %v", err)
	}
}
