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
	"io/fs"
	"os"
	"path/filepath"
	"sort"
	"strconv"
	"strings"
	"sync"
	"sync/atomic"
	"time"

	"filedo/callstat"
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
	Link       *linkFacts // set for a junction or symbolic link delete removes itself
}

func checkUndoProtectedPath(p string) error {
	var protection wipeProtection
	return protection.checkUndoProtectedPath(p)
}

func (protection *wipeProtection) checkUndoProtectedPath(p string) error {
	if dangerous, reason := protection.classify(p, false); dangerous {
		return protectedTargetError(p, reason)
	}
	return nil
}

func canonicalUndoKey(p string) string {
	if resolved, err := resolvedPath(p); err == nil && resolved != "" {
		return strings.ToLower(filepath.Clean(resolved))
	}
	return strings.ToLower(filepath.Clean(p))
}

// isSMBReservedDeviceName reports a bare Windows DOS device name that the
// Windows SMB server refuses to open over a network share with
// STATUS_ACCESS_DENIED (FILEDO-1725). Names with an extension or trailing
// dot/space (e.g. NUL.txt, NUL.) and CONIN$/CONOUT$ are allowed by SMB.
func isSMBReservedDeviceName(name string) bool {
	switch strings.ToUpper(name) {
	case "CON", "PRN", "AUX", "NUL",
		"COM1", "COM2", "COM3", "COM4", "COM5", "COM6", "COM7", "COM8", "COM9",
		"LPT1", "LPT2", "LPT3", "LPT4", "LPT5", "LPT6", "LPT7", "LPT8", "LPT9":
		return true
	}
	return false
}

// uncDeviceNameInPath returns the first SMB-refused Windows device name
// component in a network-share path, or "" if p is local or holds none.
func uncDeviceNameInPath(p string) string {
	plain := linkPlainPath(p)
	if !linkIsUNC(plain) && !linkTargetIsNetwork(filepath.Dir(plain)) {
		return ""
	}
	rest := plain[len(filepath.VolumeName(plain)):]
	for _, seg := range strings.FieldsFunc(rest, func(r rune) bool { return r == '\\' || r == '/' }) {
		if isSMBReservedDeviceName(seg) {
			return seg
		}
	}
	return ""
}

// explainUNCDeviceRefusal enriches an access-denied error on a network-share
// path whose name is a Windows reserved device name, because the SMB server
// refuses to open such entries even via literal paths or handle-relative opens.
func explainUNCDeviceRefusal(path string, err error) error {
	if err == nil || !errors.Is(err, os.ErrPermission) {
		return err
	}
	if dev := uncDeviceNameInPath(path); dev != "" {
		return fmt.Errorf("the network share refused the Windows device name %q (%w); delete it by its local path on the host", dev, err)
	}
	return err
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
			p := fsx.Child(task.dir, e.Name())
			info, lerr := os.Lstat(p)
			if lerr != nil {
				return nil, explainUNCDeviceRefusal(p, lerr)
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
	return expandTargetsFor(rawTargets, false)
}

// expandTargetsFor is expandUndoTargets; with takeLinks a junction or symbolic
// link is an item of its own (delete), otherwise it is refused.
func expandTargetsFor(rawTargets []string, takeLinks bool) ([]expandedUndoItem, error) {
	return expandTargetsForWith(nil, rawTargets, takeLinks)
}

func expandTargetsForWith(protection *wipeProtection, rawTargets []string, takeLinks bool) ([]expandedUndoItem, error) {
	if len(rawTargets) == 0 {
		return nil, exitClassf(10, "no target path specified")
	}
	var items []expandedUndoItem
	seen := make(map[string]struct{})
	if protection == nil {
		var local wipeProtection
		protection = &local
	}
	type undoParentFacts struct {
		resolved        PathIdentity
		found           bool
		resolveErr      error
		volRoot         string
		insideProtected string
	}
	parentCache := make(map[string]undoParentFacts)
	getParentFacts := func(dir string) undoParentFacts {
		k := strings.ToLower(dir)
		if f, ok := parentCache[k]; ok {
			return f
		}
		res, found, rerr := fsx.ResolveIdentity(dir)
		vol, _ := volumeRootForUndoPath(dir)
		f := undoParentFacts{
			resolved:   res,
			found:      found,
			resolveErr: rerr,
			volRoot:    vol,
		}
		if rerr == nil {
			f.insideProtected = protection.insideProtected(res, found)
		}
		parentCache[k] = f
		return f
	}

	for _, raw := range rawTargets {
		norm, err := normalizeInspectTarget(raw)
		if err != nil {
			if listSkipItem(raw, err) {
				continue
			}
			return nil, err
		}
		var matched []string
		if fsx.HasMask(norm) {
			globbed, gerr := fsx.Glob(norm)
			if gerr != nil {
				ierr := exitClassf(10, "invalid pattern %q: %v", raw, gerr)
				if listSkipItem(raw, ierr) {
					continue
				}
				return nil, ierr
			}
			if len(globbed) == 0 {
				ierr := exitClassf(11, "no files matched pattern %q", raw)
				if listSkipItem(raw, ierr) {
					continue
				}
				return nil, ierr
			}
			sort.Strings(globbed)
			matched = globbed
		} else {
			matched = []string{norm}
		}

		for _, m := range matched {
			abs, aerr := fsx.Abs(m)
			if aerr != nil {
				abs = m
			}
			abs = filepath.Clean(abs)
			trimmed := trimTrailingSeparators(abs)

			// A list run (FILEDO-0413) lists a failing item and goes on.
			info, serr := os.Lstat(trimmed)
			if serr != nil {
				ierr := preRunError(fmt.Errorf("target %q is not accessible: %w", raw, explainUNCDeviceRefusal(trimmed, serr)))
				if listSkipItem(trimmed, ierr) {
					continue
				}
				return nil, ierr
			}
			if takeLinks && isInspectReparseLink(trimmed, info) {
				pf := getParentFacts(filepath.Dir(trimmed))
				item, ierr := deleteLinkItem(protection, trimmed, pf.insideProtected)
				if ierr != nil {
					if listSkipItem(trimmed, ierr) {
						continue
					}
					return nil, ierr
				}
				key := "link:" + strings.ToLower(linkCanonicalPath(trimmed))
				if _, dup := seen[key]; !dup {
					seen[key] = struct{}{}
					items = append(items, item)
				}
				continue
			}
			if isInspectReparseLink(trimmed, info) {
				ierr := &jsonRefusalError{
					code:   12,
					reason: reasonProtectedTarget,
					err:    fmt.Errorf("refusing reparse point %q (junction/symlink/mount point)", trimmed),
				}
				if listSkipItem(trimmed, ierr) {
					continue
				}
				return nil, ierr
			}
			var key, volRoot string
			usedParentFast := false
			if !info.IsDir() && !strings.Contains(filepath.Base(trimmed), "~") {
				if r := wipeRootBySpelling(trimmed); r != "" {
					err := protectedTargetError(trimmed, r)
					if listSkipItem(trimmed, err) {
						continue
					}
					return nil, err
				}
				pf := getParentFacts(filepath.Dir(trimmed))
				if pf.resolveErr == nil {
					if pf.insideProtected != "" {
						err := protectedTargetError(trimmed, pf.insideProtected)
						if listSkipItem(trimmed, err) {
							continue
						}
						return nil, err
					}
					key = strings.ToLower(filepath.Clean(filepath.Join(pf.resolved.Final, filepath.Base(trimmed))))
					volRoot = pf.volRoot
					usedParentFast = true
				}
			}
			if !usedParentFast {
				if err := protection.checkUndoProtectedPath(trimmed); err != nil {
					if listSkipItem(trimmed, err) {
						continue
					}
					return nil, err
				}
				key = canonicalUndoKey(trimmed)
				volRoot, _ = volumeRootForUndoPath(trimmed)
			}
			if _, dup := seen[key]; dup {
				continue
			}
			seen[key] = struct{}{}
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
					ierr := preRunError(fmt.Errorf("cannot inspect folder %q: %w", trimmed, cerr))
					if skipSelectedItem(trimmed, ierr) {
						continue
					}
					return nil, ierr
				}
				item.FileCount = fc
				item.Size = tb
			}
			items = append(items, item)
		}
	}
	if err := listSkipsOnly(len(items)); err != nil {
		return nil, err
	}
	return items, nil
}

// firstOfFailed is the error of a run in which several items may have failed;
// each of them is an item of the answer.
func firstOfFailed(failed []error) error {
	switch len(failed) {
	case 0:
		return nil
	case 1:
		return failed[0]
	}
	return fmt.Errorf("%w (%d more failed; the answer lists them)", failed[0], len(failed)-1)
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

// resolveDeleteTargets resolves delete targets while preserving destructive
// safety checks on drive/share roots, reparse points, and system TEMP.
// When allowMissing is true, absent targets and empty globs are returned in
// skippedMissing instead of failing with exit 11.
// When contentsOnly is true, each target must be a non-reparse, unprotected
// folder and its immediate children are expanded for removal while keeping the
// folder itself.
func resolveDeleteTargets(rawTargets []string, allowMissing, contentsOnly bool) (items []expandedUndoItem, skippedMissing []string, err error) {
	var protection wipeProtection
	if !allowMissing && !contentsOnly {
		items, err = expandTargetsForWith(&protection, rawTargets, true)
		return items, nil, err
	}

	skippedMissing = make([]string, 0)
	seenMissing := make(map[string]struct{})
	addMissing := func(p string) {
		key := strings.ToLower(p)
		if _, dup := seenMissing[key]; dup {
			return
		}
		seenMissing[key] = struct{}{}
		skippedMissing = append(skippedMissing, p)
	}

	targets := rawTargets
	if contentsOnly {
		var childPaths []string
		seenDirs := make(map[string]struct{})
		for _, raw := range rawTargets {
			if fsx.HasMask(raw) {
				return nil, nil, exitClassf(10, "delete --contents-only takes folder paths, not a mask: %q", raw)
			}
			norm, nerr := normalizeInspectTarget(raw)
			if nerr != nil {
				return nil, nil, nerr
			}
			abs, aerr := fsx.Abs(norm)
			if aerr != nil {
				abs = norm
			}
			trimmed := trimTrailingSeparators(filepath.Clean(abs))
			info, serr := os.Lstat(trimmed)
			if serr != nil {
				if allowMissing && errors.Is(serr, os.ErrNotExist) {
					if perr := protection.checkUndoProtectedPath(trimmed); perr != nil {
						return nil, nil, perr
					}
					addMissing(trimmed)
					continue
				}
				return nil, nil, preRunError(fmt.Errorf("target %q is not accessible: %w", raw, serr))
			}
			if isInspectReparseLink(trimmed, info) {
				return nil, nil, &jsonRefusalError{
					code:   12,
					reason: reasonProtectedTarget,
					err:    fmt.Errorf("refusing reparse point %q (junction/symlink/mount point)", trimmed),
				}
			}
			if perr := protection.checkUndoProtectedPath(trimmed); perr != nil {
				return nil, nil, perr
			}
			if !info.IsDir() {
				return nil, nil, exitClassf(10, "delete --contents-only expects a folder, and %s is a file", trimmed)
			}
			dkey := canonicalUndoKey(trimmed)
			if _, dup := seenDirs[dkey]; dup {
				continue
			}
			seenDirs[dkey] = struct{}{}
			entries, rerr := os.ReadDir(trimmed)
			if rerr != nil {
				return nil, nil, preRunError(fmt.Errorf("cannot read folder %q: %w", trimmed, rerr))
			}
			for _, e := range entries {
				childPaths = append(childPaths, fsx.Child(trimmed, e.Name()))
			}
		}
		if len(childPaths) == 0 {
			return nil, skippedMissing, nil
		}
		targets = childPaths
	}

	if !allowMissing {
		items, err = expandTargetsForWith(&protection, targets, true)
		return items, skippedMissing, err
	}

	var present []string
	for _, raw := range targets {
		norm, nerr := normalizeInspectTarget(raw)
		if nerr != nil {
			if listSkipItem(raw, nerr) {
				continue
			}
			return nil, nil, nerr
		}
		if fsx.HasMask(norm) {
			globbed, gerr := fsx.Glob(norm)
			if gerr != nil {
				ierr := exitClassf(10, "invalid pattern %q: %v", raw, gerr)
				if listSkipItem(raw, ierr) {
					continue
				}
				return nil, nil, ierr
			}
			if len(globbed) == 0 {
				if r := wipeRootBySpelling(filepath.Dir(norm)); r != "" {
					return nil, nil, protectedTargetError(filepath.Dir(norm), r)
				}
				addMissing(raw)
				continue
			}
			sort.Strings(globbed)
			present = append(present, globbed...)
			continue
		}
		abs, aerr := fsx.Abs(norm)
		if aerr != nil {
			abs = norm
		}
		trimmed := trimTrailingSeparators(filepath.Clean(abs))
		if _, serr := os.Lstat(trimmed); serr != nil {
			if errors.Is(serr, os.ErrNotExist) {
				if perr := protection.checkUndoProtectedPath(trimmed); perr != nil {
					return nil, nil, perr
				}
				addMissing(trimmed)
				continue
			}
		}
		present = append(present, raw)
	}
	if len(present) == 0 {
		return nil, skippedMissing, nil
	}
	items, err = expandTargetsForWith(&protection, present, true)
	return items, skippedMissing, err
}

func handleDeleteCommand(args []string, hl *HistoryLogger) error {
	yesFlag := false
	permanentFlag := false
	emptyOnly := false
	allowMissing := false
	contentsOnly := false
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
			case "--empty-only":
				emptyOnly = true
				continue
			case "--allow-missing", "--if-exists", "--ignore-missing":
				allowMissing = true
				continue
			case "--contents-only":
				contentsOnly = true
				continue
			case "nohist", "no_history":
				continue
			}
			if strings.HasPrefix(arg, "-") {
				return exitClassf(10, "unknown option %q for delete (supported: --yes, --permanent, --empty-only, --allow-missing, --contents-only, --json)", arg)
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
	} else if envNoRecycle() {
		permanentFlag = true
	}
	if emptyOnly && contentsOnly {
		return exitClassf(10, "delete --empty-only cannot be combined with --contents-only")
	}
	if emptyOnly {
		return deleteEmptyFolders(rawTargets, yesFlag, permanentFlag, allowMissing)
	}

	items, skippedMissing, err := resolveDeleteTargets(rawTargets, allowMissing, contentsOnly)
	if err != nil {
		return err
	}
	trackItemStatus := allowMissing || contentsOnly
	if trackItemStatus {
		for _, p := range skippedMissing {
			runItem("skippedMissing", p, "target not found")
		}
		runNumber("skippedMissing", len(skippedMissing))
		runData("skippedMissing", skippedMissing)
	}
	if len(items) == 0 {
		runNumber("plannedItems", int64(0))
		runNumber("plannedFiles", int64(0))
		runNumber("plannedBytes", int64(0))
		runNumber("plannedFreeBytes", int64(0))
		runNumber("deletedFiles", int64(0))
		runNumber("deletedBytes", int64(0))
		runNumber("freedBytes", int64(0))
		if isDryRun() {
			data := map[string]interface{}{
				"dryRun":               true,
				"undoFeasible":         !permanentFlag,
				"undoStorage":          "none",
				"requiresConfirmation": false,
				"skippedMissing":       skippedMissing,
			}
			runSetData(data)
			fmt.Printf("Dry run (delete): would delete 0 item(s) (%d skipped missing); nothing deleted.\n", len(skippedMissing))
			return nil
		}
		runData("undoable", false)
		runData("storage", "none")
		runData("artifactsRemaining", false)
		if contentsOnly && len(skippedMissing) == 0 {
			fmt.Println("Folder is already empty (0 item(s) deleted).")
		} else {
			fmt.Printf("Nothing to delete (0 item(s) matched, %d skipped missing).\n", len(skippedMissing))
		}
		return nil
	}

	var totalFiles, totalBytes int64
	var links []expandedUndoItem
	others := make([]expandedUndoItem, 0, len(items))
	byVol := make(map[string]int64)
	for _, it := range items {
		totalFiles += it.FileCount
		totalBytes += it.Size
		if it.Link != nil {
			links = append(links, it) // needs no Recycle Bin
			continue
		}
		others = append(others, it)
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
		} else if len(others) == 0 {
			storage = "in-place"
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
		if len(links) > 0 {
			data["links"] = deleteLinkReport(links)
		}
		if trackItemStatus {
			data["skippedMissing"] = skippedMissing
		}
		runSetData(data)
		for _, it := range links {
			fmt.Printf("Dry run (delete): would remove the link itself, not its target: %s (%s)\n", it.Path, it.Link.describe())
		}
		if !canUndo && !permanentFlag {
			runNext(outcomeNext{
				AllowOption: "--permanent",
				Hint:        preflightReason + "; pass --permanent to delete permanently without undo.",
			})
		}
		if planOut := activeDryRun().PlanOut; planOut != "" {
			if len(links) > 0 {
				return exitClassf(10, "a plan cannot hold a link (%q); delete it without --plan-out", links[0].Path)
			}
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
	if canUndo && len(others) == 0 {
		summary += " -> the link(s) only, targets untouched (undoable)"
	} else if canUndo {
		summary += " -> Windows Recycle Bin (undoable)"
	} else {
		summary += " -> PERMANENT DELETE (cannot be undone)"
	}
	if err := confirmUndoableOp("deleting files", summary, yesFlag); err != nil {
		return err
	}

	if isAtomicMode() {
		for _, it := range others {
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

	workerPaths := make([]string, 0, len(byVol))
	for vol := range byVol {
		if vol != "" {
			workerPaths = append(workerPaths, vol)
		}
	}
	if _, hasUnc := byVol[""]; hasUnc {
		for _, it := range others {
			if it.VolumeRoot == "" {
				workerPaths = append(workerPaths, it.Path)
				break
			}
		}
	}
	_ = planDelete(totalFiles, canUndo, workerPaths)
	workers := workersForPaths(WorkloadWriteModify, workerPaths...)
	jp := startJobProgress("delete", totalFiles, totalBytes) // FILEDO-0412

	if len(links) > 0 {
		runData("links", deleteLinkReport(links))
	}

	if !canUndo {
		removed, failed := removeLinkItems(nil, links)
		if trackItemStatus {
			for _, it := range removed {
				runItem("deleted", it.Path, "")
			}
		}
		deletedFiles, deletedBytes := int64(len(removed)), int64(0)
		items := others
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
					if trackItemStatus {
						runItem("deleted", items[0].Path, "")
					}
				}
			}
		} else {
			delErrs := make([]error, len(items))
			reached := make([]bool, len(items))
			parallelForEach(workers, items, runStopRequested, func(idx int, it expandedUndoItem) {
				reached[idx] = true
				delErrs[idx] = parallelRemoveAll(it.Path, 1, runStopRequested)
			})
			for i, it := range items {
				if !reached[i] {
					continue // a stop came before its turn
				}
				if delErrs[i] != nil {
					runItem("failed", it.Path, delErrs[i].Error())
					failed = append(failed, delErrs[i])
					continue
				}
				deletedFiles += it.FileCount
				deletedBytes += it.Size
				recordReceiptDeleted("deleted", it.Path, it.Size)
				if trackItemStatus {
					runItem("deleted", it.Path, "")
				}
				jp.Step(deletedFiles, deletedBytes)
			}
		}
		jp.Finish(deletedFiles, deletedBytes)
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
		return firstOfFailed(failed)
	}

	if shell, ok := undoRecycle.(interface{ warmShell(string) func() }); ok && len(others) > 0 {
		defer shell.warmShell(others[0].Path)()
	}
	storage := "recycle-bin"
	if len(others) == 0 {
		storage = "in-place"
	}
	j, err := openUndoJournal(undoRunHeader{
		Operation:    "delete",
		Summary:      summarizeTargetList(rawTargets),
		Undoable:     true,
		Storage:      storage,
		PlannedFiles: totalFiles,
		PlannedBytes: totalBytes,
	})
	if err != nil {
		return fmt.Errorf("cannot open undo journal: %w", err)
	}

	// Links go first and are restored last, after the folders around them.
	removedLinks, linkErrs := removeLinkItems(j, links)
	if trackItemStatus {
		for _, it := range removedLinks {
			runItem("deleted", it.Path, "")
		}
	}
	deletedFiles, deletedBytes := int64(len(removedLinks)), int64(0)
	// deletedItems counts what undo can bring back: an empty folder holds no
	// file and is an item all the same (FILEDO-1379).
	deletedItems := len(removedLinks)
	opErr := firstOfFailed(linkErrs)
	status := "completed"
	toRecycle := others
	if opErr != nil {
		status = "failed"
		if deletedItems > 0 {
			status = "partial"
		}
		toRecycle = nil
	}
	_, isBatchRecycle := undoRecycle.(batchRecycleBackend)
	waveSize := deleteRecycleWaveSize(workers, isBatchRecycle)

	for start := 0; start < len(toRecycle); start += waveSize {
		if runStopRequested() {
			status = "stopped"
			break
		}
		end := start + waveSize
		if end > len(toRecycle) {
			end = len(toRecycle)
		}
		wave := toRecycle[start:end]

		intents := make([]undoJournalLine, len(wave))
		for i, it := range wave {
			opName := undoOpDelete
			if it.IsDir {
				opName = undoOpDeleteDir
			}
			intents[i] = undoJournalLine{
				Seq:        len(links) + start + i + 1,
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
			if deletedItems > 0 {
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
		var failed []error
		for i, it := range wave {
			seq := len(links) + start + i + 1
			opName := intents[i].Op
			if errs[i] != nil {
				completions = append(completions, undoJournalLine{Seq: seq, Op: opName, Phase: undoPhaseAborted})
				runItem("failed", it.Path, errs[i].Error())
				failed = append(failed, errs[i])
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
			deletedItems++
			deletedFiles += it.FileCount
			deletedBytes += it.Size
			recordReceiptDeleted("deleted", it.Path, it.Size)
			if trackItemStatus {
				runItem("deleted", it.Path, "")
			}
		}
		opErr = firstOfFailed(failed)
		if werr := j.recordCompletions(completions); werr != nil && opErr == nil {
			opErr = werr
		}
		if opErr != nil {
			if deletedItems > 0 {
				status = "partial"
			} else {
				status = "failed"
			}
			break
		}
		jp.Step(deletedFiles, deletedBytes)
		if runStopRequested() {
			status = "stopped"
			break
		}
	}

	jp.Finish(deletedFiles, deletedBytes)
	_ = j.closeFinish(status, deletedFiles, deletedBytes, deletedBytes)
	if isAtomicMode() && (opErr != nil || status == "stopped") {
		if deletedItems > 0 {
			report := performAtomicRollback(j.runID)
			recordAtomicRollbackOutcome(report, j.runID, storage)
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
				runData("storage", storage)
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
	runData("storage", storage)
	runData("artifactsRemaining", opErr != nil || status == "stopped" || status == "partial")
	if deletedItems > 0 {
		runUndo(true, storage, j.runID)
	}
	if opErr == nil && status == "completed" {
		recordAtomicSuccess()
	}

	if deletedFiles > 0 {
		fmt.Printf("run %d: %d file(s) deleted (%s), can be undone with: filedo undo %d\n",
			j.runID, deletedFiles, formatBytesInt64(deletedBytes), j.runID)
	} else if deletedItems > 0 {
		fmt.Printf("run %d: %d folder(s) without files deleted, can be undone with: filedo undo %d\n",
			j.runID, deletedItems, j.runID)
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

// sameVolumePath is a variable so a test can move "across drives" in one folder.
var sameVolumePath = sameVolumeRoots

func sameVolumeRoots(a, b string) bool {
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

	if err := makeFolder(filepath.Dir(dst)); err != nil {
		return "", err
	}
	out, err := fsx.CreatePartial(dst)
	if err != nil {
		return "", err
	}
	defer out.Abort()
	out.KeepFrom(src)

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
	if err := commitPartialWithLockRetry(nil, out, dst, fsx.ModTimeOf(info), false, nil); err != nil {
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

// deleteRecycleWaveSize chooses the Recycle Bin batch wave size for delete,
// honoring bench batching knobs when set and keeping shipped defaults otherwise.
func deleteRecycleWaveSize(workers int, isBatchBackend bool) int {
	waveSize := 1
	if isBatchBackend {
		waveSize = recycleBatchWaveSize
	} else if workers > 1 {
		waveSize = workers * 4
		if waveSize > 32 {
			waveSize = 32
		}
	}
	if k := activeBenchKnobs(); k != nil {
		if k.BatchSmallFiles != nil && !*k.BatchSmallFiles {
			return 1
		}
		if k.BatchSize > 0 {
			return k.BatchSize
		}
	}
	return waveSize
}

// errSourceChanged: another program wrote the file while it was read.
var errSourceChanged = errors.New("the file changed while it was copied")

var (
	testCopyAfterStageWrite func(partialPath string)
	testCopyAfterWaveIntent func()
)

// stageChangingSource is copyFileStageVerified for a tree that others work in: a
// file that changed while it was read is read again, a few times. The returned
// info is that of the version staged.
func stageChangingSource(src, dst string, info os.FileInfo) (*fsx.PartialFile, string, os.FileInfo, error) {
	return stageChangingSourceOwned(src, dst, info, nil)
}

func stageChangingSourceOwned(src, dst string, info os.FileInfo, onPartial func(string), onBytes ...func(int64)) (*fsx.PartialFile, string, os.FileInfo, error) {
	for attempt := 1; ; attempt++ {
		var p *fsx.PartialFile
		var hx string
		var err error
		if onPartial != nil {
			p, hx, err = copyFileStageOwned(src, dst, info, onPartial, onBytes...)
		} else {
			p, hx, err = copyFileStageVerified(src, dst, info, onBytes...)
		}
		if !errors.Is(err, errSourceChanged) || attempt == 5 {
			return p, hx, info, err
		}
		time.Sleep(time.Duration(attempt) * 40 * time.Millisecond)
		again, serr := os.Lstat(src)
		if serr != nil || !again.Mode().IsRegular() {
			return nil, "", info, err
		}
		info = again
	}
}

// reportStaged tells the listener of a staging copy, if any, about n more bytes.
func reportStaged(onBytes []func(int64), n int64) {
	if len(onBytes) > 0 && onBytes[0] != nil {
		onBytes[0](n)
	}
}

// copyFileStageVerified writes <dst>.filedo-partial, verifies written byte count
// and returns the open PartialFile ready to Commit after setting aside the old target.
func copyFileStageVerified(src, dst string, info os.FileInfo, onBytes ...func(int64)) (*fsx.PartialFile, string, error) {
	if isTurboMode() || isBackgroundMode() || (activeBenchKnobs() != nil && activeBenchKnobs().BufferBytes > 0) {
		buf := make([]byte, scaledBufferSize(512<<10, 4<<20, 128<<10))
		return copyFileStageVerifiedWithBuf(src, dst, info, buf, onBytes...)
	}
	buf := moveStageBufPool.Get().([]byte)
	defer moveStageBufPool.Put(buf)
	return copyFileStageVerifiedWithBuf(src, dst, info, buf, onBytes...)
}

// copyFileStageOwned writes a uniquely named partial file and invokes onPartial
// as soon as the partial is created, before copying bytes.
func copyFileStageOwned(src, dst string, info os.FileInfo, onPartial func(string), onBytes ...func(int64)) (*fsx.PartialFile, string, error) {
	if isTurboMode() || isBackgroundMode() || (activeBenchKnobs() != nil && activeBenchKnobs().BufferBytes > 0) {
		buf := make([]byte, scaledBufferSize(512<<10, 4<<20, 128<<10))
		return copyFileStageWithBuf(src, dst, info, buf, true, onPartial, onBytes...)
	}
	buf := moveStageBufPool.Get().([]byte)
	defer moveStageBufPool.Put(buf)
	return copyFileStageWithBuf(src, dst, info, buf, true, onPartial, onBytes...)
}

func copyFileStageVerifiedWithBuf(src, dst string, info os.FileInfo, buf []byte, onBytes ...func(int64)) (*fsx.PartialFile, string, error) {
	return copyFileStageWithBuf(src, dst, info, buf, false, nil, onBytes...)
}

func copyFileStageWithBuf(src, dst string, info os.FileInfo, buf []byte, unique bool, onPartial func(string), onBytes ...func(int64)) (*fsx.PartialFile, string, error) {
	if err := makeFolder(filepath.Dir(dst)); err != nil {
		return nil, "", err
	}
	if benchWantsOSCopy() {
		p, hx, err := stageFileViaOS(src, dst, info, activeBenchKnobs().CacheMode, onBytes...)
		if err == nil && onPartial != nil {
			onPartial(p.PartialPath())
		}
		return p, hx, err
	}
	in, err := openBenchSource(nil, src)
	if err != nil {
		return nil, "", err
	}
	defer in.Close()

	var partial *fsx.PartialFile
	if unique {
		partial, err = createBenchPartialUnique(dst)
	} else {
		partial, err = createBenchPartial(dst)
	}
	if err != nil {
		return nil, "", err
	}
	if onPartial != nil {
		onPartial(partial.PartialPath())
	}
	partial.KeepFrom(src)

	h := sha256.New()
	var written int64
	firedAfterWrite := false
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
			if unique && !firedAfterWrite && testCopyAfterStageWrite != nil {
				firedAfterWrite = true
				testCopyAfterStageWrite(partial.PartialPath())
			}
			_, _ = h.Write(buf[:n])
			written += int64(nw)
			reportStaged(onBytes, int64(nw))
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
		return nil, "", fmt.Errorf("%w: %q (read %d bytes, expected %d)", errSourceChanged, src, written, info.Size())
	}
	shaHex := hex.EncodeToString(h.Sum(nil))
	if isVerifiedMode() {
		if err := partial.SyncAndClose(fsx.ModTimeOf(info)); err != nil {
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
func copyFileStageResumable(src, dst string, info os.FileInfo, resume, reset, keepOnStop bool, onBytes ...func(int64)) (*fsx.PartialFile, string, bool, bool, error) {
	if reset {
		cleanupCompletedCopyResume(src, dst)
	}
	useCheckpoint := info.Size() >= resumeMinBytesThreshold() || resume
	if !useCheckpoint {
		partial, shaHex, err := copyFileStageVerified(src, dst, info, onBytes...)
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
			PartialPath:       fsx.PartialName(dst),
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

	if err := makeFolder(filepath.Dir(dst)); err != nil {
		return nil, "", false, false, err
	}

	var out *fsx.PartialFile
	if plan.resumed {
		var serr, oerr error
		if _, serr = in.Seek(plan.state.ConfirmedBytes, io.SeekStart); serr == nil {
			out, oerr = openPartialForResume(dst, plan.state.ConfirmedBytes)
		}
		if serr != nil || oerr != nil {
			removePartialIfOurs(fsx.PartialName(dst))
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
			reportStaged(onBytes, plan.state.ConfirmedBytes)
		}
	}
	if !plan.resumed {
		out, err = fsx.CreatePartial(dst)
		if err != nil {
			return nil, "", false, false, err
		}
	}
	out.KeepFrom(src)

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
			if nw > 0 {
				reportStaged(onBytes, int64(nw))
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
			_ = callstat.Sync("flush.file", out.File)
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
		if err := out.SyncAndClose(fsx.ModTimeOf(info)); err != nil {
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
	keepFolderDates := false
	exactFlag := false // the destination is the final path, never a parent (FILEDO-1476)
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
			case "--exact", "--no-nest":
				exactFlag = true
				continue
			case "--permanent", "--no-undo":
				permanentFlag = true
				continue
			case copyKeepFolderDatesFlag, "-keep-folder-dates":
				keepFolderDates = true
				continue
			case "nohist", "no_history":
				continue
			}
			if strings.HasPrefix(arg, "-") {
				return exitClassf(10, "unknown option %q for move (supported: --on-conflict <%s>, --replace, --rename, --resume, --reset, --yes, --permanent, --keep-folder-dates, --exact, --json)", arg, conflictPoliciesHelp)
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
	var protection wipeProtection // shared across dst, source expansion and targetBase checks
	if err := protection.checkUndoProtectedPath(dstNorm); err != nil {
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
	} else if envNoRecycle() {
		permanentFlag = true
	}

	if exactFlag {
		switch {
		case policy != ConflictDefault && policy != ConflictFail:
			return exitClassf(10, "move --exact never replaces or renames; drop --replace, --rename and --on-conflict")
		case activeListSelection != nil || len(rawSources) != 1:
			return exitClassf(10, "move --exact takes exactly one source")
		case isDryRun() && activeDryRun().PlanOut != "":
			return exitClassf(10, "move --exact cannot be written to a plan; drop --plan-out")
		}
		if norm, nerr := normalizeInspectTarget(rawSources[0]); nerr == nil && fsx.HasMask(norm) {
			return exitClassf(10, "move --exact takes one source path, not a pattern")
		}
	}

	// A list move (FILEDO-0413) reads its selection checkpoint before the
	// sources are looked at, so an item an earlier stopped run finished is
	// skipped, never reported missing.
	rawSources, finishSelection := prepareMoveSelection(rawSources, dstNorm, resumeMode, resetMode)
	defer finishSelection()
	if len(rawSources) == 0 {
		fmt.Printf("Every item of the list was moved by an earlier run into %s.\n", dstNorm)
		return nil
	}

	srcItems, err := expandTargetsForWith(&protection, rawSources, false)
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

	if exactFlag {
		dstNorm = trimTrailingSeparators(dstNorm)
		src := srcItems[0].Path
		if _, lerr := os.Lstat(dstNorm); lerr == nil {
			if !isCaseOnlyRename(src, dstNorm) {
				runConflictItem("conflict", dstNorm, "", string(ConflictFail), "destination already exists")
				return conflictError(dstNorm, "")
			}
		} else if !errors.Is(lerr, fs.ErrNotExist) {
			return lerr
		}
		// Only a rename inside one volume is a single step.
		if !sameVolumePath(src, dstNorm) {
			return exitClassf(10, "move --exact renames in one step, which cannot cross drives: %q -> %q", src, dstNorm)
		}
	}

	dstTrailingSep := !exactFlag && (strings.HasSuffix(rawDst, `\`) || strings.HasSuffix(rawDst, "/"))
	dstInfo, dstStatErr := os.Lstat(trimTrailingSeparators(dstNorm))
	dstIsExistingDir := !exactFlag && dstStatErr == nil && dstInfo.IsDir()
	if dstIsExistingDir && len(srcItems) == 1 && !dstTrailingSep && activeListSelection == nil && isCaseOnlyRename(srcItems[0].Path, dstNorm) {
		dstIsExistingDir = false
	}
	// A folder move to another drive that was cut off left its unfinished
	// destination behind. Repeated, the same command goes on with that folder; it
	// must not take it for a folder to put the source into.
	if dstIsExistingDir && len(srcItems) == 1 && srcItems[0].IsDir && !dstTrailingSep && activeListSelection == nil && !sameVolumePath(srcItems[0].Path, dstNorm) {
		if resetMode {
			removeMoveTreeMark(srcItems[0].Path, dstNorm)
		} else if started, ok, uerr := unfinishedMoveTree(srcItems[0].Path, dstNorm, dstInfo, resumeMode); uerr != nil {
			return uerr
		} else if ok {
			fmt.Printf("Continuing the move that was interrupted: started %s, target %s\n", started.Local().Format("2006-01-02 15:04:05"), dstNorm)
			dstIsExistingDir = false
			resumeMode = true
		}
	}
	if dstStatErr == nil && isInspectReparseLink(trimTrailingSeparators(dstNorm), dstInfo) {
		return &jsonRefusalError{
			code:   12,
			reason: reasonProtectedTarget,
			err:    fmt.Errorf("refusing destination reparse point %q", dstNorm),
		}
	}
	// A list puts every item into the destination folder under its own name,
	// however many items are left after the refused and missing ones.
	multiIntoDir := len(srcItems) > 1 || dstIsExistingDir || dstTrailingSep || activeListSelection != nil
	if multiIntoDir && dstStatErr == nil && !dstInfo.IsDir() {
		return &jsonRefusalError{
			code:   10,
			reason: reasonConflict,
			err:    fmt.Errorf("move destination %q is an existing file, expected a folder", dstNorm),
		}
	}

	type pendingMoveSpec struct {
		src      expandedUndoItem
		dst      string
		sameVol  bool
		caseOnly bool
	}
	var rawPlans []pendingMoveSpec
	var crossDirCleanup []string
	var crossFolders []movedFolder // parents first (FILEDO-0482)
	folderStep := false
	var moveFolderDates []folderDate // read before the sources change (FILEDO-0481)

	for _, it := range srcItems {
		targetBase := dstNorm
		if multiIntoDir {
			targetBase = filepath.Join(dstNorm, filepath.Base(it.Path))
		}
		caseOnly := isCaseOnlyRename(it.Path, targetBase)
		if !caseOnly {
			if same, serr := sameFilePaths(targetBase, it.Path); serr == nil && same {
				ierr := exitClassf(10, "move: source %q and destination %q are the same path", it.Path, targetBase)
				if listSkipItem(it.Path, ierr) {
					continue
				}
				return ierr
			}
			if it.IsDir {
				if ov, oerr := pathsOverlap(it.Path, targetBase); oerr == nil && ov {
					ierr := overlapError("move", it.Path, targetBase)
					if listSkipItem(it.Path, ierr) {
						continue
					}
					return ierr
				}
			}
		}
		if err := protection.checkUndoProtectedPath(targetBase); err != nil {
			if listSkipItem(it.Path, err) {
				continue
			}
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
				walkedDirs  []string
			)
			walkWorkers := workersForPaths(WorkloadMetadataWalk, it.Path)
			err := walkDirParallel(walkWorkers, walkDirTask{dir: it.Path, rel: ""}, runStopRequested, os.ReadDir, func(task walkDirTask, des []os.DirEntry, rerr error) ([]walkDirTask, error) {
				if rerr != nil {
					return nil, rerr
				}
				var (
					subs       []walkDirTask
					localFiles []walkedCrossFile
					localDirs  []string
				)
				for _, de := range des {
					if runStopRequested() {
						return nil, errRunStopped
					}
					name := de.Name()
					p := fsx.Child(task.dir, name)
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
						localDirs = append(localDirs, itemRel)
						continue
					}
					localFiles = append(localFiles, walkedCrossFile{rel: itemRel, path: p, info: info})
				}
				if len(localFiles)+len(localDirs) > 0 {
					walkMu.Lock()
					walkedFiles = append(walkedFiles, localFiles...)
					walkedDirs = append(walkedDirs, localDirs...)
					walkMu.Unlock()
				}
				return subs, nil
			})
			if err != nil {
				if !isStopError(err) && listSkipItem(it.Path, err) {
					continue
				}
				return err
			}
			sort.Slice(walkedFiles, func(i, j int) bool {
				return walkedFiles[i].rel < walkedFiles[j].rel
			})
			for _, wf := range walkedFiles {
				childDst := fsx.Under(targetBase, wf.rel)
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
			sort.Strings(walkedDirs)
			folders := []movedFolder{{it.Path, targetBase}}
			for _, rel := range walkedDirs {
				folders = append(folders, movedFolder{fsx.Under(it.Path, rel), fsx.Under(targetBase, rel)})
			}
			crossFolders = append(crossFolders, folders...)
			folderStep = folderStep || needsFolderStep(folders, len(walkedFiles))
			if keepFolderDates {
				moveFolderDates = append(moveFolderDates, collectFolderDates(it.Path, targetBase, nil)...)
			}
			continue
		}

		rawPlans = append(rawPlans, pendingMoveSpec{
			src:      it,
			dst:      targetBase,
			sameVol:  sameVolumePath(it.Path, targetBase),
			caseOnly: caseOnly,
		})
	}

	plans := make([]plannedMoveItem, len(rawPlans))
	if len(rawPlans) > 0 {
		metaWorkers := workersForPaths(WorkloadMetadataWalk, dstNorm)
		parallelForEach(metaWorkers, rawPlans, runStopRequested, func(idx int, spec pendingMoveSpec) {
			plans[idx] = buildPlannedMoveItem(spec.src, spec.dst, spec.sameVol, spec.caseOnly)
		})
		if runStopRequested() {
			return errRunStopped
		}
	}

	moveStart := time.Now()

	if len(plans) == 0 && len(crossDirCleanup) == 0 {
		if err := listSkipsOnly(0); err != nil {
			return err
		}
		return exitClassf(11, "no files to move")
	}

	if isDryRun() {
		var conflicts, keptFiles, skippedOlder, skippedTie, plannedRename, plannedReplace int64
		var actionable []plannedMoveItem
		var dryFiles, dryBytes int64
		dryRB := make(map[string]int64)
		dryCross, dryReplace := false, false
		reserved := make(map[string]bool)
		var preview dryRunPreviewCollector
		for _, pl := range plans {
			dstKey := strings.ToLower(filepath.Clean(pl.dst))
			collides := pl.dstExists || reserved[dstKey]
			if collides {
				switch policy {
				case ConflictDefault:
					if pl.src.IsDir {
						return &jsonRefusalError{
							code:   10,
							reason: reasonConflict,
							err:    fmt.Errorf("cannot replace existing %q with folder %q", pl.dst, pl.src.Path),
						}
					}
					conflicts++
					preview.add(pl.src.Path, pl.dst, "conflict", "")
					runItem("conflict", pl.dst, "destination already exists (pass --replace to overwrite)")
					continue
				case ConflictFail:
					conflicts++
					preview.add(pl.src.Path, pl.dst, "conflict", string(ConflictFail))
					runConflictItem("conflict", pl.dst, "", string(ConflictFail), "destination already exists")
					continue
				case ConflictKeep:
					keptFiles++
					preview.add(pl.src.Path, pl.dst, "keep", string(ConflictKeep))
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
					preview.add(pl.src.Path, pl.dst, "rename", string(ConflictRename))
					runConflictItem("renamed", pl.origDst, pl.dst, string(ConflictRename), "would move to numbered path")
				case ConflictNewer:
					if !pl.dstExists {
						skippedTie++
						preview.add(pl.src.Path, pl.dst, "skip", string(ConflictNewer))
						runConflictItem("skipped", pl.dst, "", string(ConflictNewer), "skipped-tie")
						continue
					}
					switch newerCompare(pl.src.Mtime, pl.dstMtime) {
					case newerSrcOlder:
						skippedOlder++
						preview.add(pl.src.Path, pl.dst, "skip", string(ConflictNewer))
						runConflictItem("skipped", pl.dst, "", string(ConflictNewer), "skipped-older")
						continue
					case newerTie:
						skippedTie++
						preview.add(pl.src.Path, pl.dst, "skip", string(ConflictNewer))
						runConflictItem("skipped", pl.dst, "", string(ConflictNewer), "skipped-tie")
						continue
					}
					if pl.src.IsDir || pl.dstIsDir {
						return &jsonRefusalError{
							code:   10,
							reason: reasonConflict,
							err:    fmt.Errorf("cannot replace existing %q with folder %q", pl.dst, pl.src.Path),
						}
					}
					pl.conflictPolicy = string(ConflictNewer)
					dryReplace = true
					plannedReplace++
					dryRB[pl.dstVolRoot] += pl.dstSize
					preview.add(pl.src.Path, pl.dst, "replace", string(ConflictNewer))
					runConflictItem("replaced", pl.dst, "", string(ConflictNewer), "would replace older destination")
				default: // ConflictReplace
					if pl.src.IsDir || pl.dstIsDir {
						return &jsonRefusalError{
							code:   10,
							reason: reasonConflict,
							err:    fmt.Errorf("cannot replace existing %q with folder %q", pl.dst, pl.src.Path),
						}
					}
					pl.conflictPolicy = string(ConflictReplace)
					dryReplace = true
					plannedReplace++
					if pl.dstExists {
						dryRB[pl.dstVolRoot] += pl.dstSize
					}
					preview.add(pl.src.Path, pl.dst, "replace", string(ConflictReplace))
					runConflictItem("replaced", pl.dst, "", string(ConflictReplace), "would replace existing destination")
				}
			} else {
				reserved[dstKey] = true
				preview.add(pl.src.Path, pl.dst, "move", "")
			}
			if !pl.sameVolume {
				dryCross = true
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
		if (dryCross || dryReplace) && !canUndo {
			storage = "none"
		} else if dryReplace {
			storage = "recycle-bin"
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
		preview.publish(data)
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
			folderItems, fErr := planMoveFolderItems(crossFolders)
			if fErr != nil {
				return fErr
			}
			planItems = append(planItems, folderItems...)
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
					PlannedFolders:       int64(len(crossFolders)),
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
				runConflictItem("conflict", pl.dst, "", string(ConflictFail), "destination already exists")
				if exactFlag {
					return conflictError(pl.dst, "")
				}
				return &jsonRefusalError{
					code:        10,
					reason:      reasonConflict,
					allowOption: "--replace",
					err:         fmt.Errorf("destination %q already exists; pass --replace to replace existing targets", pl.dst),
				}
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
					return &jsonRefusalError{
						code:   10,
						reason: reasonConflict,
						err:    fmt.Errorf("cannot replace existing %q with folder %q", pl.dst, pl.src.Path),
					}
				}
				pl.conflictPolicy = string(ConflictNewer)
				anyReplace = true
				rbByVol[pl.dstVolRoot] += pl.dstSize
			default: // ConflictReplace
				if pl.src.IsDir || pl.dstIsDir {
					return &jsonRefusalError{
						code:   10,
						reason: reasonConflict,
						err:    fmt.Errorf("cannot replace existing %q with folder %q", pl.dst, pl.src.Path),
					}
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
		}
		actionable = append(actionable, pl)
	}
	allPlans := plans
	plans = actionable

	if len(plans) == 0 && !folderStep {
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
	} else if anyReplace {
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

	// Kept until the move is complete: see unfinishedMoveTree.
	markedTree := !multiIntoDir && len(srcItems) == 1 && srcItems[0].IsDir && !sameVolumePath(srcItems[0].Path, dstNorm)
	if markedTree {
		markMoveTree(srcItems[0].Path, dstNorm, dstStatErr == nil)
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
	var newDirLines []undoJournalLine // folders made since the last write; they go with the next one
	recordJournal := func(lines []undoJournalLine) error {
		if j == nil {
			return nil
		}
		if len(newDirLines) > 0 {
			lines = append(newDirLines, lines...)
			newDirLines = nil
		}
		return j.recordEntries(lines)
	}
	recordMoveCompletions := func(lines []undoJournalLine) error {
		if j == nil {
			return nil
		}
		return j.recordCompletions(lines)
	}

	var movedFiles, movedBytes, displacedBytes, replacedFiles, renamedFiles, resumedFiles, movedEmptyFolders int64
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
	madeFolders := newFolders(crossFolders)
	seenCreatedDirs := make(map[string]bool)
	jp := startJobProgress("move", totalFiles, totalBytes) // FILEDO-0412
	listed := moveList{jp: jp, roots: crossDirCleanup}     // FILEDO-1640
	listed.skipped(allPlans, plans)
	for idx := 0; idx < len(plans); {
		if runStopRequested() {
			status = "stopped"
			break
		}

		waveKind := moveWaveKind(plans[idx])
		waveEnd := idx + 1
		if workers > 1 && !plans[idx].src.IsDir {
			maxWave := workers
			if waveKind == 0 { // renames: one journal write covers many
				maxWave = recycleBatchWaveSize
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
		var waveFiles []*fileProgress // the listed files of a wave across volumes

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
			missing := missingDirsTopDown(parent)
			if merr := makeFolder(parent); merr != nil {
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
		newDirLines = append(newDirLines, createdDirLines...)
		if len(newDirLines) > 0 && (isAtomicMode() || mkErr != nil) {
			if werr := recordJournal(nil); werr != nil && mkErr == nil {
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
			reached := make([]bool, len(wave)) // false: a stop came before its turn (FILEDO-1168)
			run := parallelForEach[plannedMoveItem]
			if !isVerifiedMode() && !waitIsNetworkPath(wave[0].dst) {
				run = renamesInTurn[plannedMoveItem]
			}
			run(workers, wave, runStopRequested, func(i int, pl plannedMoveItem) {
				reached[i] = true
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
				if !reached[i] {
					completions = append(completions, undoJournalLine{Seq: seq, Op: undoOpMove, Phase: undoPhaseAborted})
					continue
				}
				if renErrs[i] != nil {
					completions = append(completions, undoJournalLine{Seq: seq, Op: undoOpMove, Phase: undoPhaseAborted})
					listed.ended(pl.src.Path, "failed", pl.src.Size)
					if opErr == nil {
						// Another claimer took the name after the check above.
						if errors.Is(renErrs[i], fsx.ErrDestinationExists) && (exactFlag || policy == ConflictDefault || policy == ConflictFail) {
							runConflictItem("conflict", pl.dst, "", string(ConflictFail), "destination already exists")
							opErr = conflictError(pl.dst, "")
						} else {
							runItem("failed", pl.src.Path, renErrs[i].Error())
							opErr = renErrs[i]
						}
					}
					continue
				}
				completions = append(completions, undoJournalLine{Seq: seq, Op: undoOpMove, Phase: undoPhaseDone})
				if pl.src.IsDir && pl.src.FileCount == 0 {
					movedEmptyFolders++ // no file, and undo can bring it back all the same (FILEDO-1379)
				}
				movedFiles += pl.src.FileCount
				movedBytes += pl.src.Size
				listed.ended(pl.src.Path, "done", pl.src.Size)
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
			// The renames are over: the next start finds each outcome from its intent
			// and the two paths, so these lines wait for the next flush.
			if werr := recordMoveCompletions(completions); werr != nil && opErr == nil {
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
			preHashes := make([][sha256.Size]byte, len(wave))
			preSizes := make([]int64, len(wave))
			// Sources are read before any destination is touched (FILEDO-1081).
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
			if runStopRequested() {
				abortLines := make([]undoJournalLine, len(wave))
				for i := range wave {
					abortLines[i] = undoJournalLine{Seq: waveSeqs[i], Op: undoOpMoveReplace, Phase: undoPhaseAborted}
				}
				_ = recordJournal(abortLines)
				status = "stopped"
				break
			}
			var readyIdxs []int
			var abortLines []undoJournalLine
			for i, pl := range wave {
				if dstErrs[i] == nil {
					readyIdxs = append(readyIdxs, i)
					continue
				}
				abortLines = append(abortLines, undoJournalLine{Seq: waveSeqs[i], Op: undoOpMoveReplace, Phase: undoPhaseAborted})
				listed.ended(pl.src.Path, "failed", pl.src.Size)
				if opErr == nil {
					runItem("failed", pl.src.Path, dstErrs[i].Error())
					opErr = dstErrs[i]
				}
			}
			if len(abortLines) > 0 {
				_ = recordJournal(abortLines)
			}

			// No stop checks from here on: a displaced destination always gets its
			// replacement or comes back. Without undo nothing is deleted first, the
			// rename itself replaces the old file.
			if canUndo && len(readyIdxs) > 0 {
				recs := make([]recycleRecord, len(readyIdxs))
				rErrs := make([]error, len(readyIdxs))
				if br, ok := undoRecycle.(batchRecycleBackend); ok && len(readyIdxs) > 1 {
					dstPaths := make([]string, len(readyIdxs))
					for ri, waveIdx := range readyIdxs {
						dstPaths[ri] = wave[waveIdx].dst
					}
					recs, rErrs = recycleBatchWithLockRetry(nil, br, dstPaths)
				} else {
					parallelForEach(workers, readyIdxs, nil, func(ri int, waveIdx int) {
						recs[ri], rErrs[ri] = recycleWithLockRetry(nil, wave[waveIdx].dst)
					})
				}
				recLines := make([]undoJournalLine, 0, len(readyIdxs))
				for ri, waveIdx := range readyIdxs {
					pl := wave[waveIdx]
					seq := waveSeqs[waveIdx]
					if rErrs[ri] != nil {
						dstErrs[waveIdx] = rErrs[ri]
						recLines = append(recLines, undoJournalLine{Seq: seq, Op: undoOpMoveReplace, Phase: undoPhaseAborted})
						listed.ended(pl.src.Path, "failed", pl.src.Size)
						if opErr == nil {
							runItem("failed", pl.dst, rErrs[ri].Error())
							opErr = rErrs[ri]
						}
						continue
					}
					dstRecs[waveIdx] = recs[ri]
					recLines = append(recLines, undoJournalLine{
						Seq:            seq,
						Op:             undoOpMoveReplace,
						Phase:          undoPhaseRecycled,
						DstVolumeRoot:  recs[ri].VolumeRoot,
						DstRecycleInfo: recs[ri].InfoPath,
						DstRecycleData: recs[ri].DataPath,
					})
					displacedBytes += pl.dstSize
				}
				_ = recordJournal(recLines)
			}

			renErrs := make([]error, len(wave))
			restored := make([]bool, len(wave))
			parallelForEach(workers, wave, nil, func(i int, pl plannedMoveItem) {
				if dstErrs[i] != nil {
					return
				}
				var err error
				if canUndo {
					if err = renameNoReplaceWithLockRetry(nil, pl.src.Path, pl.dst); err != nil {
						restored[i] = restoreDisplaced(dstRecs[i], pl.dst)
					}
				} else {
					err = placeReplacing(pl.dst, func() error {
						return renameReplaceWithLockRetry(nil, pl.src.Path, pl.dst)
					})
				}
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
					if restored[i] {
						displacedBytes -= pl.dstSize
					}
					if restored[i] || !canUndo {
						doneLines = append(doneLines, undoJournalLine{Seq: seq, Op: undoOpMoveReplace, Phase: undoPhaseAborted})
					}
					listed.ended(pl.src.Path, "failed", pl.src.Size)
					if opErr == nil {
						runItem("failed", pl.src.Path, renErrs[i].Error())
						opErr = renErrs[i]
					}
					continue
				}
				doneLines = append(doneLines, undoJournalLine{Seq: seq, Op: undoOpMoveReplace, Phase: undoPhaseDone})
				movedFiles += pl.src.FileCount
				movedBytes += pl.src.Size
				listed.ended(pl.src.Path, "done", pl.src.Size)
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
			// A file is listed while it stages and ends only after its original is
			// gone; one the wave abandons is dropped without an ending.
			waveFiles = make([]*fileProgress, len(wave))
			var stageFailed atomic.Bool
			var moveLargeSem chan struct{}
			if benchWantsSizeSplit() {
				moveLargeSem = make(chan struct{}, 1)
			}
			parallelForEach(workers, wave, func() bool { return runStopRequested() || stageFailed.Load() }, func(i int, pl plannedMoveItem) {
				srcInfo, serr := os.Lstat(pl.src.Path)
				if serr != nil {
					waveFiles[i] = listed.start(pl.src.Path, pl.src.Size)
					staged[i].err = serr
					stageFailed.Store(true)
					return
				}
				if moveLargeSem != nil && srcInfo.Size() >= benchSizeSplitThreshold {
					moveLargeSem <- struct{}{}
					benchSizeSplitSerials.Add(1)
					defer func() { <-moveLargeSem }()
				}
				waveFiles[i] = listed.start(pl.src.Path, srcInfo.Size())
				if pl.alreadyCopied {
					sum, _, herr := hashFileBufferedSHA256(context.Background(), pl.src.Path)
					if herr != nil {
						staged[i].err = herr
						stageFailed.Store(true)
						return
					}
					if canUndo {
						if perr := proveExistingCopy(pl.dst, hex.EncodeToString(sum[:]), srcInfo.Size()); perr != nil {
							staged[i].err = perr
							stageFailed.Store(true)
							return
						}
					}
					staged[i] = crossStageResult{info: srcInfo, shaHex: hex.EncodeToString(sum[:]), resumed: true, alreadyCopied: true}
					return
				}
				partial, shaHex, resFlag, keptPartial, sterr := copyFileStageResumable(pl.src.Path, pl.dst, srcInfo, resumeMode, resetMode, !isAtomicMode(), listed.onBytes(waveFiles[i]))
				if sterr != nil {
					staged[i].err = sterr
					staged[i].keptPartial = keptPartial
					stageFailed.Store(true)
					return
				}
				if canUndo {
					proven, perr := proveStagedCopy(partial, pl.src.Path, shaHex, srcInfo, resFlag)
					if perr != nil {
						partial.Abort()
						if sp, _, _, serr := copyResumeStatePath(pl.src.Path, pl.dst); serr == nil {
							removeCopyResumeState(sp)
						}
						staged[i].err = perr
						stageFailed.Store(true)
						return
					}
					shaHex = proven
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
					if staged[i].err != nil && !isStopError(staged[i].err) {
						endMoved(waveFiles, i, "failed")
					}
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
					CopyBack:      canUndo,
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
			waveRecs := make([]recycleRecord, len(wave))
			// Without undo nothing is deleted here: the commit below replaces the old
			// file, so a failure leaves it in place (FILEDO-1081). No stop checks once
			// a destination can be displaced.
			if len(dstIdxs) > 0 {
				if canUndo {
					dstRecs := make([]recycleRecord, len(dstIdxs))
					dErrs := make([]error, len(dstIdxs))
					if br, ok := undoRecycle.(batchRecycleBackend); ok && len(dstPaths) > 1 {
						dstRecs, dErrs = recycleBatchWithLockRetry(nil, br, dstPaths)
					} else {
						parallelForEach(workers, dstIdxs, nil, func(di int, waveIdx int) {
							dstRecs[di], dErrs[di] = recycleWithLockRetry(nil, wave[waveIdx].dst)
						})
					}
					var recLines []undoJournalLine
					for di, waveIdx := range dstIdxs {
						seq := waveSeqs[waveIdx]
						if dErrs[di] != nil {
							staged[waveIdx].partial.Abort()
							staged[waveIdx].partial = nil
							recLines = append(recLines, undoJournalLine{Seq: seq, Op: undoOpMoveCross, Phase: undoPhaseAborted})
							endMoved(waveFiles, waveIdx, "failed")
							if opErr == nil {
								runItem("failed", wave[waveIdx].dst, dErrs[di].Error())
								opErr = dErrs[di]
							}
							continue
						}
						waveRecs[waveIdx] = dstRecs[di]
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
				}
			}

			commitErrs := make([]error, len(wave))
			restored := make([]bool, len(wave))
			parallelForEach(workers, wave, nil, func(i int, pl plannedMoveItem) {
				if staged[i].alreadyCopied || staged[i].partial == nil {
					return
				}
				replace := !canUndo && pl.dstExists
				commit := func() error {
					return commitPartialWithLockRetry(nil, staged[i].partial, pl.dst, fsx.ModTimeOf(staged[i].info), replace, nil)
				}
				var cerr error
				if replace {
					cerr = placeReplacing(pl.dst, commit)
				} else {
					cerr = commit()
				}
				if cerr != nil {
					commitErrs[i] = cerr
					restored[i] = restoreDisplaced(waveRecs[i], pl.dst)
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
					if restored[i] {
						displacedBytes -= pl.dstSize
						_ = recordJournal([]undoJournalLine{{Seq: waveSeqs[i], Op: undoOpMoveCross, Phase: undoPhaseAborted}})
					}
					endMoved(waveFiles, i, "failed")
					if opErr == nil {
						if errors.Is(commitErrs[i], errDestinationExists) && (exactFlag || policy == ConflictDefault || policy == ConflictFail) {
							runConflictItem("conflict", pl.dst, "", string(ConflictFail), "destination already exists")
							opErr = conflictError(pl.dst, "")
						} else {
							runItem("failed", pl.dst, commitErrs[i].Error())
							opErr = commitErrs[i]
						}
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
				// An original is deleted only when the record that undo copies it
				// back from is on disk.
				if werr := recordJournal(copiedLines); werr != nil && canUndo {
					if opErr == nil {
						opErr = werr
					}
					for _, i := range srcRemoveIdxs {
						endMoved(waveFiles, i, "failed")
					}
					srcRemoveIdxs = nil
				}
			}

			if len(srcRemoveIdxs) > 0 {
				sErrs := make([]error, len(srcRemoveIdxs))
				// No stop check: the copies are in place, and a source that stayed
				// would leave the file in both places.
				parallelForEach(workers, srcRemoveIdxs, nil, func(si int, waveIdx int) {
					p := wave[waveIdx].src.Path
					if canUndo {
						sErrs[si] = deleteMovedOriginal(p, wave[waveIdx].dst, staged[waveIdx].info)
						return
					}
					clearReadOnlyIfNeeded(p)
					sErrs[si] = removeWithLockRetry(nil, p)
				})
				var doneLines []undoJournalLine
				for si, waveIdx := range srcRemoveIdxs {
					pl := wave[waveIdx]
					if sErrs[si] != nil {
						endMoved(waveFiles, waveIdx, "failed")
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
					endMoved(waveFiles, waveIdx, "done")
					recordMoveConflict(pl)
					if isReceiptEnabled() {
						recordReceiptFile("moved", pl.src.Path, pl.dst, staged[waveIdx].info.Size(), staged[waveIdx].shaHex, isVerifiedMode())
					}
				}
				if len(doneLines) > 0 {
					_ = recordJournal(doneLines)
				}
			}
			if opErr != nil {
				status = moveStatusOnErr(movedFiles)
			}
		}
		for _, f := range waveFiles {
			f.drop()
		}

		if opErr != nil {
			break
		}
		if runStopRequested() {
			status = "stopped"
			break
		}
		idx = waveEnd
		jp.Step(movedFiles, movedBytes)
	}
	jp.Finish(movedFiles, movedBytes)

	if opErr == nil && status == "completed" && len(crossDirCleanup) > 0 {
		ferr := createMovedFolders(crossFolders, &nextSeq, recordJournal)
		takeMovedFolderLooks(madeFolders)
		for _, dir := range crossDirCleanup {
			if ferr != nil {
				break
			}
			var n int64
			n, ferr = removeMovedSourceTree(dir, &nextSeq, recordJournal)
			movedEmptyFolders += n
		}
		if ferr != nil {
			opErr = ferr
			status = moveStatusOnErr(movedFiles)
		}
	}
	if !isAtomicMode() || (opErr == nil && status != "stopped") {
		if opErr == nil && status == "completed" {
			applyFolderDates(moveFolderDates, time.Time{})
		} else {
			applyFolderDates(moveFolderDates, moveStart)
			restoreSourceFolderDates(moveFolderDates)
		}
	}

	if markedTree && opErr == nil && status == "completed" {
		removeMoveTreeMark(srcItems[0].Path, dstNorm)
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
	if movedFiles > 0 || movedEmptyFolders > 0 {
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
	} else if movedEmptyFolders > 0 {
		if undoableRun {
			fmt.Printf("run %d: %d empty folder(s) moved, can be undone with: filedo undo %d\n",
				j.runID, movedEmptyFolders, j.runID)
		} else {
			fmt.Printf("Moved (permanent, cannot be undone): %d empty folder(s)\n", movedEmptyFolders)
		}
	}
	return opErr
}

// isCaseOnlyRename reports whether src and dst refer to the same file or
// directory in the same parent folder and differ only in the letter case of
// their final path component (FILEDO-0607).
func isCaseOnlyRename(src, dst string) bool {
	srcClean := trimTrailingSeparators(filepath.Clean(src))
	dstClean := trimTrailingSeparators(filepath.Clean(dst))
	srcBase := filepath.Base(srcClean)
	dstBase := filepath.Base(dstClean)
	if srcBase == dstBase || !strings.EqualFold(srcBase, dstBase) {
		return false
	}
	sameDir, derr := sameFilePaths(filepath.Dir(srcClean), filepath.Dir(dstClean))
	if derr != nil || !sameDir {
		return false
	}
	same, serr := sameFilePaths(srcClean, dstClean)
	return serr == nil && same
}

func buildPlannedMoveItem(src expandedUndoItem, dst string, sameVol, caseOnly bool) plannedMoveItem {
	pl := plannedMoveItem{
		src:        src,
		dst:        dst,
		origDst:    dst,
		sameVolume: sameVol,
	}
	if !caseOnly {
		if info, err := os.Lstat(dst); err == nil {
			pl.dstExists = true
			pl.dstIsDir = info.IsDir()
			pl.dstSize = info.Size()
			pl.dstMtime = info.ModTime()
			pl.dstMode = uint32(info.Mode().Perm())
			pl.dstVolRoot, _ = volumeRootForUndoPath(dst)
		}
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
			_ = removeEmptyTree(fsx.Child(root, e.Name()))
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
	item       int // place in copyBatch.items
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
		return true, false, di, &jsonRefusalError{
			code:   10,
			reason: reasonConflict,
			err:    fmt.Errorf("cannot replace non-file destination %q", dstPath),
		}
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
	return runPolicyCopy(verb, sourcePath, targetPath, policy, allowPermanent, nil)
}

// runPolicyCopy copies one file or folder, or, with a batch, the files of the
// batch in one undo run; sourcePath and targetPath then only name them.
func runPolicyCopy(verb, sourcePath, targetPath string, policy ConflictPolicy, allowPermanent bool, batch *copyBatch) error {
	if policy == ConflictDefault {
		policy = ConflictReplace
	}
	if allowPermanent {
		if aerr := refuseAtomicWithPermanent(verb); aerr != nil {
			return aerr
		}
	} else if envNoRecycle() {
		allowPermanent = true
	}
	if batch == nil {
		if err := refuseCopyPaths(verb, sourcePath, targetPath); err != nil {
			return err
		}
	}
	srcNorm, err := normalizeInspectTarget(sourcePath)
	if err != nil {
		return err
	}
	dstNorm, err := normalizeInspectTarget(targetPath)
	if err != nil {
		return err
	}
	if err := checkCreationProtectedPath(dstNorm); err != nil {
		return err
	}

	srcInfo, err := os.Stat(srcNorm)
	if err != nil {
		return preRunError(fmt.Errorf("source path is not accessible: %s: %w", srcNorm, err))
	}

	policyData := func() {
		if batch == nil || !batch.onlyNew {
			runData("conflictPolicy", string(policy))
		}
	}
	var plans []plannedCopyReplace
	var wantedDirs []string
	dirSource := make(map[string]string) // the source folder of a wanted one
	excludes := newCopyExcludeTracker(copyExcludes)
	var skippedIdentical, skippedOlder, skippedTie int64
	var left []leftFile // the files the policy takes out of the run, for `progress`
	var leftBytes int64
	leave := func(path string, size int64) {
		left = append(left, leftFile{path, size})
		leftBytes += size
	}
	var collisions caseCollisionIndex
	nameCollisions := 0 // a run that left names out never ends as done
	collisionErr := func() error {
		if nameCollisions == 0 {
			return nil
		}
		runNumber("nameCollisions", nameCollisions)
		return exitClassf(2, "copy incomplete: %d name collisions", nameCollisions)
	}
	reserved := make(map[string]bool)
	isSingleFile := batch == nil && !srcInfo.IsDir()
	fromTree := batch == nil && !isSingleFile
	// A file that fails out of a batch is copied again on its own, which tells why.
	failedItem := func(path, reason string) {
		if batch == nil {
			runItem("failed", path, reason)
		}
	}
	var guard creationGuard

	addPair := func(s string, si os.FileInfo, d string) error {
		di, serr := os.Lstat(d)
		if serr != nil {
			di = nil
		}
		if err := guard.check(d, di); err != nil {
			return err
		}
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
				policyData()
				return conflictError(d, "destination is not a regular file")
			case ConflictRename:
				newDst, rerr := conflictRenamePath(d, false, reserved)
				if rerr != nil {
					return rerr
				}
				if err := checkInstallFile(newDst, false); err != nil {
					return err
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
				return &jsonRefusalError{
					code:   10,
					reason: reasonConflict,
					err:    fmt.Errorf("cannot replace non-file destination %q", d),
				}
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
			leave(s, si.Size())
			return nil
		}

		switch policy {
		case ConflictFail:
			runConflictItem("conflict", d, "", string(ConflictFail), "destination already exists")
			policyData()
			return conflictError(d, "")

		case ConflictNewer:
			switch newerCompare(si.ModTime(), di.ModTime()) {
			case newerSrcOlder:
				skippedOlder++
				leave(s, si.Size())
				runConflictItem("skipped", d, "", string(ConflictNewer), "skipped-older")
				return nil
			case newerTie:
				skippedTie++
				leave(s, si.Size())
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
			if err := checkInstallFile(newDst, false); err != nil {
				return err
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

	if batch != nil {
		wantedParents := map[string]bool{}
		for n, it := range batch.items {
			if runStopRequested() {
				return nil
			}
			fi, serr := os.Lstat(it.src)
			if serr != nil || !fi.Mode().IsRegular() || isInspectReparseLink(it.src, fi) || refuseCopyPaths(verb, it.src, it.target) != nil {
				continue
			}
			if _, excluded := excludes.matchFile(it.src, fi.Name(), fi.Name()); excluded {
				batch.done[n] = true
				continue
			}
			d, serr := singleFileTarget(verb, it.src, it.target)
			if serr != nil || batch.taken[strings.ToLower(d)] {
				continue
			}
			batch.taken[strings.ToLower(d)] = true
			if there, lerr := os.Lstat(d); lerr == nil && (!there.Mode().IsRegular() || policy == ConflictFail) {
				continue
			}
			before := len(plans)
			if addPair(it.src, fi, d) != nil {
				continue
			}
			if len(plans) == before {
				batch.done[n] = true // the same file is there already, or the policy keeps the one there
				continue
			}
			plans[before].item = n
			if parent := filepath.Dir(plans[before].dst); !wantedParents[strings.ToLower(parent)] {
				wantedParents[strings.ToLower(parent)] = true
				wantedDirs = append(wantedDirs, parent)
			}
		}
	} else if srcInfo.IsDir() {
		err = copyTreeWalk(srcNorm, func(path string, info os.FileInfo, werr error) error {
			if runStopRequested() {
				return filepath.SkipAll
			}
			if werr != nil {
				return werr
			}
			rel, rerr := fsx.Rel(srcNorm, path)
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
				nameCollisions++
				runItem("skipped", path, "case-insensitive name collision")
				fmt.Printf("NAME COLLISION: %s and %s differ only in case and would land on one target name - only %s is copied\n", path, winner, winner)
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
						there, serr := os.Lstat(dstDir)
						if serr != nil {
							there = nil
						}
						if perr := guard.check(dstDir, there); perr != nil {
							return perr
						}
					}
					wantedDirs = append(wantedDirs, dstDir)
					dirSource[dstDir] = path
				}
				return nil
			}
			if !info.Mode().IsRegular() || isPartialName(info.Name()) {
				return nil
			}
			return addPair(path, info, fsx.Under(dstNorm, rel))
		})
		if err != nil {
			return err
		}
	} else {
		if _, excluded := excludes.matchFile(srcNorm, srcInfo.Name(), srcInfo.Name()); !excluded {
			targetForSingle := dstNorm
			if (strings.HasSuffix(targetPath, `\`) || strings.HasSuffix(targetPath, "/")) && !strings.HasSuffix(targetForSingle, `\`) {
				targetForSingle += `\`
			}
			resolvedDst, serr := singleFileTarget(verb, srcNorm, targetForSingle)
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
				policyData()
				return conflictError(d, "destination already exists as a file where source has a folder")
			}
			return &jsonRefusalError{
				code:   10,
				reason: reasonConflict,
				err:    fmt.Errorf("cannot create folder %q: destination already exists and is not a directory", d),
			}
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
		policyData()
		excludes.recordOutcome()
		recordAtomicSuccess()
		job, _ := openPolicyJob(verb, srcNorm, left)
		job.Finish(copyJobCounts{skipped: int64(len(left)), skippedBytes: leftBytes})
		fmt.Printf("Nothing to write (%d identical, %d older skipped, %d equal-mtime tie skipped%s).\n",
			skippedIdentical, skippedOlder, skippedTie, exSuffix)
		return collisionErr()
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
	summary := fmt.Sprintf("%s -> %s", srcNorm, dstNorm)
	if batch != nil {
		summary = fmt.Sprintf("%s %d item(s) -> %s", verb, len(batch.items), dstNorm)
	}
	j, err := openUndoJournal(undoRunHeader{
		Operation:    journalOp,
		Summary:      summary,
		Undoable:     canUndo,
		Storage:      storage,
		PlannedFiles: int64(len(plans)),
		PlannedBytes: plannedBytes,
	})
	if err != nil {
		return fmt.Errorf("cannot open undo journal: %w", err)
	}
	if !canUndo {
		// Nothing can be taken back, so no line has to be on disk before its file.
		j.afterFact = true
	}

	var replacedFiles, createdFiles, createdDirs, renamedFiles, copiedBytes, displacedBytes int64
	var lastRenamedDst string
	var singleVerifiedHash string
	var singleVerifiedSize int64
	var opErr error
	status := "completed"
	nextSeq := 0
	seenCreatedDirs := make(map[string]bool)

	// FILEDO-1616: the `progress` stream and its files; empty without an events file.
	job, listed := openPolicyJob(verb, srcNorm, left)
	progressCounts := func() copyJobCounts {
		return copyJobCounts{
			done: replacedFiles + createdFiles, doneBytes: copiedBytes,
			total: int64(len(plans)), totalBytes: plannedBytes,
			skipped: int64(len(left)), skippedBytes: leftBytes,
		}
	}

	if len(missingDirs) > 0 {
		var dirLines []undoJournalLine
		for _, d := range missingDirs {
			if runStopRequested() {
				status = "stopped"
				break
			}
			missing := missingDirsTopDown(d)
			if merr := makeFolder(d); merr != nil {
				failedItem(d, merr.Error())
				opErr = merr
				status = moveStatusOnErr(replacedFiles + createdFiles)
				break
			}
			takeFolderLooks(missing, dirSource[d], srcNorm)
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
	if len(plans) > 1 && (isTurboMode() || manySmallPlans(plans)) {
		stageWorkers = workersForPaths(WorkloadWriteModify, srcNorm, dstNorm)
	}

	for waveStart := 0; opErr == nil && status != "stopped" && waveStart < len(plans); {
		if runStopRequested() {
			status = "stopped"
			break
		}
		waveEnd := copyWaveEnd(plans, waveStart, stageWorkers)
		wave := plans[waveStart:waveEnd]
		if isAtomicMode() || (copySkipEmptyDirs && fromTree) {
			var dirLines []undoJournalLine
			for _, pl := range wave {
				parent := filepath.Dir(pl.dst)
				missing := missingDirsTopDown(parent)
				if merr := makeFolder(parent); merr != nil {
					runItem("failed", pl.dst, merr.Error())
					opErr = merr
					status = moveStatusOnErr(replacedFiles + createdFiles)
					break
				}
				if fromTree {
					takeFolderLooks(missing, filepath.Dir(pl.src), srcNorm)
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
		seqs := make([]int, len(wave))
		for wi := range wave {
			nextSeq++
			seqs[wi] = nextSeq
		}
		stagedLogged := make([]atomic.Bool, len(wave))
		stagedWave := make([]stagedReplace, len(wave))
		waveFiles := make([]*fileProgress, len(wave)) // ended once the file is in place
		job.Step(progressCounts, true)
		parallelForEach(stageWorkers, wave, runStopRequested, func(wi int, pl plannedCopyReplace) {
			waveFiles[wi] = listed.start(pl.src, pl.srcInfo.Size())
			p, hx, info, err := stageChangingSourceOwned(pl.src, pl.dst, pl.srcInfo, func(partialPath string) {
				stagedLogged[wi].Store(true)
				_ = j.recordCompletions([]undoJournalLine{copyStageIntentLine(seqs[wi], pl, partialPath)})
			}, listed.onBytes(waveFiles[wi]))
			wave[wi].srcInfo = info
			switch {
			case err != nil:
			case plainCopySkipsFlush(verb) && (canUndo || !pl.replace):
				p.SkipFlush() // the source stays, and so does a replaced version
			default:
				// Also when an old version goes for good: the new one is on disk before that.
				err = p.SyncAndClose(fsx.ModTimeOf(info))
			}
			stagedWave[wi] = stagedReplace{partial: p, shaHex: hx, err: err}
		})

		// One flush takes the intents of the whole wave to disk before its first
		// file is touched.
		binPlans := make([]binPlan, len(wave))
		intents := make([]undoJournalLine, 0, len(wave))
		for wi, pl := range wave {
			if stagedWave[wi].partial == nil && stagedWave[wi].err == nil {
				stagedWave[wi].err = errRunStopped // the stop came before its turn
			}
			if stagedWave[wi].err != nil {
				break
			}
			line := copyIntentLine(seqs[wi], pl, stagedWave[wi].shaHex)
			if stagedWave[wi].partial != nil {
				line.PartialPath = stagedWave[wi].partial.PartialPath()
			}
			intents = append(intents, line)
			if pl.replace && canUndo {
				binPlans[wi] = planBinItem(pl.dst)
				intents[wi].PlannedData = binPlans[wi].data
			}
		}
		intentErr := j.recordEntries(intents)
		if intentErr != nil {
			var aborts []undoJournalLine
			for wi, st := range stagedWave {
				if st.partial != nil {
					st.partial.Abort()
				}
				if stagedLogged[wi].Load() {
					aborts = append(aborts, undoJournalLine{Seq: seqs[wi], Op: copyOpForPlan(wave[wi]), Phase: undoPhaseAborted})
				}
			}
			_ = j.recordCompletions(aborts)
			opErr = intentErr
			status = moveStatusOnErr(replacedFiles + createdFiles)
			for _, f := range waveFiles {
				f.drop()
			}
			break
		}
		if len(intents) > 0 && testCopyAfterWaveIntent != nil {
			testCopyAfterWaveIntent()
		}
		settled := 0 // files of this wave whose outcome is in the journal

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
			seq := seqs[wi]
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
				failedItem(pl.dst, sterr.Error())
				batch.fail(pl)
				opErr = sterr
				status = moveStatusOnErr(replacedFiles + createdFiles)
				break
			}

			if pl.replace {
				var rec recycleRecord
				if canUndo {
					var rerr error
					rec, _, rerr = recyclePlanned(nil, pl.dst, binPlans[wi])
					if rerr != nil {
						partial.Abort()
						_ = j.recordCompletions([]undoJournalLine{{Seq: seq, Op: undoOpReplace, Phase: undoPhaseAborted}})
						failedItem(pl.dst, rerr.Error())
						batch.fail(pl)
						opErr = rerr
						status = moveStatusOnErr(replacedFiles + createdFiles)
						for ri := wi + 1; ri < len(wave); ri++ {
							if stagedWave[ri].partial != nil {
								stagedWave[ri].partial.Abort()
							}
						}
						break
					}
					_ = j.recordCompletions([]undoJournalLine{{
						Seq:         seq,
						Op:          undoOpReplace,
						Phase:       undoPhaseRecycled,
						VolumeRoot:  rec.VolumeRoot,
						RecycleInfo: rec.InfoPath,
						RecycleData: rec.DataPath,
					}})
					displacedBytes += pl.dstSize
				} else {
					clearReadOnlyIfNeeded(pl.dst)
				}
				// Without undo the rename itself replaces the old version, so a failure leaves it in place.
				if cerr := commitPartialWithLockRetry(nil, partial, pl.dst, fsx.ModTimeOf(pl.srcInfo), !canUndo, nil); cerr != nil {
					failedItem(pl.dst, cerr.Error())
					batch.fail(pl)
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
				_ = j.recordCompletions([]undoJournalLine{{
					Seq:       seq,
					Op:        undoOpReplace,
					Phase:     undoPhaseDone,
					NewSize:   pl.srcInfo.Size(),
					NewMtime:  formatUndoTime(pl.srcInfo.ModTime()),
					NewSha256: shaHex,
				}})
				replacedFiles++
				if isSingleFile && sharedCopyUndo == nil && isVerifiedMode() && shaHex != "" {
					singleVerifiedHash = shaHex
					singleVerifiedSize = pl.srcInfo.Size()
				}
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
					if attempt > 0 {
						again := pl
						again.dst = finalDst
						line := copyIntentLine(seq, again, shaHex)
						if partial != nil {
							line.PartialPath = partial.PartialPath()
						}
						if werr := j.recordEntry(line); werr != nil {
							partial.Abort()
							commitErr = werr
							break
						}
					}
					cerr := commitPartialWithLockRetry(nil, partial, finalDst, fsx.ModTimeOf(pl.srcInfo), false, nil)
					if cerr == nil {
						commitDone = true
						break
					}
					_ = j.recordCompletions([]undoJournalLine{{Seq: seq, Op: undoOpCreate, Phase: undoPhaseAborted}})
					if errors.Is(cerr, errDestinationExists) && pl.renamed {
						nextCand, rerr := conflictRenamePath(pl.origDst, false, nil)
						if rerr != nil {
							commitErr = rerr
							break
						}
						if perr := checkInstallFile(nextCand, false); perr != nil {
							commitErr = perr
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
						failedItem(finalDst, commitErr.Error())
					}
					batch.fail(pl)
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
				_ = j.recordCompletions([]undoJournalLine{{
					Seq:       seq,
					Op:        undoOpCreate,
					Phase:     undoPhaseDone,
					NewSize:   pl.srcInfo.Size(),
					NewMtime:  formatUndoTime(pl.srcInfo.ModTime()),
					NewSha256: shaHex,
				}})
				createdFiles++
				if isSingleFile && sharedCopyUndo == nil && isVerifiedMode() && shaHex != "" {
					singleVerifiedHash = shaHex
					singleVerifiedSize = pl.srcInfo.Size()
				}
				recordReceiptFile("copied", pl.src, finalDst, pl.srcInfo.Size(), shaHex, isVerifiedMode())
				if pl.renamed {
					renamedFiles++
					lastRenamedDst = finalDst
					runConflictItem("renamed", pl.origDst, finalDst, string(ConflictRename), "destination existed; wrote numbered copy")
				}
			}
			copiedBytes += pl.srcInfo.Size()
			if batch != nil {
				batch.done[pl.item] = true
			}
			settled = wi + 1
			waveFiles[wi].end("done", pl.srcInfo.Size())
			job.Step(progressCounts, true)
		}
		if opErr != nil || status == "stopped" {
			// A file that fails out of a batch is listed by its own run.
			if status != "stopped" && batch == nil && settled < len(waveFiles) {
				waveFiles[settled].end("failed", 0)
			}
			for _, f := range waveFiles {
				f.drop()
			}
			// The file that failed has its own line; the ones after it were not touched.
			if status != "stopped" && settled < len(intents) {
				settled++
			}
			var aborts []undoJournalLine
			for wi := settled; wi < len(intents); wi++ {
				aborts = append(aborts, undoJournalLine{Seq: seqs[wi], Op: intents[wi].Op, Phase: undoPhaseAborted})
			}
			for wi := len(intents); wi < len(wave); wi++ {
				if stagedLogged[wi].Load() {
					aborts = append(aborts, undoJournalLine{Seq: seqs[wi], Op: copyOpForPlan(wave[wi]), Phase: undoPhaseAborted})
				}
			}
			_ = j.recordCompletions(aborts)
			break
		}
		waveStart = waveEnd
	}

	counts := progressCounts()
	if batch != nil {
		// What a batch leaves is counted by the run that takes it up.
		counts.total, counts.totalBytes = counts.done, counts.doneBytes
	}
	job.Finish(counts)

	_ = j.closeFinish(status, replacedFiles+createdFiles, copiedBytes, displacedBytes)
	if isAtomicMode() && (opErr != nil || status == "stopped") {
		excludes.recordOutcome()
		if nextSeq > 0 {
			report := performAtomicRollback(j.runID)
			recordAtomicRollbackOutcome(report, j.runID, storage)
			runNumber("runId", j.runID)
			runData("runId", j.runID)
			policyData()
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
			policyData()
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
	policyData()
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
	if opErr == nil && status == "completed" && isSingleFile && sharedCopyUndo == nil && isVerifiedMode() && replacedFiles+createdFiles == 1 && singleVerifiedHash != "" {
		recordProducedCopyHash(singleVerifiedHash, singleVerifiedSize)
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
	if opErr == nil {
		return collisionErr()
	}
	return opErr
}

// A wave of a policy copy is staged under partial names, noted in the undo
// journal with one flush and then put in place. It holds many small files or a
// few large ones, so that the partial files never take much room.
const (
	copyWaveFiles = 64
	copyWaveBytes = 64 << 20
)

// manySmallPlans says the files are so small that opening, and flushing where a
// version goes for good, takes longer than the data does (FILEDO-1405).
func manySmallPlans(plans []plannedCopyReplace) bool {
	var size int64
	for _, pl := range plans {
		size += pl.srcInfo.Size()
	}
	return size/int64(len(plans)) <= 256<<10
}

func copyWaveEnd(plans []plannedCopyReplace, start, workers int) int {
	end, size := start, int64(0)
	for end < len(plans) && end-start < copyWaveFiles {
		size += plans[end].srcInfo.Size()
		if end-start >= workers && size > copyWaveBytes {
			break
		}
		end++
	}
	return end
}

func copyOpForPlan(pl plannedCopyReplace) string {
	if pl.replace {
		return undoOpReplace
	}
	return undoOpCreate
}

func copyStageIntentLine(seq int, pl plannedCopyReplace, partialPath string) undoJournalLine {
	return undoJournalLine{
		Seq:         seq,
		Op:          copyOpForPlan(pl),
		Phase:       undoPhaseIntent,
		Src:         pl.src,
		Dst:         pl.dst,
		PartialPath: partialPath,
		FileCount:   1,
	}
}

// copyIntentLine is the journal line written before the file is touched. It
// names the new content already: after a kill between the rename and the line
// that says so, undo has to know the file as its own (FILEDO-1405).
func copyIntentLine(seq int, pl plannedCopyReplace, shaHex string) undoJournalLine {
	line := undoJournalLine{Seq: seq, Op: undoOpCreate, Phase: undoPhaseIntent, Src: pl.src, Dst: pl.dst, Size: pl.srcInfo.Size(), FileCount: 1,
		NewSize: pl.srcInfo.Size(), NewMtime: formatUndoTime(pl.srcInfo.ModTime()), NewSha256: shaHex}
	if pl.replace {
		line.Op, line.Size, line.Mtime, line.Mode, line.VolumeRoot = undoOpReplace, pl.dstSize, formatUndoTime(pl.dstMtime), pl.dstMode, pl.dstVolRoot
	}
	return line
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
			runNext(outcomeNext{Hint: queryMissingHints["undo"]})
			return exitClassf(11, "run %d was not found (it may have been permanent, already pruned, or never recorded)", runID)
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
		fmt.Printf("  LOST (nothing left to restore it from): %s\n", lp)
	}

	if res.failed > 0 && res.conflicts == 0 && res.lost == 0 && int(atomic.LoadInt64(&res.denied)) == res.failed {
		// Every unrestored item was refused for rights: exit 12, so a caller can offer to run the undo as administrator (FILEDO-0595).
		return &jsonRefusalError{code: 12, reason: reasonPermission,
			err: fmt.Errorf("undo run %d incomplete: %d restored, %d failed: access denied - only an administrator can restore these items", runID, res.restored, res.failed)}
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
	denied        int64 // failed items Windows refused for rights (FILEDO-0595)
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

	elevated := undoProcessElevated()
	var protection wipeProtection

	var res undoExecOutcome
	failErr := func(err error) string {
		if errors.Is(err, os.ErrPermission) {
			atomic.AddInt64(&res.denied, 1)
		}
		return err.Error()
	}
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
			if e.Phase == undoPhaseAborted && e.Op == undoOpDelete && !atomicRollback && e.Src != "" && !fileExists(e.Src) {
				// The delete failed and the item is gone all the same: "0 restored" alone would read as success.
				recordUndoOutcome(e.Seq, "lost", e.Src, "it is neither at its place nor in the Recycle Bin")
			}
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
			if backFromBin(e, rec, e.Src) {
				return undoStepOutcome{e.Seq, "restored", e.Src, ""}
			}
			if fileExists(e.Src) {
				return undoStepOutcome{e.Seq, "conflict", e.Src, "a file already exists at the original path (kept untouched)"}
			}
			if !undoRecycle.Exists(rec) {
				return undoStepOutcome{e.Seq, "lost", e.Src, "missing from the Windows Recycle Bin"}
			}
			if rerr := restoreRecycleWithLockRetry(nil, rec, e.Src); rerr != nil {
				return undoStepOutcome{e.Seq, "failed", e.Src, failErr(rerr)}
			}
			return undoStepOutcome{e.Seq, "restored", e.Src, ""}

		case undoOpReplace:
			removeSafeUndoPartial(e)
			rec := recycleRecord{InfoPath: e.RecycleInfo, DataPath: e.RecycleData, VolumeRoot: e.VolumeRoot}
			if backFromBin(e, rec, e.Dst) {
				removeUndoSwap(e)
				return undoStepOutcome{e.Seq, "restored", e.Dst, ""}
			}
			if !undoRecycle.Exists(rec) {
				return undoStepOutcome{e.Seq, "lost", e.Dst, "previous version is no longer in the Windows Recycle Bin"}
			}
			if e.Phase == undoPhaseRecycled || !fileExists(e.Dst) {
				if fileExists(e.Dst) {
					return undoStepOutcome{e.Seq, "conflict", e.Dst, "target already exists"}
				}
				if rerr := restoreRecycleWithLockRetry(nil, rec, e.Dst); rerr != nil {
					return undoStepOutcome{e.Seq, "failed", e.Dst, failErr(rerr)}
				}
				if e.Phase != undoPhaseRecycled {
					removeUndoSwap(e)
				}
				return undoStepOutcome{e.Seq, "restored", e.Dst, ""}
			}
			match, merr := fileMatchesExpected(e.Dst, e.NewSize, e.NewMtime, e.NewSha256)
			if merr != nil {
				return undoStepOutcome{e.Seq, "failed", e.Dst, failErr(merr)}
			}
			if !match {
				return undoStepOutcome{e.Seq, "conflict", e.Dst, "destination was modified after the replace run (kept untouched)"}
			}
			if err := swapRestoreFromRecycle(rec, e.Dst); err != nil {
				return undoStepOutcome{e.Seq, "failed", e.Dst, failErr(err)}
			}
			return undoStepOutcome{e.Seq, "restored", e.Dst, ""}

		case undoOpSetMeta:
			status, reason := undoSetMetaEntry(e, atomicRollback || len(visited) > 1)
			return undoStepOutcome{e.Seq, status, e.Dst, reason}

		case undoOpUnblock:
			status, reason := undoUnblockEntry(e)
			return undoStepOutcome{e.Seq, status, e.Dst, reason}

		case undoOpCreateLink:
			status, reason := undoCreateLinkEntry(e)
			return undoStepOutcome{e.Seq, status, e.Dst, reason}

		case undoOpDeleteTask:
			status, reason := undoDeleteTaskEntry(runID, e)
			return undoStepOutcome{e.Seq, status, e.Src, reason}

		case undoOpCreateTask, undoOpReplaceTask:
			status, reason := undoRegisterTaskEntry(runID, e)
			return undoStepOutcome{e.Seq, status, e.Src, reason}

		case undoOpDeleteLink:
			status, reason := undoDeleteLinkEntry(e)
			return undoStepOutcome{e.Seq, status, e.Src, reason}

		case undoOpCreate:
			if !fileExists(e.Dst) {
				return undoStepOutcome{e.Seq, "restored", e.Dst, ""}
			}
			if emptyTargetIsBack(e) {
				return undoStepOutcome{e.Seq, "restored", e.Dst, ""}
			}
			match, merr := fileMatchesExpected(e.Dst, e.NewSize, e.NewMtime, e.NewSha256)
			if merr != nil {
				return undoStepOutcome{e.Seq, "failed", e.Dst, failErr(merr)}
			}
			if !match {
				return undoStepOutcome{e.Seq, "conflict", e.Dst, "copied file was modified after the run (kept untouched)"}
			}
			if why := chainArchiveSourceGone(st, e); why != "" {
				return undoStepOutcome{e.Seq, "conflict", e.Dst, why}
			}
			clearReadOnlyIfNeeded(e.Dst)
			if rerr := removeWithLockRetry(nil, e.Dst); rerr != nil {
				return undoStepOutcome{e.Seq, "failed", e.Dst, failErr(rerr)}
			}
			if eerr := putEmptyTargetBack(e); eerr != nil {
				return undoStepOutcome{e.Seq, "failed", e.Dst, failErr(eerr)}
			}
			return undoStepOutcome{e.Seq, "restored", e.Dst, ""}

		case undoOpMove:
			if backFromMove(e, recycleRecord{}) {
				return undoStepOutcome{e.Seq, "restored", e.Src, ""}
			}
			if fileExists(e.Src) && !isCaseOnlyRename(e.Dst, e.Src) {
				return undoStepOutcome{e.Seq, "conflict", e.Src, "a file already exists at the original path (kept untouched)"}
			}
			if !fileExists(e.Dst) {
				return undoStepOutcome{e.Seq, "lost", e.Dst, "moved file is no longer at its destination"}
			}
			if err := os.MkdirAll(filepath.Dir(e.Src), 0o755); err != nil {
				return undoStepOutcome{e.Seq, "failed", e.Src, failErr(err)}
			}
			if rerr := renameNoReplaceWithLockRetry(nil, e.Dst, e.Src); rerr != nil {
				return undoStepOutcome{e.Seq, "failed", e.Src, failErr(rerr)}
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
						return undoStepOutcome{e.Seq, "failed", e.Dst, failErr(rerr)}
					}
				}
				return undoStepOutcome{e.Seq, "restored", e.Dst, ""}
			}
			if backFromMove(e, dstRec) {
				if fileExists(e.Dst) {
					return undoStepOutcome{e.Seq, "restored", e.Src, ""}
				}
			} else {
				if fileExists(e.Src) && !isCaseOnlyRename(e.Dst, e.Src) {
					return undoStepOutcome{e.Seq, "conflict", e.Src, "a file already exists at the original path (kept untouched)"}
				}
				if !fileExists(e.Dst) {
					return undoStepOutcome{e.Seq, "lost", e.Dst, "moved file is no longer at its destination"}
				}
				if err := os.MkdirAll(filepath.Dir(e.Src), 0o755); err != nil {
					return undoStepOutcome{e.Seq, "failed", e.Src, failErr(err)}
				}
				if rerr := renameNoReplaceWithLockRetry(nil, e.Dst, e.Src); rerr != nil {
					return undoStepOutcome{e.Seq, "failed", e.Src, failErr(rerr)}
				}
			}
			if dstRec.DataPath != "" {
				if !undoRecycle.Exists(dstRec) {
					return undoStepOutcome{e.Seq, "lost", e.Dst, "moved file restored, but displaced destination is no longer in the Recycle Bin"}
				}
				if rerr := restoreRecycleWithLockRetry(nil, dstRec, e.Dst); rerr != nil {
					return undoStepOutcome{e.Seq, "failed", e.Dst, failErr(rerr)}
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
							return undoStepOutcome{e.Seq, "failed", e.Dst, failErr(rerr)}
						}
					} else {
						return undoStepOutcome{e.Seq, "lost", e.Dst, "displaced destination is no longer in the Recycle Bin"}
					}
				}
				return undoStepOutcome{e.Seq, "restored", e.Dst, ""}
			}
			if e.CopyBack {
				status, path, reason := undoCopyBack(e, failErr)
				return undoStepOutcome{e.Seq, status, path, reason}
			}
			if e.Phase == undoPhaseCopied {
				if fileExists(e.Dst) {
					match, merr := fileMatchesExpected(e.Dst, e.NewSize, e.NewMtime, e.NewSha256)
					if merr != nil {
						return undoStepOutcome{e.Seq, "failed", e.Dst, failErr(merr)}
					}
					if !match {
						return undoStepOutcome{e.Seq, "conflict", e.Dst, "copied destination was modified after interruption"}
					}
					clearReadOnlyIfNeeded(e.Dst)
					if rerr := removeWithLockRetry(nil, e.Dst); rerr != nil {
						return undoStepOutcome{e.Seq, "failed", e.Dst, failErr(rerr)}
					}
				}
				if dstRec.DataPath != "" {
					if !undoRecycle.Exists(dstRec) {
						return undoStepOutcome{e.Seq, "lost", e.Dst, "displaced destination is no longer in the Recycle Bin"}
					}
					if rerr := restoreRecycleWithLockRetry(nil, dstRec, e.Dst); rerr != nil {
						return undoStepOutcome{e.Seq, "failed", e.Dst, failErr(rerr)}
					}
				}
				return undoStepOutcome{e.Seq, "restored", e.Src, ""}
			}
			// undoPhaseDone
			if backFromBin(e, srcRec, e.Src) {
				if dstRec.DataPath != "" && !undoRecycle.Exists(dstRec) && fileExists(e.Dst) {
					return undoStepOutcome{e.Seq, "restored", e.Src, ""} // the displaced file is back too
				}
			} else {
				if fileExists(e.Src) {
					return undoStepOutcome{e.Seq, "conflict", e.Src, "a file already exists at the original path (kept untouched)"}
				}
				if !undoRecycle.Exists(srcRec) {
					return undoStepOutcome{e.Seq, "lost", e.Src, "original file is no longer in the Windows Recycle Bin"}
				}
				if rerr := restoreRecycleWithLockRetry(nil, srcRec, e.Src); rerr != nil {
					return undoStepOutcome{e.Seq, "failed", e.Src, failErr(rerr)}
				}
			}
			if fileExists(e.Dst) {
				match, merr := fileMatchesExpected(e.Dst, e.NewSize, e.NewMtime, e.NewSha256)
				if merr != nil {
					return undoStepOutcome{e.Seq, "failed", e.Dst, failErr(merr)}
				}
				if !match {
					return undoStepOutcome{e.Seq, "conflict", e.Dst, "destination was modified after the cross-drive move (kept untouched)"}
				}
				clearReadOnlyIfNeeded(e.Dst)
				if rerr := removeWithLockRetry(nil, e.Dst); rerr != nil {
					return undoStepOutcome{e.Seq, "failed", e.Dst, failErr(rerr)}
				}
			}
			if dstRec.DataPath != "" && !fileExists(e.Dst) && undoRecycle.Exists(dstRec) {
				_ = undoRecycle.RestoreFile(dstRec, e.Dst)
			}
			return undoStepOutcome{e.Seq, "restored", e.Src, ""}
		}
		return undoStepOutcome{}
	}

	for idx := 0; idx < len(todo); {
		e := todo[idx]
		if elevated && e.Op != undoOpChildRun {
			if badPath, reason := checkElevatedUndoEntryPaths(&protection, e); reason != "" {
				_ = appendUndoLineToRun(st.Path, undoJournalLine{Kind: undoJournalUndoEntry, Seq: e.Seq, UndoStatus: "failed", Reason: reason})
				recordUndoOutcome(e.Seq, "failed", badPath, reason)
				idx++
				continue
			}
		}
		if e.Op == undoOpCreateDir {
			info, serr := os.Lstat(e.Dst)
			if errors.Is(serr, os.ErrNotExist) {
				_ = appendUndoLineToRun(st.Path, undoJournalLine{Kind: undoJournalUndoEntry, Seq: e.Seq, UndoStatus: "restored"})
				idx++
				continue
			}
			if serr != nil {
				_ = appendUndoLineToRun(st.Path, undoJournalLine{Kind: undoJournalUndoEntry, Seq: e.Seq, UndoStatus: "failed", Reason: serr.Error()})
				recordUndoOutcome(e.Seq, "failed", e.Dst, failErr(serr))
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
					recordUndoOutcome(e.Seq, "failed", e.Dst, failErr(rerr))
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
		if e.Op == undoOpRemoveDir {
			if err := os.MkdirAll(e.Src, 0o755); err != nil {
				_ = appendUndoLineToRun(st.Path, undoJournalLine{Kind: undoJournalUndoEntry, Seq: e.Seq, UndoStatus: "failed", Reason: err.Error()})
				recordUndoOutcome(e.Seq, "failed", e.Src, failErr(err))
			} else {
				fsx.SetFolderLook(e.Src, e.Attrs)
				_ = appendUndoLineToRun(st.Path, undoJournalLine{Kind: undoJournalUndoEntry, Seq: e.Seq, UndoStatus: "restored"})
				if st.Header.PlannedFiles == 0 {
					recordUndoOutcome(e.Seq, "restored", e.Src, "")
				}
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
					recordUndoOutcome(e.Seq, "failed", childLabel, failErr(cerr))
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
			res.denied += childRes.denied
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
			if backFromBin(e, rec, e.Src) {
				_ = appendUndoLineToRun(st.Path, undoJournalLine{Kind: undoJournalUndoEntry, Seq: e.Seq, UndoStatus: "restored"})
				recordUndoOutcome(e.Seq, "restored", e.Src, "")
				idx++
				continue
			}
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
					recordUndoOutcome(e.Seq, "failed", e.Src, failErr(rerr))
				} else {
					_ = appendUndoLineToRun(st.Path, undoJournalLine{Kind: undoJournalUndoEntry, Seq: e.Seq, UndoStatus: "restored"})
					recordUndoOutcome(e.Seq, "restored", e.Src, "")
				}
				idx++
				continue
			}
			if serr != nil {
				_ = appendUndoLineToRun(st.Path, undoJournalLine{Kind: undoJournalUndoEntry, Seq: e.Seq, UndoStatus: "failed", Reason: serr.Error()})
				recordUndoOutcome(e.Seq, "failed", e.Src, failErr(serr))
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
			tell := heldNotices.hold()
			dirRestored, dirConflicts, dirFails := mergeRestoreRecycledDir(rec.DataPath, e.Src, hasBinRights(filepath.Dir(rec.DataPath), rec.DataPath), recordMergeItem)
			tell()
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
			paths := newUndoWavePaths()
			paths.add(e.Src, e.Dst)
			for waveEnd < len(todo) && waveEnd-idx < recycleBatchWaveSize {
				cand := todo[waveEnd]
				if cand.Op == undoOpDeleteDir || cand.Op == undoOpCreateDir || cand.Op == undoOpRemoveDir || cand.Op == undoOpChildRun || cand.IsDir {
					break
				}
				if elevated {
					if _, reason := checkElevatedUndoEntryPaths(&protection, cand); reason != "" {
						break
					}
				}
				if paths.overlaps(cand.Src) || paths.overlaps(cand.Dst) {
					break
				}
				paths.add(cand.Src, cand.Dst)
				waveEnd++
			}
		}

		wave := todo[idx:waveEnd]
		outcomes := make([]undoStepOutcome, len(wave))
		run := parallelForEach[*undoEntryState]
		if undoWaveIsRenames(wave) {
			run = renamesInTurn[*undoEntryState]
		}
		tell := heldNotices.hold()
		run(undoWorkers, wave, nil, func(i int, entry *undoEntryState) {
			outcomes[i] = executeUndoSingle(entry)
		})
		tell()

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
	} else if elevated {
		forgetElevatedRun(st.Path, st.Entries)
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
	swapPath := undoSwapName(dst, time.Now())
	if err := fsx.RenameNoReplace(dst, swapPath); err != nil {
		return err
	}
	if err := takeFromBin(rec, dst); err != nil {
		_ = fsx.RenameNoReplace(swapPath, dst)
		return err
	}
	_ = os.Remove(swapPath)
	_ = undoRecycle.RemoveMetadata(rec)
	undoRecycle.NotifyChange(dst)
	return nil
}

// mergeRestoreRecycledDir puts what is in srcDir back into a folder that is there
// again. binRights says that the shell gave the items the rights of the bin.
func mergeRestoreRecycledDir(srcDir, dstDir string, binRights bool, recordItem func(kind, path, reason string)) (restored, conflicts, failed int) {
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
		s := fsx.Child(srcDir, e.Name())
		d := fsx.Child(dstDir, e.Name())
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
				if binRights {
					inheritFolderRights(d)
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
			if binRights {
				inheritFolderRights(lt.d)
			}
			undoRecycle.NotifyChange(lt.d)
			results[lt.idx] = mergeResult{restored: 1}
		})
	}

	for _, i := range subdirIdxs {
		s := fsx.Child(srcDir, entries[i].Name())
		d := fsx.Child(dstDir, entries[i].Name())
		r, c, f := mergeRestoreRecycledDir(s, d, binRights, recordItem)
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
	_ = fsx.Walk(dir, func(_ string, info os.FileInfo, err error) error {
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
