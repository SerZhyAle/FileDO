package main

import (
	"context"
	"errors"
	"fmt"
	"sort"
	"strconv"
	"strings"
	"time"

	"filedo/servwire"
	"filedo/winevents"

	"golang.org/x/sys/windows"
)

const (
	queryEventsDefaultLimit = 50
	queryEventsDefaultLast  = 24 * time.Hour
	queryEventsDeviceLog    = "Microsoft-Windows-Kernel-PnP/Configuration"
)

type queryEvent = winevents.Event

type queryEventsOpts struct {
	logs   []string
	match  winevents.Filter
	filter string
	limit  int
}

func parseQueryEventsArgs(args []string, now time.Time, loc *time.Location) (queryEventsOpts, error) {
	var o queryEventsOpts
	set, err := parseQueryArgs("events", args,
		[]string{"--log", "--source", "--level", "--id", "--last", "--from", "--to", "--limit"}, nil, 0)
	if err != nil {
		return o, err
	}
	switch log := strings.TrimSpace(set.values["--log"]); strings.ToLower(log) {
	case "":
		o.logs = []string{"Application", "System"}
	case "device", "devices":
		o.logs = []string{queryEventsDeviceLog}
	default:
		o.logs = []string{log}
	}
	if o.limit, err = set.limit("events", queryEventsDefaultLimit, winevents.MaxLimit); err != nil {
		return o, err
	}

	if src := set.values["--source"]; src != "" {
		if strings.ContainsAny(src, `'"`) {
			return o, exitClassf(10, "query events: --source cannot hold a quote mark: %q", src)
		}
		o.match.Source = src
	}
	if raw := set.values["--level"]; raw != "" {
		for _, word := range strings.Split(raw, ",") {
			if _, ok := winevents.Levels(word); !ok {
				return o, exitClassf(10, "query events: --level takes critical, error, warning, information or verbose, or several with commas, not %q", word)
			}
			o.match.Levels = append(o.match.Levels, strings.ToLower(strings.TrimSpace(word)))
		}
	}
	if raw := set.values["--id"]; raw != "" {
		for _, word := range strings.Split(raw, ",") {
			n, err := strconv.ParseUint(strings.TrimSpace(word), 10, 16)
			if err != nil {
				return o, exitClassf(10, "query events: --id takes event numbers 0..65535, several with commas, not %q", word)
			}
			o.match.IDs = append(o.match.IDs, uint16(n))
		}
	}

	last, hasLast := set.values["--last"]
	from, hasFrom := set.values["--from"]
	to, hasTo := set.values["--to"]
	if hasLast && (hasFrom || hasTo) {
		return o, exitClassf(10, "query events: --last cannot be combined with --from or --to")
	}
	period := queryEventsDefaultLast
	if hasLast {
		if period, err = parsePastLast(last); err != nil {
			return o, queryEventsTimeError(err)
		}
	}
	m := &o.match
	m.To = now
	if hasTo {
		if m.To, err = parsePastTime(to, now, loc); err != nil {
			return o, queryEventsTimeError(err)
		}
	}
	m.From = m.To.Add(-period)
	if hasFrom {
		if m.From, err = parsePastTime(from, now, loc); err != nil {
			return o, queryEventsTimeError(err)
		}
	}
	if hasFrom && hasTo && m.To.Before(m.From) {
		// When --from is earlier today and a bare HH:mm --to is still ahead today,
		// parsePastTime wrapped --to to yesterday; treat it as "until now" instead.
		if h, mn, ok := parsePastClock(to); ok {
			nowL := now.In(loc)
			fromL := m.From.In(loc)
			candToday := time.Date(nowL.Year(), nowL.Month(), nowL.Day(), h, mn, 0, 0, loc)
			sameDay := fromL.Year() == nowL.Year() && fromL.Month() == nowL.Month() && fromL.Day() == nowL.Day()
			if sameDay && candToday.After(nowL) && !fromL.After(nowL) && !fromL.After(candToday) {
				m.To = now
			}
		}
	}
	if m.To.Before(m.From) {
		return o, exitClassf(10, "query events: --from must not be after --to (resolved --from %s, --to %s)",
			m.From.In(loc).Format("2006-01-02 15:04:05"), m.To.In(loc).Format("2006-01-02 15:04:05"))
	}
	if o.filter, err = m.Query(); err != nil {
		return o, exitClassf(10, "query events: %v", err)
	}
	return o, nil
}

// queryEventsTimeError points a time problem at this query's own help.
func queryEventsTimeError(err error) error {
	return exitClassf(10, "%s", strings.ReplaceAll(err.Error(), "help query past", "help query events"))
}

// queryEvents reads the newest matching entries of the Windows event logs. The
// filter is Windows' own, so only what matches is read, and never more than the
// limit.
func queryEvents(ctx context.Context, args []string) (map[string]any, []string, error) {
	o, err := parseQueryEventsArgs(args, pastNow(), pastLoc())
	if err != nil {
		return nil, nil, err
	}
	data := map[string]any{"logs": o.logs, "from": queryTime(o.match.From), "to": queryTime(o.match.To)}
	reader := winevents.NewReader(nil)
	defer reader.Close()
	items := make([]queryEvent, 0)
	truncated := false
	for _, log := range o.logs {
		found, more, err := reader.Read(ctx, log, o.filter, o.limit)
		if errors.Is(err, windows.ERROR_ACCESS_DENIED) {
			found, more, err = askEvents(log, o)
		}
		if ctx.Err() != nil {
			return nil, nil, ctx.Err()
		}
		items = append(items, found...)
		truncated = truncated || more
		switch {
		case errors.Is(err, winevents.ErrChannelNotFound):
			runNext(outcomeNext{Hint: queryMissingHints["query events"]})
			return data, nil, exitClassf(11, "event log %q was not found", log)
		case errors.Is(err, windows.ERROR_ACCESS_DENIED):
			return data, nil, exitClassf(12, "event log %q cannot be read: Windows denied access, administrator rights needed", log)
		case err != nil:
			return data, nil, fmt.Errorf("read the event log %q: %w", log, err)
		}
	}
	sort.SliceStable(items, func(i, j int) bool { return items[i].At.After(items[j].At) })
	if len(items) > o.limit {
		items, truncated = items[:o.limit], true
	}
	data["events"], data["truncated"] = items, truncated
	runNumber("matched", len(items))
	lines := []string{fmt.Sprintf("%d events, newest first", len(items))}
	for _, e := range items {
		first, _, _ := strings.Cut(e.Message, "\n")
		lines = append(lines, fmt.Sprintf("%s  %-11s  %s %d  %s", e.Time, e.Level, e.Source, e.ID, strings.TrimSpace(first)))
	}
	if truncated {
		lines = append(lines, fmt.Sprintf("Only the newest %d are shown; raise --limit or narrow the filter", len(items)))
	}
	return data, lines, nil
}

// askEvents asks filedoserv for a log Windows refused to this caller. Without an
// answer the error stays the refusal of Windows.
func askEvents(log string, o queryEventsOpts) ([]queryEvent, bool, error) {
	a := askIndex(servwire.Request{Op: servwire.OpEvents, Channel: log, Source: o.match.Source,
		Levels: o.match.Levels, EventIDs: o.match.IDs, From: &o.match.From, To: &o.match.To, Limit: o.limit})
	if a == nil || a.Events == nil {
		return nil, false, windows.ERROR_ACCESS_DENIED
	}
	found := a.Events.Events
	for i := range found { // the exact time does not travel
		found[i].At, _ = time.Parse(time.RFC3339, found[i].Time)
	}
	return found, a.Events.Truncated, nil
}
