//go:build windows

package main

import (
	"context"
	"errors"
	"fmt"
	"strconv"
	"strings"

	"filedo/procinfo"
)

const queryMemoryUsage = "Expected [--limit <N>] [--group <name|tree|none>]. Run filedo query help"

type queryMemoryArgs struct {
	limit int
	group string
}

func parseQueryMemoryArgs(args []string) (queryMemoryArgs, error) {
	parsed := queryMemoryArgs{limit: queryProcessDefaultTopLimit, group: "name"}
	seen := map[string]bool{}
	for i := 0; i < len(args); i++ {
		key, inlineVal, hasEq := splitFlagToken(args[i])
		if seen[key] {
			return parsed, exitClassf(10, "Duplicate option %s. %s", key, queryMemoryUsage)
		}
		seen[key] = true
		switch key {
		case "--limit":
			val, err := consumeFlagValue(args, &i, key, inlineVal, hasEq)
			n, nerr := strconv.Atoi(strings.TrimSpace(val))
			if err != nil || nerr != nil || n < 1 || n > queryProcessMaxLimit {
				return parsed, exitClassf(10, "--limit must be between 1 and %d. %s", queryProcessMaxLimit, queryMemoryUsage)
			}
			parsed.limit = n
		case "--group":
			val, err := consumeFlagValue(args, &i, key, inlineVal, hasEq)
			val = strings.ToLower(strings.TrimSpace(val))
			if err != nil || (val != "name" && val != "tree" && val != "none") {
				return parsed, exitClassf(10, "--group must be name, tree or none. %s", queryMemoryUsage)
			}
			parsed.group = val
		default:
			return parsed, exitClassf(10, "unknown option %q for query memory. %s", args[i], queryMemoryUsage)
		}
	}
	return parsed, nil
}

// queryMemory is the host memory snapshot with the top consumers. A figure a
// reading did not give is left out, and the answer says it is incomplete.
func queryMemory(ctx context.Context, args []string) (map[string]any, []string, error) {
	parsed, err := parseQueryMemoryArgs(args)
	if err != nil {
		return nil, nil, err
	}
	var causes causeKeeper
	host, herr := procinfo.HostMemory(ctx)
	if host == nil {
		return nil, nil, herr
	}
	causes.keep(herr)
	top, terr := procinfo.TopProcesses(ctx, procinfo.TopOptions{
		Metric:      procinfo.TopMetricMemory,
		Limit:       parsed.limit,
		GroupByName: parsed.group == "name",
		GroupByTree: parsed.group == "tree",
	})
	causes.keep(terr)

	data := map[string]any{"memory": host, "incomplete": causes.get() != nil}
	lines := formatHostMemory(host)
	if top != nil {
		if top.Entries == nil {
			top.Entries = []procinfo.TopEntry{}
		}
		runNumber("total", top.TotalProcesses)
		runNumber("matched", len(top.Entries))
		data["top"] = top
		lines = append(lines, formatQueryProcessTop(top)...)
	}
	if causes.get() != nil {
		lines = append(lines, fmt.Sprintf("Incomplete: %v", causes.get()))
		return data, lines, causes.classify(errors.New("one or more memory readings failed"))
	}
	return data, lines, nil
}

func formatHostMemory(m *procinfo.HostMemoryInfo) []string {
	size := func(v *uint64) string {
		if v == nil {
			return "unavailable"
		}
		return formatBytes(*v)
	}
	count := func(v *uint32) string {
		if v == nil {
			return "unavailable"
		}
		return strconv.FormatUint(uint64(*v), 10)
	}
	load := count(m.LoadPercent)
	if m.LoadPercent != nil {
		load += "%"
	}
	lines := []string{
		fmt.Sprintf("Physical memory: %s available of %s, load %s", size(m.AvailablePhysicalBytes), size(m.TotalPhysicalBytes), load),
		fmt.Sprintf("Commit: %s of %s, %s available, peak %s", size(m.CommitTotalBytes), size(m.CommitLimitBytes), size(m.CommitAvailableBytes), size(m.CommitPeakBytes)),
		fmt.Sprintf("Kernel pools: %s paged, %s non-paged; system cache %s", size(m.KernelPagedBytes), size(m.KernelNonPagedBytes), size(m.SystemCacheBytes)),
		fmt.Sprintf("Processes %s, threads %s, handles %s", count(m.ProcessCount), count(m.ThreadCount), count(m.HandleCount)),
	}
	switch t := m.PageFileTotals; {
	case t == nil:
		lines = append(lines, "Page files: unavailable")
	case len(m.PageFiles) == 0:
		lines = append(lines, "Page files: none")
	default:
		lines = append(lines, fmt.Sprintf("Page files: %s in use of %s, peak %s", formatBytes(t.InUseBytes), formatBytes(t.SizeBytes), formatBytes(t.PeakBytes)))
		for _, f := range m.PageFiles {
			lines = append(lines, fmt.Sprintf("  %s  %s in use of %s, peak %s", f.Path, formatBytes(f.InUseBytes), formatBytes(f.SizeBytes), formatBytes(f.PeakBytes)))
		}
	}
	return lines
}
