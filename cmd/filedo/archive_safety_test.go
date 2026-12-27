//go:build windows

package main

import (
	"archive/zip"
	"bytes"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"filedo/statedir"
)

// writeHostileZip holds one plain file, one Unix symlink, one encrypted-flag
// entry and one entry that expands far more than 10 times.
func writeHostileZip(t *testing.T, path string) {
	t.Helper()
	var buf bytes.Buffer
	w := zip.NewWriter(&buf)
	add := func(h *zip.FileHeader, content string) {
		e, err := w.CreateHeader(h)
		if err != nil {
			t.Fatal(err)
		}
		if _, err := e.Write([]byte(content)); err != nil {
			t.Fatal(err)
		}
	}
	add(&zip.FileHeader{Name: "plain.txt", Method: zip.Store}, "plain")
	add(&zip.FileHeader{Name: "link", Method: zip.Store, CreatorVersion: 3 << 8, ExternalAttrs: 0xA1FF0000}, "plain.txt")
	add(&zip.FileHeader{Name: "secret.bin", Method: zip.Store, Flags: 1}, "xxxx")
	add(&zip.FileHeader{Name: "bomb.txt", Method: zip.Deflate}, strings.Repeat("a", 100000))
	if err := w.Close(); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(path, buf.Bytes(), 0o644); err != nil {
		t.Fatal(err)
	}
}

func TestArchiveListSecurityFields(t *testing.T) {
	t.Setenv(statedir.EnvOverride, t.TempDir())
	z := filepath.Join(t.TempDir(), "h.zip")
	writeHostileZip(t, z)
	ans, raw, code := runJSONDispatch(t, "archive", "list", z, "--json")
	rows, _ := ans.Data["entries"].([]interface{})
	if code != 0 || len(rows) != 4 {
		t.Fatalf("code=%d raw=%s", code, raw)
	}
	for i, want := range []struct{ link, encrypted bool }{{}, {link: true}, {encrypted: true}, {}} {
		row := rows[i].(map[string]interface{})
		if row["isLink"] != want.link || row["encrypted"] != want.encrypted || row["split"] != false {
			t.Errorf("row %d = %v", i, row)
		}
	}
	if got := rows[1].(map[string]interface{})["externalAttributes"]; got != float64(0xA1FF0000) {
		t.Errorf("externalAttributes = %v", got)
	}
}

func TestArchiveExtractSafetyFlagsWriteNothing(t *testing.T) {
	t.Setenv(statedir.EnvOverride, t.TempDir())
	root := t.TempDir()
	z := filepath.Join(root, "h.zip")
	writeHostileZip(t, z)
	dest := filepath.Join(root, "out")
	one := filepath.Join(root, "one.bin")
	for _, c := range []struct {
		args []string
		code string
	}{
		{[]string{"to", dest, "--reject-links"}, reasonLinkEntry},
		{[]string{"to", dest, "--max-ratio", "10"}, reasonRatioExceeded},
		{[]string{"to", dest, "--reject-links", "--dry-run"}, reasonLinkEntry},
		{[]string{"--entry", "link", "--out", one, "--reject-links"}, reasonLinkEntry},
		{[]string{"--entry", "bomb.txt", "--out", one, "--max-ratio=10"}, reasonRatioExceeded},
	} {
		args := append([]string{"archive", "extract", z}, c.args...)
		ans, raw, code := runJSONDispatch(t, append(args, "--json")...)
		if code != 12 || !strings.Contains(raw, `"reasonCode":"`+c.code+`"`) || ans.Numbers["refusedEntries"] != float64(1) {
			t.Errorf("%v: code=%d raw=%s", c.args, code, raw)
		}
		for _, p := range []string{dest, one} {
			if _, err := os.Lstat(p); !os.IsNotExist(err) {
				t.Fatalf("%v wrote %s", c.args, p)
			}
		}
	}
	// What the flags do not name is extracted as before.
	_, raw, code := runJSONDispatch(t, "archive", "extract", z, "to", dest, "--entry", "plain.txt", "--reject-links", "--max-ratio", "10", "--json")
	if code != 0 {
		t.Fatalf("code=%d raw=%s", code, raw)
	}
}

func TestArchiveSafetyParsingAndRules(t *testing.T) {
	for _, bad := range [][]string{
		{"list", "a.zip", "--reject-links"},
		{"extract", "a.zip", "to", "d", "--max-ratio", "0"},
		{"extract", "a.zip", "--entry", "x", "--text", "--reject-links"},
	} {
		if _, err := parseArchiveEntryArgs(bad); err == nil {
			t.Errorf("%v was accepted", bad)
		}
	}
	for _, c := range []struct {
		u, p uint64
		want bool
	}{{100, 10, false}, {101, 10, true}, {1, 0, true}, {0, 0, false}, {1<<64 - 1, 1, true}} {
		if got := ratioExceeds(c.u, c.p, 10); got != c.want {
			t.Errorf("ratioExceeds(%d, %d) = %v", c.u, c.p, got)
		}
	}
	z := filepath.Join(t.TempDir(), "split.zip")
	end := make([]byte, 22)
	copy(end, "PK\x05\x06")
	end[4], end[6] = 1, 1
	if err := os.WriteFile(z, end, 0o644); err != nil {
		t.Fatal(err)
	}
	if !zipIsSplit(z) {
		t.Error("a second volume was not seen as split")
	}
	// FILEDO-1620 point 3: nohist beside pe: is not a second password.
	o, err := parseFdsecArgs([]string{"pe:VAR", "nohist"}, "verify")
	if err != nil || o.credVal != "VAR" {
		t.Errorf("verify pe:VAR nohist: %+v %v", o, err)
	}
}
