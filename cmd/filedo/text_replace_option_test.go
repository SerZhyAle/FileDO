//go:build windows

package main

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
)

// FILEDO-0569: a value read as a file path must say which option wanted the file.
func TestReplaceTextReadErrorNamesOption(t *testing.T) {
	dir := t.TempDir()
	present := filepath.Join(dir, "present.txt")
	if err := os.WriteFile(present, []byte("x"), 0o644); err != nil {
		t.Fatal(err)
	}
	missing := filepath.Join(dir, "missing.txt")
	for option, args := range map[string][]string{
		"--old-file": {"--old-file", missing, "--new-file", present},
		"--new-file": {"--old-file", present, "--new-file", missing},
	} {
		_, raw, code := runJSONDispatch(t, append([]string{"replace-text", present, "--json"}, args...)...)
		if code != 11 || !strings.Contains(raw, option+": cannot read") {
			t.Errorf("%s: code %d, answer %s", option, code, raw)
		}
	}
}
