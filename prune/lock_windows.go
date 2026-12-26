package prune

import (
	"errors"
	"os"
	"time"

	"filedo/fsx"

	"golang.org/x/sys/windows"
)

const (
	lockedOpen     = "file is open in another program"
	lockedChanging = "file is actively changing"
	lockedDenied   = "access denied"
)

// ProbeItemLock reports whether an item must be left alone: it is open in a
// program, it changed since the scan, or it cannot be opened for deletion. A
// folder unit is locked as a whole when anything inside it is, so it is never
// half removed. Nothing on disk is changed. It fits PlanOptions.LockChecker.
func ProbeItemLock(item Item) (locked bool, reason string) {
	if !item.IsDir {
		size, mod, reason := probeFile(item.Path)
		if reason != "" {
			return true, reason
		}
		if !item.ModTime.IsZero() && (size != item.SizeBytes || !mod.Equal(item.ModTime)) {
			return true, lockedChanging
		}
		return false, ""
	}

	var unit unitState
	if reason := probeUnitDir(item.Path, item.Path, &unit); reason != "" {
		return true, reason
	}
	if item.ModTime.IsZero() {
		return false, ""
	}
	info, err := os.Lstat(item.Path)
	if err != nil || !info.ModTime().Equal(item.ModTime) ||
		unit.size != item.SizeBytes || unit.files != item.FileCount ||
		(!item.NewestModTime.IsZero() && !unit.newest.Equal(item.NewestModTime)) {
		return true, "folder is actively changing"
	}
	return false, ""
}

type unitState struct {
	size   int64
	files  int
	newest time.Time
}

// probeUnitDir walks a folder unit the way sumUnitDir does and returns why it
// must be skipped, or "".
func probeUnitDir(root, dir string, unit *unitState) string {
	// A folder that others merely watch or list can still be removed, so every
	// share is allowed: only a holder that forbids deletion fails this open.
	h, err := openForDelete(dir, windows.FILE_SHARE_READ|windows.FILE_SHARE_WRITE|windows.FILE_SHARE_DELETE)
	if err != nil {
		return "contains locked folder: " + relSlash(root, dir) + ": " + lockReason(err)
	}
	windows.CloseHandle(h)

	entries, err := os.ReadDir(dir)
	if err != nil {
		return "contains unreadable folder: " + relSlash(root, dir)
	}
	for _, de := range entries {
		child := fsx.Child(dir, de.Name())
		info, err := os.Lstat(child)
		if err != nil {
			return "contains unreadable entry: " + relSlash(root, child)
		}
		switch {
		case isReparsePoint(child, info):
		case info.IsDir():
			if reason := probeUnitDir(root, child, unit); reason != "" {
				return reason
			}
		case info.Mode().IsRegular():
			size, _, reason := probeFile(child)
			if reason != "" {
				return "contains locked file: " + relSlash(root, child) + ": " + reason
			}
			unit.size += size
			unit.files++
			// The scan took this time from Lstat, so compare the same source.
			if t := info.ModTime(); t.After(unit.newest) {
				unit.newest = t
			}
		}
	}
	return ""
}

// probeFile opens a file for deletion with no sharing and reads its current size
// and modification time through that handle. reason is "" when it may go.
func probeFile(path string) (size int64, mod time.Time, reason string) {
	h, err := openForDelete(path, 0)
	if err != nil {
		return 0, time.Time{}, lockReason(err)
	}
	defer windows.CloseHandle(h)
	var info windows.ByHandleFileInformation
	if err := windows.GetFileInformationByHandle(h, &info); err != nil {
		return 0, time.Time{}, "cannot be checked: " + err.Error()
	}
	size = int64(info.FileSizeHigh)<<32 | int64(info.FileSizeLow)
	return size, time.Unix(0, info.LastWriteTime.Nanoseconds()), ""
}

func openForDelete(path string, share uint32) (windows.Handle, error) {
	name, err := windows.UTF16PtrFromString(fsx.LongPath(path))
	if err != nil {
		return windows.InvalidHandle, err
	}
	return windows.CreateFile(name,
		windows.DELETE|windows.FILE_READ_ATTRIBUTES, share, nil, windows.OPEN_EXISTING,
		windows.FILE_FLAG_BACKUP_SEMANTICS|windows.FILE_FLAG_OPEN_REPARSE_POINT, 0)
}

func lockReason(err error) string {
	switch {
	case errors.Is(err, windows.ERROR_SHARING_VIOLATION), errors.Is(err, windows.ERROR_LOCK_VIOLATION):
		return lockedOpen
	case errors.Is(err, windows.ERROR_ACCESS_DENIED):
		return lockedDenied
	case isMissing(err):
		return lockedChanging
	}
	return "cannot be checked: " + err.Error()
}
