//go:build windows

package main

import (
	"errors"
	"fmt"
	"io/fs"
	"os"
	"path/filepath"
	"sort"
	"strings"

	"filedo/fsx"

	"golang.org/x/sys/windows"
)

// All-or-nothing transactional `--atomic` mode (FILEDO-0322).
//
// When `--atomic` is active, mutating operations perform up-front pre-flight
// checks (target accessibility, exclusive/delete lock probes, destination free
// space, and Recycle Bin feasibility) and automatically roll back any already-
// applied changes in reverse order if a later item fails or the run is stopped.
// Irreversible operations (such as `wipe` or `--permanent`) refuse `--atomic`
// up front instead of promising a rollback they cannot keep.

// AtomicOptions carries per-dispatch transactional execution settings.
type AtomicOptions struct {
	Atomic             bool
	Explicit           bool
	InheritedFromBatch bool
}

var currentAtomic AtomicOptions

func activeAtomic() AtomicOptions { return currentAtomic }

func isAtomicMode() bool { return currentAtomic.Atomic }

func setActiveAtomic(o AtomicOptions) AtomicOptions {
	prev := currentAtomic
	currentAtomic = o
	return prev
}

// atomicSkipPreflightProbe is a deterministic test seam that bypasses the
// up-front Windows CreateFile lock probe and free-space preflight so unit
// tests can exercise mid-run failure and automatic rollback directly.
var atomicSkipPreflightProbe bool

// atomicUnrevertedItem records a path that could not be reverted during an
// atomic rollback (for example because it was locked or purged externally).
type atomicUnrevertedItem struct {
	Path   string `json:"path"`
	Status string `json:"status"`
	Reason string `json:"reason,omitempty"`
}

// atomicRollbackReport is attached under `data.atomic` in the `--json`
// machine-readable answer whenever `--atomic` is active.
type atomicRollbackReport struct {
	Enabled         bool                   `json:"enabled"`
	PreflightFailed bool                   `json:"preflightFailed,omitempty"`
	RolledBack      bool                   `json:"rolledBack"`
	RollbackClean   bool                   `json:"rollbackClean"`
	RevertedItems   int                    `json:"revertedItems,omitempty"`
	UnrevertedCount int                    `json:"unrevertedCount,omitempty"`
	Unreverted      []atomicUnrevertedItem `json:"unreverted,omitempty"`
}

// extractAtomicFlags strips `--atomic` / `-atomic` (bare or `=true/1/false/0`,
// stopping at `--`) from args and returns the remaining arguments.
func extractAtomicFlags(args []string) (filtered []string, opts AtomicOptions, err error) {
	filtered = make([]string, 0, len(args))
	endOpts := false
	for _, arg := range args {
		if !endOpts && arg == "--" {
			endOpts = true
			filtered = append(filtered, arg)
			continue
		}
		if !endOpts {
			key, val, hasEq := splitFlagToken(arg)
			if key == "--atomic" || key == "-atomic" {
				opts.Explicit = true
				if hasEq {
					switch strings.ToLower(strings.TrimSpace(val)) {
					case "true", "1":
						opts.Atomic = true
					case "false", "0":
						opts.Atomic = false
					default:
						return nil, AtomicOptions{}, &jsonRefusalError{
							code:   10,
							reason: reasonBadArgument,
							err:    fmt.Errorf("%s takes true or false, not %q", key, val),
						}
					}
				} else {
					opts.Atomic = true
				}
				continue
			}
		}
		filtered = append(filtered, arg)
	}
	return filtered, opts, nil
}

func isAtomicRedactionSafeFlag(lowerTok string) bool {
	key, _, _ := splitFlagToken(lowerTok)
	return key == "--atomic" || key == "-atomic"
}

func refuseAtomicIrreversible(verb, why string) error {
	msg := fmt.Sprintf("--atomic is not supported for %s", verb)
	if strings.TrimSpace(why) != "" {
		msg = fmt.Sprintf("%s: %s", msg, why)
	}
	return &jsonRefusalError{
		code:   10,
		reason: reasonCannotUndo,
		err:    errors.New(msg),
	}
}

func refuseAtomicWithPermanent(verb string) error {
	if !isAtomicMode() {
		return nil
	}
	return &jsonRefusalError{
		code:   10,
		reason: reasonCannotUndo,
		err:    fmt.Errorf("--atomic cannot be combined with --permanent or --no-undo on %s: permanent deletions cannot be rolled back", verb),
	}
}

func refuseAtomicOnReadOnly(verb, why string) error {
	if !isAtomicMode() || activeAtomic().InheritedFromBatch {
		return nil
	}
	msg := fmt.Sprintf("--atomic does not apply to %s", verb)
	if strings.TrimSpace(why) != "" {
		msg = fmt.Sprintf("%s: %s", msg, why)
	}
	return &jsonRefusalError{
		code:   10,
		reason: reasonBadArgument,
		err:    errors.New(msg),
	}
}

// probeAtomicFileLock verifies up front that path exists, is accessible, and is
// not exclusively locked (or held open without FILE_SHARE_DELETE when
// needDelete is true). Honors `--retry-locked` and surfaces Restart Manager
// holder diagnostics via withLockRetry.
func probeAtomicFileLock(path string, needDelete bool) error {
	if atomicSkipPreflightProbe {
		return nil
	}
	info, lerr := os.Lstat(path)
	if lerr != nil {
		return preRunError(fmt.Errorf("atomic preflight failed for %q: %w", path, lerr))
	}
	p16, perr := windows.UTF16PtrFromString(path)
	if perr != nil {
		return perr
	}
	access := uint32(windows.GENERIC_READ)
	if needDelete {
		access |= windows.DELETE
	}
	shareMode := uint32(windows.FILE_SHARE_READ | windows.FILE_SHARE_WRITE | windows.FILE_SHARE_DELETE)
	flags := uint32(windows.FILE_FLAG_OPEN_REPARSE_POINT)
	if info.IsDir() {
		flags |= windows.FILE_FLAG_BACKUP_SEMANTICS
	}
	return withLockRetry(nil, path, func() error {
		h, cerr := windows.CreateFile(p16, access, shareMode, nil, windows.OPEN_EXISTING, flags, 0)
		if cerr != nil {
			return &os.PathError{Op: "open", Path: path, Err: cerr}
		}
		_ = windows.CloseHandle(h)
		return nil
	})
}

func probeAtomicDirLocks(root string, needDelete bool) error {
	if atomicSkipPreflightProbe {
		return nil
	}
	if err := probeAtomicFileLock(root, needDelete); err != nil {
		return err
	}
	return fsx.WalkDir(root, func(p string, d fs.DirEntry, werr error) error {
		if !needDelete && leaveOutWindowsOwn(root, p) {
			if d == nil || d.IsDir() {
				return filepath.SkipDir
			}
			return nil
		}
		if werr != nil {
			return werr
		}
		if runStopRequested() {
			return errRunStopped
		}
		info, lerr := os.Lstat(p)
		if lerr != nil {
			return lerr
		}
		if isInspectReparseLink(p, info) {
			if info.IsDir() {
				return filepath.SkipDir
			}
			return nil
		}
		if info.IsDir() {
			return nil
		}
		return probeAtomicFileLock(p, needDelete)
	})
}

func nearestExistingDirForSpace(dir string) string {
	cur := filepath.Clean(dir)
	if abs, err := fsx.Abs(cur); err == nil {
		cur = abs
	}
	for cur != "" {
		if info, err := os.Stat(cur); err == nil && info.IsDir() {
			return cur
		}
		parent := filepath.Dir(cur)
		if parent == cur {
			break
		}
		cur = parent
	}
	return dir
}

func checkAtomicDestSpace(byDir map[string]int64) error {
	if atomicSkipPreflightProbe || len(byDir) == 0 {
		return nil
	}
	byExisting := make(map[string]int64)
	for dir, need := range byDir {
		if need <= 0 || strings.TrimSpace(dir) == "" {
			continue
		}
		ex := nearestExistingDirForSpace(dir)
		byExisting[strings.ToLower(ex)] += need
	}
	if len(byExisting) == 0 {
		return nil
	}
	dirs := make([]string, 0, len(byExisting))
	for d := range byExisting {
		dirs = append(dirs, d)
	}
	sort.Strings(dirs)
	for _, dir := range dirs {
		need := byExisting[dir]
		if need <= 0 {
			continue
		}
		free, err := fdsecFreeSpaceFor(dir)
		if err != nil {
			continue
		}
		if free < need {
			return withReason(
				exitClassf(13, "destination %q has %s free, need %s for atomic operation",
					dir, formatBytesInt64(free), formatBytesInt64(need)),
				reasonVolumeFull,
				nil,
			)
		}
	}
	return nil
}

func preflightAtomicPlainCopy(verb, sourcePath, targetPath string) error {
	if !isAtomicMode() || atomicSkipPreflightProbe {
		return nil
	}
	srcNorm, err := normalizeInspectTarget(sourcePath)
	if err != nil {
		return err
	}
	dstNorm, err := normalizeInspectTarget(targetPath)
	if err != nil {
		return err
	}
	srcInfo, err := statWithTimeout(srcNorm, FileOperationTimeout)
	if err != nil {
		return preRunError(fmt.Errorf("source path is not accessible: %s: %w", srcNorm, err))
	}
	if !srcInfo.IsDir() {
		if copyExcludes.matchesFile(srcInfo.Name(), srcInfo.Name()) {
			return nil
		}
		resolvedDst, serr := singleFileTarget(verb, srcNorm, dstNorm)
		if serr != nil {
			return serr
		}
		v, verr := skipDecision(srcInfo, resolvedDst)
		if verr != nil {
			return verr
		}
		if v == copyNeeded || v == copyReplaceEmpty {
			if err := probeAtomicFileLock(srcNorm, false); err != nil {
				return err
			}
			return checkAtomicDestSpace(map[string]int64{filepath.Dir(resolvedDst): srcInfo.Size()})
		}
		return nil
	}

	var totalBytes int64
	var collisions caseCollisionIndex
	err = copyTreeWalk(srcNorm, func(path string, info os.FileInfo, werr error) error {
		if runStopRequested() {
			return errRunStopped
		}
		if werr != nil {
			return werr
		}
		if info == nil {
			timeoutInfo, serr := statWithTimeout(path, FileOperationTimeout)
			if serr != nil {
				return serr
			}
			info = timeoutInfo
		}
		rel, rerr := fsx.Rel(srcNorm, path)
		if rerr != nil {
			return rerr
		}
		if info.IsDir() {
			if copyExcludes.matchesDir(info.Name(), rel) {
				return filepath.SkipDir
			}
		} else {
			if copyExcludes.matchesFile(info.Name(), rel) {
				return nil
			}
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
			return nil
		}
		if !info.Mode().IsRegular() || isPartialName(info.Name()) {
			return nil
		}
		dst := fsx.Under(dstNorm, rel)
		v, verr := skipDecision(info, dst)
		if verr != nil {
			return verr
		}
		if v == copyNeeded || v == copyReplaceEmpty {
			if perr := probeAtomicFileLock(path, false); perr != nil {
				return perr
			}
			totalBytes += info.Size()
		}
		return nil
	})
	if err != nil {
		return err
	}
	if totalBytes > 0 {
		return checkAtomicDestSpace(map[string]int64{dstNorm: totalBytes})
	}
	return nil
}

func recordAtomicPreflightFailure(path string, err error) {
	if !isAtomicMode() {
		return
	}
	runData("atomic", atomicRollbackReport{
		Enabled:         true,
		PreflightFailed: true,
		RolledBack:      false,
		RollbackClean:   true,
	})
	runData("artifactsRemaining", false)
	if path != "" && err != nil {
		runItem("failed", path, err.Error())
	}
}

func performAtomicRollback(runID int64) atomicRollbackReport {
	if runID <= 0 {
		return atomicRollbackReport{
			Enabled:       true,
			RolledBack:    false,
			RollbackClean: true,
		}
	}
	st, err := loadUndoRun(runID)
	if err != nil {
		reason := fmt.Sprintf("cannot load undo journal for run %d: %v", runID, err)
		runItem("rollback-failed", fmt.Sprintf("run %d", runID), reason)
		return atomicRollbackReport{
			Enabled:         true,
			RolledBack:      true,
			RollbackClean:   false,
			UnrevertedCount: 1,
			Unreverted: []atomicUnrevertedItem{{
				Path:   fmt.Sprintf("run %d", runID),
				Status: "failed",
				Reason: reason,
			}},
		}
	}
	// A stop is often why the rollback runs: the restore must not obey it, or
	// its content checks give up and leave the batch half applied.
	if h := globalInterruptHandler; h != nil && h.interrupted.Swap(false) {
		defer h.interrupted.Store(true)
	}
	res := executeUndoRunWithMode(runID, st, map[int64]bool{}, true)
	clean := res.conflicts == 0 && res.lost == 0 && res.failed == 0 && len(res.unreverted) == 0
	return atomicRollbackReport{
		Enabled:         true,
		RolledBack:      true,
		RollbackClean:   clean,
		RevertedItems:   res.restored,
		UnrevertedCount: len(res.unreverted),
		Unreverted:      res.unreverted,
	}
}

func recordAtomicRollbackOutcome(report atomicRollbackReport, runID int64, storage string) {
	runData("atomic", report)
	runNumber("atomicRevertedItems", report.RevertedItems)
	runData("artifactsRemaining", !report.RollbackClean)
	if report.RollbackClean {
		clearRunUndo()
		if report.RolledBack {
			fmt.Printf("Atomic rollback complete: %d item(s) reverted cleanly; zero partial changes remain.\n",
				report.RevertedItems)
		} else {
			fmt.Println("Atomic preflight/abort: zero partial changes remain.")
		}
		return
	}
	runNumber("atomicUnrevertedItems", report.UnrevertedCount)
	if runID > 0 {
		if storage == "" {
			storage = "recycle-bin"
		}
		runUndo(true, storage, runID)
		runNext(outcomeNext{
			Retryable:        true,
			SuggestedCommand: fmt.Sprintf("filedo undo %d", runID),
			Hint:             "Close any program holding the un-reverted item(s) and retry undo.",
		})
	}
	fmt.Printf("ATOMIC ROLLBACK INCOMPLETE: %d item(s) could not be reverted:\n", report.UnrevertedCount)
	for _, u := range report.Unreverted {
		fmt.Printf("  [%s] %s (%s)\n", u.Status, u.Path, u.Reason)
	}
}

func recordAtomicSuccess() {
	if !isAtomicMode() {
		return
	}
	runData("atomic", atomicRollbackReport{
		Enabled:       true,
		RolledBack:    false,
		RollbackClean: true,
	})
}
