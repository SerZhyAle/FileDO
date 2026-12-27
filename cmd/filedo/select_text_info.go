//go:build windows

package main

import (
	"errors"
	"fmt"
	"path/filepath"
	"sort"

	"filedo/fsx"
)

func parseSelectTextInfoArgs(args []string) (*textInfoOpts, error) {
	return parseTextInfoArgsMode(args, false)
}

func runSelectTextInfo(o *selectOpts, scan *selectScanResult, detailPath string, hl *HistoryLogger) error {
	to := o.textInfoOpts
	if to == nil {
		return exitClassf(10, "select --then text-info options are missing")
	}

	if isDryRun() {
		preview := make([]selectPreviewItem, 0, len(scan.matched))
		detailDoc := newSelectDetailDocument(scan, o, true)
		for _, entry := range scan.matched {
			abs := fsx.Under(scan.absRoot, filepath.FromSlash(entry.Path))
			preview = append(preview, selectPreviewItem{
				Path: abs, RelativePath: entry.Path, SizeBytes: entry.SizeBytes, ModTime: entry.ModTime, Action: "text-info",
			})
			detailDoc.Items = append(detailDoc.Items, selectDetailItem{
				Path: abs, RelativePath: entry.Path, SizeBytes: entry.SizeBytes, ModTime: entry.ModTime, Status: "planned",
			})
		}
		inlinePreview, previewTrunc := boundedSelectPreview(preview)
		runNumber("plannedFiles", int64(len(scan.matched)))
		runNumber("plannedBytes", scan.selectedBytes)
		runNumber("inspectedFiles", int64(0))
		runNumber("textFiles", int64(0))
		runNumber("binaryFiles", int64(0))
		runNumber("mixedFiles", int64(0))
		runNumber("brokenFiles", int64(0))
		runNumber("issueFiles", int64(0))
		runNumber("failedFiles", int64(0))
		runSetData(map[string]interface{}{
			"dryRun":           true,
			"undoFeasible":     false,
			"undoStorage":      "none",
			"preview":          inlinePreview,
			"previewTotal":     len(preview),
			"previewTruncated": previewTrunc,
		})
		if detailPath != "" {
			if werr := writeSelectDetailFile(detailPath, o.overwrite, detailDoc); werr != nil {
				return werr
			}
			runDetailFile(detailPath)
		}
		fmt.Printf("Dry run (select text-info): would inspect %d file(s) (%s); nothing read.\n",
			len(scan.matched), formatBytesInt64(scan.selectedBytes))
		return selectIncompleteErr(scan)
	}

	// Match folder-mode text-info: only count NUL bytes across a binary file
	// when its entry will actually be shown.
	showBinary := !to.onlyMixed && !to.onlyIssues && to.includeBinary

	type textInfoItemRes struct {
		res     textFileAnalysis
		skipped bool
		online  bool
		done    bool
		err     error
	}
	results := make([]textInfoItemRes, len(scan.matched))
	workers := workersForPaths(WorkloadCPURead, scan.absRoot)
	var memSem *byteSemaphore
	if workers > 1 {
		memSem = newByteSemaphore(scaledByteLimit(64<<20, 256<<20, 16<<20))
	}

	runStep("text-info", fmt.Sprintf("Inspecting text info for %d selected file(s)", len(scan.matched)))
	parallelForEach(workers, scan.matched, inspectStopped, func(idx int, entry listFileEntry) {
		abs := fsx.Under(scan.absRoot, filepath.FromSlash(entry.Path))
		size := entry.SizeBytes
		online := false
		if to.skipOnline {
			fi, lerr := inspectLstat(abs)
			if lerr != nil {
				results[idx] = textInfoItemRes{done: true, err: lerr}
				return
			}
			size = fi.Size()
			online = isOnlineOnly(fi)
			if online && size <= maxTextInfoFileBytes {
				results[idx] = textInfoItemRes{done: true, skipped: true, online: true}
				return
			}
		}

		budget := size
		if budget > maxTextInfoFileBytes {
			budget = maxTextInfoFileBytes
		}
		if memSem != nil {
			if !memSem.acquire(budget, inspectStopped) {
				return
			}
			defer memSem.release(budget)
		}

		res, err := inspectTextFile(abs, size, to.encoding, showBinary)
		if inspectStopped() && err == nil {
			return
		}
		results[idx] = textInfoItemRes{res: res, online: online, done: true, err: err}
	})

	stopped := inspectStopped()
	detailDoc := newSelectDetailDocument(scan, o, false)
	var (
		allShown       []textFileAnalysis
		mixedPaths     []string
		brokenPaths    []string
		actionCauses   causeKeeper
		onlineTally    onlineOnlyTally
		inspectedFiles int64
		textFiles      int64
		binaryFiles    int64
		mixedFiles     int64
		brokenFiles    int64
		issueFiles     int64
		crlfFiles      int64
		lfFiles        int64
		crFiles        int64
		noneEolFiles   int64
		bomFiles       int64
		failedFiles    int64
	)
	encCounts := make(map[string]int)

	for i, entry := range scan.matched {
		abs := fsx.Under(scan.absRoot, filepath.FromSlash(entry.Path))
		r := results[i]
		if !r.done {
			if stopped {
				detailDoc.Items = append(detailDoc.Items, selectDetailItem{
					Path: abs, RelativePath: entry.Path, SizeBytes: entry.SizeBytes, ModTime: entry.ModTime,
					Status: "skipped", Reason: "stopped",
				})
			}
			continue
		}
		if errors.Is(r.err, errRunStopped) {
			stopped = true
			detailDoc.Items = append(detailDoc.Items, selectDetailItem{
				Path: abs, RelativePath: entry.Path, SizeBytes: entry.SizeBytes, ModTime: entry.ModTime,
				Status: "skipped", Reason: "stopped",
			})
			continue
		}
		if r.skipped && r.online {
			onlineTally.addSkipped(entry.Path)
			detailDoc.Items = append(detailDoc.Items, selectDetailItem{
				Path: abs, RelativePath: entry.Path, SizeBytes: entry.SizeBytes, ModTime: entry.ModTime,
				Status: "skipped", Reason: "online-only",
			})
			continue
		}
		if r.err != nil {
			failedFiles++
			runItem("failed", abs, r.err.Error())
			actionCauses.keep(r.err)
			detailDoc.Items = append(detailDoc.Items, selectDetailItem{
				Path: abs, RelativePath: entry.Path, SizeBytes: entry.SizeBytes, ModTime: entry.ModTime,
				Status: "failed", Reason: r.err.Error(),
			})
			continue
		}

		res := r.res
		res.Path = entry.Path
		inspectedFiles++
		if res.Binary {
			binaryFiles++
			encCounts["binary"]++
			if showBinary {
				allShown = append(allShown, res)
			}
			detailDoc.Items = append(detailDoc.Items, selectDetailItem{
				Path: abs, RelativePath: entry.Path, SizeBytes: res.SizeBytes, ModTime: entry.ModTime,
				Status: "binary", Reason: res.BinaryReason,
			})
			continue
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
			mixedPaths = append(mixedPaths, entry.Path)
		case "none":
			noneEolFiles++
		}
		if res.HasBroken {
			brokenFiles++
			brokenPaths = append(brokenPaths, entry.Path)
		}
		if res.Mixed || res.HasBroken {
			issueFiles++
		}

		include := true
		switch {
		case to.onlyMixed:
			include = res.Mixed
		case to.onlyIssues:
			include = res.Mixed || res.HasBroken
		}
		if include {
			allShown = append(allShown, res)
		}
		detailDoc.Items = append(detailDoc.Items, selectDetailItem{
			Path: abs, RelativePath: entry.Path, SizeBytes: res.SizeBytes, ModTime: entry.ModTime,
			Status: "inspected",
		})
	}

	if stopped {
		if detailPath != "" {
			detailDoc.Incomplete = true
			if werr := writeSelectDetailFile(detailPath, o.overwrite, detailDoc); werr == nil {
				runDetailFile(detailPath)
			}
		}
		if guardTimeBudgetExpired() && !runStopRequested() {
			runNumber("inspectedFiles", inspectedFiles)
			runNumber("textFiles", textFiles)
			runNumber("binaryFiles", binaryFiles)
			runNumber("failedFiles", failedFiles)
			return guardBudgetErr(fmt.Sprintf("inspected %d of %d selected file(s)", inspectedFiles, len(scan.matched)))
		}
		fmt.Println("Stopped before completion.")
		return errRunStopped
	}

	sort.Strings(mixedPaths)
	sort.Strings(brokenPaths)

	totalShown := len(allShown)
	limitTrunc := false
	shown := allShown
	if to.limit > 0 && len(shown) > to.limit {
		shown = shown[:to.limit]
		limitTrunc = true
	}

	inlineFiles := shown
	filesTrunc := false
	if detailPath != "" && len(inlineFiles) > maxSelectInlineItems {
		inlineFiles = inlineFiles[:maxSelectInlineItems]
		filesTrunc = true
	}

	onlineSkipped, onlineEntries := onlineTally.report()
	incomplete := len(scan.unreadable) > 0 || onlineSkipped > 0 || failedFiles > 0
	detailDoc.Incomplete = incomplete

	runNumber("inspectedFiles", inspectedFiles)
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
	runNumber("failedFiles", failedFiles)

	data := map[string]interface{}{
		"incomplete":  incomplete,
		"encodings":   encCounts,
		"files":       inlineFiles,
		"totalListed": totalShown,
		"truncated":   scan.truncated || limitTrunc,
	}
	if filesTrunc {
		data["filesTruncated"] = true
		data["filesTotal"] = totalShown
	}
	if len(mixedPaths) > 0 {
		data["mixedPaths"] = mixedPaths
	}
	if len(brokenPaths) > 0 {
		data["brokenPaths"] = brokenPaths
	}
	if onlineSkipped > 0 {
		data["onlineOnly"] = onlineEntries
	}
	runSetData(data)

	fmt.Printf("Text info (select): %d selected file(s) inspected (%d text, %d binary, %d failed)\n",
		inspectedFiles, textFiles, binaryFiles, failedFiles)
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
		if limitTrunc {
			fmt.Printf("  .. showing %d of %d matching file(s) (increase --limit to see more)\n", len(shown), totalShown)
		}
	}
	runSummary(fmt.Sprintf("Text info: %d inspected (%d text, %d binary, %d issues, %d failed)",
		inspectedFiles, textFiles, binaryFiles, issueFiles, failedFiles))

	if detailPath != "" {
		if werr := writeSelectDetailFile(detailPath, o.overwrite, detailDoc); werr != nil {
			return werr
		}
		runDetailFile(detailPath)
	}
	if failedFiles > 0 {
		return actionCauses.classify(fmt.Errorf("select text-info completed with %d failed file(s)", failedFiles))
	}
	if onlineSkipped > 0 {
		return actionCauses.classify(fmt.Errorf("select text-info incomplete: %d online-only file(s) skipped", onlineSkipped))
	}
	return selectIncompleteErr(scan)
}
