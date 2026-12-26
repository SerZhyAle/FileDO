package main

import (
	"os"
	"path/filepath"
	"testing"
	"time"
)

var oldFolderTime = time.Date(2019, 3, 4, 5, 6, 8, 0, time.UTC)

// oldTree makes <root>/src/a/b with one file in each folder, all folders old.
func oldTree(t *testing.T) (root, src string) {
	t.Helper()
	root = t.TempDir()
	src = filepath.Join(root, "src")
	if err := os.MkdirAll(filepath.Join(src, "a", "b"), 0o755); err != nil {
		t.Fatal(err)
	}
	for _, f := range []string{"f.txt", `a\f.txt`, `a\b\f.txt`} {
		if err := os.WriteFile(filepath.Join(src, f), []byte("x"), 0o644); err != nil {
			t.Fatal(err)
		}
	}
	for _, d := range []string{`a\b`, "a", "."} {
		if err := os.Chtimes(filepath.Join(src, d), oldFolderTime, oldFolderTime); err != nil {
			t.Fatal(err)
		}
	}
	return root, src
}

func checkFolderTimes(t *testing.T, dst string, kept bool) {
	t.Helper()
	for _, d := range []string{".", "a", `a\b`} {
		info, err := os.Stat(filepath.Join(dst, d))
		if err != nil {
			t.Fatal(err)
		}
		if got := info.ModTime().Equal(oldFolderTime); got != kept {
			t.Errorf("%s: modification time %v, keep=%v", d, info.ModTime().UTC(), kept)
		}
	}
}

func TestCopyKeepsFolderDates(t *testing.T) {
	for _, c := range []struct {
		verb  string
		run   func(string, string) error
		flags []string
		kept  bool
	}{
		{"copy", handleAutoCopyCommand, []string{"--keep-folder-dates"}, true},
		{"safecopy", SafeCopy, []string{"--keep-folder-dates"}, true},
		{"copy", handleAutoCopyCommand, nil, false},
	} {
		root, src := oldTree(t)
		dst := filepath.Join(root, "dst")
		if err := runTwoPathCopy(c.verb, src, dst, c.flags, c.run); err != nil {
			t.Fatalf("%s: %v", c.verb, err)
		}
		checkFolderTimes(t, dst, c.kept)
	}
}

func TestMoveAcrossVolumesKeepsFolderDates(t *testing.T) {
	saved := sameVolumePath
	sameVolumePath = func(a, b string) bool { return false }
	defer func() { sameVolumePath = saved }()

	root, src := oldTree(t)
	dst := filepath.Join(root, "dst")
	if err := handleMoveCommand([]string{src, dst, "--yes", "--permanent", "--keep-folder-dates"}, &HistoryLogger{}); err != nil {
		t.Fatal(err)
	}
	checkFolderTimes(t, dst, true)
}
