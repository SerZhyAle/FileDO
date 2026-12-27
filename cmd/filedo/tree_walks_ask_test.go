package main

import (
	"fmt"
	"io/fs"
	"os"
	"os/exec"
	"path/filepath"
	"sort"
	"strings"
	"sync"
	"testing"
)

// FILEDO-1697: find-text, select, hash and text-info filter from the folder
// entry and ask only a matched file whose size or time is then used.
func TestTreeWalksAskOnlyMatchingFiles(t *testing.T) {
	root := t.TempDir()
	for _, name := range []string{"a.txt", "b.txt", "sub/c.txt", "wanted.log", "sub/more.log"} {
		p := filepath.Join(root, filepath.FromSlash(name))
		if err := os.MkdirAll(filepath.Dir(p), 0o755); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(p, []byte("needle\n"), 0o644); err != nil {
			t.Fatal(err)
		}
	}

	// A junction to the folder itself: no walk may enter it.
	if out, err := exec.Command("cmd", "/c", "mklink", "/J", filepath.Join(root, "junc"), filepath.Join(root, "sub")).CombinedOutput(); err != nil {
		t.Logf("no junction: %v %s", err, out)
	}
	if err := os.Mkdir(filepath.Join(root, "skipped"), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(root, "skipped", "x.txt"), []byte("needle\n"), 0o644); err != nil {
		t.Fatal(err)
	}

	saved := inspectLstat
	t.Cleanup(func() { inspectLstat = saved })
	var (
		mu    sync.Mutex
		asked []string
	)
	inspectLstat = func(path string) (fs.FileInfo, error) {
		if rel, err := filepath.Rel(root, path); err == nil && rel != "." && !strings.HasPrefix(rel, "..") {
			mu.Lock()
			asked = append(asked, filepath.ToSlash(rel))
			mu.Unlock()
		}
		// b.txt cannot be asked: it does not match, so nothing depends on it.
		if filepath.Base(path) == "b.txt" {
			return nil, &os.PathError{Op: "lstat", Path: path, Err: os.ErrPermission}
		}
		return saved(path)
	}
	check := func(verb, want string) {
		t.Helper()
		mu.Lock()
		defer mu.Unlock()
		sort.Strings(asked)
		if got := strings.Join(asked, " "); got != want {
			t.Errorf("%s asked %q, want %q", verb, got, want)
		}
		asked = nil
	}
	const matched = "sub/more.log wanted.log"

	sel, err := scanSelectFiles(&selectOpts{target: root, sortBy: "name", names: []string{"*.log"}}, nil)
	if err != nil || sel.matchedCount != 2 || sel.scannedFiles != 6 || len(sel.unreadable) != 0 {
		t.Fatalf("select: %+v, %v", sel, err)
	}
	check("select", matched)

	ans, raw, code := runJSONDispatch(t, "find-text", root, "--pattern", "needle", "--name", "*.log", "--exclude-dir", "skipped", "--json")
	if got := fmt.Sprint(ans.Data["files"]); !strings.Contains(got, "more.log") || !strings.Contains(got, "wanted.log") || strings.Contains(got, "junc") {
		t.Errorf("find-text files = %s", got)
	}
	if code != 0 || ans.Numbers["matchedFiles"] != float64(2) || ans.Numbers["unreadableCount"] != float64(0) {
		t.Fatalf("find-text code=%d raw=%s", code, raw)
	}
	check("find-text", matched)

	if _, raw, code = runJSONDispatch(t, "text-info", root, "--name", "*.log", "--json"); code != 0 {
		t.Fatalf("text-info code=%d raw=%s", code, raw)
	}
	check("text-info", matched)

	files, unreadable, _, _ := walkRegularFilesForHash(root, nil, nil)
	var rels []string
	for _, f := range files {
		rels = append(rels, f.rel)
	}
	if got := strings.Join(rels, " "); got != "a.txt b.txt skipped/x.txt sub/c.txt sub/more.log wanted.log" || len(unreadable) != 0 {
		t.Fatalf("hash walk: files=%q unreadable=%v", got, unreadable)
	}
	check("hash", "")
}
