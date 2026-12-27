package main

import (
	"bytes"
	"errors"
	"math/rand"
	"strings"
	"testing"
)

// FILEDO-1696: the read-text answer path copies less. The reference below is the
// path as it was before the change: split on load, slice the lines, join them.

func refReadTextSelect(decoded string, o *readTextOpts) (text string, selected, startLine, endLine int, truncated bool) {
	lines, s, e, tr := selectReadTextLines(splitTextLines(decoded), o)
	if o.keepEOL {
		text = exactLines(decoded, s, e)
	} else {
		text = strings.Join(lines, "\n")
	}
	return text, len(lines), s, e, tr
}

func readTextCopiesOpts() []*readTextOpts {
	return []*readTextOpts{
		{},
		{only: "text"},
		{only: "lines"},
		{only: "text", keepEOL: true},
		{keepEOL: true},
		{head: 2},
		{tail: 2},
		{only: "text", head: 1},
		{hasLines: true, lineFrom: 2, lineTo: 3},
		{hasLines: true, lineFrom: 1, lineTo: 1, only: "text"},
		{only: "text", hasLines: true, lineFrom: 1, lineTo: 99},
	}
}

func readTextCopiesCorpus() []string {
	return []string{
		"", "\n", "a", "a\n", "a\n\n", "a\n\n\n", "\n\n",
		"a\r\n", "a\r\nb\r\n", "a\r\nb", "a\r\n\r\n", "\r\n", "\r\n\r\n",
		"a\nb\r\nc\n", "a\rb", "a\r", "a\r\r\n", "\r", "a\n\rb\n", "x\n\r\n\r\n",
		"\ufeffa\nb\n", "\ufeffa\r\n", "\ufeff",
	}
}

func readTextCopiesRandom(n int) []string {
	rng := rand.New(rand.NewSource(1696))
	atoms := []string{"a", "b", " ", "\n", "\r", "\r\n", "\n\n", "\ufeff", "\u00e4"}
	out := make([]string, 0, n)
	for i := 0; i < n; i++ {
		var sb strings.Builder
		for k := rng.Intn(14); k > 0; k-- {
			sb.WriteString(atoms[rng.Intn(len(atoms))])
		}
		out = append(out, sb.String())
	}
	return out
}

// TestReadTextWholeFileParity compares the new selection with the reference on
// LF, CRLF, lone CR, mixed, empty, BOM and trailing-blank-line inputs, both with
// and without the JSON mode that drops the line slices.
func TestReadTextWholeFileParity(t *testing.T) {
	savedMode := jsonOutputMode
	defer func() { jsonOutputMode = savedMode }()

	inputs := append(readTextCopiesCorpus(), readTextCopiesRandom(3000)...)
	for _, jsonMode := range []bool{true, false} {
		jsonOutputMode = jsonMode
		for _, raw := range inputs {
			f := &readTextFile{path: "parity.txt"}
			if err := f.decode([]byte(raw), ""); err != nil {
				t.Fatalf("decode %q: %v", raw, err)
			}
			if f.lineCount != len(splitTextLines(f.decoded)) {
				t.Fatalf("json=%v %q: lineCount %d, split gives %d lines", jsonMode, raw, f.lineCount, len(splitTextLines(f.decoded)))
			}
			for _, o := range readTextCopiesOpts() {
				wantText, wantN, wantStart, wantEnd, wantTr := refReadTextSelect(f.decoded, o)
				p, err := selectReadTextPart(f, o, 1<<40)
				if err != nil {
					t.Fatalf("json=%v %q opts=%+v: %v", jsonMode, raw, *o, err)
				}
				if p.text != wantText || p.selected != wantN || p.startLine != wantStart || p.endLine != wantEnd || p.truncated != wantTr {
					t.Fatalf("json=%v %q opts=%+v:\n got text=%q selected=%d start=%d end=%d tr=%v\nwant text=%q selected=%d start=%d end=%d tr=%v",
						jsonMode, raw, *o, p.text, p.selected, p.startLine, p.endLine, p.truncated,
						wantText, wantN, wantStart, wantEnd, wantTr)
				}
			}
		}
	}
}

// TestMachineAnswerBrokenPipeOneFragment: a write that fails part way must leave
// one partial line on stdout and never a second JSON answer after it.
func TestMachineAnswerBrokenPipeOneFragment(t *testing.T) {
	savedMode, savedOut := jsonOutputMode, jsonAnswerOut
	defer func() { jsonOutputMode, jsonAnswerOut = savedMode, savedOut }()

	w := &brokenPipeWriter{limit: 40}
	jsonOutputMode, jsonAnswerOut = true, w
	emitMachineAnswer("read-text", Verdict("Done"), 0, "", "", strings.Repeat("m", 200), nil, nil, 0, nil, nil, nil)

	if w.calls != 1 {
		t.Fatalf("Write calls = %d, want 1 (one write per answer)", w.calls)
	}
	if n := strings.Count(string(w.got), `"schemaVersion"`); n != 1 {
		t.Fatalf("answer fragments on stdout = %d, want 1: %q", n, w.got)
	}
}

// TestMachineAnswerWholeLine: a healthy writer receives exactly one JSON line.
func TestMachineAnswerWholeLine(t *testing.T) {
	savedMode, savedOut := jsonOutputMode, jsonAnswerOut
	defer func() { jsonOutputMode, jsonAnswerOut = savedMode, savedOut }()

	var buf bytes.Buffer
	jsonOutputMode, jsonAnswerOut = true, &buf
	emitMachineAnswer("read-text", Verdict("Done"), 0, "", "", "ok <&>", nil, nil, 0, nil, nil, nil)
	out := buf.String()
	if strings.Count(out, "\n") != 1 || !strings.HasSuffix(out, "}\n") || !strings.Contains(out, `"command":"read-text"`) {
		t.Fatalf("answer is not one JSON line: %q", out)
	}
	if !strings.Contains(out, "ok <&>") {
		t.Fatalf("HTML characters were escaped: %q", out)
	}
}

type brokenPipeWriter struct {
	limit int
	calls int
	got   []byte
}

func (w *brokenPipeWriter) Write(p []byte) (int, error) {
	w.calls++
	n := min(len(p), w.limit)
	w.got = append(w.got, p[:n]...)
	if n < len(p) {
		return n, errors.New("broken pipe")
	}
	return n, nil
}

// BenchmarkReadTextWholeLF1MB: the reference is the old split-slice-join path on
// the same decoded text; the new one is selectReadTextPart with --only text.
func BenchmarkReadTextWholeLF1MB(b *testing.B) {
	savedMode := jsonOutputMode
	defer func() { jsonOutputMode = savedMode }()
	jsonOutputMode = true

	raw := strings.Repeat("0123456789 lorem ipsum dolor sit amet, consectetur\n", 1<<20/52)
	f := &readTextFile{path: "bench.txt"}
	if err := f.decode([]byte(raw), ""); err != nil {
		b.Fatal(err)
	}
	o := &readTextOpts{only: "text"}
	b.Run("reference", func(b *testing.B) {
		b.ReportAllocs()
		b.SetBytes(int64(len(raw)))
		for i := 0; i < b.N; i++ {
			refReadTextSelect(f.decoded, o)
		}
	})
	b.Run("new", func(b *testing.B) {
		b.ReportAllocs()
		b.SetBytes(int64(len(raw)))
		for i := 0; i < b.N; i++ {
			if _, err := selectReadTextPart(f, o, 1<<40); err != nil {
				b.Fatal(err)
			}
		}
	})
}
