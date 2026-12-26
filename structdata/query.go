package structdata

import (
	"context"
	"fmt"
	"slices"
)

// QueryDocument queries a *JSONDocument, *XMLDocument, *INIDoc or *CSVDocument.
//
// JSON rows are the items of the root array, or of the array at opts.Path; any
// other value is one row. XML rows are all elements named by the last segment of
// opts.Path, or the children of the root. INI rows are the pairs, as section,
// key and value, of the whole file or of what opts.Path selects. CSV rows are
// the data records, with string values; opts.Path must be empty.
func QueryDocument(ctx context.Context, doc any, opts QueryOptions) (*QueryResult, error) {
	c, err := newCollector(opts)
	if err != nil {
		return nil, err
	}
	var count int
	var row func(int) *JSONNode
	switch d := doc.(type) {
	case *JSONDocument:
		node := d.Root
		if opts.Path != "" {
			if node, err = GetJSON(d, opts.Path); err != nil {
				return nil, err
			}
		}
		items := []*JSONNode{node}
		if node.Kind == JSONArrayKind {
			items = node.Array.Items
		}
		count, row = len(items), func(i int) *JSONNode { return items[i] }
	case *XMLDocument:
		elements, err := xmlRows(d, opts.Path)
		if err != nil {
			return nil, err
		}
		count, row = len(elements), func(i int) *JSONNode {
			n := xmlNodeValue(elements[i])
			if n.Kind != JSONObjectKind {
				n = objectNode([]JSONMember{member("#text", n)})
			}
			return n
		}
	case *INIDoc:
		pairs, err := iniRows(d, opts.Path)
		if err != nil {
			return nil, err
		}
		count, row = len(pairs), func(i int) *JSONNode {
			l := pairs[i]
			return objectNode([]JSONMember{
				member("section", stringNode(l.Section)),
				member("key", stringNode(l.Key)),
				member("value", stringNode(l.Value)),
			})
		}
	case *CSVDocument:
		if opts.Path != "" {
			return nil, fmt.Errorf("path %q: CSV rows are the records of the file, no path applies", opts.Path)
		}
		count, row = len(d.Records), d.row
	default:
		return nil, fmt.Errorf("cannot query a %T", doc)
	}
	for i := range count {
		if err := ctx.Err(); err != nil {
			return nil, err
		}
		c.add(row(i))
	}
	if err := ctx.Err(); err != nil {
		return nil, err
	}
	return c.result(), nil
}

func xmlRows(d *XMLDocument, path string) ([]*XMLNode, error) {
	if path == "" {
		return d.Root.elements(""), nil
	}
	found, err := GetXML(d, path)
	if err != nil {
		return nil, err
	}
	if found.Kind == SegmentAttr || found.Kind == SegmentText {
		return nil, fmt.Errorf("path %q selects a value, not elements", path)
	}
	p, err := ParsePath(path)
	if err != nil {
		return nil, err
	}
	if len(p.Segments) == 0 || p.Segments[len(p.Segments)-1].Kind == SegmentIndex {
		return []*XMLNode{found.Node}, nil
	}
	parent := xmlParent(d.Root, found.Node)
	if parent == nil {
		return []*XMLNode{found.Node}, nil
	}
	return parent.elements(p.Segments[len(p.Segments)-1].Name), nil
}

func xmlParent(from, child *XMLNode) *XMLNode {
	if slices.Contains(from.Children, child) {
		return from
	}
	for _, c := range from.Children {
		if p := xmlParent(c, child); p != nil {
			return p
		}
	}
	return nil
}

// xmlNodeValue turns an element into a JSON value: attributes as @name, child
// elements by name (repeated ones as an array), text as #text. An element with
// neither attributes nor children is its text.
func xmlNodeValue(n *XMLNode) *JSONNode {
	children := n.elements("")
	if len(n.Attrs) == 0 && len(children) == 0 {
		return stringNode(n.InnerText())
	}
	var members []JSONMember
	for _, a := range n.Attrs {
		members = append(members, member("@"+a.Name, stringNode(a.Value)))
	}
	var names []string
	byName := map[string][]*JSONNode{}
	for _, c := range children {
		if _, ok := byName[c.Name]; !ok {
			names = append(names, c.Name)
		}
		byName[c.Name] = append(byName[c.Name], xmlNodeValue(c))
	}
	for _, name := range names {
		values := byName[name]
		value := values[0]
		if len(values) > 1 {
			raw := []byte{'['}
			for i, v := range values {
				if i > 0 {
					raw = append(raw, ',')
				}
				raw = append(raw, v.Raw...)
			}
			value = &JSONNode{Kind: JSONArrayKind, Array: &JSONArray{Items: values}, Raw: string(append(raw, ']'))}
		}
		members = append(members, member(name, value))
	}
	if text := n.InnerText(); text != "" {
		members = append(members, member("#text", stringNode(text)))
	}
	return objectNode(members)
}

func iniRows(d *INIDoc, path string) ([]INILine, error) {
	found, err := GetINI(d, path)
	if err != nil {
		return nil, err
	}
	if found.Line != nil {
		return []INILine{*found.Line}, nil
	}
	return found.Pairs, nil
}
