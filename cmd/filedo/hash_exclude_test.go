//go:build windows

package main

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func TestHash_FolderExclusions(t *testing.T) {
	root := filepath.Join(t.TempDir(), "tree")
	for _, rel := range []string{"keep.txt", "skip.tmp", "build/out.bin", "src/a.go", "src/build/b.bin"} {
		p := filepath.Join(root, filepath.FromSlash(rel))
		if err := os.MkdirAll(filepath.Dir(p), 0o755); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(p, []byte(rel), 0o644); err != nil {
			t.Fatal(err)
		}
	}
	list := filepath.Join(filepath.Dir(root), "sums.sha256")
	full := filepath.Join(filepath.Dir(root), "full.sha256")
	flags := []string{"--exclude-dir", "build", "--exclude-file=*.tmp", "--json"}
	run := func(want int, args ...string) string {
		t.Helper()
		_, raw, code := runJSONDispatch(t, args...)
		if code != want {
			t.Fatalf("%v: exit %d, want %d\n%s", args, code, want, raw)
		}
		return raw
	}

	raw := run(0, append([]string{"hash", root, "--write", list}, flags...)...)
	b, err := os.ReadFile(list)
	if err != nil {
		t.Fatal(err)
	}
	got := string(b)
	if !strings.Contains(got, "keep.txt") || !strings.Contains(got, "src/a.go") || strings.Contains(got, "build") || strings.Contains(got, "skip.tmp") {
		t.Fatalf("list holds the wrong files:\n%s", got)
	}
	if !strings.Contains(raw, "excludedByRule") {
		t.Errorf("answer names no excludedByRule:\n%s", raw)
	}

	// A list written without the rules is checked without the excluded rows too.
	run(0, "hash", root, "--write", full, "--json")
	run(0, append([]string{"hash", root, "--check", full}, flags...)...)
	run(0, append([]string{"hash", root, "--check", list}, flags...)...)
	run(10, "hash", filepath.Join(root, "keep.txt"), "--exclude-file", "*.tmp", "--json")
	run(10, "hash", root, "--exclude-dir", "[bad", "--json")
}
