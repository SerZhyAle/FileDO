//go:build windows

package main

import (
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

type fakeElevatedRunTrustStore map[string]string

func (f fakeElevatedRunTrustStore) Write(name, meta string) error { f[name] = meta; return nil }
func (f fakeElevatedRunTrustStore) Read(name string) (string, bool, error) {
	meta, ok := f[name]
	return meta, ok, nil
}
func (f fakeElevatedRunTrustStore) Delete(name string) error { delete(f, name); return nil }

// An elevated copy into a protected folder stays undoable, and only while
// the journal still holds the bytes that run wrote (FILEDO-1677).
func TestElevatedUndo_RecordedRunMayRestoreProtectedPath(t *testing.T) {
	setup := func(t *testing.T) (target, logPath string, runID int64, store fakeElevatedRunTrustStore) {
		localAppData := filepath.Join(t.TempDir(), "localappdata")
		protectedDir := filepath.Join(localAppData, "FileDO")
		if err := os.MkdirAll(protectedDir, 0o755); err != nil {
			t.Fatal(err)
		}
		t.Setenv("LOCALAPPDATA", localAppData)
		work, _ := setupUndoTestEnv(t)
		store = fakeElevatedRunTrustStore{}
		prevElevated, prevStore := undoProcessElevated, elevatedRunTrust
		undoProcessElevated = func() bool { return true }
		elevatedRunTrust = store
		t.Cleanup(func() { undoProcessElevated, elevatedRunTrust = prevElevated, prevStore })

		source := filepath.Join(work, "tool.txt")
		if err := os.WriteFile(source, []byte("tool"), 0o644); err != nil {
			t.Fatal(err)
		}
		target = filepath.Join(protectedDir, "tool.txt")
		ans, raw, code := runJSONDispatch(t, "copy", source, target, "--json")
		if code != 0 || ans.Undo == nil || !fileExists(target) {
			t.Fatalf("copy: code=%d raw=%s", code, raw)
		}
		if len(store) != 1 {
			t.Fatalf("records=%d, want 1", len(store))
		}
		dir, err := undoJournalDir()
		if err != nil {
			t.Fatal(err)
		}
		return target, undoRunLogPath(dir, ans.Undo.RunID), ans.Undo.RunID, store
	}
	undo := func(t *testing.T, runID int64) int {
		_, _, code := runJSONDispatch(t, "undo", fmt.Sprintf("%d", runID), "--json")
		return code
	}

	t.Run("genuine", func(t *testing.T) {
		target, _, runID, store := setup(t)
		if code := undo(t, runID); code != 0 || fileExists(target) {
			t.Fatalf("code=%d present=%v, want the copy removed", code, fileExists(target))
		}
		if len(store) != 0 {
			t.Fatalf("records=%d after a whole undo, want 0", len(store))
		}
	})
	t.Run("no_record", func(t *testing.T) {
		target, _, runID, store := setup(t)
		clear(store)
		if code := undo(t, runID); code == 0 || !fileExists(target) {
			t.Fatalf("code=%d present=%v, want a refusal", code, fileExists(target))
		}
	})
	t.Run("changed_byte", func(t *testing.T) {
		target, logPath, runID, _ := setup(t)
		data, err := os.ReadFile(logPath)
		if err != nil {
			t.Fatal(err)
		}
		forged := strings.Replace(string(data), `"summary":"`, `"summary":"x`, 1)
		if forged == string(data) {
			t.Fatal("the journal has no summary to change")
		}
		if err := os.WriteFile(logPath, []byte(forged), 0o644); err != nil {
			t.Fatal(err)
		}
		if code := undo(t, runID); code == 0 || !fileExists(target) {
			t.Fatalf("code=%d present=%v, want a refusal", code, fileExists(target))
		}
	})
	t.Run("appended_entry_lines", func(t *testing.T) {
		target, logPath, runID, _ := setup(t)
		victim := filepath.Join(filepath.Dir(target), "victim.txt")
		if err := os.WriteFile(victim, []byte("keep"), 0o644); err != nil {
			t.Fatal(err)
		}
		if err := appendUndoLinesToRun(logPath, []undoJournalLine{
			{Kind: undoJournalEntry, Seq: 1, NewSize: 4},
			{Kind: undoJournalEntry, Seq: 2, Op: undoOpCreate, Phase: undoPhaseDone, Dst: victim, NewSize: 4},
		}); err != nil {
			t.Fatal(err)
		}
		if code := undo(t, runID); code == 0 || !fileExists(target) || !fileExists(victim) {
			t.Fatalf("code=%d target=%v victim=%v, want both kept", code, fileExists(target), fileExists(victim))
		}
	})
}
