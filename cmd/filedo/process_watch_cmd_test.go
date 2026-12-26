//go:build windows

package main

import (
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"testing"
	"time"

	"filedo/procinfo"
	"filedo/procwatch"
)

func scratchWatchTarget(t *testing.T) string {
	t.Helper()
	p, _ := startScratchProcess(t, fmt.Sprintf("filedo-1247-watch-%d", time.Now().UnixNano()), "")
	return strconv.Itoa(p.Process.Pid)
}

func TestQueryMemorySnapshot(t *testing.T) {
	for _, group := range []string{"name", "tree", "none"} {
		resetRunOutcome()
		data, lines, err := queryMemory(inspectContext(), []string{"--group", group, "--limit", "3"})
		if err != nil {
			t.Fatalf("query memory --group %s: %v", group, err)
		}
		host := data["memory"].(*procinfo.HostMemoryInfo)
		if host.TotalPhysicalBytes == nil || host.LoadPercent == nil || host.CommitTotalBytes == nil ||
			host.CommitLimitBytes == nil || host.PageFileTotals == nil {
			t.Fatalf("host figures missing: %+v", host)
		}
		top := data["top"].(*procinfo.TopResult)
		if n := len(top.Entries); n == 0 || n > 3 || top.Tree != (group == "tree") {
			t.Fatalf("--group %s: %d entries, tree %v", group, n, top.Tree)
		}
		if len(lines) < 6 {
			t.Fatalf("text answer too short: %v", lines)
		}
	}
	for _, bad := range [][]string{{"--group", "x"}, {"--limit", "0"}, {"--limit"}, {"--what"}} {
		if _, _, err := queryMemory(inspectContext(), bad); err == nil || failureExitCode(err) != 10 {
			t.Errorf("query memory %v: err %v, want exit 10", bad, err)
		}
	}
}

func TestQueryProcessDetailsCounters(t *testing.T) {
	pid := scratchWatchTarget(t)
	resetRunOutcome()
	data, lines, err := queryProcesses(inspectContext(), []string{"--pid", pid, "--details"})
	if err != nil {
		t.Fatal(err)
	}
	items := data["processes"].([]queryProcess)
	if len(items) != 1 {
		t.Fatalf("%d processes, want 1", len(items))
	}
	p := items[0]
	if p.WorkingSetBytes == nil || p.PrivateBytes == nil || p.PeakWorkingSetBytes == nil || p.PeakPrivateBytes == nil ||
		p.HandleCount == nil || p.ThreadCount == nil || p.GDIObjects == nil || p.UserObjects == nil {
		t.Fatalf("figures missing: %+v", p)
	}
	if *p.PeakWorkingSetBytes == 0 || !strings.Contains(strings.Join(lines, "\n"), "private ") {
		t.Fatalf("peak %d, lines %v", *p.PeakWorkingSetBytes, lines)
	}
}

func TestProcessWatchBudgets(t *testing.T) {
	pid := scratchWatchTarget(t)
	samples := filepath.Join(t.TempDir(), "samples.csv")
	base := []string{"watch", "--pid", pid, "--interval", "100ms", "--duration", "350ms"}

	data, err := runProcessStopForTest(t, append(base, "--max-private", "4GB", "--max-handles=100000", "--samples", samples)...)
	if err != nil {
		t.Fatalf("generous budget: %v", err)
	}
	res := data["watch"].(*procwatch.Result)
	p := res.Summary.PrivateBytes
	if res.Verdict != procwatch.Held || p.Min == nil || p.Median == nil || p.Peak == nil || p.SlopePerSecond == nil {
		t.Fatalf("generous budget: %+v", res)
	}
	raw, err := os.ReadFile(samples)
	if err != nil {
		t.Fatal(err)
	}
	if rows := strings.Count(string(raw), "\n"); rows != res.Samples+1 {
		t.Fatalf("sample file has %d lines, want header + %d", rows, res.Samples)
	}
	if _, err := runProcessStopForTest(t, append(base, "--samples", samples)...); err == nil || failureExitCode(err) != 10 {
		t.Fatalf("existing sample file: %v, want exit 10", err)
	}

	_, err = runProcessStopForTest(t, append(base, "--max-private", "1KB")...)
	if !errors.Is(err, errDefect) || !strings.Contains(err.Error(), "privateBytes") || !strings.Contains(err.Error(), "over 1") {
		t.Fatalf("tight budget: %v, want a defect naming privateBytes and its peak", err)
	}

	_, err = runProcessStopForTest(t, "watch", "--name", "filedo-1247-absent.exe")
	if err == nil || failureExitCode(err) != 2 {
		t.Fatalf("absent name: %v, want exit 2", err)
	}
}

func TestProcessWatchArgs(t *testing.T) {
	g, err := parseGrowthBudget("1MB/m")
	if err != nil || g.Bytes != 1<<20 || g.Per != time.Minute {
		t.Fatalf("growth = %+v, %v", g, err)
	}
	for _, bad := range []string{
		"", "--pid 1 --name a.exe", "--pid 0", "--pid 1 --interval 1ms", "--pid 1 --duration 0s",
		"--pid 1 --max-private 0", "--pid 1 --max-growth 1MB", "--pid 1 --samples x.txt", "--pid 1 --pid 2",
	} {
		if _, err := parseProcessWatchArgs(strings.Fields(bad)); err == nil || failureExitCode(err) != 10 {
			t.Errorf("%q: err %v, want exit 10", bad, err)
		}
	}
	for _, fn := range mcpFuncs {
		if fn.command == "process.watch" || fn.command == "query.memory" {
			t.Errorf("%s must stay local", fn.command)
		}
	}
}
