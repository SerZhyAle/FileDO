//go:build windows

package main

import (
	"archive/tar"
	"bytes"
	"compress/gzip"
	"crypto/sha256"
	"encoding/hex"
	"io"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func tarGzTestTree(t *testing.T) string {
	t.Helper()
	root := filepath.Join(t.TempDir(), "pkg")
	os.MkdirAll(filepath.Join(root, "bin"), 0o755)
	os.WriteFile(filepath.Join(root, "bin", "server"), []byte("ELF"), 0o644)
	os.WriteFile(filepath.Join(root, "install.sh"), []byte("#!/bin/sh\n"), 0o644)
	os.WriteFile(filepath.Join(root, "README.txt"), []byte("hi"), 0o644)
	return root
}

func tarGzCreate(t *testing.T, args ...string) error {
	t.Helper()
	o, err := parseTarGzArgs(args)
	if err != nil {
		return err
	}
	return runTarGzCreate(o)
}

func TestTarGzCreateModesMtimeDeterministic(t *testing.T) {
	root := tarGzTestTree(t)
	out := t.TempDir()
	a, b := filepath.Join(out, "a.tar.gz"), filepath.Join(out, "b.tar.gz")
	words := []string{"mode", "*.sh=0755", "mode", "bin/server=0755", "mtime", "2026-01-02T03:04:05Z"}
	if err := tarGzCreate(t, append([]string{root, "to", a}, words...)...); err != nil {
		t.Fatal(err)
	}
	if err := tarGzCreate(t, append([]string{root, "to", b}, words...)...); err != nil {
		t.Fatal(err)
	}
	ba, _ := os.ReadFile(a)
	bb, _ := os.ReadFile(b)
	if !bytes.Equal(ba, bb) {
		t.Fatal("two runs gave different bytes")
	}
	gz, err := gzip.NewReader(bytes.NewReader(ba))
	if err != nil {
		t.Fatal(err)
	}
	tr := tar.NewReader(gz)
	want := map[string]int64{"pkg/": 0o755, "pkg/bin/": 0o755, "pkg/bin/server": 0o755, "pkg/install.sh": 0o755, "pkg/README.txt": 0o644}
	n := 0
	for {
		h, err := tr.Next()
		if err == io.EOF {
			break
		}
		if err != nil {
			t.Fatal(err)
		}
		n++
		if m, ok := want[h.Name]; !ok || m != h.Mode {
			t.Errorf("%s mode %o, want %o", h.Name, h.Mode, m)
		}
		if h.ModTime.UTC().Format("2006-01-02T15:04:05Z") != "2026-01-02T03:04:05Z" {
			t.Errorf("%s mtime %v", h.Name, h.ModTime)
		}
	}
	if n != len(want) {
		t.Fatalf("%d members, want %d", n, len(want))
	}
	if err := tarGzCreate(t, root, "to", a); err == nil {
		t.Fatal("existing destination was not refused")
	}
}

func TestTarGzExtractRoundTrip(t *testing.T) {
	root := tarGzTestTree(t)
	arc := filepath.Join(t.TempDir(), "p.tgz")
	if err := tarGzCreate(t, root, "to", arc); err != nil {
		t.Fatal(err)
	}
	dest := t.TempDir()
	o, err := parseTarGzArgs([]string{"extract", arc, "to", dest})
	if err != nil {
		t.Fatal(err)
	}
	if err := runTarGzExtract(o); err != nil {
		t.Fatal(err)
	}
	if b, _ := os.ReadFile(filepath.Join(dest, "pkg", "bin", "server")); string(b) != "ELF" {
		t.Fatalf("restored content %q", b)
	}
	if err := runTarGzExtract(o); err == nil {
		t.Fatal("second extract over existing files was not refused")
	}
}

func writeEvilTarGz(t *testing.T, hdrs ...*tar.Header) string {
	t.Helper()
	p := filepath.Join(t.TempDir(), "evil.tar.gz")
	var buf bytes.Buffer
	gz := gzip.NewWriter(&buf)
	tw := tar.NewWriter(gz)
	for _, h := range hdrs {
		tw.WriteHeader(h)
		if h.Size > 0 {
			tw.Write(bytes.Repeat([]byte("x"), int(h.Size)))
		}
	}
	tw.Close()
	gz.Close()
	os.WriteFile(p, buf.Bytes(), 0o644)
	return p
}

func TestTarGzExtractRefusesEscapes(t *testing.T) {
	ok := &tar.Header{Name: "good.txt", Mode: 0o644, Size: 1, Typeflag: tar.TypeReg}
	cases := map[string]*tar.Header{
		"absolute":     {Name: "/etc/passwd", Mode: 0o644, Size: 1, Typeflag: tar.TypeReg},
		"drive":        {Name: "C:/x.txt", Mode: 0o644, Size: 1, Typeflag: tar.TypeReg},
		"dotdot":       {Name: "a/../../x.txt", Mode: 0o644, Size: 1, Typeflag: tar.TypeReg},
		"symlink-out":  {Name: "l", Linkname: "../../outside", Typeflag: tar.TypeSymlink},
		"symlink-abs":  {Name: "l", Linkname: "/etc/passwd", Typeflag: tar.TypeSymlink},
		"hardlink-out": {Name: "h", Linkname: "../outside", Typeflag: tar.TypeLink},
	}
	for name, bad := range cases {
		t.Run(name, func(t *testing.T) {
			arc := writeEvilTarGz(t, ok, bad)
			parent := t.TempDir()
			dest := filepath.Join(parent, "dest")
			o, err := parseTarGzArgs([]string{"extract", arc, "to", dest})
			if err != nil {
				t.Fatal(err)
			}
			if err := runTarGzExtract(o); err == nil {
				t.Fatal("unsafe member was not refused")
			}
			if ents, _ := os.ReadDir(parent); len(ents) != 0 {
				t.Fatalf("something was written: %v", ents)
			}
		})
	}
}

func TestTarModeRuleParse(t *testing.T) {
	for _, bad := range []string{"*.sh", "=0755", "*.sh=9", "*.sh=17777"} {
		if _, err := parseTarModeRule(bad); err == nil {
			t.Errorf("%q accepted", bad)
		}
	}
}

func TestTarGzListFormattingAndPlural(t *testing.T) {
	empty := formatTarGzList("empty.tar.gz", nil, 0)
	if !strings.HasPrefix(empty, "Archive empty.tar.gz: 0 entries, ") {
		t.Fatalf("empty summary: %q", empty)
	}
	if strings.Contains(empty, "Mode") || strings.Contains(empty, "entr(ies)") {
		t.Fatalf("unexpected header or jargon in empty output: %q", empty)
	}

	oneRow := []tarGzEntryRow{
		{Path: "bin/app", Type: "file", Mode: "0755", Size: 42, Modified: "2026-01-02T03:04:05Z"},
	}
	one := formatTarGzList("one.tar.gz", oneRow, 42)
	lines := strings.Split(strings.TrimSuffix(one, "\n"), "\n")
	if len(lines) != 3 {
		t.Fatalf("want 3 lines for 1 entry, got %d:\n%s", len(lines), one)
	}
	if !strings.HasPrefix(lines[0], "Archive one.tar.gz: 1 entry, ") {
		t.Fatalf("singular summary: %q", lines[0])
	}
	if strings.Index(lines[1], "Mode") != strings.Index(lines[2], "0755") ||
		strings.Index(lines[1], "Type") != strings.Index(lines[2], "file") ||
		strings.Index(lines[1], "Modified") != strings.Index(lines[2], "2026-01-02T03:04:05Z") ||
		strings.Index(lines[1], "Name") != strings.Index(lines[2], "bin/app") {
		t.Fatalf("header columns not aligned with row:\n%s\n%s", lines[1], lines[2])
	}

	twoRows := append(oneRow, tarGzEntryRow{Path: "bin/cur", Type: "symlink", Mode: "0777", Size: 0, Modified: "2026-01-02T03:04:05Z", Link: "app"})
	two := formatTarGzList("two.tar.gz", twoRows, 42)
	if !strings.HasPrefix(two, "Archive two.tar.gz: 2 entries, ") || strings.Contains(two, "entr(ies)") || !strings.Contains(two, "bin/cur -> app") {
		t.Fatalf("plural tar.gz output:\n%s", two)
	}
}

func TestTarGzCreateHashData(t *testing.T) {
	t.Setenv("FILEDO_STATE_DIR", t.TempDir())
	root := tarGzTestTree(t)
	out := t.TempDir()

	resetRunData := func() {
		currentRun.mu.Lock()
		currentRun.begun = false
		currentRun.data = nil
		currentRun.numbers = nil
		currentRun.artifacts = nil
		currentRun.mu.Unlock()
	}

	plainDst := filepath.Join(out, "plain.tar.gz")
	resetRunData()
	beginRun(runActs, "archive", root, []string{"archive", root, "to", plainDst})
	if err := tarGzCreate(t, root, "to", plainDst); err != nil {
		t.Fatalf("plain tarGzCreate: %v", err)
	}
	for _, k := range []string{"sha256", "algorithm", "sizeBytes"} {
		if _, ok := currentRun.data[k]; ok {
			t.Fatalf("plain tar.gz unexpectedly emitted data.%s: %v", k, currentRun.data)
		}
	}

	hashDst := filepath.Join(out, "hashed.tar.gz")
	resetRunData()
	beginRun(runActs, "archive", root, []string{"archive", root, "to", hashDst, "--hash"})
	if err := tarGzCreate(t, root, "to", hashDst, "--hash"); err != nil {
		t.Fatalf("hashed tarGzCreate: %v", err)
	}
	raw, err := os.ReadFile(hashDst)
	if err != nil {
		t.Fatal(err)
	}
	sum := sha256.Sum256(raw)
	if got := currentRun.data["sha256"]; got != hex.EncodeToString(sum[:]) {
		t.Fatalf("tar.gz data.sha256=%v, want %s", got, hex.EncodeToString(sum[:]))
	}
	if got := currentRun.data["algorithm"]; got != "sha256" {
		t.Fatalf("tar.gz data.algorithm=%v, want sha256", got)
	}
	if got := currentRun.data["sizeBytes"]; got != int64(len(raw)) {
		t.Fatalf("tar.gz data.sizeBytes=%v, want %d", got, len(raw))
	}
}
