//go:build windows

package main

import (
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"testing"
	"time"

	"golang.org/x/sys/windows"
)

// FILEDO-0398: attrib and touch - set, clear, many targets, sub-folders, dry
// run, undo restores the old values, refusal on a drive root.

func metaTestAttrs(t *testing.T, p string) uint32 {
	t.Helper()
	st, err := readMetaState(p)
	if err != nil {
		t.Fatalf("read %s: %v", p, err)
	}
	return st.attrs & metaAttrMask
}

func metaTestTree(t *testing.T, work string) (a, b, sub, c string) {
	t.Helper()
	a = filepath.Join(work, "a.txt")
	b = filepath.Join(work, "b.log")
	sub = filepath.Join(work, "sub")
	c = filepath.Join(sub, "c.txt")
	if err := os.MkdirAll(sub, 0o755); err != nil {
		t.Fatal(err)
	}
	for _, f := range []string{a, b, c} {
		if err := os.WriteFile(f, []byte("x"), 0o644); err != nil {
			t.Fatal(err)
		}
		_ = writeMetaAttrs(f, windows.FILE_ATTRIBUTE_ARCHIVE)
	}
	return
}

func TestAttrib_SetClearManyRecurseDryRunUndo(t *testing.T) {
	work, _ := setupUndoTestEnv(t)
	a, b, sub, c := metaTestTree(t, work)
	t.Cleanup(func() {
		for _, f := range []string{a, b, c} {
			_ = writeMetaAttrs(f, 0)
		}
	})

	// Dry run changes nothing.
	ans, raw, code := runJSONDispatch(t, "attrib", filepath.Join(work, "*.txt"), "+r", "+h", "--recurse", "--dry-run", "--json")
	if code != 0 || ans.Status != "done" {
		t.Fatalf("dry run: code=%d raw=%s", code, raw)
	}
	if got := int(ans.Numbers["plannedItems"].(float64)); got != 2 {
		t.Fatalf("dry run plannedItems=%d, want 2 (%s)", got, raw)
	}
	if metaTestAttrs(t, a)&windows.FILE_ATTRIBUTE_READONLY != 0 {
		t.Fatalf("dry run changed %s", a)
	}

	// Set through sub-folders by mask: a.txt and sub\c.txt, not b.log.
	ans, raw, code = runJSONDispatch(t, "attrib", filepath.Join(work, "*.txt"), "+r", "+h", "-a", "--recurse", "--json")
	if code != 0 || ans.Undo == nil || ans.Undo.RunID <= 0 {
		t.Fatalf("attrib set: code=%d raw=%s", code, raw)
	}
	want := uint32(windows.FILE_ATTRIBUTE_READONLY | windows.FILE_ATTRIBUTE_HIDDEN)
	for _, f := range []string{a, c} {
		if got := metaTestAttrs(t, f); got != want {
			t.Fatalf("%s attrs=%#x, want %#x", f, got, want)
		}
	}
	if got := metaTestAttrs(t, b); got != windows.FILE_ATTRIBUTE_ARCHIVE {
		t.Fatalf("b.log changed: %#x", got)
	}

	// Undo restores the old attributes.
	uAns, uRaw, uCode := runJSONDispatch(t, "undo", strconv.FormatInt(ans.Undo.RunID, 10), "--json")
	if uCode != 0 || uAns.Status != "done" {
		t.Fatalf("undo: code=%d raw=%s", uCode, uRaw)
	}
	for _, f := range []string{a, c} {
		if got := metaTestAttrs(t, f); got != windows.FILE_ATTRIBUTE_ARCHIVE {
			t.Fatalf("after undo %s attrs=%#x, want archive only", f, got)
		}
	}

	// Many targets, folder with --recurse covers the folder and its contents; clear runs too.
	ans, raw, code = runJSONDispatch(t, "attrib", b, sub, "+s", "--recurse", "--json")
	if code != 0 || int(ans.Numbers["changedItems"].(float64)) != 3 {
		t.Fatalf("attrib many: code=%d raw=%s", code, raw)
	}
	ans, raw, code = runJSONDispatch(t, "attrib", b, sub, "-s", "--recurse", "--json")
	if code != 0 || int(ans.Numbers["changedItems"].(float64)) != 3 {
		t.Fatalf("attrib clear: code=%d raw=%s", code, raw)
	}
	if metaTestAttrs(t, c)&windows.FILE_ATTRIBUTE_SYSTEM != 0 {
		t.Fatalf("system bit not cleared on %s", c)
	}
}

func TestTouch_DateFromRecurseDryRunUndo(t *testing.T) {
	work, _ := setupUndoTestEnv(t)
	a, _, sub, c := metaTestTree(t, work)
	st0, _ := readMetaState(a)

	ans, raw, code := runJSONDispatch(t, "touch", a, "--date", "2001-02-03 04:05:06", "--dry-run", "--json")
	if code != 0 || int(ans.Numbers["plannedItems"].(float64)) != 1 {
		t.Fatalf("touch dry run: code=%d raw=%s", code, raw)
	}
	if st, _ := readMetaState(a); !metaSameInstant(st.times.modified, st0.times.modified) {
		t.Fatalf("dry run changed the date")
	}

	when := time.Date(2001, 2, 3, 4, 5, 6, 0, time.Local)
	ans, raw, code = runJSONDispatch(t, "touch", a, sub, "--date", "2001-02-03 04:05:06", "--all", "--recurse", "--json")
	if code != 0 || ans.Undo == nil || int(ans.Numbers["changedItems"].(float64)) != 3 {
		t.Fatalf("touch: code=%d raw=%s", code, raw)
	}
	for _, f := range []string{a, sub, c} {
		st, _ := readMetaState(f)
		if !metaSameInstant(st.times.modified, when) || !metaSameInstant(st.times.created, when) {
			t.Fatalf("%s dates %v/%v, want %v", f, st.times.modified, st.times.created, when)
		}
	}
	uAns, uRaw, uCode := runJSONDispatch(t, "undo", strconv.FormatInt(ans.Undo.RunID, 10), "--json")
	if uCode != 0 || uAns.Status != "done" {
		t.Fatalf("undo: code=%d raw=%s", uCode, uRaw)
	}
	if st, _ := readMetaState(a); !metaSameInstant(st.times.modified, st0.times.modified) || !metaSameInstant(st.times.created, st0.times.created) {
		t.Fatalf("undo did not restore dates of %s", a)
	}

	// --from copies the reference's modified date only by default.
	ref := filepath.Join(work, "ref.txt")
	if err := os.WriteFile(ref, []byte("r"), 0o644); err != nil {
		t.Fatal(err)
	}
	refWhen := time.Date(1999, 12, 31, 23, 59, 0, 0, time.Local)
	if err := writeMetaTimes(ref, metaTimes{modified: refWhen}); err != nil {
		t.Fatal(err)
	}
	ans, raw, code = runJSONDispatch(t, "touch", c, "--from", ref, "--json")
	if code != 0 {
		t.Fatalf("touch --from: code=%d raw=%s", code, raw)
	}
	if st, _ := readMetaState(c); !metaSameInstant(st.times.modified, refWhen) {
		t.Fatalf("--from did not copy the modified date: %v", st.times.modified)
	}
}

func TestTouch_DateISO8601AndFractional(t *testing.T) {
	work, _ := setupUndoTestEnv(t)
	a, _, _, _ := metaTestTree(t, work)

	wantUTC := time.Date(2026, 12, 1, 10, 11, 12, 345678900, time.UTC)
	wantLocal := time.Date(2026, 12, 1, 10, 11, 12, 345000000, time.Local)
	cases := []struct {
		name  string
		input string
		want  time.Time
	}{
		{name: "iso-utc-100ns", input: "2026-12-01T10:11:12.3456789Z", want: wantUTC},
		{name: "iso-offset-100ns", input: "2026-12-01T12:11:12.3456789+02:00", want: wantUTC},
		{name: "local-millis", input: "2026-12-01 10:11:12.345", want: wantLocal},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			got, err := parseTouchDate(tc.input)
			if err != nil {
				t.Fatalf("parseTouchDate(%q): %v", tc.input, err)
			}
			if !metaSameInstant(got, tc.want) {
				t.Fatalf("parseTouchDate(%q) = %v, want %v", tc.input, got, tc.want)
			}
			_, raw, code := runJSONDispatch(t, "touch", a, "--date", tc.input, "--modified", "--json")
			if code != 0 {
				t.Fatalf("touch --date %q: code=%d raw=%s", tc.input, code, raw)
			}
			st, err := readMetaState(a)
			if err != nil {
				t.Fatalf("readMetaState: %v", err)
			}
			if !metaSameInstant(st.times.modified, tc.want) {
				t.Fatalf("touch --date %q set %v, want %v", tc.input, st.times.modified, tc.want)
			}
		})
	}
}

func TestAttribTouch_RefuseDriveRootAndBadArgs(t *testing.T) {
	setupUndoTestEnv(t)
	for _, verb := range []string{"attrib", "touch"} {
		args := []string{verb, `C:\`, "--json"}
		if verb == "attrib" {
			args = []string{verb, `C:\`, "+r", "--json"}
		}
		ans, raw, code := runJSONDispatch(t, args...)
		if code != 12 || ans.Reason != reasonProtectedTarget {
			t.Fatalf("%s on drive root: code=%d raw=%s", verb, code, raw)
		}
	}
	if _, _, code := runJSONDispatch(t, "attrib", `C:\x`, "--json"); code != 10 {
		t.Fatalf("attrib without a change: code=%d, want 10", code)
	}
	if _, _, code := runJSONDispatch(t, "touch", `C:\x`, "--date", "yesterday", "--json"); code != 10 {
		t.Fatalf("touch with a bad date: code=%d, want 10", code)
	}
}

func TestMeta_IntentWaveFlushedBeforeChangeAndTwoFlushes(t *testing.T) {
	work, _ := setupUndoTestEnv(t)
	a, b, _, _ := metaTestTree(t, work)
	t.Cleanup(func() {
		for _, f := range []string{a, b} {
			_ = writeMetaAttrs(f, 0)
		}
	})

	prevFlush := flushUndoJournal
	t.Cleanup(func() { flushUndoJournal = prevFlush })

	flushes := 0
	sawIntentBeforeChange := false
	flushUndoJournal = func(f *os.File) error {
		flushes++
		if flushes == 1 {
			if metaTestAttrs(t, a)&windows.FILE_ATTRIBUTE_READONLY != 0 || metaTestAttrs(t, b)&windows.FILE_ATTRIBUTE_READONLY != 0 {
				t.Errorf("target modified before intent flush")
			}
			st, err := loadUndoRunFromPath(f.Name())
			if err != nil {
				t.Errorf("load intent journal at first flush: %v", err)
			} else {
				if len(st.Entries) != 2 || st.Finished != nil {
					t.Errorf("at first flush got %d entries finished=%v, want 2 open intents", len(st.Entries), st.Finished != nil)
				}
				for _, e := range st.Entries {
					if e.Op != undoOpSetMeta || e.Phase != undoPhaseIntent || e.NewAttrs&windows.FILE_ATTRIBUTE_READONLY == 0 {
						t.Errorf("unexpected intent entry at first flush: %+v", e)
					}
				}
				sawIntentBeforeChange = true
			}
		}
		return f.Sync()
	}

	ans, raw, code := runJSONDispatch(t, "attrib", a, b, "+r", "--json")
	if code != 0 || ans.Undo == nil || ans.Undo.RunID <= 0 {
		t.Fatalf("attrib failed: code=%d raw=%s", code, raw)
	}
	if !sawIntentBeforeChange {
		t.Fatalf("did not observe flushed intent wave before changes")
	}
	if flushes != 2 {
		t.Fatalf("flush count = %d, want 2 (intent wave + finish)", flushes)
	}
	st, err := loadUndoRun(ans.Undo.RunID)
	if err != nil {
		t.Fatal(err)
	}
	if st.Finished == nil || st.Finished.Status != "completed" {
		t.Fatalf("finished=%+v, want completed", st.Finished)
	}
	for _, e := range st.Entries {
		if e.Phase != undoPhaseDone {
			t.Fatalf("entry %+v phase=%q, want done", e, e.Phase)
		}
	}
}

func simulateKill(j *undoJournalWriter) int64 {
	id := j.runID
	_ = j.file.Close()
	j.file = nil
	_ = os.WriteFile(j.activePath, []byte("999999\n"), 0o600)
	return id
}

func TestMeta_KillPointsReconcileAndUndo(t *testing.T) {
	t.Run("after_intent_flush", func(t *testing.T) {
		work, _ := setupUndoTestEnv(t)
		a, b, _, _ := metaTestTree(t, work)
		stA, _ := readMetaState(a)
		stB, _ := readMetaState(b)

		j, err := openUndoJournal(undoRunHeader{
			Operation: "attrib", Summary: "kill1", Undoable: true, Storage: "in-place", PlannedFiles: 2,
		})
		if err != nil {
			t.Fatal(err)
		}
		intents := []undoJournalLine{
			metaJournalLine(1, metaItem{path: a, old: stA, attrs: stA.attrs | windows.FILE_ATTRIBUTE_READONLY}, undoPhaseIntent),
			metaJournalLine(2, metaItem{path: b, old: stB, attrs: stB.attrs | windows.FILE_ATTRIBUTE_READONLY}, undoPhaseIntent),
		}
		if err := j.recordEntries(intents); err != nil {
			t.Fatal(err)
		}
		runID := simulateKill(j)

		reconcileInterruptedUndoRuns()

		st, err := loadUndoRun(runID)
		if err != nil {
			t.Fatal(err)
		}
		if st.Finished == nil || st.Finished.Status != "interrupted" {
			t.Fatalf("finished=%+v, want interrupted", st.Finished)
		}
		for _, e := range st.Entries {
			if e.Phase != undoPhaseAborted {
				t.Fatalf("entry %d phase=%q, want aborted", e.Seq, e.Phase)
			}
		}
		uAns, uRaw, uCode := runJSONDispatch(t, "undo", strconv.FormatInt(runID, 10), "--json")
		if uCode != 0 || int(uAns.Numbers["restoredCount"].(float64)) != 0 {
			t.Fatalf("undo aborted run: code=%d raw=%s", uCode, uRaw)
		}
		if metaTestAttrs(t, a) != stA.attrs&metaAttrMask || metaTestAttrs(t, b) != stB.attrs&metaAttrMask {
			t.Fatalf("undo modified untouched items")
		}
	})

	t.Run("middle_of_loop", func(t *testing.T) {
		work, _ := setupUndoTestEnv(t)
		a, b, _, _ := metaTestTree(t, work)
		stA, _ := readMetaState(a)
		stB, _ := readMetaState(b)
		when := time.Date(2001, 2, 3, 4, 5, 6, 0, time.Local)

		j, err := openUndoJournal(undoRunHeader{
			Operation: "touch", Summary: "kill2", Undoable: true, Storage: "in-place", PlannedFiles: 2,
		})
		if err != nil {
			t.Fatal(err)
		}
		intents := []undoJournalLine{
			metaJournalLine(1, metaItem{path: a, old: stA, attrs: stA.attrs, times: metaTimes{modified: when}}, undoPhaseIntent),
			metaJournalLine(2, metaItem{path: b, old: stB, attrs: stB.attrs, times: metaTimes{modified: when}}, undoPhaseIntent),
		}
		if err := j.recordEntries(intents); err != nil {
			t.Fatal(err)
		}
		// Item 1 changed before kill; item 2 untouched.
		if err := writeMetaTimes(a, metaTimes{modified: when}); err != nil {
			t.Fatal(err)
		}
		runID := simulateKill(j)

		reconcileInterruptedUndoRuns()

		st, err := loadUndoRun(runID)
		if err != nil {
			t.Fatal(err)
		}
		if st.Entries[0].Phase != undoPhaseDone || st.Entries[1].Phase != undoPhaseAborted {
			t.Fatalf("phases got %q/%q, want done/aborted", st.Entries[0].Phase, st.Entries[1].Phase)
		}
		runs, _, _, err := listUndoRuns(50, false)
		if err != nil {
			t.Fatal(err)
		}
		found := false
		for _, r := range runs {
			if r.RunID == runID && r.Availability == "available" {
				found = true
			}
		}
		if !found {
			t.Fatalf("reconciled run %d not listed as available: %+v", runID, runs)
		}
		uAns, uRaw, uCode := runJSONDispatch(t, "undo", strconv.FormatInt(runID, 10), "--json")
		if uCode != 0 || int(uAns.Numbers["restoredCount"].(float64)) != 1 {
			t.Fatalf("undo mid-loop run: code=%d raw=%s", uCode, uRaw)
		}
		afterA, _ := readMetaState(a)
		afterB, _ := readMetaState(b)
		if !metaSameInstant(afterA.times.modified, stA.times.modified) {
			t.Fatalf("item a mtime=%v, want %v", afterA.times.modified, stA.times.modified)
		}
		if !metaSameInstant(afterB.times.modified, stB.times.modified) {
			t.Fatalf("item b mtime=%v, want %v", afterB.times.modified, stB.times.modified)
		}
	})

	t.Run("before_finish_line", func(t *testing.T) {
		work, _ := setupUndoTestEnv(t)
		a, b, _, _ := metaTestTree(t, work)
		t.Cleanup(func() {
			for _, f := range []string{a, b} {
				_ = writeMetaAttrs(f, 0)
			}
		})
		stA, _ := readMetaState(a)
		stB, _ := readMetaState(b)

		j, err := openUndoJournal(undoRunHeader{
			Operation: "attrib", Summary: "kill3", Undoable: true, Storage: "in-place", PlannedFiles: 2,
		})
		if err != nil {
			t.Fatal(err)
		}
		intents := []undoJournalLine{
			metaJournalLine(1, metaItem{path: a, old: stA, attrs: stA.attrs | windows.FILE_ATTRIBUTE_READONLY}, undoPhaseIntent),
			metaJournalLine(2, metaItem{path: b, old: stB, attrs: stB.attrs | windows.FILE_ATTRIBUTE_READONLY}, undoPhaseIntent),
		}
		if err := j.recordEntries(intents); err != nil {
			t.Fatal(err)
		}
		if err := writeMetaAttrs(a, stA.attrs|windows.FILE_ATTRIBUTE_READONLY); err != nil {
			t.Fatal(err)
		}
		if err := writeMetaAttrs(b, stB.attrs|windows.FILE_ATTRIBUTE_READONLY); err != nil {
			t.Fatal(err)
		}
		if err := j.recordCompletions([]undoJournalLine{
			{Seq: 1, Op: undoOpSetMeta, Phase: undoPhaseDone},
			{Seq: 2, Op: undoOpSetMeta, Phase: undoPhaseDone},
		}); err != nil {
			t.Fatal(err)
		}
		runID := simulateKill(j)

		reconcileInterruptedUndoRuns()

		st, err := loadUndoRun(runID)
		if err != nil {
			t.Fatal(err)
		}
		if st.Finished == nil || st.Finished.Status != "interrupted" {
			t.Fatalf("finished=%+v, want interrupted", st.Finished)
		}
		uAns, uRaw, uCode := runJSONDispatch(t, "undo", strconv.FormatInt(runID, 10), "--json")
		if uCode != 0 || int(uAns.Numbers["restoredCount"].(float64)) != 2 {
			t.Fatalf("undo before-finish run: code=%d raw=%s", uCode, uRaw)
		}
		if metaTestAttrs(t, a) != stA.attrs&metaAttrMask || metaTestAttrs(t, b) != stB.attrs&metaAttrMask {
			t.Fatalf("undo did not restore both items")
		}
	})

	t.Run("touch_created_and_accessed_equal_values", func(t *testing.T) {
		work, _ := setupUndoTestEnv(t)
		a, b, _, _ := metaTestTree(t, work)
		stA, _ := readMetaState(a)
		stB, _ := readMetaState(b)
		when := time.Date(2002, 3, 4, 5, 6, 7, 0, time.Local)

		j, err := openUndoJournal(undoRunHeader{
			Operation: "touch", Summary: "equal", Undoable: true, Storage: "in-place", PlannedFiles: 2,
		})
		if err != nil {
			t.Fatal(err)
		}
		intents := []undoJournalLine{
			metaJournalLine(1, metaItem{path: a, old: stA, attrs: stA.attrs, times: metaTimes{created: when}}, undoPhaseIntent),
			metaJournalLine(2, metaItem{path: b, old: stB, attrs: stB.attrs, times: metaTimes{accessed: when}}, undoPhaseIntent),
		}
		if err := j.recordEntries(intents); err != nil {
			t.Fatal(err)
		}
		// Leave a unchanged; update b's accessed time.
		if err := writeMetaTimes(b, metaTimes{accessed: when}); err != nil {
			t.Fatal(err)
		}
		runID := simulateKill(j)

		reconcileInterruptedUndoRuns()

		st, err := loadUndoRun(runID)
		if err != nil {
			t.Fatal(err)
		}
		for _, e := range st.Entries {
			if e.Phase != undoPhaseDone {
				t.Fatalf("entry %d phase=%q, want done when recorded old==new", e.Seq, e.Phase)
			}
		}
		uAns, uRaw, uCode := runJSONDispatch(t, "undo", strconv.FormatInt(runID, 10), "--json")
		if uCode != 0 || int(uAns.Numbers["restoredCount"].(float64)) != 2 {
			t.Fatalf("undo equal-values run: code=%d raw=%s", uCode, uRaw)
		}
		afterA, _ := readMetaState(a)
		if !metaSameInstant(afterA.times.created, stA.times.created) {
			t.Fatalf("unchanged item a ctime=%v, want %v", afterA.times.created, stA.times.created)
		}
	})

	t.Run("external_third_value_stays_intent", func(t *testing.T) {
		work, _ := setupUndoTestEnv(t)
		a, _, _, _ := metaTestTree(t, work)
		stA, _ := readMetaState(a)
		planned := time.Date(2001, 2, 3, 4, 5, 6, 0, time.Local)
		third := time.Date(2009, 8, 7, 6, 5, 4, 0, time.Local)

		j, err := openUndoJournal(undoRunHeader{
			Operation: "touch", Summary: "third", Undoable: true, Storage: "in-place", PlannedFiles: 1,
		})
		if err != nil {
			t.Fatal(err)
		}
		if err := j.recordEntries([]undoJournalLine{
			metaJournalLine(1, metaItem{path: a, old: stA, attrs: stA.attrs, times: metaTimes{modified: planned}}, undoPhaseIntent),
		}); err != nil {
			t.Fatal(err)
		}
		if err := writeMetaTimes(a, metaTimes{modified: third}); err != nil {
			t.Fatal(err)
		}
		runID := simulateKill(j)

		reconcileInterruptedUndoRuns()

		st, err := loadUndoRun(runID)
		if err != nil {
			t.Fatal(err)
		}
		if st.Entries[0].Phase != undoPhaseIntent {
			t.Fatalf("phase=%q, want intent when current differs from both old and new", st.Entries[0].Phase)
		}
	})
}

func TestMeta_JournalOpenFailureRefusesBeforeChange(t *testing.T) {
	work := t.TempDir()
	a, _, _, _ := metaTestTree(t, work)
	stA, _ := readMetaState(a)
	missing := filepath.Join(work, "should_not_exist.txt")

	blocker := filepath.Join(work, "state_is_a_file")
	if err := os.WriteFile(blocker, []byte("x"), 0o644); err != nil {
		t.Fatal(err)
	}
	t.Setenv("FILEDO_STATE_DIR", blocker)

	_, raw, code := runJSONDispatch(t, "attrib", a, "+r", "--json")
	if code == 0 {
		t.Fatalf("attrib succeeded despite broken journal: %s", raw)
	}
	if metaTestAttrs(t, a) != stA.attrs&metaAttrMask {
		t.Fatalf("attrib changed %s before refusing on journal error", a)
	}

	_, raw, code = runJSONDispatch(t, "touch", "--create", missing, "--date", "2001-02-03 04:05:06", "--json")
	if code == 0 {
		t.Fatalf("touch --create succeeded despite broken journal: %s", raw)
	}
	if fileExists(missing) {
		t.Fatalf("touch --create created %s before refusing on journal error", missing)
	}
}

func TestMeta_FailedItemGetsAbortedLine(t *testing.T) {
	work, _ := setupUndoTestEnv(t)
	a, b, _, _ := metaTestTree(t, work)
	stA, _ := readMetaState(a)
	stB, _ := readMetaState(b)

	// Force writeMetaTimesForRun to fail for b with ERROR_SHARING_VIOLATION.
	// Holding a GENERIC_READ handle with shareMode=0 does not block
	// FILE_WRITE_ATTRIBUTES opens on Windows (NTFS, ReFS/Dev Drive).
	prevWrite := writeMetaTimesForRun
	writeMetaTimesForRun = func(path string, tm metaTimes) error {
		if strings.EqualFold(filepath.Clean(path), filepath.Clean(b)) {
			return windows.ERROR_SHARING_VIOLATION
		}
		return prevWrite(path, tm)
	}
	t.Cleanup(func() { writeMetaTimesForRun = prevWrite })

	ans, raw, code := runJSONDispatch(t, "touch", a, b, "--date", "2005-06-07 08:09:10", "--json")
	if code == 0 || ans.Undo == nil || ans.Undo.RunID <= 0 {
		t.Fatalf("expected partial failure with undo run: code=%d raw=%s", code, raw)
	}
	st, err := loadUndoRun(ans.Undo.RunID)
	if err != nil {
		t.Fatal(err)
	}
	if st.Finished == nil || st.Finished.Status != "partial" {
		t.Fatalf("finished=%+v, want partial", st.Finished)
	}
	if len(st.Entries) != 2 || st.Entries[0].Phase != undoPhaseDone || st.Entries[1].Phase != undoPhaseAborted {
		t.Fatalf("entries=%+v, want [done, aborted]", st.Entries)
	}
	afterB, _ := readMetaState(b)
	if !metaSameInstant(afterB.times.modified, stB.times.modified) {
		t.Fatalf("locked item b changed")
	}
	if _, uRaw, uCode := runJSONDispatch(t, "undo", strconv.FormatInt(ans.Undo.RunID, 10), "--json"); uCode != 0 {
		t.Fatalf("undo partial run: code=%d raw=%s", uCode, uRaw)
	}
	afterA, _ := readMetaState(a)
	if !metaSameInstant(afterA.times.modified, stA.times.modified) {
		t.Fatalf("item a mtime=%v, want %v", afterA.times.modified, stA.times.modified)
	}
}

func TestMeta_PermanentUnchangedAndTouchCreate(t *testing.T) {
	work, _ := setupUndoTestEnv(t)
	a, _, _, _ := metaTestTree(t, work)
	stA, _ := readMetaState(a)
	t.Cleanup(func() { _ = writeMetaAttrs(a, 0) })

	prevFlush := flushUndoJournal
	t.Cleanup(func() { flushUndoJournal = prevFlush })
	flushes := 0
	flushUndoJournal = func(f *os.File) error {
		flushes++
		return f.Sync()
	}

	ans, raw, code := runJSONDispatch(t, "attrib", a, "+r", "--permanent", "--json")
	if code != 0 || ans.Undo == nil || ans.Undo.Available {
		t.Fatalf("attrib --permanent: code=%d raw=%s", code, raw)
	}
	if flushes != 0 {
		t.Fatalf("attrib --permanent flushed %d times, want 0", flushes)
	}

	created := filepath.Join(work, "created.txt")
	ans, raw, code = runJSONDispatch(t, "touch", "--create", a, created, "--date", "2003-04-05 06:07:08", "--json")
	if code != 0 || ans.Undo == nil || ans.Undo.RunID <= 0 {
		t.Fatalf("touch --create: code=%d raw=%s", code, raw)
	}
	if !fileExists(created) {
		t.Fatalf("touch --create did not make %s", created)
	}
	st, err := loadUndoRun(ans.Undo.RunID)
	if err != nil {
		t.Fatal(err)
	}
	if len(st.Entries) != 2 || st.Entries[0].Op != undoOpSetMeta || st.Entries[1].Op != undoOpCreate {
		t.Fatalf("entries=%+v, want [set_meta, create]", st.Entries)
	}
	if _, uRaw, uCode := runJSONDispatch(t, "undo", strconv.FormatInt(ans.Undo.RunID, 10), "--json"); uCode != 0 {
		t.Fatalf("undo touch --create: code=%d raw=%s", uCode, uRaw)
	}
	if fileExists(created) {
		t.Fatalf("undo did not remove %s", created)
	}
	afterA, _ := readMetaState(a)
	if !metaSameInstant(afterA.times.modified, stA.times.modified) {
		t.Fatalf("undo did not restore %s mtime: got %v want %v", a, afterA.times.modified, stA.times.modified)
	}
}
