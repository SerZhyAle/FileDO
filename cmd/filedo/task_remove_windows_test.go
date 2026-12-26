package main

import (
	"path/filepath"
	"testing"

	"filedo/statedir"
)

// A delete_task line keeps the registration XML through the journal (FILEDO-1500).
func TestUndoJournalDeleteTaskLine(t *testing.T) {
	t.Setenv(statedir.EnvOverride, t.TempDir())
	const xml = `<Task><Principals><Principal><UserId>S-1-5-21-1</UserId><LogonType>InteractiveToken</LogonType></Principal></Principals></Task>`
	j, err := openUndoJournal(undoRunHeader{Operation: "task remove", Summary: `\probe`, Undoable: true, Storage: "in-place"})
	if err != nil {
		t.Fatal(err)
	}
	line := undoJournalLine{Seq: 1, Op: undoOpDeleteTask, Phase: undoPhaseIntent, Src: `\probe`, TaskXML: xml}
	if err := j.recordEntry(line); err != nil {
		t.Fatal(err)
	}
	line.Phase, line.TaskXML = undoPhaseDone, ""
	if err := j.recordEntry(line); err != nil {
		t.Fatal(err)
	}
	if err := j.closeFinish("completed", 1, 0, 0); err != nil {
		t.Fatal(err)
	}
	st, err := loadUndoRunFromPath(undoRunLogPath(filepath.Dir(j.logPath), j.runID))
	if err != nil {
		t.Fatal(err)
	}
	if len(st.Entries) != 1 {
		t.Fatalf("entries: %d", len(st.Entries))
	}
	e := st.Entries[0]
	if e.Op != undoOpDeleteTask || e.Phase != undoPhaseDone || e.Src != `\probe` || e.TaskXML != xml {
		t.Errorf("entry read back as %+v", e)
	}
	if !isEntryRecoverable(e) {
		t.Error("a saved task definition is recoverable")
	}
	if got := taskPrincipalLogonType(e.TaskXML); got != taskLogonInteractiveToken || taskKeepsPassword(e.TaskXML) {
		t.Errorf("logon type %d", got)
	}
}

func TestParseTaskRemove(t *testing.T) {
	p, err := parseTaskRemove([]string{`\Folder\Name`, "--yes", "--permanent"})
	if err != nil || p.rel != `Folder\Name` || !p.yes || !p.permanent {
		t.Fatalf("%+v %v", p, err)
	}
	for _, bad := range [][]string{nil, {`\Microsoft\x`}, {`\FileDO\x`}, {`\Microsoft.\x`}, {"a", "b"}, {"a", "--nope"}} {
		if _, err := parseTaskRemove(bad); err == nil {
			t.Errorf("%q was accepted", bad)
		}
	}
}
