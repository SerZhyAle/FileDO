//go:build windows

package main

import (
	"archive/zip"
	"encoding/hex"
	"errors"
	"fmt"
	"io"
	"os"
	"path"
	"strings"

	"filedo/inspectrule"
)

// `archive list` with --hash and --read-entry, and the entry matching shared with
// `archive extract` (FILEDO-1609). One open of the zip answers the whole roster
// and the entries asked for; nothing is written to disk.

const (
	reasonEntryMissing   = "entry-missing"
	reasonArchiveMissing = "archive-missing"
)

// openZipForExtract names a missing archive apart from a missing entry.
func openZipForExtract(zipPath string) (*zip.ReadCloser, error) {
	zr, err := openZipRead(zipPath)
	if err != nil && errors.Is(err, os.ErrNotExist) {
		return nil, &jsonRefusalError{code: 11, reason: reasonArchiveMissing, err: err}
	}
	return zr, err
}

// matchArchiveEntry finds one entry by path. The exact name wins; with
// ignoreCase, names that differ from it only in case follow, and more than one
// of those is refused rather than guessed.
func matchArchiveEntry(files []*zip.File, raw string, ignoreCase bool) (*zip.File, error) {
	if hit := findArchiveEntry(files, raw); hit != nil || !ignoreCase {
		return hit, nil
	}
	want := strings.TrimPrefix(strings.ReplaceAll(raw, `\`, "/"), "/")
	var hits []*zip.File
	for _, f := range files {
		if strings.EqualFold(strings.TrimPrefix(f.Name, "/"), want) {
			hits = append(hits, f)
		}
	}
	switch len(hits) {
	case 0:
		return nil, nil
	case 1:
		return hits[0], nil
	}
	return nil, &jsonRefusalError{code: 10, reason: reasonAmbiguous,
		err: fmt.Errorf("%d entries differ from %q only in letter case, such as %q and %q; give the exact name", len(hits), raw, hits[0].Name, hits[1].Name)}
}

// globArchiveEntries picks the file entries a pattern with * or ? names. A
// pattern without a slash is held against the file name alone.
func globArchiveEntries(files []*zip.File, pattern string, ignoreCase bool) []*zip.File {
	pattern = strings.TrimPrefix(strings.ReplaceAll(pattern, `\`, "/"), "/")
	if ignoreCase {
		pattern = strings.ToLower(pattern)
	}
	baseOnly := !strings.Contains(pattern, "/")
	var out []*zip.File
	for _, f := range files {
		if strings.HasSuffix(f.Name, "/") {
			continue
		}
		name := strings.TrimPrefix(strings.ReplaceAll(f.Name, `\`, "/"), "/")
		if baseOnly {
			name = path.Base(name)
		}
		if ignoreCase {
			name = strings.ToLower(name)
		}
		if inspectrule.Glob(pattern, name) {
			out = append(out, f)
		}
	}
	return out
}

// archiveReadFailure judges why one entry was not read or hashed. A broken entry
// is also recorded as a defect of the run.
func archiveReadFailure(zipPath string, hit *zip.File, rerr error) (err error, reason string, code int, broken bool) {
	var jr *jsonRefusalError
	var ec *exitClassError
	if archiveEntryBroken(rerr) && !errors.As(rerr, &jr) && !errors.As(rerr, &ec) {
		msg := fmt.Sprintf("%s: the entry %s is broken: %v", zipPath, hit.Name, rerr)
		runDefect("corrupt-entry", msg, map[string]interface{}{"entry": hit.Name})
		return defectf("%s", msg), "corrupt-entry", 1, true
	}
	code = failureExitCode(rerr)
	reason = jsonRefusalReason(rerr)
	if reason == "" {
		switch {
		case errors.Is(rerr, zip.ErrAlgorithm):
			reason = "unsupported"
		case code == 10:
			reason = reasonBadArgument
		case code == 11:
			reason = "target-missing"
		}
	}
	return rerr, reason, code, false
}

// hashArchiveEntry digests one entry, holding it to its recorded size and CRC-32.
func hashArchiveEntry(f *zip.File, algo string, run *archiveExtractRun) (string, error) {
	if f.Flags&1 != 0 {
		return "", fmt.Errorf("%w: the entry is encrypted", zip.ErrAlgorithm)
	}
	sum, err := newHasher(algo)
	if err != nil {
		return "", err
	}
	rc, err := f.Open()
	if err != nil {
		return "", err
	}
	defer rc.Close()
	var src io.Reader = rc
	if run != nil {
		src = archiveReader{rc, run}
	}
	if _, err := copyZipEntry(sum, src, f); err != nil {
		return "", err
	}
	return formatHashHex(algo, hex.EncodeToString(sum.Sum(nil))), nil
}

// runArchiveListInspect adds checksums to the roster and reads the asked entries.
func runArchiveListInspect(o *archiveEntryOpts, zr *zip.ReadCloser, rows []archiveEntryRow, total uint64) error {
	var failed, broken, read, filesFailed, hashed, outputBytes int
	var firstErr error
	note := func(err error, isBroken bool) {
		failed++
		if isBroken {
			broken++
		}
		if firstErr == nil {
			firstErr = err
		}
	}
	stop := guardBudgetStop()
	stopped := func() error {
		if guardTimeBudgetExpired() && !runStopRequested() {
			return guardBudgetErr("the archive was not fully read")
		}
		return backupStopped("the archive was not fully read")
	}

	if o.hashAlgo != "" {
		var sizeAll int64
		for _, f := range zr.File {
			sizeAll = min(sizeAll+zipEntrySize(f), 1<<61)
		}
		reading := &archiveExtractRun{stop: stop, progress: startJobProgress("Hashing", int64(len(zr.File)), sizeAll)}
		for i, f := range zr.File {
			if stop() {
				return stopped()
			}
			reading.doneItems = int64(i)
			if rows[i].Dir {
				continue
			}
			digest, herr := hashArchiveEntry(f, o.hashAlgo, reading)
			if errors.Is(herr, errRunStopped) {
				return stopped()
			}
			if herr != nil {
				err, reason, code, isBroken := archiveReadFailure(o.zipPath, f, herr)
				rows[i].Error, rows[i].Reason, rows[i].ExitCode = formatCLIError(err), reason, code
				note(err, isBroken)
				continue
			}
			rows[i].Hash = digest
			if o.hashAlgo == "sha256" {
				rows[i].Sha256 = digest
			}
			hashed++
		}
		reading.progress.Finish(int64(len(zr.File)), reading.doneBytes)
		runData("hashAlgorithm", o.hashAlgo)
		runNumber("hashedEntries", hashed)
	}

	runNumber("entryCount", len(rows))
	runData("archive", o.zipPath)
	runData("entries", rows)
	fmt.Print(formatArchiveList(o.zipPath, rows, total))
	if o.hashAlgo != "" && !jsonOutputMode {
		fmt.Printf("Checksums (%s):\n", o.hashAlgo)
		for _, r := range rows {
			switch {
			case r.Hash != "":
				fmt.Printf("  %s  %s\n", r.Hash, r.Path)
			case r.Error != "":
				fmt.Printf("  Not hashed: %s - %s\n", r.Path, r.Error)
			}
		}
	}

	if len(o.readEntries) > 0 {
		files := []map[string]interface{}{}
		maxBytes := archiveTextMaxBytes(o)
		left := maxBytes
		done := map[*zip.File]bool{}
		fail := func(name string, err error, reason string, code int, isBroken bool) {
			filesFailed++
			note(err, isBroken)
			entry := map[string]interface{}{"entry": name, "error": formatCLIError(err), "exitCode": code}
			if reason != "" {
				entry["reason"] = reason
			}
			files = append(files, entry)
			if !jsonOutputMode {
				fmt.Printf("Not read: %s\n  %s\n", name, entry["error"])
			}
		}
		for _, pattern := range o.readEntries {
			if stop() {
				return stopped()
			}
			hit, merr := matchArchiveEntry(zr.File, pattern, o.ignoreCase)
			if merr != nil {
				fail(pattern, merr, jsonRefusalReason(merr), failureExitCode(merr), false)
				continue
			}
			var hits []*zip.File
			if hit != nil {
				hits = []*zip.File{hit}
			} else if strings.ContainsAny(pattern, "*?") {
				hits = globArchiveEntries(zr.File, pattern, o.ignoreCase)
			}
			if len(hits) == 0 {
				merr = &jsonRefusalError{code: 11, reason: reasonEntryMissing,
					err: fmt.Errorf("archive list: entry %q is not in %s", pattern, o.zipPath)}
				fail(pattern, merr, reasonEntryMissing, 11, false)
				continue
			}
			for _, f := range hits {
				if done[f] {
					continue
				}
				done[f] = true
				row, used, output, rerr := readArchiveRow(f, o, maxBytes, left)
				if rerr != nil {
					err, reason, code, isBroken := archiveReadFailure(o.zipPath, f, rerr)
					fail(f.Name, err, reason, code, isBroken)
					continue
				}
				left -= used
				outputBytes += output
				read++
				files = append(files, row)
				if !jsonOutputMode {
					printArchiveRow(row)
				}
			}
		}
		runData("files", files)
		runNumber("filesRead", read)
		runNumber("filesFailed", filesFailed)
		runNumber("outputBytes", outputBytes)
	}

	switch {
	case broken > 0:
		return recordedDefectError{defectf("archive list: %d entr(ies) were not read or hashed (%d broken); first: %v", failed, broken, firstErr)}
	case firstErr != nil:
		return &jsonRefusalError{
			code:        failureExitCode(firstErr),
			reason:      jsonRefusalReason(firstErr),
			allowOption: jsonRefusalAllowOption(firstErr),
			err:         fmt.Errorf("archive list: %d entr(ies) were not read or hashed; first: %w", failed, firstErr),
		}
	}
	return nil
}
