//go:build windows

package main

import (
	"archive/zip"
	"encoding/binary"
	"io"
	"os"
	"strings"
	"time"

	"filedo/backupzip"
)

// Format-agnostic archive reader abstraction for `archive list`, `archive extract`,
// and `archive test` (FILEDO-1825). Zip-family archives plug in here via
// zipArchiveReader; subsequent slices add 7z and RAR/CBR readers behind the same
// interfaces without duplicating matching, safety preflight, extraction, or
// text/base64/hash inspection.

// errArchiveUnsupported marks an archive feature (such as an unknown codec or
// encrypted entry) that this reader cannot decode. It aliases zip.ErrAlgorithm
// so existing zip error checks stay identical.
var errArchiveUnsupported = zip.ErrAlgorithm

func isArchiveUnsupported(err error) bool {
	return err != nil && (err == errArchiveUnsupported || isZipAlgorithmErr(err))
}

func isZipAlgorithmErr(err error) bool {
	for err != nil {
		if err == zip.ErrAlgorithm {
			return true
		}
		if u, ok := err.(interface{ Unwrap() error }); ok {
			err = u.Unwrap()
			continue
		}
		if u, ok := err.(interface{ Unwrap() []error }); ok {
			for _, inner := range u.Unwrap() {
				if isZipAlgorithmErr(inner) {
					return true
				}
			}
		}
		return false
	}
	return false
}

// archiveEntry exposes format-agnostic metadata and content opening for one
// entry of an archive. Implementations returned from archiveReadCloser.Entries
// must be comparable (pointer receivers) so inspection deduplication can key
// maps by entry identity rather than name.
type archiveEntry interface {
	Name() string
	IsDir() bool
	UncompressedSize() uint64
	HasUncompressedSize() bool
	CompressedSize() uint64
	HasCompressedSize() bool
	CRC32() uint32
	HasCRC32() bool
	Modified() time.Time
	ExternalAttributes() uint32
	WindowsAttrs() uint32
	IsLink() bool
	Encrypted() bool
	Split() bool
	Open() (io.ReadCloser, error)
}

// archiveReadCloser exposes an archive's entry roster, split status, and total
// on-disk volume size for whole-archive safety checks.
type archiveReadCloser interface {
	Entries() []archiveEntry
	IsSplit() bool
	TotalArchiveBytes() (int64, error)
	Close() error
}

// archiveStreamReader is optionally implemented by sequential or solid archive
// readers (such as RAR or solid 7z) that yield entry payloads in one forward
// pass without random access.
type archiveStreamReader interface {
	OpenStream() (archiveEntryStream, error)
}

// archiveEntryStream yields entries and their payload readers sequentially.
// Callers must close the stream when done.
type archiveEntryStream interface {
	Next() (archiveEntry, io.Reader, error)
	Close() error
}

// archiveEntrySize is the unpacked size the archive names, capped to prevent
// overflow from forged headers. Unknown-size entries return 0.
func archiveEntrySize(e archiveEntry) int64 {
	if !e.HasUncompressedSize() {
		return 0
	}
	return int64(min(e.UncompressedSize(), 1<<60))
}

// openArchiveRead opens an archive for read-only listing, inspection, or
// extraction. 7z and RAR/CBR route ahead of the zip adapter.
func openArchiveRead(path string) (archiveReadCloser, error) {
	norm, err := normalizeInspectTarget(path)
	if err != nil {
		return nil, err
	}
	if isSevenZipFile(norm) {
		return openSevenZipArchiveReader(norm)
	}
	if isRarFile(norm) {
		return openRarArchiveReader(norm)
	}
	return openZipArchiveReader(norm)
}

type zipArchiveEntry struct {
	f     *zip.File
	split bool
}

func (z *zipArchiveEntry) Name() string                 { return z.f.Name }
func (z *zipArchiveEntry) IsDir() bool                  { return strings.HasSuffix(z.f.Name, "/") }
func (z *zipArchiveEntry) UncompressedSize() uint64     { return z.f.UncompressedSize64 }
func (z *zipArchiveEntry) HasUncompressedSize() bool    { return true }
func (z *zipArchiveEntry) CompressedSize() uint64       { return z.f.CompressedSize64 }
func (z *zipArchiveEntry) HasCompressedSize() bool      { return true }
func (z *zipArchiveEntry) CRC32() uint32                { return z.f.CRC32 }
func (z *zipArchiveEntry) HasCRC32() bool               { return true }
func (z *zipArchiveEntry) Modified() time.Time          { return zipEntryModified(z.f, time.Local) }
func (z *zipArchiveEntry) ExternalAttributes() uint32   { return z.f.ExternalAttrs }
func (z *zipArchiveEntry) WindowsAttrs() uint32         { return backupzip.EntryAttrs(z.f) }
func (z *zipArchiveEntry) IsLink() bool                 { return zipEntryIsLink(z.f) }
func (z *zipArchiveEntry) Encrypted() bool              { return zipEntryEncrypted(z.f) }
func (z *zipArchiveEntry) Split() bool                  { return z.split }
func (z *zipArchiveEntry) Open() (io.ReadCloser, error) { return z.f.Open() }

type zipArchiveReader struct {
	path    string
	zr      *zip.ReadCloser
	entries []archiveEntry
	split   bool
}

func (r *zipArchiveReader) Entries() []archiveEntry { return r.entries }
func (r *zipArchiveReader) IsSplit() bool           { return r.split }
func (r *zipArchiveReader) Close() error            { return r.zr.Close() }

func (r *zipArchiveReader) TotalArchiveBytes() (int64, error) {
	st, err := os.Stat(r.path)
	if err != nil {
		return 0, err
	}
	return st.Size(), nil
}

func openZipArchiveReader(path string) (archiveReadCloser, error) {
	norm, err := normalizeInspectTarget(path)
	if err != nil {
		return nil, err
	}
	zr, zerr := openZip(norm)
	if zerr != nil {
		return nil, zipOpenError(norm, zerr, "")
	}
	split := zipIsSplit(norm)
	entries := make([]archiveEntry, len(zr.File))
	for i, f := range zr.File {
		entries[i] = &zipArchiveEntry{f: f, split: split}
	}
	return &zipArchiveReader{
		path:    norm,
		zr:      zr,
		entries: entries,
		split:   split,
	}, nil
}

func wrapZipFiles(files []*zip.File) []archiveEntry {
	entries := make([]archiveEntry, len(files))
	for i, f := range files {
		entries[i] = &zipArchiveEntry{f: f}
	}
	return entries
}

const (
	zipExtraNTFS        uint16 = 0x000a
	zipExtraUnix        uint16 = 0x000d
	zipExtraExtTime     uint16 = 0x5455
	zipExtraInfoZipUnix uint16 = 0x5855
)

// zipHasExtendedModTime reports whether a ZIP central-directory extra buffer
// carries a modification time that Go's archive/zip parses instead of DOS time
// (NTFS 0x000a, Info-ZIP Extended Timestamp 0x5455, Unix 0x000d/0x5855).
func zipHasExtendedModTime(extra []byte) bool {
	for len(extra) >= 4 {
		tag := binary.LittleEndian.Uint16(extra[0:2])
		size := int(binary.LittleEndian.Uint16(extra[2:4]))
		extra = extra[4:]
		if len(extra) < size {
			return false
		}
		buf := extra[:size]
		extra = extra[size:]
		switch tag {
		case zipExtraNTFS:
			if len(buf) < 4 {
				continue
			}
			attrs := buf[4:]
			for len(attrs) >= 4 {
				attrTag := binary.LittleEndian.Uint16(attrs[0:2])
				attrSize := int(binary.LittleEndian.Uint16(attrs[2:4]))
				attrs = attrs[4:]
				if len(attrs) < attrSize {
					break
				}
				if attrTag == 1 && attrSize == 24 {
					return true
				}
				attrs = attrs[attrSize:]
			}
		case zipExtraUnix, zipExtraInfoZipUnix:
			if len(buf) >= 8 {
				return true
			}
		case zipExtraExtTime:
			if len(buf) >= 5 && buf[0]&1 != 0 {
				return true
			}
		}
	}
	return false
}

// zipEntryModified interprets a ZIP entry's modification time. Entries carrying
// an extended timestamp (NTFS, Info-ZIP, Unix) keep archive/zip's UTC instant;
// plain MS-DOS entries (such as .NET ZipFile.CreateFromDirectory) store local
// wall-clock time without a zone, so they are read in loc (time.Local if nil).
func zipEntryModified(f *zip.File, loc *time.Location) time.Time {
	if f == nil || f.Modified.IsZero() {
		return time.Time{}
	}
	if (f.ModifiedDate == 0 && f.ModifiedTime == 0) || zipHasExtendedModTime(f.Extra) {
		return f.Modified
	}
	if loc == nil {
		loc = time.Local
	}
	d, t := f.ModifiedDate, f.ModifiedTime
	return time.Date(
		int(d>>9)+1980,
		time.Month(d>>5&0xf),
		int(d&0x1f),
		int(t>>11),
		int(t>>5&0x3f),
		int(t&0x1f)*2,
		0,
		loc,
	)
}
