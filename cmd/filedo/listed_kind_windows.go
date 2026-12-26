package main

import (
	"io/fs"
	"syscall"

	"filedo/inspectrule"

	"golang.org/x/sys/windows"
)

// listedKind says what an entry a folder read returned is to list and sizes.
// Unlike isInspectReparseLink it does not open an item of a container's layer:
// each such open leaves a handle behind in Windows (FILEDO-1187).
func listedKind(path string, fi fs.FileInfo) inspectrule.Kind {
	if d, ok := fi.Sys().(*syscall.Win32FileAttributeData); ok &&
		d.FileAttributes&syscall.FILE_ATTRIBUTE_REPARSE_POINT != 0 && fi.Mode()&fs.ModeSymlink == 0 {
		if tag, ok := inspectReparseTag(path); ok && inspectrule.ContainerLayerTag(tag) {
			if fi.IsDir() {
				return inspectrule.Folder
			}
			return inspectrule.File
		}
	}
	switch {
	case isInspectReparseLink(path, fi):
		return inspectrule.Skipped
	case fi.IsDir():
		return inspectrule.Folder
	case isInspectRegularFile(path, fi):
		return inspectrule.File
	}
	return inspectrule.Other
}

// inspectReparseTag is a variable for the tests.
var inspectReparseTag = listedReparseTag

// listedReparseTag reads the reparse tag the parent folder states for path,
// without opening the item.
func listedReparseTag(path string) (uint32, bool) {
	name, err := windows.UTF16PtrFromString(longPathForAPI(path))
	if err != nil {
		return 0, false
	}
	var fd windows.Win32finddata
	h, err := windows.FindFirstFile(name, &fd)
	if err != nil {
		return 0, false
	}
	windows.FindClose(h)
	return fd.Reserved0, fd.FileAttributes&windows.FILE_ATTRIBUTE_REPARSE_POINT != 0
}
