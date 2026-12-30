package main

import (
	"archive/zip"
	"errors"
	"fmt"

	"filedo/backupzip"
)

// openZip opens a zip for reading, waiting for a program that holds it as
// --retry-locked allows. An insecure entry name is not an error here: the
// callers screen the names and refuse them in their own words.
func openZip(path string) (*zip.ReadCloser, error) {
	var zr *zip.ReadCloser
	err := withLockRetry(nil, path, func() error {
		var oerr error
		zr, oerr = backupzip.OpenReader(path)
		if errors.Is(oerr, zip.ErrInsecurePath) {
			return nil
		}
		return oerr
	})
	if err != nil {
		return nil, err
	}
	return zr, nil
}

// zipOpenError judges why a zip did not open. Bytes that are not a zip are a
// defect of the file, exit 1; a file that is missing, held by a program or out
// of reach proves nothing about its bytes, and keeps the class of its error
// (FILEDO-0995). tail follows the reason, such as "; nothing was written".
func zipOpenError(path string, err error, tail string) error {
	if backupzip.IsCorruptZip(err) {
		runNext(outcomeNext{Hint: "The file is cut short, damaged or not a ZIP archive: get a fresh copy of it, or make it again from the source."})
		return defectf("%s is not a zip archive that can be read (%v)%s", path, err, tail)
	}
	return preRunError(fmt.Errorf("the archive %s cannot be read: %w", path, err))
}
