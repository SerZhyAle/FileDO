package structdata

import (
	"context"
	"errors"
	"slices"
	"strings"
	"testing"
)

func parseCSV(t *testing.T, text string, o CSVOptions) *CSVDocument {
	t.Helper()
	d, err := ParseCSV(text, o)
	if err != nil {
		t.Fatalf("%q: %v", text, err)
	}
	return d
}

func csvValues(r *CSVRecord) string {
	var out []string
	for _, f := range r.Fields {
		out = append(out, f.Value)
	}
	return strings.Join(out, "/")
}

func TestCSVDelimiters(t *testing.T) {
	for _, delim := range []string{",", ";", "\t", "|"} {
		text := strings.ReplaceAll("a~b\n\"x~y\"~2\n", "~", delim)
		d := parseCSV(t, text, CSVOptions{})
		if d.Delimiter != rune(delim[0]) || len(d.Records) != 1 || csvValues(&d.Records[0]) != "x"+delim+"y/2" {
			t.Errorf("%q: %q %+v", delim, d.Delimiter, d.Records)
		}
	}
	// Quoted header fields must not defeat detection; decimal commas must not win.
	if d := parseCSV(t, "\"a\";\"b\"\n1,5;2\n3;4\n", CSVOptions{}); d.Delimiter != ';' {
		t.Errorf("got %q", d.Delimiter)
	}
	if d := parseCSV(t, "one\ntwo\n", CSVOptions{}); d.Delimiter != ',' {
		t.Errorf("default: %q", d.Delimiter)
	}
	if d := parseCSV(t, "a;b\n", CSVOptions{Delimiter: ','}); csvValues(d.Header) != "a;b" {
		t.Errorf("explicit: %+v", d.Header)
	}
	if _, err := ParseCSV("a", CSVOptions{Delimiter: '"'}); err == nil {
		t.Error("quote accepted as delimiter")
	}
}

func TestCSVSpansAndLineEndings(t *testing.T) {
	for _, eol := range []string{"\n", "\r\n"} {
		text := "\uFEFFa,b" + eol + eol + "\"say \"\"hi\"\"\",\"one" + eol + "two\"" + eol + "3,x\"y"
		d := parseCSV(t, text, CSVOptions{})
		if d.Keys[0] != "a" || len(d.Records) != 2 {
			t.Fatalf("%q: %+v", eol, d)
		}
		first, last := d.Records[0], d.Records[1]
		if csvValues(&first) != `say "hi"/one`+eol+"two" || !first.Fields[0].Quoted || first.Line != 3 {
			t.Errorf("%q: %+v", eol, first)
		}
		if f := first.Fields[0]; text[f.Start:f.End] != `"say ""hi"""` {
			t.Errorf("field span %q", text[f.Start:f.End])
		}
		if !strings.HasSuffix(text[first.Start:first.End], `two"`+eol) {
			t.Errorf("record span %q", text[first.Start:first.End])
		}
		// No trailing newline; a quote inside an unquoted field is literal.
		if text[last.Start:last.End] != `3,x"y` || csvValues(&last) != `3/x"y` || last.Line != 5 {
			t.Errorf("%q: %+v", eol, last)
		}
	}
	if d := parseCSV(t, "\n\n", CSVOptions{}); d.Header != nil || len(d.Records) != 0 {
		t.Errorf("blank only: %+v", d)
	}
	if d := parseCSV(t, "a,b,\n", CSVOptions{}); len(d.Header.Fields) != 3 {
		t.Errorf("trailing delimiter: %+v", d.Header)
	}
}

func TestCSVErrors(t *testing.T) {
	for text, want := range map[string][2]int{
		"a,b\n1,\"open\n": {2, 3},
		"a,b\n\"1\"x,2\n": {2, 4},
	} {
		var syn *SyntaxError
		if _, err := ParseCSV(text, CSVOptions{}); !errors.As(err, &syn) || syn.Line != want[0] || syn.Column != want[1] {
			t.Errorf("%q: %v", text, err)
		}
	}
	var syn *SyntaxError
	if err := ValidateCSV("a,b\n1,2\n\n3\n4,5\n", CSVOptions{}); !errors.As(err, &syn) || syn.Line != 4 {
		t.Error("ragged:", err)
	}
	if err := ValidateCSV("a,b\n1,2\n\n", CSVOptions{}); err != nil {
		t.Error(err)
	}
}

func TestCSVGet(t *testing.T) {
	d := parseCSV(t, "id,name,name,,name#2\n1,a,b,c,d,e\n2\n", CSVOptions{})
	if want := []string{"id", "name", "name#2", "3", "name#2#2"}; !slices.Equal(d.Keys, want) {
		t.Fatalf("keys %q", d.Keys)
	}
	for path, want := range map[string]string{"[0].id": "1", "[0][2]": "b", "[0].3": "c", "[0].5": "e", "[1][0]": "2"} {
		m, err := GetCSV(d, path)
		if err != nil || m.Field == nil || m.Field.Value != want {
			t.Errorf("%s: %+v %v", path, m, err)
		}
	}
	if m, err := GetCSV(d, "[1]"); err != nil || m.Field != nil || csvValues(m.Record) != "2" {
		t.Errorf("record: %+v %v", m, err)
	}
	if _, err := GetCSV(d, "[0].name"); err == nil || !strings.Contains(err.Error(), "ambiguous") {
		t.Error("duplicate name:", err)
	}
	for _, path := range []string{"[2]", "[0].nope", "[0][6]", "[1].name#2"} {
		var miss *MissingKeyError
		if _, err := GetCSV(d, path); !errors.As(err, &miss) || len(miss.Available) == 0 {
			t.Errorf("%s: %v", path, err)
		}
	}
	for _, path := range []string{"", "id", "[0].id.x"} {
		if _, err := GetCSV(d, path); err == nil {
			t.Errorf("%q accepted", path)
		}
	}
}

func TestCSVNoHeaderAndQuery(t *testing.T) {
	d := parseCSV(t, "b,2\na,1\n", CSVOptions{NoHeader: true})
	if d.Header != nil || len(d.Records) != 2 {
		t.Fatalf("%+v", d)
	}
	if m, err := GetCSV(d, "[0].0"); err != nil || m.Field.Value != "b" {
		t.Errorf("%+v %v", m, err)
	}
	res := queryDoc(t, d, QueryOptions{SortField: "0", Columns: []string{"1"}}, "1>0")
	if rowsText(res) != `{"1":"1"}`+"\n"+`{"1":"2"}` {
		t.Error(rowsText(res))
	}
	if _, err := QueryDocument(context.Background(), d, QueryOptions{Path: "x"}); err == nil {
		t.Error("path accepted")
	}
}
