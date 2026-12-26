package structdata

import (
	"encoding/json"
	"errors"
	"fmt"
	"strconv"
	"strings"
	"unicode/utf8"
)

// SyntaxError reports malformed content at a 1-based line and column.
type SyntaxError struct {
	Format Format
	Line   int
	Column int
	Msg    string
}

func (e *SyntaxError) Error() string {
	return fmt.Sprintf("%s syntax error at line %d, column %d: %s", e.Format, e.Line, e.Column, e.Msg)
}

func syntaxErrorAt(f Format, text string, offset int, msg string) *SyntaxError {
	offset = max(0, min(offset, len(text)))
	before := strings.ReplaceAll(strings.ReplaceAll(text[:offset], "\r\n", "\n"), "\r", "\n")
	last := strings.LastIndexByte(before, '\n')
	return &SyntaxError{Format: f, Line: strings.Count(before, "\n") + 1, Column: utf8.RuneCountInString(before[last+1:]) + 1, Msg: msg}
}

// detectIndent returns the leading white space of the first indented line.
func detectIndent(text string) string {
	for _, line := range strings.FieldsFunc(text, func(r rune) bool { return r == '\r' || r == '\n' }) {
		rest := strings.TrimLeft(line, " \t")
		if rest != "" && len(rest) < len(line) {
			return line[:len(line)-len(rest)]
		}
	}
	return ""
}

// JSONKind is the type of a JSONNode.
type JSONKind int

const (
	JSONNullKind JSONKind = iota
	JSONBoolKind
	JSONNumberKind
	JSONStringKind
	JSONObjectKind
	JSONArrayKind
)

// JSONNode is one value of a JSON document.
type JSONNode struct {
	Kind   JSONKind
	Object *JSONObject
	Array  *JSONArray
	Raw    string // source text of the value, exactly as written
	Start  int    // byte offsets of Raw in the parsed text
	End    int
}

// JSONMember is one key and value, in source order.
type JSONMember struct {
	Key    string
	RawKey string
	Value  *JSONNode
}

// JSONObject keeps its members in source order, duplicates included.
type JSONObject struct{ Members []JSONMember }

// JSONArray is a JSON array.
type JSONArray struct{ Items []*JSONNode }

// JSONDocument is a parsed JSON text.
type JSONDocument struct {
	Root   *JSONNode
	Indent string // empty for a compact document
}

// ParseJSON parses text that holds exactly one JSON value.
func ParseJSON(text string) (*JSONDocument, error) {
	var whole json.RawMessage
	if err := json.Unmarshal([]byte(text), &whole); err != nil {
		offset := len(text)
		var syn *json.SyntaxError
		if errors.As(err, &syn) && syn.Offset > 0 {
			offset = int(syn.Offset) - 1
		}
		return nil, syntaxErrorAt(FormatJSON, text, offset, err.Error())
	}
	// The text is valid from here on, so the walker does no checking of its own.
	w := &jsonWalker{text: text}
	return &JSONDocument{Root: w.value(), Indent: detectIndent(text)}, nil
}

// ValidateJSON reports whether text is one well formed JSON value.
func ValidateJSON(text string) error {
	_, err := ParseJSON(text)
	return err
}

type jsonWalker struct {
	text string
	pos  int
}

func (w *jsonWalker) skip(set string) {
	for w.pos < len(w.text) && strings.IndexByte(set, w.text[w.pos]) >= 0 {
		w.pos++
	}
}

func (w *jsonWalker) str() string {
	start := w.pos
	for w.pos++; w.text[w.pos] != '"'; w.pos++ {
		if w.text[w.pos] == '\\' {
			w.pos++
		}
	}
	w.pos++
	return w.text[start:w.pos]
}

func (w *jsonWalker) value() *JSONNode {
	const space = " \t\r\n"
	w.skip(space)
	n := &JSONNode{Start: w.pos}
	switch w.text[w.pos] {
	case '{':
		n.Kind, n.Object = JSONObjectKind, &JSONObject{}
		w.pos++
		for {
			w.skip(space + ",")
			if w.text[w.pos] == '}' {
				break
			}
			raw := w.str()
			var key string
			_ = json.Unmarshal([]byte(raw), &key) // a valid literal cannot fail
			w.skip(space + ":")
			n.Object.Members = append(n.Object.Members, JSONMember{Key: key, RawKey: raw, Value: w.value()})
		}
		w.pos++
	case '[':
		n.Kind, n.Array = JSONArrayKind, &JSONArray{}
		w.pos++
		for {
			w.skip(space + ",")
			if w.text[w.pos] == ']' {
				break
			}
			n.Array.Items = append(n.Array.Items, w.value())
		}
		w.pos++
	case '"':
		n.Kind = JSONStringKind
		w.str()
	default:
		switch w.text[w.pos] {
		case 't', 'f':
			n.Kind = JSONBoolKind
		case 'n':
			n.Kind = JSONNullKind
		default:
			n.Kind = JSONNumberKind
		}
		for w.pos < len(w.text) && strings.IndexByte(space+",]}", w.text[w.pos]) < 0 {
			w.pos++
		}
	}
	n.End = w.pos
	n.Raw = w.text[n.Start:n.End]
	return n
}

// Text returns a string value decoded, any other value as written.
func (n *JSONNode) Text() string {
	if n.Kind == JSONStringKind {
		var s string
		if json.Unmarshal([]byte(n.Raw), &s) == nil {
			return s
		}
	}
	return n.Raw
}

// GetJSON returns the value at path. Of duplicate keys the last one wins, as in encoding/json.
func GetJSON(doc *JSONDocument, path string) (*JSONNode, error) {
	p, err := ParsePath(path)
	if err != nil {
		return nil, err
	}
	node := doc.Root
	for _, seg := range p.Segments {
		next := childAt(node, seg)
		if next == nil {
			return nil, &MissingKeyError{Path: path, Segment: seg.String(), Available: jsonChildren(node)}
		}
		node = next
	}
	return node, nil
}

func jsonChildren(n *JSONNode) []string {
	var out []string
	switch n.Kind {
	case JSONObjectKind:
		seen := map[string]bool{}
		for _, m := range n.Object.Members {
			if !seen[m.Key] {
				seen[m.Key] = true
				out = append(out, m.Key)
			}
		}
	case JSONArrayKind:
		for i := range n.Array.Items {
			if i == 20 {
				out = append(out, ".. ["+strconv.Itoa(len(n.Array.Items)-1)+"]")
				break
			}
			out = append(out, "["+strconv.Itoa(i)+"]")
		}
	}
	return out
}
