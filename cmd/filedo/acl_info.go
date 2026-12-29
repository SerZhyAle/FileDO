//go:build windows

package main

import (
	"errors"
	"fmt"
	"os"
	"strings"

	"filedo/fileident"
	"golang.org/x/sys/windows"
)

// readOnePermissions reads a registry key's ACL when path parses as a registry
// key and no filesystem entry with that literal name exists; otherwise it reads
// a file or folder ACL.
func readOnePermissions(path string) (fileident.Permissions, error) {
	if root, sub, full, err := parseRegistryPath(path); err == nil {
		if _, statErr := os.Lstat(path); statErr != nil {
			return fileident.ReadRegistryEntries(full, root, sub)
		}
	}
	return fileident.ReadEntries(path, longPathForAPI(path))
}

// recordPermissions answers `info --acl`: the owner, SDDL and permission
// entries of every path, in the order given. A path that cannot be read keeps
// its place with the reason, and the run does not end as a success.
func recordPermissions(paths []string) error {
	all := make([]fileident.Permissions, 0, len(paths))
	failed := 0
	for _, path := range paths {
		p, err := readOnePermissions(path)
		if err != nil {
			failed++
		}
		all = append(all, p)
		if !jsonOutputMode {
			fmt.Println(strings.TrimRight(p.String(), "\n"))
		}
	}
	runSetData(map[string]interface{}{"acl": all})
	if failed > 0 {
		return exitClassf(2, "permissions could not be read for %d of %d path(s)", failed, len(paths))
	}
	return nil
}

// dispatchRegistryACL handles `info <regkey> --acl` (and `<regkey> info --acl`
// or `<regkey> --acl`) ahead of os.Stat so registry keys are read with
// SE_REGISTRY_KEY instead of failing as missing filesystem paths.
func dispatchRegistryACL(args []string, hl *HistoryLogger) (bool, error) {
	if len(args) < 2 {
		return false, nil
	}
	root, sub, full, err := parseRegistryPath(args[0])
	if err != nil {
		return false, nil
	}
	if _, statErr := os.Lstat(args[0]); statErr == nil {
		return false, nil
	}
	optStart := 2
	switch {
	case strings.EqualFold(args[1], "info") || strings.EqualFold(args[1], "i"):
		optStart = 2
	case isInfoOptionToken(args[1]):
		optStart = 1
	default:
		return false, nil
	}

	wantACL := false
	var alsoPaths []string
	for i := optStart; i < len(args); i++ {
		raw := args[i]
		if isNoHistToken(raw) {
			continue
		}
		key, inlineVal, hasEq := splitFlagToken(raw)
		switch key {
		case "--acl", "-acl":
			if hasEq {
				beginRun(runJudges, "info", full, args)
				hl.SetCommand("info", full, "info")
				xerr := exitClassf(10, "%s does not take a value", key)
				reportOpError(xerr, full, hl)
				return true, xerr
			}
			wantACL = true
		case "--also", "-also":
			if !hasEq && i+1 < len(args) {
				i++
				inlineVal = args[i]
			}
			if inlineVal == "" {
				beginRun(runJudges, "info", full, args)
				hl.SetCommand("info", full, "info")
				xerr := exitClassf(10, "%s needs a path", key)
				reportOpError(xerr, full, hl)
				return true, xerr
			}
			alsoPaths = append(alsoPaths, inlineVal)
		default:
			return false, nil
		}
	}
	if !wantACL {
		return false, nil
	}

	beginRun(runJudges, "info", full, args)
	hl.SetCommand("info", full, "info")
	hl.SetParameter("acl", true)

	first, firstErr := fileident.ReadRegistryEntries(full, root, sub)
	if firstErr != nil && len(alsoPaths) == 0 {
		switch {
		case errors.Is(firstErr, os.ErrNotExist):
			xerr := exitClassf(11, "registry key %s does not exist", full)
			reportOpError(xerr, full, hl)
			return true, xerr
		case errors.Is(firstErr, windows.ERROR_ACCESS_DENIED):
			xerr := exitClassf(12, "registry key %s cannot be read: Windows denied access", full)
			reportOpError(xerr, full, hl)
			return true, xerr
		}
		reportOpError(firstErr, full, hl)
		return true, firstErr
	}

	all := make([]fileident.Permissions, 0, 1+len(alsoPaths))
	failed := 0
	if firstErr != nil {
		failed++
	}
	all = append(all, first)
	if !jsonOutputMode {
		fmt.Println(strings.TrimRight(first.String(), "\n"))
	}
	for _, path := range alsoPaths {
		p, rerr := readOnePermissions(path)
		if rerr != nil {
			failed++
		}
		all = append(all, p)
		if !jsonOutputMode {
			fmt.Println(strings.TrimRight(p.String(), "\n"))
		}
	}
	runSetData(map[string]interface{}{"acl": all})
	if failed > 0 {
		xerr := exitClassf(2, "permissions could not be read for %d of %d path(s)", failed, len(all))
		reportOpError(xerr, full, hl)
		return true, xerr
	}
	hl.SetSuccess()
	return true, nil
}
