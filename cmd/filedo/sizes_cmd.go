//go:build windows

package main

import (
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"sort"
	"strconv"
	"strings"
	"sync"
	"sync/atomic"

	"filedo/fsx"
	"filedo/inspectrule"
)

// Read-only folder size summary, largest first (FILEDO-0298):
//
//	filedo sizes <folder|drive|share> [--depth <N>] [--limit <N>] [--full-walk] [--json] [nohist]

type sizesOpts struct {
	target   string
	maxDepth int
	limit    int
	fullWalk bool // --full-walk: never ask the index
}

type sizeFolderEntry = inspectrule.FolderRow

// sizesResult is what a gather hands to reportSizes; folders are in no order yet.
type sizesResult struct {
	folders      []sizeFolderEntry
	total        dirAgg
	rootFiles    int64
	rootBytes    int64
	skippedLinks *int64 // links met and not counted; nil when the service does not say
	unreadable   []rawUnreadable
	index        *indexSource // nil after a walk
}

func parseSizesArgs(args []string) (*sizesOpts, error) {
	o := &sizesOpts{
		maxDepth: 1,
		limit:    0,
	}
	var pos []string
	endOpts := false

	for i := 0; i < len(args); i++ {
		tok := args[i]
		if !endOpts && tok == "--" {
			endOpts = true
			continue
		}
		if !endOpts {
			low := strings.ToLower(tok)
			if low == "nohist" || low == "no_history" {
				continue
			}
			key, inlineVal, hasEq := splitFlagToken(tok)
			switch key {
			case "--full-walk":
				if hasEq {
					return nil, exitClassf(10, "%s does not take a value", key)
				}
				o.fullWalk = true
				continue

			case "--depth", "-depth", "--max-depth", "-max-depth":
				v, err := consumeFlagValue(args, &i, key, inlineVal, hasEq)
				if err != nil {
					return nil, err
				}
				n, err := strconv.Atoi(strings.TrimSpace(v))
				if err != nil || n < 1 {
					return nil, exitClassf(10, "%s expects a positive integer (>= 1), not %q", key, v)
				}
				o.maxDepth = n
				continue

			case "--limit", "-limit", "--top", "-top":
				v, err := consumeFlagValue(args, &i, key, inlineVal, hasEq)
				if err != nil {
					return nil, err
				}
				n, err := strconv.Atoi(strings.TrimSpace(v))
				if err != nil || n < 0 {
					return nil, exitClassf(10, "%s expects a non-negative integer, not %q", key, v)
				}
				o.limit = n
				continue
			}
			if strings.HasPrefix(tok, "-") {
				return nil, exitClassf(10, "unknown option %q for sizes", tok)
			}
		}
		pos = append(pos, tok)
	}

	if len(pos) == 0 {
		return nil, exitClassf(10, "sizes requires a folder, drive or share path: filedo sizes <path> [--depth <N>] [--limit <N>]")
	}
	if len(pos) > 1 {
		return nil, exitClassf(10, "sizes takes one path, got extra argument %q", pos[1])
	}
	o.target = pos[0]
	return o, nil
}

func handleSizesCommand(args []string, hl *HistoryLogger) error {
	o, err := parseSizesArgs(args)
	target := ""
	if o != nil {
		target = o.target
	}
	hl.SetCommand("sizes", target, "sizes")
	beginRun(runActs, "sizes", target, append([]string{"sizes"}, args...))
	if isDryRun() {
		return refuseDryRunOnReadOnly("sizes", "measuring folder sizes is read-only")
	}
	if perr := refusePlanOutUnsupported("sizes"); perr != nil {
		return perr
	}
	restoreModes, rmErr := applyPendingRunModes("sizes")
	if rmErr != nil {
		return rmErr
	}
	defer restoreModes()
	if err != nil {
		return err
	}
	return runSizes(o, hl)
}

type dirAgg struct {
	bytes      int64
	files      int64
	folders    int64
	incomplete bool
}

type sizeNode struct {
	rel        string
	depth      int
	parent     *sizeNode
	bytes      atomic.Int64
	files      atomic.Int64
	folders    atomic.Int64
	incomplete atomic.Bool
}

func sizesFileWord(n int64) string {
	if n == 1 {
		return "file"
	}
	return "files"
}

func runSizes(o *sizesOpts, hl *HistoryLogger) error {
	if inspectStopped() {
		fmt.Println("Stopped before starting.")
		return nil
	}

	absRoot, err := normalizeInspectTarget(o.target)
	if err != nil {
		return err
	}
	rootInfo, err := inspectStat(absRoot)
	if err != nil {
		return preRunError(fmt.Errorf("sizes: %q cannot be opened: %w", absRoot, err))
	}
	if !rootInfo.IsDir() {
		return exitClassf(10, "sizes expects a folder, drive or share; %q is a file", absRoot)
	}

	runStep("scan", fmt.Sprintf("Summing folder sizes in %s", absRoot))

	// A kept or compared look goes deeper than what is shown (FILEDO-0954).
	history := openSizesHistory(absRoot, hl != nil && hl.enabled)
	measured := *o
	measured.maxDepth = history.depth(o.maxDepth)

	res := gatherSizesFromIndex(&measured, absRoot)
	if res == nil {
		res, err = gatherSizes(&measured, absRoot)
		if errors.Is(err, errRunStopped) {
			fmt.Println("Stopped before completion.")
			return nil
		}
	}
	growth := history.settle(absRoot, measured.maxDepth, res)

	shown := res.folders[:0]
	for _, f := range res.folders {
		if inspectrule.SizesShows(f.Depth, o.maxDepth) {
			shown = append(shown, f)
		}
	}
	res.folders = shown
	return reportSizes(o, absRoot, res, growth)
}

// gatherSizes walks absRoot; its only error is errRunStopped.
func gatherSizes(o *sizesOpts, absRoot string) (*sizesResult, error) {
	var (
		mu             sync.Mutex
		nodes          []*sizeNode
		rawUnreadables []rawUnreadable
		rootFilesCount atomic.Int64
		rootFilesBytes atomic.Int64
		skippedLinks   atomic.Int64
	)

	rootNode := &sizeNode{depth: 0}
	werr := walkDirParallelLazy(func() int { return workersForPaths(WorkloadMetadataWalk, absRoot) }, walkDirTask{dir: absRoot, rel: "", depth: 1, tag: rootNode}, inspectStopped, inspectReadDir, func(task walkDirTask, des []os.DirEntry, rerr error) ([]walkDirTask, error) {
		curNode := task.tag.(*sizeNode)
		if rerr != nil {
			p := slashRel(task.rel)
			if p == "" {
				p = absRoot
			}
			curNode.incomplete.Store(true)
			if leaveOutWindowsOwn(absRoot, task.dir) {
				return nil, nil
			}
			mu.Lock()
			rawUnreadables = append(rawUnreadables, rawUnreadable{path: p, err: rerr})
			mu.Unlock()
			return nil, nil
		}

		var (
			subs          []walkDirTask
			localNodes    []*sizeNode
			localUnr      []rawUnreadable
			dirBytes      int64
			dirFiles      int64
			dirFolders    int64
			dirRootFiles  int64
			dirRootBytes  int64
			dirLinks      int64
			dirIncomplete bool
		)
		for _, de := range des {
			if inspectStopped() {
				return nil, errRunStopped
			}
			name := de.Name()
			full := fsx.Child(task.dir, name)
			itemRel := name
			if task.rel != "" {
				itemRel = filepath.Join(task.rel, name)
			}
			relS := slashRel(itemRel)

			fi, lerr := inspectEntryInfo(de)
			if lerr != nil {
				localUnr = append(localUnr, rawUnreadable{path: relS, err: lerr})
				dirIncomplete = true
				continue
			}
			kind := listedKind(full, fi)
			if kind == inspectrule.Skipped {
				dirLinks++
				continue
			}
			if fi.IsDir() {
				if inspectrule.SizesShows(task.depth, o.maxDepth) {
					childNode := &sizeNode{rel: relS, depth: task.depth, parent: curNode}
					localNodes = append(localNodes, childNode)
					subs = append(subs, walkDirTask{dir: full, rel: itemRel, depth: task.depth + 1, tag: childNode})
				} else {
					dirFolders++
					subs = append(subs, walkDirTask{dir: full, rel: itemRel, depth: task.depth + 1, tag: curNode})
				}
				continue
			}
			if kind != inspectrule.File {
				continue
			}
			sz := fi.Size()
			dirBytes += sz
			dirFiles++
			if task.depth == 1 {
				dirRootFiles++
				dirRootBytes += sz
			}
		}

		if dirBytes != 0 {
			curNode.bytes.Add(dirBytes)
		}
		if dirFiles != 0 {
			curNode.files.Add(dirFiles)
		}
		if dirFolders != 0 {
			curNode.folders.Add(dirFolders)
		}
		if dirIncomplete {
			curNode.incomplete.Store(true)
		}
		if dirRootFiles > 0 {
			rootFilesCount.Add(dirRootFiles)
			rootFilesBytes.Add(dirRootBytes)
		}
		if dirLinks > 0 {
			skippedLinks.Add(dirLinks)
		}
		if len(localNodes) > 0 || len(localUnr) > 0 {
			mu.Lock()
			nodes = append(nodes, localNodes...)
			rawUnreadables = append(rawUnreadables, localUnr...)
			mu.Unlock()
		}
		return subs, nil
	})
	if errors.Is(werr, errRunStopped) {
		return nil, errRunStopped
	}

	sort.Slice(nodes, func(i, j int) bool {
		return nodes[i].depth > nodes[j].depth
	})
	for _, n := range nodes {
		if n.parent != nil {
			n.parent.bytes.Add(n.bytes.Load())
			n.parent.files.Add(n.files.Load())
			n.parent.folders.Add(1 + n.folders.Load())
			if n.incomplete.Load() {
				n.parent.incomplete.Store(true)
			}
		}
	}

	folders := make([]sizeFolderEntry, 0, len(nodes))
	for _, n := range nodes {
		folders = append(folders, sizeFolderEntry{
			Path:        n.rel,
			Depth:       n.depth,
			SizeBytes:   n.bytes.Load(),
			FileCount:   n.files.Load(),
			FolderCount: n.folders.Load(),
			Incomplete:  n.incomplete.Load(),
			LowerPath:   strings.ToLower(n.rel),
		})
	}

	linksVal := skippedLinks.Load()
	return &sizesResult{
		folders: folders,
		total: dirAgg{
			bytes:      rootNode.bytes.Load(),
			files:      rootNode.files.Load(),
			folders:    rootNode.folders.Load(),
			incomplete: rootNode.incomplete.Load(),
		},
		rootFiles:    rootFilesCount.Load(),
		rootBytes:    rootFilesBytes.Load(),
		skippedLinks: &linksVal,
		unreadable:   rawUnreadables,
	}, nil
}

// sizesReport is the answer of a summary, the same for the command and for a
// resident session (session_sizes.go).
type sizesReport struct {
	numbers               map[string]interface{}
	data                  map[string]interface{}
	shown                 []sizeFolderEntry
	truncated, incomplete bool
}

// sizesAnswer orders and limits the rows and builds the numbers and the data.
func sizesAnswer(o *sizesOpts, absRoot string, res *sizesResult, growth *sizesGrowth, unreadable []unreadableEntry) sizesReport {
	total, rootFiles, rootBytes, folders := res.total, res.rootFiles, res.rootBytes, res.folders

	sort.Slice(folders, func(i, j int) bool {
		return inspectrule.FolderLess(folders[i], folders[j])
	})

	shown := folders
	truncated := false
	if o.limit > 0 && len(shown) > o.limit {
		shown = folders[:o.limit]
		truncated = true
	}
	if shown == nil {
		shown = []sizeFolderEntry{}
	}
	incomplete := len(unreadable) > 0 // a folder of Windows is marked in its own row only

	numbers := map[string]interface{}{
		"totalBytes":        total.bytes,
		"totalFiles":        total.files,
		"totalFolders":      total.folders,
		"subfolderCount":    len(folders),
		"shownFolders":      len(shown),
		"rootFilesCount":    rootFiles,
		"rootFilesBytes":    rootBytes,
		"unreadableEntries": len(unreadable),
	}
	if res.skippedLinks != nil {
		numbers["skippedLinks"] = *res.skippedLinks
	}
	sizesData := map[string]interface{}{
		"root":       absRoot,
		"depth":      o.maxDepth,
		"limit":      o.limit,
		"truncated":  truncated,
		"incomplete": incomplete,
		"folders":    growth.rows(shown),
		"rootFiles": map[string]interface{}{
			"fileCount": rootFiles,
			"sizeBytes": rootBytes,
		},
		"unreadable": unreadable,
	}
	setAnsweredBy(sizesData, res.index)
	growth.answer(o.limit, sizesData)
	return sizesReport{numbers: numbers, data: sizesData, shown: shown, truncated: truncated, incomplete: incomplete}
}

// reportSizes orders, records and prints a gathered size summary.
func reportSizes(o *sizesOpts, absRoot string, res *sizesResult, growth *sizesGrowth) error {
	var causes causeKeeper
	unreadable := reportUnreadable(res.unreadable, &causes)
	report := sizesAnswer(o, absRoot, res, growth, unreadable)
	for key, value := range report.numbers {
		runNumber(key, value)
	}
	runSetData(report.data)
	total, rootFiles, rootBytes, folders := res.total, res.rootFiles, res.rootBytes, res.folders
	shown, truncated, incomplete := report.shown, report.truncated, report.incomplete

	fmt.Printf("Sizes: %s\n", absRoot)
	for _, f := range shown {
		mark := ""
		if f.Incomplete {
			mark = " [incomplete]"
		}
		fmt.Printf("  %10s  %8d %-5s  %s%s\n", formatBytesShortInt64(f.SizeBytes), f.FileCount, sizesFileWord(f.FileCount), f.Path, mark)
	}
	if rootFiles > 0 {
		fmt.Printf("  %10s  %8d %-5s  (files in root)\n", formatBytesShortInt64(rootBytes), rootFiles, sizesFileWord(rootFiles))
	}
	if len(shown) == 0 && rootFiles == 0 {
		fmt.Println("  (empty folder)")
	}
	if incomplete {
		fmt.Printf("\nUnreadable (%d):\n", len(unreadable))
		for _, u := range unreadable {
			fmt.Printf("  %s (%s)\n", u.Path, u.Reason)
		}
	}
	extra := ""
	if truncated {
		extra += fmt.Sprintf(" (showing top %d of %d subfolders)", len(shown), len(folders))
	}
	if incomplete {
		extra += fmt.Sprintf(" - INCOMPLETE (%d unreadable)", len(unreadable))
	}
	fmt.Printf("\nTotal: %s in %d file(s), %d folder(s)%s\n",
		formatBytesInt64(total.bytes), total.files, total.folders, extra)
	if res.skippedLinks != nil && *res.skippedLinks > 0 {
		fmt.Printf("Not counted: %d link(s) to other folders or files\n", *res.skippedLinks)
	}
	growth.print(o.limit)
	printAnsweredBy(res.index)

	summary := fmt.Sprintf("Total: %s, %d file(s), %d folder(s)", formatBytesInt64(total.bytes), total.files, total.folders)
	if incomplete {
		summary += fmt.Sprintf(" (incomplete: %d unreadable)", len(unreadable))
	}
	runSummary(summary)

	if incomplete {
		return causes.classify(fmt.Errorf("sizes incomplete: %d folder(s) or entry(ies) could not be opened", len(unreadable)))
	}
	return nil
}
