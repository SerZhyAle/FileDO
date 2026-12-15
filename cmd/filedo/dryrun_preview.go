package main

import (
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"strings"

	"filedo/vdisk"
)

func runCopyDryRun(verb, sourcePath, targetPath string, policy ConflictPolicy, allowPermanent bool, planOut string) error {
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
	replace := policy == ConflictReplace
	if policy == ConflictReplace || policy == ConflictNewer {
		if err := checkUndoProtectedPath(dstNorm); err != nil {
			return err
		}
	}

	srcInfo, err := os.Stat(srcNorm)
	if err != nil {
		return preRunError(fmt.Errorf("source path is not accessible: %s: %w", srcNorm, err))
	}

	var (
		plannedCopy          int64
		plannedReplace       int64
		plannedRename        int64
		plannedDirs          int64
		plannedBytes         int64
		plannedTransferBytes int64
		alreadyThere         int64
		conflicts            int64
		skipped              int64
		skippedOlder         int64
		skippedTie           int64
		unreadable           int64
		excludes             = newCopyExcludeTracker(copyExcludes)
		rbByVol              = make(map[string]int64)
		planItems            []OperationPlanItem
		collisions           caseCollisionIndex
		reserved             = make(map[string]bool)
		firstErr             error
	)

	addPlanItem := func(act, s, d string, isReplace bool) {
		if planOut == "" {
			return
		}
		srcSnap, sErr := snapshotPathOnDisk(s)
		dstSnap, dErr := snapshotPathOnDisk(d)
		if sErr == nil && dErr == nil {
			planItems = append(planItems, OperationPlanItem{
				Action:      act,
				Source:      srcSnap,
				Destination: &dstSnap,
				Replace:     isReplace,
			})
		} else {
			unreadable++
			skipped++
			if sErr != nil {
				runItem("failed", s, sErr.Error())
			} else {
				runItem("failed", d, dErr.Error())
			}
		}
	}

	recordOne := func(s string, si os.FileInfo, d string) {
		if policy != ConflictDefault && policy != ConflictKeep {
			if err := checkUndoProtectedPath(d); err != nil {
				if firstErr == nil {
					firstErr = err
				}
				return
			}
			di, lerr := os.Lstat(d)
			if lerr != nil && !errors.Is(lerr, os.ErrNotExist) {
				unreadable++
				skipped++
				runItem("failed", d, lerr.Error())
				return
			}
			if errors.Is(lerr, os.ErrNotExist) {
				reserved[strings.ToLower(filepath.Clean(d))] = true
				plannedCopy++
				plannedBytes += si.Size()
				plannedTransferBytes += si.Size()
				addPlanItem("copy", s, d, false)
				return
			}
			if di.IsDir() || !di.Mode().IsRegular() {
				switch policy {
				case ConflictFail:
					conflicts++
					skipped++
					runConflictItem("conflict", d, "", string(ConflictFail), "destination already exists (not a regular file)")
				case ConflictRename:
					cand, rerr := conflictRenamePath(d, false, reserved)
					if rerr != nil {
						unreadable++
						skipped++
						runItem("failed", d, rerr.Error())
						return
					}
					plannedCopy++
					plannedRename++
					plannedBytes += si.Size()
					plannedTransferBytes += si.Size()
					runConflictItem("renamed", d, cand, string(ConflictRename), "would write numbered copy")
					addPlanItem("copy", s, cand, false)
				default:
					unreadable++
					skipped++
					runItem("failed", d, fmt.Sprintf("cannot replace non-file destination %q", d))
				}
				return
			}
			exists, differs, _, cerr := copyReplaceNeedsUpdate(s, si, d)
			if cerr != nil {
				unreadable++
				skipped++
				runItem("failed", d, cerr.Error())
				return
			}
			if exists && !differs {
				alreadyThere++
				return
			}
			switch policy {
			case ConflictFail:
				conflicts++
				skipped++
				runConflictItem("conflict", d, "", string(ConflictFail), "destination already exists")
			case ConflictNewer:
				switch newerCompare(si.ModTime(), di.ModTime()) {
				case newerSrcOlder:
					skippedOlder++
					skipped++
					runConflictItem("skipped", d, "", string(ConflictNewer), "skipped-older")
				case newerTie:
					skippedTie++
					skipped++
					runConflictItem("skipped", d, "", string(ConflictNewer), "skipped-tie")
				default:
					plannedReplace++
					plannedBytes += si.Size()
					plannedTransferBytes += si.Size()
					volRoot, _ := volumeRootForUndoPath(d)
					rbByVol[volRoot] += di.Size()
					runConflictItem("replaced", d, "", string(ConflictNewer), "would replace older destination")
					addPlanItem("replace", s, d, true)
				}
			case ConflictRename:
				cand, rerr := conflictRenamePath(d, false, reserved)
				if rerr != nil {
					unreadable++
					skipped++
					runItem("failed", d, rerr.Error())
					return
				}
				plannedCopy++
				plannedRename++
				plannedBytes += si.Size()
				plannedTransferBytes += si.Size()
				runConflictItem("renamed", d, cand, string(ConflictRename), "would write numbered copy")
				addPlanItem("copy", s, cand, false)
			default: // ConflictReplace
				plannedReplace++
				plannedBytes += si.Size()
				plannedTransferBytes += si.Size()
				volRoot, _ := volumeRootForUndoPath(d)
				rbByVol[volRoot] += di.Size()
				runConflictItem("replaced", d, "", string(ConflictReplace), "would replace existing destination")
				addPlanItem("replace", s, d, true)
			}
			return
		}

		v, verr := skipDecision(si, d)
		switch v {
		case copyNeeded, copyReplaceEmpty:
			plannedCopy++
			plannedBytes += si.Size()
			plannedTransferBytes += si.Size()
			addPlanItem("copy", s, d, false)
		case skipAlreadyCopied:
			alreadyThere++
		case skipTargetDiffers:
			conflicts++
			skipped++
			runConflictItem("conflict", d, "", string(ConflictKeep), "target already exists with different size or time")
		default:
			unreadable++
			skipped++
			reason := "could not check destination"
			if verr != nil {
				reason = verr.Error()
			}
			runItem("failed", d, reason)
		}
	}

	if srcInfo.IsDir() {
		werr := copyWalk(srcNorm, func(path string, info os.FileInfo, walkErr error) error {
			if runStopRequested() {
				return filepath.SkipAll
			}
			if walkErr != nil {
				unreadable++
				skipped++
				runItem("failed", path, walkErr.Error())
				return nil
			}
			rel, rerr := filepath.Rel(srcNorm, path)
			if rerr != nil {
				unreadable++
				skipped++
				return nil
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
				skipped++
				return nil
			}
			if _, lost := collisions.winner(path); lost {
				skipped++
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
					}
					if _, lerr := os.Lstat(dstDir); errors.Is(lerr, os.ErrNotExist) {
						plannedDirs++
					}
				}
				return nil
			}
			if !info.Mode().IsRegular() || isPartialName(info.Name()) {
				skipped++
				return nil
			}
			recordOne(path, info, filepath.Join(dstNorm, rel))
			if firstErr != nil {
				return firstErr
			}
			return nil
		})
		if werr != nil {
			return werr
		}
		if runStopRequested() {
			return errRunStopped
		}
	} else {
		if _, excluded := excludes.matchFile(srcNorm, srcInfo.Name(), srcInfo.Name()); !excluded {
			resolvedDst, serr := resolveSingleFileTargetNoCreate(verb, srcNorm, dstNorm)
			if serr != nil {
				return serr
			}
			recordOne(srcNorm, srcInfo, resolvedDst)
			if firstErr != nil {
				return firstErr
			}
		}
	}

	undoFeasible := false
	undoStorage := "none"
	undoReason := ""
	if !allowPermanent {
		if len(rbByVol) == 0 {
			undoFeasible = true
			undoStorage = "in-place"
		} else {
			ok, reason, perr := checkRecyclePreflight(rbByVol)
			if perr != nil {
				return perr
			}
			if ok {
				undoFeasible = true
				undoStorage = "recycle-bin"
			} else {
				undoFeasible = false
				undoStorage = "none"
				undoReason = reason
			}
		}
	}

	plannedFiles := plannedCopy + plannedReplace
	runNumber("plannedFiles", plannedFiles)
	runNumber("plannedCopyFiles", plannedCopy)
	runNumber("plannedReplaceFiles", plannedReplace)
	if plannedRename > 0 {
		runNumber("plannedRenameFiles", plannedRename)
	}
	if plannedDirs > 0 {
		runNumber("plannedDirs", plannedDirs)
	}
	if skippedOlder > 0 {
		runNumber("skippedOlderFiles", skippedOlder)
	}
	if skippedTie > 0 {
		runNumber("skippedTieFiles", skippedTie)
	}
	runNumber("plannedBytes", plannedBytes)
	runNumber("plannedTransferBytes", plannedTransferBytes)
	runNumber("alreadyThereFiles", alreadyThere)
	runNumber("conflicts", conflicts)
	runNumber("skippedFiles", skipped)
	runNumber("unreadableFiles", unreadable)
	runNumber("copiedFiles", int64(0))
	runNumber("copiedBytes", int64(0))

	data := map[string]interface{}{
		"dryRun":               true,
		"verb":                 verb,
		"source":               srcNorm,
		"destination":          dstNorm,
		"replace":              replace,
		"keepEmptyDirs":        !copySkipEmptyDirs,
		"undoFeasible":         undoFeasible,
		"undoStorage":          undoStorage,
		"requiresConfirmation": false,
	}
	if policy != ConflictDefault {
		data["conflictPolicy"] = string(policy)
	}
	if undoReason != "" {
		data["undoReason"] = undoReason
	}
	runSetData(data)
	excludes.recordOutcome()

	if planOut != "" {
		optsMap := map[string]interface{}{
			"replace":        replace,
			"allowPermanent": allowPermanent,
			"keepEmptyDirs":  !copySkipEmptyDirs,
		}
		if policy != ConflictDefault {
			optsMap["onConflict"] = string(policy)
		}
		if dirs := copyExcludes.dirRuleSpecs(); len(dirs) > 0 {
			optsMap["excludeDir"] = dirs
		}
		if files := copyExcludes.fileRuleSpecs(); len(files) > 0 {
			optsMap["excludeFile"] = files
		}
		plan := &OperationPlan{
			SchemaVersion: OperationPlanSchemaVersion,
			Operation:     "copy",
			Verb:          verb,
			Source:        srcNorm,
			Destination:   dstNorm,
			Options:       optsMap,
			Summary: OperationPlanSummary{
				PlannedFiles:         plannedFiles,
				PlannedBytes:         plannedBytes,
				PlannedTransferBytes: plannedTransferBytes,
				Conflicts:            conflicts,
				Skipped:              skipped,
			},
			Items: planItems,
		}
		if _, err := writeOperationPlan(planOut, plan); err != nil {
			return err
		}
	}

	exSuffix := ""
	if exText := excludes.summaryText(); exText != "" {
		exSuffix = ", " + exText
	}
	fmt.Printf("Dry run (%s): would copy %d file(s), replace %d file(s), rename %d file(s) (%s), already there %d, conflicts %d, skipped %d%s; nothing written.\n",
		verb, plannedCopy, plannedReplace, plannedRename, formatBytesInt64(plannedTransferBytes), alreadyThere, conflicts, skipped, exSuffix)
	return nil
}

func runVdDryRun(verb string, rest []string, batch bool) error {
	switch verb {
	case "info", "verify", "list", "status", "disks":
		return refuseDryRunOnReadOnly("vd "+verb, "it is a read-only virtual disk query")
	}

	data := map[string]interface{}{
		"dryRun":       true,
		"verb":         "vd " + verb,
		"undoFeasible": false,
		"undoStorage":  "none",
	}

	var plannedFiles int64
	var plannedBytes int64
	var plannedFreeBytes int64
	target := ""
	if len(rest) > 0 {
		target = rest[0]
		data["target"] = target
	}

	switch verb {
	case "new":
		if len(rest) < 2 {
			return vdUsagef("vd new needs a path and a size: filedo vd new <path> <size> [plain|fast|ram] [label <text>]")
		}
		mb, err := parseSize(rest[1])
		if err != nil {
			return vdUsagef("the second word of vd new is the size, like 20G, 512M or 1.5T")
		}
		if !isFddPath(target) {
			return vdUsagef("a container file ends in .fdd: %s", target)
		}
		if _, err := os.Stat(target); err == nil {
			return vdUsagef("%s exists; vd new never overwrites a file", target)
		}
		plannedFiles = 1
		plannedBytes = int64(mb) << 20
	case "run":
		return vdRunDryRun(rest, batch)
	case "seal", "clone", "export", "image":
		if len(rest) < 2 {
			return vdUsagef("vd %s needs a source and destination path", verb)
		}
		dst := rest[1]
		if _, err := os.Stat(dst); err == nil {
			return vdUsagef("%s exists; %s never overwrites an existing file", dst, verb)
		}
		if info, err := vdisk.Inspect(target); err == nil {
			plannedBytes = info.LogicalSize
			data["containerId"] = info.ContainerID
		}
		plannedFiles = 1
		data["destination"] = dst
	case "compact", "grow", "format", "chkdsk", "pass", "destroy", "mount", "unmount", "save":
		if len(rest) < 1 {
			return vdUsagef("vd %s needs a container path", verb)
		}
		if info, err := vdisk.Inspect(target); err == nil {
			data["containerId"] = info.ContainerID
			if verb == "compact" || verb == "grow" || verb == "format" || verb == "pass" || verb == "destroy" {
				if err := vdRefuseMounted(target, info, verb); err != nil {
					return err
				}
			}
			plannedFiles = 1
			if verb == "destroy" {
				plannedFreeBytes = info.FileSize
			} else {
				plannedBytes = info.FileSize
			}
		} else if !errors.Is(err, os.ErrNotExist) {
			return err
		} else {
			plannedFiles = 1
		}
	default:
		plannedFiles = 1
	}

	runNumber("plannedFiles", plannedFiles)
	runNumber("plannedBytes", plannedBytes)
	if plannedFreeBytes > 0 {
		runNumber("plannedFreeBytes", plannedFreeBytes)
	}
	runSetData(data)
	fmt.Printf("Dry run: vd %s", verb)
	if target != "" {
		fmt.Printf(" on %s", target)
	}
	fmt.Println("; nothing modified.")
	return nil
}

func runFdsecRegisterDryRun(sub string, args []string) error {
	allUsers := false
	for _, a := range args {
		switch strings.ToLower(a) {
		case "-all-users", "--all-users", "-allusers":
			allUsers = true
		default:
			return usagef("unknown option %q for fdsec %s: %s", a, sub, fdsecRegisterUsage)
		}
	}
	if os.Getenv(fdsecAsPackagedEnv) == "1" || fdsecHasPackageIdentity() {
		return usagef("fdsec %s is not available in the Microsoft Store build: Windows keeps a packaged app's registry writes to the app itself, so Explorer would never see them. The Store build brings its own File DO.. menu and .fd-sec file type with the package; the MSI installer, the winget package and the zip register theirs with this command", sub)
	}
	scope := "HKCU"
	if allUsers {
		scope = "HKLM"
	}
	runNumber("plannedFiles", int64(0))
	runData("dryRun", true)
	runData("action", sub)
	runData("scope", scope)
	runData("undoFeasible", true)
	runData("undoStorage", "registry")
	fmt.Printf("Dry run: would %s Explorer shell integration under %s; registry untouched.\n", sub, scope)
	return nil
}

func runUndoDryRun(runID int64, st *undoRunState) error {
	var planned, conflicts, lost int
	var plannedBytes int64
	previewUndoEntries(st, map[int64]bool{}, &planned, &conflicts, &lost, &plannedBytes)
	runNumber("runId", runID)
	runNumber("plannedFiles", planned)
	runNumber("plannedBytes", plannedBytes)
	runNumber("conflicts", conflicts)
	runNumber("lostCount", lost)
	runNumber("restoredCount", 0)
	runData("dryRun", true)
	runData("runId", runID)
	runData("operation", st.Header.Operation)
	runData("undoFeasible", false)
	runData("undoStorage", "none")
	fmt.Printf("Dry run (undo run %d, %s): %d item(s) (%s), %d conflict(s), %d lost; nothing changed.\n",
		runID, st.Header.Operation, planned, formatBytesInt64(plannedBytes), conflicts, lost)
	return nil
}

func previewUndoEntries(st *undoRunState, visited map[int64]bool, planned, conflicts, lost *int, plannedBytes *int64) {
	if st == nil {
		return
	}
	if st.Header.RunID > 0 {
		visited[st.Header.RunID] = true
	}
	for i := len(st.Entries) - 1; i >= 0; i-- {
		e := st.Entries[i]
		if e.Phase == undoPhaseAborted || e.Phase == undoPhaseIntent || e.UndoStatus == "restored" {
			continue
		}
		if e.Op == undoOpCreateDir {
			if info, err := os.Lstat(e.Dst); err == nil {
				if !info.IsDir() || isInspectReparseLink(e.Dst, info) {
					*conflicts++
					reason := "a file now occupies the created folder path"
					if info.IsDir() {
						reason = "a reparse point now occupies the created folder path"
					}
					runItem("conflict", e.Dst, reason)
				} else if st.Header.Operation == "mkdir" {
					*planned++
				}
			}
			continue
		}
		if e.Op == undoOpChildRun {
			if e.ChildRunID <= 0 || visited[e.ChildRunID] {
				continue
			}
			childSt, cerr := loadUndoRun(e.ChildRunID)
			if cerr != nil {
				*lost++
				runItem("lost", fmt.Sprintf("run %d", e.ChildRunID), "child undo run was not found")
				continue
			}
			if childSt.Undone != nil && childSt.Undone.Status == "undone" {
				continue
			}
			previewUndoEntries(childSt, visited, planned, conflicts, lost, plannedBytes)
			continue
		}

		*planned++
		*plannedBytes += e.Size
		switch e.Op {
		case undoOpDelete, undoOpDeleteDir:
			if fileExists(e.Src) {
				*conflicts++
				runItem("conflict", e.Src, "a file already exists at the original path")
			} else if !undoRecycle.Exists(recycleRecord{InfoPath: e.RecycleInfo, DataPath: e.RecycleData, VolumeRoot: e.VolumeRoot}) {
				*lost++
				runItem("lost", e.Src, "missing from the Windows Recycle Bin")
			}
		case undoOpReplace:
			rec := recycleRecord{InfoPath: e.RecycleInfo, DataPath: e.RecycleData, VolumeRoot: e.VolumeRoot}
			if !undoRecycle.Exists(rec) {
				*lost++
				runItem("lost", e.Dst, "previous version is no longer in the Windows Recycle Bin")
			} else if e.Phase != undoPhaseRecycled && fileExists(e.Dst) {
				match, merr := fileMatchesExpected(e.Dst, e.NewSize, e.NewMtime, e.NewSha256)
				if merr == nil && !match {
					*conflicts++
					runItem("conflict", e.Dst, "destination was modified after the replace run")
				}
			}
		case undoOpCreate:
			if fileExists(e.Dst) {
				match, merr := fileMatchesExpected(e.Dst, e.NewSize, e.NewMtime, e.NewSha256)
				if merr == nil && !match {
					*conflicts++
					runItem("conflict", e.Dst, "copied file was modified after the run")
				}
			}
		case undoOpMove, undoOpMoveReplace:
			if fileExists(e.Src) {
				*conflicts++
				runItem("conflict", e.Src, "a file already exists at the original path")
			} else if !fileExists(e.Dst) {
				*lost++
				runItem("lost", e.Dst, "moved file is no longer at its destination")
			}
		case undoOpMoveCross:
			srcRec := recycleRecord{InfoPath: e.RecycleInfo, DataPath: e.RecycleData, VolumeRoot: e.VolumeRoot}
			if fileExists(e.Src) {
				*conflicts++
				runItem("conflict", e.Src, "a file already exists at the original path")
			} else if e.Phase == undoPhaseDone && !undoRecycle.Exists(srcRec) {
				*lost++
				runItem("lost", e.Src, "original file is no longer in the Windows Recycle Bin")
			}
		}
	}
}
