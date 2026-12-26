package main

import (
	"fmt"
	"os"
	"path/filepath"
	"strings"
)

// fileInPlaceOfFolder returns the file that holds the name of dir or of one of
// its parents, or "" when nothing is in the way. Windows answers "path not
// found" for everything below such a file, so the error alone reads as a
// missing target (FILEDO-1388).
func fileInPlaceOfFolder(dir string) string {
	for p := filepath.Clean(dir); ; {
		if fi, err := os.Stat(p); err == nil {
			if fi.IsDir() {
				return ""
			}
			return p
		} else if !os.IsNotExist(err) {
			return ""
		}
		up := filepath.Dir(p)
		if up == p {
			return ""
		}
		p = up
	}
}

func fileInPlaceText(file string) string {
	return fmt.Sprintf("destination %q is a file and the source has a folder there", file)
}

// folderMakeError words a failed folder creation: a file in the way is a
// conflict, everything else stays what Windows said.
func folderMakeError(dir string, err error) error {
	if file := fileInPlaceOfFolder(dir); file != "" {
		return linkRefusal(10, reasonConflict, "%s", fileInPlaceText(file))
	}
	return fmt.Errorf("cannot create the folder: %w", err)
}

// makeFolder is os.MkdirAll for a destination folder; a file in the way is
// answered as the conflict it is, any other error comes back unchanged.
func makeFolder(dir string) error {
	err := os.MkdirAll(dir, 0o755)
	if err == nil {
		return nil
	}
	if file := fileInPlaceOfFolder(dir); file != "" {
		return linkRefusal(10, reasonConflict, "%s", fileInPlaceText(file))
	}
	return err
}

// folderClashCache asks fileInPlaceOfFolder once per folder: an archive names
// the same one for every file in it.
type folderClashCache map[string]string

func newFolderClashCache() folderClashCache { return folderClashCache{} }

func (c folderClashCache) file(dir string) string {
	key := strings.ToLower(dir)
	file, known := c[key]
	if !known {
		file = fileInPlaceOfFolder(dir)
		c[key] = file
	}
	return file
}
