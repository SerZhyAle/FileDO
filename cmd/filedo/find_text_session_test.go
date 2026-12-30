//go:build windows

package main

import (
	"context"
	"encoding/json"
	"os"
	"path/filepath"
	"reflect"
	"strings"
	"testing"
	"time"
)

// A session answers `find-text` as its child does (FILEDO-1998): the same envelope field by field, or no answer.

// findTextSessionTree holds every kind of file the search treats in its own way.
func findTextSessionTree(t *testing.T) string {
	t.Helper()
	root := filepath.Join(t.TempDir(), "tree")
	files := map[string][]byte{
		"a.txt":           []byte("alpha one\r\nBeta two\r\nalpha three alpha\r\n"),
		"sub/b.go":        []byte("package x\n\n// TODO: alpha\nfunc Alpha(n int) int {\n\treturn n\n}\n"),
		"sub/deep/c.txt":  []byte("lone\rcarriage alpha\rreturns\r"),
		"utf16.txt":       {0xff, 0xfe, 'a', 0, 'l', 0, 'p', 0, 'h', 0, 'a', 0, '\n', 0},
		"binary.bin":      {0, 1, 2, 'a', 'l', 'p', 'h', 'a', 0, 0},
		"long.txt":        []byte("alpha " + strings.Repeat("y", 600) + "\nnothing\n"),
		"skip/d.txt":      []byte("alpha in a skipped folder\n"),
		".gitignore":      []byte("ignored.txt\n"),
		"ignored.txt":     []byte("alpha ignored\n"),
		".git/config":     []byte("alpha = 1\n"),
		"page/1.txt":      []byte("alpha\nalpha\nalpha\n"),
		"unicode/Ünï.txt": []byte("Ünï ALPHA ünï\nalpha\n"),
	}
	for name, body := range files {
		p := filepath.Join(root, filepath.FromSlash(name))
		if err := os.MkdirAll(filepath.Dir(p), 0o755); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(p, body, 0o644); err != nil {
			t.Fatal(err)
		}
	}
	return root
}

func assertSessionSearchEqualsChild(t *testing.T, argv []string, workDir string) {
	t.Helper()
	if workDir != "" {
		t.Chdir(workDir) // the dispatch reads relative paths as a child started there does
	}
	want, _ := childFrame(t, argv)
	got := inprocFrame(t, argv, workDir)
	if g, w := comparableAnswer(t, got), comparableAnswer(t, want); !reflect.DeepEqual(g, w) {
		t.Errorf("%v\n got %s\nwant %s", argv, got, want)
	}
}

func TestSessionFindText_EqualsTheCommand(t *testing.T) {
	root := findTextSessionTree(t)
	p := func(args ...string) []string { return append([]string{"find-text", root}, args...) }
	for _, argv := range [][]string{
		p("--pattern", "alpha", "nohist"),
		p("--pattern=alpha", "--ignore-case"),
		p("--pattern", "alpha", "--pattern", "two", "--pattern", "absent"),
		p("--pattern", "absent"),
		p("--pattern", `al(ph)a\s+\w+`, "--regex"),
		p("--pattern", `(?<=func )\w+`, "--regex", "--only-matching"),
		p("--pattern", `alpha.*?return`, "--regex", "--multiline"),
		p("--pattern", "one\r\nBeta"),
		p("--pattern", "alpha", "--context", "1"),
		p("--pattern", "alpha", "--before=2", "--after=1", "--compact"),
		p("--pattern", "alpha", "--context", "1", "--offset", "1", "--max-matches", "2"),
		p("--pattern", "alpha", "--count"),
		p("--pattern", "alpha", "--count", "--max-matches", "2"),
		p("--pattern", "alpha", "--files-only"),
		p("--pattern", "alpha", "--files-only", "--offset", "1", "--max-matches", "2"),
		p("--pattern", "alpha", "--offset", "2", "--max-matches", "3"),
		p("--pattern", "alpha", "--max-matches", "1000"),
		p("--pattern", "alpha", "--type", "go"),
		p("--pattern", "alpha", "--name", "*.txt", "--exclude-dir", "skip"),
		p("--pattern", "alpha", "--exclude", "b.go", "--exclude-file", "a.txt"),
		p("--pattern", "alpha", "--depth", "1"),
		p("--pattern", "alpha", "--min-size", "20", "--max-size", "200"),
		p("--pattern", "alpha", "--newer", "1h"),
		p("--pattern", "alpha", "--older", "1h"),
		p("--pattern", "alpha", "--gitignore"),
		p("--pattern", "alpha", "--include-git"),
		p("--pattern", "alpha", "--binary"),
		p("--pattern", "alpha", "--encoding", "utf-8"),
		p("--pattern", "alpha", "--max-line-chars", "10", "--exclude-line", "three"),
		p("--pattern", "alpha", "--max-file-bytes", "100"),
		p("--pattern", "alpha", "--skip-online-only"),
		p("--pattern", "alpha", "--compact", "--count"),
		p("--pattern", "alpha", "--compact", "--files-only"),
		p("--pattern", "alpha", "--pattern", "beta", "--compact", "--ignore-case"),
		{"find-text", filepath.Join(root, "a.txt"), "--pattern", "alpha", "--max-matches", "1"},
		{"find-text", filepath.Join(root, "a.txt"), filepath.Join(root, "sub"), "--pattern", "alpha"},
		{"search", root, "--pattern", "alpha"},
	} {
		assertSessionSearchEqualsChild(t, argv, "")
	}
	assertSessionSearchEqualsChild(t, []string{"find-text", "sub", "a.txt", "--pattern", "alpha"}, root)
}

// Everything the session cannot prove equal, or must not do itself, is the child's.
func TestSessionFindText_LeavesTheRestToTheChild(t *testing.T) {
	root := findTextSessionTree(t)
	link := filepath.Join(t.TempDir(), "link")
	makeJunction(t, link, root)
	answered := func(args ...string) bool {
		_, handled := tryInProcess(context.Background(), append([]string{"find-text"}, args...), "")
		return handled
	}
	if !answered(root, "--pattern", "alpha") {
		t.Fatal("a small search is not answered in process")
	}
	for name, args := range map[string][]string{
		"positional pattern": {root, "alpha"},
		"no pattern":         {root},
		"missing target":     {filepath.Join(root, "no"), "--pattern", "alpha"},
		"one of two missing": {root, filepath.Join(root, "no"), "--pattern", "alpha"},
		"share":              {`\\server\share`, "--pattern", "alpha"},
		"drive root":         {root[:3], "--pattern", "alpha"},
		"linked folder":      {link, "--pattern", "alpha"},
		"bad regex":          {root, "--pattern", "(", "--regex"},
		"unknown option":     {root, "--pattern", "alpha", "--bogus"},
		"list file":          {root, "--pattern", "alpha", "--list-out", filepath.Join(root, "out.lst")},
		"in archive":         {filepath.Join(root, "a.txt"), "--pattern", "alpha", "--in-archive"},
		"cut by the limit":   {root, "--pattern", "alpha", "--max-matches", "2"},
		"dry run":            {root, "--pattern", "alpha", "--dry-run"},
		"progress":           {root, "--pattern", "alpha", "--events", filepath.Join(root, "e")},
	} {
		if answered(args...) {
			t.Errorf("%s is answered in process", name)
		}
	}
	if _, err := os.Stat(filepath.Join(root, "out.lst")); err == nil {
		t.Error("the session wrote a list file")
	}

	saved := sessionFindLimits
	t.Cleanup(func() { sessionFindLimits = saved })
	for name, limit := range map[string]findTextLimits{
		"entries": {entries: 3, bytes: saved.bytes, file: saved.file, hits: saved.hits},
		"bytes":   {entries: saved.entries, bytes: 100, file: saved.file, hits: saved.hits},
		"file":    {entries: saved.entries, bytes: saved.bytes, file: 100, hits: saved.hits},
		"hits":    {entries: saved.entries, bytes: saved.bytes, file: saved.file, hits: 3},
	} {
		sessionFindLimits = limit
		if answered(root, "--pattern", "alpha") {
			t.Errorf("over the %s bound and answered in process", name)
		}
	}
	sessionFindLimits = saved

	// A file another program holds: the child's answer names it.
	held := holdFileExclusive(t, filepath.Join(root, "a.txt"))
	defer held()
	if answered(root, "--pattern", "alpha") {
		t.Error("a search with an unreadable file is answered in process")
	}
}

func TestSessionFindText_CancelEndsAtOnce(t *testing.T) {
	root := filepath.Join(t.TempDir(), "slow")
	if err := os.MkdirAll(root, 0o755); err != nil {
		t.Fatal(err)
	}
	// A pattern that backtracks for seconds on one line; the look-behind keeps it with the backtracking engine.
	if err := os.WriteFile(filepath.Join(root, "s.txt"), []byte("x"+strings.Repeat("a", 40)+"!\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	ctx, cancel := context.WithTimeout(context.Background(), 150*time.Millisecond)
	defer cancel()
	start := time.Now()
	ans, handled := tryInProcess(ctx, []string{"find-text", root, "--pattern", `(?<=x)(a+)+$`, "--regex"}, "")
	if took := time.Since(start); !handled || ans.Reason != reasonTimeout || took > time.Second {
		t.Fatalf("handled %v after %s: %+v", handled, took, ans)
	}
}

// The server's function gives the child's structured answer.
func TestSessionFindText_McpAnswersInProcess(t *testing.T) {
	root := findTextSessionTree(t)
	result, answered := callSession(testMCPBgNewCall("1"), sessionFindText, []string{root, "--pattern=alpha", "--ignore-case", "nohist"})
	if !answered {
		t.Fatal("not answered in process")
	}
	want, _ := childFrame(t, []string{"find-text", root, "--pattern=alpha", "--ignore-case", "nohist"})
	raw, err := json.Marshal(result["structuredContent"])
	if err != nil {
		t.Fatal(err)
	}
	if g, w := comparableAnswer(t, raw), comparableAnswer(t, want); !reflect.DeepEqual(g, w) {
		t.Fatalf("got %s\nwant %s", raw, want)
	}
}
