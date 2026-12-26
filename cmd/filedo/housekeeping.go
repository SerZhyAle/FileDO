//go:build windows

package main

import (
	"os"
	"path/filepath"
	"time"

	"filedo/callstat"
	"filedo/statedir"
)

// housekeepingMark is the empty folder whose time says when a start last tidied up.
const housekeepingMark = "housekeeping"

// housekeepingRest is how long the starts of reading commands then leave it be.
const housekeepingRest = 10 * time.Second

// readingWords are the commands that scripts start by the thousand. They read
// files and neither show nor change what the housekeeping looks after.
var readingWords = map[string]bool{
	"list": true, "read-text": true, "text-info": true, "exists": true, "sizes": true, "hash": true,
}

// housekeepingDue reports whether this start tidies up after interrupted runs.
// Every start does, only those of reading commands take turns: the steps read
// four folders and cost such a call more than its own work.
func housekeepingDue(args []string, stateDir func() (string, error), now time.Time) bool {
	reads := len(args) > 0 && readingWords[args[0]]
	dir, err := stateDir()
	if err != nil {
		return true
	}
	mark := filepath.Join(dir, housekeepingMark)
	if reads {
		// A mark from the future is of a clock that was set back since.
		if fi, err := os.Stat(mark); err == nil && !fi.ModTime().After(now) && now.Sub(fi.ModTime()) < housekeepingRest {
			return false
		}
	}
	if os.Chtimes(mark, now, now) != nil && reads {
		_ = os.Mkdir(mark, 0o700) // without a mark the next start tidies up again
	}
	return true
}

// tidyUp runs the housekeeping of a start.
func tidyUp(args []string) {
	if !housekeepingDue(args, statedir.Dir, time.Now()) {
		return
	}
	for _, step := range []struct {
		name string
		run  func()
	}{
		{"sweep-reveals", func() { fdsecSweepReveals() }},
		{"reconcile-undo", func() { reconcileInterruptedUndoRuns() }},
		{"reconcile-cards", func() { reconcileInterruptedRunCards() }},
		{"sweep-lists", func() { sweepExpiredRunLists() }},
	} {
		ended := callstat.Start(step.name)
		step.run()
		ended()
	}
}
