package statedir

import (
	"errors"
	"fmt"
	"os"
	"time"
	"unsafe"

	"filedo/callstat"

	"golang.org/x/sys/windows"
)

// staleLockAge is how old a lock file must be before it is taken to belong to
// a process that died holding it. Only a lock taken by an older FileDO, or one
// that outlived a power cut, can be left behind like that.
const staleLockAge = 30 * time.Second

// Lock takes an exclusive, cross-process lock for a read-modify-write of
// path, waiting up to timeout. The returned function releases it.
//
// The lock file stays open while the lock is held and is marked to go when it
// is closed, so Windows removes it with a process that dies holding it. A plain
// file stayed for staleLockAge, and every command waited its whole timeout for
// it and then went on unrecorded (FILEDO-1365). An older FileDO sees the file
// and waits as before.
func Lock(path string, timeout time.Duration) (unlock func(), err error) {
	lockPath := path + ".lock"
	defer callstat.Start("lock.state")()
	deadline := time.Now().Add(timeout)
	for attempt := 0; ; attempt++ {
		unlock, err := createLock(lockPath)
		if err == nil {
			return unlock, nil
		}
		// A lock file another process has just removed is still "delete
		// pending" for a moment, and creating it then fails with access
		// denied rather than "exists" - that is contention too, not an error.
		if !errors.Is(err, os.ErrExist) && !errors.Is(err, os.ErrPermission) {
			return nil, err
		}
		if fi, serr := os.Stat(lockPath); serr == nil && time.Since(fi.ModTime()) > staleLockAge {
			// A lock that is really held is open and refuses the removal.
			if os.Remove(lockPath) == nil {
				continue
			}
		}
		if time.Now().After(deadline) {
			if errors.Is(err, os.ErrPermission) {
				return nil, err
			}
			return nil, fmt.Errorf("timed out waiting for %s", lockPath)
		}
		time.Sleep(lockWait(attempt))
	}
}

// lockWaits are the sleeps after the first failed attempts, in milliseconds. A
// lock released after a few ms is taken within a few ms; a lock held longer is
// polled every lockWaitMax, as it was before.
var lockWaits = [...]time.Duration{1, 2, 4, 8, 16}

const lockWaitMax = 25 * time.Millisecond

// lockWait returns the sleep after the attempt-th failed attempt (counted from 0).
func lockWait(attempt int) time.Duration {
	if attempt < len(lockWaits) {
		return lockWaits[attempt] * time.Millisecond
	}
	return lockWaitMax
}

func createLock(lockPath string) (unlock func(), err error) {
	name, err := windows.UTF16PtrFromString(lockPath)
	if err != nil {
		return nil, err
	}
	h, err := windows.CreateFile(name, windows.GENERIC_WRITE|windows.DELETE, windows.FILE_SHARE_READ, nil,
		windows.CREATE_NEW, windows.FILE_ATTRIBUTE_NORMAL|windows.FILE_FLAG_DELETE_ON_CLOSE, 0)
	if errors.Is(err, windows.ERROR_SHARING_VIOLATION) {
		err = windows.ERROR_FILE_EXISTS
	}
	if err != nil {
		return nil, &os.PathError{Op: "open", Path: lockPath, Err: err}
	}
	f := os.NewFile(uintptr(h), lockPath)
	fmt.Fprintf(f, "%d\n", os.Getpid())
	return func() {
		// The POSIX form frees the name at once, even while a scanner has the
		// file open; without it the name goes with the last handle.
		const flags = uint32(0x1 | 0x2) // FILE_DISPOSITION_DELETE | FILE_DISPOSITION_POSIX_SEMANTICS
		info := flags
		_ = windows.SetFileInformationByHandle(h, windows.FileDispositionInfoEx,
			(*byte)(unsafe.Pointer(&info)), uint32(unsafe.Sizeof(info)))
		f.Close()
	}, nil
}
