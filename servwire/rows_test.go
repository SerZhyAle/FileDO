package servwire

import (
	"bytes"
	"encoding/json"
	"fmt"
	"reflect"
	"strings"
	"testing"
	"time"

	"filedo/inspectrule"
)

func listAnswer(n int) *Answer {
	links := int64(4)
	l := &List{MatchedCount: int64(n), ScannedFiles: 9, SkippedLinks: &links, Unreadable: []string{`a "quoted" [folder]`}}
	for i := range n {
		e := Entry{Path: fmt.Sprintf("main/java/com/sza/fastmediasorter/domain/model/package%03d/SomeKindOfClass%05d.kt", i/20, i),
			SizeBytes: int64(i) * 37, ModNanos: 1766500000123456700 + int64(i)*1e9}
		switch i % 7 {
		case 1:
			e.Path = "Проверка & <тест> \u2028 \\ \" ]},{ \x01/файл"
		case 2:
			e.Name, e.IsDir = `имя "x"\`, true
		case 3:
			e.ModNanos = -5
		case 4:
			e.Path = ""
		}
		l.Shown = append(l.Shown, e)
	}
	return &Answer{Protocol: Protocol, OK: true, AsOf: time.Unix(1766500000, 0).UTC(), List: l}
}

// The quick reader and the general one give the same answer, for the rows the
// service writes and for every cut or foreign form of them.
func TestDecodeAnswerEqualsJSON(t *testing.T) {
	for _, n := range []int{0, 1, 2, 50} {
		data, err := json.Marshal(listAnswer(n))
		if err != nil {
			t.Fatal(err)
		}
		if _, _, rows, ok := cutRows(data); ok != (n > 0) || len(rows) != n {
			t.Errorf("%d rows: the quick reader took %d, %v", n, len(rows), ok)
		}
		whole := string(data)
		lines := []string{whole, whole + "x", strings.Replace(whole, `"sizeBytes":`, `"new":1,"sizeBytes":`, 1),
			strings.Replace(whole, `"sizeBytes":0`, `"sizeBytes":1.5`, 1), strings.Replace(whole, `{"path":`, `{ "path":`, 1),
			strings.Replace(whole, `,"modNanos"`, `,"isDir":false,"modNanos"`, 1), `{"ok":true}`, `{}`, ``}
		if n > 0 && n < 50 {
			for i := range whole {
				lines = append(lines, whole[:i])
			}
		}
		for _, line := range lines {
			got, want := &Answer{}, &Answer{}
			gerr, werr := decodeAnswer([]byte(line), got), json.Unmarshal([]byte(line), want)
			if (gerr == nil) != (werr == nil) || werr == nil && !reflect.DeepEqual(got, want) {
				t.Fatalf("%.300s\n quick: %v %+v\n json:  %v %+v", line, gerr, got, werr, want)
			}
		}
	}
}

func TestEntriesEqualEntry(t *testing.T) {
	l := listAnswer(50).List
	var want []inspectrule.Entry
	for _, e := range l.Shown {
		want = append(want, e.Entry())
	}
	if got := l.Entries(); !reflect.DeepEqual(got, want) {
		t.Fatalf("%+v\n%+v", got, want)
	}
	if (&List{}).Entries() != nil {
		t.Error("an empty list has entries")
	}
}

// TestListModTimeKeepsFraction: the printed modTime of a listed entry keeps the
// sub-second part of its time (FILEDO-1106), and a whole-second time prints as before.
func TestListModTimeKeepsFraction(t *testing.T) {
	frac := time.Unix(1766500000, 123456700)
	whole := time.Unix(1766500000, 0)
	l := &List{Shown: []Entry{
		{Path: "a.md", ModNanos: frac.UnixNano()},
		{Path: "b.md", ModNanos: whole.UnixNano()},
	}}
	got := l.Entries()
	if len(got) != 2 {
		t.Fatalf("Entries: got %d entries, want 2", len(got))
	}
	if want := frac.Format(time.RFC3339Nano); got[0].ModTime != want {
		t.Errorf("fractional modTime: got %q, want %q", got[0].ModTime, want)
	}
	if want := whole.Format(time.RFC3339); got[1].ModTime != want {
		t.Errorf("whole-second modTime: got %q, want %q", got[1].ModTime, want)
	}
	if e := (Entry{Path: "a.md", ModNanos: frac.UnixNano()}).Entry(); e.ModTime != frac.Format(time.RFC3339Nano) {
		t.Errorf("Entry.Entry modTime: got %q, want %q", e.ModTime, frac.Format(time.RFC3339Nano))
	}
}

func TestEncodeAnswerBoundedParityAndLimit(t *testing.T) {
	for _, n := range []int{0, 1, 2, 50} {
		a := listAnswer(n)
		want, err := json.Marshal(a)
		if err != nil {
			t.Fatal(err)
		}
		want = append(want, '\n')

		got, whole, err := encodeAnswerBounded(a, len(want))
		if err != nil || !whole {
			t.Fatalf("n=%d exact limit %d: whole=%v err=%v", n, len(want), whole, err)
		}
		if !bytes.Equal(got, want) {
			t.Fatalf("n=%d mismatch:\n got %s\nwant %s", n, got, want)
		}

		// Decoding the bounded output yields the same Answer struct.
		decoded := &Answer{}
		if err := decodeAnswer(got[:len(got)-1], decoded); err != nil {
			t.Fatalf("n=%d decodeAnswer: %v", n, err)
		}
		if !reflect.DeepEqual(decoded, a) {
			t.Fatalf("n=%d decoded mismatch:\n got %+v\nwant %+v", n, decoded, a)
		}

		// One byte below exact length must refuse with whole=false.
		if _, whole, err := encodeAnswerBounded(a, len(want)-1); err != nil || whole {
			t.Fatalf("n=%d limit-1 %d: whole=%v err=%v", n, len(want)-1, whole, err)
		}
	}
}

func BenchmarkDecodeLongList(b *testing.B) {
	data, _ := json.Marshal(listAnswer(8000))
	b.SetBytes(int64(len(data)))
	for b.Loop() {
		a := &Answer{}
		if err := decodeAnswer(data, a); err != nil {
			b.Fatal(err)
		}
		a.List.Entries()
	}
}
