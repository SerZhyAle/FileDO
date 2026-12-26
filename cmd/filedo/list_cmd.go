//go:build windows

package main

import (
	"bufio"
	"errors"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"sort"
	"strconv"
	"strings"
	"sync"
	"sync/atomic"
	"syscall"
	"time"

	"filedo/fsx"
	"filedo/inspectrule"
)

// Read-only file listing with name, age, size filters, sorting and limits (FILEDO-0298):
//
//	filedo list (<folder|drive|share>.. | --items-from <file>) [--name <glob>] [--newer <dur|date>] [--older <dur|date>]
//	            [--min-size <size>] [--max-size <size>] [--sort <name|size|mtime>]
//	            [--asc|--desc] [--limit <N>] [--depth <N>] [--exclude-dir <glob>] [--exclude-file <glob>]
//	            [--keep-dir <glob>] [--links] [--exclude-hidden] [--full-walk] [--json] [nohist]

type listOpts struct {
	target     string
	targets    []string // every folder, when the answer is one over many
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
	excludes   *copyExcludeFilter
	fullWalk   bool // --full-walk: never ask the index
	links      bool // --links: name the links too, without entering them
	noHidden   bool // --exclude-hidden: leave out what carries the Hidden attribute
}

type listFileEntry = inspectrule.Entry

func (o *listOpts) bounds() inspectrule.Bounds {
	return inspectrule.Bounds{
		HasMinSize: o.hasMinSize, MinSize: o.minSize,
		HasMaxSize: o.hasMaxSize, MaxSize: o.maxSize,
		HasNewer: o.hasNewer, NewerCut: o.newerCut,
		HasOlder: o.hasOlder, OlderCut: o.olderCut,
	}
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
			case "--full-walk":
				if hasEq {
					return nil, exitClassf(10, "%s does not take a value", key)
				}
				o.fullWalk = true
				continue

			case "--exclude-hidden", "-exclude-hidden":
				if hasEq {
					return nil, exitClassf(10, "%s does not take a value", key)
				}
				o.noHidden = true
				continue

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

			case "--exclude-dir", "-exclude-dir", "--exclude-file", "-exclude-file":
				v, err := consumeFlagValue(args, &i, key, inlineVal, hasEq)
				if err != nil {
					return nil, err
				}
				if o.excludes == nil {
					o.excludes = newCopyExcludeFilter()
				}
				if strings.HasSuffix(key, "dir") {
					err = o.excludes.addDir("--exclude-dir", v)
				} else {
					err = o.excludes.addFile("--exclude-file", v)
				}
				if err != nil {
					return nil, err
				}
				continue

			case "--keep-dir", "-keep-dir":
				v, err := consumeFlagValue(args, &i, key, inlineVal, hasEq)
				if err != nil {
					return nil, err
				}
				if o.excludes == nil {
					o.excludes = newCopyExcludeFilter()
				}
				if err := o.excludes.addKeepDir("--keep-dir", v); err != nil {
					return nil, err
				}
				continue

			case "--links", "-links":
				if hasEq {
					return nil, exitClassf(10, "%s does not take a value", key)
				}
				o.links = true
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
				return nil, exitClassf(10, "unknown option %q for list", tok)
			}
		}
		pos = append(pos, tok)
	}

	if len(pos) == 0 {
		return nil, exitClassf(10, "list requires a folder, drive or share path: filedo list <path> [--name <glob>] [--newer <age>] [--min-size <size>] [--sort <name|size|mtime>] [--limit <N>]")
	}
	if o.hasMinSize && o.hasMaxSize && o.minSize > o.maxSize {
		return nil, exitClassf(10, "--min-size (%d B) cannot be larger than --max-size (%d B)", o.minSize, o.maxSize)
	}
	if sortSet && !dirSet {
		// Natural defaults: largest first for size, newest first for mtime, A-Z for name.
		o.desc = (o.sortBy == "size" || o.sortBy == "mtime")
	}
	o.target = pos[0]
	if len(pos) > 1 {
		o.targets = pos
	}
	return o, nil
}

// handleListCommand lists one folder, or many: with fromItems the paths come
// from a list file, and the answer has the shape for many even for one line.
func handleListCommand(args []string, fromItems bool, hl *HistoryLogger) error {
	now := inspectNow()
	o, err := parseListArgs(args, now)
	target := ""
	if o != nil {
		target = o.target
		if fromItems && o.targets == nil {
			o.targets = []string{o.target}
		}
		if len(o.targets) > 1 {
			target = fmt.Sprintf("%s +%d", o.target, len(o.targets)-1)
		}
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

// rawUnreadable is one folder or entry a walk could not open. The error is kept
// whole: the exit class comes from its Windows code.
type rawUnreadable struct {
	path string
	err  error
}

// reportUnreadable puts the unreadable entries in their output order, records
// each and keeps its error for the exit class.
func reportUnreadable(raw []rawUnreadable, causes *causeKeeper) []unreadableEntry {
	sort.Slice(raw, func(i, j int) bool {
		li, lj := strings.ToLower(raw[i].path), strings.ToLower(raw[j].path)
		if li != lj {
			return li < lj
		}
		return raw[i].path < raw[j].path
	})
	unreadable := []unreadableEntry{}
	for _, u := range raw {
		reason := u.err.Error()
		unreadable = append(unreadable, unreadableEntry{Path: u.path, Reason: reason})
		runItem("unreadable", u.path, reason)
		causes.keep(u.err)
	}
	return unreadable
}

// listResult is what a gather hands to reportList; shown is in no order yet.
type listResult struct {
	shown          []listFileEntry
	matchedCount   int64
	matchedBytes   int64
	scannedFiles   int64
	scannedFolders int64
	skippedLinks   *int64 // links met and not listed; nil when the service does not say
	unreadable     []rawUnreadable
	index          *indexSource // nil after a walk
}

func runList(o *listOpts, hl *HistoryLogger) error {
	if inspectStopped() {
		fmt.Println("Stopped before starting.")
		return nil
	}
	if o.targets != nil {
		return runListMany(o)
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

	res, err := gatherListQuickest(o, absRoot)
	if errors.Is(err, errRunStopped) {
		fmt.Println("Stopped before completion.")
		return nil
	}
	return reportList(o, absRoot, res)
}

// listHeadStart is how long a walk may take before the index is asked as well;
// 0 asks the index first and walks only without its answer.
var listHeadStart = 2 * time.Millisecond

// listWide is the number of folders after which a walk is known to take longer
// than the index, so that the rest of the head start is not waited for.
const listWide = 40

// listIndexAlone is how long the walk then rests for the index: side by side the
// two slow each other down, and an index that is not busy answers in this time.
const listIndexAlone = 30 * time.Millisecond

// gatherListQuickest takes the walk or the answer of the index, whichever is
// there first. A small folder is read faster than the service can be asked, and
// an answer that has to wait for a busy disk journal took up to 1.6 s
// (FILEDO-1175). Only a long tree gains from the index, and it gets it.
func gatherListQuickest(o *listOpts, absRoot string) (*listResult, error) {
	if listHeadStart <= 0 || !indexCanList(o) {
		if res := gatherListFromIndex(o, absRoot); res != nil {
			return res, nil
		}
		return gatherList(o, absRoot)
	}
	type gathered struct {
		res *listResult
		err error
	}
	walk := &listWalk{wide: make(chan struct{})}
	walk.exact.Store(true) // as the index: it knows the size of a file that is still written
	walked, answered := make(chan gathered, 1), make(chan *listResult, 1)
	go func() {
		res, err := walk.gather(o, absRoot)
		walked <- gathered{res, err}
	}()
	select {
	case w := <-walked:
		return w.res, w.err
	case <-walk.wide:
	case <-time.After(listHeadStart):
	}
	goOn := walk.rest()
	defer goOn()
	go func() { answered <- gatherListFromIndex(o, absRoot) }()
	alone := time.After(listIndexAlone)
	for {
		select {
		case w := <-walked:
			return w.res, w.err
		case <-alone:
			goOn()
		case res := <-answered:
			if res != nil {
				walk.abandoned.Store(true)
				return res, nil
			}
			answered = nil
			walk.exact.Store(false)
			goOn()
		}
	}
}

// listWalk steers a walk from outside while it runs.
type listWalk struct {
	abandoned atomic.Bool // nobody waits for it any more
	exact     atomic.Bool // ask every file itself, not only its folder
	resting   atomic.Pointer[chan struct{}]
	folders   atomic.Int64
	wide      chan struct{} // closed when the walk has listWide folders before it; may be nil
}

func (w *listWalk) found(folders int) {
	n := int64(folders)
	if now := w.folders.Add(n); w.wide != nil && now >= listWide && now-n < listWide {
		close(w.wide)
	}
}

// rest makes the walk wait at its next step until the returned function is called.
func (w *listWalk) rest() (goOn func()) {
	end := make(chan struct{})
	w.resting.Store(&end)
	return sync.OnceFunc(func() {
		w.resting.Store(nil)
		close(end)
	})
}

func (w *listWalk) stopped() bool {
	if end := w.resting.Load(); end != nil {
		<-*end
	}
	return w.abandoned.Load() || inspectStopped()
}

// exactly asks the entry itself for what its folder has said about it. Only an
// entry that the answer names is worth this: it opens the file.
func (w *listWalk) exactly(full string, fi os.FileInfo) (os.FileInfo, error) {
	if w.exact.Load() {
		return inspectLstat(full)
	}
	return fi, nil
}

// gatherList walks absRoot; its only error is errRunStopped.
func gatherList(o *listOpts, absRoot string) (*listResult, error) {
	return (&listWalk{}).gather(o, absRoot)
}

func (w *listWalk) gather(o *listOpts, absRoot string) (*listResult, error) {
	var (
		mu             sync.Mutex
		matchedCount   int64
		matchedBytes   int64
		scannedFiles   int64
		scannedFolders int64
		skippedLinks   int64
		rawUnreadables []rawUnreadable
	)
	top := inspectrule.NewTopN(o.limit, o.sortBy, o.desc)
	bounds := o.bounds()

	workers := workersForPaths(WorkloadMetadataWalk, absRoot)
	werr := walkDirParallel(workers, walkDirTask{dir: absRoot, rel: "", depth: 1}, w.stopped, inspectReadDir, func(task walkDirTask, des []os.DirEntry, rerr error) ([]walkDirTask, error) {
		if rerr != nil {
			if leaveOutWindowsOwn(absRoot, task.dir) {
				return nil, nil
			}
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
			localLinks   int64
		)
		for _, de := range des {
			if w.stopped() {
				return nil, errRunStopped
			}
			name := de.Name()
			full := fsx.Child(task.dir, name)
			itemRel := name
			if task.rel != "" {
				itemRel = filepath.Join(task.rel, name)
			}
			relS := slashRel(itemRel)

			unread := func(err error) { localUnr = append(localUnr, rawUnreadable{path: relS, err: err}) }
			fi, lerr := inspectEntryInfo(de)
			if lerr != nil {
				unread(lerr)
				continue
			}
			// Before anything else: a hidden link is not counted and a hidden
			// folder is not entered. The named root is never judged.
			if o.noHidden && hiddenEntry(fi) {
				continue
			}
			kind := listedKind(full, fi)
			if kind == inspectrule.Skipped {
				if !o.links {
					localLinks++
					continue
				}
				if inspectrule.MatchName(o.names, name, relS) {
					if fi, lerr = w.exactly(full, fi); lerr != nil {
						unread(lerr)
						continue
					}
				}
				e := listedLink(full, relS, name, fi)
				wanted, excluded := inspectrule.WantsFiles(o.kind), o.excludes.matchesFile(name, relS)
				if e.IsDir {
					wanted, excluded = inspectrule.WantsFolders(o.kind), o.excludes.matchesDir(name, relS)
				}
				if wanted && !excluded && inspectrule.MatchName(o.names, name, relS) && bounds.TimeFits(e.ModAt) &&
					(e.IsDir || bounds.SizeFits(e.SizeBytes)) {
					localMatched = append(localMatched, e)
				}
				continue
			}
			if fi.IsDir() {
				if o.excludes.matchesDir(name, relS) {
					continue
				}
				localFolders++
				if inspectrule.ListDescends(task.depth, o.maxDepth) {
					subs = append(subs, walkDirTask{dir: full, rel: itemRel, depth: task.depth + 1})
				}
				if inspectrule.WantsFolders(o.kind) && inspectrule.MatchName(o.names, name, relS) {
					if fi, lerr = w.exactly(full, fi); lerr != nil {
						unread(lerr)
						continue
					}
					dmt := fi.ModTime()
					if bounds.TimeFits(dmt) {
						localMatched = append(localMatched, listFileEntry{
							Path:      relS,
							Name:      name,
							IsDir:     true,
							ModTime:   dmt.Format(time.RFC3339Nano),
							ModAt:     dmt,
							LowerPath: strings.ToLower(relS),
						})
					}
				}
				continue
			}
			if !inspectrule.WantsFiles(o.kind) {
				continue
			}
			if kind != inspectrule.File {
				continue
			}
			if o.excludes.matchesFile(name, relS) {
				continue
			}
			localScanned++

			if !inspectrule.MatchName(o.names, name, relS) {
				continue
			}
			if fi, lerr = w.exactly(full, fi); lerr != nil {
				unread(lerr)
				continue
			}
			sz := fi.Size()
			mt := fi.ModTime()
			if !bounds.SizeFits(sz) || !bounds.TimeFits(mt) {
				continue
			}

			localBytes += sz
			localMatched = append(localMatched, listFileEntry{
				Path:      relS,
				SizeBytes: sz,
				ModTime:   mt.Format(time.RFC3339Nano),
				ModAt:     mt,
				LowerPath: strings.ToLower(relS),
			})
		}

		if localScanned > 0 || localFolders > 0 || localLinks > 0 || len(localMatched) > 0 || len(localUnr) > 0 {
			mu.Lock()
			scannedFiles += localScanned
			scannedFolders += localFolders
			skippedLinks += localLinks
			matchedCount += int64(len(localMatched))
			matchedBytes += localBytes
			rawUnreadables = append(rawUnreadables, localUnr...)
			for _, entry := range localMatched {
				top.Offer(entry)
			}
			mu.Unlock()
		}
		w.found(len(subs))
		return subs, nil
	})
	if errors.Is(werr, errRunStopped) {
		return nil, errRunStopped
	}
	return &listResult{
		shown:          top.Items(),
		matchedCount:   matchedCount,
		matchedBytes:   matchedBytes,
		scannedFiles:   scannedFiles,
		scannedFolders: scannedFolders,
		skippedLinks:   &skippedLinks,
		unreadable:     rawUnreadables,
	}, nil
}

// hiddenEntry is what the usual shell listing leaves out unless it is forced: the
// Hidden attribute alone, not System and not a leading dot.
func hiddenEntry(fi os.FileInfo) bool {
	d, ok := fi.Sys().(*syscall.Win32FileAttributeData)
	return ok && d.FileAttributes&syscall.FILE_ATTRIBUTE_HIDDEN != 0
}

// listedLink is the entry of a link itself: its own time, no size, and where it
// leads as far as the link says.
func listedLink(full, rel, name string, fi os.FileInfo) listFileEntry {
	at := fi.ModTime()
	e := listFileEntry{Path: rel, ModTime: at.Format(time.RFC3339Nano), ModAt: at, LowerPath: strings.ToLower(rel), Link: "other"}
	attributes := uint32(0)
	if d, ok := fi.Sys().(*syscall.Win32FileAttributeData); ok {
		attributes = d.FileAttributes
	}
	if e.IsDir = attributes&syscall.FILE_ATTRIBUTE_DIRECTORY != 0; e.IsDir {
		e.Name = name
	}
	if target, err := os.Readlink(full); err == nil {
		e.Target = target
		e.Link = "junction"
		if fi.Mode()&os.ModeSymlink != 0 {
			e.Link = "symlink"
		}
	}
	return e
}

// reportList orders, records and prints a gathered listing.
func reportList(o *listOpts, absRoot string, res *listResult) error {
	var causes causeKeeper
	unreadable := reportUnreadable(res.unreadable, &causes)
	sort.Slice(res.shown, func(i, j int) bool {
		return inspectrule.Less(res.shown[i], res.shown[j], o.sortBy, o.desc)
	})
	listData := map[string]interface{}{"root": absRoot}
	setAnsweredBy(listData, res.index)
	return publishList(o, absRoot, res, unreadable, &causes, listData)
}

// publishList records and prints an ordered listing; listData holds what it says
// about the folder or folders themselves.
func publishList(o *listOpts, title string, res *listResult, unreadable []unreadableEntry, causes *causeKeeper, listData map[string]interface{}) error {
	matchedCount, matchedBytes := res.matchedCount, res.matchedBytes
	scannedFiles, scannedFolders := res.scannedFiles, res.scannedFolders
	shown := res.shown
	truncated := o.limit > 0 && matchedCount > int64(len(shown))
	if shown == nil {
		shown = []listFileEntry{}
	}
	incomplete := len(unreadable) > 0

	runNumber("matchedFiles", matchedCount)
	runNumber("matchedBytes", matchedBytes)
	runNumber("shownFiles", len(shown))
	runNumber("scannedFiles", scannedFiles)
	runNumber("scannedFolders", scannedFolders)
	runNumber("unreadableEntries", len(unreadable))
	if res.skippedLinks != nil {
		runNumber("skippedLinks", *res.skippedLinks)
	}
	listData["type"] = o.kind
	listData["sort"] = o.sortBy
	listData["descending"] = o.desc
	listData["limit"] = o.limit
	listData["truncated"] = truncated
	listData["incomplete"] = incomplete
	listData["unreadable"] = unreadable
	if o.kind == "file" {
		listData["files"] = shown
	} else {
		// Folders and files share one list; folder entries carry isDir:true.
		listData["entries"] = shown
	}
	runSetData(listData)
	if !jsonOutputMode {
		printList(title, res, unreadable, truncated)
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

// longText takes the long lists of an answer for a person: one write per line is
// a large share of their time (FILEDO-1096). The caller flushes it before
// anything else is printed. With --json nobody would see it.
func longText() *bufio.Writer {
	if jsonOutputMode {
		return bufio.NewWriter(io.Discard)
	}
	return bufio.NewWriterSize(os.Stdout, 64<<10)
}

// printList is the listing for a person. With --json nobody would see it, and
// for a long listing it costs as much as the answer itself.
func printList(title string, res *listResult, unreadable []unreadableEntry, truncated bool) {
	shown, matchedCount, matchedBytes := res.shown, res.matchedCount, res.matchedBytes
	incomplete := len(unreadable) > 0
	fmt.Printf("List: %s\n", title)
	lines := longText()
	for _, f := range shown {
		if f.Root != "" {
			f.Path = fsx.Under(f.Root, f.Path)
		}
		if f.Link != "" {
			fmt.Fprintf(lines, "  %10s  %s  %s -> %s\n", "<link>", f.ModAt.Format("2006-01-02 15:04:05"), f.Path, f.Target)
			continue
		}
		if f.IsDir {
			fmt.Fprintf(lines, "  %10s  %s  %s\\\n", "<dir>", f.ModAt.Format("2006-01-02 15:04:05"), f.Path)
			continue
		}
		fmt.Fprintf(lines, "  %10s  %s  %s\n", formatBytesShortInt64(f.SizeBytes), f.ModAt.Format("2006-01-02 15:04:05"), f.Path)
	}
	_ = lines.Flush()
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
	if res.skippedLinks != nil && *res.skippedLinks > 0 {
		fmt.Printf("Not listed: %d link(s) to other folders or files; --links names them\n", *res.skippedLinks)
	}
	printAnsweredBy(res.index)
}

// Keep unused import check satisfied if os is only referenced indirectly via seams.
var _ = os.ErrNotExist
