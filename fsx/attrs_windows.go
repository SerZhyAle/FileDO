package fsx

import (
	"os"
	"syscall"

	"golang.org/x/sys/windows"
)

// KeptAttrs are the file attributes an archive carries: read-only, hidden and
// system. Their values are the DOS bits a zip entry stores (FILEDO-1282).
const KeptAttrs uint32 = windows.FILE_ATTRIBUTE_READONLY | windows.FILE_ATTRIBUTE_HIDDEN | windows.FILE_ATTRIBUTE_SYSTEM

// AttrsOf returns the KeptAttrs of info.
func AttrsOf(info os.FileInfo) uint32 {
	if info == nil {
		return 0
	}
	if data, ok := info.Sys().(*syscall.Win32FileAttributeData); ok && data != nil {
		return data.FileAttributes & KeptAttrs
	}
	return 0
}

// AddAttrs sets the KeptAttrs of attrs on path and leaves every other attribute
// as it is.
func AddAttrs(path string, attrs uint32) error {
	attrs &= KeptAttrs
	if attrs == 0 {
		return nil
	}
	name, err := windows.UTF16PtrFromString(LongPath(path))
	if err != nil {
		return &os.PathError{Op: "chmod", Path: path, Err: err}
	}
	cur, err := windows.GetFileAttributes(name)
	if err == nil {
		err = windows.SetFileAttributes(name, cur|attrs)
	}
	if err != nil {
		return &os.PathError{Op: "chmod", Path: path, Err: err}
	}
	return nil
}
