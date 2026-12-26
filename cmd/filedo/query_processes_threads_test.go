//go:build windows

package main

import (
	"context"
	"os"
	"runtime"
	"strconv"
	"strings"
	"testing"

	"golang.org/x/sys/windows"
)

func TestQueryProcessesThreads(t *testing.T) {
	runtime.LockOSThread()
	defer runtime.UnlockOSThread()

	wantTID := windows.GetCurrentThreadId()
	pid := strconv.Itoa(os.Getpid())
	data, lines, err := queryProcesses(context.Background(), []string{"--pid", pid, "--threads"})
	if err != nil {
		t.Fatalf("queryProcesses --threads: %v", err)
	}
	items := data["processes"].([]queryProcess)
	if len(items) != 1 || len(items[0].Threads) == 0 {
		t.Fatalf("want one process with threads, got %+v", items)
	}
	joined := strings.Join(lines, "\n")
	for _, th := range items[0].Threads {
		if th.ID == wantTID {
			if th.State == "" || !strings.HasPrefix(th.StartAddress, "0x") {
				t.Errorf("current thread missing state or start address: %+v", th)
			}
			if !strings.Contains(joined, strconv.FormatUint(uint64(wantTID), 10)) {
				t.Errorf("text output omits current tid %d", wantTID)
			}
			return
		}
	}
	t.Errorf("current thread %d not among %d threads", wantTID, len(items[0].Threads))
}

func TestQueryProcessesThreadsUsage(t *testing.T) {
	for _, args := range [][]string{
		{"--threads"},
		{"--name", "a.exe", "--threads"},
		{"--pid", "4", "--threads", "--tree"},
		{"--top", "memory", "--threads"},
		{"--pid", "4", "--threads=1"},
	} {
		if _, _, err := queryProcesses(context.Background(), args); err == nil || failureExitCode(err) != 10 {
			t.Errorf("%v: %v, want a usage error", args, err)
		}
	}
}

func TestFillThreadsMissingProcess(t *testing.T) {
	// PID 3 is never a live Windows process; simulates a process exiting
	// between Snapshot and fillThreads.
	items := []queryProcess{{PID: 3, Name: "gone.exe"}}
	err := fillThreads(context.Background(), items)
	if err == nil {
		t.Fatal("want an error when process is gone")
	}
	if code := failureExitCode(err); code != 11 {
		t.Errorf("exit class %d, want 11 (%v)", code, err)
	}
	if items[0].Threads != nil || items[0].Unverified["threads"] == "" {
		t.Errorf("want stated reason and nil threads, got %+v", items[0])
	}
}
