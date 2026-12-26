package servwire

import (
	"bytes"
	"encoding/json"
	"strconv"
	"strings"
	"time"

	"filedo/inspectrule"
)

// decodeAnswer reads an answer line. The rows of a long listing are nearly all of
// it, and the general JSON reader took a third of the whole call for them
// (FILEDO-1175), so they are read here. Rows of any other shape than the service
// writes today go to the general reader, which alone decides what is wrong.
func decodeAnswer(data []byte, a *Answer) error {
	if head, tail, rows, ok := cutRows(data); ok {
		short := make([]byte, 0, len(head)+len(tail)+2)
		short = append(append(append(short, head...), "[]"...), tail...)
		if json.Unmarshal(short, a) == nil && a.List != nil {
			a.List.Shown = rows
			return nil
		}
		*a = Answer{}
	}
	return json.Unmarshal(data, a)
}

var rowsKey = []byte(`"list":{"shown":[`)

// cutRows reads the rows of a listing and returns what stands before and after
// their brackets. The key cannot occur inside a JSON string, where a quote is
// always escaped.
func cutRows(data []byte) (head, tail []byte, rows []Entry, ok bool) {
	i := bytes.Index(data, rowsKey)
	if i < 0 {
		return nil, nil, nil, false
	}
	i += len(rowsKey) - 1
	r := rowReader{s: string(data[i+1:])} // one text; the names point into it
	rows = make([]Entry, 0, strings.Count(r.s, `{"path":`))
	for {
		e, good := r.row()
		if !good {
			return nil, nil, nil, false
		}
		rows = append(rows, e)
		if r.take("]") {
			return data[:i], data[len(data)-len(r.s):], rows, true
		}
		if !r.take(",") {
			return nil, nil, nil, false
		}
	}
}

// rowReader reads from the front of s.
type rowReader struct{ s string }

func (r *rowReader) take(text string) bool {
	rest, ok := strings.CutPrefix(r.s, text)
	r.s = rest
	return ok
}

// row reads one Entry in the order json.Marshal writes its members.
func (r *rowReader) row() (e Entry, ok bool) {
	if !r.take(`{"path":`) {
		return e, false
	}
	if e.Path, ok = r.text(); !ok {
		return e, false
	}
	if r.take(`,"name":`) {
		if e.Name, ok = r.text(); !ok {
			return e, false
		}
	}
	e.IsDir = r.take(`,"isDir":true`)
	if !r.take(`,"sizeBytes":`) {
		return e, false
	}
	if e.SizeBytes, ok = r.number(); !ok || !r.take(`,"modNanos":`) {
		return e, false
	}
	if e.ModNanos, ok = r.number(); !ok {
		return e, false
	}
	return e, r.take("}")
}

func (r *rowReader) number() (int64, bool) {
	n := 0
	for n < len(r.s) && (r.s[n] == '-' || '0' <= r.s[n] && r.s[n] <= '9') {
		n++
	}
	v, err := strconv.ParseInt(r.s[:n], 10, 64)
	r.s = r.s[n:]
	return v, err == nil
}

func (r *rowReader) text() (string, bool) {
	if !r.take(`"`) {
		return "", false
	}
	end := strings.IndexByte(r.s, '"')
	if end < 0 {
		return "", false
	}
	if strings.IndexByte(r.s[:end], '\\') < 0 {
		v := r.s[:end]
		r.s = r.s[end+1:]
		return v, true
	}
	for end = 0; end < len(r.s) && r.s[end] != '"'; end++ {
		if r.s[end] == '\\' {
			end++
		}
	}
	if end >= len(r.s) {
		return "", false
	}
	var v string
	err := json.Unmarshal([]byte(`"`+r.s[:end+1]), &v)
	r.s = r.s[end+1:]
	return v, err == nil
}

// Entries are the listed entries as a walk would have built them.
func (l *List) Entries() []inspectrule.Entry {
	if len(l.Shown) == 0 {
		return nil
	}
	// The texts of all times lie in one string.
	times := make([]byte, 0, len(l.Shown)*len(time.RFC3339Nano))
	ends := make([]int, len(l.Shown))
	out := make([]inspectrule.Entry, len(l.Shown))
	for i := range l.Shown {
		e := &l.Shown[i]
		at := time.Unix(0, e.ModNanos)
		times = at.AppendFormat(times, time.RFC3339Nano)
		ends[i] = len(times)
		out[i] = inspectrule.Entry{Path: e.Path, Name: e.Name, IsDir: e.IsDir, SizeBytes: e.SizeBytes,
			ModAt: at, LowerPath: strings.ToLower(e.Path)}
	}
	all, from := string(times), 0
	for i, end := range ends {
		out[i].ModTime = all[from:end]
		from = end
	}
	return out
}
