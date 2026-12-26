package main

import (
	"encoding/json"
	"os"
	"os/exec"
	"path/filepath"
	"regexp"
	"strings"
	"testing"
)

// `list` left out junctions and said nothing (FILEDO-1178).
func TestListCountsLinksAndNamesThemWhenAsked(t *testing.T) {
	dir := t.TempDir()
	tree, real := filepath.Join(dir, "tree"), filepath.Join(dir, "real")
	for _, d := range []string{filepath.Join(tree, "plain"), real} {
		if err := os.MkdirAll(d, 0o755); err != nil {
			t.Fatal(err)
		}
	}
	for _, f := range []string{filepath.Join(real, "inside.txt"), filepath.Join(tree, "a.txt")} {
		if err := os.WriteFile(f, []byte("x"), 0o644); err != nil {
			t.Fatal(err)
		}
	}
	if out, err := exec.Command("cmd", "/c", "mklink", "/J", filepath.Join(tree, "plain", "link"), real).CombinedOutput(); err != nil {
		t.Fatalf("mklink: %v %s", err, out)
	}
	ans, raw, code := runJSONDispatch(t, "list", tree, "--type", "all", "--full-walk", "--json")
	if code != 0 || ans.Numbers["skippedLinks"] != float64(1) || ans.Numbers["matchedFiles"] != float64(2) {
		t.Errorf("without --links: exit %d, want one link counted and two entries\n%s", code, raw)
	}
	for kind, want := range map[string]float64{"all": 3, "dir": 2, "file": 1} {
		ans, raw, code = runJSONDispatch(t, "list", tree, "--type", kind, "--links", "--json")
		if code != 0 || ans.Numbers["matchedFiles"] != want || strings.Contains(raw, "inside.txt") {
			t.Errorf("--type %s --links: exit %d, want %v entries and the link not entered\n%s", kind, code, want, raw)
		}
		if kind == "file" {
			continue
		}
		found := false
		for _, e := range ans.Data["entries"].([]interface{}) {
			m := e.(map[string]interface{})
			found = found || m["path"] == "plain/link" && m["link"] == "junction" && m["isDir"] == true &&
				strings.EqualFold(m["target"].(string), real)
		}
		if !found {
			t.Errorf("--type %s: the junction and its target are not named\n%s", kind, raw)
		}
	}
	if _, raw, _ = runJSONDispatch(t, "list", tree, "--type", "all", "--links", "--exclude-dir", "link", "--json"); strings.Contains(raw, "junction") {
		t.Errorf("an excluded link is listed\n%s", raw)
	}
}

// An option the program takes and the manifest does not name is an option no
// caller finds (FILEDO-1174).
func TestListManifestNamesEveryOption(t *testing.T) {
	src, err := os.ReadFile("list_cmd.go")
	if err != nil {
		t.Fatal(err)
	}
	b, err := os.ReadFile(filepath.Join("..", "..", "catalog", "commands.json"))
	if err != nil {
		t.Fatal(err)
	}
	var cat struct {
		Commands []struct {
			ID              string
			ManifestOptions []string
			Parameters      []struct {
				Spelling string
				Aliases  []string
			}
		}
	}
	if err := json.Unmarshal(b, &cat); err != nil {
		t.Fatal(err)
	}
	named, listed := map[string]bool{}, map[string]bool{}
	for _, c := range cat.Commands {
		if c.ID != "list" {
			continue
		}
		for _, p := range c.Parameters {
			named[p.Spelling] = true
			for _, a := range p.Aliases {
				named[a] = true
			}
		}
		for _, o := range c.ManifestOptions {
			listed[o] = true
		}
		for _, p := range c.Parameters {
			if !listed[p.Spelling] {
				t.Errorf("manifestOptions leaves out %s", p.Spelling)
			}
		}
	}
	taken := regexp.MustCompile(`"(--[a-z][a-z-]*)"`)
	for _, line := range strings.Split(string(src), "\n") {
		if line = strings.TrimSpace(line); !strings.HasPrefix(line, `case "--`) {
			continue
		}
		for _, m := range taken.FindAllStringSubmatch(line, -1) {
			if !named[m[1]] {
				t.Errorf("list takes %s and the catalog does not name it", m[1])
			}
		}
	}
}
