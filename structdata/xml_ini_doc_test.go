package structdata

import (
	"errors"
	"reflect"
	"testing"
)

func TestXMLDocument(t *testing.T) {
	src := "<?xml version=\"1.0\" encoding=\"utf-16\"?>\r\n<!-- c -->\r\n<p:root xmlns:p=\"u\" id='7'>\r\n\t<item name=\"a\">x &amp; y</item>\r\n\t<item name=\"b\"><![CDATA[<z>]]></item>\r\n\t<empty/>\r\n</p:root>\r\n"
	doc, err := ParseXML(src)
	if err != nil {
		t.Fatal(err)
	}
	if doc.String() != src || doc.Indent != "\t" {
		t.Errorf("not lossless: %q", doc.String())
	}
	for path, want := range map[string]string{
		"@id": "7", "root.@id": "7", "p:root.@id": "7", "item": "x & y", "item[1].#text": "<z>",
		"item[0].@name": "a", "root.item[1].@name": "b", "[1].@name": "b", "empty": "",
	} {
		if v, err := GetXML(doc, path); err != nil || v.Value != want {
			t.Errorf("%s: %q %v", path, v.Value, err)
		}
	}
	var miss *MissingKeyError
	if _, err := GetXML(doc, "nope"); !errors.As(err, &miss) || !reflect.DeepEqual(miss.Available, []string{"item", "empty", "@xmlns:p", "@id"}) {
		t.Errorf("%v", err)
	}
	if _, err := GetXML(doc, "item[2]"); !errors.As(err, &miss) {
		t.Errorf("%v", err)
	}
}

func TestXMLSyntaxError(t *testing.T) {
	var syn *SyntaxError
	if err := ValidateXML("<a>\n<b>\n</a>"); !errors.As(err, &syn) || syn.Line != 3 {
		t.Errorf("%v", err)
	}
	for _, bad := range []string{"", "<a>", "<a/><b/>", "x<a/>", `<a k="1" k="2"/>`, "<a>&nope;</a>"} {
		if ValidateXML(bad) == nil {
			t.Errorf("%q passed", bad)
		}
	}
}

func TestINIDocument(t *testing.T) {
	src := "; top\r\nroot = 1\n\n[Main] ; note\r\n  Name :  a=b \r\nName=second\r\n# c\r\nbare.sys\r\n[a.b]\r\nk="
	doc, err := ParseINI(src)
	if err != nil {
		t.Fatal(err)
	}
	if doc.String() != src {
		t.Errorf("not lossless: %q", doc.String())
	}
	for path, want := range map[string]string{"root": "1", "main.name": "a=b", "Main.Name[1]": "second", "Main[\"bare.sys\"]": "", `"a.b".k`: ""} {
		if v, err := GetINI(doc, path); err != nil || v.Line == nil || v.Line.Value != want {
			t.Errorf("%s: %+v %v", path, v.Line, err)
		}
	}
	if v, err := GetINI(doc, "Main"); err != nil || len(v.Pairs) != 3 {
		t.Errorf("section: %+v %v", v, err)
	}
	var miss *MissingKeyError
	if _, err := GetINI(doc, "Main.nope"); !errors.As(err, &miss) || !reflect.DeepEqual(miss.Available, []string{"Name", "bare.sys"}) {
		t.Errorf("%v", err)
	}
	if _, err := GetINI(doc, "nope.k"); !errors.As(err, &miss) || !reflect.DeepEqual(miss.Available, []string{"root", "Main", "a.b"}) {
		t.Errorf("%v", err)
	}
}

func TestINISyntaxError(t *testing.T) {
	var syn *SyntaxError
	if err := ValidateINI("a=1\r\n[open\r\n"); !errors.As(err, &syn) || syn.Line != 2 {
		t.Errorf("%v", err)
	}
	for _, bad := range []string{"[]", "=v", "[a] x"} {
		if ValidateINI(bad) == nil {
			t.Errorf("%q passed", bad)
		}
	}
}
