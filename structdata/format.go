// Package structdata reads structured text files (JSON, JSONL, XML, INI, CSV)
// without losing their encoding, BOM, line endings or layout.
package structdata

import (
	"bytes"
	"errors"
	"fmt"
	"path/filepath"
	"strings"
)

// Format is a supported structured text format.
type Format string

const (
	FormatJSON  Format = "json"
	FormatJSONL Format = "jsonl"
	FormatXML   Format = "xml"
	FormatINI   Format = "ini"
)

// ErrEmptyFile is returned for a file with no content.
var ErrEmptyFile = errors.New("file is empty")

// ErrUnknownFormat is returned when neither the name nor the extension names a format.
var ErrUnknownFormat = errors.New("unknown structured data format")

// BinaryError reports a file refused as non-text.
type BinaryError struct{ Reason string }

func (e *BinaryError) Error() string { return "binary file refused: " + e.Reason }

var formatByExtension = map[string]Format{
	".json":  FormatJSON,
	".jsonl": FormatJSONL, ".ndjson": FormatJSONL,
	".xml": FormatXML, ".xaml": FormatXML, ".wxs": FormatXML, ".wxl": FormatXML, ".config": FormatXML,
	".csproj": FormatXML, ".vbproj": FormatXML, ".svg": FormatXML, ".plist": FormatXML,
	".ini": FormatINI, ".cfg": FormatINI, ".conf": FormatINI, ".inf": FormatINI,
	".csv": FormatCSV,
}

// DetectFormat returns the format named by explicit, or the one of path's extension
// when explicit is empty.
func DetectFormat(path, explicit string) (Format, error) {
	if name := strings.ToLower(strings.TrimSpace(explicit)); name != "" {
		switch f := Format(name); f {
		case FormatJSON, FormatJSONL, FormatXML, FormatINI, FormatCSV:
			return f, nil
		}
		return "", fmt.Errorf("%w %q (supported: json, jsonl, xml, ini, csv)", ErrUnknownFormat, explicit)
	}
	ext := strings.ToLower(filepath.Ext(path))
	if f, ok := formatByExtension[ext]; ok {
		return f, nil
	}
	return "", fmt.Errorf("%w: extension %q; name the format explicitly", ErrUnknownFormat, ext)
}

// nonTextExtensions mirrors the list in cmd/filedo/text_codec.go.
var nonTextExtensions = func() map[string]bool {
	m := map[string]bool{}
	for _, ext := range strings.Fields(`.pdf .doc .docx .xls .xlsx .ppt .pptx .odt .ods .odp .rtf .epub
		.png .jpg .jpeg .gif .bmp .webp .ico .tif .tiff .heic .avif .psd
		.mp3 .wav .flac .ogg .m4a .mp4 .mkv .avi .mov .webm
		.zip .7z .rar .gz .bz2 .xz .tar .cab .msi .msix
		.exe .dll .sys .obj .lib .pdb .so .dylib .class .jar .pyc
		.sqlite .db .fd-sec .fdd .vhd .vhdx .iso .ttf .otf .woff .woff2`) {
		m[ext] = true
	}
	return m
}()

// CheckContent refuses an empty file and a non-text one. A file that starts with a
// UTF-16 or UTF-32 byte order mark is not judged by its NUL bytes.
func CheckContent(path string, raw []byte) error {
	ext := strings.ToLower(filepath.Ext(path))
	if nonTextExtensions[ext] {
		return &BinaryError{Reason: "non-text format " + ext}
	}
	if len(raw) == 0 {
		return ErrEmptyFile
	}
	if bytes.HasPrefix(raw, []byte{0xFF, 0xFE}) || bytes.HasPrefix(raw, []byte{0xFE, 0xFF}) ||
		bytes.HasPrefix(raw, []byte{0, 0, 0xFE, 0xFF}) {
		return nil
	}
	if bytes.IndexByte(raw, 0) >= 0 {
		return &BinaryError{Reason: "contains NUL byte"}
	}
	sample := raw[:min(len(raw), 65536)]
	ctrl := 0
	for _, b := range sample {
		if b < 0x09 || b == 0x0B || b == 0x0C || (b >= 0x0E && b <= 0x1F) {
			ctrl++
		}
	}
	if ctrl*10 > len(sample) {
		return &BinaryError{Reason: "binary control bytes"}
	}
	return nil
}
