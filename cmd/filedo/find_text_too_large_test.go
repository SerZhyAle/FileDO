//go:build windows

package main

import (
	"archive/zip"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"filedo/statedir"
)

func tooLargeTestFile(t *testing.T, dir, name string, size int) string {
	t.Helper()
	p := filepath.Join(dir, name)
	if err := os.WriteFile(p, []byte("needle"+strings.Repeat(".", size-6)), 0o644); err != nil {
		t.Fatal(err)
	}
	return p
}

// A file left out for its size never reads as a file without the text (FILEDO-2057).
func TestFindText_TooLargeIsNeverAClearAnswer(t *testing.T) {
	t.Setenv(statedir.EnvOverride, t.TempDir())
	dir := t.TempDir()
	big := tooLargeTestFile(t, dir, "big.bin", 3000)
	small := tooLargeTestFile(t, dir, "small.txt", 100)

	listed := func(ans machineAnswer) []string {
		var out []string
		list, _ := ans.Data["tooLarge"].([]interface{})
		for _, raw := range list {
			f := raw.(map[string]interface{})
			out = append(out, fmt.Sprintf("%s=%v", filepath.Base(f["path"].(string)), f["sizeBytes"]))
		}
		return out
	}

	// Named: a refusal that says what to raise; the other target is still searched.
	for _, extra := range [][]string{nil, {"--compact"}, {"--count"}, {"--max-answer-bytes", "4000"}} {
		args := append([]string{"find-text", big, small, "--pattern", "needle", "--max-file-bytes", "1KB", "--json"}, extra...)
		ans, raw, code := runJSONDispatch(t, args...)
		if code != 10 || ans.Status != "refused" || ans.Reason != reasonFileTooLarge || ans.Data["incomplete"] != true ||
			ans.Numbers["matchCount"] != float64(1) || ans.Data["maxFileBytes"] != float64(1024) {
			t.Errorf("%v: code=%d raw=%s", extra, code, raw)
		}
		if got := listed(ans); len(got) != 1 || got[0] != "big.bin=3000" {
			t.Errorf("%v: listed %v", extra, got)
		}
		if !strings.Contains(ans.Message, "big.bin") || ans.Next == nil || ans.Next.AllowOption != "--max-file-bytes <size>" ||
			ans.Next.Hint != "Raise --max-file-bytes <size>." {
			t.Errorf("%v: message %q next %+v", extra, ans.Message, ans.Next)
		}
	}

	// Walked: the run succeeds and says it is incomplete.
	ans, raw, code := runJSONDispatch(t, "find-text", dir, "--pattern", "needle", "--max-file-bytes", "1KB", "--json")
	if code != 0 || ans.Status != "done" || ans.Data["incomplete"] != true || ans.Numbers["skippedTooLarge"] != float64(1) || len(listed(ans)) != 1 {
		t.Errorf("walked: code=%d raw=%s", code, raw)
	}

	// The raised limit reads it; nothing left out leaves no trace.
	ans, raw, code = runJSONDispatch(t, "find-text", big, "--pattern", "needle", "--max-file-bytes", "4KB", "--json")
	if code != 0 || ans.Numbers["matchCount"] != float64(1) || ans.Data["incomplete"] != false || ans.Data["tooLarge"] != nil || ans.Data["maxFileBytes"] != nil {
		t.Errorf("raised: code=%d raw=%s", code, raw)
	}
}

func TestFindText_TooLargeListIsBoundedButNamesEveryTarget(t *testing.T) {
	tl := &findTextTooLarge{limit: 10, named: map[string]bool{`D:\z\named.bin`: true}}
	for i := range 50 {
		tl.add(fmt.Sprintf(`D:\a\%02d.bin`, i), 100)
	}
	tl.add(`D:\z\named.bin`, 100)
	tl.add(`D:\z\named.bin`, 100)
	shown := tl.shown()
	if len(shown) != maxFindTextTooLargeShown+1 || shown[len(shown)-1].Path != `D:\z\named.bin` {
		t.Fatalf("shown %d: %v", len(shown), shown)
	}
	if err := tl.refusal(shown); failureExitCode(err) != 10 || strings.Contains(err.Error(), `a\\00.bin`) {
		t.Fatal(err)
	}
	if err := tl.refusal(shown[:3]); err != nil {
		t.Fatal(err)
	}
}

func TestFindText_TooLargeArchiveEntry(t *testing.T) {
	t.Setenv(statedir.EnvOverride, t.TempDir())
	p := filepath.Join(t.TempDir(), "a.zip")
	f, err := os.Create(p)
	if err != nil {
		t.Fatal(err)
	}
	zw := zip.NewWriter(f)
	w, err := zw.Create("in/big.txt")
	if err == nil {
		_, err = w.Write([]byte(strings.Repeat("needle ", 500)))
	}
	if err != nil || zw.Close() != nil || f.Close() != nil {
		t.Fatal("cannot make the archive", err)
	}
	ans, raw, code := runJSONDispatch(t, "find-text", p, "--in-archive", "--pattern", "needle", "--max-file-bytes", "1KB", "--json")
	if code != 0 || ans.Data["incomplete"] != true || !strings.Contains(raw, "a.zip!in/big.txt") {
		t.Fatalf("code=%d raw=%s", code, raw)
	}
}

func TestFindText_MaxFileBytesReachesMcpAndHost(t *testing.T) {
	for _, name := range []string{"max-file-bytes", "max_file_bytes", "maxFileBytes", "max-bytes"} {
		line, err := mcpTestLine(t, "find_text", map[string]interface{}{"paths": []string{`C:\x.exe`}, "pattern": "a", "binary": true, name: "500MB"})
		if err != nil || !strings.Contains(strings.Join(line, " "), "--max-file-bytes=500MB") {
			t.Errorf("%s: %v %v", name, line, err)
		}
	}
	args, _, err := remoteBuildFindTextArgs("find-text", "Box1", []string{"src", "--pattern", "x", "--max-file-bytes", "500MB"})
	if err != nil || string(args["max-file-bytes"]) != `"500MB"` {
		t.Fatalf("%s %v", args["max-file-bytes"], err)
	}
}
