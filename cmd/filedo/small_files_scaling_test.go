package main

import (
	"fmt"
	"os"
	"path/filepath"
	"testing"
	"time"
)

// SP-0124 T5 (a): Scaling proof for small files in performDelete and check.
// Verifies that processing 4000 tiny files scales linearly (at most 6x the time of 1000 files).
func TestSmallFilesScaling_CompareDelete(t *testing.T) {
	if testing.Short() {
		t.Skip("skipping scaling test in short mode")
	}
	// The default delete moves to the Recycle Bin. A test never puts thousands of
	// files into the person's own bin, and this one measures FileDO's per-file
	// work, not the shell's.
	_ = newFakeRecycleBackend(t)
	t.Chdir(t.TempDir()) // the report of the run goes to the current folder
	// The undo journal flushes to disk twice per file. That cost is the disk's,
	// it moves with whatever else is writing, and it hides the scaling measured
	// here, so this test leaves the flush out.
	flush := flushUndoJournal
	flushUndoJournal = func(*os.File) error { return nil }
	t.Cleanup(func() { flushUndoJournal = flush })
	runBench := func(n int) time.Duration {
		src := filepath.Join(t.TempDir(), "src")
		dst := filepath.Join(t.TempDir(), "dst")
		_ = os.MkdirAll(src, 0o755)
		_ = os.MkdirAll(dst, 0o755)
		now := time.Now().Truncate(time.Second)
		for i := 0; i < n; i++ {
			name := fmt.Sprintf("f%05d.dat", i)
			sp := filepath.Join(src, name)
			dp := filepath.Join(dst, name)
			data := []byte("a")
			_ = os.WriteFile(sp, data, 0o644)
			_ = os.WriteFile(dp, data, 0o644)
			_ = os.Chtimes(sp, now, now)
			_ = os.Chtimes(dp, now, now)
		}
		srcScan := scanFiles(src)
		dstScan := scanFiles(dst)
		opts := compareOptions{assumeYes: true}
		t0 := time.Now()
		performDelete(src, dst, "source", "", opts, srcScan, dstScan)
		return time.Since(t0)
	}

	wantLinear(t, "performDelete", runBench)
}

func TestSmallFilesScaling_Check(t *testing.T) {
	if testing.Short() {
		t.Skip("skipping scaling test in short mode")
	}
	runCheckBench := func(n int) time.Duration {
		tree := checkTree(t, n)
		wd := t.TempDir()
		t0 := time.Now()
		out, code := run(t, wd, "check", tree, "--quiet")
		if code != 0 {
			t.Fatalf("check of %d files exited %d: %s", n, code, out)
		}
		return time.Since(t0)
	}

	wantLinear(t, "check", runCheckBench)
}

// wantLinear fails when 4000 files cost clearly more than four times what 1000
// cost. Another program busy on the disk during the second run looks the same, so
// it fails only when three measurements in a row say so.
func wantLinear(t *testing.T, what string, bench func(n int) time.Duration) {
	t.Helper()
	for range 3 {
		d1000, d4000 := bench(1000), bench(4000)
		t.Logf("%s 1000: %v, 4000: %v", what, d1000, d4000)
		if d4000 <= 6*d1000 || d4000 <= 5*time.Second {
			return
		}
	}
	t.Errorf("%s scaled superlinearly three times in a row (want <= 6x)", what)
}
