//go:build windows

package main

import (
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"sync/atomic"
	"testing"

	"golang.org/x/sys/windows"
)

func createTestJunction(t *testing.T, link, target string) {
	t.Helper()
	if out, err := exec.Command("cmd", "/c", "mklink", "/J", link, target).CombinedOutput(); err != nil {
		t.Skipf("mklink /J unavailable (%v: %s)", err, out)
	}
}

func fileAttrs(t *testing.T, path string) uint32 {
	t.Helper()
	ptr, err := windows.UTF16PtrFromString(path)
	if err != nil {
		t.Fatal(err)
	}
	attrs, err := windows.GetFileAttributes(ptr)
	if err != nil {
		t.Fatal(err)
	}
	return attrs
}

// TestParallelDeleteDoesNotFollowSwappedJunction proves FILEDO-1670: if a
// subfolder is swapped for a junction between listing and opening, the
// parallel recursive delete refuses the swap and leaves the target untouched.
func TestParallelDeleteDoesNotFollowSwappedJunction(t *testing.T) {
	base := t.TempDir()
	outside := filepath.Join(base, "outside")
	target := filepath.Join(base, "target")
	sub := filepath.Join(target, "sub")
	victim := filepath.Join(outside, "victim.txt")
	writeFile(t, victim, []byte("keep-me"))
	writeFile(t, filepath.Join(sub, "inside.txt"), []byte("inside"))
	writeFile(t, filepath.Join(target, "sibling.txt"), []byte("sib"))

	origHook := beforeDeleteChildHook
	swapped := false
	beforeDeleteChildHook = func(parentDir, childName string) {
		if swapped || !strings.EqualFold(childName, "sub") {
			return
		}
		swapped = true
		p := filepath.Join(parentDir, childName)
		_ = os.Rename(p, filepath.Join(base, "sub_orig"))
		createTestJunction(t, p, outside)
	}
	t.Cleanup(func() { beforeDeleteChildHook = origHook })

	var freed atomic.Int64
	err := parallelRemoveAllCounted(target, 4, nil, &freed)
	if err == nil {
		t.Fatalf("expected error when subfolder was swapped for a junction")
	}
	if !swapped {
		t.Fatalf("swap hook was not invoked")
	}
	if got := mustRead(t, victim); string(got) != "keep-me" {
		t.Fatalf("victim outside target was modified: %q", got)
	}
	if exists(filepath.Join(target, "sibling.txt")) {
		t.Errorf("sibling file inside target should have been deleted")
	}
	if freed.Load() != int64(len("sib")) {
		t.Errorf("freedBytes = %d, want %d", freed.Load(), len("sib"))
	}
}

// TestClearReadOnlyDoesNotFollowSwappedJunction proves the single-worker
// read-only clearing pass cannot clear read-only flags outside the tree.
func TestClearReadOnlyDoesNotFollowSwappedJunction(t *testing.T) {
	base := t.TempDir()
	outside := filepath.Join(base, "outside")
	target := filepath.Join(base, "target")
	sub := filepath.Join(target, "sub")
	victim := filepath.Join(outside, "ro.txt")
	writeFile(t, victim, []byte("locked-ro"))
	if err := os.Chmod(victim, 0o444); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = os.Chmod(victim, 0o666) })
	writeFile(t, filepath.Join(sub, "inside.txt"), []byte("inside"))

	root, _, _, isDir, err := openVerifiedRoot(target)
	if err != nil || !isDir {
		t.Fatalf("openVerifiedRoot: isDir=%v err=%v", isDir, err)
	}
	defer root.Close()

	// Swap sub right before clearReadOnlyInRoot runs.
	if err := os.Rename(sub, filepath.Join(base, "sub_orig")); err != nil {
		t.Fatal(err)
	}
	createTestJunction(t, sub, outside)

	clearReadOnlyInRoot(root, target, "sub")

	if attrs := fileAttrs(t, victim); attrs&windows.FILE_ATTRIBUTE_READONLY == 0 {
		t.Fatalf("read-only attribute on outside file was cleared (attrs=0x%x)", attrs)
	}
	if got := mustRead(t, victim); string(got) != "locked-ro" {
		t.Fatalf("outside file changed: %q", got)
	}
}

// TestRemoveAllClearingReadOnlySwappedJunction proves the 1-worker path
// removes a swapped junction as a link without touching its target.
func TestRemoveAllClearingReadOnlySwappedJunction(t *testing.T) {
	base := t.TempDir()
	outside := filepath.Join(base, "outside")
	target := filepath.Join(base, "target")
	sub := filepath.Join(target, "sub")
	victim := filepath.Join(outside, "ro.txt")
	writeFile(t, victim, []byte("keep-ro"))
	if err := os.Chmod(victim, 0o444); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = os.Chmod(victim, 0o666) })
	writeFile(t, filepath.Join(sub, "inside.txt"), []byte("abc"))

	origHook := beforeDeleteChildHook
	swapped := false
	beforeDeleteChildHook = func(parentDir, childName string) {
		if swapped || !strings.EqualFold(childName, "sub") {
			return
		}
		swapped = true
		p := filepath.Join(parentDir, childName)
		_ = os.Rename(p, filepath.Join(base, "sub_orig"))
		createTestJunction(t, p, outside)
	}
	t.Cleanup(func() { beforeDeleteChildHook = origHook })

	var freed atomic.Int64
	if err := removeAllClearingReadOnlyCounted(target, &freed); err != nil {
		t.Fatalf("removeAllClearingReadOnlyCounted failed: %v", err)
	}
	if !swapped {
		t.Fatalf("swap hook was not invoked")
	}
	if exists(target) {
		t.Errorf("target should have been removed")
	}
	if attrs := fileAttrs(t, victim); attrs&windows.FILE_ATTRIBUTE_READONLY == 0 {
		t.Errorf("read-only attribute on outside file was cleared")
	}
	if got := mustRead(t, victim); string(got) != "keep-ro" {
		t.Errorf("outside file changed: %q", got)
	}
	if freed.Load() != int64(len("abc")) {
		t.Errorf("freedBytes = %d, want %d", freed.Load(), len("abc"))
	}
}

// TestRemoveAllNormalTreeAndReadOnly verifies both the multi-worker and
// single-worker handle-relative paths delete nested trees (including read-only
// files and directories) and report accurate freed-byte counts.
func TestRemoveAllNormalTreeAndReadOnly(t *testing.T) {
	for _, tc := range []struct {
		name    string
		workers int
	}{
		{"one-worker", 1},
		{"multi-worker", 4},
	} {
		t.Run(tc.name, func(t *testing.T) {
			target := filepath.Join(t.TempDir(), "tree")
			sub := filepath.Join(target, "a", "b")
			writeFile(t, filepath.Join(target, "top.txt"), []byte("1234"))
			roFile := filepath.Join(sub, "ro.txt")
			writeFile(t, roFile, []byte("56789"))
			if err := os.Chmod(roFile, 0o444); err != nil {
				t.Fatal(err)
			}
			if err := os.Chmod(sub, 0o555); err != nil {
				t.Fatal(err)
			}
			t.Cleanup(func() {
				_ = os.Chmod(sub, 0o777)
				_ = os.Chmod(roFile, 0o666)
			})
			var freed atomic.Int64
			if err := parallelRemoveAllCounted(target, tc.workers, nil, &freed); err != nil {
				t.Fatalf("parallelRemoveAllCounted(%d) failed: %v", tc.workers, err)
			}
			if exists(target) {
				t.Fatalf("target still exists after delete")
			}
			if freed.Load() != 9 {
				t.Fatalf("freedBytes = %d, want 9", freed.Load())
			}
		})
	}
}

// TestParallelDeleteIntraRootSwappedJunction proves an intra-root junction
// swapped between listing and opening is also rejected via FileID verification.
func TestParallelDeleteIntraRootSwappedJunction(t *testing.T) {
	base := t.TempDir()
	target := filepath.Join(base, "target")
	sub := filepath.Join(target, "sub")
	other := filepath.Join(target, "other")
	writeFile(t, filepath.Join(sub, "inside.txt"), []byte("sub"))
	writeFile(t, filepath.Join(other, "keep.txt"), []byte("other"))

	origHook := beforeDeleteChildHook
	swapped := false
	beforeDeleteChildHook = func(parentDir, childName string) {
		if swapped || !strings.EqualFold(childName, "sub") {
			return
		}
		swapped = true
		p := filepath.Join(parentDir, childName)
		_ = os.Rename(p, filepath.Join(base, "sub_orig"))
		createTestJunction(t, p, other)
	}
	t.Cleanup(func() { beforeDeleteChildHook = origHook })

	var freed atomic.Int64
	err := parallelRemoveAllCounted(target, 4, nil, &freed)
	if err == nil {
		t.Fatalf("expected error when subfolder was swapped for an intra-root junction")
	}
	if !swapped {
		t.Fatalf("swap hook was not invoked")
	}
	// Verify sub_orig was never touched.
	if got := mustRead(t, filepath.Join(base, "sub_orig", "inside.txt")); string(got) != "sub" {
		t.Fatalf("original sub content changed: %q", got)
	}
}
