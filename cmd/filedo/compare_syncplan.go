package main

// The read-only two-root sync plan (FILEDO-0908): `compare <left> <right>
// --sync-plan --plan-out <file>`. It reads both folders, gives every file one
// row with both snapshots and a default direction, and writes the plan through
// writeOperationPlan under the operation "sync". It changes nothing.

import (
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"sort"
	"strings"
	"time"

	"filedo/fsx"
)

const syncPlanOperation = "sync"

// The directions a sync row can carry. The planner never chooses a delete:
// that is only ever the person's explicit choice.
const (
	syncCopyLeft    = "copy-left"
	syncCopyRight   = "copy-right"
	syncDeleteLeft  = "delete-left"
	syncDeleteRight = "delete-right"
	syncEqual       = "equal"
	syncUnresolved  = "unresolved"
)

// The comparison results a sync row can carry.
const (
	syncSame       = "same"
	syncDifferent  = "different"
	syncOnlyLeft   = "onlyLeft"
	syncOnlyRight  = "onlyRight"
	syncUnreadable = "unreadable"
	syncCollision  = "collision"
)

type syncPlanOptions struct {
	quick   bool
	recurse bool
}

func syncPlanRequested(extra []string) bool {
	for _, a := range extra {
		if strings.EqualFold(a, "--sync-plan") || strings.EqualFold(a, "-sync-plan") {
			return true
		}
	}
	return false
}

func parseSyncPlanArgs(extra []string) (syncPlanOptions, error) {
	var o syncPlanOptions
	for _, a := range extra {
		switch strings.ToLower(a) {
		case "--sync-plan", "-sync-plan", "nohist", "no_history":
		case "--quick", "-quick":
			o.quick = true
		case "--recurse", "-recurse":
			o.recurse = true
		default:
			return o, exitClassf(10, "compare --sync-plan does not take %q (it takes --quick, --recurse and --plan-out <file>)", a)
		}
	}
	return o, nil
}

// syncSide is what one root holds, keyed by the case-folded slash path.
type syncSide struct {
	files map[string]string // key -> relative path as on disk
	dirs  map[string]bool
	// blocked: entries that could not be read or told apart; nothing at or
	// under such a key may get a direction. The value is syncUnreadable or
	// syncCollision.
	blocked map[string]string
	notes   map[string]string // key -> what went wrong
	rels    map[string]string // blocked key -> relative path as on disk
	causes  causeKeeper
}

func (s *syncSide) block(rel, kind, note string, cause error) {
	key := syncKey(rel)
	s.blocked[key] = kind
	s.notes[key] = note
	s.rels[key] = rel
	if cause != nil {
		s.causes.keep(cause)
	}
}

func syncKey(rel string) string { return strings.ToLower(filepath.ToSlash(rel)) }

// syncReadDir is os.ReadDir; a variable so a test can make a folder unreadable.
var syncReadDir = os.ReadDir

func scanSyncSide(root string, recurse bool) (*syncSide, error) {
	s := &syncSide{
		files: map[string]string{}, dirs: map[string]bool{}, blocked: map[string]string{},
		notes: map[string]string{}, rels: map[string]string{},
	}
	pending := []string{""}
	for len(pending) > 0 {
		dir := pending[len(pending)-1]
		pending = pending[:len(pending)-1]
		if runStopRequested() || guardTimeBudgetExpired() {
			return s, nil
		}
		entries, err := syncReadDir(fsx.Under(root, dir))
		if err != nil {
			if dir == "" {
				return nil, preRunError(fmt.Errorf("cannot read %s: %w", root, err))
			}
			s.block(dir, syncUnreadable, err.Error(), err)
			continue
		}
		if dir == "" {
			entries = userEntries(root, root, entries)
		}
		for _, d := range entries {
			rel := filepath.Join(dir, d.Name())
			key := syncKey(rel)
			// A link or junction is not IsDir here, so it is never followed;
			// its snapshot refuses it and the row comes out unreadable.
			if d.IsDir() {
				s.dirs[key] = true
				if recurse {
					pending = append(pending, rel)
				}
				continue
			}
			if _, dup := s.files[key]; dup {
				err := errors.New("two names differ only in case")
				s.block(rel, syncCollision, err.Error(), err)
			}
			s.files[key] = rel
		}
	}
	return s, nil
}

// syncBlockedAt finds what blocks key: the entry itself or a folder above it.
func syncBlockedAt(s *syncSide, key string) (kind, note string) {
	for k := key; ; {
		if kind, ok := s.blocked[k]; ok {
			return kind, s.notes[k]
		}
		i := strings.LastIndexByte(k, '/')
		if i < 0 {
			return "", ""
		}
		k = k[:i]
	}
}

// syncTypeClash reports that the other side cannot take this file: a folder
// has its name, or a file stands where one of its folders would be.
func syncTypeClash(other *syncSide, key string) bool {
	if other.dirs[key] {
		return true
	}
	for i := strings.LastIndexByte(key, '/'); i >= 0; i = strings.LastIndexByte(key, '/') {
		key = key[:i]
		if _, ok := other.files[key]; ok {
			return true
		}
	}
	return false
}

// buildSyncRows gives every file of either side one row, sorted by path.
func buildSyncRows(leftRoot, rightRoot string, left, right *syncSide, quick bool) []OperationPlanItem {
	rels := map[string]string{}
	for _, side := range []*syncSide{right, left} { // the left spelling wins
		for k, rel := range side.rels {
			rels[k] = rel
		}
		for k, rel := range side.files {
			rels[k] = rel
		}
	}
	keys := make([]string, 0, len(rels))
	for k := range rels {
		keys = append(keys, k)
	}
	sort.Strings(keys)

	rows := make([]OperationPlanItem, 0, len(keys))
	for _, key := range keys {
		if runStopRequested() || guardTimeBudgetExpired() {
			break
		}
		lRel, lok := left.files[key]
		rRel, rok := right.files[key]
		if !lok {
			lRel = rels[key]
		}
		if !rok {
			rRel = rels[key]
		}
		row := OperationPlanItem{RelPath: rels[key]}
		var snapErr error
		snap := func(path string) PlanFileSnapshot {
			s, err := snapshotPathOnDisk(path)
			if err != nil {
				snapErr = err
				return PlanFileSnapshot{Path: path}
			}
			return s
		}
		row.Source = snap(fsx.Under(leftRoot, lRel))
		dst := snap(fsx.Under(rightRoot, rRel))
		row.Destination = &dst

		kind, note := syncBlockedAt(left, key)
		if kind == "" {
			kind, note = syncBlockedAt(right, key)
		}
		switch {
		case kind != "":
			row.Result, row.Error = kind, note
		case snapErr != nil:
			row.Result, row.Error = syncUnreadable, snapErr.Error()
			left.causes.keep(snapErr)
		case lok && !rok && syncTypeClash(right, key), rok && !lok && syncTypeClash(left, key):
			row.Result, row.Error = syncCollision, "a file and a folder share this name"
		case !rok:
			row.Result = syncOnlyLeft
		case !lok:
			row.Result = syncOnlyRight
		case row.Source.Size != dst.Size:
			row.Result = syncDifferent
		case quick:
			row.Result = syncDifferent
			if sameModTime(time.Unix(0, row.Source.ModTimeUnixNano), time.Unix(0, dst.ModTimeUnixNano)) {
				row.Result = syncSame
			}
		default:
			eq, err := sameContent(row.Source.Path, dst.Path)
			switch {
			case errors.Is(err, errCompareStopped):
				return rows
			case err != nil:
				row.Result, row.Error = syncUnreadable, err.Error()
				left.causes.keep(err)
			case eq:
				row.Result = syncSame
			default:
				row.Result = syncDifferent
			}
		}
		switch row.Result {
		case syncSame:
			row.Action = syncEqual
		case syncOnlyLeft:
			row.Action = syncCopyRight
		case syncOnlyRight:
			row.Action = syncCopyLeft
		default:
			row.Action = syncUnresolved
		}
		rows = append(rows, row)
	}
	return rows
}

// handleCompareSyncPlan runs after handleCompareCommand has checked both roots
// and refused identical or nested ones.
func handleCompareSyncPlan(src, dst string, extra []string) error {
	opts, err := parseSyncPlanArgs(extra)
	if err != nil {
		return err
	}
	if aerr := refuseAtomicOnReadOnly("compare", "building a sync plan is read-only"); aerr != nil {
		return aerr
	}
	if scope := activeGuardrails().scope(); scope.MaxFiles > 0 || scope.MaxBytes > 0 {
		return exitClassf(10, "compare --sync-plan is read-only and does not support --max-files or --max-bytes")
	}
	planOut := strings.TrimSpace(activeDryRun().PlanOut)
	if planOut == "" {
		return exitClassf(10, "compare --sync-plan needs --plan-out <file>")
	}
	if abs, aerr := fsx.Abs(src); aerr == nil {
		src = abs
	}
	if abs, aerr := fsx.Abs(dst); aerr == nil {
		dst = abs
	}

	jp := startJobProgress("compare", 0, 0)
	left, err := scanSyncSide(src, opts.recurse)
	if err != nil {
		return err
	}
	right, err := scanSyncSide(dst, opts.recurse)
	if err != nil {
		return err
	}
	rows := buildSyncRows(src, dst, left, right, opts.quick)

	var onlyLeft, onlyRight, different, same, unproven, collisions, copies, copyBytes, unresolved int64
	for _, row := range rows {
		switch row.Result {
		case syncOnlyLeft:
			onlyLeft++
			copies++
			copyBytes += row.Source.Size
		case syncOnlyRight:
			onlyRight++
			copies++
			copyBytes += row.Destination.Size
		case syncDifferent:
			different++
		case syncSame:
			same++
		default:
			unproven++
			if row.Result == syncCollision {
				collisions++
			}
			runItem("failed", row.RelPath, row.Error)
		}
		if row.Action == syncUnresolved {
			unresolved++
		}
	}
	jp.Finish(int64(len(rows)), 0)
	if runStopRequested() {
		return nil // half a comparison is not a plan
	}
	if guardTimeBudgetExpired() {
		return guardBudgetErr(fmt.Sprintf("compared %d file(s); no plan written", len(rows)))
	}
	runNumber("onlyInSource", onlyLeft)
	runNumber("onlyInTarget", onlyRight)
	runNumber("differentFiles", different)
	runNumber("sameFiles", same)

	mode := "content"
	if opts.quick {
		mode = "quick"
	}
	plan := &OperationPlan{
		Operation:   syncPlanOperation,
		Verb:        "compare",
		Source:      src,
		Destination: dst,
		Options:     map[string]interface{}{"mode": mode, "recurse": opts.recurse},
		Summary: OperationPlanSummary{
			PlannedFiles:         copies,
			PlannedBytes:         copyBytes,
			PlannedTransferBytes: copyBytes,
			Conflicts:            unresolved,
		},
		Items: rows,
	}
	path, err := writeOperationPlan(planOut, plan)
	if err != nil {
		return err
	}
	fmt.Printf("Sync plan (%s): %d only left, %d only right, %d different, %d same, %d not proven; nothing changed.\nPlan: %s\n",
		mode, onlyLeft, onlyRight, different, same, unproven, path)

	if unproven > 0 {
		var causes causeKeeper
		causes.keep(left.causes.get())
		causes.keep(right.causes.get())
		// A file-against-folder name is a row to decide, not a failed read.
		if causes.get() != nil || unproven > collisions {
			return causes.classify(fmt.Errorf("compare could not verify everything: %d row(s) are unresolved", unproven))
		}
	}
	return nil
}
