//go:build windows

package main

import (
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"time"
	"unsafe"

	"golang.org/x/sys/windows"

	"filedo/fsx"
)

// `mkdir` and the permanent `delete` of one file, answered inside `filedo engine
// serve` without a child (FILEDO-1981).
//
// The checks and the report are the functions of the commands. Only a complete
// success is built here: a refusal, an error, a lock, a link, a network or
// linked folder, another shape of the call and an elevated process go to a
// child while nothing has been changed, so those answers are the command's own.
// Before the change the folder or file is held by an open handle and what the
// handle names is compared with what was checked: a target replaced by a link
// in between is refused here, never handed on.

var (
	// sessionMkdirBeforeCreate and sessionDeleteBeforeOpen are test hooks run
	// between the checks and the change.
	sessionMkdirBeforeCreate = func() {}
	sessionDeleteBeforeOpen  = func() {}

	errSessionSwapped = errors.New("it was replaced by a link or moved while the call was under way")
)

// sessionHandlePath is what an open handle names, in the drive letter spelling.
func sessionHandlePath(h windows.Handle) (string, error) {
	buf := make([]uint16, 512)
	for {
		n, err := windows.GetFinalPathNameByHandle(h, &buf[0], uint32(len(buf)), 0)
		if err != nil {
			return "", err
		}
		if int(n) < len(buf) {
			return strings.TrimPrefix(windows.UTF16ToString(buf[:n]), `\\?\`), nil
		}
		buf = make([]uint16, n+1)
	}
}

func sessionSameSpelling(a, b string) bool {
	return strings.EqualFold(trimTrailingSeparators(a), trimTrailingSeparators(b))
}

// sessionPinFolder opens a folder so that it can be neither renamed nor removed
// until the handle is closed, and proves that path names it through no link.
func sessionPinFolder(path string) (windows.Handle, error) {
	name, err := windows.UTF16PtrFromString(fsx.LongPath(path))
	if err != nil {
		return windows.InvalidHandle, err
	}
	h, err := windows.CreateFile(name, windows.GENERIC_READ, windows.FILE_SHARE_READ|windows.FILE_SHARE_WRITE, nil,
		windows.OPEN_EXISTING, windows.FILE_FLAG_BACKUP_SEMANTICS|windows.FILE_FLAG_OPEN_REPARSE_POINT, 0)
	if err != nil {
		return windows.InvalidHandle, err
	}
	var info windows.ByHandleFileInformation
	final := ""
	if err = windows.GetFileInformationByHandle(h, &info); err == nil {
		final, err = sessionHandlePath(h)
	}
	if err == nil && (info.FileAttributes&windows.FILE_ATTRIBUTE_REPARSE_POINT != 0 ||
		info.FileAttributes&windows.FILE_ATTRIBUTE_DIRECTORY == 0 || !sessionSameSpelling(final, path)) {
		err = errSessionSwapped
	}
	if err != nil {
		_ = windows.CloseHandle(h)
		return windows.InvalidHandle, err
	}
	return h, nil
}

// sessionMutatePath is the drive-letter path a child started in workDir would
// make for raw; false when only a child can tell, or when the drive is not a
// fixed local one.
func sessionMutatePath(raw, workDir string) (string, bool) {
	p := fsx.Typed(raw)
	if p == "" || fsx.HasMask(p) || isFddPath(p) || isBareDrive(p) || isHelpWord(p) || strings.EqualFold(p, "info") {
		return "", false
	}
	if workDir != "" && isRelativeEnginePath(p) {
		if isASCIILetter(p) || strings.HasPrefix(p, `\`) || strings.HasPrefix(p, `/`) || strings.Contains(p, ":") {
			return "", false
		}
		p = fsx.Child(workDir, p)
	}
	abs, err := normalizeMkdirFolder(p)
	if err != nil || len(abs) < 3 || abs[1] != ':' || !plainLocalFolder(abs[:3]) {
		return "", false
	}
	return abs, true
}

// sessionExistingFolder is the deepest folder on the way to abs that is there.
func sessionExistingFolder(abs string) string {
	for {
		if _, err := os.Lstat(abs); err == nil || filepath.Dir(abs) == abs {
			return abs
		}
		abs = filepath.Dir(abs)
	}
}

// sessionPlainAsSpelled reports a folder reached through no link whose spelling
// is the one Windows gives it: a short name is left to the child.
func sessionPlainAsSpelled(folder string) bool {
	if !plainLocalFolder(folder) {
		return false
	}
	h, err := sessionPinFolder(folder)
	if err != nil {
		return false
	}
	_ = windows.CloseHandle(h)
	return true
}

func sessionAnswer(command string, startedAt time.Time, v Verdict, exit int, reason, message string, numbers, data map[string]interface{}, artifacts map[string]string, undo *outcomeUndo) machineAnswer {
	now := time.Now()
	return newMachineAnswer(command, v, exit, "", reason, redactCredentialText(message), numbers, nil, 0, data, nil, nil, machineAnswerExtras{
		elapsedMs:  max(now.Sub(startedAt).Milliseconds(), 0),
		startedAt:  startedAt.UTC().Format(time.RFC3339Nano),
		finishedAt: now.UTC().Format(time.RFC3339Nano),
		artifacts:  artifacts,
		undo:       undo,
	})
}

func sessionSwappedAnswer(command string, startedAt time.Time, path string) machineAnswer {
	return sessionAnswer(command, startedAt, VerdictNotProven, 12, reasonProtectedTarget,
		fmt.Sprintf("refusing %q: %v", path, errSessionSwapped), nil, nil, nil, nil)
}

// sessionMkdir answers `mkdir <args>`.
func sessionMkdir(args []string, workDir string, cancelled func() bool) (ans machineAnswer, answered, wasStopped bool) {
	startedAt := time.Now()
	changed := false
	defer func() {
		r := recover()
		switch {
		case r == nil:
		case changed:
			ans, answered, wasStopped = sessionAnswer("mkdir", startedAt, VerdictNotProven, 2, "",
				fmt.Sprintf("mkdir: internal error: %v; check the folders before repeating the call", r), nil, nil, nil, nil), true, false
		default:
			ans, answered, wasStopped = machineAnswer{}, false, false
		}
	}()
	child := func() (machineAnswer, bool, bool) { return machineAnswer{}, false, false }

	opts, err := parseMkdirArgs(args)
	if err != nil || undoProcessElevated() {
		return child()
	}
	paths := make([]string, len(opts.targets))
	for i, raw := range opts.targets {
		p, ok := sessionMutatePath(raw, workDir)
		if !ok {
			return child()
		}
		paths[i] = p
	}
	plan, err := planMkdirTargets(paths)
	if err != nil {
		return child()
	}
	for _, target := range plan.targets {
		if !sessionPlainAsSpelled(sessionExistingFolder(target)) {
			return child()
		}
	}
	// A name Windows would change on the way to the disk is the child's to make.
	for _, dir := range plan.toCreate {
		if !fsx.PlainName(filepath.Base(dir)) {
			return child()
		}
	}
	if cancelled() {
		return machineAnswer{}, true, true
	}
	if len(plan.toCreate) > 0 {
		reconcileActiveUndoRuns()
	}
	sessionMkdirBeforeCreate()

	// Every folder that gets a new one inside is held until the end.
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
	created := make([]string, 0, len(plan.toCreate))
	existing := append([]string{}, plan.existing...)
	// undo takes back what was made, so that a child may start afresh; what
	// cannot be taken back is journalled and named.
	undo := func(cause error, at string) (machineAnswer, bool, bool) {
		for i := len(created) - 1; i >= 0; i-- {
			// Only the folder's own hold is let go: its parents stay held.
			key := strings.ToLower(created[i])
			if h, held := pins[key]; held {
				_ = windows.CloseHandle(h)
				delete(pins, key)
			}
			if os.Remove(created[i]) != nil {
				_, _ = recordMkdirUndoJournal(summarizeTargetList(opts.targets), created[:i+1], "partial")
				return sessionAnswer("mkdir", startedAt, VerdictNotProven, 2, "",
					fmt.Sprintf("mkdir: %v; %d folder(s) were made and are still there; check them before repeating the call", cause, i+1),
					nil, map[string]interface{}{"created": created[:i+1]}, nil, nil), true, false
			}
		}
		changed = false
		if errors.Is(cause, errSessionSwapped) {
			return sessionSwappedAnswer("mkdir", startedAt, at), true, false
		}
		return child()
	}
	for _, dir := range plan.toCreate {
		if err := pin(filepath.Dir(dir)); err != nil {
			return undo(err, filepath.Dir(dir))
		}
		made, err := createMkdirLevel(dir)
		if err != nil {
			return undo(err, dir)
		}
		if made {
			changed = true
			created = append(created, dir)
		} else {
			existing = append(existing, dir)
		}
		// The new folder is where it was asked for, or it is taken back.
		if err := pin(dir); err != nil {
			return undo(err, dir)
		}
	}

	var runID int64
	if len(created) > 0 && !opts.permanent {
		id, err := recordMkdirUndoJournal(summarizeTargetList(opts.targets), created, "completed")
		if err != nil {
			return sessionAnswer("mkdir", startedAt, VerdictNotProven, 2, "",
				fmt.Sprintf("cannot write undo journal: %v; the folders were made", err), nil,
				map[string]interface{}{"created": created}, nil, nil), true, false
		}
		runID = id
	}
	numbers := map[string]interface{}{
		"targets": len(plan.targets), "createdFolders": len(created), "existingFolders": len(existing),
	}
	data := map[string]interface{}{
		"targets": plan.targets, "created": created, "existing": existing,
		"summary": formatMkdirSummary(created, existing, runID, opts.permanent),
	}
	var descriptor *outcomeUndo
	switch {
	case len(created) == 0:
	case opts.permanent:
		data["undoable"], data["storage"] = false, "none"
		descriptor = &outcomeUndo{Storage: "none"}
	case runID > 0:
		numbers["runId"], data["runId"] = runID, runID
		data["undoable"], data["storage"] = true, "in-place"
		descriptor = &outcomeUndo{Available: true, Storage: "in-place", RunID: runID, Command: fmt.Sprintf("filedo undo %d", runID)}
	}
	var artifacts map[string]string
	if len(plan.targets) == 1 {
		artifacts = map[string]string{"destination": plan.targets[0]}
	}
	return sessionAnswer("mkdir", startedAt, VerdictDone, 0, "", "", numbers, data, artifacts, descriptor), true, false
}

// parseSessionDeleteArgs takes `delete <one file>` that asks for no
// confirmation and wants no undo; every other shape is the child's.
func parseSessionDeleteArgs(args []string) (target string, ok bool) {
	yes, permanent := false, false
	targets := 0
	for _, arg := range args {
		switch strings.ToLower(arg) {
		case "--yes", "-y", "--force", "/y":
			yes = true
		case "--permanent", "--no-undo":
			permanent = true
		case "nohist", "no_history":
		default:
			if strings.HasPrefix(arg, "-") {
				return "", false
			}
			target = arg
			targets++
		}
	}
	return target, targets == 1 && yes && (permanent || envNoRecycle())
}

// sessionDelete answers the permanent `delete` of one file.
func sessionDelete(args []string, workDir string, cancelled func() bool) (ans machineAnswer, answered, wasStopped bool) {
	startedAt := time.Now()
	var abs string
	changed := false
	defer func() {
		r := recover()
		switch {
		case r == nil:
		case changed:
			ans, answered, wasStopped = sessionAnswer("delete", startedAt, VerdictNotProven, 2, "",
				fmt.Sprintf("delete %s: internal error: %v; check it before repeating the call", abs, r), nil, nil, nil, nil), true, false
		default:
			ans, answered, wasStopped = machineAnswer{}, false, false
		}
	}()
	child := func() (machineAnswer, bool, bool) { return machineAnswer{}, false, false }

	raw, ok := parseSessionDeleteArgs(args)
	if !ok || undoProcessElevated() || isHelpWord(raw) || strings.EqualFold(raw, "info") {
		return child()
	}
	abs, ok = sessionMovePath(raw, workDir)
	if !ok {
		return child()
	}
	checked, ok := sessionLocalFile(abs)
	if !ok || checked.Mode().Perm()&0o200 == 0 {
		return child()
	}
	var protection wipeProtection
	if protection.checkUndoProtectedPath(abs) != nil || !sessionPlainAsSpelled(filepath.Dir(abs)) {
		return child()
	}
	if cancelled() {
		return machineAnswer{}, true, true
	}
	reconcileActiveUndoRuns()
	sessionDeleteBeforeOpen()

	name, err := windows.UTF16PtrFromString(fsx.LongPath(abs))
	if err != nil {
		return child()
	}
	h, err := windows.CreateFile(name, windows.DELETE|windows.FILE_READ_ATTRIBUTES,
		windows.FILE_SHARE_READ|windows.FILE_SHARE_WRITE|windows.FILE_SHARE_DELETE, nil,
		windows.OPEN_EXISTING, windows.FILE_FLAG_OPEN_REPARSE_POINT|windows.FILE_FLAG_BACKUP_SEMANTICS, 0)
	if err != nil {
		return child()
	}
	held := os.NewFile(uintptr(h), abs)
	defer held.Close()
	var info windows.ByHandleFileInformation
	if err := windows.GetFileInformationByHandle(h, &info); err != nil {
		return child()
	}
	final, err := sessionHandlePath(h)
	if err != nil {
		return child()
	}
	// From here on it is this very file, wherever its name goes.
	if info.FileAttributes&windows.FILE_ATTRIBUTE_REPARSE_POINT != 0 || !sessionSameSpelling(final, abs) {
		return sessionSwappedAnswer("delete", startedAt, abs), true, false
	}
	now, err := held.Stat()
	if err != nil || !os.SameFile(checked, now) ||
		info.FileAttributes&(windows.FILE_ATTRIBUTE_DIRECTORY|windows.FILE_ATTRIBUTE_READONLY) != 0 {
		return child()
	}
	if cancelled() {
		return machineAnswer{}, true, true
	}
	flags := uint32(windows.FILE_DISPOSITION_DELETE | windows.FILE_DISPOSITION_POSIX_SEMANTICS)
	if err := windows.SetFileInformationByHandle(h, windows.FileDispositionInfoEx,
		(*byte)(unsafe.Pointer(&flags)), uint32(unsafe.Sizeof(flags))); err != nil {
		return child()
	}
	changed = true
	size := now.Size()
	_ = held.Close()
	return sessionAnswer("delete", startedAt, VerdictDone, 0, "", "",
		map[string]interface{}{"deletedFiles": int64(1), "deletedBytes": size, "freedBytes": size},
		map[string]interface{}{"undoable": false, "storage": "none", "artifactsRemaining": false},
		nil, &outcomeUndo{Storage: "none"}), true, false
}
