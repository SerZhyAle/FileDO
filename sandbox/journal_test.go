//go:build windows

package sandbox

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func TestJournal_WriteReadListRemove(t *testing.T) {
	t.Setenv("FILEDO_STATE_DIR", t.TempDir())

	jdir, err := JournalDir()
	if err != nil {
		t.Fatalf("JournalDir: %v", err)
	}
	entry := JournalEntry{
		Tier:          TierStrict,
		ContainerName: "FileDO.Sandbox.test.1",
		ContainerSID:  "S-1-15-2-101-102-103-104",
		TempDir:       filepath.Join(jdir, "tmp-roundtrip"),
		GrantedPaths:  []JournalGrant{{Path: `C:\work`, Mode: "rw"}},
	}
	path, err := WriteJournal(entry)
	if err != nil {
		t.Fatalf("WriteJournal: %v", err)
	}
	if !strings.HasPrefix(strings.ToLower(path), strings.ToLower(jdir)) {
		t.Fatalf("journal path %q not under %q", path, jdir)
	}

	list, err := ListJournals()
	if err != nil {
		t.Fatalf("ListJournals: %v", err)
	}
	if len(list) != 1 {
		t.Fatalf("ListJournals len = %d, want 1", len(list))
	}
	got, err := ReadJournal(list[0].ID)
	if err != nil {
		t.Fatalf("ReadJournal: %v", err)
	}
	if got.OwnerPID != os.Getpid() || got.OwnerCreatedAt == 0 {
		t.Fatalf("owner identity not populated: pid=%d created=%d", got.OwnerPID, got.OwnerCreatedAt)
	}
	if got.ContainerName != entry.ContainerName || got.ContainerSID != entry.ContainerSID {
		t.Fatalf("roundtrip mismatch: got %+v", got)
	}
	if err := RemoveJournal(got.ID); err != nil {
		t.Fatalf("RemoveJournal: %v", err)
	}
	if err := RemoveJournal(got.ID); err != nil {
		t.Fatalf("RemoveJournal idempotent: %v", err)
	}
	list, err = ListJournals()
	if err != nil || len(list) != 0 {
		t.Fatalf("expected empty journals after remove, got (%v, %v)", list, err)
	}
}

func TestJournal_SweepStaleDeadPIDAndKeepsLiveRun(t *testing.T) {
	t.Setenv("FILEDO_STATE_DIR", t.TempDir())
	jdir, err := JournalDir()
	if err != nil {
		t.Fatalf("JournalDir: %v", err)
	}

	deadDir := t.TempDir()
	reusedDir := t.TempDir()
	liveDir := t.TempDir()

	deadSID := testEphemeralSID(t, "S-1-15-2-301-302-303-304")
	reusedSID := testEphemeralSID(t, "S-1-15-2-401-402-403-404")
	liveSID := testEphemeralSID(t, "S-1-15-2-501-502-503-504")

	t.Cleanup(func() {
		_ = RevokePathAccess(deadDir, deadSID)
		_ = RevokePathAccess(reusedDir, reusedSID)
		_ = RevokePathAccess(liveDir, liveSID)
	})

	if err := GrantPathAccess(deadDir, deadSID, AccessReadWrite); err != nil {
		t.Fatalf("grant deadDir: %v", err)
	}
	if err := GrantPathAccess(reusedDir, reusedSID, AccessReadOnly); err != nil {
		t.Fatalf("grant reusedDir: %v", err)
	}
	if err := GrantPathAccess(liveDir, liveSID, AccessReadWrite); err != nil {
		t.Fatalf("grant liveDir: %v", err)
	}

	deadTemp := filepath.Join(jdir, "tmp-dead-1")
	liveTemp := filepath.Join(jdir, "tmp-live-1")
	if err := os.MkdirAll(deadTemp, 0o700); err != nil {
		t.Fatalf("mkdir deadTemp: %v", err)
	}
	if err := os.WriteFile(filepath.Join(deadTemp, "artifact.tmp"), []byte("x"), 0o600); err != nil {
		t.Fatalf("write deadTemp file: %v", err)
	}
	if err := os.MkdirAll(liveTemp, 0o700); err != nil {
		t.Fatalf("mkdir liveTemp: %v", err)
	}

	livePID, liveCreated, err := CurrentProcessIdentity()
	if err != nil {
		t.Fatalf("CurrentProcessIdentity: %v", err)
	}

	// Dead entry: unreachable PID.
	if _, err := WriteJournal(JournalEntry{
		ID:             "dead-1",
		Tier:           TierStrict,
		OwnerPID:       99999999,
		OwnerCreatedAt: 1,
		ContainerName:  "FileDO.Sandbox.dead.1",
		ContainerSID:   deadSID.String(),
		TempDir:        deadTemp,
		GrantedPaths:   []JournalGrant{{Path: deadDir, Mode: "rw"}, {Path: filepath.Join(deadDir, "missing"), Mode: "ro"}},
	}); err != nil {
		t.Fatalf("WriteJournal dead-1: %v", err)
	}

	// Dead entry simulating PID reuse: live PID but mismatched creation time.
	if _, err := WriteJournal(JournalEntry{
		ID:             "reused-1",
		Tier:           TierLight,
		OwnerPID:       livePID,
		OwnerCreatedAt: liveCreated - 10,
		ContainerName:  "FileDO.Sandbox.reused.1",
		ContainerSID:   reusedSID.String(),
		GrantedPaths:   []JournalGrant{{Path: reusedDir, Mode: "ro"}},
	}); err != nil {
		t.Fatalf("WriteJournal reused-1: %v", err)
	}

	// Live entry owned by this test process.
	if _, err := WriteJournal(JournalEntry{
		ID:             "live-1",
		Tier:           TierStrict,
		OwnerPID:       livePID,
		OwnerCreatedAt: liveCreated,
		ContainerName:  "FileDO.Sandbox.live.1",
		ContainerSID:   liveSID.String(),
		TempDir:        liveTemp,
		GrantedPaths:   []JournalGrant{{Path: liveDir, Mode: "rw"}},
	}); err != nil {
		t.Fatalf("WriteJournal live-1: %v", err)
	}

	var deletedProfiles []string
	report, err := SweepStaleWith(SweepOptions{
		DeleteProfile: func(name string) error {
			deletedProfiles = append(deletedProfiles, name)
			return nil
		},
	})
	if err != nil {
		t.Fatalf("SweepStaleWith: %v (report=%+v)", err, report)
	}
	if report.Scanned != 3 || report.Swept != 2 || report.SkippedLive != 1 || report.RemovedTemps != 1 || report.RemovedRecords != 2 {
		t.Fatalf("unexpected report: %+v", report)
	}
	if len(deletedProfiles) != 2 || deletedProfiles[0] != "FileDO.Sandbox.dead.1" || deletedProfiles[1] != "FileDO.Sandbox.reused.1" {
		t.Fatalf("deletedProfiles = %v", deletedProfiles)
	}

	if has, _ := HasExplicitSID(deadDir, deadSID); has {
		t.Fatalf("deadDir still has deadSID ACE")
	}
	if has, _ := HasExplicitSID(reusedDir, reusedSID); has {
		t.Fatalf("reusedDir still has reusedSID ACE")
	}
	if _, err := os.Stat(deadTemp); !os.IsNotExist(err) {
		t.Fatalf("deadTemp still exists: %v", err)
	}

	// Live entry must be untouched.
	if has, _ := HasExplicitSID(liveDir, liveSID); !has {
		t.Fatalf("liveDir lost liveSID ACE")
	}
	if _, err := os.Stat(liveTemp); err != nil {
		t.Fatalf("liveTemp was removed: %v", err)
	}
	list, err := ListJournals()
	if err != nil || len(list) != 1 || list[0].ID != "live-1" {
		t.Fatalf("remaining journals = %+v (err=%v), want [live-1]", list, err)
	}
}

func TestJournal_SweepRefusesUnsafeTempDir(t *testing.T) {
	t.Setenv("FILEDO_STATE_DIR", t.TempDir())
	outside := t.TempDir()

	if _, err := WriteJournal(JournalEntry{
		ID:             "unsafe-1",
		Tier:           TierStrict,
		OwnerPID:       99999999,
		OwnerCreatedAt: 1,
		TempDir:        outside,
	}); err != nil {
		t.Fatalf("WriteJournal: %v", err)
	}

	report, err := SweepStale()
	if err == nil {
		t.Fatalf("SweepStale should refuse temp dir outside sandbox journal dir")
	}
	if report.RemovedRecords != 0 || report.RemovedTemps != 0 {
		t.Fatalf("unexpected removal on unsafe temp dir: %+v", report)
	}
	if _, serr := os.Stat(outside); serr != nil {
		t.Fatalf("outside directory should still exist: %v", serr)
	}
}

func TestJournal_SweepStopsDeadVMAndKeepsLiveVM(t *testing.T) {
	t.Setenv("FILEDO_STATE_DIR", t.TempDir())
	jdir, err := JournalDir()
	if err != nil {
		t.Fatalf("JournalDir: %v", err)
	}

	deadTemp := filepath.Join(jdir, "tmp-vm-dead-1")
	failTemp := filepath.Join(jdir, "tmp-vm-fail-1")
	liveTemp := filepath.Join(jdir, "tmp-vm-live-1")
	for _, d := range []string{deadTemp, failTemp, liveTemp} {
		if err := os.MkdirAll(d, 0o700); err != nil {
			t.Fatalf("mkdir %s: %v", d, err)
		}
	}

	livePID, liveCreated, err := CurrentProcessIdentity()
	if err != nil {
		t.Fatalf("CurrentProcessIdentity: %v", err)
	}

	if _, err := WriteJournal(JournalEntry{
		ID:             "vm-dead-1",
		Tier:           TierVM,
		OwnerPID:       99999999,
		OwnerCreatedAt: 1,
		VMID:           "vm-id-dead",
		TempDir:        deadTemp,
	}); err != nil {
		t.Fatalf("WriteJournal vm-dead-1: %v", err)
	}
	if _, err := WriteJournal(JournalEntry{
		ID:             "vm-live-1",
		Tier:           TierVM,
		OwnerPID:       livePID,
		OwnerCreatedAt: liveCreated,
		VMID:           "vm-id-live",
		TempDir:        liveTemp,
	}); err != nil {
		t.Fatalf("WriteJournal vm-live-1: %v", err)
	}

	var stopped []string
	var tempExistedBeforeStop bool
	report, err := SweepStaleWith(SweepOptions{
		StopVM: func(vmID string) error {
			stopped = append(stopped, vmID)
			if vmID == "vm-id-dead" {
				_, serr := os.Stat(deadTemp)
				tempExistedBeforeStop = (serr == nil)
			}
			return nil
		},
	})
	if err != nil {
		t.Fatalf("SweepStaleWith: %v (report=%+v)", err, report)
	}
	if !tempExistedBeforeStop {
		t.Fatalf("expected deadTemp to exist when StopVM was called")
	}
	if len(stopped) != 1 || stopped[0] != "vm-id-dead" {
		t.Fatalf("stopped = %v, want [vm-id-dead]", stopped)
	}
	if report.Scanned != 2 || report.Swept != 1 || report.SkippedLive != 1 || report.StoppedVMs != 1 || report.RemovedTemps != 1 || report.RemovedRecords != 1 {
		t.Fatalf("unexpected report: %+v", report)
	}
	if _, err := os.Stat(deadTemp); !os.IsNotExist(err) {
		t.Fatalf("deadTemp still exists: %v", err)
	}
	if _, err := os.Stat(liveTemp); err != nil {
		t.Fatalf("liveTemp was removed: %v", err)
	}
	list, err := ListJournals()
	if err != nil || len(list) != 1 || list[0].ID != "vm-live-1" {
		t.Fatalf("remaining journals = %+v (err=%v), want [vm-live-1]", list, err)
	}

	// Verify StopVM failure preserves TempDir and journal for retry.
	if _, err := WriteJournal(JournalEntry{
		ID:             "vm-fail-1",
		Tier:           TierVM,
		OwnerPID:       99999999,
		OwnerCreatedAt: 1,
		VMID:           "vm-id-fail",
		TempDir:        failTemp,
	}); err != nil {
		t.Fatalf("WriteJournal vm-fail-1: %v", err)
	}
	report, err = SweepStaleWith(SweepOptions{
		StopVM: func(vmID string) error {
			return os.ErrPermission
		},
	})
	if err == nil {
		t.Fatalf("expected error when StopVM fails")
	}
	if report.RemovedTemps != 0 || report.RemovedRecords != 0 || report.StoppedVMs != 0 {
		t.Fatalf("unexpected removal on StopVM failure: %+v", report)
	}
	if _, err := os.Stat(failTemp); err != nil {
		t.Fatalf("failTemp should still exist after StopVM failure: %v", err)
	}
	if _, err := ReadJournal("vm-fail-1"); err != nil {
		t.Fatalf("vm-fail-1 journal should still exist after StopVM failure: %v", err)
	}
}
