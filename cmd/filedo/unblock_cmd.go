//go:build windows

package main

import (
	"bytes"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"os"
	"strings"
	"time"

	"golang.org/x/sys/windows"
)

// `filedo unblock` removes the download mark (the Zone.Identifier stream) of
// files and nothing else: content, size, attributes and the three dates stay
// (FILEDO-1048). The bytes of the mark go to the local undo journal before it is
// removed; they may hold a web address and are never printed.

const (
	downloadMarkStream = ":Zone.Identifier"
	downloadMarkLimit  = 64 * 1024
)

type unblockItem struct {
	path string
	st   metaState
	size int64
	mark []byte
}

// readDownloadMarkBytes returns the mark of a file; present is false when there
// is none. A mark over the limit is an error.
func readDownloadMarkBytes(path string) (mark []byte, present bool, err error) {
	f, err := os.Open(path + downloadMarkStream)
	if err != nil {
		// A file system without streams answers "invalid name".
		if errors.Is(err, fs.ErrNotExist) || errors.Is(err, windows.ERROR_INVALID_NAME) {
			return nil, false, nil
		}
		return nil, false, err
	}
	defer f.Close()
	data, err := io.ReadAll(io.LimitReader(f, downloadMarkLimit+1))
	if err != nil {
		return nil, true, err
	}
	if len(data) > downloadMarkLimit {
		return nil, true, fmt.Errorf("the download mark is over %d KB and is left as it is", downloadMarkLimit/1024)
	}
	return data, true, nil
}

// keepingMeta runs change with the read-only attribute lifted and puts the
// attributes and the three dates back as they were.
func keepingMeta(path string, st metaState, change func() error) (err error) {
	if st.attrs&windows.FILE_ATTRIBUTE_READONLY != 0 {
		if err := writeMetaAttrs(path, st.attrs&^windows.FILE_ATTRIBUTE_READONLY); err != nil {
			return err
		}
	}
	defer func() {
		terr := writeMetaTimes(path, st.times)
		aerr := writeMetaAttrs(path, st.attrs)
		if err == nil {
			err = errors.Join(terr, aerr)
		}
	}()
	return change()
}

func parseUnblockArgs(args []string) (metaOptions, error) {
	opts := metaOptions{verb: "unblock"}
	endOpts := false
	for _, arg := range args {
		if !endOpts {
			switch strings.ToLower(arg) {
			case "--":
				endOpts = true
				continue
			case "--recurse", "--recursive", "/s":
				opts.recurse = true
				continue
			case "--no-undo", "--permanent":
				opts.permanent = true
				continue
			case "--yes", "-y", "nohist", "no_history":
				continue
			}
			if strings.HasPrefix(arg, "-") && len(arg) > 1 {
				return opts, exitClassf(10, "unknown option %q for unblock (supported: --recurse, --dry-run, --no-undo, --yes, --json)", arg)
			}
		}
		opts.targets = append(opts.targets, arg)
	}
	if len(opts.targets) == 0 {
		return opts, exitClassf(10, "unblock requires at least one file: filedo unblock <file|mask>.. [--recurse] [--dry-run] [--no-undo] [--yes] [--json]")
	}
	return opts, nil
}

func handleUnblockCommand(args []string, hl *HistoryLogger) error {
	const verb = "unblock"
	opts, err := parseUnblockArgs(args)
	if err != nil {
		usageFailure(verb, append([]string{verb}, args...), "%v", err)
		return err
	}
	targetSummary := summarizeTargetList(opts.targets)
	hl.SetCommand(verb, targetSummary, verb)
	beginRun(runActs, verb, targetSummary, append([]string{verb}, args...))
	if err := validatePlanOutForNonCD(verb); err != nil {
		return err
	}
	restoreModes, rmErr := applyPendingRunModes(verb)
	if rmErr != nil {
		return rmErr
	}
	defer restoreModes()

	if !opts.recurse {
		for _, raw := range opts.targets {
			if info, serr := os.Lstat(raw); serr == nil && info.IsDir() && checkUndoProtectedPath(raw) == nil {
				return exitClassf(10, "unblock: %q is a folder; give files or a mask, or add --recurse", raw)
			}
		}
	}
	paths, err := expandMetaTargets(&opts)
	if err != nil {
		return err
	}
	var items []unblockItem
	var runErr error
	unmarked, failed := 0, 0
	for _, p := range paths {
		st, serr := readMetaState(p)
		if serr != nil {
			return preRunError(fmt.Errorf("cannot read %q: %w", p, serr))
		}
		if st.isDir {
			continue
		}
		mark, present, merr := readDownloadMarkBytes(p)
		if merr != nil {
			failed++
			runItem("failed", p, merr.Error())
			if runErr == nil {
				runErr = merr
			}
			continue
		}
		if !present {
			unmarked++
			continue
		}
		info, serr := os.Lstat(p)
		if serr != nil {
			return preRunError(fmt.Errorf("cannot read %q: %w", p, serr))
		}
		items = append(items, unblockItem{path: p, st: st, size: info.Size(), mark: mark})
	}
	if caps := activeGuardrails(); caps.MaxFiles > 0 {
		if gerr := refuseGuardrailPreflight(verb, int64(len(items)), 0, caps); gerr != nil {
			return gerr
		}
	}
	runNumber("plannedItems", int64(len(items)))
	runNumber("unchangedItems", int64(unmarked))

	if isDryRun() {
		planned := make([]string, 0, len(items))
		for _, it := range items {
			planned = append(planned, it.path)
			fmt.Println(it.path)
		}
		summary := fmt.Sprintf("Dry run (unblock): would remove the download mark from %d file(s), %d without one; nothing changed.", len(items), unmarked)
		runSummary(summary)
		runSetData(map[string]interface{}{
			"dryRun":       true,
			"planned":      planned,
			"undoFeasible": !opts.permanent,
			"summary":      summary,
		})
		fmt.Println(summary)
		return runErr
	}

	var journal *undoJournalWriter
	if !opts.permanent && len(items) > 0 {
		journal, err = openUndoJournal(undoRunHeader{
			Operation:    verb,
			Summary:      targetSummary,
			Undoable:     true,
			Storage:      "in-place",
			PlannedFiles: int64(len(items)),
		})
		if err != nil {
			return fmt.Errorf("cannot write undo journal, nothing changed: %w", err)
		}
	}

	changed, seq := 0, 0
	stopped := false
	for _, it := range items {
		if runStopRequested() {
			stopped = true
			runErr = errRunStopped
			break
		}
		if guardTimeBudgetExpired() {
			stopped = true
			runErr = guardBudgetErr(fmt.Sprintf("unblocked %d of %d file(s)", changed, len(items)))
			break
		}
		seq++
		if journal != nil {
			// Written first, so a run cut off here can still be undone.
			if jerr := journal.recordEntry(undoJournalLine{
				Seq:      seq,
				Op:       undoOpUnblock,
				Phase:    undoPhaseIntent,
				Dst:      it.path,
				NewSize:  it.size,
				NewMtime: it.st.times.modified.Format(time.RFC3339Nano),
				Mark:     it.mark,
			}); jerr != nil {
				runErr = fmt.Errorf("cannot write undo journal: %w", jerr)
				break
			}
		}
		werr := keepingMeta(it.path, it.st, func() error { return os.Remove(it.path + downloadMarkStream) })
		_, still, _ := readDownloadMarkBytes(it.path)
		if journal != nil {
			phase := undoPhaseDone
			if still {
				phase = undoPhaseAborted
			}
			if jerr := journal.recordEntry(undoJournalLine{Seq: seq, Op: undoOpUnblock, Phase: phase}); jerr != nil && werr == nil {
				werr = fmt.Errorf("cannot write undo journal: %w", jerr)
			}
		}
		if !still {
			changed++
		}
		if werr != nil {
			failed++
			runItem("failed", it.path, werr.Error())
			if runErr == nil {
				runErr = werr
			}
			continue
		}
		runItem("changed", it.path, "download mark removed")
	}

	var runID int64
	if journal != nil {
		status := "completed"
		switch {
		case stopped:
			status = "stopped"
		case changed == 0 && runErr != nil:
			status = "failed"
		case runErr != nil:
			status = "partial"
		}
		if jerr := journal.closeFinish(status, int64(changed), 0, 0); jerr != nil && runErr == nil {
			runErr = fmt.Errorf("cannot write undo journal: %w", jerr)
		}
		if changed > 0 {
			runID = journal.runID
			runNumber("runId", runID)
			runData("runId", runID)
			runData("undoable", true)
			runData("storage", "in-place")
			runUndo(true, "in-place", runID)
		}
	} else if changed > 0 {
		runData("undoable", false)
		runData("storage", "none")
		runUndo(false, "none", 0)
	}

	var summary string
	if changed == 0 && failed == 0 && !stopped {
		summary = fmt.Sprintf("unblock: nothing to do, %d file(s) have no download mark", unmarked)
	} else {
		summary = fmt.Sprintf("unblock: removed the download mark from %d file(s), %d without one", changed, unmarked)
		if failed > 0 {
			summary += fmt.Sprintf(", %d failed", failed)
		}
		if changed > 0 {
			summary += "; Windows will no longer warn about them"
		}
		if runID > 0 {
			summary += fmt.Sprintf(" (run %d, undo with: filedo undo %d)", runID, runID)
		} else if opts.permanent && changed > 0 {
			summary += " (no undo: the mark cannot be put back)"
		}
	}
	runNumber("changedItems", int64(changed))
	runNumber("failedItems", int64(failed))
	runData("summary", summary)
	runSummary(summary)
	fmt.Println(summary)
	return runErr
}

// checkUnblockUndo says what undo would find: "restore" to write the mark back,
// "restored" when the same mark is already there, else why it stays untouched.
func checkUnblockUndo(e *undoEntryState) (string, string) {
	info, err := os.Lstat(e.Dst)
	if err != nil {
		if errors.Is(err, os.ErrNotExist) {
			return "lost", "the file is no longer there"
		}
		return "failed", err.Error()
	}
	if info.IsDir() || isInspectReparseLink(e.Dst, info) {
		return "conflict", "the path is no longer a plain file (kept untouched)"
	}
	mark, present, err := readDownloadMarkBytes(e.Dst)
	switch {
	case present && err == nil && bytes.Equal(mark, e.Mark):
		return "restored", ""
	case present:
		return "conflict", "the file was marked again after the run (kept untouched)"
	case err != nil:
		return "failed", err.Error()
	case info.Size() != e.NewSize || (!e.NewMtime.IsZero() && !metaSameInstant(info.ModTime(), e.NewMtime)):
		return "conflict", "the file changed after the run (kept untouched)"
	}
	return "restore", ""
}

func undoUnblockEntry(e *undoEntryState) (string, string) {
	status, reason := checkUnblockUndo(e)
	if status != "restore" {
		return status, reason
	}
	st, err := readMetaState(e.Dst)
	if err != nil {
		return "failed", err.Error()
	}
	err = keepingMeta(e.Dst, st, func() error {
		f, err := os.OpenFile(e.Dst+downloadMarkStream, os.O_CREATE|os.O_EXCL|os.O_WRONLY, 0o644)
		if err != nil {
			return err
		}
		_, werr := f.Write(e.Mark)
		return errors.Join(werr, f.Close())
	})
	if err != nil {
		return "failed", err.Error()
	}
	return "restored", ""
}
