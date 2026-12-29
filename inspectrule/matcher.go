package inspectrule

import (
	"strings"
	"unicode/utf8"
	"unsafe"
)

// Matcher answers what MatchName answers, for patterns asked of millions of
// entries: it allocates nothing for an ASCII name, and the path of an entry is
// put together only for a pattern that has a slash. It is not safe for
// concurrent use.
type Matcher struct {
	all   bool
	names []namePattern
	paths []string
	name  []byte // scratch: a lower-cased name
	path  []byte // scratch: a relative path
}

// namePattern is one pattern without a slash. A literal with a star at one or
// both ends is compared directly; anything else goes to fits.
type namePattern struct {
	pattern, literal string
	head, tail       bool // a star before, after the literal
	plain            bool
}

// NewMatcher takes the same lower-case, slash separated patterns as MatchName.
func NewMatcher(patterns []string) *Matcher {
	m := &Matcher{all: len(patterns) == 0}
	for _, p := range patterns {
		m.add(p)
		for _, simple := range spelledOut(p) {
			m.add(simple)
		}
	}
	return m
}

func (m *Matcher) add(p string) {
	if strings.Contains(p, "/") {
		m.paths = append(m.paths, p)
		return
	}
	n := namePattern{pattern: p}
	n.literal, n.head = strings.CutPrefix(p, "*")
	n.literal, n.tail = strings.CutSuffix(n.literal, "*")
	n.plain = !strings.ContainsAny(n.literal, `*?[\`)
	m.names = append(m.names, n)
}

// Name reports whether there is no pattern, or the base name of an entry matches
// a pattern without a slash. The name is not kept.
func (m *Matcher) Name(base string) bool {
	if m.all {
		return true
	}
	if len(m.names) == 0 {
		return false
	}
	low := m.lower(base)
	for i := range m.names {
		if m.names[i].match(low) {
			return true
		}
	}
	return false
}

// WantsPath reports whether some pattern has a slash, so that Path must be asked
// too.
func (m *Matcher) WantsPath() bool { return len(m.paths) > 0 }

// Path reports whether the path of an entry, its folder's relative path and its
// name, matches a pattern with a slash.
func (m *Matcher) Path(dir, base string) bool {
	m.path = m.path[:0]
	if dir != "" {
		m.path = append(append(m.path, dir...), '/')
	}
	m.path = append(m.path, base...)
	low := strings.ToLower(unsafe.String(unsafe.SliceData(m.path), len(m.path)))
	for _, p := range m.paths {
		if fits(p, low) {
			return true
		}
	}
	return false
}

// lower is strings.ToLower; for an ASCII name the result lives in the scratch
// buffer until the next call.
func (m *Matcher) lower(s string) string {
	upper := false
	for i := 0; i < len(s); i++ {
		c := s[i]
		if c >= utf8.RuneSelf {
			return strings.ToLower(s)
		}
		upper = upper || ('A' <= c && c <= 'Z')
	}
	if !upper {
		return s
	}
	m.name = append(m.name[:0], s...)
	for i, c := range m.name {
		if 'A' <= c && c <= 'Z' {
			m.name[i] = c + ('a' - 'A')
		}
	}
	return unsafe.String(unsafe.SliceData(m.name), len(m.name))
}

func (n *namePattern) match(low string) bool {
	switch {
	case !n.plain:
		return fits(n.pattern, low)
	case n.head && n.tail:
		return strings.Contains(low, n.literal)
	case n.head:
		return strings.HasSuffix(low, n.literal)
	case n.tail:
		return strings.HasPrefix(low, n.literal)
	}
	return low == n.literal
}
