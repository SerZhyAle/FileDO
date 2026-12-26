package structdata

import (
	"fmt"
	"slices"
	"strconv"
	"strings"
	"unicode/utf8"
)

// FormatCSV names CSV text.
const FormatCSV Format = "csv"

// csvSampleRecords is how many records the delimiter is detected from.
const csvSampleRecords = 20

// csvDelimiters are the detection candidates; a tie goes to the earlier one.
var csvDelimiters = []rune{',', ';', '\t', '|'}

// CSVOptions controls ParseCSV.
type CSVOptions struct {
	Delimiter rune // 0 means detect
	NoHeader  bool // the first record is data
}

// CSVField is one field of a record.
type CSVField struct {
	Start  int // byte offsets of the field as written, quotes included
	End    int
	Value  string // decoded value
	Quoted bool
}

// CSVRecord is one record.
type CSVRecord struct {
	Start  int // byte offsets of the record, line ending included
	End    int
	Line   int // 1-based line the record starts on
	Fields []CSVField
}

// CSVDocument is a parsed CSV text. Blank lines are not records.
type CSVDocument struct {
	Delimiter rune
	Header    *CSVRecord // nil with NoHeader or without any record
	Records   []CSVRecord
	Keys      []string // unique name of each column of the first record
}

// CSVMatch is what GetCSV found: a record, or one field of it.
type CSVMatch struct {
	Record *CSVRecord
	Field  *CSVField // nil when the path selects the whole record
	Row    *JSONNode // the record as an object, set when Field is nil
}

type csvScanner struct {
	text  string
	delim string
	pos   int
	line  int
}

func newCSVScanner(text string, delim rune) *csvScanner {
	s := &csvScanner{text: text, delim: string(delim), line: 1}
	if strings.HasPrefix(text, "\uFEFF") {
		s.pos = len("\uFEFF")
	}
	return s
}

// eol returns the length of the line ending at pos, or 0.
func (s *csvScanner) eol(pos int) int {
	switch {
	case strings.HasPrefix(s.text[pos:], "\r\n"):
		return 2
	case pos < len(s.text) && (s.text[pos] == '\n' || s.text[pos] == '\r'):
		return 1
	}
	return 0
}

func (s *csvScanner) atFieldEnd() bool {
	return s.pos >= len(s.text) || s.eol(s.pos) > 0 || strings.HasPrefix(s.text[s.pos:], s.delim)
}

// next returns the next record, or false at the end of the text. On an error the
// record holds the fields read before it.
func (s *csvScanner) next() (CSVRecord, bool, error) {
	for n := s.eol(s.pos); n > 0; n = s.eol(s.pos) {
		s.pos += n
		s.line++
	}
	if s.pos >= len(s.text) {
		return CSVRecord{}, false, nil
	}
	r := CSVRecord{Start: s.pos, Line: s.line}
	for {
		f, err := s.field()
		if err != nil {
			return r, false, err
		}
		r.Fields = append(r.Fields, f)
		if !strings.HasPrefix(s.text[s.pos:], s.delim) {
			break
		}
		s.pos += len(s.delim)
	}
	if n := s.eol(s.pos); n > 0 {
		s.pos += n
		s.line++
	}
	r.End = s.pos
	return r, true, nil
}

func (s *csvScanner) field() (CSVField, error) {
	f := CSVField{Start: s.pos}
	if s.pos >= len(s.text) || s.text[s.pos] != '"' {
		for !s.atFieldEnd() {
			s.pos++
		}
		f.End, f.Value = s.pos, s.text[f.Start:s.pos]
		return f, nil
	}
	f.Quoted = true
	var b strings.Builder
	for s.pos++; ; {
		i := strings.IndexByte(s.text[s.pos:], '"')
		if i < 0 {
			return f, syntaxErrorAt(FormatCSV, s.text, f.Start, "unterminated quoted field")
		}
		part := s.text[s.pos : s.pos+i]
		b.WriteString(part)
		s.line += strings.Count(part, "\n") + strings.Count(part, "\r") - strings.Count(part, "\r\n")
		s.pos += i + 1
		if s.pos >= len(s.text) || s.text[s.pos] != '"' {
			break
		}
		b.WriteByte('"')
		s.pos++
	}
	if !s.atFieldEnd() {
		return f, syntaxErrorAt(FormatCSV, s.text, s.pos, "text after the closing quote")
	}
	f.End, f.Value = s.pos, b.String()
	return f, nil
}

// detectCSVDelimiter picks the candidate that gives the same field count above 1
// on most of the first records; a comma when none does.
func detectCSVDelimiter(text string) rune {
	best, bestHits := csvDelimiters[0], 0
	for _, delim := range csvDelimiters {
		s := newCSVScanner(text, delim)
		hits := map[int]int{}
		top := 0
		for range csvSampleRecords {
			r, ok, err := s.next()
			n := len(r.Fields)
			if err != nil {
				n++ // the field that failed
			}
			if n > 1 {
				hits[n]++
				top = max(top, hits[n])
			}
			if !ok {
				break
			}
		}
		if top > bestHits {
			best, bestHits = delim, top
		}
	}
	return best
}

// ParseCSV parses text, keeping the position of every record and field. A quote
// inside an unquoted field is literal. Records may differ in length.
func ParseCSV(text string, opts CSVOptions) (*CSVDocument, error) {
	delim := opts.Delimiter
	switch {
	case delim == 0:
		delim = detectCSVDelimiter(text)
	case delim == '"' || delim == '\r' || delim == '\n' || delim == '\uFEFF' || delim == utf8.RuneError || !utf8.ValidRune(delim):
		return nil, fmt.Errorf("bad CSV delimiter %q", delim)
	}
	d := &CSVDocument{Delimiter: delim}
	s := newCSVScanner(text, delim)
	for {
		r, ok, err := s.next()
		if err != nil {
			return nil, err
		}
		if !ok {
			break
		}
		d.Records = append(d.Records, r)
	}
	if len(d.Records) == 0 {
		return d, nil
	}
	first := d.Records[0]
	if !opts.NoHeader {
		d.Header, d.Records = &first, d.Records[1:]
	}
	used := map[string]bool{}
	for i, f := range first.Fields {
		name := strconv.Itoa(i)
		if d.Header != nil && f.Value != "" {
			name = f.Value
		}
		d.Keys = append(d.Keys, uniqueCSVKey(used, name))
	}
	return d, nil
}

// uniqueCSVKey returns name, or name#2, name#3 .. if it is taken, and takes it.
func uniqueCSVKey(used map[string]bool, name string) string {
	key := name
	for n := 2; used[key]; n++ {
		key = name + "#" + strconv.Itoa(n)
	}
	used[key] = true
	return key
}

// recordKeys names the fields of one record; fields past the header are named by index.
func (d *CSVDocument) recordKeys(r *CSVRecord) []string {
	if len(r.Fields) <= len(d.Keys) {
		return d.Keys[:len(r.Fields)]
	}
	keys := slices.Clone(d.Keys)
	used := map[string]bool{}
	for _, k := range keys {
		used[k] = true
	}
	for i := len(keys); i < len(r.Fields); i++ {
		keys = append(keys, uniqueCSVKey(used, strconv.Itoa(i)))
	}
	return keys
}

func (d *CSVDocument) row(i int) *JSONNode {
	r := &d.Records[i]
	members := make([]JSONMember, len(r.Fields))
	for j, key := range d.recordKeys(r) {
		members[j] = member(key, stringNode(r.Fields[j].Value))
	}
	return objectNode(members)
}

// ValidateCSV reports a parse error, or the first record whose field count differs
// from that of the first record.
func ValidateCSV(text string, opts CSVOptions) error {
	d, err := ParseCSV(text, opts)
	if err != nil {
		return err
	}
	return d.Validate()
}

// Validate reports the first record whose field count differs from that of the
// first record.
func (d *CSVDocument) Validate() error {
	if len(d.Keys) == 0 {
		return nil
	}
	for _, r := range d.Records {
		if len(r.Fields) != len(d.Keys) {
			return &SyntaxError{Format: FormatCSV, Line: r.Line, Column: 1,
				Msg: fmt.Sprintf("record has %d fields, the first record has %d", len(r.Fields), len(d.Keys))}
		}
	}
	return nil
}

// GetCSV returns data record [n] (0-based, the header is not counted), or one of
// its fields as [n].name or [n][i].
func GetCSV(doc *CSVDocument, path string) (*CSVMatch, error) {
	p, err := ParsePath(path)
	if err != nil {
		return nil, err
	}
	seg := p.Segments
	if len(seg) == 0 || len(seg) > 2 || seg[0].Kind != SegmentIndex {
		return nil, fmt.Errorf("path %q: a CSV path is [n], [n].name or [n][i]", path)
	}
	if seg[0].Index >= len(doc.Records) {
		var have []string
		if n := len(doc.Records); n > 0 {
			have = []string{fmt.Sprintf("[0] .. [%d]", n-1)}
		}
		return nil, &MissingKeyError{Path: path, Segment: seg[0].String(), Available: have}
	}
	m := &CSVMatch{Record: &doc.Records[seg[0].Index]}
	if len(seg) == 1 {
		m.Row = doc.row(seg[0].Index)
		return m, nil
	}
	keys := doc.recordKeys(m.Record)
	i := seg[1].Index
	if seg[1].Kind != SegmentIndex {
		name := seg[1].Key()
		if doc.Header != nil && name != "" {
			count := 0
			for _, f := range doc.Header.Fields {
				if f.Value == name {
					count++
				}
			}
			if count > 1 {
				return nil, fmt.Errorf("path %q: column name %q is ambiguous (%d columns); address it by index", path, name, count)
			}
		}
		i = slices.Index(keys, name)
	}
	if i < 0 || i >= len(m.Record.Fields) {
		return nil, &MissingKeyError{Path: path, Segment: seg[1].String(), Available: keys}
	}
	m.Field = &m.Record.Fields[i]
	return m, nil
}
