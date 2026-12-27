package main

import (
	"errors"
	"fmt"
	"maps"
	"runtime"
	"slices"
	"strings"

	ole "github.com/go-ole/go-ole"
	"github.com/go-ole/go-ole/oleutil"
)

const taskUsage = "usage: filedo task show <name> [--json] | filedo task register <name> .. | filedo task remove <name>"

// taskClaims reports whether a command line belongs to the `task` verb. The
// word is a verb only before its own subcommands, so a folder or a file named
// task stays the target it always was (`filedo task info`).
func taskClaims(args []string) bool {
	if len(args) < 2 || !strings.EqualFold(args[0], "task") {
		return false
	}
	switch strings.ToLower(args[1]) {
	case "show", "register", "remove", "help":
		return true
	}
	return false
}

// parseTaskName turns <name> or \Folder\Name into the path below the root folder.
func parseTaskName(name string) (string, error) {
	bad := exitClassf(10, "%q is not a task name; give a name in the root folder or a full path such as \\Folder\\Name", name)
	rel, full := strings.CutPrefix(name, `\`)
	parts := strings.Split(rel, `\`)
	if !full && len(parts) > 1 {
		return "", bad
	}
	for _, p := range parts {
		if strings.TrimSpace(p) == "" || p == "." || p == ".." || strings.ContainsAny(p, `/:*?"<>|`) ||
			strings.ContainsFunc(p, func(r rune) bool { return r < ' ' }) {
			return "", bad
		}
	}
	return rel, nil
}

// connectScheduler opens the Task Scheduler's own interface on a locked thread.
// close releases it and must run on the same goroutine.
func connectScheduler() (scheduler *ole.IDispatch, close func(), err error) {
	var undo []func()
	close = func() {
		for i := len(undo) - 1; i >= 0; i-- {
			undo[i]()
		}
	}
	defer func() {
		if err != nil {
			close()
			scheduler, close = nil, nil
		}
	}()
	runtime.LockOSThread()
	undo = append(undo, runtime.UnlockOSThread)
	const rpcEChangedMode = 0x80010106
	switch code := queryOleCode(ole.CoInitializeEx(0, ole.COINIT_MULTITHREADED)); code {
	case 0, 1: // S_FALSE: initialized already, still to be balanced
		undo = append(undo, ole.CoUninitialize)
	case rpcEChangedMode:
	default:
		return nil, close, fmt.Errorf("start the Task Scheduler interface: 0x%08X", code)
	}
	unknown, err := oleutil.CreateObject("Schedule.Service")
	if err != nil {
		return nil, close, fmt.Errorf("open the Task Scheduler: %w", err)
	}
	undo = append(undo, func() { unknown.Release() })
	scheduler, err = unknown.QueryInterface(ole.IID_IDispatch)
	if err != nil {
		return nil, close, fmt.Errorf("open the Task Scheduler: %w", err)
	}
	undo = append(undo, func() { scheduler.Release() })
	if _, err = oleutil.CallMethod(scheduler, "Connect"); err != nil {
		return nil, close, taskError("connect to the Task Scheduler", err)
	}
	return scheduler, close, nil
}

// taskOleCode is the HRESULT of a failure. A call through IDispatch answers
// with "exception occurred" and carries the real code inside.
func taskOleCode(err error) uint32 {
	var oe *ole.OleError
	if errors.As(err, &oe) {
		if info, ok := oe.SubError().(ole.EXCEPINFO); ok && info.SCODE() != 0 {
			return info.SCODE()
		}
	}
	return queryOleCode(err)
}

// taskError gives a failure of the scheduler its exit class.
func taskError(what string, err error) error {
	switch taskOleCode(err) {
	case 0x80070002, 0x80070003: // the task or its folder is not there
		return exitClassf(11, "%s: there is no such scheduled task", what)
	case 0x8007007B: // ERROR_INVALID_NAME
		return exitClassf(10, "%s: Windows refused the name", what)
	case 0x80070005:
		return queryOleError(what, ole.NewError(0x80070005))
	}
	return fmt.Errorf("%s: %w", what, err)
}

type taskAction struct {
	Kind          string `json:"kind"` // program, com, email, message
	Program       string `json:"program,omitempty"`
	Arguments     string `json:"arguments,omitempty"`
	WorkingFolder string `json:"workingFolder,omitempty"`
}

type taskTrigger struct {
	Kind  string   `json:"kind"`
	Start string   `json:"start,omitempty"` // as the task holds it
	Days  []string `json:"days,omitempty"`  // of a weekly trigger
}

type taskDetails struct {
	queryTask
	XML      string        `json:"xml"`
	Actions  []taskAction  `json:"actions"`
	Triggers []taskTrigger `json:"triggers"`
}

var taskActionKinds = map[int]string{0: "program", 5: "com", 6: "email", 7: "message"}

var taskTriggerKinds = map[int]string{
	0: "event", 1: "once", 2: "daily", 3: "weekly", 4: "monthly", 5: "monthly-weekday",
	6: "idle", 7: "registration", 8: "boot", 9: "logon", 11: "session-change", 12: "custom",
}

// taskReader reads properties and keeps the first failure.
type taskReader struct{ err error }

func (r *taskReader) get(obj *ole.IDispatch, name string, args ...any) *ole.VARIANT {
	v, err := oleutil.GetProperty(obj, name, args...)
	if err != nil {
		if r.err == nil {
			r.err = err
		}
		return &ole.VARIANT{}
	}
	return v
}

func (r *taskReader) text(obj *ole.IDispatch, name string) string {
	v := r.get(obj, name)
	defer v.Clear()
	return v.ToString()
}

func (r *taskReader) number(obj *ole.IDispatch, name string) int {
	v := r.get(obj, name)
	defer v.Clear()
	return int(int32(v.Val))
}

// each calls fn for every member of the collection held by a property.
func (r *taskReader) each(obj *ole.IDispatch, name string, fn func(*ole.IDispatch)) {
	set := r.get(obj, name)
	defer set.Clear()
	list := set.ToIDispatch()
	if list == nil {
		return
	}
	for i, n := 1, r.number(list, "Count"); i <= n; i++ {
		item := r.get(list, "Item", i)
		if d := item.ToIDispatch(); d != nil {
			fn(d)
		}
		item.Clear()
	}
}

// trimXMLDeclaration makes the registration XML start at the Task element.
func trimXMLDeclaration(x string) string {
	x = strings.TrimSpace(strings.TrimPrefix(x, "\ufeff"))
	if strings.HasPrefix(x, "<?xml") {
		if _, rest, ok := strings.Cut(x, "?>"); ok {
			return strings.TrimSpace(rest)
		}
	}
	return x
}

// readTask reads one scheduled task; rel is its path below the root folder.
func readTask(rel string) (*taskDetails, error) {
	scheduler, closeScheduler, err := connectScheduler()
	if err != nil {
		return nil, err
	}
	defer closeScheduler()
	what := `read the task \` + rel
	root, err := oleutil.CallMethod(scheduler, "GetFolder", `\`)
	if err != nil {
		return nil, taskError(what, err)
	}
	defer root.Clear()
	found, err := oleutil.CallMethod(root.ToIDispatch(), "GetTask", rel)
	if err != nil {
		return nil, taskError(what, err)
	}
	defer found.Clear()
	obj := found.ToIDispatch()
	if obj == nil {
		return nil, fmt.Errorf("%s: the Task Scheduler gave no task", what)
	}

	var r taskReader
	t := &taskDetails{Actions: []taskAction{}, Triggers: []taskTrigger{}}
	t.Path = r.text(obj, "Path")
	t.Name = r.text(obj, "Name")
	t.State = queryTaskStates[0]
	if n := r.number(obj, "State"); n >= 0 && n < len(queryTaskStates) {
		t.State = queryTaskStates[n]
	}
	t.Enabled = r.number(obj, "Enabled")&0xFFFF != 0
	t.MissedRuns = int64(r.number(obj, "NumberOfMissedRuns"))
	t.LastRunAt = queryOleDate(r.get(obj, "LastRunTime"))
	t.NextRunAt = queryOleDate(r.get(obj, "NextRunTime"))
	result := r.number(obj, "LastTaskResult")
	n := int64(uint32(result))
	t.LastResult, t.ResultCode = &n, fmt.Sprintf("0x%08X", n)
	t.XML = trimXMLDeclaration(r.text(obj, "Xml"))

	def := r.get(obj, "Definition")
	defer def.Clear()
	if d := def.ToIDispatch(); d != nil {
		r.each(d, "Actions", func(a *ole.IDispatch) {
			kind := r.number(a, "Type")
			action := taskAction{Kind: taskActionKinds[kind]}
			if kind == 0 {
				action.Program = r.text(a, "Path")
				action.Arguments = r.text(a, "Arguments")
				action.WorkingFolder = r.text(a, "WorkingDirectory")
			}
			t.Actions = append(t.Actions, action)
		})
		r.each(d, "Triggers", func(g *ole.IDispatch) {
			kind := r.number(g, "Type")
			trigger := taskTrigger{Kind: taskTriggerKinds[kind], Start: r.text(g, "StartBoundary")}
			if kind == 3 { // weekly
				trigger.Days = taskWeekdayNames(r.number(g, "DaysOfWeek"))
			}
			t.Triggers = append(t.Triggers, trigger)
		})
	}
	if r.err != nil {
		return nil, taskError(what, r.err)
	}
	return t, nil
}

func (t *taskDetails) lines() []string {
	lines := []string{fmt.Sprintf("%-8s  %s", t.State, t.Path)}
	if !t.Enabled {
		lines = append(lines, "disabled")
	}
	if t.LastRunAt != "" {
		lines = append(lines, fmt.Sprintf("last run  %s result %s", t.LastRunAt, t.ResultCode))
	} else if t.LastResult != nil {
		lines = append(lines, fmt.Sprintf("last run  never result %s", t.ResultCode))
	}
	if t.NextRunAt != "" {
		lines = append(lines, "next run  "+t.NextRunAt)
	}
	lines = append(lines, fmt.Sprintf("missed    %d", t.MissedRuns))
	for _, a := range t.Actions {
		line := "action    " + a.Kind
		if a.Program != "" {
			line = strings.TrimRight("action    "+a.Program+" "+a.Arguments, " ")
		}
		if a.WorkingFolder != "" {
			line += "  (in " + a.WorkingFolder + ")"
		}
		lines = append(lines, line)
	}
	for _, g := range t.Triggers {
		line := strings.TrimRight("trigger   "+g.Kind+" "+g.Start, " ")
		if len(g.Days) > 0 {
			line += " " + strings.Join(g.Days, ",")
		}
		lines = append(lines, line)
	}
	return lines
}

// handleTaskCommand runs `filedo task ..`; args begin at the subcommand.
func handleTaskCommand(args []string, hl *HistoryLogger) error {
	words := make([]string, 0, len(args))
	for _, a := range args {
		if isNoHistToken(a) && !slices.Contains(words, "--") {
			if hl != nil {
				hl.enabled = false
			}
			continue
		}
		words = append(words, a)
	}
	op := ""
	if len(words) > 0 {
		op = strings.ToLower(words[0])
	}
	command := strings.TrimSpace("task " + op)
	name := ""
	if len(words) > 1 {
		name = words[1]
	}
	hl.SetCommand("task", name, command)
	beginRun(runActs, command, name, append([]string{"task"}, args...))
	if op != "show" && op != "register" && op != "remove" {
		return exitClassf(10, "%s is not available in this version; %s", command, taskUsage)
	}
	if isDryRun() && op == "show" {
		return refuseDryRunOnReadOnly("task show", "reading a scheduled task is read-only")
	}
	if err := refusePlanOutUnsupported(command); err != nil {
		return err
	}
	restoreModes, err := applyPendingRunModes(command)
	if err != nil {
		return err
	}
	defer restoreModes()
	if op == "register" {
		if isAtomicMode() {
			return refuseAtomicIrreversible(command, "a registration cannot be rolled back")
		}
		return registerTask(words[1:])
	}
	if op == "remove" {
		if isAtomicMode() {
			return refuseAtomicIrreversible(command, "a removal is not part of a rollback")
		}
		return removeTask(words[1:])
	}
	if len(words) != 2 || strings.HasPrefix(name, "-") {
		return exitClassf(10, "%s", taskUsage)
	}
	rel, err := parseTaskName(name)
	if err != nil {
		return err
	}
	t, err := readTask(rel)
	if err != nil {
		return err
	}
	t.answer()
	return nil
}

// answer records and prints what `task show` tells about the task.
func (t *taskDetails) answer(extra ...map[string]any) {
	data := map[string]any{
		"path": t.Path, "name": t.Name, "state": t.State, "enabled": t.Enabled, "missedRuns": t.MissedRuns,
		"xml": t.XML, "actions": t.Actions, "triggers": t.Triggers,
	}
	// Keep lastRunAt absent when the task never ran; lastResult still carries Windows's result code (e.g. 0x00041303).
	if t.LastRunAt != "" {
		data["lastRunAt"] = t.LastRunAt
	}
	if t.LastResult != nil {
		data["lastResult"], data["lastResultCode"] = *t.LastResult, t.ResultCode
	}
	if t.NextRunAt != "" {
		data["nextRunAt"] = t.NextRunAt
	}
	for _, m := range extra {
		maps.Copy(data, m)
	}
	runSetData(data)
	if !jsonOutputMode {
		for _, line := range t.lines() {
			fmt.Println(line)
		}
	}
}
