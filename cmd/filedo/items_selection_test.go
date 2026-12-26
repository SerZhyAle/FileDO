package main

import (
	"errors"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func TestItemsSelectionHashManifestAndResume(t *testing.T) {
	dir := manyIsolate(t)
	manyWrite(t, "one.txt", "one")
	manyWrite(t, "sub/one.txt", "another")
	manyWrite(t, "items.txt", "\"one.txt\"\r\nsub\r\nlater.txt\r\n")
	manifest := filepath.Join(dir, "sha.txt")
	a, code := manyDispatch(t, "hash", "--items-from", "items.txt", "--write", manifest)
	if code != 11 || a.Numbers["hashedFiles"] != float64(2) {
		t.Fatalf("partial hash exit %d: %+v", code, a)
	}
	if _, err := os.Stat(manifest); !errors.Is(err, os.ErrNotExist) {
		t.Fatalf("incomplete manifest was published: %v", err)
	}
	manyWrite(t, "later.txt", "now exists")
	a, code = manyDispatch(t, "hash", "--items-from=items.txt", "--write", manifest, "--resume")
	if code != 0 || a.Numbers["hashedFiles"] != float64(3) || a.Numbers["resumedFiles"] != float64(2) {
		t.Fatalf("resumed hash exit %d: %+v", code, a)
	}
	if got := manyRead(t, manifest); !strings.Contains(got, "  sub/one.txt\n") || !strings.Contains(got, "  one.txt\n") {
		t.Fatalf("manifest lost path distinctions: %q", got)
	}
	a, code = manyDispatch(t, "hash", "--items-from", "items.txt", "--check", manifest)
	if code != 0 || a.Numbers["matchedFiles"] != float64(3) {
		t.Fatalf("hash check exit %d: %+v", code, a)
	}
	manyWrite(t, "later.txt", "changed")
	a, code = manyDispatch(t, "hash", "--items-from", "items.txt", "--check", manifest)
	if code != 1 || a.Numbers["matchedFiles"] != float64(2) || a.Numbers["differedFiles"] != float64(1) {
		t.Fatalf("changed hash exit %d: %+v", code, a)
	}
}

func TestItemsSelectionHashAnswersFullPath(t *testing.T) {
	dir := manyIsolate(t)
	manyWrite(t, "one.txt", "one")
	manyWrite(t, "sub/two.txt", "two")
	manyWrite(t, "items.txt", "one.txt\nsub\n")
	a, code := manyDispatch(t, "hash", "--items-from", "items.txt")
	files, _ := a.Data["files"].([]interface{})
	if code != 0 || len(files) != 2 {
		t.Fatalf("hash list exit %d: %+v", code, a)
	}
	got := map[string]string{}
	for _, f := range files {
		m, _ := f.(map[string]interface{})
		full, _ := m["fullPath"].(string)
		rel, _ := m["path"].(string)
		got[rel] = strings.ToLower(full)
	}
	for rel, want := range map[string]string{"one.txt": "one.txt", "sub/two.txt": "sub/two.txt"} {
		if got[rel] != strings.ToLower(filepath.Join(dir, filepath.FromSlash(want))) {
			t.Fatalf("fullPath of %s = %q: %v", rel, got[rel], got)
		}
	}
}

func TestItemsSelectionHashScopeAndExpect(t *testing.T) {
	manyIsolate(t)
	manyWrite(t, "a.txt", "one")
	manyWrite(t, "b.txt", "two")
	manyWrite(t, "items.txt", "a.txt\nb.txt\n")
	const oneSHA = "7692c3ad3540bb803c020b3aee66cd8887123234ea0c6e7143c0add73ff431ed"
	a, code := manyDispatch(t, "hash", "--items-from", "items.txt", "--expect", oneSHA)
	if code != 1 || a.Numbers["matchedFiles"] != float64(1) || a.Numbers["differedFiles"] != float64(1) {
		t.Fatalf("list expect exit %d: %+v", code, a)
	}
	manyWrite(t, "items.txt", "a.txt\n")
	manyWrite(t, "sha.txt", oneSHA+"  a.txt\n"+oneSHA+"  b.txt\n")
	a, code = manyDispatch(t, "hash", "--items-from", "items.txt", "--check", "sha.txt")
	if code != 1 || a.Numbers["matchedFiles"] != float64(1) || a.Numbers["missingFiles"] != float64(1) {
		t.Fatalf("out-of-selection manifest entry was read: exit %d: %+v", code, a)
	}
}

func TestItemsSelectionSecurePacksEachTarget(t *testing.T) {
	dir := manyIsolate(t)
	t.Setenv("FILEDO_LIST_TEST_PASSWORD", "selection-test-credential")
	manyWrite(t, "a.txt", "one")
	manyWrite(t, "tree/b.txt", "two")
	manyWrite(t, "items.txt", "a.txt\nmissing.txt\ntree\n")
	pass := "pe:FILEDO_LIST_TEST_PASSWORD"
	_, code := manyDispatch(t, "secure", "--items-from", "items.txt", "to", "single.fd-sec", pass)
	if code != 10 {
		t.Fatalf("selection to single output: exit %d, want 10", code)
	}
	_, code = manyDispatch(t, "secure", "--items-from", "items.txt", pass)
	if code != 11 {
		t.Fatalf("selection with a missing target: exit %d, want 11", code)
	}
	_, code = manyDispatch(t, filepath.Join(dir, "a.fd-sec"), "unsecure", "to", "restored.txt", pass)
	if code != 0 || manyRead(t, "restored.txt") != "one" {
		t.Fatalf("file container did not round-trip: exit %d", code)
	}
	_, code = manyDispatch(t, filepath.Join(dir, "tree.fd-sec"), "unsecure", "to", "restored-tree", pass)
	if code != 0 || manyRead(t, "restored-tree/b.txt") != "two" {
		t.Fatalf("folder container did not round-trip: exit %d", code)
	}
	redacted := strings.Join(redactCredentialArgs([]string{"secure", "--items-from", "items.txt", "bare-password"}), " ")
	if strings.Contains(redacted, "bare-password") {
		t.Fatalf("list credential redaction: %q", redacted)
	}
}

func TestItemsSelectionWipeConfirmsOnceAndKeepsProtectedItems(t *testing.T) {
	dir := manyIsolate(t)
	t.Setenv("FILEDO_AUTO_CONFIRM", "0")
	t.Setenv("FILEDO_DISABLE_REDIRECT", "1")
	manyWrite(t, "protected/keep.txt", "keep")
	t.Setenv("TEMP", filepath.Join(dir, "protected"))
	t.Setenv("TMP", filepath.Join(dir, "protected"))
	manyWrite(t, "wipe.txt", "remove file")
	manyWrite(t, "tree/child.txt", "empty folder")
	manyWrite(t, "items.txt", "wipe.txt\r\nmissing.txt\r\ntree\r\nprotected\r\n")
	a, code := manyDispatch(t, "wipe", "--items-from", "items.txt", "--dry-run", "--force")
	if code == 0 || a.Numbers["plannedFiles"] != float64(2) || manyRead(t, "wipe.txt") != "remove file" {
		t.Fatalf("dry run with protected target: exit %d: %+v", code, a)
	}
	saved := readConsoleLine
	t.Cleanup(func() { readConsoleLine = saved })
	prompts := 0
	readConsoleLine = func() (string, error) { prompts++; return "WIPE", nil }
	hl := NewHistoryLogger(nil)
	hl.enabled = false
	t.Cleanup(resetRunOutcome)
	if err := dispatchLine([]string{"wipe", "--items-from", "items.txt"}, hl, false); err == nil || prompts != 1 {
		t.Fatalf("expected one confirmation and a partial refusal: prompts %d, error %v", prompts, err)
	}
	if _, err := os.Stat("wipe.txt"); !errors.Is(err, os.ErrNotExist) {
		t.Fatalf("file survived wipe: %v", err)
	}
	if entries, err := os.ReadDir("tree"); err != nil || len(entries) != 0 {
		t.Fatalf("folder was removed or its contents survived: %v, %v", entries, err)
	}
	if manyRead(t, "protected/keep.txt") != "keep" {
		t.Fatal("protected data changed")
	}
}

func TestItemsSelectionWipeForceStillRefusesProtectedTargets(t *testing.T) {
	dir := manyIsolate(t)
	t.Setenv("FILEDO_AUTO_CONFIRM", "0")
	t.Setenv("FILEDO_DISABLE_REDIRECT", "1")
	manyWrite(t, "temp/keep.txt", "keep")
	t.Setenv("TEMP", filepath.Join(dir, "temp"))
	t.Setenv("TMP", filepath.Join(dir, "temp"))
	manyWrite(t, "safe.txt", "safe to wipe")
	// Drive roots and the test's TEMP directory must never reach destruction.
	manyWrite(t, "items.txt", filepath.VolumeName(dir)+"\n"+"temp\nsafe.txt\n")
	a, code := manyDispatch(t, "wipe", "--items-from", "items.txt", "--force")
	if code != 12 || a.Numbers["wipedTargets"] != float64(1) || a.Numbers["failedTargets"] != float64(2) {
		t.Fatalf("forced wipe exit %d: %+v", code, a)
	}
	if manyRead(t, "temp/keep.txt") != "keep" {
		t.Fatal("protected data changed")
	}
}
