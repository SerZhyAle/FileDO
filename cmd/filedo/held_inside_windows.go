package main

import (
	"context"
	"errors"
	"os"
	"path/filepath"
	"time"

	"golang.org/x/sys/windows"

	"filedo/fsx"
)

// heldInsideBudget bounds the search for the open file in a big folder. The
// search runs only after the operation has already failed.
const heldInsideBudget = 3 * time.Second

// heldInsideError is a folder that Windows would not move because something in
// it is open in another program. Windows answers "access denied" for the
// folder, or a bare shell code, and never names the file (FILEDO-0996). It
// unwraps to a sharing violation on that file, so it is retried, reported and
// classified like any other file in use.
type heldInsideError struct {
	Path string
	err  error
}

func (e *heldInsideError) Error() string { return e.err.Error() }
func (e *heldInsideError) Unwrap() error { return e.err }

// explainHeldFolder replaces the failure of a move or a deletion of the folder
// root with a heldInsideError when a file or a folder in it is open in another
// program, and returns err as it is when none is.
func explainHeldFolder(root string, err error) error {
	if err == nil || isLockError(err) {
		return err
	}
	fi, serr := os.Lstat(root)
	if serr != nil || !fi.IsDir() {
		return err
	}
	held := firstHeldInside(root)
	if held == "" {
		return err
	}
	return &heldInsideError{Path: held, err: &os.PathError{Op: "open", Path: held, Err: errSharingViolation}}
}

// passedHoldPauses are the waits before a folder is renamed again.
var passedHoldPauses = []time.Duration{5 * time.Millisecond, 20 * time.Millisecond, 75 * time.Millisecond}

// renameFolderPastHold renames src and explains a refusal. A folder with files
// written a moment ago is now and then refused because a scanner has one of
// them open for some milliseconds: Windows says "access denied", and by the
// time explainHeldFolder looks, nothing is open. Then the rename is tried
// again. A folder the user has no right to move answers as before, 0.1 s later.
func renameFolderPastHold(ctx context.Context, src string, rename func() error) error {
	err := explainHeldFolder(src, rename())
	if !errors.Is(err, errAccessDenied) {
		return err
	}
	if fi, serr := os.Lstat(src); serr != nil || !fi.IsDir() {
		return err
	}
	for _, pause := range passedHoldPauses {
		if serr := lockRetrySleepFn(ctx, pause); serr != nil {
			return serr
		}
		if err = rename(); !errors.Is(err, errAccessDenied) {
			return err
		}
	}
	return err
}

// firstHeldInside is the first file or folder below root that another program
// has open, or "" when none was found in time.
func firstHeldInside(root string) string {
	held := ""
	deadline := time.Now().Add(heldInsideBudget)
	_ = fsx.WalkDir(root, func(p string, d os.DirEntry, err error) error {
		if runStopRequested() || time.Now().After(deadline) {
			return filepath.SkipAll
		}
		if err != nil {
			return nil
		}
		if d.Type()&os.ModeSymlink != 0 {
			return nil
		}
		if openElsewhere(p) {
			held = p
			// A folder is open whenever a file manager shows it: a file says more.
			if !d.IsDir() {
				return filepath.SkipAll
			}
		}
		return nil
	})
	return held
}

// openElsewhere asks for the right to delete p while sharing nothing, which
// Windows refuses as a sharing violation when anyone has p open. The handle is
// closed at once and nothing is changed.
func openElsewhere(p string) bool {
	ptr, err := windows.UTF16PtrFromString(fsx.LongPath(p))
	if err != nil {
		return false
	}
	h, err := windows.CreateFile(ptr, windows.DELETE, 0, nil, windows.OPEN_EXISTING,
		windows.FILE_FLAG_BACKUP_SEMANTICS|windows.FILE_FLAG_OPEN_REPARSE_POINT, 0)
	if err == nil {
		_ = windows.CloseHandle(h)
		return false
	}
	return errors.Is(err, windows.ERROR_SHARING_VIOLATION)
}
