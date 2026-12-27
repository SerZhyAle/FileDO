//go:build windows

package main

import (
	"os"
	"path/filepath"
	"strings"
	"time"

	"filedo/callstat"
	"filedo/statedir"
)

// housekeepingMark is the empty folder whose time says when a start last tidied up.
const housekeepingMark = "housekeeping"

// housekeepingRest is how long the starts of reading commands then leave it be.
const housekeepingRest = 10 * time.Second

// housekeepingRead takes the dispatch arguments after global and run flags.
func housekeepingRead(args []string) bool {
	if len(args) == 0 {
		return false
	}
	switch verbOf(args[0]) {
	case "list", "read-text", "text-info", "exists", "sizes", "find-text", "compare", "wait":
		return true
	case "hash":
		for _, arg := range args[1:] {
			key, _, _ := splitFlagToken(arg)
			switch key {
			case "--write", "-write", "--out", "-out":
				return false
			}
		}
		return true
	case "archive":
		// Subcommands are case-sensitive. Other spellings can be source names.
		return len(args) > 1 && args[1] == "list"
	case "query":
		if len(args) > 1 {
			switch strings.ToLower(args[1]) {
			case "system", "cpu", "firmware", "processes", "memory", "drives", "devices",
				"git", "vm", "past", "load", "path", "env", "apps", "registry", "services",
				"tasks", "events", "ports", "adapters", "dns", "certificates":
				return true
			}
		}
	case "":
		// The commands probe belongs to the app command table.
		return strings.EqualFold(args[0], "commands")
	}
	return false
}

// housekeepingPlan says which housekeeping steps run on a start.
type housekeepingPlan struct {
	sweepReveals        bool
	reconcileUndoFull   bool
	reconcileUndoActive bool
	reconcileCards      bool
	sweepLists          bool
}

// housekeepingStateAlways reports verbs that read or manage history, undo,
// jobs or runs directly, so their cards and lists never rest.
func housekeepingStateAlways(args []string) bool {
	if len(args) == 0 {
		return false
	}
	switch verbOf(args[0]) {
	case "hist", "undo", "run":
		return true
	case "":
		return strings.EqualFold(args[0], "job")
	}
	return false
}

// housekeepingRestIsDue answers whether this start is a housekeeping turn and reads the shared 10 s
// mark only; it never renews it. force makes every start a turn.
func housekeepingRestIsDue(stateDir func() (string, error), now time.Time, force bool) bool {
	if force {
		return true
	}
	dir, err := stateDir()
	if err != nil {
		return true
	}
	mark := filepath.Join(dir, housekeepingMark)
	// A mark from the future is of a clock that was set back since.
	if fi, err := os.Stat(mark); err == nil && !fi.ModTime().After(now) && now.Sub(fi.ModTime()) < housekeepingRest {
		return false
	}
	return true
}

// housekeepingRestDue tests the shared 10 s mark once and renews it when due.
func housekeepingRestDue(stateDir func() (string, error), now time.Time, force bool) bool {
	if !housekeepingRestIsDue(stateDir, now, force) {
		return false
	}
	dir, err := stateDir()
	if err != nil {
		return true
	}
	mark := filepath.Join(dir, housekeepingMark)
	if os.Chtimes(mark, now, now) != nil {
		_ = os.Mkdir(mark, 0o700) // without a mark the next start tidies up again
	}
	return true
}

// housekeepingTurnDue is the same answer planHousekeeping takes for this start, read before any
// housekeeping step renews the mark. It lets the install-record step decide once and pass it on
// (FILEDO-1691); it writes nothing.
func housekeepingTurnDue(args []string, stateDir func() (string, error), now time.Time) bool {
	return housekeepingRestIsDue(stateDir, now, housekeepingStateAlways(args))
}

// planHousekeeping makes one due decision for a start.
// Unknown verbs count as writing so new verbs stay safe by default:
//   - hist, undo, job, run always run all four steps.
//   - explicit read-only verbs rest all four steps for housekeepingRest.
//   - writing and unknown verbs always run sweep-reveals and check active-*
//     undo markers via FindFirstFile; reconcile-cards, sweep-lists and the
//     undo prune check rest for housekeepingRest.
func planHousekeeping(args []string, stateDir func() (string, error), now time.Time) housekeepingPlan {
	always := housekeepingStateAlways(args)
	reads := !always && housekeepingRead(args)
	if housekeepingRestDue(stateDir, now, always) {
		return housekeepingPlan{
			sweepReveals:      true,
			reconcileUndoFull: true,
			reconcileCards:    true,
			sweepLists:        true,
		}
	}
	if reads {
		return housekeepingPlan{}
	}
	return housekeepingPlan{
		sweepReveals:        true,
		reconcileUndoActive: true,
	}
}

// housekeepingDue reports whether full housekeeping runs on this start.
func housekeepingDue(args []string, stateDir func() (string, error), now time.Time) bool {
	return planHousekeeping(args, stateDir, now).reconcileUndoFull
}

// tidyUp runs the housekeeping of a start.
func tidyUp(args []string) {
	p := planHousekeeping(args, statedir.Dir, time.Now())
	if p.sweepReveals {
		ended := callstat.Start("sweep-reveals")
		fdsecSweepReveals()
		ended()
	}
	if p.reconcileUndoFull {
		ended := callstat.Start("reconcile-undo")
		reconcileInterruptedUndoRuns()
		ended()
	} else if p.reconcileUndoActive {
		ended := callstat.Start("reconcile-undo-active")
		reconcileActiveUndoRuns()
		ended()
	}
	if p.reconcileCards {
		ended := callstat.Start("reconcile-cards")
		reconcileInterruptedRunCards()
		ended()
	}
	if p.sweepLists {
		ended := callstat.Start("sweep-lists")
		sweepExpiredRunLists()
		ended()
	}
}
