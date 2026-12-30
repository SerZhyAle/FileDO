//go:build windows

package main

import (
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"reflect"
	"strings"
	"testing"
	"time"

	"filedo/sessionhost"
)

func TestMcpAgents_QAAndSessionIdentityCommandLines(t *testing.T) {
	tools := mcpTestTools(t)
	agentsTool := tools[mcpAgentsToolName]

	cases := []struct {
		name string
		args map[string]interface{}
		want []string
	}{
		{
			name: "ask",
			args: map[string]interface{}{
				"action":     "ask",
				"to-agent":   "peer-1",
				"ticket":     "T-42",
				"text":       "What format?",
				"max-rounds": 2,
				"agent-id":   "caller-1",
			},
			want: []string{"agents", "ask", "--to-agent=peer-1", "--text=What format?", "--ticket=T-42", "--agent-id=caller-1", "--max-rounds=2"},
		},
		{
			name: "ask followup with exchange",
			args: map[string]interface{}{
				"action":   "ask",
				"exchange": "qa-123",
				"ticket":   "T-42",
				"text":     "Confirm?",
			},
			want: []string{"agents", "ask", "--text=Confirm?", "--ticket=T-42", "--exchange=qa-123"},
		},
		{
			name: "answer",
			args: map[string]interface{}{
				"action":   "answer",
				"exchange": "qa-123",
				"text":     "UTF-8.",
				"agent-id": "peer-1",
			},
			want: []string{"agents", "answer", "--text=UTF-8.", "--agent-id=peer-1", "--exchange=qa-123"},
		},
		{
			name: "exchanges maps exchange to --id and appends nohist",
			args: map[string]interface{}{
				"action":   "exchanges",
				"exchange": "qa-123",
				"ticket":   "T-42",
				"status":   "closed",
			},
			want: []string{"agents", "exchanges", "--ticket=T-42", "--status=closed", "--id=qa-123", "nohist"},
		},
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			raw, err := json.Marshal(tc.args)
			if err != nil {
				t.Fatal(err)
			}
			a, err := agentsTool.arguments(raw)
			if err != nil {
				t.Fatalf("arguments: %v", err)
			}
			got, cleanup, err := agentsTool.agentsCommandLine(a)
			t.Cleanup(cleanup)
			if err != nil {
				t.Fatalf("agentsCommandLine: %v", err)
			}
			if !reflect.DeepEqual(got, tc.want) {
				t.Fatalf("got %q, want %q", got, tc.want)
			}
		})
	}

	// Invalid max-rounds and NUL bytes in exchange/status are rejected.
	for _, badRaw := range []string{
		`{"action":"ask","max-rounds":0}`,
		`{"action":"ask","max-rounds":-1}`,
		`{"action":"ask","max-rounds":1.5}`,
		`{"action":"ask","max-rounds":"2"}`,
		`{"action":"ask","exchange":"qa\u00001"}`,
		`{"action":"exchanges","status":"open\u0000"}`,
	} {
		a, err := agentsTool.arguments(json.RawMessage(badRaw))
		if err != nil {
			continue
		}
		if _, _, cerr := agentsTool.agentsCommandLine(a); cerr == nil {
			t.Errorf("expected error for %s, got nil", badRaw)
		}
	}
}

func mcpLiveWaitSessionState(t *testing.T, stateDir, sessID, wantState string, timeout time.Duration) map[string]any {
	t.Helper()
	deadline := time.Now().Add(timeout)
	for time.Now().Before(deadline) {
		doc, code := mcpSessCLI(t, stateDir, "status", "nohist", "--", sessID)
		if code == 0 {
			if data, ok := doc["data"].(map[string]any); ok {
				if sess, ok := data["session"].(map[string]any); ok {
					if sess["state"] == wantState {
						return sess
					}
				}
			}
		}
		time.Sleep(25 * time.Millisecond)
	}
	doc, code := mcpSessCLI(t, stateDir, "status", "nohist", "--", sessID)
	t.Fatalf("timed out waiting for session %s state %q (last code=%d doc=%v)", sessID, wantState, code, doc)
	return nil
}

func mcpLiveCallTool(t *testing.T, cl *mcpClient, id int, name string, args map[string]any) (map[string]any, map[string]any, string) {
	t.Helper()
	params, err := json.Marshal(map[string]any{
		"name":      name,
		"arguments": args,
	})
	if err != nil {
		t.Fatal(err)
	}
	res := cl.result(fmt.Sprintf(`{"jsonrpc":"2.0","id":%d,"method":"tools/call","params":%s}`, id, params))
	txt := ""
	if content, ok := res["content"].([]any); ok && len(content) > 0 {
		if first, ok := content[0].(map[string]any); ok {
			txt, _ = first["text"].(string)
		}
	}
	sc, _ := res["structuredContent"].(map[string]any)
	return res, sc, txt
}

func TestMcpAgents_LiveSessionMessagesE2E(t *testing.T) {
	stateDir := t.TempDir()
	msgDir := filepath.Join(t.TempDir(), "store")
	if err := os.MkdirAll(msgDir, 0o700); err != nil {
		t.Fatal(err)
	}
	mcpSessRegisterCleanup(t, stateDir)

	settings := map[string]any{
		"sessions": map[string]any{
			"enabled":             true,
			"idleShutdownSeconds": 1,
			"maxSessions":         8,
			"profiles": map[string]any{
				"claude": mcpSessHelperProfile(sessionhost.ProtocolClaudeStreamJSON),
			},
		},
		"agents": map[string]any{
			"messagesDir": msgDir,
			"idEnv":       []string{"TEST_LIVE_E2E_AGENT_ID"},
			"projectEnv":  "TEST_LIVE_E2E_PROJECT",
			"ticketEnv":   "TEST_LIVE_E2E_TICKET",
			"qaMaxRounds": 2,
		},
	}
	rawSettings, err := json.Marshal(settings)
	if err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(stateDir, cliSettingsFileName), rawSettings, 0o600); err != nil {
		t.Fatal(err)
	}

	cSender := mcpSessStartClientWithInfo(t, stateDir, "live-sender-mcp", "1.0")
	nextID := 2
	callSender := func(tool string, args map[string]any) (map[string]any, map[string]any) {
		t.Helper()
		res, sc, _ := mcpLiveCallTool(t, cSender, nextID, tool, args)
		nextID++
		return res, sc
	}
	readAck := func(msgID, receiverID, state string) agentAckRecord {
		t.Helper()
		p := filepath.Join(msgDir, "acks", buildAgentAckFilename(msgID, receiverID, state))
		raw, rerr := os.ReadFile(p)
		if rerr != nil {
			t.Fatalf("read ack %s: %v", p, rerr)
		}
		var rec agentAckRecord
		if jerr := json.Unmarshal(raw, &rec); jerr != nil {
			t.Fatalf("unmarshal ack %s: %v", p, jerr)
		}
		return rec
	}

	t.Run("1_WorkingSessionArrivesWithoutHook", func(t *testing.T) {
		sRes, sSC := callSender(mcpSessionToolName, map[string]any{
			"action":   "start",
			"profile":  "claude",
			"prompt":   "HOLD_CANCEL",
			"agent-id": "live-worker-1",
			"project":  "proj-live",
			"ticket":   "T-101",
			"env":      map[string]string{mcpSessionHelperEnv: "claude"},
		})
		if sRes["isError"] != false || sSC["exitCode"] != float64(0) {
			t.Fatalf("start worker failed: res=%v sc=%v", sRes, sSC)
		}
		sessID := sSC["data"].(map[string]any)["session"].(map[string]any)["id"].(string)
		mcpSessReadUntil(t, stateDir, sessID, "HOLD_CANCEL", 4*time.Second)
		mcpLiveWaitSessionState(t, stateDir, sessID, string(sessionhost.StateWorking), 4*time.Second)

		mRes, mSC := callSender(mcpAgentsToolName, map[string]any{
			"action":   "send",
			"kind":     "attention",
			"to-agent": "live-worker-1",
			"agent-id": "lead-1",
			"text":     "working-note-1960",
		})
		if mRes["isError"] != false || mSC["exitCode"] != float64(0) {
			t.Fatalf("send to working session failed: res=%v sc=%v", mRes, mSC)
		}
		data := mSC["data"].(map[string]any)
		msgID := data["sent"].(map[string]any)["id"].(string)
		delivery := data["delivery"].([]any)
		if len(delivery) != 1 {
			t.Fatalf("expected 1 delivery outcome, got %v", delivery)
		}
		d0 := delivery[0].(map[string]any)
		if d0["channel"] != "session-host" || d0["status"] != "delivered" || d0["via"] != "session-host" || d0["sessionId"] != sessID {
			t.Fatalf("unexpected delivery outcome: %v", d0)
		}

		out := mcpSessReadUntil(t, stateDir, sessID, "working-note-1960", 4*time.Second)
		if !strings.Contains(out, "authority=agent") {
			t.Fatalf("expected authority=agent in session output, got %q", out)
		}

		ack := readAck(msgID, "live-worker-1", agentAckDelivered)
		if ack.Via != agentAckViaSessionHost {
			t.Fatalf("delivered ack via = %q, want %q", ack.Via, agentAckViaSessionHost)
		}

		_, rSC := callSender(mcpAgentsToolName, map[string]any{
			"action":     "read",
			"agent-id":   "lead-1",
			"sent-by-me": true,
		})
		msgs := rSC["data"].(map[string]any)["messages"].([]any)
		var foundVia string
		for _, raw := range msgs {
			m := raw.(map[string]any)
			if m["id"] == msgID {
				for _, dt := range m["deliveredTo"].([]any) {
					dm := dt.(map[string]any)
					if dm["receiverId"] == "live-worker-1" {
						foundVia, _ = dm["via"].(string)
					}
				}
			}
		}
		if foundVia != agentAckViaSessionHost {
			t.Fatalf("sender read deliveredTo via = %q, want %q", foundVia, agentAckViaSessionHost)
		}
	})

	t.Run("2_WaitingSessionWakesUpNewTurn", func(t *testing.T) {
		sRes, sSC := callSender(mcpSessionToolName, map[string]any{
			"action":   "start",
			"profile":  "claude",
			"prompt":   "initial quick work",
			"agent-id": "live-waiter-1",
			"env":      map[string]string{mcpSessionHelperEnv: "claude"},
		})
		if sRes["isError"] != false || sSC["exitCode"] != float64(0) {
			t.Fatalf("start waiter failed: res=%v sc=%v", sRes, sSC)
		}
		sessID := sSC["data"].(map[string]any)["session"].(map[string]any)["id"].(string)
		initOut := mcpSessReadUntil(t, stateDir, sessID, `"stop_reason":"end_turn"`, 4*time.Second)
		if !strings.Contains(initOut, "REPLY:") || !strings.Contains(initOut, "initial quick work") {
			t.Fatalf("expected initial REPLY turn containing initial quick work, got:\n%s", initOut)
		}
		mcpLiveWaitSessionState(t, stateDir, sessID, string(sessionhost.StateWaitingInput), 4*time.Second)

		mRes, mSC := callSender(mcpAgentsToolName, map[string]any{
			"action":   "send",
			"kind":     "info",
			"to-agent": "live-waiter-1",
			"agent-id": "lead-2",
			"text":     "wake-up-turn-1960",
		})
		if mRes["isError"] != false || mSC["exitCode"] != float64(0) {
			t.Fatalf("send to waiting session failed: res=%v sc=%v", mRes, mSC)
		}
		d0 := mSC["data"].(map[string]any)["delivery"].([]any)[0].(map[string]any)
		if d0["via"] != "session-host" || d0["channel"] != "session-host" {
			t.Fatalf("unexpected delivery outcome: %v", d0)
		}

		// The START line of the turn carries the text too, so wait for the reply itself.
		out := mcpSessReadUntilLine(t, stateDir, sessID, 4*time.Second, "REPLY:", "wake-up-turn-1960")
		var woke bool
		for _, line := range strings.Split(out, "\n") {
			if strings.Contains(line, "REPLY:") && strings.Contains(line, "wake-up-turn-1960") {
				woke = true
				break
			}
		}
		if !woke {
			t.Fatalf("expected new REPLY turn containing wake-up-turn-1960, got:\n%s", out)
		}
	})

	t.Run("3_StopAndPauseInterruptWithAutoResume", func(t *testing.T) {
		// Timed pause interrupts active turn and resumes automatically at expiresAt.
		pRes, pSC := callSender(mcpSessionToolName, map[string]any{
			"action":   "start",
			"profile":  "claude",
			"prompt":   "HOLD_CANCEL",
			"agent-id": "live-pauser-1",
			"env":      map[string]string{mcpSessionHelperEnv: "claude"},
		})
		if pRes["isError"] != false || pSC["exitCode"] != float64(0) {
			t.Fatalf("start pauser failed: res=%v sc=%v", pRes, pSC)
		}
		pauseSessID := pSC["data"].(map[string]any)["session"].(map[string]any)["id"].(string)
		mcpSessReadUntil(t, stateDir, pauseSessID, "HOLD_CANCEL", 4*time.Second)
		mcpLiveWaitSessionState(t, stateDir, pauseSessID, string(sessionhost.StateWorking), 4*time.Second)

		expiresAt := time.Now().UTC().Add(900 * time.Millisecond).Format(time.RFC3339Nano)
		sendPRes, sendPSC := callSender(mcpAgentsToolName, map[string]any{
			"action":     "send",
			"kind":       "pause",
			"to-agent":   "live-pauser-1",
			"agent-id":   "lead-3",
			"expires-at": expiresAt,
			"text":       "brief-pause-1960",
		})
		if sendPRes["isError"] != false || sendPSC["exitCode"] != float64(0) {
			t.Fatalf("send pause failed: res=%v sc=%v", sendPRes, sendPSC)
		}
		pd0 := sendPSC["data"].(map[string]any)["delivery"].([]any)[0].(map[string]any)
		if pd0["interrupted"] != true || pd0["paused"] != true || strings.TrimSpace(fmt.Sprint(pd0["pausedUntil"])) == "" {
			t.Fatalf("unexpected pause delivery outcome: %v", pd0)
		}

		stDoc, code := mcpSessCLI(t, stateDir, "status", "nohist", "--", pauseSessID)
		if code != 0 {
			t.Fatalf("pause status failed: code=%d doc=%v", code, stDoc)
		}
		stSess := stDoc["data"].(map[string]any)["session"].(map[string]any)
		if stSess["paused"] != true || stSess["state"] != string(sessionhost.StateWaitingInput) {
			t.Fatalf("expected paused=true and waiting_input, got %v", stSess)
		}

		out := mcpSessReadUntilLine(t, stateDir, pauseSessID, 4*time.Second, "REPLY:", "[pause expired")
		if !strings.Contains(out, "[agent-pause-expired]") || !strings.Contains(out, "REPLY:") {
			t.Fatalf("expected [agent-pause-expired] and REPLY turn in output, got:\n%s", out)
		}
		var gotResumeReply bool
		for _, line := range strings.Split(out, "\n") {
			if strings.Contains(line, "REPLY:") && strings.Contains(line, "[pause expired") {
				gotResumeReply = true
				break
			}
		}
		if !gotResumeReply {
			out = mcpSessReadUntil(t, stateDir, pauseSessID, `"stop_reason":"end_turn"`, 4*time.Second)
			for _, line := range strings.Split(out, "\n") {
				if strings.Contains(line, "REPLY:") && strings.Contains(line, "[pause expired") {
					gotResumeReply = true
					break
				}
			}
		}
		if !gotResumeReply {
			t.Fatalf("expected REPLY turn for pause expiration, got:\n%s", out)
		}
		deadline := time.Now().Add(3 * time.Second)
		var cleared bool
		for time.Now().Before(deadline) {
			doc, c := mcpSessCLI(t, stateDir, "status", "nohist", "--", pauseSessID)
			if c == 0 {
				sess := doc["data"].(map[string]any)["session"].(map[string]any)
				if paused, _ := sess["paused"].(bool); !paused {
					cleared = true
					break
				}
			}
			time.Sleep(25 * time.Millisecond)
		}
		if !cleared {
			t.Fatalf("expected paused flag to clear after auto-resume for session %s", pauseSessID)
		}

		// Stop interrupts active turn and delivers message via session-host.
		stRes, stSC := callSender(mcpSessionToolName, map[string]any{
			"action":   "start",
			"profile":  "claude",
			"prompt":   "HOLD_CANCEL",
			"agent-id": "live-stopper-1",
			"env":      map[string]string{mcpSessionHelperEnv: "claude"},
		})
		if stRes["isError"] != false || stSC["exitCode"] != float64(0) {
			t.Fatalf("start stopper failed: res=%v sc=%v", stRes, stSC)
		}
		stopSessID := stSC["data"].(map[string]any)["session"].(map[string]any)["id"].(string)
		mcpSessReadUntil(t, stateDir, stopSessID, "HOLD_CANCEL", 4*time.Second)
		mcpLiveWaitSessionState(t, stateDir, stopSessID, string(sessionhost.StateWorking), 4*time.Second)

		sendSRes, sendSSC := callSender(mcpAgentsToolName, map[string]any{
			"action":   "send",
			"kind":     "stop",
			"to-agent": "live-stopper-1",
			"agent-id": "lead-3",
			"text":     "halt-now-1960",
		})
		if sendSRes["isError"] != false || sendSSC["exitCode"] != float64(0) {
			t.Fatalf("send stop failed: res=%v sc=%v", sendSRes, sendSSC)
		}
		sd0 := sendSSC["data"].(map[string]any)["delivery"].([]any)[0].(map[string]any)
		if sd0["interrupted"] != true || sd0["channel"] != "session-host" || sd0["via"] != "session-host" {
			t.Fatalf("unexpected stop delivery outcome: %v", sd0)
		}
		mcpSessReadUntil(t, stateDir, stopSessID, "halt-now-1960", 4*time.Second)
	})

	t.Run("4_ExternalOnceSenderViaAndHostedDedup", func(t *testing.T) {
		sampleFile := filepath.Join(t.TempDir(), "probe.txt")
		if err := os.WriteFile(sampleFile, []byte("ok"), 0o600); err != nil {
			t.Fatal(err)
		}

		// External session (unowned by host, simulating VS Code/terminal).
		extRes, extSC := callSender(mcpAgentsToolName, map[string]any{
			"action":   "send",
			"kind":     "attention",
			"to-agent": "ext-vscode-1",
			"agent-id": "lead-4",
			"text":     "ext-msg-1960",
		})
		if extRes["isError"] != false || extSC["exitCode"] != float64(0) {
			t.Fatalf("send to external failed: res=%v sc=%v", extRes, extSC)
		}
		extMsgID := extSC["data"].(map[string]any)["sent"].(map[string]any)["id"].(string)
		extDel := extSC["data"].(map[string]any)["delivery"].([]any)[0].(map[string]any)
		if extDel["channel"] != "store-pending" {
			t.Fatalf("expected store-pending for external target, got %v", extDel)
		}

		t.Setenv("TEST_LIVE_E2E_AGENT_ID", "ext-vscode-1")
		cExt := mcpSessStartClientWithInfo(t, stateDir, "vscode-ext", "1.0")
		_, scNote1, _ := mcpLiveCallTool(t, cExt, 2, "exists", map[string]any{"paths": []string{sampleFile}})
		note1, _ := scNote1["agentMessages"].(map[string]any)
		if note1 == nil || note1["waiting"] != float64(1) || note1["topKind"] != "attention" {
			t.Fatalf("expected attention note on first call, got %v", scNote1)
		}
		_, scNote2, _ := mcpLiveCallTool(t, cExt, 3, "exists", map[string]any{"paths": []string{sampleFile}})
		if scNote2["agentMessages"] != nil {
			t.Fatalf("expected non-urgent note once only, got %v", scNote2["agentMessages"])
		}
		_, extReadSC, _ := mcpLiveCallTool(t, cExt, 4, mcpAgentsToolName, map[string]any{"action": "read"})
		extMsgs := extReadSC["data"].(map[string]any)["messages"].([]any)
		if len(extMsgs) != 1 || extMsgs[0].(map[string]any)["id"] != extMsgID {
			t.Fatalf("external read expected 1 message (%s), got %v", extMsgID, extMsgs)
		}
		_, _, _ = mcpLiveCallTool(t, cExt, 5, mcpAgentsToolName, map[string]any{"action": "confirm", "msg-id": extMsgID, "note": "done"})

		// Second message to external with simulated hook ack (via: "hook") keeps via="hook".
		hkRes, hkSC := callSender(mcpAgentsToolName, map[string]any{
			"action":   "send",
			"kind":     "info",
			"to-agent": "ext-vscode-1",
			"agent-id": "lead-4",
			"text":     "ext-hook-msg-1960",
		})
		if hkRes["isError"] != false {
			t.Fatalf("send hook message failed: %v", hkRes)
		}
		hkMsgID := hkSC["data"].(map[string]any)["sent"].(map[string]any)["id"].(string)
		hkAck := agentAckRecord{
			Schema:       agentMessagesSchema,
			MsgID:        hkMsgID,
			ReceiverID:   "ext-vscode-1",
			ReceiverName: "ext-vscode-1",
			State:        agentAckDelivered,
			At:           time.Now().UTC().Format(time.RFC3339Nano),
			Via:          agentAckViaHook,
		}
		hkRaw, _ := json.Marshal(hkAck)
		if werr := os.WriteFile(filepath.Join(msgDir, "acks", buildAgentAckFilename(hkMsgID, "ext-vscode-1", agentAckDelivered)), hkRaw, 0o600); werr != nil {
			t.Fatal(werr)
		}
		_, hkReadSC, _ := mcpLiveCallTool(t, cExt, 6, mcpAgentsToolName, map[string]any{"action": "read"})
		if len(hkReadSC["data"].(map[string]any)["messages"].([]any)) != 1 {
			t.Fatalf("expected hook-acked message to remain readable, got %v", hkReadSC)
		}

		// Sender sees via="read" + confirmation for extMsgID, and via="hook" for hkMsgID.
		_, senderReadSC := callSender(mcpAgentsToolName, map[string]any{
			"action":     "read",
			"agent-id":   "lead-4",
			"sent-by-me": true,
		})
		var extVia, hkVia string
		var extConfirmed bool
		for _, raw := range senderReadSC["data"].(map[string]any)["messages"].([]any) {
			m := raw.(map[string]any)
			switch m["id"] {
			case extMsgID:
				for _, dt := range m["deliveredTo"].([]any) {
					dm := dt.(map[string]any)
					if dm["receiverId"] == "ext-vscode-1" {
						extVia, _ = dm["via"].(string)
					}
				}
				for _, cf := range m["confirmedBy"].([]any) {
					cm := cf.(map[string]any)
					if cm["receiverId"] == "ext-vscode-1" {
						extConfirmed = true
					}
				}
			case hkMsgID:
				for _, dt := range m["deliveredTo"].([]any) {
					dm := dt.(map[string]any)
					if dm["receiverId"] == "ext-vscode-1" {
						hkVia, _ = dm["via"].(string)
					}
				}
			}
		}
		if extVia != agentAckViaRead || !extConfirmed {
			t.Fatalf("sender external read status mismatch: via=%q confirmed=%v", extVia, extConfirmed)
		}
		if hkVia != agentAckViaHook {
			t.Fatalf("sender hook ack via = %q, want %q", hkVia, agentAckViaHook)
		}

		// Hosted session deduplication: urgent stop delivered via session-host must NOT trigger MCP note or double delivery.
		hRes, hSC := callSender(mcpSessionToolName, map[string]any{
			"action":   "start",
			"profile":  "claude",
			"prompt":   "ready",
			"agent-id": "hosted-dedup-1",
			"env":      map[string]string{mcpSessionHelperEnv: "claude"},
		})
		if hRes["isError"] != false || hSC["exitCode"] != float64(0) {
			t.Fatalf("start hosted-dedup-1 failed: res=%v sc=%v", hRes, hSC)
		}
		dedupSessID := hSC["data"].(map[string]any)["session"].(map[string]any)["id"].(string)
		readyOut := mcpSessReadUntil(t, stateDir, dedupSessID, `"stop_reason":"end_turn"`, 4*time.Second)
		if !strings.Contains(readyOut, "REPLY:") || !strings.Contains(readyOut, "ready") {
			t.Fatalf("expected REPLY turn containing ready, got:\n%s", readyOut)
		}

		t.Setenv("TEST_LIVE_E2E_AGENT_ID", "hosted-dedup-1")
		cHosted := mcpSessStartClientWithInfo(t, stateDir, "hosted-mcp", "1.0")

		dRes, dSC := callSender(mcpAgentsToolName, map[string]any{
			"action":   "send",
			"kind":     "stop",
			"to-agent": "hosted-dedup-1",
			"agent-id": "lead-4",
			"text":     "DEDUP_UNIQUE_1960",
		})
		if dRes["isError"] != false || dSC["exitCode"] != float64(0) {
			t.Fatalf("send dedup stop failed: res=%v sc=%v", dRes, dSC)
		}
		dedupMsgID := dSC["data"].(map[string]any)["sent"].(map[string]any)["id"].(string)
		dd0 := dSC["data"].(map[string]any)["delivery"].([]any)[0].(map[string]any)
		if dd0["via"] != "session-host" || dd0["channel"] != "session-host" {
			t.Fatalf("expected session-host delivery for hosted-dedup-1, got %v", dd0)
		}

		// Urgent unconfirmed stop must NOT attach an MCP note because via=="session-host" ack exists.
		_, hNoteSC, _ := mcpLiveCallTool(t, cHosted, 2, "exists", map[string]any{"paths": []string{sampleFile}})
		if hNoteSC["agentMessages"] != nil {
			t.Fatalf("expected no duplicate MCP note for session-host delivered stop, got %v", hNoteSC["agentMessages"])
		}

		// Reading inbox does not overwrite via=="session-host".
		_, _, _ = mcpLiveCallTool(t, cHosted, 3, mcpAgentsToolName, map[string]any{"action": "read"})
		ackAfter := readAck(dedupMsgID, "hosted-dedup-1", agentAckDelivered)
		if ackAfter.Via != agentAckViaSessionHost {
			t.Fatalf("delivered ack via overwritten to %q, want %q", ackAfter.Via, agentAckViaSessionHost)
		}

		// Wait past watcher poll interval and confirm exactly one REPLY turn carried DEDUP_UNIQUE_1960.
		out := mcpSessReadUntil(t, stateDir, dedupSessID, "DEDUP_UNIQUE_1960", 4*time.Second)
		time.Sleep(400 * time.Millisecond)
		outDoc, oCode := mcpSessCLI(t, stateDir, "output", "--offset=0", "--max-bytes=65536", "nohist", "--", dedupSessID)
		if oCode == 0 {
			if s, ok := outDoc["data"].(map[string]any)["data"].(string); ok {
				out = s
			}
		}
		replyHits := 0
		for _, line := range strings.Split(out, "\n") {
			if strings.Contains(line, "REPLY:") && strings.Contains(line, "DEDUP_UNIQUE_1960") {
				replyHits++
			}
		}
		if replyHits != 1 {
			t.Fatalf("expected exactly 1 REPLY turn containing DEDUP_UNIQUE_1960, got %d:\n%s", replyHits, out)
		}
	})

	t.Run("5_TicketScopedQARoundLimitAndOwnerReadable", func(t *testing.T) {
		q1Res, q1SC := callSender(mcpAgentsToolName, map[string]any{
			"action":     "ask",
			"to-agent":   "qa-responder-1",
			"ticket":     "FILEDO-1960",
			"text":       "Question round 1?",
			"max-rounds": 2,
			"agent-id":   "qa-asker-1",
		})
		if q1Res["isError"] != false || q1SC["exitCode"] != float64(0) {
			t.Fatalf("ask round 1 failed: res=%v sc=%v", q1Res, q1SC)
		}
		exID := q1SC["data"].(map[string]any)["exchange"].(map[string]any)["id"].(string)

		a1Res, a1SC := callSender(mcpAgentsToolName, map[string]any{
			"action":   "answer",
			"exchange": exID,
			"text":     "Answer round 1.",
			"agent-id": "qa-responder-1",
		})
		if a1Res["isError"] != false || a1SC["exitCode"] != float64(0) {
			t.Fatalf("answer round 1 failed: res=%v sc=%v", a1Res, a1SC)
		}

		q2Res, q2SC := callSender(mcpAgentsToolName, map[string]any{
			"action":   "ask",
			"exchange": exID,
			"ticket":   "FILEDO-1960",
			"text":     "Question round 2?",
			"agent-id": "qa-asker-1",
		})
		if q2Res["isError"] != false || q2SC["exitCode"] != float64(0) {
			t.Fatalf("ask round 2 failed: res=%v sc=%v", q2Res, q2SC)
		}

		a2Res, a2SC := callSender(mcpAgentsToolName, map[string]any{
			"action":   "answer",
			"exchange": exID,
			"text":     "Answer round 2.",
			"agent-id": "qa-responder-1",
		})
		if a2Res["isError"] != false || a2SC["exitCode"] != float64(0) {
			t.Fatalf("answer round 2 failed: res=%v sc=%v", a2Res, a2SC)
		}
		exClosed := a2SC["data"].(map[string]any)["exchange"].(map[string]any)
		if exClosed["status"] != agentExchangeStatusClosed || exClosed["closeReason"] != agentExchangeCloseReasonRoundLimit || exClosed["roundsUsed"] != float64(2) {
			t.Fatalf("expected closed round-limit roundsUsed=2, got %v", exClosed)
		}

		// Round 3 ask and post-close answer are refused (exit 10, status invalid).
		q3Res, q3SC := callSender(mcpAgentsToolName, map[string]any{
			"action":   "ask",
			"exchange": exID,
			"ticket":   "FILEDO-1960",
			"text":     "Too late question?",
			"agent-id": "qa-asker-1",
		})
		if q3Res["isError"] != true || q3SC["exitCode"] != float64(10) || q3SC["data"].(map[string]any)["status"] != agentsStatusInvalid {
			t.Fatalf("expected round 3 ask refused 10/invalid, got res=%v sc=%v", q3Res, q3SC)
		}
		a3Res, a3SC := callSender(mcpAgentsToolName, map[string]any{
			"action":   "answer",
			"exchange": exID,
			"text":     "Too late answer.",
			"agent-id": "qa-responder-1",
		})
		if a3Res["isError"] != true || a3SC["exitCode"] != float64(10) || a3SC["data"].(map[string]any)["status"] != agentsStatusInvalid {
			t.Fatalf("expected post-close answer refused 10/invalid, got res=%v sc=%v", a3Res, a3SC)
		}

		// Owner can read the complete 4-turn transcript via MCP and CLI.
		exRes, exSC := callSender(mcpAgentsToolName, map[string]any{
			"action":   "exchanges",
			"exchange": exID,
			"ticket":   "FILEDO-1960",
			"status":   "closed",
		})
		if exRes["isError"] != false || exSC["exitCode"] != float64(0) {
			t.Fatalf("mcp exchanges failed: res=%v sc=%v", exRes, exSC)
		}
		exList := exSC["data"].(map[string]any)["exchanges"].([]any)
		if len(exList) != 1 || len(exList[0].(map[string]any)["turns"].([]any)) != 4 {
			t.Fatalf("expected 1 exchange with 4 turns from MCP, got %v", exList)
		}

		cliDoc, cliCode := cliAgentsJSON(t, stateDir, "exchanges", "--id", exID)
		if cliCode != 0 {
			t.Fatalf("cli exchanges failed: code=%d doc=%v", cliCode, cliDoc)
		}
		cliList := cliDoc["data"].(map[string]any)["exchanges"].([]any)
		if len(cliList) != 1 || len(cliList[0].(map[string]any)["turns"].([]any)) != 4 {
			t.Fatalf("expected 1 exchange with 4 turns from CLI, got %v", cliList)
		}
	})

	t.Run("6_QuestionWithoutTicketRefused", func(t *testing.T) {
		for _, tc := range []struct {
			label string
			args  map[string]any
		}{
			{
				label: "missing-ticket",
				args: map[string]any{
					"action":   "ask",
					"to-agent": "qa-responder-1",
					"text":     "Unscoped question?",
					"agent-id": "qa-asker-1",
				},
			},
			{
				label: "whitespace-ticket",
				args: map[string]any{
					"action":   "ask",
					"to-agent": "qa-responder-1",
					"ticket":   "   ",
					"text":     "Blank ticket question?",
					"agent-id": "qa-asker-1",
				},
			},
		} {
			res, sc := callSender(mcpAgentsToolName, tc.args)
			if res["isError"] != true || sc["exitCode"] != float64(10) || sc["reason"] != reasonBadArgument {
				t.Fatalf("%s: expected exit 10/bad-argument, got res=%v sc=%v", tc.label, res, sc)
			}
		}

		cfg, err := parseAgentsConfig(rawSettings, filepath.Join(stateDir, cliSettingsFileName))
		if err != nil {
			t.Fatal(err)
		}
		direct := AskAgentQuestion(cfg, agentAskRequest{
			ToAgent: "qa-responder-1",
			Text:    "Direct unscoped question?",
			Sender:  agentIdentity{ID: "qa-asker-1"},
		})
		if direct.Status != agentsStatusInvalid {
			t.Fatalf("direct AskAgentQuestion without ticket status = %q, want %q", direct.Status, agentsStatusInvalid)
		}
	})
}
