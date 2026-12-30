package main

import (
	"bytes"
	"crypto/rand"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"sort"
	"strings"
	"time"

	"filedo/statedir"
)

const (
	agentExchangesSchema               = 1
	agentExchangeStatusOpen            = "open"
	agentExchangeStatusClosed          = "closed"
	agentExchangeCloseReasonRoundLimit = "round-limit"
	agentQATurnRoleQuestion            = "question"
	agentQATurnRoleAnswer              = "answer"
	agentExchangeLockTimeout           = 5 * time.Second
)

type agentExchangeTurn struct {
	Round     int                `json:"round"`
	Role      string             `json:"role"`
	At        string             `json:"at"`
	Sender    agentMessageSender `json:"sender"`
	Authority string             `json:"authority"`
	Text      string             `json:"text"`
	MessageID string             `json:"messageId,omitempty"`
}

type agentExchange struct {
	Schema      int                 `json:"schema"`
	ID          string              `json:"id"`
	Ticket      string              `json:"ticket"`
	Initiator   agentMessageSender  `json:"initiator"`
	ResponderID string              `json:"responderId"`
	Authority   string              `json:"authority"`
	Status      string              `json:"status"`
	CloseReason string              `json:"closeReason,omitempty"`
	MaxRounds   int                 `json:"maxRounds"`
	RoundsUsed  int                 `json:"roundsUsed"`
	CreatedAt   string              `json:"createdAt"`
	UpdatedAt   string              `json:"updatedAt"`
	ClosedAt    string              `json:"closedAt,omitempty"`
	Turns       []agentExchangeTurn `json:"turns"`
}

type agentAskRequest struct {
	ToAgent    string
	Ticket     string
	Text       string
	ExchangeID string
	MaxRounds  int
	Sender     agentIdentity
}

type agentAnswerRequest struct {
	ExchangeID string
	Text       string
	Sender     agentIdentity
}

type agentQAResult struct {
	Status   string                 `json:"status"`
	Message  string                 `json:"message,omitempty"`
	Path     string                 `json:"path,omitempty"`
	Exchange *agentExchange         `json:"exchange,omitempty"`
	Sent     *agentMessage          `json:"sent,omitempty"`
	Delivery []agentDeliveryOutcome `json:"delivery,omitempty"`
}

type agentExchangeListRequest struct {
	ID     string
	Ticket string
	Status string
}

type agentExchangeListResult struct {
	Status       string          `json:"status"`
	Message      string          `json:"message,omitempty"`
	SkippedFiles int             `json:"skippedFiles,omitempty"`
	Exchanges    []agentExchange `json:"exchanges"`
}

type agentExchangeReadResult struct {
	Status   string         `json:"status"`
	Message  string         `json:"message,omitempty"`
	Path     string         `json:"path,omitempty"`
	Exchange *agentExchange `json:"exchange,omitempty"`
}

func effectiveQAMaxRounds(cfg agentsConfig) int {
	if cfg.QAMaxRounds <= 0 {
		return defaultAgentQAMaxRounds
	}
	if cfg.QAMaxRounds > maxAgentQAMaxRounds {
		return maxAgentQAMaxRounds
	}
	return cfg.QAMaxRounds
}

func generateAgentExchangeID(now time.Time) (string, error) {
	var raw [6]byte
	if _, err := rand.Read(raw[:]); err != nil {
		return "", err
	}
	return fmt.Sprintf("qa-%s-%s", now.UTC().Format("20060102-150405"), hex.EncodeToString(raw[:])), nil
}

func agentMessageSenderFromIdentity(id agentIdentity) agentMessageSender {
	senderID := strings.TrimSpace(id.ID)
	name := strings.TrimSpace(id.Name)
	if name == "" {
		name = senderID
	}
	return agentMessageSender{
		ID:      senderID,
		Name:    name,
		Program: strings.TrimSpace(id.Program),
		Project: strings.TrimSpace(id.Project),
		Ticket:  strings.TrimSpace(id.Ticket),
	}
}

func validateAgentExchange(ex agentExchange, filename string) error {
	if ex.Schema != agentExchangesSchema {
		return fmt.Errorf("unsupported exchange schema %d", ex.Schema)
	}
	id := strings.TrimSpace(ex.ID)
	if id == "" || !agentSafeIDRegex.Get().MatchString(id) || id != ex.ID {
		return fmt.Errorf("invalid exchange id %q", ex.ID)
	}
	if filename != "" {
		if !strings.HasSuffix(strings.ToLower(filename), ".json") {
			return fmt.Errorf("exchange filename %q must end with .json", filename)
		}
		stem := filename[:len(filename)-len(".json")]
		if stem != ex.ID {
			return fmt.Errorf("exchange filename stem %q does not match id %q", stem, ex.ID)
		}
	}
	if hasControlChar(ex.Ticket) || strings.TrimSpace(ex.Ticket) == "" {
		return errors.New("exchange ticket must not be empty")
	}
	if hasControlChar(ex.Initiator.ID) || strings.TrimSpace(ex.Initiator.ID) == "" {
		return errors.New("exchange initiator id must not be empty")
	}
	if hasControlChar(ex.ResponderID) || strings.TrimSpace(ex.ResponderID) == "" {
		return errors.New("exchange responderId must not be empty")
	}
	if isBroadcastTarget(ex.ResponderID) {
		return fmt.Errorf("broadcast responderId %q is not allowed", ex.ResponderID)
	}
	if ex.Authority != agentMessageAuthority {
		return fmt.Errorf("exchange authority must be %q, got %q", agentMessageAuthority, ex.Authority)
	}
	if ex.Status != agentExchangeStatusOpen && ex.Status != agentExchangeStatusClosed {
		return fmt.Errorf("invalid exchange status %q", ex.Status)
	}
	if hasControlChar(ex.CloseReason) {
		return errors.New("exchange closeReason must not contain control characters")
	}
	if ex.MaxRounds < minAgentQAMaxRounds || ex.MaxRounds > maxAgentQAMaxRounds {
		return fmt.Errorf("invalid exchange maxRounds %d", ex.MaxRounds)
	}
	if ex.RoundsUsed < 0 || ex.RoundsUsed > ex.MaxRounds {
		return fmt.Errorf("invalid exchange roundsUsed %d (maxRounds %d)", ex.RoundsUsed, ex.MaxRounds)
	}
	if _, err := parseActivityTimestamp(ex.CreatedAt); err != nil {
		return fmt.Errorf("invalid exchange createdAt %q: %w", ex.CreatedAt, err)
	}
	if _, err := parseActivityTimestamp(ex.UpdatedAt); err != nil {
		return fmt.Errorf("invalid exchange updatedAt %q: %w", ex.UpdatedAt, err)
	}
	if strings.TrimSpace(ex.ClosedAt) != "" {
		if _, err := parseActivityTimestamp(ex.ClosedAt); err != nil {
			return fmt.Errorf("invalid exchange closedAt %q: %w", ex.ClosedAt, err)
		}
	}
	for i, turn := range ex.Turns {
		if turn.Round < 1 || turn.Round > ex.MaxRounds {
			return fmt.Errorf("exchange turns[%d] round %d out of range 1..%d", i, turn.Round, ex.MaxRounds)
		}
		if turn.Role != agentQATurnRoleQuestion && turn.Role != agentQATurnRoleAnswer {
			return fmt.Errorf("exchange turns[%d] invalid role %q", i, turn.Role)
		}
		if _, err := parseActivityTimestamp(turn.At); err != nil {
			return fmt.Errorf("exchange turns[%d] invalid timestamp %q: %w", i, turn.At, err)
		}
		if hasControlChar(turn.Sender.ID) || strings.TrimSpace(turn.Sender.ID) == "" {
			return fmt.Errorf("exchange turns[%d] sender id must not be empty", i)
		}
		if turn.Authority != agentMessageAuthority {
			return fmt.Errorf("exchange turns[%d] authority must be %q, got %q", i, agentMessageAuthority, turn.Authority)
		}
		if strings.TrimSpace(turn.Text) == "" {
			return fmt.Errorf("exchange turns[%d] text must not be empty", i)
		}
	}
	return nil
}

func readExchangeFile(path, filename string) (agentExchange, error) {
	raw, err := statedir.ReadFile(path)
	if err != nil {
		return agentExchange{}, err
	}
	trimmed := bytes.TrimSpace(bytes.TrimPrefix(raw, []byte{0xEF, 0xBB, 0xBF}))
	if len(trimmed) == 0 {
		return agentExchange{}, errors.New("exchange file is empty")
	}
	var ex agentExchange
	if err := json.Unmarshal(trimmed, &ex); err != nil {
		return agentExchange{}, err
	}
	if err := validateAgentExchange(ex, filename); err != nil {
		return agentExchange{}, err
	}
	return ex, nil
}

func writeExchangeFileAtomic(path string, ex agentExchange) error {
	data, err := json.Marshal(ex)
	if err != nil {
		return err
	}
	return statedir.WriteFileAtomic(path, data, 0o600)
}

func prepareExchangesDir(cfg agentsConfig) (string, error) {
	if info, err := os.Stat(cfg.MessagesDir); err == nil && !info.IsDir() {
		return "", errors.New("configured messagesDir is not a directory")
	}
	exchangesDir := filepath.Join(cfg.MessagesDir, "exchanges")
	if info, err := os.Stat(exchangesDir); err == nil && !info.IsDir() {
		return "", errors.New("exchanges path is not a directory")
	}
	if err := os.MkdirAll(exchangesDir, 0o700); err != nil {
		return "", err
	}
	return exchangesDir, nil
}

// AskAgentQuestion creates or continues a ticket-scoped, round-limited Q&A
// exchange under <messagesDir>/exchanges/<exchangeId>.json and dispatches the
// question through SendAgentMessage and best-effort live host push.
func AskAgentQuestion(cfg agentsConfig, req agentAskRequest) agentQAResult {
	return askAgentQuestionAt(cfg, req, time.Now().UTC())
}

func askAgentQuestionAt(cfg agentsConfig, req agentAskRequest, now time.Time) agentQAResult {
	now = now.UTC()
	if !cfg.HasMessagesConfig() {
		return agentQAResult{
			Status:  agentsStatusNotConfigured,
			Message: fmt.Sprintf("agent messages directory is not configured; add \"agents.messagesDir\" in %s", cliSettingsLabel(cfg.Path)),
		}
	}
	if hasControlChar(req.Ticket) {
		return agentQAResult{Status: agentsStatusInvalid, Message: "ticket must not contain control characters"}
	}
	ticket := strings.TrimSpace(req.Ticket)
	if ticket == "" {
		return agentQAResult{Status: agentsStatusInvalid, Message: "ticket is required for Q&A exchanges"}
	}
	if hasControlChar(req.Sender.ID) || strings.TrimSpace(req.Sender.ID) == "" {
		return agentQAResult{Status: agentsStatusInvalid, Message: "sender id is required"}
	}
	senderID := strings.TrimSpace(req.Sender.ID)
	rawText := strings.TrimSpace(req.Text)
	if rawText == "" {
		return agentQAResult{Status: agentsStatusInvalid, Message: "question text must not be empty"}
	}
	redactedText := redactAgentMessageText(rawText)
	if strings.TrimSpace(redactedText) == "" {
		return agentQAResult{Status: agentsStatusInvalid, Message: "question text must not be empty"}
	}
	if hasControlChar(req.ToAgent) {
		return agentQAResult{Status: agentsStatusInvalid, Message: "toAgent must not contain control characters"}
	}
	toAgent := strings.TrimSpace(req.ToAgent)
	if toAgent != "" && isBroadcastTarget(toAgent) {
		return agentQAResult{Status: agentsStatusInvalid, Message: fmt.Sprintf("broadcast target %q is not allowed", toAgent)}
	}

	cfgMax := effectiveQAMaxRounds(cfg)
	if req.MaxRounds < 0 {
		return agentQAResult{Status: agentsStatusInvalid, Message: "maxRounds must be positive"}
	}
	if req.MaxRounds > cfgMax {
		return agentQAResult{Status: agentsStatusInvalid, Message: fmt.Sprintf("maxRounds %d exceeds configured qaMaxRounds %d", req.MaxRounds, cfgMax)}
	}

	exID := strings.TrimSpace(req.ExchangeID)
	if exID != "" && !agentSafeIDRegex.Get().MatchString(exID) {
		return agentQAResult{Status: agentsStatusInvalid, Message: fmt.Sprintf("invalid exchangeId %q", req.ExchangeID)}
	}
	if exID == "" && toAgent == "" {
		return agentQAResult{Status: agentsStatusInvalid, Message: "toAgent is required to start a new Q&A exchange"}
	}

	exchangesDir, err := prepareExchangesDir(cfg)
	if err != nil {
		return agentQAResult{Status: agentsStatusUnknown, Message: fmt.Sprintf("cannot prepare exchanges directory: %v", err)}
	}

	nowStr := now.Format(time.RFC3339Nano)
	sender := agentMessageSenderFromIdentity(req.Sender)
	msgID, gerr := generateAgentMessageID(now)
	if gerr != nil {
		return agentQAResult{Status: agentsStatusUnknown, Message: fmt.Sprintf("cannot generate message id: %v", gerr)}
	}

	var (
		exchangePath string
		ex           agentExchange
		roundNum     int
	)

	if exID != "" {
		filename := exID + ".json"
		exchangePath = filepath.Join(exchangesDir, filename)
		unlock, lerr := statedir.Lock(exchangePath, agentExchangeLockTimeout)
		if lerr != nil {
			return agentQAResult{Status: agentsStatusUnknown, Message: fmt.Sprintf("cannot lock exchange %s: %v", exID, lerr)}
		}
		loaded, rerr := readExchangeFile(exchangePath, filename)
		if rerr != nil {
			unlock()
			if errors.Is(rerr, os.ErrNotExist) {
				return agentQAResult{Status: agentsStatusInvalid, Message: fmt.Sprintf("exchange %q not found", exID)}
			}
			return agentQAResult{Status: agentsStatusUnknown, Message: fmt.Sprintf("cannot read exchange %s: %v", exID, rerr)}
		}
		ex = loaded
		if ex.Status != agentExchangeStatusOpen || ex.RoundsUsed >= ex.MaxRounds {
			unlock()
			return agentQAResult{Status: agentsStatusInvalid, Message: fmt.Sprintf("exchange %q is closed (%s)", ex.ID, ex.CloseReason)}
		}
		if !strings.EqualFold(ex.Ticket, ticket) {
			unlock()
			return agentQAResult{Status: agentsStatusInvalid, Message: fmt.Sprintf("ticket %q does not match exchange %q ticket %q", ticket, ex.ID, ex.Ticket)}
		}
		if senderID != ex.Initiator.ID {
			unlock()
			return agentQAResult{Status: agentsStatusInvalid, Message: fmt.Sprintf("sender %q is not the initiator %q of exchange %q", senderID, ex.Initiator.ID, ex.ID)}
		}
		if toAgent != "" && toAgent != ex.ResponderID {
			unlock()
			return agentQAResult{Status: agentsStatusInvalid, Message: fmt.Sprintf("toAgent %q does not match responder %q of exchange %q", toAgent, ex.ResponderID, ex.ID)}
		}
		if req.MaxRounds > 0 && req.MaxRounds > ex.MaxRounds {
			unlock()
			return agentQAResult{Status: agentsStatusInvalid, Message: fmt.Sprintf("maxRounds %d exceeds exchange %q limit %d", req.MaxRounds, ex.ID, ex.MaxRounds)}
		}
		if len(ex.Turns) > 0 && ex.Turns[len(ex.Turns)-1].Role == agentQATurnRoleQuestion {
			unlock()
			return agentQAResult{Status: agentsStatusInvalid, Message: fmt.Sprintf("exchange %q is awaiting an answer to round %d", ex.ID, ex.Turns[len(ex.Turns)-1].Round)}
		}
		roundNum = ex.RoundsUsed + 1
		ex.Turns = append(ex.Turns, agentExchangeTurn{
			Round:     roundNum,
			Role:      agentQATurnRoleQuestion,
			At:        nowStr,
			Sender:    sender,
			Authority: agentMessageAuthority,
			Text:      redactedText,
			MessageID: msgID,
		})
		ex.UpdatedAt = nowStr
		if werr := writeExchangeFileAtomic(exchangePath, ex); werr != nil {
			unlock()
			return agentQAResult{Status: agentsStatusUnknown, Message: fmt.Sprintf("cannot write exchange %s: %v", ex.ID, werr)}
		}
		unlock()
	} else {
		maxRounds := cfgMax
		if req.MaxRounds > 0 {
			maxRounds = req.MaxRounds
		}
		roundNum = 1
		var created bool
		var lastErr error
		for attempt := 0; attempt < agentSendMaxAttempts; attempt++ {
			candID, cerr := generateAgentExchangeID(now)
			if cerr != nil {
				return agentQAResult{Status: agentsStatusUnknown, Message: fmt.Sprintf("cannot generate exchange id: %v", cerr)}
			}
			candPath := filepath.Join(exchangesDir, candID+".json")
			unlock, lerr := statedir.Lock(candPath, agentExchangeLockTimeout)
			if lerr != nil {
				return agentQAResult{Status: agentsStatusUnknown, Message: fmt.Sprintf("cannot lock new exchange %s: %v", candID, lerr)}
			}
			if _, serr := os.Stat(candPath); serr == nil {
				unlock()
				lastErr = errors.New("exchange id already exists")
				continue
			} else if !errors.Is(serr, os.ErrNotExist) {
				unlock()
				return agentQAResult{Status: agentsStatusUnknown, Message: fmt.Sprintf("cannot stat exchange %s: %v", candID, serr)}
			}
			ex = agentExchange{
				Schema:      agentExchangesSchema,
				ID:          candID,
				Ticket:      ticket,
				Initiator:   sender,
				ResponderID: toAgent,
				Authority:   agentMessageAuthority,
				Status:      agentExchangeStatusOpen,
				MaxRounds:   maxRounds,
				RoundsUsed:  0,
				CreatedAt:   nowStr,
				UpdatedAt:   nowStr,
				Turns: []agentExchangeTurn{{
					Round:     roundNum,
					Role:      agentQATurnRoleQuestion,
					At:        nowStr,
					Sender:    sender,
					Authority: agentMessageAuthority,
					Text:      redactedText,
					MessageID: msgID,
				}},
			}
			if werr := writeExchangeFileAtomic(candPath, ex); werr != nil {
				unlock()
				return agentQAResult{Status: agentsStatusUnknown, Message: fmt.Sprintf("cannot write exchange %s: %v", candID, werr)}
			}
			unlock()
			exchangePath = candPath
			created = true
			break
		}
		if !created {
			return agentQAResult{Status: agentsStatusUnknown, Message: fmt.Sprintf("cannot allocate unique exchange id: %v", lastErr)}
		}
	}

	dispatchText := fmt.Sprintf("[qa:%s round %d/%d ticket %s] %s", ex.ID, roundNum, ex.MaxRounds, ex.Ticket, redactedText)
	sendRes := sendAgentMessageAt(cfg, agentSendRequest{
		Kind:    agentMsgKindAttention,
		ToAgent: ex.ResponderID,
		Sender:  req.Sender,
		Text:    dispatchText,
		Ticket:  ex.Ticket,
		MsgID:   msgID,
	}, now)
	exCopy := ex
	if sendRes.Status != agentsStatusOK {
		return agentQAResult{
			Status:   sendRes.Status,
			Message:  sendRes.Message,
			Path:     exchangePath,
			Exchange: &exCopy,
		}
	}
	return agentQAResult{
		Status:   agentsStatusOK,
		Path:     exchangePath,
		Exchange: &exCopy,
		Sent:     sendRes.Sent,
		Delivery: sendRes.Delivery,
	}
}

// AnswerAgentQuestion records an answer turn for an open Q&A exchange,
// increments roundsUsed, closes the exchange when roundsUsed >= maxRounds, and
// dispatches the answer back to the initiator through SendAgentMessage and
// best-effort live host push.
func AnswerAgentQuestion(cfg agentsConfig, req agentAnswerRequest) agentQAResult {
	return answerAgentQuestionAt(cfg, req, time.Now().UTC())
}

func answerAgentQuestionAt(cfg agentsConfig, req agentAnswerRequest, now time.Time) agentQAResult {
	now = now.UTC()
	if !cfg.HasMessagesConfig() {
		return agentQAResult{
			Status:  agentsStatusNotConfigured,
			Message: fmt.Sprintf("agent messages directory is not configured; add \"agents.messagesDir\" in %s", cliSettingsLabel(cfg.Path)),
		}
	}
	exID := strings.TrimSpace(req.ExchangeID)
	if exID == "" || !agentSafeIDRegex.Get().MatchString(exID) {
		return agentQAResult{Status: agentsStatusInvalid, Message: fmt.Sprintf("invalid exchangeId %q", req.ExchangeID)}
	}
	if hasControlChar(req.Sender.ID) || strings.TrimSpace(req.Sender.ID) == "" {
		return agentQAResult{Status: agentsStatusInvalid, Message: "sender id is required"}
	}
	senderID := strings.TrimSpace(req.Sender.ID)
	rawText := strings.TrimSpace(req.Text)
	if rawText == "" {
		return agentQAResult{Status: agentsStatusInvalid, Message: "answer text must not be empty"}
	}
	redactedText := redactAgentMessageText(rawText)
	if strings.TrimSpace(redactedText) == "" {
		return agentQAResult{Status: agentsStatusInvalid, Message: "answer text must not be empty"}
	}

	if rootInfo, err := os.Stat(cfg.MessagesDir); err != nil {
		return agentQAResult{Status: agentsStatusUnknown, Message: fmt.Sprintf("cannot access messagesDir: %v", err)}
	} else if !rootInfo.IsDir() {
		return agentQAResult{Status: agentsStatusUnknown, Message: "configured messagesDir is not a directory"}
	}
	exchangesDir := filepath.Join(cfg.MessagesDir, "exchanges")
	if exInfo, err := os.Stat(exchangesDir); err != nil {
		if errors.Is(err, os.ErrNotExist) {
			return agentQAResult{Status: agentsStatusInvalid, Message: fmt.Sprintf("exchange %q not found", exID)}
		}
		return agentQAResult{Status: agentsStatusUnknown, Message: fmt.Sprintf("cannot access exchanges directory: %v", err)}
	} else if !exInfo.IsDir() {
		return agentQAResult{Status: agentsStatusUnknown, Message: "exchanges path is not a directory"}
	}

	filename := exID + ".json"
	exchangePath := filepath.Join(exchangesDir, filename)
	unlock, lerr := statedir.Lock(exchangePath, agentExchangeLockTimeout)
	if lerr != nil {
		return agentQAResult{Status: agentsStatusUnknown, Message: fmt.Sprintf("cannot lock exchange %s: %v", exID, lerr)}
	}
	ex, rerr := readExchangeFile(exchangePath, filename)
	if rerr != nil {
		unlock()
		if errors.Is(rerr, os.ErrNotExist) {
			return agentQAResult{Status: agentsStatusInvalid, Message: fmt.Sprintf("exchange %q not found", exID)}
		}
		return agentQAResult{Status: agentsStatusUnknown, Message: fmt.Sprintf("cannot read exchange %s: %v", exID, rerr)}
	}
	if ex.Status != agentExchangeStatusOpen || ex.RoundsUsed >= ex.MaxRounds {
		unlock()
		return agentQAResult{Status: agentsStatusInvalid, Message: fmt.Sprintf("exchange %q is closed (%s)", ex.ID, ex.CloseReason)}
	}
	if senderID != ex.ResponderID {
		unlock()
		return agentQAResult{Status: agentsStatusInvalid, Message: fmt.Sprintf("sender %q is not the responder %q of exchange %q", senderID, ex.ResponderID, ex.ID)}
	}
	if len(ex.Turns) == 0 || ex.Turns[len(ex.Turns)-1].Role != agentQATurnRoleQuestion {
		unlock()
		return agentQAResult{Status: agentsStatusInvalid, Message: fmt.Sprintf("exchange %q has no open question awaiting an answer", ex.ID)}
	}

	roundNum := ex.Turns[len(ex.Turns)-1].Round
	nowStr := now.Format(time.RFC3339Nano)
	sender := agentMessageSenderFromIdentity(req.Sender)
	msgID, gerr := generateAgentMessageID(now)
	if gerr != nil {
		unlock()
		return agentQAResult{Status: agentsStatusUnknown, Message: fmt.Sprintf("cannot generate message id: %v", gerr)}
	}

	ex.Turns = append(ex.Turns, agentExchangeTurn{
		Round:     roundNum,
		Role:      agentQATurnRoleAnswer,
		At:        nowStr,
		Sender:    sender,
		Authority: agentMessageAuthority,
		Text:      redactedText,
		MessageID: msgID,
	})
	ex.RoundsUsed++
	ex.UpdatedAt = nowStr
	if ex.RoundsUsed >= ex.MaxRounds {
		ex.Status = agentExchangeStatusClosed
		ex.CloseReason = agentExchangeCloseReasonRoundLimit
		ex.ClosedAt = nowStr
	}

	if werr := writeExchangeFileAtomic(exchangePath, ex); werr != nil {
		unlock()
		return agentQAResult{Status: agentsStatusUnknown, Message: fmt.Sprintf("cannot write exchange %s: %v", ex.ID, werr)}
	}
	unlock()

	dispatchText := fmt.Sprintf("[qa:%s round %d/%d answer ticket %s] %s", ex.ID, roundNum, ex.MaxRounds, ex.Ticket, redactedText)
	sendRes := sendAgentMessageAt(cfg, agentSendRequest{
		Kind:    agentMsgKindAttention,
		ToAgent: ex.Initiator.ID,
		Sender:  req.Sender,
		Text:    dispatchText,
		Ticket:  ex.Ticket,
		MsgID:   msgID,
	}, now)
	exCopy := ex
	if sendRes.Status != agentsStatusOK {
		return agentQAResult{
			Status:   sendRes.Status,
			Message:  sendRes.Message,
			Path:     exchangePath,
			Exchange: &exCopy,
		}
	}
	return agentQAResult{
		Status:   agentsStatusOK,
		Path:     exchangePath,
		Exchange: &exCopy,
		Sent:     sendRes.Sent,
		Delivery: sendRes.Delivery,
	}
}

// ListAgentExchanges returns owner-readable Q&A exchanges from
// <messagesDir>/exchanges/, filterable by id, ticket, and status.
func ListAgentExchanges(cfg agentsConfig, req agentExchangeListRequest) agentExchangeListResult {
	res := agentExchangeListResult{Exchanges: []agentExchange{}}
	if !cfg.HasMessagesConfig() {
		res.Status = agentsStatusNotConfigured
		res.Message = fmt.Sprintf("agent messages directory is not configured; add \"agents.messagesDir\" in %s", cliSettingsLabel(cfg.Path))
		return res
	}
	filterID := strings.TrimSpace(req.ID)
	if filterID != "" && !agentSafeIDRegex.Get().MatchString(filterID) {
		res.Status = agentsStatusInvalid
		res.Message = fmt.Sprintf("invalid exchange id filter %q", req.ID)
		return res
	}
	if hasControlChar(req.Ticket) {
		res.Status = agentsStatusInvalid
		res.Message = "ticket filter must not contain control characters"
		return res
	}
	filterTicket := strings.TrimSpace(req.Ticket)
	filterStatus := strings.ToLower(strings.TrimSpace(req.Status))
	if filterStatus != "" && filterStatus != agentExchangeStatusOpen && filterStatus != agentExchangeStatusClosed {
		res.Status = agentsStatusInvalid
		res.Message = fmt.Sprintf("invalid status filter %q; expected open or closed", req.Status)
		return res
	}

	rootInfo, err := os.Stat(cfg.MessagesDir)
	if err != nil {
		res.Status = agentsStatusUnknown
		res.Message = fmt.Sprintf("cannot access messagesDir: %v", err)
		return res
	}
	if !rootInfo.IsDir() {
		res.Status = agentsStatusUnknown
		res.Message = "configured messagesDir is not a directory"
		return res
	}
	if _, err := os.ReadDir(cfg.MessagesDir); err != nil {
		res.Status = agentsStatusUnknown
		res.Message = fmt.Sprintf("cannot read messagesDir: %v", err)
		return res
	}

	exchangesDir := filepath.Join(cfg.MessagesDir, "exchanges")
	exInfo, err := os.Stat(exchangesDir)
	if err != nil {
		if errors.Is(err, os.ErrNotExist) {
			res.Status = agentsStatusOK
			return res
		}
		res.Status = agentsStatusUnknown
		res.Message = fmt.Sprintf("cannot access exchanges directory: %v", err)
		return res
	}
	if !exInfo.IsDir() {
		res.Status = agentsStatusUnknown
		res.Message = "exchanges path is not a directory"
		return res
	}
	entries, err := os.ReadDir(exchangesDir)
	if err != nil {
		res.Status = agentsStatusUnknown
		res.Message = fmt.Sprintf("cannot read exchanges directory: %v", err)
		return res
	}

	for _, entry := range entries {
		if entry.IsDir() {
			continue
		}
		name := entry.Name()
		if strings.Contains(name, ".tmp-") || strings.HasSuffix(strings.ToLower(name), ".lock") || !strings.HasSuffix(strings.ToLower(name), ".json") {
			continue
		}
		ex, rerr := readExchangeFile(filepath.Join(exchangesDir, name), name)
		if rerr != nil {
			res.SkippedFiles++
			continue
		}
		if filterID != "" && ex.ID != filterID {
			continue
		}
		if filterTicket != "" && !strings.EqualFold(ex.Ticket, filterTicket) {
			continue
		}
		if filterStatus != "" && !strings.EqualFold(ex.Status, filterStatus) {
			continue
		}
		res.Exchanges = append(res.Exchanges, ex)
	}

	sort.Slice(res.Exchanges, func(i, j int) bool {
		if res.Exchanges[i].CreatedAt != res.Exchanges[j].CreatedAt {
			return res.Exchanges[i].CreatedAt < res.Exchanges[j].CreatedAt
		}
		return res.Exchanges[i].ID < res.Exchanges[j].ID
	})
	res.Status = agentsStatusOK
	return res
}

// ReadAgentExchange loads a single owner-readable Q&A exchange transcript by id.
func ReadAgentExchange(cfg agentsConfig, exchangeID string) agentExchangeReadResult {
	if !cfg.HasMessagesConfig() {
		return agentExchangeReadResult{
			Status:  agentsStatusNotConfigured,
			Message: fmt.Sprintf("agent messages directory is not configured; add \"agents.messagesDir\" in %s", cliSettingsLabel(cfg.Path)),
		}
	}
	exID := strings.TrimSpace(exchangeID)
	if exID == "" || !agentSafeIDRegex.Get().MatchString(exID) {
		return agentExchangeReadResult{
			Status:  agentsStatusInvalid,
			Message: fmt.Sprintf("invalid exchangeId %q", exchangeID),
		}
	}
	rootInfo, err := os.Stat(cfg.MessagesDir)
	if err != nil {
		return agentExchangeReadResult{Status: agentsStatusUnknown, Message: fmt.Sprintf("cannot access messagesDir: %v", err)}
	}
	if !rootInfo.IsDir() {
		return agentExchangeReadResult{Status: agentsStatusUnknown, Message: "configured messagesDir is not a directory"}
	}
	filename := exID + ".json"
	path := filepath.Join(cfg.MessagesDir, "exchanges", filename)
	ex, err := readExchangeFile(path, filename)
	if err != nil {
		if errors.Is(err, os.ErrNotExist) {
			return agentExchangeReadResult{Status: agentsStatusInvalid, Message: fmt.Sprintf("exchange %q not found", exID)}
		}
		return agentExchangeReadResult{Status: agentsStatusUnknown, Message: fmt.Sprintf("cannot read exchange %s: %v", exID, err)}
	}
	exCopy := ex
	return agentExchangeReadResult{
		Status:   agentsStatusOK,
		Path:     path,
		Exchange: &exCopy,
	}
}
