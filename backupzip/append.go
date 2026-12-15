package backupzip

import (
	"archive/zip"
	"bytes"
	"compress/flate"
	"errors"
	"fmt"
	"hash/crc32"
	"io"
	"os"
	"strings"
	"time"
	"unicode"

	"filedo/fsx"
)

// Appending single files to a zip that already exists (FILEDO-0360).
//
// The zip is never edited in place. A new zip is written beside it under a
// partial name: every entry already in the zip is copied as it is stored (the
// compressed bytes, the header, the checksum are not touched), the new files
// follow in the order they were given, the result is read back and compared with
// what was planned, and only then does it take the place of the old zip. A stop,
// a failure or a crash leaves the old zip exactly as it was.

// AppendItem is one file to add to an existing zip.
type AppendItem struct {
	Name string // the entry name, as EntryName returned it
	Path string // the file on disk
}

// AppendOptions tunes Append and PlanAppend.
type AppendOptions struct {
	// Replace lets a new file take the place of an entry of the same name. The
	// new entry stays where the old one stood. Without it, a name already in the
	// zip is refused and nothing is written.
	Replace bool
	// Level is the deflate level of the new entries: 0 stores them, 1-9
	// deflates them, a negative value takes the default (6).
	Level int
	// Stop is asked between buffers and between entries; true ends the run with
	// ErrStopped and the old zip untouched.
	Stop func() bool
	// Progress is told the new files and bytes written so far.
	Progress func(files, bytes int64)
	// RegisterCleanup registers a forced-exit cleanup once the partial exists.
	// The returned function unregisters it.
	RegisterCleanup func(func()) func()
	// Commit puts the finished, closed and verified partial in place of the old
	// zip. Nil takes fsx's ReplaceOriginal, which keeps the old file's creation
	// time and security descriptor.
	Commit func(pf *fsx.PartialFile) error
	// BufferSize sizes the copy buffer (0 keeps 1 MiB).
	BufferSize int
}

// AppendPlan is what an append would do, decided before a byte is written.
type AppendPlan struct {
	Existing   int      // entries in the zip now
	Added      []string // names new to the zip, in the order they will be appended
	Replaced   []string // names whose existing entry is replaced where it stands
	AddedBytes int64    // bytes of the files to add, before compression
	Total      int      // entries the zip will hold afterwards
}

// AppendResult is what Append wrote.
type AppendResult struct {
	AppendPlan
	Path string // the zip, now carrying the new entries
	Size int64  // its size afterwards
}

// ErrChangedDuringAppend is a zip that changed while its replacement was being
// written: replacing it now would throw that change away.
var ErrChangedDuringAppend = errors.New("backupzip: the zip changed while it was being rewritten")

// RefusedError is an append the names forbid - a name already in the zip, two
// files for one entry, a file and a folder of one name. Nothing was written. The
// caller maps it to its own refusal class; the message is complete as it stands.
type RefusedError struct{ Msg string }

func (e *RefusedError) Error() string { return e.Msg }

func refusef(format string, a ...interface{}) error {
	return &RefusedError{Msg: fmt.Sprintf(format, a...)}
}

// EntryName turns a name for a new entry into the form the zip stores: '/'
// separated, relative, every part one Windows can create. A folder name (a
// trailing slash) is refused: Append adds files.
func EntryName(name string) (string, error) {
	rel, dir, err := cleanName(strings.TrimSpace(name))
	if err != nil {
		return "", err
	}
	if dir {
		return "", errors.New("a folder name; an entry added here is a file")
	}
	return rel, nil
}

func foldName(rel string) string { return strings.Map(unicode.ToUpper, rel) }

// appendLayout is the plan plus what writing it needs: where each replacement
// goes and which duplicate old entries it absorbs.
type appendLayout struct {
	AppendPlan
	replaceAt map[int]int // index of an old entry -> index of the item that takes its place
	drop      map[int]bool
	tail      []int // indexes of the items appended after the old entries
}

// planAppend decides the append against the entries of the old zip: every name
// of a new file is held to the rules ScreenEntries holds a restored zip to, so
// the result still restores - one name to Windows is one entry, and no file
// shares its name with a folder.
func planAppend(files []*zip.File, items []AppendItem, replace bool) (*appendLayout, error) {
	lay := &appendLayout{replaceAt: map[int]int{}, drop: map[int]bool{}}
	lay.Existing = len(files)

	fileAt := map[string][]int{} // folded name of an old file -> its indexes
	dirs := map[string]bool{}    // folded folder paths, stored or implied
	for i, f := range files {
		n := strings.ReplaceAll(f.Name, `\`, "/")
		isDir := strings.HasSuffix(n, "/")
		n = strings.Trim(n, "/")
		if n == "" {
			continue
		}
		key := foldName(n)
		if isDir {
			dirs[key] = true
		} else {
			fileAt[key] = append(fileAt[key], i)
		}
		for p := parentOf(key); p != ""; p = parentOf(p) {
			dirs[p] = true
		}
	}

	newFile := map[string]string{} // folded name of a new file -> the name given
	newDirs := map[string]bool{}
	for i, it := range items {
		if it.Name == "" || it.Path == "" {
			return nil, errors.New("an entry needs a name and a file")
		}
		key := foldName(it.Name)
		if prev, dup := newFile[key]; dup {
			return nil, refusef("the files for %q and %q would be stored under one entry name", prev, it.Name)
		}
		if newDirs[key] {
			return nil, refusef("%q is also the folder of another file being added", it.Name)
		}
		for p := parentOf(key); p != ""; p = parentOf(p) {
			if other, ok := newFile[p]; ok {
				return nil, refusef("%q cannot be added: %q is a file being added in the same run", it.Name, other)
			}
			if idx, ok := fileAt[p]; ok && len(idx) > 0 {
				return nil, refusef("%q cannot be added: %q is a file in the zip, not a folder", it.Name, files[idx[0]].Name)
			}
		}
		if dirs[key] {
			return nil, refusef("%q cannot be added: the zip holds a folder of that name", it.Name)
		}
		if idx, ok := fileAt[key]; ok {
			if !replace {
				return nil, refusef("the zip already holds %q; add --replace to put the new file in its place", files[idx[0]].Name)
			}
			lay.replaceAt[idx[0]] = i
			for _, extra := range idx[1:] {
				lay.drop[extra] = true
			}
			lay.Replaced = append(lay.Replaced, it.Name)
		} else {
			lay.tail = append(lay.tail, i)
			lay.Added = append(lay.Added, it.Name)
		}
		newFile[key] = it.Name
		for p := parentOf(key); p != ""; p = parentOf(p) {
			newDirs[p] = true
		}
	}
	lay.Total = lay.Existing - len(lay.drop) + len(lay.tail)
	return lay, nil
}

func parentOf(key string) string {
	if i := strings.LastIndexByte(key, '/'); i > 0 {
		return key[:i]
	}
	return ""
}

func openZipForAppend(path string) (*zip.ReadCloser, error) {
	zr, err := zip.OpenReader(path)
	if err != nil && !errors.Is(err, zip.ErrInsecurePath) {
		return nil, err
	}
	return zr, nil
}

// PlanAppend reads the zip and says what Append would do, writing nothing. The
// size of each file to add is read from disk; a file that cannot be read is
// reported here, before anything is written.
func PlanAppend(zipPath string, items []AppendItem, o AppendOptions) (AppendPlan, error) {
	zr, err := openZipForAppend(zipPath)
	if err != nil {
		return AppendPlan{}, err
	}
	defer zr.Close()
	lay, err := planAppend(zr.File, items, o.Replace)
	if err != nil {
		return AppendPlan{}, err
	}
	for _, it := range items {
		st, serr := os.Stat(it.Path)
		if serr != nil {
			return AppendPlan{}, serr
		}
		if !st.Mode().IsRegular() {
			return AppendPlan{}, fmt.Errorf("%s is not a regular file", it.Path)
		}
		lay.AddedBytes += st.Size()
	}
	return lay.AppendPlan, nil
}

// outEntry is one entry of the zip being written, in order: either an old entry
// copied as stored (orig) or a new file with what was read from it.
type outEntry struct {
	name string
	orig *zip.File
	crc  uint32
	size int64
}

// Append adds the files to the zip at zipPath, as the package comment says. The
// zip must exist and be readable as a zip; its comment is kept.
func Append(zipPath string, items []AppendItem, o AppendOptions) (AppendResult, error) {
	if o.Level > 9 {
		return AppendResult{}, fmt.Errorf("zip level %d is outside 0-9", o.Level)
	}
	level := o.Level
	if level < 0 {
		level = 6
	}
	zst, err := os.Stat(zipPath)
	if err != nil {
		return AppendResult{}, err
	}
	if !zst.Mode().IsRegular() {
		return AppendResult{}, fmt.Errorf("%s is not a regular file", zipPath)
	}
	for _, it := range items {
		if same, serr := fsx.SameFile(zipPath, it.Path); serr == nil && same {
			return AppendResult{}, refusef("%s is the zip itself and cannot be added to it", it.Path)
		}
	}
	zr, err := openZipForAppend(zipPath)
	if err != nil {
		return AppendResult{}, err
	}
	zrClosed := false
	closeReader := func() {
		if !zrClosed {
			zrClosed = true
			zr.Close()
		}
	}
	defer closeReader()

	lay, err := planAppend(zr.File, items, o.Replace)
	if err != nil {
		return AppendResult{}, err
	}

	pf, err := fsx.CreatePartialExclusive(zipPath)
	if err != nil {
		if errors.Is(err, os.ErrExist) {
			return AppendResult{}, refusef("%s is left over from an earlier run and is in the way; remove it and run again", zipPath+fsx.PartialSuffix)
		}
		return AppendResult{}, err
	}
	if o.RegisterCleanup != nil {
		unregister := o.RegisterCleanup(func() { pf.Abort() })
		defer unregister()
	}
	fail := func(err error) (AppendResult, error) {
		pf.Abort()
		return AppendResult{}, err
	}

	zw := zip.NewWriter(pf.File)
	zw.RegisterCompressor(zip.Deflate, func(out io.Writer) (io.WriteCloser, error) {
		return flate.NewWriter(out, level)
	})
	if err := zw.SetComment(zr.Comment); err != nil {
		return fail(err)
	}
	method := zip.Deflate
	if level == 0 {
		method = zip.Store
	}
	bufSize := o.BufferSize
	if bufSize <= 0 {
		bufSize = 1 << 20
	}
	buf := make([]byte, bufSize)
	stopped := func() bool { return o.Stop != nil && o.Stop() }

	out := make([]outEntry, 0, lay.Total)
	var newFiles, newBytes int64
	writeNew := func(i int) error {
		e, werr := writeAppendedEntry(zw, items[i], method, buf, o.Stop, func(n int64) {
			newBytes += n
			if o.Progress != nil {
				o.Progress(newFiles, newBytes)
			}
		})
		if werr != nil {
			return werr
		}
		newFiles++
		out = append(out, e)
		if o.Progress != nil {
			o.Progress(newFiles, newBytes)
		}
		return nil
	}

	for i, f := range zr.File {
		if stopped() {
			return fail(ErrStopped)
		}
		if lay.drop[i] {
			continue
		}
		if itemAt, replaced := lay.replaceAt[i]; replaced {
			if err := writeNew(itemAt); err != nil {
				return fail(err)
			}
			continue
		}
		if err := zw.Copy(f); err != nil {
			return fail(fmt.Errorf("copying the entry %q: %w", f.Name, err))
		}
		out = append(out, outEntry{name: f.Name, orig: f})
	}
	for _, i := range lay.tail {
		if stopped() {
			return fail(ErrStopped)
		}
		if err := writeNew(i); err != nil {
			return fail(err)
		}
	}
	if err := zw.Close(); err != nil {
		return fail(err)
	}
	if stopped() {
		return fail(ErrStopped)
	}
	if err := pf.SyncAndClose(time.Time{}); err != nil {
		return fail(err) // SyncAndClose has aborted the partial already; Abort is idempotent
	}
	if err := verifyAppended(pf.PartialPath(), out, o.Stop); err != nil {
		return fail(err)
	}
	closeReader()
	if st, serr := os.Stat(zipPath); serr != nil {
		return fail(serr)
	} else if st.Size() != zst.Size() || !st.ModTime().Equal(zst.ModTime()) {
		return fail(ErrChangedDuringAppend)
	}
	commit := o.Commit
	if commit == nil {
		commit = func(p *fsx.PartialFile) error { return p.ReplaceOriginal(time.Time{}) }
	}
	if err := commit(pf); err != nil {
		return fail(err)
	}
	res := AppendResult{AppendPlan: lay.AppendPlan, Path: zipPath}
	if st, serr := os.Stat(zipPath); serr == nil {
		res.Size = st.Size()
	}
	res.AddedBytes = newBytes
	return res, nil
}

// writeAppendedEntry writes one new file into zw and reports what it read, so
// the read-back can hold the zip to it. A file that is not the size it had when
// it was opened changed while it was read, and is refused.
func writeAppendedEntry(zw *zip.Writer, it AppendItem, method uint16, buf []byte, stop func() bool, progress func(n int64)) (outEntry, error) {
	f, err := os.Open(it.Path)
	if err != nil {
		return outEntry{}, err
	}
	defer f.Close()
	st, err := f.Stat()
	if err != nil {
		return outEntry{}, err
	}
	if !st.Mode().IsRegular() {
		return outEntry{}, fmt.Errorf("%s is not a regular file", it.Path)
	}
	h := &zip.FileHeader{Name: it.Name, Method: method, Modified: st.ModTime()}
	h.UncompressedSize64 = uint64(st.Size())
	fw, err := zw.CreateHeader(h)
	if err != nil {
		return outEntry{}, err
	}
	crc := crc32.NewIEEE()
	var n int64
	for {
		if stop != nil && stop() {
			return outEntry{}, ErrStopped
		}
		k, rerr := f.Read(buf)
		if k > 0 {
			if _, werr := fw.Write(buf[:k]); werr != nil {
				return outEntry{}, werr
			}
			_, _ = crc.Write(buf[:k])
			n += int64(k)
			if progress != nil {
				progress(int64(k))
			}
		}
		if rerr == io.EOF {
			break
		}
		if rerr != nil {
			return outEntry{}, rerr
		}
	}
	if n != st.Size() {
		return outEntry{}, fmt.Errorf("%s changed while it was being read (%d bytes read, %d when it was opened)", it.Path, n, st.Size())
	}
	return outEntry{name: it.Name, crc: crc.Sum32(), size: n}, nil
}

// verifyAppended reads the finished partial back. Its entries must be the planned
// ones in the planned order; an old entry must carry the header and the stored
// bytes it had; a new entry must decode to the bytes that were read from its
// file and match their checksum.
func verifyAppended(path string, want []outEntry, stop func() bool) error {
	zr, err := openZipForAppend(path)
	if err != nil {
		return fmt.Errorf("%w: %v", ErrVerify, err)
	}
	defer zr.Close()
	if len(zr.File) != len(want) {
		return fmt.Errorf("%w: the new zip holds %d entries, %d were planned", ErrVerify, len(zr.File), len(want))
	}
	bufA := make([]byte, 256<<10)
	bufB := make([]byte, 256<<10)
	for i, w := range want {
		if stop != nil && stop() {
			return ErrStopped
		}
		f := zr.File[i]
		if f.Name != w.name {
			return fmt.Errorf("%w: entry %d is %q, %q was planned", ErrVerify, i+1, f.Name, w.name)
		}
		if w.orig != nil {
			o := w.orig
			if f.Method != o.Method || f.CRC32 != o.CRC32 || f.CompressedSize64 != o.CompressedSize64 || f.UncompressedSize64 != o.UncompressedSize64 {
				return fmt.Errorf("%w: the header of the copied entry %q changed", ErrVerify, w.name)
			}
			ra, aerr := o.OpenRaw()
			if aerr != nil {
				return aerr
			}
			rb, berr := f.OpenRaw()
			if berr != nil {
				return fmt.Errorf("%w: %v", ErrVerify, berr)
			}
			same, cerr := sameStream(ra, rb, bufA, bufB, stop)
			if cerr != nil {
				return cerr
			}
			if !same {
				return fmt.Errorf("%w: the stored bytes of the copied entry %q differ from the original", ErrVerify, w.name)
			}
			continue
		}
		if f.CRC32 != w.crc || f.UncompressedSize64 != uint64(w.size) {
			return fmt.Errorf("%w: the new entry %q does not carry the checksum or size of the file read", ErrVerify, w.name)
		}
		rc, oerr := f.Open()
		if oerr != nil {
			return fmt.Errorf("%w: %v", ErrVerify, oerr)
		}
		var got int64
		for {
			if stop != nil && stop() {
				rc.Close()
				return ErrStopped
			}
			k, rerr := rc.Read(bufA)
			got += int64(k)
			if rerr == io.EOF {
				break
			}
			if rerr != nil {
				rc.Close()
				if isZipReadCorrupt(rerr) {
					return fmt.Errorf("%w: the new entry %q does not match its checksum", ErrVerify, w.name)
				}
				return rerr
			}
		}
		rc.Close()
		if got != w.size {
			return fmt.Errorf("%w: the new entry %q decoded to %d bytes, %d were written", ErrVerify, w.name, got, w.size)
		}
	}
	return nil
}

// sameStream reports whether two readers deliver the same bytes.
func sameStream(a, b io.Reader, bufA, bufB []byte, stop func() bool) (bool, error) {
	for {
		if stop != nil && stop() {
			return false, ErrStopped
		}
		na, ea := io.ReadFull(a, bufA)
		nb, eb := io.ReadFull(b, bufB)
		if na != nb || !bytes.Equal(bufA[:na], bufB[:nb]) {
			return false, nil
		}
		aDone := ea == io.EOF || ea == io.ErrUnexpectedEOF
		bDone := eb == io.EOF || eb == io.ErrUnexpectedEOF
		if ea != nil && !aDone {
			return false, ea
		}
		if eb != nil && !bDone {
			return false, eb
		}
		if aDone || bDone {
			return aDone == bDone, nil
		}
	}
}
