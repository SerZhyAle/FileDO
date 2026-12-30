//go:build windows

package main

import (
	"fmt"
	"os"
	"path/filepath"

	"golang.org/x/sys/windows"

	"filedo/callstat"
	"filedo/fsx"
)

// Block cloning (FILEDO-1704). Inside one ReFS or Dev Drive volume Windows 11
// 24H2 copies a file by sharing its blocks, but only when CopyFileExW does the
// copy. Above cloneCopyMinSize a plain copy therefore hands such a file to
// Windows whatever the media class is. Below it the undo journal reads the new
// file back to hash it, which eats the gain.

// cloneCopyMinSize is the size a file must exceed to be worth cloning.
const cloneCopyMinSize = undoCreateHashLimit

const fileSupportsBlockRefcounting = 0x08000000

// cloneVolumeProbe reads the volume of an existing path through a handle, so
// that mount points and SUBST drives answer for the volume they lead to. A
// variable so a test can stand in for a volume this machine does not have.
var cloneVolumeProbe = volumeByHandle

func volumeByHandle(path string) (serial, flags uint32, err error) {
	ptr, err := windows.UTF16PtrFromString(fsx.LongPath(path))
	if err != nil {
		return 0, 0, err
	}
	h, err := windows.CreateFile(ptr, 0,
		windows.FILE_SHARE_READ|windows.FILE_SHARE_WRITE|windows.FILE_SHARE_DELETE,
		nil, windows.OPEN_EXISTING, windows.FILE_FLAG_BACKUP_SEMANTICS, 0)
	if err != nil {
		return 0, 0, err
	}
	defer windows.CloseHandle(h)
	err = windows.GetVolumeInformationByHandle(h, nil, 0, &serial, nil, &flags, nil, 0)
	return serial, flags, err
}

// sameCloneVolumeWithKnobs says src and dst lie on one volume that shares blocks
// between files, without reading global bench knobs when called from an isolated host.
func sameCloneVolumeWithKnobs(src, dst string, hasBenchKnobs bool) bool {
	if hasBenchKnobs {
		return false
	}
	srcSerial, srcFlags, err := cloneVolumeProbe(src)
	if err != nil || srcFlags&fileSupportsBlockRefcounting == 0 {
		return false
	}
	dir, err := fsx.Abs(dst)
	if err != nil {
		return false
	}
	for {
		if _, err := os.Lstat(dir); err == nil {
			break
		}
		parent := filepath.Dir(dir)
		if parent == dir {
			return false
		}
		dir = parent
	}
	dstSerial, dstFlags, err := cloneVolumeProbe(dir)
	return err == nil && dstSerial == srcSerial && dstFlags&fileSupportsBlockRefcounting != 0
}

// sameCloneVolume says src and dst lie on one volume that shares blocks between
// files. dst need not exist yet: its nearest existing folder answers. Any doubt
// is a no, which keeps the copy as it was.
func sameCloneVolume(src, dst string) bool {
	return sameCloneVolumeWithKnobs(src, dst, activeBenchKnobs() != nil)
}

// flushClonedPartial writes a partial made by CopyFileExW through to the disk
// before it takes its final name: Windows does not flush it. A variable so a
// test can see when it happens.
var flushClonedPartial = func(partial string, readOnly bool) error {
	if readOnly {
		// A read-only file cannot be opened for the flush. The caller sets the
		// attribute again after the rename.
		if err := os.Chmod(partial, 0o666); err != nil {
			return fmt.Errorf("cannot flush the target: %w", err)
		}
	}
	f, err := os.OpenFile(fsx.LongPath(partial), os.O_WRONLY, 0)
	if err != nil {
		return fmt.Errorf("cannot flush the target: %w", err)
	}
	err = callstat.Sync("flush.file", f)
	if cerr := f.Close(); err == nil {
		err = cerr
	}
	if err != nil {
		return fmt.Errorf("cannot flush the target: %w", err)
	}
	return nil
}
