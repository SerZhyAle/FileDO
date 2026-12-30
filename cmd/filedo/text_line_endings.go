//go:build windows

package main

import (
	"errors"
	"fmt"
	"io"
	"os"
	"strings"
)

// --line-endings of replace-text and write-text (FILEDO-2056). replace-text
// gives every line ending of the file one form after its edits; write-text
// gives that form to the text it writes and leaves the rest of the file alone.

const (
	lineEndingsAuto = "auto" // the form the file uses most
	lineEndingsCRLF = "crlf"
	lineEndingsLF   = "lf"
)

// lineEndingSampleBytes is how much of a file write-text reads to find the form
// it uses, so that adding to a large log stays cheap.
const lineEndingSampleBytes = 1 << 20

func parseLineEndings(raw string) (string, error) {
	switch v := strings.ToLower(strings.TrimSpace(raw)); v {
	case lineEndingsAuto, lineEndingsCRLF, lineEndingsLF:
		return v, nil
	}
	return "", exitClassf(10, "--line-endings must be auto, crlf or lf, not %q", raw)
}

// chosenLineEnding is the ending a choice stands for in a file that mostly uses
// dominant; "" leaves the endings as they are.
func chosenLineEnding(choice, dominant string) string {
	switch choice {
	case lineEndingsCRLF:
		return "\r\n"
	case lineEndingsLF:
		return "\n"
	case lineEndingsAuto:
		return dominant
	}
	return ""
}

// unifyLineEndings gives every line ending of text the form eol and counts those
// that had another one.
func unifyLineEndings(text, eol string) (string, int) {
	crlf, lf, cr, _, _, _, _ := countLineEndings(text)
	changed := 0
	switch eol {
	case "\r\n":
		changed = lf + cr
	case "\n":
		changed = crlf + cr
	case "\r":
		changed = crlf + lf
	}
	if changed == 0 {
		return text, 0
	}
	return convertEOL(text, eol), changed
}

// carriageReturnNote explains a pattern that looks for \r. Text is compared with
// every line ending as \n, so such a pattern cannot tell the endings apart.
func carriageReturnNote(pair textPairSpec) string {
	// `\\r` is a backslash and the letter r, as in `C:\\rest`.
	pattern := strings.ReplaceAll(pair.Old, `\\`, "")
	if pair.Mode != textModeRegex || !strings.Contains(pattern, `\r`) {
		return ""
	}
	return `every line ending is matched as \n, so \r never matches; use --line-endings (MCP: line-endings) to change the endings`
}

// fitLineEndings gives the input of write-text the line ending asked for.
func (o *writeTextOpts) fitLineEndings(abs string, input []byte) ([]byte, error) {
	if o.lineEndings == "" || o.base64 {
		return input, nil
	}
	dominant := ""
	if o.lineEndings == lineEndingsAuto {
		var err error
		if dominant, err = fileLineEnding(abs, o.textEncoding().Name); err != nil {
			return nil, preRunError(fmt.Errorf("write-text: cannot read the line endings of %q: %w", abs, err))
		}
	}
	text, changed := unifyLineEndings(string(input), chosenLineEnding(o.lineEndings, dominant))
	if changed == 0 {
		return input, nil
	}
	return []byte(text), nil
}

// fileLineEnding is the line ending the start of the file uses most; "" for a
// file that is not there or has no line ending. A byte order mark names the
// encoding, otherwise it is encoding.
func fileLineEnding(abs, encoding string) (string, error) {
	f, err := openShared(abs)
	if errors.Is(err, os.ErrNotExist) {
		return "", nil
	}
	if err != nil {
		return "", err
	}
	defer f.Close()
	head, err := io.ReadAll(io.LimitReader(f, lineEndingSampleBytes))
	if err != nil {
		return "", err
	}
	cut := len(head) == lineEndingSampleBytes
	text := lineEndingText(head, encoding)
	if cut {
		text = strings.TrimSuffix(text, "\r") // its \n may be behind the sample
	}
	return spanEOL(text), nil
}

// lineEndingText returns raw with one byte for each character that can be a line
// ending. Every supported encoding but UTF-16 has them as single bytes.
func lineEndingText(raw []byte, encoding string) string {
	low := -1 // offset of the low byte of a UTF-16 unit
	switch {
	case len(raw) >= 2 && raw[0] == 0xFF && raw[1] == 0xFE:
		low = 0
	case len(raw) >= 2 && raw[0] == 0xFE && raw[1] == 0xFF:
		low = 1
	case encoding == "utf-16le":
		low = 0
	case encoding == "utf-16be":
		low = 1
	}
	if low < 0 {
		return string(raw)
	}
	out := make([]byte, 0, len(raw)/2)
	for i := 0; i+1 < len(raw); i += 2 {
		c := byte(' ')
		if raw[i+1-low] == 0 {
			c = raw[i+low]
		}
		out = append(out, c)
	}
	return string(out)
}
