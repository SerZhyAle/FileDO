//go:build windows

package main

import (
	"container/heap"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"sort"
	"strconv"
	"strings"
	"sync"
	"time"
)

// Read-only file listing with name, age, size filters, sorting and limits (FILEDO-0298):
//
//	filedo list <folder|drive|share> [--name <glob>] [--newer <dur|date>] [--older <dur|date>]
//	            [--min-size <size>] [--max-size <size>] [--sort <name|size|mtime>]
//	            [--asc|--desc] [--limit <N>] [--depth <N>] [--json] [nohist]

type listOpts struct {
	target     string
	names      []string
	hasNewer   bool
	newerCut   time.Time
	hasOlder   bool
	olderCut   time.Time
	hasMinSize bool
	minSize    int64
	hasMaxSize bool
	maxSize    int64
	sortBy     string // "name", "size", "mtime"
	desc       bool
	limit      int
	maxDepth   int
	kind       string // "file" (default), "dir", "all"
}

type listFileEntry struct {
	Path      string `json:"path"`
	Name      string `json:"name,omitempty"`
	IsDir     bool   `json:"isDir,omitempty"`
	SizeBytes int64  `json:"sizeBytes"`
	ModTime   string `json:"modTime"`
	modTime   time.Time
	lowerPath string
}

func parseListArgs(args []string, now time.Time) (*listOpts, error) {
	o := &listOpts{
		sortBy: "name",
		desc:   false,
		kind:   "file",
	}
	var pos []string
	endOpts := false
	dirSet := false
	sortSet := false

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
			case "--name", "-name":
				v, err := consumeFlagValue(args, &i, key, inlineVal, hasEq)
				if err != nil {
					return nil, err
				}
				if strings.TrimSpace(v) == "" {
					return nil, exitClassf(10, "%s pattern cannot be empty", key)
				}
				normPat := strings.ToLower(strings.ReplaceAll(v, `\`, `/`))
				if _, err := filepath.Match(normPat, "test"); err != nil {
					return nil, exitClassf(10, "invalid %s pattern %q: %v", key, v, err)
				}
				o.names = append(o.names, normPat)
				continue

			case "--newer", "-newer", "--since", "-since":
				v, err := consumeFlagValue(args, &i, key, inlineVal, hasEq)
				if err != nil {
					return nil, err
				}
				t, err := parseAgeOrTime(v, now)
				if err != nil {
					return nil, err
				}
				o.hasNewer = true
				o.newerCut = t
				continue

			case "--older", "-older", "--before", "-before":
				v, err := consumeFlagValue(args, &i, key, inlineVal, hasEq)
				if err != nil {
					return nil, err
				}
				t, err := parseAgeOrTime(v, now)
				if err != nil {
					return nil, err
				}
				o.hasOlder = true
				o.olderCut = t
				continue

			case "--min-size", "-min-size", "--larger", "-larger":
				v, err := consumeFlagValue(args, &i, key, inlineVal, hasEq)
				if err != nil {
					return nil, err
				}
				n, err := parseByteSize(v)
				if err != nil {
					return nil, err
				}
				o.hasMinSize = true
				o.minSize = n
				continue

			case "--max-size", "-max-size", "--smaller", "-smaller":
				v, err := consumeFlagValue(args, &i, key, inlineVal, hasEq)
				if err != nil {
					return nil, err
				}
				n, err := parseByteSize(v)
				if err != nil {
					return nil, err
				}
				o.hasMaxSize = true
				o.maxSize = n
				continue

			case "--dirs", "-dirs":
				if hasEq {
					return nil, exitClassf(10, "%s does not take a value", key)
				}
				o.kind = "dir"
				continue

			case "--type", "-type":
				v, err := consumeFlagValue(args, &i, key, inlineVal, hasEq)
				if err != nil {
					return nil, err
				}
				switch strings.ToLower(strings.TrimSpace(v)) {
				case "file", "files", "f":
					o.kind = "file"
				case "dir", "dirs", "folder", "folders", "d":
					o.kind = "dir"
				case "all", "any":
					o.kind = "all"
				default:
					return nil, exitClassf(10, "unknown --type value %q (use file, dir, or all)", v)
				}
				continue

			case "--sort", "-sort":
				v, err := consumeFlagValue(args, &i, key, inlineVal, hasEq)
				if err != nil {
					return nil, err
				}
				switch strings.ToLower(strings.TrimSpace(v)) {
				case "name", "path":
					o.sortBy = "name"
				case "size", "bytes":
					o.sortBy = "size"
				case "mtime", "time", "date", "age", "modified":
					o.sortBy = "mtime"
				default:
					return nil, exitClassf(10, "unknown --sort value %q (use name, size, or mtime)", v)
				}
				sortSet = true
				continue

			case "--asc", "-asc":
				if hasEq {
					return nil, exitClassf(10, "%s does not take a value", key)
				}
				if dirSet && o.desc {
					return nil, exitClassf(10, "cannot combine --asc and --desc")
				}
				o.desc = false
				dirSet = true
				continue

			case "--desc", "-desc", "--reverse", "-reverse":
				if hasEq {
					return nil, exitClassf(10, "%s does not take a value", key)
				}
				if dirSet && !o.desc {
					return nil, exitClassf(10, "cannot combine --asc and --desc")
				}
				o.desc = true
				dirSet = true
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

			case "--depth", "-depth", "--max-depth", "-max-depth":
				v, err := consumeFlagValue(args, &i, key, inlineVal, hasEq)
				if err != nil {
					return nil, err
				}
				n, err := strconv.Atoi(strings.TrimSpace(v))
				if err != nil || n < 0 {
					return nil, exitClassf(10, "%s expects a non-negative integer, not %q", key, v)
				}
				o.maxDepth = n
				continue
			}

			if strings.HasPrefix(tok, "-") {
				return nil, exitClassf(10, "list: unknown option %q", tok)
			}
		}
		pos = append(pos, tok)
	}

	if len(pos) == 0 {
		return nil, exitClassf(10, "list requires a folder, drive or share path: filedo list <path> [--name <glob>] [--newer <age>] [--min-size <size>] [--sort <name|size|mtime>] [--limit <N>]")
	}
	if len(pos) > 1 {
		return nil, exitClassf(10, "list takes one path, got extra argument %q", pos[1])
	}
	if o.hasMinSize && o.hasMaxSize && o.minSize > o.maxSize {
		return nil, exitClassf(10, "--min-size (%d B) cannot be larger than --max-size (%d B)", o.minSize, o.maxSize)
	}
	if sortSet && !dirSet {
		// Natural defaults: largest first for size, newest first for mtime, A-Z for name.
		o.desc = (o.sortBy == "size" || o.sortBy == "mtime")
	}
	o.target = pos[0]
	return o, nil
}

func matchListNamePatterns(patterns []string, baseName, relSlash string) bool {
	if len(patterns) == 0 {
		return true
	}
	lowBase := strings.ToLower(baseName)
	lowRel := strings.ToLower(relSlash)
	for _, p := range patterns {
		target := lowBase
		if strings.Contains(p, "/") {
			target = lowRel
		}
		if ok, _ := filepath.Match(p, target); ok {
			return true
		}
	}
	return false
}

func handleListCommand(args []string, hl *HistoryLogger) error {
	now := inspectNow()
	o, err := parseListArgs(args, now)
	target := ""
	if o != nil {
		target = o.target
	}
	hl.SetCommand("list", target, "list")
	beginRun(runActs, "list", target, append([]string{"list"}, args...))
	if isDryRun() {
		return refuseDryRunOnReadOnly("list", "listing files is read-only")
	}
	if perr := refusePlanOutUnsupported("list"); perr != nil {
		return perr
	}
	restoreModes, rmErr := applyPendingRunModes("list")
	if rmErr != nil {
		return rmErr
	}
	defer restoreModes()
	if err != nil {
		return err
	}
	return runList(o, hl)
}

func listEntryLess(a, b listFileEntry, sortBy string, desc bool) bool {
	var cmp int
	switch sortBy {
	case "size":
		switch {
		case a.SizeBytes < b.SizeBytes:
			cmp = -1
		case a.SizeBytes > b.SizeBytes:
			cmp = 1
		}
	case "mtime":
		switch {
		case a.modTime.Before(b.modTime):
			cmp = -1
		case a.modTime.After(b.modTime):
			cmp = 1
		}
	}
	if cmp == 0 {
		switch {
		case a.lowerPath < b.lowerPath:
			cmp = -1
		case a.lowerPath > b.lowerPath:
			cmp = 1
		case a.Path < b.Path:
			cmp = -1
		case a.Path > b.Path:
			cmp = 1
		}
		// Tie-break by name is always ascending unless sorting by name itself.
		if sortBy == "name" && desc {
			return cmp > 0
		}
		return cmp < 0
	}
	if desc {
		return cmp > 0
	}
	return cmp < 0
}

// listTopKHeap keeps the worst kept entry at index 0 so --limit scans stay bounded in RAM.
type listTopKHeap struct {
	items  []listFileEntry
	sortBy string
	desc   bool
}

func (h listTopKHeap) Len() int { return len(h.items) }
func (h listTopKHeap) Less(i, j int) bool {
	return listEntryLess(h.items[j], h.items[i], h.sortBy, h.desc)
}
func (h listTopKHeap) Swap(i, j int) { h.items[i], h.items[j] = h.items[j], h.items[i] }
func (h *listTopKHeap) Push(x any)   { h.items = append(h.items, x.(listFileEntry)) }
func (h *listTopKHeap) Pop() any {
	old := h.items
	n := len(old)
	item := old[n-1]
	h.items = old[:n-1]
	return item
}

func runList(o *listOpts, hl *HistoryLogger) error {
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
		return preRunError(fmt.Errorf("list: %q cannot be opened: %w", absRoot, err))
	}
	if !rootInfo.IsDir() {
		return exitClassf(10, "list expects a folder, drive or share; %q is a file", absRoot)
	}

	runStep("scan", fmt.Sprintf("Listing files in %s", absRoot))

	type rawUnreadable struct {
		path string
		err  error
	}
	var (
		mu             sync.Mutex
		matched        []listFileEntry
		matchedCount   int64
		matchedBytes   int64
		scannedFiles   int64
		scannedFolders int64
		rawUnreadables []rawUnreadable
		unreadable     []unreadableEntry
		causes         causeKeeper
	)
	var topK *listTopKHeap
	if o.limit > 0 {
		topK = &listTopKHeap{
			items:  make([]listFileEntry, 0, o.limit),
			sortBy: o.sortBy,
			desc:   o.desc,
		}
	}

	workers := workersForPaths(WorkloadMetadataWalk, absRoot)
	werr := walkDirParallel(workers, walkDirTask{dir: absRoot, rel: "", depth: 1}, inspectStopped, inspectReadDir, func(task walkDirTask, des []os.DirEntry, rerr error) ([]walkDirTask, error) {
		if rerr != nil {
			p := slashRel(task.rel)
			if p == "" {
				p = absRoot
			}
			mu.Lock()
			rawUnreadables = append(rawUnreadables, rawUnreadable{path: p, err: rerr})
			mu.Unlock()
			return nil, nil
		}

		var (
			subs         []walkDirTask
			localMatched []listFileEntry
			localUnr     []rawUnreadable
			localBytes   int64
			localScanned int64
			localFolders int64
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
				continue
			}
			if isInspectReparseLink(full, fi) {
				continue
			}
			if fi.IsDir() {
				localFolders++
				if o.maxDepth == 0 || task.depth < o.maxDepth {
					subs = append(subs, walkDirTask{dir: full, rel: itemRel, depth: task.depth + 1})
				}
				if o.kind != "file" && matchListNamePatterns(o.names, name, relS) {
					dmt := fi.ModTime()
					if (!o.hasNewer || !dmt.Before(o.newerCut)) && (!o.hasOlder || !dmt.After(o.olderCut)) {
						// Size filters apply to files only; a folder carries no size.
						localMatched = append(localMatched, listFileEntry{
							Path:      relS,
							Name:      name,
							IsDir:     true,
							ModTime:   dmt.Format(time.RFC3339),
							modTime:   dmt,
							lowerPath: strings.ToLower(relS),
						})
					}
				}
				continue
			}
			if o.kind == "dir" {
				continue
			}
			if !fi.Mode().IsRegular() {
				continue
			}
			localScanned++

			if !matchListNamePatterns(o.names, name, relS) {
				continue
			}
			sz := fi.Size()
			if o.hasMinSize && sz < o.minSize {
				continue
			}
			if o.hasMaxSize && sz > o.maxSize {
				continue
			}
			mt := fi.ModTime()
			if o.hasNewer && mt.Before(o.newerCut) {
				continue
			}
			if o.hasOlder && mt.After(o.olderCut) {
				continue
			}

			localBytes += sz
			localMatched = append(localMatched, listFileEntry{
				Path:      relS,
				SizeBytes: sz,
				ModTime:   mt.Format(time.RFC3339),
				modTime:   mt,
				lowerPath: strings.ToLower(relS),
			})
		}

		if localScanned > 0 || localFolders > 0 || len(localMatched) > 0 || len(localUnr) > 0 {
			mu.Lock()
			scannedFiles += localScanned
			scannedFolders += localFolders
			matchedCount += int64(len(localMatched))
			matchedBytes += localBytes
			rawUnreadables = append(rawUnreadables, localUnr...)
			if topK != nil {
				for _, entry := range localMatched {
					if topK.Len() < o.limit {
						heap.Push(topK, entry)
					} else if listEntryLess(entry, topK.items[0], o.sortBy, o.desc) {
						topK.items[0] = entry
						heap.Fix(topK, 0)
					}
				}
			} else {
				matched = append(matched, localMatched...)
			}
			mu.Unlock()
		}
		return subs, nil
	})
	if errors.Is(werr, errRunStopped) {
		fmt.Println("Stopped before completion.")
		return nil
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

	if topK != nil {
		matched = topK.items
	}
	sort.Slice(matched, func(i, j int) bool {
		return listEntryLess(matched[i], matched[j], o.sortBy, o.desc)
	})

	shown := matched
	truncated := o.limit > 0 && matchedCount > int64(len(shown))
	if shown == nil {
		shown = []listFileEntry{}
	}
	if unreadable == nil {
		unreadable = []unreadableEntry{}
	}
	incomplete := len(unreadable) > 0

	runNumber("matchedFiles", matchedCount)
	runNumber("matchedBytes", matchedBytes)
	runNumber("shownFiles", len(shown))
	runNumber("scannedFiles", scannedFiles)
	runNumber("scannedFolders", scannedFolders)
	runNumber("unreadableEntries", len(unreadable))
	listData := map[string]interface{}{
		"root":       absRoot,
		"type":       o.kind,
		"sort":       o.sortBy,
		"descending": o.desc,
		"limit":      o.limit,
		"truncated":  truncated,
		"incomplete": incomplete,
		"unreadable": unreadable,
	}
	if o.kind == "file" {
		listData["files"] = shown
	} else {
		// Folders and files share one list; folder entries carry isDir:true.
		listData["entries"] = shown
	}
	runSetData(listData)

	fmt.Printf("List: %s\n", absRoot)
	for _, f := range shown {
		if f.IsDir {
			fmt.Printf("  %10s  %s  %s\\\n", "<dir>", f.modTime.Format("2006-01-02 15:04:05"), f.Path)
			continue
		}
		fmt.Printf("  %10s  %s  %s\n", formatBytesShortInt64(f.SizeBytes), f.modTime.Format("2006-01-02 15:04:05"), f.Path)
	}
	if len(shown) == 0 {
		fmt.Println("  (no matching files)")
	}
	if incomplete {
		fmt.Printf("\nUnreadable (%d):\n", len(unreadable))
		for _, u := range unreadable {
			fmt.Printf("  %s (%s)\n", u.Path, u.Reason)
		}
	}
	suffix := ""
	if incomplete {
		suffix = fmt.Sprintf(" - INCOMPLETE (%d unreadable)", len(unreadable))
	}
	if truncated {
		fmt.Printf("\nShowing %d of %d matched file(s), total size %s%s\n",
			len(shown), matchedCount, formatBytesInt64(matchedBytes), suffix)
	} else {
		fmt.Printf("\nTotal: %d file(s), %s%s\n",
			matchedCount, formatBytesInt64(matchedBytes), suffix)
	}

	summary := fmt.Sprintf("Matched: %d file(s), %s", matchedCount, formatBytesInt64(matchedBytes))
	if incomplete {
		summary += fmt.Sprintf(" (incomplete: %d unreadable)", len(unreadable))
	}
	runSummary(summary)

	if incomplete {
		return causes.classify(fmt.Errorf("list incomplete: %d folder(s) or entry(ies) could not be opened", len(unreadable)))
	}
	return nil
}

// Keep unused import check satisfied if os is only referenced indirectly via seams.
var _ = os.ErrNotExist
