package inspectrule

import (
	"errors"
	"fmt"
	"path/filepath"
	"slices"
	"strings"
)

// A path glob is written as `src/**/*.{ts,tsx}`: a `**` segment is zero or more
// folders, a brace group with a comma is one of its parts. ExpandPattern turns it
// into patterns that MatchName always knew, so whoever gets them - a walk, the
// index, a service or a remote computer of an older version - answers the same.
//
// A star goes over a slash here (see fits). So `**/` before a star adds nothing,
// and before anything else it is "nothing" or `*/`.

const (
	maxBraceBranches   = 64  // alternatives one written pattern may have
	maxExpandedPattern = 256 // patterns one written pattern may become
)

// ValidatePattern reports why a written pattern cannot be used, or nil.
func ValidatePattern(raw string) error {
	_, err := ExpandPattern(raw)
	return err
}

// NormalizePattern gives a written pattern the form MatchName takes: lower case,
// slashes, no leading "./".
func NormalizePattern(raw string) string {
	p := strings.ToLower(strings.ReplaceAll(raw, `\`, "/"))
	for strings.HasPrefix(p, "./") {
		p = p[len("./"):]
	}
	return p
}

// ExpandPattern normalizes a written pattern and returns the patterns without
// `**/` and without alternatives that together mean the same. A pattern that has
// neither comes back alone.
func ExpandPattern(raw string) ([]string, error) {
	p := NormalizePattern(raw)
	if strings.TrimSpace(p) == "" {
		return nil, errors.New("the pattern is empty")
	}
	if err := checkBraces(p); err != nil {
		return nil, err
	}
	branches, ok := rewrite([]string{p}, maxBraceBranches, splitAlternatives)
	if !ok {
		return nil, fmt.Errorf("the braces give more than %d alternatives", maxBraceBranches)
	}
	for i, b := range branches {
		branches[i] = NormalizePattern(b)
	}
	patterns, ok := rewrite(branches, maxExpandedPattern, splitDoubleStar)
	if !ok {
		return nil, fmt.Errorf("the pattern stands for more than %d simple patterns", maxExpandedPattern)
	}
	out := patterns[:0]
	for _, p := range patterns {
		if _, err := filepath.Match(p, "test"); err != nil {
			return nil, err
		}
		if !slices.Contains(out, p) {
			out = append(out, p)
		}
	}
	return out, nil
}

// rewrite applies split until it has nothing to split, in the order written. It
// gives up as soon as more than limit patterns are certain: each one still
// waiting becomes at least one.
func rewrite(patterns []string, limit int, split func(string) []string) ([]string, bool) {
	waiting := slices.Clone(patterns)
	slices.Reverse(waiting)
	var done []string
	for len(waiting) > 0 {
		if len(done)+len(waiting) > limit {
			return nil, false
		}
		p := waiting[len(waiting)-1]
		waiting = waiting[:len(waiting)-1]
		parts := split(p)
		if parts == nil {
			done = append(done, p)
			continue
		}
		slices.Reverse(parts)
		waiting = append(waiting, parts...)
	}
	return done, true
}

// hasPathGlob reports whether ExpandPattern would change a normalized pattern.
func hasPathGlob(p string) bool {
	return strings.HasPrefix(p, "./") || doubleStar(p) >= 0 || alternation(p) != nil
}

// spelledOut returns the simple patterns a pattern of a filter stands for besides
// itself. The pattern itself stays in the filter: a caller that did not expand it
// may mean a name spelled with braces.
func spelledOut(p string) []string {
	if !hasPathGlob(p) {
		return nil
	}
	out, err := ExpandPattern(p)
	if err != nil {
		return nil
	}
	return out
}

// doubleStar finds the first `**` segment that has something after it, or -1.
func doubleStar(p string) int {
	for from := 0; ; {
		i := strings.Index(p[from:], "**/")
		if i < 0 {
			return -1
		}
		i += from
		if (i == 0 || p[i-1] == '/') && i+len("**/") < len(p) {
			return i
		}
		from = i + 1
	}
}

func splitDoubleStar(p string) []string {
	i := doubleStar(p)
	if i < 0 {
		return nil
	}
	head, rest := p[:i], p[i+len("**/"):]
	if rest[0] == '*' || (head == "" && !strings.Contains(rest, "/")) {
		return []string{head + rest}
	}
	return []string{head + rest, head + "*/" + rest}
}

func splitAlternatives(p string) []string {
	cuts := alternation(p)
	if cuts == nil {
		return nil
	}
	head, tail := p[:cuts[0]], p[cuts[len(cuts)-1]+1:]
	parts := make([]string, 0, len(cuts)-1)
	for i := 1; i < len(cuts); i++ {
		parts = append(parts, head+p[cuts[i-1]+1:cuts[i]]+tail)
	}
	return parts
}

// alternation returns where the first brace group with a comma of its own opens,
// has its commas and closes, or nil. A group without a comma, such as the {guid}
// of a Windows name, is plain text, and so is a brace inside [ ].
func alternation(p string) []int {
	for i := strings.IndexByte(p, '{'); i >= 0 && i < len(p); i++ {
		if p[i] != '{' || insideClass(p, i) {
			continue
		}
		cuts, depth := []int{i}, 0
		for j := i; j < len(p); j++ {
			switch p[j] {
			case '[':
				j = classEnd(p, j)
			case '{':
				depth++
			case ',':
				if depth == 1 {
					cuts = append(cuts, j)
				}
			case '}':
				depth--
			}
			if depth == 0 {
				if len(cuts) > 1 {
					return append(cuts, j)
				}
				break
			}
		}
	}
	return nil
}

func checkBraces(p string) error {
	depth := 0
	for i := 0; i < len(p); i++ {
		switch p[i] {
		case '[':
			i = classEnd(p, i)
		case '{':
			depth++
		case '}':
			if depth--; depth < 0 {
				return errors.New("a closing brace has no opening one; write [}] for the character itself")
			}
		}
	}
	if depth > 0 {
		return errors.New("a brace is not closed; write [{] for the character itself")
	}
	return nil
}

// classEnd returns the last byte of the character class that opens at i, or i
// when the bracket is never closed.
func classEnd(p string, i int) int {
	if n := strings.IndexByte(p[i:], ']'); n > 0 {
		return i + n
	}
	return i
}

func insideClass(p string, at int) bool {
	for i := 0; i < at; i++ {
		if p[i] == '[' {
			if i = classEnd(p, i); i > at {
				return true
			}
		}
	}
	return false
}
