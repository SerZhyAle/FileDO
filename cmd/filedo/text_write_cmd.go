//go:build windows

package main

import (
	"bytes"
	"context"
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"fmt"
	"io"
	"math/rand/v2"
	"os"
	"path/filepath"
	"strings"
	"time"
	"unicode/utf8"

	"filedo/callstat"
	"filedo/fsx"
	"filedo/servwire"

	"golang.org/x/sys/windows"
	"golang.org/x/term"
)

// Atomic UTF-8 text file writer (FILEDO-0668):
//
//	filedo write-text <file>[:<stream>] (--text <string> | --stdin) [--replace | --append]
//	                  [--at <offset> [--truncate]] [--encoding <name>] [--bom] [--base64]
//	                  [--fill <size> | --set-length <size>] [--line-endings <auto|crlf|lf>]
//	                  [--max-bytes <size>] [--retry-locked <duration>] [--json] [nohist]
//
// The batch form, --writes-from <manifest>, is in text_write_batch.go.

const maxWriteTextBytes int64 = hardReadTextMaxBytes // 64 MiB

var (
	// writeTextStdin is the input stream for --stdin; tests replace it.
	writeTextStdin io.Reader = os.Stdin

	// writeTextBeforeCommit is invoked on the staged partial path right before
	// the final rename; nil in production, used by tests to prove atomic cleanup.
	writeTextBeforeCommit func(partialPath string) error
)

type writeTextOpts struct {
	target    string
	hasText   bool
	text      string
	fromStdin bool
	replace   bool
	appendTo  bool
	hasAt     bool
	at        int64 // below 0: from the end
	truncate  bool
	encoding  string // "": UTF-8
	bom       bool
	base64    bool

	lineEndings string // --line-endings; "": as given

	hasFill      bool
	fill         int64 // --fill: the size the input is repeated to
	hasSetLength bool
	setLength    int64 // --set-length: the length of the file

	createParents bool   // make the missing folders of the target
	ifChanged     bool   // leave a file that already has these bytes alone
	noFlush       bool   // skip per-file FlushFileBuffers and write-through rename
	expectVersion string // expected version token ("sha256:<hex>" or "missing")

	writesFrom string // the manifest of the batch form; "-": stdin
}

func parseWriteTextArgs(args []string) (*writeTextOpts, error) {
	o := &writeTextOpts{}
	endOpts := false
	type writeTextTargetTok struct {
		val       string
		afterDash bool
	}
	var rawTargets []writeTextTargetTok

	for i := 0; i < len(args); i++ {
		tok := args[i]
		if !endOpts && tok == "--" {
			endOpts = true
			continue
		}
		if !endOpts {
			low := strings.ToLower(tok)
			if low == "nohist" || low == "no_history" {
				continue
			}
			key, inlineVal, hasEq := splitFlagToken(tok)
			switch key {
			case "--text", "-text":
				if o.hasText {
					return nil, exitClassf(10, "write-text: %s cannot be specified more than once", key)
				}
				v, err := consumeFlagValue(args, &i, key, inlineVal, hasEq)
				if err != nil {
					return nil, err
				}
				o.hasText = true
				o.text = v
				continue

			case "--writes-from", "-writes-from":
				if o.writesFrom != "" {
					return nil, exitClassf(10, "write-text: %s cannot be specified more than once", key)
				}
				v, err := consumeFlagValue(args, &i, key, inlineVal, hasEq)
				if err != nil {
					return nil, err
				}
				if v == "" {
					return nil, exitClassf(10, "%s value cannot be empty", key)
				}
				o.writesFrom = v
				continue

			case "--create-parents", "-create-parents", "--mkdir", "-p":
				if hasEq {
					return nil, exitClassf(10, "%s does not take a value", key)
				}
				o.createParents = true
				continue

			case "--if-changed", "-if-changed":
				if hasEq {
					return nil, exitClassf(10, "--if-changed does not take a value")
				}
				o.ifChanged = true
				continue

			case "--expect-version", "-expect-version":
				if o.expectVersion != "" {
					return nil, exitClassf(10, "write-text: %s cannot be specified more than once", key)
				}
				v, err := consumeFlagValue(args, &i, key, inlineVal, hasEq)
				if err != nil {
					return nil, err
				}
				normVer, err := parseExpectVersion(v)
				if err != nil {
					return nil, err
				}
				o.expectVersion = normVer
				continue

			case "--no-flush", "-no-flush":
				if hasEq {
					return nil, exitClassf(10, "--no-flush does not take a value")
				}
				o.noFlush = true
				continue

			case "--stdin", "-stdin":
				if hasEq {
					return nil, exitClassf(10, "--stdin does not take a value")
				}
				o.fromStdin = true
				continue

			case "--append", "-append":
				if hasEq {
					return nil, exitClassf(10, "--append does not take a value")
				}
				o.appendTo = true
				continue

			case "--truncate", "-truncate":
				if hasEq {
					return nil, exitClassf(10, "--truncate does not take a value")
				}
				o.truncate = true
				continue

			case "--bom", "-bom":
				if hasEq {
					return nil, exitClassf(10, "--bom does not take a value")
				}
				o.bom = true
				continue

			case "--base64", "-base64":
				if hasEq {
					return nil, exitClassf(10, "--base64 does not take a value")
				}
				o.base64 = true
				continue

			case "--fill", "-fill", "--set-length", "-set-length":
				v, err := consumeFlagValue(args, &i, key, inlineVal, hasEq)
				if err != nil {
					return nil, err
				}
				n, err := parseByteSize(v)
				if err != nil {
					return nil, err
				}
				if strings.HasSuffix(key, "fill") {
					o.hasFill, o.fill = true, n
				} else {
					o.hasSetLength, o.setLength = true, n
				}
				continue

			case "--at", "-at":
				v, err := consumeFlagValue(args, &i, key, inlineVal, hasEq)
				if err != nil {
					return nil, err
				}
				if o.at, err = parseByteOffset(key, v); err != nil {
					return nil, err
				}
				if o.at == 0 && strings.HasPrefix(strings.TrimSpace(v), "-") {
					return nil, exitClassf(10, "write-text: use --append to add at the end")
				}
				o.hasAt = true
				continue

			case "--encoding", "-encoding":
				v, err := consumeFlagValue(args, &i, key, inlineVal, hasEq)
				if err != nil {
					return nil, err
				}
				if o.encoding, err = resolveWriteEncoding(v); err != nil {
					return nil, err
				}
				continue

			case "--line-endings", "-line-endings":
				v, err := consumeFlagValue(args, &i, key, inlineVal, hasEq)
				if err != nil {
					return nil, err
				}
				if o.lineEndings, err = parseLineEndings(v); err != nil {
					return nil, err
				}
				continue

			case "--replace", "-replace":
				if hasEq {
					return nil, exitClassf(10, "--replace does not take a value")
				}
				o.replace = true
				continue
			}

			if strings.HasPrefix(tok, "-") {
				return nil, exitClassf(10, "unknown option %q for write-text", tok)
			}
		}
		rawTargets = append(rawTargets, writeTextTargetTok{val: tok, afterDash: endOpts})
	}

	if !o.replace && o.writesFrom == "" && len(rawTargets) == 2 {
		switch {
		case !rawTargets[1].afterDash && strings.EqualFold(rawTargets[1].val, "replace"):
			o.replace = true
			rawTargets = rawTargets[:1]
		case !rawTargets[0].afterDash && strings.EqualFold(rawTargets[0].val, "replace"):
			o.replace = true
			rawTargets = rawTargets[1:]
		}
	}
	targets := make([]string, len(rawTargets))
	for i, rt := range rawTargets {
		targets[i] = rt.val
	}

	if err := refuseSplattedNohist(targets); err != nil {
		return nil, err
	}
	if o.writesFrom != "" {
		if len(targets) > 0 || o.hasText || o.fromStdin || o.appendTo || o.hasAt || o.truncate || o.base64 || o.expectVersion != "" {
			return nil, exitClassf(10, "write-text: --writes-from takes its files from the manifest and cannot be combined with <file>, --text, --stdin, --append, --at, --truncate, --base64 or --expect-version")
		}
		if err := o.checkForms(); err != nil {
			return nil, err
		}
		return o, nil
	}
	if len(targets) == 0 {
		return nil, exitClassf(10, "write-text requires one file path: filedo write-text <file> (--text <string> | --stdin) [--replace | --append] [--at <offset> [--truncate]] [--encoding <name>] [--bom] [--base64] [--json]")
	}
	if len(targets) > 1 {
		return nil, exitClassf(10, "write-text takes one file path at a time (got %d)", len(targets))
	}
	if o.hasText && o.fromStdin {
		return nil, exitClassf(10, "write-text: --text and --stdin cannot be combined")
	}
	if !o.hasText && !o.fromStdin && !o.sized() {
		return nil, exitClassf(10, "write-text requires either --text <string> or --stdin")
	}
	if err := o.checkForms(); err != nil {
		return nil, err
	}
	o.target = targets[0]
	return o, nil
}

// resolveWriteEncoding reads the name of an output encoding.
func resolveWriteEncoding(v string) (string, error) {
	// ASCII is an output constraint, independent of input detection.
	switch strings.ToLower(strings.TrimSpace(v)) {
	case "ascii", "us-ascii":
		return "ascii", nil
	}
	name, _, err := resolveExplicitEncoding(v)
	if err != nil {
		return "", err
	}
	if name == "" {
		return "", exitClassf(10, "--encoding value cannot be empty")
	}
	return name, nil
}

// sameFileBytes tells whether the file at abs holds exactly payload.
func sameFileBytes(abs string, payload []byte) (bool, error) {
	info, err := os.Lstat(abs)
	if errors.Is(err, os.ErrNotExist) {
		return false, nil
	}
	if err != nil {
		return false, err
	}
	if !info.Mode().IsRegular() || info.Size() != int64(len(payload)) {
		return false, nil
	}
	have, err := os.ReadFile(abs)
	if err != nil {
		return false, err
	}
	return bytes.Equal(have, payload), nil
}

// missingWriteParents returns the folders, top down, that must be made before
// abs can be written; it makes none. With a folder missing, the checks of mkdir
// stand in for those validateWriteTextTarget makes on a parent that is there.
func missingWriteParents(protection *wipeProtection, raw, abs string) ([]string, error) {
	parent := filepath.Dir(abs)
	if _, err := os.Lstat(parent); !errors.Is(err, os.ErrNotExist) {
		return nil, nil
	}
	if err := protection.checkCreationProtectedPath(abs); err != nil {
		return nil, err
	}
	return validateMkdirTarget(protection, raw, parent)
}

// createWriteFolders makes the folders in order and adds those it made to made.
func createWriteFolders(dirs []string, made *[]string) error {
	for _, dir := range dirs {
		created, err := createMkdirLevel(dir)
		if err != nil {
			return fmt.Errorf("write-text: cannot create folder %q: %w", dir, err)
		}
		if created {
			*made = append(*made, dir)
		}
	}
	return nil
}

// normalizeWriteTextTarget resolves a destination file path without treating a
// bare single ASCII letter ("a") as a drive root ("A:\"), while refusing empty
// paths, NUL characters, trailing separators, raw device objects, wildcards,
// and drive/share/volume roots.
func normalizeWriteTextTarget(raw string) (string, error) {
	p := fsx.Typed(raw)
	if p == "" {
		return "", &jsonRefusalError{
			code:   10,
			reason: reasonBadArgument,
			err:    errors.New("write-text: target file path is empty"),
		}
	}
	if strings.ContainsRune(p, 0) {
		return "", &jsonRefusalError{
			code:   10,
			reason: reasonBadArgument,
			err:    fmt.Errorf("write-text: target file path %q contains a NUL character", raw),
		}
	}
	if strings.HasSuffix(p, "/") || strings.HasSuffix(p, `\`) {
		return "", &jsonRefusalError{
			code:   10,
			reason: reasonBadArgument,
			err:    fmt.Errorf("write-text: target %q ends with a path separator; pass a file path", raw),
		}
	}
	if isRawDevicePath(p) {
		return "", exitClassf(10, "%s names a raw device or a device object; write-text works on file paths", raw)
	}
	if r := wipeRootBySpelling(p); r != "" {
		return "", &jsonRefusalError{
			code:   12,
			reason: reasonProtectedTarget,
			err:    fmt.Errorf("refusing protected target %q: %s", raw, r),
		}
	}

	wildCheck := p
	if strings.HasPrefix(wildCheck, `\\?\`) {
		wildCheck = wildCheck[4:]
	}
	if strings.ContainsAny(wildCheck, "*?") {
		return "", exitClassf(10, "write-text: target file path %q cannot contain wildcard characters (* or ?)", raw)
	}

	if strings.HasPrefix(p, "//") {
		p = `\\` + strings.ReplaceAll(strings.TrimPrefix(p, "//"), "/", `\`)
	}
	var abs string
	if strings.HasPrefix(p, `\\?\`) || strings.HasPrefix(p, `\\`) {
		abs = filepath.Clean(p)
	} else {
		var err error
		abs, err = fsx.Abs(p)
		if err != nil {
			return "", fmt.Errorf("cannot resolve path %q: %w", raw, err)
		}
		abs = filepath.Clean(abs)
	}
	if isRawDevicePath(abs) {
		return "", exitClassf(10, "%s names a raw device or a device object; write-text works on file paths", raw)
	}
	abs = trimTrailingSeparators(abs)
	if r := wipeRootBySpelling(abs); r != "" {
		return "", &jsonRefusalError{
			code:   12,
			reason: reasonProtectedTarget,
			err:    fmt.Errorf("refusing protected target %q: %s", raw, r),
		}
	}
	return abs, nil
}

// withCreateParentsHint names the way out when a write stops on a missing parent
// folder, in the CLI and the MCP spelling. Other errors pass unchanged.
func withCreateParentsHint(err error) error {
	if !errors.Is(err, os.ErrNotExist) {
		return err
	}
	return fmt.Errorf("%w; to make the folder pass --create-parents (MCP: create-parents: true)", err)
}

// validateWriteTextTarget enforces path-safety rules on abs, its parent folder
// and ancestors, and any existing entry at abs.
func validateWriteTextTarget(raw, abs string, replace bool) (existingRegular bool, err error) {
	return validateWriteTextTargetWith(nil, raw, abs, replace)
}

// writeParentCache remembers parent folders already validated within a single
// batch run so ancestor walks and volume/identity queries run once per parent.
type writeParentCache struct {
	validated map[string]bool
	canonical map[string]string
}

func newWriteParentCache() *writeParentCache {
	return &writeParentCache{
		validated: map[string]bool{},
		canonical: map[string]string{},
	}
}

func (c *writeParentCache) canonicalParent(parent string) string {
	if c == nil {
		if canon, err := resolvedPath(parent); err == nil {
			return canon
		}
		return parent
	}
	key := strings.ToUpper(parent)
	if canon, ok := c.canonical[key]; ok {
		return canon
	}
	canon := parent
	if resolved, err := resolvedPath(parent); err == nil {
		canon = resolved
	}
	c.canonical[key] = canon
	return canon
}

func validateWriteTextTargetWith(protection *wipeProtection, raw, abs string, replace bool) (existingRegular bool, err error) {
	return validateWriteTextTargetWithCache(protection, nil, raw, abs, replace)
}

func validateWriteTextTargetWithCache(protection *wipeProtection, cache *writeParentCache, raw, abs string, replace bool) (existingRegular bool, err error) {
	if protection == nil {
		var local wipeProtection
		protection = &local
	}
	if err := protection.checkCreationProtectedPath(abs); err != nil {
		return false, err
	}

	parent := filepath.Dir(abs)
	parentKey := strings.ToUpper(parent)
	if cache == nil || !cache.validated[parentKey] {
		pInfo, perr := os.Lstat(parent)
		if perr != nil {
			if errors.Is(perr, os.ErrNotExist) {
				return false, preRunError(fmt.Errorf("write-text: parent folder %q does not exist: %w", parent, perr))
			}
			return false, preRunError(fmt.Errorf("write-text: cannot access parent folder %q: %w", parent, perr))
		}
		if isInspectReparseLink(parent, pInfo) {
			return false, &jsonRefusalError{
				code:   12,
				reason: reasonProtectedTarget,
				err:    fmt.Errorf("refusing path %q: parent folder %q is a reparse point (junction/symlink/mount point)", abs, parent),
			}
		}
		if !pInfo.IsDir() {
			return false, &jsonRefusalError{
				code:   10,
				reason: reasonConflict,
				err:    fmt.Errorf("write-text refused %q: parent path %q is not a folder", abs, parent),
			}
		}

		// Refuse any reparse point higher up in the existing ancestor chain.
		for anc := filepath.Dir(parent); anc != parent; {
			next := filepath.Dir(anc)
			if next == anc {
				// Volume / share root reached.
				break
			}
			if info, lerr := os.Lstat(anc); lerr == nil && isInspectReparseLink(anc, info) {
				return false, &jsonRefusalError{
					code:   12,
					reason: reasonProtectedTarget,
					err:    fmt.Errorf("refusing path %q: traverses reparse point %q (junction/symlink/mount point)", abs, anc),
				}
			}
			anc = next
		}

		// Refuse targets inside recursively protected system/product trees.
		// Kept even when the canonical test above ran, because classify skips
		// the inside test when the target's own identity read fails.
		if parentRes, parentFound, rerr := resolveIdentityOf(parent); rerr == nil {
			if r := protection.insideProtected(parentRes, parentFound); r != "" {
				return false, protectedTargetError(abs, r)
			}
		}
		if cache != nil {
			cache.validated[parentKey] = true
		}
	}

	info, serr := os.Lstat(abs)
	if serr == nil {
		if isInspectReparseLink(abs, info) {
			return false, &jsonRefusalError{
				code:   12,
				reason: reasonProtectedTarget,
				err:    fmt.Errorf("refusing reparse point %q (junction/symlink/mount point)", abs),
			}
		}
		if info.IsDir() {
			return false, &jsonRefusalError{
				code:   10,
				reason: reasonConflict,
				err:    fmt.Errorf("write-text refused %q: target is a folder", raw),
			}
		}
		if !info.Mode().IsRegular() {
			return false, &jsonRefusalError{
				code:   10,
				reason: reasonConflict,
				err:    fmt.Errorf("write-text refused %q: target is not a regular file", raw),
			}
		}
		if !replace {
			return false, &jsonRefusalError{
				code:        10,
				reason:      reasonConflict,
				allowOption: "--replace",
				err:         fmt.Errorf("write-text refused %q: file already exists (pass --replace to overwrite)", abs),
			}
		}
		return true, nil
	}
	if !errors.Is(serr, os.ErrNotExist) {
		return false, preRunError(fmt.Errorf("write-text: cannot inspect target %q: %w", abs, serr))
	}
	return false, nil
}

func readWriteTextPayload(o *writeTextOpts, maxBytes int64) ([]byte, string, error) {
	if o.hasText {
		raw := []byte(o.text)
		if int64(len(raw)) > maxBytes {
			return nil, "text", &jsonRefusalError{
				code:   10,
				reason: reasonFileTooLarge,
				err: fmt.Errorf("write-text refused content: %s exceeds maximum limit %s",
					formatBytesInt64(int64(len(raw))), formatBytesInt64(maxBytes)),
			}
		}
		if !utf8.Valid(raw) {
			return nil, "text", &jsonRefusalError{
				code:   10,
				reason: reasonEncodingRefused,
				err:    errors.New("write-text refused content: input is not valid UTF-8"),
			}
		}
		return raw, "text", nil
	}

	if writeTextStdin == os.Stdin && jsonOutputMode && term.IsTerminal(int(os.Stdin.Fd())) {
		return nil, "stdin", &jsonRefusalError{
			code:   10,
			reason: reasonBadArgument,
			err:    errors.New("write-text: cannot read --stdin from an interactive console in --json mode; pipe input or use --text"),
		}
	}

	// The time the caller takes to hand the text over is not this command's
	// own, so the statistics keep it apart.
	defer callstat.Start("stdin")()
	var buf bytes.Buffer
	chunk := make([]byte, 32*1024)
	for {
		if inspectStopped() {
			return nil, "stdin", errRunStopped
		}
		n, rerr := writeTextStdin.Read(chunk)
		if n > 0 {
			if int64(buf.Len())+int64(n) > maxBytes {
				return nil, "stdin", &jsonRefusalError{
					code:   10,
					reason: reasonFileTooLarge,
					err: fmt.Errorf("write-text refused stdin content: exceeds maximum limit %s",
						formatBytesInt64(maxBytes)),
				}
			}
			buf.Write(chunk[:n])
		}
		if rerr == io.EOF {
			break
		}
		if rerr != nil {
			return nil, "stdin", fmt.Errorf("write-text: failed reading stdin: %w", rerr)
		}
	}

	raw := buf.Bytes()
	if !utf8.Valid(raw) {
		return nil, "stdin", &jsonRefusalError{
			code:   10,
			reason: reasonEncodingRefused,
			err:    errors.New("write-text refused stdin content: input is not valid UTF-8"),
		}
	}
	return raw, "stdin", nil
}

func writeTextAtomic(abs string, payload []byte, replace bool) error {
	return writeTextAtomicMode(abs, payload, replace, false)
}

func writeTextAtomicMode(abs string, payload []byte, replace, noFlush bool) error {
	return writeTextStagedMode(abs, payload, replace, noFlush, writeTextBeforeCommit, writeTextRetry(abs, replace))
}

// writeTextRetry runs the commit of one staged file of a run.
func writeTextRetry(abs string, replace bool) func(func() error) error {
	return func(fn func() error) error {
		if replace {
			rename := fn
			fn = func() error { return renamePastOpenTarget(inspectContext(), abs, rename) }
		}
		return withLockRetry(inspectContext(), abs, fn)
	}
}

// writeTextStaged is the atomic write without the state of a run: verify sees the
// staged file before the rename, retry runs the rename. An error means that abs
// was not renamed over.
func writeTextStaged(abs string, payload []byte, replace bool, verify func(string) error, retry func(func() error) error) error {
	return writeTextStagedMode(abs, payload, replace, false, verify, retry)
}

func writeTextStagedMode(abs string, payload []byte, replace, noFlush bool, verify func(string) error, retry func(func() error) error) error {
	write := func(partial *fsx.PartialFile) error {
		_, err := writeAllBytes(partial, payload)
		return err
	}
	return writeTextStagedFunc(abs, write, replace, noFlush, verify, retry)
}

// writeTextStagedFunc is writeTextStagedMode with the content written by write.
func writeTextStagedFunc(abs string, write func(*fsx.PartialFile) error, replace, noFlush bool, verify func(string) error, retry func(func() error) error) error {
	partial, err := fsx.CreatePartialUnique(abs)
	if err != nil {
		return fmt.Errorf("write-text: cannot stage partial file for %q: %w", abs, err)
	}
	if noFlush {
		partial.SkipFlush()
	}
	defer partial.Abort() // nothing after the commit; also ends a panic
	if werr := write(partial); werr != nil {
		partial.Abort()
		return fmt.Errorf("write-text: cannot write partial file for %q: %w", abs, werr)
	}

	if _, serr := os.Lstat(abs); replace && serr == nil {
		if kerr := partial.StandInFor(abs); kerr != nil {
			partial.Abort()
			return fmt.Errorf("write-text: cannot keep what belongs to %q: %w", abs, kerr)
		}
	}

	// Re-verify target kind immediately before commit so a concurrent swap to
	// a directory or reparse point cannot be replaced.
	if replace {
		if info, serr := os.Lstat(abs); serr == nil {
			if isInspectReparseLink(abs, info) {
				partial.Abort()
				return &jsonRefusalError{
					code:   12,
					reason: reasonProtectedTarget,
					err:    fmt.Errorf("refusing reparse point %q (junction/symlink/mount point)", abs),
				}
			}
			if info.IsDir() {
				partial.Abort()
				return &jsonRefusalError{
					code:   10,
					reason: reasonConflict,
					err:    fmt.Errorf("write-text refused %q: target is a folder", abs),
				}
			}
			if !info.Mode().IsRegular() {
				partial.Abort()
				return &jsonRefusalError{
					code:   10,
					reason: reasonConflict,
					err:    fmt.Errorf("write-text refused %q: target is not a regular file", abs),
				}
			}
		} else if !errors.Is(serr, os.ErrNotExist) {
			partial.Abort()
			return preRunError(fmt.Errorf("write-text: cannot inspect target %q: %w", abs, serr))
		}
	}

	if cerr := partial.CommitWithRetry(time.Time{}, replace, verify, retry); cerr != nil {
		if errors.Is(cerr, fsx.ErrDestinationExists) {
			return &jsonRefusalError{
				code:        10,
				reason:      reasonConflict,
				allowOption: "--replace",
				err:         fmt.Errorf("write-text refused %q: file already exists (pass --replace to overwrite)", abs),
			}
		}
		return cerr
	}
	return nil
}

// A replacing rename that met an open target is repeated for this long, with a
// pause that doubles up to the cap: the other handle is open for an instant.
const (
	writeTextOpenTargetWait     = 2 * time.Second
	writeTextOpenTargetPauseCap = 16 * time.Millisecond
)

// renamePastOpenTarget repeats a replacing rename that Windows refuses with
// "access denied" or ERROR_UNABLE_TO_REMOVE_REPLACED (1175). It does so while
// any process has the old file open, also for the instant another write-text of
// the same file looks at it, so writers that run together would fail at random
// (FILEDO-1475, FILEDO-1771). ReplaceFileW keeps both files under their
// original names on 1175; 1176 and 1177 are not retried. A read-only target is
// refused for good and is not repeated.
func renamePastOpenTarget(ctx context.Context, abs string, rename func() error) error {
	deadline := time.Now().Add(writeTextOpenTargetWait)
	for pause := time.Millisecond; ; pause = min(2*pause, writeTextOpenTargetPauseCap) {
		err := rename()
		transient := errors.Is(err, windows.ERROR_ACCESS_DENIED) || errors.Is(err, windows.ERROR_UNABLE_TO_REMOVE_REPLACED)
		if !transient || time.Now().After(deadline) {
			return err
		}
		if info, serr := os.Lstat(abs); serr == nil && info.Mode().Perm()&0o200 == 0 {
			return err
		}
		// An uneven pause keeps the writers from meeting again in step.
		if serr := lockRetrySleep(ctx, pause+rand.N(pause)); serr != nil {
			return serr
		}
	}
}

func handleWriteTextCommand(args []string, hl *HistoryLogger) error {
	o, err := parseWriteTextArgs(args)
	targetSummary := ""
	if o != nil {
		targetSummary = o.target
		if o.writesFrom != "" {
			targetSummary = o.writesFrom
		}
	}
	hl.SetCommand("write-text", targetSummary, "write-text")
	beginRun(runActs, "write-text", targetSummary, append([]string{"write-text"}, args...))
	if isDryRun() {
		return exitClassf(10, "--dry-run is not supported on write-text")
	}
	if perr := refusePlanOutUnsupported("write-text"); perr != nil {
		return perr
	}
	if isAtomicMode() {
		return refuseAtomicIrreversible("write-text", "write-text already writes atomically via a temporary file and does not support multi-step --atomic rollback")
	}
	restoreModes, rmErr := applyPendingRunModes("write-text")
	if rmErr != nil {
		return rmErr
	}
	defer restoreModes()
	if err != nil {
		return err
	}

	maxBytes := maxWriteTextBytes
	if gMax := activeGuardrails().MaxBytes; gMax > 0 && gMax < maxBytes {
		maxBytes = gMax
	}
	if o.writesFrom != "" {
		return runWriteTextBatch(o, maxBytes)
	}
	return runWriteText(o, maxBytes, hl)
}

// writeTextReport is `numbers` and `data` of the answer of one written file.
func writeTextReport(o *writeTextOpts, abs string, input, payload []byte, existed bool, size int64, sourceName string) (numbers, data map[string]interface{}) {
	sum := sha256.Sum256(payload)
	hexSum := hex.EncodeToString(sum[:])
	numbers = map[string]interface{}{"bytesWritten": int64(len(payload))}
	data = map[string]interface{}{
		"path":         abs,
		"bytesWritten": int64(len(payload)),
		"source":       sourceName,
		"created":      !existed,
		"replaced":     existed && !o.appendTo && !o.hasAt,
		"appended":     o.appendTo && existed,
		"sizeBytes":    size,
		"sha256":       hexSum,
	}
	if _, stream, _ := splitStream(abs); stream == "" {
		if o.hasAt || (o.appendTo && existed) {
			if v, err := fileVersionFromFile(abs); err == nil {
				data["version"] = v
			}
		} else {
			data["version"] = fileVersionFromSHA256Hex(hexSum)
		}
	}
	if o.base64 {
		data["encoding"] = "bytes"
		return numbers, data
	}
	_, _, _, lineEndings, _, trailing, lineCount := countLineEndings(string(input))
	enc := o.textEncoding()
	numbers["lines"] = lineCount
	data["encoding"] = enc.Name
	data["bom"] = enc.BOM
	data["lineEndings"] = lineEndings
	data["trailingNewline"] = trailing
	data["lines"] = lineCount
	return numbers, data
}

func runWriteText(o *writeTextOpts, maxBytes int64, hl *HistoryLogger) error {
	if inspectStopped() {
		fmt.Println("Stopped before starting.")
		return nil
	}

	abs, err := normalizeWriteTextTarget(o.target)
	if err != nil {
		return err
	}
	file, stream, err := splitStream(abs)
	if err != nil {
		return err
	}
	if o.sized() && stream != "" {
		return exitClassf(10, "write-text: --fill and --set-length cannot be used on a stream")
	}
	inPlace := stream != "" || o.appendTo || o.hasAt
	if o.ifChanged && stream != "" {
		return exitClassf(10, "write-text: --if-changed compares a whole file and cannot be used on a stream")
	}
	if o.expectVersion != "" && stream != "" {
		return exitClassf(10, "write-text: --expect-version compares a whole file and cannot be used on a stream")
	}
	var missing []string
	var existed bool
	if o.createParents && stream == "" {
		var protection wipeProtection
		if missing, err = missingWriteParents(&protection, o.target, file); err != nil {
			return err
		}
	}
	if len(missing) == 0 {
		// --if-changed and --expect-version may inspect an existing file without --replace.
		if existed, err = validateWriteTextTarget(o.target, file, o.replace || inPlace || o.ifChanged || o.expectVersion != ""); err != nil {
			return withCreateParentsHint(err)
		}
	}
	if stream != "" && !existed {
		return preRunError(fmt.Errorf("write-text: %q is not there, so it cannot get the stream %q: %w", file, stream, os.ErrNotExist))
	}
	var input, payload []byte
	sourceName := "none"
	if o.hasText || o.fromStdin {
		if input, sourceName, err = readWriteTextPayload(o, maxBytes); err != nil {
			return err
		}
		if input, err = o.fitLineEndings(abs, input); err != nil {
			return err
		}
		if payload, err = o.bytesToWrite(input); err != nil {
			return err
		}
	} else if o.hasFill {
		sourceName = "zero"
	}
	if o.sized() {
		if payload, err = o.sizedContent(payload); err != nil {
			return err
		}
	}
	if inspectStopped() {
		return errRunStopped
	}
	releaseTurn, lerr := acquireEditTurns(inspectContext(), []string{file})
	if lerr != nil {
		return lerr
	}
	defer releaseTurn()
	if len(missing) == 0 && stream == "" {
		if _, serr := os.Lstat(file); serr == nil {
			existed = true
		} else if errors.Is(serr, os.ErrNotExist) {
			existed = false
		}
	}
	if o.expectVersion != "" {
		if mismatch, verr := checkExpectedFileVersion(file, o.expectVersion); verr != nil {
			if mismatch != nil {
				verr = mismatch.enrichActivity(verr)
				mismatch.recordRunData()
			}
			return verr
		}
	}
	if existed && !o.replace && !inPlace && !o.ifChanged {
		return &jsonRefusalError{
			code:        10,
			reason:      reasonConflict,
			allowOption: "--replace",
			err:         fmt.Errorf("write-text refused %q: file already exists (pass --replace to overwrite)", abs),
		}
	}
	unchanged := false
	if o.ifChanged && existed {
		if unchanged, err = sameFileBytes(abs, payload); err != nil {
			return preRunError(fmt.Errorf("write-text: cannot compare %q: %w", abs, err))
		}
		if !unchanged && !o.replace {
			return &jsonRefusalError{code: 10, reason: reasonConflict, allowOption: "--replace",
				err: fmt.Errorf("write-text refused %q: file already exists with other content (pass --replace to overwrite)", abs)}
		}
	}
	made := []string{}
	if o.createParents {
		defer func() {
			runNumber("createdFolders", int64(len(made)))
			runData("createdFolders", made)
		}()
		if err := createWriteFolders(missing, &made); err != nil {
			return err
		}
	}
	if unchanged {
		sum := sha256.Sum256(payload)
		hexSum := hex.EncodeToString(sum[:])
		runUndo(false, "none", 0)
		runNumber("bytesWritten", 0)
		runNumber("skippedFiles", 1)
		runData("path", abs)
		runData("status", writeSkippedUnchanged)
		runData("bytesWritten", int64(0))
		runData("sizeBytes", int64(len(payload)))
		runData("sha256", hexSum)
		ver := fileVersionFromSHA256Hex(hexSum)
		runData("version", ver)
		recordFileActivityTouch(servwire.FileActivityActionWrite, abs, ver)
		fmt.Printf("Unchanged: %s (%d bytes)\n", abs, len(payload))
		return nil
	}

	if o.sized() {
		return o.writeSized(abs, payload, sourceName, existed)
	}

	enc := o.textEncoding()
	runStep("write", fmt.Sprintf("Writing text file %s", abs))
	size := int64(len(payload))
	if inPlace {
		if size, existed, err = o.writeInPlace(abs, payload); err != nil {
			return err
		}
	} else if werr := writeTextAtomicMode(abs, payload, o.replace, o.noFlush); werr != nil {
		return werr
	}
	replaced := existed && !o.appendTo && !o.hasAt

	numbers, data := writeTextReport(o, abs, input, payload, existed, size, sourceName)
	if o.ifChanged {
		data["status"] = writeWritten
	}
	runUndo(false, "none", 0)
	for key, value := range numbers {
		runNumber(key, value)
	}
	for key, value := range data {
		runData(key, value)
	}
	if stream == "" {
		ver, _ := data["version"].(string)
		recordFileActivityTouch(servwire.FileActivityActionWrite, abs, ver)
	}
	if o.base64 {
		fmt.Printf("Wrote %d bytes to %s, now %d bytes\n", len(payload), abs, size)
		return nil
	}
	lineCount := data["lines"]

	action, form := "Created", "UTF-8 without BOM"
	switch {
	case replaced:
		action = "Replaced"
	case o.hasAt:
		action = "Changed"
	case o.appendTo && existed:
		action = "Added to"
	}
	if enc.Name != "utf-8" || enc.BOM {
		form = fmt.Sprintf("%s, BOM: %v", enc.Name, enc.BOM)
	}
	fmt.Printf("%s text file: %s (%d bytes, %s, %d lines, source: %s)\n",
		action, abs, len(payload), form, lineCount, sourceName)
	return nil
}
