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

	"filedo/fsx"
	"filedo/statedir"
)

const testCurrentUserSID = "S-1-5-21-1000000000-2000000000-3000000000-1001"
const testOtherUserSID = "S-1-5-21-1000000000-2000000000-3000000000-1002"

type fakeElevatedTaskTrustStore struct {
	mu      sync.Mutex
	records map[string]string
	err     error
}

func newFakeElevatedTaskTrustStore() *fakeElevatedTaskTrustStore {
	return &fakeElevatedTaskTrustStore{records: make(map[string]string)}
}

func (f *fakeElevatedTaskTrustStore) Record(fp, meta string) error {
	f.mu.Lock()
	defer f.mu.Unlock()
	if f.err != nil {
		return f.err
	}
	f.records[fp] = meta
	return nil
}

func (f *fakeElevatedTaskTrustStore) Has(fp string) (bool, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	if f.err != nil {
		return false, f.err
	}
	_, ok := f.records[fp]
	return ok, nil
}

func (f *fakeElevatedTaskTrustStore) Consume(fp string) error {
	f.mu.Lock()
	defer f.mu.Unlock()
	if f.err != nil {
		return f.err
	}
	delete(f.records, fp)
	return nil
}

func (f *fakeElevatedTaskTrustStore) len() int {
	f.mu.Lock()
	defer f.mu.Unlock()
	return len(f.records)
}

type elevatedTestEnv struct {
	store         *fakeElevatedTaskTrustStore
	restoreCalls  int
	deleteCalls   int
	putCalls      int
	currentCalls  int
	currentXML    string
	currentExists bool
	readBackXML   string
}

func setupElevatedTaskTrustTest(t *testing.T, elevated bool) *elevatedTestEnv {
	t.Helper()
	t.Setenv(statedir.EnvOverride, filepath.Join(t.TempDir(), "state"))
	env := &elevatedTestEnv{store: newFakeElevatedTaskTrustStore()}

	prevElevated := undoProcessElevated
	prevSID := undoCurrentUserSID
	prevLookup := undoLookupAccountSID
	prevStore := elevatedTaskTrust
	prevDelete := taskDeleteFn
	prevRestore := taskRestoreFn
	prevPut := taskPutFn
	prevRead := taskReadFn
	prevCurrent := taskCurrentFn

	undoProcessElevated = func() bool { return elevated }
	undoCurrentUserSID = func() (string, error) { return testCurrentUserSID, nil }
	undoLookupAccountSID = func(name string) (string, error) {
		if strings.EqualFold(name, `DOMAIN\OtherAdmin`) {
			return testOtherUserSID, nil
		}
		return "", errors.New("account not found")
	}
	elevatedTaskTrust = env.store
	taskDeleteFn = func(rel string) error {
		env.deleteCalls++
		return nil
	}
	taskRestoreFn = func(rel, def string) error {
		env.restoreCalls++
		return nil
	}
	taskPutFn = func(rel, def string, flags int) error {
		env.putCalls++
		return nil
	}
	taskReadFn = func(rel string) (*taskDetails, error) {
		return &taskDetails{
			queryTask: queryTask{Path: `\` + rel, Name: filepath.Base(rel)},
			XML:       env.readBackXML,
		}, nil
	}
	taskCurrentFn = func(path string) (string, bool, error) {
		env.currentCalls++
		return env.currentXML, env.currentExists, nil
	}

	t.Cleanup(func() {
		undoProcessElevated = prevElevated
		undoCurrentUserSID = prevSID
		undoLookupAccountSID = prevLookup
		elevatedTaskTrust = prevStore
		taskDeleteFn = prevDelete
		taskRestoreFn = prevRestore
		taskPutFn = prevPut
		taskReadFn = prevRead
		taskCurrentFn = prevCurrent
	})
	return env
}

func makeTaskXML(userID, groupID, logonType, runLevel string) string {
	var p strings.Builder
	p.WriteString(`<Task><Principals><Principal id="Author">`)
	if userID != "" {
		p.WriteString(`<UserId>` + userID + `</UserId>`)
	}
	if groupID != "" {
		p.WriteString(`<GroupId>` + groupID + `</GroupId>`)
	}
	if logonType != "" {
		p.WriteString(`<LogonType>` + logonType + `</LogonType>`)
	}
	if runLevel != "" {
		p.WriteString(`<RunLevel>` + runLevel + `</RunLevel>`)
	}
	p.WriteString(`</Principal></Principals></Task>`)
	return p.String()
}

func TestElevatedUndo_RefusesForgedTaskEntriesWithoutSchedulerMutation(t *testing.T) {
	benignXML := makeTaskXML(testCurrentUserSID, "", "InteractiveToken", "LeastPrivilege")
	cases := []struct {
		name string
		path string
		xml  string
	}{
		{"highest-available", `\TestTask`, makeTaskXML(testCurrentUserSID, "", "InteractiveToken", "HighestAvailable")},
		{"system-account", `\TestTask`, makeTaskXML("S-1-5-18", "", "ServiceAccount", "HighestAvailable")},
		{"other-domain-admin", `\TestTask`, makeTaskXML(`DOMAIN\OtherAdmin`, "", "InteractiveToken", "LeastPrivilege")},
		{"group-principal", `\TestTask`, makeTaskXML("", "S-1-5-32-544", "Group", "LeastPrivilege")},
		{"s4u-logon", `\TestTask`, makeTaskXML(testCurrentUserSID, "", "S4U", "LeastPrivilege")},
		{"empty-userid", `\TestTask`, makeTaskXML("", "", "InteractiveToken", "LeastPrivilege")},
		{"malformed-xml", `\TestTask`, `<Task><Principals`},
		{"microsoft-folder", `\Microsoft\Windows\Evil`, benignXML},
	}

	for _, tc := range cases {
		t.Run("delete_task/"+tc.name, func(t *testing.T) {
			env := setupElevatedTaskTrustTest(t, true)
			status, reason := undoDeleteTaskEntry(42, &undoEntryState{
				Seq: 1, Op: undoOpDeleteTask, Phase: undoPhaseDone, Src: tc.path, TaskXML: tc.xml,
			})
			if status != "failed" || !strings.Contains(reason, "refused in elevated undo") {
				t.Fatalf("got (%q, %q), want refused failure", status, reason)
			}
			if env.restoreCalls != 0 {
				t.Fatalf("restoreCalls=%d, want 0", env.restoreCalls)
			}
		})

		t.Run("replace_task/"+tc.name, func(t *testing.T) {
			env := setupElevatedTaskTrustTest(t, true)
			env.currentExists = true
			env.currentXML = benignXML
			status, reason := undoRegisterTaskEntry(42, &undoEntryState{
				Seq: 1, Op: undoOpReplaceTask, Phase: undoPhaseDone, Src: tc.path, TaskXML: tc.xml, NewTaskXML: benignXML,
			})
			if status != "failed" || !strings.Contains(reason, "refused in elevated undo") {
				t.Fatalf("got (%q, %q), want refused failure", status, reason)
			}
			if env.currentCalls != 0 || env.putCalls != 0 {
				t.Fatalf("currentCalls=%d putCalls=%d, want 0/0", env.currentCalls, env.putCalls)
			}
		})

		t.Run("create_task/"+tc.name, func(t *testing.T) {
			env := setupElevatedTaskTrustTest(t, true)
			env.currentExists = true
			env.currentXML = tc.xml
			status, reason := undoRegisterTaskEntry(42, &undoEntryState{
				Seq: 1, Op: undoOpCreateTask, Phase: undoPhaseDone, Src: tc.path, TaskXML: tc.xml,
			})
			if status != "failed" || !strings.Contains(reason, "refused in elevated undo") {
				t.Fatalf("got (%q, %q), want refused failure", status, reason)
			}
			if env.currentCalls != 0 || env.deleteCalls != 0 {
				t.Fatalf("currentCalls=%d deleteCalls=%d, want 0/0", env.currentCalls, env.deleteCalls)
			}
		})

		t.Run("dry_run/"+tc.name, func(t *testing.T) {
			env := setupElevatedTaskTrustTest(t, true)
			st := &undoRunState{
				Header: undoRunHeader{RunID: 42, Operation: "task remove", Undoable: true},
				Entries: []*undoEntryState{
					{Seq: 1, Op: undoOpDeleteTask, Phase: undoPhaseDone, Src: tc.path, TaskXML: tc.xml},
				},
			}
			var planned, conflicts, lost int
			var plannedBytes int64
			previewUndoEntries(st, map[int64]bool{}, &planned, &conflicts, &lost, &plannedBytes)
			if conflicts != 1 || env.currentCalls != 0 {
				t.Fatalf("conflicts=%d currentCalls=%d, want 1/0", conflicts, env.currentCalls)
			}
		})
	}
}

func TestElevatedUndo_TaskProvenanceExactAndSingleUse(t *testing.T) {
	highXML := makeTaskXML(testCurrentUserSID, "", "InteractiveToken", "HighestAvailable")
	benignXML := makeTaskXML(testCurrentUserSID, "", "InteractiveToken", "LeastPrivilege")

	t.Run("remove_and_undo_single_use", func(t *testing.T) {
		env := setupElevatedTaskTrustTest(t, true)
		runID, err := removeTaskRecorded(&taskDetails{
			queryTask: queryTask{Path: `\AdminJob`, Name: "AdminJob"},
			XML:       highXML,
		}, "AdminJob")
		if err != nil {
			t.Fatalf("removeTaskRecorded: %v", err)
		}
		if env.deleteCalls != 1 || env.store.len() != 1 {
			t.Fatalf("deleteCalls=%d records=%d, want 1/1", env.deleteCalls, env.store.len())
		}

		// Tampering any bound field must fail with zero scheduler mutation.
		tampered := []*undoEntryState{
			{Seq: 1, Op: undoOpDeleteTask, Phase: undoPhaseDone, Src: `\AdminJob`, TaskXML: highXML + " "},
			{Seq: 1, Op: undoOpDeleteTask, Phase: undoPhaseDone, Src: `\OtherJob`, TaskXML: highXML},
			{Seq: 2, Op: undoOpDeleteTask, Phase: undoPhaseDone, Src: `\AdminJob`, TaskXML: highXML},
			{Seq: 1, Op: undoOpReplaceTask, Phase: undoPhaseDone, Src: `\AdminJob`, TaskXML: highXML, NewTaskXML: benignXML},
		}
		for i, te := range tampered {
			if te.Op == undoOpReplaceTask {
				if status, _ := undoRegisterTaskEntry(runID, te); status != "failed" {
					t.Fatalf("tampered[%d] status=%q, want failed", i, status)
				}
			} else {
				if status, _ := undoDeleteTaskEntry(runID, te); status != "failed" {
					t.Fatalf("tampered[%d] status=%q, want failed", i, status)
				}
			}
		}
		if status, _ := undoDeleteTaskEntry(runID+1, &undoEntryState{
			Seq: 1, Op: undoOpDeleteTask, Phase: undoPhaseDone, Src: `\AdminJob`, TaskXML: highXML,
		}); status != "failed" {
			t.Fatalf("tampered runID status=%q, want failed", status)
		}
		if env.restoreCalls != 0 || env.putCalls != 0 || env.store.len() != 1 {
			t.Fatalf("tampering mutated scheduler or consumed record: restore=%d put=%d records=%d",
				env.restoreCalls, env.putCalls, env.store.len())
		}

		// Genuine elevated undo succeeds once and consumes the record.
		st, err := loadUndoRun(runID)
		if err != nil {
			t.Fatal(err)
		}
		res := executeUndoRun(runID, st, map[int64]bool{})
		if res.restored != 1 || res.failed != 0 || env.restoreCalls != 1 || env.store.len() != 0 {
			t.Fatalf("res=%+v restore=%d records=%d", res, env.restoreCalls, env.store.len())
		}

		// Replaying the same entry (as if undo_entry/undo_done were stripped) is refused.
		status, reason := undoDeleteTaskEntry(runID, &undoEntryState{
			Seq: 1, Op: undoOpDeleteTask, Phase: undoPhaseDone, Src: `\AdminJob`, TaskXML: highXML,
		})
		if status != "failed" || !strings.Contains(reason, "refused in elevated undo") || env.restoreCalls != 1 {
			t.Fatalf("replay got (%q, %q) restore=%d", status, reason, env.restoreCalls)
		}
	})

	t.Run("replace_and_undo_exact_match", func(t *testing.T) {
		env := setupElevatedTaskTrustTest(t, true)
		env.readBackXML = benignXML
		_, runID, err := registerTaskRecorded("AdminJob", benignXML, &taskDetails{
			queryTask: queryTask{Path: `\AdminJob`, Name: "AdminJob"},
			XML:       highXML,
		})
		if err != nil {
			t.Fatalf("registerTaskRecorded: %v", err)
		}
		if env.putCalls != 1 || env.store.len() != 1 {
			t.Fatalf("putCalls=%d records=%d, want 1/1", env.putCalls, env.store.len())
		}

		// Tampering TaskXML, NewTaskXML, or Op must fail.
		if status, _ := undoRegisterTaskEntry(runID, &undoEntryState{
			Seq: 1, Op: undoOpReplaceTask, Phase: undoPhaseDone, Src: `\AdminJob`, TaskXML: highXML + " ", NewTaskXML: benignXML,
		}); status != "failed" {
			t.Fatalf("tampered TaskXML status=%q", status)
		}
		if status, _ := undoRegisterTaskEntry(runID, &undoEntryState{
			Seq: 1, Op: undoOpReplaceTask, Phase: undoPhaseDone, Src: `\AdminJob`, TaskXML: highXML, NewTaskXML: benignXML + " ",
		}); status != "failed" {
			t.Fatalf("tampered NewTaskXML status=%q", status)
		}
		if status, _ := undoDeleteTaskEntry(runID, &undoEntryState{
			Seq: 1, Op: undoOpDeleteTask, Phase: undoPhaseDone, Src: `\AdminJob`, TaskXML: highXML,
		}); status != "failed" {
			t.Fatalf("tampered Op status=%q", status)
		}
		if env.putCalls != 1 || env.restoreCalls != 0 {
			t.Fatalf("unexpected scheduler calls: put=%d restore=%d", env.putCalls, env.restoreCalls)
		}

		// Exact original undo succeeds and consumes the record.
		env.currentExists = true
		env.currentXML = benignXML
		st, err := loadUndoRun(runID)
		if err != nil {
			t.Fatal(err)
		}
		res := executeUndoRun(runID, st, map[int64]bool{})
		if res.restored != 1 || res.failed != 0 || env.putCalls != 2 || env.store.len() != 0 {
			t.Fatalf("res=%+v put=%d records=%d", res, env.putCalls, env.store.len())
		}
	})

	t.Run("current_user_least_privilege_allowed_without_hklm_record", func(t *testing.T) {
		env := setupElevatedTaskTrustTest(t, true)
		status, reason := undoDeleteTaskEntry(99, &undoEntryState{
			Seq: 1, Op: undoOpDeleteTask, Phase: undoPhaseDone, Src: `\UserTask`, TaskXML: benignXML,
		})
		if status != "restored" || reason != "" || env.restoreCalls != 1 {
			t.Fatalf("got (%q, %q) restore=%d", status, reason, env.restoreCalls)
		}
	})
}

func TestElevatedReconcile_ProtectsTargetsAndPartials(t *testing.T) {
	localAppData := filepath.Join(t.TempDir(), "localappdata")
	protectedDir := filepath.Join(localAppData, "FileDO")
	if err := os.MkdirAll(protectedDir, 0o755); err != nil {
		t.Fatal(err)
	}
	t.Setenv("LOCALAPPDATA", localAppData)
	work, _ := setupUndoTestEnv(t)

	prevElevated := undoProcessElevated
	undoProcessElevated = func() bool { return true }
	t.Cleanup(func() { undoProcessElevated = prevElevated })

	protectedFile := filepath.Join(protectedDir, "target.dat")
	protectedPartial := fsx.PartialName(protectedFile)
	otherProtectedPartial := filepath.Join(protectedDir, "other.dat.filedo-partial")
	benignDst := filepath.Join(work, "benign.dat")

	for p, body := range map[string]string{
		protectedFile:         "protected-content",
		protectedPartial:      "protected-partial-content",
		otherProtectedPartial: "other-protected-partial",
		benignDst:             "benign-content",
	} {
		if err := os.WriteFile(p, []byte(body), 0o644); err != nil {
			t.Fatal(err)
		}
	}

	dir, err := undoJournalDir()
	if err != nil {
		t.Fatal(err)
	}
	logPath := undoRunLogPath(dir, 1)
	lines := []undoJournalLine{
		{Kind: undoJournalHeader, RunID: 1, Operation: "copy", CreatedAt: time.Now(), Undoable: true, Storage: "in-place", PlannedFiles: 4},
		{Kind: undoJournalEntry, Seq: 1, Op: undoOpReplace, Phase: undoPhaseIntent, Dst: protectedFile},
		{Kind: undoJournalEntry, Seq: 2, Op: undoOpCreate, Phase: undoPhaseIntent, Dst: protectedFile},
		{Kind: undoJournalEntry, Seq: 3, Op: undoOpMoveCross, Phase: undoPhaseIntent, Src: filepath.Join(work, "src.dat"), Dst: protectedFile},
		{Kind: undoJournalEntry, Seq: 4, Op: undoOpCreate, Phase: undoPhaseIntent, Dst: benignDst, PartialPath: otherProtectedPartial},
	}
	var buf strings.Builder
	for _, l := range lines {
		b, merr := json.Marshal(l)
		if merr != nil {
			t.Fatal(merr)
		}
		buf.Write(b)
		buf.WriteByte('\n')
	}
	if err := os.WriteFile(logPath, []byte(buf.String()), 0o644); err != nil {
		t.Fatal(err)
	}
	// PID 0 is never reported alive by isWindowsProcessAlive.
	if err := os.WriteFile(undoActivePath(dir, 1), []byte("0\n"), 0o644); err != nil {
		t.Fatal(err)
	}

	reconcileInterruptedUndoRuns()

	for p, want := range map[string]string{
		protectedFile:         "protected-content",
		protectedPartial:      "protected-partial-content",
		otherProtectedPartial: "other-protected-partial",
		benignDst:             "benign-content",
	} {
		got, rerr := os.ReadFile(p)
		if rerr != nil {
			t.Fatalf("expected %s to remain intact: %v", p, rerr)
		}
		if string(got) != want {
			t.Fatalf("%s content=%q, want %q", p, got, want)
		}
	}

	st, err := loadUndoRun(1)
	if err != nil {
		t.Fatal(err)
	}
	for _, e := range st.Entries {
		if e.Phase != undoPhaseAborted {
			t.Errorf("seq %d phase=%q, want aborted", e.Seq, e.Phase)
		}
	}
}

func TestElevatedUndo_ProtectedPathsAndCompatAndUnelevated(t *testing.T) {
	localAppData := filepath.Join(t.TempDir(), "localappdata")
	protectedDir := filepath.Join(localAppData, "FileDO")
	if err := os.MkdirAll(protectedDir, 0o755); err != nil {
		t.Fatal(err)
	}
	t.Setenv("LOCALAPPDATA", localAppData)

	t.Run("forged_protected_and_bad_recycle_refused", func(t *testing.T) {
		work, _ := setupUndoTestEnv(t)
		prevElevated := undoProcessElevated
		undoProcessElevated = func() bool { return true }
		t.Cleanup(func() { undoProcessElevated = prevElevated })

		protectedFile := filepath.Join(protectedDir, "keep.txt")
		if err := os.WriteFile(protectedFile, []byte("keep"), 0o644); err != nil {
			t.Fatal(err)
		}
		badRecycle := filepath.Join(work, "not-dollar-r.txt")
		if err := os.WriteFile(badRecycle, []byte("payload"), 0o644); err != nil {
			t.Fatal(err)
		}
		sysFile := `C:\Windows\System32\cmd.exe`

		dir, err := undoJournalDir()
		if err != nil {
			t.Fatal(err)
		}
		writeRun := func(id int64, e undoJournalLine) *undoRunState {
			p := undoRunLogPath(dir, id)
			hdr, _ := json.Marshal(undoJournalLine{Kind: undoJournalHeader, RunID: id, Operation: "delete", CreatedAt: time.Now(), Undoable: true, Storage: "recycle-bin", PlannedFiles: 1})
			e.Kind = undoJournalEntry
			eb, _ := json.Marshal(e)
			fin, _ := json.Marshal(undoJournalLine{Kind: undoJournalFinish, FinishedAt: time.Now(), Status: "completed", AffectedFiles: 1})
			data := fmt.Sprintf("%s\n%s\n%s\n", hdr, eb, fin)
			if werr := os.WriteFile(p, []byte(data), 0o644); werr != nil {
				t.Fatal(werr)
			}
			st, lerr := loadUndoRun(id)
			if lerr != nil {
				t.Fatal(lerr)
			}
			return st
		}

		st1 := writeRun(10, undoJournalLine{Seq: 1, Op: undoOpDelete, Phase: undoPhaseDone, Src: protectedFile, RecycleData: filepath.Join(work, "$R000001.txt")})
		st2 := writeRun(11, undoJournalLine{Seq: 1, Op: undoOpCreate, Phase: undoPhaseDone, Dst: sysFile})
		st3 := writeRun(12, undoJournalLine{Seq: 1, Op: undoOpDelete, Phase: undoPhaseDone, Src: filepath.Join(work, "dst.txt"), RecycleData: badRecycle})

		for _, tc := range []struct {
			id int64
			st *undoRunState
		}{{10, st1}, {11, st2}, {12, st3}} {
			res := executeUndoRun(tc.id, tc.st, map[int64]bool{})
			if res.failed != 1 || res.restored != 0 {
				t.Fatalf("run %d res=%+v, want 1 failed / 0 restored", tc.id, res)
			}
		}
		if got, err := os.ReadFile(protectedFile); err != nil || string(got) != "keep" {
			t.Fatalf("protected file altered: %q %v", got, err)
		}
		if got, err := os.ReadFile(badRecycle); err != nil || string(got) != "payload" {
			t.Fatalf("bad recycle file altered: %q %v", got, err)
		}
	})

	t.Run("legitimate_elevated_delete_and_undo", func(t *testing.T) {
		work, _ := setupUndoTestEnv(t)
		prevElevated := undoProcessElevated
		undoProcessElevated = func() bool { return true }
		t.Cleanup(func() { undoProcessElevated = prevElevated })

		target := filepath.Join(work, "admin-file.txt")
		const content = "elevated-bytes"
		if err := os.WriteFile(target, []byte(content), 0o644); err != nil {
			t.Fatal(err)
		}

		delAns, delRaw, delCode := runJSONDispatch(t, "delete", target, "--yes", "--json")
		if delCode != 0 || delAns.Status != "done" {
			t.Fatalf("delete failed: code=%d raw=%s", delCode, delRaw)
		}
		runID := int64(delAns.Numbers["runId"].(float64))

		undoAns, undoRaw, undoCode := runJSONDispatch(t, "undo", fmt.Sprintf("%d", runID), "--json")
		if undoCode != 0 || undoAns.Status != "done" {
			t.Fatalf("undo failed: code=%d raw=%s", undoCode, undoRaw)
		}
		got, err := os.ReadFile(target)
		if err != nil || string(got) != content {
			t.Fatalf("restored=%q err=%v, want %q", got, err, content)
		}
	})

	t.Run("legacy_journal_elevated_undo", func(t *testing.T) {
		work, fb := setupUndoTestEnv(t)
		prevElevated := undoProcessElevated
		undoProcessElevated = func() bool { return true }
		t.Cleanup(func() { undoProcessElevated = prevElevated })

		orig := filepath.Join(work, "legacy.txt")
		const content = "legacy-bytes"
		dataPath := filepath.Join(fb.binDir, "$R123456.txt")
		infoPath := filepath.Join(fb.binDir, "$I123456.txt")
		if err := os.WriteFile(dataPath, []byte(content), 0o644); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(infoPath, []byte(orig), 0o644); err != nil {
			t.Fatal(err)
		}

		dir, err := undoJournalDir()
		if err != nil {
			t.Fatal(err)
		}
		rawJournal := fmt.Sprintf(
			`{"kind":"header","runId":7,"operation":"delete","createdAt":"2026-01-01T00:00:00Z","summary":"legacy","undoable":true,"storage":"recycle-bin","plannedFiles":1}`+"\n"+
				`{"kind":"entry","seq":1,"op":"delete","phase":"done","src":%q,"size":%d,"fileCount":1,"recycleInfo":%q,"recycleData":%q}`+"\n"+
				`{"kind":"finish","finishedAt":"2026-01-01T00:00:01Z","status":"completed","affectedFiles":1}`+"\n",
			orig, len(content), infoPath, dataPath,
		)
		if err := os.WriteFile(undoRunLogPath(dir, 7), []byte(rawJournal), 0o644); err != nil {
			t.Fatal(err)
		}

		undoAns, undoRaw, undoCode := runJSONDispatch(t, "undo", "7", "--json")
		if undoCode != 0 || undoAns.Status != "done" {
			t.Fatalf("legacy undo failed: code=%d raw=%s", undoCode, undoRaw)
		}
		got, err := os.ReadFile(orig)
		if err != nil || string(got) != content {
			t.Fatalf("legacy restored=%q err=%v, want %q", got, err, content)
		}
	})

	t.Run("unelevated_undo_and_reconcile_unchanged", func(t *testing.T) {
		work, _ := setupUndoTestEnv(t)
		prevElevated := undoProcessElevated
		undoProcessElevated = func() bool { return false }
		t.Cleanup(func() { undoProcessElevated = prevElevated })

		dst := filepath.Join(work, "partial-test.dat")
		partial := fsx.PartialName(dst)
		if err := os.WriteFile(partial, []byte("tmp"), 0o644); err != nil {
			t.Fatal(err)
		}
		e := &undoEntryState{Seq: 1, Op: undoOpCreate, Phase: undoPhaseIntent, Dst: dst}
		none := func(string) (recycleRecord, bool) { return recycleRecord{}, false }
		reconcileInterruptedEntry(none, func(undoJournalLine) {}, e)
		if e.Phase != undoPhaseAborted {
			t.Fatalf("phase=%q, want aborted", e.Phase)
		}
		if _, err := os.Lstat(partial); !errors.Is(err, os.ErrNotExist) {
			t.Fatalf("expected unelevated reconcile to remove non-protected partial, err=%v", err)
		}

		target := filepath.Join(work, "normal.txt")
		if err := os.WriteFile(target, []byte("plain"), 0o644); err != nil {
			t.Fatal(err)
		}
		delAns, delRaw, delCode := runJSONDispatch(t, "delete", target, "--yes", "--json")
		if delCode != 0 || delAns.Status != "done" {
			t.Fatalf("delete failed: code=%d raw=%s", delCode, delRaw)
		}
		runID := int64(delAns.Numbers["runId"].(float64))
		undoAns, undoRaw, undoCode := runJSONDispatch(t, "undo", fmt.Sprintf("%d", runID), "--json")
		if undoCode != 0 || undoAns.Status != "done" {
			t.Fatalf("undo failed: code=%d raw=%s", undoCode, undoRaw)
		}
	})
}
