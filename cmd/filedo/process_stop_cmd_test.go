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
}
