package main

import (
	"archive/zip"
	"io"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
)

// FILEDO-0413: a list run of move, delete and archive lists a missing or
// refused item and goes on with the rest; a stopped list move resumes from its
// selection checkpoint.

func selectItemKinds(ans machineAnswer) map[string][]string {
	kinds := map[string][]string{}
	for _, it := range ans.Items {
		kinds[it.Kind] = append(kinds[it.Kind], strings.ToLower(it.Path))
	}
	return kinds
}

func selectHasItem(kinds map[string][]string, kind, path string) bool {
	for _, p := range kinds[kind] {
		if strings.EqualFold(p, path) {
			return true
		}
	}
	return false
}

func TestMoveItemsFromMissingListedOthersMoved(t *testing.T) {
	wd := manyIsolate(t)
	a := filepath.Join(wd, "a.txt")
	b := filepath.Join(wd, "sub", "b.txt")
	gone := filepath.Join(wd, "gone.txt")
	manyWrite(t, a, "a")
	manyWrite(t, b, "b")
	lst := filepath.Join(wd, "l.txt")
	manyWrite(t, lst, strings.Join([]string{a, gone, b}, "\n"))
	dst := filepath.Join(wd, "dst")

	ans, code := manyDispatch(t, "move", "--items-from", lst, "to", dst, "--yes")
	if code != 11 {
		t.Fatalf("move with one missing item exit %d, want 11: %+v", code, ans)
	}
	if manyRead(t, filepath.Join(dst, "a.txt")) != "a" || manyRead(t, filepath.Join(dst, "b.txt")) != "b" {
		t.Fatal("the present items were not moved")
	}
	if !selectHasItem(selectItemKinds(ans), "missing", gone) {
		t.Fatalf("items = %+v, want %s listed missing", ans.Items, gone)
	}
}

func TestMoveItemsFromOneItemLandsInsideTheFolder(t *testing.T) {
	wd := manyIsolate(t)
	a := filepath.Join(wd, "a.txt")
	manyWrite(t, a, "a")
	lst := filepath.Join(wd, "l.txt")
	manyWrite(t, lst, a+"\n"+filepath.Join(wd, "gone.txt"))
	dst := filepath.Join(wd, "dst")
	if _, code := manyDispatch(t, "move", "--items-from", lst, dst, "--yes"); code != 11 {
		t.Fatalf("exit %d, want 11", code)
	}
	if manyRead(t, filepath.Join(dst, "a.txt")) != "a" {
		t.Fatal("the only present item was not moved into the destination folder")
	}
}

// A junction in the list goes as a link and its target stays whole (FILEDO-1361).
func TestDeleteItemsFromLinkAndMissingListedOthersDeleted(t *testing.T) {
	wd := manyIsolate(t)
	a := filepath.Join(wd, "a.txt")
	c := filepath.Join(wd, "c.txt")
	manyWrite(t, a, "a")
	manyWrite(t, c, "c")
	inner := filepath.Join(wd, "inner")
	manyWrite(t, filepath.Join(inner, "keep.txt"), "keep")
	link := filepath.Join(wd, "link")
	if out, err := exec.Command("cmd", "/c", "mklink", "/J", link, inner).CombinedOutput(); err != nil {
		t.Skipf("mklink /J: %v %s", err, out)
	}
	gone := filepath.Join(wd, "gone.txt")
	lst := filepath.Join(wd, "l.txt")
	manyWrite(t, lst, strings.Join([]string{a, link, gone, c}, "\n"))

	ans, code := manyDispatch(t, "delete", "--items-from", lst, "--permanent", "--yes")
	if code != 11 {
		t.Fatalf("delete exit %d, want 11 (the missing item's class): %+v", code, ans)
	}
	for _, p := range []string{a, c, link} {
		if _, err := os.Lstat(p); !os.IsNotExist(err) {
			t.Fatalf("%s survived the delete", p)
		}
	}
	if manyRead(t, filepath.Join(inner, "keep.txt")) != "keep" {
		t.Fatal("the junction's target lost a file")
	}
	kinds := selectItemKinds(ans)
	if !selectHasItem(kinds, "missing", gone) || selectHasItem(kinds, "refused", link) {
		t.Fatalf("items = %+v, want only %s missing", ans.Items, gone)
	}
}

func TestDeleteItemsFromUnmatchedMaskListedOthersDeleted(t *testing.T) {
	wd := manyIsolate(t)
	a := filepath.Join(wd, "a.txt")
	manyWrite(t, a, "a")
	mask := filepath.Join(wd, "*.nomatch")
	lst := filepath.Join(wd, "l.txt")
	manyWrite(t, lst, mask+"\n"+a)
	ans, code := manyDispatch(t, "delete", "--items-from", lst, "--permanent", "--yes")
	if code != 11 || !selectHasItem(selectItemKinds(ans), "missing", mask) {
		t.Fatalf("exit %d items %+v, want 11 and the mask listed missing", code, ans.Items)
	}
	if _, err := os.Lstat(a); !os.IsNotExist(err) {
		t.Fatalf("%s survived the delete", a)
	}
}

func TestDeleteItemsFromEveryItemMissingStillFails(t *testing.T) {
	wd := manyIsolate(t)
	lst := filepath.Join(wd, "l.txt")
	manyWrite(t, lst, filepath.Join(wd, "x.txt")+"\n"+filepath.Join(wd, "y.txt"))
	ans, code := manyDispatch(t, "delete", "--items-from", lst, "--permanent", "--yes")
	if code != 11 || len(selectItemKinds(ans)["missing"]) != 2 {
		t.Fatalf("exit %d items %+v, want 11 and two missing items", code, ans.Items)
	}
}

func TestArchiveItemsFromMissingListedOthersPacked(t *testing.T) {
	wd := manyIsolate(t)
	a := filepath.Join(wd, "a.txt")
	b := filepath.Join(wd, "b.txt")
	manyWrite(t, a, "hello-a")
	manyWrite(t, b, "hello-b")
	gone := filepath.Join(wd, "gone.txt")
	lst := filepath.Join(wd, "l.txt")
	manyWrite(t, lst, strings.Join([]string{a, gone, b}, "\n"))
	zipPath := filepath.Join(wd, "out", "bundle.zip")
	if err := os.MkdirAll(filepath.Dir(zipPath), 0o755); err != nil {
		t.Fatal(err)
	}

	ans, code := manyDispatch(t, "archive", "--items-from", lst, "to", zipPath, "--yes")
	if code != 11 {
		t.Fatalf("archive exit %d, want 11: %+v", code, ans)
	}
	zr, err := zip.OpenReader(zipPath)
	if err != nil {
		t.Fatal(err)
	}
	defer zr.Close()
	entries := map[string]string{}
	for _, f := range zr.File {
		rc, err := f.Open()
		if err != nil {
			t.Fatal(err)
		}
		body, _ := io.ReadAll(rc)
		rc.Close()
		entries[f.Name] = string(body)
	}
	if entries["a.txt"] != "hello-a" || entries["b.txt"] != "hello-b" {
		t.Fatalf("entries = %v", entries)
	}
	if !selectHasItem(selectItemKinds(ans), "missing", gone) {
		t.Fatalf("items = %+v, want %s missing", ans.Items, gone)
	}
}

// moveSelectionFixture writes three items and their list file.
func moveSelectionFixture(t *testing.T, wd string) (lst string, items []string, dst string) {
	t.Helper()
	for _, n := range []string{"one.txt", "two.txt", "three.txt"} {
		p := filepath.Join(wd, "src", n)
		manyWrite(t, p, n)
		items = append(items, p)
	}
	lst = filepath.Join(wd, "l.txt")
	manyWrite(t, lst, strings.Join(items, "\n"))
	dst = filepath.Join(wd, "dst")
	if err := os.MkdirAll(dst, 0o755); err != nil {
		t.Fatal(err)
	}
	return lst, items, dst
}

// stoppedMoveOf records what a stopped list move leaves behind: the engine
// moved the first item and stopped.
func stoppedMoveOf(t *testing.T, items []string, dst string, moved int) {
	t.Helper()
	restore := beginListSelection("move")
	defer restore()
	_, finish := prepareMoveSelection(items, dst, false, false)
	for _, p := range items[:moved] {
		if err := os.Rename(p, filepath.Join(dst, filepath.Base(p))); err != nil {
			t.Fatal(err)
		}
	}
	finish()
}

func TestMoveItemsFromResumeSkipsFinishedItems(t *testing.T) {
	wd := manyIsolate(t)
	lst, items, dst := moveSelectionFixture(t, wd)
	stoppedMoveOf(t, items, dst, 1)

	ans, code := manyDispatch(t, "move", "--items-from", lst, "to", dst, "--resume", "--yes")
	if code != 0 {
		t.Fatalf("resumed move exit %d, want 0: %+v", code, ans)
	}
	if len(ans.Items) != 0 {
		t.Fatalf("a finished item was listed: %+v", ans.Items)
	}
	if n, _ := ans.Numbers["itemsResumed"].(float64); n != 1 {
		t.Fatalf("itemsResumed = %v, want 1", ans.Numbers["itemsResumed"])
	}
	for _, p := range items {
		if manyRead(t, filepath.Join(dst, filepath.Base(p))) != filepath.Base(p) {
			t.Fatalf("%s did not arrive", p)
		}
	}
	cp, err := checkpointPath(moveSelectionCheckpointKind, moveSelectionKey(dst, items))
	if err != nil {
		t.Fatal(err)
	}
	if _, err := os.Stat(cp); !os.IsNotExist(err) {
		t.Fatalf("the finished selection left its checkpoint: %v", err)
	}
}

func TestMoveSelectionNeverCountsAnItemMissingBeforeTheRun(t *testing.T) {
	wd := manyIsolate(t)
	lst, items, dst := moveSelectionFixture(t, wd)
	// The second item was gone before the first run, and a file of its name
	// already sits in the destination: neither makes it finished.
	if err := os.Rename(items[1], filepath.Join(dst, filepath.Base(items[1]))); err != nil {
		t.Fatal(err)
	}
	stoppedMoveOf(t, items, dst, 1)

	ans, code := manyDispatch(t, "move", "--items-from", lst, "to", dst, "--resume", "--yes")
	if code != 11 {
		t.Fatalf("resumed move exit %d, want 11: %+v", code, ans)
	}
	kinds := selectItemKinds(ans)
	if !selectHasItem(kinds, "missing", items[1]) || selectHasItem(kinds, "missing", items[0]) {
		t.Fatalf("items = %+v, want only %s missing", ans.Items, items[1])
	}
	if manyRead(t, filepath.Join(dst, "three.txt")) != "three.txt" {
		t.Fatal("the remaining item was not moved")
	}
}

func TestMoveItemsFromWithoutResumeListsAFinishedItemMissing(t *testing.T) {
	wd := manyIsolate(t)
	lst, items, dst := moveSelectionFixture(t, wd)
	stoppedMoveOf(t, items, dst, 1)
	ans, code := manyDispatch(t, "move", "--items-from", lst, "to", dst, "--yes")
	if code != 11 || !selectHasItem(selectItemKinds(ans), "missing", items[0]) {
		t.Fatalf("exit %d items %+v: without --resume the moved item is missing", code, ans.Items)
	}
}
