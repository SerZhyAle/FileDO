//go:build windows

package main

import (
	"context"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"time"

	"golang.org/x/sys/windows"

	"filedo/fsx"
)

// Plain `copy`/`cp` of 1..16 small local files (<= 64 MiB total), answered
// inside `filedo engine serve` and `filedo mcp` without a child (FILEDO-2004).
//
// It delegates every file copy to FILEDO-2003's runCopyPlainFiles core with an
// isolated copyHost (zero global mutation, zero stdout). Everything outside
// that narrow fast path - refusals, missing/protected/in-use targets,
// directories, masks, >16 items, >64 MiB, conflict policies, read-only target
// overwrites, non-fixed/network/linked/short-name paths, elevated processes,
// and unsupported flags - is left to a child before any disk mutation.
//
// Between check and commit, parent/target folders are pinned by open Windows
// handles and verified with GetFinalPathNameByHandle so a target or parent
// replaced by a symlink, junction, or mount point is refused with exit 12
// `protected-target` without writing behind the link.

var (
	// sessionCopyBeforeCommit is a test hook run between pre-copy checks and
	// folder pinning / commit so tests can simulate TOCTOU link swaps.
	sessionCopyBeforeCommit = func(dst string) error { return nil }

	errSessionTargetAppeared = errors.New("destination appeared during copy")
)

type sessionCopyPlanItem struct {
	src          string
	dst          string
	expectEmpty  bool
	alreadyThere bool
}

// copyArgsHaveNoHist reports whether any argument before `--` is a nohist token.
func copyArgsHaveNoHist(args []string) bool {
	for _, arg := range args {
		if arg == "--" {
			break
		}
		if isNoHistToken(arg) {
			return true
		}
	}
	return false
}

// parseSessionCopyArgs accepts only plain `copy`/`cp` of 1..copyCallMaxItems
// sources to one destination, with optional `--permanent`/`--no-undo` and
// `nohist`/`no_history`. Every other flag or shape returns ok=false so a child
// handles it.
func parseSessionCopyArgs(args []string) (sources []string, rawDst string, permanent, noHist, ok bool) {
	if undoProcessElevated() {
		return nil, "", false, false, false
	}
	for _, arg := range args {
		if arg == "--" {
			return nil, "", false, false, false
		}
	}
	pos, extras := splitCopyPositionals(args)
	if len(pos) < 2 || len(pos) > copyCallMaxItems+1 {
		return nil, "", false, false, false
	}
	for _, p := range pos {
		if p == "" || strings.HasPrefix(p, "-") {
			return nil, "", false, false, false
		}
	}
	if len(pos) == 2 && (isHelpWord(pos[0]) || strings.EqualFold(pos[0], "info")) {
		return nil, "", false, false, false
	}
	for _, arg := range extras {
		switch strings.ToLower(arg) {
		case "--permanent", "--no-undo":
			permanent = true
		case "nohist", "no_history":
			noHist = true
		default:
			return nil, "", false, false, false
		}
	}
	if envNoRecycle() {
		permanent = true
	}
	return pos[:len(pos)-1], pos[len(pos)-1], permanent, noHist, true
}

// sessionCopyResolvePath resolves raw as a child started in workDir would;
// returns ok=false when only a child can tell.
func sessionCopyResolvePath(raw, workDir string, allowTrailingSep bool) (abs string, trailingSep bool, ok bool) {
	p := fsx.Typed(raw)
	if p == "" || fsx.HasMask(p) || isFddPath(p) || isBareDrive(p) || isRawDevicePath(p) {
		return "", false, false
	}
	trailingSep = strings.HasSuffix(p, `\`) || strings.HasSuffix(p, "/")
	if !allowTrailingSep && trailingSep {
		return "", false, false
	}
	if workDir != "" && isRelativeEnginePath(p) {
		if isASCIILetter(p) || strings.HasPrefix(p, `\`) || strings.HasPrefix(p, `/`) || strings.Contains(p, ":") {
			return "", false, false
		}
		p = fsx.Child(workDir, p)
	}
	abs, err := normalizeInspectTarget(p)
	if err != nil || fsx.HasMask(abs) || isFddPath(abs) {
		return "", false, false
	}
	if _, stream, err := splitStream(abs); err != nil || stream != "" {
		return "", false, false
	}
	if len(abs) < 3 || !isASCIILetter(abs[:1]) || abs[1] != ':' || abs[2] != '\\' {
		return "", false, false
	}
	return abs, trailingSep, true
}

// sessionVerifyPlainSourceFile proves abs is an unlocked regular local file on
// a fixed drive reached through no link and spelled without 8.3 short names.
func sessionVerifyPlainSourceFile(abs string) (os.FileInfo, bool) {
	if !sessionPlainAsSpelled(filepath.Dir(abs)) {
		return nil, false
	}
	name, err := windows.UTF16PtrFromString(fsx.LongPath(abs))
	if err != nil {
		return nil, false
	}
	h, err := windows.CreateFile(name, windows.GENERIC_READ,
		windows.FILE_SHARE_READ|windows.FILE_SHARE_WRITE|windows.FILE_SHARE_DELETE, nil,
		windows.OPEN_EXISTING, windows.FILE_FLAG_OPEN_REPARSE_POINT, 0)
	if err != nil {
		return nil, false
	}
	var info windows.ByHandleFileInformation
	final := ""
	if err = windows.GetFileInformationByHandle(h, &info); err == nil {
		final, err = sessionHandlePath(h)
	}
	_ = windows.CloseHandle(h)
	if err != nil {
		return nil, false
	}
	if info.FileAttributes&(windows.FILE_ATTRIBUTE_REPARSE_POINT|windows.FILE_ATTRIBUTE_DIRECTORY|sessionRemoteContent) != 0 {
		return nil, false
	}
	if !sessionSameSpelling(final, abs) {
		return nil, false
	}
	fi, err := os.Lstat(abs)
	if err != nil || !fi.Mode().IsRegular() || isPartialName(fi.Name()) {
		return nil, false
	}
	return fi, true
}

// sessionVerifyCopyTarget checks dst without following links. An absent dst is
// allowed; a reparse point, directory, or path mismatch returns
// errSessionSwapped; an unexpected existing file or read-only target returns
// errSessionTargetAppeared.
func sessionVerifyCopyTarget(dst string, expectEmpty bool) error {
	name, err := windows.UTF16PtrFromString(fsx.LongPath(dst))
	if err != nil {
		return err
	}
	h, err := windows.CreateFile(name, windows.FILE_READ_ATTRIBUTES,
		windows.FILE_SHARE_READ|windows.FILE_SHARE_WRITE|windows.FILE_SHARE_DELETE, nil,
		windows.OPEN_EXISTING, windows.FILE_FLAG_BACKUP_SEMANTICS|windows.FILE_FLAG_OPEN_REPARSE_POINT, 0)
	if err != nil {
		if errors.Is(err, windows.ERROR_FILE_NOT_FOUND) || errors.Is(err, windows.ERROR_PATH_NOT_FOUND) {
			return nil
		}
		return err
	}
	var info windows.ByHandleFileInformation
	final := ""
	if err = windows.GetFileInformationByHandle(h, &info); err == nil {
		final, err = sessionHandlePath(h)
	}
	_ = windows.CloseHandle(h)
	if err != nil {
		return err
	}
	if info.FileAttributes&(windows.FILE_ATTRIBUTE_REPARSE_POINT|windows.FILE_ATTRIBUTE_DIRECTORY) != 0 || !sessionSameSpelling(final, dst) {
		return errSessionSwapped
	}
	if !expectEmpty || info.FileAttributes&windows.FILE_ATTRIBUTE_READONLY != 0 {
		return errSessionTargetAppeared
	}
	return nil
}

// sessionVerifyExistingPlainFile proves an already-copied target is still a
// regular local file at the exact spelling and not a link swap.
func sessionVerifyExistingPlainFile(dst string) error {
	name, err := windows.UTF16PtrFromString(fsx.LongPath(dst))
	if err != nil {
		return err
	}
	h, err := windows.CreateFile(name, windows.FILE_READ_ATTRIBUTES,
		windows.FILE_SHARE_READ|windows.FILE_SHARE_WRITE|windows.FILE_SHARE_DELETE, nil,
		windows.OPEN_EXISTING, windows.FILE_FLAG_BACKUP_SEMANTICS|windows.FILE_FLAG_OPEN_REPARSE_POINT, 0)
	if err != nil {
		return errSessionSwapped
	}
	var info windows.ByHandleFileInformation
	final := ""
	if err = windows.GetFileInformationByHandle(h, &info); err == nil {
		final, err = sessionHandlePath(h)
	}
	_ = windows.CloseHandle(h)
	if err != nil {
		return err
	}
	if info.FileAttributes&(windows.FILE_ATTRIBUTE_REPARSE_POINT|windows.FILE_ATTRIBUTE_DIRECTORY) != 0 || !sessionSameSpelling(final, dst) {
		return errSessionSwapped
	}
	return nil
}

// sessionCopy answers plain `copy`/`cp <args>` of 1..16 regular local files
// totaling <= 64 MiB.
func sessionCopy(args []string, workDir string, cancelled func() bool) (ans machineAnswer, answered, wasStopped bool) {
	startedAt := time.Now()
	changed := false
	defer func() {
		r := recover()
		switch {
		case r == nil:
		case changed:
			ans, answered, wasStopped = sessionAnswer("auto-copy", startedAt, VerdictNotProven, 2, "",
				fmt.Sprintf("copy: internal error: %v; check the target files before repeating the call", r), nil, nil, nil, nil), true, false
		default:
			ans, answered, wasStopped = machineAnswer{}, false, false
		}
	}()
	child := func() (machineAnswer, bool, bool) { return machineAnswer{}, false, false }

	rawSources, rawDst, permanent, _, ok := parseSessionCopyArgs(args)
	if !ok {
		return child()
	}

	absSources := make([]string, len(rawSources))
	srcInfos := make([]os.FileInfo, len(rawSources))
	sourceSet := make(map[string]struct{}, len(rawSources))
	var totalBytes int64
	for i, raw := range rawSources {
		abs, _, ok := sessionCopyResolvePath(raw, workDir, false)
		if !ok {
			return child()
		}
		info, ok := sessionVerifyPlainSourceFile(abs)
		if !ok {
			return child()
		}
		totalBytes += info.Size()
		if totalBytes > copyCallMaxBytes {
			return child()
		}
		absSources[i] = abs
		srcInfos[i] = info
		sourceSet[strings.ToLower(abs)] = struct{}{}
	}

	absDst, trailingSep, ok := sessionCopyResolvePath(rawDst, workDir, true)
	if !ok {
		return child()
	}

	plan := make([]sessionCopyPlanItem, 0, len(absSources))
	var preCreateTrailingDir string
	if len(absSources) >= 2 {
		if dstInfo, err := os.Lstat(absDst); err == nil {
			if !dstInfo.IsDir() || isInspectReparseLink(absDst, dstInfo) {
				return child()
			}
		} else if !errors.Is(err, os.ErrNotExist) {
			return child()
		}
		seenDst := make(map[string]struct{}, len(absSources))
		for _, src := range absSources {
			target := filepath.Join(absDst, filepath.Base(src))
			key := strings.ToLower(target)
			if _, dup := seenDst[key]; dup {
				return child()
			}
			if _, same := sourceSet[key]; same {
				return child()
			}
			seenDst[key] = struct{}{}
			plan = append(plan, sessionCopyPlanItem{src: src, dst: target})
		}
	} else {
		src := absSources[0]
		var target string
		dstInfo, err := os.Lstat(absDst)
		switch {
		case err == nil:
			if isInspectReparseLink(absDst, dstInfo) {
				return child()
			}
			if dstInfo.IsDir() {
				target = filepath.Join(absDst, filepath.Base(src))
			} else {
				if trailingSep {
					return child()
				}
				target = absDst
			}
		case errors.Is(err, os.ErrNotExist):
			if trailingSep {
				target = filepath.Join(absDst, filepath.Base(src))
				preCreateTrailingDir = absDst
			} else {
				target = absDst
			}
		default:
			return child()
		}
		plan = append(plan, sessionCopyPlanItem{src: src, dst: target})
	}

	var protection wipeProtection
	expectEmptyByDst := make(map[string]bool, len(plan))
	for i := range plan {
		it := &plan[i]
		if refuseCopyPaths("copy", it.src, it.dst) != nil {
			return child()
		}
		if protection.checkCreationProtectedPath(it.dst) != nil {
			return child()
		}
		if !fsx.PlainName(filepath.Base(it.dst)) {
			return child()
		}
		parentDir := filepath.Dir(it.dst)
		existingDir := sessionExistingFolder(parentDir)
		if !sessionPlainAsSpelled(existingDir) {
			return child()
		}
		for _, d := range missingDirsTopDown(parentDir) {
			if !fsx.PlainName(filepath.Base(d)) || protection.checkCreationProtectedPath(d) != nil {
				return child()
			}
		}

		v, verr := skipDecision(srcInfos[i], it.dst)
		if verr != nil {
			return child()
		}
		switch v {
		case copyNeeded:
			it.expectEmpty = false
		case copyReplaceEmpty:
			di, lerr := os.Lstat(it.dst)
			if lerr != nil || !di.Mode().IsRegular() || isInspectReparseLink(it.dst, di) || di.Mode().Perm()&0o200 == 0 {
				return child()
			}
			if d, ok := di.Sys().(*windows.Win32FileAttributeData); ok && d.FileAttributes&sessionRemoteContent != 0 {
				return child()
			}
			if sessionVerifyCopyTarget(it.dst, true) != nil {
				return child()
			}
			it.expectEmpty = true
		case skipAlreadyCopied:
			if sessionVerifyExistingPlainFile(it.dst) != nil {
				return child()
			}
			it.alreadyThere = true
		default:
			return child()
		}
		expectEmptyByDst[strings.ToLower(it.dst)] = it.expectEmpty
	}

	if cancelled() {
		return machineAnswer{}, true, true
	}
	reconcileActiveUndoRuns()

	for i := range plan {
		if berr := sessionCopyBeforeCommit(plan[i].dst); berr != nil {
			if errors.Is(berr, errSessionSwapped) {
				return sessionSwappedAnswer("auto-copy", startedAt, plan[i].dst), true, false
			}
			return child()
		}
	}

	pins := map[string]windows.Handle{}
	defer func() {
		for _, h := range pins {
			_ = windows.CloseHandle(h)
		}
	}()
	pin := func(dir string) error {
		key := strings.ToLower(dir)
		if _, held := pins[key]; held {
			return nil
		}
		h, err := sessionPinFolder(dir)
		if err == nil {
			pins[key] = h
		}
		return err
	}

	for i := range plan {
		it := &plan[i]
		existingDir := sessionExistingFolder(filepath.Dir(it.dst))
		if err := pin(existingDir); err != nil {
			if errors.Is(err, errSessionSwapped) {
				return sessionSwappedAnswer("auto-copy", startedAt, existingDir), true, false
			}
			return child()
		}
		if it.alreadyThere {
			if err := sessionVerifyExistingPlainFile(it.dst); err != nil {
				if errors.Is(err, errSessionSwapped) {
					return sessionSwappedAnswer("auto-copy", startedAt, it.dst), true, false
				}
				return child()
			}
		} else {
			if err := sessionVerifyCopyTarget(it.dst, it.expectEmpty); err != nil {
				if errors.Is(err, errSessionSwapped) {
					return sessionSwappedAnswer("auto-copy", startedAt, it.dst), true, false
				}
				return child()
			}
		}
	}

	var preCreatedDirs []string
	cleanupPreCreated := func() {
		for i := len(preCreatedDirs) - 1; i >= 0; i-- {
			d := preCreatedDirs[i]
			key := strings.ToLower(d)
			if h, held := pins[key]; held {
				_ = windows.CloseHandle(h)
				delete(pins, key)
			}
			_ = os.Remove(d)
		}
		preCreatedDirs = nil
	}

	if preCreateTrailingDir != "" {
		missing := missingDirsTopDown(preCreateTrailingDir)
		for _, dir := range missing {
			if err := pin(filepath.Dir(dir)); err != nil {
				cleanupPreCreated()
				if errors.Is(err, errSessionSwapped) {
					return sessionSwappedAnswer("auto-copy", startedAt, filepath.Dir(dir)), true, false
				}
				return child()
			}
			made, err := createMkdirLevel(dir)
			if err != nil {
				cleanupPreCreated()
				return child()
			}
			if made {
				preCreatedDirs = append(preCreatedDirs, dir)
			}
			if err := pin(dir); err != nil {
				cleanupPreCreated()
				if errors.Is(err, errSessionSwapped) {
					return sessionSwappedAnswer("auto-copy", startedAt, dir), true, false
				}
				return child()
			}
		}
	}

	ctx := context.Background()
	if totalBytes > 1<<20 {
		var cancelCtx context.CancelFunc
		ctx, cancelCtx = context.WithCancel(context.Background())
		watchDone := make(chan struct{})
		go func() {
			defer close(watchDone)
			ticker := time.NewTicker(10 * time.Millisecond)
			defer ticker.Stop()
			for {
				if cancelled() {
					cancelCtx()
					return
				}
				select {
				case <-ctx.Done():
					return
				case <-ticker.C:
				}
			}
		}()
		defer func() {
			cancelCtx()
			<-watchDone
		}()
	}

	plainItems := make([]copyPlainItem, len(plan))
	for i, it := range plan {
		plainItems[i] = copyPlainItem{Src: it.src, Dst: it.dst}
	}

	summary := fmt.Sprintf("%s -> %s", rawSources[0], rawDst)
	if len(rawSources) >= 2 {
		summary = fmt.Sprintf("%d item(s) -> %s", len(rawSources), absDst)
	}

	undoOp := ""
	if len(rawSources) >= 2 {
		undoOp = "auto-copy"
	}

	var swappedPath string
	opt := copyCallOptions{
		Context:       ctx,
		Verb:          "copy",
		Flags:         copyFlags{AllowPermanent: permanent},
		UndoOperation: undoOp,
		UndoSummary:   summary,
		BeforeCommit: func(dst string) error {
			if cancelled() {
				return errRunStopped
			}
			dir := filepath.Dir(dst)
			key := strings.ToLower(dir)
			if h, held := pins[key]; held {
				final, err := sessionHandlePath(h)
				if err != nil || !sessionSameSpelling(final, dir) {
					swappedPath = dir
					return errSessionSwapped
				}
			} else if err := pin(dir); err != nil {
				if errors.Is(err, errSessionSwapped) {
					swappedPath = dir
				}
				return err
			}
			if err := sessionVerifyCopyTarget(dst, expectEmptyByDst[strings.ToLower(dst)]); err != nil {
				if errors.Is(err, errSessionSwapped) {
					swappedPath = dst
				}
				return err
			}
			return nil
		},
	}

	res, err := runCopyPlainFiles(plainItems, opt)
	if res.Copied > 0 || res.CreatedDirs > 0 {
		changed = true
	}

	numbers := res.Outcome.Numbers()
	data := res.Outcome.Data()
	artifacts := res.Outcome.Artifacts()
	undo := res.Outcome.Undo()

	if swappedPath != "" {
		if res.Copied == 0 {
			cleanupPreCreated()
		}
		return sessionSwappedAnswer("auto-copy", startedAt, swappedPath), true, false
	}
	if res.Stopped || cancelled() {
		if res.Copied == 0 && res.CreatedDirs == 0 {
			cleanupPreCreated()
			return machineAnswer{}, true, true
		}
		return sessionAnswer("auto-copy", startedAt, VerdictStopped, 16, "stopped", "", numbers, data, artifacts, undo), true, false
	}
	if err != nil {
		if res.Copied == 0 && res.CreatedDirs == 0 {
			cleanupPreCreated()
			return child()
		}
		return sessionAnswer("auto-copy", startedAt, VerdictNotProven, failureExitCode(err), jsonRefusalReason(err), err.Error(), numbers, data, artifacts, undo), true, false
	}

	if len(rawSources) >= 2 {
		if numbers == nil {
			numbers = map[string]interface{}{}
		}
		numbers["items"] = len(rawSources)
		numbers["itemsCopied"] = len(rawSources)
		numbers["itemsMissing"] = 0
		numbers["itemsRefused"] = 0
		numbers["itemsFailed"] = 0
	}
	return sessionAnswer("auto-copy", startedAt, VerdictDone, 0, "", "", numbers, data, artifacts, undo), true, false
}
