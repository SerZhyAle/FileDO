package main

// Folders of a cross-volume move (FILEDO-0482). The move itself carries files,
// so the folders of the source are created at the destination and removed from
// the source here, both journaled so that undo can put them back.

import (
	"os"
	"path/filepath"
	"strings"

	"filedo/fsx"
)

type movedFolder struct{ src, dst string }

// moveFolderAction is the plan item action that carries one folder of a
// cross-volume folder move (FILEDO-0566). Files travel as "move" items; these
// items let `apply` make the empty folders too and remove the source tree.
const moveFolderAction = "move-folder"

// planMoveFolderItems turns the folders of a cross-volume move into plan items.
// folders lists parents before children.
func planMoveFolderItems(folders []movedFolder) ([]OperationPlanItem, error) {
	items := make([]OperationPlanItem, 0, len(folders))
	for _, f := range folders {
		srcSnap, err := snapshotPathOnDisk(f.src)
		if err != nil {
			return nil, err
		}
		dstSnap, err := snapshotPathOnDisk(f.dst)
		if err != nil {
			return nil, err
		}
		items = append(items, OperationPlanItem{
			Action:      moveFolderAction,
			Source:      srcSnap,
			Destination: &dstSnap,
		})
	}
	return items, nil
}

// applyMoveFolderItems makes the destination folders of a saved plan and removes
// the source folders that hold nothing but folders, both journaled. It returns
// how many source folders it removed. Items whose source folder is gone are skipped.
func applyMoveFolderItems(items []OperationPlanItem, nextSeq *int, record func([]undoJournalLine) error) (int64, error) {
	var folders, made []movedFolder
	var roots []string
	for _, it := range items {
		if it.Destination == nil {
			continue
		}
		if info, err := os.Lstat(it.Source.Path); err != nil || !info.IsDir() {
			continue
		}
		folders = append(folders, movedFolder{it.Source.Path, it.Destination.Path})
		if !it.Destination.Exists {
			made = append(made, folders[len(folders)-1])
		}
		isRoot := true
		for _, r := range roots {
			if rel, err := filepath.Rel(r, it.Source.Path); err == nil && rel != ".." && !strings.HasPrefix(rel, ".."+string(filepath.Separator)) {
				isRoot = false
				break
			}
		}
		if isRoot {
			roots = append(roots, it.Source.Path)
		}
	}
	if err := createMovedFolders(folders, nextSeq, record); err != nil {
		return 0, err
	}
	takeMovedFolderLooks(made)
	var removed int64
	for _, r := range roots {
		n, err := removeMovedSourceTree(r, nextSeq, record)
		removed += n
		if err != nil {
			return removed, err
		}
	}
	return removed, nil
}

// needsFolderStep reports whether a source tree has folders to move even when
// no file of it is moved: it holds no file, or the destination lacks a folder.
func needsFolderStep(folders []movedFolder, files int) bool {
	if files == 0 {
		return true
	}
	for _, f := range folders {
		if info, err := os.Lstat(f.dst); err != nil || !info.IsDir() {
			return true
		}
	}
	return false
}

// createMovedFolders makes every destination folder, empty ones included.
// folders lists parents before children.
func createMovedFolders(folders []movedFolder, nextSeq *int, record func([]undoJournalLine) error) error {
	var lines []undoJournalLine
	var failed error
	for _, f := range folders {
		missing := missingDirsTopDown(f.dst)
		if err := makeFolder(f.dst); err != nil {
			runItem("failed", f.src, err.Error())
			failed = err
			break
		}
		for _, d := range missing {
			*nextSeq++
			lines = append(lines, undoJournalLine{
				Kind:  undoJournalEntry,
				Seq:   *nextSeq,
				Op:    undoOpCreateDir,
				Phase: undoPhaseDone,
				Dst:   d,
				IsDir: true,
			})
		}
	}
	if len(lines) > 0 {
		if err := record(lines); err != nil && failed == nil {
			failed = err
		}
	}
	return failed
}

// removeMovedSourceTree removes the folders of root that hold nothing but
// folders, and returns how many it removed. They are journaled first: undoing
// a removal that never happened changes nothing.
func removeMovedSourceTree(root string, nextSeq *int, record func([]undoJournalLine) error) (int64, error) {
	var empty []string // children before parents
	var walk func(dir string) bool
	walk = func(dir string) bool {
		entries, err := os.ReadDir(dir)
		if err != nil {
			return false
		}
		removable := true
		for _, e := range entries {
			if !e.IsDir() || !walk(fsx.Child(dir, e.Name())) {
				removable = false
			}
		}
		if removable {
			empty = append(empty, dir)
		}
		return removable
	}
	walk(root)

	lines := make([]undoJournalLine, 0, len(empty))
	for _, d := range empty {
		*nextSeq++
		lines = append(lines, undoJournalLine{
			Kind:  undoJournalEntry,
			Seq:   *nextSeq,
			Op:    undoOpRemoveDir,
			Phase: undoPhaseDone,
			Src:   d,
			IsDir: true,
			Attrs: fsx.FolderLook(d),
		})
	}
	if len(lines) > 0 {
		if err := record(lines); err != nil {
			return 0, err
		}
	}
	var removed int64
	for _, d := range empty {
		if fsx.Remove(d) == nil {
			removed++
		}
	}
	return removed, nil
}
