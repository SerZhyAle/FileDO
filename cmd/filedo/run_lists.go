package main

import (
	"fmt"
	"os"
	"path/filepath"
	"sort"
	"strings"
	"sync/atomic"
	"time"

	"filedo/statedir"
)

const (
	runListsDirName  = "lists"
	runListRetention = 7 * 24 * time.Hour
	runListMaxFiles  = 200
)

// runListNow is a test seam for advancing time in run-list retention tests.
var runListNow = time.Now

// Per-item clash decisions and the clash and failed-item lists of a run
// (FILEDO-0414).
//
// A plan written with --dry-run --plan-out carries a decision on every item
// whose destination already exists; `apply` follows each item's own decision.
// A run that meets a clash it was not told about keeps the old file (the copy
// engine never overwrites unasked), says so in a `finding` event, and lists
// the item in a clash list file. Items that failed (locked, refused, read
// errors) go to a failed-items list. Both files use the list-file format of
// --items-from (FILEDO-0413), so "redo these" is
// `filedo copy --items-from <clash list> <dst> replace` and "retry the failed
// items only" is `filedo copy --items-from <failed list> <dst>`.

// Plan item decisions. An item without one follows the plan's run-wide rule.
const (
	planDecisionKeep    = "keep"
	planDecisionSkip    = "skip"
	planDecisionReplace = "replace"
	planDecisionNewer   = "newer"
	planDecisionRename  = "rename"
)

const planDecisionsHelp = "keep, skip, replace, newer, rename"

// clashKeptCount counts every destination the copy engine kept because it
// already existed with a different size or time and no clash rule was given.
// A list run compares it before and after each item to tell a clashed item.
var clashKeptCount atomic.Int64

// planDecisionForPolicy is the decision a preview writes for a clashing item
// under the run-wide policy.
func planDecisionForPolicy(p ConflictPolicy) string {
	switch p {
	case ConflictReplace:
		return planDecisionReplace
	case ConflictNewer:
		return planDecisionNewer
	case ConflictRename:
		return planDecisionRename
	default:
		return planDecisionKeep
	}
}

// resolvePlanDecision applies an item's own clash decision before `apply`
// acts on it. The item's snapshots were re-checked already. It returns
// skip=true when the decision leaves the existing destination as it is; for
// rename it points the item at a free numbered name; for replace and newer it
// sets Replace. An unknown decision is an error for that item only.
func resolvePlanDecision(item *OperationPlanItem, srcInfo os.FileInfo, reserved map[string]bool) (skip bool, err error) {
	d := strings.ToLower(strings.TrimSpace(item.Decision))
	if d == "" || item.Destination == nil {
		return false, nil
	}
	exists := item.Destination.Exists
	switch d {
	case planDecisionKeep, planDecisionSkip:
		if !exists {
			return false, nil
		}
		runConflictItem("kept", item.Destination.Path, "", d, "plan decision: the existing file stays")
		return true, nil
	case planDecisionReplace:
		item.Replace = exists
		return false, nil
	case planDecisionNewer:
		if !exists {
			item.Replace = false
			return false, nil
		}
		switch newerCompare(srcInfo.ModTime(), time.Unix(0, item.Destination.ModTimeUnixNano)) {
		case newerSrcNewer:
			item.Replace = true
			return false, nil
		case newerSrcOlder:
			runConflictItem("skipped", item.Destination.Path, "", d, "skipped-older")
		default:
			runConflictItem("skipped", item.Destination.Path, "", d, "skipped-tie")
		}
		return true, nil
	case planDecisionRename:
		if !exists {
			return false, nil
		}
		cand, rerr := conflictRenamePath(item.Destination.Path, srcInfo.IsDir(), reserved)
		if rerr != nil {
			return false, rerr
		}
		runConflictItem("renamed", item.Destination.Path, cand, d, "plan decision: written under a numbered name")
		item.Destination = &PlanFileSnapshot{Path: cand}
		item.Replace = false
		return false, nil
	default:
		return false, fmt.Errorf("unknown plan decision %q (supported: %s)", item.Decision, planDecisionsHelp)
	}
}

// isKeptOnlyError reports whether a copy engine's incomplete-run error names
// kept clashes and nothing else (copyRunStats.problemParts joins its parts
// with ", ").
func isKeptOnlyError(err error) bool {
	if err == nil {
		return false
	}
	msg := err.Error()
	i := strings.Index(msg, " incomplete: ")
	if i < 0 {
		return false
	}
	rest := msg[i+len(" incomplete: "):]
	return strings.HasSuffix(rest, " kept because the target differs") && !strings.Contains(rest, ", ") && !strings.Contains(rest, ": ")
}

// runListWriter collects the clash list and the failed-items list of a run.
type runListWriter struct {
	clashes []string
	failed  []string
}

func (w *runListWriter) clash(src, dst string) {
	w.clashes = append(w.clashes, src)
	EmitFindingEvent("clash", "Kept the existing "+dst+"; it differs from "+src+". Run the clash list again with a decision to change it.",
		map[string]interface{}{"source": src, "destination": dst})
}

func (w *runListWriter) fail(src string) {
	w.failed = append(w.failed, src)
}

// write saves the non-empty lists into the state folder and names them in
// the answer (clashList, failedList).
func (w *runListWriter) write(verb string) {
	stamp := time.Now().Format("20060102-150405.000")
	stamp = strings.ReplaceAll(stamp, ".", "-")
	put := func(kind string, items []string, field string) {
		if len(items) == 0 {
			return
		}
		p, err := runListPath(fmt.Sprintf("%s-%s-%s.lst", verb, kind, stamp))
		if err == nil {
			err = statedir.WriteFileAtomic(p, []byte(strings.Join(items, "\r\n")+"\r\n"), 0o644)
		}
		if err != nil {
			runItem("failed", p, "cannot write the "+kind+" list: "+eventSafeErrorMessage(err))
			return
		}
		runData(field, p)
		cardRunList(field, p)
		runNumber(field+"Items", len(items))
		fmt.Printf("The %s list (%d item(s)): %s\n", kind, len(items), p)
	}
	put("clash", w.clashes, "clashList")
	put("failed", w.failed, "failedList")
	if len(w.clashes) > 0 || len(w.failed) > 0 {
		sweepExpiredRunLists()
	}
}

// runListPath places a list file in the state folder's lists subfolder.
func runListPath(name string) (string, error) {
	base, err := statedir.Dir()
	if err != nil {
		return "", err
	}
	dir := filepath.Join(base, runListsDirName)
	if err := os.MkdirAll(dir, 0o755); err != nil {
		return "", err
	}
	return filepath.Join(dir, name), nil
}

// sweepExpiredRunLists removes clash and failed-item list files older than
// runListRetention and keeps at most runListMaxFiles newest files.
func sweepExpiredRunLists() {
	var dir string
	if override := os.Getenv(statedir.EnvOverride); override != "" {
		dir = filepath.Join(override, runListsDirName)
	} else {
		base, err := statedir.Dir()
		if err != nil {
			return
		}
		dir = filepath.Join(base, runListsDirName)
	}
	entries, err := os.ReadDir(dir)
	if err != nil {
		return
	}
	type listFile struct {
		path    string
		name    string
		modTime time.Time
	}
	now := runListNow()
	var kept []listFile
	for _, e := range entries {
		if e.IsDir() || !strings.HasSuffix(strings.ToLower(e.Name()), ".lst") {
			continue
		}
		fi, ierr := e.Info()
		if ierr != nil {
			continue
		}
		p := filepath.Join(dir, e.Name())
		if now.Sub(fi.ModTime()) > runListRetention {
			_ = os.Remove(p)
			continue
		}
		kept = append(kept, listFile{path: p, name: e.Name(), modTime: fi.ModTime()})
	}
	if len(kept) <= runListMaxFiles {
		return
	}
	sort.Slice(kept, func(i, j int) bool {
		if !kept[i].modTime.Equal(kept[j].modTime) {
			return kept[i].modTime.After(kept[j].modTime)
		}
		return kept[i].name > kept[j].name
	})
	for _, f := range kept[runListMaxFiles:] {
		_ = os.Remove(f.path)
	}
}
