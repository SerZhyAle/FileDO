//go:build windows

package main

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"sort"
	"strings"
	"sync"
	"time"

	"filedo/fsx"
)

// Safe one-way folder mirror with optional read-back SHA-256 verification,
// empty-source safety guard, and single-run undoable pruning (FILEDO-0331):
//
//	filedo mirror <source> [to] <destination>
//	       [--strategy <auto|balanced|fast|sync|max|safe|rescue>]
//	       [--prune|--no-prune]
//	       [--verify]
//	       [--by-hash]
//	       [--allow-empty-source]
//	       [--keep-empty-dirs]
//	       [--yes|-y|y|--force|force|/y]
//	       [--permanent|--no-undo]
//	       [nohist|no_history] [-- <paths...>]

type mirrorOpts struct {
	src              string
	dst              string
	strategy         string
	prune            bool
	verify           bool
	byHash           bool
	allowEmptySource bool
	keepEmptyDirs    bool
	yes              bool
	permanent        bool
}

type mirrorStepStatus struct {
	Step      string `json:"step"`
	Status    string `json:"status"`
	ElapsedMs int64  `json:"elapsedMs"`
	Message   string `json:"message,omitempty"`
}

type mirrorFileEntry struct {
	Key        string
	Rel        string
	Abs        string
	Size       int64
	ModTime    time.Time
	Mode       uint32
	VolumeRoot string
}

type mirrorDirEntry struct {
	Key string
	Rel string
	Abs string
}

type mirrorTreeScan struct {
	files           map[string]mirrorFileEntry
	fileOrder       []string
	dirs            map[string]mirrorDirEntry
	dirOrder        []string
	reparse         map[string]string
	skippedPartials []string
	collisions      []string
	scanErrs        []error
}

type mirrorCopyPlan struct {
	srcRel     string
	srcAbs     string
	dstAbs     string
	oldDstAbs  string
	srcSize    int64
	srcModTime time.Time
	srcMode    uint32
	update     bool
	dstSize    int64
	dstModTime time.Time
	dstMode    uint32
	dstVolRoot string
}

type mirrorPruneFile struct {
	Key        string
	Rel        string
	Abs        string
	Size       int64
	ModTime    time.Time
	Mode       uint32
	VolumeRoot string
}

// Test seams (nil in shipped code).
var (
	mirrorBeforeVerify func(srcAbs, partialPath, dstAbs string)
	mirrorBeforePrune  func(items []mirrorPruneFile)
	mirrorStageHook    func(ctx context.Context, srcAbs string, srcInfo os.FileInfo, dstAbs string, buf []byte, verify bool) (*fsx.PartialFile, string, error)
)

func normalizeMirrorStrategy(raw string) (string, error) {
	switch strings.ToLower(strings.TrimSpace(raw)) {
	case "", "auto":
		return "auto", nil
	case "balanced":
		return "balanced", nil
	case "fast":
		return "fast", nil
	case "sync":
		return "sync", nil
	case "max":
		return "max", nil
	case "safe", "rescue":
		return "safe", nil
	default:
		return "", exitClassf(10, "unknown mirror strategy %q (supported: auto, balanced, fast, sync, max, safe, rescue)", raw)
	}
}

func parseMirrorArgs(args []string) (*mirrorOpts, error) {
	o := &mirrorOpts{
		strategy: "auto",
		prune:    true,
	}
	var positional []string
	haveTo := false
	endOpts := false

	for i := 0; i < len(args); i++ {
		t := args[i]
		if !endOpts && t == "--" {
			endOpts = true
			continue
		}
		if endOpts {
			positional = append(positional, t)
			continue
		}
		lt := strings.ToLower(t)
		key, inlineVal, hasEq := splitFlagToken(t)
		switch {
		case lt == "to" || lt == "--to":
			if hasEq {
				if strings.TrimSpace(inlineVal) == "" {
					return nil, exitClassf(10, "to needs a destination path")
				}
				o.dst, haveTo = inlineVal, true
				continue
			}
			if i+1 >= len(args) {
				return nil, exitClassf(10, "to needs a destination path")
			}
			o.dst, haveTo = args[i+1], true
			i++
		case key == "--strategy" || key == "-strategy" || lt == "strategy":
			val := inlineVal
			if !hasEq {
				if i+1 >= len(args) {
					return nil, exitClassf(10, "%s needs a strategy name (auto, balanced, fast, sync, max, safe, rescue)", t)
				}
				val = args[i+1]
				i++
			}
			norm, serr := normalizeMirrorStrategy(val)
			if serr != nil {
				return nil, serr
			}
			o.strategy = norm
		case key == "--prune" || key == "-prune":
			b, berr := parseBoolFlagValue(key, inlineVal, hasEq)
			if berr != nil {
				return nil, berr
			}
			o.prune = b
		case key == "--no-prune" || key == "-no-prune":
			b, berr := parseBoolFlagValue(key, inlineVal, hasEq)
			if berr != nil {
				return nil, berr
			}
			o.prune = !b
		case key == "--verify" || key == "-verify":
			b, berr := parseBoolFlagValue(key, inlineVal, hasEq)
			if berr != nil {
				return nil, berr
			}
			o.verify = b
		case key == "--by-hash" || key == "-by-hash":
			b, berr := parseBoolFlagValue(key, inlineVal, hasEq)
			if berr != nil {
				return nil, berr
			}
			o.byHash = b
		case key == "--allow-empty-source" || key == "-allow-empty-source":
			b, berr := parseBoolFlagValue(key, inlineVal, hasEq)
			if berr != nil {
				return nil, berr
			}
			o.allowEmptySource = b
		case key == "--keep-empty-dirs" || key == "-keep-empty-dirs":
			b, berr := parseBoolFlagValue(key, inlineVal, hasEq)
			if berr != nil {
				return nil, berr
			}
			o.keepEmptyDirs = b
		case lt == "--permanent" || lt == "--no-undo":
			o.permanent = true
		case lt == "--yes" || lt == "-y" || lt == "y" || lt == "--force" || lt == "force" || lt == "/y":
			o.yes = true
		case lt == "nohist" || lt == "no_history":
			// Handled at outer command/history layer.
		case strings.HasPrefix(t, "-"):
			return nil, exitClassf(10, "unknown option %q for mirror (pass -- before a path starting with '-')", t)
		default:
			positional = append(positional, t)
		}
	}

	if haveTo {
		if len(positional) != 1 {
			return nil, exitClassf(10, "mirror requires one source and one destination: filedo mirror <source> [to] <destination>")
		}
		o.src = positional[0]
	} else {
		if len(positional) != 2 {
			return nil, exitClassf(10, "mirror requires source and destination paths: filedo mirror <source> [to] <destination>")
		}
		o.src = positional[0]
		o.dst = positional[1]
	}
	if strings.TrimSpace(o.src) == "" || strings.TrimSpace(o.dst) == "" {
		return nil, exitClassf(10, "mirror requires non-empty source and destination paths")
	}
	return o, nil
}

func handleMirrorCommand(args []string, hl *HistoryLogger) error {
	o, err := parseMirrorArgs(args)
	target := ""
	if o != nil {
		target = o.src
	}
	hl.SetCommand("mirror", target, "mirror")
	beginRun(runActs, "mirror", target, append([]string{"mirror"}, args...))
	if perr := refusePlanOutUnsupported("mirror"); perr != nil {
		return perr
	}
	if isAtomicMode() {
		return refuseAtomicIrreversible("mirror", "mirror uses copy-first, prune-last staging and single-run Recycle Bin undo rather than --atomic rollback")
	}
	restoreModes, rmErr := applyPendingRunModes("mirror")
	if rmErr != nil {
		return rmErr
	}
	defer restoreModes()
	if err != nil {
		return err
	}
	if !o.permanent && envNoRecycle() {
		o.permanent = true
	}
	return runMirror(o, hl)
}

func scanMirrorTree(rootAbs string, isDest bool) mirrorTreeScan {
	scan := mirrorTreeScan{
		files:   make(map[string]mirrorFileEntry),
		dirs:    make(map[string]mirrorDirEntry),
		reparse: make(map[string]string),
	}

	var walk func(dirAbs, relPrefix string)
	walk = func(dirAbs, relPrefix string) {
		entries, err := os.ReadDir(dirAbs)
		if err != nil {
			scan.scanErrs = append(scan.scanErrs, err)
			runItem("failed", dirAbs, err.Error())
			return
		}
		entries = userEntries(rootAbs, dirAbs, entries)
		sort.Slice(entries, func(i, j int) bool {
			return entries[i].Name() < entries[j].Name()
		})
		for _, entry := range entries {
			name := entry.Name()
			p := fsx.Child(dirAbs, name)
			rel := name
			if relPrefix != "" {
				rel = filepath.ToSlash(filepath.Join(relPrefix, name))
			}
			key := strings.ToLower(rel)

			fi, lerr := os.Lstat(p)
			if lerr != nil {
				scan.scanErrs = append(scan.scanErrs, lerr)
				runItem("failed", p, lerr.Error())
				continue
			}
			if isInspectReparseLink(p, fi) {
				scan.reparse[key] = p
				if !isDest {
					runItem("skipped", p, "reparse point (symlink/junction) skipped; never followed")
				}
				continue
			}
			if fi.IsDir() {
				if prev, dup := scan.dirs[key]; dup {
					scan.collisions = append(scan.collisions, fmt.Sprintf("case collision between %q and %q", prev.Rel, rel))
					continue
				}
				scan.dirs[key] = mirrorDirEntry{Key: key, Rel: rel, Abs: p}
				scan.dirOrder = append(scan.dirOrder, key)
				walk(p, rel)
				continue
			}
			if isPartialName(name) {
				scan.skippedPartials = append(scan.skippedPartials, p)
				if !isDest {
					runItem("skipped", p, "partial FileDO transfer file skipped")
				}
				continue
			}
			if !fi.Mode().IsRegular() {
				scan.reparse[key] = p
				if !isDest {
					runItem("skipped", p, "special non-regular file skipped")
				}
				continue
			}
			if prev, dup := scan.files[key]; dup {
				scan.collisions = append(scan.collisions, fmt.Sprintf("case collision between %q and %q", prev.Rel, rel))
				continue
			}
			volRoot, _ := volumeRootForUndoPath(p)
			scan.files[key] = mirrorFileEntry{
				Key:        key,
				Rel:        rel,
				Abs:        p,
				Size:       fi.Size(),
				ModTime:    fsx.ModTimeOf(fi),
				Mode:       uint32(fi.Mode().Perm()),
				VolumeRoot: volRoot,
			}
			scan.fileOrder = append(scan.fileOrder, key)
		}
	}
	walk(rootAbs, "")
	return scan
}

func mirrorFilesEqual(ctx context.Context, sf, df mirrorFileEntry, byHash bool) (bool, error) {
	if sf.Size != df.Size {
		return false, nil
	}
	if !byHash {
		return sameModTime(sf.ModTime, df.ModTime), nil
	}
	if sf.Size == 0 {
		return true, nil
	}
	srcSum, srcLen, sErr := hashFileBufferedSHA256(ctx, sf.Abs)
	if sErr != nil {
		return false, sErr
	}
	dstRes, dErr := hashFileUnbuffered(ctx, df.Abs)
	if dErr != nil {
		return false, dErr
	}
	if !dstRes.Unbuffered {
		noteBufferedFallback()
	}
	if srcLen != sf.Size || dstRes.Size != df.Size {
		return false, nil
	}
	return srcSum == dstRes.SHA256, nil
}

type mirrorUndoSession struct {
	mu          sync.Mutex
	summary     string
	permanent   bool
	storage     string
	planned     int64
	plannedSize int64
	journal     *undoJournalWriter
	seq         int
	seenDirs    map[string]bool
	srcRoot     string // a new folder below dstRoot takes the look of its source folder
	dstRoot     string
}

func newMirrorUndoSession(summary string, permanent bool, storage string, plannedFiles, plannedBytes int64) *mirrorUndoSession {
	return &mirrorUndoSession{
		summary:     summary,
		permanent:   permanent,
		storage:     storage,
		planned:     plannedFiles,
		plannedSize: plannedBytes,
		seenDirs:    make(map[string]bool),
	}
}

func (s *mirrorUndoSession) ensureJournalLocked() (*undoJournalWriter, error) {
	if s.journal != nil {
		return s.journal, nil
	}
	j, err := openUndoJournal(undoRunHeader{
		Operation:    "mirror",
		Summary:      s.summary,
		Undoable:     true,
		Storage:      s.storage,
		PlannedFiles: s.planned,
		PlannedBytes: s.plannedSize,
	})
	if err != nil {
		return nil, err
	}
	s.journal = j
	return j, nil
}

func (s *mirrorUndoSession) ensureDir(dir string) error {
	s.mu.Lock()
	defer s.mu.Unlock()

	missing := missingDirsTopDown(dir)
	if err := os.MkdirAll(dir, 0o755); err != nil {
		return err
	}
	if len(missing) > 0 {
		if rel, err := fsx.Rel(s.dstRoot, dir); err == nil {
			takeFolderLooks(missing, fsx.Under(s.srcRoot, rel), s.srcRoot)
		}
	}
	if s.permanent || len(missing) == 0 {
		return nil
	}
	var lines []undoJournalLine
	for _, d := range missing {
		key := strings.ToLower(filepath.Clean(d))
		if s.seenDirs[key] {
			continue
		}
		s.seenDirs[key] = true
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
	if len(lines) == 0 {
		return nil
	}
	j, err := s.ensureJournalLocked()
	if err != nil {
		return err
	}
	return j.recordEntries(lines)
}

// recordRemovedFolders puts the empty folders that the mirror removed into its undo run.
func (s *mirrorUndoSession) recordRemovedFolders(removed []removedFolder) error {
	if s.permanent || len(removed) == 0 {
		return nil
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	j, err := s.ensureJournalLocked()
	if err != nil {
		return err
	}
	lines := removedFolderLines(removed, s.seq)
	s.seq += len(lines)
	return j.recordEntries(lines)
}

func (s *mirrorUndoSession) nextSeqLocked() int {
	s.seq++
	return s.seq
}

func mirrorStageFileOnce(ctx context.Context, srcAbs string, srcInfo os.FileInfo, dstAbs string, buf []byte, verify bool) (*fsx.PartialFile, string, error) {
	if mirrorStageHook != nil {
		return mirrorStageHook(ctx, srcAbs, srcInfo, dstAbs, buf, verify)
	}
	return mirrorStageFileRaw(ctx, srcAbs, srcInfo, dstAbs, buf, verify)
}

func mirrorStageFileRaw(ctx context.Context, srcAbs string, srcInfo os.FileInfo, dstAbs string, buf []byte, verify bool) (*fsx.PartialFile, string, error) {
	in, err := openFileWithLockRetry(ctx, srcAbs)
	if err != nil {
		return nil, "", fmt.Errorf("cannot open source %q: %w", srcAbs, err)
	}
	defer in.Close()

	partial, err := fsx.CreatePartial(dstAbs)
	if err != nil {
		return nil, "", fmt.Errorf("cannot create staged partial for %q: %w", dstAbs, err)
	}
	partial.KeepFrom(srcAbs)

	h := sha256.New()
	var written int64
	for {
		if ctx != nil && ctx.Err() != nil {
			partial.Abort()
			return nil, "", errRunStopped
		}
		if runStopRequested() || guardBudgetStop()() {
			partial.Abort()
			return nil, "", errRunStopped
		}
		n, rerr := in.Read(buf)
		if n > 0 {
			nw, werr := partial.Write(buf[:n])
			if werr != nil {
				partial.Abort()
				return nil, "", werr
			}
			if nw != n {
				partial.Abort()
				return nil, "", fmt.Errorf("short write for %q", dstAbs)
			}
			_, _ = h.Write(buf[:n])
			written += int64(nw)
		}
		if rerr != nil {
			if errors.Is(rerr, io.EOF) {
				break
			}
			partial.Abort()
			return nil, "", rerr
		}
	}
	if written != srcInfo.Size() {
		partial.Abort()
		return nil, "", fmt.Errorf("%w: %q (read %d bytes, expected %d)", errSourceChanged, srcAbs, written, srcInfo.Size())
	}

	var expected [sha256.Size]byte
	copy(expected[:], h.Sum(nil))
	shaHex := hex.EncodeToString(expected[:])
	if verify {
		if err := partial.SyncAndClose(fsx.ModTimeOf(srcInfo)); err != nil {
			partial.Abort()
			return nil, "", err
		}
		if mirrorBeforeVerify != nil {
			mirrorBeforeVerify(srcAbs, partial.PartialPath(), dstAbs)
		}
		if err := verifyWrittenFile(ctx, partial.PartialPath(), expected, srcInfo.Size()); err != nil {
			partial.Abort()
			return nil, "", err
		}
	}
	return partial, shaHex, nil
}

// mirrorStageFile stages one file; a file that another program saved while it was
// read is read again, a few times (FILEDO-1173). pl gets the size and the time of
// the version staged.
func mirrorStageFile(ctx context.Context, pl *mirrorCopyPlan, bufSize int, verify bool, damagedHandler *DamagedDiskHandler) (*fsx.PartialFile, string, error) {
	for attempt := 1; ; attempt++ {
		srcInfo, err := os.Lstat(pl.srcAbs)
		if err != nil {
			return nil, "", err
		}
		partial, shaHex, err := mirrorStageVersion(ctx, *pl, srcInfo, bufSize, verify, damagedHandler)
		if err == nil {
			pl.srcSize, pl.srcModTime = srcInfo.Size(), fsx.ModTimeOf(srcInfo)
			return partial, shaHex, nil
		}
		if !errors.Is(err, errSourceChanged) || attempt == 5 {
			return nil, "", err
		}
		select {
		case <-ctx.Done():
			return nil, "", errRunStopped
		case <-time.After(time.Duration(attempt) * 40 * time.Millisecond):
		}
	}
}

func mirrorStageVersion(ctx context.Context, pl mirrorCopyPlan, srcInfo os.FileInfo, bufSize int, verify bool, damagedHandler *DamagedDiskHandler) (*fsx.PartialFile, string, error) {
	if damagedHandler != nil && damagedHandler.ShouldSkip(pl.srcAbs, srcInfo) {
		return nil, "", fmt.Errorf("source %q is recorded in damaged-disk skip list", pl.srcAbs)
	}
	attempts := 1
	if damagedHandler != nil {
		attempts = 2
	}
	for attempt := 1; attempt <= attempts; attempt++ {
		buf, release := takeCopyBuffer(bufSize)
		partial, shaHex, serr := mirrorStageFileOnce(ctx, pl.srcAbs, srcInfo, pl.dstAbs, buf, verify)
		release()
		if serr == nil {
			return partial, shaHex, nil
		}
		if isStopError(serr) || isVerifyMismatch(serr) || damagedHandler == nil {
			return nil, "", serr
		}
		reason := ""
		switch {
		case isCopyStall(serr):
			reason = "timeout"
		case isDeviceIOError(serr):
			reason = "I/O error"
		default:
			return nil, "", serr
		}
		if attempt >= attempts {
			damagedHandler.LogDamagedFile(pl.srcAbs, reason, srcInfo, attempt, serr.Error())
			return nil, "", &damagedSourceError{reason: reason, err: serr}
		}
		select {
		case <-ctx.Done():
			return nil, "", errRunStopped
		case <-time.After(250 * time.Millisecond):
		}
	}
	return nil, "", errors.New("mirror staging failed")
}

func mirrorHasProtectedDescendant(dirKey string, protectedKeys map[string]bool) bool {
	prefix := dirKey + "/"
	for k := range protectedKeys {
		if k == dirKey || strings.HasPrefix(k, prefix) {
			return true
		}
	}
	return false
}

func runMirror(o *mirrorOpts, hl *HistoryLogger) error {
	var steps []mirrorStepStatus
	addStep := func(name, status string, start time.Time, msg string) {
		ms := time.Since(start).Milliseconds()
		if ms < 0 {
			ms = 0
		}
		steps = append(steps, mirrorStepStatus{
			Step:      name,
			Status:    status,
			ElapsedMs: ms,
			Message:   msg,
		})
	}

	verifyEnabled := o.verify || isVerifiedMode()
	deleteMode := "recycle-bin"
	if o.permanent {
		deleteMode = "permanent"
	}
	baseData := func() map[string]interface{} {
		return map[string]interface{}{
			"strategy":   o.strategy,
			"prune":      o.prune,
			"verify":     verifyEnabled,
			"byHash":     o.byHash,
			"deleteMode": deleteMode,
			"steps":      steps,
		}
	}

	runStep("preflight", "Checking mirror source, destination, and safety guards")
	tPre := time.Now()
	normSrc, err := normalizeInspectTarget(o.src)
	if err != nil {
		addStep("preflight", "failed", tPre, err.Error())
		runSetData(baseData())
		return err
	}
	normDst, err := normalizeInspectTarget(o.dst)
	if err != nil {
		addStep("preflight", "failed", tPre, err.Error())
		runSetData(baseData())
		return err
	}

	srcAbsRaw, err := fsx.Abs(normSrc)
	if err != nil {
		srcAbsRaw = normSrc
	}
	srcAbs := trimTrailingSeparators(filepath.Clean(srcAbsRaw))

	dstAbsRaw, err := fsx.Abs(normDst)
	if err != nil {
		dstAbsRaw = normDst
	}
	dstAbs := trimTrailingSeparators(filepath.Clean(dstAbsRaw))

	srcInfo, lerr := os.Lstat(srcAbs)
	if lerr != nil {
		perr := preRunError(fmt.Errorf("source %q cannot be read: %w", srcAbs, lerr))
		addStep("preflight", "failed", tPre, perr.Error())
		runSetData(baseData())
		return perr
	}
	if isInspectReparseLink(srcAbs, srcInfo) {
		rerr := &jsonRefusalError{
			code:   12,
			reason: reasonProtectedTarget,
			err:    fmt.Errorf("refusing reparse point source %q (junction/symlink/mount point)", srcAbs),
		}
		addStep("preflight", "refused", tPre, rerr.Error())
		runSetData(baseData())
		return rerr
	}
	if _, isLink := copySourceRootLink(srcAbs); isLink {
		rerr := &jsonRefusalError{
			code:   12,
			reason: reasonProtectedTarget,
			err:    fmt.Errorf("refusing reparse point source %q", srcAbs),
		}
		addStep("preflight", "refused", tPre, rerr.Error())
		runSetData(baseData())
		return rerr
	}
	if !srcInfo.IsDir() {
		rerr := exitClassf(10, "mirror source %q is not a folder", srcAbs)
		addStep("preflight", "refused", tPre, rerr.Error())
		runSetData(baseData())
		return rerr
	}

	if perr := checkUndoProtectedPath(dstAbs); perr != nil {
		addStep("preflight", "refused", tPre, perr.Error())
		runSetData(baseData())
		return perr
	}
	if backupIsRoot(dstAbs) || isSystemVolumeRoot(dstAbs) {
		rerr := &jsonRefusalError{
			code:   12,
			reason: reasonProtectedTarget,
			err:    fmt.Errorf("refusing protected drive or volume root destination %q", dstAbs),
		}
		addStep("preflight", "refused", tPre, rerr.Error())
		runSetData(baseData())
		return rerr
	}
	dstExists := false
	if dstInfo, derr := os.Lstat(dstAbs); derr == nil {
		if isInspectReparseLink(dstAbs, dstInfo) {
			rerr := &jsonRefusalError{
				code:   12,
				reason: reasonProtectedTarget,
				err:    fmt.Errorf("refusing reparse point destination %q (junction/symlink/mount point)", dstAbs),
			}
			addStep("preflight", "refused", tPre, rerr.Error())
			runSetData(baseData())
			return rerr
		}
		if !dstInfo.IsDir() {
			rerr := exitClassf(10, "mirror destination %q exists and is not a folder", dstAbs)
			addStep("preflight", "refused", tPre, rerr.Error())
			runSetData(baseData())
			return rerr
		}
		dstExists = true
	} else if !errors.Is(derr, os.ErrNotExist) {
		perr := preRunError(fmt.Errorf("destination %q cannot be inspected: %w", dstAbs, derr))
		addStep("preflight", "failed", tPre, perr.Error())
		runSetData(baseData())
		return perr
	}

	overlap, oerr := pathsOverlap(srcAbs, dstAbs)
	if oerr != nil {
		addStep("preflight", "failed", tPre, oerr.Error())
		runSetData(baseData())
		return oerr
	}
	if overlap {
		ovErr := overlapError("mirror", srcAbs, dstAbs)
		addStep("preflight", "refused", tPre, ovErr.Error())
		runSetData(baseData())
		return ovErr
	}
	addStep("preflight", "done", tPre, fmt.Sprintf("%s -> %s", srcAbs, dstAbs))

	ctx := context.Background()
	if globalInterruptHandler != nil {
		ctx = globalInterruptHandler.Context()
	}
	ctx = guardBudgetContext(ctx)

	runStep("scan", "Scanning source and destination trees")
	tScan := time.Now()
	srcScan := scanMirrorTree(srcAbs, false)
	var dstScan mirrorTreeScan
	if dstExists {
		dstScan = scanMirrorTree(dstAbs, true)
	} else {
		dstScan = mirrorTreeScan{
			files:   make(map[string]mirrorFileEntry),
			dirs:    make(map[string]mirrorDirEntry),
			reparse: make(map[string]string),
		}
	}

	var causes causeKeeper
	for _, se := range srcScan.scanErrs {
		causes.keep(se)
	}
	for _, de := range dstScan.scanErrs {
		causes.keep(de)
	}

	if len(srcScan.scanErrs) > 0 || len(srcScan.collisions) > 0 {
		msg := "source scan reported unreadable entries; mirror aborted with zero destination changes"
		if len(srcScan.collisions) > 0 {
			msg = fmt.Sprintf("source scan detected %s; mirror aborted with zero destination changes", srcScan.collisions[0])
		}
		addStep("scan", "failed", tScan, msg)
		failedCnt := int64(len(srcScan.scanErrs) + len(srcScan.collisions))
		skippedCnt := int64(len(srcScan.reparse) + len(srcScan.skippedPartials))
		runNumber("copiedFiles", int64(0))
		runNumber("updatedFiles", int64(0))
		runNumber("unchangedFiles", int64(0))
		runNumber("prunedFiles", int64(0))
		runNumber("prunedDirs", int64(0))
		runNumber("verifiedFiles", int64(0))
		runNumber("failedFiles", failedCnt)
		runNumber("skippedFiles", skippedCnt)
		runNumber("bytesCopied", int64(0))
		runNumber("freedBytes", int64(0))
		runNumber("bytesFreed", int64(0))
		d := baseData()
		d["source"] = srcAbs
		d["destination"] = dstAbs
		d["pruneSkipped"] = true
		d["pruneSkippedReason"] = "source scan failed"
		runSetData(d)
		if c := causes.get(); c != nil {
			return c
		}
		return exitClassf(10, "%s", msg)
	}

	var (
		copyPlans             []mirrorCopyPlan
		missingSrcDirs        []string
		pruneFiles            []mirrorPruneFile
		pruneDirs             []string
		plannedCopied         int64
		plannedUpdated        int64
		unchangedFiles        int64
		plannedPruned         int64
		plannedCopyBytes      int64
		plannedPrunedBytes    int64
		plannedDisplacedBytes int64
		conflictFiles         int64
		compareFailed         int64
	)
	rbByVol := make(map[string]int64)
	protectedDstKeys := make(map[string]bool)
	for k := range dstScan.reparse {
		protectedDstKeys[k] = true
	}

	for _, dk := range srcScan.dirOrder {
		sd := srcScan.dirs[dk]
		if _, isFile := dstScan.files[dk]; isFile {
			conflictFiles++
			protectedDstKeys[dk] = true
			runConflictItem("conflict", dstScan.files[dk].Abs, "", "keep", "destination path exists as a file where source has a folder")
			continue
		}
		if rp, isRep := dstScan.reparse[dk]; isRep {
			conflictFiles++
			protectedDstKeys[dk] = true
			runConflictItem("conflict", rp, "", "keep", "destination path is a reparse point or special entry")
			continue
		}
		if _, exists := dstScan.dirs[dk]; !exists {
			missingSrcDirs = append(missingSrcDirs, fsx.Under(dstAbs, filepath.FromSlash(sd.Rel)))
		}
	}

	for _, fk := range srcScan.fileOrder {
		sf := srcScan.files[fk]
		dstPath := fsx.Under(dstAbs, filepath.FromSlash(sf.Rel))
		if dd, isDir := dstScan.dirs[fk]; isDir {
			conflictFiles++
			protectedDstKeys[fk] = true
			runConflictItem("conflict", dd.Abs, "", "keep", "destination path exists as a folder where source has a file")
			continue
		}
		if rp, isRep := dstScan.reparse[fk]; isRep {
			conflictFiles++
			protectedDstKeys[fk] = true
			runConflictItem("conflict", rp, "", "keep", "destination path exists and is not a regular file")
			continue
		}
		df, exists := dstScan.files[fk]
		if !exists {
			plannedCopied++
			plannedCopyBytes += sf.Size
			copyPlans = append(copyPlans, mirrorCopyPlan{
				srcRel:     sf.Rel,
				srcAbs:     sf.Abs,
				dstAbs:     dstPath,
				srcSize:    sf.Size,
				srcModTime: sf.ModTime,
				srcMode:    sf.Mode,
			})
			continue
		}
		eq, cerr := mirrorFilesEqual(ctx, sf, df, o.byHash)
		if cerr != nil {
			compareFailed++
			causes.keep(cerr)
			runItem("failed", sf.Abs, cerr.Error())
			continue
		}
		if eq {
			unchangedFiles++
			continue
		}
		plannedUpdated++
		plannedCopyBytes += sf.Size
		plannedDisplacedBytes += df.Size
		rbByVol[df.VolumeRoot] += df.Size
		copyPlans = append(copyPlans, mirrorCopyPlan{
			srcRel:     sf.Rel,
			srcAbs:     sf.Abs,
			dstAbs:     dstPath,
			oldDstAbs:  df.Abs,
			srcSize:    sf.Size,
			srcModTime: sf.ModTime,
			srcMode:    sf.Mode,
			update:     true,
			dstSize:    df.Size,
			dstModTime: df.ModTime,
			dstMode:    df.Mode,
			dstVolRoot: df.VolumeRoot,
		})
	}

	if o.prune {
		for _, fk := range dstScan.fileOrder {
			if _, inSrcFile := srcScan.files[fk]; inSrcFile {
				continue
			}
			if _, inSrcDir := srcScan.dirs[fk]; inSrcDir {
				continue
			}
			df := dstScan.files[fk]
			plannedPruned++
			plannedPrunedBytes += df.Size
			rbByVol[df.VolumeRoot] += df.Size
			pruneFiles = append(pruneFiles, mirrorPruneFile{
				Key:        df.Key,
				Rel:        df.Rel,
				Abs:        df.Abs,
				Size:       df.Size,
				ModTime:    df.ModTime,
				Mode:       df.Mode,
				VolumeRoot: df.VolumeRoot,
			})
		}
		if !o.keepEmptyDirs {
			for _, dk := range dstScan.dirOrder {
				if _, inSrcDir := srcScan.dirs[dk]; inSrcDir {
					continue
				}
				if _, inSrcFile := srcScan.files[dk]; inSrcFile {
					continue
				}
				if mirrorHasProtectedDescendant(dk, protectedDstKeys) {
					continue
				}
				pruneDirs = append(pruneDirs, dstScan.dirs[dk].Abs)
			}
			sort.Slice(pruneDirs, func(i, j int) bool {
				if len(pruneDirs[i]) != len(pruneDirs[j]) {
					return len(pruneDirs[i]) > len(pruneDirs[j])
				}
				return pruneDirs[i] > pruneDirs[j]
			})
		}
	}

	dstPopulated := len(dstScan.files) > 0 || len(dstScan.dirs) > 0
	emptySourceBlocked := o.prune && len(srcScan.files) == 0 && dstPopulated && !o.allowEmptySource
	if emptySourceBlocked && !isDryRun() {
		refErr := &jsonRefusalError{
			code:        10,
			reason:      reasonEmptySourceRefused,
			allowOption: "--allow-empty-source",
			err: fmt.Errorf("mirror refused: source folder %q has 0 files while destination %q holds %d file(s) and %d subfolder(s); pass --allow-empty-source to confirm mirroring an empty source",
				srcAbs, dstAbs, len(dstScan.files), len(dstScan.dirs)),
		}
		addStep("scan", "refused", tScan, refErr.Error())
		runNumber("plannedCopiedFiles", plannedCopied)
		runNumber("plannedUpdatedFiles", plannedUpdated)
		runNumber("plannedUnchangedFiles", unchangedFiles)
		runNumber("plannedPrunedFiles", plannedPruned)
		runNumber("plannedPrunedDirs", int64(len(pruneDirs)))
		runNumber("plannedPrunedBytes", plannedPrunedBytes)
		runNumber("copiedFiles", int64(0))
		runNumber("updatedFiles", int64(0))
		runNumber("unchangedFiles", int64(0))
		runNumber("prunedFiles", int64(0))
		runNumber("prunedDirs", int64(0))
		runNumber("bytesCopied", int64(0))
		runNumber("freedBytes", int64(0))
		runNumber("bytesFreed", int64(0))
		d := baseData()
		d["source"] = srcAbs
		d["destination"] = dstAbs
		d["emptySourceBlocked"] = true
		d["pruneSkipped"] = true
		d["pruneSkippedReason"] = "empty source refused"
		runSetData(d)
		return refErr
	}

	totalPlannedActions := plannedCopied + plannedUpdated + plannedPruned
	totalPlannedBytes := plannedCopyBytes + plannedPrunedBytes
	if gerr := refuseGuardrailPreflight("mirror", totalPlannedActions, totalPlannedBytes, activeGuardrails().scope()); gerr != nil {
		addStep("scan", "refused", tScan, gerr.Error())
		runSetData(baseData())
		return gerr
	}

	canUndo := !o.permanent
	recycleReason := ""
	if canUndo && len(rbByVol) > 0 {
		ok, reason, perr := checkRecyclePreflight(rbByVol)
		if perr != nil {
			addStep("scan", "failed", tScan, perr.Error())
			runSetData(baseData())
			return perr
		}
		if !ok {
			canUndo = false
			recycleReason = reason
			if !isDryRun() {
				refErr := undoPreflightRefusal(reason, "pass --permanent to mirror without keeping overwritten or pruned files in the Recycle Bin")
				addStep("scan", "refused", tScan, refErr.Error())
				runSetData(baseData())
				return refErr
			}
		}
	}
	addStep("scan", "done", tScan, fmt.Sprintf("copy %d, update %d, unchanged %d, prune %d", plannedCopied, plannedUpdated, unchangedFiles, plannedPruned))

	skippedCnt := int64(len(srcScan.reparse) + len(srcScan.skippedPartials))
	if line := mirrorSkippedLine(len(srcScan.reparse), len(srcScan.skippedPartials)); line != "" {
		fmt.Println(line)
	}
	needsConfirm := plannedUpdated > 0 || plannedPruned > 0 || len(pruneDirs) > 0

	if isDryRun() {
		dryStorage := "in-place"
		if plannedUpdated > 0 || plannedPruned > 0 {
			dryStorage = "recycle-bin"
		}
		if !canUndo {
			dryStorage = "none"
		}
		runNumber("plannedCopiedFiles", plannedCopied)
		runNumber("plannedUpdatedFiles", plannedUpdated)
		runNumber("plannedUnchangedFiles", unchangedFiles)
		runNumber("plannedPrunedFiles", plannedPruned)
		runNumber("plannedPrunedDirs", int64(len(pruneDirs)))
		runNumber("plannedCopyBytes", plannedCopyBytes)
		runNumber("plannedPrunedBytes", plannedPrunedBytes)
		runNumber("plannedFreeBytes", plannedPrunedBytes+plannedDisplacedBytes)
		runNumber("copiedFiles", int64(0))
		runNumber("updatedFiles", int64(0))
		runNumber("unchangedFiles", unchangedFiles)
		runNumber("prunedFiles", int64(0))
		runNumber("prunedDirs", int64(0))
		runNumber("verifiedFiles", int64(0))
		runNumber("conflictFiles", conflictFiles)
		runNumber("skippedFiles", skippedCnt)
		runNumber("failedFiles", compareFailed+int64(len(dstScan.scanErrs)))
		runNumber("bytesCopied", int64(0))
		runNumber("freedBytes", int64(0))
		runNumber("bytesFreed", int64(0))
		d := baseData()
		d["dryRun"] = true
		d["source"] = srcAbs
		d["destination"] = dstAbs
		d["emptySourceBlocked"] = emptySourceBlocked
		d["undoFeasible"] = canUndo
		d["undoStorage"] = dryStorage
		d["requiresConfirmation"] = needsConfirm && !o.yes
		if recycleReason != "" {
			d["undoReason"] = recycleReason
		}
		runSetData(d)
		if emptySourceBlocked {
			runNext(outcomeNext{
				AllowOption: "--allow-empty-source",
				Hint:        "Source folder has 0 files while destination is populated; pass --allow-empty-source to mirror an empty source.",
			})
		} else if !canUndo && !o.permanent && len(rbByVol) > 0 {
			runNext(outcomeNext{
				AllowOption: "--permanent",
				Hint:        recycleReason + "; pass --permanent to mirror without Recycle Bin undo.",
			})
		}
		fmt.Printf("Dry run (mirror): would copy %d, update %d, keep %d unchanged, prune %d file(s) (%d dir(s)) -> %s (verify=%v, delete=%s); nothing written.\n",
			plannedCopied, plannedUpdated, unchangedFiles, plannedPruned, len(pruneDirs), dstAbs, verifyEnabled, deleteMode)
		return nil
	}

	if len(copyPlans) == 0 && len(missingSrcDirs) == 0 && len(pruneFiles) == 0 && len(pruneDirs) == 0 && conflictFiles == 0 && compareFailed == 0 && len(dstScan.scanErrs) == 0 && len(dstScan.collisions) == 0 {
		if !dstExists {
			if err := os.MkdirAll(dstAbs, 0o755); err != nil {
				return err
			}
			fsx.SetFolderLook(dstAbs, fsx.FolderLook(srcAbs))
		}
		runNumber("copiedFiles", int64(0))
		runNumber("updatedFiles", int64(0))
		runNumber("unchangedFiles", unchangedFiles)
		runNumber("prunedFiles", int64(0))
		runNumber("prunedDirs", int64(0))
		runNumber("verifiedFiles", int64(0))
		runNumber("conflictFiles", int64(0))
		runNumber("skippedFiles", skippedCnt)
		runNumber("failedFiles", int64(0))
		runNumber("bytesCopied", int64(0))
		runNumber("freedBytes", int64(0))
		runNumber("bytesFreed", int64(0))
		runArtifact("destination", dstAbs)
		hl.SetResult("destination", dstAbs)
		d := baseData()
		d["source"] = srcAbs
		d["destination"] = dstAbs
		d["copiedFiles"] = int64(0)
		d["updatedFiles"] = int64(0)
		d["unchangedFiles"] = unchangedFiles
		d["prunedFiles"] = int64(0)
		d["prunedDirs"] = int64(0)
		d["verifiedFiles"] = int64(0)
		d["conflictFiles"] = int64(0)
		d["skippedFiles"] = skippedCnt
		d["failedFiles"] = int64(0)
		d["bytesCopied"] = int64(0)
		d["freedBytes"] = int64(0)
		d["bytesFreed"] = int64(0)
		d["undoable"] = false
		d["storage"] = "none"
		runSetData(d)
		fmt.Printf("OK -> %s (already in sync, %s unchanged)\n", dstAbs, formatCount(unchangedFiles))
		return nil
	}

	if needsConfirm {
		summary := fmt.Sprintf("Mirror: copy %d, update %d (%s), prune %d stale file(s) (%s) %s -> %s",
			plannedCopied, plannedUpdated, formatBytesInt64(plannedCopyBytes),
			plannedPruned, formatBytesInt64(plannedPrunedBytes), srcAbs, dstAbs)
		if !o.permanent {
			summary += " -> Windows Recycle Bin (undoable)"
		} else {
			summary += " -> PERMANENT OVERWRITE/PRUNE (cannot be undone)"
		}
		if err := confirmUndoableOp("mirroring and replacing/pruning destination files", summary, o.yes); err != nil {
			return err
		}
	}

	undoStorage := "in-place"
	if plannedUpdated > 0 || plannedPruned > 0 {
		undoStorage = "recycle-bin"
	}
	if o.permanent {
		undoStorage = "none"
	}
	undoSess := newMirrorUndoSession(
		fmt.Sprintf("%s -> %s", srcAbs, dstAbs),
		o.permanent,
		undoStorage,
		totalPlannedActions,
		totalPlannedBytes,
	)
	undoSess.srcRoot, undoSess.dstRoot = srcAbs, dstAbs

	cfg := resolveOffloadTransferConfig(o.strategy, srcAbs, dstAbs)
	var damagedHandler *DamagedDiskHandler
	if cfg.UseDamagedHandler {
		dh, derr := NewDamagedDiskHandlerQuiet()
		if derr == nil {
			damagedHandler = dh
			defer damagedHandler.Close()
		}
	}

	var (
		copiedFiles        int64
		updatedFiles       int64
		verifiedFiles      int64
		prunedFiles        int64
		prunedDirs         int64
		failedFiles        int64 = compareFailed + int64(len(dstScan.scanErrs)+len(dstScan.collisions))
		bytesCopied        int64
		freedBytes         int64
		displacedBytes     int64
		verifyMismatchErr  error
		transferHadFailure bool
		pruneSkipped       bool
		pruneSkippedReason string
	)
	stopped := guardBudgetStop()()

	runStep("transfer", "Copying new and updated files to destination")
	tXfer := time.Now()
	// The `progress` event over the copy plan (FILEDO-0412): files and bytes
	// of the waves finished so far.
	var jpTotalBytes, jpBytes int64
	for _, pl := range copyPlans {
		jpTotalBytes += pl.srcSize
	}
	jp := startJobProgress("mirror", int64(len(copyPlans)), jpTotalBytes)

	if !stopped {
		if err := undoSess.ensureDir(dstAbs); err != nil {
			failedFiles++
			transferHadFailure = true
			causes.keep(err)
			runItem("failed", dstAbs, err.Error())
		}
		if !transferHadFailure {
			for _, d := range missingSrcDirs {
				if guardBudgetStop()() {
					stopped = true
					break
				}
				if err := undoSess.ensureDir(d); err != nil {
					failedFiles++
					transferHadFailure = true
					causes.keep(err)
					runItem("failed", d, err.Error())
					break
				}
			}
		}
	}

	type stagedMirror struct {
		partial *fsx.PartialFile
		shaHex  string
		err     error
	}

	if !stopped && !transferHadFailure && len(copyPlans) > 0 {
		stageWorkers := cfg.Workers
		if stageWorkers < 1 {
			stageWorkers = 1
		}
		for waveStart := 0; waveStart < len(copyPlans); {
			if guardBudgetStop()() {
				stopped = true
				break
			}
			waveEnd := waveStart + stageWorkers
			if waveEnd > len(copyPlans) {
				waveEnd = len(copyPlans)
			}
			wave := copyPlans[waveStart:waveEnd]

			for _, pl := range wave {
				if err := undoSess.ensureDir(filepath.Dir(pl.dstAbs)); err != nil {
					failedFiles++
					transferHadFailure = true
					causes.keep(err)
					runItem("failed", pl.dstAbs, err.Error())
					break
				}
			}
			if transferHadFailure {
				break
			}

			stagedWave := make([]stagedMirror, len(wave))
			if stageWorkers > 1 && len(wave) > 1 {
				parallelForEach(stageWorkers, wave, guardBudgetStop(), func(wi int, _ mirrorCopyPlan) {
					p, hx, err := mirrorStageFile(ctx, &wave[wi], cfg.BufferSize, verifyEnabled, damagedHandler)
					stagedWave[wi] = stagedMirror{partial: p, shaHex: hx, err: err}
				})
			} else {
				p, hx, err := mirrorStageFile(ctx, &wave[0], cfg.BufferSize, verifyEnabled, damagedHandler)
				stagedWave[0] = stagedMirror{partial: p, shaHex: hx, err: err}
			}

			abortRemaining := func(from int) {
				for ri := from; ri < len(wave); ri++ {
					if stagedWave[ri].partial != nil {
						stagedWave[ri].partial.Abort()
					}
				}
			}

			for wi, pl := range wave {
				if guardBudgetStop()() {
					abortRemaining(wi)
					stopped = true
					break
				}
				partial, shaHex, sterr := stagedWave[wi].partial, stagedWave[wi].shaHex, stagedWave[wi].err
				if sterr != nil {
					abortRemaining(wi + 1)
					if isStopError(sterr) {
						stopped = true
						break
					}
					failedFiles++
					transferHadFailure = true
					if isVerifyMismatch(sterr) && verifyMismatchErr == nil {
						verifyMismatchErr = sterr
					}
					causes.keep(sterr)
					runItem("failed", pl.dstAbs, sterr.Error())
					break
				}
				if partial == nil {
					abortRemaining(wi + 1)
					stopped = true
					break
				}

				if pl.update {
					var seq int
					var j *undoJournalWriter
					if !o.permanent {
						undoSess.mu.Lock()
						var jerr error
						j, jerr = undoSess.ensureJournalLocked()
						if jerr == nil {
							seq = undoSess.nextSeqLocked()
						}
						undoSess.mu.Unlock()
						if jerr != nil {
							partial.Abort()
							abortRemaining(wi + 1)
							failedFiles++
							transferHadFailure = true
							causes.keep(jerr)
							runItem("failed", pl.dstAbs, jerr.Error())
							break
						}
						if werr := j.recordEntry(undoJournalLine{
							Seq:        seq,
							Op:         undoOpReplace,
							Phase:      undoPhaseIntent,
							Src:        pl.srcAbs,
							Dst:        pl.dstAbs,
							Size:       pl.dstSize,
							Mtime:      formatUndoTime(pl.dstModTime),
							Mode:       pl.dstMode,
							FileCount:  1,
							VolumeRoot: pl.dstVolRoot,
						}); werr != nil {
							partial.Abort()
							abortRemaining(wi + 1)
							failedFiles++
							transferHadFailure = true
							causes.keep(werr)
							runItem("failed", pl.dstAbs, werr.Error())
							break
						}
						rec, rerr := recycleWithLockRetry(ctx, pl.oldDstAbs)
						if rerr != nil {
							partial.Abort()
							_ = j.recordEntry(undoJournalLine{Seq: seq, Op: undoOpReplace, Phase: undoPhaseAborted})
							abortRemaining(wi + 1)
							failedFiles++
							transferHadFailure = true
							causes.keep(rerr)
							runItem("failed", pl.oldDstAbs, rerr.Error())
							break
						}
						_ = j.recordEntry(undoJournalLine{
							Seq:         seq,
							Op:          undoOpReplace,
							Phase:       undoPhaseRecycled,
							VolumeRoot:  rec.VolumeRoot,
							RecycleInfo: rec.InfoPath,
							RecycleData: rec.DataPath,
						})
						displacedBytes += pl.dstSize
					} else {
						rerr := fsx.BeforeDisplaced(pl.oldDstAbs)
						if rerr == nil {
							clearReadOnlyIfNeeded(pl.oldDstAbs)
							rerr = removeWithLockRetry(ctx, pl.oldDstAbs)
						}
						if rerr != nil {
							partial.Abort()
							abortRemaining(wi + 1)
							failedFiles++
							transferHadFailure = true
							causes.keep(rerr)
							runItem("failed", pl.oldDstAbs, rerr.Error())
							break
						}
					}

					if cerr := commitPartialWithLockRetry(ctx, partial, pl.dstAbs, pl.srcModTime, false, nil); cerr != nil {
						abortRemaining(wi + 1)
						failedFiles++
						transferHadFailure = true
						causes.keep(cerr)
						runItem("failed", pl.dstAbs, cerr.Error())
						break
					}
					if pl.srcMode&0o200 == 0 {
						_ = os.Chmod(pl.dstAbs, os.FileMode(pl.srcMode))
					}
					if j != nil {
						_ = j.recordEntry(undoJournalLine{
							Seq:       seq,
							Op:        undoOpReplace,
							Phase:     undoPhaseDone,
							NewSize:   pl.srcSize,
							NewMtime:  formatUndoTime(pl.srcModTime),
							NewSha256: shaHex,
						})
					}
					updatedFiles++
					bytesCopied += pl.srcSize
					if verifyEnabled {
						verifiedFiles++
					}
					recordReceiptFile("replaced", pl.srcAbs, pl.dstAbs, pl.srcSize, shaHex, verifyEnabled)
				} else {
					var seq int
					var j *undoJournalWriter
					if !o.permanent {
						undoSess.mu.Lock()
						var jerr error
						j, jerr = undoSess.ensureJournalLocked()
						if jerr == nil {
							seq = undoSess.nextSeqLocked()
						}
						undoSess.mu.Unlock()
						if jerr != nil {
							partial.Abort()
							abortRemaining(wi + 1)
							failedFiles++
							transferHadFailure = true
							causes.keep(jerr)
							runItem("failed", pl.dstAbs, jerr.Error())
							break
						}
						if werr := j.recordEntry(undoJournalLine{
							Seq:       seq,
							Op:        undoOpCreate,
							Phase:     undoPhaseIntent,
							Src:       pl.srcAbs,
							Dst:       pl.dstAbs,
							Size:      pl.srcSize,
							FileCount: 1,
						}); werr != nil {
							partial.Abort()
							abortRemaining(wi + 1)
							failedFiles++
							transferHadFailure = true
							causes.keep(werr)
							runItem("failed", pl.dstAbs, werr.Error())
							break
						}
					}
					if cerr := commitPartialWithLockRetry(ctx, partial, pl.dstAbs, pl.srcModTime, false, nil); cerr != nil {
						if j != nil {
							_ = j.recordEntry(undoJournalLine{Seq: seq, Op: undoOpCreate, Phase: undoPhaseAborted})
						}
						abortRemaining(wi + 1)
						failedFiles++
						transferHadFailure = true
						causes.keep(cerr)
						runItem("failed", pl.dstAbs, cerr.Error())
						break
					}
					if pl.srcMode&0o200 == 0 {
						_ = os.Chmod(pl.dstAbs, os.FileMode(pl.srcMode))
					}
					if j != nil {
						_ = j.recordEntry(undoJournalLine{
							Seq:       seq,
							Op:        undoOpCreate,
							Phase:     undoPhaseDone,
							NewSize:   pl.srcSize,
							NewMtime:  formatUndoTime(pl.srcModTime),
							NewSha256: shaHex,
						})
					}
					copiedFiles++
					bytesCopied += pl.srcSize
					if verifyEnabled {
						verifiedFiles++
					}
					recordReceiptFile("copied", pl.srcAbs, pl.dstAbs, pl.srcSize, shaHex, verifyEnabled)
				}
			}
			if stopped || transferHadFailure {
				break
			}
			for _, pl := range wave {
				jpBytes += pl.srcSize
			}
			jp.Step(int64(waveEnd), jpBytes)
			waveStart = waveEnd
		}
	}
	jp.Done()
	addStep("transfer", "done", tXfer, fmt.Sprintf("copied %d, updated %d, unchanged %d", copiedFiles, updatedFiles, unchangedFiles))

	runStep("prune", "Checking transfer verdict before pruning extra destination entries")
	tPrune := time.Now()
	pruneEligible := o.prune &&
		!stopped &&
		!emptySourceBlocked &&
		len(srcScan.scanErrs) == 0 &&
		len(dstScan.scanErrs) == 0 &&
		len(srcScan.collisions) == 0 &&
		len(dstScan.collisions) == 0 &&
		conflictFiles == 0 &&
		failedFiles == 0 &&
		verifyMismatchErr == nil &&
		!transferHadFailure

	if !o.prune {
		pruneSkipped = true
		pruneSkippedReason = "pruning disabled (--no-prune)"
		addStep("prune", "skipped", tPrune, pruneSkippedReason)
	} else if !pruneEligible {
		pruneSkipped = true
		pruneSkippedReason = "pruning skipped because copy, verification, or scan did not complete cleanly"
		addStep("prune", "skipped", tPrune, pruneSkippedReason)
	} else {
		if mirrorBeforePrune != nil && len(pruneFiles) > 0 {
			mirrorBeforePrune(pruneFiles)
		}
		var pruneFailed int64
		if !o.permanent {
			for start := 0; start < len(pruneFiles); start += recycleBatchWaveSize {
				if guardBudgetStop()() {
					stopped = true
					break
				}
				end := start + recycleBatchWaveSize
				if end > len(pruneFiles) {
					end = len(pruneFiles)
				}
				var ready []mirrorPruneFile
				var statFailed bool
				for _, pf := range pruneFiles[start:end] {
					fi, serr := os.Lstat(pf.Abs)
					if errors.Is(serr, os.ErrNotExist) {
						continue
					}
					if serr != nil {
						failedFiles++
						pruneFailed++
						causes.keep(serr)
						runItem("failed", pf.Abs, serr.Error())
						statFailed = true
						break
					}
					if fi.IsDir() || isInspectReparseLink(pf.Abs, fi) || !fi.Mode().IsRegular() {
						runItem("skipped", pf.Abs, "destination entry changed before pruning; kept untouched")
						continue
					}
					ready = append(ready, pf)
				}
				if len(ready) > 0 {
					undoSess.mu.Lock()
					j, jerr := undoSess.ensureJournalLocked()
					seqs := make([]int, len(ready))
					if jerr == nil {
						for ri := range ready {
							seqs[ri] = undoSess.nextSeqLocked()
						}
					}
					undoSess.mu.Unlock()
					if jerr != nil {
						failedFiles++
						pruneFailed++
						causes.keep(jerr)
						runItem("failed", ready[0].Abs, jerr.Error())
						break
					}

					intents := make([]undoJournalLine, len(ready))
					paths := make([]string, len(ready))
					for ri, pf := range ready {
						intents[ri] = undoJournalLine{
							Seq:        seqs[ri],
							Op:         undoOpDelete,
							Phase:      undoPhaseIntent,
							Src:        pf.Abs,
							IsDir:      false,
							Size:       pf.Size,
							Mtime:      formatUndoTime(pf.ModTime),
							Mode:       pf.Mode,
							FileCount:  1,
							VolumeRoot: pf.VolumeRoot,
						}
						paths[ri] = pf.Abs
					}
					if werr := j.recordEntries(intents); werr != nil {
						failedFiles++
						pruneFailed++
						causes.keep(werr)
						runItem("failed", ready[0].Abs, werr.Error())
						break
					}

					recs, rerrs := recyclePathsWithLockRetry(ctx, paths)
					completions := make([]undoJournalLine, 0, len(ready))
					var waveErr bool
					for ri, pf := range ready {
						if rerrs[ri] != nil {
							completions = append(completions, undoJournalLine{Seq: seqs[ri], Op: undoOpDelete, Phase: undoPhaseAborted})
							failedFiles++
							pruneFailed++
							causes.keep(rerrs[ri])
							runItem("failed", pf.Abs, rerrs[ri].Error())
							waveErr = true
							continue
						}
						completions = append(completions, undoJournalLine{
							Seq:         seqs[ri],
							Op:          undoOpDelete,
							Phase:       undoPhaseDone,
							VolumeRoot:  recs[ri].VolumeRoot,
							RecycleInfo: recs[ri].InfoPath,
							RecycleData: recs[ri].DataPath,
						})
						displacedBytes += pf.Size
						prunedFiles++
						freedBytes += pf.Size
						recordReceiptDeleted("deleted", pf.Abs, pf.Size)
					}
					if werr := j.recordEntries(completions); werr != nil {
						failedFiles++
						pruneFailed++
						causes.keep(werr)
						runItem("failed", ready[0].Abs, werr.Error())
						break
					}
					if waveErr {
						break
					}
				}
				if statFailed {
					break
				}
			}
		} else {
			for _, pf := range pruneFiles {
				if guardBudgetStop()() {
					stopped = true
					break
				}
				fi, serr := os.Lstat(pf.Abs)
				if errors.Is(serr, os.ErrNotExist) {
					continue
				}
				if serr != nil {
					failedFiles++
					pruneFailed++
					causes.keep(serr)
					runItem("failed", pf.Abs, serr.Error())
					break
				}
				if fi.IsDir() || isInspectReparseLink(pf.Abs, fi) || !fi.Mode().IsRegular() {
					runItem("skipped", pf.Abs, "destination entry changed before pruning; kept untouched")
					continue
				}
				if rerr := clearReadOnlyAndRemove(pf.Abs); rerr != nil {
					failedFiles++
					pruneFailed++
					causes.keep(rerr)
					runItem("failed", pf.Abs, rerr.Error())
					break
				}
				prunedFiles++
				freedBytes += pf.Size
				recordReceiptDeleted("deleted", pf.Abs, pf.Size)
			}
		}
		if !o.keepEmptyDirs && !stopped && pruneFailed == 0 {
			var removedDirs []removedFolder
			for _, d := range pruneDirs {
				if strings.EqualFold(filepath.Clean(d), filepath.Clean(dstAbs)) {
					continue
				}
				di, derr := os.Lstat(d)
				if derr != nil || !di.IsDir() || isInspectReparseLink(d, di) {
					continue
				}
				look := fsx.FolderLook(d)
				if rerr := fsx.Remove(d); rerr == nil {
					prunedDirs++
					removedDirs = append(removedDirs, removedFolder{path: d, look: look})
				}
			}
			if werr := undoSess.recordRemovedFolders(removedDirs); werr != nil {
				failedFiles++
				pruneFailed++
				causes.keep(werr)
				runItem("failed", dstAbs, "the removed empty folders are not in the undo journal: "+werr.Error())
			}
		}
		pruneStatus := "done"
		if stopped {
			pruneStatus = "stopped"
		} else if pruneFailed > 0 {
			pruneStatus = "failed"
		}
		addStep("prune", pruneStatus, tPrune, fmt.Sprintf("pruned %d file(s), %d empty dir(s)", prunedFiles, prunedDirs))
	}

	var undoRunID int64
	if undoSess.journal != nil {
		jStatus := "completed"
		if stopped {
			jStatus = "stopped"
		} else if failedFiles > 0 || conflictFiles > 0 {
			if copiedFiles+updatedFiles+prunedFiles > 0 {
				jStatus = "partial"
			} else {
				jStatus = "failed"
			}
		}
		_ = undoSess.journal.closeFinish(jStatus, copiedFiles+updatedFiles+prunedFiles, bytesCopied+freedBytes, displacedBytes)
		undoRunID = undoSess.journal.runID
	}

	undoAvailable := !o.permanent && undoRunID > 0
	finalStorage := "none"
	if undoAvailable {
		finalStorage = undoStorage
		runNumber("runId", undoRunID)
		runUndo(true, undoStorage, undoRunID)
	} else if o.permanent && (copiedFiles+updatedFiles+prunedFiles > 0) {
		runUndo(false, "none", 0)
	}

	runNumber("copiedFiles", copiedFiles)
	runNumber("updatedFiles", updatedFiles)
	runNumber("unchangedFiles", unchangedFiles)
	runNumber("prunedFiles", prunedFiles)
	runNumber("prunedDirs", prunedDirs)
	runNumber("verifiedFiles", verifiedFiles)
	runNumber("conflictFiles", conflictFiles)
	runNumber("skippedFiles", skippedCnt)
	runNumber("failedFiles", failedFiles)
	runNumber("bytesCopied", bytesCopied)
	runNumber("freedBytes", freedBytes)
	runNumber("bytesFreed", freedBytes)
	runNumber("displacedBytes", displacedBytes)

	runArtifact("destination", dstAbs)
	hl.SetResult("destination", dstAbs)

	d := baseData()
	d["source"] = srcAbs
	d["destination"] = dstAbs
	d["copiedFiles"] = copiedFiles
	d["updatedFiles"] = updatedFiles
	d["unchangedFiles"] = unchangedFiles
	d["prunedFiles"] = prunedFiles
	d["prunedDirs"] = prunedDirs
	d["verifiedFiles"] = verifiedFiles
	d["conflictFiles"] = conflictFiles
	d["skippedFiles"] = skippedCnt
	d["failedFiles"] = failedFiles
	d["bytesCopied"] = bytesCopied
	d["freedBytes"] = freedBytes
	d["bytesFreed"] = freedBytes
	d["displacedBytes"] = displacedBytes
	d["undoable"] = undoAvailable
	d["storage"] = finalStorage
	if pruneSkipped {
		d["pruneSkipped"] = true
		d["pruneSkippedReason"] = pruneSkippedReason
	}
	if undoRunID > 0 {
		d["runId"] = undoRunID
	}
	runSetData(d)

	cleanSuccess := !stopped &&
		verifyMismatchErr == nil &&
		conflictFiles == 0 &&
		failedFiles == 0 &&
		!transferHadFailure

	if cleanSuccess {
		if undoAvailable {
			fmt.Printf("OK -> %s (copied %s, updated %s, unchanged %s, pruned %s, freed %s, undo run %d)\n",
				dstAbs, formatCount(copiedFiles), formatCount(updatedFiles), formatCount(unchangedFiles),
				formatCount(prunedFiles), formatBytesInt64(freedBytes), undoRunID)
		} else {
			fmt.Printf("OK -> %s (copied %s, updated %s, unchanged %s, pruned %s, freed %s)\n",
				dstAbs, formatCount(copiedFiles), formatCount(updatedFiles), formatCount(unchangedFiles),
				formatCount(prunedFiles), formatBytesInt64(freedBytes))
		}
		return nil
	}

	if stopped {
		if guardTimeBudgetExpired() && !runStopRequested() {
			return guardBudgetErr(fmt.Sprintf("mirror copied %d, updated %d, pruned %d", copiedFiles, updatedFiles, prunedFiles))
		}
		return backupStopped(fmt.Sprintf("mirror copied %d, updated %d, pruned %d", copiedFiles, updatedFiles, prunedFiles))
	}
	if verifyMismatchErr != nil {
		return verifyMismatchErr
	}
	if conflictFiles > 0 {
		return &jsonRefusalError{
			code:   10,
			reason: reasonConflict,
			err:    fmt.Errorf("mirror kept %d conflicting path(s) untouched and skipped pruning", conflictFiles),
		}
	}
	if c := causes.get(); c != nil {
		return c
	}
	return fmt.Errorf("mirror completed partially: copied %d, updated %d, pruned %d, failed %d",
		copiedFiles, updatedFiles, prunedFiles, failedFiles)
}

// mirrorSkippedLine says what of the source the mirror leaves out, so that an
// "OK" is not read as "everything is there". Empty when nothing is left out.
func mirrorSkippedLine(links, partials int) string {
	var parts []string
	if links > 0 {
		parts = append(parts, fmt.Sprintf("%s link(s) or special file(s) (links are not followed)", formatCount(int64(links))))
	}
	if partials > 0 {
		parts = append(parts, fmt.Sprintf("%s unfinished FileDO file(s)", formatCount(int64(partials))))
	}
	if len(parts) == 0 {
		return ""
	}
	return "Not mirrored: " + strings.Join(parts, ", ")
}
