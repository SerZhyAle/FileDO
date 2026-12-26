//go:build windows

package main

import (
	"filedo/fsx"

	"golang.org/x/sys/windows"
)

// fileAddFile is the FILE_ADD_FILE directory access right (winnt.h).
const fileAddFile = 0x2

// dirAcceptsNewFile reports whether this process may create a file in dir
// without creating one: it opens the directory asking for that right, so the
// file system (or the share's server) judges the access, and nothing on disk
// changes - a probe file would move the folder's modification time
// (FILEDO-1127). A read-only volume grants the open, so it is asked too.
// Commands that write anyway prove writability with probeWritable instead.
func dirAcceptsNewFile(dir string) bool {
	name, err := windows.UTF16PtrFromString(fsx.LongPath(dir))
	if err != nil {
		return false
	}
	h, err := windows.CreateFile(name,
		fileAddFile,
		windows.FILE_SHARE_READ|windows.FILE_SHARE_WRITE|windows.FILE_SHARE_DELETE,
		nil, windows.OPEN_EXISTING, windows.FILE_FLAG_BACKUP_SEMANTICS, 0)
	if err != nil {
		return false
	}
	defer windows.CloseHandle(h)

	var flags uint32
	if err := windows.GetVolumeInformationByHandle(h, nil, 0, nil, nil, &flags, nil, 0); err != nil {
		return true
	}
	return flags&windows.FILE_READ_ONLY_VOLUME == 0
}
