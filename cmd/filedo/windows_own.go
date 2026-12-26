//go:build windows

package main

import (
	"os"
	"path/filepath"
	"slices"

	"filedo/fsx"
)

// A command given a whole drive meets what Windows keeps for itself at its root:
// System Volume Information, the Recycle Bin and the paging files. They used to
// end every such run "Not proven" although all the user's data was handled. They
// are left out, named once in the answer, and everything else that cannot be read
// still counts (FILEDO-1385).

// leaveOutWindowsOwn reports whether path is, or lies in, such an entry of the
// drive whose root the walk began at, and puts it into the answer.
func leaveOutWindowsOwn(root, path string) bool {
	if !fsx.WindowsOwn(root, path) {
		return false
	}
	runItem("skipped", path, "kept by Windows for itself, left out")
	currentRun.mu.Lock()
	if !slices.Contains(currentRun.windowsOwn, path) {
		currentRun.windowsOwn = append(currentRun.windowsOwn, path)
	}
	currentRun.mu.Unlock()
	return true
}

// leaveOutPagingFile is leaveOutWindowsOwn for a walk that reads contents but
// keeps the readable part of the Recycle Bin.
func leaveOutPagingFile(root, path string) bool {
	return fsx.PagingFile(filepath.Base(path)) && leaveOutWindowsOwn(root, path)
}

// userTree is fsx.Walk's callback without the entries of Windows.
func userTree(root string, fn filepath.WalkFunc) filepath.WalkFunc {
	if !fsx.DriveRoot(root) {
		return fn
	}
	return func(path string, info os.FileInfo, err error) error {
		if !leaveOutWindowsOwn(root, path) {
			return fn(path, info, err)
		}
		if info == nil || info.IsDir() {
			return filepath.SkipDir
		}
		return nil // SkipDir on a file would skip its neighbours too
	}
}

// copyTreeWalk is copyWalk over what a copy takes.
func copyTreeWalk(root string, fn filepath.WalkFunc) error {
	return copyWalk(root, userTree(root, fn))
}

// userEntries takes the entries of Windows out of the listing of a drive root.
func userEntries(root, dir string, des []os.DirEntry) []os.DirEntry {
	if dir != root || !fsx.DriveRoot(root) {
		return des
	}
	return slices.DeleteFunc(des, func(d os.DirEntry) bool {
		return leaveOutWindowsOwn(root, fsx.Child(root, d.Name()))
	})
}
