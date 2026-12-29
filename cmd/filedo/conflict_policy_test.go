//go:build windows

package main

import (
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

func TestConflictPolicy_ParseAndNewerCompare(t *testing.T) {
	for _, tc := range []struct {
		in   string
		want ConflictPolicy
	}{
		{"keep", ConflictKeep},
		{"REPLACE", ConflictReplace},
		{" Newer ", ConflictNewer},
		{"rename", ConflictRename},
		{"fail", ConflictFail},
	} {
		got, err := parseConflictPolicy(tc.in)
		if err != nil || got != tc.want {
			t.Fatalf("parseConflictPolicy(%q) = (%q, %v), want (%q, nil)", tc.in, got, err, tc.want)
		}
	}

	for _, bad := range []string{"", "overwrite", "skip", "newest", "ask"} {
		if _, err := parseConflictPolicy(bad); err == nil {
			t.Fatalf("parseConflictPolicy(%q) unexpectedly succeeded", bad)
		} else if failureExitCode(err) != 10 || jsonRefusalReason(err) != reasonBadArgument {
			t.Fatalf("parseConflictPolicy(%q) got code=%d reason=%q, want 10/%s", bad, failureExitCode(err), jsonRefusalReason(err), reasonBadArgument)
		}
	}

	// Conflicting policy merges must refuse; identical repeats succeed.
	if p, err := mergeConflictPolicy(ConflictReplace, ConflictReplace, "--replace"); err != nil || p != ConflictReplace {
		t.Fatalf("merge identical failed: %q %v", p, err)
	}
	if _, err := mergeConflictPolicy(ConflictReplace, ConflictKeep, "--on-conflict keep"); err == nil {
		t.Fatalf("expected conflict error merging replace and keep")
	}

	// Timestamp granularity (2 s): strictly newer vs strictly older vs equal-mtime tie.
	base := time.Now().Truncate(time.Second)
	if got := newerCompare(base.Add(5*time.Second), base); got != newerSrcNewer {
		t.Fatalf("expected newerSrcNewer for +5s, got %v", got)
	}
	if got := newerCompare(base.Add(-5*time.Second), base); got != newerSrcOlder {
		t.Fatalf("expected newerSrcOlder for -5s, got %v", got)
	}
	for _, delta := range []time.Duration{-1500 * time.Millisecond, 0, 1500 * time.Millisecond, 2 * time.Second} {
		if got := newerCompare(base.Add(delta), base); got != newerTie {
			t.Fatalf("expected newerTie for delta=%v, got %v", delta, got)
		}
	}

	// Numbered rename path generation.
	dir := t.TempDir()
	orig := filepath.Join(dir, "report.txt")
	if err := os.WriteFile(orig, []byte("v1"), 0o644); err != nil {
		t.Fatal(err)
	}
	reserved := make(map[string]bool)
	p2, err := conflictRenamePath(orig, false, reserved)
	if err != nil {
		t.Fatalf("conflictRenamePath first: %v", err)
	}
	if filepath.Base(p2) != "report (2).txt" {
		t.Fatalf("got %q, want report (2).txt", filepath.Base(p2))
	}
	p3, err := conflictRenamePath(orig, false, reserved)
	if err != nil {
		t.Fatalf("conflictRenamePath second: %v", err)
	}
	if filepath.Base(p3) != "report (3).txt" {
		t.Fatalf("got %q, want report (3).txt", filepath.Base(p3))
	}

	// Folder keeps dots intact; stemless dotfile keeps full name as stem.
	folder := filepath.Join(dir, "v1.0")
	if err := os.MkdirAll(folder, 0o755); err != nil {
		t.Fatal(err)
	}
	f2, err := conflictRenamePath(folder, true, nil)
	if err != nil || filepath.Base(f2) != "v1.0 (2)" {
		t.Fatalf("folder rename = (%q, %v), want v1.0 (2)", filepath.Base(f2), err)
	}
	dot := filepath.Join(dir, ".gitignore")
	if err := os.WriteFile(dot, []byte("*"), 0o644); err != nil {
		t.Fatal(err)
	}
	d2, err := conflictRenamePath(dot, false, nil)
	if err != nil || filepath.Base(d2) != ".gitignore (2)" {
		t.Fatalf("dotfile rename = (%q, %v), want .gitignore (2)", filepath.Base(d2), err)
	}
}

func TestConflictPolicy_Redaction(t *testing.T) {
	got1 := redactCredentialArgs([]string{"a.fd-sec", "unsecure", "--on-conflict", "rename", "p:secret123"})
	want1 := []string{"a.fd-sec", "unsecure", "--on-conflict", "rename", "p:***"}
	if strings.Join(got1, "|") != strings.Join(want1, "|") {
		t.Fatalf("unsecure redaction got %v, want %v", got1, want1)
	}

	got2 := redactCredentialArgs([]string{"a.fd-sec", "unsecure", "--on-conflict", "mySecretPass", "p:pw"})
	if got2[3] != "***" || got2[4] != "p:***" {
		t.Fatalf("unrecognized --on-conflict value must be redacted, got %v", got2)
	}

	got3 := redactCredentialArgs([]string{"restore", "b.fd-sec", "--on-conflict=newer", "p:secret123"})
	want3 := []string{"restore", "b.fd-sec", "--on-conflict=newer", "p:***"}
	if strings.Join(got3, "|") != strings.Join(want3, "|") {
		t.Fatalf("restore redaction got %v, want %v", got3, want3)
	}

	got4 := redactCredentialArgs([]string{"restore", "b.fd-sec", "--on-conflict=secretPass", "p:pw"})
	if got4[2] != "--on-conflict=***" {
		t.Fatalf("unrecognized --on-conflict= value must be redacted, got %v", got4)
	}
}

func TestConflictPolicy_InvalidRefusedAcrossCommands(t *testing.T) {
	work, _ := setupUndoTestEnv(t)
	src := filepath.Join(work, "src.txt")
	dst := filepath.Join(work, "dst.txt")
	dir := filepath.Join(work, "dir")
	outDir := filepath.Join(work, "out")
	if err := os.WriteFile(src, []byte("hello-world-123456"), 0o644); err != nil {
		t.Fatal(err)
	}
	if err := os.MkdirAll(dir, 0o755); err != nil {
		t.Fatal(err)
	}

	cases := [][]string{
		{"copy", src, dst, "--on-conflict", "bogus", "--json"},
		{"fastcopy", src, dst, "--on-conflict=bogus", "--json"},
		{"move", src, dst, "--on-conflict", "bogus", "--yes", "--json"},
		{"restore", src, "--on-conflict", "bogus", "--json"},
		{src, "unsecure", "--on-conflict", "bogus", "--json"},
		{dir, "cd", "move", outDir, "--on-conflict", "bogus", "-y", "--json"},
		{"backup", dir, "--on-conflict", "replace", "--json"},
		{src, "secure", "--on-conflict", "replace", "p:pw", "--json"},
		{dir, "cd", "del", "--on-conflict", "keep", "-y", "--json"},
	}
	for _, argv := range cases {
		ans, raw, code := runJSONDispatch(t, argv...)
		if code != 10 {
			t.Fatalf("expected exit 10 for %v, got code=%d reason=%s raw=%s", argv, code, ans.Reason, raw)
		}
	}
}

func TestConflictPolicy_CopyAllFive(t *testing.T) {
	work, _ := setupUndoTestEnv(t)
	srcDir := filepath.Join(work, "src")
	dstDir := filepath.Join(work, "dst")
	if err := os.MkdirAll(srcDir, 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.MkdirAll(dstDir, 0o755); err != nil {
		t.Fatal(err)
	}

	now := time.Now().Truncate(time.Second)
	older := now.Add(-1 * time.Hour)
	newer := now.Add(1 * time.Hour)

	writeWithTime := func(path, content string, mt time.Time) {
		t.Helper()
		if err := os.WriteFile(path, []byte(content), 0o644); err != nil {
			t.Fatal(err)
		}
		if err := os.Chtimes(path, mt, mt); err != nil {
			t.Fatal(err)
		}
	}

	// Setup folder with 4 cases: newer source, older source, equal-mtime differing size (tie), identical.
	writeWithTime(filepath.Join(srcDir, "newer.txt"), "NEW-SRC", newer)
	writeWithTime(filepath.Join(dstDir, "newer.txt"), "old-dst", older)

	writeWithTime(filepath.Join(srcDir, "older.txt"), "old-src", older)
	writeWithTime(filepath.Join(dstDir, "older.txt"), "NEW-DST", newer)

	writeWithTime(filepath.Join(srcDir, "tie.txt"), "src-tie-longer", now)
	writeWithTime(filepath.Join(dstDir, "tie.txt"), "dst-tie", now)

	writeWithTime(filepath.Join(srcDir, "same.txt"), "identical", now)
	writeWithTime(filepath.Join(dstDir, "same.txt"), "identical", now)

	// 1) --on-conflict newer
	ans, raw, code := runJSONDispatch(t, "copy", srcDir, dstDir, "--on-conflict", "newer", "--json")
	if code != 0 {
		t.Fatalf("copy --on-conflict newer failed: code=%d raw=%s", code, raw)
	}
	if b, _ := os.ReadFile(filepath.Join(dstDir, "newer.txt")); string(b) != "NEW-SRC" {
		t.Fatalf("newer.txt not replaced: got %q", string(b))
	}
	if b, _ := os.ReadFile(filepath.Join(dstDir, "older.txt")); string(b) != "NEW-DST" {
		t.Fatalf("older.txt should stay untouched: got %q", string(b))
	}
	if b, _ := os.ReadFile(filepath.Join(dstDir, "tie.txt")); string(b) != "dst-tie" {
		t.Fatalf("tie.txt should stay untouched on equal-mtime tie: got %q", string(b))
	}
	foundTie := false
	foundOlder := false
	for _, it := range ans.Items {
		if it.Policy == "newer" && it.Reason == "skipped-tie" {
			foundTie = true
		}
		if it.Policy == "newer" && it.Reason == "skipped-older" {
			foundOlder = true
		}
	}
	if !foundTie || !foundOlder {
		t.Fatalf("expected skipped-tie and skipped-older items in %s", raw)
	}

	// 2) --on-conflict fail stops immediately on first collision (tie.txt / older.txt still differ).
	ansFail, rawFail, codeFail := runJSONDispatch(t, "copy", srcDir, dstDir, "--on-conflict", "fail", "--json")
	if codeFail != 10 || ansFail.Reason != reasonConflict {
		t.Fatalf("copy --on-conflict fail expected 10/conflict, got %d/%s raw=%s", codeFail, ansFail.Reason, rawFail)
	}

	// 3) --on-conflict rename preserves original and writes numbered copy; identical file not renamed.
	renSrc := filepath.Join(work, "ren_src.txt")
	renDst := filepath.Join(work, "ren_dst.txt")
	writeWithTime(renSrc, "incoming-data", newer)
	writeWithTime(renDst, "existing-data", older)
	ansRen, rawRen, codeRen := runJSONDispatch(t, "copy", renSrc, renDst, "--on-conflict", "rename", "--json")
	if codeRen != 0 {
		t.Fatalf("copy --on-conflict rename failed: code=%d raw=%s", codeRen, rawRen)
	}
	expectedRenamed := filepath.Join(work, "ren_dst (2).txt")
	if b, err := os.ReadFile(expectedRenamed); err != nil || string(b) != "incoming-data" {
		t.Fatalf("renamed copy missing or wrong (%v): %q", err, string(b))
	}
	if b, _ := os.ReadFile(renDst); string(b) != "existing-data" {
		t.Fatalf("original destination altered: %q", string(b))
	}
	foundRenamed := false
	for _, it := range ansRen.Items {
		if it.Kind == "renamed" && it.Policy == "rename" && strings.EqualFold(it.NewPath, expectedRenamed) {
			foundRenamed = true
		}
	}
	if !foundRenamed {
		t.Fatalf("expected renamed item with newPath=%s in %s", expectedRenamed, rawRen)
	}

	// 4) --on-conflict replace replaces differing destination.
	_, rawRep, codeRep := runJSONDispatch(t, "copy", renSrc, renDst, "--on-conflict", "replace", "--json")
	if codeRep != 0 {
		t.Fatalf("copy --on-conflict replace failed: code=%d raw=%s", codeRep, rawRep)
	}
	if b, _ := os.ReadFile(renDst); string(b) != "incoming-data" {
		t.Fatalf("replaced destination has wrong content: %q", string(b))
	}

	// 5) --on-conflict keep preserves differing destination and marks incomplete (exit 2).
	writeWithTime(renSrc, "different-content-2", newer.Add(10*time.Second))
	ansKeep, rawKeep, codeKeep := runJSONDispatch(t, "copy", renSrc, renDst, "--on-conflict", "keep", "--json")
	if codeKeep != 2 {
		t.Fatalf("copy --on-conflict keep expected exit 2, got %d raw=%s", codeKeep, rawKeep)
	}
	if ansKeep.Data["conflictPolicy"] != "keep" {
		t.Fatalf("expected data.conflictPolicy=keep in %s", rawKeep)
	}
}

func TestConflictPolicy_MoveAllFive(t *testing.T) {
	work, _ := setupUndoTestEnv(t)
	now := time.Now().Truncate(time.Second)
	older := now.Add(-1 * time.Hour)
	newer := now.Add(1 * time.Hour)

	writeWithTime := func(path, content string, mt time.Time) {
		t.Helper()
		if err := os.WriteFile(path, []byte(content), 0o644); err != nil {
			t.Fatal(err)
		}
		if err := os.Chtimes(path, mt, mt); err != nil {
			t.Fatal(err)
		}
	}

	// 1) move --on-conflict rename
	src := filepath.Join(work, "m_src.txt")
	dst := filepath.Join(work, "m_dst.txt")
	writeWithTime(src, "incoming", newer)
	writeWithTime(dst, "original", older)
	ansRen, rawRen, codeRen := runJSONDispatch(t, "move", src, dst, "--on-conflict", "rename", "--yes", "--json")
	if codeRen != 0 {
		t.Fatalf("move --on-conflict rename failed: code=%d raw=%s", codeRen, rawRen)
	}
	wantRenamed := filepath.Join(work, "m_dst (2).txt")
	if b, err := os.ReadFile(wantRenamed); err != nil || string(b) != "incoming" {
		t.Fatalf("moved renamed file missing/wrong: %v %q", err, string(b))
	}
	if b, _ := os.ReadFile(dst); string(b) != "original" {
		t.Fatalf("original file overwritten: %q", string(b))
	}
	if _, err := os.Stat(src); !os.IsNotExist(err) {
		t.Fatalf("source should be gone after move")
	}
	foundRen := false
	for _, it := range ansRen.Items {
		if it.Kind == "renamed" && it.Policy == "rename" && strings.EqualFold(it.NewPath, wantRenamed) {
			foundRen = true
		}
	}
	if !foundRen {
		t.Fatalf("missing renamed item in %s", rawRen)
	}

	// 2) move --on-conflict fail
	src2 := filepath.Join(work, "m2_src.txt")
	writeWithTime(src2, "incoming2", newer)
	ansFail, rawFail, codeFail := runJSONDispatch(t, "move", src2, dst, "--on-conflict", "fail", "--yes", "--json")
	if codeFail != 10 || ansFail.Reason != reasonConflict {
		t.Fatalf("move --on-conflict fail expected 10/conflict, got %d/%s raw=%s", codeFail, ansFail.Reason, rawFail)
	}
	if _, err := os.Stat(src2); err != nil {
		t.Fatalf("source should remain intact on conflict fail")
	}

	// 3) move --on-conflict keep
	ansKeep, rawKeep, codeKeep := runJSONDispatch(t, "move", src2, dst, "--on-conflict", "keep", "--yes", "--json")
	if codeKeep != 0 || ansKeep.Data["conflictPolicy"] != "keep" {
		t.Fatalf("move --on-conflict keep expected exit 0, got %d raw=%s", codeKeep, rawKeep)
	}
	if b, _ := os.ReadFile(dst); string(b) != "original" {
		t.Fatalf("destination should stay untouched on keep")
	}
	if _, err := os.Stat(src2); err != nil {
		t.Fatalf("source should stay untouched on keep")
	}

	// 4) move --on-conflict newer (older skipped, tie skipped, newer replaces)
	writeWithTime(src2, "older-src", older.Add(-1*time.Hour))
	_, rawOld, codeOld := runJSONDispatch(t, "move", src2, dst, "--on-conflict", "newer", "--yes", "--json")
	if codeOld != 0 {
		t.Fatalf("move --on-conflict newer (older) failed: %d %s", codeOld, rawOld)
	}
	if b, _ := os.ReadFile(dst); string(b) != "original" {
		t.Fatalf("older source must not replace destination")
	}
	writeWithTime(src2, "tie-src", older)
	_, rawTie, codeTie := runJSONDispatch(t, "move", src2, dst, "--on-conflict", "newer", "--yes", "--json")
	if codeTie != 0 {
		t.Fatalf("move --on-conflict newer (tie) failed: %d %s", codeTie, rawTie)
	}
	if b, _ := os.ReadFile(dst); string(b) != "original" {
		t.Fatalf("equal-mtime tie must not replace destination")
	}
	writeWithTime(src2, "newer-src", newer)
	_, rawNew, codeNew := runJSONDispatch(t, "move", src2, dst, "--on-conflict", "newer", "--yes", "--json")
	if codeNew != 0 {
		t.Fatalf("move --on-conflict newer (newer) failed: %d %s", codeNew, rawNew)
	}
	if b, _ := os.ReadFile(dst); string(b) != "newer-src" {
		t.Fatalf("newer source did not replace destination: got %q", string(b))
	}

	// 5) move --on-conflict replace
	src3 := filepath.Join(work, "m3_src.txt")
	writeWithTime(src3, "forced-replace", older)
	_, rawRep, codeRep := runJSONDispatch(t, "move", src3, dst, "--on-conflict", "replace", "--yes", "--json")
	if codeRep != 0 {
		t.Fatalf("move --on-conflict replace failed: %d %s", codeRep, rawRep)
	}
	if b, _ := os.ReadFile(dst); string(b) != "forced-replace" {
		t.Fatalf("replace failed: got %q", string(b))
	}
}

func TestConflictPolicy_RestoreAllFive(t *testing.T) {
	work, _ := setupUndoTestEnv(t)
	srcDir := filepath.Join(work, "project")
	if err := os.MkdirAll(srcDir, 0o755); err != nil {
		t.Fatal(err)
	}
	now := time.Now().Truncate(time.Second)
	older := now.Add(-2 * time.Hour)
	newer := now.Add(2 * time.Hour)

	f := filepath.Join(srcDir, "data.txt")
	if err := os.WriteFile(f, []byte("from-archive"), 0o644); err != nil {
		t.Fatal(err)
	}
	_ = os.Chtimes(f, now, now)

	archive := filepath.Join(work, "project.zip")
	if _, raw, code := runJSONDispatch(t, "backup", srcDir, "to", archive, "level", "0", "--json"); code != 0 {
		t.Fatalf("backup failed: %d %s", code, raw)
	}

	restoreParent := filepath.Join(work, "restore_out")
	occupied := filepath.Join(restoreParent, "project")
	if err := os.MkdirAll(occupied, 0o755); err != nil {
		t.Fatal(err)
	}
	occFile := filepath.Join(occupied, "data.txt")
	if err := os.WriteFile(occFile, []byte("existing-newer"), 0o644); err != nil {
		t.Fatal(err)
	}
	_ = os.Chtimes(occFile, newer, newer)

	// 1) fail
	ansFail, rawFail, codeFail := runJSONDispatch(t, "restore", archive, "to", restoreParent, "--on-conflict", "fail", "--json")
	if codeFail != 10 || ansFail.Reason != reasonConflict {
		t.Fatalf("restore --on-conflict fail expected 10/conflict, got %d/%s raw=%s", codeFail, ansFail.Reason, rawFail)
	}

	// 2) keep
	ansKeep, rawKeep, codeKeep := runJSONDispatch(t, "restore", archive, "to", restoreParent, "--on-conflict", "keep", "--json")
	if codeKeep != 0 || ansKeep.Data["conflictPolicy"] != "keep" {
		t.Fatalf("restore --on-conflict keep failed: %d %s", codeKeep, rawKeep)
	}
	if b, _ := os.ReadFile(occFile); string(b) != "existing-newer" {
		t.Fatalf("occupied file modified on keep")
	}

	// 3) rename -> project (2)
	ansRen, rawRen, codeRen := runJSONDispatch(t, "restore", archive, "to", restoreParent, "--on-conflict", "rename", "--json")
	if codeRen != 0 {
		t.Fatalf("restore --on-conflict rename failed: %d %s", codeRen, rawRen)
	}
	wantRenamedDir := filepath.Join(restoreParent, "project (2)")
	if b, err := os.ReadFile(filepath.Join(wantRenamedDir, "data.txt")); err != nil || string(b) != "from-archive" {
		t.Fatalf("restored renamed folder missing/wrong: %v %q", err, string(b))
	}
	foundRen := false
	for _, it := range ansRen.Items {
		if it.Kind == "renamed" && it.Policy == "rename" && strings.EqualFold(it.NewPath, wantRenamedDir) {
			foundRen = true
		}
	}
	if !foundRen {
		t.Fatalf("expected renamed item with newPath=%s in %s", wantRenamedDir, rawRen)
	}

	// 4) newer: destination is newer -> skipped-older; then make destination older -> replaces.
	_, rawOld, codeOld := runJSONDispatch(t, "restore", archive, "to", restoreParent, "--on-conflict", "newer", "--json")
	if codeOld != 0 {
		t.Fatalf("restore --on-conflict newer (older archive) failed: %d %s", codeOld, rawOld)
	}
	if b, _ := os.ReadFile(occFile); string(b) != "existing-newer" {
		t.Fatalf("newer destination overwritten by older archive")
	}
	_ = os.Chtimes(occFile, older, older)
	_, rawNew, codeNew := runJSONDispatch(t, "restore", archive, "to", restoreParent, "--on-conflict", "newer", "--json")
	if codeNew != 0 {
		t.Fatalf("restore --on-conflict newer (newer archive) failed: %d %s", codeNew, rawNew)
	}
	if b, _ := os.ReadFile(occFile); string(b) != "from-archive" {
		t.Fatalf("older destination not replaced by newer archive: got %q", string(b))
	}

	// 5) replace
	if err := os.WriteFile(occFile, []byte("newer-again"), 0o644); err != nil {
		t.Fatal(err)
	}
	_ = os.Chtimes(occFile, newer, newer)
	_, rawRep, codeRep := runJSONDispatch(t, "restore", archive, "to", restoreParent, "--on-conflict", "replace", "--json")
	if codeRep != 0 {
		t.Fatalf("restore --on-conflict replace failed: %d %s", codeRep, rawRep)
	}
	if b, _ := os.ReadFile(occFile); string(b) != "from-archive" {
		t.Fatalf("replace did not overwrite destination: got %q", string(b))
	}
}

func TestConflictPolicy_DuplicatesMoveAllFive(t *testing.T) {
	work, _ := setupUndoTestEnv(t)
	scanDir := filepath.Join(work, "scan")
	outDir := filepath.Join(work, "dups")
	if err := os.MkdirAll(scanDir, 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.MkdirAll(outDir, 0o755); err != nil {
		t.Fatal(err)
	}
	content := "duplicate-payload-for-conflict-policy-test-0123456789"
	now := time.Now().Truncate(time.Second)
	older := now.Add(-1 * time.Hour)
	newer := now.Add(1 * time.Hour)

	keeper := filepath.Join(scanDir, "a_keep.txt")
	victim := filepath.Join(scanDir, "z_dup.txt")
	if err := os.WriteFile(keeper, []byte(content), 0o644); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(victim, []byte(content), 0o644); err != nil {
		t.Fatal(err)
	}
	_ = os.Chtimes(victim, now, now)

	// Pre-occupy outDir/z_dup.txt so moving z_dup.txt collides.
	existing := filepath.Join(outDir, "z_dup.txt")
	if err := os.WriteFile(existing, []byte("existing-in-target"), 0o644); err != nil {
		t.Fatal(err)
	}
	_ = os.Chtimes(existing, newer, newer)

	// 1) fail (xyz keeps alphabetically first a_keep.txt, moves z_dup.txt)
	ansFail, rawFail, codeFail := runJSONDispatch(t, scanDir, "cd", "xyz", "move", outDir, "--on-conflict", "fail", "-y", "--json")
	if codeFail != 10 || ansFail.Reason != reasonConflict {
		t.Fatalf("cd move --on-conflict fail expected 10/conflict, got %d/%s raw=%s", codeFail, ansFail.Reason, rawFail)
	}

	// 2) keep
	ansKeep, rawKeep, codeKeep := runJSONDispatch(t, scanDir, "cd", "xyz", "move", outDir, "--on-conflict", "keep", "-y", "--json")
	if codeKeep != 0 || ansKeep.Data["conflictPolicy"] != "keep" {
		t.Fatalf("cd move --on-conflict keep failed: %d %s", codeKeep, rawKeep)
	}
	if _, err := os.Stat(victim); err != nil {
		t.Fatalf("victim should stay in place on keep")
	}

	// 3) newer (existing is newer -> skipped-older)
	_, rawOld, codeOld := runJSONDispatch(t, scanDir, "cd", "xyz", "move", outDir, "--on-conflict", "newer", "-y", "--json")
	if codeOld != 0 {
		t.Fatalf("cd move --on-conflict newer (older) failed: %d %s", codeOld, rawOld)
	}
	if _, err := os.Stat(victim); err != nil {
		t.Fatalf("older victim should stay untouched")
	}

	// 4) rename -> z_dup (2).txt
	ansRen, rawRen, codeRen := runJSONDispatch(t, scanDir, "cd", "xyz", "move", outDir, "--on-conflict", "rename", "-y", "--json")
	if codeRen != 0 {
		t.Fatalf("cd move --on-conflict rename failed: %d %s", codeRen, rawRen)
	}
	wantRenamed := filepath.Join(outDir, "z_dup (2).txt")
	if b, err := os.ReadFile(wantRenamed); err != nil || string(b) != content {
		t.Fatalf("renamed duplicate missing/wrong: %v %q", err, string(b))
	}
	foundRen := false
	for _, it := range ansRen.Items {
		if it.Kind == "renamed" && it.Policy == "rename" && strings.EqualFold(it.NewPath, wantRenamed) {
			foundRen = true
		}
	}
	if !foundRen {
		t.Fatalf("expected renamed item with newPath=%s in %s", wantRenamed, rawRen)
	}

	// 5) replace (re-create victim, make existing older, test replace)
	if err := os.WriteFile(victim, []byte(content), 0o644); err != nil {
		t.Fatal(err)
	}
	_ = os.Chtimes(existing, older, older)
	_, rawRep, codeRep := runJSONDispatch(t, scanDir, "cd", "xyz", "move", outDir, "--on-conflict", "replace", "-y", "--json")
	if codeRep != 0 {
		t.Fatalf("cd move --on-conflict replace failed: %d %s", codeRep, rawRep)
	}
	if b, _ := os.ReadFile(existing); string(b) != content {
		t.Fatalf("replace did not overwrite existing target: got %q", string(b))
	}
}

func TestConflictPolicy_UnsecureAllFive(t *testing.T) {
	work, _ := setupUndoTestEnv(t)
	now := time.Now().Truncate(time.Second)
	older := now.Add(-2 * time.Hour)
	newer := now.Add(2 * time.Hour)

	orig := filepath.Join(work, "secret_doc.txt")
	if err := os.WriteFile(orig, []byte("from-container"), 0o644); err != nil {
		t.Fatal(err)
	}
	_ = os.Chtimes(orig, now, now)

	container := filepath.Join(work, "secret_doc.fd-sec")
	if _, raw, code := runJSONDispatch(t, orig, "secure", "to", container, "p:testpw", "--json"); code != 0 {
		t.Fatalf("secure failed: %d %s", code, raw)
	}

	outDir := filepath.Join(work, "unsec_out")
	if err := os.MkdirAll(outDir, 0o755); err != nil {
		t.Fatal(err)
	}
	target := filepath.Join(outDir, "secret_doc.txt")
	if err := os.WriteFile(target, []byte("existing-newer"), 0o644); err != nil {
		t.Fatal(err)
	}
	_ = os.Chtimes(target, newer, newer)

	// 1) fail
	ansFail, rawFail, codeFail := runJSONDispatch(t, container, "unsecure", "to", outDir, "--on-conflict", "fail", "p:testpw", "--json")
	if codeFail != 10 || ansFail.Reason != reasonConflict {
		t.Fatalf("unsecure --on-conflict fail expected 10/conflict, got %d/%s raw=%s", codeFail, ansFail.Reason, rawFail)
	}

	// 2) keep (and del must NOT remove container when skipped)
	ansKeep, rawKeep, codeKeep := runJSONDispatch(t, container, "unsecure", "to", outDir, "--on-conflict", "keep", "del", "-y", "p:testpw", "--json")
	if codeKeep != 0 || ansKeep.Data["conflictPolicy"] != "keep" {
		t.Fatalf("unsecure --on-conflict keep failed: %d %s", codeKeep, rawKeep)
	}
	if _, err := os.Stat(container); err != nil {
		t.Fatalf("container must stay intact when unsecure is skipped by keep")
	}
	if b, _ := os.ReadFile(target); string(b) != "existing-newer" {
		t.Fatalf("existing destination altered on keep")
	}

	// 3) rename -> secret_doc (2).txt
	ansRen, rawRen, codeRen := runJSONDispatch(t, container, "unsecure", "to", outDir, "--on-conflict", "rename", "p:testpw", "--json")
	if codeRen != 0 {
		t.Fatalf("unsecure --on-conflict rename failed: %d %s", codeRen, rawRen)
	}
	wantRenamed := filepath.Join(outDir, "secret_doc (2).txt")
	if b, err := os.ReadFile(wantRenamed); err != nil || string(b) != "from-container" {
		t.Fatalf("unsecure renamed file missing/wrong: %v %q", err, string(b))
	}
	foundRen := false
	for _, it := range ansRen.Items {
		if it.Kind == "renamed" && it.Policy == "rename" && strings.EqualFold(it.NewPath, wantRenamed) {
			foundRen = true
		}
	}
	if !foundRen {
		t.Fatalf("expected renamed item with newPath=%s in %s", wantRenamed, rawRen)
	}

	// 4) newer: target is newer -> skipped-older; target made equal -> skipped-tie; target made older -> replaces.
	_, rawOld, codeOld := runJSONDispatch(t, container, "unsecure", "to", outDir, "--on-conflict", "newer", "p:testpw", "--json")
	if codeOld != 0 {
		t.Fatalf("unsecure --on-conflict newer (older) failed: %d %s", codeOld, rawOld)
	}
	if b, _ := os.ReadFile(target); string(b) != "existing-newer" {
		t.Fatalf("newer target must not be overwritten")
	}
	_ = os.Chtimes(target, now, now)
	_, rawTie, codeTie := runJSONDispatch(t, container, "unsecure", "to", outDir, "--on-conflict", "newer", "p:testpw", "--json")
	if codeTie != 0 {
		t.Fatalf("unsecure --on-conflict newer (tie) failed: %d %s", codeTie, rawTie)
	}
	if b, _ := os.ReadFile(target); string(b) != "existing-newer" {
		t.Fatalf("equal-mtime tie target must not be overwritten")
	}
	_ = os.Chtimes(target, older, older)
	_, rawNew, codeNew := runJSONDispatch(t, container, "unsecure", "to", outDir, "--on-conflict", "newer", "p:testpw", "--json")
	if codeNew != 0 {
		t.Fatalf("unsecure --on-conflict newer (newer) failed: %d %s", codeNew, rawNew)
	}
	if b, _ := os.ReadFile(target); string(b) != "from-container" {
		t.Fatalf("older target was not replaced by newer container: got %q", string(b))
	}

	// 5) replace
	if err := os.WriteFile(target, []byte("newer-again"), 0o644); err != nil {
		t.Fatal(err)
	}
	_ = os.Chtimes(target, newer, newer)
	_, rawRep, codeRep := runJSONDispatch(t, container, "unsecure", "to", outDir, "--on-conflict", "replace", "p:testpw", "--json")
	if codeRep != 0 {
		t.Fatalf("unsecure --on-conflict replace failed: %d %s", codeRep, rawRep)
	}
	if b, _ := os.ReadFile(target); string(b) != "from-container" {
		t.Fatalf("unsecure replace failed: got %q", string(b))
	}
}

func TestConflictPolicy_MoveDefaultExistingDestination(t *testing.T) {
	work, _ := setupUndoTestEnv(t)
	src := filepath.Join(work, "a.txt")
	dst := filepath.Join(work, "b.txt")
	if err := os.WriteFile(src, []byte("source-data"), 0o644); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(dst, []byte("existing-data"), 0o644); err != nil {
		t.Fatal(err)
	}

	ans, raw, code := runJSONDispatch(t, "move", src, dst, "--yes", "--json")
	if code != 10 || ans.Status != "refused" || ans.Verdict != string(VerdictNotProven) || ans.Reason != reasonConflict {
		t.Fatalf("move onto existing file without --replace: got code=%d status=%q verdict=%q reason=%q, want 10/refused/Not proven/%q raw=%s",
			code, ans.Status, ans.Verdict, ans.Reason, reasonConflict, raw)
	}
	if ans.Next == nil || ans.Next.AllowOption != "--replace" {
		t.Fatalf("move conflict expected next.allowOption=--replace, got %+v raw=%s", ans.Next, raw)
	}
	foundConflict := false
	for _, it := range ans.Items {
		if it.Kind == "conflict" && strings.EqualFold(it.Path, dst) {
			foundConflict = true
		}
	}
	if !foundConflict {
		t.Fatalf("move conflict expected conflict item for %q in %s", dst, raw)
	}
	if b, err := os.ReadFile(src); err != nil || string(b) != "source-data" {
		t.Fatalf("source must remain intact on move conflict: %v %q", err, string(b))
	}
	if b, err := os.ReadFile(dst); err != nil || string(b) != "existing-data" {
		t.Fatalf("destination must remain untouched on move conflict: %v %q", err, string(b))
	}

	// Moving a folder onto an existing file also refuses with reasonConflict.
	srcDir := filepath.Join(work, "src_dir")
	if err := os.MkdirAll(srcDir, 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(srcDir, "inner.txt"), []byte("inner"), 0o644); err != nil {
		t.Fatal(err)
	}
	ansDir, rawDir, codeDir := runJSONDispatch(t, "move", srcDir, dst, "--yes", "--json")
	if codeDir != 10 || ansDir.Status != "refused" || ansDir.Reason != reasonConflict {
		t.Fatalf("move folder onto existing file: got code=%d status=%q reason=%q, want 10/refused/%q raw=%s",
			codeDir, ansDir.Status, ansDir.Reason, reasonConflict, rawDir)
	}
}

func TestCopyIntoDenyWriteFolderPermissionReason(t *testing.T) {
	work, _ := setupUndoTestEnv(t)
	src := filepath.Join(work, "payload.txt")
	if err := os.WriteFile(src, []byte("hello"), 0o644); err != nil {
		t.Fatal(err)
	}
	denied := filepath.Join(work, "deny-write")
	if err := os.MkdirAll(denied, 0o755); err != nil {
		t.Fatal(err)
	}
	if out, err := exec.Command("icacls", denied, "/deny", "*S-1-1-0:(WD)").CombinedOutput(); err != nil {
		t.Skipf("icacls /deny unavailable: %v: %s", err, out)
	}
	t.Cleanup(func() { _ = exec.Command("icacls", denied, "/remove:d", "*S-1-1-0").Run() })

	ans, raw, code := runJSONDispatch(t, "copy", src, denied, "--json")
	if code != 12 || ans.Status != "refused" || ans.Verdict != string(VerdictNotProven) || ans.Reason != "permission" {
		t.Fatalf("copy into deny-write folder: got code=%d status=%q verdict=%q reason=%q, want 12/refused/Not proven/permission raw=%s",
			code, ans.Status, ans.Verdict, ans.Reason, raw)
	}
}
