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
	"strings"
	"time"

	"filedo/fsx"
	"filedo/servwire"
)

// Single-file non-undo `replace-text` of one small local file, answered inside
// `filedo mcp` and `filedo engine serve` without a child (FILEDO-1710).
//
// Like `write-text` (FILEDO-1663) and `move` (FILEDO-1666), a replacement
// changes user data: once the target may have changed, the call never falls
// back to a child. Before that point every refusal, mismatch, dry-run,
// multi-file, wildcard, plan, undoable run, and error goes to a child so the
// command's own answer and safety paths stay the single source of truth.

// sessionReplaceBeforeCommit is a test hook invoked after staging and verifying
// the partial file, immediately before the pre-commit change check.
var sessionReplaceBeforeCommit func(abs string) error

// sessionReplaceArgvPlain reports that no separate-word option value can be
// parsed by a child's global switches as one of theirs.
func sessionReplaceArgvPlain(argv []string) bool {
	for i := 0; i < len(argv) && argv[i] != "--"; i++ {
		key, _, inline := splitFlagToken(argv[i])
		switch key {
		case "--old", "-old", "--new", "-new",
			"--old-file", "-old-file", "--new-file", "-new-file",
			"--pairs", "-pairs", "--encoding", "-encoding",
			"--insert-after", "-insert-after", "--insert-before", "-insert-before",
			"--delete-lines", "-delete-lines", "--expect", "-expect",
			"--max-shrink", "-max-shrink", "--plan", "-plan",
			"--line-endings", "-line-endings":
			if inline || i+1 >= len(argv) {
				continue
			}
			i++
			if strings.HasPrefix(argv[i], "-") || isNoHistSwitch(argv[i]) {
				return false
			}
		}
	}
	return true
}

// sessionReplaceResolvePath resolves raw as a child started in workDir would;
// returns false when only a child can tell.
func sessionReplaceResolvePath(raw, workDir string) (string, bool) {
	p := fsx.Typed(raw)
	if p == "" || strings.HasSuffix(p, `\`) || strings.HasSuffix(p, `/`) {
		return "", false
	}
	if workDir != "" && isRelativeEnginePath(p) {
		if isASCIILetter(p) || strings.HasPrefix(p, `\`) || strings.HasPrefix(p, `/`) || strings.Contains(p, ":") {
			return "", false
		}
		p = fsx.Child(workDir, p)
	}
	norm, err := normalizeInspectTarget(p)
	if err != nil || fsx.HasMask(norm) {
		return "", false
	}
	abs, err := fsx.Abs(norm)
	if err != nil {
		return "", false
	}
	abs = trimTrailingSeparators(filepath.Clean(abs))
	if _, stream, err := splitStream(abs); err != nil || stream != "" {
		return "", false
	}
	return abs, true
}

// sessionReplaceTarget checks that raw names one small regular file on a fixed
// local drive without reparse points.
func sessionReplaceTarget(raw, workDir string) (string, bool) {
	abs, ok := sessionReplaceResolvePath(raw, workDir)
	if !ok {
		return "", false
	}
	if !plainLocalFolder(filepath.Dir(abs)) {
		return "", false
	}
	if _, ok := sessionLocalFile(abs); !ok {
		return "", false
	}
	return abs, true
}

// sessionReplaceResolveOpts resolves any relative option file paths against
// workDir so loadReplacePairs reads the same files a child would.
func sessionReplaceResolveOpts(o *replaceTextOpts, workDir string) bool {
	if workDir == "" {
		return true
	}
	if o.oldFile != "" {
		if o.oldFile == "-" {
			return false
		}
		abs, ok := sessionReplaceResolvePath(o.oldFile, workDir)
		if !ok {
			return false
		}
		o.oldFile = abs
	}
	if o.newFile != "" {
		if o.newFile == "-" {
			return false
		}
		abs, ok := sessionReplaceResolvePath(o.newFile, workDir)
		if !ok {
			return false
		}
		o.newFile = abs
	}
	if o.pairsFile != "" {
		trimmed := strings.TrimSpace(o.pairsFile)
		if trimmed == "-" {
			return false
		}
		if strings.HasPrefix(trimmed, "[") || strings.HasPrefix(trimmed, "{") {
			// Inline JSON with relative oldFile/newFile depends on child CWD.
			if strings.Contains(trimmed, "oldFile") || strings.Contains(trimmed, "newFile") {
				return false
			}
		} else {
			abs, ok := sessionReplaceResolvePath(o.pairsFile, workDir)
			if !ok {
				return false
			}
			raw, err := os.ReadFile(abs)
			if err != nil {
				return false
			}
			if strings.Contains(string(raw), "oldFile") || strings.Contains(string(raw), "newFile") {
				return false
			}
			o.pairsFile = abs
		}
	}
	return true
}

// sessionReplaceText answers `replace-text <args>` for one small local file
// without Recycle Bin undo.
func sessionReplaceText(args []string, workDir string, cancelled func() bool) (ans machineAnswer, answered, wasStopped bool) {
	return sessionReplaceTextWithSession(args, workDir, cancelled, fileActivitySession{})
}

// sessionReplaceTextWithSession answers `replace-text <args>` using sess for
// cross-session file activity reporting.
func sessionReplaceTextWithSession(args []string, workDir string, cancelled func() bool, sess fileActivitySession) (ans machineAnswer, answered, wasStopped bool) {
	startedAt := time.Now()
	var abs string
	changed := false
	defer func() {
		r := recover()
		switch {
		case r == nil:
		case changed:
			ans, answered, wasStopped = sessionReplaceUnknown(startedAt, abs, fmt.Errorf("internal error: %v", r)), true, false
		default:
			ans, answered, wasStopped = machineAnswer{}, false, false
		}
	}()
	speedProofDelay()

	opts, err := parseReplaceTextArgs(args)
	if err != nil || opts.dryRun || opts.planSource != "" || len(opts.targets) != 1 {
		return machineAnswer{}, false, false
	}
	if !opts.noUndo && !envNoRecycle() {
		return machineAnswer{}, false, false
	}
	if !sessionReplaceResolveOpts(opts, workDir) {
		return machineAnswer{}, false, false
	}
	abs, ok := sessionReplaceTarget(opts.targets[0], workDir)
	if !ok {
		return machineAnswer{}, false, false
	}
	if cancelled() {
		return machineAnswer{}, true, true
	}

	// Rule R9 (FILEDO-1659): reconcile dead active undo markers before mutating disk.
	reconcileActiveUndoRuns()

	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	releaseTurns, lerr := acquireEditTurns(ctx, []string{abs})
	if lerr != nil {
		if cancelled() {
			return machineAnswer{}, true, true
		}
		return machineAnswer{}, false, false
	}
	defer releaseTurns()

	if verr := validateReplaceTextPaths([]string{abs}); verr != nil {
		return machineAnswer{}, false, false
	}
	pairs, err := loadReplacePairs(opts)
	if err != nil {
		return machineAnswer{}, false, false
	}
	info, serr := os.Lstat(abs)
	if serr != nil || !info.Mode().IsRegular() || info.Size() > sessionMaxFile {
		return machineAnswer{}, false, false
	}
	raw, rerr := os.ReadFile(abs)
	if rerr != nil {
		return machineAnswer{}, false, false
	}

	outcome := planReplaceTextFile(abs, info, raw, opts, pairs, "pair")
	if outcome.fatalErr != nil || outcome.refusal != nil || len(outcome.mismatches) > 0 || outcome.plan == nil {
		return machineAnswer{}, false, false
	}
	if cancelled() {
		return machineAnswer{}, true, true
	}

	pl := outcome.plan
	reports := []textReplaceFileReport{{
		Path:            pl.path,
		Encoding:        pl.encoding,
		LineEndings:     pl.lineEndings,
		TrailingNewline: pl.trailing,
		Changed:         pl.changed,
		Replacements:    pl.replacements,
		OrigBytes:       int64(len(pl.origBytes)),
		NewBytes:        int64(len(pl.newBytes)),
		Hunks:           pl.hunks,
		PreviewTrunc:    pl.previewTrunc,
		AlreadyThere:    pl.alreadyThere,

		LineEndingsChanged: pl.eolChanged,
	}}

	if !pl.changed {
		numbers := map[string]interface{}{
			"filesScanned":   1,
			"filesChanged":   0,
			"unchangedFiles": 1,
			"replacements":   pl.replacements,
		}
		data := map[string]interface{}{
			"dryRun":   false,
			"undoable": false,
			"files":    summaryReports(reports, opts.summary),
		}
		if opts.lineEndings != "" {
			numbers["lineEndingsChanged"] = pl.eolChanged
		}
		now := time.Now()
		return newMachineAnswer("replace-text", VerdictDone, 0, "", "", "", numbers, nil, 0, data, nil, nil, machineAnswerExtras{
			elapsedMs:  max(now.Sub(startedAt).Milliseconds(), 0),
			startedAt:  startedAt.UTC().Format(time.RFC3339Nano),
			finishedAt: now.UTC().Format(time.RFC3339Nano),
		}), true, false
	}

	// Stage, flush, and verify checksum before touching the original file.
	partial, serr := fsx.CreatePartialUnique(abs)
	if serr != nil {
		return machineAnswer{}, false, false
	}
	defer partial.Abort()
	if _, werr := writeAllBytes(partial, pl.newBytes); werr != nil {
		partial.Abort()
		return machineAnswer{}, false, false
	}
	if syerr := partial.Flush(); syerr != nil {
		partial.Abort()
		return machineAnswer{}, false, false
	}
	if _, skerr := partial.Seek(0, io.SeekStart); skerr != nil {
		partial.Abort()
		return machineAnswer{}, false, false
	}
	h := sha256.New()
	readBack, rerr := io.Copy(h, partial)
	if rerr != nil || readBack != int64(len(pl.newBytes)) || hex.EncodeToString(h.Sum(nil)) != pl.newSha256 {
		partial.Abort()
		return machineAnswer{}, false, false
	}

	if sessionReplaceBeforeCommit != nil {
		if berr := sessionReplaceBeforeCommit(abs); berr != nil {
			partial.Abort()
			return machineAnswer{}, false, false
		}
	}

	// Confirm the target did not change concurrently between read and commit.
	curInfo, cerr := os.Lstat(abs)
	if cerr != nil || curInfo.Size() != pl.origSize || !fsx.ModTimeOf(curInfo).Equal(pl.origMtime) {
		partial.Abort()
		return machineAnswer{}, false, false
	}
	if cancelled() {
		partial.Abort()
		return machineAnswer{}, true, true
	}

	rerr = partial.ReplaceOriginalWithRetry(time.Time{}, func(fn func() error) error {
		return renamePastOpenTarget(ctx, abs, func() error {
			if cancelled() {
				return errRunStopped
			}
			return fn()
		})
	})
	if rerr != nil {
		untouched := false
		if afterInfo, aerr := os.Lstat(abs); aerr == nil && afterInfo.Size() == pl.origSize && fsx.ModTimeOf(afterInfo).Equal(pl.origMtime) {
			untouched = true
		}
		if !untouched {
			changed = true
			return sessionReplaceUnknown(startedAt, abs, rerr), true, false
		}
		if errors.Is(rerr, errRunStopped) {
			return machineAnswer{}, true, true
		}
		return machineAnswer{}, false, false
	}
	changed = true
	recordFileActivityTouchWithSession(sess, servwire.FileActivityActionReplace, pl.path, fileVersionFromSHA256Hex(pl.newSha256))

	numbers := map[string]interface{}{
		"filesScanned":   1,
		"filesChanged":   1,
		"unchangedFiles": 0,
		"replacements":   pl.replacements,
	}
	if opts.lineEndings != "" {
		numbers["lineEndingsChanged"] = pl.eolChanged
	}
	data := map[string]interface{}{
		"dryRun":   false,
		"undoable": false,
		"storage":  "none",
		"files":    summaryReports(reports, opts.summary),
	}
	now := time.Now()
	return newMachineAnswer("replace-text", VerdictDone, 0, "", "", "", numbers, nil, 0, data, nil, nil, machineAnswerExtras{
		elapsedMs:  max(now.Sub(startedAt).Milliseconds(), 0),
		startedAt:  startedAt.UTC().Format(time.RFC3339Nano),
		finishedAt: now.UTC().Format(time.RFC3339Nano),
		undo:       &outcomeUndo{Available: false, Storage: "none"},
	}), true, false
}

// sessionReplaceUnknown is the answer of a replacement that failed after the
// file may have changed: it reports what is on disk now.
func sessionReplaceUnknown(startedAt time.Time, abs string, cause error) machineAnswer {
	state := "the file cannot be read now"
	data := map[string]interface{}{"path": abs}
	if info, err := os.Stat(abs); err == nil {
		state = fmt.Sprintf("the file now has %d bytes", info.Size())
		data["sizeBytes"] = info.Size()
	}
	now := time.Now()
	message := redactCredentialText(fmt.Sprintf("replace-text: %v; %s; check it before repeating the call", cause, state))
	return newMachineAnswer("replace-text", VerdictNotProven, 2, "", "", message, nil, nil, 0, data, nil, nil, machineAnswerExtras{
		elapsedMs:  max(now.Sub(startedAt).Milliseconds(), 0),
		startedAt:  startedAt.UTC().Format(time.RFC3339Nano),
		finishedAt: now.UTC().Format(time.RFC3339Nano),
	})
}
