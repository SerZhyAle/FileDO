package fileduplicates

import (
	"bufio"
	"bytes"
	"context"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"os"
	"path/filepath"
	"sort"
	"strings"
	"time"
)

// ActionItem records one duplicate victim that was deleted or moved.
type ActionItem struct {
	Action              string // "deleted" or "moved"
	Path                string
	Destination         string // non-empty when Action == "moved"
	OriginalDestination string // non-empty when conflict policy renamed/replaced
	Policy              string // applied conflict policy when a collision occurred
	Size                int64
}

// ActionSummary counts what the delete or move phase did.
type ActionSummary struct {
	Deleted          int             // victims removed
	Moved            int             // victims moved to the target folder
	Replaced         int             // victims that replaced an existing file at TargetDir
	Renamed          int             // victims moved under a numbered suffix due to collision
	Kept             int             // victims skipped by --on-conflict keep
	SkippedOlder     int             // victims skipped by --on-conflict newer (older source)
	SkippedTie       int             // victims skipped by --on-conflict newer (equal mtime tie)
	Skipped          int             // declined at the prompt, already gone, changed since preview, conflict-skipped, or one file under two names
	StaleSkipped     int             // victims skipped because a file changed, was replaced, or disappeared since preview
	Refused          int             // not touched because the check right before it failed
	Failed           int             // the delete or move itself failed
	ConflictFailed   bool            // stopped early due to --on-conflict fail
	FreedBytes       int64           // bytes of the removed or moved victims
	Stopped          bool            // the run was asked to stop before the end
	Archive          ArchiveSummary  // backup archive created and verified under ArchiveDeleteAction
	RemovedEmptyDirs []string        // empty directories removed under --prune-empty-dirs
	RemainingPaths   []string        // untouched duplicate paths left when archive-del aborts early
	ActedItems       []ActionItem    // files deleted or moved
	SkippedItems     []PlanSkipItem  // files skipped with reasons
	FailedItems      []PlanErrorItem // files that failed or were refused
}

// problems is the number of victims the run was asked to handle and could
// not: a refusal or a failure. Any of them ends the run as an error.
func (s ActionSummary) problems() int { return s.Refused + s.Failed }

// runState is one run's shared machinery: the stop request and the one
// reader every prompt of the run shares.
type runState struct {
	opts   *DuplicateOptions
	reader *bufio.Reader
	eof    bool
	roots  []string
	prefer *preferDirMatcher
	// onlineRead collects the online-only files this run read; nil elsewhere.
	onlineRead map[string]bool
}

func newRunState(opts *DuplicateOptions) *runState {
	return &runState{opts: opts}
}

// stopped reports whether the run was asked to end (DUP-07).
func (rs *runState) stopped() bool {
	if rs.opts.Context != nil && rs.opts.Context.Err() != nil {
		return true
	}
	return rs.opts.Stop != nil && rs.opts.Stop()
}

func (rs *runState) context() context.Context {
	if rs.opts.Context != nil {
		return rs.opts.Context
	}
	return context.Background()
}

// ask prints a question and reads one line. End of input is "no", always
// (DUP-03): a closed stdin must never be read as consent, and once it is
// closed nothing further is asked.
func (rs *runState) ask(question string) (answer string, ok bool) {
	if rs.eof {
		return "", false
	}
	if rs.reader == nil {
		var in io.Reader = os.Stdin
		if rs.opts.Input != nil {
			in = rs.opts.Input
		}
		rs.reader = bufio.NewReader(in)
	}
	fmt.Print(question)
	line, err := rs.reader.ReadString('\n')
	if err != nil && strings.TrimSpace(line) == "" {
		rs.eof = true
		fmt.Println()
		return "", false
	}
	return strings.TrimSpace(line), true
}

// confirmProtected guards the places a person has to confirm by hand (DUP-06):
// -y does not cover them, and with nobody to ask the run is refused before it
// touches anything. where names the location, reason says why it is guarded.
func (rs *runState) confirmProtected(where, reason string) error {
	word := "DELETE"
	if rs.opts.Action == MoveAction {
		word = "MOVE"
	}
	if !rs.opts.Interactive {
		return &UsageError{Msg: fmt.Sprintf(
			"check-duplicates: refusing to %s duplicates in %s (%s) without an interactive confirmation; "+
				"-y does not cover this location. Run it from a console, or point it at a folder below it",
			strings.ToLower(word), where, reason)}
	}
	fmt.Printf("\n!!! PROTECTED LOCATION: %s is %s.\n", where, reason)
	fmt.Printf("Removing duplicates here needs a confirmation that -y does not give.\n")
	answer, ok := rs.ask(fmt.Sprintf("Type %s to continue: ", word))
	if !ok || answer != word {
		return fmt.Errorf("check-duplicates: cancelled - nothing was %s", pastTense(rs.opts.Action))
	}
	return nil
}

func pastTense(a DuplicateAction) string {
	if a == MoveAction {
		return "moved"
	}
	return "deleted"
}

// pathLess orders paths the way Windows compares names - case-insensitively -
// with the exact spelling as the tie-break, so the order is total.
func pathLess(a, b string) bool {
	la, lb := strings.ToLower(a), strings.ToLower(b)
	if la != lb {
		return la < lb
	}
	return a < b
}

// planGroup sorts a group so its first file is the one the rule keeps, and
// marks it. Newest and oldest compare creation times (DUP-09); a tie - and
// copies extracted from one archive do tie - is broken on the path, so the
// keeper is the same on every run.
func planGroup(group []DuplicateFileInfo, mode DuplicateSelectionMode) {
	planGroupWithPrefer(group, mode, nil)
}

// planGroupWithPrefer applies --prefer-dir priority tiers first (earlier
// preferred folders win over later ones, and any preferred folder wins over
// non-preferred folders), falling back to mode and path order on ties within
// the same tier (FILEDO-0332).
func planGroupWithPrefer(group []DuplicateFileInfo, mode DuplicateSelectionMode, prefer *preferDirMatcher) {
	sort.SliceStable(group, func(i, j int) bool {
		a, b := group[i], group[j]
		if prefer != nil {
			ta, tb := prefer.tierOf(a.Path), prefer.tierOf(b.Path)
			if ta != tb {
				return ta < tb
			}
		}
		switch mode {
		case OldestAsOriginal:
			if !a.CreatedTime.Equal(b.CreatedTime) {
				return a.CreatedTime.Before(b.CreatedTime)
			}
		case NewestAsOriginal:
			if !a.CreatedTime.Equal(b.CreatedTime) {
				return a.CreatedTime.After(b.CreatedTime)
			}
		case LastAlphaAsOriginal:
			return pathLess(b.Path, a.Path)
		}
		return pathLess(a.Path, b.Path)
	})
	for i := range group {
		group[i].IsOriginal = i == 0
	}
}

// planGroups plans every group and orders the groups by their keeper, so the
// report and the prompts come in the same order on every run.
func planGroups(groups [][]DuplicateFileInfo, mode DuplicateSelectionMode) {
	planGroupsWithPrefer(groups, mode, nil)
}

func planGroupsWithPrefer(groups [][]DuplicateFileInfo, mode DuplicateSelectionMode, prefer *preferDirMatcher) {
	for _, g := range groups {
		planGroupWithPrefer(g, mode, prefer)
	}
	sort.SliceStable(groups, func(i, j int) bool {
		return pathLess(groups[i][0].Path, groups[j][0].Path)
	})
}

// compareBuf is the chunk size of the byte comparison.
const compareBuf = 1 << 20

// sameContent compares two files byte for byte, without any cache: the proof
// that has to hold immediately before a duplicate is deleted or moved (DUP-01,
// DUP-05, DUP-15). A stop request ends it with ErrStopped.
func sameContent(a, b string, stop func() bool) (bool, error) {
	fa, err := os.Open(a)
	if err != nil {
		return false, err
	}
	defer fa.Close()
	fb, err := os.Open(b)
	if err != nil {
		return false, err
	}
	defer fb.Close()

	ia, err := fa.Stat()
	if err != nil {
		return false, err
	}
	ib, err := fb.Stat()
	if err != nil {
		return false, err
	}
	if !ia.Mode().IsRegular() || !ib.Mode().IsRegular() {
		return false, errors.New("not a regular file")
	}
	if ia.Size() != ib.Size() {
		return false, nil
	}

	bufA := make([]byte, compareBuf)
	bufB := make([]byte, compareBuf)
	for {
		if stop != nil && stop() {
			return false, ErrStopped
		}
		na, ea := io.ReadFull(fa, bufA)
		nb, eb := io.ReadFull(fb, bufB)
		if na != nb || !bytes.Equal(bufA[:na], bufB[:nb]) {
			return false, nil
		}
		endA := ea == io.EOF || ea == io.ErrUnexpectedEOF
		endB := eb == io.EOF || eb == io.ErrUnexpectedEOF
		if ea != nil && !endA {
			return false, ea
		}
		if eb != nil && !endB {
			return false, eb
		}
		if endA || endB {
			return endA && endB, nil
		}
	}
}

// errVerify marks a victim left alone because the check right before its
// removal failed: the keeper is gone, or the two files are not the same.
var errVerify = errors.New("not verified")

// errKeeperGone is the refusal that ends a whole group: its kept copy is gone.
var errKeeperGone = errors.New("not verified: the kept copy is gone")

// verifyPair is the check made immediately before one victim is removed:
// the keeper still exists, the victim's size and file identity still match,
// the victim is not the keeper under another name (including hard links),
// and the two are identical byte for byte right now. skipReason is non-empty
// for a pair that is simply not a pair (the victim is gone, or is the keeper itself).
func (rs *runState) verifyPair(keeper, victim DuplicateFileInfo) (skipReason string, err error) {
	vi, verr := os.Lstat(victim.Path)
	if verr != nil {
		if errors.Is(verr, fs.ErrNotExist) {
			return "missing", nil
		}
		return "", fmt.Errorf("%w: cannot read %s: %v", errVerify, victim.Path, verr)
	}
	if !vi.Mode().IsRegular() {
		return "", fmt.Errorf("%w: %s is no longer a regular file", errVerify, victim.Path)
	}
	if victim.Size > 0 && vi.Size() != victim.Size {
		return "", fmt.Errorf("%w: %s changed size since scan (%d -> %d)", errVerify, victim.Path, victim.Size, vi.Size())
	}
	ki, kerr := os.Lstat(keeper.Path)
	if kerr != nil {
		return "", fmt.Errorf("%w: %s (%v)", errKeeperGone, keeper.Path, kerr)
	}
	if !ki.Mode().IsRegular() {
		return "", fmt.Errorf("%w: %s is no longer a regular file", errKeeperGone, keeper.Path)
	}
	if keeper.Size > 0 && ki.Size() != keeper.Size {
		return "", fmt.Errorf("%w: kept copy %s changed size since scan (%d -> %d)", errVerify, keeper.Path, keeper.Size, ki.Size())
	}
	if victim.identified {
		liveVictim := fileInfoFrom(victim.Path, vi)
		if ierr := identify(&liveVictim); ierr != nil {
			return "", fmt.Errorf("%w: cannot verify identity of %s: %v", errVerify, victim.Path, ierr)
		}
		if liveVictim.identified &&
			(liveVictim.VolSerial != victim.VolSerial ||
				liveVictim.FileIndex != victim.FileIndex ||
				!liveVictim.ChangeTime.Equal(victim.ChangeTime)) {
			return "", fmt.Errorf("%w: %s changed identity or content since scan", errVerify, victim.Path)
		}
	}
	if keeper.identified {
		liveKeeper := fileInfoFrom(keeper.Path, ki)
		if ierr := identify(&liveKeeper); ierr != nil {
			return "", fmt.Errorf("%w: %s (%v)", errKeeperGone, keeper.Path, ierr)
		}
		if liveKeeper.identified &&
			(liveKeeper.VolSerial != keeper.VolSerial || liveKeeper.FileIndex != keeper.FileIndex) {
			return "", fmt.Errorf("%w: kept copy %s changed identity since scan", errVerify, keeper.Path)
		}
	}
	if sameObject(keeper.Path, victim.Path) {
		return "same_file", nil
	}
	same, cerr := sameContent(keeper.Path, victim.Path, rs.stopped)
	if cerr != nil {
		if errors.Is(cerr, ErrStopped) {
			return "", cerr
		}
		return "", fmt.Errorf("%w: cannot compare %s with %s: %v", errVerify, victim.Path, keeper.Path, cerr)
	}
	if !same {
		return "", fmt.Errorf("%w: %s differs from the kept copy %s", errVerify, victim.Path, keeper.Path)
	}
	return "", nil
}

// maxMoveNames bounds the search for a free name in the target folder.
const maxMoveNames = 10000

// moveModTimeTolerance matches FileDO's filesystem timestamp granularity
// tolerance (2 s for FAT/exFAT/SMB) for --on-conflict newer.
const moveModTimeTolerance = 2 * time.Second

type moveTargetResult struct {
	dst        string
	origDst    string
	policy     string
	replaced   bool
	renamed    bool
	skipped    bool
	skipReason string
}

// moveToTarget moves one victim into the target folder under its own name,
// or the first free `name_(n).ext`. It never replaces a file: a name that is
// taken - before the move, or by a file that appears during it - moves on to
// the next one. Any error other than "does not exist" while probing a name
// ends the search (DUP-04).
func (rs *runState) moveToTarget(src string, size int64) (string, error) {
	res, err := rs.moveToTargetEx(src, size)
	return res.dst, err
}

func (rs *runState) moveSingleNoReplace(src, dst string, size int64) error {
	if rs.opts.MoveFunc != nil {
		return rs.opts.MoveFunc(rs.context(), src, dst, size)
	}
	return moveNoReplace(rs.context(), src, dst, rs.stopped)
}

func (rs *runState) moveSingleReplace(src, dst string, size int64) error {
	if rs.opts.ReplaceMoveFunc != nil {
		return rs.opts.ReplaceMoveFunc(rs.context(), src, dst, size)
	}
	if info, err := os.Lstat(dst); err == nil && !info.IsDir() && info.Mode().Perm()&0o200 == 0 {
		_ = os.Chmod(dst, info.Mode().Perm()|0o200)
	}
	if err := os.Remove(dst); err != nil && !errors.Is(err, fs.ErrNotExist) {
		return err
	}
	return rs.moveSingleNoReplace(src, dst, size)
}

func (rs *runState) moveToTargetEx(src string, size int64) (moveTargetResult, error) {
	fileName := filepath.Base(src)
	ext := filepath.Ext(fileName)
	stem := fileName[:len(fileName)-len(ext)]

	if rs.opts.ConflictPolicy == ConflictDefault {
		for n := 0; n < maxMoveNames; n++ {
			name := fileName
			if n > 0 {
				name = fmt.Sprintf("%s_(%d)%s", stem, n, ext)
			}
			dst := filepath.Join(rs.opts.TargetDir, name)
			if _, err := os.Lstat(dst); err == nil {
				continue
			} else if !errors.Is(err, fs.ErrNotExist) {
				return moveTargetResult{}, err
			}
			err := rs.moveSingleNoReplace(src, dst, size)
			if err == nil {
				return moveTargetResult{dst: dst}, nil
			}
			if isDestinationExists(err) {
				continue
			}
			return moveTargetResult{}, err
		}
		return moveTargetResult{}, fmt.Errorf("no free name for %s in %s after %d tries", fileName, rs.opts.TargetDir, maxMoveNames)
	}

	baseDst := filepath.Join(rs.opts.TargetDir, fileName)
	for attempt := 0; attempt < 5; attempt++ {
		dstInfo, lerr := os.Lstat(baseDst)
		if errors.Is(lerr, fs.ErrNotExist) {
			err := rs.moveSingleNoReplace(src, baseDst, size)
			if err == nil {
				return moveTargetResult{dst: baseDst}, nil
			}
			if isDestinationExists(err) {
				continue
			}
			return moveTargetResult{}, err
		}
		if lerr != nil {
			return moveTargetResult{}, lerr
		}

		// baseDst already exists.
		if sameObject(src, baseDst) {
			return moveTargetResult{origDst: baseDst, skipped: true, skipReason: "same_file"}, nil
		}

		switch rs.opts.ConflictPolicy {
		case ConflictFail:
			return moveTargetResult{}, fmt.Errorf("%w: destination %q already exists", ErrConflict, baseDst)

		case ConflictKeep:
			return moveTargetResult{
				origDst:    baseDst,
				policy:     string(ConflictKeep),
				skipped:    true,
				skipReason: "kept",
			}, nil

		case ConflictNewer:
			srcInfo, serr := os.Lstat(src)
			if serr != nil {
				return moveTargetResult{}, serr
			}
			diff := srcInfo.ModTime().Sub(dstInfo.ModTime())
			if diff < -moveModTimeTolerance {
				return moveTargetResult{
					origDst:    baseDst,
					policy:     string(ConflictNewer),
					skipped:    true,
					skipReason: "skipped-older",
				}, nil
			}
			if diff <= moveModTimeTolerance {
				return moveTargetResult{
					origDst:    baseDst,
					policy:     string(ConflictNewer),
					skipped:    true,
					skipReason: "skipped-tie",
				}, nil
			}
			if dstInfo.IsDir() || !dstInfo.Mode().IsRegular() {
				return moveTargetResult{}, fmt.Errorf("cannot replace non-file destination %q", baseDst)
			}
			if err := rs.moveSingleReplace(src, baseDst, size); err != nil {
				return moveTargetResult{}, err
			}
			return moveTargetResult{
				dst:      baseDst,
				origDst:  baseDst,
				policy:   string(ConflictNewer),
				replaced: true,
			}, nil

		case ConflictReplace:
			if dstInfo.IsDir() || !dstInfo.Mode().IsRegular() {
				return moveTargetResult{}, fmt.Errorf("cannot replace non-file destination %q", baseDst)
			}
			if err := rs.moveSingleReplace(src, baseDst, size); err != nil {
				return moveTargetResult{}, err
			}
			return moveTargetResult{
				dst:      baseDst,
				origDst:  baseDst,
				policy:   string(ConflictReplace),
				replaced: true,
			}, nil

		case ConflictRename:
			renStem := stem
			renExt := ext
			if renStem == "" && renExt != "" {
				renStem = fileName
				renExt = ""
			}
			for n := 2; n < maxMoveNames+2; n++ {
				cand := filepath.Join(rs.opts.TargetDir, fmt.Sprintf("%s (%d)%s", renStem, n, renExt))
				if _, err := os.Lstat(cand); err == nil {
					continue
				} else if !errors.Is(err, fs.ErrNotExist) {
					return moveTargetResult{}, err
				}
				err := rs.moveSingleNoReplace(src, cand, size)
				if err == nil {
					return moveTargetResult{
						dst:     cand,
						origDst: baseDst,
						policy:  string(ConflictRename),
						renamed: true,
					}, nil
				}
				if isDestinationExists(err) {
					continue
				}
				return moveTargetResult{}, err
			}
			return moveTargetResult{}, fmt.Errorf("no free numbered name for %s in %s after %d tries", fileName, rs.opts.TargetDir, maxMoveNames)
		}
	}
	return moveTargetResult{}, fmt.Errorf("could not resolve destination %q after repeated concurrent collisions", baseDst)
}

// prepareTarget creates the move target folder before anything is moved.
func (o DuplicateOptions) prepareTarget() error {
	if o.Action != MoveAction {
		return nil
	}
	if strings.TrimSpace(o.TargetDir) == "" {
		return &UsageError{Msg: "check-duplicates: 'move' needs a target folder"}
	}
	if err := os.MkdirAll(o.TargetDir, 0o755); err != nil {
		return fmt.Errorf("cannot create the move target %s: %w", o.TargetDir, err)
	}
	if fi, err := os.Stat(o.TargetDir); err != nil || !fi.IsDir() {
		return fmt.Errorf("the move target %s is not a folder", o.TargetDir)
	}
	return nil
}

// ProcessDuplicateGroups keeps one file of every group - the one the rule
// picks - and deletes or moves the others.
//
// Every victim is handled in the same order: stop request, prompt (unless
// -y), the check made immediately before the removal (keeper present, not the
// same file, identical byte for byte), then the delete or the no-replace move.
// Nothing is removed on the strength of a hash alone. A refusal or a failure
// is counted, and any of them makes the run end with an error; a stop ends it
// with ErrStopped after saying what was already done.
func ProcessDuplicateGroups(duplicateGroups [][]DuplicateFileInfo, options DuplicateOptions) (ActionSummary, error) {
	if err := options.Validate(); err != nil {
		return ActionSummary{}, err
	}
	if err := options.CheckConsent(); err != nil {
		return ActionSummary{}, err
	}
	rs := newRunState(&options)
	if len(options.PreferDirs) > 0 {
		rs.prefer = newPreferDirMatcher(options.PreferDirs)
	}
	return rs.guardAndProcess(duplicateGroups)
}

// guardAndProcess is the entry for groups that did not come from a scan of
// one root: a file inside the Windows folder or a Program Files folder needs
// the typed confirmation first (DUP-06), and the move target is created before
// anything moves.
func (rs *runState) guardAndProcess(groups [][]DuplicateFileInfo) (ActionSummary, error) {
	if rs.opts.Action != NoAction {
		if where, reason, found := firstInSystemFolder(groups); found {
			if err := rs.confirmProtected(where, "in "+reason); err != nil {
				return ActionSummary{}, err
			}
		}
		if err := rs.opts.prepareTarget(); err != nil {
			return ActionSummary{}, err
		}
	}
	return rs.process(groups)
}

// firstInSystemFolder finds the first file inside the Windows folder or a
// Program Files folder.
func firstInSystemFolder(groups [][]DuplicateFileInfo) (string, string, bool) {
	inside := systemFolderClassifier()
	for _, g := range groups {
		for _, f := range g {
			if ok, reason := inside(f.Path); ok {
				return f.Path, reason, true
			}
		}
	}
	return "", "", false
}

func (rs *runState) process(duplicateGroups [][]DuplicateFileInfo) (ActionSummary, error) {
	var sum ActionSummary
	opts := rs.opts
	if rs.prefer == nil && len(opts.PreferDirs) > 0 {
		rs.prefer = newPreferDirMatcher(opts.PreferDirs)
	}
	planGroupsWithPrefer(duplicateGroups, opts.SelectionMode, rs.prefer)
	if opts.Action == NoAction || len(duplicateGroups) == 0 {
		return sum, nil
	}
	if opts.PreflightFunc != nil {
		var victims []DuplicateFileInfo
		for _, g := range duplicateGroups {
			if len(g) > 1 {
				victims = append(victims, g[1:]...)
			}
		}
		if err := opts.PreflightFunc(victims); err != nil {
			return sum, err
		}
	}

	if opts.Action == ArchiveDeleteAction {
		return rs.processArchiveDelete(duplicateGroups)
	}

	verb := "Delete"
	if opts.Action == MoveAction {
		verb = "Move"
	}
	fmt.Printf("\nRule: %s.\n", opts.RuleDescription())
	if opts.Action == MoveAction {
		if opts.ConflictPolicy != ConflictDefault {
			fmt.Printf("Duplicates are moved to %s (on-conflict: %s).\n", opts.TargetDir, opts.ConflictPolicy)
		} else {
			fmt.Printf("Duplicates are moved to %s; an existing file there is never replaced.\n", opts.TargetDir)
		}
	}
	if opts.BatchMode {
		fmt.Printf("-y given: no question per file. Each file is still compared byte for byte with the kept copy first.\n")
	}

	total := 0
	for _, g := range duplicateGroups {
		total += len(g) - 1
	}

	var conflictErr error
	var pendingDel []DuplicateFileInfo
	flushPendingDel := func() {
		if len(pendingDel) == 0 {
			return
		}
		batchErrs := opts.DeleteBatchFunc(pendingDel)
		for i, victim := range pendingDel {
			var delErr error
			if i < len(batchErrs) {
				delErr = batchErrs[i]
			}
			if delErr != nil {
				sum.Failed++
				sum.FailedItems = append(sum.FailedItems, PlanErrorItem{Path: victim.Path, Message: delErr.Error()})
				fmt.Fprintf(os.Stderr, "Error deleting file %s: %v\n", victim.Path, delErr)
				continue
			}
			sum.Deleted++
			sum.FreedBytes += victim.Size
			sum.ActedItems = append(sum.ActedItems, ActionItem{Action: "deleted", Path: victim.Path, Size: victim.Size})
			fmt.Printf("Deleted: %s\n", victim.Path)
		}
		pendingDel = pendingDel[:0]
	}

groups:
	for gi, group := range duplicateGroups {
		keeper := group[0]
		fmt.Printf("\nGroup %d of %d: keeping %s\n", gi+1, len(duplicateGroups), keeper.Path)
		for _, victim := range group[1:] {
			if rs.stopped() {
				sum.Stopped = true
				break groups
			}

			if !opts.BatchMode {
				answer, ok := rs.ask(fmt.Sprintf("%s duplicate file: %s? (y/n/a, a=all): ", verb, victim.Path))
				if !ok {
					fmt.Println("No answer (input closed): nothing more is deleted or moved.")
					sum.Skipped += countRemaining(duplicateGroups, gi, victim.Path)
					break groups
				}
				switch strings.ToLower(answer) {
				case "a":
					opts.BatchMode = true
				case "y":
				default:
					fmt.Println("Skipped")
					sum.Skipped++
					sum.SkippedItems = append(sum.SkippedItems, PlanSkipItem{Path: victim.Path, Reason: "declined"})
					continue
				}
			}

			skipReason, err := rs.verifyPair(keeper, victim)
			if errors.Is(err, ErrStopped) {
				sum.Stopped = true
				break groups
			}
			if skipReason != "" {
				sum.Skipped++
				sum.SkippedItems = append(sum.SkippedItems, PlanSkipItem{Path: victim.Path, Reason: skipReason})
				continue
			}
			if err != nil {
				sum.Refused++
				sum.FailedItems = append(sum.FailedItems, PlanErrorItem{Path: victim.Path, Message: err.Error()})
				fmt.Fprintf(os.Stderr, "Refused: %v\n", err)
				if errors.Is(err, errKeeperGone) {
					// Without its keeper the group has nothing left to keep.
					idx := indexOf(group, victim.Path)
					for _, rem := range group[idx+1:] {
						sum.Refused++
						sum.FailedItems = append(sum.FailedItems, PlanErrorItem{Path: rem.Path, Message: err.Error()})
					}
					fmt.Fprintf(os.Stderr, "Group %d skipped: its kept copy is gone.\n", gi+1)
					if opts.StopOnError {
						break groups
					}
					continue groups
				}
				if opts.StopOnError {
					break groups
				}
				continue
			}

			switch opts.Action {
			case DeleteAction:
				if opts.BatchMode && opts.DeleteBatchFunc != nil && !opts.StopOnError {
					pendingDel = append(pendingDel, victim)
					if len(pendingDel) >= 256 {
						flushPendingDel()
					}
					continue
				}
				var delErr error
				if opts.DeleteFunc != nil {
					delErr = opts.DeleteFunc(victim.Path, victim.Size)
				} else {
					delErr = os.Remove(victim.Path)
				}
				if delErr != nil {
					sum.Failed++
					sum.FailedItems = append(sum.FailedItems, PlanErrorItem{Path: victim.Path, Message: delErr.Error()})
					fmt.Fprintf(os.Stderr, "Error deleting file %s: %v\n", victim.Path, delErr)
					if opts.StopOnError {
						break groups
					}
					continue
				}
				sum.Deleted++
				sum.FreedBytes += victim.Size
				sum.ActedItems = append(sum.ActedItems, ActionItem{Action: "deleted", Path: victim.Path, Size: victim.Size})
				fmt.Printf("Deleted: %s\n", victim.Path)
			case MoveAction:
				mres, err := rs.moveToTargetEx(victim.Path, victim.Size)
				if err != nil {
					if errors.Is(err, context.Canceled) || errors.Is(err, ErrStopped) {
						sum.Stopped = true
						break groups
					}
					sum.Failed++
					sum.FailedItems = append(sum.FailedItems, PlanErrorItem{Path: victim.Path, Message: err.Error()})
					fmt.Fprintf(os.Stderr, "Error moving file %s: %v\n", victim.Path, err)
					if errors.Is(err, ErrConflict) {
						sum.ConflictFailed = true
						conflictErr = err
						break groups
					}
					if opts.StopOnError {
						break groups
					}
					continue
				}
				if mres.skipped {
					sum.Skipped++
					switch mres.skipReason {
					case "kept":
						sum.Kept++
					case "skipped-older":
						sum.SkippedOlder++
					case "skipped-tie":
						sum.SkippedTie++
					}
					sum.SkippedItems = append(sum.SkippedItems, PlanSkipItem{
						Path:        victim.Path,
						Destination: mres.origDst,
						Reason:      mres.skipReason,
						Policy:      mres.policy,
					})
					fmt.Printf("Skipped (%s): %s\n", mres.skipReason, victim.Path)
					continue
				}
				sum.Moved++
				if mres.replaced {
					sum.Replaced++
				}
				if mres.renamed {
					sum.Renamed++
				}
				sum.FreedBytes += victim.Size
				sum.ActedItems = append(sum.ActedItems, ActionItem{
					Action:              "moved",
					Path:                victim.Path,
					Destination:         mres.dst,
					OriginalDestination: mres.origDst,
					Policy:              mres.policy,
					Size:                victim.Size,
				})
				fmt.Printf("Moved: %s -> %s\n", victim.Path, mres.dst)
			}
		}
	}
	flushPendingDel()

	if opts.PruneEmptyDirs && !sum.Stopped && len(sum.ActedItems) > 0 {
		stopDirs := append([]string(nil), rs.roots...)
		stopDirs = append(stopDirs, opts.PreferDirs...)
		sum.RemovedEmptyDirs = pruneEmptyDirsAfterAction(sum.ActedItems, rs.roots, stopDirs)
	}

	fmt.Printf("\nDuplicates: %d deleted, %d moved, %d skipped, %d refused, %d failed (of %d).\n",
		sum.Deleted, sum.Moved, sum.Skipped, sum.Refused, sum.Failed, total)

	if sum.Stopped {
		return sum, fmt.Errorf("%w: %d deleted and %d moved before the stop; the rest were not touched",
			ErrStopped, sum.Deleted, sum.Moved)
	}
	if conflictErr != nil {
		return sum, conflictErr
	}
	if n := sum.problems(); n > 0 {
		return sum, fmt.Errorf("%d of %d duplicate(s) could not be %s (%d refused by the check before removal, %d failed)",
			n, total, pastTense(opts.Action), sum.Refused, sum.Failed)
	}
	return sum, nil
}

type archiveDeletePair struct {
	keeper DuplicateFileInfo
	victim DuplicateFileInfo
}

// processArchiveDelete executes the end-to-end verified archive-before-delete
// chain (FILEDO-0332):
//  1. Confirm and verify every (keeper, victim) pair before packing.
//  2. Pack all verified victims into a zip or sealed container and complete full
//     read-back verification through ArchiveFunc; any failure aborts with zero
//     duplicates deleted.
//  3. Re-verify identity/size/hard-links/keeper immediately before removing each
//     victim; if a victim is locked or fails mid-delete, abort before touching
//     remaining duplicates while keeping the verified archive and completed undo
//     entries intact.
//  4. Optionally prune directories that became empty.
func (rs *runState) processArchiveDelete(duplicateGroups [][]DuplicateFileInfo) (ActionSummary, error) {
	var sum ActionSummary
	opts := rs.opts
	if opts.ArchiveFunc == nil {
		return sum, &UsageError{Msg: "check-duplicates: archive-del requires an archive handler"}
	}

	fmt.Printf("\nRule: %s.\n", opts.RuleDescription())
	fmt.Printf("Action: pack verified backup archive, then remove duplicates.\n")
	if opts.BatchMode {
		fmt.Printf("-y given: no question per file. Every duplicate is verified against its kept copy and backed up before removal.\n")
	}

	total := 0
	for _, g := range duplicateGroups {
		total += len(g) - 1
	}

	type objectKey struct {
		vol uint32
		idx uint64
	}
	seenObj := make(map[objectKey]bool)
	var approved []archiveDeletePair

collect:
	for gi, group := range duplicateGroups {
		keeper := group[0]
		fmt.Printf("\nGroup %d of %d: keeping %s\n", gi+1, len(duplicateGroups), keeper.Path)
		for _, victim := range group[1:] {
			if rs.stopped() {
				sum.Stopped = true
				break collect
			}
			if !opts.BatchMode {
				answer, ok := rs.ask(fmt.Sprintf("Archive and delete duplicate file: %s? (y/n/a, a=all): ", victim.Path))
				if !ok {
					fmt.Println("No answer (input closed): nothing was archived or deleted.")
					sum.Skipped += countRemaining(duplicateGroups, gi, victim.Path)
					break collect
				}
				switch strings.ToLower(answer) {
				case "a":
					opts.BatchMode = true
				case "y":
				default:
					fmt.Println("Skipped")
					sum.Skipped++
					sum.SkippedItems = append(sum.SkippedItems, PlanSkipItem{Path: victim.Path, Reason: "declined"})
					continue
				}
			}

			skipReason, err := rs.verifyPair(keeper, victim)
			if errors.Is(err, ErrStopped) {
				sum.Stopped = true
				break collect
			}
			if skipReason != "" {
				sum.Skipped++
				sum.SkippedItems = append(sum.SkippedItems, PlanSkipItem{Path: victim.Path, Reason: skipReason})
				continue
			}
			if err != nil {
				sum.Refused++
				sum.FailedItems = append(sum.FailedItems, PlanErrorItem{Path: victim.Path, Message: err.Error()})
				fmt.Fprintf(os.Stderr, "Refused: %v\n", err)
				if errors.Is(err, errKeeperGone) {
					idx := indexOf(group, victim.Path)
					for _, rem := range group[idx+1:] {
						sum.Refused++
						sum.FailedItems = append(sum.FailedItems, PlanErrorItem{Path: rem.Path, Message: err.Error()})
					}
					continue collect
				}
				continue
			}
			if victim.identified {
				k := objectKey{victim.VolSerial, victim.FileIndex}
				if seenObj[k] {
					sum.Skipped++
					sum.SkippedItems = append(sum.SkippedItems, PlanSkipItem{Path: victim.Path, Reason: "same_file"})
					continue
				}
				seenObj[k] = true
			}
			approved = append(approved, archiveDeletePair{keeper: keeper, victim: victim})
		}
	}

	if sum.Stopped {
		return sum, fmt.Errorf("%w: stopped before archiving; zero duplicates were deleted", ErrStopped)
	}
	if len(approved) == 0 {
		if n := sum.problems(); n > 0 {
			return sum, fmt.Errorf("%d of %d duplicate(s) could not be archived or deleted (%d refused before archiving)",
				n, total, sum.Refused)
		}
		return sum, nil
	}

	victims := make([]DuplicateFileInfo, 0, len(approved))
	for _, p := range approved {
		victims = append(victims, p.victim)
	}

	archSum, archErr := opts.ArchiveFunc(victims, rs.roots)
	if archErr != nil {
		// Packing or read-back verification failed: zero duplicates removed.
		for _, p := range approved {
			sum.RemainingPaths = append(sum.RemainingPaths, p.victim.Path)
		}
		return sum, archErr
	}
	sum.Archive = archSum

	var firstDelErr error
	for idx, p := range approved {
		if rs.stopped() {
			sum.Stopped = true
			for _, rem := range approved[idx:] {
				sum.RemainingPaths = append(sum.RemainingPaths, rem.victim.Path)
			}
			break
		}

		skipReason, err := rs.verifyPair(p.keeper, p.victim)
		if errors.Is(err, ErrStopped) {
			sum.Stopped = true
			for _, rem := range approved[idx:] {
				sum.RemainingPaths = append(sum.RemainingPaths, rem.victim.Path)
			}
			break
		}
		if skipReason != "" {
			sum.Skipped++
			sum.SkippedItems = append(sum.SkippedItems, PlanSkipItem{Path: p.victim.Path, Reason: skipReason})
			continue
		}
		if err != nil {
			sum.Refused++
			sum.FailedItems = append(sum.FailedItems, PlanErrorItem{Path: p.victim.Path, Message: err.Error()})
			fmt.Fprintf(os.Stderr, "Refused: %v\n", err)
			if firstDelErr == nil {
				firstDelErr = err
			}
			for _, rem := range approved[idx+1:] {
				sum.RemainingPaths = append(sum.RemainingPaths, rem.victim.Path)
			}
			break
		}

		var delErr error
		if opts.DeleteFunc != nil {
			delErr = opts.DeleteFunc(p.victim.Path, p.victim.Size)
		} else {
			delErr = os.Remove(p.victim.Path)
		}
		if delErr != nil {
			sum.Failed++
			sum.FailedItems = append(sum.FailedItems, PlanErrorItem{Path: p.victim.Path, Message: delErr.Error()})
			fmt.Fprintf(os.Stderr, "Error deleting file %s: %v\n", p.victim.Path, delErr)
			if firstDelErr == nil {
				firstDelErr = delErr
			}
			// Abort deletion before touching remaining duplicates; verified archive
			// and already-completed undo entries stay intact (FILEDO-0332 3.4, 6.2).
			for _, rem := range approved[idx+1:] {
				sum.RemainingPaths = append(sum.RemainingPaths, rem.victim.Path)
			}
			break
		}

		sum.Deleted++
		sum.FreedBytes += p.victim.Size
		sum.ActedItems = append(sum.ActedItems, ActionItem{Action: "deleted", Path: p.victim.Path, Size: p.victim.Size})
		fmt.Printf("Deleted (archived): %s\n", p.victim.Path)
	}

	if opts.PruneEmptyDirs && !sum.Stopped && len(sum.ActedItems) > 0 {
		stopDirs := append([]string(nil), rs.roots...)
		stopDirs = append(stopDirs, opts.PreferDirs...)
		sum.RemovedEmptyDirs = pruneEmptyDirsAfterAction(sum.ActedItems, rs.roots, stopDirs)
	}

	fmt.Printf("\nDuplicates (archive-del): %d archived, %d deleted, %d skipped, %d refused, %d failed (of %d).\n",
		sum.Archive.FileCount, sum.Deleted, sum.Skipped, sum.Refused, sum.Failed, total)

	if sum.Stopped {
		return sum, fmt.Errorf("%w: verified archive kept at %s; %d deleted before the stop; %d remaining untouched",
			ErrStopped, sum.Archive.Path, sum.Deleted, len(sum.RemainingPaths))
	}
	if n := sum.problems(); n > 0 {
		if firstDelErr != nil {
			return sum, fmt.Errorf("verified archive kept at %s; %d of %d duplicate(s) could not be deleted (%d remaining untouched): %w",
				sum.Archive.Path, n, total, len(sum.RemainingPaths), firstDelErr)
		}
		return sum, fmt.Errorf("verified archive kept at %s; %d of %d duplicate(s) could not be deleted (%d refused, %d failed)",
			sum.Archive.Path, n, total, sum.Refused, sum.Failed)
	}
	return sum, nil
}

// pruneEmptyDirsAfterAction walks upward from the parent folder of each
// acted-upon duplicate and removes subdirectories that became empty. It never
// removes a scan root, a --prefer-dir folder, a volume root, a protected
// system folder, or a reparse point / junction.
func pruneEmptyDirsAfterAction(acted []ActionItem, roots, stopDirs []string) []string {
	if len(acted) == 0 {
		return nil
	}
	isStopDir := func(dir string) bool {
		if isVolumeRootDir(dir) {
			return true
		}
		if protected, _ := classifyProtected(dir); protected {
			return true
		}
		for _, sd := range stopDirs {
			if sd != "" && sameDirPath(dir, sd) {
				return true
			}
		}
		return false
	}

	candidates := make(map[string]string)
	for _, it := range acted {
		cur := filepath.Dir(filepath.Clean(it.Path))
		for cur != "" {
			if isStopDir(cur) {
				break
			}
			if len(roots) > 0 && !isDirWithinAny(cur, roots) {
				break
			}
			key := strings.ToLower(cur)
			if _, seen := candidates[key]; !seen {
				candidates[key] = cur
			}
			parent := filepath.Dir(cur)
			if parent == cur {
				break
			}
			cur = parent
		}
	}

	ordered := make([]string, 0, len(candidates))
	for _, d := range candidates {
		ordered = append(ordered, d)
	}
	// Deepest first so removing a child directory allows its parent to become empty.
	sort.Slice(ordered, func(i, j int) bool {
		di := strings.Count(ordered[i], string(filepath.Separator))
		dj := strings.Count(ordered[j], string(filepath.Separator))
		if di != dj {
			return di > dj
		}
		if len(ordered[i]) != len(ordered[j]) {
			return len(ordered[i]) > len(ordered[j])
		}
		return pathLess(ordered[i], ordered[j])
	})

	var removed []string
	for _, d := range ordered {
		info, err := os.Lstat(d)
		if err != nil || !info.IsDir() || isReparseDir(d, info) {
			continue
		}
		entries, rerr := os.ReadDir(d)
		if rerr != nil || len(entries) != 0 {
			continue
		}
		if err := os.Remove(d); err == nil {
			removed = append(removed, d)
		}
	}
	sort.Slice(removed, func(i, j int) bool { return pathLess(removed[i], removed[j]) })
	return removed
}

// indexOf is the position of path within group (1 for the first victim).
func indexOf(group []DuplicateFileInfo, path string) int {
	for i, f := range group {
		if f.Path == path {
			return i
		}
	}
	return len(group) - 1
}

// countRemaining counts the victims from path (in group gi) to the end.
func countRemaining(groups [][]DuplicateFileInfo, gi int, path string) int {
	n := len(groups[gi]) - indexOf(groups[gi], path)
	for _, g := range groups[gi+1:] {
		n += len(g) - 1
	}
	return n
}
