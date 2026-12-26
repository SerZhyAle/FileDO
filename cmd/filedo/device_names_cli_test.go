package main

import (
	"os"
	"path/filepath"
	"testing"
)

// A backup of a source tree with aux.c said Done and could not be restored
// (FILEDO-1177). A file called NUL could not be reached at all.
func TestDeviceNames_ComeBackFromABackup(t *testing.T) {
	src, wd := t.TempDir(), t.TempDir()
	files := []string{`aux.c`, `NUL`, `sub\con.txt`, `ok.txt`}
	x := `\\?\` + src + `\`
	if err := os.Mkdir(x+"sub", 0o755); err != nil {
		t.Fatal(err)
	}
	for _, f := range files {
		if err := os.WriteFile(x+f, []byte("bytes of "+f), 0o644); err != nil {
			t.Fatal(err)
		}
	}
	t.Cleanup(func() { os.RemoveAll(x[:len(x)-1]) })
	check := func(what, root string) {
		t.Helper()
		t.Cleanup(func() { os.RemoveAll(`\\?\` + root) })
		for _, f := range files {
			if b, err := os.ReadFile(`\\?\` + root + `\` + f); err != nil || string(b) != "bytes of "+f {
				t.Errorf("%s: %s holds %q (%v)", what, f, b, err)
			}
		}
	}
	zip := filepath.Join(wd, "b.zip")
	if out, code := run(t, wd, "backup", src, "to", zip, "y"); code != 0 {
		t.Fatalf("backup: exit %d\n%s", code, out)
	}
	fresh, used, picked := filepath.Join(wd, "fresh"), filepath.Join(wd, "used"), filepath.Join(wd, "picked")
	if out, code := run(t, wd, "restore", zip, "to", fresh, "y"); code != 0 {
		t.Errorf("restore: exit %d\n%s", code, out)
	}
	check("restore", fresh)
	if out, code := run(t, wd, "archive", "extract", zip, "to", picked); code != 0 {
		t.Errorf("extract: exit %d\n%s", code, out)
	}
	check("extract", picked)
	if err := os.Mkdir(used, 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(used, "mine"), nil, 0o644); err != nil {
		t.Fatal(err)
	}
	if out, code := run(t, wd, "restore", zip, "to", used, "into-existing", "y"); code != 0 {
		t.Errorf("restore into a used folder: exit %d\n%s", code, out)
	}
	check("restore into a used folder", used)
	if out, code := run(t, wd, "delete", fresh, "--permanent", "--yes"); code != 0 {
		t.Errorf("delete: exit %d\n%s", code, out)
	}
	if _, err := os.Lstat(fresh); !os.IsNotExist(err) {
		t.Errorf("the folder is still there: %v", err)
	}
}
