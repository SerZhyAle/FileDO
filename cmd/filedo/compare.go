package main

import (
	"bytes"
	"crypto/sha256"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"sort"
	"strings"
	"sync"
	"sync/atomic"
	"time"

	"filedo/fsx"
)

// fileMeta is one file a compare found. rel is the relative path exactly as
// it is on disk: the map it lives in is keyed case-folded, the way Windows
// matches names, but a delete path built from the folded key missed the file
// or hit another one in a case-sensitive folder (CHK-07).
type fileMeta struct {
	rel  string
	size int64
	mod  time.Time
	link bool // a link, not a file; for a file symlink size and mod are the target's
	// online: the content is not on this disk, so reading it downloads it.
	online bool
}

type diffEntry struct {
	relPath string
	srcSize int64
	dstSize int64
}

type CompareResult struct {
	SourceRoot string
	TargetRoot string

	SourceTotalFiles int64
	SourceTotalSize  int64
	TargetTotalFiles int64
	TargetTotalSize  int64

	OnlySourceFiles int64
	OnlySourceSize  int64
	OnlyTargetFiles int64
	OnlyTargetSize  int64

	SameFiles int64
	SameSize  int64

	DiffFiles      int64
	DiffSourceSize int64
	DiffTargetSize int64

	Diffs      []diffEntry
	OnlySource []fileMeta
	OnlyTarget []fileMeta

	// --by-hash and online-only files (FILEDO-1707): skipOnline leaves them
	// unopened; a pair left out that way is in skippedPairs and on neither
	// the same nor the differing side.
	skipOnline   bool
	online       onlineOnlyTally
	skippedPairs map[string]bool
}

// folderScan is one side of a compare: its files, and what could not be
// read or told apart.
type folderScan struct {
	files      map[string]fileMeta
	count      int64
	total      int64
	errors     []string        // entries that could not be read (CHK-06)
	collisions map[string]bool // keys two names fold onto (CHK-07)
	causes     causeKeeper     // the errors behind the problems, for the exit class (SP-0195)
}

// compareOptions are the flags a compare's delete phase takes.
type compareOptions struct {
	// byHash: a pair is the same file when its content hashes match (and
	// its sizes), whatever the times say.
	byHash bool
	// strict: judge the comparison itself - Passed when both sides hold
	// the same files, Failed when any file is only on one side or differs
	// (SP-0130 R1). Without it the compare stays an act: a difference is
	// information, and the verdict is Done.
	strict bool
	// allowMismatch: delete a pair even when size or time differ.
	allowMismatch bool
	// assumeYes: --yes skips the question before the delete phase, never a
	// safety check (AUD-16-F1).
	assumeYes bool
	// noReport: --no-report leaves no compare_report_*.log in the current folder.
	noReport bool
	// permanent: --permanent / --no-undo deletes permanently without Recycle Bin or undo run.
	permanent bool
	// skipOnline: --skip-online-only, --by-hash does not open online-only files.
	skipOnline bool
	// skippedPairs: the pairs that were not compared; no delete rule takes one.
	skippedPairs map[string]bool
}

// splitCompareArgs takes the flags out of a compare's extra words.
func splitCompareArgs(extra []string) (compareOptions, []string) {
	var opts compareOptions
	var rest []string
	for _, a := range extra {
		switch strings.ToLower(a) {
		case "--by-hash":
			opts.byHash = true
		case skipOnlineOnlyFlag, "-skip-online-only":
			opts.skipOnline = true
		case "--strict":
			opts.strict = true
		case "--allow-mismatch":
			opts.allowMismatch = true
		case "--yes", "-y", "--force", "/y":
			opts.assumeYes = true
		case "--permanent", "--no-undo":
			opts.permanent = true
		case "--no-report":
			opts.noReport = true
		case "nohist", "no_history":
		default:
			rest = append(rest, a)
		}
	}
	return opts, rest
}

func handleCompareCommand(sourcePath, targetPath string, extraArgs ...string) error {
	// Normalize roots
	src := filepath.Clean(sourcePath)
	dst := filepath.Clean(targetPath)

	// Validate
	if info, err := os.Stat(src); err != nil {
		return preRunError(fmt.Errorf("source is not accessible: %s: %w", sourcePath, err))
	} else if dinfo, derr := os.Stat(dst); derr == nil && info.Mode().IsRegular() && dinfo.Mode().IsRegular() {
		return compareTwoFiles(src, dst, info, dinfo, extraArgs)
	} else if !info.IsDir() {
		return exitClassf(10, "source is not a directory: %s", sourcePath)
	}
	if info, err := os.Stat(dst); err != nil {
		return preRunError(fmt.Errorf("target is not accessible: %s: %w", targetPath, err))
	} else if !info.IsDir() {
		return exitClassf(10, "target is not a directory: %s", targetPath)
	}

	// One folder under two spellings - `X` and `x\`, a junction, subst,
	// `\\localhost\D$`, `\\?\` - or one inside the other: every file would
	// match itself and `del source` deleted all of them (CHK-01).
	overlap, err := pathsOverlap(src, dst)
	if err != nil {
		return fmt.Errorf("compare: cannot resolve %q and %q: %w", sourcePath, targetPath, err)
	}
	if overlap {
		return overlapError("compare", sourcePath, targetPath)
	}

	if syncPlanRequested(extraArgs) {
		return handleCompareSyncPlan(src, dst, extraArgs)
	}

	opts, extra := splitCompareArgs(extraArgs)
	deleteMode, sideOnly := "", ""
	if len(extra) > 0 {
		op := strings.ToLower(extra[0])
		if op == "delete" || op == "del" {
			if len(extra) < 2 {
				return exitClassf(10, "DELETE requires a mode: source|target|old|new|small|big")
			}
			deleteMode = strings.ToLower(extra[1])
			if !compareDeleteModes[deleteMode] {
				return exitClassf(10, "invalid delete mode: %s (allowed: source|target|old|new|small|big)", deleteMode)
			}
			if len(extra) >= 3 {
				s := strings.ToLower(extra[2])
				if s != "source" && s != "target" {
					return exitClassf(10, "invalid side qualifier: %s (allowed: source|target)", s)
				}
				sideOnly = s
			}
			if len(extra) > 3 {
				return exitClassf(10, "unexpected option %q for compare", extra[3])
			}
		} else {
			return exitClassf(10, "unknown option %q for compare", extra[0])
		}
	}

	// --strict judges the comparison; a delete phase mutates one side, and
	// a verdict about a snapshot that is about to change is not an answer
	// anyone asked for (SP-0130 R3: the delete phase keeps its own rules).
	if opts.strict && deleteMode != "" {
		return exitClassf(10, "compare: --strict judges the comparison and cannot be combined with a delete phase")
	}
	if deleteMode == "" {
		if aerr := refuseAtomicOnReadOnly("compare", "comparing two folders without delete/del is read-only"); aerr != nil {
			return aerr
		}
		if isDryRun() {
			return refuseDryRunOnReadOnly("compare", "comparing two folders without delete/del is read-only")
		}
		if err := refusePlanOutUnsupported("compare"); err != nil {
			return err
		}
		if scope := activeGuardrails().scope(); scope.MaxFiles > 0 || scope.MaxBytes > 0 {
			return exitClassf(10, "compare without delete/del is read-only and does not support --max-files or --max-bytes")
		}
	} else {
		if err := validatePlanOutForNonCD("compare"); err != nil {
			return err
		}
	}

	start := time.Now()
	notef("🔍 Comparing folders...\n  Source: %s\n  Target: %s\n\n", src, dst)

	// The `progress` event (FILEDO-0412): the walk has no totals until it ends,
	// so the first event says "unknown" and the second reports both sides read.
	jp := startJobProgress("compare", 0, 0)
	srcScan, dstScan := scanComparePair(src, dst)
	res := compareScans(src, dst, srcScan, dstScan)
	scanned, scannedBytes := res.SourceTotalFiles+res.TargetTotalFiles, res.SourceTotalSize+res.TargetTotalSize
	jp.SetTotals(scanned, scannedBytes, !runStopRequested())
	jp.Finish(scanned, scannedBytes)
	if guardTimeBudgetExpired() && !runStopRequested() {
		runNumber("totalSource", res.SourceTotalFiles)
		runNumber("totalTarget", res.TargetTotalFiles)
		return guardBudgetErr(fmt.Sprintf("scanned %d source and %d target file(s)", res.SourceTotalFiles, res.TargetTotalFiles))
	}
	// --by-hash answers on content: equal size alone does not make a pair the
	// same file (FILEDO-1145).
	var hashProblems []string
	if opts.byHash {
		res.skipOnline = opts.skipOnline
		hashProblems = hashSameSizePairs(res, srcScan, dstScan)
		opts.skippedPairs = res.skippedPairs
		if guardTimeBudgetExpired() && !runStopRequested() {
			runNumber("totalSource", res.SourceTotalFiles)
			runNumber("totalTarget", res.TargetTotalFiles)
			return guardBudgetErr("hashed part of the pairs")
		}
	}
	// The counts ride the result event in every mode (SP-0130 R2, published
	// as CLI-EVENT-STREAM rule 16): a program reads the comparison from the
	// channel that exists for it, not from this text.
	runNumber("onlyInSource", res.OnlySourceFiles)
	runNumber("onlyInTarget", res.OnlyTargetFiles)
	runNumber("differentFiles", res.DiffFiles)
	runNumber("sameFiles", res.SameFiles)
	runNumber("totalSource", res.SourceTotalFiles)
	runNumber("totalTarget", res.TargetTotalFiles)

	// Print summary to console (pre-delete snapshot)
	fmt.Printf("Summary:\n")
	fmt.Printf("  Only in source: %d files, %s\n", res.OnlySourceFiles, formatBytesShort(uint64(res.OnlySourceSize)))
	fmt.Printf("  Only in target: %d files, %s\n", res.OnlyTargetFiles, formatBytesShort(uint64(res.OnlyTargetSize)))
	sameBy, diffBy := pairLabels(opts.byHash)
	fmt.Printf("  Present in both (%s): %d files, %s\n", sameBy, res.SameFiles, formatBytesShort(uint64(res.SameSize)))
	if res.DiffFiles > 0 {
		fmt.Printf("  Present in both (%s): %d files, src=%s, dst=%s\n", diffBy, res.DiffFiles, formatBytesShort(uint64(res.DiffSourceSize)), formatBytesShort(uint64(res.DiffTargetSize)))
	} else {
		fmt.Printf("  Present in both (%s): %d files\n", diffBy, res.DiffFiles)
	}
	fmt.Printf("  Total on source: %d files, %s\n", res.SourceTotalFiles, formatBytesShort(uint64(res.SourceTotalSize)))
	fmt.Printf("  Total on target: %d files, %s\n", res.TargetTotalFiles, formatBytesShort(uint64(res.TargetTotalSize)))

	onlineSkipped, onlineEntries := res.online.report()
	if onlineSkipped > 0 {
		runData("onlineOnly", onlineEntries)
		fmt.Printf("  Not compared (online-only): %d pair(s) - neither same nor different, and not deleted\n", len(res.skippedPairs))
	}

	// What could not be read or told apart makes the comparison incomplete:
	// a file under an unreadable folder shows up as "only on the other
	// side", which is not the truth (CHK-06).
	var problems []string
	if onlineSkipped > 0 {
		problems = append(problems, fmt.Sprintf("%d pair(s) were not compared: %d online-only file(s) were not read", len(res.skippedPairs), onlineSkipped))
	}
	if len(hashProblems) > 0 {
		for i, e := range hashProblems {
			runItem("failed", "pair", e)
			if i < 10 {
				fmt.Printf("  %s\n", e)
			}
		}
		problems = append(problems, strings.Join(hashProblems, "; "))
	}
	for _, side := range []struct {
		name string
		scan *folderScan
	}{{"source", srcScan}, {"target", dstScan}} {
		for i, e := range side.scan.errors {
			runItem("failed", side.name, e)
			if i < 10 {
				fmt.Printf("  Could not read (%s): %s\n", side.name, e)
			}
		}
		if n := len(side.scan.errors); n > 0 {
			problems = append(problems, fmt.Sprintf("%d entries on the %s side could not be read", n, side.name))
		}
		if n := len(side.scan.collisions); n > 0 {
			for key := range side.scan.collisions {
				runItem("skipped", key, fmt.Sprintf("name collision on %s side", side.name))
			}
			fmt.Printf("  %d name(s) on the %s side differ only in case - those pairs are not compared or deleted\n", n, side.name)
			problems = append(problems, fmt.Sprintf("%d name(s) on the %s side differ only in case", n, side.name))
		}
	}

	// Optional deletion phase
	if deleteMode != "" {
		delProblems := performDelete(src, dst, deleteMode, sideOnly, opts, srcScan, dstScan)
		problems = append(problems, delProblems...)
	}

	fmt.Printf("\nCompleted in %s\n", formatDuration(time.Since(start)))

	// Write detailed log unless --json or --dry-run was requested (FILEDO-0297: no litter in cwd).
	if !jsonOutputMode && !isDryRun() && !opts.noReport {
		logName := makeCompareLogName()
		if err := writeCompareLog(logName, res, opts.byHash, time.Since(start)); err != nil {
			fmt.Printf("Warning: cannot write log file: %v\n", err)
		} else {
			fmt.Printf("Log saved to %s\n", logName)
			if abs, aerr := fsx.Abs(logName); aerr == nil {
				runReportFile(abs)
			} else {
				runReportFile(logName)
			}
		}
	}

	if len(problems) > 0 && !runStopRequested() {
		// The class comes from the errors behind the problems, not from the
		// sentence: an unreadable folder is 11 or 12, an unanswered delete 10.
		var causes causeKeeper
		causes.keep(srcScan.causes.get())
		causes.keep(dstScan.causes.get())
		if jrReason := jsonRefusalReason(causes.get()); jrReason != "" {
			return &jsonRefusalError{
				code:   failureExitCode(causes.get()),
				reason: jrReason,
				err:    fmt.Errorf("compare: %s", strings.Join(problems, "; ")),
			}
		}
		return causes.classify(fmt.Errorf("compare could not verify everything: %s", strings.Join(problems, "; ")))
	}
	// SP-0130: with --strict the comparison itself is the verdict. The
	// scans' unreadable entries have already ended the run Not proven
	// above, and a stopped scan judges nothing.
	if opts.strict {
		if runStopRequested() {
			return nil
		}
		return judgeCompareStrict(opts, res, srcScan, dstScan)
	}
	return nil
}

// compareStrictRequested reports whether the extra words ask for the judging
// mode. dispatch reads it before the run opens - a strict compare ends
// Passed or Failed, and only a run opened as a judge can - and
// splitCompareArgs reads the same word again to keep it out of the delete
// phase's arguments.
func compareStrictRequested(extra []string) bool {
	for _, a := range extra {
		if strings.EqualFold(a, "--strict") {
			return true
		}
	}
	return false
}

// judgeCompareStrict is --strict's verdict side (SP-0130 R1). A pair is the
// same file when its size and modification time match - the rule the delete
// phase applies - or, with --by-hash, when its content hashes the same,
// whatever the times say (hashSameSizePairs has judged that already). A file only on one side differs, and the numbers
// the result carries are this mode's comparison, so the verdict is the
// numbers' own answer. The scans' unreadable entries were handled by the
// caller, and so were the pairs that could not be hashed.
func judgeCompareStrict(opts compareOptions, res *CompareResult, srcScan, dstScan *folderScan) error {
	var samePairs, diffPairs int64
	var diffNames []string
	if opts.byHash {
		// hashSameSizePairs already judged every pair by content, and a pair
		// it could not read ended the run before this point.
		samePairs, diffPairs = res.SameFiles, res.DiffFiles
		for _, d := range res.Diffs {
			diffNames = append(diffNames, d.relPath)
		}
	} else {
		for key, s := range srcScan.files {
			d, ok := dstScan.files[key]
			if !ok {
				continue // only on the source side: counted already
			}
			if s.size == d.size && sameModTime(s.mod, d.mod) {
				samePairs++
			} else {
				diffPairs++
				diffNames = append(diffNames, s.rel)
			}
		}
	}
	// SP-0130 R2: the counts are this mode's comparison, so a consumer can
	// read the verdict off them.
	runNumber("differentFiles", diffPairs)
	runNumber("sameFiles", samePairs)
	if n := len(diffNames); n > 0 {
		sort.Strings(diffNames)
		fmt.Printf("Pairs that differ (--strict):\n")
		for i, rel := range diffNames {
			runItem("differ", rel, "differs between source and target")
			if i == 10 {
				fmt.Printf("  .. and %d more\n", n-10)
			} else if i < 10 {
				fmt.Printf("  %s\n", rel)
			}
		}
	}
	var onlySrc, onlyDst []string
	for key, s := range srcScan.files {
		if _, ok := dstScan.files[key]; !ok {
			onlySrc = append(onlySrc, s.rel)
		}
	}
	sort.Strings(onlySrc)
	for _, rel := range onlySrc {
		runItem("differ", rel, "only in source")
	}
	for key, d := range dstScan.files {
		if _, ok := srcScan.files[key]; !ok {
			onlyDst = append(onlyDst, d.rel)
		}
	}
	sort.Strings(onlyDst)
	for _, rel := range onlyDst {
		runItem("differ", rel, "only in target")
	}
	n := res.OnlySourceFiles + res.OnlyTargetFiles + diffPairs
	if n > 0 {
		return recordedDefect("compare-differs",
			fmt.Sprintf("%d file(s) differ between the two trees (--strict)", n),
			map[string]interface{}{
				"onlyInSource":   res.OnlySourceFiles,
				"onlyInTarget":   res.OnlyTargetFiles,
				"differentFiles": diffPairs,
				"sameFiles":      samePairs,
				"totalSource":    res.SourceTotalFiles,
				"totalTarget":    res.TargetTotalFiles,
			})
	}
	fmt.Printf("The trees hold the same files (--strict).\n")
	return nil
}

// pairLabels names what made a pair count as the same or as different.
func pairLabels(byHash bool) (same, different string) {
	if byHash {
		return "same content", "different content"
	}
	return "same size", "different size"
}

// hashSameSizePairs reads the content of every pair compareScans counted as the
// same for its size, and moves the ones that differ to the differing side. A
// pair that could not be hashed, or was not reached before a stop, is counted
// on neither side. It returns one line per pair that could not be hashed.
func hashSameSizePairs(res *CompareResult, srcScan, dstScan *folderScan) []string {
	type hashJob struct {
		rel            string
		srcAbs, dstAbs string
		size           int64
		done, eq       bool
		err            error
		online         [2]bool // source, target
	}
	var jobs []hashJob
	var small, large int
	for key, s := range srcScan.files {
		d, ok := dstScan.files[key]
		if !ok || s.size != d.size {
			continue
		}
		if res.skipOnline && (s.online || d.online) {
			if s.online {
				res.online.addSkipped(fsx.Under(res.SourceRoot, s.rel))
			}
			if d.online {
				res.online.addSkipped(fsx.Under(res.TargetRoot, d.rel))
			}
			if res.skippedPairs == nil {
				res.skippedPairs = make(map[string]bool)
			}
			res.skippedPairs[key] = true
			res.SameFiles--
			res.SameSize -= s.size
			continue
		}
		if s.size > adaptiveLargeFileThreshold {
			large++
		} else {
			small++
		}
		jobs = append(jobs, hashJob{
			online: [2]bool{s.online, d.online},
			rel:    s.rel,
			srcAbs: fsx.Under(res.SourceRoot, s.rel),
			dstAbs: fsx.Under(res.TargetRoot, d.rel),
			size:   s.size,
		})
	}
	if len(jobs) == 0 {
		return nil
	}
	sort.Slice(jobs, func(i, j int) bool { return jobs[i].rel < jobs[j].rel })
	cp := planCompare(true, res.SourceRoot, res.TargetRoot, small, large)
	workers := workersForPaths(WorkloadCPURead, res.SourceRoot, res.TargetRoot)
	if cp.Workers > 0 {
		workers = cp.Workers
	}
	parallelForEach(workers, jobs, guardBudgetStop(), func(idx int, job hashJob) {
		eq, err := sameContent(job.srcAbs, job.dstAbs)
		jobs[idx].eq, jobs[idx].err = eq, err
		jobs[idx].done = err != errCompareStopped
	})
	var problems []string
	for _, job := range jobs {
		if job.done {
			for _, on := range job.online {
				if on {
					res.online.addRead()
				}
			}
		}
		if job.done && job.err == nil && job.eq {
			continue
		}
		res.SameFiles--
		res.SameSize -= job.size
		switch {
		case !job.done:
		case job.err != nil:
			problems = append(problems, fmt.Sprintf("%s could not be hashed: %v", job.rel, job.err))
		default:
			res.DiffFiles++
			res.DiffSourceSize += job.size
			res.DiffTargetSize += job.size
			res.Diffs = append(res.Diffs, diffEntry{relPath: job.rel, srcSize: job.size, dstSize: job.size})
		}
	}
	sort.Slice(res.Diffs, func(i, j int) bool { return res.Diffs[i].relPath < res.Diffs[j].relPath })
	return problems
}

// compareScans computes the sets of a compare from its two scans.
func compareScans(srcRoot, dstRoot string, srcScan, dstScan *folderScan) *CompareResult {
	res := &CompareResult{
		SourceRoot:       srcRoot,
		TargetRoot:       dstRoot,
		SourceTotalFiles: srcScan.count,
		SourceTotalSize:  srcScan.total,
		TargetTotalFiles: dstScan.count,
		TargetTotalSize:  dstScan.total,
	}

	// Compute sets
	for key, sMeta := range srcScan.files {
		if dMeta, ok := dstScan.files[key]; ok {
			if sMeta.size == dMeta.size {
				res.SameFiles++
				res.SameSize += sMeta.size
			} else {
				res.DiffFiles++
				res.DiffSourceSize += sMeta.size
				res.DiffTargetSize += dMeta.size
				res.Diffs = append(res.Diffs, diffEntry{relPath: sMeta.rel, srcSize: sMeta.size, dstSize: dMeta.size})
			}
		} else {
			res.OnlySourceFiles++
			res.OnlySourceSize += sMeta.size
			res.OnlySource = append(res.OnlySource, sMeta)
		}
	}
	for key, dMeta := range dstScan.files {
		if _, ok := srcScan.files[key]; !ok {
			res.OnlyTargetFiles++
			res.OnlyTargetSize += dMeta.size
			res.OnlyTarget = append(res.OnlyTarget, dMeta)
		}
	}

	// Sort diffs and one-sided lists for stable logging
	sort.Slice(res.Diffs, func(i, j int) bool { return res.Diffs[i].relPath < res.Diffs[j].relPath })
	sort.Slice(res.OnlySource, func(i, j int) bool { return res.OnlySource[i].rel < res.OnlySource[j].rel })
	sort.Slice(res.OnlyTarget, func(i, j int) bool { return res.OnlyTarget[i].rel < res.OnlyTarget[j].rel })
	return res
}

// compareFolders scans both roots and compares them.
func compareFolders(srcRoot, dstRoot string) (*CompareResult, error) {
	srcScan, dstScan := scanComparePair(srcRoot, dstRoot)
	return compareScans(srcRoot, dstRoot, srcScan, dstScan), nil
}

func scanComparePair(srcRoot, dstRoot string) (*folderScan, *folderScan) {
	if !sameVolumePath(srcRoot, dstRoot) {
		var srcScan, dstScan *folderScan
		var wg sync.WaitGroup
		wg.Add(1)
		go func() {
			defer wg.Done()
			dstScan = scanFiles(dstRoot)
		}()
		srcScan = scanFiles(srcRoot)
		wg.Wait()
		return srcScan, dstScan
	}
	return scanFiles(srcRoot), scanFiles(dstRoot)
}

// scanFiles lists every file under root. Nothing it cannot read is dropped
// silently: it is named in errors.
func scanFiles(root string) *folderScan {
	s := &folderScan{files: make(map[string]fileMeta, 1024), collisions: make(map[string]bool)}
	var mu sync.Mutex
	workers := workersForPaths(WorkloadMetadataWalk, root)
	werr := walkDirParallel(workers, walkDirTask{dir: root, rel: ""}, guardBudgetStop(), os.ReadDir, func(task walkDirTask, des []os.DirEntry, rerr error) ([]walkDirTask, error) {
		if rerr != nil {
			mu.Lock()
			s.errors = append(s.errors, fmt.Sprintf("%s: %v", task.dir, rerr))
			s.causes.keep(rerr)
			mu.Unlock()
			return nil, nil
		}
		des = userEntries(root, task.dir, des)

		type scannedEntry struct {
			key  string
			meta fileMeta
		}
		var (
			subs    []walkDirTask
			entries []scannedEntry
			errs    []string
			causes  []error
		)
		for _, d := range des {
			if runStopRequested() || guardTimeBudgetExpired() {
				return nil, errRunStopped
			}
			name := d.Name()
			full := fsx.Child(task.dir, name)
			itemRel := name
			if task.rel != "" {
				itemRel = filepath.Join(task.rel, name)
			}
			if d.IsDir() {
				subs = append(subs, walkDirTask{dir: full, rel: itemRel})
				continue
			}
			info, ierr := d.Info()
			if ierr != nil {
				errs = append(errs, fmt.Sprintf("%s: %v", full, ierr))
				causes = append(causes, ierr)
				continue
			}
			meta := fileMeta{rel: itemRel, size: info.Size(), mod: info.ModTime(), online: isOnlineOnly(info)}
			if isInspectReparseLink(full, info) {
				// No delete rule may take a link for a copy, whatever it points
				// at. A file link is judged by the file it points at, the way copy
				// copies it; a junction, a link to a folder, or to nothing, stays
				// an entry of its own size.
				meta.link = true
				if info.Mode()&os.ModeSymlink != 0 {
					if ti, terr := os.Stat(full); terr == nil && ti.Mode().IsRegular() {
						meta.size, meta.mod = ti.Size(), ti.ModTime()
						meta.online = isOnlineOnly(ti)
					}
				}
			}
			key := strings.ToLower(filepath.ToSlash(itemRel))
			entries = append(entries, scannedEntry{key: key, meta: meta})
		}

		if len(entries) > 0 || len(errs) > 0 {
			mu.Lock()
			for _, e := range entries {
				if _, dup := s.files[e.key]; dup {
					s.collisions[e.key] = true
				}
				s.files[e.key] = e.meta
				s.count++
				s.total += e.meta.size
			}
			s.errors = append(s.errors, errs...)
			for _, ce := range causes {
				s.causes.keep(ce)
			}
			mu.Unlock()
		}
		return subs, nil
	})
	if werr != nil && werr != errRunStopped {
		s.errors = append(s.errors, fmt.Sprintf("%s: %v", root, werr))
		s.causes.keep(werr)
	}
	sort.Strings(s.errors)
	return s
}

func makeCompareLogName() string {
	ts := time.Now().Format("20060102_150405")
	return fmt.Sprintf("compare_report_%s.log", ts)
}

func writeCompareLog(path string, res *CompareResult, byHash bool, took time.Duration) error {
	var b strings.Builder
	b.WriteString("FileDO Compare Report\n")
	b.WriteString(fmt.Sprintf("Generated: %s\n", time.Now().Format(time.RFC3339)))
	b.WriteString(fmt.Sprintf("Source: %s\n", res.SourceRoot))
	b.WriteString(fmt.Sprintf("Target: %s\n\n", res.TargetRoot))

	b.WriteString("Summary\n")
	b.WriteString(fmt.Sprintf("Only in source: %d files, %s\n", res.OnlySourceFiles, formatBytesShort(uint64(res.OnlySourceSize))))
	b.WriteString(fmt.Sprintf("Only in target: %d files, %s\n", res.OnlyTargetFiles, formatBytesShort(uint64(res.OnlyTargetSize))))
	sameBy, diffBy := pairLabels(byHash)
	b.WriteString(fmt.Sprintf("Present in both (%s): %d files, %s\n", sameBy, res.SameFiles, formatBytesShort(uint64(res.SameSize))))
	if res.DiffFiles > 0 {
		b.WriteString(fmt.Sprintf("Present in both (%s): %d files, src=%s, dst=%s\n", diffBy, res.DiffFiles, formatBytesShort(uint64(res.DiffSourceSize)), formatBytesShort(uint64(res.DiffTargetSize))))
	} else {
		b.WriteString(fmt.Sprintf("Present in both (%s): %d files\n", diffBy, res.DiffFiles))
	}
	b.WriteString(fmt.Sprintf("Total on source: %d files, %s\n", res.SourceTotalFiles, formatBytesShort(uint64(res.SourceTotalSize))))
	b.WriteString(fmt.Sprintf("Total on target: %d files, %s\n", res.TargetTotalFiles, formatBytesShort(uint64(res.TargetTotalSize))))
	if n := len(res.skippedPairs); n > 0 {
		b.WriteString(fmt.Sprintf("Not compared (online-only): %d pair(s)\n", n))
	}
	b.WriteString(fmt.Sprintf("Time: %s\n", formatDuration(took)))

	if len(res.Diffs) > 0 {
		header := "\nFiles present on both sides with different sizes:\n"
		if byHash {
			header = "\nFiles present on both sides with different content:\n"
		}
		b.WriteString(header)
		for _, d := range res.Diffs {
			b.WriteString(fmt.Sprintf("%s | src=%s | dst=%s\n", d.relPath, formatBytesShort(uint64(d.srcSize)), formatBytesShort(uint64(d.dstSize))))
		}
	}
	if len(res.OnlySource) > 0 {
		b.WriteString("\nOnly in source:\n")
		for _, f := range res.OnlySource {
			b.WriteString(fmt.Sprintf("%s | %s\n", f.rel, formatBytesShort(uint64(f.size))))
		}
	}
	if len(res.OnlyTarget) > 0 {
		b.WriteString("\nOnly in target:\n")
		for _, f := range res.OnlyTarget {
			b.WriteString(fmt.Sprintf("%s | %s\n", f.rel, formatBytesShort(uint64(f.size))))
		}
	}

	return os.WriteFile(path, []byte(b.String()), 0644)
}

type delTask struct {
	side  string // "source" or "target"
	rel   string
	abs   string
	other string // the pair's file on the other side
	size  int64
	// hash: delete only if the two files' contents hash the same (--by-hash).
	hash                bool
	selfMeta, otherMeta fileMeta
	// selfID and otherID are the two files' volume serial and file ID, read
	// before the question, so the deletion acts only on the objects the user
	// was shown. A directory listing gives no file ID on ReFS, FAT32 or exFAT,
	// so the scan's own FileInfo cannot carry it (AUD-54-F1).
	selfID, otherID fileID
}

type fileID struct {
	vol uint32
	idx uint64
}

func compareFileID(p string) (fileID, error) {
	vol, idx, err := fileIdentity(p)
	return fileID{vol, idx}, err
}

// A pair selected from the scan must still name the same two unchanged files
// at the deletion boundary. A replacement with the same size and time is not
// the file whose deletion the user approved.
func unchangedCompareFile(path string, scanned fileMeta, id fileID) error {
	fid, err := fsx.FileIDOf(path)
	if err != nil {
		return err
	}
	if !fid.IsRegular || fid.Size != scanned.size || !sameModTime(fid.ModTime, scanned.mod) {
		return fmt.Errorf("file changed since the scan")
	}
	if fid.VolSerial != id.vol || fid.FileIndex != id.idx {
		return fmt.Errorf("file replaced since the scan")
	}
	return nil
}

type delStats struct {
	srcCount int64
	srcBytes int64
	dstCount int64
	dstBytes int64
}

// compareConfirm asks before compare deletes anything. It is clean's question
// (cleanConfirm): a line from stdin, "y" or "yes" is yes, and a closed stdin
// is no answer. A variable so a test can answer.
var compareConfirm = func(prompt string) (answered, yes bool) { return cleanConfirm(prompt) }

var compareDeleteModes = map[string]bool{"source": true, "target": true, "old": true, "new": true, "small": true, "big": true}

// sameContent hashes two files and compares the digests.
var compareHashFile = hashFileSHA256

func sameContent(a, b string) (bool, error) {
	ha, err := compareHashFile(a)
	if err != nil {
		return false, err
	}
	if runStopRequested() {
		return false, errCompareStopped
	}
	hb, err := compareHashFile(b)
	if err != nil {
		return false, err
	}
	return bytes.Equal(ha, hb), nil
}

var compareHashBufPool = sync.Pool{
	New: func() any { return make([]byte, 256*1024) },
}

// hashFileSHA256 reads the file in 256 KiB blocks and ends at the next block
// once a stop is requested, so a stop never waits for a large file to be read
// to its end (AUD-16-F3).
func hashFileSHA256(p string) ([]byte, error) {
	f, err := openBenchSource(nil, p)
	if err != nil {
		return nil, err
	}
	defer f.Close()
	h := sha256.New()
	var buf []byte
	if isTurboMode() || isBackgroundMode() || (activeBenchKnobs() != nil && activeBenchKnobs().BufferBytes > 0) {
		buf = make([]byte, scaledBufferSize(256<<10, 1<<20, 64<<10))
	} else {
		buf = compareHashBufPool.Get().([]byte)
		defer compareHashBufPool.Put(buf)
	}
	for {
		if runStopRequested() {
			return nil, errCompareStopped
		}
		n, err := f.Read(buf)
		h.Write(buf[:n])
		if err == io.EOF {
			break
		}
		if err != nil {
			return nil, err
		}
	}
	return h.Sum(nil), nil
}

var errCompareStopped = fmt.Errorf("compare stopped")

// performDelete removes one side of the pairs a compare found, by mode. It
// returns what it could not do.
//
// `del source` and `del target` delete a file because its twin exists on the
// other side, so the twin must be the same file's copy: equal size and equal
// modification time, or equal content with --by-hash. A pair that differs is
// reported and kept - with a truncated copy on one side, deleting the other
// was deleting the only intact original (CHK-05); --allow-mismatch overrides.
// And before any remove, a pair whose two names are one file is skipped
// (CHK-01).
func performDelete(srcRoot, dstRoot, mode string, sideOnly string, opts compareOptions, srcScan, dstScan *folderScan) []string {
	var problems []string
	var mismatches []string
	var linked []string

	// Build tasks
	tasks := make([]delTask, 0, 1024)
	for key, s := range srcScan.files {
		d, ok := dstScan.files[key]
		if !ok || srcScan.collisions[key] || dstScan.collisions[key] || opts.skippedPairs[key] {
			continue
		}
		srcAbs := fsx.Under(srcRoot, s.rel)
		dstAbs := fsx.Under(dstRoot, d.rel)
		srcTask := delTask{side: "source", rel: s.rel, abs: srcAbs, other: dstAbs, size: s.size, selfMeta: s, otherMeta: d}
		dstTask := delTask{side: "target", rel: d.rel, abs: dstAbs, other: srcAbs, size: d.size, selfMeta: d, otherMeta: s}
		before := len(tasks)
		switch mode {
		case "source", "target":
			t := srcTask
			if mode == "target" {
				t = dstTask
			}
			if !opts.allowMismatch {
				if s.size != d.size {
					mismatches = append(mismatches, fmt.Sprintf("%s: size %d vs %d", s.rel, s.size, d.size))
					continue
				}
				if opts.byHash {
					t.hash = true
				} else if !sameModTime(s.mod, d.mod) {
					mismatches = append(mismatches, fmt.Sprintf("%s: modified %s vs %s", s.rel,
						s.mod.Format(time.RFC3339), d.mod.Format(time.RFC3339)))
					continue
				}
			}
			tasks = append(tasks, t)
		case "old":
			if s.mod.Before(d.mod) {
				if sideOnly == "" || sideOnly == "source" {
					tasks = append(tasks, srcTask)
				}
			} else if d.mod.Before(s.mod) {
				if sideOnly == "" || sideOnly == "target" {
					tasks = append(tasks, dstTask)
				}
			}
		case "new":
			if s.mod.After(d.mod) {
				if sideOnly == "" || sideOnly == "source" {
					tasks = append(tasks, srcTask)
				}
			} else if d.mod.After(s.mod) {
				if sideOnly == "" || sideOnly == "target" {
					tasks = append(tasks, dstTask)
				}
			}
		case "small":
			if s.size < d.size {
				if sideOnly == "" || sideOnly == "source" {
					tasks = append(tasks, srcTask)
				}
			} else if d.size < s.size {
				if sideOnly == "" || sideOnly == "target" {
					tasks = append(tasks, dstTask)
				}
			}
		case "big":
			if s.size > d.size {
				if sideOnly == "" || sideOnly == "source" {
					tasks = append(tasks, srcTask)
				}
			} else if d.size > s.size {
				if sideOnly == "" || sideOnly == "target" {
					tasks = append(tasks, dstTask)
				}
			}
		}
		if (s.link || d.link) && len(tasks) > before {
			// A link holds no copy: what it points at may be the very file another
			// pair of this run deletes. Both names stay.
			tasks = tasks[:before]
			linked = append(linked, s.rel)
		}
	}

	// Read both files' identity now, before the question: what is deleted
	// later must be the object listed here, not a replacement with the same
	// size and time. A pair whose identity cannot be read is kept.
	type pairIDResult struct {
		idx     int
		selfID  fileID
		otherID fileID
		err     error
	}
	idCh := make(chan int, 256)
	resCh := make(chan pairIDResult, 256)
	var idWg sync.WaitGroup
	idWorkers := workersForPaths(WorkloadMetadataWalk, srcRoot, dstRoot)
	if len(tasks) < idWorkers {
		idWorkers = len(tasks)
	}
	for i := 0; i < idWorkers; i++ {
		idWg.Add(1)
		go func() {
			defer idWg.Done()
			for idx := range idCh {
				t := tasks[idx]
				self, err := compareFileID(t.abs)
				var other fileID
				if err == nil {
					other, err = compareFileID(t.other)
				}
				resCh <- pairIDResult{idx: idx, selfID: self, otherID: other, err: err}
			}
		}()
	}
	go func() {
		for i := range tasks {
			if runStopRequested() {
				break
			}
			idCh <- i
		}
		close(idCh)
		idWg.Wait()
		close(resCh)
	}()

	results := make([]pairIDResult, len(tasks))
	for res := range resCh {
		results[res.idx] = res
	}
	if runStopRequested() {
		return append(problems, "stopped before the delete: nothing deleted")
	}
	identified := tasks[:0]
	var unidentified []string
	for i, t := range tasks {
		res := results[i]
		if res.err != nil {
			unidentified = append(unidentified, fmt.Sprintf("%s: cannot identify the pair: %v", t.rel, res.err))
			continue
		}
		t.selfID = res.selfID
		t.otherID = res.otherID
		identified = append(identified, t)
	}
	tasks = identified
	if len(unidentified) > 0 {
		sort.Strings(unidentified)
		fmt.Printf("Kept %d pair(s) whose files could not be identified:\n", len(unidentified))
		for i, u := range unidentified {
			if i >= 10 {
				fmt.Printf("  .. and %d more\n", len(unidentified)-10)
				break
			}
			fmt.Printf("  %s\n", u)
		}
		problems = append(problems, fmt.Sprintf("%d pair(s) could not be identified and were not deleted", len(unidentified)))
	}

	if len(linked) > 0 {
		sort.Strings(linked)
		fmt.Printf("Kept %d pair(s) where a name is a link, not a file:\n", len(linked))
		for i, l := range linked {
			if i >= 10 {
				fmt.Printf("  .. and %d more\n", len(linked)-10)
				break
			}
			fmt.Printf("  %s\n", l)
		}
		problems = append(problems, fmt.Sprintf("%d pair(s) hold a link and were not deleted", len(linked)))
	}

	if len(mismatches) > 0 {
		sort.Strings(mismatches)
		fmt.Printf("Kept %d pair(s) whose two files differ (use --by-hash to compare content, --allow-mismatch to delete anyway):\n", len(mismatches))
		for i, m := range mismatches {
			if i >= 10 {
				fmt.Printf("  .. and %d more\n", len(mismatches)-10)
				break
			}
			fmt.Printf("  %s\n", m)
		}
		problems = append(problems, fmt.Sprintf("%d pair(s) differ in size or time and were not deleted", len(mismatches)))
	}

	if len(tasks) == 0 {
		fmt.Printf("No files to delete for mode '%s'.\n", mode)
		if isDryRun() {
			runNumber("plannedFiles", int64(0))
			runNumber("plannedDeleteFiles", int64(0))
			runNumber("plannedBytes", int64(0))
			runNumber("plannedFreeBytes", int64(0))
			runData("dryRun", true)
			runData("deleteMode", mode)
			runData("undoFeasible", false)
			runData("undoStorage", "none")
		}
		return problems
	}

	var totalBytes int64
	byVol := make(map[string]int64)
	for _, t := range tasks {
		totalBytes += t.size
		volRoot, _ := volumeRootForUndoPath(t.abs)
		byVol[volRoot] += t.size
	}
	if gerr := refuseGuardrailPreflight("compare delete", int64(len(tasks)), totalBytes, activeGuardrails()); gerr != nil {
		srcScan.causes.keep(gerr)
		return append(problems, gerr.Error())
	}
	if !opts.permanent && envNoRecycle() {
		opts.permanent = true
	}
	canUndo := !opts.permanent
	preflightReason := ""
	if canUndo {
		ok, reason, perr := checkRecyclePreflight(byVol)
		if perr != nil {
			srcScan.causes.keep(perr)
			return append(problems, perr.Error())
		}
		if !ok {
			canUndo = false
			preflightReason = reason
		}
	}

	if isDryRun() {
		storage := "recycle-bin"
		if !canUndo {
			storage = "none"
		}
		runNumber("plannedFiles", int64(len(tasks)))
		runNumber("plannedDeleteFiles", int64(len(tasks)))
		runNumber("plannedBytes", totalBytes)
		runNumber("plannedFreeBytes", totalBytes)
		runNumber("deletedFiles", int64(0))
		runNumber("freedBytes", int64(0))
		runData("dryRun", true)
		runData("deleteMode", mode)
		if sideOnly != "" {
			runData("sideOnly", sideOnly)
		}
		runData("undoFeasible", canUndo)
		runData("undoStorage", storage)
		if preflightReason != "" {
			runData("undoReason", preflightReason)
		}
		if !canUndo && !opts.permanent {
			runNext(outcomeNext{
				AllowOption: "--permanent",
				Hint:        preflightReason + "; pass --permanent to delete permanently without undo.",
			})
		}
		runData("requiresConfirmation", !opts.assumeYes)

		if planOut := activeDryRun().PlanOut; planOut != "" {
			planItems := make([]OperationPlanItem, 0, len(tasks))
			for _, t := range tasks {
				srcSnap, sErr := snapshotPathOnDisk(t.abs)
				if sErr != nil {
					problems = append(problems, fmt.Sprintf("%s: %v", t.abs, sErr))
					continue
				}
				otherSnap, oErr := snapshotPathOnDisk(t.other)
				if oErr != nil {
					problems = append(problems, fmt.Sprintf("%s: %v", t.other, oErr))
					continue
				}
				planItems = append(planItems, OperationPlanItem{
					Action:      "delete",
					Source:      srcSnap,
					Counterpart: &otherSnap,
					DeleteMode:  mode,
					Side:        t.side,
				})
			}
			plan := &OperationPlan{
				SchemaVersion: OperationPlanSchemaVersion,
				Operation:     "compare-delete",
				Verb:          "compare",
				Source:        srcRoot,
				Destination:   dstRoot,
				Options: map[string]interface{}{
					"deleteMode": mode,
					"sideOnly":   sideOnly,
					"byHash":     opts.byHash,
					"permanent":  opts.permanent,
				},
				Summary: OperationPlanSummary{
					PlannedFiles:     int64(len(planItems)),
					PlannedBytes:     totalBytes,
					PlannedFreeBytes: totalBytes,
				},
				Items: planItems,
			}
			if _, werr := writeOperationPlan(planOut, plan); werr != nil {
				problems = append(problems, werr.Error())
			}
		}
		fmt.Printf("Dry run (compare %s): would delete %d file(s) (%s, storage=%s); nothing deleted.\n",
			mode, len(tasks), formatBytesInt64(totalBytes), storage)
		return problems
	}

	if !canUndo && !opts.permanent {
		refusal := undoPreflightRefusal(preflightReason, "pass --permanent to delete permanently without undo")
		srcScan.causes.keep(refusal)
		return append(problems, refusal.Error())
	}
	if opts.permanent {
		if aerr := refuseAtomicWithPermanent("compare"); aerr != nil {
			srcScan.causes.keep(aerr)
			return append(problems, aerr.Error())
		}
	}

	// The delete phase asks, the way clean does: the count and the rule, a
	// few of the names, then y/N. --yes skips the question and nothing else
	// (the pair checks below still run); a closed stdin - the GUI's, a
	// script's - is no answer, so nothing is deleted and the run is
	// Not proven (AUD-16-F1).
	modeText := strings.ToUpper(mode) + " mode"
	if sideOnly != "" {
		modeText += ", " + strings.ToUpper(sideOnly) + " only"
	}
	if canUndo {
		fmt.Printf("\nCompare will move %d files to the Windows Recycle Bin (%s, undoable):\n", len(tasks), modeText)
	} else {
		fmt.Printf("\nCompare will permanently delete %d files (%s, cannot be undone):\n", len(tasks), modeText)
	}
	for i, t := range tasks {
		if i == 10 {
			fmt.Printf("  .. and %d more\n", len(tasks)-10)
			break
		}
		fmt.Printf("  %s: %s\n", t.side, t.rel)
	}
	if opts.assumeYes {
		fmt.Printf("Confirmation skipped (--yes).\n")
	} else if jsonOutputMode {
		srcScan.causes.keep(refuseInteractivePrompt(fmt.Sprintf("deleting %d files (%s) in compare requires confirmation", len(tasks), modeText), "--yes"))
		return append(problems, fmt.Sprintf("deleting %d files (%s) in compare requires confirmation; pass --yes to proceed without a prompt", len(tasks), modeText))
	} else {
		answered, yes := compareConfirm(fmt.Sprintf("\nDelete these %d files (%s)? (y/N): ", len(tasks), modeText))
		if !answered {
			// Nobody could answer: the words of the command line are what
			// is missing (--yes), so the run ends as a usage refusal (10).
			srcScan.causes.keep(confirmDeclinedError("the delete needs a confirmation"))
			return append(problems, fmt.Sprintf("the delete needs a confirmation: %d files listed (%s), nothing deleted - pass --yes to delete them without a prompt", len(tasks), modeText))
		}
		if !yes {
			fmt.Printf("Nothing deleted.\n")
			return problems
		}
	}

	if isAtomicMode() {
		if len(unidentified) > 0 {
			err := fmt.Errorf("atomic compare delete refused: %d pair(s) could not be identified", len(unidentified))
			recordAtomicPreflightFailure(srcRoot, err)
			return append(problems, err.Error())
		}
		for _, t := range tasks {
			if lerr := probeAtomicFileLock(t.abs, true); lerr != nil {
				recordAtomicPreflightFailure(t.abs, lerr)
				srcScan.causes.keep(lerr)
				return append(problems, lerr.Error())
			}
		}
	}

	var undoJournal *undoJournalWriter
	if canUndo {
		var jerr error
		undoJournal, jerr = openUndoJournal(undoRunHeader{
			Operation:    "compare-delete",
			Summary:      fmt.Sprintf("%s vs %s (%s)", srcRoot, dstRoot, mode),
			Undoable:     true,
			Storage:      "recycle-bin",
			PlannedFiles: int64(len(tasks)),
			PlannedBytes: totalBytes,
		})
		if jerr != nil {
			srcScan.causes.keep(jerr)
			return append(problems, fmt.Sprintf("cannot open undo journal: %v", jerr))
		}
	}

	fmt.Printf("Deleting %d files (%s mode)...\n", len(tasks), strings.ToUpper(mode))
	start := time.Now()

	// Run workers
	workerCount := workersForPaths(WorkloadWriteModify, srcRoot, dstRoot)
	if opts.byHash {
		smallCount, largeCount := 0, 0
		for _, t := range tasks {
			if t.hash {
				if t.size > adaptiveLargeFileThreshold {
					largeCount++
				} else {
					smallCount++
				}
			}
		}
		cp := planCompare(true, srcRoot, dstRoot, smallCount, largeCount)
		workerCount = workersForPaths(WorkloadCPURead, srcRoot, dstRoot)
		if cp.Workers > 0 {
			workerCount = cp.Workers
		}
	}
	var deleted []delTask
	var errs []string
	var stats delStats
	var nextSeq int
	var mu sync.Mutex
	var atomicFailed atomic.Bool
	fail := func(t delTask, format string, args ...interface{}) {
		mu.Lock()
		errs = append(errs, fmt.Sprintf("%s: %s (%s)", t.side, t.rel, fmt.Sprintf(format, args...)))
		mu.Unlock()
		if isAtomicMode() {
			atomicFailed.Store(true)
		}
	}

	if undoJournal != nil {
		type readyCompareDel struct {
			task      delTask
			seq       int
			absTarget string
			volRoot   string
		}
		for start := 0; start < len(tasks); start += recycleBatchWaveSize {
			if runStopRequested() || (isAtomicMode() && atomicFailed.Load()) {
				break
			}
			end := start + recycleBatchWaveSize
			if end > len(tasks) {
				end = len(tasks)
			}
			wave := tasks[start:end]
			valOK := make([]bool, len(wave))
			valErrs := make([]string, len(wave))

			parallelForEach(workerCount, wave, func() bool {
				return runStopRequested() || (isAtomicMode() && atomicFailed.Load())
			}, func(i int, t delTask) {
				// The two names of a pair must be two files.
				if t.selfID.vol == t.otherID.vol && t.selfID.idx == t.otherID.idx {
					valErrs[i] = "both sides are one file - not deleted"
					if isAtomicMode() {
						atomicFailed.Store(true)
					}
					return
				}
				if t.hash {
					if runStopRequested() {
						return
					}
					eq, err := sameContent(t.abs, t.other)
					if runStopRequested() {
						return
					}
					if err != nil {
						valErrs[i] = fmt.Sprintf("cannot hash the pair: %v", err)
						if isAtomicMode() {
							atomicFailed.Store(true)
						}
						return
					}
					if !eq {
						valErrs[i] = "content differs - not deleted"
						if isAtomicMode() {
							atomicFailed.Store(true)
						}
						return
					}
				}
				if runStopRequested() {
					return
				}
				if err := unchangedCompareFile(t.abs, t.selfMeta, t.selfID); err != nil {
					valErrs[i] = fmt.Sprintf("delete candidate changed: %v", err)
					if isAtomicMode() {
						atomicFailed.Store(true)
					}
					return
				}
				if err := unchangedCompareFile(t.other, t.otherMeta, t.otherID); err != nil {
					valErrs[i] = fmt.Sprintf("other file changed: %v", err)
					if isAtomicMode() {
						atomicFailed.Store(true)
					}
					return
				}
				valOK[i] = true
			})

			ready := make([]readyCompareDel, 0, len(wave))
			for i, t := range wave {
				if valErrs[i] != "" {
					fail(t, "%s", valErrs[i])
					continue
				}
				if !valOK[i] {
					continue
				}
				absTarget := filepath.Clean(t.abs)
				if !filepath.IsAbs(absTarget) {
					if a, aerr := fsx.Abs(absTarget); aerr == nil {
						absTarget = a
					}
				}
				volRoot, _ := volumeRootForUndoPath(absTarget)
				nextSeq++
				ready = append(ready, readyCompareDel{
					task:      t,
					seq:       nextSeq,
					absTarget: absTarget,
					volRoot:   volRoot,
				})
			}
			if runStopRequested() || (isAtomicMode() && atomicFailed.Load()) {
				break
			}
			if len(ready) == 0 {
				continue
			}

			intents := make([]undoJournalLine, len(ready))
			absPaths := make([]string, len(ready))
			for ri, r := range ready {
				intents[ri] = undoJournalLine{
					Seq:        r.seq,
					Op:         undoOpDelete,
					Phase:      undoPhaseIntent,
					Src:        r.absTarget,
					Size:       r.task.size,
					Mtime:      formatUndoTime(r.task.selfMeta.mod),
					FileCount:  1,
					VolumeRoot: r.volRoot,
				}
				absPaths[ri] = r.absTarget
			}
			if werr := undoJournal.recordEntries(intents); werr != nil {
				for _, r := range ready {
					fail(r.task, "undo journal: %v", werr)
				}
				if isAtomicMode() {
					break
				}
				continue
			}

			recs, rerrs := recyclePathsWithLockRetry(nil, absPaths)
			completions := make([]undoJournalLine, 0, len(ready))
			for ri, r := range ready {
				if rerrs[ri] != nil {
					completions = append(completions, undoJournalLine{Seq: r.seq, Op: undoOpDelete, Phase: undoPhaseAborted})
					fail(r.task, "%v", rerrs[ri])
					continue
				}
				completions = append(completions, undoJournalLine{
					Seq:         r.seq,
					Op:          undoOpDelete,
					Phase:       undoPhaseDone,
					VolumeRoot:  recs[ri].VolumeRoot,
					RecycleInfo: recs[ri].InfoPath,
					RecycleData: recs[ri].DataPath,
				})
				deleted = append(deleted, r.task)
				recordReceiptDeleted("deleted", r.task.abs, r.task.size)
				if r.task.side == "source" {
					stats.srcCount++
					stats.srcBytes += r.task.size
				} else {
					stats.dstCount++
					stats.dstBytes += r.task.size
				}
			}
			_ = undoJournal.recordEntries(completions)
		}
	} else {
		tasksCh := make(chan delTask, 256)
		var wg sync.WaitGroup
		for i := 0; i < workerCount; i++ {
			wg.Add(1)
			go func() {
				defer wg.Done()
				for t := range tasksCh {
					// After a stop the rest of the queue is drained unread so the
					// sender below is never left on a full channel (AUD-54-F2).
					if runStopRequested() || (isAtomicMode() && atomicFailed.Load()) {
						continue
					}
					// The two names of a pair must be two files.
					if t.selfID.vol == t.otherID.vol && t.selfID.idx == t.otherID.idx {
						fail(t, "both sides are one file - not deleted")
						continue
					}
					if t.hash {
						if runStopRequested() {
							continue
						}
						eq, err := sameContent(t.abs, t.other)
						if runStopRequested() {
							continue
						}
						if err != nil {
							fail(t, "cannot hash the pair: %v", err)
							continue
						}
						if !eq {
							fail(t, "content differs - not deleted")
							continue
						}
					}
					if runStopRequested() {
						continue
					}
					if err := unchangedCompareFile(t.abs, t.selfMeta, t.selfID); err != nil {
						fail(t, "delete candidate changed: %v", err)
						continue
					}
					if err := unchangedCompareFile(t.other, t.otherMeta, t.otherID); err != nil {
						fail(t, "other file changed: %v", err)
						continue
					}
					if runStopRequested() {
						continue
					}
					if err := removeWithLockRetry(nil, t.abs); err != nil {
						fail(t, "%v", err)
						continue
					}
					mu.Lock()
					deleted = append(deleted, t)
					recordReceiptDeleted("deleted", t.abs, t.size)
					if t.side == "source" {
						stats.srcCount++
						stats.srcBytes += t.size
					} else {
						stats.dstCount++
						stats.dstBytes += t.size
					}
					mu.Unlock()
				}
			}()
		}

		for _, t := range tasks {
			if runStopRequested() || (isAtomicMode() && atomicFailed.Load()) {
				break
			}
			tasksCh <- t
		}
		close(tasksCh)
		wg.Wait()
	}

	deletedTotal := stats.srcCount + stats.dstCount
	deletedBytesTotal := stats.srcBytes + stats.dstBytes
	if isAtomicMode() && (len(errs) > 0 || runStopRequested()) {
		if undoJournal != nil {
			jStatus := "partial"
			if runStopRequested() {
				jStatus = "stopped"
			} else if deletedTotal == 0 {
				jStatus = "failed"
			}
			_ = undoJournal.closeFinish(jStatus, deletedTotal, deletedBytesTotal, deletedBytesTotal)
			if deletedTotal > 0 {
				report := performAtomicRollback(undoJournal.runID)
				recordAtomicRollbackOutcome(report, undoJournal.runID, "recycle-bin")
				runNumber("runId", undoJournal.runID)
				runData("runId", undoJournal.runID)
				if report.RollbackClean {
					clearRunReceiptItems()
					deletedTotal = 0
					deletedBytesTotal = 0
					stats = delStats{}
					deleted = nil
					runData("undoable", false)
					runData("storage", "none")
				} else {
					runData("undoable", true)
					runData("storage", "recycle-bin")
				}
			} else {
				runNumber("runId", undoJournal.runID)
				runData("runId", undoJournal.runID)
				runData("undoable", false)
				runData("storage", "none")
				recordAtomicRollbackOutcome(atomicRollbackReport{Enabled: true, RolledBack: false, RollbackClean: true}, 0, "none")
			}
		} else {
			recordAtomicRollbackOutcome(atomicRollbackReport{Enabled: true, RolledBack: false, RollbackClean: true}, 0, "none")
		}
		runNumber("deletedFiles", deletedTotal)
		runNumber("freedBytes", deletedBytesTotal)
		if len(errs) > 0 {
			problems = append(problems, fmt.Sprintf("%d file(s) could not be deleted", len(errs)))
		}
		return problems
	}
	if undoJournal != nil {
		jStatus := "completed"
		if runStopRequested() {
			jStatus = "stopped"
		} else if len(errs) > 0 {
			if deletedTotal > 0 {
				jStatus = "partial"
			} else {
				jStatus = "failed"
			}
		}
		_ = undoJournal.closeFinish(jStatus, deletedTotal, deletedBytesTotal, deletedBytesTotal)
		if deletedTotal > 0 {
			runNumber("runId", undoJournal.runID)
			runData("runId", undoJournal.runID)
			runData("undoable", true)
			runData("storage", "recycle-bin")
			runUndo(true, "recycle-bin", undoJournal.runID)
			fmt.Printf("run %d: %d file(s) moved to Recycle Bin (%s), can be undone with: filedo undo %d\n",
				undoJournal.runID, deletedTotal, formatBytesInt64(deletedBytesTotal), undoJournal.runID)
		}
		if jStatus == "completed" {
			recordAtomicSuccess()
		}
	} else if len(deleted) > 0 {
		runData("undoable", false)
		runData("storage", "none")
		runUndo(false, "none", 0)
		fmt.Printf("Deleted permanently (cannot be undone): %d file(s) (%s)\n", deletedTotal, formatBytesInt64(deletedBytesTotal))
	}

	// Summary output
	runNumber("deletedFiles", deletedTotal)
	runNumber("freedBytes", deletedBytesTotal)
	runData("artifactsRemaining", len(errs) > 0)
	fmt.Printf("Deleted from source: %d files, %s\n", stats.srcCount, formatBytesShort(uint64(stats.srcBytes)))
	fmt.Printf("Deleted from target: %d files, %s\n", stats.dstCount, formatBytesShort(uint64(stats.dstBytes)))
	fmt.Printf("Completed in %s\n", formatDuration(time.Since(start)))
	if len(errs) > 0 {
		runNext(outcomeNext{Retryable: true, Hint: "Close programs holding the remaining files and retry."})
		sort.Strings(errs)
		fmt.Printf("Not deleted: %d (see log)\n", len(errs))
		for i, e := range errs {
			if i >= 10 {
				break
			}
			fmt.Printf("  %s\n", e)
		}
		problems = append(problems, fmt.Sprintf("%d file(s) could not be deleted", len(errs)))
	}

	// Write delete log
	if err := writeDeleteLog(srcRoot, dstRoot, mode, sideOnly, deleted, append(append(errs, mismatches...), unidentified...), stats, time.Since(start)); err != nil {
		fmt.Printf("Warning: cannot write delete log: %v\n", err)
	}
	return problems
}

func writeDeleteLog(srcRoot, dstRoot, mode, sideOnly string, deleted []delTask, errs []string, stats delStats, took time.Duration) error {
	ts := time.Now().Format("20060102_150405")
	suffix := strings.ToLower(mode)
	if sideOnly != "" {
		suffix += "_" + sideOnly
	}
	name := fmt.Sprintf("delete_report_%s_%s.log", suffix, ts)
	var b strings.Builder
	b.WriteString("FileDO Delete Report\n")
	if sideOnly != "" {
		b.WriteString(fmt.Sprintf("Mode: %s (%s only)\n", strings.ToUpper(mode), strings.ToUpper(sideOnly)))
	} else {
		b.WriteString(fmt.Sprintf("Mode: %s\n", strings.ToUpper(mode)))
	}
	b.WriteString(fmt.Sprintf("Generated: %s\n", time.Now().Format(time.RFC3339)))
	b.WriteString(fmt.Sprintf("Source: %s\nTarget: %s\n", srcRoot, dstRoot))
	b.WriteString(fmt.Sprintf("Time: %s\n\n", formatDuration(took)))
	b.WriteString("Summary\n")
	b.WriteString(fmt.Sprintf("Deleted from source: %d files, %s\n", stats.srcCount, formatBytesShort(uint64(stats.srcBytes))))
	b.WriteString(fmt.Sprintf("Deleted from target: %d files, %s\n", stats.dstCount, formatBytesShort(uint64(stats.dstBytes))))
	if len(deleted) > 0 {
		b.WriteString("\nDeleted files:\n")
		for _, d := range deleted {
			b.WriteString(fmt.Sprintf("%s | %s | %s\n", d.side, d.rel, formatBytesShort(uint64(d.size))))
		}
	}
	if len(errs) > 0 {
		b.WriteString("\nNot deleted:\n")
		for _, e := range errs {
			b.WriteString(e + "\n")
		}
	}
	if err := os.WriteFile(name, []byte(b.String()), 0644); err != nil {
		return err
	}
	fmt.Printf("Delete log saved to %s\n", name)
	return nil
}
