//go:build windows

package main

import (
	"os"
	"path/filepath"
	"strings"
	"syscall"
	"testing"
)

func fromDirFixture(t *testing.T) string {
	t.Helper()
	root := t.TempDir()
	for rel, content := range map[string]string{
		"a.txt":           "a1\r\na2\r\n",
		"B.log":           "b\n",
		"sub/c.txt":       "c\n",
		"sub/deep/d.txt":  "d\n",
		"skipme/e.txt":    "e\n",
		"big/large.txt":   strings.Repeat("x", 4096),
		"bin/blob.binary": "\x00\x01\x02\x00\x00",
	} {
		p := filepath.Join(root, filepath.FromSlash(rel))
		if err := os.MkdirAll(filepath.Dir(p), 0o755); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(p, []byte(content), 0o644); err != nil {
			t.Fatal(err)
		}
	}
	return root
}

// fromDirNames is the paths of data.parts relative to root, "!" before one
// that carries an error.
func fromDirNames(t *testing.T, data map[string]interface{}, root string) string {
	t.Helper()
	parts, ok := data["parts"].([]interface{})
	if !ok {
		t.Fatalf("no data.parts: %v", data)
	}
	var out []string
	for _, p := range parts {
		m := p.(map[string]interface{})
		rel, err := filepath.Rel(root, m["path"].(string))
		if err != nil {
			t.Fatal(err)
		}
		if m["error"] != nil {
			rel = "!" + rel
		}
		out = append(out, filepath.ToSlash(rel))
	}
	return strings.Join(out, " ")
}

func TestReadTextFromDir(t *testing.T) {
	root := fromDirFixture(t)
	run := func(want string, wantCode int, extra ...string) map[string]interface{} {
		t.Helper()
		args := append([]string{"read-text", "--from-dir", root}, extra...)
		ans, raw, code := runJSONDispatch(t, append(args, "--json")...)
		if code != wantCode {
			t.Fatalf("%v: code=%d want %d raw=%s", extra, code, wantCode, raw)
		}
		if got := fromDirNames(t, ans.Data, root); got != want {
			t.Fatalf("%v:\n got %q\nwant %q", extra, got, want)
		}
		return ans.Data
	}

	d := run("a.txt B.log big/large.txt !bin/blob.binary skipme/e.txt sub/c.txt sub/deep/d.txt", 10)
	if d["truncated"] != false || d["skipped"].(float64) != 0 {
		t.Fatalf("nothing was capped: %v %v", d["truncated"], d["skipped"])
	}
	run("a.txt sub/c.txt sub/deep/d.txt", 0, "--name", "*.txt", "--exclude-dir", "skipme", "--exclude-dir", "big")
	run("a.txt B.log", 0, "--depth", "1")
	run("a.txt", 0, "--depth=1", "--exclude-file", "*.log")

	d = run("a.txt B.log", 0, "--max-files", "2")
	if d["truncated"] != true || d["skipped"].(float64) != 5 {
		t.Fatalf("--max-files: %v %v", d["truncated"], d["skipped"])
	}
	d = run("a.txt !big/large.txt", 10, "--name", "a.txt", "--name", "large.txt", "--max-file-bytes", "1KB")
	if d["truncated"] != true || d["skipped"].(float64) != 1 {
		t.Fatalf("--max-file-bytes: %v %v", d["truncated"], d["skipped"])
	}
	d = run("a.txt !big/large.txt", 10, "--name", "a.txt", "--name", "large.txt", "--max-bytes", "1KB")
	if d["skipped"].(float64) != 1 {
		t.Fatalf("--max-bytes: %v", d["skipped"])
	}

	d = run("a.txt", 0, "--name", "a.txt", "--only", "text", "--keep-eol")
	part := d["parts"].([]interface{})[0].(map[string]interface{})
	if part["text"] != "a1\r\na2\r\n" || part["lines"] != nil {
		t.Fatalf("--only text --keep-eol: %v", part)
	}
	d = run("a.txt", 0, "--name", "a.txt", "--only", "lines")
	if part = d["parts"].([]interface{})[0].(map[string]interface{}); part["text"] != nil || part["lines"] == nil {
		t.Fatalf("--only lines: %v", part)
	}
	run("", 0, "--name", "*.none")

	// Two roots keep the order they were given in.
	run("skipme/e.txt sub/c.txt sub/deep/d.txt skipme/e.txt", 0, "--from-dir", filepath.Join(root, "skipme"), "--name", "?.txt", "--exclude-file", "a.txt", "--exclude-dir", "nothing")
}

func TestReadTextFromDirRootsAndHidden(t *testing.T) {
	root := fromDirFixture(t)
	hidden := filepath.Join(root, "sub")
	name, err := syscall.UTF16PtrFromString(hidden)
	if err != nil {
		t.Fatal(err)
	}
	if err := syscall.SetFileAttributes(name, syscall.FILE_ATTRIBUTE_HIDDEN); err != nil {
		t.Fatal(err)
	}
	ans, raw, code := runJSONDispatch(t, "read-text", "--from-dir", filepath.Join(root, "skipme"), "--from-dir", root,
		"--from-dir", filepath.Join(root, "absent"), "--name", "?.txt", "--exclude-hidden", "--json")
	if code != 11 {
		t.Fatalf("code=%d raw=%s", code, raw)
	}
	if got := fromDirNames(t, ans.Data, root); got != "skipme/e.txt a.txt skipme/e.txt !absent" {
		t.Fatalf("got %q", got)
	}
}

func TestReadTextFromDirRefusalsAndSession(t *testing.T) {
	root := fromDirFixture(t)
	for _, args := range [][]string{
		{"--from-dir", root, filepath.Join(root, "a.txt")},
		{filepath.Join(root, "a.txt"), "--name", "*.txt"},
		{filepath.Join(root, "a.txt"), "--exclude-hidden"},
		{filepath.Join(root, "a.txt"), "--max-files", "1"},
		{"--from-dir", root, "--depth", "-1"},
	} {
		if _, err := parseReadTextArgs(args); err == nil {
			t.Errorf("parse %v: no refusal", args)
		}
	}
	if _, raw, code := runJSONDispatch(t, "read-text", filepath.Join(root, "a.txt"), "--max-files", "1", "--json"); code != 10 {
		t.Errorf("--max-files without --from-dir: code=%d raw=%s", code, raw)
	}
	o, err := parseReadTextArgs([]string{"--from-dir", root})
	if err != nil {
		t.Fatal(err)
	}
	if _, ok := sessionReadPlan(o, root); ok {
		t.Error("the resident session took a --from-dir run")
	}
}
