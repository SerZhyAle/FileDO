package structdata

import (
	"context"
	"errors"
	"strings"
	"testing"
)

func rowsText(r *QueryResult) string {
	var out []string
	for _, row := range r.Rows {
		out = append(out, row.Raw)
	}
	return strings.Join(out, "\n")
}

func queryDoc(t *testing.T, doc any, o QueryOptions, where ...string) *QueryResult {
	t.Helper()
	var err error
	if o.Where, err = ParseConditions(where); err != nil {
		t.Fatal(err)
	}
	res, err := QueryDocument(context.Background(), doc, o)
	if err != nil {
		t.Fatal(err)
	}
	return res
}

func TestQueryDocumentJSON(t *testing.T) {
	doc, err := ParseJSON(`{"items":[{"n":3},{"n":1},{"n":2}]}`)
	if err != nil {
		t.Fatal(err)
	}
	res := queryDoc(t, doc, QueryOptions{Path: "items", SortField: "n", Limit: 2}, "n>0")
	if rowsText(res) != `{"n":1}`+"\n"+`{"n":2}` || res.TotalMatched != 3 || !res.Truncated {
		t.Errorf("%+v %s", res, rowsText(res))
	}
	if res = queryDoc(t, doc, NewQueryOptions()); res.Returned != 1 || res.AvailableKeys[0] != "items" {
		t.Errorf("root object must be one row: %+v", res)
	}
	if res = queryDoc(t, doc, QueryOptions{Path: "items", Tail: 2, Limit: 1}); rowsText(res) != `{"n":1}`+"\n"+`{"n":2}` {
		t.Error("tail:", rowsText(res))
	}
	if res = queryDoc(t, doc, QueryOptions{Path: "items", CountOnly: true}); res.TotalMatched != 3 || res.Returned != 0 || res.Truncated {
		t.Errorf("count: %+v", res)
	}
	ctx, cancel := context.WithCancel(context.Background())
	cancel()
	if _, err := QueryDocument(ctx, doc, NewQueryOptions()); !errors.Is(err, context.Canceled) {
		t.Error("cancel:", err)
	}
}

func TestQueryDocumentXMLAndINI(t *testing.T) {
	x, err := ParseXML(`<r><list><item id="1">a</item><item id="2">b</item></list></r>`)
	if err != nil {
		t.Fatal(err)
	}
	if res := queryDoc(t, x, QueryOptions{Path: "list.item"}, "@id>1"); rowsText(res) != `{"@id":"2","#text":"b"}` {
		t.Error("xml path:", rowsText(res))
	}
	if res := queryDoc(t, x, NewQueryOptions()); res.Returned != 1 || res.AvailableKeys[0] != "item" {
		t.Errorf("xml root children: %+v %s", res, rowsText(res))
	}
	ini, err := ParseINI("a=1\n[s]\nb=2\n")
	if err != nil {
		t.Fatal(err)
	}
	if res := queryDoc(t, ini, NewQueryOptions(), "section=s"); rowsText(res) != `{"section":"s","key":"b","value":"2"}` {
		t.Error("ini:", rowsText(res))
	}
}

func TestQueryNamesMissingFields(t *testing.T) {
	doc, err := ParseJSON(`[{"n":1,"s":null},{"n":2,"srv":{"port":80,"host":"a"}}]`)
	if err != nil {
		t.Fatal(err)
	}
	// "s" holds a null and "srv.port" is in one row only: both exist.
	res := queryDoc(t, doc, QueryOptions{Columns: []string{"n", "s", "srv.port"}, SortField: "zz"}, "srv.prt = 80", "zz = 1")
	if len(res.MissingFields) != 2 {
		t.Fatalf("missing: %v", res.MissingFields)
	}
	for i, want := range []string{
		`path "srv.prt": "prt" not found; available at this level: port, host`,
		`path "zz": "zz" not found; available at this level: n, s, srv`,
	} {
		if got := res.MissingFields[i].Error(); got != want {
			t.Errorf("got %s, want %s", got, want)
		}
	}
	if doc, err = ParseJSON(`[]`); err != nil {
		t.Fatal(err)
	}
	if res = queryDoc(t, doc, QueryOptions{}, "zz = 1"); len(res.MissingFields) != 0 {
		t.Errorf("no rows prove nothing, got %v", res.MissingFields)
	}
}
