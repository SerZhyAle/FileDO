//go:build windows

package procinfo

import (
	"context"
	"math"
	"testing"
	"time"
)

func ptrFloat64(v float64) *float64 { return &v }

func TestRankTopEntries_GroupByNameBeatsSingle(t *testing.T) {
	items := make([]TopInput, 0, 22)
	items = append(items, TopInput{PID: 0, Name: "[System Process]", WorkingSetBytes: 999_000_000})
	items = append(items, TopInput{PID: 500, Name: "big.exe", WorkingSetBytes: 80_000_000, StartedAt: "2026-12-23T10:00:00Z"})
	for i := 0; i < 20; i++ {
		name := "worker.exe"
		ws := uint64(5_000_000)
		if i == 10 {
			name = "Worker.EXE"
			ws = 6_000_000 // largest member sets canonical display casing
		}
		items = append(items, TopInput{PID: uint32(1000 + i), Name: name, WorkingSetBytes: ws})
	}

	grouped := RankTopEntries(items, TopMetricMemory, true, 10)
	if len(grouped) != 2 {
		t.Fatalf("expected 2 grouped entries, got %d", len(grouped))
	}
	if grouped[0].Name != "Worker.EXE" || grouped[0].Count != 20 || grouped[0].WorkingSetBytes != 101_000_000 {
		t.Fatalf("unexpected top grouped entry: %+v", grouped[0])
	}
	if grouped[0].PID != 0 || len(grouped[0].PIDs) != 20 || grouped[0].PIDs[0] != 1000 || grouped[0].PIDs[19] != 1019 {
		t.Fatalf("unexpected grouped PIDs: PID=%d PIDs=%v", grouped[0].PID, grouped[0].PIDs)
	}
	if grouped[1].Name != "big.exe" || grouped[1].Count != 1 || grouped[1].PID != 500 || grouped[1].StartedAt != "2026-12-23T10:00:00Z" {
		t.Fatalf("unexpected second grouped entry: %+v", grouped[1])
	}

	ungrouped := RankTopEntries(items, TopMetricMemory, false, 3)
	if len(ungrouped) != 3 {
		t.Fatalf("expected 3 ungrouped entries, got %d", len(ungrouped))
	}
	if ungrouped[0].Name != "big.exe" || ungrouped[0].PID != 500 || ungrouped[0].Count != 1 {
		t.Fatalf("expected big.exe first when ungrouped, got %+v", ungrouped[0])
	}
	if ungrouped[1].PID != 1010 || ungrouped[1].WorkingSetBytes != 6_000_000 {
		t.Fatalf("expected Worker.EXE (PID 1010) second when ungrouped, got %+v", ungrouped[1])
	}
}

func TestRankTopEntries_MemoryGoesByPrivateWorkingSet(t *testing.T) {
	// Shared pages inflate the full working set of a group; the order must
	// follow the private figure, the one Task Manager shows.
	got := RankTopEntries([]TopInput{
		{PID: 1, Name: "shared.exe", WorkingSetBytes: 500, PrivateWorkingSetBytes: 60},
		{PID: 2, Name: "shared.exe", WorkingSetBytes: 500, PrivateWorkingSetBytes: 60},
		{PID: 3, Name: "own.exe", WorkingSetBytes: 300, PrivateWorkingSetBytes: 200},
	}, TopMetricMemory, true, 10)
	if len(got) != 2 || got[0].Name != "own.exe" || got[1].PrivateWorkingSetBytes != 120 || got[1].WorkingSetBytes != 1000 {
		t.Fatalf("expected own.exe first by private working set, got %+v", got)
	}
}

func TestRankTopEntries_CPUGroupsAndClamps(t *testing.T) {
	items := make([]TopInput, 0, 22)
	items = append(items, TopInput{PID: 0, Name: "[System Process]", CPUPercent: ptrFloat64(95)})
	items = append(items, TopInput{PID: 10, Name: "single.exe", WorkingSetBytes: 50_000, CPUPercent: ptrFloat64(15)})
	for i := 0; i < 20; i++ {
		items = append(items, TopInput{PID: uint32(100 + i), Name: "helper.exe", WorkingSetBytes: 1_000, CPUPercent: ptrFloat64(1.0)})
	}
	grouped := RankTopEntries(items, TopMetricCPU, true, 10)
	if len(grouped) != 2 {
		t.Fatalf("expected 2 entries, got %d", len(grouped))
	}
	if grouped[0].Name != "helper.exe" || grouped[0].Count != 20 || grouped[0].CPUPercent == nil || math.Abs(*grouped[0].CPUPercent-20.0) > 1e-6 {
		t.Fatalf("unexpected grouped CPU top entry: %+v", grouped[0])
	}

	overflow := []TopInput{
		{PID: 1, Name: "burn.exe", CPUPercent: ptrFloat64(70)},
		{PID: 2, Name: "BURN.EXE", CPUPercent: ptrFloat64(60)},
	}
	clamped := RankTopEntries(overflow, TopMetricCPU, true, 10)
	if len(clamped) != 1 || clamped[0].CPUPercent == nil || *clamped[0].CPUPercent != 100 {
		t.Fatalf("expected group CPU%% clamped to 100, got %+v", clamped)
	}
}

func TestComputeCPUTopInputs_NormalizationAndPIDReuse(t *testing.T) {
	first := map[uint32]cpuSample{
		0:   {name: "[System Process]", createdUnixNano: 10, cpuTicks: 0},
		100: {name: "onecore.exe", createdUnixNano: 1000, cpuTicks: 500, workingSetBytes: 10},
		200: {name: "recycled.exe", createdUnixNano: 2000, cpuTicks: 100, workingSetBytes: 20},
		300: {name: "unknown.exe", createdUnixNano: 0, cpuTicks: 100, workingSetBytes: 30},
		400: {name: "jitter.exe", createdUnixNano: 4000, cpuTicks: 200, workingSetBytes: 40},
		500: {name: "over.exe", createdUnixNano: 5000, cpuTicks: 0, workingSetBytes: 50},
	}
	second := map[uint32]cpuSample{
		0:   {name: "[System Process]", createdUnixNano: 10, cpuTicks: 40_000_000},
		100: {name: "onecore.exe", createdUnixNano: 1000, cpuTicks: 10_000_500, workingSetBytes: 15}, // 1.0 s CPU on 4 cores = 25%
		200: {name: "recycled.exe", createdUnixNano: 9999, cpuTicks: 5_000_000, workingSetBytes: 25}, // PID reused
		300: {name: "unknown.exe", createdUnixNano: 0, cpuTicks: 5_000_000, workingSetBytes: 35},
		400: {name: "jitter.exe", createdUnixNano: 4000, cpuTicks: 150, workingSetBytes: 45},      // negative delta -> 0%
		500: {name: "over.exe", createdUnixNano: 5000, cpuTicks: 90_000_000, workingSetBytes: 55}, // clamped -> 100%
	}
	got := computeCPUTopInputs(first, second, time.Second, 4)
	byPID := make(map[uint32]TopInput, len(got))
	for _, in := range got {
		byPID[in.PID] = in
	}
	if len(byPID) != 3 {
		t.Fatalf("expected 3 valid entries (100, 400, 500), got %+v", got)
	}
	if math.Abs(*byPID[100].CPUPercent-25.0) > 1e-6 || byPID[100].WorkingSetBytes != 15 {
		t.Fatalf("PID 100 got cpu=%v ws=%d, want 25.0 and 15", *byPID[100].CPUPercent, byPID[100].WorkingSetBytes)
	}
	if *byPID[400].CPUPercent != 0 {
		t.Fatalf("PID 400 negative delta should clamp to 0, got %v", *byPID[400].CPUPercent)
	}
	if *byPID[500].CPUPercent != 100 {
		t.Fatalf("PID 500 overflow should clamp to 100, got %v", *byPID[500].CPUPercent)
	}
}

func TestValidateTopOptions(t *testing.T) {
	if opts, err := validateTopOptions(TopOptions{}); err != nil || opts.Metric != TopMetricMemory || opts.Limit != 10 {
		t.Fatalf("unexpected defaults: %+v err=%v", opts, err)
	}
	if _, err := validateTopOptions(TopOptions{Metric: TopMetricMemory, Sample: 50 * time.Millisecond}); err != nil {
		t.Fatalf("memory metric should ignore CPU sample range: %v", err)
	}
	if _, err := validateTopOptions(TopOptions{Metric: "disk"}); err == nil {
		t.Fatal("expected error for unsupported metric")
	}
	if _, err := validateTopOptions(TopOptions{Metric: TopMetricCPU, Sample: 50 * time.Millisecond}); err == nil {
		t.Fatal("expected error for sample below 100ms")
	}
	if _, err := validateTopOptions(TopOptions{Metric: TopMetricCPU, Sample: 31 * time.Second}); err == nil {
		t.Fatal("expected error for sample above 30s")
	}
	def := DefaultTopOptions(TopMetricCPU)
	if !def.GroupByName || def.Limit != 10 || def.Sample != time.Second {
		t.Fatalf("unexpected DefaultTopOptions: %+v", def)
	}
}

func TestTopProcesses_LiveMemoryAndCPU(t *testing.T) {
	memRes, err := TopProcesses(context.Background(), DefaultTopOptions(TopMetricMemory))
	if err != nil {
		t.Fatalf("TopProcesses memory failed: %v", err)
	}
	if memRes.Metric != TopMetricMemory || !memRes.Grouped || memRes.TotalProcesses < 1 || len(memRes.Entries) == 0 {
		t.Fatalf("unexpected memory result: %+v", memRes)
	}
	for i, e := range memRes.Entries {
		for _, pid := range e.PIDs {
			if pid == 0 {
				t.Fatalf("memory result included PID 0: %+v", e)
			}
		}
		if i > 0 && memRes.Entries[i-1].PrivateWorkingSetBytes < e.PrivateWorkingSetBytes {
			t.Fatalf("memory result not sorted descending at %d: %d < %d", i, memRes.Entries[i-1].PrivateWorkingSetBytes, e.PrivateWorkingSetBytes)
		}
	}

	// The list comes from the system process list, so a process this user may
	// not open (PID 4) is ranked like any other.
	all := DefaultTopOptions(TopMetricMemory)
	all.GroupByName, all.Limit = false, 100_000
	every, err := TopProcesses(context.Background(), all)
	if err != nil {
		t.Fatalf("TopProcesses ungrouped failed: %v", err)
	}
	seenSystem := false
	for _, e := range every.Entries {
		seenSystem = seenSystem || e.PID == 4
	}
	if !seenSystem {
		t.Fatal("PID 4 is missing: processes that cannot be opened were dropped")
	}

	cpuRes, err := TopProcesses(context.Background(), TopOptions{
		Metric:      TopMetricCPU,
		Limit:       5,
		Sample:      150 * time.Millisecond,
		GroupByName: true,
	})
	if err != nil {
		t.Fatalf("TopProcesses cpu failed: %v", err)
	}
	if cpuRes.Metric != TopMetricCPU || !cpuRes.Grouped || cpuRes.SampleMs < 100 || cpuRes.TotalProcesses < 1 || len(cpuRes.Entries) == 0 {
		t.Fatalf("unexpected cpu result: %+v", cpuRes)
	}
	for i, e := range cpuRes.Entries {
		if e.CPUPercent == nil || *e.CPUPercent < 0 || *e.CPUPercent > 100 {
			t.Fatalf("invalid cpuPercent in entry %+v", e)
		}
		for _, pid := range e.PIDs {
			if pid == 0 {
				t.Fatalf("cpu result included PID 0: %+v", e)
			}
		}
		if i > 0 && *cpuRes.Entries[i-1].CPUPercent < *e.CPUPercent {
			t.Fatalf("cpu result not sorted descending at %d: %v < %v", i, *cpuRes.Entries[i-1].CPUPercent, *e.CPUPercent)
		}
	}
}
