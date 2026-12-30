//go:build windows

package sessionhost

import (
	"context"
	"strconv"
	"strings"
	"testing"
	"time"
)

func waitLogContains(t *testing.T, path, substr string, timeout time.Duration) string {
	t.Helper()
	deadline := time.Now().Add(timeout)
	for time.Now().Before(deadline) {
		chunk, err := ReadLogChunk(path, 0, 64*1024)
		if err == nil {
			text := string(chunk.Data)
			if strings.Contains(text, substr) {
				return text
			}
		}
		time.Sleep(15 * time.Millisecond)
	}
	chunk, _ := ReadLogChunk(path, 0, 64*1024)
	t.Fatalf("timed out waiting for %q in %s (content=%q)", substr, path, string(chunk.Data))
	return ""
}

func TestManagedSession_PoliteStopAndForcedTreeKillIsolation(t *testing.T) {
	dir := t.TempDir()
	ctx := context.Background()

	targetStart := ValidatedStart{
		Profile: helperProfile("spawn-grandchild", ProtocolRawStdio),
		Cwd:     dir,
		Title:   "target-tree",
		Depth:   1,
		AllowedEnv: map[string]string{
			helperEnvVar:     "spawn-grandchild",
			"TEST_API_TOKEN": "super-secret-token-value",
		},
	}
	target, err := StartManagedSession(ctx, targetStart, SessionOptions{
		SessionID:   "sess-target",
		SessionsDir: dir,
		BaseEnv:     []string{"STRIP_ME=gone"},
		StopGrace:   150 * time.Millisecond,
	})
	if err != nil {
		t.Fatalf("StartManagedSession target: %v", err)
	}

	siblingStart := ValidatedStart{
		Profile: helperProfile("sibling-polite", ProtocolRawStdio),
		Cwd:     dir,
		Title:   "sibling-live",
		Depth:   0,
		AllowedEnv: map[string]string{
			helperEnvVar:     "sibling-polite",
			"TEST_API_TOKEN": "super-secret-token-value",
		},
	}
	sibling, err := StartManagedSession(ctx, siblingStart, SessionOptions{
		SessionID:   "sess-sibling",
		SessionsDir: dir,
		BaseEnv:     []string{},
		StopGrace:   2 * time.Second,
	})
	if err != nil {
		_, _ = target.Stop(ctx, 100*time.Millisecond)
		t.Fatalf("StartManagedSession sibling: %v", err)
	}

	logText := waitLogContains(t, target.LogPath(), "GRANDCHILD_PID=", 2*time.Second)
	var childPID, grandchildPID uint32
	for _, line := range strings.Split(logText, "\n") {
		line = strings.TrimPrefix(strings.TrimSpace(line), "[stdout] ")
		if after, ok := strings.CutPrefix(line, "CHILD_PID="); ok {
			v, _ := strconv.ParseUint(after, 10, 32)
			childPID = uint32(v)
		} else if after, ok := strings.CutPrefix(line, "GRANDCHILD_PID="); ok {
			v, _ := strconv.ParseUint(after, 10, 32)
			grandchildPID = uint32(v)
		}
	}
	if childPID == 0 || grandchildPID == 0 {
		_, _ = target.Stop(ctx, 100*time.Millisecond)
		_, _ = sibling.Stop(ctx, 100*time.Millisecond)
		t.Fatalf("failed to parse PIDs from log: %q", logText)
	}
	waitLogContains(t, sibling.LogPath(), "SIBLING_PID=", 2*time.Second)

	// Force-terminate target after short grace; sibling must stay alive.
	targetInfo, err := target.Stop(ctx, 150*time.Millisecond)
	if err != nil {
		_, _ = sibling.Stop(ctx, 100*time.Millisecond)
		t.Fatalf("target.Stop: %v", err)
	}
	if targetInfo.State != StateEnded || targetInfo.StopReason != "terminated" || targetInfo.ExitCode == nil {
		_, _ = sibling.Stop(ctx, 100*time.Millisecond)
		t.Fatalf("unexpected target stop info: %+v", targetInfo)
	}
	if !waitProcessDead(childPID, 2*time.Second) || !waitProcessDead(grandchildPID, 2*time.Second) {
		_, _ = sibling.Stop(ctx, 100*time.Millisecond)
		t.Fatalf("expected target child (%d) and grandchild (%d) dead", childPID, grandchildPID)
	}
	if !isProcessAlive(uint32(sibling.PID())) {
		t.Fatalf("sibling PID %d must remain alive after target kill", sibling.PID())
	}

	// Send secret-bearing message as agent; log output must redact the secret.
	rec, err := sibling.SendMessage(ctx, "agent-z", SenderRoleAgent, "token=super-secret-token-value")
	if err != nil {
		_, _ = sibling.Stop(ctx, 100*time.Millisecond)
		t.Fatalf("sibling.SendMessage: %v", err)
	}
	if rec.Sender != "agent-z" || rec.SenderRole != SenderRoleAgent || rec.DeliveryMode != DeliveryImmediate {
		t.Fatalf("unexpected message record: %+v", rec)
	}
	sibLog := waitLogContains(t, sibling.LogPath(), "SIBLING_ECHO:", 2*time.Second)
	if strings.Contains(sibLog, "super-secret-token-value") {
		t.Fatalf("secret leaked into session log: %q", sibLog)
	}
	if !strings.Contains(sibLog, "agent-z") || !strings.Contains(sibLog, "not the owner") {
		t.Fatalf("expected sender framing in sibling log, got %q", sibLog)
	}

	sibInfo, err := sibling.Stop(ctx, 2*time.Second)
	if err != nil {
		t.Fatalf("sibling.Stop: %v", err)
	}
	if sibInfo.State != StateEnded || sibInfo.StopReason != "stopped" || sibInfo.ExitCode == nil || *sibInfo.ExitCode != 0 {
		t.Fatalf("unexpected sibling stop info: %+v", sibInfo)
	}
	msgs := sibling.Messages()
	if len(msgs) != 1 || msgs[0].Sender != "agent-z" || msgs[0].SenderRole != SenderRoleAgent {
		t.Fatalf("unexpected recorded messages: %+v", msgs)
	}
}

func TestManagedSession_AllFourProtocolsEndToEnd(t *testing.T) {
	cases := []struct {
		name      string
		helper    string
		proto     Protocol
		extraArgs []string
		wantInt   bool
		wantEcho  string
	}{
		{
			name:      "claude",
			helper:    "claude-fake",
			proto:     ProtocolClaudeStreamJSON,
			extraArgs: []string{"--session-id", "e2e-claude-1", "--replay-user-messages"},
			wantInt:   true,
			wantEcho:  "REPLY:",
		},
		{
			name:     "codex",
			helper:   "codex-fake",
			proto:    ProtocolCodexAppServer,
			wantInt:  true,
			wantEcho: "REPLY:",
		},
		{
			name:     "acp",
			helper:   "acp-fake",
			proto:    ProtocolACPStdio,
			wantInt:  true,
			wantEcho: "REPLY:",
		},
		{
			name:     "raw",
			helper:   "raw-fake",
			proto:    ProtocolRawStdio,
			wantInt:  false,
			wantEcho: "ECHO:",
		},
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			dir := t.TempDir()
			ctx := context.Background()
			start := ValidatedStart{
				Profile:    helperProfile(tc.helper, tc.proto, tc.extraArgs...),
				Cwd:        dir,
				Prompt:     "hello-initial",
				Title:      "e2e-" + tc.name,
				AllowedEnv: map[string]string{helperEnvVar: tc.helper},
			}
			sess, err := StartManagedSession(ctx, start, SessionOptions{
				SessionID:       "sess-e2e-" + tc.name,
				SessionsDir:     dir,
				BaseEnv:         []string{},
				StartSender:     "lead-agent",
				StartSenderRole: SenderRoleAgent,
				StopGrace:       2 * time.Second,
			})
			if err != nil {
				t.Fatalf("StartManagedSession(%s): %v", tc.name, err)
			}

			logText := waitLogContains(t, sess.LogPath(), tc.wantEcho, 2*time.Second)
			if !strings.Contains(logText, "lead-agent") || !strings.Contains(logText, "not the owner") {
				_, _ = sess.Stop(ctx, 200*time.Millisecond)
				t.Fatalf("expected agent framing in log, got %q", logText)
			}

			supported, err := sess.Interrupt(ctx)
			if supported != tc.wantInt || err != nil {
				_, _ = sess.Stop(ctx, 200*time.Millisecond)
				t.Fatalf("Interrupt(%s): supported=%v (want %v) err=%v", tc.name, supported, tc.wantInt, err)
			}

			info, err := sess.Stop(ctx, 2*time.Second)
			if err != nil {
				t.Fatalf("Stop(%s): %v", tc.name, err)
			}
			if info.State != StateEnded || info.ExitCode == nil || *info.ExitCode != 0 || info.StopReason != "stopped" {
				t.Fatalf("unexpected stop info for %s: %+v", tc.name, info)
			}
		})
	}
}
