//go:build windows

package main

import (
	"bytes"
	"testing"
)

// FILEDO-1610: several items in one call.

func TestBatchTargetsEOLAcrossWrites(t *testing.T) {
	for _, chunks := range [][]string{{"a\r\nb\r\n"}, {"a\r", "\nb\r", "\n"}, {"a", "\r", "\n", "b", "\r\n"}} {
		var got bytes.Buffer
		w := &lfWriter{w: &got}
		for _, c := range chunks {
			if n, err := w.Write([]byte(c)); err != nil || n != len(c) {
				t.Fatalf("write %q: %d %v", c, n, err)
			}
		}
		w.flush()
		if got.String() != "a\nb\n" {
			t.Errorf("%q: got %q", chunks, got.String())
		}
	}
	var got bytes.Buffer
	w := &lfWriter{w: &got}
	_, _ = w.Write([]byte("a\r\r\nb\r"))
	w.flush()
	if got.String() != "a\r\nb\r" {
		t.Errorf("a lone CR must stay: got %q", got.String())
	}
}

func TestBatchTargetsInfoForms(t *testing.T) {
	batch := [][]string{
		{"info", "a", "b"},
		{"info", "a", "--only", "size"},
		{"info", "a", "--allow-missing"},
		{"info", "--items-from=list.txt"},
		{"info", "--hash", "sha1", "a", "b"},
		{"a", "info", "--only", "size"},
	}
	single := [][]string{
		{"info", "a"},
		{"info", "a", "short"},
		{"info", "--hash", "sha1", "a"},
		{"info", "a", "--acl", "--also", "b"},
		{"a", "info", "--hash"},
	}
	for _, args := range batch {
		if infoBatchLine(args) == nil {
			t.Errorf("%q must answer in rows", args)
		}
	}
	for _, args := range single {
		if infoBatchLine(args) != nil {
			t.Errorf("%q must keep the single-item form", args)
		}
	}
}

func TestBatchTargetsOnlyFields(t *testing.T) {
	o, err := parseInfoBatchArgs([]string{"a", "b", "--only", "size,MODTIME", "--hash"})
	if err != nil {
		t.Fatal(err)
	}
	for _, key := range []string{"sizeBytes", "modTime", "checksum"} {
		if !o.wants(key) {
			t.Errorf("%s must be asked", key)
		}
	}
	if o.wants("signature") || o.wants("access") {
		t.Error("a fact that is not asked must not be computed")
	}
	for _, args := range [][]string{{"a", "--only", "nope"}, {"a", "--only", "checksum"}, {"a", "--only", ""}, {"a", "--acl"}} {
		if _, err := parseInfoBatchArgs(args); failureExitCode(err) != 10 {
			t.Errorf("%q: %v, want exit 10", args, err)
		}
	}
}

func TestBatchTargetsHashForms(t *testing.T) {
	if o, err := parseHashArgs([]string{"a", "b", "--eol", "lf"}); err != nil || len(o.targets) != 2 || !o.eolLF {
		t.Fatalf("hash a b --eol lf: %+v %v", o, err)
	}
	for _, flag := range []string{"--force", "--replace", "-replace"} {
		if o, err := parseHashArgs([]string{"a", "--write", "sums.txt", flag}); err != nil || !o.force {
			t.Fatalf("hash --write %s: %+v %v", flag, o, err)
		}
	}
	for _, args := range [][]string{
		{"a", "--eol", "crlf"},
		{"a", "b", "--check", "l"},
		{"a", "--expect-from", "l", "--write", "w"},
		{"a", "b", "--exclude-dir", "x"},
	} {
		if _, err := parseHashArgs(args); failureExitCode(err) != 10 {
			t.Errorf("%q: %v, want exit 10", args, err)
		}
	}
}
