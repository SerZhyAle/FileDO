package main

import (
	"errors"
	"os"
	"path/filepath"
	"strings"

	"filedo/backupzip"
	"filedo/fsx"
)

// The `backup` tokens whose finding names the entry it is about, in
// details.file - the only path in details (CLI-EVENT-STREAM 0.22 items S-U,
// FILEDO-0600; 0.27 item AB, FILEDO-1404). reasonFileInUse is in
// refusal_reason.go.
const (
	reasonFileChanged     = "file-changed"
	reasonNameUnsupported = "name-unsupported"
)

// backupFileDetails is the `details` of such a finding: the token and, when the
// path is known, the absolute path without the long-path prefix.
func backupFileDetails(reason, path string) map[string]interface{} {
	details := map[string]interface{}{"reason": reason}
	if path != "" {
		details["file"] = backupEventPath(path)
	}
	return details
}

// leftOutToken is the token of an entry the backup left out.
func leftOutToken(leftOutReason string) string {
	switch leftOutReason {
	case backupzip.LeftOutChanged:
		return reasonFileChanged
	case backupzip.LeftOutName:
		return reasonNameUnsupported
	}
	return reasonFileInUse
}

func backupEventPath(p string) string {
	switch {
	case strings.HasPrefix(p, `\\?\UNC\`):
		p = `\\` + p[len(`\\?\UNC\`):]
	case strings.HasPrefix(p, `\\?\`) && len(p) > 5 && p[5] == ':':
		p = p[len(`\\?\`):]
	}
	// filepath.Abs drops a trailing dot or space, which is the very thing a
	// name-unsupported path has to keep.
	if filepath.IsAbs(p) {
		return filepath.Clean(p)
	}
	if abs, err := fsx.Abs(p); err == nil {
		return abs
	}
	return p
}

// backupOffendingFile marks the error that ends a `backup` with its token and
// the file it is about. An error that already carries a token keeps it, and a
// full volume keeps its own (rule 17); exit class and message are unchanged.
func backupOffendingFile(err error) error {
	if err == nil || reasonDetails(err) != nil || isDiskFullError(err) {
		return err
	}
	var reason, path string
	switch {
	case isFileInUseError(err):
		reason, path = reasonFileInUse, inUsePath(err)
	case errors.Is(err, backupzip.ErrChanged):
		reason, path = reasonFileChanged, backupzip.ChangedPath(err)
	default:
		return err
	}
	details := backupFileDetails(reason, path)
	delete(details, "reason")
	return withReason(err, reason, details)
}

// inUsePath is the path carried by the failing call in err's chain, or "". Of a
// rename's two names, the destination is the held one when it already stands.
func inUsePath(err error) string {
	var lock *lockConflictError
	if errors.As(err, &lock) && lock.Path != "" {
		return lock.Path
	}
	var pe *os.PathError
	if errors.As(err, &pe) {
		return pe.Path
	}
	var le *os.LinkError
	if errors.As(err, &le) {
		if _, serr := os.Lstat(le.New); serr == nil {
			return le.New
		}
		return le.Old
	}
	return ""
}
