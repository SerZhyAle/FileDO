package main

// The attributes of folders a copy creates (FILEDO-1226): a new folder takes
// the read-only, hidden and system attributes of the folder it stands for. A
// folder that was there already keeps its own.

import (
	"os"
	"path/filepath"
	"strings"
	"syscall"

	"filedo/fsx"
)

// takeFolderLooks pairs created, the folders just made for dstDir (parents
// first), with srcDir and its parents up to srcRoot.
func takeFolderLooks(created []string, srcDir, srcRoot string) {
	if srcDir == "" {
		return
	}
	root := filepath.Clean(srcRoot)
	src := filepath.Clean(srcDir)
	for i := len(created) - 1; i >= 0; i-- {
		fsx.SetFolderLook(created[i], fsx.FolderLook(src))
		if strings.EqualFold(src, root) || filepath.Dir(src) == src {
			return
		}
		src = filepath.Dir(src)
	}
}

// folderIsMissing reports that a folder has to be made by this run.
func folderIsMissing(path string) bool {
	_, err := os.Lstat(path)
	return os.IsNotExist(err)
}

// mkdirLike is mkdirAll for a folder that stands for srcDir of a copy of srcRoot.
func (r *copyUndoRecorder) mkdirLike(dir, srcDir, srcRoot string) error {
	missing := missingDirsTopDown(dir)
	if len(missing) == 0 {
		return r.mkdirAll(dir) // says so when a file is in the way
	}
	if err := r.mkdirAll(dir); err != nil {
		return err
	}
	takeFolderLooks(missing, srcDir, srcRoot)
	return nil
}

// mkdirFor is mkdirLike for a folder the walk has just read: only one with
// attributes to carry pays for the look at the destination.
func (r *copyUndoRecorder) mkdirFor(dir, srcDir, srcRoot string, src os.FileInfo) error {
	if data, ok := src.Sys().(*syscall.Win32FileAttributeData); ok && data.FileAttributes&fsx.FolderLookMask == 0 {
		return r.mkdirAll(dir)
	}
	return r.mkdirLike(dir, srcDir, srcRoot)
}

// newFolders lists the folders of a cross-volume move that the destination
// does not have yet; folders lists parents before children.
func newFolders(folders []movedFolder) []movedFolder {
	missing := make(map[string]bool)
	var list []movedFolder
	for _, f := range folders {
		if missing[strings.ToLower(filepath.Dir(f.dst))] || folderIsMissing(f.dst) {
			missing[strings.ToLower(filepath.Clean(f.dst))] = true
			list = append(list, f)
		}
	}
	return list
}

func takeMovedFolderLooks(folders []movedFolder) {
	for _, f := range folders {
		fsx.SetFolderLook(f.dst, fsx.FolderLook(f.src))
	}
}
