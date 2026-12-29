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
	"strconv"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"golang.org/x/sys/windows"

	"filedo/statedir"
)

// TestRemoteMCPHelperProcess acts as a local stand-in for `ssh <alias> filedo mcp`
// when FILEDO_TEST_REMOTE_MODE is set. It returns immediately in normal test runs.
func TestRemoteMCPHelperProcess(t *testing.T) {
	mode := os.Getenv("FILEDO_TEST_REMOTE_MODE")
	if mode == "" {
		return
	}
	logFile := os.Getenv("FILEDO_TEST_REMOTE_LOG")
	logLine := func(s string) {
		if logFile == "" {
			return
		}
		f, err := os.OpenFile(logFile, os.O_CREATE|os.O_APPEND|os.O_WRONLY, 0o600)
		if err != nil {
			return
		}
		_, _ = f.WriteString(s + "\n")
		_ = f.Close()
	}
	logLine(fmt.Sprintf("PID=%d MODE=%s", os.Getpid(), mode))

	switch mode {
	case "sleep_forever":
		time.Sleep(60 * time.Second)
		os.Exit(0)
	case "ssh_unreachable":
		_, _ = os.Stderr.WriteString("ssh: connect to host box port 22: Permission denied (publickey).\n")
		os.Exit(255)
	case "no_filedo_win":
		_, _ = os.Stderr.WriteString("'filedo' is not recognized as an internal or external command, operable program or batch file.\n")
		os.Exit(1)
	case "no_filedo_posix":
		_, _ = os.Stderr.WriteString("sh: 1: filedo: command not found\n")
		os.Exit(127)
	case "no_mcp_stderr":
		_, _ = os.Stderr.WriteString("Unknown command mcp\n")
		os.Exit(1)
	case "no_mcp_stdout":
		_, _ = os.Stdout.WriteString("Unknown command mcp\n")
		os.Exit(1)
	}

	versionStr := os.Getenv("FILEDO_TEST_REMOTE_VERSION")
	if versionStr == "" {
		versionStr = "2612271200"
	}
	advertiseAnswerOnce := os.Getenv("FILEDO_TEST_REMOTE_NO_ANSWER_ONCE") != "1"
	barrierDir := os.Getenv("FILEDO_TEST_REMOTE_BARRIER")
	hostTag := os.Getenv("FILEDO_TEST_REMOTE_HOST_TAG")
	dropOnCall := os.Getenv("FILEDO_TEST_REMOTE_DROP_ON_CALL") == "1"
	isErrorCall := os.Getenv("FILEDO_TEST_REMOTE_IS_ERROR") == "1"
	slowMs, _ := strconv.Atoi(os.Getenv("FILEDO_TEST_REMOTE_SLOW_MS"))
	toolsRaw := os.Getenv("FILEDO_TEST_REMOTE_TOOLS")
	if toolsRaw == "" {
		toolsRaw = "exists,list"
	}
	toolList := []map[string]interface{}{}
	for _, name := range strings.Split(toolsRaw, ",") {
		name = strings.TrimSpace(name)
		if name != "" {
			toolList = append(toolList, map[string]interface{}{"name": name})
		}
	}

	writeMsg := func(v interface{}) {
		b, _ := json.Marshal(v)
		_, _ = os.Stdout.Write(append(b, '\n'))
	}

	reader := bufio.NewReader(os.Stdin)
	for {
		line, err := reader.ReadBytes('\n')
		line = []byte(strings.TrimSpace(string(line)))
		if len(line) > 0 {
			var req struct {
				JSONRPC string          `json:"jsonrpc"`
				ID      json.RawMessage `json:"id"`
				Method  string          `json:"method"`
				Params  struct {
					Name      string                     `json:"name"`
					Arguments map[string]json.RawMessage `json:"arguments"`
					RequestID json.RawMessage            `json:"requestId"`
					Meta      map[string]json.RawMessage `json:"_meta"`
				} `json:"params"`
			}
			if json.Unmarshal(line, &req) != nil {
				continue
			}
			logLine("METHOD=" + req.Method)
			switch req.Method {
			case "initialize":
				caps := map[string]interface{}{"tools": map[string]interface{}{}}
				if advertiseAnswerOnce {
					caps["experimental"] = map[string]interface{}{mcpMetaAnswerOnce: map[string]interface{}{}}
				}
				writeMsg(map[string]interface{}{
					"jsonrpc": "2.0",
					"id":      req.ID,
					"result": map[string]interface{}{
						"protocolVersion": remoteMCPHandshakeVersion,
						"capabilities":    caps,
						"serverInfo":      map[string]interface{}{"name": "filedo", "version": versionStr},
					},
				})
			case "notifications/initialized":
				// no answer
			case "notifications/cancelled":
				logLine("CANCELLED=" + strings.TrimSpace(string(req.Params.RequestID)))
			case "ping":
				writeMsg(map[string]interface{}{"jsonrpc": "2.0", "id": req.ID, "result": map[string]interface{}{}})
			case "tools/list":
				writeMsg(map[string]interface{}{
					"jsonrpc": "2.0",
					"id":      req.ID,
					"result":  map[string]interface{}{"tools": toolList},
				})
			case "tools/call":
				if dropOnCall {
					logLine("DROPPING")
					os.Exit(99)
				}
				if rawOnce, ok := req.Params.Meta[mcpMetaAnswerOnce]; ok {
					logLine("ANSWER_ONCE=" + strings.TrimSpace(string(rawOnce)))
				} else {
					logLine("ANSWER_ONCE=absent")
				}
				if barrierDir != "" && hostTag != "" {
					_ = os.WriteFile(filepath.Join(barrierDir, hostTag+".entered"), []byte("1"), 0o600)
					deadline := time.Now().Add(5 * time.Second)
					for time.Now().Before(deadline) {
						entries, _ := os.ReadDir(barrierDir)
						if len(entries) >= 2 {
							break
						}
						time.Sleep(10 * time.Millisecond)
					}
				}
				if slowMs > 0 {
					time.Sleep(time.Duration(slowMs) * time.Millisecond)
				}
				if isErrorCall {
					writeMsg(map[string]interface{}{
						"jsonrpc": "2.0",
						"id":      req.ID,
						"result": map[string]interface{}{
							"content":           []map[string]interface{}{{"type": "text", "text": "target does not exist"}},
							"structuredContent": map[string]interface{}{"command": req.Params.Name, "exitCode": 10},
							"isError":           true,
						},
					})
					continue
				}
				if req.Params.Name == "unknown_on_server" {
					writeMsg(map[string]interface{}{
						"jsonrpc": "2.0",
						"id":      req.ID,
						"error":   mcpError{Code: mcpInvalidParams, Message: "Unknown tool: unknown_on_server"},
					})
					continue
				}
				payload := map[string]interface{}{
					"command":  req.Params.Name,
					"exitCode": 0,
					"data":     map[string]interface{}{"pid": os.Getpid(), "tag": hostTag, "large": int64(9007199254740993)},
				}
				payloadBytes, _ := json.Marshal(payload)
				textVal := string(payloadBytes)
				if advertiseAnswerOnce && string(req.Params.Meta[mcpMetaAnswerOnce]) == "true" {
					textVal = mcpAnswerOnceText
				}
				writeMsg(map[string]interface{}{
					"jsonrpc": "2.0",
					"id":      req.ID,
					"result": map[string]interface{}{
						"content":           []map[string]interface{}{{"type": "text", "text": textVal}},
						"structuredContent": json.RawMessage(payloadBytes),
						"isError":           false,
					},
				})
			}
		}
		if err != nil {
			if errors.Is(err, io.EOF) {
				os.Exit(0)
			}
			os.Exit(1)
		}
	}
}

func startHelperProcess(envPairs ...string) (*remoteMCPProcess, error) {
	cmd := exec.Command(os.Args[0], "-test.run=^TestRemoteMCPHelperProcess$")
	cmd.Env = append(os.Environ(), envPairs...)
	return startRemoteMCPCmd(cmd, nil, false)
}

func readLogLines(t *testing.T, path string) []string {
	t.Helper()
	data, err := os.ReadFile(path)
	if err != nil {
		if errors.Is(err, os.ErrNotExist) {
			return nil
		}
		t.Fatal(err)
	}
	var out []string
	for _, line := range strings.Split(string(data), "\n") {
		line = strings.TrimSpace(line)
		if line != "" {
			out = append(out, line)
		}
	}
	return out
}

func countPrefix(lines []string, prefix string) int {
	n := 0
	for _, l := range lines {
		if strings.HasPrefix(l, prefix) {
			n++
		}
	}
	return n
}

func waitForProcessExit(pid int, timeout time.Duration) bool {
	h, err := windows.OpenProcess(windows.SYNCHRONIZE, false, uint32(pid))
	if err != nil {
		return true
	}
	defer windows.CloseHandle(h)
	s, err := windows.WaitForSingleObject(h, uint32(timeout/time.Millisecond))
	return err == nil && s == windows.WAIT_OBJECT_0
}

func writePoolHosts(t *testing.T, hostsJSON string) {
	t.Helper()
	dir := t.TempDir()
	t.Setenv(statedir.EnvOverride, dir)
	if err := os.WriteFile(filepath.Join(dir, cliSettingsFileName), []byte(hostsJSON), 0o600); err != nil {
		t.Fatal(err)
	}
}

func TestRemoteMCPPool_SingleChildReusedAndAnswerOnce(t *testing.T) {
	writePoolHosts(t, `{"hosts":[{"name":"BoxA","ssh":"box-a-alias"}]}`)
	logPath := filepath.Join(t.TempDir(), "helper.log")
	var launches atomic.Int32
	pool := newRemoteMCPPool(remoteMCPPoolOptions{
		Launch: func(_ context.Context, _ remoteHost) (*remoteMCPProcess, error) {
			launches.Add(1)
			return startHelperProcess(
				"FILEDO_TEST_REMOTE_MODE=serve",
				"FILEDO_TEST_REMOTE_LOG="+logPath,
				"FILEDO_TEST_REMOTE_VERSION=2612271500",
			)
		},
	})
	t.Cleanup(func() { _ = pool.Close() })

	ctx := context.Background()
	for _, name := range []string{"BoxA", "boxa", "BOXA"} {
		res, err := pool.callTool(ctx, name, "exists", map[string]json.RawMessage{"paths": json.RawMessage(`["C:\\temp"]`)}, true)
		if err != nil {
			t.Fatalf("callTool(%s) error: %v", name, err)
		}
		if res.Host != "BoxA" || res.Version != "2612271500" || !res.AnswerOnceUsed || res.IsError {
			t.Fatalf("unexpected result metadata: %+v", res)
		}
		var doc map[string]interface{}
		if err := json.Unmarshal(res.StructuredContent, &doc); err != nil {
			t.Fatal(err)
		}
		if doc["host"] != "BoxA" {
			t.Fatalf("structuredContent missing host attribution: %s", string(res.StructuredContent))
		}
		if !strings.Contains(string(res.StructuredContent), "9007199254740993") {
			t.Fatalf("tagRemoteJSONHost lost int64 precision: %s", string(res.StructuredContent))
		}
		if got := res.Content[0]["text"]; got != mcpAnswerOnceText {
			t.Fatalf("expected answerOnce text, got %q", got)
		}
	}

	probeRes, err := pool.probe(ctx, "boxa")
	if err != nil {
		t.Fatalf("probe() error: %v", err)
	}
	if probeRes.Host != "BoxA" || probeRes.Version != "2612271500" || len(probeRes.Tools) != 2 {
		t.Fatalf("unexpected probe result: %+v", probeRes)
	}
	if got := launches.Load(); got != 1 {
		t.Fatalf("launches = %d, want 1", got)
	}
	lines := readLogLines(t, logPath)
	if countPrefix(lines, "METHOD=initialize") != 1 || countPrefix(lines, "METHOD=tools/list") != 1 {
		t.Fatalf("expected single initialize and tools/list, got %v", lines)
	}
	if countPrefix(lines, "ANSWER_ONCE=true") != 3 || countPrefix(lines, "METHOD=ping") != 1 {
		t.Fatalf("expected 3 answerOnce calls and 1 ping, got %v", lines)
	}
}

func TestRemoteMCPPool_NoAnswerOnceFallback(t *testing.T) {
	writePoolHosts(t, `{"hosts":[{"name":"OldBox","ssh":"old-alias"}]}`)
	logPath := filepath.Join(t.TempDir(), "helper.log")
	pool := newRemoteMCPPool(remoteMCPPoolOptions{
		Launch: func(_ context.Context, _ remoteHost) (*remoteMCPProcess, error) {
			return startHelperProcess(
				"FILEDO_TEST_REMOTE_MODE=serve",
				"FILEDO_TEST_REMOTE_LOG="+logPath,
				"FILEDO_TEST_REMOTE_NO_ANSWER_ONCE=1",
			)
		},
	})
	t.Cleanup(func() { _ = pool.Close() })

	res, err := pool.callTool(context.Background(), "OldBox", "list", nil, true)
	if err != nil {
		t.Fatalf("callTool() error: %v", err)
	}
	if res.AnswerOnceUsed {
		t.Fatal("AnswerOnceUsed = true when server did not advertise it")
	}
	var contentDoc map[string]interface{}
	if err := json.Unmarshal([]byte(res.Content[0]["text"].(string)), &contentDoc); err != nil {
		t.Fatal(err)
	}
	if contentDoc["host"] != "OldBox" {
		t.Fatalf("content JSON missing host attribution: %+v", contentDoc)
	}
	if countPrefix(readLogLines(t, logPath), "ANSWER_ONCE=absent") != 1 {
		t.Fatalf("expected ANSWER_ONCE=absent, got %v", readLogLines(t, logPath))
	}
}

func TestRemoteMCPPool_ParallelTwoHosts(t *testing.T) {
	writePoolHosts(t, `{"hosts":[{"name":"Alpha","ssh":"alpha-ssh"},{"name":"Beta","ssh":"beta-ssh"}]}`)
	barrierDir := t.TempDir()
	pool := newRemoteMCPPool(remoteMCPPoolOptions{
		Launch: func(_ context.Context, host remoteHost) (*remoteMCPProcess, error) {
			return startHelperProcess(
				"FILEDO_TEST_REMOTE_MODE=serve",
				"FILEDO_TEST_REMOTE_BARRIER="+barrierDir,
				"FILEDO_TEST_REMOTE_HOST_TAG="+host.Name,
			)
		},
	})
	t.Cleanup(func() { _ = pool.Close() })

	ctx, cancel := context.WithTimeout(context.Background(), 4*time.Second)
	defer cancel()
	var wg sync.WaitGroup
	errs := make(chan error, 2)
	for _, h := range []string{"Alpha", "Beta"} {
		wg.Add(1)
		go func(name string) {
			defer wg.Done()
			res, err := pool.callTool(ctx, name, "exists", nil, true)
			if err != nil {
				errs <- err
				return
			}
			var doc map[string]interface{}
			if err := json.Unmarshal(res.StructuredContent, &doc); err != nil {
				errs <- err
				return
			}
			if doc["host"] != name {
				errs <- fmt.Errorf("got host %v, want %s", doc["host"], name)
			}
		}(h)
	}
	wg.Wait()
	close(errs)
	for err := range errs {
		t.Fatal(err)
	}
}

func TestRemoteMCPPool_IdleTimeoutClosesChild(t *testing.T) {
	writePoolHosts(t, `{"hosts":[{"name":"IdleBox","ssh":"idle-alias"}]}`)
	var pidMu sync.Mutex
	var pids []int
	pool := newRemoteMCPPool(remoteMCPPoolOptions{
		IdleTimeout: 120 * time.Millisecond,
		CloseGrace:  500 * time.Millisecond,
		Launch: func(_ context.Context, _ remoteHost) (*remoteMCPProcess, error) {
			proc, err := startHelperProcess("FILEDO_TEST_REMOTE_MODE=serve")
			if err == nil {
				pidMu.Lock()
				pids = append(pids, proc.cmd.Process.Pid)
				pidMu.Unlock()
			}
			return proc, err
		},
	})
	t.Cleanup(func() { _ = pool.Close() })

	if _, err := pool.callTool(context.Background(), "IdleBox", "exists", nil, true); err != nil {
		t.Fatal(err)
	}
	pidMu.Lock()
	firstPID := pids[0]
	pidMu.Unlock()

	if !waitForProcessExit(firstPID, 2*time.Second) {
		t.Fatalf("idle child PID %d did not exit after idle timeout", firstPID)
	}
	if _, err := pool.callTool(context.Background(), "IdleBox", "exists", nil, true); err != nil {
		t.Fatal(err)
	}
	pidMu.Lock()
	defer pidMu.Unlock()
	if len(pids) != 2 || pids[1] == firstPID {
		t.Fatalf("expected new child after idle close, got pids %v", pids)
	}
}

func TestRemoteMCPPool_ReconnectOnceOnDropAndNoRetryWhenFalse(t *testing.T) {
	t.Run("retryOnDrop_true_recovers_once", func(t *testing.T) {
		writePoolHosts(t, `{"hosts":[{"name":"Flaky","ssh":"flaky-ssh"}]}`)
		var attempt atomic.Int32
		pool := newRemoteMCPPool(remoteMCPPoolOptions{
			Launch: func(_ context.Context, _ remoteHost) (*remoteMCPProcess, error) {
				n := attempt.Add(1)
				env := []string{"FILEDO_TEST_REMOTE_MODE=serve"}
				if n == 1 {
					env = append(env, "FILEDO_TEST_REMOTE_DROP_ON_CALL=1")
				}
				return startHelperProcess(env...)
			},
		})
		t.Cleanup(func() { _ = pool.Close() })

		res, err := pool.callTool(context.Background(), "Flaky", "exists", nil, true)
		if err != nil {
			t.Fatalf("expected single reconnect+retry to succeed, got %v", err)
		}
		if res.Host != "Flaky" || attempt.Load() != 2 {
			t.Fatalf("host=%q launches=%d, want Flaky / 2", res.Host, attempt.Load())
		}
	})

	t.Run("retryOnDrop_true_caps_at_two_attempts", func(t *testing.T) {
		writePoolHosts(t, `{"hosts":[{"name":"AlwaysDrop","ssh":"drop-ssh"}]}`)
		var attempt atomic.Int32
		pool := newRemoteMCPPool(remoteMCPPoolOptions{
			Launch: func(_ context.Context, _ remoteHost) (*remoteMCPProcess, error) {
				attempt.Add(1)
				return startHelperProcess("FILEDO_TEST_REMOTE_MODE=serve", "FILEDO_TEST_REMOTE_DROP_ON_CALL=1")
			},
		})
		t.Cleanup(func() { _ = pool.Close() })

		_, err := pool.callTool(context.Background(), "AlwaysDrop", "exists", nil, true)
		if err == nil {
			t.Fatal("expected error after double drop, got nil")
		}
		if attempt.Load() != 2 {
			t.Fatalf("launches = %d, want 2", attempt.Load())
		}
		if !isRemoteTransportDrop(err) || !strings.Contains(err.Error(), "AlwaysDrop") {
			t.Fatalf("unexpected double-drop error: %v", err)
		}
	})

	t.Run("retryOnDrop_false_never_retries", func(t *testing.T) {
		writePoolHosts(t, `{"hosts":[{"name":"WriteBox","ssh":"write-ssh"}]}`)
		logPath := filepath.Join(t.TempDir(), "write-drop.log")
		var attempt atomic.Int32
		var mu sync.Mutex
		var pids []int
		pool := newRemoteMCPPool(remoteMCPPoolOptions{
			Launch: func(_ context.Context, _ remoteHost) (*remoteMCPProcess, error) {
				n := attempt.Add(1)
				env := []string{
					"FILEDO_TEST_REMOTE_MODE=serve",
					"FILEDO_TEST_REMOTE_LOG=" + logPath,
				}
				if n == 1 {
					env = append(env, "FILEDO_TEST_REMOTE_DROP_ON_CALL=1")
				}
				proc, err := startHelperProcess(env...)
				if err == nil {
					mu.Lock()
					pids = append(pids, proc.cmd.Process.Pid)
					mu.Unlock()
				}
				return proc, err
			},
		})
		t.Cleanup(func() { _ = pool.Close() })

		_, err := pool.callTool(context.Background(), "WriteBox", "exists", nil, false)
		if err == nil {
			t.Fatal("expected transport drop error, got nil")
		}
		if attempt.Load() != 1 {
			t.Fatalf("retryOnDrop=false launched %d children, want 1", attempt.Load())
		}
		if got := countPrefix(readLogLines(t, logPath), "METHOD=tools/call"); got != 1 {
			t.Fatalf("retryOnDrop=false sent %d tools/call RPCs, want 1 (%v)", got, readLogLines(t, logPath))
		}
		if !isRemoteTransportDrop(err) || !strings.Contains(err.Error(), "WriteBox") ||
			!strings.Contains(err.Error(), "not retried") || !strings.Contains(err.Error(), "unknown") {
			t.Fatalf("unexpected no-retry error: %v", err)
		}
		mu.Lock()
		firstPID := pids[0]
		mu.Unlock()
		if !waitForProcessExit(firstPID, 2*time.Second) {
			t.Fatalf("dropped child PID %d was not closed", firstPID)
		}
		// A later call must dial a new session because the dead one was removed.
		if _, err := pool.callTool(context.Background(), "WriteBox", "exists", nil, true); err != nil {
			t.Fatalf("subsequent call after drop failed: %v", err)
		}
		mu.Lock()
		defer mu.Unlock()
		if len(pids) != 2 || pids[1] == firstPID {
			t.Fatalf("expected fresh child after dead session closed, got pids %v", pids)
		}
	})
}

func TestRemoteMCPPool_ErrorDiagnostics(t *testing.T) {
	t.Run("unknown_host_no_launch", func(t *testing.T) {
		writePoolHosts(t, `{"hosts":[{"name":"KnownA","ssh":"a"}]}`)
		launched := false
		pool := newRemoteMCPPool(remoteMCPPoolOptions{
			Launch: func(_ context.Context, _ remoteHost) (*remoteMCPProcess, error) {
				launched = true
				return nil, errors.New("must not launch")
			},
		})
		t.Cleanup(func() { _ = pool.Close() })

		_, err := pool.callTool(context.Background(), "Ghost", "exists", nil, true)
		if err == nil || launched {
			t.Fatalf("err=%v launched=%v, want error and no launch", err, launched)
		}
		if !strings.Contains(err.Error(), "Ghost") || !strings.Contains(err.Error(), "KnownA") {
			t.Fatalf("unexpected unknown-host error: %v", err)
		}
	})

	cases := []struct {
		name     string
		mode     string
		probeVer string
		wantKind remoteMCPErrorKind
		wants    []string
	}{
		{
			name:     "unreachable_ssh",
			mode:     "ssh_unreachable",
			wantKind: remoteErrUnreachable,
			wants:    []string{"DiagBox", "diag-ssh", "Permission denied (publickey)", "key sign-in"},
		},
		{
			name:     "no_filedo_win",
			mode:     "no_filedo_win",
			wantKind: remoteErrNoFileDO,
			wants:    []string{"DiagBox", "diag-ssh", "not installed or not on PATH"},
		},
		{
			name:     "no_filedo_posix",
			mode:     "no_filedo_posix",
			wantKind: remoteErrNoFileDO,
			wants:    []string{"DiagBox", "diag-ssh", "not installed or not on PATH"},
		},
		{
			name:     "no_mcp_stderr_with_version",
			mode:     "no_mcp_stderr",
			probeVer: "2610010000",
			wantKind: remoteErrNoMCP,
			wants:    []string{"DiagBox", "diag-ssh", "2610010000", "Update FileDO"},
		},
		{
			name:     "no_mcp_stdout_no_version",
			mode:     "no_mcp_stdout",
			wantKind: remoteErrNoMCP,
			wants:    []string{"DiagBox", "diag-ssh", "does not support", "Update FileDO"},
		},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			writePoolHosts(t, `{"hosts":[{"name":"DiagBox","ssh":"diag-ssh"}]}`)
			var probe func(context.Context, remoteHost) string
			if tc.probeVer != "" {
				ver := tc.probeVer
				probe = func(context.Context, remoteHost) string { return ver }
			}
			pool := newRemoteMCPPool(remoteMCPPoolOptions{
				Launch: func(_ context.Context, _ remoteHost) (*remoteMCPProcess, error) {
					return startHelperProcess("FILEDO_TEST_REMOTE_MODE=" + tc.mode)
				},
				VersionProbe: probe,
			})
			t.Cleanup(func() { _ = pool.Close() })

			_, err := pool.callTool(context.Background(), "DiagBox", "exists", nil, true)
			if err == nil {
				t.Fatal("expected error, got nil")
			}
			var re *remoteMCPError
			if !errors.As(err, &re) || re.Kind != tc.wantKind {
				t.Fatalf("got %T (%v), want kind %s", err, err, tc.wantKind)
			}
			for _, w := range tc.wants {
				if !strings.Contains(err.Error(), w) {
					t.Errorf("error %q missing %q", err.Error(), w)
				}
			}
		})
	}

	t.Run("missing_function_cached_and_server_error", func(t *testing.T) {
		writePoolHosts(t, `{"hosts":[{"name":"OldMcp","ssh":"old-mcp"}]}`)
		pool := newRemoteMCPPool(remoteMCPPoolOptions{
			Launch: func(_ context.Context, _ remoteHost) (*remoteMCPProcess, error) {
				return startHelperProcess(
					"FILEDO_TEST_REMOTE_MODE=serve",
					"FILEDO_TEST_REMOTE_VERSION=2611110900",
					"FILEDO_TEST_REMOTE_TOOLS=exists,unknown_on_server",
				)
			},
		})
		t.Cleanup(func() { _ = pool.Close() })

		_, err := pool.callTool(context.Background(), "OldMcp", "future_fn", nil, true)
		var re *remoteMCPError
		if !errors.As(err, &re) || re.Kind != remoteErrNoTool {
			t.Fatalf("got %v, want remoteErrNoTool", err)
		}
		for _, w := range []string{"OldMcp", "2611110900", "future_fn", "Update FileDO"} {
			if !strings.Contains(err.Error(), w) {
				t.Errorf("error %q missing %q", err.Error(), w)
			}
		}

		// Also cover server-side -32602 "Unknown tool".
		_, err = pool.callTool(context.Background(), "OldMcp", "unknown_on_server", nil, true)
		re = nil
		if !errors.As(err, &re) || re.Kind != remoteErrNoTool {
			t.Fatalf("server unknown tool got %v, want remoteErrNoTool", err)
		}
	})

	t.Run("remote_isError_carries_host", func(t *testing.T) {
		writePoolHosts(t, `{"hosts":[{"name":"ErrBox","ssh":"err-ssh"}]}`)
		pool := newRemoteMCPPool(remoteMCPPoolOptions{
			Launch: func(_ context.Context, _ remoteHost) (*remoteMCPProcess, error) {
				return startHelperProcess("FILEDO_TEST_REMOTE_MODE=serve", "FILEDO_TEST_REMOTE_IS_ERROR=1")
			},
		})
		t.Cleanup(func() { _ = pool.Close() })

		res, err := pool.callTool(context.Background(), "ErrBox", "exists", nil, true)
		if err != nil {
			t.Fatalf("unexpected transport error: %v", err)
		}
		if !res.IsError {
			t.Fatal("expected IsError=true")
		}
		var doc map[string]interface{}
		if err := json.Unmarshal(res.StructuredContent, &doc); err != nil {
			t.Fatal(err)
		}
		if doc["host"] != "ErrBox" {
			t.Fatalf("structuredContent missing host: %s", string(res.StructuredContent))
		}
		if !strings.Contains(res.Content[0]["text"].(string), "ErrBox") {
			t.Fatalf("error text missing host name: %q", res.Content[0]["text"])
		}
	})
}

func TestRemoteMCPPool_CancellationForwardsNotification(t *testing.T) {
	writePoolHosts(t, `{"hosts":[{"name":"SlowBox","ssh":"slow-ssh"}]}`)
	logPath := filepath.Join(t.TempDir(), "cancel.log")
	pool := newRemoteMCPPool(remoteMCPPoolOptions{
		Launch: func(_ context.Context, _ remoteHost) (*remoteMCPProcess, error) {
			return startHelperProcess(
				"FILEDO_TEST_REMOTE_MODE=serve",
				"FILEDO_TEST_REMOTE_LOG="+logPath,
				"FILEDO_TEST_REMOTE_SLOW_MS=400",
			)
		},
	})
	t.Cleanup(func() { _ = pool.Close() })

	// Warm handshake first so cancel lands during tools/call.
	if _, err := pool.probe(context.Background(), "SlowBox"); err != nil {
		t.Fatal(err)
	}
	ctx, cancel := context.WithCancel(context.Background())
	done := make(chan error, 1)
	go func() {
		_, err := pool.callTool(ctx, "SlowBox", "exists", nil, true)
		done <- err
	}()
	deadline := time.Now().Add(2 * time.Second)
	for time.Now().Before(deadline) {
		if countPrefix(readLogLines(t, logPath), "METHOD=tools/call") > 0 {
			break
		}
		time.Sleep(5 * time.Millisecond)
	}
	cancel()
	select {
	case err := <-done:
		if !errors.Is(err, context.Canceled) {
			t.Fatalf("got %v, want context.Canceled", err)
		}
	case <-time.After(2 * time.Second):
		t.Fatal("callTool did not return promptly after cancel")
	}

	deadline = time.Now().Add(2 * time.Second)
	for time.Now().Before(deadline) {
		if countPrefix(readLogLines(t, logPath), "CANCELLED=") > 0 {
			return
		}
		time.Sleep(10 * time.Millisecond)
	}
	t.Fatalf("helper never received notifications/cancelled: %v", readLogLines(t, logPath))
}

func TestRemoteMCPPool_CloseShutsDownAllChildren(t *testing.T) {
	writePoolHosts(t, `{"hosts":[{"name":"One","ssh":"one"},{"name":"Two","ssh":"two"}]}`)
	var mu sync.Mutex
	var pids []int
	pool := newRemoteMCPPool(remoteMCPPoolOptions{
		Launch: func(_ context.Context, _ remoteHost) (*remoteMCPProcess, error) {
			proc, err := startHelperProcess("FILEDO_TEST_REMOTE_MODE=serve")
			if err == nil {
				mu.Lock()
				pids = append(pids, proc.cmd.Process.Pid)
				mu.Unlock()
			}
			return proc, err
		},
	})
	for _, h := range []string{"One", "Two"} {
		if _, err := pool.callTool(context.Background(), h, "exists", nil, true); err != nil {
			t.Fatal(err)
		}
	}
	if err := pool.Close(); err != nil {
		t.Fatal(err)
	}
	for _, pid := range pids {
		if !waitForProcessExit(pid, 2*time.Second) {
			t.Errorf("child PID %d still alive after pool.Close()", pid)
		}
	}
	if _, err := pool.callTool(context.Background(), "One", "exists", nil, true); err == nil {
		t.Fatal("expected error calling closed pool")
	}
}

func TestRemoteMCPPool_SSHCommandArgs(t *testing.T) {
	args, err := sshCommandArgs(remoteHost{Name: "Box", SSH: "alias-1"})
	if err != nil {
		t.Fatal(err)
	}
	want := []string{"-T", "-o", "BatchMode=yes", "--", "alias-1", "filedo", "mcp"}
	if strings.Join(args, "\x00") != strings.Join(want, "\x00") {
		t.Fatalf("sshCommandArgs = %q, want %q", args, want)
	}
	if _, err := sshCommandArgs(remoteHost{Name: "Bad", SSH: "-oProxyCommand=calc"}); err == nil {
		t.Fatal("expected option-injection ssh target to be refused")
	}
}

func TestRemoteMCPPool_JobObjectKillsChildOnClose(t *testing.T) {
	job, err := newRemoteJobObject()
	if err != nil {
		t.Fatal(err)
	}
	cmd := exec.Command(os.Args[0], "-test.run=^TestRemoteMCPHelperProcess$")
	cmd.Env = append(os.Environ(), "FILEDO_TEST_REMOTE_MODE=sleep_forever")
	proc, err := startRemoteMCPCmd(cmd, job, true)
	if err != nil {
		_ = job.close()
		t.Fatal(err)
	}
	pid := proc.cmd.Process.Pid
	if err := job.close(); err != nil {
		t.Fatal(err)
	}
	if !waitForProcessExit(pid, 2*time.Second) {
		_ = proc.cmd.Process.Kill()
		t.Fatalf("child PID %d survived job.close()", pid)
	}
	_ = proc.stdin.Close()
	_ = proc.stdout.Close()
	proc.onStdoutDone()
	select {
	case <-proc.done:
	case <-time.After(2 * time.Second):
	}
}
