package main

import (
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"time"

	"filedo/fsx"
)

// Uniform conflict-resolution policies across FileDO transfer and restore
// commands (copy family, move, restore, unsecure, and cd move) (FILEDO-0323).

// ConflictPolicy names how a transfer or unpack command resolves a collision
// when a destination path already exists.
type ConflictPolicy string

const (
	// ConflictDefault keeps each command's pre-existing default behavior.
	ConflictDefault ConflictPolicy = ""
	// ConflictKeep skips colliding destinations and preserves existing data.
	ConflictKeep ConflictPolicy = "keep"
	// ConflictReplace displaces the existing destination (Recycle Bin unless
	// --permanent) and writes the incoming item.
	ConflictReplace ConflictPolicy = "replace"
	// ConflictNewer replaces only when the source mtime is strictly newer than
	// the destination beyond filesystem granularity (modTimeTolerance); older
	// sources are skipped as "skipped-older" and equal-mtime ties are kept safe
	// as "skipped-tie".
	ConflictNewer ConflictPolicy = "newer"
	// ConflictRename preserves the existing destination and writes the incoming
	// item under a unique numbered suffix ("name (2).ext" or "name (2)").
	ConflictRename ConflictPolicy = "rename"
	// ConflictFail stops on the first destination collision with a conflict
	// refusal (exit 10, reason "conflict").
	ConflictFail ConflictPolicy = "fail"
)

const conflictPoliciesHelp = "keep, replace, newer, rename, fail"

// parseConflictPolicy validates a --on-conflict value.
func parseConflictPolicy(raw string) (ConflictPolicy, error) {
	v := strings.ToLower(strings.TrimSpace(raw))
	switch ConflictPolicy(v) {
	case ConflictKeep, ConflictReplace, ConflictNewer, ConflictRename, ConflictFail:
		return ConflictPolicy(v), nil
	default:
		return ConflictDefault, &jsonRefusalError{
			code:   10,
			reason: reasonBadArgument,
			err:    fmt.Errorf("invalid --on-conflict policy %q (supported: %s)", raw, conflictPoliciesHelp),
		}
	}
}

// isValidConflictPolicyWord reports whether raw is one of the 5 policy names.
func isValidConflictPolicyWord(raw string) bool {
	switch ConflictPolicy(strings.ToLower(strings.TrimSpace(raw))) {
	case ConflictKeep, ConflictReplace, ConflictNewer, ConflictRename, ConflictFail:
		return true
	}
	return false
}

// mergeConflictPolicy combines a newly parsed conflict option with any
// previously selected policy on the same command line, refusing contradictory
// combinations while allowing identical repeats (e.g. --replace --on-conflict replace).
func mergeConflictPolicy(current, next ConflictPolicy, sourceDesc string) (ConflictPolicy, error) {
	if current == ConflictDefault || current == next {
		return next, nil
	}
	return ConflictDefault, &jsonRefusalError{
		code:   10,
		reason: reasonBadArgument,
		err:    fmt.Errorf("conflicting conflict options: %s cannot be combined with --on-conflict %s", sourceDesc, string(current)),
	}
}

// isConflictFlagToken reports whether arg is --on-conflict or -on-conflict
// (with or without =value).
func isConflictFlagToken(arg string) (isFlag bool, val string, hasEq bool) {
	key, v, eq := splitFlagToken(arg)
	if key == "--on-conflict" || key == "-on-conflict" {
		return true, v, eq
	}
	return false, "", false
}

// isConflictFlag reports whether arg is --on-conflict or -on-conflict.
func isConflictFlag(arg string) bool {
	ok, _, _ := isConflictFlagToken(arg)
	return ok
}

// consumeConflictFlag parses --on-conflict <mode> or --on-conflict=<mode> at
// args[*idx], advancing *idx when the value is taken from the next token.
func consumeConflictFlag(args []string, idx *int) (ConflictPolicy, error) {
	key, val, hasEq := splitFlagToken(args[*idx])
	raw, err := consumeFlagValue(args, idx, key, val, hasEq)
	if err != nil {
		return ConflictDefault, &jsonRefusalError{
			code:   10,
			reason: reasonBadArgument,
			err:    fmt.Errorf("%s requires a policy (%s)", key, conflictPoliciesHelp),
		}
	}
	return parseConflictPolicy(raw)
}

// redactConflictEqToken screens an inline --on-conflict=<val> token so a valid
// policy stays readable while an unrecognized value (potentially a mistyped
// password) is redacted.
func redactConflictEqToken(tok string) string {
	idx := strings.IndexByte(tok, '=')
	if idx < 0 {
		return tok
	}
	if isValidConflictPolicyWord(tok[idx+1:]) {
		return tok
	}
	return tok[:idx+1] + "***"
}

// newerOutcome is the three-way timestamp comparison for --on-conflict newer.
type newerOutcome int

const (
	newerSrcNewer newerOutcome = iota // src is strictly newer beyond modTimeTolerance
	newerSrcOlder                     // src is strictly older beyond modTimeTolerance
	newerTie                          // timestamps match within modTimeTolerance
)

// newerCompare compares source and destination modification timestamps using
// FileDO's filesystem timestamp granularity tolerance (modTimeTolerance = 2 s
// for FAT/exFAT/SMB). Equal timestamps within tolerance resolve to newerTie so
// newer never flips unnecessarily and ties stay safe.
func newerCompare(srcMtime, dstMtime time.Time) newerOutcome {
	diff := srcMtime.Sub(dstMtime)
	if diff > modTimeTolerance {
		return newerSrcNewer
	}
	if diff < -modTimeTolerance {
		return newerSrcOlder
	}
	return newerTie
}

// conflictRenamePath returns the first free numbered path beside dstPath using
// the uniform "stem (2).ext" format (or "name (2)" for folders and stemless
// dotfiles), starting at (2) and bounded at 10000 attempts. Both the filesystem
// (including <cand>.filedo-partial) and an optional in-memory reserved set are
// checked so multi-file batches never pick the same target twice.
func conflictRenamePath(dstPath string, isDir bool, reserved map[string]bool) (string, error) {
	dir, base := filepath.Split(dstPath)
	ext := ""
	if !isDir {
		ext = filepath.Ext(base)
	}
	stem := strings.TrimSuffix(base, ext)
	if stem == "" && ext != "" {
		// Dotfile such as ".gitignore": keep the whole name as stem so the
		// result is ".gitignore (2)" rather than " (2).gitignore".
		stem = base
		ext = ""
	}
	const maxAttempts = 10000
	for n := 2; n < maxAttempts+2; n++ {
		suffix := fmt.Sprintf(" (%d)", n)
		s := stem
		for utf16Len(s+suffix+ext) > fdsecMaxNameUnits && len(s) > 0 {
			r := []rune(s)
			s = string(r[:len(r)-1])
		}
		if s == "" && utf16Len(suffix+ext) > fdsecMaxNameUnits {
			return "", exitClassf(10, "no free numbered name can be created beside %q within the 255-character filename limit", dstPath)
		}
		cand := filepath.Join(dir, s+suffix+ext)
		key := strings.ToLower(filepath.Clean(cand))
		if reserved != nil && reserved[key] {
			continue
		}
		_, err1 := os.Lstat(cand)
		if err1 == nil {
			continue
		}
		if !errors.Is(err1, os.ErrNotExist) {
			return "", fmt.Errorf("cannot examine destination %q for a free numbered name: %w", cand, err1)
		}
		_, err2 := os.Lstat(fsx.PartialName(cand))
		if err2 == nil {
			continue
		}
		if !errors.Is(err2, os.ErrNotExist) {
			return "", fmt.Errorf("cannot examine destination %q for a free numbered name: %w", fsx.PartialName(cand), err2)
		}
		if reserved != nil {
			reserved[key] = true
		}
		return cand, nil
	}
	return "", exitClassf(10, "no free numbered name for %q after %d attempts", dstPath, maxAttempts)
}

// conflictError returns the uniform exit-10 conflict refusal error used by
// --on-conflict fail.
func conflictError(dst, detail string) error {
	msg := fmt.Sprintf("conflict: destination %q already exists", dst)
	if detail != "" {
		msg += " (" + detail + ")"
	}
	return &jsonRefusalError{
		code:   10,
		reason: reasonConflict,
		err:    errors.New(msg),
	}
}

// pathLatestModTime returns the newest modification timestamp of path: for a
// regular file its ModTime, and for a directory the maximum ModTime across
// regular files inside it (falling back to the directory's own ModTime when
// empty). Reparse points inside a directory are never descended.
func pathLatestModTime(path string, info os.FileInfo) time.Time {
	if info == nil {
		var err error
		info, err = os.Lstat(path)
		if err != nil {
			return time.Time{}
		}
	}
	latest := info.ModTime()
	if !info.IsDir() {
		return latest
	}
	var newestFile time.Time
	_ = fsx.Walk(path, func(p string, fi os.FileInfo, werr error) error {
		if werr != nil || fi == nil {
			return nil
		}
		if p != path && isInspectReparseLink(p, fi) {
			if fi.IsDir() {
				return filepath.SkipDir
			}
			return nil
		}
		if !fi.IsDir() && fi.Mode().IsRegular() {
			if newestFile.IsZero() || fi.ModTime().After(newestFile) {
				newestFile = fi.ModTime()
			}
		}
		return nil
	})
	if !newestFile.IsZero() {
		return newestFile
	}
	return latest
}
