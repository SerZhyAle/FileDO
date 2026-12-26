package structdata

import (
	"strings"
	"testing"
)

func mustRow(t *testing.T, text string) *JSONNode {
	t.Helper()
	doc, err := ParseJSON(text)
	if err != nil {
		t.Fatal(err)
	}
	return doc.Root
}

func TestConditionMatch(t *testing.T) {
	row := mustRow(t, `{"n":10,"s":"abc def","b":true,"at":"2026-03-01T10:00:00Z","d":"2026-03-01","o":{"k":"v"},"a.b":1,"id":9007199254740993}`)
	for expr, want := range map[string]bool{
		"n=10": true, "n = 10.0": true, "n>9": true, "n<9": false, "n>=10": true, "n<=10": true, "n!=10": false,
		`n="10.0"`: false, "s~c d": true, "s^=abc": true, "s^=def": false, "b=TRUE": true,
		"at>2026-03-01T11:00:00+02:00": true, "d<2026-04-01": true, "o.k=v": true, "a.b=1": true,
		"id=9007199254740993": true, "id=9007199254740992": false, "missing=1": false, "missing!=1": false,
	} {
		c, err := ParseCondition(expr)
		if err != nil {
			t.Fatalf("%s: %v", expr, err)
		}
		if got := c.Match(row); got != want {
			t.Errorf("%s: got %v", expr, got)
		}
	}
	for _, bad := range []string{"", "noop", "=1", "a..b=1"} {
		if _, err := ParseCondition(bad); err == nil {
			t.Errorf("%q accepted", bad)
		}
	}
}

func TestSortAndProject(t *testing.T) {
	rows := []*JSONNode{
		mustRow(t, `{"i":1,"v":2}`), mustRow(t, `{"i":2}`), mustRow(t, `{"i":3,"v":10}`), mustRow(t, `{"i":4,"v":2}`),
	}
	ids := func() string {
		var out []string
		for _, r := range rows {
			out = append(out, ProjectColumns(r, []string{"i"}).Raw)
		}
		return strings.Join(out, "")
	}
	SortRows(rows, "v", false)
	if got := ids(); got != `{"i":1}{"i":4}{"i":3}{"i":2}` {
		t.Error("ascending:", got)
	}
	SortRows(rows, "v", true)
	if got := ids(); got != `{"i":3}{"i":1}{"i":4}{"i":2}` {
		t.Error("descending:", got)
	}
}
