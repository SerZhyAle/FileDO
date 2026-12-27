package main

import (
	"errors"
	"fmt"
	"strconv"
	"strings"

	"filedo/fileduplicates"
	"filedo/helpers"
)

// handleCheckDuplicatesCommand handles `cd from list <file> [options]` and
// `cd from plan <file> [options]`.
//
// Every way this can fail returns an error - a missing list/plan, a list with
// no valid group, a refused or failed removal, a usage mistake - and never
// just prints one, so the caller's reportRunError turns it into the matching
// exit code and a `result` event (DUP-11). The words are compared
// case-insensitively here and again in helpers, so `cd FROM LIST` is the same
// command.
func handleCheckDuplicatesCommand(args []string) error {
	if len(args) < 4 {
		return &fileduplicates.UsageError{Msg: "not enough arguments for the command. Usage: cd from list <file_path> [options]"}
	}

	cmd := strings.ToLower(args[0])
	if cmd != "cd" && cmd != "check-duplicates" && cmd != "duplicate" {
		return &fileduplicates.UsageError{Msg: fmt.Sprintf("unknown command: %s", args[0])}
	}

	if !strings.EqualFold(args[1], "from") {
		return &fileduplicates.UsageError{Msg: "invalid command format. Usage: cd from list <file_path> [options]"}
	}

	if fileduplicates.ParseArguments(args[4:]).SkipOnlineOnly {
		return &fileduplicates.UsageError{Msg: "--skip-online-only applies to a folder scan only: a listed file is named directly and is read"}
	}

	if strings.EqualFold(args[2], "plan") {
		return applyDuplicatePlan(args[3], args[4:])
	}

	if !strings.EqualFold(args[2], "list") {
		return &fileduplicates.UsageError{Msg: "invalid command format. Usage: cd from list <file_path> [options]"}
	}

	// Everything after "cd": "from list file.lst [options]"
	options := fileduplicates.ParseArguments(args[4:])
	configureDuplicateRun(&options)
	if options.RequireUnchanged {
		return &fileduplicates.UsageError{Msg: "--require-unchanged applies to 'cd from plan' only"}
	}
	if gerr := checkDuplicateScopeGuardrails(options.Action); gerr != nil {
		return gerr
	}
	if options.PlanOutPath != "" {
		return refusePlanOutUnsupported("cd from list")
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
	var session *dupUndoSession
	configure := func(o *fileduplicates.DuplicateOptions) {
		configureDuplicateRun(o)
		if isAtomicMode() {
			o.StopOnError = true
		} else if !o.Permanent && envNoRecycle() {
			o.Permanent = true
		}
		if !o.DryRun && o.Action != fileduplicates.NoAction {
			session = newDupUndoSession(*o, fmt.Sprintf("cd from list %s", args[3]))
			basePreflight := session.preflight
			if o.Action == fileduplicates.ArchiveDeleteAction {
				optCopy := *o
				basePreflight = func(victims []fileduplicates.DuplicateFileInfo) error {
					if _, derr := resolveDupArchiveDestination(optCopy, nil, victims); derr != nil {
						return derr
					}
					return session.preflight(victims)
				}
			}
			o.PreflightFunc = wrapDuplicatePreflight(basePreflight)
			o.DeleteFunc = session.deleteFile
			o.DeleteBatchFunc = session.deleteFilesBatch
			o.MoveFunc = session.moveFile
			o.ReplaceMoveFunc = session.replaceMoveFile
			wireDuplicateArchiveHook(o, nil)
		} else if o.Action != fileduplicates.NoAction {
			o.PreflightFunc = wrapDuplicatePreflight(nil)
		}
	}
	result, err := helpers.CheckDuplicatesFromFileResult(args[1:], configure)
	runID, undoable, undoStorage := session.finish(result, err)
	finalizeDuplicateOutcome(result, options, runID, undoable, undoStorage, err)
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
	return nil
}

func applyDuplicatePlan(planPath string, optArgs []string) error {
	if perr := refusePlanOutUnsupported("cd from plan"); perr != nil {
		return perr
	}
	options := fileduplicates.ParseArguments(optArgs)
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

	var (
		result  *fileduplicates.DuplicateResult
		err     error
		session *dupUndoSession
	)
	if options.DryRun {
		result, err = fileduplicates.DryRunApplyPreviewPlan(planPath, options)
	} else {
		if options.Action != fileduplicates.NoAction {
			session = newDupUndoSession(options, fmt.Sprintf("apply %s", planPath))
			basePreflight := session.preflight
			if options.Action == fileduplicates.ArchiveDeleteAction {
				optCopy := options
				basePreflight = func(victims []fileduplicates.DuplicateFileInfo) error {
					if _, derr := resolveDupArchiveDestination(optCopy, nil, victims); derr != nil {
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
			wireDuplicateArchiveHook(&options, nil)
		}
		result, err = fileduplicates.ApplyPreviewPlan(planPath, options)
	}
	runID, undoable, undoStorage := session.finish(result, err)
	finalizeDuplicateOutcome(result, options, runID, undoable, undoStorage, err)
	if berr := duplicateBudgetError(result); berr != nil {
		return berr
	}
	if result != nil {
		a := result.Actions
		if a.StaleSkipped > 0 {
			runNumber("staleSkipped", a.StaleSkipped)
		}
		if a.FreedBytes > 0 {
			runNumber("freedBytes", a.FreedBytes)
		}
		for _, item := range a.SkippedItems {
			EmitFindingEvent("skipped_stale", item.Path, map[string]interface{}{
				"path":   item.Path,
				"reason": item.Reason,
			})
		}
		for _, item := range a.FailedItems {
			EmitFindingEvent("apply_error", item.Path, map[string]interface{}{
				"path":   item.Path,
				"reason": item.Message,
			})
		}
	}
	if errors.Is(err, fileduplicates.ErrConflict) {
		return &jsonRefusalError{code: 10, reason: reasonConflict, err: err}
	}
	return err
}

// splitVerbFirstDupArgs splits verb-first `filedo cd <dir1> [<dir2>...] [options...]`
// arguments into scan root paths and check-duplicates option tokens. Bare paths
// before the first action/rule option (or after `--`) are collected as scan roots;
// unknown bare words after options are forwarded to ParseArguments so typos are
// refused cleanly with exit 10 (FILEDO-0332).
func splitVerbFirstDupArgs(rest []string) (roots []string, optArgs []string, err error) {
	isDupCred := func(raw string) bool {
		switch {
		case strings.HasPrefix(raw, "p:"):
			v := raw[2:]
			return v == "" || (v[0] != '\\' && v[0] != '/')
		case strings.HasPrefix(raw, "pe:"):
			return len(raw) > 3
		case strings.HasPrefix(raw, "pf:"):
			return len(raw) > 3
		case strings.HasPrefix(raw, "k:"):
			v := raw[2:]
			return len(v) > 0 && v[0] != '\\' && v[0] != '/'
		}
		return false
	}
	isKnownDupWord := func(raw string) bool {
		if isDupCred(raw) {
			return true
		}
		low := strings.ToLower(strings.TrimSpace(raw))
		for _, pfx := range []string{
			"--on-conflict=", "-on-conflict=", "--plan-out=",
			"--prefer-dir=", "-prefer-dir=", "--root=", "-root=", "--dir=", "-dir=",
			"archive-del=", "--archive-del=", "archive-delete=", "--archive-delete=",
			"--to=", "-to=", "--level=", "-level=",
		} {
			if strings.HasPrefix(low, pfx) {
				return true
			}
		}
		switch low {
		case "list", "--plan-out", "--dry-run", "-dry-run", "--on-conflict", "-on-conflict",
			"quiet", "q", "short", "s",
			"move", "del", "delete", "archive-del", "--archive-del", "archive-delete", "--archive-delete",
			"to", "--to", "sec", "--sec", "keep-zip", "--keep-zip", "level", "--level",
			"--prefer-dir", "-prefer-dir", "--prune-empty-dirs", "-prune-empty-dirs",
			"--root", "-root", "--dir", "-dir",
			"-y", "--yes", "--permanent", "--no-undo", "--require-unchanged", "--skip-online-only", "-skip-online-only",
			"old", "new", "abc", "xyz", "nohist", "no_history":
			return true
		}
		return false
	}

	seenActionOrRule := false
	endOpts := false
	for i := 0; i < len(rest); i++ {
		raw := rest[i]
		if !endOpts && raw == "--" {
			endOpts = true
			continue
		}
		if endOpts {
			roots = append(roots, raw)
			continue
		}
		low := strings.ToLower(strings.TrimSpace(raw))
		switch low {
		case "--prefer-dir", "-prefer-dir", "--root", "-root", "--dir", "-dir":
			optArgs = append(optArgs, raw)
			if i+1 < len(rest) && !isKnownDupWord(rest[i+1]) {
				optArgs = append(optArgs, rest[i+1])
				i++
			}
			continue
		case "move", "list", "--plan-out", "--on-conflict", "-on-conflict", "to", "--to", "level", "--level":
			seenActionOrRule = true
			optArgs = append(optArgs, raw)
			if i+1 < len(rest) && !isKnownDupWord(rest[i+1]) {
				optArgs = append(optArgs, rest[i+1])
				i++
			}
			continue
		case "archive-del", "--archive-del", "archive-delete", "--archive-delete":
			seenActionOrRule = true
			optArgs = append(optArgs, raw)
			if i+1 < len(rest) && !isKnownDupWord(rest[i+1]) && !strings.HasPrefix(strings.TrimSpace(rest[i+1]), "-") {
				optArgs = append(optArgs, rest[i+1])
				i++
			}
			continue
		}
		if strings.HasPrefix(low, "--prefer-dir=") || strings.HasPrefix(low, "-prefer-dir=") ||
			strings.HasPrefix(low, "--root=") || strings.HasPrefix(low, "-root=") ||
			strings.HasPrefix(low, "--dir=") || strings.HasPrefix(low, "-dir=") {
			optArgs = append(optArgs, raw)
			continue
		}
		if isKnownDupWord(raw) || strings.HasPrefix(strings.TrimSpace(raw), "-") {
			seenActionOrRule = true
			optArgs = append(optArgs, raw)
			continue
		}
		if !seenActionOrRule {
			roots = append(roots, raw)
		} else {
			optArgs = append(optArgs, raw)
		}
	}
	if len(roots) == 0 {
		// Allow --root/--dir flags to supply all roots in verb-first form.
		parsed := fileduplicates.ParseArguments(optArgs)
		if len(parsed.ExtraRoots) == 0 {
			return nil, nil, &fileduplicates.UsageError{Msg: "check-duplicates needs at least one folder: filedo cd <dir1> [<dir2>...] [options]"}
		}
	}
	return roots, optArgs, nil
}

// handleHistoryCommand prints the last N history entries.
func handleHistoryCommand(args []string) error {
	count := 10
	for i := 1; i < len(args); i++ {
		low := strings.ToLower(args[i])
		if low == "nohist" || low == "no_history" {
			continue
		}
		n, err := strconv.Atoi(args[i])
		if err != nil || n < 1 {
			return exitClassf(10, "hist expects a positive count, not %q", args[i])
		}
		count = n
	}
	return ShowLastHistory(count)
}
