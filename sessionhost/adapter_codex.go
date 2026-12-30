package sessionhost

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"sync"
)

type codexAdapter struct {
	writeMu sync.Mutex

	mu             sync.Mutex
	transport      StdioTransport
	cfg            AdapterStartConfig
	state          State
	threadID       string
	activeTurnID   string
	completedTurns map[string]struct{}
	rpcSeq         int64
	pending        map[int64]chan jsonRPCResponse
	readersDone    chan struct{}
	closed         bool
}

func newCodexAdapter() *codexAdapter {
	return &codexAdapter{
		state:          StateWaitingInput,
		completedTurns: map[string]struct{}{},
		pending:        map[int64]chan jsonRPCResponse{},
	}
}

func (a *codexAdapter) Protocol() Protocol {
	return ProtocolCodexAppServer
}

func (a *codexAdapter) Start(ctx context.Context, transport StdioTransport, cfg AdapterStartConfig) error {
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
		"clientInfo": map[string]any{
			"name":    "filedo-session-host",
			"version": "1.0",
		},
		"capabilities": map[string]any{
			"experimentalApi": true,
		},
	}
	if _, err := a.callRPC(initCtx, "initialize", initParams); err != nil {
		return fmt.Errorf("codex initialize: %w", err)
	}
	if err := a.notifyRPC("initialized", map[string]any{}); err != nil {
		return fmt.Errorf("codex initialized notification: %w", err)
	}

	threadParams := map[string]any{
		"approvalPolicy": "never",
		"sandbox":        "danger-full-access",
	}
	if cfg.Cwd != "" {
		threadParams["cwd"] = cfg.Cwd
	}
	if cfg.Model != "" {
		threadParams["model"] = cfg.Model
	}
	resp, err := a.callRPC(initCtx, "thread/start", threadParams)
	if err != nil {
		return fmt.Errorf("codex thread/start: %w", err)
	}
	threadID := extractCodexThreadID(resp.Result)
	if threadID == "" {
		return errors.New("codex thread/start returned no thread id")
	}

	a.mu.Lock()
	a.threadID = threadID
	a.state = StateWaitingInput
	a.mu.Unlock()

	emitProviderID(cfg.OnProviderID, threadID)
	emitState(cfg.OnStateChange, StateWaitingInput)

	if cfg.Prompt != "" {
		sender, role := cfg.startSender()
		if _, err := a.SendMessage(ctx, sender, role, cfg.Prompt); err != nil {
			return err
		}
	}
	return nil
}

func (a *codexAdapter) handleStdoutLine(line string) {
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
		a.mu.Lock()
		ch := a.pending[id]
		if ch != nil {
			delete(a.pending, id)
		}
		a.mu.Unlock()
		if ch != nil {
			ch <- jsonRPCResponse{Result: msg.Result, Err: msg.Error}
		}
		return
	}

	var stateChanged bool
	var nextState State
	switch msg.Method {
	case "turn/started":
		turnID := extractCodexTurnID(msg.Params)
		a.mu.Lock()
		if turnID != "" {
			if _, alreadyDone := a.completedTurns[turnID]; !alreadyDone {
				a.activeTurnID = turnID
				if a.state != StateWorking {
					a.state = StateWorking
					stateChanged = true
					nextState = StateWorking
				}
			}
		} else if a.state != StateWorking {
			a.state = StateWorking
			stateChanged = true
			nextState = StateWorking
		}
		a.mu.Unlock()
	case "turn/completed":
		turnID := extractCodexTurnID(msg.Params)
		a.mu.Lock()
		if turnID != "" {
			a.completedTurns[turnID] = struct{}{}
			if len(a.completedTurns) > 64 {
				// Bound retained turn ids while keeping the current notification's id.
				clear(a.completedTurns)
				a.completedTurns[turnID] = struct{}{}
			}
		}
		if turnID == "" || a.activeTurnID == "" || a.activeTurnID == turnID {
			a.activeTurnID = ""
			if a.state != StateWaitingInput {
				a.state = StateWaitingInput
				stateChanged = true
				nextState = StateWaitingInput
			}
		}
		a.mu.Unlock()
	}

	if stateChanged {
		emitState(onState, nextState)
	}
}

func (a *codexAdapter) SendMessage(ctx context.Context, sender string, senderRole SenderRole, text string) (DeliveryMode, error) {
	attr, formatted, err := ValidateAndFormatMessage(sender, senderRole, text)
	if err != nil {
		return "", err
	}

	a.mu.Lock()
	threadID := a.threadID
	turnID := a.activeTurnID
	working := a.state == StateWorking
	onState := a.cfg.OnStateChange
	onSent := a.cfg.OnMessageSent
	a.mu.Unlock()

	if threadID == "" {
		return "", errors.New("codex adapter has no active thread")
	}

	input := []map[string]any{{"type": "text", "text": formatted}}

	if working && turnID != "" {
		_, serr := a.callRPC(ctx, "turn/steer", map[string]any{
			"threadId":       threadID,
			"expectedTurnId": turnID,
			"input":          input,
		})
		if serr == nil {
			emitMessageSent(onSent, attr, DeliveryImmediate)
			return DeliveryImmediate, nil
		}
		a.mu.Lock()
		stillWorking := a.state == StateWorking && a.activeTurnID == turnID
		a.mu.Unlock()
		if stillWorking {
			return "", fmt.Errorf("codex turn/steer: %w", serr)
		}
		// Turn finished concurrently while turn/steer was in flight; fall through to turn/start.
	}

	resp, err := a.callRPC(ctx, "turn/start", map[string]any{
		"threadId": threadID,
		"input":    input,
	})
	if err != nil {
		return "", fmt.Errorf("codex turn/start: %w", err)
	}
	startedTurnID := extractCodexTurnID(resp.Result)
	var stateChanged bool
	a.mu.Lock()
	if startedTurnID != "" {
		if _, alreadyDone := a.completedTurns[startedTurnID]; !alreadyDone {
			a.activeTurnID = startedTurnID
			if a.state != StateWorking {
				a.state = StateWorking
				stateChanged = true
			}
		}
	} else if a.state != StateWorking {
		a.state = StateWorking
		stateChanged = true
	}
	a.mu.Unlock()

	if stateChanged {
		emitState(onState, StateWorking)
	}
	emitMessageSent(onSent, attr, DeliveryImmediate)
	return DeliveryImmediate, nil
}

func (a *codexAdapter) Interrupt(ctx context.Context) (bool, error) {
	a.mu.Lock()
	threadID := a.threadID
	turnID := a.activeTurnID
	working := a.state == StateWorking
	a.mu.Unlock()

	if !working || turnID == "" {
		return true, nil
	}
	if _, err := a.callRPC(ctx, "turn/interrupt", map[string]any{
		"threadId": threadID,
		"turnId":   turnID,
	}); err != nil {
		return true, fmt.Errorf("codex turn/interrupt: %w", err)
	}
	return true, nil
}

func (a *codexAdapter) PoliteStop(_ context.Context) error {
	a.mu.Lock()
	transport := a.transport
	a.mu.Unlock()
	if transport == nil {
		return nil
	}
	return transport.CloseStdin()
}

func (a *codexAdapter) State() State {
	a.mu.Lock()
	defer a.mu.Unlock()
	return a.state
}

func (a *codexAdapter) ProviderSessionID() string {
	a.mu.Lock()
	defer a.mu.Unlock()
	return a.threadID
}

func (a *codexAdapter) WaitReaders(ctx context.Context) error {
	a.mu.Lock()
	done := a.readersDone
	a.mu.Unlock()
	return waitReadersDone(ctx, done)
}

func (a *codexAdapter) Close() error {
	a.mu.Lock()
	a.closed = true
	for id, ch := range a.pending {
		ch <- jsonRPCResponse{Err: &jsonRPCError{Code: -32000, Message: "adapter closed"}}
		delete(a.pending, id)
	}
	a.mu.Unlock()
	return nil
}

func (a *codexAdapter) callRPC(ctx context.Context, method string, params any) (jsonRPCResponse, error) {
	a.mu.Lock()
	transport := a.transport
	if transport == nil || a.closed {
		a.mu.Unlock()
		return jsonRPCResponse{}, errors.New("codex adapter is not running")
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

func (a *codexAdapter) notifyRPC(method string, params any) error {
	a.mu.Lock()
	transport := a.transport
	if transport == nil || a.closed {
		a.mu.Unlock()
		return errors.New("codex adapter is not running")
	}
	a.mu.Unlock()

	return writeJSONLineLocked(&a.writeMu, transport.Stdin(), map[string]any{
		"jsonrpc": "2.0",
		"method":  method,
		"params":  params,
	})
}

func extractCodexThreadID(raw json.RawMessage) string {
	var body struct {
		ThreadID string `json:"threadId"`
		Thread   *struct {
			ID string `json:"id"`
		} `json:"thread"`
	}
	if err := json.Unmarshal(raw, &body); err != nil {
		return ""
	}
	if body.Thread != nil && body.Thread.ID != "" {
		return body.Thread.ID
	}
	return body.ThreadID
}

func extractCodexTurnID(raw json.RawMessage) string {
	var body struct {
		TurnID string `json:"turnId"`
		Turn   *struct {
			ID string `json:"id"`
		} `json:"turn"`
	}
	if err := json.Unmarshal(raw, &body); err != nil {
		return ""
	}
	if body.Turn != nil && body.Turn.ID != "" {
		return body.Turn.ID
	}
	return body.TurnID
}
