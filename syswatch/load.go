package syswatch

import (
	"cmp"
	"slices"

	"filedo/histstore"
)

// The rows of a load line (design of FILEDO-0984, section 5).
const (
	// loadTop is how many processes are named by private memory and how many by processor use.
	loadTop = 10
	// loadGrew is how many bytes of private memory a process must gain since the last sample to be named.
	loadGrew = 64 << 20
)

// loadKey names a process. A PID is reused, so the start time is part of the name.
type loadKey struct {
	pid   uint32
	start int64 // Unix ms
}

// loadProc is one process of one listing.
type loadProc struct {
	loadKey
	name    string
	private uint64 // bytes
	working uint64 // bytes
	cpuTime uint64 // user plus kernel, 100 ns
}

// loadSys is the processor time of the whole computer since boot, 100 ns. The kernel time
// includes the idle time.
type loadSys struct{ idle, kernel, user uint64 }

// loadMem is the memory of the computer, bytes.
type loadMem struct{ total, avail, commit, limit uint64 }

// loadPrev is what the sampler keeps of a process from one sample to the next.
type loadPrev struct {
	private uint64
	cpuTime uint64
}

// loadState is what the sampler keeps from one line to the next.
type loadState struct {
	at    int64 // Unix ms of the previous sample; 0 before the first one
	busy  uint64
	total uint64
	prev  map[loadKey]loadPrev
}

// loadMeasured is one process of a sample with its processor use and its growth.
type loadMeasured struct {
	p      loadProc
	cpu    float64 // percent of the whole computer
	growth uint64  // bytes of private memory gained since the last sample
}

// build makes the load line of one sample from the listing taken at now, the memory and the
// processor times, against the state of the previous sample, and moves the state on. It makes
// no Windows call, so the tests give it made-up listings.
func build(now int64, mem loadMem, sys loadSys, cur []loadProc, st *loadState, ncpu int) histstore.Sample {
	total := sys.kernel + sys.user
	busy := sub(total, sys.idle)
	smp := histstore.Sample{
		CPU:         percentOf(sub(busy, st.busy), sub(total, st.total), 1),
		MemTotal:    mem.total,
		MemAvail:    mem.avail,
		Commit:      mem.commit,
		CommitLimit: mem.limit,
	}
	next := make(map[loadKey]loadPrev, len(cur))
	ms := make([]loadMeasured, 0, len(cur))
	for _, p := range cur {
		old, seen := st.prev[p.loadKey]
		var used uint64
		var from int64
		var growth uint64
		switch {
		case seen:
			// The same process as at the last sample: its time since then.
			used, from = sub(p.cpuTime, old.cpuTime), st.at
			growth = sub(p.private, old.private)
		case st.at == 0:
			// The first sample: no earlier one to grow from, time since the process started.
			used, from = p.cpuTime, p.start
		default:
			// A new process, or a reused PID: it counts its time and its memory from its own start.
			used, from = p.cpuTime, max(p.start, st.at)
			growth = p.private
		}
		m := loadMeasured{p: p, growth: growth}
		if wall := now - from; wall > 0 {
			m.cpu = percentOf(used, uint64(wall)*10000, ncpu)
		}
		ms = append(ms, m)
		next[p.loadKey] = loadPrev{private: p.private, cpuTime: p.cpuTime}
	}
	smp.Procs = pick(ms)
	st.at, st.busy, st.total, st.prev = now, busy, total, next
	return smp
}

// pick names the first loadTop processes by private memory, the first loadTop by processor
// use, and every process that grew by loadGrew or more. A process is named once. The rows
// come back by private memory, largest first.
func pick(ms []loadMeasured) []histstore.LoadProc {
	byMem := slices.Clone(ms)
	slices.SortFunc(byMem, func(a, b loadMeasured) int {
		return cmp.Or(cmp.Compare(b.p.private, a.p.private), cmp.Compare(a.p.pid, b.p.pid))
	})
	byCPU := slices.Clone(ms)
	slices.SortFunc(byCPU, func(a, b loadMeasured) int {
		return cmp.Or(cmp.Compare(b.cpu, a.cpu), cmp.Compare(a.p.pid, b.p.pid))
	})
	named := map[loadKey]bool{}
	var out []histstore.LoadProc
	add := func(m loadMeasured) {
		if named[m.p.loadKey] {
			return
		}
		named[m.p.loadKey] = true
		out = append(out, histstore.LoadProc{PID: m.p.pid, Start: m.p.start, Name: m.p.name,
			Private: m.p.private, Working: m.p.working, CPU: m.cpu})
	}
	for _, m := range byMem[:min(loadTop, len(byMem))] {
		add(m)
	}
	for _, m := range byCPU[:min(loadTop, len(byCPU))] {
		add(m)
	}
	for _, m := range ms {
		if m.growth >= loadGrew {
			add(m)
		}
	}
	slices.SortFunc(out, func(a, b histstore.LoadProc) int {
		return cmp.Or(cmp.Compare(b.Private, a.Private), cmp.Compare(a.PID, b.PID))
	})
	return out
}

// percentOf is used / (wall * ncpu) in percent, held between 0 and 100. Both times are 100 ns.
func percentOf(used, wall uint64, ncpu int) float64 {
	if wall == 0 || ncpu <= 0 {
		return 0
	}
	p := 100 * float64(used) / (float64(wall) * float64(ncpu))
	return min(max(p, 0), 100)
}

// sub is a - b, never below zero (a counter that did not move forward).
func sub(a, b uint64) uint64 {
	if a < b {
		return 0
	}
	return a - b
}
