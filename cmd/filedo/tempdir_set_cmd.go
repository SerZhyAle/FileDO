//go:build windows

package main

import (
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"strings"
	"unsafe"

	"filedo/fsx"
	"filedo/statedir"
	"filedo/sysfolders"

	"golang.org/x/sys/windows"
	"golang.org/x/sys/windows/registry"
)

// Moving the user's TEMP and putting it back (FILEDO-1297):
//
//	filedo tempdir set <folder> [--yes] [--dry-run] [--json]
//	filedo tempdir restore [--yes] [--dry-run] [--json]
//
// Only HKCU\Environment TEMP and TMP are written: no machine value, no
// elevation, no file of the old folder moved or deleted. --yes skips the
// prompt and nothing else.

const (
	tempSavedName = "tempdir_saved.json"
	tempDefault   = `%USERPROFILE%\AppData\Local\Temp`
	tempNote      = "Programs already running keep the old folder until they are restarted, or until you sign out."
)

type tempSaved struct {
	Present bool   `json:"present"`
	Type    string `json:"type,omitempty"`
	Raw     string `json:"raw,omitempty"`
}

type tempSavedRecord struct {
	SchemaVersion int                  `json:"schemaVersion"`
	Values        map[string]tempSaved `json:"values"`
}

// tempDriveFacts is what decides whether a volume may hold TEMP.
type tempDriveFacts struct {
	DriveType  uint32
	FileSystem string
	Bus        uint32
	Removable  bool
	Subst      bool
}

// Test seams: no test writes the real registry or an access list.
var (
	tempRegWriteFn   = writeTempRegistry
	tempDriveFactsFn = readTempDriveFacts
	tempOwnerOKFn    = tempOwnerTrusted
	tempACLFn        = setPrivateACL
	tempBroadcastFn  = broadcastEnvironment
)

func writeTempRegistry(name string, v tempSaved) error {
	k, _, err := registry.CreateKey(registry.CURRENT_USER, `Environment`, registry.SET_VALUE)
	if err != nil {
		return err
	}
	defer k.Close()
	if !v.Present {
		if err := k.DeleteValue(name); err != nil && !errors.Is(err, registry.ErrNotExist) {
			return err
		}
		return nil
	}
	if v.Type == "REG_SZ" {
		return k.SetStringValue(name, v.Raw)
	}
	return k.SetExpandStringValue(name, v.Raw)
}

func readTempDriveFacts(path string) (tempDriveFacts, error) {
	var f tempDriveFacts
	if len(path) >= 2 && path[1] == ':' && querySubstTarget(path[:2]) != "" {
		f.Subst = true
		return f, nil
	}
	resolved, err := resolvedPath(path)
	if err != nil {
		return f, err
	}
	root, err := fsx.VolumePathName(resolved)
	if err != nil {
		return f, err
	}
	root = ensureSep(root)
	rootPtr, err := windows.UTF16PtrFromString(root)
	if err != nil {
		return f, err
	}
	// The type first: asking a network drive for more can take long.
	if f.DriveType = windows.GetDriveType(rootPtr); f.DriveType != windows.DRIVE_FIXED {
		return f, nil
	}
	var fsName [windows.MAX_PATH + 1]uint16
	if err := windows.GetVolumeInformation(rootPtr, nil, 0, nil, nil, nil, &fsName[0], uint32(len(fsName))); err != nil {
		return f, err
	}
	f.FileSystem = windows.UTF16ToString(fsName[:])
	var guid [64]uint16
	if err := windows.GetVolumeNameForVolumeMountPoint(rootPtr, &guid[0], uint32(len(guid))); err != nil {
		return f, err
	}
	h, err := vdOpen0(strings.TrimSuffix(windows.UTF16ToString(guid[:]), `\`))
	if err != nil {
		return f, err
	}
	defer windows.CloseHandle(h)
	desc, err := vdStorageProperty(h, storagePropertyDeviceProperty, 4096)
	if err != nil {
		return f, err
	}
	if len(desc) < 32 {
		return f, errors.New("short device descriptor")
	}
	f.Removable, f.Bus = desc[10] != 0, le32(desc, 28)
	return f, nil
}

// refusal says why the volume may not hold TEMP, "" when it may. Only buses
// inside the computer pass, so a virtual disk or a driver-made RAM disk does not.
func (f tempDriveFacts) refusal() string {
	switch {
	case f.Subst:
		return "a subst drive is a folder, not a drive"
	case f.DriveType == windows.DRIVE_REMOTE:
		return "it is on a network drive"
	case f.DriveType == windows.DRIVE_REMOVABLE || f.Removable:
		return "it is on a removable drive"
	case f.DriveType == windows.DRIVE_CDROM:
		return "it is on an optical drive"
	case f.DriveType == windows.DRIVE_RAMDISK:
		return "it is on a RAM disk"
	case f.DriveType != windows.DRIVE_FIXED:
		return "it is not on a fixed local drive"
	case !strings.EqualFold(f.FileSystem, "NTFS") && !strings.EqualFold(f.FileSystem, "ReFS"):
		return "its drive is not NTFS or ReFS"
	}
	switch f.Bus {
	// SCSI, ATAPI, ATA, RAID, SAS, SATA, Storage Spaces, NVMe, SCM, UFS
	case 1, 2, 3, 8, 10, 11, 16, 17, 18, 19:
		return ""
	}
	return "its drive is not an internal disk (USB, virtual disk or RAM disk)"
}

// tempOwnerTrusted: the owner of a folder may rewrite its access list, so an
// existing folder must belong to this user, SYSTEM or Administrators.
func tempOwnerTrusted(path string) (bool, error) {
	sd, err := windows.GetNamedSecurityInfo(path, windows.SE_FILE_OBJECT, windows.OWNER_SECURITY_INFORMATION)
	if err != nil {
		return false, err
	}
	owner, _, err := sd.Owner()
	if err != nil {
		return false, err
	}
	me, err := windows.GetCurrentProcessToken().GetTokenUser()
	if err != nil {
		return false, err
	}
	return owner.Equals(me.User.Sid) || owner.IsWellKnown(windows.WinLocalSystemSid) ||
		owner.IsWellKnown(windows.WinBuiltinAdministratorsSid), nil
}

// setPrivateACL leaves the user, SYSTEM and Administrators; inheritance off.
func setPrivateACL(path string) error {
	me, err := windows.GetCurrentProcessToken().GetTokenUser()
	if err != nil {
		return err
	}
	sd, err := windows.SecurityDescriptorFromString("D:P(A;OICI;FA;;;" + me.User.Sid.String() + ")(A;OICI;FA;;;SY)(A;OICI;FA;;;BA)")
	if err != nil {
		return err
	}
	dacl, _, err := sd.DACL()
	if err != nil {
		return err
	}
	return windows.SetNamedSecurityInfo(path, windows.SE_FILE_OBJECT,
		windows.DACL_SECURITY_INFORMATION|windows.PROTECTED_DACL_SECURITY_INFORMATION, nil, nil, dacl, nil)
}

var procSendMessageTimeout = windows.NewLazySystemDLL("user32.dll").NewProc("SendMessageTimeoutW")

func broadcastEnvironment() {
	const hwndBroadcast, wmSettingChange, abortIfHung = 0xFFFF, 0x001A, 0x0002
	name, _ := windows.UTF16PtrFromString("Environment")
	var result uintptr
	procSendMessageTimeout.Call(hwndBroadcast, wmSettingChange, 0, uintptr(unsafe.Pointer(name)), abortIfHung, 2000, uintptr(unsafe.Pointer(&result)))
}

func tempArgError(format string, args ...interface{}) error {
	return linkRefusal(10, reasonBadArgument, format, args...)
}

func tempFolderEmpty(path string) (bool, error) {
	d, err := os.Open(path)
	if err != nil {
		return false, err
	}
	defer d.Close()
	if _, err := d.Readdirnames(1); err != io.EOF {
		return false, err
	}
	return true, nil
}

// checkTempTarget runs every guard and writes nothing. It returns the absolute
// path and whether the folder is there already.
func checkTempTarget(raw string) (string, bool, error) {
	if strings.ContainsAny(raw, `%;`) {
		return "", false, tempArgError("a TEMP folder path cannot contain %% or ;: %q", raw)
	}
	protected := func(path, why string) (string, bool, error) {
		return "", false, protectedTargetError(path, why)
	}
	if strings.HasPrefix(filepath.ToSlash(raw), "//") {
		return protected(raw, "a network or device path cannot hold TEMP")
	}
	if wipeRootBySpelling(raw) != "" {
		return protected(raw, "a drive root cannot be TEMP")
	}
	path, err := filepath.Abs(raw)
	if err != nil {
		return "", false, tempArgError("not a folder path: %q: %v", raw, err)
	}
	if strings.ContainsAny(path, `%;`) {
		return "", false, tempArgError("a TEMP folder path cannot contain %% or ;: %q", path)
	}
	if wipeRootBySpelling(path) != "" {
		return protected(path, "a drive root cannot be TEMP")
	}
	facts, err := tempDriveFactsFn(path)
	if err != nil {
		return protected(path, "the drive cannot be verified: "+err.Error())
	}
	if why := facts.refusal(); why != "" {
		return protected(path, why)
	}

	// The guards below compare where the path really leads.
	real, err := resolvedPath(path)
	if err != nil {
		return "", false, preRunError(fmt.Errorf("cannot resolve %q: %w", path, err))
	}
	if root, verr := fsx.VolumePathName(real); verr == nil && strings.EqualFold(ensureSep(real), ensureSep(root)) {
		return protected(path, "a drive root cannot be TEMP")
	}
	state, err := statedir.Dir()
	if err != nil {
		return "", false, preRunError(fmt.Errorf("cannot locate FileDO's state folder: %w", err))
	}
	type guardedDir struct{ dir, why string }
	var guarded []guardedDir
	seenGuarded := make(map[string]struct{}, 8)
	addGuarded := func(dir, why string) {
		dir = strings.TrimSpace(dir)
		if dir == "" {
			return
		}
		clean := filepath.Clean(dir)
		key := strings.ToLower(clean)
		if _, dup := seenGuarded[key]; dup {
			return
		}
		seenGuarded[key] = struct{}{}
		guarded = append(guarded, guardedDir{dir: clean, why: why})
	}
	for _, winDir := range sysfolders.WindowsDirs() {
		addGuarded(winDir, "it is inside the Windows folder")
	}
	for _, pf := range sysfolders.ProgramFilesDirs() {
		addGuarded(pf, "it is inside Program Files")
	}
	addGuarded(state, "it is inside FileDO's data folder")
	for _, local := range sysfolders.LocalAppDataDirs() {
		addGuarded(filepath.Join(local, "FileDO"), "it is inside FileDO's data folder")
	}
	for _, g := range guarded {
		inside, err := pathWithin(real, g.dir)
		if err != nil {
			return protected(path, "cannot compare it with a protected folder: "+err.Error())
		}
		if inside {
			return protected(path, g.why)
		}
	}

	info, err := os.Lstat(path)
	if errors.Is(err, os.ErrNotExist) {
		return path, false, nil
	}
	if err != nil {
		return "", false, preRunError(err)
	}
	if hasReparsePoint(path) {
		return protected(path, "it is a junction, link or mount point")
	}
	if !info.IsDir() {
		return "", false, tempArgError("%q is a file, not a folder", path)
	}
	ok, err := tempOwnerOKFn(path)
	if err != nil {
		return protected(path, "its owner cannot be read: "+err.Error())
	}
	if !ok {
		return protected(path, "another account owns this folder")
	}
	empty, err := tempFolderEmpty(path)
	if err != nil {
		return "", false, preRunError(err)
	}
	if !empty {
		return "", false, tempArgError("%q is not empty; TEMP needs an empty or new folder", path)
	}
	return path, true, nil
}

// currentTempValues reads the stored user values as they are, types included.
func currentTempValues() (map[string]tempSaved, error) {
	out := map[string]tempSaved{}
	for _, name := range tempVarNames {
		v, err := readTempValue(false, name)
		if err != nil {
			return nil, preRunError(fmt.Errorf("the user %s value cannot be read, nothing was changed: %w", name, err))
		}
		out[name] = tempSaved{Present: v.Present, Type: v.Type, Raw: v.Raw}
	}
	return out, nil
}

// loadTempSaved returns nil, nil when there is no record. A record that cannot
// be read stops the run: it holds the only copy of the originals.
func loadTempSaved() (*tempSavedRecord, string, error) {
	path, err := statedir.Path(tempSavedName)
	if err != nil {
		return nil, "", preRunError(err)
	}
	data, err := os.ReadFile(path)
	if errors.Is(err, os.ErrNotExist) {
		return nil, path, nil
	}
	if err != nil {
		return nil, path, preRunError(err)
	}
	var rec tempSavedRecord
	err = json.Unmarshal(data, &rec)
	if err == nil && rec.SchemaVersion != 1 {
		err = fmt.Errorf("unknown schema version %d", rec.SchemaVersion)
	}
	for _, name := range tempVarNames {
		if _, ok := rec.Values[name]; err == nil && !ok {
			err = fmt.Errorf("no %s entry", name)
		}
	}
	if err != nil {
		return nil, path, preRunError(fmt.Errorf("the saved TEMP record %s cannot be used, nothing was changed: %w", path, err))
	}
	return &rec, path, nil
}

func writeTempValues(values map[string]tempSaved) error {
	// Told even after a failure: one value may already be new.
	defer tempBroadcastFn()
	for _, name := range tempVarNames {
		if err := tempRegWriteFn(name, values[name]); err != nil {
			return fmt.Errorf("cannot write the user %s value (`filedo tempdir restore` puts the old ones back): %w", name, err)
		}
	}
	return nil
}

func tempPlanLines(values map[string]tempSaved) string {
	var b strings.Builder
	for _, name := range tempVarNames {
		if v := values[name]; v.Present {
			fmt.Fprintf(&b, "  user %-4s -> %s (%s)\n", name, v.Raw, v.Type)
		} else {
			fmt.Fprintf(&b, "  user %-4s -> removed (it was not set)\n", name)
		}
	}
	return b.String()
}

// handleTempdirWrite runs `tempdir set` and `tempdir restore`.
func handleTempdirWrite(action string, args []string, hl *HistoryLogger) error {
	if perr := refusePlanOutUnsupported("tempdir " + action); perr != nil {
		return perr
	}
	yes := false
	var paths []string
	for _, tok := range args {
		switch low := strings.ToLower(tok); {
		case low == "nohist" || low == "no_history":
		case low == "-y" || low == "--yes" || low == "/y" || low == "y" || low == "--force" || low == "force":
			yes = true
		case strings.HasPrefix(tok, "-"):
			return tempArgError("tempdir %s does not take %q", action, tok)
		default:
			paths = append(paths, tok)
		}
	}
	if action == "set" && (len(paths) != 1 || strings.TrimSpace(paths[0]) == "") {
		return tempArgError("usage: filedo tempdir set <folder>")
	}
	if action == "restore" && len(paths) != 0 {
		return tempArgError("usage: filedo tempdir restore")
	}

	var (
		target     string
		exists     bool
		next       map[string]tempSaved
		usedRecord bool
	)
	current, err := currentTempValues()
	if err != nil {
		return err
	}
	saved, savedPath, err := loadTempSaved()
	if err != nil {
		return err
	}
	if action == "set" {
		if target, exists, err = checkTempTarget(paths[0]); err != nil {
			return err
		}
		v := tempSaved{Present: true, Type: "REG_EXPAND_SZ", Raw: target}
		next = map[string]tempSaved{"TEMP": v, "TMP": v}
	} else if saved != nil {
		next, usedRecord = saved.Values, true
	} else {
		v := tempSaved{Present: true, Type: "REG_EXPAND_SZ", Raw: tempDefault}
		next = map[string]tempSaved{"TEMP": v, "TMP": v}
	}

	plan := tempPlanLines(next)
	switch {
	case action == "set" && !exists:
		plan += "  the folder is created, with access for you, SYSTEM and Administrators only\n"
	case action == "set":
		plan += "  access to the folder is limited to you, SYSTEM and Administrators\n"
	case !usedRecord:
		plan += "  no saved values: the Windows default is written\n"
	}
	data := map[string]interface{}{"action": action, "values": next, "previous": current, "dryRun": isDryRun()}
	if action == "set" {
		data["folder"] = target
	} else {
		data["fromSavedRecord"] = usedRecord
	}

	if isDryRun() {
		if !jsonOutputMode {
			fmt.Printf("Dry run, nothing is written:\n%s", plan)
		}
		runSetData(data)
		runSummary("tempdir " + action + ": dry run, nothing written")
		return nil
	}
	if err := confirmUndoableOp("tempdir "+action, "This changes your user TEMP and TMP:\n"+plan, yes); err != nil {
		return err
	}

	if action == "set" {
		if err := os.MkdirAll(target, 0o700); err != nil {
			return fmt.Errorf("cannot create %q: %w", target, err)
		}
		if err := tempACLFn(target); err != nil {
			return fmt.Errorf("cannot make %q private, TEMP was not changed: %w", target, err)
		}
		// Asked again now that nobody else can add a file.
		if empty, err := tempFolderEmpty(target); err != nil || !empty {
			return tempArgError("%q is not empty, TEMP was not changed", target)
		}
		if saved == nil {
			rec, err := json.MarshalIndent(tempSavedRecord{SchemaVersion: 1, Values: current}, "", "  ")
			if err == nil {
				err = statedir.WriteFileAtomic(savedPath, rec, 0o600)
			}
			if err != nil {
				return fmt.Errorf("cannot save the old values, TEMP was not changed: %w", err)
			}
		}
	}
	if err := writeTempValues(next); err != nil {
		return err
	}
	if usedRecord {
		// A kept record would be taken for the originals by the next set.
		if err := os.Remove(savedPath); err != nil {
			return fmt.Errorf("the values are restored, but the record %s cannot be removed: %w", savedPath, err)
		}
	}

	runSetData(data)
	summary := "user TEMP set to " + next["TEMP"].Raw
	switch {
	case action == "restore" && !usedRecord:
		summary = "no saved values; user TEMP set to the Windows default " + tempDefault
	case action == "restore" && !next["TEMP"].Present:
		summary = "saved values restored; user TEMP is not set"
	case action == "restore":
		summary = "saved values restored; user TEMP is " + next["TEMP"].Raw
	}
	runSummary(summary)
	if !jsonOutputMode {
		fmt.Printf("%s\n%s\nFiles in the old folder were not moved or deleted.\n", summary, tempNote)
	}
	data["note"] = tempNote
	return nil
}
