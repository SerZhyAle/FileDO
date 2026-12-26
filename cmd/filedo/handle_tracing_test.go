package main

import (
	"unsafe"

	"golang.org/x/sys/windows"
)

// Windows raises an exception at a close of a handle that is not open, so the
// tests stop at the line that closes one twice. Without it the second close
// takes whatever has the number by then, and the process dies elsewhere, once
// in a while, with "semasleep wait_failed".
func init() {
	const processHandleTracing = 32
	var enable [2]uint32
	windows.NewLazySystemDLL("ntdll.dll").NewProc("NtSetInformationProcess").Call(
		^uintptr(0), processHandleTracing, uintptr(unsafe.Pointer(&enable)), unsafe.Sizeof(enable))
}
