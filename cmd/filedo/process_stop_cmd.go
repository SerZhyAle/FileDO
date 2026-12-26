//go:build windows

package main

import (
	"errors"
	"fmt"
	"strconv"
	"strings"
	"time"

	"filedo/procinfo"
	"filedo/procstop"
)

const processStopUsage = "Expected: filedo process stop --pid <N> (--name <exe> | --started <rfc3339>) [--tree] [--force] [--wait <dur>] [--dry-run] [--json]"

var processStopValueOptions = map[string]bool{
	"--pid":     true,
	"--name":    true,
	"--started": true,
	"--wait":    true,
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
	name                string
	startedAt           time.Time
	startedHasSubsecond bool
	tree                bool
	force               bool
	wait                time.Duration
}

// stripProcessNoHist drops bare nohist / no_history tokens while preserving
// values of processStopValueOptions.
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
			if processStopValueOptions[strings.ToLower(tok)] && i+1 < len(args) {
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
	for i := 0; i < len(args); i++ {
		key, inlineVal, hasEq := splitFlagToken(args[i])
		if seen[key] {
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
		case "--pid":
			val, err := consumeFlagValue(args, &i, key, inlineVal, hasEq)
			if err != nil {
				return parsed, err
			}
			n, perr := strconv.ParseUint(strings.TrimSpace(val), 10, 32)
			if perr != nil || n == 0 {
				return parsed, exitClassf(10, "--pid must be a positive integer. %s", processStopUsage)
			}
			parsed.pid, parsed.hasPID = uint32(n), true
		case "--name":
			val, err := consumeFlagValue(args, &i, key, inlineVal, hasEq)
			if err != nil {
				return parsed, err
			}
			val = strings.TrimSpace(val)
			if val == "" {
				return parsed, exitClassf(10, "--name requires a non-empty executable name. %s", processStopUsage)
			}
			parsed.name = val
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
			val, err := consumeFlagValue(args, &i, key, inlineVal, hasEq)
			if err != nil {
				return parsed, err
			}
			d, derr := time.ParseDuration(strings.TrimSpace(val))
			if derr != nil || d < procstop.MinWait || d > procstop.MaxWait {
				return parsed, exitClassf(10, "--wait must be a duration between %s and %s. %s", procstop.MinWait, procstop.MaxWait, processStopUsage)
			}
			parsed.wait = d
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
	if !parsed.hasPID && parsed.name != "" {
		entries, _, snapErr := procinfo.Snapshot(ctx, procinfo.SnapshotOptions{
			IncludeDetails: true,
			NameFilter:     parsed.name,
		})
		if ctx.Err() != nil {
			return nil
		}
		matches := make([]queryProcess, 0, len(entries))
		if snapErr == nil {
			for _, e := range entries {
				matches = append(matches, queryProcessFromEntry(e))
			}
			if len(matches) > 0 {
				askProcessDetails(matches)
			}
		}
		data := map[string]any{
			"dryRun":  isDryRun(),
			"matches": matches,
		}
		if snapErr != nil {
			data["snapshotError"] = snapErr.Error()
		}
		runNumber("matches", len(matches))
		runSetData(data)
		summary := fmt.Sprintf("refusing to stop by name alone (%d matching process(es) found); specify --pid <N> along with --name or --started", len(matches))
		runSummary(summary)
		if !jsonOutputMode {
			fmt.Println(summary)
			if snapErr != nil {
				fmt.Printf("Warning: could not list running matches: %v\n", snapErr)
			}
			for _, line := range formatQueryProcessSearch(matches)[1:] {
				fmt.Println(line)
			}
		}
		return exitClassf(10, "%s", summary)
	}

	if !parsed.hasPID {
		return exitClassf(10, "process stop requires --pid <N> and at least one identity guard (--name <exe> or --started <rfc3339>)")
	}
	if parsed.name == "" && parsed.startedAt.IsZero() {
		return exitClassf(10, "process stop requires --name <exe> or --started <rfc3339> alongside --pid <N> to guard against PID reuse")
	}

	req := procstop.Request{
		PID:                 parsed.pid,
		ExpectedName:        parsed.name,
		ExpectedStartedAt:   parsed.startedAt,
		StartedHasSubsecond: parsed.startedHasSubsecond,
		Tree:                parsed.tree,
		Force:               parsed.force,
		Wait:                parsed.wait,
		DryRun:              isDryRun(),
	}
	res, stopErr := procstop.Stop(ctx, req)
	if res == nil {
		res = &procstop.Result{DryRun: req.DryRun}
	}
	planned := nonNilProcStopEntries(res.Planned)
	stopped := nonNilProcStopEntries(res.Stopped)
	alreadyGone := nonNilProcStopEntries(res.AlreadyGone)
	stillRunning := nonNilProcStopEntries(res.StillRunning)
	refused := nonNilProcStopEntries(res.Refused)

	runNumber("planned", len(planned))
	runNumber("stopped", len(stopped))
	runNumber("alreadyGone", len(alreadyGone))
	runNumber("stillRunning", len(stillRunning))
	runNumber("refused", len(refused))
	runSetData(map[string]any{
		"dryRun":       res.DryRun,
		"target":       res.Target,
		"planned":      planned,
		"stopped":      stopped,
		"alreadyGone":  alreadyGone,
		"stillRunning": stillRunning,
		"refused":      refused,
	})

	if !jsonOutputMode {
		var lines []string
		if res.DryRun {
			lines = append(lines, fmt.Sprintf("Dry run: %d process(es) planned, nothing stopped", len(planned)))
		}
		lines = append(lines, formatProcessStopEntries("Planned", planned)...)
		lines = append(lines, formatProcessStopEntries("Stopped", stopped)...)
		lines = append(lines, formatProcessStopEntries("Already gone", alreadyGone)...)
		lines = append(lines, formatProcessStopEntries("Still running", stillRunning)...)
		lines = append(lines, formatProcessStopEntries("Refused", refused)...)
		for _, line := range lines {
			fmt.Println(line)
		}
	}

	if ctx.Err() != nil {
		return nil
	}
	if stopErr != nil {
		switch {
		case errors.Is(stopErr, procstop.ErrInvalidRequest):
			return exitClassf(10, "%v", stopErr)
		case errors.Is(stopErr, procstop.ErrNotFound):
			runSummary(fmt.Sprintf("PID %d not found or already exited", parsed.pid))
			runNext(outcomeNext{Hint: queryMissingHints["process stop"]})
			return exitClassf(11, "%v", stopErr)
		case errors.Is(stopErr, procstop.ErrRefusedSelf),
			errors.Is(stopErr, procstop.ErrRefusedSystem),
			errors.Is(stopErr, procstop.ErrRefusedOtherUser):
			runSummary(stopErr.Error())
			return exitClassf(12, "%v", stopErr)
		case errors.Is(stopErr, procstop.ErrIdentityMismatch):
			runSummary(stopErr.Error())
			reason := reasonNameMismatch
			var mismatch *procstop.MismatchError
			if errors.As(stopErr, &mismatch) && mismatch.Guard == procstop.GuardStarted {
				reason = reasonStartTimeMismatch
			}
			return &jsonRefusalError{code: 12, reason: reason, err: stopErr}
		default:
			return stopErr
		}
	}

	if res.DryRun {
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
