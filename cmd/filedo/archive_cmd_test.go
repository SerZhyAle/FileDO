//go:build windows

package main

import (
	"archive/zip"
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"fmt"
	"io"
	"os"
	"os/exec"
	"path/filepath"
	"reflect"
	"strings"
	"testing"

	"filedo/backupzip"
	"filedo/fdsec"
	"filedo/fsx"
	"filedo/statedir"
)

type failingRecycleBackend struct {
	*fakeRecycleBackend
	failTarget string
}

func (f *failingRecycleBackend) Recycle(absPath string) (recycleRecord, error) {
	if strings.EqualFold(filepath.Clean(absPath), filepath.Clean(f.failTarget)) {
		return recycleRecord{}, fmt.Errorf("simulated lock on %s", absPath)
	}
	return f.fakeRecycleBackend.Recycle(absPath)
}

// RecycleBatch keeps the embedded fake's batch path from bypassing the
// simulated failure: every path goes through the override above.
func (f *failingRecycleBackend) RecycleBatch(absPaths []string) ([]recycleRecord, []error) {
	recs := make([]recycleRecord, len(absPaths))
	errs := make([]error, len(absPaths))
	for i, p := range absPaths {
		recs[i], errs[i] = f.Recycle(p)
	}
	return recs, errs
}

func writeArchiveFixtureFile(t *testing.T, path, content string) {
	t.Helper()
	if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(path, []byte(content), 0o644); err != nil {
		t.Fatal(err)
	}
}

func readZipEntriesMap(t *testing.T, zipPath string) map[string]string {
	t.Helper()
	zr, err := zip.OpenReader(zipPath)
	if err != nil {
		t.Fatalf("open zip %s: %v", zipPath, err)
	}
	defer zr.Close()
	out := make(map[string]string, len(zr.File))
	for _, f := range zr.File {
		if f.FileInfo().IsDir() {
			continue
		}
		rc, err := f.Open()
		if err != nil {
			t.Fatalf("open zip entry %s: %v", f.Name, err)
		}
		b, rerr := io.ReadAll(rc)
		_ = rc.Close()
		if rerr != nil {
			t.Fatalf("read zip entry %s: %v", f.Name, rerr)
		}
		out[f.Name] = string(b)
	}
	return out
}

func TestArchiveVerbAliases(t *testing.T) {
	for _, w := range []string{"archive", "pack", "ARCHIVE", "Pack"} {
		if got := verbOf(w); got != "archive" {
			t.Errorf("verbOf(%q) = %q, want archive", w, got)
		}
	}
	for _, alias := range list_of_flags_for_archive {
		if !contains(list_of_flags_for_all, alias) {
			t.Errorf("alias %q missing from list_of_flags_for_all", alias)
		}
	}
}

func TestArchiveArgsParse(t *testing.T) {
	o, err := parseArchiveArgs([]string{
		"one.txt", `D:\Logs\*.log`, "to", `E:\out`, "level", "6",
		"sec", "keep-zip", "pe:ARC_PW", "skip-links", "--allow-skipped-links-delete",
		"del", "--yes", "--permanent",
	})
	if err != nil {
		t.Fatalf("unexpected parse error: %v", err)
	}
	if len(o.rawSources) != 2 || o.to != `E:\out` || o.level != 6 || !o.sec || !o.keepZip ||
		!o.skipLinks || !o.allowSkippedLinksDel || !o.del || !o.yes || !o.permanent ||
		o.cred.src != "pe" || o.cred.val != "ARC_PW" {
		t.Fatalf("parsed unexpected options: %+v", o)
	}

	if o2, err := parseArchiveArgs([]string{`k:\data`, `p:\docs`}); err != nil || len(o2.rawSources) != 2 || o2.cred.given() {
		t.Fatalf("drive-shaped paths misread as credentials: %+v %v", o2, err)
	}

	if o3, err := parseArchiveArgs([]string{"--", "-weird.txt"}); err != nil || len(o3.rawSources) != 1 || o3.rawSources[0] != "-weird.txt" {
		t.Fatalf("-- did not protect leading-dash filename: %+v %v", o3, err)
	}

	refused := [][]string{
		nil,
		{"a.txt", "del", "wipe"},
		{"a.txt", "wipe", "--permanent"},
		{"a.txt", "--permanent"},
		{"a.txt", "skip-links", "--allow-skipped-links-delete"},
		{"a.txt", "--allow-skipped-links-delete", "del"},
		{"a.txt", "keep-zip"},
		{"a.txt", "p:secret"},
		{"a.txt", "sec", "p:a", "pe:B"},
		{"a.txt", "gen", "3", "keep-days", "7"},
		{"a.txt", "keep-monthly"},
		{"a.txt", "level", "99"},
		{"a.txt", "--unknown-option"},
	}
	for _, args := range refused {
		if _, err := parseArchiveArgs(args); err == nil {
			t.Errorf("archive %q was accepted unexpectedly", args)
		}
	}
}

func TestArchiveRedaction(t *testing.T) {
	cases := []struct{ in, want []string }{
		{
			in:   []string{"filedo.exe", "archive", "a.txt", `D:\Logs`, "to", `E:\out.fd-sec`, "sec", "p:topsecret", "del", "--yes"},
			want: []string{"filedo.exe", "archive", "a.txt", `D:\Logs`, "to", `E:\out.fd-sec`, "sec", "p:***", "del", "--yes"},
		},
		{
			in:   []string{"pack", "a.txt", "sec", "pe:ARC_PW", "keep-zip", "del"},
			want: []string{"pack", "a.txt", "sec", "pe:ARC_PW", "keep-zip", "del"},
		},
		{
			in:   []string{"archive", `k:\folder\a.txt`, "level", "5", "--max-files", "10", "--turbo"},
			want: []string{"archive", `k:\folder\a.txt`, "level", "5", "--max-files", "10", "--turbo"},
		},
	}
	for _, tc := range cases {
		got := redactCredentialArgs(tc.in)
		if !reflect.DeepEqual(got, tc.want) {
			t.Errorf("redactCredentialArgs(%q) = %q, want %q", tc.in, got, tc.want)
		}
	}
}

func TestArchiveSingleFileAndFolderWithRecycleBinAndUndo(t *testing.T) {
	t.Setenv(statedir.EnvOverride, t.TempDir())
	_ = newFakeRecycleBackend(t)

	root := t.TempDir()
	single := filepath.Join(root, "one.txt")
	folder := filepath.Join(root, "docs")
	nested := filepath.Join(folder, "sub", "two.txt")
	outDir := filepath.Join(root, "out")
	if err := os.MkdirAll(outDir, 0o755); err != nil {
		t.Fatal(err)
	}
	writeArchiveFixtureFile(t, single, "hello-one")
	writeArchiveFixtureFile(t, nested, "hello-two")

	archiveDst := filepath.Join(outDir, "bundle.zip")
	ans, raw, code := runJSONDispatch(t, "archive", single, folder, "to", archiveDst, "del", "--yes", "--json")
	if code != 0 || ans.Status != "done" {
		t.Fatalf("archive failed: code=%d raw=%s", code, raw)
	}
	if gotPath, _ := ans.Data["archivePath"].(string); !strings.EqualFold(gotPath, archiveDst) {
		t.Fatalf("archivePath=%q, want %q", gotPath, archiveDst)
	}
	if v, _ := ans.Data["verified"].(bool); !v {
		t.Fatalf("expected verified=true in data: %v", ans.Data)
	}
	if ans.Undo == nil || !ans.Undo.Available || ans.Undo.Storage != "recycle-bin" || ans.Undo.RunID <= 0 {
		t.Fatalf("unexpected undo descriptor: %+v", ans.Undo)
	}
	if _, err := os.Stat(single); !errors.Is(err, os.ErrNotExist) {
		t.Fatalf("single source still exists after delete: %v", err)
	}
	if _, err := os.Stat(folder); !errors.Is(err, os.ErrNotExist) {
		t.Fatalf("folder source still exists after delete: %v", err)
	}

	entries := readZipEntriesMap(t, archiveDst)
	if entries["one.txt"] != "hello-one" || entries["docs/sub/two.txt"] != "hello-two" {
		t.Fatalf("unexpected archive entries: %v", entries)
	}

	undoAns, undoRaw, undoCode := runJSONDispatch(t, "undo", fmt.Sprintf("%d", ans.Undo.RunID), "--json")
	if undoCode != 0 || undoAns.Status != "done" {
		t.Fatalf("undo failed: code=%d raw=%s", undoCode, undoRaw)
	}
	b1, err := os.ReadFile(single)
	if err != nil || string(b1) != "hello-one" {
		t.Fatalf("single source not restored cleanly: %q, %v", b1, err)
	}
	b2, err := os.ReadFile(nested)
	if err != nil || string(b2) != "hello-two" {
		t.Fatalf("folder source not restored cleanly: %q, %v", b2, err)
	}
	if _, err := os.Stat(archiveDst); err != nil {
		t.Fatalf("verified archive should stay intact after undo: %v", err)
	}
}

func TestArchiveWildcardMaskOverlapAndBasenameCollision(t *testing.T) {
	t.Setenv(statedir.EnvOverride, t.TempDir())
	root := t.TempDir()
	writeArchiveFixtureFile(t, filepath.Join(root, "dir1", "note.txt"), "from-dir1")
	writeArchiveFixtureFile(t, filepath.Join(root, "dir2", "note.txt"), "from-dir2")
	writeArchiveFixtureFile(t, filepath.Join(root, "dir3", "note.txt"), "from-dir3")
	writeArchiveFixtureFile(t, filepath.Join(root, "dir1", "extra.log"), "log1")
	archiveDst := filepath.Join(root, "out.zip")

	ans, raw, code := runJSONDispatch(
		t, "pack",
		filepath.Join(root, "dir1"),
		filepath.Join(root, "dir1", "note.txt"), // nested inside dir1 -> collapsed
		filepath.Join(root, "dir2", "note.txt"), // two files of one name ..
		filepath.Join(root, "dir3", "note.txt"), // .. kept apart by their folders
		filepath.Join(root, "dir1", "*.log"),    // wildcard inside dir1 -> collapsed
		"to", archiveDst, "--json",
	)
	if code != 0 || ans.Status != "done" {
		t.Fatalf("pack failed: code=%d raw=%s", code, raw)
	}
	entries := readZipEntriesMap(t, archiveDst)
	if len(entries) != 4 {
		t.Fatalf("expected 4 deduplicated entries, got %d: %v", len(entries), entries)
	}
	if entries["dir1/note.txt"] != "from-dir1" || entries["dir1/extra.log"] != "log1" ||
		entries["dir2/note.txt"] != "from-dir2" || entries["dir3/note.txt"] != "from-dir3" {
		t.Fatalf("unexpected entries after collision disambiguation: %v", entries)
	}
	if _, err := backupzip.VerifyArchive(archiveDst, backupzip.VerifyArchiveOptions{}); err != nil {
		t.Fatalf("VerifyArchive failed: %v", err)
	}
}

// A selected folder and a same-named file from elsewhere can claim one entry
// name. Such a zip could never be restored, so nothing is written.
func TestArchiveRefusesTwoSourcesClaimingOneEntry(t *testing.T) {
	t.Setenv(statedir.EnvOverride, t.TempDir())
	root := t.TempDir()
	writeArchiveFixtureFile(t, filepath.Join(root, "x", "sub", "note.txt"), "in-the-folder")
	writeArchiveFixtureFile(t, filepath.Join(root, "sub", "note.txt"), "loose")
	writeArchiveFixtureFile(t, filepath.Join(root, "other", "note.txt"), "other")
	archiveDst := filepath.Join(root, "out.zip")

	ans, raw, code := runJSONDispatch(
		t, "pack",
		filepath.Join(root, "x", "sub"),
		filepath.Join(root, "sub", "note.txt"),
		filepath.Join(root, "other", "note.txt"),
		"to", archiveDst, "--json",
	)
	if code != 10 || ans.Status != "refused" || ans.Reason != "backup-source-refused" || !strings.Contains(raw, "sub/note.txt") {
		t.Fatalf("expected a refusal naming the entry: code=%d raw=%s", code, raw)
	}
	for _, p := range []string{archiveDst, archiveDst + fsx.PartialSuffix} {
		if _, err := os.Lstat(p); !errors.Is(err, os.ErrNotExist) {
			t.Fatalf("a refused pack must leave no %s: %v", p, err)
		}
	}
}

func TestArchiveSealedContainerWithDelete(t *testing.T) {
	t.Setenv(statedir.EnvOverride, t.TempDir())
	_ = newFakeRecycleBackend(t)
	t.Setenv("TEST_ARCHIVE_PW", "s3cr3t-pass")

	root := t.TempDir()
	src := filepath.Join(root, "secret-note.txt")
	writeArchiveFixtureFile(t, src, "classified")
	dst := filepath.Join(root, "sealed.fd-sec")

	ans, raw, code := runJSONDispatch(t, "archive", src, "to", dst, "sec", "pe:TEST_ARCHIVE_PW", "del", "--yes", "--json")
	if code != 0 || ans.Status != "done" {
		t.Fatalf("sealed archive failed: code=%d raw=%s", code, raw)
	}
	if sealedFlag, _ := ans.Data["sealed"].(bool); !sealedFlag {
		t.Fatalf("expected sealed=true: %v", ans.Data)
	}
	if _, err := os.Stat(src); !errors.Is(err, os.ErrNotExist) {
		t.Fatalf("source still exists after sealed archive delete: %v", err)
	}

	f, err := os.Open(dst)
	if err != nil {
		t.Fatalf("open sealed container: %v", err)
	}
	defer f.Close()
	c, err := fdsec.Open(f, fdsec.Credential("s3cr3t-pass"))
	if err != nil {
		t.Fatalf("fdsec.Open failed: %v", err)
	}
	tmpZip := filepath.Join(t.TempDir(), "unsealed.zip")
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
	if entries["secret-note.txt"] != "classified" {
		t.Fatalf("unexpected unsealed zip entries: %v", entries)
	}
}

func TestArchiveFailedVerificationRefusesDeleteAndDiscardsPartial(t *testing.T) {
	t.Setenv(statedir.EnvOverride, t.TempDir())
	_ = newFakeRecycleBackend(t)

	root := t.TempDir()
	src := filepath.Join(root, "keep-me.txt")
	writeArchiveFixtureFile(t, src, "precious-bytes")
	dst := filepath.Join(root, "broken.zip")

	prev := archiveBeforeVerify
	archiveBeforeVerify = func(partialPath string) {
		_ = os.WriteFile(partialPath, []byte("not-a-valid-zip"), 0o644)
	}
	defer func() { archiveBeforeVerify = prev }()

	ans, raw, code := runJSONDispatch(t, "archive", src, "to", dst, "del", "--yes", "--json")
	if code != 1 || ans.Status != "defect" {
		t.Fatalf("expected defect exit 1 when verification fails, got code=%d raw=%s", code, raw)
	}
	if _, err := os.Stat(dst); !errors.Is(err, os.ErrNotExist) {
		t.Fatalf("corrupted final archive must not exist: %v", err)
	}
	if _, err := os.Stat(dst + ".filedo-partial"); !errors.Is(err, os.ErrNotExist) {
		t.Fatalf("corrupted partial archive must be discarded: %v", err)
	}
	b, err := os.ReadFile(src)
	if err != nil || string(b) != "precious-bytes" {
		t.Fatalf("source must remain untouched after verification failure: %q, %v", b, err)
	}
}

func TestArchiveDirtySourceRefusesDeleteKeepsVerifiedArchive(t *testing.T) {
	t.Setenv(statedir.EnvOverride, t.TempDir())
	_ = newFakeRecycleBackend(t)

	t.Run("modified-file", func(t *testing.T) {
		root := t.TempDir()
		src := filepath.Join(root, "live.txt")
		writeArchiveFixtureFile(t, src, "v1")
		dst := filepath.Join(root, "snap.zip")

		prev := archiveBeforeDelete
		archiveBeforeDelete = func(_ []archiveSourceTarget) {
			_ = os.WriteFile(src, []byte("v2-modified-concurrently"), 0o644)
		}
		defer func() { archiveBeforeDelete = prev }()

		ans, raw, code := runJSONDispatch(t, "archive", src, "to", dst, "del", "--yes", "--json")
		if code == 0 || ans.Reason != reasonSourceChanged {
			t.Fatalf("expected source-changed refusal, got code=%d reason=%q raw=%s", code, ans.Reason, raw)
		}
		if _, err := os.Stat(dst); err != nil {
			t.Fatalf("verified archive should be preserved: %v", err)
		}
		b, err := os.ReadFile(src)
		if err != nil || string(b) != "v2-modified-concurrently" {
			t.Fatalf("dirty source should remain untouched: %q, %v", b, err)
		}
	})

	t.Run("new-file-in-folder", func(t *testing.T) {
		root := t.TempDir()
		folder := filepath.Join(root, "work")
		writeArchiveFixtureFile(t, filepath.Join(folder, "a.txt"), "initial")
		dst := filepath.Join(root, "work.zip")

		prev := archiveBeforeDelete
		archiveBeforeDelete = func(_ []archiveSourceTarget) {
			_ = os.WriteFile(filepath.Join(folder, "new-concurrent.txt"), []byte("new"), 0o644)
		}
		defer func() { archiveBeforeDelete = prev }()

		ans, raw, code := runJSONDispatch(t, "archive", folder, "to", dst, "del", "--yes", "--json")
		if code == 0 || ans.Reason != reasonSourceChanged {
			t.Fatalf("expected source-changed refusal for folder, got code=%d reason=%q raw=%s", code, ans.Reason, raw)
		}
		if _, err := os.Stat(filepath.Join(folder, "new-concurrent.txt")); err != nil {
			t.Fatalf("folder with concurrent new file must stay untouched: %v", err)
		}
	})
}

func TestArchiveSkippedLinksRefusesDeleteUnlessAllowed(t *testing.T) {
	t.Setenv(statedir.EnvOverride, t.TempDir())
	_ = newFakeRecycleBackend(t)

	root := t.TempDir()
	folder := filepath.Join(root, "tree")
	target := filepath.Join(root, "outside-target")
	writeArchiveFixtureFile(t, filepath.Join(folder, "inside.txt"), "inside")
	writeArchiveFixtureFile(t, filepath.Join(target, "outside.txt"), "outside")

	linkPath := filepath.Join(folder, "junc")
	cmd := exec.Command("cmd", "/c", "mklink", "/J", linkPath, target)
	if out, err := cmd.CombinedOutput(); err != nil {
		t.Skipf("cannot create junction in temp dir (%v: %s)", err, string(out))
	}

	dst1 := filepath.Join(root, "refused.zip")
	ans1, raw1, code1 := runJSONDispatch(t, "archive", folder, "to", dst1, "skip-links", "del", "--yes", "--json")
	if code1 != 10 || ans1.Reason != reasonSkippedLinks {
		t.Fatalf("expected exit 10 skipped-links refusal, got code=%d reason=%q raw=%s", code1, ans1.Reason, raw1)
	}
	if _, err := os.Stat(dst1); !errors.Is(err, os.ErrNotExist) {
		t.Fatalf("archive must not be created when refused at walk: %v", err)
	}

	dst2 := filepath.Join(root, "allowed.zip")
	ans2, raw2, code2 := runJSONDispatch(t, "archive", folder, "to", dst2, "skip-links", "--allow-skipped-links-delete", "del", "--yes", "--json")
	if code2 != 0 || ans2.Status != "done" {
		t.Fatalf("archive with --allow-skipped-links-delete failed: code=%d raw=%s", code2, raw2)
	}
	if _, err := os.Stat(filepath.Join(target, "outside.txt")); err != nil {
		t.Fatalf("junction target outside archived folder must stay intact: %v", err)
	}
}

func TestArchiveProtectedTargetRefusedEvenWithForce(t *testing.T) {
	t.Setenv(statedir.EnvOverride, t.TempDir())
	dst := filepath.Join(t.TempDir(), "should-not-exist.zip")
	ans, raw, code := runJSONDispatch(t, "archive", `C:\`, "to", dst, "del", "--yes", "--force", "--json")
	if code != 12 || ans.Reason != reasonProtectedTarget {
		t.Fatalf("expected protected-target refusal exit 12, got code=%d reason=%q raw=%s", code, ans.Reason, raw)
	}
	if _, err := os.Stat(dst); !errors.Is(err, os.ErrNotExist) {
		t.Fatalf("protected target must fail before creating archive: %v", err)
	}
}

func TestArchiveMidDeleteFailureKeepsVerifiedArchiveAndReportsRemaining(t *testing.T) {
	t.Setenv(statedir.EnvOverride, t.TempDir())
	fb := newFakeRecycleBackend(t)

	root := t.TempDir()
	f1 := filepath.Join(root, "a-first.txt")
	f2 := filepath.Join(root, "b-locked.txt")
	writeArchiveFixtureFile(t, f1, "first-body")
	writeArchiveFixtureFile(t, f2, "second-body")

	prevRecycle := undoRecycle
	undoRecycle = &failingRecycleBackend{fakeRecycleBackend: fb, failTarget: f2}
	t.Cleanup(func() { undoRecycle = prevRecycle })

	dst := filepath.Join(root, "midfail.zip")
	ans, raw, code := runJSONDispatch(t, "archive", f1, f2, "to", dst, "del", "--yes", "--json")
	if code == 0 {
		t.Fatalf("expected non-zero exit when 2nd source fails delete: raw=%s", raw)
	}
	if _, err := os.Stat(dst); err != nil {
		t.Fatalf("verified archive must be preserved on mid-delete failure: %v", err)
	}
	if _, err := os.Stat(f1); !errors.Is(err, os.ErrNotExist) {
		t.Fatalf("first source should have been recycled: %v", err)
	}
	if _, err := os.Stat(f2); err != nil {
		t.Fatalf("second source should remain on disk: %v", err)
	}
	if ans.Undo == nil || !ans.Undo.Available || ans.Undo.RunID <= 0 {
		t.Fatalf("expected valid undo runId for recycled first source: %+v", ans.Undo)
	}
	if gotDeleted, _ := ans.Numbers["deletedFiles"].(float64); gotDeleted != 1 {
		t.Fatalf("deletedFiles=%v, want 1", ans.Numbers["deletedFiles"])
	}
	if gotKept, _ := ans.Numbers["keptFiles"].(float64); gotKept != 1 {
		t.Fatalf("keptFiles=%v, want 1", ans.Numbers["keptFiles"])
	}
}

func TestArchiveWipeConfirmationAndExecution(t *testing.T) {
	t.Setenv(statedir.EnvOverride, t.TempDir())
	root := t.TempDir()
	src := filepath.Join(root, "wipe-me.txt")
	writeArchiveFixtureFile(t, src, "sensitive-payload")

	dst1 := filepath.Join(root, "prompted.zip")
	ans1, raw1, code1 := runJSONDispatch(t, "archive", src, "to", dst1, "wipe", "--json")
	if code1 != 10 || ans1.Reason != reasonNeedsConfirmation {
		t.Fatalf("expected needs-confirmation exit 10 without --yes, got code=%d reason=%q raw=%s", code1, ans1.Reason, raw1)
	}
	if _, err := os.Stat(src); err != nil {
		t.Fatalf("source must remain when confirmation was refused: %v", err)
	}

	dst2 := filepath.Join(root, "wiped.zip")
	ans2, raw2, code2 := runJSONDispatch(t, "archive", src, "to", dst2, "wipe", "--yes", "--json")
	if code2 != 0 || ans2.Status != "done" {
		t.Fatalf("archive wipe --yes failed: code=%d raw=%s", code2, raw2)
	}
	if _, err := os.Stat(src); !errors.Is(err, os.ErrNotExist) {
		t.Fatalf("source still exists after wipe: %v", err)
	}
	entries := readZipEntriesMap(t, dst2)
	if entries["wipe-me.txt"] != "sensitive-payload" {
		t.Fatalf("unexpected wiped archive entries: %v", entries)
	}
}

func TestArchiveDryRun(t *testing.T) {
	t.Setenv(statedir.EnvOverride, t.TempDir())
	_ = newFakeRecycleBackend(t)

	root := t.TempDir()
	src := filepath.Join(root, "sample.txt")
	writeArchiveFixtureFile(t, src, "dry-run-bytes")
	dst := filepath.Join(root, "dry.zip")

	ans, raw, code := runJSONDispatch(t, "archive", src, "to", dst, "del", "--dry-run", "--json")
	if code != 0 || ans.Status != "done" {
		t.Fatalf("dry-run failed: code=%d raw=%s", code, raw)
	}
	if dr, _ := ans.Data["dryRun"].(bool); !dr {
		t.Fatalf("expected dryRun=true in data: %v", ans.Data)
	}
	if _, err := os.Stat(dst); !errors.Is(err, os.ErrNotExist) {
		t.Fatalf("dry-run must not write archive: %v", err)
	}
	if _, err := os.Stat(src); err != nil {
		t.Fatalf("dry-run must not remove source: %v", err)
	}
}

// TestArchiveExtractMissingEntryIsTargetMissing (FILEDO-0391): an entry the archive does not hold is a missing
// target (exit 11, target-missing), not a wrong command line (exit 10, bad-argument), so a script need not list
// the archive first. Entry names stay case-sensitive; the existing entry is the control that keeps this honest.
func TestArchiveExtractMissingEntryIsTargetMissing(t *testing.T) {
	t.Setenv(statedir.EnvOverride, t.TempDir())
	root := t.TempDir()
	apks, _ := seedApks(t, root)
	out := filepath.Join(root, "out", "x.bin")

	for _, c := range []struct {
		name   string
		args   []string
		code   int
		reason string
	}{
		{"missing entry", []string{"archive", "extract", apks, "--entry", "nope.xml", "--out", out, "--json"}, 11, "entry-missing"},
		{"entry name is case-sensitive", []string{"archive", "extract", apks, "--entry", "Base.apk", "--out", out, "--json"}, 11, "entry-missing"},
		{"no --entry", []string{"archive", "extract", apks, "--out", out, "--json"}, 10, "bad-argument"},
		{"no --out", []string{"archive", "extract", apks, "--entry", "base.apk", "--json"}, 10, "bad-argument"},
		{"unknown option", []string{"archive", "extract", apks, "--entry", "base.apk", "--out", out, "--bogus", "--json"}, 10, "bad-argument"},
	} {
		ans, raw, code := runJSONDispatch(t, c.args...)
		if code != c.code || ans.Reason != c.reason {
			t.Errorf("%s: code=%d reason=%q, want %d %s; raw=%s", c.name, code, ans.Reason, c.code, c.reason, raw)
		}
		if _, err := os.Stat(out); !errors.Is(err, os.ErrNotExist) {
			t.Fatalf("%s: a refused extract wrote the output: %v", c.name, err)
		}
	}

	if _, raw, code := runJSONDispatch(t, "archive", "extract", apks, "--entry", "base.apk", "--out", out, "--json"); code != 0 {
		t.Fatalf("control: the existing entry did not extract: code=%d raw=%s", code, raw)
	}
	if b, _ := os.ReadFile(out); string(b) != "base-apk-bytes" {
		t.Errorf("control: extracted bytes = %q, want %q", b, "base-apk-bytes")
	}
}

func TestArchiveHashAndVerifiedData(t *testing.T) {
	t.Setenv(statedir.EnvOverride, t.TempDir())
	root := t.TempDir()
	src := filepath.Join(root, "file.txt")
	writeArchiveFixtureFile(t, src, "hello archive hash")

	// Without --hash or --verified, sha256/algorithm/sizeBytes are omitted.
	plainDst := filepath.Join(root, "plain.zip")
	ans, raw, code := runJSONDispatch(t, "archive", src, "to", plainDst, "level", "0", "--json")
	if code != 0 || ans.Status != "done" {
		t.Fatalf("plain archive failed: code=%d raw=%s", code, raw)
	}
	for _, k := range []string{"sha256", "algorithm", "sizeBytes"} {
		if _, ok := ans.Data[k]; ok {
			t.Fatalf("plain archive unexpectedly emitted data.%s: %v", k, ans.Data)
		}
	}

	// With --hash, data.sha256, data.algorithm and data.sizeBytes match filedo hash.
	hashDst := filepath.Join(root, "hashed.zip")
	ans, raw, code = runJSONDispatch(t, "archive", src, "to", hashDst, "level", "0", "--hash", "--json")
	if code != 0 || ans.Status != "done" {
		t.Fatalf("hashed archive failed: code=%d raw=%s", code, raw)
	}
	hashAns, hashRaw, hashCode := runJSONDispatch(t, "hash", hashDst, "--json")
	if hashCode != 0 {
		t.Fatalf("filedo hash failed: code=%d raw=%s", hashCode, hashRaw)
	}
	wantHex, _ := hashAns.Data["hash"].(string)
	wantSizeFloat, _ := hashAns.Data["sizeBytes"].(float64)
	if got, _ := ans.Data["sha256"].(string); got != wantHex || wantHex == "" {
		t.Fatalf("data.sha256=%q, want %q", got, wantHex)
	}
	if got, _ := ans.Data["algorithm"].(string); got != "sha256" {
		t.Fatalf("data.algorithm=%q, want sha256", got)
	}
	if got, _ := ans.Data["sizeBytes"].(float64); got != wantSizeFloat || wantSizeFloat <= 0 {
		t.Fatalf("data.sizeBytes=%v, want %v", got, wantSizeFloat)
	}

	// With --verified (stripped before dispatch by extractRunModeFlags), data.sha256,
	// data.algorithm and data.sizeBytes match the archive bytes.
	filtered, modes, ferr := extractRunModeFlags([]string{"archive", src, "to", filepath.Join(root, "verified.zip"), "level", "0", "--verified", "--json"})
	if ferr != nil || !modes.Verified {
		t.Fatalf("extractRunModeFlags(--verified) failed: modes=%+v err=%v", modes, ferr)
	}
	verDst := filepath.Join(root, "verified.zip")
	savedPending := pendingRunModes
	pendingRunModes = modes
	ans, raw, code = runJSONDispatch(t, filtered...)
	pendingRunModes = savedPending
	if code != 0 || ans.Status != "done" {
		t.Fatalf("verified archive failed: code=%d raw=%s", code, raw)
	}
	verBytes, err := os.ReadFile(verDst)
	if err != nil {
		t.Fatal(err)
	}
	verSum := sha256.Sum256(verBytes)
	if got, _ := ans.Data["sha256"].(string); got != hex.EncodeToString(verSum[:]) {
		t.Fatalf("verified data.sha256=%q, want %q", got, hex.EncodeToString(verSum[:]))
	}
	if got, _ := ans.Data["algorithm"].(string); got != "sha256" {
		t.Fatalf("verified data.algorithm=%q, want sha256", got)
	}
	if got, _ := ans.Data["sizeBytes"].(float64); got != float64(len(verBytes)) {
		t.Fatalf("verified data.sizeBytes=%v, want %d", got, len(verBytes))
	}

	// With sec + keep-zip (two produced files), sha256/algorithm/sizeBytes are omitted.
	keepDst := filepath.Join(root, "keep.fd-sec")
	ans, raw, code = runJSONDispatch(t, "archive", src, "to", keepDst, "level", "0", "sec", "keep-zip", "p:test", "--hash", "--json")
	if code != 0 || ans.Status != "done" {
		t.Fatalf("sec+keep-zip archive failed: code=%d raw=%s", code, raw)
	}
	for _, k := range []string{"sha256", "algorithm", "sizeBytes"} {
		if _, ok := ans.Data[k]; ok {
			t.Fatalf("multi-file sec+keep-zip archive unexpectedly emitted data.%s: %v", k, ans.Data)
		}
	}
}
