package procinfo

import (
	"sort"
	"strings"

	"filedo/fsx"
)

// TreeNode represents one process and its PID-reuse-safe descendants.
type TreeNode struct {
	Process  ProcessEntry `json:"process"`
	Depth    int          `json:"depth"`
	Children []TreeNode   `json:"children,omitempty"`
}

func buildAdjacency(all []ProcessEntry) (uniqueOrder []uint32, byPID map[uint32]ProcessEntry, parentOf map[uint32]uint32, children map[uint32][]uint32) {
	byPID = make(map[uint32]ProcessEntry, len(all))
	uniqueOrder = make([]uint32, 0, len(all))
	for _, entry := range all {
		if _, exists := byPID[entry.PID]; exists {
			continue
		}
		byPID[entry.PID] = entry
		uniqueOrder = append(uniqueOrder, entry.PID)
	}
	sort.Slice(uniqueOrder, func(i, j int) bool { return uniqueOrder[i] < uniqueOrder[j] })

	parentOf = make(map[uint32]uint32, len(uniqueOrder))
	children = make(map[uint32][]uint32, len(uniqueOrder))
	for _, pid := range uniqueOrder {
		child := byPID[pid]
		ppid := child.ParentPID
		if ppid == 0 || ppid == child.PID {
			continue
		}
		parent, ok := byPID[ppid]
		if !ok {
			continue
		}
		if parent.CreatedUnixNano > 0 && child.CreatedUnixNano > 0 && parent.CreatedUnixNano > child.CreatedUnixNano {
			continue
		}
		parentOf[child.PID] = parent.PID
		children[parent.PID] = append(children[parent.PID], child.PID)
	}
	for ppid := range children {
		sort.Slice(children[ppid], func(i, j int) bool { return children[ppid][i] < children[ppid][j] })
	}
	return uniqueOrder, byPID, parentOf, children
}

// BuildTree constructs a deterministic, cycle-safe and PID-reuse-safe process
// forest from all. A parent -> child link is created only when parent exists
// in all, parent.PID != 0, parent.PID != child.PID, and (when both creation
// times are known) parent.CreatedUnixNano <= child.CreatedUnixNano.
//
// When roots is empty, roots are processes with no valid parent in all (plus
// the lowest-PID member of any isolated cycle). When roots is non-empty,
// duplicate or missing root PIDs are ignored and any requested root that is
// already a descendant of another requested root is omitted so subtrees are
// not emitted twice.
func BuildTree(all []ProcessEntry, roots []uint32) []TreeNode {
	uniqueOrder, byPID, parentOf, children := buildAdjacency(all)
	if len(uniqueOrder) == 0 {
		return nil
	}

	hasAncestorIn := func(pid uint32, set map[uint32]bool) bool {
		seen := map[uint32]bool{pid: true}
		cur, ok := parentOf[pid]
		for ok {
			if set[cur] {
				return true
			}
			if seen[cur] {
				return false
			}
			seen[cur] = true
			cur, ok = parentOf[cur]
		}
		return false
	}

	inCycle := func(pid uint32) bool {
		seen := map[uint32]bool{}
		cur, ok := parentOf[pid]
		for ok {
			if cur == pid {
				return true
			}
			if seen[cur] {
				return false
			}
			seen[cur] = true
			cur, ok = parentOf[cur]
		}
		return false
	}

	path := make(map[uint32]bool)
	emitted := make(map[uint32]bool)
	out := make([]TreeNode, 0)

	if len(roots) == 0 {
		for _, pid := range uniqueOrder {
			if _, hasParent := parentOf[pid]; !hasParent {
				out = append(out, buildTreeNode(pid, 0, byPID, children, path, emitted))
			}
		}
		for _, pid := range uniqueOrder {
			if !emitted[pid] {
				out = append(out, buildTreeNode(pid, 0, byPID, children, path, emitted))
			}
		}
		return out
	}

	rootSet := make(map[uint32]bool, len(roots))
	candidates := make([]uint32, 0, len(roots))
	for _, r := range roots {
		if _, exists := byPID[r]; !exists || rootSet[r] {
			continue
		}
		rootSet[r] = true
		candidates = append(candidates, r)
	}
	if len(candidates) == 0 {
		return nil
	}
	sort.Slice(candidates, func(i, j int) bool { return candidates[i] < candidates[j] })

	kept := make(map[uint32]bool, len(candidates))
	chosen := make([]uint32, 0, len(candidates))
	for _, r := range candidates {
		if !hasAncestorIn(r, rootSet) {
			kept[r] = true
			chosen = append(chosen, r)
		}
	}
	for _, r := range candidates {
		if kept[r] || !inCycle(r) {
			continue
		}
		if !hasAncestorIn(r, kept) {
			kept[r] = true
			chosen = append(chosen, r)
		}
	}
	sort.Slice(chosen, func(i, j int) bool { return chosen[i] < chosen[j] })
	for _, r := range chosen {
		out = append(out, buildTreeNode(r, 0, byPID, children, path, emitted))
	}
	return out
}

func buildTreeNode(pid uint32, depth int, byPID map[uint32]ProcessEntry, children map[uint32][]uint32, path, emitted map[uint32]bool) TreeNode {
	path[pid] = true
	emitted[pid] = true
	node := TreeNode{
		Process: byPID[pid],
		Depth:   depth,
	}
	for _, cpid := range children[pid] {
		if path[cpid] {
			continue
		}
		node.Children = append(node.Children, buildTreeNode(cpid, depth+1, byPID, children, path, emitted))
	}
	delete(path, pid)
	return node
}

// DescendantsOf returns all PID-reuse-safe descendants of rootPID in
// deterministic breadth-first order (siblings sorted by PID, parents before
// children). Reversing the returned slice yields a leaves-first stop order.
func DescendantsOf(all []ProcessEntry, rootPID uint32) []ProcessEntry {
	_, byPID, _, children := buildAdjacency(all)
	if _, ok := byPID[rootPID]; !ok {
		return nil
	}
	visited := map[uint32]bool{rootPID: true}
	queue := append([]uint32(nil), children[rootPID]...)
	var out []ProcessEntry
	for len(queue) > 0 {
		pid := queue[0]
		queue = queue[1:]
		if visited[pid] {
			continue
		}
		visited[pid] = true
		out = append(out, byPID[pid])
		queue = append(queue, children[pid]...)
	}
	return out
}

// MatchName reports whether a process called name is the program want, in any
// letter case; .exe may be left out and * and ? stand for any text and any
// letter, as in Get-Process.
func MatchName(name, want string) bool {
	if strings.ContainsAny(want, "*?") {
		return fsx.MatchName(want, name) || fsx.MatchName(want+".exe", name)
	}
	return strings.EqualFold(name, want) || strings.EqualFold(name, want+".exe")
}
