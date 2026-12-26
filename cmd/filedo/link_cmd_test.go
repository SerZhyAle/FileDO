//go:build windows

package main

import (
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"testing"
)

// FILEDO-1049: link - junction and undo over a full target, file symlink, each
// refusal and the two undo conflicts.

func linkTestDirs(t *testing.T) (root, target string) {
	t.Helper()
	t.Setenv("LOCALAPPDATA", t.TempDir())
	root = t.TempDir()
	target = filepath.Join(root, "target")
	if err := os.MkdirAll(filepath.Join(target, "sub"), 0o755); err != nil {
		t.Fatal(err)
	}
	for name, text := range map[string]string{"a.txt": "alpha", `sub\b.txt`: "beta"} {
		if err := os.WriteFile(filepath.Join(target, name), []byte(text), 0o644); err != nil {
			t.Fatal(err)
		}
	}
	return root, target
}

func linkTargetIntact(t *testing.T, target string) {
	t.Helper()
	for name, text := range map[string]string{"a.txt": "alpha", `sub\b.txt`: "beta"} {
		if got, err := os.ReadFile(filepath.Join(target, name)); err != nil || string(got) != text {
			t.Fatalf("target file %s: %q, %v", name, got, err)
		}
	}
}

func linkRunID(t *testing.T, link, target string, extra ...string) string {
	t.Helper()
	_, raw, code := runJSONDispatch(t, append([]string{"link", link, target, "--json"}, extra...)...)
	if code != 0 {
		t.Fatalf("link: code=%d raw=%s", code, raw)
	}
	runs, _, _, err := listUndoRuns(1, true)
	if err != nil || len(runs) == 0 || runs[0].Operation != "link" {
		t.Fatalf("no undo run for link: %v %v", runs, err)
	}
	return strconv.FormatInt(runs[0].RunID, 10)
}

func TestLinkJunctionDryRunCreateUndo(t *testing.T) {
	root, target := linkTestDirs(t)
	link := filepath.Join(root, "j")

	if _, raw, code := runJSONDispatch(t, "link", link, target, "--dry-run", "--json"); code != 0 {
		t.Fatalf("dry run: code=%d raw=%s", code, raw)
	}
	if fileExists(link) {
		t.Fatal("dry run created the link")
	}

	run := linkRunID(t, link, target)
	isLink, kind, to := inspectPathLink(link)
	if !isLink || kind != linkKindJunction || !strings.EqualFold(linkPlainPath(to), target) {
		t.Fatalf("not the junction asked for: %v %q %q", isLink, kind, to)
	}
	if got, err := os.ReadFile(filepath.Join(link, "a.txt")); err != nil || string(got) != "alpha" {
		t.Fatalf("junction does not lead to the target: %q %v", got, err)
	}
	if _, raw, code := runJSONDispatch(t, "undo", run, "--json"); code != 0 {
		t.Fatalf("undo: code=%d raw=%s", code, raw)
	}
	if fileExists(link) {
		t.Fatal("undo left the link")
	}
	linkTargetIntact(t, target)
}

func TestLinkFileSymlink(t *testing.T) {
	root, target := linkTestDirs(t)
	link := filepath.Join(root, "s.txt")
	_, raw, code := runJSONDispatch(t, "link", link, filepath.Join(target, "a.txt"), "--json")
	if code == 12 && strings.Contains(raw, "Developer Mode") {
		t.Skip("Windows refuses the symbolic link right on this account")
	}
	if code != 0 {
		t.Fatalf("symlink: code=%d raw=%s", code, raw)
	}
	if isLink, kind, _ := inspectPathLink(link); !isLink || kind != linkKindSymlink {
		t.Fatalf("not a symlink: %v %q", isLink, kind)
	}
	runs, _, _, err := listUndoRuns(1, true)
	if err != nil || len(runs) == 0 {
		t.Fatalf("no undo run: %v", err)
	}
	if _, raw, code := runJSONDispatch(t, "undo", strconv.FormatInt(runs[0].RunID, 10), "--json"); code != 0 {
		t.Fatalf("undo: code=%d raw=%s", code, raw)
	}
	if fileExists(link) {
		t.Fatal("undo left the link")
	}
	linkTargetIntact(t, target)
}

func TestLinkRefusals(t *testing.T) {
	root, target := linkTestDirs(t)
	occupied := filepath.Join(root, "occupied")
	if err := os.WriteFile(occupied, []byte("keep"), 0o644); err != nil {
		t.Fatal(err)
	}
	back := filepath.Join(root, "back")
	linkRunID(t, back, target) // another link that leads into the target
	free := filepath.Join(root, "free")

	for name, c := range map[string]struct {
		args []string
		code int
	}{
		"occupied":              {[]string{occupied, target}, 10},
		"occupied, no undo":     {[]string{occupied, target, "--no-undo"}, 10},
		"missing target":        {[]string{free, filepath.Join(root, "gone")}, 11},
		"inside own target":     {[]string{filepath.Join(target, "self"), target}, 10},
		"back through a link":   {[]string{filepath.Join(target, "sub", "self"), back}, 10},
		"junction to a file":    {[]string{free, occupied, "--junction"}, 10},
		"junction to a network": {[]string{free, `\\localhost\C$\Windows`, "--junction"}, 10},
		"both kinds":            {[]string{free, target, "--junction", "--symlink"}, 10},
	} {
		_, raw, code := runJSONDispatch(t, append(append([]string{"link"}, c.args...), "--json")...)
		// An administrative share may be closed: then the target is not reachable.
		if code != c.code && !(name == "junction to a network" && code != 0) {
			t.Errorf("%s: code=%d, want %d, raw=%s", name, code, c.code, raw)
		}
	}
	if fileExists(free) || fileExists(filepath.Join(target, "self")) || fileExists(filepath.Join(target, "sub", "self")) {
		t.Fatal("a refused link was created")
	}
	if got, _ := os.ReadFile(occupied); string(got) != "keep" {
		t.Fatalf("occupied name changed: %q", got)
	}
}

func TestLinkUndoConflicts(t *testing.T) {
	root, target := linkTestDirs(t)
	other := filepath.Join(root, "other")
	if err := os.Mkdir(other, 0o755); err != nil {
		t.Fatal(err)
	}

	replaced := filepath.Join(root, "replaced")
	run := linkRunID(t, replaced, target)
	if err := removeLinkOnly(replaced); err != nil {
		t.Fatal(err)
	}
	if err := os.Mkdir(replaced, 0o755); err != nil {
		t.Fatal(err)
	}
	if _, raw, code := runJSONDispatch(t, "undo", run, "--json"); code == 0 {
		t.Fatalf("undo over a folder must be a conflict: %s", raw)
	}
	if !fileExists(replaced) {
		t.Fatal("undo removed what now holds the name")
	}

	moved := filepath.Join(root, "moved")
	run = linkRunID(t, moved, target)
	if err := removeLinkOnly(moved); err != nil {
		t.Fatal(err)
	}
	if err := createJunction(moved, other); err != nil {
		t.Fatal(err)
	}
	if _, raw, code := runJSONDispatch(t, "undo", run, "--json"); code == 0 {
		t.Fatalf("undo of a retargeted link must be a conflict: %s", raw)
	}
	if isLink, _, _ := inspectPathLink(moved); !isLink {
		t.Fatal("undo removed a link that leads elsewhere")
	}
	linkTargetIntact(t, target)
}
