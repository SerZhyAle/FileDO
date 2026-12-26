//go:build windows

package main

import (
	"archive/zip"
	"bytes"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"filedo/backupzip"
)

func TestZipMtimeByteReproducible(t *testing.T) {
	root := filepath.Join(t.TempDir(), "pkg")
	os.MkdirAll(filepath.Join(root, "a"), 0o755)
	for _, rel := range []string{filepath.Join("a", "x.txt"), "a.txt", "B.txt"} {
		if err := os.WriteFile(filepath.Join(root, rel), []byte(strings.Repeat(rel, 100)), 0o644); err != nil {
			t.Fatal(err)
		}
	}
	mod := time.Date(2026, 1, 2, 3, 4, 6, 0, time.UTC)
	pack := func(dst string) []byte {
		w, err := backupzip.Walk(root, backupzip.WalkOptions{})
		if err != nil {
			t.Fatal(err)
		}
		if _, err := backupzip.Pack(dst, reproducibleWalk(w, mod), backupzip.PackOptions{Level: 6, Name: "pkg", Workers: 1}); err != nil {
			t.Fatal(err)
		}
		b, err := os.ReadFile(dst)
		if err != nil {
			t.Fatal(err)
		}
		return b
	}
	out := t.TempDir()
	first := pack(filepath.Join(out, "one.zip"))
	later := time.Now().Add(-time.Hour)
	if err := os.Chtimes(filepath.Join(root, "a.txt"), later, later); err != nil {
		t.Fatal(err)
	}
	second := pack(filepath.Join(out, "two.zip"))
	if !bytes.Equal(first, second) {
		t.Fatal("two packs gave different bytes")
	}
	zr, err := zip.NewReader(bytes.NewReader(first), int64(len(first)))
	if err != nil {
		t.Fatal(err)
	}
	var names []string
	for _, f := range zr.File {
		names = append(names, f.Name)
		if !f.Modified.Equal(mod) {
			t.Errorf("%s time %v, want %v", f.Name, f.Modified, mod)
		}
	}
	if got, want := strings.Join(names, " "), "B.txt a.txt a/ a/x.txt"; got != want {
		t.Errorf("order %q, want %q", got, want)
	}
}

func TestZipMtimeWords(t *testing.T) {
	o, err := parseArchiveArgs([]string{"src", "to", "x.zip", "mtime", "2026-01-02T03:04:05+02:00"})
	if err != nil || o.mtime == nil || o.mtime.Format(time.RFC3339) != "2026-01-02T01:04:05Z" {
		t.Fatalf("mtime: %+v %v", o, err)
	}
	for _, args := range [][]string{{"src", "mtime"}, {"src", "mtime", "yesterday"}, {"src", "sec", "mtime", "2026-01-02T03:04:05Z"}} {
		if _, err := parseArchiveArgs(args); err == nil {
			t.Errorf("%v was accepted", args)
		}
	}
}
