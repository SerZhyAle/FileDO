//go:build windows

package main

// Live process-start, AUMID COM activation, and clipboard seams for the
// assistant folder handoff (FILEDO-0741, FILEDO-0753, SIBLING-INVOCATION 0.6
// section 8 item A, CLIPBOARD-GUARD section 7 item B). All run only from an
// explicit user action; discovery and validation never call them.

import (
	"errors"
	"os/exec"
	"path/filepath"
	"runtime"
	"strings"
	"syscall"
	"time"
	"unsafe"

	"github.com/go-ole/go-ole"
	"golang.org/x/sys/windows"
)

var (
	assistantUser32               = windows.NewLazySystemDLL("user32.dll")
	assistantKernel32             = windows.NewLazySystemDLL("kernel32.dll")
	assistantProcCreateWindowExW  = assistantUser32.NewProc("CreateWindowExW")
	assistantProcDestroyWindow    = assistantUser32.NewProc("DestroyWindow")
	assistantProcOpenClipboard    = assistantUser32.NewProc("OpenClipboard")
	assistantProcCloseClipboard   = assistantUser32.NewProc("CloseClipboard")
	assistantProcEmptyClipboard   = assistantUser32.NewProc("EmptyClipboard")
	assistantProcSetClipboardData = assistantUser32.NewProc("SetClipboardData")
	assistantProcGlobalAlloc      = assistantKernel32.NewProc("GlobalAlloc")
	assistantProcGlobalLock       = assistantKernel32.NewProc("GlobalLock")
	assistantProcGlobalUnlock     = assistantKernel32.NewProc("GlobalUnlock")
	assistantProcGlobalFree       = assistantKernel32.NewProc("GlobalFree")
	assistantProcRtlMoveMemory    = assistantKernel32.NewProc("RtlMoveMemory")
)

var (
	assistantClsidAppActivationManager = ole.NewGUID("{45BA127D-10A8-46EA-8AB7-56EA9078943C}")
	assistantIidAppActivationManager   = ole.NewGUID("{2E941141-7F97-4756-BA1D-9DECDE894A3D}")
	errAssistantClipboardOp            = errors.New("windows clipboard operation failed")
	errAssistantClipboardOwner         = errors.New("cannot create clipboard owner window")
)

const (
	assistantCFUnicodeText         = 13
	assistantGMEMMoveable          = 0x0002
	assistantHWNDMessage           = ^uintptr(2) // HWND_MESSAGE = (HWND)-3
	assistantClipboardOpenAttempts = 12
	assistantClipboardRetryDelay   = 15 * time.Millisecond
	assistantComSFalse             = 0x00000001
	assistantComRPCChangedMode     = 0x80010106
	assistantCreateNewConsole      = 0x00000010
	assistantCreateNoWindow        = 0x08000000
	assistantCreateNewProcessGrp   = 0x00000200
	assistantDetachedProcessFlags  = 0x00000008 | assistantCreateNewProcessGrp
)

type assistantAppActivationManagerVtbl struct {
	ole.IUnknownVtbl
	ActivateApplication uintptr
}

type assistantAppActivationManager struct {
	ole.IUnknown
}

func (v *assistantAppActivationManager) vtable() *assistantAppActivationManagerVtbl {
	return (*assistantAppActivationManagerVtbl)(unsafe.Pointer(v.RawVTable))
}

// assistantAumidActivator activates a Store/MSIX AUMID synchronously so launch
// failures return before any clipboard write. Tests may override it.
var assistantAumidActivator = liveAssistantActivateAumid

// liveAssistantActivateAumid activates a packaged app through COM
// IApplicationActivationManager::ActivateApplication and returns the real
// HRESULT error when activation fails.
func liveAssistantActivateAumid(aumid string) error {
	trimmed := strings.TrimSpace(aumid)
	if trimmed == "" || !strings.Contains(trimmed, "!") {
		return errAssistantLaunchStale
	}
	aumidPtr, err := windows.UTF16PtrFromString(trimmed)
	if err != nil {
		return err
	}
	runtime.LockOSThread()
	defer runtime.UnlockOSThread()
	uninit := false
	if err := ole.CoInitializeEx(0, ole.COINIT_APARTMENTTHREADED); err == nil {
		uninit = true
	} else if oleErr, ok := err.(*ole.OleError); ok {
		code := uint32(oleErr.Code())
		if code == assistantComSFalse {
			uninit = true
		} else {
			return err // includes RPC_E_CHANGED_MODE: refuse cross-apartment activation
		}
	} else {
		return err
	}
	if uninit {
		defer ole.CoUninitialize()
	}
	unk, err := ole.CreateInstance(assistantClsidAppActivationManager, assistantIidAppActivationManager)
	if err != nil {
		return err
	}
	defer unk.Release()
	mgr := (*assistantAppActivationManager)(unsafe.Pointer(unk))
	var pid uint32
	hr, _, _ := syscall.SyscallN(
		mgr.vtable().ActivateApplication,
		uintptr(unsafe.Pointer(mgr)),
		uintptr(unsafe.Pointer(aumidPtr)),
		0,
		0,
		uintptr(unsafe.Pointer(&pid)),
	)
	if int32(hr) < 0 {
		return ole.NewError(hr)
	}
	return nil
}

// liveAssistantStarter starts the resolved target without shell
// interpolation. shell:AppsFolder\ AUMID targets go through synchronous COM
// activation. Terminal mode (dir != "") allocates a new console window; GUI
// path-arg shims run with CREATE_NO_WINDOW; GUI exes start detached.
// cmd.exe /d /s /c invocations pass their pre-escaped body via CmdLine so
// Go's syscall.EscapeArg does not mangle cmd.exe's /s outer quotes.
func liveAssistantStarter(exe string, args []string, dir string) error {
	if aumid, ok := assistantParseAumidShellPath(exe); ok {
		return assistantAumidActivator(aumid)
	}
	cmd := exec.Command(exe, args...)
	base := filepath.Base(exe)
	flags := uint32(assistantDetachedProcessFlags)
	if dir != "" {
		cmd.Dir = dir
		flags = assistantCreateNewConsole | assistantCreateNewProcessGrp
	} else if strings.EqualFold(base, "cmd.exe") || strings.EqualFold(base, "powershell.exe") {
		flags = assistantCreateNoWindow | assistantCreateNewProcessGrp
	}
	attr := &syscall.SysProcAttr{CreationFlags: flags}
	if strings.EqualFold(base, "cmd.exe") && len(args) == 4 && args[0] == "/d" && args[1] == "/s" && args[2] == "/c" {
		attr.CmdLine = syscall.EscapeArg(exe) + " /d /s /c " + args[3]
	}
	cmd.SysProcAttr = attr
	return cmd.Start()
}

func assistantWin32Err(callErr, fallback error) error {
	if errno, ok := callErr.(syscall.Errno); ok {
		if errno != 0 {
			return errno
		}
		return fallback
	}
	if callErr != nil {
		return callErr
	}
	return fallback
}

// assistantClipboardOps is the injectable Win32 clipboard sequence seam.
type assistantClipboardOps struct {
	createOwner    func() (uintptr, error)
	destroyOwner   func(hwnd uintptr)
	open           func(hwnd uintptr) error
	close          func()
	empty          func() error
	setUnicodeText func(units []uint16) error
	sleep          func(d time.Duration)
}

// writeAssistantClipboardWithOps creates a message-only owner window, retries
// OpenClipboard 12 x 15 ms (CLIPBOARD-GUARD section 7 item B), closes
// unconditionally in defer before destroying the owner, and writes plain
// UTF-16LE NUL-terminated CF_UNICODETEXT with no backup, restore, or markers.
func writeAssistantClipboardWithOps(text string, ops assistantClipboardOps) error {
	units, err := windows.UTF16FromString(text)
	if err != nil {
		return err
	}
	hwnd, err := ops.createOwner()
	if err != nil {
		return err
	}
	if hwnd == 0 {
		return errAssistantClipboardOwner
	}
	defer ops.destroyOwner(hwnd)

	var openErr error
	opened := false
	for attempt := 0; attempt < assistantClipboardOpenAttempts; attempt++ {
		if err := ops.open(hwnd); err == nil {
			opened = true
			break
		} else {
			openErr = err
		}
		if attempt+1 < assistantClipboardOpenAttempts && ops.sleep != nil {
			ops.sleep(assistantClipboardRetryDelay)
		}
	}
	if !opened {
		if openErr == nil {
			return errAssistantClipboardOp
		}
		return openErr
	}
	defer ops.close()

	if err := ops.empty(); err != nil {
		return err
	}
	return ops.setUnicodeText(units)
}

// liveAssistantClipboard writes exactly text to CF_UNICODETEXT with a
// message-only owner window, bounded 12 x 15 ms OpenClipboard retry, and no
// backup, restore, or privacy markers (CLIPBOARD-GUARD section 7 item B and
// items E and Q; SIBLING-INVOCATION 0.6 section 8 item A.2).
func liveAssistantClipboard(text string) error {
	runtime.LockOSThread()
	defer runtime.UnlockOSThread()
	className, err := windows.UTF16PtrFromString("STATIC")
	if err != nil {
		return err
	}
	ops := assistantClipboardOps{
		createOwner: func() (uintptr, error) {
			hwnd, _, callErr := assistantProcCreateWindowExW.Call(
				0,
				uintptr(unsafe.Pointer(className)),
				0,
				0,
				0, 0, 0, 0,
				assistantHWNDMessage,
				0, 0, 0,
			)
			if hwnd == 0 {
				return 0, assistantWin32Err(callErr, errAssistantClipboardOwner)
			}
			return hwnd, nil
		},
		destroyOwner: func(hwnd uintptr) {
			if hwnd != 0 {
				_, _, _ = assistantProcDestroyWindow.Call(hwnd)
			}
		},
		open: func(hwnd uintptr) error {
			r, _, callErr := assistantProcOpenClipboard.Call(hwnd)
			if r == 0 {
				return assistantWin32Err(callErr, errAssistantClipboardOp)
			}
			return nil
		},
		close: func() {
			_, _, _ = assistantProcCloseClipboard.Call()
		},
		empty: func() error {
			r, _, callErr := assistantProcEmptyClipboard.Call()
			if r == 0 {
				return assistantWin32Err(callErr, errAssistantClipboardOp)
			}
			return nil
		},
		setUnicodeText: func(units []uint16) error {
			size := uintptr(len(units)) * unsafe.Sizeof(units[0])
			mem, _, callErr := assistantProcGlobalAlloc.Call(assistantGMEMMoveable, size)
			if mem == 0 {
				return assistantWin32Err(callErr, errAssistantClipboardOp)
			}
			locked := false
			defer func() {
				if locked {
					_, _, _ = assistantProcGlobalUnlock.Call(mem)
				}
				if mem != 0 {
					_, _, _ = assistantProcGlobalFree.Call(mem)
				}
			}()
			ptr, _, callErr := assistantProcGlobalLock.Call(mem)
			if ptr == 0 {
				return assistantWin32Err(callErr, errAssistantClipboardOp)
			}
			locked = true
			_, _, _ = assistantProcRtlMoveMemory.Call(ptr, uintptr(unsafe.Pointer(&units[0])), size)
			_, _, _ = assistantProcGlobalUnlock.Call(mem)
			locked = false
			r, _, callErr := assistantProcSetClipboardData.Call(assistantCFUnicodeText, mem)
			if r == 0 {
				return assistantWin32Err(callErr, errAssistantClipboardOp)
			}
			mem = 0 // the system owns the block now
			return nil
		},
		sleep: time.Sleep,
	}
	return writeAssistantClipboardWithOps(text, ops)
}
