//go:build windows

package main

import (
	"errors"
	"fmt"
	"path/filepath"

	"filedo/fsx"
)

func parseSelectReadTextArgs(args []string) (*readTextOpts, error) {
	return parseReadTextArgsMode(args, false)
}

func runSelectReadText(o *selectOpts, scan *selectScanResult, detailPath string, hl *HistoryLogger) error {
	ro := o.readTextOpts
	if ro == nil {
		return exitClassf(10, "select --then read-text options are missing")
	}

	if isDryRun() {
		preview := make([]selectPreviewItem, 0, len(scan.matched))
		detailDoc := newSelectDetailDocument(scan, o, true)
		for _, entry := range scan.matched {
			abs := fsx.Under(scan.absRoot, filepath.FromSlash(entry.Path))
			preview = append(preview, selectPreviewItem{
				Path: abs, RelativePath: entry.Path, SizeBytes: entry.SizeBytes, ModTime: entry.ModTime, Action: "read-text",
			})
			detailDoc.Items = append(detailDoc.Items, selectDetailItem{
				Path: abs, RelativePath: entry.Path, SizeBytes: entry.SizeBytes, ModTime: entry.ModTime, Status: "planned",
			})
		}
		inlinePreview, previewTrunc := boundedSelectPreview(preview)
		runNumber("plannedFiles", int64(len(scan.matched)))
		runNumber("plannedBytes", scan.selectedBytes)
		runNumber("partsRead", int64(0))
		runNumber("partsFailed", int64(0))
		runNumber("outputBytes", int64(0))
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
		fmt.Printf("Dry run (select read-text): would read %d file(s) (%s); nothing read.\n",
			len(scan.matched), formatBytesInt64(scan.selectedBytes))
		return selectIncompleteErr(scan)
	}

	rtOpts := *ro
	if rtOpts.maxBytes == 0 {
		if gMax := activeGuardrails().MaxBytes; gMax > 0 {
			rtOpts.maxBytes = gMax
		}
	}
	var shared []readTextRange
	if len(ro.targets) > 0 {
		shared = ro.targets[0].ranges
	}
	rtOpts.targets = make([]readTextTarget, len(scan.matched))
	for i, entry := range scan.matched {
		rtOpts.targets[i] = readTextTarget{
			path:   fsx.Under(scan.absRoot, filepath.FromSlash(entry.Path)),
			ranges: shared,
		}
	}
	if len(rtOpts.targets) > 0 {
		rtOpts.target = rtOpts.targets[0].path
	}

	detailDoc := newSelectDetailDocument(scan, o, false)
	reported := make([]bool, len(scan.matched))
	var onPart func(int, string, error)
	if detailPath != "" {
		onPart = func(idx int, _ string, err error) {
			if idx < 0 || idx >= len(scan.matched) {
				return
			}
			reported[idx] = true
			entry := scan.matched[idx]
			abs := fsx.Under(scan.absRoot, filepath.FromSlash(entry.Path))
			item := selectDetailItem{
				Path:         abs,
				RelativePath: entry.Path,
				SizeBytes:    entry.SizeBytes,
				ModTime:      entry.ModTime,
				Status:       "read",
			}
			if err != nil {
				item.Status = "failed"
				item.Reason = formatCLIError(err)
			}
			detailDoc.Items = append(detailDoc.Items, item)
		}
	}

	runErr := runReadTextPartsHook(&rtOpts, onPart)
	if detailPath != "" {
		if errors.Is(runErr, errRunStopped) {
			for i, entry := range scan.matched {
				if reported[i] {
					continue
				}
				abs := fsx.Under(scan.absRoot, filepath.FromSlash(entry.Path))
				detailDoc.Items = append(detailDoc.Items, selectDetailItem{
					Path:         abs,
					RelativePath: entry.Path,
					SizeBytes:    entry.SizeBytes,
					ModTime:      entry.ModTime,
					Status:       "skipped",
					Reason:       "stopped",
				})
			}
		}
		if werr := writeSelectDetailFile(detailPath, o.overwrite, detailDoc); werr != nil && runErr == nil {
			return werr
		}
		runDetailFile(detailPath)
	}
	if runErr != nil {
		return runErr
	}
	return selectIncompleteErr(scan)
}
