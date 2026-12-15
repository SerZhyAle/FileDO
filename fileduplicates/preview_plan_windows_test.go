package fileduplicates

import (
	"bytes"
	"os"
	"path/filepath"
	"testing"
	"time"
)

func TestPreviewPlan_ScanWritesPlanAndIsReadOnly(t *testing.T) {
	useStateDir(t)
	dir := t.TempDir()
	a, b, c := threeCopies(t, dir)
	planPath := filepath.Join(t.TempDir(), "plan.json")
	reportPath := filepath.Join(t.TempDir(), "report.lst")

	// Combining --plan-out with del or move must be refused.
	if _, err := FindDuplicates(dir, opts("--plan-out", planPath, "del", "-y")); !IsUsageError(err) {
		t.Fatalf("--plan-out with del: err = %v, want UsageError", err)
	}
	if _, err := FindDuplicates(dir, opts("--plan-out", planPath, "move", filepath.Join(t.TempDir(), "dst"), "-y")); !IsUsageError(err) {
		t.Fatalf("--plan-out with move: err = %v, want UsageError", err)
	}

	res, err := FindDuplicates(dir, opts("old", "list", reportPath, "--plan-out", planPath))
	if err != nil {
		t.Fatalf("preview scan failed: %v", err)
	}
	if res.DuplicateGroups != 1 || res.DuplicateFiles != 2 {
		t.Fatalf("got %d groups / %d duplicates, want 1 / 2", res.DuplicateGroups, res.DuplicateFiles)
	}
	for _, p := range []string{a, b, c} {
		if !exists(p) {
			t.Fatalf("preview scan removed %s", p)
		}
	}

	plan, err := LoadPreviewPlan(planPath)
	if err != nil {
		t.Fatalf("LoadPreviewPlan: %v", err)
	}
	if plan.SchemaVersion != PreviewPlanSchemaVersion || plan.SelectionMode != "old" {
		t.Fatalf("plan meta = %+v", plan)
	}
	if plan.DuplicateGroups != 1 || plan.DuplicateFiles != 2 || len(plan.Groups) != 1 {
		t.Fatalf("plan counts = %d groups / %d files / len=%d", plan.DuplicateGroups, plan.DuplicateFiles, len(plan.Groups))
	}
	if plan.Groups[0].Keeper.Path != c {
		t.Fatalf("keeper = %s, want %s", plan.Groups[0].Keeper.Path, c)
	}
	if len(plan.Groups[0].Victims) != 2 {
		t.Fatalf("victims = %d, want 2", len(plan.Groups[0].Victims))
	}
	if plan.ReportPath == "" || !exists(plan.ReportPath) {
		t.Fatalf("report path missing: %q", plan.ReportPath)
	}
}

func TestPreviewPlan_EmptyScanWritesZeroGroupPlan(t *testing.T) {
	useStateDir(t)
	dir := t.TempDir()
	writeFile(t, filepath.Join(dir, "one.bin"), payload(0x01, 4096))
	writeFile(t, filepath.Join(dir, "two.bin"), payload(0x02, 4096))
	planPath := filepath.Join(t.TempDir(), "empty.json")

	res, err := FindDuplicates(dir, opts("--plan-out", planPath))
	if err != nil {
		t.Fatalf("scan failed: %v", err)
	}
	if res.DuplicateGroups != 0 {
		t.Fatalf("got %d groups, want 0", res.DuplicateGroups)
	}
	plan, err := LoadPreviewPlan(planPath)
	if err != nil {
		t.Fatalf("LoadPreviewPlan: %v", err)
	}
	if plan.DuplicateGroups != 0 || len(plan.Groups) != 0 || plan.TotalFiles != 2 {
		t.Fatalf("unexpected empty plan: %+v", plan)
	}
}

func TestPreviewPlan_ApplyDeleteSkipsModifiedAndMissingFiles(t *testing.T) {
	useStateDir(t)
	dir := t.TempDir()
	a, b, c := threeCopies(t, dir)

	// Add a second group with 2 files where the victim disappears before apply.
	d1, d2 := filepath.Join(dir, "d1.bin"), filepath.Join(dir, "d2.bin")
	dData := payload(0x77, 16384)
	writeFile(t, d1, dData)
	writeFile(t, d2, dData)
	setFileTimes(t, d1, base, base)
	setFileTimes(t, d2, base.Add(time.Hour), base)

	planPath := filepath.Join(t.TempDir(), "plan.json")
	if _, err := FindDuplicates(dir, opts("--plan-out", planPath)); err != nil {
		t.Fatalf("preview scan: %v", err)
	}

	// Modify a.bin with different bytes and restore its original mtime/size (hardest stale case).
	origInfo, err := os.Stat(a)
	if err != nil {
		t.Fatal(err)
	}
	modifiedBytes := payload(0x99, int(origInfo.Size()))
	writeFile(t, a, modifiedBytes)
	if err := os.Chtimes(a, origInfo.ModTime(), origInfo.ModTime()); err != nil {
		t.Fatal(err)
	}

	// Remove d1.bin before apply.
	if err := os.Remove(d1); err != nil {
		t.Fatal(err)
	}

	res, err := ApplyPreviewPlan(planPath, opts("del", "-y"))
	if err != nil {
		t.Fatalf("ApplyPreviewPlan returned error: %v", err)
	}
	// b.bin was untouched -> deleted; a.bin was modified -> preserved & skipped;
	// c.bin and d2.bin are keepers -> preserved; d1.bin vanished -> skipped.
	if exists(b) {
		t.Fatal("untouched duplicate b.bin was not deleted")
	}
	if !exists(c) || !exists(d2) {
		t.Fatal("a keeper was deleted")
	}
	if !exists(a) || !bytes.Equal(mustRead(t, a), modifiedBytes) {
		t.Fatal("modified file a.bin was not preserved")
	}
	if res.Actions.Deleted != 1 || res.Actions.StaleSkipped != 2 || res.Actions.Failed != 0 {
		t.Fatalf("actions = %+v, want deleted=1 staleSkipped=2 failed=0", res.Actions)
	}
	if len(res.Actions.SkippedItems) != 2 {
		t.Fatalf("skipped items = %+v, want 2", res.Actions.SkippedItems)
	}
}

func TestPreviewPlan_ApplyMoveSkipsReplacedFileAndPreservesIt(t *testing.T) {
	useStateDir(t)
	dir := t.TempDir()
	a, b, c := threeCopies(t, dir)
	moveDir := filepath.Join(t.TempDir(), "moved")
	planPath := filepath.Join(t.TempDir(), "plan.json")

	if _, err := FindDuplicates(dir, opts("--plan-out", planPath)); err != nil {
		t.Fatalf("preview scan: %v", err)
	}

	// Delete and recreate a.bin with identical bytes (replaced file: new FileIndex/ChangeTime).
	data := mustRead(t, a)
	info, _ := os.Stat(a)
	if err := os.Remove(a); err != nil {
		t.Fatal(err)
	}
	writeFile(t, a, data)
	setFileTimes(t, a, base, info.ModTime())

	res, err := ApplyPreviewPlan(planPath, opts("move", moveDir, "-y"))
	if err != nil {
		t.Fatalf("ApplyPreviewPlan move: %v", err)
	}
	if !exists(c) {
		t.Fatal("keeper c.bin missing")
	}
	if !exists(a) {
		t.Fatal("replaced file a.bin should have been skipped and preserved in place")
	}
	if exists(b) || !exists(filepath.Join(moveDir, "b.bin")) {
		t.Fatal("untouched duplicate b.bin should have been moved")
	}
	if res.Actions.Moved != 1 || res.Actions.StaleSkipped != 1 {
		t.Fatalf("actions = %+v, want moved=1 staleSkipped=1", res.Actions)
	}
}

func TestPreviewPlan_ModifiedKeeperSkipsEntireGroup(t *testing.T) {
	useStateDir(t)
	dir := t.TempDir()
	a, b, c := threeCopies(t, dir)
	planPath := filepath.Join(t.TempDir(), "plan.json")

	if _, err := FindDuplicates(dir, opts("--plan-out", planPath)); err != nil {
		t.Fatalf("preview scan: %v", err)
	}

	// Modify keeper c.bin between preview and apply.
	writeFile(t, c, payload(0xAA, 64*1024))

	res, err := ApplyPreviewPlan(planPath, opts("del", "-y"))
	if err != nil {
		t.Fatalf("ApplyPreviewPlan: %v", err)
	}
	if !exists(a) || !exists(b) || !exists(c) {
		t.Fatal("modifying the keeper must preserve every victim in that group")
	}
	if res.Actions.Deleted != 0 || res.Actions.StaleSkipped != 2 {
		t.Fatalf("actions = %+v, want deleted=0 staleSkipped=2", res.Actions)
	}
}

func TestPreviewPlan_RequiresConsentAndRespectsProtectedRoot(t *testing.T) {
	useStateDir(t)
	dir := t.TempDir()
	a, b, c := threeCopies(t, dir)
	planPath := filepath.Join(t.TempDir(), "plan.json")

	if _, err := FindDuplicates(dir, opts("--plan-out", planPath)); err != nil {
		t.Fatalf("preview scan: %v", err)
	}

	// No -y without interactive console -> UsageError.
	if _, err := ApplyPreviewPlan(planPath, opts("del")); !IsUsageError(err) {
		t.Fatalf("apply without -y: err = %v, want UsageError", err)
	}
	// Protected root (TEMP pointed at dir) -> UsageError even with -y.
	t.Setenv("TEMP", dir)
	t.Setenv("TMP", dir)
	if _, err := ApplyPreviewPlan(planPath, opts("del", "-y")); !IsUsageError(err) {
		t.Fatalf("apply on protected root: err = %v, want UsageError", err)
	}
	for _, p := range []string{a, b, c} {
		if !exists(p) {
			t.Fatalf("refused apply deleted %s", p)
		}
	}
}
