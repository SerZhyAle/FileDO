//go:build windows

package procinfo

import (
	"context"
	"fmt"
	"runtime"
	"sort"
	"strings"
	"time"
)

// TopMetric selects the ranking metric for TopProcesses.
type TopMetric string

const (
	TopMetricMemory TopMetric = "memory"
	TopMetricCPU    TopMetric = "cpu"
)

const (
	defaultTopLimit  = 10
	defaultTopSample = 1 * time.Second
	minTopSample     = 100 * time.Millisecond
	maxTopSample     = 30 * time.Second
)

// TopOptions configures TopProcesses. Callers that want the standard defaults
// (including GroupByName: true) can start from DefaultTopOptions.
type TopOptions struct {
	Metric      TopMetric
	Limit       int
	Sample      time.Duration
	GroupByName bool // true merges equal executable names case-insensitively; false ranks per PID
	// GroupByTree sums each process tree under its root and takes precedence
	// over GroupByName. Memory metric only.
	GroupByTree bool
}

// DefaultTopOptions returns TopOptions with standard defaults: limit 10,
// 1 s CPU sample window, and case-insensitive equal-name grouping enabled.
func DefaultTopOptions(metric TopMetric) TopOptions {
	if metric == "" {
		metric = TopMetricMemory
	}
	return TopOptions{
		Metric:      metric,
		Limit:       defaultTopLimit,
		Sample:      defaultTopSample,
		GroupByName: true,
	}
}

// TopEntry is one ranked row returned by TopProcesses.
type TopEntry struct {
	Name            string   `json:"name"`
	Count           int      `json:"count"`
	PID             uint32   `json:"pid,omitempty"`
	PIDs            []uint32 `json:"pids"`
	WorkingSetBytes uint64   `json:"workingSetBytes"`
	// PrivateWorkingSetBytes is what Task Manager shows as memory; the
	// memory ranking goes by it, because a full working set counts shared
	// pages once for every member of a group.
	PrivateWorkingSetBytes uint64   `json:"privateWorkingSetBytes"`
	CPUPercent             *float64 `json:"cpuPercent,omitempty"`
	StartedAt              string   `json:"startedAt,omitempty"`
	StartTicks             int64    `json:"startTicks,omitempty"`
	ParentPID              uint32   `json:"parentPid,omitempty"`
	ParentName             string   `json:"parentName,omitempty"`
}

// TopResult holds the ranked result of TopProcesses.
type TopResult struct {
	Metric         TopMetric  `json:"metric"`
	Grouped        bool       `json:"grouped"`
	Tree           bool       `json:"tree,omitempty"`
	SampleMs       int64      `json:"sampleMs,omitempty"`
	TotalProcesses int        `json:"totalProcesses"`
	Entries        []TopEntry `json:"entries"`
}

// TopInput is one measured process passed into RankTopEntries.
type TopInput struct {
	PID                    uint32
	ParentPID              uint32
	Name                   string
	ParentName             string
	StartedAt              string
	StartTicks             int64
	WorkingSetBytes        uint64
	PrivateWorkingSetBytes uint64
	CPUPercent             *float64
}

type cpuSample struct {
	name            string
	parentPID       uint32
	parentName      string
	startedAt       string
	createdUnixNano int64
	cpuTicks        uint64
	workingSetBytes uint64
	privateBytes    uint64
}

func validateTopOptions(opts TopOptions) (TopOptions, error) {
	if opts.Metric == "" {
		opts.Metric = TopMetricMemory
	}
	switch opts.Metric {
	case TopMetricMemory, TopMetricCPU:
	default:
		return opts, fmt.Errorf("procinfo: unsupported top metric %q (expected %q or %q)", opts.Metric, TopMetricMemory, TopMetricCPU)
	}
	if opts.GroupByTree && opts.Metric != TopMetricMemory {
		return opts, fmt.Errorf("procinfo: process trees are ranked by %q only", TopMetricMemory)
	}
	if opts.Limit <= 0 {
		opts.Limit = defaultTopLimit
	}
	if opts.Metric == TopMetricCPU {
		if opts.Sample <= 0 {
			opts.Sample = defaultTopSample
		}
		if opts.Sample < minTopSample || opts.Sample > maxTopSample {
			return opts, fmt.Errorf("procinfo: CPU sample %s is outside %s..%s", opts.Sample, minTopSample, maxTopSample)
		}
	}
	return opts, nil
}

// TopProcesses ranks the heaviest running processes by private working-set
// memory or sampled CPU% (two process-list samples separated by opts.Sample,
// normalized by logical CPU count and guarded against recycled PIDs). It reads
// the system process list only, so processes of services and other users are
// ranked too, without any right to open them.
func TopProcesses(ctx context.Context, opts TopOptions) (*TopResult, error) {
	opts, err := validateTopOptions(opts)
	if err != nil {
		return nil, err
	}
	if opts.Metric == TopMetricMemory {
		samples, total, err := takeCPUSample(ctx)
		if err != nil {
			return nil, err
		}
		populateCPUSampleParentNames(samples)
		inputs := make([]TopInput, 0, len(samples))
		for pid, s := range samples {
			inputs = append(inputs, topInput(pid, s))
		}
		res := &TopResult{Metric: TopMetricMemory, TotalProcesses: total, Grouped: opts.GroupByName}
		if opts.GroupByTree {
			res.Grouped, res.Tree = true, true
			res.Entries = RankTopTrees(inputs, opts.Limit)
		} else {
			res.Entries = RankTopEntries(inputs, TopMetricMemory, opts.GroupByName, opts.Limit)
		}
		return res, nil
	}

	first, _, err := takeCPUSample(ctx)
	if err != nil {
		return nil, err
	}
	start := time.Now()
	timer := time.NewTimer(opts.Sample)
	select {
	case <-ctx.Done():
		timer.Stop()
		return nil, ctx.Err()
	case <-timer.C:
	}
	elapsed := time.Since(start)

	second, total, err := takeCPUSample(ctx)
	if err != nil {
		return nil, err
	}
	populateCPUSampleParentNames(second)
	inputs := computeCPUTopInputs(first, second, elapsed, runtime.NumCPU())
	return &TopResult{
		Metric:         TopMetricCPU,
		Grouped:        opts.GroupByName,
		SampleMs:       elapsed.Milliseconds(),
		TotalProcesses: total,
		Entries:        RankTopEntries(inputs, TopMetricCPU, opts.GroupByName, opts.Limit),
	}, nil
}

func takeCPUSample(ctx context.Context) (map[uint32]cpuSample, int, error) {
	raw, err := enumerateRawProcesses(ctx)
	if err != nil {
		return nil, 0, err
	}
	samples := make(map[uint32]cpuSample, len(raw))
	for _, r := range raw {
		if r.pid == 0 {
			continue
		}
		var started string
		if r.createdUnixNano > 0 {
			started = time.Unix(0, r.createdUnixNano).UTC().Format(time.RFC3339)
		}
		samples[r.pid] = cpuSample{
			name:            r.name,
			parentPID:       r.parentPID,
			startedAt:       started,
			createdUnixNano: r.createdUnixNano,
			cpuTicks:        r.cpuTicks,
			workingSetBytes: r.workingSet,
			privateBytes:    r.privateWS,
		}
	}
	return samples, len(raw), nil
}

func topInput(pid uint32, s cpuSample) TopInput {
	return TopInput{
		PID:                    pid,
		ParentPID:              s.parentPID,
		Name:                   s.name,
		ParentName:             s.parentName,
		StartedAt:              s.startedAt,
		StartTicks:             StartTicks(s.createdUnixNano),
		WorkingSetBytes:        s.workingSetBytes,
		PrivateWorkingSetBytes: s.privateBytes,
	}
}

func populateCPUSampleParentNames(samples map[uint32]cpuSample) {
	for pid, child := range samples {
		if child.parentPID == 0 || child.parentPID == pid {
			continue
		}
		parent, ok := samples[child.parentPID]
		if !ok {
			continue
		}
		if parent.createdUnixNano > 0 && child.createdUnixNano > 0 && parent.createdUnixNano > child.createdUnixNano {
			continue
		}
		child.parentName = parent.name
		samples[pid] = child
	}
}

func computeCPUTopInputs(first, second map[uint32]cpuSample, elapsed time.Duration, logicalCPUs int) []TopInput {
	if elapsed <= 0 || logicalCPUs <= 0 {
		return nil
	}
	denom := float64(elapsed.Nanoseconds()) * float64(logicalCPUs)
	inputs := make([]TopInput, 0, len(second))
	for pid, s2 := range second {
		if pid == 0 {
			continue
		}
		s1, ok := first[pid]
		if !ok {
			continue
		}
		if s1.createdUnixNano == 0 || s2.createdUnixNano == 0 || s1.createdUnixNano != s2.createdUnixNano {
			continue
		}
		var pct float64
		if s2.cpuTicks >= s1.cpuTicks {
			deltaNanos := float64(s2.cpuTicks-s1.cpuTicks) * 100.0
			pct = (deltaNanos / denom) * 100.0
		}
		if pct < 0 {
			pct = 0
		} else if pct > 100 {
			pct = 100
		}
		cpuPct := pct
		in := topInput(pid, s2)
		in.CPUPercent = &cpuPct
		inputs = append(inputs, in)
	}
	return inputs
}

// RankTopEntries groups (when groupByName is true), sorts deterministically,
// and trims process measurements to limit entries. PID 0 is always skipped.
func RankTopEntries(items []TopInput, metric TopMetric, groupByName bool, limit int) []TopEntry {
	if metric == "" {
		metric = TopMetricMemory
	}
	out := make([]TopEntry, 0, len(items))
	if !groupByName {
		for _, item := range items {
			if item.PID == 0 {
				continue
			}
			var cpuPtr *float64
			if item.CPUPercent != nil {
				v := clampCPUPercent(*item.CPUPercent)
				cpuPtr = &v
			}
			out = append(out, TopEntry{
				Name:                   item.Name,
				Count:                  1,
				PID:                    item.PID,
				PIDs:                   []uint32{item.PID},
				WorkingSetBytes:        item.WorkingSetBytes,
				PrivateWorkingSetBytes: item.PrivateWorkingSetBytes,
				CPUPercent:             cpuPtr,
				StartedAt:              item.StartedAt,
				StartTicks:             item.StartTicks,
				ParentPID:              item.ParentPID,
				ParentName:             item.ParentName,
			})
		}
	} else {
		type groupAcc struct {
			entry       TopEntry
			hasCPU      bool
			cpuSum      float64
			leaderPID   uint32
			leaderWS    uint64
			leaderCPU   float64
			leaderHasCP bool
			single      TopInput
		}
		groups := make(map[string]*groupAcc)
		for _, item := range items {
			if item.PID == 0 {
				continue
			}
			key := strings.ToLower(item.Name)
			if key == "" {
				key = fmt.Sprintf("pid:%d", item.PID)
			}
			g, ok := groups[key]
			if !ok {
				g = &groupAcc{
					entry: TopEntry{
						Name: item.Name,
					},
					leaderPID: item.PID,
					leaderWS:  item.WorkingSetBytes,
					single:    item,
				}
				if item.CPUPercent != nil {
					g.leaderCPU = *item.CPUPercent
					g.leaderHasCP = true
				}
				groups[key] = g
			} else if itemBeatsLeader(item, g.leaderPID, g.leaderWS, g.leaderCPU, g.leaderHasCP, metric) {
				g.entry.Name = item.Name
				g.leaderPID = item.PID
				g.leaderWS = item.WorkingSetBytes
				if item.CPUPercent != nil {
					g.leaderCPU = *item.CPUPercent
					g.leaderHasCP = true
				} else {
					g.leaderCPU = 0
					g.leaderHasCP = false
				}
			}
			g.entry.Count++
			g.entry.PIDs = append(g.entry.PIDs, item.PID)
			g.entry.WorkingSetBytes += item.WorkingSetBytes
			g.entry.PrivateWorkingSetBytes += item.PrivateWorkingSetBytes
			if item.CPUPercent != nil {
				g.hasCPU = true
				g.cpuSum += *item.CPUPercent
			}
		}
		for _, g := range groups {
			sort.Slice(g.entry.PIDs, func(i, j int) bool { return g.entry.PIDs[i] < g.entry.PIDs[j] })
			if g.hasCPU {
				v := clampCPUPercent(g.cpuSum)
				g.entry.CPUPercent = &v
			}
			if g.entry.Count == 1 {
				g.entry.PID = g.single.PID
				g.entry.StartedAt = g.single.StartedAt
				g.entry.StartTicks = g.single.StartTicks
				g.entry.ParentPID = g.single.ParentPID
				g.entry.ParentName = g.single.ParentName
			}
			out = append(out, g.entry)
		}
	}

	sortTopEntries(out, metric)
	if limit > 0 && len(out) > limit {
		out = out[:limit]
	}
	return out
}

// sortTopEntries orders ranked rows deterministically.
func sortTopEntries(out []TopEntry, metric TopMetric) {
	sort.Slice(out, func(i, j int) bool {
		a, b := out[i], out[j]
		if metric == TopMetricCPU {
			ac := float64(-1)
			if a.CPUPercent != nil {
				ac = *a.CPUPercent
			}
			bc := float64(-1)
			if b.CPUPercent != nil {
				bc = *b.CPUPercent
			}
			if ac != bc {
				return ac > bc
			}
		}
		if a.PrivateWorkingSetBytes != b.PrivateWorkingSetBytes {
			return a.PrivateWorkingSetBytes > b.PrivateWorkingSetBytes
		}
		if a.WorkingSetBytes != b.WorkingSetBytes {
			return a.WorkingSetBytes > b.WorkingSetBytes
		}
		an, bn := strings.ToLower(a.Name), strings.ToLower(b.Name)
		if an != bn {
			return an < bn
		}
		return firstPID(a) < firstPID(b)
	})
}

func itemBeatsLeader(item TopInput, leaderPID uint32, leaderWS uint64, leaderCPU float64, leaderHasCPU bool, metric TopMetric) bool {
	if metric == TopMetricCPU {
		ic := float64(-1)
		if item.CPUPercent != nil {
			ic = *item.CPUPercent
		}
		lc := float64(-1)
		if leaderHasCPU {
			lc = leaderCPU
		}
		if ic != lc {
			return ic > lc
		}
	}
	if item.WorkingSetBytes != leaderWS {
		return item.WorkingSetBytes > leaderWS
	}
	return item.PID < leaderPID
}

func clampCPUPercent(v float64) float64 {
	if v < 0 {
		return 0
	}
	if v > 100 {
		return 100
	}
	return v
}

func firstPID(e TopEntry) uint32 {
	if e.PID != 0 {
		return e.PID
	}
	if len(e.PIDs) > 0 {
		return e.PIDs[0]
	}
	return 0
}
