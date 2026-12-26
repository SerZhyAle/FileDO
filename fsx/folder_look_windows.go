package fsx

import (
	"os"
	"path/filepath"

	"golang.org/x/sys/windows"
)

// FolderLookMask holds the attributes a user sees on a folder. Windows itself uses read-only and
// system as the mark "this folder has its own icon and name" (desktop.ini).
const FolderLookMask = windows.FILE_ATTRIBUTE_READONLY | windows.FILE_ATTRIBUTE_HIDDEN | windows.FILE_ATTRIBUTE_SYSTEM

// FolderLook reads the read-only, hidden and system attributes of a folder.
// It is 0 for a drive root: every root is hidden and system, and a folder that
// took that over would vanish from Explorer.
func FolderLook(path string) uint32 {
	attrs, ok := folderAttributes(path)
	if !ok {
		return 0
	}
	return attrs & FolderLookMask
}

// SetFolderLook adds the attributes of look to a folder, not to a drive root.
func SetFolderLook(path string, look uint32) {
	if look &= FolderLookMask; look == 0 {
		return
	}
	if attrs, ok := folderAttributes(path); ok {
		_ = setAttributes(path, attrs|look)
	}
}

// Remove is os.Remove that also takes an empty read-only folder, which
// Windows refuses to remove.
func Remove(path string) error {
	err := os.Remove(path)
	if err == nil || os.IsNotExist(err) {
		return err
	}
	attrs, ok := folderAttributes(path)
	if !ok || attrs&windows.FILE_ATTRIBUTE_READONLY == 0 || setAttributes(path, attrs&^windows.FILE_ATTRIBUTE_READONLY) != nil {
		return err
	}
	if err = os.Remove(path); err != nil {
		_ = setAttributes(path, attrs)
	}
	return err
}

func folderAttributes(path string) (uint32, bool) {
	if clean := filepath.Clean(path); filepath.Dir(clean) == clean {
		return 0, false
	}
	name, err := windows.UTF16PtrFromString(LongPath(path))
	if err != nil {
		return 0, false
	}
	attrs, err := windows.GetFileAttributes(name)
	return attrs, err == nil && attrs&windows.FILE_ATTRIBUTE_DIRECTORY != 0
}

func setAttributes(path string, attrs uint32) error {
	name, err := windows.UTF16PtrFromString(LongPath(path))
	if err != nil {
		return err
	}
	return windows.SetFileAttributes(name, attrs)
}
