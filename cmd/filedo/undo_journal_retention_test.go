//go:build windows

package main

import (
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"filedo/statedir"
)

func setupUndoRetentionTest(t *testing.T, pol undoRetentionPolicy) string {
	t.Helper()
	t.Setenv(statedir.EnvOverride, t.TempDir())
	prevPol := undoRetentionTestOverride
	prevNow := undoNow
	undoRetentionTestOverride = &pol
	fixed := time.Date(2026, 12, 22, 12, 0, 0, 0, time.UTC)
	undoNow = func() time.Time { return fixed }
	t.Cleanup(func() {
		undoRetentionTestOverride = prevPol
		undoNow = prevNow
	})
	dir, err := undoJournalDir()
	if err != nil {
		t.Fatal(err)
	}
	return dir
}

func writeCompletedTestUndoRun(t *testing.T, op string, padSize int) int64 {
	t.Helper()
	j, err := openUndoJournal(undoRunHeader{
		Operation: op,
		Summary:   "retention-test",
		Undoable:  true,
		Storage:   "in-place",
	})
	if err != nil {
		t.Fatal(err)
	}
	payload := "dst"
	if padSize > 0 {
		payload = strings.Repeat("x", padSize)
	}
	if err := j.recordEntry(undoJournalLine{
		Seq:   1,
		Op:    undoOpCreate,
		Phase: undoPhaseDone,
		Src:   `C:\src\file.txt`,
		Dst:   payload,
		Size:  10,
	}); err != nil {
		t.Fatal(err)
	}
	if err := j.closeFinish("completed", 1, 10, 0); err != nil {
		t.Fatal(err)
	}
	return j.runID
}

func TestUndoJournalRetention_CountCapKeepsNewestAndMonotonicID(t *testing.T) {
	dir := setupUndoRetentionTest(t, undoRetentionPolicy{
		MaxRuns:  3,
		MaxBytes: 10 << 20,
		MaxAge:   30 * 24 * time.Hour,
	})
	var ids []int64
	for i := 0; i < 6; i++ {
		ids = append(ids, writeCompletedTestUndoRun(t, "copy", 0))
	}
	pruneUndoJournals(dir)

	for _, id := range ids[:3] {
		if _, err := os.Stat(undoRunLogPath(dir, id)); !os.IsNotExist(err) {
			t.Fatalf("expected old run %d to be pruned, err=%v", id, err)
		}
	}
	for _, id := range ids[3:] {
		if _, err := os.Stat(undoRunLogPath(dir, id)); err != nil {
			t.Fatalf("expected recent run %d to remain, err=%v", id, err)
		}
	}
	nextID := writeCompletedTestUndoRun(t, "copy", 0)
	if nextID <= ids[len(ids)-1] {
		t.Fatalf("run ID went backwards or reused: got %d, want > %d", nextID, ids[len(ids)-1])
	}
}

func TestUndoJournalRetention_ByteCapKeepsAtLeastNewestRun(t *testing.T) {
	dir := setupUndoRetentionTest(t, undoRetentionPolicy{
		MaxRuns:  100,
		MaxBytes: 10,
		MaxAge:   30 * 24 * time.Hour,
	})
	id1 := writeCompletedTestUndoRun(t, "copy", 512)
	id2 := writeCompletedTestUndoRun(t, "copy", 512)
	id3 := writeCompletedTestUndoRun(t, "copy", 512)
	pruneUndoJournals(dir)

	for _, oldID := range []int64{id1, id2} {
		if _, err := os.Stat(undoRunLogPath(dir, oldID)); !os.IsNotExist(err) {
			t.Fatalf("expected old run %d to be evicted under byte cap, err=%v", oldID, err)
		}
	}
	if _, err := os.Stat(undoRunLogPath(dir, id3)); err != nil {
		t.Fatalf("expected newest non-expired run %d to survive byte cap, err=%v", id3, err)
	}
}

func TestUndoJournalRetention_AgeCapPrunesExpiredRuns(t *testing.T) {
	dir := setupUndoRetentionTest(t, undoRetentionPolicy{
		MaxRuns:  100,
		MaxBytes: 10 << 20,
		MaxAge:   7 * 24 * time.Hour,
	})
	oldID := writeCompletedTestUndoRun(t, "copy", 0)
	freshID := writeCompletedTestUndoRun(t, "copy", 0)
	expiredTime := undoNow().Add(-8 * 24 * time.Hour)
	if err := os.Chtimes(undoRunLogPath(dir, oldID), expiredTime, expiredTime); err != nil {
		t.Fatal(err)
	}
	pruneUndoJournals(dir)

	if _, err := os.Stat(undoRunLogPath(dir, oldID)); !os.IsNotExist(err) {
		t.Fatalf("expected expired run %d to be pruned, err=%v", oldID, err)
	}
	if _, err := os.Stat(undoRunLogPath(dir, freshID)); err != nil {
		t.Fatalf("expected fresh run %d to remain, err=%v", freshID, err)
	}
}

func TestUndoJournalRetention_ActiveRunNeverPruned(t *testing.T) {
	dir := setupUndoRetentionTest(t, undoRetentionPolicy{
		MaxRuns:  1,
		MaxBytes: 10,
		MaxAge:   24 * time.Hour,
	})
	activeID := writeCompletedTestUndoRun(t, "copy", 512)
	activePath := undoActivePath(dir, activeID)
	if err := os.WriteFile(activePath, []byte(fmt.Sprintf("%d\n", os.Getpid())), 0o600); err != nil {
		t.Fatal(err)
	}
	oldTime := undoNow().Add(-10 * 24 * time.Hour)
	if err := os.Chtimes(undoRunLogPath(dir, activeID), oldTime, oldTime); err != nil {
		t.Fatal(err)
	}
	newestID := writeCompletedTestUndoRun(t, "copy", 512)
	pruneUndoJournals(dir)

	if _, err := os.Stat(undoRunLogPath(dir, activeID)); err != nil {
		t.Fatalf("expected active run %d to never be pruned, err=%v", activeID, err)
	}
	if _, err := os.Stat(undoRunLogPath(dir, newestID)); err != nil {
		t.Fatalf("expected newest completed run %d to remain, err=%v", newestID, err)
	}
}

func TestUndoJournalRetention_ParentPinsChildRuns(t *testing.T) {
	dir := setupUndoRetentionTest(t, undoRetentionPolicy{
		MaxRuns:  2,
		MaxBytes: 10 << 20,
		MaxAge:   30 * 24 * time.Hour,
	})
	childID := writeCompletedTestUndoRun(t, "copy", 0)
	unpinnedID := writeCompletedTestUndoRun(t, "copy", 0)

	parent, err := openUndoJournal(undoRunHeader{
		Operation: "batch",
		Summary:   "parent-batch",
		Undoable:  true,
		Storage:   "in-place",
	})
	if err != nil {
		t.Fatal(err)
	}
	if err := parent.recordEntry(undoJournalLine{
		Seq:        1,
		Op:         undoOpChildRun,
		Phase:      undoPhaseDone,
		ChildRunID: childID,
		Src:        "copy",
	}); err != nil {
		t.Fatal(err)
	}
	if err := parent.closeFinish("completed", 1, 10, 0); err != nil {
		t.Fatal(err)
	}
	newestID := writeCompletedTestUndoRun(t, "copy", 0)
	pruneUndoJournals(dir)

	if _, err := os.Stat(undoRunLogPath(dir, unpinnedID)); !os.IsNotExist(err) {
		t.Fatalf("expected unpinned run %d to be pruned, err=%v", unpinnedID, err)
	}
	for _, keepID := range []int64{parent.runID, newestID, childID} {
		if _, err := os.Stat(undoRunLogPath(dir, keepID)); err != nil {
			t.Fatalf("expected run %d to remain (parent/child pin), err=%v", keepID, err)
		}
	}
}

func TestUndoJournalRetention_ChainLongerThanCapUndoesEveryStep(t *testing.T) {
	work, _ := setupUndoTestEnv(t)
	prevPol := undoRetentionTestOverride
	undoRetentionTestOverride = &undoRetentionPolicy{MaxRuns: 3, MaxBytes: 10 << 20, MaxAge: 24 * time.Hour}
	t.Cleanup(func() { undoRetentionTestOverride = prevPol })

	args := []string{"chain"}
	var dirs []string
	for i := 0; i < 8; i++ {
		d := filepath.Join(work, fmt.Sprintf("made-%d", i))
		dirs = append(dirs, d)
		args = append(args, "--step", fmt.Sprintf("mkdir %q", d))
	}
	ans, raw, code := runJSONDispatch(t, append(args, "--json")...)
	if code != 0 || ans.Undo == nil || !ans.Undo.Available {
		t.Fatalf("chain: code=%d raw=%s", code, raw)
	}
	if _, uRaw, uCode := runJSONDispatch(t, "undo", fmt.Sprintf("%d", ans.Undo.RunID), "--json"); uCode != 0 {
		t.Fatalf("chain undo: code=%d raw=%s", uCode, uRaw)
	}
	for _, d := range dirs {
		if _, err := os.Stat(d); !os.IsNotExist(err) {
			t.Errorf("folder %q still there after undo, err=%v", d, err)
		}
	}
}

func TestUndoJournalRetention_BatchLongerThanCapUndoesEveryLine(t *testing.T) {
	work, _ := setupUndoTestEnv(t)
	prevPol := undoRetentionTestOverride
	undoRetentionTestOverride = &undoRetentionPolicy{MaxRuns: 3, MaxBytes: 10 << 20, MaxAge: 24 * time.Hour}
	t.Cleanup(func() { undoRetentionTestOverride = prevPol })

	var script strings.Builder
	var dirs []string
	for i := 0; i < 8; i++ {
		d := filepath.Join(work, fmt.Sprintf("made-%d", i))
		dirs = append(dirs, d)
		fmt.Fprintf(&script, "mkdir %q\r\n", d)
	}
	list := filepath.Join(work, "batch.lst")
	if err := os.WriteFile(list, []byte(script.String()), 0o644); err != nil {
		t.Fatal(err)
	}
	ans, raw, code := runJSONDispatch(t, "from", list, "--json")
	if code != 0 || ans.Undo == nil || !ans.Undo.Available {
		t.Fatalf("batch: code=%d raw=%s", code, raw)
	}
	if _, uRaw, uCode := runJSONDispatch(t, "undo", fmt.Sprintf("%d", ans.Undo.RunID), "--json"); uCode != 0 {
		t.Fatalf("batch undo: code=%d raw=%s", uCode, uRaw)
	}
	for _, d := range dirs {
		if _, err := os.Stat(d); !os.IsNotExist(err) {
			t.Errorf("folder %q still there after undo, err=%v", d, err)
		}
	}
}

func TestUndoJournalRetention_HoldMarkerOfLiveProcessOnly(t *testing.T) {
	dir := setupUndoRetentionTest(t, undoRetentionPolicy{MaxRuns: 1, MaxBytes: 10 << 20, MaxAge: 30 * 24 * time.Hour})
	undoNow = time.Now
	write := func(pid int, floor int64) string {
		p := filepath.Join(dir, fmt.Sprintf("hold-%d", pid))
		if err := os.WriteFile(p, []byte(fmt.Sprintf("%d\n", floor)), 0o600); err != nil {
			t.Fatal(err)
		}
		return p
	}
	held := write(os.Getppid(), 1)
	first := writeCompletedTestUndoRun(t, "copy", 0)
	writeCompletedTestUndoRun(t, "copy", 0)
	pruneUndoJournals(dir)
	if _, err := os.Stat(undoRunLogPath(dir, first)); err != nil {
		t.Fatalf("expected held run %d to remain, err=%v", first, err)
	}
	if err := os.Remove(held); err != nil {
		t.Fatal(err)
	}
	dead := write(0x7FFFFFF0, 1)
	pruneUndoJournals(dir)
	if _, err := os.Stat(undoRunLogPath(dir, first)); !os.IsNotExist(err) {
		t.Fatalf("expected run %d to be pruned, err=%v", first, err)
	}
	if _, err := os.Stat(dead); !os.IsNotExist(err) {
		t.Fatalf("expected the dead process marker to be removed, err=%v", err)
	}
}

func TestUndoJournalRetention_CompactTimestampsOmitZero(t *testing.T) {
	dir := setupUndoRetentionTest(t, undoRetentionPolicy{
		MaxRuns:  10,
		MaxBytes: 10 << 20,
		MaxAge:   30 * 24 * time.Hour,
	})
	id := writeCompletedTestUndoRun(t, "copy", 0)
	raw, err := os.ReadFile(undoRunLogPath(dir, id))
	if err != nil {
		t.Fatal(err)
	}
	if strings.Contains(string(raw), "0001-01-01T00:00:00Z") {
		t.Fatalf("expected zero timestamps to be omitted from journal:\n%s", string(raw))
	}
	st, err := loadUndoRun(id)
	if err != nil {
		t.Fatalf("loadUndoRun failed on compact journal: %v", err)
	}
	if st.Header.RunID != id || st.Finished == nil || len(st.Entries) != 1 {
		t.Fatalf("unexpected parsed run state: %+v", st)
	}
}

func TestUndoJournalRetention_EnvAndSettingsConfig(t *testing.T) {
	stateDir := t.TempDir()
	t.Setenv(statedir.EnvOverride, stateDir)
	prevPol := undoRetentionTestOverride
	undoRetentionTestOverride = nil
	t.Cleanup(func() { undoRetentionTestOverride = prevPol })

	def := loadUndoRetentionPolicy()
	if def.MaxRuns != undoMaxRunsDefault || def.MaxBytes != int64(undoMaxMBDefault)<<20 || def.MaxAge != time.Duration(undoMaxDaysDefault)*24*time.Hour {
		t.Fatalf("unexpected default policy: %+v", def)
	}

	settings := `{"undoMaxRuns": 55, "undoMaxMB": 4, "undoMaxDays": 14}`
	if err := os.WriteFile(filepath.Join(stateDir, "cli-settings.json"), []byte(settings), 0o600); err != nil {
		t.Fatal(err)
	}
	fromFile := loadUndoRetentionPolicy()
	if fromFile.MaxRuns != 55 || fromFile.MaxBytes != 4<<20 || fromFile.MaxAge != 14*24*time.Hour {
		t.Fatalf("unexpected cli-settings policy: %+v", fromFile)
	}

	t.Setenv("FILEDO_UNDO_MAX_RUNS", "1")
	t.Setenv("FILEDO_UNDO_MAX_MB", "0")
	t.Setenv("FILEDO_UNDO_MAX_DAYS", "9999")
	clamped := loadUndoRetentionPolicy()
	if clamped.MaxRuns != undoMaxRunsMin || clamped.MaxBytes != int64(undoMaxMBMin)<<20 || clamped.MaxAge != time.Duration(undoMaxDaysMax)*24*time.Hour {
		t.Fatalf("unexpected clamped env policy: %+v", clamped)
	}

	t.Setenv("FILEDO_UNDO_MAX_RUNS", "999999")
	maxed := loadUndoRetentionPolicy()
	if maxed.MaxRuns != undoMaxRunsMax {
		t.Fatalf("MaxRuns = %d, want %d", maxed.MaxRuns, undoMaxRunsMax)
	}
}

func TestRunLists_SweepExpiredAndMaxFiles(t *testing.T) {
	t.Setenv(statedir.EnvOverride, t.TempDir())
	prevNow := runListNow
	fixed := time.Date(2026, 12, 22, 12, 0, 0, 0, time.UTC)
	runListNow = func() time.Time { return fixed }
	t.Cleanup(func() { runListNow = prevNow })

	total := runListMaxFiles + 5
	var paths []string
	for i := 0; i < total; i++ {
		p, err := runListPath(fmt.Sprintf("copy-clash-%03d.lst", i))
		if err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(p, []byte("C:\\a\r\n"), 0o644); err != nil {
			t.Fatal(err)
		}
		mt := fixed.Add(-time.Duration(total-i) * time.Minute)
		if err := os.Chtimes(p, mt, mt); err != nil {
			t.Fatal(err)
		}
		paths = append(paths, p)
	}
	expiredPath, err := runListPath("copy-failed-expired.lst")
	if err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(expiredPath, []byte("C:\\b\r\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	old := fixed.Add(-8 * 24 * time.Hour)
	if err := os.Chtimes(expiredPath, old, old); err != nil {
		t.Fatal(err)
	}

	sweepExpiredRunLists()

	if _, err := os.Stat(expiredPath); !os.IsNotExist(err) {
		t.Fatalf("expected expired list file to be removed, err=%v", err)
	}
	for _, p := range paths[:5] {
		if _, err := os.Stat(p); !os.IsNotExist(err) {
			t.Fatalf("expected oldest list file %s to be pruned, err=%v", p, err)
		}
	}
	for _, p := range paths[5:] {
		if _, err := os.Stat(p); err != nil {
			t.Fatalf("expected recent list file %s to remain, err=%v", p, err)
		}
	}
}

func TestStateList_CompactsSupersededLinesOnReload(t *testing.T) {
	p := filepath.Join(t.TempDir(), "check_files.list")
	var b strings.Builder
	fmt.Fprintf(&b, "%s%d\n", stateListHeaderPrefix, stateListFormat)
	base := time.Date(2026, 12, 1, 0, 0, 0, 0, time.UTC)
	for i := 0; i < 140; i++ {
		st := fileStamp{size: int64(i + 1), mod: base.Add(time.Duration(i) * time.Second), vol: 0x12345678, fid: 0x0102030405060708}
		b.WriteString(formatStateLine(`C:\work\a.bin`, st))
		b.WriteString(formatStateLine(`C:\work\b.bin`, st))
	}
	if err := os.WriteFile(p, []byte(b.String()), 0o644); err != nil {
		t.Fatal(err)
	}

	l, err := loadStateList(p)
	if err != nil {
		t.Fatal(err)
	}
	if l.Len() != 2 {
		t.Fatalf("Len() = %d, want 2", l.Len())
	}
	if !l.needsRewrite {
		t.Fatal("expected needsRewrite=true when validLines exceeds compact threshold and duplicates outnumber entries")
	}
}

// FILEDO-1224: the steps of one long chain stay over the limit for as long as the
// chain does. A start that cannot remove anything must not try again each time.
func TestUndoJournalRetention_PinnedRunsArePrunedForOnce(t *testing.T) {
	dir := setupUndoRetentionTest(t, undoRetentionPolicy{MaxRuns: 20, MaxBytes: 10 << 20, MaxAge: 30 * 24 * time.Hour})
	undoNow = time.Now
	var children []int64
	for range 5 {
		children = append(children, writeCompletedTestUndoRun(t, "copy", 0))
	}
	parent, err := openUndoJournal(undoRunHeader{Operation: "batch", Summary: "chain", Undoable: true, Storage: "in-place"})
	if err != nil {
		t.Fatal(err)
	}
	for i, id := range children {
		if err := parent.recordEntry(undoJournalLine{Seq: i + 1, Op: undoOpChildRun, Phase: undoPhaseDone, ChildRunID: id, Src: "copy"}); err != nil {
			t.Fatal(err)
		}
	}
	if err := parent.closeFinish("completed", 5, 10, 0); err != nil {
		t.Fatal(err)
	}
	undoRetentionTestOverride.MaxRuns = 2
	stamp := filepath.Join(dir, undoPruneLeftName)
	pruned := func(step string, want bool) {
		t.Helper()
		before, _ := os.ReadFile(stamp)
		old := time.Now().Add(-time.Minute)
		_ = os.Chtimes(stamp, old, old)
		reconcileInterruptedUndoRuns()
		fi, err := os.Stat(stamp)
		if err != nil {
			t.Fatalf("%s: %v", step, err)
		}
		if got := fi.ModTime().After(old.Add(time.Second)); got != want {
			t.Errorf("%s: pruned %v, want %v (stamp %s)", step, got, want, before)
		}
	}
	reconcileInterruptedUndoRuns()
	pruned("second start", false)
	last := writeCompletedTestUndoRun(t, "copy", 0)
	_ = os.Remove(stamp)
	reconcileInterruptedUndoRuns()
	pruned("start after a prune with a new run", false)
	undoNow = func() time.Time { return time.Now().Add(2 * undoPruneRetry) }
	pruned("two hours later", true)
	for _, id := range append(children, parent.runID, last) {
		if _, err := os.Stat(undoRunLogPath(dir, id)); err != nil {
			t.Errorf("run %d is gone: %v", id, err)
		}
	}
}
