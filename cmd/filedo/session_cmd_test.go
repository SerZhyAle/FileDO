//go:build windows

package main

import (
	"bufio"
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"filedo/sessionhost"
)

const sessionCmdHelperEnv = "FILEDO_TEST_SESSION_HELPER"

var sessionCmdTestSeq atomic.Uint64

// TestSessionCmdHelperProcess acts as a lightweight raw-stdio worker process
// for session CLI unit tests when FILEDO_TEST_SESSION_HELPER=1.
func TestSessionCmdHelperProcess(t *testing.T) {
	if os.Getenv(sessionCmdHelperEnv) != "1" {
		return
	}
	fmt.Println("ready")
	if v := os.Getenv("ALLOWED_KEY"); v != "" {
		fmt.Println("env:" + v)
	}
	scanner := bufio.NewScanner(os.Stdin)
	for scanner.Scan() {
		line := scanner.Text()
		fmt.Println("echo:" + line)
		if strings.TrimSpace(line) == "quit" {
			break
		}
	}
	os.Exit(0)
}

type sessionCmdTestEnv struct {
	stateDir    string
	sessionsDir string
	pipePath    string
	mutexName   string
	cancel      context.CancelFunc
	done        chan error
	stopped     bool
}

func (e *sessionCmdTestEnv) stopHost() {
	if e.stopped {
		return
	}
	e.stopped = true
	e.cancel()
	select {
	case <-e.done:
	case <-time.After(5 * time.Second):
	}
}

func newUniqueSessionTestPipe() (pipePath, mutexName string) {
	seq := sessionCmdTestSeq.Add(1)
	tag := fmt.Sprintf("CmdTest_%d_%d_%d", os.Getpid(), time.Now().UnixNano(), seq)
	return `\\.\pipe\FileDO_SessionHost_` + tag, `Local\FileDO_SessionHost_` + tag
}

func writeSessionTestSettings(t *testing.T, stateDir string, sessions map[string]any) string {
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

func helperSessionProfileMap() map[string]any {
	return map[string]any{
		"program":  os.Args[0],
		"args":     []string{"-test.run=^TestSessionCmdHelperProcess$"},
		"protocol": string(sessionhost.ProtocolRawStdio),
		"model":    "helper-v1",
		"envAllow": []string{"ALLOWED_KEY", sessionCmdHelperEnv},
	}
}

func startSessionCmdTestHost(t *testing.T, stateDir string, sessions map[string]any) *sessionCmdTestEnv {
	t.Helper()
	return startSessionCmdTestHostWithReaders(t, stateDir, sessions, nil, nil)
}

func startSessionCmdTestHostWithReaders(
	t *testing.T,
	stateDir string,
	sessions map[string]any,
	memReader sessionhost.MemoryReader,
	cpuReader func(context.Context, time.Duration) sessionhost.CPUSample,
) *sessionCmdTestEnv {
	t.Helper()
	t.Setenv(sessionCmdHelperEnv, "1")
	t.Setenv("FILEDO_STATE_DIR", stateDir)
	writeSessionTestSettings(t, stateDir, sessions)

	sessionsDir := filepath.Join(stateDir, "sessions")
	pipePath, mutexName := newUniqueSessionTestPipe()
	ready := make(chan struct{}, 1)
	host, err := sessionhost.NewHost(sessionhost.HostOptions{
		PipePath:      pipePath,
		MutexName:     mutexName,
		SessionsDir:   sessionsDir,
		MemoryReader:  memReader,
		CPUReader:     cpuReader,
		IdleShutdown:  -1,
		StopGrace:     300 * time.Millisecond,
		ShutdownGrace: 300 * time.Millisecond,
		OnReady: func(string) {
			select {
			case ready <- struct{}{}:
			default:
			}
		},
	})
	if err != nil {
		t.Fatalf("NewHost: %v", err)
	}
	ctx, cancel := context.WithCancel(context.Background())
	done := make(chan error, 1)
	go func() {
		done <- host.Run(ctx)
	}()
	select {
	case <-ready:
	case herr := <-done:
		cancel()
		t.Fatalf("Host exited early: %v", herr)
	case <-time.After(5 * time.Second):
		cancel()
		t.Fatal("timed out waiting for test session host")
	}

	autoStart := false
	oldNewClient := sessionNewClient
	sessionNewClient = func() (*sessionhost.Client, error) {
		return sessionhost.NewClient(sessionhost.ClientOptions{
			PipePath:    pipePath,
			MutexName:   mutexName,
			SessionsDir: sessionsDir,
			AutoStart:   &autoStart,
		})
	}
	env := &sessionCmdTestEnv{
		stateDir:    stateDir,
		sessionsDir: sessionsDir,
		pipePath:    pipePath,
		mutexName:   mutexName,
		cancel:      cancel,
		done:        done,
	}
	t.Cleanup(func() {
		sessionNewClient = oldNewClient
		env.stopHost()
	})
	return env
}

func runSessionJSONForTest(t *testing.T, args ...string) (machineAnswer, int) {
	t.Helper()
	resetRunOutcome()
	oldJSON, oldOut, oldIH := jsonOutputMode, jsonAnswerOut, globalInterruptHandler
	var buf bytes.Buffer
	jsonOutputMode, jsonAnswerOut = true, &buf
	globalInterruptHandler = newInterruptHandlerNoSignals()
	defer func() {
		jsonOutputMode, jsonAnswerOut, globalInterruptHandler = oldJSON, oldOut, oldIH
		resetRunOutcome()
	}()
	line := append([]string{"session"}, args...)
	line = append(line, "nohist")
	hl := NewHistoryLogger(append([]string{"filedo"}, line...))
	_ = dispatchLine(line, hl, false)
	finishRun()
	var ans machineAnswer
	if err := json.Unmarshal(bytes.TrimSpace(buf.Bytes()), &ans); err != nil {
		t.Fatalf("invalid JSON %q: %v", buf.String(), err)
	}
	return ans, globalExitCode
}

func runSessionTextForTest(t *testing.T, args ...string) (string, int) {
	t.Helper()
	resetRunOutcome()
	oldJSON, oldStdout, oldIH := jsonOutputMode, os.Stdout, globalInterruptHandler
	jsonOutputMode = false
	globalInterruptHandler = newInterruptHandlerNoSignals()
	r, w, err := os.Pipe()
	if err != nil {
		t.Fatal(err)
	}
	os.Stdout = w
	defer func() {
		jsonOutputMode, os.Stdout, globalInterruptHandler = oldJSON, oldStdout, oldIH
		resetRunOutcome()
	}()
	line := append([]string{"session"}, args...)
	line = append(line, "nohist")
	hl := NewHistoryLogger(append([]string{"filedo"}, line...))
	_ = dispatchLine(line, hl, false)
	finishRun()
	_ = w.Close()
	out, rerr := io.ReadAll(r)
	_ = r.Close()
	if rerr != nil {
		t.Fatal(rerr)
	}
	return string(out), globalExitCode
}

func clearSessionAgentEnvForTest(t *testing.T) {
	t.Helper()
	t.Setenv(sessionhost.EnvSessionID, "")
	t.Setenv(sessionhost.EnvSessionDepth, "")
	t.Setenv("FILEDO_AGENT_ID", "")
	for _, k := range agentEnvVars {
		t.Setenv(k, "")
	}
	oldMCP := mcpCallChild
	oldOrigin := runIdentity.origin
	oldOriginGiven := runIdentity.originGiven
	mcpCallChild = false
	runIdentity.origin = ""
	runIdentity.originGiven = false
	t.Cleanup(func() {
		mcpCallChild = oldMCP
		runIdentity.origin = oldOrigin
		runIdentity.originGiven = oldOriginGiven
	})
}

func TestSessionCmd_FullLifecycleJSONAndText(t *testing.T) {
	clearSessionAgentEnvForTest(t)
	stateDir := t.TempDir()
	workDir := t.TempDir()
	env := startSessionCmdTestHost(t, stateDir, map[string]any{
		"enabled":     true,
		"maxSessions": 4,
		"maxDepth":    2,
		"profiles": map[string]any{
			"worker": helperSessionProfileMap(),
		},
	})

	startAns, code := runSessionJSONForTest(t, "start",
		"--profile", "worker",
		"--cwd", workDir,
		"--prompt", "boot",
		"--title", "Demo session",
		"--model", "override-m1",
		"--env", "ALLOWED_KEY=hello-env",
	)
	if code != 0 || startAns.Status != "done" {
		t.Fatalf("start failed: exit=%d ans=%+v", code, startAns)
	}
	sessMap := startAns.Data["session"].(map[string]interface{})
	sessID := sessMap["id"].(string)
	if sessID == "" || sessMap["model"] != "override-m1" || sessMap["title"] != "Demo session" {
		t.Fatalf("unexpected start session: %+v", sessMap)
	}

	// List active sessions.
	listAns, code := runSessionJSONForTest(t, "list")
	if code != 0 || listAns.Data["hostRunning"] != true || int(listAns.Numbers["sessionCount"].(float64)) != 1 {
		t.Fatalf("list failed: exit=%d ans=%+v", code, listAns)
	}

	// Follow initial output.
	outAns, code := runSessionJSONForTest(t, "output", sessID, "--offset", "0", "--max-bytes", "4096", "--follow", "2s")
	if code != 0 {
		t.Fatalf("output failed: exit=%d ans=%+v", code, outAns)
	}
	outText := outAns.Data["data"].(string)
	if !strings.Contains(outText, "ready") {
		t.Fatalf("expected ready in output, got %q", outText)
	}
	nextOff := int64(outAns.Data["nextOffset"].(float64))

	// Message session.
	msgAns, code := runSessionJSONForTest(t, "message", sessID, "--text", "ping-turn", "--sender", "owner-cli")
	if code != 0 {
		t.Fatalf("message failed: exit=%d ans=%+v", code, msgAns)
	}
	rec := msgAns.Data["record"].(map[string]interface{})
	if rec["deliveryMode"] == "" || rec["senderRole"] != "owner" || rec["sender"] != "owner-cli" {
		t.Fatalf("unexpected message record: %+v", rec)
	}

	// Follow echo output from nextOffset.
	out2, code := runSessionJSONForTest(t, "output", sessID, "--offset", fmt.Sprintf("%d", nextOff), "--max-bytes", "4096", "--follow", "2s")
	if code != 0 || !strings.Contains(out2.Data["data"].(string), "echo:ping-turn") {
		t.Fatalf("output follow echo failed: exit=%d ans=%+v", code, out2)
	}

	// Status reports both the initial prompt message and the follow-up message.
	stAns, code := runSessionJSONForTest(t, "status", sessID)
	if code != 0 || int(stAns.Numbers["messageCount"].(float64)) != 2 {
		t.Fatalf("status failed: exit=%d ans=%+v", code, stAns)
	}

	// Interrupt returns cleanly (raw-stdio reports supported=false).
	intAns, code := runSessionJSONForTest(t, "interrupt", sessID)
	if code != 0 || intAns.Data["id"] != sessID {
		t.Fatalf("interrupt failed: exit=%d ans=%+v", code, intAns)
	}

	// Stop session with grace.
	stopOut, code := runSessionTextForTest(t, "stop", sessID, "--grace", "500ms")
	if code != 0 || !strings.Contains(stopOut, "Stopped session "+sessID) {
		t.Fatalf("stop failed: exit=%d out=%q", code, stopOut)
	}

	// Active list is now empty; --all still shows ended session.
	listActive, code := runSessionJSONForTest(t, "list")
	if code != 0 || int(listActive.Numbers["sessionCount"].(float64)) != 0 {
		t.Fatalf("active list after stop: exit=%d ans=%+v", code, listActive)
	}
	listAll, code := runSessionJSONForTest(t, "list", "--all")
	if code != 0 || int(listAll.Numbers["sessionCount"].(float64)) != 1 {
		t.Fatalf("list --all after stop: exit=%d ans=%+v", code, listAll)
	}

	// Saved log remains readable even after host exits.
	env.stopHost()
	savedOut, code := runSessionJSONForTest(t, "output", sessID, "--offset", "0", "--max-bytes", "4096")
	if code != 0 || !strings.Contains(savedOut.Data["data"].(string), "echo:ping-turn") {
		t.Fatalf("post-exit saved output failed: exit=%d ans=%+v", code, savedOut)
	}
}

func TestSessionCmd_RefusalsAndNotProven(t *testing.T) {
	clearSessionAgentEnvForTest(t)
	stateDir := t.TempDir()
	t.Setenv("FILEDO_STATE_DIR", stateDir)

	// Point client to a non-existent pipe without auto-start.
	pipePath, mutexName := newUniqueSessionTestPipe()
	autoStart := false
	oldNewClient := sessionNewClient
	sessionNewClient = func() (*sessionhost.Client, error) {
		return sessionhost.NewClient(sessionhost.ClientOptions{
			PipePath:    pipePath,
			MutexName:   mutexName,
			SessionsDir: filepath.Join(stateDir, "sessions"),
			AutoStart:   &autoStart,
		})
	}
	t.Cleanup(func() { sessionNewClient = oldNewClient })

	// Missing settings -> disabled refusal (exit 10).
	ans, code := runSessionJSONForTest(t, "start", "--profile", "worker")
	if code != 10 || ans.Status != "refused" || ans.Reason != string(sessionhost.ReasonDisabled) {
		t.Fatalf("disabled start: exit=%d status=%q reason=%q msg=%q", code, ans.Status, ans.Reason, ans.Message)
	}

	// Corrupt cli-settings.json -> unreadable Not proven (exit 2).
	if err := os.WriteFile(filepath.Join(stateDir, cliSettingsFileName), []byte("{bad json"), 0o600); err != nil {
		t.Fatal(err)
	}
	ans, code = runSessionJSONForTest(t, "start", "--profile", "worker")
	if code != 2 || ans.Status != "not-proven" || ans.Reason != reasonUnreadable {
		t.Fatalf("corrupt settings start: exit=%d status=%q reason=%q", code, ans.Status, ans.Reason)
	}

	// Host not running: list returns hostRunning=false (exit 0); targeted ops exit 11.
	ans, code = runSessionJSONForTest(t, "list")
	if code != 0 || ans.Data["hostRunning"] != false {
		t.Fatalf("list without host: exit=%d ans=%+v", code, ans)
	}
	for _, tc := range [][]string{
		{"status", "sess-missing1"},
		{"message", "sess-missing1", "--text", "hi"},
		{"interrupt", "sess-missing1"},
		{"stop", "sess-missing1"},
	} {
		ans, code = runSessionJSONForTest(t, tc...)
		if code != 11 || ans.Reason != "not-running" {
			t.Errorf("no-host %v: exit=%d reason=%q, want 11/not-running", tc, code, ans.Reason)
		}
	}
	ans, code = runSessionJSONForTest(t, "output", "sess-missing1")
	if code != 11 || ans.Reason != "target-missing" {
		t.Fatalf("no-host output: exit=%d reason=%q, want 11/target-missing", code, ans.Reason)
	}

	// Live host with maxSessions=1 and maxDepth=1 for policy refusals.
	_ = startSessionCmdTestHost(t, stateDir, map[string]any{
		"enabled":     true,
		"maxSessions": 1,
		"maxDepth":    1,
		"profiles": map[string]any{
			"worker": helperSessionProfileMap(),
		},
	})

	// Unknown profile.
	ans, code = runSessionJSONForTest(t, "start", "--profile", "nope")
	if code != 10 || ans.Status != "refused" || ans.Reason != string(sessionhost.ReasonUnknownProfile) {
		t.Fatalf("unknown profile: exit=%d status=%q reason=%q", code, ans.Status, ans.Reason)
	}

	// Unauthorized env key.
	ans, code = runSessionJSONForTest(t, "start", "--profile", "worker", "--env", "FORBIDDEN_KEY=secretvalue99")
	if code != 10 || ans.Status != "refused" || ans.Reason != string(sessionhost.ReasonEnvNotAllowed) {
		t.Fatalf("env-not-allowed: exit=%d status=%q reason=%q", code, ans.Status, ans.Reason)
	}
	if strings.Contains(ans.Message, "secretvalue99") {
		t.Fatalf("env-not-allowed leaked secret value: %q", ans.Message)
	}

	// Malformed --env value must not be echoed.
	ans, code = runSessionJSONForTest(t, "start", "--profile", "worker", "--env", "NO_EQUALS_SECRETVALUE")
	if code != 10 || ans.Status != "refused" || ans.Reason != string(sessionhost.ReasonEnvInvalid) {
		t.Fatalf("env-invalid: exit=%d status=%q reason=%q", code, ans.Status, ans.Reason)
	}
	if strings.Contains(ans.Message, "NO_EQUALS_SECRETVALUE") {
		t.Fatalf("env-invalid leaked raw token: %q", ans.Message)
	}

	// Depth limit refusal.
	t.Setenv(sessionhost.EnvSessionDepth, "1")
	ans, code = runSessionJSONForTest(t, "start", "--profile", "worker")
	if code != 10 || ans.Status != "refused" || ans.Reason != string(sessionhost.ReasonDepthLimit) {
		t.Fatalf("depth-limit: exit=%d status=%q reason=%q", code, ans.Status, ans.Reason)
	}
	t.Setenv(sessionhost.EnvSessionDepth, "")

	// Start 1 session, then hit session-limit on second start.
	s1, code := runSessionJSONForTest(t, "start", "--profile", "worker")
	if code != 0 {
		t.Fatalf("first start failed: exit=%d ans=%+v", code, s1)
	}
	s1ID := s1.Data["session"].(map[string]interface{})["id"].(string)
	t.Cleanup(func() { _, _ = runSessionJSONForTest(t, "stop", s1ID, "--grace", "200ms") })

	ans, code = runSessionJSONForTest(t, "start", "--profile", "worker")
	if code != 10 || ans.Status != "refused" || ans.Reason != string(sessionhost.ReasonSessionLimit) {
		t.Fatalf("session-limit: exit=%d status=%q reason=%q", code, ans.Status, ans.Reason)
	}

	// Bad argument cases.
	for _, tc := range [][]string{
		{},
		{"bogus"},
		{"start"},
		{"start", "extra"},
		{"list", "extra"},
		{"status"},
		{"output", s1ID, "--offset", "-1"},
		{"output", s1ID, "--follow", "-1s"},
		{"message", s1ID},
		{"message", s1ID, "--text", "   "},
		{"stop", s1ID, "--grace", "-2s"},
		{"list", "--unknown-flag"},
	} {
		ans, code = runSessionJSONForTest(t, tc...)
		if code != 10 || ans.Reason != reasonBadArgument {
			t.Errorf("bad args %v: exit=%d reason=%q, want 10/bad-argument", tc, code, ans.Reason)
		}
	}
}

func TestSessionCmd_SenderRoleForcedAgent(t *testing.T) {
	clearSessionAgentEnvForTest(t)
	stateDir := t.TempDir()
	startSessionCmdTestHost(t, stateDir, map[string]any{
		"enabled":     true,
		"maxSessions": 4,
		"maxDepth":    2,
		"profiles": map[string]any{
			"worker": helperSessionProfileMap(),
		},
	})

	sAns, code := runSessionJSONForTest(t, "start", "--profile", "worker")
	if code != 0 {
		t.Fatalf("start failed: exit=%d ans=%+v", code, sAns)
	}
	sessID := sAns.Data["session"].(map[string]interface{})["id"].(string)
	t.Cleanup(func() { _, _ = runSessionJSONForTest(t, "stop", sessID, "--grace", "200ms") })

	// Clean environment resolves owner.
	ownerAns, code := runSessionJSONForTest(t, "message", sessID, "--text", "hello from owner")
	if code != 0 {
		t.Fatalf("owner message failed: exit=%d ans=%+v", code, ownerAns)
	}
	if rec := ownerAns.Data["record"].(map[string]interface{}); rec["senderRole"] != "owner" {
		t.Fatalf("expected owner role in clean env, got %+v", rec)
	}

	// Each agent marker forces senderRole="agent" even with --sender owner and --origin owner.
	cases := []struct {
		name  string
		setup func(t *testing.T)
	}{
		{name: "FILEDO_SESSION_ID", setup: func(t *testing.T) { t.Setenv(sessionhost.EnvSessionID, "sess-parent01") }},
		{name: "FILEDO_AGENT_ID", setup: func(t *testing.T) { t.Setenv("FILEDO_AGENT_ID", "agent-7") }},
		{name: "CLAUDECODE", setup: func(t *testing.T) { t.Setenv("CLAUDECODE", "1") }},
		{name: "mcpCallChild", setup: func(t *testing.T) {
			old := mcpCallChild
			mcpCallChild = true
			t.Cleanup(func() { mcpCallChild = old })
		}},
		{name: "origin-agent", setup: func(t *testing.T) {
			old := runIdentity.origin
			runIdentity.origin = "agent"
			t.Cleanup(func() { runIdentity.origin = old })
		}},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			clearSessionAgentEnvForTest(t)
			tc.setup(t)
			runIdentity.originGiven = true
			if tc.name != "origin-agent" {
				runIdentity.origin = "owner"
			}
			ans, code := runSessionJSONForTest(t, "message", sessID, "--text", "agent ping", "--sender", "owner")
			if code != 0 {
				t.Fatalf("message failed: exit=%d ans=%+v", code, ans)
			}
			rec := ans.Data["record"].(map[string]interface{})
			if rec["senderRole"] != "agent" {
				t.Fatalf("%s: expected forced senderRole=agent, got %+v", tc.name, rec)
			}
			txt, tcode := runSessionTextForTest(t, "message", sessID, "--text", "agent text", "--sender", "owner")
			if tcode != 0 || !strings.Contains(txt, "role=agent") {
				t.Fatalf("%s text: exit=%d out=%q, want role=agent", tc.name, tcode, txt)
			}
		})
	}
}

func TestSessionCmd_SecretRedactionAndNoHist(t *testing.T) {
	clearSessionAgentEnvForTest(t)
	stateDir := t.TempDir()
	startSessionCmdTestHost(t, stateDir, map[string]any{
		"enabled":     true,
		"maxSessions": 4,
		"maxDepth":    2,
		"profiles": map[string]any{
			"worker": helperSessionProfileMap(),
		},
	})

	secret := "sk_" + "live_SESSIONSECRETTOKEN987654"
	rawPrompt := "Bearer " + secret
	redacted := redactSessionRawArgs([]string{
		"start",
		"--prompt", rawPrompt,
		"--title=Bearer " + secret,
		"--sender", rawPrompt,
		"--env", "ALLOWED_KEY=" + secret,
		"--env=OTHER_KEY=" + secret,
	})
	for _, a := range redacted {
		if strings.Contains(a, secret) {
			t.Fatalf("redactSessionRawArgs leaked secret: %v", redacted)
		}
	}

	sAns, code := runSessionJSONForTest(t, "start",
		"--profile", "worker",
		"--prompt", rawPrompt,
		"--title", rawPrompt,
		"--env", "ALLOWED_KEY="+rawPrompt,
		"--sender", rawPrompt,
	)
	if code != 0 {
		t.Fatalf("start failed: exit=%d ans=%+v", code, sAns)
	}
	sessBytes, _ := json.Marshal(sAns)
	if strings.Contains(string(sessBytes), secret) {
		t.Fatalf("JSON start leaked secret: %s", string(sessBytes))
	}
	sessID := sAns.Data["session"].(map[string]interface{})["id"].(string)
	t.Cleanup(func() { _, _ = runSessionJSONForTest(t, "stop", sessID, "--grace", "200ms") })

	msgAns, code := runSessionJSONForTest(t, "message", sessID, "--text", rawPrompt, "--sender", rawPrompt)
	if code != 0 {
		t.Fatalf("message failed: exit=%d ans=%+v", code, msgAns)
	}
	msgBytes, _ := json.Marshal(msgAns)
	if strings.Contains(string(msgBytes), secret) {
		t.Fatalf("JSON message leaked secret: %s", string(msgBytes))
	}

	outJSON, code := runSessionJSONForTest(t, "output", sessID, "--offset", "0", "--max-bytes", "4096", "--follow", "2s")
	if code != 0 {
		t.Fatalf("output json failed: exit=%d ans=%+v", code, outJSON)
	}
	if strings.Contains(outJSON.Data["data"].(string), secret) {
		t.Fatalf("JSON output leaked secret: %q", outJSON.Data["data"])
	}

	outTxt, code := runSessionTextForTest(t, "output", sessID, "--offset", "0", "--max-bytes", "4096")
	if code != 0 {
		t.Fatalf("output text failed: exit=%d out=%q", code, outTxt)
	}
	if strings.Contains(outTxt, secret) {
		t.Fatalf("text output leaked secret: %q", outTxt)
	}

	if _, err := os.Stat(filepath.Join(stateDir, "history.json")); err == nil {
		t.Fatalf("history.json should not be created when nohist is passed")
	}
}

func TestSessionCmd_CrossCuttingFlagsAndGuardrails(t *testing.T) {
	clearSessionAgentEnvForTest(t)
	stateDir := t.TempDir()
	startSessionCmdTestHost(t, stateDir, map[string]any{
		"enabled":     true,
		"maxSessions": 4,
		"maxDepth":    2,
		"profiles": map[string]any{
			"worker": helperSessionProfileMap(),
		},
	})

	for _, args := range [][]string{
		{"--dry-run", "list"},
		{"--plan-out", filepath.Join(stateDir, "p.json"), "list"},
		{"--atomic", "list"},
		{"list", "--max-bytes", "64"},
	} {
		ans, code := runSessionJSONForTest(t, args...)
		if code != 10 {
			t.Errorf("cross-cutting %v: exit=%d ans=%+v, want exit 10", args, code, ans)
		}
	}

	// Verify session output accepts --max-bytes directly.
	sAns, code := runSessionJSONForTest(t, "start", "--profile", "worker")
	if code != 0 {
		t.Fatalf("start failed: exit=%d ans=%+v", code, sAns)
	}
	sessID := sAns.Data["session"].(map[string]interface{})["id"].(string)
	t.Cleanup(func() { _, _ = runSessionJSONForTest(t, "stop", sessID, "--grace", "200ms") })

	outAns, code := runSessionJSONForTest(t, "output", sessID, "--max-bytes", "64", "--follow", "2s")
	if code != 0 {
		t.Fatalf("session output --max-bytes 64 failed: exit=%d ans=%+v", code, outAns)
	}
	if int(outAns.Numbers["bytes"].(float64)) > 64 {
		t.Fatalf("session output exceeded --max-bytes 64: %v", outAns.Numbers["bytes"])
	}
}

func TestSessionCmd_ResourcesRunningAndStopped(t *testing.T) {
	clearSessionAgentEnvForTest(t)
	stateDir := t.TempDir()
	memSample := sessionhost.OKMemorySample(8192*1024*1024, 16384*1024*1024)
	cpuSample := sessionhost.OKCPUSample(23.5, 50*time.Millisecond)
	prof := helperSessionProfileMap()
	prof["slots"] = []string{"agents"}

	env := startSessionCmdTestHostWithReaders(
		t,
		stateDir,
		map[string]any{
			"enabled":         true,
			"maxSessions":     4,
			"maxDepth":        2,
			"minFreeMemoryMB": 1024,
			"slots": map[string]any{
				"agents": 2,
				"build":  1,
			},
			"profiles": map[string]any{
				"worker": prof,
			},
		},
		func() sessionhost.MemorySample { return memSample },
		func(context.Context, time.Duration) sessionhost.CPUSample { return cpuSample },
	)

	oldMem, oldCPU, oldDevs := sessionSampleMemory, sessionSampleCPU, sessionCollectDevices
	t.Cleanup(func() {
		sessionSampleMemory = oldMem
		sessionSampleCPU = oldCPU
		sessionCollectDevices = oldDevs
	})
	ageSec := int64(12)
	sessionCollectDevices = func(context.Context, DevicesSnapshotOptions) (DevicesSnapshot, error) {
		return DevicesSnapshot{
			LeasesStatus: devicesLeasesStatusOK,
			ADBStatus:    devicesADBStatusOK,
			ProbeCached:  false,
			ProbeAgeMs:   0,
			CheckedAt:    "2026-12-29T08:00:00Z",
			Devices: []DeviceStatus{
				{
					Name:            "box-a",
					Kind:            remoteHostKindWindows,
					Configured:      true,
					SSH:             "user@box-a",
					Connected:       true,
					ConnectionState: devicesConnConnected,
					Use:             devicesUseFree,
				},
				{
					Name:            "phone-b",
					Kind:            remoteHostKindAndroid,
					Configured:      true,
					Serial:          "emulator-5554",
					Connected:       true,
					ConnectionState: devicesConnConnected,
					Use:             devicesUseInUse,
					Lease: &deviceLease{
						ID:                     "emulator-5554",
						SessionID:              "sess-peer01",
						Holder:                 "peer-agent",
						Project:                "demo",
						Reason:                 "ui-check",
						LastActivityAgeSeconds: &ageSec,
						OwnerProcessAlive:      devicesOwnerAliveYes,
					},
				},
			},
		}, nil
	}

	sAns, code := runSessionJSONForTest(t, "start", "--profile", "worker", "--title", "holder-one")
	if code != 0 {
		t.Fatalf("start failed: exit=%d ans=%+v", code, sAns)
	}
	sessID := sAns.Data["session"].(map[string]interface{})["id"].(string)
	t.Cleanup(func() { _, _ = runSessionJSONForTest(t, "stop", sessID, "--grace", "200ms") })

	resAns, code := runSessionJSONForTest(t, "resources")
	if code != 0 || resAns.Status != "done" {
		t.Fatalf("resources (running) failed: exit=%d ans=%+v", code, resAns)
	}
	if resAns.Data["hostRunning"] != true || resAns.Data["hostStatus"] != "running" {
		t.Fatalf("expected running host, got %+v", resAns.Data)
	}
	if pid, ok := resAns.Data["hostPid"].(float64); !ok || pid <= 0 {
		t.Fatalf("expected positive hostPid, got %v", resAns.Data["hostPid"])
	}
	memMap := resAns.Data["memory"].(map[string]interface{})
	if memMap["status"] != "ok" || uint64(memMap["availableMB"].(float64)) != 8192 || uint64(memMap["minFreeMemoryMB"].(float64)) != 1024 {
		t.Fatalf("unexpected memory: %+v", memMap)
	}
	cpuMap := resAns.Data["cpu"].(map[string]interface{})
	if cpuMap["status"] != "ok" || cpuMap["percent"].(float64) != 23.5 {
		t.Fatalf("unexpected cpu: %+v", cpuMap)
	}
	if resAns.Data["slotsStatus"] != "ok" || int(resAns.Numbers["slotCount"].(float64)) != 2 || int(resAns.Numbers["slotsUsed"].(float64)) != 1 {
		t.Fatalf("unexpected slot counts: numbers=%+v data=%+v", resAns.Numbers, resAns.Data)
	}
	slots := resAns.Data["slots"].([]interface{})
	agentsSlot := slots[0].(map[string]interface{})
	if agentsSlot["name"] != "agents" || int(agentsSlot["used"].(float64)) != 1 || int(agentsSlot["free"].(float64)) != 1 {
		t.Fatalf("unexpected agents slot: %+v", agentsSlot)
	}
	holders := agentsSlot["holders"].([]interface{})
	if len(holders) != 1 || holders[0].(map[string]interface{})["sessionId"] != sessID {
		t.Fatalf("expected holder %s on agents slot, got %+v", sessID, holders)
	}
	if resAns.Data["devicesStatus"] != "ok" || resAns.Data["leasesStatus"] != "ok" || int(resAns.Numbers["devicesInUse"].(float64)) != 1 {
		t.Fatalf("unexpected devices summary: numbers=%+v data=%+v", resAns.Numbers, resAns.Data)
	}

	txt, tcode := runSessionTextForTest(t, "resources")
	if tcode != 0 {
		t.Fatalf("resources text failed: exit=%d out=%q", tcode, txt)
	}
	for _, want := range []string{"Host: running", "8192 MB / 16384 MB free", "23.5%", "agents: 1/2 used", "holder-one", "box-a", "phone-b", "use=in-use"} {
		if !strings.Contains(txt, want) {
			t.Errorf("resources text missing %q:\n%s", want, txt)
		}
	}

	// Stopped host: falls back to local RAM/CPU and configured zero-holder slots.
	env.stopHost()
	sessionSampleMemory = func() sessionhost.MemorySample {
		return sessionhost.OKMemorySample(4096*1024*1024, 16384*1024*1024)
	}
	sessionSampleCPU = func(context.Context, time.Duration) sessionhost.CPUSample {
		return sessionhost.OKCPUSample(12.0, 25*time.Millisecond)
	}
	stoppedAns, code := runSessionJSONForTest(t, "resources")
	if code != 0 || stoppedAns.Status != "done" {
		t.Fatalf("resources (stopped) failed: exit=%d ans=%+v", code, stoppedAns)
	}
	if stoppedAns.Data["hostRunning"] != false || stoppedAns.Data["hostStatus"] != "stopped" {
		t.Fatalf("expected stopped host, got %+v", stoppedAns.Data)
	}
	if _, hasPID := stoppedAns.Data["hostPid"]; hasPID {
		t.Fatalf("stopped host must not report hostPid: %+v", stoppedAns.Data)
	}
	sMem := stoppedAns.Data["memory"].(map[string]interface{})
	if sMem["status"] != "ok" || uint64(sMem["availableMB"].(float64)) != 4096 || uint64(sMem["minFreeMemoryMB"].(float64)) != 1024 {
		t.Fatalf("unexpected stopped memory: %+v", sMem)
	}
	if stoppedAns.Data["slotsStatus"] != "ok" || int(stoppedAns.Numbers["slotsUsed"].(float64)) != 0 {
		t.Fatalf("expected zero-holder configured slots when stopped, got numbers=%+v data=%+v", stoppedAns.Numbers, stoppedAns.Data)
	}
	stoppedSlots := stoppedAns.Data["slots"].([]interface{})
	if len(stoppedSlots) != 2 {
		t.Fatalf("expected 2 configured slots when stopped, got %+v", stoppedSlots)
	}
	stoppedTxt, tcode := runSessionTextForTest(t, "resources")
	if tcode != 0 || !strings.Contains(stoppedTxt, "Host: stopped") || !strings.Contains(stoppedTxt, "agents: 0/2 used, 2 free") {
		t.Fatalf("unexpected stopped text: exit=%d out=%q", tcode, stoppedTxt)
	}
}

func TestSessionCmd_ResourcesUnknownNeverFree(t *testing.T) {
	clearSessionAgentEnvForTest(t)
	stateDir := t.TempDir()
	t.Setenv("FILEDO_STATE_DIR", stateDir)

	oldNewClient, oldMem, oldCPU, oldDevs := sessionNewClient, sessionSampleMemory, sessionSampleCPU, sessionCollectDevices
	t.Cleanup(func() {
		sessionNewClient = oldNewClient
		sessionSampleMemory = oldMem
		sessionSampleCPU = oldCPU
		sessionCollectDevices = oldDevs
	})

	pipePath, mutexName := newUniqueSessionTestPipe()
	autoStart := false
	sessionNewClient = func() (*sessionhost.Client, error) {
		return sessionhost.NewClient(sessionhost.ClientOptions{
			PipePath:    pipePath,
			MutexName:   mutexName,
			SessionsDir: filepath.Join(stateDir, "sessions"),
			AutoStart:   &autoStart,
		})
	}
	sessionSampleMemory = func() sessionhost.MemorySample {
		return sessionhost.UnknownMemorySample("memory read denied")
	}
	sessionSampleCPU = func(context.Context, time.Duration) sessionhost.CPUSample {
		return sessionhost.UnknownCPUSample("cpu counter missing")
	}
	sessionCollectDevices = func(context.Context, DevicesSnapshotOptions) (DevicesSnapshot, error) {
		return DevicesSnapshot{}, errors.New("devices config unreadable")
	}

	// Corrupt settings on stopped host -> slotsStatus must be "unknown", never "free".
	if err := os.WriteFile(filepath.Join(stateDir, cliSettingsFileName), []byte("{corrupt"), 0o600); err != nil {
		t.Fatal(err)
	}
	ans, code := runSessionJSONForTest(t, "resources")
	if code != 0 {
		t.Fatalf("resources unknown failed: exit=%d ans=%+v", code, ans)
	}
	memMap := ans.Data["memory"].(map[string]interface{})
	if memMap["status"] != "unknown" {
		t.Fatalf("expected unknown memory, got %+v", memMap)
	}
	if _, ok := memMap["availableMB"]; ok {
		t.Fatalf("unknown memory must omit availableMB: %+v", memMap)
	}
	if _, ok := memMap["totalMB"]; ok {
		t.Fatalf("unknown memory must omit totalMB: %+v", memMap)
	}
	cpuMap := ans.Data["cpu"].(map[string]interface{})
	if cpuMap["status"] != "unknown" {
		t.Fatalf("expected unknown cpu, got %+v", cpuMap)
	}
	if _, ok := cpuMap["percent"]; ok {
		t.Fatalf("unknown cpu must omit percent: %+v", cpuMap)
	}
	if ans.Data["slotsStatus"] != "unknown" || len(ans.Data["slots"].([]interface{})) != 0 {
		t.Fatalf("corrupt settings must yield unknown empty slots, got %+v", ans.Data)
	}
	if ans.Data["devicesStatus"] != "unknown" || ans.Data["leasesStatus"] != "unknown" || ans.Data["adbStatus"] != "unknown" {
		t.Fatalf("unreadable devices must yield unknown statuses, got %+v", ans.Data)
	}

	// Unreadable host state (not ErrHostNotRunning) must report hostStatus="unknown" and slotsStatus="unknown".
	writeSessionTestSettings(t, stateDir, map[string]any{
		"enabled": true,
		"slots":   map[string]any{"gpu": 1},
	})
	sessionNewClient = func() (*sessionhost.Client, error) {
		return nil, errors.New("pipe access denied")
	}
	sessionCollectDevices = func(context.Context, DevicesSnapshotOptions) (DevicesSnapshot, error) {
		return DevicesSnapshot{
			LeasesStatus: devicesLeasesStatusUnknown,
			ADBStatus:    devicesADBStatusNotFound,
			Devices: []DeviceStatus{
				{Name: "d1", Kind: remoteHostKindWindows, Configured: true, ConnectionState: devicesConnUnknown, Use: devicesUseUnknown},
			},
		}, nil
	}
	ans2, code := runSessionJSONForTest(t, "resources")
	if code != 0 {
		t.Fatalf("resources unreadable host failed: exit=%d ans=%+v", code, ans2)
	}
	if ans2.Data["hostStatus"] != "unknown" || ans2.Data["slotsStatus"] != "unknown" || len(ans2.Data["slots"].([]interface{})) != 0 {
		t.Fatalf("unreadable host must never report slots free: %+v", ans2.Data)
	}
	devs := ans2.Data["devices"].([]interface{})
	if len(devs) != 1 || devs[0].(map[string]interface{})["use"] != "unknown" {
		t.Fatalf("device lease unknown must be preserved, got %+v", devs)
	}
}

func TestSessionCmd_StartSlotsWaitAndMemoryFloor(t *testing.T) {
	clearSessionAgentEnvForTest(t)

	// Parsing checks.
	parsed, err := parseSessionArgs([]string{"start", "--profile", "worker", "--slot", "gpu", "--slot=build", "--wait", "500ms"})
	if err != nil {
		t.Fatalf("parseSessionArgs valid slot/wait failed: %v", err)
	}
	if !slices.Equal(parsed.slots, []string{"gpu", "build"}) || !parsed.hasWait || parsed.wait != 500*time.Millisecond {
		t.Fatalf("unexpected parsed options: %+v", parsed)
	}

	stateDir := t.TempDir()
	var memMode atomic.Int32 // 0 = ok, 1 = below floor, 2 = unknown
	prof := helperSessionProfileMap()
	startSessionCmdTestHostWithReaders(
		t,
		stateDir,
		map[string]any{
			"enabled":            true,
			"maxSessions":        4,
			"maxDepth":           2,
			"minFreeMemoryMB":    2048,
			"maxSlotWaitSeconds": 1,
			"slots": map[string]any{
				"gpu": 1,
			},
			"profiles": map[string]any{
				"worker": prof,
			},
		},
		func() sessionhost.MemorySample {
			switch memMode.Load() {
			case 1:
				return sessionhost.OKMemorySample(512*1024*1024, 16384*1024*1024)
			case 2:
				return sessionhost.UnknownMemorySample("memory probe failed")
			default:
				return sessionhost.OKMemorySample(8192*1024*1024, 16384*1024*1024)
			}
		},
		func(context.Context, time.Duration) sessionhost.CPUSample {
			return sessionhost.OKCPUSample(10.0, 25*time.Millisecond)
		},
	)

	// Bad flag combinations.
	for _, tc := range [][]string{
		{"start", "--profile", "worker", "--slot", ""},
		{"start", "--profile", "worker", "--wait", "-1s"},
		{"start", "--profile", "worker", "--wait", "not-a-duration"},
		{"list", "--slot", "gpu"},
		{"resources", "--slot", "gpu"},
		{"resources", "--wait", "1s"},
		{"resources", "extra"},
	} {
		ans, code := runSessionJSONForTest(t, tc...)
		if code != 10 || ans.Reason != reasonBadArgument {
			t.Errorf("bad args %v: exit=%d reason=%q, want 10/bad-argument", tc, code, ans.Reason)
		}
	}

	// Unknown slot refusal.
	ans, code := runSessionJSONForTest(t, "start", "--profile", "worker", "--slot", "missing")
	if code != 10 || ans.Status != "refused" || ans.Reason != string(sessionhost.ReasonUnknownSlot) {
		t.Fatalf("unknown slot: exit=%d status=%q reason=%q", code, ans.Status, ans.Reason)
	}

	// Start holder on slot "gpu".
	s1, code := runSessionJSONForTest(t, "start", "--profile", "worker", "--slot", "gpu", "--title", "gpu-owner")
	if code != 0 || s1.Data["status"] != "started" {
		t.Fatalf("holder start failed: exit=%d ans=%+v", code, s1)
	}
	sess := s1.Data["session"].(map[string]interface{})
	s1ID := sess["id"].(string)
	t.Cleanup(func() { _, _ = runSessionJSONForTest(t, "stop", s1ID, "--grace", "200ms") })
	if gotSlots, _ := sess["slots"].([]interface{}); len(gotSlots) != 1 || gotSlots[0] != "gpu" {
		t.Fatalf("expected session.slots=[gpu], got %+v", sess["slots"])
	}

	// Immediate full-slot answer (exit 0) naming the holder.
	fullAns, code := runSessionJSONForTest(t, "start", "--profile", "worker", "--slot", "gpu", "--wait", "0")
	if code != 0 || fullAns.Status != "done" || fullAns.Data["status"] != "slot-full" {
		t.Fatalf("full slot json: exit=%d ans=%+v", code, fullAns)
	}
	sf := fullAns.Data["slotFull"].(map[string]interface{})
	fullList := sf["fullSlots"].([]interface{})
	if len(fullList) != 1 {
		t.Fatalf("expected 1 full slot detail, got %+v", sf)
	}
	fs := fullList[0].(map[string]interface{})
	holders := fs["holders"].([]interface{})
	if fs["name"] != "gpu" || int(fs["used"].(float64)) != 1 || int(fs["limit"].(float64)) != 1 || len(holders) != 1 {
		t.Fatalf("unexpected full slot detail: %+v", fs)
	}
	if h := holders[0].(map[string]interface{}); h["sessionId"] != s1ID || h["title"] != "gpu-owner" {
		t.Fatalf("expected holder %s (gpu-owner), got %+v", s1ID, h)
	}

	// Text output also prints slot name and holder details.
	fullTxt, tcode := runSessionTextForTest(t, "start", "--profile", "worker", "--slot", "gpu", "--wait", "0")
	if tcode != 0 || !strings.Contains(fullTxt, "gpu (1/1") || !strings.Contains(fullTxt, s1ID) || !strings.Contains(fullTxt, "gpu-owner") {
		t.Fatalf("unexpected full slot text: exit=%d out=%q", tcode, fullTxt)
	}

	// Bounded wait timeout (100ms rounds up to 1s, maxSlotWaitSeconds=1).
	waitAns, code := runSessionJSONForTest(t, "start", "--profile", "worker", "--slot", "gpu", "--wait", "100ms")
	if code != 0 || waitAns.Data["status"] != "slot-full" {
		t.Fatalf("wait timeout json: exit=%d ans=%+v", code, waitAns)
	}
	wsf := waitAns.Data["slotFull"].(map[string]interface{})
	if wsf["timedOut"] != true || wsf["waitedMs"].(float64) <= 0 {
		t.Fatalf("expected timedOut=true and waitedMs>0, got %+v", wsf)
	}

	// Memory floor refusal: below floor with exact numbers.
	memMode.Store(1)
	lowAns, code := runSessionJSONForTest(t, "start", "--profile", "worker")
	if code != 10 || lowAns.Status != "refused" || lowAns.Reason != string(sessionhost.ReasonMemoryFloor) {
		t.Fatalf("memory floor low: exit=%d status=%q reason=%q msg=%q", code, lowAns.Status, lowAns.Reason, lowAns.Message)
	}
	if uint64(lowAns.Numbers["availableMB"].(float64)) != 512 ||
		uint64(lowAns.Numbers["totalMB"].(float64)) != 16384 ||
		uint64(lowAns.Numbers["minFreeMemoryMB"].(float64)) != 2048 {
		t.Fatalf("unexpected memory floor numbers: %+v", lowAns.Numbers)
	}
	mf := lowAns.Data["memoryFloor"].(map[string]interface{})
	if mf["status"] != "below-floor" || !strings.Contains(lowAns.Message, "512") || !strings.Contains(lowAns.Message, "2048") {
		t.Fatalf("unexpected memory floor detail: %+v msg=%q", mf, lowAns.Message)
	}

	// Memory floor refusal: unreadable memory fails closed with status="unknown".
	memMode.Store(2)
	unkAns, code := runSessionJSONForTest(t, "start", "--profile", "worker")
	if code != 10 || unkAns.Status != "refused" || unkAns.Reason != string(sessionhost.ReasonMemoryFloor) {
		t.Fatalf("memory floor unknown: exit=%d status=%q reason=%q msg=%q", code, unkAns.Status, unkAns.Reason, unkAns.Message)
	}
	if _, hasAvail := unkAns.Numbers["availableMB"]; hasAvail {
		t.Fatalf("unknown memory floor must omit availableMB: %+v", unkAns.Numbers)
	}
	if uint64(unkAns.Numbers["minFreeMemoryMB"].(float64)) != 2048 {
		t.Fatalf("expected minFreeMemoryMB=2048, got %+v", unkAns.Numbers)
	}
	umf := unkAns.Data["memoryFloor"].(map[string]interface{})
	if umf["status"] != "unknown" {
		t.Fatalf("expected memoryFloor.status=unknown, got %+v", umf)
	}
	if _, hasAvail := umf["availableMB"]; hasAvail {
		t.Fatalf("unknown memoryFloor detail must omit availableMB: %+v", umf)
	}
}

func TestSessionCmd_HelpAndHygiene(t *testing.T) {
	for _, sub := range []string{"start", "list", "status", "output", "message", "interrupt", "stop", "resources"} {
		q, ok := extractCommandHelpQuery([]string{"session", sub, "--help"})
		if !ok || strings.Join(q, " ") != "session "+sub {
			t.Errorf("extractCommandHelpQuery(session %s --help) = (%v, %v)", sub, q, ok)
		}
		text, found := renderHelpForQuery([]string{"session", sub})
		if !found || !strings.Contains(text, "filedo session "+sub) {
			t.Errorf("renderHelpForQuery(session %s): found=%v text=%q", sub, found, text)
		}
	}

	for _, file := range []string{"session_cmd.go", "session_resources.go"} {
		raw, err := os.ReadFile(file)
		if err != nil {
			t.Fatal(err)
		}
		src := strings.ToLower(string(raw))
		for _, forbidden := range []string{"sza-unified-rules", "agent-chat.ps1", "pqshell", `p:\web`, `c:\users\`, "func init(", "regexp.mustcompile"} {
			if strings.Contains(src, forbidden) {
				t.Errorf("%s contains forbidden token %q", file, forbidden)
			}
		}
	}
}

func TestSessionCmd_IdentityFlagsAndPausedRendering(t *testing.T) {
	clearSessionAgentEnvForTest(t)
	stateDir := t.TempDir()
	env := startSessionCmdTestHost(t, stateDir, map[string]any{
		"enabled":     true,
		"maxSessions": 4,
		"maxDepth":    2,
		"profiles": map[string]any{
			"worker": helperSessionProfileMap(),
		},
	})

	startAns, code := runSessionJSONForTest(t, "start",
		"--profile", "worker",
		"--agent-id", "worker-a",
		"--project", "proj-x",
		"--ticket", "T-99",
	)
	if code != 0 || startAns.Status != "done" {
		t.Fatalf("start with identity failed: exit=%d ans=%+v", code, startAns)
	}
	sessMap := startAns.Data["session"].(map[string]interface{})
	sessID := sessMap["id"].(string)
	if sessMap["agentId"] != "worker-a" || sessMap["project"] != "proj-x" || sessMap["ticket"] != "T-99" {
		t.Fatalf("start session missing identity fields: %+v", sessMap)
	}
	t.Cleanup(func() { _, _ = runSessionJSONForTest(t, "stop", sessID, "--grace", "200ms") })

	// List and status JSON/text show agentId, project, ticket.
	listAns, code := runSessionJSONForTest(t, "list")
	if code != 0 {
		t.Fatalf("list failed: exit=%d ans=%+v", code, listAns)
	}
	listed := listAns.Data["sessions"].([]interface{})[0].(map[string]interface{})
	if listed["agentId"] != "worker-a" || listed["project"] != "proj-x" || listed["ticket"] != "T-99" {
		t.Fatalf("list JSON missing identity fields: %+v", listed)
	}
	listText, code := runSessionTextForTest(t, "list")
	if code != 0 || !strings.Contains(listText, "agentId=worker-a") || !strings.Contains(listText, "project=proj-x") || !strings.Contains(listText, "ticket=T-99") {
		t.Fatalf("list text missing identity fields: exit=%d out=%q", code, listText)
	}
	stText, code := runSessionTextForTest(t, "status", sessID)
	if code != 0 || !strings.Contains(stText, "agentId=worker-a") || !strings.Contains(stText, "project=proj-x") || !strings.Contains(stText, "ticket=T-99") {
		t.Fatalf("status text missing identity fields: exit=%d out=%q", code, stText)
	}

	// Deliver a timed pause to set paused=true and pausedUntil.
	noAutoStart := false
	client, err := sessionhost.NewClient(sessionhost.ClientOptions{
		PipePath:    env.pipePath,
		MutexName:   env.mutexName,
		SessionsDir: env.sessionsDir,
		AutoStart:   &noAutoStart,
	})
	if err != nil {
		t.Fatalf("NewClient: %v", err)
	}
	now := time.Now().UTC()
	exp := now.Add(10 * time.Minute)
	msgDir := filepath.Join(t.TempDir(), "msgs")
	_, err = client.Deliver(context.Background(), sessionhost.IPCDeliverParams{
		MessagesDir: msgDir,
		MsgID:       "msg-pause-99",
		At:          now.Format(time.RFC3339Nano),
		Kind:        "pause",
		TargetType:  "agent",
		TargetValue: "worker-a",
		SenderID:    "coord-1",
		SenderName:  "CoordOne",
		Authority:   "agent",
		Text:        "hold briefly",
		ExpiresAt:   exp.Format(time.RFC3339Nano),
	})
	if err != nil {
		t.Fatalf("Deliver pause: %v", err)
	}

	pListAns, code := runSessionJSONForTest(t, "list")
	if code != 0 {
		t.Fatalf("paused list JSON failed: exit=%d ans=%+v", code, pListAns)
	}
	pListed := pListAns.Data["sessions"].([]interface{})[0].(map[string]interface{})
	if pListed["paused"] != true || pListed["pausedUntil"] == nil || pListed["pausedUntil"] == "" {
		t.Fatalf("paused list JSON missing paused/pausedUntil: %+v", pListed)
	}
	pListText, code := runSessionTextForTest(t, "list")
	if code != 0 || !strings.Contains(pListText, "paused=true") || !strings.Contains(pListText, "pausedUntil=") {
		t.Fatalf("paused list text missing paused fields: exit=%d out=%q", code, pListText)
	}

	pStAns, code := runSessionJSONForTest(t, "status", sessID)
	if code != 0 {
		t.Fatalf("paused status JSON failed: exit=%d ans=%+v", code, pStAns)
	}
	pSt := pStAns.Data["session"].(map[string]interface{})
	if pSt["paused"] != true || pSt["pausedUntil"] == nil || pSt["pausedUntil"] == "" {
		t.Fatalf("paused status JSON missing paused/pausedUntil: %+v", pSt)
	}
	pStText, code := runSessionTextForTest(t, "status", sessID)
	if code != 0 || !strings.Contains(pStText, "paused=true") || !strings.Contains(pStText, "pausedUntil=") {
		t.Fatalf("paused status text missing paused fields: exit=%d out=%q", code, pStText)
	}

	// Reject --agent-id, --project, --ticket on non-start subcommands.
	for _, tc := range [][]string{
		{"list", "--agent-id", "a"},
		{"list", "--project", "p"},
		{"list", "--ticket", "T-1"},
		{"status", sessID, "--agent-id", "a"},
		{"message", sessID, "--text", "hi", "--project", "p"},
		{"stop", sessID, "--ticket", "T-1"},
	} {
		ans, c := runSessionJSONForTest(t, tc...)
		if c != 10 || ans.Reason != reasonBadArgument {
			t.Errorf("non-start flag %v: exit=%d reason=%q, want 10/bad-argument", tc, c, ans.Reason)
		}
	}

	// Secret redaction covers --agent-id, --project, --ticket.
	secret := "sk_" + "live_SESSIONIDENTITYSECRET123456"
	redacted := redactSessionRawArgs([]string{
		"start", "--profile", "worker",
		"--agent-id", "Bearer " + secret,
		"--project=Bearer " + secret,
		"--ticket", "Bearer " + secret,
	})
	for _, tok := range redacted {
		if strings.Contains(tok, secret) {
			t.Fatalf("redactSessionRawArgs leaked secret in %v", redacted)
		}
	}
}
