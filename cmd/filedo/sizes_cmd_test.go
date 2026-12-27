//go:build windows

package main

import (
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
)

func TestSizes_ReportsSkippedLinks(t *testing.T) {
	t.Setenv("FILEDO_STATE_DIR", t.TempDir())
	base := t.TempDir()
	tree := filepath.Join(base, "tree")
	target := filepath.Join(base, "target")
	for _, dir := range []string{filepath.Join(tree, "sub"), target} {
		if err := os.MkdirAll(dir, 0o755); err != nil {
			t.Fatal(err)
		}
	}
	if err := os.WriteFile(filepath.Join(tree, "a.txt"), []byte("hello"), 0o644); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(target, "outside.txt"), []byte("outside-data"), 0o644); err != nil {
		t.Fatal(err)
	}

	// Clean tree reports skippedLinks = 0 and incomplete = false.
	cleanAns, cleanRaw, cleanCode := runJSONDispatch(t, "sizes", tree, "--full-walk", "nohist", "--json")
	if cleanCode != 0 || cleanAns.Status != "done" || cleanAns.Data["incomplete"] != false {
		t.Fatalf("clean sizes: code=%d status=%s raw=%s", cleanCode, cleanAns.Status, cleanRaw)
	}
	if got, ok := cleanAns.Numbers["skippedLinks"]; !ok || got != float64(0) {
		t.Errorf("clean sizes skippedLinks = %v (present=%v), want 0 (%s)", got, ok, cleanRaw)
	}

	// Adding a junction increments skippedLinks without marking the tree incomplete or entering the target.
	link := filepath.Join(tree, "sub", "link")
	if out, err := exec.Command("cmd", "/c", "mklink", "/J", link, target).CombinedOutput(); err != nil {
		t.Fatalf("mklink: %v %s", err, out)
	}
	ans, raw, code := runJSONDispatch(t, "sizes", tree, "--full-walk", "nohist", "--json")
	if code != 0 || ans.Status != "done" || ans.Data["incomplete"] != false {
		t.Fatalf("linked sizes: code=%d status=%s raw=%s", code, ans.Status, raw)
	}
	if got := ans.Numbers["skippedLinks"]; got != float64(1) {
		t.Errorf("linked sizes skippedLinks = %v, want 1 (%s)", got, raw)
	}
	if got := int64(ans.Numbers["totalBytes"].(float64)); got != 5 {
		t.Errorf("linked sizes totalBytes = %d, want 5 (junction target must not be entered)", got)
	}
	text, textCode := runTextDispatch(t, "sizes", tree, "--full-walk", "nohist")
	if textCode != 0 || !strings.Contains(text, "Not counted: 1 link(s) to other folders or files") {
		t.Errorf("linked sizes text (code=%d): %q", textCode, text)
	}
}
