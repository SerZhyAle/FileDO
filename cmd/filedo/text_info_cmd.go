//go:build windows

package main

import (
	"bytes"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"sort"
	"strconv"
	"strings"
	"sync"

	"filedo/fsx"
	"filedo/inspectrule"
)

// Read-only text encoding, line-ending and broken-character inspection command (FILEDO-0300):
//
//	filedo text-info <file|folder|share>... [--name <glob>] [--depth <N>]
//	                 [--only-mixed] [--only-issues] [--include-binary]
//	                 [--include-git] [--limit <N>] [--encoding <name>] [--skip-online-only]
//	                 [--json] [nohist]

type textInfoOpts struct {
	targets       []string
	names         []string
	maxDepth      int
	onlyMixed     bool
	onlyIssues    bool
	includeBinary bool
	includeGit    bool
	skipOnline    bool // --skip-online-only
	limit         int
	encoding      string
}

func parseTextInfoArgs(args []string) (*textInfoOpts, error) {
	return parseTextInfoArgsMode(args, true)
}

func parseTextInfoArgsMode(args []string, allowTargets bool) (*textInfoOpts, error) {
	o := &textInfoOpts{}
	endOpts := false

	for i := 0; i < len(args); i++ {
		tok := args[i]
		if !endOpts && tok == "--" {
			endOpts = true
			continue
		}
		if !endOpts {
			low := strings.ToLower(tok)
			if low == "nohist" || low == "no_history" {
				continue
			}
			key, inlineVal, hasEq := splitFlagToken(tok)
			switch key {
			case "--name", "-name":
				if !allowTargets {
					return nil, exitClassf(10, "select --then text-info gets its files from select filters; put %s before --then", key)
				}
				v, err := consumeFlagValue(args, &i, key, inlineVal, hasEq)
				if err != nil {
					return nil, err
				}
				if strings.TrimSpace(v) == "" {
					return nil, exitClassf(10, "%s pattern cannot be empty", key)
				}
				normPat := strings.ToLower(strings.ReplaceAll(v, `\`, `/`))
				if _, err := filepath.Match(normPat, "test"); err != nil {
					return nil, exitClassf(10, "invalid %s pattern %q: %v", key, v, err)
				}
				o.names = append(o.names, normPat)
				continue

			case "--depth", "-depth", "--max-depth", "-max-depth":
				if !allowTargets {
					return nil, exitClassf(10, "select --then text-info gets its files from select filters; put %s before --then", key)
				}
				v, err := consumeFlagValue(args, &i, key, inlineVal, hasEq)
				if err != nil {
					return nil, err
				}
				n, err := strconv.Atoi(strings.TrimSpace(v))
				if err != nil || n < 0 {
					return nil, exitClassf(10, "%s expects a non-negative integer, not %q", key, v)
				}
				o.maxDepth = n
				continue

			case "--limit", "-limit", "--top", "-top":
				v, err := consumeFlagValue(args, &i, key, inlineVal, hasEq)
				if err != nil {
					return nil, err
				}
				n, err := strconv.Atoi(strings.TrimSpace(v))
				if err != nil || n < 0 {
					return nil, exitClassf(10, "%s expects a non-negative integer, not %q", key, v)
				}
				o.limit = n
				continue

			case "--only-mixed", "-only-mixed", "--mixed", "-mixed":
				if hasEq {
					return nil, exitClassf(10, "%s does not take a value", key)
				}
				o.onlyMixed = true
				continue

			case "--only-issues", "-only-issues", "--issues", "-issues":
				if hasEq {
					return nil, exitClassf(10, "%s does not take a value", key)
				}
				o.onlyIssues = true
				continue

			case "--include-binary", "-include-binary":
				if hasEq {
					return nil, exitClassf(10, "%s does not take a value", key)
				}
				o.includeBinary = true
				continue

			case skipOnlineOnlyFlag, "-skip-online-only":
				if hasEq {
					return nil, exitClassf(10, "%s does not take a value", key)
				}
				o.skipOnline = true
				continue

			case "--include-git", "-include-git":
				if !allowTargets {
					return nil, exitClassf(10, "select --then text-info does not support %s; select controls folder scanning", key)
				}
				if hasEq {
					return nil, exitClassf(10, "%s does not take a value", key)
				}
				o.includeGit = true
				continue

			case "--encoding", "-encoding":
				v, err := consumeFlagValue(args, &i, key, inlineVal, hasEq)
				if err != nil {
					return nil, err
				}
				canon, _, err := resolveExplicitEncoding(v)
				if err != nil {
					return nil, err
				}
				if canon == "" {
					return nil, exitClassf(10, "--encoding value cannot be empty")
				}
				o.encoding = canon
				continue
			}

			if strings.HasPrefix(tok, "-") {
				if allowTargets {
					return nil, exitClassf(10, "unknown option %q for text-info", tok)
				}
				return nil, exitClassf(10, "unknown option %q for select --then text-info", tok)
			}
		}
		if !allowTargets {
			return nil, exitClassf(10, "select --then text-info gets its files from select; unexpected argument %q", tok)
		}
		o.targets = append(o.targets, tok)
	}

	if allowTargets && len(o.targets) == 0 {
		return nil, exitClassf(10, "text-info requires a file, folder or share path: filedo text-info <path>... [--only-mixed] [--only-issues] [--name <glob>] [--json]")
	}
	return o, nil
}

func inspectOneTextFile(path string, size int64, explicitEnc string) (textFileAnalysis, error) {
	return inspectTextFile(path, size, explicitEnc, false)
}

// inspectTextFile reads a file refused for a NUL byte to its end only when
// countNUL says its entry will be shown: a folder scan must not load every
// unknown binary it skips.
func inspectTextFile(path string, size int64, explicitEnc string, countNUL bool) (textFileAnalysis, error) {
	if size > maxTextInfoFileBytes {
		return textFileAnalysis{
			Path:         path,
			SizeBytes:    size,
			Binary:       true,
			BinaryReason: fmt.Sprintf("exceeds %s text inspection limit", formatBytesInt64(maxTextInfoFileBytes)),
			Encoding:     textEncoding{Name: "binary"},
			LineEndings:  "binary",
		}, nil
	}

	// One open for the head and the rest: opening is most of the cost of a
	// small file.
	f, oerr := inspectOpen(path)
	if oerr != nil {
		return textFileAnalysis{}, oerr
	}
	defer f.Close()
	head := make([]byte, binaryHeadProbeBytes)
	n, herr := io.ReadFull(f, head)
	if herr != nil && herr != io.EOF && herr != io.ErrUnexpectedEOF {
		return textFileAnalysis{}, herr
	}
	head = head[:n]
	if bin, reason := detectBinaryReason(path, head, nil); bin && !(countNUL && reason == binaryReasonNUL) {
		return textFileAnalysis{
			Path:         path,
			SizeBytes:    size,
			Binary:       true,
			BinaryReason: reason,
			Encoding:     textEncoding{Name: "binary"},
			LineEndings:  "binary",
		}, nil
	}

	raw := head
	if herr == nil { // the head is full: there may be more
		buf := bytes.NewBuffer(make([]byte, 0, max(size, int64(n))+bytes.MinRead))
		buf.Write(head)
		if _, rerr := buf.ReadFrom(f); rerr != nil {
			return textFileAnalysis{}, rerr
		}
		raw = buf.Bytes()
	}
	res, _, derr := analyzeTextBytes(path, raw, explicitEnc)
	if derr != nil {
		return textFileAnalysis{}, derr
	}
	res.SizeBytes = size
	return res, nil
}

func handleTextInfoCommand(args []string, hl *HistoryLogger) error {
	o, err := parseTextInfoArgs(args)
	targetSummary := ""
	if o != nil {
		targetSummary = summarizeTargetList(o.targets)
	}
	hl.SetCommand("text-info", targetSummary, "text-info")
	beginRun(runActs, "text-info", targetSummary, append([]string{"text-info"}, args...))
	if isDryRun() {
		return refuseDryRunOnReadOnly("text-info", "inspecting text encoding and line endings is read-only")
	}
	if perr := refusePlanOutUnsupported("text-info"); perr != nil {
		return perr
	}
	restoreModes, rmErr := applyPendingRunModes("text-info")
	if rmErr != nil {
		return rmErr
	}
	defer restoreModes()
	if err != nil {
		return err
	}
	return runTextInfo(o, hl)
}

func runTextInfo(o *textInfoOpts, hl *HistoryLogger) error {
	if inspectStopped() {
		fmt.Println("Stopped before starting.")
		return nil
	}

	type resolvedTarget struct {
		path  string
		isDir bool
		size  int64
	}

	var targets []resolvedTarget
	anyDir := false
	for _, raw := range o.targets {
		norm, err := normalizeInspectTarget(raw)
		if err != nil {
			return err
		}
		info, serr := inspectStat(norm)
		if serr != nil {
			return preRunError(fmt.Errorf("text-info: %q cannot be opened: %w", norm, serr))
		}
		if info.IsDir() {
			anyDir = true
		}
		targets = append(targets, resolvedTarget{
			path:  norm,
			isDir: info.IsDir(),
			size:  info.Size(),
		})
	}

	singleFileMode := len(targets) == 1 && !targets[0].isDir
	runStep("scan", fmt.Sprintf("Inspecting text files in %s", summarizeTargetList(o.targets)))

	type rawUnreadable struct {
		path string
		err  error
	}
	var (
		mu             sync.Mutex
		allShown       []textFileAnalysis
		mixedPaths     []string
		brokenPaths    []string
		rawUnreadables []rawUnreadable
		unreadable     []unreadableEntry
		causes         causeKeeper
		scannedFiles   int
		textFiles      int
		binaryFiles    int
		mixedFiles     int
		brokenFiles    int
		issueFiles     int
		crlfFiles      int
		lfFiles        int
		crFiles        int
		noneEolFiles   int
		bomFiles       int
		onlineTally    onlineOnlyTally
	)
	encCounts := make(map[string]int)

	// Whether a binary file gets an entry in the answer.
	showBinary := singleFileMode || (!o.onlyMixed && !o.onlyIssues && o.includeBinary)

	recordResult := func(displayPath string, res textFileAnalysis, ferr error) {
		mu.Lock()
		defer mu.Unlock()
		if ferr != nil {
			rawUnreadables = append(rawUnreadables, rawUnreadable{path: displayPath, err: ferr})
			return
		}
		res.Path = displayPath
		scannedFiles++

		if res.Binary {
			binaryFiles++
			encCounts["binary"]++
			if showBinary {
				allShown = append(allShown, res)
			}
			return
		}

		textFiles++
		encCounts[res.Encoding.Name]++
		if res.Encoding.BOM {
			bomFiles++
		}
		switch res.LineEndings {
		case "crlf":
			crlfFiles++
		case "lf":
			lfFiles++
		case "cr":
			crFiles++
		case "mixed":
			mixedFiles++
			mixedPaths = append(mixedPaths, displayPath)
		case "none":
			noneEolFiles++
		}
		if res.HasBroken {
			brokenFiles++
			brokenPaths = append(brokenPaths, displayPath)
		}
		if res.Mixed || res.HasBroken {
			issueFiles++
		}

		include := singleFileMode
		if !singleFileMode {
			switch {
			case o.onlyMixed:
				include = res.Mixed
			case o.onlyIssues:
				include = res.Mixed || res.HasBroken
			default:
				include = true
			}
		}
		if include {
			allShown = append(allShown, res)
		}
	}

	walkWorkers, readWorkers := 1, 1
	if !singleFileMode {
		targetPaths := make([]string, len(targets))
		for i, t := range targets {
			targetPaths[i] = t.path
		}
		walkWorkers, readWorkers = workersPairForPaths(WorkloadMetadataWalk, WorkloadCPURead, targetPaths...)
	}

	type textInfoJob struct {
		fullPath    string
		displayPath string
		size        int64
		online      bool // found by the walk, data not on this disk
	}

	var (
		jobs   chan textInfoJob
		memSem *byteSemaphore
		wg     sync.WaitGroup
	)
	if readWorkers > 1 {
		qCap := readWorkers * 4
		if qCap < 16 {
			qCap = 16
		}
		jobs = make(chan textInfoJob, qCap)
		memSem = newByteSemaphore(scaledByteLimit(64<<20, 256<<20, 16<<20))
		wg.Add(readWorkers)
		for w := 0; w < readWorkers; w++ {
			go func() {
				defer wg.Done()
				for job := range jobs {
					if inspectStopped() {
						continue
					}
					budget := job.size
					if budget > maxTextInfoFileBytes {
						budget = maxTextInfoFileBytes
					}
					if !memSem.acquire(budget, inspectStopped) {
						continue
					}
					res, ferr := inspectTextFile(job.fullPath, job.size, o.encoding, showBinary)
					memSem.release(budget)
					if job.online && ferr == nil && job.size <= maxTextInfoFileBytes {
						onlineTally.addRead()
					}
					if inspectStopped() {
						continue
					}
					recordResult(job.displayPath, res, ferr)
				}
			}()
		}
	}

	var walkErr error
	for _, t := range targets {
		if inspectStopped() {
			walkErr = errRunStopped
			break
		}
		if !t.isDir {
			if jobs != nil {
				jobs <- textInfoJob{fullPath: t.path, displayPath: t.path, size: t.size}
			} else {
				res, ferr := inspectTextFile(t.path, t.size, o.encoding, showBinary)
				recordResult(t.path, res, ferr)
			}
			continue
		}

		werr := walkDirParallel(walkWorkers, walkDirTask{dir: t.path, rel: "", depth: 1}, inspectStopped, inspectReadDir, func(task walkDirTask, des []os.DirEntry, rerr error) ([]walkDirTask, error) {
			if rerr != nil {
				if leaveOutWindowsOwn(t.path, task.dir) {
					return nil, nil
				}
				p := task.dir
				if task.rel != "" {
					p = slashRel(task.rel)
				}
				mu.Lock()
				rawUnreadables = append(rawUnreadables, rawUnreadable{path: p, err: rerr})
				mu.Unlock()
				return nil, nil
			}

			var (
				subs      []walkDirTask
				localUnr  []rawUnreadable
				localJobs []textInfoJob
			)
			for _, de := range des {
				if inspectStopped() {
					return nil, errRunStopped
				}
				name := de.Name()
				full := fsx.Child(task.dir, name)
				itemRel := name
				if task.rel != "" {
					itemRel = filepath.Join(task.rel, name)
				}
				relS := slashRel(itemRel)

				if leaveOutPagingFile(t.path, full) {
					continue
				}
				// The folder entry filters; only a file that passed is asked.
				fi, lerr := inspectEntryInfo(de)
				if lerr != nil {
					localUnr = append(localUnr, rawUnreadable{path: relS, err: lerr})
					continue
				}
				if fi.IsDir() {
					if !o.includeGit && strings.EqualFold(name, ".git") {
						continue
					}
					if isInspectReparseLink(full, fi) {
						continue
					}
					if o.maxDepth > 0 && task.depth >= o.maxDepth {
						continue
					}
					subs = append(subs, walkDirTask{dir: full, rel: itemRel, depth: task.depth + 1})
					continue
				}
				if !isInspectRegularFile(full, fi) || isPartialName(name) {
					continue
				}
				if !inspectrule.MatchName(o.names, name, relS) {
					continue
				}
				// The entry's size can be stale (open file, hard link).
				if fi, lerr = inspectLstat(full); lerr != nil {
					localUnr = append(localUnr, rawUnreadable{path: relS, err: lerr})
					continue
				}
				if !isInspectRegularFile(full, fi) {
					continue
				}
				display := relS
				if len(targets) > 1 {
					display = full
				}
				online := isOnlineOnly(fi)
				// A file over the inspection limit is not opened either way.
				if online && o.skipOnline && fi.Size() <= maxTextInfoFileBytes {
					onlineTally.addSkipped(display)
					continue
				}
				localJobs = append(localJobs, textInfoJob{fullPath: full, displayPath: display, size: fi.Size(), online: online})
			}

			if len(localUnr) > 0 {
				mu.Lock()
				rawUnreadables = append(rawUnreadables, localUnr...)
				mu.Unlock()
			}
			for _, job := range localJobs {
				if inspectStopped() {
					return nil, errRunStopped
				}
				if jobs != nil {
					jobs <- job
				} else {
					res, ferr := inspectTextFile(job.fullPath, job.size, o.encoding, showBinary)
					if job.online && ferr == nil && job.size <= maxTextInfoFileBytes {
						onlineTally.addRead()
					}
					recordResult(job.displayPath, res, ferr)
				}
			}
			return subs, nil
		})
		if werr != nil {
			walkErr = werr
			break
		}
	}

	if jobs != nil {
		close(jobs)
		if inspectStopped() && memSem != nil {
			memSem.cancel()
		}
		wg.Wait()
	}

	if walkErr != nil {
		return walkErr
	}
	if inspectStopped() {
		return errRunStopped
	}

	sort.Slice(rawUnreadables, func(i, j int) bool {
		li, lj := strings.ToLower(rawUnreadables[i].path), strings.ToLower(rawUnreadables[j].path)
		if li != lj {
			return li < lj
		}
		return rawUnreadables[i].path < rawUnreadables[j].path
	})
	for _, u := range rawUnreadables {
		reason := u.err.Error()
		unreadable = append(unreadable, unreadableEntry{Path: u.path, Reason: reason})
		runItem("unreadable", u.path, reason)
		causes.keep(u.err)
	}

	sort.Strings(mixedPaths)
	sort.Strings(brokenPaths)
	sort.Slice(allShown, func(i, j int) bool {
		return strings.ToLower(allShown[i].Path) < strings.ToLower(allShown[j].Path)
	})

	totalShown := len(allShown)
	truncated := false
	shown := allShown
	if o.limit > 0 && len(shown) > o.limit {
		shown = shown[:o.limit]
		truncated = true
	}

	onlineSkipped, onlineEntries := onlineTally.report()
	incomplete := len(unreadable) > 0 || onlineSkipped > 0
	runNumber("scannedFiles", scannedFiles)
	runNumber("textFiles", textFiles)
	runNumber("binaryFiles", binaryFiles)
	runNumber("mixedFiles", mixedFiles)
	runNumber("brokenFiles", brokenFiles)
	runNumber("issueFiles", issueFiles)
	runNumber("crlfFiles", crlfFiles)
	runNumber("lfFiles", lfFiles)
	runNumber("crFiles", crFiles)
	runNumber("noneEolFiles", noneEolFiles)
	runNumber("bomFiles", bomFiles)
	runNumber("unreadableCount", len(unreadable))

	runData("target", summarizeTargetList(o.targets))
	runData("isDir", anyDir)
	runData("incomplete", incomplete)
	runData("encodings", encCounts)
	runData("files", shown)
	runData("totalListed", totalShown)
	runData("truncated", truncated)
	if len(mixedPaths) > 0 {
		runData("mixedPaths", mixedPaths)
	}
	if len(brokenPaths) > 0 {
		runData("brokenPaths", brokenPaths)
	}
	if len(unreadable) > 0 {
		runData("unreadable", unreadable)
	}
	if onlineSkipped > 0 {
		runData("onlineOnly", onlineEntries)
	}

	if singleFileMode && len(shown) == 1 {
		r := shown[0]
		fmt.Printf("Text info: %s\n", r.Path)
		fmt.Printf("  Size: %s (%d B)\n", formatBytesInt64(r.SizeBytes), r.SizeBytes)
		if r.Binary {
			fmt.Printf("  Type: binary (%s)\n", r.BinaryReason)
			if r.Broken.NulCount > 0 {
				fmt.Printf("  Broken characters: %s\n", r.Broken.Describe())
			}
		} else {
			fmt.Printf("  Encoding: %s (BOM: %v)\n", r.Encoding.Name, r.Encoding.BOM)
			fmt.Printf("  Line endings: %s (mixed: %v, trailing: %s, lines: %d; CRLF=%d, LF=%d, CR=%d)\n",
				r.LineEndings, r.Mixed, r.TrailingNewline, r.LineCount, r.CRLFCount, r.LFCount, r.CRCount)
			if r.HasBroken {
				fmt.Printf("  Broken characters: %s\n", r.Broken.Describe())
			} else {
				fmt.Println("  Broken characters: none")
			}
		}
	} else {
		fmt.Printf("Text info for %s: %d file(s) scanned (%d text, %d binary)\n",
			summarizeTargetList(o.targets), scannedFiles, textFiles, binaryFiles)
		fmt.Printf("  Line endings: CRLF=%d, LF=%d, CR=%d, mixed=%d, none=%d | BOM=%d | broken=%d\n",
			crlfFiles, lfFiles, crFiles, mixedFiles, noneEolFiles, bomFiles, brokenFiles)
		if len(mixedPaths) > 0 {
			fmt.Printf("  Mixed line endings (%d):\n", len(mixedPaths))
			for _, mp := range mixedPaths {
				fmt.Printf("    %s\n", mp)
			}
		}
		if len(brokenPaths) > 0 {
			fmt.Printf("  Broken/unexpected characters (%d):\n", len(brokenPaths))
			for _, bp := range brokenPaths {
				fmt.Printf("    %s\n", bp)
			}
		}
		if len(shown) > 0 {
			fmt.Println("  Files:")
			for _, r := range shown {
				if r.Binary {
					fmt.Printf("    [binary] %s (%s)\n", r.Path, r.BinaryReason)
					continue
				}
				bomTag := ""
				if r.Encoding.BOM {
					bomTag = "+bom"
				}
				issueTag := ""
				if r.HasBroken {
					issueTag = " broken=" + r.Broken.Describe()
				}
				fmt.Printf("    %-14s %-6s lines=%d %s%s\n", r.Encoding.Name+bomTag, r.LineEndings, r.LineCount, r.Path, issueTag)
			}
			if truncated {
				fmt.Printf("  .. showing %d of %d matching file(s) (increase --limit to see more)\n", len(shown), totalShown)
			}
		}
	}

	if len(unreadable) > 0 {
		fmt.Printf("\nINCOMPLETE: %d path(s) could not be opened or read:\n", len(unreadable))
		for _, u := range unreadable {
			fmt.Printf("  %s: %s\n", u.Path, u.Reason)
		}
	}
	if incomplete {
		return causes.classify(fmt.Errorf("text-info incomplete: %d path(s) could not be read", len(unreadable)+onlineSkipped))
	}
	return nil
}
