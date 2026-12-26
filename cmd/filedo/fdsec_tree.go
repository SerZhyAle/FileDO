package main

import (
	"context"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"sort"
	"strings"
	"time"

	"golang.org/x/term"

	"filedo/fdsec"
	"filedo/fsx"
)

// Folder containers (SP-0009): `secure` on a folder packs the whole tree into
// one .fd-sec file (FDSEC-FORMAT suite 3), and `unsecure` on such a container
// restores the tree. The command surface is the file one - same verbs, same
// options, same destinations - and what is new lives here: the walk that
// refuses reparse points, the restore into a fresh temporary folder renamed
// into place as one unit, and the disposition of an original that is a tree.

// fdsecTreeTimes reads an entry's three timestamps the way a single file's are
// read (fdsecMetadataFromStat), so the walk and the file path cannot differ.
func fdsecTreeTimes(fi os.FileInfo) (time.Time, time.Time, time.Time) {
	m := fdsecMetadataFromStat(fi)
	return m.CreatedAt, m.AccessedAt, m.ModifiedAt
}

// fdsecScanTree walks a folder, refusing a link-like reparse point anywhere in
// it; OneDrive placeholders and other data-bearing reparse points are data
// (FDSEC-11), the same classification the single-file source uses.
func fdsecScanTree(root string) (*fdsec.Tree, error) {
	return fdsec.ScanTree(root, fdsec.ScanOptions{IsReparsePoint: fdsecRefusedReparse, Times: fdsecTreeTimes})
}

// fdsecPathInside reports whether p is root or lies under it, lexically and
// case-insensitively on Windows.
func fdsecPathInside(p, root string) bool {
	rel, err := filepath.Rel(root, p)
	if err != nil {
		return false
	}
	return rel == "." || (rel != ".." && !strings.HasPrefix(rel, ".."+string(filepath.Separator)) && !filepath.IsAbs(rel))
}

func fdsecSecureTree(path string, o *fdsecOpts, cred fdsec.Credential, hl *HistoryLogger) error {
	if jsonOutputMode && (o.del || o.wipe) && !o.assumeYes {
		return wrapInteractiveRefusal(usagef("removing or wiping the original folder requires confirmation; pass -y to proceed without a prompt"))
	}
	abs, err := fsx.Abs(path)
	if err != nil {
		return err
	}
	// The walk comes first: a reparse point anywhere in the tree refuses the
	// whole folder before a byte is read or a container name is chosen.
	tree, err := fdsecScanTree(abs)
	if err != nil {
		return err
	}

	dstPath, err := fdsecContainerPathFor(abs, filepath.Base(abs), o)
	if err != nil {
		return err
	}
	inside := false
	if dabs, derr := fsx.Abs(dstPath); derr == nil {
		inside = fdsecPathInside(strings.ToLower(dabs), strings.ToLower(abs))
	}
	// A junction, subst drive or other spelling of the folder passes the
	// lexical test, so the resolved location decides as well (AUD-09-F6).
	if !inside {
		if w, werr := fsx.Within(dstPath, abs); werr == nil {
			inside = w
		}
	}
	if inside {
		return usagef("the container would be written inside the folder it packs (%s); name a destination outside it with to <path>", dstPath)
	}
	// Force exit only; a graceful stop ends the pack at a chunk boundary and
	// the pack removes its own temporary file (FDSEC-02).
	removeCleanup := globalInterruptHandler.AddCleanup(func() {
		if globalInterruptHandler.IsForceExit() {
			removeFdsecPartials(dstPath)
		}
	})
	defer removeCleanup()

	var total int64
	files := 0
	for _, e := range tree.Entries {
		if !e.IsDir() {
			total += e.Size
			files++
		}
	}
	// The collision rule before the pack and again if the name was taken
	// while it ran; the final rename never replaces what it finds (FDSEC-01),
	// and an overwrite the user chose replaces the old container only after
	// the new one verified (FDSEC-03).
	var info fdsec.Info
	for attempt := 0; ; attempt++ {
		var replace bool
		dstPath, replace, err = fdsecResolveCollision(dstPath, o, false)
		if err != nil {
			return err
		}
		removeOldFdsecPartials(dstPath)
		opts := []fdsec.StreamOption{newFdsecTracker("secure", total), fdsecStreamStop(), fdsecReadBackVerifyOpt()}
		if replace {
			opts = append(opts, fdsec.AllowReplace())
		}
		info, err = fdsec.PackTreeFile(dstPath, tree, cred, fdsec.Params{}, opts...)
		if errors.Is(err, fdsec.ErrExists) && attempt < 5 {
			fmt.Printf("%s%s was created by something else while this pack ran; choosing again.\n", fdsecEndProgress(), dstPath)
			continue
		}
		if fdsecStopped(err) {
			recordResumeNext("Re-run with --resume to continue sealing the folder.")
			fmt.Printf("%sStopped: nothing was written for %s; the folder is untouched.\n", fdsecEndProgress(), path)
			return errFdsecStopped
		}
		if err != nil {
			return err
		}
		break
	}
	if o.produced != nil {
		o.produced[fdsecPathKey(dstPath)] = true
	}

	secrecy := "encrypted"
	if len(cred) == 0 {
		secrecy = "obfuscation only - NO SECRECY (empty password)"
	}
	folders := len(tree.Entries) - files
	fmt.Printf("%sOK %s -> %s (%s, folder of %d entries: %d files, %d folders, %s, container %s)\n",
		fdsecEndProgress(), path, dstPath, secrecy, len(tree.Entries), files, folders, formatBytes(uint64(info.Size)), formatBytes(uint64(info.TotalLen)))
	if o.rename {
		runArtifactWithHistory("container", dstPath, filepath.Dir(dstPath))
	} else {
		runArtifact("container", dstPath)
	}
	recordFdsecSecureOutcome(o, fdsecSecureSummary{
		Container:           dstPath,
		ContainerBytes:      info.TotalLen,
		SourceBytes:         info.Size,
		Chunks:              info.Chunks,
		Suite:               fdsec.SuiteID3,
		FormatVersion:       fdsec.FormatVersion,
		IsTree:              true,
		Entries:             int64(len(tree.Entries)),
		Files:               files,
		Folders:             folders,
		OriginalDisposition: "kept",
	})
	if o.rename {
		// The folder that holds it, never the names (CLI-21).
		hl.HideTarget(path)
		runHideTargetPath(path)
		recordReceiptSecuredContainer(dstPath, info.TotalLen, true)
		hl.SetResult("container", filepath.Dir(dstPath))
	} else {
		recordReceiptSecuredContainer(dstPath, info.TotalLen, false)
		hl.SetResult("container", dstPath)
	}
	hl.SetResult("secrecy", secrecy)
	hl.SetResult("folder", true)
	hl.SetResult("entries", len(tree.Entries))

	if o.del || o.wipe {
		return fdsecDisposeTree(path, abs, tree, o, hl)
	}
	return nil
}

// fdsecDisposeTree carries out `del` or `wipe` on a packed folder - only now,
// after PackTreeFile read the whole container back (invariant 1), and only for
// what that read-back proved. The folder is walked again and compared with the
// packed manifest; if anything was added, removed or changed since, nothing is
// touched, because deleting a file that is not in the container is deleting it
// for good. The removal itself is entry by entry, deepest first, never a
// recursive delete: an entry it does not know stops it rather than going with
// the rest.
func fdsecDisposeTree(path, abs string, packed *fdsec.Tree, o *fdsecOpts, hl *HistoryLogger) error {
	kept := func(reason string) error {
		fmt.Printf("Original folder kept (%s): %s\n", reason, path)
		setFdsecOriginalDisposition(o, "kept")
		hl.SetResult("original", "kept")
		return nil
	}
	// The classification the folder wipe uses: a drive root, a share root, a
	// reparse point, the system TEMP. -y never waives it (invariant 9); here
	// there is no second confirmation to offer, so the answer is to keep it.
	if dangerous, reason := classifyWipeTarget(abs); dangerous {
		return kept(reason + "; remove it yourself if you mean it")
	}
	// Nothing is removed under a Stopped verdict (FDSEC-02).
	if runStopRequested() {
		kept("stopped before the original was removed; the container is complete and verified")
		return errFdsecStopped
	}
	now, err := fdsecScanTree(abs)
	if err != nil {
		return kept(fmt.Sprintf("it could not be walked again: %v", err))
	}
	if !fdsecSameTree(packed.Entries, now.Entries) {
		return kept("it changed after it was packed - the container holds the folder as it was, so nothing is removed")
	}

	entries := append([]fdsec.TreeEntry(nil), packed.Entries...)
	sort.Slice(entries, func(i, j int) bool { return entries[i].Path > entries[j].Path }) // children before parents
	files := 0
	for _, e := range entries {
		if !e.IsDir() {
			files++
		}
	}

	if o.wipe {
		// An overwrite reaches every name of a file: a hard link outside the
		// folder (or a second one inside it) would be left holding random
		// bytes. Every file is asked before the first one is touched, so the
		// folder is either wiped whole or kept whole (AUD-03-F1).
		for _, e := range entries {
			if e.IsDir() {
				continue
			}
			refusal, lerr := wipeLinkRefusal(filepath.Join(abs, filepath.FromSlash(e.Path)))
			if lerr != nil {
				return kept(fmt.Sprintf("the hard links of %s could not be counted: %v", e.Path, lerr))
			}
			if refusal != nil {
				return kept(fmt.Sprintf("%s has %d hard links and an overwrite would destroy the other names too; remove the extra links, or use del", e.Path, refusal.Links))
			}
		}
		fmt.Printf("\nThe container was read back and every file verified against its digest.\n")
		fmt.Printf("WIPE will overwrite and remove every file of the original folder, then the folder itself:\n  %s (%d files, %d folders)\n", path, files, len(entries)-files)
		fmt.Printf("Honest caveat: on SSDs, copy-on-write and journaled volumes, overwrite-in-place\nlowers the odds of recovery but does not guarantee erasure.\n")
		if !o.assumeYes {
			fmt.Printf("Type WIPE to continue: ")
			line, rerr := readConsoleLine()
			if rerr != nil {
				// Nobody could answer - not a refusal: the folder stays, the
				// container stands, and the run is not a success (SP-0126 R1).
				fmt.Printf("Original folder kept (nobody could answer the question): %s\n", path)
				setFdsecOriginalDisposition(o, "not-asked")
				hl.SetResult("original", "not-asked")
				return usagef("the wipe needs a confirmation: nobody could answer the prompt, nothing wiped - pass -y to wipe without a prompt")
			}
			if strings.TrimSpace(line) != "WIPE" {
				return kept("wipe not confirmed")
			}
		}
	} else if !o.assumeYes {
		fmt.Printf("\nThe container was read back and every file verified against its digest.\n")
		fmt.Printf("Delete the original folder %s (%d files, %d folders)? This is a normal delete - the bytes stay recoverable until reused (y/N): ", path, files, len(entries)-files)
		line, rerr := readConsoleLine()
		if rerr != nil {
			// Nobody could answer - not a refusal: the folder stays, the
			// container stands, and the run is not a success (SP-0126 R1).
			fmt.Printf("Original folder kept (nobody could answer the question): %s\n", path)
			setFdsecOriginalDisposition(o, "not-asked")
			hl.SetResult("original", "not-asked")
			return usagef("the delete needs a confirmation: nobody could answer the prompt, nothing deleted - pass -y to delete without a prompt")
		}
		if ans := strings.ToLower(strings.TrimSpace(line)); ans != "y" && ans != "yes" {
			return kept("delete not confirmed")
		}
	}

	// Asked again after the prompt: the folder may have changed, or a stop
	// may have arrived, while the question waited.
	if runStopRequested() {
		kept("stopped before the original was removed; the container is complete and verified")
		return errFdsecStopped
	}
	if again, err := fdsecScanTree(abs); err != nil || !fdsecSameTree(packed.Entries, again.Entries) {
		return kept("it changed after it was packed - the container holds the folder as it was, so nothing is removed")
	}

	if o.del && !o.permanent {
		if rerr := fdsecRecycleEntry(o, abs, true, packed.Meta.TotalSize, time.Time{}, 0, int64(files)); rerr != nil {
			return fmt.Errorf("could not move original folder to Recycle Bin (the container is complete and verified): %w", rerr)
		}
		runNumber("freedBytes", packed.Meta.TotalSize)
		runData("artifactsRemaining", false)
		fmt.Printf("Original folder moved to Recycle Bin (undoable): %s\n", path)
		setFdsecOriginalDisposition(o, "deleted")
		hl.SetResult("original", "deleted")
		return nil
	}

	removed := 0
	for _, e := range entries {
		if runStopRequested() {
			return fmt.Errorf("stopped after removing %d of %d entries (the container is complete and verified): %w", removed, len(entries), errFdsecStopped)
		}
		p := filepath.Join(abs, filepath.FromSlash(e.Path))
		var rerr error
		switch {
		case e.IsDir():
			rerr = os.Remove(p)
		case o.wipe:
			if fi, serr := os.Stat(p); serr == nil && fi.Mode().Perm()&0o200 == 0 {
				_ = os.Chmod(p, fi.Mode().Perm()|0o200)
			}
			rerr = wipeFileInPlace(p)
		default:
			rerr = os.Remove(p)
		}
		if rerr != nil {
			return fmt.Errorf("removed %d of %d entries, then stopped (the container is complete and verified): %w", removed, len(entries), rerr)
		}
		removed++
	}
	if err := os.Remove(abs); err != nil {
		return fmt.Errorf("every entry was removed but the folder itself was not (the container is complete and verified): %w", err)
	}
	runNumber("freedBytes", packed.Meta.TotalSize)
	runData("artifactsRemaining", false)
	runData("undoable", false)
	runData("storage", "none")
	runUndo(false, "none", 0)
	if o.wipe {
		fmt.Printf("Original folder overwritten and removed: %s\n", path)
		setFdsecOriginalDisposition(o, "wiped")
		hl.SetResult("original", "wiped")
	} else {
		fmt.Printf("Original folder removed permanently (cannot be undone): %s\n", path)
		setFdsecOriginalDisposition(o, "deleted")
		hl.SetResult("original", "deleted")
	}
	return nil
}

// fdsecSameTree compares two walks of one folder: same paths, kinds, sizes and
// modification times.
func fdsecSameTree(a, b []fdsec.TreeEntry) bool {
	if len(a) != len(b) {
		return false
	}
	key := func(es []fdsec.TreeEntry) map[string]fdsec.TreeEntry {
		m := make(map[string]fdsec.TreeEntry, len(es))
		for _, e := range es {
			m[e.Path] = e
		}
		return m
	}
	mb := key(b)
	for _, e := range a {
		f, ok := mb[e.Path]
		if !ok || f.Kind != e.Kind || f.Size != e.Size || !f.ModifiedAt.Equal(e.ModifiedAt) {
			return false
		}
	}
	return true
}

// fdsecUnsecureTree restores a directory container (SP-0009 section 8). The
// tree is written into a fresh temporary folder beside the destination -
// same parent, so the same volume - and renamed into place as one directory
// only after the manifest and every file verified; an interrupted restore
// leaves an obviously-partial .fdsec-restore-* folder and never a half tree
// under the destination name. Overwrite is decided for the tree as a whole,
// before anything is written: an existing destination is never merged into.
func fdsecUnsecureTree(path string, c *fdsec.Container, src *os.File, containerSize int64, o *fdsecOpts, hl *HistoryLogger) error {
	tm, err := c.TreeMetadata()
	if err != nil {
		return err
	}
	finalPath, err := fdsecRestorePath(path, tm.Name, o)
	if err != nil {
		return fdsecScreenEventError(err)
	}
	origDest := finalPath
	var treeRenamed, treeReplace bool
	var treeAppliedPolicy, treeReplaceReason string
	var treeExistingInfo os.FileInfo
	var treeExistingSize int64
	var treeExistingVol string
	if o.haveConflict {
		dstInfo, lerr := os.Lstat(finalPath)
		if lerr != nil && !errors.Is(lerr, os.ErrNotExist) {
			return fdsecScreenEventError(lerr)
		}
		if lerr == nil {
			parent := filepath.Dir(finalPath)
			switch o.conflict {
			case ConflictFail:
				runConflictItem("conflict", finalPath, "", string(ConflictFail), "destination already exists")
				runData("conflictPolicy", string(ConflictFail))
				return fdsecScreenEventError(conflictError("a folder with the restored name in "+parent, ""))

			case ConflictKeep:
				runNumber("restoredBytes", int64(0))
				runNumber("containerBytes", containerSize)
				runNumber("suite", c.Suite())
				runNumber("formatVersion", c.FormatVersion())
				runNumber("entries", int64(0))
				runNumber("keptFiles", int64(1))
				runConflictItem("kept", finalPath, "", string(ConflictKeep), "destination already exists; preserved existing destination")
				runSetData(map[string]interface{}{
					"isTree":                 true,
					"entries":                0,
					"suite":                  c.Suite(),
					"formatVersion":          c.FormatVersion(),
					"restoredBytes":          int64(0),
					"containerBytes":         containerSize,
					"conflictPolicy":         string(ConflictKeep),
					"skipped":                true,
					"containerDisposition":   "kept",
					"sourceContainerRemoved": false,
					"artifactsRemaining":     true,
				})
				hl.SetResult("restored", parent)
				fmt.Printf("%sKept existing destination in %s (--on-conflict keep); container untouched.\n", fdsecEndProgress(), parent)
				return nil

			case ConflictRename:
				chosen, rerr := conflictRenamePath(finalPath, true, nil)
				if rerr != nil {
					return fdsecScreenEventError(rerr)
				}
				finalPath = chosen
				treeRenamed = true
				treeAppliedPolicy = string(ConflictRename)

			case ConflictNewer:
				srcMtime := time.Time{}
				if !tm.ModifiedAt.IsZero() {
					srcMtime = tm.ModifiedAt
				} else if cfi, serr := src.Stat(); serr == nil {
					srcMtime = cfi.ModTime()
				}
				dstMtime := pathLatestModTime(finalPath, dstInfo)
				switch newerCompare(srcMtime, dstMtime) {
				case newerSrcOlder:
					runNumber("restoredBytes", int64(0))
					runNumber("containerBytes", containerSize)
					runNumber("suite", c.Suite())
					runNumber("formatVersion", c.FormatVersion())
					runNumber("entries", int64(0))
					runNumber("skippedOlderFiles", int64(1))
					runConflictItem("skipped", finalPath, "", string(ConflictNewer), "skipped-older")
					runSetData(map[string]interface{}{
						"isTree":                 true,
						"entries":                0,
						"suite":                  c.Suite(),
						"formatVersion":          c.FormatVersion(),
						"restoredBytes":          int64(0),
						"containerBytes":         containerSize,
						"conflictPolicy":         string(ConflictNewer),
						"skipped":                true,
						"containerDisposition":   "kept",
						"sourceContainerRemoved": false,
						"artifactsRemaining":     true,
					})
					hl.SetResult("restored", parent)
					fmt.Printf("%sSkipped folder restore in %s (--on-conflict newer, skipped-older); container untouched.\n", fdsecEndProgress(), parent)
					return nil
				case newerTie:
					runNumber("restoredBytes", int64(0))
					runNumber("containerBytes", containerSize)
					runNumber("suite", c.Suite())
					runNumber("formatVersion", c.FormatVersion())
					runNumber("entries", int64(0))
					runNumber("skippedTieFiles", int64(1))
					runConflictItem("skipped", finalPath, "", string(ConflictNewer), "skipped-tie")
					runSetData(map[string]interface{}{
						"isTree":                 true,
						"entries":                0,
						"suite":                  c.Suite(),
						"formatVersion":          c.FormatVersion(),
						"restoredBytes":          int64(0),
						"containerBytes":         containerSize,
						"conflictPolicy":         string(ConflictNewer),
						"skipped":                true,
						"containerDisposition":   "kept",
						"sourceContainerRemoved": false,
						"artifactsRemaining":     true,
					})
					hl.SetResult("restored", parent)
					fmt.Printf("%sSkipped folder restore in %s (--on-conflict newer, skipped-tie); container untouched.\n", fdsecEndProgress(), parent)
					return nil
				}
				treeAppliedPolicy = string(ConflictNewer)
				treeReplaceReason = "replaced older destination"
				fallthrough

			case ConflictReplace:
				if treeAppliedPolicy == "" {
					treeAppliedPolicy = string(ConflictReplace)
					treeReplaceReason = "replaced existing destination"
				}
				if err := checkUndoProtectedPath(finalPath); err != nil {
					return err
				}
				if isInspectReparseLink(finalPath, dstInfo) {
					return &jsonRefusalError{
						code:   12,
						reason: reasonProtectedTarget,
						err:    fmt.Errorf("refusing to replace reparse point in %s", parent),
					}
				}
				treeExistingInfo = dstInfo
				treeExistingSize = dstInfo.Size()
				if dstInfo.IsDir() {
					if _, tb, cerr := countFolderForUndo(finalPath); cerr == nil {
						treeExistingSize = tb
					}
				}
				treeExistingVol, _ = volumeRootForUndoPath(finalPath)
				if !o.permanent {
					ok, reason, perr := checkRecyclePreflight(map[string]int64{treeExistingVol: treeExistingSize})
					if perr != nil {
						return perr
					}
					if !ok {
						return undoPreflightRefusal(reason, "pass --permanent to replace without Recycle Bin protection")
					}
				}
				treeReplace = true
			}
		}
	} else {
		finalPath, err = fdsecResolveTreeCollision(finalPath, o.assumeYes)
		if err != nil {
			return fdsecScreenEventError(err)
		}
	}
	parent := filepath.Dir(finalPath)

	type fdsecTreeCheckpointState struct {
		Schema               string          `json:"schema"`
		Version              int             `json:"version"`
		ContainerFingerprint fileFingerprint `json:"containerFingerprint"`
		StageName            string          `json:"stageName"`
		UpdatedAt            time.Time       `json:"updatedAt"`
	}
	const (
		fdsecTreeCheckpointSchema  = "filedo.fdsec-tree-checkpoint"
		fdsecTreeCheckpointVersion = 1
	)
	isValidStageName := func(name string) bool {
		return strings.HasPrefix(name, fdsecRestorePrefix) && !strings.ContainsAny(name, `/\`) && name != "." && name != ".."
	}

	resumeMode := isResumeMode()
	resetMode := isResetMode()
	if resumeMode || resetMode {
		sweepExpiredCheckpoints()
	}
	treeCPKey := sha256HexString("unsecure-tree\x00" + strings.ToLower(canonicalResumePath(path)) + "\x00" + strings.ToLower(canonicalResumePath(parent)))
	treeCPPath, _ := checkpointPath("fdsec-tree", treeCPKey)
	if resetMode && treeCPPath != "" {
		var oldCP fdsecTreeCheckpointState
		if lerr := loadCheckpointJSON(treeCPPath, &oldCP); lerr == nil && isValidStageName(oldCP.StageName) {
			_ = os.RemoveAll(filepath.Join(parent, oldCP.StageName))
		}
		removeCheckpoint(treeCPPath)
	}

	var tmpDir string
	reusingStage := false
	if resumeMode && !resetMode && treeCPPath != "" {
		var st fdsecTreeCheckpointState
		if lerr := loadCheckpointJSON(treeCPPath, &st); lerr == nil &&
			st.Schema == fdsecTreeCheckpointSchema &&
			st.Version == fdsecTreeCheckpointVersion &&
			!st.UpdatedAt.IsZero() &&
			checkpointNow().Sub(st.UpdatedAt) <= checkpointRetention &&
			isValidStageName(st.StageName) {
			cand := filepath.Join(parent, st.StageName)
			if verifyFileFingerprint(path, nil, st.ContainerFingerprint) == "" {
				if info, serr := os.Lstat(cand); serr == nil && info.IsDir() {
					tmpDir = cand
					reusingStage = true
				}
			} else {
				_ = os.RemoveAll(cand)
				removeCheckpoint(treeCPPath)
			}
		} else if !errors.Is(lerr, os.ErrNotExist) {
			removeCheckpoint(treeCPPath)
		}
	}
	removeDeadFdsecRestores(parent)
	if !reusingStage {
		tmpDir, err = os.MkdirTemp(parent, fdsecRestorePattern())
		if err != nil {
			return err
		}
	}
	done := false
	defer func() {
		if !done {
			os.RemoveAll(tmpDir)
		}
	}()
	// Force exit only: a graceful stop ends the restore at a chunk boundary
	// and the defer above removes the temporary folder once nothing in it is
	// open (FDSEC-02).
	removeCleanup := globalInterruptHandler.AddCleanup(func() {
		if globalInterruptHandler.IsForceExit() && !done {
			os.RemoveAll(tmpDir)
		}
	})
	defer removeCleanup()

	// Every name inside the folder becomes a path under the destination, with no
	// alternate: the manifest is checked against what Windows can create after
	// it authenticated and before the first entry is written, so a refusal
	// leaves the temporary folder empty (FDSEC-BEHAVIOUR 1.6 section 18). The
	// root's own name was checked above, where rename and to <path> pass.
	var entries []fdsec.TreeEntry
	var resumedTreeFiles int64
	if reusingStage {
		tm, entries, resumedTreeFiles, err = c.UnpackTreeIntoResumable(tmpDir, newFdsecTracker("unsecure", containerSize), fdsecStreamStop(),
			fdsecNameGate(fdsecUseTreeEntry, true), fdsecReadBackVerifyOpt())
	} else {
		tm, entries, err = c.UnpackTreeInto(tmpDir, newFdsecTracker("unsecure", containerSize), fdsecStreamStop(),
			fdsecNameGate(fdsecUseTreeEntry, true), fdsecReadBackVerifyOpt())
	}
	keepTreeStageOnError := func() bool {
		if treeCPPath == "" {
			return false
		}
		if dirIsEmpty(tmpDir) {
			return false
		}
		fp, ferr := computeFileFingerprint(path, nil)
		if ferr != nil {
			return false
		}
		stageName := filepath.Base(tmpDir)
		if !isValidStageName(stageName) {
			return false
		}
		// The kept folder outlives this process, so it gives up the name that
		// says whose it is.
		if _, owned := fdsecRestoreOwner(stageName); owned {
			kept := fdsecRestorePrefix + stageName[strings.LastIndexByte(stageName, '-')+1:]
			if renameNoReplaceWithLockRetry(context.Background(), tmpDir, filepath.Join(parent, kept)) != nil {
				return false
			}
			tmpDir, stageName = filepath.Join(parent, kept), kept
		}
		if serr := saveCheckpointJSON(treeCPPath, fdsecTreeCheckpointState{
			Schema:               fdsecTreeCheckpointSchema,
			Version:              fdsecTreeCheckpointVersion,
			ContainerFingerprint: fp,
			StageName:            stageName,
			UpdatedAt:            checkpointNow().UTC(),
		}); serr != nil {
			return false
		}
		done = true
		recordResumeNext("Re-run unsecure with --resume to continue restoring remaining entries.")
		return true
	}
	if fdsecStopped(err) {
		if keepTreeStageOnError() {
			fmt.Printf("%sStopped: partial folder progress saved; re-run with --resume to finish.\n", fdsecEndProgress())
		} else {
			fmt.Printf("%sStopped: nothing was restored and the container is untouched.\n", fdsecEndProgress())
		}
		return errFdsecStopped
	}
	if err != nil {
		// A write error names <tmpDir>\<sealed entry path>, so it is screened
		// like the single-file restore's (AUD-09-F1). The container's own
		// classes never echo an entry path and keep their event text.
		if isVerifyMismatch(err) || errors.Is(err, fdsec.ErrCredentialOrTamper) || errors.Is(err, fdsec.ErrDamaged) || errors.Is(err, fdsec.ErrUnsupported) {
			return err
		}
		keepTreeStageOnError()
		return fdsecScreenEventError(err)
	}
	if runStopRequested() {
		if keepTreeStageOnError() {
			fmt.Printf("%sStopped: partial folder progress saved; re-run with --resume to finish.\n", fdsecEndProgress())
		} else {
			fmt.Printf("%sStopped: nothing was restored and the container is untouched.\n", fdsecEndProgress())
		}
		return errFdsecStopped
	}
	removeCheckpoint(treeCPPath)
	// Timestamps last, deepest first: writing a child moves its parent's
	// modification time, so a folder's own times are set after its contents.
	for i := len(entries) - 1; i >= 0; i-- {
		e := entries[i]
		fdsecRestoreTimes(filepath.Join(tmpDir, filepath.FromSlash(e.Path)), fdsec.Metadata{CreatedAt: e.CreatedAt, AccessedAt: e.AccessedAt, ModifiedAt: e.ModifiedAt})
	}
	fdsecRestoreTimes(tmpDir, fdsec.Metadata{CreatedAt: tm.CreatedAt, AccessedAt: tm.AccessedAt, ModifiedAt: tm.ModifiedAt})

	var treeUndoRunID int64
	if treeReplace {
		if !o.permanent {
			j, jerr := openUndoJournal(undoRunHeader{
				Operation:    "unsecure-replace",
				Summary:      fmt.Sprintf("unsecure -> %s", parent),
				Undoable:     true,
				Storage:      "recycle-bin",
				PlannedFiles: int64(len(entries)),
				PlannedBytes: tm.TotalSize,
			})
			if jerr != nil {
				return fmt.Errorf("cannot open undo journal: %w", jerr)
			}
			_ = j.recordEntry(undoJournalLine{
				Seq:        1,
				Op:         undoOpDelete,
				Phase:      undoPhaseIntent,
				Src:        finalPath,
				IsDir:      treeExistingInfo.IsDir(),
				Size:       treeExistingSize,
				Mtime:      formatUndoTime(treeExistingInfo.ModTime()),
				Mode:       uint32(treeExistingInfo.Mode().Perm()),
				FileCount:  1,
				VolumeRoot: treeExistingVol,
			})
			rec, rerr := recycleWithLockRetry(nil, finalPath)
			if rerr != nil {
				_ = j.recordEntry(undoJournalLine{Seq: 1, Op: undoOpDelete, Phase: undoPhaseAborted})
				_ = j.closeFinish("failed", 0, 0, 0)
				return fdsecScreenEventError(rerr)
			}
			_ = j.recordEntry(undoJournalLine{
				Seq:         1,
				Op:          undoOpDelete,
				Phase:       undoPhaseDone,
				VolumeRoot:  rec.VolumeRoot,
				RecycleInfo: rec.InfoPath,
				RecycleData: rec.DataPath,
			})
			if fdsecBeforeTreeRename != nil {
				fdsecBeforeTreeRename(finalPath)
			}
			if err := renameNoReplace(tmpDir, finalPath); err != nil {
				_ = j.closeFinish("partial", 0, 0, treeExistingSize)
				return fdsecScreenEventError(err)
			}
			done = true
			_ = j.closeFinish("completed", int64(len(entries)), tm.TotalSize, treeExistingSize)
			treeUndoRunID = j.runID
		} else {
			if rerr := parallelRemoveAll(finalPath, 1, runStopRequested); rerr != nil {
				return fdsecScreenEventError(rerr)
			}
			if fdsecBeforeTreeRename != nil {
				fdsecBeforeTreeRename(finalPath)
			}
			if err := renameNoReplace(tmpDir, finalPath); err != nil {
				return fdsecScreenEventError(err)
			}
			done = true
		}
	} else {
		// The destination was free when the question was asked; a rename onto a
		// name that appeared since would merge or fail, so ask the disk again.
		if _, serr := os.Lstat(finalPath); serr == nil {
			return fdsecScreenEventError(fmt.Errorf("%s appeared while the folder was being restored; nothing was moved into place", finalPath))
		}
		if fdsecBeforeTreeRename != nil {
			fdsecBeforeTreeRename(finalPath)
		}
		// os.Rename would replace a file that appeared since the check above;
		// the move into place never replaces anything (AUD-09-F5).
		if err := renameNoReplace(tmpDir, finalPath); err != nil {
			if errors.Is(err, errDestinationExists) {
				return fdsecScreenEventError(fmt.Errorf("%s appeared while the folder was being restored; nothing was moved into place", finalPath))
			}
			return fdsecScreenEventError(err)
		}
		done = true
	}

	files := 0
	for _, e := range entries {
		if !e.IsDir() {
			files++
		}
	}
	folders := len(entries) - files
	fmt.Printf("%sOK %s -> %s (folder of %d entries: %d files, %d folders, %s)\n", fdsecEndProgress(), path, finalPath, len(entries), files, folders, formatBytes(uint64(tm.TotalSize)))
	runArtifactWithHistory("restored", finalPath, parent)
	if isReceiptEnabled() {
		runReceiptItem(ProofReceiptItem{
			Action: "unsecured",
			Source: receiptAbsPath(path),
			Status: "ok",
		})
	}
	runNumber("restoredBytes", tm.TotalSize)
	runNumber("containerBytes", containerSize)
	runNumber("suite", c.Suite())
	runNumber("formatVersion", c.FormatVersion())
	runNumber("entries", len(entries))
	runNumber("files", files)
	runNumber("folders", folders)
	if treeRenamed {
		runNumber("renamedFiles", int64(1))
		runConflictItem("renamed", origDest, finalPath, string(ConflictRename), "destination existed; restored to numbered path")
	} else if treeReplace {
		runNumber("replacedFiles", int64(1))
		runConflictItem("replaced", finalPath, "", treeAppliedPolicy, treeReplaceReason)
	}
	treeData := map[string]interface{}{
		"restored":               finalPath,
		"isTree":                 true,
		"entries":                len(entries),
		"files":                  files,
		"folders":                folders,
		"restoredBytes":          tm.TotalSize,
		"containerBytes":         containerSize,
		"suite":                  c.Suite(),
		"formatVersion":          c.FormatVersion(),
		"containerDisposition":   "kept",
		"sourceContainerRemoved": false,
		"artifactsRemaining":     true,
	}
	if o.haveConflict {
		treeData["conflictPolicy"] = string(o.conflict)
	}
	if resumedTreeFiles > 0 {
		runNumber("resumedFiles", resumedTreeFiles)
		treeData["resumed"] = true
	}
	if treeUndoRunID > 0 {
		runNumber("runId", treeUndoRunID)
		treeData["runId"] = treeUndoRunID
		treeData["undoable"] = true
		treeData["storage"] = "recycle-bin"
		runUndo(true, "recycle-bin", treeUndoRunID)
	}
	runSetData(treeData)
	// BEHAVIOUR 6.8: the folder's true name is sealed metadata, so the log
	// records the destination's parent, never the restored folder's name.
	hl.SetResult("restored", parent)
	hl.SetResult("folder", true)
	hl.SetResult("entries", len(entries))

	if o.del {
		return fdsecDeleteContainer(path, src, o, hl, "The restored folder was verified: the manifest and every file against their packed digests.")
	}
	return nil
}

// fdsecBeforeTreeRename is a test seam: called with the destination after the
// last existence check and before the restored folder is moved into place.
// nil in every shipped path, the same kind of seam as fdsecBeforeDisposition.
var fdsecBeforeTreeRename func(finalPath string)

// fdsecResolveTreeCollision is fdsecResolveCollision for a folder: the whole
// restore is decided before anything is written, and there is no overwrite
// answer - replacing an existing folder would mean deleting whatever is in it,
// which no restore should do on a keystroke. Under -y the name gains a
// numeric suffix; interactively the user may take the suffix or cancel.
func fdsecResolveTreeCollision(dstPath string, assumeYes bool) (string, error) {
	if _, err := os.Lstat(dstPath); os.IsNotExist(err) {
		return dstPath, nil
	} else if err != nil {
		return "", err
	}
	if assumeYes {
		suffixed, err := fdsecSuffixedName(dstPath, true)
		if err != nil {
			return "", err
		}
		fmt.Printf("Exists, -y given: restoring to %s instead\n", suffixed)
		return suffixed, nil
	}
	if jsonOutputMode {
		return "", wrapInteractiveRefusal(usagef("%s already exists; pass -y to restore under a suffixed name, or name another destination with to <path>", dstPath))
	}
	if !term.IsTerminal(int(os.Stdin.Fd())) {
		return "", usagef("%s already exists and stdin is not a terminal, so the question cannot be asked; pass -y to restore under a suffixed name, or name the destination with to <path>", dstPath)
	}
	fmt.Printf("\n%s already exists. A folder is never restored into or over an existing one.\n  s = restore under a suffixed name (default), anything else cancels: ", dstPath)
	line, err := readConsoleLine()
	if err != nil {
		return "", fmt.Errorf("collision at %s: %w", dstPath, err)
	}
	switch strings.ToLower(strings.TrimSpace(line)) {
	case "s", "":
		// A folder's name has no extension, so a dot inside it is not split
		// off; the search is bounded and stops on any error (FDSEC-09).
		return fdsecSuffixedName(dstPath, true)
	default:
		return "", fmt.Errorf("cancelled: %s exists", dstPath)
	}
}
