package fileduplicates

import (
	"errors"
	"os"
	"path/filepath"
	"testing"
)

// Two duplicate groups and a same-size file with other bytes, scanned into a plan.
func twoGroupPlan(t *testing.T) (planPath string, all []string) {
	t.Helper()
	useStateDir(t)
	dir := t.TempDir()
	for name, seed := range map[string]byte{"a1": 1, "a2": 1, "b1": 2, "b2": 2, "other": 3} {
		p := filepath.Join(dir, name+".bin")
		writeFile(t, p, payload(seed, 4096))
		all = append(all, p)
	}
	planPath = filepath.Join(t.TempDir(), "plan.json")
	res, err := FindDuplicates(dir, opts("--plan-out", planPath))
	if err != nil || res.DuplicateGroups != 2 || res.DuplicateFiles != 2 {
		t.Fatalf("scan: %v, %+v", err, res)
	}
	return planPath, all
}

func TestDuplicateRequireUnchanged_RefusesStalePlanWithoutRemoval(t *testing.T) {
	planPath, all := twoGroupPlan(t)
	plan, err := LoadPreviewPlan(planPath)
	if err != nil {
		t.Fatal(err)
	}
	// Change the last group only: the first one must stay untouched too.
	changed := plan.Groups[1].Victims[0].Path
	writeFile(t, changed, payload(9, 4097))
	_, err = ApplyPreviewPlan(planPath, opts("del", "-y", "--require-unchanged"))
	if !errors.Is(err, ErrConflict) {
		t.Fatalf("err = %v, want ErrConflict", err)
	}
	for _, p := range all {
		if !exists(p) {
			t.Fatalf("a refused plan removed %s", p)
		}
	}
}

func TestDuplicateRequireUnchanged_RefusesMissingKeeperAndUnreadableScan(t *testing.T) {
	planPath, _ := twoGroupPlan(t)
	plan, err := LoadPreviewPlan(planPath)
	if err != nil {
		t.Fatal(err)
	}
	plan.Unreadable = 1
	if err := verifyWholePlan(plan, func() bool { return false }); !errors.Is(err, ErrConflict) {
		t.Fatalf("unreadable: %v", err)
	}
	plan.Unreadable = 0
	if err := verifyWholePlan(plan, func() bool { return true }); !errors.Is(err, ErrStopped) {
		t.Fatalf("stopped: %v", err)
	}
	if err := os.Remove(plan.Groups[1].Keeper.Path); err != nil {
		t.Fatal(err)
	}
	if err := verifyWholePlan(plan, func() bool { return false }); !errors.Is(err, ErrConflict) {
		t.Fatalf("missing keeper: %v", err)
	}
}

func TestDuplicateRequireUnchanged_AppliesCurrentPlanAndRefusesDirectScan(t *testing.T) {
	planPath, all := twoGroupPlan(t)
	res, err := ApplyPreviewPlan(planPath, opts("del", "-y", "--require-unchanged"))
	if err != nil || res.Actions.Deleted != 2 {
		t.Fatalf("apply: %v, %+v", err, res.Actions)
	}
	left := 0
	for _, p := range all {
		if exists(p) {
			left++
		}
	}
	if left != 3 {
		t.Fatalf("left %d files, want 3", left)
	}
	if _, err := FindDuplicates(filepath.Dir(all[0]), opts("del", "-y", "--require-unchanged")); !IsUsageError(err) {
		t.Fatalf("direct scan: %v", err)
	}
}
