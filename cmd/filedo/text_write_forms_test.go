//go:build windows

package main

import (
	"encoding/base64"
	"os"
	"testing"
)

// FILEDO-1158, FILEDO-1166.
func TestWriteTextForms(t *testing.T) {
	wd := manyIsolate(t)
	t.Chdir(wd)
	write := func(want int, args ...string) map[string]interface{} {
		t.Helper()
		ans, code := manyDispatch(t, append([]string{"write-text"}, args...)...)
		if code != want {
			t.Fatalf("%v: exit %d, want %d: %+v", args, code, want, ans)
		}
		return ans.Data
	}
	holds := func(name, want string) {
		t.Helper()
		if got, err := os.ReadFile(name); err != nil || string(got) != want {
			t.Errorf("%s holds %q (%v), want %q", name, got, err, want)
		}
	}
	b64 := func(s string) string { return base64.StdEncoding.EncodeToString([]byte(s)) }

	if d := write(0, "log", "--text", "one\n", "--append"); d["created"] != true || d["appended"] != false {
		t.Errorf("append to nothing: %v", d)
	}
	if d := write(0, "log", "--text", "дв\n", "--append"); d["created"] != false || d["appended"] != true || d["sizeBytes"] != float64(9) {
		t.Errorf("append: %v", d)
	}
	holds("log", "one\nдв\n")

	write(0, "w", "--text", "Привет", "--encoding", "windows-1251")
	holds("w", "\xcf\xf0\xe8\xe2\xe5\xf2")
	write(10, "w2", "--text", "漢", "--encoding", "windows-1251")
	write(0, "u16", "--text", "a", "--encoding", "utf-16le", "--bom")
	write(0, "u16", "--text", "b", "--encoding", "utf-16le", "--bom", "--append")
	holds("u16", "\xff\xfea\x00b\x00")
	write(10, "u16", "--text", "c", "--append")
	write(0, "bom", "--text", "x", "--bom")
	holds("bom", "\xef\xbb\xbfx")

	write(0, "raw", "--text", b64("\x00\x01\xfe\xff12345"), "--base64")
	holds("raw", "\x00\x01\xfe\xff12345")
	write(10, "raw2", "--text", "not base64!", "--base64")
	write(0, "raw", "--at", "1", "--text", b64("\xaa"), "--base64", "--replace")
	write(0, "raw", "--at", "-2", "--text", "ZZZ", "--replace")
	holds("raw", "\x00\xaa\xfe\xff123ZZZ")
	if d := write(0, "raw", "--at", "4", "--text", "", "--truncate", "--replace"); d["sizeBytes"] != float64(4) {
		t.Errorf("cut: %v", d)
	}
	holds("raw", "\x00\xaa\xfe\xff")
	write(10, "raw", "--at", "5", "--text", "x", "--replace")
	write(10, "raw", "--at", "0", "--text", "x")
	write(11, "none", "--at", "0", "--text", "x", "--replace")
	holds("raw", "\x00\xaa\xfe\xff")

	write(0, "raw:Zone.Identifier", "--text", "[ZoneTransfer]")
	write(10, "raw:Zone.Identifier", "--text", "again")
	write(0, "raw:Zone.Identifier", "--text", "new", "--replace")
	holds("raw:Zone.Identifier", "new")
	holds("raw", "\x00\xaa\xfe\xff")
	write(11, "absent:s", "--text", "x")
	write(10, "raw:a:b", "--text", "x")
	if _, err := os.Stat("absent"); err == nil {
		t.Error("a stream made its file")
	}

	for _, args := range [][]string{{"--append", "--replace"}, {"--append", "--at", "1"}, {"--truncate"}, {"--base64", "--bom"},
		{"--encoding", "cp866", "--bom"}, {"--encoding", "nope"}, {"--at", "-0", "--replace"}} {
		write(10, append([]string{"raw", "--text", "x"}, args...)...)
	}
}
