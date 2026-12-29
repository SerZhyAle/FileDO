//go:build windows

package main

import (
	"io/fs"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"syscall"
	"testing"
)

// Path globs give the same files in every command that filters by name, under
// both spellings of the option, and a malformed one is refused before any work.
func TestPathGlobOptions(t *testing.T) {
	t.Setenv("FILEDO_STATE_DIR", t.TempDir())
	root := t.TempDir()
	for _, rel := range []string{"a.ts", "b.go", "src/a.ts", "src/x/b.tsx", "src/x/y/c.ts", "src/x/n.md", "other/a.ts"} {
		p := filepath.Join(root, filepath.FromSlash(rel))
		if err := os.MkdirAll(filepath.Dir(p), 0o755); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(p, []byte("needle\n"), 0o644); err != nil {
			t.Fatal(err)
		}
	}
	paths := func(v interface{}) []string {
		var out []string
		rows, _ := v.([]interface{})
		for _, r := range rows {
			p, _ := r.(map[string]interface{})["path"].(string)
			if rel, err := filepath.Rel(root, p); err == nil && filepath.IsAbs(p) {
				p = rel
			}
			out = append(out, filepath.ToSlash(p))
		}
		slices.Sort(out)
		return out
	}
	for _, c := range []struct{ pattern, want string }{
		{"src/**/*.{ts,tsx}", "src/a.ts src/x/b.tsx src/x/y/c.ts"},
		{`.\src\**\a.ts`, "src/a.ts"},
		{"**/a.ts", "a.ts other/a.ts src/a.ts"},
		{"*.{go,md}", "b.go src/x/n.md"},
	} {
		for _, flag := range []string{"--name", "-name", "--glob", "-glob"} {
			ans, raw, code := runJSONDispatch(t, "list", root, flag, c.pattern, "--full-walk", "nohist", "--json")
			if got := paths(ans.Data["files"]); code != 0 || strings.Join(got, " ") != c.want {
				t.Errorf("list %s %s: code %d, %q, want %q (%s)", flag, c.pattern, code, got, c.want, raw)
			}
			ans, raw, code = runJSONDispatch(t, "find-text", root, "--pattern", "needle", "--files-only", flag, c.pattern, "nohist", "--json")
			if got := ans.Numbers["matchedFiles"]; code != 0 || got != float64(len(strings.Fields(c.want))) {
				t.Errorf("find-text %s %s: code %d, %v files, want %q (%s)", flag, c.pattern, code, got, c.want, raw)
			}
		}
		// What goes to the service is made of patterns its older versions know.
		o, err := parseListArgs([]string{root, "--glob", c.pattern}, inspectNow())
		if err != nil {
			t.Fatal(err)
		}
		if names := strings.Join(o.names, " "); strings.Contains(names, "**/") || strings.ContainsAny(names, `{}\`) {
			t.Errorf("%s is sent to the service as %q", c.pattern, o.names)
		}
	}
	for _, bad := range []string{"{a,b", "a}", "[", strings.Repeat("{a,b}", 7)} {
		for _, args := range [][]string{
			{"list", root, "--glob", bad},
			{"find-text", root, "--pattern", "x", "--name", bad},
			{"text-info", root, "--name", bad},
			{"read-text", "--from-dir", root, "--name", bad},
			{"select", root, "--name", bad, "--then", "hash"},
		} {
			if _, raw, code := runJSONDispatch(t, append(args, "--json")...); code != 10 {
				t.Errorf("%v: code %d, want 10 (%s)", args, code, raw)
			}
		}
	}
}

func TestList_RootUnreadableAndReasonCode(t *testing.T) {
	t.Setenv("FILEDO_STATE_DIR", t.TempDir())
	root := t.TempDir()
	child := filepath.Join(root, "locked")
	if err := os.MkdirAll(child, 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(root, "ok.txt"), []byte("ok"), 0o644); err != nil {
		t.Fatal(err)
	}

	// Clean listing reports rootUnreadable = false.
	clean, rawClean, codeClean := runJSONDispatch(t, "list", root, "--full-walk", "nohist", "--json")
	if codeClean != 0 || clean.Data["incomplete"] != false || clean.Data["rootUnreadable"] != false {
		t.Fatalf("clean list: code=%d raw=%s", codeClean, rawClean)
	}

	savedReadDir := inspectReadDir
	t.Cleanup(func() { inspectReadDir = savedReadDir })

	// Denied child keeps rootUnreadable = false and reports reasonCode = "permission".
	inspectReadDir = func(name string) ([]fs.DirEntry, error) {
		if filepath.Clean(name) == filepath.Clean(child) {
			return nil, &os.PathError{Op: "open", Path: name, Err: syscall.ERROR_ACCESS_DENIED}
		}
		return os.ReadDir(name)
	}
	childAns, childRaw, childCode := runJSONDispatch(t, "list", root, "--full-walk", "nohist", "--json")
	if childCode != 12 || childAns.Data["incomplete"] != true || childAns.Data["rootUnreadable"] != false {
		t.Fatalf("child denied: code=%d raw=%s", childCode, childRaw)
	}
	unrChild := childAns.Data["unreadable"].([]interface{})
	if len(unrChild) != 1 || unrChild[0].(map[string]interface{})["reasonCode"] != "permission" {
		t.Errorf("child denied unreadable = %v, want single permission entry", unrChild)
	}

	// Denied root sets rootUnreadable = true and reports reasonCode = "permission".
	inspectReadDir = func(name string) ([]fs.DirEntry, error) {
		if filepath.Clean(name) == filepath.Clean(root) {
			return nil, &os.PathError{Op: "open", Path: name, Err: syscall.ERROR_ACCESS_DENIED}
		}
		return os.ReadDir(name)
	}
	rootAns, rootRaw, rootCode := runJSONDispatch(t, "list", root, "--full-walk", "nohist", "--json")
	if rootCode != 12 || rootAns.Data["incomplete"] != true || rootAns.Data["rootUnreadable"] != true {
		t.Fatalf("root denied: code=%d raw=%s", rootCode, rootRaw)
	}
	unrRoot := rootAns.Data["unreadable"].([]interface{})
	if len(unrRoot) != 1 || unrRoot[0].(map[string]interface{})["reasonCode"] != "permission" {
		t.Errorf("root denied unreadable = %v, want single permission entry", unrRoot)
	}

	// Network failure on root sets rootUnreadable = true, reasonCode = "network", exit 15.
	inspectReadDir = func(name string) ([]fs.DirEntry, error) {
		if filepath.Clean(name) == filepath.Clean(root) {
			return nil, &os.PathError{Op: "open", Path: name, Err: errBadNetPath}
		}
		return os.ReadDir(name)
	}
	netAns, netRaw, netCode := runJSONDispatch(t, "list", root, "--full-walk", "nohist", "--json")
	if netCode != 15 || netAns.Data["incomplete"] != true || netAns.Data["rootUnreadable"] != true {
		t.Fatalf("root network error: code=%d raw=%s", netCode, netRaw)
	}
	unrNet := netAns.Data["unreadable"].([]interface{})
	if len(unrNet) != 1 || unrNet[0].(map[string]interface{})["reasonCode"] != "network" {
		t.Errorf("root network unreadable = %v, want single network entry", unrNet)
	}

	// Multi-root listing where only a child folder is denied keeps rootUnreadable = false.
	other := t.TempDir()
	inspectReadDir = func(name string) ([]fs.DirEntry, error) {
		if filepath.Clean(name) == filepath.Clean(child) {
			return nil, &os.PathError{Op: "open", Path: name, Err: syscall.ERROR_ACCESS_DENIED}
		}
		return os.ReadDir(name)
	}
	manyAns, manyRaw, manyCode := runJSONDispatch(t, "list", root, other, "--full-walk", "nohist", "--json")
	if manyCode != 12 || manyAns.Data["incomplete"] != true || manyAns.Data["rootUnreadable"] != false {
		t.Fatalf("multi-root child denied: code=%d raw=%s", manyCode, manyRaw)
	}
}
