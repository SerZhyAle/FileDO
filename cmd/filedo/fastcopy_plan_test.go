package main

import (
	"fmt"
	"os"
	"path/filepath"
	"testing"
)

// The verbs that promise speed get the plan measured for copy (FILEDO-0924);
// the careful ones keep their own way.
func TestSpeedVerbsUseTheMeasuredPlan(t *testing.T) {
	src, dst := t.TempDir(), t.TempDir()
	for _, verb := range []string{"copy", "fastcopy", "maxcopy"} {
		if got := planCopyMove(verb, src, dst).FallbackReason; got == "unsupported-verb" {
			t.Errorf("%s is refused by the planner", verb)
		}
	}
	for _, verb := range []string{"balanced", "synccopy", "safecopy"} {
		if got := planCopyMove(verb, src, dst).FallbackReason; got != "unsupported-verb" {
			t.Errorf("%s got a plan: %q", verb, got)
		}
	}
}

// A file handed to Windows takes no buffer; a verified one is read here.
func TestOnlyAStreamedFileNeedsABuffer(t *testing.T) {
	small, large := int64(1000), int64(adaptiveLargeFileThreshold+1)
	opt := fileCopyOptions{UseOSCopyLarge: true}
	if !opt.copiesThroughWindows(large) || opt.copiesThroughWindows(small) {
		t.Error("the size classes of the planner are not kept")
	}
	opt.UseOSCopySmall, opt.Verify = true, true
	if opt.copiesThroughWindows(small) || opt.copiesThroughWindows(large) {
		t.Error("a verified copy went through CopyFileExW")
	}
}

// Every file of a tree whose size is no multiple of a batch arrives once, with
// the pooled buffer as well as through Windows.
func TestFastCopyDeliversEveryFileOfUnevenBatches(t *testing.T) {
	src := t.TempDir()
	files := map[string][]byte{}
	for i := 0; i < 61; i++ {
		rel := filepath.Join(fmt.Sprintf("d%d", i%3), fmt.Sprintf("f%d.txt", i))
		files[rel] = []byte(fmt.Sprintf("file %d", i))
		if err := os.MkdirAll(filepath.Join(src, filepath.Dir(rel)), 0o755); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(filepath.Join(src, rel), files[rel], 0o644); err != nil {
			t.Fatal(err)
		}
	}
	if err := os.MkdirAll(filepath.Join(src, "d", "no-files"), 0o755); err != nil {
		t.Fatal(err) // assertTreeCopied looks for this empty folder
	}
	for _, verb := range []string{"fastcopy", "balanced"} {
		dst := filepath.Join(t.TempDir(), "dst")
		stats, err := runCopyEngine(verb, src, dst, NewFastCopyConfig(), nil, nil)
		if err != nil {
			t.Fatalf("%s: %v", verb, err)
		}
		if got := stats.copied.Load(); got != int64(len(files)) {
			t.Errorf("%s copied %d files, want %d", verb, got, len(files))
		}
		assertTreeCopied(t, dst, files)
	}
}
