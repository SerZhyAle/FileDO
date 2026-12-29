//go:build windows

package main

import (
	"bufio"
	"bytes"
	"encoding/binary"
	"errors"
	"fmt"
	"hash/crc32"
	"io"
	"io/fs"
	"math"
	"math/bits"
	"os"
	"path/filepath"
	"strings"
	"time"

	"github.com/bodgit/sevenzip"
	"github.com/ulikunitz/xz/lzma"

	"filedo/fsx"
)

// Pure-Go .7z archive reader adapter for `archive list`, `archive extract`,
// and `archive test` (FILEDO-1826).

var (
	sevenZipMagic        = [6]byte{'7', 'z', 0xBC, 0xAF, 0x27, 0x1C}
	sevenZipAESCoderID   = []byte{0x06, 0xF1, 0x07, 0x01}
	sevenZipLZMACoderID  = []byte{0x03, 0x01, 0x01}
	sevenZipLZMA2CoderID = []byte{0x21}
	sevenZipCopyCoderID  = []byte{0x00}
)

const (
	sevenZipMaxHeaderBytes = 64 << 20
	sevenZipSigSearchLimit = 1 << 20
	sevenZipSigChunkSize   = 4096
	sevenZipMaxCount       = 1 << 24

	szIDEnd               = 0x00
	szIDHeader            = 0x01
	szIDArchiveProperties = 0x02
	szIDAdditionalStreams = 0x03
	szIDMainStreamsInfo   = 0x04
	szIDFilesInfo         = 0x05
	szIDPackInfo          = 0x06
	szIDUnpackInfo        = 0x07
	szIDSubStreamsInfo    = 0x08
	szIDSize              = 0x09
	szIDCRC               = 0x0A
	szIDFolder            = 0x0B
	szIDCodersUnpackSize  = 0x0C
	szIDNumUnpackStream   = 0x0D
	szIDEmptyStream       = 0x0E
	szIDEmptyFile         = 0x0F
	szIDAnti              = 0x10
	szIDName              = 0x11
	szIDCTime             = 0x12
	szIDATime             = 0x13
	szIDMTime             = 0x14
	szIDWinAttributes     = 0x15
	szIDComment           = 0x16
	szIDEncodedHeader     = 0x17
	szIDStartPos          = 0x18
	szIDDummy             = 0x19
)

func hasSevenZipExt(path string) bool {
	low := strings.ToLower(path)
	return strings.HasSuffix(low, ".7z") || strings.HasSuffix(low, ".7z.001")
}

// isSevenZipFile routes archives by 7z magic signature, plus SFX or corrupt
// candidates whose extension matches .7z or .7z.001 (while leaving zip and
// gzip magic unambiguous even if renamed).
func isSevenZipFile(path string) bool {
	f, err := inspectOpen(path)
	if err != nil {
		if errors.Is(err, os.ErrNotExist) {
			return false
		}
		return hasSevenZipExt(path)
	}
	defer f.Close()
	var head [6]byte
	n, _ := io.ReadFull(f, head[:])
	if n == 6 && head == sevenZipMagic {
		return true
	}
	if !hasSevenZipExt(path) {
		return false
	}
	if n >= 4 && head[0] == 'P' && head[1] == 'K' &&
		((head[2] == 3 && head[3] == 4) || (head[2] == 5 && head[3] == 6) || (head[2] == 7 && head[3] == 8)) {
		return false
	}
	if n >= 2 && head[0] == 0x1F && head[1] == 0x8B {
		return false
	}
	return true
}

func sevenZipEncryptedHeaderError(path string) error {
	return &jsonRefusalError{
		code:   2,
		reason: reasonUnsupported,
		err:    fmt.Errorf("%w: %s has an encrypted header (password-protected 7z archives are not supported)", errArchiveUnsupported, path),
	}
}

func sevenZipEncryptedEntryError() error {
	return &jsonRefusalError{
		code:   2,
		reason: reasonUnsupported,
		err:    fmt.Errorf("%w: the entry is encrypted", errArchiveUnsupported),
	}
}

func mapSevenZipReadError(err error) error {
	if err == nil || errors.Is(err, io.EOF) {
		return err
	}
	var re *sevenzip.ReadError
	if errors.As(err, &re) && re.Encrypted {
		return sevenZipEncryptedEntryError()
	}
	if strings.Contains(err.Error(), "unsupported compression algorithm") {
		return &jsonRefusalError{
			code:   2,
			reason: reasonUnsupported,
			err:    fmt.Errorf("%w: %v", errArchiveUnsupported, err),
		}
	}
	return err
}

func sevenZipOpenError(path string, err error) error {
	var re *sevenzip.ReadError
	if errors.As(err, &re) && re.Encrypted {
		return sevenZipEncryptedHeaderError(path)
	}
	var pathErr *fs.PathError
	if errors.As(err, &pathErr) {
		return preRunError(fmt.Errorf("the archive %s cannot be read: %w", path, err))
	}
	runNext(outcomeNext{Hint: "The file is cut short, damaged or not a 7z archive: get a fresh copy of it, or make it again from the source."})
	return defectf("%s is not a 7z archive that can be read (%v)", path, err)
}

type sevenZipReadCloser struct {
	rc io.ReadCloser
}

func (r *sevenZipReadCloser) Read(p []byte) (int, error) {
	n, err := r.rc.Read(p)
	if err != nil && !errors.Is(err, io.EOF) {
		return n, mapSevenZipReadError(err)
	}
	return n, err
}

func (r *sevenZipReadCloser) Close() error { return r.rc.Close() }

type sevenZipArchiveEntry struct {
	f                 *sevenzip.File
	split             bool
	isDir             bool
	isLink            bool
	encrypted         bool
	compressedSize    uint64
	hasCompressedSize bool
	hasCRC32          bool
}

func (e *sevenZipArchiveEntry) Name() string              { return e.f.Name }
func (e *sevenZipArchiveEntry) IsDir() bool               { return e.isDir }
func (e *sevenZipArchiveEntry) UncompressedSize() uint64  { return e.f.UncompressedSize }
func (e *sevenZipArchiveEntry) HasUncompressedSize() bool { return true }
func (e *sevenZipArchiveEntry) CompressedSize() uint64    { return e.compressedSize }
func (e *sevenZipArchiveEntry) HasCompressedSize() bool   { return e.hasCompressedSize }
func (e *sevenZipArchiveEntry) CRC32() uint32             { return e.f.CRC32 }
func (e *sevenZipArchiveEntry) HasCRC32() bool            { return e.hasCRC32 }
func (e *sevenZipArchiveEntry) Modified() time.Time       { return e.f.Modified }
func (e *sevenZipArchiveEntry) ExternalAttributes() uint32 {
	return e.f.FileHeader.Attributes
}

func (e *sevenZipArchiveEntry) WindowsAttrs() uint32 {
	attrs := e.f.FileHeader.Attributes
	if attrs&0xF0000000 != 0 && attrs&0xFFFF == 0 {
		return 0
	}
	return attrs & fsx.KeptAttrs
}

func (e *sevenZipArchiveEntry) IsLink() bool    { return e.isLink }
func (e *sevenZipArchiveEntry) Encrypted() bool { return e.encrypted }
func (e *sevenZipArchiveEntry) Split() bool     { return e.split }

func (e *sevenZipArchiveEntry) Open() (io.ReadCloser, error) {
	if e.encrypted {
		return nil, sevenZipEncryptedEntryError()
	}
	if e.isDir {
		return io.NopCloser(bytes.NewReader(nil)), nil
	}
	rc, err := e.f.Open()
	if err != nil {
		return nil, mapSevenZipReadError(err)
	}
	return &sevenZipReadCloser{rc: rc}, nil
}

type sevenZipArchiveReader struct {
	path    string
	zr      *sevenzip.ReadCloser
	volumes []string
	entries []archiveEntry
	split   bool
}

func (r *sevenZipArchiveReader) Entries() []archiveEntry { return r.entries }
func (r *sevenZipArchiveReader) IsSplit() bool           { return r.split }
func (r *sevenZipArchiveReader) Close() error            { return r.zr.Close() }

func (r *sevenZipArchiveReader) TotalArchiveBytes() (int64, error) {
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

func openSevenZipArchiveReader(path string) (archiveReadCloser, error) {
	var meta szArchiveMeta
	var metaErr error
	metaErr = withLockRetry(nil, path, func() error {
		var err error
		meta, err = inspectSevenZipHeader(path)
		return err
	})
	if metaErr != nil {
		return nil, preRunError(fmt.Errorf("the archive %s cannot be read: %w", path, metaErr))
	}
	if meta.headerEncrypted {
		return nil, sevenZipEncryptedHeaderError(path)
	}

	var zr *sevenzip.ReadCloser
	openErr := withLockRetry(nil, path, func() error {
		var err error
		zr, err = sevenzip.OpenReader(path)
		return err
	})
	if openErr != nil {
		return nil, sevenZipOpenError(path, openErr)
	}
	vols := zr.Volumes()
	split := len(vols) > 1 || strings.HasSuffix(strings.ToLower(path), ".7z.001")
	hasMeta := meta.parsed && len(meta.files) == len(zr.File)
	entries := make([]archiveEntry, len(zr.File))
	for i, f := range zr.File {
		attrs := f.FileHeader.Attributes
		isLink := (attrs>>16)&0xF000 == 0xA000 || attrs&0x400 != 0 || f.FileHeader.FileInfo().Mode()&fs.ModeSymlink != 0
		var fm szFileMeta
		if hasMeta {
			fm = meta.files[i]
		}
		isDir := (f.FileHeader.FileInfo().IsDir() || strings.HasSuffix(f.Name, "/") || (hasMeta && fm.isDir)) && !isLink
		encrypted := hasMeta && fm.encrypted
		var compressed uint64
		var hasCompressed, hasCRC bool
		if hasMeta {
			compressed = fm.compressedSize
			hasCompressed = fm.hasCompressedSize
			hasCRC = fm.hasCRC32
		} else if f.CRC32 != 0 {
			hasCRC = true
		}
		entries[i] = &sevenZipArchiveEntry{
			f:                 f,
			split:             split,
			isDir:             isDir,
			isLink:            isLink,
			encrypted:         encrypted,
			compressedSize:    compressed,
			hasCompressedSize: hasCompressed,
			hasCRC32:          hasCRC,
		}
	}
	return &sevenZipArchiveReader{
		path:    path,
		zr:      zr,
		volumes: vols,
		entries: entries,
		split:   split,
	}, nil
}

// --- Minimal bounded 7z header inspector ---
// bodgit/sevenzip v1.6.5 does not export per-entry encryption (7zAES),
// per-entry packed size, or whether CRC32 was actually defined in the header.
// This inspector reads those three facts (and catches encrypted headers
// before sevenzip spends CPU running key derivation with an empty password).

type szFileMeta struct {
	isDir             bool
	encrypted         bool
	compressedSize    uint64
	hasCompressedSize bool
	hasCRC32          bool
}

type szArchiveMeta struct {
	headerEncrypted bool
	parsed          bool
	files           []szFileMeta
}

type szVolumeSlice struct {
	r      *os.File
	offset int64
	size   int64
}

type szMultiReaderAt struct {
	vols []szVolumeSlice
	size int64
}

func (m *szMultiReaderAt) ReadAt(p []byte, off int64) (int, error) {
	if off < 0 {
		return 0, errors.New("negative offset")
	}
	if off >= m.size {
		return 0, io.EOF
	}
	total := 0
	for len(p) > 0 && off < m.size {
		var target *szVolumeSlice
		for i := range m.vols {
			v := &m.vols[i]
			if off >= v.offset && off < v.offset+v.size {
				target = v
				break
			}
		}
		if target == nil {
			return total, io.EOF
		}
		rel := off - target.offset
		want := int(min(int64(len(p)), target.size-rel))
		n, err := target.r.ReadAt(p[:want], rel)
		total += n
		off += int64(n)
		p = p[n:]
		if err != nil && !errors.Is(err, io.EOF) {
			return total, err
		}
		if n == 0 {
			return total, io.EOF
		}
	}
	return total, nil
}

func openSevenZipVolumes(path string) (*szMultiReaderAt, []*os.File, error) {
	f, err := os.Open(path)
	if err != nil {
		return nil, nil, err
	}
	st, err := f.Stat()
	if err != nil {
		f.Close()
		return nil, nil, err
	}
	files := []*os.File{f}
	vols := []szVolumeSlice{{r: f, offset: 0, size: st.Size()}}
	total := st.Size()

	// Match bodgit/sevenzip openReader's .001 volume sequence detection.
	if ext := filepath.Ext(path); ext == ".001" {
		stem := strings.TrimSuffix(path, ext)
		for i := 2; ; i++ {
			next, nerr := os.Open(fmt.Sprintf("%s.%03d", stem, i))
			if nerr != nil {
				if errors.Is(nerr, os.ErrNotExist) {
					break
				}
				for _, openF := range files {
					openF.Close()
				}
				return nil, nil, nerr
			}
			nst, serr := next.Stat()
			if serr != nil {
				next.Close()
				for _, openF := range files {
					openF.Close()
				}
				return nil, nil, serr
			}
			files = append(files, next)
			vols = append(vols, szVolumeSlice{r: next, offset: total, size: nst.Size()})
			total += nst.Size()
		}
	}
	return &szMultiReaderAt{vols: vols, size: total}, files, nil
}

func szFindSignature(r io.ReaderAt, total int64) (int64, uint64, uint64, uint32, bool) {
	chunk := make([]byte, sevenZipSigChunkSize+len(sevenZipMagic))
	var offsets []int64
	for off := int64(0); off < sevenZipSigSearchLimit && off < total; off += sevenZipSigChunkSize {
		n, err := r.ReadAt(chunk, off)
		for i := 0; i < n; {
			idx := bytes.Index(chunk[i:n], sevenZipMagic[:])
			if idx < 0 {
				break
			}
			offsets = append(offsets, off+int64(i+idx))
			if offsets[0] == 0 {
				goto checkOffsets
			}
			i += idx + 1
		}
		if err != nil {
			break
		}
	}
checkOffsets:
	for _, off := range offsets {
		if off+32 > total {
			continue
		}
		var raw [32]byte
		if _, err := r.ReadAt(raw[:], off); err != nil {
			continue
		}
		headCRC := binary.LittleEndian.Uint32(raw[8:12])
		if crc32.ChecksumIEEE(raw[12:32]) != headCRC {
			continue
		}
		nextOff := binary.LittleEndian.Uint64(raw[12:20])
		nextSize := binary.LittleEndian.Uint64(raw[20:28])
		nextCRC := binary.LittleEndian.Uint32(raw[28:32])
		return off, nextOff, nextSize, nextCRC, true
	}
	return 0, 0, 0, 0, false
}

// inspectSevenZipHeader inspects the 7z header to detect encrypted headers
// (7zAES) and extract per-entry encryption, packed size, and CRC presence.
// OS open/stat errors are returned so callers preserve missing/locked errors;
// parse errors or unsupported header codecs return a zero/partial szArchiveMeta
// so sevenzip.OpenReader performs the authoritative open and error verdict.
func inspectSevenZipHeader(path string) (szArchiveMeta, error) {
	mr, files, err := openSevenZipVolumes(path)
	if err != nil {
		return szArchiveMeta{}, err
	}
	defer func() {
		for _, f := range files {
			_ = f.Close()
		}
	}()

	sigOff, nextOff, nextSize, nextCRC, ok := szFindSignature(mr, mr.size)
	if !ok {
		return szArchiveMeta{}, nil
	}
	streamStart := sigOff + 32
	if nextOff > uint64(math.MaxInt64) || nextSize > uint64(sevenZipMaxHeaderBytes) {
		return szArchiveMeta{}, nil
	}
	headerPos := streamStart + int64(nextOff)
	if headerPos < streamStart || headerPos+int64(nextSize) > mr.size {
		return szArchiveMeta{}, nil
	}
	headerBytes := make([]byte, int(nextSize))
	if len(headerBytes) > 0 {
		if _, err := io.ReadFull(io.NewSectionReader(mr, headerPos, int64(nextSize)), headerBytes); err != nil {
			return szArchiveMeta{}, nil
		}
	}
	if crc32.ChecksumIEEE(headerBytes) != nextCRC {
		return szArchiveMeta{}, nil
	}

	br := bytes.NewReader(headerBytes)
	id, err := br.ReadByte()
	if err != nil {
		return szArchiveMeta{}, nil
	}
	switch id {
	case szIDHeader:
		filesMeta, ok := szParseHeader(br)
		if !ok {
			return szArchiveMeta{}, nil
		}
		return szArchiveMeta{parsed: true, files: filesMeta}, nil
	case szIDEncodedHeader:
		si, ok := szParseStreamsInfo(br)
		if !ok || si == nil || si.unpackInfo == nil || len(si.unpackInfo.folders) != 1 {
			return szArchiveMeta{}, nil
		}
		f := si.unpackInfo.folders[0]
		for _, c := range f.coders {
			if bytes.Equal(c.id, sevenZipAESCoderID) {
				return szArchiveMeta{headerEncrypted: true}, nil
			}
		}
		decoded, ok := szDecodeHeaderStream(mr, streamStart, mr.size, si)
		if !ok {
			return szArchiveMeta{}, nil
		}
		dbr := bytes.NewReader(decoded)
		hid, err := dbr.ReadByte()
		if err != nil || hid != szIDHeader {
			return szArchiveMeta{}, nil
		}
		filesMeta, ok := szParseHeader(dbr)
		if !ok {
			return szArchiveMeta{}, nil
		}
		return szArchiveMeta{parsed: true, files: filesMeta}, nil
	default:
		return szArchiveMeta{}, nil
	}
}

func szDecodeHeaderStream(r io.ReaderAt, streamStart, totalSize int64, si *szStreamsInfo) ([]byte, bool) {
	if si.packInfo == nil || len(si.packInfo.sizes) != 1 || len(si.unpackInfo.folders) != 1 {
		return nil, false
	}
	f := si.unpackInfo.folders[0]
	if len(f.coders) != 1 || len(f.unpackSizes) != 1 {
		return nil, false
	}
	if si.packInfo.position > uint64(math.MaxInt64) || si.packInfo.sizes[0] > uint64(math.MaxInt64) {
		return nil, false
	}
	unpackSize := f.unpackSizes[0]
	if unpackSize > uint64(sevenZipMaxHeaderBytes) {
		return nil, false
	}
	off := streamStart + int64(si.packInfo.position)
	packedSize := int64(si.packInfo.sizes[0])
	if off < streamStart || off+packedSize > totalSize {
		return nil, false
	}
	src := io.NewSectionReader(r, off, packedSize)
	c := f.coders[0]
	var dec io.Reader
	switch {
	case bytes.Equal(c.id, sevenZipCopyCoderID):
		dec = src
	case bytes.Equal(c.id, sevenZipLZMACoderID):
		if len(c.properties) != 5 {
			return nil, false
		}
		var hdr [13]byte
		copy(hdr[:5], c.properties)
		binary.LittleEndian.PutUint64(hdr[5:], unpackSize)
		lr, err := lzma.NewReader(io.MultiReader(bytes.NewReader(hdr[:]), bufio.NewReader(src)))
		if err != nil {
			return nil, false
		}
		dec = lr
	case bytes.Equal(c.id, sevenZipLZMA2CoderID):
		if len(c.properties) != 1 || c.properties[0] > 40 {
			return nil, false
		}
		cfg := lzma.Reader2Config{
			DictCap: (2 | (int(c.properties[0]) & 1)) << (c.properties[0]/2 + 11),
		}
		if err := cfg.Verify(); err != nil {
			return nil, false
		}
		lr, err := cfg.NewReader2(bufio.NewReader(src))
		if err != nil {
			return nil, false
		}
		dec = lr
	default:
		return nil, false
	}
	data, err := io.ReadAll(io.LimitReader(dec, sevenZipMaxHeaderBytes+1))
	if err != nil || int64(len(data)) > sevenZipMaxHeaderBytes {
		return nil, false
	}
	if uint64(len(data)) != unpackSize {
		return nil, false
	}
	if len(si.unpackInfo.crcDefined) > 0 && si.unpackInfo.crcDefined[0] {
		if crc32.ChecksumIEEE(data) != si.unpackInfo.crcs[0] {
			return nil, false
		}
	}
	return data, true
}

type szByteReader interface {
	io.Reader
	io.ByteReader
}

type szPackInfo struct {
	position uint64
	streams  uint64
	sizes    []uint64
}

type szCoder struct {
	id         []byte
	in, out    uint64
	properties []byte
}

type szFolder struct {
	coders        []szCoder
	in, out       uint64
	packedStreams uint64
	unpackSizes   []uint64
	encrypted     bool
}

type szUnpackInfo struct {
	folders    []szFolder
	crcDefined []bool
	crcs       []uint32
}

type szSubStreamsInfo struct {
	streams    []uint64
	crcDefined []bool
}

type szStreamsInfo struct {
	packInfo       *szPackInfo
	unpackInfo     *szUnpackInfo
	subStreamsInfo *szSubStreamsInfo
}

func szReadUint64(r io.ByteReader) (uint64, bool) {
	b, err := r.ReadByte()
	if err != nil {
		return 0, false
	}
	l := bits.LeadingZeros8(^b)
	var v uint64
	if l < 7 {
		v |= uint64(b&((1<<(8-l))-1)) << (8 * l)
	}
	for i := range l {
		nb, err := r.ReadByte()
		if err != nil {
			return 0, false
		}
		v |= uint64(nb) << (8 * i)
	}
	return v, true
}

func szReadBool(r io.ByteReader, count uint64) ([]bool, bool) {
	if count == 0 || count > sevenZipMaxCount {
		return nil, false
	}
	out := make([]bool, 0, min(count, 1024))
	var b, mask byte
	for range count {
		if mask == 0 {
			var err error
			b, err = r.ReadByte()
			if err != nil {
				return nil, false
			}
			mask = 0x80
		}
		out = append(out, b&mask != 0)
		mask >>= 1
	}
	return out, true
}

func szReadOptionalBool(r io.ByteReader, count uint64) ([]bool, bool) {
	if count == 0 || count > sevenZipMaxCount {
		return nil, false
	}
	all, err := r.ReadByte()
	if err != nil {
		return nil, false
	}
	if all == 0 {
		return szReadBool(r, count)
	}
	out := make([]bool, count)
	for i := range out {
		out[i] = true
	}
	return out, true
}

func szReadCRC(r szByteReader, count uint64) ([]bool, []uint32, bool) {
	defined, ok := szReadOptionalBool(r, count)
	if !ok {
		return nil, nil, false
	}
	crcs := make([]uint32, count)
	for i, d := range defined {
		if d {
			if err := binary.Read(r, binary.LittleEndian, &crcs[i]); err != nil {
				return nil, nil, false
			}
		}
	}
	return defined, crcs, true
}

func szParsePackInfo(r szByteReader) (*szPackInfo, bool) {
	p := &szPackInfo{}
	var ok bool
	if p.position, ok = szReadUint64(r); !ok {
		return nil, false
	}
	if p.streams, ok = szReadUint64(r); !ok || p.streams == 0 || p.streams > sevenZipMaxCount {
		return nil, false
	}
	id, err := r.ReadByte()
	if err != nil {
		return nil, false
	}
	if id == szIDSize {
		p.sizes = make([]uint64, 0, min(p.streams, 1024))
		for range p.streams {
			sz, ok := szReadUint64(r)
			if !ok {
				return nil, false
			}
			p.sizes = append(p.sizes, sz)
		}
		if id, err = r.ReadByte(); err != nil {
			return nil, false
		}
	}
	if id == szIDCRC {
		if _, _, ok := szReadCRC(r, p.streams); !ok {
			return nil, false
		}
		if id, err = r.ReadByte(); err != nil {
			return nil, false
		}
	}
	if id != szIDEnd {
		return nil, false
	}
	return p, true
}

func szParseFolder(r szByteReader) (szFolder, bool) {
	var f szFolder
	numCoders, ok := szReadUint64(r)
	if !ok || numCoders == 0 || numCoders > sevenZipMaxCount {
		return f, false
	}
	f.coders = make([]szCoder, 0, min(numCoders, 16))
	for range numCoders {
		v, err := r.ReadByte()
		if err != nil {
			return f, false
		}
		idLen := int(v & 0x0F)
		c := szCoder{id: make([]byte, idLen), in: 1, out: 1}
		if idLen > 0 {
			if _, err := io.ReadFull(r, c.id); err != nil {
				return f, false
			}
		}
		if bytes.Equal(c.id, sevenZipAESCoderID) {
			f.encrypted = true
		}
		if v&0x10 != 0 {
			if c.in, ok = szReadUint64(r); !ok || c.in == 0 || c.in > sevenZipMaxCount {
				return f, false
			}
			if c.out, ok = szReadUint64(r); !ok || c.out == 0 || c.out > sevenZipMaxCount {
				return f, false
			}
		}
		if v&0x20 != 0 {
			propSize, ok := szReadUint64(r)
			if !ok || propSize == 0 || propSize > sevenZipMaxHeaderBytes {
				return f, false
			}
			c.properties = make([]byte, propSize)
			if _, err := io.ReadFull(r, c.properties); err != nil {
				return f, false
			}
		}
		f.in += c.in
		f.out += c.out
		f.coders = append(f.coders, c)
	}
	if f.in == 0 || f.out == 0 || f.in < f.out {
		return f, false
	}
	bindPairs := f.out - 1
	for range bindPairs {
		if _, ok := szReadUint64(r); !ok {
			return f, false
		}
		if _, ok := szReadUint64(r); !ok {
			return f, false
		}
	}
	f.packedStreams = f.in - bindPairs
	if f.packedStreams > 1 {
		for range f.packedStreams {
			if _, ok := szReadUint64(r); !ok {
				return f, false
			}
		}
	}
	return f, true
}

func szParseUnpackInfo(r szByteReader) (*szUnpackInfo, bool) {
	if id, err := r.ReadByte(); err != nil || id != szIDFolder {
		return nil, false
	}
	count, ok := szReadUint64(r)
	if !ok || count == 0 || count > sevenZipMaxCount {
		return nil, false
	}
	external, err := r.ReadByte()
	if err != nil || external != 0 {
		return nil, false
	}
	u := &szUnpackInfo{folders: make([]szFolder, 0, min(count, 1024))}
	for range count {
		f, ok := szParseFolder(r)
		if !ok {
			return nil, false
		}
		u.folders = append(u.folders, f)
	}
	if id, err := r.ReadByte(); err != nil || id != szIDCodersUnpackSize {
		return nil, false
	}
	for i := range u.folders {
		total := u.folders[i].out
		sizes := make([]uint64, total)
		for j := range sizes {
			sz, ok := szReadUint64(r)
			if !ok {
				return nil, false
			}
			sizes[j] = sz
		}
		u.folders[i].unpackSizes = sizes
	}
	id, err := r.ReadByte()
	if err != nil {
		return nil, false
	}
	if id == szIDCRC {
		var ok bool
		if u.crcDefined, u.crcs, ok = szReadCRC(r, count); !ok {
			return nil, false
		}
		if id, err = r.ReadByte(); err != nil {
			return nil, false
		}
	}
	if id != szIDEnd {
		return nil, false
	}
	return u, true
}

func szParseSubStreamsInfo(r szByteReader, folders []szFolder) (*szSubStreamsInfo, bool) {
	s := &szSubStreamsInfo{streams: make([]uint64, len(folders))}
	id, err := r.ReadByte()
	if err != nil {
		return nil, false
	}
	if id == szIDNumUnpackStream {
		for i := range s.streams {
			n, ok := szReadUint64(r)
			if !ok {
				return nil, false
			}
			s.streams[i] = n
		}
		if id, err = r.ReadByte(); err != nil {
			return nil, false
		}
	} else {
		for i := range s.streams {
			s.streams[i] = 1
		}
	}
	var totalFiles uint64
	for _, n := range s.streams {
		if n > sevenZipMaxCount-totalFiles {
			return nil, false
		}
		totalFiles += n
	}
	if id == szIDSize {
		for _, n := range s.streams {
			if n == 0 {
				continue
			}
			for j := uint64(1); j < n; j++ {
				if _, ok := szReadUint64(r); !ok {
					return nil, false
				}
			}
		}
		if id, err = r.ReadByte(); err != nil {
			return nil, false
		}
	}
	if id == szIDCRC {
		var ok bool
		if s.crcDefined, _, ok = szReadCRC(r, totalFiles); !ok {
			return nil, false
		}
		if id, err = r.ReadByte(); err != nil {
			return nil, false
		}
	}
	if id != szIDEnd {
		return nil, false
	}
	return s, true
}

func szParseStreamsInfo(r szByteReader) (*szStreamsInfo, bool) {
	si := &szStreamsInfo{}
	id, err := r.ReadByte()
	if err != nil {
		return nil, false
	}
	if id == szIDPackInfo {
		var ok bool
		if si.packInfo, ok = szParsePackInfo(r); !ok {
			return nil, false
		}
		if id, err = r.ReadByte(); err != nil {
			return nil, false
		}
	}
	if id == szIDUnpackInfo {
		var ok bool
		if si.unpackInfo, ok = szParseUnpackInfo(r); !ok {
			return nil, false
		}
		if id, err = r.ReadByte(); err != nil {
			return nil, false
		}
	}
	if id == szIDSubStreamsInfo {
		if si.unpackInfo == nil {
			return nil, false
		}
		var ok bool
		if si.subStreamsInfo, ok = szParseSubStreamsInfo(r, si.unpackInfo.folders); !ok {
			return nil, false
		}
		if id, err = r.ReadByte(); err != nil {
			return nil, false
		}
	}
	if id != szIDEnd {
		return nil, false
	}
	return si, true
}

func szParseHeader(r szByteReader) ([]szFileMeta, bool) {
	id, err := r.ReadByte()
	if err != nil {
		return nil, false
	}
	if id == szIDArchiveProperties || id == szIDAdditionalStreams {
		return nil, false
	}
	var si *szStreamsInfo
	if id == szIDMainStreamsInfo {
		var ok bool
		if si, ok = szParseStreamsInfo(r); !ok {
			return nil, false
		}
		if id, err = r.ReadByte(); err != nil {
			return nil, false
		}
	}
	var emptyStream, emptyFile []bool
	var fileCount uint64
	if id == szIDFilesInfo {
		var ok bool
		fileCount, ok = szReadUint64(r)
		if !ok || fileCount == 0 || fileCount > sevenZipMaxCount {
			return nil, false
		}
		var emptyCount uint64
		for {
			prop, err := r.ReadByte()
			if err != nil {
				return nil, false
			}
			if prop == szIDEnd {
				break
			}
			length, ok := szReadUint64(r)
			if !ok || length > uint64(sevenZipMaxHeaderBytes) {
				return nil, false
			}
			switch prop {
			case szIDEmptyStream:
				emptyStream, ok = szReadBool(r, fileCount)
				if !ok {
					return nil, false
				}
				for _, e := range emptyStream {
					if e {
						emptyCount++
					}
				}
			case szIDEmptyFile:
				emptyFile, ok = szReadBool(r, emptyCount)
				if !ok {
					return nil, false
				}
			case szIDStartPos:
				return nil, false
			default:
				if _, err := io.CopyN(io.Discard, r, int64(length)); err != nil {
					return nil, false
				}
			}
		}
		if id, err = r.ReadByte(); err != nil {
			return nil, false
		}
	}
	if id != szIDEnd {
		return nil, false
	}

	// Precompute each folder's starting packed-stream index.
	var folderPackStart []int
	if si != nil && si.unpackInfo != nil {
		folderPackStart = make([]int, len(si.unpackInfo.folders))
		pos := 0
		for i, f := range si.unpackInfo.folders {
			folderPackStart[i] = pos
			pos += int(f.packedStreams)
		}
	}

	out := make([]szFileMeta, fileCount)
	emptyIdx := 0
	streamIdx := 0
	for i := range out {
		if i < len(emptyStream) && emptyStream[i] {
			isEmptyFile := emptyIdx < len(emptyFile) && emptyFile[emptyIdx]
			emptyIdx++
			if !isEmptyFile {
				out[i].isDir = true
			} else {
				// Empty files hold 0 bytes on disk and no packed stream.
				out[i].hasCompressedSize = true
			}
			continue
		}
		if si != nil && si.unpackInfo != nil && len(si.unpackInfo.folders) > 0 {
			folderIdx := 0
			streamsInFolder := uint64(1)
			if si.subStreamsInfo != nil {
				var total uint64
				for folderIdx, streamsInFolder = range si.subStreamsInfo.streams {
					total += streamsInFolder
					if uint64(streamIdx) < total {
						break
					}
				}
			}
			if folderIdx < len(si.unpackInfo.folders) {
				f := si.unpackInfo.folders[folderIdx]
				out[i].encrypted = f.encrypted
				if streamsInFolder == 1 && si.packInfo != nil && len(si.packInfo.sizes) > 0 {
					start := folderPackStart[folderIdx]
					end := start + int(f.packedStreams)
					if end <= len(si.packInfo.sizes) {
						var sum uint64
						for _, sz := range si.packInfo.sizes[start:end] {
							sum += sz
						}
						out[i].compressedSize = sum
						out[i].hasCompressedSize = true
					}
				}
				// Match bodgit/sevenzip FileFolderAndSize CRC32 precedence.
				if streamsInFolder == 1 && len(si.unpackInfo.crcDefined) > folderIdx {
					out[i].hasCRC32 = si.unpackInfo.crcDefined[folderIdx]
				} else if si.subStreamsInfo != nil && len(si.subStreamsInfo.crcDefined) > streamIdx {
					out[i].hasCRC32 = si.subStreamsInfo.crcDefined[streamIdx]
				}
			}
		}
		streamIdx++
	}
	return out, true
}
