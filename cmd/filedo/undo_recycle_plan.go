package main

import (
	"context"
	"os"
	"path/filepath"
	"strings"
)

// A binPlan is the name an old version will have in the Recycle Bin, chosen
// before the file is touched. Written into the intent, it is a sure way back to
// the old content from the first moment on, so that one flush of the journal
// serves many files (FILEDO-1405). Where the shell moves the file, it chooses the
// name, and the journal has to be flushed after each one.
type binPlan struct {
	id, data string
}

// binPlanner is the part of a backend that can put an item under a given name.
type binPlanner interface {
	planItem(path string) binPlan
	recycleAs(path string, plan binPlan) (recycleRecord, error)
}

func planBinItem(path string) binPlan {
	if b, ok := undoRecycle.(binPlanner); ok {
		return b.planItem(path)
	}
	return binPlan{}
}

// recyclePlanned moves path into the bin. planned says that it got the name of
// the plan; if not, only a journal line written now can name it.
func recyclePlanned(ctx context.Context, path string, plan binPlan) (rec recycleRecord, planned bool, err error) {
	b, ok := undoRecycle.(binPlanner)
	if !ok || plan.id == "" {
		rec, err = recycleWithLockRetry(ctx, path)
		return rec, false, err
	}
	err = withLockRetry(ctx, path, func() error {
		var rerr error
		rec, rerr = b.recycleAs(path, plan)
		return rerr
	})
	return rec, err == nil && strings.EqualFold(rec.DataPath, plan.data), err
}

// plannedBinRecord is the item an interrupted run had planned, when it is there.
func plannedBinRecord(e *undoEntryState) (recycleRecord, bool) {
	name := filepath.Base(e.PlannedData)
	if e.PlannedData == "" || !strings.HasPrefix(name, "$R") {
		return recycleRecord{}, false
	}
	if _, err := os.Lstat(e.PlannedData); err != nil {
		return recycleRecord{}, false
	}
	info := filepath.Join(filepath.Dir(e.PlannedData), "$I"+name[2:])
	// The name may have been taken by another file. A record that a power cut
	// left unreadable proves nothing against it.
	if orig, _, _, ok := parseRecycleInfoFile(info); ok && recycledKey(orig) != recycledKey(e.Dst) {
		return recycleRecord{}, false
	}
	return recycleRecord{
		InfoPath:   info,
		DataPath:   e.PlannedData,
		OrigPath:   e.Dst,
		VolumeRoot: e.VolumeRoot,
	}, true
}
