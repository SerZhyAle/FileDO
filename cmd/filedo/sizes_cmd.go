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
)

// Read-only folder size summary, largest first (FILEDO-0298):
//
//	filedo sizes <folder|drive|share> [--depth <N>] [--limit <N>] [--json] [nohist]

type sizesOpts struct {
	target   string
	maxDepth int
	limit    int
}

type sizeFolderEntry struct {
	Path        string `json:"path"`
	Depth       int    `json:"depth"`
	SizeBytes   int64  `json:"sizeBytes"`
	FileCount   int64  `json:"fileCount"`
	FolderCount int64  `json:"folderCount"`
	Incomplete  bool   `json:"incomplete,omitempty"`
	lowerPath   string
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
				return nil, exitClassf(10, "sizes: unknown option %q", tok)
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

	type rawUnreadable struct {
		path string
		err  error
	}
	var (
		mu             sync.Mutex
		nodes          []*sizeNode
		rawUnreadables []rawUnreadable
		unreadable     []unreadableEntry
		causes         causeKeeper
		rootFilesCount atomic.Int64
		rootFilesBytes atomic.Int64
	)

	rootNode := &sizeNode{depth: 0}
	workers := workersForPaths(WorkloadMetadataWalk, absRoot)
	werr := walkDirParallel(workers, walkDirTask{dir: absRoot, rel: "", depth: 1, tag: rootNode}, inspectStopped, inspectReadDir, func(task walkDirTask, des []os.DirEntry, rerr error) ([]walkDirTask, error) {
		curNode := task.tag.(*sizeNode)
		if rerr != nil {
			p := slashRel(task.rel)
			if p == "" {
				p = absRoot
			}
			curNode.incomplete.Store(true)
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
			dirIncomplete bool
		)
		for _, de := range des {
			if inspectStopped() {
				return nil, errRunStopped
			}
			name := de.Name()
			full := filepath.Join(task.dir, name)
			itemRel := name
			if task.rel != "" {
				itemRel = filepath.Join(task.rel, name)
			}
			relS := slashRel(itemRel)

			fi, lerr := inspectLstat(full)
			if lerr != nil {
				localUnr = append(localUnr, rawUnreadable{path: relS, err: lerr})
				dirIncomplete = true
				continue
			}
			if isInspectReparseLink(full, fi) {
				continue
			}
			if fi.IsDir() {
				if task.depth <= o.maxDepth {
					childNode := &sizeNode{rel: relS, depth: task.depth, parent: curNode}
					localNodes = append(localNodes, childNode)
					subs = append(subs, walkDirTask{dir: full, rel: itemRel, depth: task.depth + 1, tag: childNode})
				} else {
					dirFolders++
					subs = append(subs, walkDirTask{dir: full, rel: itemRel, depth: task.depth + 1, tag: curNode})
				}
				continue
			}
			if !fi.Mode().IsRegular() {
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
		if len(localNodes) > 0 || len(localUnr) > 0 {
			mu.Lock()
			nodes = append(nodes, localNodes...)
			rawUnreadables = append(rawUnreadables, localUnr...)
			mu.Unlock()
		}
		return subs, nil
	})
	if errors.Is(werr, errRunStopped) {
		fmt.Println("Stopped before completion.")
		return nil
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
			lowerPath:   strings.ToLower(n.rel),
		})
	}

	sort.Slice(rawUnreadables, func(i, j int) bool {
		li, lj := strings.ToLower(rawUnreadables[i].path), strings.ToLower(rawUnreadables[j].path)
		if li != lj {
			return li < lj
		}
		return rawUnreadables[i].path < rawUnreadables[j].path
	})
	for _, u := range rawUnreadables {
		reason := u.err.Error()
		unreadable = append(unreadable, unreadableEntry{Path: u.path, Reason: reason})
		runItem("unreadable", u.path, reason)
		causes.keep(u.err)
	}

	total := dirAgg{
		bytes:      rootNode.bytes.Load(),
		files:      rootNode.files.Load(),
		folders:    rootNode.folders.Load(),
		incomplete: rootNode.incomplete.Load(),
	}
	rootFiles := rootFilesCount.Load()
	rootBytes := rootFilesBytes.Load()

	// Largest first; tie-break by file count descending, then path ascending.
	sort.Slice(folders, func(i, j int) bool {
		a, b := folders[i], folders[j]
		if a.SizeBytes != b.SizeBytes {
			return a.SizeBytes > b.SizeBytes
		}
		if a.FileCount != b.FileCount {
			return a.FileCount > b.FileCount
		}
		if a.lowerPath != b.lowerPath {
			return a.lowerPath < b.lowerPath
		}
		return a.Path < b.Path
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
	if unreadable == nil {
		unreadable = []unreadableEntry{}
	}
	incomplete := total.incomplete || len(unreadable) > 0

	runNumber("totalBytes", total.bytes)
	runNumber("totalFiles", total.files)
	runNumber("totalFolders", total.folders)
	runNumber("subfolderCount", len(folders))
	runNumber("shownFolders", len(shown))
	runNumber("rootFilesCount", rootFiles)
	runNumber("rootFilesBytes", rootBytes)
	runNumber("unreadableEntries", len(unreadable))
	runSetData(map[string]interface{}{
		"root":       absRoot,
		"depth":      o.maxDepth,
		"limit":      o.limit,
		"truncated":  truncated,
		"incomplete": incomplete,
		"folders":    shown,
		"rootFiles": map[string]interface{}{
			"fileCount": rootFiles,
			"sizeBytes": rootBytes,
		},
		"unreadable": unreadable,
	})

	fmt.Printf("Sizes: %s\n", absRoot)
	for _, f := range shown {
		mark := ""
		if f.Incomplete {
			mark = " [incomplete]"
		}
		fmt.Printf("  %10s  %8d files  %s%s\n", formatBytesShortInt64(f.SizeBytes), f.FileCount, f.Path, mark)
	}
	if rootFiles > 0 {
		fmt.Printf("  %10s  %8d files  (files in root)\n", formatBytesShortInt64(rootBytes), rootFiles)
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
