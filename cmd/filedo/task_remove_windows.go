package main

// `filedo task remove` (FILEDO-1500): one task goes, its registration XML stays
// in the undo journal, and `filedo undo <run>` registers it again.

import (
	"encoding/xml"
	"errors"
	"fmt"
	"strings"

	"github.com/go-ole/go-ole/oleutil"
)

const taskRemoveUsage = "usage: filedo task remove <name> [--yes] [--dry-run] [--permanent] [--json]"

// TASK_LOGON_TYPE values of the Task Scheduler.
const (
	taskLogonNone                  = 0
	taskLogonPassword              = 1
	taskLogonS4U                   = 2
	taskLogonInteractiveToken      = 3
	taskLogonGroup                 = 4
	taskLogonServiceAccount        = 5
	taskLogonInteractiveOrPassword = 6
)

type taskRemovePlan struct {
	rel       string // path below the root folder
	yes       bool
	permanent bool
}

// parseTaskRemove reads the words after `task remove`.
func parseTaskRemove(words []string) (*taskRemovePlan, error) {
	bad := func(format string, a ...any) error {
		return exitClassf(10, "%s; %s", fmt.Sprintf(format, a...), taskRemoveUsage)
	}
	p := &taskRemovePlan{}
	name := ""
	for _, w := range words {
		switch strings.ToLower(w) {
		case "--yes", "-y", "--force", "/y":
			p.yes = true
			continue
		case "--permanent", "--no-undo":
			p.permanent = true
			continue
		}
		if strings.HasPrefix(w, "-") {
			return nil, bad("unknown option %q", w)
		}
		if name != "" {
			return nil, bad("one task name is taken, not also %q", w)
		}
		name = w
	}
	if name == "" {
		return nil, bad("no task name")
	}
	rel, err := parseTaskName(name)
	if err != nil {
		return nil, err
	}
	// Windows drops a trailing dot or space, which would name another folder.
	parts := strings.Split(rel, `\`)
	for _, part := range parts {
		if strings.TrimRight(part, " .") != part {
			return nil, bad("a task or folder name cannot end with a dot or a space")
		}
	}
	if len(parts) > 1 && (strings.EqualFold(parts[0], "Microsoft") || strings.EqualFold(parts[0], "FileDO")) {
		return nil, bad(`tasks under \%s\ are not removed by this command`, parts[0])
	}
	p.rel = rel
	return p, nil
}

// taskPrincipalLogonType is the logon type the registration XML asks for.
func taskPrincipalLogonType(definition string) int {
	var doc struct {
		Principal struct {
			LogonType string `xml:"LogonType"`
			UserID    string `xml:"UserId"`
			GroupID   string `xml:"GroupId"`
		} `xml:"Principals>Principal"`
	}
	// The XML is a Go string by now, whatever encoding it once declared.
	if err := xml.Unmarshal([]byte(trimXMLDeclaration(definition)), &doc); err != nil {
		return taskLogonNone
	}
	p := doc.Principal
	switch p.LogonType {
	case "Password":
		return taskLogonPassword
	case "S4U":
		return taskLogonS4U
	case "InteractiveToken":
		return taskLogonInteractiveToken
	case "InteractiveTokenOrPassword":
		return taskLogonInteractiveOrPassword
	}
	if p.GroupID != "" {
		return taskLogonGroup
	}
	switch strings.ToUpper(p.UserID) {
	case "S-1-5-18", "S-1-5-19", "S-1-5-20":
		return taskLogonServiceAccount
	}
	return taskLogonNone
}

// taskKeepsPassword says whether Windows holds a password for the task, which it
// never gives back.
func taskKeepsPassword(definition string) bool {
	t := taskPrincipalLogonType(definition)
	return t == taskLogonPassword || t == taskLogonInteractiveOrPassword
}

// withRootTaskFolder runs fn on the root folder of the Task Scheduler.
func withRootTaskFolder(what string, fn func(call func(method string, args ...any) error) error) error {
	scheduler, closeScheduler, err := connectScheduler()
	if err != nil {
		return err
	}
	defer closeScheduler()
	root, err := oleutil.CallMethod(scheduler, "GetFolder", `\`)
	if err != nil {
		return taskError(what, err)
	}
	defer root.Clear()
	return fn(func(method string, args ...any) error {
		v, err := oleutil.CallMethod(root.ToIDispatch(), method, args...)
		if err == nil {
			_ = v.Clear()
		}
		return err
	})
}

func deleteTask(rel string) error {
	what := `remove the task \` + rel
	return withRootTaskFolder(what, func(call func(string, ...any) error) error {
		if err := call("DeleteTask", rel, 0); err != nil {
			return taskError(what, err)
		}
		return nil
	})
}

var errTaskExists = errors.New("a task of that name exists already (kept untouched)")

// restoreTask registers a saved definition only when no task has that name.
func restoreTask(rel, definition string) error {
	what := `register the task \` + rel
	return withRootTaskFolder(what, func(call func(string, ...any) error) error {
		const taskCreate = 2
		err := call("RegisterTask", rel, definition, taskCreate, nil, nil, taskPrincipalLogonType(definition))
		switch {
		case err == nil:
			return nil
		case taskOleCode(err) == 0x800700B7: // ERROR_ALREADY_EXISTS
			return errTaskExists
		}
		return taskError(what, err)
	})
}

// taskPresence reports whether the task is there; err means it cannot be told.
func taskPresence(path string) (bool, error) {
	_, err := readTask(strings.TrimPrefix(path, `\`))
	if err == nil {
		return true, nil
	}
	var coded *exitClassError
	if errors.As(err, &coded) && coded.code == 11 {
		return false, nil
	}
	return false, err
}

var (
	taskDeleteFn  = deleteTask
	taskRestoreFn = restoreTask
)

// undoDeleteTaskEntry registers a removed task again.
func undoDeleteTaskEntry(runID int64, e *undoEntryState) (string, string) {
	if e.TaskXML == "" {
		return "lost", "the undo journal holds no task definition"
	}
	fp, reason := checkElevatedTaskUndoTrust(runID, e)
	if reason != "" {
		return "failed", reason
	}
	switch err := taskRestoreFn(strings.TrimPrefix(e.Src, `\`), e.TaskXML); {
	case err == nil:
		consumeElevatedTaskUndo(fp)
		return "restored", ""
	case errors.Is(err, errTaskExists):
		return "conflict", err.Error()
	default:
		return "failed", err.Error()
	}
}

// removeTaskRecorded journals the definition first, then removes the task.
func removeTaskRecorded(t *taskDetails, rel string) (int64, error) {
	j, err := openUndoJournal(undoRunHeader{
		Operation:    "task remove",
		Summary:      t.Path,
		Undoable:     true,
		Storage:      "in-place",
		PlannedFiles: 1,
	})
	if err != nil {
		return 0, fmt.Errorf("cannot write undo journal, nothing changed: %w", err)
	}
	line := undoJournalLine{Seq: 1, Op: undoOpDeleteTask, Phase: undoPhaseIntent, Src: t.Path, TaskXML: t.XML}
	if err := j.recordEntry(line); err != nil {
		_ = j.closeFinish("failed", 0, 0, 0)
		return 0, fmt.Errorf("cannot write undo journal, nothing changed: %w", err)
	}
	var trustFP string
	if undoProcessElevated() {
		fp, terr := recordElevatedTaskUndo(j.runID, 1, undoOpDeleteTask, t.Path, t.XML, "")
		if terr != nil {
			if needsTrust, _ := taskXMLRequiresElevatedTrust(t.Path, t.XML); needsTrust {
				line.Phase = undoPhaseAborted
				_ = j.recordEntry(line)
				_ = j.closeFinish("failed", 0, 0, 0)
				return 0, fmt.Errorf("cannot record elevated task undo origin, nothing changed: %w", terr)
			}
		} else {
			trustFP = fp
		}
	}
	if err := taskDeleteFn(rel); err != nil {
		consumeElevatedTaskUndo(trustFP)
		line.Phase = undoPhaseAborted
		_ = j.recordEntry(line)
		_ = j.closeFinish("failed", 0, 0, 0)
		return 0, err
	}
	line.Phase = undoPhaseDone
	if err := errors.Join(j.recordEntry(line), j.closeFinish("completed", 1, 0, 0)); err != nil {
		return j.runID, fmt.Errorf("the task was removed, but the undo journal cannot be written: %w", err)
	}
	return j.runID, nil
}

// removeTask runs `filedo task remove ..`; words follow the subcommand.
func removeTask(words []string) error {
	p, err := parseTaskRemove(words)
	if err != nil {
		return err
	}
	t, err := readTask(p.rel)
	if err != nil {
		return err
	}
	keepsPassword := taskKeepsPassword(t.XML)
	undoable := !p.permanent && !keepsPassword
	storage := "none"
	if undoable {
		storage = "in-place"
	}
	data := map[string]any{"path": t.Path, "name": t.Name, "undoable": undoable, "storage": storage}

	if isDryRun() {
		summary := "Dry run (task remove): would remove " + t.Path + "; nothing was changed."
		data["dryRun"], data["xml"], data["actions"], data["triggers"] = true, t.XML, t.Actions, t.Triggers
		runSetData(data)
		runSummary(summary)
		if !jsonOutputMode {
			fmt.Println(summary)
			for _, line := range t.lines() {
				fmt.Println(line)
			}
			if keepsPassword {
				fmt.Println("The task stores a password, so it could not be undone: --permanent would be needed.")
			}
		}
		return nil
	}
	if keepsPassword && !p.permanent {
		return undoPreflightRefusal("cannot be undone: the task stores a password, which Windows never gives back",
			"pass --permanent to remove it without undo")
	}
	if err := confirmUndoableOp("removing a scheduled task", "Remove the scheduled task "+t.Path+"?", p.yes); err != nil {
		return err
	}
	if runStopRequested() {
		return errRunStopped
	}

	var runID int64
	if undoable {
		runID, err = removeTaskRecorded(t, p.rel)
	} else {
		err = deleteTask(p.rel)
	}
	if runID > 0 {
		data["runId"] = runID
		runNumber("runId", runID)
		runUndo(true, storage, runID)
	}
	if err != nil {
		if runID > 0 {
			runSetData(data)
		}
		return err
	}
	if !undoable {
		runUndo(false, storage, 0)
	}
	runSetData(data)
	summary := "Removed the scheduled task " + t.Path
	runSummary(summary)
	if !jsonOutputMode {
		fmt.Println(summary)
		if runID > 0 {
			fmt.Printf("To bring it back: filedo undo %d\n", runID)
		}
	}
	return nil
}
