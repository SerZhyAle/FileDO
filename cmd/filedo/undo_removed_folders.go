package main

import "os"

// removedFolder is an empty folder that a command took away, with the attributes it had.
type removedFolder struct {
	path string
	look uint32
}

// removedFolderLines are the journal lines that let undo make the folders again.
// They are numbered from lastSeq+1.
func removedFolderLines(removed []removedFolder, lastSeq int) []undoJournalLine {
	lines := make([]undoJournalLine, 0, len(removed))
	for i, d := range removed {
		lines = append(lines, undoJournalLine{
			Kind:  undoJournalEntry,
			Seq:   lastSeq + i + 1,
			Op:    undoOpRemoveDir,
			Phase: undoPhaseDone,
			Src:   d.path,
			IsDir: true,
			Attrs: d.look,
		})
	}
	return lines
}

// addRemovedFoldersToRun adds folders to a run whose journal is already closed:
// a folder is empty only after its last file has gone.
func addRemovedFoldersToRun(runID int64, removed []removedFolder, lastSeq int) error {
	if len(removed) == 0 {
		return nil
	}
	dir, ok := undoJournalDirNoCreate()
	if !ok {
		return os.ErrNotExist
	}
	return appendUndoLinesToRun(undoRunLogPath(dir, runID), removedFolderLines(removed, lastSeq))
}
