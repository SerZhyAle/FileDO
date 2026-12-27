package main

import (
	"errors"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"strings"
	"time"

	"golang.org/x/term"

	"filedo/callstat"
	"filedo/fdsec"
	"filedo/fsx"
)

// Listing a container's entries and extracting chosen ones (FILEDO-0442):
//
//	filedo fdsec list <container> [pe:<VAR>|pf:<file>|k:<key>] [--json]
//	filedo fdsec extract <container> (to <dir> | --temp) [--entry <path>].. [--entries-from <list>]
//	    [--on-conflict <policy>] [-y] [--permanent] [pe:<VAR>|pf:<file>|k:<key>]
//
// Neither form takes the password on the command line, and an entry path is
// sealed metadata: it is shown on the console and in the --json answer the
// caller asked for, and never reaches history.json, the event file or an error
// message (the redaction of fdsec_redact.go covers --entry).

// fdsecExtractDirPrefix marks a sandbox holding extracted entries; the startup
// sweep of fdsec_reveal.go removes what a dead run left under it.
const fdsecExtractDirPrefix = "ex-"

// fdsecExtractReadyNote opens the event-file note and the console line that
// hand the temporary folder to the caller while the run holds it.
const fdsecExtractReadyNote = "Temporary folder ready: "

type fdsecEntryOpts struct {
	entries     []string
	entriesFrom string
	temp        bool
	cred        credArg
	fdsecOpts   // to, haveTo, conflict, haveConflict, assumeYes, permanent
}

func parseFdsecEntryArgs(sub string, args []string) (*fdsecEntryOpts, error) {
	o := &fdsecEntryOpts{}
	extract := sub == "extract"
	for i := 0; i < len(args); i++ {
		t := args[i]
		lt := strings.ToLower(t)
		if lt == "nohist" || lt == "no_history" {
			continue
		}
		if isCredentialToken(t) {
			a, _ := credentialToken(t)
			if a.src == "p" {
				return nil, usagef("fdsec %s never takes the password on the command line: type it at the prompt, or pass pf:<file>, pe:<VAR> or k:<keyfile>", sub)
			}
			o.cred = a
			continue
		}
		if extract {
			if isFlag, _, _ := isConflictFlagToken(t); isFlag {
				p, perr := consumeConflictFlag(args, &i)
				if perr != nil {
					return nil, perr
				}
				merged, merr := mergeConflictPolicy(o.conflict, p, t)
				if merr != nil {
					return nil, merr
				}
				o.conflict, o.haveConflict = merged, true
				continue
			}
			key, inline, hasEq := splitFlagToken(t)
			switch strings.ToLower(key) {
			case "--entry":
				v, err := consumeFlagValue(args, &i, key, inline, hasEq)
				if err != nil {
					return nil, err
				}
				o.entries = append(o.entries, v)
				continue
			case "--entries-from":
				v, err := consumeFlagValue(args, &i, key, inline, hasEq)
				if err != nil {
					return nil, err
				}
				if o.entriesFrom != "" {
					return nil, usagef("--entries-from is given twice; put every entry into one list file")
				}
				o.entriesFrom = v
				continue
			}
			switch lt {
			case "to":
				if i+1 >= len(args) {
					return nil, usagef("to requires a destination folder")
				}
				o.to, o.haveTo = args[i+1], true
				i++
				continue
			case "--temp":
				o.temp = true
				continue
			case "-y", "y", "--force", "force":
				o.assumeYes = true
				continue
			case "--permanent", "--no-undo":
				o.permanent = true
				continue
			}
		}
		// Never quoted back: the word may be the password or an entry's name.
		return nil, usagef("fdsec %s: unknown word after the container; see filedo help fdsec", sub)
	}
	if extract {
		if o.haveTo == o.temp {
			return nil, usagef("fdsec extract needs exactly one destination: to <folder> or --temp")
		}
		if o.temp && (o.haveConflict || o.permanent) {
			return nil, usagef("--on-conflict and --permanent belong to to <folder>: a temporary folder starts empty")
		}
	}
	if extract && !o.temp && !o.permanent && envNoRecycle() {
		o.permanent = true
	}
	return o, nil
}

// fdsecOpened is a container opened for listing or extraction. rows are its
// entries in manifest order; a file container has the one, under its sealed
// true name.
type fdsecOpened struct {
	c     *fdsec.Container
	f     *os.File
	ix    *fdsec.TreeIndex // nil for a file container
	meta  fdsec.Metadata   // the file container's
	name  string
	size  int64 // the container's own length
	rows  []fdsec.TreeEntry
	total int64
}

func openFdsecEntries(path, verb string, cred credArg) (*fdsecOpened, error) {
	if err := fdsecScreenContainer(path, verb); err != nil {
		return nil, err
	}
	fi, err := os.Stat(path)
	if err != nil {
		return nil, err
	}
	key, err := resolveCredential(cred, false, fdsecOpenPrompt(path))
	if err != nil {
		return nil, err
	}
	defer clear(key)
	f, err := os.Open(path)
	if err != nil {
		return nil, err
	}
	s := &fdsecOpened{f: f, size: fi.Size()}
	s.c, err = fdsec.Open(f, key)
	if err == nil {
		if s.c.IsTree() {
			if s.ix, err = s.c.ReadTreeIndex(fdsecStreamStop()); err == nil {
				s.name, s.rows, s.total = s.ix.Meta.Name, s.ix.Entries, s.ix.Meta.TotalSize
			}
		} else if s.meta, err = s.c.FileMetadata(); err == nil {
			m := s.meta
			s.name, s.total = m.Name, m.Size
			s.rows = []fdsec.TreeEntry{{Path: m.Name, Kind: fdsec.KindFile, Size: m.Size,
				CreatedAt: m.CreatedAt, AccessedAt: m.AccessedAt, ModifiedAt: m.ModifiedAt}}
		}
	}
	if err != nil {
		f.Close()
		return nil, err
	}
	return s, nil
}

type fdsecEntryRow struct {
	Path     string `json:"path"`
	Dir      bool   `json:"dir"`
	Size     int64  `json:"size"`
	Created  string `json:"created,omitempty"`
	Modified string `json:"modified,omitempty"`
	Accessed string `json:"accessed,omitempty"`
}

func fdsecEntryTime(t time.Time) string {
	if t.IsZero() {
		return ""
	}
	return t.UTC().Format(time.RFC3339)
}

// fdsecList prints what a container holds. Nothing is written to disk.
func fdsecList(path string, args []string, hl *HistoryLogger) error {
	o, err := parseFdsecEntryArgs("list", args)
	if err != nil {
		return err
	}
	s, err := openFdsecEntries(path, "fdsec list", o.cred)
	if err != nil {
		return err
	}
	defer s.f.Close()
	rows := make([]fdsecEntryRow, 0, len(s.rows))
	files, folders := 0, 0
	for _, e := range s.rows {
		if e.IsDir() {
			folders++
		} else {
			files++
		}
		rows = append(rows, fdsecEntryRow{Path: e.Path, Dir: e.IsDir(), Size: e.Size,
			Created: fdsecEntryTime(e.CreatedAt), Modified: fdsecEntryTime(e.ModifiedAt), Accessed: fdsecEntryTime(e.AccessedAt)})
	}
	kind := "one file"
	if s.ix != nil {
		kind = fmt.Sprintf("folder %s", s.name)
	}
	fmt.Printf("Container %s holds %s: %d file(s), %d folder(s), %s\n", path, kind, files, folders, formatBytes(uint64(s.total)))
	fmt.Printf("  %12s  %-20s  %s\n", "size", "modified (UTC)", "path")
	for _, r := range rows {
		size := fmt.Sprintf("%d", r.Size)
		if r.Dir {
			size = "<folder>"
		}
		modified := r.Modified
		if modified == "" {
			modified = "-"
		}
		fmt.Printf("  %12s  %-20s  %s\n", size, modified, r.Path)
	}
	hl.SetResult("suite", s.c.Suite())
	runNumber("entryCount", len(rows))
	runNumber("files", files)
	runNumber("folders", folders)
	runNumber("totalBytes", s.total)
	runSetData(map[string]interface{}{
		"isTree":  s.ix != nil,
		"name":    s.name,
		"entries": rows,
	})
	return nil
}

// selectFdsecEntries marks the rows the names choose - a folder name takes
// everything below it - together with the folders above each of them, so that
// an entry lands under the same relative path it has in the container. No names
// means the whole container. A name that matches nothing is reported by its
// position, never by itself.
func selectFdsecEntries(rows []fdsec.TreeEntry, names []string) ([]bool, error) {
	take := make([]bool, len(rows))
	if len(names) == 0 {
		for i := range take {
			take[i] = true
		}
		return take, nil
	}
	at := make(map[string]int, len(rows))
	for i, e := range rows {
		at[e.Path] = i
	}
	var missing []string
	for n, raw := range names {
		name := strings.Trim(strings.ReplaceAll(raw, `\`, "/"), "/")
		i, ok := at[name]
		if !ok {
			missing = append(missing, fmt.Sprintf("%d", n+1))
			continue
		}
		take[i] = true
		if rows[i].IsDir() {
			for j := i + 1; j < len(rows); j++ {
				if strings.HasPrefix(rows[j].Path, name+"/") {
					take[j] = true
				}
			}
		}
		for p := name; strings.Contains(p, "/"); {
			p = p[:strings.LastIndexByte(p, '/')]
			take[at[p]] = true
		}
	}
	if len(missing) > 0 {
		return nil, exitClassf(11, "not in the container: selected entry number %s (in the order given); nothing was written. filedo fdsec list shows the paths", strings.Join(missing, ", "))
	}
	return take, nil
}

// fdsecPlanned is one entry with where it will land.
type fdsecPlanned struct {
	row     int
	dst     string
	exists  bool        // a folder that is already there is merged into
	replace os.FileInfo // the file this one takes the place of
}

// planFdsecExtract settles every destination before a byte is written, with
// the rules of unsecure: nothing is replaced without being asked for, and no
// message names a sealed path.
func planFdsecExtract(container, dest string, rows []fdsec.TreeEntry, take []bool, o *fdsecEntryOpts) (plan []fdsecPlanned, skipped int, err error) {
	placed := map[string]string{"": dest} // entry folder path -> destination
	// Suite 2 seals no date of the original: newer compares the container's.
	var sealedAt time.Time
	if st, serr := os.Stat(container); serr == nil {
		sealedAt = st.ModTime()
	}
	reserved := map[string]bool{}
	for i, e := range rows {
		if !take[i] {
			continue
		}
		parent, base := "", e.Path
		if k := strings.LastIndexByte(e.Path, '/'); k >= 0 {
			parent, base = e.Path[:k], e.Path[k+1:]
		}
		dir, ok := placed[parent]
		if !ok { // its folder was kept out of the way
			if !e.IsDir() {
				skipped++
			}
			continue
		}
		dst, err := fdsec.SafeJoin(dir, base)
		if err != nil {
			return nil, 0, err
		}
		p := fdsecPlanned{row: i, dst: dst}
		info, lerr := os.Lstat(dst)
		if lerr != nil && !errors.Is(lerr, os.ErrNotExist) {
			return nil, 0, fdsecScreenEventError(lerr)
		}
		taken := reserved[fdsecPathKey(dst)]
		switch {
		case lerr == nil && e.IsDir() && info.IsDir() && !isInspectReparseLink(dst, info):
			p.exists = true
		case lerr == nil || taken:
			if same, _ := sameFilePaths(container, dst); same {
				return nil, 0, usagef("an entry would land on the container itself; name another folder")
			}
			if e.ModifiedAt.IsZero() {
				e.ModifiedAt = sealedAt
			}
			write, rerr := resolveFdsecClash(&p, e, info, taken, reserved, o)
			if rerr != nil {
				return nil, 0, rerr
			}
			if !write {
				if !e.IsDir() {
					skipped++
				}
				continue
			}
		}
		reserved[fdsecPathKey(p.dst)] = true
		if e.IsDir() {
			placed[e.Path] = p.dst
		}
		plan = append(plan, p)
	}
	return plan, skipped, nil
}

// resolveFdsecClash decides one occupied destination. info is nil when the
// name is taken only by an earlier entry of this same run.
func resolveFdsecClash(p *fdsecPlanned, e fdsec.TreeEntry, info os.FileInfo, taken bool, reserved map[string]bool, o *fdsecEntryOpts) (bool, error) {
	parent := filepath.Dir(p.dst)
	rename := func() (bool, error) {
		chosen, err := conflictRenamePath(p.dst, e.IsDir(), reserved)
		if err != nil {
			return false, fdsecScreenEventError(err)
		}
		p.dst = chosen
		return true, nil
	}
	if taken { // two entries whose names this file system cannot tell apart
		return rename()
	}
	replace := func() (bool, error) {
		if e.IsDir() || !info.Mode().IsRegular() || isInspectReparseLink(p.dst, info) {
			return false, fdsecScreenEventError(exitClassf(10, "cannot replace a folder or a link, or put a folder over a file, in %s", parent))
		}
		if err := checkUndoProtectedPath(p.dst); err != nil {
			return false, fdsecScreenEventError(err)
		}
		p.replace = info
		return true, nil
	}
	switch o.conflict {
	case ConflictFail:
		return false, fdsecScreenEventError(conflictError("an entry's name in "+parent, ""))
	case ConflictKeep:
		return false, nil
	case ConflictRename:
		return rename()
	case ConflictNewer:
		if e.IsDir() || newerCompare(e.ModifiedAt, pathLatestModTime(p.dst, info)) != newerSrcNewer {
			return false, nil
		}
		return replace()
	case ConflictReplace:
		return replace()
	}
	if e.IsDir() {
		if !o.assumeYes {
			return false, usagef("a file in %s is where a folder has to go; pass -y to write a suffixed folder, or name another destination", parent)
		}
		return rename()
	}
	chosen, overwrite, err := fdsecResolveCollisionWith(p.dst, &o.fdsecOpts, true, fdsecAskCollision)
	if err != nil {
		return false, fdsecScreenEventError(err)
	}
	if overwrite {
		return replace()
	}
	p.dst = chosen
	return true, nil
}

type fdsecDamagedEntry struct {
	Path   string `json:"path"`
	Reason string `json:"reason"`
}

type fdsecExtracted struct {
	files, folders, replaced int
	bytes                    int64
	damaged                  []fdsecDamagedEntry
	damage                   error // the first damaged entry's class
}

// writeFdsecEntries writes the plan. A file takes its name only after its bytes
// matched the sealed digest; a damaged entry stream is reported by entry and
// leaves nothing behind, and the others are still written.
func writeFdsecEntries(s *fdsecOpened, plan []fdsecPlanned, dest string, sandboxed bool, o *fdsecEntryOpts) (*fdsecExtracted, error) {
	res := &fdsecExtracted{}
	var total, done, displaced int64
	for _, p := range plan {
		total += s.rows[p.row].Size
	}
	var journal *undoJournalWriter
	journalSeq := 0
	finish := func(state string) {
		if journal != nil {
			_ = journal.closeFinish(state, int64(res.replaced), res.bytes, displaced)
			journal = nil
		}
	}
	defer finish("partial")

	pending := ""
	removeCleanup := globalInterruptHandler.AddCleanup(func() {
		if globalInterruptHandler.IsForceExit() && pending != "" {
			os.Remove(pending)
		}
	})
	defer removeCleanup()

	var madeDirs []fdsecPlanned
	for _, p := range plan {
		e := s.rows[p.row]
		if runStopRequested() {
			return res, errFdsecStopped
		}
		if underReparsePoint(dest, filepath.Dir(p.dst)) {
			return res, fdsecScreenEventError(exitClassf(10, "a folder under %s is a link or a junction and is refused as a destination", dest))
		}
		if e.IsDir() {
			if p.exists {
				continue
			}
			if err := os.Mkdir(p.dst, 0o755); err != nil {
				return res, fdsecScreenEventError(err)
			}
			res.folders++
			madeDirs = append(madeDirs, p)
			continue
		}
		tmp, err := os.CreateTemp(filepath.Dir(p.dst), ".fdsec-extract-*")
		if err != nil {
			return res, fdsecScreenEventError(err)
		}
		pending = tmp.Name()
		drop := func() {
			tmp.Close()
			os.Remove(pending)
			pending = ""
		}
		var w io.Writer = tmp
		if s.ix != nil {
			err = s.c.UnpackEntry(s.ix, p.row, w, done, total, newFdsecTracker("fdsec extract", total), fdsecStreamStop())
		} else {
			_, err = s.c.Unpack(w, newFdsecTracker("fdsec extract", total), fdsecStreamStop())
		}
		done += e.Size
		if err != nil {
			drop()
			if fdsecStopped(err) {
				return res, errFdsecStopped
			}
			if errors.Is(err, fdsec.ErrDamaged) || errors.Is(err, fdsec.ErrCredentialOrTamper) {
				res.damaged = append(res.damaged, fdsecDamagedEntry{Path: e.Path, Reason: err.Error()})
				if res.damage == nil {
					res.damage = err
				}
				continue
			}
			return res, fdsecScreenEventError(err)
		}
		if err = callstat.Sync("flush.file", tmp); err == nil {
			err = tmp.Close()
		}
		if err != nil {
			drop()
			return res, fdsecScreenEventError(err)
		}
		times := fdsec.Metadata{CreatedAt: e.CreatedAt, AccessedAt: e.AccessedAt, ModifiedAt: e.ModifiedAt}
		fdsecRestoreTimes(pending, times)
		if sandboxed {
			// The reveal rules: marked as untrusted origin, then read-only.
			if merr := fdsecMarkUntrusted(pending); merr != nil {
				drop()
				return res, fmt.Errorf("could not mark an extracted copy as untrusted-origin, so it was removed: %w", fdsecScreenEventError(merr))
			}
			_ = os.Chmod(pending, 0o444)
		}

		if p.replace != nil {
			if err := fsx.KeepWhenReplaced(p.dst, pending); err != nil {
				drop()
				return res, fdsecScreenEventError(err)
			}
		}
		switch {
		case p.replace == nil:
			if err := renameNoReplace(pending, p.dst); err != nil {
				drop()
				return res, fdsecScreenEventError(fdsecRenameError(err))
			}
		case o.permanent:
			clearReadOnlyIfNeeded(p.dst)
			if err := renameReplace(pending, p.dst); err != nil {
				drop()
				return res, fdsecScreenEventError(fdsecRenameError(err))
			}
			res.replaced++
		default:
			if journal == nil {
				journal, err = openUndoJournal(undoRunHeader{
					Operation: "unsecure-replace",
					Summary:   fmt.Sprintf("fdsec extract -> %s", dest),
					Undoable:  true,
					Storage:   "recycle-bin",
				})
				if err != nil {
					drop()
					return res, fmt.Errorf("cannot open undo journal: %w", err)
				}
			}
			journalSeq++
			vol, _ := volumeRootForUndoPath(p.dst)
			_ = journal.recordEntry(undoJournalLine{
				Seq: journalSeq, Op: undoOpReplace, Phase: undoPhaseIntent, Src: s.f.Name(), Dst: p.dst,
				Size: p.replace.Size(), Mtime: formatUndoTime(p.replace.ModTime()), Mode: uint32(p.replace.Mode().Perm()),
				FileCount: 1, VolumeRoot: vol,
			})
			rec, rerr := recycleWithLockRetry(nil, p.dst)
			if rerr != nil {
				_ = journal.recordEntry(undoJournalLine{Seq: journalSeq, Op: undoOpReplace, Phase: undoPhaseAborted})
				drop()
				return res, fdsecScreenEventError(rerr)
			}
			_ = journal.recordEntry(undoJournalLine{
				Seq: journalSeq, Op: undoOpReplace, Phase: undoPhaseRecycled,
				VolumeRoot: rec.VolumeRoot, RecycleInfo: rec.InfoPath, RecycleData: rec.DataPath,
			})
			if err := renameNoReplace(pending, p.dst); err != nil {
				drop()
				return res, fdsecScreenEventError(fdsecRenameError(err))
			}
			written := e.ModifiedAt
			if st, serr := os.Stat(p.dst); serr == nil {
				written = st.ModTime()
			}
			_ = journal.recordEntry(undoJournalLine{
				Seq: journalSeq, Op: undoOpReplace, Phase: undoPhaseDone,
				NewSize: e.Size, NewMtime: formatUndoTime(written), NewSha256: hashFileHexIfSmall(p.dst, e.Size),
			})
			displaced += p.replace.Size()
			res.replaced++
		}
		pending = ""
		res.files++
		res.bytes += e.Size
	}
	// Folder times last, deepest first: writing a child moves its parent's.
	for i := len(madeDirs) - 1; i >= 0; i-- {
		e := s.rows[madeDirs[i].row]
		fdsecRestoreTimes(madeDirs[i].dst, fdsec.Metadata{CreatedAt: e.CreatedAt, AccessedAt: e.AccessedAt, ModifiedAt: e.ModifiedAt})
	}
	if journal != nil {
		id := journal.runID
		finish("completed")
		runNumber("runId", id)
		runUndo(true, "recycle-bin", id)
	}
	return res, nil
}

// fdsecExtractWait holds a temporary folder until its caller is done with it:
// the stop file of a program that started the run, or Enter on a console. A
// variable so the lifetime can be tested without either.
var fdsecExtractWait = func() {
	asked := globalInterruptHandler.Context().Done()
	if machineStopChannel {
		<-asked
		return
	}
	done := make(chan struct{})
	go func() {
		fmt.Printf("Press Enter to remove the temporary folder.\n")
		_, _ = readConsoleLine()
		close(done)
	}()
	select {
	case <-done:
	case <-asked:
	}
}

// fdsecExtract writes chosen entries into a folder, or into a temporary folder
// that lives as long as this run does.
func fdsecExtract(path string, args []string, hl *HistoryLogger) error {
	o, err := parseFdsecEntryArgs("extract", args)
	if err != nil {
		return err
	}
	if o.temp && !machineStopChannel && (jsonOutputMode || !term.IsTerminal(int(os.Stdin.Fd()))) {
		return wrapInteractiveRefusal(usagef("--temp holds the folder until you are done: run it on a console, or pass --stop-file <path> to say when it is removed"))
	}
	names := o.entries
	if o.entriesFrom != "" {
		listed, err := readArchiveEntriesFile(o.entriesFrom)
		if err != nil {
			return err
		}
		names = append(names, listed...)
	}
	s, err := openFdsecEntries(path, "fdsec extract", o.cred)
	if err != nil {
		return err
	}
	defer s.f.Close()
	take, err := selectFdsecEntries(s.rows, names)
	if err != nil {
		return err
	}
	// Every name is checked against what Windows can create before anything is
	// written (FDSEC-BEHAVIOUR section 18).
	use := fdsecUseTreeEntry
	if s.ix == nil {
		use = fdsecUseFile
	}
	var bytes int64
	for i, e := range s.rows {
		if !take[i] {
			continue
		}
		bytes += e.Size
		for _, comp := range strings.Split(e.Path, "/") {
			if err := fdsecDestinationNameCheck(comp, use); err != nil {
				return err
			}
		}
	}

	var dest string
	if o.temp {
		root, err := fdsecRevealRoot()
		if err != nil {
			return err
		}
		if err := os.MkdirAll(root, 0o700); err != nil {
			return err
		}
		if free, ferr := fdsecFreeSpaceFor(root); ferr == nil && free < bytes {
			return withReason(fmt.Errorf("not enough free space for the temporary folder: %s free at %s, the chosen entries are %s",
				formatBytes(uint64(free)), root, formatBytes(uint64(bytes))), reasonContainerInsufficientSpace,
				map[string]interface{}{"freeBytes": free, "neededBytes": bytes})
		}
		// The lock first, then the directory, as for a reveal.
		dest = filepath.Join(root, fdsecExtractDirPrefix+fdsecRandomName())
		lockPath := dest + fdsecRevealLockSuffix
		if lock, lerr := fdsecHoldLock(lockPath); lerr == nil {
			defer func() {
				lock.Close()
				os.Remove(lockPath)
			}()
		}
		if err := fdsecSandboxCreate(dest); err != nil {
			return fmt.Errorf("cannot create the temporary folder %s: %w", dest, err)
		}
		defer fdsecCloseExtractSandbox(dest)
		removeCleanup := globalInterruptHandler.AddCleanup(func() {
			if globalInterruptHandler.IsForceExit() {
				fdsecTryRemoveSandbox(dest)
			}
		})
		defer removeCleanup()
	} else {
		if dest, err = fsx.Abs(o.to); err != nil {
			return err
		}
		if st, serr := os.Stat(dest); serr != nil {
			if _, perr := os.Stat(filepath.Dir(dest)); perr != nil {
				return fmt.Errorf("destination parent %s does not exist; refusing to invent a folder (create it first if you want it)", filepath.Dir(dest))
			}
		} else if !st.IsDir() {
			return usagef("%s is a file; to takes a folder", dest)
		}
	}

	plan, skipped, err := planFdsecExtract(path, dest, s.rows, take, o)
	if err != nil {
		return err
	}
	if !o.permanent {
		need := map[string]int64{}
		for _, p := range plan {
			if p.replace != nil {
				vol, _ := volumeRootForUndoPath(p.dst)
				need[vol] += p.replace.Size()
			}
		}
		if len(need) > 0 {
			ok, reason, perr := checkRecyclePreflight(need)
			if perr != nil {
				return perr
			}
			if !ok {
				return undoPreflightRefusal(reason, "pass --permanent to replace without Recycle Bin protection")
			}
		}
	}
	if !o.temp {
		if err := os.Mkdir(dest, 0o755); err != nil && !errors.Is(err, os.ErrExist) {
			return err
		}
	}

	res, err := writeFdsecEntries(s, plan, dest, o.temp, o)
	progress := fdsecEndProgress()
	runNumber("files", res.files)
	runNumber("folders", res.folders)
	runNumber("writtenBytes", res.bytes)
	runNumber("skippedFiles", skipped)
	runNumber("replacedFiles", res.replaced)
	runNumber("damagedEntries", len(res.damaged))
	if len(res.damaged) > 0 {
		runData("damaged", res.damaged)
		for _, d := range res.damaged {
			fmt.Printf("%sNot written, damaged in the container: %s\n", progress, d.Path)
			progress = ""
		}
	}
	if err != nil {
		if fdsecStopped(err) {
			fmt.Printf("%sStopped: %d file(s) had been written in full; nothing partly written was left.\n", progress, res.files)
		}
		return err
	}
	fmt.Printf("%sExtracted %d file(s), %d folder(s) created, %s", progress, res.files, res.folders, formatBytes(uint64(res.bytes)))
	if skipped > 0 {
		fmt.Printf(", %d kept as they were", skipped)
	}
	fmt.Printf(" -> %s\n", dest)
	hl.SetResult("files", res.files)
	var damaged error
	if res.damage != nil {
		damaged = fmt.Errorf("%d entry(ies) could not be read from the container and were not written: %w", len(res.damaged), res.damage)
	}
	if !o.temp {
		runArtifact("extracted", dest)
		runData("destination", dest)
		return damaged
	}
	runArtifact("sandbox", dest)
	runData("sandboxPath", dest)
	if res.files == 0 && res.folders == 0 {
		return damaged
	}
	EmitNoteEvent(fdsecExtractReadyNote + dest)
	fmt.Printf("%s%s\n", fdsecExtractReadyNote, dest)
	fdsecExtractWait()
	if damaged == nil && runStopRequested() {
		// The caller said it is done: a clean close, not a stopped job. A run
		// that also lost a damaged entry does not end as a success.
		currentRun.mu.Lock()
		currentRun.revealClosed = true
		currentRun.mu.Unlock()
	}
	return damaged
}

// fdsecCloseExtractSandbox removes the temporary folder and returns only once
// it is gone: a program holding a file without delete sharing is waited out,
// and a run ended meanwhile leaves the rest to the next start's sweep.
func fdsecCloseExtractSandbox(dir string) {
	if fdsecTryRemoveSandbox(dir) {
		fmt.Printf("Temporary folder removed.\n")
		return
	}
	fmt.Printf("A file in the temporary folder is still open in another program. Close it there and the folder is removed; if this run is ended first, the next FileDO start removes it.\n")
	for !fdsecTryRemoveSandbox(dir) {
		time.Sleep(fdsecRevealPoll)
	}
	fmt.Printf("Temporary folder removed.\n")
}
