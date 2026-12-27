//go:build windows

package main

import (
	"bytes"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

// fakeCloneVolumes stands in for volumes this machine need not have: any path
// holding "clonevol" or "othervol" answers as one that shares blocks, and the
// rest as a volume that does not (FILEDO-1704).
func fakeCloneVolumes(t *testing.T) {
	t.Helper()
	saved := cloneVolumeProbe
	t.Cleanup(func() { cloneVolumeProbe = saved })
	cloneVolumeProbe = func(path string) (uint32, uint32, error) {
		switch {
		case strings.Contains(path, "clonevol"):
			return 1, fileSupportsBlockRefcounting, nil
		case strings.Contains(path, "othervol"):
			return 2, fileSupportsBlockRefcounting, nil
		}
		return 3, 0, nil
	}
}

func TestSameCloneVolumeChoice(t *testing.T) {
	fakeCloneVolumes(t)
	root := t.TempDir()
	for _, d := range []string{"clonevol", "othervol", "plain"} {
		writeFile(t, filepath.Join(root, d, "a.bin"), []byte("a"))
	}
	src := filepath.Join(root, "clonevol", "a.bin")
	for _, row := range []struct {
		src, dst string
		want     bool
	}{
		{src, filepath.Join(root, "clonevol", "new", "b.bin"), true},
		{src, filepath.Join(root, "othervol", "b.bin"), false},
		{src, filepath.Join(root, "plain", "b.bin"), false},
		{filepath.Join(root, "plain", "a.bin"), filepath.Join(root, "plain", "b.bin"), false},
	} {
		if got := sameCloneVolume(row.src, row.dst); got != row.want {
			t.Errorf("sameCloneVolume(%s, %s) = %v, want %v", row.src, row.dst, got, row.want)
		}
	}

	opt := fileCopyOptions{CloneCopy: true}
	if !opt.copiesThroughWindows(cloneCopyMinSize+1) || opt.copiesThroughWindows(cloneCopyMinSize) {
		t.Error("the clone path must start above cloneCopyMinSize")
	}
	opt.Verify = true
	if opt.copiesThroughWindows(cloneCopyMinSize + 1) {
		t.Error("--verified must keep the streaming loop")
	}
}

func TestCloneCopyIsFlushedKeepsStreamsAndUndoes(t *testing.T) {
	fakeCloneVolumes(t)
	wd := manyIsolate(t)
	src := filepath.Join(wd, "clonevol", "big.bin")
	dst := filepath.Join(wd, "clonevol", "copy.bin")
	body := patternBytes(int(cloneCopyMinSize)+1, 0x17)
	writeFile(t, src, body)
	if err := os.WriteFile(src+":extra", []byte("stream"), 0o644); err != nil {
		t.Fatal(err)
	}
	if err := os.Chmod(src, 0o444); err != nil {
		t.Fatal(err)
	}
	defer os.Chmod(src, 0o666)

	flushes := 0
	saved := flushClonedPartial
	defer func() { flushClonedPartial = saved }()
	flushClonedPartial = func(partial string, readOnly bool) error {
		flushes++
		if !isPartialName(partial) || !readOnly {
			t.Errorf("flush of %s, read-only %v", partial, readOnly)
		}
		if _, err := os.Lstat(dst); !os.IsNotExist(err) {
			t.Errorf("the target had its final name before the flush: %v", err)
		}
		return saved(partial, readOnly)
	}

	ans, code := manyDispatch(t, "copy", src, dst)
	if code != 0 {
		t.Fatalf("exit %d: %+v", code, ans)
	}
	if flushes != 1 {
		t.Fatalf("flushed %d times, want 1", flushes)
	}
	if got, err := os.ReadFile(dst); err != nil || !bytes.Equal(got, body) {
		t.Fatalf("the copy differs: %v", err)
	}
	if got, err := os.ReadFile(dst + ":extra"); err != nil || string(got) != "stream" {
		t.Errorf("stream = %q, %v", got, err)
	}
	if info, err := os.Stat(dst); err != nil || info.Mode().Perm()&0o200 != 0 {
		t.Errorf("the read-only attribute is lost: %v", err)
	}
	if ans.Undo == nil {
		t.Fatal("no undo in the answer")
	}
	if _, code := manyDispatch(t, "undo", fmt.Sprint(ans.Undo.RunID)); code != 0 {
		t.Fatalf("undo exit %d", code)
	}
	if _, err := os.Stat(dst); !os.IsNotExist(err) {
		t.Errorf("the copy is still there after undo: %v", err)
	}
}

// The other plain form, the tree walk that copies through copyOne, clones too.
func TestCloneCopyTreeFormIsFlushed(t *testing.T) {
	fakeCloneVolumes(t)
	wd := manyIsolate(t)
	src := filepath.Join(wd, "clonevol", "tree")
	dst := filepath.Join(wd, "clonevol", "out")
	writeFile(t, filepath.Join(src, "big.bin"), patternBytes(int(cloneCopyMinSize)+1, 0x29))
	writeFile(t, filepath.Join(src, "small.bin"), []byte("small"))

	flushes := 0
	saved := flushClonedPartial
	defer func() { flushClonedPartial = saved }()
	flushClonedPartial = func(partial string, readOnly bool) error {
		flushes++
		return saved(partial, readOnly)
	}

	if err := copyTree("copy", src, dst, nil); err != nil {
		t.Fatal(err)
	}
	if flushes != 1 {
		t.Errorf("flushed %d times, want only the large file", flushes)
	}
}
