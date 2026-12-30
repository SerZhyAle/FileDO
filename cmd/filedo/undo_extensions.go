//go:build windows

package main

import (
	"context"
	"encoding/hex"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"time"

	"filedo/fileduplicates"
	"filedo/fsx"
)

// Shared helpers for universal undo tracking across copy, restore, compare,
// duplicate cleanup, rehash, and sealed containers (FILEDO-0321).

const undoCreateHashLimit int64 = 16 << 20

func hashFileHexIfSmall(path string, size int64) string {
	if size < 0 || size > undoCreateHashLimit {
		return ""
	}
	sum, err := hashFileSHA256(path)
	if err != nil {
		return ""
	}
	return hex.EncodeToString(sum)
}

func undoPreflightRefusal(reason, permanentHint string) error {
	return &jsonRefusalError{
		code:        10,
		reason:      reasonCannotUndo,
		allowOption: "--permanent",
		err:         fmt.Errorf("%s; %s", reason, permanentHint),
	}
}

func missingDirsTopDown(dir string) []string {
	clean := filepath.Clean(dir)
	if abs, err := fsx.Abs(clean); err == nil {
		clean = abs
	}
	var missing []string
	cur := clean
	for {
		if _, err := os.Lstat(cur); err == nil {
			break
		} else if !errors.Is(err, os.ErrNotExist) {
			break
		}
		missing = append(missing, cur)
		parent := filepath.Dir(cur)
		if parent == cur {
			break
		}
		cur = parent
	}
	for i, j := 0, len(missing)-1; i < j; i, j = i+1, j-1 {
		missing[i], missing[j] = missing[j], missing[i]
	}
	return missing
}

const copyUndoFlushBatch = 256

// copyUndoRecorder records newly created files and directories for plain copy
// commands so `filedo undo <runId>` removes only what that run created.
type copyUndoRecorder struct {
	mu           sync.Mutex
	verb         string
	summary      string
	disabled     bool
	journal      *undoJournalWriter
	seq          int
	pendingDirs  []string
	pendingLines []undoJournalLine
	seenDirs     map[string]bool
	emptied      map[string]string // empty files a copy is filling, with their time
	copiedFiles  int64
	copiedBytes  int64
	finished     bool
	held         bool
	runID        int64
	host         *copyHost
}

// sharedCopyUndo is the one recorder a many-source copy (FILEDO-0413) hands
// every item's engine, so 500 items are one undo run, not 500. While it is
// held, an item's finish only flushes; the many-source run finishes it.
var sharedCopyUndo *copyUndoRecorder

func newCopyUndoRecorder(verb, src, dst string, disabled bool) *copyUndoRecorder {
	return newCopyUndoRecorderWithHost(verb, src, dst, disabled, nil)
}

func newCopyUndoRecorderWithHost(verb, src, dst string, disabled bool, host *copyHost) *copyUndoRecorder {
	return newCopyUndoRecorderSummaryWithHost(verb, fmt.Sprintf("%s -> %s", src, dst), disabled, host)
}

func newCopyUndoRecorderSummaryWithHost(verb, summary string, disabled bool, host *copyHost) *copyUndoRecorder {
	if s := host.sharedUndo(disabled); s != nil {
		return s
	}
	return &copyUndoRecorder{
		verb:     verb,
		summary:  summary,
		disabled: disabled,
		seenDirs: make(map[string]bool),
		host:     host,
	}
}

func (r *copyUndoRecorder) lastRunID() int64 {
	if r == nil {
		return 0
	}
	r.mu.Lock()
	defer r.mu.Unlock()
	return r.runID
}

func (r *copyUndoRecorder) wantInlineHash(size int64) bool {
	return r != nil && !r.disabled && size >= 0 && size <= undoCreateHashLimit
}

// noteEmptyTarget remembers the empty file a copy is about to fill, so that the
// undo puts it back instead of leaving nothing (FILEDO-1389).
func (r *copyUndoRecorder) noteEmptyTarget(dst string) {
	if r == nil || r.disabled {
		return
	}
	info, err := os.Lstat(dst)
	if err != nil || !info.Mode().IsRegular() || info.Size() != 0 {
		return
	}
	r.mu.Lock()
	defer r.mu.Unlock()
	if r.emptied == nil {
		r.emptied = map[string]string{}
	}
	r.emptied[filepath.Clean(dst)] = formatUndoTime(info.ModTime())
}

func (r *copyUndoRecorder) createdDirCount() int {
	if r == nil {
		return 0
	}
	r.mu.Lock()
	defer r.mu.Unlock()
	return len(r.seenDirs)
}

func (r *copyUndoRecorder) mkdirAll(dir string) error {
	if r == nil {
		return os.MkdirAll(dir, 0o755)
	}
	r.mu.Lock()
	defer r.mu.Unlock()

	var created []string
	if !r.disabled {
		created = missingDirsTopDown(dir)
	}
	if err := os.MkdirAll(dir, 0o755); err != nil {
		return err
	}
	for _, d := range created {
		key := strings.ToLower(filepath.Clean(d))
		if r.seenDirs[key] {
			continue
		}
		r.seenDirs[key] = true
		r.pendingDirs = append(r.pendingDirs, d)
	}
	return nil
}

func (r *copyUndoRecorder) drainPendingDirsLocked() {
	for _, d := range r.pendingDirs {
		r.seq++
		r.pendingLines = append(r.pendingLines, undoJournalLine{
			Kind:  undoJournalEntry,
			Seq:   r.seq,
			Op:    undoOpCreateDir,
			Phase: undoPhaseDone,
			Dst:   d,
			IsDir: true,
		})
	}
	r.pendingDirs = nil
}

func (r *copyUndoRecorder) flushLocked() error {
	if len(r.pendingLines) == 0 {
		return nil
	}
	lines := r.pendingLines
	r.pendingLines = r.pendingLines[:0]
	if r.journal == nil {
		j, err := openUndoJournalWithCollector(undoRunHeader{
			Operation: r.verb,
			Summary:   r.summary,
			Undoable:  true,
			Storage:   "in-place",
		}, false, r.host.isIsolated())
		if err != nil {
			return err
		}
		r.journal = j
	}
	return r.journal.recordEntries(lines)
}

func (r *copyUndoRecorder) recordCreatedFile(src, dst string, size int64, modTime time.Time) {
	r.recordCreatedFileWithHash(src, dst, size, modTime, "")
}

func (r *copyUndoRecorder) recordCreatedFileWithHash(src, dst string, size int64, modTime time.Time, shaHex string) {
	if r == nil || r.disabled {
		return
	}
	absSrc := filepath.Clean(src)
	if !filepath.IsAbs(absSrc) {
		if a, err := fsx.Abs(absSrc); err == nil {
			absSrc = a
		}
	}
	absDst := filepath.Clean(dst)
	if !filepath.IsAbs(absDst) {
		if a, err := fsx.Abs(absDst); err == nil {
			absDst = a
		}
	}
	actualSize := size
	actualMtime := modTime
	if w, ok := r.host.takeShadowWritten(absDst); ok {
		actualSize, actualMtime = w.size, w.modified
	}
	if shaHex == "" && actualSize >= 0 && actualSize <= undoCreateHashLimit {
		if info, err := os.Lstat(absDst); err == nil {
			actualSize = info.Size()
			actualMtime = info.ModTime()
		}
		shaHex = hashFileHexIfSmall(absDst, actualSize)
	}

	r.mu.Lock()
	defer r.mu.Unlock()
	r.drainPendingDirsLocked()
	r.seq++
	r.pendingLines = append(r.pendingLines, undoJournalLine{
		Kind:       undoJournalEntry,
		Seq:        r.seq,
		Op:         undoOpCreate,
		Phase:      undoPhaseDone,
		Src:        absSrc,
		Dst:        absDst,
		Size:       actualSize,
		FileCount:  1,
		NewSize:    actualSize,
		NewMtime:   formatUndoTime(actualMtime),
		NewSha256:  shaHex,
		EmptyMtime: r.emptied[filepath.Clean(dst)],
	})
	delete(r.emptied, filepath.Clean(dst))
	r.copiedFiles++
	r.copiedBytes += actualSize
	if len(r.pendingLines) >= copyUndoFlushBatch {
		_ = r.flushLocked()
	}
}

func (r *copyUndoRecorder) finish(status string, copiedTotal int64) {
	if r == nil {
		return
	}
	r.mu.Lock()
	if r.finished {
		r.mu.Unlock()
		return
	}
	if r.held {
		// One item of a many-source copy ended: its lines stay in the
		// batch, flushed every copyUndoFlushBatch lines as within one tree.
		r.mu.Unlock()
		return
	}
	r.finished = true
	if !r.disabled && (len(r.pendingLines) > 0 || r.journal != nil) {
		r.drainPendingDirsLocked()
		if len(r.pendingLines) > 0 {
			_ = r.flushLocked()
		}
	}
	j := r.journal
	disabled := r.disabled
	copiedFiles := r.copiedFiles
	copiedBytes := r.copiedBytes
	pendingDirs := append([]string(nil), r.pendingDirs...)
	r.pendingDirs = nil
	r.mu.Unlock()

	if r.host.isAtomic() && (status == "stopped" || status == "partial" || status == "failed") {
		if j != nil {
			if len(pendingDirs) > 0 {
				lines := make([]undoJournalLine, 0, len(pendingDirs))
				r.mu.Lock()
				for _, d := range pendingDirs {
					r.seq++
					lines = append(lines, undoJournalLine{
						Kind:  undoJournalEntry,
						Seq:   r.seq,
						Op:    undoOpCreateDir,
						Phase: undoPhaseDone,
						Dst:   d,
						IsDir: true,
					})
				}
				r.mu.Unlock()
				_ = j.recordEntries(lines)
			}
			_ = j.closeFinish(status, copiedFiles, copiedBytes, 0)
			r.mu.Lock()
			r.runID = j.runID
			r.mu.Unlock()
			report := performAtomicRollback(j.runID)
			r.host.recordAtomicRollbackOutcome(report, j.runID, "in-place")
			r.host.recordNumber("runId", j.runID)
			r.host.recordData("runId", j.runID)
			if report.RollbackClean {
				r.host.recordNumber("copiedFiles", int64(0))
				r.host.recordNumber("copiedBytes", int64(0))
				r.host.recordData("undoable", false)
				r.host.recordData("storage", "none")
			} else {
				r.host.recordData("undoable", true)
				r.host.recordData("storage", "in-place")
			}
			return
		}

		var unreverted []atomicUnrevertedItem
		revertedDirs := 0
		for i := len(pendingDirs) - 1; i >= 0; i-- {
			d := pendingDirs[i]
			if info, serr := os.Lstat(d); serr == nil && info.IsDir() && dirIsEmpty(d) {
				if rerr := removeWithLockRetry(nil, d); rerr != nil {
					unreverted = append(unreverted, atomicUnrevertedItem{Path: d, Status: "failed", Reason: rerr.Error()})
					r.host.recordItem("rollback-failed", d, rerr.Error())
				} else {
					revertedDirs++
				}
			}
		}
		report := atomicRollbackReport{
			Enabled:         true,
			RolledBack:      len(pendingDirs) > 0,
			RollbackClean:   len(unreverted) == 0,
			RevertedItems:   revertedDirs,
			UnrevertedCount: len(unreverted),
			Unreverted:      unreverted,
		}
		r.host.recordAtomicRollbackOutcome(report, 0, "none")
		return
	}

	if disabled {
		if copiedTotal > 0 {
			r.host.recordData("undoable", false)
			r.host.recordData("storage", "none")
			r.host.recordUndo(false, "none", 0)
			r.host.println("Copied without undo (--no-undo/--permanent).")
		}
		return
	}
	if j == nil {
		if len(pendingDirs) > 0 && status == "completed" {
			opened, oerr := openUndoJournalWithCollector(undoRunHeader{
				Operation: r.verb,
				Summary:   r.summary,
				Undoable:  true,
				Storage:   "in-place",
			}, false, r.host.isIsolated())
			if oerr == nil {
				j = opened
			}
		}
		if j == nil {
			if r.host.isAtomic() && status == "completed" {
				r.host.recordAtomicSuccess()
			}
			return
		}
	}
	if len(pendingDirs) > 0 {
		lines := make([]undoJournalLine, 0, len(pendingDirs))
		r.mu.Lock()
		for _, d := range pendingDirs {
			r.seq++
			lines = append(lines, undoJournalLine{
				Kind:  undoJournalEntry,
				Seq:   r.seq,
				Op:    undoOpCreateDir,
				Phase: undoPhaseDone,
				Dst:   d,
				IsDir: true,
			})
		}
		r.mu.Unlock()
		_ = j.recordEntries(lines)
	}
	_ = j.closeFinish(status, copiedFiles, copiedBytes, 0)
	r.mu.Lock()
	r.runID = j.runID
	r.mu.Unlock()
	r.host.recordNumber("runId", j.runID)
	r.host.recordData("runId", j.runID)
	r.host.recordData("undoable", true)
	r.host.recordData("storage", "in-place")
	r.host.recordUndo(true, "in-place", j.runID)
	if r.host.isAtomic() && status == "completed" {
		r.host.recordAtomicSuccess()
	}
	if copiedFiles > 0 {
		did := "copied"
		if r.verb == "split" || r.verb == "combine" {
			did = "made"
		}
		r.host.printf("run %d: %d file(s) %s (%s), can be undone with: filedo undo %d\n",
			j.runID, copiedFiles, did, formatBytesInt64(copiedBytes), j.runID)
	} else {
		r.host.printf("run %d: %d folder(s) created, can be undone with: filedo undo %d\n",
			j.runID, len(pendingDirs), j.runID)
	}
}

// dupUndoSession wires FileDO's undo journal and Recycle Bin into duplicate
// cleanup (`cd del`, `cd move`, `cd from list`, `cd from plan`).
type dupUndoSession struct {
	mu             sync.Mutex
	action         fileduplicates.DuplicateAction
	targetDir      string
	conflictPolicy fileduplicates.ConflictPolicy
	summary        string
	permanent      bool
	journal        *undoJournalWriter
	seq            int
	storage        string
	actedFiles     int64
	actedBytes     int64
	displacedBytes int64
	newDirs        []string // folders the move target needs and that were not there before
}

func newDupUndoSession(opts fileduplicates.DuplicateOptions, summary string) *dupUndoSession {
	storage := "in-place"
	if opts.Action == fileduplicates.DeleteAction || opts.Action == fileduplicates.ArchiveDeleteAction {
		storage = "recycle-bin"
	}
	if opts.Permanent {
		storage = "none"
	}
	var newDirs []string
	if opts.Action == fileduplicates.MoveAction && !opts.Permanent && strings.TrimSpace(opts.TargetDir) != "" {
		if a, err := fsx.Abs(opts.TargetDir); err == nil {
			newDirs = missingDirsTopDown(a)
		}
	}
	return &dupUndoSession{
		newDirs:        newDirs,
		action:         opts.Action,
		targetDir:      opts.TargetDir,
		conflictPolicy: opts.ConflictPolicy,
		summary:        summary,
		permanent:      opts.Permanent,
		storage:        storage,
	}
}

func (s *dupUndoSession) preflight(victims []fileduplicates.DuplicateFileInfo) error {
	if s == nil || s.action == fileduplicates.NoAction || len(victims) == 0 {
		return nil
	}
	mayReplaceDst := s.action == fileduplicates.MoveAction &&
		(s.conflictPolicy == fileduplicates.ConflictReplace || s.conflictPolicy == fileduplicates.ConflictNewer)
	if isAtomicMode() && !atomicSkipPreflightProbe {
		destSpace := make(map[string]int64)
		for _, v := range victims {
			if lerr := probeAtomicFileLock(v.Path, true); lerr != nil {
				recordAtomicPreflightFailure(v.Path, lerr)
				return lerr
			}
			if mayReplaceDst && s.targetDir != "" {
				dst := filepath.Join(s.targetDir, filepath.Base(v.Path))
				if di, derr := os.Lstat(dst); derr == nil && !di.IsDir() {
					if same, _ := sameFilePaths(v.Path, dst); !same {
						if lerr := probeAtomicFileLock(dst, true); lerr != nil {
							recordAtomicPreflightFailure(dst, lerr)
							return lerr
						}
					}
				}
			}
			if s.action == fileduplicates.MoveAction && !sameVolumePath(v.Path, s.targetDir) {
				destSpace[s.targetDir] += v.Size
			}
		}
		if serr := checkAtomicDestSpace(destSpace); serr != nil {
			recordAtomicPreflightFailure(s.targetDir, serr)
			return serr
		}
	}
	if s.permanent {
		return nil
	}
	byVol := make(map[string]int64)
	for _, v := range victims {
		if mayReplaceDst && s.targetDir != "" {
			dst := filepath.Join(s.targetDir, filepath.Base(v.Path))
			if di, derr := os.Lstat(dst); derr == nil && !di.IsDir() {
				if same, _ := sameFilePaths(v.Path, dst); !same {
					dstVol, _ := volumeRootForUndoPath(dst)
					byVol[dstVol] += di.Size()
				}
			}
		}
		if s.action == fileduplicates.MoveAction && sameVolumePath(v.Path, s.targetDir) {
			continue
		}
		volRoot, _ := volumeRootForUndoPath(v.Path)
		byVol[volRoot] += v.Size
	}
	if len(byVol) == 0 {
		return nil
	}
	s.mu.Lock()
	s.storage = "recycle-bin"
	s.mu.Unlock()
	ok, reason, err := checkRecyclePreflight(byVol)
	if err != nil {
		return err
	}
	if !ok {
		return undoPreflightRefusal(reason, "pass --permanent to proceed permanently without undo")
	}
	return nil
}

func (s *dupUndoSession) ensureJournalLocked(op, storage string) (*undoJournalWriter, error) {
	if s.journal != nil {
		return s.journal, nil
	}
	if storage == "" {
		storage = s.storage
	}
	j, err := openUndoJournal(undoRunHeader{
		Operation: op,
		Summary:   s.summary,
		Undoable:  true,
		Storage:   storage,
	})
	if err != nil {
		return nil, err
	}
	s.journal = j
	s.storage = storage
	// Before the first move: undo works backwards, so the folders go last, when they are empty again.
	lines := make([]undoJournalLine, 0, len(s.newDirs))
	for _, d := range s.newDirs {
		s.seq++
		lines = append(lines, undoJournalLine{
			Kind:  undoJournalEntry,
			Seq:   s.seq,
			Op:    undoOpCreateDir,
			Phase: undoPhaseDone,
			Dst:   d,
			IsDir: true,
		})
	}
	if len(lines) > 0 {
		if err := j.recordEntries(lines); err != nil {
			return nil, err
		}
	}
	return j, nil
}

func (s *dupUndoSession) deleteFile(path string, size int64) error {
	if s == nil || s.permanent {
		clearReadOnlyIfNeeded(path)
		return removeWithLockRetry(nil, path)
	}
	absPath := filepath.Clean(path)
	if a, err := fsx.Abs(absPath); err == nil {
		absPath = a
	}
	var mtime time.Time
	var mode uint32
	actualSize := size
	if info, err := os.Lstat(absPath); err == nil {
		actualSize = info.Size()
		mtime = info.ModTime()
		mode = uint32(info.Mode().Perm())
	}
	volRoot, _ := volumeRootForUndoPath(absPath)

	opName := "duplicates-delete"
	if s.action == fileduplicates.ArchiveDeleteAction {
		opName = "duplicates-archive-delete"
	}
	s.mu.Lock()
	j, err := s.ensureJournalLocked(opName, "recycle-bin")
	if err != nil {
		s.mu.Unlock()
		return err
	}
	s.seq++
	seq := s.seq
	s.mu.Unlock()

	if werr := j.recordEntry(undoJournalLine{
		Seq:        seq,
		Op:         undoOpDelete,
		Phase:      undoPhaseIntent,
		Src:        absPath,
		Size:       actualSize,
		Mtime:      formatUndoTime(mtime),
		Mode:       mode,
		FileCount:  1,
		VolumeRoot: volRoot,
	}); werr != nil {
		return werr
	}

	rec, rerr := recycleWithLockRetry(nil, absPath)
	if rerr != nil {
		_ = j.recordEntry(undoJournalLine{Seq: seq, Op: undoOpDelete, Phase: undoPhaseAborted})
		return rerr
	}
	_ = j.recordEntry(undoJournalLine{
		Seq:         seq,
		Op:          undoOpDelete,
		Phase:       undoPhaseDone,
		VolumeRoot:  rec.VolumeRoot,
		RecycleInfo: rec.InfoPath,
		RecycleData: rec.DataPath,
	})

	s.mu.Lock()
	s.actedFiles++
	s.actedBytes += actualSize
	s.displacedBytes += actualSize
	s.mu.Unlock()
	return nil
}

func (s *dupUndoSession) deleteFilesBatch(items []fileduplicates.DuplicateFileInfo) []error {
	if len(items) == 0 {
		return nil
	}
	errs := make([]error, len(items))
	if s == nil || s.permanent {
		for i, it := range items {
			clearReadOnlyIfNeeded(it.Path)
			errs[i] = removeWithLockRetry(nil, it.Path)
		}
		return errs
	}

	opName := "duplicates-delete"
	if s.action == fileduplicates.ArchiveDeleteAction {
		opName = "duplicates-archive-delete"
	}
	type stagedDupDel struct {
		idx        int
		absPath    string
		actualSize int64
		mtime      time.Time
		mode       uint32
		volRoot    string
	}
	for start := 0; start < len(items); start += recycleBatchWaveSize {
		end := start + recycleBatchWaveSize
		if end > len(items) {
			end = len(items)
		}
		wave := items[start:end]
		staged := make([]stagedDupDel, len(wave))
		for wi, it := range wave {
			absPath := filepath.Clean(it.Path)
			if !filepath.IsAbs(absPath) {
				if a, err := fsx.Abs(absPath); err == nil {
					absPath = a
				}
			}
			actualSize := it.Size
			var mtime time.Time
			var mode uint32
			if info, err := os.Lstat(absPath); err == nil {
				actualSize = info.Size()
				mtime = info.ModTime()
				mode = uint32(info.Mode().Perm())
			}
			volRoot, _ := volumeRootForUndoPath(absPath)
			staged[wi] = stagedDupDel{
				idx:        start + wi,
				absPath:    absPath,
				actualSize: actualSize,
				mtime:      mtime,
				mode:       mode,
				volRoot:    volRoot,
			}
		}

		s.mu.Lock()
		j, err := s.ensureJournalLocked(opName, "recycle-bin")
		seqs := make([]int, len(wave))
		if err == nil {
			for wi := range wave {
				s.seq++
				seqs[wi] = s.seq
			}
		}
		s.mu.Unlock()
		if err != nil {
			for wi := range wave {
				errs[start+wi] = err
			}
			continue
		}

		intents := make([]undoJournalLine, len(wave))
		paths := make([]string, len(wave))
		for wi, st := range staged {
			intents[wi] = undoJournalLine{
				Seq:        seqs[wi],
				Op:         undoOpDelete,
				Phase:      undoPhaseIntent,
				Src:        st.absPath,
				Size:       st.actualSize,
				Mtime:      formatUndoTime(st.mtime),
				Mode:       st.mode,
				FileCount:  1,
				VolumeRoot: st.volRoot,
			}
			paths[wi] = st.absPath
		}
		if werr := j.recordEntries(intents); werr != nil {
			for wi := range wave {
				errs[start+wi] = werr
			}
			continue
		}

		recs, rerrs := recyclePathsWithLockRetry(nil, paths)
		completions := make([]undoJournalLine, 0, len(wave))
		var actedFiles, actedBytes, displacedBytes int64
		for wi, st := range staged {
			if rerrs[wi] != nil {
				errs[st.idx] = rerrs[wi]
				completions = append(completions, undoJournalLine{Seq: seqs[wi], Op: undoOpDelete, Phase: undoPhaseAborted})
				continue
			}
			completions = append(completions, undoJournalLine{
				Seq:         seqs[wi],
				Op:          undoOpDelete,
				Phase:       undoPhaseDone,
				VolumeRoot:  recs[wi].VolumeRoot,
				RecycleInfo: recs[wi].InfoPath,
				RecycleData: recs[wi].DataPath,
			})
			actedFiles++
			actedBytes += st.actualSize
			displacedBytes += st.actualSize
		}
		_ = j.recordEntries(completions)
		if actedFiles > 0 {
			s.mu.Lock()
			s.actedFiles += actedFiles
			s.actedBytes += actedBytes
			s.displacedBytes += displacedBytes
			s.mu.Unlock()
		}
	}
	return errs
}

func (s *dupUndoSession) moveFile(ctx context.Context, src, dst string, size int64) error {
	if s == nil || s.permanent {
		if sameVolumePath(src, dst) {
			return renameNoReplaceWithLockRetry(ctx, src, dst)
		}
		info, err := os.Stat(src)
		if err != nil {
			return err
		}
		partial, _, sterr := copyFileStageVerified(src, dst, info)
		if sterr != nil {
			return sterr
		}
		if cerr := commitPartialWithLockRetry(ctx, partial, dst, fsx.ModTimeOf(info), false, nil); cerr != nil {
			partial.Abort()
			return cerr
		}
		clearReadOnlyIfNeeded(src)
		if rerr := removeWithLockRetry(ctx, src); rerr != nil {
			_ = os.Remove(dst)
			return rerr
		}
		return nil
	}

	absSrc := filepath.Clean(src)
	if a, err := fsx.Abs(absSrc); err == nil {
		absSrc = a
	}
	absDst := filepath.Clean(dst)
	if a, err := fsx.Abs(absDst); err == nil {
		absDst = a
	}
	info, err := os.Lstat(absSrc)
	if err != nil {
		return err
	}
	actualSize := info.Size()
	if actualSize == 0 && size > 0 {
		actualSize = size
	}
	sameVol := sameVolumePath(absSrc, absDst)

	if sameVol {
		s.mu.Lock()
		j, jerr := s.ensureJournalLocked("duplicates-move", "")
		if jerr != nil {
			s.mu.Unlock()
			return jerr
		}
		s.seq++
		seq := s.seq
		s.mu.Unlock()

		if werr := j.recordEntry(undoJournalLine{
			Seq:       seq,
			Op:        undoOpMove,
			Phase:     undoPhaseIntent,
			Src:       absSrc,
			Dst:       absDst,
			Size:      actualSize,
			Mtime:     formatUndoTime(info.ModTime()),
			Mode:      uint32(info.Mode().Perm()),
			FileCount: 1,
		}); werr != nil {
			return werr
		}
		if rerr := renameNoReplaceWithLockRetry(ctx, absSrc, absDst); rerr != nil {
			_ = j.recordEntry(undoJournalLine{Seq: seq, Op: undoOpMove, Phase: undoPhaseAborted})
			return rerr
		}
		_ = j.recordEntry(undoJournalLine{
			Seq:      seq,
			Op:       undoOpMove,
			Phase:    undoPhaseDone,
			NewSize:  actualSize,
			NewMtime: formatUndoTime(info.ModTime()),
		})
		s.mu.Lock()
		s.actedFiles++
		s.actedBytes += actualSize
		s.mu.Unlock()
		return nil
	}

	partial, shaHex, sterr := copyFileStageVerified(absSrc, absDst, info)
	if sterr != nil {
		return sterr
	}

	s.mu.Lock()
	j, jerr := s.ensureJournalLocked("duplicates-move", "recycle-bin")
	if jerr != nil {
		s.mu.Unlock()
		partial.Abort()
		return jerr
	}
	s.seq++
	seq := s.seq
	s.mu.Unlock()

	srcVolRoot, _ := volumeRootForUndoPath(absSrc)
	if werr := j.recordEntry(undoJournalLine{
		Seq:        seq,
		Op:         undoOpMoveCross,
		Phase:      undoPhaseIntent,
		Src:        absSrc,
		Dst:        absDst,
		Size:       actualSize,
		Mtime:      formatUndoTime(info.ModTime()),
		Mode:       uint32(info.Mode().Perm()),
		FileCount:  1,
		VolumeRoot: srcVolRoot,
	}); werr != nil {
		partial.Abort()
		return werr
	}

	if cerr := commitPartialWithLockRetry(ctx, partial, absDst, fsx.ModTimeOf(info), false, nil); cerr != nil {
		partial.Abort()
		_ = j.recordEntry(undoJournalLine{Seq: seq, Op: undoOpMoveCross, Phase: undoPhaseAborted})
		return cerr
	}
	if info.Mode().Perm()&0o200 == 0 {
		_ = os.Chmod(absDst, info.Mode().Perm())
	}
	_ = j.recordEntry(undoJournalLine{
		Seq:       seq,
		Op:        undoOpMoveCross,
		Phase:     undoPhaseCopied,
		NewSize:   actualSize,
		NewMtime:  formatUndoTime(info.ModTime()),
		NewSha256: shaHex,
	})

	rec, rerr := recycleWithLockRetry(ctx, absSrc)
	if rerr != nil {
		clearReadOnlyIfNeeded(absDst)
		_ = removeWithLockRetry(ctx, absDst)
		_ = j.recordEntry(undoJournalLine{Seq: seq, Op: undoOpMoveCross, Phase: undoPhaseAborted})
		return rerr
	}
	_ = j.recordEntry(undoJournalLine{
		Seq:         seq,
		Op:          undoOpMoveCross,
		Phase:       undoPhaseDone,
		VolumeRoot:  rec.VolumeRoot,
		RecycleInfo: rec.InfoPath,
		RecycleData: rec.DataPath,
	})

	s.mu.Lock()
	s.actedFiles++
	s.actedBytes += actualSize
	s.displacedBytes += actualSize
	s.mu.Unlock()
	return nil
}

func (s *dupUndoSession) replaceMoveFile(ctx context.Context, src, dst string, size int64) error {
	if s == nil || s.permanent {
		// Nothing is deleted first: the rename or commit replaces dst (FILEDO-1081).
		if sameVolumePath(src, dst) {
			return placeReplacing(dst, func() error { return renameReplaceWithLockRetry(ctx, src, dst) })
		}
		info, err := os.Stat(src)
		if err != nil {
			return err
		}
		partial, _, sterr := copyFileStageVerified(src, dst, info)
		if sterr != nil {
			return sterr
		}
		if cerr := placeReplacing(dst, func() error {
			return commitPartialWithLockRetry(ctx, partial, dst, fsx.ModTimeOf(info), true, nil)
		}); cerr != nil {
			partial.Abort()
			return cerr
		}
		clearReadOnlyIfNeeded(src)
		return removeWithLockRetry(ctx, src)
	}

	absSrc := filepath.Clean(src)
	if a, err := fsx.Abs(absSrc); err == nil {
		absSrc = a
	}
	absDst := filepath.Clean(dst)
	if a, err := fsx.Abs(absDst); err == nil {
		absDst = a
	}
	srcInfo, err := os.Lstat(absSrc)
	if err != nil {
		return err
	}
	dstInfo, derr := os.Lstat(absDst)
	if errors.Is(derr, os.ErrNotExist) {
		return s.moveFile(ctx, absSrc, absDst, size)
	}
	if derr != nil {
		return derr
	}
	actualSize := srcInfo.Size()
	if actualSize == 0 && size > 0 {
		actualSize = size
	}
	dstSize := dstInfo.Size()
	dstVolRoot, _ := volumeRootForUndoPath(absDst)
	sameVol := sameVolumePath(absSrc, absDst)

	if sameVol {
		s.mu.Lock()
		j, jerr := s.ensureJournalLocked("duplicates-move", "recycle-bin")
		if jerr != nil {
			s.mu.Unlock()
			return jerr
		}
		s.storage = "recycle-bin"
		s.seq++
		seq := s.seq
		s.mu.Unlock()

		if werr := j.recordEntry(undoJournalLine{
			Seq:           seq,
			Op:            undoOpMoveReplace,
			Phase:         undoPhaseIntent,
			Src:           absSrc,
			Dst:           absDst,
			Size:          actualSize,
			Mtime:         formatUndoTime(srcInfo.ModTime()),
			Mode:          uint32(srcInfo.Mode().Perm()),
			FileCount:     1,
			DstVolumeRoot: dstVolRoot,
		}); werr != nil {
			return werr
		}
		dstRec, rerr := recycleWithLockRetry(ctx, absDst)
		if rerr != nil {
			_ = j.recordEntry(undoJournalLine{Seq: seq, Op: undoOpMoveReplace, Phase: undoPhaseAborted})
			return rerr
		}
		_ = j.recordEntry(undoJournalLine{
			Seq:            seq,
			Op:             undoOpMoveReplace,
			Phase:          undoPhaseRecycled,
			DstVolumeRoot:  dstRec.VolumeRoot,
			DstRecycleInfo: dstRec.InfoPath,
			DstRecycleData: dstRec.DataPath,
		})
		if renErr := renameNoReplaceWithLockRetry(ctx, absSrc, absDst); renErr != nil {
			if restoreDisplaced(dstRec, absDst) {
				_ = j.recordEntry(undoJournalLine{Seq: seq, Op: undoOpMoveReplace, Phase: undoPhaseAborted})
			}
			return renErr
		}
		_ = j.recordEntry(undoJournalLine{
			Seq:      seq,
			Op:       undoOpMoveReplace,
			Phase:    undoPhaseDone,
			NewSize:  actualSize,
			NewMtime: formatUndoTime(srcInfo.ModTime()),
		})
		s.mu.Lock()
		s.actedFiles++
		s.actedBytes += actualSize
		s.displacedBytes += dstSize
		s.mu.Unlock()
		return nil
	}

	partial, shaHex, sterr := copyFileStageVerified(absSrc, absDst, srcInfo)
	if sterr != nil {
		return sterr
	}
	s.mu.Lock()
	j, jerr := s.ensureJournalLocked("duplicates-move", "recycle-bin")
	if jerr != nil {
		s.mu.Unlock()
		partial.Abort()
		return jerr
	}
	s.storage = "recycle-bin"
	s.seq++
	seq := s.seq
	s.mu.Unlock()

	srcVolRoot, _ := volumeRootForUndoPath(absSrc)
	if werr := j.recordEntry(undoJournalLine{
		Seq:           seq,
		Op:            undoOpMoveCross,
		Phase:         undoPhaseIntent,
		Src:           absSrc,
		Dst:           absDst,
		Size:          actualSize,
		Mtime:         formatUndoTime(srcInfo.ModTime()),
		Mode:          uint32(srcInfo.Mode().Perm()),
		FileCount:     1,
		VolumeRoot:    srcVolRoot,
		DstVolumeRoot: dstVolRoot,
	}); werr != nil {
		partial.Abort()
		return werr
	}
	dstRec, derr := recycleWithLockRetry(ctx, absDst)
	if derr != nil {
		partial.Abort()
		_ = j.recordEntry(undoJournalLine{Seq: seq, Op: undoOpMoveCross, Phase: undoPhaseAborted})
		return derr
	}
	_ = j.recordEntry(undoJournalLine{
		Seq:            seq,
		Op:             undoOpMoveCross,
		Phase:          undoPhaseRecycled,
		DstVolumeRoot:  dstRec.VolumeRoot,
		DstRecycleInfo: dstRec.InfoPath,
		DstRecycleData: dstRec.DataPath,
	})
	if cerr := commitPartialWithLockRetry(ctx, partial, absDst, fsx.ModTimeOf(srcInfo), false, nil); cerr != nil {
		partial.Abort()
		if restoreDisplaced(dstRec, absDst) {
			_ = j.recordEntry(undoJournalLine{Seq: seq, Op: undoOpMoveCross, Phase: undoPhaseAborted})
		}
		return cerr
	}
	if srcInfo.Mode().Perm()&0o200 == 0 {
		_ = os.Chmod(absDst, srcInfo.Mode().Perm())
	}
	_ = j.recordEntry(undoJournalLine{
		Seq:       seq,
		Op:        undoOpMoveCross,
		Phase:     undoPhaseCopied,
		NewSize:   actualSize,
		NewMtime:  formatUndoTime(srcInfo.ModTime()),
		NewSha256: shaHex,
	})
	srcRec, rerr := recycleWithLockRetry(ctx, absSrc)
	if rerr != nil {
		return rerr
	}
	_ = j.recordEntry(undoJournalLine{
		Seq:         seq,
		Op:          undoOpMoveCross,
		Phase:       undoPhaseDone,
		VolumeRoot:  srcRec.VolumeRoot,
		RecycleInfo: srcRec.InfoPath,
		RecycleData: srcRec.DataPath,
	})
	s.mu.Lock()
	s.actedFiles++
	s.actedBytes += actualSize
	s.displacedBytes += actualSize + dstSize
	s.mu.Unlock()
	return nil
}

func (s *dupUndoSession) finish(result *fileduplicates.DuplicateResult, runErr error) (runID int64, undoable bool, storage string) {
	if s == nil {
		return 0, false, "none"
	}
	s.mu.Lock()
	j := s.journal
	actedFiles := s.actedFiles
	actedBytes := s.actedBytes
	displacedBytes := s.displacedBytes
	storage = s.storage
	s.mu.Unlock()

	if j == nil {
		return 0, false, "none"
	}
	status := "completed"
	if result != nil && result.Actions.Stopped {
		status = "stopped"
	} else if runErr != nil {
		if actedFiles > 0 {
			status = "partial"
		} else {
			status = "failed"
		}
	}
	_ = j.closeFinish(status, actedFiles, actedBytes, displacedBytes)
	if actedFiles == 0 {
		return 0, false, "none"
	}
	return j.runID, true, storage
}
