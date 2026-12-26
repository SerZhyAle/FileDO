//go:build windows

package main

import (
	"archive/zip"
	"bytes"
	"encoding/json"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

// FILEDO-1195: only an empty folder goes, and undo brings it back.
func TestDeleteEmptyOnly(t *testing.T) {
	wd := manyIsolate(t)
	manyWrite(t, `full\sub\x.txt`, "1")
	manyWrite(t, "file.txt", "1")
	for _, d := range []string{"empty", "other"} {
		if err := os.Mkdir(d, 0o755); err != nil {
			t.Fatal(err)
		}
	}
	there := func(p string) bool { _, err := os.Stat(p); return err == nil }
	run := func(want int, args ...string) machineAnswer {
		t.Helper()
		ans, code := manyDispatch(t, append([]string{"delete", "--empty-only", "--yes"}, args...)...)
		if code != want {
			t.Fatalf("%v: exit %d, want %d: %+v", args, code, want, ans)
		}
		return ans
	}
	if ans := run(0, "empty", "full", "--dry-run"); len(ans.Data["emptyFolders"].([]interface{})) != 1 || !there("empty") {
		t.Errorf("dry run: %+v", ans.Data)
	}
	ans := run(10, "full", "empty")
	if ans.Reason != reasonConflict || there("empty") || !there(`full\sub\x.txt`) {
		t.Errorf("one empty, one not: %+v", ans)
	}
	if _, code := manyDispatch(t, "undo", fmt.Sprint(ans.Data["runId"])); code != 0 || !there("empty") {
		t.Errorf("undo: exit %d, folder back: %v", code, there("empty"))
	}
	run(0, "other", "--no-undo")
	run(10, "file.txt")
	run(10, "e*")
	run(11, "absent")
	run(12, filepath.VolumeName(wd)+`\`)
}

// FILEDO-1199: touch makes a missing file, and undo takes it away.
func TestTouchCreate(t *testing.T) {
	manyIsolate(t)
	manyWrite(t, "old", "text")
	if _, code := manyDispatch(t, "touch", "new"); code != 11 {
		t.Errorf("without --create: exit %d, want 11", code)
	}
	if ans, code := manyDispatch(t, "touch", "new", "--create", "--dry-run"); code != 0 {
		t.Errorf("dry run: exit %d: %+v", code, ans)
	} else if _, err := os.Stat("new"); err == nil {
		t.Error("the dry run made the file")
	}
	ans, code := manyDispatch(t, "touch", "new", "old", "new", "--create", "--date", "2020-02-03 04:05:06")
	if code != 0 || ans.Numbers["createdFiles"] != float64(1) || ans.Numbers["changedItems"] != float64(2) {
		t.Fatalf("exit %d: %+v", code, ans)
	}
	for _, p := range []string{"new", "old"} {
		if st, err := os.Stat(p); err != nil || st.ModTime().Format("2006-01-02 15:04:05") != "2020-02-03 04:05:06" {
			t.Errorf("%s: %v %v", p, st, err)
		}
	}
	if ans, code := manyDispatch(t, "undo", fmt.Sprint(ans.Data["runId"])); code != 0 {
		t.Errorf("undo: exit %d: %+v", code, ans)
	}
	if _, err := os.Stat("new"); err == nil {
		t.Error("undo left the file")
	}
	if manyRead(t, "old") != "text" {
		t.Error("undo touched the other file's content")
	}
	if _, code := manyDispatch(t, "touch", "again", "--create", "--no-undo"); code != 0 {
		t.Errorf("--no-undo: exit %d", code)
	}
	if _, code := manyDispatch(t, "touch", `no\such\folder`, "--create"); code == 0 {
		t.Error("made a file in a folder that is not there")
	}
}

// FILEDO-1192: the real path behind a link, a short spelling and "..".
func TestExistsResolve(t *testing.T) {
	wd := manyIsolate(t)
	manyWrite(t, `Real\File.txt`, "1")
	ans, code := manyDispatch(t, "exists", `real\..\REAL\file.TXT`, "none", "--resolve")
	if code != 0 {
		t.Fatalf("exit %d: %+v", code, ans)
	}
	paths := ans.Data["paths"].([]interface{})
	got, _ := paths[0].(map[string]interface{})["finalPath"].(string)
	if !strings.HasSuffix(got, `\Real\File.txt`) || filepath.VolumeName(got) != filepath.VolumeName(wd) {
		t.Errorf("finalPath %q", got)
	}
	if _, has := paths[1].(map[string]interface{})["finalPath"]; has {
		t.Error("a missing path has a real path")
	}
}

// FILEDO-1188: a new zip, and names from a list.
func TestArchiveAddCreateAndNames(t *testing.T) {
	manyIsolate(t)
	manyWrite(t, "a.txt", "A")
	manyWrite(t, "b.txt", "B")
	manyWrite(t, "names.txt", "a.txt|one/first.txt\r\nb.txt | two/second.txt\r\n")
	if ans, code := manyDispatch(t, "archive", "add", "new.zip", "a.txt"); code != 11 || !strings.Contains(fmt.Sprint(ans.Next), "--create") {
		t.Errorf("without --create: exit %d: %+v", code, ans)
	}
	if ans, code := manyDispatch(t, "archive", "add", "new.zip", "--names-from", "names.txt", "--create"); code != 0 || ans.Data["created"] != true {
		t.Fatalf("exit %d: %+v", code, ans)
	}
	if ans, code := manyDispatch(t, "archive", "add", "new.zip", "a.txt", "--create"); code != 0 || ans.Data["created"] != false {
		t.Fatalf("second add: exit %d: %+v", code, ans)
	}
	zr, err := zip.OpenReader("new.zip")
	if err != nil {
		t.Fatal(err)
	}
	defer zr.Close()
	var got []string
	for _, f := range zr.File {
		r, err := f.Open()
		if err != nil {
			t.Fatal(err)
		}
		b, _ := io.ReadAll(r)
		got = append(got, f.Name+"="+string(b))
	}
	if want := "one/first.txt=A two/second.txt=B a.txt=A"; strings.Join(got, " ") != want {
		t.Errorf("entries %v, want %s", got, want)
	}
	manyWrite(t, "bad.txt", "a.txt\r\n")
	for _, args := range [][]string{{"new.zip", "--names-from", "bad.txt"}, {"new.zip", "b.txt", "--names-from", "names.txt"}, {"n.tar.gz", "b.txt", "--create"}} {
		if _, code := manyDispatch(t, append([]string{"archive", "add"}, args...)...); code != 10 {
			t.Errorf("%v: exit %d, want 10", args, code)
		}
	}
}

// FILEDO-1176: --max-bytes refuses before anything is written, and a forged
// size does not get past it.
func TestArchiveExtractMaxBytes(t *testing.T) {
	manyIsolate(t)
	manyWrite(t, `src\big.bin`, strings.Repeat("0", 200_000))
	manyWrite(t, `src\small.txt`, "1")
	for _, a := range [][]string{{"archive", "src", "to", "x.zip"}, {"archive", "src", "to", "x.tar.gz"}} {
		if ans, code := manyDispatch(t, a...); code != 0 {
			t.Fatalf("%v: exit %d: %+v", a, code, ans)
		}
	}
	for _, name := range []string{"x.zip", "x.tar.gz"} {
		if ans, code := manyDispatch(t, "archive", "extract", name, "to", "out", "--max-bytes", "100KB"); code != 10 {
			t.Errorf("%s: exit %d, want 10: %+v", name, code, ans)
		}
		if _, err := os.Stat("out"); err == nil {
			t.Errorf("%s: something was written", name)
		}
		if ans, code := manyDispatch(t, "archive", "extract", name, "to", "ok-"+name, "--max-bytes", "1MB", "--max-files", "2"); code != 0 {
			t.Errorf("%s below the cap: exit %d: %+v", name, code, ans)
		}
	}
	raw := []byte(manyRead(t, "x.zip"))
	size := []byte{0x40, 0x0d, 0x03, 0x00} // 200,000, in the local and the central header
	if bytes.Count(raw, size) == 0 {
		t.Fatal("the size is not in the zip")
	}
	if err := os.WriteFile("forged.zip", bytes.ReplaceAll(raw, size, []byte{9, 0, 0, 0}), 0o644); err != nil {
		t.Fatal(err)
	}
	if ans, code := manyDispatch(t, "archive", "extract", "forged.zip", "to", "forged", "--max-bytes", "100KB"); code == 0 {
		t.Errorf("the forged size passed: %+v", ans)
	}
	_ = filepath.Walk("forged", func(p string, fi os.FileInfo, err error) error {
		if err == nil && !fi.IsDir() && fi.Size() > 9 {
			t.Errorf("%s: %d bytes were written", p, fi.Size())
		}
		return nil
	})
}

// FILEDO-1163: this test program runs, and no program of the other name does.
func TestWaitForProcessName(t *testing.T) {
	manyIsolate(t)
	self := filepath.Base(os.Args[0])
	ans, code := manyDispatch(t, "wait", "--name", strings.ToUpper(self), "--timeout", "2s")
	if code != 0 || ans.Data["condition"] != "process-present" || len(ans.Data["processes"].([]interface{})) == 0 {
		t.Errorf("present: exit %d: %+v", code, ans)
	}
	if ans, code := manyDispatch(t, "wait", "--name", "no-such-*.exe", "--absent", "--timeout", "2s"); code != 0 {
		t.Errorf("absent: exit %d: %+v", code, ans)
	}
	if ans, code := manyDispatch(t, "wait", "--name", "no-such.exe", "--timeout", "200ms"); code != 2 || ans.Reason != reasonTimeout {
		t.Errorf("timeout: exit %d: %+v", code, ans)
	}
	if _, code := manyDispatch(t, "wait", "--name", "a.exe", "--pid", "4", "--timeout", "1s"); code != 10 {
		t.Errorf("with --pid: exit %d, want 10", code)
	}
}

// FILEDO-1161, FILEDO-1162.
func TestQuerySystemCaptionAndProcessCounts(t *testing.T) {
	manyIsolate(t)
	ans, code := manyDispatch(t, "query", "system")
	if caption, _ := ans.Data["osCaption"].(string); code != 0 || !strings.HasPrefix(caption, "Microsoft Windows ") {
		t.Errorf("exit %d, osCaption %q", code, caption)
	}
	ans, code = manyDispatch(t, "query", "processes", "--pid", fmt.Sprint(os.Getpid()), "--details")
	if code != 0 {
		t.Fatalf("exit %d: %+v", code, ans)
	}
	p := ans.Data["processes"].([]interface{})[0].(map[string]interface{})
	for _, k := range []string{"handleCount", "threadCount", "privateBytes"} {
		if n, _ := p[k].(float64); n < 1 {
			t.Errorf("%s is %v", k, p[k])
		}
	}
}

// FILEDO-1212: the compact list knows every name and option of the full one.
func TestCommandsCompact(t *testing.T) {
	h := newAppCmdHarness(t, testPipePath(t))
	type list struct {
		CliVersion string
		Families   []struct {
			Name       string
			Operations []struct {
				Name    string
				Options []string
			}
		}
		Commands []struct{ Name string }
	}
	read := func(args ...string) (l list, size int) {
		h.out.Reset()
		if code := runAppCmd(t, append([]string{"commands"}, args...)...); code != 0 {
			t.Fatalf("%v: exit %d", args, code)
		}
		size = h.out.Len()
		if err := json.Unmarshal(h.out.Bytes(), &l); err != nil {
			t.Fatal(err)
		}
		return l, size
	}
	full, fullSize := read("--json")
	compact, size := read("--json", "--compact")
	if fmt.Sprint(full) != fmt.Sprint(compact) || full.CliVersion == "" {
		t.Error("the compact list differs in its names or options")
	}
	t.Logf("%d of %d bytes", size, fullSize)
	if size > fullSize/4 {
		t.Errorf("compact is %d bytes, full %d", size, fullSize)
	}
}
