//go:build windows

package main

import (
	"fmt"
	"os"
	"path/filepath"
	"testing"
	"time"
)

// acrossDrives makes a move inside one folder behave as a move to another drive.
func acrossDrives(t *testing.T) {
	t.Helper()
	saved := sameVolumePath
	sameVolumePath = func(a, b string) bool { return false }
	t.Cleanup(func() { sameVolumePath = saved })
}

// A move to another drive larger than the source bin frees the source and
// undo brings the files back from the destination (FILEDO-1352).
func TestMoveCopyBackDeletesOriginalsAndUndoes(t *testing.T) {
	work, fb := setupUndoTestEnv(t)
	acrossDrives(t)
	src := filepath.Join(work, "src")
	dst := filepath.Join(work, "dst")
	if err := os.MkdirAll(src, 0o755); err != nil {
		t.Fatal(err)
	}
	stamp := time.Date(2025, 6, 1, 10, 0, 0, 0, time.UTC)
	names := []string{"a.bin", "b.bin", "c.bin"}
	for _, n := range names {
		p := filepath.Join(src, n)
		if err := os.WriteFile(p, []byte("payload of "+n), 0o644); err != nil {
			t.Fatal(err)
		}
		if err := os.Chtimes(p, stamp, stamp); err != nil {
			t.Fatal(err)
		}
	}
	// A source drive without a usable bin no longer refuses the move.
	volRoot, _ := volumeRootForUndoPath(filepath.Join(src, "a.bin"))
	fb.setVolume(volRoot, recycleVolumeInfo{Supported: false, Reason: "bin too small"})

	ans, raw, code := runJSONDispatch(t, "move", src, dst, "--yes", "--json")
	if code != 0 || ans.Undo == nil || !ans.Undo.Available {
		t.Fatalf("move: code=%d raw=%s", code, raw)
	}
	for _, n := range names {
		if fileExists(filepath.Join(src, n)) {
			t.Fatalf("original %s is still on the source", n)
		}
	}
	if len(fb.items) != 0 {
		t.Fatalf("originals went to the Recycle Bin: %v", fb.items)
	}

	// One copy is changed, one removed: undo reports both and keeps them.
	if err := os.WriteFile(filepath.Join(dst, "b.bin"), []byte("edited after move"), 0o644); err != nil {
		t.Fatal(err)
	}
	if err := os.Remove(filepath.Join(dst, "c.bin")); err != nil {
		t.Fatal(err)
	}
	_, rawUndo, _ := runJSONDispatch(t, "undo", fmt.Sprintf("%d", ans.Undo.RunID), "--json")

	back := filepath.Join(src, "a.bin")
	got, err := os.ReadFile(back)
	if err != nil || string(got) != "payload of a.bin" {
		t.Fatalf("a.bin not back: %q %v (%s)", got, err, rawUndo)
	}
	info, err := os.Stat(back)
	if err != nil || !sameModTime(info.ModTime(), stamp) {
		t.Fatalf("a.bin time not restored: %v %v", info, err)
	}
	if fileExists(filepath.Join(dst, "a.bin")) {
		t.Fatalf("the copy of a.bin stayed (%s)", rawUndo)
	}
	if fileExists(filepath.Join(src, "b.bin")) || fileExists(filepath.Join(src, "c.bin")) {
		t.Fatalf("a changed or lost copy came back (%s)", rawUndo)
	}
	if got, _ := os.ReadFile(filepath.Join(dst, "b.bin")); string(got) != "edited after move" {
		t.Fatalf("the changed copy was touched: %q", got)
	}
}

// The replaced destination file still goes to the bin and returns with undo.
func TestMoveCopyBackRestoresReplacedFile(t *testing.T) {
	work, _ := setupUndoTestEnv(t)
	acrossDrives(t)
	src := filepath.Join(work, "one.txt")
	dst := filepath.Join(work, "two.txt")
	if err := os.WriteFile(src, []byte("new"), 0o644); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(dst, []byte("old old"), 0o644); err != nil {
		t.Fatal(err)
	}
	ans, raw, code := runJSONDispatch(t, "move", src, dst, "--replace", "--yes", "--json")
	if code != 0 || ans.Undo == nil || ans.Undo.Storage != "recycle-bin" {
		t.Fatalf("move: code=%d raw=%s", code, raw)
	}
	_, rawUndo, codeUndo := runJSONDispatch(t, "undo", fmt.Sprintf("%d", ans.Undo.RunID), "--json")
	if codeUndo != 0 {
		t.Fatalf("undo: code=%d raw=%s", codeUndo, rawUndo)
	}
	a, _ := os.ReadFile(src)
	b, _ := os.ReadFile(dst)
	if string(a) != "new" || string(b) != "old old" {
		t.Fatalf("after undo src=%q dst=%q (%s)", a, b, rawUndo)
	}
}

// An original written after it was read is kept.
func TestDeleteMovedOriginalKeepsChangedSource(t *testing.T) {
	dir := t.TempDir()
	src := filepath.Join(dir, "s")
	dst := filepath.Join(dir, "d")
	for _, p := range []string{src, dst} {
		if err := os.WriteFile(p, []byte("abc"), 0o644); err != nil {
			t.Fatal(err)
		}
	}
	copied, err := os.Lstat(src)
	if err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(src, []byte("abcdef"), 0o644); err != nil {
		t.Fatal(err)
	}
	if err := deleteMovedOriginal(src, dst, copied); err == nil || !fileExists(src) {
		t.Fatalf("changed original was deleted: %v", err)
	}
	now, _ := os.Lstat(src)
	if err := deleteMovedOriginal(src, src, now); err == nil || !fileExists(src) {
		t.Fatalf("one file under two names was deleted: %v", err)
	}
}
