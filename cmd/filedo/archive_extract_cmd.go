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
//	filedo archive extract <zip> to <dir> [--entry <path>].. [--entries-from <list>] [--replace]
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
func selectArchiveEntries(files []*zip.File, names []string) (picked []*zip.File, missing []string) {
	if len(names) == 0 {
		return files, nil
	}
	norm := func(s string) string {
		return strings.TrimPrefix(strings.ReplaceAll(s, `\`, "/"), "/")
	}
	byName := map[string][]int{}
	below := map[string][]int{}
	for i, f := range files {
		n := norm(f.Name)
		byName[n] = append(byName[n], i)
		for j := 0; j < len(n); j++ {
			if n[j] == '/' {
				below[n[:j+1]] = append(below[n[:j+1]], i)
			}
		}
	}
	take := make([]bool, len(files))
	for _, raw := range names {
		n := norm(raw)
		hits := byName[n]
		if len(hits) == 0 || strings.HasSuffix(n, "/") {
			hits = below[strings.TrimSuffix(n, "/")+"/"]
		}
		if len(hits) == 0 {
			missing = append(missing, raw)
		}
		for _, i := range hits {
			take[i] = true
		}
	}
	for i, f := range files {
		if take[i] {
			picked = append(picked, f)
		}
	}
	return picked, missing
}

type archiveExtractItem struct {
	f   *zip.File
	dst string
	old fs.FileInfo // the file a --replace run sends to the Recycle Bin
	dir bool
}

type archiveExtractRun struct {
	zipPath, dest string
	journal       *undoJournalWriter // nil on a --no-undo run
	seq           int
	stop          func() bool
	progress      *jobProgress
	made          map[string]bool // folders this run created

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
	zr, err := openZipRead(zipPath)
	if err != nil {
		return err
	}
	defer zr.Close()
	picked, missing := selectArchiveEntries(zr.File, names)
	if len(missing) > 0 {
		for _, m := range missing {
			runItem("missing", m, "not in the archive")
		}
		return exitClassf(11, "archive extract: %d entr(ies) are not in %s, the first is %q; nothing was written", len(missing), o.zipPath, missing[0])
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

	r := &archiveExtractRun{zipPath: zipPath, dest: dest, stop: guardBudgetStop(), made: map[string]bool{}}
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
	for _, f := range picked {
		rel, why := archiveSafeRel(f.Name)
		if why != "" {
			refuse(f.Name, why)
			continue
		}
		it := archiveExtractItem{f: f, dst: filepath.Join(dest, rel)}
		if underReparsePoint(dest, it.dst) {
			refuse(f.Name, "a path through a junction or a link in the target folder")
			continue
		}
		it.dst = fsx.Exact(it.dst)
		it.dir = strings.HasSuffix(strings.ReplaceAll(f.Name, `\`, "/"), "/")
		folder := it.dst
		if !it.dir {
			folder = filepath.Dir(it.dst)
		}
		if inTheWay.file(folder) != "" {
			skip(f.Name, errArchiveFileInTheWay.Error())
			continue
		}
		if !it.dir {
			key := strings.Map(unicode.ToUpper, rel)
			// The partial name of one entry must not be the final name of another.
			if seen[key] || seen[key+strings.ToUpper(fsx.PartialSuffix)] {
				refuse(f.Name, "a second entry with a name Windows treats as the same")
				continue
			}
			seen[key] = true
			if st, serr := os.Lstat(it.dst); serr == nil {
				switch {
				case st.IsDir():
					skip(f.Name, "a folder has that name at the target")
					continue
				case os.SameFile(st, zipInfo):
					skip(f.Name, "the target is the archive itself")
					continue
				case !o.replace:
					skip(f.Name, "already exists at the target")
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
			totalBytes = min(totalBytes+zipEntrySize(f), 1<<61)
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
	for _, it := range items {
		if r.stop() {
			return errRunStopped
		}
		if it.dir {
			if err := r.mkdirs(it.dst); errors.Is(err, errArchiveFileInTheWay) {
				r.skipped++
				runItem("skipped", it.f.Name, errArchiveFileInTheWay.Error())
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
	// A folder's date is set last, deepest first: writing into it changes it.
	sort.SliceStable(dirs, func(i, j int) bool { return len(dirs[i].dst) > len(dirs[j].dst) })
	for _, d := range dirs {
		if !r.made[strings.ToLower(d.dst)] {
			continue
		}
		if !d.f.Modified.IsZero() {
			_ = fsx.SetFileTimes(d.dst, d.f.Modified, d.f.Modified)
		}
		if err := fsx.AddAttrs(d.dst, backupzip.EntryAttrs(d.f)); err != nil {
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

// archiveReader stops a copy mid-file and counts the bytes for the progress.
type archiveReader struct {
	r   io.Reader
	run *archiveExtractRun
}

func (a archiveReader) Read(p []byte) (int, error) {
	if a.run.stop() {
		return 0, errRunStopped
	}
	n, err := a.r.Read(p)
	a.run.doneBytes += int64(n)
	a.run.progress.Step(a.run.doneItems, a.run.doneBytes)
	return n, err
}

// writeFile writes one entry. A broken entry is recorded and the run goes on;
// an error it returns ends the run.
func (r *archiveExtractRun) writeFile(it archiveExtractItem) error {
	if err := r.mkdirs(filepath.Dir(it.dst)); err != nil {
		if errors.Is(err, errArchiveFileInTheWay) {
			r.skipped++
			runItem("skipped", it.f.Name, errArchiveFileInTheWay.Error())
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
	rc, err := it.f.Open()
	if err == nil {
		_, err = copyZipEntry(io.MultiWriter(pf, sum), archiveReader{rc, r}, it.f)
		rc.Close()
	}
	if err != nil {
		if errors.Is(err, errRunStopped) || !archiveEntryBroken(err) {
			return err
		}
		r.broken++
		runDefect("corrupt-entry", fmt.Sprintf("%s: the entry %s is broken: %v", r.zipPath, it.f.Name, err), map[string]interface{}{"entry": it.f.Name})
		return nil
	}
	if err := pf.SyncAndClose(it.f.Modified); err != nil {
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
			runItem("skipped", it.f.Name, "already exists at the target")
			return nil
		}
		return err
	}
	if err := fsx.AddAttrs(it.dst, backupzip.EntryAttrs(it.f)); err != nil {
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

// zipEntrySize is the unpacked size the archive names, without the overflow a
// forged header could cause.
func zipEntrySize(f *zip.File) int64 { return int64(min(f.UncompressedSize64, 1<<60)) }

// copyZipEntry copies one entry and holds it to its recorded size and CRC-32.
// The check is made here: the zip reader skips it for a stored CRC of zero.
func copyZipEntry(w io.Writer, rc io.Reader, f *zip.File) (int64, error) {
	crc := crc32.NewIEEE()
	// Never more than the size the archive names, which --max-bytes counted.
	n, err := io.Copy(io.MultiWriter(w, crc), io.LimitReader(rc, zipEntrySize(f)+1))
	if err != nil {
		return n, err
	}
	if uint64(n) != f.UncompressedSize64 || crc.Sum32() != f.CRC32 {
		return n, fmt.Errorf("%w: %d B, CRC %08x; recorded %d B, CRC %08x", errArchiveContent, n, crc.Sum32(), f.UncompressedSize64, f.CRC32)
	}
	return n, nil
}

// archiveEntryBroken tells damage in the archive from a failure of the machine
// (a disk that cannot be read or written) or a form this program cannot read.
func archiveEntryBroken(err error) bool {
	var pathErr *fs.PathError
	return !errors.As(err, &pathErr) && !errors.Is(err, zip.ErrAlgorithm)
}

func runArchiveTest(o *archiveEntryOpts, hl *HistoryLogger) error {
	zr, err := openZipRead(o.zipPath)
	if err != nil {
		return err
	}
	defer zr.Close()
	var total, done int64
	for _, f := range zr.File {
		total += int64(f.UncompressedSize64)
	}
	runData("archive", o.zipPath)
	progress := startJobProgress("Testing", int64(len(zr.File)), total)
	stop := guardBudgetStop()
	var broken, unread, tested int
	var firstUnread error
	reading := &archiveExtractRun{stop: stop, progress: progress}
	for i, f := range zr.File {
		reading.doneItems, reading.doneBytes = int64(i), done
		if stop() {
			if guardTimeBudgetExpired() && !runStopRequested() {
				return guardBudgetErr(fmt.Sprintf("%d entr(ies) were tested", tested))
			}
			return backupStopped(fmt.Sprintf("%d of %d entr(ies) were tested", i, len(zr.File)))
		}
		var err error
		if f.Flags&1 != 0 {
			err = fmt.Errorf("%w: the entry is encrypted", zip.ErrAlgorithm)
		} else {
			var rc io.ReadCloser
			if rc, err = f.Open(); err == nil {
				_, err = copyZipEntry(io.Discard, archiveReader{rc, reading}, f)
				rc.Close()
			}
		}
		switch {
		case errors.Is(err, errRunStopped):
			return backupStopped(fmt.Sprintf("%d of %d entr(ies) were tested", i, len(zr.File)))
		case err == nil:
			tested++
		case archiveEntryBroken(err):
			broken++
			runItem("broken", f.Name, err.Error())
			runDefect("corrupt-entry", fmt.Sprintf("%s: the entry %s is broken: %v", o.zipPath, f.Name, err), map[string]interface{}{"entry": f.Name})
			fmt.Printf("Broken: %s - %v\n", f.Name, err)
		default:
			unread++
			if firstUnread == nil {
				firstUnread = fmt.Errorf("%s: %w", f.Name, err)
			}
			runItem("unreadable", f.Name, err.Error())
		}
		done += int64(f.UncompressedSize64)
		progress.Step(int64(i+1), done)
	}
	progress.Finish(int64(len(zr.File)), done)
	runNumber("entryCount", len(zr.File))
	runNumber("testedEntries", tested)
	runNumber("brokenEntries", broken)
	runNumber("unreadableEntries", unread)
	hl.SetResult("archive", o.zipPath)
	switch {
	case broken > 0:
		return defectf("archive test: %d broken entr(ies) in %s", broken, o.zipPath)
	case unread > 0:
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

func readArchiveTextEntry(f *zip.File, encoding string, maxBytes, left int64) (string, textEncoding, bool, textBrokenSummary, error) {
	if strings.HasSuffix(f.Name, "/") {
		return "", textEncoding{}, false, textBrokenSummary{}, exitClassf(10, "archive extract: %q is a folder entry, not a file", f.Name)
	}
	if f.Flags&1 != 0 {
		return "", textEncoding{}, false, textBrokenSummary{}, fmt.Errorf("%w: the entry is encrypted", zip.ErrAlgorithm)
	}
	rawSize := zipEntrySize(f)
	if rawSize > hardReadTextMaxBytes {
		return "", textEncoding{}, false, textBrokenSummary{}, &jsonRefusalError{
			code:   10,
			reason: reasonFileTooLarge,
			err: fmt.Errorf("archive extract refused %q: entry size %s exceeds maximum readable limit %s",
				f.Name, formatBytesInt64(rawSize), formatBytesInt64(hardReadTextMaxBytes)),
		}
	}
	if rawSize > maxBytes {
		return "", textEncoding{}, false, textBrokenSummary{}, &jsonRefusalError{
			code:        10,
			reason:      reasonFileTooLarge,
			allowOption: "--max-bytes <size>",
			err: fmt.Errorf("archive extract refused %q: entry size %s exceeds limit %s (pass --max-bytes <size>)",
				f.Name, formatBytesInt64(rawSize), formatBytesInt64(maxBytes)),
		}
	}
	rc, err := f.Open()
	if err != nil {
		return "", textEncoding{}, false, textBrokenSummary{}, err
	}
	defer rc.Close()

	var buf bytes.Buffer
	buf.Grow(int(rawSize) + bytes.MinRead)
	// Verify size and CRC-32 before decoding or classifying content so a damaged entry is never misreported as binary.
	if _, err := copyZipEntry(&buf, rc, f); err != nil {
		return "", textEncoding{}, false, textBrokenSummary{}, err
	}
	raw := buf.Bytes()
	if bin, reason := detectReadTextBinary(f.Name, nil, raw, encoding); bin {
		return "", textEncoding{}, false, textBrokenSummary{}, &jsonRefusalError{
			code:   10,
			reason: reasonBinaryFile,
			err:    fmt.Errorf("archive extract refused %q: binary entry (%s)", f.Name, reason),
		}
	}
	decoded, enc, detected, brokenChars, err := decodeReadTextBytes(f.Name, raw, encoding)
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
				f.Name, formatBytesInt64(int64(len(text))), limit),
		}
	}
	return text, enc, detected, brokenChars, nil
}

func runArchiveExtractText(o *archiveEntryOpts, hl *HistoryLogger) error {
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
	zr, err := openZipRead(zipPath)
	if err != nil {
		return err
	}
	defer zr.Close()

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
		runData("archive", zipPath)
		runData("files", files)
		runNumber("entryCount", total)
		runNumber("filesRead", read)
		runNumber("filesFailed", failed)
		runNumber("outputBytes", outputBytes)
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
		hit := findArchiveEntry(zr.File, req)
		if hit == nil {
			fail(req, exitClassf(11, "archive extract: entry %q is not in %s (filedo archive list shows the names)", req, zipPath), "target-missing", 11)
			continue
		}
		text, enc, detected, brokenChars, rerr := readArchiveTextEntry(hit, o.encoding, maxBytes, left)
		if rerr != nil {
			var jr *jsonRefusalError
			var ec *exitClassError
			if archiveEntryBroken(rerr) && !errors.As(rerr, &jr) && !errors.As(rerr, &ec) {
				brokenEntries++
				msg := fmt.Sprintf("%s: the entry %s is broken: %v", zipPath, hit.Name, rerr)
				runDefect("corrupt-entry", msg, map[string]interface{}{"entry": hit.Name})
				fail(hit.Name, defectf("%s", msg), "corrupt-entry", 1)
				continue
			}
			code := failureExitCode(rerr)
			reason := jsonRefusalReason(rerr)
			if reason == "" {
				switch {
				case errors.Is(rerr, zip.ErrAlgorithm):
					reason = "unsupported"
				case code == 10:
					reason = reasonBadArgument
				case code == 11:
					reason = "target-missing"
				}
			}
			fail(hit.Name, rerr, reason, code)
			continue
		}
		left -= int64(len(text))
		outputBytes += len(text)
		read++
		row := map[string]interface{}{
			"entry":            hit.Name,
			"sizeBytes":        zipEntrySize(hit),
			"encoding":         enc,
			"encodingDetected": detected,
			"outputEncoding":   "utf-8",
			"hasBroken":        brokenChars.Total() > 0,
			"text":             text,
		}
		if brokenChars.Total() > 0 {
			row["broken"] = brokenChars
		}
		files = append(files, row)
		if !jsonOutputMode {
			fmt.Printf("Entry: %s\n", hit.Name)
			fmt.Printf("  Encoding: %s (BOM: %v) -> UTF-8\n", enc.Name, enc.BOM)
			if brokenChars.Total() > 0 {
				fmt.Printf("  Broken characters: %s\n", brokenChars.Describe())
			}
			fmt.Println("---")
			textOut := longText()
			_, _ = textOut.WriteString(text)
			_ = textOut.WriteByte('\n')
			_ = textOut.Flush()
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

func readArchiveBase64Entry(f *zip.File, maxBytes, left int64) (raw []byte, b64 string, shaHex string, err error) {
	if strings.HasSuffix(f.Name, "/") {
		return nil, "", "", exitClassf(10, "archive extract: %q is a folder entry, not a file", f.Name)
	}
	if f.Flags&1 != 0 {
		return nil, "", "", fmt.Errorf("%w: the entry is encrypted", zip.ErrAlgorithm)
	}
	rawSize := zipEntrySize(f)
	if rawSize > hardReadTextMaxBytes {
		return nil, "", "", &jsonRefusalError{
			code:   10,
			reason: reasonFileTooLarge,
			err: fmt.Errorf("archive extract refused %q: entry size %s exceeds maximum readable limit %s",
				f.Name, formatBytesInt64(rawSize), formatBytesInt64(hardReadTextMaxBytes)),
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
				f.Name, formatBytesInt64(rawSize), limit),
		}
	}
	rc, err := f.Open()
	if err != nil {
		return nil, "", "", err
	}
	defer rc.Close()

	var buf bytes.Buffer
	buf.Grow(int(rawSize) + bytes.MinRead)
	if _, err := copyZipEntry(&buf, rc, f); err != nil {
		return nil, "", "", err
	}
	raw = buf.Bytes()
	sum := sha256.Sum256(raw)
	return raw, base64.StdEncoding.EncodeToString(raw), hex.EncodeToString(sum[:]), nil
}

func runArchiveExtractBase64(o *archiveEntryOpts, hl *HistoryLogger) error {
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
	zr, err := openZipRead(zipPath)
	if err != nil {
		return err
	}
	defer zr.Close()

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
		runData("archive", zipPath)
		runData("files", files)
		runNumber("entryCount", total)
		runNumber("filesRead", read)
		runNumber("filesFailed", failed)
		runNumber("outputBytes", outputBytes)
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
		hit := findArchiveEntry(zr.File, req)
		if hit == nil {
			fail(req, exitClassf(11, "archive extract: entry %q is not in %s (filedo archive list shows the names)", req, zipPath), "target-missing", 11)
			continue
		}
		raw, b64, shaHex, rerr := readArchiveBase64Entry(hit, maxBytes, left)
		if rerr != nil {
			var jr *jsonRefusalError
			var ec *exitClassError
			if archiveEntryBroken(rerr) && !errors.As(rerr, &jr) && !errors.As(rerr, &ec) {
				brokenEntries++
				msg := fmt.Sprintf("%s: the entry %s is broken: %v", zipPath, hit.Name, rerr)
				runDefect("corrupt-entry", msg, map[string]interface{}{"entry": hit.Name})
				fail(hit.Name, defectf("%s", msg), "corrupt-entry", 1)
				continue
			}
			code := failureExitCode(rerr)
			reason := jsonRefusalReason(rerr)
			if reason == "" {
				switch {
				case errors.Is(rerr, zip.ErrAlgorithm):
					reason = "unsupported"
				case code == 10:
					reason = reasonBadArgument
				case code == 11:
					reason = "target-missing"
				}
			}
			fail(hit.Name, rerr, reason, code)
			continue
		}
		left -= int64(len(raw))
		outputBytes += len(b64)
		read++
		row := map[string]interface{}{
			"entry":     hit.Name,
			"sizeBytes": int64(len(raw)),
			"crc32":     fmt.Sprintf("%08x", hit.CRC32),
			"sha256":    shaHex,
			"base64":    b64,
		}
		files = append(files, row)
		if !jsonOutputMode {
			fmt.Printf("Entry: %s (%d B, sha256 %s)\n", hit.Name, len(raw), shaHex)
			fmt.Println("---")
			textOut := longText()
			_, _ = textOut.WriteString(b64)
			_ = textOut.WriteByte('\n')
			_ = textOut.Flush()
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
