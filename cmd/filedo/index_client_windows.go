//go:build windows

package main

import (
	"context"
	"errors"
	"fmt"
	"io/fs"
	"os"
	"path/filepath"
	"syscall"
	"time"

	"filedo/servwire"
)

// "filedo sizes" asks the local index service first and walks when it cannot
// answer (FILEDO-1010); "filedo list" starts the walk at once and takes what is
// there first (FILEDO-1175). Only the gathering differs: ordering,
// text, JSON and the exit code are the walk's own code. Nothing here writes to
// the console on the way to the walk.

var (
	// askIndexService sends one request; the tests point it at a pipe of their own.
	askIndexService = func(ctx context.Context, req servwire.Request) (*servwire.Answer, error) {
		return servwire.NewClient().Call(ctx, req)
	}
	// indexAskLimit is how long an answer is waited for before the walk starts.
	indexAskLimit = 10 * time.Second
	// indexStopped is asked while an answer is awaited.
	indexStopped = inspectStopped
)

// indexSource says how fresh an answer read from the index is.
type indexSource struct {
	asOf, filledAt time.Time
}

// askIndex returns the service's answer, or nil for "walk instead": no service,
// an untrusted pipe, a refusal, a broken answer, silence or a stop.
func askIndex(req servwire.Request) *servwire.Answer {
	a, err := askService(req)
	if err != nil {
		return nil
	}
	return a
}

// askService is askIndex with the reason: a refusal comes back with its answer
// and an error, every other failure without an answer.
func askService(req servwire.Request) (*servwire.Answer, error) {
	return askServiceWithin(indexAskLimit, req)
}

// askServiceWithin is askService for a question that takes its own time.
func askServiceWithin(limit time.Duration, req servwire.Request) (*servwire.Answer, error) {
	ctx, cancel := context.WithTimeout(inspectContext(), limit)
	defer cancel()
	done := make(chan struct{})
	defer close(done)
	go func() {
		// A stop file and a time budget cancel no context.
		tick := time.NewTicker(100 * time.Millisecond)
		defer tick.Stop()
		for {
			select {
			case <-done:
				return
			case <-ctx.Done():
				return
			case <-tick.C:
				if indexStopped() {
					cancel()
					return
				}
			}
		}
	}()
	a, err := askIndexService(ctx, req)
	switch {
	case indexStopped():
		return nil, errRunStopped
	case err != nil:
		return a, err
	case a == nil || !a.OK:
		return nil, errors.New("the service gave no answer")
	}
	return a, nil
}

// indexUnreadable turns a folder the caller may not list into what a walk keeps
// for it: the same path and the error opening it gives.
func indexUnreadable(absRoot string, rels []string) []rawUnreadable {
	var raw []rawUnreadable
	for _, rel := range rels {
		path, full := rel, filepath.Join(absRoot, filepath.FromSlash(rel))
		if rel == "" {
			path, full = absRoot, absRoot
		}
		if leaveOutWindowsOwn(absRoot, full) {
			continue
		}
		raw = append(raw, rawUnreadable{path: path, err: &fs.PathError{Op: "open", Path: full, Err: syscall.ERROR_ACCESS_DENIED}})
	}
	return raw
}

// gatherSizesFromIndex is nil when the walk has to gather.
func gatherSizesFromIndex(o *sizesOpts, absRoot string) *sizesResult {
	if o.fullWalk {
		return nil
	}
	a := askIndex(servwire.Request{Op: servwire.OpSizes, Path: absRoot, MaxDepth: o.maxDepth})
	if a == nil || a.Sizes == nil {
		return nil
	}
	s := a.Sizes
	return &sizesResult{
		folders: s.Rows(),
		total: dirAgg{bytes: s.TotalBytes, files: s.TotalFiles, folders: s.TotalFolders,
			incomplete: s.Incomplete},
		rootFiles:    s.RootFiles,
		rootBytes:    s.RootBytes,
		skippedLinks: s.SkippedLinks,
		unreadable:   indexUnreadable(absRoot, s.Unreadable),
		index:        &indexSource{asOf: a.AsOf, filledAt: a.FilledAt},
	}
}

// indexCanList is false for a listing the index does not hold: no counts of a
// tree with folders or files left out, of links only how many there are, and no
// attributes, so it cannot tell a hidden entry.
func indexCanList(o *listOpts) bool {
	return !o.fullWalk && o.excludes == nil && !o.links && !o.noHidden && !o.gitignore && o.hashAlgo == "" && !o.fingerprint
}

// listIndexRequest builds the service request for a list call; shared by the
// CLI path and resident sessions so both ask the exact same question.
func listIndexRequest(o *listOpts, absRoot string) servwire.Request {
	req := servwire.Request{Op: servwire.OpList, Path: absRoot, MaxDepth: o.maxDepth, Names: o.names,
		Kind: o.kind, SortBy: o.sortBy, Desc: o.desc, Limit: o.limit}
	if o.summaryOnly {
		req.Limit = 1 // the totals cover every match; the rows are dropped
	}
	if o.hasMinSize {
		req.MinSize = &o.minSize
	}
	if o.hasMaxSize {
		req.MaxSize = &o.maxSize
	}
	if o.hasNewer {
		req.Newer = &o.newerCut
	}
	if o.hasOlder {
		req.Older = &o.olderCut
	}
	return req
}

// gatherListFromIndex is nil when the walk has to gather.
func gatherListFromIndex(o *listOpts, absRoot string) *listResult {
	if !indexCanList(o) {
		return nil
	}
	a := askIndex(listIndexRequest(o, absRoot))
	if a == nil || a.List == nil {
		return nil
	}
	l := a.List
	unr := indexUnreadable(absRoot, l.Unreadable)
	rootUnreadable := false
	for _, u := range unr {
		if u.path == absRoot {
			rootUnreadable = true
			break
		}
	}
	res := &listResult{
		matchedCount:   l.MatchedCount,
		matchedBytes:   l.MatchedBytes,
		scannedFiles:   l.ScannedFiles,
		scannedFolders: l.ScannedFolders,
		skippedLinks:   l.SkippedLinks,
		unreadable:     unr,
		rootUnreadable: rootUnreadable,
		index:          &indexSource{asOf: a.AsOf, filledAt: a.FilledAt},
	}
	res.shown = l.Entries()
	return res
}

// setAnsweredBy writes the members of CLI-EVENT-STREAM amendment item V; source
// is nil after a walk.
func setAnsweredBy(data map[string]interface{}, source *indexSource) {
	if source == nil {
		data["answeredBy"] = "walk"
		return
	}
	data["answeredBy"] = "index"
	data["index"] = map[string]interface{}{
		"asOf":     source.asOf.Format(time.RFC3339),
		"filledAt": source.filledAt.Format(time.RFC3339),
	}
}

// printAnsweredBy is the one console line an answer from the index adds.
func printAnsweredBy(source *indexSource) {
	if source != nil {
		fmt.Fprintf(os.Stdout, "Answered from the index, as of %s\n", source.asOf.Local().Format("2006-01-02 15:04:05"))
	}
}
