//go:build windows

package main

import (
	"os"
	"path/filepath"
	"strings"
	"testing"

	"filedo/statedir"
)

// TestFolderClash_AFileInPlaceOfAFolderIsAConflict: every command that needs a
// folder where the destination has a file answers class 10 with the reason
// "conflict", and neither side loses a byte (FILEDO-1388).
func TestFolderClash_AFileInPlaceOfAFolderIsAConflict(t *testing.T) {
	cases := []struct {
		name string
		args func(src, dst string) []string
	}{
		{"copy", func(s, d string) []string { return []string{"copy", s, d} }},
		{"copy atomic", func(s, d string) []string { return []string{"copy", s, d, "--atomic"} }},
		{"fastcopy", func(s, d string) []string { return []string{"fastcopy", s, d} }},
		{"safecopy", func(s, d string) []string { return []string{"safecopy", s, d} }},
		{"one file", func(s, d string) []string {
			return []string{"copy", filepath.Join(s, "d1", "in.txt"), filepath.Join(d, "d1", "in.txt")}
		}},
		{"one file into a folder", func(s, d string) []string {
			return []string{"copy", filepath.Join(s, "d1", "in.txt"), filepath.Join(d, "d1") + `\`}
		}},
		{"move", func(s, d string) []string {
			return []string{"move", filepath.Join(s, "d1", "in.txt"), filepath.Join(d, "d1", "in.txt"), "--yes"}
		}},
		{"offload", func(s, d string) []string { return []string{"offload", s, d, "--yes"} }},
		{"select copy", func(s, d string) []string {
			return []string{"select", s, "--name", "in.txt", "--then", "copy", d}
		}},
		{"select move", func(s, d string) []string {
			return []string{"select", s, "--name", "in.txt", "--yes", "--then", "move", d}
		}},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			t.Setenv(statedir.EnvOverride, t.TempDir())
			_ = newFakeRecycleBackend(t)
			root := t.TempDir()
			src, dst := filepath.Join(root, "s"), filepath.Join(root, "t")
			inner, clash := filepath.Join(src, "d1", "in.txt"), filepath.Join(dst, "d1")
			writeOffloadTestFile(t, inner, "inner")
			writeOffloadTestFile(t, clash, "keep")

			_, raw, code := runJSONDispatch(t, append(tc.args(src, dst), "--json")...)
			if code != 10 || !strings.Contains(raw, `"conflict"`) {
				t.Errorf("code=%d, want 10 with the reason conflict: %s", code, raw)
			}
			for path, want := range map[string]string{inner: "inner", clash: "keep"} {
				if got, err := os.ReadFile(path); err != nil || string(got) != want {
					t.Errorf("%s = %q, %v; want %q", path, got, err, want)
				}
			}
		})
	}
}

// TestFolderClash_DryRunsNameTheConflict: the plan says what the run will meet.
func TestFolderClash_DryRunsNameTheConflict(t *testing.T) {
	for _, verb := range []string{"copy", "offload"} {
		t.Setenv(statedir.EnvOverride, t.TempDir())
		root := t.TempDir()
		src, dst := filepath.Join(root, "s"), filepath.Join(root, "t")
		writeOffloadTestFile(t, filepath.Join(src, "d1", "in.txt"), "inner")
		writeOffloadTestFile(t, filepath.Join(dst, "d1"), "keep")
		if _, raw, code := runJSONDispatch(t, verb, src, dst, "--dry-run", "--json"); code != 0 || !strings.Contains(raw, "is a file and the source has a folder there") {
			t.Errorf("%s --dry-run: code=%d: %s", verb, code, raw)
		}
	}
}

// TestFolderClash_Extract: a zip skips the entries whose folder is taken and
// writes the rest; a .tar.gz refuses as a whole before it writes.
func TestFolderClash_Extract(t *testing.T) {
	t.Setenv(statedir.EnvOverride, t.TempDir())
	root := t.TempDir()
	src := filepath.Join(root, "s")
	writeOffloadTestFile(t, filepath.Join(src, "d1", "in.txt"), "inner")
	writeOffloadTestFile(t, filepath.Join(src, "z.txt"), "last")
	for _, ext := range []string{"zip", "tar.gz"} {
		arc := filepath.Join(root, "a."+ext)
		if _, raw, code := runJSONDispatch(t, "archive", src, "to", arc, "--json"); code != 0 {
			t.Fatalf("archive %s: code=%d: %s", ext, code, raw)
		}
		dst := filepath.Join(root, "t-"+ext)
		top := dst
		if ext == "tar.gz" {
			top = filepath.Join(dst, "s") // it keeps the folder it packed
		}
		writeOffloadTestFile(t, filepath.Join(top, "d1"), "keep")
		_, raw, code := runJSONDispatch(t, "archive", "extract", arc, "to", dst, "--json")
		_, zerr := os.Stat(filepath.Join(top, "z.txt"))
		if ext == "zip" && (code != 0 || zerr != nil || !strings.Contains(raw, errArchiveFileInTheWay.Error())) {
			t.Errorf("zip: code=%d, z.txt %v: %s", code, zerr, raw)
		}
		if ext == "tar.gz" && (code != 10 || zerr == nil || !strings.Contains(raw, `"conflict"`)) {
			t.Errorf("tar.gz: code=%d, z.txt %v: %s", code, zerr, raw)
		}
		if got, _ := os.ReadFile(filepath.Join(top, "d1")); string(got) != "keep" {
			t.Errorf("%s: the file in the way holds %q", ext, got)
		}
		below := filepath.Join(top, "d1", "deeper")
		if _, raw, code := runJSONDispatch(t, "archive", "extract", arc, "to", below, "--json"); code != 10 || !strings.Contains(raw, `"conflict"`) {
			t.Errorf("%s into a folder below a file: code=%d: %s", ext, code, raw)
		}
	}
}
