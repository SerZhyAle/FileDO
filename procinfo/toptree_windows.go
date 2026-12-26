//go:build windows

package procinfo

import (
	"slices"
	"strings"
)

// sessionPrograms start the programs of a session or of the system. A tree
// rooted at one of them would swallow every program, so their children are
// roots of their own.
var sessionPrograms = []string{"explorer.exe", "services.exe", "wininit.exe", "winlogon.exe"}

func isSessionProgram(name string) bool {
	return slices.ContainsFunc(sessionPrograms, func(s string) bool { return strings.EqualFold(s, name) })
}

// RankTopTrees sums memory per process tree and ranks the trees like
// RankTopEntries ranks by memory. An entry carries the name, PID and start of
// its root, and the numbers of every member. PID 0 is always skipped.
func RankTopTrees(items []TopInput, limit int) []TopEntry {
	all := make([]ProcessEntry, 0, len(items))
	byPID := make(map[uint32]TopInput, len(items))
	for _, item := range items {
		if item.PID == 0 {
			continue
		}
		byPID[item.PID] = item
		// Creation times are only compared with each other, so ticks serve.
		all = append(all, ProcessEntry{PID: item.PID, ParentPID: item.ParentPID, Name: item.Name, CreatedUnixNano: item.StartTicks})
	}
	order, _, parentOf, children := buildAdjacency(all)

	visited := make(map[uint32]bool, len(order))
	out := make([]TopEntry, 0, len(order))
	collect := func(root uint32) {
		r := byPID[root]
		e := TopEntry{
			Name: r.Name, PID: root, StartedAt: r.StartedAt, StartTicks: r.StartTicks,
			ParentPID: r.ParentPID, ParentName: r.ParentName,
		}
		visited[root] = true
		queue := []uint32{root}
		for len(queue) > 0 {
			pid := queue[0]
			queue = queue[1:]
			e.PIDs = append(e.PIDs, pid)
			e.WorkingSetBytes += byPID[pid].WorkingSetBytes
			e.PrivateWorkingSetBytes += byPID[pid].PrivateWorkingSetBytes
			if isSessionProgram(byPID[pid].Name) {
				continue
			}
			for _, child := range children[pid] {
				if !visited[child] {
					visited[child] = true
					queue = append(queue, child)
				}
			}
		}
		slices.Sort(e.PIDs)
		e.Count = len(e.PIDs)
		out = append(out, e)
	}
	for _, pid := range order {
		parent, ok := parentOf[pid]
		if !ok || isSessionProgram(byPID[parent].Name) {
			collect(pid)
		}
	}
	// What is left sits on or under a cycle of parent numbers.
	for _, pid := range order {
		if !visited[pid] {
			collect(pid)
		}
	}
	sortTopEntries(out, TopMetricMemory)
	if limit > 0 && len(out) > limit {
		out = out[:limit]
	}
	return out
}
