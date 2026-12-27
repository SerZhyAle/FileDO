//go:build windows

package main

import (
	"errors"
	"fmt"
	"os"
	"strconv"
	"strings"
	"time"

	"filedo/fsx"
	"filedo/prune"
)

// `filedo prune` applies a retention policy to one folder (FILEDO-1237). The
// decision is made by the prune package; this file only parses the line, shows
// the plan and removes the candidates. Without --apply nothing is removed.

const pruneInlineLimit = 200

type pruneOpts struct {
	target    string
	policy    prune.Policy
	apply     bool
	permanent bool
	yes       bool
}

func parsePruneArgs(args []string) (*pruneOpts, error) {
	o := &pruneOpts{}
	var pos []string
	endOpts := false
	for i := 0; i < len(args); i++ {
		tok := args[i]
		if !endOpts && tok == "--" {
			endOpts = true
			continue
		}
		if !endOpts {
			low := strings.ToLower(tok)
			if low == "nohist" || low == "no_history" {
				continue
			}
			key, inline, hasEq := splitFlagToken(tok)
			var flag *bool
			switch key {
			case "--apply":
				flag = &o.apply
			case "--permanent":
				flag = &o.permanent
			case "--yes", "-y", "--force":
				flag = &o.yes
			case "--units":
				flag = &o.policy.Units
			case "--dated-only":
				flag = &o.policy.DatedOnly
			}
			if flag != nil {
				if hasEq {
					return o, exitClassf(10, "%s does not take a value", key)
				}
				*flag = true
				continue
			}
			switch key {
			case "--older", "--older-than", "--keep-newest", "--keep", "--max-files", "--max-size", "--sort", "--exclude", "--pin", "--depth":
				v, err := consumeFlagValue(args, &i, key, inline, hasEq)
				if err != nil {
					return o, err
				}
				if err := o.setValue(key, v); err != nil {
					return o, err
				}
				continue
			}
			if strings.HasPrefix(tok, "-") && len(tok) > 1 {
				return o, exitClassf(10, "unknown option %q for prune", tok)
			}
		}
		pos = append(pos, tok)
	}
	if len(pos) != 1 {
		return o, exitClassf(10, "prune takes one folder: filedo prune <folder> [--older <dur>] [--keep-newest <N>] [--max-files <N>] [--max-size <size>] [--sort <name|mtime>] [--apply]")
	}
	o.target = pos[0]
	if err := o.policy.Validate(); err != nil {
		return o, exitClassf(10, "%v", err)
	}
	return o, nil
}

func (o *pruneOpts) setValue(key, v string) error {
	p := &o.policy
	switch key {
	case "--older", "--older-than":
		d, err := parseAgeDuration(strings.TrimSpace(v))
		if err != nil || d <= 0 {
			return exitClassf(10, "%s expects a positive age such as 30m, 24h or 7d, not %q", key, v)
		}
		p.OlderThan, p.HasOlderThan = d, true
	case "--keep-newest", "--keep":
		n, err := strconv.Atoi(strings.TrimSpace(v))
		if err != nil || n < 0 {
			return exitClassf(10, "%s expects a non-negative integer, not %q", key, v)
		}
		p.KeepNewest, p.HasKeepNewest = n, true
	case "--max-files":
		n, err := strconv.Atoi(strings.TrimSpace(v))
		if err != nil || n < 0 {
			return exitClassf(10, "%s expects a non-negative integer, not %q", key, v)
		}
		p.MaxFiles, p.HasMaxFiles = n, true
	case "--max-size":
		n, err := parseByteSize(v)
		if err != nil {
			return err
		}
		if n <= 0 {
			return exitClassf(10, "%s expects a size above zero, not %q", key, v)
		}
		p.MaxSizeBytes, p.HasMaxSize = n, true
	case "--sort":
		mode := strings.ToLower(strings.TrimSpace(v))
		if mode != prune.SortMTime && mode != prune.SortName {
			return exitClassf(10, "%s expects name or mtime, not %q", key, v)
		}
		p.Sort = mode
	case "--exclude":
		p.ExcludePatterns = append(p.ExcludePatterns, v)
	case "--pin":
		p.PinNames = append(p.PinNames, v)
	case "--depth":
		n, err := strconv.Atoi(strings.TrimSpace(v))
		if err != nil || n < 1 {
			return exitClassf(10, "%s expects a positive integer (>= 1), not %q", key, v)
		}
		p.MaxDepth = n
	}
	return nil
}

func handlePruneCommand(args []string, hl *HistoryLogger) error {
	const verb = "prune"
	full := append([]string{verb}, args...)
	o, err := parsePruneArgs(args)
	if err != nil {
		usageFailure(verb, full, "%v", err)
		return err
	}
	hl.SetCommand(verb, o.target, verb)
	beginRun(runActs, verb, o.target, full)
	if perr := refusePlanOutUnsupported(verb); perr != nil {
		return perr
	}
	restoreModes, rmErr := applyPendingRunModes(verb)
	if rmErr != nil {
		return rmErr
	}
	defer restoreModes()
	if !o.permanent && envNoRecycle() {
		o.permanent = true
	}
	return runPrune(o)
}

// checkPruneTarget runs both guardrails. No flag bypasses either of them.
func checkPruneTarget(target string) (string, error) {
	if err := prune.CheckSafeTarget(target); err != nil {
		var refused *prune.ProtectedTargetError
		if errors.As(err, &refused) {
			return "", protectedTargetError(target, refused.Reason)
		}
		return "", err
	}
	abs, err := fsx.Abs(target)
	if err != nil {
		return "", preRunError(fmt.Errorf("cannot resolve %q: %w", target, err))
	}
	if err := checkUndoProtectedPath(abs); err != nil {
		return "", err
	}
	info, err := os.Stat(abs)
	if err != nil {
		return "", preRunError(fmt.Errorf("cannot read %q: %w", target, err))
	}
	if !info.IsDir() {
		return "", exitClassf(10, "prune: %q is not a folder", target)
	}
	return abs, nil
}

func pruneRows(items []prune.Item) []map[string]interface{} {
	if len(items) > pruneInlineLimit {
		items = items[:pruneInlineLimit]
	}
	rows := make([]map[string]interface{}, 0, len(items))
	for _, it := range items {
		rows = append(rows, map[string]interface{}{
			"path":          it.Path,
			"relativePath":  it.RelativePath,
			"isDir":         it.IsDir,
			"sizeBytes":     it.SizeBytes,
			"fileCount":     it.FileCount,
			"effectiveTime": it.EffectiveTime.Format(time.RFC3339),
			"reason":        it.Reason,
		})
	}
	return rows
}

// pruneOutside lists what no rule was applied to: the projects below the target
// and what could not be read.
func pruneOutside(plan *prune.Plan) (projects, unreadable []map[string]interface{}) {
	projects, unreadable = []map[string]interface{}{}, []map[string]interface{}{}
	for _, s := range plan.Skipped {
		if s.Reason == prune.ReasonProject {
			projects = append(projects, map[string]interface{}{"path": s.Path, "marker": s.Detail})
		}
	}
	for _, it := range plan.Kept {
		if it.Project != "" {
			projects = append(projects, map[string]interface{}{"path": it.Path, "marker": it.Project})
		}
	}
	for _, u := range plan.Unreadable {
		unreadable = append(unreadable, map[string]interface{}{"path": u.Path, "error": u.Err})
	}
	return projects, unreadable
}

func printPruneOutside(plan *prune.Plan) {
	projects, unreadable := pruneOutside(plan)
	print := func(rows []map[string]interface{}, form, detail string) {
		for i, r := range rows {
			if i == pruneInlineLimit {
				fmt.Printf(".. %d more\n", len(rows)-i)
				return
			}
			fmt.Printf(form, r["path"], r[detail])
		}
	}
	print(projects, "project, left alone: %s (%s)\n", "marker")
	print(unreadable, "could not be read: %s (%s)\n", "error")
}

func printPruneItems(label string, items []prune.Item) {
	for i, it := range items {
		if i == pruneInlineLimit {
			fmt.Printf("%s .. %d more\n", label, len(items)-i)
			return
		}
		fmt.Printf("%s %s (%s) - %s\n", label, it.RelativePath, formatBytesInt64(it.SizeBytes), it.Reason)
	}
}

func runPrune(o *pruneOpts) error {
	root, err := checkPruneTarget(o.target)
	if err != nil {
		return err
	}
	plan, err := prune.BuildPlan(root, o.policy, prune.PlanOptions{Now: time.Now(), LockChecker: prune.ProbeItemLock})
	if err != nil {
		return preRunError(fmt.Errorf("cannot plan %q: %w", o.target, err))
	}

	dryRun := !o.apply || isDryRun()
	canUndo, undoReason := false, ""
	if !o.permanent {
		vol, verr := volumeRootForUndoPath(root)
		if verr != nil {
			vol = ""
		}
		canUndo, undoReason, err = checkRecyclePreflight(map[string]int64{vol: plan.ReclaimBytes})
		if err != nil {
			return preRunError(fmt.Errorf("cannot check the Recycle Bin: %w", err))
		}
	}
	storage := "recycle-bin"
	if o.permanent {
		storage = "none"
	}

	skipped := append([]prune.Item{}, plan.SkippedLocked...)
	answer := func(removed, removedBytes, failed int64) {
		runNumber("scannedItems", int64(plan.ScannedItems))
		runNumber("candidateCount", int64(len(plan.Candidates)))
		runNumber("keptCount", int64(len(plan.Kept)))
		runNumber("removedCount", removed)
		runNumber("skippedLocked", int64(len(skipped)))
		runNumber("skippedLinks", int64(plan.SkippedLinks))
		runNumber("reclaimBytes", plan.ReclaimBytes)
		runNumber("removedBytes", removedBytes)
		runNumber("keptBytes", plan.KeptBytes)
		runNumber("failedCount", failed)
		runData("root", root)
		runData("dryRun", dryRun)
		runData("units", o.policy.Units)
		runData("sort", o.policy.EffectiveSort())
		runData("undoStorage", storage)
		runData("budgetWarning", plan.BudgetWarning)
		runData("candidates", pruneRows(plan.Candidates))
		runData("kept", pruneRows(plan.Kept))
		runData("skippedLocked", pruneRows(skipped))
		runData("candidatesTotal", len(plan.Candidates))
		runData("keptTotal", len(plan.Kept))
		projects, unreadable := pruneOutside(plan)
		runNumber("keptProjects", int64(len(projects)))
		runNumber("unreadableEntries", int64(len(unreadable)))
		runData("projects", projects[:min(len(projects), pruneInlineLimit)])
		runData("unreadable", unreadable[:min(len(unreadable), pruneInlineLimit)])
		runData("truncated", max(len(plan.Candidates), len(plan.Kept), len(projects), len(unreadable)) > pruneInlineLimit)
	}
	finish := func(summary string) {
		runData("summary", summary)
		runSummary(summary)
		fmt.Println(summary)
	}

	if dryRun {
		printPruneItems("remove", plan.Candidates)
		printPruneItems("keep  ", plan.Kept)
		printPruneOutside(plan)
		answer(0, 0, 0)
		runData("undoable", canUndo)
		runData("undoFeasible", canUndo)
		summary := fmt.Sprintf("Preview (prune): %d item(s) to remove (%s), %d kept (%s), %d locked, undo storage %s; nothing deleted.",
			len(plan.Candidates), formatBytesInt64(plan.ReclaimBytes), len(plan.Kept), formatBytesInt64(plan.KeptBytes), len(skipped), storage)
		if !o.permanent && !canUndo {
			summary += " " + undoReason
		}
		finish(summary)
		return nil
	}

	printPruneOutside(plan)
	if len(plan.Candidates) == 0 {
		printPruneItems("locked", skipped)
		answer(0, 0, 0)
		runData("undoable", false)
		finish(fmt.Sprintf("prune: nothing to remove, %d item(s) kept, %d locked", len(plan.Kept), len(skipped)))
		return nil
	}
	if !o.permanent && !canUndo {
		return &jsonRefusalError{
			code:        10,
			reason:      reasonCannotUndo,
			allowOption: "--permanent",
			err:         fmt.Errorf("%s; pass --permanent to delete permanently without undo", undoReason),
		}
	}
	var protection wipeProtection // read once for all of them
	for _, it := range plan.Candidates {
		if err := protection.checkUndoProtectedPath(it.Path); err != nil {
			return err
		}
	}
	question := fmt.Sprintf("Prune %s: %d item(s) (%s)", root, len(plan.Candidates), formatBytesInt64(plan.ReclaimBytes))
	if o.permanent {
		question += " -> PERMANENT DELETE (cannot be undone)"
	} else {
		question += " -> Windows Recycle Bin (undoable)"
	}
	if err := confirmUndoableOp("pruning", question, o.yes); err != nil {
		return err
	}

	var res pruneResult
	if o.permanent {
		res = prunePermanently(plan.Candidates)
	} else {
		res, err = pruneToRecycleBin(o.target, plan)
		if err != nil {
			return err
		}
	}
	skipped = append(skipped, res.locked...)
	printPruneItems("locked", skipped)
	answer(res.files, res.bytes, res.failed)
	runData("undoable", !o.permanent && res.files > 0)
	if res.files > 0 {
		if o.permanent {
			runUndo(false, "none", 0)
		} else {
			runNumber("runId", res.runID)
			runData("runId", res.runID)
			runUndo(true, "recycle-bin", res.runID)
		}
	}
	summary := fmt.Sprintf("prune: removed %d item(s) (%s), %d locked and skipped", res.files, formatBytesInt64(res.bytes), len(skipped))
	switch {
	case res.files > 0 && o.permanent:
		summary += " (permanent, cannot be undone)"
	case res.files > 0:
		summary += fmt.Sprintf(" (run %d, undo with: filedo undo %d)", res.runID, res.runID)
	}
	finish(summary)
	return res.err
}

// pruneResult counts items (a folder unit is one item).
type pruneResult struct {
	files, bytes, failed int64
	runID                int64
	locked               []prune.Item
	err                  error
}

func (r *pruneResult) removed(it prune.Item) {
	r.files++
	r.bytes += it.SizeBytes
	recordReceiptDeleted("deleted", it.Path, it.SizeBytes)
}

func (r *pruneResult) skip(it prune.Item, detail string) {
	it.Reason = prune.ReasonLocked + ": " + detail
	r.locked = append(r.locked, it)
}

// failOrSkip tells a lock met at delete time from a real failure.
func (r *pruneResult) failOrSkip(it prune.Item, err error) {
	if isLockError(err) {
		r.skip(it, err.Error())
		return
	}
	if locked, detail := prune.ProbeItemLock(it); locked {
		r.skip(it, detail)
		return
	}
	r.failed++
	runItem("failed", it.Path, err.Error())
	if r.err == nil {
		r.err = err
	}
}

func prunePermanently(items []prune.Item) (res pruneResult) {
	for _, it := range items {
		if runStopRequested() {
			res.err = errRunStopped
			break
		}
		if locked, detail := prune.ProbeItemLock(it); locked {
			res.skip(it, detail)
			continue
		}
		var err error
		if it.IsDir {
			err = parallelRemoveAll(it.Path, 1, runStopRequested)
		} else {
			err = clearReadOnlyAndRemove(it.Path)
		}
		switch {
		case err != nil:
			res.failOrSkip(it, err)
		case runStopRequested() && it.IsDir:
			res.err = errRunStopped
		default:
			res.removed(it)
		}
	}
	return res
}

// pruneToRecycleBin moves the candidates in waves; each intent is on disk
// before its item moves, so a run cut off midway can still be undone.
func pruneToRecycleBin(target string, plan *prune.Plan) (res pruneResult, err error) {
	j, err := openUndoJournal(undoRunHeader{
		Operation:    "prune",
		Summary:      target,
		Undoable:     true,
		Storage:      "recycle-bin",
		PlannedFiles: int64(len(plan.Candidates)),
		PlannedBytes: plan.ReclaimBytes,
	})
	if err != nil {
		return res, fmt.Errorf("cannot open undo journal: %w", err)
	}
	res.runID = j.runID

	seq := 0
	stopped := false
	items := plan.Candidates
	for start := 0; start < len(items) && res.err == nil; start += recycleBatchWaveSize {
		if runStopRequested() {
			stopped = true
			break
		}
		end := min(start+recycleBatchWaveSize, len(items))
		var wave []prune.Item
		var intents []undoJournalLine
		var paths []string
		for _, it := range items[start:end] {
			if locked, detail := prune.ProbeItemLock(it); locked {
				res.skip(it, detail)
				continue
			}
			info, serr := os.Lstat(it.Path)
			if serr != nil {
				res.failOrSkip(it, serr)
				continue
			}
			volume, verr := volumeRootForUndoPath(it.Path)
			if verr != nil {
				res.failOrSkip(it, verr)
				continue
			}
			op := undoOpDelete
			if it.IsDir {
				op = undoOpDeleteDir
			}
			seq++
			wave = append(wave, it)
			paths = append(paths, it.Path)
			intents = append(intents, undoJournalLine{
				Seq:        seq,
				Op:         op,
				Phase:      undoPhaseIntent,
				Src:        it.Path,
				IsDir:      it.IsDir,
				Size:       it.SizeBytes,
				Mtime:      formatUndoTime(info.ModTime()),
				Mode:       uint32(info.Mode()),
				FileCount:  int64(it.FileCount),
				VolumeRoot: volume,
			})
		}
		if len(wave) == 0 {
			continue
		}
		if werr := j.recordEntries(intents); werr != nil {
			res.err = fmt.Errorf("cannot write undo journal: %w", werr)
			break
		}
		recs := make([]recycleRecord, len(wave))
		errs := make([]error, len(wave))
		if br, ok := undoRecycle.(batchRecycleBackend); ok && len(wave) > 1 {
			recs, errs = recycleBatchWithLockRetry(nil, br, paths)
		} else {
			for i, p := range paths {
				recs[i], errs[i] = recycleWithLockRetry(nil, p)
			}
		}
		completions := make([]undoJournalLine, 0, len(wave))
		for i, it := range wave {
			line := undoJournalLine{Seq: intents[i].Seq, Op: intents[i].Op, Phase: undoPhaseAborted}
			switch {
			case errs[i] != nil:
				res.failOrSkip(it, errs[i])
			case recs[i].DataPath != "":
				line.Phase = undoPhaseDone
				line.VolumeRoot = recs[i].VolumeRoot
				line.RecycleInfo = recs[i].InfoPath
				line.RecycleData = recs[i].DataPath
				res.removed(it)
			}
			completions = append(completions, line)
		}
		if werr := j.recordCompletions(completions); werr != nil && res.err == nil {
			res.err = fmt.Errorf("cannot write undo journal: %w", werr)
		}
	}
	if stopped {
		res.err = errRunStopped
	}

	status := "completed"
	switch {
	case stopped:
		status = "stopped"
	case res.err != nil && res.files == 0:
		status = "failed"
	case res.err != nil:
		status = "partial"
	}
	if cerr := j.closeFinish(status, res.files, res.bytes, res.bytes); cerr != nil && res.err == nil {
		res.err = fmt.Errorf("cannot write undo journal: %w", cerr)
	}
	return res, nil
}
