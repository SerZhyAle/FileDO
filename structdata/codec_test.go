package structdata

import (
	"bytes"
	"testing"
)

func TestCodecRoundTrip(t *testing.T) {
	for name, c := range map[string]struct {
		raw []byte
		enc string
	}{
		"utf8":       {[]byte("a\nб\n"), ""},
		"utf8 bom":   {[]byte("\xEF\xBB\xBFa\r\nb"), ""},
		"utf16le":    {[]byte{0xFF, 0xFE, 'a', 0, '\r', 0, '\n', 0, 0x3D, 0xD8, 0x00, 0xDE}, ""},
		"utf16be":    {[]byte{0xFE, 0xFF, 0, 'a', 0, '\r'}, ""},
		"cp1251":     {[]byte{0xEF, '=', 0xF0, '\r', '\n'}, "windows-1251"},
		"cp1252":     {[]byte{0xE9, '\n'}, "cp1252"},
		"latin1":     {[]byte{0xE9}, "latin1"},
		"mixed eols": {[]byte("a\r\nb\nc\r\n"), ""},
		"blank tail": {[]byte("a\n\n"), ""},
	} {
		text, meta, err := DecodeBytes(c.raw, c.enc)
		if err != nil {
			t.Fatalf("%s: %v", name, err)
		}
		out, err := EncodeBytes(text, meta)
		if err != nil || !bytes.Equal(out, c.raw) {
			t.Errorf("%s: %q -> %q %v (%+v)", name, c.raw, out, err, meta)
		}
	}
}

func TestCodecMetaAndRefusals(t *testing.T) {
	_, meta, _ := DecodeBytes([]byte("a\r\nb\nc\r\n"), "")
	if meta.EOL != "\r\n" || !meta.MixedEOL || !meta.TrailingNewline {
		t.Errorf("%+v", meta)
	}
	out, _ := EncodeBytes("x\ny", FileMeta{Encoding: "utf-8", EOL: "\r\n", TrailingNewline: true})
	if string(out) != "x\r\ny\r\n" {
		t.Errorf("%q", out)
	}
	for name, c := range map[string]struct {
		raw []byte
		enc string
	}{
		"invalid utf8":   {[]byte{0xEF, 'a'}, ""},
		"odd utf16":      {[]byte{0xFF, 0xFE, 'a'}, ""},
		"lone surrogate": {[]byte{0xFF, 0xFE, 0x3D, 0xD8}, ""},
		"utf32":          {[]byte{0xFF, 0xFE, 0, 0}, ""},
		"bom conflict":   {[]byte{0xEF, 0xBB, 0xBF}, "cp1251"},
		"undefined byte": {[]byte{0x81}, "cp1252"},
		"unknown name":   {[]byte("a"), "ebcdic"},
	} {
		if _, _, err := DecodeBytes(c.raw, c.enc); err == nil {
			t.Errorf("%s passed", name)
		}
	}
	if _, err := EncodeBytes("б", FileMeta{Encoding: "latin1"}); err == nil {
		t.Error("unrepresentable character passed")
	}
}
