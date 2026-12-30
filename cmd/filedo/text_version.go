//go:build windows

package main

import (
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"fmt"
	"io"
	"os"
	"strings"
	"time"

	"filedo/servwire"
)

const (
	versionTokenPrefix      = "sha256:"
	versionTokenMissing     = "missing"
	versionChangeModified   = "modified"
	versionChangeDeleted    = "deleted"
	versionChangeCreated    = "created"
	versionMismatchNextHint = "Re-read the file with read-text to inspect the current content and version token, then redo your edit."
)

func fileVersionFromBytes(raw []byte) string {
	sum := sha256.Sum256(raw)
	return versionTokenPrefix + hex.EncodeToString(sum[:])
}

func fileVersionFromSHA256Hex(hexSum string) string {
	return versionTokenPrefix + strings.ToLower(hexSum)
}

func parseExpectVersion(raw string) (string, error) {
	s := strings.TrimSpace(raw)
	if s == versionTokenMissing {
		return versionTokenMissing, nil
	}
	if strings.HasPrefix(s, versionTokenPrefix) {
		hexPart := s[len(versionTokenPrefix):]
		if len(hexPart) == 64 {
			valid := true
			for i := 0; i < len(hexPart); i++ {
				c := hexPart[i]
				if !((c >= '0' && c <= '9') || (c >= 'a' && c <= 'f') || (c >= 'A' && c <= 'F')) {
					valid = false
					break
				}
			}
			if valid {
				return versionTokenPrefix + strings.ToLower(hexPart), nil
			}
		}
	}
	return "", &jsonRefusalError{
		code:   10,
		reason: reasonBadArgument,
		err:    fmt.Errorf("invalid expected version %q: expected sha256:<64-hex> or missing", raw),
	}
}

func hashFileVersionOnDisk(abs string) (version string, size int64, modTime time.Time, err error) {
	f, err := openShared(abs)
	if err != nil {
		return "", 0, time.Time{}, err
	}
	defer f.Close()
	info, err := f.Stat()
	if err != nil {
		return "", 0, time.Time{}, err
	}
	h := sha256.New()
	n, err := io.Copy(h, f)
	if err != nil {
		return "", 0, time.Time{}, err
	}
	return fileVersionFromSHA256Hex(hex.EncodeToString(h.Sum(nil))), n, info.ModTime(), nil
}

func fileVersionFromFile(abs string) (string, error) {
	version, _, _, err := hashFileVersionOnDisk(abs)
	return version, err
}

type fileVersionMismatch struct {
	Path             string
	ExpectedVersion  string
	ActualVersion    string
	ActualSizeBytes  *int64
	ActualModTime    string
	ChangeKind       string
	OtherSessions    []servwire.FileActivityPeer
	OtherSessionHint string
}

// enrichActivity queries cross-session file activity (without recording a touch)
// and appends any hint to the refusal error message.
func (m *fileVersionMismatch) enrichActivity(verr error) error {
	if m == nil {
		return verr
	}
	peers := queryFileActivityPeers(m.Path)
	if len(peers) == 0 {
		return verr
	}
	m.OtherSessions = peers
	m.OtherSessionHint = formatOtherSessionHint(peers, m.ActualVersion)
	if m.OtherSessionHint == "" {
		return verr
	}
	var jr *jsonRefusalError
	if errors.As(verr, &jr) {
		cp := *jr
		cp.err = fmt.Errorf("%s; %s", jr.err.Error(), m.OtherSessionHint)
		return &cp
	}
	return fmt.Errorf("%w; %s", verr, m.OtherSessionHint)
}

func (m *fileVersionMismatch) recordRunData() {
	runData("path", m.Path)
	runData("expectedVersion", m.ExpectedVersion)
	runData("actualVersion", m.ActualVersion)
	runData("changeKind", m.ChangeKind)
	if m.ActualSizeBytes != nil {
		runData("actualSizeBytes", *m.ActualSizeBytes)
	}
	if m.ActualModTime != "" {
		runData("actualModTime", m.ActualModTime)
	}
	if len(m.OtherSessions) > 0 {
		runData("otherSessions", m.OtherSessions)
	}
	nextHint := versionMismatchNextHint
	if m.OtherSessionHint != "" {
		runData("otherSessionHint", m.OtherSessionHint)
		nextHint = fmt.Sprintf("%s (%s)", versionMismatchNextHint, m.OtherSessionHint)
	}
	runNext(outcomeNext{Hint: nextHint})
}

func checkExpectedFileVersion(abs, expected string) (*fileVersionMismatch, error) {
	expected, err := parseExpectVersion(expected)
	if err != nil {
		return nil, err
	}
	deletedMismatch := func() (*fileVersionMismatch, error) {
		if expected == versionTokenMissing {
			return nil, nil
		}
		return &fileVersionMismatch{
			Path:            abs,
			ExpectedVersion: expected,
			ActualVersion:   versionTokenMissing,
			ChangeKind:      versionChangeDeleted,
		}, &jsonRefusalError{
			code:   12,
			reason: reasonSourceChanged,
			err:    fmt.Errorf("write-text refused %q: the file changed after you read it (deleted on disk; expected %s, actual missing)", abs, expected),
		}
	}

	info, serr := os.Lstat(abs)
	if serr != nil {
		if errors.Is(serr, os.ErrNotExist) {
			return deletedMismatch()
		}
		return nil, preRunError(fmt.Errorf("write-text: cannot inspect %q: %w", abs, serr))
	}
	if isInspectReparseLink(abs, info) {
		return nil, &jsonRefusalError{
			code:   12,
			reason: reasonProtectedTarget,
			err:    fmt.Errorf("refusing reparse point %q (junction/symlink/mount point)", abs),
		}
	}
	if info.IsDir() {
		return nil, &jsonRefusalError{
			code:   10,
			reason: reasonConflict,
			err:    fmt.Errorf("write-text refused %q: target is a folder", abs),
		}
	}
	if !info.Mode().IsRegular() {
		return nil, &jsonRefusalError{
			code:   10,
			reason: reasonConflict,
			err:    fmt.Errorf("write-text refused %q: target is not a regular file", abs),
		}
	}

	actualVer, actualSize, modTime, herr := hashFileVersionOnDisk(abs)
	if herr != nil {
		if errors.Is(herr, os.ErrNotExist) {
			return deletedMismatch()
		}
		return nil, preRunError(fmt.Errorf("write-text: cannot read %q for version check: %w", abs, herr))
	}
	if actualVer == expected {
		return nil, nil
	}

	changeKind := versionChangeModified
	if expected == versionTokenMissing {
		changeKind = versionChangeCreated
	}
	var msg error
	if changeKind == versionChangeCreated {
		msg = fmt.Errorf("write-text refused %q: the file changed after you read it (created on disk: %d bytes, version %s; expected missing)", abs, actualSize, actualVer)
	} else {
		msg = fmt.Errorf("write-text refused %q: the file changed after you read it (modified on disk: %d bytes, version %s; expected %s)", abs, actualSize, actualVer, expected)
	}
	return &fileVersionMismatch{
		Path:            abs,
		ExpectedVersion: expected,
		ActualVersion:   actualVer,
		ActualSizeBytes: &actualSize,
		ActualModTime:   modTime.Format(time.RFC3339Nano),
		ChangeKind:      changeKind,
	}, &jsonRefusalError{
		code:   12,
		reason: reasonSourceChanged,
		err:    msg,
	}
}
