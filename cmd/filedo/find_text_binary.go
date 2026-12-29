//go:build windows

package main

import (
	"fmt"
	"strings"
)

// Literal ASCII search in the bytes of a binary file, `find-text --binary`
// (FILEDO-1453). A binary file has no lines and no encoding, so a hit carries its
// byte offset and line and column stay 0.

const findTextBinaryEncoding = "binary"

// textLine is the one-line human form of a hit.
func (m findTextMatch) textLine() string {
	text := m.Snippet
	if m.omitSnippet {
		text = m.Match
	}
	if m.Offset != nil {
		path := m.Path
		if m.Entry != "" {
			path += "!" + m.Entry
		}
		return fmt.Sprintf("%s:@%d: %s", path, *m.Offset, text)
	}
	return fmt.Sprintf("%s:%d:%d: %s", m.Path, m.Line, m.Column, text)
}

// checkFindTextBinary refuses what cannot be answered from raw bytes.
func checkFindTextBinary(o *findTextOpts) error {
	if o.regex {
		return exitClassf(10, "find-text: --binary cannot be combined with --regex")
	}
	if o.hasContext() {
		return exitClassf(10, "find-text: --binary cannot be combined with %s", o.contextFlagName())
	}
	if o.multiline {
		return exitClassf(10, "find-text: --binary cannot be combined with --multiline")
	}
	if o.encoding != "" {
		return exitClassf(10, "find-text: --binary cannot be combined with --encoding")
	}
	for _, p := range o.patterns {
		for i := 0; i < len(p); i++ {
			if p[i] >= 0x80 {
				return exitClassf(10, "find-text: --binary searches ASCII text only, not %q", p)
			}
		}
	}
	return nil
}

// lowerASCII folds A-Z only and keeps every byte at its offset.
func lowerASCII(s []byte) string {
	b := make([]byte, len(s))
	for i, c := range s {
		if c >= 'A' && c <= 'Z' {
			c += 'a' - 'A'
		}
		b[i] = c
	}
	return string(b)
}

// binarySnippet is the run of printable ASCII around raw[start:end].
func binarySnippet(raw []byte, start, end, maxRunes int) string {
	printable := func(c byte) bool { return c >= 0x20 && c < 0x7f }
	from, to := start, end
	for from > 0 && start-from < maxRunes/2 && printable(raw[from-1]) {
		from--
	}
	for to < len(raw) && to-from < maxRunes && printable(raw[to]) {
		to++
	}
	return truncateFindTextRunes(string(raw[from:to]), maxRunes)
}

// findBinaryMatches finds pattern in hay, which is raw as it is or, for
// --ignore-case, its lowerASCII form. remain < 0 means no limit.
func findBinaryMatches(fullPath, relPath string, raw []byte, hay, pattern string, filesOnly bool, remain int, stop func() bool, maxRunes int) (hits []findTextMatch) {
	for off := 0; remain < 0 || len(hits) < remain; {
		if stop() {
			return hits
		}
		pos := strings.Index(hay[off:], pattern)
		if pos < 0 {
			return hits
		}
		start := off + pos
		end := start + len(pattern)
		at := int64(start)
		hits = append(hits, findTextMatch{
			Path:     fullPath,
			Relative: relPath,
			Offset:   &at,
			Match:    truncateFindTextRunes(string(raw[start:end]), maxRunes),
			Snippet:  binarySnippet(raw, start, end, maxRunes),
			Encoding: findTextBinaryEncoding,
		})
		if filesOnly {
			return hits
		}
		off = end
	}
	return hits
}
