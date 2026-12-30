//go:build windows

package main

import (
	"context"
	"encoding/json"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"filedo/statedir"
)

// lineEndingsReported is the file of FILEDO-2056: 42 CRLF and 2 LF.
var lineEndingsReported = strings.Repeat("line\r\n", 42) + "added\n\n"

func lineEndingsFile(t *testing.T, body string) string {
	t.Helper()
	t.Setenv(statedir.EnvOverride, t.TempDir())
	newFakeRecycleBackend(t)
	target := filepath.Join(t.TempDir(), "target.txt")
	manyWrite(t, target, body)
	return target
}

func TestLineEndingsReplaceText(t *testing.T) {
	const mixed = "a\r\nb\nc\r\n"
	for _, c := range []struct {
		name, body, want string
		args             []string
		changed          float64
	}{
		{"reported", lineEndingsReported, strings.Repeat("line\r\n", 42) + "added\r\n\r\n", []string{"--line-endings", "crlf"}, 2},
		{"auto takes the most used", mixed, "a\r\nb\r\nc\r\n", []string{"--line-endings=auto"}, 1},
		{"lf", mixed, "a\nb\nc\n", []string{"-line-endings", "LF"}, 2},
		{"lone cr", "a\rb\r\nc", "a\nb\nc", []string{"--line-endings", "lf"}, 2},
		{"after an edit", mixed, "a\r\nB\r\nc\r\n", []string{"--old", "b", "--new", "B", "--line-endings", "crlf"}, 1},
		{"nothing to change", "a\r\nb\r\n", "a\r\nb\r\n", []string{"--line-endings", "crlf"}, 0},
		{"no line ending", "a", "a", []string{"--line-endings", "auto"}, 0},
		{"utf-16", "\xff\xfea\x00\n\x00", "\xff\xfea\x00\r\x00\n\x00", []string{"--line-endings", "crlf"}, 1},
		{"dry run", mixed, mixed, []string{"--line-endings", "crlf", "--dry-run"}, 1},
	} {
		t.Run(c.name, func(t *testing.T) {
			target := lineEndingsFile(t, c.body)
			ans, raw, code := runJSONDispatch(t, append([]string{"replace-text", target, "--json"}, c.args...)...)
			if got := manyRead(t, target); code != 0 || got != c.want {
				t.Fatalf("code=%d got %q want %q: %s", code, got, c.want, raw)
			}
			if got := ans.Numbers["lineEndingsChanged"]; got != c.changed {
				t.Errorf("lineEndingsChanged = %v, want %v: %s", got, c.changed, raw)
			}
		})
	}
}

// Without the option an edit leaves the line endings around it alone, and a
// pattern with \r is told why it cannot match.
func TestLineEndingsReplaceTextWithoutTheOption(t *testing.T) {
	const mixed = "a\r\nb\nc\r\n"
	target := lineEndingsFile(t, mixed)
	ans, raw, code := runJSONDispatch(t, "replace-text", target, "--old", "c", "--new", "C", "--json")
	if got := manyRead(t, target); code != 0 || got != "a\r\nb\nC\r\n" {
		t.Fatalf("code=%d got %q: %s", code, got, raw)
	}
	if _, has := ans.Numbers["lineEndingsChanged"]; has {
		t.Errorf("the count appears without the option: %s", raw)
	}

	manyWrite(t, target, lineEndingsReported)
	_, raw, code = runJSONDispatch(t, "replace-text", target, "--old", `(?<!\r)\n`, "--new", "x", "--regex", "--expect", "2", "--json")
	if code == 0 || !strings.Contains(raw, `"note"`) || !strings.Contains(raw, "--line-endings") {
		t.Fatalf("code=%d, no word on line endings: %s", code, raw)
	}
	if got := manyRead(t, target); got != lineEndingsReported {
		t.Fatalf("a refused edit changed the file: %q", got)
	}
}

func TestLineEndingsNoteOnlyForACarriageReturn(t *testing.T) {
	for old, want := range map[string]bool{`\r\n`: true, `a\\\r`: true, `C:\\rest`: false, `\n`: false} {
		if got := carriageReturnNote(textPairSpec{Mode: textModeRegex, Old: old}) != ""; got != want {
			t.Errorf("%s: note %v, want %v", old, got, want)
		}
	}
	if carriageReturnNote(textPairSpec{Mode: textModeLiteral, Old: `\r`}) != "" {
		t.Error("a plain text got the note")
	}
}

func TestLineEndingsPlan(t *testing.T) {
	target := lineEndingsFile(t, "a\r\nb\nc\r\n")
	plan := filepath.Join(t.TempDir(), "plan.json")
	manyWrite(t, plan, jsonLine(t, map[string]interface{}{"files": []map[string]interface{}{
		{"path": target, "edits": []map[string]string{{"old": "c", "new": "C"}}}}}))
	_, raw, code := runJSONDispatch(t, "replace-text", "--plan", plan, "--line-endings", "crlf", "--json")
	if got := manyRead(t, target); code != 0 || got != "a\r\nb\r\nC\r\n" {
		t.Fatalf("code=%d got %q: %s", code, got, raw)
	}
}

func TestLineEndingsWriteText(t *testing.T) {
	for _, c := range []struct {
		name, body, text, want string
		args                   []string
	}{
		{"append follows crlf", "a\r\nb\r\n", "c\n\n", "a\r\nb\r\nc\r\n\r\n", []string{"--append", "--line-endings", "auto"}},
		{"append follows lf", "a\nb\n", "c\r\n", "a\nb\nc\n", []string{"--append", "--line-endings", "auto"}},
		{"append as given", "a\r\n", "c\n", "a\r\nc\n", []string{"--append"}},
		{"append lf", "a\r\n", "c\r\n", "a\r\nc\n", []string{"--append", "--line-endings", "lf"}},
		{"append to a file without endings", "a", "c\n", "ac\n", []string{"--append", "--line-endings", "auto"}},
		{"replace follows the old file", "a\r\n", "x\ny\n", "x\r\ny\r\n", []string{"--replace", "--line-endings", "auto"}},
		{"replace crlf", "a\n", "x\n", "x\r\n", []string{"--replace", "--line-endings", "crlf"}},
		{"utf-16", "\xff\xfea\x00\r\x00\n\x00", "b\n", "\xff\xfea\x00\r\x00\n\x00b\x00\r\x00\n\x00",
			[]string{"--append", "--encoding", "utf-16le", "--line-endings", "auto"}},
	} {
		t.Run(c.name, func(t *testing.T) {
			target := lineEndingsFile(t, c.body)
			_, raw, code := runJSONDispatch(t, append([]string{"write-text", target, "--json", "--text", c.text}, c.args...)...)
			if got := manyRead(t, target); code != 0 || got != c.want {
				t.Fatalf("code=%d got %q want %q: %s", code, got, c.want, raw)
			}
		})
	}

	target := lineEndingsFile(t, "")
	created := filepath.Join(filepath.Dir(target), "new.txt")
	_, raw, code := runJSONDispatch(t, "write-text", created, "--json", "--text", "a\nb\r\n", "--line-endings", "auto")
	if got := manyRead(t, created); code != 0 || got != "a\nb\r\n" {
		t.Fatalf("a new file with auto: code=%d got %q: %s", code, got, raw)
	}
}

func TestLineEndingsWriteTextBatch(t *testing.T) {
	crlf := lineEndingsFile(t, "a\r\n")
	dir := filepath.Dir(crlf)
	lf, binary := filepath.Join(dir, "lf.txt"), filepath.Join(dir, "b.bin")
	manyWrite(t, lf, "a\n")
	manifest := writeBatchManifest(t, t.TempDir(),
		jsonLine(t, map[string]interface{}{"path": crlf, "text": "b\n", "mode": "append"}),
		jsonLine(t, map[string]interface{}{"path": lf, "text": "b\r\n", "mode": "append"}),
		jsonLine(t, map[string]interface{}{"path": binary, "base64": "DQoK"}))
	_, raw, code := runJSONDispatch(t, "write-text", "--writes-from", manifest, "--line-endings", "auto", "--json")
	if code != 0 {
		t.Fatalf("code=%d: %s", code, raw)
	}
	for path, want := range map[string]string{crlf: "a\r\nb\r\n", lf: "a\nb\n", binary: "\r\n\n"} {
		if got := manyRead(t, path); got != want {
			t.Errorf("%s = %q, want %q", filepath.Base(path), got, want)
		}
	}
}

func TestLineEndingsMcp(t *testing.T) {
	target := lineEndingsFile(t, lineEndingsReported)
	_, raw, code := mcpTestRun(t, "replace_text", map[string]interface{}{"path": target, "line-endings": "crlf"})
	want := strings.Repeat("line\r\n", 42) + "added\r\n\r\n"
	if got := manyRead(t, target); code != 0 || got != want {
		t.Fatalf("replace_text: code=%d got %q: %s", code, got, raw)
	}
	_, raw, code = mcpTestRun(t, "write_text", map[string]interface{}{"path": target, "text": "new\n", "mode": "append", "line-endings": "auto"})
	if got := manyRead(t, target); code != 0 || got != want+"new\r\n" {
		t.Fatalf("write_text path: code=%d got %q: %s", code, got, raw)
	}
	_, raw, code = mcpTestRun(t, "write_text", map[string]interface{}{"line-endings": "auto",
		"writes": []map[string]string{{"path": target, "text": "more\n", "mode": "append"}}})
	if got := manyRead(t, target); code != 0 || got != want+"new\r\nmore\r\n" {
		t.Fatalf("write_text writes: code=%d got %q: %s", code, got, raw)
	}
	for _, c := range []struct {
		tool string
		args map[string]interface{}
	}{
		{"replace_text", map[string]interface{}{"path": target}},
		{"replace_text", map[string]interface{}{"path": target, "line-endings": "cr"}},
		{"write_text", map[string]interface{}{"path": target, "text": "x", "line-endings": "unix"}},
	} {
		if line, err := mcpTestLine(t, c.tool, c.args); err == nil {
			t.Errorf("%s %v was accepted: %v", c.tool, c.args, line)
		}
	}
	tool := mcpTestTools(t)["replace_text"]
	remote, err := tool.arguments(json.RawMessage(`{"path":"D:\\a.txt","line-endings":"crlf"}`))
	if err != nil {
		t.Fatal(err)
	}
	if err := tool.validateRemoteArgs(remote); err != nil {
		t.Errorf("remote line-endings without pairs: %v", err)
	}
}

func TestLineEndingsRefusals(t *testing.T) {
	target := lineEndingsFile(t, "a\r\nb\n")
	for _, args := range [][]string{
		{"replace-text", target, "--line-endings", "cr"},
		{"replace-text", target, "--line-endings"},
		{"replace-text", target},
		{"replace-text", target, "--new", "x", "--line-endings", "crlf"},
		{"replace-text", target, "--old", "a", "--new", "b", "--literal-newlines", "--line-endings", "crlf"},
		{"write-text", target, "--text", "x", "--append", "--line-endings", "mac"},
		{"write-text", target, "--text", "eA==", "--append", "--base64", "--line-endings", "crlf"},
	} {
		_, raw, code := runJSONDispatch(t, append(args, "--json")...)
		if code != 10 {
			t.Errorf("%v: code=%d, want 10: %s", args[2:], code, raw)
		}
	}
	if got := manyRead(t, target); got != "a\r\nb\n" {
		t.Fatalf("a refused call changed the file: %q", got)
	}
}

// The session answers these calls itself and must write the same bytes.
func TestLineEndingsSession(t *testing.T) {
	target := lineEndingsFile(t, "a\r\nb\nc\r\n")
	t.Setenv(envNoRecycleName, "1")
	for _, c := range []struct {
		argv []string
		want string
	}{
		{[]string{"write-text", target, "--text", "d\n", "--append", "--line-endings", "auto"}, "a\r\nb\nc\r\nd\r\n"},
		{[]string{"replace-text", target, "--line-endings", "auto", "--no-undo"}, "a\r\nb\r\nc\r\nd\r\n"},
	} {
		ans, handled := tryInProcess(context.Background(), c.argv, "")
		if got := manyRead(t, target); !handled || ans.ExitCode != 0 || got != c.want {
			t.Fatalf("%s: handled=%v code=%d got %q want %q", c.argv[0], handled, ans.ExitCode, got, c.want)
		}
	}
}

func TestLineEndingsOfAFile(t *testing.T) {
	dir := t.TempDir()
	for name, c := range map[string]struct{ body, encoding, want string }{
		"crlf":        {"a\r\nb\r\nc\n", "utf-8", "\r\n"},
		"lf":          {"a\nb\r\nc\n", "utf-8", "\n"},
		"none":        {"abc", "utf-8", ""},
		"be with bom": {"\xfe\xff\x00a\x00\r\x00\n", "utf-8", "\r\n"},
		"le no bom":   {"a\x00\n\x00", "utf-16le", "\n"},
		"not a break": {"\x0a\x0a\x0a\x0d", "utf-16le", ""}, // U+0A0A, U+0D0A
		"cut":         {strings.Repeat("x", lineEndingSampleBytes-1) + "\r\n", "utf-8", ""},
	} {
		path := filepath.Join(dir, strings.ReplaceAll(name, " ", "-"))
		if err := os.WriteFile(path, []byte(c.body), 0o644); err != nil {
			t.Fatal(err)
		}
		if got, err := fileLineEnding(path, c.encoding); err != nil || got != c.want {
			t.Errorf("%s: %q %v, want %q", name, got, err, c.want)
		}
	}
	if got, err := fileLineEnding(filepath.Join(dir, "missing"), "utf-8"); err != nil || got != "" {
		t.Errorf("missing file: %q %v", got, err)
	}
}
