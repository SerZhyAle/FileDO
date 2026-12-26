//go:build windows

package main

import (
	"encoding/binary"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"unsafe"

	"golang.org/x/sys/windows"

	"filedo/fsx"
)

// `filedo link <new-link> <target>` makes a junction or a symbolic link, never
// replaces an occupied name, and records an undo run that removes the link only
// (FILEDO-1049). No mklink process is started.

const (
	linkKindJunction = "junction"
	linkKindSymlink  = "symlink"

	// SYMBOLIC_LINK_FLAG_ALLOW_UNPRIVILEGED_CREATE, not in x/sys.
	symlinkUnprivileged = 0x2

	linkUsage = "filedo link <new-link> <target> [--symlink|--junction] [--dry-run] [--no-undo] [--json]"
)

type linkOptions struct {
	name      string
	target    string
	kind      string // "" chooses by the target
	permanent bool
}

type linkPlan struct {
	name   string
	target string
	kind   string
	isDir  bool
}

func parseLinkArgs(args []string) (linkOptions, error) {
	var opts linkOptions
	var paths []string
	endOpts := false
	for _, arg := range args {
		if !endOpts && arg == "--" {
			endOpts = true
			continue
		}
		if !endOpts {
			switch strings.ToLower(arg) {
			case "--symlink", "--junction":
				kind := strings.ToLower(arg[2:])
				if opts.kind != "" && opts.kind != kind {
					return opts, exitClassf(10, "link: give --symlink or --junction, not both")
				}
				opts.kind = kind
				continue
			case "--permanent", "--no-undo":
				opts.permanent = true
				continue
			case "nohist", "no_history":
				continue
			}
			if strings.HasPrefix(arg, "-") {
				return opts, exitClassf(10, "unknown option %q for link (supported: --symlink, --junction, --dry-run, --permanent, --no-undo, --json)", arg)
			}
		}
		paths = append(paths, arg)
	}
	if len(paths) != 2 {
		return opts, exitClassf(10, "link needs the new link and its target: %s", linkUsage)
	}
	opts.name, opts.target = paths[0], paths[1]
	return opts, nil
}

func linkRefusal(code int, reason, format string, args ...interface{}) error {
	return &jsonRefusalError{code: code, reason: reason, err: fmt.Errorf(format, args...)}
}

// linkPlainPath drops the `\\?\` spelling so two names of one path compare.
func linkPlainPath(p string) string {
	switch {
	case hasPrefixFold(p, `\\?\UNC\`):
		p = `\\` + p[len(`\\?\UNC\`):]
	case len(p) >= 6 && strings.HasPrefix(p, `\\?\`) && p[5] == ':':
		p = p[4:]
	}
	return filepath.Clean(p)
}

func linkIsUNC(p string) bool {
	p = linkPlainPath(p)
	return strings.HasPrefix(p, `\\`) && !strings.HasPrefix(p, `\\?\`) && !strings.HasPrefix(p, `\\.\`)
}

// linkTargetIsNetwork reports a share path, a mapped drive, or a local name
// that resolves to a share.
func linkTargetIsNetwork(p string) bool {
	if linkIsUNC(p) {
		return true
	}
	if vol := filepath.VolumeName(linkPlainPath(p)); len(vol) == 2 {
		if root, err := windows.UTF16PtrFromString(vol + `\`); err == nil && windows.GetDriveType(root) == windows.DRIVE_REMOTE {
			return true
		}
	}
	resolved, err := resolvedPath(p)
	return err == nil && linkIsUNC(resolved)
}

// planLink checks both names and picks the kind; it changes nothing.
func planLink(opts linkOptions) (linkPlan, error) {
	var plan linkPlan
	for _, raw := range []string{opts.name, opts.target} {
		check := strings.TrimPrefix(raw, `\\?\`)
		if strings.TrimSpace(raw) == "" || strings.ContainsAny(check, "*?\x00") {
			return plan, exitClassf(10, "link: %q is not a usable path (empty, or with wildcard characters)", raw)
		}
	}
	name, err := normalizeMkdirTarget(opts.name)
	if err != nil {
		return plan, err
	}
	if _, serr := os.Lstat(name); serr == nil {
		return plan, linkRefusal(10, reasonConflict, "cannot create link %q: the name is occupied and is never replaced", name)
	} else if !errors.Is(serr, os.ErrNotExist) {
		return plan, preRunError(fmt.Errorf("cannot access %q: %w", name, serr))
	}
	if info, serr := os.Stat(filepath.Dir(name)); serr != nil || !info.IsDir() {
		return plan, exitClassf(11, "cannot create link %q: its folder does not exist", name)
	}
	// The protected places and reparse ancestors mkdir refuses.
	if _, err := validateMkdirTarget(&wipeProtection{}, opts.name, name); err != nil {
		return plan, err
	}

	if err := refuseRawDeviceOrAbs(opts.target); err != nil {
		return plan, err
	}
	target := filepath.Clean(opts.target)
	if !strings.HasPrefix(opts.target, `\\`) {
		if target, err = fsx.Abs(opts.target); err != nil {
			return plan, exitClassf(10, "link: cannot resolve target %q: %v", opts.target, err)
		}
	}
	info, serr := os.Stat(target)
	if serr != nil {
		if _, lerr := os.Lstat(target); lerr == nil {
			return plan, linkRefusal(10, reasonConflict, "cannot link to %q: it is a link that leads nowhere or back to itself (%v)", target, serr)
		}
		if errors.Is(serr, os.ErrNotExist) {
			return plan, exitClassf(11, "target %q does not exist", target)
		}
		return plan, preRunError(fmt.Errorf("target %q is not accessible: %w", target, serr))
	}

	network := linkTargetIsNetwork(target)
	kind := opts.kind
	if kind == "" {
		kind = linkKindSymlink
		if info.IsDir() && !network {
			kind = linkKindJunction
		}
	}
	if kind == linkKindJunction {
		if !info.IsDir() {
			return plan, linkRefusal(10, reasonBadArgument, "a junction cannot point to a file: %q (use --symlink)", target)
		}
		if network {
			return plan, linkRefusal(10, reasonBadArgument, "a junction cannot point to a network path: %q (use --symlink)", target)
		}
	}
	if info.IsDir() {
		// Both names are resolved through any links on the way.
		inside, werr := pathWithin(name, target)
		if werr != nil {
			return plan, preRunError(fmt.Errorf("cannot resolve %q and %q: %w", name, target, werr))
		}
		if inside {
			return plan, linkRefusal(10, reasonConflict, "cannot create link %q: it would lie inside its own target %q and lead back to itself", name, target)
		}
	}
	return linkPlan{name: name, target: target, kind: kind, isDir: info.IsDir()}, nil
}

// junctionReparseData is the REPARSE_DATA_BUFFER of a mount point.
func junctionReparseData(target string) ([]byte, error) {
	print := linkPlainPath(target)
	sub, err := windows.UTF16FromString(`\??\` + strings.TrimPrefix(print, `\\?\`))
	if err != nil {
		return nil, err
	}
	shown, err := windows.UTF16FromString(print)
	if err != nil {
		return nil, err
	}
	subLen, shownLen := (len(sub)-1)*2, (len(shown)-1)*2
	data := 8 + len(sub)*2 + len(shown)*2
	if data+8 > windows.MAXIMUM_REPARSE_DATA_BUFFER_SIZE {
		return nil, fmt.Errorf("target path is too long for a junction: %q", target)
	}
	b := make([]byte, 8+data)
	le := binary.LittleEndian
	le.PutUint32(b[0:], windows.IO_REPARSE_TAG_MOUNT_POINT)
	le.PutUint16(b[4:], uint16(data))
	le.PutUint16(b[10:], uint16(subLen))
	le.PutUint16(b[12:], uint16(subLen+2))
	le.PutUint16(b[14:], uint16(shownLen))
	for i, c := range append(sub, shown...) {
		le.PutUint16(b[16+i*2:], c)
	}
	return b, nil
}

func createJunction(name, target string) error {
	data, err := junctionReparseData(target)
	if err != nil {
		return err
	}
	return createReparseFolder(name, data)
}

// createReparseFolder makes a new folder and sets the reparse data on it.
func createReparseFolder(name string, data []byte) (err error) {
	if err := os.Mkdir(name, 0o755); err != nil {
		return err
	}
	// Only the empty folder made above is removed when the link cannot be set.
	defer func() {
		if err != nil {
			_ = os.Remove(name)
		}
	}()
	p, err := windows.UTF16PtrFromString(longPathForAPI(name))
	if err != nil {
		return err
	}
	h, err := windows.CreateFile(p, windows.GENERIC_WRITE, 0, nil, windows.OPEN_EXISTING,
		windows.FILE_FLAG_BACKUP_SEMANTICS|windows.FILE_FLAG_OPEN_REPARSE_POINT, 0)
	if err != nil {
		return err
	}
	defer windows.CloseHandle(h)
	var returned uint32
	return windows.DeviceIoControl(h, windows.FSCTL_SET_REPARSE_POINT, &data[0], uint32(len(data)), nil, 0, &returned, nil)
}

func createSymlink(name, target string, isDir bool) error {
	n, err := windows.UTF16PtrFromString(longPathForAPI(name))
	if err != nil {
		return err
	}
	t, err := windows.UTF16PtrFromString(target)
	if err != nil {
		return err
	}
	var flags uint32
	if isDir {
		flags = windows.SYMBOLIC_LINK_FLAG_DIRECTORY
	}
	err = windows.CreateSymbolicLink(n, t, flags|symlinkUnprivileged)
	if errors.Is(err, windows.ERROR_INVALID_PARAMETER) {
		err = windows.CreateSymbolicLink(n, t, flags)
	}
	if errors.Is(err, windows.ERROR_PRIVILEGE_NOT_HELD) {
		return linkRefusal(12, reasonPermission, "Windows refused the symbolic link %q: this account lacks the right. Turn on Developer Mode, or run from an administrator console", name)
	}
	return err
}

// linkStillOurs says why the name of a create_link entry no longer holds the
// link the run made, or "" when it does.
func linkStillOurs(e *undoEntryState) string {
	isLink, kind, target := inspectPathLink(e.Dst)
	if !isLink {
		return "the name now holds something else (kept untouched)"
	}
	if kind != e.LinkKind || !strings.EqualFold(linkPlainPath(target), linkPlainPath(e.Src)) {
		return "the link now leads elsewhere (kept untouched)"
	}
	return ""
}

// removeLinkOnly opens the link itself and deletes that one name; the handle
// never follows to the target, and a name without a reparse point is refused.
func removeLinkOnly(path string) error {
	p, err := windows.UTF16PtrFromString(longPathForAPI(path))
	if err != nil {
		return err
	}
	h, err := windows.CreateFile(p, windows.DELETE|windows.FILE_READ_ATTRIBUTES,
		windows.FILE_SHARE_READ|windows.FILE_SHARE_WRITE|windows.FILE_SHARE_DELETE, nil, windows.OPEN_EXISTING,
		windows.FILE_FLAG_BACKUP_SEMANTICS|windows.FILE_FLAG_OPEN_REPARSE_POINT, 0)
	if err != nil {
		return err
	}
	defer windows.CloseHandle(h)
	var info windows.ByHandleFileInformation
	if err := windows.GetFileInformationByHandle(h, &info); err != nil {
		return err
	}
	if info.FileAttributes&windows.FILE_ATTRIBUTE_REPARSE_POINT == 0 {
		return fmt.Errorf("%q is not a link", path)
	}
	del := byte(1)
	return windows.SetFileInformationByHandle(h, windows.FileDispositionInfo, (*byte)(unsafe.Pointer(&del)), 1)
}

// undoCreateLinkEntry removes the link a run made and nothing behind it.
func undoCreateLinkEntry(e *undoEntryState) (string, string) {
	if _, err := os.Lstat(e.Dst); errors.Is(err, os.ErrNotExist) {
		return "restored", ""
	} else if err != nil {
		return "failed", err.Error()
	}
	if why := linkStillOurs(e); why != "" {
		return "conflict", why
	}
	if err := removeLinkOnly(e.Dst); err != nil {
		return "failed", err.Error()
	}
	return "restored", ""
}

// createRecordedLink journals the intent, makes the link and journals the
// result, so an interrupted run is repaired from what is on disk.
func createRecordedLink(plan linkPlan, record bool) (int64, error) {
	create := func() error {
		if plan.kind == linkKindJunction {
			return createJunction(plan.name, plan.target)
		}
		return createSymlink(plan.name, plan.target, plan.isDir)
	}
	if !record {
		return 0, create()
	}
	j, err := openUndoJournal(undoRunHeader{
		Operation:    "link",
		Summary:      plan.name,
		Undoable:     true,
		Storage:      "in-place",
		PlannedFiles: 1,
	})
	if err != nil {
		return 0, fmt.Errorf("cannot write undo journal: %w", err)
	}
	line := undoJournalLine{Seq: 1, Op: undoOpCreateLink, Phase: undoPhaseIntent, Src: plan.target, Dst: plan.name, LinkKind: plan.kind}
	if err := j.recordEntry(line); err != nil {
		_ = j.closeFinish("failed", 0, 0, 0)
		return 0, fmt.Errorf("cannot write undo journal: %w", err)
	}
	if err := create(); err != nil {
		line.Phase = undoPhaseAborted
		_ = j.recordEntry(line)
		_ = j.closeFinish("failed", 0, 0, 0)
		return 0, err
	}
	line.Phase = undoPhaseDone
	if err := j.recordEntry(line); err != nil {
		return j.runID, fmt.Errorf("the link was made, but the undo journal cannot be written: %w", err)
	}
	return j.runID, j.closeFinish("completed", 1, 0, 0)
}

func handleLinkCommand(args []string, hl *HistoryLogger) error {
	opts, err := parseLinkArgs(args)
	if err != nil {
		usageFailure("link", append([]string{"link"}, args...), "%v", err)
		return err
	}
	hl.SetCommand("link", opts.name, "link")
	beginRun(runActs, "link", opts.name, append([]string{"link"}, args...))
	if err := validatePlanOutForNonCD("link"); err != nil {
		return err
	}
	restoreModes, rmErr := applyPendingRunModes("link")
	if rmErr != nil {
		return rmErr
	}
	defer restoreModes()

	plan, err := planLink(opts)
	if err != nil {
		return err
	}
	runData("kind", plan.kind)
	runData("link", plan.name)
	runData("target", plan.target)

	if isDryRun() {
		summary := fmt.Sprintf("Dry run (link): would create a %s %s -> %s; nothing created.", plan.kind, plan.name, plan.target)
		runData("dryRun", true)
		runData("undoFeasible", !opts.permanent)
		runData("summary", summary)
		runSummary(summary)
		fmt.Println(summary)
		return nil
	}
	if runStopRequested() {
		return errRunStopped
	}

	runID, err := createRecordedLink(plan, !opts.permanent)
	if runID > 0 {
		runNumber("runId", runID)
		runData("runId", runID)
		runData("undoable", true)
		runData("storage", "in-place")
		runUndo(true, "in-place", runID)
	}
	if err != nil {
		return err
	}
	summary := fmt.Sprintf("Created %s %s -> %s", plan.kind, plan.name, plan.target)
	if runID > 0 {
		summary += fmt.Sprintf(" (run %d, undo with: filedo undo %d)", runID, runID)
	} else {
		runData("undoable", false)
		runData("storage", "none")
		runUndo(false, "none", 0)
		summary += " (no undo)"
	}
	runArtifact("destination", plan.name)
	runData("summary", summary)
	runSummary(summary)
	fmt.Println(summary)
	return nil
}
