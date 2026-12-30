package sessionhost

import (
	"context"
	"errors"
	"fmt"
	"sync"
)

type rawAdapter struct {
	writeMu sync.Mutex

	mu          sync.Mutex
	transport   StdioTransport
	cfg         AdapterStartConfig
	state       State
	readersDone chan struct{}
	closed      bool
}

func newRawAdapter() *rawAdapter {
	return &rawAdapter{
		state: StateWaitingInput,
	}
}

func (a *rawAdapter) Protocol() Protocol {
	return ProtocolRawStdio
}

func (a *rawAdapter) Start(ctx context.Context, transport StdioTransport, cfg AdapterStartConfig) error {
	if transport == nil {
		return errors.New("transport must not be nil")
	}

	a.mu.Lock()
	a.transport = transport
	a.cfg = cfg
	a.state = StateWaitingInput
	a.readersDone = startReaderPair(
		transport.Stdout(),
		transport.Stderr(),
		func(line string) { emitOutput(cfg.OnOutput, "stdout", line) },
		func(line string) { emitOutput(cfg.OnOutput, "stderr", line) },
	)
	a.mu.Unlock()

	emitState(cfg.OnStateChange, StateWaitingInput)

	if cfg.Prompt != "" {
		sender, role := cfg.startSender()
		if _, err := a.SendMessage(ctx, sender, role, cfg.Prompt); err != nil {
			return err
		}
	}
	return nil
}

func (a *rawAdapter) SendMessage(ctx context.Context, sender string, senderRole SenderRole, text string) (DeliveryMode, error) {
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
		return "", errors.New("raw adapter is not running")
	}
	prevState := a.state
	a.state = StateWorking
	onState := a.cfg.OnStateChange
	onSent := a.cfg.OnMessageSent
	a.mu.Unlock()

	if prevState != StateWorking {
		emitState(onState, StateWorking)
	}

	if err := writeLineLocked(&a.writeMu, transport.Stdin(), []byte(formatted)); err != nil {
		if prevState != StateWorking {
			a.mu.Lock()
			if a.state == StateWorking {
				a.state = prevState
			}
			a.mu.Unlock()
			emitState(onState, prevState)
		}
		return "", fmt.Errorf("write raw stdin line: %w", err)
	}

	emitMessageSent(onSent, attr, DeliveryImmediate)
	return DeliveryImmediate, nil
}

func (a *rawAdapter) Interrupt(_ context.Context) (bool, error) {
	return false, nil
}

func (a *rawAdapter) PoliteStop(_ context.Context) error {
	a.mu.Lock()
	transport := a.transport
	a.mu.Unlock()
	if transport == nil {
		return nil
	}
	return transport.CloseStdin()
}

func (a *rawAdapter) State() State {
	a.mu.Lock()
	defer a.mu.Unlock()
	return a.state
}

func (a *rawAdapter) ProviderSessionID() string {
	return ""
}

func (a *rawAdapter) WaitReaders(ctx context.Context) error {
	a.mu.Lock()
	done := a.readersDone
	a.mu.Unlock()
	return waitReadersDone(ctx, done)
}

func (a *rawAdapter) Close() error {
	a.mu.Lock()
	a.closed = true
	a.mu.Unlock()
	return nil
}
