package structdata

import (
	"bytes"
	"errors"
	"math"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"filedo/fsx"

	"golang.org/x/sys/windows"
)

func TestPlanPatchDryRunAndValidationRefusals(t *testing.T) {
	dir := t.TempDir()

	// Dry-run does not modify disk.
	jsonPath := filepath.Join(dir, "app.json")
	orig := []byte("{\r\n  \"name\": \"old\",\r\n  \"count\": 1\r\n}\r\n")
	if err := os.WriteFile(jsonPath, orig, 0o644); err != nil {
		t.Fatal(err)
	}
	plan, err := PlanPatch(jsonPath, "", "", []PatchOp{{Kind: "set", Path: "name", Value: "new", ForceString: true}})
	if err != nil {
		t.Fatal(err)
	}
	if !plan.Changed || plan.OpsApplied != 1 || plan.Format != FormatJSON || len(plan.Hunks) == 0 {
		t.Fatalf("unexpected plan: changed=%v ops=%d format=%q hunks=%d", plan.Changed, plan.OpsApplied, plan.Format, len(plan.Hunks))
	}
	if after, err := os.ReadFile(jsonPath); err != nil || !bytes.Equal(after, orig) {
		t.Fatalf("dry-run modified disk: %q err=%v", after, err)
	}
	diff := FormatDiff(plan.Hunks)
	if !strings.Contains(diff, `-  "name": "old",`) || !strings.Contains(diff, `+  "name": "new",`) {
		t.Fatalf("unexpected diff:\n%s", diff)
	}

	// Empty file refused.
	emptyPath := filepath.Join(dir, "empty.json")
	if err := os.WriteFile(emptyPath, nil, 0o644); err != nil {
		t.Fatal(err)
	}
	if _, err := PlanPatch(emptyPath, "", "", []PatchOp{{Kind: "set", Path: "a", Value: "1"}}); !errors.Is(err, ErrEmptyFile) {
		t.Fatalf("empty: got %v, want ErrEmptyFile", err)
	}

	// Malformed JSON, XML, and INI refused leaving files untouched.
	for name, tc := range map[string]struct {
		file string
		raw  []byte
		path string
	}{
		"json": {"bad.json", []byte("{\"a\": }"), "a"},
		"xml":  {"bad.xml", []byte("<root><open></root>"), "open"},
		"ini":  {"bad.ini", []byte("[unclosed\r\na=1\r\n"), "a"},
	} {
		p := filepath.Join(dir, tc.file)
		if err := os.WriteFile(p, tc.raw, 0o644); err != nil {
			t.Fatal(err)
		}
		var syn *SyntaxError
		if _, err := PlanPatch(p, "", "", []PatchOp{{Kind: "set", Path: tc.path, Value: "x"}}); !errors.As(err, &syn) {
			t.Fatalf("%s malformed: got %v, want *SyntaxError", name, err)
		}
		if got, err := os.ReadFile(p); err != nil || !bytes.Equal(got, tc.raw) {
			t.Fatalf("%s malformed file changed: %q err=%v", name, got, err)
		}
	}

	// Binary content and non-text extension refused.
	binPath := filepath.Join(dir, "bin.json")
	binRaw := []byte{0x7b, 0x00, 0x7d}
	if err := os.WriteFile(binPath, binRaw, 0o644); err != nil {
		t.Fatal(err)
	}
	var binErr *BinaryError
	if _, err := PlanPatch(binPath, "", "", []PatchOp{{Kind: "set", Path: "a", Value: "1"}}); !errors.As(err, &binErr) {
		t.Fatalf("binary: got %v, want *BinaryError", err)
	}
	if got, _ := os.ReadFile(binPath); !bytes.Equal(got, binRaw) {
		t.Fatalf("binary file modified")
	}

	exePath := filepath.Join(dir, "tool.exe")
	if _, err := PlanPatch(exePath, FormatJSON, "", []PatchOp{{Kind: "set", Path: "a", Value: "1"}}); !errors.As(err, &binErr) {
		t.Fatalf("non-text ext: got %v, want *BinaryError", err)
	}

	// JSONL refused cleanly.
	jsonlPath := filepath.Join(dir, "log.jsonl")
	if err := os.WriteFile(jsonlPath, []byte("{\"a\":1}\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	if _, err := PlanPatch(jsonlPath, "", "", []PatchOp{{Kind: "set", Path: "a", Value: "2"}}); err == nil || !strings.Contains(err.Error(), "data append") {
		t.Fatalf("jsonl: got %v", err)
	}

	// Invalid op kind and empty ops refused.
	if _, err := PlanPatch(jsonPath, "", "", nil); err == nil {
		t.Fatalf("empty ops passed")
	}
	if _, err := PlanPatch(jsonPath, "", "", []PatchOp{{Kind: "merge", Path: "a", Value: "1"}}); err == nil {
		t.Fatalf("bad op kind passed")
	}
}

func TestPlanPatchLockedFileRefused(t *testing.T) {
	dir := t.TempDir()
	path := filepath.Join(dir, "locked.json")
	raw := []byte("{\"a\": 1}\n")
	if err := os.WriteFile(path, raw, 0o644); err != nil {
		t.Fatal(err)
	}

	// Case 1: exclusive sharing lock (share mode 0).
	name, err := windows.UTF16PtrFromString(fsx.LongPath(path))
	if err != nil {
		t.Fatal(err)
	}
	h, err := windows.CreateFile(name, windows.GENERIC_READ|windows.GENERIC_WRITE, 0, nil, windows.OPEN_EXISTING, windows.FILE_ATTRIBUTE_NORMAL, 0)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := PlanPatch(path, "", "", []PatchOp{{Kind: "set", Path: "a", Value: "2"}}); !errors.Is(err, ErrLocked) {
		windows.CloseHandle(h)
		t.Fatalf("share lock: got %v, want ErrLocked", err)
	}
	windows.CloseHandle(h)

	// Case 2: exclusive byte-range lock via LockFileEx.
	h2, err := windows.CreateFile(name, windows.GENERIC_READ|windows.GENERIC_WRITE, windows.FILE_SHARE_READ|windows.FILE_SHARE_WRITE, nil, windows.OPEN_EXISTING, windows.FILE_ATTRIBUTE_NORMAL, 0)
	if err != nil {
		t.Fatal(err)
	}
	var ov windows.Overlapped
	if err := windows.LockFileEx(h2, windows.LOCKFILE_EXCLUSIVE_LOCK|windows.LOCKFILE_FAIL_IMMEDIATELY, 0, math.MaxUint32, math.MaxUint32, &ov); err != nil {
		windows.CloseHandle(h2)
		t.Fatal(err)
	}
	if _, err := PlanPatch(path, "", "", []PatchOp{{Kind: "set", Path: "a", Value: "2"}}); !errors.Is(err, ErrLocked) {
		_ = windows.UnlockFileEx(h2, 0, math.MaxUint32, math.MaxUint32, &ov)
		windows.CloseHandle(h2)
		t.Fatalf("byte-range lock: got %v, want ErrLocked", err)
	}
	_ = windows.UnlockFileEx(h2, 0, math.MaxUint32, math.MaxUint32, &ov)
	windows.CloseHandle(h2)

	if got, _ := os.ReadFile(path); !bytes.Equal(got, raw) {
		t.Fatalf("locked file changed: %q", got)
	}
}

func TestApplyPatchCommitHookAndPartialCleanup(t *testing.T) {
	dir := t.TempDir()
	path := filepath.Join(dir, "cfg.ini")
	orig := []byte("[app]\r\nmode=dev\r\n")
	if err := os.WriteFile(path, orig, 0o644); err != nil {
		t.Fatal(err)
	}
	plan, err := PlanPatch(path, "", "", []PatchOp{{Kind: "set", Path: "app.mode", Value: "prod"}})
	if err != nil {
		t.Fatal(err)
	}

	partialsFor := func(p string) []string {
		left, gerr := filepath.Glob(p + "*" + fsx.PartialSuffix)
		if gerr != nil {
			t.Fatal(gerr)
		}
		return left
	}

	// Simulated commit hook failure must abort, delete .filedo-partial, and keep original bytes.
	sentinel := errors.New("simulated undo journal failure")
	var seenOrig, seenNew []byte
	err = ApplyPatch(path, plan, func(origBytes, newBytes []byte) error {
		seenOrig = bytes.Clone(origBytes)
		seenNew = bytes.Clone(newBytes)
		if len(partialsFor(path)) != 1 {
			t.Errorf("expected 1 staged partial file during commit hook, got %v", partialsFor(path))
		}
		return sentinel
	})
	if !errors.Is(err, sentinel) {
		t.Fatalf("got %v, want %v", err, sentinel)
	}
	if !bytes.Equal(seenOrig, orig) || !bytes.Equal(seenNew, plan.NewContent) {
		t.Fatalf("commit hook saw wrong bytes: orig=%q new=%q", seenOrig, seenNew)
	}
	if left := partialsFor(path); len(left) > 0 {
		t.Fatalf(".filedo-partial leaked after commit error: %v", left)
	}
	if got, _ := os.ReadFile(path); !bytes.Equal(got, orig) {
		t.Fatalf("target modified on failed commit: %q", got)
	}

	// Successful commit replaces target and leaves no .filedo-partial behind.
	called := false
	if err := ApplyPatch(path, plan, func(origBytes, newBytes []byte) error {
		called = true
		if !bytes.Equal(origBytes, orig) {
			return errors.New("unexpected orig bytes")
		}
		return nil
	}); err != nil {
		t.Fatal(err)
	}
	if !called {
		t.Fatalf("commit hook not called")
	}
	if got, _ := os.ReadFile(path); !bytes.Equal(got, plan.NewContent) {
		t.Fatalf("target bytes mismatch: %q vs %q", got, plan.NewContent)
	}
	if left := partialsFor(path); len(left) > 0 {
		t.Fatalf(".filedo-partial remained after success: %v", left)
	}

	// No-op plan skips commit hook and leaves target untouched.
	noopPlan, err := PlanPatch(path, "", "", []PatchOp{{Kind: "set", Path: "app.mode", Value: "prod"}})
	if err != nil {
		t.Fatal(err)
	}
	if noopPlan.Changed || len(noopPlan.Hunks) != 0 {
		t.Fatalf("expected unchanged plan, got changed=%v hunks=%d", noopPlan.Changed, len(noopPlan.Hunks))
	}
	if err := ApplyPatch(path, noopPlan, func(_, _ []byte) error {
		return errors.New("should not run on no-op")
	}); err != nil {
		t.Fatalf("no-op apply failed: %v", err)
	}
}
