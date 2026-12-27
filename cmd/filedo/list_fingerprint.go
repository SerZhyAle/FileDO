//go:build windows

package main

import (
	"crypto/sha256"
	"encoding/hex"
	"sort"
	"strconv"
	"strings"
	"time"

	"golang.org/x/sys/windows"

	"filedo/fsx"
)

// `list --fingerprint` (FILEDO-1733): a deterministic, versioned SHA-256 over
// the sorted matched rows:
//   - plain:  root\trel\tsizeBytes\tmodTimeUtcTicks
//   - --hash: root\trel\thash
//
// The plain form cannot detect a restore or in-place edit that puts both size
// and modification time back. It is marked weak on FAT/exFAT and network shares,
// where callers should pass --hash. Incomplete listings emit no fingerprint.

const (
	listFingerprintPrefix  = "fp1:"
	unixEpochToDotNetTicks = int64(621355968000000000)
)

// listRootWeaknessFn is a test seam for root weakness detection.
var listRootWeaknessFn = listRootWeakness

func utcTicks(t time.Time) int64 {
	u := t.UTC()
	return u.Unix()*10_000_000 + int64(u.Nanosecond()/100) + unixEpochToDotNetTicks
}

// computeListFingerprint computes the fp1: SHA-256 over sorted rows.
func computeListFingerprint(o *listOpts, base string, rows []listFileEntry) string {
	lines := make([]string, len(rows))
	for i, e := range rows {
		root := e.Root
		if root == "" {
			root = base
		}
		if o.hashAlgo != "" {
			lines[i] = root + "\t" + e.Path + "\t" + e.Hash
		} else {
			lines[i] = root + "\t" + e.Path + "\t" + strconv.FormatInt(e.SizeBytes, 10) + "\t" + strconv.FormatInt(utcTicks(e.ModAt), 10)
		}
	}
	sort.Strings(lines)
	h := sha256.New()
	for _, line := range lines {
		_, _ = h.Write([]byte(line))
		_, _ = h.Write([]byte{'\n'})
	}
	return listFingerprintPrefix + hex.EncodeToString(h.Sum(nil))
}

// applyListFingerprint fills res.fingerprint and, for the plain size+mtime form,
// marks it weak when any listed root sits on FAT/exFAT or a network share.
func applyListFingerprint(o *listOpts, base string, roots []string, res *listResult) {
	res.fingerprint = computeListFingerprint(o, base, res.shown)
	res.fingerprintWeak = false
	res.fingerprintWeakReasons = nil
	if o.hashAlgo != "" {
		return
	}
	if len(roots) == 0 && base != "" {
		roots = []string{base}
	}
	seen := map[string]bool{}
	var reasons []string
	for _, r := range roots {
		reason := listRootWeaknessFn(r)
		if reason != "" && !seen[reason] {
			seen[reason] = true
			reasons = append(reasons, reason)
		}
	}
	if len(reasons) > 0 {
		sort.Strings(reasons)
		res.fingerprintWeak = true
		res.fingerprintWeakReasons = reasons
	}
}

// listRootWeakness returns a lowercase reason token when root's timestamps
// cannot be trusted for a plain size+mtime fingerprint ("network", "exfat",
// "fat", "fat12", "fat16", "fat32"), or "" otherwise.
func listRootWeakness(root string) string {
	if root == "" {
		return ""
	}
	if waitIsNetworkPath(root) {
		return "network"
	}
	vol, err := fsx.VolumePathName(root)
	if err != nil || vol == "" {
		return ""
	}
	if !strings.HasSuffix(vol, `\`) {
		vol += `\`
	}
	ptr, err := windows.UTF16PtrFromString(vol)
	if err != nil {
		return ""
	}
	var fsName [windows.MAX_PATH + 1]uint16
	if err := windows.GetVolumeInformation(ptr, nil, 0, nil, nil, nil, &fsName[0], uint32(len(fsName))); err != nil {
		return ""
	}
	fs := strings.ToUpper(strings.TrimSpace(windows.UTF16ToString(fsName[:])))
	switch fs {
	case "EXFAT":
		return "exfat"
	case "FAT", "FAT12", "FAT16", "FAT32":
		return strings.ToLower(fs)
	}
	return ""
}
