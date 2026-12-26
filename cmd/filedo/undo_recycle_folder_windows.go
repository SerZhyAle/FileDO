//go:build windows

package main

import (
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"time"
	"unsafe"

	"golang.org/x/sys/windows"

	"filedo/fsx"
)

// The shell sets up the bin of a drive once and remembers that for the whole
// session. When the folder disappears afterwards - the drive was formatted anew,
// or somebody removed $Recycle.Bin to repair it - the shell does not make it
// again: SHFileOperationW cannot move the file there and deletes it for good
// (FILEDO-1403). So the folder is looked for before each call, and made here as
// the shell makes it.

const recycleDesktopINI = "[.ShellClassInfo]\r\nCLSID={645FF040-5081-101B-9F08-00AA002F954E}\r\nLocalizedResourceName=@%SystemRoot%\\system32\\shell32.dll,-8964\r\n"

// ensureRecycleBinDir makes sure that the bin folder of this user is on the
// drive. After an error nothing may be handed to the shell.
func ensureRecycleBinDir(binDir string) error {
	if fi, err := os.Lstat(binDir); err == nil && fi.IsDir() {
		return nil
	}
	root, sid := filepath.Dir(binDir), filepath.Base(binDir)
	const systemAndAdmins = "D:P(A;OICI;FA;;;SY)(A;OICI;FA;;;BA)"
	err := makeBinFolder(root, systemAndAdmins+"(A;;0x1201ad;;;BU)")
	if err == nil {
		err = makeBinFolder(binDir, systemAndAdmins+"(A;OICI;FA;;;"+sid+")")
	}
	if err == nil {
		// It gives the folder its look in Explorer; the bin works without it.
		ini := filepath.Join(binDir, "desktop.ini")
		if writeNewFile(ini, []byte(recycleDesktopINI)) == nil {
			_ = setBinAttributes(ini, windows.FILE_ATTRIBUTE_ARCHIVE)
		}
		return nil
	}
	return fmt.Errorf("the Recycle Bin folder %s is missing and cannot be made (%w); Windows would delete the file for good, so nothing was changed", strings.TrimPrefix(binDir, `\\?\`), err)
}

func makeBinFolder(dir, rights string) error {
	name, err := windows.UTF16PtrFromString(fsx.LongPath(dir))
	if err != nil {
		return err
	}
	sd, err := windows.SecurityDescriptorFromString(rights)
	if err != nil {
		return err
	}
	sa := windows.SecurityAttributes{SecurityDescriptor: sd}
	sa.Length = uint32(unsafe.Sizeof(sa))
	err = windows.CreateDirectory(name, &sa)
	if errors.Is(err, windows.ERROR_ALREADY_EXISTS) {
		fi, serr := os.Lstat(dir)
		if serr == nil && fi.IsDir() {
			return nil
		}
		return errors.Join(err, serr)
	}
	if err != nil {
		return err
	}
	return setBinAttributes(dir, 0)
}

func setBinAttributes(path string, more uint32) error {
	name, err := windows.UTF16PtrFromString(fsx.LongPath(path))
	if err != nil {
		return err
	}
	return windows.SetFileAttributes(name, windows.FILE_ATTRIBUTE_HIDDEN|windows.FILE_ATTRIBUTE_SYSTEM|more)
}

// shellBins holds for each volume root whether the shell put a file of ours into
// the bin there.
var (
	shellBinMu sync.Mutex
	shellBins  = map[string]bool{}
)

// shellBinWorks says whether the shell really recycles on this volume. On a drive
// that was formatted anew it can delete for good although the folder is there, so
// before it gets the first file of a user in this process it gets an empty one
// made here, beside that file. Without an answer it is not trusted.
func shellBinWorks(volInfo recycleVolumeInfo, beside string) bool {
	shellBinMu.Lock()
	defer shellBinMu.Unlock()
	works, known := shellBins[volInfo.VolumeRoot]
	if !known {
		works = tryShellBin(volInfo, beside, shellRecycleOne)
		shellBins[volInfo.VolumeRoot] = works
	}
	return works
}

func tryShellBin(volInfo recycleVolumeInfo, beside string, recycle func(path string)) bool {
	probe := filepath.Join(beside, "filedo-bin-check-"+recycleItemID()+recycleItemID()+".tmp")
	if tooLongForShell(probe) || writeNewFile(probe, nil) != nil {
		return false
	}
	before, since := snapshotRecycleInfoNames(volInfo.RecycleBinDir), time.Now()
	recycle(probe)
	_ = os.Remove(probe)
	rec, ok := findRecycleMatch(volInfo.RecycleBinDir, volInfo.VolumeRoot, probe, before, since.Add(-5*time.Second))
	if !ok {
		return false
	}
	_, err := os.Lstat(rec.DataPath)
	_ = os.Remove(rec.DataPath)
	_ = os.Remove(rec.InfoPath)
	return err == nil
}

func shellRecycleOne(path string) {
	from, err := windows.UTF16FromString(path)
	if err != nil {
		return
	}
	from = append(from, 0)
	_, _ = shellFileOperation(&shFileOpStructW{
		wFunc: foDelete, pFrom: &from[0], fFlags: fofAllowUndo | fofNoConfirmation | fofNoErrorUI | fofSilent,
	})
}
