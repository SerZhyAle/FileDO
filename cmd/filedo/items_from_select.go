package main

import (
	"errors"
	"fmt"
	"io/fs"
	"os"
	"path/filepath"
	"strings"
	"time"
)

// List-file provenance for move, delete and archive (FILEDO-0413). A list
// file stands for a selection in a file manager: one item that is missing or
// refused must not stop the other 499. While a list run is active, the item
// checks of these verbs hand a failing item to the selection instead of
// returning; the item is listed in the answer and the rest go on. Every
// refusal still applies to the item it names - nothing refused is touched.

type listSkip struct {
	path string
	kind string // "missing" or "refused"
	err  error
}

type listSelection struct {
	verb    string
	skips   []listSkip
	seen    map[string]bool
	resumed int

	// unreadableOnly is a delete of targets named on the command line: only a
	// folder that cannot be read is left out, every other refusal still ends the
	// run before anything is deleted (FILEDO-1086).
	unreadableOnly bool
}

// activeListSelection is set by dispatchLine for the length of one list run
// of move, delete or archive; nil on every other run.
var activeListSelection *listSelection

// listSelectionVerbs take the lenient item checks; the copy family keeps its
// own per-item loop (copy_many.go), hash, secure and wipe their own.
var listSelectionVerbs = map[string]bool{"move": true, "delete": true, "archive": true}

func beginListSelection(verb string) func() {
	prev := activeListSelection
	activeListSelection = &listSelection{verb: verb, seen: make(map[string]bool)}
	return func() { activeListSelection = prev }
}

// listSkipItem records a failing item of a list run and reports true, so the
// caller goes on with the next item; outside a list run it reports false and
// the caller returns the error as before.
func listSkipItem(path string, err error) bool {
	if s := activeListSelection; s == nil || s.unreadableOnly {
		return false
	}
	return skipSelectedItem(path, err)
}

// skipSelectedItem is listSkipItem for a refusal that never ends the run.
func skipSelectedItem(path string, err error) bool {
	s := activeListSelection
	if s == nil || err == nil {
		return false
	}
	key := strings.ToLower(filepath.Clean(path))
	if s.seen[key] {
		return true
	}
	s.seen[key] = true
	kind := "refused"
	if errors.Is(err, fs.ErrNotExist) || failureExitCode(err) == 11 {
		kind = "missing"
	}
	s.skips = append(s.skips, listSkip{path: path, kind: kind, err: err})
	return true
}

// listSkipsOnly returns the first skipped item's error when a list run kept no
// item at all, so the verb ends the way a single failing item always did.
func listSkipsOnly(kept int) error {
	s := activeListSelection
	if s == nil || kept > 0 || len(s.skips) == 0 {
		return nil
	}
	return s.skips[0].err
}

// beginTargetSelection is beginListSelection for the targets of a command line;
// a list run keeps its own rules.
func beginTargetSelection(verb string) func() {
	if activeListSelection != nil {
		return func() {}
	}
	end := beginListSelection(verb)
	activeListSelection.unreadableOnly = true
	return end
}

// finishListSelection lists every skipped item and folds them into the run's
// result: the engine's own error wins; otherwise exit 11 when only missing
// items were left out, else the first refused item's exit class.
func finishListSelection(err error) error {
	s := activeListSelection
	if s == nil {
		return err
	}
	var missing, refused int
	var firstRefused error
	for _, sk := range s.skips {
		reason := eventSafeErrorMessage(sk.err)
		runItem(sk.kind, sk.path, reason)
		if sk.kind == "missing" {
			missing++
			fmt.Printf("Missing: %s - %s\n", sk.path, reason)
		} else {
			refused++
			if firstRefused == nil {
				firstRefused = sk.err
			}
			fmt.Printf("Refused: %s - %s\n", sk.path, reason)
		}
	}
	if len(s.skips) > 0 {
		runNumber("itemsMissing", missing)
		runNumber("itemsRefused", refused)
	}
	if s.resumed > 0 {
		runNumber("itemsResumed", s.resumed)
	}
	if err != nil || len(s.skips) == 0 {
		return err
	}
	if s.unreadableOnly {
		return exitClassf(2, "%d of the targets could not be read and were left in place; every other target was handled by %s - the answer lists them", refused, s.verb)
	}
	code := 11
	if firstRefused != nil {
		code = failureExitCode(firstRefused)
		if code <= 2 {
			code = 10
		}
	}
	return exitClassf(code, "%d item(s) of the list were left out (%d missing, %d refused); every other item was handled by %s - the answer lists them", missing+refused, missing, refused, s.verb)
}

// The selection checkpoint of a list move. The engine's per-file checkpoint
// resumes a cut file; this one remembers which list items are finished, so
// --resume does not report an item that the earlier run moved away as
// missing. An item counts as finished only when this process saw it at the
// start of the run, the engine ended, the source is gone and the target is
// there - the absence of a source alone never marks an item done.

const moveSelectionCheckpointKind = "moveselection"

type moveSelectionCheckpoint struct {
	checkpointEnvelope
	Destination string `json:"destination"`
	Items       int    `json:"items"`
	Done        []int  `json:"done"`
}

func moveSelectionKey(dst string, sources []string) string {
	var b strings.Builder
	for _, s := range sources {
		b.WriteString(strings.ToLower(filepath.Clean(s)))
		b.WriteByte('\n')
	}
	return strings.ToLower(filepath.Clean(dst)) + "\x00" + sha256HexString(b.String())
}

// prepareMoveSelection drops the items an earlier stopped list move finished
// (with --resume) and returns the sources left plus the function that records
// the outcome once the engine has ended. Outside a list move it changes
// nothing.
func prepareMoveSelection(sources []string, dst string, resume, reset bool) ([]string, func()) {
	s := activeListSelection
	if s == nil || s.verb != "move" || isDryRun() || len(sources) == 0 {
		return sources, func() {}
	}
	cpPath, err := checkpointPath(moveSelectionCheckpointKind, moveSelectionKey(dst, sources))
	if err != nil {
		return sources, func() {}
	}
	total := len(sources)
	done := make(map[int]bool)
	if reset {
		removeCheckpoint(cpPath)
	} else if resume {
		var cp moveSelectionCheckpoint
		if lerr := loadCheckpointJSON(cpPath, &cp); lerr == nil && cp.Items == total && strings.EqualFold(cp.Destination, dst) {
			for _, i := range cp.Done {
				if i >= 0 && i < total {
					done[i] = true
				}
			}
		}
	}
	present := make(map[int]bool)
	left := make([]string, 0, total)
	for i, src := range sources {
		if done[i] {
			s.resumed++
			continue
		}
		if _, lerr := os.Lstat(src); lerr == nil {
			present[i] = true
		}
		left = append(left, src)
	}
	finish := func() {
		dstIsDir := false
		if info, err := os.Stat(dst); err == nil && info.IsDir() {
			dstIsDir = true
		}
		for i, src := range sources {
			if done[i] || !present[i] {
				continue
			}
			if _, err := os.Lstat(src); !os.IsNotExist(err) {
				continue
			}
			// A list move always lands an item at <dst>\<name>.
			if !dstIsDir {
				continue
			}
			if _, err := os.Lstat(filepath.Join(dst, filepath.Base(src))); err == nil {
				done[i] = true
			}
		}
		if len(done) == total {
			removeCheckpoint(cpPath)
			return
		}
		cp := moveSelectionCheckpoint{
			checkpointEnvelope: checkpointEnvelope{Schema: "filedo.moveselection", Version: 1, UpdatedAt: time.Now()},
			Destination:        dst,
			Items:              total,
		}
		for i := 0; i < total; i++ {
			if done[i] {
				cp.Done = append(cp.Done, i)
			}
		}
		if len(cp.Done) == 0 {
			removeCheckpoint(cpPath)
			return
		}
		_ = saveCheckpointJSON(cpPath, cp)
	}
	return left, finish
}
