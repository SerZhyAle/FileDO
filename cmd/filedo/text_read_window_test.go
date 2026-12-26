//go:build windows

package main

import (
	"encoding/base64"
	"fmt"
	"os"
	"strings"
	"testing"
)

// FILEDO-1170, FILEDO-1171, FILEDO-1220.
func TestReadTextWindowAndExactForms(t *testing.T) {
	wd := manyIsolate(t)
	t.Chdir(wd)
	const mixed = "a\r\nb\nc\rd\r\n"
	manyWrite(t, "mixed.txt", "\ufeff"+mixed)
	manyWrite(t, "log.txt", "первая\nвторая\nthird\n") // 13 + 13 + 6 bytes
	manyWrite(t, "bin.dat", "\x00\x01\xff\xfe\x00z")
	manyWrite(t, "big.txt", strings.Repeat("0123456789abcde\n", 200000)) // 3.2 MB, over the default answer
	manyWrite(t, "empty.txt", "")

	ask := func(args ...string) map[string]interface{} {
		t.Helper()
		ans, code := manyDispatch(t, append([]string{"read-text"}, args...)...)
		if code != 0 {
			t.Fatalf("%v: exit %d: %+v", args, code, ans)
		}
		return ans.Data
	}
	is := func(d map[string]interface{}, key string, want interface{}) {
		t.Helper()
		if d[key] != want {
			t.Errorf("%s is %#v, want %#v", key, d[key], want)
		}
	}

	is(ask("mixed.txt"), "text", "a\nb\nc\nd")
	is(ask("mixed.txt", "--keep-eol"), "text", mixed)
	is(ask("mixed.txt", "--keep-eol", "--lines", "2-3"), "text", "b\nc\r")
	is(ask("mixed.txt", "--keep-eol", "--tail", "1"), "text", "d\r\n")
	is(ask("empty.txt", "--keep-eol"), "text", "")
	d := ask("mixed.txt", "--only", "text")
	if _, there := d["lines"]; there || d["text"] != "a\nb\nc\nd" {
		t.Errorf("--only text: %v", d)
	}
	d = ask("mixed.txt", "--only", "lines")
	if _, there := d["text"]; there || len(d["lines"].([]interface{})) != 4 {
		t.Errorf("--only lines: %v", d)
	}

	// Exact bytes, a text or not.
	for _, name := range []string{"mixed.txt", "bin.dat", "empty.txt"} {
		want, _ := os.ReadFile(name)
		d = ask(name, "--base64")
		got, err := base64.StdEncoding.DecodeString(d["base64"].(string))
		if err != nil || string(got) != string(want) || d["endOfFile"] != true {
			t.Errorf("%s: %q (%v), want %q: %v", name, got, err, want, d)
		}
	}
	d = ask("bin.dat", "--base64", "--offset", "2", "--length", "2")
	is(d, "base64", base64.StdEncoding.EncodeToString([]byte("\xff\xfe")))
	is(d, "nextOffset", float64(4))

	// A window begins and ends at whole characters, and two of them join up.
	first := ask("log.txt", "--offset", "0", "--length", "4", "--keep-eol")
	is(first, "text", "пе")
	d = ask("log.txt", "--offset", "1", "--length", "4", "--keep-eol")
	is(d, "text", "е")
	is(d, "offset", float64(2))
	is(d, "nextOffset", float64(4))
	d = ask("log.txt", "--offset", "-6")
	is(d, "text", "third")
	is(d, "endOfFile", true)
	is(ask("log.txt", "--offset=-1KB", "--tail", "1"), "text", "third")
	d = ask("log.txt", "--offset", "32")
	is(d, "text", "")
	is(d, "nextOffset", float64(32))

	is(ask("big.txt", "--offset", "3199984"), "text", "0123456789abcde")
	if _, code := manyDispatch(t, "read-text", "big.txt", "--offset", "0"); code != 10 {
		t.Errorf("a window over the limit: exit %d, want 10", code)
	}

	// Somebody writes the file and keeps it open.
	w, err := os.OpenFile("log.txt", os.O_APPEND|os.O_WRONLY, 0)
	if err != nil {
		t.Fatal(err)
	}
	defer w.Close()
	_, _ = w.WriteString("more\n")
	is(ask("log.txt", "--offset", "32"), "text", "more")

	for _, args := range [][]string{
		{"--base64", "--keep-eol"}, {"--base64", "--head", "1"}, {"--offset", "1", "--lines", "1"}, {"--only", "both"},
		{"--offset", "x"}, {"--length", "0"}, {"--length", "-5"}, {"--only", "lines", "--keep-eol"},
	} {
		if _, code := manyDispatch(t, append([]string{"read-text", "log.txt"}, args...)...); code != 10 {
			t.Errorf("%v: exit %d, want 10", args, code)
		}
	}
	d = ask("mixed.txt", "log.txt", "--only", "text", "--keep-eol")
	parts := d["parts"].([]interface{})
	is(parts[0].(map[string]interface{}), "text", mixed)
}

// A list file stands for any number of files (FILEDO-1244): one answer, the ranges are for each of them, wherever
// they are written.
func TestReadTextItemsFrom(t *testing.T) {
	wd := manyIsolate(t)
	t.Chdir(wd)
	const files = 1500 // their names do not fit on a command line
	var list strings.Builder
	for i := range files {
		name := fmt.Sprintf("a rather long name of a file for the list %04d.txt", i)
		manyWrite(t, name, fmt.Sprintf("%d\nsecond\nthird\n", i))
		fmt.Fprintln(&list, name)
	}
	manyWrite(t, "list.lst", list.String())
	for _, args := range [][]string{
		{"--items-from", "list.lst", "--lines", "1-2"}, {"--lines", "1-2", "--items-from=list.lst"}, {"--items-from", "list.lst", "--head", "2"},
	} {
		ans, code := manyDispatch(t, append([]string{"read-text"}, args...)...)
		parts, _ := ans.Data["parts"].([]interface{})
		if code != 0 || len(parts) != files {
			t.Fatalf("%v: exit %d, %d parts", args, code, len(parts))
		}
		for i, p := range parts {
			if got := p.(map[string]interface{})["text"]; got != fmt.Sprintf("%d\nsecond", i) {
				t.Fatalf("%v: part %d is %q", args, i, got)
			}
		}
	}
	// A missing file is reported for itself, the others are read.
	manyWrite(t, "list.lst", "nothing here.txt\n"+strings.SplitN(list.String(), "\n", 2)[0]+"\n")
	if ans, code := manyDispatch(t, "read-text", "--items-from", "list.lst"); code != 11 || len(ans.Data["parts"].([]interface{})) != 2 {
		t.Fatalf("exit %d: %+v", code, ans)
	}
}
