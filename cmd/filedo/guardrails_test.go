package main

import (
	"context"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

func TestGuardrails_ParseBytes(t *testing.T) {
	cases := []struct {
		in   string
		want int64
	}{
		{"1", 1},
		{"512", 512},
		{"1KB", 1024},
		{"1kb", 1024},
		{"1KiB", 1024},
		{"50MB", 50 * 1024 * 1024},
		{"2GB", 2 * 1024 * 1024 * 1024},
		{"1.5KB", 1536},
		{"100B", 100},
	}
	for _, tc := range cases {
		got, err := parseGuardBytes(tc.in)
		if err != nil {
			t.Errorf("parseGuardBytes(%q) unexpected error: %v", tc.in, err)
			continue
		}
		if got != tc.want {
			t.Errorf("parseGuardBytes(%q) = %d, want %d", tc.in, got, tc.want)
		}
	}
	for _, bad := range []string{"", "0", "-5", "0KB", "abc", "MB", "-10MB"} {
		if got, err := parseGuardBytes(bad); err == nil {
			t.Errorf("parseGuardBytes(%q) = %d, want error", bad, got)
		}
	}
}

func TestGuardrails_ParseDuration(t *testing.T) {
	cases := []struct {
		in   string
		want time.Duration
	}{
		{"500ms", 500 * time.Millisecond},
		{"30s", 30 * time.Second},
		{"1h30m", 90 * time.Minute},
		{"2.5", 2500 * time.Millisecond},
	}
	for _, tc := range cases {
		got, err := parseGuardDuration(tc.in)
		if err != nil {
			t.Errorf("parseGuardDuration(%q) unexpected error: %v", tc.in, err)
			continue
		}
		if got != tc.want {
			t.Errorf("parseGuardDuration(%q) = %v, want %v", tc.in, got, tc.want)
		}
	}
	for _, bad := range []string{"", "0", "0s", "-1s", "never"} {
		if got, err := parseGuardDuration(bad); err == nil {
			t.Errorf("parseGuardDuration(%q) = %v, want error", bad, got)
		}
	}
}

func TestGuardrails_ExtractFlags(t *testing.T) {
	filtered, caps, err := extractGuardrailFlags([]string{
		"copy", "src", "dst", "--max-files", "2", "--max-bytes=1KB", "--max-duration", "500ms", "--", "--max-files", "99",
	})
	if err != nil {
		t.Fatalf("extractGuardrailFlags failed: %v", err)
	}
	if caps.MaxFiles != 2 || caps.MaxBytes != 1024 || caps.MaxDuration != 500*time.Millisecond {
		t.Fatalf("unexpected caps: %+v", caps)
	}
	want := []string{"copy", "src", "dst", "--", "--max-files", "99"}
	if strings.Join(filtered, "|") != strings.Join(want, "|") {
		t.Fatalf("filtered = %v, want %v", filtered, want)
	}

	if _, _, err := extractGuardrailFlags([]string{"delete", "a", "--max-files"}); err == nil {
		t.Fatal("expected error for missing --max-files value")
	}
	if _, _, err := extractGuardrailFlags([]string{"delete", "a", "--max-files=0"}); err == nil {
		t.Fatal("expected error for zero --max-files")
	}
	if _, _, err := extractGuardrailFlags([]string{"delete", "a", "--max-bytes=0"}); err == nil {
		t.Fatal("expected error for zero --max-bytes")
	}
}

func TestGuardrails_PreflightRefusal(t *testing.T) {
	if err := refuseGuardrailPreflight("delete", 4, 4096, guardrailCaps{}); err != nil {
		t.Fatalf("zero caps must pass, got %v", err)
	}
	if err := refuseGuardrailPreflight("delete", 2, 1024, guardrailCaps{MaxFiles: 2, MaxBytes: 1024}); err != nil {
		t.Fatalf("exact cap boundary must pass, got %v", err)
	}
	err := refuseGuardrailPreflight("delete", 4, 2048, guardrailCaps{MaxFiles: 2})
	if err == nil {
		t.Fatal("expected refusal when 4 > 2")
	}
	if code := failureExitCode(err); code != 10 {
		t.Fatalf("exit code = %d, want 10 (err=%v)", code, err)
	}
	if !strings.Contains(err.Error(), "4 file(s) matched") || !strings.Contains(err.Error(), "--max-files 2") {
		t.Fatalf("unexpected refusal message: %v", err)
	}

	err = refuseGuardrailPreflight("copy", 1, 2048, guardrailCaps{MaxBytes: 1024})
	if err == nil {
		t.Fatal("expected refusal when 2048 > 1024")
	}
	if code := failureExitCode(err); code != 10 {
		t.Fatalf("exit code = %d, want 10 (err=%v)", code, err)
	}
}

func TestGuardrails_CountTree(t *testing.T) {
	dir := t.TempDir()
	for i := 0; i < 4; i++ {
		p := filepath.Join(dir, string(rune('a'+i))+".txt")
		if err := os.WriteFile(p, make([]byte, 256), 0o600); err != nil {
			t.Fatal(err)
		}
	}
	files, bytes, err := countGuardTree(dir)
	if err != nil {
		t.Fatalf("countGuardTree failed: %v", err)
	}
	if files != 4 || bytes != 1024 {
		t.Fatalf("got files=%d bytes=%d, want 4, 1024", files, bytes)
	}

	oneFile := filepath.Join(dir, "a.txt")
	f1, b1, err := countGuardTree(oneFile)
	if err != nil || f1 != 1 || b1 != 256 {
		t.Fatalf("single file: got (%d, %d, %v), want (1, 256, nil)", f1, b1, err)
	}
}

func TestGuardrails_DurationBudgetLifecycle(t *testing.T) {
	restore := armGuardBudget(context.Background(), 20*time.Millisecond)
	defer restore()

	if !guardTimeBudgetArmed() {
		t.Fatal("expected budget to be armed")
	}
	ctx := guardBudgetContext(context.Background())
	select {
	case <-ctx.Done():
	case <-time.After(500 * time.Millisecond):
		t.Fatal("guardBudgetContext did not cancel when --max-duration elapsed")
	}
	if !guardTimeBudgetExpired() {
		t.Fatal("expected guardTimeBudgetExpired to be true after deadline")
	}
	if !guardBudgetStop()() {
		t.Fatal("expected guardBudgetStop to report true after deadline")
	}
	berr := guardBudgetErr("hashed 3 of 10 file(s)")
	if !strings.Contains(berr.Error(), "--max-duration") || !strings.Contains(berr.Error(), "hashed 3 of 10 file(s)") {
		t.Fatalf("unexpected guardBudgetErr: %v", berr)
	}
	if code := failureExitCode(berr); code != 2 {
		t.Fatalf("guardBudgetErr exit code = %d, want 2", code)
	}
}

func TestGuardrails_UnsupportedRefusal(t *testing.T) {
	if err := refuseUnsupportedGuardrails("info", guardrailCaps{MaxFiles: 2}); err == nil {
		t.Fatal("expected info to refuse --max-files")
	}
	if err := refuseUnsupportedGuardrails("batch", guardrailCaps{MaxFiles: 2}); err == nil {
		t.Fatal("expected batch to refuse --max-files")
	}
	if err := refuseUnsupportedGuardrails("batch", guardrailCaps{MaxDuration: time.Second}); err != nil {
		t.Fatalf("expected batch to accept --max-duration, got %v", err)
	}
	if err := refuseUnsupportedGuardrails("delete", guardrailCaps{MaxFiles: 2, MaxBytes: 1024}); err != nil {
		t.Fatalf("expected delete to accept scope caps, got %v", err)
	}
	if err := refuseUnsupportedGuardrails("delete", guardrailCaps{MaxDuration: time.Second}); err == nil {
		t.Fatal("expected delete to refuse --max-duration")
	}
}

func TestGuardrails_PruneKeepsMaxFiles(t *testing.T) {
	for _, verb := range []string{"prune", "retention"} {
		filtered, caps, err := extractGuardrailFlags([]string{verb, "logs", "--max-files", "5", "--max-bytes", "1KB", "--max-duration", "2s"})
		if err != nil {
			t.Fatalf("%s: unexpected error: %v", verb, err)
		}
		if caps.MaxFiles != 0 || caps.MaxBytes != 1024 || caps.MaxDuration != 2*time.Second {
			t.Fatalf("%s: unexpected caps: %+v", verb, caps)
		}
		want := []string{verb, "logs", "--max-files", "5"}
		if strings.Join(filtered, "|") != strings.Join(want, "|") {
			t.Fatalf("%s: filtered=%v want %v", verb, filtered, want)
		}

		filteredEq, capsEq, err := extractGuardrailFlags([]string{verb, "logs", "--max-files=0"})
		if err != nil {
			t.Fatalf("%s inline zero: unexpected error: %v", verb, err)
		}
		if capsEq.MaxFiles != 0 || strings.Join(filteredEq, "|") != verb+"|logs|--max-files=0" {
			t.Fatalf("%s inline zero: caps=%+v filtered=%v", verb, capsEq, filteredEq)
		}
	}

	filteredDel, capsDel, err := extractGuardrailFlags([]string{"delete", "logs", "--max-files", "5"})
	if err != nil || capsDel.MaxFiles != 5 || strings.Join(filteredDel, "|") != "delete|logs" {
		t.Fatalf("delete: err=%v caps=%+v filtered=%v", err, capsDel, filteredDel)
	}
}
