//go:build windows

package procinfo

import (
	"context"
	"slices"
	"testing"
)

func TestRankTopTrees(t *testing.T) {
	in := func(pid, parent uint32, name string, ws uint64) TopInput {
		return TopInput{PID: pid, ParentPID: parent, Name: name, PrivateWorkingSetBytes: ws, WorkingSetBytes: ws, StartTicks: int64(pid)}
	}
	got := RankTopTrees([]TopInput{
		in(0, 0, "[System Process]", 1000),
		in(10, 0, "Explorer.EXE", 50),
		in(20, 10, "ide.exe", 10),
		in(30, 20, "server.exe", 100),
		in(40, 30, "worker.exe", 200),
		in(50, 10, "other.exe", 60),
		// Started before the holder of its parent number: the number was reused.
		in(5, 20, "older.exe", 1),
	}, 3)
	if len(got) != 3 || got[0].PID != 20 || got[0].PrivateWorkingSetBytes != 310 || got[0].Count != 3 || !slices.Equal(got[0].PIDs, []uint32{20, 30, 40}) {
		t.Fatalf("unexpected tree ranking: %+v", got)
	}
	if got[1].PID != 50 || got[2].PID != 10 || got[2].Count != 1 {
		t.Fatalf("explorer must not absorb its children: %+v", got)
	}
	cycle := RankTopTrees([]TopInput{{PID: 1, ParentPID: 2, Name: "a"}, {PID: 2, ParentPID: 1, Name: "b"}}, 0)
	if len(cycle) != 1 || cycle[0].PID != 1 || cycle[0].Count != 2 {
		t.Fatalf("cycle: %+v", cycle)
	}
}

func TestTopProcesses_Tree(t *testing.T) {
	res, err := TopProcesses(context.Background(), TopOptions{Metric: TopMetricMemory, GroupByTree: true, GroupByName: true})
	if err != nil || !res.Tree || !res.Grouped || len(res.Entries) == 0 {
		t.Fatalf("tree ranking: %+v err=%v", res, err)
	}
	if _, err := TopProcesses(context.Background(), TopOptions{Metric: TopMetricCPU, GroupByTree: true}); err == nil {
		t.Fatal("expected an error for trees ranked by cpu")
	}
}
