package histstore

import (
	"encoding/json"
	"math/rand/v2"
	"testing"
)

// The own reader answers as package json does: for the lines this package writes,
// and for the same lines with a byte changed, lost or doubled.
func TestLineReaderEqualsJSON(t *testing.T) {
	rnd := rand.New(rand.NewPCG(1, 2))
	texts := []string{"", "cmd.exe", `C:\Program Files\a "b" c\`, "tab\there\r\nnew", "\u0457\u0436\u0430\u043a", "a/b<&>", "\U0001F600", "bad\xffbyte", "\u2028", "\x01"}
	text := func() string { return texts[rnd.IntN(len(texts)-rnd.IntN(2)*3)] }
	num := func() int64 {
		if rnd.IntN(50) == 0 { // too long for the own reader
			return []int64{1 << 62, -1 << 63}[rnd.IntN(2)]
		}
		return []int64{0, 7, -3, 1798076115009, 4294967295, 4294967296}[rnd.IntN(6)]
	}
	seeds := []string{`{}`, `{"k":"start"}`, `{"k":"start","t":01}`, `{"k":"start","t":1.0}`, `{"k":"start","t":1e3}`, `{"K":"start"}`, `{"k":"start","t":null}`,
		`{"k":"start","x":[1,{"k":"end"}]}`, `{"k":"start","k":"end"}`, `{"k":"start",}`, `{"k":"start"}}`, `{ "k":"start"}`, `{"k":"start","pid":-0}`, `{"k":"start","cut":false}`,
		`{"k":"\u0041"}`, `{"k":"\ud83d\ude00"}`, `{"k":"a\/b"}`, `{"k":"a\x"}`, `{"k":"a\"}`, `{"k":"start","pid":-1}`, `{"k":"start","t":-}`, "", "{", `{"`, `{"k`, `{"k":`, `{"k":"`}
	var read lineReader
	known := 0
	check := func(b []byte) {
		t.Helper()
		var want Line
		wantOK := json.Unmarshal(b, &want) == nil
		if _, ok := read.known(b); ok {
			known++
		}
		got, ok := read.line(b)
		if ok != wantOK {
			t.Fatalf("%q: read %v, json %v", b, ok, wantOK)
		}
		g, _ := json.Marshal(got)
		w, _ := json.Marshal(want)
		if ok && string(g) != string(w) {
			t.Fatalf("%q:\n%s\n%s", b, g, w)
		}
	}
	for _, s := range seeds {
		check([]byte(s))
	}
	for range 20000 {
		l := Line{K: []string{KindStart, KindEnd, KindFolder, KindCover, KindLoad}[rnd.IntN(5)], T: num()}
		switch rnd.IntN(4) {
		case 0:
			l.Process = Process{PID: uint32(num()), Start: num(), PPID: uint32(num()), PName: text(), PStart: num(), Name: text(), Cmd: text(), Cut: rnd.IntN(2) == 0, Code: uint32(num()), State: text()}
		case 1:
			l.Changes = Changes{Path: text(), Created: num(), Deleted: num(), Changed: num(), MovedIn: num(), MovedOut: num(), Bytes: num()}
		case 2:
			l.Span = Span{From: num(), To: num(), Reason: text(), Vol: text()}
		case 3:
			l.Sample = Sample{CPU: 1.5, Procs: []LoadProc{{PID: 1, Name: text()}}}
		}
		b, _, _, err := encode([]Line{l})
		if err != nil {
			t.Fatal(err)
		}
		check(b)
		at := rnd.IntN(len(b))
		switch rnd.IntN(3) {
		case 0:
			b[at] = []byte(`"\{}:,0-e u`)[rnd.IntN(11)]
		case 1:
			b = append(b[:at], b[at+1:]...)
		case 2:
			b = append(b[:at+1], b[at:]...)
		}
		check(b)
	}
	if known < 10000 {
		t.Errorf("the own reader knew only %d lines", known)
	}
}
