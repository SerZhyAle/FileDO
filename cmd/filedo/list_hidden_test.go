package main

import (
	"os"
	"path/filepath"
	"strings"
	"syscall"
	"testing"
)

// `list` named hidden files and everything under hidden folders, and a caller
// had to ask the disk about every path again (FILEDO-1132).
func TestListExcludeHidden(t *testing.T) {
	tree := filepath.Join(t.TempDir(), "tree")
	for _, f := range []string{`a.txt`, `.dot`, `secret.txt`, `plain\b.txt`, `vault\c.txt`, `vault\deep\d.txt`} {
		full := filepath.Join(tree, f)
		if err := os.MkdirAll(filepath.Dir(full), 0o755); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(full, []byte("x"), 0o644); err != nil {
			t.Fatal(err)
		}
	}
	for _, p := range []string{filepath.Join(tree, "secret.txt"), filepath.Join(tree, "vault")} {
		name, err := syscall.UTF16PtrFromString(p)
		if err != nil {
			t.Fatal(err)
		}
		if err := syscall.SetFileAttributes(name, syscall.FILE_ATTRIBUTE_HIDDEN); err != nil {
			t.Fatal(err)
		}
	}

	ans, raw, code := runJSONDispatch(t, "list", tree, "--full-walk", "--json")
	if code != 0 || ans.Numbers["matchedFiles"] != float64(6) {
		t.Errorf("without the switch: exit %d, want all six files\n%s", code, raw)
	}
	ans, raw, code = runJSONDispatch(t, "list", tree, "--type", "all", "--exclude-hidden", "--json")
	// a.txt, .dot, plain and plain\b.txt
	if code != 0 || ans.Numbers["matchedFiles"] != float64(4) || ans.Numbers["scannedFiles"] != float64(3) ||
		ans.Numbers["scannedFolders"] != float64(1) || strings.Contains(raw, "secret.txt") || strings.Contains(raw, "vault") {
		t.Errorf("--exclude-hidden: exit %d, want four entries and nothing hidden\n%s", code, raw)
	}
	ans, raw, code = runJSONDispatch(t, "list", filepath.Join(tree, "vault"), "--exclude-hidden", "--json")
	if code != 0 || ans.Numbers["matchedFiles"] != float64(2) {
		t.Errorf("a hidden folder that is named: exit %d, want its two files\n%s", code, raw)
	}
}
