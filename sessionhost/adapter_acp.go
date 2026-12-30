package sessionhost

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"strings"
	"sync"
)

// acpAdapter speaks Agent Client Protocol JSON-RPC over stdio (shared by
// agy acp and vibe-acp). It tracks both in-flight session/prompt RPCs and
// active tool_call/tool_call_update items so a response-slot handoff (where
// an earlier prompt returns end_turn while its tool call continues under a
// newer prompt) never reports waiting_input prematurely.
type acpAdapter struct {
	writeMu sync.Mutex

	mu              sync.Mutex
	transport       StdioTransport
	cfg             AdapterStartConfig
	state           State
	acpSessionID    string
	rpcSeq          int64
	pending         map[int64]chan jsonRPCResponse
	inFlightPrompts map[int64]struct{}
	activeToolCalls map[string]struct{}
	stateWaiters    []chan struct{}
	readersDone     chan struct{}
	closed          bool
}

func newACPAdapter() *acpAdapter {
	return &acpAdapter{
		state:           StateWaitingInput,
		pending:         map[int64]chan jsonRPCResponse{},
		inFlightPrompts: map[int64]struct{}{},
		activeToolCalls: map[string]struct{}{},
	}
}

func (a *acpAdapter) Protocol() Protocol {
	return ProtocolACPStdio
}

func (a *acpAdapter) Start(ctx context.Context, transport StdioTransport, cfg AdapterStartConfig) error {
	if transport == nil {
		return errors.New("transport must not be nil")
	}

	a.mu.Lock()
	a.transport = transport
	a.cfg = cfg
	a.state = StateWaitingInput
	a.readersDone = startReaderPair(transport.Stdout(), transport.Stderr(), a.handleStdoutLine, func(line string) {
		emitOutput(cfg.OnOutput, "stderr", line)
	})
	a.mu.Unlock()

	initCtx, cancel := context.WithTimeout(ctx, cfg.initTimeout())
	defer cancel()

	initParams := map[string]any{
		"protocolVersion":    1,
		"clientCapabilities": map[string]any{},
		"clientInfo": map[string]any{
			"name":    "filedo-session-host",
			"version": "1.0",
		},
	}
	if _, err := a.callRPC(initCtx, "initialize", initParams); err != nil {
		return fmt.Errorf("acp initialize: %w", err)
	}

	newResp, err := a.callRPC(initCtx, "session/new", map[string]any{
		"cwd":        cfg.Cwd,
		"mcpServers": []any{},
	})
	if err != nil {
		return fmt.Errorf("acp session/new: %w", err)
	}
	sid, hasModelOption := parseACPSessionNew(newResp.Result)
	if sid == "" {
		return errors.New("acp session/new returned no sessionId")
	}

	if cfg.Model != "" && hasModelOption {
		if _, err := a.callRPC(initCtx, "session/set_config_option", map[string]any{
			"sessionId": sid,
			"configId":  "model",
			"value":     cfg.Model,
		}); err != nil {
			return fmt.Errorf("acp session/set_config_option model: %w", err)
		}
	}

	a.mu.Lock()
	a.acpSessionID = sid
	a.state = StateWaitingInput
	a.mu.Unlock()

	emitProviderID(cfg.OnProviderID, sid)
	emitState(cfg.OnStateChange, StateWaitingInput)

	if cfg.Prompt != "" {
		sender, role := cfg.startSender()
		if _, err := a.SendMessage(ctx, sender, role, cfg.Prompt); err != nil {
			return err
		}
	}
	return nil
}

func (a *acpAdapter) handleStdoutLine(line string) {
	a.mu.Lock()
	onOutput := a.cfg.OnOutput
	onState := a.cfg.OnStateChange
	a.mu.Unlock()

	emitOutput(onOutput, "stdout", line)

	var msg struct {
		ID     json.RawMessage `json:"id"`
		Method string          `json:"method"`
		Result json.RawMessage `json:"result"`
		Error  *jsonRPCError   `json:"error"`
		Params json.RawMessage `json:"params"`
	}
	if err := json.Unmarshal([]byte(line), &msg); err != nil {
		return
	}

	if id, ok := parseJSONRPCID(msg.ID); ok && (len(msg.Result) > 0 || msg.Error != nil) {
		var handshakeCh chan jsonRPCResponse
		var changed bool
		var nextState State
		var waiters []chan struct{}

		a.mu.Lock()
		if ch, found := a.pending[id]; found {
			delete(a.pending, id)
			handshakeCh = ch
		} else if _, inFlight := a.inFlightPrompts[id]; inFlight {
			delete(a.inFlightPrompts, id)
			if len(a.inFlightPrompts) == 0 && acpStopReason(msg.Result) == "cancelled" {
				clear(a.activeToolCalls)
			}
			changed, nextState, waiters = a.recomputeStateLocked()
		}
		a.mu.Unlock()

		if handshakeCh != nil {
			handshakeCh <- jsonRPCResponse{Result: msg.Result, Err: msg.Error}
			return
		}
		for _, w := range waiters {
			close(w)
		}
		if changed {
			emitState(onState, nextState)
		}
		return
	}

	if msg.Method != "session/update" || len(msg.Params) == 0 {
		return
	}
	kind, callID, status := parseACPUpdate(msg.Params)
	if kind != "tool_call" && kind != "tool_call_update" {
		return
	}
	if callID == "" {
		callID = "_active"
	}

	a.mu.Lock()
	if isACPTerminalToolStatus(status) {
		delete(a.activeToolCalls, callID)
	} else {
		a.activeToolCalls[callID] = struct{}{}
	}
	changed, nextState, waiters := a.recomputeStateLocked()
	a.mu.Unlock()

	for _, w := range waiters {
		close(w)
	}
	if changed {
		emitState(onState, nextState)
	}
}

func (a *acpAdapter) SendMessage(ctx context.Context, sender string, senderRole SenderRole, text string) (DeliveryMode, error) {
	if err := ctx.Err(); err != nil {
		return "", err
	}
	attr, formatted, err := ValidateAndFormatMessage(sender, senderRole, text)
	if err != nil {
		return "", err
	}

	a.mu.Lock()
	transport := a.transport
	sid := a.acpSessionID
	if transport == nil || a.closed {
		a.mu.Unlock()
		return "", errors.New("acp adapter is not running")
	}
	if sid == "" {
		a.mu.Unlock()
		return "", errors.New("acp adapter has no active session")
	}
	a.rpcSeq++
	id := a.rpcSeq
	a.inFlightPrompts[id] = struct{}{}
	changed, nextState, waiters := a.recomputeStateLocked()
	onState := a.cfg.OnStateChange
	onSent := a.cfg.OnMessageSent
	a.mu.Unlock()

	for _, w := range waiters {
		close(w)
	}
	if changed {
		emitState(onState, nextState)
	}

	payload := map[string]any{
		"jsonrpc": "2.0",
		"id":      id,
		"method":  "session/prompt",
		"params": map[string]any{
			"sessionId": sid,
			"prompt": []map[string]any{
				{"type": "text", "text": formatted},
			},
		},
	}
	// Send session/prompt asynchronously so concurrent mid-turn prompts and
	// session/cancel notifications can be transmitted while the turn runs.
	if err := writeJSONLineLocked(&a.writeMu, transport.Stdin(), payload); err != nil {
		a.mu.Lock()
		delete(a.inFlightPrompts, id)
		revChanged, revState, revWaiters := a.recomputeStateLocked()
		a.mu.Unlock()
		for _, w := range revWaiters {
			close(w)
		}
		if revChanged {
			emitState(onState, revState)
		}
		return "", fmt.Errorf("write acp session/prompt: %w", err)
	}

	emitMessageSent(onSent, attr, DeliveryImmediate)
	return DeliveryImmediate, nil
}

func (a *acpAdapter) Interrupt(ctx context.Context) (bool, error) {
	a.mu.Lock()
	transport := a.transport
	sid := a.acpSessionID
	if transport == nil || a.closed {
		a.mu.Unlock()
		return true, errors.New("acp adapter is not running")
	}
	if a.state == StateWaitingInput {
		a.mu.Unlock()
		return true, nil
	}
	waitCh := make(chan struct{})
	a.stateWaiters = append(a.stateWaiters, waitCh)
	a.mu.Unlock()

	if err := writeJSONLineLocked(&a.writeMu, transport.Stdin(), map[string]any{
		"jsonrpc": "2.0",
		"method":  "session/cancel",
		"params": map[string]any{
			"sessionId": sid,
		},
	}); err != nil {
		return true, fmt.Errorf("write acp session/cancel: %w", err)
	}

	for {
		a.mu.Lock()
		if a.state == StateWaitingInput {
			a.mu.Unlock()
			return true, nil
		}
		waitCh = make(chan struct{})
		a.stateWaiters = append(a.stateWaiters, waitCh)
		a.mu.Unlock()

		select {
		case <-waitCh:
		case <-transport.Done():
			return true, errors.New("session exited before acp cancel completed")
		case <-ctx.Done():
			return true, ctx.Err()
		}
	}
}

func (a *acpAdapter) PoliteStop(_ context.Context) error {
	a.mu.Lock()
	transport := a.transport
	a.mu.Unlock()
	if transport == nil {
		return nil
	}
	return transport.CloseStdin()
}

func (a *acpAdapter) State() State {
	a.mu.Lock()
	defer a.mu.Unlock()
	return a.state
}

func (a *acpAdapter) ProviderSessionID() string {
	a.mu.Lock()
	defer a.mu.Unlock()
	return a.acpSessionID
}

func (a *acpAdapter) WaitReaders(ctx context.Context) error {
	a.mu.Lock()
	done := a.readersDone
	a.mu.Unlock()
	return waitReadersDone(ctx, done)
}

func (a *acpAdapter) Close() error {
	a.mu.Lock()
	a.closed = true
	for id, ch := range a.pending {
		ch <- jsonRPCResponse{Err: &jsonRPCError{Code: -32000, Message: "adapter closed"}}
		delete(a.pending, id)
	}
	waiters := a.stateWaiters
	a.stateWaiters = nil
	a.mu.Unlock()
	for _, w := range waiters {
		close(w)
	}
	return nil
}

func (a *acpAdapter) recomputeStateLocked() (bool, State, []chan struct{}) {
	desired := StateWaitingInput
	if len(a.inFlightPrompts) > 0 || len(a.activeToolCalls) > 0 {
		desired = StateWorking
	}
	if desired == a.state {
		return false, a.state, nil
	}
	a.state = desired
	waiters := a.stateWaiters
	a.stateWaiters = nil
	return true, desired, waiters
}

func (a *acpAdapter) callRPC(ctx context.Context, method string, params any) (jsonRPCResponse, error) {
	a.mu.Lock()
	transport := a.transport
	if transport == nil || a.closed {
		a.mu.Unlock()
		return jsonRPCResponse{}, errors.New("acp adapter is not running")
	}
	a.rpcSeq++
	id := a.rpcSeq
	ch := make(chan jsonRPCResponse, 1)
	a.pending[id] = ch
	a.mu.Unlock()

	msg := map[string]any{
		"jsonrpc": "2.0",
		"id":      id,
		"method":  method,
		"params":  params,
	}
	if err := writeJSONLineLocked(&a.writeMu, transport.Stdin(), msg); err != nil {
		a.mu.Lock()
		delete(a.pending, id)
		a.mu.Unlock()
		return jsonRPCResponse{}, err
	}

	select {
	case resp := <-ch:
		if resp.Err != nil {
			return resp, resp.Err
		}
		return resp, nil
	case <-transport.Done():
		a.mu.Lock()
		delete(a.pending, id)
		a.mu.Unlock()
		return jsonRPCResponse{}, fmt.Errorf("session exited while awaiting %s", method)
	case <-ctx.Done():
		a.mu.Lock()
		delete(a.pending, id)
		a.mu.Unlock()
		return jsonRPCResponse{}, ctx.Err()
	}
}

func parseACPSessionNew(raw json.RawMessage) (string, bool) {
	var body struct {
		SessionID     string `json:"sessionId"`
		ConfigOptions []struct {
			ID string `json:"id"`
		} `json:"configOptions"`
	}
	if err := json.Unmarshal(raw, &body); err != nil {
		return "", false
	}
	hasModel := false
	for _, opt := range body.ConfigOptions {
		if opt.ID == "model" {
			hasModel = true
			break
		}
	}
	return body.SessionID, hasModel
}

func acpStopReason(raw json.RawMessage) string {
	var body struct {
		StopReason string `json:"stopReason"`
	}
	if err := json.Unmarshal(raw, &body); err != nil {
		return ""
	}
	return strings.ToLower(strings.TrimSpace(body.StopReason))
}

func parseACPUpdate(raw json.RawMessage) (kind, callID, status string) {
	var params struct {
		SessionUpdate string `json:"sessionUpdate"`
		ToolCallID    string `json:"toolCallId"`
		ID            string `json:"id"`
		Status        string `json:"status"`
		Update        *struct {
			SessionUpdate string `json:"sessionUpdate"`
			ToolCallID    string `json:"toolCallId"`
			ID            string `json:"id"`
			Status        string `json:"status"`
		} `json:"update"`
	}
	if err := json.Unmarshal(raw, &params); err != nil {
		return "", "", ""
	}
	if params.Update != nil {
		kind = params.Update.SessionUpdate
		callID = params.Update.ToolCallID
		if callID == "" {
			callID = params.Update.ID
		}
		status = params.Update.Status
	}
	if kind == "" {
		kind = params.SessionUpdate
	}
	if callID == "" {
		callID = params.ToolCallID
	}
	if callID == "" {
		callID = params.ID
	}
	if status == "" {
		status = params.Status
	}
	return strings.ToLower(strings.TrimSpace(kind)), strings.TrimSpace(callID), strings.ToLower(strings.TrimSpace(status))
}

func isACPTerminalToolStatus(status string) bool {
	switch status {
	case "completed", "failed", "cancelled", "canceled", "error":
		return true
	default:
		return false
	}
}
