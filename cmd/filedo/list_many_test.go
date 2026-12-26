//go:build windows

package main

import (
	"path/filepath"
	"testing"
)

// FILEDO-1179: many folders, one call; each entry names its folder.
func TestListManyFolders(t *testing.T) {
	wd := manyIsolate(t)
	t.Chdir(wd)
	manyWrite(t, `b\x.kt`, "12")
	manyWrite(t, `b\sub\deep.kt`, "1")
	manyWrite(t, `a\y.kt`, "1234")
	manyWrite(t, `a\z.txt`, "1")
	manyWrite(t, "l.txt", "b\r\n\r\nnone\r\na\r\n")
	manyWrite(t, "one.txt", "a\n")

	type entry struct{ root, path string }
	entries := func(d map[string]interface{}) (list []entry) {
		for _, f := range d["files"].([]interface{}) {
			m := f.(map[string]interface{})
			root, _ := m["root"].(string)
			list = append(list, entry{root, m["path"].(string)})
		}
		return list
	}
	same := func(name string, got []entry, want ...entry) {
		t.Helper()
		if len(got) != len(want) {
			t.Fatalf("%s: %v, want %v", name, got, want)
		}
		for i := range want {
			if got[i] != want[i] {
				t.Errorf("%s: entry %d is %v, want %v", name, i, got[i], want[i])
			}
		}
	}
	a, b := filepath.Join(wd, "a"), filepath.Join(wd, "b")

	ans, code := manyDispatch(t, "list", "b", "a", "--name", "*.kt", "--depth", "1")
	if code != 0 {
		t.Fatalf("exit %d: %+v", code, ans)
	}
	same("order given", entries(ans.Data), entry{b, "x.kt"}, entry{a, "y.kt"})

	ans, code = manyDispatch(t, "list", "b", "a", "--sort", "size", "--limit", "2")
	if code != 0 || ans.Data["truncated"] != true {
		t.Fatalf("exit %d: %+v", code, ans)
	}
	same("largest of all", entries(ans.Data), entry{a, "y.kt"}, entry{b, "x.kt"})

	ans, code = manyDispatch(t, "list", "--items-from", "l.txt", "--name", "*.kt")
	if code != 11 {
		t.Fatalf("a missing folder: exit %d, want 11: %+v", code, ans)
	}
	same("the rest is listed", entries(ans.Data), entry{b, "sub/deep.kt"}, entry{b, "x.kt"}, entry{a, "y.kt"})
	roots := ans.Data["roots"].([]interface{})
	for i, want := range []string{"listed", "missing", "listed"} {
		if got := roots[i].(map[string]interface{})["status"]; got != want {
			t.Errorf("root %d is %v, want %s", i, got, want)
		}
	}

	// A list of one line answers in the same shape as a longer one.
	ans, code = manyDispatch(t, "list", "--items-from", "one.txt", "--name", "*.kt")
	if code != 0 || ans.Data["root"] != nil {
		t.Fatalf("exit %d: %+v", code, ans)
	}
	same("one line", entries(ans.Data), entry{a, "y.kt"})

	// One folder on the command line keeps the answer it always had.
	ans, code = manyDispatch(t, "list", "a", "--name", "*.kt")
	if code != 0 || ans.Data["root"] != a || ans.Data["roots"] != nil {
		t.Fatalf("exit %d: %+v", code, ans)
	}
	same("one folder", entries(ans.Data), entry{"", "y.kt"})
}

// FILEDO-1165: a missing path is an answer.
func TestExists(t *testing.T) {
	wd := manyIsolate(t)
	t.Chdir(wd)
	manyWrite(t, `d\f.txt`, "123")
	manyWrite(t, "l.txt", "d\nd\\f.txt\n")
	ask := func(want []string, args ...string) {
		t.Helper()
		ans, code := manyDispatch(t, append([]string{"exists"}, args...)...)
		if code != 0 {
			t.Fatalf("%v: exit %d: %+v", args, code, ans)
		}
		paths := ans.Data["paths"].([]interface{})
		for i, kind := range want {
			p := paths[i].(map[string]interface{})
			if p["kind"] != kind || p["exists"] != (kind != "none") {
				t.Errorf("%v: %v, want %s", args, p, kind)
			}
		}
		if all := ans.Data["allExist"]; all != (ans.Numbers["missingPaths"] == float64(0)) {
			t.Errorf("%v: allExist %v with %v", args, all, ans.Numbers)
		}
	}
	ask([]string{"folder", "file", "none", "none"}, "d", `d\f.txt`, `d\f.txt\under`, `no\such`)
	ask([]string{"folder", "file"}, "--items-from", "l.txt")
	for _, args := range [][]string{{"exists"}, {"exists", "d", "--odd"}} {
		if _, code := manyDispatch(t, args...); code != 10 {
			t.Errorf("%v: exit %d, want 10", args, code)
		}
	}
}
