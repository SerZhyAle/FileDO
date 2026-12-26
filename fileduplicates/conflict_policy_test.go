package fileduplicates

import (
	"errors"
	"os"
	"path/filepath"
	"testing"
	"time"
)

func TestParseArguments_OnConflict(t *testing.T) {
	for _, tc := range []struct {
		args []string
		want ConflictPolicy
	}{
		{[]string{"move", `D:\Dups`, "--on-conflict", "keep", "-y"}, ConflictKeep},
		{[]string{"move", `D:\Dups`, "--on-conflict=replace", "-y"}, ConflictReplace},
		{[]string{"move", `D:\Dups`, "-on-conflict", "newer", "-y"}, ConflictNewer},
		{[]string{"move", `D:\Dups`, "--on-conflict", "rename", "-y"}, ConflictRename},
		{[]string{"move", `D:\Dups`, "--on-conflict=fail", "-y"}, ConflictFail},
	} {
		o := ParseArguments(tc.args)
		if err := o.Validate(); err != nil {
			t.Fatalf("%v: unexpected error: %v", tc.args, err)
		}
		if o.ConflictPolicy != tc.want {
			t.Fatalf("%v: got %q, want %q", tc.args, o.ConflictPolicy, tc.want)
		}
	}

	bad := [][]string{
		{"move", `D:\Dups`, "--on-conflict", "bogus", "-y"},
		{"move", `D:\Dups`, "--on-conflict=", "-y"},
		{"move", `D:\Dups`, "--on-conflict"},
		{"move", `D:\Dups`, "--on-conflict", "keep", "--on-conflict", "fail", "-y"},
		{"del", "--on-conflict", "keep", "-y"},
		{"--on-conflict", "keep"},
	}
	for _, args := range bad {
		o := ParseArguments(args)
		if err := o.Validate(); !IsUsageError(err) {
			t.Fatalf("%v: expected UsageError, got %v", args, err)
		}
	}
}

func TestProcessDuplicateGroups_MoveConflictPolicies(t *testing.T) {
	now := time.Now().Truncate(time.Second)
	older := now.Add(-1 * time.Hour)
	newer := now.Add(1 * time.Hour)
	payload := "duplicate-file-payload-for-policy-tests-123456"

	setup := func(t *testing.T, victimTime, existingTime time.Time) (string, string, [][]DuplicateFileInfo) {
		t.Helper()
		dir := t.TempDir()
		srcDir := filepath.Join(dir, "src")
		dstDir := filepath.Join(dir, "dst")
		if err := os.MkdirAll(srcDir, 0o755); err != nil {
			t.Fatal(err)
		}
		if err := os.MkdirAll(dstDir, 0o755); err != nil {
			t.Fatal(err)
		}
		keepPath := filepath.Join(srcDir, "a_keep.txt")
		vicPath := filepath.Join(srcDir, "z_dup.txt")
		existingPath := filepath.Join(dstDir, "z_dup.txt")
		if err := os.WriteFile(keepPath, []byte(payload), 0o644); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(vicPath, []byte(payload), 0o644); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(existingPath, []byte("pre-existing"), 0o644); err != nil {
			t.Fatal(err)
		}
		_ = os.Chtimes(vicPath, victimTime, victimTime)
		_ = os.Chtimes(existingPath, existingTime, existingTime)

		groups := [][]DuplicateFileInfo{{
			{Path: keepPath, Size: int64(len(payload)), CreatedTime: older, ModTime: older},
			{Path: vicPath, Size: int64(len(payload)), CreatedTime: now, ModTime: victimTime},
		}}
		return dstDir, vicPath, groups
	}

	// fail
	dstDir, vicPath, groups := setup(t, now, older)
	sum, err := ProcessDuplicateGroups(groups, DuplicateOptions{
		Action:         MoveAction,
		ArchiveLevel:   -1,
		TargetDir:      dstDir,
		SelectionMode:  FirstAlphaAsOriginal,
		BatchMode:      true,
		ConflictPolicy: ConflictFail,
	})
	if !errors.Is(err, ErrConflict) || !sum.ConflictFailed {
		t.Fatalf("ConflictFail expected ErrConflict, got err=%v sum=%+v", err, sum)
	}
	if _, serr := os.Stat(vicPath); serr != nil {
		t.Fatalf("victim should stay untouched on fail")
	}

	// keep
	dstDir, vicPath, groups = setup(t, now, older)
	sum, err = ProcessDuplicateGroups(groups, DuplicateOptions{
		Action:         MoveAction,
		ArchiveLevel:   -1,
		TargetDir:      dstDir,
		SelectionMode:  FirstAlphaAsOriginal,
		BatchMode:      true,
		ConflictPolicy: ConflictKeep,
	})
	if err != nil || sum.Kept != 1 || sum.Moved != 0 {
		t.Fatalf("ConflictKeep unexpected: err=%v sum=%+v", err, sum)
	}
	if _, serr := os.Stat(vicPath); serr != nil {
		t.Fatalf("victim should remain untouched on keep")
	}

	// newer: older skipped, tie skipped, strictly newer replaces
	dstDir, vicPath, groups = setup(t, older, newer)
	sum, err = ProcessDuplicateGroups(groups, DuplicateOptions{
		Action:         MoveAction,
		ArchiveLevel:   -1,
		TargetDir:      dstDir,
		SelectionMode:  FirstAlphaAsOriginal,
		BatchMode:      true,
		ConflictPolicy: ConflictNewer,
	})
	if err != nil || sum.SkippedOlder != 1 || sum.Moved != 0 {
		t.Fatalf("ConflictNewer (older) unexpected: err=%v sum=%+v", err, sum)
	}

	dstDir, vicPath, groups = setup(t, now, now)
	sum, err = ProcessDuplicateGroups(groups, DuplicateOptions{
		Action:         MoveAction,
		ArchiveLevel:   -1,
		TargetDir:      dstDir,
		SelectionMode:  FirstAlphaAsOriginal,
		BatchMode:      true,
		ConflictPolicy: ConflictNewer,
	})
	if err != nil || sum.SkippedTie != 1 || sum.Moved != 0 {
		t.Fatalf("ConflictNewer (tie) unexpected: err=%v sum=%+v", err, sum)
	}

	dstDir, vicPath, groups = setup(t, newer, older)
	sum, err = ProcessDuplicateGroups(groups, DuplicateOptions{
		Action:         MoveAction,
		ArchiveLevel:   -1,
		TargetDir:      dstDir,
		SelectionMode:  FirstAlphaAsOriginal,
		BatchMode:      true,
		ConflictPolicy: ConflictNewer,
	})
	if err != nil || sum.Replaced != 1 || sum.Moved != 1 {
		t.Fatalf("ConflictNewer (newer) unexpected: err=%v sum=%+v", err, sum)
	}
	if b, _ := os.ReadFile(filepath.Join(dstDir, "z_dup.txt")); string(b) != payload {
		t.Fatalf("replaced target has wrong content: %q", string(b))
	}

	// rename
	dstDir, vicPath, groups = setup(t, now, older)
	sum, err = ProcessDuplicateGroups(groups, DuplicateOptions{
		Action:         MoveAction,
		ArchiveLevel:   -1,
		TargetDir:      dstDir,
		SelectionMode:  FirstAlphaAsOriginal,
		BatchMode:      true,
		ConflictPolicy: ConflictRename,
	})
	if err != nil || sum.Renamed != 1 || sum.Moved != 1 {
		t.Fatalf("ConflictRename unexpected: err=%v sum=%+v", err, sum)
	}
	wantRenamed := filepath.Join(dstDir, "z_dup (2).txt")
	if b, rerr := os.ReadFile(wantRenamed); rerr != nil || string(b) != payload {
		t.Fatalf("renamed file missing/wrong: %v %q", rerr, string(b))
	}
	if len(sum.ActedItems) != 1 || sum.ActedItems[0].Policy != "rename" || sum.ActedItems[0].Destination != wantRenamed {
		t.Fatalf("ActedItems unexpected: %+v", sum.ActedItems)
	}

	// replace
	dstDir, vicPath, groups = setup(t, older, newer)
	sum, err = ProcessDuplicateGroups(groups, DuplicateOptions{
		Action:         MoveAction,
		ArchiveLevel:   -1,
		TargetDir:      dstDir,
		SelectionMode:  FirstAlphaAsOriginal,
		BatchMode:      true,
		ConflictPolicy: ConflictReplace,
	})
	if err != nil || sum.Replaced != 1 || sum.Moved != 1 {
		t.Fatalf("ConflictReplace unexpected: err=%v sum=%+v", err, sum)
	}
	if b, _ := os.ReadFile(filepath.Join(dstDir, "z_dup.txt")); string(b) != payload {
		t.Fatalf("replace failed: got %q", string(b))
	}
}
