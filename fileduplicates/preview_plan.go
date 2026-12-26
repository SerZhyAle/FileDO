package fileduplicates

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io/fs"
	"os"
	"path/filepath"
	"strings"
	"time"

	"filedo/callstat"
	"filedo/fsx"
)

// PreviewPlanSchemaVersion is the JSON format version shared between the
// read-only preview scan (`--plan-out`) and `cd from plan`.
const PreviewPlanSchemaVersion = 1

// PlanSkipItem records one duplicate victim that was skipped during plan apply.
type PlanSkipItem struct {
	Path        string
	Destination string // colliding destination path when skipped by conflict policy
	Reason      string // "missing", "changed", "keeper_missing", "keeper_changed", "same_file", "kept", "skipped-older", "skipped-tie"
	Policy      string // applied conflict policy when skipped due to collision
}

// PlanErrorItem records one duplicate victim that failed to delete or move
// during plan apply (e.g. access denied or sharing violation).
type PlanErrorItem struct {
	Path    string
	Message string
}

// PreviewPlan captures the exact duplicate groups and file snapshots produced
// by a read-only preview scan so that applying the plan later skips any file
// that was modified, replaced, or deleted in the meantime.
type PreviewPlan struct {
	SchemaVersion   int                `json:"schemaVersion"`
	Operation       string             `json:"operation,omitempty"`
	PlannedAction   string             `json:"plannedAction,omitempty"`
	TargetDir       string             `json:"targetDir,omitempty"`
	CreatedAt       string             `json:"createdAt,omitempty"`
	RootPath        string             `json:"rootPath"`
	RootPaths       []string           `json:"rootPaths,omitempty"`
	PreferDirs      []string           `json:"preferDirs,omitempty"`
	ArchivePath     string             `json:"archivePath,omitempty"`
	ArchiveSealed   bool               `json:"archiveSealed,omitempty"`
	PruneEmptyDirs  bool               `json:"pruneEmptyDirs,omitempty"`
	SelectionMode   string             `json:"selectionMode"`
	RuleDescription string             `json:"ruleDescription"`
	TotalFiles      int                `json:"totalFiles"`
	Unreadable      int                `json:"unreadable"`
	DuplicateGroups int                `json:"duplicateGroups"`
	DuplicateFiles  int                `json:"duplicateFiles"`
	DuplicateSize   int64              `json:"duplicateSize"`
	ReportPath      string             `json:"reportPath,omitempty"`
	Groups          []PreviewPlanGroup `json:"groups"`
}

// PreviewPlanGroup is one duplicate group with its chosen keeper and victims.
type PreviewPlanGroup struct {
	Size    int64             `json:"size"`
	Keeper  PreviewPlanFile   `json:"keeper"`
	Victims []PreviewPlanFile `json:"victims"`
}

// PreviewPlanFile holds the on-disk identity snapshot recorded at preview time.
type PreviewPlanFile struct {
	Path               string `json:"path"`
	Size               int64  `json:"size"`
	ModTimeUnixNano    int64  `json:"modTimeUnixNano"`
	VolSerial          uint32 `json:"volSerial"`
	FileIndex          uint64 `json:"fileIndex"`
	ChangeTimeUnixNano int64  `json:"changeTimeUnixNano"`
	FullHash           string `json:"fullHash"`
}

func planFileFrom(f DuplicateFileInfo) PreviewPlanFile {
	return PreviewPlanFile{
		Path:               f.Path,
		Size:               f.Size,
		ModTimeUnixNano:    f.ModTime.UnixNano(),
		VolSerial:          f.VolSerial,
		FileIndex:          f.FileIndex,
		ChangeTimeUnixNano: f.ChangeTime.UnixNano(),
		FullHash:           f.FullHash,
	}
}

func writePreviewPlan(path string, result *DuplicateResult, options DuplicateOptions, groups [][]DuplicateFileInfo) error {
	plannedAction := ""
	switch options.Action {
	case DeleteAction:
		plannedAction = "delete"
	case MoveAction:
		plannedAction = "move"
	case ArchiveDeleteAction:
		plannedAction = "archive-delete"
	}
	plan := PreviewPlan{
		SchemaVersion:   PreviewPlanSchemaVersion,
		Operation:       "check-duplicates",
		PlannedAction:   plannedAction,
		TargetDir:       options.TargetDir,
		CreatedAt:       time.Now().UTC().Format(time.RFC3339Nano),
		RootPath:        result.RootPath,
		RootPaths:       result.RootPaths,
		PreferDirs:      options.PreferDirs,
		ArchivePath:     options.ArchivePath,
		ArchiveSealed:   options.ArchiveSealed,
		PruneEmptyDirs:  options.PruneEmptyDirs,
		SelectionMode:   options.RuleToken(),
		RuleDescription: options.RuleDescription(),
		TotalFiles:      result.TotalFiles,
		Unreadable:      result.Unreadable,
		DuplicateGroups: len(groups),
		DuplicateFiles:  result.DuplicateFiles,
		DuplicateSize:   result.DuplicateSize,
		Groups:          make([]PreviewPlanGroup, 0, len(groups)),
	}
	if options.OutputFileSpecified {
		if abs, err := fsx.Abs(options.OutputPath); err == nil {
			plan.ReportPath = abs
		} else {
			plan.ReportPath = options.OutputPath
		}
	}
	for _, g := range groups {
		if len(g) < 2 {
			continue
		}
		pg := PreviewPlanGroup{
			Size:    g[0].Size,
			Keeper:  planFileFrom(g[0]),
			Victims: make([]PreviewPlanFile, 0, len(g)-1),
		}
		for _, v := range g[1:] {
			pg.Victims = append(pg.Victims, planFileFrom(v))
		}
		plan.Groups = append(plan.Groups, pg)
	}

	data, err := json.Marshal(plan)
	if err != nil {
		return err
	}
	dir := filepath.Dir(path)
	if err := os.MkdirAll(dir, 0o755); err != nil {
		return err
	}
	tmp, err := os.CreateTemp(dir, ".filedo-dup-plan-*.tmp")
	if err != nil {
		return err
	}
	tmpName := tmp.Name()
	cleanup := func(e error) error {
		tmp.Close()
		os.Remove(tmpName)
		return e
	}
	if _, err := tmp.Write(data); err != nil {
		return cleanup(err)
	}
	if err := callstat.Sync("flush.file", tmp); err != nil {
		return cleanup(err)
	}
	if err := tmp.Close(); err != nil {
		os.Remove(tmpName)
		return err
	}
	if err := os.Rename(tmpName, path); err != nil {
		os.Remove(tmpName)
		return err
	}
	return nil
}

// LoadPreviewPlan reads and validates a preview plan JSON file written by a
// preview scan.
func LoadPreviewPlan(path string) (*PreviewPlan, error) {
	data, err := os.ReadFile(path)
	if err != nil {
		return nil, fmt.Errorf("cannot read duplicate preview plan %s: %w", path, err)
	}
	var plan PreviewPlan
	if err := json.Unmarshal(data, &plan); err != nil {
		return nil, fmt.Errorf("invalid duplicate preview plan %s: %w", path, err)
	}
	if plan.SchemaVersion != PreviewPlanSchemaVersion {
		return nil, &UsageError{Msg: fmt.Sprintf("duplicate preview plan %s has unsupported schema version %d", path, plan.SchemaVersion)}
	}
	return &plan, nil
}

type snapshotStatus int

const (
	snapshotOK snapshotStatus = iota
	snapshotMissing
	snapshotChanged
	snapshotError
)

// checkSnapshot re-stats and identifies path on disk and compares it against
// the preview snapshot. A missing, non-regular, resized, rewritten, or
// replaced file is reported as missing or changed rather than failing silently.
func checkSnapshot(snap PreviewPlanFile) (DuplicateFileInfo, snapshotStatus, error) {
	info, err := os.Lstat(snap.Path)
	if err != nil {
		if errors.Is(err, fs.ErrNotExist) {
			return DuplicateFileInfo{}, snapshotMissing, nil
		}
		return DuplicateFileInfo{}, snapshotError, err
	}
	if !info.Mode().IsRegular() {
		return DuplicateFileInfo{}, snapshotChanged, nil
	}
	live := fileInfoFrom(snap.Path, info)
	if err := identify(&live); err != nil {
		if errors.Is(err, fs.ErrNotExist) {
			return DuplicateFileInfo{}, snapshotMissing, nil
		}
		return DuplicateFileInfo{}, snapshotError, err
	}
	if !snapshotMatches(live, snap) {
		return live, snapshotChanged, nil
	}
	return live, snapshotOK, nil
}

func snapshotMatches(live DuplicateFileInfo, snap PreviewPlanFile) bool {
	if !live.identified {
		return false
	}
	if live.Size != snap.Size {
		return false
	}
	if live.ModTime.UnixNano() != snap.ModTimeUnixNano {
		return false
	}
	if live.VolSerial != snap.VolSerial || live.FileIndex != snap.FileIndex {
		return false
	}
	if live.ChangeTime.UnixNano() != snap.ChangeTimeUnixNano {
		return false
	}
	return true
}

func planGroupsAsFileInfos(plan *PreviewPlan) [][]DuplicateFileInfo {
	out := make([][]DuplicateFileInfo, 0, len(plan.Groups))
	for _, g := range plan.Groups {
		row := make([]DuplicateFileInfo, 0, 1+len(g.Victims))
		row = append(row, DuplicateFileInfo{Path: g.Keeper.Path, Size: g.Keeper.Size, IsOriginal: true})
		for _, v := range g.Victims {
			row = append(row, DuplicateFileInfo{Path: v.Path, Size: v.Size})
		}
		out = append(out, row)
	}
	return out
}

// verifyWholePlan is the --require-unchanged gate: it proves, before anything
// is touched, that the scan read everything and that every kept file and every
// copy to remove is still the file that was reviewed, with the same bytes.
// One miss refuses the whole plan.
func verifyWholePlan(plan *PreviewPlan, stopped func() bool) error {
	refuse := func(path, why string) error {
		return fmt.Errorf("%w: the reviewed plan is no longer complete and current (%s: %s); nothing was removed - scan again", ErrConflict, why, path)
	}
	if plan.Unreadable > 0 {
		return refuse(plan.RootPath, fmt.Sprintf("the scan could not read %d item(s)", plan.Unreadable))
	}
	type objectKey struct {
		vol uint32
		idx uint64
	}
	listed := make(map[objectKey]bool)
	verify := func(f PreviewPlanFile) error {
		live, status, err := checkSnapshot(f)
		switch status {
		case snapshotMissing:
			return refuse(f.Path, "missing")
		case snapshotChanged:
			return refuse(f.Path, "changed")
		case snapshotError:
			return refuse(f.Path, "cannot be verified: "+err.Error())
		}
		key := objectKey{live.VolSerial, live.FileIndex}
		if listed[key] {
			return refuse(f.Path, "listed twice")
		}
		listed[key] = true
		return nil
	}
	halted := fmt.Errorf("%w: while verifying the plan; nothing was removed", ErrStopped)
	for _, g := range plan.Groups {
		if len(g.Victims) == 0 {
			continue
		}
		if err := verify(g.Keeper); err != nil {
			return err
		}
		for _, v := range g.Victims {
			if stopped() {
				return halted
			}
			if err := verify(v); err != nil {
				return err
			}
			same, err := sameContent(g.Keeper.Path, v.Path, stopped)
			if errors.Is(err, ErrStopped) {
				return halted
			}
			if err != nil {
				return refuse(v.Path, "cannot be read: "+err.Error())
			}
			if !same {
				return refuse(v.Path, "content differs from the kept copy")
			}
		}
	}
	return nil
}

// ApplyPreviewPlan executes a previously previewed delete or move plan.
//
// Before touching any victim, FileDO verifies both the group's keeper and the
// victim against their preview snapshots (size, modification time, volume
// serial, file index, and change time) AND compares their bytes directly.
// Any file that was modified, replaced, or disappeared since preview is
// skipped, preserved, and listed in result.Actions.SkippedItems; untouched
// duplicates are cleaned up normally.
func ApplyPreviewPlan(planPath string, options DuplicateOptions) (*DuplicateResult, error) {
	startTime := time.Now()
	result := &DuplicateResult{
		MinFileSize: MIN_DUPLICATE_FILE_SIZE,
		Groups:      make(map[string][]DuplicateFileInfo),
	}

	if err := options.Validate(); err != nil {
		return result, err
	}
	if options.Action != DeleteAction && options.Action != MoveAction && options.Action != ArchiveDeleteAction {
		return result, &UsageError{Msg: "check-duplicates: 'cd from plan' requires 'del', 'move <folder>', or 'archive-del'"}
	}
	if err := options.CheckConsent(); err != nil {
		return result, err
	}

	plan, err := LoadPreviewPlan(planPath)
	if err != nil {
		return result, err
	}

	result.RootPath = plan.RootPath
	if len(plan.RootPaths) > 0 {
		result.RootPaths = append([]string(nil), plan.RootPaths...)
	} else if plan.RootPath != "" {
		result.RootPaths = []string{plan.RootPath}
	}
	result.TotalFiles = plan.TotalFiles
	result.Unreadable = plan.Unreadable
	result.DuplicateGroups = len(plan.Groups)
	result.OrderedGroups = make([][]DuplicateFileInfo, 0, len(plan.Groups))
	totalVictims := 0
	for _, g := range plan.Groups {
		totalVictims += len(g.Victims)
		result.DuplicateSize += g.Size * int64(len(g.Victims))
		row := make([]DuplicateFileInfo, 0, 1+len(g.Victims))
		row = append(row, DuplicateFileInfo{Path: g.Keeper.Path, Size: g.Keeper.Size, FullHash: g.Keeper.FullHash, IsOriginal: true})
		for _, v := range g.Victims {
			row = append(row, DuplicateFileInfo{Path: v.Path, Size: v.Size, FullHash: v.FullHash})
		}
		result.OrderedGroups = append(result.OrderedGroups, row)
	}
	result.DuplicateFiles = totalVictims

	rs := newRunState(&options)
	rs.roots = result.RootPaths
	if len(options.PreferDirs) > 0 {
		rs.prefer = newPreferDirMatcher(options.PreferDirs)
	} else if len(plan.PreferDirs) > 0 {
		rs.prefer = newPreferDirMatcher(plan.PreferDirs)
	}

	// Guard protected locations (DUP-06): -y never bypasses protected roots or system folders.
	for _, rp := range result.RootPaths {
		if rp != "" {
			if protected, reason := classifyProtected(rp); protected {
				if err := rs.confirmProtected(rp, reason); err != nil {
					return result, err
				}
			}
		}
	}
	if where, reason, found := firstInSystemFolder(planGroupsAsFileInfos(plan)); found {
		if err := rs.confirmProtected(where, "in "+reason); err != nil {
			return result, err
		}
	}
	if err := options.prepareTarget(); err != nil {
		return result, err
	}

	if len(plan.Groups) == 0 {
		fmt.Println("No duplicate files in plan.")
		result.ProcessingTime = time.Since(startTime)
		return result, nil
	}
	if options.RequireUnchanged {
		if err := verifyWholePlan(plan, rs.stopped); err != nil {
			return result, err
		}
	}
	if options.PreflightFunc != nil {
		var victims []DuplicateFileInfo
		for _, g := range result.OrderedGroups {
			if len(g) > 1 {
				victims = append(victims, g[1:]...)
			}
		}
		if err := options.PreflightFunc(victims); err != nil {
			return result, err
		}
	}

	if plan.RuleDescription != "" {
		fmt.Printf("\nRule: %s.\n", plan.RuleDescription)
	}
	if options.Action == MoveAction {
		fmt.Printf("Duplicates are moved to %s; an existing file there is never replaced.\n", options.TargetDir)
	}

	type objectKey struct {
		vol uint32
		idx uint64
	}
	keeperPaths := make(map[string]bool, len(plan.Groups))
	for _, g := range plan.Groups {
		if g.Keeper.Path != "" {
			keeperPaths[strings.ToLower(filepath.Clean(g.Keeper.Path))] = true
		}
	}
	seenVictimObj := make(map[objectKey]bool)
	seenVictimPath := make(map[string]bool)

	var sum ActionSummary
	var firstFailErr error
	recordFail := func(path string, err error) {
		sum.Failed++
		sum.FailedItems = append(sum.FailedItems, PlanErrorItem{Path: path, Message: err.Error()})
		if firstFailErr == nil {
			firstFailErr = err
		}
		fmt.Fprintf(os.Stderr, "Error processing %s: %v\n", path, err)
	}
	recordStale := func(path, reason, label string) {
		sum.Skipped++
		sum.StaleSkipped++
		sum.SkippedItems = append(sum.SkippedItems, PlanSkipItem{Path: path, Reason: reason})
		fmt.Printf("Skipped (%s): %s\n", label, path)
	}

	if options.Action == ArchiveDeleteAction {
		if options.ArchiveFunc == nil {
			return result, &UsageError{Msg: "check-duplicates: archive-del requires an archive handler"}
		}
		var verifiedVictims []DuplicateFileInfo
		for _, g := range plan.Groups {
			if len(g.Victims) == 0 {
				continue
			}
			_, kStatus, kErr := checkSnapshot(g.Keeper)
			if kStatus != snapshotOK {
				if kStatus == snapshotError {
					return result, fmt.Errorf("cannot verify kept file %s: %w", g.Keeper.Path, kErr)
				}
				continue
			}
			for _, v := range g.Victims {
				if sameObject(g.Keeper.Path, v.Path) {
					continue
				}
				liveV, vStatus, vErr := checkSnapshot(v)
				if vStatus != snapshotOK {
					if vStatus == snapshotError {
						return result, vErr
					}
					continue
				}
				verifiedVictims = append(verifiedVictims, liveV)
			}
		}
		if len(verifiedVictims) > 0 {
			archSum, aerr := options.ArchiveFunc(verifiedVictims, result.RootPaths)
			if aerr != nil {
				return result, aerr
			}
			sum.Archive = archSum
		}
	}

	var pendingDel []DuplicateFileInfo
	flushPendingDel := func() {
		if len(pendingDel) == 0 {
			return
		}
		batchErrs := options.DeleteBatchFunc(pendingDel)
		for i, v := range pendingDel {
			var delErr error
			if i < len(batchErrs) {
				delErr = batchErrs[i]
			}
			if delErr != nil {
				if errors.Is(delErr, fs.ErrNotExist) {
					recordStale(v.Path, "missing", "missing since preview")
					continue
				}
				recordFail(v.Path, delErr)
				continue
			}
			sum.Deleted++
			sum.FreedBytes += v.Size
			sum.ActedItems = append(sum.ActedItems, ActionItem{Action: "deleted", Path: v.Path, Size: v.Size})
			fmt.Printf("Deleted: %s\n", v.Path)
		}
		pendingDel = pendingDel[:0]
	}

groups:
	for gi, g := range plan.Groups {
		if rs.stopped() {
			sum.Stopped = true
			break groups
		}
		if len(g.Victims) == 0 {
			continue
		}
		fmt.Printf("\nGroup %d of %d: keeping %s\n", gi+1, len(plan.Groups), g.Keeper.Path)

		liveKeeper, kStatus, kErr := checkSnapshot(g.Keeper)
		switch kStatus {
		case snapshotMissing:
			for _, v := range g.Victims {
				recordStale(v.Path, "keeper_missing", "kept file missing since preview")
			}
			continue groups
		case snapshotChanged:
			for _, v := range g.Victims {
				recordStale(v.Path, "keeper_changed", "kept file changed since preview")
			}
			continue groups
		case snapshotError:
			for _, v := range g.Victims {
				recordFail(v.Path, fmt.Errorf("cannot verify kept file %s: %w", g.Keeper.Path, kErr))
			}
			if options.StopOnError {
				break groups
			}
			continue groups
		}

		for vi, v := range g.Victims {
			if rs.stopped() {
				sum.Stopped = true
				break groups
			}

			normVictim := strings.ToLower(filepath.Clean(v.Path))
			if seenVictimPath[normVictim] {
				sum.Skipped++
				continue
			}
			seenVictimPath[normVictim] = true

			if keeperPaths[normVictim] || sameObject(g.Keeper.Path, v.Path) {
				sum.Skipped++
				sum.SkippedItems = append(sum.SkippedItems, PlanSkipItem{Path: v.Path, Reason: "same_file"})
				fmt.Printf("Skipped (same file as kept copy): %s\n", v.Path)
				continue
			}

			liveVictim, vStatus, vErr := checkSnapshot(v)
			switch vStatus {
			case snapshotMissing:
				recordStale(v.Path, "missing", "missing since preview")
				continue
			case snapshotChanged:
				recordStale(v.Path, "changed", "changed since preview")
				continue
			case snapshotError:
				recordFail(v.Path, vErr)
				if options.StopOnError {
					break groups
				}
				continue
			}

			if liveKeeper.identified && liveVictim.identified &&
				liveKeeper.VolSerial == liveVictim.VolSerial && liveKeeper.FileIndex == liveVictim.FileIndex {
				sum.Skipped++
				sum.SkippedItems = append(sum.SkippedItems, PlanSkipItem{Path: v.Path, Reason: "same_file"})
				fmt.Printf("Skipped (same file as kept copy): %s\n", v.Path)
				continue
			}
			if liveVictim.identified {
				k := objectKey{liveVictim.VolSerial, liveVictim.FileIndex}
				if seenVictimObj[k] {
					sum.Skipped++
					continue
				}
				seenVictimObj[k] = true
			}

			same, cerr := sameContent(g.Keeper.Path, v.Path, rs.stopped)
			if errors.Is(cerr, ErrStopped) {
				sum.Stopped = true
				break groups
			}
			if cerr != nil {
				if errors.Is(cerr, fs.ErrNotExist) {
					if _, lerr := os.Lstat(v.Path); errors.Is(lerr, fs.ErrNotExist) {
						recordStale(v.Path, "missing", "missing since preview")
						continue
					}
					if _, kerr := os.Lstat(g.Keeper.Path); errors.Is(kerr, fs.ErrNotExist) {
						for _, rem := range g.Victims[vi:] {
							recordStale(rem.Path, "keeper_missing", "kept file missing since preview")
						}
						continue groups
					}
				}
				recordFail(v.Path, cerr)
				if options.StopOnError {
					break groups
				}
				continue
			}
			if !same {
				recordStale(v.Path, "changed", "changed since preview")
				continue
			}

			switch options.Action {
			case DeleteAction, ArchiveDeleteAction:
				if options.Action == DeleteAction && options.DeleteBatchFunc != nil && !options.StopOnError {
					pendingDel = append(pendingDel, DuplicateFileInfo{Path: v.Path, Size: v.Size})
					if len(pendingDel) >= 256 {
						flushPendingDel()
					}
					continue
				}
				var delErr error
				if options.DeleteFunc != nil {
					delErr = options.DeleteFunc(v.Path, v.Size)
				} else {
					delErr = os.Remove(v.Path)
				}
				if delErr != nil {
					if errors.Is(delErr, fs.ErrNotExist) {
						recordStale(v.Path, "missing", "missing since preview")
						continue
					}
					recordFail(v.Path, delErr)
					if options.Action == ArchiveDeleteAction || options.StopOnError {
						if options.Action == ArchiveDeleteAction {
							for _, rem := range g.Victims[vi+1:] {
								sum.RemainingPaths = append(sum.RemainingPaths, rem.Path)
							}
							for _, remG := range plan.Groups[gi+1:] {
								for _, rem := range remG.Victims {
									sum.RemainingPaths = append(sum.RemainingPaths, rem.Path)
								}
							}
						}
						break groups
					}
					continue
				}
				sum.Deleted++
				sum.FreedBytes += v.Size
				sum.ActedItems = append(sum.ActedItems, ActionItem{Action: "deleted", Path: v.Path, Size: v.Size})
				fmt.Printf("Deleted: %s\n", v.Path)

			case MoveAction:
				mres, err := rs.moveToTargetEx(v.Path, v.Size)
				if err != nil {
					if errors.Is(err, context.Canceled) || errors.Is(err, ErrStopped) {
						sum.Stopped = true
						break groups
					}
					if errors.Is(err, fs.ErrNotExist) {
						if _, lerr := os.Lstat(v.Path); errors.Is(lerr, fs.ErrNotExist) {
							recordStale(v.Path, "missing", "missing since preview")
							continue
						}
					}
					recordFail(v.Path, err)
					if errors.Is(err, ErrConflict) {
						sum.ConflictFailed = true
						break groups
					}
					if options.StopOnError {
						break groups
					}
					continue
				}
				if mres.skipped {
					sum.Skipped++
					switch mres.skipReason {
					case "kept":
						sum.Kept++
					case "skipped-older":
						sum.SkippedOlder++
					case "skipped-tie":
						sum.SkippedTie++
					}
					sum.SkippedItems = append(sum.SkippedItems, PlanSkipItem{
						Path:        v.Path,
						Destination: mres.origDst,
						Reason:      mres.skipReason,
						Policy:      mres.policy,
					})
					fmt.Printf("Skipped (%s): %s\n", mres.skipReason, v.Path)
					continue
				}
				sum.Moved++
				if mres.replaced {
					sum.Replaced++
				}
				if mres.renamed {
					sum.Renamed++
				}
				sum.FreedBytes += v.Size
				sum.ActedItems = append(sum.ActedItems, ActionItem{
					Action:              "moved",
					Path:                v.Path,
					Destination:         mres.dst,
					OriginalDestination: mres.origDst,
					Policy:              mres.policy,
					Size:                v.Size,
				})
				fmt.Printf("Moved: %s -> %s\n", v.Path, mres.dst)
			}
		}
	}
	flushPendingDel()

	if options.PruneEmptyDirs && !sum.Stopped && len(sum.ActedItems) > 0 {
		stopDirs := append([]string(nil), result.RootPaths...)
		stopDirs = append(stopDirs, options.PreferDirs...)
		stopDirs = append(stopDirs, plan.PreferDirs...)
		sum.RemovedEmptyDirs = pruneEmptyDirsAfterAction(sum.ActedItems, result.RootPaths, stopDirs)
	}

	result.Actions = sum
	result.ProcessingTime = time.Since(startTime)

	fmt.Printf("\nDuplicates: %d deleted, %d moved, %d skipped (%d changed/missing since preview), %d failed (of %d).\n",
		sum.Deleted, sum.Moved, sum.Skipped, sum.StaleSkipped, sum.Failed, totalVictims)

	if sum.Stopped {
		return result, fmt.Errorf("%w: %d deleted and %d moved before the stop; the rest were not touched",
			ErrStopped, sum.Deleted, sum.Moved)
	}
	if sum.Failed > 0 {
		return result, fmt.Errorf("%d of %d duplicate(s) could not be %s: %w",
			sum.Failed, totalVictims, pastTense(options.Action), firstFailErr)
	}
	return result, nil
}

// DryRunApplyPreviewPlan validates a saved duplicate preview plan against
// disk without deleting, moving, or creating any files or target directories.
func DryRunApplyPreviewPlan(planPath string, options DuplicateOptions) (*DuplicateResult, error) {
	startTime := time.Now()
	result := &DuplicateResult{
		MinFileSize: MIN_DUPLICATE_FILE_SIZE,
		Groups:      make(map[string][]DuplicateFileInfo),
	}
	if err := options.Validate(); err != nil {
		return result, err
	}
	if options.Action != DeleteAction && options.Action != MoveAction && options.Action != ArchiveDeleteAction {
		return result, &UsageError{Msg: "check-duplicates: 'apply' requires 'del', 'move <folder>', or 'archive-del'"}
	}
	plan, err := LoadPreviewPlan(planPath)
	if err != nil {
		return result, err
	}

	result.RootPath = plan.RootPath
	if len(plan.RootPaths) > 0 {
		result.RootPaths = append([]string(nil), plan.RootPaths...)
	} else if plan.RootPath != "" {
		result.RootPaths = []string{plan.RootPath}
	}
	result.TotalFiles = plan.TotalFiles
	result.Unreadable = plan.Unreadable
	result.DuplicateGroups = len(plan.Groups)
	result.OrderedGroups = make([][]DuplicateFileInfo, 0, len(plan.Groups))
	totalVictims := 0
	for _, g := range plan.Groups {
		totalVictims += len(g.Victims)
		result.DuplicateSize += g.Size * int64(len(g.Victims))
		row := make([]DuplicateFileInfo, 0, 1+len(g.Victims))
		row = append(row, DuplicateFileInfo{Path: g.Keeper.Path, Size: g.Keeper.Size, FullHash: g.Keeper.FullHash, IsOriginal: true})
		for _, v := range g.Victims {
			row = append(row, DuplicateFileInfo{Path: v.Path, Size: v.Size, FullHash: v.FullHash})
		}
		result.OrderedGroups = append(result.OrderedGroups, row)
	}
	result.DuplicateFiles = totalVictims

	var sum ActionSummary
	for _, g := range plan.Groups {
		if len(g.Victims) == 0 {
			continue
		}
		_, kStatus, kErr := checkSnapshot(g.Keeper)
		switch kStatus {
		case snapshotMissing:
			for _, v := range g.Victims {
				sum.Skipped++
				sum.StaleSkipped++
				sum.SkippedItems = append(sum.SkippedItems, PlanSkipItem{Path: v.Path, Reason: "keeper_missing"})
			}
			continue
		case snapshotChanged:
			for _, v := range g.Victims {
				sum.Skipped++
				sum.StaleSkipped++
				sum.SkippedItems = append(sum.SkippedItems, PlanSkipItem{Path: v.Path, Reason: "keeper_changed"})
			}
			continue
		case snapshotError:
			for _, v := range g.Victims {
				sum.Failed++
				sum.FailedItems = append(sum.FailedItems, PlanErrorItem{Path: v.Path, Message: fmt.Errorf("cannot verify kept file %s: %w", g.Keeper.Path, kErr).Error()})
			}
			continue
		}
		for _, v := range g.Victims {
			_, vStatus, vErr := checkSnapshot(v)
			switch vStatus {
			case snapshotMissing:
				sum.Skipped++
				sum.StaleSkipped++
				sum.SkippedItems = append(sum.SkippedItems, PlanSkipItem{Path: v.Path, Reason: "missing"})
			case snapshotChanged:
				sum.Skipped++
				sum.StaleSkipped++
				sum.SkippedItems = append(sum.SkippedItems, PlanSkipItem{Path: v.Path, Reason: "changed"})
			case snapshotError:
				sum.Failed++
				sum.FailedItems = append(sum.FailedItems, PlanErrorItem{Path: v.Path, Message: vErr.Error()})
			default:
				sum.FreedBytes += v.Size
			}
		}
	}
	if options.PruneEmptyDirs && !sum.Stopped && len(sum.ActedItems) > 0 {
		stopDirs := append([]string(nil), result.RootPaths...)
		stopDirs = append(stopDirs, options.PreferDirs...)
		stopDirs = append(stopDirs, plan.PreferDirs...)
		sum.RemovedEmptyDirs = pruneEmptyDirsAfterAction(sum.ActedItems, result.RootPaths, stopDirs)
	}

	result.Actions = sum
	result.ProcessingTime = time.Since(startTime)
	return result, nil
}
