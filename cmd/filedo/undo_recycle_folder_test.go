//go:build windows

package main

import (
	"os"
	"path/filepath"
	"testing"
	"time"

	"golang.org/x/sys/windows"

	"filedo/fsx"
)

// FILEDO-1403: the bin folder is made when it is missing, and a shell that
// destroys what it should recycle gets no file of the user.
func TestRecycleBinFolderIsMadeAndTheShellIsTried(t *testing.T) {
	root, vol := directRecycleTestDir(t)
	sid := currentSID(t)
	vol.RecycleBinDir = filepath.Join(root, "$Recycle.Bin", sid)
	// The folder gets the rights Windows gives it: no delete for a plain user.
	// Its maker owns it, so take them back before TempDir is removed.
	t.Cleanup(func() {
		sd, err := windows.SecurityDescriptorFromString("D:(A;OICI;FA;;;" + sid + ")")
		if err != nil {
			t.Error(err)
			return
		}
		dacl, _, err := sd.DACL()
		if err == nil {
			err = windows.SetNamedSecurityInfo(filepath.Dir(vol.RecycleBinDir), windows.SE_FILE_OBJECT,
				windows.DACL_SECURITY_INFORMATION, nil, nil, dacl, nil)
		}
		if err != nil {
			t.Error(err)
		}
	})
	for range 2 { // the second time it is there
		if err := ensureRecycleBinDir(vol.RecycleBinDir); err != nil {
			t.Fatal(err)
		}
	}
	for _, p := range []string{filepath.Dir(vol.RecycleBinDir), vol.RecycleBinDir, filepath.Join(vol.RecycleBinDir, "desktop.ini")} {
		name, _ := windows.UTF16PtrFromString(p)
		const want = windows.FILE_ATTRIBUTE_HIDDEN | windows.FILE_ATTRIBUTE_SYSTEM
		if a, err := windows.GetFileAttributes(name); err != nil || a&want != want {
			t.Errorf("%s: attributes %#x, %v", p, a, err)
		}
	}
	blocked := filepath.Join(root, "file")
	if err := os.WriteFile(blocked, nil, 0o644); err != nil {
		t.Fatal(err)
	}
	if err := ensureRecycleBinDir(filepath.Join(blocked, sid)); err == nil {
		t.Error("a file in the place of the bin folder was accepted")
	}

	entries := func() int {
		t.Helper()
		in, err := os.ReadDir(vol.RecycleBinDir)
		if err != nil {
			t.Fatal(err)
		}
		return len(in)
	}
	was := entries()
	if tryShellBin(vol, root, func(p string) { _ = os.Remove(p) }) {
		t.Error("a shell that destroys was trusted")
	}
	if tryShellBin(vol, root, func(string) {}) {
		t.Error("a shell that does nothing was trusted")
	}
	if !tryShellBin(vol, root, func(p string) {
		if _, err := recycleByRename(vol, p); err != nil {
			t.Error(err)
		}
	}) {
		t.Error("a working shell was not trusted")
	}
	if n := entries(); n != was {
		t.Errorf("%d entries in the bin, %d before", n, was)
	}
	if left, _ := filepath.Glob(filepath.Join(root, "filedo-bin-check-*")); len(left) != 0 {
		t.Errorf("left behind: %v", left)
	}
}

// The old file was destroyed: the new version must not be thrown away as well.
func TestTheNewFileStaysWhenTheOldOneWasDestroyed(t *testing.T) {
	path := filepath.Join(t.TempDir(), "a.txt")
	p, err := fsx.CreatePartial(path)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := p.Write([]byte("new")); err != nil {
		t.Fatal(err)
	}
	if err := p.SyncAndClose(time.Time{}); err != nil {
		t.Fatal(err)
	}
	_ = notInBinError(path, "bin")
	p.Abort()
	if got, _ := os.ReadFile(path); string(got) != "new" {
		t.Fatalf("holds %q", got)
	}
}
