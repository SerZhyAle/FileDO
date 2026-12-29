//go:build windows

package main

import (
	"bytes"
	"compress/gzip"
	"os"
	"path/filepath"
	"testing"
)

func TestGzExtract(t *testing.T) {
	dir := t.TempDir()
	want := bytes.Repeat([]byte("filedo "), 50000)
	var packed bytes.Buffer
	w := gzip.NewWriter(&packed)
	w.Write(want)
	w.Close()
	src := filepath.Join(dir, "seed.ts.gz")
	if err := os.WriteFile(src, packed.Bytes(), 0o644); err != nil {
		t.Fatal(err)
	}
	run := func(args ...string) error {
		if !gzExtractRequested(args) {
			t.Fatalf("not routed: %v", args)
		}
		o, err := parseGzExtractArgs(args)
		if err != nil {
			return err
		}
		return runGzExtract(o)
	}
	check := func(p string) {
		got, err := os.ReadFile(p)
		if err != nil || !bytes.Equal(got, want) {
			t.Fatalf("%s: %v, %d B", p, err, len(got))
		}
	}

	out := filepath.Join(dir, "out", "video.ts")
	if err := run("extract", src, "to", out, "nohist"); err != nil {
		t.Fatal(err)
	}
	check(out)
	if err := run("extract", src, "to", filepath.Join(dir, "out")); err != nil {
		t.Fatal(err)
	}
	check(filepath.Join(dir, "out", "seed.ts"))

	if err := os.WriteFile(out, []byte("old"), 0o644); err != nil {
		t.Fatal(err)
	}
	if err := run("extract", src, "to", out); err == nil {
		t.Fatal("an existing file was overwritten without --replace")
	}
	if err := run("extract", src, "to", out, "--replace"); err != nil {
		t.Fatal(err)
	}
	check(out)
	if err := run("extract", src, "to", src, "--replace"); err == nil {
		t.Fatal("the input was accepted as the output")
	}

	// A truncated stream leaves neither the output nor a partial file.
	cut := filepath.Join(dir, "cut.gz")
	if err := os.WriteFile(cut, packed.Bytes()[:packed.Len()-6], 0o644); err != nil {
		t.Fatal(err)
	}
	bad := filepath.Join(dir, "bad")
	if err := run("extract", cut, "to", filepath.Join(bad, "x")); err == nil {
		t.Fatal("a truncated gzip was accepted")
	}
	if left, _ := os.ReadDir(bad); len(left) != 0 {
		t.Fatalf("left behind: %v", left)
	}

	for _, args := range [][]string{
		{"extract", "a.tar.gz", "to", "d"},
		{"extract", "a.zip", "--entry", "x.gz", "--out", "f"},
		{"extract", "--entry", "x.gz", "a.zip"},
		{"list", "a.gz"},
	} {
		if gzExtractRequested(args) {
			t.Fatalf("wrongly routed: %v", args)
		}
	}
}
