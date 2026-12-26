package main

// Applying the sync plan (FILEDO-0909, FILEDO-0910): every row is checked
// against its snapshots before the first write, and any problem refuses the
// whole plan. The accepted copy and delete rows then run as one atomic run with
// one undo record: a failure or a stop restores the earlier steps. A replaced
// or deleted file goes to the Recycle Bin and there is no permanent path.

import (
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"time"
)

// syncDeletion is one accepted delete row.
type syncDeletion struct {
	Snapshot   PlanFileSnapshot
	Size       int64
	Mtime      time.Time
	Mode       uint32
	VolumeRoot string
}

func refuseSyncPlan(reason, format string, args ...interface{}) error {
	return &jsonRefusalError{code: 10, reason: reason, err: fmt.Errorf(format, args...)}
}

// syncApplyItems turns the plan's rows into copy items and deletions, or
// refuses the plan. It writes nothing.
func syncApplyItems(plan *OperationPlan) ([]OperationPlanItem, []syncDeletion, error) {
	var copies []OperationPlanItem
	var deletes []syncDeletion
	used := map[string]int{}
	written := map[string]bool{}
	var protection wipeProtection // read once for all of them
	for _, row := range plan.Items {
		action := strings.ToLower(strings.TrimSpace(row.Action))
		switch action {
		case syncCopyLeft, syncCopyRight, syncDeleteLeft, syncDeleteRight, syncEqual, syncUnresolved:
		default:
			return nil, nil, refuseSyncPlan(reasonBadArgument, "apply: row %q has unknown action %q; nothing was written", row.RelPath, row.Action)
		}
		copying := action == syncCopyLeft || action == syncCopyRight
		deleting := action == syncDeleteLeft || action == syncDeleteRight
		// An unproven row has no trustworthy snapshots: it is never touched.
		if row.Result == syncUnreadable || row.Result == syncCollision {
			if copying || deleting {
				return nil, nil, refuseSyncPlan(reasonBadArgument, "apply: row %q is %s and cannot be copied or deleted; nothing was written", row.RelPath, row.Result)
			}
			continue
		}
		if row.Destination == nil {
			return nil, nil, refuseSyncPlan(reasonBadArgument, "apply: row %q has no right side; nothing was written", row.RelPath)
		}
		for _, snap := range []PlanFileSnapshot{row.Source, *row.Destination} {
			stale, err := verifyPlanSnapshot(snap)
			if err != nil {
				return nil, nil, preRunError(fmt.Errorf("apply: cannot verify %q, nothing was written: %w", snap.Path, err))
			}
			if stale != "" {
				runItem("skipped", snap.Path, stale)
				return nil, nil, refuseSyncPlan(reasonSourceChanged, "apply: the sync plan is stale (%s: %s); nothing was written, build the plan again", stale, snap.Path)
			}
		}
		if deleting {
			target := row.Source
			if action == syncDeleteRight {
				target = *row.Destination
			}
			if !target.Exists || target.IsDir {
				return nil, nil, refuseSyncPlan(reasonBadArgument, "apply: row %q cannot be %s: there is no file on that side; nothing was written", row.RelPath, action)
			}
			if err := protection.checkUndoProtectedPath(target.Path); err != nil {
				return nil, nil, err
			}
			info, err := os.Lstat(target.Path)
			if err != nil {
				return nil, nil, preRunError(fmt.Errorf("apply: cannot read %q, nothing was written: %w", target.Path, err))
			}
			if isInspectReparseLink(target.Path, info) {
				return nil, nil, &jsonRefusalError{code: 12, reason: reasonProtectedTarget, err: fmt.Errorf("refusing reparse point %q", target.Path)}
			}
			key := strings.ToLower(filepath.Clean(target.Path))
			used[key]++
			written[key] = true
			volRoot, _ := volumeRootForUndoPath(target.Path)
			deletes = append(deletes, syncDeletion{Snapshot: target, Size: info.Size(), Mtime: info.ModTime(), Mode: uint32(info.Mode().Perm()), VolumeRoot: volRoot})
			continue
		}
		if !copying {
			continue
		}
		from, to := row.Source, *row.Destination
		if action == syncCopyLeft {
			from, to = to, from
		}
		if !from.Exists || from.IsDir || to.IsDir {
			return nil, nil, refuseSyncPlan(reasonBadArgument, "apply: row %q cannot be %s: there is no file to copy from that side; nothing was written", row.RelPath, action)
		}
		fromKey, toKey := strings.ToLower(filepath.Clean(from.Path)), strings.ToLower(filepath.Clean(to.Path))
		used[fromKey]++
		used[toKey]++
		written[toKey] = true
		copies = append(copies, OperationPlanItem{
			Action:      action,
			Source:      from,
			Destination: &to,
			Replace:     to.Exists,
			RelPath:     row.RelPath,
		})
	}
	for path := range written {
		if used[path] > 1 {
			return nil, nil, refuseSyncPlan(reasonBadArgument, "apply: two rows of the sync plan use %q; nothing was written", path)
		}
	}
	return copies, deletes, nil
}

func applySyncPlan(plan *OperationPlan, planPath string, yesFlag, permanentFlag, dryRun bool) error {
	if permanentFlag {
		return refuseSyncPlan(reasonBadArgument, "apply: --permanent and --no-undo are not available for a sync plan; replaced and deleted files always go to the Recycle Bin")
	}
	copies, deletes, err := syncApplyItems(plan)
	if err != nil {
		return err
	}
	var bytes int64
	replacedByVol := map[string]int64{}
	for _, it := range copies {
		bytes += it.Source.Size
		if it.Replace {
			vol, _ := volumeRootForUndoPath(it.Destination.Path)
			replacedByVol[vol] += it.Destination.Size
		}
	}
	for _, d := range deletes {
		bytes += d.Size
		replacedByVol[d.VolumeRoot] += d.Size
	}
	// The directions may have been edited since the summary was written.
	if gerr := refuseGuardrailPreflight("apply", int64(len(copies)+len(deletes)), bytes, activeGuardrails()); gerr != nil {
		return gerr
	}
	if !dryRun && len(replacedByVol) > 0 {
		ok, reason, perr := checkRecyclePreflight(replacedByVol)
		if perr != nil {
			return perr
		}
		if !ok {
			return refuseSyncPlan(reasonCannotUndo, "apply: %s; nothing was written", reason)
		}
	}
	run := *plan
	run.Items = copies
	// A sync is all or nothing, with or without --atomic.
	atomic := activeAtomic()
	atomic.Atomic = true
	defer setActiveAtomic(setActiveAtomic(atomic))
	err = applyCopyPlanWithDeletes(&run, deletes, planPath, yesFlag, false, dryRun)
	runData("operation", syncPlanOperation)
	return err
}
