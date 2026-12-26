package structdata

import (
	"errors"
	"reflect"
	"testing"
)

func TestParsePath(t *testing.T) {
	key := func(n string) Segment { return Segment{Kind: SegmentKey, Name: n} }
	idx := func(i int) Segment { return Segment{Kind: SegmentIndex, Index: i} }
	attr := func(n string) Segment { return Segment{Kind: SegmentAttr, Name: n} }
	for in, want := range map[string][]Segment{
		"":              nil,
		"a.b.c":         {key("a"), key("b"), key("c")},
		"items[0].name": {key("items"), idx(0), key("name")},
		"row[2]":        {key("row"), idx(2)},
		"item[0].@name": {key("item"), idx(0), attr("name")},
		"@id":           {attr("id")},
		"a.#text":       {key("a"), {Kind: SegmentText}},
		`"a.b".c`:       {key("a.b"), key("c")},
		`x["a.[b]"]`:    {key("x"), key("a.[b]")},
		`"q\"q"`:        {key(`q"q`)},
	} {
		p, err := ParsePath(in)
		if err != nil || !reflect.DeepEqual(p.Segments, want) {
			t.Errorf("%q: %+v %v", in, p.Segments, err)
		}
	}
	for _, in := range []string{".a", "a.", "a..b", "a[", "a[-1]", "a[x]", `"a`, `["a"`, "a[0]b", "@"} {
		var pe *PathError
		if _, err := ParsePath(in); !errors.As(err, &pe) {
			t.Errorf("%q passed: %v", in, err)
		}
	}
}
