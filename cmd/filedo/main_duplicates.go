package main

import (
	"context"
	"errors"
	"fmt"
	"os"
	"runtime"
	"strings"
	"sync"
	"time"

	"filedo/fileduplicates"
	"filedo/fsx"

	"golang.org/x/term"
)

// maxInlineDuplicateGroups bounds how many duplicate groups appear inline in
// the single-line --json answer; totalGroups and truncated report the full count.
const maxInlineDuplicateGroups = 50

type duplicateGroupJSON struct {
	SizeBytes      int64    `json:"sizeBytes"`
	Hash           string   `json:"hash,omitempty"`
	KeptPath       string   `json:"keptPath"`
	DuplicatePaths []string `json:"duplicatePaths"`
}

type duplicateActionItemJSON struct {
	Action              string `json:"action"`
	Path                string `json:"path"`
	Destination         string `json:"destination,omitempty"`
	OriginalDestination string `json:"originalDestination,omitempty"`
	Policy              string `json:"policy,omitempty"`
	SizeBytes           int64  `json:"sizeBytes"`
}

type duplicateSkippedItemJSON struct {
	Path        string `json:"path"`
	Destination string `json:"destination,omitempty"`
	Policy      string `json:"policy,omitempty"`
	Reason      string `json:"reason"`
}

type duplicateFailedItemJSON struct {
	Path   string `json:"path"`
	Reason string `json:"reason"`
}

func duplicateActionName(a fileduplicates.DuplicateAction) string {
	switch a {
	case fileduplicates.DeleteAction:
		return "delete"
	case fileduplicates.MoveAction:
		return "move"
	case fileduplicates.ArchiveDeleteAction:
		return "archive-delete"
	default:
		return "scan"
	}
}

// configureDuplicateRun tells the duplicate finder what only this process
// knows: whether a person can answer its prompts, and how a stop arrives.
//
// A person can answer when stdin is a console and the caller did not start
// us with a machine stop channel (the GUI's --stop-file): a run like that
// has nobody at the keyboard, so a deleting run needs -y or is refused before
// it touches anything (DUP-03). The stop is the one stop model every verb
// obeys - Ctrl+C and the stop file both end the scan and the delete/move
// phase (DUP-07).
func configureDuplicateRun(o *fileduplicates.DuplicateOptions) {
	if d := activeDryRun(); d.DryRun {
		o.DryRun = true
	}
	if d := activeDryRun(); d.PlanOut != "" && o.PlanOutPath == "" {
		o.PlanOutPath = d.PlanOut
	}
	o.Interactive = term.IsTerminal(int(os.Stdin.Fd())) && !machineStopChannel && !jsonOutputMode
	if globalInterruptHandler != nil {
		o.Context = guardBudgetContext(globalInterruptHandler.Context())
	} else if guardTimeBudgetArmed() {
		o.Context = guardBudgetContext(context.Background())
	}
	o.Stop = guardBudgetStop()
	o.IsOnlineOnly = isOnlineOnly
	if isBackgroundMode() {
		o.WorkerCount = 1
	} else if isTurboMode() {
		o.WorkerCount = clampWorkers(runtime.NumCPU()*2, 4, 32)
	}
}

// recordDuplicateOutcome puts what the duplicate run found and acted on into
// result.numbers and result.data (FILEDO-0314).
func recordDuplicateOutcome(result *fileduplicates.DuplicateResult, options fileduplicates.DuplicateOptions) {
	recordDuplicateOutcomeWithUndo(result, options, 0, false, "none")
}

func computeDuplicateDryRunUndo(result *fileduplicates.DuplicateResult, options fileduplicates.DuplicateOptions) (bool, string, string) {
	if options.Permanent || options.Action == fileduplicates.NoAction {
		return false, "none", ""
	}
	byVol := make(map[string]int64)
	for _, g := range result.OrderedGroups {
		if len(g) < 2 {
			continue
		}
		for _, v := range g[1:] {
			if options.Action == fileduplicates.MoveAction && sameVolumePath(v.Path, options.TargetDir) {
				continue
			}
			volRoot, _ := volumeRootForUndoPath(v.Path)
			byVol[volRoot] += v.Size
		}
	}
	if len(byVol) == 0 {
		if options.Action == fileduplicates.MoveAction {
			return true, "in-place", ""
		}
		return true, "recycle-bin", ""
	}
	ok, reason, err := checkRecyclePreflight(byVol)
	if err != nil {
		return false, "none", err.Error()
	}
	if !ok {
		return false, "none", reason
	}
	return true, "recycle-bin", ""
}

func recordDuplicateOutcomeWithUndo(result *fileduplicates.DuplicateResult, options fileduplicates.DuplicateOptions, runID int64, undoable bool, undoStorage string) {
	if result == nil {
		return
	}
	minSize := result.MinFileSize
	if minSize <= 0 {
		minSize = fileduplicates.MIN_DUPLICATE_FILE_SIZE
	}
	runNumber("filesScanned", result.TotalFiles)
	runNumber("minFileSizeBytes", minSize)
	runNumber("filesTooSmall", result.TooSmall)
	if result.Unreadable > 0 {
		runNumber("unreadable", result.Unreadable)
	}
	runNumber("duplicateGroups", result.DuplicateGroups)
	runNumber("duplicateFiles", result.DuplicateFiles)
	runNumber("duplicateBytes", result.DuplicateSize)

	ordered := result.OrderedGroups
	totalGroups := len(ordered)
	limit := totalGroups
	truncated := false
	if limit > maxInlineDuplicateGroups {
		limit = maxInlineDuplicateGroups
		truncated = true
	}
	groups := make([]duplicateGroupJSON, 0, limit)
	keptOriginals := make([]string, 0, limit)
	for i := 0; i < limit; i++ {
		g := ordered[i]
		if len(g) < 2 {
			continue
		}
		dups := make([]string, 0, len(g)-1)
		for _, f := range g[1:] {
			dups = append(dups, f.Path)
		}
		keptOriginals = append(keptOriginals, g[0].Path)
		groups = append(groups, duplicateGroupJSON{
			SizeBytes:      g[0].Size,
			Hash:           g[0].FullHash,
			KeptPath:       g[0].Path,
			DuplicatePaths: dups,
		})
	}
	runNumber("keptOriginals", totalGroups)

	data := map[string]interface{}{
		"action":           duplicateActionName(options.Action),
		"selectionMode":    options.RuleToken(),
		"minFileSizeBytes": minSize,
		"totalGroups":      totalGroups,
		"truncated":        truncated,
		"keptOriginals":    keptOriginals,
		"groups":           groups,
	}
	if result.RootPath != "" {
		data["rootPath"] = result.RootPath
	}
	if len(result.RootPaths) > 0 {
		data["rootPaths"] = result.RootPaths
	}
	if len(options.PreferDirs) > 0 {
		data["preferDirs"] = options.PreferDirs
	}
	if options.PruneEmptyDirs {
		data["pruneEmptyDirs"] = true
	}
	if options.TargetDir != "" {
		data["targetDir"] = options.TargetDir
	}
	if options.ConflictPolicy != fileduplicates.ConflictDefault {
		data["conflictPolicy"] = string(options.ConflictPolicy)
	}
	if options.OutputFileSpecified && options.OutputPath != "" {
		reportPath := options.OutputPath
		if abs, err := fsx.Abs(options.OutputPath); err == nil {
			reportPath = abs
		}
		runArtifact("report", reportPath)
		if _, serr := os.Stat(reportPath); serr == nil {
			runReportFile(reportPath)
		}
	}
	if options.PlanOutPath != "" {
		if abs, err := fsx.Abs(options.PlanOutPath); err == nil {
			runArtifact("plan", abs)
		} else {
			runArtifact("plan", options.PlanOutPath)
		}
	}

	if options.DryRun {
		dryUndoFeasible, dryUndoStorage, dryUndoReason := computeDuplicateDryRunUndo(result, options)
		data["dryRun"] = true
		data["undoFeasible"] = dryUndoFeasible
		data["undoStorage"] = dryUndoStorage
		if dryUndoReason != "" {
			data["undoReason"] = dryUndoReason
		}
		if !dryUndoFeasible && !options.Permanent && dryUndoReason != "" {
			runNext(outcomeNext{
				AllowOption: "--permanent",
				Hint:        dryUndoReason + "; pass --permanent to proceed without undo.",
			})
		}
		data["requiresConfirmation"] = !options.BatchMode
		if options.Action != fileduplicates.NoAction {
			runNumber("plannedFiles", result.DuplicateFiles)
			runNumber("plannedBytes", result.DuplicateSize)
			if options.Action == fileduplicates.DeleteAction {
				runNumber("plannedFreeBytes", result.DuplicateSize)
			} else if options.Action == fileduplicates.MoveAction {
				runNumber("plannedTransferBytes", result.DuplicateSize)
			} else if options.Action == fileduplicates.ArchiveDeleteAction {
				runNumber("plannedFreeBytes", result.DuplicateSize)
				runNumber("plannedTransferBytes", result.DuplicateSize)
				data["sealed"] = options.ArchiveSealed
				data["archiveVerified"] = false
				if result.Actions.Archive.Path != "" {
					data["archivePath"] = result.Actions.Archive.Path
				}
			}
		}
	}
	a := result.Actions
	hadAction := options.Action != fileduplicates.NoAction || a.Deleted+a.Moved+a.Skipped+a.Refused+a.Failed > 0 || a.Archive.Path != "" || len(a.RemainingPaths) > 0
	if hadAction {
		runNumber("deleted", a.Deleted)
		runNumber("moved", a.Moved)
		if a.Replaced > 0 {
			runNumber("replacedFiles", a.Replaced)
		}
		if a.Renamed > 0 {
			runNumber("renamedFiles", a.Renamed)
		}
		if a.Kept > 0 {
			runNumber("keptFiles", a.Kept)
		}
		if a.SkippedOlder > 0 {
			runNumber("skippedOlderFiles", a.SkippedOlder)
		}
		if a.SkippedTie > 0 {
			runNumber("skippedTieFiles", a.SkippedTie)
		}
		runNumber("skipped", a.Skipped)
		runNumber("refused", a.Refused)
		runNumber("failed", a.Failed)
		runNumber("freedBytes", a.FreedBytes)
		remainingTotal := a.Failed + a.Refused + len(a.RemainingPaths)
		runNumber("remainingFiles", remainingTotal)
		data["artifactsRemaining"] = remainingTotal > 0
		if options.PruneEmptyDirs || len(a.RemovedEmptyDirs) > 0 {
			runNumber("emptyDirsRemoved", len(a.RemovedEmptyDirs))
			data["emptyDirsRemoved"] = len(a.RemovedEmptyDirs)
			if len(a.RemovedEmptyDirs) > 0 {
				data["removedEmptyDirs"] = a.RemovedEmptyDirs
			}
		}
		if options.Action == fileduplicates.ArchiveDeleteAction || a.Archive.Path != "" {
			data["sealed"] = options.ArchiveSealed || a.Archive.Sealed
			data["archiveVerified"] = a.Archive.Verified
			if a.Archive.Path != "" {
				data["archivePath"] = a.Archive.Path
				data["archivedFiles"] = a.Archive.FileCount
				data["archivedBytes"] = a.Archive.SourceBytes
				data["archiveBytes"] = a.Archive.ArchiveBytes
				runNumber("archivedFiles", a.Archive.FileCount)
				runNumber("archivedBytes", a.Archive.SourceBytes)
				runNumber("archiveBytes", a.Archive.ArchiveBytes)
			}
			if a.Archive.KeptZipPath != "" {
				data["keptZipPath"] = a.Archive.KeptZipPath
			}
		}
		if len(a.RemainingPaths) > 0 {
			data["remainingDuplicates"] = a.RemainingPaths
		}

		acted := make([]duplicateActionItemJSON, 0, len(a.ActedItems))
		for _, item := range a.ActedItems {
			acted = append(acted, duplicateActionItemJSON{
				Action:              item.Action,
				Path:                item.Path,
				Destination:         item.Destination,
				OriginalDestination: item.OriginalDestination,
				Policy:              item.Policy,
				SizeBytes:           item.Size,
			})
			if !options.DryRun && isReceiptEnabled() {
				switch strings.ToLower(item.Action) {
				case "delete", "deleted":
					recordReceiptDeleted("deleted", item.Path, item.Size)
				case "move", "moved":
					if item.Destination != "" {
						recordReceiptFileFromDisk("moved", item.Path, item.Destination, false)
					}
				}
			}
		}
		skipped := make([]duplicateSkippedItemJSON, 0, len(a.SkippedItems))
		for _, item := range a.SkippedItems {
			skipped = append(skipped, duplicateSkippedItemJSON{
				Path:        item.Path,
				Destination: item.Destination,
				Policy:      item.Policy,
				Reason:      item.Reason,
			})
		}
		failed := make([]duplicateFailedItemJSON, 0, len(a.FailedItems))
		for _, item := range a.FailedItems {
			failed = append(failed, duplicateFailedItemJSON{
				Path:   item.Path,
				Reason: item.Message,
			})
		}
		data["actedItems"] = acted
		data["skippedItems"] = skipped
		data["failedItems"] = failed
		if !options.DryRun && (a.Deleted > 0 || a.Moved > 0) {
			if undoable && runID > 0 {
				runNumber("runId", runID)
				data["runId"] = runID
				data["undoable"] = true
				data["storage"] = undoStorage
				runUndo(true, undoStorage, runID)
				fmt.Printf("run %d: duplicate %s can be undone with: filedo undo %d\n",
					runID, duplicateActionName(options.Action), runID)
			} else {
				data["undoable"] = false
				data["storage"] = "none"
				runUndo(false, "none", 0)
				if options.Permanent {
					fmt.Println("Duplicate cleanup completed without undo (--permanent/--no-undo).")
				}
			}
		}
	}
	runSetData(data)
	for _, item := range a.ActedItems {
		if item.Policy == string(fileduplicates.ConflictRename) && item.Destination != "" {
			orig := item.OriginalDestination
			if orig == "" {
				orig = item.Path
			}
			runConflictItem("renamed", orig, item.Destination, item.Policy, "destination existed; moved to numbered path")
		} else if item.Policy == string(fileduplicates.ConflictReplace) || item.Policy == string(fileduplicates.ConflictNewer) {
			reason := "replaced existing destination"
			if item.Policy == string(fileduplicates.ConflictNewer) {
				reason = "replaced older destination"
			}
			runConflictItem("replaced", item.Destination, "", item.Policy, reason)
		}
	}
	for _, item := range a.SkippedItems {
		if item.Policy != "" {
			kind := "skipped"
			if item.Reason == "kept" {
				kind = "kept"
			}
			p := item.Destination
			if p == "" {
				p = item.Path
			}
			runConflictItem(kind, p, "", item.Policy, item.Reason)
		} else {
			runItem("skipped", item.Path, item.Reason)
		}
	}
	for _, item := range a.FailedItems {
		if a.ConflictFailed && strings.Contains(strings.ToLower(item.Message), "conflict") {
			runConflictItem("conflict", item.Path, "", string(fileduplicates.ConflictFail), item.Message)
		} else {
			runItem("failed", item.Path, item.Message)
		}
	}
	for _, p := range a.RemainingPaths {
		runItem("kept", p, "not removed after earlier archive or deletion error")
	}
}

func hasDuplicateRunData(result *fileduplicates.DuplicateResult, err error) bool {
	if result == nil {
		return false
	}
	if err == nil {
		return true
	}
	a := result.Actions
	return result.TotalFiles > 0 || result.DuplicateGroups > 0 || a.Deleted+a.Moved+a.Skipped+a.Refused+a.Failed > 0 || a.Archive.Path != "" || len(a.RemainingPaths) > 0
}

func finalizeDuplicateOutcome(result *fileduplicates.DuplicateResult, options fileduplicates.DuplicateOptions, runID int64, undoable bool, undoStorage string, runErr error) {
	if !isAtomicMode() || options.DryRun || options.Action == fileduplicates.NoAction {
		if hasDuplicateRunData(result, runErr) {
			recordDuplicateOutcomeWithUndo(result, options, runID, undoable, undoStorage)
		}
		return
	}
	failed := runErr != nil || (result != nil && (result.Actions.Stopped || result.Actions.Failed > 0 || result.Actions.Refused > 0))
	if failed {
		if runID > 0 {
			report := performAtomicRollback(runID)
			if report.RollbackClean {
				if result != nil {
					result.Actions.Deleted = 0
					result.Actions.Moved = 0
					result.Actions.FreedBytes = 0
					result.Actions.ActedItems = nil
				}
				if hasDuplicateRunData(result, runErr) {
					recordDuplicateOutcomeWithUndo(result, options, 0, false, "none")
				}
			} else if hasDuplicateRunData(result, runErr) {
				recordDuplicateOutcomeWithUndo(result, options, runID, true, undoStorage)
			}
			recordAtomicRollbackOutcome(report, runID, undoStorage)
		} else {
			if hasDuplicateRunData(result, runErr) {
				recordDuplicateOutcomeWithUndo(result, options, 0, false, "none")
			}
			recordAtomicRollbackOutcome(atomicRollbackReport{Enabled: true, RolledBack: false, RollbackClean: true}, 0, "none")
		}
		return
	}
	if hasDuplicateRunData(result, runErr) {
		recordDuplicateOutcomeWithUndo(result, options, runID, undoable, undoStorage)
	}
	recordAtomicSuccess()
}

// checkDuplicateScopeGuardrails refuses --max-files / --max-bytes on a
// read-only duplicate scan (FILEDO-0324).
func checkDuplicateScopeGuardrails(action fileduplicates.DuplicateAction) error {
	if action == fileduplicates.NoAction {
		if scope := activeGuardrails().scope(); scope.MaxFiles > 0 || scope.MaxBytes > 0 {
			return exitClassf(10, "check-duplicates without del or move is read-only and does not support --max-files or --max-bytes")
		}
	}
	return nil
}

// wrapDuplicatePreflight wraps a duplicate action's preflight callback with
// the --max-files / --max-bytes blast-radius check so no file is deleted or
// moved when the matched victims exceed the cap (FILEDO-0324).
func wrapDuplicatePreflight(base func([]fileduplicates.DuplicateFileInfo) error) func([]fileduplicates.DuplicateFileInfo) error {
	scope := activeGuardrails().scope()
	if scope.MaxFiles <= 0 && scope.MaxBytes <= 0 {
		return base
	}
	return func(victims []fileduplicates.DuplicateFileInfo) error {
		var totalBytes int64
		for _, v := range victims {
			totalBytes += v.Size
		}
		if gerr := refuseGuardrailPreflight("check-duplicates", int64(len(victims)), totalBytes, scope); gerr != nil {
			return gerr
		}
		if base != nil {
			return base(victims)
		}
		return nil
	}
}

// duplicateBudgetError returns the honest exit-2 budget error when
// --max-duration stopped a duplicate run (FILEDO-0324 3.4).
func duplicateBudgetError(result *fileduplicates.DuplicateResult) error {
	if !guardTimeBudgetExpired() || runStopRequested() {
		return nil
	}
	var scanned, groups int64
	if result != nil {
		scanned = int64(result.TotalFiles)
		groups = int64(result.DuplicateGroups)
	}
	return guardBudgetErr(fmt.Sprintf("scanned %d file(s), found %d duplicate group(s)", scanned, groups))
}

// findDuplicatesUsingPackage is a common function that utilizes the fileduplicates package
func findDuplicatesUsingPackage(rootPath string, args []string) error {
	return findDuplicatesUsingPackageRoots([]string{rootPath}, args)
}

func wireDuplicateArchiveHook(options *fileduplicates.DuplicateOptions, roots []string) {
	if options.Action != fileduplicates.ArchiveDeleteAction || options.DryRun {
		return
	}
	optCopy := *options
	options.ArchiveFunc = func(victims []fileduplicates.DuplicateFileInfo, scanRoots []string) (fileduplicates.ArchiveSummary, error) {
		useRoots := scanRoots
		if len(useRoots) == 0 {
			useRoots = roots
		}
		return runDupArchivePackAndVerify(optCopy, victims, useRoots)
	}
}

// findDuplicatesUsingPackageRoots runs multi-root duplicate scanning and safe
// cleanup (del, move, or verified archive-del) with undo and JSON reporting.
func findDuplicatesUsingPackageRoots(roots []string, args []string) error {
	startTime := time.Now()

	// Parse options from command line arguments
	options := fileduplicates.ParseArguments(args)
	configureDuplicateRun(&options)
	if gerr := checkDuplicateScopeGuardrails(options.Action); gerr != nil {
		return gerr
	}
	if isAtomicMode() {
		if options.Action == fileduplicates.NoAction {
			if aerr := refuseAtomicOnReadOnly("check-duplicates", "duplicate scan without del or move is read-only"); aerr != nil {
				return aerr
			}
		} else if options.Action == fileduplicates.ArchiveDeleteAction {
			return refuseAtomicIrreversible("check-duplicates archive-del", "archive-del stages writes via partial files and keeps verified archives on partial duplicate deletion")
		} else if options.Permanent {
			return refuseAtomicWithPermanent("check-duplicates")
		}
		options.StopOnError = true
	} else if !options.Permanent && envNoRecycle() {
		options.Permanent = true
	}

	allRoots := make([]string, 0, len(roots)+len(options.ExtraRoots))
	allRoots = append(allRoots, roots...)
	allRoots = append(allRoots, options.ExtraRoots...)

	var session *dupUndoSession
	if !options.DryRun && options.Action != fileduplicates.NoAction {
		session = newDupUndoSession(options, fmt.Sprintf("duplicates %s %s", duplicateActionName(options.Action), summarizeTargetList(allRoots)))
		basePreflight := session.preflight
		if options.Action == fileduplicates.ArchiveDeleteAction {
			optCopy := options
			basePreflight = func(victims []fileduplicates.DuplicateFileInfo) error {
				if _, derr := resolveDupArchiveDestination(optCopy, allRoots, victims); derr != nil {
					return derr
				}
				return session.preflight(victims)
			}
		}
		options.PreflightFunc = wrapDuplicatePreflight(basePreflight)
		options.DeleteFunc = session.deleteFile
		options.DeleteBatchFunc = session.deleteFilesBatch
		options.MoveFunc = session.moveFile
		options.ReplaceMoveFunc = session.replaceMoveFile
		wireDuplicateArchiveHook(&options, allRoots)
	} else if options.Action != fileduplicates.NoAction {
		options.PreflightFunc = wrapDuplicatePreflight(nil)
	}

	// Run the duplicate finder. It checks every root itself (DUP-16), so a
	// device target that skipped the generic path probe still ends in an
	// error rather than in "no duplicate files found".
	// The `progress` event (FILEDO-0412): each hash stage counts its own
	// candidates from zero under its own message ("check-duplicates: quick
	// hash", ".. full hash"); the walk before them has no totals.
	jp := startJobProgress("check-duplicates", 0, 0)
	if jp != nil {
		var jpMu sync.Mutex
		jpStage, jpDone := "", int64(-1)
		options.ProgressFunc = func(stage string, done, total, doneBytes, totalBytes int64) {
			jpMu.Lock()
			defer jpMu.Unlock()
			if stage != jpStage {
				jpStage, jpDone = stage, 0
				jp.Stage("check-duplicates: "+stage, total, totalBytes)
				return
			}
			if done > jpDone { // workers report out of order; the count only grows
				jpDone = done
				jp.Step(done, doneBytes)
			}
		}
	}
	result, err := fileduplicates.FindDuplicatesRoots(roots, options)
	jp.Done()
	if err == nil && options.DryRun && options.Action == fileduplicates.ArchiveDeleteAction && result != nil {
		var dryVictims []fileduplicates.DuplicateFileInfo
		for _, g := range result.OrderedGroups {
			if len(g) > 1 {
				dryVictims = append(dryVictims, g[1:]...)
			}
		}
		if len(dryVictims) > 0 {
			dest, derr := resolveDupArchiveDestination(options, result.RootPaths, dryVictims)
			if derr != nil {
				err = derr
			} else if dest != nil {
				result.Actions.Archive.Path = dest.finalPath
				result.Actions.Archive.Sealed = options.ArchiveSealed
				result.Actions.Archive.Verified = false
			}
		}
	}
	runID, undoable, undoStorage := session.finish(result, err)
	finalizeDuplicateOutcome(result, options, runID, undoable, undoStorage, err)
	onlineSkipped := 0
	if result != nil {
		tally := onlineOnlyTally{read: int64(result.OnlineOnlyRead), skipped: result.OnlineOnlySkipped}
		var entries []unreadableEntry
		if onlineSkipped, entries = tally.report(); onlineSkipped > 0 {
			runData("onlineOnly", entries)
		}
	}
	if berr := duplicateBudgetError(result); berr != nil {
		return berr
	}
	if err != nil {
		if errors.Is(err, fileduplicates.ErrConflict) {
			return &jsonRefusalError{code: 10, reason: reasonConflict, err: err}
		}
		if jsonOutputMode && fileduplicates.IsUsageError(err) && (strings.Contains(strings.ToLower(err.Error()), "confirm") || strings.Contains(strings.ToLower(err.Error()), "-y")) {
			return wrapInteractiveRefusalOption(err, "-y")
		}
		return err
	}

	// Print results
	if options.Verbose {
		fmt.Printf("\nScan completed in %s\n", formatDuration(time.Since(startTime)))
		fmt.Printf("Scanned %d files\n", result.TotalFiles)
		fmt.Printf("Found %d duplicate groups with %d files (%.2f GB)\n",
			result.DuplicateGroups,
			result.DuplicateFiles,
			float64(result.DuplicateSize)/(1024*1024*1024))
	}

	if onlineSkipped > 0 && !runStopRequested() {
		var causes causeKeeper
		return causes.classify(fmt.Errorf("check-duplicates incomplete: %d online-only file(s) were not read, so they are in no group", onlineSkipped))
	}

	return nil
}

// runDeviceCheckDuplicates performs duplicate file check on a device
func runDeviceCheckDuplicates(devicePath string, args []string) error {
	fmt.Printf("Checking for duplicate files on device: %s\n", devicePath)

	// `D:` alone is D:'s current directory; a device verb means its root.
	return findDuplicatesUsingPackage(deviceRootPath(devicePath), args)
}

// runFolderCheckDuplicates performs duplicate file check in a folder
func runFolderCheckDuplicates(folderPath string, args []string) error {
	fmt.Printf("Checking for duplicate files in folder: %s\n", folderPath)
	return findDuplicatesUsingPackage(folderPath, args)
}

// runNetworkCheckDuplicates performs duplicate file check on a network path
func runNetworkCheckDuplicates(networkPath string, args []string, logger *HistoryLogger) error {
	fmt.Printf("Checking for duplicate files on network path: %s\n", networkPath)
	return findDuplicatesUsingPackage(networkPath, args)
}
