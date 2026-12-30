//go:build windows

package sessionhost

import (
	"context"
	"os"
	"strings"
	"sync"
	"testing"
	"time"
)

func waitForLine(t *testing.T, linesCh <-chan string, substr string, timeout time.Duration) string {
	t.Helper()
	deadline := time.After(timeout)
	for {
		select {
		case line, ok := <-linesCh:
			if !ok {
				t.Fatalf("output channel closed before finding %q", substr)
			}
			if strings.Contains(line, substr) {
				return line
			}
		case <-deadline:
			t.Fatalf("timed out waiting for line containing %q", substr)
		}
	}
}

func waitForState(t *testing.T, adapter WireAdapter, want State, timeout time.Duration) {
	t.Helper()
	deadline := time.Now().Add(timeout)
	for time.Now().Before(deadline) {
		if adapter.State() == want {
			return
		}
		time.Sleep(10 * time.Millisecond)
	}
	t.Fatalf("timed out waiting for state %q (current %q)", want, adapter.State())
}

func TestSenderAttribution_ValidationAndFraming(t *testing.T) {
	attr, msg, err := ValidateAndFormatMessage("owner-1", SenderRoleOwner, "Proceed")
	if err != nil {
		t.Fatalf("owner valid: %v", err)
	}
	if attr.Sender != "owner-1" || attr.SenderRole != SenderRoleOwner || msg != "Proceed" {
		t.Fatalf("unexpected owner result: attr=%+v msg=%q", attr, msg)
	}

	attr, msg, err = ValidateAndFormatMessage("worker-a", SenderRoleAgent, "Check logs")
	if err != nil {
		t.Fatalf("agent valid: %v", err)
	}
	if attr.Sender != "worker-a" || attr.SenderRole != SenderRoleAgent {
		t.Fatalf("unexpected agent attr: %+v", attr)
	}
	if !strings.Contains(msg, "worker-a") || !strings.Contains(msg, "not the owner") || !strings.Contains(msg, "Check logs") {
		t.Fatalf("agent message must be framed explicitly, got %q", msg)
	}

	if _, _, err := ValidateAndFormatMessage("x", SenderRole(""), "hi"); err == nil {
		t.Fatal("expected empty role refusal")
	}
	if _, _, err := ValidateAndFormatMessage("x", SenderRoleAgent, "   "); err == nil {
		t.Fatal("expected empty text refusal")
	}
	if _, _, err := ValidateAndFormatMessage("bad\nsender", SenderRoleAgent, "hi"); err == nil {
		t.Fatal("expected control-char sender refusal")
	}
	if _, _, err := ValidateAndFormatMessage("ok", SenderRoleAgent, "has\x00nul"); err == nil {
		t.Fatal("expected NUL byte refusal")
	}
}

func TestAdapter_ClaudeStreamJSON(t *testing.T) {
	runCase := func(t *testing.T, withReplay bool, wantMidMode DeliveryMode) {
		args := []string{"--session-id", "claude-sid-42"}
		if withReplay {
			args = append(args, "--replay-user-messages")
		}
		prof := helperProfile("claude-fake", ProtocolClaudeStreamJSON, args...)
		runner, err := StartProcess(ProcessConfig{
			Program: os.Args[0],
			Args:    prof.Args,
			Env:     append(os.Environ(), helperEnvVar+"=claude-fake"),
		})
		if err != nil {
			t.Fatalf("StartProcess: %v", err)
		}
		defer runner.Close()

		lines := make(chan string, 128)
		var mu sync.Mutex
		var providerID string
		var sent []MessageRecord

		adapter, err := NewAdapter(ProtocolClaudeStreamJSON)
		if err != nil {
			t.Fatalf("NewAdapter: %v", err)
		}
		defer adapter.Close()

		ctx := context.Background()
		err = adapter.Start(ctx, runner, AdapterStartConfig{
			SessionID: "sess-1",
			Profile:   prof,
			OnOutput: func(stream, line string) {
				if stream == "stdout" {
					lines <- line
				}
			},
			OnProviderID: func(id string) {
				mu.Lock()
				providerID = id
				mu.Unlock()
			},
			OnMessageSent: func(rec MessageRecord) {
				mu.Lock()
				sent = append(sent, rec)
				mu.Unlock()
			},
		})
		if err != nil {
			t.Fatalf("adapter.Start: %v", err)
		}
		if adapter.ProviderSessionID() != "claude-sid-42" {
			t.Fatalf("expected --session-id capture, got %q", adapter.ProviderSessionID())
		}

		// Start first held turn (immediate while waiting_input).
		mode1, err := adapter.SendMessage(ctx, "owner", SenderRoleOwner, "HOLD alpha")
		if err != nil {
			t.Fatalf("SendMessage 1: %v", err)
		}
		if mode1 != DeliveryImmediate {
			t.Fatalf("expected immediate for idle turn, got %q", mode1)
		}
		waitForLine(t, lines, "TOOL_START:HOLD alpha", 2*time.Second)

		// Send mid-turn agent message.
		mode2, err := adapter.SendMessage(ctx, "peer-bot", SenderRoleAgent, "MIDTURN_BETA")
		if err != nil {
			t.Fatalf("SendMessage 2: %v", err)
		}
		if mode2 != wantMidMode {
			t.Fatalf("expected %q mid-turn mode, got %q", wantMidMode, mode2)
		}
		doneLine := waitForLine(t, lines, "DONE:HOLD alpha", 2*time.Second)
		if !strings.Contains(doneLine, "peer-bot") || !strings.Contains(doneLine, "not the owner") || !strings.Contains(doneLine, "MIDTURN_BETA") {
			t.Fatalf("expected framed agent message in turn result, got %s", doneLine)
		}
		waitForState(t, adapter, StateWaitingInput, 2*time.Second)

		// Start a cancellable turn, interrupt it, and verify the session stays alive.
		if _, err := adapter.SendMessage(ctx, "owner", SenderRoleOwner, "WAIT_CANCEL"); err != nil {
			t.Fatalf("SendMessage cancel turn: %v", err)
		}
		waitForLine(t, lines, "TOOL_START:WAIT_CANCEL", 2*time.Second)
		intCtx, cancel := context.WithTimeout(ctx, 2*time.Second)
		supported, err := adapter.Interrupt(intCtx)
		cancel()
		if !supported || err != nil {
			t.Fatalf("Interrupt failed: supported=%v err=%v", supported, err)
		}
		waitForState(t, adapter, StateWaitingInput, 2*time.Second)

		// Follow-up turn confirms session remained alive after interrupt.
		if _, err := adapter.SendMessage(ctx, "owner", SenderRoleOwner, "ALIVE_AFTER_INT"); err != nil {
			t.Fatalf("SendMessage follow-up: %v", err)
		}
		waitForLine(t, lines, "REPLY:ALIVE_AFTER_INT", 2*time.Second)
		waitForState(t, adapter, StateWaitingInput, 2*time.Second)

		if err := adapter.PoliteStop(ctx); err != nil {
			t.Fatalf("PoliteStop: %v", err)
		}
		select {
		case <-runner.Done():
		case <-time.After(2 * time.Second):
			_ = runner.TerminateTree(1, time.Second)
			t.Fatal("claude-fake did not exit on PoliteStop")
		}
		code, _, _ := runner.ExitStatus()
		if code != 0 {
			t.Fatalf("expected exit 0, got %d", code)
		}
		mu.Lock()
		defer mu.Unlock()
		if providerID != "claude-sid-42" {
			t.Fatalf("expected providerID callback claude-sid-42, got %q", providerID)
		}
		if len(sent) != 4 || sent[1].Sender != "peer-bot" || sent[1].SenderRole != SenderRoleAgent {
			t.Fatalf("unexpected sent records: %+v", sent)
		}
	}

	t.Run("with_replay", func(t *testing.T) {
		runCase(t, true, DeliveryMidTurn)
	})
	t.Run("without_replay", func(t *testing.T) {
		runCase(t, false, DeliveryNextTurn)
	})
}

func TestAdapter_CodexAppServer(t *testing.T) {
	prof := helperProfile("codex-fake", ProtocolCodexAppServer)
	runner, err := StartProcess(ProcessConfig{
		Program: os.Args[0],
		Args:    prof.Args,
		Env:     append(os.Environ(), helperEnvVar+"=codex-fake"),
	})
	if err != nil {
		t.Fatalf("StartProcess: %v", err)
	}
	defer runner.Close()

	lines := make(chan string, 128)
	adapter, err := NewAdapter(ProtocolCodexAppServer)
	if err != nil {
		t.Fatalf("NewAdapter: %v", err)
	}
	defer adapter.Close()

	ctx := context.Background()
	if err := adapter.Start(ctx, runner, AdapterStartConfig{
		SessionID: "sess-codex",
		Profile:   prof,
		Cwd:       t.TempDir(),
		OnOutput: func(stream, line string) {
			if stream == "stdout" {
				lines <- line
			}
		},
	}); err != nil {
		t.Fatalf("adapter.Start: %v", err)
	}
	if adapter.ProviderSessionID() != "thread-fake-001" {
		t.Fatalf("expected thread-fake-001, got %q", adapter.ProviderSessionID())
	}

	if mode, err := adapter.SendMessage(ctx, "owner", SenderRoleOwner, "HOLD alpha"); err != nil || mode != DeliveryImmediate {
		t.Fatalf("SendMessage 1: mode=%q err=%v", mode, err)
	}
	waitForLine(t, lines, "turn/started", 2*time.Second)

	// Steer mid-turn with agent attribution.
	if mode, err := adapter.SendMessage(ctx, "reviewer", SenderRoleAgent, "STEER_BETA"); err != nil || mode != DeliveryImmediate {
		t.Fatalf("SendMessage steer: mode=%q err=%v", mode, err)
	}
	doneLine := waitForLine(t, lines, "DONE:HOLD alpha", 2*time.Second)
	if !strings.Contains(doneLine, "reviewer") || !strings.Contains(doneLine, "not the owner") || !strings.Contains(doneLine, "STEER_BETA") {
		t.Fatalf("expected framed steer text in final item, got %s", doneLine)
	}
	waitForState(t, adapter, StateWaitingInput, 2*time.Second)

	// Interrupt turn and continue on same thread.
	if _, err := adapter.SendMessage(ctx, "owner", SenderRoleOwner, "WAIT_CANCEL"); err != nil {
		t.Fatalf("SendMessage cancel turn: %v", err)
	}
	waitForLine(t, lines, `"turn-2"`, 2*time.Second)
	supported, err := adapter.Interrupt(ctx)
	if !supported || err != nil {
		t.Fatalf("Interrupt failed: supported=%v err=%v", supported, err)
	}
	waitForLine(t, lines, `"interrupted"`, 2*time.Second)
	waitForState(t, adapter, StateWaitingInput, 2*time.Second)

	if _, err := adapter.SendMessage(ctx, "owner", SenderRoleOwner, "ALIVE_AFTER_INT"); err != nil {
		t.Fatalf("SendMessage follow-up: %v", err)
	}
	waitForLine(t, lines, "REPLY:ALIVE_AFTER_INT", 2*time.Second)
	waitForState(t, adapter, StateWaitingInput, 2*time.Second)

	_ = adapter.PoliteStop(ctx)
	select {
	case <-runner.Done():
	case <-time.After(2 * time.Second):
		_ = runner.TerminateTree(1, time.Second)
		t.Fatal("codex-fake did not exit on PoliteStop")
	}
}

func TestAdapter_ACPStdio(t *testing.T) {
	prof := helperProfile("acp-fake", ProtocolACPStdio)
	runner, err := StartProcess(ProcessConfig{
		Program: os.Args[0],
		Args:    prof.Args,
		Env:     append(os.Environ(), helperEnvVar+"=acp-fake"),
	})
	if err != nil {
		t.Fatalf("StartProcess: %v", err)
	}
	defer runner.Close()

	lines := make(chan string, 128)
	var stateMu sync.Mutex
	var states []State

	adapter, err := NewAdapter(ProtocolACPStdio)
	if err != nil {
		t.Fatalf("NewAdapter: %v", err)
	}
	defer adapter.Close()

	ctx := context.Background()
	if err := adapter.Start(ctx, runner, AdapterStartConfig{
		SessionID: "sess-acp",
		Profile:   prof,
		Model:     "test-model",
		Cwd:       t.TempDir(),
		OnOutput: func(stream, line string) {
			if stream == "stdout" {
				lines <- line
			}
		},
		OnStateChange: func(st State) {
			stateMu.Lock()
			states = append(states, st)
			stateMu.Unlock()
		},
	}); err != nil {
		t.Fatalf("adapter.Start: %v", err)
	}
	if adapter.ProviderSessionID() != "acp-fake-001" {
		t.Fatalf("expected acp-fake-001, got %q", adapter.ProviderSessionID())
	}

	// Start prompt 1 which activates tool_call tc-1.
	if mode, err := adapter.SendMessage(ctx, "owner", SenderRoleOwner, "HOLD_HANDOFF alpha"); err != nil || mode != DeliveryImmediate {
		t.Fatalf("SendMessage 1: mode=%q err=%v", mode, err)
	}
	waitForLine(t, lines, `"tool_call"`, 2*time.Second)

	// Send concurrent prompt 2 with agent framing to trigger response-slot handoff.
	if mode, err := adapter.SendMessage(ctx, "agent-b", SenderRoleAgent, "MIDTURN_BETA"); err != nil || mode != DeliveryImmediate {
		t.Fatalf("SendMessage 2: mode=%q err=%v", mode, err)
	}
	// First prompt returns end_turn immediately, but tc-1 is still in_progress.
	waitForLine(t, lines, `"end_turn"`, 2*time.Second)
	if adapter.State() != StateWorking {
		t.Fatalf("expected state to stay working during response-slot handoff, got %q", adapter.State())
	}

	combined := waitForLine(t, lines, "COMBINED:HOLD_HANDOFF alpha", 2*time.Second)
	if !strings.Contains(combined, "agent-b") || !strings.Contains(combined, "not the owner") || !strings.Contains(combined, "MIDTURN_BETA") {
		t.Fatalf("expected framed agent message in combined output, got %s", combined)
	}
	waitForState(t, adapter, StateWaitingInput, 2*time.Second)

	// Verify there was no spurious waiting_input transition between the first
	// prompt's end_turn and tc-1 completing.
	stateMu.Lock()
	var nonIdleCount int
	// Expected sequence: waiting_input (init), working (prompt 1), waiting_input (after handoff completes)
	if len(states) != 3 || states[0] != StateWaitingInput || states[1] != StateWorking || states[2] != StateWaitingInput {
		nonIdleCount = len(states)
	}
	stateCopy := append([]State(nil), states...)
	stateMu.Unlock()
	if nonIdleCount != 0 {
		t.Fatalf("unexpected state sequence during ACP handoff: %v", stateCopy)
	}

	// Cancel active tool call and continue with follow-up prompt.
	if _, err := adapter.SendMessage(ctx, "owner", SenderRoleOwner, "HOLD_CANCEL"); err != nil {
		t.Fatalf("SendMessage cancel turn: %v", err)
	}
	waitForLine(t, lines, `"tc-2"`, 2*time.Second)
	intCtx, cancel := context.WithTimeout(ctx, 2*time.Second)
	supported, err := adapter.Interrupt(intCtx)
	cancel()
	if !supported || err != nil {
		t.Fatalf("Interrupt failed: supported=%v err=%v", supported, err)
	}
	if adapter.State() != StateWaitingInput {
		t.Fatalf("expected waiting_input after cancel, got %q", adapter.State())
	}

	if _, err := adapter.SendMessage(ctx, "owner", SenderRoleOwner, "ALIVE_AFTER_INT"); err != nil {
		t.Fatalf("SendMessage follow-up: %v", err)
	}
	waitForLine(t, lines, "REPLY:ALIVE_AFTER_INT", 2*time.Second)
	waitForState(t, adapter, StateWaitingInput, 2*time.Second)

	_ = adapter.PoliteStop(ctx)
	select {
	case <-runner.Done():
	case <-time.After(2 * time.Second):
		_ = runner.TerminateTree(1, time.Second)
		t.Fatal("acp-fake did not exit on PoliteStop")
	}
}

func TestAdapter_RawStdio(t *testing.T) {
	prof := helperProfile("raw-fake", ProtocolRawStdio)
	runner, err := StartProcess(ProcessConfig{
		Program: os.Args[0],
		Args:    prof.Args,
		Env:     append(os.Environ(), helperEnvVar+"=raw-fake"),
	})
	if err != nil {
		t.Fatalf("StartProcess: %v", err)
	}
	defer runner.Close()

	lines := make(chan string, 32)
	adapter, err := NewAdapter(ProtocolRawStdio)
	if err != nil {
		t.Fatalf("NewAdapter: %v", err)
	}
	defer adapter.Close()

	ctx := context.Background()
	if err := adapter.Start(ctx, runner, AdapterStartConfig{
		SessionID: "sess-raw",
		Profile:   prof,
		OnOutput: func(stream, line string) {
			if stream == "stdout" {
				lines <- line
			}
		},
	}); err != nil {
		t.Fatalf("adapter.Start: %v", err)
	}

	mode, err := adapter.SendMessage(ctx, "helper-agent", SenderRoleAgent, "hello")
	if err != nil || mode != DeliveryImmediate {
		t.Fatalf("SendMessage: mode=%q err=%v", mode, err)
	}
	echo := waitForLine(t, lines, "ECHO:", 2*time.Second)
	if !strings.Contains(echo, "helper-agent") || !strings.Contains(echo, "not the owner") || !strings.Contains(echo, "hello") {
		t.Fatalf("unexpected raw echo: %q", echo)
	}

	supported, err := adapter.Interrupt(ctx)
	if supported || err != nil {
		t.Fatalf("expected raw Interrupt=(false,nil), got supported=%v err=%v", supported, err)
	}

	if err := adapter.PoliteStop(ctx); err != nil {
		t.Fatalf("PoliteStop: %v", err)
	}
	select {
	case <-runner.Done():
	case <-time.After(2 * time.Second):
		_ = runner.TerminateTree(1, time.Second)
		t.Fatal("raw-fake did not exit on PoliteStop")
	}
}
