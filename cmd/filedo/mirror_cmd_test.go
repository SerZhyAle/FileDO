//go:build windows

package main

import (
	"context"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"filedo/fsx"
	"filedo/statedir"

	"golang.org/x/sys/windows"
)

func writeMirrorTestFile(t *testing.T, path, content string, modTime time.Time) {
	t.Helper()
	if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(path, []byte(content), 0o644); err != nil {
		t.Fatal(err)
	}
	if !modTime.IsZero() {
		if err := os.Chtimes(path, modTime, modTime); err != nil {
			t.Fatal(err)
		}
	}
}

func TestMirrorVerbAliasesAndCapabilities(t *testing.T) {
	if got := verbOf("mirror"); got != "mirror" {
		t.Fatalf("verbOf(mirror) = %q, want mirror", got)
	}
	if got := verbOf("MIRROR"); got != "mirror" {
		t.Fatalf("verbOf(MIRROR) = %q, want mirror", got)
	}
	for _, alias := range list_of_flags_for_mirror {
		if !contains(list_of_flags_for_all, alias) {
			t.Errorf("alias %q missing from list_of_flags_for_all", alias)
		}
	}
	if resumeSupport("mirror") {
		t.Errorf("resumeSupport(mirror) = true, want false")
	}
	sf, sb, sd := guardrailSupport("mirror")
	if !sf || !sb || !sd {
		t.Errorf("guardrailSupport(mirror) = (%v,%v,%v), want (true,true,true)", sf, sb, sd)
	}
	caps := runModeCapsFor("mirror")
	if !caps.Turbo || !caps.Background || !caps.Verified {
		t.Errorf("runModeCapsFor(mirror) = %+v, want all true", caps)
	}
}

func TestMirrorArgsParse(t *testing.T) {
	o, err := parseMirrorArgs([]string{`C:\src`, `D:\dst`, "--strategy", "rescue", "--verify", "--by-hash", "--allow-empty-source", "--keep-empty-dirs", "--yes"})
	if err != nil {
		t.Fatalf("unexpected parse error: %v", err)
	}
	if o.src != `C:\src` || o.dst != `D:\dst` || o.strategy != "safe" || !o.prune || !o.verify || !o.byHash || !o.allowEmptySource || !o.keepEmptyDirs || !o.yes {
		t.Fatalf("unexpected parsed opts: %+v", o)
	}

	o2, err := parseMirrorArgs([]string{"srcDir", "to", "dstDir", "--strategy=balanced", "--no-prune", "-y", "--permanent"})
	if err != nil {
		t.Fatalf("unexpected parse error: %v", err)
	}
	if o2.src != "srcDir" || o2.dst != "dstDir" || o2.strategy != "balanced" || o2.prune || !o2.yes || !o2.permanent {
		t.Fatalf("unexpected parsed opts2: %+v", o2)
	}

	o3, err := parseMirrorArgs([]string{"--prune=false", "--", "-dash-src", "-dash-dst"})
	if err != nil {
		t.Fatalf("unexpected -- parse error: %v", err)
	}
	if o3.src != "-dash-src" || o3.dst != "-dash-dst" || o3.prune {
		t.Fatalf("unexpected parsed opts3: %+v", o3)
	}

	bad := [][]string{
		nil,
		{"only-one"},
		{"a", "b", "c"},
		{"a", "b", "--strategy", "bogus"},
		{"a", "b", "--unknown-flag"},
		{"a", "b", "--prune=maybe"},
		{"a", "to"},
		{"a", "b", "--strategy"},
	}
	for _, args := range bad {
		if _, err := parseMirrorArgs(args); err == nil {
			t.Errorf("parseMirrorArgs(%q) unexpectedly succeeded", args)
		}
	}
}

func TestMirrorCopyUpdatePruneAndSingleRunUndo(t *testing.T) {
	t.Setenv(statedir.EnvOverride, t.TempDir())
	_ = newFakeRecycleBackend(t)

	root := t.TempDir()
	src := filepath.Join(root, "src")
	dst := filepath.Join(root, "dst")
	tOld := time.Date(2026, 12, 1, 10, 0, 0, 0, time.UTC)
	tNew := time.Date(2026, 12, 14, 10, 0, 0, 0, time.UTC)

	writeMirrorTestFile(t, filepath.Join(src, "added.txt"), "brand-new-content", tNew)
	writeMirrorTestFile(t, filepath.Join(src, "shared.txt"), "updated-version-v2", tNew)
	writeMirrorTestFile(t, filepath.Join(src, "sub", "same.txt"), "unchanged-payload", tOld)

	writeMirrorTestFile(t, filepath.Join(dst, "shared.txt"), "older-version-v1", tOld)
	writeMirrorTestFile(t, filepath.Join(dst, "sub", "same.txt"), "unchanged-payload", tOld)
	writeMirrorTestFile(t, filepath.Join(dst, "stale-dir", "extra.txt"), "stale-payload-999", tOld)

	ans, raw, code := runJSONDispatch(t, "mirror", src, dst, "--verify", "--yes", "--json")
	if code != 0 || ans.Status != "done" {
		t.Fatalf("mirror failed: code=%d raw=%s", code, raw)
	}
	if jsonFloat64(ans.Numbers, "copiedFiles") != 1 {
		t.Fatalf("copiedFiles=%v, want 1 (raw=%s)", ans.Numbers["copiedFiles"], raw)
	}
	if jsonFloat64(ans.Numbers, "updatedFiles") != 1 {
		t.Fatalf("updatedFiles=%v, want 1 (raw=%s)", ans.Numbers["updatedFiles"], raw)
	}
	if jsonFloat64(ans.Numbers, "unchangedFiles") != 1 {
		t.Fatalf("unchangedFiles=%v, want 1 (raw=%s)", ans.Numbers["unchangedFiles"], raw)
	}
	if jsonFloat64(ans.Numbers, "prunedFiles") != 1 {
		t.Fatalf("prunedFiles=%v, want 1 (raw=%s)", ans.Numbers["prunedFiles"], raw)
	}
	if jsonFloat64(ans.Numbers, "prunedDirs") != 1 {
		t.Fatalf("prunedDirs=%v, want 1 (raw=%s)", ans.Numbers["prunedDirs"], raw)
	}
	if jsonFloat64(ans.Numbers, "verifiedFiles") != 2 {
		t.Fatalf("verifiedFiles=%v, want 2 (raw=%s)", ans.Numbers["verifiedFiles"], raw)
	}
	if jsonFloat64(ans.Numbers, "freedBytes") <= 0 {
		t.Fatalf("freedBytes=%v, want > 0 (raw=%s)", ans.Numbers["freedBytes"], raw)
	}
	if ans.Undo == nil || !ans.Undo.Available || ans.Undo.Storage != "recycle-bin" || ans.Undo.RunID <= 0 {
		t.Fatalf("unexpected undo descriptor: %+v", ans.Undo)
	}

	bAdded, err := os.ReadFile(filepath.Join(dst, "added.txt"))
	if err != nil || string(bAdded) != "brand-new-content" {
		t.Fatalf("added.txt mismatch: %q %v", bAdded, err)
	}
	bShared, err := os.ReadFile(filepath.Join(dst, "shared.txt"))
	if err != nil || string(bShared) != "updated-version-v2" {
		t.Fatalf("shared.txt mismatch: %q %v", bShared, err)
	}
	if _, err := os.Stat(filepath.Join(dst, "stale-dir", "extra.txt")); !errors.Is(err, os.ErrNotExist) {
		t.Fatalf("stale extra.txt still exists after mirror: %v", err)
	}
	if _, err := os.Stat(filepath.Join(dst, "stale-dir")); !errors.Is(err, os.ErrNotExist) {
		t.Fatalf("stale-dir still exists after mirror: %v", err)
	}

	undoAns, undoRaw, undoCode := runJSONDispatch(t, "undo", fmt.Sprintf("%d", ans.Undo.RunID), "--json")
	if undoCode != 0 || undoAns.Status != "done" {
		t.Fatalf("undo failed: code=%d raw=%s", undoCode, undoRaw)
	}
	if bOld, err := os.ReadFile(filepath.Join(dst, "shared.txt")); err != nil || string(bOld) != "older-version-v1" {
		t.Fatalf("undo did not restore overwritten shared.txt: %q %v", bOld, err)
	}
	if bExtra, err := os.ReadFile(filepath.Join(dst, "stale-dir", "extra.txt")); err != nil || string(bExtra) != "stale-payload-999" {
		t.Fatalf("undo did not restore pruned extra.txt: %q %v", bExtra, err)
	}
	if _, err := os.Stat(filepath.Join(dst, "added.txt")); !errors.Is(err, os.ErrNotExist) {
		t.Fatalf("undo did not remove newly copied added.txt: %v", err)
	}
}

// An empty folder that the mirror takes away comes back with undo, attributes included.
func TestMirrorUndoBringsRemovedEmptyFoldersBack(t *testing.T) {
	t.Setenv(statedir.EnvOverride, t.TempDir())
	_ = newFakeRecycleBackend(t)
	root := t.TempDir()
	src, dst := filepath.Join(root, "src"), filepath.Join(root, "dst")
	writeMirrorTestFile(t, filepath.Join(src, "a.txt"), "a", time.Time{})
	writeMirrorTestFile(t, filepath.Join(dst, "a.txt"), "a", time.Time{})
	inner := filepath.Join(dst, "empty", "inner")
	if err := os.MkdirAll(inner, 0o755); err != nil {
		t.Fatal(err)
	}
	fsx.SetFolderLook(filepath.Join(dst, "empty"), windows.FILE_ATTRIBUTE_HIDDEN)
	ans, raw, code := runJSONDispatch(t, "mirror", src, dst, "--yes", "--json")
	if code != 0 || jsonFloat64(ans.Numbers, "prunedDirs") != 2 || ans.Undo == nil || !ans.Undo.Available {
		t.Fatalf("code=%d raw=%s", code, raw)
	}
	if fileExists(filepath.Join(dst, "empty")) {
		t.Fatal("the empty folder is still there")
	}
	if _, raw, code := runJSONDispatch(t, "undo", fmt.Sprint(ans.Undo.RunID), "--json"); code != 0 {
		t.Fatalf("undo: code=%d raw=%s", code, raw)
	}
	if fi, err := os.Stat(inner); err != nil || !fi.IsDir() {
		t.Errorf("the empty folders did not come back: %v", err)
	}
	if fsx.FolderLook(filepath.Join(dst, "empty"))&windows.FILE_ATTRIBUTE_HIDDEN == 0 {
		t.Error("the hidden folder came back shown")
	}
}

func TestMirrorEmptySourceGuardRefusesAndAllowOverride(t *testing.T) {
	t.Setenv(statedir.EnvOverride, t.TempDir())
	_ = newFakeRecycleBackend(t)

	root := t.TempDir()
	src := filepath.Join(root, "empty-src")
	dst := filepath.Join(root, "populated-dst")
	if err := os.MkdirAll(src, 0o755); err != nil {
		t.Fatal(err)
	}
	writeMirrorTestFile(t, filepath.Join(dst, "keep.txt"), "important-data", time.Time{})
	writeMirrorTestFile(t, filepath.Join(dst, "nested", "keep2.txt"), "more-data", time.Time{})

	// Must refuse even when --yes is passed.
	ans, raw, code := runJSONDispatch(t, "mirror", src, dst, "--yes", "--json")
	if code != 10 || ans.Status != "refused" || ans.Reason != reasonEmptySourceRefused {
		t.Fatalf("expected exit 10 refused empty-source-refused, got code=%d status=%q reason=%q raw=%s", code, ans.Status, ans.Reason, raw)
	}
	if ans.Next == nil || ans.Next.AllowOption != "--allow-empty-source" {
		t.Fatalf("expected next.allowOption=--allow-empty-source, got %+v", ans.Next)
	}
	if jsonFloat64(ans.Numbers, "prunedFiles") != 0 {
		t.Fatalf("prunedFiles=%v, want 0", ans.Numbers["prunedFiles"])
	}
	if _, err := os.Stat(filepath.Join(dst, "keep.txt")); err != nil {
		t.Fatalf("keep.txt was deleted despite empty-source guard: %v", err)
	}
	if _, err := os.Stat(filepath.Join(dst, "nested", "keep2.txt")); err != nil {
		t.Fatalf("keep2.txt was deleted despite empty-source guard: %v", err)
	}

	// Explicit override allows pruning into Recycle Bin with undo.
	ans2, raw2, code2 := runJSONDispatch(t, "mirror", src, dst, "--allow-empty-source", "--yes", "--json")
	if code2 != 0 || ans2.Status != "done" {
		t.Fatalf("mirror --allow-empty-source failed: code=%d raw=%s", code2, raw2)
	}
	if jsonFloat64(ans2.Numbers, "prunedFiles") != 2 {
		t.Fatalf("prunedFiles=%v, want 2 (raw=%s)", ans2.Numbers["prunedFiles"], raw2)
	}
	if ans2.Undo == nil || !ans2.Undo.Available || ans2.Undo.RunID <= 0 {
		t.Fatalf("expected undo run after --allow-empty-source prune: %+v", ans2.Undo)
	}
	if _, err := os.Stat(filepath.Join(dst, "keep.txt")); !errors.Is(err, os.ErrNotExist) {
		t.Fatalf("keep.txt still exists after --allow-empty-source: %v", err)
	}
}

func TestMirrorMidRunCopyAndVerifyFailureSkipsPrune(t *testing.T) {
	t.Run("copy failure skips prune", func(t *testing.T) {
		t.Setenv(statedir.EnvOverride, t.TempDir())
		_ = newFakeRecycleBackend(t)

		root := t.TempDir()
		src := filepath.Join(root, "src")
		dst := filepath.Join(root, "dst")
		writeMirrorTestFile(t, filepath.Join(src, "a.txt"), "aaa", time.Time{})
		writeMirrorTestFile(t, filepath.Join(src, "b.txt"), "bbb", time.Time{})
		writeMirrorTestFile(t, filepath.Join(dst, "stale.txt"), "keep-me-safe", time.Time{})

		prev := mirrorStageHook
		mirrorStageHook = func(ctx context.Context, srcAbs string, srcInfo os.FileInfo, dstAbs string, buf []byte, verify bool) (*fsx.PartialFile, string, error) {
			if filepath.Base(srcAbs) == "b.txt" {
				return nil, "", errors.New("injected mid-run read error")
			}
			return mirrorStageFileRaw(ctx, srcAbs, srcInfo, dstAbs, buf, verify)
		}
		t.Cleanup(func() { mirrorStageHook = prev })

		ans, raw, code := runJSONDispatch(t, "mirror", src, dst, "--yes", "--json")
		if code == 0 {
			t.Fatalf("expected failure when copy hook errors, raw=%s", raw)
		}
		if jsonFloat64(ans.Numbers, "prunedFiles") != 0 {
			t.Fatalf("prunedFiles=%v, want 0 when copy failed", ans.Numbers["prunedFiles"])
		}
		if ps, _ := ans.Data["pruneSkipped"].(bool); !ps {
			t.Fatalf("expected data.pruneSkipped=true, got %+v", ans.Data)
		}
		if b, err := os.ReadFile(filepath.Join(dst, "stale.txt")); err != nil || string(b) != "keep-me-safe" {
			t.Fatalf("stale.txt was not preserved after copy failure: %q %v", b, err)
		}
	})

	t.Run("verify mismatch skips prune and keeps old target", func(t *testing.T) {
		t.Setenv(statedir.EnvOverride, t.TempDir())
		_ = newFakeRecycleBackend(t)

		root := t.TempDir()
		src := filepath.Join(root, "src")
		dst := filepath.Join(root, "dst")
		tOld := time.Date(2026, 12, 1, 10, 0, 0, 0, time.UTC)
		tNew := time.Date(2026, 12, 14, 10, 0, 0, 0, time.UTC)

		writeMirrorTestFile(t, filepath.Join(src, "item.txt"), "new-good-bytes", tNew)
		writeMirrorTestFile(t, filepath.Join(dst, "item.txt"), "old-intact-bytes", tOld)
		writeMirrorTestFile(t, filepath.Join(dst, "stale.txt"), "keep-me-safe", tOld)

		prev := mirrorBeforeVerify
		mirrorBeforeVerify = func(srcAbs, partialPath, dstAbs string) {
			_ = os.WriteFile(partialPath, []byte("corrupted-part"), 0o644)
		}
		t.Cleanup(func() { mirrorBeforeVerify = prev })

		ans, raw, code := runJSONDispatch(t, "mirror", src, dst, "--verify", "--yes", "--json")
		if code != 1 || ans.Status != "defect" {
			t.Fatalf("expected defect exit 1 on verify mismatch, got code=%d status=%q raw=%s", code, ans.Status, raw)
		}
		if jsonFloat64(ans.Numbers, "prunedFiles") != 0 {
			t.Fatalf("prunedFiles=%v, want 0 after verify mismatch", ans.Numbers["prunedFiles"])
		}
		if b, err := os.ReadFile(filepath.Join(dst, "item.txt")); err != nil || string(b) != "old-intact-bytes" {
			t.Fatalf("old destination item.txt was overwritten despite verify mismatch: %q %v", b, err)
		}
		if b, err := os.ReadFile(filepath.Join(dst, "stale.txt")); err != nil || string(b) != "keep-me-safe" {
			t.Fatalf("stale.txt was deleted despite verify mismatch: %q %v", b, err)
		}
	})
}

func TestMirrorOverlapAndProtectedDestinationRefused(t *testing.T) {
	t.Setenv(statedir.EnvOverride, t.TempDir())
	_ = newFakeRecycleBackend(t)

	root := t.TempDir()
	src := filepath.Join(root, "parent")
	nestedDst := filepath.Join(src, "child")
	nestedSrc := filepath.Join(root, "outer", "inner")
	outerDst := filepath.Join(root, "outer")
	writeMirrorTestFile(t, filepath.Join(src, "a.txt"), "x", time.Time{})
	writeMirrorTestFile(t, filepath.Join(nestedSrc, "b.txt"), "y", time.Time{})

	for _, pair := range [][2]string{
		{src, src},
		{src, nestedDst},
		{nestedSrc, outerDst},
	} {
		ans, raw, code := runJSONDispatch(t, "mirror", pair[0], pair[1], "--yes", "--json")
		if code != 10 {
			t.Fatalf("mirror(%q, %q) expected exit 10 overlap refusal, got code=%d raw=%s", pair[0], pair[1], code, raw)
		}
		if ans.Status != "refused" {
			t.Fatalf("expected refused status, got %q", ans.Status)
		}
	}

	tempRoot := os.TempDir()
	ansTemp, rawTemp, codeTemp := runJSONDispatch(t, "mirror", src, tempRoot, "--yes", "--json")
	if codeTemp != 12 || ansTemp.Reason != reasonProtectedTarget {
		t.Fatalf("expected protected-target exit 12 for TEMP dst %q, got code=%d reason=%q raw=%s", tempRoot, codeTemp, ansTemp.Reason, rawTemp)
	}
}

func TestMirrorNoPruneAndDryRunAndConfirmation(t *testing.T) {
	t.Setenv(statedir.EnvOverride, t.TempDir())
	_ = newFakeRecycleBackend(t)

	root := t.TempDir()
	src := filepath.Join(root, "src")
	dst := filepath.Join(root, "dst")
	writeMirrorTestFile(t, filepath.Join(src, "a.txt"), "aaa", time.Time{})
	writeMirrorTestFile(t, filepath.Join(dst, "stale.txt"), "keep-stale", time.Time{})

	// Without --yes when pruning is planned: must refuse confirmation.
	ansAsk, rawAsk, codeAsk := runJSONDispatch(t, "mirror", src, dst, "--json")
	if codeAsk != 10 || ansAsk.Reason != reasonNeedsConfirmation {
		t.Fatalf("expected needs-confirmation exit 10, got code=%d reason=%q raw=%s", codeAsk, ansAsk.Reason, rawAsk)
	}
	if ansAsk.Next == nil || ansAsk.Next.AllowOption != "--yes" {
		t.Fatalf("expected next.allowOption=--yes, got %+v", ansAsk.Next)
	}

	// Dry run must report counts without touching dst.
	ansDry, rawDry, codeDry := runJSONDispatch(t, "mirror", src, dst, "--dry-run", "--json")
	if codeDry != 0 || ansDry.Status != "done" {
		t.Fatalf("dry-run failed: code=%d raw=%s", codeDry, rawDry)
	}
	if jsonFloat64(ansDry.Numbers, "plannedCopiedFiles") != 1 || jsonFloat64(ansDry.Numbers, "plannedPrunedFiles") != 1 {
		t.Fatalf("unexpected dry-run planned counts: %+v", ansDry.Numbers)
	}
	if _, err := os.Stat(filepath.Join(dst, "a.txt")); !errors.Is(err, os.ErrNotExist) {
		t.Fatalf("dry-run created a.txt: %v", err)
	}

	// --no-prune copies a.txt and leaves stale.txt untouched.
	ansNoPrune, rawNP, codeNP := runJSONDispatch(t, "mirror", src, dst, "--no-prune", "--yes", "--json")
	if codeNP != 0 || ansNoPrune.Status != "done" {
		t.Fatalf("--no-prune failed: code=%d raw=%s", codeNP, rawNP)
	}
	if jsonFloat64(ansNoPrune.Numbers, "copiedFiles") != 1 || jsonFloat64(ansNoPrune.Numbers, "prunedFiles") != 0 {
		t.Fatalf("unexpected --no-prune counts: %+v", ansNoPrune.Numbers)
	}
	if _, err := os.Stat(filepath.Join(dst, "stale.txt")); err != nil {
		t.Fatalf("--no-prune removed stale.txt: %v", err)
	}
}

func TestMirrorByHashDetectsSameSizeSameMtimeEdit(t *testing.T) {
	t.Setenv(statedir.EnvOverride, t.TempDir())
	_ = newFakeRecycleBackend(t)

	root := t.TempDir()
	src := filepath.Join(root, "src")
	dst := filepath.Join(root, "dst")
	fixedTime := time.Date(2026, 12, 10, 12, 0, 0, 0, time.UTC)
	writeMirrorTestFile(t, filepath.Join(src, "doc.bin"), "NEW_DATA", fixedTime)
	writeMirrorTestFile(t, filepath.Join(dst, "doc.bin"), "OLD_DATA", fixedTime)

	// Without --by-hash, matching size + mtime is treated as unchanged.
	ans1, raw1, code1 := runJSONDispatch(t, "mirror", src, dst, "--yes", "--json")
	if code1 != 0 || jsonFloat64(ans1.Numbers, "unchangedFiles") != 1 || jsonFloat64(ans1.Numbers, "updatedFiles") != 0 {
		t.Fatalf("default mirror expected unchanged=1 updated=0, got code=%d raw=%s", code1, raw1)
	}

	// With --by-hash, differing SHA-256 updates and recycles old file.
	ans2, raw2, code2 := runJSONDispatch(t, "mirror", src, dst, "--by-hash", "--verify", "--yes", "--json")
	if code2 != 0 || jsonFloat64(ans2.Numbers, "updatedFiles") != 1 {
		t.Fatalf("--by-hash mirror expected updatedFiles=1, got code=%d raw=%s", code2, raw2)
	}
	if b, err := os.ReadFile(filepath.Join(dst, "doc.bin")); err != nil || string(b) != "NEW_DATA" {
		t.Fatalf("--by-hash did not update doc.bin: %q %v", b, err)
	}
}

func TestMirrorAtomicRefused(t *testing.T) {
	t.Setenv(statedir.EnvOverride, t.TempDir())
	root := t.TempDir()
	src := filepath.Join(root, "src")
	dst := filepath.Join(root, "dst")
	writeMirrorTestFile(t, filepath.Join(src, "a.txt"), "x", time.Time{})

	ans, raw, code := runJSONDispatch(t, "mirror", src, dst, "--atomic", "--yes", "--json")
	if code != 10 || ans.Status != "refused" {
		t.Fatalf("expected exit 10 refused for --atomic, got code=%d status=%q raw=%s", code, ans.Status, raw)
	}
}

// The text answer names what the mirror left out; "OK" alone read as "all of
// it is there".
func TestMirrorNamesSkippedLinks(t *testing.T) {
	root := t.TempDir()
	src, dst := filepath.Join(root, "src"), filepath.Join(root, "dst")
	writeMirrorTestFile(t, filepath.Join(src, "a.txt"), "a", time.Date(2026, 12, 1, 10, 0, 0, 0, time.UTC))
	makeJunction(t, filepath.Join(src, "link"), filepath.Join(src))
	for i := 0; i < 2; i++ { // the first run copies, the second finds all in sync
		out, code := run(t, root, "mirror", src, dst)
		if code != 0 || !strings.Contains(out, "Not mirrored: 1 link(s)") {
			t.Fatalf("run %d: exit %d, the skipped link is not named\n%s", i, code, out)
		}
	}
	if err := os.Remove(filepath.Join(src, "link")); err != nil {
		t.Fatal(err)
	}
	if out, _ := run(t, root, "mirror", src, dst); strings.Contains(out, "Not mirrored") {
		t.Fatalf("nothing was left out, yet the answer says so\n%s", out)
	}
}

// A duplicate move makes its target folder; undo takes the folder away again.
func TestDuplicateMoveUndoRemovesTheFolderItMade(t *testing.T) {
	t.Setenv(statedir.EnvOverride, t.TempDir())
	_ = newFakeRecycleBackend(t)
	root := t.TempDir()
	for _, n := range []string{"one.txt", "two.txt"} {
		writeMirrorTestFile(t, filepath.Join(root, "in", n), "the same content, long enough", time.Time{})
	}
	ans, raw, code := runJSONDispatch(t, filepath.Join(root, "in"), "cd", "abc", "move", filepath.Join(root, "made", "deep"), "-y", "--json")
	if code != 0 || ans.Undo == nil || !ans.Undo.Available {
		t.Fatalf("code=%d raw=%s", code, raw)
	}
	if _, raw, code := runJSONDispatch(t, "undo", fmt.Sprint(ans.Undo.RunID), "--json"); code != 0 {
		t.Fatalf("undo: code=%d raw=%s", code, raw)
	}
	if fileExists(filepath.Join(root, "made")) {
		t.Error("the folder made for the duplicates is still there")
	}
}
