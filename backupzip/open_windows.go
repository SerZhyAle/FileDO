//go:build windows

package backupzip

import (
	"errors"
	"io"
	"os"
	"strings"
	"syscall"
)

// isBusy reports a sharing violation (32) or a lock violation (33): another
// program holds the file so that it cannot be read now.
func isBusy(err error) bool {
	return errors.Is(err, syscall.Errno(32)) || errors.Is(err, syscall.Errno(33))
}

// openDenyWrite opens a file for reading while sharing read and delete access
// only, so no other program can write to it while it is read. A program that
// already holds it open for writing makes the open fail with a sharing
// violation (CLI-EVENT-STREAM 0.21 item P).
func openDenyWrite(path string) (io.ReadCloser, error) {
	p, err := syscall.UTF16PtrFromString(extendedPath(path))
	if err != nil {
		return nil, &os.PathError{Op: "open", Path: path, Err: err}
	}
	const fileFlagSequentialScan = 0x08000000
	h, err := syscall.CreateFile(p, syscall.GENERIC_READ, syscall.FILE_SHARE_READ|syscall.FILE_SHARE_DELETE, nil,
		syscall.OPEN_EXISTING, syscall.FILE_ATTRIBUTE_NORMAL|fileFlagSequentialScan, 0)
	if err != nil {
		return nil, &os.PathError{Op: "open", Path: path, Err: err}
	}
	return os.NewFile(uintptr(h), path), nil
}

// extendedPath gives a long absolute path the \\?\ prefix CreateFile needs
// past MAX_PATH; os.Open does the same for itself.
func extendedPath(p string) string {
	if len(p) < 248 || strings.HasPrefix(p, `\\?\`) {
		return p
	}
	if strings.HasPrefix(p, `\\`) {
		return `\\?\UNC\` + p[2:]
	}
	if len(p) >= 3 && p[1] == ':' && (p[2] == '\\' || p[2] == '/') {
		return `\\?\` + strings.ReplaceAll(p, "/", `\`)
	}
	return p
}
