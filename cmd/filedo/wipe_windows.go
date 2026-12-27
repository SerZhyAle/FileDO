//go:build windows

package main

import (
	"errors"
	"fmt"
	"os"
	"syscall"

	"golang.org/x/sys/windows"
)

// hasReparsePoint reports whether the path itself is a reparse point
// (directory junction, symlink, or volume mount point). GetFileAttributes does
// not follow the reparse point, so the attribute reflects the path as named.
func hasReparsePoint(path string) bool {
	pathPtr, err := windows.UTF16PtrFromString(path)
	if err != nil {
		return false
	}
	attrs, err := windows.GetFileAttributes(pathPtr)
	if err != nil {
		return false
	}
	return attrs&windows.FILE_ATTRIBUTE_REPARSE_POINT != 0
}

type fileHandleID struct {
	vol uint32
	idx uint64
}

func fileIDFromHandleInfo(info windows.ByHandleFileInformation) fileHandleID {
	return fileHandleID{
		vol: info.VolumeSerialNumber,
		idx: uint64(info.FileIndexHigh)<<32 | uint64(info.FileIndexLow),
	}
}

func isReparseFileInfo(info os.FileInfo) bool {
	if info == nil {
		return false
	}
	if info.Mode()&os.ModeSymlink != 0 {
		return true
	}
	if data, ok := info.Sys().(*syscall.Win32FileAttributeData); ok && data != nil {
		return data.FileAttributes&windows.FILE_ATTRIBUTE_REPARSE_POINT != 0
	}
	return false
}

func isReadOnlyFileInfo(info os.FileInfo) bool {
	if info == nil {
		return false
	}
	if data, ok := info.Sys().(*syscall.Win32FileAttributeData); ok && data != nil {
		return data.FileAttributes&windows.FILE_ATTRIBUTE_READONLY != 0
	}
	return info.Mode().Perm()&0o200 == 0
}

// openNoFollowInfo opens p without following reparse points and returns its
// open handle and file information. Trailing separators are trimmed so Windows
// does not resolve a trailing-slash junction to its target.
func openNoFollowInfo(p string) (windows.Handle, windows.ByHandleFileInformation, error) {
	var info windows.ByHandleFileInformation
	trimmed := trimTrailingSeparators(p)
	ptr, err := windows.UTF16PtrFromString(longPathForAPI(trimmed))
	if err != nil {
		return windows.InvalidHandle, info, err
	}
	const (
		shareAll = windows.FILE_SHARE_READ | windows.FILE_SHARE_WRITE | windows.FILE_SHARE_DELETE
		flags    = windows.FILE_FLAG_BACKUP_SEMANTICS | windows.FILE_FLAG_OPEN_REPARSE_POINT
	)
	h, err := windows.CreateFile(ptr, windows.FILE_READ_ATTRIBUTES, shareAll, nil, windows.OPEN_EXISTING, flags, 0)
	if err == windows.ERROR_ACCESS_DENIED {
		h, err = windows.CreateFile(ptr, 0, shareAll, nil, windows.OPEN_EXISTING, flags, 0)
	}
	if err != nil {
		if err == windows.ERROR_FILE_NOT_FOUND || err == windows.ERROR_PATH_NOT_FOUND {
			return windows.InvalidHandle, info, &os.PathError{Op: "open", Path: p, Err: os.ErrNotExist}
		}
		return windows.InvalidHandle, info, &os.PathError{Op: "open", Path: p, Err: err}
	}
	if err := windows.GetFileInformationByHandle(h, &info); err != nil {
		_ = windows.CloseHandle(h)
		return windows.InvalidHandle, info, &os.PathError{Op: "GetFileInformationByHandle", Path: p, Err: err}
	}
	return h, info, nil
}

// openVerifiedRoot opens p without following links and, when p is a real
// directory (not a reparse point), returns an os.Root whose handle is verified
// to match that directory's volume serial and file index.
func openVerifiedRoot(p string) (root *os.Root, id fileHandleID, readOnly bool, isDir bool, err error) {
	h, info, err := openNoFollowInfo(p)
	if err != nil {
		return nil, id, false, false, err
	}
	defer windows.CloseHandle(h)

	id = fileIDFromHandleInfo(info)
	readOnly = info.FileAttributes&windows.FILE_ATTRIBUTE_READONLY != 0
	if info.FileAttributes&windows.FILE_ATTRIBUTE_DIRECTORY == 0 || info.FileAttributes&windows.FILE_ATTRIBUTE_REPARSE_POINT != 0 {
		return nil, id, readOnly, false, nil
	}

	r, err := os.OpenRoot(trimTrailingSeparators(p))
	if err != nil {
		if errors.Is(err, os.ErrNotExist) {
			return nil, id, readOnly, false, os.ErrNotExist
		}
		return nil, id, readOnly, false, err
	}
	if err := verifyRootHandle(r, p, id); err != nil {
		_ = r.Close()
		return nil, id, readOnly, false, err
	}
	return r, id, readOnly, true, nil
}

func verifyRootHandle(r *os.Root, displayPath string, expected fileHandleID) error {
	rf, err := r.Open(".")
	if err != nil {
		return err
	}
	defer rf.Close()
	var info windows.ByHandleFileInformation
	if err := windows.GetFileInformationByHandle(windows.Handle(rf.Fd()), &info); err != nil {
		return &os.PathError{Op: "GetFileInformationByHandle", Path: displayPath, Err: err}
	}
	if info.FileAttributes&windows.FILE_ATTRIBUTE_DIRECTORY == 0 || info.FileAttributes&windows.FILE_ATTRIBUTE_REPARSE_POINT != 0 {
		return fmt.Errorf("%s changed identity or became a reparse point before delete", displayPath)
	}
	got := fileIDFromHandleInfo(info)
	if got != expected {
		return fmt.Errorf("%s changed identity or became a reparse point before delete", displayPath)
	}
	return nil
}

// openVerifiedSubRoot opens child name relative to parent and verifies through
// the opened handle that it is a real directory matching its no-follow Lstat
// identity (works on both NTFS and ReFS, catching escaping junctions via
// os.Root and intra-root link or directory swaps via SameFile). A name os.Root
// rewrites or refuses is looked up and opened as it is (wipe_literal_windows.go).
func openVerifiedSubRoot(parent *os.Root, name, fullPath string, _ os.FileInfo) (*os.Root, error) {
	linfo, lerr := lstatInRoot(parent, name)
	if lerr != nil {
		return nil, pathErrWithFullPath(fullPath, lerr)
	}
	if !linfo.IsDir() || isReparseFileInfo(linfo) {
		return nil, fmt.Errorf("%s changed identity or became a reparse point before delete", fullPath)
	}
	child, err := openRootOfChild(parent, name)
	if err != nil {
		return nil, pathErrWithFullPath(fullPath, err)
	}
	rf, err := child.Open(".")
	if err != nil {
		_ = child.Close()
		return nil, pathErrWithFullPath(fullPath, err)
	}
	var info windows.ByHandleFileInformation
	gerr := windows.GetFileInformationByHandle(windows.Handle(rf.Fd()), &info)
	var rfi os.FileInfo
	var serr error
	if gerr == nil {
		rfi, serr = rf.Stat()
	}
	_ = rf.Close()
	if gerr != nil {
		_ = child.Close()
		return nil, &os.PathError{Op: "GetFileInformationByHandle", Path: fullPath, Err: gerr}
	}
	if info.FileAttributes&windows.FILE_ATTRIBUTE_DIRECTORY == 0 || info.FileAttributes&windows.FILE_ATTRIBUTE_REPARSE_POINT != 0 {
		_ = child.Close()
		return nil, fmt.Errorf("%s changed identity or became a reparse point before delete", fullPath)
	}
	if serr != nil || !os.SameFile(linfo, rfi) {
		_ = child.Close()
		return nil, fmt.Errorf("%s changed identity or became a reparse point before delete", fullPath)
	}
	return child, nil
}

// verifyPathSameID checks without following links that p still names the same
// non-reparse object recorded in expected.
func verifyPathSameID(p string, expected fileHandleID) error {
	h, info, err := openNoFollowInfo(p)
	if err != nil {
		return err
	}
	_ = windows.CloseHandle(h)
	if info.FileAttributes&windows.FILE_ATTRIBUTE_REPARSE_POINT != 0 {
		return fmt.Errorf("%s became a reparse point before removal", p)
	}
	if fileIDFromHandleInfo(info) != expected {
		return fmt.Errorf("%s changed identity before removal", p)
	}
	return nil
}

func readDirFromRoot(r *os.Root) ([]os.DirEntry, error) {
	f, err := r.Open(".")
	if err != nil {
		return nil, err
	}
	defer f.Close()
	return f.ReadDir(-1)
}

func pathErrWithFullPath(fullPath string, err error) error {
	var pe *os.PathError
	if errors.As(err, &pe) && pe.Path != fullPath {
		return &os.PathError{Op: pe.Op, Path: fullPath, Err: pe.Err}
	}
	return err
}
