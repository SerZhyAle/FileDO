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
	"filedo/procwatch"
)

const processWatchUsage = "Expected: filedo process watch --pid <N>|--name <exe> [--tree] [--interval <dur>] [--duration <dur>] [--max-working-set <size>] [--max-private <size>] [--max-handles <N>] [--max-growth <size>/<time>] [--samples <file.csv|file.jsonl>] [--json]"

const processWatchDefaultInterval = time.Second

type processWatchArgs struct {
	name    string
	samples string
	config  procwatch.Config
}

func parseProcessWatchArgs(args []string) (processWatchArgs, error) {
	parsed := processWatchArgs{config: procwatch.Config{Interval: processWatchDefaultInterval}}
	cfg := &parsed.config
	bad := func(format string, a ...any) error {
		return exitClassf(10, "%s. %s", fmt.Sprintf(format, a...), processWatchUsage)
	}
	seen := map[string]bool{}
	for i := 0; i < len(args); i++ {
		key, inlineVal, hasEq := splitFlagToken(args[i])
		if seen[key] {
			return parsed, bad("duplicate option %s", key)
		}
		seen[key] = true
		// value reads the option's word; an empty one is refused.
		value := func() (string, error) {
			v, err := consumeFlagValue(args, &i, key, inlineVal, hasEq)
			if err != nil || strings.TrimSpace(v) == "" {
				return "", bad("%s requires a value", key)
			}
			return strings.TrimSpace(v), nil
		}
		duration := func() (time.Duration, error) {
			v, err := value()
			if err != nil {
				return 0, err
			}
			d, derr := time.ParseDuration(v)
			if derr != nil || d <= 0 {
				return 0, bad("%s must be a positive duration such as 500ms, 30s or 5m", key)
			}
			return d, nil
		}
		size := func() (*uint64, error) {
			v, err := value()
			if err != nil {
				return nil, err
			}
			n, serr := parseByteSize(v)
			if serr != nil || n <= 0 {
				return nil, bad("%s must be a positive size such as 500MB", key)
			}
			u := uint64(n)
			return &u, nil
		}
		var err error
		switch key {
		case "--tree":
			if hasEq {
				return parsed, bad("--tree does not take a value")
			}
			cfg.Tree = true
		case "--pid":
			var v string
			if v, err = value(); err != nil {
				return parsed, err
			}
			n, perr := strconv.ParseUint(v, 10, 32)
			if perr != nil || n == 0 {
				return parsed, bad("--pid must be a positive integer")
			}
			cfg.PID = uint32(n)
		case "--name":
			parsed.name, err = value()
		case "--samples":
			parsed.samples, err = value()
		case "--interval":
			cfg.Interval, err = duration()
		case "--duration":
			cfg.Duration, err = duration()
		case "--max-working-set":
			cfg.Budgets.MaxWorkingSet, err = size()
		case "--max-private":
			cfg.Budgets.MaxPrivate, err = size()
		case "--max-handles":
			var v string
			if v, err = value(); err != nil {
				return parsed, err
			}
			n, perr := strconv.ParseUint(v, 10, 64)
			if perr != nil || n == 0 {
				return parsed, bad("--max-handles must be a positive integer")
			}
			cfg.Budgets.MaxHandles = &n
		case "--max-growth":
			var v string
			if v, err = value(); err != nil {
				return parsed, err
			}
			growth, gerr := parseGrowthBudget(v)
			if gerr != nil {
				return parsed, bad("--max-growth must be <size>/<time> such as 1MB/10s")
			}
			cfg.Budgets.MaxGrowth = growth
		default:
			return parsed, bad("unknown argument %q", args[i])
		}
		if err != nil {
			return parsed, err
		}
	}
	if (cfg.PID == 0) == (parsed.name == "") {
		return parsed, bad("give exactly one of --pid and --name")
	}
	cfg.SamplePath = parsed.samples
	check := *cfg
	check.PID = 1 // the number of a --name watch is not known yet
	if err := check.Validate(); err != nil {
		return parsed, bad("%v", err)
	}
	return parsed, nil
}

// parseGrowthBudget reads "<size>/<time>"; a bare unit is one of it ("1MB/m").
func parseGrowthBudget(raw string) (*procwatch.Growth, error) {
	sizeWord, per, ok := strings.Cut(raw, "/")
	if !ok || per == "" {
		return nil, errors.New("no time")
	}
	n, err := parseByteSize(sizeWord)
	if err != nil {
		return nil, err
	}
	if per[0] < '0' || per[0] > '9' {
		per = "1" + per
	}
	d, err := time.ParseDuration(per)
	if err != nil || d <= 0 {
		return nil, errors.New("bad time")
	}
	return &procwatch.Growth{Bytes: uint64(n), Per: d}, nil
}

type processWatchMatch struct {
	PID       uint32 `json:"pid"`
	ParentPID uint32 `json:"parentPid"`
	Name      string `json:"name"`
	StartedAt string `json:"startedAt,omitempty"`
}

func handleProcessWatch(args []string) error {
	parsed, err := parseProcessWatchArgs(args)
	if err != nil {
		return err
	}
	if isDryRun() {
		return refuseDryRunOnReadOnly("process watch", "watching a process is read-only")
	}
	if parsed.samples != "" {
		if _, serr := os.Lstat(parsed.samples); serr == nil {
			return exitClassf(10, "--samples %s already exists; it is never replaced", parsed.samples)
		}
	}
	ctx := inspectContext()
	if ctx.Err() != nil {
		return nil
	}
	source := procwatch.System{}
	cfg := parsed.config
	if parsed.name != "" {
		if err := resolveWatchName(ctx, source, parsed.name, &cfg); err != nil {
			if ctx.Err() != nil {
				return nil
			}
			return err
		}
	}

	res, werr := procwatch.Run(ctx, source, cfg)
	if res == nil {
		if errors.Is(werr, procwatch.ErrNoProcess) {
			runSummary(werr.Error())
			return exitClassf(2, "%v", werr)
		}
		return werr
	}
	runNumber("samples", res.Samples)
	data := map[string]any{"watch": res}
	if parsed.samples != "" {
		data["samplesFile"] = parsed.samples
	}
	runSetData(data)
	summary := processWatchSummary(res)
	runSummary(summary)
	if !jsonOutputMode {
		for _, line := range formatProcessWatch(res) {
			fmt.Println(line)
		}
		fmt.Println(summary)
	}

	switch {
	case res.Verdict == procwatch.Exceeded:
		return defectf("%s", summary)
	case werr != nil:
		return werr
	case ctx.Err() != nil:
		return nil // finishRun records the caller stop
	case res.Verdict == procwatch.Unjudged:
		return exitClassf(2, "%s", summary)
	}
	return nil
}

// resolveWatchName takes the one process the name matches; several are listed
// and none is watched.
func resolveWatchName(ctx context.Context, source procwatch.Source, name string, cfg *procwatch.Config) error {
	all, err := source.Processes(ctx)
	if err != nil {
		return err
	}
	var matches []processWatchMatch
	var created int64
	for _, p := range all {
		if !procinfo.MatchName(p.Name, name) {
			continue
		}
		m := processWatchMatch{PID: p.PID, ParentPID: p.ParentPID, Name: p.Name}
		if p.CreatedUnixNano > 0 {
			m.StartedAt = time.Unix(0, p.CreatedUnixNano).UTC().Format(time.RFC3339)
		}
		matches, created = append(matches, m), p.CreatedUnixNano
	}
	switch len(matches) {
	case 1:
		cfg.PID, cfg.RootCreated = matches[0].PID, created
		return nil
	case 0:
		runSummary(fmt.Sprintf("no process named %s", name))
		return exitClassf(2, "no process named %s: %w", name, procwatch.ErrNoProcess)
	}
	summary := fmt.Sprintf("%d processes are named %s; nothing is watched, choose one with --pid", len(matches), name)
	runNumber("matches", len(matches))
	runSetData(map[string]any{"matches": matches})
	runSummary(summary)
	if !jsonOutputMode {
		for _, m := range matches {
			fmt.Printf("%6d  %-20s  %s\n", m.PID, m.StartedAt, m.Name)
		}
	}
	return exitClassf(10, "%s", summary)
}

// watchFigure writes one figure of a metric in its own unit.
func watchFigure(metric string, v float64) string {
	switch metric {
	case procwatch.MetricWorkingSet, procwatch.MetricPrivate, procwatch.MetricGrowth:
		sign := ""
		if v < 0 {
			sign, v = "-", -v
		}
		s := sign + formatBytes(uint64(v))
		if metric == procwatch.MetricGrowth {
			s += "/s"
		}
		return s
	}
	return strconv.FormatFloat(v, 'f', -1, 64)
}

func formatProcessWatch(res *procwatch.Result) []string {
	scope := ""
	if res.Tree {
		scope = " and its tree"
	}
	lines := []string{fmt.Sprintf("Watched PID %d %s%s: %d sample(s), ended: %s", res.PID, res.Name, scope, res.Samples, res.End)}
	s := res.Summary
	for _, row := range []struct {
		metric string
		stats  procwatch.Stats
	}{
		{procwatch.MetricWorkingSet, s.WorkingSetBytes},
		{procwatch.MetricPrivate, s.PrivateBytes},
		{procwatch.MetricHandles, s.Handles},
		{"threads", s.Threads},
		{"gdiObjects", s.GDIObjects},
		{"userObjects", s.UserObjects},
	} {
		st := row.stats
		if !st.Available {
			lines = append(lines, fmt.Sprintf("  %-16s unavailable (read in %d of %d samples)", row.metric, st.Samples, res.Samples))
			continue
		}
		f := func(v *float64) string { return watchFigure(row.metric, *v) }
		line := fmt.Sprintf("  %-16s min %s, median %s, p95 %s, peak %s, delta %s", row.metric, f(st.Min), f(st.Median), f(st.P95), f(st.Peak), f(st.Delta))
		if st.SlopePerSecond != nil {
			slope := strconv.FormatFloat(*st.SlopePerSecond, 'f', 2, 64) + "/s"
			if row.metric == procwatch.MetricWorkingSet || row.metric == procwatch.MetricPrivate {
				slope = watchFigure(procwatch.MetricGrowth, *st.SlopePerSecond)
			}
			line += ", slope " + slope
		}
		lines = append(lines, line)
	}
	for _, b := range res.Budgets {
		line := fmt.Sprintf("  budget %s: %s, limit %s", b.Metric, b.Verdict, watchFigure(b.Metric, b.Limit))
		if b.Observed != nil {
			line += ", observed " + watchFigure(b.Metric, *b.Observed)
		}
		if b.Reason != "" {
			line += " (" + b.Reason + ")"
		}
		lines = append(lines, line)
	}
	return lines
}

// processWatchSummary is the verdict in one sentence; a failure names each
// exceeded metric with what was observed.
func processWatchSummary(res *procwatch.Result) string {
	switch res.Verdict {
	case procwatch.Held:
		if len(res.Budgets) == 0 {
			return fmt.Sprintf("PASS: %d samples, no budget given", res.Samples)
		}
		return fmt.Sprintf("PASS: %d samples, every budget held", res.Samples)
	case procwatch.Exceeded:
		var over []string
		for _, b := range res.Budgets {
			if b.Verdict == procwatch.Exceeded && b.Observed != nil {
				over = append(over, fmt.Sprintf("%s %s over %s", b.Metric, watchFigure(b.Metric, *b.Observed), watchFigure(b.Metric, b.Limit)))
			}
		}
		return "FAIL: budget exceeded: " + strings.Join(over, "; ")
	}
	var why []string
	for _, b := range res.Budgets {
		if b.Verdict == procwatch.Unjudged {
			why = append(why, b.Metric+" - "+b.Reason)
		}
	}
	if len(why) == 0 {
		why = []string{fmt.Sprintf("%d sample(s), ended: %s", res.Samples, res.End)}
	}
	return "NOT JUDGED: " + strings.Join(why, "; ")
}
