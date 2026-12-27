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
	"strconv"
	"strings"
	"time"
	"unicode/utf8"

	"golang.org/x/sys/windows"
)

const taskRegisterUsage = "usage: filedo task register <name> (--daily <HH:mm> [--days <day>[,<day>..]] | --logon) [--start-in <folder>] [--start-when-available] [--time-limit <dur>] [--priority <0-10>] [--description <text>] [--run-level <limited|highest>] [--run-only-if-idle] [--idle-duration <dur>] [--idle-wait <dur>] [--stop-on-idle-end | --no-stop-on-idle-end] [--restart-on-idle | --no-restart-on-idle] [--replace] [--permanent] [--dry-run] [--json] -- <program> [args..]"

const (
	taskRunLevelLimited = "LeastPrivilege"
	taskRunLevelHighest = "HighestAvailable"
)

var taskTimeSpelling = newLazyRegexp(`^([01][0-9]|2[0-3]):[0-5][0-9]$`)

// taskWeekdays is in the order of the scheduler's bits, Sunday first.
var taskWeekdays = [7]string{"Sunday", "Monday", "Tuesday", "Wednesday", "Thursday", "Friday", "Saturday"}

// taskWeekdayNames lists the days of a bit mask in lower case.
func taskWeekdayNames(mask int) []string {
	var names []string
	for i, day := range taskWeekdays {
		if mask&(1<<i) != 0 {
			names = append(names, strings.ToLower(day))
		}
	}
	return names
}

// parseTaskWeekdays reads a comma list of day names, full or three letters.
func parseTaskWeekdays(list string) (int, bool) {
	mask := 0
	for _, word := range strings.Split(list, ",") {
		bit := 0
		for i, day := range taskWeekdays {
			if w := strings.TrimSpace(word); strings.EqualFold(w, day) || strings.EqualFold(w, day[:3]) {
				bit = 1 << i
			}
		}
		if bit == 0 || mask&bit != 0 {
			return 0, false
		}
		mask |= bit
	}
	return mask, true
}

type taskPlan struct {
	rel                string // path below the root folder
	replace            bool
	permanent          bool
	daily              string // HH:mm; empty means at logon
	days               int    // weekly days of --daily as the scheduler's bits, Sunday = 1; 0 means every day
	startIn            string
	startWhenAvailable bool
	hasTimeLimit       bool
	timeLimit          time.Duration
	hasPriority        bool
	priority           int
	hasDescription     bool
	description        string
	runLevel           string // LeastPrivilege (default) or HighestAvailable
	runOnlyIfIdle      bool
	hasIdleDuration    bool
	idleDuration       time.Duration
	hasIdleWait        bool
	idleWait           time.Duration
	stopOnIdleEnd      *bool // nil leaves the scheduler default
	restartOnIdle      *bool // nil leaves the scheduler default
	program            string
	args               []string
}

// formatTaskDuration formats a non-negative duration as Windows Task Scheduler
// xs:duration (PT0S or P<d>DT<h>H<m>M<s>S). Shared with child idle options.
func formatTaskDuration(d time.Duration) string {
	if d <= 0 {
		return "PT0S"
	}
	totalSec := int64(d / time.Second)
	if totalSec <= 0 {
		return "PT0S"
	}
	days := totalSec / 86400
	rem := totalSec % 86400
	hours := rem / 3600
	rem %= 3600
	mins := rem / 60
	secs := rem % 60
	var b strings.Builder
	b.WriteByte('P')
	if days > 0 {
		fmt.Fprintf(&b, "%dD", days)
	}
	if hours > 0 || mins > 0 || secs > 0 {
		b.WriteByte('T')
		if hours > 0 {
			fmt.Fprintf(&b, "%dH", hours)
		}
		if mins > 0 {
			fmt.Fprintf(&b, "%dM", mins)
		}
		if secs > 0 {
			fmt.Fprintf(&b, "%dS", secs)
		}
	}
	return b.String()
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
	p := &taskPlan{runLevel: taskRunLevelLimited, program: tail[0], args: tail[1:]}
	name, logon, hasRunLevel := "", false, false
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
		case "--start-when-available":
			if hasEq || p.startWhenAvailable {
				return nil, bad("--start-when-available is given once and takes no value")
			}
			p.startWhenAvailable = true
		case "--time-limit":
			v, err := consumeFlagValue(head, &i, key, val, hasEq)
			if err != nil {
				return nil, err
			}
			if p.hasTimeLimit || v == "" {
				return nil, bad("--time-limit is given once, with a value")
			}
			if strings.HasPrefix(v, "-") {
				return nil, bad("--time-limit %q cannot be negative", v)
			}
			d, err := time.ParseDuration(v)
			if err != nil || d < 0 || d%time.Second != 0 {
				return nil, bad("--time-limit %q is not a duration in whole seconds (e.g. 30m, 1h, 1h30m, or 0)", v)
			}
			p.hasTimeLimit, p.timeLimit = true, d
		case "--priority":
			v, err := consumeFlagValue(head, &i, key, val, hasEq)
			if err != nil {
				return nil, err
			}
			if p.hasPriority || v == "" {
				return nil, bad("--priority is given once, with a value")
			}
			if strings.HasPrefix(v, "+") {
				return nil, bad("--priority %q must be an integer from 0 to 10", v)
			}
			n, err := strconv.Atoi(v)
			if err != nil || n < 0 || n > 10 {
				return nil, bad("--priority %q must be an integer from 0 to 10", v)
			}
			p.hasPriority, p.priority = true, n
		case "--description":
			v, err := consumeFlagValue(head, &i, key, val, hasEq)
			if err != nil {
				return nil, err
			}
			if p.hasDescription || v == "" {
				return nil, bad("--description is given once, with a value")
			}
			p.hasDescription, p.description = true, v
		case "--run-level":
			v, err := consumeFlagValue(head, &i, key, val, hasEq)
			if err != nil {
				return nil, err
			}
			if hasRunLevel || v == "" {
				return nil, bad("--run-level is given once, with a value")
			}
			switch strings.ToLower(v) {
			case "limited":
				p.runLevel = taskRunLevelLimited
			case "highest":
				p.runLevel = taskRunLevelHighest
			default:
				return nil, bad("--run-level %q must be limited or highest", v)
			}
			hasRunLevel = true
		case "--run-only-if-idle":
			if hasEq || p.runOnlyIfIdle {
				return nil, bad("--run-only-if-idle is given once and takes no value")
			}
			p.runOnlyIfIdle = true
		case "--idle-duration", "--idle-wait":
			v, err := consumeFlagValue(head, &i, key, val, hasEq)
			if err != nil {
				return nil, err
			}
			has, dst, floor := &p.hasIdleWait, &p.idleWait, time.Duration(0)
			if key == "--idle-duration" {
				has, dst, floor = &p.hasIdleDuration, &p.idleDuration, time.Second
			}
			if *has || v == "" {
				return nil, bad("%s is given once, with a value", key)
			}
			d, err := time.ParseDuration(v)
			if err != nil || strings.HasPrefix(v, "-") || d < floor || d%time.Second != 0 {
				if floor > 0 {
					return nil, bad("%s %q is not a positive duration in whole seconds (e.g. 10m, 1h)", key, v)
				}
				return nil, bad("%s %q is not a duration in whole seconds (e.g. 23h, or 0)", key, v)
			}
			*has, *dst = true, d
		case "--stop-on-idle-end", "--no-stop-on-idle-end", "--restart-on-idle", "--no-restart-on-idle":
			if hasEq {
				return nil, bad("%s takes no value", key)
			}
			dst, pair := &p.stopOnIdleEnd, "--stop-on-idle-end and --no-stop-on-idle-end"
			if strings.HasSuffix(key, "restart-on-idle") {
				dst, pair = &p.restartOnIdle, "--restart-on-idle and --no-restart-on-idle"
			}
			if *dst != nil {
				return nil, bad("%s: give only one of them, once", pair)
			}
			on := !strings.HasPrefix(key, "--no-")
			*dst = &on
		case "--days":
			v, err := consumeFlagValue(head, &i, key, val, hasEq)
			if err != nil {
				return nil, err
			}
			if p.days != 0 || v == "" {
				return nil, bad("--days is given once, with a value")
			}
			mask, ok := parseTaskWeekdays(v)
			if !ok {
				return nil, bad("--days %q is not a list of different weekdays (e.g. sunday or mon,thu)", v)
			}
			p.days = mask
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
	if p.days != 0 && p.daily == "" {
		return nil, bad("--days goes with --daily")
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
	for _, v := range append([]string{p.startIn, p.description}, tail...) {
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

// idleSettingsXML is the IdleSettings block, empty when no idle option was given.
func (p *taskPlan) idleSettingsXML() string {
	var b strings.Builder
	if p.hasIdleDuration {
		b.WriteString("      <Duration>" + formatTaskDuration(p.idleDuration) + "</Duration>\n")
	}
	if p.hasIdleWait {
		b.WriteString("      <WaitTimeout>" + formatTaskDuration(p.idleWait) + "</WaitTimeout>\n")
	}
	if p.stopOnIdleEnd != nil {
		fmt.Fprintf(&b, "      <StopOnIdleEnd>%t</StopOnIdleEnd>\n", *p.stopOnIdleEnd)
	}
	if p.restartOnIdle != nil {
		fmt.Fprintf(&b, "      <RestartOnIdle>%t</RestartOnIdle>\n", *p.restartOnIdle)
	}
	if b.Len() == 0 {
		return ""
	}
	return "    <IdleSettings>\n" + b.String() + "    </IdleSettings>\n"
}

// xml is the registration XML; sid is the user the task runs as.
func (p *taskPlan) xml(sid string, now time.Time) string {
	esc := taskXMLEscape
	trigger := `    <LogonTrigger>
      <Enabled>true</Enabled>
      <UserId>` + esc(sid) + `</UserId>
    </LogonTrigger>`
	if p.daily != "" {
		schedule := `      <ScheduleByDay>
        <DaysInterval>1</DaysInterval>
      </ScheduleByDay>`
		if p.days != 0 {
			schedule = "      <ScheduleByWeek>\n        <WeeksInterval>1</WeeksInterval>\n        <DaysOfWeek>\n"
			for i, day := range taskWeekdays {
				if p.days&(1<<i) != 0 {
					schedule += "          <" + day + " />\n"
				}
			}
			schedule += "        </DaysOfWeek>\n      </ScheduleByWeek>"
		}
		trigger = `    <CalendarTrigger>
      <StartBoundary>` + now.Format("2006-01-02") + "T" + p.daily + `:00</StartBoundary>
      <Enabled>true</Enabled>
` + schedule + `
    </CalendarTrigger>`
	}
	exec := "      <Command>" + esc(p.program) + "</Command>\n"
	if a := p.arguments(); a != "" {
		exec += "      <Arguments>" + esc(a) + "</Arguments>\n"
	}
	if p.startIn != "" {
		exec += "      <WorkingDirectory>" + esc(p.startIn) + "</WorkingDirectory>\n"
	}
	regInfo := ""
	if p.description != "" {
		regInfo = "  <RegistrationInfo><Description>" + esc(p.description) + "</Description></RegistrationInfo>\n"
	}
	runLevel := p.runLevel
	if runLevel == "" {
		runLevel = taskRunLevelLimited
	}
	var settings strings.Builder
	settings.WriteString("    <MultipleInstancesPolicy>IgnoreNew</MultipleInstancesPolicy>\n")
	settings.WriteString("    <DisallowStartIfOnBatteries>false</DisallowStartIfOnBatteries>\n")
	settings.WriteString("    <StopIfGoingOnBatteries>false</StopIfGoingOnBatteries>\n")
	if p.startWhenAvailable {
		settings.WriteString("    <StartWhenAvailable>true</StartWhenAvailable>\n")
	}
	settings.WriteString("    <Enabled>true</Enabled>\n")
	if p.hasTimeLimit {
		settings.WriteString("    <ExecutionTimeLimit>" + formatTaskDuration(p.timeLimit) + "</ExecutionTimeLimit>\n")
	}
	if p.hasPriority {
		fmt.Fprintf(&settings, "    <Priority>%d</Priority>\n", p.priority)
	}
	if p.runOnlyIfIdle {
		settings.WriteString("    <RunOnlyIfIdle>true</RunOnlyIfIdle>\n")
	}
	settings.WriteString(p.idleSettingsXML())
	return `<Task version="1.2" xmlns="http://schemas.microsoft.com/windows/2004/02/mit/task">
` + regInfo + `  <Triggers>
` + trigger + `
  </Triggers>
  <Principals>
    <Principal id="Author">
      <UserId>` + esc(sid) + `</UserId>
      <LogonType>InteractiveToken</LogonType>
      <RunLevel>` + runLevel + `</RunLevel>
    </Principal>
  </Principals>
  <Settings>
` + settings.String() + `  </Settings>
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

var (
	taskPutFn     = putTask
	taskReadFn    = readTask
	taskCurrentFn = currentTaskXML
)

// checkRegisterTaskUndo says how the undo of a registration ends without doing
// it; an empty status means the task still is what the run left.
func checkRegisterTaskUndo(e *undoEntryState) (string, string) {
	replaced := e.Op == undoOpReplaceTask
	if e.TaskXML == "" || replaced && e.NewTaskXML == "" {
		return "lost", "the undo journal holds no task definition"
	}
	current, present, err := taskCurrentFn(e.Src)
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
func undoRegisterTaskEntry(runID int64, e *undoEntryState) (string, string) {
	if e.TaskXML == "" || (e.Op == undoOpReplaceTask && e.NewTaskXML == "") {
		return "lost", "the undo journal holds no task definition"
	}
	fp, reason := checkElevatedTaskUndoTrust(runID, e)
	if reason != "" {
		return "failed", reason
	}
	if status, reason := checkRegisterTaskUndo(e); status != "" {
		return status, reason
	}
	rel := strings.TrimPrefix(e.Src, `\`)
	var err error
	if e.Op == undoOpReplaceTask {
		err = taskPutFn(rel, e.TaskXML, taskUpdateOnly)
	} else {
		err = taskDeleteFn(rel)
	}
	if err != nil {
		return "failed", err.Error()
	}
	consumeElevatedTaskUndo(fp)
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
	if err := taskPutFn(rel, definition, flags); err != nil {
		line.Phase = undoPhaseAborted
		_ = j.recordEntry(line)
		_ = j.closeFinish("failed", 0, 0, 0)
		return nil, 0, err
	}
	t, readErr := taskReadFn(rel)
	line.Phase = undoPhaseDone
	switch {
	case readErr != nil:
		readErr = fmt.Errorf("the task was registered but cannot be read back, so it cannot be undone: %w", readErr)
	case old != nil:
		line.NewTaskXML = t.XML
	default:
		line.TaskXML = t.XML
	}
	if readErr == nil && undoProcessElevated() {
		_, _ = recordElevatedTaskUndo(j.runID, 1, line.Op, path, line.TaskXML, line.NewTaskXML)
	}
	if err := errors.Join(j.recordEntry(line), j.closeFinish("completed", 1, 0, 0)); err != nil {
		return t, j.runID, errors.Join(readErr, fmt.Errorf("the task was registered, but the undo journal cannot be written: %w", err))
	}
	return t, j.runID, readErr
}

// checkTaskRegisterElevation refuses --run-level highest outside --dry-run
// unless the caller is already elevated; it never self-elevates.
func checkTaskRegisterElevation(p *taskPlan) error {
	if !isDryRun() && p.runLevel == taskRunLevelHighest && !undoProcessElevated() {
		return &jsonRefusalError{
			code:   12,
			reason: reasonPermission,
			err:    fmt.Errorf("register the task \\%s with --run-level highest: access denied; run from an elevated (administrator) console", p.rel),
		}
	}
	return nil
}

// registerTask runs `filedo task register ..`; words follow the subcommand.
func registerTask(words []string) error {
	p, err := parseTaskRegister(words)
	if err != nil {
		return err
	}
	if err := checkTaskRegisterElevation(p); err != nil {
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
