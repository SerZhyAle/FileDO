//go:build windows

package supervise

import (
	"os/exec"
	"path/filepath"
	"strings"
	"syscall"

	"golang.org/x/sys/windows"
)

// programCommand is exec.Command for every program but a batch file. Windows runs a batch file through "cmd /c",
// which drops the first and the last quote of a line holding more than two of them: a spaced path with a spaced
// argument falls apart. Under "/s" an added outer pair is what gets dropped, and cmd sees the line as quoted here.
func programCommand(program string, args []string, dir string) *exec.Cmd {
	cmd := exec.Command(program, args...)
	if !isBatchFile(program, dir) {
		return cmd
	}
	system, err := windows.GetSystemDirectory()
	if err != nil {
		return cmd
	}
	parts := []string{syscall.EscapeArg(program)}
	for _, a := range args {
		parts = append(parts, syscall.EscapeArg(a))
	}
	shell := exec.Command(filepath.Join(system, "cmd.exe"))
	shell.SysProcAttr = &syscall.SysProcAttr{CmdLine: syscall.EscapeArg(shell.Path) + ` /s /c "` + strings.Join(parts, " ") + `"`}
	return shell
}

// isBatchFile resolves the program as the start would, so a name without its extension counts too.
func isBatchFile(program, dir string) bool {
	_, ok := resolveBatchFile(program, dir)
	return ok
}

// resolveBatchFile resolves a .bat or .cmd program path to an absolute path as the start would.
func resolveBatchFile(program, dir string) (string, bool) {
	if dir != "" && strings.ContainsAny(program, `\/`) && !filepath.IsAbs(program) {
		program = filepath.Join(dir, program)
	}
	found, err := exec.LookPath(program)
	if err != nil {
		return "", false
	}
	ext := filepath.Ext(found)
	if !strings.EqualFold(ext, ".bat") && !strings.EqualFold(ext, ".cmd") {
		return "", false
	}
	abs, err := filepath.Abs(found)
	if err != nil {
		return found, true
	}
	return abs, true
}
