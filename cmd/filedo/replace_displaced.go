package main

import "os"

// Replacing a destination must never lose it (FILEDO-1081): either the new file
// is renamed over the old one in a single step, or the old one comes back from
// the Recycle Bin when the new one fails to arrive.

// placeReplacing runs place, which has to rename over dst atomically. Windows
// refuses that over a read-only file, so the attribute is lifted and put back
// on failure.
func placeReplacing(dst string, place func() error) error {
	info, serr := os.Lstat(dst)
	clearReadOnlyIfNeeded(dst)
	err := place()
	if err != nil && serr == nil && info.Mode().IsRegular() && info.Mode().Perm()&0o200 == 0 {
		_ = os.Chmod(dst, info.Mode().Perm())
	}
	return err
}

// restoreDisplaced brings a recycled destination back after the new file failed
// to arrive. False leaves the old file in the Recycle Bin for undo: there was
// nothing to restore, the name is taken again, or the restore failed.
func restoreDisplaced(rec recycleRecord, dst string) bool {
	if rec.DataPath == "" || fileExists(dst) {
		return false
	}
	return restoreRecycleWithLockRetry(nil, rec, dst) == nil
}
