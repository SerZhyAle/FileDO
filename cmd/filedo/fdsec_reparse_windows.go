package main

import (
	"filedo/inspectrule"

	"golang.org/x/sys/windows"
)

// Reparse tags (winnt.h) the container verbs distinguish.
const (
	reparseTagMountPoint  = 0xA0000003
	reparseTagSymlink     = 0xA000000C
	reparseTagAppExecLink = 0x8000001B
)

// fdsecRefusedReparse reports whether path is a reparse point the container
// verbs refuse as a source: a link of any kind (a symlink, a junction or mount
// point, an app execution alias), or a tag this code does not know.
//
// It classifies by the tag, not by the attribute. Every hydrated OneDrive file
// carries FILE_ATTRIBUTE_REPARSE_POINT with a cloud-files tag, and the old
// attribute test refused all of them as "a junction/symlink/mount point" -
// the wrong reason, for a file that is plainly data (FDSEC-11). Cloud files,
// deduplicated files and WOF-compressed files are data and are allowed. The
// wipe path keeps its own, stricter rule (SP-0027).
func fdsecRefusedReparse(path string) bool {
	name, err := windows.UTF16PtrFromString(longPathForAPI(path))
	if err != nil {
		return false
	}
	attrs, err := windows.GetFileAttributes(name)
	if err != nil || attrs&windows.FILE_ATTRIBUTE_REPARSE_POINT == 0 {
		return false
	}
	var fd windows.Win32finddata
	h, err := windows.FindFirstFile(name, &fd)
	if err != nil {
		// A reparse point whose tag cannot be read is refused: the safe
		// answer for a source that will be deleted after packing.
		return true
	}
	windows.FindClose(h)
	return !inspectrule.DataReparseTag(fd.Reserved0)
}

// fdsecDataReparseFile reports whether path is a non-directory reparse point
// whose tag marks storage of the file's own data (cloud placeholder, OneDrive,
// deduplicated or WOF file). Go's os.Lstat marks every reparse file except a
// deduplicated one as fs.ModeIrregular; callers check this only after seeing
// ModeIrregular so plain and disguised files make no extra Windows call.
func fdsecDataReparseFile(path string) bool {
	name, err := windows.UTF16PtrFromString(longPathForAPI(path))
	if err != nil {
		return false
	}
	var fd windows.Win32finddata
	h, err := windows.FindFirstFile(name, &fd)
	if err != nil {
		return false
	}
	windows.FindClose(h)
	if fd.FileAttributes&windows.FILE_ATTRIBUTE_DIRECTORY != 0 {
		return false
	}
	if fd.FileAttributes&windows.FILE_ATTRIBUTE_REPARSE_POINT == 0 {
		return false
	}
	return inspectrule.DataReparseTag(fd.Reserved0)
}
