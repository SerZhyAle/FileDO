//go:build windows

package main

import (
	"regexp"
	"slices"
	"strconv"
	"strings"
	"unicode/utf8"
)

// Which patterns of find-text may take the short way (FILEDO-1977). The short way
// answers from single lines, so a pattern takes it only when no match of it can
// hold a line end and nothing in it looks outside the line of the match. The
// reader below knows a small part of the .NET syntax; whatever it does not know
// leaves the pattern on the present way over the whole text.

const (
	findPlanMaxLiterals = 8
	findPlanMaxDepth    = 40
)

// findTextPlan is the short way of one pattern. literals: every match holds one
// of them, so only the lines that hold one are searched. goRe: no literal to look
// for, and Go's engine gives the same matches as .NET on a line of ASCII.
type findTextPlan struct {
	literals []string
	fold     bool // literals are lower-case ASCII and are found ignoring case
	goRe     *regexp.Regexp
}

// planFindTextPatterns gives the short way of every pattern, nil for the present way.
func planFindTextPatterns(o *findTextOpts) []*findTextPlan {
	plans := make([]*findTextPlan, len(o.patterns))
	for i, p := range o.patterns {
		if o.regex {
			plans[i] = planFindTextRegex(p, o.ignoreCase, o.multiline)
		} else {
			plans[i] = planFindTextLiteral(p, o.ignoreCase)
		}
	}
	return plans
}

// planFindTextLiteral plans the literal search of a pattern without a line end.
func planFindTextLiteral(pattern string, ignoreCase bool) *findTextPlan {
	needle := pattern
	if ignoreCase {
		needle = strings.ToLower(pattern)
	}
	if needle == "" || strings.ContainsAny(needle, "\r\n") || !utf8.ValidString(needle) {
		return nil
	}
	if ignoreCase && !isASCIIText(needle) {
		return nil // case folding beyond ASCII stays with the present way
	}
	return &findTextPlan{literals: []string{needle}, fold: ignoreCase}
}

// planFindTextRegex plans a --regex pattern.
func planFindTextRegex(pattern string, ignoreCase, multiline bool) *findTextPlan {
	if !utf8.ValidString(pattern) || strings.ContainsAny(pattern, "\r\n") {
		return nil
	}
	p := findPatternReader{src: pattern, fold: ignoreCase, singleline: multiline, goSafe: true}
	shape := p.alternation(0)
	// An empty match follows other rules, and a match that may be empty holds no literal.
	if p.bad || p.pos != len(p.src) || shape.min == 0 {
		return nil
	}
	var goRe *regexp.Regexp
	if p.goSafe && (!ignoreCase || isASCIIText(pattern)) {
		flags := "(?m)"
		if ignoreCase {
			flags = "(?mi)"
		}
		goRe, _ = regexp.Compile(flags + pattern)
	}
	// One letter is a weak filter; Go's engine on all cores does better then.
	if shape.literals != nil && (goRe == nil || shortestLen(shape.literals) >= 2) {
		return &findTextPlan{literals: shape.literals, fold: ignoreCase}
	}
	if goRe != nil {
		return &findTextPlan{goRe: goRe}
	}
	return nil
}

func isASCIIText(s string) bool {
	for i := 0; i < len(s); i++ {
		if s[i] >= utf8.RuneSelf {
			return false
		}
	}
	return true
}

func shortestLen(set []string) int {
	n := 0
	for i, s := range set {
		if i == 0 || len(s) < n {
			n = len(s)
		}
	}
	return n
}

// findShape is what a part of a pattern promises: the least number of characters
// it takes, and literals one of which every match of it holds.
type findShape struct {
	min      int
	literals []string
}

// prefer keeps the better filter of two: the longer shortest literal, then fewer.
func prefer(a, b []string) []string {
	if a == nil {
		return b
	}
	if b == nil {
		return a
	}
	la, lb := shortestLen(a), shortestLen(b)
	if lb > la || lb == la && len(b) < len(a) {
		return b
	}
	return a
}

type findPatternReader struct {
	src        string
	pos        int
	fold       bool
	singleline bool
	bad        bool
	goSafe     bool
}

func (p *findPatternReader) peek() byte {
	if p.pos < len(p.src) {
		return p.src[p.pos]
	}
	return 0
}

func (p *findPatternReader) fail() findShape {
	p.bad = true
	p.pos = len(p.src)
	return findShape{}
}

func (p *findPatternReader) alternation(depth int) findShape {
	if depth > findPlanMaxDepth {
		return p.fail()
	}
	out := p.sequence(depth)
	for !p.bad && p.peek() == '|' {
		p.pos++
		next := p.sequence(depth)
		out.min = min(out.min, next.min)
		if out.literals == nil || next.literals == nil {
			out.literals = nil
			continue
		}
		for _, l := range next.literals {
			if !slices.Contains(out.literals, l) {
				out.literals = append(out.literals, l)
			}
		}
		if len(out.literals) > findPlanMaxLiterals {
			out.literals = nil
		}
	}
	return out
}

type findAtomKind int

const (
	findAtomLiteral findAtomKind = iota
	findAtomAnchor               // takes no character
	findAtomOther                // one character of a set
	findAtomGroup
)

func (p *findPatternReader) sequence(depth int) findShape {
	var (
		out findShape
		run []byte // literal characters that stand next to each other in every match
	)
	flush := func() {
		if len(run) > 0 {
			out.literals = prefer(out.literals, []string{string(run)})
			run = run[:0]
		}
	}
	for !p.bad && p.pos < len(p.src) && p.peek() != '|' && p.peek() != ')' {
		kind, lit, group := p.atom(depth)
		if p.bad {
			break
		}
		lo, repeated := p.quantifier()
		if p.bad {
			break
		}
		if kind == findAtomAnchor {
			if repeated {
				return p.fail()
			}
			continue
		}
		switch kind {
		case findAtomLiteral:
			out.min += lo
			// Without case only ASCII is compared here.
			usable := !p.fold || len(lit) == 1 && lit[0] < utf8.RuneSelf
			if p.fold && usable {
				lit = strings.ToLower(lit)
			}
			switch {
			case !usable || lo == 0:
				flush()
			case repeated:
				run = append(run, lit...)
				flush()
				run = append(run, lit...) // the last repeat stands before what follows
			default:
				run = append(run, lit...)
			}
		case findAtomGroup:
			flush()
			out.min += lo * group.min
			if lo > 0 {
				out.literals = prefer(out.literals, group.literals)
			}
			if repeated && group.min == 0 {
				p.goSafe = false // the engines end an empty repeat differently
			}
		default:
			flush()
			out.min += lo
		}
		out.min = min(out.min, 1<<20)
	}
	flush()
	return out
}

func (p *findPatternReader) atom(depth int) (findAtomKind, string, findShape) {
	switch c := p.peek(); c {
	case '(':
		p.pos++
		if p.peek() == '?' {
			p.pos++
			switch p.peek() {
			case ':':
				p.pos++
			case '<', '\'':
				open := p.peek()
				end := byte('>')
				if open == '\'' {
					end, p.goSafe = '\'', false
				}
				p.pos++
				start := p.pos
				for p.pos < len(p.src) && isFindGroupNameByte(p.src[p.pos]) {
					p.pos++
				}
				if p.pos == start || p.peek() != end || p.src[start] >= '0' && p.src[start] <= '9' {
					p.fail() // look-behind, balancing group or an unknown construct
					return findAtomAnchor, "", findShape{}
				}
				p.pos++
			default: // look-ahead, atomic group, conditional, inline options
				p.fail()
				return findAtomAnchor, "", findShape{}
			}
		}
		inner := p.alternation(depth + 1)
		if p.peek() != ')' {
			p.fail()
			return findAtomAnchor, "", findShape{}
		}
		p.pos++
		return findAtomGroup, "", inner
	case '[':
		p.class()
		return findAtomOther, "", findShape{}
	case '.':
		p.pos++
		if p.singleline {
			p.fail()
		}
		return findAtomOther, "", findShape{}
	case '^', '$':
		p.pos++
		return findAtomAnchor, "", findShape{}
	case '\\':
		p.pos++
		e := p.peek()
		p.pos++
		switch e {
		case 'b', 'B':
			return findAtomAnchor, "", findShape{}
		case 'd', 'w':
			return findAtomOther, "", findShape{}
		case 'S':
			p.goSafe = false // \v and Unicode spaces are spaces only to .NET
			return findAtomOther, "", findShape{}
		case 't':
			return findAtomLiteral, "\t", findShape{}
		}
		if isFindEscapedLiteral(e) {
			return findAtomLiteral, string(rune(e)), findShape{}
		}
		p.fail()
		return findAtomAnchor, "", findShape{}
	case '*', '+', '?', '{':
		p.fail()
		return findAtomAnchor, "", findShape{}
	default:
		_, n := utf8.DecodeRuneInString(p.src[p.pos:])
		lit := p.src[p.pos : p.pos+n]
		p.pos += n
		return findAtomLiteral, lit, findShape{}
	}
}

// quantifier reads what follows an atom: the least number of repeats (1 without one).
func (p *findPatternReader) quantifier() (lo int, repeated bool) {
	switch p.peek() {
	case '*':
		lo = 0
		p.pos++
	case '+':
		lo = 1
		p.pos++
	case '?':
		lo = 0
		p.pos++
	case '{':
		end := strings.IndexByte(p.src[p.pos:], '}')
		if end < 0 {
			p.fail()
			return 1, false
		}
		from, to, ranged := strings.Cut(p.src[p.pos+1:p.pos+end], ",")
		n, err := strconv.Atoi(from)
		if err != nil || from[0] < '0' || from[0] > '9' || n > 1000 {
			p.fail()
			return 1, false
		}
		if ranged && to != "" {
			if m, err := strconv.Atoi(to); err != nil || to[0] < '0' || to[0] > '9' || m < n {
				p.fail()
				return 1, false
			}
		}
		lo = n
		p.pos += end + 1
	default:
		return 1, false
	}
	if p.peek() == '?' { // lazy
		p.pos++
	}
	switch p.peek() {
	case '*', '+', '?', '{':
		p.fail()
	}
	return lo, true
}

func isFindGroupNameByte(c byte) bool {
	return c == '_' || c >= '0' && c <= '9' || c >= 'a' && c <= 'z' || c >= 'A' && c <= 'Z'
}

// isFindEscapedLiteral lists the escapes that mean the character itself. \< and
// \' are not among them: they start a back-reference.
func isFindEscapedLiteral(c byte) bool {
	return c != 0 && strings.IndexByte(`.$^{}[]()|*+?\/-"#!%&,:;=@~>`+"` ", c) >= 0
}

// class reads [..] and refuses one that can take a line end.
func (p *findPatternReader) class() {
	p.pos++ // [
	negated := p.peek() == '^'
	if negated {
		p.pos++
	}
	if p.peek() == ']' {
		p.fail()
		return
	}
	lineEnd := false
	// item reads one character of the class; -1 is a set such as \w.
	item := func() rune {
		switch c := p.peek(); c {
		case '[':
			p.fail() // subtraction and [:name:] are read differently
			return -1
		case '\\':
			p.pos++
			e := p.peek()
			p.pos++
			switch e {
			case 'd', 'w':
				return -1
			case 'S':
				p.goSafe = false
				return -1
			case 's':
				lineEnd, p.goSafe = true, false
				return -1
			case 'n':
				lineEnd = true
				return '\n'
			case 'r':
				return '\r'
			case 't':
				return '\t'
			}
			if isFindEscapedLiteral(e) {
				return rune(e)
			}
			p.fail()
			return -1
		default:
			r, n := utf8.DecodeRuneInString(p.src[p.pos:])
			p.pos += n
			return r
		}
	}
	for !p.bad && p.pos < len(p.src) && p.peek() != ']' {
		lo := item()
		if p.bad || p.peek() != '-' || p.pos+1 >= len(p.src) || p.src[p.pos+1] == ']' {
			continue
		}
		if lo < 0 {
			p.goSafe = false // a set before '-' is a literal '-' to .NET
			continue
		}
		p.pos++ // -
		hi := item()
		if p.bad {
			return
		}
		if hi < 0 || hi < lo {
			p.fail()
			return
		}
		if lo <= '\n' && '\n' <= hi {
			lineEnd = true
		}
		if p.fold && !isPlainFoldRange(lo, hi) {
			p.goSafe = false
		}
	}
	if p.bad || p.peek() != ']' || lineEnd != negated {
		p.fail()
		return
	}
	p.pos++
}

// isPlainFoldRange says whether both engines fold the range the same way: inside
// the digits, inside one case of the letters, or without any letter.
func isPlainFoldRange(lo, hi rune) bool {
	switch {
	case lo >= 'a' && hi <= 'z', lo >= 'A' && hi <= 'Z', lo >= '0' && hi <= '9':
		return true
	}
	return hi < 'A' || lo > 'z' && hi < utf8.RuneSelf
}
