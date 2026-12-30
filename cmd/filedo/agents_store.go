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

	"filedo/cmdmask"
	"filedo/fsx"
)

// AGENT-MESSAGES schema-1 sibling message store (rules 3-11).
// All directories come from explicit agentsConfig; zero hardcoded project names,
// repository names, or absolute paths exist in this file (rule 1).
// Existing progress/, findings/, and names/ directories are never touched (rule 2).
const (
	agentMessagesSchema           = 1
	agentMessageAuthority         = "agent"
	agentsStatusInvalid           = "invalid"
	agentPauseMaxDuration         = 24 * time.Hour
	agentMessagesDefaultRetention = 24 * time.Hour
	agentMessagesMaxRetention     = 7 * 24 * time.Hour
	agentMessagesMaxFiles         = 1000
	agentOrphanAckMaxAge          = 10 * time.Minute
	agentStaleTmpMaxAge           = 5 * time.Minute
	agentSendMaxAttempts          = 3

	agentMsgKindStop      = "stop"
	agentMsgKindPause     = "pause"
	agentMsgKindAttention = "attention"
	agentMsgKindInfo      = "info"

	agentTargetAgent   = "agent"
	agentTargetProject = "project"
	agentTargetTicket  = "ticket"

	agentAckDelivered = "delivered"
	agentAckConfirmed = "confirmed"

	agentAckViaSessionHost = "session-host"
	agentAckViaHook        = "hook"
	agentAckViaMCPNote     = "mcp-note"
	agentAckViaRead        = "read"

	agentDeliveryChannelSessionHost  = "session-host"
	agentDeliveryChannelStorePending = "store-pending"
)

// Lazy regexes keep startup cost zero (AGENT-MESSAGES rules 4, 7).
var (
	agentMessageFileRegex = newLazyRegexp(`^(\d{8}T\d{9})Z_(stop|pause|attention|info)_(agent|project|ticket)_([A-Za-z0-9\-]+)_([A-Za-z0-9\-]+)\.json$`)
	agentAckFileRegex     = newLazyRegexp(`^([A-Za-z0-9\-]+)_([A-Za-z0-9\-]+)_(delivered|confirmed)\.json$`)
	agentSafeIDRegex      = newLazyRegexp(`^[A-Za-z0-9\-]+$`)
)

type agentMessageTarget struct {
	Type  string `json:"type"`
	Value string `json:"value"`
}

type agentMessageSender struct {
	ID      string `json:"id"`
	Name    string `json:"name"`
	Program string `json:"program"`
	Project string `json:"project"`
	Ticket  string `json:"ticket"`
}

type agentMessage struct {
	Schema    int                `json:"schema"`
	ID        string             `json:"id"`
	At        string             `json:"at"`
	Kind      string             `json:"kind"`
	Target    agentMessageTarget `json:"target"`
	Sender    agentMessageSender `json:"sender"`
	Authority string             `json:"authority"`
	Text      string             `json:"text"`
	Ticket    string             `json:"ticket,omitempty"`
	Paths     []string           `json:"paths,omitempty"`
	ExpiresAt string             `json:"expiresAt,omitempty"`
}

type agentAckRecord struct {
	Schema       int    `json:"schema"`
	MsgID        string `json:"msgId"`
	ReceiverID   string `json:"receiverId"`
	ReceiverName string `json:"receiverName,omitempty"`
	State        string `json:"state"`
	At           string `json:"at"`
	Via          string `json:"via,omitempty"`
	Note         string `json:"note,omitempty"`
}

type agentAckSummary struct {
	ReceiverID   string `json:"receiverId"`
	ReceiverName string `json:"receiverName,omitempty"`
	At           string `json:"at"`
	Via          string `json:"via,omitempty"`
	Note         string `json:"note,omitempty"`
}

type agentDeliveryOutcome struct {
	ReceiverID   string `json:"receiverId"`
	SessionID    string `json:"sessionId,omitempty"`
	Channel      string `json:"channel"`
	Status       string `json:"status"`
	Via          string `json:"via,omitempty"`
	DeliveryMode string `json:"deliveryMode,omitempty"`
	Interrupted  bool   `json:"interrupted,omitempty"`
	Paused       bool   `json:"paused,omitempty"`
	PausedUntil  string `json:"pausedUntil,omitempty"`
	Error        string `json:"error,omitempty"`
}

type agentMessageView struct {
	agentMessage
	DeliveredTo []agentAckSummary `json:"deliveredTo"`
	ConfirmedBy []agentAckSummary `json:"confirmedBy"`
}

type agentSendRequest struct {
	Kind       string
	ToAgent    string
	ToProject  string
	ToTicket   string
	Sender     agentIdentity
	Text       string
	Ticket     string
	Paths      []string
	TTLMinutes int
	ExpiresAt  string
	MsgID      string
}

type agentSendResult struct {
	Status   string                 `json:"status"`
	Message  string                 `json:"message,omitempty"`
	Path     string                 `json:"path,omitempty"`
	Sent     *agentMessage          `json:"sent,omitempty"`
	Delivery []agentDeliveryOutcome `json:"delivery,omitempty"`
}

type agentReadRequest struct {
	Caller           agentIdentity
	IncludeConfirmed bool
	IncludeOthers    bool
	IncludeExpired   bool
	SentByMe         bool
	NoDeliveryAck    bool
	Kinds            []string
	TargetType       string
	TargetValue      string
}

type agentReadResult struct {
	Status       string             `json:"status"`
	Message      string             `json:"message,omitempty"`
	SkippedFiles int                `json:"skippedFiles,omitempty"`
	Messages     []agentMessageView `json:"messages"`
}

type agentConfirmRequest struct {
	MsgID    string
	Receiver agentIdentity
	Note     string
}

type agentConfirmResult struct {
	Status           string          `json:"status"`
	Message          string          `json:"message,omitempty"`
	Path             string          `json:"path,omitempty"`
	AlreadyConfirmed bool            `json:"alreadyConfirmed,omitempty"`
	Ack              *agentAckRecord `json:"ack,omitempty"`
}

type agentSweepResult struct {
	RemovedMessages int
	RemovedAcks     int
	RemovedTemps    int
	Errors          int
}

func isValidAgentMessageKind(kind string) bool {
	switch kind {
	case agentMsgKindStop, agentMsgKindPause, agentMsgKindAttention, agentMsgKindInfo:
		return true
	}
	return false
}

func isValidAgentTargetType(t string) bool {
	switch t {
	case agentTargetAgent, agentTargetProject, agentTargetTicket:
		return true
	}
	return false
}

// redactAgentMessageText scrubs both generic secrets/tokens/headers/URLs and
// FileDO credential values while keeping Windows paths and ordinary prose intact
// (AGENT-MESSAGES rule 9).
func redactAgentMessageText(s string) string {
	return cmdmask.Mask(redactCredentialText(s))
}

func formatAgentMessageStamp(t time.Time) string {
	u := t.UTC()
	ms := u.Nanosecond() / 1_000_000
	return fmt.Sprintf("%s%03dZ", u.Format("20060102T150405"), ms)
}

func generateAgentMessageID(now time.Time) (string, error) {
	var raw [6]byte
	if _, err := rand.Read(raw[:]); err != nil {
		return "", err
	}
	return fmt.Sprintf("msg-%s-%s", now.UTC().Format("20060102-150405"), hex.EncodeToString(raw[:])), nil
}

func buildAgentMessageFilename(at time.Time, msg agentMessage) string {
	return fmt.Sprintf("%s_%s_%s_%s_%s.json",
		formatAgentMessageStamp(at),
		msg.Kind,
		msg.Target.Type,
		sanitizeAgentFileToken(msg.Target.Value),
		msg.ID,
	)
}

func buildAgentAckFilename(msgID, receiverID, state string) string {
	return fmt.Sprintf("%s_%s_%s.json",
		msgID,
		sanitizeAgentFileToken(receiverID),
		state,
	)
}

func isBroadcastTarget(val string) bool {
	s := strings.TrimSpace(strings.ToLower(val))
	return s == "*" || s == "all" || s == "broadcast"
}

func validateAgentMessage(msg agentMessage, filename string) error {
	if msg.Schema != agentMessagesSchema {
		return fmt.Errorf("unsupported message schema %d", msg.Schema)
	}
	id := strings.TrimSpace(msg.ID)
	if id == "" || !agentSafeIDRegex.Get().MatchString(id) || id != msg.ID {
		return fmt.Errorf("invalid message id %q", msg.ID)
	}
	at, err := parseActivityTimestamp(msg.At)
	if err != nil {
		return fmt.Errorf("invalid message timestamp %q: %w", msg.At, err)
	}
	if !isValidAgentMessageKind(msg.Kind) {
		return fmt.Errorf("invalid message kind %q", msg.Kind)
	}
	if !isValidAgentTargetType(msg.Target.Type) {
		return fmt.Errorf("invalid target type %q", msg.Target.Type)
	}
	if hasControlChar(msg.Target.Value) || strings.TrimSpace(msg.Target.Value) == "" {
		return errors.New("target value must not be empty")
	}
	if isBroadcastTarget(msg.Target.Value) {
		return fmt.Errorf("broadcast target %q is not allowed", msg.Target.Value)
	}
	if hasControlChar(msg.Sender.ID) || strings.TrimSpace(msg.Sender.ID) == "" {
		return errors.New("sender id must not be empty")
	}
	if msg.Authority != agentMessageAuthority {
		return fmt.Errorf("message authority must be %q, got %q", agentMessageAuthority, msg.Authority)
	}
	if strings.TrimSpace(msg.Text) == "" {
		return errors.New("message text must not be empty")
	}
	if hasControlChar(msg.Ticket) {
		return errors.New("message ticket must not contain control characters")
	}
	for i, p := range msg.Paths {
		if hasControlChar(p) {
			return fmt.Errorf("message paths[%d] must not contain control characters", i)
		}
	}

	var expiresAt time.Time
	hasExpiry := strings.TrimSpace(msg.ExpiresAt) != ""
	if hasExpiry {
		expiresAt, err = parseActivityTimestamp(msg.ExpiresAt)
		if err != nil {
			return fmt.Errorf("invalid expiresAt %q: %w", msg.ExpiresAt, err)
		}
		if !expiresAt.After(at) {
			return errors.New("expiresAt must be strictly after at")
		}
	}
	if msg.Kind == agentMsgKindPause {
		if !hasExpiry {
			return errors.New("pause message requires expiresAt")
		}
		if expiresAt.Sub(at) > agentPauseMaxDuration {
			return errors.New("pause expiry must not exceed 24 hours")
		}
	}

	if filename != "" {
		m := agentMessageFileRegex.Get().FindStringSubmatch(filename)
		if m == nil {
			return fmt.Errorf("message filename %q does not match grammar", filename)
		}
		if m[2] != msg.Kind {
			return fmt.Errorf("message filename kind %q does not match body %q", m[2], msg.Kind)
		}
		if m[3] != msg.Target.Type {
			return fmt.Errorf("message filename target type %q does not match body %q", m[3], msg.Target.Type)
		}
		wantKey := sanitizeAgentFileToken(msg.Target.Value)
		if m[4] != wantKey {
			return fmt.Errorf("message filename target key %q does not match sanitized body %q", m[4], wantKey)
		}
		if m[5] != msg.ID {
			return fmt.Errorf("message filename id %q does not match body %q", m[5], msg.ID)
		}
	}
	return nil
}

func validateAgentAck(ack agentAckRecord, filename string) (knownState bool, err error) {
	if ack.Schema != agentMessagesSchema {
		return false, fmt.Errorf("unsupported ack schema %d", ack.Schema)
	}
	if ack.MsgID == "" || !agentSafeIDRegex.Get().MatchString(ack.MsgID) {
		return false, fmt.Errorf("invalid ack msgId %q", ack.MsgID)
	}
	if hasControlChar(ack.ReceiverID) || strings.TrimSpace(ack.ReceiverID) == "" {
		return false, errors.New("ack receiverId must not be empty")
	}
	if _, err := parseActivityTimestamp(ack.At); err != nil {
		return false, fmt.Errorf("invalid ack timestamp %q: %w", ack.At, err)
	}
	if hasControlChar(ack.Via) {
		return false, errors.New("ack via must not contain control characters")
	}
	if filename != "" {
		m := agentAckFileRegex.Get().FindStringSubmatch(filename)
		if m == nil {
			return false, fmt.Errorf("ack filename %q does not match grammar", filename)
		}
		if m[1] != ack.MsgID {
			return false, fmt.Errorf("ack filename msgId %q does not match body %q", m[1], ack.MsgID)
		}
		wantReceiver := sanitizeAgentFileToken(ack.ReceiverID)
		if m[2] != wantReceiver {
			return false, fmt.Errorf("ack filename receiver %q does not match sanitized body %q", m[2], wantReceiver)
		}
		if m[3] != ack.State {
			return false, fmt.Errorf("ack filename state %q does not match body %q", m[3], ack.State)
		}
	}
	if ack.State != agentAckDelivered && ack.State != agentAckConfirmed {
		return false, nil
	}
	return true, nil
}

// writeAgentFileAtomicNoReplace writes UTF-8 data (no BOM) to a unique sibling
// .tmp-<pid>-<rand> file created with O_EXCL, flushes, closes, and commits with
// a non-replacing rename (AGENT-MESSAGES rules 4, 7).
func writeAgentFileAtomicNoReplace(dst string, data []byte) error {
	var nonce [4]byte
	if _, err := rand.Read(nonce[:]); err != nil {
		return err
	}
	tmp := fmt.Sprintf("%s.tmp-%d-%s", dst, os.Getpid(), hex.EncodeToString(nonce[:]))
	f, err := os.OpenFile(tmp, os.O_WRONLY|os.O_CREATE|os.O_EXCL, 0o600)
	if err != nil {
		return err
	}
	cleanup := func() {
		_ = os.Remove(tmp)
	}
	if _, err := f.Write(data); err != nil {
		_ = f.Close()
		cleanup()
		return err
	}
	if err := f.Sync(); err != nil {
		_ = f.Close()
		cleanup()
		return err
	}
	if err := f.Close(); err != nil {
		cleanup()
		return err
	}
	if err := fsx.RenameNoReplace(tmp, dst); err != nil {
		cleanup()
		return err
	}
	return nil
}

func resolveSendTarget(req agentSendRequest) (agentMessageTarget, error) {
	count := 0
	var target agentMessageTarget
	if req.ToAgent != "" {
		count++
		target = agentMessageTarget{Type: agentTargetAgent, Value: req.ToAgent}
	}
	if req.ToProject != "" {
		count++
		target = agentMessageTarget{Type: agentTargetProject, Value: req.ToProject}
	}
	if req.ToTicket != "" {
		count++
		target = agentMessageTarget{Type: agentTargetTicket, Value: req.ToTicket}
	}
	if count == 0 {
		return agentMessageTarget{}, errors.New("explicit target required (toAgent, toProject, or toTicket); broadcast is not allowed")
	}
	if count > 1 {
		return agentMessageTarget{}, errors.New("specify exactly one target (toAgent, toProject, or toTicket)")
	}
	if hasControlChar(target.Value) {
		return agentMessageTarget{}, errors.New("target value must not contain control characters")
	}
	target.Value = strings.TrimSpace(target.Value)
	if target.Value == "" {
		return agentMessageTarget{}, errors.New("target value must not be empty")
	}
	if isBroadcastTarget(target.Value) {
		return agentMessageTarget{}, fmt.Errorf("broadcast target %q is not allowed", target.Value)
	}
	return target, nil
}

// SendAgentMessage writes a validated, redacted schema-1 coordination message
// into <messagesDir>/messages/ using lock-free atomic creation (AGENT-MESSAGES
// rules 3, 4, 6, 9).
func SendAgentMessage(cfg agentsConfig, req agentSendRequest) agentSendResult {
	return sendAgentMessageAt(cfg, req, time.Now().UTC())
}

func sendAgentMessageAt(cfg agentsConfig, req agentSendRequest, now time.Time) agentSendResult {
	now = now.UTC()
	if !cfg.HasMessagesConfig() {
		return agentSendResult{
			Status:  agentsStatusNotConfigured,
			Message: fmt.Sprintf("agent messages directory is not configured; add \"agents.messagesDir\" in %s", cliSettingsLabel(cfg.Path)),
		}
	}
	kind := strings.ToLower(strings.TrimSpace(req.Kind))
	if !isValidAgentMessageKind(kind) {
		return agentSendResult{
			Status:  agentsStatusInvalid,
			Message: fmt.Sprintf("invalid message kind %q; expected stop, pause, attention, or info", req.Kind),
		}
	}
	target, err := resolveSendTarget(req)
	if err != nil {
		return agentSendResult{Status: agentsStatusInvalid, Message: err.Error()}
	}
	if hasControlChar(req.Sender.ID) || strings.TrimSpace(req.Sender.ID) == "" {
		return agentSendResult{Status: agentsStatusInvalid, Message: "sender id is required"}
	}
	rawText := strings.TrimSpace(req.Text)
	if rawText == "" {
		return agentSendResult{Status: agentsStatusInvalid, Message: "message text must not be empty"}
	}
	redactedText := redactAgentMessageText(rawText)
	if strings.TrimSpace(redactedText) == "" {
		return agentSendResult{Status: agentsStatusInvalid, Message: "message text must not be empty"}
	}
	ticket := strings.TrimSpace(req.Ticket)
	if hasControlChar(req.Ticket) {
		return agentSendResult{Status: agentsStatusInvalid, Message: "ticket must not contain control characters"}
	}
	var cleanPaths []string
	for i, p := range req.Paths {
		if hasControlChar(p) {
			return agentSendResult{Status: agentsStatusInvalid, Message: fmt.Sprintf("paths[%d] must not contain control characters", i)}
		}
		if tp := strings.TrimSpace(p); tp != "" {
			cleanPaths = append(cleanPaths, tp)
		}
	}

	if req.TTLMinutes < 0 {
		return agentSendResult{Status: agentsStatusInvalid, Message: "ttlMinutes must be positive"}
	}
	hasTTL := req.TTLMinutes > 0
	hasExpiresAt := strings.TrimSpace(req.ExpiresAt) != ""
	if hasTTL && hasExpiresAt {
		return agentSendResult{Status: agentsStatusInvalid, Message: "specify either ttlMinutes or expiresAt, not both"}
	}
	var expiresAtStr string
	if hasTTL {
		exp := now.Add(time.Duration(req.TTLMinutes) * time.Minute)
		if kind == agentMsgKindPause && exp.Sub(now) > agentPauseMaxDuration {
			return agentSendResult{Status: agentsStatusInvalid, Message: "pause expiry must not exceed 24 hours"}
		}
		expiresAtStr = exp.UTC().Format(time.RFC3339Nano)
	} else if hasExpiresAt {
		exp, perr := parseActivityTimestamp(req.ExpiresAt)
		if perr != nil {
			return agentSendResult{Status: agentsStatusInvalid, Message: fmt.Sprintf("invalid expiresAt %q: %v", req.ExpiresAt, perr)}
		}
		if !exp.After(now) {
			return agentSendResult{Status: agentsStatusInvalid, Message: "expiresAt must be strictly after send time"}
		}
		if kind == agentMsgKindPause && exp.Sub(now) > agentPauseMaxDuration {
			return agentSendResult{Status: agentsStatusInvalid, Message: "pause expiry must not exceed 24 hours"}
		}
		expiresAtStr = exp.UTC().Format(time.RFC3339Nano)
	} else if kind == agentMsgKindPause {
		return agentSendResult{Status: agentsStatusInvalid, Message: "pause message requires ttlMinutes or expiresAt (at most 24 hours)"}
	}

	explicitID := strings.TrimSpace(req.MsgID)
	if explicitID != "" && !agentSafeIDRegex.Get().MatchString(explicitID) {
		return agentSendResult{Status: agentsStatusInvalid, Message: fmt.Sprintf("invalid msgId %q", req.MsgID)}
	}

	messagesDir := filepath.Join(cfg.MessagesDir, "messages")
	if info, serr := os.Stat(cfg.MessagesDir); serr == nil && !info.IsDir() {
		return agentSendResult{Status: agentsStatusUnknown, Message: "configured messagesDir is not a directory"}
	}
	if err := os.MkdirAll(messagesDir, 0o700); err != nil {
		return agentSendResult{Status: agentsStatusUnknown, Message: fmt.Sprintf("cannot prepare messages directory: %v", err)}
	}

	senderName := strings.TrimSpace(req.Sender.Name)
	if senderName == "" {
		senderName = strings.TrimSpace(req.Sender.ID)
	}
	msg := agentMessage{
		Schema:    agentMessagesSchema,
		At:        now.Format(time.RFC3339Nano),
		Kind:      kind,
		Target:    target,
		Sender: agentMessageSender{
			ID:      strings.TrimSpace(req.Sender.ID),
			Name:    senderName,
			Program: strings.TrimSpace(req.Sender.Program),
			Project: strings.TrimSpace(req.Sender.Project),
			Ticket:  strings.TrimSpace(req.Sender.Ticket),
		},
		Authority: agentMessageAuthority,
		Text:      redactedText,
		Ticket:    ticket,
		Paths:     cleanPaths,
		ExpiresAt: expiresAtStr,
	}

	attempts := agentSendMaxAttempts
	if explicitID != "" {
		attempts = 1
	}
	var lastErr error
	for attempt := 0; attempt < attempts; attempt++ {
		if explicitID != "" {
			msg.ID = explicitID
		} else {
			genID, gerr := generateAgentMessageID(now)
			if gerr != nil {
				return agentSendResult{Status: agentsStatusUnknown, Message: fmt.Sprintf("cannot generate message id: %v", gerr)}
			}
			msg.ID = genID
		}
		filename := buildAgentMessageFilename(now, msg)
		if verr := validateAgentMessage(msg, filename); verr != nil {
			return agentSendResult{Status: agentsStatusInvalid, Message: verr.Error()}
		}
		data, merr := json.Marshal(msg)
		if merr != nil {
			return agentSendResult{Status: agentsStatusUnknown, Message: fmt.Sprintf("cannot encode message: %v", merr)}
		}
		dst := filepath.Join(messagesDir, filename)
		if werr := writeAgentFileAtomicNoReplace(dst, data); werr != nil {
			if errors.Is(werr, fsx.ErrDestinationExists) && explicitID == "" {
				lastErr = werr
				continue
			}
			if errors.Is(werr, fsx.ErrDestinationExists) {
				return agentSendResult{Status: agentsStatusInvalid, Message: fmt.Sprintf("message id %q already exists", msg.ID)}
			}
			return agentSendResult{Status: agentsStatusUnknown, Message: fmt.Sprintf("cannot write message: %v", werr)}
		}
		_ = sweepAgentMessageStoreAt(cfg, now, agentMessagesDefaultRetention, agentMessagesMaxFiles)
		sentCopy := msg
		delivery := deliverAgentMessage(cfg, sentCopy)
		return agentSendResult{
			Status:   agentsStatusOK,
			Path:     dst,
			Sent:     &sentCopy,
			Delivery: delivery,
		}
	}
	return agentSendResult{Status: agentsStatusUnknown, Message: fmt.Sprintf("cannot allocate unique message id: %v", lastErr)}
}

func messageMatchesCaller(msg agentMessage, caller agentIdentity) bool {
	switch msg.Target.Type {
	case agentTargetAgent:
		return caller.ID != "" && msg.Target.Value == caller.ID
	case agentTargetProject:
		return caller.Project != "" && strings.EqualFold(msg.Target.Value, caller.Project)
	case agentTargetTicket:
		return caller.Ticket != "" && strings.EqualFold(msg.Target.Value, caller.Ticket)
	}
	return false
}

func filenameMatchesPrefilter(targetType, targetKey string, caller agentIdentity, req agentReadRequest, callerAgentKey, callerProjectKey, callerTicketKey, explicitTargetKey string) bool {
	if req.TargetType != "" {
		if targetType != req.TargetType {
			return false
		}
		if explicitTargetKey != "" {
			if targetType == agentTargetAgent {
				if targetKey != explicitTargetKey {
					return false
				}
			} else if !strings.EqualFold(targetKey, explicitTargetKey) {
				return false
			}
		}
		return true
	}
	if req.IncludeOthers || req.SentByMe {
		return true
	}
	switch targetType {
	case agentTargetAgent:
		return caller.ID != "" && targetKey == callerAgentKey
	case agentTargetProject:
		return caller.Project != "" && strings.EqualFold(targetKey, callerProjectKey)
	case agentTargetTicket:
		return caller.Ticket != "" && strings.EqualFold(targetKey, callerTicketKey)
	}
	return false
}

type parsedAcksIndex struct {
	delivered    map[string]map[string]agentAckSummary
	confirmed    map[string]map[string]agentAckSummary
	skippedFiles int
}

func readAgentAcksIndex(acksDir string) (parsedAcksIndex, error) {
	idx := parsedAcksIndex{
		delivered: make(map[string]map[string]agentAckSummary),
		confirmed: make(map[string]map[string]agentAckSummary),
	}
	info, err := os.Stat(acksDir)
	if err != nil {
		if errors.Is(err, os.ErrNotExist) {
			return idx, nil
		}
		return idx, err
	}
	if !info.IsDir() {
		return idx, errors.New("acks path is not a directory")
	}
	entries, err := os.ReadDir(acksDir)
	if err != nil {
		return idx, err
	}
	re := agentAckFileRegex.Get()
	for _, entry := range entries {
		if entry.IsDir() {
			continue
		}
		name := entry.Name()
		if strings.Contains(name, ".tmp-") || !re.MatchString(name) {
			continue
		}
		raw, rerr := os.ReadFile(filepath.Join(acksDir, name))
		if rerr != nil {
			idx.skippedFiles++
			continue
		}
		trimmed := bytes.TrimSpace(bytes.TrimPrefix(raw, []byte{0xEF, 0xBB, 0xBF}))
		if len(trimmed) == 0 {
			idx.skippedFiles++
			continue
		}
		var ack agentAckRecord
		if uerr := json.Unmarshal(trimmed, &ack); uerr != nil {
			idx.skippedFiles++
			continue
		}
		knownState, verr := validateAgentAck(ack, name)
		if verr != nil {
			idx.skippedFiles++
			continue
		}
		if !knownState {
			continue
		}
		summary := agentAckSummary{
			ReceiverID:   ack.ReceiverID,
			ReceiverName: strings.TrimSpace(ack.ReceiverName),
			At:           ack.At,
			Via:          strings.TrimSpace(ack.Via),
			Note:         ack.Note,
		}
		mergeAckSummary(idx.delivered, ack.MsgID, summary)
		if ack.State == agentAckConfirmed {
			mergeAckSummary(idx.confirmed, ack.MsgID, summary)
		}
	}
	return idx, nil
}

func mergeAckSummary(bucket map[string]map[string]agentAckSummary, msgID string, s agentAckSummary) {
	m := bucket[msgID]
	if m == nil {
		m = make(map[string]agentAckSummary)
		bucket[msgID] = m
	}
	prev, exists := m[s.ReceiverID]
	if !exists || s.At < prev.At || (prev.ReceiverName == "" && s.ReceiverName != "") || (prev.Via == "" && s.Via != "") || (prev.Note == "" && s.Note != "") {
		if exists {
			if prev.ReceiverName != "" && s.ReceiverName == "" {
				s.ReceiverName = prev.ReceiverName
			}
			if prev.Via != "" && s.Via == "" {
				s.Via = prev.Via
			}
			if prev.Note != "" && s.Note == "" {
				s.Note = prev.Note
			}
			if prev.At != "" && prev.At < s.At {
				s.At = prev.At
			}
		}
		m[s.ReceiverID] = s
	}
}

func sortedAckSummaries(m map[string]agentAckSummary) []agentAckSummary {
	if len(m) == 0 {
		return []agentAckSummary{}
	}
	out := make([]agentAckSummary, 0, len(m))
	for _, s := range m {
		out = append(out, s)
	}
	sort.Slice(out, func(i, j int) bool {
		if out[i].At != out[j].At {
			return out[i].At < out[j].At
		}
		return out[i].ReceiverID < out[j].ReceiverID
	})
	return out
}

func writeAgentAckAtomic(cfg agentsConfig, msgID string, receiver agentIdentity, state, via, note string, now time.Time) (dst string, alreadyExists bool, rec agentAckRecord, err error) {
	acksDir := filepath.Join(cfg.MessagesDir, "acks")
	if info, serr := os.Stat(cfg.MessagesDir); serr == nil && !info.IsDir() {
		return "", false, agentAckRecord{}, errors.New("configured messagesDir is not a directory")
	}
	if err = os.MkdirAll(acksDir, 0o700); err != nil {
		return "", false, agentAckRecord{}, err
	}
	receiverID := strings.TrimSpace(receiver.ID)
	receiverName := strings.TrimSpace(receiver.Name)
	if receiverName == "" {
		receiverName = receiverID
	}
	rec = agentAckRecord{
		Schema:       agentMessagesSchema,
		MsgID:        msgID,
		ReceiverID:   receiverID,
		ReceiverName: receiverName,
		State:        state,
		At:           now.UTC().Format(time.RFC3339Nano),
		Via:          strings.TrimSpace(via),
		Note:         redactAgentMessageText(strings.TrimSpace(note)),
	}
	filename := buildAgentAckFilename(msgID, receiverID, state)
	dst = filepath.Join(acksDir, filename)
	data, err := json.Marshal(rec)
	if err != nil {
		return dst, false, agentAckRecord{}, err
	}
	if err = writeAgentFileAtomicNoReplace(dst, data); err != nil {
		if errors.Is(err, fsx.ErrDestinationExists) {
			if raw, rerr := os.ReadFile(dst); rerr == nil {
				var existing agentAckRecord
				if json.Unmarshal(bytes.TrimSpace(bytes.TrimPrefix(raw, []byte{0xEF, 0xBB, 0xBF})), &existing) == nil && existing.Schema == agentMessagesSchema {
					rec = existing
				}
			}
			return dst, true, rec, nil
		}
		return dst, false, agentAckRecord{}, err
	}
	return dst, false, rec, nil
}

// ReadAgentMessages prefilters <messagesDir>/messages/ by filename before
// parsing JSON, returns matching active unconfirmed messages (unless requested
// otherwise), writes idempotent delivery acks for addressed inbox reads, and
// attaches deliveredTo / confirmedBy summaries (AGENT-MESSAGES rules 5, 7, 8, 10).
func ReadAgentMessages(cfg agentsConfig, req agentReadRequest) agentReadResult {
	return readAgentMessagesAt(cfg, req, time.Now().UTC())
}

func readAgentMessagesAt(cfg agentsConfig, req agentReadRequest, now time.Time) agentReadResult {
	now = now.UTC()
	res := agentReadResult{Messages: []agentMessageView{}}
	if !cfg.HasMessagesConfig() {
		res.Status = agentsStatusNotConfigured
		res.Message = fmt.Sprintf("agent messages directory is not configured; add \"agents.messagesDir\" in %s", cliSettingsLabel(cfg.Path))
		return res
	}

	kindFilter := make(map[string]bool, len(req.Kinds))
	for _, k := range req.Kinds {
		lk := strings.ToLower(strings.TrimSpace(k))
		if !isValidAgentMessageKind(lk) {
			res.Status = agentsStatusInvalid
			res.Message = fmt.Sprintf("invalid kind filter %q; expected stop, pause, attention, or info", k)
			return res
		}
		kindFilter[lk] = true
	}
	req.TargetType = strings.ToLower(strings.TrimSpace(req.TargetType))
	req.TargetValue = strings.TrimSpace(req.TargetValue)
	if req.TargetType != "" && !isValidAgentTargetType(req.TargetType) {
		res.Status = agentsStatusInvalid
		res.Message = fmt.Sprintf("invalid targetType filter %q; expected agent, project, or ticket", req.TargetType)
		return res
	}
	if req.TargetValue != "" && req.TargetType == "" {
		res.Status = agentsStatusInvalid
		res.Message = "targetValue filter requires targetType"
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

	acksIdx, err := readAgentAcksIndex(filepath.Join(cfg.MessagesDir, "acks"))
	if err != nil {
		res.Status = agentsStatusUnknown
		res.Message = fmt.Sprintf("cannot read acks directory: %v", err)
		return res
	}
	res.SkippedFiles += acksIdx.skippedFiles

	messagesDir := filepath.Join(cfg.MessagesDir, "messages")
	msgsInfo, err := os.Stat(messagesDir)
	if err != nil {
		if errors.Is(err, os.ErrNotExist) {
			res.Status = agentsStatusOK
			return res
		}
		res.Status = agentsStatusUnknown
		res.Message = fmt.Sprintf("cannot access messages directory: %v", err)
		return res
	}
	if !msgsInfo.IsDir() {
		res.Status = agentsStatusUnknown
		res.Message = "messages path is not a directory"
		return res
	}
	entries, err := os.ReadDir(messagesDir)
	if err != nil {
		res.Status = agentsStatusUnknown
		res.Message = fmt.Sprintf("cannot read messages directory: %v", err)
		return res
	}

	caller := req.Caller
	caller.ID = strings.TrimSpace(caller.ID)
	caller.Project = strings.TrimSpace(caller.Project)
	caller.Ticket = strings.TrimSpace(caller.Ticket)

	callerAgentKey := sanitizeAgentFileToken(caller.ID)
	callerProjectKey := sanitizeAgentFileToken(caller.Project)
	callerTicketKey := sanitizeAgentFileToken(caller.Ticket)
	var explicitTargetKey string
	if req.TargetValue != "" {
		explicitTargetKey = sanitizeAgentFileToken(req.TargetValue)
	}

	re := agentMessageFileRegex.Get()
	for _, entry := range entries {
		if entry.IsDir() {
			continue
		}
		name := entry.Name()
		if strings.Contains(name, ".tmp-") {
			continue
		}
		m := re.FindStringSubmatch(name)
		if m == nil {
			continue
		}
		if len(kindFilter) > 0 && !kindFilter[m[2]] {
			continue
		}
		if !filenameMatchesPrefilter(m[3], m[4], caller, req, callerAgentKey, callerProjectKey, callerTicketKey, explicitTargetKey) {
			continue
		}

		raw, rerr := os.ReadFile(filepath.Join(messagesDir, name))
		if rerr != nil {
			res.SkippedFiles++
			continue
		}
		trimmed := bytes.TrimSpace(bytes.TrimPrefix(raw, []byte{0xEF, 0xBB, 0xBF}))
		if len(trimmed) == 0 {
			res.SkippedFiles++
			continue
		}
		var msg agentMessage
		if uerr := json.Unmarshal(trimmed, &msg); uerr != nil {
			res.SkippedFiles++
			continue
		}
		if verr := validateAgentMessage(msg, name); verr != nil {
			res.SkippedFiles++
			continue
		}
		if msg.ExpiresAt != "" && !req.IncludeExpired {
			exp, perr := parseActivityTimestamp(msg.ExpiresAt)
			if perr != nil || !exp.After(now) {
				continue
			}
		}
		if req.TargetType != "" {
			if msg.Target.Type != req.TargetType {
				continue
			}
			if req.TargetValue != "" {
				if msg.Target.Type == agentTargetAgent {
					if msg.Target.Value != req.TargetValue {
						continue
					}
				} else if !strings.EqualFold(msg.Target.Value, req.TargetValue) {
					continue
				}
			}
		}
		addressed := messageMatchesCaller(msg, caller)
		isSent := caller.ID != "" && msg.Sender.ID == caller.ID
		if req.SentByMe && !isSent {
			continue
		}
		if !req.SentByMe && !req.IncludeOthers && req.TargetType == "" && !addressed {
			continue
		}
		if !req.IncludeConfirmed && !req.SentByMe && caller.ID != "" {
			if confMap := acksIdx.confirmed[msg.ID]; confMap != nil {
				if _, alreadyConfirmed := confMap[caller.ID]; alreadyConfirmed {
					continue
				}
			}
		}

		if addressed && !req.NoDeliveryAck && !req.SentByMe && caller.ID != "" {
			alreadyKnown := false
			if delMap := acksIdx.delivered[msg.ID]; delMap != nil {
				_, alreadyKnown = delMap[caller.ID]
			}
			if !alreadyKnown {
				if _, _, rec, werr := writeAgentAckAtomic(cfg, msg.ID, caller, agentAckDelivered, agentAckViaRead, "", now); werr == nil {
					mergeAckSummary(acksIdx.delivered, msg.ID, agentAckSummary{
						ReceiverID:   rec.ReceiverID,
						ReceiverName: rec.ReceiverName,
						At:           rec.At,
						Via:          strings.TrimSpace(rec.Via),
					})
				}
			}
		}

		res.Messages = append(res.Messages, agentMessageView{
			agentMessage: msg,
			DeliveredTo:  sortedAckSummaries(acksIdx.delivered[msg.ID]),
			ConfirmedBy:  sortedAckSummaries(acksIdx.confirmed[msg.ID]),
		})
	}

	sort.Slice(res.Messages, func(i, j int) bool {
		if res.Messages[i].At != res.Messages[j].At {
			return res.Messages[i].At < res.Messages[j].At
		}
		return res.Messages[i].ID < res.Messages[j].ID
	})

	res.Status = agentsStatusOK
	return res
}

// ConfirmAgentMessage writes an idempotent, atomic per-receiver confirmation
// file under <messagesDir>/acks/ (AGENT-MESSAGES rules 7, 8, 9).
func ConfirmAgentMessage(cfg agentsConfig, req agentConfirmRequest) agentConfirmResult {
	return confirmAgentMessageAt(cfg, req, time.Now().UTC())
}

func confirmAgentMessageAt(cfg agentsConfig, req agentConfirmRequest, now time.Time) agentConfirmResult {
	now = now.UTC()
	if !cfg.HasMessagesConfig() {
		return agentConfirmResult{
			Status:  agentsStatusNotConfigured,
			Message: fmt.Sprintf("agent messages directory is not configured; add \"agents.messagesDir\" in %s", cliSettingsLabel(cfg.Path)),
		}
	}
	msgID := strings.TrimSpace(req.MsgID)
	if msgID == "" || !agentSafeIDRegex.Get().MatchString(msgID) {
		return agentConfirmResult{Status: agentsStatusInvalid, Message: fmt.Sprintf("invalid msgId %q", req.MsgID)}
	}
	if hasControlChar(req.Receiver.ID) || strings.TrimSpace(req.Receiver.ID) == "" {
		return agentConfirmResult{Status: agentsStatusInvalid, Message: "receiver id is required"}
	}

	dst, existed, rec, err := writeAgentAckAtomic(cfg, msgID, req.Receiver, agentAckConfirmed, "", req.Note, now)
	if err != nil {
		return agentConfirmResult{Status: agentsStatusUnknown, Message: fmt.Sprintf("cannot write confirmation ack: %v", err)}
	}
	if existed {
		if raw, rerr := os.ReadFile(dst); rerr == nil {
			var existing agentAckRecord
			if json.Unmarshal(bytes.TrimSpace(bytes.TrimPrefix(raw, []byte{0xEF, 0xBB, 0xBF})), &existing) == nil && existing.Schema == agentMessagesSchema {
				rec = existing
			}
		}
	}
	ackCopy := rec
	return agentConfirmResult{
		Status:           agentsStatusOK,
		Path:             dst,
		AlreadyConfirmed: existed,
		Ack:              &ackCopy,
	}
}

// SweepAgentMessages performs best-effort retention cleanup strictly inside
// <messagesDir>/messages/ and <messagesDir>/acks/ (AGENT-MESSAGES rule 11).
// It never touches progress/, findings/, names/, or exchanges/.
func SweepAgentMessages(cfg agentsConfig) agentSweepResult {
	return sweepAgentMessageStoreAt(cfg, time.Now().UTC(), agentMessagesDefaultRetention, agentMessagesMaxFiles)
}

func sweepAgentMessageStoreAt(cfg agentsConfig, now time.Time, retention time.Duration, maxFiles int) agentSweepResult {
	var res agentSweepResult
	if !cfg.HasMessagesConfig() {
		return res
	}
	now = now.UTC()
	if retention <= 0 {
		retention = agentMessagesDefaultRetention
	}
	if retention > agentMessagesMaxRetention {
		retention = agentMessagesMaxRetention
	}
	if maxFiles <= 0 || maxFiles > agentMessagesMaxFiles {
		maxFiles = agentMessagesMaxFiles
	}

	messagesDir := filepath.Join(cfg.MessagesDir, "messages")
	acksDir := filepath.Join(cfg.MessagesDir, "acks")
	msgRe := agentMessageFileRegex.Get()
	ackRe := agentAckFileRegex.Get()

	type liveMessage struct {
		name string
		id   string
		ref  time.Time
	}
	var kept []liveMessage
	liveIDs := make(map[string]bool)
	removedIDs := make(map[string]bool)

	if msgEntries, err := os.ReadDir(messagesDir); err == nil {
		for _, entry := range msgEntries {
			if entry.IsDir() {
				continue
			}
			name := entry.Name()
			full := filepath.Join(messagesDir, name)
			info, ierr := entry.Info()
			if strings.Contains(name, ".tmp-") {
				if ierr == nil && now.Sub(info.ModTime().UTC()) > agentStaleTmpMaxAge {
					if rerr := os.Remove(full); rerr == nil {
						res.RemovedTemps++
					} else {
						res.Errors++
					}
				}
				continue
			}
			m := msgRe.FindStringSubmatch(name)
			if m == nil {
				continue
			}
			msgID := m[5]
			ref := time.Time{}
			if raw, rerr := os.ReadFile(full); rerr == nil {
				var msg agentMessage
				if json.Unmarshal(bytes.TrimSpace(bytes.TrimPrefix(raw, []byte{0xEF, 0xBB, 0xBF})), &msg) == nil {
					if at, perr := parseActivityTimestamp(msg.At); perr == nil {
						ref = at
					}
					if msg.ExpiresAt != "" {
						if exp, perr := parseActivityTimestamp(msg.ExpiresAt); perr == nil && exp.After(ref) {
							ref = exp
						}
					}
				}
			}
			if ref.IsZero() && ierr == nil {
				ref = info.ModTime().UTC()
			}
			if !ref.IsZero() && now.Sub(ref) > retention {
				if rerr := os.Remove(full); rerr == nil {
					res.RemovedMessages++
					removedIDs[msgID] = true
				} else {
					res.Errors++
					liveIDs[msgID] = true
				}
				continue
			}
			kept = append(kept, liveMessage{name: name, id: msgID, ref: ref})
			liveIDs[msgID] = true
		}

		if len(kept) > maxFiles {
			sort.Slice(kept, func(i, j int) bool {
				if !kept[i].ref.Equal(kept[j].ref) {
					return kept[i].ref.Before(kept[j].ref)
				}
				return kept[i].name < kept[j].name
			})
			excess := len(kept) - maxFiles
			for i := 0; i < excess; i++ {
				full := filepath.Join(messagesDir, kept[i].name)
				if rerr := os.Remove(full); rerr == nil {
					res.RemovedMessages++
					delete(liveIDs, kept[i].id)
					removedIDs[kept[i].id] = true
				} else {
					res.Errors++
				}
			}
		}
	}

	if ackEntries, err := os.ReadDir(acksDir); err == nil {
		for _, entry := range ackEntries {
			if entry.IsDir() {
				continue
			}
			name := entry.Name()
			full := filepath.Join(acksDir, name)
			info, ierr := entry.Info()
			if strings.Contains(name, ".tmp-") {
				if ierr == nil && now.Sub(info.ModTime().UTC()) > agentStaleTmpMaxAge {
					if rerr := os.Remove(full); rerr == nil {
						res.RemovedTemps++
					} else {
						res.Errors++
					}
				}
				continue
			}
			m := ackRe.FindStringSubmatch(name)
			if m == nil {
				continue
			}
			msgID := m[1]
			if removedIDs[msgID] {
				if rerr := os.Remove(full); rerr == nil {
					res.RemovedAcks++
				} else {
					res.Errors++
				}
				continue
			}
			if !liveIDs[msgID] && ierr == nil && now.Sub(info.ModTime().UTC()) > agentOrphanAckMaxAge {
				if rerr := os.Remove(full); rerr == nil {
					res.RemovedAcks++
				} else {
					res.Errors++
				}
			}
		}
	}
	return res
}
