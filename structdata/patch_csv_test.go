package structdata

import (
	"bytes"
	"encoding/binary"
	"os"
	"path/filepath"
	"testing"
	"unicode/utf16"

	"golang.org/x/text/encoding/charmap"
)

func TestPatchCSVKeepsUntouchedBytes(t *testing.T) {
	utf16le := func(s string) []byte {
		out := []byte{0xFF, 0xFE}
		for _, u := range utf16.Encode([]rune(s)) {
			out = binary.LittleEndian.AppendUint16(out, u)
		}
		return out
	}
	cp1251 := func(s string) []byte {
		out, err := charmap.Windows1251.NewEncoder().Bytes([]byte(s))
		if err != nil {
			t.Fatal(err)
		}
		return out
	}
	utf8b := func(s string) []byte { return []byte(s) }
	set := func(path, value string) PatchOp { return PatchOp{Kind: "set", Path: path, Value: value} }
	del := func(path string) PatchOp { return PatchOp{Kind: "delete", Path: path} }

	for _, tc := range []struct {
		name, encoding, in, want string
		enc                      func(string) []byte
		ops                      []PatchOp
	}{
		{"utf-8 BOM, quoted stays quoted", "",
			"\uFEFFid,name\r\n1,\"a\"\r\n2,b\r\n", "\uFEFFid,name\r\n1,\"x \"\"y\"\"\"\r\n2,b\r\n",
			utf8b, []PatchOp{set("[0].name", `x "y"`)}},
		{"utf-16le", "",
			"id,name\r\n1,a\r\n2,b\r\n", "id,name\r\n1,a\r\n",
			utf16le, []PatchOp{del("[1]")}},
		{"windows-1251", "windows-1251",
			"код;имя\n1;Юг\n2;б\n", "код;имя\n1;Север\n2;б\n",
			cp1251, []PatchOp{set("[0].имя", "Север")}},
		{"CRLF with LF inside a quoted field", "",
			"a,b\r\n\"l1\nl2\",2\r\n3,4\r\n", "a,b\r\n\"l1\nl2\",\"n1\nn2\"\r\n3,4\r\n",
			utf8b, []PatchOp{set("[0][1]", "n1\nn2")}},
		{"semicolon, quoting only when needed", "",
			"a;b;c\n1;2;3\n4;5;6\n", "a;b;c\n1;\"x;y\";3\n4;x,y;\" z\"\n",
			utf8b, []PatchOp{set("[0].b", "x;y"), set("[1].b", "x,y"), set("[1].c", " z")}},
		{"no trailing newline, set", "",
			"a,b\n1,2\n3,\"4\"", "a,b\n1,2\n3,\"9\"",
			utf8b, []PatchOp{set("[1].b", "9")}},
		{"no trailing newline, delete last", "",
			"a,b\n1,2\n3,4", "a,b\n1,2\n",
			utf8b, []PatchOp{del("[1]")}},
		{"blank lines and ragged records", "",
			"a,b\n\n1\n\n3,4,5\n\n", "a,b\n\n7\n\n\n",
			utf8b, []PatchOp{set("[0][0]", "7"), del("[1]")}},
		{"empty only field", "",
			"a\nx\n", "a\n\"\"\n",
			utf8b, []PatchOp{set("[0].a", "")}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			path := filepath.Join(t.TempDir(), "t.csv")
			if err := os.WriteFile(path, tc.enc(tc.in), 0o644); err != nil {
				t.Fatal(err)
			}
			plan, err := PlanPatch(path, "", tc.encoding, tc.ops)
			if err != nil {
				t.Fatal(err)
			}
			if want := tc.enc(tc.want); !bytes.Equal(plan.NewContent, want) {
				t.Fatalf("got:\n%q\nwant:\n%q", plan.NewContent, want)
			}
		})
	}
}

func TestPatchCSVRefusals(t *testing.T) {
	path := filepath.Join(t.TempDir(), "t.csv")
	if err := os.WriteFile(path, []byte("a,b\n1,2\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	for _, op := range []PatchOp{
		{Kind: "delete", Path: "[0].a"},
		{Kind: "set", Path: "[0]", Value: "x"},
		{Kind: "set", Path: "[5].a", Value: "x"},
		{Kind: "set", Path: "[0].zz", Value: "x"},
		{Kind: "set", Path: "a", Value: "x"},
	} {
		if _, err := PlanPatch(path, "", "", []PatchOp{op}); err == nil {
			t.Errorf("%s %s: no error", op.Kind, op.Path)
		}
	}
	if _, err := PlanPatchWithOptions(path, "", "", []PatchOp{{Kind: "set", Path: "[0].c", Value: "x"}}, PatchOptions{Create: true}); err == nil {
		t.Error("create: no error")
	}
}
