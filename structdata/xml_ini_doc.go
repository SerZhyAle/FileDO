package structdata

import (
	"encoding/xml"
	"errors"
	"io"
	"slices"
	"strings"
)

// XMLKind is the type of an XMLNode.
type XMLKind int

const (
	XMLElementKind XMLKind = iota
	XMLTextKind
	XMLCommentKind
	XMLProcInstKind // includes the XML declaration
	XMLDirectiveKind
)

// XMLAttr is one attribute, in source order.
type XMLAttr struct{ Name, Value string }

// XMLNode is one token or element. Names keep their prefixes as written.
type XMLNode struct {
	Kind     XMLKind
	Name     string // element name or processing instruction target
	Attrs    []XMLAttr
	Children []*XMLNode
	Text     string // decoded text, comment or instruction body
	Raw      string // source of a leaf, or the start tag of an element
	RawEnd   string // end tag; empty for a self-closing element
	Line     int
}

// XMLDocument is a parsed XML text. Nodes holds everything at the top level.
type XMLDocument struct {
	Nodes  []*XMLNode
	Root   *XMLNode
	Indent string
}

// String rebuilds the source text.
func (d *XMLDocument) String() string {
	var b strings.Builder
	var write func(*XMLNode)
	write = func(n *XMLNode) {
		b.WriteString(n.Raw)
		for _, c := range n.Children {
			write(c)
		}
		b.WriteString(n.RawEnd)
	}
	for _, n := range d.Nodes {
		write(n)
	}
	return b.String()
}

func qualified(n xml.Name) string {
	if n.Space != "" {
		return n.Space + ":" + n.Local
	}
	return n.Local
}

// ParseXML parses one well formed XML document from already decoded text.
func ParseXML(text string) (*XMLDocument, error) {
	dec := xml.NewDecoder(strings.NewReader(text))
	// The text is UTF-8 whatever the declaration says.
	dec.CharsetReader = func(_ string, r io.Reader) (io.Reader, error) { return r, nil }
	doc := &XMLDocument{Indent: detectIndent(text)}
	var stack []*XMLNode
	start := 0
	fail := func(msg string) (*XMLDocument, error) { return nil, syntaxErrorAt(FormatXML, text, start, msg) }
	add := func(n *XMLNode) {
		if len(stack) == 0 {
			doc.Nodes = append(doc.Nodes, n)
			return
		}
		top := stack[len(stack)-1]
		top.Children = append(top.Children, n)
	}
	line := 1
	for {
		start = int(dec.InputOffset())
		tok, err := dec.RawToken()
		if err == io.EOF {
			break
		}
		if err != nil {
			msg := err.Error()
			var syn *xml.SyntaxError
			if errors.As(err, &syn) {
				msg = syn.Msg
			}
			start = int(dec.InputOffset())
			return fail(msg)
		}
		raw := text[start:dec.InputOffset()]
		n := &XMLNode{Raw: raw, Line: line}
		line += strings.Count(raw, "\n")
		switch t := tok.(type) {
		case xml.StartElement:
			n.Kind, n.Name = XMLElementKind, qualified(t.Name)
			seen := map[string]bool{}
			for _, a := range t.Attr {
				name := qualified(a.Name)
				if seen[name] {
					return fail("duplicate attribute " + name)
				}
				seen[name] = true
				n.Attrs = append(n.Attrs, XMLAttr{Name: name, Value: a.Value})
			}
			if len(stack) == 0 {
				if doc.Root != nil {
					return fail("more than one root element")
				}
				doc.Root = n
			}
			add(n)
			stack = append(stack, n)
		case xml.EndElement:
			name := qualified(t.Name)
			if len(stack) == 0 || stack[len(stack)-1].Name != name {
				return fail("unexpected end tag </" + name + ">")
			}
			stack[len(stack)-1].RawEnd = raw
			stack = stack[:len(stack)-1]
		case xml.CharData:
			n.Kind, n.Text = XMLTextKind, string(t)
			if len(stack) == 0 && strings.TrimSpace(n.Text) != "" {
				return fail("text outside the root element")
			}
			add(n)
		case xml.Comment:
			n.Kind, n.Text = XMLCommentKind, string(t)
			add(n)
		case xml.ProcInst:
			n.Kind, n.Name, n.Text = XMLProcInstKind, t.Target, string(t.Inst)
			add(n)
		case xml.Directive:
			n.Kind, n.Text = XMLDirectiveKind, string(t)
			add(n)
		}
	}
	start = len(text)
	if len(stack) > 0 {
		return fail("element <" + stack[len(stack)-1].Name + "> is not closed")
	}
	if doc.Root == nil {
		return fail("no root element")
	}
	return doc, nil
}

// ValidateXML reports whether text is one well formed XML document.
func ValidateXML(text string) error {
	_, err := ParseXML(text)
	return err
}

// InnerText joins the direct text of an element, without surrounding white space.
func (n *XMLNode) InnerText() string {
	var b strings.Builder
	for _, c := range n.Children {
		if c.Kind == XMLTextKind {
			b.WriteString(c.Text)
		}
	}
	return strings.TrimSpace(b.String())
}

// elements returns the child elements named name; the local name is tried when
// no qualified name matches. An empty name means all of them.
func (n *XMLNode) elements(name string) []*XMLNode {
	var exact, local []*XMLNode
	for _, c := range n.Children {
		if c.Kind != XMLElementKind {
			continue
		}
		if name == "" || c.Name == name {
			exact = append(exact, c)
		} else if c.Name[strings.IndexByte(c.Name, ':')+1:] == name {
			local = append(local, c)
		}
	}
	if len(exact) > 0 {
		return exact
	}
	return local
}

// XMLValue is what GetXML found: an element, or an attribute or text of one.
type XMLValue struct {
	Kind  SegmentKind // SegmentKey or SegmentIndex: element; SegmentAttr; SegmentText
	Node  *XMLNode
	Value string
}

// GetXML returns what path selects. The first name is the root element when it
// matches, otherwise a child of the root. A name without an index takes the
// first element of that name.
func GetXML(doc *XMLDocument, path string) (XMLValue, error) {
	p, err := ParsePath(path)
	if err != nil {
		return XMLValue{}, err
	}
	node := doc.Root
	var set []*XMLNode // same-named siblings an index may choose from
	kind := SegmentKey
	for i, seg := range p.Segments {
		missing := func() (XMLValue, error) {
			return XMLValue{}, &MissingKeyError{Path: path, Segment: seg.String(), Available: xmlAvailable(node)}
		}
		last := i == len(p.Segments)-1
		switch seg.Kind {
		case SegmentKey:
			if i == 0 && (seg.Name == node.Name || seg.Name == node.Name[strings.IndexByte(node.Name, ':')+1:]) {
				set = []*XMLNode{node}
				continue
			}
			found := node.elements(seg.Name)
			if len(found) == 0 {
				return missing()
			}
			set, node = found, found[0]
		case SegmentIndex:
			from := set
			if from == nil {
				from = node.elements("")
			}
			if seg.Index >= len(from) {
				return missing()
			}
			node, set = from[seg.Index], nil
		case SegmentAttr:
			at := slices.IndexFunc(node.Attrs, func(a XMLAttr) bool { return a.Name == seg.Name })
			if at < 0 || !last {
				return missing()
			}
			return XMLValue{Kind: SegmentAttr, Node: node, Value: node.Attrs[at].Value}, nil
		case SegmentText:
			if !last {
				return missing()
			}
			kind = SegmentText
		}
	}
	return XMLValue{Kind: kind, Node: node, Value: node.InnerText()}, nil
}

func xmlAvailable(n *XMLNode) []string {
	var out []string
	for _, c := range n.elements("") {
		if !slices.Contains(out, c.Name) {
			out = append(out, c.Name)
		}
	}
	for _, a := range n.Attrs {
		out = append(out, "@"+a.Name)
	}
	if n.InnerText() != "" {
		out = append(out, "#text")
	}
	return out
}

// INIKind is the type of an INI line.
type INIKind int

const (
	INIBlankKind INIKind = iota
	INICommentKind
	INISectionKind
	INIPairKind
)

// INILine is one source line. Raw plus EOL is the line exactly as written.
type INILine struct {
	Kind    INIKind
	Raw     string
	EOL     string
	Section string // the section the line belongs to; empty before the first header
	Key     string
	Value   string
	Delim   string // "=" or ":" with the white space around it; empty for a bare key
}

// INIDoc is a parsed INI text.
type INIDoc struct{ Lines []INILine }

// String rebuilds the source text.
func (d *INIDoc) String() string {
	var b strings.Builder
	for _, l := range d.Lines {
		b.WriteString(l.Raw)
		b.WriteString(l.EOL)
	}
	return b.String()
}

// ParseINI parses text line by line. A line without a delimiter is a bare key,
// as INF file lists and several .conf dialects use it.
func ParseINI(text string) (*INIDoc, error) {
	doc := &INIDoc{}
	section := ""
	for rest, number := text, 1; rest != ""; number++ {
		line := INILine{Raw: rest, Section: section}
		if end := strings.IndexAny(rest, "\r\n"); end >= 0 {
			n := 1
			if strings.HasPrefix(rest[end:], "\r\n") {
				n = 2
			}
			line.Raw, line.EOL, rest = rest[:end], rest[end:end+n], rest[end+n:]
		} else {
			rest = ""
		}
		fail := func(msg string) (*INIDoc, error) {
			return nil, &SyntaxError{Format: FormatINI, Line: number, Column: 1, Msg: msg}
		}
		trimmed := strings.TrimSpace(line.Raw)
		switch {
		case strings.IndexByte(line.Raw, 0) >= 0:
			return fail("NUL character")
		case trimmed == "":
			line.Kind = INIBlankKind
		case trimmed[0] == ';' || trimmed[0] == '#':
			line.Kind = INICommentKind
		case trimmed[0] == '[':
			end := strings.LastIndexByte(trimmed, ']')
			if end < 0 {
				return fail("section header has no closing ]")
			}
			if tail := strings.TrimSpace(trimmed[end+1:]); tail != "" && tail[0] != ';' && tail[0] != '#' {
				return fail("text after the section header")
			}
			if section = strings.TrimSpace(trimmed[1:end]); section == "" {
				return fail("empty section name")
			}
			line.Kind, line.Section = INISectionKind, section
		default:
			line.Kind, line.Key = INIPairKind, trimmed
			if at := strings.IndexAny(trimmed, "=:"); at >= 0 {
				line.Key = strings.TrimRight(trimmed[:at], " \t")
				line.Value = strings.TrimLeft(trimmed[at+1:], " \t")
				line.Delim = trimmed[len(line.Key) : len(trimmed)-len(line.Value)]
				if line.Key == "" {
					return fail("empty key")
				}
			}
		}
		doc.Lines = append(doc.Lines, line)
	}
	return doc, nil
}

// ValidateINI reports whether text is well formed INI.
func ValidateINI(text string) error {
	_, err := ParseINI(text)
	return err
}

// INIValue is what GetINI found: one pair, or a whole section or document.
type INIValue struct {
	Line  *INILine  // the pair; nil for a section or the root
	Pairs []INILine // the pairs of a section, or all of them for the root
}

func (d *INIDoc) sections() []string {
	var out []string
	for _, l := range d.Lines {
		if l.Kind == INISectionKind && !slices.Contains(out, l.Section) {
			out = append(out, l.Section)
		}
	}
	return out
}

// pairs returns the pairs of a section; names compare without case, as Windows does.
func (d *INIDoc) pairs(section string) []INILine {
	var out []INILine
	for _, l := range d.Lines {
		if l.Kind == INIPairKind && strings.EqualFold(l.Section, section) {
			out = append(out, l)
		}
	}
	return out
}

func iniKeys(pairs []INILine) []string {
	var out []string
	for _, l := range pairs {
		if !slices.Contains(out, l.Key) {
			out = append(out, l.Key)
		}
	}
	return out
}

// GetINI resolves "key" (before the first section), "section" or "section.key".
// Of duplicate keys the first one wins, as in Windows; key[n] picks another.
func GetINI(doc *INIDoc, path string) (INIValue, error) {
	p, err := ParsePath(path)
	if err != nil {
		return INIValue{}, err
	}
	segs := p.Segments
	if len(segs) == 0 {
		var all []INILine
		for _, l := range doc.Lines {
			if l.Kind == INIPairKind {
				all = append(all, l)
			}
		}
		return INIValue{Pairs: all}, nil
	}
	index := 0
	indexed := segs[len(segs)-1].Kind == SegmentIndex
	if indexed {
		index, segs = segs[len(segs)-1].Index, segs[:len(segs)-1]
	}
	missing := func(seg string, available []string) (INIValue, error) {
		return INIValue{}, &MissingKeyError{Path: path, Segment: seg, Available: available}
	}
	find := func(pairs []INILine, key string) *INILine {
		n := 0
		for i := range pairs {
			if strings.EqualFold(pairs[i].Key, key) {
				if n == index {
					return &pairs[i]
				}
				n++
			}
		}
		return nil
	}
	root := append(iniKeys(doc.pairs("")), doc.sections()...)
	if len(segs) == 0 || segs[0].Kind == SegmentIndex {
		return missing(p.Segments[0].String(), root)
	}
	first := segs[0].Key()
	isSection := slices.ContainsFunc(doc.sections(), func(s string) bool { return strings.EqualFold(s, first) })
	switch len(segs) {
	case 1:
		if line := find(doc.pairs(""), first); line != nil {
			return INIValue{Line: line}, nil
		}
		if isSection && !indexed {
			return INIValue{Pairs: doc.pairs(first)}, nil
		}
		return missing(first, root)
	case 2:
		if !isSection {
			return missing(first, root)
		}
		pairs := doc.pairs(first)
		if line := find(pairs, segs[1].Key()); line != nil && segs[1].Kind != SegmentIndex {
			return INIValue{Line: line}, nil
		}
		return missing(segs[1].String(), iniKeys(pairs))
	}
	return missing(segs[2].String(), nil)
}
