package main

import (
	"math/rand/v2"
	"reflect"
	"strings"
	"testing"
	"unicode/utf8"
)

// TestTextScans_SameAsByteByByte compares the fast scans of a text with the
// plain loops they replaced (FILEDO-1394).
func TestTextScans_SameAsByteByByte(t *testing.T) {
	parts := []string{"a", "word ", "\n", "\r", "\r\n", "\t", "\x00", "\x1b", "\x7f", "\uFFFD", "\uFEFF", "\u0085", "\u00a0", "\u00e9",
		"\u0416", "\u65e5", "\U0001F600", "\uFE0F", "\u2028", "\x80", "\xc2", "\xef\xbf", "\xff"}
	rnd := rand.New(rand.NewPCG(13, 93))
	for round := range 20000 {
		n := len(parts)
		if round%2 == 0 {
			n -= 4 // valid UTF-8 only
		}
		var b strings.Builder
		for range rnd.IntN(14) {
			b.WriteString(parts[rnd.IntN(n)])
		}
		text := b.String()
		if got, want := splitTextLines(text), splitTextLinesByByte(text); !reflect.DeepEqual(got, want) {
			t.Fatalf("lines of %q: %q, want %q", text, got, want)
		}
		crlf, lf, cr, kind, mixed, trailing, count := countLineEndings(text)
		wCRLF, wLF, wCR, wTrailing := countLineEndingsByByte(text)
		if crlf != wCRLF || lf != wLF || cr != wCR || trailing != wTrailing || count != len(splitTextLinesByByte(text)) {
			t.Fatalf("line ends of %q: %d %d %d %s %v %s %d", text, crlf, lf, cr, kind, mixed, trailing, count)
		}
		for _, lone := range []int{0, 1} {
			for _, skip := range []bool{false, true} {
				got, want := textBrokenSummary{LoneSurrogateCnt: lone}, textBrokenSummary{LoneSurrogateCnt: lone}
				scanDecodedBrokenChars(text, skip, &got)
				scanBrokenCharsByRune(text, skip, &want)
				if !reflect.DeepEqual(got, want) {
					t.Fatalf("broken characters of %q (valid %v): %+v, want %+v", text, utf8.ValidString(text), got, want)
				}
			}
		}
	}
}

func splitTextLinesByByte(text string) []string {
	if text == "" {
		return []string{}
	}
	var lines []string
	start := 0
	for i := 0; i < len(text); {
		if text[i] == '\r' {
			lines = append(lines, text[start:i])
			if i+1 < len(text) && text[i+1] == '\n' {
				i += 2
			} else {
				i++
			}
			start = i
		} else if text[i] == '\n' {
			lines = append(lines, text[start:i])
			i++
			start = i
		} else {
			i++
		}
	}
	if start < len(text) {
		lines = append(lines, text[start:])
	}
	return lines
}

func countLineEndingsByByte(text string) (crlf, lf, cr int, trailing string) {
	trailing = "none"
	for i := 0; i < len(text); {
		switch text[i] {
		case '\r':
			if i+1 < len(text) && text[i+1] == '\n' {
				crlf++
				trailing = "crlf"
				i += 2
			} else {
				cr++
				trailing = "cr"
				i++
			}
		case '\n':
			lf++
			trailing = "lf"
			i++
		default:
			trailing = "none"
			i++
		}
	}
	return crlf, lf, cr, trailing
}
