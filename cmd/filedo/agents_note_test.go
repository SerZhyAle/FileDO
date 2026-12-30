//go:build windows

package main

import (
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"sync"
	"testing"
	"time"

	"filedo/statedir"
)

func setupAgentsNoteTestEnv(t *testing.T, extra map[string]interface{}) (stateDir, msgDir string, cfg agentsConfig) {
	t.Helper()
	stateDir = t.TempDir()
	msgDir = filepath.Join(t.TempDir(), "store")
	if err := os.MkdirAll(msgDir, 0o700); err != nil {
		t.Fatal(err)
	}
	t.Setenv(statedir.EnvOverride, stateDir)
	agentsMap := map[string]interface{}{
		"messagesDir": msgDir,
		"idEnv":       []string{"TEST_NOTE_AGENT_ID"},
		"projectEnv":  "TEST_NOTE_PROJECT",
		"ticketEnv":   "TEST_NOTE_TICKET",
	}
	for k, v := range extra {
		agentsMap[k] = v
	}
	raw, err := json.Marshal(map[string]interface{}{"agents": agentsMap})
	if err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(stateDir, cliSettingsFileName), raw, 0o600); err != nil {
		t.Fatal(err)
	}
	cfg, err = loadAgentsConfig()
	if err != nil {
		t.Fatal(err)
	}
	return stateDir, msgDir, cfg
}

func newTestNoteTracker(now time.Time, env map[string]string) *mcpAgentsNoteTracker {
	cur := now
	return &mcpAgentsNoteTracker{
		nowFn: func() time.Time { return cur },
		getenvFn: func(key string) string {
			return env[key]
		},
		ancestorsFn: func() ([]agentAncestorProcess, error) {
			return []agentAncestorProcess{{PID: 4242, Name: "sample-host.exe", StartTicks: 100}}, nil
		},
	}
}

func mustSendNoteMsg(t *testing.T, cfg agentsConfig, req agentSendRequest, at time.Time) *agentMessage {
	t.Helper()
	res := sendAgentMessageAt(cfg, req, at)
	if res.Status != agentsStatusOK || res.Sent == nil {
		t.Fatalf("send failed: %+v", res)
	}
	return res.Sent
}

func TestAgentNote_PriorityTieBreakAndZeroText(t *testing.T) {
	_, msgDir, cfg := setupAgentsNoteTestEnv(t, nil)
	base := time.Date(2026, 12, 29, 10, 0, 0, 0, time.UTC)
	env := map[string]string{"TEST_NOTE_AGENT_ID": "agent-recv"}
	tr := newTestNoteTracker(base.Add(5*time.Minute), env)

	// Send info (newest), attention, pause, and two stops at identical timestamp (tie-break by smaller ID).
	mustSendNoteMsg(t, cfg, agentSendRequest{
		Kind: agentMsgKindInfo, ToAgent: "agent-recv", MsgID: "msg-info-1",
		Sender: agentIdentity{ID: "s-info", Name: "InfoSender"}, Text: "secret body info",
	}, base.Add(4*time.Minute))
	mustSendNoteMsg(t, cfg, agentSendRequest{
		Kind: agentMsgKindAttention, ToAgent: "agent-recv", MsgID: "msg-attn-1",
		Sender: agentIdentity{ID: "s-attn", Name: "AttnSender"}, Text: "secret body attn",
	}, base.Add(3*time.Minute))
	mustSendNoteMsg(t, cfg, agentSendRequest{
		Kind: agentMsgKindPause, ToAgent: "agent-recv", MsgID: "msg-pause-1", TTLMinutes: 60,
		Sender: agentIdentity{ID: "s-pause", Name: "PauseSender"}, Text: "secret body pause",
	}, base.Add(2*time.Minute))
	mustSendNoteMsg(t, cfg, agentSendRequest{
		Kind: agentMsgKindStop, ToAgent: "agent-recv", MsgID: "msg-stop-z",
		Sender: agentIdentity{ID: "s-stop-z", Name: "StopZ"}, Text: "STOP IMMEDIATELY SECRET",
	}, base.Add(1*time.Minute))
	mustSendNoteMsg(t, cfg, agentSendRequest{
		Kind: agentMsgKindStop, ToAgent: "agent-recv", MsgID: "msg-stop-a",
		Sender: agentIdentity{ID: "s-stop-a"}, Text: "STOP ORDER A",
	}, base.Add(1*time.Minute))

	note := tr.checkAndMark(nil)
	if note == nil {
		t.Fatal("expected note, got nil")
	}
	if note.Waiting != 5 || note.TopKind != agentMsgKindStop || note.Sender != "s-stop-a" || note.ReadWith != mcpAgentsToolName {
		t.Fatalf("unexpected note: %+v", note)
	}
	// Verify JSON carries zero message text or extra fields.
	raw, err := json.Marshal(note)
	if err != nil {
		t.Fatal(err)
	}
	var m map[string]interface{}
	if err := json.Unmarshal(raw, &m); err != nil {
		t.Fatal(err)
	}
	if len(m) != 4 {
		t.Fatalf("expected exactly 4 keys in note JSON, got %v", m)
	}
	if _, err := os.Stat(filepath.Join(msgDir, "acks")); !os.IsNotExist(err) {
		t.Fatalf("read-only note check must not create acks directory (err=%v)", err)
	}

	// Second check: info and attention were noted once; 1 pause + 2 stops remain.
	note2 := tr.checkAndMark(nil)
	if note2 == nil || note2.Waiting != 3 || note2.TopKind != agentMsgKindStop {
		t.Fatalf("expected 3 urgent messages on second check, got %+v", note2)
	}

	// Newer stop message beats older stops on tie-break by newest at.
	mustSendNoteMsg(t, cfg, agentSendRequest{
		Kind: agentMsgKindStop, ToAgent: "agent-recv", MsgID: "msg-stop-new",
		Sender: agentIdentity{ID: "s-new", Name: "NewerStop"}, Text: "newer stop",
	}, base.Add(4*time.Minute+30*time.Second))
	note3 := tr.checkAndMark(nil)
	if note3 == nil || note3.Waiting != 4 || note3.TopKind != agentMsgKindStop || note3.Sender != "NewerStop" {
		t.Fatalf("expected NewerStop to win tie-break, got %+v", note3)
	}
}

func TestAgentNote_RepeatRulesAndExpiry(t *testing.T) {
	_, _, cfg := setupAgentsNoteTestEnv(t, nil)
	base := time.Date(2026, 12, 29, 10, 0, 0, 0, time.UTC)
	now := base.Add(time.Minute)
	env := map[string]string{"TEST_NOTE_AGENT_ID": "agent-r"}
	tr := newTestNoteTracker(now, env)
	tr.nowFn = func() time.Time { return now }

	// Non-urgent info and attention are noted once on arrival.
	mustSendNoteMsg(t, cfg, agentSendRequest{
		Kind: agentMsgKindInfo, ToAgent: "agent-r", MsgID: "msg-i1",
		Sender: agentIdentity{ID: "s1", Name: "Lead"}, Text: "fyi",
	}, base)
	if n := tr.checkAndMark(nil); n == nil || n.Waiting != 1 || n.TopKind != agentMsgKindInfo {
		t.Fatalf("first info check: %+v", n)
	}
	if n := tr.checkAndMark(nil); n != nil {
		t.Fatalf("second info check should be nil, got %+v", n)
	}

	mustSendNoteMsg(t, cfg, agentSendRequest{
		Kind: agentMsgKindAttention, ToAgent: "agent-r", MsgID: "msg-a1",
		Sender: agentIdentity{ID: "s1", Name: "Lead"}, Text: "heads up",
	}, base.Add(10*time.Second))
	if n := tr.checkAndMark(nil); n == nil || n.Waiting != 1 || n.TopKind != agentMsgKindAttention {
		t.Fatalf("first attention check: %+v", n)
	}
	if n := tr.checkAndMark(nil); n != nil {
		t.Fatalf("second attention check should be nil, got %+v", n)
	}

	// Active pause repeats until expired or confirmed.
	pauseMsg := mustSendNoteMsg(t, cfg, agentSendRequest{
		Kind: agentMsgKindPause, ToAgent: "agent-r", MsgID: "msg-p1", TTLMinutes: 5,
		Sender: agentIdentity{ID: "s2", Name: "Pauser"}, Text: "pause briefly",
	}, base)
	if n := tr.checkAndMark(nil); n == nil || n.Waiting != 1 || n.TopKind != agentMsgKindPause {
		t.Fatalf("first pause check: %+v", n)
	}
	if n := tr.checkAndMark(nil); n == nil || n.Waiting != 1 || n.TopKind != agentMsgKindPause {
		t.Fatalf("active pause must repeat: %+v", n)
	}
	// Advance past pause expiry (5m).
	now = base.Add(6 * time.Minute)
	if n := tr.checkAndMark(nil); n != nil {
		t.Fatalf("expired pause should stop repeating, got %+v", n)
	}
	_ = pauseMsg

	// Unconfirmed stop repeats until confirmed, then clears immediately.
	stopMsg := mustSendNoteMsg(t, cfg, agentSendRequest{
		Kind: agentMsgKindStop, ToAgent: "agent-r", MsgID: "msg-s1",
		Sender: agentIdentity{ID: "s3", Name: "Stopper"}, Text: "stop now",
	}, now.Add(-time.Second))
	if n := tr.checkAndMark(nil); n == nil || n.Waiting != 1 || n.TopKind != agentMsgKindStop {
		t.Fatalf("first stop check: %+v", n)
	}
	if n := tr.checkAndMark(nil); n == nil || n.Waiting != 1 || n.TopKind != agentMsgKindStop {
		t.Fatalf("unconfirmed stop must repeat: %+v", n)
	}
	cf := confirmAgentMessageAt(cfg, agentConfirmRequest{
		MsgID:    stopMsg.ID,
		Receiver: agentIdentity{ID: "agent-r", Name: "agent-r"},
	}, now)
	if cf.Status != agentsStatusOK {
		t.Fatalf("confirm failed: %+v", cf)
	}
	if n := tr.checkAndMark(nil); n != nil {
		t.Fatalf("confirmed stop should clear, got %+v", n)
	}
}

func TestAgentNote_PrefilterZeroJSONOpensAndTargets(t *testing.T) {
	_, msgDir, cfg := setupAgentsNoteTestEnv(t, nil)
	base := time.Date(2026, 12, 29, 10, 0, 0, 0, time.UTC)
	env := map[string]string{
		"TEST_NOTE_AGENT_ID": "agent-me",
		"TEST_NOTE_PROJECT":  "ProjOne",
		"TEST_NOTE_TICKET":   "T-100",
	}
	tr := newTestNoteTracker(base.Add(time.Minute), env)

	// Populate 100 messages for other agents/projects/tickets.
	for i := 0; i < 100; i++ {
		var req agentSendRequest
		req.Kind = agentMsgKindInfo
		req.MsgID = fmt.Sprintf("msg-other-%03d", i)
		req.Sender = agentIdentity{ID: "other-s"}
		req.Text = "not for caller"
		switch i % 3 {
		case 0:
			req.ToAgent = fmt.Sprintf("agent-other-%d", i)
		case 1:
			req.ToProject = "OtherProj"
		case 2:
			req.ToTicket = "T-999"
		}
		mustSendNoteMsg(t, cfg, req, base)
	}

	if n := tr.checkAndMark(nil); n != nil {
		t.Fatalf("expected nil for unrelated messages, got %+v", n)
	}
	if opens := tr.jsonOpenCount.Load(); opens != 0 {
		t.Fatalf("expected 0 JSON opens when no filename matches, got %d", opens)
	}
	if _, err := os.Stat(filepath.Join(msgDir, "acks")); !os.IsNotExist(err) {
		t.Fatalf("expected no acks dir after zero-match check, err=%v", err)
	}

	// Case-insensitive project and ticket targets match caller.
	mustSendNoteMsg(t, cfg, agentSendRequest{
		Kind: agentMsgKindAttention, ToProject: "projone", MsgID: "msg-proj-hit",
		Sender: agentIdentity{ID: "s-proj", Name: "ProjLead"}, Text: "proj note",
	}, base.Add(10*time.Second))
	mustSendNoteMsg(t, cfg, agentSendRequest{
		Kind: agentMsgKindInfo, ToTicket: "t-100", MsgID: "msg-tkt-hit",
		Sender: agentIdentity{ID: "s-tkt", Name: "TktPeer"}, Text: "ticket note",
	}, base.Add(20*time.Second))
	if n := tr.checkAndMark(nil); n == nil || n.Waiting != 2 || n.TopKind != agentMsgKindAttention || n.Sender != "ProjLead" {
		t.Fatalf("expected project+ticket hits, got %+v", n)
	}
	// Repeating check skips both already-noted files BEFORE opening JSON.
	opensBefore := tr.jsonOpenCount.Load()
	if n := tr.checkAndMark(nil); n != nil {
		t.Fatalf("expected nil on repeat check, got %+v", n)
	}
	if got := tr.jsonOpenCount.Load(); got != opensBefore {
		t.Fatalf("expected 0 JSON opens for already-noted messages, got +%d", got-opensBefore)
	}
}

func TestAgentNote_CachingAndRefresh(t *testing.T) {
	stateDir, msgDir, _ := setupAgentsNoteTestEnv(t, nil)
	env := map[string]string{"TEST_NOTE_AGENT_ID": "agent-cache"}
	tr := newTestNoteTracker(time.Now().UTC(), env)
	ci1 := &agentMCPClientInfo{Name: "client-a", Version: "1.0"}

	for i := 0; i < 10; i++ {
		if n := tr.checkAndMark(ci1); n != nil {
			t.Fatalf("unexpected note: %+v", n)
		}
	}
	if tr.configParseCount != 1 {
		t.Fatalf("configParseCount=%d, want 1", tr.configParseCount)
	}
	if tr.identityResolveCount != 1 {
		t.Fatalf("identityResolveCount=%d, want 1", tr.identityResolveCount)
	}

	// Changing clientInfo refreshes identity without re-parsing config.
	ci2 := &agentMCPClientInfo{Name: "client-b", Version: "2.0"}
	_ = tr.checkAndMark(ci2)
	if tr.configParseCount != 1 {
		t.Fatalf("configParseCount=%d after clientInfo change, want 1", tr.configParseCount)
	}
	if tr.identityResolveCount != 2 {
		t.Fatalf("identityResolveCount=%d after clientInfo change, want 2", tr.identityResolveCount)
	}

	// Updating cli-settings.json (size + modTime) refreshes config and identity when idEnv changes.
	cfgPath := filepath.Join(stateDir, cliSettingsFileName)
	raw, _ := json.Marshal(map[string]interface{}{
		"agents": map[string]interface{}{
			"messagesDir": msgDir,
			"idEnv":       []string{"TEST_NOTE_AGENT_ID_V2"},
		},
	})
	if err := os.WriteFile(cfgPath, raw, 0o600); err != nil {
		t.Fatal(err)
	}
	future := time.Now().Add(2 * time.Second)
	_ = os.Chtimes(cfgPath, future, future)

	_ = tr.checkAndMark(ci2)
	if tr.configParseCount != 2 {
		t.Fatalf("configParseCount=%d after settings update, want 2", tr.configParseCount)
	}
	if tr.identityResolveCount != 3 {
		t.Fatalf("identityResolveCount=%d after idEnv change, want 3", tr.identityResolveCount)
	}
}

func TestAgentNote_FailOpen(t *testing.T) {
	// 1. Unconfigured (no cli-settings.json).
	stateDir := t.TempDir()
	t.Setenv(statedir.EnvOverride, stateDir)
	tr := newTestNoteTracker(time.Now().UTC(), map[string]string{"TEST_NOTE_AGENT_ID": "a"})
	if n := tr.checkAndMark(nil); n != nil {
		t.Fatalf("unconfigured should return nil, got %+v", n)
	}

	// 2. Invalid JSON in cli-settings.json.
	cfgPath := filepath.Join(stateDir, cliSettingsFileName)
	if err := os.WriteFile(cfgPath, []byte("{bad"), 0o600); err != nil {
		t.Fatal(err)
	}
	future := time.Now().Add(2 * time.Second)
	_ = os.Chtimes(cfgPath, future, future)
	if n := tr.checkAndMark(nil); n != nil {
		t.Fatalf("invalid settings should fail open, got %+v", n)
	}

	// 3. Missing messagesDir.
	missingDir := filepath.Join(t.TempDir(), "does-not-exist")
	raw, _ := json.Marshal(map[string]interface{}{"agents": map[string]interface{}{"messagesDir": missingDir}})
	if err := os.WriteFile(cfgPath, raw, 0o600); err != nil {
		t.Fatal(err)
	}
	future = future.Add(2 * time.Second)
	_ = os.Chtimes(cfgPath, future, future)
	if n := tr.checkAndMark(nil); n != nil {
		t.Fatalf("missing messagesDir should fail open, got %+v", n)
	}

	// 4. File blocking messagesDir.
	blockingFile := filepath.Join(t.TempDir(), "not-a-dir")
	if err := os.WriteFile(blockingFile, []byte("x"), 0o600); err != nil {
		t.Fatal(err)
	}
	raw, _ = json.Marshal(map[string]interface{}{"agents": map[string]interface{}{"messagesDir": blockingFile}})
	if err := os.WriteFile(cfgPath, raw, 0o600); err != nil {
		t.Fatal(err)
	}
	future = future.Add(2 * time.Second)
	_ = os.Chtimes(cfgPath, future, future)
	if n := tr.checkAndMark(nil); n != nil {
		t.Fatalf("file blocking messagesDir should fail open, got %+v", n)
	}

	// 5. Corrupt message JSON alongside valid message still notes valid one.
	_, msgDir, cfg := setupAgentsNoteTestEnv(t, nil)
	base := time.Date(2026, 12, 29, 10, 0, 0, 0, time.UTC)
	tr2 := newTestNoteTracker(base.Add(time.Minute), map[string]string{"TEST_NOTE_AGENT_ID": "a"})
	mustSendNoteMsg(t, cfg, agentSendRequest{
		Kind: agentMsgKindInfo, ToAgent: "a", MsgID: "msg-valid-1",
		Sender: agentIdentity{ID: "s", Name: "Sender"}, Text: "valid",
	}, base)
	corruptPath := filepath.Join(msgDir, "messages", "20261229T100000000Z_stop_agent_a_msg-corrupt-1.json")
	if err := os.WriteFile(corruptPath, []byte("{broken"), 0o600); err != nil {
		t.Fatal(err)
	}
	n := tr2.checkAndMark(nil)
	if n == nil || n.Waiting != 1 || n.TopKind != agentMsgKindInfo || n.Sender != "Sender" {
		t.Fatalf("expected valid message despite corrupt sibling, got %+v", n)
	}
}

func TestAgentNote_ConcurrentOnceOnly(t *testing.T) {
	_, _, cfg := setupAgentsNoteTestEnv(t, nil)
	base := time.Date(2026, 12, 29, 10, 0, 0, 0, time.UTC)
	tr := newTestNoteTracker(base.Add(time.Minute), map[string]string{"TEST_NOTE_AGENT_ID": "agent-c"})
	mustSendNoteMsg(t, cfg, agentSendRequest{
		Kind: agentMsgKindInfo, ToAgent: "agent-c", MsgID: "msg-race-1",
		Sender: agentIdentity{ID: "s", Name: "Sender"}, Text: "once only",
	}, base)

	const workers = 16
	var wg sync.WaitGroup
	var mu sync.Mutex
	hits := 0
	for i := 0; i < workers; i++ {
		wg.Add(1)
		go func() {
			defer wg.Done()
			if n := tr.checkAndMark(nil); n != nil {
				mu.Lock()
				hits++
				mu.Unlock()
			}
		}()
	}
	wg.Wait()
	if hits != 1 {
		t.Fatalf("expected exactly 1 goroutine to observe non-urgent note, got %d", hits)
	}
}

func TestAgentNote_NoMessageOverhead(t *testing.T) {
	const iters = 2000
	limit := 5000.0 // us per call
	if os.Getenv("CI") != "" {
		limit = 25000 // a shared GitHub runner lists a folder several times slower
	}
	base := time.Date(2026, 12, 29, 10, 0, 0, 0, time.UTC)
	env := map[string]string{"TEST_NOTE_AGENT_ID": "agent-bench"}
	measure := func(label string, tr *mcpAgentsNoteTracker) {
		t.Helper()
		// Warm cache once.
		if n := tr.checkAndMark(nil); n != nil {
			t.Fatalf("%s warmup expected nil, got %+v", label, n)
		}
		opensBefore := tr.jsonOpenCount.Load()
		start := time.Now()
		for i := 0; i < iters; i++ {
			if n := tr.checkAndMark(nil); n != nil {
				t.Fatalf("%s iter %d expected nil, got %+v", label, i, n)
			}
		}
		elapsed := time.Since(start)
		opens := tr.jsonOpenCount.Load() - opensBefore
		usPerCall := float64(elapsed.Microseconds()) / float64(iters)
		t.Logf("overhead[%s]: %d calls in %v (%.2f us/call, jsonOpens=%d, configParses=%d, identityResolves=%d)",
			label, iters, elapsed, usPerCall, opens, tr.configParseCount, tr.identityResolveCount)
		if opens != 0 {
			t.Fatalf("%s expected 0 JSON opens, got %d", label, opens)
		}
		if usPerCall > limit {
			t.Fatalf("%s overhead too high: %.2f us/call (> %.0f us)", label, usPerCall, limit)
		}
	}

	// 1. Unconfigured.
	t.Setenv(statedir.EnvOverride, t.TempDir())
	measure("unconfigured", newTestNoteTracker(base, env))

	// 2. Configured empty messages/.
	_, msgDir, cfg := setupAgentsNoteTestEnv(t, nil)
	if err := os.MkdirAll(filepath.Join(msgDir, "messages"), 0o700); err != nil {
		t.Fatal(err)
	}
	measure("empty-messages", newTestNoteTracker(base, env))

	// 3. Configured populated messages/ for other agents (100 files).
	for i := 0; i < 100; i++ {
		mustSendNoteMsg(t, cfg, agentSendRequest{
			Kind: agentMsgKindInfo, ToAgent: fmt.Sprintf("other-%03d", i), MsgID: fmt.Sprintf("msg-o-%03d", i),
			Sender: agentIdentity{ID: "sender"}, Text: "unrelated message body",
		}, base)
	}
	measure("populated-100-others", newTestNoteTracker(base.Add(time.Minute), env))
}

func BenchmarkAgentNote_NoMessage(b *testing.B) {
	base := time.Date(2026, 12, 29, 10, 0, 0, 0, time.UTC)
	env := map[string]string{"TEST_NOTE_AGENT_ID": "agent-bench"}

	b.Run("unconfigured", func(b *testing.B) {
		b.Setenv(statedir.EnvOverride, b.TempDir())
		tr := newTestNoteTracker(base, env)
		_ = tr.checkAndMark(nil)
		b.ResetTimer()
		for i := 0; i < b.N; i++ {
			_ = tr.checkAndMark(nil)
		}
	})

	b.Run("empty", func(b *testing.B) {
		stateDir := b.TempDir()
		msgDir := filepath.Join(b.TempDir(), "store")
		_ = os.MkdirAll(filepath.Join(msgDir, "messages"), 0o700)
		b.Setenv(statedir.EnvOverride, stateDir)
		raw, _ := json.Marshal(map[string]interface{}{"agents": map[string]interface{}{"messagesDir": msgDir, "idEnv": []string{"TEST_NOTE_AGENT_ID"}}})
		_ = os.WriteFile(filepath.Join(stateDir, cliSettingsFileName), raw, 0o600)
		tr := newTestNoteTracker(base, env)
		_ = tr.checkAndMark(nil)
		b.ResetTimer()
		for i := 0; i < b.N; i++ {
			_ = tr.checkAndMark(nil)
		}
	})

	b.Run("populated-100-others", func(b *testing.B) {
		stateDir := b.TempDir()
		msgDir := filepath.Join(b.TempDir(), "store")
		_ = os.MkdirAll(filepath.Join(msgDir, "messages"), 0o700)
		b.Setenv(statedir.EnvOverride, stateDir)
		raw, _ := json.Marshal(map[string]interface{}{"agents": map[string]interface{}{"messagesDir": msgDir, "idEnv": []string{"TEST_NOTE_AGENT_ID"}}})
		_ = os.WriteFile(filepath.Join(stateDir, cliSettingsFileName), raw, 0o600)
		cfg, _ := loadAgentsConfig()
		for i := 0; i < 100; i++ {
			_ = sendAgentMessageAt(cfg, agentSendRequest{
				Kind: agentMsgKindInfo, ToAgent: fmt.Sprintf("other-%03d", i), MsgID: fmt.Sprintf("msg-b-%03d", i),
				Sender: agentIdentity{ID: "sender"}, Text: "unrelated",
			}, base)
		}
		tr := newTestNoteTracker(base.Add(time.Minute), env)
		_ = tr.checkAndMark(nil)
		b.ResetTimer()
		for i := 0; i < b.N; i++ {
			_ = tr.checkAndMark(nil)
		}
	})
}

func TestAgentNote_SkipsSessionHostDelivered(t *testing.T) {
	_, msgDir, cfg := setupAgentsNoteTestEnv(t, nil)
	base := time.Date(2026, 12, 29, 10, 0, 0, 0, time.UTC)
	acksDir := filepath.Join(msgDir, "acks")
	if err := os.MkdirAll(acksDir, 0o700); err != nil {
		t.Fatal(err)
	}
	writeAck := func(msgID string, content []byte) {
		t.Helper()
		p := filepath.Join(acksDir, buildAgentAckFilename(msgID, "agent-dedup", agentAckDelivered))
		if err := os.WriteFile(p, content, 0o600); err != nil {
			t.Fatal(err)
		}
	}
	ackJSON := func(msgID, via string) []byte {
		t.Helper()
		rec := agentAckRecord{
			Schema:       agentMessagesSchema,
			MsgID:        msgID,
			ReceiverID:   "agent-dedup",
			ReceiverName: "agent-dedup",
			State:        agentAckDelivered,
			At:           base.Format(time.RFC3339Nano),
			Via:          via,
		}
		b, err := json.Marshal(rec)
		if err != nil {
			t.Fatal(err)
		}
		return b
	}

	// All four kinds delivered via session-host (including one with UTF-8 BOM) must be skipped with 0 message JSON opens.
	hostCases := []struct {
		kind string
		id   string
		ttl  int
		bom  bool
	}{
		{agentMsgKindStop, "msg-host-stop", 0, false},
		{agentMsgKindPause, "msg-host-pause", 60, true},
		{agentMsgKindAttention, "msg-host-attn", 0, false},
		{agentMsgKindInfo, "msg-host-info", 0, false},
	}
	for _, tc := range hostCases {
		mustSendNoteMsg(t, cfg, agentSendRequest{
			Kind: tc.kind, ToAgent: "agent-dedup", MsgID: tc.id, TTLMinutes: tc.ttl,
			Sender: agentIdentity{ID: "lead", Name: "Lead"}, Text: "host delivered " + tc.kind,
		}, base)
		raw := ackJSON(tc.id, agentAckViaSessionHost)
		if tc.bom {
			raw = append([]byte{0xEF, 0xBB, 0xBF}, raw...)
		}
		writeAck(tc.id, raw)
	}

	tr := newTestNoteTracker(base.Add(time.Minute), map[string]string{"TEST_NOTE_AGENT_ID": "agent-dedup"})
	opensBefore := tr.jsonOpenCount.Load()
	if n := tr.checkAndMark(nil); n != nil {
		t.Fatalf("expected nil when all messages have via=session-host ack, got %+v", n)
	}
	if got := tr.jsonOpenCount.Load(); got != opensBefore {
		t.Fatalf("expected 0 message JSON opens for session-host delivered messages, got +%d", got-opensBefore)
	}

	// Messages with via=hook, via=read, empty via (0.1), or corrupt/empty delivered ack must NOT be skipped.
	nonHostCases := []struct {
		id  string
		raw []byte
	}{
		{"msg-via-hook", ackJSON("msg-via-hook", agentAckViaHook)},
		{"msg-via-read", ackJSON("msg-via-read", agentAckViaRead)},
		{"msg-via-empty", ackJSON("msg-via-empty", "")},
		{"msg-via-corrupt", []byte("{not-json")},
		{"msg-via-blank", []byte("   ")},
	}
	for i, tc := range nonHostCases {
		mustSendNoteMsg(t, cfg, agentSendRequest{
			Kind: agentMsgKindAttention, ToAgent: "agent-dedup", MsgID: tc.id,
			Sender: agentIdentity{ID: "lead", Name: "Lead"}, Text: "non-host " + tc.id,
		}, base.Add(time.Duration(i)*time.Second))
		writeAck(tc.id, tc.raw)
	}

	n := tr.checkAndMark(nil)
	if n == nil || n.Waiting != len(nonHostCases) || n.TopKind != agentMsgKindAttention {
		t.Fatalf("expected all %d non-session-host messages to remain eligible, got %+v", len(nonHostCases), n)
	}
}
