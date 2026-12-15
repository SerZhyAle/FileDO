//go:build windows

package main

import (
	"errors"
	"fmt"
	"io/fs"
	"os"
	"path/filepath"
	"sort"
	"unsafe"

	"filedo/fsx"

	"golang.org/x/sys/windows"
)

type planFileBasicInfo struct {
	CreationTime   int64
	LastAccessTime int64
	LastWriteTime  int64
	ChangeTime     int64
	FileAttributes uint32
	_              uint32
}

func planFiletimeToUnixNano(ft int64) int64 {
	f := windows.Filetime{LowDateTime: uint32(ft), HighDateTime: uint32(uint64(ft) >> 32)}
	return f.Nanoseconds()
}

// snapshotPathOnDisk captures the current on-disk identity of path (or
// Exists=false when absent) for stale-checked dry-run apply plans.
func snapshotPathOnDisk(path string) (PlanFileSnapshot, error) {
	clean := filepath.Clean(path)
	if abs, err := filepath.Abs(clean); err == nil {
		clean = abs
	}
	info, err := os.Lstat(clean)
	if err != nil {
		if errors.Is(err, os.ErrNotExist) {
			return PlanFileSnapshot{Path: clean, Exists: false}, nil
		}
		return PlanFileSnapshot{}, err
	}
	if isInspectReparseLink(clean, info) {
		return PlanFileSnapshot{}, fmt.Errorf("refusing reparse point %q (junction/symlink/mount point)", clean)
	}
	name, err := windows.UTF16PtrFromString(fsx.LongPath(clean))
	if err != nil {
		return PlanFileSnapshot{}, err
	}
	h, err := windows.CreateFile(name,
		windows.FILE_READ_ATTRIBUTES,
		windows.FILE_SHARE_READ|windows.FILE_SHARE_WRITE|windows.FILE_SHARE_DELETE,
		nil, windows.OPEN_EXISTING, windows.FILE_FLAG_BACKUP_SEMANTICS, 0)
	if err != nil {
		return PlanFileSnapshot{}, &os.PathError{Op: "open", Path: clean, Err: err}
	}
	defer windows.CloseHandle(h)

	var byHandle windows.ByHandleFileInformation
	if err := windows.GetFileInformationByHandle(h, &byHandle); err != nil {
		return PlanFileSnapshot{}, &os.PathError{Op: "GetFileInformationByHandle", Path: clean, Err: err}
	}
	var basic planFileBasicInfo
	if err := windows.GetFileInformationByHandleEx(h, windows.FileBasicInfo,
		(*byte)(unsafe.Pointer(&basic)), uint32(unsafe.Sizeof(basic))); err != nil {
		return PlanFileSnapshot{}, &os.PathError{Op: "GetFileInformationByHandleEx", Path: clean, Err: err}
	}

	return PlanFileSnapshot{
		Path:               clean,
		Exists:             true,
		IsDir:              info.IsDir(),
		Size:               info.Size(),
		ModTimeUnixNano:    info.ModTime().UnixNano(),
		VolSerial:          byHandle.VolumeSerialNumber,
		FileIndex:          uint64(byHandle.FileIndexHigh)<<32 | uint64(byHandle.FileIndexLow),
		ChangeTimeUnixNano: planFiletimeToUnixNano(basic.ChangeTime),
	}, nil
}

// snapshotDirChildren walks regular files under root (skipping reparse links)
// so directory delete/move plans detect modified, deleted, or newly added files.
func snapshotDirChildren(root string) ([]PlanFileSnapshot, error) {
	var paths []string
	err := filepath.WalkDir(root, func(p string, d fs.DirEntry, werr error) error {
		if werr != nil {
			return werr
		}
		if runStopRequested() {
			return errRunStopped
		}
		info, lerr := os.Lstat(p)
		if lerr != nil {
			return lerr
		}
		if isInspectReparseLink(p, info) {
			if info.IsDir() {
				return filepath.SkipDir
			}
			return nil
		}
		if info.IsDir() {
			return nil
		}
		if info.Mode().IsRegular() {
			paths = append(paths, p)
		}
		return nil
	})
	if err != nil {
		return nil, err
	}
	sort.Strings(paths)
	out := make([]PlanFileSnapshot, 0, len(paths))
	for _, p := range paths {
		snap, serr := snapshotPathOnDisk(p)
		if serr != nil {
			return nil, serr
		}
		out = append(out, snap)
	}
	return out, nil
}
