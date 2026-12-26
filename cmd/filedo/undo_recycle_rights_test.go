//go:build windows

package main

import (
	"os"
	"os/exec"
	"path/filepath"
	"testing"

	"golang.org/x/sys/windows"

	"filedo/fsx"
)

func setRights(t *testing.T, path string, args ...string) {
	t.Helper()
	if out, err := exec.Command("icacls", append([]string{path}, args...)...).CombinedOutput(); err != nil {
		t.Fatalf("icacls %s: %v %s", path, err, out)
	}
}

func rightsOf(t *testing.T, path string) string {
	t.Helper()
	sd, err := windows.GetNamedSecurityInfo(path, windows.SE_FILE_OBJECT, windows.DACL_SECURITY_INFORMATION)
	if err != nil {
		t.Fatal(err)
	}
	return sd.String()
}

// FILEDO-1399: what the shell took to the bin comes back with the rights of its
// folder, and nothing else changes.
func TestUndoGivesBackTheRightsOfTheFolder(t *testing.T) {
	root, err := fsx.Resolve(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	const guests, service = "*S-1-5-32-546", "*S-1-5-19"
	bin, home, outside := filepath.Join(root, "bin"), filepath.Join(root, "home"), filepath.Join(root, "outside")
	for _, d := range []string{bin, home, outside} {
		if err := os.Mkdir(d, 0o755); err != nil {
			t.Fatal(err)
		}
	}
	full := ":(OI)(CI)F"
	me := "*" + currentSID(t)
	setRights(t, bin, "/inheritance:r", "/grant", "*S-1-5-32-544"+full, "/grant", "*S-1-5-18"+full, "/grant", me+full)
	setRights(t, home, "/grant", guests+":(OI)(CI)R")
	write := func(p string) string {
		if err := os.MkdirAll(filepath.Dir(p), 0o755); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(p, []byte("x"), 0o644); err != nil {
			t.Fatal(err)
		}
		return p
	}
	dir := filepath.Join(home, "dir")
	file := write(filepath.Join(home, "a.txt"))
	in, own, private := write(filepath.Join(dir, "in", "b.txt")), write(filepath.Join(dir, "own.txt")), write(filepath.Join(dir, "private.txt"))
	setRights(t, own, "/grant", service+":R")
	setRights(t, private, "/inheritance:r", "/grant", me+":F")
	far := write(filepath.Join(outside, "far.txt"))
	if out, err := exec.Command("cmd", "/c", "mklink", "/J", filepath.Join(dir, "j"), outside).CombinedOutput(); err != nil {
		t.Fatalf("mklink: %s", out)
	}
	watched := []string{file, dir, in, own, private, outside, far}
	before := map[string]string{}
	for _, p := range watched {
		before[p] = rightsOf(t, p)
	}
	same := func(when string) {
		t.Helper()
		for _, p := range watched {
			if got := rightsOf(t, p); got != before[p] {
				t.Errorf("%s: %s\n got %s\nwant %s", when, p, got, before[p])
			}
		}
	}

	toBin := func(p, name string, likeShell bool) recycleRecord {
		rec := recycleRecord{DataPath: filepath.Join(bin, name)}
		if err := os.Rename(p, rec.DataPath); err != nil {
			t.Fatal(err)
		}
		if likeShell {
			inheritFolderRights(rec.DataPath)
			if !hasBinRights(bin, rec.DataPath) {
				t.Fatalf("%s: rights of the bin not recognised: %s", p, rightsOf(t, rec.DataPath))
			}
		} else if hasBinRights(bin, rec.DataPath) {
			t.Fatalf("%s: its own rights taken for those of the bin", p)
		}
		return rec
	}
	for _, likeShell := range []bool{true, false} {
		for _, p := range []string{file, dir} {
			if err := (windowsRecycleBackend{}).RestoreFile(toBin(p, "$Rtest01", likeShell), p); err != nil {
				t.Fatal(err)
			}
		}
		same("restored")
	}

	// The file was made again since: undo swaps it.
	rec := toBin(file, "$Rtest02", true)
	write(file)
	if err := swapRestoreFromRecycle(rec, file); err != nil {
		t.Fatal(err)
	}
	same("swapped")

	// The folder was made again since: its contents go back one by one.
	rec = toBin(dir, "$Rtest03", true)
	if err := os.Mkdir(dir, 0o755); err != nil {
		t.Fatal(err)
	}
	if _, conflicts, failed := mergeRestoreRecycledDir(rec.DataPath, dir, true, func(kind, path, reason string) { t.Errorf("%s %s: %s", kind, path, reason) }); conflicts+failed != 0 {
		t.Fatalf("%d conflicts, %d failed", conflicts, failed)
	}
	same("merged")
}

func currentSID(t *testing.T) string {
	t.Helper()
	sid, err := currentUserSIDString()
	if err != nil {
		t.Fatal(err)
	}
	return sid
}
