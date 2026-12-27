//go:build windows

package main

import (
	"testing"

	"golang.org/x/sys/windows"
)

func TestChildCreationFlagsFollowConsole(t *testing.T) {
	saved := childConsoleAttached
	t.Cleanup(func() { childConsoleAttached = saved })

	childConsoleAttached = func() bool { return true }
	if got := childCreationFlags(windows.CREATE_NO_WINDOW); got != windows.CREATE_NEW_PROCESS_GROUP {
		t.Fatalf("attached console: flags %#x, want only CREATE_NEW_PROCESS_GROUP %#x", got, windows.CREATE_NEW_PROCESS_GROUP)
	}

	childConsoleAttached = func() bool { return false }
	if got := childCreationFlags(windows.CREATE_NO_WINDOW); got != windows.CREATE_NO_WINDOW {
		t.Fatalf("no console, engine: flags %#x, want the caller's CREATE_NO_WINDOW", got)
	}
	if got := childCreationFlags(0); got != 0 {
		t.Fatalf("no console, MCP: flags %#x, want 0 as before", got)
	}
}

func TestChildConsoleProbeRuns(t *testing.T) {
	// The real probe must answer without failing; the answer depends on how the test was started.
	_ = childConsoleAttached()
}
