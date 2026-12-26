package structdata

import (
	"errors"
	"testing"
)

func TestDetectFormat(t *testing.T) {
	want := map[string]Format{"a.JSON": FormatJSON, "a.jsonl": FormatJSONL, "a.ndjson": FormatJSONL, "a.CSV": FormatCSV}
	for _, e := range []string{"xml", "xaml", "wxs", "wxl", "config", "csproj", "vbproj", "svg", "plist"} {
		want["a."+e] = FormatXML
	}
	for _, e := range []string{"ini", "cfg", "conf", "inf"} {
		want["a."+e] = FormatINI
	}
	for path, f := range want {
		if got, err := DetectFormat(path, ""); err != nil || got != f {
			t.Errorf("%s: %v %v", path, got, err)
		}
	}
	if got, err := DetectFormat("a.txt", "INI"); err != nil || got != FormatINI {
		t.Errorf("explicit: %v %v", got, err)
	}
	for _, c := range [][2]string{{"a.txt", ""}, {"a.json", "tsv"}} {
		if _, err := DetectFormat(c[0], c[1]); !errors.Is(err, ErrUnknownFormat) {
			t.Errorf("%v: %v", c, err)
		}
	}
}

func TestCheckContent(t *testing.T) {
	if !errors.Is(CheckContent("a.json", nil), ErrEmptyFile) {
		t.Error("empty file passed")
	}
	var bin *BinaryError
	for _, c := range []struct {
		path string
		raw  []byte
	}{{"a.png", []byte("x")}, {"a.json", []byte("{\x00}")}, {"a.ini", []byte("\x01\x02abc")}} {
		if !errors.As(CheckContent(c.path, c.raw), &bin) {
			t.Errorf("%s %q passed", c.path, c.raw)
		}
	}
	if err := CheckContent("a.ini", []byte{0xFF, 0xFE, 'a', 0}); err != nil {
		t.Error(err)
	}
}
