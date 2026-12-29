//go:build windows

package main

import (
	"archive/zip"
	"bytes"
	"encoding/json"
	"io"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"
	"testing/iotest"
)

func wideBytes(s string) []byte {
	var b []byte
	for _, r := range s {
		b = append(b, byte(r), byte(r>>8)) // test words are in the basic plane
	}
	return b
}

func streamOffsets(t *testing.T, data []byte, pattern string, ignoreCase, firstOnly bool, remain int) []int64 {
	t.Helper()
	hits, read, err := findStreamMatches(bytes.NewReader(data), []string{pattern}, ignoreCase, firstOnly, []int{remain}, func() bool { return false }, maxFindTextSnippetRunes)
	if err != nil || read != int64(len(data)) {
		t.Fatalf("read %d of %d, err %v", read, len(data), err)
	}
	var at []int64
	for _, h := range hits[0] {
		at = append(at, *h.Offset)
	}
	return at
}

func TestFindStreamMatchesAcrossBlocksAndBothForms(t *testing.T) {
	data := bytes.Repeat([]byte{'.'}, 3*findTextArchiveChunk)
	// Every offset near a block edge, one word each, plus one of the wide form.
	var want []int64
	for _, edge := range []int{findTextArchiveChunk, 2 * findTextArchiveChunk} {
		for _, at := range []int{edge - 3000, edge - findTextArchivePad - 3, edge - 2, edge + 500} {
			copy(data[at:], "needle")
			want = append(want, int64(at))
		}
	}
	wideAt := findTextArchiveChunk + findTextArchivePad + 5000
	copy(data[wideAt:], wideBytes("Needle"))
	want = append(want, int64(wideAt))
	slices.Sort(want)

	if got := streamOffsets(t, data, "needle", true, false, -1); !slices.Equal(got, want) {
		t.Errorf("ignore case: %v, want %v", got, want)
	}
	if got := streamOffsets(t, data, "needle", false, false, -1); len(got) != len(want)-1 {
		t.Errorf("exact case: %d hits, want %d", len(got), len(want)-1)
	}
	if got := streamOffsets(t, data, "needle", true, false, 3); !slices.Equal(got, want[:3]) {
		t.Errorf("limit: %v, want %v", got, want[:3])
	}
	if got := streamOffsets(t, data, "needle", true, true, -1); !slices.Equal(got, want[:1]) {
		t.Errorf("first only: %v, want %v", got, want[:1])
	}
}

func TestFindStreamMatchesEncodingsAndSnippets(t *testing.T) {
	data := append([]byte("\x00\x01see Привет here\x00"), wideBytes("say Привет now")...)
	hits, _, err := findStreamMatches(bytes.NewReader(data), []string{"Привет", "w"}, false, false, []int{-1, -1}, func() bool { return false }, maxFindTextSnippetRunes)
	if err != nil {
		t.Fatal(err)
	}
	if len(hits[0]) != 2 || hits[0][0].Encoding != findTextUTF8Encoding || hits[0][1].Encoding != findTextWideEncoding || hits[0][1].Match != "Привет" {
		t.Errorf("Cyrillic word: %+v", hits[0])
	}
	// One character stands in both forms at one offset and is one hit.
	if len(hits[1]) != 1 || hits[1][0].Encoding != findTextWideEncoding {
		t.Errorf("one character: %+v", hits[1])
	}

	hits, _, err = findStreamMatches(bytes.NewReader(wideBytes("abc word xyz")), []string{"word"}, false, false, []int{-1}, func() bool { return false }, maxFindTextSnippetRunes)
	if err != nil || len(hits[0]) != 1 || hits[0][0].Snippet != "abc word xyz" {
		t.Errorf("wide snippet: %+v, %v", hits[0], err)
	}

	// A cut stream is an error, and what was read before it is still searched.
	cut := io.MultiReader(strings.NewReader("a needle"), iotest.ErrReader(io.ErrUnexpectedEOF))
	hits, _, err = findStreamMatches(cut, []string{"needle"}, false, false, []int{-1}, func() bool { return false }, maxFindTextSnippetRunes)
	if err != io.ErrUnexpectedEOF || len(hits[0]) != 1 {
		t.Errorf("cut stream: %+v, %v", hits[0], err)
	}
}

func TestFindTextInArchive(t *testing.T) {
	dir := t.TempDir()
	pkg := filepath.Join(dir, "pkg.msix")
	var buf bytes.Buffer
	w := zip.NewWriter(&buf)
	for _, e := range []struct {
		name   string
		method uint16
		data   []byte
	}{
		{"a.txt", zip.Deflate, []byte("has the Word in it")},
		{"lib/b.dll", zip.Store, append([]byte{0, 1, 2}, wideBytes("word")...)},
		{"lib/c.dll", zip.Deflate, []byte("nothing")},
		{"skip/d.txt", zip.Deflate, []byte("word")},
	} {
		f, err := w.CreateHeader(&zip.FileHeader{Name: e.name, Method: e.method})
		if err != nil {
			t.Fatal(err)
		}
		f.Write(e.data)
	}
	if err := w.Close(); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(pkg, buf.Bytes(), 0o644); err != nil {
		t.Fatal(err)
	}

	ans, raw, code := runJSONDispatch(t, "find-text", pkg, "--pattern", "word", "--in-archive", "--ignore-case", "--exclude-dir", "skip", "--json")
	if code != 0 {
		t.Fatalf("exit %d: %s", code, raw)
	}
	var data struct {
		Files   []string        `json:"files"`
		Matches []findTextMatch `json:"matches"`
	}
	blob, _ := json.Marshal(ans.Data)
	if err := json.Unmarshal(blob, &data); err != nil {
		t.Fatal(err)
	}
	if want := []string{pkg + "!a.txt", pkg + "!lib/b.dll"}; !slices.Equal(data.Files, want) {
		t.Errorf("files %q, want %q", data.Files, want)
	}
	if len(data.Matches) != 2 || data.Matches[1].Entry != "lib/b.dll" || data.Matches[1].Path != pkg ||
		data.Matches[1].Offset == nil || *data.Matches[1].Offset != 3 || data.Matches[1].Encoding != findTextWideEncoding {
		t.Errorf("matches: %s", raw)
	}
	if left, _ := os.ReadDir(dir); len(left) != 1 {
		t.Errorf("%d items in the folder, want the archive alone", len(left))
	}

	// A damaged entry is never a clean "not found".
	bad := bytes.Replace(buf.Bytes(), wideBytes("word"), wideBytes("wxrd"), 1)
	badPkg := filepath.Join(dir, "bad.msix")
	if err := os.WriteFile(badPkg, bad, 0o644); err != nil {
		t.Fatal(err)
	}
	if _, raw, code := runJSONDispatch(t, "find-text", badPkg, "--pattern", "absent", "--in-archive", "--json"); code == 0 || !strings.Contains(raw, "lib/b.dll") {
		t.Errorf("damaged entry: exit %d: %s", code, raw)
	}

	for _, args := range [][]string{
		{dir, "--pattern", "word"},
		{pkg, "--pattern", "word", "--regex"},
		{pkg, "--pattern", "é", "--ignore-case"},
		{pkg, "--pattern", "word", "--include-git"},
	} {
		argv := append([]string{"find-text", "--in-archive", "--json"}, args...)
		if _, raw, code := runJSONDispatch(t, argv...); code != 10 {
			t.Errorf("%q: exit %d, want 10: %s", args, code, raw)
		}
	}
}
