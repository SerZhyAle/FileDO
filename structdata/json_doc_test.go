package structdata

import (
	"errors"
	"reflect"
	"testing"
)

func TestJSONDocument(t *testing.T) {
	doc, err := ParseJSON("{\r\n  \"z\": 1.50e+3,\r\n  \"a\": {\"@type\": \"x\\u0041\", \"l\": [true, null, {}]},\r\n  \"z\": 2\r\n}\r\n")
	if err != nil {
		t.Fatal(err)
	}
	var keys []string
	for _, m := range doc.Root.Object.Members {
		keys = append(keys, m.Key)
	}
	if !reflect.DeepEqual(keys, []string{"z", "a", "z"}) || doc.Indent != "  " {
		t.Errorf("keys %v indent %q", keys, doc.Indent)
	}
	if raw := doc.Root.Object.Members[0].Value.Raw; raw != "1.50e+3" {
		t.Errorf("raw %q", raw)
	}
	for path, want := range map[string]string{"z": "2", "a.@type": "xA", "a.l[0]": "true", "a.l[1]": "null", "a.l[2]": "{}"} {
		if n, err := GetJSON(doc, path); err != nil || n.Text() != want {
			t.Errorf("%s: %v %v", path, n, err)
		}
	}
	var miss *MissingKeyError
	if _, err := GetJSON(doc, "a.nope"); !errors.As(err, &miss) || miss.Segment != "nope" || !reflect.DeepEqual(miss.Available, []string{"@type", "l"}) {
		t.Errorf("%v", err)
	}
	if _, err := GetJSON(doc, "a.l[9]"); !errors.As(err, &miss) || len(miss.Available) != 3 {
		t.Errorf("%v", err)
	}
}

func TestJSONSyntaxError(t *testing.T) {
	var syn *SyntaxError
	if err := ValidateJSON("{\n  \"ы\": 1,\n  \"b\" 2\n}"); !errors.As(err, &syn) || syn.Line != 3 || syn.Column != 7 {
		t.Errorf("%v", err)
	}
	for _, bad := range []string{"", "{} {}", "[1,]"} {
		if ValidateJSON(bad) == nil {
			t.Errorf("%q passed", bad)
		}
	}
}
