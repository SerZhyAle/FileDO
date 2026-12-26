package backupset

import (
	"archive/zip"
	"errors"
	"io"
	"os"
	"os/exec"
	"path/filepath"
	"testing"
	"time"

	"filedo/backupzip"
	"filedo/fsx"
)

func packSetForTest(t *testing.T, items []Item, now time.Time) (zipPath string, manifest Manifest) {
	t.Helper()
	set, err := NewSet("restore-test", now)
	if err != nil {
		t.Fatal(err)
	}
	set.Items = items
	plan, err := Plan(set, PlanOptions{})
	if err != nil {
		t.Fatal(err)
	}
	zipPath = filepath.Join(t.TempDir(), "set.zip")
	res, err := Pack(zipPath, plan, PackOptions{Level: 6, Now: now})
	if err != nil {
		t.Fatal(err)
	}
	return zipPath, res.Manifest
}

func readFileText(t *testing.T, p string) string {
	t.Helper()
	b, err := os.ReadFile(p)
	if err != nil {
		t.Fatalf("ReadFile(%s): %v", p, err)
	}
	return string(b)
}

func writeFileWithTime(t *testing.T, p, content string, mtime time.Time) {
	t.Helper()
	writeFile(t, p, content)
	if err := os.Chtimes(p, mtime, mtime); err != nil {
		t.Fatal(err)
	}
}

func TestInspectAndDefaultRefusalAndIdenticalSkip(t *testing.T) {
	srcRoot := t.TempDir()
	dstRoot := t.TempDir()
	srcDir := filepath.Join(srcRoot, "proj")
	srcSingle := filepath.Join(srcRoot, "note.txt")
	baseTime := time.Date(2026, 12, 20, 10, 0, 0, 0, time.UTC)

	writeFileWithTime(t, filepath.Join(srcDir, "same.txt"), "unchanged", baseTime)
	writeFileWithTime(t, filepath.Join(srcDir, "diff.txt"), "from-archive", baseTime)
	writeFileWithTime(t, filepath.Join(srcDir, "new.txt"), "brand-new", baseTime)
	writeFileWithTime(t, filepath.Join(srcDir, "typed.txt"), "archive-file", baseTime)
	writeFileWithTime(t, srcSingle, "single-content", baseTime)

	zipPath, _ := packSetForTest(t, []Item{
		{Kind: ItemKindDir, Path: srcDir},
		{Kind: ItemKindFile, Path: srcSingle},
	}, baseTime)

	dstDir := filepath.Join(dstRoot, "proj")
	dstSingle := filepath.Join(dstRoot, "note.txt")
	writeFile(t, filepath.Join(dstDir, "same.txt"), "unchanged")
	writeFile(t, filepath.Join(dstDir, "diff.txt"), "on-disk")
	if err := os.MkdirAll(filepath.Join(dstDir, "typed.txt"), 0o755); err != nil {
		t.Fatal(err)
	}

	opts := RestoreOptions{
		Remap: RemapOptions{
			PrefixMaps: []PrefixMap{{From: srcRoot, To: dstRoot}},
		},
	}

	insp, err := InspectRestore(zipPath, opts)
	if err != nil {
		t.Fatalf("InspectRestore error: %v", err)
	}
	if insp.CreateCount != 2 || insp.IdenticalCount != 1 || insp.ConflictCount != 2 {
		t.Fatalf("unexpected counts: create=%d identical=%d conflict=%d entries=%+v",
			insp.CreateCount, insp.IdenticalCount, insp.ConflictCount, insp.Entries)
	}

	// Default policy refuses before writing anything when conflicts exist.
	res, err := Restore(zipPath, opts)
	if !errors.Is(err, ErrConflictsFound) {
		t.Fatalf("expected ErrConflictsFound, got %v", err)
	}
	if len(res.Conflicts) != 2 || res.Files != 0 {
		t.Fatalf("unexpected default refusal result: conflicts=%d files=%d", len(res.Conflicts), res.Files)
	}
	if got := readFileText(t, filepath.Join(dstDir, "diff.txt")); got != "on-disk" {
		t.Fatalf("differing file was overwritten: %q", got)
	}
	if _, statErr := os.Lstat(filepath.Join(dstDir, "new.txt")); !errors.Is(statErr, os.ErrNotExist) {
		t.Fatalf("default refusal should not write new.txt, got err=%v", statErr)
	}
	if _, statErr := os.Lstat(dstSingle); !errors.Is(statErr, os.ErrNotExist) {
		t.Fatalf("default refusal should not write note.txt, got err=%v", statErr)
	}

	// Policy fail also refuses without writing.
	optsFail := opts
	optsFail.Policy = ConflictPolicyFail
	if resFail, err := Restore(zipPath, optsFail); !errors.Is(err, ErrConflictsFound) || len(resFail.Conflicts) != 2 {
		t.Fatalf("fail policy got (%+v, %v), want 2 conflicts + ErrConflictsFound", resFail, err)
	}

	// OnlyItems selects just the single file (which has no conflicts) and restores mtime.
	optsOnly := opts
	optsOnly.OnlyItems = []string{"02_note.txt"}
	resOnly, err := Restore(zipPath, optsOnly)
	if err != nil {
		t.Fatalf("OnlyItems restore error: %v", err)
	}
	if resOnly.Files != 1 || readFileText(t, dstSingle) != "single-content" {
		t.Fatalf("OnlyItems unexpected result: %+v", resOnly)
	}
	fi, err := os.Stat(dstSingle)
	if err != nil {
		t.Fatal(err)
	}
	if diff := fi.ModTime().Sub(baseTime); diff < -2*time.Second || diff > 2*time.Second {
		t.Fatalf("mtime not preserved: got %v, want %v", fi.ModTime(), baseTime)
	}

	// Unknown OnlyItems id returns an error.
	optsBadOnly := opts
	optsBadOnly.OnlyItems = []string{"99_missing"}
	if _, err := Restore(zipPath, optsBadOnly); err == nil {
		t.Fatalf("expected error for unknown OnlyItems id")
	}
}

func TestRestore_ExplicitConflictPolicies(t *testing.T) {
	now := time.Date(2026, 12, 20, 12, 0, 0, 0, time.UTC)
	older := now.Add(-10 * time.Second)
	newer := now.Add(10 * time.Second)

	build := func(t *testing.T) (zipPath, srcDir, dstDir string) {
		t.Helper()
		srcDir = filepath.Join(t.TempDir(), "src")
		dstDir = filepath.Join(t.TempDir(), "dst")
		writeFileWithTime(t, filepath.Join(srcDir, "same.txt"), "same", now)
		writeFileWithTime(t, filepath.Join(srcDir, "older_on_disk.txt"), "archive-new", now)
		writeFileWithTime(t, filepath.Join(srcDir, "newer_on_disk.txt"), "archive-old", now)
		writeFileWithTime(t, filepath.Join(srcDir, "tie.txt"), "archive-tie", now)
		writeFileWithTime(t, filepath.Join(srcDir, "missing.txt"), "created", now)

		zipPath, _ = packSetForTest(t, []Item{{Kind: ItemKindDir, Path: srcDir}}, now)

		writeFileWithTime(t, filepath.Join(dstDir, "same.txt"), "same", newer)
		writeFileWithTime(t, filepath.Join(dstDir, "older_on_disk.txt"), "disk-old", older)
		writeFileWithTime(t, filepath.Join(dstDir, "newer_on_disk.txt"), "disk-new", newer)
		writeFileWithTime(t, filepath.Join(dstDir, "tie.txt"), "disk-tie", now.Add(500*time.Millisecond))
		return zipPath, srcDir, dstDir
	}

	t.Run("keep", func(t *testing.T) {
		zipPath, srcDir, dstDir := build(t)
		var displaced int
		res, err := Restore(zipPath, RestoreOptions{
			Remap:    RemapOptions{PrefixMaps: []PrefixMap{{From: srcDir, To: dstDir}}},
			Policy:   ConflictPolicyKeep,
			Displace: func(string, bool) error { displaced++; return nil },
		})
		if err != nil {
			t.Fatal(err)
		}
		if res.Files != 1 || len(res.Identical) != 1 || len(res.Kept) != 3 || displaced != 0 {
			t.Fatalf("unexpected keep result: files=%d identical=%d kept=%d displaced=%d",
				res.Files, len(res.Identical), len(res.Kept), displaced)
		}
		if readFileText(t, filepath.Join(dstDir, "older_on_disk.txt")) != "disk-old" ||
			readFileText(t, filepath.Join(dstDir, "missing.txt")) != "created" {
			t.Fatalf("keep did not preserve/create expected files")
		}
	})

	t.Run("replace_with_displace", func(t *testing.T) {
		zipPath, srcDir, dstDir := build(t)
		var displaced []string
		res, err := Restore(zipPath, RestoreOptions{
			Remap:  RemapOptions{PrefixMaps: []PrefixMap{{From: srcDir, To: dstDir}}},
			Policy: ConflictPolicyReplace,
			Displace: func(p string, isDir bool) error {
				displaced = append(displaced, filepath.Base(p))
				if isDir {
					t.Errorf("unexpected isDir=true for %s", p)
				}
				return os.Remove(p)
			},
		})
		if err != nil {
			t.Fatal(err)
		}
		if len(res.Identical) != 1 || len(res.Replaced) != 3 || len(res.Created) != 1 || len(displaced) != 3 {
			t.Fatalf("unexpected replace result: identical=%d replaced=%d created=%d displaced=%v",
				len(res.Identical), len(res.Replaced), len(res.Created), displaced)
		}
		if readFileText(t, filepath.Join(dstDir, "older_on_disk.txt")) != "archive-new" ||
			readFileText(t, filepath.Join(dstDir, "newer_on_disk.txt")) != "archive-old" ||
			readFileText(t, filepath.Join(dstDir, "tie.txt")) != "archive-tie" {
			t.Fatalf("replace did not write archive contents")
		}
	})

	t.Run("newer", func(t *testing.T) {
		zipPath, srcDir, dstDir := build(t)
		res, err := Restore(zipPath, RestoreOptions{
			Remap:  RemapOptions{PrefixMaps: []PrefixMap{{From: srcDir, To: dstDir}}},
			Policy: ConflictPolicyNewer,
		})
		if err != nil {
			t.Fatal(err)
		}
		if len(res.Identical) != 1 || len(res.Replaced) != 1 || len(res.Kept) != 2 || len(res.Created) != 1 {
			t.Fatalf("unexpected newer result: identical=%d replaced=%d kept=%d created=%d",
				len(res.Identical), len(res.Replaced), len(res.Kept), len(res.Created))
		}
		if readFileText(t, filepath.Join(dstDir, "older_on_disk.txt")) != "archive-new" {
			t.Fatalf("expected older_on_disk.txt to be replaced")
		}
		if readFileText(t, filepath.Join(dstDir, "newer_on_disk.txt")) != "disk-new" {
			t.Fatalf("expected newer_on_disk.txt to be kept")
		}
		if readFileText(t, filepath.Join(dstDir, "tie.txt")) != "disk-tie" {
			t.Fatalf("expected tie.txt to be kept")
		}
	})

	t.Run("rename", func(t *testing.T) {
		zipPath, srcDir, dstDir := build(t)
		res, err := Restore(zipPath, RestoreOptions{
			Remap:  RemapOptions{PrefixMaps: []PrefixMap{{From: srcDir, To: dstDir}}},
			Policy: ConflictPolicyRename,
		})
		if err != nil {
			t.Fatal(err)
		}
		if len(res.Identical) != 1 || len(res.Renamed) != 3 || len(res.Created) != 1 {
			t.Fatalf("unexpected rename result: identical=%d renamed=%d created=%d",
				len(res.Identical), len(res.Renamed), len(res.Created))
		}
		if readFileText(t, filepath.Join(dstDir, "older_on_disk.txt")) != "disk-old" {
			t.Fatalf("rename overwrote existing file")
		}
		if readFileText(t, filepath.Join(dstDir, "older_on_disk (2).txt")) != "archive-new" {
			t.Fatalf("rename did not write numbered sibling")
		}
		if _, err := os.Lstat(filepath.Join(dstDir, "same (2).txt")); !errors.Is(err, os.ErrNotExist) {
			t.Fatalf("rename must skip byte-identical files, got err=%v", err)
		}
	})
}

func TestRestore_StopAndDirTypeMismatchAndDisplaceFailure(t *testing.T) {
	now := time.Date(2026, 12, 20, 12, 0, 0, 0, time.UTC)
	srcDir := filepath.Join(t.TempDir(), "src")
	dstDir := filepath.Join(t.TempDir(), "dst")
	writeFileWithTime(t, filepath.Join(srcDir, "a.txt"), "alpha", now)
	writeFileWithTime(t, filepath.Join(srcDir, "sub", "b.txt"), "bravo", now)
	zipPath, _ := packSetForTest(t, []Item{{Kind: ItemKindDir, Path: srcDir}}, now)

	// Stop before inspecting/restoring returns ErrStopped.
	if _, err := Restore(zipPath, RestoreOptions{
		Remap: RemapOptions{PrefixMaps: []PrefixMap{{From: srcDir, To: dstDir}}},
		Stop:  func() bool { return true },
	}); !errors.Is(err, backupzip.ErrStopped) {
		t.Fatalf("expected ErrStopped, got %v", err)
	}

	// Displace error aborts safely without losing the original file.
	writeFile(t, filepath.Join(dstDir, "a.txt"), "original")
	boom := errors.New("recycle failed")
	_, err := Restore(zipPath, RestoreOptions{
		Remap:    RemapOptions{PrefixMaps: []PrefixMap{{From: srcDir, To: dstDir}}},
		Policy:   ConflictPolicyReplace,
		Displace: func(string, bool) error { return boom },
	})
	if !errors.Is(err, boom) {
		t.Fatalf("expected displace error, got %v", err)
	}
	if readFileText(t, filepath.Join(dstDir, "a.txt")) != "original" {
		t.Fatalf("original file was lost after displace failure")
	}

	// Archive directory vs existing disk file under rename redirects children cleanly.
	dstDir2 := filepath.Join(t.TempDir(), "dst2")
	writeFile(t, filepath.Join(dstDir2, "sub"), "blocking-file")
	res, err := Restore(zipPath, RestoreOptions{
		Remap:  RemapOptions{PrefixMaps: []PrefixMap{{From: srcDir, To: dstDir2}}},
		Policy: ConflictPolicyRename,
	})
	if err != nil {
		t.Fatalf("rename dir mismatch failed: %v", err)
	}
	if res.Files != 2 {
		t.Fatalf("expected 2 files written, got %d", res.Files)
	}
	if readFileText(t, filepath.Join(dstDir2, "sub")) != "blocking-file" {
		t.Fatalf("blocking file overwritten")
	}
	if readFileText(t, filepath.Join(dstDir2, "sub (2)", "b.txt")) != "bravo" {
		t.Fatalf("child file not written into redirected dir")
	}

	// Same directory mismatch under keep skips the child file cleanly.
	dstDir3 := filepath.Join(t.TempDir(), "dst3")
	writeFile(t, filepath.Join(dstDir3, "sub"), "blocking-file")
	res3, err := Restore(zipPath, RestoreOptions{
		Remap:  RemapOptions{PrefixMaps: []PrefixMap{{From: srcDir, To: dstDir3}}},
		Policy: ConflictPolicyKeep,
	})
	if err != nil {
		t.Fatalf("keep dir mismatch failed: %v", err)
	}
	if res3.Files != 1 || len(res3.Kept) != 1 {
		t.Fatalf("expected 1 created and 1 kept, got files=%d kept=%d", res3.Files, len(res3.Kept))
	}
}

// A junction where the archive has a folder: the files below it were compared
// through the link, and must still be written into the folder that replaces it.
func TestRestore_LinkInPlaceOfFolder(t *testing.T) {
	now := time.Date(2026, 12, 20, 12, 0, 0, 0, time.UTC)
	srcDir := filepath.Join(t.TempDir(), "src")
	writeFileWithTime(t, filepath.Join(srcDir, "sub", "deep", "b.txt"), "bravo", now)
	zipPath, _ := packSetForTest(t, []Item{{Kind: ItemKindDir, Path: srcDir}}, now)

	for policy, folder := range map[ConflictPolicy]string{ConflictPolicyReplace: "sub", ConflictPolicyRename: "sub (2)"} {
		elsewhere := filepath.Join(t.TempDir(), "elsewhere")
		dstDir := filepath.Join(t.TempDir(), "dst")
		writeFile(t, filepath.Join(elsewhere, "deep", "b.txt"), "bravo")
		if err := os.MkdirAll(dstDir, 0o755); err != nil {
			t.Fatal(err)
		}
		link := filepath.Join(dstDir, "sub")
		if out, err := exec.Command("cmd", "/c", "mklink", "/J", link, elsewhere).CombinedOutput(); err != nil {
			t.Fatalf("mklink: %v: %s", err, out)
		}
		opts := RestoreOptions{Remap: RemapOptions{PrefixMaps: []PrefixMap{{From: srcDir, To: dstDir}}}}
		insp, err := InspectRestore(zipPath, opts)
		if err != nil {
			t.Fatal(err)
		}
		if insp.ConflictCount != 1 || insp.IdenticalCount != 0 || insp.CreateCount != 1 {
			t.Fatalf("inspection: %d conflicts, %d identical, %d to create", insp.ConflictCount, insp.IdenticalCount, insp.CreateCount)
		}
		opts.Policy = policy
		if _, err := Restore(zipPath, opts); err != nil {
			t.Fatalf("%s: %v", policy, err)
		}
		if err := os.RemoveAll(elsewhere); err != nil {
			t.Fatal(err)
		}
		if got := readFileText(t, filepath.Join(dstDir, folder, "deep", "b.txt")); got != "bravo" {
			t.Fatalf("%s: restored file holds %q", policy, got)
		}
	}
}

func TestRestore_RejectsOrphanArchiveEntry(t *testing.T) {
	p := filepath.Join(t.TempDir(), "orphan.zip")
	f, err := os.Create(p)
	if err != nil {
		t.Fatal(err)
	}
	zw := zip.NewWriter(f)
	w, _ := zw.Create(ManifestEntryName)
	_, _ = io.WriteString(w, `{"schemaVersion":1,"format":"filedo-backup-set","setName":"s","items":[{"id":"01_a","kind":"dir","originalPath":"C:\\src\\a","zipPrefix":"01_a/"}]}`)
	w2, _ := zw.Create("unlisted/evil.txt")
	_, _ = io.WriteString(w2, "x")
	if err := zw.Close(); err != nil {
		t.Fatal(err)
	}
	_ = f.Close()

	if _, err := InspectRestore(p, RestoreOptions{}); !errors.Is(err, ErrBadManifest) {
		t.Fatalf("expected ErrBadManifest for orphan entry, got %v", err)
	}
}

func TestRestore_KeepsAttributesAndOldDates(t *testing.T) {
	srcRoot := t.TempDir()
	dstRoot := t.TempDir()
	srcDir := filepath.Join(srcRoot, "proj")
	old := time.Date(1979, 5, 6, 7, 8, 9, 0, time.UTC)
	writeFileWithTime(t, filepath.Join(srcDir, "hid", "old.txt"), "old", old)
	for p, a := range map[string]uint32{filepath.Join(srcDir, "hid", "old.txt"): fsx.KeptAttrs, filepath.Join(srcDir, "hid"): 2} {
		if err := fsx.AddAttrs(p, a); err != nil {
			t.Fatal(err)
		}
	}
	zipPath, _ := packSetForTest(t, []Item{{Kind: ItemKindDir, Path: srcDir}}, time.Date(2026, 12, 20, 10, 0, 0, 0, time.UTC))
	if _, err := Restore(zipPath, RestoreOptions{Remap: RemapOptions{PrefixMaps: []PrefixMap{{From: srcRoot, To: dstRoot}}}}); err != nil {
		t.Fatal(err)
	}
	for p, want := range map[string]uint32{filepath.Join(dstRoot, "proj", "hid", "old.txt"): fsx.KeptAttrs, filepath.Join(dstRoot, "proj", "hid"): 2} {
		fi, err := os.Stat(p)
		if err != nil {
			t.Fatal(err)
		}
		if got := fsx.AttrsOf(fi); got != want {
			t.Errorf("%s attributes = %#x, want %#x", p, got, want)
		}
		if !fi.IsDir() && !fsx.ModTimeOf(fi).Equal(old) {
			t.Errorf("%s modified %s, want %s", p, fsx.ModTimeOf(fi).UTC(), old)
		}
	}
}
