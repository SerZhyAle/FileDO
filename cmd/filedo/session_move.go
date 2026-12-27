//go:build windows

package main

import (
	"errors"
	"fmt"
	"io/fs"
	"os"
	"path/filepath"
	"strings"
	"syscall"
	"time"

	"filedo/fsx"
)

// Permanent one-file same-volume `move` answered inside `filedo engine serve`
// without a child (FILEDO-1666).
//
// Like `write-text` (FILEDO-1663), a move changes user data: once the rename
// has succeeded, the call never falls back to a child. Until the rename
// succeeds, every refusal, non-permanent move, read-only destination, lock,
// link, directory, mask, cross-volume move, and unsupported switch goes to a
// child so the command's own error and retry paths stay the single source of
// truth.

// sessionMoveBeforeRename is a test hook invoked right before the atomic rename.
var sessionMoveBeforeRename = func(src, dst string) error { return nil }

func parseSessionMoveArgs(args []string) (rawSrc, rawDst string, policy ConflictPolicy, ok bool) {
	yesFlag := false
	permanentFlag := false
	exactFlag := false
	policy = ConflictDefault
	var pos []string

	for i := 0; i < len(args); i++ {
		arg := args[i]
		if arg == "--" {
			return "", "", ConflictDefault, false
		}
		low := strings.ToLower(arg)
		if isFlag, _, _ := isConflictFlagToken(arg); isFlag {
			p, perr := consumeConflictFlag(args, &i)
			if perr != nil {
				return "", "", ConflictDefault, false
			}
			merged, merr := mergeConflictPolicy(policy, p, arg)
			if merr != nil {
				return "", "", ConflictDefault, false
			}
			policy = merged
			continue
		}
		switch low {
		case "--yes", "-y", "--force", "/y":
			yesFlag = true
			continue
		case "--replace", "replace":
			merged, merr := mergeConflictPolicy(policy, ConflictReplace, arg)
			if merr != nil {
				return "", "", ConflictDefault, false
			}
			policy = merged
			continue
		case "--permanent", "--no-undo":
			permanentFlag = true
			continue
		case "--exact", "--no-nest":
			exactFlag = true
			continue
		case "nohist", "no_history":
			continue
		}
		if strings.HasPrefix(arg, "-") {
			return "", "", ConflictDefault, false
		}
		pos = append(pos, arg)
	}

	if !yesFlag {
		return "", "", ConflictDefault, false
	}
	if policy != ConflictDefault && policy != ConflictReplace {
		return "", "", ConflictDefault, false
	}
	if exactFlag && policy != ConflictDefault {
		return "", "", ConflictDefault, false
	}
	if !permanentFlag && !envNoRecycle() {
		return "", "", ConflictDefault, false
	}

	switch {
	case len(pos) == 2:
		return pos[0], pos[1], policy, true
	case len(pos) == 3 && strings.EqualFold(pos[1], "to"):
		return pos[0], pos[2], policy, true
	default:
		return "", "", ConflictDefault, false
	}
}

// sessionMovePath resolves one source or destination path as a child started in
// workDir would; returns false when only a child can handle it safely.
func sessionMovePath(raw, workDir string) (string, bool) {
	p := fsx.Typed(raw)
	if p == "" || strings.HasSuffix(p, `\`) || strings.HasSuffix(p, `/`) {
		return "", false
	}
	if fsx.HasMask(p) || isFddPath(p) {
		return "", false
	}
	if workDir != "" && isRelativeEnginePath(p) {
		if isASCIILetter(p) || strings.HasPrefix(p, `\`) || strings.HasPrefix(p, `/`) || strings.Contains(p, ":") {
			return "", false
		}
		p = fsx.Child(workDir, p)
	}
	abs, err := normalizeInspectTarget(p)
	if err != nil || fsx.HasMask(abs) || isFddPath(abs) {
		return "", false
	}
	if _, stream, err := splitStream(abs); err != nil || stream != "" {
		return "", false
	}
	if !plainLocalFolder(filepath.Dir(abs)) {
		return "", false
	}
	return abs, true
}

// sessionMove answers permanent same-volume one-file `move <args>`.
func sessionMove(args []string, workDir string, cancelled func() bool) (ans machineAnswer, answered, wasStopped bool) {
	startedAt := time.Now()
	var srcNorm, dstNorm string
	changed := false
	defer func() {
		r := recover()
		switch {
		case r == nil:
		case changed:
			ans, answered, wasStopped = sessionMoveUnknown(startedAt, srcNorm, dstNorm, fmt.Errorf("internal error: %v", r)), true, false
		default:
			ans, answered, wasStopped = machineAnswer{}, false, false
		}
	}()
	speedProofDelay()

	rawSrc, rawDst, policy, ok := parseSessionMoveArgs(args)
	if !ok {
		return machineAnswer{}, false, false
	}
	srcNorm, ok = sessionMovePath(rawSrc, workDir)
	if !ok {
		return machineAnswer{}, false, false
	}
	dstNorm, ok = sessionMovePath(rawDst, workDir)
	if !ok {
		return machineAnswer{}, false, false
	}

	// Rule R9 (FILEDO-1659): reconcile dead active undo markers before mutating
	// disk, and before the stats below so they see the reconciled state.
	reconcileActiveUndoRuns()

	srcInfo, ok := sessionLocalFile(srcNorm)
	if !ok {
		return machineAnswer{}, false, false
	}

	dstExisted := false
	dstInfo, dstErr := os.Lstat(dstNorm)
	if dstErr == nil {
		if policy != ConflictReplace {
			return machineAnswer{}, false, false
		}
		if !dstInfo.Mode().IsRegular() || isInspectReparseLink(dstNorm, dstInfo) {
			return machineAnswer{}, false, false
		}
		// Leave read-only destinations to the child so zero attributes change
		// before the single atomic rename syscall.
		if dstInfo.Mode().Perm()&0o200 == 0 {
			return machineAnswer{}, false, false
		}
		if d, ok := dstInfo.Sys().(*syscall.Win32FileAttributeData); ok && d.FileAttributes&sessionRemoteContent != 0 {
			return machineAnswer{}, false, false
		}
		dstExisted = true
	} else if !errors.Is(dstErr, fs.ErrNotExist) {
		return machineAnswer{}, false, false
	}

	if !sameVolumePath(srcNorm, dstNorm) {
		return machineAnswer{}, false, false
	}
	if isCaseOnlyRename(srcNorm, dstNorm) {
		return machineAnswer{}, false, false
	}
	if same, err := sameFilePaths(dstNorm, srcNorm); err != nil || same {
		return machineAnswer{}, false, false
	}

	var protection wipeProtection
	if protection.checkUndoProtectedPath(dstNorm) != nil || protection.checkUndoProtectedPath(srcNorm) != nil {
		return machineAnswer{}, false, false
	}

	if cancelled() {
		return machineAnswer{}, true, true
	}
	if err := sessionMoveBeforeRename(srcNorm, dstNorm); err != nil {
		return machineAnswer{}, false, false
	}
	if cancelled() {
		return machineAnswer{}, true, true
	}

	var rerr error
	if dstExisted {
		rerr = fsx.RenameReplace(srcNorm, dstNorm)
	} else {
		rerr = fsx.RenameNoReplace(srcNorm, dstNorm)
	}
	if rerr != nil {
		return machineAnswer{}, false, false
	}
	changed = true

	numbers := map[string]interface{}{
		"movedFiles": int64(1),
		"movedBytes": srcInfo.Size(),
	}
	var items []outcomeItem
	if dstExisted {
		numbers["replacedFiles"] = int64(1)
		items = []outcomeItem{{
			Kind:   "replaced",
			Path:   dstNorm,
			Policy: string(ConflictReplace),
			Reason: "replaced existing destination",
		}}
	}
	data := map[string]interface{}{
		"undoable":           false,
		"storage":            "none",
		"artifactsRemaining": false,
	}
	if policy != ConflictDefault {
		data["conflictPolicy"] = string(policy)
	}
	now := time.Now()
	return newMachineAnswer("move", VerdictDone, 0, "", "", "", numbers, items, 0, data, nil, nil, machineAnswerExtras{
		elapsedMs:  max(now.Sub(startedAt).Milliseconds(), 0),
		startedAt:  startedAt.UTC().Format(time.RFC3339Nano),
		finishedAt: now.UTC().Format(time.RFC3339Nano),
		artifacts:  map[string]string{"destination": dstNorm},
		undo:       &outcomeUndo{Available: false, Storage: "none"},
	}), true, false
}

// sessionMoveUnknown is the answer of a move that panicked after the rename
// succeeded: it reports what is on disk now without re-running in a child.
func sessionMoveUnknown(startedAt time.Time, src, dst string, cause error) machineAnswer {
	state := "destination cannot be read now"
	data := map[string]interface{}{"destination": dst}
	if info, err := os.Stat(dst); err == nil {
		state = fmt.Sprintf("destination now has %d bytes", info.Size())
		data["sizeBytes"] = info.Size()
	}
	now := time.Now()
	message := redactCredentialText(fmt.Sprintf("move %s -> %s: %v; %s; check it before repeating the call", src, dst, cause, state))
	return newMachineAnswer("move", VerdictNotProven, 2, "", "", message, nil, nil, 0, data, nil, nil, machineAnswerExtras{
		elapsedMs:  max(now.Sub(startedAt).Milliseconds(), 0),
		startedAt:  startedAt.UTC().Format(time.RFC3339Nano),
		finishedAt: now.UTC().Format(time.RFC3339Nano),
	})
}
