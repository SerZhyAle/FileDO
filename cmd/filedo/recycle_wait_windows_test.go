//go:build windows

package main

import (
	"errors"
	"os"
	"path/filepath"
	"testing"
	"time"
	"unsafe"

	"golang.org/x/sys/windows"

	"filedo/fsx"
)

// The undoable replacing move recycles the old destination first, so that step
// must give up on a held file like the rename does (FILEDO-1380).
func TestRecycleGivesUpOnAHeldFile(t *testing.T) {
	t.Cleanup(fsx.SetReplaceWait(50*time.Millisecond, 400*time.Millisecond))
	path := filepath.Join(t.TempDir(), "old.txt")
	if err := os.WriteFile(path, []byte("old"), 0o644); err != nil {
		t.Fatal(err)
	}
	name, err := windows.UTF16PtrFromString(path)
	if err != nil {
		t.Fatal(err)
	}
	// A batch oplock whose break is never answered, as a scanner keeps it.
	h, err := windows.CreateFile(name, windows.GENERIC_READ,
		windows.FILE_SHARE_READ|windows.FILE_SHARE_WRITE|windows.FILE_SHARE_DELETE,
		nil, windows.OPEN_EXISTING, windows.FILE_FLAG_OVERLAPPED, 0)
	if err != nil {
		t.Fatal(err)
	}
	event, err := windows.CreateEvent(nil, 1, 0, nil)
	if err != nil {
		t.Fatal(err)
	}
	const fsctlRequestBatchOplock = 0x00090008
	overlapped := &windows.Overlapped{HEvent: event}
	var returned uint32
	err = windows.DeviceIoControl(h, fsctlRequestBatchOplock, nil, 0, nil, 0,
		&returned, (*windows.Overlapped)(unsafe.Pointer(overlapped)))
	released := false
	release := func() {
		if !released {
			released = true
			windows.CloseHandle(h)
			windows.CloseHandle(event)
		}
	}
	t.Cleanup(release)
	if err != windows.ERROR_IO_PENDING {
		t.Skipf("this volume grants no oplock: %v", err)
	}
	// A guard: without the limit the call would last as long as the holder.
	guard := time.AfterFunc(3*time.Second, release)
	defer guard.Stop()

	started := time.Now()
	rec, err := undoRecycle.Recycle(path)
	took := time.Since(started)
	if err == nil {
		_ = os.Remove(rec.DataPath)
		_ = undoRecycle.RemoveMetadata(rec)
	}

	var timeout *fsx.ReplaceTimeoutError
	if !errors.As(err, &timeout) || !isLockError(err) {
		t.Fatalf("Recycle of a held file = %v after %s, want a busy-file timeout", err, took)
	}
	if took > 2*time.Second {
		t.Errorf("gave up after %s, want about 400ms", took)
	}
	release()
	if got, rerr := os.ReadFile(path); rerr != nil || string(got) != "old" {
		t.Errorf("file = %q, %v; want it untouched", got, rerr)
	}
}
