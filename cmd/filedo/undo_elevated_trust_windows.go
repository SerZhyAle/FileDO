//go:build windows

package main

import (
	"crypto/sha256"
	"encoding/hex"
	"encoding/xml"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"sort"
	"strings"
	"time"

	"filedo/fsx"

	"golang.org/x/sys/windows"
	"golang.org/x/sys/windows/registry"
)

// Elevated undo trust (FILEDO-1677).
//
// Undo journals live in %LOCALAPPDATA%\FileDO\state\undo, which any process
// running as the user can rewrite. When undo or crash recovery runs elevated:
//   - Scheduled-task entries whose XML asks for high rights, another account,
//     a group, a non-interactive logon, or a protected folder (or cannot be
//     parsed) are refused unless an elevated FileDO run recorded the exact
//     operation, path, run ID, sequence number, and XML under HKLM.
//   - Mutated paths, link paths, recycle entries, and staged partial files are
//     checked against protected folders and FileDO runtime files. A protected
//     path passes only when an elevated run is proven to have written that
//     journal line (undo_elevated_run_record_windows.go).
//
// Task trust records are single-use and consumed only after the scheduler
// mutation succeeds.

const (
	elevatedUndoTasksRegKey     = `Software\FileDO\ElevatedUndoTasks`
	elevatedUndoTaskValuePrefix = "v1-"
	maxElevatedUndoTaskRecords  = 256
	elevatedUndoTaskMaxAge      = 90 * 24 * time.Hour
)

// Process, identity, and trust-store hooks (overridable in unit tests).
var (
	undoProcessElevated = func() bool {
		return windows.GetCurrentProcessToken().IsElevated()
	}
	undoCurrentUserSID = func() (string, error) {
		u, err := windows.GetCurrentProcessToken().GetTokenUser()
		if err != nil {
			return "", err
		}
		return u.User.Sid.String(), nil
	}
	undoLookupAccountSID = func(name string) (string, error) {
		sid, _, _, err := windows.LookupSID("", name)
		if err != nil {
			return "", err
		}
		return sid.String(), nil
	}
	elevatedTaskTrust elevatedTaskTrustStore = hklmTaskTrustStore{}
)

type elevatedTaskTrustStore interface {
	Record(fingerprint, meta string) error
	Has(fingerprint string) (bool, error)
	Consume(fingerprint string) error
}

// hklmTrustKey is a key of HKLM that holds trust records: every process may
// read it and only an elevated one may write it.
type hklmTrustKey string

func (path hklmTrustKey) Write(name, meta string) error {
	k, _, err := registry.CreateKey(registry.LOCAL_MACHINE, string(path),
		registry.SET_VALUE|registry.QUERY_VALUE|registry.WOW64_64KEY)
	if err != nil {
		return err
	}
	defer k.Close()
	pruneElevatedTaskTrustKey(k, time.Now().UTC())
	return k.SetStringValue(name, meta)
}

func (path hklmTrustKey) Read(name string) (string, bool, error) {
	k, err := registry.OpenKey(registry.LOCAL_MACHINE, string(path),
		registry.QUERY_VALUE|registry.WOW64_64KEY)
	if err != nil {
		if errors.Is(err, registry.ErrNotExist) {
			return "", false, nil
		}
		return "", false, err
	}
	defer k.Close()
	meta, _, err := k.GetStringValue(name)
	if err != nil {
		if errors.Is(err, registry.ErrNotExist) {
			return "", false, nil
		}
		return "", false, err
	}
	return meta, true, nil
}

func (path hklmTrustKey) Delete(name string) error {
	k, err := registry.OpenKey(registry.LOCAL_MACHINE, string(path),
		registry.SET_VALUE|registry.WOW64_64KEY)
	if err != nil {
		if errors.Is(err, registry.ErrNotExist) {
			return nil
		}
		return err
	}
	defer k.Close()
	err = k.DeleteValue(name)
	if errors.Is(err, registry.ErrNotExist) {
		return nil
	}
	return err
}

type hklmTaskTrustStore struct{}

func (hklmTaskTrustStore) Record(fingerprint, meta string) error {
	return hklmTrustKey(elevatedUndoTasksRegKey).Write(elevatedUndoTaskValuePrefix+fingerprint, meta)
}

func (hklmTaskTrustStore) Has(fingerprint string) (bool, error) {
	_, ok, err := hklmTrustKey(elevatedUndoTasksRegKey).Read(elevatedUndoTaskValuePrefix + fingerprint)
	return ok, err
}

func (hklmTaskTrustStore) Consume(fingerprint string) error {
	return hklmTrustKey(elevatedUndoTasksRegKey).Delete(elevatedUndoTaskValuePrefix + fingerprint)
}

func parseElevatedTaskRecordTime(meta string) time.Time {
	for _, part := range strings.Split(meta, ";") {
		if val, ok := strings.CutPrefix(part, "at="); ok {
			if t, err := time.Parse(time.RFC3339, val); err == nil {
				return t
			}
		}
	}
	return time.Time{}
}

func pruneElevatedTaskTrustKey(k registry.Key, now time.Time) {
	names, err := k.ReadValueNames(-1)
	if err != nil {
		return
	}
	type item struct {
		name string
		at   time.Time
	}
	var kept []item
	cutoff := now.Add(-elevatedUndoTaskMaxAge)
	for _, name := range names {
		if !strings.HasPrefix(name, elevatedUndoTaskValuePrefix) {
			continue
		}
		val, _, verr := k.GetStringValue(name)
		if verr != nil {
			continue
		}
		at := parseElevatedTaskRecordTime(val)
		if !at.IsZero() && at.Before(cutoff) {
			_ = k.DeleteValue(name)
			continue
		}
		kept = append(kept, item{name: name, at: at})
	}
	if len(kept) < maxElevatedUndoTaskRecords {
		return
	}
	sort.Slice(kept, func(i, j int) bool {
		if kept[i].at.Equal(kept[j].at) {
			return kept[i].name < kept[j].name
		}
		return kept[i].at.Before(kept[j].at)
	})
	excess := len(kept) - maxElevatedUndoTaskRecords + 1
	for i := 0; i < excess && i < len(kept); i++ {
		_ = k.DeleteValue(kept[i].name)
	}
}

func elevatedUndoTaskFingerprint(runID int64, seq int, op, src, taskXML, newTaskXML string) string {
	normSrc := strings.ToLower(strings.TrimPrefix(strings.TrimSpace(src), `\`))
	canonical := fmt.Sprintf("v1\x00%d\x00%d\x00%d:%s\x00%d:%s\x00%d:%s\x00%d:%s",
		runID, seq,
		len(op), op,
		len(normSrc), normSrc,
		len(taskXML), taskXML,
		len(newTaskXML), newTaskXML,
	)
	sum := sha256.Sum256([]byte(canonical))
	return hex.EncodeToString(sum[:])
}

func recordElevatedTaskUndo(runID int64, seq int, op, src, taskXML, newTaskXML string) (string, error) {
	if !undoProcessElevated() {
		return "", nil
	}
	fp := elevatedUndoTaskFingerprint(runID, seq, op, src, taskXML, newTaskXML)
	meta := fmt.Sprintf("run=%d;seq=%d;op=%s;at=%s", runID, seq, op, time.Now().UTC().Format(time.RFC3339))
	if err := elevatedTaskTrust.Record(fp, meta); err != nil {
		return "", err
	}
	return fp, nil
}

func consumeElevatedTaskUndo(fp string) {
	if fp == "" || !undoProcessElevated() {
		return
	}
	_ = elevatedTaskTrust.Consume(fp)
}

func elevatedTaskPathProtected(taskPath string) bool {
	rel, err := parseTaskName(taskPath)
	if err != nil {
		return true
	}
	parts := strings.Split(rel, `\`)
	if len(parts) > 1 {
		top := strings.TrimRight(parts[0], " .")
		if strings.EqualFold(top, "Microsoft") || strings.EqualFold(top, "FileDO") {
			return true
		}
	}
	return false
}

func taskXMLRequiresElevatedTrust(taskPath, definition string) (bool, string) {
	if elevatedTaskPathProtected(taskPath) {
		return true, fmt.Sprintf("task path %q is protected", taskPath)
	}
	var doc struct {
		Principals []struct {
			RunLevel  string `xml:"RunLevel"`
			LogonType string `xml:"LogonType"`
			UserID    string `xml:"UserId"`
			GroupID   string `xml:"GroupId"`
		} `xml:"Principals>Principal"`
	}
	if err := xml.Unmarshal([]byte(trimXMLDeclaration(definition)), &doc); err != nil {
		return true, "task XML cannot be parsed"
	}
	if len(doc.Principals) == 0 {
		return true, "task XML declares no principal"
	}
	currentSID, err := undoCurrentUserSID()
	if err != nil || strings.TrimSpace(currentSID) == "" {
		return true, "the current user SID cannot be determined"
	}
	for _, p := range doc.Principals {
		runLevel := strings.TrimSpace(p.RunLevel)
		if runLevel != "" && !strings.EqualFold(runLevel, "LeastPrivilege") {
			return true, fmt.Sprintf("task requests RunLevel %q", runLevel)
		}
		if groupID := strings.TrimSpace(p.GroupID); groupID != "" {
			return true, fmt.Sprintf("task runs for group %q", groupID)
		}
		logonType := strings.TrimSpace(p.LogonType)
		if logonType != "" && !strings.EqualFold(logonType, "InteractiveToken") {
			return true, fmt.Sprintf("task requests LogonType %q", logonType)
		}
		userID := strings.TrimSpace(p.UserID)
		if userID == "" {
			return true, "task XML declares no UserId"
		}
		var resolvedSID string
		if sid, serr := windows.StringToSid(userID); serr == nil {
			resolvedSID = sid.String()
		} else if looked, lerr := undoLookupAccountSID(userID); lerr == nil {
			resolvedSID = looked
		} else {
			return true, fmt.Sprintf("task account %q cannot be resolved", userID)
		}
		if !strings.EqualFold(resolvedSID, currentSID) {
			return true, fmt.Sprintf("task runs as another account (%s)", userID)
		}
	}
	return false, ""
}

func checkElevatedTaskUndoTrust(runID int64, e *undoEntryState) (fingerprint string, reason string) {
	if !undoProcessElevated() {
		return "", ""
	}
	needs, why := taskXMLRequiresElevatedTrust(e.Src, e.TaskXML)
	if !needs && e.Op == undoOpReplaceTask && e.NewTaskXML != "" {
		needs, why = taskXMLRequiresElevatedTrust(e.Src, e.NewTaskXML)
	}
	if !needs {
		return "", ""
	}
	fp := elevatedUndoTaskFingerprint(runID, e.Seq, e.Op, e.Src, e.TaskXML, e.NewTaskXML)
	ok, err := elevatedTaskTrust.Has(fp)
	if err != nil {
		return "", fmt.Sprintf("refused in elevated undo: cannot verify elevated task record (%v)", err)
	}
	if !ok {
		return "", fmt.Sprintf("refused in elevated undo: %s and was not recorded by an elevated FileDO run", why)
	}
	return fp, ""
}

func checkElevatedUndoPath(protection *wipeProtection, p string) error {
	if strings.TrimSpace(p) == "" {
		return nil
	}
	if err := protection.checkUndoProtectedPath(p); err != nil {
		return err
	}
	return checkInstallFile(p, true)
}

func checkElevatedUndoLinkPath(protection *wipeProtection, p string) error {
	if strings.TrimSpace(p) == "" {
		return nil
	}
	if r := wipeRootBySpelling(p); r != "" {
		return protectedTargetError(p, r)
	}
	if err := checkInstallFile(p, false); err != nil {
		return err
	}
	if r := protection.protectedLink(p, linkCanonicalPath(p)); r != "" {
		return protectedTargetError(p, r)
	}
	parent := filepath.Dir(p)
	parentRes, found, err := fsx.ResolveIdentity(parent)
	if err != nil {
		return protectedTargetError(p, fmt.Sprintf("cannot verify parent folder (%v)", err))
	}
	if r := protection.insideProtected(parentRes, found); r != "" {
		return protectedTargetError(p, r)
	}
	return nil
}

func isValidUndoPartialForEntry(e *undoEntryState, partial string) bool {
	if partial == "" || !fsx.IsPartialName(filepath.Base(partial)) {
		return false
	}
	if e != nil && strings.TrimSpace(e.Dst) != "" {
		return strings.EqualFold(filepath.Clean(filepath.Dir(partial)), filepath.Clean(filepath.Dir(e.Dst)))
	}
	return true
}

func removeSafeUndoPartial(e *undoEntryState) {
	partial := entryPartialPath(e)
	if !isValidUndoPartialForEntry(e, partial) {
		return
	}
	info, err := os.Lstat(partial)
	if err != nil || info.IsDir() || isInspectReparseLink(partial, info) {
		return
	}
	_ = os.Remove(partial)
}

func checkElevatedRecyclePaths(protection *wipeProtection, dataPath, infoPath string) (string, string) {
	if dataPath == "" && infoPath == "" {
		return "", ""
	}
	if dataPath != "" {
		if err := checkElevatedUndoPath(protection, dataPath); err != nil {
			return dataPath, "refused in elevated undo: " + err.Error()
		}
		if !strings.HasPrefix(strings.ToLower(filepath.Base(dataPath)), "$r") {
			return dataPath, "refused in elevated undo: recycle data path does not name a $R item"
		}
	}
	if infoPath != "" {
		if err := checkElevatedUndoPath(protection, infoPath); err != nil {
			return infoPath, "refused in elevated undo: " + err.Error()
		}
		if !strings.HasPrefix(strings.ToLower(filepath.Base(infoPath)), "$i") {
			return infoPath, "refused in elevated undo: recycle metadata path does not name a $I item"
		}
		if dataPath != "" && !strings.EqualFold(filepath.Clean(filepath.Dir(infoPath)), filepath.Clean(filepath.Dir(dataPath))) {
			return infoPath, "refused in elevated undo: recycle metadata path is not in the same folder as the data path"
		}
	}
	if _, isReal := undoRecycle.(windowsRecycleBackend); isReal {
		for _, p := range []string{dataPath, infoPath} {
			if p == "" {
				continue
			}
			clean := filepath.Clean(p)
			dir := filepath.Dir(clean)
			if !strings.EqualFold(filepath.Base(filepath.Dir(dir)), "$Recycle.Bin") {
				return p, "refused in elevated undo: recycle path is outside $Recycle.Bin"
			}
			if hasReparsePoint(dir) {
				return p, "refused in elevated undo: recycle folder is a reparse point"
			}
		}
	}
	return "", ""
}

func checkElevatedUndoPartialField(protection *wipeProtection, e *undoEntryState, recorded func(string) bool) (string, string) {
	if e.PartialPath != "" && !isValidUndoPartialForEntry(e, e.PartialPath) {
		return e.PartialPath, "refused in elevated undo: partial path is invalid for this destination"
	}
	partial := entryPartialPath(e)
	if partial != "" {
		if err := checkElevatedUndoPath(protection, partial); err != nil && !recorded(partial) {
			return partial, "refused in elevated undo: " + err.Error()
		}
	}
	return "", ""
}

func checkElevatedUndoEntryPaths(protection *wipeProtection, e *undoEntryState) (badPath, reason string) {
	if e == nil {
		return "", ""
	}
	// What an elevated run wrote itself may name a protected place.
	recorded := func(p string) bool {
		return e.elevatedRecorded && inElevatedRecordScope(elevatedRecordScope(), p)
	}
	checkPath := func(p string) bool {
		if err := checkElevatedUndoPath(protection, p); err != nil && !recorded(p) {
			badPath = p
			reason = "refused in elevated undo: " + err.Error()
			return false
		}
		return true
	}
	checkLink := func(p string) bool {
		if err := checkElevatedUndoLinkPath(protection, p); err != nil && !recorded(p) {
			badPath = p
			reason = "refused in elevated undo: " + err.Error()
			return false
		}
		return true
	}
	checkRecycle := func(dataPath, infoPath string) bool {
		if bp, why := checkElevatedRecyclePaths(protection, dataPath, infoPath); why != "" {
			badPath, reason = bp, why
			return false
		}
		return true
	}
	checkPartial := func() bool {
		if bp, why := checkElevatedUndoPartialField(protection, e, recorded); why != "" {
			badPath, reason = bp, why
			return false
		}
		return true
	}

	switch e.Op {
	case undoOpDelete, undoOpDeleteDir:
		if !checkPath(e.Src) || !checkRecycle(e.RecycleData, e.RecycleInfo) {
			return badPath, reason
		}
	case undoOpReplace:
		if !checkPath(e.Dst) || !checkRecycle(e.RecycleData, e.RecycleInfo) || !checkPartial() {
			return badPath, reason
		}
	case undoOpCreate:
		if !checkPath(e.Dst) || !checkPartial() {
			return badPath, reason
		}
	case undoOpCreateDir, undoOpSetMeta, undoOpUnblock:
		if !checkPath(e.Dst) {
			return badPath, reason
		}
	case undoOpRemoveDir:
		if !checkPath(e.Src) {
			return badPath, reason
		}
	case undoOpMove:
		if !checkPath(e.Src) || !checkPath(e.Dst) {
			return badPath, reason
		}
	case undoOpMoveReplace:
		if !checkPath(e.Src) || !checkPath(e.Dst) || !checkRecycle(e.DstRecycleData, e.DstRecycleInfo) {
			return badPath, reason
		}
	case undoOpMoveCross:
		if !checkPath(e.Src) || !checkPath(e.Dst) ||
			!checkRecycle(e.RecycleData, e.RecycleInfo) ||
			!checkRecycle(e.DstRecycleData, e.DstRecycleInfo) ||
			!checkPartial() {
			return badPath, reason
		}
	case undoOpCreateLink:
		if !checkLink(e.Dst) {
			return badPath, reason
		}
	case undoOpDeleteLink:
		if !checkLink(e.Src) {
			return badPath, reason
		}
	case undoOpDeleteTask, undoOpCreateTask, undoOpReplaceTask, undoOpChildRun:
		return "", ""
	}
	return "", ""
}

func checkElevatedReconcileEntry(protection *wipeProtection, e *undoEntryState) (badPath, reason string) {
	if badPath, reason := checkElevatedUndoEntryPaths(protection, e); reason != "" {
		return badPath, reason
	}
	if e == nil {
		return "", ""
	}
	switch e.Op {
	case undoOpReplace, undoOpCreate, undoOpMoveCross:
		partial := entryPartialPath(e)
		if partial == "" {
			return "", ""
		}
		info, err := os.Lstat(partial)
		if err != nil {
			return "", ""
		}
		if info.IsDir() || isInspectReparseLink(partial, info) {
			return partial, "refused in elevated recovery: partial path is a folder or reparse point"
		}
	}
	return "", ""
}
