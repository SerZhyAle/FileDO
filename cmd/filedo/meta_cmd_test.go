//go:build windows

package main

import (
	"os"
	"path/filepath"
	"strconv"
	"testing"
	"time"

	"golang.org/x/sys/windows"
)

// FILEDO-0398: attrib and touch - set, clear, many targets, sub-folders, dry
// run, undo restores the old values, refusal on a drive root.

func metaTestAttrs(t *testing.T, p string) uint32 {
	t.Helper()
	st, err := readMetaState(p)
	if err != nil {
		t.Fatalf("read %s: %v", p, err)
	}
	return st.attrs & metaAttrMask
}

func metaTestTree(t *testing.T, work string) (a, b, sub, c string) {
	t.Helper()
	a = filepath.Join(work, "a.txt")
	b = filepath.Join(work, "b.log")
	sub = filepath.Join(work, "sub")
	c = filepath.Join(sub, "c.txt")
	if err := os.MkdirAll(sub, 0o755); err != nil {
		t.Fatal(err)
	}
	for _, f := range []string{a, b, c} {
		if err := os.WriteFile(f, []byte("x"), 0o644); err != nil {
			t.Fatal(err)
		}
		_ = writeMetaAttrs(f, windows.FILE_ATTRIBUTE_ARCHIVE)
	}
	return
}

func TestAttrib_SetClearManyRecurseDryRunUndo(t *testing.T) {
	work, _ := setupUndoTestEnv(t)
	a, b, sub, c := metaTestTree(t, work)
	t.Cleanup(func() {
		for _, f := range []string{a, b, c} {
			_ = writeMetaAttrs(f, 0)
		}
	})

	// Dry run changes nothing.
	ans, raw, code := runJSONDispatch(t, "attrib", filepath.Join(work, "*.txt"), "+r", "+h", "--recurse", "--dry-run", "--json")
	if code != 0 || ans.Status != "done" {
		t.Fatalf("dry run: code=%d raw=%s", code, raw)
	}
	if got := int(ans.Numbers["plannedItems"].(float64)); got != 2 {
		t.Fatalf("dry run plannedItems=%d, want 2 (%s)", got, raw)
	}
	if metaTestAttrs(t, a)&windows.FILE_ATTRIBUTE_READONLY != 0 {
		t.Fatalf("dry run changed %s", a)
	}

	// Set through sub-folders by mask: a.txt and sub\c.txt, not b.log.
	ans, raw, code = runJSONDispatch(t, "attrib", filepath.Join(work, "*.txt"), "+r", "+h", "-a", "--recurse", "--json")
	if code != 0 || ans.Undo == nil || ans.Undo.RunID <= 0 {
		t.Fatalf("attrib set: code=%d raw=%s", code, raw)
	}
	want := uint32(windows.FILE_ATTRIBUTE_READONLY | windows.FILE_ATTRIBUTE_HIDDEN)
	for _, f := range []string{a, c} {
		if got := metaTestAttrs(t, f); got != want {
			t.Fatalf("%s attrs=%#x, want %#x", f, got, want)
		}
	}
	if got := metaTestAttrs(t, b); got != windows.FILE_ATTRIBUTE_ARCHIVE {
		t.Fatalf("b.log changed: %#x", got)
	}

	// Undo restores the old attributes.
	uAns, uRaw, uCode := runJSONDispatch(t, "undo", strconv.FormatInt(ans.Undo.RunID, 10), "--json")
	if uCode != 0 || uAns.Status != "done" {
		t.Fatalf("undo: code=%d raw=%s", uCode, uRaw)
	}
	for _, f := range []string{a, c} {
		if got := metaTestAttrs(t, f); got != windows.FILE_ATTRIBUTE_ARCHIVE {
			t.Fatalf("after undo %s attrs=%#x, want archive only", f, got)
		}
	}

	// Many targets, folder with --recurse covers the folder and its contents; clear runs too.
	ans, raw, code = runJSONDispatch(t, "attrib", b, sub, "+s", "--recurse", "--json")
	if code != 0 || int(ans.Numbers["changedItems"].(float64)) != 3 {
		t.Fatalf("attrib many: code=%d raw=%s", code, raw)
	}
	ans, raw, code = runJSONDispatch(t, "attrib", b, sub, "-s", "--recurse", "--json")
	if code != 0 || int(ans.Numbers["changedItems"].(float64)) != 3 {
		t.Fatalf("attrib clear: code=%d raw=%s", code, raw)
	}
	if metaTestAttrs(t, c)&windows.FILE_ATTRIBUTE_SYSTEM != 0 {
		t.Fatalf("system bit not cleared on %s", c)
	}
}

func TestTouch_DateFromRecurseDryRunUndo(t *testing.T) {
	work, _ := setupUndoTestEnv(t)
	a, _, sub, c := metaTestTree(t, work)
	st0, _ := readMetaState(a)

	ans, raw, code := runJSONDispatch(t, "touch", a, "--date", "2001-02-03 04:05:06", "--dry-run", "--json")
	if code != 0 || int(ans.Numbers["plannedItems"].(float64)) != 1 {
		t.Fatalf("touch dry run: code=%d raw=%s", code, raw)
	}
	if st, _ := readMetaState(a); !metaSameInstant(st.times.modified, st0.times.modified) {
		t.Fatalf("dry run changed the date")
	}

	when := time.Date(2001, 2, 3, 4, 5, 6, 0, time.Local)
	ans, raw, code = runJSONDispatch(t, "touch", a, sub, "--date", "2001-02-03 04:05:06", "--all", "--recurse", "--json")
	if code != 0 || ans.Undo == nil || int(ans.Numbers["changedItems"].(float64)) != 3 {
		t.Fatalf("touch: code=%d raw=%s", code, raw)
	}
	for _, f := range []string{a, sub, c} {
		st, _ := readMetaState(f)
		if !metaSameInstant(st.times.modified, when) || !metaSameInstant(st.times.created, when) {
			t.Fatalf("%s dates %v/%v, want %v", f, st.times.modified, st.times.created, when)
		}
	}
	uAns, uRaw, uCode := runJSONDispatch(t, "undo", strconv.FormatInt(ans.Undo.RunID, 10), "--json")
	if uCode != 0 || uAns.Status != "done" {
		t.Fatalf("undo: code=%d raw=%s", uCode, uRaw)
	}
	if st, _ := readMetaState(a); !metaSameInstant(st.times.modified, st0.times.modified) || !metaSameInstant(st.times.created, st0.times.created) {
		t.Fatalf("undo did not restore dates of %s", a)
	}

	// --from copies the reference's modified date only by default.
	ref := filepath.Join(work, "ref.txt")
	if err := os.WriteFile(ref, []byte("r"), 0o644); err != nil {
		t.Fatal(err)
	}
	refWhen := time.Date(1999, 12, 31, 23, 59, 0, 0, time.Local)
	if err := writeMetaTimes(ref, metaTimes{modified: refWhen}); err != nil {
		t.Fatal(err)
	}
	ans, raw, code = runJSONDispatch(t, "touch", c, "--from", ref, "--json")
	if code != 0 {
		t.Fatalf("touch --from: code=%d raw=%s", code, raw)
	}
	if st, _ := readMetaState(c); !metaSameInstant(st.times.modified, refWhen) {
		t.Fatalf("--from did not copy the modified date: %v", st.times.modified)
	}
}

func TestAttribTouch_RefuseDriveRootAndBadArgs(t *testing.T) {
	setupUndoTestEnv(t)
	for _, verb := range []string{"attrib", "touch"} {
		args := []string{verb, `C:\`, "--json"}
		if verb == "attrib" {
			args = []string{verb, `C:\`, "+r", "--json"}
		}
		ans, raw, code := runJSONDispatch(t, args...)
		if code != 12 || ans.Reason != reasonProtectedTarget {
			t.Fatalf("%s on drive root: code=%d raw=%s", verb, code, raw)
		}
	}
	if _, _, code := runJSONDispatch(t, "attrib", `C:\x`, "--json"); code != 10 {
		t.Fatalf("attrib without a change: code=%d, want 10", code)
	}
	if _, _, code := runJSONDispatch(t, "touch", `C:\x`, "--date", "yesterday", "--json"); code != 10 {
		t.Fatalf("touch with a bad date: code=%d, want 10", code)
	}
}
