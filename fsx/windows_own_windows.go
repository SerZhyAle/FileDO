//go:build windows

package fsx

import (
	"path/filepath"
	"strings"
)

// What Windows keeps for itself at the root of a drive (FILEDO-1385). Only
// SYSTEM may read the first, the Recycle Bin holds what people threw away, and
// the paging files are locked while Windows runs. None of them is user data.
var (
	pagingFiles = map[string]bool{"PAGEFILE.SYS": true, "HIBERFIL.SYS": true, "SWAPFILE.SYS": true}
	ownFolders  = map[string]bool{"SYSTEM VOLUME INFORMATION": true, "$RECYCLE.BIN": true}
)

// DriveRoot reports whether path is written as the root of a drive, a volume
// or a share. `S:` is the drive too, as for every command that takes one.
func DriveRoot(path string) bool {
	vol := filepath.VolumeName(path)
	if vol == "" {
		return false
	}
	return strings.Trim(path[len(vol):], `\/`) == ""
}

// WindowsOwn reports whether path is, or lies in, an entry of Windows, for a
// walk that began at the drive root root. A walk that began inside such a folder
// was asked for it, so nothing is left out of it.
func WindowsOwn(root, path string) bool {
	if !DriveRoot(root) || len(path) <= len(root) || !strings.EqualFold(path[:len(root)], root) {
		return false
	}
	name := strings.TrimLeft(path[len(root):], `\/`)
	if i := strings.IndexAny(name, `\/`); i >= 0 {
		name = name[:i]
	}
	name = strings.ToUpper(name)
	return pagingFiles[name] || ownFolders[name]
}

// PagingFile reports whether name is a paging or hibernation file of a drive root.
func PagingFile(name string) bool { return pagingFiles[strings.ToUpper(name)] }
