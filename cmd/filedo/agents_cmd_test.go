//go:build windows

package main

import (
	"bytes"
	"context"
	"encoding/json"
	"io"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"filedo/sessionhost"
)

func isolateAgentsDeliverUnreachable(t *testing.T) {
	t.Helper()
	pipePath, mutexName := newUniqueSessionTestPipe()
	oldFactory := agentsDeliverClientFactory
	t.Cleanup(func() { agentsDeliverClientFactory = oldFactory })
	noAutoStart := false
	agentsDeliverClientFactory = func() (*sessionhost.Client, error) {
		return sessionhost.NewClient(sessionhost.ClientOptions{
			PipePath:       pipePath,
			MutexName:      mutexName,
			AutoStart:      &noAutoStart,
			DialTimeout:    50 * time.Millisecond,
			RequestTimeout: 200 * time.Millisecond,
		})
	}
}

func runAgentsJSONForTest(t *testing.T, args ...string) (machineAnswer, int) {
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
	line := append([]string{"agents"}, args...)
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

func runAgentsTextForTest(t *testing.T, args ...string) (string, int) {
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
	line := append([]string{"agents"}, args...)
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

func writeAgentsTestSettings(t *testing.T, stateDir string, content string) {
	t.Helper()
	if err := os.MkdirAll(stateDir, 0o700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(stateDir, cliSettingsFileName), []byte(content), 0o600); err != nil {
		t.Fatal(err)
	}
}

func writeAgentsTestProgress(t *testing.T, rootDir, id, name, runtime, ticket, kind, phase, note string, at time.Time) {
	t.Helper()
	pdir := filepath.Join(rootDir, "progress")
	if err := os.MkdirAll(pdir, 0o700); err != nil {
		t.Fatal(err)
	}
	rec := map[string]interface{}{
		"schema": 1,
		"stream": "progress",
		"at":     at.UTC().Format(time.RFC3339Nano),
		"agent": map[string]interface{}{
			"id":      id,
			"name":    name,
			"runtime": runtime,
		},
		"kind":   kind,
		"ticket": ticket,
		"phase":  phase,
		"note":   note,
	}
	data, err := json.Marshal(rec)
	if err != nil {
		t.Fatal(err)
	}
	stamp := formatAgentMessageStamp(at)
	fname := stamp + "_note_" + sanitizeAgentFileToken(id) + "_abcd.json"
	if err := os.WriteFile(filepath.Join(pdir, fname), data, 0o600); err != nil {
		t.Fatal(err)
	}
}

func TestAgentsCmd_ListAcrossProjectsAndFilters(t *testing.T) {
	stateDir := t.TempDir()
	rootA := filepath.Join(t.TempDir(), "alpha-chat")
	rootB := filepath.Join(t.TempDir(), "beta-chat")
	t.Setenv("FILEDO_STATE_DIR", stateDir)

	now := time.Now().UTC()
	writeAgentsTestProgress(t, rootA, "agent-a", "AlphaOne", "cli-a", "T-10", "step", "implement", "editing", now.Add(-2*time.Minute))
	writeAgentsTestProgress(t, rootB, "agent-b", "BetaTwo", "cli-b", "T-20", "note", "review", "waiting", now.Add(-60*time.Minute))

	cfgJSON, _ := json.Marshal(map[string]interface{}{
		"agents": map[string]interface{}{
			"activityRoots": []map[string]string{
				{"project": "alpha", "path": rootA},
				{"project": "beta", "path": rootB},
			},
			"silentMinutes":    45,
			"retentionMinutes": 180,
		},
	})
	writeAgentsTestSettings(t, stateDir, string(cfgJSON))

	ans, code := runAgentsJSONForTest(t, "list")
	if code != 0 || ans.Data["status"] != agentsStatusOK {
		t.Fatalf("list: exit=%d ans=%+v", code, ans)
	}
	if int(ans.Numbers["agentCount"].(float64)) != 2 {
		t.Fatalf("agentCount=%v, want 2", ans.Numbers["agentCount"])
	}

	ans, code = runAgentsJSONForTest(t, "list", "--project", "ALPHA")
	if code != 0 || int(ans.Numbers["agentCount"].(float64)) != 1 {
		t.Fatalf("list --project ALPHA: exit=%d numbers=%+v", code, ans.Numbers)
	}

	ans, code = runAgentsJSONForTest(t, "list", "--state", "silent")
	if code != 0 || int(ans.Numbers["agentCount"].(float64)) != 1 {
		t.Fatalf("list --state silent: exit=%d numbers=%+v", code, ans.Numbers)
	}
	agents := ans.Data["agents"].([]interface{})
	first := agents[0].(map[string]interface{})
	if first["id"] != "agent-b" || first["state"] != "silent" {
		t.Fatalf("unexpected silent agent: %+v", first)
	}
}

func TestAgentsCmd_ListNotConfiguredAndUnreadable(t *testing.T) {
	stateDir := t.TempDir()
	t.Setenv("FILEDO_STATE_DIR", stateDir)

	// No settings file -> explicit not-configured (exit 2).
	ans, code := runAgentsJSONForTest(t, "list")
	if code != 2 || ans.Reason != reasonNotConfigured || ans.Data["status"] != agentsStatusNotConfigured {
		t.Fatalf("unconfigured list: exit=%d reason=%q status=%v", code, ans.Reason, ans.Data["status"])
	}

	// Missing explicit root -> explicit unknown (exit 2).
	missingRoot := filepath.Join(t.TempDir(), "does-not-exist")
	cfgJSON, _ := json.Marshal(map[string]interface{}{
		"agents": map[string]interface{}{
			"activityRoots": []map[string]string{
				{"project": "alpha", "path": missingRoot},
			},
		},
	})
	writeAgentsTestSettings(t, stateDir, string(cfgJSON))
	ans, code = runAgentsJSONForTest(t, "list")
	if code != 2 || ans.Reason != reasonUnreadable || ans.Data["status"] != agentsStatusUnknown {
		t.Fatalf("unreadable root list: exit=%d reason=%q status=%v", code, ans.Reason, ans.Data["status"])
	}

	// Corrupt cli-settings.json -> explicit unknown (exit 2).
	writeAgentsTestSettings(t, stateDir, "{not valid json")
	ans, code = runAgentsJSONForTest(t, "list")
	if code != 2 || ans.Reason != reasonUnreadable || ans.Data["status"] != agentsStatusUnknown {
		t.Fatalf("corrupt settings list: exit=%d reason=%q status=%v", code, ans.Reason, ans.Data["status"])
	}
}

func TestAgentsCmd_SendReadConfirmLifecycle(t *testing.T) {
	isolateAgentsDeliverUnreachable(t)
	stateDir := t.TempDir()
	msgDir := t.TempDir()
	t.Setenv("FILEDO_STATE_DIR", stateDir)
	cfgJSON, _ := json.Marshal(map[string]interface{}{
		"agents": map[string]interface{}{
			"messagesDir": msgDir,
		},
	})
	writeAgentsTestSettings(t, stateDir, string(cfgJSON))

	// Send direct message from sender-1 to recv-1.
	sendAns, code := runAgentsJSONForTest(t, "send",
		"--kind", "attention",
		"--to-agent", "recv-1",
		"--text", "Check ticket T-42",
		"--ticket", "T-42",
		"--path", `C:\work\sample.txt`,
		"--agent-id", "sender-1",
		"--agent-name", "SenderOne",
		"--program", "cli-test",
		"--project", "proj-a",
		"--sender-ticket", "T-42",
	)
	if code != 0 || sendAns.Data["authority"] != agentMessageAuthority {
		t.Fatalf("send direct: exit=%d ans=%+v", code, sendAns)
	}
	sent := sendAns.Data["sent"].(map[string]interface{})
	directID := sent["id"].(string)

	// Send project message to proj-b.
	projAns, code := runAgentsJSONForTest(t, "send",
		"--kind", "info",
		"--to-project", "proj-b",
		"--text", "Heads up proj-b",
		"--agent-id", "sender-1",
		"--program", "cli-test",
	)
	if code != 0 {
		t.Fatalf("send project: exit=%d ans=%+v", code, projAns)
	}
	projMsgID := projAns.Data["sent"].(map[string]interface{})["id"].(string)

	// Non-addressee sees 0 messages by default, and sees them with --include-others.
	otherAns, code := runAgentsJSONForTest(t, "read", "--agent-id", "bystander", "--project", "proj-z")
	if code != 0 || int(otherAns.Numbers["messageCount"].(float64)) != 0 {
		t.Fatalf("bystander read: exit=%d numbers=%+v", code, otherAns.Numbers)
	}
	allAns, code := runAgentsJSONForTest(t, "read", "--agent-id", "bystander", "--include-others", "--no-delivery-ack")
	if code != 0 || int(allAns.Numbers["messageCount"].(float64)) != 2 {
		t.Fatalf("bystander --include-others: exit=%d numbers=%+v", code, allAns.Numbers)
	}

	// Direct addressee reads message and records delivery ack.
	recvAns, code := runAgentsJSONForTest(t, "read", "--agent-id", "recv-1", "--project", "proj-a")
	if code != 0 || int(recvAns.Numbers["messageCount"].(float64)) != 1 {
		t.Fatalf("recv-1 read: exit=%d numbers=%+v", code, recvAns.Numbers)
	}
	msgs := recvAns.Data["messages"].([]interface{})
	msg0 := msgs[0].(map[string]interface{})
	if msg0["id"] != directID || msg0["authority"] != agentMessageAuthority {
		t.Fatalf("unexpected direct message: %+v", msg0)
	}
	if len(msg0["deliveredTo"].([]interface{})) != 1 {
		t.Fatalf("expected 1 delivery receipt, got %+v", msg0["deliveredTo"])
	}

	// Confirm via --msg-id, then idempotently confirm via positional id.
	confAns, code := runAgentsJSONForTest(t, "confirm", "--msg-id", directID, "--note", "acknowledged", "--agent-id", "recv-1", "--agent-name", "ReceiverOne")
	if code != 0 || confAns.Data["alreadyConfirmed"] != false {
		t.Fatalf("first confirm: exit=%d ans=%+v", code, confAns)
	}
	conf2Ans, code := runAgentsJSONForTest(t, "confirm", directID, "--agent-id", "recv-1")
	if code != 0 || conf2Ans.Data["alreadyConfirmed"] != true {
		t.Fatalf("second confirm: exit=%d ans=%+v", code, conf2Ans)
	}

	// Confirmed message is hidden by default and shown with --include-confirmed.
	afterAns, code := runAgentsJSONForTest(t, "read", "--agent-id", "recv-1")
	if code != 0 || int(afterAns.Numbers["messageCount"].(float64)) != 0 {
		t.Fatalf("read after confirm: exit=%d numbers=%+v", code, afterAns.Numbers)
	}
	incAns, code := runAgentsJSONForTest(t, "read", "--agent-id", "recv-1", "--include-confirmed")
	if code != 0 || int(incAns.Numbers["messageCount"].(float64)) != 1 {
		t.Fatalf("read --include-confirmed: exit=%d numbers=%+v", code, incAns.Numbers)
	}

	// Sender inspects sent messages and observes deliveredTo + confirmedBy.
	sentByMe, code := runAgentsJSONForTest(t, "read", "--agent-id", "sender-1", "--sent-by-me")
	if code != 0 || int(sentByMe.Numbers["messageCount"].(float64)) != 2 {
		t.Fatalf("sent-by-me: exit=%d numbers=%+v", code, sentByMe.Numbers)
	}
	foundDirect := false
	for _, raw := range sentByMe.Data["messages"].([]interface{}) {
		m := raw.(map[string]interface{})
		if m["id"] == directID {
			foundDirect = true
			if len(m["deliveredTo"].([]interface{})) != 1 || len(m["confirmedBy"].([]interface{})) != 1 {
				t.Fatalf("sender did not see delivery+confirm: %+v", m)
			}
		} else if m["id"] == projMsgID {
			if len(m["deliveredTo"].([]interface{})) != 0 {
				t.Fatalf("project msg unexpectedly delivered: %+v", m)
			}
		}
	}
	if !foundDirect {
		t.Fatalf("direct message %s missing from --sent-by-me", directID)
	}
}

func TestAgentsCmd_SendValidationAndAuthority(t *testing.T) {
	isolateAgentsDeliverUnreachable(t)
	stateDir := t.TempDir()
	msgDir := t.TempDir()
	t.Setenv("FILEDO_STATE_DIR", stateDir)
	cfgJSON, _ := json.Marshal(map[string]interface{}{
		"agents": map[string]interface{}{
			"messagesDir": msgDir,
		},
	})
	writeAgentsTestSettings(t, stateDir, string(cfgJSON))

	badCases := [][]string{
		{},
		{"bogus"},
		{"send", "--to-agent", "a", "--text", "hi"},
		{"send", "--kind", "info", "--text", "hi"},
		{"send", "--kind", "info", "--to-agent", "a", "--to-project", "p", "--text", "hi"},
		{"send", "--kind", "info", "--to-project", "*", "--text", "hi"},
		{"send", "--kind", "pause", "--to-agent", "a", "--text", "hold"},
		{"send", "--kind", "pause", "--to-agent", "a", "--text", "hold", "--ttl-minutes", "2000"},
		{"send", "--kind", "pause", "--to-agent", "a", "--text", "hold", "--ttl-minutes", "0"},
		{"send", "--kind", "info", "--to-agent", "a", "--text", "   "},
		{"send", "--kind", "info", "--to-agent", "a", "--text", "hi", "--unknown-flag"},
		{"list", "--state", "unknown"},
		{"confirm"},
		{"confirm", "id1", "--msg-id", "id2"},
	}
	for _, tc := range badCases {
		ans, code := runAgentsJSONForTest(t, tc...)
		if code != 10 || ans.Reason != reasonBadArgument {
			t.Errorf("args=%v: exit=%d reason=%q, want 10/bad-argument", tc, code, ans.Reason)
		}
	}

	out, code := runAgentsTextForTest(t, "send",
		"--kind", "stop",
		"--to-agent", "worker-2",
		"--text", "Stop editing",
		"--agent-id", "coord-1",
		"--agent-name", "CoordOne",
		"--program", "cli-test",
	)
	if code != 0 {
		t.Fatalf("text send exit=%d out=%q", code, out)
	}
	if !strings.Contains(out, "authority=agent") || !strings.Contains(out, "not owner") || !strings.Contains(out, "CoordOne") || !strings.Contains(out, "coord-1") {
		t.Fatalf("plain-text send missing authority/sender identity: %q", out)
	}

	readOut, code := runAgentsTextForTest(t, "read", "--agent-id", "worker-2")
	if code != 0 {
		t.Fatalf("text read exit=%d out=%q", code, readOut)
	}
	if !strings.Contains(readOut, "authority=agent") || !strings.Contains(readOut, "not owner") || !strings.Contains(readOut, "CoordOne") {
		t.Fatalf("plain-text read missing authority/sender identity: %q", readOut)
	}
}

func TestAgentsCmd_SecretRedactionAndNoHist(t *testing.T) {
	isolateAgentsDeliverUnreachable(t)
	stateDir := t.TempDir()
	msgDir := t.TempDir()
	t.Setenv("FILEDO_STATE_DIR", stateDir)
	cfgJSON, _ := json.Marshal(map[string]interface{}{
		"agents": map[string]interface{}{
			"messagesDir": msgDir,
		},
	})
	writeAgentsTestSettings(t, stateDir, string(cfgJSON))

	secret := "sk_" + "live_SUPERSECRETTOKENVALUE123456"
	rawText := "Bearer " + secret + " rotated"
	ans, code := runAgentsJSONForTest(t, "send",
		"--kind", "attention",
		"--to-agent", "recv-9",
		"--text", rawText,
		"--agent-id", "sender-9",
	)
	if code != 0 {
		t.Fatalf("send secret: exit=%d ans=%+v", code, ans)
	}
	sent := ans.Data["sent"].(map[string]interface{})
	if strings.Contains(sent["text"].(string), secret) {
		t.Fatalf("JSON answer leaked secret: %q", sent["text"])
	}
	path := ans.Data["path"].(string)
	diskBytes, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	if strings.Contains(string(diskBytes), secret) {
		t.Fatalf("message file on disk leaked secret: %s", string(diskBytes))
	}

	redactedArgs := redactAgentsRawArgs([]string{"send", "--text", rawText, "--note=Bearer " + secret})
	for _, a := range redactedArgs {
		if strings.Contains(a, secret) {
			t.Fatalf("redactAgentsRawArgs leaked secret: %v", redactedArgs)
		}
	}

	// Confirm nohist prevented creating history.json inside FILEDO_STATE_DIR.
	if _, err := os.Stat(filepath.Join(stateDir, "history.json")); err == nil {
		t.Fatalf("history.json should not be created when nohist is passed")
	}
}

func TestAgentsCmd_UnconfiguredAndUnreadableMessageStore(t *testing.T) {
	stateDir := t.TempDir()
	t.Setenv("FILEDO_STATE_DIR", stateDir)

	for _, args := range [][]string{
		{"send", "--kind", "info", "--to-agent", "a", "--text", "hi", "--agent-id", "s"},
		{"read", "--agent-id", "a"},
		{"confirm", "msg-1", "--agent-id", "a"},
	} {
		ans, code := runAgentsJSONForTest(t, args...)
		if code != 2 || ans.Reason != reasonNotConfigured || ans.Data["status"] != agentsStatusNotConfigured {
			t.Errorf("unconfigured %v: exit=%d reason=%q status=%v", args, code, ans.Reason, ans.Data["status"])
		}
	}

	fileAsDir := filepath.Join(t.TempDir(), "not-a-dir")
	if err := os.WriteFile(fileAsDir, []byte("x"), 0o600); err != nil {
		t.Fatal(err)
	}
	cfgJSON, _ := json.Marshal(map[string]interface{}{
		"agents": map[string]interface{}{
			"messagesDir": fileAsDir,
		},
	})
	writeAgentsTestSettings(t, stateDir, string(cfgJSON))

	for _, args := range [][]string{
		{"send", "--kind", "info", "--to-agent", "a", "--text", "hi", "--agent-id", "s"},
		{"read", "--agent-id", "a"},
		{"confirm", "msg-1", "--agent-id", "a"},
	} {
		ans, code := runAgentsJSONForTest(t, args...)
		if code != 2 || ans.Reason != reasonUnreadable || ans.Data["status"] != agentsStatusUnknown {
			t.Errorf("unreadable %v: exit=%d reason=%q status=%v", args, code, ans.Reason, ans.Data["status"])
		}
	}
}

func TestAgentsCmd_CrossCuttingFlagsRefused(t *testing.T) {
	stateDir := t.TempDir()
	t.Setenv("FILEDO_STATE_DIR", stateDir)

	for _, args := range [][]string{
		{"--dry-run", "list"},
		{"--plan-out", filepath.Join(stateDir, "p.json"), "list"},
		{"--atomic", "list"},
	} {
		ans, code := runAgentsJSONForTest(t, args...)
		if code != 10 {
			t.Errorf("cross-cutting %v: exit=%d ans=%+v, want exit 10", args, code, ans)
		}
	}
}

func TestAgentsCmd_HelpAndPublicProductHygiene(t *testing.T) {
	q, ok := extractCommandHelpQuery([]string{"agents", "send", "--help"})
	if !ok || strings.Join(q, " ") != "agents send" {
		t.Fatalf("extractCommandHelpQuery(agents send --help) = (%v, %v)", q, ok)
	}
	for _, query := range [][]string{
		{"agents", "list"},
		{"agents", "send"},
		{"agents", "read"},
		{"agents", "confirm"},
		{"agents", "ask"},
		{"agents", "answer"},
		{"agents", "exchanges"},
	} {
		text, found := renderHelpForQuery(query)
		if !found || !strings.Contains(text, "filedo "+strings.Join(query, " ")) {
			t.Errorf("renderHelpForQuery(%v): found=%v text=%q", query, found, text)
		}
	}

	raw, err := os.ReadFile("agents_cmd.go")
	if err != nil {
		t.Fatal(err)
	}
	src := strings.ToLower(string(raw))
	for _, forbidden := range []string{"sza-unified-rules", "agent-chat.ps1", "pqshell", `p:\web`, `c:\users\`} {
		if strings.Contains(src, forbidden) {
			t.Errorf("agents_cmd.go contains forbidden local/canon token %q", forbidden)
		}
	}
}

func TestAgentsCmd_SendLiveDeliveryAndReadVia(t *testing.T) {
	stateDir := t.TempDir()
	msgDir := t.TempDir()
	t.Setenv("FILEDO_STATE_DIR", stateDir)
	cfgJSON, _ := json.Marshal(map[string]interface{}{
		"agents": map[string]interface{}{
			"messagesDir": msgDir,
		},
	})

	// Part 1: unreachable host yields store-pending outcome in JSON and text.
	isolateAgentsDeliverUnreachable(t)
	writeAgentsTestSettings(t, stateDir, string(cfgJSON))

	pendAns, code := runAgentsJSONForTest(t, "send",
		"--kind", "info",
		"--to-agent", "offline-recv",
		"--text", "Stored pending",
		"--agent-id", "sender-1",
	)
	if code != 0 {
		t.Fatalf("send pending JSON: exit=%d ans=%+v", code, pendAns)
	}
	pendDel := pendAns.Data["delivery"].([]interface{})
	if len(pendDel) != 1 || pendDel[0].(map[string]interface{})["channel"] != agentDeliveryChannelStorePending {
		t.Fatalf("expected store-pending outcome, got %+v", pendDel)
	}
	pendText, code := runAgentsTextForTest(t, "send",
		"--kind", "info",
		"--to-agent", "offline-recv",
		"--text", "Stored pending text",
		"--agent-id", "sender-1",
	)
	if code != 0 || !strings.Contains(pendText, "channel=store-pending") {
		t.Fatalf("send pending text missing delivery outcome: exit=%d out=%q", code, pendText)
	}

	// Reading the pending message records via=read and prints it.
	readPendText, code := runAgentsTextForTest(t, "read", "--agent-id", "offline-recv")
	if code != 0 || !strings.Contains(readPendText, "offline-recv(via=read)") {
		t.Fatalf("read pending text missing via=read: exit=%d out=%q", code, readPendText)
	}

	// Part 2: live session host push yields session-host delivery and via=session-host on read.
	env := startSessionCmdTestHost(t, stateDir, map[string]any{
		"enabled": true,
		"profiles": map[string]any{
			"worker": helperSessionProfileMap(),
		},
	})
	// Rewrite cli-settings.json keeping both sessions and agents.messagesDir.
	combinedJSON, _ := json.Marshal(map[string]any{
		"sessions": map[string]any{
			"enabled": true,
			"profiles": map[string]any{
				"worker": helperSessionProfileMap(),
			},
		},
		"agents": map[string]any{
			"messagesDir": msgDir,
		},
	})
	writeAgentsTestSettings(t, stateDir, string(combinedJSON))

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
	sess, err := client.Start(context.Background(), sessionhost.StartRequest{
		Profile: "worker",
		AgentID: "live-recv",
	}, "owner", sessionhost.SenderRoleOwner)
	if err != nil {
		t.Fatalf("start live session: %v", err)
	}
	t.Cleanup(func() { _, _ = client.Stop(context.Background(), sess.ID, 200*time.Millisecond) })

	oldFactory := agentsDeliverClientFactory
	t.Cleanup(func() { agentsDeliverClientFactory = oldFactory })
	agentsDeliverClientFactory = func() (*sessionhost.Client, error) {
		return client, nil
	}

	liveAns, code := runAgentsJSONForTest(t, "send",
		"--kind", "attention",
		"--to-agent", "live-recv",
		"--text", "Live ping",
		"--agent-id", "sender-live",
	)
	if code != 0 {
		t.Fatalf("live send JSON: exit=%d ans=%+v", code, liveAns)
	}
	liveDel := liveAns.Data["delivery"].([]interface{})
	if len(liveDel) != 1 {
		t.Fatalf("expected 1 live delivery outcome, got %+v", liveDel)
	}
	d0 := liveDel[0].(map[string]interface{})
	if d0["channel"] != agentDeliveryChannelSessionHost || d0["status"] != sessionhost.DeliverStatusDelivered || d0["via"] != sessionhost.DeliveryViaSessionHost || d0["sessionId"] != sess.ID {
		t.Fatalf("unexpected live delivery outcome: %+v", d0)
	}
	liveMsgID := liveAns.Data["sent"].(map[string]interface{})["id"].(string)

	liveText, code := runAgentsTextForTest(t, "send",
		"--kind", "info",
		"--to-agent", "live-recv",
		"--text", "Live ping text",
		"--agent-id", "sender-live",
	)
	if code != 0 || !strings.Contains(liveText, "channel=session-host") || !strings.Contains(liveText, "via=session-host") || !strings.Contains(liveText, "session="+sess.ID) {
		t.Fatalf("live send text missing delivery details: exit=%d out=%q", code, liveText)
	}

	// Confirm the first live message so both deliveredTo (with via=session-host) and confirmedBy appear.
	_, code = runAgentsJSONForTest(t, "confirm", liveMsgID, "--agent-id", "live-recv")
	if code != 0 {
		t.Fatalf("confirm live message failed: exit=%d", code)
	}
	readLiveAns, code := runAgentsJSONForTest(t, "read", "--agent-id", "sender-live", "--sent-by-me")
	if code != 0 {
		t.Fatalf("read sent-by-me JSON failed: exit=%d ans=%+v", code, readLiveAns)
	}
	foundLive := false
	for _, raw := range readLiveAns.Data["messages"].([]interface{}) {
		m := raw.(map[string]interface{})
		if m["id"] == liveMsgID {
			foundLive = true
			delList := m["deliveredTo"].([]interface{})
			if len(delList) != 1 || delList[0].(map[string]interface{})["via"] != sessionhost.DeliveryViaSessionHost {
				t.Fatalf("expected deliveredTo via=session-host, got %+v", delList)
			}
			if len(m["confirmedBy"].([]interface{})) != 1 {
				t.Fatalf("expected confirmedBy entry, got %+v", m["confirmedBy"])
			}
		}
	}
	if !foundLive {
		t.Fatalf("live message %s missing from sent-by-me", liveMsgID)
	}
	readLiveText, code := runAgentsTextForTest(t, "read", "--agent-id", "sender-live", "--sent-by-me")
	if code != 0 || !strings.Contains(readLiveText, "live-recv(via=session-host)") || !strings.Contains(readLiveText, "confirmed=1 [live-recv]") {
		t.Fatalf("read sent-by-me text missing via/confirmed: exit=%d out=%q", code, readLiveText)
	}
}

func TestAgentsCmd_AskAnswerExchangesLifecycle(t *testing.T) {
	isolateAgentsDeliverUnreachable(t)
	stateDir := t.TempDir()
	msgDir := t.TempDir()
	t.Setenv("FILEDO_STATE_DIR", stateDir)
	cfgJSON, _ := json.Marshal(map[string]interface{}{
		"agents": map[string]interface{}{
			"messagesDir": msgDir,
			"qaMaxRounds": 2,
		},
	})
	writeAgentsTestSettings(t, stateDir, string(cfgJSON))

	// Round 1 ask.
	q1Ans, code := runAgentsJSONForTest(t, "ask",
		"--to-agent", "agent-ans",
		"--ticket", "T-55",
		"--text", "First question?",
		"--agent-id", "agent-ask",
		"--agent-name", "Asker",
		"--program", "cli-test",
		"--project", "proj-q",
		"--sender-ticket", "T-55",
	)
	if code != 0 || q1Ans.Data["authority"] != agentMessageAuthority {
		t.Fatalf("ask round 1 failed: exit=%d ans=%+v", code, q1Ans)
	}
	ex1 := q1Ans.Data["exchange"].(map[string]interface{})
	exID := ex1["id"].(string)
	if ex1["status"] != agentExchangeStatusOpen || int(ex1["maxRounds"].(float64)) != 2 || int(ex1["roundsUsed"].(float64)) != 0 {
		t.Fatalf("unexpected exchange after q1: %+v", ex1)
	}
	if len(q1Ans.Data["delivery"].([]interface{})) != 1 {
		t.Fatalf("expected delivery outcome on ask: %+v", q1Ans.Data["delivery"])
	}

	// Open filter finds it; closed filter does not.
	openList, code := runAgentsJSONForTest(t, "exchanges", "--ticket", "t-55", "--status", "open")
	if code != 0 || int(openList.Numbers["exchangeCount"].(float64)) != 1 {
		t.Fatalf("exchanges --status open: exit=%d ans=%+v", code, openList)
	}
	closedEmpty, code := runAgentsJSONForTest(t, "exchanges", "--ticket", "T-55", "--status", "closed")
	if code != 0 || int(closedEmpty.Numbers["exchangeCount"].(float64)) != 0 {
		t.Fatalf("exchanges --status closed (before close): exit=%d ans=%+v", code, closedEmpty)
	}

	// Round 1 answer.
	a1Ans, code := runAgentsJSONForTest(t, "answer",
		"--exchange", exID,
		"--text", "First answer.",
		"--agent-id", "agent-ans",
		"--agent-name", "Responder",
		"--program", "cli-test",
	)
	if code != 0 {
		t.Fatalf("answer round 1 failed: exit=%d ans=%+v", code, a1Ans)
	}
	ex1a := a1Ans.Data["exchange"].(map[string]interface{})
	if ex1a["status"] != agentExchangeStatusOpen || int(ex1a["roundsUsed"].(float64)) != 1 {
		t.Fatalf("unexpected exchange after a1: %+v", ex1a)
	}

	// Round 2 ask (text output) and answer (auto-closes at round-limit).
	q2Text, code := runAgentsTextForTest(t, "ask",
		"--exchange", exID,
		"--ticket", "T-55",
		"--text", "Second question?",
		"--agent-id", "agent-ask",
	)
	if code != 0 || !strings.Contains(q2Text, "Asked "+exID+" round 2/2") || !strings.Contains(q2Text, "channel=store-pending") {
		t.Fatalf("ask round 2 text unexpected: exit=%d out=%q", code, q2Text)
	}
	a2Text, code := runAgentsTextForTest(t, "answer",
		"--exchange", exID,
		"--text", "Final answer.",
		"--agent-id", "agent-ans",
	)
	if code != 0 || !strings.Contains(a2Text, "closed (round-limit)") || !strings.Contains(a2Text, "rounds=2/2") {
		t.Fatalf("answer round 2 text unexpected: exit=%d out=%q", code, a2Text)
	}

	// Round 3 past limit is refused (exit 10).
	_, code = runAgentsJSONForTest(t, "ask",
		"--exchange", exID,
		"--ticket", "T-55",
		"--text", "Too late?",
		"--agent-id", "agent-ask",
	)
	if code != 10 {
		t.Fatalf("expected exit 10 past round limit, got %d", code)
	}

	// Exchanges --id and --status closed return full transcript in JSON and text.
	closedList, code := runAgentsJSONForTest(t, "exchanges", "--id", exID, "--status", "closed")
	if code != 0 || int(closedList.Numbers["exchangeCount"].(float64)) != 1 {
		t.Fatalf("exchanges --id closed: exit=%d ans=%+v", code, closedList)
	}
	exText, code := runAgentsTextForTest(t, "exchanges", "--id", exID)
	if code != 0 || !strings.Contains(exText, "[closed] "+exID) || !strings.Contains(exText, "closeReason=round-limit") || !strings.Contains(exText, "Final answer.") {
		t.Fatalf("exchanges text unexpected: exit=%d out=%q", code, exText)
	}

	// Bad arguments return exit 10/bad-argument.
	badCases := [][]string{
		{"ask", "--to-agent", "b", "--text", "q"},
		{"ask", "--to-agent", "b", "--ticket", "T-1"},
		{"ask", "--ticket", "T-1", "--text", "q"},
		{"ask", "--to-agent", "b", "--ticket", "T-1", "--text", "q", "--max-rounds", "0"},
		{"ask", "--to-agent", "b", "--ticket", "T-1", "--text", "q", "--max-rounds", "-1"},
		{"ask", "extra", "--to-agent", "b", "--ticket", "T-1", "--text", "q"},
		{"answer", "--text", "a"},
		{"answer", "--exchange", exID},
		{"answer", "extra", "--exchange", exID, "--text", "a"},
		{"exchanges", "--status", "bogus"},
		{"exchanges", "extra"},
		{"exchanges", "--unknown-flag"},
	}
	for _, tc := range badCases {
		ans, c := runAgentsJSONForTest(t, tc...)
		if c != 10 || ans.Reason != reasonBadArgument {
			t.Errorf("bad QA args %v: exit=%d reason=%q, want 10/bad-argument", tc, c, ans.Reason)
		}
	}

	// Secret redaction on ask and answer (JSON, exchange file, message file) and nohist.
	secret := "sk_" + "live_QASECRETTOKENVALUE987654321"
	rawSecret := "Bearer " + secret
	askSecAns, code := runAgentsJSONForTest(t, "ask",
		"--to-agent", "sec-ans",
		"--ticket", "T-SEC",
		"--text", rawSecret,
		"--agent-id", "sec-ask",
	)
	if code != 0 {
		t.Fatalf("ask secret failed: exit=%d ans=%+v", code, askSecAns)
	}
	secExID := askSecAns.Data["exchange"].(map[string]interface{})["id"].(string)
	secExPath := askSecAns.Data["path"].(string)
	if strings.Contains(askSecAns.Data["sent"].(map[string]interface{})["text"].(string), secret) {
		t.Fatalf("ask JSON leaked secret")
	}
	if b, err := os.ReadFile(secExPath); err != nil || strings.Contains(string(b), secret) {
		t.Fatalf("exchange file leaked secret or unreadable: err=%v", err)
	}
	ansSecAns, code := runAgentsJSONForTest(t, "answer",
		"--exchange", secExID,
		"--text", rawSecret,
		"--agent-id", "sec-ans",
	)
	if code != 0 {
		t.Fatalf("answer secret failed: exit=%d ans=%+v", code, ansSecAns)
	}
	if strings.Contains(ansSecAns.Data["sent"].(map[string]interface{})["text"].(string), secret) {
		t.Fatalf("answer JSON leaked secret")
	}
	if b, err := os.ReadFile(secExPath); err != nil || strings.Contains(string(b), secret) {
		t.Fatalf("updated exchange file leaked secret or unreadable: err=%v", err)
	}
	if _, err := os.Stat(filepath.Join(stateDir, "history.json")); err == nil {
		t.Fatalf("history.json should not be created when nohist is passed")
	}
}
