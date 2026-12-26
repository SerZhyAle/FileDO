package main

import (
	"path/filepath"
	"testing"

	"filedo/statedir"
)

// create_task and replace_task lines keep their XML through the journal (FILEDO-1501).
func TestUndoJournalRegisterTaskLines(t *testing.T) {
	t.Setenv(statedir.EnvOverride, t.TempDir())
	j, err := openUndoJournal(undoRunHeader{Operation: "task register", Summary: `\probe`, Undoable: true, Storage: "in-place"})
	if err != nil {
		t.Fatal(err)
	}
	for _, line := range []undoJournalLine{
		{Seq: 1, Op: undoOpCreateTask, Phase: undoPhaseIntent, Src: `\probe`},
		{Seq: 1, Op: undoOpCreateTask, Phase: undoPhaseDone, Src: `\probe`, TaskXML: "<Task>a</Task>"},
		{Seq: 2, Op: undoOpReplaceTask, Phase: undoPhaseIntent, Src: `\probe`, TaskXML: "<Task>a</Task>"},
		{Seq: 2, Op: undoOpReplaceTask, Phase: undoPhaseDone, Src: `\probe`, NewTaskXML: "<Task>b</Task>"},
	} {
		if err := j.recordEntry(line); err != nil {
			t.Fatal(err)
		}
	}
	if err := j.closeFinish("completed", 2, 0, 0); err != nil {
		t.Fatal(err)
	}
	st, err := loadUndoRunFromPath(undoRunLogPath(filepath.Dir(j.logPath), j.runID))
	if err != nil {
		t.Fatal(err)
	}
	if len(st.Entries) != 2 {
		t.Fatalf("entries: %d", len(st.Entries))
	}
	made, replaced := st.Entries[0], st.Entries[1]
	if made.Op != undoOpCreateTask || made.Phase != undoPhaseDone || made.TaskXML != "<Task>a</Task>" {
		t.Errorf("create entry read back as %+v", made)
	}
	if replaced.Op != undoOpReplaceTask || replaced.TaskXML != "<Task>a</Task>" || replaced.NewTaskXML != "<Task>b</Task>" {
		t.Errorf("replace entry read back as %+v", replaced)
	}
	if !isEntryRecoverable(made) || !isEntryRecoverable(replaced) {
		t.Error("saved definitions are recoverable")
	}
}

func TestParseTaskRegisterReplace(t *testing.T) {
	p, err := parseTaskRegister([]string{"n", "--logon", "--replace", "--permanent", "--", "cmd.exe", "--replace"})
	if err != nil || !p.replace || !p.permanent || len(p.args) != 1 {
		t.Fatalf("%+v %v", p, err)
	}
	if _, err := parseTaskRegister([]string{"n", "--logon", "--replace=1", "--", "cmd.exe"}); err == nil {
		t.Error("--replace with a value was accepted")
	}
}
