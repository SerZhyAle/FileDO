//go:build windows

package main

import (
	"context"
	"time"

	"filedo/inspectrule"
	"filedo/servwire"
)

// `sizes` of a local folder the index can answer, inside a resident process
// (`filedo mcp`, `filedo engine serve`) without a child (FILEDO-1981). Such a
// call keeps no look: it is made with no history. A walk, a folder that cannot
// be read, a link or network folder and every error go to a child, so those
// answers are the command's own.

// sessionSizes answers `sizes <args>` as a child run with no history does.
func sessionSizes(args []string, workDir string, cancelled func() bool) (ans machineAnswer, answered, wasStopped bool) {
	defer leaveToChild(&ans, &answered, &wasStopped)
	startedAt := time.Now()
	child := func() (machineAnswer, bool, bool) { return machineAnswer{}, false, false }

	o, err := parseSizesArgs(args)
	if err != nil || o.fullWalk {
		return child()
	}
	root, ok := sessionPath(o.target, workDir)
	if !ok || !plainLocalFolder(root) {
		return child()
	}
	if cancelled() {
		return machineAnswer{}, true, true
	}
	history := openSizesHistory(root, false)
	depth := history.depth(o.maxDepth)

	ctx, cancel := context.WithTimeout(context.Background(), sessionListIndexTimeout)
	defer cancel()
	a, err := askIndexService(ctx, servwire.Request{Op: servwire.OpSizes, Path: root, MaxDepth: depth})
	if cancelled() {
		return machineAnswer{}, true, true
	}
	if err != nil || a == nil || !a.OK || a.Sizes == nil || len(a.Sizes.Unreadable) > 0 {
		return child()
	}
	s := a.Sizes
	res := &sizesResult{
		folders: s.Rows(),
		total: dirAgg{bytes: s.TotalBytes, files: s.TotalFiles, folders: s.TotalFolders,
			incomplete: s.Incomplete},
		rootFiles:    s.RootFiles,
		rootBytes:    s.RootBytes,
		skippedLinks: s.SkippedLinks,
		index:        &indexSource{asOf: a.AsOf, filledAt: a.FilledAt},
	}
	if len(res.folders) > sessionListIndexRowCap {
		return child()
	}
	growth := history.settle(root, depth, res)
	shown := res.folders[:0]
	for _, f := range res.folders {
		if inspectrule.SizesShows(f.Depth, o.maxDepth) {
			shown = append(shown, f)
		}
	}
	res.folders = shown
	report := sizesAnswer(o, root, res, growth, []unreadableEntry{})
	now := time.Now()
	return newMachineAnswer("sizes", VerdictDone, 0, "", "", "", report.numbers, nil, 0, report.data, nil, nil, machineAnswerExtras{
		elapsedMs:  max(now.Sub(startedAt).Milliseconds(), 0),
		startedAt:  startedAt.UTC().Format(time.RFC3339Nano),
		finishedAt: now.UTC().Format(time.RFC3339Nano),
	}), true, false
}
