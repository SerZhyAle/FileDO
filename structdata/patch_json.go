package structdata

import (
	"fmt"
	"strings"
)

type jsonSpan struct {
	start int
	end   int
}

func applyJSONPatchOps(text string, meta FileMeta, ops []PatchOp, create bool) (string, int, error) {
	eol := effectiveEOL(meta)
	cur := text
	applied := 0
	for _, op := range ops {
		doc, err := ParseJSON(cur)
		if err != nil {
			return "", applied, err
		}
		p, err := ParsePath(op.Path)
		if err != nil {
			return "", applied, err
		}
		if op.Kind == "set" {
			cur, err = applyJSONSet(cur, doc, p, op, eol, create)
		} else {
			cur, err = applyJSONDelete(cur, doc, p)
		}
		if err != nil {
			return "", applied, err
		}
		applied++
	}
	return cur, applied, nil
}

func parseJSONPatchValue(op PatchOp) *JSONNode {
	if op.ForceString {
		return &JSONNode{Kind: JSONStringKind, Raw: quoteJSON(op.Value)}
	}
	trimmed := strings.TrimSpace(op.Value)
	if trimmed != "" {
		if parsed, err := ParseJSON(trimmed); err == nil {
			return parsed.Root
		}
	}
	return &JSONNode{Kind: JSONStringKind, Raw: quoteJSON(op.Value)}
}

func applyJSONSet(text string, doc *JSONDocument, p Path, op PatchOp, eol string, create bool) (string, error) {
	valNode := parseJSONPatchValue(op)
	if len(p.Segments) == 0 {
		baseIndent := lineIndentAt(text, doc.Root.Start)
		repl := formatJSONValue(valNode, doc.Indent, eol, baseIndent)
		return text[:doc.Root.Start] + repl + text[doc.Root.End:], nil
	}
	parent, err := walkJSONParent(doc.Root, p)
	if err != nil {
		return "", err
	}
	last := p.Segments[len(p.Segments)-1]
	switch {
	case last.Kind == SegmentIndex && parent.Kind == JSONArrayKind:
		if last.Index >= len(parent.Array.Items) {
			return "", &MissingKeyError{Path: p.Raw, Segment: last.String(), Available: jsonChildren(parent)}
		}
		target := parent.Array.Items[last.Index]
		baseIndent := lineIndentAt(text, target.Start)
		repl := formatJSONValue(valNode, doc.Indent, eol, baseIndent)
		return text[:target.Start] + repl + text[target.End:], nil
	case last.Kind != SegmentIndex && parent.Kind == JSONObjectKind:
		key := last.Key()
		idx := -1
		for i, m := range parent.Object.Members {
			if m.Key == key {
				idx = i // last matching duplicate wins, matching GetJSON
			}
		}
		if idx >= 0 {
			target := parent.Object.Members[idx].Value
			keyStart := jsonMemberKeyStart(text, parent.Object.Members[idx])
			baseIndent := lineIndentAt(text, keyStart)
			repl := formatJSONValue(valNode, doc.Indent, eol, baseIndent)
			return text[:target.Start] + repl + text[target.End:], nil
		}
		if !create {
			return "", &MissingKeyError{Path: p.Raw, Segment: last.String(), Available: jsonChildren(parent)}
		}
		return insertJSONMember(text, doc, parent, key, valNode, eol), nil
	default:
		return "", &MissingKeyError{Path: p.Raw, Segment: last.String(), Available: jsonChildren(parent)}
	}
}

func applyJSONDelete(text string, doc *JSONDocument, p Path) (string, error) {
	if len(p.Segments) == 0 {
		return "", fmt.Errorf("cannot delete the JSON root value")
	}
	cur := text
	// Remove duplicate matching object keys one at a time from last to first
	// so every occurrence is deleted without stale offsets.
	for deleted := 0; ; deleted++ {
		if deleted > 0 {
			var err error
			doc, err = ParseJSON(cur)
			if err != nil {
				return "", err
			}
		}
		parent, err := walkJSONParent(doc.Root, p)
		if err != nil {
			return "", err
		}
		last := p.Segments[len(p.Segments)-1]
		switch {
		case last.Kind == SegmentIndex && parent.Kind == JSONArrayKind:
			if last.Index >= len(parent.Array.Items) {
				return "", &MissingKeyError{Path: p.Raw, Segment: last.String(), Available: jsonChildren(parent)}
			}
			spans := make([]jsonSpan, len(parent.Array.Items))
			for i, item := range parent.Array.Items {
				spans[i] = jsonSpan{start: item.Start, end: item.End}
			}
			return removeJSONListItem(cur, parent.Start, parent.End, spans, last.Index), nil
		case last.Kind != SegmentIndex && parent.Kind == JSONObjectKind:
			key := last.Key()
			idx := -1
			for i, m := range parent.Object.Members {
				if m.Key == key {
					idx = i
				}
			}
			if idx < 0 {
				if deleted > 0 {
					return cur, nil
				}
				return "", &MissingKeyError{Path: p.Raw, Segment: last.String(), Available: jsonChildren(parent)}
			}
			spans := make([]jsonSpan, len(parent.Object.Members))
			for i, m := range parent.Object.Members {
				spans[i] = jsonSpan{start: jsonMemberKeyStart(cur, m), end: m.Value.End}
			}
			cur = removeJSONListItem(cur, parent.Start, parent.End, spans, idx)
		default:
			return "", &MissingKeyError{Path: p.Raw, Segment: last.String(), Available: jsonChildren(parent)}
		}
	}
}

func walkJSONParent(root *JSONNode, p Path) (*JSONNode, error) {
	node := root
	for _, seg := range p.Segments[:len(p.Segments)-1] {
		var next *JSONNode
		switch {
		case seg.Kind == SegmentIndex && node.Kind == JSONArrayKind:
			if seg.Index < len(node.Array.Items) {
				next = node.Array.Items[seg.Index]
			}
		case seg.Kind != SegmentIndex && node.Kind == JSONObjectKind:
			for _, m := range node.Object.Members {
				if m.Key == seg.Key() {
					next = m.Value
				}
			}
		}
		if next == nil {
			return nil, &MissingKeyError{Path: p.Raw, Segment: seg.String(), Available: jsonChildren(node)}
		}
		node = next
	}
	return node, nil
}

func jsonMemberKeyStart(text string, m JSONMember) int {
	pos := m.Value.Start
	for pos > 0 && strings.IndexByte(" \t\r\n:", text[pos-1]) >= 0 {
		pos--
	}
	return max(0, pos-len(m.RawKey))
}

func jsonMemberColon(text string, m JSONMember) string {
	keyStart := jsonMemberKeyStart(text, m)
	keyEnd := keyStart + len(m.RawKey)
	if keyEnd >= 0 && keyEnd <= m.Value.Start {
		return text[keyEnd:m.Value.Start]
	}
	return ": "
}

func detectJSONCommaSep(text string, obj *JSONObject, indent string) string {
	if len(obj.Members) >= 2 {
		prevEnd := obj.Members[0].Value.End
		nextStart := jsonMemberKeyStart(text, obj.Members[1])
		gap := text[prevEnd:nextStart]
		if !strings.ContainsAny(gap, "\r\n") {
			return gap
		}
	}
	if indent != "" {
		return ", "
	}
	return ","
}

func insertJSONMember(text string, doc *JSONDocument, parent *JSONNode, key string, valNode *JSONNode, eol string) string {
	multiline := strings.ContainsAny(text[parent.Start:parent.End], "\r\n")
	rawKey := quoteJSON(key)
	colon := ":"
	if doc.Indent != "" || multiline {
		colon = ": "
	}
	if len(parent.Object.Members) > 0 {
		colon = jsonMemberColon(text, parent.Object.Members[len(parent.Object.Members)-1])
	}
	if !multiline && (len(parent.Object.Members) > 0 || doc.Indent == "") {
		val := formatJSONValue(valNode, "", eol, "")
		if len(parent.Object.Members) == 0 {
			return text[:parent.Start+1] + rawKey + colon + val + text[parent.End-1:]
		}
		comma := detectJSONCommaSep(text, parent.Object, doc.Indent)
		lastEnd := parent.Object.Members[len(parent.Object.Members)-1].Value.End
		return text[:lastEnd] + comma + rawKey + colon + val + text[lastEnd:]
	}
	indentUnit := doc.Indent
	if indentUnit == "" {
		indentUnit = "  "
	}
	closeIndent := lineIndentAt(text, parent.End-1)
	if len(parent.Object.Members) == 0 {
		childIndent := lineIndentAt(text, parent.Start) + indentUnit
		if closeIndent == lineIndentAt(text, parent.Start) {
			childIndent = closeIndent + indentUnit
		}
		val := formatJSONValue(valNode, indentUnit, eol, childIndent)
		inner := eol + childIndent + rawKey + colon + val + eol + closeIndent
		return text[:parent.Start+1] + inner + text[parent.End-1:]
	}
	lastMember := parent.Object.Members[len(parent.Object.Members)-1]
	lastKeyStart := jsonMemberKeyStart(text, lastMember)
	childIndent := lineIndentAt(text, lastKeyStart)
	val := formatJSONValue(valNode, indentUnit, eol, childIndent)
	insert := "," + eol + childIndent + rawKey + colon + val
	return text[:lastMember.Value.End] + insert + text[lastMember.Value.End:]
}

func removeJSONListItem(text string, parentStart, parentEnd int, items []jsonSpan, idx int) string {
	if len(items) == 1 {
		return text[:parentStart+1] + text[parentEnd-1:]
	}
	cur := items[idx]
	if idx == len(items)-1 {
		prevEnd := items[idx-1].end
		return text[:prevEnd] + text[cur.end:]
	}
	nextStart := items[idx+1].start
	// When the deleted item and its successor each start on their own line,
	// drop the full line including its indentation and trailing comma.
	curLineStart := lineStartAt(text, cur.start)
	nextLineStart := lineStartAt(text, nextStart)
	onlyIndentBefore := strings.Trim(text[curLineStart:cur.start], " \t") == ""
	hasNewlineAfter := strings.ContainsAny(text[cur.end:nextStart], "\r\n")
	if curLineStart > parentStart && onlyIndentBefore && hasNewlineAfter && nextLineStart > cur.end {
		return text[:curLineStart] + text[nextLineStart:]
	}
	return text[:cur.start] + text[nextStart:]
}

func formatJSONValue(n *JSONNode, indent, eol, baseIndent string) string {
	if indent == "" {
		return compactJSONNode(n)
	}
	switch n.Kind {
	case JSONObjectKind:
		if len(n.Object.Members) == 0 {
			return "{}"
		}
		var b strings.Builder
		childIndent := baseIndent + indent
		b.WriteByte('{')
		b.WriteString(eol)
		for i, m := range n.Object.Members {
			if i > 0 {
				b.WriteByte(',')
				b.WriteString(eol)
			}
			b.WriteString(childIndent)
			b.WriteString(m.RawKey)
			b.WriteString(": ")
			b.WriteString(formatJSONValue(m.Value, indent, eol, childIndent))
		}
		b.WriteString(eol)
		b.WriteString(baseIndent)
		b.WriteByte('}')
		return b.String()
	case JSONArrayKind:
		if len(n.Array.Items) == 0 {
			return "[]"
		}
		var b strings.Builder
		childIndent := baseIndent + indent
		b.WriteByte('[')
		b.WriteString(eol)
		for i, item := range n.Array.Items {
			if i > 0 {
				b.WriteByte(',')
				b.WriteString(eol)
			}
			b.WriteString(childIndent)
			b.WriteString(formatJSONValue(item, indent, eol, childIndent))
		}
		b.WriteString(eol)
		b.WriteString(baseIndent)
		b.WriteByte(']')
		return b.String()
	default:
		return n.Raw
	}
}

func compactJSONNode(n *JSONNode) string {
	switch n.Kind {
	case JSONObjectKind:
		var b strings.Builder
		b.WriteByte('{')
		for i, m := range n.Object.Members {
			if i > 0 {
				b.WriteByte(',')
			}
			b.WriteString(m.RawKey)
			b.WriteByte(':')
			b.WriteString(compactJSONNode(m.Value))
		}
		b.WriteByte('}')
		return b.String()
	case JSONArrayKind:
		var b strings.Builder
		b.WriteByte('[')
		for i, item := range n.Array.Items {
			if i > 0 {
				b.WriteByte(',')
			}
			b.WriteString(compactJSONNode(item))
		}
		b.WriteByte(']')
		return b.String()
	default:
		return n.Raw
	}
}

func lineStartAt(text string, pos int) int {
	for pos > 0 && text[pos-1] != '\n' && text[pos-1] != '\r' {
		pos--
	}
	return pos
}

func lineIndentAt(text string, pos int) string {
	start := lineStartAt(text, pos)
	end := start
	for end < len(text) && (text[end] == ' ' || text[end] == '\t') {
		end++
	}
	return text[start:end]
}
