//go:build windows

package main

import (
	"errors"
	"io/fs"
	"os"
	"path/filepath"
	"regexp"
	"strings"
	"testing"
	"time"

	"filedo/shellops"

	"golang.org/x/sys/windows"
)

// FILEDO-2051: a test that deletes through the product's default path, or
// through the built filedo, leaves a Recycle Bin entry under its temporary
// folder. TestMain removes those entries after the run; the product behavior
// is not changed.

// testTempDirName is the shape of a t.TempDir() folder: the test's name and
// a run of random digits.
var testTempDirName = regexp.MustCompile(`^(Test|Benchmark|Fuzz).*\d{4,}$`)

// longPath expands 8.3 names; the Recycle Bin records long ones.
func longPath(p string) string {
	in, err := windows.UTF16PtrFromString(p)
	if err != nil {
		return p
	}
	buf := make([]uint16, 32768)
	n, err := windows.GetLongPathName(in, &buf[0], uint32(len(buf)))
	if err != nil || n == 0 || int(n) >= len(buf) {
		return p
	}
	return windows.UTF16ToString(buf[:n])
}

// isDeadTestEntry reports whether origPath lay in a test's temporary folder
// under tempRoot that no longer exists. A folder that still exists belongs to
// a test that is running, or was kept on purpose: its entries stay.
func isDeadTestEntry(tempRoot, origPath string) bool {
	root := filepath.Clean(tempRoot) + string(filepath.Separator)
	orig := filepath.Clean(origPath)
	if len(orig) <= len(root) || !strings.EqualFold(orig[:len(root)], root) {
		return false
	}
	first, _, _ := strings.Cut(orig[len(root):], string(filepath.Separator))
	if !testTempDirName.MatchString(first) {
		return false
	}
	_, err := os.Lstat(root + first)
	return errors.Is(err, fs.ErrNotExist)
}

// purgeTestRecycleEntries permanently removes the Recycle Bin entries deleted
// since the given time whose test folder under os.TempDir() is gone.
func purgeTestRecycleEntries(since time.Time) (int, error) {
	tempRoot := longPath(os.TempDir())
	listed, err := shellops.ListRecycleBin(shellops.RecycleListRequest{Drive: filepath.VolumeName(tempRoot)})
	if err != nil {
		return 0, err
	}
	removed := 0
	var errs []error
	for _, it := range listed.Items {
		if it.DeletedAt.Before(since) || !isDeadTestEntry(tempRoot, it.OriginalPath) {
			continue
		}
		if err := errors.Join(os.RemoveAll(it.DataPath), os.Remove(it.InfoPath)); err != nil {
			errs = append(errs, err)
			continue
		}
		removed++
	}
	return removed, errors.Join(errs...)
}

func TestIsDeadTestEntry(t *testing.T) {
	root := t.TempDir()
	if err := os.Mkdir(filepath.Join(root, "TestAlive12345"), 0o755); err != nil {
		t.Fatal(err)
	}
	for _, c := range []struct {
		orig string
		want bool
	}{
		{filepath.Join(root, "TestGone12345", "001", "a.txt"), true},
		{filepath.Join(root, "TestGone12345"), true},
		{strings.ToUpper(root) + `\TestGone12345\a.txt`, true},
		{filepath.Join(root, "TestAlive12345", "001", "a.txt"), false},
		{filepath.Join(root, "Testimony", "a.txt"), false},
		{filepath.Join(root, "photos2026", "a.txt"), false},
		{filepath.Join(root+"-other", "TestGone12345", "a.txt"), false},
		{root, false},
	} {
		if got := isDeadTestEntry(root, c.orig); got != c.want {
			t.Errorf("isDeadTestEntry(%q) = %v, want %v", c.orig, got, c.want)
		}
	}
}

// The proof on the real bin: one entry of this test's own making goes in and
// is gone after the purge.
func TestPurgeTestRecycleEntries(t *testing.T) {
	since := time.Now().Add(-time.Second)
	dir, err := os.MkdirTemp("", "TestPurgeProbe*0000")
	if err != nil {
		t.Fatal(err)
	}
	defer os.RemoveAll(dir)
	target := filepath.Join(longPath(dir), "probe.txt")
	if err := os.WriteFile(target, []byte("x"), 0o644); err != nil {
		t.Fatal(err)
	}
	rec, err := (windowsRecycleBackend{}).Recycle(target)
	if err != nil {
		t.Skipf("no Recycle Bin for %s: %v", target, err)
	}
	if err := os.RemoveAll(dir); err != nil {
		t.Fatal(err)
	}
	if _, err := purgeTestRecycleEntries(since); err != nil {
		t.Fatal(err)
	}
	for _, p := range []string{rec.InfoPath, rec.DataPath} {
		if _, err := os.Lstat(p); !errors.Is(err, fs.ErrNotExist) {
			t.Errorf("%s is still in the Recycle Bin: %v", p, err)
		}
	}
}
