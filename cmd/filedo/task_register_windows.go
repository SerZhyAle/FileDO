package main

// `filedo task register` (FILEDO-1499): one task for the current user, on the
// interactive logon with least privilege. It never takes a password and never
// asks for more rights; only --replace overwrites a task. The undo run
// (FILEDO-1501) keeps the XML the scheduler read back.

import (
	"encoding/xml"
	"errors"
	"fmt"
	"path/filepath"
	"regexp"
	"strings"
	"time"
	"unicode/utf8"

	"golang.org/x/sys/windows"
)

const taskRegisterUsage = "usage: filedo task register <name> (--daily <HH:mm> | --logon) [--start-in <folder>] [--replace] [--permanent] [--dry-run] [--json] -- <program> [args..]"

var taskTimeSpelling = regexp.MustCompile(`^([01][0-9]|2[0-3]):[0-5][0-9]$`)

type taskPlan struct {
	rel       string // path below the root folder
	replace   bool
	permanent bool
	daily     string // HH:mm; empty means at logon
	startIn   string
	program   string
	args      []string
}

// parseTaskRegister reads the words after `task register`.
func parseTaskRegister(words []string) (*taskPlan, error) {
	bad := func(format string, a ...any) error {
		return exitClassf(10, "%s; %s", fmt.Sprintf(format, a...), taskRegisterUsage)
	}
	sep := -1
	for i, w := range words {
		if w == "--" {
			sep = i
			break
		}
	}
	if sep < 0 {
		return nil, bad("the program goes after --")
	}
	head, tail := words[:sep], words[sep+1:]
	if len(tail) == 0 || strings.TrimSpace(tail[0]) == "" {
		return nil, bad("no program after --")
	}
	p := &taskPlan{program: tail[0], args: tail[1:]}
	name, logon := "", false
	for i := 0; i < len(head); i++ {
		w := head[i]
		if !strings.HasPrefix(w, "-") {
			if name != "" {
				return nil, bad("one task name is taken, not also %q", w)
			}
			name = w
			continue
		}
		key, val, hasEq := splitFlagToken(w)
		switch key {
		case "--replace", "--permanent", "--no-undo":
			if hasEq {
				return nil, bad("%s takes no value", key)
			}
			if key == "--replace" {
				p.replace = true
			} else {
				p.permanent = true
			}
		case "--logon":
			if hasEq || logon {
				return nil, bad("--logon is given once and takes no value")
			}
			logon = true
		case "--daily", "--start-in":
			v, err := consumeFlagValue(head, &i, key, val, hasEq)
			if err != nil {
				return nil, err
			}
			dst := &p.startIn
			if key == "--daily" {
				dst = &p.daily
				if !taskTimeSpelling.MatchString(v) {
					return nil, bad("%q is not a time of day", v)
				}
			}
			if *dst != "" || v == "" {
				return nil, bad("%s is given once, with a value", key)
			}
			*dst = v
		default:
			return nil, bad("unknown option %q", w)
		}
	}
	if name == "" {
		return nil, bad("no task name")
	}
	if (p.daily != "") == logon {
		return nil, bad("give exactly one of --daily and --logon")
	}
	rel, err := parseTaskName(name)
	if err != nil {
		return nil, err
	}
	parts := strings.Split(rel, `\`)
	for _, part := range parts {
		// Windows drops a trailing dot or space, which would name another folder.
		if strings.TrimRight(part, " .") != part {
			return nil, bad("a task or folder name cannot end with a dot or a space")
		}
	}
	if len(parts) > 1 && (strings.EqualFold(parts[0], "Microsoft") || strings.EqualFold(parts[0], "FileDO")) {
		return nil, bad(`tasks under \%s\ are not registered by this command`, parts[0])
	}
	p.rel = rel
	for _, v := range append([]string{p.startIn}, tail...) {
		if !utf8.ValidString(v) || strings.ContainsFunc(v, func(r rune) bool {
			return (r < ' ' && r != '\t' && r != '\r' && r != '\n') || r == 0xFFFE || r == 0xFFFF
		}) {
			return nil, bad("a value holds a character a task cannot store")
		}
	}
	if p.startIn != "" {
		abs, err := filepath.Abs(p.startIn)
		if err != nil {
			return nil, bad("--start-in %q is not a folder path", p.startIn)
		}
		p.startIn = abs
	}
	return p, nil
}

// arguments joins the program's arguments by the Windows quoting rules.
func (p *taskPlan) arguments() string {
	if len(p.args) == 0 {
		return ""
	}
	// ComposeCommandLine quotes its first word as a program name, so a
	// stand-in takes that place and is cut off again.
	return strings.TrimPrefix(windows.ComposeCommandLine(append([]string{"x"}, p.args...)), "x ")
}

func taskXMLEscape(s string) string {
	var b strings.Builder
	_ = xml.EscapeText(&b, []byte(s)) // a Builder never fails
	return b.String()
}

// xml is the registration XML; sid is the user the task runs as.
func (p *taskPlan) xml(sid string, now time.Time) string {
	esc := taskXMLEscape
	trigger := `    <LogonTrigger>
      <Enabled>true</Enabled>
      <UserId>` + esc(sid) + `</UserId>
    </LogonTrigger>`
	if p.daily != "" {
		trigger = `    <CalendarTrigger>
      <StartBoundary>` + now.Format("2006-01-02") + "T" + p.daily + `:00</StartBoundary>
      <Enabled>true</Enabled>
      <ScheduleByDay>
        <DaysInterval>1</DaysInterval>
      </ScheduleByDay>
    </CalendarTrigger>`
	}
	exec := "      <Command>" + esc(p.program) + "</Command>\n"
	if a := p.arguments(); a != "" {
		exec += "      <Arguments>" + esc(a) + "</Arguments>\n"
	}
	if p.startIn != "" {
		exec += "      <WorkingDirectory>" + esc(p.startIn) + "</WorkingDirectory>\n"
	}
	return `<Task version="1.2" xmlns="http://schemas.microsoft.com/windows/2004/02/mit/task">
  <Triggers>
` + trigger + `
  </Triggers>
  <Principals>
    <Principal id="Author">
      <UserId>` + esc(sid) + `</UserId>
      <LogonType>InteractiveToken</LogonType>
      <RunLevel>LeastPrivilege</RunLevel>
    </Principal>
  </Principals>
  <Settings>
    <MultipleInstancesPolicy>IgnoreNew</MultipleInstancesPolicy>
    <DisallowStartIfOnBatteries>false</DisallowStartIfOnBatteries>
    <StopIfGoingOnBatteries>false</StopIfGoingOnBatteries>
    <Enabled>true</Enabled>
  </Settings>
  <Actions Context="Author">
    <Exec>
` + exec + `    </Exec>
  </Actions>
</Task>`
}

// TASK_CREATION values of the Task Scheduler.
const (
	taskCreateOnly     = 2
	taskUpdateOnly     = 4
	taskCreateOrUpdate = 6
)

func taskExistsRefusal(rel string) error {
	return &jsonRefusalError{code: 10, reason: reasonConflict,
		err: fmt.Errorf(`register the task \%s: a task of that name exists already and was left as it is; --replace overwrites it`, rel)}
}

// putTask registers a definition; flags says whether a task may be there.
func putTask(rel, definition string, flags int) error {
	what := `register the task \` + rel
	return withRootTaskFolder(what, func(call func(string, ...any) error) error {
		err := call("RegisterTask", rel, definition, flags, nil, nil, taskPrincipalLogonType(definition))
		switch {
		case err == nil:
			return nil
		case taskOleCode(err) == 0x800700B7: // ERROR_ALREADY_EXISTS
			return taskExistsRefusal(rel)
		}
		return taskError(what, err)
	})
}

// currentTaskXML is the registration the scheduler holds now; present is false
// when there is no such task.
func currentTaskXML(path string) (definition string, present bool, err error) {
	t, err := readTask(strings.TrimPrefix(path, `\`))
	if err == nil {
		return t.XML, true, nil
	}
	var coded *exitClassError
	if errors.As(err, &coded) && coded.code == 11 {
		return "", false, nil
	}
	return "", false, err
}

// checkRegisterTaskUndo says how the undo of a registration ends without doing
// it; an empty status means the task still is what the run left.
func checkRegisterTaskUndo(e *undoEntryState) (string, string) {
	replaced := e.Op == undoOpReplaceTask
	if e.TaskXML == "" || replaced && e.NewTaskXML == "" {
		return "lost", "the undo journal holds no task definition"
	}
	current, present, err := currentTaskXML(e.Src)
	switch {
	case err != nil:
		return "failed", err.Error()
	case !present && !replaced:
		return "restored", ""
	case !present:
		return "conflict", "the task was removed after the run"
	case replaced && current == e.TaskXML:
		return "restored", ""
	}
	left := e.TaskXML
	if replaced {
		left = e.NewTaskXML
	}
	if current != left {
		return "conflict", "the task was changed after the run (kept untouched)"
	}
	return "", ""
}

// undoRegisterTaskEntry removes a registered task, or puts the replaced one back.
func undoRegisterTaskEntry(e *undoEntryState) (string, string) {
	if status, reason := checkRegisterTaskUndo(e); status != "" {
		return status, reason
	}
	rel := strings.TrimPrefix(e.Src, `\`)
	var err error
	if e.Op == undoOpReplaceTask {
		err = putTask(rel, e.TaskXML, taskUpdateOnly)
	} else {
		err = deleteTask(rel)
	}
	if err != nil {
		return "failed", err.Error()
	}
	return "restored", ""
}

// registerTaskRecorded journals the intent, registers, then records what the
// scheduler reads back. old is the task being replaced, nil for a new one.
func registerTaskRecorded(rel, definition string, old *taskDetails) (*taskDetails, int64, error) {
	path := `\` + rel
	j, err := openUndoJournal(undoRunHeader{
		Operation:    "task register",
		Summary:      path,
		Undoable:     true,
		Storage:      "in-place",
		PlannedFiles: 1,
	})
	if err != nil {
		return nil, 0, fmt.Errorf("cannot write undo journal, nothing changed: %w", err)
	}
	line := undoJournalLine{Seq: 1, Op: undoOpCreateTask, Phase: undoPhaseIntent, Src: path}
	flags := taskCreateOnly
	if old != nil {
		line.Op, line.TaskXML, flags = undoOpReplaceTask, old.XML, taskCreateOrUpdate
	}
	if err := j.recordEntry(line); err != nil {
		_ = j.closeFinish("failed", 0, 0, 0)
		return nil, 0, fmt.Errorf("cannot write undo journal, nothing changed: %w", err)
	}
	if err := putTask(rel, definition, flags); err != nil {
		line.Phase = undoPhaseAborted
		_ = j.recordEntry(line)
		_ = j.closeFinish("failed", 0, 0, 0)
		return nil, 0, err
	}
	t, readErr := readTask(rel)
	line.Phase = undoPhaseDone
	switch {
	case readErr != nil:
		readErr = fmt.Errorf("the task was registered but cannot be read back, so it cannot be undone: %w", readErr)
	case old != nil:
		line.NewTaskXML = t.XML
	default:
		line.TaskXML = t.XML
	}
	if err := errors.Join(j.recordEntry(line), j.closeFinish("completed", 1, 0, 0)); err != nil {
		return t, j.runID, errors.Join(readErr, fmt.Errorf("the task was registered, but the undo journal cannot be written: %w", err))
	}
	return t, j.runID, readErr
}

// registerTask runs `filedo task register ..`; words follow the subcommand.
func registerTask(words []string) error {
	p, err := parseTaskRegister(words)
	if err != nil {
		return err
	}
	user, err := windows.GetCurrentProcessToken().GetTokenUser()
	if err != nil {
		return fmt.Errorf("read the current user: %w", err)
	}
	definition := p.xml(user.User.Sid.String(), time.Now())
	path := `\` + p.rel

	// A plain preview does not ask the scheduler what is there.
	var old *taskDetails
	if p.replace || !isDryRun() {
		old, err = readTask(p.rel)
		var coded *exitClassError
		if err != nil && !(errors.As(err, &coded) && coded.code == 11) {
			return err
		}
	}
	keepsPassword := old != nil && taskKeepsPassword(old.XML)

	if isDryRun() {
		summary := "Dry run (task register): would register " + path + "; nothing was changed."
		if old != nil {
			summary = "Dry run (task register): would replace the existing task " + path + "; nothing was changed."
		}
		data := map[string]any{"dryRun": true, "path": path, "name": path[strings.LastIndex(path, `\`)+1:], "xml": definition}
		if p.replace {
			data["replaces"] = old != nil
		}
		runSetData(data)
		runSummary(summary)
		if !jsonOutputMode {
			fmt.Println(summary)
			fmt.Println(definition)
			if keepsPassword {
				fmt.Println("The existing task stores a password, so replacing it could not be undone: --permanent would be needed.")
			}
		}
		return nil
	}
	if old != nil && !p.replace {
		return taskExistsRefusal(p.rel)
	}
	if keepsPassword && !p.permanent {
		return undoPreflightRefusal("cannot be undone: the task stores a password, which Windows never gives back",
			"pass --permanent to replace it without undo")
	}
	if runStopRequested() {
		return errRunStopped
	}

	var t *taskDetails
	var runID int64
	storage := "none"
	if p.permanent {
		flags := taskCreateOnly
		if p.replace {
			flags = taskCreateOrUpdate
		}
		if err = putTask(p.rel, definition, flags); err == nil {
			if t, err = readTask(p.rel); err != nil {
				err = fmt.Errorf("the task was registered but cannot be read back: %w", err)
			}
		}
	} else {
		storage = "in-place"
		t, runID, err = registerTaskRecorded(p.rel, definition, old)
	}
	extra := map[string]any{"undoable": runID > 0, "storage": storage, "replaces": old != nil}
	if runID > 0 {
		extra["runId"] = runID
		runNumber("runId", runID)
		runUndo(true, storage, runID)
	}
	if err != nil {
		if runID > 0 {
			runSetData(extra)
		}
		return err
	}
	if p.permanent {
		runUndo(false, storage, 0)
	}
	t.answer(extra)
	if runID > 0 && !jsonOutputMode {
		fmt.Printf("To take it back: filedo undo %d\n", runID)
	}
	return nil
}
