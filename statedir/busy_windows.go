package statedir

import (
	"errors"
	"os"
	"time"

	"golang.org/x/sys/windows"
)

// busyWait is how long a state file held by another program is waited for. A
// virus scanner, a backup or another FileDO process holds these small files for
// a moment only.
const busyWait = 2 * time.Second

// ReadFile reads a state file, waiting a moment while another program holds it.
// A missing file is answered at once. Any other error means the content is
// unknown - a caller that writes the file back must not take it for empty
// (FILEDO-1183).
func ReadFile(path string) (data []byte, err error) {
	err = whileBusy(path, func() (rerr error) {
		data, rerr = os.ReadFile(path)
		return rerr
	})
	return data, err
}

// WriteFileInPlace writes over path without a temporary file, waiting while
// another program holds it. A reader or a crash can meet half of the data, so it
// is only for a file that is written under a lock and rebuilt when it is damaged;
// it saves the creation and the rename of WriteFileAtomic, 1-2 ms (FILEDO-1124).
func WriteFileInPlace(path string, data []byte, perm os.FileMode) error {
	return whileBusy(path, func() error { return os.WriteFile(path, data, perm) })
}

// replaceFile renames tmp over path, waiting while a reader has path open: the
// rename is refused until the reader is done.
func replaceFile(tmp, path string) error {
	return whileBusy(path, func() error { return os.Rename(tmp, path) })
}

func whileBusy(path string, do func() error) error {
	err := do()
	if err == nil || !busy(path, err) {
		return err
	}
	deadline := time.Now().Add(busyWait)
	for pause := 5 * time.Millisecond; time.Now().Before(deadline); pause = min(2*pause, 50*time.Millisecond) {
		time.Sleep(pause)
		if err = do(); err == nil || !busy(path, err) {
			return err
		}
	}
	return err
}

// busy tells a file held for now from one that will refuse for good. Access
// denied is both: a file being replaced or opened without delete sharing gives
// it, and so does a read-only file or a folder.
func busy(path string, err error) bool {
	if errors.Is(err, windows.ERROR_SHARING_VIOLATION) || errors.Is(err, windows.ERROR_LOCK_VIOLATION) {
		return true
	}
	if !errors.Is(err, windows.ERROR_ACCESS_DENIED) {
		return false
	}
	fi, serr := os.Stat(path)
	return serr != nil || fi.Mode().IsRegular() && fi.Mode().Perm()&0o200 != 0
}
