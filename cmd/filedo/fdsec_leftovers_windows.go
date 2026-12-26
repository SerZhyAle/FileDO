package main

import (
	"fmt"
	"os"
	"path/filepath"
	"strconv"
	"strings"

	"filedo/fsx"

	"golang.org/x/sys/windows"
)

// A process that is killed runs no cleanup, so what it was writing stays on
// the disk: an unfinished container beside the original, or - worse - a part
// of the decrypted content beside the container. The next run in the same
// folder takes it away.

const fdsecRestorePrefix = ".fdsec-restore-"

// fdsecRestorePattern names the temporary file or folder of a restore after
// the process that writes it.
func fdsecRestorePattern() string {
	o := thisRunOwner()
	return fmt.Sprintf("%sp%d-%s-*", fdsecRestorePrefix, o.PID, strconv.FormatInt(o.PIDStart, 36))
}

// fdsecRestoreOwner reads the owner back from such a name. A stage kept for
// --resume and a name from an older build carry no owner.
func fdsecRestoreOwner(name string) (runOwner, bool) {
	rest, ok := strings.CutPrefix(name, fdsecRestorePrefix+"p")
	parts := strings.Split(rest, "-")
	if !ok || len(parts) != 3 {
		return runOwner{}, false
	}
	pid, perr := strconv.Atoi(parts[0])
	start, serr := strconv.ParseInt(parts[1], 36, 64)
	if perr != nil || serr != nil || pid <= 0 || start <= 0 {
		return runOwner{}, false
	}
	return runOwner{PID: pid, PIDStart: start}, true
}

// removeDeadFdsecRestores removes from dir what restores of processes that no
// longer run have left there.
func removeDeadFdsecRestores(dir string) {
	for _, fd := range findByPrefix(filepath.Join(dir, fdsecRestorePrefix+"p")) {
		name := windows.UTF16ToString(fd.FileName[:])
		o, ok := fdsecRestoreOwner(name)
		if !ok || o == thisRunOwner() || o.otherAlive() || fd.FileAttributes&windows.FILE_ATTRIBUTE_REPARSE_POINT != 0 {
			continue
		}
		if os.RemoveAll(filepath.Join(dir, name)) == nil {
			fmt.Printf("Removed the unfinished restore of an interrupted run: %s\n", name)
		}
	}
}

// removeOldFdsecPartials removes the unfinished containers that an earlier
// process left for dstPath. One that is being written is open and cannot be
// removed; one that is younger than this process belongs to a run beside it.
func removeOldFdsecPartials(dstPath string) {
	base := filepath.Base(dstPath) + ".fdsec-partial-"
	for _, fd := range findByPrefix(dstPath + ".fdsec-partial-") {
		name := windows.UTF16ToString(fd.FileName[:])
		written := int64(fd.LastWriteTime.HighDateTime)<<32 | int64(fd.LastWriteTime.LowDateTime)
		if len(name) != len(base)+12 || !strings.EqualFold(name[:len(base)], base) || written >= ownProcessStartTime() ||
			fd.FileAttributes&(windows.FILE_ATTRIBUTE_REPARSE_POINT|windows.FILE_ATTRIBUTE_DIRECTORY) != 0 {
			continue
		}
		if os.Remove(filepath.Join(filepath.Dir(dstPath), name)) == nil {
			fmt.Printf("Removed the unfinished container of an interrupted run: %s\n", name)
		}
	}
}

// findByPrefix lists the entries whose path starts with prefix. Windows looks
// them up in the folder's index, so a folder of many files costs nothing extra.
func findByPrefix(prefix string) []windows.Win32finddata {
	name, err := windows.UTF16PtrFromString(fsx.LongPath(prefix + "*"))
	if err != nil {
		return nil
	}
	var fd windows.Win32finddata
	h, err := windows.FindFirstFile(name, &fd)
	if err != nil {
		return nil
	}
	defer windows.FindClose(h)
	var found []windows.Win32finddata
	for {
		found = append(found, fd)
		if windows.FindNextFile(h, &fd) != nil {
			return found
		}
	}
}
