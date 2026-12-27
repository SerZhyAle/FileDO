package main

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
)

// FILEDO-1616: the policy copy - a list of small new files, and a copy with a
// conflict policy - reports `progress` with its files (CLI-EVENT-STREAM rule 20).

// lastProgressTotals checks that the last `progress` event says everything done.
func lastProgressTotals(t *testing.T, events []jobEvent, items, bytes int) {
	t.Helper()
	var last jobEvent
	for _, ev := range events {
		if ev.Kind == "progress" {
			last = ev
		}
	}
	done, _ := num(last, "doneItems")
	total, _ := num(last, "totalItems")
	doneB, _ := num(last, "doneBytes")
	totalB, _ := num(last, "totalBytes")
	if done != float64(items) || total != float64(items) || doneB != float64(bytes) || totalB != float64(bytes) {
		t.Errorf("the last progress is %v, want %d files and %d bytes done", last.Data, items, bytes)
	}
}

func TestProgressFilesManySmallNewFiles(t *testing.T) {
	isolateState(t)
	root, dst := t.TempDir(), t.TempDir()
	sizes := map[string]int{"a.bin": 100, "b.bin": 200, "c.bin": 300}
	var items []string
	for name, size := range sizes {
		p := filepath.Join(root, name)
		writeFile(t, p, patternBytes(size, 5))
		items = append(items, p)
	}
	list := filepath.Join(t.TempDir(), "items.txt")
	writeFile(t, list, []byte(strings.Join(items, "\r\n")))
	read := withJobEvents(t)
	if _, raw, code := runJSONDispatch(t, "copy", "--items-from", list, dst, "--json"); code != 0 {
		t.Fatalf("code %d: %s", code, raw)
	}
	events := read()
	wantEndings(t, events, "done", sizes)
	lastProgressTotals(t, events, 3, 600)
}

func TestProgressFilesPolicyCopy(t *testing.T) {
	isolateState(t)
	src, sizes := progressTree(t)
	dst := filepath.Join(t.TempDir(), "dst")
	writeFile(t, filepath.Join(dst, "a.bin"), patternBytes(10, 9))
	read := withJobEvents(t)
	if err := runCopyWithPolicy("copy", src, dst, ConflictReplace, true); err != nil {
		t.Fatal(err)
	}
	events := read()
	wantEndings(t, events, "done", sizes)
	lastProgressTotals(t, events, 2, 3000)

	// The same again: both are there already and are listed as left.
	read = withJobEvents(t)
	if err := runCopyWithPolicy("copy", src, dst, ConflictReplace, true); err != nil {
		t.Fatal(err)
	}
	wantEndings(t, read(), "skipped", sizes)
}

func TestProgressFilesPolicyFailed(t *testing.T) {
	isolateState(t)
	src := filepath.Join(t.TempDir(), "bad.bin")
	writeFile(t, src, patternBytes(100, 2))
	dst := filepath.Join(t.TempDir(), "out.bin")
	writeFile(t, dst, patternBytes(10, 9))
	// Newer source than destination, so the run gets as far as staging.
	old, err := os.Stat(src)
	if err != nil {
		t.Fatal(err)
	}
	past := old.ModTime().Add(-3600e9)
	if err := os.Chtimes(dst, past, past); err != nil {
		t.Fatal(err)
	}
	defer lockFile(t, src)()
	read := withJobEvents(t)
	if err := runCopyWithPolicy("copy", src, dst, ConflictNewer, true); err == nil {
		t.Fatal("a copy of an unreadable file reported success")
	}
	wantEndings(t, read(), "failed", map[string]int{"bad.bin": 100})
}
