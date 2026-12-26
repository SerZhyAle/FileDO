package main

import (
	"context"
	"encoding/json"
	"errors"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"filedo/fdsec"
	"filedo/statedir"
	"filedo/vdisk"
)

func TestVD_AutoRepairSettingsDefaultsAndRoundTrip(t *testing.T) {
	_ = vdTestEnv(t)

	// Missing file falls back cleanly to defaults.
	got := vdLoadAutoRepairSettings()
	if !got.RepairOnMount || got.RepairOnSight {
		t.Fatalf("missing settings: got %+v, want {RepairOnMount:true RepairOnSight:false}", got)
	}

	// Save and reload round-trip.
	want := vdAutoRepairSettings{RepairOnMount: false, RepairOnSight: true}
	if err := vdSaveAutoRepairSettings(want); err != nil {
		t.Fatalf("vdSaveAutoRepairSettings: %v", err)
	}
	got = vdLoadAutoRepairSettings()
	if got != want {
		t.Fatalf("round-trip mismatch: got %+v, want %+v", got, want)
	}

	// No temp files left behind by atomic write.
	dir, err := statedir.Dir()
	if err != nil {
		t.Fatalf("statedir.Dir: %v", err)
	}
	entries, err := os.ReadDir(dir)
	if err != nil {
		t.Fatalf("os.ReadDir: %v", err)
	}
	for _, e := range entries {
		if strings.Contains(e.Name(), ".tmp-") {
			t.Errorf("leftover temp file after atomic write: %s", e.Name())
		}
	}

	p, err := vdAutoRepairSettingsPath()
	if err != nil {
		t.Fatalf("vdAutoRepairSettingsPath: %v", err)
	}

	// Partial JSON keeps unspecified fields at their defaults.
	if err := os.WriteFile(p, []byte(`{"repair_on_sight":true}`), 0o600); err != nil {
		t.Fatal(err)
	}
	got = vdLoadAutoRepairSettings()
	if !got.RepairOnMount || !got.RepairOnSight {
		t.Fatalf("partial JSON: got %+v, want {RepairOnMount:true RepairOnSight:true}", got)
	}

	// Corrupt, empty, null, and non-object files fall back to defaults.
	for name, raw := range map[string]string{
		"empty":      "",
		"corrupt":    `{"repair_on_mount":`,
		"bad_type":   `{"repair_on_mount":"nope","repair_on_sight":true}`,
		"null":       "null",
		"array":      "[]",
		"whitespace": "   \n\t ",
	} {
		t.Run(name, func(t *testing.T) {
			if err := os.WriteFile(p, []byte(raw), 0o600); err != nil {
				t.Fatal(err)
			}
			got := vdLoadAutoRepairSettings()
			if !got.RepairOnMount || got.RepairOnSight {
				t.Fatalf("%s (%q): got %+v, want defaults {true, false}", name, raw, got)
			}
		})
	}
}

func TestVD_AutoRepairDecision(t *testing.T) {
	base := func() vdAutoRepairInput {
		return vdAutoRepairInput{
			Settings:     vdDefaultAutoRepairSettings(),
			Carrier:      "file",
			FileState:    "ok",
			Profile:      vdisk.ProfileFast,
			VersionMinor: 0,
			Clean:        false,
		}
	}

	// Eligible unclean writable container (obfuscated).
	d := vdShouldAutoRepair(base())
	if !d.Run || d.Reason != vdAutoRepairSkipNone || d.Detail == "" {
		t.Fatalf("eligible obfuscated: got %+v, want Run=true Reason=%q", d, vdAutoRepairSkipNone)
	}

	// Eligible unclean writable encrypted container when credential is available.
	encOK := base()
	encOK.Encrypted = true
	encOK.HasCredential = true
	if d := vdShouldAutoRepair(encOK); !d.Run || d.Reason != vdAutoRepairSkipNone {
		t.Fatalf("eligible encrypted with cred: got %+v, want Run=true", d)
	}

	// Empty FileState (caller inspected directly without snapshot) is treated as ok.
	emptyState := base()
	emptyState.FileState = ""
	if d := vdShouldAutoRepair(emptyState); !d.Run {
		t.Fatalf("empty FileState: got %+v, want Run=true", d)
	}

	// Recovered prior auto_repair or failed unclean_ro does not suppress auto-repair.
	afterRecovered := base()
	afterRecovered.LastRecovery = &vdSnapRecovery{Kind: vdRecoveryKindAutoRepair, State: vdRecoveryStateRecovered}
	if d := vdShouldAutoRepair(afterRecovered); !d.Run {
		t.Fatalf("prior recovered auto_repair: got %+v, want Run=true", d)
	}
	afterOtherFail := base()
	afterOtherFail.LastRecovery = &vdSnapRecovery{Kind: vdRecoveryKindUncleanRO, State: vdRecoveryStateFailed}
	if d := vdShouldAutoRepair(afterOtherFail); !d.Run {
		t.Fatalf("prior failed unclean_ro: got %+v, want Run=true", d)
	}

	cases := []struct {
		name   string
		mutate func(*vdAutoRepairInput)
		want   vdAutoRepairSkipReason
	}{
		{"opt_out", func(i *vdAutoRepairInput) { i.OptOut = true }, vdAutoRepairSkipOptOut},
		{"setting_off", func(i *vdAutoRepairInput) { i.Settings.RepairOnMount = false }, vdAutoRepairSkipSettingOff},
		{"already_mounted", func(i *vdAutoRepairInput) { i.Mounted = true }, vdAutoRepairSkipAlreadyMounted},
		{"held_open", func(i *vdAutoRepairInput) { i.HeldOpen = true }, vdAutoRepairSkipHeldOpen},
		{"sealed", func(i *vdAutoRepairInput) { i.Profile = vdisk.ProfileSealed }, vdAutoRepairSkipSealed},
		{"read_only_mount", func(i *vdAutoRepairInput) { i.ReadOnlyMount = true }, vdAutoRepairSkipReadOnlyMount},
		{"read_only_share", func(i *vdAutoRepairInput) { i.ReadOnlyShare = true }, vdAutoRepairSkipReadOnlyShare},
		{"save_in_progress", func(i *vdAutoRepairInput) { i.SaveInProgress = true }, vdAutoRepairSkipSaveInProgress},
		{"save_in_progress_beats_clean", func(i *vdAutoRepairInput) { i.Clean = true; i.SaveInProgress = true }, vdAutoRepairSkipSaveInProgress},
		{"partition_carrier", func(i *vdAutoRepairInput) { i.Carrier = "partition" }, vdAutoRepairSkipPartition},
		{"file_missing", func(i *vdAutoRepairInput) { i.FileState = "missing" }, vdAutoRepairSkipFileMissing},
		{"file_different", func(i *vdAutoRepairInput) { i.FileState = "different" }, vdAutoRepairSkipFileDifferent},
		{"file_unreadable", func(i *vdAutoRepairInput) { i.FileState = "unreadable" }, vdAutoRepairSkipFileUnreadable},
		{"file_unknown", func(i *vdAutoRepairInput) { i.FileState = "corrupt_state" }, vdAutoRepairSkipFileUnreadable},
		{"damaged", func(i *vdAutoRepairInput) { i.Damaged = true }, vdAutoRepairSkipDamaged},
		{"newer_minor", func(i *vdAutoRepairInput) { i.VersionMinor = vdAutoRepairSupportedMinor + 1 }, vdAutoRepairSkipNewerMinor},
		{"encrypted_no_cred", func(i *vdAutoRepairInput) { i.Encrypted = true; i.HasCredential = false }, vdAutoRepairSkipNeedsCred},
		{"previous_auto_repair_failed", func(i *vdAutoRepairInput) {
			i.LastRecovery = &vdSnapRecovery{Kind: vdRecoveryKindAutoRepair, State: vdRecoveryStateFailed}
		}, vdAutoRepairSkipPreviousFailed},
		{"already_clean", func(i *vdAutoRepairInput) { i.Clean = true }, vdAutoRepairSkipAlreadyClean},
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			in := base()
			tc.mutate(&in)
			got := vdShouldAutoRepair(in)
			if got.Run {
				t.Fatalf("%s: expected Run=false Reason=%q, got Run=true", tc.name, tc.want)
			}
			if got.Reason != tc.want {
				t.Fatalf("%s: Reason = %q, want %q", tc.name, got.Reason, tc.want)
			}
			if got.Detail == "" {
				t.Fatalf("%s: empty Detail for skip reason %q", tc.name, tc.want)
			}
		})
	}
}

func TestVD_AutoRepairRecoverySidecarAndFilter(t *testing.T) {
	dir := vdTestEnv(t)
	cleanTrue := true
	cleanFalse := false

	const id = "aaaaaaaa-bbbb-4ccc-8ddd-eeeeeeeeeeee"
	want := vdSnapRecovery{
		Kind:       vdRecoveryKindAutoRepair,
		State:      vdRecoveryStateFailed,
		Check:      vdRecoveryCheckFailed,
		At:         vdStamp(time.Date(2026, 12, 24, 10, 11, 12, 0, time.UTC)),
		Attempts:   1,
		Reason:     "chkdsk could not repair the volume",
		ReportTail: "Errors found. CHKDSK cannot continue in read-only mode.",
	}
	if err := vdWriteRecovery(id, want); err != nil {
		t.Fatalf("vdWriteRecovery: %v", err)
	}
	got, ok := vdReadRecovery(id)
	if !ok || got == nil {
		t.Fatal("vdReadRecovery returned not ok")
	}
	if got.Kind != want.Kind || got.State != want.State || got.Check != want.Check || got.Reason != want.Reason || got.ReportTail != want.ReportTail {
		t.Fatalf("round-trip mismatch: got %+v, want %+v", got, want)
	}

	// Failed auto_repair stays visible regardless of clean flag until cleared manually.
	for _, row := range []*vdSnapContainer{
		{Clean: &cleanFalse},
		{Clean: &cleanTrue},
		{Clean: nil},
	} {
		if f := vdFilterRecovery(row, got); f == nil || f.Kind != vdRecoveryKindAutoRepair || f.ReportTail != want.ReportTail {
			t.Fatalf("failed auto_repair filtered unexpectedly for clean=%v: %+v", row.Clean, f)
		}
	}

	// Recovered auto_repair stays visible until cleared/superseded.
	okRec := &vdSnapRecovery{Kind: vdRecoveryKindAutoRepair, State: vdRecoveryStateRecovered, Check: vdRecoveryCheckClean}
	for _, row := range []*vdSnapContainer{
		{Clean: &cleanFalse},
		{Clean: &cleanTrue},
	} {
		if f := vdFilterRecovery(row, okRec); f == nil || f.State != vdRecoveryStateRecovered {
			t.Fatalf("recovered auto_repair filtered unexpectedly for clean=%v: %+v", row.Clean, f)
		}
	}

	// ReportTail is omitted in JSON when empty (backward-compatible).
	emptyTailJSON, err := json.Marshal(vdSnapRecovery{Kind: vdRecoveryKindAutoRepair, State: vdRecoveryStateRecovered})
	if err != nil {
		t.Fatal(err)
	}
	if strings.Contains(string(emptyTailJSON), "report_tail") {
		t.Fatalf("expected report_tail omitted when empty, got: %s", emptyTailJSON)
	}

	// End-to-end serialization through `vd status json`.
	p := filepath.Join(dir, "autorepair.fdd")
	vdTestContainer(t, p, 1<<20, vdisk.ProfilePlain, "")
	c, err := vdisk.Open(context.Background(), p, fdsec.Credential{}, vdisk.OpenWrite)
	if err != nil {
		t.Fatal(err)
	}
	if err := c.Abandon(); err != nil {
		t.Fatal(err)
	}
	info, err := vdisk.Inspect(p)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := vdTestRun(t, false, "add", p, "as", "autorepair"); err != nil {
		t.Fatal(err)
	}
	if err := vdWriteRecovery(info.ContainerID, want); err != nil {
		t.Fatal(err)
	}
	oldPartFn := vdSnapPartFn
	oldTasks := vdSnapshotTasks
	oldTransport := vdSnapshotTransport
	oldShare := vdShareProbe
	defer func() {
		vdSnapPartFn = oldPartFn
		vdSnapshotTasks = oldTasks
		vdSnapshotTransport = oldTransport
		vdShareProbe = oldShare
	}()
	vdSnapshotTasks = func() map[string]bool { return map[string]bool{} }
	vdSnapshotTransport = func() vdSnapTransport { return vdSnapTransport{Ready: true, InitiatorService: "running"} }
	vdShareProbe = func(time.Duration) vdShareLiveResult { return vdShareLiveResult{Err: errors.New("unavailable")} }

	out, err := vdTestRun(t, false, "status", "json")
	if err != nil {
		t.Fatal(err)
	}
	var snap struct {
		Disks []struct {
			Name     string          `json:"name"`
			Recovery *vdSnapRecovery `json:"recovery"`
		} `json:"disks"`
	}
	if err := json.Unmarshal([]byte(out), &snap); err != nil {
		t.Fatal(err)
	}
	if len(snap.Disks) != 1 || snap.Disks[0].Recovery == nil {
		t.Fatalf("expected auto_repair recovery in snapshot, got: %s", out)
	}
	rec := snap.Disks[0].Recovery
	if rec.Kind != vdRecoveryKindAutoRepair || rec.State != vdRecoveryStateFailed || rec.ReportTail != want.ReportTail {
		t.Fatalf("unexpected snapshot recovery: %+v", rec)
	}

	// Clearing removes the record (simulating a successful manual repair).
	vdClearRecovery(info.ContainerID)
	if _, ok := vdReadRecovery(info.ContainerID); ok {
		t.Fatal("vdReadRecovery still ok after vdClearRecovery")
	}
}
