//go:build windows

package main

import (
	"fmt"
	"testing"
	"time"

	"filedo/sessionhost"
)

func TestSessionHost_InternalArgMatching(t *testing.T) {
	yes := [][]string{
		{"filedo.exe", "session", "_host"},
		{"filedo.exe", "SESSION", "_host"},
		{"filedo.exe", "session", "_host", "--pipe", `\\.\pipe\test`, "--mutex", `Local\test`, "--idle", "60"},
	}
	for _, args := range yes {
		if !isSessionHostInternal(args) {
			t.Errorf("isSessionHostInternal(%v) = false, want true", args)
		}
	}

	no := [][]string{
		{"filedo.exe"},
		{"filedo.exe", "session"},
		{"filedo.exe", "session", "list"},
		{"filedo.exe", "session", "_HOST"},
		{"filedo.exe", "run", "_host"},
		{"filedo.exe", "vd", "_host"},
	}
	for _, args := range no {
		if isSessionHostInternal(args) {
			t.Errorf("isSessionHostInternal(%v) = true, want false", args)
		}
	}
}

func TestSessionHost_ParseArgs(t *testing.T) {
	opts, err := parseSessionHostArgs([]string{
		"--pipe", `\\.\pipe\custom_pipe`,
		"--mutex", `Local\custom_mutex`,
		"--idle", "45",
	})
	if err != nil {
		t.Fatalf("parseSessionHostArgs valid failed: %v", err)
	}
	if opts.PipePath != `\\.\pipe\custom_pipe` {
		t.Errorf("PipePath = %q", opts.PipePath)
	}
	if opts.MutexName != `Local\custom_mutex` {
		t.Errorf("MutexName = %q", opts.MutexName)
	}
	if opts.IdleShutdown != 45*time.Second {
		t.Errorf("IdleShutdown = %v, want 45s", opts.IdleShutdown)
	}

	optsZero, err := parseSessionHostArgs([]string{"--idle", "0"})
	if err != nil {
		t.Fatalf("parseSessionHostArgs --idle 0 failed: %v", err)
	}
	if optsZero.IdleShutdown >= 0 {
		t.Errorf("IdleShutdown for --idle 0 = %v, want < 0 (disabled)", optsZero.IdleShutdown)
	}

	badCases := [][]string{
		{"--unknown"},
		{"--pipe"},
		{"--mutex", ""},
		{"--idle"},
		{"--idle", "-1"},
		{"--idle", "abc"},
		{"--idle", "999999"},
	}
	for _, bad := range badCases {
		if _, err := parseSessionHostArgs(bad); err == nil {
			t.Errorf("parseSessionHostArgs(%v) succeeded, want error", bad)
		}
	}
}

func TestSessionHost_InternalMainAlreadyRunningAndBadArgs(t *testing.T) {
	if code := sessionHostInternalMain([]string{"--bogus"}); code != 2 {
		t.Fatalf("sessionHostInternalMain(--bogus) = %d, want 2", code)
	}

	mutexName := fmt.Sprintf(`Local\FileDO_SessionHost_Test_%d`, time.Now().UnixNano())
	mtx, err := sessionhost.AcquireHostMutex(mutexName)
	if err != nil {
		t.Fatalf("AcquireHostMutex failed: %v", err)
	}
	defer mtx.Release()

	pipePath := fmt.Sprintf(`\\.\pipe\FileDO_SessionHost_Test_%d`, time.Now().UnixNano())
	code := sessionHostInternalMain([]string{"--pipe", pipePath, "--mutex", mutexName, "--idle", "5"})
	if code != 0 {
		t.Fatalf("sessionHostInternalMain when mutex held = %d, want 0", code)
	}
}
