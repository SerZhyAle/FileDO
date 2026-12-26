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

func writeOffloadTestFile(t *testing.T, path, content string) {
	t.Helper()
	if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(path, []byte(content), 0o644); err != nil {
		t.Fatal(err)
	}
}

func jsonFloat64(m map[string]interface{}, key string) float64 {
	if m == nil {
		return 0
	}
	v, ok := m[key]
	if !ok {
		return 0
	}
	f, _ := v.(float64)
	return f
}

func TestOffloadVerbAliasesAndCapabilities(t *testing.T) {
	if got := verbOf("offload"); got != "offload" {
		t.Fatalf("verbOf(offload) = %q, want offload", got)
	}
	if got := verbOf("OFFLOAD"); got != "offload" {
		t.Fatalf("verbOf(OFFLOAD) = %q, want offload", got)
	}
	for _, alias := range list_of_flags_for_offload {
		if !contains(list_of_flags_for_all, alias) {
			t.Errorf("alias %q missing from list_of_flags_for_all", alias)
		}
	}
	if !resumeSupport("offload") {
		t.Errorf("resumeSupport(offload) = false, want true")
	}
	sf, sb, sd := guardrailSupport("offload")
	if !sf || !sb || !sd {
		t.Errorf("guardrailSupport(offload) = (%v,%v,%v), want (true,true,true)", sf, sb, sd)
	}
	caps := runModeCapsFor("offload")
	if !caps.Turbo || !caps.Background || !caps.Verified {
		t.Errorf("runModeCapsFor(offload) = %+v, want all true", caps)
	}
}

func TestOffloadArgsParse(t *testing.T) {
	o, err := parseOffloadArgs([]string{`C:\src`, `D:\dst`, "--strategy", "rescue", "--reclaim", "--yes", "--keep-empty-dirs"})
	if err != nil {
		t.Fatalf("unexpected parse error: %v", err)
	}
	if o.src != `C:\src` || o.dst != `D:\dst` || o.strategy != "safe" || !o.reclaim || !o.yes || !o.keepEmptyDirs {
		t.Fatalf("unexpected parsed opts: %+v", o)
	}

	o2, err := parseOffloadArgs([]string{"src.txt", "to", "dstDir", "--strategy=balanced", "--per-file", "-y", "--permanent"})
	if err != nil {
		t.Fatalf("unexpected parse error: %v", err)
	}
	if o2.src != "src.txt" || o2.dst != "dstDir" || o2.strategy != "balanced" || !o2.reclaim || !o2.yes || !o2.permanent {
		t.Fatalf("unexpected parsed opts2: %+v", o2)
	}

	o3, err := parseOffloadArgs([]string{"--strategy", "fast", "--", "-dash-src.txt", "-dash-dst.txt"})
	if err != nil {
		t.Fatalf("unexpected -- parse error: %v", err)
	}
	if o3.src != "-dash-src.txt" || o3.dst != "-dash-dst.txt" || o3.strategy != "fast" {
		t.Fatalf("unexpected parsed opts3: %+v", o3)
	}

	bad := [][]string{
		nil,
		{"only-one"},
		{"a", "b", "c"},
		{"a", "b", "--strategy", "bogus"},
		{"a", "b", "--unknown-flag"},
		{"a", "to"},
		{"a", "b", "--strategy"},
	}
	for _, args := range bad {
		if _, err := parseOffloadArgs(args); err == nil {
			t.Errorf("parseOffloadArgs(%q) unexpectedly succeeded", args)
		}
	}
}

func TestOffloadFolderMergeNewAndIdenticalWithUndo(t *testing.T) {
	t.Setenv(statedir.EnvOverride, t.TempDir())
	_ = newFakeRecycleBackend(t)

	root := t.TempDir()
	src := filepath.Join(root, "src")
	dst := filepath.Join(root, "dst")
	writeOffloadTestFile(t, filepath.Join(src, "new.txt"), "new-payload-123")
	writeOffloadTestFile(t, filepath.Join(src, "sub", "same.txt"), "identical-payload-456")
	writeOffloadTestFile(t, filepath.Join(dst, "sub", "same.txt"), "identical-payload-456")
	writeOffloadTestFile(t, filepath.Join(dst, "existing-other.txt"), "keep-me")

	ans, raw, code := runJSONDispatch(t, "offload", src, dst, "--yes", "--json")
	if code != 0 || ans.Status != "done" {
		t.Fatalf("offload failed: code=%d raw=%s", code, raw)
	}
	if jsonFloat64(ans.Numbers, "copiedFiles") != 1 {
		t.Fatalf("copiedFiles=%v, want 1 (raw=%s)", ans.Numbers["copiedFiles"], raw)
	}
	if jsonFloat64(ans.Numbers, "alreadyMatchingFiles") != 1 {
		t.Fatalf("alreadyMatchingFiles=%v, want 1 (raw=%s)", ans.Numbers["alreadyMatchingFiles"], raw)
	}
	if jsonFloat64(ans.Numbers, "verifiedFiles") != 2 {
		t.Fatalf("verifiedFiles=%v, want 2 (raw=%s)", ans.Numbers["verifiedFiles"], raw)
	}
	if jsonFloat64(ans.Numbers, "deletedSourceFiles") != 2 {
		t.Fatalf("deletedSourceFiles=%v, want 2 (raw=%s)", ans.Numbers["deletedSourceFiles"], raw)
	}
	if jsonFloat64(ans.Numbers, "keptSourceFiles") != 0 {
		t.Fatalf("keptSourceFiles=%v, want 0 (raw=%s)", ans.Numbers["keptSourceFiles"], raw)
	}
	if jsonFloat64(ans.Numbers, "freedBytes") <= 0 {
		t.Fatalf("freedBytes=%v, want > 0 (raw=%s)", ans.Numbers["freedBytes"], raw)
	}
	if ans.Undo == nil || !ans.Undo.Available || ans.Undo.Storage != "recycle-bin" || ans.Undo.RunID <= 0 {
		t.Fatalf("unexpected undo descriptor: %+v", ans.Undo)
	}

	bNew, err := os.ReadFile(filepath.Join(dst, "new.txt"))
	if err != nil || string(bNew) != "new-payload-123" {
		t.Fatalf("copied file missing/corrupt at dst: %q %v", bNew, err)
	}
	bKeep, err := os.ReadFile(filepath.Join(dst, "existing-other.txt"))
	if err != nil || string(bKeep) != "keep-me" {
		t.Fatalf("unrelated dst file altered: %q %v", bKeep, err)
	}
	if _, err := os.Stat(filepath.Join(src, "new.txt")); !errors.Is(err, os.ErrNotExist) {
		t.Fatalf("source new.txt still exists after offload: %v", err)
	}
	if _, err := os.Stat(filepath.Join(src, "sub", "same.txt")); !errors.Is(err, os.ErrNotExist) {
		t.Fatalf("source same.txt still exists after offload: %v", err)
	}

	undoAns, undoRaw, undoCode := runJSONDispatch(t, "undo", fmt.Sprintf("%d", ans.Undo.RunID), "--json")
	if undoCode != 0 || undoAns.Status != "done" {
		t.Fatalf("undo failed: code=%d raw=%s", undoCode, undoRaw)
	}
	restoredNew, err := os.ReadFile(filepath.Join(src, "new.txt"))
	if err != nil || string(restoredNew) != "new-payload-123" {
		t.Fatalf("undo did not restore new.txt: %q %v", restoredNew, err)
	}
	restoredSame, err := os.ReadFile(filepath.Join(src, "sub", "same.txt"))
	if err != nil || string(restoredSame) != "identical-payload-456" {
		t.Fatalf("undo did not restore same.txt: %q %v", restoredSame, err)
	}
	if _, err := os.Stat(filepath.Join(dst, "new.txt")); err != nil {
		t.Fatalf("dst new.txt must remain intact after undo: %v", err)
	}
}

// FILEDO-1280: folders without a file were removed at the source and never made at the destination.
func TestOffloadBringsEmptyFoldersAndOddNames(t *testing.T) {
	t.Setenv(statedir.EnvOverride, t.TempDir())
	_ = newFakeRecycleBackend(t)
	root := t.TempDir()
	src, dst := filepath.Join(root, "src"), filepath.Join(root, "dst")
	writeOffloadTestFile(t, filepath.Join(src, "a.txt"), "a")
	odd := fsx.Child(src, "ends.")
	if err := os.WriteFile(odd, []byte("odd"), 0o644); err != nil {
		t.Fatal(err)
	}
	if err := os.MkdirAll(filepath.Join(src, "empty", "inner"), 0o755); err != nil {
		t.Fatal(err)
	}
	fsx.SetFolderLook(filepath.Join(src, "empty"), windows.FILE_ATTRIBUTE_HIDDEN)
	if _, raw, code := runJSONDispatch(t, "offload", src, dst, "--permanent", "--yes", "--json"); code != 0 {
		t.Fatalf("code=%d raw=%s", code, raw)
	}
	if fi, err := os.Stat(filepath.Join(dst, "empty", "inner")); err != nil || !fi.IsDir() {
		t.Errorf("the empty folders did not come: %v", err)
	}
	if fsx.FolderLook(filepath.Join(dst, "empty"))&windows.FILE_ATTRIBUTE_HIDDEN == 0 {
		t.Error("the hidden folder is shown at the destination")
	}
	if got, err := os.ReadFile(fsx.Child(dst, "ends.")); err != nil || string(got) != "odd" {
		t.Errorf("name ending in a dot: %q %v", got, err)
	}
	if fileExists(src) {
		t.Error("the source folder is still there")
	}
}

// The source comes back from undo with the folders that never held a file, in both modes.
func TestOffloadUndoBringsEmptySourceFoldersBack(t *testing.T) {
	for _, mode := range [][]string{nil, {"--reclaim"}} {
		t.Setenv(statedir.EnvOverride, t.TempDir())
		_ = newFakeRecycleBackend(t)
		root := t.TempDir()
		src, dst := filepath.Join(root, "src"), filepath.Join(root, "dst")
		writeOffloadTestFile(t, filepath.Join(src, "a.txt"), "a")
		inner := filepath.Join(src, "empty", "inner")
		if err := os.MkdirAll(inner, 0o755); err != nil {
			t.Fatal(err)
		}
		fsx.SetFolderLook(filepath.Join(src, "empty"), windows.FILE_ATTRIBUTE_HIDDEN)
		ans, raw, code := runJSONDispatch(t, append([]string{"offload", src, dst, "--yes", "--json"}, mode...)...)
		if code != 0 || ans.Undo == nil || !ans.Undo.Available || fileExists(src) {
			t.Fatalf("%v: code=%d raw=%s", mode, code, raw)
		}
		if _, raw, code := runJSONDispatch(t, "undo", fmt.Sprint(ans.Undo.RunID), "--json"); code != 0 {
			t.Fatalf("%v: undo: code=%d raw=%s", mode, code, raw)
		}
		if !fileExists(filepath.Join(src, "a.txt")) || !fileExists(inner) {
			t.Errorf("%v: the source is not whole again", mode)
		}
		if fsx.FolderLook(filepath.Join(src, "empty"))&windows.FILE_ATTRIBUTE_HIDDEN == 0 {
			t.Errorf("%v: the hidden folder came back shown", mode)
		}
	}
}

func TestOffloadConflictSameNameAndSizeKeepsSource(t *testing.T) {
	t.Setenv(statedir.EnvOverride, t.TempDir())
	_ = newFakeRecycleBackend(t)

	root := t.TempDir()
	src := filepath.Join(root, "src")
	dst := filepath.Join(root, "dst")
	writeOffloadTestFile(t, filepath.Join(src, "fresh.txt"), "fresh-file")
	writeOffloadTestFile(t, filepath.Join(src, "diff.txt"), "AAAA1111")
	writeOffloadTestFile(t, filepath.Join(dst, "diff.txt"), "BBBB2222") // exact same size (8 bytes), different hash

	ans, raw, code := runJSONDispatch(t, "offload", src, dst, "--yes", "--json")
	if code != 10 || ans.Reason != reasonConflict {
		t.Fatalf("expected exit 10 reason=conflict, got code=%d reason=%q raw=%s", code, ans.Reason, raw)
	}
	if jsonFloat64(ans.Numbers, "deletedSourceFiles") != 0 {
		t.Fatalf("batch mode must delete 0 sources on conflict, got %v", ans.Numbers["deletedSourceFiles"])
	}
	if jsonFloat64(ans.Numbers, "keptSourceFiles") != 2 {
		t.Fatalf("keptSourceFiles=%v, want 2", ans.Numbers["keptSourceFiles"])
	}
	bSrc, err := os.ReadFile(filepath.Join(src, "diff.txt"))
	if err != nil || string(bSrc) != "AAAA1111" {
		t.Fatalf("conflicting source modified/deleted: %q %v", bSrc, err)
	}
	bFresh, err := os.ReadFile(filepath.Join(src, "fresh.txt"))
	if err != nil || string(bFresh) != "fresh-file" {
		t.Fatalf("batch source fresh.txt deleted despite conflict: %q %v", bFresh, err)
	}
	bDst, err := os.ReadFile(filepath.Join(dst, "diff.txt"))
	if err != nil || string(bDst) != "BBBB2222" {
		t.Fatalf("existing dst diff.txt overwritten: %q %v", bDst, err)
	}
}

func TestOffloadSingleFileIntoDestinationFolder(t *testing.T) {
	t.Setenv(statedir.EnvOverride, t.TempDir())
	_ = newFakeRecycleBackend(t)

	root := t.TempDir()
	srcFile := filepath.Join(root, "inbox", "clip.bin")
	dstDir := filepath.Join(root, "archive")
	if err := os.MkdirAll(dstDir, 0o755); err != nil {
		t.Fatal(err)
	}
	writeOffloadTestFile(t, srcFile, "single-file-bytes-0123456789")

	ans, raw, code := runJSONDispatch(t, "offload", srcFile, "to", dstDir, "--yes", "--json")
	if code != 0 || ans.Status != "done" {
		t.Fatalf("single-file offload failed: code=%d raw=%s", code, raw)
	}
	if jsonFloat64(ans.Numbers, "copiedFiles") != 1 || jsonFloat64(ans.Numbers, "verifiedFiles") != 1 || jsonFloat64(ans.Numbers, "deletedSourceFiles") != 1 {
		t.Fatalf("unexpected single-file counts: %s", raw)
	}
	if ans.Undo == nil || !ans.Undo.Available || ans.Undo.RunID <= 0 {
		t.Fatalf("expected undo runId for single-file offload: %+v", ans.Undo)
	}
	gotDst, err := os.ReadFile(filepath.Join(dstDir, "clip.bin"))
	if err != nil || string(gotDst) != "single-file-bytes-0123456789" {
		t.Fatalf("destination file missing or wrong: %q %v", gotDst, err)
	}
	if _, err := os.Stat(srcFile); !errors.Is(err, os.ErrNotExist) {
		t.Fatalf("source single file still exists: %v", err)
	}
	if _, err := os.Stat(filepath.Dir(srcFile)); err != nil {
		t.Fatalf("parent folder of single file should remain: %v", err)
	}
}

func TestOffloadSourceModifiedBeforePruneRefusesDelete(t *testing.T) {
	t.Setenv(statedir.EnvOverride, t.TempDir())
	_ = newFakeRecycleBackend(t)

	root := t.TempDir()
	src := filepath.Join(root, "src.txt")
	dst := filepath.Join(root, "dst.txt")
	writeOffloadTestFile(t, src, "original-content")

	prevHook := offloadBeforePrune
	offloadBeforePrune = func(items []offloadItem) {
		_ = os.WriteFile(src, []byte("modified-after-copy!!"), 0o644)
	}
	defer func() { offloadBeforePrune = prevHook }()

	ans, raw, code := runJSONDispatch(t, "offload", src, dst, "--yes", "--json")
	if code != 2 || ans.Reason != reasonSourceChanged {
		t.Fatalf("expected exit 2 reason=source-changed, got code=%d reason=%q raw=%s", code, ans.Reason, raw)
	}
	if jsonFloat64(ans.Numbers, "deletedSourceFiles") != 0 {
		t.Fatalf("modified source must never be deleted: %s", raw)
	}
	got, err := os.ReadFile(src)
	if err != nil || string(got) != "modified-after-copy!!" {
		t.Fatalf("modified source not preserved: %q %v", got, err)
	}
}

func TestOffloadVerifyMismatchBlocksPrune(t *testing.T) {
	t.Setenv(statedir.EnvOverride, t.TempDir())
	_ = newFakeRecycleBackend(t)

	root := t.TempDir()
	src := filepath.Join(root, "src.txt")
	dst := filepath.Join(root, "dst.txt")
	writeOffloadTestFile(t, src, "trusted-source-bytes")

	prevHook := offloadBeforeVerify
	offloadBeforeVerify = func(s, d string) {
		_ = os.WriteFile(d, []byte("corrupted-dest-bytes"), 0o644)
	}
	defer func() { offloadBeforeVerify = prevHook }()

	ans, raw, code := runJSONDispatch(t, "offload", src, dst, "--yes", "--json")
	if code != 1 || ans.Status != "defect" {
		t.Fatalf("expected defect exit 1 on verify mismatch, got code=%d status=%q raw=%s", code, ans.Status, raw)
	}
	if jsonFloat64(ans.Numbers, "deletedSourceFiles") != 0 {
		t.Fatalf("source must not be deleted on verify mismatch: %s", raw)
	}
	got, err := os.ReadFile(src)
	if err != nil || string(got) != "trusted-source-bytes" {
		t.Fatalf("source altered after verify mismatch: %q %v", got, err)
	}
}

func TestOffloadReclaimPerFileMode(t *testing.T) {
	t.Setenv(statedir.EnvOverride, t.TempDir())
	_ = newFakeRecycleBackend(t)

	root := t.TempDir()
	src := filepath.Join(root, "src")
	dst := filepath.Join(root, "dst")
	writeOffloadTestFile(t, filepath.Join(src, "a_ok.txt"), "good-bytes")
	writeOffloadTestFile(t, filepath.Join(src, "b_diff.txt"), "src-1111")
	writeOffloadTestFile(t, filepath.Join(dst, "b_diff.txt"), "dst-2222")

	ans, raw, code := runJSONDispatch(t, "offload", src, dst, "--reclaim", "--yes", "--json")
	if code != 10 || ans.Reason != reasonConflict {
		t.Fatalf("expected exit 10 reason=conflict on partial reclaim, got code=%d reason=%q raw=%s", code, ans.Reason, raw)
	}
	if jsonFloat64(ans.Numbers, "copiedFiles") != 1 || jsonFloat64(ans.Numbers, "deletedSourceFiles") != 1 || jsonFloat64(ans.Numbers, "keptSourceFiles") != 1 {
		t.Fatalf("unexpected reclaim counts: %s", raw)
	}
	if ans.Undo == nil || !ans.Undo.Available || ans.Undo.RunID <= 0 {
		t.Fatalf("expected undo descriptor for pruned file in reclaim mode: %+v", ans.Undo)
	}
	if _, err := os.Stat(filepath.Join(src, "a_ok.txt")); !errors.Is(err, os.ErrNotExist) {
		t.Fatalf("verified a_ok.txt should be pruned in reclaim mode: %v", err)
	}
	if b, err := os.ReadFile(filepath.Join(src, "b_diff.txt")); err != nil || string(b) != "src-1111" {
		t.Fatalf("conflicting b_diff.txt must stay intact in reclaim mode: %q %v", b, err)
	}
}

func TestOffloadConfirmationProtectedAndReparseRefused(t *testing.T) {
	t.Setenv(statedir.EnvOverride, t.TempDir())
	_ = newFakeRecycleBackend(t)

	root := t.TempDir()
	src := filepath.Join(root, "src.txt")
	dst := filepath.Join(root, "dst.txt")
	writeOffloadTestFile(t, src, "confirm-me")

	ansNoYes, rawNoYes, codeNoYes := runJSONDispatch(t, "offload", src, dst, "--json")
	if codeNoYes != 10 || ansNoYes.Reason != reasonNeedsConfirmation {
		t.Fatalf("expected needs-confirmation without --yes, got code=%d reason=%q raw=%s", codeNoYes, ansNoYes.Reason, rawNoYes)
	}
	if _, err := os.Stat(dst); !errors.Is(err, os.ErrNotExist) {
		t.Fatalf("dst should not exist when confirmation declined: %v", err)
	}

	ansRoot, rawRoot, codeRoot := runJSONDispatch(t, "offload", `C:\`, dst, "--yes", "--json")
	if codeRoot != 12 || ansRoot.Reason != reasonProtectedTarget {
		t.Fatalf("expected exit 12 protected-target for drive root, got code=%d reason=%q raw=%s", codeRoot, ansRoot.Reason, rawRoot)
	}

	ansAtomic, rawAtomic, codeAtomic := runJSONDispatch(t, "offload", src, dst, "--atomic", "--yes", "--json")
	if codeAtomic != 10 {
		t.Fatalf("expected exit 10 on --atomic offload, got code=%d raw=%s", codeAtomic, rawAtomic)
	}
	_ = ansAtomic
}

func TestOffloadDryRunAndGuardrails(t *testing.T) {
	t.Setenv(statedir.EnvOverride, t.TempDir())
	_ = newFakeRecycleBackend(t)

	root := t.TempDir()
	src := filepath.Join(root, "src")
	dst := filepath.Join(root, "dst")
	writeOffloadTestFile(t, filepath.Join(src, "one.txt"), "111")
	writeOffloadTestFile(t, filepath.Join(src, "two.txt"), "222")
	writeOffloadTestFile(t, filepath.Join(dst, "two.txt"), "222")

	dryAns, dryRaw, dryCode := runJSONDispatch(t, "offload", src, dst, "--dry-run", "--json")
	if dryCode != 0 || dryAns.Status != "done" {
		t.Fatalf("dry-run failed: code=%d raw=%s", dryCode, dryRaw)
	}
	if jsonFloat64(dryAns.Numbers, "plannedCopyFiles") != 1 || jsonFloat64(dryAns.Numbers, "plannedAlreadyMatchingFiles") != 1 {
		t.Fatalf("unexpected dry-run plan numbers: %s", dryRaw)
	}
	if _, err := os.Stat(filepath.Join(dst, "one.txt")); !errors.Is(err, os.ErrNotExist) {
		t.Fatalf("dry-run must not copy files: %v", err)
	}
	if _, err := os.Stat(filepath.Join(src, "one.txt")); err != nil {
		t.Fatalf("dry-run must not delete sources: %v", err)
	}

	capAns, capRaw, capCode := runJSONDispatch(t, "offload", src, dst, "--max-files", "1", "--yes", "--json")
	if capCode != 10 {
		t.Fatalf("expected exit 10 on --max-files cap, got code=%d raw=%s", capCode, capRaw)
	}
	_ = capAns
	if _, err := os.Stat(filepath.Join(dst, "one.txt")); !errors.Is(err, os.ErrNotExist) {
		t.Fatalf("guardrail refusal must not copy files: %v", err)
	}
}

func TestOffloadResumeCheckpoint(t *testing.T) {
	t.Setenv(statedir.EnvOverride, t.TempDir())
	_ = newFakeRecycleBackend(t)

	root := t.TempDir()
	src := filepath.Join(root, "src")
	dst := filepath.Join(root, "dst")
	writeOffloadTestFile(t, filepath.Join(src, "a.txt"), "alpha-data")
	writeOffloadTestFile(t, filepath.Join(src, "b.txt"), "beta-data")

	prevHook := offloadCopyHook
	offloadCopyHook = func(ctx context.Context, s string, info os.FileInfo, d string, opt fileCopyOptions) error {
		if strings.EqualFold(filepath.Base(s), "b.txt") {
			// A real stop: the handler is interrupted and the copy ends on it.
			globalInterruptHandler.Interrupt()
			return errRunStopped
		}
		return copyOneFile(ctx, s, info, d, opt)
	}

	ans1, raw1, code1 := runJSONDispatch(t, "offload", src, dst, "--strategy", "sync", "--yes", "--json")
	offloadCopyHook = prevHook
	if code1 != 16 || ans1.Next == nil || !ans1.Next.Resumable {
		t.Fatalf("expected stopped exit 16 with resumable next, got code=%d next=%+v raw=%s", code1, ans1.Next, raw1)
	}
	if _, err := os.Stat(filepath.Join(src, "a.txt")); err != nil {
		t.Fatalf("interrupted batch offload must keep a.txt: %v", err)
	}

	ans2, raw2, code2 := runJSONDispatch(t, "offload", src, dst, "--strategy", "sync", "--resume", "--yes", "--json")
	if code2 != 0 || ans2.Status != "done" {
		t.Fatalf("resumed offload failed: code=%d raw=%s", code2, raw2)
	}
	if jsonFloat64(ans2.Numbers, "alreadyMatchingFiles") != 1 || jsonFloat64(ans2.Numbers, "copiedFiles") != 1 || jsonFloat64(ans2.Numbers, "deletedSourceFiles") != 2 {
		t.Fatalf("unexpected resumed offload counts: %s", raw2)
	}
	if res, _ := ans2.Data["resumed"].(bool); !res {
		t.Fatalf("expected resumed=true in data: %s", raw2)
	}
}

func TestOffloadPermanentRequiresConfirmation(t *testing.T) {
	t.Setenv(statedir.EnvOverride, t.TempDir())
	_ = newFakeRecycleBackend(t)

	root := t.TempDir()
	src := filepath.Join(root, "src.txt")
	dst := filepath.Join(root, "dst.txt")
	writeOffloadTestFile(t, src, "permanent-offload")

	ansRef, rawRef, codeRef := runJSONDispatch(t, "offload", src, dst, "--permanent", "--json")
	if codeRef != 10 || ansRef.Reason != reasonNeedsConfirmation {
		t.Fatalf("expected needs-confirmation for --permanent without --yes, got code=%d reason=%q raw=%s", codeRef, ansRef.Reason, rawRef)
	}

	ansOK, rawOK, codeOK := runJSONDispatch(t, "offload", src, dst, "--permanent", "--yes", "--json")
	if codeOK != 0 || ansOK.Status != "done" {
		t.Fatalf("permanent offload failed: code=%d raw=%s", codeOK, rawOK)
	}
	if ansOK.Undo == nil || ansOK.Undo.Available || ansOK.Undo.Storage != "none" {
		t.Fatalf("expected non-undoable descriptor on permanent offload: %+v", ansOK.Undo)
	}
	if _, err := os.Stat(src); !errors.Is(err, os.ErrNotExist) {
		t.Fatalf("source still exists after permanent offload: %v", err)
	}
	if b, err := os.ReadFile(dst); err != nil || string(b) != "permanent-offload" {
		t.Fatalf("dst missing after permanent offload: %q %v", b, err)
	}
	_ = time.Second
}
