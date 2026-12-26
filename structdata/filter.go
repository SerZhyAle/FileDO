package structdata

import (
	"encoding/json"
	"fmt"
	"math"
	"slices"
	"strconv"
	"strings"
	"time"
)

const (
	// DefaultLimit is the row limit of NewQueryOptions.
	DefaultLimit = 100
	// damagedSample bounds the damaged line numbers a result names.
	damagedSample = 20
	// maxAvailableKeys bounds QueryResult.AvailableKeys.
	maxAvailableKeys = 100
	// scalarColumn names a row that is not an object.
	scalarColumn = "value"
)

// Condition is one "field op value" test. A quoted value is compared as a string.
type Condition struct {
	Field  string
	Op     string
	Value  string
	Quoted bool

	path Path
}

// conditionOps lists the two-character operators first, so they win at one position.
var conditionOps = []string{"!=", "<=", ">=", "^=", "=", "<", ">", "~"}

// ParseCondition parses "field op value". The first operator outside a quoted
// segment of the field ends the field.
func ParseCondition(expr string) (Condition, error) {
	var quote byte
	for i := 0; i < len(expr); i++ {
		switch ch := expr[i]; {
		case quote != 0:
			if ch == '\\' {
				i++
			} else if ch == quote {
				quote = 0
			}
			continue
		case ch == '"' || ch == '\'':
			quote = ch
			continue
		}
		for _, op := range conditionOps {
			if !strings.HasPrefix(expr[i:], op) {
				continue
			}
			c := Condition{Field: strings.TrimSpace(expr[:i]), Op: op, Value: strings.TrimSpace(expr[i+len(op):])}
			if c.Field == "" {
				return Condition{}, fmt.Errorf("condition %q has no field", expr)
			}
			path, err := ParsePath(c.Field)
			if err != nil {
				return Condition{}, fmt.Errorf("condition %q: %w", expr, err)
			}
			c.path = path
			if v := c.Value; len(v) >= 2 && (v[0] == '"' || v[0] == '\'') && v[len(v)-1] == v[0] {
				c.Value, c.Quoted = v[1:len(v)-1], true
			}
			return c, nil
		}
	}
	return Condition{}, fmt.Errorf("condition %q has no operator (supported: %s)", expr, strings.Join(conditionOps, " "))
}

// ParseConditions parses conditions that must all hold.
func ParseConditions(exprs []string) ([]Condition, error) {
	var out []Condition
	for _, e := range exprs {
		c, err := ParseCondition(e)
		if err != nil {
			return nil, err
		}
		out = append(out, c)
	}
	return out, nil
}

// lookup finds a field of a row: a member of that exact name first, then the path.
// It returns nil when the row has no such field.
func lookup(row *JSONNode, name string, path Path) *JSONNode {
	if row.Kind == JSONObjectKind {
		for i := len(row.Object.Members) - 1; i >= 0; i-- {
			if row.Object.Members[i].Key == name {
				return row.Object.Members[i].Value
			}
		}
	} else if name == scalarColumn && row.Kind != JSONArrayKind {
		return row
	}
	node := row
	for _, seg := range path.Segments {
		if node = childAt(node, seg); node == nil {
			return nil
		}
	}
	if len(path.Segments) == 0 {
		return nil
	}
	return node
}

// childAt returns the item or member that one path segment selects, or nil.
func childAt(node *JSONNode, seg Segment) *JSONNode {
	var found *JSONNode
	switch {
	case seg.Kind == SegmentIndex && node.Kind == JSONArrayKind:
		if seg.Index < len(node.Array.Items) {
			found = node.Array.Items[seg.Index]
		}
	case seg.Kind != SegmentIndex && node.Kind == JSONObjectKind:
		for _, m := range node.Object.Members {
			if m.Key == seg.Key() {
				found = m.Value
			}
		}
	}
	return found
}

// Type classes of a value, in sort order.
const (
	classNumber = iota
	classDate
	classBool
	classString
)

type typed struct {
	class int
	num   float64
	i     int64
	isInt bool
	t     time.Time
	s     string
}

// typedValue gives text the most specific type it reads as, so that the string
// values of XML and INI compare like their JSON counterparts.
func typedValue(s string) typed {
	v := typed{class: classString, s: s}
	if s == "" {
		return v
	}
	if c := s[0]; c >= '0' && c <= '9' || c == '-' || c == '+' || c == '.' {
		if i, err := strconv.ParseInt(s, 10, 64); err == nil {
			v.class, v.num, v.i, v.isInt = classNumber, float64(i), i, true
			return v
		}
		if f, err := strconv.ParseFloat(s, 64); err == nil && !math.IsNaN(f) {
			v.class, v.num = classNumber, f
			return v
		}
		for _, layout := range []string{time.RFC3339Nano, time.DateOnly} {
			if t, err := time.Parse(layout, s); err == nil {
				v.class, v.t = classDate, t
				return v
			}
		}
		return v
	}
	if strings.EqualFold(s, "true") {
		v.class, v.i = classBool, 1
	} else if strings.EqualFold(s, "false") {
		v.class = classBool
	}
	return v
}

// compareTyped orders two values: by class first, then within the class.
func compareTyped(a, b typed) int {
	if a.class != b.class {
		return a.class - b.class
	}
	switch a.class {
	case classNumber:
		if a.isInt && b.isInt {
			return compareOrdered(a.i, b.i)
		}
		return compareOrdered(a.num, b.num)
	case classDate:
		return a.t.Compare(b.t)
	case classBool:
		return compareOrdered(a.i, b.i)
	}
	return strings.Compare(a.s, b.s)
}

func compareOrdered[T int64 | float64](a, b T) int {
	switch {
	case a < b:
		return -1
	case a > b:
		return 1
	}
	return 0
}

// Match reports whether row satisfies the condition. A missing field satisfies
// none, "!=" included. Two values of different types compare as strings.
func (c Condition) Match(row *JSONNode) bool {
	node := lookup(row, c.Field, c.path)
	if node == nil {
		return false
	}
	text := node.Text()
	switch c.Op {
	case "~":
		return strings.Contains(text, c.Value)
	case "^=":
		return strings.HasPrefix(text, c.Value)
	}
	order := strings.Compare(text, c.Value)
	if !c.Quoted {
		if a, b := typedValue(text), typedValue(c.Value); a.class == b.class {
			order = compareTyped(a, b)
		}
	}
	switch c.Op {
	case "=":
		return order == 0
	case "!=":
		return order != 0
	case "<":
		return order < 0
	case "<=":
		return order <= 0
	case ">":
		return order > 0
	case ">=":
		return order >= 0
	}
	return false
}

func matchAll(row *JSONNode, where []Condition) bool {
	for _, c := range where {
		if !c.Match(row) {
			return false
		}
	}
	return true
}

// quoteJSON writes s as a JSON string literal.
func quoteJSON(s string) string {
	raw, _ := json.Marshal(s) // a string cannot fail
	return string(raw)
}

func stringNode(s string) *JSONNode {
	return &JSONNode{Kind: JSONStringKind, Raw: quoteJSON(s)}
}

func objectNode(members []JSONMember) *JSONNode {
	var b strings.Builder
	b.WriteByte('{')
	for i, m := range members {
		if i > 0 {
			b.WriteByte(',')
		}
		b.WriteString(m.RawKey)
		b.WriteByte(':')
		b.WriteString(m.Value.Raw)
	}
	b.WriteByte('}')
	return &JSONNode{Kind: JSONObjectKind, Object: &JSONObject{Members: members}, Raw: b.String()}
}

func member(key string, value *JSONNode) JSONMember {
	return JSONMember{Key: key, RawKey: quoteJSON(key), Value: value}
}

// ProjectColumns returns a row holding only cols, in that order. A column the row
// does not have is left out; no columns means the row as it is.
func ProjectColumns(row *JSONNode, cols []string) *JSONNode {
	if len(cols) == 0 {
		return row
	}
	var members []JSONMember
	for _, col := range cols {
		path, _ := ParsePath(col) // an unparsable name can still be an exact member
		if v := lookup(row, col, path); v != nil {
			members = append(members, member(col, v))
		}
	}
	return objectNode(members)
}

// SortRows sorts rows by field, keeping the order of equal ones. Rows without the
// field come last in both directions.
func SortRows(rows []*JSONNode, field string, desc bool) {
	path, _ := ParsePath(field)
	type keyed struct {
		row *JSONNode
		key typed
		has bool
	}
	list := make([]keyed, len(rows))
	for i, r := range rows {
		list[i] = keyed{row: r}
		if v := lookup(r, field, path); v != nil {
			list[i].key, list[i].has = typedValue(v.Text()), true
		}
	}
	slices.SortStableFunc(list, func(a, b keyed) int {
		switch {
		case !a.has || !b.has:
			if a.has == b.has {
				return 0
			}
			if a.has {
				return -1
			}
			return 1
		case desc:
			return compareTyped(b.key, a.key)
		}
		return compareTyped(a.key, b.key)
	})
	for i := range list {
		rows[i] = list[i].row
	}
}

// QueryOptions selects and shapes rows. The zero value returns every row;
// NewQueryOptions applies the default limit.
type QueryOptions struct {
	Path      string // document formats only: where the rows are
	Where     []Condition
	Columns   []string
	SortField string
	SortDesc  bool
	Limit     int // 0 means all
	Tail      int // the last N matches; when set it is the bound and Limit is not applied
	CountOnly bool
	// MaxLineBytes caps one JSONL line; 0 means DefaultMaxLineBytes.
	MaxLineBytes int
}

// NewQueryOptions returns options with the default limit.
func NewQueryOptions() QueryOptions { return QueryOptions{Limit: DefaultLimit} }

// QueryResult is what a query found.
type QueryResult struct {
	Rows          []*JSONNode
	TotalMatched  int
	Returned      int
	Truncated     bool
	DamagedCount  int
	DamagedLines  []int // the first damaged 1-based line numbers
	AvailableKeys []string
	// MissingFields names every requested field that no row had, with the names that
	// do exist at that level. It stays empty when there was no row to look at.
	MissingFields []*MissingKeyError
}

// collector gathers matching rows while keeping as few of them as the options allow.
type collector struct {
	opts  QueryOptions
	res   QueryResult
	rows  []*JSONNode
	next  int // oldest slot of a full tail ring
	known map[string]bool
	asked []askedField
}

// askedField is a requested field that no row has had so far.
type askedField struct {
	name  string
	path  Path
	miss  *MissingKeyError // where the longest match so far ended
	depth int              // how many segments that match had
}

// noteFields drops the requested fields this row has, and for the others keeps
// the names that exist where the path ended.
func (c *collector) noteFields(row *JSONNode) {
	c.asked = slices.DeleteFunc(c.asked, func(a askedField) bool {
		return lookup(row, a.name, a.path) != nil
	})
	for i := range c.asked {
		a := &c.asked[i]
		if a.miss != nil && a.depth >= len(a.path.Segments)-1 {
			continue // no row can match further without having the field
		}
		node, depth, segment := row, 0, a.name
		for _, seg := range a.path.Segments {
			segment = seg.String()
			next := childAt(node, seg)
			if next == nil {
				break
			}
			node = next
			depth++
		}
		if a.miss == nil || depth > a.depth {
			a.miss = &MissingKeyError{Path: a.name, Segment: segment, Available: jsonChildren(node)}
			a.depth = depth
		}
	}
}

func newCollector(opts QueryOptions) (*collector, error) {
	if opts.Limit < 0 || opts.Tail < 0 {
		return nil, fmt.Errorf("limit and tail must not be negative")
	}
	// Parse conditions built by hand.
	opts.Where = slices.Clone(opts.Where)
	for i, c := range opts.Where {
		if len(c.path.Segments) == 0 {
			opts.Where[i].path, _ = ParsePath(c.Field)
		}
	}
	c := &collector{opts: opts, known: map[string]bool{}}
	names := slices.Clone(opts.Columns)
	for _, w := range opts.Where {
		names = append(names, w.Field)
	}
	if opts.SortField != "" {
		names = append(names, opts.SortField)
	}
	for i, name := range names {
		if !slices.Contains(names[:i], name) {
			path, _ := ParsePath(name) // an unparsable name can still be an exact member
			c.asked = append(c.asked, askedField{name: name, path: path})
		}
	}
	return c, nil
}

func (c *collector) add(row *JSONNode) {
	if row.Kind == JSONObjectKind {
		for _, m := range row.Object.Members {
			if len(c.res.AvailableKeys) < maxAvailableKeys && !c.known[m.Key] {
				c.known[m.Key] = true
				c.res.AvailableKeys = append(c.res.AvailableKeys, m.Key)
			}
		}
	}
	if len(c.asked) > 0 {
		c.noteFields(row)
	}
	if !matchAll(row, c.opts.Where) {
		return
	}
	c.res.TotalMatched++
	o := c.opts
	switch {
	case o.CountOnly:
	case o.Tail > 0:
		if len(c.rows) < o.Tail {
			c.rows = append(c.rows, row)
		} else {
			c.rows[c.next] = row
			c.next = (c.next + 1) % o.Tail
		}
	case o.Limit == 0:
		c.rows = append(c.rows, row)
	case o.SortField == "":
		if len(c.rows) < o.Limit {
			c.rows = append(c.rows, row)
		}
	default:
		// Top N in bounded memory: trim when the buffer doubles.
		c.rows = append(c.rows, row)
		if len(c.rows)/2 >= o.Limit {
			SortRows(c.rows, o.SortField, o.SortDesc)
			clear(c.rows[o.Limit:])
			c.rows = c.rows[:o.Limit]
		}
	}
}

func (c *collector) damaged(line int) {
	c.res.DamagedCount++
	if len(c.res.DamagedLines) < damagedSample {
		c.res.DamagedLines = append(c.res.DamagedLines, line)
	}
}

func (c *collector) result() *QueryResult {
	o, rows := c.opts, c.rows
	if o.Tail > 0 && c.next > 0 {
		rows = append(slices.Clone(rows[c.next:]), rows[:c.next]...)
	}
	if o.SortField != "" {
		SortRows(rows, o.SortField, o.SortDesc)
	}
	if o.Tail == 0 && o.Limit > 0 && len(rows) > o.Limit {
		rows = rows[:o.Limit]
	}
	for i, r := range rows {
		rows[i] = ProjectColumns(r, o.Columns)
	}
	res := c.res
	res.Rows, res.Returned = rows, len(rows)
	res.Truncated = !o.CountOnly && res.Returned < res.TotalMatched
	for _, a := range c.asked {
		if a.miss == nil {
			continue
		}
		if a.depth == 0 && len(res.AvailableKeys) > 0 {
			a.miss.Available = res.AvailableKeys // the names of all rows, not of the first
		}
		res.MissingFields = append(res.MissingFields, a.miss)
	}
	return &res
}
