//go:build windows

package main

import (
	"bufio"
	"bytes"
	"fmt"
	"io"
	"strings"
	"unicode/utf16"

	"github.com/dlclark/regexp2"
)

// Line shaping of find-text (FILEDO-1883): --max-line-chars replaces the default
// cap on match, snippet and context lines, --exclude-line drops the matches that
// sit in a matching line. Context lines around another match are shown as they
// are.

const (
	// maxFindTextArchiveWindowRunes bounds the bytes an archive search keeps
	// around a match, whatever --max-line-chars asks.
	maxFindTextArchiveWindowRunes = 1 << 20
	// maxFindTextExcludeLineBytes is the longest archive entry line that
	// --exclude-line can judge; a longer one makes the entry unreadable.
	maxFindTextExcludeLineBytes = 64 << 20
)

// lineCap is the rune cap of a returned line; o may be nil.
func (o *findTextOpts) lineCap() int {
	if o == nil || o.maxLineChars == 0 {
		return maxFindTextSnippetRunes
	}
	return o.maxLineChars
}

func (o *findTextOpts) compileExcludeLines() error {
	if !o.regex {
		return nil
	}
	var extra regexp2.RegexOptions
	if o.ignoreCase {
		extra = regexp2.IgnoreCase
	}
	o.excludeRes = o.excludeRes[:0]
	for _, p := range o.excludeLines {
		re, err := compileDotNetRegexWithOptions(p, extra)
		if err != nil {
			return err
		}
		o.excludeRes = append(o.excludeRes, re)
	}
	return nil
}

// dropsLine says whether --exclude-line matches the line, in the mode of
// --pattern; o may be nil.
func (o *findTextOpts) dropsLine(line string) (bool, error) {
	if o == nil || len(o.excludeLines) == 0 {
		return false, nil
	}
	if o.regex {
		for _, re := range o.excludeRes {
			ok, err := re.MatchString(line)
			if err != nil {
				return false, fmt.Errorf("--exclude-line: %w", err)
			}
			if ok {
				return true, nil
			}
		}
		return false, nil
	}
	if o.ignoreCase {
		line = strings.ToLower(line)
	}
	for _, p := range o.excludeLines {
		if o.ignoreCase {
			p = strings.ToLower(p)
		}
		if strings.Contains(line, p) {
			return true, nil
		}
	}
	return false, nil
}

// lineAt is the line of text that starts at start, without its end.
func lineAt(text string, start int) string {
	if end := strings.IndexAny(text[start:], "\r\n"); end >= 0 {
		return text[start : start+end]
	}
	return text[start:]
}

// findTextLineFilter hands on an archive entry with every excluded line
// overwritten by zero bytes, so the offsets of the other hits stay. An entry
// that starts like UTF-16LE is split at its two-byte line ends.
type findTextLineFilter struct {
	src     *bufio.Reader
	needles [][]byte
	fold    bool
	wide    bool
	ready   bool
	chunk   []byte
	line    []byte // the line being collected
	out     []byte // judged and not yet read
	err     error
	exclude []string
}

func (o *findTextOpts) withoutExcludedLines(r io.Reader) io.Reader {
	if len(o.excludeLines) == 0 {
		return r
	}
	return &findTextLineFilter{src: bufio.NewReaderSize(r, findTextArchiveChunk), fold: o.ignoreCase, exclude: o.excludeLines}
}

// prepare picks the form of the entry and the needles that go with it.
func (f *findTextLineFilter) prepare() {
	f.ready = true
	f.chunk = make([]byte, findTextArchiveChunk)
	head, _ := f.src.Peek(2)
	f.wide = len(head) == 2 && (head[0] == 0xff && head[1] == 0xfe || head[0] != 0 && head[1] == 0)
	for _, p := range f.exclude {
		if f.fold {
			p = lowerASCII([]byte(p))
		}
		var wide []byte
		for _, u := range utf16.Encode([]rune(p)) {
			wide = append(wide, byte(u), byte(u>>8))
		}
		f.needles = append(f.needles, wide)
		if !f.wide {
			f.needles = append(f.needles, []byte(p))
		}
	}
}

// lineEnd is the length of the first whole line of data, 0 when it has no end.
func (f *findTextLineFilter) lineEnd(data []byte) int {
	if !f.wide {
		return bytes.IndexByte(data, '\n') + 1
	}
	for i := 0; i+1 < len(data); i += 2 {
		if data[i] == '\n' && data[i+1] == 0 {
			return i + 2
		}
	}
	return 0
}

// judge blanks the line when a needle is in it.
func (f *findTextLineFilter) judge(line []byte) {
	hay := line
	if f.fold {
		hay = []byte(lowerASCII(line))
	}
	for _, n := range f.needles {
		if bytes.Contains(hay, n) {
			clear(line)
			return
		}
	}
}

// fill collects input until at least one line can be judged.
func (f *findTextLineFilter) fill() {
	for len(f.out) == 0 && f.err == nil {
		// What is already held has no line end; a wide one starts on an even offset.
		from := len(f.line)
		if f.wide {
			from &^= 1
		}
		n, err := f.src.Read(f.chunk)
		f.line = append(f.line, f.chunk[:n]...)
		done := 0
		for {
			at := max(from, done)
			end := f.lineEnd(f.line[at:])
			if end == 0 {
				break
			}
			f.judge(f.line[done : at+end])
			done = at + end
		}
		f.out = append(f.out[:0], f.line[:done]...)
		f.line = f.line[:copy(f.line, f.line[done:])]
		switch {
		case err != nil:
			f.judge(f.line)
			f.out = append(f.out, f.line...)
			f.line, f.err = nil, err
		case len(f.line) > maxFindTextExcludeLineBytes:
			f.err = fmt.Errorf("--exclude-line: a line is longer than %d MiB", maxFindTextExcludeLineBytes>>20)
		}
	}
}

func (f *findTextLineFilter) Read(p []byte) (int, error) {
	if !f.ready {
		f.prepare()
	}
	f.fill()
	if len(f.out) == 0 {
		return 0, f.err
	}
	n := copy(p, f.out)
	f.out = f.out[n:]
	return n, nil
}
