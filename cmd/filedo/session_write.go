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

	"filedo/fsx"
	"filedo/servwire"
)

// `write-text <file> --text <string>` of one small file, answered inside `filedo
// engine serve` without a child (FILEDO-1663). The checks, the payload and the
// write are the functions of the command.
//
// A write is not a read: a call that may have changed the file never goes to a
// child, or the text would be written or appended twice. Until then every refusal
// and error is left to the child, so it is the command's own.

// sessionWriteArgvPlain reports that no value of the call, written as a word of
// its own, can be taken by the global switches of a child for one of theirs.
func sessionWriteArgvPlain(argv []string) bool {
	for i := 0; i < len(argv) && argv[i] != "--"; i++ {
		key, _, inline := splitFlagToken(argv[i])
		switch key {
		case "--text", "-text", "--encoding", "-encoding", "--expect-version", "-expect-version",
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

// sessionWriteTarget is the file a child started in workDir would write target
// as; false when only a child can tell.
func sessionWriteTarget(target, workDir string) (string, bool) {
	p := fsx.Typed(target)
	if p == "" || strings.HasSuffix(p, `\`) || strings.HasSuffix(p, `/`) {
		return "", false
	}
	if workDir != "" && isRelativeEnginePath(p) {
		// `\x`, `C:x` and a stream are not one name below workDir.
		if isASCIILetter(p) || strings.HasPrefix(p, `\`) || strings.HasPrefix(p, `/`) || strings.Contains(p, ":") {
			return "", false
		}
		p = fsx.Child(workDir, p)
	}
	abs, err := normalizeWriteTextTarget(p)
	if err != nil {
		return "", false
	}
	if _, stream, err := splitStream(abs); err != nil || stream != "" {
		return "", false
	}
	// A share, a removable drive and a linked folder can hang.
	if !plainLocalFolder(filepath.Dir(abs)) {
		return "", false
	}
	if _, err := os.Lstat(abs); err == nil {
		if _, ok := sessionLocalFile(abs); !ok {
			return "", false
		}
	}
	return abs, true
}

// sessionWriteText answers `write-text <args>`.
func sessionWriteText(args []string, workDir string, cancelled func() bool) (ans machineAnswer, answered, wasStopped bool) {
	startedAt := time.Now()
	var abs string
	changed := false // abs may no longer be what it was
	defer func() {
		r := recover()
		switch {
		case r == nil:
		case changed:
			ans, answered, wasStopped = sessionWriteUnknown(startedAt, abs, fmt.Errorf("internal error: %v", r)), true, false
		default:
			ans, answered, wasStopped = machineAnswer{}, false, false
		}
	}()
	speedProofDelay()
	o, err := parseWriteTextArgs(args)
	if err != nil || !o.hasText || o.writesFrom != "" || o.fromStdin || o.hasAt || o.createParents || o.ifChanged || o.expectVersion != "" || o.sized() {
		return machineAnswer{}, false, false
	}
	abs, ok := sessionWriteTarget(o.target, workDir)
	if !ok {
		return machineAnswer{}, false, false
	}
	existed, err := validateWriteTextTarget(o.target, abs, o.replace || o.appendTo)
	if err != nil {
		return machineAnswer{}, false, false
	}
	input, sourceName, err := readWriteTextPayload(o, sessionMaxFile)
	if err != nil {
		return machineAnswer{}, false, false
	}
	if input, err = o.fitLineEndings(abs, input); err != nil {
		return machineAnswer{}, false, false
	}
	payload, err := o.bytesToWrite(input)
	if err != nil {
		return machineAnswer{}, false, false
	}
	if cancelled() {
		return machineAnswer{}, true, true
	}

	turnCtx, cancelTurn := context.WithCancel(context.Background())
	watchDone := make(chan struct{})
	go func() {
		defer close(watchDone)
		ticker := time.NewTicker(editTurnPollSlice)
		defer ticker.Stop()
		for {
			if cancelled() {
				cancelTurn()
				return
			}
			select {
			case <-turnCtx.Done():
				return
			case <-ticker.C:
			}
		}
	}()
	releaseTurn, lerr := acquireEditTurns(turnCtx, []string{abs})
	cancelTurn()
	<-watchDone
	if lerr != nil {
		if errors.Is(lerr, errRunStopped) || cancelled() {
			return machineAnswer{}, true, true
		}
		if jsonRefusalReason(lerr) == reasonFileInUse {
			return sessionWriteFileInUse(startedAt, lerr), true, false
		}
		return machineAnswer{}, false, false
	}
	defer releaseTurn()
	if _, serr := os.Lstat(abs); serr == nil {
		existed = true
	} else if errors.Is(serr, os.ErrNotExist) {
		existed = false
	}

	// Rule R9 (FILEDO-1659): reconcile dead active undo markers before staging or opening the target file.
	reconcileActiveUndoRuns()

	// The last place where a stop leaves the file as it was.
	step := func(fn func() error) error {
		if cancelled() {
			return errRunStopped
		}
		return fn()
	}
	size := int64(len(payload))
	if o.appendTo {
		size, existed, err = o.writeInPlaceWith(abs, payload, step, func() { changed = true })
	} else {
		err = writeTextStagedMode(abs, payload, o.replace, o.noFlush, writeTextBeforeCommit, func(rename func() error) error {
			once := func() error { return step(rename) }
			var rerr error
			if o.replace {
				rerr = renamePastOpenTarget(context.Background(), abs, once)
			} else {
				rerr = once()
			}
			changed = rerr == nil
			return rerr
		})
	}
	switch {
	case err == nil:
	case changed:
		return sessionWriteUnknown(startedAt, abs, err), true, false
	case errors.Is(err, errRunStopped):
		return machineAnswer{}, true, true
	default:
		return machineAnswer{}, false, false
	}

	numbers, data := writeTextReport(o, abs, input, payload, existed, size, sourceName)
	ver, _ := data["version"].(string)
	recordFileActivityTouch(servwire.FileActivityActionWrite, abs, ver)
	now := time.Now()
	return newMachineAnswer("write-text", VerdictDone, 0, "", "", "", numbers, nil, 0, data, nil, nil, machineAnswerExtras{
		elapsedMs:  max(now.Sub(startedAt).Milliseconds(), 0),
		startedAt:  startedAt.UTC().Format(time.RFC3339Nano),
		finishedAt: now.UTC().Format(time.RFC3339Nano),
		undo:       &outcomeUndo{Available: false, Storage: "none"},
	}), true, false
}

// sessionWriteFileInUse returns the structured exit-12 refusal directly when
// another FileDO command still holds the edit turn, avoiding a redundant child wait.
func sessionWriteFileInUse(startedAt time.Time, cause error) machineAnswer {
	now := time.Now()
	return newMachineAnswer("write-text", VerdictNotProven, 12, "", reasonFileInUse, redactCredentialText(cause.Error()), nil, nil, 0, nil, nil, nil, machineAnswerExtras{
		elapsedMs:  max(now.Sub(startedAt).Milliseconds(), 0),
		startedAt:  startedAt.UTC().Format(time.RFC3339Nano),
		finishedAt: now.UTC().Format(time.RFC3339Nano),
	})
}

// sessionWriteUnknown is the answer of a write that failed after the file may
// have changed: it says what is on the disk now.
func sessionWriteUnknown(startedAt time.Time, abs string, cause error) machineAnswer {
	state := "the file cannot be read now"
	data := map[string]interface{}{"path": abs}
	if info, err := os.Stat(abs); err == nil {
		state = fmt.Sprintf("the file now has %d bytes", info.Size())
		data["sizeBytes"] = info.Size()
	}
	now := time.Now()
	message := redactCredentialText(fmt.Sprintf("write-text: %v; %s; check it before repeating the call", cause, state))
	return newMachineAnswer("write-text", VerdictNotProven, 2, "", "", message, nil, nil, 0, data, nil, nil, machineAnswerExtras{
		elapsedMs:  max(now.Sub(startedAt).Milliseconds(), 0),
		startedAt:  startedAt.UTC().Format(time.RFC3339Nano),
		finishedAt: now.UTC().Format(time.RFC3339Nano),
	})
}
