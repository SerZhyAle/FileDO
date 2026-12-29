//go:build windows

package main

import (
	"bytes"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"math"
	"os"
	"path/filepath"
	"strings"
	"time"

	"github.com/nwaples/rardecode/v2"

	"filedo/fsx"
)

// Pure-Go RAR (v1.5-v4, RAR5) and CBR archive reader adapter for `archive list`,
// `archive extract`, and `archive test` (FILEDO-1827).

var (
	rar4Magic        = [7]byte{'R', 'a', 'r', '!', 0x1A, 0x07, 0x00}
	rar5Magic        = [8]byte{'R', 'a', 'r', '!', 0x1A, 0x07, 0x01, 0x00}
	rarSevenZipMagic = [6]byte{'7', 'z', 0xBC, 0xAF, 0x27, 0x1C}
)

func hasRarExt(path string) bool {
	low := strings.ToLower(path)
	return strings.HasSuffix(low, ".rar") || strings.HasSuffix(low, ".cbr")
}

// isRarFile routes archives by RAR4/RAR5 magic signature, plus SFX or corrupt
// candidates whose extension matches .rar or .cbr (while leaving zip, gzip, and
// 7z magic unambiguous so zip-backed .cbr files fall through to the zip reader).
func isRarFile(path string) bool {
	f, err := inspectOpen(path)
	if err != nil {
		if errors.Is(err, os.ErrNotExist) {
			return false
		}
		return hasRarExt(path)
	}
	defer f.Close()
	var head [8]byte
	n, _ := io.ReadFull(f, head[:])
	if (n >= len(rar4Magic) && [7]byte(head[:7]) == rar4Magic) || (n == len(rar5Magic) && head == rar5Magic) {
		return true
	}
	if !hasRarExt(path) {
		return false
	}
	if n >= 4 && head[0] == 'P' && head[1] == 'K' &&
		((head[2] == 3 && head[3] == 4) || (head[2] == 5 && head[3] == 6) || (head[2] == 7 && head[3] == 8)) {
		return false
	}
	if n >= 2 && head[0] == 0x1F && head[1] == 0x8B {
		return false
	}
	if n >= len(rarSevenZipMagic) && [6]byte(head[:6]) == rarSevenZipMagic {
		return false
	}
	return true
}

func rarEncryptedHeaderError(path string) error {
	return &jsonRefusalError{
		code:   2,
		reason: reasonUnsupported,
		err:    fmt.Errorf("%w: %s has an encrypted header (password-protected RAR archives are not supported)", errArchiveUnsupported, path),
	}
}

func rarEncryptedEntryError() error {
	return &jsonRefusalError{
		code:   2,
		reason: reasonUnsupported,
		err:    fmt.Errorf("%w: the entry is encrypted", errArchiveUnsupported),
	}
}

func isRarUnsupportedErr(err error) bool {
	return errors.Is(err, rardecode.ErrUnknownEncryptMethod) ||
		errors.Is(err, rardecode.ErrUnsupportedDecoder) ||
		errors.Is(err, rardecode.ErrUnknownDecoder) ||
		errors.Is(err, rardecode.ErrDictionaryTooLarge) ||
		errors.Is(err, rardecode.ErrUnknownVersion) ||
		errors.Is(err, rardecode.ErrMultipleDecoders) ||
		errors.Is(err, rardecode.ErrPlatformIntSize)
}

func mapRarReadError(err error) error {
	if err == nil || errors.Is(err, io.EOF) {
		return err
	}
	if errors.Is(err, rardecode.ErrArchiveEncrypted) || errors.Is(err, rardecode.ErrArchivedFileEncrypted) {
		return rarEncryptedEntryError()
	}
	if isRarUnsupportedErr(err) {
		return &jsonRefusalError{
			code:   2,
			reason: reasonUnsupported,
			err:    fmt.Errorf("%w: %v", errArchiveUnsupported, err),
		}
	}
	return err
}

func rarOpenError(path string, err error, duringScan bool) error {
	if errors.Is(err, rardecode.ErrArchiveEncrypted) {
		return rarEncryptedHeaderError(path)
	}
	if isRarUnsupportedErr(err) {
		return &jsonRefusalError{
			code:   2,
			reason: reasonUnsupported,
			err:    fmt.Errorf("%w: %v", errArchiveUnsupported, err),
		}
	}
	var pathErr *fs.PathError
	if errors.As(err, &pathErr) {
		if duringScan && errors.Is(err, os.ErrNotExist) {
			runNext(outcomeNext{Hint: "A continuation volume of this split RAR archive is missing: keep all volumes together in the same folder."})
			return defectf("%s is missing a continuation volume (%v)", path, err)
		}
		return preRunError(fmt.Errorf("the archive %s cannot be read: %w", path, err))
	}
	runNext(outcomeNext{Hint: "The file is cut short, damaged or not a RAR archive: get a fresh copy of it, or make it again from the source."})
	return defectf("%s is not a RAR archive that can be read (%v)", path, err)
}

func resolveRarVolumePaths(archivePath string, vols []string) []string {
	if len(vols) == 0 {
		return []string{archivePath}
	}
	dir := filepath.Dir(archivePath)
	out := make([]string, len(vols))
	for i, v := range vols {
		if filepath.IsAbs(v) {
			out[i] = v
		} else {
			out[i] = filepath.Join(dir, v)
		}
	}
	return out
}

type rarPayloadReader struct {
	r io.Reader
}

func (p *rarPayloadReader) Read(buf []byte) (int, error) {
	n, err := p.r.Read(buf)
	if err != nil && !errors.Is(err, io.EOF) {
		return n, mapRarReadError(err)
	}
	return n, err
}

type rarEntryReadCloser struct {
	r  io.Reader
	cl io.Closer
}

func (r *rarEntryReadCloser) Read(buf []byte) (int, error) {
	n, err := r.r.Read(buf)
	if err != nil && !errors.Is(err, io.EOF) {
		return n, mapRarReadError(err)
	}
	return n, err
}

func (r *rarEntryReadCloser) Close() error { return r.cl.Close() }

type rarArchiveEntry struct {
	archivePath       string
	idx               int
	name              string
	isDir             bool
	solid             bool
	uncompressedSize  uint64
	hasUncompressed   bool
	compressedSize    uint64
	hasCompressedSize bool
	modified          time.Time
	hostOS            byte
	externalAttrs     uint32
	isLink            bool
	encrypted         bool
	split             bool
}

func (e *rarArchiveEntry) Name() string               { return e.name }
func (e *rarArchiveEntry) IsDir() bool                { return e.isDir }
func (e *rarArchiveEntry) UncompressedSize() uint64   { return e.uncompressedSize }
func (e *rarArchiveEntry) HasUncompressedSize() bool  { return e.hasUncompressed }
func (e *rarArchiveEntry) CompressedSize() uint64     { return e.compressedSize }
func (e *rarArchiveEntry) HasCompressedSize() bool    { return e.hasCompressedSize }
func (e *rarArchiveEntry) CRC32() uint32              { return 0 }
func (e *rarArchiveEntry) HasCRC32() bool             { return false }
func (e *rarArchiveEntry) Modified() time.Time        { return e.modified }
func (e *rarArchiveEntry) ExternalAttributes() uint32 { return e.externalAttrs }
func (e *rarArchiveEntry) IsLink() bool               { return e.isLink }
func (e *rarArchiveEntry) Encrypted() bool            { return e.encrypted }
func (e *rarArchiveEntry) Split() bool                { return e.split }

func (e *rarArchiveEntry) WindowsAttrs() uint32 {
	if e.hostOS == rardecode.HostOSUnix {
		return 0
	}
	if e.externalAttrs&0xF0000000 != 0 && e.externalAttrs&0xFFFF == 0 {
		return 0
	}
	return e.externalAttrs & fsx.KeptAttrs
}

// Open opens a single entry by advancing a fresh sequential reader to its index.
// For solid entries it drains preceding non-dir entries so the sliding-window
// decoder and Huffman tables match the archive state. Bulk operations use
// OpenStream instead to stay O(N).
func (e *rarArchiveEntry) Open() (io.ReadCloser, error) {
	if e.encrypted {
		return nil, rarEncryptedEntryError()
	}
	if e.isDir {
		return io.NopCloser(bytes.NewReader(nil)), nil
	}
	var rc *rardecode.ReadCloser
	openErr := withLockRetry(nil, e.archivePath, func() error {
		var err error
		rc, err = rardecode.OpenReader(e.archivePath)
		return err
	})
	if openErr != nil {
		return nil, rarOpenError(e.archivePath, openErr, false)
	}
	for i := 0; i <= e.idx; i++ {
		fh, err := rc.Next()
		if err != nil {
			_ = rc.Close()
			return nil, mapRarReadError(err)
		}
		if i < e.idx {
			if e.solid && !fh.IsDir {
				if fh.Encrypted || fh.HeaderEncrypted {
					_ = rc.Close()
					return nil, rarEncryptedEntryError()
				}
				if _, derr := io.Copy(io.Discard, rc); derr != nil {
					_ = rc.Close()
					return nil, mapRarReadError(derr)
				}
			}
			continue
		}
		if fh.Encrypted || fh.HeaderEncrypted {
			_ = rc.Close()
			return nil, rarEncryptedEntryError()
		}
		if fh.Name != e.name {
			_ = rc.Close()
			return nil, fmt.Errorf("%w: entry index %d changed from %q to %q", rardecode.ErrInvalidFileBlock, e.idx, e.name, fh.Name)
		}
	}
	return &rarEntryReadCloser{r: rc, cl: rc}, nil
}

type rarArchiveReader struct {
	path    string
	volumes []string
	entries []archiveEntry
	split   bool
	solid   bool
}

func (r *rarArchiveReader) Entries() []archiveEntry { return r.entries }
func (r *rarArchiveReader) IsSplit() bool           { return r.split }
func (r *rarArchiveReader) IsSolid() bool           { return r.solid }
func (r *rarArchiveReader) Close() error            { return nil }

func (r *rarArchiveReader) TotalArchiveBytes() (int64, error) {
	vols := r.volumes
	if len(vols) == 0 {
		vols = []string{r.path}
	}
	var total int64
	for _, v := range vols {
		st, err := os.Stat(v)
		if err != nil {
			return 0, err
		}
		sz := st.Size()
		if sz > 0 {
			if sz > math.MaxInt64-total {
				return math.MaxInt64, nil
			}
			total += sz
		}
	}
	return total, nil
}

type rarArchiveStream struct {
	rc      *rardecode.ReadCloser
	entries []archiveEntry
	idx     int
}

func (s *rarArchiveStream) Next() (archiveEntry, io.Reader, error) {
	fh, err := s.rc.Next()
	if err != nil {
		if errors.Is(err, io.EOF) {
			return nil, nil, io.EOF
		}
		return nil, nil, mapRarReadError(err)
	}
	if s.idx >= len(s.entries) {
		return nil, nil, rardecode.ErrInvalidFileBlock
	}
	e := s.entries[s.idx]
	s.idx++
	if fh.Name != e.Name() {
		return nil, nil, fmt.Errorf("%w: entry index %d changed from %q to %q", rardecode.ErrInvalidFileBlock, s.idx-1, e.Name(), fh.Name)
	}
	if e.Encrypted() {
		return e, nil, nil
	}
	if e.IsDir() {
		return e, bytes.NewReader(nil), nil
	}
	return e, &rarPayloadReader{r: s.rc}, nil
}

func (s *rarArchiveStream) Close() error { return s.rc.Close() }

func (r *rarArchiveReader) OpenStream() (archiveEntryStream, error) {
	var rc *rardecode.ReadCloser
	openErr := withLockRetry(nil, r.path, func() error {
		var err error
		rc, err = rardecode.OpenReader(r.path)
		return err
	})
	if openErr != nil {
		return nil, rarOpenError(r.path, openErr, false)
	}
	return &rarArchiveStream{rc: rc, entries: r.entries}, nil
}

func openRarArchiveReader(path string) (archiveReadCloser, error) {
	var rc *rardecode.ReadCloser
	openErr := withLockRetry(nil, path, func() error {
		var err error
		rc, err = rardecode.OpenReader(path)
		return err
	})
	if openErr != nil {
		return nil, rarOpenError(path, openErr, false)
	}
	defer rc.Close()

	var headers []*rardecode.FileHeader
	for {
		fh, err := rc.Next()
		if errors.Is(err, io.EOF) {
			break
		}
		if err != nil {
			return nil, rarOpenError(path, err, true)
		}
		cp := *fh
		headers = append(headers, &cp)
	}

	vols := resolveRarVolumePaths(path, rc.Volumes())
	split := len(vols) > 1
	anySolid := false
	entries := make([]archiveEntry, len(headers))
	for i, fh := range headers {
		attrs := uint32(fh.Attributes)
		isLink := fh.LinkType != 0 ||
			fh.Mode()&fs.ModeSymlink != 0 ||
			(attrs>>16)&0xF000 == 0xA000 ||
			attrs&0x400 != 0
		isDir := fh.IsDir && !isLink
		hasUncompressed := !fh.UnKnownSize && fh.UnPackedSize >= 0
		var uncompressed uint64
		if hasUncompressed {
			uncompressed = uint64(fh.UnPackedSize)
		}
		var compressed uint64
		hasCompressed := fh.PackedSize > 0
		if hasCompressed {
			compressed = uint64(fh.PackedSize)
		}
		if fh.Solid {
			anySolid = true
		}
		entries[i] = &rarArchiveEntry{
			archivePath:       path,
			idx:               i,
			name:              fh.Name,
			isDir:             isDir,
			solid:             fh.Solid,
			uncompressedSize:  uncompressed,
			hasUncompressed:   hasUncompressed,
			compressedSize:    compressed,
			hasCompressedSize: hasCompressed,
			modified:          fh.ModificationTime,
			hostOS:            fh.HostOS,
			externalAttrs:     attrs,
			isLink:            isLink,
			encrypted:         fh.Encrypted || fh.HeaderEncrypted,
			split:             split,
		}
	}
	return &rarArchiveReader{
		path:    path,
		volumes: vols,
		entries: entries,
		split:   split,
		solid:   anySolid,
	}, nil
}
