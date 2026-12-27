//go:build windows

package main

import (
	"os"
	"path/filepath"
	"testing"
)

// FILEDO-1731: --summary-only keeps the totals and carries no rows;
// --exclude-path leaves a subtree out of rows and totals.
func TestListSummaryOnlyAndExcludePath(t *testing.T) {
	root := t.TempDir()
	for _, rel := range []string{"keep/a.txt", "skip/b.txt", "keep/skip/c.txt", "keep/d.log"} {
		full := filepath.Join(root, filepath.FromSlash(rel))
		if err := os.MkdirAll(filepath.Dir(full), 0o755); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(full, []byte("x"), 0o644); err != nil {
			t.Fatal(err)
		}
	}
	list := func(args ...string) (machineAnswer, string) {
		ans, raw, code := runJSONDispatch(t, append([]string{"list"}, append(args, "--json")...)...)
		if code != 0 {
			t.Fatalf("%q: exit %d\n%s", args, code, raw)
		}
		return ans, raw
	}
	check := func(want float64, args ...string) {
		ans, raw := list(args...)
		if ans.Numbers["matchedFiles"] != want || ans.Numbers["matchedBytes"] != want {
			t.Errorf("%q: want %v files\n%s", args, want, raw)
		}
	}
	check(4, root)
	check(3, root, "--exclude-path", "skip") // anchored at the root: keep/skip stays
	check(1, root, "--exclude-path", "skip", "--exclude-path", `keep\skip`, "--exclude-path", "keep/*.log")
	check(2, root, "--exclude-path", "**/skip")

	list1 := filepath.Join(t.TempDir(), "l.txt")
	if err := os.WriteFile(list1, []byte(root+"\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	check(3, "--items-from", list1, "--exclude-path", "skip")

	for _, args := range [][]string{{root, "--summary-only"}, {"--items-from", list1, "--summary-only"},
		{filepath.Join(root, "keep", "a.txt"), "--summary-only"}} {
		ans, raw := list(args...)
		data := ans.Data
		if _, has := data["files"]; has || data["summaryOnly"] != true || data["incomplete"] != false ||
			data["unreadable"] == nil || data["truncated"] != false || ans.Numbers["shownFiles"] != float64(0) {
			t.Errorf("%q: rows or a missing field\n%s", args, raw)
		}
	}
	check(4, root, "--summary-only")

	session, answered, _ := sessionList([]string{root, "--summary-only", "--exclude-path", "skip"}, "", nil)
	if !answered || session.Numbers["matchedFiles"] != int64(3) || session.Numbers["shownFiles"] != 0 {
		t.Errorf("session route: answered %v, %v", answered, session.Numbers)
	}
	if _, err := parseListArgs([]string{root, "--exclude-path", `C:\x`}, inspectNow()); err == nil {
		t.Error("an absolute --exclude-path was accepted")
	}
}
