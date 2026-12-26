//go:build windows

package main

import (
	"os"
	"path/filepath"
	"reflect"
	"testing"
)

// FILEDO-1134: C1 controls and NUL characters are reported with their lines.
func TestTextInfo_C1AndNULCounts(t *testing.T) {
	c1, _, err := analyzeTextBytes("a.txt", []byte("one\r\ntwo\u0085\u0080\n\u009f\n"), "")
	if err != nil {
		t.Fatal(err)
	}
	if !c1.HasBroken || c1.Broken.C1Count != 3 || !reflect.DeepEqual(c1.Broken.C1Lines, []int{2, 3}) || c1.Broken.ControlCharCount != 0 {
		t.Fatalf("C1: %+v", c1.Broken)
	}

	nul, _, err := analyzeTextBytes("a.txt", []byte("one\r\ntw\x00o\rthree\x00\n"), "")
	if err != nil {
		t.Fatal(err)
	}
	if !nul.Binary || nul.HasBroken || nul.Broken.NulCount != 2 || !reflect.DeepEqual(nul.Broken.NulLines, []int{2, 3}) {
		t.Fatalf("NUL in 8-bit text: %+v", nul)
	}

	u16, _, err := analyzeTextBytes("a.txt", []byte{0xFF, 0xFE, 'a', 0, '\n', 0, 0, 0}, "")
	if err != nil {
		t.Fatal(err)
	}
	if u16.Binary || u16.Broken.NulCount != 1 || u16.Broken.ControlCharCount != 1 || u16.Broken.Total() != 1 {
		t.Fatalf("NUL in UTF-16: %+v", u16)
	}

	// A NUL inside the head probe, and one past it.
	late := []byte("x\n")
	for len(late) < binaryHeadProbeBytes {
		late = append(late, 'x')
	}
	late = append(late, 0)
	for name, data := range map[string][]byte{"late.txt": late, "early.txt": {'a', 0}} {
		p := filepath.Join(t.TempDir(), name)
		if err := os.WriteFile(p, data, 0o644); err != nil {
			t.Fatal(err)
		}
		res, err := inspectTextFile(p, int64(len(data)), "", true)
		if err != nil {
			t.Fatal(err)
		}
		if !res.Binary || res.Broken.NulCount != 1 {
			t.Fatalf("%s: %+v", name, res)
		}
		ans, raw, code := runJSONDispatch(t, "text-info", p, "--json")
		if code != 0 || ans.Numbers["binaryFiles"] != float64(1) {
			t.Fatalf("%s: code=%d %s", name, code, raw)
		}
	}
}
