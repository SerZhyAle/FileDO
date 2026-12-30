//go:build windows

package procinfo

import (
	"context"
	"errors"
	"fmt"
	"sort"
	"strings"
	"unsafe"

	"filedo/cmdmask"

	"golang.org/x/sys/windows"
)

// ProcessEntry holds an enriched snapshot row for one running process.
type ProcessEntry struct {
	PID             uint32   `json:"pid"`
	ParentPID       uint32   `json:"parentPid"`
	Name            string   `json:"name"`
	ParentName      string   `json:"parentName,omitempty"`
	Path            string   `json:"path,omitempty"`
	WorkingSetBytes *uint64  `json:"workingSetBytes,omitempty"`
	StartedAt       string   `json:"startedAt,omitempty"`
	CreatedUnixNano int64    `json:"createdUnixNano,omitempty"`
	StartTicks      int64    `json:"startTicks,omitempty"`
	SessionID       *uint32  `json:"sessionId,omitempty"`
	CPUSeconds      *float64 `json:"cpuSeconds,omitempty"`
	HandleCount     *uint32  `json:"handleCount,omitempty"`
	ThreadCount     *uint32  `json:"threadCount,omitempty"`
	PrivateBytes    *uint64  `json:"privateBytes,omitempty"` // committed, not shared
	CommandLine     string   `json:"commandLine,omitempty"`
	DetailsRefused  bool     `json:"detailsRefused,omitempty"`

	// Read with IncludeDetails.
	PeakWorkingSetBytes *uint64 `json:"peakWorkingSetBytes,omitempty"`
	PeakPrivateBytes    *uint64 `json:"peakPrivateBytes,omitempty"`
}

// SnapshotOptions controls what Snapshot reads and filters.
type SnapshotOptions struct {
	IncludeDetails bool
	CmdLineQuery   string
	NameFilter     string
	PIDFilter      uint32
	HasPIDFilter   bool
	Want           func(pid uint32, name string) bool // nil: every process
}

// MatchCommandLine reports whether needle occurs inside cmdLine
// (case-insensitive). An empty needle matches every command line.
func MatchCommandLine(cmdLine, needle string) bool {
	if needle == "" {
		return true
	}
	return strings.Contains(strings.ToLower(cmdLine), strings.ToLower(needle))
}

func maskAndMatchCommandLine(raw, query string) (masked string, matched bool) {
	return cmdmask.Mask(raw), MatchCommandLine(raw, query)
}

// rawProcess is one record of the system information call. Windows tells these
// for every process, including those the caller has no right to open.
type rawProcess struct {
	pid             uint32
	parentPID       uint32
	name            string
	workingSet      uint64
	privateWS       uint64 // the figure Task Manager shows as memory
	createdUnixNano int64  // 0 when not told
	cpuTicks        uint64 // kernel + user, 100 ns units
	handles         uint32
	threads         uint32
	privateBytes    uint64
	peakWorkingSet  uint64
	peakPrivate     uint64
}

// filetimeUnixNano converts a raw FILETIME value; 0 stays 0 (not told).
func filetimeUnixNano(ft int64) int64 {
	if ft <= 0 {
		return 0
	}
	f := windows.Filetime{LowDateTime: uint32(ft), HighDateTime: uint32(ft >> 32)}
	return f.Nanoseconds()
}

// enumerateRawProcesses reads the process list with the system information
// call. CreateToolhelp32Snapshot asks Windows the same question and then copies
// the answer through a section object, which cost most of a one-process query
// (FILEDO-1115).
func enumerateRawProcesses(ctx context.Context) ([]rawProcess, error) {
	buf, err := systemProcessInformation(ctx)
	if err != nil {
		return nil, fmt.Errorf("read the process list: %w", err)
	}

	raw := make([]rawProcess, 0, 512)
	for offset := uintptr(0); ; {
		info := (*windows.SYSTEM_PROCESS_INFORMATION)(unsafe.Pointer(&buf[offset]))
		r := rawProcess{
			pid:             uint32(info.UniqueProcessID),
			parentPID:       uint32(info.InheritedFromUniqueProcessID),
			workingSet:      uint64(info.WorkingSetSize),
			privateWS:       uint64(max(info.WorkingSetPrivateSize, 0)),
			createdUnixNano: filetimeUnixNano(info.CreateTime),
			cpuTicks:        uint64(max(info.KernelTime, 0) + max(info.UserTime, 0)),
			handles:         info.HandleCount,
			threads:         info.NumberOfThreads,
			privateBytes:    uint64(info.PrivatePageCount),
			peakWorkingSet:  uint64(info.PeakWorkingSetSize),
			peakPrivate:     uint64(info.PeakPagefileUsage),
		}
		switch {
		case r.pid == 0:
			// The idle process has no image; this is the name the snapshot gave it.
			r.name = "[System Process]"
		case info.ImageName.Buffer != nil:
			r.name = windows.UTF16ToString(unsafe.Slice(info.ImageName.Buffer, int(info.ImageName.Length)/2))
		}
		raw = append(raw, r)
		if info.NextEntryOffset == 0 {
			return raw, nil
		}
		offset += uintptr(info.NextEntryOffset)
	}
}

// systemProcessInformation returns the SystemProcessInformation records. The
// list grows between two calls, so a buffer that is too small is asked again
// with room to spare.
func systemProcessInformation(ctx context.Context) ([]byte, error) {
	size := uint32(1 << 20)
	for attempt := 0; attempt < 8; attempt++ {
		if ctx.Err() != nil {
			return nil, ctx.Err()
		}
		buf := make([]byte, size)
		var need uint32
		err := windows.NtQuerySystemInformation(windows.SystemProcessInformation, unsafe.Pointer(&buf[0]), size, &need)
		if err == nil {
			return buf, nil
		}
		if !errors.Is(err, windows.STATUS_INFO_LENGTH_MISMATCH) {
			return nil, err
		}
		size = max(need, size) + 1<<18
	}
	return nil, errors.New("the process list kept growing")
}

// Snapshot enumerates running processes, enriches matching rows with image
// path, working set, creation time, PID-reuse-safe parent name, and (when
// IncludeDetails or CmdLineQuery is set) session ID, CPU seconds, and a
// cmdmask-redacted command line. It returns matching entries sorted by PID
// together with the total process count seen in the system snapshot.
func Snapshot(ctx context.Context, opts SnapshotOptions) ([]ProcessEntry, int, error) {
	raw, err := enumerateRawProcesses(ctx)
	if err != nil {
		return nil, 0, err
	}
	rawByPID := make(map[uint32]rawProcess, len(raw))
	for _, r := range raw {
		rawByPID[r.pid] = r
	}

	includeDetails := opts.IncludeDetails || opts.CmdLineQuery != ""
	entries := make([]ProcessEntry, 0)
	knownCreated := make(map[uint32]int64, len(raw))
	triedParent := make(map[uint32]bool, len(raw))

	for _, r := range raw {
		if ctx.Err() != nil {
			return nil, 0, ctx.Err()
		}
		if opts.NameFilter != "" && !MatchName(r.name, opts.NameFilter) {
			continue
		}
		if opts.HasPIDFilter && r.pid != opts.PIDFilter {
			continue
		}
		if opts.Want != nil && !opts.Want(r.pid, r.name) {
			continue
		}

		pe := ProcessEntry{
			PID:       r.pid,
			ParentPID: r.parentPID,
			Name:      r.name,
		}
		if includeDetails {
			pe.SessionID = SessionID(r.pid)
			pe.HandleCount, pe.ThreadCount, pe.PrivateBytes = &r.handles, &r.threads, &r.privateBytes
			pe.PeakWorkingSetBytes, pe.PeakPrivateBytes = &r.peakWorkingSet, &r.peakPrivate
		}

		if r.pid == 0 {
			if opts.CmdLineQuery != "" {
				continue
			}
			entries = append(entries, pe)
			continue
		}

		triedParent[r.pid] = true
		p, openErr := Open(r.pid)
		if openErr != nil {
			if includeDetails && errors.Is(openErr, windows.ERROR_ACCESS_DENIED) {
				pe.DetailsRefused = true
			}
			if opts.CmdLineQuery != "" {
				continue
			}
			entries = append(entries, pe)
			continue
		}

		pe.Path = p.Path()
		pe.WorkingSetBytes = p.WorkingSet()
		started, createdNano, cpuTicks, hasTimes := p.timesRaw()
		if hasTimes {
			pe.StartedAt = started
			pe.CreatedUnixNano = createdNano
			pe.StartTicks = StartTicks(createdNano)
			if createdNano > 0 {
				knownCreated[r.pid] = createdNano
			}
			if includeDetails {
				seconds := float64(cpuTicks) / 1e7
				pe.CPUSeconds = &seconds
			}
		}

		if includeDetails {
			rawCmd, cmdErr := p.CommandLine()
			masked, matched := maskAndMatchCommandLine(rawCmd, opts.CmdLineQuery)
			pe.CommandLine = masked
			if cmdErr != nil || pe.Path == "" {
				pe.DetailsRefused = true
			}
			if !matched {
				p.Close()
				continue
			}
		}
		p.Close()
		entries = append(entries, pe)
	}

	for i := range entries {
		ppid := entries[i].ParentPID
		if ppid == 0 || ppid == entries[i].PID {
			continue
		}
		parentRaw, ok := rawByPID[ppid]
		if !ok {
			continue
		}
		if entries[i].CreatedUnixNano > 0 {
			pCreated, hasCreated := knownCreated[ppid]
			if !hasCreated && !triedParent[ppid] {
				triedParent[ppid] = true
				if pp, openErr := Open(ppid); openErr == nil {
					_, pCreated, _, _ = pp.timesRaw()
					pp.Close()
					if pCreated > 0 {
						knownCreated[ppid] = pCreated
					}
				}
			}
			if pCreated > 0 && pCreated > entries[i].CreatedUnixNano {
				continue
			}
		}
		entries[i].ParentName = parentRaw.name
	}

	sort.Slice(entries, func(i, j int) bool { return entries[i].PID < entries[j].PID })
	return entries, len(raw), nil
}

// Ancestors walks parent links from pid nearest-first using a single system
// process snapshot (zero process handles opened). It stops on zero/self/cycle/
// missing parents, PID reuse (parent created after child), or maxDepth
// (defaults to 12 when <= 0). If pid is not present, it returns nil, nil.
func Ancestors(ctx context.Context, pid uint32, maxDepth int) ([]ProcessEntry, error) {
	if maxDepth <= 0 {
		maxDepth = 12
	}
	raw, err := enumerateRawProcesses(ctx)
	if err != nil {
		return nil, err
	}
	byPID := make(map[uint32]rawProcess, len(raw))
	for _, r := range raw {
		byPID[r.pid] = r
	}
	cur, ok := byPID[pid]
	if !ok {
		return nil, nil
	}
	visited := map[uint32]bool{pid: true}
	out := make([]ProcessEntry, 0, min(maxDepth, 8))
	for len(out) < maxDepth {
		if ctx.Err() != nil {
			return nil, ctx.Err()
		}
		ppid := cur.parentPID
		if ppid == 0 || ppid == cur.pid || visited[ppid] {
			break
		}
		parent, exists := byPID[ppid]
		if !exists {
			break
		}
		if parent.createdUnixNano > 0 && cur.createdUnixNano > 0 && parent.createdUnixNano > cur.createdUnixNano {
			break
		}
		visited[ppid] = true
		out = append(out, ProcessEntry{
			PID:             parent.pid,
			ParentPID:       parent.parentPID,
			Name:            parent.name,
			CreatedUnixNano: parent.createdUnixNano,
			StartTicks:      StartTicks(parent.createdUnixNano),
		})
		cur = parent
	}
	return out, nil
}
