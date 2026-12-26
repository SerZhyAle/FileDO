//go:build windows

package main

import (
	"context"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"slices"
	"strconv"
	"strings"
	"testing"
	"time"

	"filedo/procinfo"
	"filedo/servwire"

	"golang.org/x/sys/windows"
)

// TestHelperScratchProcess is a self-re-exec helper spawned by process query
// and stop tests so tests never depend on external Windows binaries.
func TestHelperScratchProcess(t *testing.T) {
	if os.Getenv("FILEDO_TEST_SCRATCH_PROC") != "1" {
		return
	}
	if os.Getenv("FILEDO_TEST_SPAWN_CHILD") == "1" {
		child := exec.Command(os.Args[0], "-test.run=^TestHelperScratchProcess$", "--", "--marker="+os.Getenv("FILEDO_TEST_CHILD_MARKER"))
		child.Env = append(os.Environ(), "FILEDO_TEST_SCRATCH_PROC=1", "FILEDO_TEST_SPAWN_CHILD=0")
		if err := child.Start(); err != nil {
			fmt.Fprintf(os.Stderr, "spawn child: %v\n", err)
			os.Exit(2)
		}
		if ready := os.Getenv("FILEDO_TEST_CHILD_PID_FILE"); ready != "" {
			_ = os.WriteFile(ready, []byte(strconv.Itoa(child.Process.Pid)), 0644)
		}
		defer func() {
			_ = child.Process.Kill()
			_, _ = child.Process.Wait()
		}()
	}
	if ready := os.Getenv("FILEDO_TEST_READY_FILE"); ready != "" {
		_ = os.WriteFile(ready, []byte(strconv.Itoa(os.Getpid())), 0644)
	}
	time.Sleep(60 * time.Second)
}

func startScratchProcess(t *testing.T, marker string, childMarker string) (parent *exec.Cmd, childPID uint32) {
	t.Helper()
	dir := t.TempDir()
	readyFile := filepath.Join(dir, "ready.pid")
	childPidFile := filepath.Join(dir, "child.pid")
	cmd := exec.Command(os.Args[0], "-test.run=^TestHelperScratchProcess$", "--", "--marker="+marker)
	env := append(os.Environ(),
		"FILEDO_TEST_SCRATCH_PROC=1",
		"FILEDO_TEST_READY_FILE="+readyFile,
	)
	if childMarker != "" {
		env = append(env,
			"FILEDO_TEST_SPAWN_CHILD=1",
			"FILEDO_TEST_CHILD_MARKER="+childMarker,
			"FILEDO_TEST_CHILD_PID_FILE="+childPidFile,
		)
	}
	cmd.Env = env
	if err := cmd.Start(); err != nil {
		t.Fatalf("start scratch process %s: %v", marker, err)
	}
	t.Cleanup(func() {
		if childPID != 0 {
			killPIDIfAlive(childPID)
		}
		if cmd.Process != nil {
			_ = cmd.Process.Kill()
			_, _ = cmd.Process.Wait()
		}
	})
	waitForPIDFile(t, readyFile)
	if childMarker != "" {
		childPID = waitForPIDFile(t, childPidFile)
	}
	return cmd, childPID
}

func waitForPIDFile(t *testing.T, path string) uint32 {
	t.Helper()
	deadline := time.Now().Add(30 * time.Second) // a fully loaded PC starts programs slowly
	for time.Now().Before(deadline) {
		b, err := os.ReadFile(path)
		if err == nil {
			n, perr := strconv.ParseUint(strings.TrimSpace(string(b)), 10, 32)
			if perr == nil && n > 0 {
				return uint32(n)
			}
		}
		time.Sleep(20 * time.Millisecond)
	}
	t.Fatalf("timed out waiting for PID file %s", path)
	return 0
}

func isProcessAlive(pid uint32) bool {
	h, err := windows.OpenProcess(windows.PROCESS_QUERY_LIMITED_INFORMATION|windows.SYNCHRONIZE, false, pid)
	if err != nil {
		return false
	}
	defer windows.CloseHandle(h)
	ev, err := windows.WaitForSingleObject(h, 0)
	return err == nil && ev == uint32(windows.WAIT_TIMEOUT)
}

func waitForExit(pid uint32, timeout time.Duration) bool {
	deadline := time.Now().Add(timeout)
	for time.Now().Before(deadline) {
		if !isProcessAlive(pid) {
			return true
		}
		time.Sleep(20 * time.Millisecond)
	}
	return !isProcessAlive(pid)
}

func killPIDIfAlive(pid uint32) {
	h, err := windows.OpenProcess(windows.PROCESS_TERMINATE, false, pid)
	if err != nil {
		return
	}
	defer windows.CloseHandle(h)
	_ = windows.TerminateProcess(h, 1)
}

func findTreeNodeByPID(nodes []procinfo.TreeNode, pid uint32) *procinfo.TreeNode {
	for i := range nodes {
		if nodes[i].Process.PID == pid {
			return &nodes[i]
		}
		if found := findTreeNodeByPID(nodes[i].Children, pid); found != nil {
			return found
		}
	}
	return nil
}

func TestQueryProcessesExtendedArgsValidation(t *testing.T) {
	validCases := [][]string{
		{"--cmdline", "hello"},
		{"--cmdline=hello"},
		{"--tree"},
		{"--top", "memory", "--limit", "5"},
		{"--top=cpu", "--sample=200ms", "--no-group", "--limit=3"},
		{"--pid=123", "--name=foo.exe", "--details"},
		{"--pid=1", "--pid", "2", "--name", "foo.exe", "--name=bar*"},
	}
	for _, args := range validCases {
		if _, err := parseQueryProcessArgs(args); err != nil {
			t.Errorf("parseQueryProcessArgs(%v) unexpected error: %v", args, err)
		}
	}

	invalidCases := [][]string{
		{"--sample", "200ms"},
		{"--top", "memory", "--sample", "200ms"},
		{"--sample", "10ms", "--top", "cpu"},
		{"--sample", "60s", "--top", "cpu"},
		{"--no-group"},
		{"--top", "disk"},
		{"--top", "memory", "--tree"},
		{"--top", "memory", "--name", "foo.exe"},
		{"--top", "memory", "--pid", "4"},
		{"--top", "memory", "--cmdline", "foo"},
		{"--limit", "0"},
		{"--limit", "501"},
		{"--tree=true"},
		{"--no-group=false"},
		{"--details=true"},
		{"--cmdline", "a", "--cmdline", "b"},
		{"--cmdline", "   "},
	}
	for _, args := range invalidCases {
		_, err := parseQueryProcessArgs(args)
		if err == nil {
			t.Errorf("parseQueryProcessArgs(%v): expected exit 10 error, got nil", args)
			continue
		}
		if code := failureExitCode(err); code != 10 {
			t.Errorf("parseQueryProcessArgs(%v): exit code = %d, want 10 (err=%v)", args, code, err)
		}
	}

	// queryValueOptions must protect new value options from stripQueryNoHist.
	stripped, saw := stripQueryNoHist([]string{"processes", "--cmdline", "nohist", "nohist"})
	if !saw || len(stripped) != 3 || stripped[2] != "nohist" {
		t.Errorf("stripQueryNoHist(--cmdline nohist nohist) = %v, saw=%v; want [processes --cmdline nohist], saw=true", stripped, saw)
	}
	stripped, saw = stripQueryNoHist([]string{"processes", "--pid", "123", "--top", "cpu", "--sample", "200ms", "nohist"})
	if !saw || len(stripped) != 7 {
		t.Errorf("stripQueryNoHist trailing nohist = %v, saw=%v; want len 7, saw=true", stripped, saw)
	}
}

func TestQueryProcessesCmdlineTreeAndParentName(t *testing.T) {
	token := fmt.Sprintf("filedo-1104-%d", time.Now().UnixNano())
	markerA := token + "-alpha"
	markerB := token + "-beta"
	childMarker := token + "-child"

	procA, childPID := startScratchProcess(t, markerA, childMarker)
	procB, _ := startScratchProcess(t, markerB, "")
	pidA := uint32(procA.Process.Pid)
	pidB := uint32(procB.Process.Pid)

	// --cmdline must find only procA and never procB.
	resetRunOutcome()
	data, lines, err := queryProcesses(context.Background(), []string{"--cmdline", markerA})
	if err != nil {
		t.Fatalf("queryProcesses --cmdline: %v", err)
	}
	procs := data["processes"].([]queryProcess)
	if len(procs) != 1 || procs[0].PID != pidA {
		t.Fatalf("--cmdline %s returned %+v, want only PID %d", markerA, procs, pidA)
	}
	if procs[0].ParentName == "" {
		t.Errorf("expected non-empty parentName for PID %d", pidA)
	}
	if !strings.Contains(procs[0].CommandLine, markerA) {
		t.Errorf("expected commandLine to contain %q, got %q", markerA, procs[0].CommandLine)
	}
	if len(lines) < 2 || !strings.Contains(lines[1], markerA) {
		t.Errorf("expected text output to include %q, got %v", markerA, lines)
	}

	// --cmdline with --tree must include procA and its child process.
	resetRunOutcome()
	data, lines, err = queryProcesses(context.Background(), []string{"--cmdline=" + markerA, "--tree"})
	if err != nil {
		t.Fatalf("queryProcesses --cmdline --tree: %v", err)
	}
	tree, ok := data["tree"].([]procinfo.TreeNode)
	if !ok || len(tree) != 1 {
		t.Fatalf("--tree returned %T len=%d, want 1 root", data["tree"], len(tree))
	}
	root := findTreeNodeByPID(tree, pidA)
	if root == nil {
		t.Fatalf("root PID %d missing from tree: %+v", pidA, tree)
	}
	if findTreeNodeByPID(root.Children, childPID) == nil {
		t.Fatalf("child PID %d missing under root %d: %+v (lines=%v)", childPID, pidA, root.Children, lines)
	}
	if !isProcessAlive(pidB) {
		t.Errorf("sibling PID %d unexpectedly exited", pidB)
	}
}

func TestQueryProcessesTopMemoryAndCPU(t *testing.T) {
	exeName := filepath.Base(os.Args[0])
	marker := fmt.Sprintf("filedo-1104-top-%d", time.Now().UnixNano())
	p1, _ := startScratchProcess(t, marker+"-1", "")
	p2, _ := startScratchProcess(t, marker+"-2", "")

	// Grouped memory top: entries sorted descending, valid working sets matching live process data.
	resetRunOutcome()
	data, lines, err := queryProcesses(context.Background(), []string{"--top", "memory", "--limit", "5"})
	if err != nil {
		t.Fatalf("queryProcesses --top memory: %v", err)
	}
	topMem, ok := data["top"].(*procinfo.TopResult)
	if !ok || topMem == nil {
		t.Fatalf("data[top] = %T, want *procinfo.TopResult", data["top"])
	}
	if topMem.Metric != procinfo.TopMetricMemory || !topMem.Grouped {
		t.Fatalf("topMem = {metric:%q grouped:%v}, want memory grouped", topMem.Metric, topMem.Grouped)
	}
	if len(topMem.Entries) == 0 || len(topMem.Entries) > 5 {
		t.Fatalf("topMem entries len = %d, want 1..5", len(topMem.Entries))
	}
	for i := 1; i < len(topMem.Entries); i++ {
		if topMem.Entries[i].PrivateWorkingSetBytes > topMem.Entries[i-1].PrivateWorkingSetBytes {
			t.Errorf("topMem not sorted descending at %d: %d > %d", i, topMem.Entries[i].PrivateWorkingSetBytes, topMem.Entries[i-1].PrivateWorkingSetBytes)
		}
	}
	if len(lines) < 2 || !strings.Contains(lines[0], "memory (grouped)") {
		t.Errorf("unexpected --top memory header: %v", lines)
	}

	// Verify grouped entry aggregates multiple live instances against procinfo.TopProcesses.
	live, err := procinfo.TopProcesses(context.Background(), procinfo.TopOptions{
		Metric:      procinfo.TopMetricMemory,
		Limit:       200,
		GroupByName: true,
	})
	if err != nil {
		t.Fatalf("procinfo.TopProcesses(memory): %v", err)
	}
	foundGroup := false
	for _, e := range live.Entries {
		if strings.EqualFold(e.Name, exeName) {
			foundGroup = true
			if e.Count < 3 {
				t.Errorf("expected grouped %s count >= 3 (test + 2 scratch), got %d", exeName, e.Count)
			}
			break
		}
	}
	if !foundGroup {
		t.Errorf("live grouped top memory did not include %s", exeName)
	}

	// Ungrouped memory top.
	resetRunOutcome()
	data, lines, err = queryProcesses(context.Background(), []string{"--top", "memory", "--no-group", "--limit", "5"})
	if err != nil {
		t.Fatalf("queryProcesses --top memory --no-group: %v", err)
	}
	ungrouped := data["top"].(*procinfo.TopResult)
	if ungrouped.Grouped {
		t.Errorf("--no-group returned Grouped=true")
	}
	for _, e := range ungrouped.Entries {
		if e.Count != 1 || e.PID == 0 {
			t.Errorf("ungrouped entry invalid: %+v", e)
		}
	}
	if len(lines) < 2 || !strings.Contains(lines[0], "ungrouped") {
		t.Errorf("unexpected --top memory --no-group header: %v", lines)
	}

	// CPU top with short sample window.
	resetRunOutcome()
	data, lines, err = queryProcesses(context.Background(), []string{"--top", "cpu", "--sample", "200ms", "--limit", "5"})
	if err != nil {
		t.Fatalf("queryProcesses --top cpu: %v", err)
	}
	topCPU := data["top"].(*procinfo.TopResult)
	if topCPU.Metric != procinfo.TopMetricCPU || !topCPU.Grouped || topCPU.SampleMs < 150 {
		t.Fatalf("topCPU = {metric:%q grouped:%v sampleMs:%d}, want cpu grouped >=150ms", topCPU.Metric, topCPU.Grouped, topCPU.SampleMs)
	}
	if len(topCPU.Entries) == 0 || len(topCPU.Entries) > 5 {
		t.Fatalf("topCPU entries len = %d, want 1..5", len(topCPU.Entries))
	}
	for i, e := range topCPU.Entries {
		if e.CPUPercent == nil || *e.CPUPercent < 0 || *e.CPUPercent > 100 {
			t.Errorf("topCPU[%d].CPUPercent out of [0,100]: %v", i, e.CPUPercent)
		}
		if i > 0 && *topCPU.Entries[i].CPUPercent > *topCPU.Entries[i-1].CPUPercent {
			t.Errorf("topCPU not sorted descending at %d: %v > %v", i, *topCPU.Entries[i].CPUPercent, *topCPU.Entries[i-1].CPUPercent)
		}
	}
	if len(lines) < 2 || !strings.Contains(lines[0], "CPU (grouped") {
		t.Errorf("unexpected --top cpu header: %v", lines)
	}

	if !isProcessAlive(uint32(p1.Process.Pid)) || !isProcessAlive(uint32(p2.Process.Pid)) {
		t.Errorf("scratch processes should still be alive after read-only top queries")
	}
}

func TestQueryProcessesCmdlineUsesServiceBackfill(t *testing.T) {
	needle := "filedo-service-backfill-marker-1104"
	pipeOfProcesses(t, func(_ context.Context, req *servwire.Request, _ windows.Token) *servwire.Answer {
		out := make([]servwire.Process, 0, len(req.Processes))
		for _, p := range req.Processes {
			out = append(out, servwire.Process{
				PID:         p.PID,
				CommandLine: "synthetic.exe --flag " + needle,
			})
		}
		return &servwire.Answer{OK: true, Processes: out}
	})
	resetRunOutcome()
	// Query self with --cmdline; service only fills missing fields, so verify no crash and proper filtering.
	data, _, err := queryProcesses(context.Background(), []string{"--pid", strconv.Itoa(os.Getpid()), "--cmdline", needle})
	if err != nil {
		t.Fatalf("queryProcesses backfill: %v", err)
	}
	if got := data["processes"].([]queryProcess); len(got) != 0 {
		t.Errorf("self command line did not contain %q, yet matched: %+v", needle, got)
	}
}

func TestQueryProcessesSeveralNamesAndPIDs(t *testing.T) {
	me, parent := uint32(os.Getpid()), uint32(os.Getppid())
	exe, err := os.Executable()
	if err != nil {
		t.Fatal(err)
	}
	name := filepath.Base(exe)
	pids := []string{"--pid", fmt.Sprint(me), "--pid", fmt.Sprint(parent)}
	for _, c := range []struct {
		args   []string
		listed []uint32
	}{
		{pids, []uint32{me, parent}},
		{append([]string{"--name", name, "--name", "no-such-program"}, pids...), []uint32{me}},
		{append([]string{"--name", "no-such-program"}, pids...), nil},
	} {
		for _, tree := range []bool{false, true} {
			args := c.args
			if tree {
				args = append(slices.Clone(args), "--tree")
			}
			data, _, err := queryProcesses(context.Background(), args)
			if err != nil {
				t.Fatalf("%v: %v", args, err)
			}
			var got []uint32
			for _, p := range data["processes"].([]queryProcess) {
				got = append(got, p.PID)
			}
			slices.Sort(got)
			slices.Sort(c.listed)
			if !slices.Equal(got, c.listed) {
				t.Errorf("%v listed %v, want %v", args, got, c.listed)
			}
		}
	}
}
