package backupset

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"filedo/backupzip"
	"filedo/fsx"
	"filedo/sysfolders"
)

func writeFile(t *testing.T, p, content string) {
	t.Helper()
	if err := os.MkdirAll(filepath.Dir(p), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(p, []byte(content), 0o644); err != nil {
		t.Fatal(err)
	}
}

func TestPlanExclusionsStateAndSecrets(t *testing.T) {
	base := t.TempDir()
	proj := filepath.Join(base, "proj")
	directSecret := filepath.Join(base, "direct.key")
	linkPath := filepath.Join(proj, "linked.txt")

	writeFile(t, filepath.Join(proj, "main.go"), "package main")
	writeFile(t, filepath.Join(proj, "state", "drop.txt"), "top-state")
	writeFile(t, filepath.Join(proj, "sub", "state", "keep.txt"), "nested-state")
	writeFile(t, filepath.Join(proj, "debug.tmp"), "temp")
	writeFile(t, filepath.Join(proj, ".env"), "SECRET=1")
	writeFile(t, filepath.Join(proj, ".env.example"), "SECRET=")
	writeFile(t, filepath.Join(proj, "opted", "api-token.json"), `{"t":"x"}`)
	writeFile(t, linkPath, "fake-link")
	writeFile(t, directSecret, "PRIVATE")

	set, err := NewSet("my-set", time.Date(2026, 12, 23, 12, 0, 0, 0, time.UTC))
	if err != nil {
		t.Fatal(err)
	}
	set.Items = []Item{
		{Kind: ItemKindDir, Path: proj, Label: "Project: One"},
		{Kind: ItemKindFile, Path: directSecret},
	}
	set.Excludes = []ExcludeRule{
		{Kind: ExcludeKindPath, Pattern: "state"},
		{Kind: ExcludeKindFile, Pattern: "*.tmp"},
	}
	set.SecretIncludes = []string{"opted/api-token.json"}

	isLink := func(p string) bool { return strings.EqualFold(p, linkPath) }

	// Without SkipLinks, link is refused.
	if _, err := Plan(set, PlanOptions{IsLink: isLink}); err == nil {
		t.Fatalf("expected link refusal without SkipLinks")
	}

	plan, err := Plan(set, PlanOptions{IsLink: isLink, SkipLinks: true})
	if err != nil {
		t.Fatalf("Plan error: %v", err)
	}

	if len(plan.Items) != 2 {
		t.Fatalf("got %d items, want 2", len(plan.Items))
	}
	if plan.Items[0].ID != "01_Project_ One" || plan.Items[1].ID != "02_direct.key" {
		t.Fatalf("unexpected slot IDs: %q, %q", plan.Items[0].ID, plan.Items[1].ID)
	}
	for _, it := range plan.Items {
		if err := backupzip.CheckName(it.ID); err != nil {
			t.Fatalf("slot ID %q failed CheckName: %v", it.ID, err)
		}
	}

	// Kept files in proj: main.go, sub/state/keep.txt, .env.example, opted/api-token.json (4 files).
	// Plus directSecret (1 file) = 5 total files.
	if plan.Items[0].Files != 4 || plan.Items[1].Files != 1 || plan.Files != 5 {
		t.Fatalf("unexpected file counts: item0=%d item1=%d total=%d", plan.Items[0].Files, plan.Items[1].Files, plan.Files)
	}

	// Verify nested state was kept and top-level state was excluded.
	rels := map[string]bool{}
	for _, e := range plan.Items[0].Entries {
		if !e.Dir {
			rels[e.Rel] = true
		}
	}
	if !rels["sub/state/keep.txt"] || rels["state/drop.txt"] {
		t.Fatalf("state exclusion wrong: %+v", rels)
	}
	if !rels[".env.example"] || rels[".env"] || !rels["opted/api-token.json"] {
		t.Fatalf("secret screening wrong: %+v", rels)
	}

	if len(plan.SecretExcluded) != 1 || plan.SecretExcluded[0].Rel != ".env" {
		t.Fatalf("unexpected SecretExcluded: %+v", plan.SecretExcluded)
	}
	if len(plan.SecretIncluded) != 2 {
		t.Fatalf("unexpected SecretIncluded: %+v", plan.SecretIncluded)
	}
	if plan.SecretIncluded[0].Reason != SecretReasonIncludeSecret || plan.SecretIncluded[0].Rel != "opted/api-token.json" {
		t.Fatalf("unexpected SecretIncluded[0]: %+v", plan.SecretIncluded[0])
	}
	if plan.SecretIncluded[1].Reason != SecretReasonDirectFile || plan.SecretIncluded[1].Rel != "direct.key" {
		t.Fatalf("unexpected SecretIncluded[1]: %+v", plan.SecretIncluded[1])
	}

	if plan.Excluded != 2 {
		t.Fatalf("Excluded = %d, want 2 (%+v)", plan.Excluded, plan.ExcludedByRule)
	}
	if len(plan.SkippedLinks) != 1 || plan.SkippedLinks[0] != "01_Project_ One/linked.txt" {
		t.Fatalf("unexpected SkippedLinks: %+v", plan.SkippedLinks)
	}
}

func TestPlanRefusesSystemRootAndOverlaps(t *testing.T) {
	now := time.Date(2026, 12, 23, 12, 0, 0, 0, time.UTC)
	sysVol := `C:\`
	if sr := os.Getenv("SystemRoot"); sr != "" {
		if v := filepath.VolumeName(sr); v != "" {
			sysVol = v + `\`
		}
	}
	sysSet, _ := NewSet("sys", now)
	sysSet.Items = []Item{{Kind: ItemKindDir, Path: sysVol}}
	if _, err := Plan(sysSet, PlanOptions{}); err == nil {
		t.Fatalf("expected system volume root %q to be refused", sysVol)
	}

	base := t.TempDir()
	sub := filepath.Join(base, "sub")
	file := filepath.Join(base, "a.txt")
	writeFile(t, filepath.Join(sub, "b.txt"), "b")
	writeFile(t, file, "a")

	dupSet, _ := NewSet("dup", now)
	dupSet.Items = []Item{
		{Kind: ItemKindDir, Path: base},
		{Kind: ItemKindDir, Path: base},
	}
	if _, err := Plan(dupSet, PlanOptions{}); err == nil {
		t.Fatalf("expected duplicate dir items to be refused")
	}

	nestSet, _ := NewSet("nest", now)
	nestSet.Items = []Item{
		{Kind: ItemKindDir, Path: base},
		{Kind: ItemKindDir, Path: sub},
	}
	if _, err := Plan(nestSet, PlanOptions{}); err == nil {
		t.Fatalf("expected nested dir items to be refused")
	}

	fileOverlapSet, _ := NewSet("file-overlap", now)
	fileOverlapSet.Items = []Item{
		{Kind: ItemKindDir, Path: base},
		{Kind: ItemKindFile, Path: file},
	}
	if _, err := Plan(fileOverlapSet, PlanOptions{}); err == nil {
		t.Fatalf("expected file inside dir item to be refused")
	}
}

func TestPlanEmptyAndKindMismatch(t *testing.T) {
	now := time.Date(2026, 12, 23, 12, 0, 0, 0, time.UTC)
	emptySet, _ := NewSet("empty", now)
	if _, err := Plan(emptySet, PlanOptions{}); err == nil {
		t.Fatalf("expected empty set error")
	}

	base := t.TempDir()
	f := filepath.Join(base, "one.txt")
	writeFile(t, f, "1")

	mismatchDir, _ := NewSet("mismatch-dir", now)
	mismatchDir.Items = []Item{{Kind: ItemKindDir, Path: f}}
	if _, err := Plan(mismatchDir, PlanOptions{}); err == nil {
		t.Fatalf("expected error when dir item points at file")
	}

	mismatchFile, _ := NewSet("mismatch-file", now)
	mismatchFile.Items = []Item{{Kind: ItemKindFile, Path: base}}
	if _, err := Plan(mismatchFile, PlanOptions{}); err == nil {
		t.Fatalf("expected error when file item points at dir")
	}
}

func TestResolveSystemVolumeStrippedEnv(t *testing.T) {
	realWin := sysfolders.AuthoritativeWindowsDir()
	if realWin == "" {
		t.Fatal("AuthoritativeWindowsDir returned empty")
	}
	want, err := fsx.IdentityOf(realWin)
	if err != nil {
		t.Fatalf("fsx.IdentityOf(%q): %v", realWin, err)
	}
	t.Setenv("SystemRoot", "")
	t.Setenv("windir", "")
	got, err := resolveSystemVolume()
	if err != nil {
		t.Fatalf("stripped env resolveSystemVolume failed: %v", err)
	}
	if got.VolSerial != want.VolSerial || !got.IsVolumeRoot() {
		t.Fatalf("stripped env: got %+v, want VolSerial=%x root", got, want.VolSerial)
	}
	t.Setenv("SystemRoot", t.TempDir())
	got, err = resolveSystemVolume()
	if err != nil {
		t.Fatalf("false env resolveSystemVolume failed: %v", err)
	}
	if got.VolSerial != want.VolSerial || !got.IsVolumeRoot() {
		t.Fatalf("false env: got %+v, want VolSerial=%x root", got, want.VolSerial)
	}
}
