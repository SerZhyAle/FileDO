//go:build windows

package main

import (
	"context"
	"os"
	"path/filepath"
	"regexp"
	"strings"
	"testing"
	"time"

	"filedo/sessionhost"
)

func isolateQADeliverUnreachable(t *testing.T) {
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

func TestAgentQA_ValidationRefusesMissingTicketAndBroadcast(t *testing.T) {
	isolateQADeliverUnreachable(t)
	unconf := defaultAgentsConfig("cli-settings.json")
	if r := AskAgentQuestion(unconf, agentAskRequest{ToAgent: "b", Ticket: "T-1", Text: "q", Sender: agentIdentity{ID: "a"}}); r.Status != agentsStatusNotConfigured {
		t.Fatalf("ask unconfigured = %+v", r)
	}
	if r := AnswerAgentQuestion(unconf, agentAnswerRequest{ExchangeID: "qa-1", Text: "ans", Sender: agentIdentity{ID: "b"}}); r.Status != agentsStatusNotConfigured {
		t.Fatalf("answer unconfigured = %+v", r)
	}
	if r := ListAgentExchanges(unconf, agentExchangeListRequest{}); r.Status != agentsStatusNotConfigured {
		t.Fatalf("list unconfigured = %+v", r)
	}
	if r := ReadAgentExchange(unconf, "qa-1"); r.Status != agentsStatusNotConfigured {
		t.Fatalf("read unconfigured = %+v", r)
	}

	cfg := testAgentsStoreConfig(t)
	cfg.QAMaxRounds = 3
	cases := []struct {
		name string
		req  agentAskRequest
	}{
		{"missing ticket", agentAskRequest{ToAgent: "agent-b", Text: "question?", Sender: agentIdentity{ID: "agent-a"}}},
		{"blank ticket", agentAskRequest{ToAgent: "agent-b", Ticket: "   ", Text: "question?", Sender: agentIdentity{ID: "agent-a"}}},
		{"wildcard target", agentAskRequest{ToAgent: "*", Ticket: "T-1", Text: "question?", Sender: agentIdentity{ID: "agent-a"}}},
		{"all target", agentAskRequest{ToAgent: "all", Ticket: "T-1", Text: "question?", Sender: agentIdentity{ID: "agent-a"}}},
		{"broadcast target", agentAskRequest{ToAgent: "broadcast", Ticket: "T-1", Text: "question?", Sender: agentIdentity{ID: "agent-a"}}},
		{"missing toAgent for new", agentAskRequest{Ticket: "T-1", Text: "question?", Sender: agentIdentity{ID: "agent-a"}}},
		{"maxRounds exceeds cfg", agentAskRequest{ToAgent: "agent-b", Ticket: "T-1", Text: "question?", MaxRounds: 4, Sender: agentIdentity{ID: "agent-a"}}},
		{"negative maxRounds", agentAskRequest{ToAgent: "agent-b", Ticket: "T-1", Text: "question?", MaxRounds: -1, Sender: agentIdentity{ID: "agent-a"}}},
		{"empty text", agentAskRequest{ToAgent: "agent-b", Ticket: "T-1", Text: "  ", Sender: agentIdentity{ID: "agent-a"}}},
		{"missing sender", agentAskRequest{ToAgent: "agent-b", Ticket: "T-1", Text: "q"}},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			res := AskAgentQuestion(cfg, tc.req)
			if res.Status != agentsStatusInvalid {
				t.Fatalf("status=%q msg=%q, want invalid", res.Status, res.Message)
			}
		})
	}
}

func TestAgentQA_RoundProgressionAutoCloseAndRefusalPastLimit(t *testing.T) {
	isolateQADeliverUnreachable(t)
	cfg := testAgentsStoreConfig(t)
	cfg.QAMaxRounds = 2
	now := time.Date(2026, 12, 29, 10, 0, 0, 0, time.UTC)

	initiator := agentIdentity{ID: "agent-ask", Name: "Asker", Program: "tool-a", Project: "proj-1", Ticket: "T-100"}
	responder := agentIdentity{ID: "agent-ans", Name: "Responder", Program: "tool-b", Project: "proj-1", Ticket: "T-100"}

	// Round 1 ask.
	q1 := askAgentQuestionAt(cfg, agentAskRequest{
		ToAgent: responder.ID,
		Ticket:  "T-100",
		Text:    "Which edge case applies?",
		Sender:  initiator,
	}, now)
	if q1.Status != agentsStatusOK || q1.Exchange == nil || q1.Sent == nil {
		t.Fatalf("round 1 ask failed: %+v", q1)
	}
	exID := q1.Exchange.ID
	if q1.Exchange.Status != agentExchangeStatusOpen || q1.Exchange.RoundsUsed != 0 || q1.Exchange.MaxRounds != 2 {
		t.Fatalf("unexpected exchange after q1: %+v", q1.Exchange)
	}
	if q1.Exchange.Authority != agentMessageAuthority || q1.Sent.Authority != agentMessageAuthority || q1.Sent.Kind != agentMsgKindAttention {
		t.Fatalf("unexpected authority/kind: ex=%s sent=%s/%s", q1.Exchange.Authority, q1.Sent.Authority, q1.Sent.Kind)
	}
	wantPrefix := "[qa:" + exID + " round 1/2 ticket T-100]"
	if !strings.HasPrefix(q1.Sent.Text, wantPrefix) {
		t.Fatalf("q1 dispatched text = %q, want prefix %q", q1.Sent.Text, wantPrefix)
	}
	if len(q1.Delivery) != 1 || q1.Delivery[0].Channel != agentDeliveryChannelStorePending {
		t.Fatalf("expected store-pending delivery, got %+v", q1.Delivery)
	}

	// Duplicate ask while round 1 is unanswered -> refused.
	if dup := askAgentQuestionAt(cfg, agentAskRequest{
		ExchangeID: exID,
		Ticket:     "T-100",
		Text:       "follow up too early",
		Sender:     initiator,
	}, now.Add(time.Second)); dup.Status != agentsStatusInvalid {
		t.Fatalf("expected invalid on duplicate ask, got %+v", dup)
	}

	// Wrong participant trying to answer -> refused.
	if bad := answerAgentQuestionAt(cfg, agentAnswerRequest{
		ExchangeID: exID,
		Text:       "intruder answer",
		Sender:     agentIdentity{ID: "agent-other"},
	}, now.Add(2*time.Second)); bad.Status != agentsStatusInvalid {
		t.Fatalf("expected invalid for wrong responder, got %+v", bad)
	}

	// Round 1 answer.
	a1 := answerAgentQuestionAt(cfg, agentAnswerRequest{
		ExchangeID: exID,
		Text:       "Check empty input first.",
		Sender:     responder,
	}, now.Add(3*time.Second))
	if a1.Status != agentsStatusOK || a1.Exchange == nil || a1.Sent == nil {
		t.Fatalf("round 1 answer failed: %+v", a1)
	}
	if a1.Exchange.Status != agentExchangeStatusOpen || a1.Exchange.RoundsUsed != 1 {
		t.Fatalf("unexpected exchange after a1: %+v", a1.Exchange)
	}
	wantAnsPrefix := "[qa:" + exID + " round 1/2 answer ticket T-100]"
	if !strings.HasPrefix(a1.Sent.Text, wantAnsPrefix) {
		t.Fatalf("a1 dispatched text = %q, want prefix %q", a1.Sent.Text, wantAnsPrefix)
	}

	// Ticket mismatch and participant mismatch on round 2 continue -> refused.
	if mm := askAgentQuestionAt(cfg, agentAskRequest{
		ExchangeID: exID,
		Ticket:     "T-999",
		Text:       "wrong ticket",
		Sender:     initiator,
	}, now.Add(4*time.Second)); mm.Status != agentsStatusInvalid {
		t.Fatalf("expected invalid on mismatched ticket, got %+v", mm)
	}
	if mp := askAgentQuestionAt(cfg, agentAskRequest{
		ExchangeID: exID,
		Ticket:     "T-100",
		Text:       "wrong initiator",
		Sender:     agentIdentity{ID: "agent-stranger"},
	}, now.Add(4*time.Second)); mp.Status != agentsStatusInvalid {
		t.Fatalf("expected invalid on mismatched initiator, got %+v", mp)
	}

	// Round 2 ask.
	q2 := askAgentQuestionAt(cfg, agentAskRequest{
		ExchangeID: exID,
		ToAgent:    responder.ID,
		Ticket:     "T-100",
		Text:       "What about nil slice?",
		Sender:     initiator,
	}, now.Add(5*time.Second))
	if q2.Status != agentsStatusOK || q2.Exchange == nil || q2.Sent == nil {
		t.Fatalf("round 2 ask failed: %+v", q2)
	}
	wantQ2Prefix := "[qa:" + exID + " round 2/2 ticket T-100]"
	if !strings.HasPrefix(q2.Sent.Text, wantQ2Prefix) {
		t.Fatalf("q2 dispatched text = %q, want prefix %q", q2.Sent.Text, wantQ2Prefix)
	}

	// Round 2 answer closes the exchange at round-limit.
	a2 := answerAgentQuestionAt(cfg, agentAnswerRequest{
		ExchangeID: exID,
		Text:       "Treat nil as empty.",
		Sender:     responder,
	}, now.Add(6*time.Second))
	if a2.Status != agentsStatusOK || a2.Exchange == nil {
		t.Fatalf("round 2 answer failed: %+v", a2)
	}
	if a2.Exchange.Status != agentExchangeStatusClosed || a2.Exchange.CloseReason != agentExchangeCloseReasonRoundLimit || a2.Exchange.RoundsUsed != 2 || a2.Exchange.ClosedAt == "" {
		t.Fatalf("expected closed at round-limit, got %+v", a2.Exchange)
	}

	// Round 3 ask and extra answer on closed exchange -> refused.
	if q3 := askAgentQuestionAt(cfg, agentAskRequest{
		ExchangeID: exID,
		Ticket:     "T-100",
		Text:       "one more?",
		Sender:     initiator,
	}, now.Add(7*time.Second)); q3.Status != agentsStatusInvalid {
		t.Fatalf("expected invalid past round limit, got %+v", q3)
	}
	if a3 := answerAgentQuestionAt(cfg, agentAnswerRequest{
		ExchangeID: exID,
		Text:       "late answer",
		Sender:     responder,
	}, now.Add(8*time.Second)); a3.Status != agentsStatusInvalid {
		t.Fatalf("expected invalid answer on closed exchange, got %+v", a3)
	}

	// Verify default qaMaxRounds=3 when unset.
	cfgDefault := testAgentsStoreConfig(t)
	d1 := askAgentQuestionAt(cfgDefault, agentAskRequest{ToAgent: responder.ID, Ticket: "T-200", Text: "default rounds", Sender: initiator}, now)
	if d1.Status != agentsStatusOK || d1.Exchange == nil || d1.Exchange.MaxRounds != defaultAgentQAMaxRounds {
		t.Fatalf("expected default maxRounds=%d, got %+v", defaultAgentQAMaxRounds, d1)
	}
}

func TestAgentQA_LiveHostPushDelivery(t *testing.T) {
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

	askSess, err := client.Start(ctx, sessionhost.StartRequest{Profile: "worker", AgentID: "agent-ask"}, "owner", sessionhost.SenderRoleOwner)
	if err != nil {
		t.Fatalf("start ask session: %v", err)
	}
	ansSess, err := client.Start(ctx, sessionhost.StartRequest{Profile: "worker", AgentID: "agent-ans"}, "owner", sessionhost.SenderRoleOwner)
	if err != nil {
		t.Fatalf("start ans session: %v", err)
	}

	oldFactory := agentsDeliverClientFactory
	t.Cleanup(func() { agentsDeliverClientFactory = oldFactory })
	agentsDeliverClientFactory = func() (*sessionhost.Client, error) {
		return client, nil
	}

	cfg := agentsConfig{Path: "cli-settings.json", Configured: true, MessagesDir: msgDir, QAMaxRounds: 2}
	q := AskAgentQuestion(cfg, agentAskRequest{
		ToAgent: "agent-ans",
		Ticket:  "T-LIVE",
		Text:    "live question check",
		Sender:  agentIdentity{ID: "agent-ask"},
	})
	if q.Status != agentsStatusOK || len(q.Delivery) != 1 || q.Delivery[0].Channel != agentDeliveryChannelSessionHost || q.Delivery[0].SessionID != ansSess.ID {
		t.Fatalf("ask live delivery unexpected: %+v", q)
	}
	a := AnswerAgentQuestion(cfg, agentAnswerRequest{
		ExchangeID: q.Exchange.ID,
		Text:       "live answer check",
		Sender:     agentIdentity{ID: "agent-ans"},
	})
	if a.Status != agentsStatusOK || len(a.Delivery) != 1 || a.Delivery[0].Channel != agentDeliveryChannelSessionHost || a.Delivery[0].SessionID != askSess.ID {
		t.Fatalf("answer live delivery unexpected: %+v", a)
	}
}

func TestAgentQA_OwnerTranscriptListAndRead(t *testing.T) {
	isolateQADeliverUnreachable(t)
	cfg := testAgentsStoreConfig(t)
	cfg.QAMaxRounds = 1
	now := time.Date(2026, 12, 29, 11, 0, 0, 0, time.UTC)

	ex1 := askAgentQuestionAt(cfg, agentAskRequest{ToAgent: "b", Ticket: "TICK-1", Text: "open q", Sender: agentIdentity{ID: "a"}}, now)
	if ex1.Status != agentsStatusOK {
		t.Fatalf("ex1 ask failed: %+v", ex1)
	}
	ex2 := askAgentQuestionAt(cfg, agentAskRequest{ToAgent: "b", Ticket: "TICK-2", Text: "to close q", Sender: agentIdentity{ID: "a"}}, now.Add(time.Second))
	if ex2.Status != agentsStatusOK {
		t.Fatalf("ex2 ask failed: %+v", ex2)
	}
	ex2a := answerAgentQuestionAt(cfg, agentAnswerRequest{ExchangeID: ex2.Exchange.ID, Text: "done ans", Sender: agentIdentity{ID: "b"}}, now.Add(2*time.Second))
	if ex2a.Status != agentsStatusOK {
		t.Fatalf("ex2 answer failed: %+v", ex2a)
	}

	// Place corrupt JSON, .lock, and .tmp-* inside exchanges/; only corrupt JSON counts as skipped.
	exDir := filepath.Join(cfg.MessagesDir, "exchanges")
	_ = os.WriteFile(filepath.Join(exDir, "qa-corrupt.json"), []byte("{bad"), 0o600)
	_ = os.WriteFile(filepath.Join(exDir, "qa-lock.json.lock"), []byte("123"), 0o600)
	_ = os.WriteFile(filepath.Join(exDir, "qa-tmp.json.tmp-1-abcd"), []byte("{"), 0o600)

	all := ListAgentExchanges(cfg, agentExchangeListRequest{})
	if all.Status != agentsStatusOK || len(all.Exchanges) != 2 || all.SkippedFiles != 1 {
		t.Fatalf("list all unexpected: %+v", all)
	}
	openOnly := ListAgentExchanges(cfg, agentExchangeListRequest{Status: "open"})
	if openOnly.Status != agentsStatusOK || len(openOnly.Exchanges) != 1 || openOnly.Exchanges[0].ID != ex1.Exchange.ID {
		t.Fatalf("list open unexpected: %+v", openOnly)
	}
	byTicket := ListAgentExchanges(cfg, agentExchangeListRequest{Ticket: "tick-2"})
	if byTicket.Status != agentsStatusOK || len(byTicket.Exchanges) != 1 || byTicket.Exchanges[0].ID != ex2.Exchange.ID {
		t.Fatalf("list ticket unexpected: %+v", byTicket)
	}
	byID := ListAgentExchanges(cfg, agentExchangeListRequest{ID: ex2.Exchange.ID, Status: "closed"})
	if byID.Status != agentsStatusOK || len(byID.Exchanges) != 1 {
		t.Fatalf("list id+status unexpected: %+v", byID)
	}

	transcript := ReadAgentExchange(cfg, ex2.Exchange.ID)
	if transcript.Status != agentsStatusOK || transcript.Exchange == nil {
		t.Fatalf("read transcript failed: %+v", transcript)
	}
	tr := transcript.Exchange
	if tr.Status != agentExchangeStatusClosed || tr.CloseReason != agentExchangeCloseReasonRoundLimit || tr.RoundsUsed != 1 || tr.MaxRounds != 1 || len(tr.Turns) != 2 {
		t.Fatalf("unexpected transcript: %+v", tr)
	}
	if tr.Turns[0].Role != agentQATurnRoleQuestion || tr.Turns[0].Authority != agentMessageAuthority || tr.Turns[0].Sender.ID != "a" {
		t.Fatalf("unexpected turn 0: %+v", tr.Turns[0])
	}
	if tr.Turns[1].Role != agentQATurnRoleAnswer || tr.Turns[1].Authority != agentMessageAuthority || tr.Turns[1].Sender.ID != "b" {
		t.Fatalf("unexpected turn 1: %+v", tr.Turns[1])
	}
}

func TestAgentQA_SecretRedaction(t *testing.T) {
	isolateQADeliverUnreachable(t)
	cfg := testAgentsStoreConfig(t)
	now := time.Date(2026, 12, 29, 12, 0, 0, 0, time.UTC)

	q := askAgentQuestionAt(cfg, agentAskRequest{
		ToAgent: "agent-b",
		Ticket:  "T-SEC",
		Text:    `question password=qSecretPass api_key=sk-q1234567890abcdef Bearer ghp_q1234567890abcdef p:inlineQSecret path p:\work\q.txt`,
		Sender:  agentIdentity{ID: "agent-a"},
	}, now)
	if q.Status != agentsStatusOK {
		t.Fatalf("ask failed: %+v", q)
	}
	a := answerAgentQuestionAt(cfg, agentAnswerRequest{
		ExchangeID: q.Exchange.ID,
		Text:       `answer password=aSecretPass api_key=sk-a1234567890abcdef Bearer ghp_a1234567890abcdef p:inlineASecret path p:\work\a.txt`,
		Sender:     agentIdentity{ID: "agent-b"},
	}, now.Add(time.Second))
	if a.Status != agentsStatusOK {
		t.Fatalf("answer failed: %+v", a)
	}

	rawEx, err := os.ReadFile(q.Path)
	if err != nil {
		t.Fatal(err)
	}
	secrets := []string{
		"qSecretPass", "sk-q1234567890abcdef", "ghp_q1234567890abcdef", "inlineQSecret",
		"aSecretPass", "sk-a1234567890abcdef", "ghp_a1234567890abcdef", "inlineASecret",
	}
	for _, s := range secrets {
		if strings.Contains(string(rawEx), s) {
			t.Fatalf("exchange file leaked secret %q: %s", s, string(rawEx))
		}
	}
	if !strings.Contains(string(rawEx), `p:\\work\\q.txt`) || !strings.Contains(string(rawEx), `p:\\work\\a.txt`) {
		t.Fatalf("windows paths were wrongly stripped from exchange: %s", string(rawEx))
	}

	msgEntries, err := os.ReadDir(filepath.Join(cfg.MessagesDir, "messages"))
	if err != nil {
		t.Fatal(err)
	}
	if len(msgEntries) != 2 {
		t.Fatalf("expected 2 dispatched message files, got %d", len(msgEntries))
	}
	for _, e := range msgEntries {
		rawMsg, rerr := os.ReadFile(filepath.Join(cfg.MessagesDir, "messages", e.Name()))
		if rerr != nil {
			t.Fatal(rerr)
		}
		for _, s := range secrets {
			if strings.Contains(string(rawMsg), s) {
				t.Fatalf("message file %s leaked secret %q: %s", e.Name(), s, string(rawMsg))
			}
		}
	}
}

func TestAgentQA_PublicProductHygiene(t *testing.T) {
	files := []string{
		"agents_config.go",
		"agents_store.go",
		"agents_deliver_windows.go",
		"agents_qa.go",
	}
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
		"regexp.MustCompile",
	}
	drivePathRx := regexp.MustCompile(`(?i)(?:^|[^a-z0-9_])[a-z]:(?:\\|/)`)

	for _, name := range files {
		raw, err := os.ReadFile(name)
		if err != nil {
			t.Fatalf("read %s: %v", name, err)
		}
		text := string(raw)
		low := strings.ToLower(text)
		for _, tok := range forbiddenTokens {
			if strings.Contains(low, strings.ToLower(tok)) {
				t.Fatalf("%s contains forbidden token %q", name, tok)
			}
		}
		if loc := drivePathRx.FindString(text); loc != "" {
			t.Fatalf("%s contains hardcoded drive path fragment %q", name, loc)
		}
	}
}
