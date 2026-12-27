//go:build windows

// Package procstop provides handle-pinned, PID-reuse-safe process stopping
// with self, Windows system, and same-user safety guards.
package procstop

import (
	"errors"
	"fmt"
	"path/filepath"
	"strings"
	"time"
	"unsafe"

	"golang.org/x/sys/windows"
)

const (
	processBasicInformationClass      = 0
	processSessionInformationClass    = 24
	processProtectionInformationClass = 61
)

var (
	// ErrInvalidRequest reports a missing PID or missing identity guard.
	ErrInvalidRequest = errors.New("procstop: invalid stop request")
	// ErrNotFound reports that the target PID does not exist.
	ErrNotFound = errors.New("procstop: process not found")
	// ErrIdentityMismatch reports that the pinned process does not match the expected name or start time.
	ErrIdentityMismatch = errors.New("procstop: process identity mismatch")
	// ErrRefusedSelf reports an attempt to stop the current process.
	ErrRefusedSelf = errors.New("procstop: refusing to stop the current process")
	// ErrRefusedSystem reports an attempt to stop a Windows system, Session 0, critical, or protected process.
	ErrRefusedSystem = errors.New("procstop: refusing to stop a Windows system or protected process")
	// ErrRefusedOtherUser reports an attempt to stop a process owned by another user or with an unreadable token.
	ErrRefusedOtherUser = errors.New("procstop: refusing to stop a process owned by another user")
)

var (
	kernel32DLL               = windows.NewLazySystemDLL("kernel32.dll")
	procIsProcessCritical     = kernel32DLL.NewProc("IsProcessCritical")
	ntdllDLL                  = windows.NewLazySystemDLL("ntdll.dll")
	ntQueryInformationProcess = ntdllDLL.NewProc("NtQueryInformationProcess")
)

var coreSystemImages = map[string]bool{
	"smss.exe":        true,
	"csrss.exe":       true,
	"wininit.exe":     true,
	"winlogon.exe":    true,
	"services.exe":    true,
	"lsass.exe":       true,
	"lsaiso.exe":      true,
	"dwm.exe":         true,
	"fontdrvhost.exe": true,
	"svchost.exe":     true,
	// Windows' own programs of a user session run as that user, so the account
	// checks let them through. conhost.exe is left out on purpose: it is a
	// child of console programs and would make their --tree stop partial.
	"explorer.exe":                true,
	"sihost.exe":                  true,
	"taskhostw.exe":               true,
	"ctfmon.exe":                  true,
	"runtimebroker.exe":           true,
	"shellexperiencehost.exe":     true,
	"startmenuexperiencehost.exe": true,
	"searchhost.exe":              true,
	"textinputhost.exe":           true,
}

type processBasicInfo struct {
	ExitStatus                   uintptr
	PebBaseAddress               uintptr
	AffinityMask                 uintptr
	BasePriority                 uintptr
	UniqueProcessID              uintptr
	InheritedFromUniqueProcessID uintptr
}

// Identity describes a process read directly from an already-open handle.
type Identity struct {
	PID             uint32  `json:"pid"`
	ParentPID       uint32  `json:"parentPid,omitempty"`
	Name            string  `json:"name"`
	Path            string  `json:"path,omitempty"`
	StartedAt       string  `json:"startedAt,omitempty"`
	CreatedUnixNano int64   `json:"createdUnixNano,omitempty"`
	SessionID       *uint32 `json:"sessionId,omitempty"`
	HasWindow       bool    `json:"hasWindow,omitempty"`
}

// CurrentUserSID returns the user SID of the current process token.
func CurrentUserSID() (*windows.SID, error) {
	proc, err := windows.GetCurrentProcess()
	if err != nil {
		return nil, err
	}
	var token windows.Token
	if err := windows.OpenProcessToken(proc, windows.TOKEN_QUERY, &token); err != nil {
		return nil, err
	}
	defer token.Close()
	user, err := token.GetTokenUser()
	if err != nil {
		return nil, err
	}
	return user.User.Sid, nil
}

// InspectHandle reads image path, basename, parent PID, creation time, session
// ID, and top-level window presence from the already-open process handle h.
// Fields that Windows refuses to disclose are left at their zero values.
func InspectHandle(pid uint32, h windows.Handle) (Identity, error) {
	id := Identity{PID: pid}
	if fullPath := queryProcessImagePath(h); fullPath != "" {
		id.Path = fullPath
		id.Name = filepath.Base(fullPath)
	}
	if ppid, ok := queryParentPID(h); ok {
		id.ParentPID = ppid
	}
	var creation, exit, kernel, user windows.Filetime
	if windows.GetProcessTimes(h, &creation, &exit, &kernel, &user) == nil {
		if creation.LowDateTime != 0 || creation.HighDateTime != 0 {
			id.CreatedUnixNano = creation.Nanoseconds()
			id.StartedAt = time.Unix(0, id.CreatedUnixNano).UTC().Format(time.RFC3339)
		}
	}
	if sid, ok := querySessionID(pid, h); ok {
		id.SessionID = &sid
	}
	id.HasWindow = len(ProcessWindows(pid)) > 0
	return id, nil
}

func queryProcessImagePath(h windows.Handle) string {
	for _, n := range []int{windows.MAX_PATH, 32768} {
		buf := make([]uint16, n)
		size := uint32(n)
		err := windows.QueryFullProcessImageName(h, 0, &buf[0], &size)
		if err == nil {
			return windows.UTF16ToString(buf[:size])
		}
		if !errors.Is(err, windows.ERROR_INSUFFICIENT_BUFFER) {
			return ""
		}
	}
	return ""
}

func queryParentPID(h windows.Handle) (uint32, bool) {
	if ntQueryInformationProcess.Find() != nil {
		return 0, false
	}
	var pbi processBasicInfo
	var retLen uint32
	status, _, _ := ntQueryInformationProcess.Call(
		uintptr(h),
		processBasicInformationClass,
		uintptr(unsafe.Pointer(&pbi)),
		unsafe.Sizeof(pbi),
		uintptr(unsafe.Pointer(&retLen)),
	)
	if uint32(status) != 0 {
		return 0, false
	}
	return uint32(pbi.InheritedFromUniqueProcessID), true
}

func querySessionID(pid uint32, h windows.Handle) (uint32, bool) {
	if ntQueryInformationProcess.Find() == nil {
		var sid uint32
		var retLen uint32
		status, _, _ := ntQueryInformationProcess.Call(
			uintptr(h),
			processSessionInformationClass,
			uintptr(unsafe.Pointer(&sid)),
			unsafe.Sizeof(sid),
			uintptr(unsafe.Pointer(&retLen)),
		)
		if uint32(status) == 0 {
			return sid, true
		}
	}
	var sid uint32
	if windows.ProcessIdToSessionId(pid, &sid) == nil {
		return sid, true
	}
	return 0, false
}

func isProcessCritical(h windows.Handle) bool {
	if procIsProcessCritical.Find() != nil {
		return false
	}
	var critical int32
	r1, _, _ := procIsProcessCritical.Call(uintptr(h), uintptr(unsafe.Pointer(&critical)))
	return r1 != 0 && critical != 0
}

func isProcessProtected(h windows.Handle) bool {
	if ntQueryInformationProcess.Find() != nil {
		return false
	}
	var prot uint8
	var retLen uint32
	status, _, _ := ntQueryInformationProcess.Call(
		uintptr(h),
		processProtectionInformationClass,
		uintptr(unsafe.Pointer(&prot)),
		unsafe.Sizeof(prot),
		uintptr(unsafe.Pointer(&retLen)),
	)
	return uint32(status) == 0 && (prot&0x07) != 0
}

func isWellKnownSystemSID(sid *windows.SID) bool {
	for _, sidType := range []windows.WELL_KNOWN_SID_TYPE{
		windows.WinLocalSystemSid,
		windows.WinLocalServiceSid,
		windows.WinNetworkServiceSid,
	} {
		sysSID, err := windows.CreateWellKnownSid(sidType)
		if err == nil && windows.EqualSid(sid, sysSID) {
			return true
		}
	}
	return false
}

// CheckSafety enforces self, PID 0/4, Session 0, critical, protected, core
// system image, well-known system SID, and same-user checks against the open
// process handle h.
func CheckSafety(pid uint32, h windows.Handle, id Identity, currentPID uint32, currentUserSID *windows.SID) error {
	if pid == currentPID {
		return fmt.Errorf("%w: PID %d", ErrRefusedSelf, pid)
	}
	if pid == 0 || pid == 4 {
		return fmt.Errorf("%w: PID %d", ErrRefusedSystem, pid)
	}
	if id.SessionID != nil && *id.SessionID == 0 {
		return fmt.Errorf("%w: PID %d runs in Session 0", ErrRefusedSystem, pid)
	}
	if h != 0 && isProcessCritical(h) {
		return fmt.Errorf("%w: PID %d is marked critical", ErrRefusedSystem, pid)
	}
	if h != 0 && isProcessProtected(h) {
		return fmt.Errorf("%w: PID %d is a protected process", ErrRefusedSystem, pid)
	}
	if id.Name != "" && coreSystemImages[strings.ToLower(id.Name)] {
		return fmt.Errorf("%w: core Windows image %s (PID %d)", ErrRefusedSystem, id.Name, pid)
	}
	if h == 0 {
		return fmt.Errorf("%w: no handle to verify token for PID %d", ErrRefusedOtherUser, pid)
	}
	var token windows.Token
	if err := windows.OpenProcessToken(h, windows.TOKEN_QUERY, &token); err != nil {
		return fmt.Errorf("%w: cannot read token for PID %d: %v", ErrRefusedOtherUser, pid, err)
	}
	defer token.Close()
	user, err := token.GetTokenUser()
	if err != nil || user == nil || user.User.Sid == nil {
		return fmt.Errorf("%w: cannot read user SID for PID %d: %v", ErrRefusedOtherUser, pid, err)
	}
	if isWellKnownSystemSID(user.User.Sid) {
		return fmt.Errorf("%w: system account owns PID %d (%s)", ErrRefusedSystem, pid, id.Name)
	}
	if currentUserSID == nil || !windows.EqualSid(user.User.Sid, currentUserSID) {
		return fmt.Errorf("%w: PID %d (%s) belongs to another user", ErrRefusedOtherUser, pid, id.Name)
	}
	return nil
}

// The identity guards a MismatchError names.
const (
	GuardName    = "name"
	GuardStarted = "started"
)

// MismatchError is an ErrIdentityMismatch that says which guard failed.
type MismatchError struct {
	Guard string
	err   error
}

func (e *MismatchError) Error() string { return e.err.Error() }

// Unwrap keeps errors.Is(err, ErrIdentityMismatch) true.
func (e *MismatchError) Unwrap() error { return e.err }

func matchImageName(actualName, wantName string) bool {
	return strings.EqualFold(actualName, wantName) ||
		(!strings.Contains(wantName, ".") && strings.EqualFold(actualName, wantName+".exe"))
}

// CheckIdentity verifies actual against the requested image name and/or start
// time. Name comparison is case-insensitive and allows omitting ".exe" when
// wantName contains no dot. When wantStartedAt is non-zero, RFC3339 inputs
// (hasSubsecond == false) match at 1-second precision and RFC3339Nano inputs
// (hasSubsecond == true) must match within 1 millisecond.
func CheckIdentity(actual Identity, wantName string, wantStartedAt time.Time, hasSubsecond bool) error {
	wantName = strings.TrimSpace(wantName)
	var wantNames []string
	if wantName != "" {
		wantNames = []string{wantName}
	}
	return CheckIdentityAny(actual, wantNames, wantStartedAt, hasSubsecond)
}

// CheckIdentityAny verifies actual against any of the requested image names
// (when non-empty) and/or the requested start time. Name comparison follows
// CheckIdentity rules for each candidate.
func CheckIdentityAny(actual Identity, wantNames []string, wantStartedAt time.Time, hasSubsecond bool) error {
	var cleaned []string
	for _, n := range wantNames {
		if trimmed := strings.TrimSpace(n); trimmed != "" {
			cleaned = append(cleaned, trimmed)
		}
	}
	if len(cleaned) > 0 {
		matched := false
		for _, wantName := range cleaned {
			if matchImageName(actual.Name, wantName) {
				matched = true
				break
			}
		}
		if !matched {
			if len(cleaned) == 1 {
				return &MismatchError{GuardName, fmt.Errorf("%w: expected name %q, actual %q (PID %d)", ErrIdentityMismatch, cleaned[0], actual.Name, actual.PID)}
			}
			return &MismatchError{GuardName, fmt.Errorf("%w: expected one of names %v, actual %q (PID %d)", ErrIdentityMismatch, cleaned, actual.Name, actual.PID)}
		}
	}
	if !wantStartedAt.IsZero() {
		wantUTC := wantStartedAt.UTC()
		if actual.CreatedUnixNano <= 0 {
			format := time.RFC3339
			if hasSubsecond {
				format = time.RFC3339Nano
			}
			return &MismatchError{GuardStarted, fmt.Errorf("%w: expected startedAt %s, actual unknown (PID %d)", ErrIdentityMismatch, wantUTC.Format(format), actual.PID)}
		}
		actualUTC := time.Unix(0, actual.CreatedUnixNano).UTC()
		if !hasSubsecond {
			if !actualUTC.Truncate(time.Second).Equal(wantUTC.Truncate(time.Second)) {
				return &MismatchError{GuardStarted, fmt.Errorf("%w: expected startedAt %s, actual %s (PID %d)", ErrIdentityMismatch, wantUTC.Format(time.RFC3339), actualUTC.Format(time.RFC3339), actual.PID)}
			}
		} else {
			diff := actualUTC.Sub(wantUTC)
			if diff < 0 {
				diff = -diff
			}
			if diff > time.Millisecond {
				return &MismatchError{GuardStarted, fmt.Errorf("%w: expected startedAt %s, actual %s (PID %d)", ErrIdentityMismatch, wantUTC.Format(time.RFC3339Nano), actualUTC.Format(time.RFC3339Nano), actual.PID)}
			}
		}
	}
	return nil
}
