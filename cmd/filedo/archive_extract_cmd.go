//go:build windows

package main

import (
	"archive/zip"
	"bytes"
	"crypto/sha256"
	"encoding/base64"
	"encoding/hex"
	"errors"
	"fmt"
	"hash/crc32"
	"io"
	"io/fs"
	"os"
	"path/filepath"
	"sort"
	"strings"
	"time"
	"unicode"
	"unicode/utf8"

	"filedo/backupzip"
	"filedo/fsx"
)

// Extracting a selection or a whole zip in one run, and testing an archive
// (FILEDO-0441):
//
//	filedo archive extract <zip> to <dir> [--entry <path>].. [--entries-from <list>] [--replace] [--reject-links] [--max-ratio <N>]
//	filedo archive test <zip>
//
// One run has one progress stream, one history record and one undo journal.
// Every file is written under a partial name, its size and CRC-32 are checked,
// and only then it takes its name, so a stop leaves whole files only. A name
// already taken is skipped; --replace sends the old file to the Recycle Bin.
// With --no-undo the run keeps no journal, and --replace overwrites in place.

const archiveEntriesFileMaxBytes = 64 << 20

// archiveSafeRel turns a stored entry name into a relative OS path below the
// target folder, or says why it must never be written.
func archiveSafeRel(name string) (rel string, why string) {
	n := strings.ReplaceAll(name, `\`, "/")
	if strings.HasPrefix(n, "/") {
		return "", "an absolute path"
	}
	if len(n) >= 2 && n[1] == ':' {
		return "", "a path with a drive letter"
	}
	parts := strings.Split(strings.TrimSuffix(n, "/"), "/")
	for _, p := range parts {
		if err := backupzip.CheckEntryName(p); err != nil {
			return "", err.Error()
		}
	}
	return filepath.Join(parts...), ""
}

func readArchiveEntriesFile(path string) ([]string, error) {
	info, err := os.Stat(path)
	if err != nil {
		if os.IsNotExist(err) {
			return nil, exitClassf(11, "the list file %s was not found", path)
		}
		return nil, preRunError(fmt.Errorf("cannot read the list file %s: %w", path, err))
	}
	if info.IsDir() || info.Size() > archiveEntriesFileMaxBytes {
		return nil, exitClassf(10, "--entries-from takes a list file of at most %s: %s", formatBytesInt64(archiveEntriesFileMaxBytes), path)
	}
	data, err := os.ReadFile(path)
	if err != nil {
		return nil, preRunError(fmt.Errorf("cannot read the list file %s: %w", path, err))
	}
	data = bytes.TrimPrefix(data, []byte{0xEF, 0xBB, 0xBF})
	if !utf8.Valid(data) || bytes.IndexByte(data, 0) >= 0 {
		return nil, exitClassf(10, "the list file %s is not UTF-8 text; save it as UTF-8, one entry path per line", path)
	}
	var out []string
	for _, line := range strings.Split(string(data), "\n") {
		if line = strings.TrimSpace(line); line != "" {
			out = append(out, line)
		}
	}
	if len(out) == 0 {
		return nil, exitClassf(10, "the list file %s holds no entries (one entry path per line)", path)
	}
	return out, nil
}

// selectArchiveEntries picks the named entries, a folder name taking everything
// below it, in the archive's own order. No names means the whole archive.
func selectArchiveEntries(entries []archiveEntry, names []string, ignoreCase bool) (picked []archiveEntry, missing []string) {
	if len(names) == 0 {
		return entries, nil
	}
	norm := func(s string) string {
		return strings.TrimPrefix(strings.ReplaceAll(s, `\`, "/"), "/")
	}
	byName := map[string][]int{}
	below := map[string][]int{}
	for i, e := range entries {
		n := norm(e.Name())
		byName[n] = append(byName[n], i)
		for j := 0; j < len(n); j++ {
			if n[j] == '/' {
				below[n[:j+1]] = append(below[n[:j+1]], i)
			}
		}
	}
	// The folded maps answer only a name that has no exact match.
	fold := func(m map[string][]int) map[string][]int {
		out := map[string][]int{}
		if ignoreCase {
			for k, v := range m {
				u := strings.Map(unicode.ToUpper, k)
				out[u] = append(out[u], v...)
			}
		}
		return out
	}
	foldName, foldBelow := fold(byName), fold(below)
	take := make([]bool, len(entries))
	for _, raw := range names {
		n := norm(raw)
		folder := strings.TrimSuffix(n, "/") + "/"
		hits := byName[n]
		if len(hits) == 0 || strings.HasSuffix(n, "/") {
			hits = below[folder]
		}
		if len(hits) == 0 && ignoreCase {
			if !strings.HasSuffix(n, "/") {
				hits = foldName[strings.Map(unicode.ToUpper, n)]
			}
			if len(hits) == 0 {
				hits = foldBelow[strings.Map(unicode.ToUpper, folder)]
			}
		}
		if len(hits) == 0 {
			missing = append(missing, raw)
		}
		for _, i := range hits {
			take[i] = true
		}
	}
	for i, e := range entries {
		if take[i] {
			picked = append(picked, e)
		}
	}
	return picked, missing
}

type archiveExtractItem struct {
	entry archiveEntry
	dst   string
	old   fs.FileInfo // the file a --replace run sends to the Recycle Bin
	dir   bool
}

type archiveExtractRun struct {
	zipPath, dest string
	ar            archiveReadCloser  // optional; enables archiveStreamReader in write()
	journal       *undoJournalWriter // nil on a --no-undo run
	seq           int
	stop          func() bool
	progress      *jobProgress
	made          map[string]bool     // folders this run created
	ratioBudget   *archiveRatioBudget // non-nil when --max-ratio is active

	files, folders, replaced, skipped, refused, broken int
	writtenBytes, displaced, doneItems, doneBytes      int64
}

// underReparsePoint reports whether an existing part of dst below dest is a
// junction or a link, which would carry the write out of the target folder.
func underReparsePoint(dest, dst string) bool {
	for p := dst; len(p) > len(dest); p = filepath.Dir(p) {
		if info, err := os.Lstat(p); err == nil && isInspectReparseLink(p, info) {
			return true
		}
	}
	return false
}

func runArchiveExtractMany(o *archiveEntryOpts, hl *HistoryLogger) error {
	if !o.noUndo && envNoRecycle() {
		o.noUndo = true
	}
	names := o.entries
	if o.entriesFrom != "" {
		listed, err := readArchiveEntriesFile(o.entriesFrom)
		if err != nil {
			return err
		}
		names = append(append([]string{}, names...), listed...)
	}
	zipPath, err := normalizeInspectTarget(o.zipPath)
	if err != nil {
		return err
	}
	ar, err := openArchiveForExtract(zipPath)
	if err != nil {
		return err
	}
	defer ar.Close()
	picked, missing := selectArchiveEntries(ar.Entries(), names, o.ignoreCase)
	if len(missing) > 0 {
		for _, m := range missing {
			runItem("missing", m, "not in the archive")
		}
		return &jsonRefusalError{code: 11, reason: reasonEntryMissing,
			err: fmt.Errorf("archive extract: %d entr(ies) are not in %s, the first is %q; nothing was written", len(missing), o.zipPath, missing[0])}
	}
	budget, err := checkArchiveSafety(o, ar, zipPath, picked)
	if err != nil {
		return err
	}
	dest, err := fsx.Abs(o.to)
	if err != nil {
		return preRunError(err)
	}
	if st, serr := os.Stat(dest); serr == nil && !st.IsDir() {
		return exitClassf(10, "archive extract: %s is a file, not a target folder", dest)
	}
	if file := fileInPlaceOfFolder(dest); file != "" {
		return linkRefusal(10, reasonConflict, "archive extract: %s is a file, so the target folder %s cannot be made; nothing was written", file, dest)
	}
	if err := checkCreationProtectedPath(dest); err != nil {
		return err
	}
	zipInfo, err := os.Stat(zipPath)
	if err != nil {
		return preRunError(err)
	}

	r := &archiveExtractRun{zipPath: zipPath, dest: dest, ar: ar, stop: guardBudgetStop(), made: map[string]bool{}, ratioBudget: budget}
	var items []archiveExtractItem
	var totalBytes int64
	seen := map[string]bool{}
	byVol := map[string]int64{}
	inTheWay := newFolderClashCache()
	refuse := func(name, why string) {
		r.refused++
		runItem("refused", name, why)
		fmt.Printf("Refused: %s is %s\n", name, why)
	}
	skip := func(name, why string) {
		r.skipped++
		runItem("skipped", name, why)
		fmt.Printf("Skipped: %s - %s\n", name, why)
	}
	for _, e := range picked {
		name := e.Name()
		rel, why := archiveSafeRel(name)
		if why != "" {
			refuse(name, why)
			continue
		}
		it := archiveExtractItem{entry: e, dst: filepath.Join(dest, rel)}
		if underReparsePoint(dest, it.dst) {
			refuse(name, "a path through a junction or a link in the target folder")
			continue
		}
		it.dst = fsx.Exact(it.dst)
		it.dir = e.IsDir() || strings.HasSuffix(strings.ReplaceAll(name, `\`, "/"), "/")
		folder := it.dst
		if !it.dir {
			folder = filepath.Dir(it.dst)
		}
		if inTheWay.file(folder) != "" {
			skip(name, errArchiveFileInTheWay.Error())
			continue
		}
		if !it.dir {
			key := strings.Map(unicode.ToUpper, rel)
			// The partial name of one entry must not be the final name of another.
			if seen[key] || seen[key+strings.ToUpper(fsx.PartialSuffix)] {
				refuse(name, "a second entry with a name Windows treats as the same")
				continue
			}
			seen[key] = true
			if st, serr := os.Lstat(it.dst); serr == nil {
				switch {
				case st.IsDir():
					skip(name, "a folder has that name at the target")
					continue
				case os.SameFile(st, zipInfo):
					skip(name, "the target is the archive itself")
					continue
				case !o.replace:
					skip(name, "already exists at the target")
					continue
				}
				it.old = st
				if !o.noUndo {
					vol, verr := volumeRootForUndoPath(it.dst)
					if verr != nil {
						return preRunError(verr)
					}
					byVol[vol] += st.Size()
				}
			}
			totalBytes = min(totalBytes+archiveEntrySize(e), 1<<61)
		}
		items = append(items, it)
	}
	fileItems := int64(0)
	for _, it := range items {
		if !it.dir {
			fileItems++
		}
	}

	runData("archive", zipPath)
	runData("out", dest)
	runNumber("entryCount", len(picked))
	if gerr := refuseGuardrailPreflight("archive extract", fileItems, totalBytes, activeGuardrails()); gerr != nil {
		return gerr
	}
	if isDryRun() {
		runNumber("plannedFiles", fileItems)
		runNumber("bytes", totalBytes)
		runNumber("skippedFiles", r.skipped)
		runNumber("refusedEntries", r.refused)
		fmt.Printf("Dry run: would extract %d file(s), %s, from %s to %s; nothing was written\n", fileItems, formatBytesInt64(totalBytes), zipPath, dest)
		return nil
	}
	storage := "in-place"
	if o.noUndo {
		storage = "none"
	} else if len(byVol) > 0 {
		ok, reason, perr := checkRecyclePreflight(byVol)
		if perr != nil {
			return perr
		}
		if !ok {
			return undoPreflightRefusal(reason, "run without --replace to keep the files that are there")
		}
		storage = "recycle-bin"
	}
	if len(items) > 0 && !o.noUndo {
		r.journal, err = openUndoJournal(undoRunHeader{
			Operation:    "archive extract",
			Summary:      fmt.Sprintf("archive extract %s -> %s", zipPath, dest),
			Undoable:     true,
			Storage:      storage,
			PlannedFiles: fileItems,
			PlannedBytes: totalBytes,
		})
		if err != nil {
			return preRunError(fmt.Errorf("archive extract: cannot open the undo journal: %w", err))
		}
	}
	r.progress = startJobProgress("Extracting", fileItems, totalBytes)
	runErr := r.write(items)
	r.progress.Finish(r.doneItems, r.doneBytes)

	status := "completed"
	switch {
	case errors.Is(runErr, errRunStopped):
		status = "stopped"
	case runErr != nil || r.broken > 0 || r.refused > 0:
		status = "partial"
	}
	if r.journal != nil {
		_ = r.journal.closeFinish(status, int64(r.files), r.writtenBytes, r.displaced)
		if r.seq > 0 {
			runData("runId", r.journal.runID)
			runNumber("runId", r.journal.runID)
			runUndo(true, storage, r.journal.runID)
			fmt.Printf("Undo with: filedo undo %d\n", r.journal.runID)
		}
	}
	if o.noUndo {
		runData("storage", storage)
		runUndo(false, storage, 0)
	}
	runNumber("writtenFiles", r.files)
	runNumber("createdFolders", r.folders)
	runNumber("replacedFiles", r.replaced)
	runNumber("skippedFiles", r.skipped)
	runNumber("refusedEntries", r.refused)
	runNumber("brokenEntries", r.broken)
	runNumber("bytes", r.writtenBytes)
	hl.SetResult("archive", dest)
	fmt.Printf("Extracted %d of %d file(s), %s, from %s to %s (replaced %d, skipped %d, refused %d, broken %d)\n",
		r.files, fileItems, formatBytesInt64(r.writtenBytes), zipPath, dest, r.replaced, r.skipped, r.refused, r.broken)

	switch {
	case errors.Is(runErr, errRunStopped):
		if guardTimeBudgetExpired() && !runStopRequested() {
			return guardBudgetErr(fmt.Sprintf("%d file(s) were written", r.files))
		}
		return backupStopped(fmt.Sprintf("%d of %d file(s) were written, each one whole", r.files, fileItems))
	case isRatioExceededErr(runErr):
		if r.ratioBudget != nil && r.ratioBudget.refusedEntry != "" {
			runItemWithReasonCode("refused", r.ratioBudget.refusedEntry, fmt.Sprintf("expanding more than %d times (--max-ratio)", o.maxRatio), reasonRatioExceeded)
			fmt.Printf("Refused: %s is expanding more than %d times (--max-ratio)\n", r.ratioBudget.refusedEntry, o.maxRatio)
		}
		runNumber("refusedEntries", r.refused+1)
		return runErr
	case runErr != nil:
		return fmt.Errorf("archive extract: %w (%d file(s) were written)", runErr, r.files)
	case r.broken > 0:
		return defectf("archive extract: %d broken entr(ies) in %s were not written", r.broken, zipPath)
	case r.refused > 0:
		return exitClassf(12, "archive extract: %d entr(ies) were refused by name and not written; %d file(s) were written", r.refused, r.files)
	}
	return nil
}

func (r *archiveExtractRun) write(items []archiveExtractItem) error {
	var dirs []archiveExtractItem
	if sr, ok := r.ar.(archiveStreamReader); ok && len(items) > 0 {
		st, err := sr.OpenStream()
		if err != nil {
			return err
		}
		defer st.Close()
		wanted := make(map[archiveEntry]archiveExtractItem, len(items))
		for _, it := range items {
			wanted[it.entry] = it
		}
		sc, hasSolid := r.ar.(interface{ IsSolid() bool })
		isSolid := hasSolid && sc.IsSolid()
		drainRun := &archiveExtractRun{stop: r.stop, ratioBudget: r.ratioBudget}
		remaining := len(wanted)
		for remaining > 0 {
			if r.stop() {
				return errRunStopped
			}
			e, rd, nerr := st.Next()
			if errors.Is(nerr, io.EOF) {
				break
			}
			if nerr != nil {
				return nerr
			}
			it, pick := wanted[e]
			if !pick {
				if isSolid && rd != nil && !e.IsDir() && !e.Encrypted() {
					if _, derr := io.Copy(io.Discard, archiveReader{rd, drainRun, e.Name()}); derr != nil {
						return derr
					}
				}
				continue
			}
			remaining--
			if it.dir {
				if err := r.mkdirs(it.dst); errors.Is(err, errArchiveFileInTheWay) {
					r.skipped++
					runItem("skipped", it.entry.Name(), errArchiveFileInTheWay.Error())
				} else if err != nil {
					return err
				} else {
					dirs = append(dirs, it)
				}
				continue
			}
			if err := r.writeFileFrom(it, rd); err != nil {
				return err
			}
			r.doneItems++
			r.progress.Step(r.doneItems, r.doneBytes)
		}
	} else {
		for _, it := range items {
			if r.stop() {
				return errRunStopped
			}
			if it.dir {
				if err := r.mkdirs(it.dst); errors.Is(err, errArchiveFileInTheWay) {
					r.skipped++
					runItem("skipped", it.entry.Name(), errArchiveFileInTheWay.Error())
				} else if err != nil {
					return err
				} else {
					dirs = append(dirs, it)
				}
				continue
			}
			if err := r.writeFile(it); err != nil {
				return err
			}
			r.doneItems++
			r.progress.Step(r.doneItems, r.doneBytes)
		}
	}
	// A folder's date is set last, deepest first: writing into it changes it.
	sort.SliceStable(dirs, func(i, j int) bool { return len(dirs[i].dst) > len(dirs[j].dst) })
	for _, d := range dirs {
		if !r.made[strings.ToLower(d.dst)] {
			continue
		}
		if mod := d.entry.Modified(); !mod.IsZero() {
			_ = fsx.SetFileTimes(d.dst, mod, mod)
		}
		if err := fsx.AddAttrs(d.dst, d.entry.WindowsAttrs()); err != nil {
			return err
		}
	}
	return nil
}

// record writes one journal line before or after the change it describes.
func (r *archiveExtractRun) record(line undoJournalLine) error {
	if r.journal == nil {
		return nil
	}
	if err := r.journal.recordEntry(line); err != nil {
		return fmt.Errorf("cannot write the undo journal: %w", err)
	}
	return nil
}

func (r *archiveExtractRun) mkdirs(dir string) error {
	var missing []string
	for p := dir; ; p = filepath.Dir(p) {
		st, err := os.Lstat(p)
		if err == nil {
			if !st.IsDir() && !isInspectReparseLink(p, st) {
				return &fs.PathError{Op: "mkdir", Path: p, Err: errArchiveFileInTheWay}
			}
			break
		}
		if !errors.Is(err, os.ErrNotExist) || filepath.Dir(p) == p {
			return err
		}
		missing = append(missing, p)
	}
	for i := len(missing) - 1; i >= 0; i-- {
		r.seq++
		line := undoJournalLine{Seq: r.seq, Op: undoOpCreateDir, Phase: undoPhaseIntent, Dst: missing[i], IsDir: true}
		if err := r.record(line); err != nil {
			return err
		}
		if err := os.Mkdir(missing[i], 0o755); err != nil {
			return err
		}
		line.Phase = undoPhaseDone
		if err := r.record(line); err != nil {
			return err
		}
		r.made[strings.ToLower(missing[i])] = true
		r.folders++
	}
	return nil
}

var errArchiveFileInTheWay = errors.New("a file stands where a folder is needed")

// archiveReader stops a copy mid-file, enforces the streaming --max-ratio
// unpacked-byte ceiling when active, and counts the bytes for progress.
type archiveReader struct {
	r         io.Reader
	run       *archiveExtractRun
	entryName string
}

func (a archiveReader) Read(p []byte) (int, error) {
	if a.run != nil && a.run.stop != nil && a.run.stop() {
		return 0, errRunStopped
	}
	n, err := a.r.Read(p)
	if n > 0 && a.run != nil && a.run.ratioBudget != nil {
		if rerr := a.run.ratioBudget.consume(a.entryName, n); rerr != nil {
			return 0, rerr
		}
	}
	if a.run != nil {
		a.run.doneBytes += int64(n)
		if a.run.progress != nil {
			a.run.progress.Step(a.run.doneItems, a.run.doneBytes)
		}
	}
	return n, err
}

// writeFile writes one entry. A broken entry is recorded and the run goes on;
// an error it returns ends the run.
func (r *archiveExtractRun) writeFile(it archiveExtractItem) error {
	return r.writeFileFrom(it, nil)
}

func (r *archiveExtractRun) writeFileFrom(it archiveExtractItem, streamReader io.Reader) error {
	name := it.entry.Name()
	if it.entry.Encrypted() {
		return &jsonRefusalError{
			code:   2,
			reason: reasonUnsupported,
			err:    fmt.Errorf("%w: the entry is encrypted", errArchiveUnsupported),
		}
	}
	if err := r.mkdirs(filepath.Dir(it.dst)); err != nil {
		if errors.Is(err, errArchiveFileInTheWay) {
			r.skipped++
			runItem("skipped", name, errArchiveFileInTheWay.Error())
			return nil
		}
		return err
	}
	pf, err := fsx.CreatePartial(it.dst) // a leftover of a killed run is ours
	if err != nil {
		return err
	}
	defer pf.Abort() // a no-op once committed
	sum := sha256.New()
	if streamReader != nil {
		_, err = copyArchiveEntry(io.MultiWriter(pf, sum), archiveReader{streamReader, r, name}, it.entry)
	} else {
		var rc io.ReadCloser
		rc, err = it.entry.Open()
		if err == nil {
			_, err = copyArchiveEntry(io.MultiWriter(pf, sum), archiveReader{rc, r, name}, it.entry)
			rc.Close()
		}
	}
	if err != nil {
		if errors.Is(err, errRunStopped) || isRatioExceededErr(err) || !archiveEntryBroken(err) {
			return err
		}
		r.broken++
		runDefect("corrupt-entry", fmt.Sprintf("%s: the entry %s is broken: %v", r.zipPath, name, err), map[string]interface{}{"entry": name})
		return nil
	}
	if err := pf.SyncAndClose(it.entry.Modified()); err != nil {
		return err
	}

	r.seq++
	line := undoJournalLine{Seq: r.seq, Op: undoOpCreate, Phase: undoPhaseIntent, Src: r.zipPath, Dst: it.dst}
	if it.old != nil && r.journal != nil {
		vol, err := volumeRootForUndoPath(it.dst)
		if err != nil {
			return err
		}
		line.Op, line.VolumeRoot, line.FileCount = undoOpReplace, vol, 1
		line.Size, line.Mtime, line.Mode = it.old.Size(), formatUndoTime(it.old.ModTime()), uint32(it.old.Mode())
	}
	if err := r.record(line); err != nil {
		return err
	}
	overwrite := it.old != nil && r.journal == nil
	if it.old != nil && !overwrite {
		rec, err := recycleWithLockRetry(nil, it.dst)
		if err != nil {
			line.Phase = undoPhaseAborted
			_ = r.record(line)
			return err
		}
		line.Phase, line.RecycleInfo, line.RecycleData = undoPhaseRecycled, rec.InfoPath, rec.DataPath
		if err := r.record(line); err != nil {
			return err
		}
		r.displaced += it.old.Size()
	}
	// Windows refuses a rename over a read-only file, which the Recycle Bin path replaces.
	readOnly := overwrite && it.old.Mode().Perm()&0o200 == 0
	if readOnly {
		if err := os.Chmod(it.dst, 0o666); err != nil {
			return err
		}
	}
	if err := pf.CommitWithRetry(time.Time{}, overwrite, nil, nil); err != nil {
		if readOnly {
			_ = os.Chmod(it.dst, 0o444) // the old file stayed: give it its attribute back
		}
		if errors.Is(err, fsx.ErrDestinationExists) {
			// Somebody else made the name meanwhile: theirs stays.
			if it.old == nil {
				line.Phase = undoPhaseAborted
				_ = r.record(line)
			}
			r.skipped++
			runItem("skipped", name, "already exists at the target")
			return nil
		}
		return err
	}
	if err := fsx.AddAttrs(it.dst, it.entry.WindowsAttrs()); err != nil {
		return err
	}
	st, err := os.Lstat(it.dst)
	if err != nil {
		return err
	}
	line.Phase, line.NewSize, line.NewMtime = undoPhaseDone, st.Size(), formatUndoTime(st.ModTime())
	line.NewSha256 = hex.EncodeToString(sum.Sum(nil))
	if err := r.record(line); err != nil {
		return err
	}
	r.files++
	r.writtenBytes += st.Size()
	if it.old != nil {
		r.replaced++
	}
	return nil
}

var errArchiveContent = errors.New("the content does not match the archive's record")

// zipEntrySize is kept as a zip-typed wrapper for archive_session.go.
func zipEntrySize(f *zip.File) int64 { return archiveEntrySize(&zipArchiveEntry{f: f}) }

// copyArchiveEntry copies one entry and holds it to its recorded size and CRC-32
// when those fields are present. The check is made here: the zip reader skips
// it for a stored CRC of zero.
func copyArchiveEntry(w io.Writer, rc io.Reader, e archiveEntry) (int64, error) {
	src := rc
	if e.HasUncompressedSize() {
		// Never more than the size the archive names, which --max-bytes counted.
		src = io.LimitReader(rc, archiveEntrySize(e)+1)
	}
	hasCRC := e.HasCRC32()
	var n int64
	var err error
	var gotCRC uint32
	if hasCRC {
		crc := crc32.NewIEEE()
		n, err = io.Copy(io.MultiWriter(w, crc), src)
		gotCRC = crc.Sum32()
	} else {
		n, err = io.Copy(w, src)
	}
	if err != nil {
		return n, err
	}
	sizeBad := e.HasUncompressedSize() && uint64(n) != e.UncompressedSize()
	crcBad := hasCRC && gotCRC != e.CRC32()
	if sizeBad || crcBad {
		switch {
		case e.HasUncompressedSize() && hasCRC:
			return n, fmt.Errorf("%w: %d B, CRC %08x; recorded %d B, CRC %08x", errArchiveContent, n, gotCRC, e.UncompressedSize(), e.CRC32())
		case sizeBad:
			return n, fmt.Errorf("%w: %d B; recorded %d B", errArchiveContent, n, e.UncompressedSize())
		default:
			return n, fmt.Errorf("%w: CRC %08x; recorded CRC %08x", errArchiveContent, gotCRC, e.CRC32())
		}
	}
	return n, nil
}

// copyZipEntry is kept as a zip-typed wrapper for archive_session_test.go.
func copyZipEntry(w io.Writer, rc io.Reader, f *zip.File) (int64, error) {
	return copyArchiveEntry(w, rc, &zipArchiveEntry{f: f})
}

// archiveEntryBroken tells damage in the archive from a failure of the machine
// (a disk that cannot be read or written) or a form this program cannot read.
func archiveEntryBroken(err error) bool {
	var pathErr *fs.PathError
	return !errors.As(err, &pathErr) && !isArchiveUnsupported(err)
}

func runArchiveTest(o *archiveEntryOpts, hl *HistoryLogger) error {
	ar, err := openArchiveRead(o.zipPath)
	if err != nil {
		return err
	}
	defer ar.Close()
	entries := ar.Entries()
	var total, done int64
	for _, e := range entries {
		total = min(total+archiveEntrySize(e), 1<<61)
	}
	runData("archive", o.zipPath)
	progress := startJobProgress("Testing", int64(len(entries)), total)
	stop := guardBudgetStop()
	var broken, unread, tested int
	var firstUnread error
	reading := &archiveExtractRun{stop: stop, progress: progress}
	if sr, ok := ar.(archiveStreamReader); ok {
		st, serr := sr.OpenStream()
		if serr != nil {
			return serr
		}
		defer st.Close()
		for i := 0; ; i++ {
			reading.doneItems, reading.doneBytes = int64(i), done
			if stop() {
				if guardTimeBudgetExpired() && !runStopRequested() {
					return guardBudgetErr(fmt.Sprintf("%d entr(ies) were tested", tested))
				}
				return backupStopped(fmt.Sprintf("%d of %d entr(ies) were tested", i, len(entries)))
			}
			e, rd, nerr := st.Next()
			if errors.Is(nerr, io.EOF) {
				break
			}
			if nerr != nil {
				if archiveEntryBroken(nerr) {
					broken++
					runItem("broken", o.zipPath, nerr.Error())
					runDefect("corrupt-entry", fmt.Sprintf("%s: %v", o.zipPath, nerr), nil)
					fmt.Printf("Broken: %s - %v\n", o.zipPath, nerr)
				} else {
					unread++
					if firstUnread == nil {
						firstUnread = nerr
					}
					runItem("unreadable", o.zipPath, nerr.Error())
				}
				break
			}
			name := e.Name()
			var err error
			if e.Encrypted() {
				err = fmt.Errorf("%w: the entry is encrypted", errArchiveUnsupported)
			} else if rd != nil {
				_, err = copyArchiveEntry(io.Discard, archiveReader{rd, reading, name}, e)
			} else {
				var rc io.ReadCloser
				if rc, err = e.Open(); err == nil {
					_, err = copyArchiveEntry(io.Discard, archiveReader{rc, reading, name}, e)
					rc.Close()
				}
			}
			switch {
			case errors.Is(err, errRunStopped):
				return backupStopped(fmt.Sprintf("%d of %d entr(ies) were tested", i, len(entries)))
			case err == nil:
				tested++
			case archiveEntryBroken(err):
				broken++
				runItem("broken", name, err.Error())
				runDefect("corrupt-entry", fmt.Sprintf("%s: the entry %s is broken: %v", o.zipPath, name, err), map[string]interface{}{"entry": name})
				fmt.Printf("Broken: %s - %v\n", name, err)
			default:
				unread++
				if firstUnread == nil {
					firstUnread = fmt.Errorf("%s: %w", name, err)
				}
				runItem("unreadable", name, err.Error())
			}
			done = min(done+archiveEntrySize(e), 1<<61)
			progress.Step(int64(i+1), done)
		}
	} else {
		for i, e := range entries {
			name := e.Name()
			reading.doneItems, reading.doneBytes = int64(i), done
			if stop() {
				if guardTimeBudgetExpired() && !runStopRequested() {
					return guardBudgetErr(fmt.Sprintf("%d entr(ies) were tested", tested))
				}
				return backupStopped(fmt.Sprintf("%d of %d entr(ies) were tested", i, len(entries)))
			}
			var err error
			if e.Encrypted() {
				err = fmt.Errorf("%w: the entry is encrypted", errArchiveUnsupported)
			} else {
				var rc io.ReadCloser
				if rc, err = e.Open(); err == nil {
					_, err = copyArchiveEntry(io.Discard, archiveReader{rc, reading, name}, e)
					rc.Close()
				}
			}
			switch {
			case errors.Is(err, errRunStopped):
				return backupStopped(fmt.Sprintf("%d of %d entr(ies) were tested", i, len(entries)))
			case err == nil:
				tested++
			case archiveEntryBroken(err):
				broken++
				runItem("broken", name, err.Error())
				runDefect("corrupt-entry", fmt.Sprintf("%s: the entry %s is broken: %v", o.zipPath, name, err), map[string]interface{}{"entry": name})
				fmt.Printf("Broken: %s - %v\n", name, err)
			default:
				unread++
				if firstUnread == nil {
					firstUnread = fmt.Errorf("%s: %w", name, err)
				}
				runItem("unreadable", name, err.Error())
			}
			done = min(done+archiveEntrySize(e), 1<<61)
			progress.Step(int64(i+1), done)
		}
	}
	progress.Finish(int64(len(entries)), done)
	runNumber("entryCount", len(entries))
	runNumber("testedEntries", tested)
	runNumber("brokenEntries", broken)
	runNumber("unreadableEntries", unread)
	hl.SetResult("archive", o.zipPath)
	switch {
	case broken > 0:
		return defectf("archive test: %d broken entr(ies) in %s", broken, o.zipPath)
	case unread > 0:
		if isArchiveUnsupported(firstUnread) {
			return &jsonRefusalError{
				code:   2,
				reason: reasonUnsupported,
				err:    fmt.Errorf("archive test: could not verify %d entr(ies) of %s; the first: %w", unread, o.zipPath, firstUnread),
			}
		}
		return preRunError(fmt.Errorf("archive test: could not verify %d entr(ies) of %s; the first: %w", unread, o.zipPath, firstUnread))
	}
	fmt.Printf("OK %s: %d entr(ies) read, every CRC-32 matches\n", o.zipPath, tested)
	return nil
}

func archiveTextMaxBytes(o *archiveEntryOpts) int64 {
	maxBytes := o.maxBytes
	if maxBytes <= 0 {
		maxBytes = defaultReadTextMaxBytes
	}
	return min(maxBytes, hardReadTextMaxBytes)
}

func readArchiveTextEntry(e archiveEntry, encoding string, maxBytes, left int64) (string, textEncoding, bool, textBrokenSummary, error) {
	name := e.Name()
	if e.IsDir() {
		return "", textEncoding{}, false, textBrokenSummary{}, exitClassf(10, "archive extract: %q is a folder entry, not a file", name)
	}
	if e.Encrypted() {
		return "", textEncoding{}, false, textBrokenSummary{}, fmt.Errorf("%w: the entry is encrypted", errArchiveUnsupported)
	}
	rawLimit := min(maxBytes, hardReadTextMaxBytes)
	rawSize := archiveEntrySize(e)
	if e.HasUncompressedSize() {
		if rawSize > hardReadTextMaxBytes {
			return "", textEncoding{}, false, textBrokenSummary{}, &jsonRefusalError{
				code:   10,
				reason: reasonFileTooLarge,
				err: fmt.Errorf("archive extract refused %q: entry size %s exceeds maximum readable limit %s",
					name, formatBytesInt64(rawSize), formatBytesInt64(hardReadTextMaxBytes)),
			}
		}
		if rawSize > maxBytes {
			return "", textEncoding{}, false, textBrokenSummary{}, &jsonRefusalError{
				code:        10,
				reason:      reasonFileTooLarge,
				allowOption: "--max-bytes <size>",
				err: fmt.Errorf("archive extract refused %q: entry size %s exceeds limit %s (pass --max-bytes <size>)",
					name, formatBytesInt64(rawSize), formatBytesInt64(maxBytes)),
			}
		}
	}
	rc, err := e.Open()
	if err != nil {
		return "", textEncoding{}, false, textBrokenSummary{}, err
	}
	defer rc.Close()

	var buf bytes.Buffer
	var src io.Reader = rc
	if e.HasUncompressedSize() {
		buf.Grow(int(rawSize) + bytes.MinRead)
	} else {
		src = io.LimitReader(rc, rawLimit+1)
	}
	// Verify size and CRC-32 before decoding or classifying content so a damaged entry is never misreported as binary.
	if _, err := copyArchiveEntry(&buf, src, e); err != nil {
		return "", textEncoding{}, false, textBrokenSummary{}, err
	}
	if !e.HasUncompressedSize() && int64(buf.Len()) > rawLimit {
		return "", textEncoding{}, false, textBrokenSummary{}, &jsonRefusalError{
			code:        10,
			reason:      reasonFileTooLarge,
			allowOption: "--max-bytes <size>",
			err: fmt.Errorf("archive extract refused %q: entry size exceeds limit %s (pass --max-bytes <size>)",
				name, formatBytesInt64(rawLimit)),
		}
	}
	raw := buf.Bytes()
	if bin, reason := detectReadTextBinary(name, nil, raw, encoding); bin {
		return "", textEncoding{}, false, textBrokenSummary{}, &jsonRefusalError{
			code:   10,
			reason: reasonBinaryFile,
			err:    fmt.Errorf("archive extract refused %q: binary entry (%s)", name, reason),
		}
	}
	decoded, enc, detected, brokenChars, err := decodeReadTextBytes(name, raw, encoding)
	if err != nil {
		return "", textEncoding{}, false, textBrokenSummary{}, err
	}
	text := strings.Join(splitTextLines(decoded), "\n")
	if int64(len(text)) > left {
		limit := formatBytesInt64(maxBytes)
		if left < maxBytes {
			limit = fmt.Sprintf("%s (%s left)", limit, formatBytesInt64(left))
		}
		return "", textEncoding{}, false, textBrokenSummary{}, &jsonRefusalError{
			code:        10,
			reason:      reasonFileTooLarge,
			allowOption: "--max-bytes <size>",
			err: fmt.Errorf("archive extract refused %q: UTF-8 output size %s exceeds limit %s (raise --max-bytes <size>)",
				name, formatBytesInt64(int64(len(text))), limit),
		}
	}
	return text, enc, detected, brokenChars, nil
}

// readArchiveEntryRow reads one entry as the command returns it in data.files, as
// text or, with --base64, as its exact bytes. used counts against --max-bytes,
// output is what the answer grew by. It holds no run state.
func readArchiveEntryRow(e archiveEntry, o *archiveEntryOpts, maxBytes, left int64) (row map[string]interface{}, used int64, output int, err error) {
	if o.base64 {
		raw, b64, shaHex, err := readArchiveBase64Entry(e, maxBytes, left)
		if err != nil {
			return nil, 0, 0, err
		}
		crcStr := ""
		if e.HasCRC32() {
			crcStr = fmt.Sprintf("%08x", e.CRC32())
		}
		return map[string]interface{}{
			"entry":     e.Name(),
			"sizeBytes": int64(len(raw)),
			"crc32":     crcStr,
			"sha256":    shaHex,
			"base64":    b64,
		}, int64(len(raw)), len(b64), nil
	}
	text, enc, detected, brokenChars, err := readArchiveTextEntry(e, o.encoding, maxBytes, left)
	if err != nil {
		return nil, 0, 0, err
	}
	sizeBytes := archiveEntrySize(e)
	if !e.HasUncompressedSize() {
		sizeBytes = int64(len(text))
	}
	row = map[string]interface{}{
		"entry":            e.Name(),
		"sizeBytes":        sizeBytes,
		"encoding":         enc,
		"encodingDetected": detected,
		"outputEncoding":   "utf-8",
		"hasBroken":        brokenChars.Total() > 0,
		"text":             text,
	}
	if brokenChars.Total() > 0 {
		row["broken"] = brokenChars
	}
	return row, int64(len(text)), len(text), nil
}

// readArchiveRow is kept as a zip-typed wrapper for archive_session.go.
func readArchiveRow(f *zip.File, o *archiveEntryOpts, maxBytes, left int64) (row map[string]interface{}, used int64, output int, err error) {
	return readArchiveEntryRow(&zipArchiveEntry{f: f}, o, maxBytes, left)
}

// archiveReadAnswer builds the numbers and the data of `archive extract` with
// --text or --base64, for the command and for a resident process.
func archiveReadAnswer(zipPath string, files []map[string]interface{}, total, read, failed, outputBytes int) (numbers, data map[string]interface{}) {
	numbers = map[string]interface{}{
		"entryCount": total, "filesRead": read, "filesFailed": failed, "outputBytes": outputBytes,
	}
	return numbers, map[string]interface{}{"archive": zipPath, "files": files}
}

func printArchiveRow(row map[string]interface{}) {
	content, isBase64 := row["base64"].(string)
	if isBase64 {
		fmt.Printf("Entry: %s (%d B, sha256 %s)\n", row["entry"], row["sizeBytes"], row["sha256"])
	} else {
		content = row["text"].(string)
		enc := row["encoding"].(textEncoding)
		fmt.Printf("Entry: %s\n", row["entry"])
		fmt.Printf("  Encoding: %s (BOM: %v) -> UTF-8\n", enc.Name, enc.BOM)
		if broken, ok := row["broken"].(textBrokenSummary); ok {
			fmt.Printf("  Broken characters: %s\n", broken.Describe())
		}
	}
	fmt.Println("---")
	textOut := longText()
	_, _ = textOut.WriteString(content)
	_ = textOut.WriteByte('\n')
	_ = textOut.Flush()
}

// runArchiveExtractRead is `archive extract` with --text or --base64.
func runArchiveExtractRead(o *archiveEntryOpts, hl *HistoryLogger) error {
	names := o.entries
	if o.entriesFrom != "" {
		listed, err := readArchiveEntriesFile(o.entriesFrom)
		if err != nil {
			return err
		}
		names = append(append([]string{}, names...), listed...)
	}
	zipPath, err := normalizeInspectTarget(o.zipPath)
	if err != nil {
		return err
	}
	ar, err := openArchiveForExtract(zipPath)
	if err != nil {
		return err
	}
	defer ar.Close()
	entries := ar.Entries()

	total := len(names)
	files := make([]map[string]interface{}, 0, total)
	maxBytes := archiveTextMaxBytes(o)
	left := maxBytes
	var outputBytes, read, failed, brokenEntries int
	var firstErr error
	stop := guardBudgetStop()

	fail := func(name string, err error, reason string, code int) {
		failed++
		if firstErr == nil {
			firstErr = err
		}
		message := formatCLIError(err)
		entry := map[string]interface{}{
			"entry":    name,
			"error":    message,
			"exitCode": code,
		}
		if reason != "" {
			entry["reason"] = reason
		}
		files = append(files, entry)
		if !jsonOutputMode {
			fmt.Printf("Not read: %s\n  %s\n", name, message)
		}
	}
	record := func() {
		numbers, data := archiveReadAnswer(zipPath, files, total, read, failed, outputBytes)
		for key, value := range numbers {
			runNumber(key, value)
		}
		for key, value := range data {
			runData(key, value)
		}
		hl.SetResult("archive", zipPath)
	}

	for _, req := range names {
		if stop() {
			record()
			if guardTimeBudgetExpired() && !runStopRequested() {
				return guardBudgetErr(fmt.Sprintf("%d of %d entr(ies) were read", read, total))
			}
			return backupStopped(fmt.Sprintf("%d of %d entr(ies) were read", read, total))
		}
		hit, merr := matchArchiveEntryItem(entries, req, o.ignoreCase)
		if merr != nil {
			fail(req, merr, jsonRefusalReason(merr), failureExitCode(merr))
			continue
		}
		if hit == nil {
			fail(req, &jsonRefusalError{code: 11, reason: reasonEntryMissing,
				err: fmt.Errorf("archive extract: entry %q is not in %s (filedo archive list shows the names)", req, zipPath)}, reasonEntryMissing, 11)
			continue
		}
		row, used, output, rerr := readArchiveEntryRow(hit, o, maxBytes, left)
		if rerr != nil {
			err, reason, code, broken := archiveReadFailure(zipPath, hit, rerr)
			if broken {
				brokenEntries++
			}
			fail(hit.Name(), err, reason, code)
			continue
		}
		left -= used
		outputBytes += output
		read++
		files = append(files, row)
		if !jsonOutputMode {
			printArchiveRow(row)
		}
	}
	record()

	if brokenEntries > 0 {
		return recordedDefectError{defectf("archive extract: %d of %d entr(ies) were not read (%d broken); first: %v", failed, total, brokenEntries, firstErr)}
	}
	if firstErr != nil {
		return &jsonRefusalError{
			code:        failureExitCode(firstErr),
			reason:      jsonRefusalReason(firstErr),
			allowOption: jsonRefusalAllowOption(firstErr),
			err:         fmt.Errorf("archive extract: %d of %d entr(ies) were not read; first: %w", failed, total, firstErr),
		}
	}
	return nil
}

func readArchiveBase64Entry(e archiveEntry, maxBytes, left int64) (raw []byte, b64 string, shaHex string, err error) {
	name := e.Name()
	if e.IsDir() {
		return nil, "", "", exitClassf(10, "archive extract: %q is a folder entry, not a file", name)
	}
	if e.Encrypted() {
		return nil, "", "", fmt.Errorf("%w: the entry is encrypted", errArchiveUnsupported)
	}
	rawLimit := min(left, hardReadTextMaxBytes)
	rawSize := archiveEntrySize(e)
	if e.HasUncompressedSize() {
		if rawSize > hardReadTextMaxBytes {
			return nil, "", "", &jsonRefusalError{
				code:   10,
				reason: reasonFileTooLarge,
				err: fmt.Errorf("archive extract refused %q: entry size %s exceeds maximum readable limit %s",
					name, formatBytesInt64(rawSize), formatBytesInt64(hardReadTextMaxBytes)),
			}
		}
		if rawSize > left {
			limit := formatBytesInt64(maxBytes)
			if left < maxBytes {
				limit = fmt.Sprintf("%s (%s left)", limit, formatBytesInt64(left))
			}
			return nil, "", "", &jsonRefusalError{
				code:        10,
				reason:      reasonFileTooLarge,
				allowOption: "--max-bytes <size>",
				err: fmt.Errorf("archive extract refused %q: entry size %s exceeds limit %s (pass --max-bytes <size>)",
					name, formatBytesInt64(rawSize), limit),
			}
		}
	}
	rc, err := e.Open()
	if err != nil {
		return nil, "", "", err
	}
	defer rc.Close()

	var buf bytes.Buffer
	var src io.Reader = rc
	if e.HasUncompressedSize() {
		buf.Grow(int(rawSize) + bytes.MinRead)
	} else {
		src = io.LimitReader(rc, rawLimit+1)
	}
	if _, err := copyArchiveEntry(&buf, src, e); err != nil {
		return nil, "", "", err
	}
	if !e.HasUncompressedSize() && int64(buf.Len()) > rawLimit {
		limit := formatBytesInt64(maxBytes)
		if left < maxBytes {
			limit = fmt.Sprintf("%s (%s left)", limit, formatBytesInt64(left))
		}
		return nil, "", "", &jsonRefusalError{
			code:        10,
			reason:      reasonFileTooLarge,
			allowOption: "--max-bytes <size>",
			err: fmt.Errorf("archive extract refused %q: entry size exceeds limit %s (pass --max-bytes <size>)",
				name, limit),
		}
	}
	raw = buf.Bytes()
	sum := sha256.Sum256(raw)
	return raw, base64.StdEncoding.EncodeToString(raw), hex.EncodeToString(sum[:]), nil
}
