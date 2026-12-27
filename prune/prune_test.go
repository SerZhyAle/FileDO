package prune

import (
	"os"
	"os/exec"
	"path/filepath"
	"slices"
	"strings"
	"testing"
	"time"
)

func writeSizedFile(t *testing.T, path string, size int, mod time.Time) {
	t.Helper()
	if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
		t.Fatalf("mkdir %s: %v", filepath.Dir(path), err)
	}
	data := make([]byte, size)
	if err := os.WriteFile(path, data, 0o644); err != nil {
		t.Fatalf("write %s: %v", path, err)
	}
	if err := os.Chtimes(path, mod, mod); err != nil {
		t.Fatalf("chtimes %s: %v", path, err)
	}
}

func itemByRel(items []Item, rel string) (Item, bool) {
	for _, it := range items {
		if it.RelativePath == rel {
			return it, true
		}
	}
	return Item{}, false
}

func relList(items []Item) []string {
	out := make([]string, len(items))
	for i, it := range items {
		out[i] = it.RelativePath
	}
	return out
}

func TestPolicyValidate(t *testing.T) {
	cases := []struct {
		name    string
		policy  Policy
		wantErr bool
	}{
		{"empty policy", Policy{}, true},
		{"older than zero", Policy{HasOlderThan: true, OlderThan: 0}, true},
		{"older than negative", Policy{HasOlderThan: true, OlderThan: -time.Hour}, true},
		{"keep newest negative", Policy{HasKeepNewest: true, KeepNewest: -1}, true},
		{"keep newest zero allowed", Policy{HasKeepNewest: true, KeepNewest: 0}, false},
		{"max files negative", Policy{HasMaxFiles: true, MaxFiles: -1}, true},
		{"max files zero allowed", Policy{HasMaxFiles: true, MaxFiles: 0}, false},
		{"sort mtime valid", Policy{HasMaxFiles: true, MaxFiles: 2, Sort: SortMTime}, false},
		{"sort name valid", Policy{HasMaxFiles: true, MaxFiles: 2, Sort: SortName}, false},
		{"sort invalid", Policy{HasMaxFiles: true, MaxFiles: 2, Sort: "size"}, true},
		{"sort name alone invalid", Policy{Sort: SortName}, true},
		{"max size zero", Policy{HasMaxSize: true, MaxSizeBytes: 0}, true},
		{"max size negative", Policy{HasMaxSize: true, MaxSizeBytes: -10}, true},
		{"dated only without units", Policy{HasOlderThan: true, OlderThan: time.Hour, DatedOnly: true}, true},
		{"max depth negative", Policy{HasOlderThan: true, OlderThan: time.Hour, MaxDepth: -1}, true},
		{"units with max depth", Policy{HasOlderThan: true, OlderThan: time.Hour, Units: true, MaxDepth: 1}, true},
		{"invalid exclude glob", Policy{HasOlderThan: true, OlderThan: time.Hour, ExcludePatterns: []string{"[unclosed"}}, true},
		{"empty exclude glob", Policy{HasOlderThan: true, OlderThan: time.Hour, ExcludePatterns: []string{"   "}}, true},
		{"valid combined", Policy{
			HasOlderThan:    true,
			OlderThan:       24 * time.Hour,
			HasKeepNewest:   true,
			KeepNewest:      3,
			HasMaxSize:      true,
			MaxSizeBytes:    1024,
			Units:           true,
			DatedOnly:       true,
			ExcludePatterns: []string{"*.keep", `sub\*.tmp`, "item[1].log"},
			PinNames:        []string{"README", "2026-01-01"},
		}, false},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			err := tc.policy.Validate()
			if tc.wantErr && err == nil {
				t.Fatalf("expected error, got nil")
			}
			if !tc.wantErr && err != nil {
				t.Fatalf("unexpected error: %v", err)
			}
		})
	}
}

func TestParseUnitDate(t *testing.T) {
	loc := time.Local
	cases := []struct {
		name   string
		input  string
		wantOK bool
		want   time.Time
	}{
		{"compact underscore", "run_20261223_143059", true, time.Date(2026, 12, 23, 14, 30, 59, 0, loc)},
		{"compact dash", "20261223-010203-out", true, time.Date(2026, 12, 23, 1, 2, 3, 0, loc)},
		{"dash datetime", "backup-2026-12-23_14-30-59-win", true, time.Date(2026, 12, 23, 14, 30, 59, 0, loc)},
		{"dash compact time", "2026-12-23_143059", true, time.Date(2026, 12, 23, 14, 30, 59, 0, loc)},
		{"iso dash lower t", "2026-12-23t09-15-00", true, time.Date(2026, 12, 23, 9, 15, 0, 0, loc)},
		{"iso dash upper T", "2026-12-23T09-15-00", true, time.Date(2026, 12, 23, 9, 15, 0, 0, loc)},
		{"dash date", "evidence-2026-12-23", true, time.Date(2026, 12, 23, 0, 0, 0, 0, loc)},
		{"compact date", "logs_20261223_ok", true, time.Date(2026, 12, 23, 0, 0, 0, 0, loc)},
		{"short stamp", "v2612231430", true, time.Date(2026, 12, 23, 14, 30, 0, 0, loc)},
		{"leap year compact", "20240229", true, time.Date(2024, 2, 29, 0, 0, 0, 0, loc)},
		{"leap year short", "2402291000", true, time.Date(2024, 2, 29, 10, 0, 0, 0, loc)},
		{"skip invalid then valid", "20260230_20260301", true, time.Date(2026, 3, 1, 0, 0, 0, 0, loc)},
		{"fallback from invalid time to date", "20261223_999999", true, time.Date(2026, 12, 23, 0, 0, 0, 0, loc)},
		{"non-leap rejected", "20260229", false, time.Time{}},
		{"invalid month rejected", "20261301", false, time.Time{}},
		{"12 digits not matched", "202612231430", false, time.Time{}},
		{"10 digits invalid month", "2026122314", false, time.Time{}},
		{"undated name", "cache-shared", false, time.Time{}},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			got, ok := ParseUnitDate(tc.input)
			if ok != tc.wantOK {
				t.Fatalf("ParseUnitDate(%q): ok=%v want %v (got %v)", tc.input, ok, tc.wantOK, got)
			}
			if ok && !got.Equal(tc.want) {
				t.Fatalf("ParseUnitDate(%q): got %v want %v", tc.input, got, tc.want)
			}
		})
	}
}

func TestPlanOlderThan(t *testing.T) {
	root := t.TempDir()
	now := time.Date(2026, 12, 23, 12, 0, 0, 0, time.Local)
	writeSizedFile(t, filepath.Join(root, "new.log"), 10, now.Add(-1*time.Hour))
	writeSizedFile(t, filepath.Join(root, "exact.log"), 20, now.Add(-24*time.Hour))
	writeSizedFile(t, filepath.Join(root, "old.log"), 30, now.Add(-24*time.Hour-time.Second))

	plan, err := BuildPlan(root, Policy{HasOlderThan: true, OlderThan: 24 * time.Hour}, PlanOptions{Now: now})
	if err != nil {
		t.Fatalf("BuildPlan: %v", err)
	}
	if got := strings.Join(relList(plan.Candidates), ","); got != "old.log" {
		t.Fatalf("candidates=%q want old.log", got)
	}
	if c, _ := itemByRel(plan.Candidates, "old.log"); c.RemoveReason != ReasonOlderThan || c.Reason != ReasonOlderThan {
		t.Fatalf("old.log reason=%q/%q want %q", c.RemoveReason, c.Reason, ReasonOlderThan)
	}
	for _, kept := range []string{"new.log", "exact.log"} {
		it, ok := itemByRel(plan.Kept, kept)
		if !ok || it.KeepReason != ReasonWithinAge {
			t.Fatalf("%s kept=%v reason=%q want %q", kept, ok, it.KeepReason, ReasonWithinAge)
		}
	}
	if plan.ReclaimBytes != 30 || plan.KeptBytes != 30 || plan.TotalBytes != 60 {
		t.Fatalf("bytes reclaim=%d kept=%d total=%d want 30/30/60", plan.ReclaimBytes, plan.KeptBytes, plan.TotalBytes)
	}
}

func TestPlanKeepNewestOnly(t *testing.T) {
	root := t.TempDir()
	now := time.Date(2026, 12, 23, 12, 0, 0, 0, time.Local)
	writeSizedFile(t, filepath.Join(root, "f1.bin"), 10, now.Add(-1*time.Hour))
	writeSizedFile(t, filepath.Join(root, "f2.bin"), 20, now.Add(-2*time.Hour))
	writeSizedFile(t, filepath.Join(root, "f3.bin"), 30, now.Add(-3*time.Hour))

	plan, err := BuildPlan(root, Policy{HasKeepNewest: true, KeepNewest: 2}, PlanOptions{Now: now})
	if err != nil {
		t.Fatalf("BuildPlan: %v", err)
	}
	if got := strings.Join(relList(plan.Candidates), ","); got != "f3.bin" {
		t.Fatalf("candidates=%q want f3.bin", got)
	}
	if it, _ := itemByRel(plan.Candidates, "f3.bin"); it.RemoveReason != ReasonExceedsKeepNewest {
		t.Fatalf("f3.bin reason=%q want %q", it.RemoveReason, ReasonExceedsKeepNewest)
	}
	for _, name := range []string{"f1.bin", "f2.bin"} {
		if it, ok := itemByRel(plan.Kept, name); !ok || it.KeepReason != ReasonKeepNewest {
			t.Fatalf("%s kept=%v reason=%q want %q", name, ok, it.KeepReason, ReasonKeepNewest)
		}
	}

	planZero, err := BuildPlan(root, Policy{HasKeepNewest: true, KeepNewest: 0}, PlanOptions{Now: now})
	if err != nil {
		t.Fatalf("BuildPlan keep=0: %v", err)
	}
	if len(planZero.Candidates) != 3 || len(planZero.Kept) != 0 {
		t.Fatalf("keep=0 candidates=%d kept=%d want 3/0", len(planZero.Candidates), len(planZero.Kept))
	}
}

func TestPlanMaxSizeOnly(t *testing.T) {
	root := t.TempDir()
	now := time.Date(2026, 12, 23, 12, 0, 0, 0, time.Local)
	writeSizedFile(t, filepath.Join(root, "newest.bin"), 40, now.Add(-1*time.Hour))
	writeSizedFile(t, filepath.Join(root, "mid.bin"), 40, now.Add(-2*time.Hour))
	writeSizedFile(t, filepath.Join(root, "oldest.bin"), 40, now.Add(-3*time.Hour))

	plan, err := BuildPlan(root, Policy{HasMaxSize: true, MaxSizeBytes: 85}, PlanOptions{Now: now})
	if err != nil {
		t.Fatalf("BuildPlan: %v", err)
	}
	if got := strings.Join(relList(plan.Candidates), ","); got != "oldest.bin" {
		t.Fatalf("candidates=%q want oldest.bin", got)
	}
	if it, _ := itemByRel(plan.Candidates, "oldest.bin"); it.RemoveReason != ReasonOverSizeCap {
		t.Fatalf("oldest.bin reason=%q want %q", it.RemoveReason, ReasonOverSizeCap)
	}
	for _, name := range []string{"newest.bin", "mid.bin"} {
		if it, ok := itemByRel(plan.Kept, name); !ok || it.KeepReason != ReasonWithinSizeCap {
			t.Fatalf("%s kept=%v reason=%q want %q", name, ok, it.KeepReason, ReasonWithinSizeCap)
		}
	}
	if plan.BudgetWarning || plan.KeptBytes != 80 || plan.ReclaimBytes != 40 {
		t.Fatalf("warn=%v kept=%d reclaim=%d want false/80/40", plan.BudgetWarning, plan.KeptBytes, plan.ReclaimBytes)
	}
}

func TestPlanCombinedRulesAndBudgetWarning(t *testing.T) {
	root := t.TempDir()
	now := time.Date(2026, 12, 23, 12, 0, 0, 0, time.Local)
	writeSizedFile(t, filepath.Join(root, "n1.bin"), 50, now.Add(-1*24*time.Hour))  // newest -> keep-newest
	writeSizedFile(t, filepath.Join(root, "s1.bin"), 30, now.Add(-2*24*time.Hour))  // within age + size
	writeSizedFile(t, filepath.Join(root, "s2.bin"), 30, now.Add(-3*24*time.Hour))  // within age, evicted by size cap
	writeSizedFile(t, filepath.Join(root, "o1.bin"), 30, now.Add(-12*24*time.Hour)) // older-than

	plan, err := BuildPlan(root, Policy{
		HasOlderThan:  true,
		OlderThan:     7 * 24 * time.Hour,
		HasKeepNewest: true,
		KeepNewest:    1,
		HasMaxSize:    true,
		MaxSizeBytes:  80,
	}, PlanOptions{Now: now})
	if err != nil {
		t.Fatalf("BuildPlan: %v", err)
	}
	if it, ok := itemByRel(plan.Kept, "n1.bin"); !ok || it.KeepReason != ReasonKeepNewest {
		t.Fatalf("n1.bin kept=%v reason=%q want %q", ok, it.KeepReason, ReasonKeepNewest)
	}
	if it, ok := itemByRel(plan.Kept, "s1.bin"); !ok || it.KeepReason != ReasonWithinRules {
		t.Fatalf("s1.bin kept=%v reason=%q want %q", ok, it.KeepReason, ReasonWithinRules)
	}
	if it, ok := itemByRel(plan.Candidates, "s2.bin"); !ok || it.RemoveReason != ReasonOverSizeCap {
		t.Fatalf("s2.bin cand=%v reason=%q want %q", ok, it.RemoveReason, ReasonOverSizeCap)
	}
	if it, ok := itemByRel(plan.Candidates, "o1.bin"); !ok || it.RemoveReason != ReasonOlderThan {
		t.Fatalf("o1.bin cand=%v reason=%q want %q", ok, it.RemoveReason, ReasonOlderThan)
	}
	if plan.BudgetWarning || plan.KeptBytes != 80 || plan.ReclaimBytes != 60 || plan.TotalBytes != 140 {
		t.Fatalf("warn=%v bytes=%d/%d/%d want false/80/60/140", plan.BudgetWarning, plan.KeptBytes, plan.ReclaimBytes, plan.TotalBytes)
	}

	// Protected keep-newest item older than OlderThan and larger than cap is kept with BudgetWarning.
	oldRoot := t.TempDir()
	writeSizedFile(t, filepath.Join(oldRoot, "p1.bin"), 50, now.Add(-10*24*time.Hour))
	writeSizedFile(t, filepath.Join(oldRoot, "p2.bin"), 30, now.Add(-12*24*time.Hour))
	planWarn, err := BuildPlan(oldRoot, Policy{
		HasOlderThan:  true,
		OlderThan:     7 * 24 * time.Hour,
		HasKeepNewest: true,
		KeepNewest:    1,
		HasMaxSize:    true,
		MaxSizeBytes:  20,
	}, PlanOptions{Now: now})
	if err != nil {
		t.Fatalf("BuildPlan warn: %v", err)
	}
	if !planWarn.BudgetWarning || planWarn.KeptBytes != 50 || planWarn.ReclaimBytes != 30 {
		t.Fatalf("warn=%v kept=%d reclaim=%d want true/50/30", planWarn.BudgetWarning, planWarn.KeptBytes, planWarn.ReclaimBytes)
	}
	if it, ok := itemByRel(planWarn.Kept, "p1.bin"); !ok || it.KeepReason != ReasonKeepNewest {
		t.Fatalf("p1.bin should remain kept under keep-newest, got ok=%v reason=%q", ok, it.KeepReason)
	}
	if it, ok := itemByRel(planWarn.Candidates, "p2.bin"); !ok || it.RemoveReason != ReasonOlderThan {
		t.Fatalf("p2.bin cand=%v reason=%q want %q", ok, it.RemoveReason, ReasonOlderThan)
	}
}

func TestPlanExclusionsAndPins(t *testing.T) {
	root := t.TempDir()
	now := time.Date(2026, 12, 23, 12, 0, 0, 0, time.Local)
	old := now.Add(-30 * 24 * time.Hour)
	writeSizedFile(t, filepath.Join(root, "keep.txt"), 100, old)
	writeSizedFile(t, filepath.Join(root, "sub", "data.keep"), 100, old)
	writeSizedFile(t, filepath.Join(root, "sub", "note[1].log"), 100, old)
	writeSizedFile(t, filepath.Join(root, "skipdir", "a.tmp"), 100, old)
	writeSizedFile(t, filepath.Join(root, "drop.tmp"), 100, old)
	writeSizedFile(t, filepath.Join(root, "newest.tmp"), 100, now.Add(-1*time.Hour))

	plan, err := BuildPlan(root, Policy{
		HasOlderThan:    true,
		OlderThan:       7 * 24 * time.Hour,
		HasKeepNewest:   true,
		KeepNewest:      1,
		HasMaxSize:      true,
		MaxSizeBytes:    150,
		ExcludePatterns: []string{"*.KEEP", `skipdir\*.tmp`, "note[1].log"},
		PinNames:        []string{"KEEP.TXT", "sub/data.keep"},
	}, PlanOptions{Now: now})
	if err != nil {
		t.Fatalf("BuildPlan: %v", err)
	}
	wantReasons := map[string]string{
		"keep.txt":        ReasonPinned,
		"sub/data.keep":   ReasonPinned,
		"sub/note[1].log": ReasonExcluded,
		"skipdir/a.tmp":   ReasonExcluded,
		"newest.tmp":      ReasonKeepNewest,
	}
	for rel, want := range wantReasons {
		it, ok := itemByRel(plan.Kept, rel)
		if !ok || it.KeepReason != want {
			t.Fatalf("%s kept=%v reason=%q want %q", rel, ok, it.KeepReason, want)
		}
	}
	if got := strings.Join(relList(plan.Candidates), ","); got != "drop.tmp" {
		t.Fatalf("candidates=%q want drop.tmp", got)
	}
	if !plan.BudgetWarning {
		t.Fatalf("expected BudgetWarning=true when protected items total 500 > 150")
	}
}

func TestPlanUnitsAndDatedOnly(t *testing.T) {
	root := t.TempDir()
	now := time.Date(2026, 12, 23, 12, 0, 0, 0, time.Local)
	// Root-level regular file must never be removed in Units mode.
	writeSizedFile(t, filepath.Join(root, "README.md"), 999, now.Add(-90*24*time.Hour))
	// Dated unit whose folder name is older than its file mtime.
	writeSizedFile(t, filepath.Join(root, "run_2026-11-01", "a.bin"), 10, now)
	writeSizedFile(t, filepath.Join(root, "run_2026-11-01", "nested", "b.bin"), 15, now)
	// Newer dated unit.
	writeSizedFile(t, filepath.Join(root, "run_2026-12-22", "c.bin"), 20, now.Add(-40*24*time.Hour))
	// Undated unit with old inner file.
	writeSizedFile(t, filepath.Join(root, "scratch-old", "x.bin"), 25, now.Add(-40*24*time.Hour))
	// Empty undated unit with old directory mtime.
	emptyDir := filepath.Join(root, "empty-old")
	if err := os.MkdirAll(emptyDir, 0o755); err != nil {
		t.Fatal(err)
	}
	oldDirTime := now.Add(-45 * 24 * time.Hour)
	if err := os.Chtimes(emptyDir, oldDirTime, oldDirTime); err != nil {
		t.Fatal(err)
	}

	planDatedOnly, err := BuildPlan(root, Policy{
		HasOlderThan: true,
		OlderThan:    7 * 24 * time.Hour,
		Units:        true,
		DatedOnly:    true,
	}, PlanOptions{Now: now})
	if err != nil {
		t.Fatalf("BuildPlan dated-only: %v", err)
	}
	if len(planDatedOnly.NotUnitFiles) != 1 || planDatedOnly.NotUnitFiles[0].Name != "README.md" {
		t.Fatalf("expected README.md in NotUnitFiles, got %+v", planDatedOnly.NotUnitFiles)
	}
	if got := strings.Join(relList(planDatedOnly.Candidates), ","); got != "run_2026-11-01" {
		t.Fatalf("dated-only candidates=%q want run_2026-11-01", got)
	}
	if u, _ := itemByRel(planDatedOnly.Candidates, "run_2026-11-01"); u.SizeBytes != 25 || u.FileCount != 2 || u.DateSource != DateSourceName || !u.IsDir {
		t.Fatalf("unexpected unit stats: %+v", u)
	}
	for _, rel := range []string{"scratch-old", "empty-old"} {
		if it, ok := itemByRel(planDatedOnly.Kept, rel); !ok || it.KeepReason != ReasonNotDated {
			t.Fatalf("%s kept=%v reason=%q want %q", rel, ok, it.KeepReason, ReasonNotDated)
		}
	}

	planAllUnits, err := BuildPlan(root, Policy{
		HasOlderThan: true,
		OlderThan:    7 * 24 * time.Hour,
		Units:        true,
		DatedOnly:    false,
	}, PlanOptions{Now: now})
	if err != nil {
		t.Fatalf("BuildPlan all units: %v", err)
	}
	for _, rel := range []string{"run_2026-11-01", "scratch-old", "empty-old"} {
		if _, ok := itemByRel(planAllUnits.Candidates, rel); !ok {
			t.Fatalf("expected %s in candidates, got %v", rel, relList(planAllUnits.Candidates))
		}
	}
	if u, _ := itemByRel(planAllUnits.Candidates, "scratch-old"); u.DateSource != DateSourceMTime {
		t.Fatalf("scratch-old dateSource=%q want %q", u.DateSource, DateSourceMTime)
	}
	if u, _ := itemByRel(planAllUnits.Candidates, "empty-old"); u.DateSource != DateSourceMTime || u.FileCount != 0 {
		t.Fatalf("empty-old unexpected: %+v", u)
	}
}

func TestScanMaxDepth(t *testing.T) {
	root := t.TempDir()
	now := time.Date(2026, 12, 23, 12, 0, 0, 0, time.Local)
	writeSizedFile(t, filepath.Join(root, "d1.txt"), 1, now)
	writeSizedFile(t, filepath.Join(root, "a", "d2.txt"), 1, now)
	writeSizedFile(t, filepath.Join(root, "a", "b", "d3.txt"), 1, now)

	for _, tc := range []struct {
		depth int
		want  int
	}{{1, 1}, {2, 2}, {0, 3}} {
		res, err := Scan(root, Policy{MaxDepth: tc.depth})
		if err != nil {
			t.Fatalf("depth %d: %v", tc.depth, err)
		}
		if len(res.Items) != tc.want {
			t.Fatalf("depth %d: got %d items (%v), want %d", tc.depth, len(res.Items), relList(res.Items), tc.want)
		}
	}
}

func TestScanDoesNotFollowReparseLinks(t *testing.T) {
	base := t.TempDir()
	root := filepath.Join(base, "target")
	outside := filepath.Join(base, "outside")
	now := time.Date(2026, 12, 23, 12, 0, 0, 0, time.Local)
	writeSizedFile(t, filepath.Join(root, "safe.txt"), 10, now.Add(-10*24*time.Hour))
	writeSizedFile(t, filepath.Join(outside, "secret.txt"), 999, now.Add(-10*24*time.Hour))
	link := filepath.Join(root, "ext-link")
	if out, err := exec.Command("cmd", "/c", "mklink", "/J", link, outside).CombinedOutput(); err != nil {
		t.Skipf("mklink /J unavailable (%v: %s)", err, out)
	}

	// Files mode skips the junction without traversing outside.
	plan, err := BuildPlan(root, Policy{HasOlderThan: true, OlderThan: 24 * time.Hour}, PlanOptions{Now: now})
	if err != nil {
		t.Fatalf("BuildPlan files: %v", err)
	}
	if plan.SkippedLinks != 1 || len(plan.Skipped) != 1 || plan.Skipped[0].Reason != ReasonReparseLink {
		t.Fatalf("expected 1 reparse-link skip, got count=%d skipped=%+v", plan.SkippedLinks, plan.Skipped)
	}
	if got := strings.Join(relList(plan.Candidates), ","); got != "safe.txt" {
		t.Fatalf("candidates=%q want safe.txt", got)
	}

	// Units mode skips a junction unit and a junction inside a unit folder.
	unitRoot := filepath.Join(base, "units")
	unitDir := filepath.Join(unitRoot, "2026-11-01")
	writeSizedFile(t, filepath.Join(unitDir, "in.txt"), 15, now.Add(-10*24*time.Hour))
	unitLink := filepath.Join(unitRoot, "2026-11-02")
	innerLink := filepath.Join(unitDir, "inner-link")
	if out, err := exec.Command("cmd", "/c", "mklink", "/J", unitLink, outside).CombinedOutput(); err != nil {
		t.Skipf("mklink /J unit unavailable (%v: %s)", err, out)
	}
	if out, err := exec.Command("cmd", "/c", "mklink", "/J", innerLink, outside).CombinedOutput(); err != nil {
		t.Skipf("mklink /J inner unavailable (%v: %s)", err, out)
	}
	unitPlan, err := BuildPlan(unitRoot, Policy{HasOlderThan: true, OlderThan: 24 * time.Hour, Units: true}, PlanOptions{Now: now})
	if err != nil {
		t.Fatalf("BuildPlan units: %v", err)
	}
	if unitPlan.SkippedLinks != 2 || unitPlan.TotalBytes != 15 {
		t.Fatalf("unit skippedLinks=%d totalBytes=%d want 2/15", unitPlan.SkippedLinks, unitPlan.TotalBytes)
	}
	if got := strings.Join(relList(unitPlan.Candidates), ","); got != "2026-11-01" {
		t.Fatalf("unit candidates=%q want 2026-11-01", got)
	}

	// Reparse-point scan root itself is never traversed.
	rootLink := filepath.Join(base, "root-link")
	if out, err := exec.Command("cmd", "/c", "mklink", "/J", rootLink, outside).CombinedOutput(); err != nil {
		t.Skipf("mklink /J root unavailable (%v: %s)", err, out)
	}
	rootPlan, err := BuildPlan(rootLink, Policy{HasOlderThan: true, OlderThan: 24 * time.Hour}, PlanOptions{Now: now})
	if err != nil {
		t.Fatalf("BuildPlan root link: %v", err)
	}
	if rootPlan.SkippedLinks != 1 || len(rootPlan.Candidates) != 0 || rootPlan.ScannedItems != 0 {
		t.Fatalf("root link should not be traversed: %+v", rootPlan)
	}
}

func TestPlanTieBreakingAndZeroMatch(t *testing.T) {
	root := t.TempDir()
	now := time.Date(2026, 12, 23, 12, 0, 0, 0, time.Local)
	sameTime := now.Add(-1 * time.Hour)
	writeSizedFile(t, filepath.Join(root, "b.log"), 10, sameTime)
	writeSizedFile(t, filepath.Join(root, "A.log"), 10, sameTime)
	writeSizedFile(t, filepath.Join(root, "c.log"), 10, sameTime)

	plan, err := BuildPlan(root, Policy{HasKeepNewest: true, KeepNewest: 1}, PlanOptions{Now: now})
	if err != nil {
		t.Fatalf("BuildPlan: %v", err)
	}
	if got := strings.Join(relList(plan.Kept), ","); got != "A.log" {
		t.Fatalf("tie kept=%q want A.log", got)
	}
	if got := strings.Join(relList(plan.Candidates), ","); got != "b.log,c.log" {
		t.Fatalf("tie candidates=%q want b.log,c.log", got)
	}

	// Zero matches in non-empty folder.
	noMatch, err := BuildPlan(root, Policy{HasOlderThan: true, OlderThan: 7 * 24 * time.Hour}, PlanOptions{Now: now})
	if err != nil {
		t.Fatalf("BuildPlan noMatch: %v", err)
	}
	if noMatch.Candidates == nil || len(noMatch.Candidates) != 0 || noMatch.ReclaimBytes != 0 {
		t.Fatalf("expected empty non-nil candidates, got %+v", noMatch.Candidates)
	}

	// Empty folder.
	empty := t.TempDir()
	emptyPlan, err := BuildPlan(empty, Policy{HasOlderThan: true, OlderThan: 24 * time.Hour}, PlanOptions{Now: now})
	if err != nil {
		t.Fatalf("BuildPlan empty: %v", err)
	}
	if emptyPlan.Candidates == nil || len(emptyPlan.Candidates) != 0 || emptyPlan.ScannedItems != 0 {
		t.Fatalf("expected empty plan, got %+v", emptyPlan)
	}
}

func TestPlanLockChecker(t *testing.T) {
	root := t.TempDir()
	now := time.Date(2026, 12, 23, 12, 0, 0, 0, time.Local)
	old := now.Add(-10 * 24 * time.Hour)
	writeSizedFile(t, filepath.Join(root, "locked.log"), 60, old)
	writeSizedFile(t, filepath.Join(root, "free.log"), 40, old)

	plan, err := BuildPlan(root, Policy{
		HasOlderThan: true,
		OlderThan:    24 * time.Hour,
		HasMaxSize:   true,
		MaxSizeBytes: 50,
	}, PlanOptions{
		Now: now,
		LockChecker: func(it Item) (bool, string) {
			if it.Name == "locked.log" {
				return true, "open in another program"
			}
			return false, ""
		},
	})
	if err != nil {
		t.Fatalf("BuildPlan: %v", err)
	}
	if got := strings.Join(relList(plan.Candidates), ","); got != "free.log" {
		t.Fatalf("candidates=%q want free.log", got)
	}
	if got := strings.Join(relList(plan.SkippedLocked), ","); got != "locked.log" {
		t.Fatalf("skippedLocked=%q want locked.log", got)
	}
	lk, ok := itemByRel(plan.Kept, "locked.log")
	if !ok || lk.KeepReason != ReasonLocked || !strings.Contains(lk.Reason, "open in another program") {
		t.Fatalf("locked.log kept=%v item=%+v", ok, lk)
	}
	if !plan.BudgetWarning || plan.ReclaimBytes != 40 || plan.KeptBytes != 60 || plan.TotalBytes != 100 {
		t.Fatalf("warn=%v bytes=%d/%d/%d want true/40/60/100", plan.BudgetWarning, plan.ReclaimBytes, plan.KeptBytes, plan.TotalBytes)
	}
}

// A project below the target is left alone whole, whatever its files' age.
func TestNestedProjectsAreKept(t *testing.T) {
	root := t.TempDir()
	old := time.Now().Add(-1000 * time.Hour)
	for _, name := range []string{"old.log", "sub/old.log", "repo/.git/objects/aa", "repo/src/main.c", "sub/app/App.SLN", "sub/app/deep/x.vb", "plain/x.bin"} {
		p := filepath.Join(root, filepath.FromSlash(name))
		if err := os.MkdirAll(filepath.Dir(p), 0o755); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(p, []byte("1"), 0o644); err != nil {
			t.Fatal(err)
		}
		if err := os.Chtimes(p, old, old); err != nil {
			t.Fatal(err)
		}
	}
	names := func(items []Item) (out []string) {
		for _, it := range items {
			out = append(out, it.RelativePath)
		}
		slices.Sort(out)
		return out
	}
	policy := Policy{HasOlderThan: true, OlderThan: time.Hour}
	plan, err := BuildPlan(root, policy, PlanOptions{})
	if err != nil {
		t.Fatal(err)
	}
	if got := names(plan.Candidates); !slices.Equal(got, []string{"old.log", "plain/x.bin", "sub/old.log"}) {
		t.Errorf("files: %v", got)
	}
	var kept []string
	for _, s := range plan.Skipped {
		kept = append(kept, s.RelativePath+" "+s.Reason+" "+s.Detail)
	}
	slices.Sort(kept)
	if !slices.Equal(kept, []string{"repo project .git", "sub/app project App.SLN"}) {
		t.Errorf("skipped: %v", kept)
	}

	policy.Units = true
	if plan, err = BuildPlan(root, policy, PlanOptions{}); err != nil {
		t.Fatal(err)
	}
	if got := names(plan.Candidates); !slices.Equal(got, []string{"plain"}) {
		t.Errorf("units: %v", got)
	}
	for _, it := range plan.Kept {
		if want := map[string]string{"repo": "project: .git", "sub": "project: app/App.SLN"}[it.Name]; it.Reason != want {
			t.Errorf("%s kept for %q, want %q", it.Name, it.Reason, want)
		}
	}
}

func TestPlanMaxFilesOnly(t *testing.T) {
	root := t.TempDir()
	now := time.Date(2026, 12, 26, 12, 0, 0, 0, time.Local)
	writeSizedFile(t, filepath.Join(root, "f1.log"), 10, now.Add(-1*time.Hour))
	writeSizedFile(t, filepath.Join(root, "f2.log"), 10, now.Add(-2*time.Hour))
	writeSizedFile(t, filepath.Join(root, "f3.log"), 10, now.Add(-3*time.Hour))

	plan, err := BuildPlan(root, Policy{HasMaxFiles: true, MaxFiles: 2}, PlanOptions{Now: now})
	if err != nil {
		t.Fatalf("BuildPlan: %v", err)
	}
	if got := strings.Join(relList(plan.Candidates), ","); got != "f3.log" {
		t.Fatalf("candidates=%q want f3.log", got)
	}
	if c, _ := itemByRel(plan.Candidates, "f3.log"); c.RemoveReason != ReasonOverFileCap {
		t.Fatalf("f3.log reason=%q want %q", c.RemoveReason, ReasonOverFileCap)
	}
	for _, name := range []string{"f1.log", "f2.log"} {
		if it, ok := itemByRel(plan.Kept, name); !ok || it.KeepReason != ReasonWithinFileCap {
			t.Fatalf("%s kept=%v reason=%q want %q", name, ok, it.KeepReason, ReasonWithinFileCap)
		}
	}
	if plan.BudgetWarning || len(plan.Kept) != 2 {
		t.Fatalf("warn=%v kept=%d want false/2", plan.BudgetWarning, len(plan.Kept))
	}

	// MaxFiles: 0 removes all unprotected items.
	zeroPlan, err := BuildPlan(root, Policy{HasMaxFiles: true, MaxFiles: 0}, PlanOptions{Now: now})
	if err != nil {
		t.Fatalf("BuildPlan maxFiles=0: %v", err)
	}
	if len(zeroPlan.Candidates) != 3 || len(zeroPlan.Kept) != 0 || zeroPlan.BudgetWarning {
		t.Fatalf("maxFiles=0 candidates=%d kept=%d warn=%v want 3/0/false", len(zeroPlan.Candidates), len(zeroPlan.Kept), zeroPlan.BudgetWarning)
	}

	// Protected pinned/excluded items pushing count above MaxFiles raise BudgetWarning.
	warnPlan, err := BuildPlan(root, Policy{
		HasMaxFiles:     true,
		MaxFiles:        1,
		PinNames:        []string{"f3.log"},
		ExcludePatterns: []string{"f2.log"},
	}, PlanOptions{Now: now})
	if err != nil {
		t.Fatalf("BuildPlan warn: %v", err)
	}
	if !warnPlan.BudgetWarning || len(warnPlan.Kept) != 2 || len(warnPlan.Candidates) != 1 {
		t.Fatalf("warn=%v kept=%d cand=%d want true/2/1", warnPlan.BudgetWarning, len(warnPlan.Kept), len(warnPlan.Candidates))
	}

	// Locked item pushing kept count above MaxFiles raises BudgetWarning.
	lockPlan, err := BuildPlan(root, Policy{HasMaxFiles: true, MaxFiles: 1}, PlanOptions{
		Now: now,
		LockChecker: func(it Item) (bool, string) {
			return it.Name == "f3.log", "held"
		},
	})
	if err != nil {
		t.Fatalf("BuildPlan locked: %v", err)
	}
	if !lockPlan.BudgetWarning || len(lockPlan.Kept) != 2 || len(lockPlan.SkippedLocked) != 1 || strings.Join(relList(lockPlan.Candidates), ",") != "f2.log" {
		t.Fatalf("lock warn=%v kept=%d locked=%d cand=%v want true/2/1/[f2.log]", lockPlan.BudgetWarning, len(lockPlan.Kept), len(lockPlan.SkippedLocked), relList(lockPlan.Candidates))
	}
}

func TestPlanDualBoundMaxFilesAndMaxSizeWithSortName(t *testing.T) {
	root := t.TempDir()
	now := time.Date(2026, 12, 26, 12, 0, 0, 0, time.Local)
	// Inverted mtimes: lexicographically oldest filenames have the newest mtimes.
	names := []string{
		"run-20261224-100000-1.log",
		"run-20261224-100000-2.log",
		"run-20261225-100000-3.log",
		"run-20261225-100000-4.log",
		"run-20261226-100000-5.log",
	}
	for i, name := range names {
		writeSizedFile(t, filepath.Join(root, name), 10, now.Add(-time.Duration(i)*time.Hour))
	}

	// Count cap binds tighter: 5 files / 50 bytes, MaxFiles=3, MaxSize=40 -> remove 1 & 2 (over-file-cap).
	countTight, err := BuildPlan(root, Policy{
		HasMaxFiles:  true,
		MaxFiles:     3,
		HasMaxSize:   true,
		MaxSizeBytes: 40,
		Sort:         SortName,
	}, PlanOptions{Now: now})
	if err != nil {
		t.Fatalf("BuildPlan countTight: %v", err)
	}
	if got := strings.Join(relList(countTight.Candidates), ","); got != "run-20261224-100000-2.log,run-20261224-100000-1.log" {
		t.Fatalf("countTight candidates=%q", got)
	}
	for _, n := range []string{"run-20261224-100000-1.log", "run-20261224-100000-2.log"} {
		if it, ok := itemByRel(countTight.Candidates, n); !ok || it.RemoveReason != ReasonOverFileCap {
			t.Fatalf("%s ok=%v reason=%q want %q", n, ok, it.RemoveReason, ReasonOverFileCap)
		}
	}
	for _, n := range names[2:] {
		if it, ok := itemByRel(countTight.Kept, n); !ok || it.KeepReason != ReasonWithinRules {
			t.Fatalf("%s ok=%v reason=%q want %q", n, ok, it.KeepReason, ReasonWithinRules)
		}
	}

	// Size cap binds tighter: MaxFiles=4, MaxSize=20 -> 1 removed by over-file-cap, 2 & 3 by over-size-cap.
	sizeTight, err := BuildPlan(root, Policy{
		HasMaxFiles:  true,
		MaxFiles:     4,
		HasMaxSize:   true,
		MaxSizeBytes: 20,
		Sort:         SortName,
	}, PlanOptions{Now: now})
	if err != nil {
		t.Fatalf("BuildPlan sizeTight: %v", err)
	}
	if c, ok := itemByRel(sizeTight.Candidates, "run-20261224-100000-1.log"); !ok || c.RemoveReason != ReasonOverFileCap {
		t.Fatalf("file 1 ok=%v reason=%q want %q", ok, c.RemoveReason, ReasonOverFileCap)
	}
	for _, n := range []string{"run-20261224-100000-2.log", "run-20261225-100000-3.log"} {
		if c, ok := itemByRel(sizeTight.Candidates, n); !ok || c.RemoveReason != ReasonOverSizeCap {
			t.Fatalf("%s ok=%v reason=%q want %q", n, ok, c.RemoveReason, ReasonOverSizeCap)
		}
	}
	if got := strings.Join(relList(sizeTight.Kept), ","); got != "run-20261226-100000-5.log,run-20261225-100000-4.log" {
		t.Fatalf("sizeTight kept=%q", got)
	}

	// KeepNewest acts as a minimum-keep protection floor even when KeepNewest > MaxFiles.
	floorPlan, err := BuildPlan(root, Policy{
		HasKeepNewest: true,
		KeepNewest:    4,
		HasMaxFiles:   true,
		MaxFiles:      2,
		Sort:          SortName,
	}, PlanOptions{Now: now})
	if err != nil {
		t.Fatalf("BuildPlan floor: %v", err)
	}
	if !floorPlan.BudgetWarning || len(floorPlan.Kept) != 4 || strings.Join(relList(floorPlan.Candidates), ",") != "run-20261224-100000-1.log" {
		t.Fatalf("floor warn=%v kept=%d cand=%v want true/4/[run-20261224-100000-1.log]", floorPlan.BudgetWarning, len(floorPlan.Kept), relList(floorPlan.Candidates))
	}
}
