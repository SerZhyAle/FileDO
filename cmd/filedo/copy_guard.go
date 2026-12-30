package main

import (
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"sort"
	"strings"
	"sync"
	"sync/atomic"
	"syscall"

	"filedo/fsx"
)

// refuseCopyPaths is the check every copy verb makes before a byte moves
// (SP-0027 COPY-01, COPY-10). A source and target that are one file - `D:\a`
// and `d:\A`, a `\\?\` or `\\localhost\D$` spelling, a hard link - used to
// truncate the source to nothing; a target inside the source folder used to
// re-enter itself level after level until the disk or the path limit gave
// out. Both are refused as usage errors: nothing was measured, exit 10.
//
// It is called at the top of every copy entry point, so the interactive and
// the batch dispatch reach the same check.
func refuseCopyPaths(verb, source, target string) error {
	if strings.TrimSpace(source) == "" || strings.TrimSpace(target) == "" {
		return exitClassf(10, "%s: a source and a target are required", verb)
	}
	if err := refuseOptionAsPath(verb, source, target); err != nil {
		return err
	}
	if err := refuseRawDeviceOrAbs(source); err != nil {
		return err
	}
	if err := refuseRawDeviceOrAbs(target); err != nil {
		return err
	}
	info, err := os.Stat(source)
	if err != nil {
		// The engine reports a missing source in its own words.
		return nil
	}
	same, err := sameFilePaths(source, target)
	if err != nil {
		return fmt.Errorf("%s: cannot tell whether %q and %q are the same file: %w", verb, source, target, err)
	}
	if same {
		return exitClassf(10, "%s: source %q and target %q are the same file; refusing - a copy onto itself would empty it", verb, source, target)
	}
	if info.IsDir() {
		if err := refuseLinkedSourceRoot(verb, source); err != nil {
			return err
		}
		inside, err := pathWithin(target, source)
		if err != nil {
			return fmt.Errorf("%s: cannot resolve %q against %q: %w", verb, target, source, err)
		}
		if inside {
			return overlapError(verb, source, target)
		}
	}
	return nil
}

// refuseOptionAsPath refuses a mistyped or misplaced option standing where a path belongs:
// `copy <folder> --overwrite` used to make a folder named `--overwrite` and copy into it. A file or a
// folder that has such a name already is still taken.
func refuseOptionAsPath(verb string, paths ...string) error {
	for _, p := range paths {
		if !strings.HasPrefix(p, "-") {
			continue
		}
		if _, err := os.Lstat(p); err == nil {
			continue
		}
		return exitClassf(10, `unknown option "%s" for %s (a path of this name is written .\%s)`, p, verb, p)
	}
	return nil
}

// refuseLinkedSourceRoot refuses a source folder that is itself a junction,
// a volume mount point or a directory link (AUD-07-F1). The walk does not
// descend such a root - it met the link as one entry that is not a regular
// file - so the run used to copy nothing and end "Done". FileDO does not
// follow reparse points (SP-0009), so the source is refused as a usage error
// before anything is created at the target, and the message names where the
// link leads so the user can give that folder directly. Both engines reach
// this through refuseCopyPaths.
func refuseLinkedSourceRoot(verb, source string) error {
	kind, isLink := copySourceRootLink(source)
	if !isLink {
		return nil
	}
	id, err := pathIdentityOf(source)
	if err != nil || id.Final == "" {
		return exitClassf(10, `%s: source "%s" is %s whose target cannot be resolved; links are not followed - give the folder it points to as the source instead`,
			verb, source, kind)
	}
	// Paths are quoted plainly, not with %q: a doubled backslash is not a
	// path the user can paste back.
	return exitClassf(10, `%s: source "%s" is %s to "%s"; links are not followed - give the target folder "%s" as the source instead`,
		verb, source, kind, id.Final, id.Final)
}

// singleFileTarget resolves the target of a one-file copy. An existing folder,
// or a path spelled with a trailing separator (a folder that may not exist
// yet, AUD-01-F2), receives the file under its own name; the joined path is
// checked again, as refuseCopyPaths only saw the folder.
func singleFileTarget(verb, sourcePath, targetPath string) (string, error) {
	return resolveSingleFileTarget(verb, sourcePath, targetPath, true)
}

// resolveSingleFileTargetNoCreate performs the same path resolution and safety
// check as singleFileTarget without creating target directories on disk.
func resolveSingleFileTargetNoCreate(verb, sourcePath, targetPath string) (string, error) {
	return resolveSingleFileTarget(verb, sourcePath, targetPath, false)
}

func resolveSingleFileTarget(verb, sourcePath, targetPath string, createDir bool) (string, error) {
	intoFolder := strings.HasSuffix(targetPath, `\`) || strings.HasSuffix(targetPath, "/")
	if ti, err := os.Stat(targetPath); err == nil && ti.IsDir() {
		intoFolder = true
	}
	if !intoFolder {
		return targetPath, nil
	}
	if createDir {
		if err := makeFolder(targetPath); err != nil {
			return "", fmt.Errorf("cannot create the target folder: %w", err)
		}
	}
	targetPath = filepath.Join(targetPath, filepath.Base(sourcePath))
	if err := refuseCopyPaths(verb, sourcePath, targetPath); err != nil {
		return "", err
	}
	return targetPath, nil
}

// copyRunStats is what one copy run did and did not do (COPY-06). Every file
// that was not copied is counted under the reason, printed as it happens, and
// decides the verdict: a run that left any file behind for any reason other
// than "already there" is not a finished copy, and it says so with exit 2
// instead of "Done".
type copyRunStats struct {
	verb string

	copied          atomic.Int64
	copiedBytes     atomic.Int64
	resumed         atomic.Int64
	verified        atomic.Int64
	verifyFailed    atomic.Int64
	alreadyThere    atomic.Int64
	kept            atomic.Int64
	unverified      atomic.Int64
	failed          atomic.Int64
	damagedSkipped  atomic.Int64
	collisions      atomic.Int64
	partialsSkipped atomic.Int64
	specialSkipped  atomic.Int64
	// retryable counts failures a damaged-disk retry can help with: stalls
	// and device-level I/O errors, never a locked file or a full disk.
	retryable atomic.Int64

	mu    sync.Mutex
	notes []string

	// listedFailed: sources the `progress` events listed as failed, under mu.
	listedFailed map[string]bool

	// diskFull is the disk-full errno of the first failed file that reported
	// one, written under mu; 0 when none did. finish returns it, so the refusal
	// says the drive is full (CLI-EVENT-STREAM rule 17, volume-full).
	diskFull syscall.Errno

	// inUse is the sharing or lock violation of the first failed file that
	// reported one, written under mu; 0 when none did. finish returns it when no
	// disk-full errno was kept, so the refusal says a file is open in another
	// program (CLI-EVENT-STREAM rule 17, file-in-use).
	inUse syscall.Errno

	// causes keeps the first failed file's error that has a specific exit class
	// (SP-0195), so a summary that counts files still exits with the class of
	// what went wrong: a device error is 14, a refused write 12.
	causes causeKeeper

	// excludes counts directories and files omitted by --exclude-dir /
	// --exclude-file rules for this run (FILEDO-0359).
	excludes *copyExcludeTracker

	// host routes global reads/writes and output; nil keeps CLI behavior.
	host *copyHost
}

// maxCopyNotes is how many problems the summary repeats.
const maxCopyNotes = 20

func newCopyRunStats(verb string) *copyRunStats {
	return newCopyRunStatsWithHost(verb, nil)
}

func newCopyRunStatsWithHost(verb string, host *copyHost) *copyRunStats {
	return &copyRunStats{
		verb:     verb,
		excludes: newCopyExcludeTrackerWithHost(host.copyFlags().Excludes, host),
		host:     host,
	}
}

// note prints a problem at once and keeps the first few for the summary.
func (s *copyRunStats) note(line string) {
	s.host.printf("\n%s\n", line)
	s.mu.Lock()
	if len(s.notes) < maxCopyNotes {
		s.notes = append(s.notes, line)
	}
	s.mu.Unlock()
}

// recordFailure counts a file that could not be copied.
func (s *copyRunStats) recordFailure(path string, err error) {
	if isStopError(err) {
		return
	}
	s.failed.Add(1)
	if isVerifyMismatch(err) {
		s.verifyFailed.Add(1)
	} else if isCopyStall(err) || isDeviceIOError(err) {
		s.retryable.Add(1)
	}
	s.keepDiskFull(err)
	s.keepInUse(err)
	s.causes.keep(err)
	s.host.recordItem("failed", path, err.Error())
	s.note(fmt.Sprintf("FAILED: %s: %v", path, err))
}

// keepListedFailed remembers a source the `progress` events already listed as
// failed, so that the safe retry does not list it again.
func (s *copyRunStats) keepListedFailed(path string) {
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.listedFailed == nil {
		s.listedFailed = map[string]bool{}
	}
	s.listedFailed[path] = true
}

// keepDiskFull remembers the disk-full errno of the first failed file that
// reports one. A count does not carry the errno, and without it a full
// destination ends as an untyped refusal.
func (s *copyRunStats) keepDiskFull(err error) {
	var errno syscall.Errno
	if !errors.As(err, &errno) || !isDiskFullError(err) {
		return
	}
	s.mu.Lock()
	if s.diskFull == 0 {
		s.diskFull = errno
	}
	s.mu.Unlock()
}

// keepInUse remembers the sharing or lock violation of the first failed file
// that reports one, for the same reason keepDiskFull keeps its errno: a count
// does not carry it, and without it a file held open ends as an untyped refusal.
func (s *copyRunStats) keepInUse(err error) {
	errno := fileInUseErrno(err)
	if errno == 0 {
		return
	}
	s.mu.Lock()
	if s.inUse == 0 {
		s.inUse = errno
	}
	s.mu.Unlock()
}

// recordCopied counts a finished file.
func (s *copyRunStats) recordCopied(size int64) {
	s.copied.Add(1)
	s.copiedBytes.Add(size)
}

// recordResumed counts a file that continued from an interrupted checkpoint.
func (s *copyRunStats) recordResumed() {
	s.resumed.Add(1)
}

// recordVerified counts a file that passed unbuffered read-back verification.
func (s *copyRunStats) recordVerified() {
	s.verified.Add(1)
}

// admit applies a skip decision: it counts what is skipped and reports
// whether the file is to be copied.
func (s *copyRunStats) admit(v skipVerdict, src, dst string, err error) bool {
	if jsonRefusalReason(err) == reasonProtectedTarget {
		s.recordFailure(dst, err)
		return false
	}
	switch v {
	case copyNeeded, copyReplaceEmpty:
		return true
	case skipAlreadyCopied:
		s.alreadyThere.Add(1)
	case skipTargetDiffers:
		s.kept.Add(1)
		s.host.recordKeptClash()
		why := "already exists with a different size or time"
		if di, derr := os.Lstat(dst); derr == nil && di.IsDir() {
			why = "is a folder where the source has a file"
		}
		s.host.recordConflictItem("kept", dst, "", string(ConflictKeep), why)
		s.note(fmt.Sprintf("KEPT: %s %s and was not overwritten", dst, why))
	default:
		s.unverified.Add(1)
		reason := "could not check destination"
		if err != nil {
			reason = err.Error()
		}
		s.host.recordItem("skipped", dst, reason)
		s.note(fmt.Sprintf("NOT CHECKED: %s could not be looked at (%v) - skipped, not overwritten", dst, err))
	}
	return false
}

// recordDamagedSkip counts a source the skip list names.
func (s *copyRunStats) recordDamagedSkip(path, listPath string) {
	s.damagedSkipped.Add(1)
	s.host.recordItem("skipped", path, "on damaged-file list")
	s.note(fmt.Sprintf("SKIPPED: %s is on the damaged-file list %s", path, listPath))
}

// recordCollision counts a source whose name folds onto another's.
func (s *copyRunStats) recordCollision(path, winner string) {
	s.collisions.Add(1)
	s.host.recordItem("skipped", path, "case-insensitive name collision")
	s.note(fmt.Sprintf("NAME COLLISION: %s and %s differ only in case and would land on one target name - only %s is copied", path, winner, winner))
}

// recordPartialSource counts a source that is an unfinished copy itself.
func (s *copyRunStats) recordPartialSource(path string) {
	s.partialsSkipped.Add(1)
	s.host.recordItem("skipped", path, "unfinished partial copy")
	s.note(fmt.Sprintf("SKIPPED: %s is an unfinished copy (%s) and is not copied", path, partialSuffix))
}

// recordSpecial counts a source that is not a regular file - above all a
// junction or a directory link inside the tree, whose subtree is not walked.
// It is something left behind, so it counts toward incomplete() (AUD-07-F1).
func (s *copyRunStats) recordSpecial(path string) {
	s.specialSkipped.Add(1)
	s.host.recordItem("skipped", path, "not a regular file (link/junction)")
	s.note(fmt.Sprintf("SKIPPED: %s is not a regular file (a junction or link is not followed) - not copied", path))
}

// incomplete is the number of files the run left behind.
func (s *copyRunStats) incomplete() int64 {
	return s.kept.Load() + s.unverified.Load() + s.failed.Load() + s.damagedSkipped.Load() + s.collisions.Load() +
		s.specialSkipped.Load()
}

// wantsSafeRetry: the run failed files a damaged-disk pass could still get.
func (s *copyRunStats) wantsSafeRetry() bool {
	return s.retryable.Load() > 0 && !s.host.stopRequested()
}

// finish prints the summary, records the numbers and returns the run's
// answer: nil when every file is at the target, an error (exit 2) naming the
// counts when any is not. A stopped run returns nil - its verdict is
// `Stopped`, and "Error: stopped" would be noise.
func (s *copyRunStats) finish() error {
	s.host.recordNumber("copiedFiles", s.copied.Load())
	s.host.recordNumber("copiedBytes", s.copiedBytes.Load())
	s.host.recordNumber("alreadyThereFiles", s.alreadyThere.Load())
	s.host.recordNumber("keptFiles", s.kept.Load())
	s.host.recordNumber("uncheckedFiles", s.unverified.Load())
	s.host.recordNumber("failedFiles", s.failed.Load())
	s.host.recordNumber("damagedSkippedFiles", s.damagedSkipped.Load())
	s.host.recordNumber("nameCollisions", s.collisions.Load())
	s.host.recordNumber("notRegularFiles", s.specialSkipped.Load())
	policy := s.host.copyFlags().ConflictPolicy
	if policy != ConflictDefault {
		s.host.recordData("conflictPolicy", string(policy))
	}
	s.excludes.recordOutcomeTo(s.host)

	s.host.printf("\n%s summary: %d copied (%s), %d already at the target",
		s.verb, s.copied.Load(), formatFileSize(s.copiedBytes.Load()), s.alreadyThere.Load())
	if exText := s.excludes.summaryText(); exText != "" {
		s.host.printf(", %s", exText)
	}
	if r := s.resumed.Load(); r > 0 {
		s.host.recordNumber("resumedFiles", r)
		s.host.printf(", %d resumed", r)
	}
	if s.host.isVerified() || s.verified.Load() > 0 || s.verifyFailed.Load() > 0 {
		v := s.verified.Load()
		vf := s.verifyFailed.Load()
		s.host.recordNumber("verifiedFiles", v)
		s.host.recordNumber("verifyFailedFiles", vf)
		s.host.printf(", %d verified", v)
	}
	parts := s.problemParts()
	if len(parts) > 0 {
		s.host.printf(", %s", strings.Join(parts, ", "))
	}
	s.host.println()
	if n := s.partialsSkipped.Load(); n > 0 {
		s.host.printf("  %d unfinished copies (%s) in the source were not copied\n", n, partialSuffix)
	}

	suggestedResume := ""
	if !s.host.isIsolated() {
		suggestedResume = buildResumeSuggestedCommand(activeRawDispatchArgs())
	}
	if s.host.stopRequested() {
		s.host.recordNext(outcomeNext{Resumable: true, AllowOption: "--resume", SuggestedCommand: suggestedResume, Hint: "Re-run with --resume to continue from the last checkpoint."})
		s.host.printf("Stopped before the end - the files copied so far are complete; nothing half-written is left under a final name.\n")
		return nil
	}
	if s.host.timeBudgetExpired() {
		s.host.recordNext(outcomeNext{Resumable: true, AllowOption: "--resume", SuggestedCommand: suggestedResume, Hint: "Re-run with --resume to continue from the last checkpoint."})
		return guardBudgetErr(fmt.Sprintf("copied %d file(s) (%s)", s.copied.Load(), formatBytesInt64(s.copiedBytes.Load())))
	}
	if s.incomplete() == 0 {
		return nil
	}
	s.mu.Lock()
	notes := append([]string(nil), s.notes...)
	diskFull := s.diskFull
	inUse := s.inUse
	s.mu.Unlock()
	if s.kept.Load() > 0 {
		s.host.recordNext(outcomeNext{AllowOption: "replace", Hint: "Pass replace to overwrite differing target files (previous versions go to the Recycle Bin)."})
	}
	if s.wantsSafeRetry() {
		s.host.recordNext(outcomeNext{Retryable: true, Resumable: true, AllowOption: "--resume", SuggestedCommand: suggestedResume, SuggestedMode: "safecopy", Hint: "Retry with safecopy or --resume to recover remaining files."})
	}
	if inUse != 0 {
		s.host.recordNext(outcomeNext{Retryable: true, Hint: "Close the program holding the target file and retry."})
	}
	if len(notes) > 0 {
		s.host.printf("Files that are not at the target:\n")
		for _, n := range notes {
			s.host.printf("  %s\n", n)
		}
		if int64(len(notes)) < s.incomplete() {
			s.host.printf("  .. and %d more\n", s.incomplete()-int64(len(notes)))
		}
	}
	summary := fmt.Sprintf("%s incomplete: %s", s.verb, strings.Join(parts, ", "))
	if cause := s.causes.get(); jsonRefusalReason(cause) == reasonProtectedTarget {
		return fmt.Errorf("%s: %w", summary, cause)
	}
	if vf := s.verifyFailed.Load(); vf > 0 && s.incomplete() == vf {
		if cause := s.causes.get(); isVerifyMismatch(cause) {
			return fmt.Errorf("%s: %w", summary, cause)
		}
		return defectf("%s", summary)
	}
	err := errors.New(summary)
	switch {
	case diskFull != 0:
		// The errno itself, not the write error: a write error names the target
		// path, and this message reaches the event stream. The errno also gives
		// the exit class 13 (insufficient storage) and the token volume-full.
		err = fmt.Errorf("%s: %w", summary, diskFull)
	case inUse != 0:
		// The errno alone, as above: it gives the token file-in-use, and the
		// path stays out of it.
		err = fmt.Errorf("%s: %w", summary, inUse)
	}
	// The class of the first specific cause wins over a plain summary, so a
	// device error among the failed files ends 14 and the token, if any, stays.
	return s.causes.classify(err)
}

func (s *copyRunStats) problemParts() []string {
	var parts []string
	add := func(n int64, what string) {
		if n > 0 {
			parts = append(parts, fmt.Sprintf("%d %s", n, what))
		}
	}
	add(s.failed.Load(), "failed")
	add(s.verifyFailed.Load(), "failed read-back verification")
	add(s.kept.Load(), "kept because the target differs")
	add(s.unverified.Load(), "could not be checked at the target")
	add(s.damagedSkipped.Load(), "skipped as damaged")
	add(s.collisions.Load(), "name collisions")
	add(s.specialSkipped.Load(), "not regular files (links are not followed)")
	return parts
}

// caseCollisionLosers reads dir's names and returns every entry whose name
// folds (case-insensitively) onto an earlier entry's, mapped to that earlier
// name (COPY-14). A case-sensitive folder or an SMB share can hold `A.txt`
// and `a.txt`; a Windows target cannot, and copying both would leave the last
// one written - or, with parallel workers, an interleaving of the two.
// `f.` and `f` do not collide: fsx.Child reads and writes such names as they
// are (AUD-07-F2, FILEDO-0994).
func caseCollisionLosers(dir string) map[string]string {
	f, err := os.Open(dir)
	if err != nil {
		return nil
	}
	names, err := f.Readdirnames(-1)
	f.Close()
	if err != nil || len(names) < 2 {
		return nil
	}
	sort.Strings(names) // the order filepath.Walk visits them in
	seen := make(map[string]string, len(names))
	var losers map[string]string
	for _, n := range names {
		k := strings.ToLower(n)
		if first, ok := seen[k]; ok {
			if losers == nil {
				losers = make(map[string]string)
			}
			losers[fsx.Child(dir, n)] = fsx.Child(dir, first)
			continue
		}
		seen[k] = n
	}
	return losers
}

// caseCollisionIndex remembers the losers of every directory a walk has
// entered. It holds only colliding names, so it stays empty on an ordinary
// tree.
type caseCollisionIndex struct {
	mu     sync.Mutex
	losers map[string]string
}

func (c *caseCollisionIndex) scanDir(dir string) {
	l := caseCollisionLosers(dir)
	if len(l) == 0 {
		return
	}
	c.mu.Lock()
	if c.losers == nil {
		c.losers = make(map[string]string)
	}
	for k, v := range l {
		c.losers[k] = v
	}
	c.mu.Unlock()
}

// winner returns the name path collides with, if it lost.
func (c *caseCollisionIndex) winner(path string) (string, bool) {
	c.mu.Lock()
	defer c.mu.Unlock()
	w, ok := c.losers[path]
	return w, ok
}
