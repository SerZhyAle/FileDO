//go:build windows

package main

import (
	"runtime"
	"strings"
	"sync"
	"unicode/utf8"
	"unsafe"

	"github.com/dlclark/regexp2"
)

// The short way of find-text (FILEDO-1977): answers equal to the present way, from
// single lines and without a position map. find_text_plan.go says which patterns
// may take it.

const (
	findFoldWindow = 64 << 10 // bytes lowered at a time for --ignore-case
	findPieceBytes = 1 << 20  // one worker's share of a large file
	// Go's engine backtracks, several times faster, only over a short input.
	findGoInputBytes = 4 << 10
	// Hits of a larger text are copied out of it, so it is not kept in memory.
	findTextCopyHitsOver = 256 << 10
)

func copyFindTextHits(hits []findTextMatch) {
	for i := range hits {
		hits[i].Match = strings.Clone(hits[i].Match)
		hits[i].Snippet = strings.Clone(hits[i].Snippet)
	}
}

// findTextPlainUTF8 gives raw as text without copying or scanning it, when the
// present decoder would give exactly that: valid UTF-8, no encoding forced but
// UTF-8. The caller must not change raw afterwards.
func findTextPlainUTF8(raw []byte, explicitEnc string) (string, bool) {
	if explicitEnc != "" {
		if canon, _, err := resolveExplicitEncoding(explicitEnc); err != nil || canon != "utf-8" {
			return "", false
		}
	}
	if len(raw) >= 3 && raw[0] == 0xEF && raw[1] == 0xBB && raw[2] == 0xBF {
		raw = raw[3:]
	}
	if !utf8.Valid(raw) {
		return "", false
	}
	if len(raw) == 0 {
		return "", true
	}
	return unsafe.String(&raw[0], len(raw)), true
}

// lowerASCIIInto writes src with A-Z lowered into dst, eight bytes at a time.
func lowerASCIIInto(dst []byte, src string) {
	const high, low, ones = 0x8080808080808080, 0x7f7f7f7f7f7f7f7f, 0x0101010101010101
	dst = dst[:len(src)]
	i := 0
	for ; i+8 <= len(src); i += 8 {
		s := src[i : i+8]
		x := uint64(s[0]) | uint64(s[1])<<8 | uint64(s[2])<<16 | uint64(s[3])<<24 |
			uint64(s[4])<<32 | uint64(s[5])<<40 | uint64(s[6])<<48 | uint64(s[7])<<56
		h := x & low
		upper := ((h + (0x80-'A')*ones) ^ (h + (0x7f-'Z')*ones)) &^ x & high
		x |= upper >> 2
		d := dst[i : i+8]
		d[0], d[1], d[2], d[3] = byte(x), byte(x>>8), byte(x>>16), byte(x>>24)
		d[4], d[5], d[6], d[7] = byte(x>>32), byte(x>>40), byte(x>>48), byte(x>>56)
	}
	for ; i < len(src); i++ {
		c := src[i]
		if c >= 'A' && c <= 'Z' {
			c += 'a' - 'A'
		}
		dst[i] = c
	}
}

// findLiteralCursor finds the next place of one literal; ask in ascending order.
type findLiteralCursor struct {
	lit    string
	at     int // the last answer; -1 none left
	asked  bool
	window []byte // lowered text from from, for a search without case
	from   int
	fill   int
}

func (c *findLiteralCursor) next(text string, pos int, fold bool) int {
	if c.asked && (c.at < 0 || c.at >= pos) {
		return c.at
	}
	c.asked = true
	if !fold {
		c.at = strings.Index(text[pos:], c.lit)
		if c.at >= 0 {
			c.at += pos
		}
		return c.at
	}
	size := max(findFoldWindow, 2*len(c.lit))
	for {
		if pos+len(c.lit) > len(text) {
			c.at = -1
			return c.at
		}
		if pos < c.from || pos+len(c.lit) > c.from+c.fill {
			c.fill = min(len(text)-pos, size)
			if cap(c.window) < c.fill {
				c.window = make([]byte, c.fill)
			}
			c.from = pos
			lowerASCIIInto(c.window[:c.fill], text[pos:pos+c.fill])
		}
		lowered := unsafe.String(&c.window[0], c.fill)
		if i := strings.Index(lowered[pos-c.from:], c.lit); i >= 0 {
			c.at = pos + i
			return c.at
		}
		if c.from+c.fill >= len(text) {
			c.at = -1
			return c.at
		}
		pos = c.from + c.fill - len(c.lit) + 1
	}
}

// holdsFoldStranger says whether text holds a character outside ASCII that lower
// case turns into a letter of the literals: U+0130 gives i, U+212A gives k.
func holdsFoldStranger(text string, literals []string) bool {
	var i, k bool
	for _, l := range literals {
		i = i || strings.IndexByte(l, 'i') >= 0
		k = k || strings.IndexByte(l, 'k') >= 0
	}
	return i && strings.Contains(text, "\u0130") || k && strings.Contains(text, "\u212a")
}

// eachLine calls f with every line that holds one of the literals, once per line,
// in order, until f says no more. Lines and their numbers are those of
// splitTextLines.
func (p *findTextPlan) eachLine(text string, f func(number int, line string) (more bool)) {
	hasCR := strings.IndexByte(text, '\r') >= 0
	cursors := make([]findLiteralCursor, len(p.literals))
	for i, l := range p.literals {
		cursors[i].lit = l
	}
	number, lineStart := 1, 0
	for pos := 0; pos < len(text); {
		at := -1
		for i := range cursors {
			if n := cursors[i].next(text, pos, p.fold); n >= 0 && (at < 0 || n < at) {
				at = n
			}
		}
		if at < 0 {
			return
		}
		start := pos
		if nl := strings.LastIndexByte(text[pos:at], '\n'); nl >= 0 {
			start = pos + nl + 1
		}
		end := len(text)
		if nl := strings.IndexByte(text[at:], '\n'); nl >= 0 {
			end = at + nl
		}
		if hasCR {
			if cr := strings.LastIndexByte(text[start:at], '\r'); cr >= 0 {
				start += cr + 1
			}
			if cr := strings.IndexByte(text[at:end], '\r'); cr >= 0 {
				end = at + cr
			}
		}
		number += lineBreaksBefore(text, lineStart, start)
		lineStart = start
		if !f(number, text[start:end]) {
			return
		}
		pos = end + 1
	}
}

// literalMatches is findLiteralMatchesInText over the lines that hold the
// pattern; ok false means the present way has to answer.
func (p *findTextPlan) literalMatches(fullPath, relPath, encName, decoded string, filesOnly bool, remain int, stop func() bool, o *findTextOpts) (hits []findTextMatch, ok bool) {
	if remain == 0 || len(p.literals) != 1 || p.fold && holdsFoldStranger(decoded, p.literals) {
		return nil, false
	}
	needle, lines := p.literals[0], 0
	p.eachLine(decoded, func(number int, line string) bool {
		if lines&255 == 0 && stop() {
			return false
		}
		lines++
		var done bool
		hits, done = appendLiteralLineHits(hits, fullPath, relPath, encName, line, needle, number, p.fold, filesOnly, remain, o)
		return !done
	})
	return hits, true
}

// findRuneCursor turns rune offsets of s into byte offsets; ask in ascending order.
type findRuneCursor struct {
	s           string
	runes, byte int
}

func (c *findRuneCursor) byteOf(r int) int {
	if r < c.runes {
		c.runes, c.byte = 0, 0
	}
	for c.runes < r && c.byte < len(c.s) {
		if c.s[c.byte] < utf8.RuneSelf {
			c.byte++
		} else {
			_, n := utf8.DecodeRuneInString(c.s[c.byte:])
			c.byte += n
		}
		c.runes++
	}
	return c.byte
}

// findEOLCursor turns offsets of canonicalEOL(s) into offsets of s: every CRLF
// before an offset moves it by one byte. Ask in ascending order.
type findEOLCursor struct {
	s       string
	pair    int // the next CRLF of s not yet counted; -1 none
	shift   int
	asked   int
	started bool
}

func (c *findEOLCursor) orig(off int) int {
	if !c.started || off < c.asked {
		c.started, c.shift = true, 0
		c.pair = strings.Index(c.s, "\r\n")
	}
	c.asked = off
	for c.pair >= 0 && c.pair-c.shift < off {
		c.shift++
		if i := strings.Index(c.s[c.pair+2:], "\r\n"); i >= 0 {
			c.pair += 2 + i
		} else {
			c.pair = -1
		}
	}
	return off + c.shift
}

// canonicalEOL is s with CRLF and lone CR turned into LF.
func canonicalEOL(s string) string {
	if strings.IndexByte(s, '\r') < 0 {
		return s
	}
	return strings.ReplaceAll(strings.ReplaceAll(s, "\r\n", "\n"), "\r", "\n")
}

// findLineHit is one match inside a line; line counts from 1.
type findLineHit struct {
	line     int
	col      int
	match    string
	lineText string
}

// appendRegexLineHits runs the .NET engine on one line. limit < 0 means all.
func appendRegexLineHits(found []findLineHit, re *regexp2.Regexp, number int, line string, limit int) ([]findLineHit, error) {
	m, err := re.FindStringMatch(line)
	cur := findRuneCursor{s: line}
	for m != nil && err == nil && (limit < 0 || len(found) < limit) {
		from := cur.byteOf(m.Index)
		to := cur.byteOf(m.Index + m.Length)
		found = append(found, findLineHit{line: number, col: m.Index + 1, match: line[from:to], lineText: line})
		m, err = re.FindNextMatch(m)
	}
	return found, err
}

func (o *findTextOpts) lineHit(fullPath, relPath, encName string, number int, h findLineHit) findTextMatch {
	return findTextMatch{
		Path:     fullPath,
		Relative: relPath,
		Line:     number,
		Column:   h.col,
		Match:    truncateFindTextRunes(h.match, o.lineCap()),
		Snippet:  truncateFindTextRunes(h.lineText, o.lineCap()),
		Encoding: encName,
	}
}

// regexMatches is findRegexMatchesInText by the short way; ok false means the
// present way has to answer.
func (p *findTextPlan) regexMatches(fullPath, relPath, encName, decoded string, re *regexp2.Regexp, filesOnly bool, remain int, stop func() bool, o *findTextOpts) (hits []findTextMatch, ok bool, err error) {
	if remain == 0 || p.fold && holdsFoldStranger(decoded, p.literals) {
		return nil, false, nil
	}
	limit := remain
	if filesOnly {
		limit = 1
	}
	if p.literals == nil {
		hits, err = p.pieceMatches(fullPath, relPath, encName, decoded, re, limit, stop, o)
		return hits, true, err
	}
	var found []findLineHit
	p.eachLine(decoded, func(number int, line string) bool {
		if stop() {
			return false
		}
		var drop bool
		if found, err = appendRegexLineHits(found[:0], re, number, line, -1); err != nil || len(found) == 0 {
			return err == nil
		}
		if drop, err = o.dropsLine(line); err != nil || drop {
			return err == nil
		}
		for _, h := range found {
			hits = append(hits, o.lineHit(fullPath, relPath, encName, number, h))
			if limit > 0 && len(hits) >= limit {
				return false
			}
		}
		return true
	})
	if err != nil {
		return nil, true, err
	}
	return hits, true, nil
}

// findPiece is the answer of one share of the text; its line numbers are its own.
type findPiece struct {
	hits  []findLineHit
	lines int
	err   error
}

// searchPiece searches whole lines: Go's engine where they are ASCII, the .NET
// engine for each line that is not.
func (p *findTextPlan) searchPiece(piece string, re *regexp2.Regexp, limit int, o *findTextOpts) (out findPiece) {
	text := canonicalEOL(piece)
	out.lines = strings.Count(text, "\n")
	number, counted := 1, 0 // the line that starts at counted
	lineNumber := func(start int) int {
		number += strings.Count(text[counted:start], "\n")
		counted = start
		return number
	}
	keep := func(h findLineHit) bool {
		drop, err := o.dropsLine(h.lineText)
		if err != nil {
			out.err = err
			return false
		}
		if !drop {
			out.hits = append(out.hits, h)
		}
		return limit < 0 || len(out.hits) < limit
	}
	asciiRun := func(from, to int) bool { // matches of a run of ASCII lines
		start := from
		for _, m := range p.goRe.FindAllStringIndex(text[from:to], -1) {
			at, end := from+m[0], from+m[1]
			if nl := strings.LastIndexByte(text[start:at], '\n'); nl >= 0 {
				start += nl + 1
			}
			stop := to
			if nl := strings.IndexByte(text[at:to], '\n'); nl >= 0 {
				stop = at + nl
			}
			line := text[start:stop]
			if !keep(findLineHit{line: lineNumber(start), col: at - start + 1, match: text[at:end], lineText: line}) {
				return false
			}
		}
		return true
	}
	// No match holds a line end, so a run may be searched in parts.
	ascii := func(from, to int) bool {
		for to-from > findGoInputBytes {
			cut := strings.IndexByte(text[from+findGoInputBytes:to], '\n')
			if cut < 0 {
				break
			}
			cut += from + findGoInputBytes
			if !asciiRun(from, cut) {
				return false
			}
			from = cut + 1
		}
		return asciiRun(from, to)
	}
	for from := 0; from < len(text); {
		high := firstNonASCII(text[from:])
		if high < 0 {
			ascii(from, len(text))
			return out
		}
		high += from
		start := from
		if nl := strings.LastIndexByte(text[from:high], '\n'); nl >= 0 {
			start = from + nl + 1
		}
		if start > from && !ascii(from, start-1) {
			return out
		}
		end := len(text)
		if nl := strings.IndexByte(text[high:], '\n'); nl >= 0 {
			end = high + nl
		}
		found, err := appendRegexLineHits(nil, re, lineNumber(start), text[start:end], -1)
		if err != nil {
			out.err = err
			return out
		}
		for _, h := range found {
			if !keep(h) {
				return out
			}
		}
		from = end + 1
	}
	return out
}

// firstNonASCII is the offset of the first byte over 0x7F, or -1.
func firstNonASCII(s string) int {
	i := 0
	for ; i+8 <= len(s); i += 8 {
		w := s[i : i+8]
		if (w[0]|w[1]|w[2]|w[3]|w[4]|w[5]|w[6]|w[7])&0x80 != 0 {
			break
		}
	}
	for ; i < len(s); i++ {
		if s[i] >= utf8.RuneSelf {
			return i
		}
	}
	return -1
}

// pieceMatches searches the text in line-aligned pieces, on all cores when there
// are several, and stops after the wave that filled the limit.
func (p *findTextPlan) pieceMatches(fullPath, relPath, encName, decoded string, re *regexp2.Regexp, limit int, stop func() bool, o *findTextOpts) (hits []findTextMatch, err error) {
	workers := max(runtime.GOMAXPROCS(0), 1)
	base := 0
	for rest := decoded; rest != "" && !stop(); {
		var wave []string
		for len(wave) < workers && rest != "" {
			cut := len(rest)
			if cut > findPieceBytes {
				if nl := strings.IndexByte(rest[findPieceBytes:], '\n'); nl >= 0 {
					cut = findPieceBytes + nl + 1
				}
			}
			wave, rest = append(wave, rest[:cut]), rest[cut:]
		}
		results := make([]findPiece, len(wave))
		if len(wave) == 1 {
			results[0] = p.searchPiece(wave[0], re, limit, o)
		} else {
			var wg sync.WaitGroup
			for i := range wave {
				wg.Go(func() { results[i] = p.searchPiece(wave[i], re, limit, o) })
			}
			wg.Wait()
		}
		for _, r := range results {
			if r.err != nil {
				return nil, r.err
			}
			for _, h := range r.hits {
				hits = append(hits, o.lineHit(fullPath, relPath, encName, base+h.line, h))
				if limit > 0 && len(hits) >= limit {
					return hits, nil
				}
			}
			base += r.lines
		}
	}
	return hits, nil
}
