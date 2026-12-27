package main

import (
	"errors"
	"fmt"
	"io/fs"
	"os"
	"path/filepath"
	"strings"

	"filedo/fileduplicates"
	"filedo/fsx"
)

func handleApplyCommand(args []string, hl *HistoryLogger) error {
	yesFlag := false
	permanentFlag := false
	conflictPolicy := ConflictDefault
	dupAction := ""
	dupMoveDir := ""
	var planPath string
	endOpts := false

	for i := 0; i < len(args); i++ {
		arg := args[i]
		if !endOpts && arg == "--" {
			endOpts = true
			continue
		}
		if !endOpts {
			if isFlag, _, _ := isConflictFlagToken(arg); isFlag {
				p, perr := consumeConflictFlag(args, &i)
				if perr != nil {
					return perr
				}
				merged, merr := mergeConflictPolicy(conflictPolicy, p, arg)
				if merr != nil {
					return merr
				}
				conflictPolicy = merged
				continue
			}
			low := strings.ToLower(arg)
			switch low {
			case "--yes", "-y", "--force", "/y":
				yesFlag = true
				continue
			case "--permanent", "--no-undo":
				permanentFlag = true
				continue
			case "del", "delete":
				if dupAction != "" {
					return exitClassf(10, "apply: both 'del' and 'move' specified")
				}
				dupAction = "del"
				continue
			case "move":
				if dupAction != "" {
					return exitClassf(10, "apply: both 'del' and 'move' specified")
				}
				if i+1 >= len(args) || strings.HasPrefix(args[i+1], "-") {
					return exitClassf(10, "apply: 'move' requires a destination folder")
				}
				dupAction = "move"
				dupMoveDir = args[i+1]
				i++
				continue
			case "nohist", "no_history":
				continue
			}
			if strings.HasPrefix(arg, "-") {
				return exitClassf(10, "unknown option %q for apply (supported: --on-conflict <%s>, --yes, --permanent, --dry-run, --json, del, move <dir>)", arg, conflictPoliciesHelp)
			}
		}
		if planPath != "" {
			return exitClassf(10, "unexpected argument %q; usage: filedo apply <plan.json> [--yes] [--permanent] [--dry-run]", arg)
		}
		planPath = arg
	}
	if planPath == "" {
		return exitClassf(10, "apply requires a plan file: filedo apply <plan.json> [--yes]")
	}

	hl.SetCommand("apply", planPath, "apply")
	beginRun(runActs, "apply", planPath, append([]string{"apply"}, args...))
	restoreModes, rmErr := applyPendingRunModes("apply")
	if rmErr != nil {
		return rmErr
	}
	defer restoreModes()

	if err := refusePlanOutUnsupported("apply"); err != nil {
		return err
	}
	if permanentFlag {
		if aerr := refuseAtomicWithPermanent("apply"); aerr != nil {
			return aerr
		}
	}

	plan, isDupPlan, err := loadOperationPlan(planPath)
	if err != nil {
		return err
	}
	if !permanentFlag && (isDupPlan || !strings.EqualFold(plan.Operation, syncPlanOperation)) && envNoRecycle() {
		permanentFlag = true
	}

	if isDupPlan {
		action := dupAction
		moveDir := dupMoveDir
		if action == "" {
			switch strings.ToLower(plan.PlannedAction) {
			case "delete", "del":
				action = "del"
			case "move":
				action = "move"
				moveDir = plan.TargetDir
			}
		}
		if action == "" {
			return exitClassf(10, "apply: duplicate preview plan %q has no action; pass 'del' or 'move <folder>'", planPath)
		}
		if action == "move" && strings.TrimSpace(moveDir) == "" {
			return exitClassf(10, "apply: 'move' requires a destination folder")
		}
		optArgs := []string{action}
		if action == "move" {
			optArgs = append(optArgs, moveDir)
		}
		if yesFlag {
			optArgs = append(optArgs, "-y")
		}
		if permanentFlag {
			optArgs = append(optArgs, "--permanent")
		}
		if conflictPolicy != ConflictDefault {
			optArgs = append(optArgs, "--on-conflict", string(conflictPolicy))
		}
		if isDryRun() {
			options := fileduplicates.ParseArguments(optArgs)
			options.DryRun = true
			configureDuplicateRun(&options)
			res, derr := fileduplicates.DryRunApplyPreviewPlan(planPath, options)
			if hasDuplicateRunData(res, derr) {
				recordDuplicateOutcome(res, options)
			}
			if res != nil {
				runNumber("staleSkipped", res.Actions.StaleSkipped)
				runNumber("plannedFiles", int64(res.DuplicateFiles)-int64(res.Actions.StaleSkipped))
				runNumber("plannedBytes", res.Actions.FreedBytes)
			}
			runData("dryRun", true)
			runData("planPath", planPath)
			return derr
		}
		return applyDuplicatePlan(planPath, optArgs)
	}

	if gerr := refuseGuardrailPreflight("apply", plan.Summary.PlannedFiles, plan.Summary.PlannedBytes, activeGuardrails()); gerr != nil {
		return gerr
	}

	// A conflict the preview left out has no row of its own; the answer says how
	// many there were, or "Done" would hide the files that stay (FILEDO-1378).
	if left := planConflictsLeftOut(plan); left > 0 {
		// "fail" means all or nothing, in the direct run and through a plan.
		if was, _ := plan.Options["onConflict"].(string); was == string(ConflictFail) && conflictPolicy == ConflictDefault {
			runNumber("conflicts", left)
			return linkRefusal(10, reasonConflict, "apply: the plan was made with --on-conflict fail and names %d conflict(s); nothing was written (add --on-conflict keep to do the rest)", left)
		}
		runNumber("conflicts", left)
		defer fmt.Printf("%d file(s) left where they are: the destination already existed when the plan was made (--replace or --on-conflict with the preview decides otherwise).\n", left)
	}

	switch strings.ToLower(plan.Operation) {
	case "delete":
		return applyDeletePlan(plan, planPath, yesFlag, permanentFlag, isDryRun())
	case "mkdir":
		return applyMkdirPlan(plan, planPath, permanentFlag, isDryRun())
	case "copy":
		return applyCopyPlan(plan, planPath, yesFlag, permanentFlag, isDryRun())
	case "move":
		return applyMovePlan(plan, planPath, yesFlag, permanentFlag, isDryRun())
	case "compare-delete":
		return applyCompareDeletePlan(plan, planPath, yesFlag, permanentFlag, isDryRun())
	case "restore":
		return applyRestorePlan(plan, planPath, yesFlag, permanentFlag, isDryRun(), hl)
	case syncPlanOperation:
		if conflictPolicy != ConflictDefault || dupAction != "" {
			return exitClassf(10, "apply: a sync plan takes no --on-conflict, del or move; its rows carry the directions")
		}
		return applySyncPlan(plan, planPath, yesFlag, permanentFlag, isDryRun())
	default:
		return exitClassf(10, "plan %q has unsupported operation %q", planPath, plan.Operation)
	}
}

// planConflictsLeftOut counts the conflicts of a preview that are not in the
// plan as rows with the decision to keep the destination.
func planConflictsLeftOut(plan *OperationPlan) int64 {
	left := plan.Summary.Conflicts
	for i := range plan.Items {
		if plan.Items[i].Decision == planDecisionKeep {
			left--
		}
	}
	return max(left, 0)
}

func recordApplySkipped(skippedItems *[]fileduplicates.PlanSkipItem, path, reason string) {
	*skippedItems = append(*skippedItems, fileduplicates.PlanSkipItem{Path: path, Reason: reason})
	runItem("skipped", path, reason)
}

func applyDeletePlan(plan *OperationPlan, planPath string, yesFlag, permanentFlag, dryRun bool) error {
	var valid []expandedUndoItem
	var skippedItems []fileduplicates.PlanSkipItem
	var staleSkipped int64
	var failed int64
	var firstFail error

	var protection wipeProtection // read once for all of them
	for _, item := range plan.Items {
		if err := protection.checkUndoProtectedPath(item.Source.Path); err != nil {
			return err
		}
		reason, verr := verifyPlanSnapshot(item.Source)
		if verr != nil {
			failed++
			if firstFail == nil {
				firstFail = verr
			}
			runItem("failed", item.Source.Path, verr.Error())
			continue
		}
		if reason == "" && item.Source.IsDir {
			reason, verr = verifyDirChildren(item.Source.Path, item.Children)
			if verr != nil {
				failed++
				if firstFail == nil {
					firstFail = verr
				}
				runItem("failed", item.Source.Path, verr.Error())
				continue
			}
		}
		if reason != "" {
			staleSkipped++
			recordApplySkipped(&skippedItems, item.Source.Path, reason)
			continue
		}
		info, serr := os.Lstat(item.Source.Path)
		if serr != nil {
			if errors.Is(serr, fs.ErrNotExist) {
				staleSkipped++
				recordApplySkipped(&skippedItems, item.Source.Path, "missing")
				continue
			}
			failed++
			if firstFail == nil {
				firstFail = serr
			}
			runItem("failed", item.Source.Path, serr.Error())
			continue
		}
		if isInspectReparseLink(item.Source.Path, info) {
			return &jsonRefusalError{
				code:   12,
				reason: reasonProtectedTarget,
				err:    fmt.Errorf("refusing reparse point %q", item.Source.Path),
			}
		}
		volRoot, _ := volumeRootForUndoPath(item.Source.Path)
		fc := int64(1)
		sz := info.Size()
		if info.IsDir() {
			var cerr error
			fc, sz, cerr = countFolderForUndo(item.Source.Path)
			if cerr != nil {
				failed++
				if firstFail == nil {
					firstFail = cerr
				}
				runItem("failed", item.Source.Path, cerr.Error())
				continue
			}
		}
		valid = append(valid, expandedUndoItem{
			Path:       item.Source.Path,
			IsDir:      info.IsDir(),
			Size:       sz,
			Mtime:      info.ModTime(),
			Mode:       uint32(info.Mode().Perm()),
			FileCount:  fc,
			VolumeRoot: volRoot,
		})
	}

	var plannedFiles, plannedBytes int64
	byVol := make(map[string]int64)
	for _, it := range valid {
		plannedFiles += it.FileCount
		plannedBytes += it.Size
		byVol[it.VolumeRoot] += it.Size
	}

	if dryRun {
		runNumber("plannedFiles", plannedFiles)
		runNumber("plannedBytes", plannedBytes)
		runNumber("plannedFreeBytes", plannedBytes)
		runNumber("staleSkipped", staleSkipped)
		runNumber("skippedFiles", staleSkipped)
		runNumber("failedFiles", failed)
		runData("dryRun", true)
		runData("planPath", planPath)
		runData("operation", "delete")
		runData("skippedItems", skippedItems)
		fmt.Printf("Dry run (apply delete): %d file(s) ready (%s), %d stale skipped, %d failed.\n",
			plannedFiles, formatBytesInt64(plannedBytes), staleSkipped, failed)
		return firstFail
	}

	var deletedFiles, deletedBytes int64
	var actedItems []fileduplicates.ActionItem
	canUndo := !permanentFlag
	if len(valid) > 0 {
		if canUndo {
			ok, reason, perr := checkRecyclePreflight(byVol)
			if perr != nil {
				return perr
			}
			if !ok {
				return &jsonRefusalError{
					code:        10,
					reason:      reasonCannotUndo,
					allowOption: "--permanent",
					err:         fmt.Errorf("%s; pass --permanent to delete permanently without undo", reason),
				}
			}
		}
		summary := fmt.Sprintf("Apply delete plan: %d item(s), %d file(s) (%s)", len(valid), plannedFiles, formatBytesInt64(plannedBytes))
		if err := confirmUndoableOp("applying delete plan", summary, yesFlag); err != nil {
			return err
		}

		if !canUndo {
			for _, it := range valid {
				if runStopRequested() {
					break
				}
				if err := parallelRemoveAll(it.Path, 1, runStopRequested); err != nil {
					failed++
					if firstFail == nil {
						firstFail = err
					}
					runItem("failed", it.Path, err.Error())
					continue
				}
				deletedFiles += it.FileCount
				deletedBytes += it.Size
				actedItems = append(actedItems, fileduplicates.ActionItem{Action: "deleted", Path: it.Path, Size: it.Size})
			}
		} else {
			j, err := openUndoJournal(undoRunHeader{
				Operation:    "delete",
				Summary:      fmt.Sprintf("apply %s", filepath.Base(planPath)),
				Undoable:     true,
				Storage:      "recycle-bin",
				PlannedFiles: plannedFiles,
				PlannedBytes: plannedBytes,
			})
			if err != nil {
				return fmt.Errorf("cannot open undo journal: %w", err)
			}
			for start := 0; start < len(valid); start += recycleBatchWaveSize {
				if runStopRequested() {
					break
				}
				end := start + recycleBatchWaveSize
				if end > len(valid) {
					end = len(valid)
				}
				wave := valid[start:end]
				intents := make([]undoJournalLine, len(wave))
				paths := make([]string, len(wave))
				for wi, it := range wave {
					opName := undoOpDelete
					if it.IsDir {
						opName = undoOpDeleteDir
					}
					intents[wi] = undoJournalLine{
						Seq:        start + wi + 1,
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
					paths[wi] = it.Path
				}
				_ = j.recordEntries(intents)

				recs, rerrs := recyclePathsWithLockRetry(nil, paths)
				completions := make([]undoJournalLine, 0, len(wave))
				var atomicStop bool
				for wi, it := range wave {
					seq := start + wi + 1
					opName := intents[wi].Op
					if rerrs[wi] != nil {
						completions = append(completions, undoJournalLine{Seq: seq, Op: opName, Phase: undoPhaseAborted})
						failed++
						if firstFail == nil {
							firstFail = rerrs[wi]
						}
						runItem("failed", it.Path, rerrs[wi].Error())
						if isAtomicMode() {
							atomicStop = true
						}
						continue
					}
					completions = append(completions, undoJournalLine{
						Seq:         seq,
						Op:          opName,
						Phase:       undoPhaseDone,
						VolumeRoot:  recs[wi].VolumeRoot,
						RecycleInfo: recs[wi].InfoPath,
						RecycleData: recs[wi].DataPath,
					})
					deletedFiles += it.FileCount
					deletedBytes += it.Size
					actedItems = append(actedItems, fileduplicates.ActionItem{Action: "deleted", Path: it.Path, Size: it.Size})
				}
				_ = j.recordEntries(completions)
				if atomicStop {
					break
				}
			}
			status := "completed"
			if runStopRequested() {
				status = "stopped"
			} else if failed > 0 {
				if len(actedItems) > 0 { // an empty folder counts, too (FILEDO-1379)
					status = "partial"
				} else {
					status = "failed"
				}
			}
			_ = j.closeFinish(status, deletedFiles, deletedBytes, deletedBytes)
			if isAtomicMode() && (failed > 0 || runStopRequested()) {
				if len(actedItems) > 0 {
					report := performAtomicRollback(j.runID)
					recordAtomicRollbackOutcome(report, j.runID, "recycle-bin")
					runNumber("runId", j.runID)
					runData("runId", j.runID)
					if report.RollbackClean {
						deletedFiles = 0
						deletedBytes = 0
						actedItems = nil
						runData("undoable", false)
						runData("storage", "none")
					} else {
						runData("undoable", true)
						runData("storage", "recycle-bin")
					}
				} else {
					runNumber("runId", j.runID)
					runData("runId", j.runID)
					runData("undoable", false)
					runData("storage", "none")
					recordAtomicRollbackOutcome(atomicRollbackReport{Enabled: true, RolledBack: false, RollbackClean: true}, 0, "none")
				}
			} else {
				runNumber("runId", j.runID)
				runData("runId", j.runID)
				if len(actedItems) > 0 {
					runUndo(true, "recycle-bin", j.runID)
				}
				if status == "completed" {
					recordAtomicSuccess()
				}
			}
		}
	}

	runNumber("deletedFiles", deletedFiles)
	runNumber("deletedBytes", deletedBytes)
	runNumber("freedBytes", deletedBytes)
	runNumber("staleSkipped", staleSkipped)
	runNumber("skippedFiles", staleSkipped)
	runNumber("failedFiles", failed)
	runData("planPath", planPath)
	runData("operation", "delete")
	runData("skippedItems", skippedItems)
	runData("actedItems", actedItems)
	fmt.Printf("Applied delete plan: %d file(s) deleted (%s), %d stale skipped, %d failed.\n",
		deletedFiles, formatBytesInt64(deletedBytes), staleSkipped, failed)
	return firstFail
}

func applyCopyPlan(plan *OperationPlan, planPath string, yesFlag, permanentFlag, dryRun bool) error {
	return applyCopyPlanWithDeletes(plan, nil, planPath, yesFlag, permanentFlag, dryRun)
}

// applyCopyPlanWithDeletes applies the copy items and then moves the files of
// deletes to the Recycle Bin, all inside one undo record. Only the sync plan
// passes deletes; it has checked them and refuses permanentFlag.
func applyCopyPlanWithDeletes(plan *OperationPlan, deletes []syncDeletion, planPath string, yesFlag, permanentFlag, dryRun bool) error {
	type validCopy struct {
		item OperationPlanItem
		info os.FileInfo
	}
	var valid []validCopy
	var skippedItems []fileduplicates.PlanSkipItem
	var staleSkipped int64
	var failed int64
	var firstFail error
	var plannedBytes int64
	var decisionKept int64
	rbByVol := make(map[string]int64)
	reserved := make(map[string]bool)

	for _, item := range plan.Items {
		if item.Destination == nil {
			continue
		}
		if err := refuseCopyPaths("apply", item.Source.Path, item.Destination.Path); err != nil {
			return err
		}
		if err := checkCreationProtectedPath(item.Destination.Path); err != nil {
			return err
		}
		sReason, sErr := verifyPlanSnapshot(item.Source)
		if sErr != nil {
			failed++
			if firstFail == nil {
				firstFail = sErr
			}
			runItem("failed", item.Source.Path, sErr.Error())
			continue
		}
		if sReason != "" {
			staleSkipped++
			recordApplySkipped(&skippedItems, item.Source.Path, sReason)
			continue
		}
		dReason, dErr := verifyPlanSnapshot(*item.Destination)
		if dErr != nil {
			failed++
			if firstFail == nil {
				firstFail = dErr
			}
			runItem("failed", item.Destination.Path, dErr.Error())
			continue
		}
		if dReason != "" {
			staleSkipped++
			recordApplySkipped(&skippedItems, item.Destination.Path, dReason)
			continue
		}
		si, serr := os.Lstat(item.Source.Path)
		if serr != nil {
			if errors.Is(serr, fs.ErrNotExist) {
				staleSkipped++
				recordApplySkipped(&skippedItems, item.Source.Path, "missing")
				continue
			}
			failed++
			if firstFail == nil {
				firstFail = serr
			}
			runItem("failed", item.Source.Path, serr.Error())
			continue
		}
		if skip, derr := resolvePlanDecision(&item, si, reserved); derr != nil {
			failed++
			if firstFail == nil {
				firstFail = derr
			}
			runItem("failed", item.Destination.Path, derr.Error())
			continue
		} else if skip {
			decisionKept++
			continue
		}
		plannedBytes += si.Size()
		if item.Replace && item.Destination.Exists {
			volRoot, _ := volumeRootForUndoPath(item.Destination.Path)
			rbByVol[volRoot] += item.Destination.Size
		}
		valid = append(valid, validCopy{item: item, info: si})
	}

	// A folder the preview could not make fails here as it does in the direct
	// copy (FILEDO-1408). Once the file is gone the plan is stale: what is in
	// the folder was never planned.
	reported := make(map[string]bool)
	for _, f := range plan.BlockedFolders {
		if reported[f.Destination] {
			continue
		}
		reported[f.Destination] = true
		if di, derr := os.Lstat(f.Destination); derr != nil || di.IsDir() {
			staleSkipped++
			recordApplySkipped(&skippedItems, f.Source, "changed")
			continue
		}
		cerr := exitClassf(10, "cannot create folder %q: destination already exists and is not a directory", f.Destination)
		failed++
		if firstFail == nil {
			firstFail = cerr
		}
		runItem("failed", f.Destination, cerr.Error())
	}

	var folders []string
	for _, f := range plan.Folders {
		if err := refuseCopyPaths("apply", f.Source, f.Destination); err != nil {
			return err
		}
		if err := checkCreationProtectedPath(f.Destination); err != nil {
			return err
		}
		if si, serr := os.Lstat(f.Source); serr != nil || !si.IsDir() {
			staleSkipped++
			recordApplySkipped(&skippedItems, f.Source, "missing")
			continue
		}
		if di, derr := os.Lstat(f.Destination); derr == nil {
			if !di.IsDir() {
				staleSkipped++
				recordApplySkipped(&skippedItems, f.Destination, "destination_exists")
			}
			continue
		}
		folders = append(folders, f.Destination)
	}

	// A copy that dropped out since the whole-plan check must not leave the
	// deletions running without it.
	if len(deletes) > 0 && !dryRun {
		if firstFail != nil {
			return firstFail
		}
		if staleSkipped > 0 {
			return refuseSyncPlan(reasonSourceChanged, "apply: the sync plan is stale; nothing was written, build the plan again")
		}
	}
	for _, d := range deletes {
		rbByVol[d.VolumeRoot] += d.Size
	}

	if dryRun {
		runNumber("plannedFiles", int64(len(valid)))
		runNumber("plannedBytes", plannedBytes)
		runNumber("plannedTransferBytes", plannedBytes)
		if len(folders) > 0 {
			runNumber("plannedDirs", int64(len(folders)))
		}
		runNumber("staleSkipped", staleSkipped)
		runNumber("skippedFiles", staleSkipped)
		runNumber("failedFiles", failed)
		runData("dryRun", true)
		runData("planPath", planPath)
		runData("operation", "copy")
		runNumber("decisionKeptFiles", decisionKept)
		runData("skippedItems", skippedItems)
		if len(deletes) > 0 {
			runNumber("plannedDeleteFiles", int64(len(deletes)))
			fmt.Printf("Dry run (apply sync): %d file(s) would go to the Recycle Bin.\n", len(deletes))
		}
		fmt.Printf("Dry run (apply copy): %d file(s) ready (%s), %d stale skipped, %d failed.\n",
			len(valid), formatBytesInt64(plannedBytes), staleSkipped, failed)
		return firstFail
	}

	canUndo := !permanentFlag
	if len(rbByVol) > 0 && canUndo {
		ok, reason, perr := checkRecyclePreflight(rbByVol)
		if perr != nil {
			return perr
		}
		if !ok {
			return &jsonRefusalError{
				code:        10,
				reason:      reasonCannotUndo,
				allowOption: "--permanent",
				err:         fmt.Errorf("%s; pass --permanent to replace without keeping previous versions", reason),
			}
		}
	}

	storage := "in-place"
	opName := "copy"
	if len(rbByVol) > 0 {
		storage = "recycle-bin"
		opName = "replace"
	}
	if len(deletes) > 0 && len(valid) == 0 {
		opName = "delete"
	}
	if !canUndo {
		storage = "none"
	}

	var copiedFiles, replacedFiles, copiedBytes, displacedBytes int64
	var deletedFiles, deletedBytes, createdFolders int64
	var actedItems []fileduplicates.ActionItem
	var j *undoJournalWriter
	var undoSeq int
	seenDirs := make(map[string]bool)
	if canUndo && len(valid)+len(deletes)+len(folders) > 0 {
		var jerr error
		j, jerr = openUndoJournal(undoRunHeader{
			Operation:    opName,
			Summary:      fmt.Sprintf("apply %s", filepath.Base(planPath)),
			Undoable:     true,
			Storage:      storage,
			PlannedFiles: int64(len(valid) + len(deletes)),
			PlannedBytes: plannedBytes,
		})
		if jerr != nil {
			return fmt.Errorf("cannot open undo journal: %w", jerr)
		}
	}

	// The folders first, as a copy does: parents come before their children.
	for _, dir := range folders {
		if runStopRequested() || (isAtomicMode() && failed > 0) {
			break
		}
		created := missingDirsTopDown(dir)
		if merr := os.MkdirAll(dir, 0o755); merr != nil {
			failed++
			if firstFail == nil {
				firstFail = merr
			}
			runItem("failed", dir, merr.Error())
			continue
		}
		var lines []undoJournalLine
		for _, d := range created {
			seenDirs[strings.ToLower(filepath.Clean(d))] = true
			createdFolders++
			undoSeq++
			lines = append(lines, undoJournalLine{Kind: undoJournalEntry, Seq: undoSeq, Op: undoOpCreateDir, Phase: undoPhaseDone, Dst: d, IsDir: true})
		}
		if j != nil {
			_ = j.recordEntries(lines)
		}
	}

	for _, vc := range valid {
		if runStopRequested() || (isAtomicMode() && failed > 0) {
			break
		}
		it := vc.item
		var createdDirs []string
		if j != nil && !(it.Replace && it.Destination.Exists) {
			createdDirs = missingDirsTopDown(filepath.Dir(it.Destination.Path))
		}
		isReplace := it.Replace && it.Destination.Exists
		var entrySeq int
		stageOp := undoOpCreate
		if isReplace {
			stageOp = undoOpReplace
		}
		stageLogged := false
		var onPartial func(string)
		if j != nil {
			undoSeq++
			entrySeq = undoSeq
			onPartial = func(partialPath string) {
				stageLogged = true
				_ = j.recordCompletions([]undoJournalLine{{
					Seq: entrySeq, Op: stageOp, Phase: undoPhaseIntent,
					Src: it.Source.Path, Dst: it.Destination.Path, PartialPath: partialPath, FileCount: 1,
				}})
			}
		}
		partial, shaHex, sterr := copyFileStageOwned(it.Source.Path, it.Destination.Path, vc.info, onPartial)
		if sterr != nil {
			if stageLogged && j != nil {
				_ = j.recordCompletions([]undoJournalLine{{Seq: entrySeq, Op: stageOp, Phase: undoPhaseAborted}})
			}
			failed++
			if firstFail == nil {
				firstFail = sterr
			}
			runItem("failed", it.Destination.Path, sterr.Error())
			if isAtomicMode() {
				break
			}
			continue
		}
		if isReplace {
			if j != nil {
				volRoot, _ := volumeRootForUndoPath(it.Destination.Path)
				_ = j.recordEntry(undoJournalLine{
					Seq:         entrySeq,
					Op:          undoOpReplace,
					Phase:       undoPhaseIntent,
					Src:         it.Source.Path,
					Dst:         it.Destination.Path,
					Size:        it.Destination.Size,
					FileCount:   1,
					VolumeRoot:  volRoot,
					PartialPath: partial.PartialPath(),
				})
			}
			if canUndo {
				rec, rerr := undoRecycle.Recycle(it.Destination.Path)
				if rerr != nil {
					partial.Abort()
					if j != nil {
						_ = j.recordEntry(undoJournalLine{Seq: entrySeq, Op: undoOpReplace, Phase: undoPhaseAborted})
					}
					failed++
					if firstFail == nil {
						firstFail = rerr
					}
					runItem("failed", it.Destination.Path, rerr.Error())
					if isAtomicMode() {
						break
					}
					continue
				}
				displacedBytes += it.Destination.Size
				if j != nil {
					_ = j.recordEntry(undoJournalLine{
						Seq:         entrySeq,
						Op:          undoOpReplace,
						Phase:       undoPhaseRecycled,
						VolumeRoot:  rec.VolumeRoot,
						RecycleInfo: rec.InfoPath,
						RecycleData: rec.DataPath,
					})
				}
			} else {
				clearReadOnlyIfNeeded(it.Destination.Path)
				if rerr := os.Remove(it.Destination.Path); rerr != nil {
					partial.Abort()
					failed++
					if firstFail == nil {
						firstFail = rerr
					}
					runItem("failed", it.Destination.Path, rerr.Error())
					continue
				}
			}
		}
		// An empty file in the way is the leftover of an interrupted copy, which
		// copy fills as well (copyReplaceEmpty); the snapshot has just said that
		// it is still empty.
		fillsEmpty := !isReplace && it.Destination.Exists && !it.Destination.IsDir && it.Destination.Size == 0
		emptyMtime := ""
		if fillsEmpty {
			if st, serr := os.Lstat(it.Destination.Path); serr == nil && st.Size() == 0 {
				emptyMtime = formatUndoTime(st.ModTime())
			}
		}
		if cerr := partial.Commit(fsx.ModTimeOf(vc.info), fillsEmpty); cerr != nil {
			if !isReplace && stageLogged && j != nil {
				_ = j.recordCompletions([]undoJournalLine{{Seq: entrySeq, Op: undoOpCreate, Phase: undoPhaseAborted}})
			}
			failed++
			if firstFail == nil {
				firstFail = cerr
			}
			runItem("failed", it.Destination.Path, cerr.Error())
			if isAtomicMode() {
				break
			}
			continue
		}
		if vc.info.Mode().Perm()&0o200 == 0 {
			_ = os.Chmod(it.Destination.Path, vc.info.Mode().Perm())
		}
		if isReplace {
			if j != nil {
				_ = j.recordEntry(undoJournalLine{
					Seq:       entrySeq,
					Op:        undoOpReplace,
					Phase:     undoPhaseDone,
					NewSize:   vc.info.Size(),
					NewMtime:  formatUndoTime(vc.info.ModTime()),
					NewSha256: shaHex,
				})
			}
			replacedFiles++
		} else {
			if j != nil {
				lines := make([]undoJournalLine, 0, len(createdDirs)+1)
				for _, d := range createdDirs {
					key := strings.ToLower(filepath.Clean(d))
					if seenDirs[key] {
						continue
					}
					seenDirs[key] = true
					undoSeq++
					lines = append(lines, undoJournalLine{
						Kind:  undoJournalEntry,
						Seq:   undoSeq,
						Op:    undoOpCreateDir,
						Phase: undoPhaseDone,
						Dst:   d,
						IsDir: true,
					})
				}
				createSha := ""
				if vc.info.Size() <= undoCreateHashLimit {
					createSha = shaHex
				}
				lines = append(lines, undoJournalLine{
					Kind:       undoJournalEntry,
					Seq:        entrySeq,
					Op:         undoOpCreate,
					Phase:      undoPhaseDone,
					Src:        it.Source.Path,
					Dst:        it.Destination.Path,
					Size:       vc.info.Size(),
					FileCount:  1,
					NewSize:    vc.info.Size(),
					NewMtime:   formatUndoTime(vc.info.ModTime()),
					NewSha256:  createSha,
					EmptyMtime: emptyMtime,
				})
				_ = j.recordEntries(lines)
			}
			copiedFiles++
		}
		copiedBytes += vc.info.Size()
		recordReceiptFile("copied", it.Source.Path, it.Destination.Path, vc.info.Size(), shaHex, isVerifiedMode())
		actedItems = append(actedItems, fileduplicates.ActionItem{
			Action:      it.Action,
			Path:        it.Source.Path,
			Destination: it.Destination.Path,
			Size:        vc.info.Size(),
		})
	}
	// Deletions run last, and not at all once an earlier step has failed.
	for start := 0; j != nil && start < len(deletes) && failed == 0 && !runStopRequested(); start += recycleBatchWaveSize {
		end := start + recycleBatchWaveSize
		if end > len(deletes) {
			end = len(deletes)
		}
		var intents []undoJournalLine
		var paths []string
		var wave []syncDeletion
		for _, d := range deletes[start:end] {
			// The copies took time: look at the file once more.
			stale, verr := verifyPlanSnapshot(d.Snapshot)
			if verr == nil && stale != "" {
				verr = fmt.Errorf("%q changed since the plan was built (%s)", d.Snapshot.Path, stale)
			}
			if verr != nil {
				failed++
				if firstFail == nil {
					firstFail = verr
				}
				runItem("failed", d.Snapshot.Path, verr.Error())
				break
			}
			undoSeq++
			intents = append(intents, undoJournalLine{
				Seq:        undoSeq,
				Op:         undoOpDelete,
				Phase:      undoPhaseIntent,
				Src:        d.Snapshot.Path,
				Size:       d.Size,
				Mtime:      formatUndoTime(d.Mtime),
				Mode:       d.Mode,
				FileCount:  1,
				VolumeRoot: d.VolumeRoot,
			})
			paths = append(paths, d.Snapshot.Path)
			wave = append(wave, d)
		}
		if failed > 0 {
			break
		}
		_ = j.recordEntries(intents)
		recs, rerrs := recyclePathsWithLockRetry(nil, paths)
		completions := make([]undoJournalLine, 0, len(wave))
		for i, d := range wave {
			if rerrs[i] != nil {
				completions = append(completions, undoJournalLine{Seq: intents[i].Seq, Op: undoOpDelete, Phase: undoPhaseAborted})
				failed++
				if firstFail == nil {
					firstFail = rerrs[i]
				}
				runItem("failed", paths[i], rerrs[i].Error())
				continue
			}
			completions = append(completions, undoJournalLine{
				Seq:         intents[i].Seq,
				Op:          undoOpDelete,
				Phase:       undoPhaseDone,
				VolumeRoot:  recs[i].VolumeRoot,
				RecycleInfo: recs[i].InfoPath,
				RecycleData: recs[i].DataPath,
			})
			deletedFiles++
			deletedBytes += d.Size
			displacedBytes += d.Size
			actedItems = append(actedItems, fileduplicates.ActionItem{Action: "deleted", Path: paths[i], Size: d.Size})
		}
		_ = j.recordEntries(completions)
	}
	if j != nil {
		status := "completed"
		if runStopRequested() {
			status = "stopped"
		} else if failed > 0 {
			if replacedFiles+copiedFiles+deletedFiles+createdFolders > 0 {
				status = "partial"
			} else {
				status = "failed"
			}
		}
		_ = j.closeFinish(status, replacedFiles+copiedFiles+deletedFiles, copiedBytes, displacedBytes)
		if isAtomicMode() && (failed > 0 || runStopRequested()) {
			if undoSeq > 0 {
				report := performAtomicRollback(j.runID)
				recordAtomicRollbackOutcome(report, j.runID, storage)
				runNumber("runId", j.runID)
				runData("runId", j.runID)
				if report.RollbackClean {
					copiedFiles = 0
					replacedFiles = 0
					copiedBytes = 0
					createdFolders = 0
					deletedFiles = 0
					deletedBytes = 0
					actedItems = nil
					runData("undoable", false)
					runData("storage", "none")
				} else {
					runData("undoable", true)
					runData("storage", storage)
				}
			} else {
				runNumber("runId", j.runID)
				runData("runId", j.runID)
				runData("undoable", false)
				runData("storage", "none")
				recordAtomicRollbackOutcome(atomicRollbackReport{Enabled: true, RolledBack: false, RollbackClean: true}, 0, "none")
			}
		} else {
			if canUndo && replacedFiles+copiedFiles+deletedFiles+createdFolders > 0 {
				runNumber("runId", j.runID)
				runData("runId", j.runID)
				runData("undoable", true)
				runData("storage", storage)
				runUndo(true, storage, j.runID)
			}
			if status == "completed" {
				recordAtomicSuccess()
			}
		}
	} else if !canUndo && replacedFiles+copiedFiles+createdFolders > 0 {
		runData("undoable", false)
		runData("storage", "none")
		runUndo(false, "none", 0)
	}

	runNumber("copiedFiles", copiedFiles)
	if createdFolders > 0 {
		runNumber("createdFolders", createdFolders)
	}
	runNumber("replacedFiles", replacedFiles)
	runNumber("copiedBytes", copiedBytes)
	runNumber("staleSkipped", staleSkipped)
	runNumber("skippedFiles", staleSkipped)
	runNumber("failedFiles", failed)
	runData("planPath", planPath)
	runData("operation", "copy")
	runNumber("decisionKeptFiles", decisionKept)
	runData("skippedItems", skippedItems)
	runData("actedItems", actedItems)
	if len(deletes) > 0 {
		runNumber("deletedFiles", deletedFiles)
		runNumber("deletedBytes", deletedBytes)
		fmt.Printf("Sync deletions: %d moved to the Recycle Bin (%s).\n", deletedFiles, formatBytesInt64(deletedBytes))
	}
	fmt.Printf("Applied copy plan: %d copied, %d replaced (%s), %d stale skipped, %d failed.\n",
		copiedFiles, replacedFiles, formatBytesInt64(copiedBytes), staleSkipped, failed)
	return firstFail
}

func applyMovePlan(plan *OperationPlan, planPath string, yesFlag, permanentFlag, dryRun bool) error {
	var valid []plannedMoveItem
	var skippedItems []fileduplicates.PlanSkipItem
	var staleSkipped int64
	var failed int64
	var firstFail error
	var plannedFiles, plannedBytes int64
	var decisionKept int64
	rbByVol := make(map[string]int64)
	anyCross := false
	reserved := make(map[string]bool)

	var folderItems []OperationPlanItem // folders of a cross-volume move (FILEDO-0566)
	var protection wipeProtection       // read once for all of them
	for _, item := range plan.Items {
		if item.Destination == nil {
			continue
		}
		if err := protection.checkUndoProtectedPath(item.Source.Path); err != nil {
			return err
		}
		if err := protection.checkUndoProtectedPath(item.Destination.Path); err != nil {
			return err
		}
		if item.Action == moveFolderAction {
			folderItems = append(folderItems, item)
			continue
		}
		sReason, sErr := verifyPlanSnapshot(item.Source)
		if sErr != nil {
			failed++
			if firstFail == nil {
				firstFail = sErr
			}
			runItem("failed", item.Source.Path, sErr.Error())
			continue
		}
		if sReason == "" && item.Source.IsDir {
			sReason, sErr = verifyDirChildren(item.Source.Path, item.Children)
			if sErr != nil {
				failed++
				if firstFail == nil {
					firstFail = sErr
				}
				runItem("failed", item.Source.Path, sErr.Error())
				continue
			}
		}
		if sReason != "" {
			staleSkipped++
			recordApplySkipped(&skippedItems, item.Source.Path, sReason)
			continue
		}
		dReason, dErr := verifyPlanSnapshot(*item.Destination)
		if dErr != nil {
			failed++
			if firstFail == nil {
				firstFail = dErr
			}
			runItem("failed", item.Destination.Path, dErr.Error())
			continue
		}
		if dReason != "" {
			staleSkipped++
			recordApplySkipped(&skippedItems, item.Destination.Path, dReason)
			continue
		}
		info, serr := os.Lstat(item.Source.Path)
		if serr != nil {
			if errors.Is(serr, fs.ErrNotExist) {
				staleSkipped++
				recordApplySkipped(&skippedItems, item.Source.Path, "missing")
				continue
			}
			failed++
			if firstFail == nil {
				firstFail = serr
			}
			runItem("failed", item.Source.Path, serr.Error())
			continue
		}
		if skip, derr := resolvePlanDecision(&item, info, reserved); derr != nil {
			failed++
			if firstFail == nil {
				firstFail = derr
			}
			runItem("failed", item.Destination.Path, derr.Error())
			continue
		} else if skip {
			decisionKept++
			continue
		}
		volRoot, _ := volumeRootForUndoPath(item.Source.Path)
		fc := int64(1)
		sz := info.Size()
		if info.IsDir() {
			var cerr error
			fc, sz, cerr = countFolderForUndo(item.Source.Path)
			if cerr != nil {
				failed++
				if firstFail == nil {
					firstFail = cerr
				}
				runItem("failed", item.Source.Path, cerr.Error())
				continue
			}
		}
		sameVol := sameVolumePath(item.Source.Path, item.Destination.Path)
		pl := buildPlannedMoveItem(expandedUndoItem{
			Path:       item.Source.Path,
			IsDir:      info.IsDir(),
			Size:       sz,
			Mtime:      info.ModTime(),
			Mode:       uint32(info.Mode().Perm()),
			FileCount:  fc,
			VolumeRoot: volRoot,
		}, item.Destination.Path, sameVol, isCaseOnlyRename(item.Source.Path, item.Destination.Path))
		if pl.src.IsDir && pl.dstExists {
			staleSkipped++
			recordApplySkipped(&skippedItems, item.Destination.Path, "destination_exists")
			continue
		}
		plannedFiles += fc
		plannedBytes += sz
		if !sameVol {
			anyCross = true
		}
		if pl.dstExists {
			rbByVol[pl.dstVolRoot] += pl.dstSize
		}
		valid = append(valid, pl)
	}

	if dryRun {
		runNumber("plannedFiles", plannedFiles)
		runNumber("plannedBytes", plannedBytes)
		runNumber("plannedTransferBytes", plannedBytes)
		runNumber("staleSkipped", staleSkipped)
		runNumber("skippedFiles", staleSkipped)
		runNumber("failedFiles", failed)
		runData("dryRun", true)
		runData("planPath", planPath)
		runData("operation", "move")
		runNumber("plannedFolders", int64(len(folderItems)))
		runNumber("decisionKeptFiles", decisionKept)
		runData("skippedItems", skippedItems)
		fmt.Printf("Dry run (apply move): %d file(s) ready (%s), %d stale skipped, %d failed.\n",
			plannedFiles, formatBytesInt64(plannedBytes), staleSkipped, failed)
		return firstFail
	}

	var movedFiles, movedBytes, movedFolders, displacedBytes int64
	var actedItems []fileduplicates.ActionItem
	if len(valid) > 0 || len(folderItems) > 0 {
		canUndo := !permanentFlag
		if len(rbByVol) > 0 && canUndo {
			ok, reason, perr := checkRecyclePreflight(rbByVol)
			if perr != nil {
				return perr
			}
			if !ok {
				return &jsonRefusalError{
					code:        10,
					reason:      reasonCannotUndo,
					allowOption: "--permanent",
					err:         fmt.Errorf("%s; pass --permanent to move without Recycle Bin protection", reason),
				}
			}
		}
		summary := fmt.Sprintf("Apply move plan: %d file(s) (%s)", plannedFiles, formatBytesInt64(plannedBytes))
		if err := confirmUndoableOp("applying move plan", summary, yesFlag); err != nil {
			return err
		}
		storage := "in-place"
		if !canUndo && (anyCross || len(rbByVol) > 0) {
			storage = "none"
		} else if len(rbByVol) > 0 {
			storage = "recycle-bin"
		}
		j, err := openUndoJournal(undoRunHeader{
			Operation:    "move",
			Summary:      fmt.Sprintf("apply %s", filepath.Base(planPath)),
			Undoable:     storage != "none",
			Storage:      storage,
			PlannedFiles: plannedFiles,
			PlannedBytes: plannedBytes,
		})
		if err != nil {
			return fmt.Errorf("cannot open undo journal: %w", err)
		}
		for idx, pl := range valid {
			if runStopRequested() {
				break
			}
			if merr := os.MkdirAll(filepath.Dir(pl.dst), 0o755); merr != nil {
				failed++
				if firstFail == nil {
					firstFail = merr
				}
				runItem("failed", pl.src.Path, merr.Error())
				if isAtomicMode() {
					break
				}
				continue
			}
			// The same lines as in handleMoveCommand, so that undo treats both alike
			// (FILEDO-1167).
			op := undoOpMove
			switch {
			case !pl.sameVolume:
				op = undoOpMoveCross
			case pl.dstExists:
				op = undoOpMoveReplace
			}
			intent := undoJournalLine{
				Seq:       idx + 1,
				Op:        op,
				Phase:     undoPhaseIntent,
				Src:       pl.src.Path,
				Dst:       pl.dst,
				IsDir:     pl.src.IsDir,
				Size:      pl.src.Size,
				Mtime:     formatUndoTime(pl.src.Mtime),
				Mode:      pl.src.Mode,
				FileCount: pl.src.FileCount,
			}
			if op != undoOpMove {
				intent.DstVolumeRoot = pl.dstVolRoot
			}
			if op == undoOpMoveCross {
				intent.VolumeRoot = pl.src.VolumeRoot
				intent.CopyBack = canUndo
			}
			if werr := j.recordEntry(intent); werr != nil {
				failed++
				if firstFail == nil {
					firstFail = werr
				}
				runItem("failed", pl.src.Path, werr.Error())
				break
			}
			// Without undo nothing is deleted first: the rename or commit below
			// replaces the old file (FILEDO-1081).
			replace := pl.dstExists && !canUndo
			var dstRec recycleRecord
			// giveUp puts a displaced destination back. When that fails the entry
			// stays at "recycled", and undo brings the file back.
			giveUp := func() {
				if dstRec.DataPath != "" {
					if !restoreDisplaced(dstRec, pl.dst) {
						return
					}
					displacedBytes -= pl.dstSize
				}
				_ = j.recordEntry(undoJournalLine{Seq: idx + 1, Op: op, Phase: undoPhaseAborted})
			}
			if pl.dstExists && canUndo {
				var rerr error
				if dstRec, rerr = undoRecycle.Recycle(pl.dst); rerr != nil {
					dstRec = recycleRecord{}
					giveUp()
					failed++
					if firstFail == nil {
						firstFail = rerr
					}
					runItem("failed", pl.dst, rerr.Error())
					if isAtomicMode() {
						break
					}
					continue
				}
			}
			if dstRec.DataPath != "" {
				displacedBytes += pl.dstSize
				_ = j.recordEntry(undoJournalLine{
					Seq:            idx + 1,
					Op:             op,
					Phase:          undoPhaseRecycled,
					DstVolumeRoot:  dstRec.VolumeRoot,
					DstRecycleInfo: dstRec.InfoPath,
					DstRecycleData: dstRec.DataPath,
				})
			}
			if pl.sameVolume {
				var rerr error
				if replace {
					rerr = placeReplacing(pl.dst, func() error { return fsx.RenameReplace(pl.src.Path, pl.dst) })
				} else {
					rerr = fsx.RenameNoReplace(pl.src.Path, pl.dst)
				}
				if rerr != nil {
					giveUp()
					failed++
					if firstFail == nil {
						firstFail = rerr
					}
					runItem("failed", pl.src.Path, rerr.Error())
					if isAtomicMode() {
						break
					}
					continue
				}
				_ = j.recordEntry(undoJournalLine{Seq: idx + 1, Op: op, Phase: undoPhaseDone})
			} else {
				info, lerr := os.Lstat(pl.src.Path)
				if lerr != nil {
					giveUp()
					failed++
					if firstFail == nil {
						firstFail = lerr
					}
					runItem("failed", pl.src.Path, lerr.Error())
					if isAtomicMode() {
						break
					}
					continue
				}
				partial, shaHex, sterr := copyFileStageOwned(pl.src.Path, pl.dst, info, func(partialPath string) {
					_ = j.recordCompletions([]undoJournalLine{{Seq: idx + 1, Op: op, PartialPath: partialPath}})
				})
				if sterr != nil {
					giveUp()
					failed++
					if firstFail == nil {
						firstFail = sterr
					}
					runItem("failed", pl.src.Path, sterr.Error())
					if isAtomicMode() {
						break
					}
					continue
				}
				if canUndo {
					if shaHex, sterr = proveStagedCopy(partial, pl.src.Path, shaHex, info, false); sterr != nil {
						partial.Abort()
						giveUp()
						failed++
						if firstFail == nil {
							firstFail = sterr
						}
						runItem("failed", pl.src.Path, sterr.Error())
						if isAtomicMode() {
							break
						}
						continue
					}
				}
				commit := func() error { return partial.Commit(fsx.ModTimeOf(info), replace) }
				var cerr error
				if replace {
					cerr = placeReplacing(pl.dst, commit)
				} else {
					cerr = commit()
				}
				if cerr != nil {
					giveUp()
					failed++
					if firstFail == nil {
						firstFail = cerr
					}
					runItem("failed", pl.dst, cerr.Error())
					if isAtomicMode() {
						break
					}
					continue
				}
				werr := j.recordEntry(undoJournalLine{
					Seq:       idx + 1,
					Op:        op,
					Phase:     undoPhaseCopied,
					NewSize:   info.Size(),
					NewMtime:  formatUndoTime(info.ModTime()),
					NewSha256: shaHex,
				})
				var rerr error
				if !canUndo {
					rerr = os.Remove(pl.src.Path)
				} else if rerr = werr; rerr == nil {
					rerr = deleteMovedOriginal(pl.src.Path, pl.dst, info)
				}
				if rerr != nil {
					failed++
					if firstFail == nil {
						firstFail = rerr
					}
					runItem("failed", pl.src.Path, rerr.Error())
					if isAtomicMode() {
						break
					}
					continue
				}
				_ = j.recordEntry(undoJournalLine{Seq: idx + 1, Op: op, Phase: undoPhaseDone})
			}
			movedFiles += pl.src.FileCount
			movedBytes += pl.src.Size
			actedItems = append(actedItems, fileduplicates.ActionItem{
				Action:      "moved",
				Path:        pl.src.Path,
				Destination: pl.dst,
				Size:        pl.src.Size,
			})
		}
		if failed == 0 && !runStopRequested() && len(folderItems) > 0 {
			nextSeq := len(valid)
			n, ferr := applyMoveFolderItems(folderItems, &nextSeq, j.recordEntries)
			movedFolders += n
			if ferr != nil {
				failed++
				if firstFail == nil {
					firstFail = ferr
				}
			}
		}
		status := "completed"
		if runStopRequested() {
			status = "stopped"
		} else if failed > 0 {
			if len(actedItems) > 0 || movedFolders > 0 {
				status = "partial"
			} else {
				status = "failed"
			}
		}
		_ = j.closeFinish(status, movedFiles, movedBytes, displacedBytes)
		if isAtomicMode() && (failed > 0 || runStopRequested()) {
			if len(actedItems) > 0 || movedFolders > 0 { // an empty folder counts, too (FILEDO-1379)
				report := performAtomicRollback(j.runID)
				recordAtomicRollbackOutcome(report, j.runID, storage)
				runNumber("runId", j.runID)
				runData("runId", j.runID)
				if report.RollbackClean {
					movedFiles = 0
					movedFolders = 0
					movedBytes = 0
					actedItems = nil
					runData("undoable", false)
					runData("storage", "none")
				} else {
					runData("undoable", storage != "none")
					runData("storage", storage)
				}
			} else {
				runNumber("runId", j.runID)
				runData("runId", j.runID)
				runData("undoable", false)
				runData("storage", "none")
				recordAtomicRollbackOutcome(atomicRollbackReport{Enabled: true, RolledBack: false, RollbackClean: true}, 0, "none")
			}
		} else {
			if storage != "none" && (len(actedItems) > 0 || movedFolders > 0) {
				runNumber("runId", j.runID)
				runData("runId", j.runID)
				runUndo(true, storage, j.runID)
			}
			if status == "completed" {
				recordAtomicSuccess()
			}
		}
	}

	runNumber("movedFolders", movedFolders)
	runNumber("movedFiles", movedFiles)
	runNumber("movedBytes", movedBytes)
	runNumber("staleSkipped", staleSkipped)
	runNumber("skippedFiles", staleSkipped)
	runNumber("failedFiles", failed)
	runData("planPath", planPath)
	runData("operation", "move")
	runNumber("decisionKeptFiles", decisionKept)
	runData("skippedItems", skippedItems)
	runData("actedItems", actedItems)
	fmt.Printf("Applied move plan: %d file(s) moved (%s), %d stale skipped, %d failed.\n",
		movedFiles, formatBytesInt64(movedBytes), staleSkipped, failed)
	return firstFail
}

func applyCompareDeletePlan(plan *OperationPlan, planPath string, yesFlag, permanentFlag, dryRun bool) error {
	var valid []OperationPlanItem
	var skippedItems []fileduplicates.PlanSkipItem
	var staleSkipped int64
	var failed int64
	var firstFail error
	var plannedBytes int64
	byVol := make(map[string]int64)

	for _, item := range plan.Items {
		sReason, sErr := verifyPlanSnapshot(item.Source)
		if sErr != nil {
			failed++
			if firstFail == nil {
				firstFail = sErr
			}
			runItem("failed", item.Source.Path, sErr.Error())
			continue
		}
		if sReason != "" {
			staleSkipped++
			recordApplySkipped(&skippedItems, item.Source.Path, sReason)
			continue
		}
		if item.Counterpart != nil {
			cReason, cErr := verifyPlanSnapshot(*item.Counterpart)
			if cErr != nil {
				failed++
				if firstFail == nil {
					firstFail = cErr
				}
				runItem("failed", item.Source.Path, cErr.Error())
				continue
			}
			if cReason != "" {
				staleSkipped++
				recordApplySkipped(&skippedItems, item.Source.Path, "other_"+cReason)
				continue
			}
			if same, serr := sameFilePaths(item.Source.Path, item.Counterpart.Path); serr == nil && same {
				staleSkipped++
				recordApplySkipped(&skippedItems, item.Source.Path, "same_file")
				continue
			}
		}
		plannedBytes += item.Source.Size
		volRoot, _ := volumeRootForUndoPath(item.Source.Path)
		byVol[volRoot] += item.Source.Size
		valid = append(valid, item)
	}

	canUndo := !permanentFlag
	preflightReason := ""
	if canUndo && len(valid) > 0 {
		ok, reason, perr := checkRecyclePreflight(byVol)
		if perr != nil {
			return perr
		}
		if !ok {
			canUndo = false
			preflightReason = reason
		}
	}

	if dryRun {
		storage := "recycle-bin"
		if !canUndo {
			storage = "none"
		}
		runNumber("plannedFiles", int64(len(valid)))
		runNumber("plannedBytes", plannedBytes)
		runNumber("plannedFreeBytes", plannedBytes)
		runNumber("staleSkipped", staleSkipped)
		runNumber("skippedFiles", staleSkipped)
		runNumber("failedFiles", failed)
		runData("dryRun", true)
		runData("planPath", planPath)
		runData("operation", "compare-delete")
		runData("undoFeasible", canUndo)
		runData("undoStorage", storage)
		if preflightReason != "" {
			runData("undoReason", preflightReason)
		}
		runData("skippedItems", skippedItems)
		fmt.Printf("Dry run (apply compare-delete): %d file(s) ready (%s, storage=%s), %d stale skipped, %d failed.\n",
			len(valid), formatBytesInt64(plannedBytes), storage, staleSkipped, failed)
		return firstFail
	}

	var deletedFiles, freedBytes int64
	var actedItems []fileduplicates.ActionItem
	if len(valid) > 0 {
		if !canUndo && !permanentFlag {
			return undoPreflightRefusal(preflightReason, "pass --permanent to delete permanently without undo")
		}
		summary := fmt.Sprintf("Apply compare-delete plan: %d file(s) (%s)", len(valid), formatBytesInt64(plannedBytes))
		if err := confirmUndoableOp("applying compare-delete plan", summary, yesFlag); err != nil {
			return err
		}
		if !canUndo {
			for _, item := range valid {
				if runStopRequested() {
					break
				}
				clearReadOnlyIfNeeded(item.Source.Path)
				if rerr := removeWithLockRetry(nil, item.Source.Path); rerr != nil {
					if errors.Is(rerr, fs.ErrNotExist) {
						staleSkipped++
						recordApplySkipped(&skippedItems, item.Source.Path, "missing")
						continue
					}
					failed++
					if firstFail == nil {
						firstFail = rerr
					}
					runItem("failed", item.Source.Path, rerr.Error())
					continue
				}
				deletedFiles++
				freedBytes += item.Source.Size
				recordReceiptDeleted("deleted", item.Source.Path, item.Source.Size)
				actedItems = append(actedItems, fileduplicates.ActionItem{
					Action: "deleted",
					Path:   item.Source.Path,
					Size:   item.Source.Size,
				})
			}
			if deletedFiles > 0 {
				runData("undoable", false)
				runData("storage", "none")
				runUndo(false, "none", 0)
			}
		} else {
			j, jerr := openUndoJournal(undoRunHeader{
				Operation:    "compare-delete",
				Summary:      fmt.Sprintf("apply %s", filepath.Base(planPath)),
				Undoable:     true,
				Storage:      "recycle-bin",
				PlannedFiles: int64(len(valid)),
				PlannedBytes: plannedBytes,
			})
			if jerr != nil {
				return fmt.Errorf("cannot open undo journal: %w", jerr)
			}
			for start := 0; start < len(valid); start += recycleBatchWaveSize {
				if runStopRequested() {
					break
				}
				end := start + recycleBatchWaveSize
				if end > len(valid) {
					end = len(valid)
				}
				wave := valid[start:end]
				intents := make([]undoJournalLine, len(wave))
				paths := make([]string, len(wave))
				for wi, item := range wave {
					absTarget := filepath.Clean(item.Source.Path)
					if !filepath.IsAbs(absTarget) {
						if a, aerr := fsx.Abs(absTarget); aerr == nil {
							absTarget = a
						}
					}
					volRoot, _ := volumeRootForUndoPath(absTarget)
					intents[wi] = undoJournalLine{
						Seq:        start + wi + 1,
						Op:         undoOpDelete,
						Phase:      undoPhaseIntent,
						Src:        absTarget,
						Size:       item.Source.Size,
						FileCount:  1,
						VolumeRoot: volRoot,
					}
					paths[wi] = absTarget
				}
				_ = j.recordEntries(intents)

				recs, rerrs := recyclePathsWithLockRetry(nil, paths)
				completions := make([]undoJournalLine, 0, len(wave))
				var atomicStop bool
				for wi, item := range wave {
					seq := start + wi + 1
					if rerrs[wi] != nil {
						completions = append(completions, undoJournalLine{Seq: seq, Op: undoOpDelete, Phase: undoPhaseAborted})
						if errors.Is(rerrs[wi], fs.ErrNotExist) {
							staleSkipped++
							recordApplySkipped(&skippedItems, item.Source.Path, "missing")
							continue
						}
						failed++
						if firstFail == nil {
							firstFail = rerrs[wi]
						}
						runItem("failed", item.Source.Path, rerrs[wi].Error())
						if isAtomicMode() {
							atomicStop = true
						}
						continue
					}
					completions = append(completions, undoJournalLine{
						Seq:         seq,
						Op:          undoOpDelete,
						Phase:       undoPhaseDone,
						VolumeRoot:  recs[wi].VolumeRoot,
						RecycleInfo: recs[wi].InfoPath,
						RecycleData: recs[wi].DataPath,
					})
					deletedFiles++
					freedBytes += item.Source.Size
					recordReceiptDeleted("deleted", item.Source.Path, item.Source.Size)
					actedItems = append(actedItems, fileduplicates.ActionItem{
						Action: "deleted",
						Path:   item.Source.Path,
						Size:   item.Source.Size,
					})
				}
				_ = j.recordEntries(completions)
				if atomicStop {
					break
				}
			}
			status := "completed"
			if runStopRequested() {
				status = "stopped"
			} else if failed > 0 {
				if deletedFiles > 0 {
					status = "partial"
				} else {
					status = "failed"
				}
			}
			_ = j.closeFinish(status, deletedFiles, freedBytes, freedBytes)
			if isAtomicMode() && (failed > 0 || runStopRequested()) {
				if deletedFiles > 0 {
					report := performAtomicRollback(j.runID)
					recordAtomicRollbackOutcome(report, j.runID, "recycle-bin")
					runNumber("runId", j.runID)
					runData("runId", j.runID)
					if report.RollbackClean {
						deletedFiles = 0
						freedBytes = 0
						actedItems = nil
						runData("undoable", false)
						runData("storage", "none")
					} else {
						runData("undoable", true)
						runData("storage", "recycle-bin")
					}
				} else {
					runNumber("runId", j.runID)
					runData("runId", j.runID)
					runData("undoable", false)
					runData("storage", "none")
					recordAtomicRollbackOutcome(atomicRollbackReport{Enabled: true, RolledBack: false, RollbackClean: true}, 0, "none")
				}
			} else {
				runNumber("runId", j.runID)
				runData("runId", j.runID)
				if deletedFiles > 0 {
					runData("undoable", true)
					runData("storage", "recycle-bin")
					runUndo(true, "recycle-bin", j.runID)
				}
				if status == "completed" {
					recordAtomicSuccess()
				}
			}
		}
	}

	runNumber("deletedFiles", deletedFiles)
	runNumber("freedBytes", freedBytes)
	runNumber("staleSkipped", staleSkipped)
	runNumber("skippedFiles", staleSkipped)
	runNumber("failedFiles", failed)
	runData("planPath", planPath)
	runData("operation", "compare-delete")
	runData("skippedItems", skippedItems)
	runData("actedItems", actedItems)
	fmt.Printf("Applied compare-delete plan: %d file(s) deleted (%s), %d stale skipped, %d failed.\n",
		deletedFiles, formatBytesInt64(freedBytes), staleSkipped, failed)
	return firstFail
}

func applyRestorePlan(plan *OperationPlan, planPath string, yesFlag, permanentFlag, dryRun bool, hl *HistoryLogger) error {
	if len(plan.Items) == 0 {
		return exitClassf(10, "restore plan %q contains no restore item", planPath)
	}
	if sealed, _ := plan.Options["sealed"].(bool); sealed {
		return exitClassf(10, "sealed backup restore plans do not store credentials; run filedo restore %q directly with your credential", plan.Items[0].Source.Path)
	}
	item := plan.Items[0]
	var skippedItems []fileduplicates.PlanSkipItem
	sReason, sErr := verifyPlanSnapshot(item.Source)
	if sErr != nil {
		return sErr
	}
	if sReason != "" {
		recordApplySkipped(&skippedItems, item.Source.Path, sReason)
		runNumber("staleSkipped", int64(1))
		runNumber("skippedFiles", int64(1))
		runData("planPath", planPath)
		runData("operation", "restore")
		runData("skippedItems", skippedItems)
		fmt.Printf("Skipped (%s): %s\n", sReason, item.Source.Path)
		return nil
	}
	if item.Destination != nil {
		dReason, dErr := verifyPlanSnapshot(*item.Destination)
		if dErr != nil {
			return dErr
		}
		if dReason == "" && item.Destination.Exists && item.Destination.IsDir {
			if entries, rerr := os.ReadDir(item.Destination.Path); rerr == nil && len(entries) > 0 {
				dReason = "changed"
			}
		}
		if dReason != "" {
			recordApplySkipped(&skippedItems, item.Destination.Path, dReason)
			runNumber("staleSkipped", int64(1))
			runNumber("skippedFiles", int64(1))
			runData("planPath", planPath)
			runData("operation", "restore")
			runData("skippedItems", skippedItems)
			fmt.Printf("Skipped (%s): %s\n", dReason, item.Destination.Path)
			return nil
		}
	}

	if dryRun {
		runNumber("plannedFiles", plan.Summary.PlannedFiles)
		runNumber("plannedBytes", plan.Summary.PlannedBytes)
		runNumber("staleSkipped", int64(0))
		runData("dryRun", true)
		runData("planPath", planPath)
		runData("operation", "restore")
		fmt.Printf("Dry run (apply restore): %s -> %s (%d file(s), %s).\n",
			item.Source.Path, plan.Destination, plan.Summary.PlannedFiles, formatBytesInt64(plan.Summary.PlannedBytes))
		return nil
	}

	suffix, _ := plan.Options["suffix"].(bool)
	delAfter, _ := plan.Options["del"].(bool)
	planPermanent, _ := plan.Options["permanent"].(bool)
	toDest, _ := plan.Options["to"].(string)
	haveTo := strings.TrimSpace(toDest) != ""
	o := &backupOpts{
		src:       item.Source.Path,
		to:        toDest,
		haveTo:    haveTo,
		suffix:    suffix,
		del:       delAfter,
		yes:       yesFlag,
		permanent: permanentFlag || planPermanent,
		level:     -1,
	}
	return runRestore(o, hl)
}
