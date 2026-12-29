//go:build windows

package main

import (
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"sort"
	"strings"
	"syscall"
	"time"

	"golang.org/x/sys/windows"

	"filedo/fsx"
)

// `filedo attrib` sets or clears the read-only, hidden, system and archive
// attributes, and `filedo touch` sets the modified, created and accessed dates
// of files and folders (FILEDO-0398). Both take many targets and masks, walk
// sub-folders on --recurse, honour --dry-run, --max-files, --max-duration, the
// stop file and --json, refuse drive roots, protected folders and reparse
// points, and record an undo run whose set_meta entries carry the old values.

// metaAttrMask is the set of attribute bits the verbs read, change and restore.
const metaAttrMask = windows.FILE_ATTRIBUTE_READONLY | windows.FILE_ATTRIBUTE_HIDDEN |
	windows.FILE_ATTRIBUTE_SYSTEM | windows.FILE_ATTRIBUTE_ARCHIVE

// metaSettableMask is every bit SetFileAttributes accepts; the rest (directory,
// reparse point, compressed, encrypted, sparse) are kept out of the call.
const metaSettableMask = metaAttrMask | windows.FILE_ATTRIBUTE_NOT_CONTENT_INDEXED |
	windows.FILE_ATTRIBUTE_OFFLINE | windows.FILE_ATTRIBUTE_TEMPORARY

type metaOptions struct {
	verb      string
	targets   []string
	recurse   bool
	permanent bool
	create    bool // touch: make a missing file, empty
	// attrib
	setAttrs   uint32
	clearAttrs uint32
	// touch
	when      time.Time
	fromPath  string
	modified  bool
	created   bool
	accessed  bool
	fromTimes metaTimes
}

type metaTimes struct {
	created, accessed, modified time.Time
}

type metaState struct {
	attrs uint32 // full attribute word
	times metaTimes
	isDir bool
}

type metaItem struct {
	path  string
	old   metaState
	attrs uint32 // planned full attribute word
	times metaTimes
}

var metaAttrLetters = map[byte]uint32{
	'r': windows.FILE_ATTRIBUTE_READONLY,
	'h': windows.FILE_ATTRIBUTE_HIDDEN,
	's': windows.FILE_ATTRIBUTE_SYSTEM,
	'a': windows.FILE_ATTRIBUTE_ARCHIVE,
}

// parseAttribToken reads "+r", "-h", "+rh" or "-sa"; ok is false for anything else.
func parseAttribToken(tok string) (set, clear uint32, ok bool) {
	if len(tok) < 2 || (tok[0] != '+' && tok[0] != '-') {
		return 0, 0, false
	}
	var bits uint32
	for i := 1; i < len(tok); i++ {
		b, known := metaAttrLetters[toLowerASCII(tok[i])]
		if !known {
			return 0, 0, false
		}
		bits |= b
	}
	if tok[0] == '+' {
		return bits, 0, true
	}
	return 0, bits, true
}

func toLowerASCII(c byte) byte {
	if c >= 'A' && c <= 'Z' {
		return c + 'a' - 'A'
	}
	return c
}

// parseTouchDate reads a local date/time (optional fraction on seconds) or an ISO 8601 / RFC 3339 instant with Z or offset.
func parseTouchDate(s string) (time.Time, error) {
	s = strings.TrimSpace(s)
	for _, layout := range []string{time.RFC3339Nano, "2006-01-02T15:04:05", "2006-01-02T15:04", "2006-01-02 15:04:05", "2006-01-02 15:04", "2006-01-02"} {
		var t time.Time
		var err error
		if layout == time.RFC3339Nano {
			t, err = time.Parse(layout, s)
		} else {
			t, err = time.ParseInLocation(layout, s, time.Local)
		}
		if err == nil {
			return t, nil
		}
	}
	return time.Time{}, fmt.Errorf("cannot read date %q (use YYYY-MM-DD[ HH:MM[:SS[.frac]]], YYYY-MM-DDTHH:MM[:SS[.frac]], or ISO 8601 YYYY-MM-DDTHH:MM:SS[.frac](Z|+-HH:MM))", s)
}

func parseMetaArgs(verb string, args []string) (metaOptions, error) {
	opts := metaOptions{verb: verb}
	haveDate := false
	endOpts := false
	for i := 0; i < len(args); i++ {
		arg := args[i]
		if !endOpts && arg == "--" {
			endOpts = true
			continue
		}
		if !endOpts {
			low := strings.ToLower(arg)
			if verb == "attrib" {
				if s, c, ok := parseAttribToken(arg); ok {
					opts.setAttrs |= s
					opts.clearAttrs |= c
					continue
				}
			}
			switch low {
			case "--recurse", "--recursive", "/s":
				opts.recurse = true
				continue
			case "--permanent", "--no-undo":
				opts.permanent = true
				continue
			case "nohist", "no_history":
				continue
			}
			if verb == "touch" {
				switch low {
				case "--modified":
					opts.modified = true
					continue
				case "--created":
					opts.created = true
					continue
				case "--create":
					opts.create = true
					continue
				case "--accessed":
					opts.accessed = true
					continue
				case "--all":
					opts.modified, opts.created, opts.accessed = true, true, true
					continue
				case "--date", "--from":
					if i+1 >= len(args) {
						return opts, exitClassf(10, "touch: %s needs a value", low)
					}
					i++
					if low == "--date" {
						t, err := parseTouchDate(args[i])
						if err != nil {
							return opts, exitClassf(10, "touch: %v", err)
						}
						opts.when = t
						haveDate = true
					} else {
						opts.fromPath = args[i]
					}
					continue
				}
			}
			if strings.HasPrefix(arg, "-") && len(arg) > 1 {
				if verb == "attrib" {
					return opts, exitClassf(10, "unknown option %q for attrib (supported: +r -r +h -h +s -s +a -a, --recurse, --dry-run, --permanent, --no-undo, --json)", arg)
				}
				return opts, exitClassf(10, "unknown option %q for touch (supported: --create, --date, --from, --modified, --created, --accessed, --all, --recurse, --dry-run, --permanent, --no-undo, --json)", arg)
			}
		}
		opts.targets = append(opts.targets, arg)
	}
	if len(opts.targets) == 0 {
		if verb == "attrib" {
			return opts, exitClassf(10, "attrib requires at least one path: filedo attrib <path|mask>.. +r|-r +h|-h +s|-s +a|-a [--recurse] [--json]")
		}
		return opts, exitClassf(10, "touch requires at least one path: filedo touch <path|mask>.. [--date <date>|--from <file>] [--modified] [--created] [--accessed] [--recurse] [--json]")
	}
	if verb == "attrib" {
		if opts.setAttrs == 0 && opts.clearAttrs == 0 {
			return opts, exitClassf(10, "attrib needs at least one change: +r -r +h -h +s -s +a -a")
		}
		if opts.setAttrs&opts.clearAttrs != 0 {
			return opts, exitClassf(10, "attrib: the same attribute is both set and cleared")
		}
		return opts, nil
	}
	if haveDate && opts.fromPath != "" {
		return opts, exitClassf(10, "touch: give --date or --from, not both")
	}
	if !opts.modified && !opts.created && !opts.accessed {
		opts.modified = true
	}
	if !haveDate && opts.fromPath == "" {
		opts.when = time.Now()
	}
	return opts, nil
}

// readMetaState reads attributes and the three dates without following a
// reparse point.
func readMetaState(path string) (metaState, error) {
	info, err := os.Lstat(path)
	if err != nil {
		return metaState{}, err
	}
	d, ok := info.Sys().(*syscall.Win32FileAttributeData)
	if !ok {
		return metaState{}, fmt.Errorf("cannot read attributes of %q", path)
	}
	return metaState{
		attrs: d.FileAttributes,
		isDir: info.IsDir(),
		times: metaTimes{
			created:  time.Unix(0, d.CreationTime.Nanoseconds()),
			accessed: time.Unix(0, d.LastAccessTime.Nanoseconds()),
			modified: time.Unix(0, d.LastWriteTime.Nanoseconds()),
		},
	}, nil
}

// writeMetaTimesForRun is the seam tests use to force a metadata write failure
// deterministically (FILE_WRITE_ATTRIBUTES ignores shareMode=0 on Windows).
var writeMetaTimesForRun = writeMetaTimes

// writeMetaTimes sets the given dates; a zero time leaves that date alone.
// FILE_WRITE_ATTRIBUTES is allowed on read-only files, and backup semantics
// opens folders.
func writeMetaTimes(path string, t metaTimes) error {
	p, err := windows.UTF16PtrFromString(path)
	if err != nil {
		return err
	}
	h, err := windows.CreateFile(p, windows.FILE_WRITE_ATTRIBUTES, windows.FILE_SHARE_READ|windows.FILE_SHARE_WRITE|windows.FILE_SHARE_DELETE, nil,
		windows.OPEN_EXISTING, windows.FILE_FLAG_BACKUP_SEMANTICS|windows.FILE_FLAG_OPEN_REPARSE_POINT, 0)
	if err != nil {
		return err
	}
	defer windows.CloseHandle(h)
	ft := func(x time.Time) *windows.Filetime {
		if x.IsZero() {
			return nil
		}
		f := windows.NsecToFiletime(x.UnixNano())
		return &f
	}
	return windows.SetFileTime(h, ft(t.created), ft(t.accessed), ft(t.modified))
}

func writeMetaAttrs(path string, attrs uint32) error {
	p, err := windows.UTF16PtrFromString(path)
	if err != nil {
		return err
	}
	v := attrs & metaSettableMask
	if v == 0 {
		v = windows.FILE_ATTRIBUTE_NORMAL
	}
	return windows.SetFileAttributes(p, v)
}

func metaSameInstant(a, b time.Time) bool {
	return a.UnixNano()/100 == b.UnixNano()/100
}

// metaPlanned computes the attributes and dates one path should get.
func (o *metaOptions) metaPlanned(st metaState) (uint32, metaTimes) {
	if o.verb == "attrib" {
		return (st.attrs &^ o.clearAttrs) | o.setAttrs, metaTimes{}
	}
	var t metaTimes
	src := metaTimes{created: o.when, accessed: o.when, modified: o.when}
	if o.fromPath != "" {
		src = o.fromTimes
	}
	if o.created {
		t.created = src.created
	}
	if o.accessed {
		t.accessed = src.accessed
	}
	if o.modified {
		t.modified = src.modified
	}
	return st.attrs, t
}

func metaNeedsChange(it metaItem) bool {
	if it.attrs&metaAttrMask != it.old.attrs&metaAttrMask {
		return true
	}
	if !it.times.created.IsZero() && !metaSameInstant(it.times.created, it.old.times.created) {
		return true
	}
	if !it.times.accessed.IsZero() && !metaSameInstant(it.times.accessed, it.old.times.accessed) {
		return true
	}
	if !it.times.modified.IsZero() && !metaSameInstant(it.times.modified, it.old.times.modified) {
		return true
	}
	return false
}

// expandMetaTargets resolves paths and masks, refuses protected targets and
// reparse points, and with recurse walks every matched folder; a mask with
// recurse is matched in its folder and in every sub-folder (attrib /s).
func expandMetaTargets(o *metaOptions) ([]string, error) {
	var out []string
	seen := map[string]bool{}
	add := func(p string) {
		k := strings.ToLower(filepath.Clean(p))
		if !seen[k] {
			seen[k] = true
			out = append(out, p)
		}
	}
	var protection wipeProtection // read once for all of them
	for _, raw := range o.targets {
		norm, err := normalizeInspectTarget(raw)
		if err != nil {
			return nil, err
		}
		norm = filepath.Clean(norm)
		if err := protection.checkUndoProtectedPath(norm); err != nil {
			return nil, err
		}
		if fsx.HasMask(norm) {
			dir, pattern := filepath.Split(norm)
			dir = trimTrailingSeparators(dir)
			if fsx.HasMask(dir) {
				return nil, exitClassf(10, "%s: wildcards are allowed in the last path part only: %q", o.verb, raw)
			}
			if err := metaCheckTop(dir); err != nil {
				return nil, err
			}
			before := len(out)
			if werr := metaWalkMask(dir, pattern, o.recurse, add); werr != nil {
				return nil, werr
			}
			if len(out) == before {
				return nil, exitClassf(11, "nothing matched %q", raw)
			}
			continue
		}
		p := trimTrailingSeparators(norm)
		if err := metaCheckTop(p); err != nil {
			return nil, err
		}
		add(p)
		if o.recurse {
			if info, _ := os.Lstat(p); info != nil && info.IsDir() {
				if werr := metaWalkMask(p, "*", true, add); werr != nil {
					return nil, werr
				}
			}
		}
	}
	return out, nil
}

// metaCheckTop refuses a missing path, a protected one and a reparse point.
func metaCheckTop(p string) error {
	if err := checkUndoProtectedPath(p); err != nil {
		return err
	}
	info, err := os.Lstat(p)
	if err != nil {
		if errors.Is(err, os.ErrNotExist) {
			return exitClassf(11, "target %q does not exist", p)
		}
		return preRunError(fmt.Errorf("target %q is not accessible: %w", p, err))
	}
	if isInspectReparseLink(p, info) {
		return &jsonRefusalError{
			code:   12,
			reason: reasonProtectedTarget,
			err:    fmt.Errorf("refusing reparse point %q (junction/symlink/mount point)", p),
		}
	}
	return nil
}

// metaWalkMask adds the entries of dir whose names match pattern, and with
// recurse descends every sub-folder; reparse points are reported and neither
// changed nor entered.
func metaWalkMask(dir, pattern string, recurse bool, add func(string)) error {
	entries, err := os.ReadDir(dir)
	if err != nil {
		return preRunError(fmt.Errorf("cannot read folder %q: %w", dir, err))
	}
	sort.Slice(entries, func(i, j int) bool { return entries[i].Name() < entries[j].Name() })
	for _, e := range entries {
		full := fsx.Child(dir, e.Name())
		info, ierr := os.Lstat(full)
		if ierr != nil {
			return preRunError(fmt.Errorf("cannot read %q: %w", full, ierr))
		}
		if isInspectReparseLink(full, info) {
			runItem("skipped", full, "reparse point (junction/symlink/mount point) is not changed or entered")
			continue
		}
		if fsx.MatchName(pattern, e.Name()) {
			add(full)
		}
		if recurse && info.IsDir() {
			if werr := metaWalkMask(full, pattern, true, add); werr != nil {
				return werr
			}
		}
	}
	return nil
}

func metaJournalLine(seq int, it metaItem, phase string) undoJournalLine {
	newTimes := it.old.times
	if !it.times.created.IsZero() {
		newTimes.created = it.times.created
	}
	if !it.times.accessed.IsZero() {
		newTimes.accessed = it.times.accessed
	}
	if !it.times.modified.IsZero() {
		newTimes.modified = it.times.modified
	}
	return undoJournalLine{
		Kind:     undoJournalEntry,
		Seq:      seq,
		Op:       undoOpSetMeta,
		Phase:    phase,
		Dst:      it.path,
		IsDir:    it.old.isDir,
		Attrs:    it.old.attrs & metaAttrMask,
		NewAttrs: it.attrs & metaAttrMask,
		Ctime:    it.old.times.created.Format(time.RFC3339Nano),
		Atime:    it.old.times.accessed.Format(time.RFC3339Nano),
		Mtime:    it.old.times.modified.Format(time.RFC3339Nano),
		NewMtime: newTimes.modified.Format(time.RFC3339Nano),
	}
}

// undoSetMetaEntry writes the old attributes and dates back unless the path
// was changed after the run (its attributes or modified date differ from what
// the run left), which is a conflict kept untouched. As a part of the undo of a
// chain or a batch the date of a folder does not count: a later step that put
// something into the folder moved it (FILEDO-1384).
func undoSetMetaEntry(e *undoEntryState, part bool) (string, string) {
	cur, err := readMetaState(e.Dst)
	if err != nil {
		if errors.Is(err, os.ErrNotExist) {
			return "lost", "the file or folder is no longer there"
		}
		return "failed", err.Error()
	}
	if cur.attrs&metaAttrMask != e.NewAttrs&metaAttrMask || (!e.NewMtime.IsZero() && !(part && e.IsDir) && !metaSameInstant(cur.times.modified, e.NewMtime)) {
		return "conflict", "attributes or modified date changed after the run (kept untouched)"
	}
	// Dates first: a read-only attribute does not block FILE_WRITE_ATTRIBUTES,
	// and restoring attributes last keeps the archive bit as recorded.
	if werr := writeMetaTimes(e.Dst, metaTimes{created: e.Ctime, accessed: e.Atime, modified: e.Mtime}); werr != nil {
		return "failed", werr.Error()
	}
	if aerr := writeMetaAttrs(e.Dst, (cur.attrs&^metaAttrMask)|(e.Attrs&metaAttrMask)); aerr != nil {
		return "failed", aerr.Error()
	}
	return "restored", ""
}

func metaAttrString(a uint32) string {
	var b strings.Builder
	for _, l := range []byte{'r', 'h', 's', 'a'} {
		if a&metaAttrLetters[l] != 0 {
			b.WriteByte(l - 'a' + 'A')
		} else {
			b.WriteByte('-')
		}
	}
	return b.String()
}

func handleAttribCommand(args []string, hl *HistoryLogger) error {
	return handleMetaCommand("attrib", args, hl)
}

func handleTouchCommand(args []string, hl *HistoryLogger) error {
	return handleMetaCommand("touch", args, hl)
}

func handleMetaCommand(verb string, args []string, hl *HistoryLogger) error {
	opts, err := parseMetaArgs(verb, args)
	if err != nil {
		usageFailure(verb, append([]string{verb}, args...), "%v", err)
		return err
	}
	targetSummary := summarizeTargetList(opts.targets)
	hl.SetCommand(verb, targetSummary, verb)
	beginRun(runActs, verb, targetSummary, append([]string{verb}, args...))
	if err := validatePlanOutForNonCD(verb); err != nil {
		return err
	}
	restoreModes, rmErr := applyPendingRunModes(verb)
	if rmErr != nil {
		return rmErr
	}
	defer restoreModes()

	if opts.fromPath != "" {
		ref, ferr := normalizeInspectTarget(opts.fromPath)
		if ferr != nil {
			return ferr
		}
		st, serr := readMetaState(ref)
		if serr != nil {
			if errors.Is(serr, os.ErrNotExist) {
				return exitClassf(11, "touch: reference %q does not exist", opts.fromPath)
			}
			return preRunError(fmt.Errorf("touch: cannot read reference %q: %w", opts.fromPath, serr))
		}
		opts.fromTimes = st.times
	}

	missing, err := opts.takeMissing()
	if err != nil {
		return err
	}
	paths, err := expandMetaTargets(&opts)
	if err != nil {
		return err
	}
	var items []metaItem
	unchanged := 0
	for _, p := range paths {
		st, serr := readMetaState(p)
		if serr != nil {
			return preRunError(fmt.Errorf("cannot read %q: %w", p, serr))
		}
		it := metaItem{path: p, old: st}
		it.attrs, it.times = opts.metaPlanned(st)
		if !metaNeedsChange(it) {
			unchanged++
			continue
		}
		items = append(items, it)
	}
	if caps := activeGuardrails(); caps.MaxFiles > 0 {
		if gerr := refuseGuardrailPreflight(verb, int64(len(items)+len(missing)), 0, caps); gerr != nil {
			return gerr
		}
	}
	runNumber("targets", int64(len(paths)+len(missing)))
	runNumber("plannedItems", int64(len(items)+len(missing)))
	runNumber("unchangedItems", int64(unchanged))

	if isDryRun() {
		planned := append(make([]string, 0, len(items)+len(missing)), missing...)
		for _, it := range items {
			planned = append(planned, it.path)
		}
		summary := fmt.Sprintf("Dry run (%s): would change %d item(s), %d already as asked; nothing changed.", verb, len(planned), unchanged)
		runSummary(summary)
		runSetData(map[string]interface{}{
			"dryRun":       true,
			"planned":      planned,
			"undoFeasible": !opts.permanent,
			"summary":      summary,
		})
		fmt.Println(summary)
		return nil
	}

	var j *undoJournalWriter
	var runID int64
	if !opts.permanent && len(items)+len(missing) > 0 {
		opened, jerr := openUndoJournal(undoRunHeader{
			Operation:    verb,
			Summary:      targetSummary,
			Undoable:     true,
			Storage:      "in-place",
			PlannedFiles: int64(len(items) + len(missing)),
		})
		if jerr != nil {
			return fmt.Errorf("cannot write undo journal: %w", jerr)
		}
		j = opened
		if len(items) > 0 {
			intents := make([]undoJournalLine, len(items))
			for i, it := range items {
				intents[i] = metaJournalLine(i+1, it, undoPhaseIntent)
			}
			if werr := j.recordEntries(intents); werr != nil {
				_ = j.closeFinish("failed", 0, 0, 0)
				return fmt.Errorf("cannot write undo journal: %w", werr)
			}
		}
	}

	var changed []metaItem
	var completions []undoJournalLine
	if j != nil && len(items) > 0 {
		completions = make([]undoJournalLine, 0, len(items))
	}
	stopped := false
	made, runErr := opts.createMissing(missing)
	if j != nil && len(made) > 0 {
		for i := range made {
			made[i].Seq = len(items) + i + 1
		}
		if werr := j.recordCompletions(made); werr != nil && runErr == nil {
			runErr = fmt.Errorf("cannot write undo journal: %w", werr)
		}
	}
	for i, it := range items {
		seq := i + 1
		if runStopRequested() {
			stopped = true
			runErr = errRunStopped
			if j != nil {
				for k := i; k < len(items); k++ {
					completions = append(completions, undoJournalLine{Seq: k + 1, Op: undoOpSetMeta, Phase: undoPhaseAborted})
				}
			}
			break
		}
		if guardTimeBudgetExpired() {
			stopped = true
			runErr = guardBudgetErr(fmt.Sprintf("changed %d of %d item(s)", len(changed), len(items)))
			if j != nil {
				for k := i; k < len(items); k++ {
					completions = append(completions, undoJournalLine{Seq: k + 1, Op: undoOpSetMeta, Phase: undoPhaseAborted})
				}
			}
			break
		}
		var werr error
		if verb == "touch" {
			werr = writeMetaTimesForRun(it.path, it.times)
		} else {
			werr = writeMetaAttrs(it.path, it.attrs)
		}
		if werr != nil {
			runItem("failed", it.path, werr.Error())
			if j != nil {
				completions = append(completions, undoJournalLine{Seq: seq, Op: undoOpSetMeta, Phase: undoPhaseAborted})
			}
			if runErr == nil {
				runErr = werr
			}
			continue
		}
		if verb == "attrib" {
			runItem("changed", it.path, metaAttrString(it.old.attrs)+" -> "+metaAttrString(it.attrs))
		} else {
			runItem("changed", it.path, "")
		}
		changed = append(changed, it)
		if j != nil {
			completions = append(completions, undoJournalLine{Seq: seq, Op: undoOpSetMeta, Phase: undoPhaseDone})
		}
	}

	if len(changed)+len(made) > 0 {
		if opts.permanent {
			runData("undoable", false)
			runData("storage", "none")
			runUndo(false, "none", 0)
		} else if j != nil {
			status := "completed"
			if stopped {
				status = "stopped"
			} else if runErr != nil {
				status = "partial"
			}
			if werr := j.recordCompletions(completions); werr != nil && runErr == nil {
				runErr = fmt.Errorf("cannot write undo journal: %w", werr)
			}
			if cerr := j.closeFinish(status, int64(len(changed)+len(made)), 0, 0); cerr != nil && runErr == nil {
				runErr = fmt.Errorf("cannot write undo journal: %w", cerr)
			}
			runID = j.runID
			runNumber("runId", runID)
			runData("runId", runID)
			runData("undoable", true)
			runData("storage", "in-place")
			runUndo(true, "in-place", runID)
		}
	} else if j != nil {
		if len(completions) > 0 {
			_ = j.recordCompletions(completions)
		}
		status := "failed"
		if stopped {
			status = "stopped"
		}
		_ = j.closeFinish(status, 0, 0, 0)
	}
	failed := len(items) - len(changed) + len(missing) - len(made)
	if stopped {
		failed = 0
	}
	summary := fmt.Sprintf("%s: changed %d item(s), %d already as asked", verb, len(changed)+len(made), unchanged)
	if len(made) > 0 {
		summary += fmt.Sprintf(", %d of them created", len(made))
	}
	if failed > 0 {
		summary += fmt.Sprintf(", %d failed", failed)
	}
	if runID > 0 {
		summary += fmt.Sprintf(" (run %d, undo with: filedo undo %d)", runID, runID)
	} else if opts.permanent && len(changed)+len(made) > 0 {
		summary += " (no undo)"
	}
	runNumber("changedItems", int64(len(changed)+len(made)))
	if opts.create {
		runNumber("createdFiles", len(made))
	}
	runNumber("failedItems", int64(failed))
	runData("summary", summary)
	runSummary(summary)
	fmt.Println(summary)
	return runErr
}
