package fsx

import (
	"errors"
	"os"
	"path/filepath"
	"testing"
	"time"
	"unsafe"

	"golang.org/x/sys/windows"
)

// holdWithOplock keeps path the way a scanner does: it takes an oplock and never
// answers its break, so Windows holds whoever wants to replace the file until
// release is called.
func holdWithOplock(t *testing.T, path string) (release func()) {
	t.Helper()
	p, err := windows.UTF16PtrFromString(path)
	if err != nil {
		t.Fatal(err)
	}
	h, err := windows.CreateFile(p, windows.GENERIC_READ,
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
	if err != windows.ERROR_IO_PENDING {
		windows.CloseHandle(h)
		t.Skipf("this volume grants no oplock: %v", err)
	}
	released := false
	release = func() {
		if !released {
			released = true
			windows.CloseHandle(h)
			windows.CloseHandle(event)
		}
	}
	t.Cleanup(release)
	return release
}

func replaceFixture(t *testing.T) (src, dst string) {
	t.Helper()
	dir := t.TempDir()
	src, dst = filepath.Join(dir, "new.txt"), filepath.Join(dir, "old.txt")
	for path, text := range map[string]string{src: "new", dst: "old"} {
		if err := os.WriteFile(path, []byte(text), 0o644); err != nil {
			t.Fatal(err)
		}
	}
	return src, dst
}

func shortReplaceWait(t *testing.T, notice, limit time.Duration) {
	t.Helper()
	oldNotice, oldLimit, oldObserver := replaceWaitNotice, replaceWaitLimit, ReplaceWaitObserver
	replaceWaitNotice, replaceWaitLimit = notice, limit
	t.Cleanup(func() {
		replaceWaitNotice, replaceWaitLimit, ReplaceWaitObserver = oldNotice, oldLimit, oldObserver
	})
}

func TestRenameReplaceGivesUpOnAHeldFile(t *testing.T) {
	shortReplaceWait(t, 50*time.Millisecond, 400*time.Millisecond)
	src, dst := replaceFixture(t)
	release := holdWithOplock(t, dst)

	// A guard: without the limit the call would never return.
	guard := time.AfterFunc(3*time.Second, release)
	defer guard.Stop()

	var noticed bool
	var endedErr error
	ReplaceWaitObserver = func(string, string) func(time.Duration, error) {
		noticed = true
		return func(_ time.Duration, err error) { endedErr = err }
	}

	started := time.Now()
	err := RenameReplace(src, dst)
	took := time.Since(started)

	var timeout *ReplaceTimeoutError
	if !errors.As(err, &timeout) {
		t.Fatalf("RenameReplace over a held file = %v after %s, want a ReplaceTimeoutError", err, took)
	}
	if !errors.Is(err, windows.ERROR_SHARING_VIOLATION) {
		t.Errorf("error does not read as a busy file: %v", err)
	}
	if took < 400*time.Millisecond || took > 2*time.Second {
		t.Errorf("gave up after %s, want about 400ms", took)
	}
	if !noticed || endedErr == nil {
		t.Errorf("observer: noticed=%v ended with %v", noticed, endedErr)
	}
	release()
	for path, want := range map[string]string{src: "new", dst: "old"} {
		if got, rerr := os.ReadFile(path); rerr != nil || string(got) != want {
			t.Errorf("%s = %q, %v; want %q untouched", path, got, rerr, want)
		}
	}
}

func TestRenameReplaceWaitsForAHolderThatLetsGo(t *testing.T) {
	shortReplaceWait(t, 50*time.Millisecond, 3*time.Second)
	src, dst := replaceFixture(t)
	release := holdWithOplock(t, dst)
	guard := time.AfterFunc(300*time.Millisecond, release)
	defer guard.Stop()

	waitedFor := make(chan time.Duration, 1)
	ReplaceWaitObserver = func(string, string) func(time.Duration, error) {
		return func(waited time.Duration, err error) {
			if err == nil {
				waitedFor <- waited
			}
		}
	}

	if err := RenameReplace(src, dst); err != nil {
		t.Fatalf("RenameReplace = %v, want success after the holder let go", err)
	}
	select {
	case waited := <-waitedFor:
		if waited < 250*time.Millisecond {
			t.Errorf("waited = %s, want about 300ms", waited)
		}
	default:
		t.Error("the observer was not told about the wait")
	}
	if got, err := os.ReadFile(dst); err != nil || string(got) != "new" {
		t.Errorf("destination = %q, %v; want the new content", got, err)
	}
}
