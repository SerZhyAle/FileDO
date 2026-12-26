package fsx

import (
	"errors"
	"fmt"
	"runtime"
	"sync"
	"time"

	"golang.org/x/sys/windows"
)

// One replacing rename is one system call, and Windows can hold it for as long
// as another program keeps the old file: an oplock holder (a scanner, an
// indexer, an editor) that does not let go has no time limit of its own. One
// such call took 105 seconds and said nothing (FILEDO-1372). So the call is
// watched: after replaceWaitNotice the observer is told, and after
// replaceWaitLimit the call is cancelled and the file is reported as busy.
var (
	replaceWaitLimit  = 30 * time.Second
	replaceWaitNotice = time.Second
)

// SetReplaceWait changes the two times for a test and returns the undo.
func SetReplaceWait(notice, limit time.Duration) (restore func()) {
	oldNotice, oldLimit := replaceWaitNotice, replaceWaitLimit
	replaceWaitNotice, replaceWaitLimit = notice, limit
	return func() { replaceWaitNotice, replaceWaitLimit = oldNotice, oldLimit }
}

// replaceCancelPause is the time between two cancel requests: the rename issues
// more than one I/O, and a request reaches only the one in flight.
const replaceCancelPause = 250 * time.Millisecond

// ReplaceWaitObserver, when set, is told that a replacing rename is waiting. It
// runs on another goroutine while the rename is still held and must return at
// once: a slow question, such as who holds the file, goes on a goroutine of its
// own. The function it returns is called when the rename has ended: err is nil
// when the file was replaced after all.
var ReplaceWaitObserver func(src, dst string) (ended func(waited time.Duration, err error))

var procCancelSynchronousIo = windows.NewLazySystemDLL("kernel32.dll").NewProc("CancelSynchronousIo")

// ReplaceTimeoutError is a replacement or a removal that was given up because
// the file stayed busy. It unwraps to a sharing violation, so it is retried,
// reported with the holder's name and classified like any other file in use.
type ReplaceTimeoutError struct {
	Waited  time.Duration
	removal bool
}

func (e *ReplaceTimeoutError) Error() string {
	what := "replacement"
	if e.removal {
		what = "removal"
	}
	return fmt.Sprintf("the file stayed busy for %s; the %s was given up", e.Waited.Round(100*time.Millisecond), what)
}

func (e *ReplaceTimeoutError) Unwrap() error { return windows.ERROR_SHARING_VIOLATION }

// AwaitRelease opens path for removal and closes it again, so that a holder who
// keeps Windows waiting is met here, under the limit of a replacing rename, and
// not inside a call that has none (FILEDO-1380). Only that timeout is an error:
// any other refusal is left to the removal itself to word.
func AwaitRelease(path string) error {
	name, err := windows.UTF16PtrFromString(LongPath(path))
	if err != nil {
		return nil
	}
	err = boundedReplace("", path, func() error {
		h, oerr := windows.CreateFile(name, windows.DELETE,
			windows.FILE_SHARE_READ|windows.FILE_SHARE_WRITE|windows.FILE_SHARE_DELETE,
			nil, windows.OPEN_EXISTING, windows.FILE_FLAG_BACKUP_SEMANTICS|windows.FILE_FLAG_OPEN_REPARSE_POINT, 0)
		if oerr == nil {
			_ = windows.CloseHandle(h)
		}
		return oerr
	})
	var timeout *ReplaceTimeoutError
	if errors.As(err, &timeout) {
		timeout.removal = true
		return timeout
	}
	return nil
}

// boundedReplace runs rename, a synchronous system call, on a locked thread and
// cancels its I/O when it outlasts replaceWaitLimit.
func boundedReplace(src, dst string, rename func() error) error {
	runtime.LockOSThread()
	defer runtime.UnlockOSThread()

	var (
		mu       sync.Mutex // held while the thread is cancelled or declared free
		finished bool
		gaveUp   bool
		ended    func(time.Duration, error)
		timer    *time.Timer
	)
	thread := windows.GetCurrentThreadId()
	limit, started := replaceWaitLimit, time.Now()
	observer := ReplaceWaitObserver

	var watch func()
	noticed := false
	watch = func() {
		mu.Lock()
		defer mu.Unlock()
		if finished {
			return
		}
		if !noticed {
			noticed = true
			if observer != nil {
				ended = observer(src, dst)
			}
			timer.Reset(max(limit-time.Since(started), 0))
			return
		}
		if h, err := windows.OpenThread(windows.THREAD_TERMINATE, false, thread); err == nil {
			if ok, _, _ := procCancelSynchronousIo.Call(uintptr(h)); ok != 0 {
				gaveUp = true
			}
			_ = windows.CloseHandle(h)
		}
		timer.Reset(replaceCancelPause)
	}

	mu.Lock()
	timer = time.AfterFunc(min(replaceWaitNotice, limit), watch)
	mu.Unlock()

	err := rename()

	mu.Lock()
	defer mu.Unlock()
	finished = true
	timer.Stop()
	waited := time.Since(started)
	if err == windows.ERROR_OPERATION_ABORTED && gaveUp {
		err = &ReplaceTimeoutError{Waited: waited}
	}
	if ended != nil {
		ended(waited, err)
	}
	return err
}
