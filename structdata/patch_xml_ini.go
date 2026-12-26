package structdata

import (
	"fmt"
	"slices"
	"strings"
)

// --- INI patcher ---

func applyINIPatchOps(text string, meta FileMeta, ops []PatchOp, create bool) (string, int, error) {
	doc, err := ParseINI(text)
	if err != nil {
		return "", 0, err
	}
	eol := effectiveEOL(meta)
	applied := 0
	for _, op := range ops {
		p, err := ParsePath(op.Path)
		if err != nil {
			return "", applied, err
		}
		if op.Kind == "set" {
			if err := applyINISet(doc, p, op.Value, eol, create); err != nil {
				return "", applied, err
			}
		} else {
			if err := applyINIDelete(doc, p); err != nil {
				return "", applied, err
			}
		}
		applied++
	}
	return doc.String(), applied, nil
}

func applyINISet(doc *INIDoc, p Path, value, eol string, create bool) error {
	if strings.ContainsAny(value, "\r\n\x00") {
		return fmt.Errorf("INI value cannot contain newlines or NUL bytes")
	}
	segs := p.Segments
	if len(segs) == 0 {
		return fmt.Errorf("cannot set the INI root")
	}
	index := 0
	indexed := segs[len(segs)-1].Kind == SegmentIndex
	if indexed {
		index, segs = segs[len(segs)-1].Index, segs[:len(segs)-1]
	}
	rootAvail := append(iniKeys(doc.pairs("")), doc.sections()...)
	if len(segs) == 0 || segs[0].Kind == SegmentIndex {
		return &MissingKeyError{Path: p.Raw, Segment: p.Segments[0].String(), Available: rootAvail}
	}
	if len(segs) > 2 {
		return &MissingKeyError{Path: p.Raw, Segment: segs[2].String(), Available: nil}
	}
	section := ""
	key := segs[0].Key()
	if len(segs) == 2 {
		if segs[1].Kind == SegmentIndex {
			return &MissingKeyError{Path: p.Raw, Segment: segs[1].String(), Available: iniKeys(doc.pairs(segs[0].Key()))}
		}
		section, key = segs[0].Key(), segs[1].Key()
		if !slices.ContainsFunc(doc.sections(), func(s string) bool { return strings.EqualFold(s, section) }) {
			return &MissingKeyError{Path: p.Raw, Segment: section, Available: rootAvail}
		}
	} else if !indexed && findINILineIndex(doc, "", key, 0) < 0 &&
		slices.ContainsFunc(doc.sections(), func(s string) bool { return strings.EqualFold(s, key) }) {
		return fmt.Errorf("cannot set a scalar value on INI section %q", key)
	}
	if lineIdx := findINILineIndex(doc, section, key, index); lineIdx >= 0 {
		replaceINIPairValue(&doc.Lines[lineIdx], value)
		return nil
	}
	if !create || indexed {
		avail := rootAvail
		if section != "" {
			avail = iniKeys(doc.pairs(section))
		}
		missingSeg := key
		if indexed {
			missingSeg = p.Segments[len(p.Segments)-1].String()
		}
		return &MissingKeyError{Path: p.Raw, Segment: missingSeg, Available: avail}
	}
	if key == "" || strings.ContainsAny(key, "\r\n\x00=:") || strings.HasPrefix(key, ";") || strings.HasPrefix(key, "#") || strings.HasPrefix(key, "[") {
		return fmt.Errorf("invalid INI key name %q", key)
	}
	insertINIPair(doc, section, key, value, eol)
	return nil
}

func applyINIDelete(doc *INIDoc, p Path) error {
	segs := p.Segments
	if len(segs) == 0 {
		return fmt.Errorf("cannot delete the INI root")
	}
	index := 0
	indexed := segs[len(segs)-1].Kind == SegmentIndex
	if indexed {
		index, segs = segs[len(segs)-1].Index, segs[:len(segs)-1]
	}
	rootAvail := append(iniKeys(doc.pairs("")), doc.sections()...)
	if len(segs) == 0 || segs[0].Kind == SegmentIndex {
		return &MissingKeyError{Path: p.Raw, Segment: p.Segments[0].String(), Available: rootAvail}
	}
	if len(segs) > 2 {
		return &MissingKeyError{Path: p.Raw, Segment: segs[2].String(), Available: nil}
	}
	if len(segs) == 1 {
		key := segs[0].Key()
		if indexed {
			lineIdx := findINILineIndex(doc, "", key, index)
			if lineIdx < 0 {
				return &MissingKeyError{Path: p.Raw, Segment: p.Segments[len(p.Segments)-1].String(), Available: rootAvail}
			}
			doc.Lines = slices.Delete(doc.Lines, lineIdx, lineIdx+1)
			return nil
		}
		if removeINIPairs(doc, "", key) > 0 {
			return nil
		}
		if slices.ContainsFunc(doc.sections(), func(s string) bool { return strings.EqualFold(s, key) }) {
			kept := doc.Lines[:0]
			for _, l := range doc.Lines {
				if (l.Kind == INISectionKind || l.Kind == INIPairKind) && strings.EqualFold(l.Section, key) {
					continue
				}
				kept = append(kept, l)
			}
			doc.Lines = kept
			return nil
		}
		return &MissingKeyError{Path: p.Raw, Segment: key, Available: rootAvail}
	}
	section, key := segs[0].Key(), segs[1].Key()
	if !slices.ContainsFunc(doc.sections(), func(s string) bool { return strings.EqualFold(s, section) }) {
		return &MissingKeyError{Path: p.Raw, Segment: section, Available: rootAvail}
	}
	if segs[1].Kind == SegmentIndex {
		return &MissingKeyError{Path: p.Raw, Segment: segs[1].String(), Available: iniKeys(doc.pairs(section))}
	}
	if indexed {
		lineIdx := findINILineIndex(doc, section, key, index)
		if lineIdx < 0 {
			return &MissingKeyError{Path: p.Raw, Segment: p.Segments[len(p.Segments)-1].String(), Available: iniKeys(doc.pairs(section))}
		}
		doc.Lines = slices.Delete(doc.Lines, lineIdx, lineIdx+1)
		return nil
	}
	if removeINIPairs(doc, section, key) == 0 {
		return &MissingKeyError{Path: p.Raw, Segment: key, Available: iniKeys(doc.pairs(section))}
	}
	return nil
}

func findINILineIndex(doc *INIDoc, section, key string, index int) int {
	n := 0
	for i, l := range doc.Lines {
		if l.Kind == INIPairKind && strings.EqualFold(l.Section, section) && strings.EqualFold(l.Key, key) {
			if n == index {
				return i
			}
			n++
		}
	}
	return -1
}

func removeINIPairs(doc *INIDoc, section, key string) int {
	removed := 0
	kept := doc.Lines[:0]
	for _, l := range doc.Lines {
		if l.Kind == INIPairKind && strings.EqualFold(l.Section, section) && strings.EqualFold(l.Key, key) {
			removed++
			continue
		}
		kept = append(kept, l)
	}
	doc.Lines = kept
	return removed
}

func replaceINIPairValue(l *INILine, value string) {
	noLead := strings.TrimLeft(l.Raw, " \t")
	lead := l.Raw[:len(l.Raw)-len(noLead)]
	noTrail := strings.TrimRight(noLead, " \t")
	trail := noLead[len(noTrail):]
	delim := l.Delim
	if delim == "" {
		delim = "="
	}
	l.Raw = lead + l.Key + delim + value + trail
	l.Delim = delim
	l.Value = value
}

func detectINIDelim(doc *INIDoc, section string) string {
	for _, l := range doc.Lines {
		if l.Kind == INIPairKind && strings.EqualFold(l.Section, section) && l.Delim != "" {
			return l.Delim
		}
	}
	for _, l := range doc.Lines {
		if l.Kind == INIPairKind && l.Delim != "" {
			return l.Delim
		}
	}
	return "="
}

func insertINIPair(doc *INIDoc, section, key, value, defaultEOL string) {
	delim := detectINIDelim(doc, section)
	insertAt := len(doc.Lines)
	canonicalSection := section
	if section == "" {
		lastGlobalPair := -1
		firstSection := -1
		for i, l := range doc.Lines {
			if l.Kind == INIPairKind && l.Section == "" {
				lastGlobalPair = i
			}
			if l.Kind == INISectionKind && firstSection < 0 {
				firstSection = i
			}
		}
		switch {
		case lastGlobalPair >= 0:
			insertAt = lastGlobalPair + 1
		case firstSection >= 0:
			insertAt = firstSection
		}
	} else {
		lastHeader := -1
		lastPair := -1
		for i, l := range doc.Lines {
			if l.Kind == INISectionKind && strings.EqualFold(l.Section, section) {
				lastHeader = i
				canonicalSection = l.Section
			}
			if l.Kind == INIPairKind && strings.EqualFold(l.Section, section) {
				lastPair = i
			}
		}
		if lastPair >= 0 {
			insertAt = lastPair + 1
		} else if lastHeader >= 0 {
			insertAt = lastHeader + 1
		}
	}
	lineEOL := defaultEOL
	if insertAt > 0 && doc.Lines[insertAt-1].EOL != "" {
		lineEOL = doc.Lines[insertAt-1].EOL
	} else if insertAt < len(doc.Lines) && doc.Lines[insertAt].EOL != "" {
		lineEOL = doc.Lines[insertAt].EOL
	}
	newLine := INILine{
		Kind:    INIPairKind,
		Raw:     key + delim + value,
		EOL:     lineEOL,
		Section: canonicalSection,
		Key:     key,
		Value:   value,
		Delim:   delim,
	}
	// If appending after a final line that had no trailing EOL, move the missing EOL onto the new line.
	if insertAt == len(doc.Lines) && insertAt > 0 && doc.Lines[insertAt-1].EOL == "" {
		doc.Lines[insertAt-1].EOL = lineEOL
		newLine.EOL = ""
	}
	doc.Lines = slices.Insert(doc.Lines, insertAt, newLine)
}

// --- XML patcher ---

func applyXMLPatchOps(text string, meta FileMeta, ops []PatchOp, create bool) (string, int, error) {
	doc, err := ParseXML(text)
	if err != nil {
		return "", 0, err
	}
	eol := effectiveEOL(meta)
	applied := 0
	for _, op := range ops {
		p, err := ParsePath(op.Path)
		if err != nil {
			return "", applied, err
		}
		if op.Kind == "set" {
			if err := applyXMLSet(doc, p, op.Value, eol, create); err != nil {
				return "", applied, err
			}
		} else {
			if err := applyXMLDelete(doc, p); err != nil {
				return "", applied, err
			}
		}
		applied++
	}
	return doc.String(), applied, nil
}

type xmlResolved struct {
	parent *XMLNode
	node   *XMLNode // resolved target element (or element holding attr/#text); nil if final child element is missing
	seg    Segment
}

func resolveXMLTarget(doc *XMLDocument, p Path) (xmlResolved, error) {
	if len(p.Segments) == 0 {
		return xmlResolved{}, fmt.Errorf("XML path cannot be empty")
	}
	node := doc.Root
	var parent *XMLNode
	var set []*XMLNode
	for i, seg := range p.Segments {
		last := i == len(p.Segments)-1
		missing := func() (xmlResolved, error) {
			return xmlResolved{}, &MissingKeyError{Path: p.Raw, Segment: seg.String(), Available: xmlAvailable(node)}
		}
		switch seg.Kind {
		case SegmentKey:
			if i == 0 && (seg.Name == node.Name || seg.Name == node.Name[strings.IndexByte(node.Name, ':')+1:]) {
				if last {
					return xmlResolved{parent: nil, node: node, seg: seg}, nil
				}
				set = []*XMLNode{node}
				continue
			}
			found := node.elements(seg.Name)
			if len(found) == 0 {
				if last {
					return xmlResolved{parent: node, node: nil, seg: seg}, nil
				}
				return missing()
			}
			if last {
				return xmlResolved{parent: node, node: found[0], seg: seg}, nil
			}
			parent, set, node = node, found, found[0]
		case SegmentIndex:
			from := set
			if from == nil {
				from = node.elements("")
			}
			if seg.Index >= len(from) {
				return missing()
			}
			parent = xmlParent(doc.Root, from[seg.Index])
			node, set = from[seg.Index], nil
			if last {
				return xmlResolved{parent: parent, node: node, seg: seg}, nil
			}
		case SegmentAttr:
			if !last {
				return missing()
			}
			return xmlResolved{parent: node, node: node, seg: seg}, nil
		case SegmentText:
			if !last {
				return missing()
			}
			return xmlResolved{parent: node, node: node, seg: seg}, nil
		}
	}
	return xmlResolved{parent: parent, node: node}, nil
}

func applyXMLSet(doc *XMLDocument, p Path, value, eol string, create bool) error {
	target, err := resolveXMLTarget(doc, p)
	if err != nil {
		return err
	}
	switch target.seg.Kind {
	case SegmentAttr:
		return setXMLAttr(target.node, target.seg.Name, value, p, create)
	case SegmentText:
		setXMLElementText(target.node, value)
		return nil
	default:
		if target.node != nil {
			setXMLElementText(target.node, value)
			return nil
		}
		if !create || target.seg.Kind != SegmentKey {
			return &MissingKeyError{Path: p.Raw, Segment: target.seg.String(), Available: xmlAvailable(target.parent)}
		}
		return insertXMLChildElement(doc, target.parent, target.seg.Name, value, eol)
	}
}

func applyXMLDelete(doc *XMLDocument, p Path) error {
	target, err := resolveXMLTarget(doc, p)
	if err != nil {
		return err
	}
	switch target.seg.Kind {
	case SegmentAttr:
		return deleteXMLAttr(target.node, target.seg.Name, p)
	case SegmentText:
		if target.node.InnerText() == "" {
			return &MissingKeyError{Path: p.Raw, Segment: target.seg.String(), Available: xmlAvailable(target.node)}
		}
		kept := target.node.Children[:0]
		for _, c := range target.node.Children {
			if c.Kind == XMLTextKind {
				continue
			}
			kept = append(kept, c)
		}
		target.node.Children = kept
		return nil
	default:
		if target.node == nil {
			return &MissingKeyError{Path: p.Raw, Segment: target.seg.String(), Available: xmlAvailable(target.parent)}
		}
		if target.parent == nil || target.node == doc.Root {
			return fmt.Errorf("cannot delete the XML root element %q", doc.Root.Name)
		}
		removeXMLChild(target.parent, target.node)
		return nil
	}
}

type xmlTagAttrSpan struct {
	name     string
	wsStart  int // start of whitespace preceding the attribute name
	valStart int // first byte inside quotes
	valEnd   int // closing quote offset
	quote    byte
	tokenEnd int // byte right after closing quote
}

func scanXMLStartTagAttrs(raw string) ([]xmlTagAttrSpan, int, bool) {
	i := 0
	if !strings.HasPrefix(raw, "<") {
		return nil, 0, false
	}
	i++
	// Skip element name.
	for i < len(raw) && !isXMLSpace(raw[i]) && raw[i] != '>' && raw[i] != '/' {
		i++
	}
	var attrs []xmlTagAttrSpan
	for i < len(raw) {
		wsStart := i
		for i < len(raw) && isXMLSpace(raw[i]) {
			i++
		}
		if i >= len(raw) {
			break
		}
		if raw[i] == '>' {
			return attrs, wsStart, false
		}
		if raw[i] == '/' && i+1 < len(raw) && raw[i+1] == '>' {
			return attrs, wsStart, true
		}
		nameStart := i
		for i < len(raw) && !isXMLSpace(raw[i]) && raw[i] != '=' && raw[i] != '>' && raw[i] != '/' {
			i++
		}
		name := raw[nameStart:i]
		for i < len(raw) && isXMLSpace(raw[i]) {
			i++
		}
		if i >= len(raw) || raw[i] != '=' {
			return attrs, i, false
		}
		i++
		for i < len(raw) && isXMLSpace(raw[i]) {
			i++
		}
		if i >= len(raw) || (raw[i] != '"' && raw[i] != '\'') {
			return attrs, i, false
		}
		quote := raw[i]
		i++
		valStart := i
		for i < len(raw) && raw[i] != quote {
			i++
		}
		if i >= len(raw) {
			return attrs, i, false
		}
		valEnd := i
		i++
		attrs = append(attrs, xmlTagAttrSpan{
			name:     name,
			wsStart:  wsStart,
			valStart: valStart,
			valEnd:   valEnd,
			quote:    quote,
			tokenEnd: i,
		})
	}
	return attrs, len(raw), false
}

func isXMLSpace(b byte) bool {
	return b == ' ' || b == '\t' || b == '\r' || b == '\n'
}

func escapeXMLText(s string) string {
	var b strings.Builder
	b.Grow(len(s))
	for i := 0; i < len(s); i++ {
		switch s[i] {
		case '&':
			b.WriteString("&amp;")
		case '<':
			b.WriteString("&lt;")
		case '>':
			b.WriteString("&gt;")
		default:
			b.WriteByte(s[i])
		}
	}
	return b.String()
}

func escapeXMLAttr(s string, quote byte) string {
	var b strings.Builder
	b.Grow(len(s))
	for i := 0; i < len(s); i++ {
		switch s[i] {
		case '&':
			b.WriteString("&amp;")
		case '<':
			b.WriteString("&lt;")
		case '>':
			b.WriteString("&gt;")
		case '\r':
			b.WriteString("&#xD;")
		case '\n':
			b.WriteString("&#xA;")
		case '\t':
			b.WriteString("&#x9;")
		case '"':
			if quote == '"' {
				b.WriteString("&quot;")
			} else {
				b.WriteByte('"')
			}
		case '\'':
			if quote == '\'' {
				b.WriteString("&apos;")
			} else {
				b.WriteByte('\'')
			}
		default:
			b.WriteByte(s[i])
		}
	}
	return b.String()
}

func setXMLAttr(node *XMLNode, name, value string, p Path, create bool) error {
	spans, closeStart, _ := scanXMLStartTagAttrs(node.Raw)
	for _, sp := range spans {
		if sp.name == name {
			escaped := escapeXMLAttr(value, sp.quote)
			node.Raw = node.Raw[:sp.valStart] + escaped + node.Raw[sp.valEnd:]
			for i := range node.Attrs {
				if node.Attrs[i].Name == name {
					node.Attrs[i].Value = value
					break
				}
			}
			return nil
		}
	}
	if !create {
		return &MissingKeyError{Path: p.Raw, Segment: "@" + name, Available: xmlAvailable(node)}
	}
	if strings.ContainsAny(name, " \t\r\n<>=/'\"") || name == "" {
		return fmt.Errorf("invalid XML attribute name %q", name)
	}
	prefix := node.Raw[:closeStart]
	tail := node.Raw[closeStart:]
	escaped := escapeXMLAttr(value, '"')
	node.Raw = prefix + " " + name + `="` + escaped + `"` + tail
	node.Attrs = append(node.Attrs, XMLAttr{Name: name, Value: value})
	return nil
}

func deleteXMLAttr(node *XMLNode, name string, p Path) error {
	spans, _, _ := scanXMLStartTagAttrs(node.Raw)
	for _, sp := range spans {
		if sp.name == name {
			node.Raw = node.Raw[:sp.wsStart] + node.Raw[sp.tokenEnd:]
			node.Attrs = slices.DeleteFunc(node.Attrs, func(a XMLAttr) bool { return a.Name == name })
			return nil
		}
	}
	return &MissingKeyError{Path: p.Raw, Segment: "@" + name, Available: xmlAvailable(node)}
}

func expandSelfClosingXML(node *XMLNode) {
	if node.RawEnd != "" {
		return
	}
	_, closeStart, selfClosing := scanXMLStartTagAttrs(node.Raw)
	if !selfClosing {
		return
	}
	node.Raw = node.Raw[:closeStart] + ">"
	node.RawEnd = "</" + node.Name + ">"
}

func setXMLElementText(node *XMLNode, value string) {
	escaped := escapeXMLText(value)
	expandSelfClosingXML(node)
	hasNonText := slices.ContainsFunc(node.Children, func(c *XMLNode) bool { return c.Kind != XMLTextKind })
	if !hasNonText {
		node.Children = []*XMLNode{{Kind: XMLTextKind, Text: value, Raw: escaped}}
		return
	}
	for _, c := range node.Children {
		if c.Kind == XMLTextKind && strings.TrimSpace(c.Text) != "" {
			leadLen := len(c.Raw) - len(strings.TrimLeft(c.Raw, " \t\r\n"))
			trailStart := len(strings.TrimRight(c.Raw, " \t\r\n"))
			if leadLen <= trailStart {
				c.Raw = c.Raw[:leadLen] + escaped + c.Raw[trailStart:]
			} else {
				c.Raw = escaped
			}
			c.Text = value
			return
		}
	}
	node.Children = append(node.Children, &XMLNode{Kind: XMLTextKind, Text: value, Raw: escaped})
}

func insertXMLChildElement(doc *XMLDocument, parent *XMLNode, name, value, eol string) error {
	if name == "" || strings.ContainsAny(name, " \t\r\n<>=/'\"") {
		return fmt.Errorf("invalid XML element name %q", name)
	}
	escaped := escapeXMLText(value)
	elem := &XMLNode{
		Kind:     XMLElementKind,
		Name:     name,
		Raw:      "<" + name + ">",
		RawEnd:   "</" + name + ">",
		Children: []*XMLNode{{Kind: XMLTextKind, Text: value, Raw: escaped}},
	}
	if value == "" {
		elem.Children = nil
	}
	expandSelfClosingXML(parent)
	multiline := doc.Indent != "" || slices.ContainsFunc(parent.Children, func(c *XMLNode) bool {
		return c.Kind == XMLTextKind && strings.ContainsAny(c.Raw, "\r\n")
	})
	if !multiline {
		parent.Children = append(parent.Children, elem)
		return nil
	}
	indentUnit := doc.Indent
	if indentUnit == "" {
		indentUnit = "  "
	}
	parentIndent := xmlNodeIndent(doc.Root, parent)
	childIndent := parentIndent + indentUnit
	// Reuse existing child indentation when present.
	for i, c := range parent.Children {
		if c.Kind == XMLElementKind && i > 0 && parent.Children[i-1].Kind == XMLTextKind {
			if ind, ok := trailingLineIndent(parent.Children[i-1].Raw); ok {
				childIndent = ind
				break
			}
		}
	}
	if n := len(parent.Children); n > 0 && parent.Children[n-1].Kind == XMLTextKind &&
		strings.ContainsAny(parent.Children[n-1].Raw, "\r\n") &&
		strings.Trim(parent.Children[n-1].Raw, " \t\r\n") == "" {
		wsNode := &XMLNode{Kind: XMLTextKind, Text: eol + childIndent, Raw: eol + childIndent}
		parent.Children = slices.Insert(parent.Children, n-1, wsNode, elem)
		return nil
	}
	wsNode := &XMLNode{Kind: XMLTextKind, Text: eol + childIndent, Raw: eol + childIndent}
	closeWS := &XMLNode{Kind: XMLTextKind, Text: eol + parentIndent, Raw: eol + parentIndent}
	parent.Children = append(parent.Children, wsNode, elem, closeWS)
	return nil
}

func removeXMLChild(parent, child *XMLNode) {
	idx := slices.Index(parent.Children, child)
	if idx < 0 {
		return
	}
	// Trim the indentation line immediately before a standalone element.
	if idx > 0 && parent.Children[idx-1].Kind == XMLTextKind {
		prev := parent.Children[idx-1]
		if _, ok := trailingLineIndent(prev.Raw); ok {
			nextIsNewline := idx+1 < len(parent.Children) && parent.Children[idx+1].Kind == XMLTextKind &&
				(strings.HasPrefix(parent.Children[idx+1].Raw, "\n") || strings.HasPrefix(parent.Children[idx+1].Raw, "\r"))
			if nextIsNewline || idx+1 == len(parent.Children) {
				if strings.Trim(prev.Raw, " \t\r\n") == "" {
					parent.Children = slices.Delete(parent.Children, idx-1, idx+1)
					return
				}
				cut := strings.LastIndexAny(prev.Raw, "\r\n")
				if cut > 0 && prev.Raw[cut] == '\n' && prev.Raw[cut-1] == '\r' {
					cut--
				}
				prev.Raw = prev.Raw[:cut]
				prev.Text = prev.Raw
			}
		}
	}
	parent.Children = slices.Delete(parent.Children, idx, idx+1)
}

func trailingLineIndent(s string) (string, bool) {
	cut := strings.LastIndexAny(s, "\r\n")
	if cut < 0 {
		return "", false
	}
	ind := s[cut+1:]
	if strings.Trim(ind, " \t") != "" {
		return "", false
	}
	return ind, true
}

func xmlNodeIndent(from, target *XMLNode) string {
	if from == target {
		return ""
	}
	for i, c := range from.Children {
		if c == target {
			if i > 0 && from.Children[i-1].Kind == XMLTextKind {
				if ind, ok := trailingLineIndent(from.Children[i-1].Raw); ok {
					return ind
				}
			}
			return ""
		}
		if c.Kind == XMLElementKind {
			if ind := xmlNodeIndent(c, target); ind != "" || containsXMLNode(c, target) {
				return ind
			}
		}
	}
	return ""
}

func containsXMLNode(from, target *XMLNode) bool {
	for _, c := range from.Children {
		if c == target || (c.Kind == XMLElementKind && containsXMLNode(c, target)) {
			return true
		}
	}
	return false
}
