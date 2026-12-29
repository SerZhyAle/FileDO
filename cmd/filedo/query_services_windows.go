package main

import (
	"context"
	"errors"
	"fmt"
	"math"
	"runtime"
	"sort"
	"strings"
	"time"
	"unsafe"

	ole "github.com/go-ole/go-ole"
	"github.com/go-ole/go-ole/oleutil"
	"golang.org/x/sys/windows"
)

type queryService struct {
	Name                    string  `json:"name"`
	DisplayName             string  `json:"displayName"`
	State                   string  `json:"state"`
	Startup                 string  `json:"startup,omitempty"` // automatic, automatic-delayed, manual, disabled
	PID                     uint32  `json:"pid,omitempty"`
	Win32ExitCode           uint32  `json:"win32ExitCode"`
	ServiceSpecificExitCode *uint32 `json:"serviceSpecificExitCode,omitempty"`
	Executable              string  `json:"executable,omitempty"`
	Account                 string  `json:"account,omitempty"`
	DetailsRefused          bool    `json:"detailsRefused,omitempty"` // Windows did not let this user read them
	Error                   string  `json:"error,omitempty"`
}

var queryServiceStates = map[uint32]string{
	windows.SERVICE_STOPPED: "stopped", windows.SERVICE_START_PENDING: "starting",
	windows.SERVICE_STOP_PENDING: "stopping", windows.SERVICE_RUNNING: "running",
	windows.SERVICE_CONTINUE_PENDING: "resuming", windows.SERVICE_PAUSE_PENDING: "pausing",
	windows.SERVICE_PAUSED: "paused",
}

// queryServices lists the Windows services (not the drivers), or those whose
// name or display name holds --match.
func queryServices(ctx context.Context, args []string) (map[string]any, []string, error) {
	set, err := parseQueryArgs("services", args, []string{"--match", "--state"}, nil, 0)
	if err != nil {
		return nil, nil, err
	}
	state, err := set.oneOf("services", "--state", "", "running", "stopped", "paused", "starting", "stopping", "resuming", "pausing")
	if err != nil {
		return nil, nil, err
	}
	scm, err := windows.OpenSCManager(nil, nil, windows.SC_MANAGER_CONNECT|windows.SC_MANAGER_ENUMERATE_SERVICE)
	if err != nil {
		return nil, nil, fmt.Errorf("open the Windows service list: %w", err)
	}
	defer windows.CloseServiceHandle(scm)

	var buf []byte
	var needed, count uint32
	for {
		var p *byte
		if len(buf) > 0 {
			p = &buf[0]
		}
		var resume uint32
		err = windows.EnumServicesStatusEx(scm, windows.SC_ENUM_PROCESS_INFO, windows.SERVICE_WIN32,
			windows.SERVICE_STATE_ALL, p, uint32(len(buf)), &needed, &count, &resume, nil)
		if !errors.Is(err, windows.ERROR_MORE_DATA) {
			break
		}
		buf = make([]byte, len(buf)+int(needed)+4096)
	}
	if err != nil {
		return nil, nil, fmt.Errorf("read the Windows service list: %w", err)
	}
	items := make([]queryService, 0)
	refused := 0
	if count > 0 {
		for _, e := range unsafe.Slice((*windows.ENUM_SERVICE_STATUS_PROCESS)(unsafe.Pointer(&buf[0])), count) {
			if ctx.Err() != nil {
				return nil, nil, ctx.Err()
			}
			s := queryService{
				Name:        windows.UTF16PtrToString(e.ServiceName),
				DisplayName: windows.UTF16PtrToString(e.DisplayName),
				State:       queryServiceStates[e.ServiceStatusProcess.CurrentState],
				PID:         e.ServiceStatusProcess.ProcessId,
			}
			fillQueryServiceExitCodes(&s, e.ServiceStatusProcess)
			if !set.match(s.Name, s.DisplayName) || state != "" && s.State != state {
				continue
			}
			fillQueryService(scm, e.ServiceName, &s)
			if s.DetailsRefused {
				refused++
			}
			items = append(items, s)
		}
	}
	runtime.KeepAlive(buf)
	sort.Slice(items, func(i, j int) bool { return strings.ToLower(items[i].Name) < strings.ToLower(items[j].Name) })
	runNumber("total", int(count))
	runNumber("matched", len(items))
	runNumber("refused", refused)
	lines := []string{fmt.Sprintf("%d services", len(items))}
	for _, s := range items {
		detail := s.Executable
		if s.DetailsRefused {
			detail = "(details need administrator rights)"
		} else if s.Error != "" {
			detail = "(" + s.Error + ")"
		}
		lines = append(lines, strings.TrimRight(fmt.Sprintf("%-8s  %-17s  %s  %s", s.State, s.Startup, s.Name, detail), " "))
	}
	return map[string]any{"services": items}, lines, nil
}

func fillQueryServiceExitCodes(s *queryService, status windows.SERVICE_STATUS_PROCESS) {
	s.Win32ExitCode = status.Win32ExitCode
	// Win32 ignores ServiceSpecificExitCode unless Win32ExitCode is ERROR_SERVICE_SPECIFIC_ERROR (1066).
	if status.Win32ExitCode == uint32(windows.ERROR_SERVICE_SPECIFIC_ERROR) {
		code := status.ServiceSpecificExitCode
		s.ServiceSpecificExitCode = &code
	} else {
		s.ServiceSpecificExitCode = nil
	}
}

func fillQueryService(scm windows.Handle, name *uint16, s *queryService) {
	fail := func(err error) {
		if s.DetailsRefused = errors.Is(err, windows.ERROR_ACCESS_DENIED); !s.DetailsRefused {
			s.Error = err.Error()
		}
	}
	h, err := windows.OpenService(scm, name, windows.SERVICE_QUERY_CONFIG)
	if err != nil {
		fail(err)
		return
	}
	defer windows.CloseServiceHandle(h)
	// Not mgr.Service.Config: it gives up on the whole answer when only the
	// description of a service cannot be loaded.
	buf := make([]byte, 8*1024) // the size Windows documents as the largest
	var needed uint32
	c := (*windows.QUERY_SERVICE_CONFIG)(unsafe.Pointer(&buf[0]))
	if err := windows.QueryServiceConfig(h, c, uint32(len(buf)), &needed); err != nil {
		fail(err)
		return
	}
	s.Account = windows.UTF16PtrToString(c.ServiceStartName)
	// The program only: the rest of the line may carry what is nobody's business.
	s.Executable = queryCommandProgram(windows.UTF16PtrToString(c.BinaryPathName))
	switch c.StartType {
	case windows.SERVICE_AUTO_START:
		s.Startup = "automatic"
		var delayed windows.SERVICE_DELAYED_AUTO_START_INFO
		if windows.QueryServiceConfig2(h, windows.SERVICE_CONFIG_DELAYED_AUTO_START_INFO, (*byte)(unsafe.Pointer(&delayed)),
			uint32(unsafe.Sizeof(delayed)), &needed) == nil && delayed.IsDelayedAutoStartUp != 0 {
			s.Startup = "automatic-delayed"
		}
	case windows.SERVICE_DEMAND_START:
		s.Startup = "manual"
	case windows.SERVICE_DISABLED:
		s.Startup = "disabled"
	}
}

// queryCommandProgram is the program of a service's command line. An unquoted
// path with spaces is cut after its .exe.
func queryCommandProgram(line string) string {
	line = strings.TrimSpace(line)
	if rest, ok := strings.CutPrefix(line, `"`); ok {
		program, _, _ := strings.Cut(rest, `"`)
		return program
	}
	if i := strings.Index(strings.ToLower(line), ".exe"); i >= 0 {
		return line[:i+4]
	}
	program, _, _ := strings.Cut(line, " ")
	return program
}

type queryTask struct {
	Name        string `json:"name"`
	Path        string `json:"path"`
	State       string `json:"state"`
	Enabled     bool   `json:"enabled"`
	LastRunAt   string `json:"lastRunAt,omitempty"` // absent: it has never run
	LastResult  *int64 `json:"lastResult,omitempty"`
	ResultCode  string `json:"lastResultCode,omitempty"`
	NextRunAt   string `json:"nextRunAt,omitempty"` // absent: no run is planned
	MissedRuns  int64  `json:"missedRuns"`
	ReadProblem string `json:"error,omitempty"`
}

var queryTaskStates = []string{"unknown", "disabled", "queued", "ready", "running"}

const queryTasksNote = "Run without administrator rights: Windows leaves out the tasks this user may not see."

// queryTasks lists the scheduled tasks of every folder, hidden ones included,
// through the Task Scheduler's own interface.
func queryTasks(ctx context.Context, args []string) (map[string]any, []string, error) {
	set, err := parseQueryArgs("tasks", args, []string{"--match", "--state"}, nil, 0)
	if err != nil {
		return nil, nil, err
	}
	state, err := set.oneOf("tasks", "--state", "", queryTaskStates...)
	if err != nil {
		return nil, nil, err
	}
	runtime.LockOSThread()
	defer runtime.UnlockOSThread()
	const rpcEChangedMode = 0x80010106
	switch code := queryOleCode(ole.CoInitializeEx(0, ole.COINIT_MULTITHREADED)); code {
	case 0, 1: // S_FALSE: initialized already, still to be balanced
		defer ole.CoUninitialize()
	case rpcEChangedMode:
	default:
		return nil, nil, fmt.Errorf("start the Task Scheduler interface: 0x%08X", code)
	}
	unknown, err := oleutil.CreateObject("Schedule.Service")
	if err != nil {
		return nil, nil, fmt.Errorf("open the Task Scheduler: %w", err)
	}
	defer unknown.Release()
	scheduler, err := unknown.QueryInterface(ole.IID_IDispatch)
	if err != nil {
		return nil, nil, fmt.Errorf("open the Task Scheduler: %w", err)
	}
	defer scheduler.Release()
	if _, err = oleutil.CallMethod(scheduler, "Connect"); err != nil {
		return nil, nil, queryOleError("connect to the Task Scheduler", err)
	}
	root, err := oleutil.CallMethod(scheduler, "GetFolder", `\`)
	if err != nil {
		return nil, nil, queryOleError("read the scheduled task folders", err)
	}
	defer root.Clear()

	w := queryTaskWalk{ctx: ctx, set: set, state: state, items: []queryTask{}, refused: []string{}}
	w.folder(root.ToIDispatch(), `\`)
	if ctx.Err() != nil {
		return nil, nil, ctx.Err()
	}
	sort.Slice(w.items, func(i, j int) bool { return strings.ToLower(w.items[i].Path) < strings.ToLower(w.items[j].Path) })
	elevated := queryElevated()
	data := map[string]any{"tasks": w.items, "elevated": elevated, "unreadableFolders": w.refused, "incomplete": w.causes.get() != nil}
	runNumber("total", w.total)
	runNumber("matched", len(w.items))
	lines := []string{fmt.Sprintf("%d scheduled tasks", len(w.items))}
	for _, t := range w.items {
		line := fmt.Sprintf("%-8s  %s", t.State, t.Path)
		if t.LastRunAt != "" {
			line += fmt.Sprintf("  last %s result %s", t.LastRunAt, t.ResultCode)
		}
		if t.NextRunAt != "" {
			line += "  next " + t.NextRunAt
		}
		lines = append(lines, line)
	}
	if !elevated {
		data["note"] = queryTasksNote
		lines = append(lines, queryTasksNote)
	}
	if w.causes.get() != nil {
		for _, f := range w.refused {
			lines = append(lines, "Could not read the folder "+f)
		}
		return data, lines, w.causes.classify(errors.New("one or more scheduled tasks could not be read"))
	}
	return data, lines, nil
}

type queryTaskWalk struct {
	ctx     context.Context
	set     queryArgSet
	state   string
	total   int
	items   []queryTask
	refused []string
	causes  causeKeeper
}

func (w *queryTaskWalk) folder(folder *ole.IDispatch, path string) {
	const taskEnumHidden = 1
	refuse := func(what string, err error) {
		w.causes.keep(queryOleError(what, err))
		if len(w.refused) == 0 || w.refused[len(w.refused)-1] != path {
			w.refused = append(w.refused, path)
		}
	}
	if err := w.each(folder, "GetTasks", taskEnumHidden, w.task); err != nil {
		refuse("read scheduled tasks", err)
	}
	err := w.each(folder, "GetFolders", 0, func(sub *ole.IDispatch) {
		name := `(unnamed)`
		if v, err := sub.GetProperty("Path"); err == nil {
			name = v.ToString()
			v.Clear()
		}
		w.folder(sub, name)
	})
	if err != nil {
		refuse("read scheduled task folders", err)
	}
}

// each calls fn for every member of the collection a method returns.
func (w *queryTaskWalk) each(obj *ole.IDispatch, method string, arg int, fn func(*ole.IDispatch)) error {
	set, err := oleutil.CallMethod(obj, method, arg)
	if err != nil {
		return err
	}
	defer set.Clear()
	list := set.ToIDispatch()
	if list == nil {
		return errors.New("the Task Scheduler gave no list")
	}
	countValue, err := list.GetProperty("Count")
	if err != nil {
		return err
	}
	var firstErr error
	for i := 1; i <= int(int32(countValue.Val)) && w.ctx.Err() == nil; i++ {
		item, err := oleutil.GetProperty(list, "Item", i)
		if err != nil {
			firstErr = errors.Join(firstErr, err)
			continue
		}
		if d := item.ToIDispatch(); d != nil {
			fn(d)
		}
		item.Clear()
	}
	return firstErr
}

func (w *queryTaskWalk) task(obj *ole.IDispatch) {
	w.total++
	var t queryTask
	var failed error
	get := func(name string) *ole.VARIANT {
		v, err := obj.GetProperty(name)
		if err != nil {
			failed = errors.Join(failed, err)
			return &ole.VARIANT{}
		}
		return v
	}
	text := func(name string) string {
		v := get(name)
		defer v.Clear()
		return v.ToString()
	}
	t.Path = text("Path")
	if !w.set.match(t.Path) {
		return
	}
	t.Name = text("Name")
	t.State = queryTaskStates[0]
	if n := int(int32(get("State").Val)); n >= 0 && n < len(queryTaskStates) {
		t.State = queryTaskStates[n]
	}
	if w.state != "" && t.State != w.state {
		return
	}
	t.Enabled = get("Enabled").Val&0xFFFF != 0
	t.MissedRuns = int64(int32(get("NumberOfMissedRuns").Val))
	t.LastRunAt = queryOleDate(get("LastRunTime"))
	t.NextRunAt = queryOleDate(get("NextRunTime"))
	if result := get("LastTaskResult"); t.LastRunAt != "" {
		n := int64(uint32(result.Val))
		t.LastResult, t.ResultCode = &n, fmt.Sprintf("0x%08X", n)
	}
	if failed != nil {
		t.ReadProblem = "some facts could not be read"
		w.causes.keep(queryOleError("read the task "+t.Path, failed))
	}
	w.items = append(w.items, t)
}

// queryOleDate turns a DATE (days since 1899-12-30, local time) into UTC. The
// scheduler says "never" with day 0 or with 30 November 1999.
func queryOleDate(v *ole.VARIANT) string {
	if v.VT != ole.VT_DATE {
		return ""
	}
	days := math.Float64frombits(uint64(v.Val))
	whole, part := math.Modf(days)
	t := time.Date(1899, 12, 30+int(whole), 0, 0, int(math.Round(part*86400)), 0, time.Local)
	if t.Year() < 2000 {
		return ""
	}
	return queryTime(t)
}

func queryOleCode(err error) uint32 {
	var oe *ole.OleError
	switch {
	case err == nil:
		return 0
	case errors.As(err, &oe):
		return uint32(oe.Code())
	}
	return 0x80004005
}

// queryOleError gives a refused access its exit class.
func queryOleError(what string, err error) error {
	if queryOleCode(err) == 0x80070005 {
		return exitClassf(12, "%s: Windows denied access; it may need administrator rights", what)
	}
	return fmt.Errorf("%s: %w", what, err)
}
