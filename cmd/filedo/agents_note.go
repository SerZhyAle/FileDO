//go:build windows

package main

import (
	"bytes"
	"encoding/json"
	"errors"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"sync/atomic"
	"time"

	"filedo/statedir"
)

// agentMessagesNote is the compact, text-free waiting-message hint attached to
// MCP tool JSON answers when eligible coordination messages wait for the caller.
type agentMessagesNote struct {
	Waiting  int    `json:"waiting"`
	TopKind  string `json:"topKind"`
	Sender   string `json:"sender"`
	ReadWith string `json:"readWith"`
}

type agentNoteCandidate struct {
	msg    agentMessage
	atTime time.Time
}

// mcpAgentsNoteTracker caches validated configuration and resolved caller
// identity per MCP server session and tracks already-noted non-urgent message
// IDs. Its zero value is ready to use.
type mcpAgentsNoteTracker struct {
	mu sync.Mutex

	cfgLoaded  bool
	cfgValid   bool
	cfgPath    string
	cfgExists  bool
	cfgSize    int64
	cfgModTime int64
	cfg        agentsConfig

	identLoaded        bool
	identClientName    string
	identClientVersion string
	identIDEnvKey      string
	identProjectEnv    string
	identTicketEnv     string
	ident              agentIdentity

	notedIDs map[string]struct{}

	// Optional test seams (nil in production).
	nowFn       func() time.Time
	ancestorsFn func() ([]agentAncestorProcess, error)
	getenvFn    func(string) string

	configParseCount     int
	identityResolveCount int
	jsonOpenCount        atomic.Int64
}

func identityEnvKeys(cfg agentsConfig) (idEnvKey, projectEnv, ticketEnv string) {
	return strings.Join(cfg.IDEnv, "\x00"), cfg.ProjectEnv, cfg.TicketEnv
}

func (t *mcpAgentsNoteTracker) loadConfigCached() (agentsConfig, bool) {
	path, err := cliSettingsPath()
	if err != nil {
		return agentsConfig{}, false
	}
	info, statErr := os.Stat(path)
	if errors.Is(statErr, os.ErrNotExist) {
		t.mu.Lock()
		defer t.mu.Unlock()
		if t.cfgLoaded && t.cfgPath == path && !t.cfgExists {
			return t.cfg, t.cfgValid
		}
		cfg := defaultAgentsConfig(path)
		idEnvKey, projEnv, ticketEnv := identityEnvKeys(cfg)
		if t.identLoaded && (t.identIDEnvKey != idEnvKey || t.identProjectEnv != projEnv || t.identTicketEnv != ticketEnv) {
			t.identLoaded = false
		}
		t.cfg = cfg
		t.cfgLoaded = true
		t.cfgValid = true
		t.cfgPath = path
		t.cfgExists = false
		t.cfgSize = 0
		t.cfgModTime = 0
		return cfg, true
	}
	if statErr != nil {
		return agentsConfig{}, false
	}

	size := info.Size()
	modTime := info.ModTime().UnixNano()
	t.mu.Lock()
	if t.cfgLoaded && t.cfgPath == path && t.cfgExists && t.cfgSize == size && t.cfgModTime == modTime {
		cfg, valid := t.cfg, t.cfgValid
		t.mu.Unlock()
		return cfg, valid
	}
	t.mu.Unlock()

	data, rerr := statedir.ReadFile(path)
	var cfg agentsConfig
	var perr error
	if rerr == nil {
		cfg, perr = parseAgentsConfig(data, path)
	}

	t.mu.Lock()
	defer t.mu.Unlock()
	t.configParseCount++
	t.cfgLoaded = true
	t.cfgPath = path
	t.cfgExists = true
	t.cfgSize = size
	t.cfgModTime = modTime
	if rerr != nil || perr != nil {
		t.cfg = agentsConfig{}
		t.cfgValid = false
		return agentsConfig{}, false
	}
	idEnvKey, projEnv, ticketEnv := identityEnvKeys(cfg)
	if t.identLoaded && (t.identIDEnvKey != idEnvKey || t.identProjectEnv != projEnv || t.identTicketEnv != ticketEnv) {
		t.identLoaded = false
	}
	t.cfg = cfg
	t.cfgValid = true
	return cfg, true
}

func (t *mcpAgentsNoteTracker) resolveIdentityCached(cfg agentsConfig, ci *agentMCPClientInfo) agentIdentity {
	var clientName, clientVersion string
	if ci != nil {
		clientName = cleanIdentityToken(ci.Name)
		clientVersion = cleanIdentityToken(ci.Version)
	}
	idEnvKey, projEnv, ticketEnv := identityEnvKeys(cfg)

	t.mu.Lock()
	if t.identLoaded &&
		t.identClientName == clientName &&
		t.identClientVersion == clientVersion &&
		t.identIDEnvKey == idEnvKey &&
		t.identProjectEnv == projEnv &&
		t.identTicketEnv == ticketEnv {
		ident := t.ident
		t.mu.Unlock()
		return ident
	}
	ancestorsFn := t.ancestorsFn
	getenvFn := t.getenvFn
	t.mu.Unlock()

	ident := resolveCallerIdentity(cfg, agentIdentityOptions{
		ClientInfo: ci,
		Getenv:     getenvFn,
		Ancestors:  ancestorsFn,
	})

	t.mu.Lock()
	t.identityResolveCount++
	t.identLoaded = true
	t.identClientName = clientName
	t.identClientVersion = clientVersion
	t.identIDEnvKey = idEnvKey
	t.identProjectEnv = projEnv
	t.identTicketEnv = ticketEnv
	t.ident = ident
	t.mu.Unlock()
	return ident
}

func (t *mcpAgentsNoteTracker) markNoted(ids []string) {
	if len(ids) == 0 {
		return
	}
	t.mu.Lock()
	defer t.mu.Unlock()
	if t.notedIDs == nil {
		t.notedIDs = make(map[string]struct{}, len(ids))
	}
	for _, id := range ids {
		if id != "" {
			t.notedIDs[id] = struct{}{}
		}
	}
}

func isNonUrgentAgentMessageKind(kind string) bool {
	return kind == agentMsgKindAttention || kind == agentMsgKindInfo
}

func agentMessageKindPriority(kind string) int {
	switch kind {
	case agentMsgKindStop:
		return 4
	case agentMsgKindPause:
		return 3
	case agentMsgKindAttention:
		return 2
	case agentMsgKindInfo:
		return 1
	default:
		return 0
	}
}

func isHigherPriorityAgentMessage(a, b agentNoteCandidate) bool {
	pa := agentMessageKindPriority(a.msg.Kind)
	pb := agentMessageKindPriority(b.msg.Kind)
	if pa != pb {
		return pa > pb
	}
	if !a.atTime.Equal(b.atTime) {
		return a.atTime.After(b.atTime)
	}
	return a.msg.ID < b.msg.ID
}

func agentNoteSender(s agentMessageSender) string {
	if name := strings.TrimSpace(s.Name); name != "" {
		return name
	}
	return strings.TrimSpace(s.ID)
}

func isDeliveredViaSessionHost(ackPath string) bool {
	info, err := os.Stat(ackPath)
	if err != nil || info.IsDir() {
		return false
	}
	raw, err := os.ReadFile(ackPath)
	if err != nil {
		return false
	}
	trimmed := bytes.TrimSpace(bytes.TrimPrefix(raw, []byte{0xEF, 0xBB, 0xBF}))
	if len(trimmed) == 0 {
		return false
	}
	var ack agentAckRecord
	if err := json.Unmarshal(trimmed, &ack); err != nil {
		return false
	}
	return strings.TrimSpace(ack.Via) == agentAckViaSessionHost
}

func (t *mcpAgentsNoteTracker) checkAndMark(ci *agentMCPClientInfo) *agentMessagesNote {
	cfg, ok := t.loadConfigCached()
	if !ok || !cfg.HasMessagesConfig() {
		return nil
	}
	caller := t.resolveIdentityCached(cfg, ci)

	t.mu.Lock()
	nowFn := t.nowFn
	var notedSnapshot map[string]struct{}
	if len(t.notedIDs) > 0 {
		notedSnapshot = make(map[string]struct{}, len(t.notedIDs))
		for id := range t.notedIDs {
			notedSnapshot[id] = struct{}{}
		}
	}
	t.mu.Unlock()
	if nowFn == nil {
		nowFn = time.Now
	}

	messagesDir := filepath.Join(cfg.MessagesDir, "messages")
	entries, err := os.ReadDir(messagesDir)
	if err != nil || len(entries) == 0 {
		return nil
	}

	acksDir := filepath.Join(cfg.MessagesDir, "acks")
	callerID := strings.TrimSpace(caller.ID)
	callerProject := strings.TrimSpace(caller.Project)
	callerTicket := strings.TrimSpace(caller.Ticket)
	callerAgentKey := sanitizeAgentFileToken(callerID)
	callerProjectKey := sanitizeAgentFileToken(callerProject)
	callerTicketKey := sanitizeAgentFileToken(callerTicket)
	re := agentMessageFileRegex.Get()
	now := nowFn().UTC()

	var candidates []agentNoteCandidate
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
		kind := m[2]
		targetType := m[3]
		targetKey := m[4]
		msgID := m[5]

		var match bool
		switch targetType {
		case agentTargetAgent:
			match = callerID != "" && targetKey == callerAgentKey
		case agentTargetProject:
			match = callerProject != "" && strings.EqualFold(targetKey, callerProjectKey)
		case agentTargetTicket:
			match = callerTicket != "" && strings.EqualFold(targetKey, callerTicketKey)
		}
		if !match {
			continue
		}

		if isNonUrgentAgentMessageKind(kind) && notedSnapshot != nil {
			if _, seen := notedSnapshot[msgID]; seen {
				continue
			}
		}

		if callerID != "" {
			ackPath := filepath.Join(acksDir, buildAgentAckFilename(msgID, callerID, agentAckConfirmed))
			if info, serr := os.Stat(ackPath); serr == nil && !info.IsDir() {
				continue
			}
			deliveredPath := filepath.Join(acksDir, buildAgentAckFilename(msgID, callerID, agentAckDelivered))
			if isDeliveredViaSessionHost(deliveredPath) {
				continue
			}
		}

		t.jsonOpenCount.Add(1)
		raw, rerr := os.ReadFile(filepath.Join(messagesDir, name))
		if rerr != nil {
			continue
		}
		trimmed := bytes.TrimSpace(bytes.TrimPrefix(raw, []byte{0xEF, 0xBB, 0xBF}))
		if len(trimmed) == 0 {
			continue
		}
		var msg agentMessage
		if uerr := json.Unmarshal(trimmed, &msg); uerr != nil {
			continue
		}
		if verr := validateAgentMessage(msg, name); verr != nil {
			continue
		}
		if msg.ExpiresAt != "" {
			exp, perr := parseActivityTimestamp(msg.ExpiresAt)
			if perr != nil || !exp.After(now) {
				continue
			}
		}
		if !messageMatchesCaller(msg, caller) {
			continue
		}
		atTime, perr := parseActivityTimestamp(msg.At)
		if perr != nil {
			continue
		}
		candidates = append(candidates, agentNoteCandidate{msg: msg, atTime: atTime})
	}

	if len(candidates) == 0 {
		return nil
	}

	t.mu.Lock()
	defer t.mu.Unlock()
	eligible := candidates[:0]
	for _, c := range candidates {
		if isNonUrgentAgentMessageKind(c.msg.Kind) {
			if _, seen := t.notedIDs[c.msg.ID]; seen {
				continue
			}
		}
		eligible = append(eligible, c)
	}
	if len(eligible) == 0 {
		return nil
	}

	top := eligible[0]
	for i := 1; i < len(eligible); i++ {
		if isHigherPriorityAgentMessage(eligible[i], top) {
			top = eligible[i]
		}
	}
	for _, c := range eligible {
		if isNonUrgentAgentMessageKind(c.msg.Kind) {
			if t.notedIDs == nil {
				t.notedIDs = make(map[string]struct{})
			}
			t.notedIDs[c.msg.ID] = struct{}{}
		}
	}

	return &agentMessagesNote{
		Waiting:  len(eligible),
		TopKind:  top.msg.Kind,
		Sender:   agentNoteSender(top.msg.Sender),
		ReadWith: mcpAgentsToolName,
	}
}

func mcpAgentsAction(arguments map[string]json.RawMessage) string {
	raw, ok := arguments["action"]
	if !ok {
		return ""
	}
	var action string
	if json.Unmarshal(raw, &action) != nil {
		return ""
	}
	return strings.ToLower(strings.TrimSpace(action))
}

func (s *mcpServer) recordNotedFromAgentsRead(scBytes []byte) {
	var env struct {
		Data struct {
			Messages []struct {
				ID   string `json:"id"`
				Kind string `json:"kind"`
			} `json:"messages"`
		} `json:"data"`
	}
	if json.Unmarshal(scBytes, &env) != nil {
		return
	}
	var ids []string
	for _, m := range env.Data.Messages {
		if isNonUrgentAgentMessageKind(m.Kind) && m.ID != "" {
			ids = append(ids, m.ID)
		}
	}
	if len(ids) > 0 {
		s.agentNotes.markNoted(ids)
	}
}

func mcpMarshalCompactJSON(v interface{}) ([]byte, bool) {
	var b bytes.Buffer
	enc := json.NewEncoder(&b)
	enc.SetEscapeHTML(false)
	if err := enc.Encode(v); err != nil {
		return nil, false
	}
	return bytes.TrimSpace(b.Bytes()), true
}

func (s *mcpServer) attachAgentMessagesNote(call *mcpCall, toolName string, arguments map[string]json.RawMessage, result map[string]interface{}, wantAnswerOnce bool) {
	if result == nil || (call != nil && call.isCancelled()) {
		return
	}
	rawSC, ok := result["structuredContent"]
	if !ok || rawSC == nil {
		return
	}
	var scBytes []byte
	switch v := rawSC.(type) {
	case json.RawMessage:
		scBytes = v
	case []byte:
		scBytes = v
	default:
		var merr error
		scBytes, merr = json.Marshal(v)
		if merr != nil {
			return
		}
	}
	scBytes = bytes.TrimSpace(scBytes)
	if len(scBytes) == 0 || scBytes[0] != '{' {
		return
	}

	if toolName == mcpAgentsToolName && mcpAgentsAction(arguments) == "read" {
		s.recordNotedFromAgentsRead(scBytes)
		return
	}

	var ci *agentMCPClientInfo
	if call != nil {
		ci = call.clientInfo
	}
	if ci == nil {
		ci = s.getClientInfo()
	}
	note := s.agentNotes.checkAndMark(ci)
	if note == nil {
		return
	}

	var obj map[string]json.RawMessage
	if json.Unmarshal(scBytes, &obj) != nil {
		return
	}
	noteBytes, ok := mcpMarshalCompactJSON(note)
	if !ok {
		return
	}
	obj["agentMessages"] = json.RawMessage(noteBytes)
	updated, ok := mcpMarshalCompactJSON(obj)
	if !ok {
		return
	}
	result["structuredContent"] = json.RawMessage(updated)
	if !wantAnswerOnce || result["isError"] != false {
		result["content"] = mcpText(string(updated))
	}
}
