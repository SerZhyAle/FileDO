//go:build windows

package main

import (
	"fmt"
	"strconv"
	"strings"
	"time"

	"github.com/dlclark/regexp2"
)

// Pattern (.NET regex via dlclark/regexp2) and line-oriented operations
// for `filedo replace-text` (FILEDO-0365).

type textPairMode string

const (
	textModeLiteral      textPairMode = "literal"
	textModeRegex        textPairMode = "regex"
	textModeInsertAfter  textPairMode = "insert-after"
	textModeInsertBefore textPairMode = "insert-before"
	textModeAppend       textPairMode = "append"
	textModeDeleteLines  textPairMode = "delete-lines"
)

// replaceTextRegexTimeout bounds backtracking per match pass on user files.
// Overridden only in unit tests to exercise timeout refusal quickly.
var replaceTextRegexTimeout = 5 * time.Second

type lineRangeSpec struct {
	From  int
	To    int
	ToEnd bool
}

type regexTextMatch struct {
	OrigStart int
	OrigEnd   int
	Line      int
	Match     *regexp2.Match
}

type textLine struct {
	Body string
	EOL  string
}

func isAllASCIIDigits(s string) bool {
	if s == "" {
		return false
	}
	for i := 0; i < len(s); i++ {
		if s[i] < '0' || s[i] > '9' {
			return false
		}
	}
	return true
}

func parseLineRange(raw string) (lineRangeSpec, error) {
	s := strings.TrimSpace(raw)
	if s == "" {
		return lineRangeSpec{}, exitClassf(10, "line range cannot be empty")
	}
	dash := strings.IndexByte(s, '-')
	if dash < 0 {
		n, err := strconv.Atoi(s)
		if err != nil || n < 1 {
			return lineRangeSpec{}, exitClassf(10, "invalid line range %q (use N, from-to, or from-$ with 1-based lines)", raw)
		}
		return lineRangeSpec{From: n, To: n}, nil
	}
	left := strings.TrimSpace(s[:dash])
	right := strings.TrimSpace(s[dash+1:])
	if left == "" || right == "" || strings.ContainsRune(right, '-') {
		return lineRangeSpec{}, exitClassf(10, "invalid line range %q (use N, from-to, or from-$ with 1-based lines)", raw)
	}
	from, err := strconv.Atoi(left)
	if err != nil || from < 1 {
		return lineRangeSpec{}, exitClassf(10, "invalid start line in %q (must be >= 1)", raw)
	}
	if right == "$" || strings.EqualFold(right, "end") {
		return lineRangeSpec{From: from, ToEnd: true}, nil
	}
	to, err := strconv.Atoi(right)
	if err != nil || to < from {
		return lineRangeSpec{}, exitClassf(10, "invalid end line in %q (must be >= start line %d or $)", raw, from)
	}
	return lineRangeSpec{From: from, To: to}, nil
}

func compileDotNetRegex(pattern string) (*regexp2.Regexp, error) {
	return compileDotNetRegexWithOptions(pattern, 0)
}

func compileDotNetRegexWithOptions(pattern string, extra regexp2.RegexOptions) (*regexp2.Regexp, error) {
	canonPat, _ := canonicalizeEOLWithMap(pattern)
	re, err := regexp2.Compile(canonPat, regexp2.Multiline|extra)
	if err != nil {
		return nil, exitClassf(10, "invalid .NET regex pattern %q: %v", pattern, err)
	}
	re.MatchTimeout = replaceTextRegexTimeout
	return re, nil
}

func findRegexMatches(re *regexp2.Regexp, text string) ([]regexTextMatch, []rune, error) {
	canonText, origByteOff := canonicalizeEOLWithMap(text)
	runes := make([]rune, 0, len(canonText))
	runeToCanonByte := make([]int, 0, len(canonText)+1)
	for bOff, r := range canonText {
		runeToCanonByte = append(runeToCanonByte, bOff)
		runes = append(runes, r)
	}
	runeToCanonByte = append(runeToCanonByte, len(canonText))

	m, err := re.FindRunesMatch(runes)
	if err != nil {
		return nil, nil, err
	}

	var matches []regexTextMatch
	prevCanonByte := 0
	line := 1
	for m != nil {
		canonStart := runeToCanonByte[m.Index]
		canonEnd := runeToCanonByte[m.Index+m.Length]
		line += strings.Count(canonText[prevCanonByte:canonStart], "\n")
		prevCanonByte = canonStart

		matches = append(matches, regexTextMatch{
			OrigStart: origByteOff[canonStart],
			OrigEnd:   origByteOff[canonEnd],
			Line:      line,
			Match:     m,
		})

		m, err = re.FindNextMatch(m)
		if err != nil {
			return nil, nil, err
		}
	}
	return matches, runes, nil
}

// expandDotNetReplacement expands .NET Regex.Replace substitution tokens:
// $$, $&, $`, $', $+, $_, $1..$n, ${n}, ${name}.
func expandDotNetReplacement(m *regexp2.Match, runes []rune, template string) string {
	if !strings.ContainsRune(template, '$') {
		return template
	}
	var b strings.Builder
	b.Grow(len(template))
	for i := 0; i < len(template); {
		if template[i] != '$' {
			b.WriteByte(template[i])
			i++
			continue
		}
		if i+1 >= len(template) {
			b.WriteByte('$')
			break
		}
		next := template[i+1]
		switch {
		case next == '$':
			b.WriteByte('$')
			i += 2
		case next == '&':
			b.WriteString(m.String())
			i += 2
		case next == '`':
			b.WriteString(string(runes[:m.Index]))
			i += 2
		case next == '\'':
			b.WriteString(string(runes[m.Index+m.Length:]))
			i += 2
		case next == '+':
			if m.GroupCount() > 1 {
				if g := m.GroupByNumber(m.GroupCount() - 1); g != nil {
					b.WriteString(g.String())
				}
			}
			i += 2
		case next == '_':
			b.WriteString(string(runes))
			i += 2
		case next == '{':
			closeRel := strings.IndexByte(template[i+2:], '}')
			if closeRel > 0 {
				name := template[i+2 : i+2+closeRel]
				var g *regexp2.Group
				if isAllASCIIDigits(name) {
					if n, err := strconv.Atoi(name); err == nil {
						g = m.GroupByNumber(n)
					}
				} else {
					g = m.GroupByName(name)
				}
				if g != nil {
					b.WriteString(g.String())
				} else {
					b.WriteString(template[i : i+2+closeRel+1])
				}
				i += 2 + closeRel + 1
			} else {
				b.WriteString("${")
				i += 2
			}
		case next >= '0' && next <= '9':
			j := i + 1
			for j < len(template) && template[j] >= '0' && template[j] <= '9' {
				j++
			}
			if n, err := strconv.Atoi(template[i+1 : j]); err == nil {
				if g := m.GroupByNumber(n); g != nil {
					b.WriteString(g.String())
				} else {
					b.WriteString(template[i:j])
				}
			} else {
				b.WriteString(template[i:j])
			}
			i = j
		default:
			b.WriteByte('$')
			b.WriteByte(next)
			i += 2
		}
	}
	return b.String()
}

func applyRegexReplacement(origText string, matches []regexTextMatch, runes []rune, newText string, fileDominantEOL string) (string, error) {
	if len(matches) == 0 {
		return origText, nil
	}
	canonNew, _ := canonicalizeEOLWithMap(newText)
	var b strings.Builder
	b.Grow(len(origText))
	cursor := 0
	for _, rm := range matches {
		b.WriteString(origText[cursor:rm.OrigStart])
		expanded := expandDotNetReplacement(rm.Match, runes, canonNew)
		written, err := renderReplacement(origText[rm.OrigStart:rm.OrigEnd], "", expanded, fileDominantEOL)
		if err != nil {
			return "", err
		}
		b.WriteString(written)
		cursor = rm.OrigEnd
	}
	b.WriteString(origText[cursor:])
	return b.String(), nil
}

func splitPreservingLines(text string) []textLine {
	if text == "" {
		return nil
	}
	var lines []textLine
	start := 0
	for i := 0; i < len(text); {
		if text[i] == '\r' {
			eolLen := 1
			if i+1 < len(text) && text[i+1] == '\n' {
				eolLen = 2
			}
			lines = append(lines, textLine{
				Body: text[start:i],
				EOL:  text[i : i+eolLen],
			})
			i += eolLen
			start = i
		} else if text[i] == '\n' {
			lines = append(lines, textLine{
				Body: text[start:i],
				EOL:  "\n",
			})
			i++
			start = i
		} else {
			i++
		}
	}
	if start < len(text) {
		lines = append(lines, textLine{
			Body: text[start:],
			EOL:  "",
		})
	}
	return lines
}

func fallbackInsertEOL(fileDominantEOL string, newText string) string {
	if fileDominantEOL != "" {
		return fileDominantEOL
	}
	if se := spanEOL(newText); se != "" {
		return se
	}
	return "\r\n"
}

func stripSingleTrailingEOL(s string) (body string, eol string) {
	switch {
	case strings.HasSuffix(s, "\r\n"):
		return s[:len(s)-2], "\r\n"
	case strings.HasSuffix(s, "\n"):
		return s[:len(s)-1], "\n"
	case strings.HasSuffix(s, "\r"):
		return s[:len(s)-1], "\r"
	default:
		return s, ""
	}
}

func normalizeInsertedLines(newText string, eol string) string {
	trimmed, _ := stripSingleTrailingEOL(newText)
	return convertEOL(trimmed, eol)
}

func writeInsertedLines(b *strings.Builder, lines []textLine, matched map[int]bool, mode textPairMode, newText string, literal bool, fileDominantEOL string) {
	for idx, ln := range lines {
		if !matched[idx] {
			b.WriteString(ln.Body)
			b.WriteString(ln.EOL)
			continue
		}
		if literal {
			// Spliced at the line boundary with nothing added.
			if mode == textModeInsertBefore {
				b.WriteString(newText)
			}
			b.WriteString(ln.Body)
			b.WriteString(ln.EOL)
			if mode == textModeInsertAfter {
				b.WriteString(newText)
			}
			continue
		}
		if mode == textModeInsertBefore {
			lineEOL := ln.EOL
			if lineEOL == "" {
				lineEOL = fallbackInsertEOL(fileDominantEOL, newText)
			}
			b.WriteString(normalizeInsertedLines(newText, lineEOL))
			b.WriteString(lineEOL)
			b.WriteString(ln.Body)
			b.WriteString(ln.EOL)
			continue
		}
		// textModeInsertAfter
		if ln.EOL != "" {
			b.WriteString(ln.Body)
			b.WriteString(ln.EOL)
			b.WriteString(normalizeInsertedLines(newText, ln.EOL))
			b.WriteString(ln.EOL)
		} else {
			insEOL := fallbackInsertEOL(fileDominantEOL, newText)
			b.WriteString(ln.Body)
			b.WriteString(insEOL)
			b.WriteString(normalizeInsertedLines(newText, insEOL))
		}
	}
}

func applyLineInsert(origText string, pair textPairSpec, fileDominantEOL string) (result string, count int, foundLines []int, outOfRangeDetail string, err error) {
	lines := splitPreservingLines(origText)

	if pair.AnchorLine > 0 {
		if pair.AnchorLine > len(lines) {
			return "", 0, nil, fmt.Sprintf("line %d is out of range (file has %d line(s))", pair.AnchorLine, len(lines)), nil
		}
		matched := map[int]bool{pair.AnchorLine - 1: true}
		var b strings.Builder
		b.Grow(len(origText) + len(pair.New) + 4)
		writeInsertedLines(&b, lines, matched, pair.Mode, pair.New, pair.LiteralNewlines, fileDominantEOL)
		return b.String(), 1, nil, "", nil
	}

	matched := make(map[int]bool)
	canonAnchor := ""
	if pair.AnchorRegex == nil {
		canonAnchor, _ = canonicalizeEOLWithMap(pair.Old)
	}
	for idx, ln := range lines {
		hit := false
		if pair.AnchorRegex != nil {
			var merr error
			hit, merr = pair.AnchorRegex.MatchString(ln.Body)
			if merr != nil {
				return "", 0, nil, "", merr
			}
		} else if canonAnchor != "" {
			hit = strings.Contains(ln.Body, canonAnchor)
		}
		if hit {
			matched[idx] = true
			foundLines = append(foundLines, idx+1)
		}
	}

	if !pair.Expect.Matches(len(foundLines)) {
		return "", 0, foundLines, "", nil
	}

	var b strings.Builder
	b.Grow(len(origText) + len(foundLines)*(len(pair.New)+4))
	writeInsertedLines(&b, lines, matched, pair.Mode, pair.New, pair.LiteralNewlines, fileDominantEOL)
	return b.String(), len(foundLines), foundLines, "", nil
}

func applyLineAppend(origText string, newText string, fileDominantEOL string) (string, int) {
	if origText == "" {
		insEOL := fallbackInsertEOL(fileDominantEOL, newText)
		return convertEOL(newText, insEOL), 1
	}
	_, trailingEOL := stripSingleTrailingEOL(origText)
	insEOL := trailingEOL
	if insEOL == "" {
		insEOL = fallbackInsertEOL(fileDominantEOL, newText)
	}
	body := normalizeInsertedLines(newText, insEOL)
	if trailingEOL != "" {
		return origText + body + trailingEOL, 1
	}
	return origText + insEOL + body, 1
}

func applyLineDelete(origText string, rng lineRangeSpec) (result string, deleted int, outOfRangeDetail string) {
	lines := splitPreservingLines(origText)
	if len(lines) == 0 {
		return "", 0, fmt.Sprintf("line range %d.. is out of range (file has 0 lines)", rng.From)
	}
	to := rng.To
	if rng.ToEnd {
		to = len(lines)
	}
	if rng.From < 1 || rng.From > len(lines) || to > len(lines) || to < rng.From {
		return "", 0, fmt.Sprintf("line range %d-%d is out of range (file has %d line(s))", rng.From, to, len(lines))
	}

	origHadTrailing := lines[len(lines)-1].EOL != ""
	kept := make([]textLine, 0, len(lines)-(to-rng.From+1))
	kept = append(kept, lines[:rng.From-1]...)
	kept = append(kept, lines[to:]...)
	deleted = to - rng.From + 1

	if len(kept) == 0 {
		return "", deleted, ""
	}
	if !origHadTrailing && to == len(lines) {
		kept[len(kept)-1].EOL = ""
	}

	var b strings.Builder
	b.Grow(len(origText))
	for _, ln := range kept {
		b.WriteString(ln.Body)
		b.WriteString(ln.EOL)
	}
	return b.String(), deleted, ""
}
