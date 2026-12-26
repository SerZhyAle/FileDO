package main

import (
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"testing"
)

// syncApplyFixture builds a plan over two small trees, lets edit change the
// directions and returns both roots and the plan path.
func syncApplyFixture(t *testing.T, edit map[string]string) (string, string, string) {
	t.Helper()
	isolateState(t)
	prev := undoRecycle
	undoRecycle = newFakeRecycleBackend(t)
	t.Cleanup(func() { undoRecycle = prev })
	left := syncPlanTree(t, map[string]string{"same": "x", "diff": "left-diff", "l": "1", "sub/deep": "d"})
	right := syncPlanTree(t, map[string]string{"same": "x", "diff": "right-d", "r": "22"})
	out := filepath.Join(t.TempDir(), "sync.json")
	if _, raw, code := runJSONDispatch(t, "compare", left, right, "--sync-plan", "--recurse", "--plan-out", out, "--json"); code != 0 {
		t.Fatalf("plan: exit %d\n%s", code, raw)
	}
	plan, _, err := loadOperationPlan(out)
	if err != nil {
		t.Fatal(err)
	}
	for i := range plan.Items {
		if a, ok := edit[filepath.ToSlash(plan.Items[i].RelPath)]; ok {
			plan.Items[i].Action = a
		}
	}
	if _, err := writeOperationPlan(out, plan); err != nil {
		t.Fatal(err)
	}
	return left, right, out
}

func wantSyncFile(t *testing.T, root, rel, body string) {
	t.Helper()
	b, err := os.ReadFile(filepath.Join(root, filepath.FromSlash(rel)))
	switch {
	case body == "" && !os.IsNotExist(err):
		t.Errorf("%s: should not exist (%q, %v)", rel, b, err)
	case body != "" && string(b) != body:
		t.Errorf("%s = %q (%v), want %q", rel, b, err, body)
	}
}

func wantUntouchedSync(t *testing.T, left, right string) {
	t.Helper()
	wantSyncFile(t, left, "diff", "left-diff")
	wantSyncFile(t, left, "r", "")
	wantSyncFile(t, right, "diff", "right-d")
	wantSyncFile(t, right, "l", "")
	wantSyncFile(t, right, "sub/deep", "")
}

func TestSyncApplyPlanBothDirectionsAndOneUndo(t *testing.T) {
	// "diff" starts unresolved; the person chooses the right side.
	left, right, out := syncApplyFixture(t, map[string]string{"diff": syncCopyLeft})
	ans, raw, code := runJSONDispatch(t, "apply", out, "--json")
	if code != 0 || ans.Numbers["copiedFiles"] != float64(3) || ans.Numbers["replacedFiles"] != float64(1) {
		t.Fatalf("exit %d\n%s", code, raw)
	}
	wantSyncFile(t, left, "diff", "right-d")
	wantSyncFile(t, left, "r", "22")
	wantSyncFile(t, right, "l", "1")
	wantSyncFile(t, right, "sub/deep", "d")
	wantSyncFile(t, right, "diff", "right-d")

	id, ok := ans.Numbers["runId"].(float64)
	if !ok {
		t.Fatalf("no runId\n%s", raw)
	}
	if _, raw, code := runJSONDispatch(t, "undo", fmt.Sprint(int64(id)), "--json"); code != 0 {
		t.Fatalf("undo: exit %d\n%s", code, raw)
	}
	wantUntouchedSync(t, left, right)
}

func TestSyncApplyPlanLeavesUnresolvedRows(t *testing.T) {
	left, right, out := syncApplyFixture(t, nil)
	if _, raw, code := runJSONDispatch(t, "apply", out, "--json"); code != 0 {
		t.Fatalf("exit %d\n%s", code, raw)
	}
	wantSyncFile(t, left, "diff", "left-diff")
	wantSyncFile(t, right, "diff", "right-d")
}

func TestStaleSyncApplyPlanWritesNothing(t *testing.T) {
	left, right, out := syncApplyFixture(t, nil)
	// An equal row is checked too.
	if err := os.WriteFile(filepath.Join(right, "same"), []byte("changed"), 0o644); err != nil {
		t.Fatal(err)
	}
	if _, raw, code := runJSONDispatch(t, "apply", out, "--json"); code != 10 {
		t.Fatalf("exit %d, want 10\n%s", code, raw)
	}
	wantUntouchedSync(t, left, right)
}

func TestRefusedSyncApplyPlan(t *testing.T) {
	for name, c := range map[string]struct {
		edit map[string]string
		args []string
	}{
		"delete nothing":    {edit: map[string]string{"l": syncDeleteRight}},
		"copy from nothing": {edit: map[string]string{"l": syncCopyLeft}},
		"unknown action":    {edit: map[string]string{"l": "mirror"}},
		"permanent":         {args: []string{"--permanent"}},
		"no undo":           {args: []string{"--no-undo"}},
		"conflict policy":   {args: []string{"--on-conflict", "replace"}},
	} {
		t.Run(name, func(t *testing.T) {
			left, right, out := syncApplyFixture(t, c.edit)
			args := append([]string{"apply", out, "--json"}, c.args...)
			if _, raw, code := runJSONDispatch(t, args...); code != 10 {
				t.Fatalf("exit %d, want 10\n%s", code, raw)
			}
			wantUntouchedSync(t, left, right)
		})
	}
}

// syncDeleteEdit mixes both copy directions with a deletion on each side.
func syncDeleteEdit() map[string]string {
	return map[string]string{"diff": syncCopyLeft, "l": syncDeleteLeft, "r": syncDeleteRight}
}

func wantSyncBeforeDeletes(t *testing.T, left, right string) {
	t.Helper()
	wantSyncFile(t, left, "diff", "left-diff")
	wantSyncFile(t, left, "l", "1")
	wantSyncFile(t, left, "r", "")
	wantSyncFile(t, right, "diff", "right-d")
	wantSyncFile(t, right, "r", "22")
	wantSyncFile(t, right, "sub/deep", "")
}

func TestSyncApplyPlanDeletesBothSidesAndOneUndo(t *testing.T) {
	left, right, out := syncApplyFixture(t, syncDeleteEdit())
	ans, raw, code := runJSONDispatch(t, "apply", out, "--json")
	if code != 0 || ans.Numbers["deletedFiles"] != float64(2) || ans.Numbers["copiedFiles"] != float64(1) {
		t.Fatalf("exit %d\n%s", code, raw)
	}
	wantSyncFile(t, left, "l", "")
	wantSyncFile(t, right, "r", "")
	wantSyncFile(t, left, "diff", "right-d")
	wantSyncFile(t, right, "sub/deep", "d")
	id, ok := ans.Numbers["runId"].(float64)
	if !ok {
		t.Fatalf("no runId\n%s", raw)
	}
	if _, raw, code := runJSONDispatch(t, "undo", fmt.Sprint(int64(id)), "--json"); code != 0 {
		t.Fatalf("undo: exit %d\n%s", code, raw)
	}
	wantSyncBeforeDeletes(t, left, right)
}

func TestSyncApplyPlanRollsBackAfterFailure(t *testing.T) {
	left, right, out := syncApplyFixture(t, syncDeleteEdit())
	undoRecycle.(*fakeRecycleBackend).setFailPath(filepath.Join(right, "r"), errors.New("injected"))
	if _, raw, code := runJSONDispatch(t, "apply", out, "--json"); code == 0 {
		t.Fatalf("exit 0\n%s", raw)
	}
	wantSyncBeforeDeletes(t, left, right)
}

// stopOnRecycle asks the run to stop as soon as the named file is recycled.
type stopOnRecycle struct {
	*fakeRecycleBackend
	name string
}

func (s stopOnRecycle) stop(path string) {
	if filepath.Base(path) == s.name {
		globalInterruptHandler.interrupted.Store(true)
	}
}

func (s stopOnRecycle) Recycle(path string) (recycleRecord, error) {
	s.stop(path)
	return s.fakeRecycleBackend.Recycle(path)
}

func (s stopOnRecycle) RecycleBatch(paths []string) ([]recycleRecord, []error) {
	for _, p := range paths {
		s.stop(p)
	}
	return s.fakeRecycleBackend.RecycleBatch(paths)
}

func TestSyncApplyPlanRollsBackAfterCancel(t *testing.T) {
	// "diff" stops the run during the copies, "r" during the deletions.
	for _, name := range []string{"diff", "r"} {
		t.Run(name, func(t *testing.T) {
			left, right, out := syncApplyFixture(t, syncDeleteEdit())
			undoRecycle = stopOnRecycle{undoRecycle.(*fakeRecycleBackend), name}
			_, raw, code := runJSONDispatch(t, "apply", out, "--json")
			if code != 16 {
				t.Fatalf("not stopped: exit %d\n%s", code, raw)
			}
			wantSyncBeforeDeletes(t, left, right)
		})
	}
}
