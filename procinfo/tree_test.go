package procinfo

import (
	"reflect"
	"testing"
)

func TestBuildTree_MultiLevelAndPIDSorting(t *testing.T) {
	all := []ProcessEntry{
		{PID: 30, ParentPID: 10, Name: "c.exe", CreatedUnixNano: 300},
		{PID: 20, ParentPID: 10, Name: "b.exe", CreatedUnixNano: 200},
		{PID: 40, ParentPID: 20, Name: "d.exe", CreatedUnixNano: 400},
		{PID: 10, ParentPID: 999, Name: "a.exe", CreatedUnixNano: 100}, // missing parent -> root
	}
	roots := BuildTree(all, nil)
	if len(roots) != 1 || roots[0].Process.PID != 10 || roots[0].Depth != 0 {
		t.Fatalf("unexpected roots: %+v", roots)
	}
	if len(roots[0].Children) != 2 {
		t.Fatalf("expected 2 children under 10, got %+v", roots[0].Children)
	}
	if roots[0].Children[0].Process.PID != 20 || roots[0].Children[1].Process.PID != 30 {
		t.Fatalf("expected children sorted by PID [20, 30], got [%d, %d]",
			roots[0].Children[0].Process.PID, roots[0].Children[1].Process.PID)
	}
	if roots[0].Children[0].Depth != 1 || len(roots[0].Children[0].Children) != 1 ||
		roots[0].Children[0].Children[0].Process.PID != 40 || roots[0].Children[0].Children[0].Depth != 2 {
		t.Fatalf("unexpected grandchild: %+v", roots[0].Children[0])
	}
}

func TestBuildTree_RejectsYoungerParentPIDReuse(t *testing.T) {
	all := []ProcessEntry{
		{PID: 10, Name: "recycled.exe", CreatedUnixNano: 500},
		{PID: 20, ParentPID: 10, Name: "orphan.exe", CreatedUnixNano: 200}, // older than recycled parent
		{PID: 30, Name: "unknown-parent.exe", CreatedUnixNano: 0},
		{PID: 40, ParentPID: 30, Name: "linked.exe", CreatedUnixNano: 400}, // unknown parent time -> still linked
	}
	roots := BuildTree(all, nil)
	gotRoots := make([]uint32, 0, len(roots))
	for _, r := range roots {
		gotRoots = append(gotRoots, r.Process.PID)
	}
	wantRoots := []uint32{10, 20, 30}
	if !reflect.DeepEqual(gotRoots, wantRoots) {
		t.Fatalf("got roots %v, want %v", gotRoots, wantRoots)
	}
	if len(roots[0].Children) != 0 {
		t.Fatalf("recycled parent 10 must not adopt older child 20: %+v", roots[0].Children)
	}
	if len(roots[2].Children) != 1 || roots[2].Children[0].Process.PID != 40 {
		t.Fatalf("unknown parent creation time should still link child 40: %+v", roots[2].Children)
	}
}

func TestBuildTree_RejectsSelfParentAndPIDZero(t *testing.T) {
	all := []ProcessEntry{
		{PID: 0, Name: "[System Process]", CreatedUnixNano: 0},
		{PID: 4, ParentPID: 0, Name: "System", CreatedUnixNano: 100},
		{PID: 15, ParentPID: 15, Name: "self.exe", CreatedUnixNano: 200},
	}
	roots := BuildTree(all, nil)
	if len(roots) != 3 {
		t.Fatalf("expected 3 separate roots (0, 4, 15), got %+v", roots)
	}
	for _, r := range roots {
		if len(r.Children) != 0 {
			t.Fatalf("expected no children on root %d, got %+v", r.Process.PID, r.Children)
		}
	}
}

func TestBuildTree_CycleGuard(t *testing.T) {
	all := []ProcessEntry{
		{PID: 10, ParentPID: 20, Name: "a.exe", CreatedUnixNano: 100},
		{PID: 20, ParentPID: 10, Name: "b.exe", CreatedUnixNano: 100},
		{PID: 30, ParentPID: 20, Name: "c.exe", CreatedUnixNano: 200},
	}
	forest := BuildTree(all, nil)
	if len(forest) != 1 || forest[0].Process.PID != 10 {
		t.Fatalf("expected single cycle root 10, got %+v", forest)
	}
	if len(forest[0].Children) != 1 || forest[0].Children[0].Process.PID != 20 {
		t.Fatalf("expected 10 -> 20, got %+v", forest[0].Children)
	}
	if len(forest[0].Children[0].Children) != 1 || forest[0].Children[0].Children[0].Process.PID != 30 {
		t.Fatalf("expected 20 -> 30, got %+v", forest[0].Children[0].Children)
	}

	filtered := BuildTree(all, []uint32{20, 10, 30})
	if len(filtered) != 1 || filtered[0].Process.PID != 10 {
		t.Fatalf("expected filtered cycle roots to dedup to [10], got %+v", filtered)
	}
}

func TestBuildTree_DeduplicatesNestedRoots(t *testing.T) {
	all := []ProcessEntry{
		{PID: 10, Name: "root.exe", CreatedUnixNano: 100},
		{PID: 20, ParentPID: 10, Name: "child.exe", CreatedUnixNano: 200},
		{PID: 30, ParentPID: 20, Name: "grandchild.exe", CreatedUnixNano: 300},
		{PID: 100, Name: "wrap-parent.exe", CreatedUnixNano: 100},
		{PID: 50, ParentPID: 100, Name: "wrap-child.exe", CreatedUnixNano: 200}, // PID smaller than parent
	}
	trees := BuildTree(all, []uint32{30, 10, 20, 10, 999, 50, 100})
	gotRoots := make([]uint32, 0, len(trees))
	for _, node := range trees {
		gotRoots = append(gotRoots, node.Process.PID)
	}
	wantRoots := []uint32{10, 100}
	if !reflect.DeepEqual(gotRoots, wantRoots) {
		t.Fatalf("got deduped roots %v, want %v", gotRoots, wantRoots)
	}
}

func TestDescendantsOf_OrderAndGuards(t *testing.T) {
	all := []ProcessEntry{
		{PID: 10, Name: "parent.exe", CreatedUnixNano: 100},
		{PID: 25, ParentPID: 10, Name: "child-b.exe", CreatedUnixNano: 200},
		{PID: 20, ParentPID: 10, Name: "child-a.exe", CreatedUnixNano: 200},
		{PID: 40, ParentPID: 20, Name: "grand.exe", CreatedUnixNano: 300},
		{PID: 50, ParentPID: 10, Name: "older-reuse.exe", CreatedUnixNano: 50}, // younger parent PID reuse
	}
	desc := DescendantsOf(all, 10)
	got := make([]uint32, 0, len(desc))
	for _, d := range desc {
		got = append(got, d.PID)
	}
	want := []uint32{20, 25, 40}
	if !reflect.DeepEqual(got, want) {
		t.Fatalf("DescendantsOf(10) = %v, want %v", got, want)
	}
	if missing := DescendantsOf(all, 9999); missing != nil {
		t.Fatalf("expected nil for missing root, got %+v", missing)
	}

	cycle := []ProcessEntry{
		{PID: 1, ParentPID: 2, CreatedUnixNano: 100},
		{PID: 2, ParentPID: 1, CreatedUnixNano: 100},
	}
	cdesc := DescendantsOf(cycle, 1)
	if len(cdesc) != 1 || cdesc[0].PID != 2 {
		t.Fatalf("DescendantsOf cycle expected [2], got %+v", cdesc)
	}
}

func TestMatchName(t *testing.T) {
	for _, c := range []struct {
		name, want string
		match      bool
	}{
		{"pwsh.exe", "pwsh", true}, {"pwsh.exe", "PWSH.EXE", true}, {"my.app.exe", "my.app", true}, {"System", "system", true},
		{"pwsh.exe", "pw", false}, {"pwsh-preview.exe", "pwsh", false}, {"pwsh", "pwsh.exe", false},
		{"filedo_win.exe", "FileDO*", true}, {"filedo_win.exe", "filedo_???", true}, {"filedo_win.exe", "filedo_???.exe", true}, {"pwsh.exe", "filedo*", false},
	} {
		if got := MatchName(c.name, c.want); got != c.match {
			t.Errorf("MatchName(%q, %q) = %v", c.name, c.want, got)
		}
	}
}
