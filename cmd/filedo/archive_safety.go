//go:build windows

package main

import (
	"archive/zip"
	"bytes"
	"encoding/binary"
	"fmt"
	"io"
	"os"
)

// Link, encryption and split facts of a zip, and the --reject-links and
// --max-ratio preflight of `archive extract` (FILEDO-1620).

const (
	reasonLinkEntry     = "link-entry"
	reasonRatioExceeded = "ratio-exceeded"
)

// zipEntryIsLink reports whether the external attributes name a Unix symlink or
// a Windows reparse point. The creator system is not trusted: it is one more
// byte the writer of a hostile zip chooses.
func zipEntryIsLink(f *zip.File) bool {
	const unixTypeMask, unixSymlink, dosReparsePoint = 0xF000, 0xA000, 0x400
	return (f.ExternalAttrs>>16)&unixTypeMask == unixSymlink || f.ExternalAttrs&dosReparsePoint != 0
}

func zipEntryEncrypted(f *zip.File) bool { return f.Flags&1 != 0 }

// zipIsSplit reports whether the archive is one volume of a split set: its
// end-of-directory record (or the zip64 locator) names more than one disk.
// archive/zip does not expose disk numbers. A file that cannot be read this way
// answers false; opening it has its own errors.
func zipIsSplit(path string) bool {
	const endLen, locatorLen = 22, 20
	in, err := inspectOpen(path)
	if err != nil {
		return false
	}
	defer in.Close()
	st, err := in.Stat()
	if err != nil {
		return false
	}
	n := min(st.Size(), endLen+0xFFFF+locatorLen)
	tail := make([]byte, n)
	if _, err := in.ReadAt(tail, st.Size()-n); err != nil && err != io.EOF {
		return false
	}
	// The last record whose comment reaches no further than the file.
	for i := len(tail) - endLen; i >= 0; i-- {
		if !bytes.HasPrefix(tail[i:], []byte("PK\x05\x06")) ||
			i+endLen+int(binary.LittleEndian.Uint16(tail[i+20:])) > len(tail) {
			continue
		}
		disk := binary.LittleEndian.Uint16(tail[i+4:])
		if disk != 0xFFFF {
			return disk != 0
		}
		j := i - locatorLen
		return j >= 0 && bytes.HasPrefix(tail[j:], []byte("PK\x06\x07")) && binary.LittleEndian.Uint32(tail[j+16:]) > 1
	}
	return false
}

// checkArchiveSafety refuses the whole run when a picked entry breaks
// --reject-links or --max-ratio. It runs before anything is written.
func checkArchiveSafety(o *archiveEntryOpts, zipPath string, picked []*zip.File) error {
	if !o.rejectLinks && o.maxRatio == 0 {
		return nil
	}
	var links, ratios int
	var first string
	refuse := func(name, why, code string) {
		if first == "" {
			first = fmt.Sprintf("%q is %s", name, why)
		}
		runItemWithReasonCode("refused", name, why, code)
		fmt.Printf("Refused: %s is %s\n", name, why)
	}
	var unpacked float64
	for _, f := range picked {
		unpacked += float64(f.UncompressedSize64)
		switch {
		case o.rejectLinks && zipEntryIsLink(f):
			links++
			refuse(f.Name, "a link entry (--reject-links)", reasonLinkEntry)
		// Divided, not multiplied: a forged header must not overflow the test.
		case o.maxRatio > 0 && ratioExceeds(f.UncompressedSize64, f.CompressedSize64, o.maxRatio):
			ratios++
			refuse(f.Name, fmt.Sprintf("expanding more than %d times (--max-ratio)", o.maxRatio), reasonRatioExceeded)
		}
	}
	// Forged or overlapping packed sizes pass the test per entry; no honest
	// entries hold more packed bytes together than the archive file has.
	if o.maxRatio > 0 && ratios == 0 {
		st, err := os.Stat(zipPath)
		if err != nil {
			return preRunError(err)
		}
		if unpacked > float64(o.maxRatio)*float64(st.Size()) {
			ratios++
			refuse(zipPath, fmt.Sprintf("expanding more than %d times as a whole (--max-ratio)", o.maxRatio), reasonRatioExceeded)
		}
	}
	if links+ratios == 0 {
		return nil
	}
	runNumber("refusedEntries", links+ratios)
	reason := reasonLinkEntry
	if links == 0 {
		reason = reasonRatioExceeded
	}
	return &jsonRefusalError{code: 12, reason: reason,
		err: fmt.Errorf("archive extract: %d entr(ies) were refused, the first: %s; nothing was written", links+ratios, first)}
}

func ratioExceeds(unpacked, packed uint64, limit int64) bool {
	if packed == 0 {
		return unpacked > 0
	}
	q := unpacked / packed
	return q > uint64(limit) || (q == uint64(limit) && unpacked%packed != 0)
}
