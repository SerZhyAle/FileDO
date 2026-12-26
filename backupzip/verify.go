package backupzip

import (
	"archive/zip"
	"compress/flate"
	"errors"
	"fmt"
	"io"
	"strings"
	"sync"
	"sync/atomic"
)

// ErrVerify is a zip that does not read back as what Pack just wrote: a
// central directory that cannot be read, a file count or a total size that
// differs from the packed one, or an entry whose bytes fail their checksum. An
// error of any other kind from Verify is the read itself failing and carries
// the operating system's own error, so a caller can tell a bad zip from a
// device that would not answer.
var ErrVerify = errors.New("backupzip: the zip does not read back as it was written")

// Verify reads the finished zip at path back in full: the central directory,
// the number of files and their total size against what Pack reported, and
// every file's bytes against its stored checksum (archive/zip checks the CRC
// when an entry is read to its end). It is what lets a caller treat the zip as
// a complete generation before it retires an older one. stop is polled between
// buffers; a stop ends with ErrStopped and nothing is changed - Verify reads
// and never writes.
func Verify(path string, files, bytes int64, stop func() bool) error {
	return VerifyParallel(path, files, bytes, 1, stop)
}

// VerifyParallel checks a zip archive's entries using up to workers concurrent readers.
func VerifyParallel(path string, files, bytes int64, workers int, stop func() bool) error {
	zr, err := zip.OpenReader(path)
	if err != nil {
		if errors.Is(err, zip.ErrFormat) || errors.Is(err, zip.ErrChecksum) {
			return fmt.Errorf("%w: %v", ErrVerify, err)
		}
		return err
	}
	defer zr.Close()

	var gotFiles, gotBytes int64
	var fileEntries []*zip.File
	for _, f := range zr.File {
		if strings.HasSuffix(f.Name, "/") {
			continue
		}
		gotFiles++
		gotBytes += int64(f.UncompressedSize64)
		fileEntries = append(fileEntries, f)
	}
	if gotFiles != files || gotBytes != bytes {
		return fmt.Errorf("%w: the zip holds %d files and %d bytes, the run packed %d files and %d bytes", ErrVerify, gotFiles, gotBytes, files, bytes)
	}

	verifyOne := func(f *zip.File, buf []byte, checkStop func() bool) error {
		rc, err := f.Open()
		if err != nil {
			if IsCorruptZip(err) {
				return fmt.Errorf("%w: %v", ErrVerify, err)
			}
			return err
		}
		defer rc.Close()
		for {
			if checkStop != nil && checkStop() {
				return ErrStopped
			}
			_, rerr := rc.Read(buf)
			if rerr == io.EOF {
				return nil
			}
			if rerr != nil {
				if isZipReadCorrupt(rerr) {
					return fmt.Errorf("%w: %v", ErrVerify, rerr)
				}
				return rerr
			}
		}
	}

	if workers <= 1 || len(fileEntries) <= 1 {
		buf := make([]byte, 256*1024)
		for _, f := range fileEntries {
			if stop != nil && stop() {
				return ErrStopped
			}
			if err := verifyOne(f, buf, stop); err != nil {
				return err
			}
		}
		return nil
	}

	if workers > len(fileEntries) {
		workers = len(fileEntries)
	}
	errs := make([]error, len(fileEntries))
	var next atomic.Int64
	var aborted atomic.Bool
	checkStop := func() bool {
		if aborted.Load() {
			return true
		}
		if stop != nil && stop() {
			aborted.Store(true)
			return true
		}
		return false
	}

	var wg sync.WaitGroup
	wg.Add(workers)
	for w := 0; w < workers; w++ {
		go func() {
			defer wg.Done()
			buf := make([]byte, 256*1024)
			for {
				if checkStop() {
					return
				}
				idx := int(next.Add(1) - 1)
				if idx >= len(fileEntries) {
					return
				}
				if err := verifyOne(fileEntries[idx], buf, checkStop); err != nil {
					errs[idx] = err
					aborted.Store(true)
					return
				}
			}
		}()
	}
	wg.Wait()

	if stop != nil && stop() {
		return ErrStopped
	}
	for _, e := range errs {
		if e != nil {
			return e
		}
	}
	return nil
}

// VerifyArchiveOptions tunes VerifyArchive.
type VerifyArchiveOptions struct {
	Stop func() bool
	// OnPlan is called once after the central directory and restore paths pass
	// screening, before any file bytes are read, with the total file count and
	// uncompressed bytes to verify.
	OnPlan   func(files int64, bytes uint64)
	Progress func(files, bytes int64)
	Workers  int
}

// VerifyArchiveResult is what VerifyArchive confirmed about a saved backup zip.
type VerifyArchiveResult struct {
	Files      int64
	Bytes      int64
	SourceName string
}

// VerifyArchive checks a saved backup zip on demand without unpacking any file
// or touching the archive: it reads the central directory, screens every entry
// name with ScreenEntries for unsafe restore paths, and reads every file's
// bytes to end-of-stream so archive/zip verifies its CRC32 and deflate stream.
//
// Corruption and unsafe-path findings are returned wrapped in ErrVerify,
// ErrChecksum, or ErrHostileEntry. Any OS or network read error is returned raw
// so the caller can keep "could not verify" distinct from "damaged". A stop
// ends with ErrStopped.
func VerifyArchive(path string, o VerifyArchiveOptions) (VerifyArchiveResult, error) {
	zr, err := zip.OpenReader(path)
	if err != nil && !errors.Is(err, zip.ErrInsecurePath) {
		if IsCorruptZip(err) {
			return VerifyArchiveResult{}, fmt.Errorf("%w: %v", ErrVerify, err)
		}
		return VerifyArchiveResult{}, err
	}
	defer zr.Close()

	entries, err := ScreenEntries(zr.File)
	if err != nil {
		return VerifyArchiveResult{}, err
	}

	totalFiles, totalBytes := TotalSize(entries)
	if o.OnPlan != nil {
		o.OnPlan(totalFiles, totalBytes)
	}

	var fileEntries []Screened
	for _, e := range entries {
		if !e.Dir && e.File != nil {
			fileEntries = append(fileEntries, e)
		}
	}

	verifyEntry := func(e Screened, buf []byte, checkStop func() bool, addProgress func(dFiles, dBytes int64)) error {
		rc, err := e.File.Open()
		if err != nil {
			if errors.Is(err, zip.ErrAlgorithm) {
				return fmt.Errorf("the entry %q uses a compression method other than deflate or store: %w", e.Rel, ErrHostileEntry)
			}
			if IsCorruptZip(err) {
				return fmt.Errorf("%w: the entry %q header is damaged (%v)", ErrChecksum, e.Rel, err)
			}
			return err
		}
		defer rc.Close()
		var entryBytes int64
		for {
			if checkStop != nil && checkStop() {
				return ErrStopped
			}
			k, rerr := rc.Read(buf)
			if k > 0 {
				entryBytes += int64(k)
				if addProgress != nil {
					addProgress(0, int64(k))
				}
			}
			if rerr == io.EOF {
				break
			}
			if rerr != nil {
				if isZipReadCorrupt(rerr) {
					return fmt.Errorf("%w: the entry %q does not match its stored checksum", ErrChecksum, e.Rel)
				}
				return rerr
			}
		}
		if uint64(entryBytes) != e.File.UncompressedSize64 {
			return fmt.Errorf("%w: the entry %q decoded to %d bytes, header declares %d", ErrChecksum, e.Rel, entryBytes, e.File.UncompressedSize64)
		}
		if addProgress != nil {
			addProgress(1, 0)
		}
		return nil
	}

	var filesDone, bytesDone int64
	if o.Workers <= 1 || len(fileEntries) <= 1 {
		buf := make([]byte, 256*1024)
		addProg := func(dFiles, dBytes int64) {
			filesDone += dFiles
			bytesDone += dBytes
			if o.Progress != nil {
				o.Progress(filesDone, bytesDone)
			}
		}
		for _, e := range fileEntries {
			if o.Stop != nil && o.Stop() {
				return VerifyArchiveResult{}, ErrStopped
			}
			if err := verifyEntry(e, buf, o.Stop, addProg); err != nil {
				return VerifyArchiveResult{}, err
			}
		}
	} else {
		workers := o.Workers
		if workers > len(fileEntries) {
			workers = len(fileEntries)
		}
		errs := make([]error, len(fileEntries))
		var next atomic.Int64
		var aborted atomic.Bool
		var progMu sync.Mutex
		checkStop := func() bool {
			if aborted.Load() {
				return true
			}
			if o.Stop != nil && o.Stop() {
				aborted.Store(true)
				return true
			}
			return false
		}
		addProg := func(dFiles, dBytes int64) {
			progMu.Lock()
			filesDone += dFiles
			bytesDone += dBytes
			if o.Progress != nil {
				o.Progress(filesDone, bytesDone)
			}
			progMu.Unlock()
		}

		var wg sync.WaitGroup
		wg.Add(workers)
		for w := 0; w < workers; w++ {
			go func() {
				defer wg.Done()
				buf := make([]byte, 256*1024)
				for {
					if checkStop() {
						return
					}
					idx := int(next.Add(1) - 1)
					if idx >= len(fileEntries) {
						return
					}
					if err := verifyEntry(fileEntries[idx], buf, checkStop, addProg); err != nil {
						errs[idx] = err
						aborted.Store(true)
						return
					}
				}
			}()
		}
		wg.Wait()

		if o.Stop != nil && o.Stop() {
			return VerifyArchiveResult{}, ErrStopped
		}
		for _, e := range errs {
			if e != nil {
				return VerifyArchiveResult{}, e
			}
		}
	}
	if o.Stop != nil && o.Stop() {
		return VerifyArchiveResult{}, ErrStopped
	}
	return VerifyArchiveResult{
		Files:      filesDone,
		Bytes:      bytesDone,
		SourceName: SourceName(zr.Comment),
	}, nil
}

// IsCorruptZip reports an error of opening a zip that speaks of its bytes: they
// are not a zip, or not a whole one.
func IsCorruptZip(err error) bool {
	return errors.Is(err, zip.ErrFormat) || errors.Is(err, zip.ErrChecksum) || errors.Is(err, zip.ErrAlgorithm) ||
		errors.Is(err, io.ErrUnexpectedEOF) || errors.Is(err, io.EOF)
}

func isZipReadCorrupt(err error) bool {
	return errors.Is(err, zip.ErrChecksum) || errors.Is(err, zip.ErrFormat) ||
		errors.Is(err, io.ErrUnexpectedEOF) || isFlateCorrupt(err)
}

// isFlateCorrupt reports a deflate stream that does not decode: the one error
// type compress/flate returns for it.
func isFlateCorrupt(err error) bool {
	var corrupt flate.CorruptInputError
	return errors.As(err, &corrupt)
}
