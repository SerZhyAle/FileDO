package main

import (
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"sync"
)

var runningFileDOExecutable = sync.OnceValue(func() string {
	exe, err := os.Executable()
	if err != nil {
		return ""
	}
	if id, err := pathIdentityOf(exe); err == nil && id.Final != "" {
		return id.Final
	}
	if real, err := filepath.EvalSymlinks(exe); err == nil {
		return real
	}
	return exe
})

func checkCreationProtectedPath(path string) error {
	var protection wipeProtection
	return protection.checkCreationProtectedPath(path)
}

func (protection *wipeProtection) checkCreationProtectedPath(path string) error {
	if dangerous, reason := protection.classify(path, true); dangerous {
		return protectedTargetError(path, reason)
	}
	return checkInstallFile(path, true)
}

func protectedTargetError(path, reason string) error {
	return &jsonRefusalError{
		code:   12,
		reason: reasonProtectedTarget,
		err:    fmt.Errorf("refusing protected target %q: %s", path, reason),
	}
}

// installRuntimeSubdir identifies FileDO's deployed files and the legacy
// history file that the CLI can still import from beside its executable.
func installRuntimeSubdir(name, executableName string) (string, bool) {
	if strings.EqualFold(name, executableName) {
		return "", true
	}
	switch strings.ToLower(name) {
	case "filedo.exe", "filedo_win.exe", "filedo_check.exe", "filedo_fill.exe", "filedo_test.exe",
		"filedo_cd.bat", "filedo_clean.bat", "filedo_fill.bat", "filedo_speed.bat", "filedo_test.bat",
		"filedo.ico", "filedoshell.dll", "history.json",
		"filedo_win.dll", "filedo_win.deps.json", "filedo_win.runtimeconfig.json":
		return "", true
	case "action.secure.ico", "action.unsecure.ico", "action.wipe.ico", "action.verify.ico",
		"app.info.ico", "app.disk-manager.ico", "content.secret-file.ico", "content.disk-container.ico":
		return "icons", true
	}
	return "", false
}

// checkInstallFile protects file entries, leaving unrelated files in the
// install directory writable. Resolve existing destinations as well, so an
// alternate name for an existing entry cannot circumvent the name check.
func checkInstallFile(path string, resolveAliases bool) error {
	exe := runningFileDOExecutable()
	if exe == "" {
		return nil
	}
	isRuntimePath := func(candidate string) (bool, error) {
		dir, leaf := filepath.Split(filepath.Clean(candidate))
		leaf, _, _ = strings.Cut(leaf, ":")
		leaf = strings.TrimRight(leaf, ". ")
		subdir, owned := installRuntimeSubdir(leaf, filepath.Base(exe))
		if !owned {
			return false, nil
		}
		return pathWithin(filepath.Join(dir, leaf), filepath.Join(filepath.Dir(exe), subdir, leaf))
	}
	protected, err := isRuntimePath(path)
	if err != nil {
		return err
	}
	if !protected && resolveAliases {
		resolved, err := resolvedPath(path)
		if err == nil {
			protected, err = isRuntimePath(resolved)
			if err != nil {
				return err
			}
		}
	}
	if protected {
		return protectedTargetError(path, "target is a FileDO executable or runtime file")
	}
	return nil
}
