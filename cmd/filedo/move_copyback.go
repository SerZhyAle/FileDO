package main

// A move to another drive that can be undone deletes each original once its copy
// is proven, so the source drive gets its space back; undo copies the file back
// from the destination (FILEDO-1352). The journal marks such an entry copyBack.
// An earlier build finds no Recycle Bin record in it and reports the file lost
// without touching the destination.

import (
	"context"
	"encoding/hex"
	"fmt"
	"os"

	"filedo/fsx"
)

// proveStagedCopy flushes a staged copy and reads it back against the source. It
// returns the digest of the source. In verified mode a copy that was not resumed
// by ranges may have been read back already; a resumed one carries the digest of
// the copy, so the source is read again.
func proveStagedCopy(partial *fsx.PartialFile, src, shaHex string, info os.FileInfo, resumed bool) (string, error) {
	if resumed || isVerifiedMode() {
		sum, _, err := hashFileBufferedSHA256(context.Background(), src)
		if err != nil {
			return "", err
		}
		shaHex = hex.EncodeToString(sum[:])
	}
	if err := partial.SyncAndClose(fsx.ModTimeOf(info)); err != nil {
		return "", err
	}
	if err := verifyWrittenFileHex(context.Background(), partial.PartialPath(), shaHex, info.Size()); err != nil {
		return "", err
	}
	return shaHex, nil
}

// proveExistingCopy does the same for a destination an interrupted run had
// already put in place.
func proveExistingCopy(dst, shaHex string, size int64) error {
	info, err := os.Lstat(dst)
	if err != nil {
		return err
	}
	if info.Mode().Perm()&0o200 == 0 {
		if err := os.Chmod(dst, info.Mode().Perm()|0o200); err != nil {
			return err
		}
		defer func() { _ = os.Chmod(dst, info.Mode().Perm()) }()
	}
	f, err := os.OpenFile(dst, os.O_RDWR, 0)
	if err != nil {
		return err
	}
	err = f.Sync()
	if cerr := f.Close(); err == nil {
		err = cerr
	}
	if err != nil {
		return err
	}
	return verifyWrittenFileHex(context.Background(), dst, shaHex, size)
}

// deleteMovedOriginal deletes an original whose copy is proven. It keeps one
// that was written since it was read, or that is the copy under another name.
func deleteMovedOriginal(src, dst string, copied os.FileInfo) error {
	now, err := os.Lstat(src)
	if err != nil {
		return err
	}
	if now.Size() != copied.Size() || !now.ModTime().Equal(copied.ModTime()) {
		return fmt.Errorf("%w: %q (the original is kept)", errSourceChanged, src)
	}
	same, err := fsx.SameFile(src, dst)
	if err != nil {
		return err
	}
	if same {
		return fmt.Errorf("%q and %q are one file; the original is kept", src, dst)
	}
	clearReadOnlyIfNeeded(src)
	return removeWithLockRetry(nil, src)
}

// copyBackFile writes the original again from the copy at the destination.
func copyBackFile(e *undoEntryState) error {
	info, err := os.Lstat(e.Dst)
	if err != nil {
		return err
	}
	partial, shaHex, err := copyFileStageVerified(e.Dst, e.Src, info)
	if err != nil {
		return err
	}
	mtime := e.Mtime
	if mtime.IsZero() {
		mtime = info.ModTime()
	}
	if err := partial.SyncAndClose(mtime); err != nil {
		partial.Abort()
		return err
	}
	if shaHex != e.NewSha256 {
		partial.Abort()
		return fmt.Errorf("the copy at %q changed while it was read back", e.Dst)
	}
	if err := verifyWrittenFileHex(context.Background(), partial.PartialPath(), shaHex, info.Size()); err != nil {
		partial.Abort()
		return err
	}
	if err := commitPartialWithLockRetry(nil, partial, e.Src, mtime, false, nil); err != nil {
		partial.Abort()
		return err
	}
	if e.Mode != 0 && e.Mode&0o200 == 0 {
		_ = os.Chmod(e.Src, os.FileMode(e.Mode))
	}
	return nil
}

// undoCopyBack undoes one copyBack entry: the original comes back from the
// destination, then the unchanged copy goes, then a replaced file returns.
func undoCopyBack(e *undoEntryState, failErr func(error) string) (status, path, reason string) {
	displaced := recycleRecord{InfoPath: e.DstRecycleInfo, DataPath: e.DstRecycleData, VolumeRoot: e.DstVolumeRoot}
	held := displaced.DataPath != "" && undoRecycle.Exists(displaced)
	if !held && backFromMove(e, displaced) {
		return "restored", e.Src, ""
	}
	matches := func(p string) (bool, error) {
		return fileMatchesExpected(p, e.NewSize, e.NewMtime, e.NewSha256)
	}
	switch {
	case !fileExists(e.Src):
		if !fileExists(e.Dst) {
			return "lost", e.Dst, "moved file is no longer at its destination"
		}
		ok, err := matches(e.Dst)
		if err != nil {
			return "failed", e.Dst, failErr(err)
		}
		if !ok {
			return "conflict", e.Dst, "destination was modified after the cross-drive move (kept untouched)"
		}
		if err := copyBackFile(e); err != nil {
			return "failed", e.Src, failErr(err)
		}
	case e.Phase == undoPhaseDone:
		// An undo cut short had copied it back already; anything else is the user's.
		ok, err := matches(e.Src)
		if err != nil {
			return "failed", e.Src, failErr(err)
		}
		if !ok {
			return "conflict", e.Src, "a file already exists at the original path (kept untouched)"
		}
	}
	// In phase "copied" the original was never deleted and only the copy goes.
	if fileExists(e.Dst) {
		ok, err := matches(e.Dst)
		if err != nil {
			return "failed", e.Dst, failErr(err)
		}
		if !ok {
			return "conflict", e.Dst, "destination was modified after the cross-drive move (kept untouched)"
		}
		clearReadOnlyIfNeeded(e.Dst)
		if err := removeWithLockRetry(nil, e.Dst); err != nil {
			return "failed", e.Dst, failErr(err)
		}
	}
	if displaced.DataPath != "" && !fileExists(e.Dst) {
		if !undoRecycle.Exists(displaced) {
			return "lost", e.Dst, "moved file restored, but displaced destination is no longer in the Recycle Bin"
		}
		if err := restoreRecycleWithLockRetry(nil, displaced, e.Dst); err != nil {
			return "failed", e.Dst, failErr(err)
		}
	}
	return "restored", e.Src, ""
}

// previewCopyBack says what undoCopyBack would refuse.
func previewCopyBack(e *undoEntryState) (status, path, reason string) {
	if backFromMove(e, recycleRecord{InfoPath: e.DstRecycleInfo, DataPath: e.DstRecycleData, VolumeRoot: e.DstVolumeRoot}) {
		return "", "", ""
	}
	check := e.Dst
	if fileExists(e.Src) {
		if e.Phase != undoPhaseDone {
			check = e.Dst
		} else {
			check = e.Src
		}
	} else if !fileExists(e.Dst) {
		return "lost", e.Dst, "moved file is no longer at its destination"
	}
	ok, err := fileMatchesExpected(check, e.NewSize, e.NewMtime, e.NewSha256)
	if err != nil || ok {
		return "", "", ""
	}
	if check == e.Src {
		return "conflict", e.Src, "a file already exists at the original path"
	}
	return "conflict", e.Dst, "destination was modified after the cross-drive move"
}
