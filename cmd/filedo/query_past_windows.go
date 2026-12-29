//go:build windows

package main

import (
	"context"
	"errors"
	"fmt"
	"math"
	"path/filepath"
	"strconv"
	"strings"
	"time"

	"filedo/servwire"
)

const (
	pastDefaultLimit         = 100
	pastDefaultLast          = time.Hour
	pastUnavailable          = "History is kept only where the FileDO service is installed and running with history enabled."
	pastNotReady             = "The FileDO service folder index is not ready yet; try again shortly."
	reasonHistoryUnavailable = "history-unavailable"
	reasonHistoryNotReady    = servwire.RefusalNotReady
)

func pastExitError(reason, msg string) error {
	return &jsonRefusalError{code: 11, reason: reason, err: errors.New(msg)}
}

var (
	// askPastService sends one history request; tests point it at a pipe of their own.
	askPastService = func(ctx context.Context, req servwire.Request) (*servwire.Answer, error) {
		return servwire.NewClient().Call(ctx, req)
	}
	// pastAskLimit is how long a history answer is waited for (there is no fallback walk).
	pastAskLimit = 60 * time.Second
	// pastStopped is polled while waiting so a caller stop cancels the request.
	pastStopped = inspectStopped
	// pastNow and pastLoc are replaced by tests for deterministic time and DST checks.
	pastNow = time.Now
	pastLoc = func() *time.Location { return time.Local }
)

type pastQueryOpts struct {
	topic   string
	op      string
	from    time.Time
	to      time.Time
	name    string
	text    string
	path    string
	limit   int
	hasLast bool
	hasFrom bool
	hasTo   bool
}

func pastUsageError(msg string) error {
	return exitClassf(10, "%s Run filedo help query past", msg)
}

func parsePastLast(raw string) (time.Duration, error) {
	s := strings.TrimSpace(raw)
	if len(s) < 2 {
		return 0, pastUsageError(fmt.Sprintf("Invalid --last %q; use a positive number with m, h or d (for example 30m, 2h, 3d).", raw))
	}
	unit := strings.ToLower(s[len(s)-1:])
	numStr := s[:len(s)-1]
	if numStr == "" || numStr[0] == '+' || numStr[0] == '-' {
		return 0, pastUsageError(fmt.Sprintf("Invalid --last %q; use a positive number with m, h or d (for example 30m, 2h, 3d).", raw))
	}
	n, err := strconv.ParseInt(numStr, 10, 64)
	if err != nil || n <= 0 {
		return 0, pastUsageError(fmt.Sprintf("Invalid --last %q; use a positive number with m, h or d (for example 30m, 2h, 3d).", raw))
	}
	var per time.Duration
	switch unit {
	case "m":
		per = time.Minute
	case "h":
		per = time.Hour
	case "d":
		per = 24 * time.Hour
	default:
		return 0, pastUsageError(fmt.Sprintf("Invalid --last %q; use a positive number with m, h or d (for example 30m, 2h, 3d).", raw))
	}
	if n > math.MaxInt64/int64(per) {
		return 0, pastUsageError(fmt.Sprintf("Invalid --last %q; period is too large.", raw))
	}
	return time.Duration(n) * per, nil
}

// parsePastClock parses a strict "HH:mm" (24-hour) clock value.
func parsePastClock(raw string) (int, int, bool) {
	s := strings.TrimSpace(raw)
	if len(s) != 5 || s[2] != ':' ||
		!isASCIIDigit(s[0]) || !isASCIIDigit(s[1]) || !isASCIIDigit(s[3]) || !isASCIIDigit(s[4]) {
		return 0, 0, false
	}
	h, herr := strconv.Atoi(s[:2])
	m, merr := strconv.Atoi(s[3:])
	if herr != nil || merr != nil || h < 0 || h > 23 || m < 0 || m > 59 {
		return 0, 0, false
	}
	return h, m, true
}

// parsePastTime accepts "HH:mm" (the most recent such moment at or before now)
// or "yyyy-MM-dd HH:mm" in loc, with or without seconds and with a blank or a T
// between, and a time with an offset, the way every JSON answer writes it.
func parsePastTime(raw string, now time.Time, loc *time.Location) (time.Time, error) {
	if h, m, ok := parsePastClock(raw); ok {
		nowL := now.In(loc)
		cand := time.Date(nowL.Year(), nowL.Month(), nowL.Day(), h, m, 0, 0, loc)
		if cand.After(nowL) {
			cand = time.Date(nowL.Year(), nowL.Month(), nowL.Day()-1, h, m, 0, 0, loc)
		}
		return cand, nil
	}
	s := strings.TrimSpace(raw)
	for _, layout := range []string{"2006-01-02 15:04", "2006-01-02 15:04:05", "2006-01-02T15:04", "2006-01-02T15:04:05"} {
		if t, err := time.ParseInLocation(layout, s, loc); err == nil {
			return t, nil
		}
	}
	if t, err := time.Parse(time.RFC3339, s); err == nil {
		return t.In(loc), nil
	}
	return time.Time{}, pastUsageError(fmt.Sprintf("Invalid time %q; use HH:mm or yyyy-MM-dd HH:mm (local time), or a time such as 2026-12-24T16:39:47+01:00.", raw))
}

func isASCIIDigit(b byte) bool {
	return b >= '0' && b <= '9'
}

func parseQueryPastArgs(args []string, now time.Time, loc *time.Location) (pastQueryOpts, error) {
	if len(args) == 0 {
		return pastQueryOpts{}, pastUsageError("Expected topic processes, load or folders.")
	}
	topic := strings.ToLower(args[0])
	opts := pastQueryOpts{topic: topic, limit: pastDefaultLimit}
	switch topic {
	case "processes":
		opts.op = servwire.OpPastProcesses
	case "load":
		opts.op = servwire.OpPastLoad
	case "folders":
		opts.op = servwire.OpPastFolders
	default:
		return pastQueryOpts{}, pastUsageError(fmt.Sprintf("Unknown past topic %q; use processes, load or folders.", args[0]))
	}

	var lastDur time.Duration
	var fromStr, toStr string
	seen := map[string]bool{}
	for i := 1; i < len(args); i++ {
		tok := args[i]
		name, val, hasEq := strings.Cut(tok, "=")
		low := strings.ToLower(name)
		if !strings.HasPrefix(low, "--") {
			return pastQueryOpts{}, pastUsageError(fmt.Sprintf("Unexpected argument %q.", tok))
		}
		if seen[low] {
			return pastQueryOpts{}, pastUsageError(fmt.Sprintf("Duplicate option %s.", name))
		}
		seen[low] = true
		readVal := func() (string, error) {
			if hasEq {
				if strings.TrimSpace(val) == "" {
					return "", pastUsageError(fmt.Sprintf("Option %s requires a non-empty value.", name))
				}
				return val, nil
			}
			if i+1 >= len(args) || strings.TrimSpace(args[i+1]) == "" {
				return "", pastUsageError(fmt.Sprintf("Option %s requires a non-empty value.", name))
			}
			i++
			return args[i], nil
		}

		switch low {
		case "--last":
			v, err := readVal()
			if err != nil {
				return pastQueryOpts{}, err
			}
			d, err := parsePastLast(v)
			if err != nil {
				return pastQueryOpts{}, err
			}
			opts.hasLast, lastDur = true, d
		case "--from":
			v, err := readVal()
			if err != nil {
				return pastQueryOpts{}, err
			}
			opts.hasFrom, fromStr = true, v
		case "--to":
			v, err := readVal()
			if err != nil {
				return pastQueryOpts{}, err
			}
			opts.hasTo, toStr = true, v
		case "--name":
			if topic == "folders" {
				return pastQueryOpts{}, pastUsageError("Option --name is not allowed for query past folders.")
			}
			v, err := readVal()
			if err != nil {
				return pastQueryOpts{}, err
			}
			opts.name = v
		case "--text":
			if topic != "processes" {
				return pastQueryOpts{}, pastUsageError(fmt.Sprintf("Option --text is allowed only for query past processes, not %s.", topic))
			}
			v, err := readVal()
			if err != nil {
				return pastQueryOpts{}, err
			}
			opts.text = v
		case "--path":
			if topic != "folders" {
				return pastQueryOpts{}, pastUsageError(fmt.Sprintf("Option --path is allowed only for query past folders, not %s.", topic))
			}
			v, err := readVal()
			if err != nil {
				return pastQueryOpts{}, err
			}
			abs, err := filepath.Abs(v)
			if err != nil {
				return pastQueryOpts{}, pastUsageError(fmt.Sprintf("Invalid --path %q: %v.", v, err))
			}
			opts.path = abs
		case "--limit":
			v, err := readVal()
			if err != nil {
				return pastQueryOpts{}, err
			}
			n, err := strconv.Atoi(strings.TrimSpace(v))
			if err != nil || n < 1 || n > servwire.MaxPastLimit {
				return pastQueryOpts{}, pastUsageError(fmt.Sprintf("Invalid --limit %q; expected 1..%d.", v, servwire.MaxPastLimit))
			}
			opts.limit = n
		default:
			return pastQueryOpts{}, pastUsageError(fmt.Sprintf("unknown option %q for query past.", tok))
		}
	}

	if opts.hasLast && (opts.hasFrom || opts.hasTo) {
		return pastQueryOpts{}, pastUsageError("Cannot combine --last with --from or --to.")
	}
	if opts.hasLast {
		opts.to = now
		opts.from = now.Add(-lastDur)
	} else if !opts.hasFrom && !opts.hasTo {
		opts.to = now
		opts.from = now.Add(-pastDefaultLast)
	} else {
		var err error
		if opts.hasTo {
			opts.to, err = parsePastTime(toStr, now, loc)
			if err != nil {
				return pastQueryOpts{}, err
			}
		} else {
			opts.to = now
		}
		if opts.hasFrom {
			opts.from, err = parsePastTime(fromStr, now, loc)
			if err != nil {
				return pastQueryOpts{}, err
			}
		} else {
			opts.from = opts.to.Add(-pastDefaultLast)
		}
	}
	if opts.hasFrom && opts.hasTo && opts.to.Before(opts.from) {
		// When --from is earlier today and a bare HH:mm --to is still ahead today,
		// parsePastTime wrapped --to to yesterday; treat it as "until now" instead.
		if h, m, ok := parsePastClock(toStr); ok {
			nowL := now.In(loc)
			fromL := opts.from.In(loc)
			candToday := time.Date(nowL.Year(), nowL.Month(), nowL.Day(), h, m, 0, 0, loc)
			sameDay := fromL.Year() == nowL.Year() && fromL.Month() == nowL.Month() && fromL.Day() == nowL.Day()
			if sameDay && candToday.After(nowL) && !fromL.After(nowL) && !fromL.After(candToday) {
				opts.to = now
			}
		}
	}
	if opts.to.Before(opts.from) {
		return pastQueryOpts{}, pastUsageError(fmt.Sprintf("--from must not be after --to (resolved --from %s, --to %s).",
			opts.from.In(loc).Format("2006-01-02 15:04:05"), opts.to.In(loc).Format("2006-01-02 15:04:05")))
	}
	return opts, nil
}

func askPast(parent context.Context, req servwire.Request) (*servwire.Answer, error) {
	ctx, cancel := context.WithTimeout(parent, pastAskLimit)
	defer cancel()
	done := make(chan struct{})
	defer close(done)
	go func() {
		tick := time.NewTicker(100 * time.Millisecond)
		defer tick.Stop()
		for {
			select {
			case <-done:
				return
			case <-ctx.Done():
				return
			case <-tick.C:
				if pastStopped() {
					cancel()
					return
				}
			}
		}
	}()
	a, err := askPastService(ctx, req)
	if parent.Err() != nil || pastStopped() {
		return nil, context.Canceled
	}
	if err != nil {
		if errors.Is(err, context.DeadlineExceeded) && errors.Is(ctx.Err(), context.DeadlineExceeded) {
			return nil, fmt.Errorf("timed out waiting for the FileDO service history after %s", pastAskLimit)
		}
		if errors.Is(err, servwire.ErrRefused) && a != nil && a.Refusal == servwire.RefusalNotReady {
			return nil, pastExitError(reasonHistoryNotReady, pastNotReady)
		}
		return nil, pastExitError(reasonHistoryUnavailable, pastUnavailable)
	}
	if a == nil || !a.OK {
		if a != nil && a.Refusal == servwire.RefusalNotReady {
			return nil, pastExitError(reasonHistoryNotReady, pastNotReady)
		}
		return nil, pastExitError(reasonHistoryUnavailable, pastUnavailable)
	}
	return a, nil
}

func queryPast(ctx context.Context, args []string) (map[string]any, []string, error) {
	opts, err := parseQueryPastArgs(args, pastNow(), pastLoc())
	if err != nil {
		return nil, nil, err
	}
	fromUTC := opts.from.UTC()
	toUTC := opts.to.UTC()
	req := servwire.Request{
		Op:      opts.op,
		From:    &fromUTC,
		To:      &toUTC,
		Limit:   opts.limit,
		Program: opts.name,
		Text:    opts.text,
		Path:    opts.path,
	}
	a, err := askPast(ctx, req)
	if errors.Is(err, context.Canceled) {
		return nil, nil, ctx.Err()
	}
	if err != nil {
		return nil, nil, err
	}
	switch opts.op {
	case servwire.OpPastProcesses:
		if a.PastProcesses == nil {
			return nil, nil, pastExitError(reasonHistoryUnavailable, pastUnavailable)
		}
		return formatPastProcesses(a.PastProcesses), formatPastProcessesLines(a.PastProcesses), nil
	case servwire.OpPastLoad:
		if a.PastLoad == nil {
			return nil, nil, pastExitError(reasonHistoryUnavailable, pastUnavailable)
		}
		return formatPastLoad(a.PastLoad), formatPastLoadLines(a.PastLoad), nil
	case servwire.OpPastFolders:
		if a.PastFolders == nil {
			return nil, nil, pastExitError(reasonHistoryUnavailable, pastUnavailable)
		}
		return formatPastFolders(a.PastFolders), formatPastFoldersLines(a.PastFolders), nil
	default:
		return nil, nil, pastExitError(reasonHistoryUnavailable, pastUnavailable)
	}
}

func pastGapDescription(reason string) string {
	switch reason {
	case "not-running":
		return "the history recorder was not running"
	case "paused":
		return "recording was paused"
	case "events-lost":
		return "some process events were lost"
	case "journal-lost":
		return "the volume change journal was lost"
	case "filling":
		return "the volume index was being rebuilt"
	case "erased":
		return "the history was erased"
	default:
		return reason
	}
}

func pastLocalTime(t time.Time) string {
	return t.In(pastLoc()).Format("2006-01-02 15:04:05")
}

func pastHeadData(topic string, h servwire.PastHead) map[string]any {
	runNumber("matched", h.Matched)
	runNumber("gaps", len(h.Gaps))
	if h.Damaged > 0 {
		runNumber("damaged", h.Damaged)
	}
	gaps := make([]map[string]any, 0, len(h.Gaps))
	for _, g := range h.Gaps {
		item := map[string]any{
			"from":        g.From,
			"to":          g.To,
			"reason":      g.Reason,
			"description": pastGapDescription(g.Reason),
		}
		if g.Vol != "" {
			item["vol"] = g.Vol
		}
		gaps = append(gaps, item)
	}
	data := map[string]any{
		"topic":   topic,
		"from":    h.From,
		"to":      h.To,
		"gaps":    gaps,
		"damaged": h.Damaged,
		"matched": h.Matched,
	}
	if !h.AsOf.IsZero() {
		data["asOf"] = h.AsOf
	}
	if !h.KeptFrom.IsZero() {
		data["keptFrom"] = h.KeptFrom
	}
	return data
}

func pastHeadLines(h servwire.PastHead) []string {
	var lines []string
	// Gaps are always printed first, before any row.
	for _, g := range h.Gaps {
		msg := fmt.Sprintf("Gap: %s to %s - %s", pastLocalTime(g.From), pastLocalTime(g.To), pastGapDescription(g.Reason))
		if g.Vol != "" {
			msg += " on " + g.Vol
		}
		lines = append(lines, msg+".")
	}
	if !h.KeptFrom.IsZero() && h.KeptFrom.After(h.From) {
		lines = append(lines, fmt.Sprintf("History kept since %s.", pastLocalTime(h.KeptFrom)))
	}
	if h.Damaged > 0 {
		lines = append(lines, fmt.Sprintf("Note: %d damaged history line(s) were skipped.", h.Damaged))
	}
	return lines
}

func formatPastEmptyLine(h servwire.PastHead) string {
	if !h.KeptFrom.IsZero() && h.From.Before(h.KeptFrom) && !h.To.After(h.KeptFrom) {
		return "This period lies before the kept history and was not watched."
	}
	if len(h.Gaps) > 0 {
		return "No recorded entries in the watched part of this period; coverage gaps above mean activity may be missing."
	}
	return "No matching entries in this period."
}

func formatPastProcesses(p *servwire.PastProcesses) map[string]any {
	data := pastHeadData("processes", p.PastHead)
	rows := p.Rows
	if rows == nil {
		rows = []servwire.PastProcess{}
	}
	data["rows"] = rows
	return data
}

func formatPastProcessesLines(p *servwire.PastProcesses) []string {
	lines := pastHeadLines(p.PastHead)
	if len(p.Rows) == 0 {
		return append(lines, formatPastEmptyLine(p.PastHead))
	}
	lines = append(lines, fmt.Sprintf("%d of %d processes (%s to %s)", len(p.Rows), p.Matched, pastLocalTime(p.From), pastLocalTime(p.To)))
	for _, r := range p.Rows {
		endPart := r.State
		if r.State == servwire.ProcessEnded && !r.End.IsZero() {
			endPart = fmt.Sprintf("ended %s", pastLocalTime(r.End))
			if r.Code != nil {
				endPart += fmt.Sprintf(" code %d", *r.Code)
			}
		}
		line := fmt.Sprintf("%s  PID %d  %s  [%s]", pastLocalTime(r.Start), r.PID, r.Name, endPart)
		if r.PPID != 0 {
			if r.PName != "" {
				line += fmt.Sprintf("  parent %d (%s)", r.PPID, r.PName)
			} else {
				line += fmt.Sprintf("  parent %d", r.PPID)
			}
		}
		if r.Cmd != "" {
			line += "  " + r.Cmd
		}
		if r.Cut {
			line += " [cut]"
		}
		lines = append(lines, line)
	}
	return lines
}

func formatPastLoad(l *servwire.PastLoad) map[string]any {
	data := pastHeadData("load", l.PastHead)
	steps := l.Steps
	if steps == nil {
		steps = []servwire.LoadStep{}
	}
	peak := l.Peak
	if peak == nil {
		peak = []servwire.LoadPeak{}
	}
	grew := l.Grew
	if grew == nil {
		grew = []servwire.LoadGrowth{}
	}
	data["stepSeconds"] = l.StepSeconds
	if l.MemTotal > 0 {
		data["memTotal"] = l.MemTotal
	}
	if l.CommitLimit > 0 {
		data["commitLimit"] = l.CommitLimit
	}
	data["steps"] = steps
	data["peak"] = peak
	data["grew"] = grew
	return data
}

func formatPastLoadLines(l *servwire.PastLoad) []string {
	lines := pastHeadLines(l.PastHead)
	if len(l.Steps) == 0 && len(l.Peak) == 0 && len(l.Grew) == 0 {
		return append(lines, formatPastEmptyLine(l.PastHead))
	}
	header := fmt.Sprintf("Load (%s to %s, step %ds)", pastLocalTime(l.From), pastLocalTime(l.To), l.StepSeconds)
	if l.MemTotal > 0 {
		header += fmt.Sprintf(", memory total %s", formatBytes(l.MemTotal))
	}
	if l.CommitLimit > 0 {
		header += fmt.Sprintf(", commit limit %s", formatBytes(l.CommitLimit))
	}
	lines = append(lines, header)
	for _, s := range l.Steps {
		line := fmt.Sprintf("%s to %s  CPU %.1f%% avg / %.1f%% peak  avail min %s  commit max %s",
			pastLocalTime(s.From), pastLocalTime(s.To), s.CPUMean, s.CPUHigh,
			formatBytes(s.MemAvailMin), formatBytes(s.CommitHigh))
		if len(s.TopMemory) > 0 {
			top := s.TopMemory[0]
			line += fmt.Sprintf("  top mem: %s (%d, %s)", top.Name, top.PID, formatBytes(top.Private))
		}
		if len(s.TopCPU) > 0 {
			top := s.TopCPU[0]
			line += fmt.Sprintf("  top cpu: %s (%d, %.1f%%)", top.Name, top.PID, top.CPU)
		}
		lines = append(lines, line)
	}
	if len(l.Peak) > 0 {
		lines = append(lines, "Peak private memory:")
		for _, pk := range l.Peak {
			lines = append(lines, fmt.Sprintf("  %s (PID %d)  %s at %s", pk.Name, pk.PID, formatBytes(pk.Private), pastLocalTime(pk.At)))
		}
	}
	if len(l.Grew) > 0 {
		lines = append(lines, "Largest growth:")
		for _, g := range l.Grew {
			lines = append(lines, fmt.Sprintf("  %s (PID %d)  +%s (%s -> %s) at %s",
				g.Name, g.PID, formatBytes(g.GrewBytes), formatBytes(g.StartMem), formatBytes(g.PeakMem), pastLocalTime(g.At)))
		}
	}
	return lines
}

func formatPastFolders(f *servwire.PastFolders) map[string]any {
	data := pastHeadData("folders", f.PastHead)
	rows := f.Rows
	if rows == nil {
		rows = []servwire.PastFolder{}
	}
	data["hidden"] = f.Hidden
	data["total"] = f.Total
	data["rows"] = rows
	return data
}

func formatPastFoldersLines(f *servwire.PastFolders) []string {
	lines := pastHeadLines(f.PastHead)
	if f.Hidden > 0 {
		lines = append(lines, fmt.Sprintf("Note: %d folder(s) hidden (access denied).", f.Hidden))
	}
	if len(f.Rows) == 0 {
		return append(lines, formatPastEmptyLine(f.PastHead))
	}
	lines = append(lines, fmt.Sprintf("%d of %d folders (%s to %s) - total: created %d, deleted %d, changed %d, moved in %d, moved out %d, bytes %+d",
		len(f.Rows), f.Matched, pastLocalTime(f.From), pastLocalTime(f.To),
		f.Total.Created, f.Total.Deleted, f.Total.Changed, f.Total.MovedIn, f.Total.MovedOut, f.Total.Bytes))
	for _, r := range f.Rows {
		lines = append(lines, fmt.Sprintf("%s  created %d, deleted %d, changed %d, moved in %d, moved out %d, bytes %+d",
			r.Path, r.Created, r.Deleted, r.Changed, r.MovedIn, r.MovedOut, r.Bytes))
	}
	return lines
}
