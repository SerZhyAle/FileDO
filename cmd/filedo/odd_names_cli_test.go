package main

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
)

var oddFiles = []string{`d\in`, `d.\in`, `f`, `f.`, `f `}

// oddTree is a folder where every name ending in a dot or a space has a sibling
// that an ordinary path would open in its place.
func oddTree(t *testing.T) string {
	t.Helper()
	root := filepath.Join(t.TempDir(), "src")
	x := `\\?\` + root
	for _, d := range []string{``, `\d`, `\d.`} {
		if err := os.Mkdir(x+d, 0o755); err != nil {
			t.Skipf("this volume does not take such names: %v", err)
		}
	}
	for _, f := range oddFiles {
		if err := os.WriteFile(x+`\`+f, []byte("bytes of "+f), 0o644); err != nil {
			t.Skipf("this volume does not take such names: %v", err)
		}
	}
	return root
}

func wantOddTree(t *testing.T, root string) {
	t.Helper()
	for _, f := range oddFiles {
		if b, err := os.ReadFile(`\\?\` + root + `\` + f); err != nil || string(b) != "bytes of "+f {
			t.Errorf("%q holds %q (%v)", f, b, err)
		}
	}
}

func TestOddNames_AreCountedMovedAndDeleted(t *testing.T) {
	src := oddTree(t)
	wd := t.TempDir()
	for _, args := range [][]string{{"sizes", src, "--full-walk"}, {"list", src, "--full-walk"}, {"hash", src}, {"text-info", src}} {
		out, code := run(t, wd, append(args, "--json")...)
		if code != 0 || !strings.Contains(out, `Files":5`) {
			t.Errorf("%s: exit %d, want 0 with 5 files\n%s", args[0], code, out)
		}
	}
	dst := filepath.Join(wd, "moved")
	if out, code := run(t, wd, "move", src, dst, "--yes"); code != 0 {
		t.Fatalf("move: exit %d\n%s", code, out)
	}
	wantOddTree(t, dst)
	if out, code := run(t, wd, "delete", dst, "--permanent", "--yes"); code != 0 {
		t.Fatalf("delete: exit %d\n%s", code, out)
	}
	if _, err := os.Lstat(dst); !os.IsNotExist(err) {
		t.Errorf("the folder is still there: %v", err)
	}
}

func TestOddNames_BackupSaysWhatItLeftOut(t *testing.T) {
	src := oddTree(t)
	wd := t.TempDir()
	zip := filepath.Join(wd, "b.zip")
	out, code := run(t, wd, "backup", src, "to", zip, "y")
	if code != 2 || !strings.Contains(out, "without 3 file(s)") {
		t.Errorf("backup: exit %d, want 2 and 3 left out\n%s", code, out)
	}
	back := filepath.Join(wd, "back")
	if out, code := run(t, wd, "restore", zip, "to", back, "y"); code != 0 {
		t.Fatalf("restore: exit %d\n%s", code, out)
	}
	for _, f := range []string{`d\in`, `f`} {
		if b, _ := os.ReadFile(filepath.Join(back, f)); string(b) != "bytes of "+f {
			t.Errorf("%s came back as %q", f, b)
		}
	}
	made := filepath.Join(wd, "a.zip")
	if out, code := run(t, wd, "archive", "create", made, src); code == 0 {
		t.Errorf("archive create packed names restore refuses\n%s", out)
	}
	if _, err := os.Lstat(made); err == nil {
		t.Error("a refused archive create left an archive")
	}
}

// Windows drops the ending from a `\\?\` path too when a program makes it
// absolute: `delete \\?\..\f.` took the file f beside it (FILEDO-1094).
func TestOddNames_ATypedLiteralPathIsTheFileNamed(t *testing.T) {
	src := oddTree(t)
	wd := t.TempDir()
	x := `\\?\` + src + `\`
	left := func(want string) {
		t.Helper()
		var got []string
		des, err := os.ReadDir(src)
		if err != nil {
			t.Fatal(err)
		}
		for _, d := range des {
			if !d.IsDir() {
				got = append(got, d.Name())
			}
		}
		if strings.Join(got, "|") != want {
			t.Errorf("left %q, want %q", got, want)
		}
	}
	for _, name := range []string{`f.`, `f `} {
		if out, code := run(t, wd, "copy", x+name, filepath.Join(wd, "one"), "replace", "--permanent"); code != 0 {
			t.Errorf("copy %q: exit %d\n%s", name, code, out)
		}
		if b, _ := os.ReadFile(filepath.Join(wd, "one")); string(b) != "bytes of "+name {
			t.Errorf("copy %q took %q", name, b)
		}
	}
	if out, code := run(t, wd, "delete", x+`f.`, "--permanent", "--yes"); code != 0 {
		t.Errorf("delete f.: exit %d\n%s", code, out)
	}
	left(`f|f `)
	if out, code := run(t, wd, "delete", x+`f `, "--permanent", "--yes"); code != 0 {
		t.Errorf("delete f with a space: exit %d\n%s", code, out)
	}
	left(`f`)
}
