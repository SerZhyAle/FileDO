//go:build windows

package main

import (
	"bytes"
	"encoding/json"
	"strings"
	"testing"
	"time"
)

func TestFindTextLineCapAndExcludeLine(t *testing.T) {
	text := "keep needle\nnoise needle\nNEEDLE " + strings.Repeat("x", 400) + "\n"
	o, err := parseFindTextArgs([]string{"a", "--pattern", "needle", "-i", "--exclude-line", "NOISE"}, time.Now())
	if err != nil {
		t.Fatal(err)
	}
	stop := func() bool { return false }
	hits, _, _ := findLiteralMatchesInText("a", "a", "utf-8", text, "needle", true, false, -1, stop, o)
	if len(hits) != 2 || hits[0].Line != 1 || hits[1].Line != 3 {
		t.Fatalf("hits: %+v", hits)
	}
	if n := len(hits[1].Snippet); n != maxFindTextSnippetRunes {
		t.Fatalf("default cap: %d", n)
	}
	for _, c := range []int{10, 300} {
		o.maxLineChars = c
		hits, _, _ = findLiteralMatchesInText("a", "a", "utf-8", text, "needle", true, false, -1, stop, o)
		if len(hits[1].Snippet) != c {
			t.Fatalf("cap %d: %d", c, len(hits[1].Snippet))
		}
		if b := buildFindTextBlocks(splitTextLines(text), hits[1:], 1, 1, o.lineCap()); len(b[0].Lines[len(b[0].Lines)-1]) != c {
			t.Fatalf("block cap %d: %q", c, b[0].Lines)
		}
	}
}

func TestFindTextExcludeLineRegexAndFilesOnly(t *testing.T) {
	o, err := parseFindTextArgs([]string{"a", "--pattern", "need.e", "--regex", "--exclude-line", "^noise"}, time.Now())
	if err != nil {
		t.Fatal(err)
	}
	if err := o.compileExcludeLines(); err != nil {
		t.Fatal(err)
	}
	res, err := compileFindTextRegexes(o)
	if err != nil {
		t.Fatal(err)
	}
	hits, _, _, err := findRegexMatchesInText("a", "a", "utf-8", "noise needle\r\nkeep needle\r\n", res[0], true, -1, func() bool { return false }, o)
	if err != nil || len(hits) != 1 || hits[0].Line != 2 {
		t.Fatalf("hits: %+v, %v", hits, err)
	}
}

func TestFindTextLineArgsRefused(t *testing.T) {
	for _, args := range [][]string{
		{"a", "--pattern", "x", "--max-line-chars", "0"},
		{"a", "--pattern", "x", "--exclude-line="},
		{"a", "--pattern", "x", "--binary", "--exclude-line", "y"},
		{"a", "--pattern", "x", "--in-archive", "-i", "--exclude-line", "ы"},
	} {
		if _, err := parseFindTextArgs(args, time.Now()); err == nil {
			t.Errorf("%q accepted", args)
		}
	}
}

func TestFindTextArchiveExcludeLine(t *testing.T) {
	long := "noise " + strings.Repeat("y", 3*findTextArchiveChunk) + " needle"
	narrow := []byte("keep needle\n" + long + "\nlast needle")
	for name, data := range map[string][]byte{"utf-8": narrow, "utf-16le": wideBytes("keep needle\n" + long + "\nlast needle")} {
		o := &findTextOpts{excludeLines: []string{"noise"}}
		hits, read, err := findStreamMatches(o.withoutExcludedLines(bytes.NewReader(data)), []string{"needle"}, false, false, []int{-1}, func() bool { return false }, 8)
		if err != nil || read != int64(len(data)) || len(hits[0]) != 2 {
			t.Fatalf("%s: read %d of %d, hits %d, %v", name, read, len(data), len(hits[0]), err)
		}
		if last := bytes.LastIndex(data, data[*hits[0][0].Offset:][:4]); int64(last) != *hits[0][1].Offset && name == "utf-8" {
			t.Fatalf("%s: offset moved: %d", name, *hits[0][1].Offset)
		}
	}
}

func TestRemoteFindTextLineArgs(t *testing.T) {
	out, _, err := remoteBuildFindTextArgs("find-text", "Box1", []string{"a", "--pattern", "x", "--max-line-chars", "9", "--exclude-line", "y", "--exclude-line=z", "-B", "2", "--after=4", "-U"})
	if err != nil {
		t.Fatal(err)
	}
	raw, _ := json.Marshal(out)
	for _, want := range []string{`"exclude-line":["y","z"]`, `"max-line-chars":9`, `"before":2`, `"after":4`, `"multiline":true`} {
		if !strings.Contains(string(raw), want) {
			t.Fatalf("%s missing %s", raw, want)
		}
	}
}
