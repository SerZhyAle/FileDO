package structdata

import (
	"bytes"
	"errors"
	"os"
	"path/filepath"
	"reflect"
	"testing"
)

func TestPatchJSONPreservesOrderIndentBOMAndEOL(t *testing.T) {
	dir := t.TempDir()
	path := filepath.Join(dir, "config.json")
	orig := append([]byte{0xEF, 0xBB, 0xBF}, []byte("{\r\n\t\"z\": 1.50e+3,\r\n\t\"a\": \"x\\u0041\",\r\n\t\"items\": [\r\n\t\t\"first\",\r\n\t\t\"second\",\r\n\t\t\"third\"\r\n\t],\r\n\t\"drop\": true\r\n}\r\n")...)
	if err := os.WriteFile(path, orig, 0o644); err != nil {
		t.Fatal(err)
	}

	plan, err := PlanPatch(path, "", "", []PatchOp{
		{Kind: "set", Path: "a", Value: "42", ForceString: true},
		{Kind: "set", Path: "items[1]", Value: "updated"},
		{Kind: "delete", Path: "drop"},
	})
	if err != nil {
		t.Fatal(err)
	}
	want := append([]byte{0xEF, 0xBB, 0xBF}, []byte("{\r\n\t\"z\": 1.50e+3,\r\n\t\"a\": \"42\",\r\n\t\"items\": [\r\n\t\t\"first\",\r\n\t\t\"updated\",\r\n\t\t\"third\"\r\n\t]\r\n}\r\n")...)
	if !bytes.Equal(plan.NewContent, want) {
		t.Fatalf("got:\n%q\nwant:\n%q", plan.NewContent, want)
	}

	if err := ApplyPatch(path, plan, nil); err != nil {
		t.Fatal(err)
	}
	if got, _ := os.ReadFile(path); !bytes.Equal(got, want) {
		t.Fatalf("written bytes mismatch:\n%q\nwant:\n%q", got, want)
	}
}

func TestPatchJSONEncodingsAndTrailingNewline(t *testing.T) {
	for name, tc := range map[string]struct {
		raw  []byte
		enc  string
		want []byte
	}{
		"utf8 no trailing newline": {
			raw:  []byte("{\n  \"k\": 1,\n  \"name\": \"a\"\n}"),
			enc:  "",
			want: []byte("{\n  \"k\": 2,\n  \"name\": \"a\"\n}"),
		},
		"compact no spaces": {
			raw:  []byte(`{"z":1,"k":0,"a":3}`),
			enc:  "",
			want: []byte(`{"z":1,"k":2,"a":3}`),
		},
		"utf16le bom crlf": {
			raw: func() []byte {
				b, _ := EncodeBytes("{\r\n  \"k\": 1\r\n}\r\n", FileMeta{Encoding: "utf-16le", BOM: true, EOL: "\r\n", TrailingNewline: true})
				return b
			}(),
			enc: "",
			want: func() []byte {
				b, _ := EncodeBytes("{\r\n  \"k\": 2\r\n}\r\n", FileMeta{Encoding: "utf-16le", BOM: true, EOL: "\r\n", TrailingNewline: true})
				return b
			}(),
		},
		"windows-1251": {
			raw: func() []byte {
				b, _ := EncodeBytes("{\r\n  \"label\": \"привет\",\r\n  \"k\": 1\r\n}\r\n", FileMeta{Encoding: "windows-1251", EOL: "\r\n", TrailingNewline: true})
				return b
			}(),
			enc: "windows-1251",
			want: func() []byte {
				b, _ := EncodeBytes("{\r\n  \"label\": \"привет\",\r\n  \"k\": 2\r\n}\r\n", FileMeta{Encoding: "windows-1251", EOL: "\r\n", TrailingNewline: true})
				return b
			}(),
		},
	} {
		t.Run(name, func(t *testing.T) {
			path := filepath.Join(t.TempDir(), "data.json")
			if err := os.WriteFile(path, tc.raw, 0o644); err != nil {
				t.Fatal(err)
			}
			plan, err := PlanPatch(path, FormatJSON, tc.enc, []PatchOp{{Kind: "set", Path: "k", Value: "2"}})
			if err != nil {
				t.Fatal(err)
			}
			if !bytes.Equal(plan.NewContent, tc.want) {
				t.Fatalf("got %q, want %q", plan.NewContent, tc.want)
			}
		})
	}
}

func TestPatchJSONCreateModeAndMissingKeyErrors(t *testing.T) {
	path := filepath.Join(t.TempDir(), "cfg.json")
	orig := []byte("{\n  \"a\": 1,\n  \"nested\": {}\n}\n")
	if err := os.WriteFile(path, orig, 0o644); err != nil {
		t.Fatal(err)
	}

	// Default mode refuses missing key with MissingKeyError listing siblings.
	var miss *MissingKeyError
	if _, err := PlanPatch(path, "", "", []PatchOp{{Kind: "set", Path: "b", Value: "true"}}); !errors.As(err, &miss) || !reflect.DeepEqual(miss.Available, []string{"a", "nested"}) {
		t.Fatalf("missing key set: got %v", err)
	}
	if _, err := PlanPatch(path, "", "", []PatchOp{{Kind: "delete", Path: "nope"}}); !errors.As(err, &miss) || !reflect.DeepEqual(miss.Available, []string{"a", "nested"}) {
		t.Fatalf("missing key delete: got %v", err)
	}

	// Create mode still refuses missing parent.
	if _, err := PlanPatchWithOptions(path, "", "", []PatchOp{{Kind: "set", Path: "ghost.x", Value: "1"}}, PatchOptions{Create: true}); !errors.As(err, &miss) || miss.Segment != "ghost" || !reflect.DeepEqual(miss.Available, []string{"a", "nested"}) {
		t.Fatalf("missing parent in create mode: got %v", err)
	}

	// Create mode creates missing keys when parent exists, including inside an empty object.
	plan, err := PlanPatchWithOptions(path, "", "", []PatchOp{
		{Kind: "set", Path: "nested.enabled", Value: "true"},
		{Kind: "set", Path: "extra", Value: `{"x":10}`},
		{Kind: "set", Path: "extra.x", Value: "20"},
	}, PatchOptions{Create: true})
	if err != nil {
		t.Fatal(err)
	}
	want := "{\n  \"a\": 1,\n  \"nested\": {\n    \"enabled\": true\n  },\n  \"extra\": {\n    \"x\": 20\n  }\n}\n"
	if string(plan.NewContent) != want {
		t.Fatalf("got:\n%s\nwant:\n%s", plan.NewContent, want)
	}
}

func TestPatchJSONDeleteVariants(t *testing.T) {
	dir := t.TempDir()
	path := filepath.Join(dir, "del.json")
	if err := os.WriteFile(path, []byte("{\n  \"first\": 1,\n  \"dup\": \"a\",\n  \"mid\": 2,\n  \"dup\": \"b\",\n  \"last\": 3\n}\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	plan, err := PlanPatch(path, "", "", []PatchOp{
		{Kind: "delete", Path: "first"},
		{Kind: "delete", Path: "dup"},
	})
	if err != nil {
		t.Fatal(err)
	}
	want := "{\n  \"mid\": 2,\n  \"last\": 3\n}\n"
	if string(plan.NewContent) != want {
		t.Fatalf("got:\n%q\nwant:\n%q", plan.NewContent, want)
	}

	singlePath := filepath.Join(dir, "single.json")
	if err := os.WriteFile(singlePath, []byte("{\n  \"only\": 1\n}\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	sp, err := PlanPatch(singlePath, "", "", []PatchOp{{Kind: "delete", Path: "only"}})
	if err != nil {
		t.Fatal(err)
	}
	if string(sp.NewContent) != "{}\n" {
		t.Fatalf("single delete: got %q, want %q", sp.NewContent, "{}\n")
	}

	inlinePath := filepath.Join(dir, "inline.json")
	if err := os.WriteFile(inlinePath, []byte("{\n  \"pt\": {\"x\": 1, \"y\": 2}\n}\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	ip, err := PlanPatchWithOptions(inlinePath, "", "", []PatchOp{{Kind: "set", Path: "pt.z", Value: "3"}}, PatchOptions{Create: true})
	if err != nil {
		t.Fatal(err)
	}
	wantInline := "{\n  \"pt\": {\"x\": 1, \"y\": 2, \"z\": 3}\n}\n"
	if string(ip.NewContent) != wantInline {
		t.Fatalf("inline create: got %q, want %q", ip.NewContent, wantInline)
	}
}
