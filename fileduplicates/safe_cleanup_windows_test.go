package fileduplicates

import (
	"errors"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

func TestParseArguments_SafeCleanupOptions(t *testing.T) {
	o := ParseArguments([]string{
		"--prefer-dir", `D:\Library`,
		"--prefer-dir=D:\\Archive",
		"--root", `D:\Inbox`,
		"--root=D:\\Downloads",
		"archive-del", `D:\Backups\dups.zip`,
		"sec", "keep-zip", "level", "6", "pe:DUP_PW",
		"--prune-empty-dirs", "-y", "old",
	})
	if err := o.Validate(); err != nil {
		t.Fatalf("unexpected validate error: %v", err)
	}
	if o.Action != ArchiveDeleteAction {
		t.Fatalf("Action = %v, want ArchiveDeleteAction", o.Action)
	}
	if len(o.PreferDirs) != 2 || o.PreferDirs[0] != `D:\Library` || o.PreferDirs[1] != `D:\Archive` {
		t.Fatalf("PreferDirs = %v", o.PreferDirs)
	}
	if len(o.ExtraRoots) != 2 || o.ExtraRoots[0] != `D:\Inbox` || o.ExtraRoots[1] != `D:\Downloads` {
		t.Fatalf("ExtraRoots = %v", o.ExtraRoots)
	}
	if o.ArchivePath != `D:\Backups\dups.zip` || !o.ArchiveSealed || !o.ArchiveKeepZip || o.ArchiveLevel != 6 || o.ArchiveCred != "pe:DUP_PW" || !o.PruneEmptyDirs || !o.BatchMode {
		t.Fatalf("parsed unexpected options: %+v", o)
	}

	// Drive-shaped paths starting with p:\ or k:\ must stay paths, not credentials.
	oDrive := ParseArguments([]string{"--prefer-dir", `p:\Library`, "archive-del", `k:\Out\dups.zip`, "-y"})
	if err := oDrive.Validate(); err != nil {
		t.Fatalf("drive-shaped paths failed validation: %v", err)
	}
	if oDrive.ArchiveCred != "" || oDrive.ArchivePath != `k:\Out\dups.zip` || len(oDrive.PreferDirs) != 1 || oDrive.PreferDirs[0] != `p:\Library` {
		t.Fatalf("drive-shaped paths misread: %+v", oDrive)
	}

	bad := [][]string{
		{"del", "archive-del", "-y"},
		{"move", `D:\Out`, "archive-del", "-y"},
		{"sec", "del", "-y"},
		{"archive-del", "keep-zip", "-y"},
		{"archive-del", "p:secret", "-y"},
		{"archive-del", "sec", "p:one", "pe:TWO", "-y"},
		{"archive-del", "level", "12", "-y"},
		{"--prune-empty-dirs"},
		{"--prefer-dir"},
		{"--prefer-dir", "-y"},
		{"--root"},
		{"to", `D:\out.zip`, "del", "-y"},
	}
	for _, args := range bad {
		if err := ParseArguments(args).Validate(); err == nil || !IsUsageError(err) {
			t.Errorf("%v: Validate() = %v, want UsageError", args, err)
		}
	}

	// CheckConsent refuses archive-del without -y when non-interactive.
	oNoYes := ParseArguments([]string{"archive-del"})
	if err := oNoYes.CheckConsent(); err == nil || !IsUsageError(err) || !strings.Contains(err.Error(), "-y") {
		t.Fatalf("CheckConsent(archive-del) = %v, want UsageError naming -y", err)
	}
}

func TestFindDuplicatesRoots_MultiRootAndPreferDir(t *testing.T) {
	useStateDir(t)
	parent := t.TempDir()
	libDir := filepath.Join(parent, "Library")
	archDir := filepath.Join(parent, "Archive")
	inboxDir := filepath.Join(parent, "Inbox")

	data := payload(0xA1, 4096)
	libFile := filepath.Join(libDir, "master.bin")
	archFile := filepath.Join(archDir, "backup.bin")
	inboxFile := filepath.Join(inboxDir, "incoming.bin")

	// Make Inbox the newest and Library the oldest so the default `old` rule
	// would keep Inbox if --prefer-dir did not take precedence.
	writeFile(t, libFile, data)
	setFileTimes(t, libFile, base, base)
	writeFile(t, archFile, data)
	setFileTimes(t, archFile, base.Add(time.Hour), base)
	writeFile(t, inboxFile, data)
	setFileTimes(t, inboxFile, base.Add(2*time.Hour), base)

	// Tie inside Inbox alone (different content) verifies fallback to age rule.
	data2 := payload(0xB2, 4096)
	inOld := filepath.Join(inboxDir, "tie_old.bin")
	inNew := filepath.Join(inboxDir, "tie_new.bin")
	writeFile(t, inOld, data2)
	setFileTimes(t, inOld, base, base)
	writeFile(t, inNew, data2)
	setFileTimes(t, inNew, base.Add(time.Hour), base)

	o := opts("--prefer-dir", libDir, "--prefer-dir", archDir, "del", "-y")
	res, err := FindDuplicatesRoots([]string{libDir, archDir, inboxDir}, o)
	if err != nil {
		t.Fatalf("FindDuplicatesRoots failed: %v", err)
	}
	if res.TotalFiles != 5 || res.DuplicateGroups != 2 || res.Actions.Deleted != 3 {
		t.Fatalf("unexpected counts: total=%d groups=%d deleted=%d", res.TotalFiles, res.DuplicateGroups, res.Actions.Deleted)
	}
	if !exists(libFile) || exists(archFile) || exists(inboxFile) {
		t.Fatalf("preferred folder rule failed: lib=%v arch=%v inbox=%v", exists(libFile), exists(archFile), exists(inboxFile))
	}
	if exists(inOld) || !exists(inNew) {
		t.Fatalf("same-tier tie-break failed: old=%v new=%v", exists(inOld), exists(inNew))
	}

	// Overlapping roots must collapse so files are not counted twice.
	nested := filepath.Join(libDir, "sub")
	writeFile(t, filepath.Join(nested, "unique.bin"), payload(0xC3, 2048))
	scanRes, err := FindDuplicatesRoots([]string{libDir, nested, libDir}, opts())
	if err != nil {
		t.Fatalf("overlapping scan failed: %v", err)
	}
	if scanRes.TotalFiles != 2 {
		t.Fatalf("overlapping roots double-counted files: got %d, want 2", scanRes.TotalFiles)
	}
}

func TestFindDuplicatesRoots_HardlinksAcrossRootsNotDeleted(t *testing.T) {
	useStateDir(t)
	parent := t.TempDir()
	libDir := filepath.Join(parent, "Library")
	inboxDir := filepath.Join(parent, "Inbox")

	libFile := filepath.Join(libDir, "original.bin")
	inboxLink := filepath.Join(inboxDir, "hardlink.bin")
	writeFile(t, libFile, payload(0xD4, 8192))
	if err := os.MkdirAll(inboxDir, 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.Link(libFile, inboxLink); err != nil {
		t.Skipf("hard links not supported here: %v", err)
	}

	res, err := FindDuplicatesRoots([]string{libDir, inboxDir}, opts("--prefer-dir", libDir, "del", "-y"))
	if err != nil {
		t.Fatalf("unexpected error: %v", err)
	}
	if res.DuplicateGroups != 0 || res.Actions.Deleted != 0 {
		t.Fatalf("hard-linked names were grouped or deleted: groups=%d deleted=%d", res.DuplicateGroups, res.Actions.Deleted)
	}
	if !exists(libFile) || !exists(inboxLink) {
		t.Fatal("hard-linked file was removed")
	}
}

func TestFindDuplicatesRoots_ArchiveDeleteFailureAndMidDeleteAbort(t *testing.T) {
	useStateDir(t)

	t.Run("archive-failure-deletes-zero", func(t *testing.T) {
		parent := t.TempDir()
		libDir := filepath.Join(parent, "Library")
		inboxDir := filepath.Join(parent, "Inbox")
		data := payload(0xE5, 4096)
		libFile := filepath.Join(libDir, "keep.bin")
		in1 := filepath.Join(inboxDir, "a.bin")
		in2 := filepath.Join(inboxDir, "b.bin")
		writeFile(t, libFile, data)
		writeFile(t, in1, data)
		writeFile(t, in2, data)

		o := opts("--prefer-dir", libDir, "archive-del", "-y")
		o.ArchiveFunc = func(victims []DuplicateFileInfo, roots []string) (ArchiveSummary, error) {
			return ArchiveSummary{}, errors.New("simulated verification failure")
		}
		res, err := FindDuplicatesRoots([]string{libDir, inboxDir}, o)
		if err == nil {
			t.Fatal("expected archive failure error")
		}
		if res.Actions.Deleted != 0 || len(res.Actions.RemainingPaths) != 2 {
			t.Fatalf("expected 0 deleted and 2 remaining, got deleted=%d remaining=%v", res.Actions.Deleted, res.Actions.RemainingPaths)
		}
		if !exists(libFile) || !exists(in1) || !exists(in2) {
			t.Fatal("zero files may be removed when archiving fails")
		}
	})

	t.Run("locked-mid-delete-aborts-remaining", func(t *testing.T) {
		parent := t.TempDir()
		libDir := filepath.Join(parent, "Library")
		inboxDir := filepath.Join(parent, "Inbox")
		data := payload(0xE6, 4096)
		libFile := filepath.Join(libDir, "keep.bin")
		in1 := filepath.Join(inboxDir, "1_first.bin")
		in2 := filepath.Join(inboxDir, "2_locked.bin")
		in3 := filepath.Join(inboxDir, "3_untouched.bin")
		for _, p := range []string{libFile, in1, in2, in3} {
			writeFile(t, p, data)
			setFileTimes(t, p, base, base)
		}

		o := opts("--prefer-dir", libDir, "archive-del", "-y")
		o.ArchiveFunc = func(victims []DuplicateFileInfo, roots []string) (ArchiveSummary, error) {
			return ArchiveSummary{
				Path:        filepath.Join(parent, "verified.zip"),
				Verified:    true,
				FileCount:   int64(len(victims)),
				SourceBytes: int64(len(victims) * len(data)),
			}, nil
		}
		o.DeleteFunc = func(path string, size int64) error {
			if strings.EqualFold(filepath.Clean(path), filepath.Clean(in2)) {
				return errors.New("sharing violation: file is locked")
			}
			return os.Remove(path)
		}
		res, err := FindDuplicatesRoots([]string{libDir, inboxDir}, o)
		if err == nil {
			t.Fatal("expected mid-delete error")
		}
		if !res.Actions.Archive.Verified || res.Actions.Archive.Path == "" {
			t.Fatalf("verified archive metadata lost on mid-delete failure: %+v", res.Actions.Archive)
		}
		if res.Actions.Deleted != 1 || res.Actions.Failed != 1 {
			t.Fatalf("expected deleted=1 failed=1, got %+v", res.Actions)
		}
		if len(res.Actions.RemainingPaths) != 1 || !strings.EqualFold(res.Actions.RemainingPaths[0], in3) {
			t.Fatalf("RemainingPaths = %v, want [%s]", res.Actions.RemainingPaths, in3)
		}
		if !exists(libFile) || exists(in1) || !exists(in2) || !exists(in3) {
			t.Fatalf("unexpected file states: lib=%v in1=%v in2=%v in3=%v", exists(libFile), exists(in1), exists(in2), exists(in3))
		}
	})
}

func TestFindDuplicatesRoots_PruneEmptyDirs(t *testing.T) {
	useStateDir(t)
	parent := t.TempDir()
	libDir := filepath.Join(parent, "Library")
	inboxDir := filepath.Join(parent, "Inbox")
	nestedDir := filepath.Join(inboxDir, "a", "b")
	unrelatedEmpty := filepath.Join(inboxDir, "keep_empty")
	if err := os.MkdirAll(unrelatedEmpty, 0o755); err != nil {
		t.Fatal(err)
	}

	data := payload(0xF7, 4096)
	libFile := filepath.Join(libDir, "master.bin")
	dupFile := filepath.Join(nestedDir, "dup.bin")
	writeFile(t, libFile, data)
	writeFile(t, dupFile, data)

	res, err := FindDuplicatesRoots([]string{libDir, inboxDir}, opts("--prefer-dir", libDir, "del", "--prune-empty-dirs", "-y"))
	if err != nil {
		t.Fatalf("FindDuplicatesRoots failed: %v", err)
	}
	if res.Actions.Deleted != 1 {
		t.Fatalf("deleted=%d, want 1", res.Actions.Deleted)
	}
	if len(res.Actions.RemovedEmptyDirs) != 2 {
		t.Fatalf("RemovedEmptyDirs=%v, want 2 (a and a/b)", res.Actions.RemovedEmptyDirs)
	}
	if exists(nestedDir) || exists(filepath.Join(inboxDir, "a")) {
		t.Fatal("newly emptied subdirectories were not pruned")
	}
	if !exists(inboxDir) || !exists(libDir) {
		t.Fatal("scan root or preferred folder must never be pruned")
	}
	if !exists(unrelatedEmpty) {
		t.Fatal("pre-existing unrelated empty directory must not be pruned")
	}
}
