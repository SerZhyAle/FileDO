package main

import (
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"strings"

	"filedo/fsx"
	"filedo/vdisk"
)

// maxDryRunPreviewItems bounds the inline preview list in copy/move --dry-run
// JSON answers (matching maxSelectInlineItems); the full count sits in previewTotal.
const maxDryRunPreviewItems = 50

// dryRunPreviewItem is one resolved source-to-destination entry in a copy or
// move dry-run preview (FILEDO-1436).
type dryRunPreviewItem struct {
	Source      string `json:"source"`
	Destination string `json:"destination"`
	Action      string `json:"action"`
	Policy      string `json:"policy,omitempty"`
}

type dryRunPreviewCollector struct {
	items []dryRunPreviewItem
	total int
}

func (c *dryRunPreviewCollector) add(src, dst, action, policy string) {
	c.total++
	if len(c.items) < maxDryRunPreviewItems {
		c.items = append(c.items, dryRunPreviewItem{
			Source:      redactCredentialText(src),
			Destination: redactCredentialText(dst),
			Action:      action,
			Policy:      policy,
		})
	}
}

func (c *dryRunPreviewCollector) publish(data map[string]interface{}) {
	items := c.items
	if items == nil {
		items = []dryRunPreviewItem{}
	}
	data["preview"] = items
	data["previewTotal"] = c.total
	data["previewTruncated"] = c.total > len(items)
}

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
	checkProtectedTarget := policy != ConflictDefault && policy != ConflictKeep
	if checkProtectedTarget {
		if err := checkCreationProtectedPath(dstNorm); err != nil {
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
		planFolders          []OperationPlanFolder
		blockedFolders       []OperationPlanFolder
		collisions           caseCollisionIndex
		reserved             = make(map[string]bool)
		preview              dryRunPreviewCollector
		firstErr             error
	)

	addPlanItem := func(act, s, d string, isReplace bool, decision string) {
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
				Decision:    decision,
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
		if checkProtectedTarget {
			if err := checkCreationProtectedPath(d); err != nil {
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
				preview.add(s, d, "copy", "")
				addPlanItem("copy", s, d, false, "")
				return
			}
			if di.IsDir() || !di.Mode().IsRegular() {
				switch policy {
				case ConflictFail:
					conflicts++
					skipped++
					preview.add(s, d, "conflict", string(ConflictFail))
					runConflictItem("conflict", d, "", string(ConflictFail), "destination already exists (not a regular file)")
				case ConflictRename:
					cand, rerr := conflictRenamePath(d, false, reserved)
					if rerr != nil {
						unreadable++
						skipped++
						runItem("failed", d, rerr.Error())
						return
					}
					if firstErr = checkInstallFile(cand, false); firstErr != nil {
						return
					}
					plannedCopy++
					plannedRename++
					plannedBytes += si.Size()
					plannedTransferBytes += si.Size()
					preview.add(s, cand, "rename", string(ConflictRename))
					runConflictItem("renamed", d, cand, string(ConflictRename), "would write numbered copy")
					addPlanItem("copy", s, cand, false, "")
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
				preview.add(s, d, "already-there", "")
				return
			}
			switch policy {
			case ConflictFail:
				conflicts++
				skipped++
				preview.add(s, d, "conflict", string(ConflictFail))
				runConflictItem("conflict", d, "", string(ConflictFail), "destination already exists")
			case ConflictNewer:
				switch newerCompare(si.ModTime(), di.ModTime()) {
				case newerSrcOlder:
					skippedOlder++
					skipped++
					preview.add(s, d, "skip", string(ConflictNewer))
					runConflictItem("skipped", d, "", string(ConflictNewer), "skipped-older")
				case newerTie:
					skippedTie++
					skipped++
					preview.add(s, d, "skip", string(ConflictNewer))
					runConflictItem("skipped", d, "", string(ConflictNewer), "skipped-tie")
				default:
					plannedReplace++
					plannedBytes += si.Size()
					plannedTransferBytes += si.Size()
					volRoot, _ := volumeRootForUndoPath(d)
					rbByVol[volRoot] += di.Size()
					preview.add(s, d, "replace", string(ConflictNewer))
					runConflictItem("replaced", d, "", string(ConflictNewer), "would replace older destination")
					addPlanItem("replace", s, d, true, planDecisionForPolicy(policy))
				}
			case ConflictRename:
				cand, rerr := conflictRenamePath(d, false, reserved)
				if rerr != nil {
					unreadable++
					skipped++
					runItem("failed", d, rerr.Error())
					return
				}
				if firstErr = checkInstallFile(cand, false); firstErr != nil {
					return
				}
				plannedCopy++
				plannedRename++
				plannedBytes += si.Size()
				plannedTransferBytes += si.Size()
				preview.add(s, cand, "rename", string(ConflictRename))
				runConflictItem("renamed", d, cand, string(ConflictRename), "would write numbered copy")
				addPlanItem("copy", s, cand, false, "")
			default: // ConflictReplace
				plannedReplace++
				plannedBytes += si.Size()
				plannedTransferBytes += si.Size()
				volRoot, _ := volumeRootForUndoPath(d)
				rbByVol[volRoot] += di.Size()
				preview.add(s, d, "replace", string(ConflictReplace))
				runConflictItem("replaced", d, "", string(ConflictReplace), "would replace existing destination")
				addPlanItem("replace", s, d, true, planDecisionForPolicy(policy))
			}
			return
		}

		v, verr := skipDecision(si, d)
		if jsonRefusalReason(verr) == reasonProtectedTarget {
			firstErr = verr
			return
		}
		switch v {
		case copyNeeded, copyReplaceEmpty:
			plannedCopy++
			plannedBytes += si.Size()
			plannedTransferBytes += si.Size()
			preview.add(s, d, "copy", "")
			addPlanItem("copy", s, d, false, "")
		case skipAlreadyCopied:
			alreadyThere++
			preview.add(s, d, "already-there", "")
		case skipTargetDiffers:
			conflicts++
			skipped++
			preview.add(s, d, "conflict", string(ConflictKeep))
			runConflictItem("conflict", d, "", string(ConflictKeep), "target already exists with different size or time")
			// The kept item stays in the plan with its own decision, so the
			// plan can be edited to replace, rename or keep the newer per item.
			addPlanItem("keep", s, d, false, planDecisionKeep)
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

	folderClash := func(folder, file string) {
		if planOut != "" {
			blockedFolders = append(blockedFolders, OperationPlanFolder{Source: folder, Destination: file})
		}
		conflicts++
		skipped++
		runConflictItem("conflict", file, "", string(ConflictKeep), fileInPlaceText(file))
	}
	if srcInfo.IsDir() {
		werr := copyTreeWalk(srcNorm, func(path string, info os.FileInfo, walkErr error) error {
			if runStopRequested() {
				return filepath.SkipAll
			}
			if walkErr != nil {
				unreadable++
				skipped++
				runItem("failed", path, walkErr.Error())
				return nil
			}
			rel, rerr := fsx.Rel(srcNorm, path)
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
						dstDir = fsx.Under(dstNorm, rel)
						if checkProtectedTarget {
							if err := checkCreationProtectedPath(dstDir); err != nil {
								return err
							}
						}
					}
					di, lerr := os.Stat(dstDir)
					if lerr == nil && !di.IsDir() {
						folderClash(path, dstDir)
						return filepath.SkipDir
					}
					if errors.Is(lerr, os.ErrNotExist) {
						plannedDirs++
						planFolders = append(planFolders, OperationPlanFolder{Source: path, Destination: dstDir})
					}
				}
				return nil
			}
			if !info.Mode().IsRegular() || isPartialName(info.Name()) {
				skipped++
				return nil
			}
			if copySkipEmptyDirs {
				if file := fileInPlaceOfFolder(filepath.Dir(fsx.Under(dstNorm, rel))); file != "" {
					folderClash(filepath.Dir(path), file)
					return nil
				}
			}
			recordOne(path, info, fsx.Under(dstNorm, rel))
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
			targetForSingle := dstNorm
			if (strings.HasSuffix(targetPath, `\`) || strings.HasSuffix(targetPath, "/")) && !strings.HasSuffix(targetForSingle, `\`) {
				targetForSingle += `\`
			}
			resolvedDst, serr := resolveSingleFileTargetNoCreate(verb, srcNorm, targetForSingle)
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
	preview.publish(data)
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
		if kept := copyExcludes.keepDirRuleSpecs(); len(kept) > 0 {
			optsMap["keepDir"] = kept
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
			Items:   planItems,
			Folders: planFolders,

			BlockedFolders: blockedFolders,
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
	affectedPaths := collectUndoAffectedPaths(st, map[int64]bool{})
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
	runData("affectedPaths", affectedPaths)
	fmt.Printf("Dry run (undo run %d, %s): %d item(s) (%s), %d conflict(s), %d lost; nothing changed.\n",
		runID, st.Header.Operation, planned, formatBytesInt64(plannedBytes), conflicts, lost)
	return nil
}

// collectUndoAffectedPaths lists the distinct filesystem paths an undo run
// would touch, following child runs and omitting aborted, intent, restored, and
// non-filesystem scheduler-task entries. Always returns a non-nil slice so JSON
// output distinguishes an empty list ([]) from an omitted field on older builds.
func collectUndoAffectedPaths(st *undoRunState, visited map[int64]bool) []string {
	out := []string{}
	seen := make(map[string]struct{})
	collectUndoAffectedPathsInto(st, visited, seen, &out)
	return out
}

func collectUndoAffectedPathsInto(st *undoRunState, visited map[int64]bool, seen map[string]struct{}, out *[]string) {
	if st == nil {
		return
	}
	if st.Header.RunID > 0 {
		visited[st.Header.RunID] = true
	}
	add := func(p string) {
		if strings.TrimSpace(p) == "" {
			return
		}
		key := strings.ToLower(p)
		if _, dup := seen[key]; dup {
			return
		}
		seen[key] = struct{}{}
		*out = append(*out, p)
	}
	for i := len(st.Entries) - 1; i >= 0; i-- {
		e := st.Entries[i]
		if e == nil || e.Phase == undoPhaseAborted || e.Phase == undoPhaseIntent || e.UndoStatus == "restored" {
			continue
		}
		switch e.Op {
		case undoOpChildRun:
			if e.ChildRunID <= 0 || visited[e.ChildRunID] {
				continue
			}
			childSt, cerr := loadUndoRun(e.ChildRunID)
			if cerr != nil || !childSt.Header.Undoable {
				continue
			}
			if childSt.Undone != nil && childSt.Undone.Status == "undone" {
				continue
			}
			collectUndoAffectedPathsInto(childSt, visited, seen, out)
		case undoOpDelete, undoOpDeleteDir, undoOpRemoveDir, undoOpDeleteLink:
			add(e.Src)
		case undoOpReplace, undoOpCreate:
			add(e.Dst)
			add(e.PartialPath)
		case undoOpCreateDir, undoOpSetMeta, undoOpUnblock, undoOpCreateLink:
			add(e.Dst)
		case undoOpMove, undoOpMoveReplace:
			add(e.Src)
			add(e.Dst)
		case undoOpMoveCross:
			add(e.Src)
			add(e.Dst)
			add(e.PartialPath)
		case undoOpDeleteTask, undoOpCreateTask, undoOpReplaceTask:
			// Scheduler task paths are not filesystem paths.
		default:
			add(e.Src)
			add(e.Dst)
		}
	}
}

func previewUndoEntries(st *undoRunState, visited map[int64]bool, planned, conflicts, lost *int, plannedBytes *int64) {
	if st == nil {
		return
	}
	if st.Header.RunID > 0 {
		visited[st.Header.RunID] = true
	}
	elevated := undoProcessElevated()
	var protection wipeProtection
	// What the rows already passed (the later ones) take away, so an earlier row
	// does not call its place taken (FILEDO-1381).
	cleared := map[string]bool{}
	for i := len(st.Entries) - 1; i >= 0; i-- {
		e := st.Entries[i]
		if e.Phase == undoPhaseAborted || e.Phase == undoPhaseIntent || e.UndoStatus == "restored" {
			continue
		}
		if elevated && e.Op != undoOpChildRun {
			if badPath, reason := checkElevatedUndoEntryPaths(&protection, e); reason != "" {
				*conflicts++
				runItem("conflict", badPath, reason)
				continue
			}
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
				} else {
					if children, rerr := os.ReadDir(e.Dst); rerr == nil {
						empties := true
						for _, c := range children {
							empties = empties && cleared[strings.ToLower(filepath.Join(e.Dst, c.Name()))]
						}
						cleared[strings.ToLower(e.Dst)] = empties
					}
					if st.Header.Operation == "mkdir" {
						*planned++
					}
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
			rec := recycleRecord{InfoPath: e.RecycleInfo, DataPath: e.RecycleData, VolumeRoot: e.VolumeRoot}
			if backFromBin(e, rec, e.Src) {
				continue
			}
			if fileExists(e.Src) && !cleared[strings.ToLower(e.Src)] {
				*conflicts++
				runItem("conflict", e.Src, "a file already exists at the original path")
			} else if !undoRecycle.Exists(rec) {
				*lost++
				runItem("lost", e.Src, "missing from the Windows Recycle Bin")
			}
		case undoOpReplace:
			rec := recycleRecord{InfoPath: e.RecycleInfo, DataPath: e.RecycleData, VolumeRoot: e.VolumeRoot}
			if backFromBin(e, rec, e.Dst) {
				continue
			}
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
		case undoOpUnblock:
			if status, reason := checkUnblockUndo(e); status == "conflict" {
				*conflicts++
				runItem("conflict", e.Dst, reason)
			} else if status == "lost" {
				*lost++
				runItem("lost", e.Dst, reason)
			}
		case undoOpDeleteTask:
			if elevated && e.TaskXML != "" {
				if _, reason := checkElevatedTaskUndoTrust(st.Header.RunID, e); reason != "" {
					*conflicts++
					runItem("conflict", e.Src, reason)
					continue
				}
			}
			if present, err := taskPresence(e.Src); err == nil && present {
				*conflicts++
				runItem("conflict", e.Src, errTaskExists.Error())
			}
		case undoOpCreateTask, undoOpReplaceTask:
			if elevated && e.TaskXML != "" && (e.Op != undoOpReplaceTask || e.NewTaskXML != "") {
				if _, reason := checkElevatedTaskUndoTrust(st.Header.RunID, e); reason != "" {
					*conflicts++
					runItem("conflict", e.Src, reason)
					continue
				}
			}
			if status, reason := checkRegisterTaskUndo(e); status == "conflict" {
				*conflicts++
				runItem("conflict", e.Src, reason)
			} else if status == "lost" {
				*lost++
				runItem("lost", e.Src, reason)
			}
		case undoOpDeleteLink:
			if status, reason := checkDeletedLinkUndo(e); status == "conflict" {
				*conflicts++
				runItem("conflict", e.Src, reason)
			}
		case undoOpCreateLink:
			if fileExists(e.Dst) {
				if why := linkStillOurs(e); why != "" {
					*conflicts++
					runItem("conflict", e.Dst, why)
				}
			}
		case undoOpCreate:
			if why := chainArchiveSourceGone(st, e); why != "" && fileExists(e.Dst) {
				*conflicts++
				runItem("conflict", e.Dst, why)
			} else if fileExists(e.Dst) {
				match, merr := fileMatchesExpected(e.Dst, e.NewSize, e.NewMtime, e.NewSha256)
				if merr == nil && !match {
					*conflicts++
					runItem("conflict", e.Dst, "copied file was modified after the run")
				} else if merr == nil {
					cleared[strings.ToLower(e.Dst)] = true
				}
			}
		case undoOpMove, undoOpMoveReplace:
			if backFromMove(e, recycleRecord{InfoPath: e.DstRecycleInfo, DataPath: e.DstRecycleData, VolumeRoot: e.DstVolumeRoot}) {
				continue
			}
			if fileExists(e.Src) {
				*conflicts++
				runItem("conflict", e.Src, "a file already exists at the original path")
			} else if !fileExists(e.Dst) {
				*lost++
				runItem("lost", e.Dst, "moved file is no longer at its destination")
			}
		case undoOpMoveCross:
			if e.CopyBack && e.Phase != undoPhaseRecycled {
				switch status, path, reason := previewCopyBack(e); status {
				case "conflict":
					*conflicts++
					runItem(status, path, reason)
				case "lost":
					*lost++
					runItem(status, path, reason)
				}
				continue
			}
			srcRec := recycleRecord{InfoPath: e.RecycleInfo, DataPath: e.RecycleData, VolumeRoot: e.VolumeRoot}
			if backFromBin(e, srcRec, e.Src) {
				continue
			}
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
