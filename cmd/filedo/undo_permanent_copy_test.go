//go:build windows

package main

import (
	"encoding/json"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"filedo/callstat"
	"filedo/fsx"
	"filedo/statedir"
)

func listUndoJournalFiles(t *testing.T, stateDir string) []string {
	t.Helper()
	dir := filepath.Join(stateDir, "undo")
	entries, err := os.ReadDir(dir)
	if err != nil {
		if os.IsNotExist(err) {
			return nil
		}
		t.Fatal(err)
	}
	var out []string
	for _, e := range entries {
		if _, ok := parseUndoRunFilename(e.Name()); ok {
			out = append(out, filepath.Join(dir, e.Name()))
		}
	}
	return out
}

func countStorageNoneJournals(t *testing.T, files []string) int {
	t.Helper()
	n := 0
	for _, p := range files {
		data, err := os.ReadFile(p)
		if err != nil {
			t.Fatal(err)
		}
		first, _, _ := strings.Cut(string(data), "\n")
		if strings.Contains(first, `"storage":"none"`) {
			n++
		}
	}
	return n
}

func TestPermanentCopy_DoesNotEvictEarlierUndoableRun(t *testing.T) {
	work, _ := setupUndoTestEnv(t)
	stateDir := os.Getenv(statedir.EnvOverride)

	delFile := filepath.Join(work, "keep-me.txt")
	if err := os.WriteFile(delFile, []byte("precious"), 0o644); err != nil {
		t.Fatal(err)
	}
	delAns, delRaw, delCode := runJSONDispatch(t, "delete", delFile, "--yes", "--json")
	if delCode != 0 || delAns.Undo == nil || !delAns.Undo.Available {
		t.Fatalf("delete failed: code=%d raw=%s", delCode, delRaw)
	}
	delRunID := delAns.Undo.RunID

	before := listUndoJournalFiles(t, stateDir)
	beforeNone := countStorageNoneJournals(t, before)
	t.Logf("journals before 250 permanent replacing copies: total=%d storageNone=%d", len(before), beforeNone)
	if len(before) != 1 || beforeNone != 0 {
		t.Fatalf("unexpected journals before: total=%d storageNone=%d", len(before), beforeNone)
	}

	src := filepath.Join(work, "src.txt")
	dst := filepath.Join(work, "dst.txt")
	if err := os.WriteFile(src, []byte("v0"), 0o644); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(dst, []byte("old"), 0o644); err != nil {
		t.Fatal(err)
	}

	var lastPermID int64
	for i := 1; i <= 250; i++ {
		if err := os.WriteFile(src, []byte(fmt.Sprintf("v%d", i)), 0o644); err != nil {
			t.Fatal(err)
		}
		if i == 1 || i == 250 {
			ans, raw, code := runJSONDispatch(t, "copy", src, dst, "replace", "--permanent", "--json")
			if code != 0 {
				t.Fatalf("copy %d failed: code=%d raw=%s", i, code, raw)
			}
			if v, ok := ans.Numbers["runId"].(float64); ok {
				lastPermID = int64(v)
			}
			continue
		}
		if err := runCopyWithPolicy("copy", src, dst, ConflictReplace, true); err != nil {
			t.Fatalf("copy %d failed: %v", i, err)
		}
	}

	after := listUndoJournalFiles(t, stateDir)
	afterNone := countStorageNoneJournals(t, after)
	t.Logf("journals after 250 permanent replacing copies: total=%d storageNone=%d", len(after), afterNone)
	if len(after) != 1 || afterNone != 0 {
		t.Fatalf("expected only the undoable delete journal to remain: total=%d storageNone=%d files=%v", len(after), afterNone, after)
	}

	runs, _, _, err := listUndoRuns(50, false)
	if err != nil {
		t.Fatal(err)
	}
	found := false
	for _, r := range runs {
		if r.RunID == delRunID {
			found = true
		}
	}
	if !found {
		t.Fatalf("undo list lost earlier undoable run %d: %+v", delRunID, runs)
	}

	if lastPermID <= 0 {
		t.Fatalf("expected positive permanent runId, got %d", lastPermID)
	}
	_, permRaw, permCode := runJSONDispatch(t, "undo", fmt.Sprint(lastPermID), "--json")
	if permCode != 11 || !strings.Contains(strings.ToLower(permRaw), "was not found") || !strings.Contains(strings.ToLower(permRaw), "permanent") {
		t.Fatalf("undo permanent run %d: code=%d raw=%s, want exit 11 mentioning permanent", lastPermID, permCode, permRaw)
	}

	_, uRaw, uCode := runJSONDispatch(t, "undo", fmt.Sprint(delRunID), "--json")
	if uCode != 0 {
		t.Fatalf("undo delete run %d failed: code=%d raw=%s", delRunID, uCode, uRaw)
	}
	if got, err := os.ReadFile(delFile); err != nil || string(got) != "precious" {
		t.Fatalf("restored file=%q err=%v, want precious", got, err)
	}
}

func TestPermanentCopyCrashHelper(t *testing.T) {
	mode := os.Getenv("FILEDO_CRASH_HELPER_MODE")
	if mode == "" {
		return
	}
	stateDir := os.Getenv("FILEDO_CRASH_HELPER_STATE")
	src := os.Getenv("FILEDO_CRASH_HELPER_SRC")
	dst := os.Getenv("FILEDO_CRASH_HELPER_DST")
	if stateDir == "" || src == "" || dst == "" {
		os.Exit(2)
	}
	t.Setenv(statedir.EnvOverride, stateDir)
	prev := undoRecycle
	undoRecycle = newFakeRecycleBackend(t)
	defer func() { undoRecycle = prev }()

	switch mode {
	case "staging":
		testCopyAfterStageWrite = func(partialPath string) {
			os.Exit(99)
		}
		defer func() { testCopyAfterStageWrite = nil }()
	case "after-intent":
		testCopyAfterWaveIntent = func() {
			os.Exit(99)
		}
		defer func() { testCopyAfterWaveIntent = nil }()
	default:
		os.Exit(3)
	}
	_ = runCopyWithPolicy("copy", src, dst, ConflictReplace, true)
	os.Exit(4)
}

func TestPermanentCopy_CrashDuringStagingAndAfterIntentPreservesCompetingWriter(t *testing.T) {
	for _, mode := range []string{"staging", "after-intent"} {
		t.Run(mode, func(t *testing.T) {
			work, _ := setupUndoTestEnv(t)
			stateDir := os.Getenv(statedir.EnvOverride)
			src := filepath.Join(work, "src.txt")
			dst := filepath.Join(work, "dst.txt")
			if err := os.WriteFile(src, []byte("payload-from-crashed-copy"), 0o644); err != nil {
				t.Fatal(err)
			}
			if err := os.WriteFile(dst, []byte("competing-dst"), 0o644); err != nil {
				t.Fatal(err)
			}

			cmd := exec.Command(os.Args[0], "-test.run=^TestPermanentCopyCrashHelper$")
			cmd.Env = append(os.Environ(),
				"FILEDO_CRASH_HELPER_STATE="+stateDir,
				"FILEDO_CRASH_HELPER_MODE="+mode,
				"FILEDO_CRASH_HELPER_SRC="+src,
				"FILEDO_CRASH_HELPER_DST="+dst,
			)
			err := cmd.Run()
			exitErr, ok := err.(*exec.ExitError)
			if !ok || exitErr.ExitCode() != 99 {
				t.Fatalf("crash helper (%s) exit=%v, want 99", mode, err)
			}

			// Verify active marker, journal and unique partial exist before reconcile.
			undoDir := filepath.Join(stateDir, "undo")
			markers, _ := filepath.Glob(filepath.Join(undoDir, "active-*"))
			runs := listUndoJournalFiles(t, stateDir)
			if len(markers) != 1 || len(runs) != 1 {
				t.Fatalf("expected 1 marker and 1 journal before reconcile, got markers=%v runs=%v", markers, runs)
			}
			partialsBefore, _ := filepath.Glob(filepath.Join(work, "*.filedo-partial"))
			if len(partialsBefore) != 1 {
				t.Fatalf("expected 1 unique partial before reconcile, got %v", partialsBefore)
			}
			ownedPartial := partialsBefore[0]
			if strings.EqualFold(ownedPartial, fsx.PartialName(dst)) {
				t.Fatalf("expected uniquely named partial, got default %s", ownedPartial)
			}

			// Plant competing writer files: shared partial name and another unique partial.
			competingShared := fsx.PartialName(dst)
			competingUnique := fsx.SideName(dst, ".deadbeef01234567"+fsx.PartialSuffix)
			if err := os.WriteFile(competingShared, []byte("competing-shared"), 0o644); err != nil {
				t.Fatal(err)
			}
			if err := os.WriteFile(competingUnique, []byte("competing-unique"), 0o644); err != nil {
				t.Fatal(err)
			}

			reconcileInterruptedUndoRuns()

			if fileExists(ownedPartial) {
				t.Fatalf("owned partial %s was not cleaned up", ownedPartial)
			}
			if markersAfter, _ := filepath.Glob(filepath.Join(undoDir, "active-*")); len(markersAfter) != 0 {
				t.Fatalf("active markers left after reconcile: %v", markersAfter)
			}
			if runsAfter := listUndoJournalFiles(t, stateDir); len(runsAfter) != 0 {
				t.Fatalf("non-undoable journals left after reconcile: %v", runsAfter)
			}
			for path, want := range map[string]string{
				dst:             "competing-dst",
				competingShared: "competing-shared",
				competingUnique: "competing-unique",
			} {
				got, rerr := os.ReadFile(path)
				if rerr != nil || string(got) != want {
					t.Fatalf("competing file %s: got=%q err=%v, want %q", path, got, rerr, want)
				}
			}
		})
	}
}

func TestReconcileActiveRun_FinishedNonUndoableStaleMarkerRemovesJournal(t *testing.T) {
	setupUndoTestEnv(t)
	if _, err := undoJournalDir(); err != nil {
		t.Fatal(err)
	}

	writeFinishedStale := func(undoable bool, storage string) (int64, string, string) {
		j, err := openUndoJournal(undoRunHeader{Operation: "copy", Summary: "stale", Undoable: undoable, Storage: storage})
		if err != nil {
			t.Fatal(err)
		}
		id, logPath, activePath := j.runID, j.logPath, j.activePath
		_ = j.writeLinesLocked([]undoJournalLine{{Kind: undoJournalFinish, FinishedAt: time.Now(), Status: "completed", AffectedFiles: 1}})
		_ = j.file.Close()
		j.file = nil
		if err := os.WriteFile(activePath, []byte("999999\n"), 0o600); err != nil {
			t.Fatal(err)
		}
		return id, logPath, activePath
	}

	_, permLog, permActive := writeFinishedStale(false, "none")
	_, undoLog, undoActive := writeFinishedStale(true, "in-place")

	reconcileInterruptedUndoRuns()

	if fileExists(permActive) || fileExists(permLog) {
		t.Fatalf("expected stale finished non-undoable marker and journal removed: active=%v log=%v", fileExists(permActive), fileExists(permLog))
	}
	if fileExists(undoActive) || !fileExists(undoLog) {
		t.Fatalf("expected stale finished undoable marker removed and journal kept: active=%v log=%v", fileExists(undoActive), fileExists(undoLog))
	}
}

func TestCopyManyPermanent_PreservesAnswerFieldsAndLeavesNoJournal(t *testing.T) {
	wd := manyIsolate(t)
	stateDir := filepath.Join(wd, "state")
	src, dst := filepath.Join(wd, "src"), filepath.Join(wd, "dst")
	var lines []string
	for i := range 5 {
		p := filepath.Join(src, fmt.Sprintf("f%d.txt", i))
		manyWrite(t, p, fmt.Sprintf("body %d", i))
		manyWrite(t, filepath.Join(dst, fmt.Sprintf("f%d.txt", i)), "old")
		lines = append(lines, p)
	}
	tree := filepath.Join(src, "tree")
	manyWrite(t, filepath.Join(tree, "in.txt"), "tree-body")

	for _, tc := range []struct {
		name  string
		items []string
	}{
		{"files-only", lines},
		{"files-and-folder", append([]string{tree}, lines...)},
	} {
		t.Run(tc.name, func(t *testing.T) {
			lst := filepath.Join(wd, tc.name+".lst")
			manyWrite(t, lst, strings.Join(tc.items, "\n"))
			ans, code := manyDispatch(t, "copy", "--items-from", lst, dst, "replace", "--permanent")
			if code != 0 {
				t.Fatalf("copy-many exit %d: %+v", code, ans)
			}
			numRunID, okNum := ans.Numbers["runId"].(float64)
			dataRunID, okData := ans.Data["runId"].(float64)
			if !okNum || !okData || numRunID <= 0 || numRunID != dataRunID {
				t.Fatalf("runId mismatch: numbers.runId=%v data.runId=%v", ans.Numbers["runId"], ans.Data["runId"])
			}
			if ans.Data["undoable"] != false || ans.Data["storage"] != "none" {
				t.Fatalf("unexpected undo flags: undoable=%v storage=%v", ans.Data["undoable"], ans.Data["storage"])
			}
			if ans.Undo == nil || ans.Undo.Available || ans.Undo.Storage != "none" || ans.Undo.RunID != 0 {
				t.Fatalf("unexpected undo field: %+v (want available=false storage=none runId=0)", ans.Undo)
			}
			if runs := listUndoJournalFiles(t, stateDir); len(runs) != 0 {
				t.Fatalf("permanent copy-many left journals: %v", runs)
			}
			_, uCode := manyDispatch(t, "undo", fmt.Sprint(int64(numRunID)))
			if uCode != 11 {
				t.Fatalf("undo %d: exit=%d, want 11", int64(numRunID), uCode)
			}
		})
	}
}

func TestCopyManyMixed_ParentListsOnlyUndoableChildren(t *testing.T) {
	runCase := func(t *testing.T, undoCount int) {
		t.Helper()
		work, _ := setupUndoTestEnv(t)
		stateDir := os.Getenv(statedir.EnvOverride)
		stop := collectUndoRunsWithSummaries()

		// One permanent non-undoable child.
		pj, err := openUndoJournal(undoRunHeader{Operation: "replace", Summary: "perm", Undoable: false, Storage: "none"})
		if err != nil {
			t.Fatal(err)
		}
		permID := pj.runID
		if err := pj.closeFinish("completed", 1, 5, 0); err != nil {
			t.Fatal(err)
		}

		// undoCount undoable children creating files.
		var created []string
		for i := range undoCount {
			dst := filepath.Join(work, fmt.Sprintf("u%d.txt", i))
			if err := os.WriteFile(dst, []byte("hello"), 0o644); err != nil {
				t.Fatal(err)
			}
			info, err := os.Lstat(dst)
			if err != nil {
				t.Fatal(err)
			}
			uj, err := openUndoJournal(undoRunHeader{Operation: "copy", Summary: "undoable", Undoable: true, Storage: "in-place"})
			if err != nil {
				t.Fatal(err)
			}
			_ = uj.recordEntry(undoJournalLine{
				Seq: 1, Op: undoOpCreate, Phase: undoPhaseDone,
				Src: dst, Dst: dst, Size: info.Size(), FileCount: 1,
				NewSize: info.Size(), NewMtime: formatUndoTime(info.ModTime()),
			})
			if err := uj.closeFinish("completed", 1, info.Size(), 0); err != nil {
				t.Fatal(err)
			}
			created = append(created, dst)
		}

		ids, summaries := stop()
		resetRunOutcome()
		finishCopyManyUndo("copy", work, ids, summaries, false, false)

		if fileExists(undoRunLogPath(filepath.Join(stateDir, "undo"), permID)) {
			t.Fatalf("non-undoable child journal %d still exists", permID)
		}
		runID, ok := currentRun.data["runId"].(int64)
		if !ok || runID <= 0 || runID == permID {
			t.Fatalf("unexpected mixed runId=%v (permID=%d)", currentRun.data["runId"], permID)
		}
		if currentRun.data["undoable"] != true {
			t.Fatalf("mixed copy should be undoable, got %v", currentRun.data["undoable"])
		}
		if undoCount > 1 {
			st, err := loadUndoRun(runID)
			if err != nil {
				t.Fatal(err)
			}
			if len(st.Entries) != undoCount {
				t.Fatalf("parent lists %d children, want %d (only undoable)", len(st.Entries), undoCount)
			}
			for _, e := range st.Entries {
				if e.ChildRunID == permID {
					t.Fatalf("parent must not list non-undoable child %d", permID)
				}
			}
		}
		uAns, uRaw, uCode := runJSONDispatch(t, "undo", fmt.Sprint(runID), "--json")
		if uCode != 0 || uAns.Status != "done" {
			t.Fatalf("undo mixed run %d failed: code=%d raw=%s", runID, uCode, uRaw)
		}
		for _, p := range created {
			if fileExists(p) {
				t.Fatalf("expected %s removed after undo", p)
			}
		}
	}
	t.Run("one-perm-one-undoable", func(t *testing.T) { runCase(t, 1) })
	t.Run("one-perm-two-undoable", func(t *testing.T) { runCase(t, 2) })
}

func TestBatchAndChain_MixedWithPermanentCopy(t *testing.T) {
	verifyMixed := func(t *testing.T, ans machineAnswer, raw string, code int, madeDir, stateDir string) {
		t.Helper()
		if code != 0 || ans.Undo == nil || !ans.Undo.Available {
			t.Fatalf("run failed: code=%d undo=%+v raw=%s", code, ans.Undo, raw)
		}
		if n := countStorageNoneJournals(t, listUndoJournalFiles(t, stateDir)); n != 0 {
			t.Fatalf("found %d storage=none journals after mixed run", n)
		}
		st, err := loadUndoRun(ans.Undo.RunID)
		if err != nil {
			t.Fatal(err)
		}
		for _, e := range st.Entries {
			if e.Op == undoOpChildRun {
				cst, cerr := loadUndoRun(e.ChildRunID)
				if cerr != nil || !cst.Header.Undoable {
					t.Fatalf("parent listed missing or non-undoable child %d: err=%v", e.ChildRunID, cerr)
				}
			}
		}
		if _, uRaw, uCode := runJSONDispatch(t, "undo", fmt.Sprint(ans.Undo.RunID), "--json"); uCode != 0 {
			t.Fatalf("undo failed: code=%d raw=%s", uCode, uRaw)
		}
		if fileExists(madeDir) {
			t.Fatalf("expected %s removed after undo", madeDir)
		}
	}

	t.Run("batch", func(t *testing.T) {
		work, _ := setupUndoTestEnv(t)
		stateDir := os.Getenv(statedir.EnvOverride)
		madeDir := filepath.Join(work, "batch-dir")
		src := filepath.Join(work, "src.txt")
		dst := filepath.Join(work, "dst.txt")
		_ = os.WriteFile(src, []byte("new"), 0o644)
		_ = os.WriteFile(dst, []byte("old"), 0o644)
		lst := filepath.Join(work, "mixed.lst")
		_ = os.WriteFile(lst, []byte(fmt.Sprintf("mkdir %q\r\ncopy %q %q replace --permanent\r\n", madeDir, src, dst)), 0o644)
		ans, raw, code := runJSONDispatch(t, "from", lst, "--json")
		verifyMixed(t, ans, raw, code, madeDir, stateDir)
	})

	t.Run("chain", func(t *testing.T) {
		work, _ := setupUndoTestEnv(t)
		stateDir := os.Getenv(statedir.EnvOverride)
		madeDir := filepath.Join(work, "chain-dir")
		src := filepath.Join(work, "src.txt")
		dst := filepath.Join(work, "dst.txt")
		_ = os.WriteFile(src, []byte("new"), 0o644)
		_ = os.WriteFile(dst, []byte("old"), 0o644)
		ans, raw, code := runJSONDispatch(t, "chain",
			"--step", fmt.Sprintf("mkdir %q", madeDir),
			"--step", fmt.Sprintf("copy %q %q replace --permanent", src, dst),
			"--json")
		verifyMixed(t, ans, raw, code, madeDir, stateDir)
	})
}

func TestSelectAndApplyPermanent_LeavesNoJournal(t *testing.T) {
	t.Run("select-copy-permanent", func(t *testing.T) {
		work, _ := setupUndoTestEnv(t)
		stateDir := os.Getenv(statedir.EnvOverride)
		src, dst := filepath.Join(work, "src"), filepath.Join(work, "dst")
		_ = os.MkdirAll(src, 0o755)
		_ = os.MkdirAll(dst, 0o755)
		_ = os.WriteFile(filepath.Join(src, "a.txt"), []byte("new"), 0o644)
		_ = os.WriteFile(filepath.Join(dst, "a.txt"), []byte("old"), 0o644)
		_, raw, code := runJSONDispatch(t, "select", src, "--then", "copy", dst, "--replace", "--permanent", "--yes", "--json")
		if code != 0 {
			t.Fatalf("select copy failed: code=%d raw=%s", code, raw)
		}
		if runs := listUndoJournalFiles(t, stateDir); len(runs) != 0 {
			t.Fatalf("select copy --permanent left journals: %v", runs)
		}
	})

	t.Run("select-move-permanent", func(t *testing.T) {
		work, _ := setupUndoTestEnv(t)
		stateDir := os.Getenv(statedir.EnvOverride)
		src, dst := filepath.Join(work, "src"), filepath.Join(work, "dst")
		_ = os.MkdirAll(src, 0o755)
		_ = os.MkdirAll(dst, 0o755)
		_ = os.WriteFile(filepath.Join(src, "a.txt"), []byte("new"), 0o644)
		_ = os.WriteFile(filepath.Join(dst, "a.txt"), []byte("old"), 0o644)
		_, raw, code := runJSONDispatch(t, "select", src, "--then", "move", dst, "--replace", "--permanent", "--yes", "--json")
		if code != 0 {
			t.Fatalf("select move failed: code=%d raw=%s", code, raw)
		}
		if runs := listUndoJournalFiles(t, stateDir); len(runs) != 0 {
			t.Fatalf("select move --permanent left journals: %v", runs)
		}
	})

	t.Run("apply-move-permanent", func(t *testing.T) {
		work, _ := setupUndoTestEnv(t)
		stateDir := os.Getenv(statedir.EnvOverride)
		src, dst := filepath.Join(work, "src.txt"), filepath.Join(work, "dst.txt")
		_ = os.WriteFile(src, []byte("move-new"), 0o644)
		_ = os.WriteFile(dst, []byte("move-old"), 0o644)
		plan := filepath.Join(work, "move.plan.json")
		_, pRaw, pCode := runJSONDispatch(t, "move", src, "to", dst, "--replace", "--dry-run", "--plan-out", plan, "--json")
		if pCode != 0 {
			t.Fatalf("move plan failed: code=%d raw=%s", pCode, pRaw)
		}
		_, aRaw, aCode := runJSONDispatch(t, "apply", plan, "--permanent", "--yes", "--json")
		if aCode != 0 {
			t.Fatalf("apply move --permanent failed: code=%d raw=%s", aCode, aRaw)
		}
		if runs := listUndoJournalFiles(t, stateDir); len(runs) != 0 {
			t.Fatalf("apply move --permanent left journals: %v", runs)
		}
	})
}

func TestUndoJournalFlush_RecordedInCallStatistics(t *testing.T) {
	work, _ := setupUndoTestEnv(t)
	statDir := t.TempDir()
	t.Setenv(callstat.EnvSwitch, "1")
	t.Setenv(callstat.EnvDir, statDir)
	target := filepath.Join(work, "stat.txt")
	if err := os.WriteFile(target, []byte("data"), 0o644); err != nil {
		t.Fatal(err)
	}

	callstat.Called = time.Now().Add(-20 * time.Millisecond)
	t.Cleanup(func() { callstat.Called = time.Time{} })
	callstat.Begin("filedo", "test", []string{"delete", target, "--yes", "--json"}, func(string) bool { return true })
	_, raw, code := runJSONDispatch(t, "delete", target, "--yes", "--json")
	callstat.Finish(code)
	if code != 0 {
		t.Fatalf("delete failed: code=%d raw=%s", code, raw)
	}

	files, _ := filepath.Glob(filepath.Join(statDir, "calls-*.jsonl"))
	if len(files) != 1 {
		t.Fatalf("expected 1 callstat file, got %v", files)
	}
	data, err := os.ReadFile(files[0])
	if err != nil {
		t.Fatal(err)
	}
	var line callstat.Line
	if err := json.Unmarshal(data, &line); err != nil {
		t.Fatalf("parse callstat line: %v (%s)", err, data)
	}
	st, ok := line.Stages["flush.journal"]
	if !ok || st.N != 2 {
		t.Fatalf("expected flush.journal stage with n=2, got ok=%v stage=%+v all=%+v", ok, st, line.Stages)
	}
}
