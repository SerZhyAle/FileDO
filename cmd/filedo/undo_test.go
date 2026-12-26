//go:build windows

package main

import (
	"encoding/binary"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"testing"
	"time"
	"unsafe"

	"filedo/fsx"
	"filedo/statedir"

	"golang.org/x/sys/windows"
)

// fakeRecycleBackend stores recycled items in an isolated test folder so unit
// tests run deterministically without polluting the user's real Recycle Bin.
type fakeRecycleBackend struct {
	mu          sync.Mutex
	binDir      string
	volumes     map[string]recycleVolumeInfo
	counter     int
	items       map[string]recycleRecord // lowercase origPath -> latest record
	batchCalls  int
	singleCalls int
	failPaths   map[string]error
}

func newFakeRecycleBackend(t *testing.T) *fakeRecycleBackend {
	t.Helper()
	binDir := filepath.Join(t.TempDir(), "fake-recycle-bin")
	if err := os.MkdirAll(binDir, 0o755); err != nil {
		t.Fatal(err)
	}
	fb := &fakeRecycleBackend{
		binDir:  binDir,
		volumes: make(map[string]recycleVolumeInfo),
		items:   make(map[string]recycleRecord),
	}
	prev := undoRecycle
	undoRecycle = fb
	t.Cleanup(func() { undoRecycle = prev })
	return fb
}

func (f *fakeRecycleBackend) setVolume(volRoot string, info recycleVolumeInfo) {
	f.mu.Lock()
	defer f.mu.Unlock()
	info.VolumeRoot = ensureTrailingSepLocal(volRoot)
	f.volumes[strings.ToLower(info.VolumeRoot)] = info
}

func (f *fakeRecycleBackend) CheckVolume(volRoot string) (recycleVolumeInfo, error) {
	if strings.TrimSpace(volRoot) == "" || strings.HasPrefix(volRoot, `\\`) || strings.HasPrefix(volRoot, "//") {
		return recycleVolumeInfo{VolumeRoot: volRoot, Supported: false, Reason: "network folders have no Windows Recycle Bin"}, nil
	}
	root := ensureTrailingSepLocal(stripWin32PrefixForShell(volRoot))
	f.mu.Lock()
	defer f.mu.Unlock()
	if v, ok := f.volumes[strings.ToLower(root)]; ok {
		return v, nil
	}
	return recycleVolumeInfo{
		Supported:        true,
		VolumeRoot:       root,
		MaxCapacityBytes: 100 * 1024 * 1024,
		RecycleBinDir:    f.binDir,
	}, nil
}

func (f *fakeRecycleBackend) setFailPath(absPath string, err error) {
	winPath := filepath.Clean(stripWin32PrefixForShell(absPath))
	f.mu.Lock()
	defer f.mu.Unlock()
	if f.failPaths == nil {
		f.failPaths = make(map[string]error)
	}
	f.failPaths[strings.ToLower(winPath)] = err
}

func (f *fakeRecycleBackend) recycleOne(absPath string) (recycleRecord, error) {
	winPath := filepath.Clean(stripWin32PrefixForShell(absPath))
	f.mu.Lock()
	if f.failPaths != nil {
		if ferr := f.failPaths[strings.ToLower(winPath)]; ferr != nil {
			f.mu.Unlock()
			return recycleRecord{}, ferr
		}
	}
	f.mu.Unlock()

	volRoot, _ := volumeRootForUndoPath(winPath)
	vinfo, err := f.CheckVolume(volRoot)
	if err != nil {
		return recycleRecord{}, err
	}
	if !vinfo.Supported {
		return recycleRecord{}, fmt.Errorf("cannot move %q to Recycle Bin: %s", winPath, vinfo.Reason)
	}

	f.mu.Lock()
	f.counter++
	id := f.counter
	f.mu.Unlock()

	infoPath := filepath.Join(f.binDir, fmt.Sprintf("$I%06d.meta", id))
	dataPath := filepath.Join(f.binDir, fmt.Sprintf("$R%06d%s", id, filepath.Ext(winPath)))
	if err := os.Rename(winPath, dataPath); err != nil {
		return recycleRecord{}, err
	}
	if err := os.WriteFile(infoPath, []byte(winPath), 0o644); err != nil {
		return recycleRecord{}, err
	}
	rec := recycleRecord{
		InfoPath:   infoPath,
		DataPath:   dataPath,
		OrigPath:   winPath,
		VolumeRoot: vinfo.VolumeRoot,
		DeletedAt:  time.Now(),
	}
	f.mu.Lock()
	f.items[strings.ToLower(winPath)] = rec
	f.mu.Unlock()
	return rec, nil
}

func (f *fakeRecycleBackend) Recycle(absPath string) (recycleRecord, error) {
	f.mu.Lock()
	f.singleCalls++
	f.mu.Unlock()
	return f.recycleOne(absPath)
}

func (f *fakeRecycleBackend) RecycleBatch(absPaths []string) ([]recycleRecord, []error) {
	f.mu.Lock()
	f.batchCalls++
	f.mu.Unlock()
	recs := make([]recycleRecord, len(absPaths))
	errs := make([]error, len(absPaths))
	for i, p := range absPaths {
		recs[i], errs[i] = f.recycleOne(p)
	}
	return recs, errs
}

func (f *fakeRecycleBackend) FindRecycled(absPath string, since time.Time) (recycleRecord, bool) {
	winPath := filepath.Clean(stripWin32PrefixForShell(absPath))
	f.mu.Lock()
	defer f.mu.Unlock()
	rec, ok := f.items[strings.ToLower(winPath)]
	if !ok {
		return recycleRecord{}, false
	}
	if !since.IsZero() && rec.DeletedAt.Before(since.Add(-5*time.Second)) {
		return recycleRecord{}, false
	}
	if _, err := os.Lstat(rec.DataPath); err != nil {
		return recycleRecord{}, false
	}
	return rec, true
}

func (f *fakeRecycleBackend) Exists(rec recycleRecord) bool {
	if strings.TrimSpace(rec.DataPath) == "" {
		return false
	}
	_, err := os.Lstat(rec.DataPath)
	return err == nil
}

func (f *fakeRecycleBackend) RestoreFile(rec recycleRecord, origPath string) error {
	if _, err := os.Lstat(rec.DataPath); err != nil {
		return err
	}
	if err := os.MkdirAll(filepath.Dir(origPath), 0o755); err != nil {
		return err
	}
	if err := fsx.RenameNoReplace(rec.DataPath, origPath); err != nil {
		return err
	}
	_ = os.Remove(rec.InfoPath)
	return nil
}

func (f *fakeRecycleBackend) RemoveMetadata(rec recycleRecord) error {
	if rec.InfoPath == "" {
		return nil
	}
	err := os.Remove(rec.InfoPath)
	if errors.Is(err, os.ErrNotExist) {
		return nil
	}
	return err
}

func (f *fakeRecycleBackend) NotifyChange(string) {}

func setupUndoTestEnv(t *testing.T) (string, *fakeRecycleBackend) {
	t.Helper()
	t.Setenv(statedir.EnvOverride, filepath.Join(t.TempDir(), "state"))
	t.Setenv("FILEDO_AUTO_CONFIRM", "")
	work := filepath.Join(t.TempDir(), "work")
	if err := os.MkdirAll(work, 0o755); err != nil {
		t.Fatal(err)
	}
	return work, newFakeRecycleBackend(t)
}

func TestUndo_StructSizes(t *testing.T) {
	if got := unsafe.Sizeof(shQueryRBInfo{}); got != 24 {
		t.Fatalf("sizeof(shQueryRBInfo) = %d, want 24", got)
	}
	if got := unsafe.Sizeof(shFileOpStructW{}); got != 56 {
		t.Fatalf("sizeof(shFileOpStructW) = %d, want 56", got)
	}
}

func TestUndo_DeleteFolderAndRestoreExactContentAndTimes(t *testing.T) {
	work, _ := setupUndoTestEnv(t)
	folder := filepath.Join(work, "project")
	sub := filepath.Join(folder, "nested")
	if err := os.MkdirAll(sub, 0o755); err != nil {
		t.Fatal(err)
	}
	f1 := filepath.Join(folder, "alpha.txt")
	f2 := filepath.Join(sub, "beta.bin")
	if err := os.WriteFile(f1, []byte("hello world"), 0o644); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(f2, []byte{1, 2, 3, 4, 5}, 0o644); err != nil {
		t.Fatal(err)
	}
	wantTime := time.Date(2025, 4, 15, 11, 22, 33, 0, time.UTC)
	if err := os.Chtimes(f1, wantTime, wantTime); err != nil {
		t.Fatal(err)
	}

	ans, raw, code := runJSONDispatch(t, "delete", folder, "--yes", "--json")
	if code != 0 || ans.Status != "done" {
		t.Fatalf("delete failed: code=%d status=%s raw=%s", code, ans.Status, raw)
	}
	runID := int64(ans.Numbers["runId"].(float64))
	if runID <= 0 {
		t.Fatalf("expected positive runId, got %v", ans.Numbers["runId"])
	}
	if fileExists(folder) {
		t.Fatalf("folder still exists after delete: %s", folder)
	}

	uAns, uRaw, uCode := runJSONDispatch(t, "undo", fmt.Sprintf("%d", runID), "--json")
	if uCode != 0 || uAns.Status != "done" {
		t.Fatalf("undo failed: code=%d status=%s raw=%s", uCode, uAns.Status, uRaw)
	}
	got1, err := os.ReadFile(f1)
	if err != nil || string(got1) != "hello world" {
		t.Fatalf("f1 content mismatch: %q, err=%v", got1, err)
	}
	got2, err := os.ReadFile(f2)
	if err != nil || len(got2) != 5 || got2[4] != 5 {
		t.Fatalf("f2 content mismatch: %v, err=%v", got2, err)
	}
	fi1, err := os.Stat(f1)
	if err != nil || !fi1.ModTime().UTC().Equal(wantTime) {
		t.Fatalf("f1 mtime=%v, want %v (err=%v)", fi1.ModTime().UTC(), wantTime, err)
	}
}

func TestUndo_CopyReplaceAndRestorePreviousVersion(t *testing.T) {
	work, _ := setupUndoTestEnv(t)
	src := filepath.Join(work, "new.txt")
	dst := filepath.Join(work, "target.txt")
	if err := os.WriteFile(dst, []byte("v1"), 0o644); err != nil {
		t.Fatal(err)
	}
	// Same size and within same second: must still detect content difference and replace!
	if err := os.WriteFile(src, []byte("v2"), 0o644); err != nil {
		t.Fatal(err)
	}

	ans, raw, code := runJSONDispatch(t, "copy", src, dst, "replace", "--json")
	if code != 0 || ans.Status != "done" {
		t.Fatalf("copy replace failed: code=%d status=%s raw=%s", code, ans.Status, raw)
	}
	if got := int(ans.Numbers["replacedFiles"].(float64)); got != 1 {
		t.Fatalf("replacedFiles=%d, want 1", got)
	}
	if data, _ := os.ReadFile(dst); string(data) != "v2" {
		t.Fatalf("dst=%q, want v2", data)
	}
	runID := int64(ans.Numbers["runId"].(float64))

	// Undo restores v1.
	uAns, uRaw, uCode := runJSONDispatch(t, "undo", fmt.Sprintf("%d", runID), "--json")
	if uCode != 0 || uAns.Status != "done" {
		t.Fatalf("undo failed: code=%d status=%s raw=%s", uCode, uAns.Status, uRaw)
	}
	if data, _ := os.ReadFile(dst); string(data) != "v1" {
		t.Fatalf("dst after undo=%q, want v1", data)
	}

	// Second replace via --replace, then external edit causes conflict on undo.
	if err := os.WriteFile(src, []byte("v3"), 0o644); err != nil {
		t.Fatal(err)
	}
	ans2, raw2, code2 := runJSONDispatch(t, "copy", src, dst, "--replace", "--json")
	if code2 != 0 {
		t.Fatalf("copy --replace failed: code=%d raw=%s", code2, raw2)
	}
	runID2 := int64(ans2.Numbers["runId"].(float64))
	if err := os.WriteFile(dst, []byte("edited-by-user"), 0o644); err != nil {
		t.Fatal(err)
	}
	uAns2, uRaw2, uCode2 := runJSONDispatch(t, "undo", fmt.Sprintf("%d", runID2), "--json")
	if uCode2 == 0 || int(uAns2.Numbers["conflictCount"].(float64)) != 1 {
		t.Fatalf("expected conflict on externally modified file: code=%d raw=%s", uCode2, uRaw2)
	}
	if data, _ := os.ReadFile(dst); string(data) != "edited-by-user" {
		t.Fatalf("conflicted edit was overwritten: %q", data)
	}
}

func TestUndo_DeleteFileConflictLeavesNewFileAndRestoresRest(t *testing.T) {
	work, _ := setupUndoTestEnv(t)
	f1 := filepath.Join(work, "a.txt")
	f2 := filepath.Join(work, "b.txt")
	_ = os.WriteFile(f1, []byte("old-a"), 0o644)
	_ = os.WriteFile(f2, []byte("old-b"), 0o644)

	ans, raw, code := runJSONDispatch(t, "delete", f1, f2, "--yes", "--json")
	if code != 0 {
		t.Fatalf("delete failed: code=%d raw=%s", code, raw)
	}
	runID := int64(ans.Numbers["runId"].(float64))

	// Create a new file at f1's path before undoing.
	if err := os.WriteFile(f1, []byte("brand-new-a"), 0o644); err != nil {
		t.Fatal(err)
	}

	uAns, uRaw, uCode := runJSONDispatch(t, "undo", fmt.Sprintf("%d", runID), "--json")
	if uCode == 0 {
		t.Fatalf("expected non-zero on conflict, got 0: %s", uRaw)
	}
	if got := int(uAns.Numbers["restoredCount"].(float64)); got != 1 {
		t.Fatalf("restoredCount=%d, want 1 (%s)", got, uRaw)
	}
	if got := int(uAns.Numbers["conflictCount"].(float64)); got != 1 {
		t.Fatalf("conflictCount=%d, want 1 (%s)", got, uRaw)
	}
	if data, _ := os.ReadFile(f1); string(data) != "brand-new-a" {
		t.Fatalf("new file at conflict path was overwritten: %q", data)
	}
	if data, _ := os.ReadFile(f2); string(data) != "old-b" {
		t.Fatalf("non-conflicting file b.txt was not restored: %q", data)
	}
}

func TestUndo_LostFromRecycleBinNamedAsLost(t *testing.T) {
	work, fb := setupUndoTestEnv(t)
	f1 := filepath.Join(work, "gone.txt")
	_ = os.WriteFile(f1, []byte("bye"), 0o644)

	ans, raw, code := runJSONDispatch(t, "delete", f1, "--yes", "--json")
	if code != 0 {
		t.Fatalf("delete failed: code=%d raw=%s", code, raw)
	}
	runID := int64(ans.Numbers["runId"].(float64))

	// Simulate user or another app emptying the Recycle Bin.
	rec, ok := fb.FindRecycled(f1, time.Time{})
	if !ok {
		t.Fatal("expected recycled item in fake backend")
	}
	_ = os.Remove(rec.DataPath)
	_ = os.Remove(rec.InfoPath)

	uAns, uRaw, uCode := runJSONDispatch(t, "undo", fmt.Sprintf("%d", runID), "--json")
	if uCode == 0 {
		t.Fatalf("expected non-zero when item lost from Recycle Bin: %s", uRaw)
	}
	if got := int(uAns.Numbers["lostCount"].(float64)); got != 1 {
		t.Fatalf("lostCount=%d, want 1 (%s)", got, uRaw)
	}
	if len(uAns.Items) != 1 || uAns.Items[0].Kind != "lost" {
		t.Fatalf("expected lost item in answer, got %+v", uAns.Items)
	}
}

func TestUndo_CrashRecoveryMidDeletion(t *testing.T) {
	work, fb := setupUndoTestEnv(t)
	f1 := filepath.Join(work, "one.txt")
	f2 := filepath.Join(work, "two.txt")
	f3 := filepath.Join(work, "three.txt")
	_ = os.WriteFile(f1, []byte("111"), 0o644)
	_ = os.WriteFile(f2, []byte("222"), 0o644)
	_ = os.WriteFile(f3, []byte("333"), 0o644)

	j, err := openUndoJournal(undoRunHeader{
		Operation:    "delete",
		Summary:      work,
		Undoable:     true,
		Storage:      "recycle-bin",
		PlannedFiles: 3,
		PlannedBytes: 9,
	})
	if err != nil {
		t.Fatal(err)
	}
	// f1 completed cleanly before crash.
	_ = j.recordEntry(undoJournalLine{Seq: 1, Op: undoOpDelete, Phase: undoPhaseIntent, Src: f1, Size: 3, FileCount: 1})
	rec1, err := fb.Recycle(f1)
	if err != nil {
		t.Fatal(err)
	}
	_ = j.recordEntry(undoJournalLine{Seq: 1, Op: undoOpDelete, Phase: undoPhaseDone, VolumeRoot: rec1.VolumeRoot, RecycleInfo: rec1.InfoPath, RecycleData: rec1.DataPath})

	// f2 wrote intent, recycled into Recycle Bin, then power cut before writing done!
	_ = j.recordEntry(undoJournalLine{Seq: 2, Op: undoOpDelete, Phase: undoPhaseIntent, Src: f2, Size: 3, FileCount: 1})
	if _, err := fb.Recycle(f2); err != nil {
		t.Fatal(err)
	}

	// f3 wrote intent, crashed BEFORE recycling!
	_ = j.recordEntry(undoJournalLine{Seq: 3, Op: undoOpDelete, Phase: undoPhaseIntent, Src: f3, Size: 3, FileCount: 1})

	// Simulate abrupt process termination: close fd without writing finish or removing active-<id>,
	// and overwrite PID in active-<id> with a dead PID so reconcile treats it as crashed.
	runID := j.runID
	_ = j.file.Close()
	j.file = nil
	_ = os.WriteFile(j.activePath, []byte("999999\n"), 0o600)

	// Next start reconciles the interrupted journal automatically.
	reconcileInterruptedUndoRuns()

	st, err := loadUndoRun(runID)
	if err != nil {
		t.Fatal(err)
	}
	if st.Finished == nil || st.Finished.Status != "interrupted" {
		t.Fatalf("expected interrupted finish, got %+v", st.Finished)
	}
	if fileExists(j.activePath) {
		t.Fatalf("active lock file should be removed after reconcile")
	}
	if st.Entries[1].Phase != undoPhaseDone || st.Entries[1].RecycleData == "" {
		t.Fatalf("entry 2 should be reconciled to done with RecycleData, got %+v", st.Entries[1])
	}
	if st.Entries[2].Phase != undoPhaseAborted {
		t.Fatalf("entry 3 (still on disk) should be reconciled to aborted, got %+v", st.Entries[2])
	}

	// Now undo restores both f1 and f2, while f3 remained safely in place!
	uAns, uRaw, uCode := runJSONDispatch(t, "undo", fmt.Sprintf("%d", runID), "--json")
	if uCode != 0 || uAns.Status != "done" {
		t.Fatalf("undo after crash failed: code=%d raw=%s", uCode, uRaw)
	}
	for _, pair := range []struct{ p, want string }{{f1, "111"}, {f2, "222"}, {f3, "333"}} {
		got, rerr := os.ReadFile(pair.p)
		if rerr != nil || string(got) != pair.want {
			t.Fatalf("%s: got %q (%v), want %q", pair.p, got, rerr, pair.want)
		}
	}
}

func TestUndo_MoveSameVolumeAndReplaceAndUndo(t *testing.T) {
	work, _ := setupUndoTestEnv(t)
	src := filepath.Join(work, "draft.txt")
	dst := filepath.Join(work, "final.txt")
	_ = os.WriteFile(src, []byte("new-draft"), 0o644)
	_ = os.WriteFile(dst, []byte("old-final"), 0o644)

	// Without --replace, existing destination is refused.
	ansRef, rawRef, codeRef := runJSONDispatch(t, "move", src, dst, "--yes", "--json")
	if codeRef != 10 || ansRef.Status != "refused" {
		t.Fatalf("expected refusal without --replace: code=%d raw=%s", codeRef, rawRef)
	}

	ans, raw, code := runJSONDispatch(t, "move", src, "to", dst, "--replace", "--yes", "--json")
	if code != 0 || ans.Status != "done" {
		t.Fatalf("move --replace failed: code=%d raw=%s", code, raw)
	}
	if fileExists(src) {
		t.Fatalf("src still exists after move")
	}
	if data, _ := os.ReadFile(dst); string(data) != "new-draft" {
		t.Fatalf("dst=%q, want new-draft", data)
	}
	runID := int64(ans.Numbers["runId"].(float64))

	uAns, uRaw, uCode := runJSONDispatch(t, "undo", fmt.Sprintf("%d", runID), "--json")
	if uCode != 0 || uAns.Status != "done" {
		t.Fatalf("undo move failed: code=%d raw=%s", uCode, uRaw)
	}
	if data, _ := os.ReadFile(src); string(data) != "new-draft" {
		t.Fatalf("src after undo=%q, want new-draft", data)
	}
	if data, _ := os.ReadFile(dst); string(data) != "old-final" {
		t.Fatalf("dst after undo=%q, want old-final", data)
	}
}

func TestUndo_MoveCrossVolumeAndUndo(t *testing.T) {
	work, fb := setupUndoTestEnv(t)
	// Test cross-volume path execution & undo directly with simulated cross-volume entry.
	src := filepath.Join(work, "cross_src.txt")
	dst := filepath.Join(work, "cross_dst.txt")
	_ = os.WriteFile(src, []byte("cross-payload"), 0o644)
	info, _ := os.Lstat(src)

	j, err := openUndoJournal(undoRunHeader{
		Operation:    "move",
		Summary:      src + " -> " + dst,
		Undoable:     true,
		Storage:      "recycle-bin",
		PlannedFiles: 1,
		PlannedBytes: info.Size(),
	})
	if err != nil {
		t.Fatal(err)
	}
	sha, err := copyFileVerifiedWithHash(src, dst, info)
	if err != nil {
		t.Fatal(err)
	}
	_ = j.recordEntry(undoJournalLine{
		Seq:       1,
		Op:        undoOpMoveCross,
		Phase:     undoPhaseCopied,
		Src:       src,
		Dst:       dst,
		Size:      info.Size(),
		Mtime:     formatUndoTime(info.ModTime()),
		NewSize:   info.Size(),
		NewMtime:  formatUndoTime(info.ModTime()),
		NewSha256: sha,
	})
	rec, err := fb.Recycle(src)
	if err != nil {
		t.Fatal(err)
	}
	_ = j.recordEntry(undoJournalLine{
		Seq:         1,
		Op:          undoOpMoveCross,
		Phase:       undoPhaseDone,
		VolumeRoot:  rec.VolumeRoot,
		RecycleInfo: rec.InfoPath,
		RecycleData: rec.DataPath,
	})
	runID := j.runID
	_ = j.closeFinish("completed", 1, info.Size(), info.Size())

	uAns, uRaw, uCode := runJSONDispatch(t, "undo", fmt.Sprintf("%d", runID), "--json")
	if uCode != 0 || uAns.Status != "done" {
		t.Fatalf("undo cross-volume move failed: code=%d raw=%s", uCode, uRaw)
	}
	if data, _ := os.ReadFile(src); string(data) != "cross-payload" {
		t.Fatalf("src not restored: %q", data)
	}
	if fileExists(dst) {
		t.Fatalf("dst should be removed after cross-volume move undo")
	}
}

func TestUndo_RecycleBinPreflightRefusesNetworkOrOversized(t *testing.T) {
	work, fb := setupUndoTestEnv(t)
	f := filepath.Join(work, "big.bin")
	_ = os.WriteFile(f, make([]byte, 2048), 0o644)

	vol, err := volumeRootForUndoPath(f)
	if err != nil || vol == "" {
		t.Fatalf("volumeRootForUndoPath failed: %v", err)
	}
	fb.setVolume(vol, recycleVolumeInfo{
		Supported:        true,
		MaxCapacityBytes: 1024, // smaller than 2048!
		RecycleBinDir:    fb.binDir,
	})

	ans, raw, code := runJSONDispatch(t, "delete", f, "--yes", "--json")
	if code != 10 || ans.Status != "refused" || ans.Reason != reasonCannotUndo {
		t.Fatalf("expected cannot-undo refusal: code=%d status=%s reason=%s raw=%s", code, ans.Status, ans.Reason, raw)
	}
	if !fileExists(f) {
		t.Fatalf("file was deleted despite preflight refusal")
	}

	// Passing --permanent lets it proceed when told to go on.
	ans2, raw2, code2 := runJSONDispatch(t, "delete", f, "--yes", "--permanent", "--json")
	if code2 != 0 || ans2.Status != "done" || fileExists(f) {
		t.Fatalf("delete --permanent failed: code=%d raw=%s", code2, raw2)
	}

	// Network path preflight directly refuses without Recycle Bin.
	ok, reason, err := checkRecyclePreflight(map[string]int64{"": 100})
	if err != nil || ok || !strings.Contains(strings.ToLower(reason), "recycle bin") {
		t.Fatalf("network preflight: ok=%v reason=%q err=%v", ok, reason, err)
	}
}

func TestUndo_ProtectedPathsRefusedEvenWithYes(t *testing.T) {
	_, _ = setupUndoTestEnv(t)
	winDir := os.Getenv("SystemRoot")
	if winDir == "" {
		winDir = `C:\Windows`
	}
	driveRoot := filepath.VolumeName(winDir) + `\`

	for _, target := range []string{driveRoot, winDir} {
		ans, raw, code := runJSONDispatch(t, "delete", target, "--yes", "--json")
		if code != 12 || ans.Status != "refused" || ans.Reason != reasonProtectedTarget {
			t.Fatalf("protected target %q: code=%d status=%s reason=%s raw=%s", target, code, ans.Status, ans.Reason, raw)
		}
	}
}

func TestUndo_DeleteAndMoveRequireConfirmation(t *testing.T) {
	work, _ := setupUndoTestEnv(t)
	f := filepath.Join(work, "ask.txt")
	dst := filepath.Join(work, "dest.txt")
	_ = os.WriteFile(f, []byte("keep"), 0o644)

	ans, raw, code := runJSONDispatch(t, "delete", f, "--json")
	if code != 10 || ans.Status != "refused" || ans.Reason != reasonNeedsConfirmation || !strings.Contains(ans.Message, "--yes") {
		t.Fatalf("delete without --yes: code=%d status=%s reason=%s raw=%s", code, ans.Status, ans.Reason, raw)
	}
	if !fileExists(f) {
		t.Fatalf("delete ran without confirmation")
	}

	ans2, raw2, code2 := runJSONDispatch(t, "move", f, dst, "--json")
	if code2 != 10 || ans2.Status != "refused" || ans2.Reason != reasonNeedsConfirmation || !strings.Contains(ans2.Message, "--yes") {
		t.Fatalf("move without --yes: code=%d status=%s reason=%s raw=%s", code2, ans2.Status, ans2.Reason, raw2)
	}
	if !fileExists(f) {
		t.Fatalf("move ran without confirmation")
	}
}

func TestUndo_ListShowsRecentRunsAndLiveAvailability(t *testing.T) {
	work, _ := setupUndoTestEnv(t)
	f := filepath.Join(work, "listed.txt")
	_ = os.WriteFile(f, []byte("1234567890"), 0o644)

	ans, _, code := runJSONDispatch(t, "delete", f, "--yes", "--json")
	if code != 0 {
		t.Fatal("delete failed")
	}
	runID := int64(ans.Numbers["runId"].(float64))

	lAns, lRaw, lCode := runJSONDispatch(t, "undo", "list", "--json")
	if lCode != 0 || lAns.Status != "done" {
		t.Fatalf("undo list failed: code=%d raw=%s", lCode, lRaw)
	}
	if got := int(lAns.Numbers["runCount"].(float64)); got != 1 {
		t.Fatalf("runCount=%d, want 1 (%s)", got, lRaw)
	}
	if got := int64(lAns.Numbers["totalHeldBytes"].(float64)); got != 10 {
		t.Fatalf("totalHeldBytes=%d, want 10 (%s)", got, lRaw)
	}

	// Undo it, then plain `undo` hides completed runs unless --all is passed.
	_, _, _ = runJSONDispatch(t, "undo", fmt.Sprintf("%d", runID), "--json")
	lAns2, _, _ := runJSONDispatch(t, "undo", "--json")
	if got := int(lAns2.Numbers["runCount"].(float64)); got != 0 {
		t.Fatalf("expected 0 active runs after undo, got %d", got)
	}
	lAnsAll, _, _ := runJSONDispatch(t, "undo", "list", "--all", "--json")
	if got := int(lAnsAll.Numbers["runCount"].(float64)); got != 1 {
		t.Fatalf("expected 1 run with --all, got %d", got)
	}
}

func TestUndo_ParseRecycleInfoV1AndV2(t *testing.T) {
	dir := t.TempDir()
	wantPath := `C:\Test\Folder\report.txt`
	u16, _ := windows.UTF16FromString(wantPath)
	ft := windows.NsecToFiletime(time.Date(2026, 12, 13, 12, 0, 0, 0, time.UTC).UnixNano())
	ftRaw := uint64(ft.HighDateTime)<<32 | uint64(ft.LowDateTime)

	// v2 format
	buf2 := make([]byte, 28+len(u16)*2)
	binary.LittleEndian.PutUint64(buf2[0:8], 2)
	binary.LittleEndian.PutUint64(buf2[8:16], 4096)
	binary.LittleEndian.PutUint64(buf2[16:24], ftRaw)
	binary.LittleEndian.PutUint32(buf2[24:28], uint32(len(u16)))
	for i, ch := range u16 {
		binary.LittleEndian.PutUint16(buf2[28+i*2:30+i*2], ch)
	}
	p2 := filepath.Join(dir, "$I000002.txt")
	_ = os.WriteFile(p2, buf2, 0o644)
	gotPath, gotSize, _, ok := parseRecycleInfoFile(p2)
	if !ok || gotPath != wantPath || gotSize != 4096 {
		t.Fatalf("v2 parse: ok=%v path=%q size=%d", ok, gotPath, gotSize)
	}

	// v1 format
	buf1 := make([]byte, 24+520)
	binary.LittleEndian.PutUint64(buf1[0:8], 1)
	binary.LittleEndian.PutUint64(buf1[8:16], 1234)
	binary.LittleEndian.PutUint64(buf1[16:24], ftRaw)
	for i, ch := range u16 {
		binary.LittleEndian.PutUint16(buf1[24+i*2:26+i*2], ch)
	}
	p1 := filepath.Join(dir, "$I000001.txt")
	_ = os.WriteFile(p1, buf1, 0o644)
	gotPath1, gotSize1, _, ok1 := parseRecycleInfoFile(p1)
	if !ok1 || gotPath1 != wantPath || gotSize1 != 1234 {
		t.Fatalf("v1 parse: ok=%v path=%q size=%d", ok1, gotPath1, gotSize1)
	}
}

func TestUndo_RealWindowsRecycleBinRoundTrip(t *testing.T) {
	t.Setenv(statedir.EnvOverride, filepath.Join(t.TempDir(), "state"))
	work := t.TempDir()
	vol, err := volumeRootForUndoPath(work)
	if err != nil || vol == "" {
		t.Skip("no local volume root for temp dir")
	}
	rb := windowsRecycleBackend{}
	vinfo, err := rb.CheckVolume(vol)
	if err != nil || !vinfo.Supported {
		t.Skipf("Windows Recycle Bin unavailable on %s: %s (%v)", vol, vinfo.Reason, err)
	}

	target := filepath.Join(work, "filedo-real-rb-test.txt")
	const payload = "real-recycle-bin-payload-0299"
	if err := os.WriteFile(target, []byte(payload), 0o644); err != nil {
		t.Fatal(err)
	}

	rec, err := rb.Recycle(target)
	if err != nil {
		t.Fatalf("real Recycle failed: %v", err)
	}
	t.Cleanup(func() {
		if rec.DataPath != "" {
			_ = os.Remove(rec.DataPath)
		}
		if rec.InfoPath != "" {
			_ = os.Remove(rec.InfoPath)
		}
	})
	if fileExists(target) {
		t.Fatalf("target still exists after SHFileOperationW")
	}
	if !rb.Exists(rec) {
		t.Fatalf("recycled item missing: %+v", rec)
	}

	if err := rb.RestoreFile(rec, target); err != nil {
		t.Fatalf("real RestoreFile failed: %v", err)
	}
	got, err := os.ReadFile(target)
	if err != nil || string(got) != payload {
		t.Fatalf("restored content mismatch: %q, err=%v", got, err)
	}
	if rb.Exists(rec) {
		t.Fatalf("Recycle Bin data still present after restore")
	}
}

// FILEDO-1277: from 260 characters on the shell deletes for good what it is told to recycle, with everything
// else of the same call.
func TestUndo_LongPathsGoToTheRecycleBinAndComeBack(t *testing.T) {
	t.Setenv(statedir.EnvOverride, filepath.Join(t.TempDir(), "state"))
	work := t.TempDir()
	vol, err := volumeRootForUndoPath(work)
	if err != nil || vol == "" {
		t.Skip("no local volume root for temp dir")
	}
	rb := windowsRecycleBackend{}
	vinfo, err := rb.CheckVolume(vol)
	if err != nil || !vinfo.Supported {
		t.Skipf("Windows Recycle Bin unavailable on %s: %s (%v)", vol, vinfo.Reason, err)
	}
	if _, err := os.Lstat(vinfo.RecycleBinDir); err != nil {
		t.Skipf("no bin folder of this user on %s yet", vol)
	}
	file := func(top string, length int) (string, string) {
		p := filepath.Join(work, top)
		for len(p)+20 < length {
			p = filepath.Join(p, strings.Repeat("d", min(40, length-len(p)-12)))
		}
		p = filepath.Join(p, "a.txt")
		if err := os.MkdirAll(filepath.Dir(p), 0o755); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(p, []byte(top), 0o644); err != nil {
			t.Fatal(err)
		}
		return filepath.Join(work, top), p
	}
	var tops, files []string
	for _, c := range []struct {
		top    string
		length int
	}{{"short", 0}, {"long", 300}, {"other", 0}, {"byname", 400}} {
		top, p := file(c.top, c.length)
		if c.top == "byname" {
			top = p
		}
		tops, files = append(tops, top), append(files, p)
	}
	if shellWouldDestroy(tops[0]) || !shellWouldDestroy(tops[1]) || !shellWouldDestroy(tops[3]) {
		t.Fatal("wrong idea of what the shell destroys")
	}
	recs, errs := rb.RecycleBatch(tops)
	for i, top := range tops {
		if errs[i] != nil {
			t.Fatalf("%s: %v", top, errs[i])
		}
		if fileExists(top) || !rb.Exists(recs[i]) {
			t.Fatalf("%s: not in the bin: %+v", top, recs[i])
		}
		if found, ok := rb.FindRecycled(top, time.Now().Add(-time.Minute)); !ok || found.DataPath != recs[i].DataPath {
			t.Errorf("%s: crash recovery does not find it: %+v", top, found)
		}
		if err := rb.RestoreFile(recs[i], top); err != nil {
			t.Fatalf("%s: %v", top, err)
		}
	}
	for i, p := range files {
		if got, err := os.ReadFile(p); err != nil || string(got) != []string{"short", "long", "other", "byname"}[i] {
			t.Errorf("%s: %q %v", p, got, err)
		}
	}
	small := vinfo
	small.MaxCapacityBytes = 2
	if _, err := recycleByRename(small, tops[1]); err == nil || !fileExists(files[1]) {
		t.Errorf("more than the bin takes: err=%v, still there=%v", err, fileExists(files[1]))
	}
	none := vinfo
	none.RecycleBinDir = filepath.Join(work, "none")
	if _, err := recycleByRename(none, tops[1]); err == nil || !fileExists(files[1]) {
		t.Errorf("no bin: err=%v, still there=%v", err, fileExists(files[1]))
	}
}

func TestUndo_FailedDeleteWhoseItemIsGoneIsLost(t *testing.T) {
	here := filepath.Join(t.TempDir(), "here.txt")
	if err := os.WriteFile(here, []byte("x"), 0o644); err != nil {
		t.Fatal(err)
	}
	gone := filepath.Join(filepath.Dir(here), "gone.txt")
	st := &undoRunState{Entries: []*undoEntryState{
		{Seq: 1, Op: undoOpDelete, Phase: undoPhaseAborted, Src: here},
		{Seq: 2, Op: undoOpDelete, Phase: undoPhaseAborted, Src: gone},
	}}
	if res := executeUndoRun(1, st, nil); res.lost != 1 || len(res.lostPaths) != 1 || res.lostPaths[0] != gone || res.failed+res.conflicts+res.restored != 0 {
		t.Fatalf("%+v", res)
	}
}

// The verbs recycle from several workers at once; unserialised shell calls
// crashed the process with an access violation (cmp .. del).
func TestUndo_RealRecycleBinConcurrentCalls(t *testing.T) {
	work := t.TempDir()
	vol, err := volumeRootForUndoPath(work)
	if err != nil || vol == "" {
		t.Skip("no local volume root for temp dir")
	}
	rb := windowsRecycleBackend{}
	vinfo, err := rb.CheckVolume(vol)
	if err != nil || !vinfo.Supported {
		t.Skipf("Windows Recycle Bin unavailable on %s: %s (%v)", vol, vinfo.Reason, err)
	}

	const workers, perWorker = 8, 8
	var wg sync.WaitGroup
	for w := 0; w < workers; w++ {
		wg.Add(1)
		go func(w int) {
			defer wg.Done()
			for i := 0; i < perWorker; i++ {
				target := filepath.Join(work, fmt.Sprintf("w%d-%d.txt", w, i))
				if err := os.WriteFile(target, []byte(target), 0o644); err != nil {
					t.Error(err)
					return
				}
				rec, err := rb.Recycle(target)
				if err != nil {
					t.Errorf("Recycle: %v", err)
					return
				}
				// Back out of the bin, so a test run leaves nothing in it.
				if err := rb.RestoreFile(rec, target); err != nil {
					t.Errorf("RestoreFile: %v", err)
					return
				}
			}
		}(w)
	}
	wg.Wait()
}

func TestUndo_MoveNoUndoSkipsJournal(t *testing.T) {
	work, _ := setupUndoTestEnv(t)

	// 1. Non-overwrite path: destination does not exist yet.
	src1 := filepath.Join(work, "f.tmp")
	dst1 := filepath.Join(work, "f.txt")
	if err := os.WriteFile(src1, []byte("ok"), 0o644); err != nil {
		t.Fatalf("write src1: %v", err)
	}

	ans1, raw1, code1 := runJSONDispatch(t, "move", src1, dst1, "--yes", "--permanent", "--no-undo", "--json")
	if code1 != 0 || ans1.Status != "done" {
		t.Fatalf("move --no-undo (new dst) failed: code=%d raw=%s", code1, raw1)
	}
	if fileExists(src1) {
		t.Fatalf("src1 still exists after move")
	}
	if data, err := os.ReadFile(dst1); err != nil || string(data) != "ok" {
		t.Fatalf("dst1=%q err=%v, want ok", data, err)
	}
	if undoable, _ := ans1.Data["undoable"].(bool); undoable {
		t.Fatalf("expected undoable=false on non-overwrite --no-undo, got raw=%s", raw1)
	}
	if storage, _ := ans1.Data["storage"].(string); storage != "none" {
		t.Fatalf("expected storage=none on non-overwrite --no-undo, got %q raw=%s", storage, raw1)
	}
	if _, hasRunID := ans1.Numbers["runId"]; hasRunID {
		t.Fatalf("expected no runId in numbers on --no-undo, got raw=%s", raw1)
	}
	if _, hasRunID := ans1.Data["runId"]; hasRunID {
		t.Fatalf("expected no runId in data on --no-undo, got raw=%s", raw1)
	}

	// 2. Overwrite path: destination already exists.
	src2 := filepath.Join(work, "f2.tmp")
	if err := os.WriteFile(src2, []byte("v2"), 0o644); err != nil {
		t.Fatalf("write src2: %v", err)
	}
	ans2, raw2, code2 := runJSONDispatch(t, "move", src2, dst1, "--replace", "--yes", "--no-undo", "--json")
	if code2 != 0 || ans2.Status != "done" {
		t.Fatalf("move --replace --no-undo failed: code=%d raw=%s", code2, raw2)
	}
	if data, err := os.ReadFile(dst1); err != nil || string(data) != "v2" {
		t.Fatalf("dst1=%q err=%v, want v2", data, err)
	}
	if undoable, _ := ans2.Data["undoable"].(bool); undoable {
		t.Fatalf("expected undoable=false on overwrite --no-undo, got raw=%s", raw2)
	}
	if storage, _ := ans2.Data["storage"].(string); storage != "none" {
		t.Fatalf("expected storage=none on overwrite --no-undo, got %q raw=%s", storage, raw2)
	}
	if _, hasRunID := ans2.Numbers["runId"]; hasRunID {
		t.Fatalf("expected no runId in numbers on overwrite --no-undo, got raw=%s", raw2)
	}

	// Verify undo list remains empty.
	listAns, listRaw, listCode := runJSONDispatch(t, "undo", "list", "--json")
	if listCode != 0 {
		t.Fatalf("undo list failed: code=%d raw=%s", listCode, listRaw)
	}
	if runs, _ := listAns.Numbers["runs"].(float64); runs != 0 {
		t.Fatalf("expected 0 undo runs after --no-undo moves, got %v raw=%s", runs, listRaw)
	}
}

func chdirTempCheckingDeleteReports(t *testing.T, work string) {
	t.Helper()
	pkgDir, err := os.Getwd()
	if err != nil {
		t.Fatal(err)
	}
	before, err := filepath.Glob(filepath.Join(pkgDir, "delete_report_*.log"))
	if err != nil {
		t.Fatal(err)
	}
	beforeSet := make(map[string]struct{}, len(before))
	for _, p := range before {
		beforeSet[p] = struct{}{}
	}
	t.Chdir(work)
	t.Cleanup(func() {
		after, err := filepath.Glob(filepath.Join(pkgDir, "delete_report_*.log"))
		if err != nil {
			t.Errorf("glob delete_report_*.log in %s: %v", pkgDir, err)
			return
		}
		for _, p := range after {
			if _, existed := beforeSet[p]; !existed {
				t.Errorf("test left delete report in package folder: %s", p)
			}
		}
	})
}

func TestRecycleBatch_CompareDeleteUsesBatchAndRestores(t *testing.T) {
	work, fb := setupUndoTestEnv(t)
	chdirTempCheckingDeleteReports(t, work)
	src := filepath.Join(work, "src")
	dst := filepath.Join(work, "dst")
	if err := os.MkdirAll(src, 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.MkdirAll(dst, 0o755); err != nil {
		t.Fatal(err)
	}
	stamp := time.Date(2025, 7, 1, 12, 0, 0, 0, time.UTC)
	const total = 20
	for i := 0; i < total; i++ {
		name := fmt.Sprintf("f%02d.txt", i)
		body := []byte(fmt.Sprintf("payload-%02d", i))
		sp := filepath.Join(src, name)
		dp := filepath.Join(dst, name)
		if err := os.WriteFile(sp, body, 0o644); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(dp, body, 0o644); err != nil {
			t.Fatal(err)
		}
		_ = os.Chtimes(sp, stamp, stamp)
		_ = os.Chtimes(dp, stamp, stamp)
	}

	ans, raw, code := runJSONDispatch(t, "compare", src, dst, "del", "source", "--yes", "--json")
	if code != 0 || ans.Status != "done" {
		t.Fatalf("compare del failed: code=%d raw=%s", code, raw)
	}
	fb.mu.Lock()
	batchCalls, singleCalls := fb.batchCalls, fb.singleCalls
	fb.mu.Unlock()
	if batchCalls < 1 || singleCalls != 0 {
		t.Fatalf("expected RecycleBatch without per-file Recycle: batchCalls=%d singleCalls=%d", batchCalls, singleCalls)
	}
	if ans.Undo == nil || !ans.Undo.Available || ans.Undo.RunID <= 0 {
		t.Fatalf("expected undo metadata: %+v raw=%s", ans.Undo, raw)
	}
	for i := 0; i < total; i++ {
		p := filepath.Join(src, fmt.Sprintf("f%02d.txt", i))
		if _, err := os.Stat(p); !os.IsNotExist(err) {
			t.Fatalf("expected %s deleted, stat err=%v", p, err)
		}
	}

	uAns, uRaw, uCode := runJSONDispatch(t, "undo", fmt.Sprintf("%d", ans.Undo.RunID), "--json")
	if uCode != 0 || uAns.Status != "done" {
		t.Fatalf("undo failed: code=%d raw=%s", uCode, uRaw)
	}
	for i := 0; i < total; i++ {
		p := filepath.Join(src, fmt.Sprintf("f%02d.txt", i))
		want := fmt.Sprintf("payload-%02d", i)
		if got, err := os.ReadFile(p); err != nil || string(got) != want {
			t.Fatalf("restored %s = %q err=%v, want %q", p, got, err, want)
		}
	}
}

func TestRecycleBatch_CompareDeletePartialFailureIsolatesError(t *testing.T) {
	work, fb := setupUndoTestEnv(t)
	chdirTempCheckingDeleteReports(t, work)
	src := filepath.Join(work, "src")
	dst := filepath.Join(work, "dst")
	if err := os.MkdirAll(src, 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.MkdirAll(dst, 0o755); err != nil {
		t.Fatal(err)
	}
	stamp := time.Date(2025, 7, 1, 12, 0, 0, 0, time.UTC)
	const total = 6
	for i := 0; i < total; i++ {
		name := fmt.Sprintf("p%02d.txt", i)
		body := []byte(fmt.Sprintf("item-%02d", i))
		sp := filepath.Join(src, name)
		dp := filepath.Join(dst, name)
		if err := os.WriteFile(sp, body, 0o644); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(dp, body, 0o644); err != nil {
			t.Fatal(err)
		}
		_ = os.Chtimes(sp, stamp, stamp)
		_ = os.Chtimes(dp, stamp, stamp)
	}
	failPath := filepath.Join(src, "p02.txt")
	fb.setFailPath(failPath, errors.New("simulated locked file"))

	ans, raw, code := runJSONDispatch(t, "compare", src, dst, "del", "source", "--yes", "--json")
	if code == 0 {
		t.Fatalf("expected non-zero exit on partial failure, got 0 raw=%s", raw)
	}
	if _, err := os.Stat(failPath); err != nil {
		t.Fatalf("failing file should remain on disk: %v", err)
	}
	for i := 0; i < total; i++ {
		if i == 2 {
			continue
		}
		p := filepath.Join(src, fmt.Sprintf("p%02d.txt", i))
		if _, err := os.Stat(p); !os.IsNotExist(err) {
			t.Fatalf("expected %s deleted despite sibling error, stat err=%v", p, err)
		}
	}
	if ans.Undo == nil || !ans.Undo.Available || ans.Undo.RunID <= 0 {
		t.Fatalf("expected undoable run for partial deletes: %+v raw=%s", ans.Undo, raw)
	}

	uAns, uRaw, uCode := runJSONDispatch(t, "undo", fmt.Sprintf("%d", ans.Undo.RunID), "--json")
	if uCode != 0 || uAns.Status != "done" {
		t.Fatalf("undo partial run failed: code=%d raw=%s", uCode, uRaw)
	}
	for i := 0; i < total; i++ {
		p := filepath.Join(src, fmt.Sprintf("p%02d.txt", i))
		want := fmt.Sprintf("item-%02d", i)
		if got, err := os.ReadFile(p); err != nil || string(got) != want {
			t.Fatalf("restored %s = %q err=%v, want %q", p, got, err, want)
		}
	}
}

func TestCopyUndoRecorder_BatchedFlushAndInlineHash(t *testing.T) {
	work, _ := setupUndoTestEnv(t)
	var syncCount int
	origFlush := flushUndoJournal
	flushUndoJournal = func(f *os.File) error {
		syncCount++
		return origFlush(f)
	}
	t.Cleanup(func() { flushUndoJournal = origFlush })

	src := filepath.Join(work, "copy_src")
	dst := filepath.Join(work, "copy_dst")
	if err := os.MkdirAll(src, 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.MkdirAll(dst, 0o755); err != nil {
		t.Fatal(err)
	}
	const total = 270
	for i := 0; i < total; i++ {
		p := filepath.Join(src, fmt.Sprintf("f%03d.txt", i))
		if err := os.WriteFile(p, []byte(fmt.Sprintf("payload-%03d", i)), 0o644); err != nil {
			t.Fatal(err)
		}
	}

	ans, raw, code := runJSONDispatch(t, "copy", src, dst, "--json")
	if code != 0 || ans.Undo == nil || !ans.Undo.Available || ans.Undo.RunID <= 0 {
		t.Fatalf("copy failed: code=%d undo=%+v raw=%s", code, ans.Undo, raw)
	}
	if syncCount > 10 {
		t.Fatalf("expected batched journal flushes (<= 10 syncs for %d files), got %d", total, syncCount)
	}

	st, err := loadUndoRun(ans.Undo.RunID)
	if err != nil {
		t.Fatalf("loadUndoRun(%d): %v", ans.Undo.RunID, err)
	}
	createCount := 0
	for _, e := range st.Entries {
		if e.Op != undoOpCreate {
			continue
		}
		createCount++
		if e.NewSha256 == "" {
			t.Fatalf("entry %d (%s) missing inline NewSha256", e.Seq, e.Dst)
		}
	}
	if createCount != total {
		t.Fatalf("expected %d create entries in undo journal, got %d", total, createCount)
	}

	modified := filepath.Join(dst, "f005.txt")
	if err := os.WriteFile(modified, []byte("user-modified"), 0o644); err != nil {
		t.Fatal(err)
	}
	uAns, uRaw, uCode := runJSONDispatch(t, "undo", fmt.Sprintf("%d", ans.Undo.RunID), "--json")
	if uCode == 0 || int(uAns.Numbers["conflictCount"].(float64)) != 1 {
		t.Fatalf("expected conflict on modified file: code=%d raw=%s", uCode, uRaw)
	}
	if got, err := os.ReadFile(modified); err != nil || string(got) != "user-modified" {
		t.Fatalf("modified file was not preserved: %q err=%v", got, err)
	}
	if _, err := os.Stat(filepath.Join(dst, "f000.txt")); !os.IsNotExist(err) {
		t.Fatalf("expected unmodified copied file f000.txt removed on undo")
	}
}

func TestMoveCaseOnlyRename(t *testing.T) {
	work, _ := setupUndoTestEnv(t)

	dirEntryNames := func(dir string) []string {
		t.Helper()
		entries, err := os.ReadDir(dir)
		if err != nil {
			t.Fatalf("ReadDir(%s): %v", dir, err)
		}
		names := make([]string, 0, len(entries))
		for _, e := range entries {
			names = append(names, e.Name())
		}
		return names
	}
	hasExactName := func(dir, want string) bool {
		for _, n := range dirEntryNames(dir) {
			if n == want {
				return true
			}
		}
		return false
	}

	// 1. File case-only rename succeeds and updates on-disk casing.
	srcFile := filepath.Join(work, "sample.txt")
	dstFile := filepath.Join(work, "SAMPLE.txt")
	if err := os.WriteFile(srcFile, []byte("hello"), 0o644); err != nil {
		t.Fatal(err)
	}
	ans, raw, code := runJSONDispatch(t, "move", srcFile, dstFile, "--yes", "--json")
	if code != 0 || ans.Status != "done" {
		t.Fatalf("file case-only rename failed: code=%d status=%q raw=%s", code, ans.Status, raw)
	}
	if !hasExactName(work, "SAMPLE.txt") {
		t.Fatalf("expected exact name SAMPLE.txt in %v", dirEntryNames(work))
	}
	if data, err := os.ReadFile(dstFile); err != nil || string(data) != "hello" {
		t.Fatalf("content after rename = %q, err=%v", data, err)
	}

	// 2. Dry-run of case-only rename reports 0 conflicts and leaves name unchanged.
	mixedFile := filepath.Join(work, "Sample.txt")
	dAns, dRaw, dCode := runJSONDispatch(t, "move", dstFile, mixedFile, "--dry-run", "--yes", "--json")
	if dCode != 0 {
		t.Fatalf("dry-run case-only rename failed: code=%d raw=%s", dCode, dRaw)
	}
	if c, ok := dAns.Numbers["conflicts"].(float64); !ok || c != 0 {
		t.Fatalf("expected 0 conflicts in dry-run, got %v raw=%s", dAns.Numbers["conflicts"], dRaw)
	}
	if !hasExactName(work, "SAMPLE.txt") {
		t.Fatalf("dry-run changed name: %v", dirEntryNames(work))
	}

	// 3. Exact same case is still refused with exit 10.
	_, sRaw, sCode := runJSONDispatch(t, "move", dstFile, dstFile, "--yes", "--json")
	if sCode != 10 {
		t.Fatalf("exact-same-case move should return 10, got %d raw=%s", sCode, sRaw)
	}

	// 4. Directory case-only rename succeeds and preserves children.
	srcDir := filepath.Join(work, "subDir")
	dstDir := filepath.Join(work, "SUBDIR")
	if err := os.MkdirAll(srcDir, 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(srcDir, "child.txt"), []byte("inside"), 0o644); err != nil {
		t.Fatal(err)
	}
	dirAns, dirRaw, dirCode := runJSONDispatch(t, "move", srcDir, dstDir, "--yes", "--json")
	if dirCode != 0 || dirAns.Status != "done" {
		t.Fatalf("dir case-only rename failed: code=%d status=%q raw=%s", dirCode, dirAns.Status, dirRaw)
	}
	if !hasExactName(work, "SUBDIR") {
		t.Fatalf("expected exact dir name SUBDIR in %v", dirEntryNames(work))
	}
	if data, err := os.ReadFile(filepath.Join(dstDir, "child.txt")); err != nil || string(data) != "inside" {
		t.Fatalf("child after dir rename = %q, err=%v", data, err)
	}
}

func TestUndoMoveCaseOnlyRename(t *testing.T) {
	work, _ := setupUndoTestEnv(t)

	hasExactName := func(dir, want string) bool {
		t.Helper()
		entries, err := os.ReadDir(dir)
		if err != nil {
			t.Fatalf("ReadDir(%s): %v", dir, err)
		}
		for _, entry := range entries {
			if entry.Name() == want {
				return true
			}
		}
		return false
	}

	for _, tc := range []struct {
		name string
		src  string
		dst  string
		dir  bool
	}{
		{name: "file", src: "old-name.txt", dst: "OLD-NAME.txt"},
		{name: "folder", src: "old-folder", dst: "OLD-FOLDER", dir: true},
	} {
		t.Run(tc.name, func(t *testing.T) {
			src := filepath.Join(work, tc.src)
			dst := filepath.Join(work, tc.dst)
			if tc.dir {
				if err := os.Mkdir(src, 0o755); err != nil {
					t.Fatal(err)
				}
				if err := os.WriteFile(filepath.Join(src, "child.txt"), []byte("payload"), 0o644); err != nil {
					t.Fatal(err)
				}
			} else if err := os.WriteFile(src, []byte("payload"), 0o644); err != nil {
				t.Fatal(err)
			}

			moved, raw, code := runJSONDispatch(t, "move", src, dst, "--yes", "--json")
			if code != 0 || moved.Status != "done" || !hasExactName(work, tc.dst) {
				t.Fatalf("case-only move failed: code=%d status=%q raw=%s", code, moved.Status, raw)
			}
			uAns, uRaw, uCode := runJSONDispatch(t, "undo", fmt.Sprintf("%d", moved.Undo.RunID), "--json")
			if uCode != 0 || int(uAns.Numbers["restoredCount"].(float64)) != 1 || int(uAns.Numbers["conflictCount"].(float64)) != 0 {
				t.Fatalf("case-only undo failed: code=%d restored=%v conflicts=%v raw=%s", uCode, uAns.Numbers["restoredCount"], uAns.Numbers["conflictCount"], uRaw)
			}
			if !hasExactName(work, tc.src) || hasExactName(work, tc.dst) {
				t.Fatalf("undo did not restore original casing: %v", func() []string {
					entries, _ := os.ReadDir(work)
					names := make([]string, 0, len(entries))
					for _, e := range entries {
						names = append(names, e.Name())
					}
					return names
				}())
			}
			if tc.dir {
				if data, err := os.ReadFile(filepath.Join(src, "child.txt")); err != nil || string(data) != "payload" {
					t.Fatalf("restored folder child = %q, err=%v", data, err)
				}
			} else if data, err := os.ReadFile(src); err != nil || string(data) != "payload" {
				t.Fatalf("restored file = %q, err=%v", data, err)
			}
		})
	}
}

func TestUndoMoveCaseOnlyRenameConflict(t *testing.T) {
	work, _ := setupUndoTestEnv(t)
	src := filepath.Join(work, "original.txt")
	dst := filepath.Join(work, "renamed.txt")
	if err := os.WriteFile(src, []byte("moved payload"), 0o644); err != nil {
		t.Fatal(err)
	}
	moved, raw, code := runJSONDispatch(t, "move", src, dst, "--yes", "--json")
	if code != 0 || moved.Undo == nil || !moved.Undo.Available {
		t.Fatalf("move failed: code=%d raw=%s", code, raw)
	}
	if err := os.WriteFile(src, []byte("user data"), 0o644); err != nil {
		t.Fatal(err)
	}
	uAns, uRaw, uCode := runJSONDispatch(t, "undo", fmt.Sprintf("%d", moved.Undo.RunID), "--json")
	if uCode == 0 || int(uAns.Numbers["restoredCount"].(float64)) != 0 || int(uAns.Numbers["conflictCount"].(float64)) != 1 {
		t.Fatalf("expected occupied original path conflict: code=%d restored=%v conflicts=%v raw=%s", uCode, uAns.Numbers["restoredCount"], uAns.Numbers["conflictCount"], uRaw)
	}
	if data, err := os.ReadFile(src); err != nil || string(data) != "user data" {
		t.Fatalf("user file was not preserved: %q err=%v", data, err)
	}
	if data, err := os.ReadFile(dst); err != nil || string(data) != "moved payload" {
		t.Fatalf("moved file was changed: %q err=%v", data, err)
	}
}
