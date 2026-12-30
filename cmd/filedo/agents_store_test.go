package main

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"regexp"
	"strings"
	"sync"
	"testing"
	"time"

	"filedo/sessionhost"
	"filedo/statedir"
)

func testAgentsStoreConfig(t *testing.T) agentsConfig {
	t.Helper()
	t.Setenv(statedir.EnvOverride, t.TempDir())
	return agentsConfig{
		Path:        "cli-settings.json",
		Configured:  true,
		MessagesDir: filepath.Join(t.TempDir(), "messages-store"),
	}
}

func TestAgentStore_ConcurrentWritersLoseZeroMessages(t *testing.T) {
	cfg := testAgentsStoreConfig(t)
	if err := os.MkdirAll(cfg.MessagesDir, 0o700); err != nil {
		t.Fatal(err)
	}

	const writers = 20
	const perWriter = 5
	const total = writers * perWriter

	var wg sync.WaitGroup
	errCh := make(chan error, total)
	seenCh := make(chan string, total)

	for w := 0; w < writers; w++ {
		wg.Add(1)
		go func(worker int) {
			defer wg.Done()
			for i := 0; i < perWriter; i++ {
				res := SendAgentMessage(cfg, agentSendRequest{
					Kind:      agentMsgKindInfo,
					ToProject: "proj-alpha",
					Sender: agentIdentity{
						ID:      fmt.Sprintf("writer-%d", worker),
						Name:    fmt.Sprintf("w-%d", worker),
						Program: "tool-a",
						Project: "proj-alpha",
					},
					Text: fmt.Sprintf("msg %d-%d", worker, i),
				})
				if res.Status != agentsStatusOK || res.Sent == nil {
					errCh <- fmt.Errorf("worker %d iter %d: status=%s msg=%s", worker, i, res.Status, res.Message)
					return
				}
				seenCh <- res.Sent.ID
			}
		}(w)
	}
	wg.Wait()
	close(errCh)
	close(seenCh)

	for err := range errCh {
		t.Fatal(err)
	}
	ids := make(map[string]bool, total)
	for id := range seenCh {
		if ids[id] {
			t.Fatalf("duplicate message id %q", id)
		}
		ids[id] = true
	}
	if len(ids) != total {
		t.Fatalf("sent ids = %d, want %d", len(ids), total)
	}

	entries, err := os.ReadDir(filepath.Join(cfg.MessagesDir, "messages"))
	if err != nil {
		t.Fatal(err)
	}
	if len(entries) != total {
		t.Fatalf("files on disk = %d, want %d", len(entries), total)
	}
	for _, e := range entries {
		if strings.Contains(e.Name(), ".tmp-") {
			t.Fatalf("leftover temp file: %s", e.Name())
		}
		if !agentMessageFileRegex.Get().MatchString(e.Name()) {
			t.Fatalf("filename violates grammar: %s", e.Name())
		}
	}

	readRes := ReadAgentMessages(cfg, agentReadRequest{
		Caller:        agentIdentity{ID: "reader-1", Project: "proj-alpha"},
		NoDeliveryAck: true,
	})
	if readRes.Status != agentsStatusOK || len(readRes.Messages) != total {
		t.Fatalf("read status=%s count=%d, want %d", readRes.Status, len(readRes.Messages), total)
	}
}

func TestAgentStore_ConcurrentReceiversConfirmProjectMessage(t *testing.T) {
	cfg := testAgentsStoreConfig(t)
	now := time.Date(2026, 12, 29, 10, 0, 0, 0, time.UTC)
	sendRes := sendAgentMessageAt(cfg, agentSendRequest{
		Kind:       agentMsgKindPause,
		ToProject:  "proj-shared",
		Sender:     agentIdentity{ID: "sender-1", Name: "s1", Program: "tool-a", Project: "proj-other"},
		Text:       "pause builds briefly",
		TTLMinutes: 30,
	}, now)
	if sendRes.Status != agentsStatusOK || sendRes.Sent == nil {
		t.Fatalf("send failed: %+v", sendRes)
	}
	msgID := sendRes.Sent.ID

	const receivers = 16
	var wg sync.WaitGroup
	errCh := make(chan error, receivers)

	for r := 0; r < receivers; r++ {
		wg.Add(1)
		go func(idx int) {
			defer wg.Done()
			id := agentIdentity{ID: fmt.Sprintf("recv-%02d", idx), Name: fmt.Sprintf("r-%02d", idx), Project: "proj-shared"}
			rd := readAgentMessagesAt(cfg, agentReadRequest{Caller: id}, now.Add(time.Second))
			if rd.Status != agentsStatusOK || len(rd.Messages) != 1 {
				errCh <- fmt.Errorf("recv %d read: status=%s len=%d", idx, rd.Status, len(rd.Messages))
				return
			}
			cf := confirmAgentMessageAt(cfg, agentConfirmRequest{MsgID: msgID, Receiver: id, Note: "ok"}, now.Add(2*time.Second))
			if cf.Status != agentsStatusOK || cf.AlreadyConfirmed {
				errCh <- fmt.Errorf("recv %d confirm: %+v", idx, cf)
				return
			}
		}(r)
	}
	wg.Wait()
	close(errCh)
	for err := range errCh {
		t.Fatal(err)
	}

	// Idempotent re-confirm preserves original timestamp.
	firstID := agentIdentity{ID: "recv-00", Name: "r-00", Project: "proj-shared"}
	reconfirm := confirmAgentMessageAt(cfg, agentConfirmRequest{MsgID: msgID, Receiver: firstID, Note: "second"}, now.Add(10*time.Second))
	if reconfirm.Status != agentsStatusOK || !reconfirm.AlreadyConfirmed {
		t.Fatalf("expected AlreadyConfirmed=true, got %+v", reconfirm)
	}
	wantAt := now.Add(2 * time.Second).Format(time.RFC3339Nano)
	if reconfirm.Ack == nil || reconfirm.Ack.At != wantAt || reconfirm.Ack.Note != "ok" {
		t.Fatalf("reconfirm overwrote original ack: %+v (want at=%s note=ok)", reconfirm.Ack, wantAt)
	}

	senderView := readAgentMessagesAt(cfg, agentReadRequest{
		Caller:   agentIdentity{ID: "sender-1", Project: "proj-other"},
		SentByMe: true,
	}, now.Add(15*time.Second))
	if senderView.Status != agentsStatusOK || len(senderView.Messages) != 1 {
		t.Fatalf("sender view failed: %+v", senderView)
	}
	if len(senderView.Messages[0].ConfirmedBy) != receivers {
		t.Fatalf("confirmedBy = %d, want %d", len(senderView.Messages[0].ConfirmedBy), receivers)
	}
	if len(senderView.Messages[0].DeliveredTo) != receivers {
		t.Fatalf("deliveredTo = %d, want %d", len(senderView.Messages[0].DeliveredTo), receivers)
	}
}

func TestAgentStore_DirectMessageInvisibleToNonAddressee(t *testing.T) {
	cfg := testAgentsStoreConfig(t)
	now := time.Date(2026, 12, 29, 10, 0, 0, 0, time.UTC)
	sendRes := sendAgentMessageAt(cfg, agentSendRequest{
		Kind:    agentMsgKindStop,
		ToAgent: "agent-alpha",
		Sender:  agentIdentity{ID: "agent-lead", Program: "tool-a"},
		Text:    "stop editing shared file",
	}, now)
	if sendRes.Status != agentsStatusOK {
		t.Fatalf("send failed: %+v", sendRes)
	}

	otherRead := readAgentMessagesAt(cfg, agentReadRequest{
		Caller: agentIdentity{ID: "agent-beta", Project: "proj-a", Ticket: "T-1"},
	}, now.Add(time.Second))
	if otherRead.Status != agentsStatusOK || len(otherRead.Messages) != 0 {
		t.Fatalf("non-addressee saw direct message: %+v", otherRead)
	}

	// Explicit IncludeOthers surfaces it without writing a delivery ack for beta.
	allRead := readAgentMessagesAt(cfg, agentReadRequest{
		Caller:        agentIdentity{ID: "agent-beta"},
		IncludeOthers: true,
	}, now.Add(time.Second))
	if allRead.Status != agentsStatusOK || len(allRead.Messages) != 1 {
		t.Fatalf("IncludeOthers did not return message: %+v", allRead)
	}
	if len(allRead.Messages[0].DeliveredTo) != 0 {
		t.Fatalf("non-addressee should not record delivery ack: %+v", allRead.Messages[0].DeliveredTo)
	}

	targetRead := readAgentMessagesAt(cfg, agentReadRequest{
		Caller: agentIdentity{ID: "agent-alpha"},
	}, now.Add(2*time.Second))
	if targetRead.Status != agentsStatusOK || len(targetRead.Messages) != 1 {
		t.Fatalf("addressee did not receive direct message: %+v", targetRead)
	}
	if len(targetRead.Messages[0].DeliveredTo) != 1 || targetRead.Messages[0].DeliveredTo[0].ReceiverID != "agent-alpha" {
		t.Fatalf("unexpected deliveredTo: %+v", targetRead.Messages[0].DeliveredTo)
	}
}

func TestAgentStore_ProjectAndTicketTargetedDelivery(t *testing.T) {
	cfg := testAgentsStoreConfig(t)
	now := time.Date(2026, 12, 29, 10, 0, 0, 0, time.UTC)

	pRes := sendAgentMessageAt(cfg, agentSendRequest{
		Kind:      agentMsgKindAttention,
		ToProject: "Sample-Proj",
		Sender:    agentIdentity{ID: "sender-1"},
		Text:      "project heads up",
	}, now)
	if pRes.Status != agentsStatusOK {
		t.Fatalf("project send failed: %+v", pRes)
	}
	tRes := sendAgentMessageAt(cfg, agentSendRequest{
		Kind:     agentMsgKindInfo,
		ToTicket: "DEMO-42",
		Sender:   agentIdentity{ID: "sender-1"},
		Text:     "ticket note",
		Ticket:   "DEMO-42",
		Paths:    []string{"pkg/a.go"},
	}, now.Add(time.Second))
	if tRes.Status != agentsStatusOK {
		t.Fatalf("ticket send failed: %+v", tRes)
	}

	// Case-insensitive project match reaches both agents in that project.
	a1 := agentIdentity{ID: "a-1", Project: "sample-proj"}
	a2 := agentIdentity{ID: "a-2", Project: "SAMPLE-PROJ", Ticket: "demo-42"}

	r1 := readAgentMessagesAt(cfg, agentReadRequest{Caller: a1}, now.Add(2*time.Second))
	if len(r1.Messages) != 1 || r1.Messages[0].ID != pRes.Sent.ID {
		t.Fatalf("a-1 got %+v, want only project message", r1.Messages)
	}
	r2 := readAgentMessagesAt(cfg, agentReadRequest{Caller: a2}, now.Add(2*time.Second))
	if len(r2.Messages) != 2 {
		t.Fatalf("a-2 got %d messages, want 2 (project + ticket)", len(r2.Messages))
	}

	// Confirming for a-1 hides it from a-1 only; a-2 still sees both.
	if cf := confirmAgentMessageAt(cfg, agentConfirmRequest{MsgID: pRes.Sent.ID, Receiver: a1}, now.Add(3*time.Second)); cf.Status != agentsStatusOK {
		t.Fatalf("confirm failed: %+v", cf)
	}
	if r1After := readAgentMessagesAt(cfg, agentReadRequest{Caller: a1}, now.Add(4*time.Second)); len(r1After.Messages) != 0 {
		t.Fatalf("a-1 still saw confirmed project message: %+v", r1After.Messages)
	}
	if r2After := readAgentMessagesAt(cfg, agentReadRequest{Caller: a2}, now.Add(4*time.Second)); len(r2After.Messages) != 2 {
		t.Fatalf("a-2 lost message after a-1 confirmed: %+v", r2After.Messages)
	}
}

func TestAgentStore_ConfirmedHiddenUnlessIncludeConfirmed(t *testing.T) {
	cfg := testAgentsStoreConfig(t)
	now := time.Date(2026, 12, 29, 10, 0, 0, 0, time.UTC)
	receiver := agentIdentity{ID: "agent-r", Name: "recv"}

	sent := sendAgentMessageAt(cfg, agentSendRequest{
		Kind:    agentMsgKindInfo,
		ToAgent: receiver.ID,
		Sender:  agentIdentity{ID: "agent-s"},
		Text:    "check schema",
	}, now)
	if sent.Status != agentsStatusOK {
		t.Fatalf("send failed: %+v", sent)
	}

	if cf := confirmAgentMessageAt(cfg, agentConfirmRequest{MsgID: sent.Sent.ID, Receiver: receiver}, now.Add(time.Second)); cf.Status != agentsStatusOK {
		t.Fatalf("confirm failed: %+v", cf)
	}

	hidden := readAgentMessagesAt(cfg, agentReadRequest{Caller: receiver}, now.Add(2*time.Second))
	if hidden.Status != agentsStatusOK || len(hidden.Messages) != 0 {
		t.Fatalf("confirmed message should be hidden, got %+v", hidden)
	}

	shown := readAgentMessagesAt(cfg, agentReadRequest{Caller: receiver, IncludeConfirmed: true}, now.Add(2*time.Second))
	if shown.Status != agentsStatusOK || len(shown.Messages) != 1 || len(shown.Messages[0].ConfirmedBy) != 1 {
		t.Fatalf("IncludeConfirmed should return message with confirmedBy, got %+v", shown)
	}
}

func TestAgentStore_SenderObservesDeliveryAndConfirmation(t *testing.T) {
	cfg := testAgentsStoreConfig(t)
	now := time.Date(2026, 12, 29, 10, 0, 0, 0, time.UTC)
	sender := agentIdentity{ID: "agent-s", Name: "sender", Program: "tool-a", Project: "p1"}
	receiver := agentIdentity{ID: "agent-r", Name: "receiver", Program: "tool-b", Project: "p2"}

	sent := sendAgentMessageAt(cfg, agentSendRequest{
		Kind:    agentMsgKindAttention,
		ToAgent: receiver.ID,
		Sender:  sender,
		Text:    "please review",
	}, now)
	if sent.Status != agentsStatusOK {
		t.Fatalf("send failed: %+v", sent)
	}

	// Stage 1: neither delivered nor confirmed; SentByMe must not self-deliver.
	v1 := readAgentMessagesAt(cfg, agentReadRequest{Caller: sender, SentByMe: true}, now.Add(time.Second))
	if len(v1.Messages) != 1 || len(v1.Messages[0].DeliveredTo) != 0 || len(v1.Messages[0].ConfirmedBy) != 0 {
		t.Fatalf("expected empty acks initially, got %+v", v1.Messages)
	}

	// Stage 2: delivered.
	if rd := readAgentMessagesAt(cfg, agentReadRequest{Caller: receiver}, now.Add(2*time.Second)); len(rd.Messages) != 1 {
		t.Fatalf("receiver did not read message: %+v", rd)
	}
	v2 := readAgentMessagesAt(cfg, agentReadRequest{Caller: sender, SentByMe: true}, now.Add(3*time.Second))
	if len(v2.Messages[0].DeliveredTo) != 1 || len(v2.Messages[0].ConfirmedBy) != 0 {
		t.Fatalf("expected deliveredTo=1 confirmedBy=0, got %+v", v2.Messages[0])
	}

	// Stage 3: confirmed with redacted note.
	if cf := confirmAgentMessageAt(cfg, agentConfirmRequest{
		MsgID:    sent.Sent.ID,
		Receiver: receiver,
		Note:     "done token=supersecret123",
	}, now.Add(4*time.Second)); cf.Status != agentsStatusOK {
		t.Fatalf("confirm failed: %+v", cf)
	}
	v3 := readAgentMessagesAt(cfg, agentReadRequest{Caller: sender, SentByMe: true}, now.Add(5*time.Second))
	if len(v3.Messages[0].DeliveredTo) != 1 || len(v3.Messages[0].ConfirmedBy) != 1 {
		t.Fatalf("expected deliveredTo=1 confirmedBy=1, got %+v", v3.Messages[0])
	}
	if strings.Contains(v3.Messages[0].ConfirmedBy[0].Note, "supersecret123") {
		t.Fatalf("confirm note leaked secret: %q", v3.Messages[0].ConfirmedBy[0].Note)
	}
}

func TestAgentStore_UnreadableAndUnconfiguredStore(t *testing.T) {
	unconf := defaultAgentsConfig("cli-settings.json")
	if r := ReadAgentMessages(unconf, agentReadRequest{}); r.Status != agentsStatusNotConfigured || len(r.Messages) != 0 {
		t.Fatalf("read unconfigured: %+v", r)
	}
	if s := SendAgentMessage(unconf, agentSendRequest{Kind: agentMsgKindInfo, ToAgent: "a", Sender: agentIdentity{ID: "s"}, Text: "hi"}); s.Status != agentsStatusNotConfigured {
		t.Fatalf("send unconfigured: %+v", s)
	}
	if c := ConfirmAgentMessage(unconf, agentConfirmRequest{MsgID: "msg-1", Receiver: agentIdentity{ID: "a"}}); c.Status != agentsStatusNotConfigured {
		t.Fatalf("confirm unconfigured: %+v", c)
	}

	// Missing configured messagesDir -> unknown (never empty ok).
	missingCfg := agentsConfig{Configured: true, MessagesDir: filepath.Join(t.TempDir(), "missing")}
	if r := ReadAgentMessages(missingCfg, agentReadRequest{Caller: agentIdentity{ID: "a"}}); r.Status != agentsStatusUnknown {
		t.Fatalf("missing messagesDir status=%q, want unknown", r.Status)
	}

	// File as messagesDir -> unknown.
	filePath := filepath.Join(t.TempDir(), "not-a-dir")
	if err := os.WriteFile(filePath, []byte("x"), 0o600); err != nil {
		t.Fatal(err)
	}
	fileCfg := agentsConfig{Configured: true, MessagesDir: filePath}
	if r := ReadAgentMessages(fileCfg, agentReadRequest{Caller: agentIdentity{ID: "a"}}); r.Status != agentsStatusUnknown {
		t.Fatalf("file messagesDir status=%q, want unknown", r.Status)
	}
	if s := SendAgentMessage(fileCfg, agentSendRequest{Kind: agentMsgKindInfo, ToAgent: "a", Sender: agentIdentity{ID: "s"}, Text: "hi"}); s.Status != agentsStatusUnknown {
		t.Fatalf("send to file messagesDir status=%q, want unknown", s.Status)
	}

	// File as messages/ -> unknown.
	badMsgDir := t.TempDir()
	if err := os.WriteFile(filepath.Join(badMsgDir, "messages"), []byte("x"), 0o600); err != nil {
		t.Fatal(err)
	}
	if r := ReadAgentMessages(agentsConfig{Configured: true, MessagesDir: badMsgDir}, agentReadRequest{Caller: agentIdentity{ID: "a"}}); r.Status != agentsStatusUnknown {
		t.Fatalf("file messages/ status=%q, want unknown", r.Status)
	}

	// File as acks/ -> unknown.
	badAckDir := t.TempDir()
	if err := os.WriteFile(filepath.Join(badAckDir, "acks"), []byte("x"), 0o600); err != nil {
		t.Fatal(err)
	}
	if r := ReadAgentMessages(agentsConfig{Configured: true, MessagesDir: badAckDir}, agentReadRequest{Caller: agentIdentity{ID: "a"}}); r.Status != agentsStatusUnknown {
		t.Fatalf("file acks/ status=%q, want unknown", r.Status)
	}

	// Existing readable empty messagesDir without messages/ yet -> ok with 0 messages.
	emptyDir := t.TempDir()
	if r := ReadAgentMessages(agentsConfig{Configured: true, MessagesDir: emptyDir}, agentReadRequest{Caller: agentIdentity{ID: "a"}}); r.Status != agentsStatusOK || len(r.Messages) != 0 {
		t.Fatalf("empty readable messagesDir: %+v", r)
	}

	// Corrupt JSON, unknown schema, and .tmp-* are skipped without failing valid messages.
	cfg := testAgentsStoreConfig(t)
	now := time.Date(2026, 12, 29, 10, 0, 0, 0, time.UTC)
	valid := sendAgentMessageAt(cfg, agentSendRequest{Kind: agentMsgKindInfo, ToAgent: "a", Sender: agentIdentity{ID: "s"}, Text: "ok"}, now)
	if valid.Status != agentsStatusOK {
		t.Fatalf("valid send failed: %+v", valid)
	}
	msgsDir := filepath.Join(cfg.MessagesDir, "messages")
	_ = os.WriteFile(filepath.Join(msgsDir, "20261229T100000000Z_info_agent_a_msg-bad-1.json"), []byte("{corrupt"), 0o600)
	_ = os.WriteFile(filepath.Join(msgsDir, "20261229T100000000Z_info_agent_a_msg-bad-2.json"), []byte(`{"schema":99,"id":"msg-bad-2","at":"2026-12-29T10:00:00Z","kind":"info","target":{"type":"agent","value":"a"},"sender":{"id":"s"},"authority":"agent","text":"future"}`), 0o600)
	_ = os.WriteFile(filepath.Join(msgsDir, "20261229T100000000Z_info_agent_a_msg-tmp.json.tmp-1-abcd"), []byte("{"), 0o600)
	res := readAgentMessagesAt(cfg, agentReadRequest{Caller: agentIdentity{ID: "a"}}, now.Add(time.Second))
	if res.Status != agentsStatusOK || len(res.Messages) != 1 || res.Messages[0].ID != valid.Sent.ID || res.SkippedFiles != 2 {
		t.Fatalf("unexpected skip result: %+v", res)
	}
}

func TestAgentStore_ValidationRefusesInvalidTargetPauseAndContractCases(t *testing.T) {
	cfg := testAgentsStoreConfig(t)
	now := time.Date(2026, 12, 29, 10, 0, 0, 0, time.UTC)
	sender := agentIdentity{ID: "sender-1"}

	invalidSends := []struct {
		name string
		req  agentSendRequest
	}{
		{name: "missing target", req: agentSendRequest{Kind: agentMsgKindInfo, Sender: sender, Text: "hi"}},
		{name: "multiple targets", req: agentSendRequest{Kind: agentMsgKindInfo, ToAgent: "a", ToProject: "p", Sender: sender, Text: "hi"}},
		{name: "wildcard target", req: agentSendRequest{Kind: agentMsgKindInfo, ToAgent: "*", Sender: sender, Text: "hi"}},
		{name: "broadcast target", req: agentSendRequest{Kind: agentMsgKindInfo, ToProject: "all", Sender: sender, Text: "hi"}},
		{name: "unknown kind", req: agentSendRequest{Kind: "broadcast", ToProject: "p", Sender: sender, Text: "hi"}},
		{name: "pause without expiry", req: agentSendRequest{Kind: agentMsgKindPause, ToAgent: "a", Sender: sender, Text: "wait"}},
		{name: "pause ttl over 24h", req: agentSendRequest{Kind: agentMsgKindPause, ToAgent: "a", Sender: sender, Text: "wait", TTLMinutes: 1441}},
		{name: "pause expiresAt over 24h", req: agentSendRequest{Kind: agentMsgKindPause, ToAgent: "a", Sender: sender, Text: "wait", ExpiresAt: now.Add(25 * time.Hour).Format(time.RFC3339)}},
		{name: "pause expiresAt before at", req: agentSendRequest{Kind: agentMsgKindPause, ToAgent: "a", Sender: sender, Text: "wait", ExpiresAt: now.Add(-time.Minute).Format(time.RFC3339)}},
		{name: "both ttl and expiresAt", req: agentSendRequest{Kind: agentMsgKindPause, ToAgent: "a", Sender: sender, Text: "wait", TTLMinutes: 10, ExpiresAt: now.Add(10 * time.Minute).Format(time.RFC3339)}},
		{name: "empty text", req: agentSendRequest{Kind: agentMsgKindInfo, ToAgent: "a", Sender: sender, Text: "   "}},
		{name: "underscore msgId", req: agentSendRequest{Kind: agentMsgKindInfo, ToAgent: "a", Sender: sender, Text: "hi", MsgID: "bad_id"}},
	}
	for _, tc := range invalidSends {
		t.Run(tc.name, func(t *testing.T) {
			res := sendAgentMessageAt(cfg, tc.req, now)
			if res.Status != agentsStatusInvalid {
				t.Fatalf("status=%q msg=%q, want invalid", res.Status, res.Message)
			}
		})
	}

	// Expired pause is hidden on ordinary read.
	p := sendAgentMessageAt(cfg, agentSendRequest{Kind: agentMsgKindPause, ToAgent: "a", Sender: sender, Text: "short pause", TTLMinutes: 5}, now)
	if p.Status != agentsStatusOK || p.Sent.Authority != agentMessageAuthority {
		t.Fatalf("expected valid pause with authority=agent, got %+v", p)
	}
	if r := readAgentMessagesAt(cfg, agentReadRequest{Caller: agentIdentity{ID: "a"}}, now.Add(6*time.Minute)); len(r.Messages) != 0 {
		t.Fatalf("expired pause should be hidden, got %+v", r.Messages)
	}

	// All 7 contract negative shapes are rejected by validateAgentMessage.
	base := agentMessage{
		Schema:    1,
		ID:        "msg-bad-1",
		At:        "2026-12-29T06:45:00.000Z",
		Kind:      "info",
		Target:    agentMessageTarget{Type: "agent", Value: "agent-beta"},
		Sender:    agentMessageSender{ID: "agent-alpha"},
		Authority: "agent",
		Text:      "test",
	}
	mPauseNoExp := base
	mPauseNoExp.Kind = "pause"
	mPauseOver := base
	mPauseOver.Kind = "pause"
	mPauseOver.ExpiresAt = "2026-12-30T07:45:00.000Z"
	mOwner := base
	mOwner.Authority = "owner"
	mEmptyTarget := base
	mEmptyTarget.Target.Value = ""
	mBadKind := base
	mBadKind.Kind = "broadcast"
	mBadSchema := base
	mBadSchema.Schema = 99
	mUnderscore := base
	mUnderscore.ID = "msg_bad_7"

	contractBad := []struct {
		name string
		msg  agentMessage
		file string
	}{
		{"pause-without-expiresAt", mPauseNoExp, "20261229T064500000Z_pause_agent_agent-beta_msg-bad-1.json"},
		{"pause-exceeding-24h", mPauseOver, "20261229T064500000Z_pause_agent_agent-beta_msg-bad-1.json"},
		{"authority-not-agent", mOwner, "20261229T064500000Z_info_agent_agent-beta_msg-bad-1.json"},
		{"empty-target-value", mEmptyTarget, "20261229T064500000Z_info_agent_unknown_msg-bad-1.json"},
		{"unknown-kind", mBadKind, "20261229T064500000Z_broadcast_agent_agent-beta_msg-bad-1.json"},
		{"unknown-schema", mBadSchema, "20261229T064500000Z_info_agent_agent-beta_msg-bad-1.json"},
		{"underscore-in-msgId", mUnderscore, "20261229T064500000Z_info_agent_agent-beta_msg_bad_7.json"},
	}
	for _, tc := range contractBad {
		if err := validateAgentMessage(tc.msg, tc.file); err == nil {
			t.Fatalf("validateAgentMessage(%s) error = nil, want error", tc.name)
		}
	}
}

func TestAgentStore_SecretRedactionBeforeWrite(t *testing.T) {
	cfg := testAgentsStoreConfig(t)
	now := time.Date(2026, 12, 29, 10, 0, 0, 0, time.UTC)

	res := sendAgentMessageAt(cfg, agentSendRequest{
		Kind:    agentMsgKindInfo,
		ToAgent: "agent-r",
		Sender:  agentIdentity{ID: "agent-s"},
		Text:    `login password=hunter2pw api_key=sk-1234567890abcdef Bearer ghp_1234567890abcdef p:inlineSecret99 path p:\work\file.txt`,
	}, now)
	if res.Status != agentsStatusOK {
		t.Fatalf("send failed: %+v", res)
	}
	raw, err := os.ReadFile(res.Path)
	if err != nil {
		t.Fatal(err)
	}
	disk := string(raw)
	for _, secret := range []string{"hunter2pw", "sk-1234567890abcdef", "ghp_1234567890abcdef", "inlineSecret99"} {
		if strings.Contains(disk, secret) {
			t.Fatalf("secret %q leaked to disk: %s", secret, disk)
		}
	}
	if !strings.Contains(disk, `p:\\work\\file.txt`) {
		t.Fatalf("windows drive path was wrongly stripped: %s", disk)
	}

	cf := confirmAgentMessageAt(cfg, agentConfirmRequest{
		MsgID:    res.Sent.ID,
		Receiver: agentIdentity{ID: "agent-r"},
		Note:     "ack password=ackSecretVal",
	}, now.Add(time.Second))
	if cf.Status != agentsStatusOK {
		t.Fatalf("confirm failed: %+v", cf)
	}
	ackRaw, err := os.ReadFile(cf.Path)
	if err != nil {
		t.Fatal(err)
	}
	if strings.Contains(string(ackRaw), "ackSecretVal") {
		t.Fatalf("ack secret leaked to disk: %s", string(ackRaw))
	}
}

func TestAgentStore_ProgressFilesUntouchedAndRetentionSweep(t *testing.T) {
	root := t.TempDir()
	cfg := agentsConfig{Configured: true, MessagesDir: root}
	now := time.Date(2026, 12, 29, 12, 0, 0, 0, time.UTC)

	// Place progress/*.json (fresh, old, and .tmp) right next to messages/ and acks/.
	progressDir := filepath.Join(root, "progress")
	if err := os.MkdirAll(progressDir, 0o700); err != nil {
		t.Fatal(err)
	}
	pFresh := filepath.Join(progressDir, "20261229T115900000Z_phase_a1_0001.json")
	pOld := filepath.Join(progressDir, "20261201T000000000Z_note_a1_0002.json")
	pTmp := filepath.Join(progressDir, "partial.json.tmp-99-abcd")
	for _, f := range []string{pFresh, pOld, pTmp} {
		if err := os.WriteFile(f, []byte(`{"keep":"untouched"}`), 0o600); err != nil {
			t.Fatal(err)
		}
		oldTime := now.Add(-48 * time.Hour)
		_ = os.Chtimes(f, oldTime, oldTime)
	}
	snap := func() map[string]struct {
		data []byte
		mod  time.Time
	} {
		out := map[string]struct {
			data []byte
			mod  time.Time
		}{}
		for _, f := range []string{pFresh, pOld, pTmp} {
			info, err := os.Stat(f)
			if err != nil {
				t.Fatalf("stat %s: %v", f, err)
			}
			data, err := os.ReadFile(f)
			if err != nil {
				t.Fatalf("read %s: %v", f, err)
			}
			out[f] = struct {
				data []byte
				mod  time.Time
			}{data: data, mod: info.ModTime()}
		}
		return out
	}
	before := snap()

	// Create one fresh message first (so its post-send sweep does not pre-remove the aged one),
	// then one old message (past 24h retention) with ack, one orphan ack >10m, and stale .tmp-* >5m.
	freshSent := sendAgentMessageAt(cfg, agentSendRequest{
		Kind:    agentMsgKindInfo,
		ToAgent: "a1",
		Sender:  agentIdentity{ID: "s1"},
		Text:    "fresh",
	}, now.Add(-time.Hour))
	if freshSent.Status != agentsStatusOK {
		t.Fatalf("fresh send failed: %+v", freshSent)
	}
	oldSent := sendAgentMessageAt(cfg, agentSendRequest{
		Kind:    agentMsgKindInfo,
		ToAgent: "a1",
		Sender:  agentIdentity{ID: "s1"},
		Text:    "old",
	}, now.Add(-30*time.Hour))
	if oldSent.Status != agentsStatusOK {
		t.Fatalf("old send failed: %+v", oldSent)
	}
	oldAck := confirmAgentMessageAt(cfg, agentConfirmRequest{MsgID: oldSent.Sent.ID, Receiver: agentIdentity{ID: "a1"}}, now.Add(-29*time.Hour))
	if oldAck.Status != agentsStatusOK {
		t.Fatalf("old ack failed: %+v", oldAck)
	}
	orphanAck := filepath.Join(root, "acks", "msg-orphan_a1_confirmed.json")
	if err := os.WriteFile(orphanAck, []byte(`{}`), 0o600); err != nil {
		t.Fatal(err)
	}
	_ = os.Chtimes(orphanAck, now.Add(-15*time.Minute), now.Add(-15*time.Minute))
	staleMsgTmp := filepath.Join(root, "messages", "x.json.tmp-1-aaaa")
	if err := os.WriteFile(staleMsgTmp, []byte(`{`), 0o600); err != nil {
		t.Fatal(err)
	}
	_ = os.Chtimes(staleMsgTmp, now.Add(-10*time.Minute), now.Add(-10*time.Minute))

	sweep := sweepAgentMessageStoreAt(cfg, now, agentMessagesDefaultRetention, agentMessagesMaxFiles)
	if sweep.RemovedMessages != 1 || sweep.RemovedAcks != 2 || sweep.RemovedTemps != 1 {
		t.Fatalf("unexpected sweep counts: %+v", sweep)
	}
	if _, err := os.Stat(oldSent.Path); !os.IsNotExist(err) {
		t.Fatalf("expired message should be removed")
	}
	if _, err := os.Stat(oldAck.Path); !os.IsNotExist(err) {
		t.Fatalf("expired message ack should be removed")
	}
	if _, err := os.Stat(orphanAck); !os.IsNotExist(err) {
		t.Fatalf("orphan ack should be removed")
	}
	if _, err := os.Stat(staleMsgTmp); !os.IsNotExist(err) {
		t.Fatalf("stale tmp should be removed")
	}
	if _, err := os.Stat(freshSent.Path); err != nil {
		t.Fatalf("fresh message should remain: %v", err)
	}

	after := snap()
	for f, b := range before {
		a := after[f]
		if !bytes.Equal(b.data, a.data) || !b.mod.Equal(a.mod) {
			t.Fatalf("progress file modified: %s", f)
		}
	}
}

func TestAgentStore_AckViaPropagationAndPreservation(t *testing.T) {
	cfg := testAgentsStoreConfig(t)
	now := time.Date(2026, 12, 29, 10, 0, 0, 0, time.UTC)

	// 1. ReadAgentMessages records via="read" on delivered ack and returns it in deliveredTo.
	sentRead := sendAgentMessageAt(cfg, agentSendRequest{
		Kind:    agentMsgKindInfo,
		ToAgent: "recv-read",
		Sender:  agentIdentity{ID: "sender-1"},
		Text:    "via read test",
	}, now)
	if sentRead.Status != agentsStatusOK || sentRead.Sent == nil {
		t.Fatalf("send failed: %+v", sentRead)
	}
	rd := readAgentMessagesAt(cfg, agentReadRequest{
		Caller: agentIdentity{ID: "recv-read", Name: "RR"},
	}, now.Add(time.Second))
	if rd.Status != agentsStatusOK || len(rd.Messages) != 1 {
		t.Fatalf("read failed: %+v", rd)
	}
	if len(rd.Messages[0].DeliveredTo) != 1 || rd.Messages[0].DeliveredTo[0].Via != agentAckViaRead {
		t.Fatalf("expected deliveredTo[0].Via=%q, got %+v", agentAckViaRead, rd.Messages[0].DeliveredTo)
	}
	ackPath := filepath.Join(cfg.MessagesDir, "acks", buildAgentAckFilename(sentRead.Sent.ID, "recv-read", agentAckDelivered))
	rawAck, err := os.ReadFile(ackPath)
	if err != nil {
		t.Fatalf("read ack file: %v", err)
	}
	var diskAck agentAckRecord
	if err := json.Unmarshal(rawAck, &diskAck); err != nil {
		t.Fatalf("unmarshal ack file: %v", err)
	}
	if diskAck.Via != agentAckViaRead {
		t.Fatalf("disk ack via = %q, want %q", diskAck.Via, agentAckViaRead)
	}

	// 2. Preserve session-host, hook, mcp-note, read, unknown, and omitted (0.1) via values,
	//    even when a confirmed ack (which sorts alphabetically before delivered) also exists.
	viaCases := []struct {
		receiver string
		via      string
	}{
		{"r-host", agentAckViaSessionHost},
		{"r-hook", agentAckViaHook},
		{"r-mcp", agentAckViaMCPNote},
		{"r-read", agentAckViaRead},
		{"r-custom", "custom-ch"},
		{"r-empty", ""},
	}
	sentProj := sendAgentMessageAt(cfg, agentSendRequest{
		Kind:      agentMsgKindAttention,
		ToProject: "proj-via",
		Sender:    agentIdentity{ID: "sender-1"},
		Text:      "multi channel via check",
	}, now.Add(2*time.Second))
	if sentProj.Status != agentsStatusOK {
		t.Fatalf("project send failed: %+v", sentProj)
	}
	acksDir := filepath.Join(cfg.MessagesDir, "acks")
	if err := os.MkdirAll(acksDir, 0o700); err != nil {
		t.Fatal(err)
	}
	for i, tc := range viaCases {
		delAt := now.Add(time.Duration(3+i) * time.Second).Format(time.RFC3339Nano)
		delRec := map[string]any{
			"schema":     1,
			"msgId":      sentProj.Sent.ID,
			"receiverId": tc.receiver,
			"state":      agentAckDelivered,
			"at":         delAt,
		}
		if tc.via != "" {
			delRec["via"] = tc.via
		}
		b, _ := json.Marshal(delRec)
		if err := os.WriteFile(filepath.Join(acksDir, buildAgentAckFilename(sentProj.Sent.ID, tc.receiver, agentAckDelivered)), b, 0o600); err != nil {
			t.Fatal(err)
		}
		// Add a confirmed ack with no via (earlier timestamp edge case checked via mergeAckSummary).
		confRec := map[string]any{
			"schema":     1,
			"msgId":      sentProj.Sent.ID,
			"receiverId": tc.receiver,
			"state":      agentAckConfirmed,
			"at":         now.Add(time.Duration(20+i) * time.Second).Format(time.RFC3339Nano),
			"note":       "confirmed",
		}
		cb, _ := json.Marshal(confRec)
		if err := os.WriteFile(filepath.Join(acksDir, buildAgentAckFilename(sentProj.Sent.ID, tc.receiver, agentAckConfirmed)), cb, 0o600); err != nil {
			t.Fatal(err)
		}
	}

	// Reading as r-host with IncludeConfirmed must not overwrite existing via="session-host" ack.
	hostRead := readAgentMessagesAt(cfg, agentReadRequest{
		Caller:           agentIdentity{ID: "r-host", Project: "proj-via"},
		IncludeConfirmed: true,
	}, now.Add(40*time.Second))
	if hostRead.Status != agentsStatusOK || len(hostRead.Messages) != 1 {
		t.Fatalf("hostRead failed: %+v", hostRead)
	}
	gotVia := make(map[string]string, len(viaCases))
	for _, s := range hostRead.Messages[0].DeliveredTo {
		gotVia[s.ReceiverID] = s.Via
	}
	for _, tc := range viaCases {
		if gotVia[tc.receiver] != tc.via {
			t.Fatalf("deliveredTo[%s].Via = %q, want %q", tc.receiver, gotVia[tc.receiver], tc.via)
		}
	}
	hostAckRaw, err := os.ReadFile(filepath.Join(acksDir, buildAgentAckFilename(sentProj.Sent.ID, "r-host", agentAckDelivered)))
	if err != nil {
		t.Fatal(err)
	}
	var hostAck agentAckRecord
	if err := json.Unmarshal(hostAckRaw, &hostAck); err != nil {
		t.Fatal(err)
	}
	if hostAck.Via != agentAckViaSessionHost {
		t.Fatalf("existing session-host ack was overwritten: %+v", hostAck)
	}
}

func TestAgentStore_SendDeliveryHostPushAndStorePending(t *testing.T) {
	t.Run("store-pending when host not running", func(t *testing.T) {
		cfg := testAgentsStoreConfig(t)
		pipePath, mutexName := newUniqueSessionTestPipe()
		oldFactory := agentsDeliverClientFactory
		t.Cleanup(func() { agentsDeliverClientFactory = oldFactory })
		noAutoStart := false
		agentsDeliverClientFactory = func() (*sessionhost.Client, error) {
			return sessionhost.NewClient(sessionhost.ClientOptions{
				PipePath:       pipePath,
				MutexName:      mutexName,
				AutoStart:      &noAutoStart,
				DialTimeout:    100 * time.Millisecond,
				RequestTimeout: 500 * time.Millisecond,
			})
		}

		res := SendAgentMessage(cfg, agentSendRequest{
			Kind:    agentMsgKindAttention,
			ToAgent: "ext-agent-1",
			Sender:  agentIdentity{ID: "sender-1"},
			Text:    "hello external session",
		})
		if res.Status != agentsStatusOK || res.Sent == nil {
			t.Fatalf("send failed: %+v", res)
		}
		if len(res.Delivery) != 1 {
			t.Fatalf("delivery len = %d, want 1 (%+v)", len(res.Delivery), res.Delivery)
		}
		d := res.Delivery[0]
		if d.Channel != agentDeliveryChannelStorePending || d.Status != agentDeliveryChannelStorePending || d.Error != "" {
			t.Fatalf("unexpected store-pending outcome: %+v", d)
		}
		ackPath := filepath.Join(cfg.MessagesDir, "acks", buildAgentAckFilename(res.Sent.ID, "ext-agent-1", agentAckDelivered))
		if _, err := os.Stat(ackPath); !os.IsNotExist(err) {
			t.Fatalf("store-pending send must not write delivered ack")
		}
	})

	t.Run("session-host live push", func(t *testing.T) {
		stateDir := t.TempDir()
		msgDir := filepath.Join(t.TempDir(), "msgs")
		env := startSessionCmdTestHost(t, stateDir, map[string]any{
			"enabled": true,
			"profiles": map[string]any{
				"worker": helperSessionProfileMap(),
			},
		})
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
		ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
		defer cancel()
		sess, err := client.Start(ctx, sessionhost.StartRequest{
			Profile: "worker",
			AgentID: "hosted-worker-1",
		}, "test-owner", sessionhost.SenderRoleOwner)
		if err != nil {
			t.Fatalf("Start hosted session: %v", err)
		}

		oldFactory := agentsDeliverClientFactory
		t.Cleanup(func() { agentsDeliverClientFactory = oldFactory })
		agentsDeliverClientFactory = func() (*sessionhost.Client, error) {
			return client, nil
		}

		cfg := agentsConfig{Path: "cli-settings.json", Configured: true, MessagesDir: msgDir}
		res := SendAgentMessage(cfg, agentSendRequest{
			Kind:    agentMsgKindAttention,
			ToAgent: "hosted-worker-1",
			Sender:  agentIdentity{ID: "sender-1", Name: "Sender"},
			Text:    "live hello hosted",
		})
		if res.Status != agentsStatusOK || res.Sent == nil {
			t.Fatalf("send failed: %+v", res)
		}
		if len(res.Delivery) != 1 {
			t.Fatalf("delivery len = %d, want 1 (%+v)", len(res.Delivery), res.Delivery)
		}
		d := res.Delivery[0]
		if d.Channel != agentDeliveryChannelSessionHost || d.Status != sessionhost.DeliverStatusDelivered || d.Via != agentAckViaSessionHost || d.SessionID != sess.ID {
			t.Fatalf("unexpected live push outcome: %+v (want session %s)", d, sess.ID)
		}

		// Confirm message reached live session output.
		deadline := time.Now().Add(3 * time.Second)
		var sawText bool
		for time.Now().Before(deadline) {
			out, oerr := client.Output(ctx, sessionhost.IPCOutputParams{ID: sess.ID, Offset: 0, MaxBytes: 16384})
			if oerr == nil && strings.Contains(out.Data, "live hello hosted") {
				sawText = true
				break
			}
			time.Sleep(25 * time.Millisecond)
		}
		if !sawText {
			t.Fatalf("hosted session %s did not receive pushed message", sess.ID)
		}

		senderView := ReadAgentMessages(cfg, agentReadRequest{
			Caller:   agentIdentity{ID: "sender-1"},
			SentByMe: true,
		})
		if senderView.Status != agentsStatusOK || len(senderView.Messages) != 1 {
			t.Fatalf("sender view failed: %+v", senderView)
		}
		if len(senderView.Messages[0].DeliveredTo) != 1 || senderView.Messages[0].DeliveredTo[0].Via != agentAckViaSessionHost {
			t.Fatalf("expected deliveredTo via session-host, got %+v", senderView.Messages[0].DeliveredTo)
		}
	})
}

func TestAgentStore_SweepIgnoresExchangesDir(t *testing.T) {
	cfg := testAgentsStoreConfig(t)
	now := time.Date(2026, 12, 29, 12, 0, 0, 0, time.UTC)

	exDir := filepath.Join(cfg.MessagesDir, "exchanges")
	if err := os.MkdirAll(exDir, 0o700); err != nil {
		t.Fatal(err)
	}
	exOld := filepath.Join(exDir, "qa-20261201-000000-aabbccddeeff.json")
	exTmp := filepath.Join(exDir, "qa-partial.json.tmp-1-abcd")
	for _, f := range []string{exOld, exTmp} {
		if err := os.WriteFile(f, []byte(`{"keep":"exchange"}`), 0o600); err != nil {
			t.Fatal(err)
		}
		oldTime := now.Add(-72 * time.Hour)
		_ = os.Chtimes(f, oldTime, oldTime)
	}

	_ = sweepAgentMessageStoreAt(cfg, now, agentMessagesDefaultRetention, agentMessagesMaxFiles)
	for _, f := range []string{exOld, exTmp} {
		if data, err := os.ReadFile(f); err != nil || string(data) != `{"keep":"exchange"}` {
			t.Fatalf("sweep touched exchanges file %s: err=%v data=%q", f, err, string(data))
		}
	}
}

func TestAgentStore_PublicProductHygiene(t *testing.T) {
	raw, err := os.ReadFile("agents_store.go")
	if err != nil {
		t.Fatalf("read agents_store.go: %v", err)
	}
	text := string(raw)
	low := strings.ToLower(text)
	forbiddenTokens := []string{
		strings.Join([]string{"sza", "unified", "rules"}, "-"),
		strings.Join([]string{"SZA", "AGENT", "ID"}, "_"),
		strings.Join([]string{"FMS", "AGENT", "ID"}, "_"),
		strings.Join([]string{"AGENT", "CHAT"}, "-"),
		strings.Join([]string{"CLAUDE", "CODE", "SESSION", "ID"}, "_"),
		strings.Join([]string{"FastMedia", "Sorter"}, ""),
		strings.Join([]string{"Streams", "Player"}, ""),
		strings.Join([]string{"Cyr", "Flip"}, ""),
		strings.Join([]string{"OneClick", "Runner"}, ""),
	}
	for _, tok := range forbiddenTokens {
		if strings.Contains(low, strings.ToLower(tok)) {
			t.Fatalf("agents_store.go contains forbidden token %q", tok)
		}
	}
	drivePathRx := regexp.MustCompile(`(?i)(?:^|[^a-z0-9_])[a-z]:(?:\\|/)`)
	if loc := drivePathRx.FindString(text); loc != "" {
		t.Fatalf("agents_store.go contains hardcoded drive path fragment %q", loc)
	}
}
