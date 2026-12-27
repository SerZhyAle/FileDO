package main

// Bridge for `filedo exchange status|sign-in|sign-out|link|devices|device-remove|mode`
// (FILEDO-1591, FILEDO-1654, FILEDO-1655, APP-COMMANDS rules 1, 5, 9, 11, 13, 18, 20;
// DEVICE-EXCHANGE 1.43 sections 61 and 67).
//
// Invokes sibling filedo_commander.exe directly with exact arguments, passing
// stdout, stderr and exit code straight through without printing a banner or
// writing history.json, events files or receipts.

import (
	"errors"
	"io"
	"os"
	"os/exec"
	"path/filepath"
	"strings"

	"golang.org/x/sys/windows/registry"
)

const exchangeCommanderExeName = "filedo_commander.exe"

// Testable seams for Commander discovery and process invocation.
var (
	exchangeExecutablePath       = os.Executable
	exchangeRegistryCommanderDir = readCommanderPathFromRegistry
	exchangeCommanderPath        = findCommanderExecutable
	exchangeCommanderCommand     = func(exePath string, args []string) *exec.Cmd {
		return exec.Command(exePath, args...)
	}
)

// exchangePipeWriter wraps an io.Writer as a non-*os.File writer so Go's
// os/exec allocates OS pipes for the GUI-subsystem (WinExe) child process.
type exchangePipeWriter struct {
	io.Writer
}

func readCommanderPathFromRegistry() string {
	k, err := registry.OpenKey(registry.LOCAL_MACHINE, `Software\FileDO`, registry.QUERY_VALUE)
	if err != nil {
		return ""
	}
	defer k.Close()
	val, _, err := k.GetStringValue("CommanderPath")
	if err != nil {
		return ""
	}
	return strings.TrimSpace(val)
}

func findCommanderExecutable() string {
	if exePath, err := exchangeExecutablePath(); err == nil && exePath != "" {
		dirs := []string{filepath.Dir(exePath)}
		if real, rerr := filepath.EvalSymlinks(exePath); rerr == nil && real != "" {
			realDir := filepath.Dir(real)
			if !strings.EqualFold(realDir, dirs[0]) {
				dirs = append(dirs, realDir)
			}
		}
		for _, dir := range dirs {
			target := filepath.Join(dir, exchangeCommanderExeName)
			if info, statErr := os.Stat(target); statErr == nil && !info.IsDir() {
				return target
			}
		}
	}
	if regDir := strings.TrimSpace(exchangeRegistryCommanderDir()); regDir != "" {
		target := filepath.Join(regDir, exchangeCommanderExeName)
		if info, statErr := os.Stat(target); statErr == nil && !info.IsDir() {
			return target
		}
	}
	return ""
}

// runExchangeAppCmd forwards an exchange verb straight to filedo_commander.exe.
// Writes no banner, history.json, events file or receipt and never echoes
// arguments or secret contents.
func runExchangeAppCmd(e *appCmdEntry, args []string, reqID string, jsonOut bool) int {
	exePath := exchangeCommanderPath()
	if exePath == "" {
		return printAppCmdResponse(appCmdResponse{
			SchemaVersion: appCmdSchemaVersion,
			RequestID:     reqID,
			Command:       e.Name,
			Status:        "failed",
			Verdict:       appCmdVerdict("failed", 11),
			ExitCode:      11,
			Reason:        "target-missing",
			Message:       "filedo_commander.exe was not found beside filedo.exe; install FileDO Commander.",
		}, jsonOut)
	}

	fullArgs := make([]string, 0, 2+len(args))
	fullArgs = append(fullArgs, strings.Fields(e.Name)...)
	fullArgs = append(fullArgs, args...)

	cmd := exchangeCommanderCommand(exePath, fullArgs)
	cmd.Stdout = exchangePipeWriter{appCmdOut}
	cmd.Stderr = exchangePipeWriter{appCmdErr}
	cmd.Stdin = nil

	err := cmd.Run()
	if err == nil {
		return 0
	}
	var exitErr *exec.ExitError
	if errors.As(err, &exitErr) {
		return exitErr.ExitCode()
	}
	return printAppCmdResponse(appCmdResponse{
		SchemaVersion: appCmdSchemaVersion,
		RequestID:     reqID,
		Command:       e.Name,
		Status:        "failed",
		Verdict:       appCmdVerdict("failed", 11),
		ExitCode:      11,
		Reason:        "target-missing",
		Message:       "filedo_commander.exe could not be started.",
	}, jsonOut)
}
