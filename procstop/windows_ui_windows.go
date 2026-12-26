//go:build windows

package procstop

import (
	"sync"
	"syscall"
	"unsafe"

	"golang.org/x/sys/windows"
)

const (
	wmClose = 0x0010
	gwOwner = 4
)

var (
	user32DLL                    = windows.NewLazySystemDLL("user32.dll")
	procEnumWindows              = user32DLL.NewProc("EnumWindows")
	procGetWindowThreadProcessID = user32DLL.NewProc("GetWindowThreadProcessId")
	procIsWindowVisible          = user32DLL.NewProc("IsWindowVisible")
	procGetWindow                = user32DLL.NewProc("GetWindow")
	procPostMessageW             = user32DLL.NewProc("PostMessageW")
)

var (
	enumMu          sync.Mutex
	enumOnce        sync.Once
	enumCallbackPtr uintptr
	enumTargetPID   uint32
	enumResult      []windows.HWND
)

func enumWindowsCallback(hwnd uintptr, _ uintptr) uintptr {
	var winPID uint32
	procGetWindowThreadProcessID.Call(hwnd, uintptr(unsafe.Pointer(&winPID)))
	if winPID != enumTargetPID {
		return 1
	}
	visible, _, _ := procIsWindowVisible.Call(hwnd)
	owner, _, _ := procGetWindow.Call(hwnd, gwOwner)
	if visible != 0 || owner == 0 {
		enumResult = append(enumResult, windows.HWND(hwnd))
	}
	return 1
}

// ProcessWindows returns visible or ownerless top-level windows belonging to pid.
func ProcessWindows(pid uint32) []windows.HWND {
	if pid == 0 {
		return nil
	}
	if procEnumWindows.Find() != nil || procGetWindowThreadProcessID.Find() != nil ||
		procIsWindowVisible.Find() != nil || procGetWindow.Find() != nil {
		return nil
	}
	enumOnce.Do(func() {
		enumCallbackPtr = syscall.NewCallback(enumWindowsCallback)
	})
	enumMu.Lock()
	defer enumMu.Unlock()
	enumTargetPID = pid
	enumResult = nil
	procEnumWindows.Call(enumCallbackPtr, 0)
	if len(enumResult) == 0 {
		return nil
	}
	out := make([]windows.HWND, len(enumResult))
	copy(out, enumResult)
	enumResult = nil
	return out
}

// RequestClose posts a non-blocking WM_CLOSE message to each top-level window
// belonging to pid and returns the number of windows messaged.
func RequestClose(pid uint32) int {
	if procPostMessageW.Find() != nil {
		return 0
	}
	sent := 0
	for _, hwnd := range ProcessWindows(pid) {
		r1, _, _ := procPostMessageW.Call(uintptr(hwnd), wmClose, 0, 0)
		if r1 != 0 {
			sent++
		}
	}
	return sent
}
