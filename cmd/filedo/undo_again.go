package main

import (
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"syscall"
	"time"

	"filedo/fsx"
)

// An undo notes what it put back after each group of files. One that is cut
// short leaves files that are back in place and not noted, and the next undo of
// the same run meets them. These checks recognise such an item, so that it
// counts as restored and not as a conflict with a file of the user.

// looksLikeBefore says whether path is the item the run found there: the same
// kind, the same size and the same time. Without a recorded time it is not known.
func looksLikeBefore(e *undoEntryState, path string) bool {
	if e.Mtime.IsZero() {
		return false
	}
	info, err := os.Lstat(path)
	if err != nil || info.IsDir() != e.IsDir || info.Mode()&os.ModeSymlink != 0 {
		return false
	}
	return (e.IsDir || info.Size() == e.Size) && sameModTime(info.ModTime(), e.Mtime)
}

// backFromBin says whether an earlier undo already took the item out of the
// Recycle Bin and put it back at path.
func backFromBin(e *undoEntryState, rec recycleRecord, path string) bool {
	// The place itself first: mostly nothing is there, and a look into the bin
	// makes the restores next to it wait.
	return strings.TrimSpace(rec.DataPath) != "" && looksLikeBefore(e, path) && !undoRecycle.Exists(rec)
}

// backFromMove says whether an earlier undo already moved the item back: the
// original is in place, and its destination is free or holds again the file the
// move had displaced.
func backFromMove(e *undoEntryState, displaced recycleRecord) bool {
	if isCaseOnlyRename(e.Dst, e.Src) || !looksLikeBefore(e, e.Src) {
		return false
	}
	return !fileExists(e.Dst) || strings.TrimSpace(displaced.DataPath) != "" && !undoRecycle.Exists(displaced)
}

// emptyTargetIsBack says whether an earlier undo already put back the empty file
// the copy had filled.
func emptyTargetIsBack(e *undoEntryState) bool {
	if e.EmptyMtime.IsZero() {
		return false
	}
	info, err := os.Lstat(e.Dst)
	return err == nil && info.Mode().IsRegular() && info.Size() == 0 && sameModTime(info.ModTime(), e.EmptyMtime)
}

// putEmptyTargetBack makes the empty file again that the copy had filled.
func putEmptyTargetBack(e *undoEntryState) error {
	if e.EmptyMtime.IsZero() {
		return nil
	}
	f, err := os.OpenFile(e.Dst, os.O_CREATE|os.O_EXCL|os.O_WRONLY, 0o644)
	if err != nil {
		return err
	}
	if err := f.Close(); err != nil {
		return err
	}
	return fsx.SetFileTimes(e.Dst, e.EmptyMtime, e.EmptyMtime)
}

// undoSwapName is where a restore keeps the newer version while the previous
// one takes its place.
func undoSwapName(dst string, at time.Time) string {
	return fsx.SideName(dst, fmt.Sprintf(".filedo-undo-%019d", at.UnixNano()))
}

// removeUndoSwap removes the newer version that a restore cut short left under
// its side name. Only the very file the run had written is removed.
func removeUndoSwap(e *undoEntryState) {
	prefix := strings.TrimSuffix(undoSwapName(e.Dst, time.Unix(0, 0)), strings.Repeat("0", 19))
	for _, fd := range findByPrefix(prefix) {
		side := fsx.Child(filepath.Dir(e.Dst), syscall.UTF16ToString(fd.FileName[:]))
		if same, err := fileMatchesExpected(side, e.NewSize, e.NewMtime, e.NewSha256); err == nil && same {
			clearReadOnlyIfNeeded(side)
			_ = os.Remove(side)
		}
	}
}

// undoWavePaths holds the paths one group of undo steps touches at the same
// time. Two steps may share a group only when neither path is the other one or
// lies inside it.
type undoWavePaths struct{ paths, above map[string]struct{} }

func newUndoWavePaths() undoWavePaths {
	return undoWavePaths{map[string]struct{}{}, map[string]struct{}{}}
}

func (w undoWavePaths) add(paths ...string) {
	for _, p := range paths {
		if p == "" {
			continue
		}
		p = strings.ToLower(filepath.Clean(p))
		w.paths[p] = struct{}{}
		for up := filepath.Dir(p); up != p; p, up = up, filepath.Dir(up) {
			if _, known := w.above[up]; known {
				break // and everything above it
			}
			w.above[up] = struct{}{}
		}
	}
}

func (w undoWavePaths) overlaps(p string) bool {
	if p == "" {
		return false
	}
	p = strings.ToLower(filepath.Clean(p))
	if _, holds := w.above[p]; holds {
		return true
	}
	for {
		if _, taken := w.paths[p]; taken {
			return true
		}
		up := filepath.Dir(p)
		if up == p {
			return false
		}
		p = up
	}
}

// undoWaveIsRenames says whether a group only moves files back on a local
// drive, from where they were moved to or from its Recycle Bin.
func undoWaveIsRenames(wave []*undoEntryState) bool {
	for _, e := range wave {
		if e.Op != undoOpDelete && e.Op != undoOpMove || waitIsNetworkPath(e.Src) {
			return false
		}
	}
	return true
}

// renameSlowAfter is how long one rename may take before the rest of its group
// stops waiting for it.
const renameSlowAfter = 200 * time.Millisecond

// renamesInTurn runs renames on a local drive one after another. NTFS makes a
// rename and any other work in the same folder wait for each other, so several
// at once take about eight times longer. When one is slow - a locked file that
// is tried again, a drive that sleeps - the rest goes on side by side.
func renamesInTurn[T any](workers int, items []T, stop func() bool, fn func(int, T)) {
	for i, it := range items {
		if stop != nil && stop() {
			return
		}
		start := time.Now()
		fn(i, it)
		if time.Since(start) > renameSlowAfter {
			rest := i + 1
			parallelForEach(workers, items[rest:], stop, func(k int, it T) { fn(rest+k, it) })
			return
		}
	}
}
