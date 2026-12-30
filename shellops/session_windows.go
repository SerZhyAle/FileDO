//go:build windows

package shellops

import (
	"fmt"
	"unsafe"

	"golang.org/x/sys/windows"
)

var (
	kernel32DLL                      = windows.NewLazySystemDLL("kernel32.dll")
	procProcessIdToSessionId         = kernel32DLL.NewProc("ProcessIdToSessionId")
	procWTSGetActiveConsoleSessionId = kernel32DLL.NewProc("WTSGetActiveConsoleSessionId")
)

// Injectable seams for deterministic session unit tests.
var (
	sessionCurrentPIDFn           = defaultCurrentPID
	sessionProcessIDToSessionIDFn = defaultProcessIDToSessionID
	sessionActiveConsoleSessionFn = defaultActiveConsoleSessionID
)

func defaultCurrentPID() uint32 {
	return windows.GetCurrentProcessId()
}

func defaultProcessIDToSessionID(pid uint32) (uint32, error) {
	var sid uint32
	r1, _, err := procProcessIdToSessionId.Call(uintptr(pid), uintptr(unsafe.Pointer(&sid)))
	if r1 == 0 {
		if err != nil && err != windows.ERROR_SUCCESS {
			return 0, err
		}
		return 0, fmt.Errorf("ProcessIdToSessionId failed for PID %d", pid)
	}
	return sid, nil
}

func defaultActiveConsoleSessionID() uint32 {
	r1, _, _ := procWTSGetActiveConsoleSessionId.Call()
	return uint32(r1)
}

// SessionInfo reports the current process session ID, the active physical
// console session ID, and whether this process runs on the interactive desktop.
func SessionInfo() SessionStatus {
	pid := sessionCurrentPIDFn()
	sid, err := sessionProcessIDToSessionIDFn(pid)
	active := sessionActiveConsoleSessionFn()
	status := SessionStatus{
		SessionID:              sid,
		ActiveConsoleSessionID: active,
	}
	if err != nil {
		status.HeadlessWarning = fmt.Sprintf("could not determine current process session: %v", err)
		return status
	}
	if sid == 0 {
		status.HeadlessWarning = "running in Session 0 (service/non-interactive); launched UI will not appear on the desktop"
		return status
	}
	if active == NoActiveConsoleSessionID {
		status.HeadlessWarning = "no active console session is attached (0xFFFFFFFF); launched UI may not be visible"
		return status
	}
	if sid != active {
		status.HeadlessWarning = fmt.Sprintf("process session %d differs from active console session %d; launched UI may not be visible on the physical console", sid, active)
		return status
	}
	status.InteractiveDesktop = true
	return status
}
