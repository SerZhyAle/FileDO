package main

import (
	"bufio"
	"context"
	"encoding/hex"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"sort"
	"strings"
	"sync"
	"sync/atomic"
	"time"

	"filedo/fsx"
	"filedo/statedir"
	"filedo/sysfolders"
)

// wipeCountCap bounds the pre-wipe object count so the confirmation prompt
// stays fast even on very large trees.
const wipeCountCap = 100000

// WipeProgress tracks wipe operation progress
type WipeProgress struct {
	TotalItems     int64
	ProcessedItems int64
	StartTime      time.Time
	CurrentItem    string
}

// handleFileWipeCommand is `filedo file <path> wipe`: a secure erase of one
// file - overwritten in place with random bytes, then removed.
//
// The word means two different strengths in this program, and the difference
// is not sloppiness. On a folder, `wipe` empties it: the entries go, the bytes
// stay recoverable until the space is reused. On a single file it means the
// stronger thing, because that is the only reading under which a verb of its
// own earns a place beside an ordinary delete - which Explorer already has.
//
// There is one implementation of the overwrite, wipeFileInPlace, shared with
// SP-0005's `secure wipe`; the Explorer group's "Wipe this file" is this entry
// point.
//
// --yes / --force skips the question, never the caveat: what an
// overwrite-in-place is worth on modern storage is information the user needs
// whether or not they automated the answer.
func handleFileWipeCommand(path string, args []string) error {
	if isAtomicMode() {
		return refuseAtomicIrreversible("wipe", "wiped data cannot be rolled back")
	}
	if err := refusePlanOutUnsupported("wipe"); err != nil {
		return err
	}
	force := false
	for _, a := range args {
		switch strings.ToLower(a) {
		case "--yes", "-y", "--force", "--force-wipe", "/y":
			force = true
		case "nohist", "no_history":
		default:
			return exitClassf(10, "unknown option %q for wipe (supported: --yes, --force, --dry-run, --json)", a)
		}
	}
	if os.Getenv("FILEDO_AUTO_CONFIRM") == "1" {
		force = true
	}

	fi, err := os.Stat(path)
	if err != nil {
		return err
	}
	if fi.IsDir() {
		return exitClassf(10, "%s is a folder: `folder %s wipe` empties a folder, this verb erases one file", path, path)
	}
	if !fi.Mode().IsRegular() {
		return exitClassf(10, "%s is not a regular file", path)
	}
	// A reparse point is a name pointing somewhere else. Overwriting through
	// one writes over whatever it happens to point at today, which is never
	// what the person clicking "Wipe this file" meant.
	if hasReparsePoint(path) {
		return fmt.Errorf("%s is a reparse point (junction/symlink/mount point) and is refused: it would overwrite whatever it points at", path)
	}
	// A hard link is a second name for the same data: the overwrite would
	// reach every name, so a file that has one is refused before the prompt
	// (AUD-03-F1). wipeFileInPlace asks again on the handle it writes.
	if refusal, lerr := wipeLinkRefusal(path); lerr != nil {
		return lerr
	} else if refusal != nil {
		return refusal
	}
	if gerr := refuseGuardrailPreflight("wipe", 1, fi.Size(), activeGuardrails()); gerr != nil {
		return gerr
	}

	if isDryRun() {
		display := wipeDisplayPath(path)
		runNumber("plannedFiles", int64(1))
		runNumber("plannedBytes", fi.Size())
		runNumber("plannedFreeBytes", fi.Size())
		runNumber("wipedFiles", int64(0))
		runNumber("wipedBytes", int64(0))
		runNumber("freedBytes", int64(0))
		runSetData(map[string]interface{}{
			"dryRun":               true,
			"target":               display,
			"undoFeasible":         false,
			"undoStorage":          "none",
			"requiresConfirmation": !force,
		})
		fmt.Printf("Dry run (wipe file): would overwrite and remove %s (%s); nothing modified.\n",
			display, formatBytes(uint64(fi.Size())))
		return nil
	}

	fmt.Printf("\nWIPE will overwrite and then remove:\n  %s (%s)\n", wipeDisplayPath(path), formatBytes(uint64(fi.Size())))
	fmt.Printf("There is no container and no copy - the content is gone.\n")
	fmt.Printf("Honest caveat: on SSDs, copy-on-write and journaled volumes, overwrite-in-place\nlowers the odds of recovery but does not guarantee erasure.\n")
	if force {
		fmt.Printf("Confirmation skipped (--yes/--force).\n")
	} else if jsonOutputMode {
		return refuseInteractivePrompt("wiping this file requires confirmation", "--yes")
	} else {
		fmt.Printf("Type WIPE to continue: ")
		line, rerr := readConsoleLine()
		if rerr != nil || strings.TrimSpace(line) != "WIPE" {
			return confirmDeclinedError("wipe cancelled by user; pass --yes to proceed without a prompt")
		}
	}

	if err := wipeRegularFile(path, fi); err != nil {
		return err
	}
	runNumber("wipedFiles", 1)
	runNumber("wipedBytes", fi.Size())
	runNumber("freedBytes", fi.Size())
	runData("artifactsRemaining", false)
	runUndo(false, "none", 0)
	return nil
}

func wipeRegularFile(path string, fi os.FileInfo) error {
	// A read-only file cannot be opened for writing, and the attribute is not
	// a permission decision - it is a flag the owner can clear themselves in
	// two clicks. Refusing over it would only teach them to clear it and try
	// again, having read the caveat once less.
	if fi.Mode().Perm()&0o200 == 0 {
		_ = os.Chmod(path, fi.Mode().Perm()|0o200)
	}
	preWipeHash := ""
	if isReceiptEnabled() {
		if sum, _, herr := hashFileBufferedSHA256(context.Background(), path); herr == nil {
			preWipeHash = hex.EncodeToString(sum[:])
		}
	}
	if err := wipeFileInPlace(path); err != nil {
		return err
	}
	recordReceiptDeletedWithHash("wiped", wipeDisplayPath(path), fi.Size(), preWipeHash)
	fmt.Printf("Overwritten and removed: %s\n", path)
	return nil
}

// The device verb means the root of the drive: DeviceHandler.Wipe passes its
// target through deviceRootPath (sysdrive_windows.go), because `D:` alone is
// D:'s per-process current directory to Windows, and `device D: wipe` after
// an earlier `cd D:\Work` used to empty D:\Work - with no prompt under
// --force, because that folder is not a root (WIPE-05).

func isDriveLetter(c byte) bool {
	return (c >= 'A' && c <= 'Z') || (c >= 'a' && c <= 'z')
}

// wipeDisplayPath is the path a wipe shows and asks about: absolute and
// canonical - junctions, subst letters and 8.3 names resolved - never the
// relative or drive-relative words as typed (WIPE-05).
func wipeDisplayPath(p string) string {
	if canon, err := resolvedPath(p); err == nil && canon != "" {
		return canon
	}
	if abs, err := fsx.Abs(p); err == nil {
		return abs
	}
	return p
}

// handleWipeCommand empties a folder: every entry inside it goes, the folder
// itself stays - with its access list, owner, encryption, compression,
// attributes and alternate streams (WIPE-04). Deleting and recreating it
// handed a private folder the parent's access list and stopped an EFS folder
// from encrypting what was written into it next.
func handleWipeCommand(args []string) error {
	if isAtomicMode() {
		return refuseAtomicIrreversible("wipe", "wiped data cannot be rolled back")
	}
	if len(args) == 0 {
		return exitClassf(10, "no target specified for wipe operation")
	}
	if err := refusePlanOutUnsupported("wipe"); err != nil {
		return err
	}

	// Parse optional automation flags; the first non-flag argument is the target.
	// --yes / -y / --force / --force-wipe skip the interactive prompt for normal
	// targets, but never bypass the dangerous-target guardrails below.
	force := false
	targetPath := ""
	for i, a := range args {
		switch strings.ToLower(a) {
		case "--yes", "-y", "--force", "--force-wipe", "/y":
			force = true
		case "nohist", "no_history":
		default:
			if targetPath == "" && (i == 0 || !strings.HasPrefix(a, "-")) {
				if i == 0 && strings.HasPrefix(a, "-") {
					if _, serr := os.Stat(a); serr != nil {
						return exitClassf(10, "unknown option %q for wipe (supported: --yes, --force, --dry-run, --json)", a)
					}
				}
				targetPath = a
				continue
			}
			return exitClassf(10, "unknown option %q for wipe (supported: --yes, --force, --dry-run, --json)", a)
		}
	}
	if targetPath == "" {
		return exitClassf(10, "no target specified for wipe operation")
	}
	if os.Getenv("FILEDO_AUTO_CONFIRM") == "1" {
		force = true
	}

	// Check if target exists
	info, err := os.Stat(targetPath)
	if err != nil {
		if os.IsNotExist(err) {
			return exitClassf(11, "target path does not exist: %s", targetPath)
		}
		return preRunError(fmt.Errorf("error accessing target path: %w", err))
	}
	if !info.IsDir() {
		return exitClassf(10, "target must be a directory: %s", targetPath)
	}

	// A reparse point is refused outright, as the file wipe refuses one:
	// wiping it removed the link, left the data behind it untouched and
	// reported success (WIPE-03).
	if hasReparsePoint(trimTrailingSeparators(targetPath)) {
		return fmt.Errorf("%s is a reparse point (junction/symlink/mount point) and is refused: a wipe would act on the link, not on the folder it points at - wipe that folder by its own path", targetPath)
	}
	if scope := activeGuardrails().scope(); scope.MaxFiles > 0 || scope.MaxBytes > 0 {
		files, bytes, cerr := countGuardTree(targetPath)
		if cerr != nil {
			return cerr
		}
		if gerr := refuseGuardrailPreflight("wipe", files, bytes, scope); gerr != nil {
			return gerr
		}
	}

	if isDryRun() {
		if dangerous, dangerReason := classifyWipeTarget(targetPath); dangerous {
			return &jsonRefusalError{
				code:   12,
				reason: reasonProtectedTarget,
				err:    fmt.Errorf("refusing protected target %s: %s", wipeDisplayPath(targetPath), dangerReason),
			}
		}
		entries, rerr := os.ReadDir(targetPath)
		if rerr != nil {
			return fmt.Errorf("cannot list %s: %w", targetPath, rerr)
		}
		files, totalBytes, cerr := countFolderForUndo(targetPath)
		if cerr != nil {
			return cerr
		}
		display := wipeDisplayPath(targetPath)
		runNumber("topLevelEntries", int64(len(entries)))
		runNumber("plannedFiles", files)
		runNumber("plannedBytes", totalBytes)
		runNumber("plannedFreeBytes", totalBytes)
		runNumber("wipedFiles", int64(0))
		runNumber("freedBytes", int64(0))
		runSetData(map[string]interface{}{
			"dryRun":               true,
			"target":               display,
			"undoFeasible":         false,
			"undoStorage":          "none",
			"requiresConfirmation": !force,
		})
		fmt.Printf("Dry run (wipe folder): would remove %d entry(s) / %d file(s) (%s) inside %s; nothing modified.\n",
			len(entries), files, formatBytesInt64(totalBytes), display)
		return nil
	}

	// Safety guardrails: require explicit confirmation before any destruction.
	var targetID *fsx.FileID
	if fid, ferr := fsx.FileIDOf(trimTrailingSeparators(targetPath)); ferr == nil {
		targetID = &fid
	}
	if err := confirmWipe(targetPath, force); err != nil {
		return err
	}

	fmt.Printf("Wiping contents of: %s\n", wipeDisplayPath(targetPath))
	startTime := time.Now()
	if err := wipeFolderContentsVerified(targetPath, targetID, nil); err != nil {
		return err
	}
	fmt.Printf("\nWipe completed in %s - the folder itself is kept\n", formatDuration(time.Since(startTime)))
	return nil
}

// trimTrailingSeparators drops trailing separators except from a root, so an
// attribute query names the entry itself.
func trimTrailingSeparators(p string) string {
	t := strings.TrimRight(p, `\/`)
	if t == "" || (len(t) == 2 && t[1] == ':') {
		return p
	}
	return t
}

// wipeContents deletes every entry inside targetPath and never the folder
// itself. Every entry that survives is counted, and a wipe that left any
// behind is an error naming the count (WIPE-06) - a locked file used to
// survive a wipe that reported success.
func wipeContents(targetPath string) error {
	return wipeFolderContents(targetPath, nil)
}

type wipeFolderTotals struct {
	freedBytes, totalEntries, deletedEntries, failedEntries int64
}

// beforeDeleteChildHook is called in tests after listing a directory and
// before opening or deleting a child directory by handle.
var beforeDeleteChildHook func(parentDir, childName string)

func wipeFolderContents(targetPath string, totals *wipeFolderTotals) error {
	return wipeFolderContentsVerified(targetPath, nil, totals)
}

func wipeFolderContentsVerified(targetPath string, expectedID *fsx.FileID, totals *wipeFolderTotals) error {
	progress := &WipeProgress{StartTime: time.Now()}
	root, rootID, _, isDir, err := openVerifiedRoot(targetPath)
	if err != nil {
		return fmt.Errorf("cannot list %s: %w", targetPath, err)
	}
	if !isDir {
		return fmt.Errorf("%s is a reparse point or not a directory", targetPath)
	}
	defer root.Close()
	if expectedID != nil && (rootID.vol != expectedID.VolSerial || rootID.idx != expectedID.FileIndex) {
		return fmt.Errorf("%s changed identity before wipe", targetPath)
	}
	entries, err := readDirFromRoot(root)
	if err != nil {
		return fmt.Errorf("cannot list %s: %w", targetPath, err)
	}
	progress.TotalItems = int64(len(entries))
	fmt.Printf("Deleting %d top-level entries..\n", len(entries))

	workers := workersForPaths(WorkloadWriteModify, targetPath)
	var (
		mu            sync.Mutex
		processed     atomic.Int64
		failed        atomic.Int64
		freedBytes    atomic.Int64
		firstFailures []string
		inUse         error
		stopped       atomic.Bool
	)
	recordFail := func(p string, err error) {
		failed.Add(1)
		mu.Lock()
		runItem("failed", p, err.Error())
		if errno := fileInUseErrno(err); errno != 0 && inUse == nil {
			inUse = errno
		}
		firstFailures = append(firstFailures, fmt.Sprintf("%s: %v", p, err))
		mu.Unlock()
	}

	if workers <= 1 || len(entries) < workers {
		// Sequential top-level loop; when len(entries) < workers, each directory gets full inner workers.
		innerWorkers := workers
		if innerWorkers < 1 {
			innerWorkers = 1
		}
		for _, e := range entries {
			if runStopRequested() {
				stopped.Store(true)
				break
			}
			p := fsx.Child(targetPath, e.Name())
			done := processed.Add(1)
			if done%100 == 0 {
				mu.Lock()
				progress.CurrentItem = p
				progress.ProcessedItems = done
				showWipeProgress(progress)
				mu.Unlock()
			}
			eInfo, _ := e.Info()
			var entrySize int64 = -1
			if isReceiptEnabled() && eInfo != nil && !eInfo.IsDir() {
				entrySize = eInfo.Size()
			}
			if rerr := parallelRemoveAllInRootCounted(root, targetPath, e.Name(), eInfo, innerWorkers, runStopRequested, &freedBytes); rerr != nil {
				if runStopRequested() {
					stopped.Store(true)
					break
				}
				recordFail(p, rerr)
			} else if isReceiptEnabled() {
				recordReceiptDeleted("wiped", p, entrySize)
			}
		}
	} else {
		parallelForEach(workers, entries, runStopRequested, func(_ int, e os.DirEntry) {
			p := fsx.Child(targetPath, e.Name())
			done := processed.Add(1)
			if done%100 == 0 {
				mu.Lock()
				progress.CurrentItem = p
				progress.ProcessedItems = done
				showWipeProgress(progress)
				mu.Unlock()
			}
			eInfo, _ := e.Info()
			var entrySize int64 = -1
			if isReceiptEnabled() && eInfo != nil && !eInfo.IsDir() {
				entrySize = eInfo.Size()
			}
			if rerr := removeAllClearingReadOnlyInRootCounted(root, targetPath, e.Name(), eInfo, &freedBytes); rerr != nil {
				if runStopRequested() {
					stopped.Store(true)
					return
				}
				recordFail(p, rerr)
			} else if isReceiptEnabled() {
				recordReceiptDeleted("wiped", p, entrySize)
			}
		})
		if runStopRequested() {
			stopped.Store(true)
		}
	}

	if stopped.Load() || runStopRequested() {
		if totals != nil {
			totals.freedBytes += freedBytes.Load()
		} else {
			runNumber("freedBytes", freedBytes.Load())
			runData("artifactsRemaining", true)
			if freedBytes.Load() > 0 || processed.Load() > 0 {
				runUndo(false, "none", 0)
			}
		}
		fmt.Printf("\nStopped: %d of %d entries processed.\n", processed.Load(), progress.TotalItems)
		return nil
	}

	failCount := int(failed.Load())
	deletedEntries := len(entries) - failCount
	if totals != nil {
		totals.freedBytes += freedBytes.Load()
		totals.totalEntries += int64(len(entries))
		totals.deletedEntries += int64(deletedEntries)
		totals.failedEntries += int64(failCount)
	} else {
		runNumber("totalEntries", len(entries))
		runNumber("deletedEntries", deletedEntries)
		runNumber("failedEntries", failCount)
		runNumber("freedBytes", freedBytes.Load())
		runNumber("remainingEntries", failCount)
		runData("artifactsRemaining", failCount > 0)
		if deletedEntries > 0 {
			runUndo(false, "none", 0)
		}
	}
	if failCount > 0 {
		runNext(outcomeNext{Retryable: true, Hint: "Close programs holding the remaining entries and retry wipe."})
		sort.Strings(firstFailures)
		if len(firstFailures) > 10 {
			firstFailures = firstFailures[:10]
		}
		fmt.Printf("\nCould not delete %d of %d entries:\n", failCount, len(entries))
		for _, f := range firstFailures {
			fmt.Printf("  %s\n", f)
		}
		if inUse != nil {
			// The errno alone: the entry's own error names its path, and this message
			// reaches the event stream. It gives the token file-in-use.
			return fmt.Errorf("wipe incomplete: %d of %d entries could not be deleted (in use, locked or access denied): %w", failCount, len(entries), inUse)
		}
		return fmt.Errorf("wipe incomplete: %d of %d entries could not be deleted (in use, locked or access denied)", failCount, len(entries))
	}
	if isVerifiedMode() {
		rem, rerr := readDirFromRoot(root)
		if rerr != nil {
			return rerr
		}
		if len(rem) > 0 {
			return recordedDefect(reasonVerifyMismatch, fmt.Sprintf("wipe verify: %d entries remain in %s", len(rem), targetPath), map[string]interface{}{"remainingEntries": len(rem)})
		}
	}
	return nil
}

func clearReadOnlyAndRemove(p string) error {
	err := removeWithLockRetry(nil, p)
	if err == nil || errors.Is(err, os.ErrNotExist) {
		return nil
	}
	if info, lerr := os.Lstat(p); lerr == nil && info.Mode()&os.ModeSymlink == 0 && info.Mode().Perm()&0o200 == 0 {
		_ = os.Chmod(p, info.Mode().Perm()|0o200)
		err = removeWithLockRetry(nil, p)
		if err == nil || errors.Is(err, os.ErrNotExist) {
			return nil
		}
	}
	return err
}

func clearReadOnlyAndRemoveCounted(p string, freed *atomic.Int64) error {
	var sz int64
	if freed != nil {
		if info, lerr := os.Lstat(p); lerr == nil && !info.IsDir() && info.Mode()&os.ModeSymlink == 0 {
			sz = info.Size()
		}
	}
	err := clearReadOnlyAndRemove(p)
	if err == nil && freed != nil && sz > 0 {
		freed.Add(sz)
	}
	return err
}

// parallelRemoveAll deletes p and its subtree using up to workers goroutines while
// never following symlinks, junctions, or mount points.
func parallelRemoveAll(p string, workers int, stopped func() bool) error {
	return parallelRemoveAllCounted(p, workers, stopped, nil)
}

type refDirRoot struct {
	root      *os.Root
	own       bool
	refs      atomic.Int64
	closeOnce sync.Once
	tracker   *openRootTracker
}

func (r *refDirRoot) acquire() { r.refs.Add(1) }

func (r *refDirRoot) release() {
	if r.refs.Add(-1) == 0 {
		r.close()
	}
}

func (r *refDirRoot) close() {
	r.closeOnce.Do(func() {
		if r.tracker != nil {
			r.tracker.remove(r)
		}
		if r.own && r.root != nil {
			_ = r.root.Close()
		}
	})
}

type openRootTracker struct {
	mu  sync.Mutex
	set map[*refDirRoot]struct{}
}

func newOpenRootTracker() *openRootTracker {
	return &openRootTracker{set: make(map[*refDirRoot]struct{})}
}

func (t *openRootTracker) add(r *refDirRoot) {
	t.mu.Lock()
	t.set[r] = struct{}{}
	t.mu.Unlock()
}

func (t *openRootTracker) remove(r *refDirRoot) {
	t.mu.Lock()
	delete(t.set, r)
	t.mu.Unlock()
}

func (t *openRootTracker) closeAll() {
	t.mu.Lock()
	list := make([]*refDirRoot, 0, len(t.set))
	for r := range t.set {
		list = append(list, r)
	}
	t.set = make(map[*refDirRoot]struct{})
	t.mu.Unlock()
	for _, r := range list {
		r.close()
	}
}

func removeEntryInRoot(parent *os.Root, fullPath, name string, readOnlyHint bool) error {
	err := withLockRetry(nil, fullPath, func() error {
		return pathErrWithFullPath(fullPath, removeInRoot(parent, name))
	})
	if err == nil || errors.Is(err, os.ErrNotExist) {
		return nil
	}
	if info, lerr := lstatInRoot(parent, name); lerr == nil && !isReparseFileInfo(info) && (readOnlyHint || isReadOnlyFileInfo(info)) {
		_ = makeWritableInRoot(parent, name, info)
		err = withLockRetry(nil, fullPath, func() error {
			return pathErrWithFullPath(fullPath, removeInRoot(parent, name))
		})
		if err == nil || errors.Is(err, os.ErrNotExist) {
			return nil
		}
	}
	return pathErrWithFullPath(fullPath, err)
}

func removeEntryInRootCounted(parent *os.Root, fullPath, name string, size int64, readOnlyHint bool, freed *atomic.Int64) error {
	err := removeEntryInRoot(parent, fullPath, name, readOnlyHint)
	if err == nil && freed != nil && size > 0 {
		freed.Add(size)
	}
	return err
}

func parallelRemoveAllCounted(p string, workers int, stopped func() bool, freed *atomic.Int64) error {
	if workers <= 1 {
		return removeAllClearingReadOnlyCounted(p, freed)
	}
	root, rootID, rootReadOnly, isDir, err := openVerifiedRoot(p)
	if errors.Is(err, os.ErrNotExist) {
		return nil
	}
	if err != nil {
		return err
	}
	if !isDir {
		return clearReadOnlyAndRemoveCounted(p, freed)
	}
	rmErr := parallelRemoveAllRootContents(root, p, workers, stopped, freed)
	if stopped != nil && stopped() {
		_ = root.Close()
		return nil
	}
	if rootReadOnly {
		_ = root.Chmod(".", 0o777)
	}
	_ = root.Close()
	if verr := verifyPathSameID(p, rootID); verr != nil {
		if errors.Is(verr, os.ErrNotExist) {
			return rmErr
		}
		if rmErr != nil {
			return rmErr
		}
		return verr
	}
	if rerr := clearReadOnlyAndRemove(p); rerr != nil && !errors.Is(rerr, os.ErrNotExist) && rmErr == nil {
		return rerr
	}
	return rmErr
}

func parallelRemoveAllInRootCounted(parent *os.Root, displayParent, name string, expectedInfo os.FileInfo, workers int, stopped func() bool, freed *atomic.Int64) error {
	if workers <= 1 {
		return removeAllClearingReadOnlyInRootCounted(parent, displayParent, name, expectedInfo, freed)
	}
	fullPath := fsx.Child(displayParent, name)
	if expectedInfo == nil {
		var lerr error
		expectedInfo, lerr = lstatInRoot(parent, name)
		if errors.Is(lerr, os.ErrNotExist) {
			return nil
		}
		if lerr != nil {
			return pathErrWithFullPath(fullPath, lerr)
		}
	}
	if !expectedInfo.IsDir() || isReparseFileInfo(expectedInfo) {
		var sz int64
		if !expectedInfo.IsDir() && !isReparseFileInfo(expectedInfo) {
			sz = expectedInfo.Size()
		}
		return removeEntryInRootCounted(parent, fullPath, name, sz, isReadOnlyFileInfo(expectedInfo), freed)
	}
	if beforeDeleteChildHook != nil {
		beforeDeleteChildHook(displayParent, name)
	}
	sub, err := openVerifiedSubRoot(parent, name, fullPath, expectedInfo)
	if errors.Is(err, os.ErrNotExist) {
		return nil
	}
	if err != nil {
		return err
	}
	rmErr := parallelRemoveAllRootContents(sub, fullPath, workers, stopped, freed)
	if stopped != nil && stopped() {
		_ = sub.Close()
		return nil
	}
	if isReadOnlyFileInfo(expectedInfo) {
		_ = sub.Chmod(".", 0o777)
	}
	_ = sub.Close()
	if rerr := removeEntryInRoot(parent, fullPath, name, isReadOnlyFileInfo(expectedInfo)); rerr != nil && !errors.Is(rerr, os.ErrNotExist) && rmErr == nil {
		return rerr
	}
	return rmErr
}

// parallelRemoveAllRootContents deletes every entry inside an already-verified
// root handle using worker goroutines while keeping all traversal, read-only
// clearing and removal relative to open directory handles.
func parallelRemoveAllRootContents(root *os.Root, displayRoot string, workers int, stopped func() bool, freed *atomic.Int64) error {
	if workers <= 1 {
		return removeAllClearingReadOnlyRootContents(root, displayRoot)
	}
	type dirEntryDepth struct {
		rel      string
		fullPath string
		depth    int
		readOnly bool
	}
	type dirWalkItem struct {
		parent       *refDirRoot
		name         string
		rel          string
		fullPath     string
		expectedInfo os.FileInfo
		isRoot       bool
	}
	type fileDelTask struct {
		dir      *refDirRoot
		name     string
		fullPath string
		size     int64
		readOnly bool
	}
	type localFile struct {
		name     string
		fullPath string
		size     int64
		readOnly bool
	}

	var (
		errMu    sync.Mutex
		firstErr error
		dirsMu   sync.Mutex
		dirs     []dirEntryDepth
		maxDepth int
	)
	recordErr := func(e error) {
		if e == nil || errors.Is(e, os.ErrNotExist) {
			return
		}
		errMu.Lock()
		if firstErr == nil {
			firstErr = e
		}
		errMu.Unlock()
	}

	tracker := newOpenRootTracker()
	rootRef := &refDirRoot{root: root, own: false, tracker: tracker}
	rootRef.refs.Store(1)
	defer func() {
		tracker.closeAll()
		rootRef.release()
	}()

	filesCh := make(chan fileDelTask, workers*16)
	var delWg sync.WaitGroup
	delWg.Add(workers)
	for w := 0; w < workers; w++ {
		go func() {
			defer delWg.Done()
			for fp := range filesCh {
				if stopped == nil || !stopped() {
					recordErr(removeEntryInRootCounted(fp.dir.root, fp.fullPath, fp.name, fp.size, fp.readOnly, freed))
				}
				fp.dir.release()
			}
		}()
	}

	walkWorkers := workers
	if walkWorkers > 4 {
		walkWorkers = 4
	}
	noopReadDir := func(string) ([]os.DirEntry, error) { return nil, nil }
	werr := walkDirParallel(walkWorkers, walkDirTask{
		dir:   displayRoot,
		depth: 0,
		tag:   &dirWalkItem{isRoot: true, fullPath: displayRoot},
	}, stopped, noopReadDir, func(task walkDirTask, _ []os.DirEntry, _ error) ([]walkDirTask, error) {
		item := task.tag.(*dirWalkItem)
		var dirRef *refDirRoot
		if item.isRoot {
			dirRef = rootRef
			dirRef.acquire()
		} else {
			defer item.parent.release()
			if beforeDeleteChildHook != nil {
				parentDisplay := displayRoot
				if idx := strings.LastIndexAny(item.fullPath, `\/`); idx > 0 {
					parentDisplay = item.fullPath[:idx]
				}
				beforeDeleteChildHook(parentDisplay, item.name)
			}
			sub, oerr := openVerifiedSubRoot(item.parent.root, item.name, item.fullPath, item.expectedInfo)
			if errors.Is(oerr, os.ErrNotExist) {
				return nil, nil
			}
			if oerr != nil {
				recordErr(oerr)
				return nil, nil
			}
			dirRef = &refDirRoot{root: sub, own: true, tracker: tracker}
			dirRef.refs.Store(1)
			tracker.add(dirRef)
		}
		defer dirRef.release()

		des, rerr := readDirFromRoot(dirRef.root)
		if rerr != nil {
			if !errors.Is(rerr, os.ErrNotExist) {
				recordErr(pathErrWithFullPath(item.fullPath, rerr))
			}
			return nil, nil
		}

		var (
			subs       []walkDirTask
			localDirs  []dirEntryDepth
			localFiles []localFile
			localMax   int
		)
		for _, de := range des {
			if stopped != nil && stopped() {
				for _, s := range subs {
					s.tag.(*dirWalkItem).parent.release()
				}
				return nil, errRunStopped
			}
			name := de.Name()
			childRel := name
			if item.rel != "" {
				childRel = item.rel + string(os.PathSeparator) + name
			}
			childFull := fsx.Child(item.fullPath, name)
			cfi, ierr := de.Info()
			if errors.Is(ierr, os.ErrNotExist) {
				continue
			}
			if ierr != nil {
				recordErr(pathErrWithFullPath(childFull, ierr))
				continue
			}
			ro := isReadOnlyFileInfo(cfi)
			if cfi.IsDir() && !isReparseFileInfo(cfi) {
				d := task.depth + 1
				dirRef.acquire()
				localDirs = append(localDirs, dirEntryDepth{rel: childRel, fullPath: childFull, depth: d, readOnly: ro})
				if d > localMax {
					localMax = d
				}
				subs = append(subs, walkDirTask{
					dir:   childFull,
					rel:   childRel,
					depth: d,
					tag: &dirWalkItem{
						parent:       dirRef,
						name:         name,
						rel:          childRel,
						fullPath:     childFull,
						expectedInfo: cfi,
					},
				})
				continue
			}
			var sz int64
			if !cfi.IsDir() && !isReparseFileInfo(cfi) {
				sz = cfi.Size()
			}
			localFiles = append(localFiles, localFile{name: name, fullPath: childFull, size: sz, readOnly: ro})
		}

		for _, lf := range localFiles {
			dirRef.acquire()
			filesCh <- fileDelTask{
				dir:      dirRef,
				name:     lf.name,
				fullPath: lf.fullPath,
				size:     lf.size,
				readOnly: lf.readOnly,
			}
		}
		if len(localDirs) > 0 {
			dirsMu.Lock()
			dirs = append(dirs, localDirs...)
			if localMax > maxDepth {
				maxDepth = localMax
			}
			dirsMu.Unlock()
		}
		return subs, nil
	})
	close(filesCh)
	delWg.Wait()
	tracker.closeAll()

	if werr != nil && !errors.Is(werr, errRunStopped) {
		recordErr(werr)
	}
	if stopped != nil && stopped() {
		return nil
	}

	if maxDepth > 0 {
		byDepth := make([][]dirEntryDepth, maxDepth+1)
		for _, d := range dirs {
			byDepth[d.depth] = append(byDepth[d.depth], d)
		}
		for depth := maxDepth; depth >= 1; depth-- {
			if stopped != nil && stopped() {
				return nil
			}
			level := byDepth[depth]
			if len(level) == 0 {
				continue
			}
			parallelForEach(workers, level, stopped, func(_ int, d dirEntryDepth) {
				recordErr(removeEntryInRoot(root, d.fullPath, d.rel, d.readOnly))
			})
		}
	}

	errMu.Lock()
	defer errMu.Unlock()
	return firstErr
}

// removeAllClearingReadOnly removes p using verified os.Root handles, retried
// once after clearing read-only attributes handle-relatively (the attribute
// is a flag, not a refusal).
func removeAllClearingReadOnly(p string) error {
	return removeAllClearingReadOnlyCounted(p, nil)
}

func removeAllClearingReadOnlyRootContents(root *os.Root, displayRoot string) error {
	entries, err := readDirFromRoot(root)
	if err != nil {
		return pathErrWithFullPath(displayRoot, err)
	}
	var firstErr error
	for _, de := range entries {
		name := de.Name()
		fullPath := fsx.Child(displayRoot, name)
		if err := removeAllClearingReadOnlyInRoot(root, displayRoot, name); err != nil && !errors.Is(err, os.ErrNotExist) && firstErr == nil {
			firstErr = pathErrWithFullPath(fullPath, err)
		}
	}
	return firstErr
}

func removeAllClearingReadOnlyInRoot(parent *os.Root, displayParent, name string) error {
	if beforeDeleteChildHook != nil {
		beforeDeleteChildHook(displayParent, name)
	}
	fullPath := fsx.Child(displayParent, name)
	if !rootKeepsName(name) {
		return removeAllLiteralInRoot(parent, fullPath, name)
	}
	// Names deeper in the tree reach the kernel as they are.
	err := parent.RemoveAll(name)
	if err == nil || errors.Is(err, os.ErrNotExist) {
		return nil
	}
	clearReadOnlyInRoot(parent, displayParent, name)
	err = parent.RemoveAll(name)
	if err == nil || errors.Is(err, os.ErrNotExist) {
		return nil
	}
	return pathErrWithFullPath(fullPath, err)
}

// clearReadOnlyInRoot clears read-only attributes on name and its real
// subdirectories strictly through verified os.Root handles; reparse points are
// never followed and Root.Chmod opens the leaf with FILE_OPEN_REPARSE_POINT.
func clearReadOnlyInRoot(parent *os.Root, displayParent, name string) {
	fullPath := fsx.Child(displayParent, name)
	info, err := lstatInRoot(parent, name)
	if err != nil || isReparseFileInfo(info) {
		return
	}
	if isReadOnlyFileInfo(info) {
		_ = makeWritableInRoot(parent, name, info)
	}
	if !info.IsDir() {
		return
	}
	sub, err := openVerifiedSubRoot(parent, name, fullPath, info)
	if err != nil {
		return
	}
	type frame struct {
		root *os.Root
		path string
		own  bool
	}
	stack := []frame{{root: sub, path: fullPath, own: true}}
	for len(stack) > 0 {
		cur := stack[len(stack)-1]
		stack = stack[:len(stack)-1]
		entries, rerr := readDirFromRoot(cur.root)
		if rerr == nil {
			for _, de := range entries {
				ename := de.Name()
				efull := fsx.Child(cur.path, ename)
				einfo, ierr := de.Info()
				if ierr != nil || isReparseFileInfo(einfo) {
					continue
				}
				if isReadOnlyFileInfo(einfo) {
					_ = makeWritableInRoot(cur.root, ename, einfo)
				}
				if einfo.IsDir() {
					if child, cerr := openVerifiedSubRoot(cur.root, ename, efull, einfo); cerr == nil {
						stack = append(stack, frame{root: child, path: efull, own: true})
					}
				}
			}
		}
		if cur.own {
			_ = cur.root.Close()
		}
	}
}

func sumSubtreeFileBytesInRoot(root *os.Root) int64 {
	type frame struct {
		root *os.Root
		own  bool
	}
	var total int64
	stack := []frame{{root: root, own: false}}
	for len(stack) > 0 {
		cur := stack[len(stack)-1]
		stack = stack[:len(stack)-1]
		entries, err := readDirFromRoot(cur.root)
		if err == nil {
			for _, de := range entries {
				info, ierr := de.Info()
				if ierr != nil || isReparseFileInfo(info) {
					continue
				}
				if info.IsDir() {
					if child, cerr := openVerifiedSubRoot(cur.root, de.Name(), de.Name(), info); cerr == nil {
						stack = append(stack, frame{root: child, own: true})
					}
					continue
				}
				if info.Mode().IsRegular() {
					total += info.Size()
				}
			}
		}
		if cur.own {
			_ = cur.root.Close()
		}
	}
	return total
}

func removeAllClearingReadOnlyCounted(p string, freed *atomic.Int64) error {
	root, rootID, rootReadOnly, isDir, err := openVerifiedRoot(p)
	if errors.Is(err, os.ErrNotExist) {
		return nil
	}
	if err != nil {
		return err
	}
	if !isDir {
		return clearReadOnlyAndRemoveCounted(p, freed)
	}
	var before int64
	if freed != nil {
		before = sumSubtreeFileBytesInRoot(root)
	}
	err = removeAllClearingReadOnlyRootContents(root, p)
	if err == nil && rootReadOnly {
		_ = root.Chmod(".", 0o777)
	}
	_ = root.Close()
	if err == nil {
		if verr := verifyPathSameID(p, rootID); verr != nil {
			if !errors.Is(verr, os.ErrNotExist) {
				err = verr
			}
		} else if rerr := clearReadOnlyAndRemove(p); rerr != nil && !errors.Is(rerr, os.ErrNotExist) {
			err = rerr
		}
	}
	if freed != nil {
		if err == nil {
			if before > 0 {
				freed.Add(before)
			}
			return nil
		}
		var after int64
		if root2, id2, _, isDir2, oerr := openVerifiedRoot(p); oerr == nil && isDir2 && id2 == rootID {
			after = sumSubtreeFileBytesInRoot(root2)
			_ = root2.Close()
		} else if root2 != nil {
			_ = root2.Close()
		}
		if before > after {
			freed.Add(before - after)
		}
	}
	return err
}

func removeAllClearingReadOnlyInRootCounted(parent *os.Root, displayParent, name string, expectedInfo os.FileInfo, freed *atomic.Int64) error {
	fullPath := fsx.Child(displayParent, name)
	if expectedInfo == nil {
		var lerr error
		expectedInfo, lerr = lstatInRoot(parent, name)
		if errors.Is(lerr, os.ErrNotExist) {
			return nil
		}
		if lerr != nil {
			return pathErrWithFullPath(fullPath, lerr)
		}
	}
	var before int64
	if freed != nil {
		if !expectedInfo.IsDir() {
			if !isReparseFileInfo(expectedInfo) {
				before = expectedInfo.Size()
			}
		} else if !isReparseFileInfo(expectedInfo) {
			if sub, serr := openVerifiedSubRoot(parent, name, fullPath, expectedInfo); serr == nil {
				before = sumSubtreeFileBytesInRoot(sub)
				_ = sub.Close()
			}
		}
	}
	err := removeAllClearingReadOnlyInRoot(parent, displayParent, name)
	if freed != nil {
		if err == nil {
			if before > 0 {
				freed.Add(before)
			}
			return nil
		}
		var after int64
		if expectedInfo.IsDir() && !isReparseFileInfo(expectedInfo) {
			if sub, serr := openVerifiedSubRoot(parent, name, fullPath, expectedInfo); serr == nil {
				after = sumSubtreeFileBytesInRoot(sub)
				_ = sub.Close()
			}
		}
		if before > after {
			freed.Add(before - after)
		}
	}
	return err
}

// showWipeProgress displays current wipe progress
func showWipeProgress(progress *WipeProgress) {
	currentItem := progress.CurrentItem
	if len(currentItem) > 60 {
		currentItem = "..." + string(os.PathSeparator) + filepath.Base(currentItem)
	}

	elapsed := time.Since(progress.StartTime)
	itemsPerSecond := float64(progress.ProcessedItems) / elapsed.Seconds()

	eta := "unknown"
	if itemsPerSecond > 0 {
		remainingItems := progress.TotalItems - progress.ProcessedItems
		etaSeconds := int64(float64(remainingItems) / itemsPerSecond)
		eta = formatETA(time.Duration(etaSeconds) * time.Second)
	}

	progressf("\rWiping: %s [%d/%d entries, %.0f entries/sec, ETA: %s]",
		currentItem, progress.ProcessedItems, progress.TotalItems, itemsPerSecond, eta)
}

// confirmWipe shows the target, a best-effort object count and requires explicit
// confirmation before a wipe proceeds. Dangerous targets (drive/share roots,
// reparse points, system and profile folders) always require strong,
// interactive confirmation and are never bypassed by the --force flag.
func confirmWipe(targetPath string, force bool) error {
	dangerous, reason := classifyWipeTarget(targetPath)
	if jsonOutputMode {
		if dangerous {
			// Invariant 9: --force never bypasses dangerous-target guardrails.
			return refuseInteractivePrompt(fmt.Sprintf("wiping a dangerous target (%s) cannot be bypassed with --force", reason), "")
		}
		if force {
			return nil
		}
		return refuseInteractivePrompt("wiping this folder requires confirmation", "--yes")
	}
	display := wipeDisplayPath(targetPath)

	fmt.Printf("\nWIPE will permanently delete everything inside:\n  %s\n", display)
	fmt.Printf("The folder itself, its access list and its attributes are kept.\n")

	// Best-effort, bounded count so huge trees do not stall the prompt.
	if count, capped := quickCountWipeItems(targetPath); count >= 0 {
		suffix := ""
		if capped {
			suffix = "+"
		}
		fmt.Printf("Found %d%s item(s) to delete.\n", count, suffix)
	}

	if dangerous {
		fmt.Printf("\n!!! DANGEROUS TARGET: %s\n", reason)
		fmt.Printf("This is a high-risk location. Extra confirmation is required.\n")
		// --force intentionally does NOT bypass the dangerous-target guardrail.
		reader := bufio.NewReader(os.Stdin)
		fmt.Printf("Type WIPE to continue: ")
		line, _ := reader.ReadString('\n')
		if strings.TrimSpace(line) != "WIPE" {
			return confirmDeclinedError("wipe cancelled by user")
		}
		fmt.Printf("Type the exact target path to confirm (%s): ", display)
		line, _ = reader.ReadString('\n')
		typed := strings.TrimSpace(line)
		if typed == "" || !(typed == strings.TrimSpace(targetPath) || strings.EqualFold(typed, display)) {
			return confirmDeclinedError("wipe cancelled: target path confirmation did not match")
		}
		return nil
	}

	if force {
		fmt.Printf("Confirmation skipped (--yes/--force).\n")
		return nil
	}

	reader := bufio.NewReader(os.Stdin)
	fmt.Printf("Type WIPE to continue: ")
	line, _ := reader.ReadString('\n')
	if strings.TrimSpace(line) != "WIPE" {
		return confirmDeclinedError("wipe cancelled by user; pass --yes to proceed without a prompt")
	}
	return nil
}

// classifyWipeTarget reports whether a wipe target is a high-risk location and
// why (WIPE-01, WIPE-02).
//
// Every rule is decided on what the path names, not on how it was spelled:
// first on the spelling alone, for the roots that need no file system to
// recognise - `D:`, `D:/`, `D:\.`, `D:\ `, `\\srv\share`, `//srv/share`,
// `\\?\C:\`, `\\.\C:\`, `\\?\UNC\srv\share\`, `\\?\GLOBALROOT\Device\..`,
// `\\?\Volume{..}\` - and then on the canonical path and the file ID, which
// catch the second spellings of a protected folder: `\\localhost\C$\..`, an
// 8.3 short name, a subst letter, a junction.
func classifyWipeTarget(targetPath string) (dangerous bool, reason string) {
	return classifyProtectedTarget(targetPath, false)
}

func classifyProtectedTarget(targetPath string, allowInstallFolder bool) (dangerous bool, reason string) {
	var protection wipeProtection
	return protection.classify(targetPath, allowInstallFolder)
}

func (protection *wipeProtection) classify(targetPath string, allowInstallFolder bool) (dangerous bool, reason string) {
	if r := wipeRootBySpelling(targetPath); r != "" {
		return true, r
	}

	// Reparse point / junction / symlink / mount point.
	if hasReparsePoint(trimTrailingSeparators(targetPath)) {
		return true, "target is a reparse point (junction/symlink/mount point)"
	}

	// The root of a volume or of a mount point, whatever the spelling.
	if id, err := pathIdentityOf(targetPath); err == nil {
		if id.IsVolumeRoot() {
			return true, "target is the root of a volume (" + id.Volume + ")"
		}
		if r := protection.protectedByIdentityOrSkip(id, allowInstallFolder); r != "" {
			return true, r
		}
		// Reuse the first identity for canon, volume and the canonical check.
		// Keep VolumePathName when the volume came from a GUID or UNC fallback.
		canon := id.Final
		if len(canon) < 3 || canon[1] != ':' {
			if vol, verr := volumePathNameOf(canon); verr == nil && strings.EqualFold(ensureSep(canon), vol) {
				return true, "target is the root of a volume (" + vol + ")"
			}
		}
		if r := protection.protectedByCanonicalResolved(canon, id, true, nil, allowInstallFolder); r != "" {
			return true, r
		}
		return false, ""
	}
	if canon, err := resolvedPath(targetPath); err == nil {
		if vol, verr := volumePathNameOf(canon); verr == nil && strings.EqualFold(ensureSep(canon), vol) {
			return true, "target is the root of a volume (" + vol + ")"
		}
		if r := protection.protectedByCanonical(canon, allowInstallFolder); r != "" {
			return true, r
		}
	}
	return false, ""
}

func ensureSep(p string) string {
	if strings.HasSuffix(p, `\`) {
		return p
	}
	return p + `\`
}

// wipeRootBySpelling recognises a root from its spelling alone. Windows drops
// trailing spaces and dots from a name, so `D:\ ` and `D:\.` are `D:\`.
func wipeRootBySpelling(p string) string {
	s := strings.ReplaceAll(strings.TrimSpace(p), "/", `\`)
	s = strings.TrimRight(s, " .")
	upper := strings.ToUpper(s)

	// Device-namespace prefixes: \\?\ and \\.\ .
	if strings.HasPrefix(upper, `\\?\`) || strings.HasPrefix(upper, `\\.\`) {
		rest := s[4:]
		restUpper := upper[4:]
		switch {
		case strings.HasPrefix(restUpper, `UNC\`):
			s = `\\` + rest[4:]
			upper = strings.ToUpper(s)
		case strings.HasPrefix(restUpper, `GLOBALROOT`):
			parts := splitNonEmpty(rest[len(`GLOBALROOT`):])
			// \\?\GLOBALROOT\Device\HarddiskVolumeN is a volume itself.
			if len(parts) <= 2 {
				return "target is the root of a volume (" + p + ")"
			}
			return ""
		case strings.HasPrefix(restUpper, `VOLUME{`):
			if len(splitNonEmpty(rest)) <= 1 {
				return "target is the root of a volume (" + p + ")"
			}
			return ""
		case len(rest) >= 2 && rest[1] == ':' && isDriveLetter(rest[0]):
			s = rest
			upper = strings.ToUpper(s)
		default:
			if len(splitNonEmpty(rest)) <= 1 {
				return "target is a device path (" + p + ")"
			}
			return ""
		}
	}

	// `D:` alone means D:'s current directory to Windows; to a wipe it is
	// the drive, and a drive is a root.
	if len(s) == 2 && s[1] == ':' && isDriveLetter(s[0]) {
		return "target is the root of a drive"
	}
	if len(s) >= 2 && s[1] == ':' && isDriveLetter(s[0]) {
		c := filepath.Clean(s)
		if len(c) <= 3 {
			return "target is the root of a drive"
		}
		return ""
	}

	// \\server\share or \\server
	if strings.HasPrefix(s, `\\`) {
		if len(splitNonEmpty(s[2:])) <= 2 {
			return "target is the root of a network share"
		}
	}
	return ""
}

func splitNonEmpty(p string) []string {
	var out []string
	for _, part := range strings.Split(p, `\`) {
		if part != "" && part != "." {
			out = append(out, part)
		}
	}
	return out
}

// wipeProtectedPath is a folder whose loss breaks the system, the profile or
// FileDO itself; a wipe of it, or of any folder above it, is dangerous.
type wipeProtectedPath struct {
	path  string
	label string
	// inside: a wipe of anything below it is dangerous too.
	inside        bool
	installFolder bool
}

// wipeProtectedPaths lists the protected folders of this machine and user.
// Authoritative Windows/registry/token discovery is unioned with environment
// variables so a stripped or wrong environment never drops protection, and
// case-insensitive duplicates are collapsed so each folder is opened once.
func wipeProtectedPaths() []wipeProtectedPath {
	var out []wipeProtectedPath
	indexByKey := make(map[string]int, 16)
	addEntry := func(p, label string, inside, installFolder bool) {
		p = strings.TrimSpace(p)
		if p == "" {
			return
		}
		clean := filepath.Clean(p)
		key := strings.ToLower(clean)
		if idx, exists := indexByKey[key]; exists {
			if inside && !out[idx].inside {
				out[idx].inside = true
				out[idx].label = label
			}
			out[idx].installFolder = out[idx].installFolder && installFolder
			return
		}
		indexByKey[key] = len(out)
		out = append(out, wipeProtectedPath{
			path:          clean,
			label:         label,
			inside:        inside,
			installFolder: installFolder,
		})
	}
	add := func(p, label string, inside bool) {
		addEntry(p, label, inside, false)
	}
	add(os.Getenv("TEMP"), "the TEMP folder", false)
	add(os.Getenv("TMP"), "the TMP folder", false)
	add(os.TempDir(), "the system TEMP folder", false)
	for _, sysRoot := range sysfolders.WindowsDirs() {
		add(sysRoot, "the Windows folder", true)
		add(filepath.Join(sysRoot, "Temp"), "the Windows TEMP folder", false)
	}
	for _, profile := range sysfolders.ProfileDirs() {
		add(profile, "the user profile", false)
	}
	for _, profilesRoot := range sysfolders.ProfilesRoots() {
		add(profilesRoot, "the profiles folder", false)
	}
	for _, pf := range sysfolders.ProgramFilesDirs() {
		label := "Program Files"
		if strings.HasSuffix(strings.ToLower(pf), "(x86)") {
			label = "Program Files (x86)"
		}
		add(pf, label, true)
	}
	for _, lad := range sysfolders.LocalAppDataDirs() {
		add(filepath.Join(lad, "FileDO"), "FileDO's own data folder", true)
	}
	if st, err := statedir.Dir(); err == nil {
		add(st, "FileDO's state folder", false)
	}
	if exe := runningFileDOExecutable(); exe != "" {
		addEntry(filepath.Dir(exe), "the folder FileDO runs from", false, true)
	}
	return out
}

// wipeProtection keeps the protected side of the comparisons for one selection
// expansion. Target paths are still resolved independently for every item.
type wipeProtection struct {
	paths           []wipeProtectedFacts
	ancestorsLoaded bool
	// identities keeps each protected folder and parent looked up so far: the
	// lists name TEMP three times and share most of their parents, and every
	// look-up opens the folder (FILEDO-1144). Targets never go through it.
	identities map[string]wipeIdentityAnswer
}

type wipeIdentityAnswer struct {
	id  PathIdentity
	err error
}

type wipeProtectedFacts struct {
	wipeProtectedPath
	abs        string
	ancestors  []wipeProtectedIdentity
	resolved   PathIdentity
	found      bool
	resolveErr error
}

type wipeProtectedIdentity struct {
	id    PathIdentity
	first bool
}

func (protection *wipeProtection) load() {
	if protection.paths != nil {
		return
	}
	paths := wipeProtectedPaths()
	protection.paths = make([]wipeProtectedFacts, 0, len(paths))
	for _, pp := range paths {
		facts := wipeProtectedFacts{wipeProtectedPath: pp}
		cur := pp.path
		if abs, err := fsx.Abs(cur); err == nil {
			cur = abs
		}
		facts.abs = cur
		if id, err := protection.identityOf(cur); err == nil {
			facts.resolved, facts.found = id, true
		} else {
			facts.resolved, facts.found, facts.resolveErr = resolveIdentityOf(pp.path)
		}
		protection.paths = append(protection.paths, facts)
	}
}

// identityOf is pathIdentityOf for the protected side, asked once per path.
func (protection *wipeProtection) identityOf(path string) (PathIdentity, error) {
	key := strings.ToLower(filepath.Clean(path))
	if known, ok := protection.identities[key]; ok {
		return known.id, known.err
	}
	id, err := pathIdentityOf(path)
	if protection.identities == nil {
		protection.identities = make(map[string]wipeIdentityAnswer)
	}
	protection.identities[key] = wipeIdentityAnswer{id: id, err: err}
	return id, err
}

// loadAncestors adds the identities of every folder above the protected ones.
// Only the comparison by file ID needs them.
func (protection *wipeProtection) loadAncestors() {
	protection.load()
	if protection.ancestorsLoaded {
		return
	}
	protection.ancestorsLoaded = true
	for i := range protection.paths {
		facts := &protection.paths[i]
		cur := facts.abs
		first := true
		for {
			if id, err := protection.identityOf(cur); err == nil {
				facts.ancestors = append(facts.ancestors, wipeProtectedIdentity{id: id, first: first})
			}
			parent := filepath.Dir(cur)
			if parent == cur {
				break
			}
			cur = parent
			first = false
		}
	}
}

// protectedByCanonical compares canonical spellings: the target is the
// protected folder or above it (or, for some, below it).
func (protection *wipeProtection) protectedByCanonical(canonTarget string, allowInstallFolder bool) string {
	protection.load()
	target, targetFound, targetErr := resolveIdentityOf(canonTarget)
	return protection.protectedByCanonicalResolved(canonTarget, target, targetFound, targetErr, allowInstallFolder)
}

func (protection *wipeProtection) protectedByCanonicalResolved(canonTarget string, target PathIdentity, targetFound bool, targetErr error, allowInstallFolder bool) string {
	protection.load()
	for _, pp := range protection.paths {
		if pp.resolveErr != nil {
			continue
		}
		canon := pp.resolved.Final
		if canonicalWithin(canon, canonTarget) {
			if strings.EqualFold(strings.TrimRight(canon, `\`), strings.TrimRight(canonTarget, `\`)) {
				if allowInstallFolder && pp.installFolder {
					continue
				}
				return "target is " + pp.label + " (" + canon + ")"
			}
			return "target contains " + pp.label + " (" + canon + ")"
		}
		// "Inside" is decided on the volume and the path below its root, not
		// on the spelling: `\\localhost\C$\Windows\x` is inside C:\Windows
		// and a string test cannot see it (AUD-16-F2).
		if pp.inside && targetErr == nil {
			if fsx.WithinResolved(target, targetFound, pp.resolved, pp.found) {
				return "target is inside " + pp.label + " (" + canon + ")"
			}
		}
	}
	return ""
}

// protectedByIdentityOrSkip skips protectedByIdentity (and its ancestor walk)
// when target is not a directory, has a non-zero file index, and every
// compared ancestor entry really is a directory (%TEMP% may name anything).
func (protection *wipeProtection) protectedByIdentityOrSkip(target PathIdentity, allowInstallFolder bool) string {
	if !target.IsDir && target.FileIndex != 0 && protection.allProtectedAncestorsAreDirs() {
		return ""
	}
	return protection.protectedByIdentity(target, allowInstallFolder)
}

func (protection *wipeProtection) allProtectedAncestorsAreDirs() bool {
	protection.load()
	if protection.ancestorsLoaded {
		for _, pp := range protection.paths {
			for _, ancestor := range pp.ancestors {
				if !ancestor.id.IsDir {
					return false
				}
			}
		}
		return true
	}
	for _, pp := range protection.paths {
		if pp.resolveErr != nil || !pp.found || !pp.resolved.IsDir {
			return false
		}
	}
	return true
}

// insideProtected reports whether a resolved folder lies at or inside any
// protected folder whose descendants are also protected. Used to check many
// regular non-reparse files sharing one parent folder without repeating
// per-file handle opens.
func (protection *wipeProtection) insideProtected(target PathIdentity, targetFound bool) string {
	protection.load()
	for _, pp := range protection.paths {
		if pp.resolveErr != nil || !pp.inside {
			continue
		}
		if fsx.WithinResolved(target, targetFound, pp.resolved, pp.found) {
			return "target is inside " + pp.label + " (" + pp.resolved.Final + ")"
		}
	}
	return ""
}

// protectedByIdentity compares file IDs: the target is a protected folder or
// one of its ancestors under any spelling at all.
func (protection *wipeProtection) protectedByIdentity(target PathIdentity, allowInstallFolder bool) string {
	protection.loadAncestors()
	for _, pp := range protection.paths {
		for _, ancestor := range pp.ancestors {
			if ancestor.id.SameObject(target) {
				if ancestor.first {
					if allowInstallFolder && pp.installFolder {
						break
					}
					return "target is " + pp.label + " (" + pp.path + ")"
				}
				return "target contains " + pp.label + " (" + pp.path + ")"
			}
		}
	}
	return ""
}

// quickCountWipeItems returns a bounded count of items under targetPath. The
// count is capped at wipeCountCap so the confirmation prompt stays responsive on
// very large trees; capped is true when the cap was reached.
func quickCountWipeItems(targetPath string) (count int, capped bool) {
	_ = fsx.Walk(targetPath, func(path string, info os.FileInfo, err error) error {
		if err != nil {
			return nil // ignore errors while counting
		}
		if path == targetPath {
			return nil // don't count the root itself
		}
		count++
		if count >= wipeCountCap {
			capped = true
			return filepath.SkipAll
		}
		return nil
	})
	return count, capped
}
