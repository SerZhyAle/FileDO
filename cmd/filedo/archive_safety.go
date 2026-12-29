//go:build windows

package main

import (
	"archive/zip"
	"bytes"
	"encoding/binary"
	"errors"
	"fmt"
	"io"
	"math"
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

// archiveRatioBudget enforces a streaming unpacked-byte ceiling during
// extraction when --max-ratio is active, preventing forged headers or
// unknown-size solid entries from writing past limit * totalArchiveBytes.
type archiveRatioBudget struct {
	limit        int64
	archiveBytes int64
	maxBytes     uint64
	used         uint64
	archivePath  string
	refusedEntry string
}

func newArchiveRatioBudget(limit int64, archivePath string, archiveBytes int64) *archiveRatioBudget {
	if limit <= 0 {
		return nil
	}
	if archiveBytes < 0 {
		archiveBytes = 0
	}
	var maxBytes uint64
	if archiveBytes > 0 {
		uLimit := uint64(limit)
		uBytes := uint64(archiveBytes)
		if uLimit > math.MaxUint64/uBytes {
			maxBytes = math.MaxUint64
		} else {
			maxBytes = uLimit * uBytes
		}
	}
	return &archiveRatioBudget{
		limit:        limit,
		archiveBytes: archiveBytes,
		maxBytes:     maxBytes,
		archivePath:  archivePath,
	}
}

func (b *archiveRatioBudget) consume(entryName string, n int) error {
	if b == nil || n <= 0 {
		return nil
	}
	add := uint64(n)
	if add > b.maxBytes-b.used {
		b.refusedEntry = entryName
		return &jsonRefusalError{
			code:   12,
			reason: reasonRatioExceeded,
			err: fmt.Errorf("archive extract: %d entr(ies) were refused, the first: %q is expanding more than %d times (--max-ratio); nothing past the limit was written",
				1, entryName, b.limit),
		}
	}
	b.used += add
	return nil
}

func isRatioExceededErr(err error) bool {
	var jr *jsonRefusalError
	return errors.As(err, &jr) && jr.reason == reasonRatioExceeded
}

// checkArchiveSafety refuses the whole run when a picked entry breaks
// --reject-links or --max-ratio. It runs before anything is written and returns
// a streaming unpacked-byte budget when --max-ratio is active.
func checkArchiveSafety(o *archiveEntryOpts, ar archiveReadCloser, archivePath string, picked []archiveEntry) (*archiveRatioBudget, error) {
	if !o.rejectLinks && o.maxRatio == 0 {
		return nil, nil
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
	var knownUnpacked uint64
	var knownOverflow bool
	for _, e := range picked {
		if e.HasUncompressedSize() {
			sz := e.UncompressedSize()
			if sz > math.MaxUint64-knownUnpacked {
				knownOverflow = true
			} else {
				knownUnpacked += sz
			}
		}
		switch {
		case o.rejectLinks && e.IsLink():
			links++
			refuse(e.Name(), "a link entry (--reject-links)", reasonLinkEntry)
		// Divided, not multiplied: a forged header must not overflow the test.
		case o.maxRatio > 0 && e.HasUncompressedSize() && e.HasCompressedSize() && ratioExceeds(e.UncompressedSize(), e.CompressedSize(), o.maxRatio):
			ratios++
			refuse(e.Name(), fmt.Sprintf("expanding more than %d times (--max-ratio)", o.maxRatio), reasonRatioExceeded)
		}
	}
	// Forged or overlapping packed sizes pass the test per entry; no honest
	// entries hold more packed bytes together than the archive file has.
	var budget *archiveRatioBudget
	if o.maxRatio > 0 {
		archiveBytes, err := ar.TotalArchiveBytes()
		if err != nil {
			return nil, preRunError(err)
		}
		budget = newArchiveRatioBudget(o.maxRatio, archivePath, archiveBytes)
		if ratios == 0 && (knownOverflow || knownUnpacked > budget.maxBytes) {
			ratios++
			refuse(archivePath, fmt.Sprintf("expanding more than %d times as a whole (--max-ratio)", o.maxRatio), reasonRatioExceeded)
		}
	}
	if links+ratios == 0 {
		return budget, nil
	}
	runNumber("refusedEntries", links+ratios)
	reason := reasonLinkEntry
	if links == 0 {
		reason = reasonRatioExceeded
	}
	return nil, &jsonRefusalError{code: 12, reason: reason,
		err: fmt.Errorf("archive extract: %d entr(ies) were refused, the first: %s; nothing was written", links+ratios, first)}
}

func ratioExceeds(unpacked, packed uint64, limit int64) bool {
	if packed == 0 {
		return unpacked > 0
	}
	q := unpacked / packed
	return q > uint64(limit) || (q == uint64(limit) && unpacked%packed != 0)
}
