//go:build windows

package main

import (
	"os"
	"path/filepath"
	"testing"
)

func TestLiteralNewlines_WritesBreaksAsGiven(t *testing.T) {
	dir := t.TempDir()
	write := func(name, content string) string {
		p := filepath.Join(dir, name)
		if err := os.WriteFile(p, []byte(content), 0o600); err != nil {
			t.Fatal(err)
		}
		return p
	}
	old := write("old.txt", "b\n")
	text := write("new.txt", "\n\nX\n")

	cases := []struct {
		name string
		args []string
		want string
	}{
		{"append", []string{"--append"}, "a\r\nb\r\nc\r\n\n\nX\n"},
		{"replace", []string{"--old-file", old}, "a\r\n\n\nX\nc\r\n"},
		{"insert-before", []string{"--insert-before", "2"}, "a\r\n\n\nX\nb\r\nc\r\n"},
		{"insert-after", []string{"--insert-after", "2"}, "a\r\nb\r\n\n\nX\nc\r\n"},
	}
	for _, c := range cases {
		target := write(c.name, "a\r\nb\r\nc\r\n")
		args := append([]string{target, "--new-file", text, "--literal-newlines", "--no-undo"}, c.args...)
		if err := handleReplaceTextCommand(args, &HistoryLogger{}); err != nil {
			t.Fatalf("%s: %v", c.name, err)
		}
		got, err := os.ReadFile(target)
		if err != nil {
			t.Fatal(err)
		}
		if string(got) != c.want {
			t.Errorf("%s: got %q, want %q", c.name, got, c.want)
		}
	}

	for _, args := range [][]string{
		{"f", "--delete-lines", "1-1", "--literal-newlines"},
		{"--plan", "p.json", "--literal-newlines"},
	} {
		if _, err := parseReplaceTextArgs(args); err == nil {
			t.Errorf("%v: accepted", args)
		}
	}
	if _, err := loadReplacePairs(&replaceTextOpts{oldFile: old, newFile: text, regex: true, literalNewlines: true}); err == nil {
		t.Error("regex replacement accepted")
	}
}
