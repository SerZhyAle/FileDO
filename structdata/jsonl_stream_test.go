package structdata

import (
	"context"
	"errors"
	"fmt"
	"io"
	"runtime"
	"slices"
	"strings"
	"testing"
)

func TestJSONLDamagedLines(t *testing.T) {
	long := `{"n":9,"pad":"` + strings.Repeat("x", 200<<10) + `"}`
	text := "\xEF\xBB\xBF{\"n\":1}\r\n{broken\n\n{\"n\":2}\n" + long + "\n{\"n\":3}"
	rep, err := ValidateJSONL(context.Background(), strings.NewReader(text))
	if err != nil || rep.TotalLines != 6 || rep.ValidLines != 4 || !slices.Equal(rep.DamagedLines, []int{2}) {
		t.Fatalf("%+v %v", rep, err)
	}
	res, err := QueryJSONL(context.Background(), strings.NewReader(text), QueryOptions{MaxLineBytes: 100 << 10, Tail: 2, Columns: []string{"n"}})
	if err != nil {
		t.Fatal(err)
	}
	if rowsText(res) != `{"n":2}`+"\n"+`{"n":3}` || res.TotalMatched != 3 || !slices.Equal(res.DamagedLines, []int{2, 5}) {
		t.Errorf("%+v %s", res, rowsText(res))
	}
}

func TestJSONLUTF16(t *testing.T) {
	raw, err := EncodeBytes("{\"n\":1}\n{\"n\":2}\n", FileMeta{Encoding: "utf-16be", BOM: true, TrailingNewline: true})
	if err != nil {
		t.Fatal(err)
	}
	res, err := QueryJSONL(context.Background(), strings.NewReader(string(raw)), NewQueryOptions())
	if err != nil || res.TotalMatched != 2 || res.DamagedCount != 0 {
		t.Fatalf("%+v %v", res, err)
	}
}

// journal yields count lines without ever holding them all.
type journal struct {
	next, count int
	buf         []byte
	onLine      func(int)
}

func (j *journal) Read(p []byte) (int, error) {
	if len(j.buf) == 0 {
		if j.next == j.count {
			return 0, io.EOF
		}
		j.next++
		if j.onLine != nil {
			j.onLine(j.next)
		}
		j.buf = fmt.Appendf(j.buf, "{\"n\":%d,\"pad\":\"%01000d\"}\n", j.next, 0)
	}
	n := copy(p, j.buf)
	j.buf = j.buf[n:]
	return n, nil
}

func TestJSONLBoundedMemory(t *testing.T) {
	const lines = 50_000 // about 50 MB
	var base, peak runtime.MemStats
	runtime.GC()
	runtime.ReadMemStats(&base)
	src := &journal{count: lines, onLine: func(n int) {
		if n%10_000 == 0 {
			runtime.GC()
			var now runtime.MemStats
			runtime.ReadMemStats(&now)
			peak.HeapAlloc = max(peak.HeapAlloc, now.HeapAlloc)
		}
	}}
	res, err := QueryJSONL(context.Background(), src, QueryOptions{Limit: 100, SortField: "n", SortDesc: true})
	if err != nil {
		t.Fatal(err)
	}
	if res.TotalMatched != lines || res.Returned != 100 || res.Rows[0].Object.Members[0].Value.Raw != "50000" {
		t.Fatalf("matched %d returned %d", res.TotalMatched, res.Returned)
	}
	if grown := int64(peak.HeapAlloc) - int64(base.HeapAlloc); grown > 8<<20 {
		t.Errorf("heap grew by %d bytes", grown)
	}
}

func TestJSONLCancelMidStream(t *testing.T) {
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	src := &journal{count: 1_000_000, onLine: func(n int) {
		if n == 100 {
			cancel()
		}
	}}
	if _, err := QueryJSONL(ctx, src, NewQueryOptions()); !errors.Is(err, context.Canceled) {
		t.Fatal(err)
	}
	if src.next > 200 {
		t.Error("read on after cancel:", src.next)
	}
}
