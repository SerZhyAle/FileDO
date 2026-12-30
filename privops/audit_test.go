package privops

import (
	"errors"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

func TestAuditRoundTripAndRedaction(t *testing.T) {
	dir := filepath.Join(t.TempDir(), AuditFolder)
	now := time.Date(2026, 12, 29, 10, 0, 0, 0, time.UTC)
	log, err := OpenAuditLog(dir, func() time.Time { return now })
	if err != nil {
		t.Fatalf("OpenAuditLog: %v", err)
	}

	secret := "SuperSecretValue123!"
	token := "ghp_1234567890abcdef1234567890"
	entry := AuditEntry{
		Category:      CategoryEnv,
		Action:        "set",
		CallerSID:     "S-1-5-21-1-2-3-1001",
		CallerProgram: "filedo.exe (1234)",
		Target:        "APP_TOKEN",
		Checksum:      strings.Repeat("a", 64),
		Summary:       "value=" + secret + " password=inlinepass bearer=" + token,
	}
	if err := log.WritePre(entry, secret); err != nil {
		t.Fatalf("WritePre: %v", err)
	}
	post := entry
	post.Outcome = OutcomeSucceeded
	post.RollbackID = "20261229T100000Z-0123456789abcdef"
	post.Summary = FormatMaskedArgs([]string{"--password", "argpass", "--token=" + token, "plain"}, "argpass")
	if err := log.WritePost(post, "argpass"); err != nil {
		t.Fatalf("WritePost: %v", err)
	}
	refused := entry
	refused.Summary = "switched off"
	if err := log.WriteRefused(refused); err != nil {
		t.Fatalf("WriteRefused: %v", err)
	}

	lines, damaged, err := ReadAudit(dir)
	if err != nil {
		t.Fatalf("ReadAudit: %v", err)
	}
	if damaged != 0 || len(lines) != 3 {
		t.Fatalf("ReadAudit = (%d lines, %d damaged), want (3, 0)", len(lines), damaged)
	}
	if lines[0].Phase != PhasePre || lines[0].Outcome != OutcomeAsked {
		t.Errorf("line 0 = %+v, want pre/asked", lines[0])
	}
	if lines[1].Phase != PhasePost || lines[1].RollbackID == "" {
		t.Errorf("line 1 = %+v, want post with rollbackId", lines[1])
	}
	if lines[2].Phase != PhaseRefused || lines[2].Outcome != OutcomeRefused {
		t.Errorf("line 2 = %+v, want refused/refused", lines[2])
	}

	raw, err := os.ReadFile(filepath.Join(dir, "20261229.jsonl"))
	if err != nil {
		t.Fatal(err)
	}
	text := string(raw)
	for _, leak := range []string{secret, "inlinepass", "argpass", token} {
		if strings.Contains(text, leak) {
			t.Errorf("audit file leaked secret %q: %s", leak, text)
		}
	}

	if got := MaskEnvValue("DB_PASSWORD", "topsecret"); got != "***" {
		t.Errorf("MaskEnvValue(DB_PASSWORD) = %q, want ***", got)
	}
	if got := MaskEnvValue("NORMAL_VAR", "hello"); got != "hello" {
		t.Errorf("MaskEnvValue(NORMAL_VAR) = %q, want hello", got)
	}
	if got := MaskEnvValue("NORMAL_VAR", token); got != "***" {
		t.Errorf("MaskEnvValue(NORMAL_VAR, token) = %q, want ***", got)
	}
}

func TestAuditFailClosedUnwritable(t *testing.T) {
	blocker := filepath.Join(t.TempDir(), "not-a-dir")
	if err := os.WriteFile(blocker, []byte("x"), 0o600); err != nil {
		t.Fatal(err)
	}
	log, _ := OpenAuditLog(blocker, func() time.Time { return time.Date(2026, 12, 29, 10, 0, 0, 0, time.UTC) })
	if err := log.WritePre(AuditEntry{Category: CategoryServices, Action: "restart"}); err == nil {
		t.Fatalf("WritePre succeeded on unwritable path, want error")
	}
}

func TestAuditLimitOverRolloverAndRetention(t *testing.T) {
	dir := filepath.Join(t.TempDir(), AuditFolder)
	now := time.Date(2026, 12, 29, 12, 0, 0, 0, time.UTC)
	log, err := OpenAuditLogWithLimit(dir, 360, func() time.Time { return now })
	if err != nil {
		t.Fatalf("OpenAuditLogWithLimit: %v", err)
	}

	// Plant one file older than 14 days and one inside retention.
	oldFile := filepath.Join(dir, "20261201.jsonl")
	keptFile := filepath.Join(dir, "20261220.jsonl")
	if err := os.WriteFile(oldFile, []byte("{}\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(keptFile, []byte(`{"t":"2026-12-20T00:00:00Z","phase":"pre"}`+"\n"), 0o600); err != nil {
		t.Fatal(err)
	}

	entry := AuditEntry{Category: CategoryServices, Action: "restart", Target: "spooler", Summary: strings.Repeat("x", 80)}
	if err := log.WritePre(entry); err != nil {
		t.Fatalf("first WritePre: %v", err)
	}
	if err := log.WritePre(entry); !errors.Is(err, ErrAuditLogFull) {
		t.Fatalf("second WritePre err = %v, want ErrAuditLogFull", err)
	}
	if err := log.WritePre(entry); !errors.Is(err, ErrAuditLogFull) {
		t.Fatalf("third WritePre err = %v, want ErrAuditLogFull", err)
	}

	if got := readOverCount(filepath.Join(dir, "20261229.over")); got != 2 {
		t.Fatalf("overflow count = %d, want 2", got)
	}

	// Advance to next day: tidy rolls over .over into next day's log and removes old files.
	now = now.Add(24 * time.Hour)
	if err := log.Tidy(); err != nil {
		t.Fatalf("Tidy next day: %v", err)
	}
	if _, err := os.Stat(oldFile); !errors.Is(err, os.ErrNotExist) {
		t.Errorf("expected old file %s to be deleted", oldFile)
	}
	if _, err := os.Stat(keptFile); err != nil {
		t.Errorf("expected kept file %s to remain: %v", keptFile, err)
	}
	if _, err := os.Stat(filepath.Join(dir, "20261229.over")); !errors.Is(err, os.ErrNotExist) {
		t.Errorf("expected prior-day .over file to be deleted after rollover")
	}

	entries, _, err := ReadAudit(dir)
	if err != nil {
		t.Fatalf("ReadAudit: %v", err)
	}
	foundRollover := false
	for _, e := range entries {
		if e.Phase == PhaseLogFull && e.Skipped == 2 {
			foundRollover = true
		}
	}
	if !foundRollover {
		t.Fatalf("expected rolled-over log-full entry with Skipped=2, got %+v", entries)
	}
}
