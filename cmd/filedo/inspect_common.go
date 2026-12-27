//go:build windows

package main

import (
	"context"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"math"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"syscall"
	"time"

	"filedo/fsx"
	"golang.org/x/sys/windows"
)

// Shared helpers for read-only inspection commands: list, sizes, hash (FILEDO-0298).

var (
	inspectReadDir         = os.ReadDir
	inspectLstat           = os.Lstat
	inspectEntryInfo       = os.DirEntry.Info // what the folder read said, without a call per name
	inspectStat            = os.Stat
	inspectOpen            = openSharedRead
	inspectNow             = time.Now
	inspectDataReparseFile = fdsecDataReparseFile
)

// openSharedRead opens an existing file for reading with Read, Write and
// Delete sharing so handles holding DELETE access (such as DeleteOnClose or
// atomic rename-over) do not conflict with read-only inspection commands.
func openSharedRead(path string) (*os.File, error) {
	name, err := windows.UTF16PtrFromString(fsx.LongPath(path))
	if err != nil {
		return nil, &os.PathError{Op: "open", Path: path, Err: err}
	}
	h, err := windows.CreateFile(
		name,
		windows.GENERIC_READ,
		windows.FILE_SHARE_READ|windows.FILE_SHARE_WRITE|windows.FILE_SHARE_DELETE,
		nil,
		windows.OPEN_EXISTING,
		windows.FILE_ATTRIBUTE_NORMAL|windows.FILE_FLAG_BACKUP_SEMANTICS,
		0,
	)
	if err != nil {
		return nil, &os.PathError{Op: "open", Path: path, Err: err}
	}
	return os.NewFile(uintptr(h), path), nil
}

// unreadableEntry records one folder or file that could not be opened or read.
type unreadableEntry struct {
	Path       string `json:"path"`
	Reason     string `json:"reason"`
	ReasonCode string `json:"reasonCode,omitempty"`
}

// inspectContext returns the interrupt handler's cancellable context, or Background.
func inspectContext() context.Context {
	if globalInterruptHandler != nil {
		return globalInterruptHandler.Context()
	}
	return context.Background()
}

func inspectStopped() bool {
	return runStopRequested() || guardTimeBudgetExpired() || inspectContext().Err() != nil
}

// normalizeInspectTarget resolves a user-supplied target path for read-only
// commands, handling drive roots (D: -> D:\), local folders/files, and UNC
// network shares (\\server\share, //server/share, \\?\UNC\server\share).
func normalizeInspectTarget(raw string) (string, error) {
	p := fsx.Typed(raw)
	if p == "" {
		return "", exitClassf(10, "target path is empty")
	}
	if strings.ContainsRune(p, 0) {
		return "", exitClassf(10, "target path syntax is not valid")
	}
	if err := refuseRawDevicePath(p); err != nil {
		return "", err
	}
	// Bare single ASCII letter like "a" names an existing local folder or file
	// first; otherwise it keeps the drive shorthand "A:\". Use "a:" to name
	// the drive explicitly (FILEDO-1146).
	if isASCIILetter(p) {
		if _, err := inspectStat(p); err == nil {
			abs, aerr := fsx.Abs(p)
			if aerr != nil {
				return "", fmt.Errorf("cannot resolve path %q: %w", raw, aerr)
			}
			return abs, nil
		}
		return strings.ToUpper(p) + `:\`, nil
	}
	// Drive root spelling like "D:", "d:/", "D:\".
	if driveRootSpelling.MatchString(p) {
		return deviceRootPath(p), nil
	}
	// Extended-length UNC prefix \\?\UNC\server\share...
	if hasPrefixFold(p, `\\?\UNC\`) {
		return filepath.Clean(p), nil
	}
	// Extended-length local path \\?\X:\...
	if strings.HasPrefix(p, `\\?\`) {
		return filepath.Clean(p), nil
	}
	// Forward-slash UNC path //server/share -> \\server\share.
	if strings.HasPrefix(p, "//") {
		p = `\\` + strings.ReplaceAll(strings.TrimPrefix(p, "//"), "/", `\`)
	}
	if strings.HasPrefix(p, `\\`) {
		cleaned := filepath.Clean(p)
		return cleaned, nil
	}
	abs, err := fsx.Abs(p)
	if err != nil {
		return "", fmt.Errorf("cannot resolve path %q: %w", raw, err)
	}
	if isRawDevicePath(abs) {
		return "", exitClassf(10, "%s names a raw device or a device object; FileDO works on drive letters, folders, files and shares", raw)
	}
	return abs, nil
}

// isInspectReparseLink reports whether path is a symlink or directory junction
// that recursive inspection should not descend into (prevents cycles and
// double-counting).
func isInspectReparseLink(path string, fi fs.FileInfo) bool {
	if fi != nil && fi.Mode()&fs.ModeSymlink != 0 {
		return true
	}
	if fi != nil {
		// What Lstat read already says that most files are no link at all.
		if d, ok := fi.Sys().(*syscall.Win32FileAttributeData); ok && d.FileAttributes&syscall.FILE_ATTRIBUTE_REPARSE_POINT == 0 {
			return false
		}
	}
	return fdsecRefusedReparse(path)
}

// isInspectRegularFile reports whether fi represents a countable file: either a
// regular file, or a Windows data-storage reparse file (cloud placeholder,
// OneDrive, WOF) that Go's os.Lstat marks as fs.ModeIrregular when its reparse
// attribute is visible (FILEDO-1013). Links, app execution aliases, sockets,
// devices and unknown reparse tags return false.
func isInspectRegularFile(path string, fi fs.FileInfo) bool {
	if fi == nil {
		return false
	}
	if fi.Mode().IsRegular() {
		return true
	}
	if fi.Mode()&fs.ModeType != fs.ModeIrregular {
		return false
	}
	return inspectDataReparseFile(path)
}

// parseByteSize parses a non-negative byte size. Bare numbers are bytes;
// binary suffixes b, k/kb/kib, m/mb/mib, g/gb/gib, t/tb/tib are accepted
// (case-insensitive), with optional decimal point (e.g. "500MB", "1.5G", "1024").
func parseByteSize(raw string) (int64, error) {
	s := strings.TrimSpace(strings.ToLower(raw))
	if s == "" {
		return 0, exitClassf(10, "empty size value")
	}
	units := []struct {
		suffix string
		mult   float64
	}{
		{"tib", 1024 * 1024 * 1024 * 1024},
		{"tb", 1024 * 1024 * 1024 * 1024},
		{"t", 1024 * 1024 * 1024 * 1024},
		{"gib", 1024 * 1024 * 1024},
		{"gb", 1024 * 1024 * 1024},
		{"g", 1024 * 1024 * 1024},
		{"mib", 1024 * 1024},
		{"mb", 1024 * 1024},
		{"m", 1024 * 1024},
		{"kib", 1024},
		{"kb", 1024},
		{"k", 1024},
		{"bytes", 1},
		{"byte", 1},
		{"b", 1},
	}
	mult := 1.0
	for _, u := range units {
		if strings.HasSuffix(s, u.suffix) {
			s = strings.TrimSpace(strings.TrimSuffix(s, u.suffix))
			mult = u.mult
			break
		}
	}
	if s == "" {
		return 0, exitClassf(10, "invalid size %q: missing number", raw)
	}
	v, err := strconv.ParseFloat(s, 64)
	if err != nil || math.IsNaN(v) || math.IsInf(v, 0) || v < 0 {
		return 0, exitClassf(10, "invalid size %q (examples: 0, 1024, 500MB, 1.5G)", raw)
	}
	bytesF := math.Round(v * mult)
	if bytesF > float64(math.MaxInt64) {
		return 0, exitClassf(10, "size %q exceeds maximum byte range", raw)
	}
	return int64(bytesF), nil
}

// parseAgeDuration parses a relative duration like "30s", "15m", "2h", "7d",
// "2w", "1d12h30m" (case-insensitive).
func parseAgeDuration(raw string) (time.Duration, error) {
	s := strings.TrimSpace(strings.ToLower(raw))
	if s == "" {
		return 0, fmt.Errorf("empty duration")
	}
	var total time.Duration
	i := 0
	for i < len(s) {
		startNum := i
		dot := false
		for i < len(s) && ((s[i] >= '0' && s[i] <= '9') || (s[i] == '.' && !dot)) {
			if s[i] == '.' {
				dot = true
			}
			i++
		}
		if i == startNum || i >= len(s) {
			return 0, fmt.Errorf("invalid duration %q", raw)
		}
		val, err := strconv.ParseFloat(s[startNum:i], 64)
		if err != nil || math.IsNaN(val) || math.IsInf(val, 0) || val < 0 {
			return 0, fmt.Errorf("invalid duration %q", raw)
		}
		startUnit := i
		for i < len(s) && s[i] >= 'a' && s[i] <= 'z' {
			i++
		}
		unit := s[startUnit:i]
		var mult time.Duration
		switch unit {
		case "s", "sec", "secs", "second", "seconds":
			mult = time.Second
		case "m", "min", "mins", "minute", "minutes":
			mult = time.Minute
		case "h", "hr", "hrs", "hour", "hours":
			mult = time.Hour
		case "d", "day", "days":
			mult = 24 * time.Hour
		case "w", "wk", "wks", "week", "weeks":
			mult = 7 * 24 * time.Hour
		default:
			return 0, fmt.Errorf("unknown duration unit %q in %q (use s, m, h, d, w)", unit, raw)
		}
		total += time.Duration(val * float64(mult))
	}
	if total <= 0 {
		return 0, fmt.Errorf("duration %q must be positive", raw)
	}
	return total, nil
}

// parseAgeOrTime interprets either a relative age ("2h", "7d", "30m") relative
// to now, or an absolute timestamp (RFC3339, "2006-01-02 15:04:05",
// "2006-01-02T15:04:05", or "2006-01-02" in local time).
func parseAgeOrTime(raw string, now time.Time) (time.Time, error) {
	s := strings.TrimSpace(raw)
	if s == "" {
		return time.Time{}, exitClassf(10, "empty time/age value")
	}
	if d, err := parseAgeDuration(s); err == nil {
		return now.Add(-d), nil
	}
	if t, err := time.Parse(time.RFC3339, s); err == nil {
		return t, nil
	}
	for _, layout := range []string{
		"2006-01-02 15:04:05",
		"2006-01-02T15:04:05",
		"2006-01-02 15:04",
		"2006-01-02T15:04",
		"2006-01-02",
	} {
		if t, err := time.ParseInLocation(layout, s, now.Location()); err == nil {
			return t, nil
		}
	}
	return time.Time{}, exitClassf(10, "invalid time or age %q (examples: 2h, 30m, 7d, 2026-12-13, 2026-12-13T10:00:00Z)", raw)
}

// splitFlagToken splits "--name=val" or "-name=val" into ("--name", "val", true),
// or returns (tok, "", false) when no "=" is present.
func splitFlagToken(tok string) (key, val string, hasEq bool) {
	if idx := strings.IndexByte(tok, '='); idx > 0 {
		return strings.ToLower(tok[:idx]), tok[idx+1:], true
	}
	return strings.ToLower(tok), "", false
}

// consumeFlagValue gets the value for a flag from either an inline "=val" or
// the next argument in args.
func consumeFlagValue(args []string, idx *int, flagName, inlineVal string, hasEq bool) (string, error) {
	if hasEq {
		return inlineVal, nil
	}
	if *idx+1 >= len(args) {
		return "", exitClassf(10, "option %s requires a value", flagName)
	}
	*idx++
	return args[*idx], nil
}

// copyWithStop copies from r to w in chunks while checking inspectStopped().
func copyWithStop(w io.Writer, r io.Reader, buf []byte) (int64, error) {
	var written int64
	for {
		if inspectStopped() {
			return written, errRunStopped
		}
		nr, er := r.Read(buf)
		if nr > 0 {
			nw, ew := w.Write(buf[:nr])
			written += int64(nw)
			if ew != nil {
				return written, ew
			}
			if nr != nw {
				return written, io.ErrShortWrite
			}
		}
		if er != nil {
			if errors.Is(er, io.EOF) {
				return written, nil
			}
			return written, er
		}
	}
}

// slashRel converts a relative OS path to forward slashes for consistent
// display, sorting, and portable checksum lists.
func slashRel(rel string) string {
	return filepath.ToSlash(rel)
}

// formatBytesInt64 formats a non-negative int64 byte count with FileDO's shared formatter.
func formatBytesInt64(n int64) string {
	if n < 0 {
		return "0 B"
	}
	return formatBytes(uint64(n))
}

// formatBytesShortInt64 formats a compact byte count suitable for aligned columns.
func formatBytesShortInt64(n int64) string {
	if n < 0 {
		return "0 B"
	}
	return formatBytesShort(uint64(n))
}
