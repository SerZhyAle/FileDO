//go:build windows

package main

import (
	"archive/zip"
	"errors"
	"slices"
	"time"

	"filedo/backupzip"
)

// `archive extract <zip> --entry <name>` with --text or --base64, answered inside
// a resident process without a child (FILEDO-1662). The rules are those of
// session_file.go: only a complete success is built here.

// sessionMaxArchive is the largest archive opened inside the resident process; a
// test lowers it. Opening reads the whole list of entries, and only the size of
// the file bounds that list, whatever the archive claims. Measured: 3.4 MB of
// 40,000 empty entries takes 12 ms here and 22 ms in a child.
var sessionMaxArchive int64 = 4 << 20

// sessionArchiveRead answers `archive <args>` when args are the `extract` form that
// reads entries into the answer. A form that writes files is never answered here.
func sessionArchiveRead(args []string, workDir string, cancelled func() bool) (ans machineAnswer, answered, wasStopped bool) {
	defer leaveToChild(&ans, &answered, &wasStopped)
	startedAt := time.Now()
	if len(args) == 0 || args[0] != "extract" {
		return machineAnswer{}, false, false
	}
	o, err := parseArchiveEntryArgs(args)
	if err != nil || (!o.text && !o.base64) || o.entriesFrom != "" || slices.ContainsFunc(o.entries, isNoHistToken) {
		return machineAnswer{}, false, false
	}
	path, ok := sessionPath(o.zipPath, workDir)
	if !ok {
		return machineAnswer{}, false, false
	}
	if info, ok := sessionLocalFile(path); !ok || info.Size() > sessionMaxArchive {
		return machineAnswer{}, false, false
	}
	if cancelled() {
		return machineAnswer{}, true, true
	}

	// Without the wait and the search for the holder that the command makes for a
	// locked file.
	in, err := inspectOpen(path)
	if err != nil {
		return machineAnswer{}, false, false
	}
	defer in.Close()
	info, err := in.Stat()
	if err != nil || info.Size() > sessionMaxArchive {
		return machineAnswer{}, false, false
	}
	zr, err := zip.NewReader(in, info.Size())
	if err != nil && !errors.Is(err, zip.ErrInsecurePath) { // as openZip
		return machineAnswer{}, false, false
	}
	backupzip.UseInflater(zr)

	files := make([]map[string]interface{}, 0, len(o.entries))
	maxBytes := archiveTextMaxBytes(o)
	left := maxBytes
	var total int64
	outputBytes := 0
	for _, name := range o.entries {
		if cancelled() {
			return machineAnswer{}, true, true
		}
		hit, merr := matchArchiveEntry(zr.File, name, o.ignoreCase)
		if merr != nil || hit == nil {
			return machineAnswer{}, false, false
		}
		// The recorded size sets the buffer, and copyZipEntry unpacks at most one byte
		// more than it. So these limits hold for the bytes really unpacked, and an entry
		// that is larger or smaller than recorded is an error for the child to report.
		size := zipEntrySize(hit)
		if total += size; size > sessionMaxFile || total > sessionMaxTotal {
			return machineAnswer{}, false, false
		}
		row, used, output, err := readArchiveRow(hit, o, maxBytes, left)
		if err != nil {
			return machineAnswer{}, false, false
		}
		left -= used
		outputBytes += output
		files = append(files, row)
	}
	if cancelled() {
		return machineAnswer{}, true, true
	}
	numbers, data := archiveReadAnswer(path, files, len(files), len(files), 0, outputBytes)
	return sessionDone("archive", startedAt, numbers, data), true, false
}
