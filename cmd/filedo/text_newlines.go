//go:build windows

package main

import (
	"errors"
	"slices"
	"strings"
)

// Line endings of a replaced span (FILEDO-0524). Matched text with one kind of
// ending gives that ending to every new line. Matched text with several kinds
// is paired with the new text line by line, so a line whose text does not
// change keeps its own ending.

// maxPairedLineEdits bounds the line diff. Beyond it the endings are not
// guessed: the file is refused before anything is written.
const maxPairedLineEdits = 4000

var errLineEndingsUnpaired = errors.New("the matched text mixes line endings and differs from the new text in too many lines to keep the unchanged ones; replace in smaller pieces")

// renderReplacement returns the text written in place of span. oldText is the
// literal text of the request, "" for a regex match.
func renderReplacement(span, oldText, newText, fileDominantEOL string) (string, error) {
	crlf, lf, cr, _, mixed, _, _ := countLineEndings(span)
	dom := dominantEOL(crlf, lf, cr)
	if dom == "" {
		dom = fileDominantEOL
	}
	if !mixed {
		return convertEOL(newText, dom), nil
	}

	oldLines := splitPreservingLines(span)
	newLines := splitPreservingLines(newText)
	kept, ok := pairUnchangedLines(oldLines, newLines, maxPairedLineEdits)
	if !ok {
		return "", errLineEndingsUnpaired
	}
	// The new text is authoritative byte for byte when the request quotes the
	// span exactly and writes every unchanged line with its own ending.
	if oldText == span && keptEndingsAgree(oldLines, newLines, kept) {
		return newText, nil
	}

	var b strings.Builder
	b.Grow(len(newText) + len(newLines))
	prevOld := -1
	for i := 0; i < len(newLines); {
		if o := kept[i]; o >= 0 {
			b.WriteString(newLines[i].Body)
			b.WriteString(oldLines[o].EOL)
			prevOld = o
			i++
			continue
		}
		end := i
		for end < len(newLines) && kept[end] < 0 {
			end++
		}
		nextOld := len(oldLines)
		if end < len(newLines) {
			nextOld = kept[end]
		}
		for n := 0; i < end; i, n = i+1, n+1 {
			b.WriteString(newLines[i].Body)
			if newLines[i].EOL != "" {
				b.WriteString(writtenLineEOL(oldLines, prevOld+1, nextOld, n, dom))
			}
		}
	}
	return b.String(), nil
}

// writtenLineEOL picks the ending of the n-th new line that stands where
// oldLines[from:to] stood: that of the line it replaces, else of the line it
// follows, else of the line it precedes.
func writtenLineEOL(oldLines []textLine, from, to, n int, fallback string) string {
	if from < to {
		if eol := oldLines[min(from+n, to-1)].EOL; eol != "" {
			return eol
		}
	}
	if from > 0 && oldLines[from-1].EOL != "" {
		return oldLines[from-1].EOL
	}
	if to < len(oldLines) && oldLines[to].EOL != "" {
		return oldLines[to].EOL
	}
	return fallback
}

// keptEndingsAgree reports that at least one line is unchanged and that each
// unchanged line is written with its own ending.
func keptEndingsAgree(oldLines, newLines []textLine, kept []int) bool {
	found := false
	for i, o := range kept {
		if o < 0 {
			continue
		}
		if oldLines[o].EOL != newLines[i].EOL {
			return false
		}
		found = true
	}
	return found
}

// pairUnchangedLines is a minimal line diff: kept[i] is the index in oldLines
// of the unchanged line newLines[i], or -1 for a line the request writes. The
// ending itself is not compared, only its presence. ok is false when more than
// maxEdits lines differ.
func pairUnchangedLines(oldLines, newLines []textLine, maxEdits int) (kept []int, ok bool) {
	same := func(a, b int) bool {
		return oldLines[a].Body == newLines[b].Body && (oldLines[a].EOL == "") == (newLines[b].EOL == "")
	}
	kept = make([]int, len(newLines))
	for i := range kept {
		kept[i] = -1
	}
	head := 0
	for head < len(oldLines) && head < len(newLines) && same(head, head) {
		kept[head] = head
		head++
	}
	tail := 0
	for tail < len(oldLines)-head && tail < len(newLines)-head && same(len(oldLines)-1-tail, len(newLines)-1-tail) {
		kept[len(newLines)-1-tail] = len(oldLines) - 1 - tail
		tail++
	}
	n, m := len(oldLines)-head-tail, len(newLines)-head-tail
	if n == 0 || m == 0 {
		return kept, true
	}

	// Myers' shortest edit script over the differing middle. trace[d] holds the
	// furthest x of diagonals -d-1..d+1 as they stood before round d.
	limit := min(n+m, maxEdits)
	v := make([]int32, 2*limit+3)
	mid := limit + 1
	var trace [][]int32
	for d := 0; d <= limit; d++ {
		trace = append(trace, slices.Clone(v[mid-d-1:mid+d+2]))
		for k := -d; k <= d; k += 2 {
			var x int
			if k == -d || (k != d && v[mid+k-1] < v[mid+k+1]) {
				x = int(v[mid+k+1])
			} else {
				x = int(v[mid+k-1]) + 1
			}
			y := x - k
			for x < n && y < m && same(head+x, head+y) {
				x, y = x+1, y+1
			}
			v[mid+k] = int32(x)
			if x >= n && y >= m {
				recordPairedLines(trace, head, n, m, kept)
				return kept, true
			}
		}
	}
	return nil, false
}

// recordPairedLines walks the trace back from the end; every diagonal step is
// an unchanged line.
func recordPairedLines(trace [][]int32, head, x, y int, kept []int) {
	for d := len(trace) - 1; d >= 0; d-- {
		row := trace[d] // diagonal k is at row[k+d+1]
		k := x - y
		prevK := k - 1
		if k == -d || (k != d && row[k+d] < row[k+d+2]) {
			prevK = k + 1
		}
		prevX := int(row[prevK+d+1])
		prevY := prevX - prevK
		for x > prevX && y > prevY {
			x, y = x-1, y-1
			kept[head+y] = head + x
		}
		x, y = prevX, prevY
	}
}
