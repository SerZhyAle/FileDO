package main

import (
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func undoRunCount(t *testing.T, wd string) int {
	t.Helper()
	runs, _ := os.ReadDir(filepath.Join(wd, "state", "undo"))
	n := 0
	for _, e := range runs {
		if strings.HasPrefix(e.Name(), "run-") {
			n++
		}
	}
	return n
}

// The files of a list are replaced in one undo run (FILEDO-1203); what is no
// plain file, is missing or fails has its own turn and its own line.
func TestCopyManyReplaceIsOneUndoRun(t *testing.T) {
	wd := manyIsolate(t)
	src, dst := filepath.Join(wd, "src"), filepath.Join(wd, "dst")
	var lines []string
	for i := range 150 {
		p := filepath.Join(src, fmt.Sprintf("m%d", i%3), fmt.Sprintf("f%d.txt", i))
		manyWrite(t, p, fmt.Sprint("new body ", i))
		lines = append(lines, p)
	}
	manyWrite(t, filepath.Join(dst, "m0", "f0.txt"), "old")
	manyWrite(t, filepath.Join(dst, "m1", "f1.txt"), "older text")
	same := filepath.Join(dst, "m2", "f2.txt")
	manyWrite(t, same, "new body 2")
	info, err := os.Stat(lines[2])
	if err != nil {
		t.Fatal(err)
	}
	if err := os.Chtimes(same, info.ModTime(), info.ModTime()); err != nil {
		t.Fatal(err)
	}
	lst := filepath.Join(wd, "l.txt")
	manyWrite(t, lst, strings.Join(lines, "\n"))

	ans, code := manyDispatch(t, "copy", "--items-from", lst, dst, "--keep-tree", "--base-root", src, "replace")
	if code != 0 {
		t.Fatalf("exit %d: %+v", code, ans)
	}
	for key, want := range map[string]string{"items": "150", "itemsCopied": "150", "replacedFiles": "2", "copiedFiles": "147", "alreadyThereFiles": "1"} {
		if got := fmt.Sprint(ans.Numbers[key]); got != want {
			t.Errorf("%s = %s, want %s", key, got, want)
		}
	}
	for i, p := range lines {
		rel, _ := filepath.Rel(src, p)
		if got := manyRead(t, filepath.Join(dst, rel)); got != fmt.Sprint("new body ", i) {
			t.Fatalf("%s = %q", rel, got)
		}
	}
	if n := undoRunCount(t, wd); n != 1 {
		t.Errorf("150 items opened %d undo runs, want 1", n)
	}
	if ans.Undo == nil {
		t.Fatal("no undo in the answer")
	}
	if _, code := manyDispatch(t, "undo", fmt.Sprint(ans.Undo.RunID)); code != 0 {
		t.Fatalf("undo exit %d", code)
	}
	if a, b := manyRead(t, filepath.Join(dst, "m0", "f0.txt")), manyRead(t, filepath.Join(dst, "m1", "f1.txt")); a != "old" || b != "older text" {
		t.Errorf("after undo: %q, %q", a, b)
	}
	if _, err := os.Stat(filepath.Join(dst, "m0", "f3.txt")); !os.IsNotExist(err) {
		t.Errorf("a created file is still there after undo: %v", err)
	}
}

func TestCopyManyReplaceReportsWhatFails(t *testing.T) {
	wd := manyIsolate(t)
	src, dst := filepath.Join(wd, "src"), filepath.Join(wd, "dst")
	var lines []string
	for i := range 40 {
		p := filepath.Join(src, fmt.Sprintf("f%d.txt", i))
		manyWrite(t, p, fmt.Sprint("body ", i))
		lines = append(lines, p)
	}
	tree := filepath.Join(src, "tree")
	manyWrite(t, filepath.Join(tree, "in.txt"), "in")
	missing := filepath.Join(src, "gone.txt")
	lst := filepath.Join(wd, "l.txt")
	manyWrite(t, lst, strings.Join(append([]string{tree, missing}, lines...), "\n"))
	for _, n := range []int{5, 30} {
		held := filepath.Join(dst, fmt.Sprintf("f%d.txt", n))
		manyWrite(t, held, "held")
		defer holdExclusively(t, held)()
	}

	ans, code := manyDispatch(t, "copy", "--items-from", lst, dst, "replace", "--permanent")
	if code == 0 {
		t.Fatalf("two held targets and a missing source still exited 0: %+v", ans)
	}
	for key, want := range map[string]string{"itemsCopied": "39", "itemsMissing": "1", "itemsFailed": "2", "copiedFiles": "39"} {
		if got := fmt.Sprint(ans.Numbers[key]); got != want {
			t.Errorf("%s = %s, want %s", key, got, want)
		}
	}
	if ans.Undo != nil && ans.Undo.Available || fmt.Sprint(ans.Data["undoable"]) != "false" {
		t.Errorf("a --permanent copy offers an undo: %+v", ans.Undo)
	}
	for i, p := range lines {
		if i == 5 || i == 30 {
			continue
		}
		if got := manyRead(t, filepath.Join(dst, filepath.Base(p))); got != fmt.Sprint("body ", i) {
			t.Fatalf("%s = %q", p, got)
		}
	}
	if got := manyRead(t, filepath.Join(dst, "tree", "in.txt")); got != "in" {
		t.Errorf("the folder of the list: %q", got)
	}
	lines2 := map[string]int{}
	for _, it := range ans.Items {
		if it.Kind == "failed" || it.Kind == "missing" {
			lines2[strings.ToLower(filepath.Base(it.Path))]++
		}
	}
	if lines2["gone.txt"] != 1 || lines2["f5.txt"] == 0 || lines2["f30.txt"] == 0 {
		t.Errorf("the answer lists %v", lines2)
	}
}

// An item that writes what a later one reads keeps its place in the order.
func TestCopyManyReplaceKeepsAnOrderThatCounts(t *testing.T) {
	wd := manyIsolate(t)
	one, two := filepath.Join(wd, "one", "x.txt"), filepath.Join(wd, "two", "x.txt")
	manyWrite(t, one, "first")
	manyWrite(t, two, "second")
	three := filepath.Join(wd, "two", "y.txt")
	manyWrite(t, three, "y")
	if _, code := manyDispatch(t, "copy", one, three, filepath.Join(wd, "two"), "replace"); code == 0 {
		t.Fatal("a file copied onto itself exited 0")
	}
	if got := manyRead(t, two); got != "first" {
		t.Errorf("two\\x.txt = %q", got)
	}
}
