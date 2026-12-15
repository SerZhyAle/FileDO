//go:build windows

package main

import (
	"bytes"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"reflect"
	"strings"
	"testing"
	"time"

	"filedo/backupzip"
	"filedo/fdsec"
	"filedo/statedir"
)

func TestSplitVerbFirstDupArgs(t *testing.T) {
	roots, opts, err := splitVerbFirstDupArgs([]string{
		`D:\Library`, `D:\Inbox`, "--prefer-dir", `D:\Library`,
		"archive-del", `D:\Backups\dups.zip`, "--prune-empty-dirs", "-y",
	})
	if err != nil {
		t.Fatalf("unexpected error: %v", err)
	}
	if !reflect.DeepEqual(roots, []string{`D:\Library`, `D:\Inbox`}) {
		t.Fatalf("roots = %v", roots)
	}
	wantOpts := []string{"--prefer-dir", `D:\Library`, "archive-del", `D:\Backups\dups.zip`, "--prune-empty-dirs", "-y"}
	if !reflect.DeepEqual(opts, wantOpts) {
		t.Fatalf("opts = %v, want %v", opts, wantOpts)
	}

	// Leading --prefer-dir before roots stays valid.
	roots2, opts2, err := splitVerbFirstDupArgs([]string{"--prefer-dir", `D:\Library`, `D:\Library`, `D:\Inbox`, "del", "-y"})
	if err != nil || len(roots2) != 2 || len(opts2) != 4 {
		t.Fatalf("leading --prefer-dir split failed: roots=%v opts=%v err=%v", roots2, opts2, err)
	}

	// Trailing typo after an action word must stay in opts so Validate refuses it.
	_, opts3, err := splitVerbFirstDupArgs([]string{`D:\Library`, "del", "nwe", "-y"})
	if err != nil {
		t.Fatalf("unexpected split error: %v", err)
	}
	if !reflect.DeepEqual(opts3, []string{"del", "nwe", "-y"}) {
		t.Fatalf("typo should remain in opts: %v", opts3)
	}
}

func TestDupArchiveDel_MultiRootPreferDirRecycleBinAndUndo(t *testing.T) {
	t.Setenv(statedir.EnvOverride, t.TempDir())
	_ = newFakeRecycleBackend(t)

	root := t.TempDir()
	libDir := filepath.Join(root, "Library")
	inboxDir := filepath.Join(root, "Inbox")
	nestedDir := filepath.Join(inboxDir, "drop")
	archiveDst := filepath.Join(root, "dups-backup.zip")

	body := bytes.Repeat([]byte("safe-duplicate-payload-"), 200)
	libFile := filepath.Join(libDir, "photo.bin")
	in1 := filepath.Join(nestedDir, "copy1.bin")
	in2 := filepath.Join(nestedDir, "copy2.bin")
	writeArchiveFixtureFile(t, libFile, string(body))
	dupSetCreated(t, libFile, dupBase, dupBase)
	writeArchiveFixtureFile(t, in1, string(body))
	dupSetCreated(t, in1, dupBase.Add(time.Hour), dupBase)
	writeArchiveFixtureFile(t, in2, string(body))
	dupSetCreated(t, in2, dupBase.Add(2*time.Hour), dupBase)

	ans, raw, code := runJSONDispatch(t,
		"cd", libDir, inboxDir,
		"--prefer-dir", libDir,
		"archive-del", archiveDst,
		"--prune-empty-dirs", "-y", "--json",
	)
	if code != 0 || ans.Status != "done" {
		t.Fatalf("archive-del failed: code=%d raw=%s", code, raw)
	}
	if _, err := os.Stat(libFile); err != nil {
		t.Fatalf("preferred Library copy must stay untouched: %v", err)
	}
	if _, err := os.Stat(in1); !errors.Is(err, os.ErrNotExist) {
		t.Fatalf("Inbox duplicate 1 must be removed: %v", err)
	}
	if _, err := os.Stat(in2); !errors.Is(err, os.ErrNotExist) {
		t.Fatalf("Inbox duplicate 2 must be removed: %v", err)
	}
	if _, err := os.Stat(nestedDir); !errors.Is(err, os.ErrNotExist) {
		t.Fatalf("empty nested Inbox folder should be pruned: %v", err)
	}
	if _, err := os.Stat(inboxDir); err != nil {
		t.Fatalf("scan root Inbox itself must remain: %v", err)
	}

	if _, err := backupzip.VerifyArchive(archiveDst, backupzip.VerifyArchiveOptions{}); err != nil {
		t.Fatalf("VerifyArchive failed: %v", err)
	}
	entries := readZipEntriesMap(t, archiveDst)
	if len(entries) != 2 || entries["Inbox/drop/copy1.bin"] != string(body) || entries["Inbox/drop/copy2.bin"] != string(body) {
		t.Fatalf("unexpected archive entries (want preserved relative paths): %v", entries)
	}

	if v, _ := ans.Data["archiveVerified"].(bool); !v {
		t.Fatalf("expected archiveVerified=true in JSON data: %v", ans.Data)
	}
	if gotPath, _ := ans.Data["archivePath"].(string); !strings.EqualFold(filepath.Clean(gotPath), filepath.Clean(archiveDst)) {
		t.Fatalf("archivePath=%q, want %q", gotPath, archiveDst)
	}
	if gotDel, _ := ans.Numbers["deleted"].(float64); gotDel != 2 {
		t.Fatalf("deleted=%v, want 2", ans.Numbers["deleted"])
	}
	if gotPruned, _ := ans.Numbers["emptyDirsRemoved"].(float64); gotPruned != 1 {
		t.Fatalf("emptyDirsRemoved=%v, want 1", ans.Numbers["emptyDirsRemoved"])
	}
	if ans.Undo == nil || !ans.Undo.Available || ans.Undo.RunID <= 0 {
		t.Fatalf("expected undo runId for Recycle Bin deletions: %+v", ans.Undo)
	}

	// Undo restores both Inbox copies back to their original paths even after
	// --prune-empty-dirs removed Inbox/drop, while the verified archive remains.
	undoAns, undoRaw, undoCode := runJSONDispatch(t, "undo", fmt.Sprintf("%d", ans.Undo.RunID), "--yes", "--json")
	if undoCode != 0 || undoAns.Status != "done" {
		t.Fatalf("undo failed: code=%d raw=%s", undoCode, undoRaw)
	}
	for _, p := range []string{in1, in2} {
		b, err := os.ReadFile(p)
		if err != nil || !bytes.Equal(b, body) {
			t.Fatalf("undo did not restore %s intact: err=%v len=%d", p, err, len(b))
		}
	}
	if _, err := os.Stat(archiveDst); err != nil {
		t.Fatalf("verified archive must stay intact after undo: %v", err)
	}
}

func TestDupArchiveDel_SealedContainer(t *testing.T) {
	t.Setenv(statedir.EnvOverride, t.TempDir())
	_ = newFakeRecycleBackend(t)
	t.Setenv("TEST_DUP_SEAL_PW", "dup-s3cr3t")

	root := t.TempDir()
	libDir := filepath.Join(root, "Library")
	inboxDir := filepath.Join(root, "Inbox")
	dst := filepath.Join(root, "dups.fd-sec")

	body := bytes.Repeat([]byte("sealed-dup-content-"), 150)
	writeArchiveFixtureFile(t, filepath.Join(libDir, "orig.bin"), string(body))
	writeArchiveFixtureFile(t, filepath.Join(inboxDir, "dup.bin"), string(body))

	ans, raw, code := runJSONDispatch(t,
		"cd", libDir, inboxDir,
		"--prefer-dir", libDir,
		"archive-del", dst, "sec", "pe:TEST_DUP_SEAL_PW", "-y", "--json",
	)
	if code != 0 || ans.Status != "done" {
		t.Fatalf("sealed archive-del failed: code=%d raw=%s", code, raw)
	}
	if sealedFlag, _ := ans.Data["sealed"].(bool); !sealedFlag {
		t.Fatalf("expected sealed=true: %v", ans.Data)
	}
	if _, err := os.Stat(filepath.Join(inboxDir, "dup.bin")); !errors.Is(err, os.ErrNotExist) {
		t.Fatalf("duplicate should be removed after sealed verification: %v", err)
	}

	f, err := os.Open(dst)
	if err != nil {
		t.Fatalf("open sealed container: %v", err)
	}
	defer f.Close()
	c, err := fdsec.Open(f, fdsec.Credential("dup-s3cr3t"))
	if err != nil {
		t.Fatalf("fdsec.Open failed: %v", err)
	}
	tmpZip := filepath.Join(t.TempDir(), "unsealed-dups.zip")
	out, err := os.Create(tmpZip)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := c.Unpack(out); err != nil {
		_ = out.Close()
		t.Fatalf("fdsec.Unpack failed: %v", err)
	}
	_ = out.Close()
	entries := readZipEntriesMap(t, tmpZip)
	if entries["Inbox/dup.bin"] != string(body) {
		t.Fatalf("unexpected unsealed entries: %v", entries)
	}
}

func TestDupArchiveDel_FailedVerifyAbortsZeroDeletes(t *testing.T) {
	t.Setenv(statedir.EnvOverride, t.TempDir())
	_ = newFakeRecycleBackend(t)

	root := t.TempDir()
	libDir := filepath.Join(root, "Library")
	inboxDir := filepath.Join(root, "Inbox")
	dst := filepath.Join(root, "corrupt.zip")

	body := bytes.Repeat([]byte("must-stay-intact-"), 150)
	libFile := filepath.Join(libDir, "keep.bin")
	inFile := filepath.Join(inboxDir, "dup.bin")
	writeArchiveFixtureFile(t, libFile, string(body))
	writeArchiveFixtureFile(t, inFile, string(body))

	prev := dupArchiveBeforeVerify
	dupArchiveBeforeVerify = func(partialPath string) {
		_ = os.WriteFile(partialPath, []byte("corrupted-zip-bytes"), 0o644)
	}
	defer func() { dupArchiveBeforeVerify = prev }()

	ans, raw, code := runJSONDispatch(t,
		"cd", libDir, inboxDir,
		"--prefer-dir", libDir,
		"archive-del", dst, "-y", "--json",
	)
	if code != 1 || ans.Status != "defect" {
		t.Fatalf("expected exit 1 defect on verify failure, got code=%d raw=%s", code, raw)
	}
	if _, err := os.Stat(dst); !errors.Is(err, os.ErrNotExist) {
		t.Fatalf("corrupted final archive must not exist: %v", err)
	}
	if _, err := os.Stat(dst + ".filedo-partial"); !errors.Is(err, os.ErrNotExist) {
		t.Fatalf("corrupted partial archive must be discarded: %v", err)
	}
	if _, err := os.Stat(libFile); err != nil {
		t.Fatalf("Library copy must stay intact: %v", err)
	}
	if _, err := os.Stat(inFile); err != nil {
		t.Fatalf("Inbox duplicate must stay intact when archive verification fails: %v", err)
	}
}

func TestDupArchiveDel_LockedFileMidDeleteKeepsArchiveAndUndo(t *testing.T) {
	t.Setenv(statedir.EnvOverride, t.TempDir())
	fb := newFakeRecycleBackend(t)

	root := t.TempDir()
	libDir := filepath.Join(root, "Library")
	inboxDir := filepath.Join(root, "Inbox")
	dst := filepath.Join(root, "midfail.zip")

	body := bytes.Repeat([]byte("mid-delete-lock-test-"), 150)
	libFile := filepath.Join(libDir, "keep.bin")
	in1 := filepath.Join(inboxDir, "a_first.bin")
	in2 := filepath.Join(inboxDir, "b_locked.bin")
	in3 := filepath.Join(inboxDir, "c_untouched.bin")
	for _, p := range []string{libFile, in1, in2, in3} {
		writeArchiveFixtureFile(t, p, string(body))
		dupSetCreated(t, p, dupBase, dupBase)
	}

	prevRecycle := undoRecycle
	undoRecycle = &failingRecycleBackend{fakeRecycleBackend: fb, failTarget: in2}
	t.Cleanup(func() { undoRecycle = prevRecycle })

	ans, raw, code := runJSONDispatch(t,
		"cd", libDir, inboxDir,
		"--prefer-dir", libDir,
		"archive-del", dst, "-y", "--json",
	)
	if code == 0 {
		t.Fatalf("expected non-zero exit on mid-delete lock: raw=%s", raw)
	}
	if _, err := os.Stat(dst); err != nil {
		t.Fatalf("verified archive must remain intact on mid-delete failure: %v", err)
	}
	if _, err := os.Stat(in1); !errors.Is(err, os.ErrNotExist) {
		t.Fatalf("first duplicate should have been recycled: %v", err)
	}
	if _, err := os.Stat(in2); err != nil {
		t.Fatalf("locked duplicate must remain on disk: %v", err)
	}
	if _, err := os.Stat(in3); err != nil {
		t.Fatalf("remaining duplicate after lock must remain untouched: %v", err)
	}
	if ans.Undo == nil || !ans.Undo.Available || ans.Undo.RunID <= 0 {
		t.Fatalf("already-completed undo entry must stay available: %+v", ans.Undo)
	}
	if v, _ := ans.Data["archiveVerified"].(bool); !v {
		t.Fatalf("archiveVerified should remain true in JSON output: %v", ans.Data)
	}
	rem, _ := ans.Data["remainingDuplicates"].([]interface{})
	if len(rem) != 1 || !strings.EqualFold(fmt.Sprint(rem[0]), in3) {
		t.Fatalf("remainingDuplicates = %v, want [%s]", ans.Data["remainingDuplicates"], in3)
	}
}

func TestDupArchiveDel_DryRun(t *testing.T) {
	t.Setenv(statedir.EnvOverride, t.TempDir())
	_ = newFakeRecycleBackend(t)

	root := t.TempDir()
	libDir := filepath.Join(root, "Library")
	inboxDir := filepath.Join(root, "Inbox")
	dst := filepath.Join(root, "dry-dups.zip")

	body := bytes.Repeat([]byte("dry-run-dup-"), 150)
	writeArchiveFixtureFile(t, filepath.Join(libDir, "orig.bin"), string(body))
	writeArchiveFixtureFile(t, filepath.Join(inboxDir, "dup.bin"), string(body))

	ans, raw, code := runJSONDispatch(t,
		"cd", libDir, inboxDir,
		"--prefer-dir", libDir,
		"archive-del", dst, "--prune-empty-dirs", "--dry-run", "--json",
	)
	if code != 0 || ans.Status != "done" {
		t.Fatalf("dry-run failed: code=%d raw=%s", code, raw)
	}
	if dr, _ := ans.Data["dryRun"].(bool); !dr {
		t.Fatalf("expected dryRun=true: %v", ans.Data)
	}
	if _, err := os.Stat(dst); !errors.Is(err, os.ErrNotExist) {
		t.Fatalf("dry-run must not write archive: %v", err)
	}
	if _, err := os.Stat(filepath.Join(inboxDir, "dup.bin")); err != nil {
		t.Fatalf("dry-run must not delete duplicates: %v", err)
	}
}

func TestDupArchiveDel_CredentialRedaction(t *testing.T) {
	in := []string{"filedo.exe", "cd", `D:\Lib`, `D:\Inbox`, "--prefer-dir", `D:\Lib`, "archive-del", `D:\out.fd-sec`, "sec", "p:hunter2", "--prune-empty-dirs", "-y"}
	got := redactCredentialArgs(in)
	want := []string{"filedo.exe", "cd", `D:\Lib`, `D:\Inbox`, "--prefer-dir", `D:\Lib`, "archive-del", `D:\out.fd-sec`, "sec", "p:***", "--prune-empty-dirs", "-y"}
	if !reflect.DeepEqual(got, want) {
		t.Fatalf("redactCredentialArgs(cd archive-del sec) = %v, want %v", got, want)
	}

	// File literally named "cd" passed to fdsec secure still redacts its bare password.
	inFdsec := []string{"filedo.exe", "cd", "secure", "mybarepassword"}
	gotFdsec := redactCredentialArgs(inFdsec)
	if gotFdsec[3] != "***" {
		t.Fatalf("fdsec command on file named 'cd' failed to redact password: %v", gotFdsec)
	}
}
