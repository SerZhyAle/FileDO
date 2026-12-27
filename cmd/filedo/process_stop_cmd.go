//go:build windows

package main

import (
	"context"
	"errors"
	"fmt"
	"os"
	"strconv"
	"strings"
	"time"

	"filedo/procinfo"
	"filedo/procstop"
)

const (
	processStopUsage    = "Expected: filedo process stop --pid <N>.. (--name <exe>.. | --started <rfc3339>) [--path-under <dir>..] [--cmdline-contains <text>] [--tree] [--force] [--wait [<dur>]] [--settle <dur>] [--allow-missing] [--dry-run] [--json]"
	processStopBareWait = 5 * time.Second
)

var processStopValueOptions = map[string]bool{
	"--pid":     true,
	"--name":    true,
	"--started": true,
	"--settle":  true,
	// scope
	"--path-under":       true,
	"--cmdline-contains": true,
	// process watch
	"--interval":        true,
	"--duration":        true,
	"--max-working-set": true,
	"--max-private":     true,
	"--max-handles":     true,
	"--max-growth":      true,
	"--samples":         true,
}

type processStopArgs struct {
	pid                 uint32
	hasPID              bool
	pids                []uint32
	name                string
	names               []string
	startedAt           time.Time
	startedHasSubsecond bool
	tree                bool
	force               bool
	wait                time.Duration
	settle              time.Duration
	hasSettle           bool
	allowMissing        bool
	pathUnder           []string
	cmdlineContains     string
}

func (a processStopArgs) scoped() bool {
	return len(a.pathUnder) > 0 || a.cmdlineContains != ""
}

type processStopItemResult struct {
	PID    uint32 `json:"pid"`
	Name   string `json:"name"`
	Path   string `json:"path"`
	Status string `json:"status"`
	Method string `json:"method,omitempty"`
	Error  string `json:"error,omitempty"`
}

// stripProcessNoHist drops bare nohist / no_history tokens while preserving
// values of processStopValueOptions (and --wait when followed by a non-flag value).
func stripProcessNoHist(args []string) ([]string, bool) {
	out := make([]string, 0, len(args))
	endOpts := false
	sawNoHist := false
	for i := 0; i < len(args); i++ {
		tok := args[i]
		if !endOpts && tok == "--" {
			endOpts = true
			out = append(out, tok)
			continue
		}
		if !endOpts {
			if isNoHistToken(tok) {
				sawNoHist = true
				continue
			}
			lower := strings.ToLower(tok)
			if lower == "--wait" && i+1 < len(args) && !strings.HasPrefix(args[i+1], "-") && !isNoHistToken(args[i+1]) {
				out = append(out, tok, args[i+1])
				i++
				continue
			}
			if processStopValueOptions[lower] && i+1 < len(args) {
				out = append(out, tok, args[i+1])
				i++
				continue
			}
		}
		out = append(out, tok)
	}
	return out, sawNoHist
}

// parseProcessStopArgs parses `process stop` flags supporting both --opt val
// and --opt=val. --dry-run is handled globally by extractDryRunFlags (isDryRun()).
func parseProcessStopArgs(args []string) (processStopArgs, error) {
	var parsed processStopArgs
	seen := map[string]bool{}
	seenPositionalPID := false
	seenPID := map[uint32]bool{}
	seenName := map[string]bool{}
	addPID := func(n uint32) {
		if !parsed.hasPID {
			parsed.hasPID = true
			parsed.pid = n
		}
		if !seenPID[n] {
			seenPID[n] = true
			parsed.pids = append(parsed.pids, n)
		}
	}
	addName := func(val string) {
		if parsed.name == "" {
			parsed.name = val
		}
		low := strings.ToLower(val)
		if !seenName[low] {
			seenName[low] = true
			parsed.names = append(parsed.names, val)
		}
	}
	for i := 0; i < len(args); i++ {
		if isAllASCIIDigits(args[i]) {
			if seenPositionalPID || seen["--pid"] {
				return parsed, exitClassf(10, "duplicate option --pid. %s", processStopUsage)
			}
			seenPositionalPID = true
			seen["--pid"] = true
			n, perr := strconv.ParseUint(args[i], 10, 32)
			if perr != nil || n == 0 {
				return parsed, exitClassf(10, "--pid must be a positive integer. %s", processStopUsage)
			}
			addPID(uint32(n))
			continue
		}
		key, inlineVal, hasEq := splitFlagToken(args[i])
		if key == "--pid" && seenPositionalPID {
			return parsed, exitClassf(10, "duplicate option --pid. %s", processStopUsage)
		}
		if key != "--pid" && key != "--name" && key != "--path-under" && seen[key] {
			return parsed, exitClassf(10, "duplicate option %s. %s", key, processStopUsage)
		}
		seen[key] = true
		switch key {
		case "--tree":
			if hasEq {
				return parsed, exitClassf(10, "%s does not take a value. %s", key, processStopUsage)
			}
			parsed.tree = true
		case "--force":
			if hasEq {
				return parsed, exitClassf(10, "%s does not take a value. %s", key, processStopUsage)
			}
			parsed.force = true
		case "--allow-missing":
			if hasEq {
				return parsed, exitClassf(10, "%s does not take a value. %s", key, processStopUsage)
			}
			parsed.allowMissing = true
		case "--pid":
			val, err := consumeFlagValue(args, &i, key, inlineVal, hasEq)
			if err != nil {
				return parsed, err
			}
			n, perr := strconv.ParseUint(strings.TrimSpace(val), 10, 32)
			if perr != nil || n == 0 {
				return parsed, exitClassf(10, "--pid must be a positive integer. %s", processStopUsage)
			}
			addPID(uint32(n))
		case "--name":
			val, err := consumeFlagValue(args, &i, key, inlineVal, hasEq)
			if err != nil {
				return parsed, err
			}
			val = strings.TrimSpace(val)
			if val == "" {
				return parsed, exitClassf(10, "--name requires a non-empty executable name. %s", processStopUsage)
			}
			addName(val)
		case "--path-under":
			val, err := consumeFlagValue(args, &i, key, inlineVal, hasEq)
			if err != nil {
				return parsed, err
			}
			dir, derr := procstop.NormalizeScopeDir(val)
			if derr != nil {
				return parsed, exitClassf(10, "--path-under: %v. %s", derr, processStopUsage)
			}
			parsed.pathUnder = append(parsed.pathUnder, dir)
		case "--cmdline-contains":
			val, err := consumeFlagValue(args, &i, key, inlineVal, hasEq)
			if err != nil {
				return parsed, err
			}
			if strings.TrimSpace(val) == "" {
				return parsed, exitClassf(10, "--cmdline-contains requires a non-empty text. %s", processStopUsage)
			}
			parsed.cmdlineContains = val
		case "--started":
			val, err := consumeFlagValue(args, &i, key, inlineVal, hasEq)
			if err != nil {
				return parsed, err
			}
			val = strings.TrimSpace(val)
			ts, terr := time.Parse(time.RFC3339Nano, val)
			if terr != nil {
				return parsed, exitClassf(10, "--started must be an RFC3339 timestamp (%v). %s", terr, processStopUsage)
			}
			parsed.startedAt = ts.UTC()
			parsed.startedHasSubsecond = strings.Contains(val, ".")
		case "--wait":
			if hasEq {
				d, derr := time.ParseDuration(strings.TrimSpace(inlineVal))
				if derr != nil || d < procstop.MinWait || d > procstop.MaxWait {
					return parsed, exitClassf(10, "--wait must be a duration between %s and %s. %s", procstop.MinWait, procstop.MaxWait, processStopUsage)
				}
				parsed.wait = d
			} else if i+1 < len(args) && !strings.HasPrefix(args[i+1], "-") && !isNoHistToken(args[i+1]) {
				i++
				d, derr := time.ParseDuration(strings.TrimSpace(args[i]))
				if derr != nil || d < procstop.MinWait || d > procstop.MaxWait {
					return parsed, exitClassf(10, "--wait must be a duration between %s and %s. %s", procstop.MinWait, procstop.MaxWait, processStopUsage)
				}
				parsed.wait = d
			} else {
				parsed.wait = processStopBareWait
			}
		case "--settle":
			val, err := consumeFlagValue(args, &i, key, inlineVal, hasEq)
			if err != nil {
				return parsed, err
			}
			d, derr := time.ParseDuration(strings.TrimSpace(val))
			if derr != nil || d < 0 || d > procstop.MaxWait {
				return parsed, exitClassf(10, "--settle must be a duration between 0 and %s. %s", procstop.MaxWait, processStopUsage)
			}
			parsed.settle = d
			parsed.hasSettle = true
		default:
			return parsed, exitClassf(10, "unknown argument %q. %s", args[i], processStopUsage)
		}
	}
	return parsed, nil
}

func nonNilProcStopEntries(in []procstop.Entry) []procstop.Entry {
	if in == nil {
		return []procstop.Entry{}
	}
	return in
}

func sleepProcessStopSettle(ctx context.Context, d time.Duration) (time.Duration, bool) {
	if d <= 0 {
		return 0, false
	}
	start := time.Now()
	timer := time.NewTimer(d)
	defer timer.Stop()
	ticker := time.NewTicker(25 * time.Millisecond)
	defer ticker.Stop()
	for {
		if ctx.Err() != nil || inspectStopped() {
			return time.Since(start), true
		}
		select {
		case <-ctx.Done():
			return time.Since(start), true
		case <-timer.C:
			return time.Since(start), false
		case <-ticker.C:
		}
	}
}

// processStopCandidates lists the running processes with one of the names. This
// process is left out: its own command line repeats the --cmdline-contains text.
func processStopCandidates(ctx context.Context, names []string) ([]uint32, map[uint32]string, error) {
	self := uint32(os.Getpid())
	entries, _, err := procinfo.Snapshot(ctx, procinfo.SnapshotOptions{
		Want: func(pid uint32, name string) bool {
			return pid != 0 && pid != self && procstop.CheckIdentityAny(procstop.Identity{PID: pid, Name: name}, names, time.Time{}, false) == nil
		},
	})
	if err != nil {
		return nil, nil, err
	}
	pids := make([]uint32, 0, len(entries))
	byPID := make(map[uint32]string, len(entries))
	for _, e := range entries {
		pids = append(pids, e.PID)
		byPID[e.PID] = e.Name
	}
	return pids, byPID, nil
}

func findProcStopEntry(entries []procstop.Entry, pid uint32) (procstop.Entry, bool) {
	for _, e := range entries {
		if e.PID == pid {
			return e, true
		}
	}
	return procstop.Entry{}, false
}

func classifyProcessStopItem(pid uint32, res *procstop.Result, stopErr error) processStopItemResult {
	item := processStopItemResult{
		PID:  pid,
		Name: res.Target.Name,
		Path: res.Target.Path,
	}
	if stopErr != nil {
		switch {
		case errors.Is(stopErr, procstop.ErrOutsidePath):
			item.Status = "skipped-path"
			item.Error = stopErr.Error()
		case errors.Is(stopErr, procstop.ErrCmdlineMismatch):
			item.Status = "skipped-cmdline"
			item.Error = stopErr.Error()
		case errors.Is(stopErr, procstop.ErrNotFound):
			item.Status = "already-gone"
			item.Error = stopErr.Error()
		case errors.Is(stopErr, procstop.ErrRefusedSelf),
			errors.Is(stopErr, procstop.ErrRefusedSystem),
			errors.Is(stopErr, procstop.ErrRefusedOtherUser),
			errors.Is(stopErr, procstop.ErrIdentityMismatch):
			item.Status = "refused"
			item.Error = stopErr.Error()
		default:
			item.Status = "failed"
			item.Error = stopErr.Error()
		}
		return item
	}
	if res.DryRun {
		item.Status = "planned"
		if e, ok := findProcStopEntry(res.Planned, pid); ok {
			item.Method = e.Method
		}
		return item
	}
	if len(res.StillRunning) > 0 {
		item.Status = "failed"
		if e, ok := findProcStopEntry(res.StillRunning, pid); ok {
			item.Error = e.Reason
		} else {
			item.Error = fmt.Sprintf("%d process(es) still running; pass --force for a hard stop", len(res.StillRunning))
		}
		return item
	}
	if len(res.Refused) > 0 {
		item.Status = "failed"
		item.Error = fmt.Sprintf("refused to stop %d process(es) in tree", len(res.Refused))
		return item
	}
	if e, ok := findProcStopEntry(res.Stopped, pid); ok {
		item.Status = "stopped"
		item.Method = e.Method
		return item
	}
	if e, ok := findProcStopEntry(res.AlreadyGone, pid); ok {
		item.Status = "already-gone"
		item.Method = e.Method
		if e.Reason != "" {
			item.Error = e.Reason
		}
		return item
	}
	if len(res.Stopped) > 0 {
		item.Status = "stopped"
		return item
	}
	item.Status = "already-gone"
	return item
}

func joinPIDList(pids []uint32) string {
	parts := make([]string, len(pids))
	for i, p := range pids {
		parts[i] = strconv.FormatUint(uint64(p), 10)
	}
	return strings.Join(parts, ", ")
}

func formatProcessStopEntries(label string, items []procstop.Entry) []string {
	if len(items) == 0 {
		return nil
	}
	lines := []string{fmt.Sprintf("%s (%d):", label, len(items))}
	for _, e := range items {
		name := e.Name
		if name == "" {
			name = "(unknown)"
		}
		extra := e.Method
		if e.Reason != "" {
			if extra != "" {
				extra += " - " + e.Reason
			} else {
				extra = e.Reason
			}
		}
		if e.HasWindow {
			if extra != "" {
				extra += ", has window"
			} else {
				extra = "has window"
			}
		}
		if extra != "" {
			lines = append(lines, fmt.Sprintf("  %6d  %-24s  %s", e.PID, name, extra))
		} else {
			lines = append(lines, fmt.Sprintf("  %6d  %s", e.PID, name))
		}
	}
	return lines
}

func handleProcessCommand(args []string, hl *HistoryLogger) error {
	args, sawNoHist := stripProcessNoHist(args)
	if sawNoHist && hl != nil {
		hl.enabled = false
	}
	if len(args) == 1 && (strings.EqualFold(args[0], "help") || isHelpWord(args[0])) {
		if hl != nil {
			hl.enabled = false
		}
		if !pendingRunModes.IsDefault() {
			err := validateRunModes("process", pendingRunModes)
			beginRun(runActs, "process", "", append([]string{"process"}, args...))
			return err
		}
		if jsonOutputMode {
			found, err := recordHelpQueryJSON([]string{"process", "stop"}, append([]string{"process"}, args...))
			if err != nil {
				return err
			}
			if !found {
				return exitClassf(10, "process help is unavailable. %s", processStopUsage)
			}
			return nil
		}
		if text, ok := renderHelpForQuery([]string{"process", "stop"}); ok {
			fmt.Println(text)
			return nil
		}
		fmt.Println(processStopUsage)
		return nil
	}

	if len(args) == 2 && strings.EqualFold(args[0], "watch") && (strings.EqualFold(args[1], "help") || isHelpWord(args[1])) {
		if hl != nil {
			hl.enabled = false
		}
		if jsonOutputMode {
			_, err := recordHelpQueryJSON([]string{"process", "watch"}, append([]string{"process"}, args...))
			return err
		}
		if text, ok := renderHelpForQuery([]string{"process", "watch"}); ok {
			fmt.Println(text)
			return nil
		}
		fmt.Println(processWatchUsage)
		return nil
	}

	sub := ""
	if len(args) > 0 {
		sub = strings.ToLower(args[0])
	}
	command := strings.TrimSpace("process " + sub)
	hl.SetCommand("process", sub, command)
	kind := runActs
	if sub == "watch" {
		kind = runJudges
	}
	beginRun(kind, command, "", append([]string{"process"}, args...))
	if perr := refusePlanOutUnsupported(command); perr != nil {
		return perr
	}
	restoreModes, rmErr := applyPendingRunModes(command)
	if rmErr != nil {
		return rmErr
	}
	defer restoreModes()
	if sub == "watch" {
		return handleProcessWatch(args[1:])
	}
	if sub != "stop" {
		return exitClassf(10, "Unknown process subcommand %q. %s. %s", sub, processStopUsage, processWatchUsage)
	}

	parsed, err := parseProcessStopArgs(args[1:])
	if err != nil {
		return err
	}
	ctx := inspectContext()
	if ctx.Err() != nil {
		return nil
	}

	// Refuse stopping by name alone: list matching running processes and stop none.
	if len(parsed.pids) == 0 && len(parsed.names) > 0 && !parsed.scoped() {
		matches := make([]queryProcess, 0)
		seenMatch := map[uint32]bool{}
		var firstSnapErr error
		for _, name := range parsed.names {
			entries, _, snapErr := procinfo.Snapshot(ctx, procinfo.SnapshotOptions{
				IncludeDetails: true,
				NameFilter:     name,
			})
			if ctx.Err() != nil {
				return nil
			}
			if snapErr != nil {
				if firstSnapErr == nil {
					firstSnapErr = snapErr
				}
				continue
			}
			for _, e := range entries {
				if !seenMatch[e.PID] {
					seenMatch[e.PID] = true
					matches = append(matches, queryProcessFromEntry(e))
				}
			}
		}
		if len(matches) > 0 {
			askProcessDetails(matches)
		}
		data := map[string]any{
			"dryRun":  isDryRun(),
			"matches": matches,
		}
		if firstSnapErr != nil {
			data["snapshotError"] = firstSnapErr.Error()
		}
		runNumber("matches", len(matches))
		runSetData(data)
		summary := fmt.Sprintf("refusing to stop by name alone (%d matching process(es) found); specify --pid <N> along with --name or --started", len(matches))
		runSummary(summary)
		if !jsonOutputMode {
			fmt.Println(summary)
			if firstSnapErr != nil {
				fmt.Printf("Warning: could not list running matches: %v\n", firstSnapErr)
			}
			for _, line := range formatQueryProcessSearch(matches)[1:] {
				fmt.Println(line)
			}
		}
		return exitClassf(10, "%s", summary)
	}

	// A name with a scope guard selects its own targets.
	byName := len(parsed.pids) == 0 && len(parsed.names) > 0
	if byName && !parsed.startedAt.IsZero() {
		return exitClassf(10, "--started can only be used with a single --pid")
	}
	if len(parsed.pids) == 0 && !byName {
		return exitClassf(10, "process stop requires --pid <N> and at least one identity guard (--name <exe> or --started <rfc3339>)")
	}
	if len(parsed.names) == 0 && parsed.startedAt.IsZero() {
		return exitClassf(10, "process stop requires --name <exe> or --started <rfc3339> alongside --pid <N> to guard against PID reuse")
	}
	if len(parsed.pids) > 1 && !parsed.startedAt.IsZero() {
		return exitClassf(10, "--started can only be used with a single --pid; use --name <exe>.. for multiple PIDs")
	}

	targets := parsed.pids
	targetNames := map[uint32]string{}
	if byName {
		var snapErr error
		targets, targetNames, snapErr = processStopCandidates(ctx, parsed.names)
		if ctx.Err() != nil {
			return nil
		}
		if snapErr != nil {
			return fmt.Errorf("process stop: list processes: %w", snapErr)
		}
	}

	dryRun := isDryRun()
	planned := []procstop.Entry{}
	stopped := []procstop.Entry{}
	alreadyGone := []procstop.Entry{}
	stillRunning := []procstop.Entry{}
	refused := []procstop.Entry{}
	results := make([]processStopItemResult, 0, len(targets))
	handled := map[uint32]bool{} // taken by the tree of an earlier target
	inScope := 0
	var primaryTarget procstop.Identity
	var singleErr error
	var missingTargetPIDs []uint32
	var problemDescs []string

	for idx, pid := range targets {
		if ctx.Err() != nil {
			break
		}
		if byName && handled[pid] {
			continue
		}
		req := procstop.Request{
			PID:                 pid,
			ExpectedNames:       parsed.names,
			ExpectedStartedAt:   parsed.startedAt,
			StartedHasSubsecond: parsed.startedHasSubsecond,
			Tree:                parsed.tree,
			Force:               parsed.force,
			Wait:                parsed.wait,
			DryRun:              dryRun,
			PathUnder:           parsed.pathUnder,
			CmdlineContains:     parsed.cmdlineContains,
		}
		res, stopErr := procstop.Stop(ctx, req)
		if res == nil {
			res = &procstop.Result{DryRun: dryRun, Target: procstop.Identity{PID: pid}}
		}
		if idx == 0 {
			primaryTarget = res.Target
			singleErr = stopErr
		}
		planned = append(planned, res.Planned...)
		stopped = append(stopped, res.Stopped...)
		alreadyGone = append(alreadyGone, res.AlreadyGone...)
		stillRunning = append(stillRunning, res.StillRunning...)
		refused = append(refused, res.Refused...)

		item := classifyProcessStopItem(pid, res, stopErr)
		if item.Name == "" {
			item.Name = targetNames[pid]
		}
		results = append(results, item)
		for _, list := range [][]procstop.Entry{res.Planned, res.Stopped} {
			for _, e := range list {
				handled[e.PID] = true
			}
		}

		if errors.Is(stopErr, procstop.ErrOutsidePath) || errors.Is(stopErr, procstop.ErrCmdlineMismatch) {
			continue // spared on purpose, not a problem
		}
		// A name that has ended meanwhile showed neither path nor command line.
		if !byName || !errors.Is(stopErr, procstop.ErrNotFound) {
			inScope++
		}

		if errors.Is(stopErr, procstop.ErrNotFound) {
			missingTargetPIDs = append(missingTargetPIDs, pid)
			// A process found by name that has ended meanwhile is what was asked.
			if !parsed.allowMissing && !byName {
				problemDescs = append(problemDescs, fmt.Sprintf("%d (already-gone)", pid))
			}
		} else if stopErr != nil || (byName && len(res.Refused) > 0) || (!dryRun && (item.Status == "failed" || item.Status == "refused")) {
			problemDescs = append(problemDescs, fmt.Sprintf("%d (%s)", pid, item.Status))
		}
	}

	var settled time.Duration
	settleRan := false
	settleCanceled := false
	shouldSettle := !dryRun && parsed.settle > 0 && ctx.Err() == nil &&
		(len(stopped) > 0 || (parsed.allowMissing && len(alreadyGone) > 0)) &&
		!(len(parsed.pids) == 1 && singleErr != nil && !(parsed.allowMissing && errors.Is(singleErr, procstop.ErrNotFound)))
	if shouldSettle {
		settled, settleCanceled = sleepProcessStopSettle(ctx, parsed.settle)
		settleRan = true
	}

	data := map[string]any{
		"dryRun":       dryRun,
		"target":       primaryTarget,
		"planned":      nonNilProcStopEntries(planned),
		"stopped":      nonNilProcStopEntries(stopped),
		"alreadyGone":  nonNilProcStopEntries(alreadyGone),
		"stillRunning": nonNilProcStopEntries(stillRunning),
		"refused":      nonNilProcStopEntries(refused),
		"results":      results,
	}
	if settleRan {
		data["settleMs"] = settled.Milliseconds()
	}

	runNumber("planned", len(planned))
	runNumber("stopped", len(stopped))
	runNumber("alreadyGone", len(alreadyGone))
	runNumber("stillRunning", len(stillRunning))
	runNumber("refused", len(refused))
	runSetData(data)

	if !jsonOutputMode {
		var lines []string
		if dryRun {
			lines = append(lines, fmt.Sprintf("Dry run: %d process(es) planned, nothing stopped", len(planned)))
		}
		lines = append(lines, formatProcessStopEntries("Planned", planned)...)
		lines = append(lines, formatProcessStopEntries("Stopped", stopped)...)
		lines = append(lines, formatProcessStopEntries("Already gone", alreadyGone)...)
		lines = append(lines, formatProcessStopEntries("Still running", stillRunning)...)
		lines = append(lines, formatProcessStopEntries("Refused", refused)...)
		for _, item := range results {
			if strings.HasPrefix(item.Status, "skipped-") {
				lines = append(lines, fmt.Sprintf("  %6d  %-24s  %s - %s", item.PID, item.Name, item.Status, item.Error))
			}
		}
		if len(parsed.pids) > 1 || byName {
			for _, item := range results {
				if item.Status == "refused" || item.Status == "failed" {
					if item.Error != "" {
						lines = append(lines, fmt.Sprintf("  %6d  %-24s  %s - %s", item.PID, item.Name, item.Status, item.Error))
					} else {
						lines = append(lines, fmt.Sprintf("  %6d  %-24s  %s", item.PID, item.Name, item.Status))
					}
				}
			}
		}
		for _, line := range lines {
			fmt.Println(line)
		}
	}

	if settleCanceled || ctx.Err() != nil {
		return nil
	}

	if parsed.scoped() && inScope == 0 {
		if parsed.allowMissing {
			runSummary(fmt.Sprintf("no matching process in the requested scope, %d spared", len(results)))
			return nil
		}
		msg := fmt.Sprintf("no matching process in the requested scope (%d spared)", len(results))
		runSummary(msg)
		runNext(outcomeNext{Hint: queryMissingHints["process stop"]})
		return exitClassf(11, "%s", msg)
	}

	if len(parsed.pids) == 1 {
		pid := parsed.pids[0]
		if singleErr != nil {
			switch {
			case errors.Is(singleErr, procstop.ErrInvalidRequest):
				return exitClassf(10, "%v", singleErr)
			case errors.Is(singleErr, procstop.ErrNotFound):
				if parsed.allowMissing {
					runSummary(fmt.Sprintf("stopped %d process(es), %d already gone", len(stopped), len(alreadyGone)))
					return nil
				}
				runSummary(fmt.Sprintf("PID %d not found or already exited", pid))
				runNext(outcomeNext{Hint: queryMissingHints["process stop"]})
				return exitClassf(11, "%v", singleErr)
			case errors.Is(singleErr, procstop.ErrRefusedSelf),
				errors.Is(singleErr, procstop.ErrRefusedSystem),
				errors.Is(singleErr, procstop.ErrRefusedOtherUser):
				runSummary(singleErr.Error())
				return exitClassf(12, "%v", singleErr)
			case errors.Is(singleErr, procstop.ErrIdentityMismatch):
				runSummary(singleErr.Error())
				reason := reasonNameMismatch
				var mismatch *procstop.MismatchError
				if errors.As(singleErr, &mismatch) && mismatch.Guard == procstop.GuardStarted {
					reason = reasonStartTimeMismatch
				}
				return &jsonRefusalError{code: 12, reason: reason, err: singleErr}
			default:
				return singleErr
			}
		}
		if dryRun {
			runSummary(fmt.Sprintf("dry run: %d planned, %d refused", len(planned), len(refused)))
			return nil
		}
		if len(refused) > 0 {
			msg := fmt.Sprintf("refused to stop %d process(es) in tree", len(refused))
			runSummary(msg)
			return defectf("%s", msg)
		}
		if len(stillRunning) > 0 {
			msg := fmt.Sprintf("%d process(es) still running; pass --force for a hard stop", len(stillRunning))
			runSummary(msg)
			return defectf("%s", msg)
		}
		runSummary(fmt.Sprintf("stopped %d process(es), %d already gone", len(stopped), len(alreadyGone)))
		return nil
	}

	if len(problemDescs) == 0 {
		if dryRun {
			runSummary(fmt.Sprintf("dry run: %d planned, %d already gone, %d refused", len(planned), len(alreadyGone), len(refused)))
			return nil
		}
		runSummary(fmt.Sprintf("stopped %d process(es), %d already gone", len(stopped), len(alreadyGone)))
		return nil
	}
	if !parsed.allowMissing && len(parsed.pids) > 0 && len(missingTargetPIDs) == len(parsed.pids) {
		list := joinPIDList(missingTargetPIDs)
		runSummary(fmt.Sprintf("PID(s) not found or already exited: %s", list))
		runNext(outcomeNext{Hint: queryMissingHints["process stop"]})
		return exitClassf(11, "PID(s) not found or already exited: %s", list)
	}
	msg := fmt.Sprintf("process stop failed for PID(s): %s", strings.Join(problemDescs, ", "))
	runSummary(msg)
	return defectf("%s", msg)
}
