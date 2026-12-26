package main

import (
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
)

// denyListing takes the right to list dir away from everyone until the test ends.
func denyListing(t *testing.T, dir string) {
	t.Helper()
	if out, err := exec.Command("icacls", dir, "/deny", "*S-1-1-0:(RD)").CombinedOutput(); err != nil {
		t.Skipf("icacls: %v %s", err, out)
	}
	t.Cleanup(func() { exec.Command("icacls", dir, "/remove:d", "*S-1-1-0").Run() })
	if _, err := os.ReadDir(dir); err == nil {
		t.Skip("this account reads the folder in spite of the denial")
	}
}

// One folder that cannot be read refused the whole call (FILEDO-1086).
func TestDeleteLeavesOutWhatItCannotRead(t *testing.T) {
	wd := t.TempDir()
	mk := func(name string) string {
		p := filepath.Join(wd, name)
		if err := os.MkdirAll(p, 0o755); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(filepath.Join(p, "f"), []byte("x"), 0o644); err != nil {
			t.Fatal(err)
		}
		return p
	}
	a, shut1, b, shut2 := mk("a"), mk("shut1"), mk("b"), mk("shut2")
	denyListing(t, shut1)
	denyListing(t, shut2)

	out, code := run(t, wd, "delete", a, filepath.Join(wd, "none"), "--permanent", "--yes", "--json")
	if _, err := os.Stat(a); code != 11 || err != nil {
		t.Errorf("a missing target: exit %d (want 11, nothing deleted: %v)\n%s", code, err, out)
	}
	out, code = run(t, wd, "delete", shut1, "--permanent", "--yes", "--json")
	if code != 12 || !strings.Contains(out, "cannot inspect folder") {
		t.Errorf("one unreadable target: exit %d, want 12\n%s", code, out)
	}
	out, code = run(t, wd, "delete", a, shut1, b, shut2, "--permanent", "--yes", "--json")
	if code != 2 || !strings.Contains(out, `"itemsRefused":2`) || !strings.Contains(out, `"deletedFiles":2`) ||
		!strings.Contains(out, `shut1"`) || !strings.Contains(out, `shut2"`) {
		t.Errorf("exit %d, want 2 with two refused items and 2 files deleted\n%s", code, out)
	}
	for p, want := range map[string]bool{a: false, b: false, shut1: true, shut2: true} {
		if _, err := os.Stat(p); (err == nil) != want {
			t.Errorf("%s: %v, want it there: %v", p, err, want)
		}
	}
}

func TestBackupSaysWhenItAddsTheExtension(t *testing.T) {
	wd := t.TempDir()
	src := filepath.Join(wd, "s")
	if err := os.MkdirAll(src, 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(src, "f"), []byte("x"), 0o644); err != nil {
		t.Fatal(err)
	}
	out, code := run(t, wd, "backup", src, "to", filepath.Join(wd, "work"), "y", "--json")
	if code != 0 || !strings.Contains(out, `"requestedPath":`) || !strings.Contains(out, "gets one") {
		t.Errorf("exit %d, want 0 and the changed name told\n%s", code, out)
	}
	if _, err := os.Stat(filepath.Join(wd, "work.zip")); err != nil {
		t.Error(err)
	}
	out, code = run(t, wd, "backup", src, "to", filepath.Join(wd, "named.zip"), "y", "--json")
	if code != 0 || strings.Contains(out, "requestedPath") {
		t.Errorf("exit %d, a name kept as given needs no remark\n%s", code, out)
	}
}
