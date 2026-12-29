//go:build windows

package main

import (
	"encoding/json"
	"os"
	"path/filepath"
	"reflect"
	"strings"
	"testing"
)

// FILEDO-1882: line filters and the width cut of read-text.

func shapedReadFile(t *testing.T) string {
	t.Helper()
	path := filepath.Join(t.TempDir(), "code.vb")
	if err := os.WriteFile(path, []byte("Dim a\r\n  ''' doc\r\nDim привет\r\nEnd\r\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	return path
}

func TestReadTextLineFilterAndCut(t *testing.T) {
	path := shapedReadFile(t)
	ans, raw, code := runJSONDispatch(t, "read-text", path, "--lines", "1-3", "--exclude-line", `^ *'''`, "--regex", "--max-line-chars", "6", "--only", "text", "--json")
	if code != 0 {
		t.Fatalf("exit %d: %s", code, raw)
	}
	if ans.Data["text"] != "Dim a\nDim пр" {
		t.Fatalf("text %q", ans.Data["text"])
	}
	for name, want := range map[string]string{"selectedLines": "2", "filteredLines": "1", "linesTruncated": "1"} {
		got, _ := json.Marshal(ans.Numbers[name])
		if string(got) != want {
			t.Errorf("%s = %s, want %s", name, got, want)
		}
	}
}

func TestReadTextShapingSkipsWholeFileLimit(t *testing.T) {
	path := shapedReadFile(t)
	ans, raw, code := runJSONDispatch(t, "read-text", path, "--include-line", "end", "-i", "--max-bytes", "10B", "--json")
	if code != 0 || ans.Data["text"] != "End" {
		t.Fatalf("exit %d: %s", code, raw)
	}
}

func TestReadTextShapingRefusals(t *testing.T) {
	for _, args := range [][]string{
		{"a", "--regex"},
		{"a", "--ignore-case"},
		{"a", "--include-line="},
		{"a", "--include-line", "(", "--regex"},
		{"a", "--max-line-chars", "0"},
		{"a", "--max-line-chars", "5", "--base64"},
		{"a", "--exclude-line", "x", "--keep-eol"},
		{"a", "--exclude-line", "x", "--ranges-stdin"},
	} {
		if _, err := parseReadTextArgs(args); err == nil || failureExitCode(err) != 10 {
			t.Errorf("%v: %v", args, err)
		}
	}
}

func TestReadTextShapingSessionRemoteAndMCP(t *testing.T) {
	path := shapedReadFile(t)
	ans, answered, _ := sessionReadText([]string{path, "--include-line=Dim", "--max-line-chars=3"}, filepath.Dir(path), func() bool { return false })
	if !answered || ans.Data["text"] != "Dim\nDim" {
		t.Fatalf("session: answered %v, data %v", answered, ans.Data)
	}

	remote, _, err := remoteBuildReadTextArgs("read-text", "Box1", []string{"a.txt", "--include-line", "x", "--include-line=y", "--exclude-line", "z", "--regex", "-i", "--max-line-chars", "9"})
	if err != nil {
		t.Fatal(err)
	}
	o, err := parseADBReadTextArgs(remote)
	if err != nil {
		t.Fatal(err)
	}
	f := o.filter
	if f.maxLineChars != 9 || !f.regex || !f.ignoreCase || !reflect.DeepEqual(f.include, []string{"x", "y"}) || !reflect.DeepEqual(f.exclude, []string{"z"}) {
		t.Fatalf("remote filter %+v", f)
	}

	line, err := mcpTestLine(t, "read_text", map[string]interface{}{
		"files": []string{path}, "max_line_chars": 5, "include_line": "a", "exclude_line": []string{"b"}, "regex": true, "ignore_case": true,
	})
	if err != nil {
		t.Fatal(err)
	}
	joined := strings.Join(line, " ")
	for _, want := range []string{"--max-line-chars=5", "--include-line=a", "--exclude-line=b", "--regex", "--ignore-case"} {
		if !strings.Contains(joined, want) {
			t.Errorf("%q lacks %s", joined, want)
		}
	}
}
