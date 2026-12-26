package main

import (
	"crypto/rand"
	"errors"
	"fmt"
	"io/fs"
	"os"
	"path/filepath"
	"strings"

	"filedo/backupzip"
	"filedo/fsx"
)

// FILEDO-0349: `restore <archive> to <dir> into-existing` puts the archive's
// contents straight into an existing folder instead of a new folder named
// after the archive. Folders that already exist are merged into; a file or
// folder-versus-file name that already exists refuses the whole restore before
// anything is written, and nothing is ever overwritten.

// restoreIntoExistingRefusals returns the first conflicts between the archive
// entries and what already stands under dest.
func restoreIntoExistingRefusals(dest string, entries []backupzip.Screened) []string {
	var out []string
	for _, e := range entries {
		p := fsx.Exact(filepath.Join(dest, filepath.FromSlash(e.Rel)))
		st, err := os.Lstat(p)
		if err == nil {
			if e.Dir && st.IsDir() && !isInspectReparseLink(p, st) {
				continue
			}
			out = append(out, e.Rel)
		} else if !errors.Is(err, fs.ErrNotExist) {
			// A file standing where a parent folder is needed answers with a
			// path error that is not "not exist".
			out = append(out, e.Rel)
		}
		if len(out) >= 10 {
			break
		}
	}
	return out
}

func runRestoreIntoExisting(o *backupOpts, path string, fi os.FileInfo, sealed bool, hl *HistoryLogger) error {
	switch {
	case !o.haveTo:
		return exitClassf(10, "into-existing needs to <folder>: the existing folder the archive contents go into")
	case o.del:
		return exitClassf(10, "into-existing is not combined with del; restore into the folder first, then delete the archive")
	case o.suffix || o.haveConflict:
		return exitClassf(10, "into-existing never renames or replaces: drop suffix and --on-conflict")
	case o.permanent:
		return exitClassf(10, "into-existing replaces nothing, so --permanent has no meaning here")
	case isDryRun():
		return exitClassf(10, "into-existing has no dry-run preview yet; it refuses on any name clash before writing anything")
	case isResumeMode() || isResetMode():
		return exitClassf(10, "into-existing writes through a staging folder and has no resume; re-run it")
	}
	to, err := fsx.Abs(o.to)
	if err != nil {
		return err
	}
	if st, serr := os.Stat(to); serr != nil || !st.IsDir() {
		return exitClassf(11, "into-existing needs %s to be an existing folder", to)
	}
	dest := to

	zipPath := path
	if sealed {
		tmp, uerr := restoreUnseal(path, dest, o)
		if uerr != nil {
			return uerr
		}
		defer os.Remove(tmp)
		zipPath = tmp
	}
	zr, err := openZip(zipPath)
	if err != nil {
		return zipOpenError(path, err, "; nothing was written")
	}
	defer zr.Close()
	entries, err := backupzip.ScreenEntries(zr.File)
	if err != nil {
		return defectf("%s: %v", path, err)
	}
	if name, includeRoot := backupzip.ParseComment(zr.Comment); includeRoot {
		entries = backupzip.StripRootPrefix(entries, name)
	}

	if clash := restoreIntoExistingRefusals(dest, entries); len(clash) > 0 {
		runConflictItem("conflict", dest, "", "into-existing", "names already exist: "+strings.Join(clash, ", "))
		return conflictError(dest, "into-existing never overwrites; already there: "+strings.Join(clash, ", "))
	}

	files, bytes := backupzip.TotalSize(entries)
	if gerr := refuseGuardrailPreflight("restore", int64(files), int64(bytes), activeGuardrails()); gerr != nil {
		return gerr
	}
	if free, ferr := fdsecFreeSpaceFor(dest); ferr == nil && uint64(free) < 2*bytes+1<<20 {
		return exitClassf(13, "%s has %s free and the archive holds %s (it is staged, then moved); free some space or name another place with to", dest, formatBytes(uint64(free)), formatBytes(bytes))
	}
	fmt.Printf("restore: %s files, %s -> %s (into the existing folder)\n", formatCount(files), formatBytes(bytes), dest)

	rnd := make([]byte, 6)
	if _, rerr := rand.Read(rnd); rerr != nil {
		return rerr
	}
	stageParent := filepath.Dir(dest)
	if stageParent == dest {
		stageParent = dest
	}
	stage := filepath.Join(stageParent, fmt.Sprintf("filedo-restore-%x%s", rnd, fsx.PartialSuffix))
	if err := os.Mkdir(stage, 0o755); err != nil {
		return fmt.Errorf("cannot create the staging folder %s: %w", stage, err)
	}
	defer os.RemoveAll(stage)

	runStep("unpack", "Restoring the files")
	tracker := NewProgressTracker(files, int64(bytes))
	uo := backupzip.UnpackOptions{
		Stop:       guardBudgetStop(),
		Workers:    1,
		BufferSize: scaledBufferSize(1<<20, 4<<20, 128<<10),
		Progress: func(f, bb int64) {
			tracker.Update(f, bb)
			tracker.PrintProgress("restore")
		},
	}
	n, b, uerr := backupzip.Unpack(stage, entries, uo)
	if uerr != nil {
		switch {
		case errors.Is(uerr, backupzip.ErrStopped):
			return backupStopped("nothing was restored; the archive is untouched")
		case errors.Is(uerr, backupzip.ErrChecksum), errors.Is(uerr, backupzip.ErrHostileEntry):
			return defectf("%s: %v; nothing was restored", path, uerr)
		}
		return uerr
	}

	// Move the staged tree into place; on any failure undo what was moved.
	var madeDirs, madeFiles []string
	rollback := func() {
		for i := len(madeFiles) - 1; i >= 0; i-- {
			_ = os.Remove(madeFiles[i])
		}
		for i := len(madeDirs) - 1; i >= 0; i-- {
			_ = os.Remove(madeDirs[i])
		}
	}
	walkErr := fsx.WalkDir(stage, func(p string, d fs.DirEntry, werr error) error {
		if werr != nil {
			return werr
		}
		rel, rerr := fsx.Rel(stage, p)
		if rerr != nil || rel == "." {
			return rerr
		}
		p, target := fsx.Exact(p), fsx.Exact(filepath.Join(dest, rel))
		if d.IsDir() {
			if st, serr := os.Lstat(target); serr == nil && st.IsDir() {
				return nil
			}
			if merr := os.Mkdir(target, 0o755); merr != nil {
				return merr
			}
			madeDirs = append(madeDirs, target)
			staged, serr := os.Lstat(p)
			if serr != nil {
				return serr
			}
			return fsx.AddAttrs(target, fsx.AttrsOf(staged))
		}
		if mverr := renameNoReplaceWithLockRetry(nil, p, target); mverr != nil {
			return mverr
		}
		madeFiles = append(madeFiles, target)
		return nil
	})
	if walkErr != nil {
		rollback()
		return fmt.Errorf("could not place the restored files into %s (everything moved so far was taken back): %w", dest, walkErr)
	}

	fmt.Println()
	runNumber("files", n)
	runNumber("bytes", b)
	runData("intoExisting", true)
	runArtifact("restored", dest)
	recordReceiptTreeFromDisk("restored", dest, isVerifiedMode())
	runData("restored", dest)
	runData("destination", dest)
	runData("sourceArchive", path)
	runData("sourceArchiveDisposition", "kept")
	runData("sourceArchiveRemoved", false)
	runData("artifactsRemaining", true)
	fmt.Printf("OK %s -> %s (%s files, %s)\n", path, dest, formatCount(n), formatBytes(uint64(b)))
	hl.SetResult("restored", dest)

	j, jerr := openUndoJournal(undoRunHeader{
		Operation:    "restore",
		Summary:      fmt.Sprintf("%s -> %s", filepath.Base(path), dest),
		Undoable:     true,
		Storage:      "in-place",
		PlannedFiles: n,
		PlannedBytes: int64(b),
	})
	if jerr != nil {
		return fmt.Errorf("cannot open undo journal: %w", jerr)
	}
	var lines []undoJournalLine
	seq := 0
	for _, d := range madeDirs {
		seq++
		lines = append(lines, undoJournalLine{Kind: undoJournalEntry, Seq: seq, Op: undoOpCreateDir, Phase: undoPhaseDone, Dst: d, IsDir: true})
	}
	var affFiles, affBytes int64
	for _, f := range madeFiles {
		st, serr := os.Stat(f)
		if serr != nil {
			continue
		}
		seq++
		sz := st.Size()
		lines = append(lines, undoJournalLine{
			Kind: undoJournalEntry, Seq: seq, Op: undoOpCreate, Phase: undoPhaseDone,
			Src: path, Dst: f, Size: sz, FileCount: 1, NewSize: sz,
			NewMtime: formatUndoTime(st.ModTime()), NewSha256: hashFileHexIfSmall(f, sz),
		})
		affFiles++
		affBytes += sz
	}
	if len(lines) > 0 {
		_ = j.recordEntries(lines)
	}
	_ = j.closeFinish("completed", affFiles, affBytes, 0)
	runNumber("runId", j.runID)
	runData("runId", j.runID)
	runData("undoable", true)
	runData("storage", "in-place")
	runUndo(true, "in-place", j.runID)
	recordAtomicSuccess()
	fmt.Printf("run %d: restore can be undone with: filedo undo %d\n", j.runID, j.runID)
	return nil
}
