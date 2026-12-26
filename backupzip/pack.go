package backupzip

import (
	"archive/zip"
	"bytes"
	"compress/flate"
	"crypto/sha256"
	"encoding/binary"
	"errors"
	"fmt"
	"hash/crc32"
	"io"
	"os"
	"strings"
	"sync"
	"sync/atomic"
	"time"
	"unicode/utf8"

	"filedo/callstat"
	"filedo/fsx"
)

// CommentPrefix opens the zip comment a backup writes. What follows it is the
// source folder's name and nothing else: never its path, because a plain zip
// that carries the machine's folder structure hands it to whoever receives the
// file (SP-0198 D5). Restore reads the name back as its default folder name.
const CommentPrefix = "FileDO backup of: "

// CommentIncludeRootLine is the optional second line of a backup zip comment
// written when PackOptions.IncludeRoot prefixes every entry with <name>/.
// Restore reads it to strip that single top-level prefix without touching
// genuine nested folders of the same name.
const CommentIncludeRootLine = "include-root"

// ParseComment reads the folder name a backup recorded in its comment and
// whether the archive was packed with IncludeRoot. It returns ("", false)
// when the comment is not one FileDO wrote or the name is not a plain folder
// name (a foreign zip, or a crafted one: the name never becomes a path).
func ParseComment(comment string) (name string, includeRoot bool) {
	if !strings.HasPrefix(comment, CommentPrefix) {
		return "", false
	}
	rest := strings.TrimPrefix(comment, CommentPrefix)
	first, second, hasSecond := strings.Cut(rest, "\n")
	name = strings.TrimSpace(strings.TrimSuffix(first, "\r"))
	if checkComponent(name) != nil {
		return "", false
	}
	if hasSecond {
		flag := strings.TrimSpace(strings.TrimSuffix(second, "\r"))
		if flag != "" {
			if !strings.EqualFold(flag, CommentIncludeRootLine) {
				return "", false
			}
			includeRoot = true
		}
	}
	return name, includeRoot
}

// SourceName reads the folder name a backup recorded in its comment, or ""
// when the comment is not one FileDO wrote or the name is not a plain folder
// name (a foreign zip, or a crafted one: the name never becomes a path).
func SourceName(comment string) string {
	name, _ := ParseComment(comment)
	return name
}

// PackOptions tunes Pack.
type PackOptions struct {
	Level int    // 0 = store, 1-9 = deflate
	Name  string // the source folder's name, recorded in the comment
	Stop  func() bool
	Open  func(Entry) (io.ReadCloser, error) // nil opens Entry.Path
	// Progress is told the files and bytes packed so far, after each buffer.
	Progress func(files, bytes int64)
	// Keep leaves the finished zip under its partial name (dst +
	// fsx.PartialSuffix) instead of renaming it into place, and returns that
	// path: the intermediate zip of a sealed backup never carries a final
	// name, so nothing that looks like a finished backup is left in clear if
	// the seal does not finish (FDSEC-BEHAVIOUR 1.9 section 21).
	Keep bool
	// RegisterCleanup registers a forced-exit cleanup after the partial has
	// been created exclusively. The returned function unregisters it.
	RegisterCleanup func(func()) func()
	// Workers bounds parallel CPU compression workers (> 1 enables pipelined pack).
	Workers int
	// ReadWorkers bounds concurrent source file reads during pipelined pack (defaults to Workers).
	ReadWorkers int
	// MaxParallelFileSize bounds entry size eligible for batched parallel compression (0 keeps default 4 MiB).
	MaxParallelFileSize int64
	// MaxInFlightBytes bounds total uncompressed bytes in flight during parallel pack (0 keeps default 32 MiB).
	MaxInFlightBytes int64
	// BufferSize sizes the sequential streaming copy buffer (0 keeps default 1 MiB).
	BufferSize int
	// OnFlushed, when set, runs after the zip partial is flushed and closed and before
	// committing to the final name, receiving the partial path, SHA-256 digest, and size.
	OnFlushed func(partialPath string, sha256Sum [32]byte, size int64) error
	// PriorZipPath is an existing readable partial zip from an interrupted pack
	// whose unchanged entries may be copied directly without re-compression.
	PriorZipPath string
	// ReuseEntry returns true when rel in PriorZipPath is still valid for the
	// current source file.
	ReuseEntry func(rel string) bool
	// KeepPartialOnStop finalizes and preserves the partial zip on stop/error
	// when at least one file has already been written.
	KeepPartialOnStop bool
	// OnEntryPacked is called after each file entry is written (fresh or reused).
	OnEntryPacked func(e Entry)
	// OnEntryResumed is called when an entry is copied unchanged from PriorZipPath.
	OnEntryResumed func(e Entry)
	// IncludeRoot prefixes every archive entry with Name + "/" and writes an
	// explicit Name + "/" directory entry first, recording CommentIncludeRootLine
	// in the zip comment so restore avoids a doubled <Name>/<Name> folder.
	IncludeRoot bool
	// RootModTime is the modification time stored on the top-level Name + "/"
	// directory entry when IncludeRoot is set.
	RootModTime time.Time
	// LeaveOut reads every file whole before its entry is written and, for a
	// file that is busy or changes while it is read, tries once more after
	// RetryDelay and then leaves it out (PackResult.LeftOut) instead of failing
	// the pack; a file gone by then is dropped (PackResult.Gone). Any other read
	// error still fails the pack (CLI-EVENT-STREAM 0.21 item P).
	LeaveOut bool
	// RetryDelay is the pause before the second try under LeaveOut (0 = 1 s).
	RetryDelay time.Duration
}

type countHashWriter struct {
	w io.Writer
	h io.Writer
	n *int64
}

func (c *countHashWriter) Write(p []byte) (int, error) {
	nw, err := c.w.Write(p)
	if nw > 0 {
		_, _ = c.h.Write(p[:nw])
		*c.n += int64(nw)
	}
	return nw, err
}

// PackResult is what Pack wrote.
type PackResult struct {
	Path         string // the final zip, or its partial name under Keep
	PartialPath  string // non-empty when an interrupted partial zip was preserved
	Size         int64
	Files        int64
	Bytes        int64
	ResumedFiles int64
	// LeftOut lists, in pack order, the files LeaveOut could not read whole.
	LeftOut []LeftOut
	// Gone lists the Rel of each file removed between the walk and its read.
	Gone []string
}

// Pack writes the entries of w into a zip at dst. The zip is written under
// dst + fsx.PartialSuffix and renamed into place only when it is complete and
// flushed, and never over an existing file: a stop, a failure or a crash leaves
// nothing under the final name (spec 3.7). A stop ends with ErrStopped and the
// partial file removed.
func Pack(dst string, w Walked, o PackOptions) (PackResult, error) {
	if o.Level < 0 || o.Level > 9 {
		return PackResult{}, fmt.Errorf("zip level %d is outside 0-9", o.Level)
	}
	rootPrefix := ""
	if o.IncludeRoot && o.Name != "" {
		if err := checkComponent(o.Name); err != nil {
			return PackResult{}, fmt.Errorf("backupzip: invalid root prefix %q: %w", o.Name, err)
		}
		rootPrefix = o.Name + "/"
	}
	// Under Keep the zip never takes the name dst - it stays under its partial
	// name, created exclusively below - so a file already at dst (a plain backup
	// of the same minute) is no obstacle; the caller checks dst itself when it
	// will commit the zip there (keep-zip).
	if !o.Keep {
		if _, err := os.Lstat(dst); err == nil {
			return PackResult{}, fmt.Errorf("%s already exists; a backup never replaces a file - name another destination: %w", dst, fsx.ErrDestinationExists)
		} else if !errors.Is(err, os.ErrNotExist) {
			return PackResult{}, err
		}
	}
	open := o.Open
	if open == nil {
		open = func(e Entry) (io.ReadCloser, error) { return os.Open(e.Path) }
	}
	pf, err := fsx.CreatePartialExclusive(dst)
	if err != nil {
		return PackResult{}, err
	}
	if o.RegisterCleanup != nil {
		unregister := o.RegisterCleanup(func() { pf.Abort() })
		defer unregister()
	}
	partial := fsx.PartialName(dst)
	res := PackResult{Path: dst}
	var zw *zip.Writer
	var priorZR *zip.ReadCloser
	var priorEntries map[string]*zip.File
	if o.PriorZipPath != "" && o.ReuseEntry != nil {
		if zr, zerr := zip.OpenReader(o.PriorZipPath); zerr == nil {
			priorZR = zr
			priorEntries = make(map[string]*zip.File, len(zr.File))
			for _, f := range zr.File {
				if !f.FileInfo().IsDir() {
					priorEntries[f.Name] = f
				}
			}
			defer priorZR.Close()
		}
	}
	fail := func(err error) (PackResult, error) {
		if o.KeepPartialOnStop && res.Files > 0 && zw != nil {
			if cerr := zw.Close(); cerr == nil {
				_ = callstat.Sync("flush.file", pf.File)
				if st, serr := pf.File.Stat(); serr == nil {
					res.Size = st.Size()
				}
				if pf.File.Close() == nil {
					res.Path = partial
					res.PartialPath = partial
					return res, err
				}
			}
		}
		pf.Abort()
		return PackResult{}, err
	}

	var zipSink io.Writer = pf.File
	var outHasher interface {
		io.Writer
		Sum([]byte) []byte
	}
	var writtenBytes int64
	if o.OnFlushed != nil {
		h := sha256.New()
		outHasher = h
		zipSink = &countHashWriter{w: pf.File, h: h, n: &writtenBytes}
	}
	zw = zip.NewWriter(zipSink)
	level := o.Level
	zw.RegisterCompressor(zip.Deflate, func(out io.Writer) (io.WriteCloser, error) {
		return flate.NewWriter(out, level)
	})
	comment := CommentPrefix + o.Name
	if rootPrefix != "" {
		comment += "\n" + CommentIncludeRootLine
	}
	if err := zw.SetComment(comment); err != nil {
		return fail(err)
	}
	if rootPrefix != "" {
		h := entryHeader(rootPrefix, zip.Store, o.RootModTime, 0)
		if _, err := zw.CreateHeader(h); err != nil {
			return fail(err)
		}
	}
	method := zip.Deflate
	if o.Level == 0 {
		method = zip.Store
	}
	bufSize := o.BufferSize
	if bufSize <= 0 {
		bufSize = 1 << 20
	}
	buf := make([]byte, bufSize)
	maxParFile := o.MaxParallelFileSize
	if maxParFile <= 0 {
		maxParFile = maxPackParallelFileSize
	}
	zipEntryName := func(rel string) string {
		if rootPrefix == "" {
			return rel
		}
		return rootPrefix + rel
	}
	canReuse := func(e Entry) (*zip.File, bool) {
		if e.Dir || len(priorEntries) == 0 || o.ReuseEntry == nil {
			return nil, false
		}
		zf, ok := priorEntries[zipEntryName(e.Rel)]
		if !ok || !o.ReuseEntry(e.Rel) || !priorEntryFits(zf, e) {
			return nil, false
		}
		return zf, true
	}
	writeLeaveOutEntry := func(e Entry) error {
		a, err := acquireEntry(e, o, false, o.Stop)
		if err != nil {
			return err
		}
		switch {
		case a.gone:
			res.Gone = append(res.Gone, e.Rel)
			return nil
		case a.reason != "":
			res.LeftOut = append(res.LeftOut, LeftOut{Rel: e.Rel, Path: e.Path, Reason: a.reason})
			return nil
		}
		defer a.close()
		fe := a.e
		h := entryHeader(zipEntryName(fe.Rel), method, fe.ModTime, fe.Attrs)
		h.UncompressedSize64 = uint64(fe.Size)
		fw, err := zw.CreateHeader(h)
		if err != nil {
			return err
		}
		var src io.Reader = a.rc
		if a.rc == nil {
			src = bytes.NewReader(a.data)
		}
		if err := copyEntryFrom(fw, src, fe, buf, o, &res); err != nil {
			return err
		}
		res.Files++
		if o.OnEntryPacked != nil {
			o.OnEntryPacked(fe)
		}
		return nil
	}
	writeFreshEntry := func(e Entry) error {
		if o.LeaveOut {
			return writeLeaveOutEntry(e)
		}
		h := entryHeader(zipEntryName(e.Rel), method, e.ModTime, e.Attrs)
		h.UncompressedSize64 = uint64(e.Size)
		fw, err := zw.CreateHeader(h)
		if err != nil {
			return err
		}
		if err := copyEntry(fw, e, open, buf, o, &res); err != nil {
			return err
		}
		res.Files++
		if o.OnEntryPacked != nil {
			o.OnEntryPacked(e)
		}
		return nil
	}
	reuseFromPrior := func(e Entry, zf *zip.File) bool {
		if err := zw.Copy(zf); err != nil {
			return false
		}
		res.Files++
		res.ResumedFiles++
		res.Bytes += e.Size
		if o.Progress != nil {
			o.Progress(res.Files, res.Bytes)
		}
		if o.OnEntryResumed != nil {
			o.OnEntryResumed(e)
		}
		if o.OnEntryPacked != nil {
			o.OnEntryPacked(e)
		}
		return true
	}
	useParallel := o.Workers > 1 && (o.Level > 0 || o.ReadWorkers > 1)
	if !useParallel {
		for _, e := range w.Entries {
			if o.Stop != nil && o.Stop() {
				return fail(ErrStopped)
			}
			if e.Dir {
				h := entryHeader(zipEntryName(e.Rel)+"/", zip.Store, e.ModTime, e.Attrs)
				if _, err := zw.CreateHeader(h); err != nil {
					return fail(err)
				}
				continue
			}
			if zf, ok := canReuse(e); ok && reuseFromPrior(e, zf) {
				continue
			}
			if err := writeFreshEntry(e); err != nil {
				return fail(err)
			}
		}
	} else {
		isBatchEligible := func(e Entry) bool {
			if _, ok := canReuse(e); ok {
				return false
			}
			return !e.Dir && e.Size > 0 && e.Size <= maxParFile
		}
		for i := 0; i < len(w.Entries); {
			if o.Stop != nil && o.Stop() {
				return fail(ErrStopped)
			}
			if !isBatchEligible(w.Entries[i]) {
				e := w.Entries[i]
				if e.Dir {
					h := entryHeader(zipEntryName(e.Rel)+"/", zip.Store, e.ModTime, e.Attrs)
					if _, err := zw.CreateHeader(h); err != nil {
						return fail(err)
					}
					i++
					continue
				}
				if zf, ok := canReuse(e); ok && reuseFromPrior(e, zf) {
					i++
					continue
				}
				if err := writeFreshEntry(e); err != nil {
					return fail(err)
				}
				i++
				continue
			}

			end := i + 1
			for end < len(w.Entries) && isBatchEligible(w.Entries[end]) {
				end++
			}
			if err := packSmallBatchParallel(zw, w.Entries[i:end], open, o, buf, &res); err != nil {
				return fail(err)
			}
			i = end
		}
	}
	if err := zw.Close(); err != nil {
		return fail(err)
	}
	if o.Stop != nil && o.Stop() {
		return fail(ErrStopped)
	}
	if o.OnFlushed != nil {
		if err := pf.SyncAndClose(time.Time{}); err != nil {
			return PackResult{}, err
		}
		var sum [sha256.Size]byte
		copy(sum[:], outHasher.Sum(nil))
		if err := o.OnFlushed(pf.PartialPath(), sum, writtenBytes); err != nil {
			pf.Abort()
			return PackResult{}, err
		}
		if o.Keep {
			res.Path, res.Size = partial, writtenBytes
			return res, nil
		}
	}
	if o.Keep {
		if err := callstat.Sync("flush.file", pf.File); err != nil {
			return fail(err)
		}
		st, err := pf.File.Stat()
		if err != nil {
			return fail(err)
		}
		if err := pf.File.Close(); err != nil {
			os.Remove(partial)
			return PackResult{}, err
		}
		res.Path, res.Size = partial, st.Size()
		return res, nil
	}
	if err := pf.Commit(time.Time{}, false); err != nil {
		return PackResult{}, err
	}
	if st, err := os.Stat(dst); err == nil {
		res.Size = st.Size()
	}
	return res, nil
}

const (
	maxPackParallelFileSize = 4 << 20
	maxPackInFlightBytes    = 32 << 20
)

var (
	zipMinModTime = time.Date(1980, 1, 1, 0, 0, 0, 0, time.UTC)
	zipMaxModTime = time.Date(2106, 2, 7, 6, 28, 15, 0, time.UTC)
)

// clampZipModTime bounds a modification time to the range representable by
// both MS-DOS date/time and the 32-bit Info-ZIP Extended Timestamp (0x5455).
// entryHeader keeps the exact time outside it.
// Without clamping, pre-1980 dates wrap uint32 Unix seconds into the future.
func clampZipModTime(t time.Time) time.Time {
	if t.IsZero() {
		return t
	}
	if t.Year() < 1980 {
		return zipMinModTime
	}
	if t.Unix() > 0xffffffff {
		return zipMaxModTime
	}
	return t
}

func prepareRawZipHeader(h *zip.FileHeader) {
	requireUTF8 := false
	for i := 0; i < len(h.Name); i++ {
		if h.Name[i] >= 0x80 {
			requireUTF8 = true
			break
		}
	}
	if requireUTF8 && utf8.ValidString(h.Name) {
		h.Flags |= 0x800
	}
	h.CreatorVersion = h.CreatorVersion&0xff00 | 20
	h.ReaderVersion = 20

	if !h.Modified.IsZero() {
		mod := clampZipModTime(h.Modified)
		y, m, d := mod.Date()
		hr, min, sec := mod.Clock()
		h.ModifiedDate = uint16((y-1980)<<9 | int(m)<<5 | d)
		h.ModifiedTime = uint16(hr<<11 | min<<5 | sec/2)

		var mbuf [9]byte
		binary.LittleEndian.PutUint16(mbuf[0:2], 0x5455) // Info-ZIP Extended Timestamp
		binary.LittleEndian.PutUint16(mbuf[2:4], 5)
		mbuf[4] = 1
		binary.LittleEndian.PutUint32(mbuf[5:9], uint32(mod.Unix()))
		h.Extra = append(h.Extra, mbuf[:]...)
	}
}

func readEntryExactBounded(e Entry, open func(Entry) (io.ReadCloser, error), stop func() bool) ([]byte, error) {
	f, err := open(e)
	if err != nil {
		return nil, err
	}
	defer f.Close()

	buf := make([]byte, e.Size+1)
	var n int64
	for {
		if stop != nil && stop() {
			return nil, ErrStopped
		}
		if n >= int64(len(buf)) {
			return nil, &changedError{e.Path, fmt.Sprintf("%s grew while it was being packed; run the backup again when nothing writes to it", e.Path)}
		}
		k, rerr := f.Read(buf[n:])
		if k > 0 {
			n += int64(k)
			if n > e.Size {
				return nil, &changedError{e.Path, fmt.Sprintf("%s grew while it was being packed; run the backup again when nothing writes to it", e.Path)}
			}
		}
		if rerr == io.EOF {
			break
		}
		if rerr != nil {
			return nil, rerr
		}
	}
	if n != e.Size {
		return nil, &changedError{e.Path, fmt.Sprintf("%s shrank while it was being packed; run the backup again when nothing writes to it", e.Path)}
	}
	return buf[:n], nil
}

func packSmallBatchParallel(zw *zip.Writer, batch []Entry, open func(Entry) (io.ReadCloser, error), o PackOptions, copyBuf []byte, res *PackResult) error {
	if len(batch) == 0 {
		return nil
	}
	workers := o.Workers
	if workers > len(batch) {
		workers = len(batch)
	}
	readLimit := o.ReadWorkers
	if readLimit <= 0 {
		readLimit = workers
	}
	if readLimit > workers {
		readLimit = workers
	}
	maxWindow := workers * 2
	if maxWindow < 2 {
		maxWindow = 2
	}

	type packSlot struct {
		ready  chan struct{}
		data   []byte
		crc    uint32
		err    error
		e      Entry  // the entry as read: its size and time now (LeaveOut)
		gone   bool   // removed since the walk (LeaveOut)
		reason string // left out for this reason (LeaveOut)
	}
	slots := make([]packSlot, len(batch))
	for i := range slots {
		slots[i].ready = make(chan struct{})
		slots[i].e = batch[i]
	}

	readSem := make(chan struct{}, readLimit)
	workCh := make(chan int, maxWindow)
	var aborted atomic.Bool

	var wg sync.WaitGroup
	wg.Add(workers)
	for w := 0; w < workers; w++ {
		go func() {
			defer wg.Done()
			var compBuf bytes.Buffer
			var fw *flate.Writer
			if o.Level > 0 {
				fw, _ = flate.NewWriter(&compBuf, o.Level)
			}
			for j := range workCh {
				if aborted.Load() || (o.Stop != nil && o.Stop()) {
					slots[j].err = ErrStopped
					close(slots[j].ready)
					continue
				}
				e := batch[j]
				readSem <- struct{}{}
				stopRead := func() bool {
					return aborted.Load() || (o.Stop != nil && o.Stop())
				}
				var raw []byte
				var rerr error
				if o.LeaveOut {
					var a acquired
					if a, rerr = acquireEntry(e, o, true, stopRead); rerr == nil {
						raw = a.data
						slots[j].e = a.e
						slots[j].gone = a.gone
						slots[j].reason = a.reason
					}
				} else {
					raw, rerr = readEntryExactBounded(e, open, stopRead)
				}
				<-readSem
				if rerr != nil {
					slots[j].err = rerr
					close(slots[j].ready)
					continue
				}
				if slots[j].gone || slots[j].reason != "" {
					close(slots[j].ready)
					continue
				}
				if o.Level > 0 {
					compBuf.Reset()
					fw.Reset(&compBuf)
					if _, werr := fw.Write(raw); werr != nil {
						slots[j].err = werr
						close(slots[j].ready)
						continue
					}
					if cerr := fw.Close(); cerr != nil {
						slots[j].err = cerr
						close(slots[j].ready)
						continue
					}
					slots[j].crc = crc32.ChecksumIEEE(raw)
					slots[j].data = append([]byte(nil), compBuf.Bytes()...)
				} else {
					slots[j].data = raw
				}
				close(slots[j].ready)
			}
		}()
	}

	cleanupWorkers := func() {
		aborted.Store(true)
		close(workCh)
		wg.Wait()
	}

	rootPrefix := ""
	if o.IncludeRoot && o.Name != "" {
		rootPrefix = o.Name + "/"
	}
	submitIdx := 0
	writeIdx := 0
	var inFlightBytes int64
	workClosed := false
	maxInFlight := o.MaxInFlightBytes
	if maxInFlight <= 0 {
		maxInFlight = maxPackInFlightBytes
	}

	for writeIdx < len(batch) {
		for submitIdx < len(batch) && submitIdx-writeIdx < maxWindow &&
			(submitIdx == writeIdx || inFlightBytes+batch[submitIdx].Size <= maxInFlight) {
			inFlightBytes += batch[submitIdx].Size
			workCh <- submitIdx
			submitIdx++
		}
		if submitIdx == len(batch) && !workClosed {
			close(workCh)
			workClosed = true
		}

		slot := &slots[writeIdx]
		<-slot.ready
		inFlightBytes -= batch[writeIdx].Size
		e := slot.e

		if o.Stop != nil && o.Stop() {
			if !workClosed {
				cleanupWorkers()
			} else {
				aborted.Store(true)
				wg.Wait()
			}
			return ErrStopped
		}
		if slot.err != nil {
			if !workClosed {
				cleanupWorkers()
			} else {
				aborted.Store(true)
				wg.Wait()
			}
			return slot.err
		}
		if slot.gone {
			res.Gone = append(res.Gone, e.Rel)
			writeIdx++
			continue
		}
		if slot.reason != "" {
			res.LeftOut = append(res.LeftOut, LeftOut{Rel: e.Rel, Path: e.Path, Reason: slot.reason})
			writeIdx++
			continue
		}

		if o.Level > 0 {
			h := entryHeader(rootPrefix+e.Rel, zip.Deflate, e.ModTime, e.Attrs)
			h.CRC32 = slot.crc
			h.CompressedSize64 = uint64(len(slot.data))
			h.UncompressedSize64 = uint64(e.Size)
			prepareRawZipHeader(h)
			rw, werr := zw.CreateRaw(h)
			if werr != nil {
				if !workClosed {
					cleanupWorkers()
				} else {
					aborted.Store(true)
					wg.Wait()
				}
				return werr
			}
			if _, werr := rw.Write(slot.data); werr != nil {
				if !workClosed {
					cleanupWorkers()
				} else {
					aborted.Store(true)
					wg.Wait()
				}
				return werr
			}
		} else {
			h := entryHeader(rootPrefix+e.Rel, zip.Store, e.ModTime, e.Attrs)
			h.UncompressedSize64 = uint64(e.Size)
			w, werr := zw.CreateHeader(h)
			if werr != nil {
				if !workClosed {
					cleanupWorkers()
				} else {
					aborted.Store(true)
					wg.Wait()
				}
				return werr
			}
			if _, werr := io.CopyBuffer(w, bytes.NewReader(slot.data), copyBuf); werr != nil {
				if !workClosed {
					cleanupWorkers()
				} else {
					aborted.Store(true)
					wg.Wait()
				}
				return werr
			}
		}
		slot.data = nil
		res.Bytes += e.Size
		res.Files++
		if o.Progress != nil {
			o.Progress(res.Files, res.Bytes)
		}
		if o.OnEntryPacked != nil {
			o.OnEntryPacked(e)
		}
		writeIdx++
	}
	if !workClosed {
		close(workCh)
	}
	wg.Wait()
	return nil
}

func copyEntry(fw io.Writer, e Entry, open func(Entry) (io.ReadCloser, error), buf []byte, o PackOptions, res *PackResult) error {
	f, err := open(e)
	if err != nil {
		return err
	}
	defer f.Close()
	return copyEntryFrom(fw, f, e, buf, o, res)
}

// copyEntryFrom streams exactly e.Size bytes of f into the entry.
func copyEntryFrom(fw io.Writer, f io.Reader, e Entry, buf []byte, o PackOptions, res *PackResult) error {
	var n int64
	for {
		if o.Stop != nil && o.Stop() {
			return ErrStopped
		}
		k, rerr := f.Read(buf)
		if k > 0 {
			n += int64(k)
			// The zip's local header promised e.Size bytes; a file that grew
			// since the walk is cut there and reported, never written past.
			if n > e.Size {
				return &changedError{e.Path, fmt.Sprintf("%s grew while it was being packed; run the backup again when nothing writes to it", e.Path)}
			}
			if _, werr := fw.Write(buf[:k]); werr != nil {
				return werr
			}
			res.Bytes += int64(k)
			if o.Progress != nil {
				o.Progress(res.Files, res.Bytes)
			}
		}
		if rerr == io.EOF {
			break
		}
		if rerr != nil {
			return rerr
		}
	}
	if n != e.Size {
		return &changedError{e.Path, fmt.Sprintf("%s shrank while it was being packed; run the backup again when nothing writes to it", e.Path)}
	}
	return nil
}
