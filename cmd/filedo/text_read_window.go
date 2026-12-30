//go:build windows

package main

import (
	"encoding/base64"
	"errors"
	"fmt"
	"io"
	"os"
	"strconv"
	"strings"
	"unicode/utf8"

	"golang.org/x/sys/windows"

	"filedo/fsx"
)

// Reading a part of a file by bytes, and its exact bytes (FILEDO-1170, 1171):
//
//	filedo read-text <log> --offset <N> [--length <size>]   N < 0 counts from the end
//	filedo read-text <file> --base64
//
// Only the window is read, so the size of the file does not matter and a
// program that is still writing it is not disturbed. data.nextOffset is where
// the next call goes on.

type readTextWindow struct {
	Offset   int64
	Next     int64
	Base64   string
	isBase64 bool
}

// parseByteOffset reads a whole number of bytes or a size such as 64KB; a
// leading minus counts from the end of the file.
func parseByteOffset(key, raw string) (int64, error) {
	s := strings.TrimSpace(raw)
	sign := int64(1)
	if strings.HasPrefix(s, "-") {
		sign, s = -1, s[1:]
	}
	n, err := strconv.ParseInt(s, 10, 64)
	if err != nil {
		n, err = parseByteSize(s)
	}
	if err != nil || n < 0 {
		return 0, exitClassf(10, "%s expects bytes or a size such as 64KB, with a minus to count from the end, not %q", key, raw)
	}
	return sign * n, nil
}

// openShared opens a file that others may go on writing, renaming or deleting.
func openShared(path string) (*os.File, error) {
	name, err := windows.UTF16PtrFromString(fsx.LongPath(path))
	if err != nil {
		return nil, err
	}
	var f *os.File
	err = withLockRetry(inspectContext(), path, func() error {
		h, oerr := windows.CreateFile(name, windows.GENERIC_READ,
			windows.FILE_SHARE_READ|windows.FILE_SHARE_WRITE|windows.FILE_SHARE_DELETE, nil, windows.OPEN_EXISTING, 0, 0)
		if oerr != nil {
			return &os.PathError{Op: "open", Path: path, Err: oerr}
		}
		f = os.NewFile(uintptr(h), path)
		return nil
	})
	return f, err
}

func loadReadTextWindow(o *readTextOpts, norm string) (*readTextFile, error) {
	in, err := openShared(norm)
	if err != nil {
		return nil, preRunError(err)
	}
	defer in.Close()
	return readTextWindowOf(o, norm, in)
}

// readTextWindowOf reads the window of an open file.
func readTextWindowOf(o *readTextOpts, norm string, in *os.File) (*readTextFile, error) {
	info, err := in.Stat()
	if err != nil {
		return nil, err
	}
	size := info.Size()
	from := o.offset
	if from < 0 {
		from = max(0, size+from)
	}
	from = min(from, size)
	want := size - from
	if o.length > 0 {
		want = min(want, o.length)
	}
	if limit := readTextMaxBytes(o); want > limit {
		return nil, &jsonRefusalError{
			code:        10,
			reason:      reasonFileTooLarge,
			allowOption: "--max-bytes <size>",
			err: fmt.Errorf("read-text refused %q: %s from byte %d exceed limit %s (pass --max-bytes <size> or --length <size>)",
				norm, formatBytesInt64(want), from, formatBytesInt64(limit)),
		}
	}
	raw := make([]byte, want)
	n, err := in.ReadAt(raw, from)
	if err != nil && !errors.Is(err, io.EOF) {
		return nil, err
	}
	raw = raw[:n]

	f := &readTextFile{path: norm, size: size, modTime: info.ModTime(), window: &readTextWindow{Offset: from, Next: from + int64(n)}}
	if o.base64 {
		f.window.isBase64 = true
		f.window.Base64 = base64.StdEncoding.EncodeToString(raw)
		if f.window.Offset == 0 && f.window.Next == size {
			f.version = fileVersionFromBytes(raw)
		}
		return f, nil
	}

	if o.encoding == "" || o.encoding == "utf-8" {
		// A window may begin and end inside a character; it gives whole ones.
		skip := 0
		for from > 0 && skip < len(raw) && skip < utf8.UTFMax-1 && !utf8.RuneStart(raw[skip]) {
			skip++
		}
		cut := cutAtWholeRune(raw)
		if from+int64(n) == size || cut < skip {
			cut = len(raw) // the end of the file cuts nothing
		}
		raw = raw[skip:cut]
		f.window.Offset += int64(skip)
		f.window.Next = f.window.Offset + int64(len(raw))
	}
	if bin, reason := detectReadTextBinary(norm, nil, raw, o.encoding); bin {
		return nil, &jsonRefusalError{
			code:        10,
			reason:      reasonBinaryFile,
			allowOption: "--base64",
			err:         fmt.Errorf("read-text refused %q: binary file (%s)", norm, reason),
		}
	}
	if f.window.Offset == 0 && f.window.Next == size {
		f.version = fileVersionFromBytes(raw)
	}
	return f, f.decode(raw, o.encoding)
}

// cutAtWholeRune returns the length of raw without an unfinished last character.
func cutAtWholeRune(raw []byte) int {
	for i := len(raw) - 1; i >= 0 && i >= len(raw)-utf8.UTFMax; i-- {
		if utf8.RuneStart(raw[i]) {
			if utf8.FullRune(raw[i:]) {
				return len(raw)
			}
			return i
		}
	}
	return len(raw)
}

// decode turns the bytes of a file or a window into its lines.
func (f *readTextFile) decode(raw []byte, encoding string) error {
	decoded, enc, detected, broken, err := decodeReadTextBytes(f.path, raw, encoding)
	if err != nil {
		return err
	}
	f.enc, f.detected, f.broken, f.decoded = enc, detected, broken, decoded
	f.crlf, f.lf, f.cr, f.lineEndings, f.mixed, f.trailing, f.lineCount = countLineEndings(decoded)
	return nil
}

// exactLines is lines from..to (1-based) of text with the line endings the file has.
func exactLines(text string, from, to int) string {
	if from < 1 {
		return ""
	}
	start, pos := 0, 0
	for line := 1; line <= to && pos < len(text); line++ {
		if line == from {
			start = pos
		}
		i := strings.IndexAny(text[pos:], "\r\n")
		if i < 0 {
			pos = len(text)
			break
		}
		pos += i + 1
		if text[pos-1] == '\r' && pos < len(text) && text[pos] == '\n' {
			pos++
		}
	}
	return text[start:pos]
}
