//go:build !windows

package backupzip

import (
	"io"
	"os"
)

// isBusy has no sharing violations to report off Windows.
func isBusy(error) bool { return false }

// openDenyWrite opens a file for reading; only Windows enforces share modes.
func openDenyWrite(path string) (io.ReadCloser, error) {
	f, err := os.Open(path)
	if err != nil {
		return nil, err
	}
	return f, nil
}
