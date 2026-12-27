package main

import (
	"errors"
	"fmt"
	"os"
	"strings"
	"syscall"
)

const targetMissingHint = `Check the path spelling or run "filedo list" on the parent folder.`

var rawWin32SyscallOps = []string{
	"GetFileAttributesEx ",
	"GetFileInformationByHandleEx ",
	"GetFileInformationByHandle ",
	"CreateFile ",
	"FindFirstFile ",
	"FindNextFile ",
	"RemoveDirectory ",
	"DeleteFile ",
	"MoveFileEx ",
	"CreateDirectory ",
	"SetFileAttributes ",
}

// formatCLIError turns an internal Go/Win32 error into a user-facing CLI
// message: Go %q-escaped Windows paths are rendered with single backslashes,
// and raw OS/Win32 syscall wrappers (such as GetFileAttributesEx) are replaced
// with a plain human reason without repeating a path already in the message.
func formatCLIError(err error) string {
	if err == nil {
		return ""
	}
	msg := err.Error()

	var pe *os.PathError
	if errors.As(err, &pe) && pe != nil {
		peStr := pe.Error()
		if idx := strings.Index(msg, peStr); idx >= 0 {
			reason := humanizeOSError(pe.Err)
			prefix := unescapeQuotedWindowsPaths(msg[:idx])
			replacement := reason
			if pe.Path != "" && !strings.Contains(prefix, pe.Path) {
				replacement = fmt.Sprintf(`"%s": %s`, pe.Path, reason)
			}
			msg = msg[:idx] + replacement + msg[idx+len(peStr):]
		}
	}

	var le *os.LinkError
	if errors.As(err, &le) && le != nil {
		leStr := le.Error()
		if idx := strings.Index(msg, leStr); idx >= 0 {
			reason := humanizeOSError(le.Err)
			prefix := unescapeQuotedWindowsPaths(msg[:idx])
			replacement := reason
			if le.Old != "" && !strings.Contains(prefix, le.Old) {
				replacement = fmt.Sprintf(`"%s": %s`, le.Old, reason)
			}
			msg = msg[:idx] + replacement + msg[idx+len(leStr):]
		}
	}

	var se *os.SyscallError
	if errors.As(err, &se) && se != nil {
		seStr := se.Error()
		if idx := strings.Index(msg, seStr); idx >= 0 {
			reason := humanizeOSError(se.Err)
			msg = msg[:idx] + reason + msg[idx+len(seStr):]
		}
	}

	msg = unescapeQuotedWindowsPaths(msg)
	msg = stripRawWin32SyscallPrefix(msg)
	return msg
}

// humanizeOSError maps common OS/Win32 error codes to concise plain-English
// reasons suitable for terminal and JSON messages.
func humanizeOSError(err error) string {
	if err == nil {
		return ""
	}
	var n syscall.Errno
	if errors.As(err, &n) {
		switch n {
		case errFileNotFound, errPathNotFound:
			return "path not found"
		case errInvalidDrive, errNotReady, errNoMediaInDrive, errDeviceNotConnected:
			return "drive or path is not available"
		case errAccessDenied:
			return "access denied"
		case errWriteProtect:
			return "media is write-protected"
		case errSharingViolation, errLockViolation:
			return "file is in use by another program"
		case errDiskFull, errHandleDiskFull, errNotEnoughQuota:
			return "not enough disk space"
		case errInvalidName, errBadPathname:
			return "path syntax is not valid"
		case errBadNetPath, errBadNetName, errNetworkUnreachable, errHostUnreachable,
			errNetnameDeleted, errNetworkAccessDenied, errNetworkBusy,
			errDevNotExist, errUnexpNetErr, errConnectionAborted:
			return "network path is not reachable"
		case errInvalidHandle:
			if isInvalidHandleOnNetwork(err) {
				return "network path is not reachable"
			}
		case errCantAccessFile:
			return "file cannot be accessed by the system"
		}
	}
	if errors.Is(err, os.ErrNotExist) {
		return "path not found"
	}
	if errors.Is(err, os.ErrPermission) {
		return "access denied"
	}
	if errors.Is(err, os.ErrExist) {
		return "path already exists"
	}
	return err.Error()
}

// unescapeQuotedWindowsPaths converts Go %q-escaped Windows path tokens such as
// "C:\\Users\\a" or "\\\\srv\\share\\dir" into single-backslash quoted paths
// ("C:\Users\a", "\\srv\share\dir") while leaving non-path tokens and already
// single-backslash paths untouched.
func unescapeQuotedWindowsPaths(s string) string {
	if !strings.Contains(s, `\\`) {
		return s
	}
	var b strings.Builder
	b.Grow(len(s))
	i := 0
	for i < len(s) {
		if s[i] != '"' {
			b.WriteByte(s[i])
			i++
			continue
		}
		// Find matching closing quote respecting backslash escapes.
		j := i + 1
		for j < len(s) {
			if s[j] == '\\' && j+1 < len(s) {
				j += 2
				continue
			}
			if s[j] == '"' {
				break
			}
			j++
		}
		if j >= len(s) {
			b.WriteString(s[i:])
			break
		}
		inner := s[i+1 : j]
		if unescaped, ok := unescapeGoQuotedWindowsPath(inner); ok {
			b.WriteByte('"')
			b.WriteString(unescaped)
			b.WriteByte('"')
		} else {
			b.WriteString(s[i : j+1])
		}
		i = j + 1
	}
	return b.String()
}

// unescapeGoQuotedWindowsPath returns the single-backslash path when inner is
// the interior of a Go %q-quoted Windows path (every backslash is doubled as \\
// with no other escape sequences).
func unescapeGoQuotedWindowsPath(inner string) (string, bool) {
	if !strings.Contains(inner, `\\`) {
		return "", false
	}
	hasNonLeadingPair := false
	for k := 0; k < len(inner); {
		if inner[k] != '\\' {
			k++
			continue
		}
		if k+1 >= len(inner) || inner[k+1] != '\\' {
			// A lone backslash indicates either an already-unescaped path or a
			// non-backslash escape (\n, \t, \", \x..); leave the token intact.
			return "", false
		}
		if k > 0 {
			hasNonLeadingPair = true
		}
		k += 2
	}
	looksLikeEscapedPath := strings.Contains(inner, `:\\`) ||
		strings.HasPrefix(inner, `\\\\`) ||
		hasNonLeadingPair
	if !looksLikeEscapedPath {
		return "", false
	}
	return strings.ReplaceAll(inner, `\\`, `\`), true
}

// stripRawWin32SyscallPrefix is a defensive fallback for errors that lost their
// *os.PathError unwrap chain (e.g. formatted with %v) and still contain a raw
// Win32 syscall name such as "GetFileAttributesEx <path>: <msg>".
func stripRawWin32SyscallPrefix(s string) string {
	for _, op := range rawWin32SyscallOps {
		idx := strings.Index(s, op)
		if idx < 0 {
			continue
		}
		if idx > 0 && s[idx-1] != ' ' {
			continue
		}
		rest := s[idx+len(op):]
		sep := strings.LastIndex(rest, ": ")
		if sep < 0 {
			continue
		}
		pathPart := strings.TrimSpace(rest[:sep])
		tail := strings.TrimSpace(rest[sep+2:])
		reason := humanizeWin32Tail(tail)
		prefix := s[:idx]
		if pathPart != "" && !strings.Contains(prefix, pathPart) {
			s = prefix + fmt.Sprintf(`"%s": %s`, pathPart, reason)
		} else {
			s = prefix + reason
		}
	}
	return s
}

func humanizeWin32Tail(tail string) string {
	low := strings.ToLower(strings.TrimSuffix(strings.TrimSpace(tail), "."))
	switch low {
	case "the system cannot find the file specified",
		"the system cannot find the path specified":
		return "path not found"
	case "access is denied":
		return "access denied"
	case "the process cannot access the file because it is being used by another process":
		return "file is in use by another program"
	default:
		return tail
	}
}

// swallowedQuoteHint names the reason when a path took the next words with it:
// in "C:\some dir\" Windows reads the last two characters as a quote that belongs
// to the name. No Windows name holds a quote, so such a word is never a path.
func swallowedQuoteHint(args []string) string {
	for _, a := range redactCredentialArgs(args) {
		if i := strings.IndexByte(a, '"'); i > 2 && (a[1] == ':' && (a[2] == '\\' || a[2] == '/') || strings.HasPrefix(a, `\\`)) && !strings.ContainsAny(a[2:i], "\r\n:*?<>|") {
			return fmt.Sprintf(`Write %s without the backslash before the closing quote, or double that backslash.`, a[:i])
		}
	}
	return ""
}

// plainTextErrorHint returns a concise next-step hint for plain-text error
// output when a command fails with bad arguments or a missing target, omitting
// duplicates when failureMessage already points the user to filedo help.
func plainTextErrorHint(command string, exitCode int, reason, failureMessage string) string {
	if exitCode == 0 {
		return ""
	}
	lowMsg := strings.ToLower(failureMessage)
	if strings.Contains(lowMsg, "filedo help") ||
		strings.Contains(lowMsg, "filedo -?") ||
		strings.Contains(lowMsg, "filedo commands") ||
		strings.Contains(lowMsg, "run 'filedo") ||
		strings.Contains(lowMsg, `run "filedo`) {
		return ""
	}
	cmd := strings.TrimSpace(command)
	switch {
	case reason == reasonBadArgument || reason == reasonUnknownVerb:
		// "query --all" is no command: the help is under the words before the switch.
		if i := strings.Index(cmd, " -"); i > 0 {
			cmd = cmd[:i]
		}
		if strings.HasPrefix(strings.TrimSpace(lowMsg), "unknown command") ||
			cmd == "" || cmd == "unknown" || cmd == "help" || cmd == "filedo" {
			return `Run "filedo -?" or "filedo commands" to list supported commands.`
		}
		return fmt.Sprintf(`Run "filedo help %s" to see supported options.`, cmd)
	case reason == "target-missing" || reason == reasonArchiveMissing:
		if hint := queryMissingHints[cmd]; hint != "" {
			return hint
		}
		return targetMissingHint
	default:
		return ""
	}
}
