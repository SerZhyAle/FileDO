//go:build windows

package main

import (
	"fmt"
	"os"
	"path/filepath"
	"strconv"
	"testing"
	"time"
)

// plannedBackend puts items under the names the caller chose, as the real bin does.
type plannedBackend struct{ *fakeRecycleBackend }

func (b plannedBackend) planItem(path string) binPlan {
	id := recycleItemID()
	return binPlan{id: id, data: filepath.Join(b.binDir, "$R"+id+filepath.Ext(path))}
}

func (b plannedBackend) recycleAs(path string, plan binPlan) (recycleRecord, error) {
	rec, err := b.Recycle(path)
	if err != nil {
		return rec, err
	}
	if err := os.Rename(rec.DataPath, plan.data); err != nil {
		return rec, err
	}
	rec.DataPath = plan.data
	return rec, nil
}

// Many small files in one replace-text cost a few journal flushes, not two each (FILEDO-1405).
func TestReplaceTextFlushesTheJournalOncePerWave(t *testing.T) {
	work, fb := setupUndoTestEnv(t)
	undoRecycle = plannedBackend{fb} // setupUndoTestEnv puts the real one back
	const files = 40
	for i := range files {
		if err := os.WriteFile(filepath.Join(work, fmt.Sprintf("f%02d.txt", i)), []byte("alpha"), 0o644); err != nil {
			t.Fatal(err)
		}
	}
	find, put := filepath.Join(t.TempDir(), "o"), filepath.Join(t.TempDir(), "n")
	_ = os.WriteFile(find, []byte("alpha"), 0o644)
	_ = os.WriteFile(put, []byte("gamma"), 0o644)
	flushes, prev := 0, flushUndoJournal
	flushUndoJournal = func(f *os.File) error { flushes++; return prev(f) }
	t.Cleanup(func() { flushUndoJournal = prev })

	ans, raw, code := runJSONDispatch(t, "replace-text", filepath.Join(work, "*.txt"), "--old-file", find, "--new-file", put, "--expect", "all", "--json")
	if code != 0 || ans.Status != "done" {
		t.Fatalf("exit %d: %s", code, raw)
	}
	if flushes > 4 {
		t.Errorf("%d flushes of the journal for %d files", flushes, files)
	}
	runs, _, _, err := listUndoRuns(5, true)
	if err != nil || len(runs) != 1 {
		t.Fatalf("runs %v, %v", runs, err)
	}
	if _, raw, code = runJSONDispatch(t, "undo", strconv.FormatInt(runs[0].RunID, 10), "--json"); code != 0 {
		t.Fatalf("undo exit %d: %s", code, raw)
	}
	for i := range files {
		if b, err := os.ReadFile(filepath.Join(work, fmt.Sprintf("f%02d.txt", i))); err != nil || string(b) != "alpha" {
			t.Errorf("file %d after undo: %q, %v", i, b, err)
		}
	}
}

// A run killed after a new file got its name and before the journal says so is
// undone all the same: the intent names the content.
func TestUndoKnowsAFileFromItsIntent(t *testing.T) {
	work, fb := setupUndoTestEnv(t)
	src, dst, fresh := filepath.Join(work, "src.txt"), filepath.Join(work, "dst.txt"), filepath.Join(work, "fresh.txt")
	_ = os.WriteFile(src, []byte("new text"), 0o644)
	_ = os.WriteFile(dst, []byte("old"), 0o644)
	info, err := os.Stat(src)
	if err != nil {
		t.Fatal(err)
	}
	sha := hashFileHexIfSmall(src, info.Size())
	j, err := openUndoJournal(undoRunHeader{Operation: "copy", Summary: work, Undoable: true, Storage: "recycle-bin"})
	if err != nil {
		t.Fatal(err)
	}
	if err := j.recordEntries([]undoJournalLine{
		copyIntentLine(1, plannedCopyReplace{src: src, dst: dst, srcInfo: info, replace: true, dstSize: 3}, sha),
		copyIntentLine(2, plannedCopyReplace{src: src, dst: fresh, srcInfo: info}, sha),
	}); err != nil {
		t.Fatal(err)
	}
	if _, err := fb.Recycle(dst); err != nil {
		t.Fatal(err)
	}
	for _, p := range []string{dst, fresh} {
		if err := os.WriteFile(p, []byte("new text"), 0o644); err != nil {
			t.Fatal(err)
		}
	}
	runID := j.runID
	_ = j.file.Close()
	j.file = nil
	_ = os.WriteFile(j.activePath, []byte("999999\n"), 0o600)

	if _, raw, code := runJSONDispatch(t, "undo", strconv.FormatInt(runID, 10), "--json"); code != 0 {
		t.Fatalf("undo exit %d: %s", code, raw)
	}
	if b, err := os.ReadFile(dst); err != nil || string(b) != "old" {
		t.Errorf("replaced file after undo: %q, %v", b, err)
	}
	if fileExists(fresh) {
		t.Error("the new file is still there")
	}
}

// After a power cut the record beside a file in the bin can be unreadable, and
// the search through the bin finds nothing. The intent still names the file.
func TestUndoFindsThePlannedItem(t *testing.T) {
	work, fb := setupUndoTestEnv(t)
	planned := filepath.Join(fb.binDir, "$RABC123.txt")
	_ = os.WriteFile(planned, []byte("old"), 0o644)
	e := &undoEntryState{Op: undoOpReplace, Phase: undoPhaseIntent, Dst: filepath.Join(work, "a.txt"), PlannedData: planned}
	none := func(string) (recycleRecord, bool) { return recycleRecord{}, false }
	_ = os.WriteFile(e.Dst, []byte("new"), 0o644)
	var notes []undoJournalLine
	reconcileInterruptedEntry(none, func(l undoJournalLine) { notes = append(notes, l) }, e)
	if e.Phase != undoPhaseDone || e.RecycleData != planned || len(notes) != 1 || notes[0].RecycleData != planned {
		t.Errorf("entry %+v, notes %+v", e, notes)
	}

	record, err := recycleInfoRecord(filepath.Join(work, "other.txt"), 3, time.Now())
	if err != nil {
		t.Fatal(err)
	}
	_ = os.WriteFile(filepath.Join(fb.binDir, "$IABC123.txt"), record, 0o600)
	if rec, ok := plannedBinRecord(e); ok {
		t.Errorf("took the item of another file: %+v", rec)
	}
}

func TestHeldNoticesAreSentDuringALongRun(t *testing.T) {
	var n folderNotices
	defer n.hold()()
	start := time.Now()
	if g := n.gather(`C:\nowhere\a`, start); !g.kept || len(g.folders) != 0 {
		t.Errorf("first notice: %+v", g)
	}
	if g := n.gather(`C:\nowhere\b`, start.Add(heldNoticesEvery/2)); len(g.folders) != 0 {
		t.Errorf("sent too early: %+v", g)
	}
	if g := n.gather(`C:\nowhere\a`, start.Add(heldNoticesEvery)); len(g.folders) != 2 {
		t.Errorf("due: %+v, want two folders", g)
	}
	if len(n.folders) != 0 {
		t.Errorf("still kept: %v", n.folders)
	}
}
