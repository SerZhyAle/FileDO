package main

import (
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"sort"
	"strings"
	"syscall"
	"time"

	"golang.org/x/sys/windows"

	"filedo/fsx"
)

// Many sources into one destination for the copy family (FILEDO-0413).
//
// `filedo copy <src>.. <dst>` and `filedo copy --items-from <file> <dst>` put
// every item into the destination folder under its own name - what F5 on a
// selection in a file manager does. One process, one event stream, one undo
// run (the parent of the items' own runs, the `from`/`chain` mechanism), and a
// stop continues with --resume: the list checkpoint remembers the finished
// items, and the item that was cut keeps its own byte-level resume.

const copyManyCheckpointKind = "copymany"

// copyManySaveEvery spaces the list checkpoint's durable writes.
const copyManySaveEvery = 500 * time.Millisecond

type copyManyCheckpoint struct {
	checkpointEnvelope
	Verb        string `json:"verb"`
	Destination string `json:"destination"`
	Items       int    `json:"items"`
	Done        []int  `json:"done"`
}

type copyManyItem struct {
	src     string
	target  string
	refused string
}

// copyManyCountKeys are the per-file counters every item run of a many-source
// copy writes into the run's numbers for its own item (the copy summary in
// copy_guard.go, the exclude tracker, the folder-date pass). The call's own
// answer must sum them across the items, or it names the last item's counts
// (FILEDO-0809).
var copyManyCountKeys = []string{
	"copiedFiles", "copiedBytes", "replacedFiles", "renamedFiles", "skippedOlderFiles", "skippedTieFiles", "alreadyThereFiles", "keptFiles", "uncheckedFiles",
	"failedFiles", "damagedSkippedFiles", "nameCollisions", "notRegularFiles",
	"resumedFiles", "verifiedFiles", "verifyFailedFiles",
	"movedFiles", "movedBytes", // a pair manifest moves through the same aggregate (FILEDO-1606)
	"excludedEntries", "excludedDirs", "excludedFiles",
	"folderDatesSet", "folderDatesFailed",
	"plannedFiles", "plannedCopyFiles", "plannedReplaceFiles", "plannedRenameFiles", "plannedDirs",
	"plannedBytes", "plannedTransferBytes", "conflicts", "skippedFiles", "unreadableFiles",
}

// copyManyCounts is the aggregate of those counters across the items of one
// many-source copy. A key is present only when at least one item reported it,
// so a counter no item wrote stays absent - not reported, never zero
// (CLI-EVENT-STREAM rule 16).
type copyManyCounts map[string]int64

// manyNumbersLocked is the numbers map runNumber writes to right now (the
// caller holds currentRun.mu): the active batch line's, or the run's own.
func manyNumbersLocked() map[string]interface{} {
	if currentRun.line != nil {
		return currentRun.line.numbers
	}
	return currentRun.numbers
}

func manyDataLocked() map[string]interface{} {
	if currentRun.line != nil {
		return currentRun.line.data
	}
	return currentRun.data
}

// takeCopyManyDryData folds one item's dry-run preview and undo feasibility
// out of the active data map so a many-source dry run reports all planned
// paths instead of only the last item (FILEDO-1436).
func takeCopyManyDryData(preview *dryRunPreviewCollector, undoFeasible *bool, undoStorage, undoReason *string) {
	currentRun.mu.Lock()
	defer currentRun.mu.Unlock()
	m := manyDataLocked()
	if m == nil {
		return
	}
	if items, ok := m["preview"].([]dryRunPreviewItem); ok {
		for _, it := range items {
			if len(preview.items) >= maxDryRunPreviewItems {
				break
			}
			preview.items = append(preview.items, it)
		}
	}
	if n, ok := asInt64(m["previewTotal"]); ok {
		preview.total += int(n)
	}
	if f, ok := m["undoFeasible"].(bool); ok && !f {
		*undoFeasible = false
		if r, ok := m["undoReason"].(string); ok && r != "" && *undoReason == "" {
			*undoReason = r
		}
	}
	if s, ok := m["undoStorage"].(string); ok && s == "recycle-bin" && *undoFeasible {
		*undoStorage = "recycle-bin"
	}
	delete(m, "source")
	delete(m, "preview")
	delete(m, "previewTotal")
	delete(m, "previewTruncated")
	delete(m, "undoReason")
}

// clearCopyManyCounts removes the tracked counters from the active numbers
// map, so the next item's writes start from a clean map and what it leaves
// behind is its own contribution.
func clearCopyManyCounts() {
	currentRun.mu.Lock()
	defer currentRun.mu.Unlock()
	m := manyNumbersLocked()
	for _, k := range copyManyCountKeys {
		delete(m, k)
	}
}

// take folds the counters the finished item's run left in the numbers map
// into the aggregate and clears them, so no item is counted twice.
func (c copyManyCounts) take() {
	currentRun.mu.Lock()
	defer currentRun.mu.Unlock()
	m := manyNumbersLocked()
	for _, k := range copyManyCountKeys {
		if n, ok := asInt64(m[k]); ok {
			c[k] += n
			delete(m, k)
		}
	}
}

// publish writes the aggregate back as the call's counters.
func (c copyManyCounts) publish() {
	for _, k := range copyManyCountKeys {
		if n, ok := c[k]; ok {
			runNumber(k, n)
		}
	}
}

// splitCopyPositionals cuts the copy words into the leading paths and the
// options after them. The bare words a copy takes (replace, rename, nohist)
// start the options as a dash does.
func splitCopyPositionals(rest []string) (pos, extras []string) {
	for i, a := range rest {
		low := strings.ToLower(a)
		if strings.HasPrefix(a, "-") || low == copyReplaceWord || low == copyRenameWord || low == "nohist" || low == "no_history" {
			return rest[:i], rest[i:]
		}
	}
	return rest, nil
}

// expandCopyMasks replaces each source with * or ? in its name by what it
// matches, as move and delete do; the last path is the destination. used is
// whether there was one: then even a single match goes into the destination
// folder under its own name.
func expandCopyMasks(verb string, pos []string) (paths []string, used bool, err error) {
	if len(pos) < 2 {
		return pos, false, nil
	}
	sources, dst := pos[:len(pos)-1], pos[len(pos)-1]
	for _, s := range sources {
		norm := s
		if fsx.HasMask(s) {
			if norm, err = normalizeInspectTarget(s); err != nil {
				return nil, false, err
			}
		}
		if !fsx.HasMask(norm) {
			paths = append(paths, s)
			continue
		}
		matched, gerr := fsx.Glob(norm)
		if gerr != nil {
			return nil, false, exitClassf(10, "invalid pattern %q: %v", s, gerr)
		}
		if len(matched) == 0 {
			return nil, false, exitClassf(11, "no files matched pattern %q", s)
		}
		sort.Strings(matched)
		paths, used = append(paths, matched...), true
	}
	if used && fsx.HasMask(dst) {
		return nil, false, exitClassf(10, "%s: the destination %q is a folder and takes no * or ?", verb, dst)
	}
	return append(paths, dst), used, nil
}

// wantsManySourceCopy decides the form: a list file always means "items into
// the folder"; on the command line, three or more paths do. Two paths keep the
// classic `copy <src> <dst>` meaning untouched.
func wantsManySourceCopy(listUsed bool, pos []string) bool {
	if listUsed {
		return len(pos) >= 2
	}
	return len(pos) >= 3
}

// copyBatch is the files of a list that are copied in one undo run. One run per
// file writes its journal to the disk for each of them, which costs more than a
// small file (FILEDO-1203).
type copyBatch struct {
	items []copyManyItem
	taken map[string]bool // the targets in use, lower case
	done  map[int]bool    // by place in items: copied, or nothing to do
	bad   int             // the item that ended the run, or -1

	onlyNew bool // no policy was asked for: none of the targets exists
}

func (b *copyBatch) fail(pl plannedCopyReplace) {
	if b != nil {
		b.bad = pl.item
	}
}

// copyManyFiles copies the plain files among the pending items (places in items)
// in as few undo runs as it can, and returns those that are finished. Whatever it
// leaves out - a folder, a link, a file that failed - is for a run of its own.
func copyManyFiles(verb, dst string, policy ConflictPolicy, onlyNew bool, items []copyManyItem, pending []int, take func()) map[int]bool {
	finished := map[int]bool{}
	sources := make(map[string]bool, len(pending))
	for _, i := range pending {
		sources[strings.ToLower(items[i].src)] = true
	}
	for _, i := range pending {
		if sources[strings.ToLower(items[i].target)] {
			return finished // one item writes what another one reads: their order counts
		}
	}
	base := ""
	for _, i := range pending {
		dir := filepath.Dir(items[i].src)
		if info, err := os.Stat(dir); err == nil && info.IsDir() {
			base = dir
			break
		}
	}
	for base != "" && len(pending) > 1 && !runStopRequested() {
		b := &copyBatch{taken: map[string]bool{}, done: map[int]bool{}, bad: -1, onlyNew: onlyNew}
		for _, i := range pending {
			b.items = append(b.items, items[i])
		}
		err := runPolicyCopy(verb, base, dst, policy, copyAllowPermanent, b)
		take()
		var left []int
		for n, i := range pending {
			if b.done[n] {
				finished[i] = true
			} else if n != b.bad {
				left = append(left, i)
			}
		}
		if err == nil || b.bad < 0 {
			break
		}
		pending = left
	}
	return finished
}

// copyManySmall is the largest file copied together with others when nothing is
// to be replaced; a larger one keeps its own progress and its resumable part.
var copyManySmall int64 = 4 << 20

func isSmallNewCopy(it copyManyItem) bool {
	src, err := os.Lstat(it.src)
	if err != nil || !src.Mode().IsRegular() || src.Size() > copyManySmall {
		return false
	}
	// Windows itself carries an encrypted or a sparse file over.
	if d, ok := src.Sys().(*syscall.Win32FileAttributeData); !ok || d.FileAttributes&(windows.FILE_ATTRIBUTE_ENCRYPTED|windows.FILE_ATTRIBUTE_SPARSE_FILE|windows.FILE_ATTRIBUTE_OFFLINE) != 0 {
		return false
	}
	_, err = os.Lstat(it.target)
	return errors.Is(err, os.ErrNotExist)
}

func planCopyMany(sources []string, dst string) []copyManyItem {
	return planCopyManyTree(sources, dst, "")
}

// resolveKeepTreeBase decides the root kept relative paths are measured from
// (FILEDO-0751). An explicit --base-root must name a folder; without one the
// longest common parent of the sources is inferred, and sources spanning
// several roots without an explicit base are refused as a usage error.
func resolveKeepTreeBase(verb string, sources []string) (string, error) {
	if copyBaseRoot != "" {
		abs, err := fsx.Abs(filepath.Clean(copyBaseRoot))
		if err != nil {
			return "", exitClassf(10, "%s --base-root %q cannot be resolved: %v", verb, copyBaseRoot, err)
		}
		if info, err := os.Stat(abs); err != nil || !info.IsDir() {
			return "", exitClassf(10, "%s --base-root %q is not a folder; give the folder the kept paths are measured from", verb, abs)
		}
		return abs, nil
	}
	abs := make([]string, 0, len(sources))
	for _, s := range sources {
		a, err := fsx.Abs(filepath.Clean(s))
		if err != nil {
			continue
		}
		abs = append(abs, a)
	}
	if base := longestCommonDir(abs); base != "" {
		return base, nil
	}
	return "", exitClassf(10, "%s --keep-tree: the sources share no common folder; give --base-root <dir> to name the root the kept paths are measured from", verb)
}

// longestCommonDir is the deepest folder holding every path, or "" when the
// paths span several roots. Comparison is case-insensitive, as the targets
// are Windows paths.
func longestCommonDir(paths []string) string {
	if len(paths) == 0 {
		return ""
	}
	split := func(p string) []string {
		vol := filepath.VolumeName(p)
		rest := strings.TrimPrefix(p, vol)
		parts := strings.Split(filepath.Clean(rest), string(filepath.Separator))
		return append([]string{strings.ToLower(vol)}, parts...)
	}
	common := split(paths[0])
	for _, p := range paths[1:] {
		parts := split(p)
		n := len(common)
		if len(parts) < n {
			n = len(parts)
		}
		k := 0
		for k < n && strings.EqualFold(common[k], parts[k]) {
			k++
		}
		common = common[:k]
		if len(common) == 0 {
			return ""
		}
	}
	if len(common) == 2 && common[1] == "" {
		return common[0] + string(filepath.Separator)
	}
	base := ""
	if len(common) >= 2 && common[1] == "" {
		base = common[0] + string(filepath.Separator) + filepath.Join(common[2:]...)
	} else {
		base = filepath.Join(common...)
	}
	if base == "" || base == "." {
		return ""
	}
	if info, err := os.Stat(base); err != nil || !info.IsDir() {
		return filepath.Dir(base)
	}
	return base
}

// reparseAncestorUnder reports whether any directory strictly between treeBase
// and src is a symlink, junction or volume mount point (FILEDO-0751). Checking
// only the leaf lets a file inside a linked folder escape the base root.
func reparseAncestorUnder(treeBase, src string) (dir, kind string, found bool) {
	baseClean := filepath.Clean(treeBase)
	cur := filepath.Dir(filepath.Clean(src))
	for {
		if strings.EqualFold(cur, baseClean) {
			return "", "", false
		}
		rel, err := filepath.Rel(baseClean, cur)
		if err != nil || rel == ".." || strings.HasPrefix(rel, ".."+string(filepath.Separator)) {
			return "", "", false
		}
		if fi, lerr := os.Lstat(cur); lerr == nil && fi.Mode()&os.ModeSymlink != 0 {
			return cur, "a symbolic link", true
		}
		if k, isLink := copySourceRootLink(cur); isLink {
			return cur, k, true
		}
		parent := filepath.Dir(cur)
		if parent == cur {
			return "", "", false
		}
		cur = parent
	}
}

// planCopyManyTree maps every source onto its target. Without a base root it
// is the flat mapping (each item lands under its own name); with one, each
// item recreates its path relative to the base under the destination.
// Unsafe items are refused one by one with the cause named: sources outside
// the base, escaping relative paths, links (never followed), and collisions
// of two items on one target.
func planCopyManyTree(sources []string, dst, treeBase string) []copyManyItem {
	items := make([]copyManyItem, 0, len(sources))
	taken := make(map[string]int, len(sources))
	refuse := func(it copyManyItem, reason string) []copyManyItem {
		it.refused = reason
		return append(items, it)
	}
	for _, s := range sources {
		src := filepath.Clean(s)
		if abs, err := fsx.Abs(src); err == nil {
			src = abs
		}
		it := copyManyItem{src: src}
		base := filepath.Base(src)
		if base == "" || base == "." || base == string(filepath.Separator) || strings.HasSuffix(src, string(filepath.Separator)) || filepath.VolumeName(src)+string(filepath.Separator) == src {
			items = refuse(it, "a drive root is not copied as one item into a folder; copy it on its own: filedo copy <drive> <dst>")
			continue
		}
		if treeBase == "" {
			it.target = filepath.Join(dst, base)
		} else {
			rel, rerr := filepath.Rel(treeBase, src)
			if rerr != nil || rel == ".." || strings.HasPrefix(rel, ".."+string(filepath.Separator)) || filepath.IsAbs(rel) {
				items = refuse(it, fmt.Sprintf("lies outside the base root %s; give a source inside it or another --base-root", treeBase))
				continue
			}
			if fi, lerr := os.Lstat(src); lerr == nil && fi.Mode()&os.ModeSymlink != 0 {
				items = refuse(it, "is a link; links are not followed - give the target itself")
				continue
			}
			if kind, isLink := copySourceRootLink(src); isLink {
				items = refuse(it, fmt.Sprintf("is %s; links are not followed - give the target folder itself", kind))
				continue
			}
			if anc, kind, isLink := reparseAncestorUnder(treeBase, src); isLink {
				items = refuse(it, fmt.Sprintf("lies behind %s (%s); links are not followed - give the target folder itself", anc, kind))
				continue
			}
			if rel == "." {
				it.target = dst
			} else {
				it.target = filepath.Join(dst, rel)
			}
		}
		key := strings.ToLower(it.target)
		if prev, dup := taken[key]; dup {
			it.refused = fmt.Sprintf("another item of the list (%s) already lands at %s", items[prev].src, it.target)
		} else {
			taken[key] = len(items)
		}
		items = append(items, it)
	}
	return items
}

func copyManyCheckpointKey(verb, dst, treeBase string, items []copyManyItem) string {
	var b strings.Builder
	for _, it := range items {
		b.WriteString(strings.ToLower(it.src))
		b.WriteByte('\n')
	}
	return verb + "\x00" + strings.ToLower(dst) + "\x00" + strings.ToLower(treeBase) + "\x00" + sha256HexString(b.String())
}

// stripKeepTreeFlags removes the list-level --keep-tree/--base-root pair from
// the extras handed to each per-item copy. The tree mapping is decided once
// for the whole list, and a single-source copy refuses --keep-tree - so the
// pair must not travel into the item runs.
func stripKeepTreeFlags(extras []string) []string {
	if len(extras) == 0 {
		return extras
	}
	out := make([]string, 0, len(extras))
	for i := 0; i < len(extras); i++ {
		key, _, hasEq := splitFlagToken(extras[i])
		switch key {
		case copyKeepTreeFlag, "-keep-tree":
			continue
		case copyBaseRootFlag, "-base-root":
			if !hasEq && i+1 < len(extras) {
				i++
			}
			continue
		}
		out = append(out, extras[i])
	}
	return out
}

// runCopyMany copies every source into dst with the verb's own engine, one
// item after another, listing a refused or missing item and going on.
// copyManyAllPlainFilesWithinCap matches sessionCopy's domain (1..copyCallMaxItems
// regular files totaling <= copyCallMaxBytes with no refused items) so mixed
// lists containing folders keep batching their small new files together
// (FILEDO-1206) while plain small-file copies match in-process session parity.
func copyManyAllPlainFilesWithinCap(items []copyManyItem) bool {
	if len(items) == 0 || len(items) > copyCallMaxItems {
		return false
	}
	var totalBytes int64
	for _, it := range items {
		if it.refused != "" {
			return false
		}
		info, err := os.Lstat(it.src)
		if err != nil || !info.Mode().IsRegular() {
			return false
		}
		totalBytes += info.Size()
		if totalBytes > copyCallMaxBytes {
			return false
		}
	}
	return true
}

func runCopyMany(verb, op string, run func(src, dst string, extra []string) error, sources []string, dst string, extras []string) error {
	if err := parseCopyFlags(verb, extras); err != nil {
		return err
	}
	treeBase := ""
	if copyKeepTree {
		var terr error
		treeBase, terr = resolveKeepTreeBase(verb, sources)
		if terr != nil {
			return terr
		}
	}
	if activeDryRun().PlanOut != "" {
		return exitClassf(10, "--plan-out takes one source; run %s with one source per plan, or without --plan-out", verb)
	}
	if isAtomicMode() {
		return exitClassf(10, "--atomic takes one source; a copy of many items is undone with filedo undo instead")
	}
	absDst := filepath.Clean(dst)
	if a, err := fsx.Abs(absDst); err == nil {
		absDst = a
	}
	if info, err := os.Stat(absDst); err == nil && !info.IsDir() {
		return exitClassf(10, "%s copies many items into a folder; %s is a file", verb, absDst)
	}
	items := planCopyManyTree(sources, absDst, treeBase)
	total := len(items)

	if scope := activeGuardrails().scope(); scope.MaxFiles > 0 || scope.MaxBytes > 0 {
		var files, bytes int64
		for _, it := range items {
			if it.refused != "" {
				continue
			}
			if _, err := os.Lstat(it.src); err != nil {
				continue
			}
			f, b, cerr := countGuardTreeFiltered(it.src, copyExcludes)
			if cerr != nil {
				return cerr
			}
			files += f
			bytes += b
		}
		if gerr := refuseGuardrailPreflight(verb, files, bytes, scope); gerr != nil {
			return gerr
		}
	}

	dry := isDryRun()
	cpPath := ""
	done := make(map[int]bool)
	if !dry {
		if p, err := checkpointPath(copyManyCheckpointKind, copyManyCheckpointKey(verb, absDst, treeBase, items)); err == nil {
			cpPath = p
		}
		if isResetMode() {
			removeCheckpoint(cpPath)
		} else if isResumeMode() && cpPath != "" {
			var cp copyManyCheckpoint
			if lerr := loadCheckpointJSON(cpPath, &cp); lerr == nil && cp.Items == total {
				for _, i := range cp.Done {
					if i >= 0 && i < total {
						done[i] = true
					}
				}
			}
		}
	}
	saveDone := func() {
		if cpPath == "" {
			return
		}
		cp := copyManyCheckpoint{
			checkpointEnvelope: checkpointEnvelope{Schema: "filedo.copymany", Version: 1, UpdatedAt: time.Now()},
			Verb:               verb,
			Destination:        absDst,
			Items:              total,
		}
		for i := 0; i < total; i++ {
			if done[i] {
				cp.Done = append(cp.Done, i)
			}
		}
		_ = saveCheckpointJSON(cpPath, cp)
	}

	stopCollect := collectUndoRunsWithSummaries()
	var shared *copyUndoRecorder
	if !dry {
		shared = newCopyUndoRecorder(op, fmt.Sprintf("%d item(s)", total), absDst, copyAllowPermanent)
		shared.held = true
		sharedCopyUndo = shared
		defer func() { sharedCopyUndo = nil }()
		// One job, one percent, one time left, however many items it has.
		var toCopy []string
		for i, it := range items {
			if !done[i] && it.refused == "" {
				toCopy = append(toCopy, it.src)
			}
		}
		if len(toCopy) > 0 {
			sharedCopyJob = openCopyListJob(verb, toCopy)
			defer func() { sharedCopyJob = nil }()
		}
	}
	var (
		copied, resumed, missing, refused, failed int
		firstErr                                  error
		stopErr                                   error
		stopped                                   bool
		lastSave                                  = time.Now()
		lists                                     runListWriter
	)
	// The item runs write their own fresh counters into the run's numbers;
	// sum them into one aggregate for the call's answer (FILEDO-0809).
	counts := copyManyCounts{}
	clearCopyManyCounts()
	var (
		manyPreview      dryRunPreviewCollector
		manyUndoFeasible = !copyAllowPermanent
		manyUndoStorage  = "in-place"
		manyUndoReason   string
	)
	if copyAllowPermanent {
		manyUndoStorage = "none"
	}
	var together map[int]bool
	policy, onlyNew := copyConflictPolicy, false
	if policy == ConflictDefault || policy == ConflictKeep {
		// Without replace the classic engine decides about a file that is there.
		policy, onlyNew = ConflictFail, true
	}
	if !dry && (!onlyNew || (!isResumeMode() && copyExcludes == nil && !copyManyAllPlainFilesWithinCap(items))) {
		var pending []int
		for i, it := range items {
			if !done[i] && it.refused == "" && (!onlyNew || isSmallNewCopy(it)) {
				pending = append(pending, i)
			}
		}
		runStep(op, fmt.Sprintf("%d item(s)", len(pending)))
		together = copyManyFiles(verb, absDst, policy, onlyNew, items, pending, counts.take)
		for i := range together {
			copied++
			done[i] = true
		}
	}
	for i, it := range items {
		if runStopRequested() {
			stopped = true
			break
		}
		if together[i] {
			continue
		}
		if done[i] {
			resumed++
			continue
		}
		if it.refused != "" {
			refused++
			runItem("refused", it.src, it.refused)
			fmt.Printf("Refused: %s - %s\n", it.src, it.refused)
			continue
		}
		if _, err := os.Lstat(it.src); err != nil {
			missing++
			reason := "not found"
			if !os.IsNotExist(err) {
				reason = eventSafeErrorMessage(err)
			}
			runItem("missing", it.src, reason)
			fmt.Printf("Missing: %s - %s\n", it.src, reason)
			continue
		}
		runStep(op, fmt.Sprintf("Item %d of %d: %s", i+1, total, filepath.Base(it.src)))
		keptBefore := clashKeptCount.Load()
		err := run(it.src, it.target, stripKeepTreeFlags(extras))
		counts.take()
		if dry {
			takeCopyManyDryData(&manyPreview, &manyUndoFeasible, &manyUndoStorage, &manyUndoReason)
		}
		clashed := !dry && clashKeptCount.Load() > keptBefore
		if clashed {
			lists.clash(it.src, it.target)
		}
		if runStopRequested() || isStopError(err) {
			stopped = true
			stopErr = err
			break
		}
		if err != nil {
			failed++
			if firstErr == nil {
				firstErr = err
			}
			runItem("failed", it.src, eventSafeErrorMessage(err))
			// An item whose only trouble is a kept clash is on the clash
			// list; retrying it unchanged would keep the same file again.
			if !dry && !(clashed && isKeptOnlyError(err)) {
				lists.fail(it.src)
			}
			fmt.Printf("Not copied: %s - %v\n", it.src, err)
			continue
		}
		copied++
		if !dry {
			done[i] = true
			// A durable write per item would cost more than a small item's
			// copy; a crash loses at most this window, and the engine skips a
			// repeated item's identical files.
			if time.Since(lastSave) >= copyManySaveEvery {
				saveDone()
				lastSave = time.Now()
			}
		}
	}
	sharedCopyJob.Close()
	sharedCopyJob = nil
	if shared != nil {
		sharedCopyUndo = nil
		returnCopyMemory()
		shared.mu.Lock()
		shared.held = false
		filesDone := shared.copiedFiles
		if filesDone == 0 {
			filesDone = counts["copiedFiles"]
		}
		shared.mu.Unlock()
		status := "completed"
		if stopped {
			status = "stopped"
		} else if failed+missing+refused > 0 {
			status = "partial"
		}
		shared.finish(status, filesDone)
	}
	ids, summaries := stopCollect()
	lists.write(verb)

	runNumber("items", total)
	runNumber("itemsCopied", copied)
	runNumber("itemsMissing", missing)
	runNumber("itemsRefused", refused)
	runNumber("itemsFailed", failed)
	if resumed > 0 {
		runNumber("itemsResumed", resumed)
	}
	counts.publish()
	if !dry && counts["copiedFiles"] > 0 {
		runArtifact("destination", absDst)
	}
	if dry {
		if !manyUndoFeasible {
			manyUndoStorage = "none"
		}
		data := map[string]interface{}{
			"dryRun":               true,
			"verb":                 verb,
			"destination":          absDst,
			"replace":              copyReplace,
			"keepEmptyDirs":        !copySkipEmptyDirs,
			"undoFeasible":         manyUndoFeasible,
			"undoStorage":          manyUndoStorage,
			"requiresConfirmation": false,
		}
		if copyConflictPolicy != ConflictDefault {
			data["conflictPolicy"] = string(copyConflictPolicy)
		}
		if manyUndoReason != "" {
			data["undoReason"] = manyUndoReason
		}
		manyPreview.publish(data)
		runSetData(data)
	} else {
		finishCopyManyUndo(op, absDst, ids, summaries, stopped, failed+missing+refused > 0)
	}

	switch {
	case stopped:
		saveDone()
		recordResumeNext(fmt.Sprintf("Re-run %s with --resume to copy the %d item(s) not finished yet.", verb, total-copied-resumed))
		if stopErr != nil {
			return stopErr
		}
		return nil
	case failed+missing+refused > 0:
		saveDone()
		code := 10
		if firstErr != nil {
			code = failureExitCode(firstErr)
		} else if missing > 0 {
			code = 11
		}
		return exitClassf(code, "%d of %d item(s) were not copied (%d missing, %d refused, %d failed); every other item was copied - the answer lists them", missing+refused+failed, total, missing, refused, failed)
	default:
		removeCheckpoint(cpPath)
		fmt.Printf("Copied %d item(s) into %s.\n", copied+resumed, absDst)
		return nil
	}
}

// finishCopyManyUndo closes the items' undo runs under one parent run, so the
// whole copy is one `filedo undo <id>` however many items it took.
func finishCopyManyUndo(op, dst string, ids []int64, summaries map[int64]collectedUndoRunSummary, stopped, partial bool) {
	if len(ids) == 0 {
		return
	}
	var files, bytes, displaced int64
	var undoableFiles, undoableBytes, undoableDisplaced int64
	var undoableIDs []int64
	storage := "in-place"
	undoable, read := false, false
	for _, id := range ids {
		st, err := loadUndoRun(id)
		if err != nil {
			if cs, ok := summaries[id]; ok {
				read = true
				files += cs.Files
				bytes += cs.Bytes
				displaced += cs.DisplacedBytes
			}
			continue
		}
		read = true
		sum := summarizeUndoRun(st)
		files += sum.Files
		bytes += sum.Bytes
		var d int64
		if st.Finished != nil {
			d = st.Finished.DisplacedBytes
			displaced += d
		}
		if st.Header.Undoable {
			undoable = true
			undoableIDs = append(undoableIDs, id)
			undoableFiles += sum.Files
			undoableBytes += sum.Bytes
			undoableDisplaced += d
			if st.Header.Storage == "recycle-bin" {
				storage = "recycle-bin"
			}
		}
	}
	if read && !undoable {
		storage = "none" // --permanent: nothing can be taken back
	}
	undoable = undoable || !read
	var runID int64
	if !undoable {
		runID = ids[0]
	} else {
		parentIDs := undoableIDs
		parentFiles, parentBytes, parentDisplaced := undoableFiles, undoableBytes, undoableDisplaced
		if len(parentIDs) == 0 && !read {
			parentIDs = ids
			parentFiles, parentBytes, parentDisplaced = files, bytes, displaced
		}
		if len(parentIDs) == 1 {
			runID = parentIDs[0]
		} else {
			j, err := openUndoJournal(undoRunHeader{
				Operation:    op,
				Summary:      fmt.Sprintf("%s %d item(s) -> %s", op, len(parentIDs), dst),
				Undoable:     true,
				Storage:      storage,
				PlannedFiles: parentFiles,
				PlannedBytes: parentBytes,
			})
			if err != nil {
				return
			}
			lines := make([]undoJournalLine, len(parentIDs))
			for i, id := range parentIDs {
				lines[i] = undoJournalLine{
					Kind:       undoJournalEntry,
					Seq:        i + 1,
					Op:         undoOpChildRun,
					Phase:      undoPhaseDone,
					ChildRunID: id,
					Src:        fmt.Sprintf("run %d", id),
				}
			}
			_ = j.recordEntries(lines)
			status := "completed"
			if stopped {
				status = "stopped"
			} else if partial {
				status = "partial"
			}
			_ = j.closeFinish(status, parentFiles, parentBytes, parentDisplaced)
			runID = j.runID
		}
	}
	runNumber("runId", runID)
	runData("runId", runID)
	runData("undoable", undoable)
	runData("storage", storage)
	runUndo(undoable, storage, runID)
	if undoable {
		verb := "copy"
		if op == "move" {
			verb = "move"
		}
		fmt.Printf("Undo the whole %s with: filedo undo %d\n", verb, runID)
	}
}
