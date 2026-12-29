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

// Appending files and folder entries to a zip that already exists (FILEDO-0360,
// FILEDO-0507).
//
// The zip is never edited in place. A new zip is written beside it under a
// partial name: every entry already in the zip is copied as it is stored (the
// compressed bytes, the header, the checksum are not touched), the new files
// follow in the order they were given, the result is read back and compared with
// what was planned, and only then does it take the place of the old zip. A stop,
// a failure or a crash leaves the old zip exactly as it was.

// AppendItem is one file, folder, entry from another zip, or byte stream to add to a zip.
type AppendItem struct {
	Name string // the entry name, as EntryName returned it
	Path string // the file or folder on disk (empty when From or Reader is set)
	// Dir adds a folder entry, so an empty folder survives. A folder the zip
	// already holds is merged into: no second entry is written for it.
	Dir bool
	// From copies an entry directly from another open zip without extracting
	// to disk, keeping its stored data, compression method and modification time.
	From *zip.File
	// Reader streams a new file entry directly into the archive without a
	// source file on disk (empty Path and nil From). It is read once by Append
	// and never by PlanAppend.
	Reader io.Reader
	// ModTime sets the modification time of a Reader entry; zero uses time.Now().
	ModTime time.Time
}

// AppendOptions tunes Append and PlanAppend.
type AppendOptions struct {
	// Replace lets a new file take the place of an entry of the same name. The
	// new entry stays where the old one stood. Without it, a name already in the
	// zip is refused and nothing is written.
	Replace bool
	// Create makes a new zip when there is none at the path.
	Create bool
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
	AddedDirs  []string // folder names new to the zip, without the trailing slash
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
// trailing slash) is refused: a folder item says so by AppendItem.Dir.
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
		sources := 0
		if it.Path != "" {
			sources++
		}
		if it.From != nil {
			sources++
		}
		if it.Reader != nil {
			sources++
		}
		if it.Name == "" || sources != 1 {
			return nil, errors.New("an entry needs a name and exactly one source")
		}
		if it.Dir && it.Reader != nil {
			return nil, errors.New("a folder entry cannot be read from a stream")
		}
		key := foldName(it.Name)
		if it.Dir {
			for p := key; p != ""; p = parentOf(p) {
				if other, ok := newFile[p]; ok {
					return nil, refusef("%q cannot be added: %q is a file being added in the same run", it.Name, other)
				}
				if idx, ok := fileAt[p]; ok {
					return nil, refusef("%q cannot be added: %q is a file in the zip, not a folder", it.Name, files[idx[0]].Name)
				}
			}
			if !dirs[key] && !newDirs[key] {
				lay.tail = append(lay.tail, i)
				lay.AddedDirs = append(lay.AddedDirs, it.Name)
			}
			for p := key; p != ""; p = parentOf(p) {
				newDirs[p] = true
			}
			continue
		}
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

// openZipForAppend returns nil without an error for a zip that create lets be new.
func openZipForAppend(path string, create bool) (*zip.ReadCloser, error) {
	zr, err := zip.OpenReader(path)
	if create && errors.Is(err, os.ErrNotExist) {
		return nil, nil
	}
	if err != nil && !errors.Is(err, zip.ErrInsecurePath) {
		return nil, err
	}
	return zr, nil
}

// PlanAppend reads the zip and says what Append would do, writing nothing. The
// size of each file to add is read from disk; a file that cannot be read is
// reported here, before anything is written.
func PlanAppend(zipPath string, items []AppendItem, o AppendOptions) (AppendPlan, error) {
	zr, err := openZipForAppend(zipPath, o.Create)
	if err != nil {
		return AppendPlan{}, err
	}
	var old []*zip.File
	if zr != nil {
		defer zr.Close()
		old = zr.File
	}
	lay, err := planAppend(old, items, o.Replace)
	if err != nil {
		return AppendPlan{}, err
	}
	for _, it := range items {
		if it.Reader != nil {
			continue
		}
		if it.From != nil {
			if !it.Dir {
				lay.AddedBytes += int64(it.From.UncompressedSize64)
			}
			continue
		}
		st, serr := os.Stat(it.Path)
		if serr != nil {
			return AppendPlan{}, serr
		}
		if it.Dir {
			if !st.IsDir() {
				return AppendPlan{}, fmt.Errorf("%s is not a folder", it.Path)
			}
			continue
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
// zip must exist and be readable as a zip, unless o.Create allows a new one; its
// comment is kept.
func Append(zipPath string, items []AppendItem, o AppendOptions) (AppendResult, error) {
	if o.Level > 9 {
		return AppendResult{}, fmt.Errorf("zip level %d is outside 0-9", o.Level)
	}
	level := o.Level
	if level < 0 {
		level = 6
	}
	zst, err := os.Stat(zipPath)
	fresh := o.Create && errors.Is(err, os.ErrNotExist)
	if err != nil && !fresh {
		return AppendResult{}, err
	}
	if !fresh && !zst.Mode().IsRegular() {
		return AppendResult{}, fmt.Errorf("%s is not a regular file", zipPath)
	}
	for _, it := range items {
		if it.From != nil || it.Reader != nil {
			continue
		}
		if same, serr := fsx.SameFile(zipPath, it.Path); serr == nil && same {
			return AppendResult{}, refusef("%s is the zip itself and cannot be added to it", it.Path)
		}
	}
	zr, err := openZipForAppend(zipPath, fresh)
	if err != nil {
		return AppendResult{}, err
	}
	zrClosed := zr == nil
	if zr == nil {
		zr = &zip.ReadCloser{}
	}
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
			return AppendResult{}, refusef("%s is left over from an earlier run and is in the way; remove it and run again", fsx.PartialName(zipPath))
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
		if !items[i].Dir {
			newFiles++
		}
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
	if fresh {
		// The commit below refuses a zip that somebody else made meanwhile.
	} else if st, serr := os.Stat(zipPath); serr != nil {
		return fail(serr)
	} else if st.Size() != zst.Size() || !st.ModTime().Equal(zst.ModTime()) {
		return fail(ErrChangedDuringAppend)
	}
	commit := o.Commit
	if commit == nil {
		commit = func(p *fsx.PartialFile) error {
			if fresh {
				return p.Commit(time.Time{}, false)
			}
			return p.ReplaceOriginal(time.Time{})
		}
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
	if it.From != nil {
		wantName := it.Name
		if it.Dir {
			wantName += "/"
		}
		if it.From.Name == wantName {
			if err := zw.Copy(it.From); err != nil {
				return outEntry{}, fmt.Errorf("copying the entry %q: %w", it.From.Name, err)
			}
		} else {
			h := it.From.FileHeader
			h.Name = wantName
			h.Flags &^= 0x8 // CreateRaw writes CRC/sizes in the local header rather than a trailing data descriptor
			fw, err := zw.CreateRaw(&h)
			if err != nil {
				return outEntry{}, err
			}
			ra, err := it.From.OpenRaw()
			if err != nil {
				return outEntry{}, err
			}
			for {
				if stop != nil && stop() {
					return outEntry{}, ErrStopped
				}
				k, rerr := ra.Read(buf)
				if k > 0 {
					if _, werr := fw.Write(buf[:k]); werr != nil {
						return outEntry{}, werr
					}
				}
				if rerr == io.EOF {
					break
				}
				if rerr != nil {
					return outEntry{}, rerr
				}
			}
		}
		if !it.Dir && progress != nil {
			progress(int64(it.From.UncompressedSize64))
		}
		return outEntry{name: wantName, orig: it.From}, nil
	}
	if it.Reader != nil {
		mod := it.ModTime
		if mod.IsZero() {
			mod = time.Now()
		}
		h := entryHeader(it.Name, method, mod, 0)
		fw, err := zw.CreateHeader(h)
		if err != nil {
			return outEntry{}, err
		}
		crc, n, err := copyAppendedStream(fw, it.Reader, buf, stop, progress)
		if err != nil {
			return outEntry{}, err
		}
		return outEntry{name: it.Name, crc: crc, size: n}, nil
	}
	if it.Dir {
		st, err := os.Stat(it.Path)
		if err != nil {
			return outEntry{}, err
		}
		h := entryHeader(it.Name+"/", zip.Store, fsx.ModTimeOf(st), fsx.AttrsOf(st))
		if _, err := zw.CreateHeader(h); err != nil {
			return outEntry{}, err
		}
		return outEntry{name: h.Name}, nil
	}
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
	h := entryHeader(it.Name, method, fsx.ModTimeOf(st), fsx.AttrsOf(st))
	h.UncompressedSize64 = uint64(st.Size())
	fw, err := zw.CreateHeader(h)
	if err != nil {
		return outEntry{}, err
	}
	crc, n, err := copyAppendedStream(fw, f, buf, stop, progress)
	if err != nil {
		return outEntry{}, err
	}
	if n != st.Size() {
		return outEntry{}, fmt.Errorf("%s changed while it was being read (%d bytes read, %d when it was opened)", it.Path, n, st.Size())
	}
	return outEntry{name: it.Name, crc: crc, size: n}, nil
}

// copyAppendedStream copies r into fw while computing its IEEE CRC-32 and byte
// count, stopping cleanly when stop returns true.
func copyAppendedStream(fw io.Writer, r io.Reader, buf []byte, stop func() bool, progress func(n int64)) (uint32, int64, error) {
	crc := crc32.NewIEEE()
	var n int64
	for {
		if stop != nil && stop() {
			return 0, 0, ErrStopped
		}
		k, rerr := r.Read(buf)
		if k > 0 {
			if _, werr := fw.Write(buf[:k]); werr != nil {
				return 0, 0, werr
			}
			_, _ = crc.Write(buf[:k])
			n += int64(k)
			if progress != nil {
				progress(int64(k))
			}
		}
		if rerr == io.EOF {
			return crc.Sum32(), n, nil
		}
		if rerr != nil {
			return 0, 0, rerr
		}
	}
}

// verifyAppended reads the finished partial back. Its entries must be the planned
// ones in the planned order; an old entry must carry the header and the stored
// bytes it had; a new entry must decode to the bytes that were read from its
// file and match their checksum.
func verifyAppended(path string, want []outEntry, stop func() bool) error {
	zr, err := openZipForAppend(path, false)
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
