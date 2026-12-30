//go:build windows

package main

import (
	"bytes"
	"cmp"
	"errors"
	"io"
	"slices"
	"strings"
	"unicode/utf16"

	"filedo/inspectrule"
)

// `find-text --in-archive` (FILEDO-1859): a byte search in every entry of a
// zip-family archive, the pattern as UTF-8 and as UTF-16LE. An entry is read as a
// stream and nothing is written to disk. A hit carries its byte offset in the
// unpacked entry.

const (
	findTextArchiveChunk = 256 << 10
	// findTextArchivePad is what stays around a match for its snippet, in bytes.
	findTextArchivePad = 4 * maxFindTextSnippetRunes

	findTextUTF8Encoding = "utf-8"
	findTextWideEncoding = "utf-16le"
)

// checkFindTextArchive refuses what a byte search of archive entries cannot answer.
func checkFindTextArchive(o *findTextOpts) error {
	for _, c := range []struct {
		set  bool
		flag string
	}{
		{o.regex, "--regex"},
		{o.hasContext(), o.contextFlagName()},
		{o.multiline, "--multiline"},
		{o.encoding != "", "--encoding"},
		{o.gitignore, "--gitignore"},
		{o.includeGit, "--include-git"},
		{o.skipOnline, skipOnlineOnlyFlag},
	} {
		if c.set {
			return exitClassf(10, "find-text: --in-archive cannot be combined with %s", c.flag)
		}
	}
	if !o.ignoreCase {
		return nil
	}
	for _, p := range slices.Concat(o.patterns, o.excludeLines) {
		for i := 0; i < len(p); i++ {
			if p[i] >= 0x80 {
				return exitClassf(10, "find-text: --in-archive --ignore-case folds ASCII letters only, not %q", p)
			}
		}
	}
	return nil
}

// findTextEntrySelected applies the file filters to one archive entry.
func findTextEntrySelected(o *findTextOpts, e archiveEntry) bool {
	rel := strings.Trim(strings.ReplaceAll(e.Name(), `\`, "/"), "/")
	parts := strings.Split(rel, "/")
	base := parts[len(parts)-1]
	if o.maxDepth > 0 && len(parts) > o.maxDepth {
		return false
	}
	for i := range len(parts) - 1 {
		if o.excludes.matchesDir(parts[i], strings.Join(parts[:i+1], "/")) {
			return false
		}
	}
	if o.excludes.matchesFile(base, rel) || !o.typeFilter.matches(base) || !inspectrule.MatchName(o.names, base, rel) {
		return false
	}
	b := o.bounds()
	return b.SizeFits(archiveEntrySize(e)) && b.TimeFits(e.Modified())
}

// findTextArchiveSink is where the search of one archive reports.
type findTextArchiveSink struct {
	remain     func() []int // hits each pattern may still take, -1 without limit
	stop       func() bool
	record     func(pi int, label string, hits []findTextMatch)
	unreadable func(label string, err error)
	tooLarge   func(label string, size int64)
	entry      func(read int64, searched, overLimit bool)
}

func searchFindTextArchive(o *findTextOpts, path string, sink findTextArchiveSink) {
	ar, err := openZipArchiveReader(path)
	if err != nil {
		sink.unreadable(path, err)
		return
	}
	defer ar.Close()

	for _, e := range ar.Entries() {
		if sink.stop() {
			return
		}
		if e.IsDir() || !findTextEntrySelected(o, e) {
			continue
		}
		label := path + "!" + e.Name()
		if o.maxFileBytes > 0 && archiveEntrySize(e) > o.maxFileBytes {
			sink.tooLarge(label, archiveEntrySize(e))
			sink.entry(0, false, true)
			continue
		}
		if e.Encrypted() {
			sink.unreadable(label, errors.New("the entry is encrypted"))
			continue
		}
		rc, err := e.Open()
		if err != nil {
			sink.unreadable(label, err)
			continue
		}
		found, read, err := findStreamMatches(o.withoutExcludedLines(rc), o.patterns, o.ignoreCase, o.filesOnly, sink.remain(), sink.stop, o.lineCap())
		rc.Close()
		// What was found before a read error is in the entry all the same.
		for pi, hits := range found {
			for i := range hits {
				hits[i].Path, hits[i].Entry = path, e.Name()
			}
			sink.record(pi, label, hits)
		}
		if err != nil {
			sink.unreadable(label, err)
		}
		sink.entry(read, err == nil, false)
	}
}

type findTextNeedle struct {
	pattern int
	bytes   []byte
	wide    bool
	next    int64 // stream offset where its next match may start
}

type findTextSpan struct {
	start, end int
	wide       bool
}

// findStreamMatches reads r to its end and returns the hits of every pattern in
// offset order, without path. remain[i] limits pattern i: -1 none, 0 not searched.
func findStreamMatches(r io.Reader, patterns []string, ignoreCase, firstOnly bool, remain []int, stop func() bool, maxRunes int) ([][]findTextMatch, int64, error) {
	// A wider cap needs more bytes around a match; the window stays bounded.
	pad := 4 * min(max(maxRunes, maxFindTextSnippetRunes), maxFindTextArchiveWindowRunes)
	hits := make([][]findTextMatch, len(patterns))
	var needles []*findTextNeedle
	longest := 0
	for pi, p := range patterns {
		if remain[pi] == 0 {
			continue
		}
		if ignoreCase {
			p = lowerASCII([]byte(p))
		}
		var wide []byte
		for _, u := range utf16.Encode([]rune(p)) {
			wide = append(wide, byte(u), byte(u>>8))
		}
		needles = append(needles,
			&findTextNeedle{pattern: pi, bytes: []byte(p)},
			&findTextNeedle{pattern: pi, bytes: wide, wide: true})
		longest = max(longest, len(p), len(wide))
	}

	var (
		buf  = make([]byte, 0, findTextArchiveChunk+longest+2*pad)
		base int64 // stream offset of buf[0]
		read int64
		rerr error
	)
	for rerr == nil {
		if stop() {
			return hits, read, nil
		}
		// Not io.ReadFull: it cannot tell a cut stream from a short last block.
		for rerr == nil && len(buf) < cap(buf) {
			var n int
			n, rerr = r.Read(buf[len(buf):cap(buf)])
			buf = buf[:len(buf)+n]
			read += int64(n)
		}
		// A match starting at or past limit waits for the next block.
		limit := len(buf)
		if rerr == nil {
			limit -= longest + pad
		}
		hay := buf
		if ignoreCase {
			hay = []byte(lowerASCII(buf))
		}
		for pi := range patterns {
			room := remain[pi] - len(hits[pi])
			if remain[pi] < 0 {
				room = len(buf)
			}
			if firstOnly {
				room = min(room, 1-len(hits[pi]))
			}
			if room <= 0 {
				continue
			}
			var spans []findTextSpan
			for _, n := range needles {
				if n.pattern != pi {
					continue
				}
				from := int(max(n.next-base, 0))
				for taken := 0; taken < room && from < limit; taken++ {
					at := bytes.Index(hay[from:], n.bytes)
					if at < 0 || from+at >= limit {
						break
					}
					start := from + at
					from = start + len(n.bytes)
					n.next = base + int64(from)
					spans = append(spans, findTextSpan{start: start, end: from, wide: n.wide})
				}
			}
			// One character matches both forms at one offset: the wide one stays.
			slices.SortFunc(spans, func(a, b findTextSpan) int {
				return cmp.Or(cmp.Compare(a.start, b.start), cmp.Compare(b.end, a.end))
			})
			spans = slices.CompactFunc(spans, func(a, b findTextSpan) bool { return a.start == b.start })
			for _, s := range spans[:min(room, len(spans))] {
				hits[pi] = append(hits[pi], findTextArchiveHit(buf, base, s, maxRunes))
			}
		}
		if drop := limit - pad; rerr == nil && drop > 0 {
			buf = buf[:copy(buf, buf[drop:])]
			base += int64(drop)
		}
	}
	if rerr == io.EOF {
		rerr = nil
	}
	return hits, read, rerr
}

func findTextArchiveHit(buf []byte, base int64, s findTextSpan, maxRunes int) findTextMatch {
	at := base + int64(s.start)
	m := findTextMatch{Offset: &at, Encoding: findTextUTF8Encoding}
	if !s.wide {
		m.Match = truncateFindTextRunes(string(buf[s.start:s.end]), maxRunes)
		m.Snippet = binarySnippet(buf, s.start, s.end, maxRunes)
		return m
	}
	m.Encoding = findTextWideEncoding
	m.Match = truncateFindTextRunes(decodeWide(buf[s.start:s.end]), maxRunes)
	printable := func(i int) bool {
		return i >= 0 && i+1 < len(buf) && buf[i+1] == 0 && buf[i] >= 0x20 && buf[i] < 0x7f
	}
	from, to := s.start, s.end
	window := min(maxRunes, maxFindTextArchiveWindowRunes)
	for s.start-from < window && printable(from-2) {
		from -= 2
	}
	for to-from < 2*window && printable(to) {
		to += 2
	}
	m.Snippet = truncateFindTextRunes(decodeWide(buf[from:to]), maxRunes)
	return m
}

func decodeWide(b []byte) string {
	u := make([]uint16, len(b)/2)
	for i := range u {
		u[i] = uint16(b[2*i]) | uint16(b[2*i+1])<<8
	}
	return string(utf16.Decode(u))
}
