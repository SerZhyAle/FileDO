package main

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"fmt"
	"io/fs"
	"os"
	"path/filepath"
	"sort"
	"strings"
	"sync"
	"sync/atomic"
	"time"

	"filedo/backupzip"
	"filedo/fsx"
	"filedo/rehash"
)

// Native-format hash change, in place (FILEDO-0242):
//
//	filedo rehash <file|folder|drive|\\server\share\folder> [nohist]
//
// Rewrites eligible regular files: a format-valid non-content edit verified by
// a strict reader, a different whole-file SHA-256 and a nonzero size delta
// within each format's documented byte bound. The new bytes are completed in a
// partial file and then replace the original; nothing else is stored, and the
// same path can be processed again any number of times. Unsupported,
// malformed, read-only or digitally signed files are skipped with an explicit
// reason and stay as they were.

type rehashOpts struct {
	src       string
	permanent bool
}

func parseRehashArgs(args []string) (*rehashOpts, error) {
	var pos []string
	permanent := false
	for _, t := range args {
		switch strings.ToLower(t) {
		case "nohist", "no_history":
			continue
		case "--permanent", "--no-undo":
			permanent = true
			continue
		}
		if strings.HasPrefix(t, "-") {
			return nil, exitClassf(10, "unknown option %q for rehash", t)
		}
		pos = append(pos, t)
	}
	if len(pos) != 1 {
		return nil, exitClassf(10, "rehash takes one path and rewrites its files in place: filedo rehash <file|folder|drive>")
	}
	return &rehashOpts{src: pos[0], permanent: permanent}, nil
}

func handleRehashCommand(args []string, hl *HistoryLogger) error {
	o, err := parseRehashArgs(args)
	target := ""
	if o != nil {
		target = o.src
	}
	hl.SetCommand("rehash", target, "rehash")
	beginRun(runActs, "rehash", target, append([]string{"rehash"}, args...))
	if perr := refusePlanOutUnsupported("rehash"); perr != nil {
		return perr
	}
	restoreModes, rmErr := applyPendingRunModes("rehash")
	if rmErr != nil {
		return rmErr
	}
	defer restoreModes()
	if err != nil {
		return err
	}
	if o.permanent {
		if aerr := refuseAtomicWithPermanent("rehash"); aerr != nil {
			return aerr
		}
	} else if envNoRecycle() {
		o.permanent = true
	}
	return runRehash(o, hl)
}

func rehashContext() context.Context {
	if globalInterruptHandler != nil {
		return globalInterruptHandler.Context()
	}
	return context.Background()
}

func isVolumeRootSystemEntry(name string) bool {
	if strings.EqualFold(name, "$RECYCLE.BIN") {
		return true
	}
	for _, s := range backupzip.SystemFiles {
		if strings.EqualFold(s, name) {
			return true
		}
	}
	return false
}

// refuseRehashSystemPath refuses a target inside, or containing, a folder whose
// files must not be rewritten: Windows, Program Files and FileDO's own data.
func refuseRehashSystemPath(path string) error {
	for _, pp := range wipeProtectedPaths() {
		if !pp.inside {
			continue
		}
		if _, err := os.Lstat(pp.path); errors.Is(err, os.ErrNotExist) {
			continue
		}
		inside, err := pathWithin(path, pp.path)
		if err != nil {
			return fmt.Errorf("rehash: cannot resolve %q against %q: %w", path, pp.path, err)
		}
		contains, err := pathWithin(pp.path, path)
		if err != nil {
			return fmt.Errorf("rehash: cannot resolve %q against %q: %w", pp.path, path, err)
		}
		if inside || contains {
			return exitClassf(10, "rehash: %q is inside or contains %s (%s); its files are not rewritten", path, pp.label, pp.path)
		}
	}
	return nil
}

type rehashStats struct {
	processed          int64
	skippedUnsupported int64
	skippedOther       int64
	failed             int64
	bytesRead          int64
	bytesWritten       int64
	causes             causeKeeper
}

func (s *rehashStats) skippedTotal() int64 {
	return s.skippedUnsupported + s.skippedOther
}

func (s *rehashStats) countSkip(code string) {
	switch code {
	case "unsupported-format", "signed-file", "invalid-format":
		s.skippedUnsupported++
	default:
		s.skippedOther++
	}
}

func (s *rehashStats) recordNumbers() {
	runNumber("processedFiles", s.processed)
	runNumber("skippedFiles", s.skippedTotal())
	runNumber("skippedUnsupported", s.skippedUnsupported)
	runNumber("skippedOther", s.skippedOther)
	runNumber("failedFiles", s.failed)
	runNumber("bytesRead", s.bytesRead)
	runNumber("bytesWritten", s.bytesWritten)
}

func runRehash(o *rehashOpts, hl *HistoryLogger) error {
	if runStopRequested() {
		fmt.Println("Stopped before starting - nothing was changed.")
		return nil
	}

	if err := refuseRawDeviceOrAbs(o.src); err != nil {
		return err
	}

	absSrc, err := fsx.Abs(deviceRootPath(o.src))
	if err != nil {
		return err
	}

	srcInfo, err := os.Lstat(absSrc)
	if err != nil {
		return preRunError(fmt.Errorf("source %q cannot be read: %w", absSrc, err))
	}
	if srcInfo.Mode()&fs.ModeSymlink != 0 || fdsecRefusedReparse(absSrc) {
		return exitClassf(10, "rehash: source %q is a junction or symbolic link; links are not followed - pass the real target path instead", absSrc)
	}
	if srcInfo.IsDir() {
		if err := refuseLinkedSourceRoot("rehash", absSrc); err != nil {
			return err
		}
	} else if !srcInfo.Mode().IsRegular() {
		return exitClassf(10, "rehash: source %q is not a regular file or folder", absSrc)
	}
	if err := refuseRehashSystemPath(absSrc); err != nil {
		return err
	}

	if !srcInfo.IsDir() {
		return runRehashSingleFile(absSrc, o.permanent, hl)
	}
	// Directory or mounted data volume tree.
	return runRehashTree(absSrc, o.permanent, hl)
}

type rehashUndoSession struct {
	mu             sync.Mutex
	summary        string
	plannedFiles   int64
	plannedBytes   int64
	permanent      bool
	journal        *undoJournalWriter
	seq            int
	processed      int64
	writtenBytes   int64
	displacedBytes int64
}

func newRehashUndoSession(summary string, plannedFiles, plannedBytes int64, permanent bool) *rehashUndoSession {
	return &rehashUndoSession{
		summary:      summary,
		plannedFiles: plannedFiles,
		plannedBytes: plannedBytes,
		permanent:    permanent,
	}
}

func (s *rehashUndoSession) commitHook(ctx context.Context, absPath string) func(*fsx.PartialFile, os.FileInfo, [sha256.Size]byte, [sha256.Size]byte, int64) error {
	if s == nil || s.permanent {
		return nil
	}
	return func(pf *fsx.PartialFile, origInfo os.FileInfo, _ [sha256.Size]byte, outHash [sha256.Size]byte, outSize int64) error {
		volRoot, _ := volumeRootForUndoPath(absPath)
		s.mu.Lock()
		if s.journal == nil {
			j, jerr := openUndoJournal(undoRunHeader{
				Operation:    "rehash",
				Summary:      s.summary,
				Undoable:     true,
				Storage:      "recycle-bin",
				PlannedFiles: s.plannedFiles,
				PlannedBytes: s.plannedBytes,
			})
			if jerr != nil {
				s.mu.Unlock()
				return fmt.Errorf("cannot open undo journal: %w", jerr)
			}
			s.journal = j
		}
		j := s.journal
		s.seq++
		seq := s.seq
		s.mu.Unlock()

		if werr := j.recordEntry(undoJournalLine{
			Seq:        seq,
			Op:         undoOpReplace,
			Phase:      undoPhaseIntent,
			Src:        absPath,
			Dst:        absPath,
			Size:       origInfo.Size(),
			Mtime:      formatUndoTime(origInfo.ModTime()),
			Mode:       uint32(origInfo.Mode().Perm()),
			FileCount:  1,
			VolumeRoot: volRoot,
		}); werr != nil {
			return werr
		}

		rec, rerr := recycleWithLockRetry(ctx, absPath)
		if rerr != nil {
			_ = j.recordEntry(undoJournalLine{Seq: seq, Op: undoOpReplace, Phase: undoPhaseAborted})
			return rerr
		}
		_ = j.recordEntry(undoJournalLine{
			Seq:         seq,
			Op:          undoOpReplace,
			Phase:       undoPhaseRecycled,
			VolumeRoot:  rec.VolumeRoot,
			RecycleInfo: rec.InfoPath,
			RecycleData: rec.DataPath,
		})

		if cerr := commitPartialWithLockRetry(ctx, pf, absPath, fsx.ModTimeOf(origInfo), false, nil); cerr != nil {
			return cerr
		}
		if origInfo.Mode().Perm()&0o200 == 0 {
			_ = os.Chmod(absPath, origInfo.Mode().Perm())
		}

		newMtime := origInfo.ModTime()
		if ni, nerr := os.Lstat(absPath); nerr == nil {
			newMtime = ni.ModTime()
		}
		_ = j.recordEntry(undoJournalLine{
			Seq:       seq,
			Op:        undoOpReplace,
			Phase:     undoPhaseDone,
			NewSize:   outSize,
			NewMtime:  formatUndoTime(newMtime),
			NewSha256: hex.EncodeToString(outHash[:]),
		})

		s.mu.Lock()
		s.processed++
		s.writtenBytes += outSize
		s.displacedBytes += origInfo.Size()
		s.mu.Unlock()
		return nil
	}
}

func (s *rehashUndoSession) finish(status string, processedTotal int64) {
	if s == nil {
		return
	}
	s.mu.Lock()
	j := s.journal
	processed := s.processed
	writtenBytes := s.writtenBytes
	displacedBytes := s.displacedBytes
	permanent := s.permanent
	s.mu.Unlock()

	if permanent {
		if processedTotal > 0 {
			runData("undoable", false)
			runData("storage", "none")
			runUndo(false, "none", 0)
			fmt.Println("Rehashed without undo (--permanent/--no-undo).")
		}
		return
	}
	if j == nil {
		if isAtomicMode() && status == "completed" {
			recordAtomicSuccess()
		}
		return
	}
	_ = j.closeFinish(status, processed, writtenBytes, displacedBytes)
	if processed > 0 {
		runNumber("runId", j.runID)
		runData("runId", j.runID)
		runData("undoable", true)
		runData("storage", "recycle-bin")
		runUndo(true, "recycle-bin", j.runID)
		fmt.Printf("run %d: %d file(s) rehashed (previous version(s) in Recycle Bin), can be undone with: filedo undo %d\n",
			j.runID, processed, j.runID)
	}
	if isAtomicMode() && status == "completed" {
		recordAtomicSuccess()
	}
}

func (s *rehashUndoSession) finishAtomic(status string, processedTotal int64) bool {
	if s == nil {
		return true
	}
	s.mu.Lock()
	j := s.journal
	processed := s.processed
	writtenBytes := s.writtenBytes
	displacedBytes := s.displacedBytes
	s.mu.Unlock()

	if j == nil {
		recordAtomicRollbackOutcome(atomicRollbackReport{Enabled: true, RolledBack: false, RollbackClean: true}, 0, "none")
		return true
	}
	_ = j.closeFinish(status, processed, writtenBytes, displacedBytes)
	report := performAtomicRollback(j.runID)
	recordAtomicRollbackOutcome(report, j.runID, "recycle-bin")
	runNumber("runId", j.runID)
	runData("runId", j.runID)
	if report.RollbackClean {
		runData("undoable", false)
		runData("storage", "none")
		return true
	}
	runData("undoable", true)
	runData("storage", "recycle-bin")
	return false
}

func runRehashSingleFile(absSrc string, permanent bool, hl *HistoryLogger) error {
	ctx := rehashContext()
	if isDryRun() {
		runStep("rehash", "Checking file eligibility for rehash")
		var stats rehashStats
		spec, sz, err := rehash.CheckFile(ctx, absSrc)
		if err != nil {
			if se, ok := rehash.IsSkip(err); ok {
				stats.countSkip(se.Code)
				stats.recordNumbers()
				runNumber("plannedFiles", int64(0))
				runNumber("plannedBytes", int64(0))
				runData("dryRun", true)
				runData("undoFeasible", false)
				runData("undoStorage", "none")
				fmt.Printf("Dry run (rehash): SKIPPED %s (%s); nothing modified.\n", filepath.Base(absSrc), se.Reason)
				return nil
			}
			stats.failed++
			stats.causes.keep(err)
			stats.recordNumbers()
			return stats.causes.classify(fmt.Errorf("rehash dry-run check failed for %s: %w", absSrc, err))
		}
		canUndo := !permanent
		undoReason := ""
		if canUndo {
			volRoot, _ := volumeRootForUndoPath(absSrc)
			ok, reason, perr := checkRecyclePreflight(map[string]int64{volRoot: sz})
			if perr != nil {
				return perr
			}
			if !ok {
				canUndo = false
				undoReason = reason
			}
		}
		storage := "recycle-bin"
		if !canUndo {
			storage = "none"
		}
		stats.recordNumbers()
		runNumber("plannedFiles", int64(1))
		runNumber("plannedBytes", sz)
		runData("dryRun", true)
		runData("format", spec.Name)
		runData("undoFeasible", canUndo)
		runData("undoStorage", storage)
		if undoReason != "" {
			runData("undoReason", undoReason)
		}
		if !canUndo && !permanent && undoReason != "" {
			runNext(outcomeNext{
				AllowOption: "--permanent",
				Hint:        undoReason + "; pass --permanent to rehash without keeping the original in the Recycle Bin.",
			})
		}
		fmt.Printf("Dry run (rehash): would rehash 1 file (%s, %s, %s, storage=%s); nothing modified.\n",
			absSrc, spec.Name, formatBytesInt64(sz), storage)
		return nil
	}

	if !permanent {
		if _, sz, cerr := rehash.CheckFile(ctx, absSrc); cerr == nil {
			volRoot, _ := volumeRootForUndoPath(absSrc)
			ok, reason, perr := checkRecyclePreflight(map[string]int64{volRoot: sz})
			if perr != nil {
				return perr
			}
			if !ok {
				return undoPreflightRefusal(reason, "pass --permanent to rehash without keeping the original in the Recycle Bin")
			}
			if isAtomicMode() {
				if lerr := probeAtomicFileLock(absSrc, true); lerr != nil {
					recordAtomicPreflightFailure(absSrc, lerr)
					return lerr
				}
			}
		}
	}

	runStep("rehash", "Rehashing single file")
	var stats rehashStats
	var verifyFn func(string, [sha256.Size]byte, int64) error
	if isVerifiedMode() {
		verifyFn = func(partialPath string, sum [sha256.Size]byte, sz int64) error {
			return verifyWrittenFile(ctx, partialPath, sum, sz)
		}
	}
	undoSess := newRehashUndoSession(fmt.Sprintf("rehash %s", absSrc), 1, 0, permanent)
	res, err := rehash.RewriteFileWithOptions(ctx, absSrc, rehash.RewriteOptions{
		Verify: verifyFn,
		Commit: undoSess.commitHook(ctx, absSrc),
	})
	if err != nil {
		if runStopRequested() || errors.Is(err, context.Canceled) {
			if isAtomicMode() {
				undoSess.finishAtomic("stopped", 0)
			} else {
				undoSess.finish("stopped", 0)
			}
			stats.recordNumbers()
			fmt.Println("Stopped before completion - the file was not changed.")
			return nil
		}
		if se, ok := rehash.IsSkip(err); ok {
			undoSess.finish("completed", 0)
			stats.countSkip(se.Code)
			fmt.Printf("SKIPPED: %s (%s)\n", filepath.Base(absSrc), se.Reason)
			stats.recordNumbers()
			runSummary(fmt.Sprintf("Rehashed: 0, Skipped: 1 (%s)", se.Code))
			return nil
		}
		if isAtomicMode() {
			undoSess.finishAtomic("failed", 0)
		} else {
			undoSess.finish("failed", 0)
		}
		stats.failed++
		stats.causes.keep(err)
		stats.recordNumbers()
		return stats.causes.classify(fmt.Errorf("rehash failed for %s: %w", absSrc, err))
	}

	stats.processed = 1
	stats.bytesRead = res.OriginalSize
	stats.bytesWritten = res.OutputSize
	stats.recordNumbers()
	undoSess.finish("completed", 1)
	if isReceiptEnabled() {
		recordReceiptFile("rehashed", "", absSrc, res.OutputSize, hex.EncodeToString(res.OutputSHA256[:]), isVerifiedMode())
	}

	fmt.Printf("REHASHED: %s [%s, %+d B, SHA-256 %s.. -> %s..]\n",
		absSrc, res.Format, res.SizeDelta,
		hex.EncodeToString(res.OriginalSHA256[:6]),
		hex.EncodeToString(res.OutputSHA256[:6]))
	runSummary(fmt.Sprintf("Rehashed: 1 (%s, %+d B)", res.Format, res.SizeDelta))
	return nil
}

type rehashItem struct {
	rel  string
	src  string
	size int64
}

func runRehashTree(absSrc string, permanent bool, hl *HistoryLogger) error {
	ctx := rehashContext()
	rootVol := backupIsRoot(absSrc)
	var stats rehashStats

	runStep("scan", "Scanning source tree")
	type rehashSkipLog struct {
		rel    string
		reason string
		line   string
	}
	type rehashFailLog struct {
		rel string
		err error
		dir string
	}
	var (
		scanMu sync.Mutex
		items  []rehashItem
		skips  []rehashSkipLog
		fails  []rehashFailLog
	)

	walkWorkers := workersForPaths(WorkloadMetadataWalk, absSrc)
	scanStop := func() bool { return runStopRequested() || ctx.Err() != nil }
	werr := walkDirParallel(walkWorkers, walkDirTask{dir: absSrc, rel: ""}, scanStop, os.ReadDir, func(task walkDirTask, des []os.DirEntry, rerr error) ([]walkDirTask, error) {
		if rerr != nil {
			scanMu.Lock()
			fails = append(fails, rehashFailLog{rel: task.dir, err: rerr, dir: task.dir})
			scanMu.Unlock()
			return nil, nil
		}
		des = userEntries(absSrc, task.dir, des)
		sort.Slice(des, func(i, j int) bool { return des[i].Name() < des[j].Name() })
		losers := caseCollisionLosers(task.dir)

		var (
			subs       []walkDirTask
			localItems []rehashItem
			localSkips []rehashSkipLog
			localFails []rehashFailLog
		)
		for _, de := range des {
			if scanStop() {
				return nil, context.Canceled
			}
			name := de.Name()
			full := fsx.Child(task.dir, name)
			itemRel := name
			if task.rel != "" {
				itemRel = filepath.Join(task.rel, name)
			}

			if task.rel == "" && rootVol && isVolumeRootSystemEntry(name) {
				localSkips = append(localSkips, rehashSkipLog{
					rel:    itemRel,
					reason: "volume system entry",
					line:   fmt.Sprintf("SKIPPED: %s (volume system entry)", itemRel),
				})
				continue
			}

			if winner, lost := losers[full]; lost {
				localSkips = append(localSkips, rehashSkipLog{
					rel:    itemRel,
					reason: "case-insensitive name collision",
					line:   fmt.Sprintf("SKIPPED: %s (case-insensitive name collision with %s)", itemRel, filepath.Base(winner)),
				})
				continue
			}

			fi, lerr := os.Lstat(full)
			if lerr != nil {
				localFails = append(localFails, rehashFailLog{rel: itemRel, err: lerr})
				continue
			}
			if fi.Mode()&fs.ModeSymlink != 0 || fdsecRefusedReparse(full) {
				localSkips = append(localSkips, rehashSkipLog{
					rel:    itemRel,
					reason: "reparse point or link not followed",
					line:   fmt.Sprintf("SKIPPED: %s (reparse point or link not followed)", itemRel),
				})
				continue
			}
			if fi.IsDir() {
				subs = append(subs, walkDirTask{dir: full, rel: itemRel})
				continue
			}
			if isPartialName(name) {
				localSkips = append(localSkips, rehashSkipLog{
					rel:    itemRel,
					reason: "unfinished partial file",
					line:   fmt.Sprintf("SKIPPED: %s (unfinished partial file)", itemRel),
				})
				continue
			}
			if !fi.Mode().IsRegular() {
				localSkips = append(localSkips, rehashSkipLog{
					rel:    itemRel,
					reason: "not a regular file",
					line:   fmt.Sprintf("SKIPPED: %s (not a regular file)", itemRel),
				})
				continue
			}

			localItems = append(localItems, rehashItem{rel: itemRel, src: full, size: fi.Size()})
		}

		if len(localItems) > 0 || len(localSkips) > 0 || len(localFails) > 0 {
			scanMu.Lock()
			items = append(items, localItems...)
			skips = append(skips, localSkips...)
			fails = append(fails, localFails...)
			scanMu.Unlock()
		}
		return subs, nil
	})

	if (werr != nil && (errors.Is(werr, context.Canceled) || errors.Is(werr, errRunStopped))) || scanStop() {
		stats.recordNumbers()
		fmt.Println("\nStopped during scan - nothing was changed.")
		return nil
	}

	sort.Slice(skips, func(i, j int) bool { return skips[i].rel < skips[j].rel })
	for _, s := range skips {
		stats.skippedOther++
		runItem("skipped", s.rel, s.reason)
		fmt.Println(s.line)
	}
	sort.Slice(fails, func(i, j int) bool { return fails[i].rel < fails[j].rel })
	for _, f := range fails {
		stats.failed++
		stats.causes.keep(f.err)
		runItem("failed", f.rel, f.err.Error())
		if f.dir != "" {
			fmt.Printf("FAILED: %s (cannot read directory: %v)\n", f.dir, f.err)
		} else {
			fmt.Printf("FAILED: %s (cannot stat: %v)\n", f.rel, f.err)
		}
	}
	sort.Slice(items, func(i, j int) bool { return items[i].rel < items[j].rel })
	if isDryRun() {
		var plannedFiles, plannedBytes int64
		byVol := make(map[string]int64)
		for _, it := range items {
			if scanStop() {
				return nil
			}
			_, sz, err := rehash.CheckFile(ctx, it.src)
			if err != nil {
				if se, ok := rehash.IsSkip(err); ok {
					stats.countSkip(se.Code)
					runItem("skipped", it.rel, se.Reason)
					continue
				}
				stats.failed++
				stats.causes.keep(err)
				runItem("failed", it.rel, err.Error())
				continue
			}
			plannedFiles++
			plannedBytes += sz
			volRoot, _ := volumeRootForUndoPath(it.src)
			byVol[volRoot] += sz
		}
		canUndo := !permanent && plannedFiles > 0
		undoReason := ""
		if canUndo {
			ok, reason, perr := checkRecyclePreflight(byVol)
			if perr != nil {
				return perr
			}
			if !ok {
				canUndo = false
				undoReason = reason
			}
		}
		storage := "recycle-bin"
		if !canUndo {
			storage = "none"
		}
		stats.recordNumbers()
		runNumber("plannedFiles", plannedFiles)
		runNumber("plannedBytes", plannedBytes)
		runData("dryRun", true)
		runData("undoFeasible", canUndo)
		runData("undoStorage", storage)
		if undoReason != "" {
			runData("undoReason", undoReason)
		}
		if !canUndo && !permanent && undoReason != "" {
			runNext(outcomeNext{
				AllowOption: "--permanent",
				Hint:        undoReason + "; pass --permanent to rehash without keeping originals in the Recycle Bin.",
			})
		}
		fmt.Printf("Dry run (rehash): would rehash %d file(s) (%s, storage=%s), skipped %d, failed %d; nothing modified.\n",
			plannedFiles, formatBytesInt64(plannedBytes), storage, stats.skippedTotal(), stats.failed)
		if stats.failed > 0 {
			return stats.causes.classify(fmt.Errorf("%d file(s) failed rehash dry-run check", stats.failed))
		}
		return nil
	}
	var totalBytes int64
	byVol := make(map[string]int64)
	for _, it := range items {
		totalBytes += it.size
		if _, ok := rehash.FormatForExtension(filepath.Ext(it.src)); ok {
			volRoot, _ := volumeRootForUndoPath(it.src)
			byVol[volRoot] += it.size
		}
	}
	if !permanent && len(byVol) > 0 {
		ok, reason, perr := checkRecyclePreflight(byVol)
		if perr != nil {
			return perr
		}
		if !ok {
			return undoPreflightRefusal(reason, "pass --permanent to rehash without keeping originals in the Recycle Bin")
		}
	}
	if isAtomicMode() {
		if len(fails) > 0 {
			recordAtomicPreflightFailure(fails[0].rel, fails[0].err)
			stats.recordNumbers()
			return stats.causes.classify(fmt.Errorf("atomic rehash preflight failed: %w", fails[0].err))
		}
		for _, it := range items {
			if _, ok := rehash.FormatForExtension(filepath.Ext(it.src)); ok {
				if lerr := probeAtomicFileLock(it.src, true); lerr != nil {
					recordAtomicPreflightFailure(it.src, lerr)
					return lerr
				}
			}
		}
	}

	undoSess := newRehashUndoSession(fmt.Sprintf("rehash %s", absSrc), int64(len(items)), totalBytes, permanent)

	runStep("rehash", fmt.Sprintf("Processing %d regular file(s)", len(items)))
	started := time.Now()
	totalItems := int64(len(items))
	var doneItems int64
	var doneBytes int64
	var atomicFailed atomic.Bool
	workerStop := func() bool {
		return scanStop() || (isAtomicMode() && atomicFailed.Load())
	}

	stopped := func(done int64) error {
		if isAtomicMode() {
			if undoSess.finishAtomic("stopped", stats.processed) {
				stats.processed = 0
				stats.bytesRead = 0
				stats.bytesWritten = 0
			}
		} else {
			undoSess.finish("stopped", stats.processed)
		}
		stats.recordNumbers()
		fmt.Printf("\nStopped after %d/%d file(s) - rehashed files are complete, the rest were not changed.\n",
			done, totalItems)
		return nil
	}

	writeWorkers := workersForPaths(WorkloadWriteModify, absSrc)
	memSem := newByteSemaphore(scaledByteLimit(rehash.MaxInMemoryBytes, 512<<20, 64<<20))
	var verifyFn func(string, [sha256.Size]byte, int64) error
	if isVerifiedMode() {
		verifyFn = func(partialPath string, sum [sha256.Size]byte, sz int64) error {
			return verifyWrittenFile(ctx, partialPath, sum, sz)
		}
	}
	var mu sync.Mutex
	parallelForEach(writeWorkers, items, workerStop, func(_ int, it rehashItem) {
		budget := it.size
		if budget > rehash.MaxInMemoryBytes {
			budget = rehash.MaxInMemoryBytes
		}
		if !memSem.acquire(budget, workerStop) {
			return
		}
		res, err := rehash.RewriteFileWithOptions(ctx, it.src, rehash.RewriteOptions{
			Verify: verifyFn,
			Commit: undoSess.commitHook(ctx, it.src),
		})
		memSem.release(budget)
		if err != nil && (runStopRequested() || errors.Is(err, context.Canceled)) {
			return
		}

		mu.Lock()
		doneItems++
		if err != nil {
			if se, ok := rehash.IsSkip(err); ok {
				stats.countSkip(se.Code)
				runItem("skipped", it.rel, se.Reason)
				fmt.Printf("SKIPPED: %s (%s)\n", it.rel, se.Reason)
			} else {
				stats.failed++
				stats.causes.keep(err)
				runItem("failed", it.rel, err.Error())
				fmt.Printf("FAILED: %s (%v)\n", it.rel, err)
				if isAtomicMode() {
					atomicFailed.Store(true)
				}
			}
		} else {
			stats.processed++
			stats.bytesRead += res.OriginalSize
			stats.bytesWritten += res.OutputSize
			doneBytes += res.OutputSize
			if isReceiptEnabled() {
				recordReceiptFile("rehashed", "", it.src, res.OutputSize, hex.EncodeToString(res.OutputSHA256[:]), isVerifiedMode())
			}
			fmt.Printf("REHASHED: %s [%s, %+d B]\n", it.rel, res.Format, res.SizeDelta)
		}

		elapsed := time.Since(started).Seconds()
		speed := 0.0
		if elapsed > 0 {
			speed = float64(doneBytes) / elapsed
		}
		EmitProgressEvent(doneItems, totalItems, doneBytes, totalBytes, speed, it.rel)
		mu.Unlock()
	})

	if scanStop() {
		return stopped(doneItems)
	}

	jStatus := "completed"
	if stats.failed > 0 {
		if stats.processed > 0 {
			jStatus = "partial"
		} else {
			jStatus = "failed"
		}
	}
	if isAtomicMode() && stats.failed > 0 {
		if undoSess.finishAtomic(jStatus, stats.processed) {
			clearRunReceiptItems()
			stats.processed = 0
			stats.bytesRead = 0
			stats.bytesWritten = 0
		}
		stats.recordNumbers()
		summary := fmt.Sprintf("rehash completed with %d failed file(s)", stats.failed)
		if cause := stats.causes.get(); isVerifyMismatch(cause) && stats.failed == 1 {
			return fmt.Errorf("%s: %w", summary, cause)
		}
		return stats.causes.classify(errors.New(summary))
	}
	undoSess.finish(jStatus, stats.processed)
	stats.recordNumbers()
	fmt.Printf("\nrehash summary: %d rehashed, %d skipped (%d unsupported/invalid/signed, %d other), %d failed\n",
		stats.processed, stats.skippedTotal(), stats.skippedUnsupported, stats.skippedOther, stats.failed)
	runSummary(fmt.Sprintf("Rehashed: %d, Skipped: %d, Failed: %d", stats.processed, stats.skippedTotal(), stats.failed))

	if stats.failed > 0 {
		summary := fmt.Sprintf("rehash completed with %d failed file(s)", stats.failed)
		if cause := stats.causes.get(); isVerifyMismatch(cause) && stats.failed == 1 {
			return fmt.Errorf("%s: %w", summary, cause)
		}
		return stats.causes.classify(errors.New(summary))
	}
	return nil
}
