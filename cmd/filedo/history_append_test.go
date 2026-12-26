package main

import (
	"bytes"
	"encoding/json"
	"fmt"
	"testing"
	"time"
)

func historyAppendEntry(n int) HistoryEntry {
	return HistoryEntry{
		Timestamp:   time.Date(2026, 1, 2, 3, 4, 5, n, time.UTC),
		Command:     "file",
		Target:      fmt.Sprintf(`C:\some folder\file-%d <&>.bin`, n),
		FullCommand: "file x hash\n  },\n  { not a boundary",
		Parameters:  map[string]interface{}{},
		Results: map[string]interface{}{
			"hashedFiles": n,
			"items":       []interface{}{map[string]interface{}{"path": "a", "n": 1}, map[string]interface{}{"path": "b", "n": 2}},
		},
		Success: true,
	}
}

func historyAppendText(t testing.TB, from, to int) []byte {
	var h []HistoryEntry
	for i := from; i < to; i++ {
		h = append(h, historyAppendEntry(i))
	}
	data, err := json.MarshalIndent(h, "", "  ")
	if err != nil {
		t.Fatal(err)
	}
	return data
}

// The appended file is byte for byte the one the whole rewrite gives, the
// oldest entries over the limit gone.
func TestHistoryAppendMatchesRewrite(t *testing.T) {
	for _, c := range []struct{ have, limit int }{{1, 10}, {9, 10}, {10, 10}, {14, 10}, {3, 1}, {1, 1}} {
		out, ok, err := appendToHistoryBytes(historyAppendText(t, 0, c.have), historyAppendEntry(c.have), c.limit)
		if err != nil || !ok {
			t.Fatalf("have %d limit %d: ok=%v err=%v", c.have, c.limit, ok, err)
		}
		want := historyAppendText(t, max(0, c.have+1-c.limit), c.have+1)
		if !bytes.Equal(out, want) {
			t.Fatalf("have %d limit %d:\n%s\nwant:\n%s", c.have, c.limit, out, want)
		}
	}
}

// Anything else is left to the whole read-and-rewrite path.
func TestHistoryAppendDeclines(t *testing.T) {
	good := historyAppendText(t, 0, 3)
	damaged := bytes.Replace(good, []byte(`"command"`), []byte(`command"`), 1)
	for name, data := range map[string][]byte{
		"empty":            nil,
		"empty array":      []byte("[]"),
		"null":             []byte("null"),
		"compact":          []byte(`[{"command":"file"}]`),
		"CRLF":             bytes.ReplaceAll(good, []byte("\n"), []byte("\r\n")),
		"cut short":        good[:len(good)-7],
		"damaged inside":   damaged,
		"not FileDO array": []byte("[\n  1\n]"),
	} {
		if _, ok, err := appendToHistoryBytes(data, historyAppendEntry(9), 10); ok || err != nil {
			t.Errorf("%s: ok=%v err=%v, want a decline", name, ok, err)
		}
	}
}

func BenchmarkHistoryAppend(b *testing.B) {
	data := historyAppendText(b, 0, 1000)
	b.Run("append", func(b *testing.B) {
		for range b.N {
			_, _, _ = appendToHistoryBytes(data, historyAppendEntry(1000), 1000)
		}
	})
	b.Run("rewrite", func(b *testing.B) {
		for range b.N {
			var h []HistoryEntry
			_ = json.Unmarshal(data, &h)
			h = append(h, historyAppendEntry(1000))
			_, _ = json.MarshalIndent(h[1:], "", "  ")
		}
	})
}
