//go:build windows

package main

import (
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

// TestReadText_AheadKeepsTheOrder: the parts of a list come in its order, and a
// file that cannot be read stands in its own place (FILEDO-1394).
func TestReadText_AheadKeepsTheOrder(t *testing.T) {
	dir := t.TempDir()
	args, want := []string{"read-text"}, []string{}
	for i := range 80 {
		p := filepath.Join(dir, fmt.Sprintf("f%02d.txt", i))
		text := strings.Repeat(fmt.Sprintf("line %d\n", i), 1+i*7%50)
		switch i % 10 {
		case 3: // not there
			want = append(want, "exit 11")
		case 5: // larger than what is read ahead
			text = strings.Repeat("0123456789abcde\n", readTextAheadMaxFile/16+i)
			fallthrough
		default:
			writeOffloadTestFile(t, p, text)
			want = append(want, text)
		case 7: // binary, found after the first 8 KiB
			if err := os.WriteFile(p, append([]byte(strings.Repeat("a", 9000)), 0), 0o644); err != nil {
				t.Fatal(err)
			}
			want = append(want, "exit 10")
		}
		args = append(args, p)
	}
	ans, raw, code := runJSONDispatch(t, append(args, "--only", "text", "--keep-eol", "--max-bytes", "64MB", "--json")...)
	parts, _ := ans.Data["parts"].([]interface{})
	if code != 11 || len(parts) != len(want) {
		t.Fatalf("code=%d, %d parts: %.400s", code, len(parts), raw)
	}
	for i, p := range parts {
		part := p.(map[string]interface{})
		got, ok := part["text"].(string)
		if !ok {
			got = fmt.Sprintf("exit %v", part["exitCode"])
		}
		if got != want[i] || part["path"] != args[i+1] {
			t.Errorf("part %d (%v): %.40q, want %.40q", i, part["path"], got, want[i])
		}
	}
}
