//go:build windows

package main

import (
	"bytes"
	"encoding/binary"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"unicode/utf16"
	"unicode/utf8"

	"golang.org/x/text/encoding/charmap"
)

// Shared text encoding, binary/document refusal, line-ending analysis, and
// exact line-ending-aware replacement helpers (FILEDO-0300).

const (
	maxTextReplaceFileBytes = 64 * 1024 * 1024
	maxTextInfoFileBytes    = 128 * 1024 * 1024
	binaryHeadProbeBytes    = 8192
	maxBrokenLineSamples    = 10
	binaryReasonNUL         = "contains NUL byte"
)

type textEncoding struct {
	Name string `json:"name"`
	BOM  bool   `json:"bom"`
}

type textBrokenSummary struct {
	InvalidUTF8Count int   `json:"invalidUtf8Count,omitempty"`
	InvalidUTF8Lines []int `json:"invalidUtf8Lines,omitempty"`
	ReplacementCount int   `json:"replacementCount,omitempty"`
	ReplacementLines []int `json:"replacementLines,omitempty"`
	StrayBOMCount    int   `json:"strayBomCount,omitempty"`
	StrayBOMLines    []int `json:"strayBomLines,omitempty"`
	ControlCharCount int   `json:"controlCharCount,omitempty"`
	ControlCharLines []int `json:"controlCharLines,omitempty"`
	LoneSurrogateCnt int   `json:"loneSurrogateCount,omitempty"`
	LoneSurrogateLns []int `json:"loneSurrogateLines,omitempty"`
	OddUTF16Bytes    bool  `json:"oddUtf16Bytes,omitempty"`
	C1Count          int   `json:"c1Count,omitempty"`
	C1Lines          []int `json:"c1Lines,omitempty"`
	// NUL characters are also control characters in decoded text, so Total
	// leaves them out. A file refused as binary for its NUL bytes carries
	// only this pair and keeps hasBroken false.
	NulCount int   `json:"nulCount,omitempty"`
	NulLines []int `json:"nulLines,omitempty"`
}

func (b textBrokenSummary) Total() int {
	extra := 0
	if b.OddUTF16Bytes {
		extra = 1
	}
	return b.InvalidUTF8Count + b.ReplacementCount + b.StrayBOMCount + b.ControlCharCount + b.LoneSurrogateCnt + b.C1Count + extra
}

func (b textBrokenSummary) Describe() string {
	var parts []string
	if b.InvalidUTF8Count > 0 {
		parts = append(parts, fmt.Sprintf("invalid UTF-8 (%d, lines %s)", b.InvalidUTF8Count, formatIntSlice(b.InvalidUTF8Lines)))
	}
	if b.ReplacementCount > 0 {
		parts = append(parts, fmt.Sprintf("U+FFFD replacement char (%d, lines %s)", b.ReplacementCount, formatIntSlice(b.ReplacementLines)))
	}
	if b.StrayBOMCount > 0 {
		parts = append(parts, fmt.Sprintf("stray BOM U+FEFF (%d, lines %s)", b.StrayBOMCount, formatIntSlice(b.StrayBOMLines)))
	}
	if b.ControlCharCount > 0 {
		parts = append(parts, fmt.Sprintf("control chars (%d, lines %s)", b.ControlCharCount, formatIntSlice(b.ControlCharLines)))
	}
	if b.LoneSurrogateCnt > 0 {
		parts = append(parts, fmt.Sprintf("lone UTF-16 surrogates (%d, lines %s)", b.LoneSurrogateCnt, formatIntSlice(b.LoneSurrogateLns)))
	}
	if b.OddUTF16Bytes {
		parts = append(parts, "odd trailing byte in UTF-16 stream")
	}
	if b.C1Count > 0 {
		parts = append(parts, fmt.Sprintf("C1 control chars (%d, lines %s)", b.C1Count, formatIntSlice(b.C1Lines)))
	}
	if b.NulCount > 0 {
		parts = append(parts, fmt.Sprintf("NUL (%d, lines %s)", b.NulCount, formatIntSlice(b.NulLines)))
	}
	return strings.Join(parts, "; ")
}

type textFileAnalysis struct {
	Path            string            `json:"path"`
	SizeBytes       int64             `json:"sizeBytes"`
	Binary          bool              `json:"binary"`
	BinaryReason    string            `json:"binaryReason,omitempty"`
	Encoding        textEncoding      `json:"encoding"`
	LineEndings     string            `json:"lineEndings"` // crlf, lf, cr, mixed, none, binary
	Mixed           bool              `json:"mixed"`
	TrailingNewline string            `json:"trailingNewline"` // crlf, lf, cr, none
	CRLFCount       int               `json:"crlfCount"`
	LFCount         int               `json:"lfCount"`
	CRCount         int               `json:"crCount"`
	LineCount       int               `json:"lineCount"`
	HasBroken       bool              `json:"hasBroken"`
	Broken          textBrokenSummary `json:"broken,omitempty"`
}

type textMatch struct {
	OrigStart int
	OrigEnd   int
	Line      int
}

type textDiffHunk struct {
	BeforeStartLine int      `json:"beforeStartLine"`
	AfterStartLine  int      `json:"afterStartLine"`
	BeforeLines     []string `json:"beforeLines"`
	AfterLines      []string `json:"afterLines"`
}

var nonTextExtensions = map[string]string{
	".pdf":    "PDF document",
	".doc":    "Word document",
	".docx":   "Word document",
	".xls":    "Excel workbook",
	".xlsx":   "Excel workbook",
	".ppt":    "PowerPoint presentation",
	".pptx":   "PowerPoint presentation",
	".odt":    "OpenDocument text",
	".ods":    "OpenDocument spreadsheet",
	".odp":    "OpenDocument presentation",
	".rtf":    "RTF document",
	".epub":   "EPUB book",
	".png":    "PNG image",
	".jpg":    "JPEG image",
	".jpeg":   "JPEG image",
	".gif":    "GIF image",
	".bmp":    "BMP image",
	".webp":   "WebP image",
	".ico":    "ICO icon",
	".tif":    "TIFF image",
	".tiff":   "TIFF image",
	".heic":   "HEIC image",
	".avif":   "AVIF image",
	".psd":    "Photoshop image",
	".mp3":    "MP3 audio",
	".wav":    "WAV audio",
	".flac":   "FLAC audio",
	".ogg":    "Ogg media",
	".m4a":    "M4A audio",
	".mp4":    "MP4 video",
	".mkv":    "Matroska video",
	".avi":    "AVI video",
	".mov":    "MOV video",
	".webm":   "WebM video",
	".zip":    "ZIP archive",
	".7z":     "7z archive",
	".rar":    "RAR archive",
	".gz":     "gzip archive",
	".bz2":    "bzip2 archive",
	".xz":     "XZ archive",
	".tar":    "TAR archive",
	".cab":    "CAB archive",
	".msi":    "Windows Installer package",
	".msix":   "MSIX package",
	".exe":    "Windows executable",
	".dll":    "Windows library",
	".sys":    "Windows driver",
	".obj":    "object file",
	".lib":    "static library",
	".pdb":    "debug symbols",
	".so":     "shared object",
	".dylib":  "dynamic library",
	".class":  "Java bytecode",
	".jar":    "Java archive",
	".pyc":    "Python bytecode",
	".sqlite": "SQLite database",
	".db":     "database file",
	".fd-sec": "FileDO secure container",
	".fdd":    "FileDO virtual disk",
	".vhd":    "virtual disk image",
	".vhdx":   "virtual disk image",
	".iso":    "disc image",
	".ttf":    "TrueType font",
	".otf":    "OpenType font",
	".woff":   "WOFF font",
	".woff2":  "WOFF2 font",
}

func hasUnicodeMultiByteBOM(b []byte) bool {
	if len(b) >= 4 {
		if (b[0] == 0xFF && b[1] == 0xFE && b[2] == 0x00 && b[3] == 0x00) ||
			(b[0] == 0x00 && b[1] == 0x00 && b[2] == 0xFE && b[3] == 0xFF) {
			return true
		}
	}
	if len(b) >= 2 {
		if (b[0] == 0xFF && b[1] == 0xFE) || (b[0] == 0xFE && b[1] == 0xFF) {
			return true
		}
	}
	return false
}

// detectBinaryReason refuses documents, pictures, archives, executables and
// raw binary payloads without guessing.
func detectBinaryReason(path string, head []byte, full []byte) (bool, string) {
	ext := strings.ToLower(filepath.Ext(path))
	if desc, ok := nonTextExtensions[ext]; ok {
		return true, fmt.Sprintf("non-text format %s (%s)", ext, desc)
	}

	if len(head) == 0 && len(full) > 0 {
		n := len(full)
		if n > binaryHeadProbeBytes {
			n = binaryHeadProbeBytes
		}
		head = full[:n]
	}

	if !hasUnicodeMultiByteBOM(head) {
		switch {
		case bytes.HasPrefix(head, []byte("%PDF-")):
			return true, "PDF signature"
		case bytes.HasPrefix(head, []byte(`{\rtf`)):
			return true, "RTF document signature"
		case bytes.HasPrefix(head, []byte{0x89, 'P', 'N', 'G', '\r', '\n', 0x1A, '\n'}):
			return true, "PNG image signature"
		case bytes.HasPrefix(head, []byte{0xFF, 0xD8, 0xFF}):
			return true, "JPEG image signature"
		case bytes.HasPrefix(head, []byte("GIF87a")) || bytes.HasPrefix(head, []byte("GIF89a")):
			return true, "GIF image signature"
		case len(head) >= 14 && head[0] == 'B' && head[1] == 'M' &&
			binary.LittleEndian.Uint16(head[6:8]) == 0 && binary.LittleEndian.Uint16(head[8:10]) == 0 &&
			(len(full) == 0 || int(binary.LittleEndian.Uint32(head[2:6])) == len(full)):
			return true, "BMP image signature"
		case len(head) >= 12 && bytes.HasPrefix(head, []byte("RIFF")) &&
			(bytes.Equal(head[8:12], []byte("WAVE")) || bytes.Equal(head[8:12], []byte("WEBP")) || bytes.Equal(head[8:12], []byte("AVI "))):
			return true, fmt.Sprintf("RIFF/%s binary signature", string(head[8:12]))
		case bytes.HasPrefix(head, []byte{'P', 'K', 0x03, 0x04}) || bytes.HasPrefix(head, []byte{'P', 'K', 0x05, 0x06}):
			return true, "ZIP/OOXML container signature"
		case len(head) >= 64 && head[0] == 'M' && head[1] == 'Z' && bytes.IndexByte(head, 0) >= 0:
			return true, "Windows PE/MZ executable signature"
		case bytes.HasPrefix(head, []byte{0x7F, 'E', 'L', 'F'}):
			return true, "ELF binary signature"
		case bytes.HasPrefix(head, []byte("SQLite format 3\x00")):
			return true, "SQLite database signature"
		case bytes.HasPrefix(head, []byte{'7', 'z', 0xBC, 0xAF, 0x27, 0x1C}):
			return true, "7z archive signature"
		case bytes.HasPrefix(head, []byte("Rar!")):
			return true, "RAR archive signature"
		case bytes.HasPrefix(head, []byte{0x1F, 0x8B}):
			return true, "gzip archive signature"
		case bytes.HasPrefix(head, []byte("BZh")):
			return true, "bzip2 archive signature"
		case bytes.HasPrefix(head, []byte{0xFD, '7', 'z', 'X', 'Z', 0x00}):
			return true, "XZ archive signature"
		case bytes.HasPrefix(head, []byte{0xD0, 0xCF, 0x11, 0xE0, 0xA1, 0xB1, 0x1A, 0xE1}):
			return true, "OLE2/Compound binary signature"
		case bytes.HasPrefix(head, []byte("OggS")):
			return true, "Ogg media signature"
		case bytes.HasPrefix(head, []byte("fLaC")):
			return true, "FLAC audio signature"
		case bytes.HasPrefix(head, []byte("ID3")):
			return true, "MP3/ID3 audio signature"
		case bytes.HasPrefix(head, []byte("wOFF")) || bytes.HasPrefix(head, []byte("wOF2")):
			return true, "WOFF font signature"
		case len(head) >= 12 && bytes.Equal(head[4:8], []byte("ftyp")):
			return true, "ISO BMFF/MP4 media signature"
		}
	}

	sample := full
	if len(sample) == 0 {
		sample = head
	}
	if len(sample) == 0 || hasUnicodeMultiByteBOM(sample) {
		return false, ""
	}

	if bytes.IndexByte(sample, 0) >= 0 {
		return true, binaryReasonNUL
	}

	limit := len(sample)
	if limit > 65536 {
		limit = 65536
	}
	ctrl := 0
	for i := 0; i < limit; i++ {
		b := sample[i]
		if (b < 0x09) || (b >= 0x0B && b <= 0x0C) || (b >= 0x0E && b <= 0x1F) {
			ctrl++
		}
	}
	if limit > 0 && ctrl*10 > limit {
		return true, "binary control bytes"
	}
	return false, ""
}

func resolveExplicitEncoding(name string) (canonical string, cm *charmap.Charmap, err error) {
	switch strings.ToLower(strings.TrimSpace(name)) {
	case "":
		return "", nil, nil
	case "utf-8", "utf8":
		return "utf-8", nil, nil
	case "utf-16le", "utf16le":
		return "utf-16le", nil, nil
	case "utf-16be", "utf16be":
		return "utf-16be", nil, nil
	case "windows-1251", "cp1251", "win1251":
		return "windows-1251", charmap.Windows1251, nil
	case "windows-1252", "cp1252", "win1252":
		return "windows-1252", charmap.Windows1252, nil
	case "iso-8859-1", "iso8859-1", "latin1":
		return "iso-8859-1", charmap.ISO8859_1, nil
	case "cp866", "ibm866", "866":
		return "cp866", charmap.CodePage866, nil
	case "koi8-r", "koi8r":
		return "koi8-r", charmap.KOI8R, nil
	default:
		return "", nil, exitClassf(10, "unsupported encoding %q (supported: utf-8, utf-16le, utf-16be, windows-1251, windows-1252, iso-8859-1, cp866, koi8-r)", name)
	}
}

func decodeUTF16WithChecks(payload []byte, bigEndian bool) (text string, loneLines []int, loneCount int, oddBytes bool) {
	if len(payload)%2 != 0 {
		oddBytes = true
		payload = payload[:len(payload)-1]
	}
	units := make([]uint16, len(payload)/2)
	for i := 0; i < len(units); i++ {
		if bigEndian {
			units[i] = binary.BigEndian.Uint16(payload[i*2:])
		} else {
			units[i] = binary.LittleEndian.Uint16(payload[i*2:])
		}
	}

	var b strings.Builder
	b.Grow(len(units))
	line := 1
	for i := 0; i < len(units); i++ {
		u := units[i]
		if u >= 0xD800 && u <= 0xDBFF {
			if i+1 < len(units) && units[i+1] >= 0xDC00 && units[i+1] <= 0xDFFF {
				r := utf16.DecodeRune(rune(u), rune(units[i+1]))
				b.WriteRune(r)
				i++
				continue
			}
			loneCount++
			loneLines = appendUniqueLimited(loneLines, line, maxBrokenLineSamples)
			b.WriteRune(utf8.RuneError)
			continue
		}
		if u >= 0xDC00 && u <= 0xDFFF {
			loneCount++
			loneLines = appendUniqueLimited(loneLines, line, maxBrokenLineSamples)
			b.WriteRune(utf8.RuneError)
			continue
		}
		r := rune(u)
		b.WriteRune(r)
		if r == '\n' || (r == '\r' && (i+1 >= len(units) || units[i+1] != '\n')) {
			line++
		}
	}
	return b.String(), loneLines, loneCount, oddBytes
}

func decodeInvalidUTF8Lossy(payload []byte) (text string, invalidCount int, invalidLines []int) {
	var b strings.Builder
	b.Grow(len(payload))
	line := 1
	for i := 0; i < len(payload); {
		r, size := utf8.DecodeRune(payload[i:])
		if r == utf8.RuneError && size == 1 {
			invalidCount++
			invalidLines = appendUniqueLimited(invalidLines, line, maxBrokenLineSamples)
			b.WriteByte(payload[i])
			i++
			continue
		}
		b.WriteRune(r)
		if r == '\n' || (r == '\r' && (i+size >= len(payload) || payload[i+size] != '\n')) {
			line++
		}
		i += size
	}
	return b.String(), invalidCount, invalidLines
}

func decodeTextBytes(raw []byte, explicitEnc string) (text string, enc textEncoding, broken textBrokenSummary, err error) {
	canonExp, cm, err := resolveExplicitEncoding(explicitEnc)
	if err != nil {
		return "", textEncoding{}, broken, err
	}

	if canonExp != "" {
		switch canonExp {
		case "utf-8":
			payload := raw
			bom := false
			if bytes.HasPrefix(raw, []byte{0xEF, 0xBB, 0xBF}) {
				bom = true
				payload = raw[3:]
			}
			if utf8.Valid(payload) {
				text = string(payload)
				enc = textEncoding{Name: "utf-8", BOM: bom}
			} else {
				text, broken.InvalidUTF8Count, broken.InvalidUTF8Lines = decodeInvalidUTF8Lossy(payload)
				enc = textEncoding{Name: "invalid-utf-8", BOM: bom}
			}
		case "utf-16le":
			payload := raw
			bom := false
			if bytes.HasPrefix(raw, []byte{0xFF, 0xFE}) {
				bom = true
				payload = raw[2:]
			}
			text, broken.LoneSurrogateLns, broken.LoneSurrogateCnt, broken.OddUTF16Bytes = decodeUTF16WithChecks(payload, false)
			enc = textEncoding{Name: "utf-16le", BOM: bom}
		case "utf-16be":
			payload := raw
			bom := false
			if bytes.HasPrefix(raw, []byte{0xFE, 0xFF}) {
				bom = true
				payload = raw[2:]
			}
			text, broken.LoneSurrogateLns, broken.LoneSurrogateCnt, broken.OddUTF16Bytes = decodeUTF16WithChecks(payload, true)
			enc = textEncoding{Name: "utf-16be", BOM: bom}
		default:
			decoded, derr := cm.NewDecoder().Bytes(raw)
			if derr != nil {
				return "", textEncoding{}, broken, fmt.Errorf("cannot decode as %s: %w", canonExp, derr)
			}
			text = string(decoded)
			enc = textEncoding{Name: canonExp, BOM: false}
		}
		scanDecodedBrokenChars(text, enc.Name == "invalid-utf-8", &broken)
		return text, enc, broken, nil
	}

	switch {
	case len(raw) >= 4 && raw[0] == 0xFF && raw[1] == 0xFE && raw[2] == 0x00 && raw[3] == 0x00:
		return "", textEncoding{Name: "utf-32le", BOM: true}, broken, nil
	case len(raw) >= 4 && raw[0] == 0x00 && raw[1] == 0x00 && raw[2] == 0xFE && raw[3] == 0xFF:
		return "", textEncoding{Name: "utf-32be", BOM: true}, broken, nil
	case bytes.HasPrefix(raw, []byte{0xEF, 0xBB, 0xBF}):
		payload := raw[3:]
		if utf8.Valid(payload) {
			text = string(payload)
			enc = textEncoding{Name: "utf-8", BOM: true}
		} else {
			text, broken.InvalidUTF8Count, broken.InvalidUTF8Lines = decodeInvalidUTF8Lossy(payload)
			enc = textEncoding{Name: "invalid-utf-8", BOM: true}
		}
	case bytes.HasPrefix(raw, []byte{0xFF, 0xFE}):
		text, broken.LoneSurrogateLns, broken.LoneSurrogateCnt, broken.OddUTF16Bytes = decodeUTF16WithChecks(raw[2:], false)
		enc = textEncoding{Name: "utf-16le", BOM: true}
	case bytes.HasPrefix(raw, []byte{0xFE, 0xFF}):
		text, broken.LoneSurrogateLns, broken.LoneSurrogateCnt, broken.OddUTF16Bytes = decodeUTF16WithChecks(raw[2:], true)
		enc = textEncoding{Name: "utf-16be", BOM: true}
	default:
		if utf8.Valid(raw) {
			text = string(raw)
			enc = textEncoding{Name: "utf-8", BOM: false}
		} else {
			text, broken.InvalidUTF8Count, broken.InvalidUTF8Lines = decodeInvalidUTF8Lossy(raw)
			enc = textEncoding{Name: "invalid-utf-8", BOM: false}
		}
	}

	scanDecodedBrokenChars(text, enc.Name == "invalid-utf-8", &broken)
	return text, enc, broken, nil
}

func scanDecodedBrokenChars(text string, skipLoneUTF8 bool, broken *textBrokenSummary) {
	if !utf8.ValidString(text) {
		scanBrokenCharsByRune(text, skipLoneUTF8, broken)
		return
	}
	// Nearly every byte of a text is harmless, so only those that can begin a
	// finding are decoded, and the line is counted only for a finding.
	line, counted := 1, 0
	at := func(i int) int {
		line += lineBreaksBefore(text, counted, i)
		counted = i
		return line
	}
	for i := 0; i < len(text); i++ {
		if !brokenCharStart[text[i]] {
			continue
		}
		r, _ := utf8.DecodeRuneInString(text[i:])
		switch {
		case r == '\uFFFD' && broken.LoneSurrogateCnt == 0:
			broken.ReplacementCount++
			broken.ReplacementLines = appendUniqueLimited(broken.ReplacementLines, at(i), maxBrokenLineSamples)
		case r == '\uFEFF':
			broken.StrayBOMCount++
			broken.StrayBOMLines = appendUniqueLimited(broken.StrayBOMLines, at(i), maxBrokenLineSamples)
		case r < 0x20 || r == 0x7F:
			broken.ControlCharCount++
			broken.ControlCharLines = appendUniqueLimited(broken.ControlCharLines, at(i), maxBrokenLineSamples)
			if r == 0 {
				broken.NulCount++
				broken.NulLines = appendUniqueLimited(broken.NulLines, at(i), maxBrokenLineSamples)
			}
		case r >= 0x80 && r <= 0x9F:
			broken.C1Count++
			broken.C1Lines = appendUniqueLimited(broken.C1Lines, at(i), maxBrokenLineSamples)
		}
	}
}

// brokenCharStart marks the bytes that can begin a character scanDecodedBrokenChars
// reports: control characters, and the first byte of C1 controls (C2) and of
// U+FFFD and U+FEFF (EF). Neither of the two is ever inside another character.
var brokenCharStart = func() (t [256]bool) {
	for b := range 0x20 {
		t[b] = b != '\t' && b != '\n' && b != '\r'
	}
	t[0x7F], t[0xC2], t[0xEF] = true, true, true
	return t
}()

// lineBreaksBefore counts the line ends (CRLF, LF or CR) that are complete in
// text[from:to]; a CR whose LF follows at to belongs to the next stretch.
func lineBreaksBefore(text string, from, to int) int {
	n := strings.Count(text[from:to], "\n")
	for i := from; ; i++ {
		j := strings.IndexByte(text[i:to], '\r')
		if j < 0 {
			return n
		}
		if i += j; i+1 >= len(text) || text[i+1] != '\n' {
			n++
		}
	}
}

// scanBrokenCharsByRune is the scan of a text that is not valid UTF-8.
func scanBrokenCharsByRune(text string, skipLoneUTF8 bool, broken *textBrokenSummary) {
	line := 1
	for i := 0; i < len(text); {
		r, size := utf8.DecodeRuneInString(text[i:])
		if skipLoneUTF8 && r == utf8.RuneError && size == 1 {
			i++
			continue
		}
		if r == '\uFFFD' && broken.LoneSurrogateCnt == 0 {
			broken.ReplacementCount++
			broken.ReplacementLines = appendUniqueLimited(broken.ReplacementLines, line, maxBrokenLineSamples)
		} else if r == '\uFEFF' {
			broken.StrayBOMCount++
			broken.StrayBOMLines = appendUniqueLimited(broken.StrayBOMLines, line, maxBrokenLineSamples)
		} else if (r >= 0 && r < 0x20 && r != '\t' && r != '\n' && r != '\r') || r == 0x7F {
			broken.ControlCharCount++
			broken.ControlCharLines = appendUniqueLimited(broken.ControlCharLines, line, maxBrokenLineSamples)
			if r == 0 {
				broken.NulCount++
				broken.NulLines = appendUniqueLimited(broken.NulLines, line, maxBrokenLineSamples)
			}
		} else if r >= 0x80 && r <= 0x9F {
			broken.C1Count++
			broken.C1Lines = appendUniqueLimited(broken.C1Lines, line, maxBrokenLineSamples)
		}
		if r == '\n' || (r == '\r' && (i+size >= len(text) || text[i+size] != '\n')) {
			line++
		}
		i += size
	}
}

func encodeTextBytes(text string, enc textEncoding) ([]byte, error) {
	switch enc.Name {
	case "utf-8":
		if enc.BOM {
			out := make([]byte, 3+len(text))
			out[0], out[1], out[2] = 0xEF, 0xBB, 0xBF
			copy(out[3:], text)
			return out, nil
		}
		return []byte(text), nil
	case "utf-16le":
		units := utf16.Encode([]rune(text))
		offset := 0
		if enc.BOM {
			offset = 2
		}
		out := make([]byte, offset+len(units)*2)
		if enc.BOM {
			out[0], out[1] = 0xFF, 0xFE
		}
		for i, u := range units {
			binary.LittleEndian.PutUint16(out[offset+i*2:], u)
		}
		return out, nil
	case "utf-16be":
		units := utf16.Encode([]rune(text))
		offset := 0
		if enc.BOM {
			offset = 2
		}
		out := make([]byte, offset+len(units)*2)
		if enc.BOM {
			out[0], out[1] = 0xFE, 0xFF
		}
		for i, u := range units {
			binary.BigEndian.PutUint16(out[offset+i*2:], u)
		}
		return out, nil
	case "windows-1251", "windows-1252", "iso-8859-1", "cp866", "koi8-r":
		_, cm, err := resolveExplicitEncoding(enc.Name)
		if err != nil {
			return nil, err
		}
		out, err := cm.NewEncoder().Bytes([]byte(text))
		if err != nil {
			return nil, fmt.Errorf("replacement text cannot be encoded in %s: %w", enc.Name, err)
		}
		return out, nil
	default:
		return nil, fmt.Errorf("cannot re-encode unsupported encoding %q", enc.Name)
	}
}

func decodeInputTextFile(path string, explicitEnc string) (string, error) {
	info, err := os.Lstat(path)
	if err != nil {
		return "", preRunError(fmt.Errorf("cannot read %q: %w", path, err))
	}
	if info.IsDir() {
		return "", exitClassf(10, "%q is a folder, expected a text file", path)
	}
	if info.Size() > maxTextReplaceFileBytes {
		return "", exitClassf(10, "%q is too large (%s > 64 MiB)", path, formatBytesInt64(info.Size()))
	}
	raw, err := os.ReadFile(path)
	if err != nil {
		return "", err
	}
	if bin, reason := detectBinaryReason(path, nil, raw); bin {
		return "", &jsonRefusalError{
			code:   10,
			reason: reasonBinaryFile,
			err:    fmt.Errorf("text input file %q looks binary (%s)", path, reason),
		}
	}
	text, enc, broken, err := decodeTextBytes(raw, "")
	if err != nil {
		return "", err
	}
	if enc.Name == "invalid-utf-8" && explicitEnc != "" {
		text, enc, broken, err = decodeTextBytes(raw, explicitEnc)
		if err != nil {
			return "", err
		}
	}
	if enc.Name == "utf-32le" || enc.Name == "utf-32be" || enc.Name == "invalid-utf-8" || broken.LoneSurrogateCnt > 0 || broken.OddUTF16Bytes {
		return "", &jsonRefusalError{
			code:   10,
			reason: reasonEncodingRefused,
			err:    fmt.Errorf("text input file %q has unreadable or unsupported encoding (%s)", path, enc.Name),
		}
	}
	return text, nil
}

func countLineEndings(text string) (crlf, lf, cr int, lineEndings string, mixed bool, trailing string, lineCount int) {
	crlf = strings.Count(text, "\r\n")
	lf = strings.Count(text, "\n") - crlf
	cr = strings.Count(text, "\r") - crlf
	switch {
	case strings.HasSuffix(text, "\r\n"):
		trailing = "crlf"
	case strings.HasSuffix(text, "\n"):
		trailing = "lf"
	case strings.HasSuffix(text, "\r"):
		trailing = "cr"
	default:
		trailing = "none"
	}
	if len(text) == 0 {
		trailing = "none"
		lineCount = 0
	} else {
		breaks := crlf + lf + cr
		if trailing == "none" {
			lineCount = breaks + 1
		} else {
			lineCount = breaks
		}
	}

	kinds := 0
	if crlf > 0 {
		kinds++
	}
	if lf > 0 {
		kinds++
	}
	if cr > 0 {
		kinds++
	}
	switch {
	case kinds == 0:
		lineEndings = "none"
	case kinds > 1:
		lineEndings = "mixed"
		mixed = true
	case crlf > 0:
		lineEndings = "crlf"
	case lf > 0:
		lineEndings = "lf"
	default:
		lineEndings = "cr"
	}
	return crlf, lf, cr, lineEndings, mixed, trailing, lineCount
}

// countNULBytes counts the NUL bytes of a file refused as binary, with the
// lines (CRLF, LF or lone CR) they sit on.
func countNULBytes(raw []byte) (count int, lines []int) {
	line := 1
	for i, c := range raw {
		switch {
		case c == 0:
			count++
			lines = appendUniqueLimited(lines, line, maxBrokenLineSamples)
		case c == '\n' || (c == '\r' && (i+1 >= len(raw) || raw[i+1] != '\n')):
			line++
		}
	}
	return count, lines
}

func analyzeTextBytes(path string, raw []byte, explicitEnc string) (textFileAnalysis, string, error) {
	res := textFileAnalysis{
		Path:            path,
		SizeBytes:       int64(len(raw)),
		LineEndings:     "none",
		TrailingNewline: "none",
	}
	if bin, reason := detectBinaryReason(path, nil, raw); bin {
		res.Binary = true
		res.BinaryReason = reason
		res.Encoding = textEncoding{Name: "binary"}
		res.LineEndings = "binary"
		if reason == binaryReasonNUL {
			res.Broken.NulCount, res.Broken.NulLines = countNULBytes(raw)
		}
		return res, "", nil
	}
	text, enc, broken, err := decodeTextBytes(raw, explicitEnc)
	if err != nil {
		return res, "", err
	}
	res.Encoding = enc
	if enc.Name == "utf-32le" || enc.Name == "utf-32be" {
		res.LineEndings = "unknown"
		return res, "", nil
	}
	crlf, lf, cr, le, mixed, trailing, lines := countLineEndings(text)
	res.CRLFCount = crlf
	res.LFCount = lf
	res.CRCount = cr
	res.LineEndings = le
	res.Mixed = mixed
	res.TrailingNewline = trailing
	res.LineCount = lines
	res.Broken = broken
	res.HasBroken = broken.Total() > 0
	return res, text, nil
}

func dominantEOL(crlf, lf, cr int) string {
	switch {
	case crlf == 0 && lf == 0 && cr == 0:
		return ""
	case crlf >= lf && crlf >= cr:
		return "\r\n"
	case lf >= crlf && lf >= cr:
		return "\n"
	default:
		return "\r"
	}
}

func spanEOL(span string) string {
	crlf, lf, cr, _, _, _, _ := countLineEndings(span)
	return dominantEOL(crlf, lf, cr)
}

func convertEOL(s, eol string) string {
	if eol == "" {
		return s
	}
	var b strings.Builder
	b.Grow(len(s))
	for i := 0; i < len(s); {
		if s[i] == '\r' {
			b.WriteString(eol)
			if i+1 < len(s) && s[i+1] == '\n' {
				i += 2
			} else {
				i++
			}
		} else if s[i] == '\n' {
			b.WriteString(eol)
			i++
		} else {
			b.WriteByte(s[i])
			i++
		}
	}
	return b.String()
}

// canonicalizeEOLWithMap turns CRLF and lone CR into LF while keeping a byte
// offset map back to the original string so splices touch only matched spans.
func canonicalizeEOLWithMap(s string) (canon string, origByteOff []int) {
	var b strings.Builder
	b.Grow(len(s))
	origByteOff = make([]int, 0, len(s)+1)
	for i := 0; i < len(s); {
		origByteOff = append(origByteOff, i)
		if s[i] == '\r' {
			b.WriteByte('\n')
			if i+1 < len(s) && s[i+1] == '\n' {
				i += 2
			} else {
				i++
			}
		} else {
			b.WriteByte(s[i])
			i++
		}
	}
	origByteOff = append(origByteOff, len(s))
	return b.String(), origByteOff
}

func findExactMatches(text, oldText string) []textMatch {
	if oldText == "" {
		return nil
	}
	canonText, origMap := canonicalizeEOLWithMap(text)
	canonOld, _ := canonicalizeEOLWithMap(oldText)
	if canonOld == "" {
		return nil
	}
	var matches []textMatch
	offset := 0
	line := 1
	for {
		rel := strings.Index(canonText[offset:], canonOld)
		if rel < 0 {
			break
		}
		start := offset + rel
		end := start + len(canonOld)
		line += strings.Count(canonText[offset:start], "\n")
		matches = append(matches, textMatch{
			OrigStart: origMap[start],
			OrigEnd:   origMap[end],
			Line:      line,
		})
		line += strings.Count(canonText[start:end], "\n")
		offset = end
	}
	return matches
}

func applyTextReplacement(origText string, matches []textMatch, oldText, newText string, fileDominantEOL string) (string, error) {
	if len(matches) == 0 {
		return origText, nil
	}
	var b strings.Builder
	b.Grow(len(origText))
	cursor := 0
	for _, m := range matches {
		b.WriteString(origText[cursor:m.OrigStart])
		written, err := renderReplacement(origText[m.OrigStart:m.OrigEnd], oldText, newText, fileDominantEOL)
		if err != nil {
			return "", err
		}
		b.WriteString(written)
		cursor = m.OrigEnd
	}
	b.WriteString(origText[cursor:])
	return b.String(), nil
}

// spliceTextMatches puts newText, byte for byte, in place of every match.
func spliceTextMatches(origText string, matches []textMatch, newText string) string {
	var b strings.Builder
	b.Grow(len(origText))
	cursor := 0
	for _, m := range matches {
		b.WriteString(origText[cursor:m.OrigStart])
		b.WriteString(newText)
		cursor = m.OrigEnd
	}
	b.WriteString(origText[cursor:])
	return b.String()
}

func splitDisplayLines(s string) []string {
	if s == "" {
		return nil
	}
	canon, _ := canonicalizeEOLWithMap(s)
	canon = strings.TrimSuffix(canon, "\n")
	return strings.Split(canon, "\n")
}

func buildLineDiffPreview(before, after string, maxHunks int) (hunks []textDiffHunk, truncated bool) {
	if before == after {
		return nil, false
	}
	bLines := splitDisplayLines(before)
	aLines := splitDisplayLines(after)

	prefix := 0
	for prefix < len(bLines) && prefix < len(aLines) && bLines[prefix] == aLines[prefix] {
		prefix++
	}
	suffix := 0
	for suffix < len(bLines)-prefix && suffix < len(aLines)-prefix &&
		bLines[len(bLines)-1-suffix] == aLines[len(aLines)-1-suffix] {
		suffix++
	}

	bEnd := len(bLines) - suffix
	aEnd := len(aLines) - suffix
	if prefix == bEnd && prefix == aEnd {
		// Only trailing newline or line ending differed on last line.
		bEnd = len(bLines)
		aEnd = len(aLines)
		prefix = 0
		if bEnd > 0 {
			prefix = bEnd - 1
		}
	}

	bSub := bLines[prefix:bEnd]
	aSub := aLines[prefix:aEnd]
	// Collapse large unchanged spans inside a multi-spot edit into separate hunks.
	if len(bSub) == len(aSub) && len(bSub) > 6 {
		i := 0
		for i < len(bSub) {
			if bSub[i] == aSub[i] {
				i++
				continue
			}
			start := i
			for i < len(bSub) && bSub[i] != aSub[i] {
				i++
			}
			if maxHunks > 0 && len(hunks) >= maxHunks {
				truncated = true
				break
			}
			hunks = append(hunks, textDiffHunk{
				BeforeStartLine: prefix + start + 1,
				AfterStartLine:  prefix + start + 1,
				BeforeLines:     append([]string(nil), bSub[start:i]...),
				AfterLines:      append([]string(nil), aSub[start:i]...),
			})
		}
		if len(hunks) > 0 {
			return hunks, truncated
		}
	}

	const maxLinesPerHunk = 40
	if len(bSub) > maxLinesPerHunk {
		bSub = bSub[:maxLinesPerHunk]
		truncated = true
	}
	if len(aSub) > maxLinesPerHunk {
		aSub = aSub[:maxLinesPerHunk]
		truncated = true
	}
	hunks = append(hunks, textDiffHunk{
		BeforeStartLine: prefix + 1,
		AfterStartLine:  prefix + 1,
		BeforeLines:     append([]string(nil), bSub...),
		AfterLines:      append([]string(nil), aSub...),
	})
	return hunks, truncated
}

func appendUniqueLimited(dst []int, val int, limit int) []int {
	if len(dst) >= limit {
		return dst
	}
	if len(dst) > 0 && dst[len(dst)-1] == val {
		return dst
	}
	return append(dst, val)
}

func formatIntSlice(vals []int) string {
	if len(vals) == 0 {
		return "none"
	}
	parts := make([]string, len(vals))
	for i, v := range vals {
		parts[i] = fmt.Sprintf("%d", v)
	}
	return strings.Join(parts, ", ")
}
