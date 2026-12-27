//go:build windows

package main

import (
	"syscall"

	"golang.org/x/sys/windows"
)

// childConsoleProc is kernel32 GetConsoleCP: it returns 0 when this process has no console.
var childConsoleProc = syscall.NewLazyDLL("kernel32.dll").NewProc("GetConsoleCP")

// childConsoleAttached reports whether this process has a console that its children can share.
// A variable, so the test can choose the case.
var childConsoleAttached = func() bool {
	if childConsoleProc.Find() != nil {
		return false
	}
	cp, _, _ := childConsoleProc.Call()
	return cp != 0
}

// childCreationFlags returns the creation flags of a child that a session starts (FILEDO-1687).
// With a console attached the child shares it and gets its own process group, so Ctrl+C typed in
// that console does not reach it, and Windows creates no console host for it. Without a console the
// caller's flags are used, as before. Never DETACHED_PROCESS: a console program that the child starts
// itself would then open a window of its own.
func childCreationFlags(noConsole uint32) uint32 {
	if childConsoleAttached() {
		return windows.CREATE_NEW_PROCESS_GROUP
	}
	return noConsole
}
