//go:build windows

package sessionhost

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"testing"
	"time"

	"filedo/statedir"
)

func writeMessageFileForWatcher(t *testing.T, messagesDir string, at time.Time, msg deliverMessageFile) string {
	t.Helper()
	dir := filepath.Join(messagesDir, "messages")
	if err := os.MkdirAll(dir, 0o700); err != nil {
		t.Fatalf("mkdir messages: %v", err)
	}
	stamp := fmt.Sprintf("%s%03dZ", at.UTC().Format("20060102T150405"), at.UTC().Nanosecond()/1_000_000)
	name := fmt.Sprintf("%s_%s_%s_%s_%s.json", stamp, msg.Kind, msg.Target.Type, sanitizeAgentFileToken(msg.Target.Value), msg.ID)
	data, err := json.Marshal(msg)
	if err != nil {
		t.Fatalf("marshal msg: %v", err)
	}
	p := filepath.Join(dir, name)
	if err := os.WriteFile(p, data, 0o600); err != nil {
		t.Fatalf("write msg: %v", err)
	}
	return p
}

func readAckFile(t *testing.T, path string) deliverAckRecord {
	t.Helper()
	raw, err := os.ReadFile(path)
	if err != nil {
		t.Fatalf("read ack %s: %v", path, err)
	}
	var ack deliverAckRecord
	if err := json.Unmarshal(raw, &ack); err != nil {
		t.Fatalf("unmarshal ack %s: %v", path, err)
	}
	return ack
}

func waitForOutputSubstring(t *testing.T, c *Client, sessID, substr string, timeout time.Duration) string {
	t.Helper()
	deadline := time.Now().Add(timeout)
	for time.Now().Before(deadline) {
		ctx, cancel := context.WithTimeout(context.Background(), 2*time.Second)
		out, err := c.Output(ctx, IPCOutputParams{ID: sessID, Offset: 0, MaxBytes: 65536})
		cancel()
		if err == nil && strings.Contains(out.Data, substr) {
			return out.Data
		}
		time.Sleep(25 * time.Millisecond)
	}
	ctx, cancel := context.WithTimeout(context.Background(), 2*time.Second)
	out, _ := c.Output(ctx, IPCOutputParams{ID: sessID, Offset: 0, MaxBytes: 65536})
	cancel()
	t.Fatalf("timed out waiting for %q in session %s output; got:\n%s", substr, sessID, out.Data)
	return ""
}

func waitForClientState(t *testing.T, c *Client, sessID string, want State, timeout time.Duration) IPCStatusResult {
	t.Helper()
	deadline := time.Now().Add(timeout)
	for time.Now().Before(deadline) {
		ctx, cancel := context.WithTimeout(context.Background(), 2*time.Second)
		st, err := c.Status(ctx, sessID)
		cancel()
		if err == nil && st.Session.State == want {
			return st
		}
		time.Sleep(20 * time.Millisecond)
	}
	ctx, cancel := context.WithTimeout(context.Background(), 2*time.Second)
	st, _ := c.Status(ctx, sessID)
	cancel()
	t.Fatalf("timed out waiting for session %s state %q; got %q", sessID, want, st.Session.State)
	return IPCStatusResult{}
}

func newClaudeDeliverHost(t *testing.T, extraClaudeArgs ...string) (stateDir, messagesDir string, host *Host, client *Client) {
	t.Helper()
	stateDir = t.TempDir()
	messagesDir = filepath.Join(t.TempDir(), "msgs")
	t.Setenv(statedir.EnvOverride, stateDir)
	args := []string{"-test.run=^TestHelperProcess$"}
	if len(extraClaudeArgs) > 0 {
		args = append(args, "--")
		args = append(args, extraClaudeArgs...)
	}
	writeTestSettings(t, stateDir, map[string]any{
		"enabled":     true,
		"maxSessions": 6,
		"maxDepth":    2,
		"profiles": map[string]any{
			"claude": map[string]any{
				"program":  os.Args[0],
				"args":     args,
				"protocol": string(ProtocolClaudeStreamJSON),
				"envAllow": []string{helperEnvVar, "FILEDO_AGENT_ID", "CUSTOM_PROJ", "CUSTOM_TICKET", "API_KEY"},
			},
		},
	})
	pipe, mutex := uniqueIPCNames(t)
	host, _, _ = startTestHost(t, HostOptions{
		PipePath:            pipe,
		MutexName:           mutex,
		SessionsDir:         filepath.Join(stateDir, "sessions"),
		MessagesDir:         messagesDir,
		WatcherPollInterval: 40 * time.Millisecond,
	})
	client = testClient(t, pipe, mutex, filepath.Join(stateDir, "sessions"))
	return stateDir, messagesDir, host, client
}

func TestDeliver_SessionIdentityAndTargeting(t *testing.T) {
	stateDir := t.TempDir()
	sessionsDir := filepath.Join(stateDir, "sessions")
	messagesDir := filepath.Join(t.TempDir(), "msgs")
	t.Setenv(statedir.EnvOverride, stateDir)

	cfgData := []byte(`{
		"agents": {
			"messagesDir": "` + filepath.ToSlash(messagesDir) + `",
			"idEnv": ["CUSTOM_AGENT_ID", "FILEDO_AGENT_ID"],
			"projectEnv": "CUSTOM_PROJECT",
			"ticketEnv": "CUSTOM_TICKET"
		},
		"sessions": {
			"enabled": true,
			"maxSessions": 4,
			"profiles": {
				"worker": {
					"program": "worker.exe",
					"protocol": "raw-stdio",
					"envAllow": ["CUSTOM_AGENT_ID", "CUSTOM_PROJECT", "CUSTOM_TICKET"]
				}
			}
		}
	}`)
	cfg, err := ParseConfig(cfgData, "cli-settings.json")
	if err != nil {
		t.Fatalf("ParseConfig failed: %v", err)
	}
	if cfg.AgentsMessagesDir == "" || len(cfg.AgentsIDEnv) != 2 || cfg.AgentsProjectEnv != "CUSTOM_PROJECT" || cfg.AgentsTicketEnv != "CUSTOM_TICKET" {
		t.Fatalf("unexpected agents config parsed: %+v", cfg)
	}

	vs, err := ValidateStart(cfg, StartRequest{
		Profile: "worker",
		Env: map[string]string{
			"CUSTOM_AGENT_ID": "env-agent-1",
			"CUSTOM_PROJECT":  "ProjAlpha",
			"CUSTOM_TICKET":   "TKT-42",
		},
		CallerEnv: []string{},
	}, 0)
	if err != nil {
		t.Fatalf("ValidateStart failed: %v", err)
	}
	if vs.AgentID != "env-agent-1" || vs.Project != "ProjAlpha" || vs.Ticket != "TKT-42" {
		t.Fatalf("unexpected defaulted identity: agent=%q proj=%q ticket=%q", vs.AgentID, vs.Project, vs.Ticket)
	}

	// Control characters rejected.
	if _, err := ValidateStart(cfg, StartRequest{Profile: "worker", AgentID: "bad\nid", CallerEnv: []string{}}, 0); RefusalReasonOf(err) != ReasonInvalidInput {
		t.Fatalf("expected ReasonInvalidInput for bad agentId, got %v", err)
	}

	// SessionInfo redaction covers identity and pause fields.
	info := SessionInfo{
		ID:          "sess-1",
		AgentID:     "agent-with-secret-val",
		Project:     "proj-secret-val",
		Ticket:      "tkt-secret-val",
		PauseMsgID:  "msg-secret-val",
		PauseSender: "sender-secret-val",
	}.Redacted("secret-val")
	raw, _ := json.Marshal(info)
	if strings.Contains(string(raw), "secret-val") {
		t.Fatalf("SessionInfo.Redacted leaked secret: %s", string(raw))
	}

	// Start a real session with explicit identity and verify ProviderSessionID fallback match.
	writeTestSettings(t, stateDir, map[string]any{
		"enabled":     true,
		"maxSessions": 4,
		"profiles": map[string]any{
			"claude": map[string]any{
				"program":  os.Args[0],
				"args":     []string{"-test.run=^TestHelperProcess$", "--", "--session-id", "prov-sid-77"},
				"protocol": string(ProtocolClaudeStreamJSON),
				"envAllow": []string{helperEnvVar, "FILEDO_AGENT_ID"},
			},
		},
	})
	pipe, mutex := uniqueIPCNames(t)
	startTestHost(t, HostOptions{PipePath: pipe, MutexName: mutex, SessionsDir: sessionsDir, MessagesDir: messagesDir})
	client := testClient(t, pipe, mutex, sessionsDir)
	ctx := context.Background()

	sDefault, err := client.Start(ctx, StartRequest{
		Profile: "claude",
		Env:     map[string]string{helperEnvVar: "claude-fake"},
		Project: "AlphaProj",
		Ticket:  "TASK-99",
	}, "owner", SenderRoleOwner)
	if err != nil {
		t.Fatalf("Start sDefault failed: %v", err)
	}
	if sDefault.AgentID != sDefault.ID {
		t.Fatalf("default AgentID = %q, want session ID %q", sDefault.AgentID, sDefault.ID)
	}

	// Match via ProviderSessionID exact, project case-insensitive, ticket case-insensitive.
	now := time.Now().UTC()
	resProv, err := client.Deliver(ctx, IPCDeliverParams{
		MessagesDir: messagesDir,
		MsgID:       "msg-prov-1",
		At:          now.Format(time.RFC3339Nano),
		Kind:        "info",
		TargetType:  "agent",
		TargetValue: "prov-sid-77",
		SenderID:    "peer-1",
		Authority:   "agent",
		Text:        "hello via provider id",
	})
	if err != nil || resProv.Matched != 1 || resProv.Delivered != 1 || resProv.Outcomes[0].ReceiverID != "prov-sid-77" {
		t.Fatalf("provider match Deliver failed: res=%+v err=%v", resProv, err)
	}
	resProj, err := client.Deliver(ctx, IPCDeliverParams{
		MessagesDir: messagesDir,
		MsgID:       "msg-proj-1",
		At:          now.Format(time.RFC3339Nano),
		Kind:        "info",
		TargetType:  "project",
		TargetValue: "alphaproj",
		SenderID:    "peer-1",
		Authority:   "agent",
		Text:        "hello via project",
	})
	if err != nil || resProj.Matched != 1 || resProj.Delivered != 1 {
		t.Fatalf("project match Deliver failed: res=%+v err=%v", resProj, err)
	}
	resTkt, err := client.Deliver(ctx, IPCDeliverParams{
		MessagesDir: messagesDir,
		MsgID:       "msg-tkt-1",
		At:          now.Format(time.RFC3339Nano),
		Kind:        "attention",
		TargetType:  "ticket",
		TargetValue: "task-99",
		SenderID:    "peer-1",
		Authority:   "agent",
		Text:        "hello via ticket",
	})
	if err != nil || resTkt.Matched != 1 || resTkt.Delivered != 1 {
		t.Fatalf("ticket match Deliver failed: res=%+v err=%v", resTkt, err)
	}
}

func TestDeliver_WorkingAndWaitingSessions(t *testing.T) {
	_, messagesDir, _, client := newClaudeDeliverHost(t, "--replay-user-messages", "--session-id", "prov-work-1")
	ctx := context.Background()

	// Start a session that enters a HOLD working turn.
	secret := "sk-live-secret-token-99999"
	sess, err := client.Start(ctx, StartRequest{
		Profile: "claude",
		Prompt:  "HOLD work",
		AgentID: "agent-live-1",
		Project: "DemoProj",
		Ticket:  "T-10",
		Env: map[string]string{
			helperEnvVar: "claude-fake",
			"API_KEY":    secret,
		},
	}, "owner", SenderRoleOwner)
	if err != nil {
		t.Fatalf("Start failed: %v", err)
	}
	waitForOutputSubstring(t, client, sess.ID, "TOOL_START:", 3*time.Second)

	// Working-session delivery without hook (mid_turn on --replay-user-messages).
	now := time.Now().UTC()
	res, err := client.Deliver(ctx, IPCDeliverParams{
		MessagesDir: messagesDir,
		MsgID:       "msg-work-1",
		At:          now.Format(time.RFC3339Nano),
		Kind:        "attention",
		TargetType:  "agent",
		TargetValue: "agent-live-1",
		SenderID:    "sender-alpha",
		SenderName:  "Alpha",
		Authority:   "agent",
		Ticket:      "T-10",
		Paths:       []string{"pkg/a.go"},
		Text:        "check status " + secret,
	})
	if err != nil {
		t.Fatalf("Deliver to working session failed: %v", err)
	}
	if !res.HostRunning || res.Matched != 1 || res.Delivered != 1 || len(res.Outcomes) != 1 {
		t.Fatalf("unexpected Deliver result: %+v", res)
	}
	o := res.Outcomes[0]
	if o.Status != DeliverStatusDelivered || o.Via != DeliveryViaSessionHost || o.DeliveryMode != DeliveryMidTurn {
		t.Fatalf("unexpected outcome: %+v", o)
	}
	ack := readAckFile(t, o.AckPath)
	if ack.Schema != 1 || ack.Via != "session-host" || ack.State != "delivered" || ack.ReceiverID != "agent-live-1" {
		t.Fatalf("unexpected ack record: %+v", ack)
	}

	out := waitForOutputSubstring(t, client, sess.ID, "msgId=msg-work-1", 3*time.Second)
	if strings.Contains(out, secret) {
		t.Fatalf("secret leaked into session output: %s", out)
	}
	for _, want := range []string{"Alpha (sender-alpha)", "authority=agent", "non-authority notice", "ticket=T-10", "paths=pkg/a.go"} {
		if !strings.Contains(out, want) {
			t.Fatalf("delivered output missing %q:\n%s", want, out)
		}
	}

	// Wait for HOLD turn to finish -> waiting_input, then deliver info to wake a new turn.
	waitForClientState(t, client, sess.ID, StateWaitingInput, 3*time.Second)
	resWake, err := client.Deliver(ctx, IPCDeliverParams{
		MessagesDir: messagesDir,
		MsgID:       "msg-wake-1",
		At:          time.Now().UTC().Format(time.RFC3339Nano),
		Kind:        "info",
		TargetType:  "agent",
		TargetValue: "agent-live-1",
		SenderID:    "sender-beta",
		Authority:   "agent",
		Text:        "wake up now",
	})
	if err != nil || resWake.Delivered != 1 || resWake.Outcomes[0].DeliveryMode != DeliveryImmediate {
		t.Fatalf("waiting-session wake failed: res=%+v err=%v", resWake, err)
	}
	waitForOutputSubstring(t, client, sess.ID, "REPLY:[Message from agent \\\"sender-beta\\\" (not the owner)]: [info | msgId=msg-wake-1", 3*time.Second)
}

func TestDeliver_StopInterruptsWorkingSession(t *testing.T) {
	_, messagesDir, _, client := newClaudeDeliverHost(t)
	ctx := context.Background()

	sess, err := client.Start(ctx, StartRequest{
		Profile: "claude",
		Prompt:  "WAIT_CANCEL work",
		AgentID: "agent-stop-1",
		Env:     map[string]string{helperEnvVar: "claude-fake"},
	}, "owner", SenderRoleOwner)
	if err != nil {
		t.Fatalf("Start failed: %v", err)
	}
	waitForOutputSubstring(t, client, sess.ID, "TOOL_START:", 3*time.Second)

	res, err := client.Deliver(ctx, IPCDeliverParams{
		MessagesDir: messagesDir,
		MsgID:       "msg-stop-1",
		At:          time.Now().UTC().Format(time.RFC3339Nano),
		Kind:        "stop",
		TargetType:  "agent",
		TargetValue: "agent-stop-1",
		SenderID:    "watcher-1",
		Authority:   "agent",
		Text:        "halt this task",
	})
	if err != nil || res.Delivered != 1 {
		t.Fatalf("Deliver stop failed: res=%+v err=%v", res, err)
	}
	if !res.Outcomes[0].Interrupted || res.Outcomes[0].Via != DeliveryViaSessionHost {
		t.Fatalf("expected interrupted=true via=session-host, got %+v", res.Outcomes[0])
	}
	waitForOutputSubstring(t, client, sess.ID, "msgId=msg-stop-1", 3*time.Second)
}

func TestDeliver_PauseValidationAutoResumeAndExtend(t *testing.T) {
	_, messagesDir, _, client := newClaudeDeliverHost(t)
	ctx := context.Background()

	// Validation rejections.
	now := time.Now().UTC()
	badCases := []struct {
		name   string
		params IPCDeliverParams
	}{
		{
			name: "missing_expiresAt",
			params: IPCDeliverParams{
				MessagesDir: messagesDir, MsgID: "bad-1", At: now.Format(time.RFC3339Nano),
				Kind: "pause", TargetType: "agent", TargetValue: "x", SenderID: "s", Authority: "agent", Text: "hold",
			},
		},
		{
			name: "expired_in_past",
			params: IPCDeliverParams{
				MessagesDir: messagesDir, MsgID: "bad-2", At: now.Add(-10 * time.Minute).Format(time.RFC3339Nano),
				Kind: "pause", TargetType: "agent", TargetValue: "x", SenderID: "s", Authority: "agent", Text: "hold",
				ExpiresAt: now.Add(-1 * time.Minute).Format(time.RFC3339Nano),
			},
		},
		{
			name: "exceeds_24h",
			params: IPCDeliverParams{
				MessagesDir: messagesDir, MsgID: "bad-3", At: now.Format(time.RFC3339Nano),
				Kind: "pause", TargetType: "agent", TargetValue: "x", SenderID: "s", Authority: "agent", Text: "hold",
				ExpiresAt: now.Add(25 * time.Hour).Format(time.RFC3339Nano),
			},
		},
		{
			name: "owner_authority_rejected",
			params: IPCDeliverParams{
				MessagesDir: messagesDir, MsgID: "bad-4", At: now.Format(time.RFC3339Nano),
				Kind: "info", TargetType: "agent", TargetValue: "x", SenderID: "s", Authority: "owner", Text: "hi",
			},
		},
	}
	for _, tc := range badCases {
		t.Run(tc.name, func(t *testing.T) {
			if _, err := client.Deliver(ctx, tc.params); RefusalReasonOf(err) != ReasonInvalidInput {
				t.Fatalf("%s: expected ReasonInvalidInput, got %v", tc.name, err)
			}
		})
	}

	sess, err := client.Start(ctx, StartRequest{
		Profile: "claude",
		Prompt:  "WAIT_CANCEL work",
		AgentID: "agent-pause-1",
		Env:     map[string]string{helperEnvVar: "claude-fake"},
	}, "owner", SenderRoleOwner)
	if err != nil {
		t.Fatalf("Start failed: %v", err)
	}
	waitForOutputSubstring(t, client, sess.ID, "TOOL_START:", 3*time.Second)

	until1 := time.Now().UTC().Add(350 * time.Millisecond)
	res1, err := client.Deliver(ctx, IPCDeliverParams{
		MessagesDir: messagesDir,
		MsgID:       "msg-pause-1",
		At:          time.Now().UTC().Format(time.RFC3339Nano),
		Kind:        "pause",
		TargetType:  "agent",
		TargetValue: "agent-pause-1",
		SenderID:    "coord-1",
		Authority:   "agent",
		Text:        "short pause",
		ExpiresAt:   until1.Format(time.RFC3339Nano),
	})
	if err != nil || res1.Delivered != 1 || !res1.Outcomes[0].Interrupted || !res1.Outcomes[0].Paused {
		t.Fatalf("pause deliver failed: res=%+v err=%v", res1, err)
	}

	stPaused, err := client.Status(ctx, sess.ID)
	if err != nil {
		t.Fatalf("Status failed: %v", err)
	}
	if !stPaused.Session.Paused || stPaused.Session.PauseMsgID != "msg-pause-1" || stPaused.Session.PauseSender != "coord-1" {
		t.Fatalf("expected paused session metadata, got %+v", stPaused.Session)
	}
	foundPausedRec := false
	for _, rec := range stPaused.Messages {
		if rec.DeliveryMode == DeliveryPaused && rec.Sender == "coord-1" {
			foundPausedRec = true
		}
	}
	if !foundPausedRec {
		t.Fatalf("expected DeliveryPaused message record, got %+v", stPaused.Messages)
	}

	// Pause must NOT burn an immediate model turn.
	outCheck, _ := client.Output(ctx, IPCOutputParams{ID: sess.ID, Offset: 0, MaxBytes: 65536})
	if strings.Contains(outCheck.Data, "REPLY:") {
		t.Fatalf("pause must not send an immediate model turn; output:\n%s", outCheck.Data)
	}

	// Extend timer with a later expiresAt.
	until2 := time.Now().UTC().Add(700 * time.Millisecond)
	res2, err := client.Deliver(ctx, IPCDeliverParams{
		MessagesDir: messagesDir,
		MsgID:       "msg-pause-2",
		At:          time.Now().UTC().Format(time.RFC3339Nano),
		Kind:        "pause",
		TargetType:  "agent",
		TargetValue: "agent-pause-1",
		SenderID:    "coord-1",
		Authority:   "agent",
		Text:        "extended pause",
		ExpiresAt:   until2.Format(time.RFC3339Nano),
	})
	if err != nil || res2.Delivered != 1 {
		t.Fatalf("extended pause failed: res=%+v err=%v", res2, err)
	}

	// Wait past until1: session must still be paused because timer was extended to until2.
	time.Sleep(time.Until(until1) + 80*time.Millisecond)
	stMid, _ := client.Status(ctx, sess.ID)
	if !stMid.Session.Paused || stMid.Session.PauseMsgID != "msg-pause-2" {
		t.Fatalf("expected pause extended to msg-pause-2, got %+v", stMid.Session)
	}

	// After until2 expires, pause clears and automatic resume turn is sent.
	waitForOutputSubstring(t, client, sess.ID, "pause expired | msgId=msg-pause-2", 3*time.Second)
	stResumed, _ := client.Status(ctx, sess.ID)
	if stResumed.Session.Paused {
		t.Fatalf("expected Paused=false after expiry, got %+v", stResumed.Session)
	}
}

func TestDeliver_StopSupersedesPause(t *testing.T) {
	_, messagesDir, _, client := newClaudeDeliverHost(t)
	ctx := context.Background()

	sess, err := client.Start(ctx, StartRequest{
		Profile: "claude",
		AgentID: "agent-super-1",
		Env:     map[string]string{helperEnvVar: "claude-fake"},
	}, "owner", SenderRoleOwner)
	if err != nil {
		t.Fatalf("Start failed: %v", err)
	}

	until := time.Now().UTC().Add(300 * time.Millisecond)
	if _, err := client.Deliver(ctx, IPCDeliverParams{
		MessagesDir: messagesDir,
		MsgID:       "msg-p-super",
		At:          time.Now().UTC().Format(time.RFC3339Nano),
		Kind:        "pause",
		TargetType:  "agent",
		TargetValue: "agent-super-1",
		SenderID:    "coord-1",
		Authority:   "agent",
		Text:        "pause first",
		ExpiresAt:   until.Format(time.RFC3339Nano),
	}); err != nil {
		t.Fatalf("pause failed: %v", err)
	}

	resStop, err := client.Deliver(ctx, IPCDeliverParams{
		MessagesDir: messagesDir,
		MsgID:       "msg-s-super",
		At:          time.Now().UTC().Format(time.RFC3339Nano),
		Kind:        "stop",
		TargetType:  "agent",
		TargetValue: "agent-super-1",
		SenderID:    "coord-2",
		Authority:   "agent",
		Text:        "stop overrides pause",
	})
	if err != nil || resStop.Delivered != 1 {
		t.Fatalf("stop failed: res=%+v err=%v", resStop, err)
	}
	st, _ := client.Status(ctx, sess.ID)
	if st.Session.Paused {
		t.Fatalf("stop did not clear Paused: %+v", st.Session)
	}
	waitForOutputSubstring(t, client, sess.ID, "msgId=msg-s-super", 2*time.Second)

	// Wait past the original pause expiry and verify no stray resume turn fired.
	time.Sleep(time.Until(until) + 150*time.Millisecond)
	out, _ := client.Output(ctx, IPCOutputParams{ID: sess.ID, Offset: 0, MaxBytes: 65536})
	if strings.Contains(out.Data, "pause expired | msgId=msg-p-super") {
		t.Fatalf("cancelled pause timer still fired resume turn:\n%s", out.Data)
	}
}

func TestDeliver_ExactlyOnceAndExistingAckPreserved(t *testing.T) {
	_, messagesDir, _, client := newClaudeDeliverHost(t)
	ctx := context.Background()

	sess, err := client.Start(ctx, StartRequest{
		Profile: "claude",
		AgentID: "agent-once-1",
		Env:     map[string]string{helperEnvVar: "claude-fake"},
	}, "owner", SenderRoleOwner)
	if err != nil {
		t.Fatalf("Start failed: %v", err)
	}

	// Pre-existing hook ack must suppress injection and stay untouched.
	acksDir := filepath.Join(messagesDir, "acks")
	if err := os.MkdirAll(acksDir, 0o700); err != nil {
		t.Fatalf("mkdir acks: %v", err)
	}
	prePath := filepath.Join(acksDir, formatDeliverAckFilename("msg-pre-hook", "agent-once-1", "delivered"))
	preJSON := `{"schema":1,"msgId":"msg-pre-hook","receiverId":"agent-once-1","state":"delivered","at":"2026-12-29T00:00:00Z","via":"hook"}`
	if err := os.WriteFile(prePath, []byte(preJSON), 0o600); err != nil {
		t.Fatalf("write pre-ack: %v", err)
	}
	resPre, err := client.Deliver(ctx, IPCDeliverParams{
		MessagesDir: messagesDir,
		MsgID:       "msg-pre-hook",
		At:          time.Now().UTC().Format(time.RFC3339Nano),
		Kind:        "info",
		TargetType:  "agent",
		TargetValue: "agent-once-1",
		SenderID:    "sender-1",
		Authority:   "agent",
		Text:        "must not inject",
	})
	if err != nil || resPre.Matched != 1 || resPre.Delivered != 0 {
		t.Fatalf("expected 0 delivered on existing ack: res=%+v err=%v", resPre, err)
	}
	if resPre.Outcomes[0].Status != DeliverStatusAlreadyDelivered || resPre.Outcomes[0].Via != "hook" {
		t.Fatalf("expected already-delivered via hook, got %+v", resPre.Outcomes[0])
	}
	if gotAck := readAckFile(t, prePath); gotAck.Via != "hook" {
		t.Fatalf("pre-existing hook ack was overwritten: %+v", gotAck)
	}

	// Concurrent Deliver calls race on the same atomic ack: exactly one injects.
	const callers = 6
	var wg sync.WaitGroup
	deliveredCount := make(chan int, callers)
	for i := 0; i < callers; i++ {
		wg.Add(1)
		go func() {
			defer wg.Done()
			r, derr := client.Deliver(ctx, IPCDeliverParams{
				MessagesDir: messagesDir,
				MsgID:       "msg-race-1",
				At:          time.Now().UTC().Format(time.RFC3339Nano),
				Kind:        "info",
				TargetType:  "agent",
				TargetValue: "agent-once-1",
				SenderID:    "sender-racer",
				Authority:   "agent",
				Text:        "single delivery only",
			})
			if derr != nil {
				t.Errorf("concurrent Deliver error: %v", derr)
				return
			}
			deliveredCount <- r.Delivered
		}()
	}
	wg.Wait()
	close(deliveredCount)
	total := 0
	for n := range deliveredCount {
		total += n
	}
	if total != 1 {
		t.Fatalf("concurrent Deliver injected %d times, want 1", total)
	}

	waitForOutputSubstring(t, client, sess.ID, "msgId=msg-race-1", 2*time.Second)
	time.Sleep(50 * time.Millisecond)
	out, _ := client.Output(ctx, IPCOutputParams{ID: sess.ID, Offset: 0, MaxBytes: 65536})
	if n := strings.Count(out.Data, `"TOOL_START:[Message from agent \"sender-racer\" (not the owner)]: [info | msgId=msg-race-1`); n != 1 {
		t.Fatalf("expected msgId=msg-race-1 delivered once (1 TOOL_START), got %d:\n%s", n, out.Data)
	}
}

func TestDeliver_RollbackAckWhenSessionEndsBeforeInject(t *testing.T) {
	_, messagesDir, host, client := newClaudeDeliverHost(t)
	ctx := context.Background()

	sess, err := client.Start(ctx, StartRequest{
		Profile: "claude",
		AgentID: "agent-rb-1",
		Env:     map[string]string{helperEnvVar: "claude-fake"},
	}, "owner", SenderRoleOwner)
	if err != nil {
		t.Fatalf("Start failed: %v", err)
	}

	host.mu.Lock()
	host.testBeforeInject = func(id string) {
		if id == sess.ID {
			sctx, scancel := context.WithTimeout(context.Background(), 2*time.Second)
			defer scancel()
			_, _ = host.sessions[id].Stop(sctx, 100*time.Millisecond)
		}
	}
	host.mu.Unlock()

	res, err := client.Deliver(ctx, IPCDeliverParams{
		MessagesDir: messagesDir,
		MsgID:       "msg-rb-1",
		At:          time.Now().UTC().Format(time.RFC3339Nano),
		Kind:        "info",
		TargetType:  "agent",
		TargetValue: "agent-rb-1",
		SenderID:    "sender-rb",
		Authority:   "agent",
		Text:        "should roll back ack",
	})
	if err != nil || res.Matched != 1 || res.Delivered != 0 {
		t.Fatalf("expected failed delivery rollback: res=%+v err=%v", res, err)
	}
	if res.Outcomes[0].Status != DeliverStatusFailed {
		t.Fatalf("expected status failed, got %+v", res.Outcomes[0])
	}
	ackPath := filepath.Join(messagesDir, "acks", formatDeliverAckFilename("msg-rb-1", "agent-rb-1", "delivered"))
	if _, statErr := os.Stat(ackPath); !errors.Is(statErr, os.ErrNotExist) {
		t.Fatalf("freshly claimed ack was not rolled back (statErr=%v)", statErr)
	}
}

func TestDeliver_ActiveSessionWatcherAndHostNotRunning(t *testing.T) {
	// Client.Deliver returns HostRunning=false with nil error when no host listens.
	pipeMissing, mutexMissing := uniqueIPCNames(t)
	offline := testClient(t, pipeMissing, mutexMissing, t.TempDir())
	offRes, offErr := offline.Deliver(context.Background(), IPCDeliverParams{
		MsgID: "msg-off-1", Kind: "info", TargetType: "agent", TargetValue: "x", SenderID: "s", Authority: "agent", Text: "hi",
	})
	if offErr != nil || offRes.HostRunning || len(offRes.Outcomes) != 0 {
		t.Fatalf("offline Deliver unexpected: res=%+v err=%v", offRes, offErr)
	}

	_, messagesDir, host, client := newClaudeDeliverHost(t)
	if host.isWatcherRunning() {
		t.Fatalf("watcher must not run while active sessions == 0")
	}

	// Write an unrelated file inside reserved exchanges/ and a non-matching message.
	exDir := filepath.Join(messagesDir, "exchanges")
	if err := os.MkdirAll(exDir, 0o700); err != nil {
		t.Fatalf("mkdir exchanges: %v", err)
	}
	if err := os.WriteFile(filepath.Join(exDir, "qa-1.json"), []byte(`{"ignored":true}`), 0o600); err != nil {
		t.Fatalf("write exchange: %v", err)
	}

	ctx := context.Background()
	sess, err := client.Start(ctx, StartRequest{
		Profile: "claude",
		AgentID: "agent-watch-1",
		Env:     map[string]string{helperEnvVar: "claude-fake"},
	}, "owner", SenderRoleOwner)
	if err != nil {
		t.Fatalf("Start failed: %v", err)
	}
	if !host.isWatcherRunning() {
		t.Fatalf("watcher did not start when active session launched")
	}

	now := time.Now().UTC()
	var msg deliverMessageFile
	msg.Schema = 1
	msg.ID = "msg-watch-1"
	msg.At = now.Format(time.RFC3339Nano)
	msg.Kind = "info"
	msg.Target.Type = "agent"
	msg.Target.Value = "agent-watch-1"
	msg.Sender.ID = "store-writer"
	msg.Sender.Name = "Writer"
	msg.Authority = "agent"
	msg.Text = "arrived from watcher"
	writeMessageFileForWatcher(t, messagesDir, now, msg)

	waitForOutputSubstring(t, client, sess.ID, "msgId=msg-watch-1", 3*time.Second)
	ackPath := filepath.Join(messagesDir, "acks", formatDeliverAckFilename("msg-watch-1", "agent-watch-1", "delivered"))
	if ack := readAckFile(t, ackPath); ack.Via != "session-host" {
		t.Fatalf("watcher ack missing via=session-host: %+v", ack)
	}

	if _, err := client.Stop(ctx, sess.ID, 500*time.Millisecond); err != nil {
		t.Fatalf("Stop failed: %v", err)
	}
	deadline := time.Now().Add(2 * time.Second)
	for time.Now().Before(deadline) && host.isWatcherRunning() {
		time.Sleep(25 * time.Millisecond)
	}
	if host.isWatcherRunning() {
		t.Fatalf("watcher stayed running after active sessions returned to 0")
	}
}

func TestDeliver_WatcherRacePreservesPauseOutcomeAndExactlyOnce(t *testing.T) {
	_, messagesDir, _, client := newClaudeDeliverHost(t)
	ctx := context.Background()

	sess, err := client.Start(ctx, StartRequest{
		Profile: "claude",
		Prompt:  "WAIT_CANCEL work",
		AgentID: "agent-race-pause-1",
		Env:     map[string]string{helperEnvVar: "claude-fake"},
	}, "owner", SenderRoleOwner)
	if err != nil {
		t.Fatalf("Start failed: %v", err)
	}
	waitForOutputSubstring(t, client, sess.ID, "TOOL_START:", 3*time.Second)

	now := time.Now().UTC()
	expiresAt := now.Add(900 * time.Millisecond).Format(time.RFC3339Nano)
	var msg deliverMessageFile
	msg.Schema = 1
	msg.ID = "msg-watch-pause-race"
	msg.At = now.Format(time.RFC3339Nano)
	msg.Kind = "pause"
	msg.Target.Type = "agent"
	msg.Target.Value = "agent-race-pause-1"
	msg.Sender.ID = "coord-race"
	msg.Sender.Name = "Coordinator"
	msg.Authority = "agent"
	msg.Text = "pause from watcher first"
	msg.ExpiresAt = expiresAt
	writeMessageFileForWatcher(t, messagesDir, now, msg)

	// Wait until the background watcher wins and completes pause delivery.
	deadline := time.Now().Add(3 * time.Second)
	paused := false
	for time.Now().Before(deadline) {
		st, serr := client.Status(ctx, sess.ID)
		if serr == nil && st.Session.Paused && st.Session.PauseMsgID == "msg-watch-pause-race" {
			paused = true
			break
		}
		time.Sleep(20 * time.Millisecond)
	}
	if !paused {
		t.Fatalf("timed out waiting for watcher to pause session %s", sess.ID)
	}

	params := IPCDeliverParams{
		MessagesDir: messagesDir,
		MsgID:       "msg-watch-pause-race",
		At:          msg.At,
		Kind:        "pause",
		TargetType:  "agent",
		TargetValue: "agent-race-pause-1",
		SenderID:    "coord-race",
		SenderName:  "Coordinator",
		Authority:   "agent",
		Text:        "pause from watcher first",
		ExpiresAt:   expiresAt,
	}

	// First IPC OpDeliver caller receives the watcher's completed delivery metadata.
	res1, err := client.Deliver(ctx, params)
	if err != nil {
		t.Fatalf("first Deliver failed: %v", err)
	}
	if res1.Delivered != 1 || len(res1.Outcomes) != 1 {
		t.Fatalf("first Deliver unexpected counts: %+v", res1)
	}
	o1 := res1.Outcomes[0]
	if o1.Status != DeliverStatusDelivered || o1.Via != DeliveryViaSessionHost || !o1.Interrupted || !o1.Paused || o1.PausedUntil == "" {
		t.Fatalf("first Deliver unexpected outcome: %+v", o1)
	}

	// Second IPC OpDeliver caller sees already-delivered while keeping factual metadata.
	res2, err := client.Deliver(ctx, params)
	if err != nil {
		t.Fatalf("second Deliver failed: %v", err)
	}
	if res2.Delivered != 0 || len(res2.Outcomes) != 1 {
		t.Fatalf("second Deliver unexpected counts: %+v", res2)
	}
	o2 := res2.Outcomes[0]
	if o2.Status != DeliverStatusAlreadyDelivered || o2.Via != DeliveryViaSessionHost || !o2.Interrupted || !o2.Paused || o2.PausedUntil == "" {
		t.Fatalf("second Deliver unexpected outcome: %+v", o2)
	}
}
