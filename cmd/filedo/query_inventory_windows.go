package main

import (
	"cmp"
	"context"
	"errors"
	"fmt"
	"runtime"
	"slices"
	"strconv"
	"strings"
	"time"
	"unsafe"

	"filedo/fileident"
	"filedo/fsx"
	"filedo/procinfo"
	"filedo/servwire"

	"golang.org/x/sys/windows"
)

type queryProcess struct {
	PID             uint32   `json:"pid"`
	ParentPID       uint32   `json:"parentPid"`
	Name            string   `json:"name"`
	ParentName      string   `json:"parentName,omitempty"`
	Path            string   `json:"path,omitempty"`
	WorkingSetBytes *uint64  `json:"workingSetBytes,omitempty"`
	StartedAt       string   `json:"startedAt,omitempty"`
	StartTicks      int64    `json:"startTicks,omitempty"` // exact start, .NET UTC ticks
	SessionID       *uint32  `json:"sessionId,omitempty"`
	CommandLine     string   `json:"commandLine,omitempty"`
	CPUSeconds      *float64 `json:"cpuSeconds,omitempty"`
	HandleCount     *uint32  `json:"handleCount,omitempty"`
	ThreadCount     *uint32  `json:"threadCount,omitempty"`
	PrivateBytes    *uint64  `json:"privateBytes,omitempty"`
	DetailsRefused  bool     `json:"detailsRefused,omitempty"` // refused to filedoserv too

	PeakWorkingSetBytes *uint64 `json:"peakWorkingSetBytes,omitempty"`
	PeakPrivateBytes    *uint64 `json:"peakPrivateBytes,omitempty"`
	GDIObjects          *uint32 `json:"gdiObjects,omitempty"` // --details only
	UserObjects         *uint32 `json:"userObjects,omitempty"`

	Modules    []queryModule     `json:"modules,omitempty"`        // --modules only
	Threads    []queryThread     `json:"threads,omitempty"`        // --threads only
	Unverified map[string]string `json:"couldNotVerify,omitempty"` // why a fact is missing
}

// queryModule is one program or library loaded in a process. The version is that
// of the file on the disk now.
type queryModule struct {
	Name            string            `json:"name"`
	Path            string            `json:"path"`
	FileVersion     string            `json:"fileVersion,omitempty"`
	FileVersionText string            `json:"fileVersionText,omitempty"`
	Unverified      map[string]string `json:"couldNotVerify,omitempty"`
}

// queryThread is one thread of a process from SystemProcessInformation.
type queryThread struct {
	ID              uint32  `json:"id"`
	CPUSeconds      float64 `json:"cpuSeconds"`
	State           string  `json:"state"`
	WaitReason      string  `json:"waitReason,omitempty"`
	StartAddress    string  `json:"startAddress,omitempty"`
	ContextSwitches uint32  `json:"contextSwitches"`
}

const (
	queryProcessDefaultTopLimit = 10
	queryProcessMaxLimit        = 500
	queryProcessDefaultSample   = 1 * time.Second
	queryProcessMinSample       = 100 * time.Millisecond
	queryProcessMaxSample       = 30 * time.Second
)

type queryProcessArgs struct {
	names     []string
	pids      []uint32
	details   bool
	cmdLine   string
	tree      bool
	top       procinfo.TopMetric
	limit     int
	hasLimit  bool
	sample    time.Duration
	hasSample bool
	noGroup   bool
	modules   bool
	threads   bool
}

// filtered says whether the caller asked for some processes only.
func (a *queryProcessArgs) filtered() bool { return len(a.names) > 0 || len(a.pids) > 0 }

// wants reports whether a process has one of the asked names and one of the
// asked numbers; a kind that was not asked for lets everything through.
func (a *queryProcessArgs) wants(pid uint32, name string) bool {
	if len(a.pids) > 0 && !slices.Contains(a.pids, pid) {
		return false
	}
	return len(a.names) == 0 || slices.ContainsFunc(a.names, func(want string) bool { return procinfo.MatchName(name, want) })
}

func queryProcessFromEntry(e procinfo.ProcessEntry) queryProcess {
	return queryProcess{
		PID:             e.PID,
		ParentPID:       e.ParentPID,
		Name:            e.Name,
		ParentName:      e.ParentName,
		Path:            e.Path,
		WorkingSetBytes: e.WorkingSetBytes,

		PeakWorkingSetBytes: e.PeakWorkingSetBytes,
		PeakPrivateBytes:    e.PeakPrivateBytes,

		StartedAt:      e.StartedAt,
		StartTicks:     e.StartTicks,
		SessionID:      e.SessionID,
		CommandLine:    e.CommandLine,
		CPUSeconds:     e.CPUSeconds,
		HandleCount:    e.HandleCount,
		ThreadCount:    e.ThreadCount,
		PrivateBytes:   e.PrivateBytes,
		DetailsRefused: e.DetailsRefused,
	}
}

func applyServiceProcessBackfill(entries []procinfo.ProcessEntry, items []queryProcess) {
	for i := range entries {
		entries[i].Path = items[i].Path
		entries[i].StartedAt = items[i].StartedAt
		entries[i].StartTicks = items[i].StartTicks
		entries[i].CommandLine = items[i].CommandLine
		entries[i].SessionID = items[i].SessionID
		entries[i].WorkingSetBytes = items[i].WorkingSetBytes
		entries[i].CPUSeconds = items[i].CPUSeconds
		entries[i].DetailsRefused = items[i].DetailsRefused
	}
}

// askProcessDetails asks filedoserv about the processes this caller could not
// read in full and fills only what is missing. Without an answer the list stays
// as it was; the result is how many processes were left unanswered.
func askProcessDetails(items []queryProcess) int {
	var asked []int
	for i, p := range items {
		if p.PID != 0 && (p.Path == "" || p.StartedAt == "" || p.CommandLine == "") {
			asked = append(asked, i)
		}
	}
	for len(asked) > 0 {
		batch := asked[:min(len(asked), servwire.MaxProcesses)]
		asked = asked[len(batch):]
		req := servwire.Request{Op: servwire.OpProcesses}
		byPID := map[uint32]int{}
		for _, i := range batch {
			req.Processes = append(req.Processes, servwire.ProcessRef{PID: items[i].PID, Name: items[i].Name})
			byPID[items[i].PID] = i
		}
		a := askIndex(req)
		if a == nil {
			return len(batch) + len(asked)
		}
		for _, theirs := range a.Processes {
			if i, ok := byPID[theirs.PID]; ok {
				fillProcess(&items[i], theirs)
			}
		}
	}
	return 0
}

// processDetailsNote says why details are missing; empty when nothing is, or
// when the caller has administrator rights already.
func processDetailsNote(unanswered, listed int, elevated bool) string {
	if unanswered == 0 || elevated {
		return ""
	}
	return fmt.Sprintf("Details are incomplete for %d of %d processes: administrator rights needed, FileDO's service (filedoserv) did not give them", unanswered, listed)
}

func fillProcess(p *queryProcess, theirs servwire.Process) {
	p.Path = cmp.Or(p.Path, theirs.Path)
	p.StartedAt = cmp.Or(p.StartedAt, theirs.StartedAt)
	p.StartTicks = cmp.Or(p.StartTicks, theirs.StartTicks)
	p.CommandLine = cmp.Or(p.CommandLine, theirs.CommandLine)
	p.SessionID = cmp.Or(p.SessionID, theirs.SessionID)
	p.WorkingSetBytes = cmp.Or(p.WorkingSetBytes, theirs.WorkingSetBytes)
	p.CPUSeconds = cmp.Or(p.CPUSeconds, theirs.CPUSeconds)
	p.DetailsRefused = theirs.Refused
}

// parseQueryProcessArgs accepts --name, --pid, --details, --cmdline, --tree,
// --top, --limit, --sample and --no-group in any order (--name and --pid as
// often as wanted, the others at most once), supporting both "--opt value" and
// "--opt=value".
func parseQueryProcessArgs(args []string) (queryProcessArgs, error) {
	var parsed queryProcessArgs
	bad := func(msg string) error {
		return exitClassf(10, "%s. Expected [--name <exe>].. [--pid <N>].. [--details] [--cmdline <text>] [--tree] [--top <memory|cpu>] [--limit <N>] [--sample <dur>] [--no-group] [--modules] [--threads]. Run filedo query help", msg)
	}
	seen := map[string]bool{}
	for i := 0; i < len(args); i++ {
		key, inlineVal, hasEq := splitFlagToken(args[i])
		if seen[key] && key != "--name" && key != "--pid" {
			return parsed, bad(fmt.Sprintf("Duplicate option %s", key))
		}
		seen[key] = true
		switch key {
		case "--details":
			if hasEq {
				return parsed, bad("--details does not take a value")
			}
			parsed.details = true
		case "--tree":
			if hasEq {
				return parsed, bad("--tree does not take a value")
			}
			parsed.tree = true
		case "--modules":
			if hasEq {
				return parsed, bad("--modules does not take a value")
			}
			parsed.modules = true
		case "--threads":
			if hasEq {
				return parsed, bad("--threads does not take a value")
			}
			parsed.threads = true
		case "--no-group":
			if hasEq {
				return parsed, bad("--no-group does not take a value")
			}
			parsed.noGroup = true
		case "--name":
			val, err := consumeFlagValue(args, &i, key, inlineVal, hasEq)
			if err != nil || strings.TrimSpace(val) == "" {
				return parsed, bad("--name requires a non-empty executable name")
			}
			parsed.names = append(parsed.names, val)
		case "--cmdline":
			val, err := consumeFlagValue(args, &i, key, inlineVal, hasEq)
			if err != nil || strings.TrimSpace(val) == "" {
				return parsed, bad("--cmdline requires a non-empty search text")
			}
			parsed.cmdLine = val
		case "--pid":
			val, err := consumeFlagValue(args, &i, key, inlineVal, hasEq)
			if err != nil {
				return parsed, bad("--pid requires a positive integer")
			}
			n, perr := strconv.ParseUint(strings.TrimSpace(val), 10, 32)
			if perr != nil || n == 0 {
				return parsed, bad("--pid must be a positive integer")
			}
			parsed.pids = append(parsed.pids, uint32(n))
		case "--top":
			val, err := consumeFlagValue(args, &i, key, inlineVal, hasEq)
			if err != nil {
				return parsed, bad("--top requires memory or cpu")
			}
			switch strings.ToLower(strings.TrimSpace(val)) {
			case string(procinfo.TopMetricMemory):
				parsed.top = procinfo.TopMetricMemory
			case string(procinfo.TopMetricCPU):
				parsed.top = procinfo.TopMetricCPU
			default:
				return parsed, bad("--top must be memory or cpu")
			}
		case "--limit":
			val, err := consumeFlagValue(args, &i, key, inlineVal, hasEq)
			if err != nil {
				return parsed, bad("--limit requires an integer")
			}
			n, nerr := strconv.Atoi(strings.TrimSpace(val))
			if nerr != nil || n < 1 || n > queryProcessMaxLimit {
				return parsed, bad(fmt.Sprintf("--limit must be between 1 and %d", queryProcessMaxLimit))
			}
			parsed.limit, parsed.hasLimit = n, true
		case "--sample":
			val, err := consumeFlagValue(args, &i, key, inlineVal, hasEq)
			if err != nil {
				return parsed, bad("--sample requires a duration")
			}
			d, derr := time.ParseDuration(strings.TrimSpace(val))
			if derr != nil || d < queryProcessMinSample || d > queryProcessMaxSample {
				return parsed, bad(fmt.Sprintf("--sample must be between %s and %s", queryProcessMinSample, queryProcessMaxSample))
			}
			parsed.sample, parsed.hasSample = d, true
		default:
			return parsed, bad(fmt.Sprintf("unknown option %q for query processes", args[i]))
		}
	}
	if parsed.hasSample && parsed.top != procinfo.TopMetricCPU {
		return parsed, bad("--sample requires --top cpu")
	}
	if parsed.noGroup && parsed.top == "" {
		return parsed, bad("--no-group requires --top")
	}
	if parsed.top != "" && (parsed.tree || parsed.filtered() || parsed.cmdLine != "") {
		return parsed, bad("--top cannot be combined with --tree, --name, --pid or --cmdline")
	}
	if parsed.modules && (parsed.tree || parsed.top != "") {
		return parsed, bad("--modules cannot be combined with --tree or --top")
	}
	if parsed.modules && len(parsed.pids) == 0 {
		return parsed, bad("--modules requires --pid")
	}
	if parsed.threads && (parsed.tree || parsed.top != "") {
		return parsed, bad("--threads cannot be combined with --tree or --top")
	}
	if parsed.threads && len(parsed.pids) == 0 {
		return parsed, bad("--threads requires --pid")
	}
	return parsed, nil
}

func setUnverified(p *queryProcess, key, why string) {
	if p.Unverified == nil {
		p.Unverified = map[string]string{}
	}
	p.Unverified[key] = why
}

// fillModules adds the loaded modules of each process. A process that does not
// tell them says why, and that cause classes the whole answer: never an empty list.
func fillModules(ctx context.Context, items []queryProcess) error {
	var causes causeKeeper
	for i := range items {
		modules, err := procinfo.Modules(items[i].PID)
		if err != nil {
			why := err.Error()
			switch {
			case errors.Is(err, windows.ERROR_ACCESS_DENIED) && !queryElevated():
				why = "access is denied; run from an elevated prompt"
			case errors.Is(err, windows.ERROR_INVALID_PARAMETER):
				why, err = "the process has exited", &exitClassError{code: 11, err: err}
			}
			setUnverified(&items[i], "modules", why)
			causes.keep(err)
			continue
		}
		items[i].Modules = make([]queryModule, len(modules))
		for j, m := range modules {
			if ctx.Err() != nil {
				return ctx.Err()
			}
			version := fileident.Version(fsx.LongPath(m.Path))
			items[i].Modules[j] = queryModule{Name: m.Name, Path: m.Path, FileVersion: version.FileVersion,
				FileVersionText: version.FileVersionText, Unverified: version.Unverified}
		}
	}
	if causes.get() != nil {
		return causes.classify(errors.New("the modules of one or more processes could not be read"))
	}
	return nil
}

// formatQueryModules is the --modules block under one process.
func formatQueryModules(p queryProcess) []string {
	if why := p.Unverified["modules"]; why != "" {
		return []string{"        modules could not be read: " + why}
	}
	lines := make([]string, 0, len(p.Modules))
	for _, m := range p.Modules {
		lines = append(lines, fmt.Sprintf("        %-18s %s", cmp.Or(m.FileVersion, "-"), m.Path))
	}
	return lines
}

// fillThreads adds the per-thread rows of each process. A process that has
// exited says why, and that cause classes the whole answer: never an empty list.
func fillThreads(ctx context.Context, items []queryProcess) error {
	if len(items) == 0 {
		return nil
	}
	pids := make([]uint32, len(items))
	for i, item := range items {
		pids[i] = item.PID
	}
	byPID, err := procinfo.ThreadsForPIDs(ctx, pids)
	if err != nil {
		return err
	}
	var causes causeKeeper
	for i := range items {
		raw, ok := byPID[items[i].PID]
		if !ok {
			setUnverified(&items[i], "threads", "the process has exited")
			causes.keep(&exitClassError{code: 11, err: windows.ERROR_INVALID_PARAMETER})
			continue
		}
		threads := make([]queryThread, len(raw))
		for j, th := range raw {
			start := ""
			if th.StartAddress != 0 {
				start = fmt.Sprintf("0x%x", th.StartAddress)
			}
			threads[j] = queryThread{
				ID:              th.ID,
				CPUSeconds:      th.CPUSeconds,
				State:           th.State,
				WaitReason:      th.WaitReason,
				StartAddress:    start,
				ContextSwitches: th.ContextSwitches,
			}
		}
		items[i].Threads = threads
	}
	if causes.get() != nil {
		return causes.classify(errors.New("the threads of one or more processes could not be read"))
	}
	return nil
}

// formatQueryThreads is the --threads block under one process.
func formatQueryThreads(p queryProcess) []string {
	if why := p.Unverified["threads"]; why != "" {
		return []string{"        threads could not be read: " + why}
	}
	lines := make([]string, 0, len(p.Threads))
	for _, th := range p.Threads {
		wait := cmp.Or(th.WaitReason, "-")
		start := cmp.Or(th.StartAddress, "-")
		lines = append(lines, fmt.Sprintf("        tid %-6d  cpu %8.3fs  %-12s  %-18s  sw %-10d  %s",
			th.ID, th.CPUSeconds, th.State, wait, th.ContextSwitches, start))
	}
	return lines
}

// fillGUIObjects adds the GDI and USER counts; a process that does not tell
// them keeps them absent.
func fillGUIObjects(items []queryProcess) {
	for i := range items {
		counts, _ := procinfo.GUIResources(items[i].PID) // the nil count is the report
		items[i].GDIObjects, items[i].UserObjects = counts.GDIObjects, counts.UserObjects
	}
}

// formatQueryProcessFigures is the --details line under one process.
func formatQueryProcessFigures(p queryProcess) string {
	size := func(v *uint64) string {
		if v == nil {
			return "-"
		}
		return formatBytes(*v)
	}
	count := func(v *uint32) string {
		if v == nil {
			return "-"
		}
		return strconv.FormatUint(uint64(*v), 10)
	}
	return fmt.Sprintf("        working set %s (peak %s), private %s (peak %s), threads %s, handles %s, GDI %s, USER %s",
		size(p.WorkingSetBytes), size(p.PeakWorkingSetBytes), size(p.PrivateBytes), size(p.PeakPrivateBytes),
		count(p.ThreadCount), count(p.HandleCount), count(p.GDIObjects), count(p.UserObjects))
}

func formatQueryProcessSearch(items []queryProcess) []string {
	lines := []string{fmt.Sprintf("%d processes", len(items))}
	for _, item := range items {
		started := item.StartedAt
		if started == "" {
			started = "-"
		}
		parent := "-"
		if item.ParentPID != 0 {
			if item.ParentName != "" {
				parent = fmt.Sprintf("%d %s", item.ParentPID, item.ParentName)
			} else {
				parent = strconv.FormatUint(uint64(item.ParentPID), 10)
			}
		}
		mem := "-"
		if item.WorkingSetBytes != nil {
			mem = formatBytes(*item.WorkingSetBytes)
		}
		line := fmt.Sprintf("%6d  %-20s  %-22s  %10s  %-20s", item.PID, started, parent, mem, item.Name)
		if item.CommandLine != "" {
			line += "  " + item.CommandLine
		}
		lines = append(lines, strings.TrimRight(line, " "))
	}
	return lines
}

func formatQueryProcessTreeNodes(lines *[]string, nodes []procinfo.TreeNode, prefix string, showDetails bool) {
	for i, node := range nodes {
		last := i == len(nodes)-1
		connector := "|- "
		childPrefix := prefix + "|  "
		if last {
			connector = "`- "
			childPrefix = prefix + "   "
		}
		p := node.Process
		parts := []string{fmt.Sprintf("%d %s", p.PID, p.Name)}
		if p.StartedAt != "" {
			parts = append(parts, p.StartedAt)
		}
		if p.WorkingSetBytes != nil {
			parts = append(parts, formatBytes(*p.WorkingSetBytes))
		}
		if showDetails && p.CommandLine != "" {
			parts = append(parts, p.CommandLine)
		}
		*lines = append(*lines, prefix+connector+strings.Join(parts, "  "))
		if len(node.Children) > 0 {
			formatQueryProcessTreeNodes(lines, node.Children, childPrefix, showDetails)
		}
	}
}

func formatQueryProcessTree(nodes []procinfo.TreeNode, showDetails bool) []string {
	lines := []string{fmt.Sprintf("%d tree root(s)", len(nodes))}
	formatQueryProcessTreeNodes(&lines, nodes, "", showDetails)
	return lines
}

func formatQueryProcessPIDList(pids []uint32) string {
	if len(pids) == 0 {
		return "-"
	}
	const maxShown = 6
	shown := pids
	suffix := ""
	if len(pids) > maxShown {
		shown = pids[:maxShown]
		suffix = fmt.Sprintf(", .. (%d total)", len(pids))
	}
	parts := make([]string, len(shown))
	for i, pid := range shown {
		parts[i] = strconv.FormatUint(uint64(pid), 10)
	}
	return strings.Join(parts, ", ") + suffix
}

func formatQueryProcessTop(res *procinfo.TopResult) []string {
	mode := "grouped"
	if !res.Grouped {
		mode = "ungrouped"
	}
	sampleNote := ""
	if res.Metric == procinfo.TopMetricCPU && res.SampleMs > 0 {
		sampleNote = fmt.Sprintf(", %d ms sample", res.SampleMs)
	}
	metricLabel := string(res.Metric)
	if res.Metric == procinfo.TopMetricCPU {
		metricLabel = "CPU"
	}
	if res.Tree {
		mode = "summed by process tree"
	}
	lines := []string{fmt.Sprintf("Top %d processes by %s (%s%s):", len(res.Entries), metricLabel, mode, sampleNote)}
	for i, e := range res.Entries {
		name := e.Name
		if e.Count > 1 {
			name = fmt.Sprintf("%s (x%d)", name, e.Count)
		}
		mem := formatBytes(e.PrivateWorkingSetBytes)
		pids := formatQueryProcessPIDList(e.PIDs)
		if res.Metric == procinfo.TopMetricCPU && e.CPUPercent != nil {
			lines = append(lines, fmt.Sprintf("%2d. %-28s  %5.1f%%  %10s  PIDs: %s", i+1, name, *e.CPUPercent, mem, pids))
		} else {
			lines = append(lines, fmt.Sprintf("%2d. %-28s  %10s  PIDs: %s", i+1, name, mem, pids))
		}
	}
	return lines
}

func queryProcesses(ctx context.Context, args []string) (map[string]any, []string, error) {
	return queryProcessesWith(ctx, args, runNumber)
}

// queryProcessesWith collects what `query processes` answers and hands its
// counts to number: it touches no state of the run, so the MCP server can ask
// it from several calls at once (FILEDO-1556).
func queryProcessesWith(ctx context.Context, args []string, number func(string, interface{})) (map[string]any, []string, error) {
	parsed, err := parseQueryProcessArgs(args)
	if err != nil {
		return nil, nil, err
	}

	if parsed.top != "" {
		limit := queryProcessDefaultTopLimit
		if parsed.hasLimit {
			limit = parsed.limit
		}
		sample := queryProcessDefaultSample
		if parsed.hasSample {
			sample = parsed.sample
		}
		res, terr := procinfo.TopProcesses(ctx, procinfo.TopOptions{
			Metric:      parsed.top,
			Limit:       limit,
			Sample:      sample,
			GroupByName: !parsed.noGroup,
		})
		if terr != nil {
			return nil, nil, terr
		}
		if res.Entries == nil {
			res.Entries = []procinfo.TopEntry{}
		}
		number("total", res.TotalProcesses)
		number("matched", len(res.Entries))
		return map[string]any{"top": res}, formatQueryProcessTop(res), nil
	}

	includeDetails := parsed.details || parsed.cmdLine != ""
	hasFilter := parsed.filtered() || parsed.cmdLine != ""

	if parsed.tree {
		allEntries, total, serr := procinfo.Snapshot(ctx, procinfo.SnapshotOptions{
			IncludeDetails: includeDetails,
		})
		if serr != nil {
			return nil, nil, serr
		}
		allItems := make([]queryProcess, len(allEntries))
		for i, e := range allEntries {
			allItems[i] = queryProcessFromEntry(e)
		}
		note := ""
		if includeDetails {
			note = processDetailsNote(askProcessDetails(allItems), len(allItems), queryElevated())
			applyServiceProcessBackfill(allEntries, allItems)
		}
		items := make([]queryProcess, 0)
		roots := make([]uint32, 0)
		for _, item := range allItems {
			if !parsed.wants(item.PID, item.Name) {
				continue
			}
			if parsed.cmdLine != "" && !procinfo.MatchCommandLine(item.CommandLine, parsed.cmdLine) {
				continue
			}
			items = append(items, item)
			roots = append(roots, item.PID)
		}
		if parsed.hasLimit && len(items) > parsed.limit {
			items = items[:parsed.limit]
			roots = roots[:parsed.limit]
		}
		var tree []procinfo.TreeNode
		if !hasFilter {
			tree = procinfo.BuildTree(allEntries, nil)
			if parsed.hasLimit && len(tree) > parsed.limit {
				tree = tree[:parsed.limit]
			}
		} else if len(roots) > 0 {
			tree = procinfo.BuildTree(allEntries, roots)
		}
		if tree == nil {
			tree = []procinfo.TreeNode{}
		}
		if parsed.details {
			fillGUIObjects(items)
		}
		number("total", total)
		number("matched", len(items))
		lines := formatQueryProcessTree(tree, includeDetails)
		data := map[string]any{"processes": items, "tree": tree}
		if note != "" {
			data["note"] = note
			lines = append(lines, note)
		}
		return data, lines, nil
	}

	entries, total, serr := procinfo.Snapshot(ctx, procinfo.SnapshotOptions{
		IncludeDetails: includeDetails,
		Want:           parsed.wants,
	})
	if serr != nil {
		return nil, nil, serr
	}
	items := make([]queryProcess, len(entries))
	for i, e := range entries {
		items[i] = queryProcessFromEntry(e)
	}
	note := ""
	if includeDetails {
		beforeCount := len(items)
		unanswered := askProcessDetails(items)
		if parsed.cmdLine != "" {
			filtered := make([]queryProcess, 0, len(items))
			for _, item := range items {
				if procinfo.MatchCommandLine(item.CommandLine, parsed.cmdLine) {
					filtered = append(filtered, item)
				}
			}
			items = filtered
		}
		note = processDetailsNote(unanswered, beforeCount, queryElevated())
	}
	if parsed.hasLimit && len(items) > parsed.limit {
		items = items[:parsed.limit]
	}
	if parsed.details {
		fillGUIObjects(items)
	}
	var modulesErr, threadsErr error
	if parsed.modules {
		modulesErr = fillModules(ctx, items)
		if ctx.Err() != nil {
			return nil, nil, ctx.Err()
		}
	}
	if parsed.threads {
		threadsErr = fillThreads(ctx, items)
		if ctx.Err() != nil {
			return nil, nil, ctx.Err()
		}
	}
	number("total", total)
	number("matched", len(items))
	var lines []string
	if parsed.cmdLine != "" {
		lines = formatQueryProcessSearch(items)
		for _, item := range items {
			if parsed.modules {
				lines = append(lines, fmt.Sprintf("modules of %d %s:", item.PID, item.Name))
				lines = append(lines, formatQueryModules(item)...)
			}
			if parsed.threads {
				lines = append(lines, fmt.Sprintf("threads of %d %s:", item.PID, item.Name))
				lines = append(lines, formatQueryThreads(item)...)
			}
		}
	} else {
		lines = []string{fmt.Sprintf("%d processes", len(items))}
		for _, item := range items {
			lines = append(lines, fmt.Sprintf("%6d  %s", item.PID, item.Name))
			if parsed.details {
				lines = append(lines, formatQueryProcessFigures(item))
			}
			if parsed.modules {
				lines = append(lines, formatQueryModules(item)...)
			}
			if parsed.threads {
				lines = append(lines, formatQueryThreads(item)...)
			}
		}
	}
	data := map[string]any{"processes": items}
	if note != "" {
		data["note"] = note
		lines = append(lines, note)
	}
	return data, lines, cmp.Or(modulesErr, threadsErr)
}

type queryDrive struct {
	Root           string   `json:"root"`
	Type           string   `json:"type"`
	Status         string   `json:"status"`
	VolumeName     string   `json:"volumeName,omitempty"`
	FileSystem     string   `json:"fileSystem,omitempty"`
	TotalBytes     *uint64  `json:"totalBytes,omitempty"`
	FreeBytes      *uint64  `json:"freeBytes,omitempty"`
	AvailableBytes *uint64  `json:"availableBytes,omitempty"`
	UsagePercent   *float64 `json:"usagePercent,omitempty"`
	Message        string   `json:"message,omitempty"`
}

var querySetThreadErrorMode = queryKernel32.NewProc("SetThreadErrorMode")

func queryDrives(ctx context.Context, _ []string) (map[string]any, []string, error) {
	if err := querySetThreadErrorMode.Find(); err != nil {
		return nil, nil, fmt.Errorf("disable system media prompts: %w", err)
	}
	// Windows can otherwise show a system modal for an empty removable drive.
	runtime.LockOSThread()
	defer runtime.UnlockOSThread()
	var previousMode uint32
	ok, _, err := querySetThreadErrorMode.Call(windows.SEM_FAILCRITICALERRORS, uintptr(unsafe.Pointer(&previousMode)))
	if ok == 0 {
		return nil, nil, fmt.Errorf("disable system media prompts: %w", err)
	}
	defer querySetThreadErrorMode.Call(uintptr(previousMode), 0)

	mask, err := windows.GetLogicalDrives()
	if err != nil {
		return nil, nil, fmt.Errorf("list local drive letters: %w", err)
	}
	items := make([]queryDrive, 0)
	lines := []string{"Local drives"}
	readyCount := 0
	var causes causeKeeper
	for i := uint(0); i < 26; i++ {
		if ctx.Err() != nil {
			return nil, nil, ctx.Err()
		}
		if mask&(1<<i) == 0 {
			continue
		}
		root := []uint16{uint16('A' + i), ':', '\\', 0}
		kind := windows.GetDriveType(&root[0])
		if kind == windows.DRIVE_REMOTE {
			continue
		}
		typeName := "unknown"
		switch kind {
		case windows.DRIVE_FIXED:
			typeName = "fixed"
		case windows.DRIVE_REMOVABLE:
			typeName = "removable"
		case windows.DRIVE_CDROM:
			typeName = "optical"
		case windows.DRIVE_RAMDISK:
			typeName = "ramdisk"
		}
		drive := queryDrive{Root: windows.UTF16ToString(root), Type: typeName, Status: "ready"}
		var available, total, totalFree uint64
		err := windows.GetDiskFreeSpaceEx(&root[0], &available, &total, &totalFree)
		if err == nil {
			readyCount++
			drive.AvailableBytes = &available
			drive.TotalBytes = &total
			drive.FreeBytes = &totalFree
			freeForUsage := totalFree
			if freeForUsage > total && available <= total {
				freeForUsage = available
			}
			usage := usagePercent(total, freeForUsage)
			drive.UsagePercent = &usage

			var volName, fsName [windows.MAX_PATH]uint16
			var serialNumber, maxComponentLen, fsFlags uint32
			if volErr := windows.GetVolumeInformation(&root[0], &volName[0], uint32(len(volName)),
				&serialNumber, &maxComponentLen, &fsFlags, &fsName[0], uint32(len(fsName))); volErr == nil {
				drive.VolumeName = windows.UTF16ToString(volName[:])
				drive.FileSystem = windows.UTF16ToString(fsName[:])
			}

			meta := make([]string, 0, 2)
			if drive.VolumeName != "" {
				meta = append(meta, drive.VolumeName)
			}
			if drive.FileSystem != "" {
				meta = append(meta, drive.FileSystem)
			}
			metaPart := ""
			if len(meta) > 0 {
				metaPart = " (" + strings.Join(meta, ", ") + ")"
			}
			lines = append(lines, fmt.Sprintf("%s %s%s: %d bytes available of %d (%.1f%% used)",
				drive.Root, drive.Type, metaPart, available, total, usage))
		} else {
			drive.Status, drive.Message = "unavailable", err.Error()
			if (kind == windows.DRIVE_REMOVABLE || kind == windows.DRIVE_CDROM) &&
				(errors.Is(err, windows.ERROR_NOT_READY) || errors.Is(err, windows.ERROR_NO_MEDIA_IN_DRIVE)) {
				drive.Status = "no-media"
			} else {
				causes.keep(err)
			}
			lines = append(lines, fmt.Sprintf("%s %s: %s", drive.Root, drive.Type, drive.Message))
		}
		items = append(items, drive)
	}
	runNumber("total", len(items))
	runNumber("matched", len(items))
	runNumber("ready", readyCount)
	data := map[string]any{"drives": items, "incomplete": causes.get() != nil}
	if causes.get() != nil {
		return data, lines, causes.classify(errors.New("one or more local drives could not be queried"))
	}
	return data, lines, nil
}
