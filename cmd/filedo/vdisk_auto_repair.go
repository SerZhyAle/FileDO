package main

import (
	"bytes"
	"encoding/json"
	"fmt"
	"os"
	"strings"

	"filedo/statedir"
	"filedo/vdisk"
)

// vdAutoRepairSettingsFile is the shared auto-repair policy file in FileDO's
// state directory so CLI, GUI, and logon tasks read one source of truth
// (FDD-BEHAVIOUR section 13.A.1).
const vdAutoRepairSettingsFile = "vd-auto-repair.json"

// vdAutoRepairSupportedMinor matches vdisk's writer minor version (FDD-FORMAT
// 1.0). A container with a newer minor version is never auto-repaired.
const vdAutoRepairSupportedMinor = 0

// vdAutoRepairSettings holds the persistent automatic repair switches.
// RepairOnMount defaults to true (uses elevation the user already requested);
// RepairOnSight defaults to false (canon invariant 11: opt-in only).
type vdAutoRepairSettings struct {
	RepairOnMount bool `json:"repair_on_mount"`
	RepairOnSight bool `json:"repair_on_sight"`
}

func vdDefaultAutoRepairSettings() vdAutoRepairSettings {
	return vdAutoRepairSettings{
		RepairOnMount: true,
		RepairOnSight: false,
	}
}

func vdAutoRepairSettingsPath() (string, error) {
	return statedir.Path(vdAutoRepairSettingsFile)
}

// vdLoadAutoRepairSettings reads the shared auto-repair settings from statedir.
// A missing, unreadable, empty, non-object, or corrupt file falls back cleanly
// to defaults (repair_on_mount: true, repair_on_sight: false).
func vdLoadAutoRepairSettings() vdAutoRepairSettings {
	p, err := vdAutoRepairSettingsPath()
	if err != nil {
		return vdDefaultAutoRepairSettings()
	}
	b, err := statedir.ReadFile(p)
	if err != nil {
		return vdDefaultAutoRepairSettings()
	}
	b = bytes.TrimSpace(b)
	if len(b) == 0 || b[0] != '{' {
		return vdDefaultAutoRepairSettings()
	}
	s := vdDefaultAutoRepairSettings()
	if err := json.Unmarshal(b, &s); err != nil {
		return vdDefaultAutoRepairSettings()
	}
	return s
}

// vdSaveAutoRepairSettings writes the auto-repair settings atomically to
// statedir.
func vdSaveAutoRepairSettings(s vdAutoRepairSettings) error {
	p, err := vdAutoRepairSettingsPath()
	if err != nil {
		return err
	}
	b, err := json.MarshalIndent(s, "", "  ")
	if err != nil {
		return err
	}
	return statedir.WriteFileAtomic(p, b, os.FileMode(0o600))
}

// vdAutoRepairSkipReason is the stable reason token returned by
// vdShouldAutoRepair so callers, JSON views, and logs report why automatic
// repair ran or was skipped.
type vdAutoRepairSkipReason string

const (
	vdAutoRepairSkipNone           vdAutoRepairSkipReason = ""
	vdAutoRepairSkipSettingOff     vdAutoRepairSkipReason = "setting_off"
	vdAutoRepairSkipOptOut         vdAutoRepairSkipReason = "opt_out"
	vdAutoRepairSkipAlreadyClean   vdAutoRepairSkipReason = "already_clean"
	vdAutoRepairSkipAlreadyMounted vdAutoRepairSkipReason = "already_mounted"
	vdAutoRepairSkipHeldOpen       vdAutoRepairSkipReason = "held_open"
	vdAutoRepairSkipSealed         vdAutoRepairSkipReason = "sealed"
	vdAutoRepairSkipReadOnlyMount  vdAutoRepairSkipReason = "read_only_mount"
	vdAutoRepairSkipReadOnlyShare  vdAutoRepairSkipReason = "read_only_share"
	vdAutoRepairSkipSaveInProgress vdAutoRepairSkipReason = "save_in_progress"
	vdAutoRepairSkipPartition      vdAutoRepairSkipReason = "partition_carrier"
	vdAutoRepairSkipFileMissing    vdAutoRepairSkipReason = "file_missing"
	vdAutoRepairSkipFileDifferent  vdAutoRepairSkipReason = "file_different"
	vdAutoRepairSkipFileUnreadable vdAutoRepairSkipReason = "file_unreadable"
	vdAutoRepairSkipDamaged        vdAutoRepairSkipReason = "damaged"
	vdAutoRepairSkipNewerMinor     vdAutoRepairSkipReason = "newer_minor"
	vdAutoRepairSkipNeedsCred      vdAutoRepairSkipReason = "needs_credential"
	vdAutoRepairSkipPreviousFailed vdAutoRepairSkipReason = "previous_failed"
)

// vdAutoRepairInput describes the observed state of a container and mount
// request for the pure vdShouldAutoRepair decision function.
type vdAutoRepairInput struct {
	Settings       vdAutoRepairSettings
	OptOut         bool
	Mounted        bool
	HeldOpen       bool // open by any program, including FMS sharing service
	ReadOnlyMount  bool
	ReadOnlyShare  bool
	Carrier        string // "file" or "partition"; empty treated as "file"
	FileState      string // "", "ok", "missing", "different", "unreadable"
	Damaged        bool
	Profile        vdisk.Profile
	VersionMinor   int
	Clean          bool
	SaveInProgress bool
	Encrypted      bool
	HasCredential  bool
	LastRecovery   *vdSnapRecovery
}

// vdAutoRepairDecision is the outcome of vdShouldAutoRepair.
type vdAutoRepairDecision struct {
	Run    bool
	Reason vdAutoRepairSkipReason
	Detail string
}

// vdShouldAutoRepair enforces every exclusion of FDD-BEHAVIOUR section 13.A.4
// (and section 5 rule 1 for interrupted ram saves) before running an automatic
// file-system check prior to a writable mount.
func vdShouldAutoRepair(in vdAutoRepairInput) vdAutoRepairDecision {
	switch {
	case in.OptOut:
		return vdAutoRepairDecision{Reason: vdAutoRepairSkipOptOut, Detail: "automatic repair disabled for this call"}
	case !in.Settings.RepairOnMount:
		return vdAutoRepairDecision{Reason: vdAutoRepairSkipSettingOff, Detail: "automatic repair on mount is disabled in settings"}
	case in.ReadOnlyMount:
		return vdAutoRepairDecision{Reason: vdAutoRepairSkipReadOnlyMount, Detail: "read-only mount does not repair the volume"}
	case in.ReadOnlyShare:
		return vdAutoRepairDecision{Reason: vdAutoRepairSkipReadOnlyShare, Detail: "read-only share does not repair the volume"}
	case strings.EqualFold(in.Carrier, "partition"):
		return vdAutoRepairDecision{Reason: vdAutoRepairSkipPartition, Detail: "partition carriers are checked by Windows at mount"}
	}
	switch strings.ToLower(in.FileState) {
	case "", "ok":
	case "missing":
		return vdAutoRepairDecision{Reason: vdAutoRepairSkipFileMissing, Detail: "container file is missing"}
	case "different":
		return vdAutoRepairDecision{Reason: vdAutoRepairSkipFileDifferent, Detail: "a different container is at this path"}
	default:
		return vdAutoRepairDecision{Reason: vdAutoRepairSkipFileUnreadable, Detail: "container file could not be read"}
	}
	switch {
	case in.Damaged:
		return vdAutoRepairDecision{Reason: vdAutoRepairSkipDamaged, Detail: "container is damaged"}
	case in.VersionMinor > vdAutoRepairSupportedMinor:
		return vdAutoRepairDecision{
			Reason: vdAutoRepairSkipNewerMinor,
			Detail: fmt.Sprintf("container minor version 1.%d is newer than supported 1.%d", in.VersionMinor, vdAutoRepairSupportedMinor),
		}
	case in.Profile == vdisk.ProfileSealed:
		return vdAutoRepairDecision{Reason: vdAutoRepairSkipSealed, Detail: "sealed container is never modified"}
	case in.Mounted:
		return vdAutoRepairDecision{Reason: vdAutoRepairSkipAlreadyMounted, Detail: "container is already mounted"}
	case in.HeldOpen:
		return vdAutoRepairDecision{Reason: vdAutoRepairSkipHeldOpen, Detail: "container is held open by another program"}
	case in.SaveInProgress:
		return vdAutoRepairDecision{Reason: vdAutoRepairSkipSaveInProgress, Detail: "interrupted ram save requires user confirmation"}
	case in.Clean:
		return vdAutoRepairDecision{Reason: vdAutoRepairSkipAlreadyClean, Detail: "container was closed cleanly"}
	case in.Encrypted && !in.HasCredential:
		return vdAutoRepairDecision{Reason: vdAutoRepairSkipNeedsCred, Detail: "encrypted container has no available credential"}
	case in.LastRecovery != nil && in.LastRecovery.Kind == vdRecoveryKindAutoRepair && in.LastRecovery.State == vdRecoveryStateFailed:
		return vdAutoRepairDecision{Reason: vdAutoRepairSkipPreviousFailed, Detail: "previous automatic repair failed; run manual Repair first"}
	}
	return vdAutoRepairDecision{Run: true, Reason: vdAutoRepairSkipNone, Detail: "eligible for automatic repair"}
}
