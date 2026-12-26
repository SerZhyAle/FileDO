//go:build windows

package procinfo

import (
	"context"
	"errors"
	"os"
	"runtime"
	"testing"
	"unsafe"

	"golang.org/x/sys/windows"
)

func TestThreadsStructLayout(t *testing.T) {
	if got := unsafe.Sizeof(windows.SYSTEM_PROCESS_INFORMATION{}); got != 0x100 {
		t.Fatalf("sizeof(SYSTEM_PROCESS_INFORMATION) = %d, want 256", got)
	}
	if got := unsafe.Sizeof(systemThreadInfo{}); got != 0x50 {
		t.Fatalf("sizeof(systemThreadInfo) = %d, want 80", got)
	}
}

func TestThreadsSelf(t *testing.T) {
	runtime.LockOSThread()
	defer runtime.UnlockOSThread()

	wantTID := windows.GetCurrentThreadId()
	threads, err := Threads(context.Background(), uint32(os.Getpid()))
	if err != nil {
		t.Fatalf("Threads(self): %v", err)
	}
	if len(threads) == 0 {
		t.Fatal("Threads(self) returned no threads")
	}

	var prev uint32
	found := false
	for _, th := range threads {
		if th.ID < prev {
			t.Errorf("threads not sorted: %d after %d", th.ID, prev)
		}
		prev = th.ID
		if th.State == "" {
			t.Errorf("thread %d has empty state", th.ID)
		}
		if th.State == "wait" && th.WaitReason == "" {
			t.Errorf("waiting thread %d has empty waitReason", th.ID)
		}
		if th.State != "wait" && th.WaitReason != "" {
			t.Errorf("non-waiting thread %d (%s) has waitReason %q", th.ID, th.State, th.WaitReason)
		}
		if th.ID == wantTID {
			found = true
			if th.StartAddress == 0 {
				t.Errorf("current thread %d has zero start address", th.ID)
			}
			if th.CPUSeconds < 0 {
				t.Errorf("current thread %d has negative CPUSeconds %v", th.ID, th.CPUSeconds)
			}
		}
	}
	if !found {
		t.Errorf("current thread %d not found in %d threads", wantTID, len(threads))
	}
}

func TestThreadsMissingPID(t *testing.T) {
	// PIDs on Windows are multiples of 4; 3 is never a live process.
	_, err := Threads(context.Background(), 3)
	if !errors.Is(err, windows.ERROR_INVALID_PARAMETER) {
		t.Fatalf("Threads(3): got %v, want ERROR_INVALID_PARAMETER", err)
	}
}

func TestThreadStateAndWaitReasonNames(t *testing.T) {
	if got := threadStateName(2); got != "running" {
		t.Errorf("state 2 = %q, want running", got)
	}
	if got := threadStateName(5); got != "wait" {
		t.Errorf("state 5 = %q, want wait", got)
	}
	if got := threadStateName(99); got != "unknown(99)" {
		t.Errorf("state 99 = %q, want unknown(99)", got)
	}
	if got := threadWaitReasonName(6); got != "userRequest" {
		t.Errorf("waitReason 6 = %q, want userRequest", got)
	}
	if got := threadWaitReasonName(13); got != "wrUserRequest" {
		t.Errorf("waitReason 13 = %q, want wrUserRequest", got)
	}
	if got := threadWaitReasonName(99); got != "unknown(99)" {
		t.Errorf("waitReason 99 = %q, want unknown(99)", got)
	}
}
