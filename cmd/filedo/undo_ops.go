//go:build windows

package main

import (
	"bytes"
	"context"
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"sort"
	"strconv"
	"strings"
	"sync"
	"sync/atomic"
	"time"

	"filedo/fsx"

	"golang.org/x/term"
)

// Undoable replace, move and delete commands (FILEDO-0299).

type expandedUndoItem struct {
	Path       string
	IsDir      bool
	Size       int64
	Mtime      time.Time
	Mode       uint32
	FileCount  int64
	VolumeRoot string
}

func checkUndoProtectedPath(p string) error {
	if dangerous, reason := classifyWipeTarget(p); dangerous {
		return &jsonRefusalError{
			code:   12,
			reason: reasonProtectedTarget,
			err:    fmt.Errorf("refusing protected target %q: %s", p, reason),
		}
	}
	return nil
}

func canonicalUndoKey(p string) string {
	if resolved, err := resolvedPath(p); err == nil && resolved != "" {
		return strings.ToLower(filepath.Clean(resolved))
	}
	return strings.ToLower(filepath.Clean(p))
}

func countFolderForUndo(root string) (files int64, totalBytes int64, err error) {
	var totalFiles atomic.Int64
	var totalSize atomic.Int64
	workers := workersForPaths(WorkloadMetadataWalk, root)
	werr := walkDirParallel(workers, walkDirTask{dir: root}, nil, os.ReadDir, func(task walkDirTask, entries []os.DirEntry, rerr error) ([]walkDirTask, error) {
		if rerr != nil {
			return nil, rerr
		}
		var (
			subs       []walkDirTask
			localFiles int64
			localBytes int64
		)
		for _, e := range entries {
			p := filepath.Join(task.dir, e.Name())
			info, lerr := os.Lstat(p)
			if lerr != nil {
				return nil, lerr
			}
			if isInspectReparseLink(p, info) {
				// Never descend into junctions or symlinks inside a deleted folder.
				continue
			}
			if info.IsDir() {
				subs = append(subs, walkDirTask{dir: p})
				continue
			}
			localFiles++
			localBytes += info.Size()
		}
		if localFiles > 0 {
			totalFiles.Add(localFiles)
		}
		if localBytes > 0 {
			totalSize.Add(localBytes)
		}
		return subs, nil
	})
	if werr != nil {
		return 0, 0, werr
	}
	return totalFiles.Load(), totalSize.Load(), nil
}

func expandUndoTargets(rawTargets []string) ([]expandedUndoItem, error) {
	if len(rawTargets) == 0 {
		return nil, exitClassf(10, "no target path specified")
	}
	var items []expandedUndoItem
	seen := make(map[string]struct{})

	for _, raw := range rawTargets {
		norm, err := normalizeInspectTarget(raw)
		if err != nil {
			return nil, err
		}
		var matched []string
		if strings.ContainsAny(norm, "*?") {
			globbed, gerr := filepath.Glob(norm)
			if gerr != nil {
				return nil, exitClassf(10, "invalid pattern %q: %v", raw, gerr)
			}
			if len(globbed) == 0 {
				return nil, exitClassf(11, "no files matched pattern %q", raw)
			}
			sort.Strings(globbed)
			matched = globbed
		} else {
			matched = []string{norm}
		}

		for _, m := range matched {
			abs, aerr := filepath.Abs(m)
			if aerr != nil {
				abs = m
			}
			abs = filepath.Clean(abs)
			trimmed := trimTrailingSeparators(abs)

			info, serr := os.Lstat(trimmed)
			if serr != nil {
				return nil, preRunError(fmt.Errorf("target %q is not accessible: %w", raw, serr))
			}
			if isInspectReparseLink(trimmed, info) {
				return nil, &jsonRefusalError{
					code:   12,
					reason: reasonProtectedTarget,
					err:    fmt.Errorf("refusing reparse point %q (junction/symlink/mount point)", trimmed),
				}
			}
			if err := checkUndoProtectedPath(trimmed); err != nil {
				return nil, err
			}

			key := canonicalUndoKey(trimmed)
			if _, dup := seen[key]; dup {
				continue
			}
			seen[key] = struct{}{}

			volRoot, _ := volumeRootForUndoPath(trimmed)
			item := expandedUndoItem{
				Path:       trimmed,
				IsDir:      info.IsDir(),
				Size:       info.Size(),
				Mtime:      info.ModTime(),
				Mode:       uint32(info.Mode().Perm()),
				FileCount:  1,
				VolumeRoot: volRoot,
			}
			if info.IsDir() {
				fc, tb, cerr := countFolderForUndo(trimmed)
				if cerr != nil {
					return nil, preRunError(fmt.Errorf("cannot inspect folder %q: %w", trimmed, cerr))
				}
				item.FileCount = fc
				item.Size = tb
			}
			items = append(items, item)
		}
	}
	return items, nil
}

func checkRecyclePreflight(byVol map[string]int64) (ok bool, reason string, err error) {
	if len(byVol) == 0 {
		return true, "", nil
	}
	vols := make([]string, 0, len(byVol))
	for v := range byVol {
		vols = append(vols, v)
	}
	sort.Strings(vols)

	for _, vol := range vols {
		needBytes := byVol[vol]
		if strings.TrimSpace(vol) == "" {
			return false, "cannot be undone: network folders or unrecognised paths have no Windows Recycle Bin", nil
		}
		vinfo, cerr := undoRecycle.CheckVolume(vol)
		if cerr != nil {
			return false, "", cerr
		}
		if !vinfo.Supported {
			return false, fmt.Sprintf("cannot be undone: %s", vinfo.Reason), nil
		}
		if vinfo.MaxCapacityBytes > 0 && needBytes > vinfo.MaxCapacityBytes {
			return false, fmt.Sprintf("cannot be undone: %s exceeds the Windows Recycle Bin limit of %s on %s",
				formatBytesInt64(needBytes), formatBytesInt64(vinfo.MaxCapacityBytes), vinfo.VolumeRoot), nil
		}
	}
	return true, "", nil
}

func confirmUndoableOp(action, summary string, yesFlag bool) error {
	if yesFlag || os.Getenv("FILEDO_AUTO_CONFIRM") == "1" {
		return nil
	}
	if jsonOutputMode {
		return refuseInteractivePrompt(action+" requires confirmation", "--yes")
	}
	if !term.IsTerminal(int(os.Stdin.Fd())) {
		return confirmDeclinedError(fmt.Sprintf("%s requires confirmation; pass --yes in non-interactive runs", action))
	}
	fmt.Printf("%s\nType yes to continue: ", summary)
	line, err := readConsoleLine()
	if err != nil {
		return confirmDeclinedError(fmt.Sprintf("%s cancelled: %v", action, err))
	}
	ans := strings.TrimSpace(strings.ToLower(line))
	if ans != "yes" && ans != "y" {
		return confirmDeclinedError(fmt.Sprintf("%s cancelled by user", action))
	}
	return nil
}

func fileMatchesExpected(path string, expectedSize int64, expectedMtime time.Time, expectedSha256 string) (bool, error) {
	info, err := os.Lstat(path)
	if err != nil {
		return false, err
	}
	if info.IsDir() || !info.Mode().IsRegular() {
		return false, nil
	}
	if info.Size() != expectedSize {
		return false, nil
	}
	if expectedSha256 != "" {
		got, err := hashFileSHA256(path)
		if err != nil {
			return false, err
		}
		return strings.EqualFold(hex.EncodeToString(got), expectedSha256), nil
	}
	if !expectedMtime.IsZero() && !sameModTime(info.ModTime(), expectedMtime) {
		return false, nil
	}
	return true, nil
}

func formatUndoTime(t time.Time) string {
	if t.IsZero() {
		return ""
	}
	return t.UTC().Format(time.RFC3339Nano)
}

func clearReadOnlyIfNeeded(path string) {
	if info, err := os.Lstat(path); err == nil && !info.IsDir() && info.Mode().Perm()&0o200 == 0 {
		_ = os.Chmod(path, info.Mode().Perm()|0o200)
	}
}

func summarizeTargetList(rawTargets []string) string {
	if len(rawTargets) == 0 {
		return ""
	}
	if len(rawTargets) == 1 {
		return rawTargets[0]
	}
	return fmt.Sprintf("%s (+%d more)", rawTargets[0], len(rawTargets)-1)
}

// ---------------------------------------------------------------------------
// delete command
// ---------------------------------------------------------------------------

func handleDeleteCommand(args []string, hl *HistoryLogger) error {
	yesFlag := false
	permanentFlag := false
	var rawTargets []string
	endOpts := false

	for _, arg := range args {
		if !endOpts && arg == "--" {
			endOpts = true
			continue
		}
		low := strings.ToLower(arg)
		if !endOpts {
			switch low {
			case "--yes", "-y", "--force", "/y":
				yesFlag = true
				continue
			case "--permanent", "--no-undo":
				permanentFlag = true
				continue
			case "nohist", "no_history":
				continue
			}
			if strings.HasPrefix(arg, "-") {
				return exitClassf(10, "unknown option %q for delete (supported: --yes, --permanent, --json)", arg)
			}
		}
		rawTargets = append(rawTargets, arg)
	}

	if len(rawTargets) == 0 {
		return exitClassf(10, "delete requires at least one file, folder or pattern: filedo delete <target>... [--yes]")
	}
	hl.SetCommand("delete", summarizeTargetList(rawTargets), "delete")
	beginRun(runActs, "delete", summarizeTargetList(rawTargets), args)
	if err := validatePlanOutForNonCD("delete"); err != nil {
		return err
	}
	restoreModes, rmErr := applyPendingRunModes("delete")
	if rmErr != nil {
		return rmErr
	}
	defer restoreModes()

	if permanentFlag {
		if aerr := refuseAtomicWithPermanent("delete"); aerr != nil {
			return aerr
		}
	}

	items, err := expandUndoTargets(rawTargets)
	if err != nil {
		return err
	}

	var totalFiles, totalBytes int64
	byVol := make(map[string]int64)
	for _, it := range items {
		totalFiles += it.FileCount
		totalBytes += it.Size
		byVol[it.VolumeRoot] += it.Size
	}

	if gerr := refuseGuardrailPreflight("delete", totalFiles, totalBytes, activeGuardrails()); gerr != nil {
		return gerr
	}

	canUndo := !permanentFlag
	preflightReason := ""
	if canUndo {
		ok, reason, perr := checkRecyclePreflight(byVol)
		if perr != nil {
			return perr
		}
		if !ok {
			canUndo = false
			preflightReason = reason
		}
	}

	if isDryRun() {
		storage := "recycle-bin"
		if !canUndo {
			storage = "none"
		}
		runNumber("plannedItems", int64(len(items)))
		runNumber("plannedFiles", totalFiles)
		runNumber("plannedBytes", totalBytes)
		runNumber("plannedFreeBytes", totalBytes)
		runNumber("deletedFiles", int64(0))
		runNumber("deletedBytes", int64(0))
		runNumber("freedBytes", int64(0))
		data := map[string]interface{}{
			"dryRun":               true,
			"undoFeasible":         canUndo,
			"undoStorage":          storage,
			"requiresConfirmation": !yesFlag,
		}
		if preflightReason != "" {
			data["undoReason"] = preflightReason
		}
		runSetData(data)
		if !canUndo && !permanentFlag {
			runNext(outcomeNext{
				AllowOption: "--permanent",
				Hint:        preflightReason + "; pass --permanent to delete permanently without undo.",
			})
		}
		if planOut := activeDryRun().PlanOut; planOut != "" {
			planItems := make([]OperationPlanItem, 0, len(items))
			for _, it := range items {
				snap, serr := snapshotPathOnDisk(it.Path)
				if serr != nil {
					return serr
				}
				var children []PlanFileSnapshot
				if it.IsDir {
					children, serr = snapshotDirChildren(it.Path)
					if serr != nil {
						return serr
					}
				}
				planItems = append(planItems, OperationPlanItem{
					Action:   "delete",
					Source:   snap,
					Children: children,
				})
			}
			plan := &OperationPlan{
				SchemaVersion: OperationPlanSchemaVersion,
				Operation:     "delete",
				Verb:          "delete",
				Source:        summarizeTargetList(rawTargets),
				Options: map[string]interface{}{
					"permanent": permanentFlag,
				},
				Summary: OperationPlanSummary{
					PlannedFiles:     totalFiles,
					PlannedBytes:     totalBytes,
					PlannedFreeBytes: totalBytes,
				},
				Items: planItems,
			}
			if _, werr := writeOperationPlan(planOut, plan); werr != nil {
				return werr
			}
		}
		fmt.Printf("Dry run (delete): would delete %d item(s), %d file(s) (%s, storage=%s); nothing deleted.\n",
			len(items), totalFiles, formatBytesInt64(totalBytes), storage)
		return nil
	}

	if !canUndo && !permanentFlag {
		return &jsonRefusalError{
			code:        10,
			reason:      reasonCannotUndo,
			allowOption: "--permanent",
			err:         fmt.Errorf("%s; pass --permanent to delete permanently without undo", preflightReason),
		}
	}

	summary := fmt.Sprintf("Delete: %d item(s), %d file(s) (%s)", len(items), totalFiles, formatBytesInt64(totalBytes))
	if canUndo {
		summary += " -> Windows Recycle Bin (undoable)"
	} else {
		summary += " -> PERMANENT DELETE (cannot be undone)"
	}
	if err := confirmUndoableOp("deleting files", summary, yesFlag); err != nil {
		return err
	}

	if isAtomicMode() {
		for _, it := range items {
			var perr error
			if it.IsDir {
				perr = probeAtomicDirLocks(it.Path, true)
			} else {
				perr = probeAtomicFileLock(it.Path, true)
			}
			if perr != nil {
				recordAtomicPreflightFailure(it.Path, perr)
				return perr
			}
		}
	}

	itemPaths := make([]string, len(items))
	for i, it := range items {
		itemPaths[i] = it.Path
	}
	workers := workersForPaths(WorkloadWriteModify, itemPaths...)

	if !canUndo {
		var deletedFiles, deletedBytes int64
		if len(items) == 1 {
			if !runStopRequested() {
				if err := parallelRemoveAll(items[0].Path, workers, runStopRequested); err != nil {
					if !runStopRequested() {
						runItem("failed", items[0].Path, err.Error())
						return err
					}
				} else if !runStopRequested() {
					deletedFiles += items[0].FileCount
					deletedBytes += items[0].Size
					recordReceiptDeleted("deleted", items[0].Path, items[0].Size)
				}
			}
		} else {
			delErrs := make([]error, len(items))
			parallelForEach(workers, items, runStopRequested, func(idx int, it expandedUndoItem) {
				delErrs[idx] = parallelRemoveAll(it.Path, 1, runStopRequested)
			})
			for i, it := range items {
				if delErrs[i] != nil {
					if runStopRequested() {
						break
					}
					runItem("failed", it.Path, delErrs[i].Error())
					return delErrs[i]
				}
				deletedFiles += it.FileCount
				deletedBytes += it.Size
				recordReceiptDeleted("deleted", it.Path, it.Size)
			}
		}
		runNumber("deletedFiles", deletedFiles)
		runNumber("deletedBytes", deletedBytes)
		runNumber("freedBytes", deletedBytes)
		runData("undoable", false)
		runData("storage", "none")
		runData("artifactsRemaining", deletedFiles < totalFiles)
		if deletedFiles > 0 {
			runUndo(false, "none", 0)
		}
		fmt.Printf("Deleted permanently (cannot be undone): %d file(s) (%s)\n", deletedFiles, formatBytesInt64(deletedBytes))
		return nil
	}

	j, err := openUndoJournal(undoRunHeader{
		Operation:    "delete",
		Summary:      summarizeTargetList(rawTargets),
		Undoable:     true,
		Storage:      "recycle-bin",
		PlannedFiles: totalFiles,
		PlannedBytes: totalBytes,
	})
	if err != nil {
		return fmt.Errorf("cannot open undo journal: %w", err)
	}

	var deletedFiles, deletedBytes int64
	var opErr error
	status := "completed"
	waveSize := 1
	if _, ok := undoRecycle.(batchRecycleBackend); ok {
		waveSize = recycleBatchWaveSize
	} else if workers > 1 {
		waveSize = workers * 4
		if waveSize > 32 {
			waveSize = 32
		}
	}

	for start := 0; start < len(items); start += waveSize {
		if runStopRequested() {
			status = "stopped"
			break
		}
		end := start + waveSize
		if end > len(items) {
			end = len(items)
		}
		wave := items[start:end]

		intents := make([]undoJournalLine, len(wave))
		for i, it := range wave {
			opName := undoOpDelete
			if it.IsDir {
				opName = undoOpDeleteDir
			}
			intents[i] = undoJournalLine{
				Seq:        start + i + 1,
				Op:         opName,
				Phase:      undoPhaseIntent,
				Src:        it.Path,
				IsDir:      it.IsDir,
				Size:       it.Size,
				Mtime:      formatUndoTime(it.Mtime),
				Mode:       it.Mode,
				FileCount:  it.FileCount,
				VolumeRoot: it.VolumeRoot,
			}
		}
		if werr := j.recordEntries(intents); werr != nil {
			opErr = werr
			if deletedFiles > 0 {
				status = "partial"
			} else {
				status = "failed"
			}
			break
		}

		recs := make([]recycleRecord, len(wave))
		errs := make([]error, len(wave))
		if br, ok := undoRecycle.(batchRecycleBackend); ok && len(wave) > 1 {
			paths := make([]string, len(wave))
			for i, it := range wave {
				paths[i] = it.Path
			}
			recs, errs = recycleBatchWithLockRetry(nil, br, paths)
		} else {
			parallelForEach(workers, wave, runStopRequested, func(i int, it expandedUndoItem) {
				recs[i], errs[i] = recycleWithLockRetry(nil, it.Path)
			})
		}

		completions := make([]undoJournalLine, 0, len(wave))
		var waveJournalErr error
		for i, it := range wave {
			seq := start + i + 1
			opName := intents[i].Op
			if errs[i] != nil {
				completions = append(completions, undoJournalLine{Seq: seq, Op: opName, Phase: undoPhaseAborted})
				if opErr == nil {
					runItem("failed", it.Path, errs[i].Error())
					opErr = errs[i]
				}
				continue
			}
			if recs[i].DataPath == "" {
				completions = append(completions, undoJournalLine{Seq: seq, Op: opName, Phase: undoPhaseAborted})
				continue
			}
			completions = append(completions, undoJournalLine{
				Seq:         seq,
				Op:          opName,
				Phase:       undoPhaseDone,
				VolumeRoot:  recs[i].VolumeRoot,
				RecycleInfo: recs[i].InfoPath,
				RecycleData: recs[i].DataPath,
			})
			deletedFiles += it.FileCount
			deletedBytes += it.Size
			recordReceiptDeleted("deleted", it.Path, it.Size)
		}
		if werr := j.recordEntries(completions); werr != nil {
			waveJournalErr = werr
			if opErr == nil {
				opErr = werr
			}
		}
		if opErr != nil || waveJournalErr != nil {
			if deletedFiles > 0 {
				status = "partial"
			} else {
				status = "failed"
			}
			break
		}
		if runStopRequested() {
			status = "stopped"
			break
		}
	}

	_ = j.closeFinish(status, deletedFiles, deletedBytes, deletedBytes)
	if isAtomicMode() && (opErr != nil || status == "stopped") {
		if deletedFiles > 0 {
			report := performAtomicRollback(j.runID)
			recordAtomicRollbackOutcome(report, j.runID, "recycle-bin")
			runNumber("runId", j.runID)
			runData("runId", j.runID)
			if report.RollbackClean {
				clearRunReceiptItems()
				runNumber("deletedFiles", int64(0))
				runNumber("deletedBytes", int64(0))
				runData("undoable", false)
				runData("storage", "none")
			} else {
				runNumber("deletedFiles", deletedFiles)
				runNumber("deletedBytes", deletedBytes)
				runData("undoable", true)
				runData("storage", "recycle-bin")
			}
		} else {
			runNumber("runId", j.runID)
			runNumber("deletedFiles", int64(0))
			runNumber("deletedBytes", int64(0))
			runData("runId", j.runID)
			runData("undoable", false)
			runData("storage", "none")
			recordAtomicRollbackOutcome(atomicRollbackReport{Enabled: true, RolledBack: false, RollbackClean: true}, 0, "none")
		}
		return opErr
	}
	runNumber("runId", j.runID)
	runNumber("deletedFiles", deletedFiles)
	runNumber("deletedBytes", deletedBytes)
	runData("runId", j.runID)
	runData("undoable", true)
	runData("storage", "recycle-bin")
	runData("artifactsRemaining", opErr != nil || status == "stopped" || status == "partial")
	if deletedFiles > 0 {
		runUndo(true, "recycle-bin", j.runID)
	}
	if opErr == nil && status == "completed" {
		recordAtomicSuccess()
	}

	if deletedFiles > 0 {
		fmt.Printf("run %d: %d file(s) deleted (%s), can be undone while they are in the Recycle Bin\n",
			j.runID, deletedFiles, formatBytesInt64(deletedBytes))
	}
	if opErr != nil {
		return opErr
	}
	return nil
}

// ---------------------------------------------------------------------------
// move command
// ---------------------------------------------------------------------------

type plannedMoveItem struct {
	src            expandedUndoItem
	dst            string
	origDst        string
	sameVolume     bool
	dstExists      bool
	dstIsDir       bool
	dstSize        int64
	dstMtime       time.Time
	dstMode        uint32
	dstVolRoot     string
	renamed        bool
	alreadyCopied  bool
	conflictPolicy string
}

func sameVolumePath(a, b string) bool {
	va, ea := volumeRootForUndoPath(a)
	vb, eb := volumeRootForUndoPath(b)
	if ea != nil || eb != nil || va == "" || vb == "" {
		return false
	}
	return strings.EqualFold(filepath.Clean(va), filepath.Clean(vb))
}

func copyFileVerifiedWithHash(src, dst string, info os.FileInfo) (shaHex string, err error) {
	in, err := openFileWithLockRetry(nil, src)
	if err != nil {
		return "", err
	}
	defer in.Close()

	if err := os.MkdirAll(filepath.Dir(dst), 0o755); err != nil {
		return "", err
	}
	out, err := fsx.CreatePartial(dst)
	if err != nil {
		return "", err
	}
	defer out.Abort()

	h := sha256.New()
	buf := make([]byte, 1<<20)
	var written int64
	for {
		if runStopRequested() {
			return "", errRunStopped
		}
		n, rerr := in.Read(buf)
		if n > 0 {
			nw, werr := out.Write(buf[:n])
			if werr != nil {
				return "", werr
			}
			if nw != n {
				return "", io.ErrShortWrite
			}
			_, _ = h.Write(buf[:n])
			written += int64(nw)
		}
		if rerr == io.EOF {
			break
		}
		if rerr != nil {
			return "", rerr
		}
	}
	if written != info.Size() {
		return "", fmt.Errorf("short copy for %q: wrote %d of %d bytes", dst, written, info.Size())
	}
	if err := commitPartialWithLockRetry(nil, out, dst, info.ModTime(), false, nil); err != nil {
		return "", err
	}
	if info.Mode().Perm()&0o200 == 0 {
		_ = os.Chmod(dst, info.Mode().Perm())
	}
	return hex.EncodeToString(h.Sum(nil)), nil
}

var moveStageBufPool = sync.Pool{
	New: func() any { return make([]byte, 512*1024) },
}

// copyFileStageVerified writes <dst>.filedo-partial, verifies written byte count
// and returns the open PartialFile ready to Commit after setting aside the old target.
func copyFileStageVerified(src, dst string, info os.FileInfo) (*fsx.PartialFile, string, error) {
	if isTurboMode() || isBackgroundMode() {
		buf := make([]byte, scaledBufferSize(512<<10, 4<<20, 128<<10))
		return copyFileStageVerifiedWithBuf(src, dst, info, buf)
	}
	buf := moveStageBufPool.Get().([]byte)
	defer moveStageBufPool.Put(buf)
	return copyFileStageVerifiedWithBuf(src, dst, info, buf)
}

func copyFileStageVerifiedWithBuf(src, dst string, info os.FileInfo, buf []byte) (*fsx.PartialFile, string, error) {
	in, err := openFileWithLockRetry(nil, src)
	if err != nil {
		return nil, "", err
	}
	defer in.Close()

	if err := os.MkdirAll(filepath.Dir(dst), 0o755); err != nil {
		return nil, "", err
	}
	partial, err := fsx.CreatePartial(dst)
	if err != nil {
		return nil, "", err
	}

	h := sha256.New()
	var written int64
	for {
		if runStopRequested() {
			partial.Abort()
			return nil, "", errRunStopped
		}
		n, rerr := in.Read(buf)
		if n > 0 {
			nw, werr := partial.Write(buf[:n])
			if werr != nil {
				partial.Abort()
				return nil, "", werr
			}
			if nw != n {
				partial.Abort()
				return nil, "", io.ErrShortWrite
			}
			_, _ = h.Write(buf[:n])
			written += int64(nw)
		}
		if rerr == io.EOF {
			break
		}
		if rerr != nil {
			partial.Abort()
			return nil, "", rerr
		}
	}
	if written != info.Size() {
		partial.Abort()
		return nil, "", fmt.Errorf("short stage write for %q: wrote %d of %d bytes", dst, written, info.Size())
	}
	shaHex := hex.EncodeToString(h.Sum(nil))
	if isVerifiedMode() {
		if err := partial.SyncAndClose(info.ModTime()); err != nil {
			partial.Abort()
			return nil, "", err
		}
		if err := verifyWrittenFileHex(context.Background(), partial.PartialPath(), shaHex, info.Size()); err != nil {
			partial.Abort()
			return nil, "", err
		}
	}
	return partial, shaHex, nil
}

// copyFileStageResumable stages a cross-volume move using copy_resume's
// byte-range checkpointing when the source meets the resume threshold or
// --resume was requested. On stop or transient error when keepOnStop is true,
// confirmed partial progress is preserved on disk for a subsequent `move --resume`.
func copyFileStageResumable(src, dst string, info os.FileInfo, resume, reset, keepOnStop bool) (*fsx.PartialFile, string, bool, bool, error) {
	if reset {
		cleanupCompletedCopyResume(src, dst)
	}
	useCheckpoint := info.Size() >= resumeMinBytesThreshold() || resume
	if !useCheckpoint {
		partial, shaHex, err := copyFileStageVerified(src, dst, info)
		return partial, shaHex, false, false, err
	}

	var plan copyResumePlan
	if resume {
		plan = prepareCopyResume(src, info, dst)
	} else {
		cleanupCompletedCopyResume(src, dst)
		statePath, canonSrc, canonDst, _ := copyResumeStatePath(src, dst)
		fresh := copyResumeState{
			Schema:            copyResumeSchema,
			Version:           copyResumeVersion,
			SourcePath:        canonSrc,
			TargetPath:        canonDst,
			PartialPath:       dst + partialSuffix,
			SourceSize:        info.Size(),
			SourceModUnixNano: info.ModTime().UnixNano(),
		}
		if fid, ferr := fsx.FileIDOf(src); ferr == nil {
			fresh.SourceVolSerial = fid.VolSerial
			fresh.SourceFileIndex = fid.FileIndex
			fresh.HasSourceID = true
		}
		plan = copyResumePlan{statePath: statePath, state: fresh}
	}

	in, err := openFileWithLockRetry(nil, src)
	if err != nil {
		return nil, "", false, false, err
	}
	defer in.Close()

	if err := os.MkdirAll(filepath.Dir(dst), 0o755); err != nil {
		return nil, "", false, false, err
	}

	var out *fsx.PartialFile
	if plan.resumed {
		var serr, oerr error
		if _, serr = in.Seek(plan.state.ConfirmedBytes, io.SeekStart); serr == nil {
			out, oerr = openPartialForResume(dst, plan.state.ConfirmedBytes)
		}
		if serr != nil || oerr != nil {
			removePartialIfOurs(dst + partialSuffix)
			removeCopyResumeState(plan.statePath)
			_, _ = in.Seek(0, io.SeekStart)
			plan.resumed = false
			plan.state.ConfirmedBytes = 0
			plan.state.HeadSampleLen = 0
			plan.state.HeadSHA256 = ""
			plan.state.TailOffset = 0
			plan.state.TailLen = 0
			plan.state.TailSHA256 = ""
		} else {
			pct := 0.0
			if info.Size() > 0 {
				pct = float64(plan.state.ConfirmedBytes) / float64(info.Size()) * 100
			}
			msg := fmt.Sprintf("Resuming move from %.1f%% (%s / %s)", pct, formatFileSize(plan.state.ConfirmedBytes), formatFileSize(info.Size()))
			fmt.Printf("%s: %s\n", msg, dst)
			EmitNoteEvent(msg)
		}
	}
	if !plan.resumed {
		out, err = fsx.CreatePartial(dst)
		if err != nil {
			return nil, "", false, false, err
		}
	}

	rw := newResumableWriter(out.File, plan.state, plan.statePath, resumeCheckpointBytesThreshold())
	bufSize := 512 * 1024
	if isTurboMode() || isBackgroundMode() {
		bufSize = scaledBufferSize(512<<10, 4<<20, 128<<10)
	}
	if int64(bufSize) > rw.checkpointBytes {
		bufSize = int(rw.checkpointBytes)
	}
	if bufSize < minCopyBuffer {
		bufSize = minCopyBuffer
	}
	buf := make([]byte, bufSize)

	h := sha256.New()
	stopFn := guardBudgetStop()
	var copyErr error
	for {
		if stopFn() {
			copyErr = errRunStopped
			break
		}
		n, rerr := in.Read(buf)
		if n > 0 {
			nw, werr := rw.Write(buf[:n])
			if nw > 0 && !plan.resumed {
				_, _ = h.Write(buf[:nw])
			}
			if werr != nil {
				copyErr = werr
				break
			}
			if nw != n {
				copyErr = io.ErrShortWrite
				break
			}
		}
		if rerr == io.EOF {
			break
		}
		if rerr != nil {
			copyErr = rerr
			break
		}
	}
	if copyErr != nil {
		if isStopError(copyErr) {
			_ = rw.FlushFinal()
		}
		confirmed := rw.ConfirmedBytes()
		if keepOnStop && !isAtomicMode() && confirmed > 0 {
			if rw.WrittenTotal() > confirmed {
				_ = out.File.Truncate(confirmed)
			}
			_ = out.File.Sync()
			_ = out.File.Close()
			reportResumeInterruption(copyErr, dst, confirmed, info.Size(), true)
			return nil, "", plan.resumed, true, copyErr
		}
		out.Abort()
		removeCopyResumeState(plan.statePath)
		reportResumeInterruption(copyErr, dst, 0, info.Size(), false)
		return nil, "", plan.resumed, false, copyErr
	}

	if st, serr := in.Stat(); serr == nil && (st.Size() != info.Size() || !st.ModTime().Equal(info.ModTime())) {
		out.Abort()
		removeCopyResumeState(plan.statePath)
		return nil, "", plan.resumed, false, fmt.Errorf("source file changed during cross-volume move; discarded partial data: %s", src)
	}
	if rw.WrittenTotal() != info.Size() {
		out.Abort()
		removeCopyResumeState(plan.statePath)
		return nil, "", plan.resumed, false, fmt.Errorf("short stage write for %q: wrote %d of %d bytes", dst, rw.WrittenTotal(), info.Size())
	}

	var shaHex string
	if plan.resumed || isVerifiedMode() {
		if err := out.SyncAndClose(info.ModTime()); err != nil {
			out.Abort()
			removeCopyResumeState(plan.statePath)
			return nil, "", plan.resumed, false, err
		}
		sum, _, herr := hashFileBufferedSHA256(context.Background(), out.PartialPath())
		if herr != nil {
			out.Abort()
			removeCopyResumeState(plan.statePath)
			return nil, "", plan.resumed, false, herr
		}
		shaHex = hex.EncodeToString(sum[:])
	} else {
		shaHex = hex.EncodeToString(h.Sum(nil))
	}
	return out, shaHex, plan.resumed, false, nil
}

func handleMoveCommand(args []string, hl *HistoryLogger) error {
	yesFlag := false
	policy := ConflictDefault
	permanentFlag := false
	resumeMode := isResumeMode()
	resetMode := isResetMode()
	var pos []string
	endOpts := false

	for i := 0; i < len(args); i++ {
		arg := args[i]
		if !endOpts && arg == "--" {
			endOpts = true
			continue
		}
		low := strings.ToLower(arg)
		if !endOpts {
			if isFlag, _, _ := isConflictFlagToken(arg); isFlag {
				p, perr := consumeConflictFlag(args, &i)
				if perr != nil {
					return perr
				}
				merged, merr := mergeConflictPolicy(policy, p, arg)
				if merr != nil {
					return merr
				}
				policy = merged
				continue
			}
			switch low {
			case "--yes", "-y", "--force", "/y":
				yesFlag = true
				continue
			case "--resume", "-resume":
				resumeMode = true
				continue
			case "--reset", "-reset":
				resetMode = true
				continue
			case "--replace", "replace":
				merged, merr := mergeConflictPolicy(policy, ConflictReplace, arg)
				if merr != nil {
					return merr
				}
				policy = merged
				continue
			case "--rename":
				merged, merr := mergeConflictPolicy(policy, ConflictRename, arg)
				if merr != nil {
					return merr
				}
				policy = merged
				continue
			case "--permanent", "--no-undo":
				permanentFlag = true
				continue
			case "nohist", "no_history":
				continue
			}
			if strings.HasPrefix(arg, "-") {
				return exitClassf(10, "unknown option %q for move (supported: --on-conflict <%s>, --replace, --rename, --resume, --reset, --yes, --permanent, --json)", arg, conflictPoliciesHelp)
			}
		}
		pos = append(pos, arg)
	}
	if resumeMode || resetMode {
		sweepExpiredCopyResumeStates()
	}
	replaceFlag := policy == ConflictReplace

	if len(pos) < 2 {
		return exitClassf(10, "move requires source(s) and destination: filedo move <src>... [to] <dst> [--replace] [--yes]")
	}

	var rawSources []string
	rawDst := pos[len(pos)-1]
	if len(pos) >= 3 && strings.EqualFold(pos[len(pos)-2], "to") {
		rawSources = pos[:len(pos)-2]
	} else {
		rawSources = pos[:len(pos)-1]
	}
	if len(rawSources) == 0 {
		return exitClassf(10, "move requires at least one source path")
	}

	dstNorm, err := normalizeInspectTarget(rawDst)
	if err != nil {
		return err
	}
	if err := checkUndoProtectedPath(dstNorm); err != nil {
		return err
	}

	hl.SetCommand("move", summarizeTargetList(rawSources), "move")
	beginRun(runActs, "move", summarizeTargetList(rawSources), args)
	if err := validatePlanOutForNonCD("move"); err != nil {
		return err
	}
	restoreModes, rmErr := applyPendingRunModes("move")
	if rmErr != nil {
		return rmErr
	}
	defer restoreModes()

	if permanentFlag {
		if aerr := refuseAtomicWithPermanent("move"); aerr != nil {
			return aerr
		}
	}

	srcItems, err := expandUndoTargets(rawSources)
	if err != nil {
		return err
	}
	if scope := activeGuardrails().scope(); scope.MaxFiles > 0 || scope.MaxBytes > 0 {
		var moveFiles, moveBytes int64
		for _, it := range srcItems {
			moveFiles += it.FileCount
			moveBytes += it.Size
		}
		if gerr := refuseGuardrailPreflight("move", moveFiles, moveBytes, scope); gerr != nil {
			return gerr
		}
	}

	dstTrailingSep := strings.HasSuffix(rawDst, `\`) || strings.HasSuffix(rawDst, "/")
	dstInfo, dstStatErr := os.Lstat(trimTrailingSeparators(dstNorm))
	dstIsExistingDir := dstStatErr == nil && dstInfo.IsDir()
	if dstStatErr == nil && isInspectReparseLink(trimTrailingSeparators(dstNorm), dstInfo) {
		return &jsonRefusalError{
			code:   12,
			reason: reasonProtectedTarget,
			err:    fmt.Errorf("refusing destination reparse point %q", dstNorm),
		}
	}
	multiIntoDir := len(srcItems) > 1 || dstIsExistingDir || dstTrailingSep
	if multiIntoDir && dstStatErr == nil && !dstInfo.IsDir() {
		return exitClassf(10, "move destination %q is an existing file, expected a folder", dstNorm)
	}

	type pendingMoveSpec struct {
		src     expandedUndoItem
		dst     string
		sameVol bool
	}
	var rawPlans []pendingMoveSpec
	var crossDirCleanup []string

	for _, it := range srcItems {
		targetBase := dstNorm
		if multiIntoDir {
			targetBase = filepath.Join(dstNorm, filepath.Base(it.Path))
		}
		if same, serr := sameFilePaths(it.Path, targetBase); serr == nil && same {
			return exitClassf(10, "move: source %q and destination %q are the same path", it.Path, targetBase)
		}
		if it.IsDir {
			if ov, oerr := pathsOverlap(it.Path, targetBase); oerr == nil && ov {
				return overlapError("move", it.Path, targetBase)
			}
		}
		if err := checkUndoProtectedPath(targetBase); err != nil {
			return err
		}

		if it.IsDir && !sameVolumePath(it.Path, targetBase) {
			// Split cross-volume directory move into per-file plans for atomic rollback and conflict checks.
			type walkedCrossFile struct {
				rel  string
				path string
				info os.FileInfo
			}
			var (
				walkMu      sync.Mutex
				walkedFiles []walkedCrossFile
			)
			walkWorkers := workersForPaths(WorkloadMetadataWalk, it.Path)
			err := walkDirParallel(walkWorkers, walkDirTask{dir: it.Path, rel: ""}, runStopRequested, os.ReadDir, func(task walkDirTask, des []os.DirEntry, rerr error) ([]walkDirTask, error) {
				if rerr != nil {
					return nil, rerr
				}
				var (
					subs       []walkDirTask
					localFiles []walkedCrossFile
				)
				for _, de := range des {
					if runStopRequested() {
						return nil, errRunStopped
					}
					name := de.Name()
					p := filepath.Join(task.dir, name)
					info, lerr := os.Lstat(p)
					if lerr != nil {
						return nil, lerr
					}
					if isInspectReparseLink(p, info) {
						return nil, exitClassf(10, "move across drives refuses reparse point %q", p)
					}
					itemRel := name
					if task.rel != "" {
						itemRel = filepath.Join(task.rel, name)
					}
					if info.IsDir() {
						subs = append(subs, walkDirTask{dir: p, rel: itemRel})
						continue
					}
					localFiles = append(localFiles, walkedCrossFile{rel: itemRel, path: p, info: info})
				}
				if len(localFiles) > 0 {
					walkMu.Lock()
					walkedFiles = append(walkedFiles, localFiles...)
					walkMu.Unlock()
				}
				return subs, nil
			})
			if err != nil {
				return err
			}
			sort.Slice(walkedFiles, func(i, j int) bool {
				return walkedFiles[i].rel < walkedFiles[j].rel
			})
			for _, wf := range walkedFiles {
				childDst := filepath.Join(targetBase, wf.rel)
				rawPlans = append(rawPlans, pendingMoveSpec{
					src: expandedUndoItem{
						Path:       wf.path,
						IsDir:      false,
						Size:       wf.info.Size(),
						Mtime:      wf.info.ModTime(),
						Mode:       uint32(wf.info.Mode().Perm()),
						FileCount:  1,
						VolumeRoot: it.VolumeRoot,
					},
					dst:     childDst,
					sameVol: false,
				})
			}
			crossDirCleanup = append(crossDirCleanup, it.Path)
			continue
		}

		rawPlans = append(rawPlans, pendingMoveSpec{
			src:     it,
			dst:     targetBase,
			sameVol: sameVolumePath(it.Path, targetBase),
		})
	}

	plans := make([]plannedMoveItem, len(rawPlans))
	if len(rawPlans) > 0 {
		metaWorkers := workersForPaths(WorkloadMetadataWalk, dstNorm)
		parallelForEach(metaWorkers, rawPlans, runStopRequested, func(idx int, spec pendingMoveSpec) {
			plans[idx] = buildPlannedMoveItem(spec.src, spec.dst, spec.sameVol)
		})
		if runStopRequested() {
			return errRunStopped
		}
	}

	if len(plans) == 0 && len(crossDirCleanup) == 0 {
		return exitClassf(11, "no files to move")
	}

	if isDryRun() {
		var conflicts, keptFiles, skippedOlder, skippedTie, plannedRename, plannedReplace int64
		var actionable []plannedMoveItem
		var dryFiles, dryBytes int64
		dryRB := make(map[string]int64)
		dryCross, dryReplace := false, false
		reserved := make(map[string]bool)
		for _, pl := range plans {
			dstKey := strings.ToLower(filepath.Clean(pl.dst))
			collides := pl.dstExists || reserved[dstKey]
			if collides {
				switch policy {
				case ConflictDefault:
					if pl.src.IsDir {
						return exitClassf(10, "cannot replace existing %q with folder %q", pl.dst, pl.src.Path)
					}
					conflicts++
					runItem("conflict", pl.dst, "destination already exists (pass --replace to overwrite)")
					continue
				case ConflictFail:
					conflicts++
					runConflictItem("conflict", pl.dst, "", string(ConflictFail), "destination already exists")
					continue
				case ConflictKeep:
					keptFiles++
					runConflictItem("kept", pl.dst, "", string(ConflictKeep), "destination already exists; preserved existing destination")
					continue
				case ConflictRename:
					cand, rerr := conflictRenamePath(pl.dst, pl.src.IsDir, reserved)
					if rerr != nil {
						return rerr
					}
					pl.origDst = pl.dst
					pl.dst = cand
					pl.dstExists = false
					pl.renamed = true
					pl.conflictPolicy = string(ConflictRename)
					plannedRename++
					runConflictItem("renamed", pl.origDst, pl.dst, string(ConflictRename), "would move to numbered path")
				case ConflictNewer:
					if !pl.dstExists {
						skippedTie++
						runConflictItem("skipped", pl.dst, "", string(ConflictNewer), "skipped-tie")
						continue
					}
					switch newerCompare(pl.src.Mtime, pl.dstMtime) {
					case newerSrcOlder:
						skippedOlder++
						runConflictItem("skipped", pl.dst, "", string(ConflictNewer), "skipped-older")
						continue
					case newerTie:
						skippedTie++
						runConflictItem("skipped", pl.dst, "", string(ConflictNewer), "skipped-tie")
						continue
					}
					if pl.src.IsDir || pl.dstIsDir {
						return exitClassf(10, "cannot replace existing %q with folder %q", pl.dst, pl.src.Path)
					}
					pl.conflictPolicy = string(ConflictNewer)
					dryReplace = true
					plannedReplace++
					dryRB[pl.dstVolRoot] += pl.dstSize
					runConflictItem("replaced", pl.dst, "", string(ConflictNewer), "would replace older destination")
				default: // ConflictReplace
					if pl.src.IsDir || pl.dstIsDir {
						return exitClassf(10, "cannot replace existing %q with folder %q", pl.dst, pl.src.Path)
					}
					pl.conflictPolicy = string(ConflictReplace)
					dryReplace = true
					plannedReplace++
					if pl.dstExists {
						dryRB[pl.dstVolRoot] += pl.dstSize
					}
					runConflictItem("replaced", pl.dst, "", string(ConflictReplace), "would replace existing destination")
				}
			} else {
				reserved[dstKey] = true
			}
			if !pl.sameVolume {
				dryCross = true
				dryRB[pl.src.VolumeRoot] += pl.src.Size
			}
			dryFiles += pl.src.FileCount
			dryBytes += pl.src.Size
			actionable = append(actionable, pl)
		}
		canUndo := !permanentFlag
		undoReason := ""
		if len(dryRB) > 0 && canUndo {
			ok, reason, perr := checkRecyclePreflight(dryRB)
			if perr != nil {
				return perr
			}
			if !ok {
				canUndo = false
				undoReason = reason
			}
		}
		storage := "in-place"
		if dryCross || dryReplace {
			if canUndo {
				storage = "recycle-bin"
			} else {
				storage = "none"
			}
		}
		runNumber("plannedFiles", dryFiles)
		runNumber("plannedBytes", dryBytes)
		runNumber("plannedTransferBytes", dryBytes)
		runNumber("conflicts", conflicts)
		if plannedReplace > 0 {
			runNumber("plannedReplaceFiles", plannedReplace)
		}
		if plannedRename > 0 {
			runNumber("plannedRenameFiles", plannedRename)
		}
		if keptFiles > 0 {
			runNumber("keptFiles", keptFiles)
		}
		if skippedOlder > 0 {
			runNumber("skippedOlderFiles", skippedOlder)
		}
		if skippedTie > 0 {
			runNumber("skippedTieFiles", skippedTie)
		}
		runNumber("movedFiles", int64(0))
		runNumber("movedBytes", int64(0))
		data := map[string]interface{}{
			"dryRun":               true,
			"destination":          dstNorm,
			"replace":              replaceFlag,
			"conflicts":            conflicts,
			"undoFeasible":         storage != "none",
			"undoStorage":          storage,
			"requiresConfirmation": !yesFlag,
		}
		if policy != ConflictDefault {
			data["conflictPolicy"] = string(policy)
		}
		if undoReason != "" {
			data["undoReason"] = undoReason
		}
		runSetData(data)
		if planOut := activeDryRun().PlanOut; planOut != "" {
			planItems := make([]OperationPlanItem, 0, len(actionable))
			for _, pl := range actionable {
				srcSnap, sErr := snapshotPathOnDisk(pl.src.Path)
				if sErr != nil {
					return sErr
				}
				dstSnap, dErr := snapshotPathOnDisk(pl.dst)
				if dErr != nil {
					return dErr
				}
				var children []PlanFileSnapshot
				if pl.src.IsDir {
					children, sErr = snapshotDirChildren(pl.src.Path)
					if sErr != nil {
						return sErr
					}
				}
				planItems = append(planItems, OperationPlanItem{
					Action:      "move",
					Source:      srcSnap,
					Destination: &dstSnap,
					Children:    children,
					SameVolume:  pl.sameVolume,
					Replace:     pl.dstExists,
				})
			}
			optsMap := map[string]interface{}{
				"replace":   replaceFlag,
				"permanent": permanentFlag,
			}
			if policy != ConflictDefault {
				optsMap["onConflict"] = string(policy)
			}
			plan := &OperationPlan{
				SchemaVersion: OperationPlanSchemaVersion,
				Operation:     "move",
				Verb:          "move",
				Source:        summarizeTargetList(rawSources),
				Destination:   dstNorm,
				Options:       optsMap,
				Summary: OperationPlanSummary{
					PlannedFiles:         dryFiles,
					PlannedBytes:         dryBytes,
					PlannedTransferBytes: dryBytes,
					Conflicts:            conflicts,
				},
				Items: planItems,
			}
			if _, werr := writeOperationPlan(planOut, plan); werr != nil {
				return werr
			}
		}
		fmt.Printf("Dry run (move): would move %d file(s) (%s) -> %s, conflicts %d (storage=%s); nothing moved.\n",
			dryFiles, formatBytesInt64(dryBytes), dstNorm, conflicts, storage)
		return nil
	}

	rbByVol := make(map[string]int64)
	var totalFiles, totalBytes int64
	var anyCross, anyReplace bool
	var keptFiles, skippedOlder, skippedTie int64
	reserved := make(map[string]bool)
	actionable := make([]plannedMoveItem, 0, len(plans))
	for _, pl := range plans {
		dstKey := strings.ToLower(filepath.Clean(pl.dst))
		collides := pl.dstExists || reserved[dstKey]
		if collides {
			if !pl.sameVolume && policy == ConflictDefault && resumeMode && !pl.src.IsDir && !pl.dstIsDir && pl.dstExists && pl.dstSize == pl.src.Size {
				hSrc, e1 := hashFileSHA256(pl.src.Path)
				hDst, e2 := hashFileSHA256(pl.dst)
				if e1 == nil && e2 == nil && bytes.Equal(hSrc, hDst) {
					pl.alreadyCopied = true
					pl.dstExists = false
					reserved[dstKey] = true
					goto addActionableMove
				}
			}
			switch policy {
			case ConflictDefault:
				return exitClassf(10, "destination %q already exists; pass --replace to replace existing targets", pl.dst)
			case ConflictFail:
				runConflictItem("conflict", pl.dst, "", string(ConflictFail), "destination already exists")
				runData("conflictPolicy", string(policy))
				return conflictError(pl.dst, "")
			case ConflictKeep:
				keptFiles++
				runConflictItem("kept", pl.dst, "", string(ConflictKeep), "destination already exists; preserved existing destination")
				continue
			case ConflictRename:
				cand, rerr := conflictRenamePath(pl.dst, pl.src.IsDir, reserved)
				if rerr != nil {
					return rerr
				}
				pl.origDst = pl.dst
				pl.dst = cand
				pl.dstExists = false
				pl.renamed = true
				pl.conflictPolicy = string(ConflictRename)
			case ConflictNewer:
				if !pl.dstExists {
					skippedTie++
					runConflictItem("skipped", pl.dst, "", string(ConflictNewer), "skipped-tie")
					continue
				}
				switch newerCompare(pl.src.Mtime, pl.dstMtime) {
				case newerSrcOlder:
					skippedOlder++
					runConflictItem("skipped", pl.dst, "", string(ConflictNewer), "skipped-older")
					continue
				case newerTie:
					skippedTie++
					runConflictItem("skipped", pl.dst, "", string(ConflictNewer), "skipped-tie")
					continue
				}
				if pl.src.IsDir || pl.dstIsDir {
					return exitClassf(10, "cannot replace existing %q with folder %q", pl.dst, pl.src.Path)
				}
				pl.conflictPolicy = string(ConflictNewer)
				anyReplace = true
				rbByVol[pl.dstVolRoot] += pl.dstSize
			default: // ConflictReplace
				if pl.src.IsDir || pl.dstIsDir {
					return exitClassf(10, "cannot replace existing %q with folder %q", pl.dst, pl.src.Path)
				}
				pl.conflictPolicy = string(ConflictReplace)
				anyReplace = true
				if pl.dstExists {
					rbByVol[pl.dstVolRoot] += pl.dstSize
				} else {
					pl.dstExists = true
					pl.dstVolRoot, _ = volumeRootForUndoPath(pl.dst)
				}
			}
		} else {
			reserved[dstKey] = true
		}
	addActionableMove:
		totalFiles += pl.src.FileCount
		totalBytes += pl.src.Size
		if !pl.sameVolume {
			anyCross = true
			rbByVol[pl.src.VolumeRoot] += pl.src.Size
		}
		actionable = append(actionable, pl)
	}
	plans = actionable

	if len(plans) == 0 {
		runNumber("movedFiles", int64(0))
		runNumber("movedBytes", int64(0))
		if keptFiles > 0 {
			runNumber("keptFiles", keptFiles)
		}
		if skippedOlder > 0 {
			runNumber("skippedOlderFiles", skippedOlder)
		}
		if skippedTie > 0 {
			runNumber("skippedTieFiles", skippedTie)
		}
		if policy != ConflictDefault {
			runData("conflictPolicy", string(policy))
		}
		runData("destination", dstNorm)
		runData("undoable", false)
		runData("storage", "none")
		recordAtomicSuccess()
		fmt.Printf("Nothing moved (%d kept, %d older skipped, %d equal-mtime tie skipped).\n",
			keptFiles, skippedOlder, skippedTie)
		return nil
	}

	canUndo := !permanentFlag
	if len(rbByVol) > 0 && canUndo {
		ok, reason, perr := checkRecyclePreflight(rbByVol)
		if perr != nil {
			return perr
		}
		if !ok {
			if !permanentFlag {
				return &jsonRefusalError{
					code:        10,
					reason:      reasonCannotUndo,
					allowOption: "--permanent",
					err:         fmt.Errorf("%s; pass --permanent to move without Recycle Bin protection", reason),
				}
			}
			canUndo = false
		}
	}

	storage := "in-place"
	if !canUndo {
		storage = "none"
	} else if anyCross || anyReplace {
		storage = "recycle-bin"
	}

	summary := fmt.Sprintf("Move: %d file(s) (%s) -> %s", totalFiles, formatBytesInt64(totalBytes), dstNorm)
	if storage == "none" {
		summary += " (permanent, cannot be undone)"
	} else {
		summary += " (undoable)"
	}
	if err := confirmUndoableOp("moving files", summary, yesFlag); err != nil {
		return err
	}

	if isAtomicMode() {
		destSpace := make(map[string]int64)
		for _, pl := range plans {
			var perr error
			if pl.src.IsDir {
				perr = probeAtomicDirLocks(pl.src.Path, true)
			} else {
				perr = probeAtomicFileLock(pl.src.Path, true)
			}
			if perr != nil {
				recordAtomicPreflightFailure(pl.src.Path, perr)
				return perr
			}
			if pl.dstExists {
				if perr := probeAtomicFileLock(pl.dst, true); perr != nil {
					recordAtomicPreflightFailure(pl.dst, perr)
					return perr
				}
			}
			if !pl.sameVolume {
				destSpace[filepath.Dir(pl.dst)] += pl.src.Size
			}
		}
		if serr := checkAtomicDestSpace(destSpace); serr != nil {
			recordAtomicPreflightFailure(dstNorm, serr)
			return serr
		}
	}

	undoableRun := storage != "none"
	var j *undoJournalWriter
	if undoableRun {
		var jerr error
		j, jerr = openUndoJournal(undoRunHeader{
			Operation:    "move",
			Summary:      fmt.Sprintf("%s -> %s", summarizeTargetList(rawSources), dstNorm),
			Undoable:     true,
			Storage:      storage,
			PlannedFiles: totalFiles,
			PlannedBytes: totalBytes,
		})
		if jerr != nil {
			return fmt.Errorf("cannot open undo journal: %w", jerr)
		}
	}
	recordJournal := func(lines []undoJournalLine) error {
		if j == nil {
			return nil
		}
		return j.recordEntries(lines)
	}

	var movedFiles, movedBytes, displacedBytes, replacedFiles, renamedFiles, resumedFiles int64
	var anyKeptPartial bool
	var lastRenamedDst string
	var opErr error
	status := "completed"

	recordMoveConflict := func(pl plannedMoveItem) {
		if pl.renamed {
			renamedFiles++
			lastRenamedDst = pl.dst
			runConflictItem("renamed", pl.origDst, pl.dst, string(ConflictRename), "destination existed; moved to numbered path")
		} else if pl.dstExists && pl.conflictPolicy != "" {
			replacedFiles++
			reason := "replaced existing destination"
			if pl.conflictPolicy == string(ConflictNewer) {
				reason = "replaced older destination"
			}
			runConflictItem("replaced", pl.dst, "", pl.conflictPolicy, reason)
		}
	}

	moveProbePaths := make([]string, 0, len(srcItems)+1)
	for _, it := range srcItems {
		moveProbePaths = append(moveProbePaths, it.Path)
	}
	moveProbePaths = append(moveProbePaths, dstNorm)
	workers := workersForPaths(WorkloadWriteModify, moveProbePaths...)

	moveWaveKind := func(pl plannedMoveItem) int {
		if pl.sameVolume && !pl.dstExists {
			return 0
		}
		if pl.sameVolume && pl.dstExists {
			return 1
		}
		return 2
	}

	nextSeq := 0
	seenCreatedDirs := make(map[string]bool)
	for idx := 0; idx < len(plans); {
		if runStopRequested() {
			status = "stopped"
			break
		}

		waveKind := moveWaveKind(plans[idx])
		waveEnd := idx + 1
		if workers > 1 && !plans[idx].src.IsDir {
			maxWave := workers
			if waveKind == 0 && maxWave*4 > maxWave {
				maxWave = workers * 2
			}
			seenWave := map[string]struct{}{
				strings.ToLower(filepath.Clean(plans[idx].src.Path)): {},
				strings.ToLower(filepath.Clean(plans[idx].dst)):      {},
			}
			for waveEnd < len(plans) && waveEnd-idx < maxWave {
				cand := plans[waveEnd]
				if cand.src.IsDir || moveWaveKind(cand) != waveKind {
					break
				}
				ks := strings.ToLower(filepath.Clean(cand.src.Path))
				kd := strings.ToLower(filepath.Clean(cand.dst))
				if _, ok := seenWave[ks]; ok {
					break
				}
				if _, ok := seenWave[kd]; ok {
					break
				}
				seenWave[ks] = struct{}{}
				seenWave[kd] = struct{}{}
				waveEnd++
			}
		}
		wave := plans[idx:waveEnd]

		parentSet := make(map[string]struct{}, len(wave))
		var mkErr error
		var mkFailPath string
		var createdDirLines []undoJournalLine
		for _, pl := range wave {
			parent := filepath.Dir(pl.dst)
			if _, ok := parentSet[parent]; ok {
				continue
			}
			parentSet[parent] = struct{}{}
			var missing []string
			if isAtomicMode() {
				missing = missingDirsTopDown(parent)
			}
			if merr := os.MkdirAll(parent, 0o755); merr != nil {
				mkErr = merr
				mkFailPath = pl.src.Path
				break
			}
			for _, d := range missing {
				dk := strings.ToLower(filepath.Clean(d))
				if seenCreatedDirs[dk] {
					continue
				}
				seenCreatedDirs[dk] = true
				nextSeq++
				createdDirLines = append(createdDirLines, undoJournalLine{
					Kind:  undoJournalEntry,
					Seq:   nextSeq,
					Op:    undoOpCreateDir,
					Phase: undoPhaseDone,
					Dst:   d,
					IsDir: true,
				})
			}
		}
		if len(createdDirLines) > 0 {
			if werr := recordJournal(createdDirLines); werr != nil && mkErr == nil {
				mkErr = werr
				mkFailPath = wave[0].src.Path
			}
		}
		if mkErr != nil {
			runItem("failed", mkFailPath, mkErr.Error())
			opErr = mkErr
			status = moveStatusOnErr(movedFiles)
			break
		}

		waveSeqs := make([]int, len(wave))
		for i := range wave {
			nextSeq++
			waveSeqs[i] = nextSeq
		}

		switch waveKind {
		case 0: // Same-volume, destination does not exist
			intents := make([]undoJournalLine, len(wave))
			for i, pl := range wave {
				intents[i] = undoJournalLine{
					Seq:       waveSeqs[i],
					Op:        undoOpMove,
					Phase:     undoPhaseIntent,
					Src:       pl.src.Path,
					Dst:       pl.dst,
					IsDir:     pl.src.IsDir,
					Size:      pl.src.Size,
					Mtime:     formatUndoTime(pl.src.Mtime),
					Mode:      pl.src.Mode,
					FileCount: pl.src.FileCount,
				}
			}
			if werr := recordJournal(intents); werr != nil {
				opErr = werr
				status = moveStatusOnErr(movedFiles)
				break
			}

			preHashes := make([][sha256.Size]byte, len(wave))
			preSizes := make([]int64, len(wave))
			renErrs := make([]error, len(wave))
			parallelForEach(workers, wave, runStopRequested, func(i int, pl plannedMoveItem) {
				if isVerifiedMode() && !pl.src.IsDir {
					sum, sz, herr := hashFileBufferedSHA256(context.Background(), pl.src.Path)
					if herr != nil {
						renErrs[i] = herr
						return
					}
					preHashes[i] = sum
					preSizes[i] = sz
				}
				err := renameNoReplaceWithLockRetry(nil, pl.src.Path, pl.dst)
				if err == nil && isVerifiedMode() && !pl.src.IsDir {
					err = verifyWrittenFile(context.Background(), pl.dst, preHashes[i], preSizes[i])
				}
				renErrs[i] = err
			})

			completions := make([]undoJournalLine, 0, len(wave))
			for i, pl := range wave {
				seq := waveSeqs[i]
				if renErrs[i] != nil {
					completions = append(completions, undoJournalLine{Seq: seq, Op: undoOpMove, Phase: undoPhaseAborted})
					if opErr == nil {
						runItem("failed", pl.src.Path, renErrs[i].Error())
						opErr = renErrs[i]
					}
					continue
				}
				completions = append(completions, undoJournalLine{Seq: seq, Op: undoOpMove, Phase: undoPhaseDone})
				movedFiles += pl.src.FileCount
				movedBytes += pl.src.Size
				recordMoveConflict(pl)
				if isReceiptEnabled() {
					if pl.src.IsDir {
						recordReceiptTreeFromDisk("moved", pl.dst, isVerifiedMode())
					} else if isVerifiedMode() {
						recordReceiptFile("moved", pl.src.Path, pl.dst, preSizes[i], hex.EncodeToString(preHashes[i][:]), true)
					} else {
						recordReceiptFileFromDisk("moved", pl.src.Path, pl.dst, false)
					}
				}
			}
			if werr := recordJournal(completions); werr != nil && opErr == nil {
				opErr = werr
			}
			if opErr != nil {
				status = moveStatusOnErr(movedFiles)
			}

		case 1: // Same-volume, replace existing destination
			intents := make([]undoJournalLine, len(wave))
			for i, pl := range wave {
				intents[i] = undoJournalLine{
					Seq:           waveSeqs[i],
					Op:            undoOpMoveReplace,
					Phase:         undoPhaseIntent,
					Src:           pl.src.Path,
					Dst:           pl.dst,
					Size:          pl.src.Size,
					Mtime:         formatUndoTime(pl.src.Mtime),
					Mode:          pl.src.Mode,
					FileCount:     pl.src.FileCount,
					DstVolumeRoot: pl.dstVolRoot,
				}
			}
			if werr := recordJournal(intents); werr != nil {
				opErr = werr
				status = moveStatusOnErr(movedFiles)
				break
			}

			dstRecs := make([]recycleRecord, len(wave))
			dstErrs := make([]error, len(wave))
			if canUndo {
				if br, ok := undoRecycle.(batchRecycleBackend); ok && len(wave) > 1 {
					dstPaths := make([]string, len(wave))
					for i, pl := range wave {
						dstPaths[i] = pl.dst
					}
					dstRecs, dstErrs = recycleBatchWithLockRetry(nil, br, dstPaths)
				} else {
					parallelForEach(workers, wave, runStopRequested, func(i int, pl plannedMoveItem) {
						dstRecs[i], dstErrs[i] = recycleWithLockRetry(nil, pl.dst)
					})
				}
				recLines := make([]undoJournalLine, 0, len(wave))
				for i, pl := range wave {
					seq := waveSeqs[i]
					if dstErrs[i] != nil {
						recLines = append(recLines, undoJournalLine{Seq: seq, Op: undoOpMoveReplace, Phase: undoPhaseAborted})
						if opErr == nil {
							runItem("failed", pl.dst, dstErrs[i].Error())
							opErr = dstErrs[i]
						}
						continue
					}
					recLines = append(recLines, undoJournalLine{
						Seq:            seq,
						Op:             undoOpMoveReplace,
						Phase:          undoPhaseRecycled,
						DstVolumeRoot:  dstRecs[i].VolumeRoot,
						DstRecycleInfo: dstRecs[i].InfoPath,
						DstRecycleData: dstRecs[i].DataPath,
					})
					displacedBytes += pl.dstSize
				}
				_ = recordJournal(recLines)
			} else {
				parallelForEach(workers, wave, runStopRequested, func(i int, pl plannedMoveItem) {
					clearReadOnlyIfNeeded(pl.dst)
					dstErrs[i] = removeWithLockRetry(nil, pl.dst)
				})
				var abortLines []undoJournalLine
				for i, pl := range wave {
					if dstErrs[i] != nil {
						abortLines = append(abortLines, undoJournalLine{Seq: waveSeqs[i], Op: undoOpMoveReplace, Phase: undoPhaseAborted})
						if opErr == nil {
							runItem("failed", pl.dst, dstErrs[i].Error())
							opErr = dstErrs[i]
						}
					}
				}
				if len(abortLines) > 0 {
					_ = recordJournal(abortLines)
				}
			}

			preHashes := make([][sha256.Size]byte, len(wave))
			preSizes := make([]int64, len(wave))
			if isVerifiedMode() {
				parallelForEach(workers, wave, runStopRequested, func(i int, pl plannedMoveItem) {
					if pl.src.IsDir {
						return
					}
					sum, sz, herr := hashFileBufferedSHA256(context.Background(), pl.src.Path)
					if herr != nil {
						dstErrs[i] = herr
						return
					}
					preHashes[i] = sum
					preSizes[i] = sz
				})
			}

			renErrs := make([]error, len(wave))
			parallelForEach(workers, wave, runStopRequested, func(i int, pl plannedMoveItem) {
				if dstErrs[i] != nil {
					return
				}
				err := renameNoReplaceWithLockRetry(nil, pl.src.Path, pl.dst)
				if err == nil && isVerifiedMode() && !pl.src.IsDir {
					err = verifyWrittenFile(context.Background(), pl.dst, preHashes[i], preSizes[i])
				}
				renErrs[i] = err
			})

			var doneLines []undoJournalLine
			for i, pl := range wave {
				if dstErrs[i] != nil {
					continue
				}
				seq := waveSeqs[i]
				if renErrs[i] != nil {
					if opErr == nil {
						runItem("failed", pl.src.Path, renErrs[i].Error())
						opErr = renErrs[i]
					}
					continue
				}
				doneLines = append(doneLines, undoJournalLine{Seq: seq, Op: undoOpMoveReplace, Phase: undoPhaseDone})
				movedFiles += pl.src.FileCount
				movedBytes += pl.src.Size
				recordMoveConflict(pl)
				if isReceiptEnabled() {
					if pl.src.IsDir {
						recordReceiptTreeFromDisk("moved", pl.dst, isVerifiedMode())
					} else if isVerifiedMode() {
						recordReceiptFile("moved", pl.src.Path, pl.dst, preSizes[i], hex.EncodeToString(preHashes[i][:]), true)
					} else {
						recordReceiptFileFromDisk("moved", pl.src.Path, pl.dst, false)
					}
				}
			}
			if len(doneLines) > 0 {
				_ = recordJournal(doneLines)
			}
			if opErr != nil {
				status = moveStatusOnErr(movedFiles)
			}

		default: // Cross-volume
			type crossStageResult struct {
				info          os.FileInfo
				partial       *fsx.PartialFile
				shaHex        string
				resumed       bool
				keptPartial   bool
				alreadyCopied bool
				err           error
			}
			staged := make([]crossStageResult, len(wave))
			var stageFailed atomic.Bool
			parallelForEach(workers, wave, func() bool { return runStopRequested() || stageFailed.Load() }, func(i int, pl plannedMoveItem) {
				srcInfo, serr := os.Lstat(pl.src.Path)
				if serr != nil {
					staged[i].err = serr
					stageFailed.Store(true)
					return
				}
				if pl.alreadyCopied {
					sum, _, herr := hashFileBufferedSHA256(context.Background(), pl.src.Path)
					if herr != nil {
						staged[i].err = herr
						stageFailed.Store(true)
						return
					}
					staged[i] = crossStageResult{info: srcInfo, shaHex: hex.EncodeToString(sum[:]), resumed: true, alreadyCopied: true}
					return
				}
				partial, shaHex, resFlag, keptPartial, sterr := copyFileStageResumable(pl.src.Path, pl.dst, srcInfo, resumeMode, resetMode, !isAtomicMode())
				if sterr != nil {
					staged[i].err = sterr
					staged[i].keptPartial = keptPartial
					stageFailed.Store(true)
					return
				}
				staged[i] = crossStageResult{info: srcInfo, partial: partial, shaHex: shaHex, resumed: resFlag}
			})

			var firstStageErr error
			var firstStagePath string
			for i, pl := range wave {
				if staged[i].keptPartial {
					anyKeptPartial = true
				}
				if staged[i].err != nil {
					firstStageErr = staged[i].err
					firstStagePath = pl.src.Path
					break
				}
			}
			if firstStageErr != nil || runStopRequested() {
				for i := range wave {
					if staged[i].partial != nil && !staged[i].keptPartial {
						staged[i].partial.Abort()
					}
				}
				if runStopRequested() && firstStageErr == nil {
					status = "stopped"
				} else if firstStageErr != nil {
					if isStopError(firstStageErr) {
						status = "stopped"
					} else {
						runItem("failed", firstStagePath, firstStageErr.Error())
						opErr = firstStageErr
						status = moveStatusOnErr(movedFiles)
					}
				}
				break
			}

			intents := make([]undoJournalLine, len(wave))
			for i, pl := range wave {
				intents[i] = undoJournalLine{
					Seq:           waveSeqs[i],
					Op:            undoOpMoveCross,
					Phase:         undoPhaseIntent,
					Src:           pl.src.Path,
					Dst:           pl.dst,
					Size:          pl.src.Size,
					Mtime:         formatUndoTime(pl.src.Mtime),
					Mode:          pl.src.Mode,
					FileCount:     1,
					VolumeRoot:    pl.src.VolumeRoot,
					DstVolumeRoot: pl.dstVolRoot,
				}
			}
			if werr := recordJournal(intents); werr != nil {
				for i := range wave {
					if staged[i].partial != nil {
						staged[i].partial.Abort()
					}
				}
				opErr = werr
				status = moveStatusOnErr(movedFiles)
				break
			}

			var dstIdxs []int
			var dstPaths []string
			for i, pl := range wave {
				if pl.dstExists {
					dstIdxs = append(dstIdxs, i)
					dstPaths = append(dstPaths, pl.dst)
				}
			}
			dstErrs := make([]error, len(wave))
			if len(dstIdxs) > 0 {
				if canUndo {
					dstRecs := make([]recycleRecord, len(dstIdxs))
					dErrs := make([]error, len(dstIdxs))
					if br, ok := undoRecycle.(batchRecycleBackend); ok && len(dstPaths) > 1 {
						dstRecs, dErrs = recycleBatchWithLockRetry(nil, br, dstPaths)
					} else {
						parallelForEach(workers, dstIdxs, runStopRequested, func(di int, waveIdx int) {
							dstRecs[di], dErrs[di] = recycleWithLockRetry(nil, wave[waveIdx].dst)
						})
					}
					var recLines []undoJournalLine
					for di, waveIdx := range dstIdxs {
						seq := waveSeqs[waveIdx]
						if dErrs[di] != nil {
							dstErrs[waveIdx] = dErrs[di]
							staged[waveIdx].partial.Abort()
							staged[waveIdx].partial = nil
							recLines = append(recLines, undoJournalLine{Seq: seq, Op: undoOpMoveCross, Phase: undoPhaseAborted})
							if opErr == nil {
								runItem("failed", wave[waveIdx].dst, dErrs[di].Error())
								opErr = dErrs[di]
							}
							continue
						}
						recLines = append(recLines, undoJournalLine{
							Seq:            seq,
							Op:             undoOpMoveCross,
							Phase:          undoPhaseRecycled,
							DstVolumeRoot:  dstRecs[di].VolumeRoot,
							DstRecycleInfo: dstRecs[di].InfoPath,
							DstRecycleData: dstRecs[di].DataPath,
						})
						displacedBytes += wave[waveIdx].dstSize
					}
					if len(recLines) > 0 {
						_ = recordJournal(recLines)
					}
				} else {
					parallelForEach(workers, dstIdxs, runStopRequested, func(_ int, waveIdx int) {
						clearReadOnlyIfNeeded(wave[waveIdx].dst)
						dstErrs[waveIdx] = removeWithLockRetry(nil, wave[waveIdx].dst)
					})
					var abortLines []undoJournalLine
					for _, waveIdx := range dstIdxs {
						if dstErrs[waveIdx] != nil {
							staged[waveIdx].partial.Abort()
							staged[waveIdx].partial = nil
							abortLines = append(abortLines, undoJournalLine{Seq: waveSeqs[waveIdx], Op: undoOpMoveCross, Phase: undoPhaseAborted})
							if opErr == nil {
								runItem("failed", wave[waveIdx].dst, dstErrs[waveIdx].Error())
								opErr = dstErrs[waveIdx]
							}
						}
					}
					if len(abortLines) > 0 {
						_ = recordJournal(abortLines)
					}
				}
			}

			commitErrs := make([]error, len(wave))
			parallelForEach(workers, wave, runStopRequested, func(i int, pl plannedMoveItem) {
				if staged[i].alreadyCopied || staged[i].partial == nil {
					return
				}
				if cerr := commitPartialWithLockRetry(nil, staged[i].partial, pl.dst, staged[i].info.ModTime(), false, nil); cerr != nil {
					commitErrs[i] = cerr
					return
				}
				if staged[i].info.Mode().Perm()&0o200 == 0 {
					_ = os.Chmod(pl.dst, staged[i].info.Mode().Perm())
				}
			})

			var copiedLines []undoJournalLine
			var srcRemoveIdxs []int
			for i, pl := range wave {
				if !staged[i].alreadyCopied && staged[i].partial == nil {
					continue
				}
				if commitErrs[i] != nil {
					if opErr == nil {
						runItem("failed", pl.dst, commitErrs[i].Error())
						opErr = commitErrs[i]
					}
					continue
				}
				if !staged[i].alreadyCopied {
					if sp, _, _, serr := copyResumeStatePath(pl.src.Path, pl.dst); serr == nil {
						removeCopyResumeState(sp)
					}
				}
				if staged[i].resumed {
					resumedFiles += pl.src.FileCount
				}
				copiedLines = append(copiedLines, undoJournalLine{
					Seq:       waveSeqs[i],
					Op:        undoOpMoveCross,
					Phase:     undoPhaseCopied,
					NewSize:   staged[i].info.Size(),
					NewMtime:  formatUndoTime(staged[i].info.ModTime()),
					NewSha256: staged[i].shaHex,
				})
				srcRemoveIdxs = append(srcRemoveIdxs, i)
			}
			if len(copiedLines) > 0 {
				_ = recordJournal(copiedLines)
			}

			if len(srcRemoveIdxs) > 0 {
				if canUndo {
					srcRecs := make([]recycleRecord, len(srcRemoveIdxs))
					sErrs := make([]error, len(srcRemoveIdxs))
					if br, ok := undoRecycle.(batchRecycleBackend); ok && len(srcRemoveIdxs) > 1 {
						srcPaths := make([]string, len(srcRemoveIdxs))
						for si, waveIdx := range srcRemoveIdxs {
							srcPaths[si] = wave[waveIdx].src.Path
						}
						srcRecs, sErrs = recycleBatchWithLockRetry(nil, br, srcPaths)
					} else {
						parallelForEach(workers, srcRemoveIdxs, runStopRequested, func(si int, waveIdx int) {
							srcRecs[si], sErrs[si] = recycleWithLockRetry(nil, wave[waveIdx].src.Path)
						})
					}
					var doneLines []undoJournalLine
					for si, waveIdx := range srcRemoveIdxs {
						pl := wave[waveIdx]
						if sErrs[si] != nil {
							if opErr == nil {
								runItem("failed", pl.src.Path, sErrs[si].Error())
								opErr = sErrs[si]
							}
							continue
						}
						displacedBytes += pl.src.Size
						doneLines = append(doneLines, undoJournalLine{
							Seq:         waveSeqs[waveIdx],
							Op:          undoOpMoveCross,
							Phase:       undoPhaseDone,
							VolumeRoot:  srcRecs[si].VolumeRoot,
							RecycleInfo: srcRecs[si].InfoPath,
							RecycleData: srcRecs[si].DataPath,
						})
						movedFiles += pl.src.FileCount
						movedBytes += pl.src.Size
						recordMoveConflict(pl)
						if isReceiptEnabled() {
							recordReceiptFile("moved", pl.src.Path, pl.dst, staged[waveIdx].info.Size(), staged[waveIdx].shaHex, isVerifiedMode())
						}
					}
					if len(doneLines) > 0 {
						_ = recordJournal(doneLines)
					}
				} else {
					sErrs := make([]error, len(srcRemoveIdxs))
					parallelForEach(workers, srcRemoveIdxs, runStopRequested, func(si int, waveIdx int) {
						p := wave[waveIdx].src.Path
						clearReadOnlyIfNeeded(p)
						sErrs[si] = removeWithLockRetry(nil, p)
					})
					var doneLines []undoJournalLine
					for si, waveIdx := range srcRemoveIdxs {
						pl := wave[waveIdx]
						if sErrs[si] != nil {
							if opErr == nil {
								runItem("failed", pl.src.Path, sErrs[si].Error())
								opErr = sErrs[si]
							}
							continue
						}
						doneLines = append(doneLines, undoJournalLine{
							Seq:   waveSeqs[waveIdx],
							Op:    undoOpMoveCross,
							Phase: undoPhaseDone,
						})
						movedFiles += pl.src.FileCount
						movedBytes += pl.src.Size
						recordMoveConflict(pl)
						if isReceiptEnabled() {
							recordReceiptFile("moved", pl.src.Path, pl.dst, staged[waveIdx].info.Size(), staged[waveIdx].shaHex, isVerifiedMode())
						}
					}
					if len(doneLines) > 0 {
						_ = recordJournal(doneLines)
					}
				}
			}
			if opErr != nil {
				status = moveStatusOnErr(movedFiles)
			}
		}

		if opErr != nil {
			break
		}
		if runStopRequested() {
			status = "stopped"
			break
		}
		idx = waveEnd
	}

	if opErr == nil && status == "completed" {
		for _, dir := range crossDirCleanup {
			_ = removeEmptyTree(dir)
		}
	}

	if j != nil {
		_ = j.closeFinish(status, movedFiles, movedBytes, displacedBytes)
	}
	if isAtomicMode() && (opErr != nil || status == "stopped") {
		if nextSeq > 0 {
			report := performAtomicRollback(j.runID)
			recordAtomicRollbackOutcome(report, j.runID, storage)
			runNumber("runId", j.runID)
			runData("runId", j.runID)
			if report.RollbackClean {
				clearRunReceiptItems()
				runNumber("movedFiles", int64(0))
				runNumber("movedBytes", int64(0))
				runData("undoable", false)
				runData("storage", "none")
			} else {
				runNumber("movedFiles", movedFiles)
				runNumber("movedBytes", movedBytes)
				runData("undoable", undoableRun)
				runData("storage", storage)
				if movedFiles > 0 {
					runArtifact("destination", dstNorm)
				}
			}
		} else {
			runNumber("runId", j.runID)
			runNumber("movedFiles", int64(0))
			runNumber("movedBytes", int64(0))
			runData("runId", j.runID)
			runData("undoable", false)
			runData("storage", "none")
			recordAtomicRollbackOutcome(atomicRollbackReport{Enabled: true, RolledBack: false, RollbackClean: true}, 0, "none")
		}
		return opErr
	}
	var runID int64
	if j != nil {
		runID = j.runID
		runNumber("runId", runID)
	}
	runNumber("movedFiles", movedFiles)
	runNumber("movedBytes", movedBytes)
	if replacedFiles > 0 {
		runNumber("replacedFiles", replacedFiles)
	}
	if renamedFiles > 0 {
		runNumber("renamedFiles", renamedFiles)
	}
	if keptFiles > 0 {
		runNumber("keptFiles", keptFiles)
	}
	if skippedOlder > 0 {
		runNumber("skippedOlderFiles", skippedOlder)
	}
	if skippedTie > 0 {
		runNumber("skippedTieFiles", skippedTie)
	}
	if resumedFiles > 0 {
		runNumber("resumedFiles", resumedFiles)
		runData("resumed", true)
	}
	if anyKeptPartial || ((opErr != nil || status == "stopped" || status == "partial") && anyCross && !isAtomicMode()) {
		recordResumeNext("Re-run move with --resume to continue the interrupted cross-volume move from the saved checkpoint.")
	}
	if runID > 0 {
		runData("runId", runID)
	}
	if policy != ConflictDefault {
		runData("conflictPolicy", string(policy))
	}
	runData("undoable", undoableRun)
	runData("storage", storage)
	runData("artifactsRemaining", opErr != nil || status == "stopped" || status == "partial")
	if movedFiles > 0 {
		artDst := dstNorm
		if len(plans) == 1 && lastRenamedDst != "" {
			artDst = lastRenamedDst
			runData("destination", lastRenamedDst)
		}
		runArtifact("destination", artDst)
		runUndo(undoableRun, storage, runID)
	}
	if opErr == nil && status == "completed" {
		recordAtomicSuccess()
	}

	if movedFiles > 0 {
		if undoableRun {
			fmt.Printf("run %d: %d file(s) moved (%s), can be undone with: filedo undo %d\n",
				j.runID, movedFiles, formatBytesInt64(movedBytes), j.runID)
		} else {
			fmt.Printf("Moved (permanent, cannot be undone): %d file(s) (%s)\n",
				movedFiles, formatBytesInt64(movedBytes))
		}
	}
	return opErr
}

func buildPlannedMoveItem(src expandedUndoItem, dst string, sameVol bool) plannedMoveItem {
	pl := plannedMoveItem{
		src:        src,
		dst:        dst,
		origDst:    dst,
		sameVolume: sameVol,
	}
	if info, err := os.Lstat(dst); err == nil {
		pl.dstExists = true
		pl.dstIsDir = info.IsDir()
		pl.dstSize = info.Size()
		pl.dstMtime = info.ModTime()
		pl.dstMode = uint32(info.Mode().Perm())
		pl.dstVolRoot, _ = volumeRootForUndoPath(dst)
	}
	return pl
}

func moveStatusOnErr(done int64) string {
	if done > 0 {
		return "partial"
	}
	return "failed"
}

func removeEmptyTree(root string) error {
	entries, err := os.ReadDir(root)
	if err != nil {
		return err
	}
	for _, e := range entries {
		if e.IsDir() {
			_ = removeEmptyTree(filepath.Join(root, e.Name()))
		}
	}
	return os.Remove(root)
}

// ---------------------------------------------------------------------------
// copy .. replace command
// ---------------------------------------------------------------------------

type plannedCopyReplace struct {
	src        string
	dst        string
	origDst    string
	srcInfo    os.FileInfo
	replace    bool
	renamed    bool
	policy     string
	dstSize    int64
	dstMtime   time.Time
	dstMode    uint32
	dstVolRoot string
}

func copyReplaceNeedsUpdate(srcPath string, srcInfo os.FileInfo, dstPath string) (exists bool, differs bool, dstInfo os.FileInfo, err error) {
	di, serr := os.Lstat(dstPath)
	if serr != nil {
		if errors.Is(serr, os.ErrNotExist) {
			return false, true, nil, nil
		}
		return false, false, nil, serr
	}
	if di.IsDir() || !di.Mode().IsRegular() {
		return true, false, di, exitClassf(10, "cannot replace non-file destination %q", dstPath)
	}
	if di.Size() != srcInfo.Size() {
		return true, true, di, nil
	}
	if !sameModTime(di.ModTime(), srcInfo.ModTime()) {
		return true, true, di, nil
	}
	if srcInfo.Size() == 0 {
		return true, false, di, nil
	}
	hSrc, err := hashFileSHA256(srcPath)
	if err != nil {
		return true, false, di, err
	}
	hDst, err := hashFileSHA256(dstPath)
	if err != nil {
		return true, false, di, err
	}
	return true, !bytes.Equal(hSrc, hDst), di, nil
}

func runCopyWithReplace(verb, sourcePath, targetPath string, allowPermanent bool) error {
	return runCopyWithPolicy(verb, sourcePath, targetPath, ConflictReplace, allowPermanent)
}

func runCopyWithPolicy(verb, sourcePath, targetPath string, policy ConflictPolicy, allowPermanent bool) error {
	if policy == ConflictDefault {
		policy = ConflictReplace
	}
	if allowPermanent {
		if aerr := refuseAtomicWithPermanent(verb); aerr != nil {
			return aerr
		}
	}
	if err := refuseCopyPaths(verb, sourcePath, targetPath); err != nil {
		return err
	}
	srcNorm, err := normalizeInspectTarget(sourcePath)
	if err != nil {
		return err
	}
	dstNorm, err := normalizeInspectTarget(targetPath)
	if err != nil {
		return err
	}
	if err := checkUndoProtectedPath(dstNorm); err != nil {
		return err
	}

	srcInfo, err := os.Stat(srcNorm)
	if err != nil {
		return preRunError(fmt.Errorf("source path is not accessible: %s: %w", srcNorm, err))
	}

	var plans []plannedCopyReplace
	var wantedDirs []string
	excludes := newCopyExcludeTracker(copyExcludes)
	var skippedIdentical, skippedOlder, skippedTie int64
	var collisions caseCollisionIndex
	reserved := make(map[string]bool)
	isSingleFile := !srcInfo.IsDir()

	addPair := func(s string, si os.FileInfo, d string) error {
		if err := checkUndoProtectedPath(d); err != nil {
			return err
		}
		di, serr := os.Lstat(d)
		if serr != nil {
			if errors.Is(serr, os.ErrNotExist) {
				reserved[strings.ToLower(filepath.Clean(d))] = true
				plans = append(plans, plannedCopyReplace{
					src:     s,
					dst:     d,
					origDst: d,
					srcInfo: si,
				})
				return nil
			}
			return serr
		}
		if di.IsDir() || !di.Mode().IsRegular() {
			switch policy {
			case ConflictFail:
				runConflictItem("conflict", d, "", string(ConflictFail), "destination already exists (not a regular file)")
				runData("conflictPolicy", string(policy))
				return conflictError(d, "destination is not a regular file")
			case ConflictRename:
				newDst, rerr := conflictRenamePath(d, false, reserved)
				if rerr != nil {
					return rerr
				}
				plans = append(plans, plannedCopyReplace{
					src:     s,
					dst:     newDst,
					origDst: d,
					srcInfo: si,
					renamed: true,
					policy:  string(ConflictRename),
				})
				return nil
			default:
				return exitClassf(10, "cannot replace non-file destination %q", d)
			}
		}

		// Identical files (matching size and mtime, verified by SHA-256) remain
		// recognized as already there without triggering replacement, renaming,
		// or conflict failure (FILEDO-0323 section 4).
		exists, differs, _, cerr := copyReplaceNeedsUpdate(s, si, d)
		if cerr != nil {
			return cerr
		}
		if exists && !differs {
			skippedIdentical++
			return nil
		}

		switch policy {
		case ConflictFail:
			runConflictItem("conflict", d, "", string(ConflictFail), "destination already exists")
			runData("conflictPolicy", string(policy))
			return conflictError(d, "")

		case ConflictNewer:
			switch newerCompare(si.ModTime(), di.ModTime()) {
			case newerSrcOlder:
				skippedOlder++
				runConflictItem("skipped", d, "", string(ConflictNewer), "skipped-older")
				return nil
			case newerTie:
				skippedTie++
				runConflictItem("skipped", d, "", string(ConflictNewer), "skipped-tie")
				return nil
			}
			volRoot, _ := volumeRootForUndoPath(d)
			plans = append(plans, plannedCopyReplace{
				src:        s,
				dst:        d,
				origDst:    d,
				srcInfo:    si,
				replace:    true,
				policy:     string(ConflictNewer),
				dstSize:    di.Size(),
				dstMtime:   di.ModTime(),
				dstMode:    uint32(di.Mode().Perm()),
				dstVolRoot: volRoot,
			})
			return nil

		case ConflictRename:
			newDst, rerr := conflictRenamePath(d, false, reserved)
			if rerr != nil {
				return rerr
			}
			plans = append(plans, plannedCopyReplace{
				src:     s,
				dst:     newDst,
				origDst: d,
				srcInfo: si,
				renamed: true,
				policy:  string(ConflictRename),
			})
			return nil

		default: // ConflictReplace
			volRoot, _ := volumeRootForUndoPath(d)
			plans = append(plans, plannedCopyReplace{
				src:        s,
				dst:        d,
				origDst:    d,
				srcInfo:    si,
				replace:    true,
				policy:     string(ConflictReplace),
				dstSize:    di.Size(),
				dstMtime:   di.ModTime(),
				dstMode:    uint32(di.Mode().Perm()),
				dstVolRoot: volRoot,
			})
			return nil
		}
	}

	if srcInfo.IsDir() {
		err = copyWalk(srcNorm, func(path string, info os.FileInfo, werr error) error {
			if runStopRequested() {
				return filepath.SkipAll
			}
			if werr != nil {
				return werr
			}
			rel, rerr := filepath.Rel(srcNorm, path)
			if rerr != nil {
				return rerr
			}
			if info.IsDir() {
				if _, excluded := excludes.matchDir(path, info.Name(), rel); excluded {
					return filepath.SkipDir
				}
			} else {
				if _, excluded := excludes.matchFile(path, info.Name(), rel); excluded {
					return nil
				}
			}
			if isInspectReparseLink(path, info) {
				if info.IsDir() {
					return filepath.SkipDir
				}
				return nil
			}
			if winner, lost := collisions.winner(path); lost {
				_ = winner
				if info.IsDir() {
					return filepath.SkipDir
				}
				return nil
			}
			if info.IsDir() {
				collisions.scanDir(path)
				if !copySkipEmptyDirs {
					dstDir := dstNorm
					if rel != "." {
						dstDir = filepath.Join(dstNorm, rel)
						if perr := checkUndoProtectedPath(dstDir); perr != nil {
							return perr
						}
					}
					wantedDirs = append(wantedDirs, dstDir)
				}
				return nil
			}
			if !info.Mode().IsRegular() || isPartialName(info.Name()) {
				return nil
			}
			return addPair(path, info, filepath.Join(dstNorm, rel))
		})
		if err != nil {
			return err
		}
	} else {
		if _, excluded := excludes.matchFile(srcNorm, srcInfo.Name(), srcInfo.Name()); !excluded {
			resolvedDst, serr := singleFileTarget(verb, srcNorm, dstNorm)
			if serr != nil {
				return serr
			}
			if err := addPair(srcNorm, srcInfo, resolvedDst); err != nil {
				return err
			}
		}
	}

	var missingDirs []string
	for _, d := range wantedDirs {
		di, serr := os.Lstat(d)
		if serr != nil {
			if errors.Is(serr, os.ErrNotExist) {
				missingDirs = append(missingDirs, d)
				continue
			}
			return serr
		}
		if !di.IsDir() {
			if policy == ConflictFail {
				runConflictItem("conflict", d, "", string(ConflictFail), "destination already exists (not a directory)")
				runData("conflictPolicy", string(policy))
				return conflictError(d, "destination already exists as a file where source has a folder")
			}
			return exitClassf(10, "cannot create folder %q: destination already exists and is not a directory", d)
		}
	}

	exSuffix := ""
	if exText := excludes.summaryText(); exText != "" {
		exSuffix = ", " + exText
	}

	if len(plans) == 0 && len(missingDirs) == 0 {
		runNumber("replacedFiles", int64(0))
		runNumber("copiedFiles", int64(0))
		runNumber("alreadyThereFiles", skippedIdentical)
		if skippedOlder > 0 {
			runNumber("skippedOlderFiles", skippedOlder)
		}
		if skippedTie > 0 {
			runNumber("skippedTieFiles", skippedTie)
		}
		runData("conflictPolicy", string(policy))
		excludes.recordOutcome()
		recordAtomicSuccess()
		fmt.Printf("Nothing to write (%d identical, %d older skipped, %d equal-mtime tie skipped%s).\n",
			skippedIdentical, skippedOlder, skippedTie, exSuffix)
		return nil
	}

	rbByVol := make(map[string]int64)
	var plannedBytes int64
	var plannedReplaceCount int64
	for _, pl := range plans {
		plannedBytes += pl.srcInfo.Size()
		if pl.replace {
			plannedReplaceCount++
			rbByVol[pl.dstVolRoot] += pl.dstSize
		}
	}

	canUndo := !allowPermanent
	if len(rbByVol) > 0 && canUndo {
		ok, reason, perr := checkRecyclePreflight(rbByVol)
		if perr != nil {
			return perr
		}
		if !ok {
			if !allowPermanent {
				return &jsonRefusalError{
					code:        10,
					reason:      reasonCannotUndo,
					allowOption: "--permanent",
					err:         fmt.Errorf("%s; pass --permanent to replace without keeping previous versions", reason),
				}
			}
			canUndo = false
		}
	}

	storage := "recycle-bin"
	if !canUndo {
		storage = "none"
	} else if plannedReplaceCount == 0 {
		storage = "in-place"
	}

	if isAtomicMode() {
		destSpace := make(map[string]int64)
		for _, pl := range plans {
			if perr := probeAtomicFileLock(pl.src, false); perr != nil {
				recordAtomicPreflightFailure(pl.src, perr)
				return perr
			}
			if pl.replace {
				if perr := probeAtomicFileLock(pl.dst, true); perr != nil {
					recordAtomicPreflightFailure(pl.dst, perr)
					return perr
				}
			}
			destSpace[filepath.Dir(pl.dst)] += pl.srcInfo.Size()
		}
		if serr := checkAtomicDestSpace(destSpace); serr != nil {
			recordAtomicPreflightFailure(dstNorm, serr)
			return serr
		}
	}

	journalOp := "replace"
	if plannedReplaceCount == 0 {
		journalOp = verb
	}
	j, err := openUndoJournal(undoRunHeader{
		Operation:    journalOp,
		Summary:      fmt.Sprintf("%s -> %s", srcNorm, dstNorm),
		Undoable:     canUndo,
		Storage:      storage,
		PlannedFiles: int64(len(plans)),
		PlannedBytes: plannedBytes,
	})
	if err != nil {
		return fmt.Errorf("cannot open undo journal: %w", err)
	}

	var replacedFiles, createdFiles, createdDirs, renamedFiles, copiedBytes, displacedBytes int64
	var lastRenamedDst string
	var opErr error
	status := "completed"
	nextSeq := 0
	seenCreatedDirs := make(map[string]bool)

	if len(missingDirs) > 0 {
		var dirLines []undoJournalLine
		for _, d := range missingDirs {
			if runStopRequested() {
				status = "stopped"
				break
			}
			missing := missingDirsTopDown(d)
			if merr := os.MkdirAll(d, 0o755); merr != nil {
				runItem("failed", d, merr.Error())
				opErr = merr
				status = moveStatusOnErr(replacedFiles + createdFiles)
				break
			}
			for _, cd := range missing {
				dk := strings.ToLower(filepath.Clean(cd))
				if seenCreatedDirs[dk] {
					continue
				}
				seenCreatedDirs[dk] = true
				createdDirs++
				nextSeq++
				dirLines = append(dirLines, undoJournalLine{
					Kind:  undoJournalEntry,
					Seq:   nextSeq,
					Op:    undoOpCreateDir,
					Phase: undoPhaseDone,
					Dst:   cd,
					IsDir: true,
				})
			}
		}
		if len(dirLines) > 0 {
			if werr := j.recordEntries(dirLines); werr != nil && opErr == nil {
				opErr = werr
				status = moveStatusOnErr(replacedFiles + createdFiles)
			}
		}
	}

	type stagedReplace struct {
		partial *fsx.PartialFile
		shaHex  string
		err     error
	}
	stageWorkers := 1
	if isTurboMode() && len(plans) > 1 {
		stageWorkers = workersForPaths(WorkloadWriteModify, srcNorm, dstNorm)
	}

	for waveStart := 0; opErr == nil && status != "stopped" && waveStart < len(plans); {
		if runStopRequested() {
			status = "stopped"
			break
		}
		waveEnd := waveStart + stageWorkers
		if waveEnd > len(plans) {
			waveEnd = len(plans)
		}
		wave := plans[waveStart:waveEnd]
		if isAtomicMode() {
			var dirLines []undoJournalLine
			for _, pl := range wave {
				parent := filepath.Dir(pl.dst)
				missing := missingDirsTopDown(parent)
				if merr := os.MkdirAll(parent, 0o755); merr != nil {
					runItem("failed", pl.dst, merr.Error())
					opErr = merr
					status = moveStatusOnErr(replacedFiles + createdFiles)
					break
				}
				for _, d := range missing {
					dk := strings.ToLower(filepath.Clean(d))
					if seenCreatedDirs[dk] {
						continue
					}
					seenCreatedDirs[dk] = true
					nextSeq++
					dirLines = append(dirLines, undoJournalLine{
						Kind:  undoJournalEntry,
						Seq:   nextSeq,
						Op:    undoOpCreateDir,
						Phase: undoPhaseDone,
						Dst:   d,
						IsDir: true,
					})
				}
			}
			if len(dirLines) > 0 {
				if werr := j.recordEntries(dirLines); werr != nil && opErr == nil {
					opErr = werr
					status = moveStatusOnErr(replacedFiles + createdFiles)
				}
			}
			if opErr != nil {
				break
			}
		}
		stagedWave := make([]stagedReplace, len(wave))
		if stageWorkers > 1 && len(wave) > 1 {
			parallelForEach(stageWorkers, wave, runStopRequested, func(wi int, pl plannedCopyReplace) {
				p, hx, err := copyFileStageVerified(pl.src, pl.dst, pl.srcInfo)
				stagedWave[wi] = stagedReplace{partial: p, shaHex: hx, err: err}
			})
		} else {
			p, hx, err := copyFileStageVerified(wave[0].src, wave[0].dst, wave[0].srcInfo)
			stagedWave[0] = stagedReplace{partial: p, shaHex: hx, err: err}
		}

		for wi, pl := range wave {
			if runStopRequested() {
				for ri := wi; ri < len(wave); ri++ {
					if stagedWave[ri].partial != nil {
						stagedWave[ri].partial.Abort()
					}
				}
				status = "stopped"
				break
			}
			nextSeq++
			seq := nextSeq
			partial, shaHex, sterr := stagedWave[wi].partial, stagedWave[wi].shaHex, stagedWave[wi].err
			if sterr != nil {
				for ri := wi + 1; ri < len(wave); ri++ {
					if stagedWave[ri].partial != nil {
						stagedWave[ri].partial.Abort()
					}
				}
				if errors.Is(sterr, errRunStopped) {
					status = "stopped"
					break
				}
				runItem("failed", pl.dst, sterr.Error())
				opErr = sterr
				status = moveStatusOnErr(replacedFiles + createdFiles)
				break
			}

			if pl.replace {
				if werr := j.recordEntry(undoJournalLine{
					Seq:        seq,
					Op:         undoOpReplace,
					Phase:      undoPhaseIntent,
					Src:        pl.src,
					Dst:        pl.dst,
					Size:       pl.dstSize,
					Mtime:      formatUndoTime(pl.dstMtime),
					Mode:       pl.dstMode,
					FileCount:  1,
					VolumeRoot: pl.dstVolRoot,
				}); werr != nil {
					partial.Abort()
					opErr = werr
					status = moveStatusOnErr(replacedFiles + createdFiles)
					for ri := wi + 1; ri < len(wave); ri++ {
						if stagedWave[ri].partial != nil {
							stagedWave[ri].partial.Abort()
						}
					}
					break
				}
				var rec recycleRecord
				if canUndo {
					var rerr error
					rec, rerr = recycleWithLockRetry(nil, pl.dst)
					if rerr != nil {
						partial.Abort()
						_ = j.recordEntry(undoJournalLine{Seq: seq, Op: undoOpReplace, Phase: undoPhaseAborted})
						runItem("failed", pl.dst, rerr.Error())
						opErr = rerr
						status = moveStatusOnErr(replacedFiles + createdFiles)
						for ri := wi + 1; ri < len(wave); ri++ {
							if stagedWave[ri].partial != nil {
								stagedWave[ri].partial.Abort()
							}
						}
						break
					}
					_ = j.recordEntry(undoJournalLine{
						Seq:         seq,
						Op:          undoOpReplace,
						Phase:       undoPhaseRecycled,
						VolumeRoot:  rec.VolumeRoot,
						RecycleInfo: rec.InfoPath,
						RecycleData: rec.DataPath,
					})
					displacedBytes += pl.dstSize
				} else {
					clearReadOnlyIfNeeded(pl.dst)
					if rerr := removeWithLockRetry(nil, pl.dst); rerr != nil {
						partial.Abort()
						_ = j.recordEntry(undoJournalLine{Seq: seq, Op: undoOpReplace, Phase: undoPhaseAborted})
						runItem("failed", pl.dst, rerr.Error())
						opErr = rerr
						status = moveStatusOnErr(replacedFiles + createdFiles)
						for ri := wi + 1; ri < len(wave); ri++ {
							if stagedWave[ri].partial != nil {
								stagedWave[ri].partial.Abort()
							}
						}
						break
					}
				}
				if cerr := commitPartialWithLockRetry(nil, partial, pl.dst, pl.srcInfo.ModTime(), false, nil); cerr != nil {
					runItem("failed", pl.dst, cerr.Error())
					opErr = cerr
					status = moveStatusOnErr(replacedFiles + createdFiles)
					for ri := wi + 1; ri < len(wave); ri++ {
						if stagedWave[ri].partial != nil {
							stagedWave[ri].partial.Abort()
						}
					}
					break
				}
				if pl.srcInfo.Mode().Perm()&0o200 == 0 {
					_ = os.Chmod(pl.dst, pl.srcInfo.Mode().Perm())
				}
				_ = j.recordEntry(undoJournalLine{
					Seq:       seq,
					Op:        undoOpReplace,
					Phase:     undoPhaseDone,
					NewSize:   pl.srcInfo.Size(),
					NewMtime:  formatUndoTime(pl.srcInfo.ModTime()),
					NewSha256: shaHex,
				})
				replacedFiles++
				recordReceiptFile("replaced", pl.src, pl.dst, pl.srcInfo.Size(), shaHex, isVerifiedMode())
				reason := "replaced existing destination"
				if pl.policy == string(ConflictNewer) {
					reason = "replaced older destination"
				}
				runConflictItem("replaced", pl.dst, "", pl.policy, reason)
			} else {
				finalDst := pl.dst
				commitDone := false
				var commitErr error
				for attempt := 0; attempt < 16; attempt++ {
					if werr := j.recordEntry(undoJournalLine{
						Seq:       seq,
						Op:        undoOpCreate,
						Phase:     undoPhaseIntent,
						Src:       pl.src,
						Dst:       finalDst,
						Size:      pl.srcInfo.Size(),
						FileCount: 1,
					}); werr != nil {
						partial.Abort()
						commitErr = werr
						break
					}
					cerr := commitPartialWithLockRetry(nil, partial, finalDst, pl.srcInfo.ModTime(), false, nil)
					if cerr == nil {
						commitDone = true
						break
					}
					_ = j.recordEntry(undoJournalLine{Seq: seq, Op: undoOpCreate, Phase: undoPhaseAborted})
					if errors.Is(cerr, errDestinationExists) && pl.renamed {
						nextCand, rerr := conflictRenamePath(pl.origDst, false, nil)
						if rerr != nil {
							commitErr = rerr
							break
						}
						finalDst = nextCand
						nextSeq++
						seq = nextSeq
						continue
					}
					if errors.Is(cerr, errDestinationExists) && policy == ConflictFail {
						runConflictItem("conflict", finalDst, "", string(ConflictFail), "destination appeared during copy")
						commitErr = conflictError(finalDst, "appeared during copy")
						break
					}
					commitErr = cerr
					break
				}
				if !commitDone {
					if commitErr == nil {
						commitErr = fmt.Errorf("cannot finish %q after repeated rename attempts", pl.origDst)
					}
					if jsonRefusalReason(commitErr) != reasonConflict {
						runItem("failed", finalDst, commitErr.Error())
					}
					opErr = commitErr
					status = moveStatusOnErr(replacedFiles + createdFiles)
					for ri := wi + 1; ri < len(wave); ri++ {
						if stagedWave[ri].partial != nil {
							stagedWave[ri].partial.Abort()
						}
					}
					break
				}
				if pl.srcInfo.Mode().Perm()&0o200 == 0 {
					_ = os.Chmod(finalDst, pl.srcInfo.Mode().Perm())
				}
				_ = j.recordEntry(undoJournalLine{
					Seq:       seq,
					Op:        undoOpCreate,
					Phase:     undoPhaseDone,
					NewSize:   pl.srcInfo.Size(),
					NewMtime:  formatUndoTime(pl.srcInfo.ModTime()),
					NewSha256: shaHex,
				})
				createdFiles++
				recordReceiptFile("copied", pl.src, finalDst, pl.srcInfo.Size(), shaHex, isVerifiedMode())
				if pl.renamed {
					renamedFiles++
					lastRenamedDst = finalDst
					runConflictItem("renamed", pl.origDst, finalDst, string(ConflictRename), "destination existed; wrote numbered copy")
				}
			}
			copiedBytes += pl.srcInfo.Size()
		}
		if opErr != nil || status == "stopped" {
			break
		}
		waveStart = waveEnd
	}

	_ = j.closeFinish(status, replacedFiles+createdFiles, copiedBytes, displacedBytes)
	if isAtomicMode() && (opErr != nil || status == "stopped") {
		excludes.recordOutcome()
		if nextSeq > 0 {
			report := performAtomicRollback(j.runID)
			recordAtomicRollbackOutcome(report, j.runID, storage)
			runNumber("runId", j.runID)
			runData("runId", j.runID)
			runData("conflictPolicy", string(policy))
			if report.RollbackClean {
				clearRunReceiptItems()
				runNumber("replacedFiles", int64(0))
				runNumber("copiedFiles", int64(0))
				runNumber("copiedBytes", int64(0))
				runNumber("alreadyThereFiles", skippedIdentical)
				runData("undoable", false)
				runData("storage", "none")
			} else {
				runNumber("replacedFiles", replacedFiles)
				runNumber("copiedFiles", createdFiles)
				runNumber("copiedBytes", copiedBytes)
				runNumber("alreadyThereFiles", skippedIdentical)
				runData("undoable", canUndo)
				runData("storage", storage)
				if replacedFiles+createdFiles > 0 {
					runArtifact("destination", dstNorm)
				}
			}
		} else {
			runNumber("runId", j.runID)
			runNumber("replacedFiles", int64(0))
			runNumber("copiedFiles", int64(0))
			runNumber("copiedBytes", int64(0))
			runNumber("alreadyThereFiles", skippedIdentical)
			runData("runId", j.runID)
			runData("conflictPolicy", string(policy))
			runData("undoable", false)
			runData("storage", "none")
			recordAtomicRollbackOutcome(atomicRollbackReport{Enabled: true, RolledBack: false, RollbackClean: true}, 0, "none")
		}
		return opErr
	}
	runNumber("runId", j.runID)
	runNumber("replacedFiles", replacedFiles)
	runNumber("copiedFiles", createdFiles)
	runNumber("copiedBytes", copiedBytes)
	runNumber("alreadyThereFiles", skippedIdentical)
	if renamedFiles > 0 {
		runNumber("renamedFiles", renamedFiles)
	}
	if skippedOlder > 0 {
		runNumber("skippedOlderFiles", skippedOlder)
	}
	if skippedTie > 0 {
		runNumber("skippedTieFiles", skippedTie)
	}
	runData("runId", j.runID)
	runData("conflictPolicy", string(policy))
	runData("undoable", canUndo)
	runData("storage", storage)
	excludes.recordOutcome()
	if replacedFiles+createdFiles+createdDirs > 0 {
		artDst := dstNorm
		if isSingleFile && len(plans) == 1 && lastRenamedDst != "" {
			artDst = lastRenamedDst
			runData("destination", lastRenamedDst)
		}
		runArtifact("destination", artDst)
		runUndo(canUndo, storage, j.runID)
	}
	if opErr == nil && status == "completed" {
		recordAtomicSuccess()
	}

	if replacedFiles+createdFiles > 0 {
		if canUndo {
			fmt.Printf("run %d: %d file(s) replaced, %d copied (%d renamed, %s%s), can be undone with: filedo undo %d\n",
				j.runID, replacedFiles, createdFiles, renamedFiles, formatBytesInt64(copiedBytes), exSuffix, j.runID)
		} else {
			fmt.Printf("Completed (permanent, cannot be undone): %d file(s) replaced, %d copied (%d renamed, %s%s)\n",
				replacedFiles, createdFiles, renamedFiles, formatBytesInt64(copiedBytes), exSuffix)
		}
	} else if createdDirs > 0 {
		if canUndo {
			fmt.Printf("run %d: %d folder(s) created%s, can be undone with: filedo undo %d\n",
				j.runID, createdDirs, exSuffix, j.runID)
		} else {
			fmt.Printf("Completed (permanent, cannot be undone): %d folder(s) created%s\n",
				createdDirs, exSuffix)
		}
	}
	return opErr
}

// ---------------------------------------------------------------------------
// undo command (list & restore)
// ---------------------------------------------------------------------------

func handleUndoCommand(args []string, hl *HistoryLogger) error {
	limit := 20
	includeAll := false
	listOnly := false
	var targetRunStr string

	for i := 0; i < len(args); i++ {
		arg := args[i]
		key, val, hasEq := splitFlagToken(arg)
		switch key {
		case "list", "--list":
			listOnly = true
		case "--all", "-a":
			includeAll = true
		case "--limit", "-n":
			v, err := consumeFlagValue(args, &i, key, val, hasEq)
			if err != nil {
				return err
			}
			n, perr := strconv.Atoi(v)
			if perr != nil || n < 1 {
				return exitClassf(10, "--limit expects a positive number, not %q", v)
			}
			limit = n
		case "nohist", "no_history":
		default:
			if strings.HasPrefix(arg, "-") {
				return exitClassf(10, "unknown option %q for undo", arg)
			}
			if targetRunStr != "" {
				return exitClassf(10, "unexpected argument %q; usage: filedo undo [list | <run-id>]", arg)
			}
			targetRunStr = arg
		}
	}

	if targetRunStr == "" || listOnly {
		if isDryRun() {
			return refuseDryRunOnReadOnly("undo list", "listing undoable runs is read-only")
		}
		if err := refusePlanOutUnsupported("undo list"); err != nil {
			beginRun(runActs, "undo-list", "", args)
			return err
		}
		hl.SetCommand("undo", "list", "undo-list")
		beginRun(runActs, "undo-list", "", args)
		restoreModes, rmErr := applyPendingRunModes("undo list")
		if rmErr != nil {
			return rmErr
		}
		defer restoreModes()
		runs, totalHeld, hiddenCount, err := listUndoRuns(limit, includeAll)
		if err != nil {
			return err
		}
		if runs == nil {
			runs = []undoRunSummary{}
		}
		runNumber("runCount", len(runs))
		runNumber("totalHeldBytes", totalHeld)
		runData("runs", runs)
		if len(runs) == 0 {
			if hiddenCount > 0 && !includeAll {
				fmt.Printf("No undoable runs available (%d older undone/lost run(s) hidden; pass --all to view).\n", hiddenCount)
			} else {
				fmt.Println("No undoable runs recorded yet.")
			}
			return nil
		}
		fmt.Printf("Undoable runs (%d, holding %s):\n", len(runs), formatBytesInt64(totalHeld))
		for _, r := range runs {
			fmt.Printf("  run %-4d  %s  %-7s  %d file(s)  %-10s  %-10s  %s\n",
				r.RunID,
				r.CreatedAt.Local().Format("2006-01-02 15:04:05"),
				r.Operation,
				r.Files,
				formatBytesShortInt64(r.HeldBytes),
				r.Availability,
				r.Summary,
			)
		}
		return nil
	}

	runID, err := strconv.ParseInt(targetRunStr, 10, 64)
	if err != nil || runID <= 0 {
		return exitClassf(10, "undo expects a positive run number, not %q", targetRunStr)
	}
	hl.SetCommand("undo", targetRunStr, "undo")
	beginRun(runActs, "undo", targetRunStr, args)
	if err := refusePlanOutUnsupported("undo"); err != nil {
		return err
	}
	restoreModes, rmErr := applyPendingRunModes("undo")
	if rmErr != nil {
		return rmErr
	}
	defer restoreModes()

	reconcileInterruptedUndoRuns()
	st, err := loadUndoRun(runID)
	if err != nil {
		if errors.Is(err, os.ErrNotExist) {
			return exitClassf(11, "run %d was not found", runID)
		}
		return err
	}
	if !st.Header.Undoable {
		return &jsonRefusalError{
			code:   10,
			reason: reasonCannotUndo,
			err:    fmt.Errorf("run %d (%s) is not undoable", runID, st.Header.Operation),
		}
	}
	if st.Undone != nil && st.Undone.Status == "undone" {
		runNumber("runId", runID)
		runNumber("restoredCount", 0)
		runNumber("conflictCount", 0)
		runNumber("lostCount", 0)
		runData("runId", runID)
		runData("alreadyUndone", true)
		fmt.Printf("run %d has already been undone.\n", runID)
		return nil
	}
	if isDryRun() {
		return runUndoDryRun(runID, st)
	}

	res := executeUndoRun(runID, st, map[int64]bool{})

	runNumber("runId", runID)
	runNumber("restoredCount", res.restored)
	runNumber("conflictCount", res.conflicts)
	runNumber("lostCount", res.lost)
	runNumber("failedCount", res.failed)
	runData("runId", runID)
	if len(res.conflictPaths) > 0 {
		runData("conflicts", res.conflictPaths)
	}
	if len(res.lostPaths) > 0 {
		runData("lost", res.lostPaths)
	}

	fmt.Printf("Undo run %d: %d restored, %d conflict(s), %d lost, %d failed\n",
		runID, res.restored, res.conflicts, res.lost, res.failed)
	for _, cp := range res.conflictPaths {
		fmt.Printf("  CONFLICT (existing file kept): %s\n", cp)
	}
	for _, lp := range res.lostPaths {
		fmt.Printf("  LOST (no longer in Recycle Bin): %s\n", lp)
	}

	if res.conflicts > 0 || res.lost > 0 || res.failed > 0 {
		return fmt.Errorf("undo run %d incomplete: %d restored, %d conflict(s), %d lost, %d failed",
			runID, res.restored, res.conflicts, res.lost, res.failed)
	}
	return nil
}

type undoExecOutcome struct {
	restored      int
	conflicts     int
	lost          int
	failed        int
	conflictPaths []string
	lostPaths     []string
	unreverted    []atomicUnrevertedItem
}

func executeUndoRun(runID int64, st *undoRunState, visited map[int64]bool) undoExecOutcome {
	return executeUndoRunWithMode(runID, st, visited, false)
}

func executeUndoRunWithMode(runID int64, st *undoRunState, visited map[int64]bool, atomicRollback bool) undoExecOutcome {
	if visited == nil {
		visited = map[int64]bool{}
	}
	visited[runID] = true

	var res undoExecOutcome
	recordUndoOutcome := func(seq int, ustatus, path, reason string) {
		itemKind := ustatus
		if atomicRollback && (ustatus == "conflict" || ustatus == "lost" || ustatus == "failed") {
			itemKind = "rollback-failed"
		}
		switch ustatus {
		case "restored":
			res.restored++
		case "conflict":
			res.conflicts++
			res.conflictPaths = append(res.conflictPaths, path)
			res.unreverted = append(res.unreverted, atomicUnrevertedItem{Path: path, Status: ustatus, Reason: reason})
			runItem(itemKind, path, reason)
		case "lost":
			res.lost++
			res.lostPaths = append(res.lostPaths, path)
			res.unreverted = append(res.unreverted, atomicUnrevertedItem{Path: path, Status: ustatus, Reason: reason})
			runItem(itemKind, path, reason)
		case "failed":
			res.failed++
			res.unreverted = append(res.unreverted, atomicUnrevertedItem{Path: path, Status: ustatus, Reason: reason})
			runItem(itemKind, path, reason)
		}
	}

	var todo []*undoEntryState
	var undoSamplePaths []string
	for i := len(st.Entries) - 1; i >= 0; i-- {
		e := st.Entries[i]
		if e.Phase == undoPhaseAborted || e.Phase == undoPhaseIntent || e.UndoStatus == "restored" {
			continue
		}
		todo = append(todo, e)
		if len(undoSamplePaths) < 4 {
			if e.Src != "" {
				undoSamplePaths = append(undoSamplePaths, e.Src)
			} else if e.Dst != "" {
				undoSamplePaths = append(undoSamplePaths, e.Dst)
			}
		}
	}

	undoWorkers := workersForPaths(WorkloadWriteModify, undoSamplePaths...)

	type undoStepOutcome struct {
		seq    int
		status string
		path   string
		reason string
	}
	executeUndoSingle := func(e *undoEntryState) undoStepOutcome {
		switch e.Op {
		case undoOpDelete:
			rec := recycleRecord{InfoPath: e.RecycleInfo, DataPath: e.RecycleData, VolumeRoot: e.VolumeRoot}
			if fileExists(e.Src) {
				return undoStepOutcome{e.Seq, "conflict", e.Src, "a file already exists at the original path (kept untouched)"}
			}
			if !undoRecycle.Exists(rec) {
				return undoStepOutcome{e.Seq, "lost", e.Src, "missing from the Windows Recycle Bin"}
			}
			if rerr := restoreRecycleWithLockRetry(nil, rec, e.Src); rerr != nil {
				return undoStepOutcome{e.Seq, "failed", e.Src, rerr.Error()}
			}
			return undoStepOutcome{e.Seq, "restored", e.Src, ""}

		case undoOpReplace:
			_ = os.Remove(e.Dst + fsx.PartialSuffix)
			rec := recycleRecord{InfoPath: e.RecycleInfo, DataPath: e.RecycleData, VolumeRoot: e.VolumeRoot}
			if !undoRecycle.Exists(rec) {
				return undoStepOutcome{e.Seq, "lost", e.Dst, "previous version is no longer in the Windows Recycle Bin"}
			}
			if e.Phase == undoPhaseRecycled || !fileExists(e.Dst) {
				if fileExists(e.Dst) {
					return undoStepOutcome{e.Seq, "conflict", e.Dst, "target already exists"}
				}
				if rerr := restoreRecycleWithLockRetry(nil, rec, e.Dst); rerr != nil {
					return undoStepOutcome{e.Seq, "failed", e.Dst, rerr.Error()}
				}
				return undoStepOutcome{e.Seq, "restored", e.Dst, ""}
			}
			match, merr := fileMatchesExpected(e.Dst, e.NewSize, e.NewMtime, e.NewSha256)
			if merr != nil {
				return undoStepOutcome{e.Seq, "failed", e.Dst, merr.Error()}
			}
			if !match {
				return undoStepOutcome{e.Seq, "conflict", e.Dst, "destination was modified after the replace run (kept untouched)"}
			}
			if err := swapRestoreFromRecycle(rec, e.Dst); err != nil {
				return undoStepOutcome{e.Seq, "failed", e.Dst, err.Error()}
			}
			return undoStepOutcome{e.Seq, "restored", e.Dst, ""}

		case undoOpCreate:
			if !fileExists(e.Dst) {
				return undoStepOutcome{e.Seq, "restored", e.Dst, ""}
			}
			match, merr := fileMatchesExpected(e.Dst, e.NewSize, e.NewMtime, e.NewSha256)
			if merr != nil {
				return undoStepOutcome{e.Seq, "failed", e.Dst, merr.Error()}
			}
			if !match {
				return undoStepOutcome{e.Seq, "conflict", e.Dst, "copied file was modified after the run (kept untouched)"}
			}
			clearReadOnlyIfNeeded(e.Dst)
			if rerr := removeWithLockRetry(nil, e.Dst); rerr != nil {
				return undoStepOutcome{e.Seq, "failed", e.Dst, rerr.Error()}
			}
			return undoStepOutcome{e.Seq, "restored", e.Dst, ""}

		case undoOpMove:
			if fileExists(e.Src) {
				return undoStepOutcome{e.Seq, "conflict", e.Src, "a file already exists at the original path (kept untouched)"}
			}
			if !fileExists(e.Dst) {
				return undoStepOutcome{e.Seq, "lost", e.Dst, "moved file is no longer at its destination"}
			}
			if err := os.MkdirAll(filepath.Dir(e.Src), 0o755); err != nil {
				return undoStepOutcome{e.Seq, "failed", e.Src, err.Error()}
			}
			if rerr := renameNoReplaceWithLockRetry(nil, e.Dst, e.Src); rerr != nil {
				return undoStepOutcome{e.Seq, "failed", e.Src, rerr.Error()}
			}
			return undoStepOutcome{e.Seq, "restored", e.Src, ""}

		case undoOpMoveReplace:
			dstRec := recycleRecord{InfoPath: e.DstRecycleInfo, DataPath: e.DstRecycleData, VolumeRoot: e.DstVolumeRoot}
			if e.Phase == undoPhaseRecycled {
				if dstRec.DataPath != "" {
					if fileExists(e.Dst) {
						return undoStepOutcome{e.Seq, "conflict", e.Dst, "destination already exists"}
					}
					if !undoRecycle.Exists(dstRec) {
						return undoStepOutcome{e.Seq, "lost", e.Dst, "displaced destination file is no longer in the Recycle Bin"}
					}
					if rerr := restoreRecycleWithLockRetry(nil, dstRec, e.Dst); rerr != nil {
						return undoStepOutcome{e.Seq, "failed", e.Dst, rerr.Error()}
					}
				}
				return undoStepOutcome{e.Seq, "restored", e.Dst, ""}
			}
			if fileExists(e.Src) {
				return undoStepOutcome{e.Seq, "conflict", e.Src, "a file already exists at the original path (kept untouched)"}
			}
			if !fileExists(e.Dst) {
				return undoStepOutcome{e.Seq, "lost", e.Dst, "moved file is no longer at its destination"}
			}
			if err := os.MkdirAll(filepath.Dir(e.Src), 0o755); err != nil {
				return undoStepOutcome{e.Seq, "failed", e.Src, err.Error()}
			}
			if rerr := renameNoReplaceWithLockRetry(nil, e.Dst, e.Src); rerr != nil {
				return undoStepOutcome{e.Seq, "failed", e.Src, rerr.Error()}
			}
			if dstRec.DataPath != "" {
				if !undoRecycle.Exists(dstRec) {
					return undoStepOutcome{e.Seq, "lost", e.Dst, "moved file restored, but displaced destination is no longer in the Recycle Bin"}
				}
				if rerr := restoreRecycleWithLockRetry(nil, dstRec, e.Dst); rerr != nil {
					return undoStepOutcome{e.Seq, "failed", e.Dst, rerr.Error()}
				}
			}
			return undoStepOutcome{e.Seq, "restored", e.Src, ""}

		case undoOpMoveCross:
			srcRec := recycleRecord{InfoPath: e.RecycleInfo, DataPath: e.RecycleData, VolumeRoot: e.VolumeRoot}
			dstRec := recycleRecord{InfoPath: e.DstRecycleInfo, DataPath: e.DstRecycleData, VolumeRoot: e.DstVolumeRoot}
			if e.Phase == undoPhaseRecycled {
				if dstRec.DataPath != "" && !fileExists(e.Dst) {
					if undoRecycle.Exists(dstRec) {
						if rerr := undoRecycle.RestoreFile(dstRec, e.Dst); rerr != nil {
							return undoStepOutcome{e.Seq, "failed", e.Dst, rerr.Error()}
						}
					} else {
						return undoStepOutcome{e.Seq, "lost", e.Dst, "displaced destination is no longer in the Recycle Bin"}
					}
				}
				return undoStepOutcome{e.Seq, "restored", e.Dst, ""}
			}
			if e.Phase == undoPhaseCopied {
				if fileExists(e.Dst) {
					match, merr := fileMatchesExpected(e.Dst, e.NewSize, e.NewMtime, e.NewSha256)
					if merr != nil {
						return undoStepOutcome{e.Seq, "failed", e.Dst, merr.Error()}
					}
					if !match {
						return undoStepOutcome{e.Seq, "conflict", e.Dst, "copied destination was modified after interruption"}
					}
					clearReadOnlyIfNeeded(e.Dst)
					if rerr := removeWithLockRetry(nil, e.Dst); rerr != nil {
						return undoStepOutcome{e.Seq, "failed", e.Dst, rerr.Error()}
					}
				}
				if dstRec.DataPath != "" {
					if !undoRecycle.Exists(dstRec) {
						return undoStepOutcome{e.Seq, "lost", e.Dst, "displaced destination is no longer in the Recycle Bin"}
					}
					if rerr := restoreRecycleWithLockRetry(nil, dstRec, e.Dst); rerr != nil {
						return undoStepOutcome{e.Seq, "failed", e.Dst, rerr.Error()}
					}
				}
				return undoStepOutcome{e.Seq, "restored", e.Src, ""}
			}
			// undoPhaseDone
			if fileExists(e.Src) {
				return undoStepOutcome{e.Seq, "conflict", e.Src, "a file already exists at the original path (kept untouched)"}
			}
			if !undoRecycle.Exists(srcRec) {
				return undoStepOutcome{e.Seq, "lost", e.Src, "original file is no longer in the Windows Recycle Bin"}
			}
			if rerr := restoreRecycleWithLockRetry(nil, srcRec, e.Src); rerr != nil {
				return undoStepOutcome{e.Seq, "failed", e.Src, rerr.Error()}
			}
			if fileExists(e.Dst) {
				match, merr := fileMatchesExpected(e.Dst, e.NewSize, e.NewMtime, e.NewSha256)
				if merr != nil {
					return undoStepOutcome{e.Seq, "failed", e.Dst, merr.Error()}
				}
				if !match {
					return undoStepOutcome{e.Seq, "conflict", e.Dst, "destination was modified after the cross-drive move (kept untouched)"}
				}
				clearReadOnlyIfNeeded(e.Dst)
				if rerr := removeWithLockRetry(nil, e.Dst); rerr != nil {
					return undoStepOutcome{e.Seq, "failed", e.Dst, rerr.Error()}
				}
			}
			if dstRec.DataPath != "" && !fileExists(e.Dst) && undoRecycle.Exists(dstRec) {
				_ = undoRecycle.RestoreFile(dstRec, e.Dst)
			}
			return undoStepOutcome{e.Seq, "restored", e.Src, ""}
		}
		return undoStepOutcome{}
	}

	undoPathsOverlap := func(a, b string) bool {
		if a == "" || b == "" {
			return false
		}
		ca := strings.ToLower(filepath.Clean(a))
		cb := strings.ToLower(filepath.Clean(b))
		if ca == cb {
			return true
		}
		sep := string(os.PathSeparator)
		return strings.HasPrefix(ca, cb+sep) || strings.HasPrefix(cb, ca+sep)
	}

	for idx := 0; idx < len(todo); {
		e := todo[idx]
		if e.Op == undoOpCreateDir {
			info, serr := os.Lstat(e.Dst)
			if errors.Is(serr, os.ErrNotExist) {
				_ = appendUndoLineToRun(st.Path, undoJournalLine{Kind: undoJournalUndoEntry, Seq: e.Seq, UndoStatus: "restored"})
				idx++
				continue
			}
			if serr != nil {
				_ = appendUndoLineToRun(st.Path, undoJournalLine{Kind: undoJournalUndoEntry, Seq: e.Seq, UndoStatus: "failed", Reason: serr.Error()})
				recordUndoOutcome(e.Seq, "failed", e.Dst, serr.Error())
				idx++
				continue
			}
			if !info.IsDir() || isInspectReparseLink(e.Dst, info) {
				reason := "a file now occupies the created folder path"
				if info.IsDir() {
					reason = "a reparse point now occupies the created folder path"
				}
				_ = appendUndoLineToRun(st.Path, undoJournalLine{Kind: undoJournalUndoEntry, Seq: e.Seq, UndoStatus: "conflict", Reason: reason})
				recordUndoOutcome(e.Seq, "conflict", e.Dst, reason)
				idx++
				continue
			}
			if dirIsEmpty(e.Dst) {
				if rerr := removeWithLockRetry(nil, e.Dst); rerr != nil {
					_ = appendUndoLineToRun(st.Path, undoJournalLine{Kind: undoJournalUndoEntry, Seq: e.Seq, UndoStatus: "failed", Reason: rerr.Error()})
					recordUndoOutcome(e.Seq, "failed", e.Dst, rerr.Error())
				} else {
					_ = appendUndoLineToRun(st.Path, undoJournalLine{Kind: undoJournalUndoEntry, Seq: e.Seq, UndoStatus: "restored"})
					if st.Header.Operation == "mkdir" {
						recordUndoOutcome(e.Seq, "restored", e.Dst, "")
					}
				}
			} else {
				_ = appendUndoLineToRun(st.Path, undoJournalLine{Kind: undoJournalUndoEntry, Seq: e.Seq, UndoStatus: "restored", Reason: "kept non-empty directory"})
			}
			idx++
			continue
		}
		if e.Op == undoOpChildRun {
			if e.ChildRunID <= 0 || visited[e.ChildRunID] {
				_ = appendUndoLineToRun(st.Path, undoJournalLine{Kind: undoJournalUndoEntry, Seq: e.Seq, UndoStatus: "restored"})
				idx++
				continue
			}
			childLabel := fmt.Sprintf("run %d", e.ChildRunID)
			childSt, cerr := loadUndoRun(e.ChildRunID)
			if cerr != nil {
				if errors.Is(cerr, os.ErrNotExist) {
					_ = appendUndoLineToRun(st.Path, undoJournalLine{Kind: undoJournalUndoEntry, Seq: e.Seq, UndoStatus: "lost", Reason: "child undo run was not found"})
					recordUndoOutcome(e.Seq, "lost", childLabel, "child undo run was not found")
				} else {
					_ = appendUndoLineToRun(st.Path, undoJournalLine{Kind: undoJournalUndoEntry, Seq: e.Seq, UndoStatus: "failed", Reason: cerr.Error()})
					recordUndoOutcome(e.Seq, "failed", childLabel, cerr.Error())
				}
				idx++
				continue
			}
			if !childSt.Header.Undoable {
				_ = appendUndoLineToRun(st.Path, undoJournalLine{Kind: undoJournalUndoEntry, Seq: e.Seq, UndoStatus: "failed", Reason: "child run is not undoable"})
				recordUndoOutcome(e.Seq, "failed", childLabel, "child run is not undoable")
				idx++
				continue
			}
			if childSt.Undone != nil && childSt.Undone.Status == "undone" {
				_ = appendUndoLineToRun(st.Path, undoJournalLine{Kind: undoJournalUndoEntry, Seq: e.Seq, UndoStatus: "restored"})
				idx++
				continue
			}
			childRes := executeUndoRunWithMode(e.ChildRunID, childSt, visited, atomicRollback)
			res.restored += childRes.restored
			res.conflicts += childRes.conflicts
			res.lost += childRes.lost
			res.failed += childRes.failed
			res.conflictPaths = append(res.conflictPaths, childRes.conflictPaths...)
			res.lostPaths = append(res.lostPaths, childRes.lostPaths...)
			res.unreverted = append(res.unreverted, childRes.unreverted...)
			childStatus := "restored"
			childReason := ""
			if childRes.conflicts > 0 {
				childStatus = "conflict"
				childReason = fmt.Sprintf("%d conflict(s) in child run %d", childRes.conflicts, e.ChildRunID)
			} else if childRes.lost > 0 {
				childStatus = "lost"
				childReason = fmt.Sprintf("%d lost item(s) in child run %d", childRes.lost, e.ChildRunID)
			} else if childRes.failed > 0 {
				childStatus = "failed"
				childReason = fmt.Sprintf("%d failed item(s) in child run %d", childRes.failed, e.ChildRunID)
			}
			_ = appendUndoLineToRun(st.Path, undoJournalLine{Kind: undoJournalUndoEntry, Seq: e.Seq, UndoStatus: childStatus, Reason: childReason})
			idx++
			continue
		}
		if e.Op == undoOpDeleteDir {
			rec := recycleRecord{InfoPath: e.RecycleInfo, DataPath: e.RecycleData, VolumeRoot: e.VolumeRoot}
			if !undoRecycle.Exists(rec) {
				_ = appendUndoLineToRun(st.Path, undoJournalLine{Kind: undoJournalUndoEntry, Seq: e.Seq, UndoStatus: "lost", Reason: "folder is no longer in the Windows Recycle Bin"})
				recordUndoOutcome(e.Seq, "lost", e.Src, "folder is no longer in the Windows Recycle Bin")
				idx++
				continue
			}
			info, serr := os.Lstat(e.Src)
			if errors.Is(serr, os.ErrNotExist) {
				if rerr := restoreRecycleWithLockRetry(nil, rec, e.Src); rerr != nil {
					_ = appendUndoLineToRun(st.Path, undoJournalLine{Kind: undoJournalUndoEntry, Seq: e.Seq, UndoStatus: "failed", Reason: rerr.Error()})
					recordUndoOutcome(e.Seq, "failed", e.Src, rerr.Error())
				} else {
					_ = appendUndoLineToRun(st.Path, undoJournalLine{Kind: undoJournalUndoEntry, Seq: e.Seq, UndoStatus: "restored"})
					recordUndoOutcome(e.Seq, "restored", e.Src, "")
				}
				idx++
				continue
			}
			if serr != nil {
				_ = appendUndoLineToRun(st.Path, undoJournalLine{Kind: undoJournalUndoEntry, Seq: e.Seq, UndoStatus: "failed", Reason: serr.Error()})
				recordUndoOutcome(e.Seq, "failed", e.Src, serr.Error())
				idx++
				continue
			}
			if !info.IsDir() {
				_ = appendUndoLineToRun(st.Path, undoJournalLine{Kind: undoJournalUndoEntry, Seq: e.Seq, UndoStatus: "conflict", Reason: "a file now occupies the original folder path"})
				recordUndoOutcome(e.Seq, "conflict", e.Src, "a file now occupies the original folder path")
				idx++
				continue
			}
			recordMergeItem := func(kind, path, reason string) {
				if kind == "conflict" || kind == "failed" {
					res.unreverted = append(res.unreverted, atomicUnrevertedItem{Path: path, Status: kind, Reason: reason})
					if atomicRollback {
						runItem("rollback-failed", path, reason)
						return
					}
				}
				runItem(kind, path, reason)
			}
			dirRestored, dirConflicts, dirFails := mergeRestoreRecycledDir(rec.DataPath, e.Src, recordMergeItem)
			res.restored += dirRestored
			res.conflicts += dirConflicts
			res.failed += dirFails
			if dirConflicts == 0 && dirFails == 0 {
				_ = removeEmptyTree(rec.DataPath)
				_ = undoRecycle.RemoveMetadata(rec)
				_ = appendUndoLineToRun(st.Path, undoJournalLine{
					Kind:       undoJournalUndoEntry,
					Seq:        e.Seq,
					UndoStatus: "restored",
				})
			} else {
				_ = appendUndoLineToRun(st.Path, undoJournalLine{
					Kind:       undoJournalUndoEntry,
					Seq:        e.Seq,
					UndoStatus: "conflict",
					Reason:     fmt.Sprintf("%d conflict(s) while merging restored folder", dirConflicts),
				})
			}
			idx++
			continue
		}

		waveEnd := idx + 1
		if undoWorkers > 1 {
			var wavePaths []string
			if e.Src != "" {
				wavePaths = append(wavePaths, e.Src)
			}
			if e.Dst != "" {
				wavePaths = append(wavePaths, e.Dst)
			}
			for waveEnd < len(todo) && waveEnd-idx < undoWorkers {
				cand := todo[waveEnd]
				if cand.Op == undoOpDeleteDir || cand.Op == undoOpCreateDir || cand.Op == undoOpChildRun || cand.IsDir {
					break
				}
				conflict := false
				for _, wp := range wavePaths {
					if undoPathsOverlap(cand.Src, wp) || undoPathsOverlap(cand.Dst, wp) {
						conflict = true
						break
					}
				}
				if conflict {
					break
				}
				if cand.Src != "" {
					wavePaths = append(wavePaths, cand.Src)
				}
				if cand.Dst != "" {
					wavePaths = append(wavePaths, cand.Dst)
				}
				waveEnd++
			}
		}

		wave := todo[idx:waveEnd]
		outcomes := make([]undoStepOutcome, len(wave))
		parallelForEach(undoWorkers, wave, nil, func(i int, entry *undoEntryState) {
			outcomes[i] = executeUndoSingle(entry)
		})

		lines := make([]undoJournalLine, 0, len(outcomes))
		for _, out := range outcomes {
			if out.status == "" {
				continue
			}
			lines = append(lines, undoJournalLine{
				Kind:       undoJournalUndoEntry,
				Seq:        out.seq,
				UndoStatus: out.status,
				Reason:     out.reason,
			})
			recordUndoOutcome(out.seq, out.status, out.path, out.reason)
		}
		_ = appendUndoLinesToRun(st.Path, lines)
		idx = waveEnd
	}

	undoStatus := "undone"
	if res.conflicts > 0 || res.lost > 0 || res.failed > 0 {
		undoStatus = "undone_partial"
	}
	_ = appendUndoLineToRun(st.Path, undoJournalLine{
		Kind:      undoJournalUndoDone,
		UndoneAt:  time.Now(),
		Status:    undoStatus,
		Restored:  res.restored,
		Conflicts: res.conflicts,
		Lost:      res.lost,
		Failed:    res.failed,
	})
	return res
}

func swapRestoreFromRecycle(rec recycleRecord, dst string) error {
	clearReadOnlyIfNeeded(dst)
	swapPath := fmt.Sprintf("%s.filedo-undo-%d", dst, time.Now().UnixNano())
	if err := fsx.RenameNoReplace(dst, swapPath); err != nil {
		return err
	}
	if err := fsx.RenameNoReplace(rec.DataPath, dst); err != nil {
		_ = fsx.RenameNoReplace(swapPath, dst)
		return err
	}
	_ = os.Remove(swapPath)
	_ = undoRecycle.RemoveMetadata(rec)
	undoRecycle.NotifyChange(dst)
	return nil
}

func mergeRestoreRecycledDir(srcDir, dstDir string, recordItem func(kind, path, reason string)) (restored, conflicts, failed int) {
	entries, err := os.ReadDir(srcDir)
	if err != nil {
		recordItem("failed", dstDir, err.Error())
		return 0, 0, 1
	}

	type mergeResult struct {
		restored  int
		conflicts int
		failed    int
		itemKind  string
		itemPath  string
		itemMsg   string
	}
	workers := workersForPaths(WorkloadWriteModify, dstDir)
	results := make([]mergeResult, len(entries))
	var subdirIdxs []int

	// First inspect entries; handle directories sequentially (recursively) and files in parallel.
	type leafTask struct {
		idx int
		s   string
		d   string
	}
	var leaves []leafTask

	for i, e := range entries {
		s := filepath.Join(srcDir, e.Name())
		d := filepath.Join(dstDir, e.Name())
		sInfo, serr := os.Lstat(s)
		if serr != nil {
			results[i] = mergeResult{failed: 1, itemKind: "failed", itemPath: d, itemMsg: serr.Error()}
			continue
		}
		dInfo, derr := os.Lstat(d)
		if errors.Is(derr, os.ErrNotExist) {
			if sInfo.IsDir() {
				if rerr := fsx.RenameNoReplace(s, d); rerr != nil {
					results[i] = mergeResult{failed: 1, itemKind: "failed", itemPath: d, itemMsg: rerr.Error()}
					continue
				}
				undoRecycle.NotifyChange(d)
				results[i] = mergeResult{restored: countDirFilesBestEffort(d)}
			} else {
				leaves = append(leaves, leafTask{idx: i, s: s, d: d})
			}
			continue
		}
		if derr != nil {
			results[i] = mergeResult{failed: 1, itemKind: "failed", itemPath: d, itemMsg: derr.Error()}
			continue
		}
		if sInfo.IsDir() && dInfo.IsDir() {
			subdirIdxs = append(subdirIdxs, i)
			continue
		}
		results[i] = mergeResult{conflicts: 1, itemKind: "conflict", itemPath: d, itemMsg: "a file already exists at the original path (kept untouched)"}
	}

	if len(leaves) > 0 {
		parallelForEach(workers, leaves, nil, func(_ int, lt leafTask) {
			if rerr := fsx.RenameNoReplace(lt.s, lt.d); rerr != nil {
				results[lt.idx] = mergeResult{failed: 1, itemKind: "failed", itemPath: lt.d, itemMsg: rerr.Error()}
				return
			}
			undoRecycle.NotifyChange(lt.d)
			results[lt.idx] = mergeResult{restored: 1}
		})
	}

	for _, i := range subdirIdxs {
		s := filepath.Join(srcDir, entries[i].Name())
		d := filepath.Join(dstDir, entries[i].Name())
		r, c, f := mergeRestoreRecycledDir(s, d, recordItem)
		results[i] = mergeResult{restored: r, conflicts: c, failed: f}
		_ = os.Remove(s)
	}

	for _, r := range results {
		restored += r.restored
		conflicts += r.conflicts
		failed += r.failed
		if r.itemKind != "" {
			recordItem(r.itemKind, r.itemPath, r.itemMsg)
		}
	}
	return restored, conflicts, failed
}

func countDirFilesBestEffort(dir string) int {
	n := 0
	_ = filepath.Walk(dir, func(_ string, info os.FileInfo, err error) error {
		if err == nil && info != nil && !info.IsDir() {
			n++
		}
		return nil
	})
	if n == 0 {
		return 1
	}
	return n
}
