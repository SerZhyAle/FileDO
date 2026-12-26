package structdata

import (
	"bytes"
	"errors"
	"os"
	"path/filepath"
	"reflect"
	"testing"
)

func TestPatchINILosslessCommentsDelimsAndEncodings(t *testing.T) {
	src := "; header comment\r\nglobal = old\r\n\r\n[Main] ; section note\r\n  Host :  127.0.0.1\r\n# inline comment line\r\nPort = 8080\r\nRemoveMe = yes\r\n\r\n[Other]\r\nKey=Keep\r\n"
	path := filepath.Join(t.TempDir(), "app.ini")
	if err := os.WriteFile(path, []byte(src), 0o644); err != nil {
		t.Fatal(err)
	}

	plan, err := PlanPatch(path, "", "", []PatchOp{
		{Kind: "set", Path: "global", Value: "new"},
		{Kind: "set", Path: "main.host", Value: "localhost"},
		{Kind: "delete", Path: "Main.RemoveMe"},
	})
	if err != nil {
		t.Fatal(err)
	}
	want := "; header comment\r\nglobal = new\r\n\r\n[Main] ; section note\r\n  Host :  localhost\r\n# inline comment line\r\nPort = 8080\r\n\r\n[Other]\r\nKey=Keep\r\n"
	if string(plan.NewContent) != want {
		t.Fatalf("got:\n%q\nwant:\n%q", plan.NewContent, want)
	}

	// Missing key returns MissingKeyError listing existing keys.
	var miss *MissingKeyError
	if _, err := PlanPatch(path, "", "", []PatchOp{{Kind: "set", Path: "Main.NoKey", Value: "1"}}); !errors.As(err, &miss) || !reflect.DeepEqual(miss.Available, []string{"Host", "Port", "RemoveMe"}) {
		t.Fatalf("missing ini key: got %v", err)
	}

	// Create mode adds key inside existing section using section delimiter, refuses missing section.
	if _, err := PlanPatchWithOptions(path, "", "", []PatchOp{{Kind: "set", Path: "Ghost.k", Value: "1"}}, PatchOptions{Create: true}); !errors.As(err, &miss) || miss.Segment != "Ghost" {
		t.Fatalf("missing ini section in create mode: got %v", err)
	}
	createPlan, err := PlanPatchWithOptions(path, "", "", []PatchOp{{Kind: "set", Path: "Other.Added", Value: "ok"}}, PatchOptions{Create: true})
	if err != nil {
		t.Fatal(err)
	}
	wantCreate := src + "Added=ok\r\n"
	if string(createPlan.NewContent) != wantCreate {
		t.Fatalf("ini create got:\n%q\nwant:\n%q", createPlan.NewContent, wantCreate)
	}

	// UTF-8 BOM, UTF-16 LE, and Windows-1251 round-trip cleanly.
	for name, tc := range map[string]struct {
		meta FileMeta
		enc  string
	}{
		"utf8 bom":     {FileMeta{Encoding: "utf-8", BOM: true, EOL: "\r\n", TrailingNewline: true}, ""},
		"utf16le":      {FileMeta{Encoding: "utf-16le", BOM: true, EOL: "\r\n", TrailingNewline: true}, ""},
		"windows-1251": {FileMeta{Encoding: "windows-1251", EOL: "\n", TrailingNewline: false}, "windows-1251"},
	} {
		t.Run(name, func(t *testing.T) {
			raw, err := EncodeBytes("[S]\nname=старый\nother=без змін\n", tc.meta)
			if err != nil {
				t.Fatal(err)
			}
			wantBytes, err := EncodeBytes("[S]\nname=новый\nother=без змін\n", tc.meta)
			if err != nil {
				t.Fatal(err)
			}
			p := filepath.Join(t.TempDir(), "enc.ini")
			if err := os.WriteFile(p, raw, 0o644); err != nil {
				t.Fatal(err)
			}
			pl, err := PlanPatch(p, FormatINI, tc.enc, []PatchOp{{Kind: "set", Path: "S.name", Value: "новый"}})
			if err != nil {
				t.Fatal(err)
			}
			if !bytes.Equal(pl.NewContent, wantBytes) {
				t.Fatalf("got %q, want %q", pl.NewContent, wantBytes)
			}
		})
	}
}

func TestPatchXMLPreservesDeclarationCommentsPIsAndAttrs(t *testing.T) {
	src := "<?xml version=\"1.0\" encoding=\"utf-8\"?>\r\n<?custom target=\"x\"?>\r\n<!-- top comment -->\r\n<root id='1' keep=\"a&amp;b\">\r\n\t<item name=\"first\">old &amp; val</item>\r\n\t<item name=\"second\">two</item>\r\n\t<drop/>\r\n</root>\r\n"
	path := filepath.Join(t.TempDir(), "data.xml")
	if err := os.WriteFile(path, []byte(src), 0o644); err != nil {
		t.Fatal(err)
	}

	plan, err := PlanPatch(path, "", "", []PatchOp{
		{Kind: "set", Path: "@id", Value: "2'3"},
		{Kind: "set", Path: "item[0]", Value: "new <val>"},
		{Kind: "set", Path: "item[1].@name", Value: "2nd"},
		{Kind: "delete", Path: "drop"},
	})
	if err != nil {
		t.Fatal(err)
	}
	want := "<?xml version=\"1.0\" encoding=\"utf-8\"?>\r\n<?custom target=\"x\"?>\r\n<!-- top comment -->\r\n<root id='2&apos;3' keep=\"a&amp;b\">\r\n\t<item name=\"first\">new &lt;val&gt;</item>\r\n\t<item name=\"2nd\">two</item>\r\n</root>\r\n"
	if string(plan.NewContent) != want {
		t.Fatalf("got:\n%q\nwant:\n%q", plan.NewContent, want)
	}

	// Missing attribute / child return MissingKeyError.
	var miss *MissingKeyError
	if _, err := PlanPatch(path, "", "", []PatchOp{{Kind: "set", Path: "@nope", Value: "1"}}); !errors.As(err, &miss) || !reflect.DeepEqual(miss.Available, []string{"item", "drop", "@id", "@keep"}) {
		t.Fatalf("missing xml attr: got %v", err)
	}

	// Create mode adds attribute and child element preserving indentation and EOL.
	createPlan, err := PlanPatchWithOptions(path, "", "", []PatchOp{
		{Kind: "set", Path: "item[0].@lang", Value: "uk"},
		{Kind: "set", Path: "added", Value: "hi"},
		{Kind: "delete", Path: "@keep"},
	}, PatchOptions{Create: true})
	if err != nil {
		t.Fatal(err)
	}
	wantCreate := "<?xml version=\"1.0\" encoding=\"utf-8\"?>\r\n<?custom target=\"x\"?>\r\n<!-- top comment -->\r\n<root id='1'>\r\n\t<item name=\"first\" lang=\"uk\">old &amp; val</item>\r\n\t<item name=\"second\">two</item>\r\n\t<drop/>\r\n\t<added>hi</added>\r\n</root>\r\n"
	if string(createPlan.NewContent) != wantCreate {
		t.Fatalf("xml create got:\n%q\nwant:\n%q", createPlan.NewContent, wantCreate)
	}

	// UTF-16 LE with BOM and Windows-1251 XML round-trip.
	for name, tc := range map[string]struct {
		decl string
		meta FileMeta
		enc  string
	}{
		"utf8 bom":     {"<?xml version=\"1.0\" encoding=\"utf-8\"?>", FileMeta{Encoding: "utf-8", BOM: true, EOL: "\n", TrailingNewline: true}, ""},
		"utf16le":      {"<?xml version=\"1.0\" encoding=\"utf-16\"?>", FileMeta{Encoding: "utf-16le", BOM: true, EOL: "\r\n", TrailingNewline: true}, ""},
		"windows-1251": {"<?xml version=\"1.0\" encoding=\"windows-1251\"?>", FileMeta{Encoding: "windows-1251", EOL: "\r\n", TrailingNewline: true}, "windows-1251"},
	} {
		t.Run(name, func(t *testing.T) {
			raw, err := EncodeBytes(tc.decl+"\n<cfg><msg>привет</msg></cfg>\n", tc.meta)
			if err != nil {
				t.Fatal(err)
			}
			wantBytes, err := EncodeBytes(tc.decl+"\n<cfg><msg>мир</msg></cfg>\n", tc.meta)
			if err != nil {
				t.Fatal(err)
			}
			p := filepath.Join(t.TempDir(), "enc.xml")
			if err := os.WriteFile(p, raw, 0o644); err != nil {
				t.Fatal(err)
			}
			pl, err := PlanPatch(p, FormatXML, tc.enc, []PatchOp{{Kind: "set", Path: "msg", Value: "мир"}})
			if err != nil {
				t.Fatal(err)
			}
			if !bytes.Equal(pl.NewContent, wantBytes) {
				t.Fatalf("got %q, want %q", pl.NewContent, wantBytes)
			}
		})
	}
}
