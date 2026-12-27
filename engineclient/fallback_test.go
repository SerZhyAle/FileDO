package engineclient

import (
	"errors"
	"fmt"
	"os"
	"strings"
	"syscall"
	"testing"
)

func TestShouldFallback(t *testing.T) {
	allowed := []FallbackKind{
		FallbackMissingExecutable,
		FallbackMissingCarriedMarker,
		FallbackBlockedOrQuarantined,
		FallbackStartFailed,
		FallbackUnsupportedVerbOrOption,
		FallbackInvalidOutput,
		FallbackEngineCrashBeforeMutation,
	}
	for _, k := range allowed {
		if !ShouldFallback(k) || !k.IsFallback() {
			t.Errorf("expected %q to allow fallback", k)
		}
	}
	disallowed := []FallbackKind{
		FallbackNone,
		FallbackKind("target-missing"),
		FallbackKind("file-in-use"),
		FallbackKind("SomethingElse"),
	}
	for _, k := range disallowed {
		if ShouldFallback(k) || k.IsFallback() {
			t.Errorf("expected %q NOT to allow fallback", k)
		}
	}
}

func TestClassifyStartError(t *testing.T) {
	cases := []struct {
		name string
		err  error
		want FallbackKind
	}{
		{"nil", nil, FallbackNone},
		{"os.ErrNotExist", fmt.Errorf("wrap: %w", os.ErrNotExist), FallbackMissingExecutable},
		{"errno 2 file not found", syscall.Errno(2), FallbackMissingExecutable},
		{"errno 3 path not found", syscall.Errno(3), FallbackMissingExecutable},
		{"os.ErrPermission", fmt.Errorf("wrap: %w", os.ErrPermission), FallbackBlockedOrQuarantined},
		{"errno 5 access denied", syscall.Errno(5), FallbackBlockedOrQuarantined},
		{"errno 225 virus infected", syscall.Errno(225), FallbackBlockedOrQuarantined},
		{"errno 226 virus deleted", syscall.Errno(226), FallbackBlockedOrQuarantined},
		{"errno 740 elevation required", syscall.Errno(740), FallbackBlockedOrQuarantined},
		{"errno 786 safer policy", syscall.Errno(786), FallbackBlockedOrQuarantined},
		{"errno 1260 app locker", syscall.Errno(1260), FallbackBlockedOrQuarantined},
		{"errno 193 bad exe format", syscall.Errno(193), FallbackStartFailed},
		{"errno 216 arch mismatch", syscall.Errno(216), FallbackStartFailed},
		{"generic error", errors.New("boom"), FallbackStartFailed},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			if got := ClassifyStartError(tc.err); got != tc.want {
				t.Fatalf("ClassifyStartError(%v) = %q, want %q", tc.err, got, tc.want)
			}
		})
	}
}

func TestClassifyOutcome_E3FallbackBoundaryMatrix(t *testing.T) {
	// Every structured operational failure must return AllowFallback=false, Operational=true.
	operational := []struct {
		name string
		out  OutcomeSummary
	}{
		{"target-missing 11", OutcomeSummary{ExitCode: 11, Reason: "target-missing", Status: "refused", Verdict: VerdictNotProven}},
		{"file-in-use 2", OutcomeSummary{ExitCode: 2, Reason: "file-in-use", Status: "failed", Verdict: VerdictNotProven}},
		{"volume-full 13", OutcomeSummary{ExitCode: 13, Reason: "volume-full", Status: "failed", Verdict: VerdictNotProven}},
		{"access-denied 12", OutcomeSummary{ExitCode: 12, Reason: "access-denied", Status: "refused", Verdict: VerdictNotProven}},
		{"permission 12", OutcomeSummary{ExitCode: 12, Reason: "permission", Status: "refused", Verdict: VerdictNotProven}},
		{"protected-target 12", OutcomeSummary{ExitCode: 12, Reason: "protected-target", Status: "refused", Verdict: VerdictNotProven}},
		{"exists 10", OutcomeSummary{ExitCode: 10, Reason: "exists", Status: "refused", Verdict: VerdictNotProven}},
		{"exists 11", OutcomeSummary{ExitCode: 11, Reason: "exists", Status: "refused", Verdict: VerdictNotProven}},
		{"conflict 10", OutcomeSummary{ExitCode: 10, Reason: "conflict", Status: "refused", Verdict: VerdictNotProven}},
		{"already_exists 10", OutcomeSummary{ExitCode: 10, Reason: "already_exists", Status: "refused", Verdict: VerdictNotProven}},
		{"destination_exists 10", OutcomeSummary{ExitCode: 10, Reason: "destination_exists", Status: "refused", Verdict: VerdictNotProven}},
		{"cancelled 16", OutcomeSummary{ExitCode: 16, Reason: "cancelled", Status: "stopped", Verdict: VerdictStopped}},
		{"stopped 16", OutcomeSummary{ExitCode: 16, Reason: "stopped", Status: "stopped", Verdict: VerdictStopped}},
		{"container 20 with reason", OutcomeSummary{ExitCode: 20, Reason: "credential-or-tamper", Verdict: VerdictFailed}},
		{"container 21 with reason", OutcomeSummary{ExitCode: 21, Reason: "damaged", Verdict: VerdictFailed}},
		{"container 22 with reason", OutcomeSummary{ExitCode: 22, Reason: "unsupported", Verdict: VerdictNotProven}},
		{"container 23 with reason", OutcomeSummary{ExitCode: 23, Reason: "transport-unavailable", Verdict: VerdictNotProven}},
		{"container 24 with reason", OutcomeSummary{ExitCode: 24, Reason: "container-busy", Verdict: VerdictNotProven}},
		{"container 20 without reason", OutcomeSummary{ExitCode: 20}},
		{"container 21 without reason", OutcomeSummary{ExitCode: 21}},
		{"container 22 without reason", OutcomeSummary{ExitCode: 22}},
		{"container 23 without reason", OutcomeSummary{ExitCode: 23}},
		{"container 24 without reason", OutcomeSummary{ExitCode: 24}},
		{"exit 1 defect", OutcomeSummary{ExitCode: 1, Status: "failed", Verdict: VerdictFailed}},
		{"exit 2 structured", OutcomeSummary{ExitCode: 2, Status: "failed", Verdict: VerdictNotProven}},
		{"case-insensitive token", OutcomeSummary{ExitCode: 2, Reason: " FILE-IN-USE "}},
	}
	for _, tc := range operational {
		t.Run(tc.name, func(t *testing.T) {
			d := ClassifyOutcome(tc.out, nil, false)
			if d.AllowFallback || !d.Operational || d.Kind != FallbackNone {
				t.Fatalf("got %+v, want AllowFallback=false Operational=true Kind=\"\"", d)
			}
			if !IsOperationalFailure(tc.out) {
				t.Fatalf("IsOperationalFailure returned false for %+v", tc.out)
			}
		})
	}

	// Success is neither operational failure nor fallback.
	okDec := ClassifyOutcome(OutcomeSummary{ExitCode: 0, Status: "done", Verdict: VerdictDone}, nil, false)
	if okDec.AllowFallback || okDec.Operational || okDec.Kind != FallbackNone {
		t.Fatalf("exit 0 got %+v, want no fallback and not operational", okDec)
	}

	// Engine/transport failures must allow fallback with the exact FallbackKind.
	fallbacks := []struct {
		name    string
		out     OutcomeSummary
		parseEr error
		crashed bool
		want    FallbackKind
	}{
		{"invalid output", OutcomeSummary{}, errors.New("bad json"), false, FallbackInvalidOutput},
		{"crash with parse error", OutcomeSummary{}, errors.New("eof"), true, FallbackEngineCrashBeforeMutation},
		{"crash unstructured exit", OutcomeSummary{ExitCode: 3}, nil, true, FallbackEngineCrashBeforeMutation},
		{"unstructured exit", OutcomeSummary{ExitCode: 3}, nil, false, FallbackInvalidOutput},
		{"unknown-verb", OutcomeSummary{ExitCode: 10, Reason: "unknown-verb"}, nil, false, FallbackUnsupportedVerbOrOption},
		{"unsupported-verb", OutcomeSummary{ExitCode: 10, Reason: "unsupported-verb"}, nil, false, FallbackUnsupportedVerbOrOption},
		{"unsupported-json", OutcomeSummary{ExitCode: 10, Reason: "unsupported-json"}, nil, false, FallbackUnsupportedVerbOrOption},
	}
	for _, tc := range fallbacks {
		t.Run(tc.name, func(t *testing.T) {
			d := ClassifyOutcome(tc.out, tc.parseEr, tc.crashed)
			if !d.AllowFallback || d.Kind != tc.want {
				t.Fatalf("got %+v, want AllowFallback=true Kind=%q", d, tc.want)
			}
		})
	}
}

func TestSafeDiagnosticsDoNotLeakPathsOrSecrets(t *testing.T) {
	fe := &FallbackError{
		Kind: FallbackStartFailed,
		Verb: "copy",
		Code: `C:\Users\SecretUser\file.txt`,
		Err:  errors.New(`open C:\Users\SecretUser\password.txt: access denied`),
	}
	msg := fe.Error()
	if strings.Contains(msg, "SecretUser") || strings.Contains(msg, "password") || strings.Contains(msg, `\`) {
		t.Fatalf("FallbackError leaked sensitive text: %q", msg)
	}
	if got, ok := FallbackKindOf(fmt.Errorf("wrapped: %w", fe)); !ok || got != FallbackStartFailed {
		t.Fatalf("FallbackKindOf got (%q, %v), want (%q, true)", got, ok, FallbackStartFailed)
	}

	rec := DiagnosticRecord{
		Verb:         "copy",
		Source:       SourceSharedPath,
		FallbackKind: FallbackNone,
		ExitCode:     2,
		Code:         `C:\Private\doc.pdf`,
	}
	safe := rec.SafeString()
	if strings.Contains(safe, "Private") || strings.Contains(safe, "doc.pdf") || strings.Contains(safe, "reason=") {
		t.Fatalf("DiagnosticRecord leaked unsafe token: %q", safe)
	}
	if !strings.Contains(safe, "verb=copy") || !strings.Contains(safe, "source=shared-path") || !strings.Contains(safe, "exitCode=2") {
		t.Fatalf("DiagnosticRecord missing safe tokens: %q", safe)
	}
	if got := SanitizeDiagnosticToken("file-in-use"); got != "file-in-use" {
		t.Fatalf("expected valid token kept, got %q", got)
	}
	if got := SanitizeDiagnosticToken("has space"); got != "" {
		t.Fatalf("expected whitespace rejected, got %q", got)
	}
	if got := SanitizeDiagnosticToken(strings.Repeat("a", 65)); got != "" {
		t.Fatalf("expected >64 chars rejected, got %q", got)
	}
}
