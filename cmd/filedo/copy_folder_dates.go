package main

// Source folder times for copy and cross-volume move (FILEDO-0481). Writing
// into a folder moves its modification time, so the times are set in one pass
// after all content is written. Setting a folder's time does not touch its
// parent.

import (
	"fmt"
	"io/fs"
	"os"
	"path/filepath"
	"time"

	"filedo/fsx"
)

const copyKeepFolderDatesFlag = "--keep-folder-dates"

// copyKeepFolderDates is --keep-folder-dates for the copy command being run.
// Assigned at every copy dispatch, like copyPrecount.
var copyKeepFolderDates bool

// folderDateSlack covers the coarsest file-time step (FAT, 2 s).
const folderDateSlack = 2 * time.Second

type folderDate struct {
	src, dst string
	mtime    time.Time
}

// collectFolderDates lists the folders of src, parents first, with the folder
// of dst each one lands in. A file source has none.
func collectFolderDates(src, dst string, excludes *copyExcludeFilter) []folderDate {
	var list []folderDate
	_ = fsx.WalkDir(src, func(path string, d fs.DirEntry, err error) error {
		if d != nil && d.IsDir() && leaveOutWindowsOwn(src, path) {
			return filepath.SkipDir
		}
		if err != nil || !d.IsDir() {
			return nil // the copy itself reports what cannot be read
		}
		rel, rerr := fsx.Rel(src, path)
		if rerr != nil {
			return nil
		}
		if excludes.matchesDir(d.Name(), rel) {
			return filepath.SkipDir
		}
		if info, ierr := d.Info(); ierr == nil {
			list = append(list, folderDate{src: path, dst: fsx.Under(dst, rel), mtime: fsx.ModTimeOf(info)})
		}
		return nil
	})
	return list
}

// applyFolderDates sets the destination folders' times, children first. With a
// non-zero since, only folders written at or after it are set, so a run that
// failed leaves the folders it never reached alone.
func applyFolderDates(list []folderDate, since time.Time) {
	set, failed := 0, 0
	for i := len(list) - 1; i >= 0; i-- {
		f := list[i]
		info, err := os.Lstat(f.dst)
		if err != nil || !info.IsDir() || filepath.Dir(f.dst) == filepath.Clean(f.dst) {
			continue
		}
		if !since.IsZero() && fsx.ModTimeOf(info).Before(since.Add(-folderDateSlack)) {
			continue
		}
		if err := fsx.SetFileTimes(f.dst, time.Time{}, f.mtime); err != nil {
			failed++
			continue
		}
		set++
	}
	if set > 0 {
		runNumber("folderDatesSet", set)
	}
	if failed > 0 {
		runNumber("folderDatesFailed", failed)
		fmt.Printf("Warning: the date of %d folder(s) could not be set.\n", failed)
	}
}

// restoreSourceFolderDates puts back the times of source folders a stopped or
// partial move has emptied in part, so that a resumed run reads the real ones.
func restoreSourceFolderDates(list []folderDate) {
	for i := len(list) - 1; i >= 0; i-- {
		_ = fsx.SetFileTimes(list[i].src, time.Time{}, list[i].mtime)
	}
}

// runKeepingFolderDates runs one copy and then gives the destination folders
// the source folders' times, when the command asked for that.
func runKeepingFolderDates(src, dst string, copyRun func() error) error {
	if !copyKeepFolderDates {
		return copyRun()
	}
	excludes := copyExcludes
	start := time.Now()
	err := copyRun()
	var since time.Time
	if err != nil || runStopRequested() {
		since = start
	}
	applyFolderDates(collectFolderDates(src, dst, excludes), since)
	return err
}
