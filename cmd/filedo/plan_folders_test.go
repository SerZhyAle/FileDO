package main

import (
	"errors"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

// planTree makes the folders, then the files with their text, under root.
func planTree(t *testing.T, root string, folders []string, files map[string]string) {
	t.Helper()
	for _, d := range folders {
		if err := os.MkdirAll(filepath.Join(root, d), 0o755); err != nil {
			t.Fatal(err)
		}
	}
	for name, text := range files {
		if err := os.WriteFile(filepath.Join(root, name), []byte(text), 0o644); err != nil {
			t.Fatal(err)
		}
	}
}

func planExists(path string) bool { _, err := os.Lstat(path); return err == nil }

// The applied copy plan leaves what the copy itself leaves (FILEDO-1378): empty
// folders are made and an empty file in the way is filled; undo takes the
// folders away again.
func TestApplyPlan_CopyMakesEmptyFoldersAndFillsEmptyFiles(t *testing.T) {
	t.Setenv("FILEDO_STATE_DIR", t.TempDir())
	newFakeRecycleBackend(t)
	src, dst, plan := filepath.Join(t.TempDir(), "s"), filepath.Join(t.TempDir(), "t"), filepath.Join(t.TempDir(), "p.json")
	planTree(t, src, []string{"sub/empty/deeper", "later"}, map[string]string{"a.txt": "text a", "sub/b.txt": "text b"})
	planTree(t, dst, []string{"sub"}, map[string]string{"a.txt": ""})

	if _, raw, code := runJSONDispatch(t, "copy", src, dst, "--dry-run", "--plan-out", plan, "--json"); code != 0 {
		t.Fatalf("plan: code=%d %s", code, raw)
	}
	if planExists(filepath.Join(dst, "later")) {
		t.Fatal("the preview made a folder")
	}
	ans, raw, code := runJSONDispatch(t, "apply", plan, "--dry-run", "--json")
	if code != 0 || ans.Numbers["plannedDirs"] != float64(3) || planExists(filepath.Join(dst, "later")) {
		t.Fatalf("apply --dry-run: code=%d %s", code, raw)
	}
	// A folder that is gone by now is skipped like a changed file.
	if err := os.Remove(filepath.Join(src, "later")); err != nil {
		t.Fatal(err)
	}
	ans, raw, code = runJSONDispatch(t, "apply", plan, "--yes", "--json")
	if code != 0 || ans.Numbers["createdFolders"] != float64(2) || ans.Numbers["staleSkipped"] != float64(1) {
		t.Fatalf("apply: code=%d %s", code, raw)
	}
	if got, _ := os.ReadFile(filepath.Join(dst, "a.txt")); string(got) != "text a" {
		t.Fatalf("the empty file was not filled: %q", got)
	}
	if !planExists(filepath.Join(dst, "sub", "empty", "deeper")) || planExists(filepath.Join(dst, "later")) {
		t.Fatalf("folders after apply: %s", raw)
	}
	if _, raw, code = runJSONDispatch(t, "undo", "1", "--json"); code != 0 {
		t.Fatalf("undo: code=%d %s", code, raw)
	}
	if planExists(filepath.Join(dst, "sub", "empty")) || planExists(filepath.Join(dst, "sub", "b.txt")) || !planExists(filepath.Join(dst, "sub")) {
		t.Fatal("undo left or took the wrong folders")
	}
}

// A file that has taken a planned folder's name stays, and so does a folder
// tree that a plan of an earlier version does not name.
func TestApplyPlan_CopyFolderNameTaken(t *testing.T) {
	t.Setenv("FILEDO_STATE_DIR", t.TempDir())
	newFakeRecycleBackend(t)
	src, dst, plan := filepath.Join(t.TempDir(), "s"), t.TempDir(), filepath.Join(t.TempDir(), "p.json")
	planTree(t, src, []string{"name"}, nil)
	if _, raw, code := runJSONDispatch(t, "copy", src, dst, "--dry-run", "--plan-out", plan, "--json"); code != 0 {
		t.Fatalf("plan: code=%d %s", code, raw)
	}
	planTree(t, dst, nil, map[string]string{"name": "mine"})
	ans, raw, code := runJSONDispatch(t, "apply", plan, "--yes", "--json")
	if got, _ := os.ReadFile(filepath.Join(dst, "name")); string(got) != "mine" || code != 0 || ans.Numbers["staleSkipped"] != float64(1) {
		t.Fatalf("code=%d %q %s", code, got, raw)
	}
}

// A folder the preview could not make because a file holds its name is named by
// apply, which does not exit 0; the rest is copied (FILEDO-1408).
func TestApplyPlan_CopyBlockedFolderFails(t *testing.T) {
	t.Setenv("FILEDO_STATE_DIR", t.TempDir())
	newFakeRecycleBackend(t)
	src, dst, plan := filepath.Join(t.TempDir(), "s"), t.TempDir(), filepath.Join(t.TempDir(), "p.json")
	planTree(t, src, []string{"em"}, map[string]string{"a.txt": "text a"})
	planTree(t, dst, nil, map[string]string{"em": "mine"})
	if _, raw, code := runJSONDispatch(t, "copy", src, dst, "--on-conflict", "keep", "--dry-run", "--plan-out", plan, "--json"); code != 0 {
		t.Fatalf("plan: code=%d %s", code, raw)
	}
	ans, raw, code := runJSONDispatch(t, "apply", plan, "--yes", "--json")
	if code != 10 || ans.Numbers["failedFiles"] != float64(1) || ans.Numbers["copiedFiles"] != float64(1) || !strings.Contains(raw, "cannot create folder") {
		t.Fatalf("apply: code=%d %s", code, raw)
	}
	if got, _ := os.ReadFile(filepath.Join(dst, "em")); string(got) != "mine" {
		t.Fatalf("the file in the way changed: %q", got)
	}
}

// Deleting only empty folders offers its undo, by the command and by its plan
// (FILEDO-1379).
func TestDelete_EmptyFoldersOfferUndo(t *testing.T) {
	t.Setenv("FILEDO_STATE_DIR", t.TempDir())
	newFakeRecycleBackend(t)
	root, plan := t.TempDir(), filepath.Join(t.TempDir(), "p.json")
	planTree(t, root, []string{"one", "two/three"}, nil)
	one, two := filepath.Join(root, "one"), filepath.Join(root, "two")

	ans, raw, code := runJSONDispatch(t, "delete", one, two, "--yes", "--json")
	if code != 0 || ans.Undo == nil || !ans.Undo.Available || planExists(one) {
		t.Fatalf("delete: code=%d %s", code, raw)
	}
	if _, raw, code = runJSONDispatch(t, "undo", "1", "--json"); code != 0 || !planExists(filepath.Join(two, "three")) {
		t.Fatalf("undo: code=%d %s", code, raw)
	}
	if _, raw, code = runJSONDispatch(t, "delete", one, "--dry-run", "--plan-out", plan, "--json"); code != 0 {
		t.Fatalf("plan: code=%d %s", code, raw)
	}
	ans, raw, code = runJSONDispatch(t, "apply", plan, "--yes", "--json")
	if code != 0 || ans.Undo == nil || !ans.Undo.Available || planExists(one) {
		t.Fatalf("apply: code=%d %s", code, raw)
	}
}

// Moving only an empty folder offers its undo as well.
func TestMove_EmptyFolderOffersUndo(t *testing.T) {
	t.Setenv("FILEDO_STATE_DIR", t.TempDir())
	newFakeRecycleBackend(t)
	root, plan := t.TempDir(), filepath.Join(t.TempDir(), "p.json")
	planTree(t, root, []string{"one", "to"}, nil)
	one, to := filepath.Join(root, "one"), filepath.Join(root, "to")

	ans, raw, code := runJSONDispatch(t, "move", one, to, "--yes", "--json")
	if code != 0 || ans.Undo == nil || !ans.Undo.Available || planExists(one) {
		t.Fatalf("move: code=%d %s", code, raw)
	}
	if _, raw, code = runJSONDispatch(t, "undo", "1", "--json"); code != 0 || !planExists(one) {
		t.Fatalf("undo: code=%d %s", code, raw)
	}
	if _, raw, code = runJSONDispatch(t, "move", one, to, "--dry-run", "--plan-out", plan, "--json"); code != 0 {
		t.Fatalf("plan: code=%d %s", code, raw)
	}
	ans, raw, code = runJSONDispatch(t, "apply", plan, "--yes", "--json")
	if code != 0 || ans.Undo == nil || !ans.Undo.Available || !planExists(filepath.Join(to, "one")) {
		t.Fatalf("apply: code=%d %s", code, raw)
	}
}

// A source the preview left out for a conflict is named by apply, too.
func TestApplyPlan_TellsConflictsLeftOut(t *testing.T) {
	t.Setenv("FILEDO_STATE_DIR", t.TempDir())
	root, plan := t.TempDir(), filepath.Join(t.TempDir(), "p.json")
	planTree(t, root, []string{"to"}, map[string]string{"a.txt": "a", "q.txt": "new", "to/q.txt": "old"})
	a, q, to := filepath.Join(root, "a.txt"), filepath.Join(root, "q.txt"), filepath.Join(root, "to")
	if _, raw, code := runJSONDispatch(t, "move", a, q, to, "--dry-run", "--plan-out", plan, "--json"); code != 0 {
		t.Fatalf("plan: code=%d %s", code, raw)
	}
	_, raw, code := runJSONDispatch(t, "apply", plan, "--yes", "--json")
	if code != 0 || !strings.Contains(raw, `"conflicts":1,`) || !strings.Contains(raw, `"movedFiles":1,`) || !planExists(q) {
		t.Fatalf("apply: code=%d %s", code, raw)
	}
}

// With --atomic an empty folder deleted before another item failed comes back.
func TestDelete_AtomicBringsEmptyFolderBack(t *testing.T) {
	t.Setenv("FILEDO_STATE_DIR", t.TempDir())
	fake := newFakeRecycleBackend(t)
	root := t.TempDir()
	planTree(t, root, []string{"one", "two"}, nil)
	one, two := filepath.Join(root, "one"), filepath.Join(root, "two")
	undoRecycle = failingRecycle{recycleBackend: fake, bad: two}

	_, raw, code := runJSONDispatch(t, "delete", one, two, "--yes", "--atomic", "--json")
	if code == 0 || !planExists(one) || !planExists(two) {
		t.Fatalf("code=%d one=%v two=%v %s", code, planExists(one), planExists(two), raw)
	}
}

type failingRecycle struct {
	recycleBackend
	bad string
}

func (f failingRecycle) Recycle(path string) (recycleRecord, error) {
	if path == f.bad {
		return recycleRecord{}, errors.New("refused by the test")
	}
	return f.recycleBackend.Recycle(path)
}
