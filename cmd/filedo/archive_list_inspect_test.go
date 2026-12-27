//go:build windows

package main

import (
	"archive/zip"
	"crypto/sha256"
	"encoding/hex"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func TestArchiveListHashReadEntryAndIgnoreCase(t *testing.T) {
	wd := t.TempDir()
	zp := filepath.Join(wd, "a.zip")
	f, err := os.Create(zp)
	if err != nil {
		t.Fatal(err)
	}
	zw := zip.NewWriter(f)
	for _, e := range [][2]string{{"dir/Manifest.json", "hello"}, {"dir/b.txt", "world"}, {"Two.txt", "1"}, {"two.txt", "2"}} {
		w, err := zw.Create(e[0])
		if err != nil {
			t.Fatal(err)
		}
		if _, err := w.Write([]byte(e[1])); err != nil {
			t.Fatal(err)
		}
	}
	if err := zw.Close(); err != nil {
		t.Fatal(err)
	}
	if err := f.Close(); err != nil {
		t.Fatal(err)
	}
	sum := sha256.Sum256([]byte("hello"))

	check := func(args []string, code int, wants ...string) {
		t.Helper()
		out, got := run(t, wd, append(args, "--json", "nohist")...)
		if got != code {
			t.Errorf("%v: exit %d, want %d\n%s", args, got, code, out)
		}
		for _, w := range wants {
			if !strings.Contains(out, w) {
				t.Errorf("%v: answer lacks %s\n%s", args, w, out)
			}
		}
	}
	check([]string{"archive", "list", zp, "--hash", "--read-entry", "DIR/manifest.JSON", "--ignore-case"}, 0,
		`"sha256":"`+hex.EncodeToString(sum[:])+`"`, `"text":"hello"`, `"filesRead":1`, `"hashedEntries":4`)
	check([]string{"archive", "list", zp, "--read-entry", "*.txt", "--read-entry", "nope"}, 11,
		`"text":"world"`, `"reason":"entry-missing"`, `"filesRead":3`, `"filesFailed":1`)
	check([]string{"archive", "list", zp, "--read-entry", "TWO.TXT", "--ignore-case"}, 10, `"reason":"ambiguous"`)
	check([]string{"archive", "list", zp, "--ignore-case"}, 10, `"reason":"bad-argument"`)
	check([]string{"archive", "extract", zp, "--entry", "DIR/B.TXT", "--ignore-case", "--text"}, 0, `"text":"world"`)
	check([]string{"archive", "extract", zp, "to", filepath.Join(wd, "x"), "--entry", "DIR", "--ignore-case"}, 0, `"writtenFiles":2`)
	check([]string{"archive", "extract", zp, "--entry", "DIR/B.TXT", "--text"}, 11, `"reason":"entry-missing"`)
	check([]string{"archive", "extract", filepath.Join(wd, "none.zip"), "--entry", "b.txt", "--text"}, 11, `"reason":"archive-missing"`)
}
