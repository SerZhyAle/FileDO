package sessionhost

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"sync"
)

type claudeAdapter struct {
	writeMu sync.Mutex

	mu                 sync.Mutex
	transport          StdioTransport
	cfg                AdapterStartConfig
	state              State
	providerSessionID  string
	replayUserMessages bool
	intSeq             int64
	pendingInterrupts  map[string]chan claudeControlResp
	readersDone        chan struct{}
	closed             bool
}

type claudeControlResp struct {
	Subtype string
	ErrMsg  string
}

func newClaudeAdapter() *claudeAdapter {
	return &claudeAdapter{
		state:             StateWaitingInput,
		pendingInterrupts: map[string]chan claudeControlResp{},
	}
}

func (a *claudeAdapter) Protocol() Protocol {
	return ProtocolClaudeStreamJSON
}

func (a *claudeAdapter) Start(ctx context.Context, transport StdioTransport, cfg AdapterStartConfig) error {
	if transport == nil {
		return errors.New("transport must not be nil")
	}
	initID := flagValueFromArgs(cfg.Profile.Args, "--session-id")
	replay := hasFlagArg(cfg.Profile.Args, "--replay-user-messages")

	a.mu.Lock()
	a.transport = transport
	a.cfg = cfg
	a.providerSessionID = initID
	a.replayUserMessages = replay
	a.state = StateWaitingInput
	a.readersDone = startReaderPair(transport.Stdout(), transport.Stderr(), a.handleStdoutLine, func(line string) {
		emitOutput(cfg.OnOutput, "stderr", line)
	})
	a.mu.Unlock()

	emitProviderID(cfg.OnProviderID, initID)
	emitState(cfg.OnStateChange, StateWaitingInput)

	if cfg.Prompt != "" {
		sender, role := cfg.startSender()
		if _, err := a.SendMessage(ctx, sender, role, cfg.Prompt); err != nil {
			return err
		}
	}
	return nil
}

func (a *claudeAdapter) handleStdoutLine(line string) {
	a.mu.Lock()
	onOutput := a.cfg.OnOutput
	onState := a.cfg.OnStateChange
	onProvider := a.cfg.OnProviderID
	a.mu.Unlock()

	emitOutput(onOutput, "stdout", line)

	var ev struct {
		Type      string `json:"type"`
		SessionID string `json:"session_id"`
		RequestID string `json:"request_id"`
		Subtype   string `json:"subtype"`
		Error     string `json:"error"`
		Response  *struct {
			Subtype   string `json:"subtype"`
			RequestID string `json:"request_id"`
			Error     string `json:"error"`
		} `json:"response"`
	}
	if err := json.Unmarshal([]byte(line), &ev); err != nil {
		return
	}

	var newProviderID string
	var stateChanged bool
	var nextState State
	var respCh chan claudeControlResp
	var respVal claudeControlResp

	a.mu.Lock()
	if ev.SessionID != "" && ev.SessionID != a.providerSessionID {
		a.providerSessionID = ev.SessionID
		newProviderID = ev.SessionID
	}
	switch ev.Type {
	case "control_response":
		reqID := ev.RequestID
		subtype := ev.Subtype
		errMsg := ev.Error
		if ev.Response != nil {
			if ev.Response.RequestID != "" {
				reqID = ev.Response.RequestID
			}
			if ev.Response.Subtype != "" {
				subtype = ev.Response.Subtype
			}
			if ev.Response.Error != "" {
				errMsg = ev.Response.Error
			}
		}
		if ch, ok := a.pendingInterrupts[reqID]; ok {
			delete(a.pendingInterrupts, reqID)
			respCh = ch
			respVal = claudeControlResp{Subtype: subtype, ErrMsg: errMsg}
		}
	case "assistant", "thinking_tokens":
		if a.state != StateWorking {
			a.state = StateWorking
			stateChanged = true
			nextState = StateWorking
		}
	case "result":
		if a.state != StateWaitingInput {
			a.state = StateWaitingInput
			stateChanged = true
			nextState = StateWaitingInput
		}
	}
	a.mu.Unlock()

	if newProviderID != "" {
		emitProviderID(onProvider, newProviderID)
	}
	if stateChanged {
		emitState(onState, nextState)
	}
	if respCh != nil {
		respCh <- respVal
	}
}

func (a *claudeAdapter) SendMessage(ctx context.Context, sender string, senderRole SenderRole, text string) (DeliveryMode, error) {
	if err := ctx.Err(); err != nil {
		return "", err
	}
	attr, formatted, err := ValidateAndFormatMessage(sender, senderRole, text)
	if err != nil {
		return "", err
	}

	a.mu.Lock()
	transport := a.transport
	if transport == nil || a.closed {
		a.mu.Unlock()
		return "", errors.New("claude adapter is not running")
	}
	wasWorking := a.state == StateWorking
	prevState := a.state
	a.state = StateWorking
	replay := a.replayUserMessages
	onState := a.cfg.OnStateChange
	onSent := a.cfg.OnMessageSent
	a.mu.Unlock()

	if prevState != StateWorking {
		emitState(onState, StateWorking)
	}

	payload := map[string]any{
		"type": "user",
		"message": map[string]any{
			"role":    "user",
			"content": formatted,
		},
	}
	if err := writeJSONLineLocked(&a.writeMu, transport.Stdin(), payload); err != nil {
		if prevState != StateWorking {
			a.mu.Lock()
			if a.state == StateWorking {
				a.state = prevState
			}
			a.mu.Unlock()
			emitState(onState, prevState)
		}
		return "", fmt.Errorf("write claude user message: %w", err)
	}

	mode := DeliveryImmediate
	if wasWorking {
		if replay {
			mode = DeliveryMidTurn
		} else {
			mode = DeliveryNextTurn
		}
	}
	emitMessageSent(onSent, attr, mode)
	return mode, nil
}

func (a *claudeAdapter) Interrupt(ctx context.Context) (bool, error) {
	a.mu.Lock()
	transport := a.transport
	if transport == nil || a.closed {
		a.mu.Unlock()
		return true, errors.New("claude adapter is not running")
	}
	if a.state == StateWaitingInput {
		a.mu.Unlock()
		return true, nil
	}
	a.intSeq++
	reqID := fmt.Sprintf("int-%d", a.intSeq)
	ch := make(chan claudeControlResp, 1)
	a.pendingInterrupts[reqID] = ch
	a.mu.Unlock()

	payload := map[string]any{
		"type":       "control_request",
		"request_id": reqID,
		"request": map[string]any{
			"subtype": "interrupt",
		},
	}
	if err := writeJSONLineLocked(&a.writeMu, transport.Stdin(), payload); err != nil {
		a.mu.Lock()
		delete(a.pendingInterrupts, reqID)
		a.mu.Unlock()
		return true, fmt.Errorf("write claude interrupt request: %w", err)
	}

	select {
	case resp := <-ch:
		if resp.Subtype == "error" {
			if resp.ErrMsg != "" {
				return true, fmt.Errorf("claude interrupt refused: %s", resp.ErrMsg)
			}
			return true, errors.New("claude interrupt refused")
		}
		return true, nil
	case <-transport.Done():
		a.mu.Lock()
		delete(a.pendingInterrupts, reqID)
		a.mu.Unlock()
		return true, errors.New("session exited before interrupt completed")
	case <-ctx.Done():
		a.mu.Lock()
		delete(a.pendingInterrupts, reqID)
		a.mu.Unlock()
		return true, ctx.Err()
	}
}

func (a *claudeAdapter) PoliteStop(_ context.Context) error {
	a.mu.Lock()
	transport := a.transport
	a.mu.Unlock()
	if transport == nil {
		return nil
	}
	return transport.CloseStdin()
}

func (a *claudeAdapter) State() State {
	a.mu.Lock()
	defer a.mu.Unlock()
	return a.state
}

func (a *claudeAdapter) ProviderSessionID() string {
	a.mu.Lock()
	defer a.mu.Unlock()
	return a.providerSessionID
}

func (a *claudeAdapter) WaitReaders(ctx context.Context) error {
	a.mu.Lock()
	done := a.readersDone
	a.mu.Unlock()
	return waitReadersDone(ctx, done)
}

func (a *claudeAdapter) Close() error {
	a.mu.Lock()
	a.closed = true
	for id, ch := range a.pendingInterrupts {
		ch <- claudeControlResp{Subtype: "error", ErrMsg: "adapter closed"}
		delete(a.pendingInterrupts, id)
	}
	a.mu.Unlock()
	return nil
}
