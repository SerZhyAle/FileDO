//go:build windows

package main

import (
	"os"
	"os/exec"
	"path/filepath"
	"testing"
	"time"
)

func TestFolderInfoKeepsModTime(t *testing.T) {
	dir := t.TempDir()
	if err := os.WriteFile(filepath.Join(dir, "x.txt"), []byte("x"), 0o644); err != nil {
		t.Fatal(err)
	}
	old := time.Date(2019, 6, 15, 12, 0, 0, 0, time.UTC)
	if err := os.Chtimes(dir, old, old); err != nil {
		t.Fatal(err)
	}
	for call := 1; call <= 2; call++ {
		info, err := getFolderInfo(dir, false)
		if err != nil {
			t.Fatal(err)
		}
		if !info.CanWrite || !info.ModTime.Equal(old) {
			t.Errorf("call %d: canWrite=%v modTime=%v", call, info.CanWrite, info.ModTime.UTC())
		}
	}
	st, err := os.Stat(dir)
	if err != nil {
		t.Fatal(err)
	}
	if !st.ModTime().Equal(old) {
		t.Errorf("info changed the folder: modTime=%v", st.ModTime().UTC())
	}
}

func TestDirAcceptsNewFileDenied(t *testing.T) {
	dir := t.TempDir()
	// *S-1-1-0 is Everyone; WD on a folder is "create files".
	if out, err := exec.Command("icacls", dir, "/deny", "*S-1-1-0:(WD)").CombinedOutput(); err != nil {
		t.Skipf("icacls: %v: %s", err, out)
	}
	defer exec.Command("icacls", dir, "/remove:d", "*S-1-1-0").Run()
	if dirAcceptsNewFile(dir) {
		t.Error("a folder that denies file creation reported writable")
	}
	if dirAcceptsNewFile(filepath.Join(dir, "missing")) {
		t.Error("a missing folder reported writable")
	}
}
