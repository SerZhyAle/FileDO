//go:build windows

package main

import (
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"testing"
	"time"

	"filedo/statedir"
)

// TestUndo_PutsTheEmptyFileBack: a copy fills an empty file at the destination,
// and the undo of that copy brings the empty file back with its time - also a
// second time, when the first undo was cut short (FILEDO-1389).
func TestUndo_PutsTheEmptyFileBack(t *testing.T) {
	old := time.Date(2026, 1, 1, 12, 0, 0, 0, time.UTC)
	for _, verb := range []string{"copy", "fastcopy", "safecopy", "plan"} {
		t.Run(verb, func(t *testing.T) {
			t.Setenv(statedir.EnvOverride, t.TempDir())
			root := t.TempDir()
			src, dst, plan := filepath.Join(root, "s"), filepath.Join(root, "t"), filepath.Join(root, "p.json")
			empty := filepath.Join(dst, "x.txt")
			writeOffloadTestFile(t, filepath.Join(src, "x.txt"), "data")
			writeOffloadTestFile(t, empty, "")
			if err := os.Chtimes(empty, old, old); err != nil {
				t.Fatal(err)
			}
			args := []string{verb, src, dst, "--json"}
			if verb == "plan" {
				if _, raw, code := runJSONDispatch(t, "copy", src, dst, "--dry-run", "--plan-out", plan, "--json"); code != 0 {
					t.Fatalf("plan: code=%d %s", code, raw)
				}
				args = []string{"apply", plan, "--yes", "--json"}
			}
			ans, raw, code := runJSONDispatch(t, args...)
			if got, _ := os.ReadFile(empty); code != 0 || ans.Undo == nil || string(got) != "data" {
				t.Fatalf("copy: code=%d, target %q: %s", code, got, raw)
			}
			if _, raw, code := runJSONDispatch(t, "undo", strconv.FormatInt(ans.Undo.RunID, 10), "--json"); code != 0 {
				t.Fatalf("undo: code=%d %s", code, raw)
			}
			st, err := os.Stat(empty)
			if err != nil || st.Size() != 0 || !st.ModTime().Equal(old) {
				t.Fatalf("after undo: %v, %v; want the empty file of %s", st, err, old)
			}
			if !emptyTargetIsBack(&undoEntryState{Dst: empty, EmptyMtime: old}) {
				t.Error("a second undo would take the empty file for a conflict")
			}
		})
	}
}

// TestApplyPlan_FailPolicyRefusesAsAWhole: a plan made with --on-conflict fail
// writes nothing when it names a conflict, like the direct run (FILEDO-1390).
func TestApplyPlan_FailPolicyRefusesAsAWhole(t *testing.T) {
	t.Setenv(statedir.EnvOverride, t.TempDir())
	root := t.TempDir()
	src, dst, plan := filepath.Join(root, "s"), filepath.Join(root, "t"), filepath.Join(root, "p.json")
	writeOffloadTestFile(t, filepath.Join(src, "new.txt"), "new")
	writeOffloadTestFile(t, filepath.Join(src, "taken.txt"), "ours")
	writeOffloadTestFile(t, filepath.Join(dst, "taken.txt"), "theirs!")
	if _, raw, code := runJSONDispatch(t, "copy", src, dst, "--on-conflict", "fail", "--dry-run", "--plan-out", plan, "--json"); code != 0 {
		t.Fatalf("plan: code=%d %s", code, raw)
	}
	_, raw, code := runJSONDispatch(t, "apply", plan, "--yes", "--json")
	if code != 10 || !strings.Contains(raw, `"conflict"`) || fileExists(filepath.Join(dst, "new.txt")) {
		t.Fatalf("apply: code=%d %s", code, raw)
	}
	_, raw, code = runJSONDispatch(t, "apply", plan, "--yes", "--on-conflict", "keep", "--json")
	if got, _ := os.ReadFile(filepath.Join(dst, "taken.txt")); code != 0 || string(got) != "theirs!" || !fileExists(filepath.Join(dst, "new.txt")) {
		t.Fatalf("apply --on-conflict keep: code=%d %q %s", code, got, raw)
	}
}
