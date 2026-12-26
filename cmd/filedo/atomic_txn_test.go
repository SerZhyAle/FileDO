//go:build windows

package main

import (
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"testing"
	"time"

	"golang.org/x/sys/windows"
)

func openLockedHandleForTest(t *testing.T, path string, shareMode uint32) windows.Handle {
	t.Helper()
	p16, err := windows.UTF16PtrFromString(path)
	if err != nil {
		t.Fatal(err)
	}
	h, err := windows.CreateFile(p16, windows.GENERIC_READ, shareMode, nil, windows.OPEN_EXISTING, windows.FILE_ATTRIBUTE_NORMAL, 0)
	if err != nil {
		t.Fatalf("CreateFile lock %s: %v", path, err)
	}
	lockedHandlesForTest.Store(h, true)
	t.Cleanup(func() { closeLockedHandleForTest(h) })
	return h
}

// lockedHandlesForTest are the handles not closed yet: a test closes one early
// and its cleanup comes later, and a second CloseHandle would close whatever
// has taken the number since - once it was a semaphore of the Go runtime.
var lockedHandlesForTest sync.Map

func closeLockedHandleForTest(h windows.Handle) {
	if _, open := lockedHandlesForTest.LoadAndDelete(h); open {
		_ = windows.CloseHandle(h)
	}
}

func decodeAtomicReport(t *testing.T, ans machineAnswer) atomicRollbackReport {
	t.Helper()
	raw, ok := ans.Data["atomic"]
	if !ok {
		t.Fatalf("missing data.atomic in %+v", ans.Data)
	}
	b, err := json.Marshal(raw)
	if err != nil {
		t.Fatalf("marshal data.atomic: %v", err)
	}
	var report atomicRollbackReport
	if err := json.Unmarshal(b, &report); err != nil {
		t.Fatalf("unmarshal data.atomic (%s): %v", string(b), err)
	}
	return report
}

type failRestoreRecycleBackend struct {
	recycleBackend
	failErr error
}

func (f *failRestoreRecycleBackend) RestoreFile(rec recycleRecord, origPath string) error {
	return f.failErr
}

func TestAtomicFlags_ExtractAndRefusals(t *testing.T) {
	left, opts, err := extractAtomicFlags([]string{"move", "a", "b", "--atomic", "--", "--atomic"})
	if err != nil || !opts.Atomic || !opts.Explicit {
		t.Fatalf("extractAtomicFlags unexpected: left=%v opts=%+v err=%v", left, opts, err)
	}
	if len(left) != 5 || left[4] != "--atomic" {
		t.Fatalf("expected --atomic after -- preserved, got %v", left)
	}
	if _, _, err := extractAtomicFlags([]string{"move", "--atomic=maybe"}); err == nil {
		t.Fatalf("expected error on --atomic=maybe")
	}

	work, _ := setupUndoTestEnv(t)
	folder := filepath.Join(work, "wipe_dir")
	if err := os.MkdirAll(folder, 0o755); err != nil {
		t.Fatal(err)
	}
	f1 := filepath.Join(folder, "keep.txt")
	if err := os.WriteFile(f1, []byte("keep"), 0o644); err != nil {
		t.Fatal(err)
	}
	f2 := filepath.Join(work, "single.txt")
	if err := os.WriteFile(f2, []byte("single"), 0o644); err != nil {
		t.Fatal(err)
	}

	cases := [][]string{
		{"wipe", folder, "--atomic", "--yes", "--json"},
		{folder, "wipe", "--atomic", "--yes", "--json"},
		{f2, "wipe", "--atomic", "--yes", "--json"},
		{"delete", f2, "--atomic", "--permanent", "--yes", "--json"},
		{"move", f2, filepath.Join(work, "moved.txt"), "--atomic", "--no-undo", "--yes", "--json"},
		{"copy", f2, filepath.Join(work, "copied.txt"), "--atomic", "--permanent", "--json"},
		{"rehash", f2, "--atomic", "--permanent", "--json"},
	}
	for _, argv := range cases {
		ans, raw, code := runJSONDispatch(t, argv...)
		if code != 10 || ans.Reason != reasonCannotUndo {
			t.Fatalf("expected cannot-undo (10) for %v, got code=%d reason=%s raw=%s", argv, code, ans.Reason, raw)
		}
	}
	if _, err := os.Stat(f1); err != nil {
		t.Fatalf("wipe target file was touched on refusal: %v", err)
	}

	// Read-only verb refuses explicit --atomic as bad-argument.
	ansRO, rawRO, codeRO := runJSONDispatch(t, "list", work, "--atomic", "--json")
	if codeRO != 10 || ansRO.Reason != reasonBadArgument {
		t.Fatalf("expected bad-argument (10) for list --atomic, got code=%d reason=%s raw=%s", codeRO, ansRO.Reason, rawRO)
	}
}

func TestAtomicMove_LockedSecondFile(t *testing.T) {
	work, _ := setupUndoTestEnv(t)
	srcDir := filepath.Join(work, "src")
	dstDir := filepath.Join(work, "dst")
	if err := os.MkdirAll(srcDir, 0o755); err != nil {
		t.Fatal(err)
	}
	f1 := filepath.Join(srcDir, "01.txt")
	f2 := filepath.Join(srcDir, "02.txt")
	if err := os.WriteFile(f1, []byte("first"), 0o644); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(f2, []byte("second"), 0o644); err != nil {
		t.Fatal(err)
	}

	h := openLockedHandleForTest(t, f2, 0)

	// 1. Pre-flight catches locked second file before moving file 1.
	ansPre, rawPre, codePre := runJSONDispatch(t, "move", f1, f2, dstDir+string(os.PathSeparator), "--atomic", "--yes", "--json")
	if codePre == 0 || ansPre.Status == "done" {
		t.Fatalf("expected preflight failure on locked file, got code=%d raw=%s", codePre, rawPre)
	}
	repPre := decodeAtomicReport(t, ansPre)
	if !repPre.PreflightFailed || repPre.RolledBack {
		t.Fatalf("expected preflightFailed=true rolledBack=false, got %+v (%s)", repPre, rawPre)
	}
	if _, err := os.Stat(f1); err != nil {
		t.Fatalf("f1 missing after preflight refusal: %v", err)
	}

	// 2. Mid-run failure when preflight probe is bypassed rolls back file 1 cleanly.
	prevSkip := atomicSkipPreflightProbe
	atomicSkipPreflightProbe = true
	t.Cleanup(func() { atomicSkipPreflightProbe = prevSkip })

	ans, raw, code := runJSONDispatch(t, "move", f1, f2, dstDir+string(os.PathSeparator), "--atomic", "--yes", "--json")
	closeLockedHandleForTest(h)
	if code == 0 || ans.Status == "done" {
		t.Fatalf("expected failure on locked second file, got code=%d raw=%s", code, raw)
	}
	rep := decodeAtomicReport(t, ans)
	if !rep.Enabled || !rep.RolledBack || !rep.RollbackClean || rep.RevertedItems < 1 {
		t.Fatalf("unexpected atomic rollback report: %+v (%s)", rep, raw)
	}
	if ans.Undo != nil {
		t.Fatalf("expected nil undo after clean rollback, got %+v", ans.Undo)
	}
	if got, err := os.ReadFile(f1); err != nil || string(got) != "first" {
		t.Fatalf("f1 not restored to source: %q err=%v", got, err)
	}
	if entries, err := os.ReadDir(dstDir); err == nil && len(entries) != 0 {
		t.Fatalf("expected zero files left in %s, got %d entries", dstDir, len(entries))
	}
}

func TestAtomicCopy_MidRunRollbackAndCreatedDirCleanup(t *testing.T) {
	work, _ := setupUndoTestEnv(t)
	prevSkip := atomicSkipPreflightProbe
	atomicSkipPreflightProbe = true
	t.Cleanup(func() { atomicSkipPreflightProbe = prevSkip })

	srcDir := filepath.Join(work, "copy_src")
	subSrc := filepath.Join(srcDir, "sub")
	dstDir := filepath.Join(work, "copy_dst")
	if err := os.MkdirAll(subSrc, 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.MkdirAll(dstDir, 0o755); err != nil {
		t.Fatal(err)
	}
	preExisting := filepath.Join(dstDir, "existing.txt")
	if err := os.WriteFile(preExisting, []byte("keep-existing"), 0o644); err != nil {
		t.Fatal(err)
	}
	okFile := filepath.Join(subSrc, "01_ok.txt")
	lockedFile := filepath.Join(subSrc, "02_locked.txt")
	if err := os.WriteFile(okFile, []byte("copied-payload"), 0o644); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(lockedFile, []byte("locked-payload"), 0o644); err != nil {
		t.Fatal(err)
	}

	h := openLockedHandleForTest(t, lockedFile, 0)
	ans, raw, code := runJSONDispatch(t, "copy", srcDir, dstDir, "--atomic", "--json")
	closeLockedHandleForTest(h)
	if code == 0 || ans.Status == "done" {
		t.Fatalf("expected copy --atomic failure, got code=%d raw=%s", code, raw)
	}
	rep := decodeAtomicReport(t, ans)
	if !rep.RolledBack || !rep.RollbackClean {
		t.Fatalf("expected clean rollback for copy --atomic, got %+v (%s)", rep, raw)
	}
	if _, err := os.Stat(filepath.Join(dstDir, "sub")); !os.IsNotExist(err) {
		t.Fatalf("expected newly created subdir removed after rollback")
	}
	if got, err := os.ReadFile(preExisting); err != nil || string(got) != "keep-existing" {
		t.Fatalf("pre-existing file altered: %q err=%v", got, err)
	}

	// copy .. replace --atomic also restores displaced files on mid-run failure.
	repSrc := filepath.Join(work, "rep_src")
	repDst := filepath.Join(work, "rep_dst")
	if err := os.MkdirAll(repSrc, 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.MkdirAll(repDst, 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(repSrc, "01_a.txt"), []byte("new-a"), 0o644); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(repDst, "01_a.txt"), []byte("old-a"), 0o644); err != nil {
		t.Fatal(err)
	}
	repLocked := filepath.Join(repSrc, "02_b.txt")
	if err := os.WriteFile(repLocked, []byte("new-b"), 0o644); err != nil {
		t.Fatal(err)
	}
	h2 := openLockedHandleForTest(t, repLocked, 0)
	ansRep, rawRep, codeRep := runJSONDispatch(t, "copy", repSrc, repDst, "replace", "--atomic", "--json")
	closeLockedHandleForTest(h2)
	if codeRep == 0 {
		t.Fatalf("expected copy replace --atomic failure, got code=0 raw=%s", rawRep)
	}
	repReport := decodeAtomicReport(t, ansRep)
	if !repReport.RolledBack || !repReport.RollbackClean {
		t.Fatalf("expected clean rollback for copy replace --atomic, got %+v (%s)", repReport, rawRep)
	}
	if got, err := os.ReadFile(filepath.Join(repDst, "01_a.txt")); err != nil || string(got) != "old-a" {
		t.Fatalf("replaced file not reverted: %q err=%v", got, err)
	}
}

func TestAtomicDelete_MidRunRollback(t *testing.T) {
	work, _ := setupUndoTestEnv(t)
	prevSkip := atomicSkipPreflightProbe
	atomicSkipPreflightProbe = true
	t.Cleanup(func() { atomicSkipPreflightProbe = prevSkip })

	f1 := filepath.Join(work, "del1.txt")
	f2 := filepath.Join(work, "del2.txt")
	if err := os.WriteFile(f1, []byte("keep-1"), 0o644); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(f2, []byte("keep-2"), 0o644); err != nil {
		t.Fatal(err)
	}
	// Share read only (no FILE_SHARE_DELETE) so recycling f2 fails mid-run.
	h := openLockedHandleForTest(t, f2, windows.FILE_SHARE_READ)
	ans, raw, code := runJSONDispatch(t, "delete", f1, f2, "--atomic", "--yes", "--json")
	closeLockedHandleForTest(h)
	if code == 0 {
		t.Fatalf("expected delete --atomic failure, got code=0 raw=%s", raw)
	}
	rep := decodeAtomicReport(t, ans)
	if !rep.RolledBack || !rep.RollbackClean {
		t.Fatalf("expected clean rollback on delete --atomic, got %+v (%s)", rep, raw)
	}
	if got, err := os.ReadFile(f1); err != nil || string(got) != "keep-1" {
		t.Fatalf("f1 not restored by atomic delete rollback: %q err=%v", got, err)
	}
}

func TestAtomicRehash_MidRunRollback(t *testing.T) {
	work, _ := setupUndoTestEnv(t)
	prevSkip := atomicSkipPreflightProbe
	atomicSkipPreflightProbe = true
	t.Cleanup(func() { atomicSkipPreflightProbe = prevSkip })

	dir := filepath.Join(work, "rehash_dir")
	if err := os.MkdirAll(dir, 0o755); err != nil {
		t.Fatal(err)
	}
	f1 := filepath.Join(dir, "01.txt")
	f2 := filepath.Join(dir, "02.txt")
	orig1 := []byte("rehash-atomic-one\n")
	if err := os.WriteFile(f1, orig1, 0o644); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(f2, []byte("rehash-atomic-two\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	h1Hash := sha256FileHex(t, f1)

	h := openLockedHandleForTest(t, f2, 0)
	ans, raw, code := runJSONDispatch(t, "rehash", dir, "--atomic", "--json")
	closeLockedHandleForTest(h)
	if code == 0 {
		t.Fatalf("expected rehash --atomic failure, got code=0 raw=%s", raw)
	}
	rep := decodeAtomicReport(t, ans)
	if !rep.RolledBack || !rep.RollbackClean {
		t.Fatalf("expected clean rollback on rehash --atomic, got %+v (%s)", rep, raw)
	}
	if gotHash := sha256FileHex(t, f1); gotHash != h1Hash {
		t.Fatalf("f1 hash=%s, want original %s", gotHash, h1Hash)
	}
}

func TestAtomicCompareDelete_MidRunRollback(t *testing.T) {
	work, _ := setupUndoTestEnv(t)
	chdirTempCheckingDeleteReports(t, work)
	prevSkip := atomicSkipPreflightProbe
	atomicSkipPreflightProbe = true
	t.Cleanup(func() { atomicSkipPreflightProbe = prevSkip })

	src := filepath.Join(work, "cmp_src")
	dst := filepath.Join(work, "cmp_dst")
	if err := os.MkdirAll(src, 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.MkdirAll(dst, 0o755); err != nil {
		t.Fatal(err)
	}
	stamp := time.Date(2025, 7, 1, 12, 0, 0, 0, time.UTC)
	for _, name := range []string{"01.txt", "02.txt"} {
		for _, root := range []string{src, dst} {
			p := filepath.Join(root, name)
			if err := os.WriteFile(p, []byte("same-"+name), 0o644); err != nil {
				t.Fatal(err)
			}
			_ = os.Chtimes(p, stamp, stamp)
		}
	}

	h := openLockedHandleForTest(t, filepath.Join(src, "02.txt"), windows.FILE_SHARE_READ)
	ans, raw, code := runJSONDispatch(t, "compare", src, dst, "del", "source", "--atomic", "--yes", "--json")
	closeLockedHandleForTest(h)
	if code == 0 {
		t.Fatalf("expected compare del --atomic failure, got code=0 raw=%s", raw)
	}
	rep := decodeAtomicReport(t, ans)
	if !rep.RolledBack || !rep.RollbackClean {
		t.Fatalf("expected clean rollback on compare del --atomic, got %+v (%s)", rep, raw)
	}
	if got, err := os.ReadFile(filepath.Join(src, "01.txt")); err != nil || string(got) != "same-01.txt" {
		t.Fatalf("compare del file not restored: %q err=%v", got, err)
	}
}

func TestAtomicDuplicates_MidRunRollback(t *testing.T) {
	work, _ := setupUndoTestEnv(t)
	prevSkip := atomicSkipPreflightProbe
	atomicSkipPreflightProbe = true
	t.Cleanup(func() { atomicSkipPreflightProbe = prevSkip })

	dupDir := filepath.Join(work, "dup_atomic")
	if err := os.MkdirAll(dupDir, 0o755); err != nil {
		t.Fatal(err)
	}
	older := time.Date(2025, 1, 1, 10, 0, 0, 0, time.UTC)
	newer := time.Date(2025, 2, 1, 10, 0, 0, 0, time.UTC)
	g1Keep := filepath.Join(dupDir, "g1_new.txt")
	g1Victim := filepath.Join(dupDir, "g1_old.txt")
	g2Keep := filepath.Join(dupDir, "g2_new.txt")
	g2Victim := filepath.Join(dupDir, "g2_old.txt")
	for _, p := range []string{g1Keep, g1Victim} {
		if err := os.WriteFile(p, []byte("group-one-duplicate-bytes-0123456789"), 0o644); err != nil {
			t.Fatal(err)
		}
	}
	for _, p := range []string{g2Keep, g2Victim} {
		if err := os.WriteFile(p, []byte("group-two-duplicate-bytes-abcdef9876"), 0o644); err != nil {
			t.Fatal(err)
		}
	}
	// The default keeper is the newest copy by creation time (DUP-09), so that is
	// what has to be set: the modification time alone decides nothing here.
	dupSetCreated(t, g1Keep, newer, newer)
	dupSetCreated(t, g1Victim, older, older)
	dupSetCreated(t, g2Keep, newer, newer)
	dupSetCreated(t, g2Victim, older, older)

	h := openLockedHandleForTest(t, g2Victim, windows.FILE_SHARE_READ)
	ans, raw, code := runJSONDispatch(t, dupDir, "cd", "del", "-y", "--atomic", "--json")
	closeLockedHandleForTest(h)
	if code == 0 {
		t.Fatalf("expected cd del --atomic failure, got code=0 raw=%s", raw)
	}
	rep := decodeAtomicReport(t, ans)
	if !rep.RolledBack || !rep.RollbackClean {
		t.Fatalf("expected clean rollback on cd del --atomic, got %+v (%s)", rep, raw)
	}
	if _, err := os.Stat(g1Victim); err != nil {
		t.Fatalf("g1Victim not restored after atomic rollback: %v", err)
	}

	// cd move --atomic
	mvOut := filepath.Join(work, "dup_mv_out")
	h2 := openLockedHandleForTest(t, g2Victim, windows.FILE_SHARE_READ)
	ansMv, rawMv, codeMv := runJSONDispatch(t, dupDir, "cd", "move", mvOut, "-y", "--atomic", "--json")
	closeLockedHandleForTest(h2)
	if codeMv == 0 {
		t.Fatalf("expected cd move --atomic failure, got code=0 raw=%s", rawMv)
	}
	repMv := decodeAtomicReport(t, ansMv)
	if !repMv.RolledBack || !repMv.RollbackClean {
		t.Fatalf("expected clean rollback on cd move --atomic, got %+v (%s)", repMv, rawMv)
	}
	if _, err := os.Stat(g1Victim); err != nil {
		t.Fatalf("g1Victim not restored after cd move --atomic rollback: %v", err)
	}
}

func TestAtomicRestore_ArchiveDeleteFailureRollback(t *testing.T) {
	work, _ := setupUndoTestEnv(t)
	prevSkip := atomicSkipPreflightProbe
	atomicSkipPreflightProbe = true
	t.Cleanup(func() { atomicSkipPreflightProbe = prevSkip })

	zipPath := filepath.Join(work, "bundle.zip")
	writeTestZipArchive(t, zipPath, "bundle", map[string]string{
		"a.txt": "alpha",
	})
	outDir := filepath.Join(work, "restore_out")
	if err := os.MkdirAll(outDir, 0o755); err != nil {
		t.Fatal(err)
	}

	// Hold zip open for read (no FILE_SHARE_DELETE) so unpack succeeds but `del` fails.
	h := openLockedHandleForTest(t, zipPath, windows.FILE_SHARE_READ)
	ans, raw, code := runJSONDispatch(t, "restore", zipPath, "to", outDir, "del", "y", "--atomic", "--json")
	closeLockedHandleForTest(h)
	if code == 0 {
		t.Fatalf("expected restore del --atomic failure, got code=0 raw=%s", raw)
	}
	rep := decodeAtomicReport(t, ans)
	if !rep.RolledBack || !rep.RollbackClean {
		t.Fatalf("expected clean rollback on restore del --atomic, got %+v (%s)", rep, raw)
	}
	if _, err := os.Stat(filepath.Join(outDir, "bundle")); !os.IsNotExist(err) {
		t.Fatalf("expected restored folder removed on atomic rollback")
	}
}

func TestAtomicRollback_PartialFailureReportsUnreverted(t *testing.T) {
	work, fb := setupUndoTestEnv(t)
	prevSkip := atomicSkipPreflightProbe
	atomicSkipPreflightProbe = true
	t.Cleanup(func() { atomicSkipPreflightProbe = prevSkip })

	undoRecycle = &failRestoreRecycleBackend{
		recycleBackend: fb,
		failErr:        errors.New("simulated restore lock"),
	}

	f1 := filepath.Join(work, "u1.txt")
	f2 := filepath.Join(work, "u2.txt")
	if err := os.WriteFile(f1, []byte("one"), 0o644); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(f2, []byte("two"), 0o644); err != nil {
		t.Fatal(err)
	}

	h := openLockedHandleForTest(t, f2, windows.FILE_SHARE_READ)
	ans, raw, code := runJSONDispatch(t, "delete", f1, f2, "--atomic", "--yes", "--json")
	closeLockedHandleForTest(h)
	if code == 0 {
		t.Fatalf("expected failure, got code=0 raw=%s", raw)
	}
	rep := decodeAtomicReport(t, ans)
	if !rep.RolledBack || rep.RollbackClean || rep.UnrevertedCount != 1 || len(rep.Unreverted) != 1 {
		t.Fatalf("expected incomplete rollback report with 1 unreverted item, got %+v (%s)", rep, raw)
	}
	if !strings.EqualFold(rep.Unreverted[0].Path, f1) {
		t.Fatalf("unreverted[0].Path=%q, want %q", rep.Unreverted[0].Path, f1)
	}
	if rem, _ := ans.Data["artifactsRemaining"].(bool); !rem {
		t.Fatalf("expected artifactsRemaining=true on incomplete rollback (%s)", raw)
	}
	if ans.Undo == nil || !ans.Undo.Available || ans.Undo.RunID <= 0 {
		t.Fatalf("expected undo descriptor preserved on incomplete rollback: %+v (%s)", ans.Undo, raw)
	}
}

func TestBatchStopOnError_SkipsDownstreamDelete(t *testing.T) {
	work, _ := setupUndoTestEnv(t)
	victim := filepath.Join(work, "keep_me.txt")
	if err := os.WriteFile(victim, []byte("important"), 0o644); err != nil {
		t.Fatal(err)
	}
	missing := filepath.Join(work, "does_not_exist.txt")
	dst := filepath.Join(work, "moved.txt")

	lst := filepath.Join(work, "fail_fast.lst")
	script := fmt.Sprintf("move \"%s\" \"%s\" --yes\ndelete \"%s\" --yes\n", missing, dst, victim)
	if err := os.WriteFile(lst, []byte(script), 0o644); err != nil {
		t.Fatal(err)
	}

	// 1. With --stop-on-error, step 2 delete is skipped and victim survives.
	ans, raw, code := runJSONDispatch(t, "from", lst, "--stop-on-error", "--json")
	if code == 0 {
		t.Fatalf("expected non-zero exit code when step 1 fails, got 0 raw=%s", raw)
	}
	if got, err := os.ReadFile(victim); err != nil || string(got) != "important" {
		t.Fatalf("downstream delete ran despite --stop-on-error: %q err=%v", got, err)
	}
	if soe, _ := ans.Data["stoppedOnError"].(bool); !soe {
		t.Fatalf("expected data.stoppedOnError=true, got %+v (%s)", ans.Data, raw)
	}
	if got := int(ans.Numbers["skippedCommands"].(float64)); got != 1 {
		t.Fatalf("skippedCommands=%d, want 1 (%s)", got, raw)
	}
	steps := decodeBatchSteps(t, ans.Data)
	if len(steps) != 2 || steps[1].Status != "skipped" || steps[1].Reason != "skipped-after-error" {
		t.Fatalf("expected step 2 skipped-after-error, got %+v", steps)
	}

	// 2. Default `from` (without --stop-on-error) continues to step 2.
	ansDef, rawDef, _ := runJSONDispatch(t, "from", lst, "--json")
	if _, err := os.Stat(victim); !os.IsNotExist(err) {
		t.Fatalf("default `from` should have continued to step 2 and deleted victim (%s)", rawDef)
	}
	if got := int(ansDef.Numbers["successfulCommands"].(float64)); got != 1 {
		t.Fatalf("default `from` successfulCommands=%d, want 1 (%s)", got, rawDef)
	}
}

func TestBatchAtomic_RevertsEarlierStepsAndRefusesWipe(t *testing.T) {
	work, _ := setupUndoTestEnv(t)
	copySrc := filepath.Join(work, "b_copy_src")
	copyDst := filepath.Join(work, "b_copy_dst")
	moveSrc := filepath.Join(work, "b_move_src.txt")
	moveDst := filepath.Join(work, "b_move_dst.txt")
	keepFile := filepath.Join(work, "b_keep.txt")
	missing := filepath.Join(work, "b_missing.txt")
	if err := os.MkdirAll(copySrc, 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(copySrc, "a.txt"), []byte("batch-a"), 0o644); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(moveSrc, []byte("batch-move"), 0o644); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(keepFile, []byte("batch-keep"), 0o644); err != nil {
		t.Fatal(err)
	}

	lst := filepath.Join(work, "atomic_batch.lst")
	script := fmt.Sprintf("copy \"%s\" \"%s\"\nmove \"%s\" \"%s\" --yes\nmove \"%s\" \"%s\" --yes\ndelete \"%s\" --yes\n",
		copySrc, copyDst, moveSrc, moveDst, missing, filepath.Join(work, "unused.txt"), keepFile)
	if err := os.WriteFile(lst, []byte(script), 0o644); err != nil {
		t.Fatal(err)
	}

	ans, raw, code := runJSONDispatch(t, "from", lst, "--atomic", "--json")
	if code == 0 {
		t.Fatalf("expected non-zero exit code on batch failure, got 0 raw=%s", raw)
	}
	rep := decodeAtomicReport(t, ans)
	if !rep.Enabled || !rep.RolledBack || !rep.RollbackClean || rep.RevertedItems < 2 {
		t.Fatalf("unexpected batch atomic report: %+v (%s)", rep, raw)
	}
	if _, err := os.Stat(copyDst); !os.IsNotExist(err) {
		t.Fatalf("expected copied dir %s rolled back", copyDst)
	}
	if got, err := os.ReadFile(moveSrc); err != nil || string(got) != "batch-move" {
		t.Fatalf("expected moved source %s restored: %q err=%v", moveSrc, got, err)
	}
	if _, err := os.Stat(moveDst); !os.IsNotExist(err) {
		t.Fatalf("expected moved dest %s removed on rollback", moveDst)
	}
	if got, err := os.ReadFile(keepFile); err != nil || string(got) != "batch-keep" {
		t.Fatalf("step 4 delete ran unexpectedly: %q err=%v", got, err)
	}

	// Refuses batch containing wipe up front before running step 1.
	copyDst2 := filepath.Join(work, "b_copy_dst2")
	badLst := filepath.Join(work, "bad_atomic_batch.lst")
	badScript := fmt.Sprintf("copy \"%s\" \"%s\"\nwipe \"%s\" --yes\n", copySrc, copyDst2, copyDst2)
	if err := os.WriteFile(badLst, []byte(badScript), 0o644); err != nil {
		t.Fatal(err)
	}
	ansBad, rawBad, codeBad := runJSONDispatch(t, "from", badLst, "--atomic", "--json")
	if codeBad != 10 || ansBad.Reason != reasonCannotUndo {
		t.Fatalf("expected cannot-undo (10) for batch with wipe, got code=%d reason=%s raw=%s", codeBad, ansBad.Reason, rawBad)
	}
	if _, err := os.Stat(copyDst2); !os.IsNotExist(err) {
		t.Fatalf("step 1 ran despite batch wipe preflight refusal")
	}
}
