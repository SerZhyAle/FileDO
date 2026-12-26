//go:build windows

package backupzip

import (
	"archive/zip"
	"bytes"
	"errors"
	"io"
	"io/fs"
	"os"
	"path/filepath"
	"sort"
	"strings"
	"sync"
	"syscall"
	"testing"
	"time"
)

// holdExclusive opens path sharing nothing, as a program that locks its file
// does: any other open fails with a sharing violation until it is closed.
func holdExclusive(t *testing.T, path string) func() {
	t.Helper()
	p, err := syscall.UTF16PtrFromString(path)
	if err != nil {
		t.Fatal(err)
	}
	h, err := syscall.CreateFile(p, syscall.GENERIC_READ|syscall.GENERIC_WRITE, 0, nil, syscall.OPEN_EXISTING, syscall.FILE_ATTRIBUTE_NORMAL, 0)
	if err != nil {
		t.Fatal(err)
	}
	return func() { syscall.CloseHandle(h) }
}

func zipNames(t *testing.T, path string) map[string][]byte {
	t.Helper()
	zr, err := zip.OpenReader(path)
	if err != nil {
		t.Fatal(err)
	}
	defer zr.Close()
	out := map[string][]byte{}
	for _, f := range zr.File {
		if strings.HasSuffix(f.Name, "/") {
			continue
		}
		rc, err := f.Open()
		if err != nil {
			t.Fatal(err)
		}
		b, err := io.ReadAll(rc)
		rc.Close()
		if err != nil {
			t.Fatalf("%s does not read back: %v", f.Name, err)
		}
		out[f.Name] = b
	}
	return out
}

// TestLeaveOutBusyFile packs a tree in which one file is locked by another
// handle for the whole run and one is held open for writing: the locked one is
// left out and listed, the written-to one is read shared and packed, the rest
// is packed, and the zip reads back (FILEDO-0528, CLI-EVENT-STREAM 0.21 item P).
func TestLeaveOutBusyFile(t *testing.T) {
	for _, workers := range []int{1, 4} {
		src := filepath.Join(t.TempDir(), "Proj")
		files := map[string][]byte{
			"a.txt":          bytes.Repeat([]byte("plain text "), 2000),
			"temp/lock.bin":  noise(10 << 10),
			"log/writer.log": []byte("a log a daemon keeps open for writing"),
		}
		writeTree(t, src, files)
		release := holdExclusive(t, filepath.Join(src, "temp", "lock.bin"))
		wf, err := os.OpenFile(filepath.Join(src, "log", "writer.log"), os.O_RDWR, 0)
		if err != nil {
			t.Fatal(err)
		}
		w, err := Walk(src, WalkOptions{})
		if err != nil {
			t.Fatal(err)
		}
		dst := filepath.Join(t.TempDir(), "Proj.zip")
		res, err := Pack(dst, w, PackOptions{Level: 6, Name: "Proj", Workers: workers, ReadWorkers: workers, LeaveOut: true, RetryDelay: time.Millisecond})
		release()
		wf.Close()
		if err != nil {
			t.Fatalf("workers %d: pack failed: %v", workers, err)
		}
		if len(res.LeftOut) != 1 || res.LeftOut[0].Rel != "temp/lock.bin" || res.LeftOut[0].Reason != LeftOutInUse {
			t.Fatalf("workers %d: left out %+v, want temp/lock.bin in use", workers, res.LeftOut)
		}
		if res.Files != 2 {
			t.Fatalf("workers %d: packed %d files, want 2", workers, res.Files)
		}
		got := zipNames(t, dst)
		if _, ok := got["temp/lock.bin"]; ok {
			t.Fatalf("workers %d: the locked file is in the zip", workers)
		}
		for _, rel := range []string{"a.txt", "log/writer.log"} {
			if !bytes.Equal(got[rel], files[rel]) {
				t.Fatalf("workers %d: %s differs in the zip", workers, rel)
			}
		}
		if err := VerifyParallel(dst, res.Files, res.Bytes, workers, nil); err != nil {
			t.Fatalf("workers %d: verify: %v", workers, err)
		}
	}
}

// changingOpen serves the files of a tree, except that the names in grow get
// one byte more than the walk listed on their first `times` opens, and the
// names in gone are reported missing.
type changingOpen struct {
	grow  map[string]int
	gone  map[string]bool
	calls map[string]int
	mu    sync.Mutex // the workers open files at the same time
}

func (c *changingOpen) open(e Entry) (io.ReadCloser, error) {
	c.mu.Lock()
	c.calls[e.Rel]++
	calls := c.calls[e.Rel]
	c.mu.Unlock()
	if c.gone[e.Rel] {
		return nil, &fs.PathError{Op: "open", Path: e.Path, Err: fs.ErrNotExist}
	}
	b, err := os.ReadFile(e.Path)
	if err != nil {
		return nil, err
	}
	if calls <= c.grow[e.Rel] {
		b = append(b, 'x')
	}
	return io.NopCloser(bytes.NewReader(b)), nil
}

// TestLeaveOutRetryChangedAndGone: a file that grew on the first read only is
// packed on the retry; one that grows on every read is left out as changed;
// one removed since the walk is dropped and never counted as left out.
func TestLeaveOutRetryChangedAndGone(t *testing.T) {
	for _, workers := range []int{1, 4} {
		src := filepath.Join(t.TempDir(), "Proj")
		files := map[string][]byte{
			"keep.txt":    []byte("steady"),
			"once.json":   []byte(`{"end":1}`),
			"always.md":   []byte("# queue"),
			"vanish.tmp":  []byte("temporary"),
			"big/one.bin": noise(64 << 10),
		}
		writeTree(t, src, files)
		w, err := Walk(src, WalkOptions{})
		if err != nil {
			t.Fatal(err)
		}
		co := &changingOpen{
			grow:  map[string]int{"once.json": 1, "always.md": 99},
			gone:  map[string]bool{"vanish.tmp": true},
			calls: map[string]int{},
		}
		dst := filepath.Join(t.TempDir(), "Proj.zip")
		res, err := Pack(dst, w, PackOptions{Level: 6, Name: "Proj", Workers: workers, ReadWorkers: workers, Open: co.open, LeaveOut: true, RetryDelay: time.Millisecond})
		if err != nil {
			t.Fatalf("workers %d: pack failed: %v", workers, err)
		}
		if len(res.LeftOut) != 1 || res.LeftOut[0].Rel != "always.md" || res.LeftOut[0].Reason != LeftOutChanged {
			t.Fatalf("workers %d: left out %+v, want always.md changed", workers, res.LeftOut)
		}
		if len(res.Gone) != 1 || res.Gone[0] != "vanish.tmp" {
			t.Fatalf("workers %d: gone %v, want vanish.tmp", workers, res.Gone)
		}
		if co.calls["once.json"] != 2 || co.calls["always.md"] != 2 || co.calls["keep.txt"] != 1 {
			t.Fatalf("workers %d: opens %v, want once.json and always.md twice, keep.txt once", workers, co.calls)
		}
		got := zipNames(t, dst)
		names := make([]string, 0, len(got))
		for n := range got {
			names = append(names, n)
		}
		sort.Strings(names)
		if strings.Join(names, ",") != "big/one.bin,keep.txt,once.json" {
			t.Fatalf("workers %d: zip holds %v", workers, names)
		}
		for _, rel := range names {
			if !bytes.Equal(got[rel], files[rel]) {
				t.Fatalf("workers %d: %s differs in the zip", workers, rel)
			}
		}
	}
}

// TestLeaveOutOffKeepsFailing: without LeaveOut a growing file still fails the
// pack, now recognisable as ErrChanged, and nothing is published.
func TestLeaveOutOffKeepsFailing(t *testing.T) {
	src := filepath.Join(t.TempDir(), "Proj")
	writeTree(t, src, map[string][]byte{"q.md": []byte("queue")})
	w, err := Walk(src, WalkOptions{})
	if err != nil {
		t.Fatal(err)
	}
	co := &changingOpen{grow: map[string]int{"q.md": 99}, calls: map[string]int{}}
	dst := filepath.Join(t.TempDir(), "Proj.zip")
	_, err = Pack(dst, w, PackOptions{Level: 6, Name: "Proj", Open: co.open})
	if err == nil || !strings.Contains(err.Error(), "grew while it was being packed") {
		t.Fatalf("err = %v, want the grew error", err)
	}
	if !errors.Is(err, ErrChanged) {
		t.Fatalf("err %v is not ErrChanged", err)
	}
	if got, want := ChangedPath(err), filepath.Join(src, "q.md"); got != want {
		t.Fatalf("ChangedPath = %q, want %q", got, want)
	}
	if _, serr := os.Stat(dst); serr == nil {
		t.Fatal("a zip was published")
	}
}

// TestProbeSkipsBusyFile: the density probe leaves a locked file out of its
// sample instead of failing the backup before packing starts.
func TestProbeSkipsBusyFile(t *testing.T) {
	src := filepath.Join(t.TempDir(), "Proj")
	writeTree(t, src, map[string][]byte{
		"a.txt":    bytes.Repeat([]byte("compressible "), 4000),
		"lock.bin": noise(4 << 10),
	})
	release := holdExclusive(t, filepath.Join(src, "lock.bin"))
	defer release()
	w, err := Walk(src, WalkOptions{})
	if err != nil {
		t.Fatal(err)
	}
	p, err := Probe(w, nil, nil)
	if err != nil {
		t.Fatalf("probe failed on a locked file: %v", err)
	}
	if p.Files != 1 {
		t.Fatalf("probe sampled %d files, want 1", p.Files)
	}
}

// TestWalkExcludeAndGone: an excluded folder is not entered and an excluded
// file is not listed; the root is never asked.
func TestWalkExcludeAndGone(t *testing.T) {
	for _, workers := range []int{1, 4} {
		src := filepath.Join(t.TempDir(), "Proj")
		writeTree(t, src, map[string][]byte{
			"src/main.go":        []byte("package main"),
			"build/out.bin":      noise(1 << 10),
			"src/build/keep.txt": []byte("a nested build folder is excluded too"),
			"notes.tmp":          []byte("tmp"),
			"src/x.tmp":          []byte("tmp"),
		})
		var asked []string
		var mu sync.Mutex
		ex := func(full, rel string, dir bool) bool {
			mu.Lock()
			asked = append(asked, rel)
			mu.Unlock()
			base := filepath.Base(full)
			if dir {
				return strings.EqualFold(base, "build")
			}
			ok, _ := filepath.Match("*.tmp", strings.ToLower(base))
			return ok
		}
		w, err := Walk(src, WalkOptions{Exclude: ex, Workers: workers, TolerateGone: true})
		if err != nil {
			t.Fatal(err)
		}
		var rels []string
		for _, e := range w.Entries {
			rels = append(rels, e.Rel)
		}
		sort.Strings(rels)
		if strings.Join(rels, ",") != "src,src/main.go" || w.Files != 1 {
			t.Fatalf("workers %d: walked %v (%d files)", workers, rels, w.Files)
		}
		for _, a := range asked {
			if a == "" || strings.HasPrefix(a, "build/") {
				t.Fatalf("workers %d: asked about %q", workers, a)
			}
		}
	}
}
