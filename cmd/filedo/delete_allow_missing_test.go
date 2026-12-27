//go:build windows

package main

import (
	"os"
	"path/filepath"
	"testing"
)

func TestDelete_AllowMissingAndAliases(t *testing.T) {
	work, _ := setupUndoTestEnv(t)
	missing := filepath.Join(work, "nope.txt")

	// Default behavior stays exit 11 on missing targets.
	if _, raw, code := runJSONDispatch(t, "delete", missing, "--yes", "--json"); code != 11 {
		t.Fatalf("default delete missing: want exit 11, got %d (%s)", code, raw)
	}

	for _, flag := range []string{"--allow-missing", "--if-exists", "--ignore-missing"} {
		ans, raw, code := runJSONDispatch(t, "delete", missing, flag, "--yes", "--json")
		if code != 0 {
			t.Fatalf("delete %s missing: code=%d raw=%s", flag, code, raw)
		}
		if got := int(ans.Numbers["skippedMissing"].(float64)); got != 1 {
			t.Fatalf("delete %s: skippedMissing=%d, want 1 (%s)", flag, got, raw)
		}
		if len(ans.Items) != 1 || ans.Items[0].Kind != "skippedMissing" {
			t.Fatalf("delete %s: items=%+v, want one skippedMissing (%s)", flag, ans.Items, raw)
		}
	}

	// Mixed present + missing reports both deleted and skippedMissing items.
	present := filepath.Join(work, "present.txt")
	if err := os.WriteFile(present, []byte("hello"), 0o644); err != nil {
		t.Fatal(err)
	}
	ans, raw, code := runJSONDispatch(t, "delete", present, missing, "--allow-missing", "--yes", "--json")
	if code != 0 {
		t.Fatalf("delete mixed: code=%d raw=%s", code, raw)
	}
	if _, err := os.Stat(present); !os.IsNotExist(err) {
		t.Fatalf("present file still exists: %v", err)
	}
	kinds := map[string]int{}
	for _, it := range ans.Items {
		kinds[it.Kind]++
	}
	if kinds["deleted"] != 1 || kinds["skippedMissing"] != 1 {
		t.Fatalf("mixed items=%+v, want deleted=1 and skippedMissing=1 (%s)", ans.Items, raw)
	}

	// Empty glob succeeds with --allow-missing and skips cleanly.
	mask := filepath.Join(work, "*.doesnotexist")
	ans, raw, code = runJSONDispatch(t, "delete", mask, "--allow-missing", "--yes", "--json")
	if code != 0 || int(ans.Numbers["skippedMissing"].(float64)) != 1 {
		t.Fatalf("delete empty glob --allow-missing: code=%d raw=%s", code, raw)
	}
}

func TestDelete_ContentsOnlyAndUndo(t *testing.T) {
	work, _ := setupUndoTestEnv(t)
	stage := filepath.Join(work, "stage")
	sub := filepath.Join(stage, "sub")
	if err := os.MkdirAll(sub, 0o755); err != nil {
		t.Fatal(err)
	}
	f1 := filepath.Join(stage, "a.txt")
	f2 := filepath.Join(sub, "b.txt")
	if err := os.WriteFile(f1, []byte("one"), 0o644); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(f2, []byte("two"), 0o644); err != nil {
		t.Fatal(err)
	}

	// Dry run leaves children intact.
	ans, raw, code := runJSONDispatch(t, "delete", stage, "--contents-only", "--dry-run", "--json")
	if code != 0 {
		t.Fatalf("dry-run contents-only: code=%d raw=%s", code, raw)
	}
	if _, err := os.Stat(f1); err != nil {
		t.Fatalf("dry-run removed file: %v", err)
	}

	// Undoable contents-only removes children and keeps the stage folder itself.
	ans, raw, code = runJSONDispatch(t, "delete", stage, "--contents-only", "--yes", "--json")
	if code != 0 {
		t.Fatalf("contents-only undoable: code=%d raw=%s", code, raw)
	}
	if info, err := os.Stat(stage); err != nil || !info.IsDir() {
		t.Fatalf("stage folder must remain: err=%v info=%v", err, info)
	}
	entries, err := os.ReadDir(stage)
	if err != nil || len(entries) != 0 {
		t.Fatalf("stage folder must be empty: err=%v entries=%v", err, entries)
	}
	runID := int64(ans.Numbers["runId"].(float64))
	if runID <= 0 {
		t.Fatalf("expected undo runId > 0, got %s", raw)
	}

	// Undo restores children right back into the untouched stage folder.
	if _, uRaw, uCode := runJSONDispatch(t, "undo", itoa64(runID), "--json"); uCode != 0 {
		t.Fatalf("undo failed: %d (%s)", uCode, uRaw)
	}
	if _, err := os.Stat(f1); err != nil {
		t.Fatalf("expected %s restored: %v", f1, err)
	}
	if _, err := os.Stat(f2); err != nil {
		t.Fatalf("expected %s restored: %v", f2, err)
	}

	// Permanent contents-only removes children without undo.
	ans, raw, code = runJSONDispatch(t, "delete", stage, "--contents-only", "--yes", "--permanent", "--json")
	if code != 0 {
		t.Fatalf("contents-only permanent: code=%d raw=%s", code, raw)
	}
	if entries, err := os.ReadDir(stage); err != nil || len(entries) != 0 {
		t.Fatalf("stage folder must be empty after permanent contents-only: err=%v entries=%v", err, entries)
	}

	// Already-empty folder succeeds with 0 deleted.
	if _, raw, code = runJSONDispatch(t, "delete", stage, "--contents-only", "--yes", "--json"); code != 0 {
		t.Fatalf("contents-only empty folder: code=%d raw=%s", code, raw)
	}

	// Missing folder with --contents-only --allow-missing skips cleanly.
	missingStage := filepath.Join(work, "missing-stage")
	ans, raw, code = runJSONDispatch(t, "delete", missingStage, "--contents-only", "--allow-missing", "--yes", "--json")
	if code != 0 || int(ans.Numbers["skippedMissing"].(float64)) != 1 {
		t.Fatalf("contents-only allow-missing: code=%d raw=%s", code, raw)
	}

	// --contents-only refuses files and --empty-only combo.
	someFile := filepath.Join(work, "plain.txt")
	if err := os.WriteFile(someFile, []byte("x"), 0o644); err != nil {
		t.Fatal(err)
	}
	if _, raw, code = runJSONDispatch(t, "delete", someFile, "--contents-only", "--yes", "--json"); code != 10 {
		t.Fatalf("contents-only on file: want exit 10, got %d (%s)", code, raw)
	}
	if _, raw, code = runJSONDispatch(t, "delete", stage, "--contents-only", "--empty-only", "--yes", "--json"); code != 10 {
		t.Fatalf("contents-only + empty-only: want exit 10, got %d (%s)", code, raw)
	}
}

func TestDelete_SafetyChecksNeverBypassed(t *testing.T) {
	_, _ = setupUndoTestEnv(t)

	// Drive root refused even with --allow-missing / --contents-only / --yes.
	for _, args := range [][]string{
		{"delete", `C:\`, "--allow-missing", "--yes", "--json"},
		{"delete", `C:\`, "--contents-only", "--yes", "--json"},
		{"delete", `Z:\`, "--allow-missing", "--yes", "--json"},
		{"delete", os.TempDir(), "--contents-only", "--yes", "--json"},
	} {
		_, raw, code := runJSONDispatch(t, args...)
		if code == 0 {
			t.Fatalf("expected refusal for %v, got exit 0 (%s)", args, raw)
		}
	}
}

func TestDelete_EmptyOnlyAllowMissing(t *testing.T) {
	work, _ := setupUndoTestEnv(t)
	emptyDir := filepath.Join(work, "empty")
	missingDir := filepath.Join(work, "missing")
	if err := os.MkdirAll(emptyDir, 0o755); err != nil {
		t.Fatal(err)
	}
	ans, raw, code := runJSONDispatch(t, "delete", emptyDir, missingDir, "--empty-only", "--allow-missing", "--yes", "--json")
	if code != 0 {
		t.Fatalf("empty-only allow-missing: code=%d raw=%s", code, raw)
	}
	if int(ans.Numbers["deletedFolders"].(float64)) != 1 || int(ans.Numbers["skippedMissing"].(float64)) != 1 {
		t.Fatalf("unexpected counts: %s", raw)
	}
}

func itoa64(v int64) string {
	return string(appendInt64(nil, v))
}

func appendInt64(dst []byte, v int64) []byte {
	if v == 0 {
		return append(dst, '0')
	}
	var buf [20]byte
	i := len(buf)
	for v > 0 {
		i--
		buf[i] = byte('0' + v%10)
		v /= 10
	}
	return append(dst, buf[i:]...)
}
