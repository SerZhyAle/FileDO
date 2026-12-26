package structdata

import (
	"fmt"
	"strconv"
	"strings"
)

// SegmentKind tells what one step of a path selects.
type SegmentKind int

const (
	SegmentKey   SegmentKind = iota // object member, element or INI name
	SegmentIndex                    // 0-based position
	SegmentAttr                     // XML attribute, written @name
	SegmentText                     // XML text, written #text
)

// Segment is one step of a Path.
type Segment struct {
	Kind  SegmentKind
	Name  string // key or attribute name, without the @
	Index int
}

// Key is the member name the segment stands for in formats without attributes,
// so that a JSON key such as "@type" needs no quoting.
func (s Segment) Key() string {
	switch s.Kind {
	case SegmentAttr:
		return "@" + s.Name
	case SegmentText:
		return "#text"
	}
	return s.Name
}

func (s Segment) String() string {
	if s.Kind == SegmentIndex {
		return "[" + strconv.Itoa(s.Index) + "]"
	}
	return s.Key()
}

// Path is a parsed field path. No segments means the document root.
type Path struct {
	Raw      string
	Segments []Segment
}

// PathError reports a path that cannot be parsed.
type PathError struct {
	Path     string
	Position int // 0-based byte offset
	Msg      string
}

func (e *PathError) Error() string {
	return fmt.Sprintf("bad path %q at position %d: %s", e.Path, e.Position, e.Msg)
}

// MissingKeyError reports a lookup that found nothing, with what does exist at that level.
type MissingKeyError struct {
	Path      string
	Segment   string
	Available []string
}

func (e *MissingKeyError) Error() string {
	have := "nothing"
	if len(e.Available) > 0 {
		have = strings.Join(e.Available, ", ")
	}
	return fmt.Sprintf("path %q: %q not found; available at this level: %s", e.Path, e.Segment, have)
}

// ParsePath parses dot notation with [n] indices and quoted segments
// ("a.b" or ["a.b"]). Inside quotes a backslash escapes the next character.
func ParsePath(s string) (Path, error) {
	p := Path{Raw: s}
	i := 0
	fail := func(msg string) (Path, error) { return Path{}, &PathError{Path: s, Position: i, Msg: msg} }
	quoted := func() (string, bool) {
		q := s[i]
		var b strings.Builder
		for j := i + 1; j < len(s); j++ {
			switch {
			case s[j] == '\\' && j+1 < len(s) && (s[j+1] == q || s[j+1] == '\\'):
				j++
				b.WriteByte(s[j])
			case s[j] == q:
				i = j + 1
				return b.String(), true
			default:
				b.WriteByte(s[j])
			}
		}
		return "", false
	}
	isQuote := func() bool { return i < len(s) && (s[i] == '"' || s[i] == '\'') }

	needSegment := false
	for i < len(s) {
		switch {
		case s[i] == '[':
			i++
			if isQuote() {
				name, ok := quoted()
				if !ok {
					return fail("unterminated quote")
				}
				p.Segments = append(p.Segments, Segment{Kind: SegmentKey, Name: name})
			} else {
				end := strings.IndexByte(s[i:], ']')
				if end < 0 {
					return fail("missing ]")
				}
				n, err := strconv.Atoi(s[i : i+end])
				if err != nil || n < 0 {
					return fail("index must be a whole number from 0")
				}
				p.Segments = append(p.Segments, Segment{Kind: SegmentIndex, Index: n})
				i += end
			}
			if i >= len(s) || s[i] != ']' {
				return fail("missing ]")
			}
			i++
		case isQuote():
			name, ok := quoted()
			if !ok {
				return fail("unterminated quote")
			}
			p.Segments = append(p.Segments, Segment{Kind: SegmentKey, Name: name})
		default:
			kind := SegmentKey
			if s[i] == '@' {
				kind = SegmentAttr
				i++
			}
			var name string
			if kind == SegmentAttr && isQuote() {
				var ok bool
				if name, ok = quoted(); !ok {
					return fail("unterminated quote")
				}
			} else {
				start := i
				for i < len(s) && s[i] != '.' && s[i] != '[' {
					i++
				}
				name = s[start:i]
			}
			if name == "" {
				return fail("empty segment")
			}
			if kind == SegmentKey && name == "#text" {
				kind, name = SegmentText, ""
			}
			p.Segments = append(p.Segments, Segment{Kind: kind, Name: name})
		}

		needSegment = false
		if i < len(s) {
			switch s[i] {
			case '.':
				i++
				needSegment = true
			case '[':
			default:
				return fail("expected . or [")
			}
		}
	}
	if needSegment {
		return fail("path ends with a dot")
	}
	return p, nil
}
