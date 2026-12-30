//go:build windows

package sessionhost

import (
	"bytes"
	"context"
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

	"filedo/fsx"
	"filedo/lazyre"
)

const (
	deliverSchema           = 1
	deliverAuthorityAgent   = "agent"
	deliverAckDelivered     = "delivered"
	deliverAckConfirmed     = "confirmed"
	deliverKindStop         = "stop"
	deliverKindPause        = "pause"
	deliverKindAttention    = "attention"
	deliverKindInfo         = "info"
	deliverTargetAgent      = "agent"
	deliverTargetProject    = "project"
	deliverTargetTicket     = "ticket"
	deliverPauseMaxDuration = 24 * time.Hour

	defaultWatcherPollInterval = 250 * time.Millisecond
	maxRecentDeliveries        = 256
)

type deliverInflightEntry struct {
	done chan struct{}
}

type recentDeliverRecord struct {
	outcome IPCDeliverOutcome
	byWatch bool
}

func deliverCacheKey(msgID, sessionID string) string {
	return msgID + "\x00" + sessionID
}

func (h *Host) recordRecentDeliveryLocked(key string, outcome IPCDeliverOutcome, byWatch bool) {
	if h.recentDeliveries == nil {
		h.recentDeliveries = make(map[string]recentDeliverRecord)
	}
	if _, exists := h.recentDeliveries[key]; !exists {
		h.recentDeliverKeys = append(h.recentDeliverKeys, key)
		for len(h.recentDeliverKeys) > maxRecentDeliveries {
			evict := h.recentDeliverKeys[0]
			h.recentDeliverKeys = h.recentDeliverKeys[1:]
			delete(h.recentDeliveries, evict)
		}
	}
	h.recentDeliveries[key] = recentDeliverRecord{
		outcome: outcome,
		byWatch: byWatch,
	}
}

var (
	deliverMsgFileRegex = lazyre.New(`^(\d{8}T\d{9})Z_(stop|pause|attention|info)_(agent|project|ticket)_([A-Za-z0-9\-]+)_([A-Za-z0-9\-]+)\.json$`)
	deliverSafeIDRegex  = lazyre.New(`^[A-Za-z0-9\-]+$`)
)

type deliverAckRecord struct {
	Schema       int    `json:"schema"`
	MsgID        string `json:"msgId"`
	ReceiverID   string `json:"receiverId"`
	ReceiverName string `json:"receiverName,omitempty"`
	State        string `json:"state"`
	At           string `json:"at"`
	Via          string `json:"via,omitempty"`
	Note         string `json:"note,omitempty"`
}

type deliverMessageFile struct {
	Schema int    `json:"schema"`
	ID     string `json:"id"`
	At     string `json:"at"`
	Kind   string `json:"kind"`
	Target struct {
		Type  string `json:"type"`
		Value string `json:"value"`
	} `json:"target"`
	Sender struct {
		ID      string `json:"id"`
		Name    string `json:"name"`
		Program string `json:"program"`
		Project string `json:"project"`
		Ticket  string `json:"ticket"`
	} `json:"sender"`
	Authority string   `json:"authority"`
	Text      string   `json:"text"`
	Ticket    string   `json:"ticket,omitempty"`
	Paths     []string `json:"paths,omitempty"`
	ExpiresAt string   `json:"expiresAt,omitempty"`
}

type validatedDeliver struct {
	messagesDir string
	msgID       string
	at          time.Time
	kind        string
	targetType  string
	targetValue string
	senderID    string
	senderLabel string
	text        string
	ticket      string
	paths       []string
	expiresAt   time.Time
	hasExpiry   bool
	expired     bool
}

type matchedTargetSession struct {
	session    *ManagedSession
	info       SessionInfo
	receiverID string
}

// sanitizeAgentFileToken matches AGENT-MESSAGES rule 4 so filename tokens and
// ack receiver keys stay compatible with cmd/filedo and external hooks.
func sanitizeAgentFileToken(value string) string {
	var b strings.Builder
	b.Grow(len(value))
	for i := 0; i < len(value); i++ {
		c := value[i]
		if (c >= 'a' && c <= 'z') || (c >= 'A' && c <= 'Z') || (c >= '0' && c <= '9') || c == '-' {
			b.WriteByte(c)
		} else {
			b.WriteByte('-')
		}
	}
	safe := strings.Trim(b.String(), "-")
	if safe == "" {
		return "unknown"
	}
	return safe
}

func isDeliverKindValid(kind string) bool {
	switch kind {
	case deliverKindStop, deliverKindPause, deliverKindAttention, deliverKindInfo:
		return true
	default:
		return false
	}
}

func isDeliverTargetTypeValid(targetType string) bool {
	switch targetType {
	case deliverTargetAgent, deliverTargetProject, deliverTargetTicket:
		return true
	default:
		return false
	}
}

func isDeliverBroadcastTarget(val string) bool {
	s := strings.ToLower(strings.TrimSpace(val))
	return s == "*" || s == "all" || s == "broadcast"
}

func parseDeliverTimestamp(raw string) (time.Time, error) {
	s := strings.TrimSpace(raw)
	if s == "" {
		return time.Time{}, errors.New("empty timestamp")
	}
	if t, err := time.Parse(time.RFC3339Nano, s); err == nil {
		return t.UTC(), nil
	}
	t, err := time.Parse(time.RFC3339, s)
	if err != nil {
		return time.Time{}, err
	}
	return t.UTC(), nil
}

func validateDeliverParams(params IPCDeliverParams, defaultMessagesDir string, now time.Time) (validatedDeliver, error) {
	now = now.UTC()
	msgDir := strings.TrimSpace(params.MessagesDir)
	if msgDir == "" {
		msgDir = strings.TrimSpace(defaultMessagesDir)
	}
	if hasControlChar(msgDir) {
		return validatedDeliver{}, refusef(ReasonInvalidInput, "messagesDir must not contain control characters")
	}

	msgID := strings.TrimSpace(params.MsgID)
	if msgID == "" || !deliverSafeIDRegex.MatchString(msgID) || msgID != params.MsgID {
		return validatedDeliver{}, refusef(ReasonInvalidInput, "invalid msgId %q", params.MsgID)
	}
	kind := strings.ToLower(strings.TrimSpace(params.Kind))
	if !isDeliverKindValid(kind) {
		return validatedDeliver{}, refusef(ReasonInvalidInput, "invalid message kind %q; expected stop, pause, attention, or info", params.Kind)
	}
	targetType := strings.ToLower(strings.TrimSpace(params.TargetType))
	if !isDeliverTargetTypeValid(targetType) {
		return validatedDeliver{}, refusef(ReasonInvalidInput, "invalid targetType %q; expected agent, project, or ticket", params.TargetType)
	}
	if hasControlChar(params.TargetValue) || strings.TrimSpace(params.TargetValue) == "" {
		return validatedDeliver{}, refusef(ReasonInvalidInput, "targetValue must not be empty")
	}
	targetValue := strings.TrimSpace(params.TargetValue)
	if isDeliverBroadcastTarget(targetValue) {
		return validatedDeliver{}, refusef(ReasonInvalidInput, "broadcast target %q is not allowed", targetValue)
	}
	if hasControlChar(params.SenderID) || strings.TrimSpace(params.SenderID) == "" {
		return validatedDeliver{}, refusef(ReasonInvalidInput, "senderId must not be empty")
	}
	senderID := strings.TrimSpace(params.SenderID)
	if hasControlChar(params.SenderName) {
		return validatedDeliver{}, refusef(ReasonInvalidInput, "senderName must not contain control characters")
	}
	senderName := strings.TrimSpace(params.SenderName)
	senderLabel := senderID
	if senderName != "" && senderName != senderID {
		senderLabel = fmt.Sprintf("%s (%s)", senderName, senderID)
	}
	if params.Authority != deliverAuthorityAgent {
		return validatedDeliver{}, refusef(ReasonInvalidInput, "authority must be %q", deliverAuthorityAgent)
	}
	if strings.ContainsRune(params.Text, 0) || strings.TrimSpace(params.Text) == "" {
		return validatedDeliver{}, refusef(ReasonInvalidInput, "message text must not be empty")
	}
	if hasControlChar(params.Ticket) {
		return validatedDeliver{}, refusef(ReasonInvalidInput, "ticket must not contain control characters")
	}
	var cleanPaths []string
	for i, p := range params.Paths {
		if hasControlChar(p) {
			return validatedDeliver{}, refusef(ReasonInvalidInput, "paths[%d] must not contain control characters", i)
		}
		if tp := strings.TrimSpace(p); tp != "" {
			cleanPaths = append(cleanPaths, tp)
		}
	}

	at := now
	if strings.TrimSpace(params.At) != "" {
		parsedAt, err := parseDeliverTimestamp(params.At)
		if err != nil {
			return validatedDeliver{}, refusef(ReasonInvalidInput, "invalid at timestamp %q: %v", params.At, err)
		}
		at = parsedAt
	}

	var (
		expiresAt time.Time
		hasExpiry bool
		expired   bool
	)
	if strings.TrimSpace(params.ExpiresAt) != "" {
		parsedExp, err := parseDeliverTimestamp(params.ExpiresAt)
		if err != nil {
			return validatedDeliver{}, refusef(ReasonInvalidInput, "invalid expiresAt timestamp %q: %v", params.ExpiresAt, err)
		}
		if !parsedExp.After(at) {
			return validatedDeliver{}, refusef(ReasonInvalidInput, "expiresAt must be strictly after at")
		}
		expiresAt = parsedExp
		hasExpiry = true
	}

	if kind == deliverKindPause {
		if !hasExpiry {
			return validatedDeliver{}, refusef(ReasonInvalidInput, "pause message requires expiresAt")
		}
		if expiresAt.Sub(at) > deliverPauseMaxDuration {
			return validatedDeliver{}, refusef(ReasonInvalidInput, "pause expiresAt must not exceed 24 hours after at")
		}
		if !expiresAt.After(now) {
			return validatedDeliver{}, refusef(ReasonInvalidInput, "pause expiresAt must be in the future")
		}
	} else if hasExpiry && !expiresAt.After(now) {
		expired = true
	}

	return validatedDeliver{
		messagesDir: msgDir,
		msgID:       msgID,
		at:          at,
		kind:        kind,
		targetType:  targetType,
		targetValue: targetValue,
		senderID:    senderID,
		senderLabel: senderLabel,
		text:        params.Text,
		ticket:      strings.TrimSpace(params.Ticket),
		paths:       cleanPaths,
		expiresAt:   expiresAt,
		hasExpiry:   hasExpiry,
		expired:     expired,
	}, nil
}

func formatDeliverAckFilename(msgID, receiverID, state string) string {
	return fmt.Sprintf("%s_%s_%s.json", msgID, sanitizeAgentFileToken(receiverID), state)
}

func writeDeliverFileAtomicNoReplace(dst string, data []byte) error {
	var nonce [4]byte
	if _, err := rand.Read(nonce[:]); err != nil {
		return err
	}
	tmp := fmt.Sprintf("%s.tmp-%d-%s", dst, os.Getpid(), hex.EncodeToString(nonce[:]))
	f, err := os.OpenFile(tmp, os.O_WRONLY|os.O_CREATE|os.O_EXCL, 0o600)
	if err != nil {
		return err
	}
	cleanup := func() { _ = os.Remove(tmp) }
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

func readExistingAckVia(path string) string {
	raw, err := os.ReadFile(path)
	if err != nil {
		return ""
	}
	trimmed := bytes.TrimSpace(bytes.TrimPrefix(raw, []byte{0xEF, 0xBB, 0xBF}))
	if len(trimmed) == 0 {
		return ""
	}
	var ack deliverAckRecord
	if err := json.Unmarshal(trimmed, &ack); err != nil {
		return ""
	}
	return strings.TrimSpace(ack.Via)
}

// claimDeliveredAck atomically claims acks/<msgId>_<receiverKey>_delivered.json
// with "via": "session-host" via O_EXCL staging + fsx.RenameNoReplace.
// If a confirmed or delivered ack already exists, claimed is false and nothing
// is overwritten.
func claimDeliveredAck(messagesDir, msgID, receiverID, receiverName string, now time.Time) (ackPath string, claimed bool, existingVia string, err error) {
	if messagesDir == "" {
		return "", false, "", errors.New("messagesDir is required to claim delivery ack")
	}
	acksDir := filepath.Join(messagesDir, "acks")
	if info, serr := os.Stat(messagesDir); serr == nil && !info.IsDir() {
		return "", false, "", errors.New("configured messagesDir is not a directory")
	}
	if err = os.MkdirAll(acksDir, 0o700); err != nil {
		return "", false, "", err
	}
	confirmedPath := filepath.Join(acksDir, formatDeliverAckFilename(msgID, receiverID, deliverAckConfirmed))
	if info, serr := os.Stat(confirmedPath); serr == nil && !info.IsDir() {
		return confirmedPath, false, "", nil
	}

	ackPath = filepath.Join(acksDir, formatDeliverAckFilename(msgID, receiverID, deliverAckDelivered))
	name := strings.TrimSpace(receiverName)
	if name == "" {
		name = receiverID
	}
	rec := deliverAckRecord{
		Schema:       deliverSchema,
		MsgID:        msgID,
		ReceiverID:   receiverID,
		ReceiverName: name,
		State:        deliverAckDelivered,
		At:           now.UTC().Format(time.RFC3339Nano),
		Via:          DeliveryViaSessionHost,
	}
	data, merr := json.Marshal(rec)
	if merr != nil {
		return ackPath, false, "", merr
	}
	if werr := writeDeliverFileAtomicNoReplace(ackPath, data); werr != nil {
		if errors.Is(werr, fsx.ErrDestinationExists) {
			return ackPath, false, readExistingAckVia(ackPath), nil
		}
		return ackPath, false, "", werr
	}
	return ackPath, true, DeliveryViaSessionHost, nil
}

func ackExistsForReceiver(messagesDir, msgID, receiverID string) bool {
	if messagesDir == "" {
		return false
	}
	acksDir := filepath.Join(messagesDir, "acks")
	for _, state := range []string{deliverAckDelivered, deliverAckConfirmed} {
		p := filepath.Join(acksDir, formatDeliverAckFilename(msgID, receiverID, state))
		if info, err := os.Stat(p); err == nil && !info.IsDir() {
			return true
		}
	}
	return false
}

func (h *Host) matchTargetSessions(targetType, targetValue string) []matchedTargetSession {
	h.mu.Lock()
	list := make([]*ManagedSession, 0, len(h.sessions))
	for _, s := range h.sessions {
		list = append(list, s)
	}
	h.mu.Unlock()

	var matches []matchedTargetSession
	for _, s := range list {
		info := s.Info()
		if info.State.IsTerminal() {
			continue
		}
		providerID := s.ProviderSessionID()
		var (
			matched    bool
			receiverID string
		)
		switch targetType {
		case deliverTargetAgent:
			if info.AgentID == targetValue || info.ID == targetValue || (providerID != "" && providerID == targetValue) {
				matched = true
				receiverID = targetValue
			}
		case deliverTargetProject:
			if info.Project != "" && strings.EqualFold(info.Project, targetValue) {
				matched = true
				receiverID = info.AgentID
				if receiverID == "" {
					receiverID = info.ID
				}
			}
		case deliverTargetTicket:
			if info.Ticket != "" && strings.EqualFold(info.Ticket, targetValue) {
				matched = true
				receiverID = info.AgentID
				if receiverID == "" {
					receiverID = info.ID
				}
			}
		}
		if matched {
			matches = append(matches, matchedTargetSession{
				session:    s,
				info:       info,
				receiverID: receiverID,
			})
		}
	}
	sort.Slice(matches, func(i, j int) bool {
		if !matches[i].info.StartedAt.Equal(matches[j].info.StartedAt) {
			return matches[i].info.StartedAt.Before(matches[j].info.StartedAt)
		}
		return matches[i].info.ID < matches[j].info.ID
	})
	return matches
}

func formatAttributedDeliverBody(d validatedDeliver, extraSecrets ...string) string {
	var header strings.Builder
	fmt.Fprintf(&header, "[%s | msgId=%s | from=%s | authority=%s | non-authority notice", d.kind, d.msgID, d.senderLabel, deliverAuthorityAgent)
	if d.ticket != "" {
		fmt.Fprintf(&header, " | ticket=%s", d.ticket)
	}
	if len(d.paths) > 0 {
		fmt.Fprintf(&header, " | paths=%s", strings.Join(d.paths, ", "))
	}
	header.WriteString("]: ")
	header.WriteString(d.text)
	return RedactText(header.String(), extraSecrets...)
}

func (h *Host) handleDeliver(ctx context.Context, params IPCDeliverParams) (IPCDeliverResult, error) {
	return h.deliverMessage(ctx, params, false)
}

func (h *Host) deliverMessage(ctx context.Context, params IPCDeliverParams, fromWatcher bool) (IPCDeliverResult, error) {
	h.mu.Lock()
	defaultDir := h.watcherMessagesDir
	beforeInject := h.testBeforeInject
	h.mu.Unlock()

	now := time.Now().UTC()
	d, err := validateDeliverParams(params, defaultDir, now)
	if err != nil {
		return IPCDeliverResult{}, err
	}
	res := IPCDeliverResult{
		MsgID:       d.msgID,
		Outcomes:    []IPCDeliverOutcome{},
		HostRunning: true,
	}
	if d.expired {
		return res, nil
	}

	matches := h.matchTargetSessions(d.targetType, d.targetValue)
	res.Matched = len(matches)
	if len(matches) == 0 {
		return res, nil
	}
	if d.messagesDir == "" {
		return IPCDeliverResult{}, refusef(ReasonInvalidInput, "messagesDir is required when matching sessions exist")
	}

	for _, m := range matches {
		outcome, delivered := h.deliverToOneSession(ctx, d, m, now, beforeInject, fromWatcher)
		if delivered {
			res.Delivered++
		}
		res.Outcomes = append(res.Outcomes, outcome)
	}
	return res, nil
}

func (h *Host) deliverToOneSession(ctx context.Context, d validatedDeliver, m matchedTargetSession, now time.Time, beforeInject func(string), fromWatcher bool) (outcome IPCDeliverOutcome, counted bool) {
	key := deliverCacheKey(d.msgID, m.info.ID)
	var entry *deliverInflightEntry
	for {
		h.mu.Lock()
		if inflight, ok := h.deliverInflight[key]; ok {
			h.mu.Unlock()
			select {
			case <-inflight.done:
			case <-ctx.Done():
				return IPCDeliverOutcome{
					SessionID:  m.info.ID,
					ReceiverID: m.receiverID,
					Status:     DeliverStatusFailed,
					Error:      RedactText(ctx.Err().Error()),
				}, false
			}
			continue
		}
		if rec, ok := h.recentDeliveries[key]; ok && rec.outcome.Status == DeliverStatusDelivered {
			if !fromWatcher && rec.byWatch {
				rec.byWatch = false
				h.recentDeliveries[key] = rec
				h.mu.Unlock()
				return rec.outcome, true
			}
			copied := rec.outcome
			copied.Status = DeliverStatusAlreadyDelivered
			h.mu.Unlock()
			return copied, false
		}
		entry = &deliverInflightEntry{done: make(chan struct{})}
		if h.deliverInflight == nil {
			h.deliverInflight = make(map[string]*deliverInflightEntry)
		}
		h.deliverInflight[key] = entry
		h.mu.Unlock()
		break
	}

	defer func() {
		h.mu.Lock()
		delete(h.deliverInflight, key)
		if outcome.Status == DeliverStatusDelivered {
			h.recordRecentDeliveryLocked(key, outcome, fromWatcher)
		}
		close(entry.done)
		h.mu.Unlock()
	}()

	outcome = IPCDeliverOutcome{
		SessionID:  m.info.ID,
		ReceiverID: m.receiverID,
	}
	ackPath, claimed, existingVia, cerr := claimDeliveredAck(d.messagesDir, d.msgID, m.receiverID, m.receiverID, now)
	if cerr != nil {
		outcome.Status = DeliverStatusFailed
		outcome.Error = RedactText(cerr.Error())
		return outcome, false
	}
	outcome.AckPath = ackPath
	if !claimed {
		outcome.Status = DeliverStatusAlreadyDelivered
		outcome.Via = existingVia
		return outcome, false
	}

	rollbackAck := func() {
		_ = os.Remove(ackPath)
	}

	if beforeInject != nil {
		beforeInject(m.info.ID)
	}

	outcome.Via = DeliveryViaSessionHost
	switch d.kind {
	case deliverKindInfo, deliverKindAttention:
		body := formatAttributedDeliverBody(d, m.session.extraSecrets...)
		rec, serr := m.session.SendMessage(ctx, d.senderID, SenderRoleAgent, body)
		if serr != nil {
			rollbackAck()
			outcome.Status = DeliverStatusFailed
			outcome.Via = ""
			outcome.AckPath = ""
			outcome.Error = RedactText(serr.Error(), m.session.extraSecrets...)
		} else {
			outcome.Status = DeliverStatusDelivered
			outcome.DeliveryMode = rec.DeliveryMode
			counted = true
		}

	case deliverKindStop:
		m.session.ClearPause()
		cur := m.session.Info()
		if cur.State.IsTerminal() {
			rollbackAck()
			outcome.Status = DeliverStatusFailed
			outcome.Via = ""
			outcome.AckPath = ""
			outcome.Error = "session has already ended"
			break
		}
		if cur.State == StateWorking {
			if supported, ierr := m.session.Interrupt(ctx); ierr != nil {
				if m.session.Info().State.IsTerminal() {
					rollbackAck()
					outcome.Status = DeliverStatusFailed
					outcome.Via = ""
					outcome.AckPath = ""
					outcome.Error = RedactText(ierr.Error(), m.session.extraSecrets...)
					break
				}
			} else {
				outcome.Interrupted = supported
			}
		}
		body := formatAttributedDeliverBody(d, m.session.extraSecrets...)
		rec, serr := m.session.SendMessage(ctx, d.senderID, SenderRoleAgent, body)
		if serr != nil {
			rollbackAck()
			outcome.Status = DeliverStatusFailed
			outcome.Via = ""
			outcome.AckPath = ""
			outcome.Error = RedactText(serr.Error(), m.session.extraSecrets...)
		} else {
			outcome.Status = DeliverStatusDelivered
			outcome.DeliveryMode = rec.DeliveryMode
			counted = true
		}

	case deliverKindPause:
		cur := m.session.Info()
		if cur.State.IsTerminal() {
			rollbackAck()
			outcome.Status = DeliverStatusFailed
			outcome.Via = ""
			outcome.AckPath = ""
			outcome.Error = "session has already ended"
			break
		}
		if cur.State == StateWorking {
			if supported, ierr := m.session.Interrupt(ctx); ierr != nil {
				if m.session.Info().State.IsTerminal() {
					rollbackAck()
					outcome.Status = DeliverStatusFailed
					outcome.Via = ""
					outcome.AckPath = ""
					outcome.Error = RedactText(ierr.Error(), m.session.extraSecrets...)
					break
				}
			} else {
				outcome.Interrupted = supported
			}
		}
		effectiveUntil, perr := m.session.ApplyPause(d.msgID, d.senderID, d.senderLabel, d.expiresAt, d.text)
		if perr != nil {
			rollbackAck()
			outcome.Status = DeliverStatusFailed
			outcome.Via = ""
			outcome.AckPath = ""
			outcome.Error = RedactText(perr.Error(), m.session.extraSecrets...)
		} else {
			outcome.Status = DeliverStatusDelivered
			outcome.DeliveryMode = DeliveryPaused
			outcome.Paused = true
			outcome.PausedUntil = effectiveUntil.Format(time.RFC3339Nano)
			counted = true
		}
	}

	return outcome, counted
}

// isWatcherRunning reports whether the background store watcher goroutine is active.
func (h *Host) isWatcherRunning() bool {
	h.mu.Lock()
	defer h.mu.Unlock()
	return h.watcherRunning
}

func (h *Host) ensureWatcherStartedLocked() {
	if h.watcherRunning || h.shuttingDown || h.runCtx == nil {
		return
	}
	if h.watcherMessagesDir == "" || h.activeCountLocked() == 0 {
		return
	}
	h.watcherRunning = true
	ctx := h.runCtx
	h.watcherWG.Add(1)
	go func() {
		defer h.watcherWG.Done()
		h.runMessageWatcher(ctx)
	}()
}

type activeWatcherKeys struct {
	agents   map[string]struct{}
	projects map[string]struct{}
	tickets  map[string]struct{}
}

func (h *Host) snapshotActiveWatcherKeys() (keys activeWatcherKeys, messagesDir string, activeCount int) {
	h.mu.Lock()
	messagesDir = h.watcherMessagesDir
	list := make([]*ManagedSession, 0, len(h.sessions))
	for _, s := range h.sessions {
		list = append(list, s)
	}
	h.mu.Unlock()

	keys.agents = make(map[string]struct{})
	keys.projects = make(map[string]struct{})
	keys.tickets = make(map[string]struct{})
	for _, s := range list {
		info := s.Info()
		if info.State.IsTerminal() {
			continue
		}
		activeCount++
		if info.AgentID != "" {
			keys.agents[sanitizeAgentFileToken(info.AgentID)] = struct{}{}
		}
		if info.ID != "" {
			keys.agents[sanitizeAgentFileToken(info.ID)] = struct{}{}
		}
		if pid := s.ProviderSessionID(); pid != "" {
			keys.agents[sanitizeAgentFileToken(pid)] = struct{}{}
		}
		if info.Project != "" {
			keys.projects[strings.ToLower(sanitizeAgentFileToken(info.Project))] = struct{}{}
		}
		if info.Ticket != "" {
			keys.tickets[strings.ToLower(sanitizeAgentFileToken(info.Ticket))] = struct{}{}
		}
	}
	return keys, messagesDir, activeCount
}

func (k activeWatcherKeys) matchesFilename(targetType, targetKey string) bool {
	switch targetType {
	case deliverTargetAgent:
		_, ok := k.agents[targetKey]
		return ok
	case deliverTargetProject:
		_, ok := k.projects[strings.ToLower(targetKey)]
		return ok
	case deliverTargetTicket:
		_, ok := k.tickets[strings.ToLower(targetKey)]
		return ok
	default:
		return false
	}
}

func (h *Host) runMessageWatcher(ctx context.Context) {
	poll := h.opts.WatcherPollInterval
	if poll <= 0 {
		poll = defaultWatcherPollInterval
	}
	ticker := time.NewTicker(poll)
	defer ticker.Stop()

	handled := make(map[string]struct{})
	defer func() {
		h.mu.Lock()
		h.watcherRunning = false
		h.mu.Unlock()
	}()

	for {
		keys, messagesDir, activeCount := h.snapshotActiveWatcherKeys()
		if activeCount == 0 || messagesDir == "" {
			h.mu.Lock()
			if h.shuttingDown || h.activeCountLocked() == 0 || h.watcherMessagesDir == "" {
				h.watcherRunning = false
				h.mu.Unlock()
				return
			}
			h.mu.Unlock()
			continue
		}
		h.pollMessagesOnce(ctx, messagesDir, keys, handled)

		select {
		case <-ctx.Done():
			return
		case <-ticker.C:
		}
	}
}

func (h *Host) pollMessagesOnce(ctx context.Context, messagesDir string, keys activeWatcherKeys, handled map[string]struct{}) {
	dir := filepath.Join(messagesDir, "messages")
	entries, err := os.ReadDir(dir)
	if err != nil {
		return
	}

	re := deliverMsgFileRegex.Get()
	present := make(map[string]struct{}, len(entries))
	for _, entry := range entries {
		if entry.IsDir() {
			continue
		}
		name := entry.Name()
		if strings.Contains(name, ".tmp-") {
			continue
		}
		present[name] = struct{}{}
		if _, done := handled[name]; done {
			continue
		}
		m := re.FindStringSubmatch(name)
		if m == nil {
			continue
		}
		targetType, targetKey := m[3], m[4]
		if !keys.matchesFilename(targetType, targetKey) {
			continue
		}

		raw, rerr := os.ReadFile(filepath.Join(dir, name))
		if rerr != nil {
			continue
		}
		trimmed := bytes.TrimSpace(bytes.TrimPrefix(raw, []byte{0xEF, 0xBB, 0xBF}))
		if len(trimmed) == 0 {
			continue
		}
		var mf deliverMessageFile
		if uerr := json.Unmarshal(trimmed, &mf); uerr != nil {
			continue
		}
		if mf.Schema != deliverSchema || mf.ID != m[5] || mf.Kind != m[2] || mf.Target.Type != targetType {
			continue
		}
		if sanitizeAgentFileToken(mf.Target.Value) != targetKey {
			continue
		}

		matches := h.matchTargetSessions(mf.Target.Type, mf.Target.Value)
		if len(matches) == 0 {
			continue
		}
		allAcked := true
		for _, match := range matches {
			if !ackExistsForReceiver(messagesDir, mf.ID, match.receiverID) {
				allAcked = false
				break
			}
		}
		if allAcked {
			handled[name] = struct{}{}
			continue
		}

		params := IPCDeliverParams{
			MessagesDir: messagesDir,
			MsgID:       mf.ID,
			At:          mf.At,
			Kind:        mf.Kind,
			TargetType:  mf.Target.Type,
			TargetValue: mf.Target.Value,
			SenderID:    mf.Sender.ID,
			SenderName:  mf.Sender.Name,
			SenderProg:  mf.Sender.Program,
			SenderProj:  mf.Sender.Project,
			SenderTkt:   mf.Sender.Ticket,
			Authority:   mf.Authority,
			Text:        mf.Text,
			Ticket:      mf.Ticket,
			Paths:       mf.Paths,
			ExpiresAt:   mf.ExpiresAt,
		}
		res, derr := h.deliverMessage(ctx, params, true)
		if derr != nil {
			handled[name] = struct{}{}
			continue
		}
		failedAny := false
		for _, o := range res.Outcomes {
			if o.Status == DeliverStatusFailed {
				failedAny = true
				break
			}
		}
		if !failedAny {
			handled[name] = struct{}{}
		}
	}

	for name := range handled {
		if _, ok := present[name]; !ok {
			delete(handled, name)
		}
	}
}
