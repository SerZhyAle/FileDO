//go:build windows

package main

import (
	"archive/zip"
	"crypto/sha256"
	"encoding/hex"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

func writeTestZipArchive(t *testing.T, zipPath, sourceName string, files map[string]string) {
	t.Helper()
	f, err := os.Create(zipPath)
	if err != nil {
		t.Fatal(err)
	}
	zw := zip.NewWriter(f)
	if sourceName != "" {
		_ = zw.SetComment("FileDO backup source=" + sourceName)
	}
	for rel, body := range files {
		w, err := zw.Create(rel)
		if err != nil {
			t.Fatal(err)
		}
		if _, err := w.Write([]byte(body)); err != nil {
			t.Fatal(err)
		}
	}
	if err := zw.Close(); err != nil {
		t.Fatal(err)
	}
	if err := f.Close(); err != nil {
		t.Fatal(err)
	}
}

func sha256FileHex(t *testing.T, p string) string {
	t.Helper()
	b, err := os.ReadFile(p)
	if err != nil {
		t.Fatal(err)
	}
	sum := sha256.Sum256(b)
	return hex.EncodeToString(sum[:])
}

func TestUniversalUndo_CompareDeleteAndUndo(t *testing.T) {
	work, fb := setupUndoTestEnv(t)
	chdirTempCheckingDeleteReports(t, work)
	src := filepath.Join(work, "src")
	dst := filepath.Join(work, "dst")
	if err := os.MkdirAll(src, 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.MkdirAll(dst, 0o755); err != nil {
		t.Fatal(err)
	}
	stamp := time.Date(2025, 6, 1, 10, 0, 0, 0, time.UTC)
	srcFile := filepath.Join(src, "same.txt")
	dstFile := filepath.Join(dst, "same.txt")
	for _, p := range []string{srcFile, dstFile} {
		if err := os.WriteFile(p, []byte("identical compare payload"), 0o644); err != nil {
			t.Fatal(err)
		}
		_ = os.Chtimes(p, stamp, stamp)
	}

	ans, raw, code := runJSONDispatch(t, "compare", src, dst, "del", "source", "--yes", "--json")
	if code != 0 || ans.Status != "done" {
		t.Fatalf("compare del failed: code=%d raw=%s", code, raw)
	}
	if ans.Undo == nil || !ans.Undo.Available || ans.Undo.Storage != "recycle-bin" || ans.Undo.RunID <= 0 {
		t.Fatalf("compare del undo unexpected: %+v (%s)", ans.Undo, raw)
	}
	if _, err := os.Stat(srcFile); !os.IsNotExist(err) {
		t.Fatalf("compare del did not remove %s", srcFile)
	}

	ansUndo, rawUndo, codeUndo := runJSONDispatch(t, "undo", fmt.Sprintf("%d", ans.Undo.RunID), "--json")
	if codeUndo != 0 || ansUndo.Status != "done" {
		t.Fatalf("undo compare del failed: code=%d raw=%s", codeUndo, rawUndo)
	}
	got, err := os.ReadFile(srcFile)
	if err != nil || string(got) != "identical compare payload" {
		t.Fatalf("restored file mismatch: %q err=%v", got, err)
	}

	// Disabled Recycle Bin refuses without --permanent, succeeds with --permanent.
	volRoot, _ := volumeRootForUndoPath(srcFile)
	fb.setVolume(volRoot, recycleVolumeInfo{Supported: false, Reason: "Recycle Bin disabled by test"})
	ansRef, rawRef, codeRef := runJSONDispatch(t, "compare", src, dst, "del", "source", "--yes", "--json")
	if codeRef != 10 || ansRef.Reason != reasonCannotUndo {
		t.Fatalf("compare del with disabled Recycle Bin: code=%d reason=%s raw=%s", codeRef, ansRef.Reason, rawRef)
	}
	ansPerm, rawPerm, codePerm := runJSONDispatch(t, "compare", src, dst, "del", "source", "--yes", "--permanent", "--json")
	if codePerm != 0 || ansPerm.Undo == nil || ansPerm.Undo.Available || ansPerm.Undo.Storage != "none" {
		t.Fatalf("compare del --permanent unexpected: code=%d undo=%+v raw=%s", codePerm, ansPerm.Undo, rawPerm)
	}
}

func TestUniversalUndo_DuplicatesDeleteAndMove(t *testing.T) {
	work, fb := setupUndoTestEnv(t)
	delDir := filepath.Join(work, "dups_del")
	mvDir := filepath.Join(work, "dups_mv")
	mvOut := filepath.Join(work, "dups_moved_out")
	for _, d := range []string{delDir, mvDir} {
		if err := os.MkdirAll(d, 0o755); err != nil {
			t.Fatal(err)
		}
	}
	body := []byte("duplicate-payload-universal-undo-0123456789")
	d1 := filepath.Join(delDir, "a.txt")
	d2 := filepath.Join(delDir, "b.txt")
	m1 := filepath.Join(mvDir, "m1.txt")
	m2 := filepath.Join(mvDir, "m2.txt")
	for _, p := range []string{d1, d2, m1, m2} {
		if err := os.WriteFile(p, body, 0o644); err != nil {
			t.Fatal(err)
		}
	}

	ansDel, rawDel, codeDel := runJSONDispatch(t, delDir, "cd", "xyz", "del", "-y", "--json")
	if codeDel != 0 || ansDel.Undo == nil || !ansDel.Undo.Available || ansDel.Undo.Storage != "recycle-bin" {
		t.Fatalf("cd del undo unexpected: code=%d undo=%+v raw=%s", codeDel, ansDel.Undo, rawDel)
	}
	if _, err := os.Stat(d2); !os.IsNotExist(err) {
		t.Fatalf("expected duplicate %s to be deleted", d2)
	}
	ansUndoDel, rawUndoDel, codeUndoDel := runJSONDispatch(t, "undo", fmt.Sprintf("%d", ansDel.Undo.RunID), "--json")
	if codeUndoDel != 0 || ansUndoDel.Status != "done" {
		t.Fatalf("undo cd del failed: code=%d raw=%s", codeUndoDel, rawUndoDel)
	}
	if _, err := os.Stat(d2); err != nil {
		t.Fatalf("expected %s restored after undo: %v", d2, err)
	}

	ansMv, rawMv, codeMv := runJSONDispatch(t, mvDir, "cd", "xyz", "move", mvOut, "-y", "--json")
	if codeMv != 0 || ansMv.Undo == nil || !ansMv.Undo.Available || ansMv.Undo.Storage != "in-place" {
		t.Fatalf("cd move undo unexpected: code=%d undo=%+v raw=%s", codeMv, ansMv.Undo, rawMv)
	}
	if _, err := os.Stat(filepath.Join(mvOut, "m2.txt")); err != nil {
		t.Fatalf("expected moved duplicate at %s: %v", mvOut, err)
	}
	ansUndoMv, rawUndoMv, codeUndoMv := runJSONDispatch(t, "undo", fmt.Sprintf("%d", ansMv.Undo.RunID), "--json")
	if codeUndoMv != 0 || ansUndoMv.Status != "done" {
		t.Fatalf("undo cd move failed: code=%d raw=%s", codeUndoMv, rawUndoMv)
	}
	if _, err := os.Stat(m2); err != nil {
		t.Fatalf("expected %s moved back after undo: %v", m2, err)
	}

	// Disabled Recycle Bin refuses cd del unless --permanent is passed.
	volRoot, _ := volumeRootForUndoPath(d1)
	fb.setVolume(volRoot, recycleVolumeInfo{Supported: false, Reason: "disabled by test"})
	ansRef, rawRef, codeRef := runJSONDispatch(t, delDir, "cd", "xyz", "del", "-y", "--json")
	if codeRef != 10 || ansRef.Reason != reasonCannotUndo {
		t.Fatalf("cd del with disabled Recycle Bin: code=%d reason=%s raw=%s", codeRef, ansRef.Reason, rawRef)
	}
	ansPerm, rawPerm, codePerm := runJSONDispatch(t, delDir, "cd", "xyz", "del", "-y", "--permanent", "--json")
	if codePerm != 0 || ansPerm.Undo == nil || ansPerm.Undo.Available || ansPerm.Undo.Storage != "none" {
		t.Fatalf("cd del --permanent unexpected: code=%d undo=%+v raw=%s", codePerm, ansPerm.Undo, rawPerm)
	}
}

func TestUniversalUndo_PlainCopyPreservesPreExisting(t *testing.T) {
	work, _ := setupUndoTestEnv(t)
	src := filepath.Join(work, "copy_src")
	dst := filepath.Join(work, "copy_dst")
	if err := os.MkdirAll(filepath.Join(src, "sub"), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.MkdirAll(dst, 0o755); err != nil {
		t.Fatal(err)
	}
	preExisting := filepath.Join(dst, "existing.txt")
	if err := os.WriteFile(preExisting, []byte("keep me"), 0o644); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(src, "new1.txt"), []byte("alpha"), 0o644); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(src, "sub", "new2.txt"), []byte("beta"), 0o644); err != nil {
		t.Fatal(err)
	}

	ans, raw, code := runJSONDispatch(t, "copy", src, dst, "--json")
	if code != 0 || ans.Undo == nil || !ans.Undo.Available || ans.Undo.Storage != "in-place" || ans.Undo.RunID <= 0 {
		t.Fatalf("plain copy undo unexpected: code=%d undo=%+v raw=%s", code, ans.Undo, raw)
	}
	// Modify one copied file -> undo must keep modified file as conflict while removing untouched new files & empty created dirs.
	copiedNew2 := filepath.Join(dst, "sub", "new2.txt")
	if err := os.WriteFile(copiedNew2, []byte("user edited"), 0o644); err != nil {
		t.Fatal(err)
	}

	ansUndo, rawUndo, codeUndo := runJSONDispatch(t, "undo", fmt.Sprintf("%d", ans.Undo.RunID), "--json")
	if codeUndo == 0 || int(ansUndo.Numbers["conflictCount"].(float64)) != 1 {
		t.Fatalf("expected conflict on modified copied file: code=%d raw=%s", codeUndo, rawUndo)
	}
	if _, err := os.Stat(filepath.Join(dst, "new1.txt")); !os.IsNotExist(err) {
		t.Fatalf("expected untouched new1.txt removed on undo")
	}
	if _, err := os.Stat(copiedNew2); err != nil {
		t.Fatalf("expected modified copiedNew2 preserved: %v", err)
	}
	if got, err := os.ReadFile(preExisting); err != nil || string(got) != "keep me" {
		t.Fatalf("pre-existing file altered: %q err=%v", got, err)
	}

	// Clean plain copy without conflicts removes new subdirs too and keeps preExisting.
	dstClean := filepath.Join(work, "copy_dst_clean")
	if err := os.MkdirAll(dstClean, 0o755); err != nil {
		t.Fatal(err)
	}
	preClean := filepath.Join(dstClean, "existing.txt")
	if err := os.WriteFile(preClean, []byte("stay"), 0o644); err != nil {
		t.Fatal(err)
	}
	ans2, raw2, code2 := runJSONDispatch(t, "copy", src, dstClean, "--json")
	if code2 != 0 || ans2.Undo == nil || !ans2.Undo.Available {
		t.Fatalf("plain copy 2 failed: code=%d raw=%s", code2, raw2)
	}
	ansU2, rawU2, codeU2 := runJSONDispatch(t, "undo", fmt.Sprintf("%d", ans2.Undo.RunID), "--json")
	if codeU2 != 0 || ansU2.Status != "done" {
		t.Fatalf("undo clean copy failed: code=%d raw=%s", codeU2, rawU2)
	}
	if _, err := os.Stat(filepath.Join(dstClean, "sub")); !os.IsNotExist(err) {
		t.Fatalf("expected newly created empty subdir removed on undo")
	}
	if got, err := os.ReadFile(preClean); err != nil || string(got) != "stay" {
		t.Fatalf("pre-existing file removed or changed: %q err=%v", got, err)
	}

	// --no-undo disables copy undo tracking.
	dstNoUndo := filepath.Join(work, "copy_no_undo")
	ansNo, rawNo, codeNo := runJSONDispatch(t, "copy", src, dstNoUndo, "--no-undo", "--json")
	if codeNo != 0 || ansNo.Undo == nil || ansNo.Undo.Available || ansNo.Undo.Storage != "none" {
		t.Fatalf("copy --no-undo unexpected: code=%d undo=%+v raw=%s", codeNo, ansNo.Undo, rawNo)
	}
}

func TestUniversalUndo_RehashRestoresExactBytesAndHash(t *testing.T) {
	work, fb := setupUndoTestEnv(t)
	txtFile := filepath.Join(work, "note.txt")
	origBody := []byte("hello rehash undo test\n")
	if err := os.WriteFile(txtFile, origBody, 0o644); err != nil {
		t.Fatal(err)
	}
	origHash := sha256FileHex(t, txtFile)

	ans, raw, code := runJSONDispatch(t, "rehash", txtFile, "--json")
	if code != 0 || ans.Undo == nil || !ans.Undo.Available || ans.Undo.Storage != "recycle-bin" || ans.Undo.RunID <= 0 {
		t.Fatalf("rehash undo unexpected: code=%d undo=%+v raw=%s", code, ans.Undo, raw)
	}
	if gotHash := sha256FileHex(t, txtFile); gotHash == origHash {
		t.Fatalf("expected rehash to change hash, still %s", gotHash)
	}

	ansUndo, rawUndo, codeUndo := runJSONDispatch(t, "undo", fmt.Sprintf("%d", ans.Undo.RunID), "--json")
	if codeUndo != 0 || ansUndo.Status != "done" {
		t.Fatalf("undo rehash failed: code=%d raw=%s", codeUndo, rawUndo)
	}
	gotBody, err := os.ReadFile(txtFile)
	if err != nil || string(gotBody) != string(origBody) || sha256FileHex(t, txtFile) != origHash {
		t.Fatalf("rehash undo did not restore original bytes/hash: %q err=%v", gotBody, err)
	}

	// Disabled Recycle Bin refuses rehash unless --permanent is passed.
	volRoot, _ := volumeRootForUndoPath(txtFile)
	fb.setVolume(volRoot, recycleVolumeInfo{Supported: false, Reason: "disabled by test"})
	ansRef, rawRef, codeRef := runJSONDispatch(t, "rehash", txtFile, "--json")
	if codeRef != 10 || ansRef.Reason != reasonCannotUndo {
		t.Fatalf("rehash with disabled Recycle Bin: code=%d reason=%s raw=%s", codeRef, ansRef.Reason, rawRef)
	}
	ansPerm, rawPerm, codePerm := runJSONDispatch(t, "rehash", txtFile, "--permanent", "--json")
	if codePerm != 0 || ansPerm.Undo == nil || ansPerm.Undo.Available || ansPerm.Undo.Storage != "none" {
		t.Fatalf("rehash --permanent unexpected: code=%d undo=%+v raw=%s", codePerm, ansPerm.Undo, rawPerm)
	}
}

func TestUniversalUndo_RestoreAndOptionalDelete(t *testing.T) {
	work, _ := setupUndoTestEnv(t)
	zipPath := filepath.Join(work, "bundle.zip")
	writeTestZipArchive(t, zipPath, "bundle", map[string]string{
		"a.txt":     "alpha",
		"sub/b.txt": "beta",
	})

	mixedParent := filepath.Join(work, "mixed")
	if err := os.MkdirAll(mixedParent, 0o755); err != nil {
		t.Fatal(err)
	}
	unrelated := filepath.Join(mixedParent, "keep.txt")
	if err := os.WriteFile(unrelated, []byte("do not touch"), 0o644); err != nil {
		t.Fatal(err)
	}

	ansR, rawR, codeR := runJSONDispatch(t, "restore", zipPath, "to", mixedParent, "--json")
	if codeR != 0 || ansR.Undo == nil || !ansR.Undo.Available || ansR.Undo.Storage != "in-place" {
		t.Fatalf("restore undo unexpected: code=%d undo=%+v raw=%s", codeR, ansR.Undo, rawR)
	}
	restoredDir := ansR.Artifacts["restored"]
	if _, err := os.Stat(filepath.Join(restoredDir, "sub", "b.txt")); err != nil {
		t.Fatalf("restored file missing: %v", err)
	}
	ansUR, rawUR, codeUR := runJSONDispatch(t, "undo", fmt.Sprintf("%d", ansR.Undo.RunID), "--json")
	if codeUR != 0 || ansUR.Status != "done" {
		t.Fatalf("undo restore failed: code=%d raw=%s", codeUR, rawUR)
	}
	if _, err := os.Stat(restoredDir); !os.IsNotExist(err) {
		t.Fatalf("expected restored folder %s removed on undo", restoredDir)
	}
	if got, err := os.ReadFile(unrelated); err != nil || string(got) != "do not touch" {
		t.Fatalf("unrelated file altered: %q err=%v", got, err)
	}

	// Restore with del y moves archive to Recycle Bin and undo restores archive + removes extracted files.
	outDel := filepath.Join(work, "restore_del_out")
	if err := os.MkdirAll(outDel, 0o755); err != nil {
		t.Fatal(err)
	}
	ansRD, rawRD, codeRD := runJSONDispatch(t, "restore", zipPath, "to", outDel, "del", "y", "--json")
	if codeRD != 0 || ansRD.Undo == nil || !ansRD.Undo.Available || ansRD.Undo.Storage != "recycle-bin" {
		t.Fatalf("restore del undo unexpected: code=%d undo=%+v raw=%s", codeRD, ansRD.Undo, rawRD)
	}
	if _, err := os.Stat(zipPath); !os.IsNotExist(err) {
		t.Fatalf("expected archive %s moved to Recycle Bin", zipPath)
	}
	ansURD, rawURD, codeURD := runJSONDispatch(t, "undo", fmt.Sprintf("%d", ansRD.Undo.RunID), "--json")
	if codeURD != 0 || ansURD.Status != "done" {
		t.Fatalf("undo restore del failed: code=%d raw=%s", codeURD, rawURD)
	}
	if _, err := os.Stat(zipPath); err != nil {
		t.Fatalf("expected archive %s restored on undo: %v", zipPath, err)
	}
	if _, err := os.Stat(ansRD.Artifacts["restored"]); !os.IsNotExist(err) {
		t.Fatalf("expected restored folder removed on undo")
	}
}

func TestUniversalUndo_FdsecSecureAndUnsecureDel(t *testing.T) {
	work, _ := setupUndoTestEnv(t)
	t.Setenv("FILEDO_TEST_CRED_321", "pw-321-secret")
	t.Setenv("FILEDO_TEST_WRONG_321", "wrong-pw-321")

	secretName := "top_secret_321.txt"
	src := filepath.Join(work, secretName)
	if err := os.WriteFile(src, []byte("classified 321 payload"), 0o644); err != nil {
		t.Fatal(err)
	}

	// 1. secure del -y moves original to Recycle Bin and records undo run without leaking password.
	ansSec, rawSec, codeSec := runJSONDispatch(t, src, "secure", "del", "-y", "pe:FILEDO_TEST_CRED_321", "--json")
	if codeSec != 0 || ansSec.Undo == nil || !ansSec.Undo.Available || ansSec.Undo.Storage != "recycle-bin" {
		t.Fatalf("secure del undo unexpected: code=%d undo=%+v raw=%s", codeSec, ansSec.Undo, rawSec)
	}
	container := ansSec.Artifacts["container"]
	if _, err := os.Stat(src); !os.IsNotExist(err) {
		t.Fatalf("expected original %s removed after secure del", src)
	}
	ansUndoSec, rawUndoSec, codeUndoSec := runJSONDispatch(t, "undo", fmt.Sprintf("%d", ansSec.Undo.RunID), "--json")
	if codeUndoSec != 0 || ansUndoSec.Status != "done" {
		t.Fatalf("undo secure del failed: code=%d raw=%s", codeUndoSec, rawUndoSec)
	}
	if got, err := os.ReadFile(src); err != nil || string(got) != "classified 321 payload" {
		t.Fatalf("original not restored after undo: %q err=%v", got, err)
	}

	// 2. Wrong password unsecure del opens no undo journal and never leaks sealed true name or password.
	outDir := filepath.Join(work, "unsec_out")
	if err := os.MkdirAll(outDir, 0o755); err != nil {
		t.Fatal(err)
	}
	runsBefore, _, _, _ := listUndoRuns(50, true)
	_, rawBad, codeBad := runJSONDispatch(t, container, "unsecure", "to", outDir, "del", "-y", "pe:FILEDO_TEST_WRONG_321", "--json")
	if codeBad != fdsecExitCredentialOrTamper {
		t.Fatalf("wrong password unsecure: code=%d raw=%s", codeBad, rawBad)
	}
	runsAfter, _, _, _ := listUndoRuns(50, true)
	if len(runsAfter) != len(runsBefore) {
		t.Fatalf("failed unsecure created undo run: before=%d after=%d", len(runsBefore), len(runsAfter))
	}

	// 3. unsecure del -y moves container to Recycle Bin and undo restores container; journal never logs sealed name/password.
	ansUns, rawUns, codeUns := runJSONDispatch(t, container, "unsecure", "to", outDir, "del", "-y", "pe:FILEDO_TEST_CRED_321", "--json")
	if codeUns != 0 || ansUns.Undo == nil || !ansUns.Undo.Available || ansUns.Undo.Storage != "recycle-bin" {
		t.Fatalf("unsecure del undo unexpected: code=%d undo=%+v raw=%s", codeUns, ansUns.Undo, rawUns)
	}
	st, err := loadUndoRun(ansUns.Undo.RunID)
	if err != nil {
		t.Fatal(err)
	}
	if strings.Contains(st.Header.Summary, secretName) || strings.Contains(st.Header.Summary, "pw-321-secret") {
		t.Fatalf("undo summary leaked secret name or password: %q", st.Header.Summary)
	}
	ansUndoUns, rawUndoUns, codeUndoUns := runJSONDispatch(t, "undo", fmt.Sprintf("%d", ansUns.Undo.RunID), "--json")
	if codeUndoUns != 0 || ansUndoUns.Status != "done" {
		t.Fatalf("undo unsecure del failed: code=%d raw=%s", codeUndoUns, rawUndoUns)
	}
	if _, err := os.Stat(container); err != nil {
		t.Fatalf("expected container %s restored on undo: %v", container, err)
	}

	// 4. wipe stays permanent and non-undoable.
	wipeSrc := filepath.Join(work, "wipe_secret.txt")
	if err := os.WriteFile(wipeSrc, []byte("wipe me"), 0o644); err != nil {
		t.Fatal(err)
	}
	ansWipe, rawWipe, codeWipe := runJSONDispatch(t, wipeSrc, "secure", "wipe", "-y", "pe:FILEDO_TEST_CRED_321", "--json")
	if codeWipe != 0 || ansWipe.Undo == nil || ansWipe.Undo.Available || ansWipe.Undo.Storage != "none" {
		t.Fatalf("secure wipe undo unexpected: code=%d undo=%+v raw=%s", codeWipe, ansWipe.Undo, rawWipe)
	}
}

func TestUndoListIncludesSetMetaRuns(t *testing.T) {
	setupUndoTestEnv(t)
	work := t.TempDir()
	path := filepath.Join(work, "meta_sample.txt")
	if err := os.WriteFile(path, []byte("hello"), 0o644); err != nil {
		t.Fatal(err)
	}

	// Missing destination must not be reported recoverable.
	if isEntryRecoverable(&undoEntryState{Op: undoOpSetMeta, Dst: filepath.Join(work, "missing.txt")}) {
		t.Fatalf("expected missing set_meta target to be non-recoverable")
	}

	// 1. Finished touch run appears in undo list without --all and undo restores mtime.
	origState, err := readMetaState(path)
	if err != nil {
		t.Fatal(err)
	}
	ansTouch, rawTouch, codeTouch := runJSONDispatch(t, "touch", "--modified", "--date", "2020-01-02 03:04:05", path, "--json")
	if codeTouch != 0 || ansTouch.Undo == nil || !ansTouch.Undo.Available {
		t.Fatalf("touch failed: code=%d undo=%+v raw=%s", codeTouch, ansTouch.Undo, rawTouch)
	}
	runs, _, hidden, err := listUndoRuns(50, false)
	if err != nil {
		t.Fatal(err)
	}
	var foundTouch bool
	for _, r := range runs {
		if r.RunID == ansTouch.Undo.RunID && r.Availability == "available" {
			foundTouch = true
		}
	}
	if !foundTouch {
		t.Fatalf("touch run %d missing from undo list without --all (hidden=%d, runs=%+v)", ansTouch.Undo.RunID, hidden, runs)
	}
	ansUndoTouch, rawUndoTouch, codeUndoTouch := runJSONDispatch(t, "undo", fmt.Sprintf("%d", ansTouch.Undo.RunID), "--json")
	if codeUndoTouch != 0 || ansUndoTouch.Status != "done" {
		t.Fatalf("undo touch failed: code=%d raw=%s", codeUndoTouch, rawUndoTouch)
	}
	afterTouch, err := readMetaState(path)
	if err != nil {
		t.Fatal(err)
	}
	if !metaSameInstant(afterTouch.times.modified, origState.times.modified) {
		t.Fatalf("touch undo did not restore mtime: got %v want %v", afterTouch.times.modified, origState.times.modified)
	}

	// 2. Finished attrib run appears in undo list without --all and undo restores attrs.
	ansAttrib, rawAttrib, codeAttrib := runJSONDispatch(t, "attrib", "+r", path, "--json")
	if codeAttrib != 0 || ansAttrib.Undo == nil || !ansAttrib.Undo.Available {
		t.Fatalf("attrib failed: code=%d undo=%+v raw=%s", codeAttrib, ansAttrib.Undo, rawAttrib)
	}
	runs, _, hidden, err = listUndoRuns(50, false)
	if err != nil {
		t.Fatal(err)
	}
	var foundAttrib bool
	for _, r := range runs {
		if r.RunID == ansAttrib.Undo.RunID && r.Availability == "available" {
			foundAttrib = true
		}
	}
	if !foundAttrib {
		t.Fatalf("attrib run %d missing from undo list without --all (hidden=%d, runs=%+v)", ansAttrib.Undo.RunID, hidden, runs)
	}
	ansUndoAttrib, rawUndoAttrib, codeUndoAttrib := runJSONDispatch(t, "undo", fmt.Sprintf("%d", ansAttrib.Undo.RunID), "--json")
	if codeUndoAttrib != 0 || ansUndoAttrib.Status != "done" {
		t.Fatalf("undo attrib failed: code=%d raw=%s", codeUndoAttrib, rawUndoAttrib)
	}
	afterAttrib, err := readMetaState(path)
	if err != nil {
		t.Fatal(err)
	}
	if afterAttrib.attrs&metaAttrMask != origState.attrs&metaAttrMask {
		t.Fatalf("attrib undo did not restore attrs: got %v want %v", afterAttrib.attrs&metaAttrMask, origState.attrs&metaAttrMask)
	}
}

func TestUniversalUndo_BatchParentUndoReversesAllSteps(t *testing.T) {
	work, _ := setupUndoTestEnv(t)
	srcDir := filepath.Join(work, "batch_src")
	dstDir := filepath.Join(work, "batch_dst")
	movedDst := filepath.Join(work, "batch_moved.txt")
	delTarget := filepath.Join(work, "batch_del.txt")
	if err := os.MkdirAll(srcDir, 0o755); err != nil {
		t.Fatal(err)
	}
	copyFileSrc := filepath.Join(srcDir, "c.txt")
	moveSrc := filepath.Join(work, "batch_move_src.txt")
	if err := os.WriteFile(copyFileSrc, []byte("batch-copy"), 0o644); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(moveSrc, []byte("batch-move"), 0o644); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(delTarget, []byte("batch-delete"), 0o644); err != nil {
		t.Fatal(err)
	}

	lst := filepath.Join(work, "script.lst")
	script := fmt.Sprintf("copy \"%s\" \"%s\"\nmove \"%s\" \"%s\" --yes\ndelete \"%s\" --yes\n",
		srcDir, dstDir, moveSrc, movedDst, delTarget)
	if err := os.WriteFile(lst, []byte(script), 0o644); err != nil {
		t.Fatal(err)
	}

	ans, raw, code := runJSONDispatch(t, "from", lst, "--json")
	if code != 0 || ans.Status != "done" {
		t.Fatalf("batch failed: code=%d raw=%s", code, raw)
	}
	if ans.Undo == nil || !ans.Undo.Available || ans.Undo.RunID <= 0 {
		t.Fatalf("batch undo unexpected: %+v (%s)", ans.Undo, raw)
	}
	batchRunID := ans.Undo.RunID

	// Dry-run undo previews all child steps.
	ansDry, rawDry, codeDry := runJSONDispatch(t, "undo", fmt.Sprintf("%d", batchRunID), "--dry-run", "--json")
	if codeDry != 0 || int(ansDry.Numbers["plannedFiles"].(float64)) != 3 {
		t.Fatalf("batch undo dry-run unexpected: code=%d planned=%v raw=%s", codeDry, ansDry.Numbers["plannedFiles"], rawDry)
	}

	// Undo batch reverses copy, move, and delete in reverse order.
	ansUndo, rawUndo, codeUndo := runJSONDispatch(t, "undo", fmt.Sprintf("%d", batchRunID), "--json")
	if codeUndo != 0 || ansUndo.Status != "done" {
		t.Fatalf("undo batch failed: code=%d raw=%s", codeUndo, rawUndo)
	}
	if _, err := os.Stat(dstDir); !os.IsNotExist(err) {
		t.Fatalf("expected copied directory %s removed after batch undo", dstDir)
	}
	if got, err := os.ReadFile(moveSrc); err != nil || string(got) != "batch-move" {
		t.Fatalf("expected moved file restored to %s: %q err=%v", moveSrc, got, err)
	}
	if _, err := os.Stat(movedDst); !os.IsNotExist(err) {
		t.Fatalf("expected moved destination %s removed after batch undo", movedDst)
	}
	if got, err := os.ReadFile(delTarget); err != nil || string(got) != "batch-delete" {
		t.Fatalf("expected deleted file restored to %s: %q err=%v", delTarget, got, err)
	}

	// Re-running undo on batch says alreadyUndone.
	ansAgain, rawAgain, codeAgain := runJSONDispatch(t, "undo", fmt.Sprintf("%d", batchRunID), "--json")
	if codeAgain != 0 || ansAgain.Data["alreadyUndone"] != true {
		t.Fatalf("second batch undo unexpected: code=%d raw=%s", codeAgain, rawAgain)
	}
}
