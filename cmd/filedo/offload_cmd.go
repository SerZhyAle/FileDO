//go:build windows

package main

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"sort"
	"strings"
	"sync"
	"time"

	"filedo/fsx"
)

// Verified offload composite (FILEDO-0329):
//
//	filedo offload <source> [to] <destination>
//	       [--strategy <auto|balanced|fast|sync|max|safe|rescue>]
//	       [--reclaim|--per-file|--reclaim-per-file]
//	       [--yes|-y|y|--force|force|/y]
//	       [--permanent|--no-undo]
//	       [--keep-empty-dirs]
//	       [nohist|no_history] [-- <paths...>]
//
// Copies a single file or merges a folder tree into a new or already-populated
// destination, proves every copied or pre-existing destination file matches its
// source byte for byte by SHA-256 read-back verification, and prunes verified
// source files safely to the Windows Recycle Bin under one undo run number
// (or per-file with --reclaim). Existing `move` behaviour stays untouched.

const (
	offloadCheckpointSchema  = "filedo.offload"
	offloadCheckpointVersion = 1
)

type offloadOpts struct {
	src           string
	dst           string
	strategy      string
	reclaim       bool
	yes           bool
	permanent     bool
	keepEmptyDirs bool
}

type offloadStepStatus struct {
	Step      string `json:"step"`
	Status    string `json:"status"`
	ElapsedMs int64  `json:"elapsedMs"`
	Message   string `json:"message,omitempty"`
}

type offloadItem struct {
	Index      int
	Rel        string
	SrcAbs     string
	DstAbs     string
	Size       int64
	ModTime    time.Time
	Mode       uint32
	VolumeRoot string
	Snap       fdsecSourceSnapshot
}

type offloadItemOutcome struct {
	Outcome        string // "copied", "already-matching", "conflict", "skipped", "source-changed", "failed", "stopped"
	SHA256         string
	Reason         string
	ConflictPolicy string
	Resumed        bool
	VerifyDefect   bool
	Err            error
}

type offloadCheckpointEntry struct {
	Rel         string `json:"rel"`
	Size        int64  `json:"size"`
	ModUnixNano int64  `json:"modUnixNano"`
	VolSerial   uint32 `json:"volSerial,omitempty"`
	FileIndex   uint64 `json:"fileIndex,omitempty"`
	HasID       bool   `json:"hasId,omitempty"`
	SHA256      string `json:"sha256"`
	State       string `json:"state"`
}

type offloadCheckpoint struct {
	Schema    string                            `json:"schema"`
	Version   int                               `json:"version"`
	Source    string                            `json:"source"`
	Dest      string                            `json:"dest"`
	UpdatedAt time.Time                         `json:"updatedAt"`
	Entries   map[string]offloadCheckpointEntry `json:"entries"`
}

type offloadTransferConfig struct {
	StrategyName      string
	Workers           int
	BufferSize        int
	NoProgress        time.Duration
	UseDamagedHandler bool
}

// Test seams (nil in shipped code).
var (
	offloadBeforeVerify func(src, dst string)
	offloadBeforePrune  func(items []offloadItem)
	offloadCopyHook     func(ctx context.Context, src string, info os.FileInfo, dst string, opt fileCopyOptions) error
)

func normalizeOffloadStrategy(raw string) (string, error) {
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
		return "", exitClassf(10, "unknown offload strategy %q (supported: auto, balanced, fast, sync, max, safe, rescue)", raw)
	}
}

func parseOffloadArgs(args []string) (*offloadOpts, error) {
	o := &offloadOpts{strategy: "auto"}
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
			norm, serr := normalizeOffloadStrategy(val)
			if serr != nil {
				return nil, serr
			}
			o.strategy = norm
		case lt == "--reclaim" || lt == "-reclaim" || lt == "--per-file" || lt == "-per-file" || lt == "--reclaim-per-file" || lt == "-reclaim-per-file" || lt == "reclaim":
			if hasEq {
				b, berr := parseBoolFlagValue(key, inlineVal, hasEq)
				if berr != nil {
					return nil, berr
				}
				o.reclaim = b
			} else {
				o.reclaim = true
			}
		case lt == "--keep-empty-dirs" || lt == "-keep-empty-dirs":
			o.keepEmptyDirs = true
		case lt == "--permanent" || lt == "--no-undo":
			o.permanent = true
		case lt == "--yes" || lt == "-y" || lt == "y" || lt == "--force" || lt == "force" || lt == "/y":
			o.yes = true
		case lt == "nohist" || lt == "no_history":
			// Handled at outer command/history layer.
		case strings.HasPrefix(t, "-"):
			return nil, exitClassf(10, "unknown option %q for offload (pass -- before a path starting with '-')", t)
		default:
			positional = append(positional, t)
		}
	}

	if haveTo {
		if len(positional) != 1 {
			return nil, exitClassf(10, "offload requires one source and one destination: filedo offload <source> [to] <destination>")
		}
		o.src = positional[0]
	} else {
		if len(positional) != 2 {
			return nil, exitClassf(10, "offload requires source and destination paths: filedo offload <source> [to] <destination>")
		}
		o.src = positional[0]
		o.dst = positional[1]
	}
	if strings.TrimSpace(o.src) == "" || strings.TrimSpace(o.dst) == "" {
		return nil, exitClassf(10, "offload requires non-empty source and destination paths")
	}
	return o, nil
}

func handleOffloadCommand(args []string, hl *HistoryLogger) error {
	o, err := parseOffloadArgs(args)
	target := ""
	if o != nil {
		target = o.src
	}
	hl.SetCommand("offload", target, "offload")
	beginRun(runActs, "offload", target, append([]string{"offload"}, args...))
	if perr := refusePlanOutUnsupported("offload"); perr != nil {
		return perr
	}
	if isAtomicMode() {
		return refuseAtomicIrreversible("offload", "offload stages copies via partial files and keeps verified destination copies on partial source pruning")
	}
	restoreModes, rmErr := applyPendingRunModes("offload")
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
	return runOffload(o, hl)
}

func resolveOffloadTransferConfig(strategy, srcAbs, dstAbs string) offloadTransferConfig {
	cfg := offloadTransferConfig{
		StrategyName: strategy,
		Workers:      workersForPaths(WorkloadCPURead, srcAbs, dstAbs),
		BufferSize:   scaledBufferSize(4<<20, 16<<20, 256<<10),
	}
	switch strategy {
	case "fast":
		fc := NewFastCopyConfig()
		cfg.Workers = fc.MaxConcurrentFiles
		cfg.BufferSize = fc.MinBufferSize
	case "balanced":
		bc := NewBalancedCopyConfig()
		cfg.Workers = bc.MaxConcurrentFiles
		cfg.BufferSize = bc.MinBufferSize
	case "sync":
		sc := NewSyncCopyConfig()
		cfg.Workers = sc.MaxConcurrentFiles
		cfg.BufferSize = sc.MinBufferSize
	case "max":
		mc := NewMaxPerformanceConfig()
		cfg.Workers = mc.MaxConcurrentFiles
		cfg.BufferSize = mc.MinBufferSize
	case "safe":
		sfc := NewSafeConfig()
		cfg.Workers = sfc.MaxConcurrentFiles
		cfg.BufferSize = sfc.MinBufferSize
		cfg.NoProgress = NewDamagedDiskConfig().FileTimeout
		cfg.UseDamagedHandler = true
	}
	if cfg.Workers < 1 {
		cfg.Workers = 1
	}
	if isTurboMode() && strategy == "auto" {
		cfg.Workers = workersForPaths(WorkloadCPURead, srcAbs, dstAbs) * 2
		if cfg.Workers > 16 {
			cfg.Workers = 16
		}
		cfg.BufferSize = 16 << 20
	}
	if isBackgroundMode() {
		cfg.Workers = 1
		cfg.BufferSize = 256 << 10
	}
	return cfg
}

func offloadCheckpointPathFor(srcAbs, dstAbs string) string {
	cpKey := strings.ToLower(canonicalResumePath(srcAbs)) + "\x00" + strings.ToLower(canonicalResumePath(dstAbs))
	p, err := checkpointPath("offload", cpKey)
	if err != nil {
		return ""
	}
	return p
}

func loadOffloadCheckpoint(path string) *offloadCheckpoint {
	if path == "" {
		return nil
	}
	var cp offloadCheckpoint
	if err := loadCheckpointJSON(path, &cp); err != nil {
		return nil
	}
	if cp.Schema != offloadCheckpointSchema || cp.Version != offloadCheckpointVersion || cp.Entries == nil {
		return nil
	}
	return &cp
}

func saveOffloadCheckpoint(path, srcAbs, dstAbs string, items []offloadItem, outcomes []offloadItemOutcome) {
	if path == "" {
		return
	}
	entries := make(map[string]offloadCheckpointEntry)
	for i, it := range items {
		if i >= len(outcomes) {
			continue
		}
		out := outcomes[i]
		if out.Outcome != "copied" && out.Outcome != "already-matching" {
			continue
		}
		if out.SHA256 == "" {
			continue
		}
		entries[it.Rel] = offloadCheckpointEntry{
			Rel:         it.Rel,
			Size:        it.Size,
			ModUnixNano: it.ModTime.UnixNano(),
			VolSerial:   it.Snap.id.VolSerial,
			FileIndex:   it.Snap.id.FileIndex,
			HasID:       it.Snap.haveID,
			SHA256:      out.SHA256,
			State:       "verified",
		}
	}
	if len(entries) == 0 {
		return
	}
	cp := offloadCheckpoint{
		Schema:    offloadCheckpointSchema,
		Version:   offloadCheckpointVersion,
		Source:    srcAbs,
		Dest:      dstAbs,
		UpdatedAt: checkpointNow().UTC(),
		Entries:   entries,
	}
	_ = saveCheckpointJSON(path, cp)
}

func checkpointEntryMatchesItem(entry offloadCheckpointEntry, it offloadItem) bool {
	if entry.State != "verified" || entry.SHA256 == "" {
		return false
	}
	if entry.Size != it.Size || entry.ModUnixNano != it.ModTime.UnixNano() {
		return false
	}
	if entry.HasID && it.Snap.haveID {
		if entry.VolSerial != it.Snap.id.VolSerial || entry.FileIndex != it.Snap.id.FileIndex {
			return false
		}
	}
	return true
}

// offloadDir is a folder of the source and its place at the destination.
type offloadDir struct{ Src, Dst string }

func scanOffloadSources(srcAbs, dstAbs string, srcInfo os.FileInfo, singleDstAbs string) (items []offloadItem, srcDirs []offloadDir, skippedLinks []string, skippedPartials []string, scanErrs []error) {
	if !srcInfo.IsDir() {
		volRoot, _ := volumeRootForUndoPath(srcAbs)
		items = append(items, offloadItem{
			Index:      0,
			Rel:        filepath.Base(srcAbs),
			SrcAbs:     srcAbs,
			DstAbs:     singleDstAbs,
			Size:       srcInfo.Size(),
			ModTime:    fsx.ModTimeOf(srcInfo),
			Mode:       uint32(srcInfo.Mode().Perm()),
			VolumeRoot: volRoot,
			Snap:       takeFdsecSnapshot(srcAbs, srcInfo),
		})
		return items, nil, nil, nil, nil
	}

	var walkDir func(dirAbs, relPrefix string)
	walkDir = func(dirAbs, relPrefix string) {
		entries, err := os.ReadDir(dirAbs)
		if err != nil {
			scanErrs = append(scanErrs, err)
			runItem("failed", dirAbs, err.Error())
			return
		}
		entries = userEntries(srcAbs, dirAbs, entries)
		sort.Slice(entries, func(i, j int) bool {
			return entries[i].Name() < entries[j].Name()
		})
		for _, entry := range entries {
			name := entry.Name()
			p := fsx.Child(dirAbs, name)
			rel := name
			if relPrefix != "" {
				rel = relPrefix + "/" + name
			}
			fi, lerr := os.Lstat(p)
			if lerr != nil {
				scanErrs = append(scanErrs, lerr)
				runItem("failed", p, lerr.Error())
				continue
			}
			if isInspectReparseLink(p, fi) {
				skippedLinks = append(skippedLinks, p)
				runItem("skipped", p, "reparse point (symlink/junction) skipped; never followed or deleted")
				continue
			}
			if fi.IsDir() {
				srcDirs = append(srcDirs, offloadDir{Src: p, Dst: fsx.Under(dstAbs, filepath.FromSlash(rel))})
				walkDir(p, rel)
				continue
			}
			if isPartialName(name) {
				skippedPartials = append(skippedPartials, p)
				runItem("skipped", p, "partial FileDO transfer file skipped")
				continue
			}
			if !fi.Mode().IsRegular() {
				skippedLinks = append(skippedLinks, p)
				runItem("skipped", p, "special non-regular file skipped")
				continue
			}
			volRoot, _ := volumeRootForUndoPath(p)
			items = append(items, offloadItem{
				Index:      len(items),
				Rel:        rel,
				SrcAbs:     p,
				DstAbs:     fsx.Under(dstAbs, filepath.FromSlash(rel)),
				Size:       fi.Size(),
				ModTime:    fsx.ModTimeOf(fi),
				Mode:       uint32(fi.Mode().Perm()),
				VolumeRoot: volRoot,
				Snap:       takeFdsecSnapshot(p, fi),
			})
		}
	}
	walkDir(srcAbs, "")
	return items, srcDirs, skippedLinks, skippedPartials, scanErrs
}

func offloadSingleCopy(ctx context.Context, it offloadItem, buf []byte, release func(), noProgress time.Duration, damagedHandler *DamagedDiskHandler) (sum [sha256.Size]byte, err error) {
	if err := os.MkdirAll(filepath.Dir(it.DstAbs), 0o755); err != nil {
		return sum, folderMakeError(filepath.Dir(it.DstAbs), err)
	}
	srcInfo, serr := os.Lstat(it.SrcAbs)
	if serr != nil {
		return sum, serr
	}

	var gotSum [sha256.Size]byte
	haveSum := false
	opt := fileCopyOptions{
		Buffer:     buf,
		NoProgress: noProgress,
		Handler:    globalInterruptHandler,
		Release:    release,
		Resume:     isResumeMode(),
		Reset:      isResetMode(),
		Verify:     true,
		OnVerified: func(s [sha256.Size]byte) {
			gotSum = s
			haveSum = true
		},
	}

	runCopy := func(copyOpt fileCopyOptions) error {
		if offloadCopyHook != nil {
			return offloadCopyHook(ctx, it.SrcAbs, srcInfo, it.DstAbs, copyOpt)
		}
		return copyOneFile(ctx, it.SrcAbs, srcInfo, it.DstAbs, copyOpt)
	}

	if damagedHandler == nil {
		err = runCopy(opt)
	} else {
		attempts := 2
		for attempt := 1; attempt <= attempts; attempt++ {
			attemptOpt := opt
			if attempt > 1 {
				b2, p2 := takeCopyBuffer(len(buf))
				attemptOpt.Buffer = b2
				attemptOpt.Release = p2
			}
			err = runCopy(attemptOpt)
			if err == nil {
				break
			}
			if isStopError(err) || errors.Is(err, errTooManyStalledReads) {
				break
			}
			reason := ""
			switch {
			case isCopyStall(err):
				reason = "timeout"
			case isDeviceIOError(err):
				reason = "I/O error"
			default:
				return sum, err
			}
			if attempt >= attempts {
				damagedHandler.LogDamagedFile(it.SrcAbs, reason, srcInfo, attempt, err.Error())
				return sum, &damagedSourceError{reason: reason, err: err}
			}
			select {
			case <-ctx.Done():
				return sum, errRunStopped
			case <-time.After(250 * time.Millisecond):
			}
		}
	}
	if err != nil {
		return sum, err
	}

	if offloadBeforeVerify != nil {
		offloadBeforeVerify(it.SrcAbs, it.DstAbs)
		haveSum = false
	}
	if !haveSum {
		srcSum, srcLen, sErr := hashFileBufferedSHA256(ctx, it.SrcAbs)
		if sErr != nil {
			return sum, sErr
		}
		dstRes, dErr := hashFileUnbuffered(ctx, it.DstAbs)
		if dErr != nil {
			return sum, dErr
		}
		if !dstRes.Unbuffered {
			noteBufferedFallback()
		}
		if dstRes.Size != srcLen || dstRes.SHA256 != srcSum {
			msg := fmt.Sprintf("read-back verification mismatch after offload copy: expected %d bytes (%s), got %d bytes (%s)",
				srcLen, hex.EncodeToString(srcSum[:6]), dstRes.Size, hex.EncodeToString(dstRes.SHA256[:6]))
			defErr := recordedDefect(reasonVerifyMismatch, msg, map[string]interface{}{
				"expectedSize": srcLen,
				"actualSize":   dstRes.Size,
				"unbuffered":   dstRes.Unbuffered,
			})
			return sum, &verifyMismatchError{
				err:          defErr,
				path:         it.DstAbs,
				expectedSize: srcLen,
				actualSize:   dstRes.Size,
			}
		}
		gotSum = dstRes.SHA256
	}
	return gotSum, nil
}

func verifyAndTransferOffloadItem(ctx context.Context, it offloadItem, cfg offloadTransferConfig, damagedHandler *DamagedDiskHandler, cpEntry *offloadCheckpointEntry) offloadItemOutcome {
	if guardBudgetStop()() {
		return offloadItemOutcome{Outcome: "stopped", Reason: "stopped before transfer"}
	}
	if same, serr := sameFilePaths(it.SrcAbs, it.DstAbs); serr == nil && same {
		return offloadItemOutcome{
			Outcome:        "conflict",
			Reason:         "source and destination refer to the same file",
			ConflictPolicy: "keep",
		}
	}

	srcInfo, lerr := os.Lstat(it.SrcAbs)
	if lerr != nil {
		return offloadItemOutcome{Outcome: "failed", Reason: lerr.Error(), Err: lerr}
	}
	if damagedHandler != nil && damagedHandler.ShouldSkip(it.SrcAbs, srcInfo) {
		return offloadItemOutcome{
			Outcome: "skipped",
			Reason:  "recorded in damaged-disk skip list",
		}
	}

	// Resume shortcut: if checkpoint already proved SHA-256 and source is unchanged,
	// verify destination file on disk matches that SHA-256 without re-copying.
	if cpEntry != nil && checkpointEntryMatchesItem(*cpEntry, it) {
		if dstInfo, derr := os.Lstat(it.DstAbs); derr == nil && dstInfo.Mode().IsRegular() && dstInfo.Size() == it.Size {
			if offloadBeforeVerify != nil {
				offloadBeforeVerify(it.SrcAbs, it.DstAbs)
			}
			if dstRes, herr := hashFileUnbuffered(ctx, it.DstAbs); herr == nil {
				if !dstRes.Unbuffered {
					noteBufferedFallback()
				}
				if dstRes.Size == it.Size && strings.EqualFold(hex.EncodeToString(dstRes.SHA256[:]), cpEntry.SHA256) {
					if why := it.Snap.changedSince(it.SrcAbs); why != "" {
						return offloadItemOutcome{
							Outcome: "source-changed",
							Reason:  "source modified during offload: " + why,
						}
					}
					return offloadItemOutcome{
						Outcome: "already-matching",
						SHA256:  cpEntry.SHA256,
						Resumed: true,
					}
				}
			}
		}
	}

	dstInfo, dstErr := os.Lstat(it.DstAbs)
	if errors.Is(dstErr, os.ErrNotExist) {
		if file := fileInPlaceOfFolder(filepath.Dir(it.DstAbs)); file != "" {
			return offloadItemOutcome{Outcome: "conflict", Reason: fileInPlaceText(file), ConflictPolicy: "keep"}
		}
		buf, release := takeCopyBuffer(cfg.BufferSize)
		sum, cerr := offloadSingleCopy(ctx, it, buf, release, cfg.NoProgress, damagedHandler)
		if cerr != nil {
			if isStopError(cerr) || guardBudgetStop()() {
				return offloadItemOutcome{Outcome: "stopped", Reason: cerr.Error(), Err: cerr}
			}
			return offloadItemOutcome{
				Outcome:      "failed",
				Reason:       cerr.Error(),
				VerifyDefect: isVerifyMismatch(cerr),
				Err:          cerr,
			}
		}
		if why := it.Snap.changedSince(it.SrcAbs); why != "" {
			return offloadItemOutcome{
				Outcome: "source-changed",
				Reason:  "source modified during copy: " + why,
			}
		}
		return offloadItemOutcome{
			Outcome: "copied",
			SHA256:  hex.EncodeToString(sum[:]),
		}
	}
	if dstErr != nil {
		return offloadItemOutcome{Outcome: "failed", Reason: dstErr.Error(), Err: dstErr}
	}

	// Pre-existing destination entry: must be a regular file with matching size and SHA-256.
	if dstInfo.IsDir() || isInspectReparseLink(it.DstAbs, dstInfo) || !dstInfo.Mode().IsRegular() {
		return offloadItemOutcome{
			Outcome:        "conflict",
			Reason:         "destination path exists and is not a regular file",
			ConflictPolicy: "keep",
		}
	}
	if dstInfo.Size() != it.Size {
		return offloadItemOutcome{
			Outcome:        "conflict",
			Reason:         fmt.Sprintf("destination holds a differing file with the same name (source %d bytes, destination %d bytes)", it.Size, dstInfo.Size()),
			ConflictPolicy: "keep",
		}
	}

	if offloadBeforeVerify != nil {
		offloadBeforeVerify(it.SrcAbs, it.DstAbs)
	}
	srcSum, srcLen, sErr := hashFileBufferedSHA256(ctx, it.SrcAbs)
	if sErr != nil {
		if isStopError(sErr) || guardBudgetStop()() {
			return offloadItemOutcome{Outcome: "stopped", Reason: sErr.Error(), Err: sErr}
		}
		return offloadItemOutcome{Outcome: "failed", Reason: sErr.Error(), Err: sErr}
	}
	dstRes, dErr := hashFileUnbuffered(ctx, it.DstAbs)
	if dErr != nil {
		if isStopError(dErr) || guardBudgetStop()() {
			return offloadItemOutcome{Outcome: "stopped", Reason: dErr.Error(), Err: dErr}
		}
		return offloadItemOutcome{Outcome: "failed", Reason: dErr.Error(), Err: dErr}
	}
	if !dstRes.Unbuffered {
		noteBufferedFallback()
	}
	if srcLen != it.Size || dstRes.Size != it.Size || srcSum != dstRes.SHA256 {
		return offloadItemOutcome{
			Outcome:        "conflict",
			Reason:         "destination holds a differing file with the same name and size (SHA-256 mismatch)",
			ConflictPolicy: "keep",
		}
	}
	if why := it.Snap.changedSince(it.SrcAbs); why != "" {
		return offloadItemOutcome{
			Outcome: "source-changed",
			Reason:  "source modified during verification: " + why,
		}
	}
	return offloadItemOutcome{
		Outcome: "already-matching",
		SHA256:  hex.EncodeToString(srcSum[:]),
	}
}

func pruneOneOffloadItem(ctx context.Context, it offloadItem, permanent bool, j *undoJournalWriter, seq int) (sourceChanged bool, err error) {
	if why := it.Snap.changedSince(it.SrcAbs); why != "" {
		return true, fmt.Errorf("source modified before removal (%s)", why)
	}
	if !permanent {
		if j == nil {
			return false, fmt.Errorf("undo journal is not open")
		}
		if werr := j.recordEntry(undoJournalLine{
			Seq:        seq,
			Op:         undoOpDelete,
			Phase:      undoPhaseIntent,
			Src:        it.SrcAbs,
			IsDir:      false,
			Size:       it.Size,
			Mtime:      formatUndoTime(it.ModTime),
			Mode:       it.Mode,
			FileCount:  1,
			VolumeRoot: it.VolumeRoot,
		}); werr != nil {
			return false, werr
		}
		rec, rerr := recycleWithLockRetry(ctx, it.SrcAbs)
		if rerr != nil {
			_ = j.recordEntry(undoJournalLine{Seq: seq, Op: undoOpDelete, Phase: undoPhaseAborted})
			return false, rerr
		}
		if werr := j.recordEntry(undoJournalLine{
			Seq:         seq,
			Op:          undoOpDelete,
			Phase:       undoPhaseDone,
			VolumeRoot:  rec.VolumeRoot,
			RecycleInfo: rec.InfoPath,
			RecycleData: rec.DataPath,
		}); werr != nil {
			return false, werr
		}
		return false, nil
	}

	if rerr := clearReadOnlyAndRemove(it.SrcAbs); rerr != nil {
		return false, rerr
	}
	return false, nil
}

// removeEmptyOffloadDirs removes the folders the offload emptied. A folder goes
// only when it is at the destination as well: one that never held a file is made there.
func removeEmptyOffloadDirs(srcAbs string, srcDirs []offloadDir, removeRoot bool) []removedFolder {
	var removed []removedFolder
	// The scan names a folder before what is in it.
	for i := len(srcDirs) - 1; i >= 0; i-- {
		d := srcDirs[i]
		if left, err := os.ReadDir(d.Src); err != nil || len(left) > 0 {
			continue
		}
		if err := os.MkdirAll(d.Dst, 0o755); err != nil {
			runItem("kept", d.Src, "the empty folder could not be made at the destination: "+folderMakeError(d.Dst, err).Error())
			continue
		}
		look := fsx.FolderLook(d.Src)
		fsx.SetFolderLook(d.Dst, look)
		if err := fsx.Remove(d.Src); err == nil {
			removed = append(removed, removedFolder{path: d.Src, look: look})
		}
	}
	if removeRoot {
		look := fsx.FolderLook(srcAbs)
		if err := fsx.Remove(srcAbs); err == nil {
			removed = append(removed, removedFolder{path: srcAbs, look: look})
		}
	}
	return removed
}

func runOffload(o *offloadOpts, hl *HistoryLogger) error {
	var steps []offloadStepStatus
	addStep := func(name, status string, start time.Time, msg string) {
		ms := time.Since(start).Milliseconds()
		if ms < 0 {
			ms = 0
		}
		steps = append(steps, offloadStepStatus{
			Step:      name,
			Status:    status,
			ElapsedMs: ms,
			Message:   msg,
		})
	}

	pruneMode := "batch"
	if o.reclaim {
		pruneMode = "per-file"
	}
	deleteMode := "recycle-bin"
	if o.permanent {
		deleteMode = "permanent"
	}

	runStep("preflight", "Checking offload source, destination, and safety guards")
	tPre := time.Now()
	normSrc, err := normalizeInspectTarget(o.src)
	if err != nil {
		addStep("preflight", "failed", tPre, err.Error())
		runSetData(map[string]interface{}{"steps": steps, "strategy": o.strategy, "pruneMode": pruneMode, "deleteMode": deleteMode})
		return err
	}
	normDst, err := normalizeInspectTarget(o.dst)
	if err != nil {
		addStep("preflight", "failed", tPre, err.Error())
		runSetData(map[string]interface{}{"steps": steps, "strategy": o.strategy, "pruneMode": pruneMode, "deleteMode": deleteMode})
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
	dstHasSep := strings.HasSuffix(o.dst, `\`) || strings.HasSuffix(o.dst, "/")
	dstAbs := trimTrailingSeparators(filepath.Clean(dstAbsRaw))

	srcInfo, lerr := os.Lstat(srcAbs)
	if lerr != nil {
		perr := preRunError(fmt.Errorf("source %q cannot be read: %w", srcAbs, lerr))
		addStep("preflight", "failed", tPre, perr.Error())
		runSetData(map[string]interface{}{"steps": steps, "strategy": o.strategy, "pruneMode": pruneMode, "deleteMode": deleteMode})
		return perr
	}
	if isInspectReparseLink(srcAbs, srcInfo) {
		rerr := &jsonRefusalError{
			code:   12,
			reason: reasonProtectedTarget,
			err:    fmt.Errorf("refusing reparse point source %q (junction/symlink/mount point)", srcAbs),
		}
		addStep("preflight", "refused", tPre, rerr.Error())
		runSetData(map[string]interface{}{"steps": steps, "strategy": o.strategy, "pruneMode": pruneMode, "deleteMode": deleteMode})
		return rerr
	}
	if _, isLink := copySourceRootLink(srcAbs); isLink {
		rerr := &jsonRefusalError{
			code:   12,
			reason: reasonProtectedTarget,
			err:    fmt.Errorf("refusing reparse point source %q", srcAbs),
		}
		addStep("preflight", "refused", tPre, rerr.Error())
		runSetData(map[string]interface{}{"steps": steps, "strategy": o.strategy, "pruneMode": pruneMode, "deleteMode": deleteMode})
		return rerr
	}
	if perr := checkUndoProtectedPath(srcAbs); perr != nil {
		addStep("preflight", "refused", tPre, perr.Error())
		runSetData(map[string]interface{}{"steps": steps, "strategy": o.strategy, "pruneMode": pruneMode, "deleteMode": deleteMode})
		return perr
	}
	if backupIsRoot(srcAbs) || isSystemVolumeRoot(srcAbs) {
		rerr := &jsonRefusalError{
			code:   12,
			reason: reasonProtectedTarget,
			err:    fmt.Errorf("refusing protected drive or volume root %q", srcAbs),
		}
		addStep("preflight", "refused", tPre, rerr.Error())
		runSetData(map[string]interface{}{"steps": steps, "strategy": o.strategy, "pruneMode": pruneMode, "deleteMode": deleteMode})
		return rerr
	}

	finalDstPath := dstAbs
	singleDstAbs := ""
	if !srcInfo.IsDir() {
		if !srcInfo.Mode().IsRegular() {
			rerr := exitClassf(10, "source %q is neither a regular file nor a folder", srcAbs)
			addStep("preflight", "refused", tPre, rerr.Error())
			runSetData(map[string]interface{}{"steps": steps, "strategy": o.strategy, "pruneMode": pruneMode, "deleteMode": deleteMode})
			return rerr
		}
		dstArgForSingle := dstAbs
		if dstHasSep {
			dstArgForSingle = dstAbs + string(filepath.Separator)
		}
		resolvedSingle, rerr := resolveSingleFileTargetNoCreate("offload", srcAbs, dstArgForSingle)
		if rerr != nil {
			addStep("preflight", "refused", tPre, rerr.Error())
			runSetData(map[string]interface{}{"steps": steps, "strategy": o.strategy, "pruneMode": pruneMode, "deleteMode": deleteMode})
			return rerr
		}
		singleDstAbs = trimTrailingSeparators(filepath.Clean(resolvedSingle))
		finalDstPath = singleDstAbs
		if cerr := refuseCopyPaths("offload", srcAbs, singleDstAbs); cerr != nil {
			addStep("preflight", "refused", tPre, cerr.Error())
			runSetData(map[string]interface{}{"steps": steps, "strategy": o.strategy, "pruneMode": pruneMode, "deleteMode": deleteMode})
			return cerr
		}
	} else {
		if cerr := refuseCopyPaths("offload", srcAbs, dstAbs); cerr != nil {
			addStep("preflight", "refused", tPre, cerr.Error())
			runSetData(map[string]interface{}{"steps": steps, "strategy": o.strategy, "pruneMode": pruneMode, "deleteMode": deleteMode})
			return cerr
		}
		if dstInfo, derr := os.Lstat(dstAbs); derr == nil {
			if isInspectReparseLink(dstAbs, dstInfo) || !dstInfo.IsDir() {
				rerr := exitClassf(10, "destination %q is not a folder", dstAbs)
				addStep("preflight", "refused", tPre, rerr.Error())
				runSetData(map[string]interface{}{"steps": steps, "strategy": o.strategy, "pruneMode": pruneMode, "deleteMode": deleteMode})
				return rerr
			}
		} else if !errors.Is(derr, os.ErrNotExist) {
			perr := preRunError(fmt.Errorf("destination %q cannot be inspected: %w", dstAbs, derr))
			addStep("preflight", "failed", tPre, perr.Error())
			runSetData(map[string]interface{}{"steps": steps, "strategy": o.strategy, "pruneMode": pruneMode, "deleteMode": deleteMode})
			return perr
		}
	}
	addStep("preflight", "done", tPre, fmt.Sprintf("%s -> %s", srcAbs, finalDstPath))

	runStep("scan", "Scanning source files and checking safety limits")
	tScan := time.Now()
	items, srcDirs, skippedLinks, skippedPartials, scanErrs := scanOffloadSources(srcAbs, dstAbs, srcInfo, singleDstAbs)
	var totalBytes int64
	byVol := make(map[string]int64)
	for _, it := range items {
		totalBytes += it.Size
		byVol[it.VolumeRoot] += it.Size
	}
	totalScanned := int64(len(items))
	if gerr := refuseGuardrailPreflight("offload", totalScanned, totalBytes, activeGuardrails().scope()); gerr != nil {
		addStep("scan", "refused", tScan, gerr.Error())
		runSetData(map[string]interface{}{"steps": steps, "strategy": o.strategy, "pruneMode": pruneMode, "deleteMode": deleteMode})
		return gerr
	}

	canUndo := !o.permanent
	recycleReason := ""
	if canUndo && len(items) > 0 {
		ok, reason, perr := checkRecyclePreflight(byVol)
		if perr != nil {
			addStep("scan", "failed", tScan, perr.Error())
			runSetData(map[string]interface{}{"steps": steps, "strategy": o.strategy, "pruneMode": pruneMode, "deleteMode": deleteMode})
			return perr
		}
		if !ok {
			canUndo = false
			recycleReason = reason
			if !isDryRun() {
				refErr := undoPreflightRefusal(reason, "pass --permanent to offload and delete sources permanently without undo")
				addStep("scan", "refused", tScan, refErr.Error())
				runSetData(map[string]interface{}{"steps": steps, "strategy": o.strategy, "pruneMode": pruneMode, "deleteMode": deleteMode})
				return refErr
			}
		}
	}
	addStep("scan", "done", tScan, fmt.Sprintf("%d file(s), %s", totalScanned, formatBytesInt64(totalBytes)))

	if isDryRun() {
		var plannedCopy, plannedMatching, plannedConflict int64
		var plannedCopyBytes, plannedFree int64
		for _, it := range items {
			dInfo, dErr := os.Lstat(it.DstAbs)
			switch {
			case errors.Is(dErr, os.ErrNotExist) && fileInPlaceOfFolder(filepath.Dir(it.DstAbs)) != "":
				plannedConflict++
				runConflictItem("kept", it.SrcAbs, it.DstAbs, "keep", fileInPlaceText(fileInPlaceOfFolder(filepath.Dir(it.DstAbs))))
			case errors.Is(dErr, os.ErrNotExist):
				plannedCopy++
				plannedCopyBytes += it.Size
				plannedFree += it.Size
			case dErr != nil:
				plannedConflict++
				runItem("failed", it.SrcAbs, dErr.Error())
			case dInfo.IsDir() || isInspectReparseLink(it.DstAbs, dInfo) || !dInfo.Mode().IsRegular():
				plannedConflict++
				runConflictItem("kept", it.SrcAbs, it.DstAbs, "keep", "destination path exists and is not a regular file")
			case dInfo.Size() != it.Size:
				plannedConflict++
				runConflictItem("kept", it.SrcAbs, it.DstAbs, "keep", fmt.Sprintf("destination differs in size (source %d, destination %d)", it.Size, dInfo.Size()))
			default:
				sSum, sLen, sErr := hashFileBufferedSHA256(context.Background(), it.SrcAbs)
				dRes, dHErr := hashFileUnbuffered(context.Background(), it.DstAbs)
				if sErr == nil && dHErr == nil && sLen == it.Size && dRes.Size == it.Size && sSum == dRes.SHA256 {
					plannedMatching++
					plannedFree += it.Size
				} else {
					plannedConflict++
					runConflictItem("kept", it.SrcAbs, it.DstAbs, "keep", "destination holds a differing file with the same name and size (SHA-256 mismatch)")
				}
			}
		}
		if !o.reclaim && (plannedConflict > 0 || len(skippedLinks) > 0 || len(skippedPartials) > 0 || len(scanErrs) > 0) {
			plannedFree = 0
		}
		plannedSkipped := int64(len(skippedLinks) + len(skippedPartials))
		runNumber("plannedFiles", totalScanned)
		runNumber("plannedBytes", totalBytes)
		runNumber("plannedCopyFiles", plannedCopy)
		runNumber("plannedCopyBytes", plannedCopyBytes)
		runNumber("plannedAlreadyMatchingFiles", plannedMatching)
		runNumber("plannedConflictFiles", plannedConflict)
		runNumber("plannedSkippedFiles", plannedSkipped)
		runNumber("plannedFreeBytes", plannedFree)
		runNumber("copiedFiles", int64(0))
		runNumber("alreadyMatchingFiles", int64(0))
		runNumber("verifiedFiles", int64(0))
		runNumber("deletedSourceFiles", int64(0))
		runNumber("keptSourceFiles", totalScanned)
		runNumber("freedBytes", int64(0))
		runNumber("bytesFreed", int64(0))
		dryStorage := "recycle-bin"
		if !canUndo {
			dryStorage = "none"
		}
		data := map[string]interface{}{
			"dryRun":               true,
			"source":               srcAbs,
			"destination":          finalDstPath,
			"strategy":             o.strategy,
			"pruneMode":            pruneMode,
			"deleteMode":           deleteMode,
			"undoFeasible":         canUndo,
			"undoStorage":          dryStorage,
			"requiresConfirmation": !o.yes,
			"steps":                steps,
		}
		if recycleReason != "" {
			data["undoReason"] = recycleReason
		}
		runSetData(data)
		fmt.Printf("Dry run (offload): would copy %d, reuse %d verified, conflict %d -> %s (prune=%s, delete=%s); nothing written.\n",
			plannedCopy, plannedMatching, plannedConflict, finalDstPath, pruneMode, deleteMode)
		return nil
	}

	if len(items) == 0 && len(scanErrs) == 0 && len(skippedLinks) == 0 && len(skippedPartials) == 0 {
		runNumber("copiedFiles", int64(0))
		runNumber("alreadyMatchingFiles", int64(0))
		runNumber("verifiedFiles", int64(0))
		runNumber("deletedSourceFiles", int64(0))
		runNumber("keptSourceFiles", int64(0))
		runNumber("conflictFiles", int64(0))
		runNumber("failedFiles", int64(0))
		runNumber("skippedFiles", int64(0))
		runNumber("bytesCopied", int64(0))
		runNumber("freedBytes", int64(0))
		runNumber("bytesFreed", int64(0))
		runArtifact("destination", finalDstPath)
		runSetData(map[string]interface{}{
			"source":               srcAbs,
			"destination":          finalDstPath,
			"strategy":             o.strategy,
			"pruneMode":            pruneMode,
			"deleteMode":           deleteMode,
			"copiedFiles":          int64(0),
			"alreadyMatchingFiles": int64(0),
			"verifiedFiles":        int64(0),
			"deletedSourceFiles":   int64(0),
			"keptSourceFiles":      int64(0),
			"conflictFiles":        int64(0),
			"failedFiles":          int64(0),
			"skippedFiles":         int64(0),
			"bytesCopied":          int64(0),
			"freedBytes":           int64(0),
			"bytesFreed":           int64(0),
			"undoable":             !o.permanent,
			"storage":              deleteMode,
			"steps":                steps,
		})
		fmt.Printf("OK -> %s (0 files to offload)\n", finalDstPath)
		return nil
	}

	summary := fmt.Sprintf("Offload: %d file(s) (%s) %s -> %s (prune=%s)", len(items), formatBytesInt64(totalBytes), srcAbs, finalDstPath, pruneMode)
	if !o.permanent {
		summary += " -> Windows Recycle Bin after SHA-256 verification (undoable)"
	} else {
		summary += " -> PERMANENT DELETE after SHA-256 verification (cannot be undone)"
	}
	if err := confirmUndoableOp("offloading and pruning verified sources", summary, o.yes); err != nil {
		return err
	}

	cpPath := offloadCheckpointPathFor(srcAbs, finalDstPath)
	if isResetMode() {
		removeCheckpoint(cpPath)
	}
	var cpLoaded *offloadCheckpoint
	if isResumeMode() {
		cpLoaded = loadOffloadCheckpoint(cpPath)
	}

	cfg := resolveOffloadTransferConfig(o.strategy, srcAbs, finalDstPath)
	if o.reclaim {
		cfg.Workers = 1
	}

	var damagedHandler *DamagedDiskHandler
	if cfg.UseDamagedHandler {
		dh, derr := NewDamagedDiskHandlerQuiet()
		if derr == nil {
			damagedHandler = dh
			defer damagedHandler.Close()
		}
	}

	ctx := context.Background()
	if globalInterruptHandler != nil {
		ctx = globalInterruptHandler.Context()
	}
	ctx = guardBudgetContext(ctx)

	outcomes := make([]offloadItemOutcome, len(items))
	var deletedSourceFiles, freedBytes, removedEmptyDirs int64
	var undoRunID int64
	var undoJournal *undoJournalWriter
	var reclaimPruneErr error
	var reclaimSourceChanged int64
	var causes causeKeeper
	for _, se := range scanErrs {
		causes.keep(se)
	}

	runStep("transfer", "Copying and verifying SHA-256 checksums")
	tXfer := time.Now()
	tPrune := time.Now()
	jp := startJobProgress("offload", int64(len(items)), totalBytes) // FILEDO-0412

	if o.reclaim {
		var reclaimMu sync.Mutex
		for i, it := range items {
			if guardBudgetStop()() {
				for k := i; k < len(items); k++ {
					outcomes[k] = offloadItemOutcome{Outcome: "stopped", Reason: "stopped before transfer"}
				}
				break
			}
			var cpEntry *offloadCheckpointEntry
			if cpLoaded != nil {
				if e, ok := cpLoaded.Entries[it.Rel]; ok {
					eCopy := e
					cpEntry = &eCopy
				}
			}
			out := verifyAndTransferOffloadItem(ctx, it, cfg, damagedHandler, cpEntry)
			outcomes[i] = out
			jp.Advance(1, it.Size)
			if out.Outcome != "copied" && out.Outcome != "already-matching" {
				if out.Err != nil {
					causes.keep(out.Err)
				}
				if out.Outcome == "stopped" {
					for k := i + 1; k < len(items); k++ {
						outcomes[k] = offloadItemOutcome{Outcome: "stopped", Reason: "stopped before transfer"}
					}
					break
				}
				continue
			}

			// Reclaim mode: prune this single file immediately after its own proof succeeds.
			if offloadBeforePrune != nil {
				offloadBeforePrune([]offloadItem{it})
			}
			reclaimMu.Lock()
			if !o.permanent && undoJournal == nil {
				j, jerr := openUndoJournal(undoRunHeader{
					Operation:    "offload-prune",
					Summary:      fmt.Sprintf("%s -> %s", srcAbs, finalDstPath),
					Undoable:     true,
					Storage:      "recycle-bin",
					PlannedFiles: int64(len(items)),
					PlannedBytes: totalBytes,
				})
				if jerr != nil {
					reclaimPruneErr = fmt.Errorf("cannot open undo journal: %w", jerr)
					causes.keep(reclaimPruneErr)
					reclaimMu.Unlock()
					runItem("kept", it.SrcAbs, reclaimPruneErr.Error())
					continue
				}
				undoJournal = j
			}
			seq := int(deletedSourceFiles) + 1
			srcChanged, perr := pruneOneOffloadItem(ctx, it, o.permanent, undoJournal, seq)
			reclaimMu.Unlock()
			if srcChanged {
				reclaimSourceChanged++
				outcomes[i].Outcome = "source-changed"
				outcomes[i].Reason = perr.Error()
				runItem("kept", it.SrcAbs, perr.Error())
				continue
			}
			if perr != nil {
				reclaimPruneErr = perr
				causes.keep(perr)
				runItem("failed", it.SrcAbs, perr.Error())
				continue
			}
			deletedSourceFiles++
			freedBytes += it.Size
			recordReceiptDeletedWithHash("deleted", it.SrcAbs, it.Size, out.SHA256)
		}
		if undoJournal != nil {
			jStatus := "completed"
			if guardBudgetStop()() {
				jStatus = "stopped"
			} else if deletedSourceFiles == 0 {
				jStatus = "failed"
			} else if deletedSourceFiles < int64(len(items)) || reclaimPruneErr != nil {
				jStatus = "partial"
			}
			_ = undoJournal.closeFinish(jStatus, deletedSourceFiles, freedBytes, freedBytes)
			if deletedSourceFiles > 0 {
				undoRunID = undoJournal.runID
			}
		}
		addStep("transfer", "done", tXfer, fmt.Sprintf("per-file offload processed %d file(s)", len(items)))
	} else {
		parallelForEach(cfg.Workers, items, guardBudgetStop(), func(idx int, it offloadItem) {
			var cpEntry *offloadCheckpointEntry
			if cpLoaded != nil {
				if e, ok := cpLoaded.Entries[it.Rel]; ok {
					eCopy := e
					cpEntry = &eCopy
				}
			}
			outcomes[idx] = verifyAndTransferOffloadItem(ctx, it, cfg, damagedHandler, cpEntry)
			jp.Advance(1, it.Size)
		})
		for i := range items {
			if outcomes[i].Outcome == "" {
				outcomes[i] = offloadItemOutcome{Outcome: "stopped", Reason: "stopped before transfer"}
			}
		}
		addStep("transfer", "done", tXfer, fmt.Sprintf("processed %d file(s)", len(items)))
	}
	jp.Done()

	var copiedFiles, alreadyMatchingFiles, verifiedFiles, conflictFiles, failedFiles, skippedFiles, sourceChangedFiles, resumedFiles int64
	var bytesCopied int64
	var verifyMismatchErr error
	stopped := guardBudgetStop()()

	for i, it := range items {
		out := outcomes[i]
		switch out.Outcome {
		case "copied":
			copiedFiles++
			verifiedFiles++
			bytesCopied += it.Size
		case "already-matching":
			alreadyMatchingFiles++
			verifiedFiles++
			if out.Resumed {
				resumedFiles++
			}
		case "conflict":
			conflictFiles++
			runConflictItem("kept", it.SrcAbs, it.DstAbs, out.ConflictPolicy, out.Reason)
		case "skipped":
			skippedFiles++
			runItem("skipped", it.SrcAbs, out.Reason)
		case "source-changed":
			sourceChangedFiles++
			if !o.reclaim {
				runItem("kept", it.SrcAbs, out.Reason)
			}
		case "stopped":
			stopped = true
			runItem("kept", it.SrcAbs, out.Reason)
		default: // "failed"
			failedFiles++
			if out.VerifyDefect && verifyMismatchErr == nil {
				verifyMismatchErr = out.Err
			}
			if out.Err != nil {
				causes.keep(out.Err)
			}
			runItem("failed", it.SrcAbs, out.Reason)
		}
	}
	skippedFiles += int64(len(skippedLinks) + len(skippedPartials))
	failedFiles += int64(len(scanErrs))

	// Batch prune gate: only prune when 100% of scanned items succeeded and no skips/errors/conflicts occurred.
	if !o.reclaim {
		runStep("prune", "Checking batch verification gate before source removal")
		tPrune = time.Now()
		allVerified := !stopped &&
			len(items) > 0 &&
			len(scanErrs) == 0 &&
			len(skippedLinks) == 0 &&
			len(skippedPartials) == 0 &&
			conflictFiles == 0 &&
			failedFiles == 0 &&
			skippedFiles == 0 &&
			sourceChangedFiles == 0 &&
			verifyMismatchErr == nil &&
			verifiedFiles == int64(len(items))

		if !allVerified {
			addStep("prune", "skipped", tPrune, "all sources kept intact because transfer or verification did not complete cleanly for every file")
		} else {
			if offloadBeforePrune != nil {
				offloadBeforePrune(items)
			}
			// Re-check every source before removing the first one.
			var dirtyItems []string
			for _, it := range items {
				if why := it.Snap.changedSince(it.SrcAbs); why != "" {
					dirtyItems = append(dirtyItems, fmt.Sprintf("%s (%s)", it.SrcAbs, why))
					runItem("kept", it.SrcAbs, "source modified before pruning: "+why)
					sourceChangedFiles++
				}
			}
			if len(dirtyItems) > 0 {
				addStep("prune", "refused", tPrune, "sources modified after verification; all sources kept")
			} else {
				var j *undoJournalWriter
				if !o.permanent {
					var jerr error
					j, jerr = openUndoJournal(undoRunHeader{
						Operation:    "offload-prune",
						Summary:      fmt.Sprintf("%s -> %s", srcAbs, finalDstPath),
						Undoable:     true,
						Storage:      "recycle-bin",
						PlannedFiles: int64(len(items)),
						PlannedBytes: totalBytes,
					})
					if jerr != nil {
						addStep("prune", "failed", tPrune, jerr.Error())
						causes.keep(jerr)
						failedFiles++
						j = nil
					}
				}
				if o.permanent || j != nil {
					pruneStatus := "completed"
					if !o.permanent && j != nil {
						for start := 0; start < len(items); start += recycleBatchWaveSize {
							if guardBudgetStop()() {
								stopped = true
								pruneStatus = "stopped"
								for k := start; k < len(items); k++ {
									runItem("kept", items[k].SrcAbs, "stopped before pruning")
								}
								break
							}
							end := start + recycleBatchWaveSize
							if end > len(items) {
								end = len(items)
							}
							wave := items[start:end]
							changedIdx := -1
							var changedWhy string
							for wi, it := range wave {
								if why := it.Snap.changedSince(it.SrcAbs); why != "" {
									changedIdx = start + wi
									changedWhy = why
									break
								}
							}
							if changedIdx >= 0 {
								sourceChangedFiles++
								runItem("kept", items[changedIdx].SrcAbs, fmt.Sprintf("source modified before removal (%s)", changedWhy))
								if deletedSourceFiles > 0 {
									pruneStatus = "partial"
								} else {
									pruneStatus = "failed"
								}
								break
							}

							intents := make([]undoJournalLine, len(wave))
							paths := make([]string, len(wave))
							for wi, it := range wave {
								intents[wi] = undoJournalLine{
									Seq:        start + wi + 1,
									Op:         undoOpDelete,
									Phase:      undoPhaseIntent,
									Src:        it.SrcAbs,
									IsDir:      false,
									Size:       it.Size,
									Mtime:      formatUndoTime(it.ModTime),
									Mode:       it.Mode,
									FileCount:  1,
									VolumeRoot: it.VolumeRoot,
								}
								paths[wi] = it.SrcAbs
							}
							if werr := j.recordEntries(intents); werr != nil {
								failedFiles++
								causes.keep(werr)
								runItem("failed", items[start].SrcAbs, werr.Error())
								if deletedSourceFiles > 0 {
									pruneStatus = "partial"
								} else {
									pruneStatus = "failed"
								}
								for k := start + 1; k < len(items); k++ {
									runItem("kept", items[k].SrcAbs, "not removed after earlier pruning error")
								}
								break
							}

							recs, rerrs := recyclePathsWithLockRetry(ctx, paths)
							completions := make([]undoJournalLine, 0, len(wave))
							var waveFailed bool
							for wi, it := range wave {
								idx := start + wi
								seq := idx + 1
								if rerrs[wi] != nil {
									completions = append(completions, undoJournalLine{Seq: seq, Op: undoOpDelete, Phase: undoPhaseAborted})
									failedFiles++
									causes.keep(rerrs[wi])
									runItem("failed", it.SrcAbs, rerrs[wi].Error())
									waveFailed = true
									continue
								}
								completions = append(completions, undoJournalLine{
									Seq:         seq,
									Op:          undoOpDelete,
									Phase:       undoPhaseDone,
									VolumeRoot:  recs[wi].VolumeRoot,
									RecycleInfo: recs[wi].InfoPath,
									RecycleData: recs[wi].DataPath,
								})
								deletedSourceFiles++
								freedBytes += it.Size
								recordReceiptDeletedWithHash("deleted", it.SrcAbs, it.Size, outcomes[idx].SHA256)
							}
							if werr := j.recordEntries(completions); werr != nil {
								failedFiles++
								causes.keep(werr)
								runItem("failed", items[start].SrcAbs, werr.Error())
								waveFailed = true
							}
							if waveFailed {
								if deletedSourceFiles > 0 {
									pruneStatus = "partial"
								} else {
									pruneStatus = "failed"
								}
								for k := end; k < len(items); k++ {
									runItem("kept", items[k].SrcAbs, "not removed after earlier pruning error")
								}
								break
							}
						}
					} else {
						for idx, it := range items {
							if guardBudgetStop()() {
								stopped = true
								pruneStatus = "stopped"
								for k := idx; k < len(items); k++ {
									runItem("kept", items[k].SrcAbs, "stopped before pruning")
								}
								break
							}
							srcChanged, perr := pruneOneOffloadItem(ctx, it, o.permanent, j, idx+1)
							if srcChanged {
								sourceChangedFiles++
								runItem("kept", it.SrcAbs, perr.Error())
								if deletedSourceFiles > 0 {
									pruneStatus = "partial"
								} else {
									pruneStatus = "failed"
								}
								break
							}
							if perr != nil {
								failedFiles++
								causes.keep(perr)
								runItem("failed", it.SrcAbs, perr.Error())
								if deletedSourceFiles > 0 {
									pruneStatus = "partial"
								} else {
									pruneStatus = "failed"
								}
								for k := idx + 1; k < len(items); k++ {
									runItem("kept", items[k].SrcAbs, "not removed after earlier pruning error")
								}
								break
							}
							deletedSourceFiles++
							freedBytes += it.Size
							recordReceiptDeletedWithHash("deleted", it.SrcAbs, it.Size, outcomes[idx].SHA256)
						}
					}
					if j != nil {
						_ = j.closeFinish(pruneStatus, deletedSourceFiles, freedBytes, freedBytes)
						if deletedSourceFiles > 0 {
							undoRunID = j.runID
						}
					}
					addStep("prune", pruneStatus, tPrune, fmt.Sprintf("%d source file(s) removed", deletedSourceFiles))
				}
			}
		}
	} else {
		addStep("prune", "done", tPrune, fmt.Sprintf("per-file reclaim removed %d source file(s)", deletedSourceFiles))
	}

	keptSourceFiles := totalScanned - deletedSourceFiles
	if keptSourceFiles < 0 {
		keptSourceFiles = 0
	}
	if srcInfo.IsDir() && !o.keepEmptyDirs && deletedSourceFiles > 0 && !stopped {
		removeRoot := keptSourceFiles == 0 && len(skippedLinks) == 0 && len(skippedPartials) == 0 && len(scanErrs) == 0
		removed := removeEmptyOffloadDirs(srcAbs, srcDirs, removeRoot)
		removedEmptyDirs = int64(len(removed))
		if !o.permanent && undoRunID > 0 {
			if werr := addRemovedFoldersToRun(undoRunID, removed, len(items)); werr != nil {
				failedFiles++
				causes.keep(werr)
				runItem("failed", srcAbs, "the removed empty folders are not in the undo journal: "+werr.Error())
			}
		}
	}

	undoAvailable := !o.permanent && undoRunID > 0
	undoStorage := "none"
	if undoAvailable {
		undoStorage = "recycle-bin"
	}
	if undoAvailable {
		runNumber("runId", undoRunID)
		runUndo(true, "recycle-bin", undoRunID)
	} else if o.permanent && deletedSourceFiles > 0 {
		runUndo(false, "none", 0)
	}

	runNumber("copiedFiles", copiedFiles)
	runNumber("alreadyMatchingFiles", alreadyMatchingFiles)
	runNumber("verifiedFiles", verifiedFiles)
	runNumber("deletedSourceFiles", deletedSourceFiles)
	runNumber("keptSourceFiles", keptSourceFiles)
	runNumber("conflictFiles", conflictFiles)
	runNumber("failedFiles", failedFiles)
	runNumber("skippedFiles", skippedFiles)
	runNumber("bytesCopied", bytesCopied)
	runNumber("freedBytes", freedBytes)
	runNumber("bytesFreed", freedBytes)

	runArtifact("destination", finalDstPath)
	hl.SetResult("destination", finalDstPath)

	data := map[string]interface{}{
		"source":               srcAbs,
		"destination":          finalDstPath,
		"strategy":             o.strategy,
		"pruneMode":            pruneMode,
		"deleteMode":           deleteMode,
		"copiedFiles":          copiedFiles,
		"alreadyMatchingFiles": alreadyMatchingFiles,
		"verifiedFiles":        verifiedFiles,
		"deletedSourceFiles":   deletedSourceFiles,
		"keptSourceFiles":      keptSourceFiles,
		"conflictFiles":        conflictFiles,
		"failedFiles":          failedFiles,
		"skippedFiles":         skippedFiles,
		"bytesCopied":          bytesCopied,
		"freedBytes":           freedBytes,
		"bytesFreed":           freedBytes,
		"undoable":             undoAvailable,
		"storage":              undoStorage,
		"resumed":              resumedFiles > 0,
		"resumedFiles":         resumedFiles,
		"removedEmptyDirs":     removedEmptyDirs,
		"steps":                steps,
	}
	if undoRunID > 0 {
		data["runId"] = undoRunID
	}
	runSetData(data)

	cleanSuccess := !stopped &&
		verifyMismatchErr == nil &&
		sourceChangedFiles == 0 &&
		conflictFiles == 0 &&
		failedFiles == 0 &&
		len(skippedLinks) == 0 &&
		len(skippedPartials) == 0 &&
		len(scanErrs) == 0 &&
		reclaimPruneErr == nil &&
		deletedSourceFiles == totalScanned

	if cleanSuccess {
		removeCheckpoint(cpPath)
		if undoAvailable {
			fmt.Printf("OK -> %s (copied %s, already matching %s, verified %s, recycled %s source(s), freed %s, undo run %d)\n",
				finalDstPath, formatCount(copiedFiles), formatCount(alreadyMatchingFiles), formatCount(verifiedFiles),
				formatCount(deletedSourceFiles), formatBytesInt64(freedBytes), undoRunID)
		} else {
			fmt.Printf("OK -> %s (copied %s, already matching %s, verified %s, permanently removed %s source(s), freed %s)\n",
				finalDstPath, formatCount(copiedFiles), formatCount(alreadyMatchingFiles), formatCount(verifiedFiles),
				formatCount(deletedSourceFiles), formatBytesInt64(freedBytes))
		}
		return nil
	}

	saveOffloadCheckpoint(cpPath, srcAbs, finalDstPath, items, outcomes)
	if stopped {
		recordResumeNext("Re-run with --resume to verify remaining files and finish offload.")
		if guardTimeBudgetExpired() && !runStopRequested() {
			return guardBudgetErr(fmt.Sprintf("offload verified %d of %d file(s), deleted %d source(s)", verifiedFiles, totalScanned, deletedSourceFiles))
		}
		return backupStopped(fmt.Sprintf("offload verified %d of %d file(s), deleted %d source(s)", verifiedFiles, totalScanned, deletedSourceFiles))
	}
	if verifyMismatchErr != nil {
		return verifyMismatchErr
	}
	if sourceChangedFiles > 0 {
		return &jsonRefusalError{
			code:   2,
			reason: reasonSourceChanged,
			err:    fmt.Errorf("offload refused source removal for %d modified file(s); kept source(s) untouched", sourceChangedFiles),
		}
	}
	if conflictFiles > 0 {
		return &jsonRefusalError{
			code:   10,
			reason: reasonConflict,
			err:    fmt.Errorf("offload kept %d conflicting source file(s) untouched because the destination holds something else under the same name", conflictFiles),
		}
	}
	if len(skippedLinks) > 0 {
		return &jsonRefusalError{
			code:   2,
			reason: reasonSkippedLinks,
			err:    fmt.Errorf("offload skipped %d reparse point(s)/special file(s) and kept sources untouched", len(skippedLinks)),
		}
	}
	if c := causes.get(); c != nil {
		recordResumeNext("Resolve the error and re-run with --resume to continue offload.")
		return c
	}
	if reclaimPruneErr != nil {
		return reclaimPruneErr
	}
	return fmt.Errorf("offload completed partially: verified %d/%d file(s), deleted %d source(s), kept %d source(s)",
		verifiedFiles, totalScanned, deletedSourceFiles, keptSourceFiles)
}
