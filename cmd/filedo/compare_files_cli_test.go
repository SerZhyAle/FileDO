package main

import (
	"bytes"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func TestCompareTwoFiles(t *testing.T) {
	wd := t.TempDir()
	big := bytes.Repeat([]byte("0123456789abcdef"), 100_000)
	changed := append([]byte{}, big...)
	changed[len(changed)-1] = 'x'
	for name, b := range map[string][]byte{"a": big, "b": big, "c": changed, "d": big[:10], "empty": nil, "empty2": nil} {
		if err := os.WriteFile(filepath.Join(wd, name), b, 0o644); err != nil {
			t.Fatal(err)
		}
	}
	for _, c := range []struct {
		args string
		code int
		want string
	}{
		{"a b", 0, `"sameFiles":1`}, {"a c", 0, `"differentFiles":1`}, {"a d", 0, `"differentFiles":1`},
		{"a b --strict", 0, `"sameFiles":1`}, {"a c --strict", 1, `compare-differs`}, {"a c --by-hash", 0, `"differentFiles":1`},
		{"empty empty2 --strict", 0, `"sameFiles":1`}, {"a a", 0, `"sameFiles":1`},
		{"a b del source --yes", 10, "work on folders"}, {"a .", 10, "not a directory"}, {". a", 10, "not a directory"},
	} {
		out, code := run(t, wd, append(append([]string{"compare"}, strings.Fields(c.args)...), "--json")...)
		if code != c.code || !strings.Contains(out, c.want) {
			t.Errorf("compare %s: exit %d, want %d with %s\n%s", c.args, code, c.code, c.want, out)
		}
	}
	if _, err := os.Stat(filepath.Join(wd, "a")); err != nil {
		t.Error(err)
	}
}

func TestInfoTakesTheWordFirst(t *testing.T) {
	wd := t.TempDir()
	if err := os.WriteFile(filepath.Join(wd, "f.txt"), []byte("twelve bytes"), 0o644); err != nil {
		t.Fatal(err)
	}
	for _, line := range []string{"f.txt info --json", "info f.txt --json", "info --json f.txt nohist", "INFO f.txt --hash --json"} {
		out, code := run(t, wd, strings.Fields(line)...)
		if code != 0 || !strings.Contains(out, `"sizeBytes":12`) {
			t.Errorf("%s: exit %d\n%s", line, code, out)
		}
	}
	if out, code := run(t, wd, "info", "none.txt", "--json"); code != 11 {
		t.Errorf("a missing target: exit %d, want 11\n%s", code, out)
	}
	if out, code := run(t, wd, "info", "--json"); code != 10 {
		t.Errorf("no target: exit %d, want 10\n%s", code, out)
	}
	if err := os.Mkdir(filepath.Join(wd, "info"), 0o755); err != nil {
		t.Fatal(err)
	}
	if out, code := run(t, wd, "info", "--json"); code != 0 {
		t.Errorf("a folder called info: exit %d, want 0\n%s", code, out)
	}
}
