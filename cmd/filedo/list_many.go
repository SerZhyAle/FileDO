//go:build windows

package main

import (
	"errors"
	"fmt"
	"os"
	"sort"

	"filedo/fsx"
	"filedo/inspectrule"
)

// Several folders in one listing (FILEDO-1179): one process start instead of
// one per folder. Every entry names its folder in "root", and a folder that is
// not there is reported for itself while the others are listed.

type listedRoot struct {
	path   string
	status string // "listed", "missing", "not-a-folder" or "unreadable"
	res    *listResult
	err    error
}

func (r *listedRoot) gather(o *listOpts) {
	if r.err != nil {
		return // not a path at all
	}
	info, err := inspectStat(r.path)
	switch {
	case errors.Is(err, os.ErrNotExist):
		r.status, r.err = "missing", preRunError(err)
	case err != nil:
		r.status, r.err = "unreadable", preRunError(err)
	case !info.IsDir():
		r.status, r.err = "not-a-folder", exitClassf(10, "list expects a folder, drive or share; %q is a file", r.path)
	default:
		r.status = "listed"
		r.res, r.err = gatherListQuickest(o, r.path)
	}
}

func gatherListMany(o *listOpts) (*listResult, []map[string]interface{}, []string, bool) {
	roots := make([]listedRoot, len(o.targets))
	paths := make([]string, len(o.targets))
	for i, target := range o.targets {
		abs, err := normalizeInspectTarget(target)
		if err != nil {
			abs, roots[i].status, roots[i].err = target, "unreadable", err
		}
		roots[i].path, paths[i] = abs, abs
	}
	runStep("scan", fmt.Sprintf("Listing files in %d folders", len(roots)))
	outerWorkers := 1
	if len(paths) > 1 {
		outerWorkers = workersForPaths(WorkloadMetadataWalk, paths...)
	}
	parallelForEach(outerWorkers, paths, inspectStopped, func(i int, _ string) {
		roots[i].gather(o)
	})

	all := &listResult{skippedLinks: new(int64)}
	rootData := make([]map[string]interface{}, 0, len(roots))
	for i := range roots {
		r := &roots[i]
		if r.status == "" || errors.Is(r.err, errRunStopped) {
			return nil, nil, nil, true
		}
		data := map[string]interface{}{"path": r.path, "status": r.status}
		rootData = append(rootData, data)
		if r.err != nil {
			data["reason"] = r.err.Error()
			if code := errorReasonToken(r.err); code != "" {
				data["reasonCode"] = code
			}
			all.unreadable = append(all.unreadable, rawUnreadable{path: r.path, err: r.err})
			all.rootUnreadable = true
			continue
		}
		data["matchedFiles"], data["matchedBytes"] = r.res.matchedCount, r.res.matchedBytes
		setAnsweredBy(data, r.res.index)
		all.matchedCount += r.res.matchedCount
		all.matchedBytes += r.res.matchedBytes
		all.scannedFiles += r.res.scannedFiles
		all.scannedFolders += r.res.scannedFolders
		if r.res.rootUnreadable {
			all.rootUnreadable = true
		}
		if r.res.skippedLinks == nil {
			all.skippedLinks = nil // the answer for one folder does not say
		} else if all.skippedLinks != nil {
			*all.skippedLinks += *r.res.skippedLinks
		}
		for _, u := range r.res.unreadable {
			path := u.path
			if path != r.path {
				path = fsx.Under(r.path, path)
			}
			all.unreadable = append(all.unreadable, rawUnreadable{path: path, err: u.err})
		}
		shown := r.res.shown
		sort.Slice(shown, func(a, b int) bool {
			return inspectrule.Less(shown[a], shown[b], o.sortBy, o.desc)
		})
		for _, e := range shown {
			e.Root = r.path
			all.shown = append(all.shown, e)
		}
	}
	// By name the folders keep the order they were given in; size and time are
	// compared across all of them.
	if o.sortBy != "name" {
		sort.SliceStable(all.shown, func(a, b int) bool {
			return inspectrule.Less(all.shown[a], all.shown[b], o.sortBy, o.desc)
		})
	}
	if !o.fingerprint && o.limit > 0 && len(all.shown) > o.limit {
		all.shown = all.shown[:o.limit]
	}
	return all, rootData, paths, false
}

func runListMany(o *listOpts) error {
	all, rootData, paths, stopped := gatherListMany(o)
	if stopped {
		fmt.Println("Stopped before completion.")
		return nil
	}
	if o.hashAlgo != "" {
		if err := hashListRows(o, "", all); err != nil {
			return listHashStopped(all)
		}
	}
	var causes causeKeeper
	unreadable := reportUnreadable(all.unreadable, &causes)
	if o.fingerprint && len(unreadable) == 0 {
		applyListFingerprint(o, "", paths, all)
	}
	if o.fingerprint && o.limit > 0 && len(all.shown) > o.limit {
		all.shown = all.shown[:o.limit]
	}
	return publishList(o, fmt.Sprintf("%d folder(s)", len(rootData)), all, unreadable, &causes,
		map[string]interface{}{"roots": rootData})
}
