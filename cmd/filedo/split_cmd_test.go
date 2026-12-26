//go:build windows

package main

import (
	"bytes"
	"math/rand"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"testing"
	"time"
)

// FILEDO-1073: split and combine - a round trip with undo, every refusal, and
// nothing left behind by a run that failed.

func splitSource(t *testing.T, size int) (dir, file string, data []byte) {
	t.Helper()
	t.Setenv("LOCALAPPDATA", t.TempDir())
	dir = t.TempDir()
	file = filepath.Join(dir, "фильм one.mkv")
	data = make([]byte, size)
	rand.New(rand.NewSource(1)).Read(data)
	if err := os.WriteFile(file, data, 0o644); err != nil {
		t.Fatal(err)
	}
	old := time.Date(2020, 2, 3, 4, 5, 6, 0, time.UTC)
	if err := os.Chtimes(file, old, old); err != nil {
		t.Fatal(err)
	}
	return dir, file, data
}

func folderNames(t *testing.T, dir string) string {
	t.Helper()
	entries, err := os.ReadDir(dir)
	if err != nil {
		t.Fatal(err)
	}
	var names []string
	for _, e := range entries {
		names = append(names, e.Name())
	}
	return strings.Join(names, "|")
}

func wantCode(t *testing.T, want int, part string, args ...string) {
	t.Helper()
	_, raw, code := runJSONDispatch(t, append(args, "--json")...)
	if code != want || !strings.Contains(raw, part) {
		t.Fatalf("%v: code=%d, want %d with %q: %s", args, code, want, part, raw)
	}
}

func undoLast(t *testing.T, verb string) {
	t.Helper()
	runs, _, _, err := listUndoRuns(20, true)
	if err != nil {
		t.Fatal(err)
	}
	for _, r := range runs {
		if r.Operation == verb {
			wantCode(t, 0, "", "undo", strconv.FormatInt(r.RunID, 10))
			return
		}
	}
	t.Fatalf("no undo run of %s", verb)
}

func TestSplitCombineRoundTrip(t *testing.T) {
	defer func(m RunModes) { pendingRunModes = m }(pendingRunModes)
	for _, verified := range []bool{false, true} {
		pendingRunModes.Verified = false // main takes --verified off the line
		dir, file, data := splitSource(t, 2_500_000)
		parts, back := filepath.Join(dir, "new", "parts"), filepath.Join(dir, "back")
		if err := os.Mkdir(back, 0o755); err != nil {
			t.Fatal(err)
		}
		wantCode(t, 0, `"partCount":3`, "split", file, parts, "--size", "1000000", "--dry-run")
		if fileExists(filepath.Join(dir, "new")) {
			t.Fatal("dry run made a folder")
		}
		pendingRunModes.Verified = verified
		wantCode(t, 0, `"partCount":3`, "split", file, parts, "--size=1000000")
		if got, want := folderNames(t, parts), "фильм one.mkv.001|фильм one.mkv.002|фильм one.mkv.003|фильм one.mkv.parts.sha256"; got != want {
			t.Fatalf("parts: %s", got)
		}
		// An ordinary check of the list covers the parts.
		pendingRunModes.Verified = false
		wantCode(t, 0, "", "hash", filepath.Join(parts, "фильм one.mkv.002"), "--check", filepath.Join(parts, "фильм one.mkv.parts.sha256"))
		pendingRunModes.Verified = verified
		to := filepath.Join(back, "фильм one.mkv")
		for _, from := range []string{"фильм one.mkv.001", "фильм one.mkv.002", "фильм one.mkv.parts.sha256"} {
			wantCode(t, 0, `"checkedAgainstList":true`, "combine", filepath.Join(parts, from), back)
			got, err := os.ReadFile(to)
			if err != nil || !bytes.Equal(got, data) {
				t.Fatalf("combined from %s: %d bytes, %v", from, len(got), err)
			}
			a, _ := os.Stat(file)
			if b, _ := os.Stat(to); !a.ModTime().Equal(b.ModTime()) {
				t.Fatalf("date %v, want %v", b.ModTime(), a.ModTime())
			}
			pendingRunModes.Verified = false
			undoLast(t, "combine")
			pendingRunModes.Verified = verified
			if fileExists(to) {
				t.Fatal("undo left the combined file")
			}
		}
		pendingRunModes.Verified = false
		undoLast(t, "split")
		if fileExists(filepath.Join(dir, "new")) {
			t.Fatal("undo left the parts or their folder")
		}
		if got, err := os.ReadFile(file); err != nil || !bytes.Equal(got, data) {
			t.Fatal("the original changed")
		}
	}
}

func TestSplitRefusals(t *testing.T) {
	dir, file, _ := splitSource(t, 3000)
	before := folderNames(t, dir)
	wantCode(t, 10, "--size", "split", file)
	wantCode(t, 10, "not a part size", "split", file, "--size", "big")
	wantCode(t, 10, "at least 1 byte", "split", file, "--size", "0")
	wantCode(t, 10, "unknown option", "split", file, "--sise", "1000")
	wantCode(t, 10, "nothing to split", "split", file, "--size", "fat32")
	wantCode(t, 10, "nothing to split", "split", file, "--size", "3000")
	wantCode(t, 10, "is a folder", "split", dir, "--size", "1000")
	wantCode(t, 11, "does not exist", "split", file+"x", "--size", "1000")
	if got := folderNames(t, dir); got != before {
		t.Fatalf("a refusal wrote something: %s", got)
	}

	// Any taken name stops it before the first byte.
	for _, taken := range []string{file + ".003", file + partsListSuffix} {
		if err := os.WriteFile(taken, []byte("mine"), 0o644); err != nil {
			t.Fatal(err)
		}
		wantCode(t, 10, `"reason":"conflict"`, "split", file, "--size", "1000")
		if got, _ := os.ReadFile(taken); string(got) != "mine" || fileExists(file+".001") {
			t.Fatal("a taken name was replaced or parts were left")
		}
		os.Remove(taken)
	}
	big := filepath.Join(dir, "big")
	if err := os.WriteFile(big, make([]byte, splitMaxParts+1), 0o644); err != nil {
		t.Fatal(err)
	}
	wantCode(t, 10, "larger --size", "split", big, "--size", "1")
}

func TestCombineRefusals(t *testing.T) {
	dir, file, data := splitSource(t, 3500)
	name := filepath.Base(file)
	parts, back := filepath.Join(dir, "p"), filepath.Join(dir, "b", "deep")
	first, second := filepath.Join(parts, name+".001"), filepath.Join(parts, name+".002")
	last, list := filepath.Join(parts, name+".004"), filepath.Join(parts, name+partsListSuffix)
	wantCode(t, 0, "", "split", file, parts, "--size", "1000")

	wantCode(t, 10, `"reason":"conflict"`, "combine", first, dir) // the original is there
	wantCode(t, 10, "is a folder", "combine", parts, back)
	large := filepath.Join(dir, "large.bin")
	if err := os.WriteFile(large, make([]byte, 5<<20), 0o644); err != nil {
		t.Fatal(err)
	}
	wantCode(t, 10, "neither", "combine", large, back)

	change := func(path string, b []byte) func() {
		old, err := os.ReadFile(path)
		if err != nil {
			t.Fatal(err)
		}
		if b == nil {
			os.Remove(path)
		} else if err := os.WriteFile(path, b, 0o644); err != nil {
			t.Fatal(err)
		}
		return func() { os.WriteFile(path, old, 0o644) }
	}
	for _, c := range []struct {
		title, path, want string
		data              []byte
		code              int
	}{
		{"a missing part", second, "mkv.002", nil, 11},
		{"the missing last part", last, "mkv.004", nil, 11},
		{"a changed part", second, "mkv.002", make([]byte, 1000), 1},
		{"a cut part", last, "mkv.004", []byte("short"), 1},
	} {
		undo := change(c.path, c.data)
		for _, from := range []string{first, list} {
			wantCode(t, c.code, c.want, "combine", from, back)
		}
		if fileExists(filepath.Join(dir, "b")) {
			t.Fatalf("%s: something was left behind", c.title)
		}
		undo()
	}

	// A list whose parts are right but whose whole file is not.
	text, _ := os.ReadFile(list)
	undo := change(list, bytes.Replace(text, []byte("# sha256: "), []byte("# sha256: "+strings.Repeat("0", 64)+"\n# x: "), 1))
	wantCode(t, 1, "differs from the original", "combine", first, back)
	undo()

	// Without a list a gap is still named, and the result says it is unchecked.
	os.Remove(list)
	undo = change(second, nil)
	wantCode(t, 11, "mkv.002", "combine", first, back)
	undo()
	wantCode(t, 0, `"warning":"no checksum list`, "combine", first, back) // a name without an extension is a folder
	if got, err := os.ReadFile(filepath.Join(back, name)); err != nil || !bytes.Equal(got, data) {
		t.Fatalf("combined without a list: %d bytes, %v", len(got), err)
	}
	wantCode(t, 0, "", "combine", first, filepath.Join(back, "other.name"))
	undo = change(second, []byte("short"))
	wantCode(t, 0, "another size", "combine", first, filepath.Join(back, "odd"))
	undo()
	os.Remove(second)
	os.Remove(last)
	os.Remove(filepath.Join(parts, name+".003"))
	wantCode(t, 11, "only one part", "combine", first, filepath.Join(back, "one"))
}

func TestCombineRefusesANameThatIsAPath(t *testing.T) {
	dir, _, _ := splitSource(t, 10)
	list := filepath.Join(dir, "evil.sha256")
	sum := strings.Repeat("0", 64)
	for _, name := range []string{`..\out`, `C:\out`, "a:b"} {
		if err := os.WriteFile(list, []byte(partsListMark+"\n# name: "+name+"\n"+sum+"  "+name+".001\n"), 0o644); err != nil {
			t.Fatal(err)
		}
		wantCode(t, 10, "", "combine", list)
	}
}

func TestSplitWithoutAList(t *testing.T) {
	dir, file, _ := splitSource(t, 2500)
	parts := filepath.Join(dir, "p")
	wantCode(t, 0, `"undoable":false`, "split", file, parts, "--size", "1000", "--no-checksum", "--no-undo")
	if got := folderNames(t, parts); strings.Contains(got, "sha256") || strings.Count(got, "|") != 2 {
		t.Fatalf("parts: %s", got)
	}
}

// FILEDO-1278: the parts of such a file have no name that Windows takes.
func TestSplitRefusesANameTooLongForItsParts(t *testing.T) {
	t.Setenv("FILEDO_STATE_DIR", t.TempDir())
	dir := t.TempDir()
	src := filepath.Join(dir, strings.Repeat("n", 251)+".txt")
	if err := os.WriteFile(src, []byte("12345678"), 0o644); err != nil {
		t.Fatal(err)
	}
	ans, raw, code := runJSONDispatch(t, "split", src, "--size", "4B", "--json")
	if code != 10 || !strings.Contains(ans.Message, "too long") {
		t.Fatalf("code=%d raw=%s", code, raw)
	}
	if left, _ := os.ReadDir(dir); len(left) != 1 {
		t.Fatalf("something was written: %v", left)
	}
}
