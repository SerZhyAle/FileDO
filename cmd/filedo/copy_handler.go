package main

import (
	"context"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"sync/atomic"
	"time"

	"filedo/fsx"
)

// CopyProgress tracks the progress of copy operations.
//
// Every int64 touched through sync/atomic comes first: only the start of an
// allocated struct is guaranteed 64-bit aligned on 32-bit platforms, and
// SkippedFiles and DamagedFiles once sat behind a time.Time, where a 386
// build panicked in atomic.LoadInt64 on the first progress line.
type CopyProgress struct {
	TotalFiles       int64            // Use atomic operations
	ProcessedFiles   int64            // Use atomic operations
	TotalSize        int64            // Use atomic operations
	CopiedSize       int64            // Use atomic operations
	SkippedFiles     int64            // Use atomic operations
	DamagedFiles     int64            // Use atomic operations - files that couldn't be read
	StartTime        time.Time        // Read-only after initialization
	CurrentFile      string           // Protected by CurrentFileMutex
	CurrentFileMutex sync.RWMutex     // Mutex for CurrentFile access
	TotalsKnown      bool             // The totals were counted before copying (--precount); read-only after
	jobVerb          string           // the verb the `progress` event names (FILEDO-0412)
	jobSource        string           // the tree whose totals the walk does not know yet; empty when they are known
	job              *copyJobProgress // opened on the first step; nil without an events file
	host             *copyHost
}

// stepJob hands the counts to the `progress` event. The done counts of this
// engine include the skipped files, so none are reported apart.
func (p *CopyProgress) stepJob(final bool) {
	if p.openJob() == nil {
		return
	}
	counts := func() copyJobCounts {
		return copyJobCounts{
			done: p.GetProcessedFiles(), doneBytes: p.GetCopiedSize(),
			total: p.GetTotalFiles(), totalBytes: p.GetTotalSize(),
		}
	}
	if final {
		p.job.Finish(counts())
	} else {
		p.job.Step(counts, p.TotalsKnown)
	}
}

// countsText is the "how far along" part of a progress line. With counted
// totals it is done/total; without them the totals are only what the walk has
// found so far, and the line says so instead of passing them off as the end.
func (p *CopyProgress) countsText(doneFiles, doneBytes int64) string {
	const mb = 1024 * 1024
	text := fmt.Sprintf("%d/%d files, %.1f/%.1f MB", doneFiles, p.GetTotalFiles(),
		float64(doneBytes)/mb, float64(p.GetTotalSize())/mb)
	if !p.TotalsKnown {
		text += " found so far"
	}
	return text
}

// etaText is the time left. Without counted totals there is no honest
// estimate - the walk has not seen the rest of the tree - so it says so.
func (p *CopyProgress) etaText(doneBytes int64) string {
	if !p.TotalsKnown {
		return "unknown"
	}
	if doneBytes <= 0 {
		return "unknown"
	}
	remaining := p.GetTotalSize() - doneBytes
	if remaining <= 0 {
		return formatETA(0)
	}
	speed := float64(doneBytes) / time.Since(p.StartTime).Seconds() // bytes per second
	return formatETA(time.Duration(float64(remaining)/speed) * time.Second)
}

// FileOperationTimeout bounds one look at a path (a stat) on a share or a
// failing disk that does not answer. It is never a limit on how long a file
// may take to copy: that is the no-progress watchdog (COPY-11).
const FileOperationTimeout = 10 * time.Second

// Atomic helper methods for CopyProgress
func (p *CopyProgress) AddTotalFiles(delta int64) {
	atomic.AddInt64(&p.TotalFiles, delta)
}

func (p *CopyProgress) AddTotalSize(delta int64) {
	atomic.AddInt64(&p.TotalSize, delta)
}

func (p *CopyProgress) GetTotalFiles() int64 {
	return atomic.LoadInt64(&p.TotalFiles)
}

func (p *CopyProgress) GetTotalSize() int64 {
	return atomic.LoadInt64(&p.TotalSize)
}

func (p *CopyProgress) GetProcessedFiles() int64 {
	return atomic.LoadInt64(&p.ProcessedFiles)
}

func (p *CopyProgress) GetCopiedSize() int64 {
	return atomic.LoadInt64(&p.CopiedSize)
}

func (p *CopyProgress) GetSkippedFiles() int64 {
	return atomic.LoadInt64(&p.SkippedFiles)
}

func (p *CopyProgress) SetCurrentFile(filename string) {
	p.CurrentFileMutex.Lock()
	defer p.CurrentFileMutex.Unlock()
	p.CurrentFile = filename
}

func (p *CopyProgress) GetCurrentFile() string {
	p.CurrentFileMutex.RLock()
	defer p.CurrentFileMutex.RUnlock()
	return p.CurrentFile
}

// statWithTimeout performs os.Stat with timeout
func statWithTimeout(path string, timeout time.Duration) (os.FileInfo, error) {
	type statResult struct {
		info os.FileInfo
		err  error
	}

	ch := make(chan statResult, 1)
	go func() {
		info, err := os.Stat(path)
		ch <- statResult{info, err}
	}()

	ctx, cancel := context.WithTimeout(context.Background(), timeout)
	defer cancel()

	select {
	case result := <-ch:
		return result.info, result.err
	case <-ctx.Done():
		return nil, fmt.Errorf("%s: %w after %v", path, errStatTimeout, timeout)
	}
}

// handleCopyCommand - regular copy with damaged disk protection (the target
// verbs' `copy`: folder, device, network and file).
func handleCopyCommand(args []string) error {
	defer allowShadowRead()()
	if len(args) < 3 {
		return exitClassf(10, "copy command requires source and target paths")
	}

	sourcePath := args[1]
	targetPath := args[2]
	if err := refuseCopyPaths("copy", sourcePath, targetPath); err != nil {
		return err
	}
	if copyConflictPolicy != ConflictDefault && copyConflictPolicy != ConflictKeep {
		return runCopyWithPolicy("copy", sourcePath, targetPath, copyConflictPolicy, copyAllowPermanent)
	}

	sourceInfo, err := os.Stat(sourcePath)
	if err != nil {
		return preRunError(fmt.Errorf("source path is not accessible: %s: %w", sourcePath, err))
	}

	notef("Starting copy with damaged disk protection from %s to %s\n", sourcePath, targetPath)

	damagedHandler, err := NewDamagedDiskHandler()
	if err != nil {
		fmt.Printf("Warning: %v - damaged files are skipped for this run only.\n", err)
	}
	defer func() {
		damagedHandler.PrintSummary()
		damagedHandler.Close()
	}()

	if sourceInfo.IsDir() {
		return copyTree("copy", sourcePath, targetPath, damagedHandler)
	}
	return copyFile("copy", sourcePath, targetPath, damagedHandler)
}

// handleCopyCommandNoDamage - regular copy without damaged disk protection (for normal operation)
func handleCopyCommandNoDamage(args []string) error {
	if len(args) < 3 {
		return exitClassf(10, "copy command requires source and target paths")
	}

	sourcePath := args[1]
	targetPath := args[2]
	if err := refuseCopyPaths("copy", sourcePath, targetPath); err != nil {
		return err
	}
	if copyConflictPolicy != ConflictDefault && copyConflictPolicy != ConflictKeep {
		return runCopyWithPolicy("copy", sourcePath, targetPath, copyConflictPolicy, copyAllowPermanent)
	}

	sourceInfo, err := os.Stat(sourcePath)
	if err != nil {
		return preRunError(fmt.Errorf("source path is not accessible: %s: %w", sourcePath, err))
	}

	notef("Starting regular copy from %s to %s\n", sourcePath, targetPath)

	if sourceInfo.IsDir() {
		if isTurboMode() {
			cfg := NewMaxPerformanceConfig()
			cfg.MaxConcurrentFiles = workersForPaths(WorkloadCPURead, sourcePath, targetPath)
			cfg.MaxBufferSize = copyBufferCap()
			return copyWithSafeFallback("copy", sourcePath, targetPath, cfg)
		}
		return copyDirectory(sourcePath, targetPath)
	}
	return copyFile("copy", sourcePath, targetPath, nil)
}

// copyPrecountFlag asks a copy to count the whole tree before the first file
// is copied. The same word `check` takes for the same trade, which is why it
// is read by the copy dispatch alone and never stripped as a global flag.
const copyPrecountFlag = "--precount"
const copyResumeFlag = "--resume"
const copyResetFlag = "--reset"
const copyReplaceFlag = "--replace"
const copyReplaceWord = "replace"
const copyRenameFlag = "--rename"
const copyRenameWord = "rename"
const copyPermanentFlag = "--permanent"
const copyNoUndoFlag = "--no-undo"
const copyKeepEmptyDirsFlag = "--keep-empty-dirs"
const copyNoKeepEmptyDirsFlag = "--no-keep-empty-dirs"
const copyExcludeDirFlag = "--exclude-dir"
const copyExcludeFileFlag = "--exclude-file"
const copyKeepDirFlag = "--keep-dir"
const copyKeepTreeFlag = "--keep-tree"
const copyBaseRootFlag = "--base-root"
const copyIntoFlag = "--into"
const copyToFlag = "--to"

type copyTargetMode int

const (
	copyTargetAuto copyTargetMode = iota
	copyTargetInto
	copyTargetExact
)

func parseCopyTargetFlagValue(key, inlineVal string, hasEq bool) (enabled bool, explicitDst string, err error) {
	if !hasEq {
		return true, "", nil
	}
	if strings.TrimSpace(inlineVal) == "" {
		return false, "", exitClassf(10, "%s requires a path when '=' is used", key)
	}
	if strings.EqualFold(inlineVal, "true") {
		return true, "", nil
	}
	if strings.EqualFold(inlineVal, "false") {
		return false, "", nil
	}
	return true, inlineVal, nil
}

func isCopyValueOption(key string) bool {
	switch key {
	case copyExcludeDirFlag, "-exclude-dir",
		copyExcludeFileFlag, "-exclude-file",
		copyKeepDirFlag, "-keep-dir",
		copyBaseRootFlag, "-base-root",
		"--on-conflict", "-on-conflict",
		itemsFromFlag, "-items-from",
		mapFromFlag, mapPairsFromFlag,
		"--plan-out", "-plan-out":
		return true
	}
	return false
}

// extractCopyTargetMode strips --into / --to from copy arguments while keeping
// value-taking options and everything after -- untouched. When an inline
// destination (--into=<path> / --to=<path>) is given, it is inserted at the
// end of the leading positional paths.
func extractCopyTargetMode(verb string, rest []string) (filtered []string, mode copyTargetMode, explicitDst string, err error) {
	_ = verb
	filtered = make([]string, 0, len(rest)+1)
	endOpts := false
	for i := 0; i < len(rest); i++ {
		arg := rest[i]
		if !endOpts && arg == "--" {
			endOpts = true
			filtered = append(filtered, arg)
			continue
		}
		if !endOpts {
			key, inlineVal, hasEq := splitFlagToken(arg)
			if isCopyValueOption(key) {
				filtered = append(filtered, arg)
				if !hasEq && i+1 < len(rest) {
					i++
					filtered = append(filtered, rest[i])
				}
				continue
			}
			switch key {
			case copyIntoFlag, "-into":
				on, val, perr := parseCopyTargetFlagValue(key, inlineVal, hasEq)
				if perr != nil {
					return nil, copyTargetAuto, "", perr
				}
				if on {
					if mode == copyTargetExact {
						return nil, copyTargetAuto, "", exitClassf(10, "--into and --to cannot be combined; use --into for a destination folder or --to for an exact target path")
					}
					if val != "" {
						if explicitDst != "" {
							return nil, copyTargetAuto, "", exitClassf(10, "%s may specify a destination path only once", key)
						}
						explicitDst = val
					}
					mode = copyTargetInto
				}
				continue
			case copyToFlag, "-to":
				on, val, perr := parseCopyTargetFlagValue(key, inlineVal, hasEq)
				if perr != nil {
					return nil, copyTargetAuto, "", perr
				}
				if on {
					if mode == copyTargetInto {
						return nil, copyTargetAuto, "", exitClassf(10, "--into and --to cannot be combined; use --into for a destination folder or --to for an exact target path")
					}
					if val != "" {
						if explicitDst != "" {
							return nil, copyTargetAuto, "", exitClassf(10, "%s may specify a destination path only once", key)
						}
						explicitDst = val
					}
					mode = copyTargetExact
				}
				continue
			}
		}
		filtered = append(filtered, arg)
	}
	if explicitDst != "" {
		pos, extras := splitCopyPositionals(filtered)
		out := make([]string, 0, len(filtered)+1)
		out = append(out, pos...)
		out = append(out, explicitDst)
		out = append(out, extras...)
		filtered = out
	}
	return filtered, mode, explicitDst, nil
}

func validateCopyExactTarget(verb string, sources []string, listUsed bool, dst string) error {
	if listUsed || len(sources) != 1 {
		return exitClassf(10, "%s --to takes a single source; use --into for a destination folder", verb)
	}
	if fsx.HasMask(sources[0]) {
		return exitClassf(10, "%s --to does not take wildcard patterns; use --into for a destination folder", verb)
	}
	if strings.HasSuffix(dst, `\`) || strings.HasSuffix(dst, "/") {
		return exitClassf(10, "%s --to takes an exact target path, not a folder; use --into for a destination folder", verb)
	}
	if mcpIsDevice(strings.ReplaceAll(dst, "/", `\`)) {
		return exitClassf(10, "%s --to takes an exact target path, not a drive; use --into for a destination folder", verb)
	}
	if info, err := os.Stat(dst); err == nil && info.IsDir() {
		return exitClassf(10, "%s --to: %s is an existing folder; use --into to put the source into it", verb, dst)
	}
	return nil
}

func resolveCopyIntoSingleTarget(verb, src, dst string) (string, error) {
	if info, err := os.Stat(dst); err == nil && !info.IsDir() {
		return "", exitClassf(10, "%s --into: %s is a file; give a folder for --into or use --to for an exact file path", verb, dst)
	}
	if si, err := os.Stat(src); err == nil && si.IsDir() {
		cleanSrc := filepath.Clean(src)
		base := filepath.Base(cleanSrc)
		if base == "" || base == "." || base == string(filepath.Separator) || filepath.VolumeName(cleanSrc)+string(filepath.Separator) == cleanSrc {
			return "", exitClassf(10, "%s --into: a drive root cannot be copied as a folder into another; copy it without --into", verb)
		}
		return filepath.Join(dst, base), nil
	}
	if !strings.HasSuffix(dst, `\`) && !strings.HasSuffix(dst, "/") {
		return dst + `\`, nil
	}
	return dst, nil
}

// copyPrecount is --precount for the copy command being run. It is assigned,
// not accumulated, at every copy dispatch, so one line of a .lst batch file
// cannot hand it on to the next.
var copyPrecount bool

// copyResume is --resume for the copy command being run. Like copyPrecount,
// it is assigned per dispatch and never leaks across lines of a .lst batch.
var copyResume bool

// copyReset is --reset for the copy command being run.
var copyReset bool

// copyReplace is replace/--replace for the copy command being run (FILEDO-0299).
var copyReplace bool

// copyConflictPolicy is --on-conflict (or replace/rename shorthand) for the
// copy command being run (FILEDO-0323). Reset on every copy dispatch and every
// batch line so one line cannot leak into the next.
var copyConflictPolicy ConflictPolicy

// copyAllowPermanent allows copy .. replace to proceed permanently when the
// destination volume has no Recycle Bin or exceeds its limit.
var copyAllowPermanent bool

// copySkipEmptyDirs is true when --no-keep-empty-dirs (or --keep-empty-dirs=false)
// was passed for the copy command being run (FILEDO-0359). Zero value is false
// so empty subfolders are kept by default across all copy paths.
var copySkipEmptyDirs bool

// copyExcludes holds the validated --exclude-dir and --exclude-file patterns
// for the copy command being run (FILEDO-0359). Reset on every copy dispatch.
var copyExcludes *copyExcludeFilter

// copyKeepTree is --keep-tree for the copy command being run (FILEDO-0751):
// a many-source copy recreates each item's path relative to the base root
// under the destination instead of flattening every item into it. Opt-in per
// run, defaulting to off, so leaving it out copies exactly as today.
var copyKeepTree bool

// copyBaseRoot is --base-root <dir> for the copy command being run
// (FILEDO-0751): the root the kept relative paths are measured from. Empty
// means the engine infers the longest common parent of the sources; sources
// spanning several roots without an explicit base are refused.
var copyBaseRoot string

// parseCopyFlags parses and strictly validates trailing copy options so
// unknown or unsupported flags refuse up front instead of executing silently.
func parseCopyFlags(verb string, rest []string) error {
	copyPrecount = false
	copyResume = activeResume().Resume
	copyReset = activeResume().Reset
	copyReplace = false
	copyConflictPolicy = ConflictDefault
	copyAllowPermanent = false
	copySkipEmptyDirs = false
	copyKeepFolderDates = false
	copyExcludes = nil
	copyKeepTree = false
	copyBaseRoot = ""

	var filter *copyExcludeFilter
	var targetMode copyTargetMode
	ensureFilter := func() *copyExcludeFilter {
		if filter == nil {
			filter = newCopyExcludeFilter()
		}
		return filter
	}

	for i := 0; i < len(rest); i++ {
		arg := rest[i]
		if isFlag, _, _ := isConflictFlagToken(arg); isFlag {
			p, perr := consumeConflictFlag(rest, &i)
			if perr != nil {
				return perr
			}
			merged, merr := mergeConflictPolicy(copyConflictPolicy, p, arg)
			if merr != nil {
				return merr
			}
			copyConflictPolicy = merged
			continue
		}
		key, inlineVal, hasEq := splitFlagToken(arg)
		switch key {
		case copyPrecountFlag, "-precount":
			if hasEq {
				b, berr := parseBoolFlagValue(key, inlineVal, hasEq)
				if berr != nil {
					return berr
				}
				copyPrecount = b
			} else {
				copyPrecount = true
			}
		case copyResumeFlag:
			if hasEq {
				return exitClassf(10, "unknown option %q for %s (supported: --precount, --resume, --reset, --keep-empty-dirs, --no-keep-empty-dirs, --keep-folder-dates, --keep-tree [--base-root <dir>], --exclude-dir <name>, --exclude-file <glob>, --keep-dir <glob>, --on-conflict <%s>, --replace, --rename, --permanent, --dry-run, --plan-out <path>, --json)", arg, verb, conflictPoliciesHelp)
			}
			copyResume = true
		case copyResetFlag:
			if hasEq {
				return exitClassf(10, "unknown option %q for %s (supported: --precount, --resume, --reset, --keep-empty-dirs, --no-keep-empty-dirs, --keep-folder-dates, --keep-tree [--base-root <dir>], --exclude-dir <name>, --exclude-file <glob>, --keep-dir <glob>, --on-conflict <%s>, --replace, --rename, --permanent, --dry-run, --plan-out <path>, --json)", arg, verb, conflictPoliciesHelp)
			}
			copyReset = true
		case copyReplaceFlag, copyReplaceWord:
			if hasEq {
				return exitClassf(10, "unknown option %q for %s (supported: --precount, --resume, --reset, --keep-empty-dirs, --no-keep-empty-dirs, --keep-folder-dates, --keep-tree [--base-root <dir>], --exclude-dir <name>, --exclude-file <glob>, --keep-dir <glob>, --on-conflict <%s>, --replace, --rename, --permanent, --dry-run, --plan-out <path>, --json)", arg, verb, conflictPoliciesHelp)
			}
			merged, merr := mergeConflictPolicy(copyConflictPolicy, ConflictReplace, arg)
			if merr != nil {
				return merr
			}
			copyConflictPolicy = merged
		case copyRenameFlag, copyRenameWord:
			if hasEq {
				return exitClassf(10, "unknown option %q for %s (supported: --precount, --resume, --reset, --keep-empty-dirs, --no-keep-empty-dirs, --keep-folder-dates, --keep-tree [--base-root <dir>], --exclude-dir <name>, --exclude-file <glob>, --keep-dir <glob>, --on-conflict <%s>, --replace, --rename, --permanent, --dry-run, --plan-out <path>, --json)", arg, verb, conflictPoliciesHelp)
			}
			merged, merr := mergeConflictPolicy(copyConflictPolicy, ConflictRename, arg)
			if merr != nil {
				return merr
			}
			copyConflictPolicy = merged
		case copyPermanentFlag, copyNoUndoFlag:
			if hasEq {
				return exitClassf(10, "unknown option %q for %s (supported: --precount, --resume, --reset, --keep-empty-dirs, --no-keep-empty-dirs, --keep-folder-dates, --keep-tree [--base-root <dir>], --exclude-dir <name>, --exclude-file <glob>, --keep-dir <glob>, --on-conflict <%s>, --replace, --rename, --permanent, --dry-run, --plan-out <path>, --json)", arg, verb, conflictPoliciesHelp)
			}
			copyAllowPermanent = true
		case copyKeepFolderDatesFlag, "-keep-folder-dates":
			b, berr := parseBoolFlagValue(key, inlineVal, hasEq)
			if berr != nil {
				return berr
			}
			copyKeepFolderDates = b
		case copyKeepTreeFlag, "-keep-tree":
			b, berr := parseBoolFlagValue(key, inlineVal, hasEq)
			if berr != nil {
				return berr
			}
			copyKeepTree = b
		case copyBaseRootFlag, "-base-root":
			v, verr := consumeFlagValue(rest, &i, copyBaseRootFlag, inlineVal, hasEq)
			if verr != nil {
				return verr
			}
			copyBaseRoot = v
		case copyKeepEmptyDirsFlag, "-keep-empty-dirs":
			b, berr := parseBoolFlagValue(key, inlineVal, hasEq)
			if berr != nil {
				return berr
			}
			copySkipEmptyDirs = !b
		case copyNoKeepEmptyDirsFlag, "-no-keep-empty-dirs":
			b, berr := parseBoolFlagValue(key, inlineVal, hasEq)
			if berr != nil {
				return berr
			}
			copySkipEmptyDirs = b
		case copyExcludeDirFlag, "-exclude-dir":
			v, verr := consumeFlagValue(rest, &i, copyExcludeDirFlag, inlineVal, hasEq)
			if verr != nil {
				return verr
			}
			if aerr := ensureFilter().addDir(copyExcludeDirFlag, v); aerr != nil {
				return aerr
			}
		case copyExcludeFileFlag, "-exclude-file":
			v, verr := consumeFlagValue(rest, &i, copyExcludeFileFlag, inlineVal, hasEq)
			if verr != nil {
				return verr
			}
			if aerr := ensureFilter().addFile(copyExcludeFileFlag, v); aerr != nil {
				return aerr
			}
		case copyKeepDirFlag, "-keep-dir":
			v, verr := consumeFlagValue(rest, &i, copyKeepDirFlag, inlineVal, hasEq)
			if verr != nil {
				return verr
			}
			if aerr := ensureFilter().addKeepDir(copyKeepDirFlag, v); aerr != nil {
				return aerr
			}
		case copyIntoFlag, "-into":
			on, _, perr := parseCopyTargetFlagValue(key, inlineVal, hasEq)
			if perr != nil {
				return perr
			}
			if on {
				if targetMode == copyTargetExact {
					return exitClassf(10, "--into and --to cannot be combined; use --into for a destination folder or --to for an exact target path")
				}
				targetMode = copyTargetInto
			}
		case copyToFlag, "-to":
			on, _, perr := parseCopyTargetFlagValue(key, inlineVal, hasEq)
			if perr != nil {
				return perr
			}
			if on {
				if targetMode == copyTargetInto {
					return exitClassf(10, "--into and --to cannot be combined; use --into for a destination folder or --to for an exact target path")
				}
				targetMode = copyTargetExact
			}
		case "nohist", "no_history":
		default:
			return exitClassf(10, "unknown option %q for %s (supported: --into, --to, --precount, --resume, --reset, --keep-empty-dirs, --no-keep-empty-dirs, --keep-folder-dates, --keep-tree [--base-root <dir>], --exclude-dir <name>, --exclude-file <glob>, --keep-dir <glob>, --on-conflict <%s>, --replace, --rename, --permanent, --dry-run, --plan-out <path>, --json)", arg, verb, conflictPoliciesHelp)
		}
	}
	if filter != nil && !filter.empty() {
		copyExcludes = filter
	}
	if copyBaseRoot != "" && !copyKeepTree {
		return exitClassf(10, "%s --base-root needs --keep-tree", verb)
	}
	copyReplace = copyConflictPolicy == ConflictReplace
	if copyAllowPermanent {
		if aerr := refuseAtomicWithPermanent(verb); aerr != nil {
			return aerr
		}
	} else if envNoRecycle() {
		copyAllowPermanent = true
	}
	return nil
}

// copyWalk is the tree walk every plain copy makes. It is a variable so a test
// can count the walks, which is the claim copyTree exists to keep.
var copyWalk = fsx.Walk

// recordProducedCopyHash emits data.sha256, data.algorithm and data.sizeBytes
// for a single file copied with --verified (FILEDO-1736, matching FILEDO-1735).
func recordProducedCopyHash(shaHex string, sizeBytes int64) {
	runSetData(map[string]interface{}{
		"sha256":    shaHex,
		"algorithm": "sha256",
		"sizeBytes": sizeBytes,
	})
}

// plainCopyRun is one plain copy: its progress line, its counts, its stop
// and, when damage handling is on, the skip list.
type plainCopyRun struct {
	sourceRoot string // the folder a tree copy reads
	targetRoot string // the folder a tree copy writes
	// cloneAsked and cloneVolume keep the one answer of sameCloneVolume.
	cloneAsked  bool
	cloneVolume bool
	singleFile  bool
	lastHash    string
	lastSize    int64
	progress    *CopyProgress
	stats       *copyRunStats
	ctx         context.Context
	handler     *InterruptHandler
	damaged     *DamagedDiskHandler
	undo        *copyUndoRecorder
	host        *copyHost
}

func newPlainCopyRun(verb string, damaged *DamagedDiskHandler) *plainCopyRun {
	return newPlainCopyRunWithHost(verb, damaged, nil)
}

func newPlainCopyRunWithHost(verb string, damaged *DamagedDiskHandler, host *copyHost) *plainCopyRun {
	if host.copyFlags().Resume {
		sweepExpiredCopyResumeStates()
	}
	r := &plainCopyRun{
		progress: &CopyProgress{StartTime: time.Now(), jobVerb: verb, host: host},
		stats:    newCopyRunStatsWithHost(verb, host),
		ctx:      host.context(),
		handler:  host.interruptHandler(),
		damaged:  damaged,
		host:     host,
	}
	return r
}

// plainCopySkipsFlush says small files of this run go through CopyFileExW
// without a per-file FlushFileBuffers (FILEDO-0661, FILEDO-0922). An undo
// journal does not stop it: the recorder hashes the target when the copy
// hands it no hash. The verbs that promise speed do the same: with the flush
// they were slower than copy, and their large files were never flushed on an
// NVMe drive (FILEDO-0924). Atomic runs, move and the other copy verbs keep
// the flushed partial-file path.
func plainCopySkipsFlush(verb string) bool {
	return plainCopySkipsFlushForHost(verb, nil)
}

func plainCopySkipsFlushForHost(verb string, host *copyHost) bool {
	switch verb {
	case "copy", "fastcopy", "maxcopy":
		return !host.isAtomic()
	}
	return false
}

// clones says this file may be cloned. The volumes are asked once per run, at
// the first file large enough to gain from it.
func (r *plainCopyRun) clones(path, target string, size int64) bool {
	if size <= cloneCopyMinSize || !plainCopySkipsFlushForHost(r.stats.verb, r.host) {
		return false
	}
	if !r.cloneAsked {
		if r.sourceRoot != "" {
			path = r.sourceRoot
		}
		if r.targetRoot != "" {
			target = r.targetRoot
		}
		r.cloneAsked, r.cloneVolume = true, sameCloneVolumeWithKnobs(path, target, r.host.benchKnobs() != nil)
	}
	return r.cloneVolume
}

// copyOne copies one source file of a plain copy and counts the outcome.
func (r *plainCopyRun) copyOne(path, target string, info os.FileInfo) {
	progress := r.progress
	if !info.Mode().IsRegular() {
		if info.Mode()&os.ModeSymlink == 0 {
			r.stats.recordSpecial(path)
			return
		}
		ti, err := os.Stat(path)
		if err != nil {
			atomic.AddInt64(&progress.ProcessedFiles, 1)
			r.stats.recordFailure(path, fmt.Errorf("cannot follow the link: %w", err))
			r.listUncopied(path, 0, "failed")
			return
		}
		if !ti.Mode().IsRegular() {
			r.stats.recordSpecial(path)
			return
		}
		info = ti
	}
	if isPartialName(info.Name()) {
		r.stats.recordPartialSource(path)
		return
	}
	if r.damaged != nil && r.damaged.ShouldSkip(path, info) {
		atomic.AddInt64(&progress.ProcessedFiles, 1)
		atomic.AddInt64(&progress.SkippedFiles, 1)
		r.stats.recordDamagedSkip(path, r.damaged.SkipListPath())
		r.listUncopied(path, info.Size(), "skipped")
		return
	}

	flags := r.host.copyFlags()
	v, verr := skipDecision(info, target)
	if !r.stats.admit(v, path, target, verr) {
		if flags.Resume && v == skipAlreadyCopied {
			cleanupCompletedCopyResume(path, target)
		}
		currentFile := atomic.AddInt64(&progress.ProcessedFiles, 1)
		atomic.AddInt64(&progress.SkippedFiles, 1)
		currentSize := atomic.AddInt64(&progress.CopiedSize, info.Size())
		state := "skipped"
		if jsonRefusalReason(verr) == reasonProtectedTarget {
			state = "failed"
		}
		r.listUncopied(path, info.Size(), state)
		if v == skipAlreadyCopied {
			r.host.printf("Skipped: %s [%s, ETA: %s] - already at the target (same size and time)\n",
				path, progress.countsText(currentFile, currentSize), progress.etaText(currentSize))
		}
		return
	}

	if flags.SkipEmptyDirs {
		if err := r.undo.mkdirLike(filepath.Dir(target), filepath.Dir(path), r.sourceRoot); err != nil {
			atomic.AddInt64(&progress.ProcessedFiles, 1)
			r.stats.recordFailure(target, folderMakeError(filepath.Dir(target), err))
			r.listUncopied(path, info.Size(), "failed")
			return
		}
	}

	if v == copyReplaceEmpty {
		r.undo.noteEmptyTarget(target)
	}
	wantHash := r.undo.wantInlineHash(info.Size())
	copiedSize := info.Size()
	var copiedHash string
	onHash := func(written int64, shaHex string) {
		copiedSize = written
		copiedHash = shaHex
	}

	listed, onBytes := r.listCopy(path, info.Size())
	var err error
	if r.damaged != nil {
		err = r.damaged.CopyFileWithDamageHandlingHash(r.ctx, path, target, info, v == copyReplaceEmpty, onBytes, wantHash, onHash, r.handler)
	} else {
		verified := r.host.isVerified()
		err = copyOneFile(r.ctx, path, info, target, fileCopyOptions{
			BufferSize: r.host.scaledBufferSize(1<<20, 16<<20, 256<<10),
			// A no-progress watchdog, never a limit on the total time: a
			// 200 MB file to a 10 MB/s stick takes twenty seconds and is
			// fine; a read that returns nothing for ten is not (COPY-11).
			NoProgress:     NewDamagedDiskConfig().FileTimeout,
			Replace:        v == copyReplaceEmpty,
			OnBytes:        onBytes,
			Handler:        r.handler,
			Resume:         flags.Resume,
			Reset:          flags.Reset,
			OnResumed:      func(int64) { r.stats.recordResumed() },
			Verify:         verified,
			WantHash:       wantHash,
			OnHash:         onHash,
			UseOSCopySmall: plainCopySkipsFlushForHost(r.stats.verb, r.host),
			CloneCopy:      r.clones(path, target, info.Size()),
			Host:           r.host,
			BeforeCommit:   r.host.beforeCommitHook(),
		})
	}
	switch {
	case err == nil:
		listed.end("done", copiedSize)
	case isStopError(err):
		listed.drop()
	default:
		listed.end("failed", info.Size())
	}
	switch {
	case err == nil:
		atomic.AddInt64(&progress.ProcessedFiles, 1)
		atomic.AddInt64(&progress.CopiedSize, info.Size())
		r.stats.recordCopied(info.Size())
		if r.host.isVerified() {
			r.stats.recordVerified()
			if r.singleFile && copiedHash != "" {
				r.lastHash = copiedHash
				r.lastSize = copiedSize
			}
		}
		r.undo.recordCreatedFileWithHash(path, target, copiedSize, info.ModTime(), copiedHash)
		r.host.emitProgress(progress)
	case isStopError(err):
		// A stop is not this file's failure.
	default:
		atomic.AddInt64(&progress.ProcessedFiles, 1)
		var damaged *damagedSourceError
		if errors.As(err, &damaged) {
			atomic.AddInt64(&progress.DamagedFiles, 1)
		}
		r.stats.recordFailure(path, err)
	}
}

// copyTree copies sourcePath into targetPath in one walk of the tree: each
// directory is created and each file copied as the walk reaches it, so the
// first file moves as soon as it is found instead of after a full counting
// pass (SP-0002 item 5). The totals therefore grow while the copy runs, and
// the progress line says so rather than showing an ETA against half a tree.
// --precount buys the exact totals back with one counting walk first.
//
// The walk obeys a stop: it ends at the next entry, and no target is created
// after it (COPY-04).
func copyTree(verb, sourcePath, targetPath string, damaged *DamagedDiskHandler) error {
	return copyTreeWithHost(verb, sourcePath, targetPath, damaged, cliCopyHost())
}

func copyTreeWithHost(verb, sourcePath, targetPath string, damaged *DamagedDiskHandler, host *copyHost) error {
	if host.isAtomic() {
		if perr := preflightAtomicPlainCopy(verb, sourcePath, targetPath); perr != nil {
			recordAtomicPreflightFailure(sourcePath, perr)
			return perr
		}
	}
	flags := host.copyFlags()
	run := newPlainCopyRunWithHost(verb, damaged, host)
	run.sourceRoot = sourcePath
	run.targetRoot = targetPath
	run.undo = newCopyUndoRecorderWithHost(verb, sourcePath, targetPath, flags.AllowPermanent, host)
	progress := run.progress

	if flags.Precount {
		host.notef("Counting files first (--precount)..\n")
		if err := countTreeWithHost(sourcePath, progress, host); err != nil {
			return fmt.Errorf("error scanning directory: %w", err)
		}
		progress.TotalsKnown = true
		host.notef("Found %d files, total size: %.2f MB\n",
			progress.GetTotalFiles(), float64(progress.GetTotalSize())/(1024*1024))
	} else {
		progress.jobSource = sourcePath
		host.notef("Copying while the tree is walked - totals grow as files are found (--precount counts them first).\n")
	}

	var collisions caseCollisionIndex
	copyErr := copyTreeWalk(sourcePath, func(path string, info os.FileInfo, err error) error {
		if run.ctx.Err() != nil {
			return filepath.SkipAll
		}
		if err != nil {
			run.stats.recordFailure(path, fmt.Errorf("cannot read: %w", err))
			if host.isAtomic() {
				return filepath.SkipAll
			}
			return nil
		}

		// For broken sources, handle cases where info might be corrupted
		if info == nil {
			timeoutInfo, statErr := statWithTimeout(path, FileOperationTimeout)
			if statErr != nil {
				run.stats.recordFailure(path, statErr)
				if host.isAtomic() {
					return filepath.SkipAll
				}
				return nil
			}
			info = timeoutInfo
		}

		relPath, err := fsx.Rel(sourcePath, path)
		if err != nil {
			run.stats.recordFailure(path, err)
			return nil
		}

		if info.IsDir() {
			if _, excluded := run.stats.excludes.matchDir(path, info.Name(), relPath); excluded {
				return filepath.SkipDir
			}
		} else {
			if _, excluded := run.stats.excludes.matchFile(path, info.Name(), relPath); excluded {
				return nil
			}
		}

		if winner, lost := collisions.winner(path); lost {
			run.stats.recordCollision(path, winner)
			if info.IsDir() {
				return filepath.SkipDir
			}
			return nil
		}

		targetFilePath := fsx.Under(targetPath, relPath)

		if info.IsDir() {
			if !flags.SkipEmptyDirs {
				if err := run.undo.mkdirFor(targetFilePath, path, sourcePath, info); err != nil {
					run.stats.recordFailure(targetFilePath, folderMakeError(targetFilePath, err))
					if host.isAtomic() {
						return filepath.SkipAll
					}
					return filepath.SkipDir
				}
			}
			collisions.scanDir(path)
			return nil
		}

		if !progress.TotalsKnown {
			progress.AddTotalFiles(1)
			progress.AddTotalSize(info.Size())
		}
		progress.SetCurrentFile(path)
		run.copyOne(path, targetFilePath, info)
		if host.isAtomic() && run.stats.failed.Load() > 0 {
			return filepath.SkipAll
		}
		return nil
	})
	if copyErr != nil && !isStopError(copyErr) {
		run.stats.recordFailure(sourcePath, copyErr)
	}

	copied := run.stats.copied.Load()
	if (copied > 0 || run.undo.createdDirCount() > 0) && (!host.isAtomic() || (run.stats.failed.Load() == 0 && !host.stopRequested())) {
		artDst := targetPath
		if abs, aerr := fsx.Abs(targetPath); aerr == nil {
			artDst = abs
		}
		host.recordArtifact("destination", artDst)
	}
	undoStatus := "completed"
	if host.stopRequested() {
		undoStatus = "stopped"
	} else if run.stats.failed.Load() > 0 {
		if copied > 0 {
			undoStatus = "partial"
		} else {
			undoStatus = "failed"
		}
	}
	progress.stepJob(true)
	finishErr := run.stats.finish()
	run.undo.finish(undoStatus, copied)
	host.printf("\nCopy finished: %d files, %.2f MB in %v\n",
		progress.GetProcessedFiles(), float64(progress.GetCopiedSize())/(1024*1024),
		time.Since(progress.StartTime).Round(time.Millisecond))
	return finishErr
}

// countTree is the counting walk --precount asks for. It records nothing but
// the totals: a path it cannot read is reported once, by the copying walk
// that follows, not twice.
func countTree(sourcePath string, progress *CopyProgress) error {
	return countTreeWithHost(sourcePath, progress, cliCopyHost())
}

func countTreeWithHost(sourcePath string, progress *CopyProgress, host *copyHost) error {
	excludes := host.copyFlags().Excludes
	return copyTreeWalk(sourcePath, func(path string, info os.FileInfo, err error) error {
		if err != nil {
			return nil
		}
		if host.stopRequested() {
			return filepath.SkipAll
		}
		if info == nil {
			timeoutInfo, statErr := statWithTimeout(path, FileOperationTimeout)
			if statErr != nil {
				return nil
			}
			info = timeoutInfo
		}
		rel, _ := fsx.Rel(sourcePath, path)
		if info.IsDir() {
			if excludes.matchesDir(info.Name(), rel) {
				return filepath.SkipDir
			}
			return nil
		}
		if excludes.matchesFile(info.Name(), rel) {
			return nil
		}
		progress.AddTotalFiles(1)
		progress.AddTotalSize(info.Size())
		return nil
	})
}

// copyDirectory copies entire directory structure
func copyDirectory(sourcePath, targetPath string) error {
	return copyTree("copy", sourcePath, targetPath, nil)
}

// copyFile copies a single file. A target that is a folder (existing, or
// spelled with a trailing separator) receives the file under its own name.
func copyFile(verb, sourcePath, targetPath string, damaged *DamagedDiskHandler) error {
	return copyFileWithHost(verb, sourcePath, targetPath, damaged, cliCopyHost())
}

func copyFileWithHost(verb, sourcePath, targetPath string, damaged *DamagedDiskHandler, host *copyHost) error {
	if host.isAtomic() {
		if perr := preflightAtomicPlainCopy(verb, sourcePath, targetPath); perr != nil {
			recordAtomicPreflightFailure(sourcePath, perr)
			return perr
		}
	}
	sourceInfo, err := statWithTimeout(sourcePath, FileOperationTimeout)
	if err != nil {
		return fmt.Errorf("cannot stat source file: %w", err)
	}
	if targetPath, err = singleFileTarget(verb, sourcePath, targetPath); err != nil {
		return err
	}

	flags := host.copyFlags()
	run := newPlainCopyRunWithHost(verb, damaged, host)
	run.singleFile = true
	run.undo = newCopyUndoRecorderWithHost(verb, sourcePath, targetPath, flags.AllowPermanent, host)
	if _, excluded := run.stats.excludes.matchFile(sourcePath, sourceInfo.Name(), sourceInfo.Name()); excluded {
		finishErr := run.stats.finish()
		run.undo.finish("completed", 0)
		host.progressf("\n")
		return finishErr
	}
	run.progress.TotalsKnown = true // one file: the totals are its own size
	run.progress.AddTotalFiles(1)
	run.progress.AddTotalSize(sourceInfo.Size())
	run.progress.SetCurrentFile(sourcePath)

	if err := run.undo.mkdirAll(filepath.Dir(targetPath)); err != nil {
		return fmt.Errorf("error creating target directory: %w", err)
	}
	run.copyOne(sourcePath, targetPath, sourceInfo)
	copied := run.stats.copied.Load()
	if (copied > 0 || run.undo.createdDirCount() > 0) && (!host.isAtomic() || (run.stats.failed.Load() == 0 && !host.stopRequested())) {
		artDst := targetPath
		if abs, aerr := fsx.Abs(targetPath); aerr == nil {
			artDst = abs
		}
		host.recordArtifact("destination", artDst)
		if copied == 1 && host.isVerified() && !host.hasSharedUndo() && run.lastHash != "" {
			host.recordProducedHash(run.lastHash, run.lastSize)
		}
	}
	undoStatus := "completed"
	if host.stopRequested() {
		undoStatus = "stopped"
	} else if run.stats.failed.Load() > 0 {
		if copied > 0 {
			undoStatus = "partial"
		} else {
			undoStatus = "failed"
		}
	}
	run.progress.stepJob(true)
	finishErr := run.stats.finish()
	run.undo.finish(undoStatus, copied)
	host.progressf("\n")
	return finishErr
}

// showProgress displays current copy progress
func showProgress(progress *CopyProgress) {
	processedFiles := progress.GetProcessedFiles()
	copiedSize := progress.GetCopiedSize()
	damagedFiles := atomic.LoadInt64(&progress.DamagedFiles)

	// Get short filename for display
	currentFile := progress.GetCurrentFile()
	if len(currentFile) > 50 {
		parts := strings.Split(currentFile, string(os.PathSeparator))
		if len(parts) > 2 {
			currentFile = "..." + string(os.PathSeparator) + parts[len(parts)-2] + string(os.PathSeparator) + parts[len(parts)-1]
		}
	}

	// Show damaged files count if any
	damagedInfo := ""
	if damagedFiles > 0 {
		damagedInfo = fmt.Sprintf(", %d damaged", damagedFiles)
	}

	progressf("\rCopying: %s [%s, ETA: %s%s]",
		currentFile,
		progress.countsText(processedFiles, copiedSize),
		progress.etaText(copiedSize),
		damagedInfo)
	progress.stepJob(false)
}
