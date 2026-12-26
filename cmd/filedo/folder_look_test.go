//go:build windows

package main

import (
	"fmt"
	"os"
	"testing"

	"golang.org/x/sys/windows"

	"filedo/fsx"
)

// FILEDO-1226: a folder a copy, mirror or move creates looks like its source;
// a read-only one goes away with the undo and with the moved source.
func TestCreatedFoldersKeepTheirAttributes(t *testing.T) {
	const hidden, system, readonly = windows.FILE_ATTRIBUTE_HIDDEN, windows.FILE_ATTRIBUTE_SYSTEM, windows.FILE_ATTRIBUTE_READONLY
	was := sameVolumePath
	defer func() { sameVolumePath = was }()
	for name, args := range map[string][]string{
		"copy":            {"copy", "src", "dst"},
		"replace":         {"copy", "src", "dst", "replace"},
		"full only":       {"copy", "src", "dst", "--no-keep-empty-dirs"},
		"replace, full":   {"copy", "src", "dst", "replace", "--no-keep-empty-dirs"},
		"atomic, replace": {"copy", "src", "dst", "replace", "--no-keep-empty-dirs", "--atomic"},
		"permanent":       {"copy", "src", "dst", "--permanent"},
		"mirror":          {"mirror", "src", "dst", "--yes"},
		"move":            {"move", "src", "dst", "--yes"},
	} {
		t.Run(name, func(t *testing.T) {
			wd := manyIsolate(t)
			t.Chdir(wd)
			sameVolumePath = func(a, b string) bool { return false }
			looks := map[string]uint32{`src`: hidden, `src\deep`: 0, `src\deep\sys`: hidden | system, `src\ro`: readonly}
			for _, f := range []string{`src\deep\sys\a`, `src\ro\b`} {
				manyWrite(t, f, f)
			}
			for dir, look := range looks {
				fsx.SetFolderLook(dir, look)
			}
			// Undo and the end of the test must be able to remove them.
			defer func() {
				for _, d := range []string{`src\ro`, `dst\ro`} {
					_ = os.Chmod(d, 0o777)
				}
			}()
			ans, code := manyDispatch(t, args...)
			if code != 0 {
				t.Fatalf("exit %d: %+v", code, ans)
			}
			check := func(root string) {
				t.Helper()
				for dir, want := range looks {
					if got := fsx.FolderLook(root + dir[3:]); got != want {
						t.Errorf("%s: attributes %#x, want %#x", root+dir[3:], got, want)
					}
				}
			}
			check("dst")
			if name == "move" && fileExists("src") {
				t.Error("the source folder is still there")
			}
			id, ok := ans.Numbers["runId"]
			if !ok {
				return
			}
			if ans, code := manyDispatch(t, "undo", fmt.Sprint(id)); code != 0 {
				t.Fatalf("undo: exit %d: %+v", code, ans)
			}
			if fileExists("dst") {
				t.Error("the undo left dst")
			}
			check("src")
		})
	}
}

func TestExistingFolderKeepsItsOwnAttributes(t *testing.T) {
	wd := manyIsolate(t)
	t.Chdir(wd)
	manyWrite(t, `src\d\a`, "a")
	manyWrite(t, `dst\d\b`, "b")
	fsx.SetFolderLook(`src\d`, windows.FILE_ATTRIBUTE_HIDDEN)
	if ans, code := manyDispatch(t, "copy", "src", "dst"); code != 0 {
		t.Fatalf("exit %d: %+v", code, ans)
	}
	if got := fsx.FolderLook(`dst\d`); got != 0 {
		t.Errorf("attributes %#x, want none", got)
	}
	if got := fsx.FolderLook(`C:\`); got != 0 {
		t.Errorf("a drive root gave %#x", got)
	}
}
