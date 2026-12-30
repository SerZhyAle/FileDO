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
	"time"

	"filedo/callstat"
	"filedo/fsx"
)

// Cross-computer copy and move orchestrator (FILEDO-1810).
//
// Coordinates resumable, SHA-256-verified, atomic transfers across:
//   - local -> configured Windows SSH remote computer (FDX1 PUT)
//   - configured Windows SSH remote computer -> local (FDX1 GET with local
//     <target>.filedo-partial + statedir/copy_resume/ sidecar)
//   - remoteA -> remoteB (stream-relayed through bounded local memory chunks
//     from remoteA FDX1 GET to remoteB FDX1 PUT, zero full-file local staging)
//
// Safety invariants:
//   - Android hosts (kind:"android" or adb/adb:<serial>) are refused with exit
//     class 10 pointing to single-host --host.
//   - Unconditional read-only folder enforcement runs before any transfer or
//     mutation (including dry-run and missing yes): on the destination computer
//     whenever destination is remote with readOnly folders, and on the source
//     computer whenever command is move/move_batch and source is remote with
//     readOnly folders. Copy FROM a readOnly folder to a writable destination
//     remains allowed.
//   - Permanent cross-computer move/move_batch requires yes (unless dry-run)
//     and deletes each source file only after its destination copy is SHA-256
//     verified and atomically committed.
//   - Mid-transfer transport drops keep partial/resume state intact without
//     creating or corrupting the final file and return exit 15 (retried: false).
//   - Ambiguous commits (drop after PUT_FINISH) and drops during post-commit
//     source deletion emit status "unknown", exitCode 15, retried: false, and
//     remoteState "unknown" without ever retrying automatically.
//   - Zero startup cost (no init, no package-level regexp/crc32 setup).

var crossHostProgressInterval = 250 * time.Millisecond

// crossHostProgressFunc receives monotonic transfer progress updates.
type crossHostProgressFunc func(doneItems, totalItems, doneBytes, totalBytes int64, message string)

// crossHostTransferRequest describes one cross-computer copy, move,
// copy_batch, or move_batch invocation.
type crossHostTransferRequest struct {
	Command       string
	FromHost      string
	ToHost        string
	Sources       []string
	Destination   string
	To            string
	Items         []mapFromRow
	Replace       bool
	CreateParents bool
	VerifySha256  bool
	Yes           bool
	DryRun        bool
	NoHistory     bool
	Origin        string
	FullCommand   string
	ChunkBytes    int
}

type xferDirPlan struct {
	srcPath string
	dstPath string
	modTime time.Time
	empty   bool
	fromIdx int // index of top-level source entry
}

type xferFilePlan struct {
	rowIndex     int
	srcPath      string
	dstPath      string
	size         int64
	modTime      time.Time
	expectSha256 string
	fromDir      bool
	fromIdx      int
}

type xferTransferOutcome struct {
	size        int64
	sha256Hex   string
	resumedFrom int64
	// commitAmbiguous is true when PUT_FINISH was sent and transport dropped
	// before PUT_DONE arrived; source must never be deleted in that case.
	commitAmbiguous bool
	// preCommitDrop is true when transport dropped before commit; partial and
	// resume state are kept intact for retry.
	preCommitDrop bool
}

type crossHostProgressReporter struct {
	fn         crossHostProgressFunc
	totalItems int64
	totalBytes int64
	lastItems  int64
	lastBytes  int64
	lastEmit   time.Time
	started    bool
}

func newCrossHostProgressReporter(fn crossHostProgressFunc, totalItems, totalBytes int64) *crossHostProgressReporter {
	return &crossHostProgressReporter{
		fn:         fn,
		totalItems: totalItems,
		totalBytes: totalBytes,
	}
}

func (r *crossHostProgressReporter) emit(doneItems, doneBytes int64, msg string, force bool) {
	if r == nil || r.fn == nil {
		return
	}
	if doneItems < r.lastItems {
		doneItems = r.lastItems
	}
	if doneBytes < r.lastBytes {
		doneBytes = r.lastBytes
	}
	if r.totalItems >= 0 && doneItems > r.totalItems {
		doneItems = r.totalItems
	}
	if r.totalBytes >= 0 && doneBytes > r.totalBytes {
		doneBytes = r.totalBytes
	}
	now := time.Now()
	if !force && r.started {
		if doneBytes == r.lastBytes && doneItems == r.lastItems {
			return
		}
		if r.lastBytes > 0 && now.Sub(r.lastEmit) < crossHostProgressInterval {
			return
		}
	}
	r.started = true
	r.lastEmit = now
	r.lastItems = doneItems
	r.lastBytes = doneBytes
	r.fn(doneItems, r.totalItems, doneBytes, r.totalBytes, msg)
}

// runCrossHostTransfer executes a cross-computer copy, move, copy_batch, or
// move_batch operation between local and/or configured Windows SSH hosts.
func runCrossHostTransfer(
	ctx context.Context,
	pool *remoteMCPPool,
	xferFactory *remoteXferClientFactory,
	req crossHostTransferRequest,
	onProgress crossHostProgressFunc,
) (machineAnswer, error) {
	if ctx == nil {
		ctx = context.Background()
	}
	started := time.Now()

	cmd, isMove, isBatch, err := normalizeCrossHostTransferCommand(req.Command)
	if err != nil {
		hostLabel := crossHostLabelFor(req.FromHost, req.ToHost)
		return buildCrossHostTransferErrorAnswer(cmd, hostLabel, req, started, err, nil), err
	}

	from, to, hostLabel, err := resolveCrossHostTransferEndpoints(pool, req.FromHost, req.ToHost, cmd)
	if err != nil {
		ans := buildCrossHostTransferErrorAnswer(cmd, hostLabel, req, started, err, nil)
		recordCrossHostTransferHistory(hostLabel, cmd, from.name, to.name, req, nil, ans, started)
		return ans, err
	}

	if from.isLocal && to.isLocal {
		err := &jsonRefusalError{
			code:   10,
			reason: reasonBadArgument,
			err:    fmt.Errorf("cross-computer %s requires at least one remote computer (use local %s when both endpoints are local)", cmd, cmd),
		}
		ans := buildCrossHostTransferErrorAnswer(cmd, hostLabel, req, started, err, nil)
		recordCrossHostTransferHistory(hostLabel, cmd, from.name, to.name, req, nil, ans, started)
		return ans, err
	}
	if !from.isLocal && !to.isLocal && strings.EqualFold(from.host.Name, to.host.Name) {
		err := &jsonRefusalError{
			code:   10,
			reason: reasonBadArgument,
			err:    fmt.Errorf("cross-computer %s requires two different computers (use --host %s for same-host %s)", cmd, from.host.Name, cmd),
		}
		ans := buildCrossHostTransferErrorAnswer(cmd, hostLabel, req, started, err, nil)
		recordCrossHostTransferHistory(hostLabel, cmd, from.name, to.name, req, nil, ans, started)
		return ans, err
	}

	validatedItems, err := validateCrossHostTransferRequest(cmd, isMove, isBatch, req)
	if err != nil {
		ans := buildCrossHostTransferErrorAnswer(cmd, hostLabel, req, started, err, nil)
		recordCrossHostTransferHistory(hostLabel, cmd, from.name, to.name, req, nil, ans, started)
		return ans, err
	}

	// Unconditional read-only folder enforcement before any confirmation check,
	// dry-run preview, transfer connection, or mutation. No flag lifts refusal.
	if err := guardCrossHostTransferReadOnly(ctx, pool, cmd, from, to, req, validatedItems, isMove, isBatch); err != nil {
		ans := buildCrossHostTransferErrorAnswer(cmd, hostLabel, req, started, err, nil)
		recordCrossHostTransferHistory(hostLabel, cmd, from.name, to.name, req, nil, ans, started)
		return ans, err
	}

	// Cross-computer move is always permanent (no Recycle Bin): require yes
	// before transferring anything unless running dry-run.
	if isMove && !req.Yes && !req.DryRun {
		err := &jsonRefusalError{
			code:        10,
			reason:      reasonNeedsConfirmation,
			allowOption: "yes",
			err:         fmt.Errorf("cross-computer %s permanently removes source files after verified transfer (without the Recycle Bin); pass yes to confirm", cmd),
		}
		ans := buildCrossHostTransferErrorAnswer(cmd, hostLabel, req, started, err, nil)
		recordCrossHostTransferHistory(hostLabel, cmd, from.name, to.name, req, nil, ans, started)
		return ans, err
	}

	ownsFactory := false
	if xferFactory == nil {
		xferFactory = newRemoteXferClientFactory(remoteXferClientFactoryOptions{})
		ownsFactory = true
	}
	if ownsFactory {
		defer xferFactory.Close()
	}

	var srcClient, dstClient *remoteXferClient
	defer func() {
		if srcClient != nil {
			_ = srcClient.Close()
		}
		if dstClient != nil {
			_ = dstClient.Close()
		}
	}()

	ensureSrcClient := func() (*remoteXferClient, error) {
		if from.isLocal {
			return nil, nil
		}
		if srcClient == nil {
			c, oerr := xferFactory.Open(ctx, from.host)
			if oerr != nil {
				return nil, oerr
			}
			srcClient = c
		}
		return srcClient, nil
	}
	reopenSrcClient := func() (*remoteXferClient, error) {
		if from.isLocal {
			return nil, nil
		}
		if srcClient != nil {
			_ = srcClient.Close()
			srcClient = nil
		}
		c, oerr := xferFactory.Open(ctx, from.host)
		if oerr != nil {
			return nil, oerr
		}
		srcClient = c
		return srcClient, nil
	}
	ensureDstClient := func() (*remoteXferClient, error) {
		if to.isLocal {
			return nil, nil
		}
		if dstClient == nil {
			c, oerr := xferFactory.Open(ctx, to.host)
			if oerr != nil {
				return nil, oerr
			}
			dstClient = c
		}
		return dstClient, nil
	}

	if !from.isLocal {
		if _, oerr := ensureSrcClient(); oerr != nil {
			cliErr := remoteXferErrorToCLI(from.name, oerr)
			ans := buildCrossHostTransferErrorAnswer(cmd, hostLabel, req, started, cliErr, nil)
			recordCrossHostTransferHistory(hostLabel, cmd, from.name, to.name, req, nil, ans, started)
			return ans, cliErr
		}
	}
	if !to.isLocal {
		if _, oerr := ensureDstClient(); oerr != nil {
			cliErr := remoteXferErrorToCLI(to.name, oerr)
			ans := buildCrossHostTransferErrorAnswer(cmd, hostLabel, req, started, cliErr, nil)
			recordCrossHostTransferHistory(hostLabel, cmd, from.name, to.name, req, nil, ans, started)
			return ans, cliErr
		}
	}

	// Build complete file and directory transfer plan.
	files, filePlans, dirPlans, topSrcIsDir, totalBytes, planErr := planCrossHostTransfer(
		ctx, from, to, srcClient, dstClient, cmd, req, validatedItems, isBatch,
	)
	if planErr != nil {
		cliErr := remoteXferErrorToCLI(planErrorHost(from, to), planErr)
		var data map[string]interface{}
		if len(files) > 0 {
			data = map[string]interface{}{"files": files}
		}
		ans := buildCrossHostTransferErrorAnswer(cmd, hostLabel, req, started, cliErr, data)
		recordCrossHostTransferHistory(hostLabel, cmd, from.name, to.name, req, nil, ans, started)
		return ans, cliErr
	}

	// Guard expanded folder destination paths too so a pre-existing junction
	// inside a destination subfolder cannot redirect writes into readOnly.
	if !to.isLocal && len(to.host.ReadOnly) > 0 && !isBatch {
		extra := make([]remoteReadOnlyTarget, 0, len(dirPlans)+len(filePlans))
		for _, d := range dirPlans {
			extra = append(extra, remoteReadOnlyTarget{Path: d.dstPath, Mode: remoteCheckAtOrUnderAndParent})
		}
		for _, f := range filePlans {
			extra = append(extra, remoteReadOnlyTarget{Path: f.dstPath, Mode: remoteCheckAtOrUnderAndParent})
		}
		if len(extra) > 0 {
			if gerr := guardRemoteReadOnly(ctx, to.host, pool, remoteReadOnlyRequest{Operation: cmd, Targets: extra}); gerr != nil {
				ans := buildCrossHostTransferErrorAnswer(cmd, hostLabel, req, started, gerr, map[string]interface{}{"files": files})
				recordCrossHostTransferHistory(hostLabel, cmd, from.name, to.name, req, nil, ans, started)
				return ans, gerr
			}
		}
	}

	// Preflight all destination conflicts before creating directories or writing
	// any file so replace=false refuses cleanly without partial side effects.
	dstSeen := make(map[string]int, len(filePlans))
	for i, fp := range filePlans {
		dstKey := strings.ToLower(strings.ReplaceAll(fp.dstPath, "/", `\`))
		if prev, dup := dstSeen[dstKey]; dup {
			err := &jsonRefusalError{
				code:   10,
				reason: reasonBadArgument,
				err:    fmt.Errorf("duplicate destination path %q (conflicts with item %d)", fp.dstPath, prev+1),
			}
			files[fp.rowIndex].Status = "refused"
			files[fp.rowIndex].Error = err.Error()
			ans := buildCrossHostTransferErrorAnswer(cmd, hostLabel, req, started, err, map[string]interface{}{"files": files})
			recordCrossHostTransferHistory(hostLabel, cmd, from.name, to.name, req, nil, ans, started)
			return ans, err
		}
		dstSeen[dstKey] = i

		st, serr := statCrossHostPath(ctx, to, dstClient, fp.dstPath)
		if serr != nil {
			cliErr := remoteXferErrorToCLI(to.name, serr)
			files[fp.rowIndex].Status = "failed"
			files[fp.rowIndex].Error = cliErr.Error()
			ans := buildCrossHostTransferErrorAnswer(cmd, hostLabel, req, started, cliErr, map[string]interface{}{"files": files})
			recordCrossHostTransferHistory(hostLabel, cmd, from.name, to.name, req, nil, ans, started)
			return ans, cliErr
		}
		if st.Exists {
			if st.IsDir {
				hint := "; use destination to put the source into that folder"
				if req.Origin == "cli" {
					hint = "; pass --into to put the source into that folder"
				}
				err := &jsonRefusalError{
					code:   10,
					reason: reasonBadArgument,
					err:    fmt.Errorf("destination %q on %s is a directory, not a file%s", fp.dstPath, to.name, hint),
				}
				files[fp.rowIndex].Status = "refused"
				files[fp.rowIndex].Error = err.Error()
				ans := buildCrossHostTransferErrorAnswer(cmd, hostLabel, req, started, err, map[string]interface{}{"files": files})
				recordCrossHostTransferHistory(hostLabel, cmd, from.name, to.name, req, nil, ans, started)
				return ans, err
			}
			if !req.Replace {
				err := &jsonRefusalError{
					code:        10,
					reason:      reasonNeedsConfirmation,
					allowOption: "replace",
					err:         fmt.Errorf("destination %q on %s already exists; pass replace to overwrite", fp.dstPath, to.name),
				}
				files[fp.rowIndex].Status = "refused"
				files[fp.rowIndex].Error = err.Error()
				ans := buildCrossHostTransferErrorAnswer(cmd, hostLabel, req, started, err, map[string]interface{}{"files": files})
				recordCrossHostTransferHistory(hostLabel, cmd, from.name, to.name, req, nil, ans, started)
				return ans, err
			}
		}
	}

	// Also verify any planned directory target is not blocked by an existing file.
	for _, dp := range dirPlans {
		st, serr := statCrossHostPath(ctx, to, dstClient, dp.dstPath)
		if serr != nil {
			cliErr := remoteXferErrorToCLI(to.name, serr)
			ans := buildCrossHostTransferErrorAnswer(cmd, hostLabel, req, started, cliErr, map[string]interface{}{"files": files})
			recordCrossHostTransferHistory(hostLabel, cmd, from.name, to.name, req, nil, ans, started)
			return ans, cliErr
		}
		if st.Exists && !st.IsDir {
			err := &jsonRefusalError{
				code:   10,
				reason: reasonBadArgument,
				err:    fmt.Errorf("destination folder %q on %s already exists as a file", dp.dstPath, to.name),
			}
			ans := buildCrossHostTransferErrorAnswer(cmd, hostLabel, req, started, err, map[string]interface{}{"files": files})
			recordCrossHostTransferHistory(hostLabel, cmd, from.name, to.name, req, nil, ans, started)
			return ans, err
		}
	}

	// Refuse an existing regular file when destination explicitly names a folder (even in --dry-run).
	if !isBatch && req.Destination != "" {
		st, serr := statCrossHostPath(ctx, to, dstClient, req.Destination)
		if serr != nil {
			cliErr := remoteXferErrorToCLI(to.name, serr)
			ans := buildCrossHostTransferErrorAnswer(cmd, hostLabel, req, started, cliErr, map[string]interface{}{"files": files})
			recordCrossHostTransferHistory(hostLabel, cmd, from.name, to.name, req, nil, ans, started)
			return ans, cliErr
		}
		if st.Exists && !st.IsDir {
			msg := fmt.Sprintf("destination %q on %s is a file; give a folder for destination or use to for an exact file path", req.Destination, to.name)
			if req.Origin == "cli" {
				msg = fmt.Sprintf("destination %q on %s is a file; give a folder for --into or use --to for an exact file path", req.Destination, to.name)
			}
			err := &jsonRefusalError{
				code:   10,
				reason: reasonBadArgument,
				err:    errors.New(msg),
			}
			ans := buildCrossHostTransferErrorAnswer(cmd, hostLabel, req, started, err, map[string]interface{}{"files": files})
			recordCrossHostTransferHistory(hostLabel, cmd, from.name, to.name, req, nil, ans, started)
			return ans, err
		}
	}

	// Dry-run stops here after resolution, read-only guards, and conflict checks.
	if req.DryRun {
		for i := range files {
			if files[i].Status == "" {
				files[i].Status = "planned"
			}
		}
		countKey := "itemsCopied"
		bytesKey := "copiedBytes"
		if isMove {
			countKey = "itemsMoved"
			bytesKey = "movedBytes"
		}
		nums := map[string]interface{}{
			"items":       len(filePlans),
			countKey:      0,
			"itemsFailed": 0,
			bytesKey:      int64(0),
			"dirsPlanned": len(dirPlans),
		}
		data := map[string]interface{}{
			"fromHost": from.name,
			"toHost":   to.name,
			"dryRun":   true,
			"files":    files,
		}
		finished := time.Now()
		ans := machineAnswer{
			SchemaVersion: SchemaVersion,
			Command:       cmd,
			Host:          hostLabel,
			Status:        "done",
			Verdict:       string(VerdictDone),
			ExitCode:      0,
			Message:       fmt.Sprintf("dry-run: %d file(s) and %d folder(s) planned from %s to %s", len(filePlans), len(dirPlans), from.name, to.name),
			ElapsedMs:     max(0, finished.Sub(started).Milliseconds()),
			StartedAt:     started.UTC().Format(time.RFC3339Nano),
			FinishedAt:    finished.UTC().Format(time.RFC3339Nano),
			Numbers:       nums,
			Data:          data,
		}
		recordCrossHostTransferHistory(hostLabel, cmd, from.name, to.name, req, nums, ans, started)
		return ans, nil
	}

	// Ensure destination root folder exists for folder-destination copy/move.
	dirsCreated := 0
	if !isBatch && req.Destination != "" {
		if err := mkdirCrossHost(ctx, to, dstClient, req.Destination, time.Time{}); err != nil {
			cliErr := remoteXferErrorToCLI(to.name, err)
			ans := buildCrossHostTransferErrorAnswer(cmd, hostLabel, req, started, cliErr, map[string]interface{}{"files": files})
			recordCrossHostTransferHistory(hostLabel, cmd, from.name, to.name, req, nil, ans, started)
			return ans, cliErr
		}
	}
	// Create planned directory tree top-down before transferring files.
	sortedCreateDirs := make([]xferDirPlan, len(dirPlans))
	copy(sortedCreateDirs, dirPlans)
	sort.Slice(sortedCreateDirs, func(i, j int) bool {
		if len(sortedCreateDirs[i].dstPath) != len(sortedCreateDirs[j].dstPath) {
			return len(sortedCreateDirs[i].dstPath) < len(sortedCreateDirs[j].dstPath)
		}
		return sortedCreateDirs[i].dstPath < sortedCreateDirs[j].dstPath
	})
	for _, dp := range sortedCreateDirs {
		if err := mkdirCrossHost(ctx, to, dstClient, dp.dstPath, time.Time{}); err != nil {
			cliErr := remoteXferErrorToCLI(to.name, err)
			ans := buildCrossHostTransferErrorAnswer(cmd, hostLabel, req, started, cliErr, map[string]interface{}{"files": files})
			recordCrossHostTransferHistory(hostLabel, cmd, from.name, to.name, req, nil, ans, started)
			return ans, cliErr
		}
		dirsCreated++
	}

	totalItems := int64(len(filePlans))
	reporter := newCrossHostProgressReporter(onProgress, totalItems, totalBytes)
	if totalItems > 0 {
		reporter.emit(0, 0, fmt.Sprintf("transferring %d file(s) from %s to %s", totalItems, from.name, to.name), true)
	}

	var (
		doneItems    int64
		doneBytes    int64
		resumedFiles int
		failedCount  int
		firstErr     error
		firstUnknown bool
		srcFailedIdx = make(map[int]bool)
	)
	for _, fp := range filePlans {
		if err := ctx.Err(); err != nil {
			files[fp.rowIndex].Status = "not-run"
			if firstErr == nil {
				firstErr = errRunStopped
			}
			failedCount++
			srcFailedIdx[fp.fromIdx] = true
			continue
		}
		baseBytes := doneBytes
		fileMsg := fmt.Sprintf("%s %s -> %s", cmd, fp.srcPath, fp.dstPath)
		onFileBytes := func(fileDone int64) {
			reporter.emit(doneItems, baseBytes+fileDone, fileMsg, false)
		}
		createParents := req.CreateParents || fp.fromDir

		var out xferTransferOutcome
		var terr error
		switch {
		case from.isLocal && !to.isLocal:
			dstC, derr := ensureDstClient()
			if derr != nil {
				terr = derr
			} else {
				out, terr = transferLocalToRemote(ctx, dstC, fp, req.Replace, createParents, req.ChunkBytes, onFileBytes)
			}
		case !from.isLocal && to.isLocal:
			out, terr = transferRemoteToLocal(ctx, from, ensureSrcClient, reopenSrcClient, fp, req.Replace, createParents, req.ChunkBytes, onFileBytes)
		default:
			out, terr = transferRemoteToRemote(ctx, from, to, ensureSrcClient, reopenSrcClient, ensureDstClient, fp, req.Replace, createParents, req.ChunkBytes, onFileBytes)
		}

		if terr != nil {
			failedCount++
			srcFailedIdx[fp.fromIdx] = true
			if out.commitAmbiguous {
				files[fp.rowIndex].Status = remoteUnknownDropStatus
				files[fp.rowIndex].Error = terr.Error()
				ans := buildCrossHostUnknownDropAnswer(cmd, hostLabel, from.name, to.name, terr, started, files, doneItems, failedCount, doneBytes, isMove, dirsCreated, resumedFiles, req)
				recordCrossHostTransferHistory(hostLabel, cmd, from.name, to.name, req, ans.Numbers, ans, started)
				return ans, exitClassf(remoteUnknownDropExitCode, "%s", ans.Message)
			}
			if out.preCommitDrop {
				files[fp.rowIndex].Status = "failed"
				files[fp.rowIndex].Error = terr.Error()
				ans := buildCrossHostPreCommitDropAnswer(cmd, hostLabel, from.name, to.name, terr, started, files, doneItems, failedCount, doneBytes, isMove, dirsCreated, resumedFiles, req)
				recordCrossHostTransferHistory(hostLabel, cmd, from.name, to.name, req, ans.Numbers, ans, started)
				return ans, exitClassf(remoteUnknownDropExitCode, "%s", ans.Message)
			}
			if errors.Is(terr, context.Canceled) || errors.Is(terr, context.DeadlineExceeded) {
				files[fp.rowIndex].Status = "failed"
				files[fp.rowIndex].Error = "stopped"
				firstErr = errRunStopped
				break
			}
			cliErr := remoteXferErrorToCLI(planErrorHost(from, to), terr)
			files[fp.rowIndex].Status = "failed"
			files[fp.rowIndex].Error = cliErr.Error()
			if firstErr == nil {
				firstErr = cliErr
			}
			continue
		}

		if out.resumedFrom > 0 {
			resumedFiles++
		}
		files[fp.rowIndex].SizeBytes = out.size
		files[fp.rowIndex].Sha256 = out.sha256Hex

		if isMove {
			// Delete source ONLY after destination copy is SHA-256 verified and
			// atomically committed.
			if derr := deleteCrossHostFile(ctx, from, srcClient, fp.srcPath); derr != nil {
				failedCount++
				srcFailedIdx[fp.fromIdx] = true
				if !from.isLocal && (isRemoteXferTransportDrop(derr) || errors.Is(derr, context.Canceled) || errors.Is(derr, context.DeadlineExceeded)) {
					files[fp.rowIndex].Status = remoteUnknownDropStatus
					files[fp.rowIndex].Error = fmt.Sprintf("destination committed, but source deletion state is unknown: %v", derr)
					firstUnknown = true
					ans := buildCrossHostUnknownDropAnswer(cmd, hostLabel, from.name, to.name, fmt.Errorf("connection lost while deleting source %q after verified commit to %q on %s: %w", fp.srcPath, fp.dstPath, to.name, derr), started, files, doneItems, failedCount, doneBytes, isMove, dirsCreated, resumedFiles, req)
					recordCrossHostTransferHistory(hostLabel, cmd, from.name, to.name, req, ans.Numbers, ans, started)
					return ans, exitClassf(remoteUnknownDropExitCode, "%s", ans.Message)
				}
				cliErr := remoteXferErrorToCLI(from.name, derr)
				files[fp.rowIndex].Status = "failed"
				files[fp.rowIndex].Error = fmt.Sprintf("destination committed, source delete failed: %v", cliErr)
				if firstErr == nil {
					firstErr = cliErr
				}
				continue
			}
			files[fp.rowIndex].Status = "moved"
		} else {
			files[fp.rowIndex].Status = "copied"
		}

		doneItems++
		doneBytes += out.size
		reporter.emit(doneItems, doneBytes, fileMsg, true)
	}

	// Restore directory modification times bottom-up (deepest first) after all
	// files inside them have been committed so NTFS does not overwrite mtime.
	if len(dirPlans) > 0 && !firstUnknown {
		sortedTimes := make([]xferDirPlan, len(dirPlans))
		copy(sortedTimes, dirPlans)
		sort.Slice(sortedTimes, func(i, j int) bool {
			if len(sortedTimes[i].dstPath) != len(sortedTimes[j].dstPath) {
				return len(sortedTimes[i].dstPath) > len(sortedTimes[j].dstPath)
			}
			return sortedTimes[i].dstPath > sortedTimes[j].dstPath
		})
		for _, dp := range sortedTimes {
			if dp.modTime.IsZero() {
				continue
			}
			if err := setCrossHostDirModTime(ctx, to, dstClient, dp.dstPath, dp.modTime); err != nil {
				if firstErr == nil {
					firstErr = remoteXferErrorToCLI(to.name, err)
				}
			}
		}
	}

	// For folder moves, remove emptied source directories bottom-up only for
	// top-level sources where every contained file committed and deleted cleanly.
	if isMove && len(dirPlans) > 0 && !firstUnknown {
		rmDirs := make([]xferDirPlan, 0, len(dirPlans))
		for _, dp := range dirPlans {
			if topSrcIsDir[dp.fromIdx] && !srcFailedIdx[dp.fromIdx] {
				rmDirs = append(rmDirs, dp)
			}
		}
		sort.Slice(rmDirs, func(i, j int) bool {
			if len(rmDirs[i].srcPath) != len(rmDirs[j].srcPath) {
				return len(rmDirs[i].srcPath) > len(rmDirs[j].srcPath)
			}
			return rmDirs[i].srcPath > rmDirs[j].srcPath
		})
		for _, dp := range rmDirs {
			if rerr := removeCrossHostEmptyDir(ctx, from, srcClient, dp.srcPath); rerr != nil {
				if !from.isLocal && isRemoteXferTransportDrop(rerr) {
					ans := buildCrossHostUnknownDropAnswer(cmd, hostLabel, from.name, to.name, fmt.Errorf("connection lost while removing emptied source folder %q after verified commit: %w", dp.srcPath, rerr), started, files, doneItems, failedCount+1, doneBytes, isMove, dirsCreated, resumedFiles, req)
					recordCrossHostTransferHistory(hostLabel, cmd, from.name, to.name, req, ans.Numbers, ans, started)
					return ans, exitClassf(remoteUnknownDropExitCode, "%s", ans.Message)
				}
				if firstErr == nil {
					firstErr = remoteXferErrorToCLI(from.name, rerr)
				}
			}
		}
	}

	countKey := "itemsCopied"
	bytesKey := "copiedBytes"
	actionWord := "copied"
	if isMove {
		countKey = "itemsMoved"
		bytesKey = "movedBytes"
		actionWord = "moved"
	}
	nums := map[string]interface{}{
		"items":       len(filePlans),
		countKey:      int(doneItems),
		"itemsFailed": failedCount,
		bytesKey:      doneBytes,
	}
	if dirsCreated > 0 {
		nums["dirsCreated"] = dirsCreated
	}
	if resumedFiles > 0 {
		nums["resumedFiles"] = resumedFiles
	}
	data := map[string]interface{}{
		"fromHost": from.name,
		"toHost":   to.name,
		"dryRun":   false,
		"files":    files,
	}

	finished := time.Now()
	if firstErr != nil {
		code := failureExitCode(firstErr)
		verdict := VerdictNotProven
		if errors.Is(firstErr, errRunStopped) {
			verdict = VerdictStopped
			code = 16
		}
		status, reason := machineStatusAndReason(verdict, code, "", jsonRefusalReason(firstErr), false)
		ans := machineAnswer{
			SchemaVersion: SchemaVersion,
			Command:       cmd,
			Host:          hostLabel,
			Status:        status,
			Verdict:       string(verdict),
			ExitCode:      code,
			Reason:        reason,
			Message:       firstErr.Error(),
			ElapsedMs:     max(0, finished.Sub(started).Milliseconds()),
			StartedAt:     started.UTC().Format(time.RFC3339Nano),
			FinishedAt:    finished.UTC().Format(time.RFC3339Nano),
			Numbers:       nums,
			Data:          data,
		}
		recordCrossHostTransferHistory(hostLabel, cmd, from.name, to.name, req, nums, ans, started)
		return ans, firstErr
	}

	msg := fmt.Sprintf("%s %d file(s) (%d bytes) from %s to %s", actionWord, doneItems, doneBytes, from.name, to.name)
	if dirsCreated > 0 {
		msg = fmt.Sprintf("%s %d file(s) and %d folder(s) (%d bytes) from %s to %s", actionWord, doneItems, dirsCreated, doneBytes, from.name, to.name)
	}
	ans := machineAnswer{
		SchemaVersion: SchemaVersion,
		Command:       cmd,
		Host:          hostLabel,
		Status:        "done",
		Verdict:       string(VerdictDone),
		ExitCode:      0,
		Message:       msg,
		ElapsedMs:     max(0, finished.Sub(started).Milliseconds()),
		StartedAt:     started.UTC().Format(time.RFC3339Nano),
		FinishedAt:    finished.UTC().Format(time.RFC3339Nano),
		Numbers:       nums,
		Data:          data,
	}
	recordCrossHostTransferHistory(hostLabel, cmd, from.name, to.name, req, nums, ans, started)
	return ans, nil
}

// --- Validation, endpoint resolution, and read-only guard ---

func normalizeCrossHostTransferCommand(raw string) (cmd string, isMove, isBatch bool, err error) {
	c := strings.ToLower(strings.TrimSpace(raw))
	if c == "" {
		return "copy", false, false, nil
	}
	switch c {
	case "copy":
		return "copy", false, false, nil
	case "move":
		return "move", true, false, nil
	case "copy_batch":
		return "copy_batch", false, true, nil
	case "move_batch":
		return "move_batch", true, true, nil
	default:
		return c, false, false, &jsonRefusalError{
			code:   10,
			reason: reasonBadArgument,
			err:    fmt.Errorf("unsupported cross-computer transfer command %q (supported: copy, move, copy_batch, move_batch)", c),
		}
	}
}

func resolveCrossHostTransferEndpoints(pool *remoteMCPPool, rawFrom, rawTo, cmd string) (crossHostEndpoint, crossHostEndpoint, string, error) {
	from, err := resolveCrossHostTransferOne(pool, rawFrom, cmd)
	if err != nil {
		return crossHostEndpoint{}, crossHostEndpoint{}, crossHostLabelFor(rawFrom, rawTo), err
	}
	to, err := resolveCrossHostTransferOne(pool, rawTo, cmd)
	if err != nil {
		return crossHostEndpoint{}, crossHostEndpoint{}, crossHostLabelFor(from.name, rawTo), err
	}
	return from, to, crossHostLabel(from, to), nil
}

func resolveCrossHostTransferOne(pool *remoteMCPPool, raw, cmd string) (crossHostEndpoint, error) {
	trimmed := strings.TrimSpace(raw)
	if trimmed == "" || strings.EqualFold(trimmed, crossHostLocalName) {
		return crossHostEndpoint{raw: raw, name: crossHostLocalName, isLocal: true}, nil
	}
	if isADBHostSelector(trimmed) {
		return crossHostEndpoint{}, androidCrossHostTransferRefusal(trimmed, cmd)
	}
	if pool == nil {
		return crossHostEndpoint{}, exitClassf(2, "remote host pool is not configured for remote computer %q", trimmed)
	}
	host, err := pool.lookupHost(trimmed)
	if err != nil {
		return crossHostEndpoint{}, remoteMCPErrorToCLI(trimmed, err)
	}
	if strings.EqualFold(host.Kind, remoteHostKindAndroid) {
		return crossHostEndpoint{}, androidCrossHostTransferRefusal(host.Name, cmd)
	}
	return crossHostEndpoint{
		raw:     raw,
		name:    host.Name,
		isLocal: false,
		host:    host,
	}, nil
}

func androidCrossHostTransferRefusal(name, cmd string) error {
	return &jsonRefusalError{
		code:   10,
		reason: reasonBadArgument,
		err: fmt.Errorf(
			"cross-computer %s supports configured Windows SSH computers and local only; Android device %q is not supported. Use --host %s for PC<->Android transfers.",
			cmd, name, name,
		),
	}
}

func validateCrossHostTransferRequest(cmd string, isMove, isBatch bool, req crossHostTransferRequest) ([]mapFromRow, error) {
	badArg := func(format string, a ...interface{}) error {
		return &jsonRefusalError{
			code:   10,
			reason: reasonBadArgument,
			err:    fmt.Errorf(format, a...),
		}
	}
	if isBatch {
		if len(req.Items) == 0 {
			return nil, badArg("%s requires at least one {src, dst} item", cmd)
		}
		out := make([]mapFromRow, 0, len(req.Items))
		seenDst := make(map[string]int, len(req.Items))
		seenSrc := make(map[string]int, len(req.Items))
		for i, item := range req.Items {
			src := strings.TrimSpace(item.Src)
			dst := strings.TrimSpace(item.Dst)
			if src == "" || dst == "" || hasControlChar(item.Src) || hasControlChar(item.Dst) {
				return nil, badArg("%s item %d requires valid non-empty src and dst paths", cmd, i+1)
			}
			if strings.HasSuffix(dst, `\`) || strings.HasSuffix(dst, "/") {
				return nil, badArg("%s item %d: dst %q must be an exact file path, not a folder", cmd, i+1, dst)
			}
			sha := strings.TrimSpace(item.ExpectSha256)
			if sha != "" {
				b, err := hex.DecodeString(sha)
				if err != nil || len(b) != 32 {
					return nil, badArg("%s item %d: expectSha256 must be 64 hex digits", cmd, i+1)
				}
				sha = strings.ToLower(sha)
			}
			dstKey := strings.ToLower(strings.ReplaceAll(dst, "/", `\`))
			if prev, dup := seenDst[dstKey]; dup {
				return nil, badArg("%s item %d: dst %q duplicates item %d", cmd, i+1, dst, prev+1)
			}
			seenDst[dstKey] = i
			if isMove {
				srcKey := strings.ToLower(strings.ReplaceAll(src, "/", `\`))
				if prev, dup := seenSrc[srcKey]; dup {
					return nil, badArg("%s item %d: src %q duplicates item %d", cmd, i+1, src, prev+1)
				}
				seenSrc[srcKey] = i
			}
			out = append(out, mapFromRow{
				Src:          item.Src,
				Dst:          item.Dst,
				ExpectSha256: sha,
			})
		}
		return out, nil
	}

	if len(req.Sources) == 0 {
		return nil, badArg("%s requires at least one source path", cmd)
	}
	for i, s := range req.Sources {
		if strings.TrimSpace(s) == "" || hasControlChar(s) {
			return nil, badArg("%s source %d must be a valid non-empty path", cmd, i+1)
		}
	}
	hasDest := strings.TrimSpace(req.Destination) != ""
	hasTo := strings.TrimSpace(req.To) != ""
	if hasDest == hasTo {
		return nil, badArg("%s requires exactly one of destination (folder) or to (exact path)", cmd)
	}
	if hasDest && hasControlChar(req.Destination) {
		return nil, badArg("%s destination must not contain control characters", cmd)
	}
	if hasTo {
		if hasControlChar(req.To) {
			return nil, badArg("%s to path must not contain control characters", cmd)
		}
		if len(req.Sources) != 1 {
			return nil, badArg("%s with exact to path supports a single source only (got %d)", cmd, len(req.Sources))
		}
	}
	return nil, nil
}

func guardCrossHostTransferReadOnly(
	ctx context.Context,
	pool *remoteMCPPool,
	cmd string,
	from, to crossHostEndpoint,
	req crossHostTransferRequest,
	items []mapFromRow,
	isMove, isBatch bool,
) error {
	// Destination readOnly enforcement applies unconditionally to copy,
	// copy_batch, move, and move_batch whenever destination is remote.
	if !to.isLocal && len(to.host.ReadOnly) > 0 {
		if isBatch {
			targets := make([]remoteReadOnlyTarget, 0, len(items))
			for _, it := range items {
				targets = append(targets, remoteReadOnlyTarget{
					Path:     it.Dst,
					Mode:     remoteCheckAtOrUnderAndParent,
					Wildcard: hasRemoteWildcard(it.Dst),
				})
			}
			if err := guardRemoteReadOnly(ctx, to.host, pool, remoteReadOnlyRequest{Operation: cmd, Targets: targets}); err != nil {
				return err
			}
		} else {
			if err := guardRemoteCopyMove(ctx, to.host, pool, cmd, req.Sources, req.Destination, req.To, false); err != nil {
				return err
			}
		}
	}

	// Source readOnly enforcement applies unconditionally to move and move_batch
	// whenever source is remote. Copy FROM a readOnly folder stays allowed.
	if isMove && !from.isLocal && len(from.host.ReadOnly) > 0 {
		var srcs []string
		if isBatch {
			srcs = make([]string, len(items))
			for i, it := range items {
				srcs[i] = it.Src
			}
		} else {
			srcs = req.Sources
		}
		if err := guardRemoteCopyMove(ctx, from.host, pool, cmd, srcs, "", "", true); err != nil {
			return err
		}
	}
	return nil
}

// --- Cross-host filesystem planning helpers ---

func planCrossHostTransfer(
	ctx context.Context,
	from, to crossHostEndpoint,
	srcClient, dstClient *remoteXferClient,
	cmd string,
	req crossHostTransferRequest,
	items []mapFromRow,
	isBatch bool,
) ([]mapFromResult, []xferFilePlan, []xferDirPlan, map[int]bool, int64, error) {
	topSrcIsDir := make(map[int]bool)
	var (
		files      []mapFromResult
		filePlans  []xferFilePlan
		dirPlans   []xferDirPlan
		totalBytes int64
	)

	if isBatch {
		files = make([]mapFromResult, len(items))
		for i, it := range items {
			files[i] = mapFromResult{Src: it.Src, Dst: it.Dst}
			st, serr := statCrossHostPath(ctx, from, srcClient, it.Src)
			if serr != nil {
				files[i].Status = "failed"
				files[i].Error = serr.Error()
				return files, nil, nil, topSrcIsDir, 0, serr
			}
			if !st.Exists {
				err := exitClassf(11, "%q does not exist on %s", it.Src, from.name)
				files[i].Status = "missing"
				files[i].Error = err.Error()
				return files, nil, nil, topSrcIsDir, 0, err
			}
			if st.IsSymlink {
				err := &jsonRefusalError{code: 10, reason: reasonBadArgument, err: fmt.Errorf("%s item %d: source %q on %s is a symbolic link", cmd, i+1, it.Src, from.name)}
				files[i].Status = "refused"
				files[i].Error = err.Error()
				return files, nil, nil, topSrcIsDir, 0, err
			}
			if st.IsDir {
				err := &jsonRefusalError{code: 10, reason: reasonBadArgument, err: fmt.Errorf("%s item %d: source %q on %s is a folder (batch expects files only)", cmd, i+1, it.Src, from.name)}
				files[i].Status = "refused"
				files[i].Error = err.Error()
				return files, nil, nil, topSrcIsDir, 0, err
			}
			files[i].SizeBytes = st.Size
			filePlans = append(filePlans, xferFilePlan{
				rowIndex:     i,
				srcPath:      it.Src,
				dstPath:      it.Dst,
				size:         st.Size,
				modTime:      unixNanoToTime(st.ModTimeUnixNano),
				expectSha256: it.ExpectSha256,
				fromDir:      false,
				fromIdx:      i,
			})
			totalBytes += st.Size
		}
		return files, filePlans, dirPlans, topSrcIsDir, totalBytes, nil
	}

	_ = dstClient
	for i, src := range req.Sources {
		st, serr := statCrossHostPath(ctx, from, srcClient, src)
		if serr != nil {
			return files, nil, nil, topSrcIsDir, 0, serr
		}
		if !st.Exists {
			return files, nil, nil, topSrcIsDir, 0, exitClassf(11, "%q does not exist on %s", src, from.name)
		}
		if st.IsSymlink {
			return files, nil, nil, topSrcIsDir, 0, &jsonRefusalError{
				code:   10,
				reason: reasonBadArgument,
				err:    fmt.Errorf("source %q on %s is a symbolic link", src, from.name),
			}
		}

		var dstBase string
		if req.Destination != "" {
			base := crossHostBaseName(from, src)
			if base == "" {
				return files, nil, nil, topSrcIsDir, 0, &jsonRefusalError{
					code:   10,
					reason: reasonBadArgument,
					err:    fmt.Errorf("cannot derive destination name from source %q", src),
				}
			}
			dstBase = joinEndpointPath(to, req.Destination, base)
		} else {
			dstBase = req.To
		}

		if !st.IsDir {
			idx := len(files)
			files = append(files, mapFromResult{Src: src, Dst: dstBase, SizeBytes: st.Size})
			filePlans = append(filePlans, xferFilePlan{
				rowIndex: idx,
				srcPath:  src,
				dstPath:  dstBase,
				size:     st.Size,
				modTime:  unixNanoToTime(st.ModTimeUnixNano),
				fromDir:  false,
				fromIdx:  i,
			})
			totalBytes += st.Size
			continue
		}

		topSrcIsDir[i] = true
		tree, terr := listTreeCrossHost(ctx, from, srcClient, src)
		if terr != nil {
			return files, nil, nil, topSrcIsDir, 0, terr
		}
		if len(tree.Unreadable) > 0 {
			u := tree.Unreadable[0]
			return files, nil, nil, topSrcIsDir, 0, exitClassf(12, "cannot read %q inside %q on %s: %s", u.RelPath, src, from.name, u.Error)
		}

		dirPlans = append(dirPlans, xferDirPlan{
			srcPath: src,
			dstPath: dstBase,
			modTime: unixNanoToTime(tree.RootModUnixNano),
			empty:   len(tree.Files) == 0 && len(tree.Dirs) == 0,
			fromIdx: i,
		})
		for _, d := range tree.Dirs {
			dirPlans = append(dirPlans, xferDirPlan{
				srcPath: joinEndpointRel(from, src, d.RelPath),
				dstPath: joinEndpointRel(to, dstBase, d.RelPath),
				modTime: unixNanoToTime(d.ModTimeUnixNano),
				empty:   d.Empty,
				fromIdx: i,
			})
		}
		for _, f := range tree.Files {
			srcFile := joinEndpointRel(from, src, f.RelPath)
			dstFile := joinEndpointRel(to, dstBase, f.RelPath)
			idx := len(files)
			files = append(files, mapFromResult{Src: srcFile, Dst: dstFile, SizeBytes: f.Size})
			filePlans = append(filePlans, xferFilePlan{
				rowIndex: idx,
				srcPath:  srcFile,
				dstPath:  dstFile,
				size:     f.Size,
				modTime:  unixNanoToTime(f.ModTimeUnixNano),
				fromDir:  true,
				fromIdx:  i,
			})
			totalBytes += f.Size
		}
	}
	return files, filePlans, dirPlans, topSrcIsDir, totalBytes, nil
}

func statCrossHostPath(ctx context.Context, ep crossHostEndpoint, c *remoteXferClient, p string) (xferStatResp, error) {
	if !ep.isLocal {
		return c.Stat(ctx, p)
	}
	info, err := os.Lstat(p)
	if err != nil {
		if errors.Is(err, os.ErrNotExist) {
			return xferStatResp{Path: p, Exists: false}, nil
		}
		return xferStatResp{}, err
	}
	return xferStatResp{
		Path:            p,
		Exists:          true,
		IsDir:           info.IsDir(),
		IsSymlink:       info.Mode()&os.ModeSymlink != 0,
		Size:            info.Size(),
		ModTimeUnixNano: fsx.ModTimeOf(info).UnixNano(),
	}, nil
}

func listTreeCrossHost(ctx context.Context, ep crossHostEndpoint, c *remoteXferClient, root string) (xferListTreeResp, error) {
	if !ep.isLocal {
		return c.ListTree(ctx, root)
	}
	return listLocalXferTree(root)
}

func listLocalXferTree(root string) (xferListTreeResp, error) {
	rootInfo, err := os.Lstat(root)
	if err != nil {
		return xferListTreeResp{}, err
	}
	resp := xferListTreeResp{
		Root:            root,
		RootIsDir:       rootInfo.IsDir(),
		RootModUnixNano: fsx.ModTimeOf(rootInfo).UnixNano(),
		Files:           []xferTreeFile{},
		Dirs:            []xferTreeDir{},
		EmptyDirs:       []string{},
		Unreadable:      []xferTreeUnreadable{},
	}
	if !rootInfo.IsDir() {
		resp.Files = append(resp.Files, xferTreeFile{
			RelPath:         "",
			Size:            rootInfo.Size(),
			ModTimeUnixNano: fsx.ModTimeOf(rootInfo).UnixNano(),
		})
		return resp, nil
	}
	type walkItem struct {
		abs string
		rel string
	}
	stack := []walkItem{{abs: root, rel: ""}}
	for len(stack) > 0 {
		cur := stack[len(stack)-1]
		stack = stack[:len(stack)-1]
		entries, rerr := os.ReadDir(cur.abs)
		if rerr != nil {
			resp.Unreadable = append(resp.Unreadable, xferTreeUnreadable{RelPath: cur.rel, Error: rerr.Error()})
			continue
		}
		if cur.rel != "" && len(entries) == 0 {
			resp.EmptyDirs = append(resp.EmptyDirs, cur.rel)
		}
		for _, entry := range entries {
			name := entry.Name()
			rel := name
			if cur.rel != "" {
				rel = cur.rel + "/" + name
			}
			full := filepath.Join(cur.abs, name)
			if entry.Type()&os.ModeSymlink != 0 {
				continue
			}
			info, ierr := entry.Info()
			if ierr != nil {
				resp.Unreadable = append(resp.Unreadable, xferTreeUnreadable{RelPath: rel, Error: ierr.Error()})
				continue
			}
			if info.Mode()&os.ModeSymlink != 0 {
				continue
			}
			if info.IsDir() {
				subEntries, subErr := os.ReadDir(full)
				isEmpty := false
				if subErr != nil {
					resp.Unreadable = append(resp.Unreadable, xferTreeUnreadable{RelPath: rel, Error: subErr.Error()})
				} else {
					isEmpty = len(subEntries) == 0
					if isEmpty {
						resp.EmptyDirs = append(resp.EmptyDirs, rel)
					} else {
						stack = append(stack, walkItem{abs: full, rel: rel})
					}
				}
				resp.Dirs = append(resp.Dirs, xferTreeDir{
					RelPath:         rel,
					ModTimeUnixNano: fsx.ModTimeOf(info).UnixNano(),
					Empty:           isEmpty,
				})
				continue
			}
			if info.Mode().IsRegular() {
				resp.Files = append(resp.Files, xferTreeFile{
					RelPath:         rel,
					Size:            info.Size(),
					ModTimeUnixNano: fsx.ModTimeOf(info).UnixNano(),
				})
			}
		}
	}
	sort.Slice(resp.Files, func(i, j int) bool { return resp.Files[i].RelPath < resp.Files[j].RelPath })
	sort.Slice(resp.Dirs, func(i, j int) bool { return resp.Dirs[i].RelPath < resp.Dirs[j].RelPath })
	sort.Strings(resp.EmptyDirs)
	sort.Slice(resp.Unreadable, func(i, j int) bool { return resp.Unreadable[i].RelPath < resp.Unreadable[j].RelPath })
	return resp, nil
}

func mkdirCrossHost(ctx context.Context, ep crossHostEndpoint, c *remoteXferClient, p string, modTime time.Time) error {
	if !ep.isLocal {
		_, err := c.Mkdir(ctx, p, modTime)
		return err
	}
	if err := os.MkdirAll(p, 0o755); err != nil {
		return err
	}
	if !modTime.IsZero() {
		return fsx.SetFileTimes(p, modTime, modTime)
	}
	return nil
}

func setCrossHostDirModTime(ctx context.Context, ep crossHostEndpoint, c *remoteXferClient, p string, modTime time.Time) error {
	if !ep.isLocal {
		_, err := c.Mkdir(ctx, p, modTime)
		return err
	}
	return fsx.SetFileTimes(p, modTime, modTime)
}

func deleteCrossHostFile(ctx context.Context, ep crossHostEndpoint, c *remoteXferClient, p string) error {
	if !ep.isLocal {
		_, err := c.DeleteFile(ctx, p)
		return err
	}
	return os.Remove(p)
}

func removeCrossHostEmptyDir(ctx context.Context, ep crossHostEndpoint, c *remoteXferClient, p string) error {
	if !ep.isLocal {
		_, err := c.RemoveEmptyDir(ctx, p)
		return err
	}
	return os.Remove(p)
}

// --- Transfer engines for the three cross-computer directions ---

func effectiveChunkBytes(requested, limit int) int {
	if limit <= 0 || limit > maxXferDataChunk {
		limit = maxXferDataChunk
	}
	if requested > 0 && requested < limit {
		return requested
	}
	return limit
}

func transferLocalToRemote(
	ctx context.Context,
	dstClient *remoteXferClient,
	fp xferFilePlan,
	replace, createParents bool,
	reqChunkBytes int,
	onFileBytes func(doneBytes int64),
) (xferTransferOutcome, error) {
	var out xferTransferOutcome
	f, err := os.Open(fp.srcPath)
	if err != nil {
		return out, err
	}
	defer f.Close()

	info, err := f.Stat()
	if err != nil {
		return out, err
	}
	if info.IsDir() {
		return out, &jsonRefusalError{code: 10, reason: reasonBadArgument, err: fmt.Errorf("source %q is a directory", fp.srcPath)}
	}
	size := info.Size()
	modTime := fsx.ModTimeOf(info)
	headLen := int(min(size, int64(resumeSampleSize)))
	headSHA := ""
	if headLen > 0 {
		hbuf := make([]byte, headLen)
		if _, err := io.ReadFull(f, hbuf); err != nil {
			return out, err
		}
		sum := sha256.Sum256(hbuf)
		headSHA = hex.EncodeToString(sum[:])
	}

	useResume := size >= resumeMinBytesThreshold()
	ack, err := dstClient.PutBegin(ctx, xferPutInitReq{
		Path:            fp.dstPath,
		Size:            size,
		ModTimeUnixNano: modTime.UnixNano(),
		HeadLen:         headLen,
		HeadSHA256:      headSHA,
		Replace:         replace,
		CreateParents:   createParents,
		Resume:          useResume,
	})
	if err != nil {
		if isRemoteXferTransportDrop(err) {
			out.preCommitDrop = true
		}
		return out, err
	}
	if ack.ResumeOffset < 0 || ack.ResumeOffset > size {
		out.preCommitDrop = true
		return out, fmt.Errorf("invalid resumeOffset %d for size %d", ack.ResumeOffset, size)
	}
	out.resumedFrom = ack.ResumeOffset

	fullHasher := sha256.New()
	if _, err := f.Seek(0, io.SeekStart); err != nil {
		return out, err
	}
	if ack.ResumeOffset > 0 {
		if _, err := io.CopyN(fullHasher, f, ack.ResumeOffset); err != nil {
			return out, err
		}
		if onFileBytes != nil {
			onFileBytes(ack.ResumeOffset)
		}
	}

	chunkSize := effectiveChunkBytes(reqChunkBytes, dstClient.MaxChunkBytes())
	buf := make([]byte, chunkSize)
	sent := ack.ResumeOffset
	remaining := size - ack.ResumeOffset
	for remaining > 0 {
		if err := ctx.Err(); err != nil {
			return out, err
		}
		want := int64(len(buf))
		if remaining < want {
			want = remaining
		}
		n, rerr := f.Read(buf[:want])
		if n > 0 {
			chunk := buf[:n]
			_, _ = fullHasher.Write(chunk)
			if err := dstClient.PutChunk(ctx, chunk); err != nil {
				if isRemoteXferTransportDrop(err) {
					out.preCommitDrop = true
				}
				return out, err
			}
			sent += int64(n)
			remaining -= int64(n)
			if onFileBytes != nil {
				onFileBytes(sent)
			}
		}
		if rerr != nil {
			if errors.Is(rerr, io.EOF) && remaining == 0 {
				break
			}
			return out, rerr
		}
	}

	actualSHA := hex.EncodeToString(fullHasher.Sum(nil))
	commitSHA := actualSHA
	// When expectSha256 mismatches, pass it to PutFinish so the receiver
	// refuses commit, removes its partial/sidecar, preserves any existing
	// target, and keeps the session open for subsequent batch items.
	if fp.expectSha256 != "" && !strings.EqualFold(actualSHA, fp.expectSha256) {
		commitSHA = fp.expectSha256
	}
	done, err := dstClient.PutFinish(ctx, size, commitSHA)
	if err != nil {
		if isRemoteXferCommitAmbiguous(err) {
			out.commitAmbiguous = true
		} else if isRemoteXferTransportDrop(err) {
			out.preCommitDrop = true
		}
		return out, err
	}
	if done.Size != size || !strings.EqualFold(done.SHA256, actualSHA) {
		return out, &remoteXferError{
			Kind:    remoteXferErrChecksumMismatch,
			Host:    dstClient.Host().Name,
			Message: fmt.Sprintf("PUT_DONE verification mismatch for %s (size %d vs %d, sha %s vs %s)", fp.dstPath, done.Size, size, done.SHA256, actualSHA),
		}
	}
	out.size = done.Size
	out.sha256Hex = strings.ToLower(done.SHA256)
	return out, nil
}

func transferRemoteToLocal(
	ctx context.Context,
	from crossHostEndpoint,
	ensureSrc func() (*remoteXferClient, error),
	reopenSrc func() (*remoteXferClient, error),
	fp xferFilePlan,
	replace, createParents bool,
	reqChunkBytes int,
	onFileBytes func(doneBytes int64),
) (xferTransferOutcome, error) {
	var out xferTransferOutcome
	if createParents {
		if err := os.MkdirAll(filepath.Dir(fp.dstPath), 0o755); err != nil {
			return out, err
		}
	}
	if info, err := os.Lstat(fp.dstPath); err == nil {
		if info.IsDir() {
			return out, &remoteXferError{
				Kind:    remoteXferErrIsDir,
				Host:    crossHostLocalName,
				Message: fmt.Sprintf("destination %q is a directory", fp.dstPath),
			}
		}
		if !replace {
			return out, &remoteXferError{
				Kind:    remoteXferErrAlreadyExists,
				Host:    crossHostLocalName,
				Message: fmt.Sprintf("destination %q already exists", fp.dstPath),
			}
		}
	} else if !errors.Is(err, os.ErrNotExist) {
		return out, err
	}

	srcClient, err := ensureSrc()
	if err != nil {
		out.preCommitDrop = isRemoteXferTransportDrop(err)
		return out, err
	}
	srcStat, err := srcClient.Stat(ctx, fp.srcPath)
	if err != nil {
		out.preCommitDrop = isRemoteXferTransportDrop(err)
		return out, err
	}
	if !srcStat.Exists {
		return out, &remoteXferError{
			Kind:    remoteXferErrNotFound,
			Host:    from.name,
			Message: fmt.Sprintf("source %q does not exist on %s", fp.srcPath, from.name),
		}
	}
	if srcStat.IsDir {
		return out, &remoteXferError{
			Kind:    remoteXferErrIsDir,
			Host:    from.name,
			Message: fmt.Sprintf("source %q on %s is a directory", fp.srcPath, from.name),
		}
	}

	partialPath := fsx.PartialName(fp.dstPath)
	useResume := srcStat.Size >= resumeMinBytesThreshold()
	statePath := ""
	fullHasher := sha256.New()
	var (
		pf               *fsx.PartialFile
		state            xferResumeState
		resumeOffset     int64
		headBuf          []byte
		tailRing         []byte
		lastCheckpointed int64
	)
	if useResume {
		if sp, spErr := xferResumeStatePath(fp.dstPath); spErr == nil {
			statePath = sp
		}
		if statePath != "" {
			if existing, lerr := loadXferResumeState(statePath); lerr == nil {
				probeReq := xferPutInitReq{
					Path:            fp.dstPath,
					Size:            srcStat.Size,
					ModTimeUnixNano: srcStat.ModTimeUnixNano,
					HeadLen:         existing.HeadSampleLen,
					HeadSHA256:      existing.HeadSHA256,
					Resume:          true,
				}
				if rpf, rst, rtail, ok := tryOpenXferResume(probeReq, partialPath, statePath, fullHasher, fullHasher.Reset); ok {
					pf = rpf
					state = rst
					tailRing = rtail
					resumeOffset = rst.ConfirmedBytes
					lastCheckpointed = rst.ConfirmedBytes
				}
			} else if !errors.Is(lerr, os.ErrNotExist) {
				removePartialIfOurs(partialPath)
				removeCopyResumeState(statePath)
			}
		}
	}

	meta, stream, err := srcClient.GetOpen(ctx, fp.srcPath, resumeOffset)
	if err != nil {
		if pf != nil {
			_ = pf.CloseKeep()
		}
		if isRemoteXferTransportDrop(err) {
			out.preCommitDrop = true
		}
		return out, err
	}

	// If resuming and the remote file's head/size/mtime changed since the
	// checkpoint, discard partial state and restart cleanly from offset 0.
	if resumeOffset > 0 && (meta.Size != state.SourceSize ||
		meta.ModTimeUnixNano != state.SourceModUnixNano ||
		meta.HeadLen != state.HeadSampleLen ||
		!strings.EqualFold(meta.HeadSHA256, state.HeadSHA256)) {
		abortGetStream(stream)
		if pf != nil {
			pf.Abort()
			pf = nil
		}
		removePartialIfOurs(partialPath)
		removeCopyResumeState(statePath)
		fullHasher.Reset()
		tailRing = nil
		resumeOffset = 0
		lastCheckpointed = 0

		srcClient, err = reopenSrc()
		if err != nil {
			out.preCommitDrop = isRemoteXferTransportDrop(err)
			return out, err
		}
		meta, stream, err = srcClient.GetOpen(ctx, fp.srcPath, 0)
		if err != nil {
			out.preCommitDrop = isRemoteXferTransportDrop(err)
			return out, err
		}
	}

	if pf == nil {
		if useResume {
			removePartialIfOurs(partialPath)
			removeCopyResumeState(statePath)
			state = xferResumeState{
				Schema:            copyResumeSchema,
				Version:           copyResumeVersion,
				SourcePath:        from.name + ":" + fp.srcPath,
				TargetPath:        canonicalResumePath(fp.dstPath),
				PartialPath:       partialPath,
				SourceSize:        meta.Size,
				SourceModUnixNano: meta.ModTimeUnixNano,
			}
		}
		var cerr error
		pf, cerr = fsx.CreatePartial(fp.dstPath)
		if cerr != nil {
			abortGetStream(stream)
			return out, cerr
		}
	}

	out.resumedFrom = resumeOffset
	written := resumeOffset
	if resumeOffset > 0 && onFileBytes != nil {
		onFileBytes(resumeOffset)
	}
	checkpointBytes := resumeCheckpointBytesThreshold()
	cleanupOnDrop := func() {
		if useResume && lastCheckpointed > 0 {
			_ = pf.CloseKeep()
			return
		}
		pf.Abort()
		removeCopyResumeState(statePath)
	}
	saveCheckpoint := func() error {
		if written <= lastCheckpointed {
			return nil
		}
		if err := callstat.Sync("flush.file", pf.File); err != nil {
			return err
		}
		if state.HeadSHA256 == "" && len(headBuf) > 0 {
			sum := sha256.Sum256(headBuf)
			state.HeadSampleLen = len(headBuf)
			state.HeadSHA256 = hex.EncodeToString(sum[:])
		}
		if len(tailRing) == 0 {
			return nil
		}
		tailSum := sha256.Sum256(tailRing)
		state.TailLen = len(tailRing)
		state.TailOffset = written - int64(len(tailRing))
		state.TailSHA256 = hex.EncodeToString(tailSum[:])
		state.ConfirmedBytes = written
		state.ConfirmedSHA256 = hex.EncodeToString(fullHasher.Sum(nil))
		state.UpdatedAt = resumeNow().UTC()
		if statePath != "" {
			if err := saveXferResumeState(statePath, state); err == nil {
				lastCheckpointed = written
			}
		}
		return nil
	}

	subChunkLimit := effectiveChunkBytes(reqChunkBytes, maxXferDataChunk)
	for {
		chunk, rerr := stream.NextChunk()
		if rerr != nil {
			cleanupOnDrop()
			if isRemoteXferTransportDrop(rerr) {
				out.preCommitDrop = true
			}
			return out, rerr
		}
		if chunk == nil {
			break
		}
		if written+int64(len(chunk)) > meta.Size {
			abortGetStream(stream)
			pf.Abort()
			removeCopyResumeState(statePath)
			return out, &remoteXferError{
				Kind:    remoteXferErrSizeMismatch,
				Host:    from.name,
				Message: fmt.Sprintf("received more bytes than declared size %d for %s", meta.Size, fp.srcPath),
			}
		}
		for len(chunk) > 0 {
			if err := ctx.Err(); err != nil {
				abortGetStream(stream)
				cleanupOnDrop()
				return out, err
			}
			part := chunk
			if len(part) > subChunkLimit {
				part = part[:subChunkLimit]
			}
			if err := writeAll(pf.File, part); err != nil {
				abortGetStream(stream)
				cleanupOnDrop()
				return out, err
			}
			_, _ = fullHasher.Write(part)
			written += int64(len(part))
			if state.HeadSHA256 == "" && len(headBuf) < resumeSampleSize {
				need := resumeSampleSize - len(headBuf)
				if len(part) < need {
					need = len(part)
				}
				headBuf = append(headBuf, part[:need]...)
			}
			tailRing = appendTailRing(tailRing, part, resumeSampleSize)
			if useResume && written-lastCheckpointed >= checkpointBytes {
				if err := saveCheckpoint(); err != nil {
					abortGetStream(stream)
					cleanupOnDrop()
					return out, err
				}
			}
			if onFileBytes != nil {
				onFileBytes(written)
			}
			chunk = chunk[len(part):]
		}
	}

	done := stream.Done()
	if written != meta.Size || done.Size != meta.Size {
		pf.Abort()
		removeCopyResumeState(statePath)
		return out, &remoteXferError{
			Kind:    remoteXferErrSizeMismatch,
			Host:    from.name,
			Message: fmt.Sprintf("byte count mismatch for %s: got %d, expected %d", fp.dstPath, written, meta.Size),
		}
	}
	actualSHA := hex.EncodeToString(fullHasher.Sum(nil))
	if done.SHA256 == "" || !strings.EqualFold(actualSHA, done.SHA256) {
		pf.Abort()
		removeCopyResumeState(statePath)
		return out, &remoteXferError{
			Kind:    remoteXferErrChecksumMismatch,
			Host:    from.name,
			Message: fmt.Sprintf("SHA-256 mismatch downloading %s: expected %s, got %s", fp.dstPath, done.SHA256, actualSHA),
		}
	}
	if fp.expectSha256 != "" && !strings.EqualFold(actualSHA, fp.expectSha256) {
		pf.Abort()
		removeCopyResumeState(statePath)
		return out, &remoteXferError{
			Kind:    remoteXferErrChecksumMismatch,
			Host:    crossHostLocalName,
			Message: fmt.Sprintf("SHA-256 mismatch for %s: expectSha256 %s, got %s", fp.dstPath, fp.expectSha256, actualSHA),
		}
	}

	// Flush and close BEFORE restoring ModTime and renaming so NTFS
	// dirty-buffer writeback cannot overwrite LastWriteTime.
	if err := callstat.Sync("flush.file", pf.File); err != nil {
		pf.Abort()
		removeCopyResumeState(statePath)
		return out, err
	}
	actualPartial := pf.PartialPath()
	if err := pf.CloseKeep(); err != nil {
		_ = os.Remove(actualPartial)
		removeCopyResumeState(statePath)
		return out, err
	}
	if meta.ModTimeUnixNano != 0 {
		mt := time.Unix(0, meta.ModTimeUnixNano)
		if err := fsx.SetFileTimes(actualPartial, mt, mt); err != nil {
			_ = os.Remove(actualPartial)
			removeCopyResumeState(statePath)
			return out, err
		}
	}
	var commitErr error
	if replace {
		commitErr = fsx.RenameReplace(actualPartial, fp.dstPath)
	} else {
		commitErr = fsx.RenameNoReplace(actualPartial, fp.dstPath)
	}
	if commitErr != nil {
		_ = os.Remove(actualPartial)
		removeCopyResumeState(statePath)
		if errors.Is(commitErr, fsx.ErrDestinationExists) {
			return out, &remoteXferError{
				Kind:    remoteXferErrAlreadyExists,
				Host:    crossHostLocalName,
				Message: fmt.Sprintf("destination %q already exists", fp.dstPath),
				Err:     commitErr,
			}
		}
		return out, commitErr
	}
	removeCopyResumeState(statePath)
	out.size = written
	out.sha256Hex = strings.ToLower(actualSHA)
	return out, nil
}

func transferRemoteToRemote(
	ctx context.Context,
	from, to crossHostEndpoint,
	ensureSrc func() (*remoteXferClient, error),
	reopenSrc func() (*remoteXferClient, error),
	ensureDst func() (*remoteXferClient, error),
	fp xferFilePlan,
	replace, createParents bool,
	reqChunkBytes int,
	onFileBytes func(doneBytes int64),
) (xferTransferOutcome, error) {
	var out xferTransferOutcome
	srcClient, err := ensureSrc()
	if err != nil {
		out.preCommitDrop = isRemoteXferTransportDrop(err)
		return out, err
	}
	dstClient, err := ensureDst()
	if err != nil {
		out.preCommitDrop = isRemoteXferTransportDrop(err)
		return out, err
	}

	meta, stream, err := srcClient.GetOpen(ctx, fp.srcPath, 0)
	if err != nil {
		out.preCommitDrop = isRemoteXferTransportDrop(err)
		return out, err
	}

	useResume := meta.Size >= resumeMinBytesThreshold()
	ack, err := dstClient.PutBegin(ctx, xferPutInitReq{
		Path:            fp.dstPath,
		Size:            meta.Size,
		ModTimeUnixNano: meta.ModTimeUnixNano,
		HeadLen:         meta.HeadLen,
		HeadSHA256:      meta.HeadSHA256,
		Replace:         replace,
		CreateParents:   createParents,
		Resume:          useResume,
	})
	if err != nil {
		abortGetStream(stream)
		if isRemoteXferTransportDrop(err) {
			out.preCommitDrop = true
		}
		return out, err
	}
	if ack.ResumeOffset < 0 || ack.ResumeOffset > meta.Size {
		abortGetStream(stream)
		out.preCommitDrop = true
		return out, fmt.Errorf("invalid resumeOffset %d for size %d", ack.ResumeOffset, meta.Size)
	}
	out.resumedFrom = ack.ResumeOffset

	if ack.ResumeOffset > 0 {
		abortGetStream(stream)
		srcClient, err = reopenSrc()
		if err != nil {
			out.preCommitDrop = isRemoteXferTransportDrop(err)
			return out, err
		}
		meta2, stream2, gerr := srcClient.GetOpen(ctx, fp.srcPath, ack.ResumeOffset)
		if gerr != nil {
			out.preCommitDrop = isRemoteXferTransportDrop(gerr)
			return out, gerr
		}
		if meta2.Size != meta.Size ||
			meta2.ModTimeUnixNano != meta.ModTimeUnixNano ||
			meta2.HeadLen != meta.HeadLen ||
			!strings.EqualFold(meta2.HeadSHA256, meta.HeadSHA256) {
			abortGetStream(stream2)
			return out, &remoteXferError{
				Kind:    remoteXferErrChecksumMismatch,
				Host:    from.name,
				Message: fmt.Sprintf("source %q on %s changed while resuming transfer", fp.srcPath, from.name),
			}
		}
		meta = meta2
		stream = stream2
		if onFileBytes != nil {
			onFileBytes(ack.ResumeOffset)
		}
	}

	relayHasher := sha256.New()
	streamed := ack.ResumeOffset
	subChunkLimit := effectiveChunkBytes(reqChunkBytes, dstClient.MaxChunkBytes())
	for {
		chunk, rerr := stream.NextChunk()
		if rerr != nil {
			if isRemoteXferTransportDrop(rerr) {
				out.preCommitDrop = true
			}
			return out, rerr
		}
		if chunk == nil {
			break
		}
		for len(chunk) > 0 {
			if err := ctx.Err(); err != nil {
				abortGetStream(stream)
				return out, err
			}
			part := chunk
			if len(part) > subChunkLimit {
				part = part[:subChunkLimit]
			}
			if ack.ResumeOffset == 0 {
				_, _ = relayHasher.Write(part)
			}
			if err := dstClient.PutChunk(ctx, part); err != nil {
				abortGetStream(stream)
				if isRemoteXferTransportDrop(err) {
					out.preCommitDrop = true
				}
				return out, err
			}
			streamed += int64(len(part))
			if onFileBytes != nil {
				onFileBytes(streamed)
			}
			chunk = chunk[len(part):]
		}
	}

	done := stream.Done()
	if streamed != meta.Size || done.Size != meta.Size {
		return out, &remoteXferError{
			Kind:    remoteXferErrSizeMismatch,
			Host:    from.name,
			Message: fmt.Sprintf("relay byte count mismatch for %s -> %s: got %d, expected %d", fp.srcPath, fp.dstPath, streamed, meta.Size),
		}
	}
	// When starting from offset 0, verify in-memory relay bytes against source
	// GET_DONE SHA-256 as well. When resumed, GET_DONE covers [0..size) while
	// remoteB independently hashes [0..resumeOffset) || [resumeOffset..size).
	fullSHA := strings.ToLower(strings.TrimSpace(done.SHA256))
	if ack.ResumeOffset == 0 {
		relaySHA := hex.EncodeToString(relayHasher.Sum(nil))
		if fullSHA == "" || !strings.EqualFold(relaySHA, fullSHA) {
			return out, &remoteXferError{
				Kind:    remoteXferErrChecksumMismatch,
				Host:    from.name,
				Message: fmt.Sprintf("relay SHA-256 mismatch for %s -> %s: source %s, relayed %s", fp.srcPath, fp.dstPath, fullSHA, relaySHA),
			}
		}
	} else if fullSHA == "" {
		return out, &remoteXferError{
			Kind:    remoteXferErrChecksumMismatch,
			Host:    from.name,
			Message: fmt.Sprintf("source %s returned no SHA-256 in GET_DONE for %s", from.name, fp.srcPath),
		}
	}

	commitSHA := fullSHA
	if fp.expectSha256 != "" && !strings.EqualFold(fullSHA, fp.expectSha256) {
		commitSHA = fp.expectSha256
	}
	putDone, err := dstClient.PutFinish(ctx, meta.Size, commitSHA)
	if err != nil {
		if isRemoteXferCommitAmbiguous(err) {
			out.commitAmbiguous = true
		} else if isRemoteXferTransportDrop(err) {
			out.preCommitDrop = true
		}
		return out, err
	}
	if putDone.Size != meta.Size || !strings.EqualFold(putDone.SHA256, fullSHA) {
		return out, &remoteXferError{
			Kind:    remoteXferErrChecksumMismatch,
			Host:    to.name,
			Message: fmt.Sprintf("PUT_DONE verification mismatch on %s for %s", to.name, fp.dstPath),
		}
	}
	out.size = putDone.Size
	out.sha256Hex = strings.ToLower(putDone.SHA256)
	return out, nil
}

func abortGetStream(s *remoteXferGetStream) {
	if s == nil {
		return
	}
	if s.client != nil {
		s.client.abortTransport()
	}
	s.finish()
}

// --- Path, error, answer, and history helpers ---

func unixNanoToTime(ns int64) time.Time {
	if ns == 0 {
		return time.Time{}
	}
	return time.Unix(0, ns)
}

func crossHostBaseName(ep crossHostEndpoint, p string) string {
	if ep.isLocal {
		base := filepath.Base(filepath.Clean(p))
		if base == "." || base == `\` || base == "/" {
			return ""
		}
		return base
	}
	return remoteWindowsBase(p)
}

func joinEndpointPath(ep crossHostEndpoint, dir, name string) string {
	if ep.isLocal {
		return filepath.Join(filepath.Clean(dir), name)
	}
	return joinRemoteWindowsPath(dir, name)
}

func joinEndpointRel(ep crossHostEndpoint, root, rel string) string {
	if ep.isLocal {
		return fsx.Under(filepath.Clean(root), rel)
	}
	norm := strings.ReplaceAll(strings.TrimLeft(rel, `\/`), "/", `\`)
	if norm == "" {
		return root
	}
	return joinRemoteWindowsPath(root, norm)
}

func planErrorHost(from, to crossHostEndpoint) string {
	if !from.isLocal {
		return from.name
	}
	return to.name
}

func remoteXferErrorToCLI(hostName string, err error) error {
	if err == nil {
		return nil
	}
	if errors.Is(err, context.Canceled) || errors.Is(err, context.DeadlineExceeded) {
		return errRunStopped
	}
	var marked *exitClassError
	if errors.As(err, &marked) {
		return err
	}
	var jr *jsonRefusalError
	if errors.As(err, &jr) {
		return err
	}
	var re *remoteXferError
	if !errors.As(err, &re) {
		return exitClassf(2, "%s", err.Error())
	}
	switch re.Kind {
	case remoteXferErrUnreachable, remoteXferErrTransportDrop, remoteXferErrCommitAmbiguous:
		return exitClassf(remoteUnknownDropExitCode, "%s", re.Message)
	case remoteXferErrNoFileDO, remoteXferErrNotFound:
		return exitClassf(11, "%s", re.Message)
	case remoteXferErrPermissionDenied:
		return exitClassf(12, "%s", re.Message)
	case remoteXferErrAlreadyExists:
		return &jsonRefusalError{code: 10, reason: reasonNeedsConfirmation, allowOption: "replace", err: errors.New(re.Message)}
	case remoteXferErrIsDir, remoteXferErrNotDir, remoteXferErrNotEmpty, remoteXferErrInvalidRequest:
		return &jsonRefusalError{code: 10, reason: reasonBadArgument, err: errors.New(re.Message)}
	case remoteXferErrChecksumMismatch, remoteXferErrSizeMismatch:
		return &jsonRefusalError{code: 14, reason: reasonVerifyMismatch, err: errors.New(re.Message)}
	case remoteXferErrIO:
		return exitClassf(14, "%s", re.Message)
	case remoteXferErrNoXfer, remoteXferErrUnsupportedProtocol, remoteXferErrFactoryClosed:
		return exitClassf(2, "%s", re.Message)
	default:
		if hostName != "" {
			return exitClassf(2, "remote computer %q: %s", hostName, re.Message)
		}
		return exitClassf(2, "%s", re.Message)
	}
}

func buildCrossHostTransferErrorAnswer(cmd, hostLabel string, req crossHostTransferRequest, started time.Time, err error, extraData map[string]interface{}) machineAnswer {
	code := failureExitCode(err)
	verdict := VerdictNotProven
	if errors.Is(err, errRunStopped) {
		verdict = VerdictStopped
		code = 16
	}
	status, reason := machineStatusAndReason(verdict, code, "", jsonRefusalReason(err), false)
	fromName := strings.TrimSpace(req.FromHost)
	if fromName == "" {
		fromName = crossHostLocalName
	}
	toName := strings.TrimSpace(req.ToHost)
	if toName == "" {
		toName = crossHostLocalName
	}
	data := map[string]interface{}{
		"fromHost": fromName,
		"toHost":   toName,
		"dryRun":   req.DryRun,
	}
	for k, v := range extraData {
		data[k] = v
	}
	var next *outcomeNext
	var jr *jsonRefusalError
	if errors.As(err, &jr) && jr.allowOption != "" {
		next = &outcomeNext{AllowOption: jr.allowOption}
	}
	finished := time.Now()
	return machineAnswer{
		SchemaVersion: SchemaVersion,
		Command:       cmd,
		Host:          hostLabel,
		Status:        status,
		Verdict:       string(verdict),
		ExitCode:      code,
		Reason:        reason,
		Message:       err.Error(),
		ElapsedMs:     max(0, finished.Sub(started).Milliseconds()),
		StartedAt:     started.UTC().Format(time.RFC3339Nano),
		FinishedAt:    finished.UTC().Format(time.RFC3339Nano),
		Next:          next,
		Data:          data,
	}
}

func buildCrossHostPreCommitDropAnswer(
	cmd, hostLabel, fromName, toName string,
	err error,
	started time.Time,
	files []mapFromResult,
	doneItems int64,
	failedCount int,
	doneBytes int64,
	isMove bool,
	dirsCreated, resumedFiles int,
	req crossHostTransferRequest,
) machineAnswer {
	detail := sanitizeRemoteDetail(err.Error())
	msg := fmt.Sprintf("connection lost during %s from %s to %s (%s). Partial transfer and resume state were kept intact; final target was not modified. %s", cmd, fromName, toName, detail, remoteMCPNoRetryExplanation)
	countKey, bytesKey := "itemsCopied", "copiedBytes"
	if isMove {
		countKey, bytesKey = "itemsMoved", "movedBytes"
	}
	nums := map[string]interface{}{
		"items":       len(files),
		countKey:      int(doneItems),
		"itemsFailed": failedCount,
		bytesKey:      doneBytes,
	}
	if dirsCreated > 0 {
		nums["dirsCreated"] = dirsCreated
	}
	if resumedFiles > 0 {
		nums["resumedFiles"] = resumedFiles
	}
	finished := time.Now()
	return machineAnswer{
		SchemaVersion: SchemaVersion,
		Command:       cmd,
		Host:          hostLabel,
		Status:        remoteUnknownDropStatus,
		Verdict:       string(VerdictNotProven),
		ExitCode:      remoteUnknownDropExitCode,
		Reason:        reasonRemoteConnectionLost,
		Message:       msg,
		ElapsedMs:     max(0, finished.Sub(started).Milliseconds()),
		StartedAt:     started.UTC().Format(time.RFC3339Nano),
		FinishedAt:    finished.UTC().Format(time.RFC3339Nano),
		Next: &outcomeNext{
			Retryable: false,
			Resumable: true,
			Hint:      fmt.Sprintf("Retry %s to resume from the saved checkpoint; %s", cmd, remoteMCPNoRetryExplanation),
		},
		Numbers: nums,
		Data: map[string]interface{}{
			"fromHost":  fromName,
			"toHost":    toName,
			"dryRun":    req.DryRun,
			"files":     files,
			"retried":   false,
			"resumable": true,
		},
	}
}

func buildCrossHostUnknownDropAnswer(
	cmd, hostLabel, fromName, toName string,
	err error,
	started time.Time,
	files []mapFromResult,
	doneItems int64,
	failedCount int,
	doneBytes int64,
	isMove bool,
	dirsCreated, resumedFiles int,
	req crossHostTransferRequest,
) machineAnswer {
	detail := sanitizeRemoteDetail(err.Error())
	msg := fmt.Sprintf("connection lost during %s from %s to %s (%s). %s", cmd, fromName, toName, detail, remoteMCPNoRetryExplanation)
	countKey, bytesKey := "itemsCopied", "copiedBytes"
	if isMove {
		countKey, bytesKey = "itemsMoved", "movedBytes"
	}
	nums := map[string]interface{}{
		"items":       len(files),
		countKey:      int(doneItems),
		"itemsFailed": failedCount,
		bytesKey:      doneBytes,
	}
	if dirsCreated > 0 {
		nums["dirsCreated"] = dirsCreated
	}
	if resumedFiles > 0 {
		nums["resumedFiles"] = resumedFiles
	}
	finished := time.Now()
	return machineAnswer{
		SchemaVersion: SchemaVersion,
		Command:       cmd,
		Host:          hostLabel,
		Status:        remoteUnknownDropStatus,
		Verdict:       string(VerdictNotProven),
		ExitCode:      remoteUnknownDropExitCode,
		Reason:        reasonRemoteConnectionLost,
		Message:       msg,
		ElapsedMs:     max(0, finished.Sub(started).Milliseconds()),
		StartedAt:     started.UTC().Format(time.RFC3339Nano),
		FinishedAt:    finished.UTC().Format(time.RFC3339Nano),
		Next: &outcomeNext{
			Retryable: false,
			Hint:      fmt.Sprintf("Inspect destination %q and source %q before repeating %s; %s", toName, fromName, cmd, remoteMCPNoRetryExplanation),
		},
		Numbers: nums,
		Data: map[string]interface{}{
			"fromHost":    fromName,
			"toHost":      toName,
			"dryRun":      req.DryRun,
			"files":       files,
			"remoteState": remoteStateUnknown,
			"retried":     false,
		},
	}
}

func crossHostTargetSummary(req crossHostTransferRequest) string {
	if len(req.Items) > 0 {
		first := fmt.Sprintf("%s -> %s", req.Items[0].Src, req.Items[0].Dst)
		if len(req.Items) > 1 {
			return fmt.Sprintf("%s (+%d more)", first, len(req.Items)-1)
		}
		return first
	}
	dst := req.Destination
	if dst == "" {
		dst = req.To
	}
	if len(req.Sources) > 0 {
		first := req.Sources[0]
		if len(req.Sources) > 1 {
			return fmt.Sprintf("%s (+%d more) -> %s", first, len(req.Sources)-1, dst)
		}
		return fmt.Sprintf("%s -> %s", first, dst)
	}
	return dst
}

func crossHostFullCommand(cmd, fromName, toName string, req crossHostTransferRequest) string {
	if strings.TrimSpace(req.FullCommand) != "" {
		return req.FullCommand
	}
	parts := []string{"filedo", cmd, "--from-host", fromName, "--to-host", toName}
	if req.Replace {
		parts = append(parts, "--replace")
	}
	if req.CreateParents {
		parts = append(parts, "--create-parents")
	}
	if req.VerifySha256 {
		parts = append(parts, "--verify-sha256")
	}
	if req.Yes {
		parts = append(parts, "--yes")
	}
	if req.DryRun {
		parts = append(parts, "--dry-run")
	}
	parts = append(parts, req.Sources...)
	if req.Destination != "" {
		parts = append(parts, req.Destination)
	} else if req.To != "" {
		parts = append(parts, "--to", req.To)
	}
	return strings.Join(redactCredentialArgs(parts), " ")
}

func recordCrossHostTransferHistory(
	hostLabel, cmd, fromName, toName string,
	req crossHostTransferRequest,
	results map[string]interface{},
	ans machineAnswer,
	started time.Time,
) {
	if fromName == "" {
		fromName = strings.TrimSpace(req.FromHost)
		if fromName == "" {
			fromName = crossHostLocalName
		}
	}
	if toName == "" {
		toName = strings.TrimSpace(req.ToHost)
		if toName == "" {
			toName = crossHostLocalName
		}
	}
	params := map[string]interface{}{
		"fromHost":      fromName,
		"toHost":        toName,
		"replace":       req.Replace,
		"createParents": req.CreateParents,
		"verifySha256":  req.VerifySha256,
		"dryRun":        req.DryRun,
	}
	if len(req.Sources) > 0 {
		params["sources"] = req.Sources
	}
	if req.Destination != "" {
		params["destination"] = req.Destination
	}
	if req.To != "" {
		params["to"] = req.To
	}
	if len(req.Items) > 0 {
		params["itemCount"] = len(req.Items)
	}
	errMsg := ""
	if ans.ExitCode != 0 {
		errMsg = ans.Message
	}
	_ = recordRemoteWriteHistory(remoteWriteHistoryRecord{
		Host:        hostLabel,
		Command:     cmd,
		Target:      crossHostTargetSummary(req),
		Operation:   cmd,
		FullCommand: crossHostFullCommand(cmd, fromName, toName, req),
		Parameters:  params,
		Results:     results,
		Summary:     ans.Message,
		ExitCode:    ans.ExitCode,
		Verdict:     ans.Verdict,
		Reason:      ans.Reason,
		ErrorMsg:    errMsg,
		ElapsedMs:   max(0, time.Since(started).Milliseconds()),
		Origin:      req.Origin,
		NoHistory:   req.NoHistory,
	})
}
