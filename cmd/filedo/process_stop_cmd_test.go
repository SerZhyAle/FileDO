//go:build windows

package main

import (
	"context"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"strconv"
	"testing"
	"time"

	"filedo/procstop"
)

func runProcessStopForTest(t *testing.T, args ...string) (map[string]any, error) {
	t.Helper()
	resetRunOutcome()
	savedDry := activeDryRun()
	defer setActiveDryRun(savedDry)

	filtered, dryOpts, derr := extractDryRunFlags(args)
	if derr != nil {
		t.Fatalf("extractDryRunFlags(%v): %v", args, derr)
	}
	setActiveDryRun(dryOpts)
	hl := NewHistoryLogger(append([]string{"filedo", "process"}, filtered...))
	hl.enabled = false
	err := handleProcessCommand(filtered, hl)
	return currentRun.data, err
}

func TestProcessStopWiringAndLocalOnly(t *testing.T) {
	if got := verbOf("process"); got != "process" {
		t.Errorf("verbOf(process) = %q, want process", got)
	}
	if got := verbOf("proc"); got != "process" {
		t.Errorf("verbOf(proc) = %q, want process", got)
	}
	if !jobRunNotQueueable["process"] {
		t.Errorf("process must be in jobRunNotQueueable")
	}
	if appCmdFirstWords["process"] {
		t.Errorf("process must never be in appCmdFirstWords")
	}
	for _, fn := range mcpFuncs {
		if fn.command == "process.stop" {
			t.Errorf("process.stop must never be exposed in mcpFuncs")
		}
	}
}

func TestProcessStopNameOnlyAndGuardRefusals(t *testing.T) {
	exeName := filepath.Base(os.Args[0])
	token := fmt.Sprintf("filedo-1104-stop-%d", time.Now().UnixNano())
	p1, _ := startScratchProcess(t, token+"-1", "")
	p2, _ := startScratchProcess(t, token+"-2", "")
	pid1 := uint32(p1.Process.Pid)
	pid2 := uint32(p2.Process.Pid)

	// Name-only call must exit 10, list matching processes in data["matches"], and stop none.
	data, err := runProcessStopForTest(t, "stop", "--name", exeName)
	if err == nil || failureExitCode(err) != 10 {
		t.Fatalf("name-only stop err = %v (code %d), want exit 10", err, failureExitCode(err))
	}
	matches, ok := data["matches"].([]queryProcess)
	if !ok {
		t.Fatalf("data[matches] = %T, want []queryProcess", data["matches"])
	}
	seen1, seen2 := false, false
	for _, m := range matches {
		if m.PID == pid1 {
			seen1 = true
		}
		if m.PID == pid2 {
			seen2 = true
		}
	}
	if !seen1 || !seen2 {
		t.Errorf("name-only matches missed scratch PIDs (%d:%v, %d:%v)", pid1, seen1, pid2, seen2)
	}
	if !isProcessAlive(pid1) || !isProcessAlive(pid2) {
		t.Fatalf("name-only refusal stopped a running process")
	}

	// PID without --name or --started must exit 10.
	_, err = runProcessStopForTest(t, "stop", "--pid", strconv.Itoa(int(pid1)))
	if err == nil || failureExitCode(err) != 10 {
		t.Errorf("pid without guard err = %v (code %d), want exit 10", err, failureExitCode(err))
	}

	// Wrong expected name must be refused (exit 12) and leave process alive.
	_, err = runProcessStopForTest(t, "stop", "--pid", strconv.Itoa(int(pid1)), "--name", "definitely-wrong.exe", "--force")
	if failureExitCode(err) != 12 || jsonRefusalReason(err) != reasonNameMismatch {
		t.Errorf("wrong name err = %v, want exit 12 %s", err, reasonNameMismatch)
	}
	if !isProcessAlive(pid1) {
		t.Fatalf("wrong expected name stopped PID %d", pid1)
	}

	// Wrong expected start time must be refused (exit 12) and leave process alive.
	_, err = runProcessStopForTest(t, "stop", "--pid", strconv.Itoa(int(pid1)), "--started", "2000-01-01T00:00:00Z", "--force")
	if failureExitCode(err) != 12 || jsonRefusalReason(err) != reasonStartTimeMismatch {
		t.Errorf("wrong started err = %v, want exit 12 %s", err, reasonStartTimeMismatch)
	}
	if status, reason := machineStatusAndReason(VerdictNotProven, 12, "", jsonRefusalReason(err), false); status != "refused" || reason != reasonStartTimeMismatch {
		t.Errorf("wrong started answer = %q %q, want refused %s", status, reason, reasonStartTimeMismatch)
	}
	if !isProcessAlive(pid1) {
		t.Fatalf("wrong expected started stopped PID %d", pid1)
	}

	// Self PID and PID 4 must exit 12.
	_, err = runProcessStopForTest(t, "stop", "--pid", strconv.Itoa(os.Getpid()), "--name", exeName, "--force")
	if err == nil || failureExitCode(err) != 12 {
		t.Errorf("self stop err = %v (code %d), want exit 12", err, failureExitCode(err))
	}
	_, err = runProcessStopForTest(t, "stop", "--pid", "4", "--name", "System", "--force")
	if err == nil || failureExitCode(err) != 12 {
		t.Errorf("PID 4 stop err = %v (code %d), want exit 12", err, failureExitCode(err))
	}

	// Non-existent PID must exit 11 and populate alreadyGone.
	data, err = runProcessStopForTest(t, "stop", "--pid", "4194300", "--name", "absent.exe", "--force")
	if err == nil || failureExitCode(err) != 11 {
		t.Errorf("missing PID stop err = %v (code %d), want exit 11", err, failureExitCode(err))
	}
	if gone, ok := data["alreadyGone"].([]procstop.Entry); !ok || len(gone) != 1 {
		t.Errorf("expected 1 alreadyGone entry for missing PID, got %+v", data["alreadyGone"])
	}
}

func TestProcessStopDryRunSelectiveAndTree(t *testing.T) {
	exeName := filepath.Base(os.Args[0])
	token := fmt.Sprintf("filedo-1104-exec-%d", time.Now().UnixNano())
	markerA := token + "-a"
	markerB := token + "-b"
	childMarker := token + "-child"

	procA, childPID := startScratchProcess(t, markerA, childMarker)
	procB, _ := startScratchProcess(t, markerB, "")
	pidA := uint32(procA.Process.Pid)
	pidB := uint32(procB.Process.Pid)

	// Find procA via --cmdline to exercise the full owner criterion end to end.
	resetRunOutcome()
	qData, _, err := queryProcesses(context.Background(), []string{"--cmdline", markerA})
	if err != nil {
		t.Fatalf("queryProcesses --cmdline %s: %v", markerA, err)
	}
	found := qData["processes"].([]queryProcess)
	if len(found) != 1 || found[0].PID != pidA {
		t.Fatalf("expected only PID %d for %s, got %+v", pidA, markerA, found)
	}

	// --dry-run with --tree plans parent + child and stops neither.
	data, err := runProcessStopForTest(t, "stop", "--pid="+strconv.Itoa(int(pidA)), "--name="+exeName, "--tree", "--force", "--dry-run")
	if err != nil {
		t.Fatalf("dry-run stop err = %v, want nil", err)
	}
	if dry, _ := data["dryRun"].(bool); !dry {
		t.Errorf("data[dryRun] = %v, want true", data["dryRun"])
	}
	planned := data["planned"].([]procstop.Entry)
	if len(planned) < 2 {
		t.Fatalf("expected >= 2 planned entries for --tree dry-run, got %+v", planned)
	}
	if !isProcessAlive(pidA) || !isProcessAlive(childPID) || !isProcessAlive(pidB) {
		t.Fatalf("dry-run stopped a process")
	}

	// Windowless child without --force returns defect (exit 1) and stays alive.
	data, err = runProcessStopForTest(t, "stop", "--pid", strconv.Itoa(int(pidA)), "--name", exeName, "--wait", "200ms")
	if err == nil || !errors.Is(err, errDefect) {
		t.Fatalf("stop without --force err = %v, want errDefect (exit 1)", err)
	}
	if still, ok := data["stillRunning"].([]procstop.Entry); !ok || len(still) != 1 || still[0].PID != pidA {
		t.Errorf("expected pidA in stillRunning, got %+v", data["stillRunning"])
	}
	if !isProcessAlive(pidA) {
		t.Fatalf("stop without --force terminated windowless PID %d", pidA)
	}

	// --tree --force stops procA and its child while procB keeps running.
	data, err = runProcessStopForTest(t, "stop", "--pid", strconv.Itoa(int(pidA)), "--name", exeName, "--tree", "--force")
	if err != nil {
		t.Fatalf("tree force stop err = %v, want nil", err)
	}
	if !waitForExit(pidA, 3*time.Second) {
		t.Errorf("parent PID %d did not exit", pidA)
	}
	if !waitForExit(childPID, 3*time.Second) {
		t.Errorf("child PID %d did not exit", childPID)
	}
	if !isProcessAlive(pidB) {
		t.Errorf("unrelated sibling PID %d unexpectedly exited", pidB)
	}
	stopped := data["stopped"].([]procstop.Entry)
	if len(stopped) < 2 {
		t.Errorf("expected >= 2 stopped entries, got %+v", stopped)
	}
	results, ok := data["results"].([]processStopItemResult)
	if !ok || len(results) != 1 || results[0].PID != pidA || results[0].Status != "stopped" {
		t.Errorf("expected single stopped item in results[], got %+v", data["results"])
	}
}

func TestProcessStopParseFlags(t *testing.T) {
	// Repeated --pid (deduped) and --name (case-insensitive deduped).
	p, err := parseProcessStopArgs([]string{"--pid", "10", "--pid", "20", "--pid", "10", "--name", "a.exe", "--name", "B.exe", "--name", "A.EXE"})
	if err != nil {
		t.Fatalf("parse repeated flags: %v", err)
	}
	if len(p.pids) != 2 || p.pids[0] != 10 || p.pids[1] != 20 {
		t.Fatalf("pids = %v, want [10 20]", p.pids)
	}
	if len(p.names) != 2 || p.names[0] != "a.exe" || p.names[1] != "B.exe" {
		t.Fatalf("names = %v, want [a.exe B.exe]", p.names)
	}

	// Bare --wait before another flag and trailing --wait default to 5s.
	p, err = parseProcessStopArgs([]string{"--pid", "10", "--name", "a.exe", "--wait", "--force"})
	if err != nil || p.wait != 5*time.Second || !p.force {
		t.Fatalf("bare --wait before --force: p=%+v err=%v", p, err)
	}
	p, err = parseProcessStopArgs([]string{"--pid", "10", "--name", "a.exe", "--wait"})
	if err != nil || p.wait != 5*time.Second {
		t.Fatalf("trailing bare --wait: p=%+v err=%v", p, err)
	}

	// stripProcessNoHist must not swallow nohist after bare --wait.
	stripped, sawNoHist := stripProcessNoHist([]string{"stop", "--pid", "10", "--name", "a.exe", "--wait", "nohist"})
	if !sawNoHist {
		t.Fatalf("expected stripProcessNoHist to detect nohist after bare --wait")
	}
	p, err = parseProcessStopArgs(stripped[1:])
	if err != nil || p.wait != 5*time.Second {
		t.Fatalf("bare --wait before nohist: p=%+v err=%v", p, err)
	}

	// Omitted --wait leaves wait=0 (procstop.DefaultWait = 3s).
	p, err = parseProcessStopArgs([]string{"--pid", "10", "--name", "a.exe"})
	if err != nil || p.wait != 0 {
		t.Fatalf("omitted --wait: p=%+v err=%v", p, err)
	}

	// --wait bounds remain [MinWait, MaxWait].
	if _, err := parseProcessStopArgs([]string{"--pid", "10", "--name", "a.exe", "--wait", "10ms"}); failureExitCode(err) != 10 {
		t.Errorf("--wait 10ms err=%v, want exit 10", err)
	}
	if _, err := parseProcessStopArgs([]string{"--pid", "10", "--name", "a.exe", "--wait", "61s"}); failureExitCode(err) != 10 {
		t.Errorf("--wait 61s err=%v, want exit 10", err)
	}
	if _, err := parseProcessStopArgs([]string{"--pid", "10", "--name", "a.exe", "--wait="}); failureExitCode(err) != 10 {
		t.Errorf("--wait= err=%v, want exit 10", err)
	}

	// --settle accepts [0, MaxWait] and rejects negative / over MaxWait / invalid.
	p, err = parseProcessStopArgs([]string{"--pid", "10", "--name", "a.exe", "--settle", "0s"})
	if err != nil || !p.hasSettle || p.settle != 0 {
		t.Fatalf("--settle 0s: p=%+v err=%v", p, err)
	}
	p, err = parseProcessStopArgs([]string{"--pid", "10", "--name", "a.exe", "--settle", "60s"})
	if err != nil || p.settle != 60*time.Second {
		t.Fatalf("--settle 60s: p=%+v err=%v", p, err)
	}
	if _, err := parseProcessStopArgs([]string{"--pid", "10", "--name", "a.exe", "--settle", "-1s"}); failureExitCode(err) != 10 {
		t.Errorf("--settle -1s err=%v, want exit 10", err)
	}
	if _, err := parseProcessStopArgs([]string{"--pid", "10", "--name", "a.exe", "--settle", "61s"}); failureExitCode(err) != 10 {
		t.Errorf("--settle 61s err=%v, want exit 10", err)
	}

	// Multi-PID --started must exit 10.
	_, err = runProcessStopForTest(t, "stop", "--pid", "10", "--pid", "20", "--started", "2026-01-01T00:00:00Z")
	if failureExitCode(err) != 10 {
		t.Errorf("multi-PID --started err=%v (code %d), want exit 10", err, failureExitCode(err))
	}
}

func TestProcessStopMultiPIDAllowMissingSettleAndPartialFailure(t *testing.T) {
	exeName := filepath.Base(os.Args[0])
	token := fmt.Sprintf("filedo-1745-multi-%d", time.Now().UnixNano())
	missingPID := uint32(4194300)

	// Single missing PID with --allow-missing exits 0 and reports already-gone in results[].
	data, err := runProcessStopForTest(t, "stop", "--pid", strconv.Itoa(int(missingPID)), "--name", "absent.exe", "--allow-missing", "--force")
	if err != nil {
		t.Fatalf("single missing --allow-missing err=%v, want nil", err)
	}
	results, ok := data["results"].([]processStopItemResult)
	if !ok || len(results) != 1 || results[0].PID != missingPID || results[0].Status != "already-gone" {
		t.Fatalf("single missing results = %+v", data["results"])
	}

	// Multi-PID dry-run with --settle skips settle wait and reports planned + already-gone.
	p1, _ := startScratchProcess(t, token+"-1", "")
	pid1 := uint32(p1.Process.Pid)
	data, err = runProcessStopForTest(t, "stop", "--pid", strconv.Itoa(int(pid1)), "--pid", strconv.Itoa(int(missingPID)), "--name", "other.exe", "--name", exeName, "--allow-missing", "--settle", "50ms", "--dry-run")
	if err != nil {
		t.Fatalf("multi dry-run err=%v, want nil", err)
	}
	if _, hasSettle := data["settleMs"]; hasSettle {
		t.Fatalf("dry-run must skip settle wait, got settleMs=%v", data["settleMs"])
	}
	results = data["results"].([]processStopItemResult)
	if len(results) != 2 || results[0].Status != "planned" || results[1].Status != "already-gone" {
		t.Fatalf("multi dry-run results = %+v", results)
	}

	// Multi-PID with --allow-missing and --settle stops live target, tolerates missing, waits settle.
	p2, _ := startScratchProcess(t, token+"-2", "")
	pid2 := uint32(p2.Process.Pid)
	data, err = runProcessStopForTest(t, "stop", "--pid", strconv.Itoa(int(pid1)), "--pid", strconv.Itoa(int(pid2)), "--pid", strconv.Itoa(int(missingPID)), "--name", "other.exe", "--name", exeName, "--force", "--allow-missing", "--settle", "40ms")
	if err != nil {
		t.Fatalf("multi stop --allow-missing err=%v, want nil", err)
	}
	if !waitForExit(pid1, 3*time.Second) || !waitForExit(pid2, 3*time.Second) {
		t.Fatalf("expected both PID %d and %d to exit", pid1, pid2)
	}
	if ms, ok := data["settleMs"].(int64); !ok || ms < 25 {
		t.Errorf("expected settleMs >= 25, got %v (%T)", data["settleMs"], data["settleMs"])
	}
	results = data["results"].([]processStopItemResult)
	if len(results) != 3 || results[0].Status != "stopped" || results[1].Status != "stopped" || results[2].Status != "already-gone" {
		t.Fatalf("multi stop results = %+v", results)
	}

	// Partial failure: self (refused) + missing (without --allow-missing) + live eligible PID (still stopped).
	p3, _ := startScratchProcess(t, token+"-3", "")
	pid3 := uint32(p3.Process.Pid)
	selfPID := os.Getpid()
	data, err = runProcessStopForTest(t, "stop", "--pid", strconv.Itoa(selfPID), "--pid", strconv.Itoa(int(missingPID)), "--pid", strconv.Itoa(int(pid3)), "--name", exeName, "--force")
	if err == nil || !errors.Is(err, errDefect) {
		t.Fatalf("partial failure err=%v, want errDefect (exit 1)", err)
	}
	msg := err.Error()
	if !containsAll(msg, strconv.Itoa(selfPID), strconv.Itoa(int(missingPID))) {
		t.Errorf("partial failure error must name every failing PID, got %q", msg)
	}
	if !waitForExit(pid3, 3*time.Second) {
		t.Fatalf("eligible PID %d should still be stopped despite partial failures", pid3)
	}
	results = data["results"].([]processStopItemResult)
	if len(results) != 3 || results[0].Status != "refused" || results[1].Status != "already-gone" || results[2].Status != "stopped" {
		t.Fatalf("partial failure results = %+v", results)
	}
}

func containsAll(s string, subs ...string) bool {
	for _, sub := range subs {
		found := false
		for i := 0; i+len(sub) <= len(s); i++ {
			if s[i:i+len(sub)] == sub {
				found = true
				break
			}
		}
		if !found {
			return false
		}
	}
	return true
}

func TestProcessStopScopedByName(t *testing.T) {
	exeName := filepath.Base(os.Args[0])
	token := fmt.Sprintf("filedo-1747-scope-%d", time.Now().UnixNano())
	p1, _ := startScratchProcess(t, token+"-1", "")
	p2, _ := startScratchProcess(t, token+"-2", "")
	pid1 := uint32(p1.Process.Pid)
	pid2 := uint32(p2.Process.Pid)

	// A root or an empty scope is no scope, --force or not.
	for _, args := range [][]string{{"--path-under", `C:\`}, {"--path-under", ""}, {"--cmdline-contains", " "}} {
		_, err := runProcessStopForTest(t, append([]string{"stop", "--name", exeName, "--force"}, args...)...)
		if failureExitCode(err) != 10 {
			t.Errorf("%q err = %v, want exit 10", args, err)
		}
	}

	// Everything of this name lies outside an empty folder.
	other := t.TempDir()
	data, err := runProcessStopForTest(t, "stop", "--name", exeName, "--path-under", other, "--force")
	if failureExitCode(err) != 11 {
		t.Fatalf("nothing in scope err = %v, want exit 11", err)
	}
	results, _ := data["results"].([]processStopItemResult)
	spared := 0
	for _, r := range results {
		if (r.PID == pid1 || r.PID == pid2) && r.Status == "skipped-path" {
			spared++
		}
	}
	if spared != 2 {
		t.Errorf("skipped-path items = %d of 2: %+v", spared, results)
	}
	if _, err := runProcessStopForTest(t, "stop", "--name", exeName, "--path-under", other, "--allow-missing"); err != nil {
		t.Errorf("--allow-missing err = %v, want nil", err)
	}
	if !isProcessAlive(pid1) || !isProcessAlive(pid2) {
		t.Fatal("a spared process was stopped")
	}

	_, err = runProcessStopForTest(t, "stop", "--name", exeName, "--path-under", filepath.Dir(os.Args[0]), "--cmdline-contains", token+"-1", "--force")
	if err != nil {
		t.Fatalf("scoped stop err = %v", err)
	}
	if !waitForExit(pid1, 5*time.Second) {
		t.Errorf("PID %d in scope still runs", pid1)
	}
	if !isProcessAlive(pid2) {
		t.Errorf("PID %d outside the command line scope was stopped", pid2)
	}
}
