//go:build windows

package main

import (
	"bufio"
	"context"
	"crypto/md5"
	"crypto/sha1"
	"crypto/sha256"
	"crypto/sha512"
	"encoding/hex"
	"errors"
	"fmt"
	"hash"
	"hash/crc32"
	"io"
	"os"
	"path/filepath"
	"slices"
	"sort"
	"strings"
	"sync"
	"sync/atomic"
	"time"

	"filedo/fsx"
)

// Read-only checksum computation, expected-value verification, and saved list
// generation/verification (FILEDO-0298):
//
//	filedo hash <file|folder|drive|share> [--algo <sha256|sha384|sha512|sha1|md5|crc32>] [--sha256|--sha384|--sha512|--sha1|--md5|--crc32]
//	            [--expect <hex>] [--write <list-file> [--force]] [--check <list-file>]
//	            [--expect-from <file|->] [--eol lf]
//	            [--exclude-dir <glob>].. [--exclude-file <glob>].. [--skip-online-only]
//	            [--json] [nohist]
//
// Several targets (or --items-from) answer one row per file in data.files.
// --expect-from judges each file against "<checksum>  <path>" lines and --eol lf
// hashes CRLF as LF; the default sum is always the bytes on disk (FILEDO-1610).
//
// Read-only by default (only writes a checksum list when --write is explicitly
// requested). To rewrite files in place with a new SHA-256, use `filedo rehash`.

type hashOpts struct {
	selection []string
	target    string
	algo      string // "sha256", "sha384", "sha512", "sha1", "md5", "crc32"
	algoSet   bool
	expect    string
	writePath string
	checkPath string
	force     bool
	// skipOnline leaves a walk-found online-only file unopened.
	skipOnline bool
	excludes   *copyExcludeFilter // folder targets only; nil leaves nothing out
	targets    []string           // several targets named on the command line
	expectFrom string             // --expect-from: the file of expected sums, or -
	expected   map[string]hashExpectation
	eolLF      bool // --eol lf: CRLF is hashed as LF
}

type hashFileEntry struct {
	Path      string `json:"path"`
	Hash      string `json:"hash"`
	SizeBytes int64  `json:"sizeBytes"`
	// FullPath is set in --items-from answers only: Path is relative to a base
	// folder the caller cannot know, so it cannot map answers back to requests.
	FullPath string `json:"fullPath,omitempty"`
}

type hashDiffEntry struct {
	Path     string `json:"path"`
	Expected string `json:"expected"`
	Actual   string `json:"actual"`
}

type manifestRow struct {
	rel  string
	hash string
	line int
}

func normalizeHashAlgo(raw string) (string, error) {
	switch strings.ToLower(strings.TrimSpace(raw)) {
	case "sha256", "sha-256":
		return "sha256", nil
	case "sha384", "sha-384":
		return "sha384", nil
	case "sha512", "sha-512":
		return "sha512", nil
	case "sha1", "sha-1":
		return "sha1", nil
	case "md5":
		return "md5", nil
	case "crc32", "crc-32":
		return "crc32", nil
	default:
		return "", exitClassf(10, "unsupported checksum algorithm %q (supported: sha256, sha384, sha512, sha1, md5, crc32)", raw)
	}
}

func hashHexLen(algo string) int {
	switch algo {
	case "crc32":
		return crc32.Size * 2
	case "md5":
		return md5.Size * 2
	case "sha1":
		return sha1.Size * 2
	case "sha384":
		return sha512.Size384 * 2
	case "sha512":
		return sha512.Size * 2
	default:
		return sha256.Size * 2
	}
}

func algoFromHexLen(n int) string {
	switch n {
	case sha256.Size * 2:
		return "sha256"
	case sha512.Size384 * 2:
		return "sha384"
	case sha512.Size * 2:
		return "sha512"
	case sha1.Size * 2:
		return "sha1"
	case md5.Size * 2:
		return "md5"
	case crc32.Size * 2:
		return "crc32"
	default:
		return ""
	}
}

func formatHashHex(algo, rawHex string) string {
	if algo == "crc32" {
		return strings.ToUpper(rawHex)
	}
	return strings.ToLower(rawHex)
}

func newHasher(algo string) (hash.Hash, error) {
	switch algo {
	case "sha256":
		return sha256.New(), nil
	case "sha384":
		return sha512.New384(), nil
	case "sha512":
		return sha512.New(), nil
	case "sha1":
		return sha1.New(), nil
	case "md5":
		return md5.New(), nil
	case "crc32":
		return crc32.NewIEEE(), nil
	default:
		return nil, exitClassf(10, "unsupported checksum algorithm %q", algo)
	}
}

func isHexString(s string) bool {
	if len(s) == 0 {
		return false
	}
	for i := 0; i < len(s); i++ {
		c := s[i]
		if !((c >= '0' && c <= '9') || (c >= 'a' && c <= 'f') || (c >= 'A' && c <= 'F')) {
			return false
		}
	}
	return true
}

func parseHashArgs(args []string) (*hashOpts, error) {
	return parseHashSelectionArgs(args, false)
}

func parseHashSelectionArgs(args []string, listed bool) (*hashOpts, error) {
	o := &hashOpts{
		algo: "sha256",
	}
	var pos []string
	endOpts := false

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
			case "--algo", "-algo", "--alg", "-alg":
				v, err := consumeFlagValue(args, &i, key, inlineVal, hasEq)
				if err != nil {
					return nil, err
				}
				a, err := normalizeHashAlgo(v)
				if err != nil {
					return nil, err
				}
				o.algo = a
				o.algoSet = true
				continue

			case "--sha256", "-sha256", "--sha384", "-sha384", "--sha512", "-sha512", "--sha1", "-sha1", "--md5", "-md5", "--crc32", "-crc32":
				if hasEq {
					return nil, exitClassf(10, "%s does not take a value", key)
				}
				o.algo = strings.TrimLeft(key, "-")
				o.algoSet = true
				continue

			case "--expect", "-expect", "--equal", "-equal":
				v, err := consumeFlagValue(args, &i, key, inlineVal, hasEq)
				if err != nil {
					return nil, err
				}
				o.expect = strings.TrimSpace(v)
				if o.expect == "" {
					return nil, exitClassf(10, "%s requires a hex checksum value", key)
				}
				continue

			case "--expect-from", "-expect-from":
				v, err := consumeFlagValue(args, &i, key, inlineVal, hasEq)
				if err != nil {
					return nil, err
				}
				o.expectFrom = strings.TrimSpace(v)
				if o.expectFrom == "" {
					return nil, exitClassf(10, "%s requires a file of expected checksums or -", key)
				}
				continue

			case "--eol", "-eol":
				v, err := consumeFlagValue(args, &i, key, inlineVal, hasEq)
				if err != nil {
					return nil, err
				}
				if !strings.EqualFold(strings.TrimSpace(v), "lf") {
					return nil, exitClassf(10, "--eol takes lf, not %q", v)
				}
				o.eolLF = true
				continue

			case "--write", "-write", "--out", "-out":
				v, err := consumeFlagValue(args, &i, key, inlineVal, hasEq)
				if err != nil {
					return nil, err
				}
				o.writePath = strings.TrimSpace(v)
				if o.writePath == "" {
					return nil, exitClassf(10, "%s requires an output file path", key)
				}
				continue

			case "--check", "-check", "--verify", "-verify":
				v, err := consumeFlagValue(args, &i, key, inlineVal, hasEq)
				if err != nil {
					return nil, err
				}
				o.checkPath = strings.TrimSpace(v)
				if o.checkPath == "" {
					return nil, exitClassf(10, "%s requires a checksum list file path", key)
				}
				continue

			case "--exclude-dir", "-exclude-dir", "--exclude-file", "-exclude-file":
				v, err := consumeFlagValue(args, &i, key, inlineVal, hasEq)
				if err != nil {
					return nil, err
				}
				if o.excludes == nil {
					o.excludes = newCopyExcludeFilter()
				}
				if strings.HasSuffix(key, "dir") {
					err = o.excludes.addDir("--exclude-dir", v)
				} else {
					err = o.excludes.addFile("--exclude-file", v)
				}
				if err != nil {
					return nil, err
				}
				continue

			case skipOnlineOnlyFlag, "-skip-online-only":
				if hasEq {
					return nil, exitClassf(10, "%s does not take a value", key)
				}
				o.skipOnline = true
				continue

			case "--force", "-force", "-y", "--yes", "--replace", "-replace":
				if hasEq {
					return nil, exitClassf(10, "%s does not take a value", key)
				}
				o.force = true
				continue
			}

			if strings.HasPrefix(tok, "-") {
				return nil, exitClassf(10, "unknown option %q for hash", tok)
			}
		}
		pos = append(pos, tok)
	}

	if listed && len(pos) != 0 {
		return nil, exitClassf(10, "hash takes either a target path or --items-from, not both")
	}
	if !listed && len(pos) == 0 {
		return nil, exitClassf(10, "hash requires a file, folder, drive or share path: filedo hash <path> [--algo sha256|sha384|sha512|sha1|md5|crc32] [--expect <hex> | --write <file> | --check <file>]")
	}
	modes := 0
	if o.expect != "" {
		modes++
	}
	if o.writePath != "" {
		modes++
	}
	if o.checkPath != "" {
		modes++
	}
	if o.expectFrom != "" {
		modes++
	}
	if modes > 1 {
		return nil, exitClassf(10, "--expect, --expect-from, --write and --check cannot be combined")
	}
	if len(pos) > 1 && o.checkPath != "" {
		return nil, exitClassf(10, "--check verifies one target; put several items into %s", itemsFromFlag)
	}

	if !o.excludes.empty() && (listed || len(pos) > 1 || o.expect != "" || o.expectFrom != "") {
		return nil, exitClassf(10, "--exclude-dir and --exclude-file apply to one folder target; they cannot be combined with several targets, --items-from, --expect or --expect-from")
	}

	if o.expect != "" {
		exp := o.expect
		if idx := strings.IndexByte(exp, ':'); idx > 0 {
			prefix := exp[:idx]
			a, err := normalizeHashAlgo(prefix)
			if err != nil {
				return nil, err
			}
			if o.algoSet && o.algo != a {
				return nil, exitClassf(10, "--algo %s conflicts with prefix %q in --expect", o.algo, prefix)
			}
			o.algo = a
			o.algoSet = true
			exp = strings.TrimSpace(exp[idx+1:])
		}
		if !isHexString(exp) {
			return nil, exitClassf(10, "invalid expected checksum %q: must be hexadecimal", o.expect)
		}
		wantLen := hashHexLen(o.algo)
		if len(exp) != wantLen {
			hint := ""
			if detected := algoFromHexLen(len(exp)); detected != "" && !o.algoSet {
				hint = fmt.Sprintf("; pass --algo %s for %s checksums", detected, strings.ToUpper(detected))
			}
			return nil, exitClassf(10, "expected %s checksum must be %d hex characters, got %d%s", strings.ToUpper(o.algo), wantLen, len(exp), hint)
		}
		o.expect = formatHashHex(o.algo, exp)
	}

	if !listed {
		o.target, o.targets = pos[0], pos
	}
	return o, nil
}

func handleHashCommand(args []string, hl *HistoryLogger) error {
	return handleHashSelection(args, nil, "", append([]string{"hash"}, args...), hl)
}

func handleHashSelection(args, items []string, listFile string, raw []string, hl *HistoryLogger) error {
	o, err := parseHashSelectionArgs(args, items != nil)
	target := ""
	kind := runActs
	if o != nil {
		if items != nil {
			o.target, o.selection = listFile, items
		}
		target = o.target
		if o.expect != "" || o.checkPath != "" || o.expectFrom != "" {
			kind = runJudges
		}
	}
	hl.SetCommand("hash", target, "hash")
	beginRun(kind, "hash", target, raw)
	if perr := refusePlanOutUnsupported("hash"); perr != nil {
		return perr
	}
	if err != nil {
		return err
	}
	// Several targets, and any --expect-from, take the rows of a list.
	if o.selection == nil && (len(o.targets) > 1 || o.expectFrom != "") {
		selection, serr := absoluteHashItems(o.targets)
		if serr != nil {
			return serr
		}
		o.selection, o.target = selection, selection[0]
	}
	if o.expectFrom != "" {
		if listFile == itemsFromStdin && o.expectFrom == itemsFromStdin {
			return exitClassf(10, "standard input can carry %s or --expect-from, not both", itemsFromFlag)
		}
		if err := o.loadExpected(); err != nil {
			return err
		}
	}
	if o.writePath == "" && isDryRun() {
		return refuseDryRunOnReadOnly("hash", "computing or verifying checksums without --write is read-only")
	}
	op := "hash"
	if o.writePath != "" {
		op = "hash-write"
	}
	restoreModes, rmErr := applyPendingRunModes(op)
	if rmErr != nil {
		return rmErr
	}
	defer restoreModes()
	return runHash(o, hl)
}

func computeFileChecksum(path, algo string, buf []byte) (string, int64, error) {
	return computeChecksum(path, algo, buf, false)
}

// computeChecksum is computeFileChecksum with --eol lf: CRLF pairs are hashed
// as LF. The count stays the bytes read from the file.
func computeChecksum(path, algo string, buf []byte, eolLF bool) (string, int64, error) {
	var r io.ReadCloser
	err := withLockRetry(nil, path, func() error {
		if benchWantsNoBufferingRead() {
			var oerr error
			r, oerr = openBenchSource(nil, path)
			return oerr
		}
		f, oerr := inspectOpen(path)
		if oerr == nil {
			r = f
		}
		return oerr
	})
	if err != nil {
		return "", 0, err
	}
	defer r.Close()

	h, err := newHasher(algo)
	if err != nil {
		return "", 0, err
	}
	var sink io.Writer = h
	var lf *lfWriter
	if eolLF {
		lf = &lfWriter{w: h}
		sink = lf
	}
	n, err := copyWithStop(sink, r, buf)
	if err != nil {
		return "", n, err
	}
	if lf != nil {
		lf.flush()
	}
	return formatHashHex(algo, hex.EncodeToString(h.Sum(nil))), n, nil
}

func sameCanonicalPath(a, b string) bool {
	if a == "" || b == "" {
		return false
	}
	ca, err1 := fsx.Abs(a)
	cb, err2 := fsx.Abs(b)
	if err1 != nil || err2 != nil {
		return strings.EqualFold(filepath.Clean(a), filepath.Clean(b))
	}
	return strings.EqualFold(filepath.Clean(ca), filepath.Clean(cb))
}

func runHash(o *hashOpts, hl *HistoryLogger) error {
	if inspectStopped() {
		fmt.Println("Stopped before starting.")
		return nil
	}
	if o.selection != nil {
		if o.checkPath != "" {
			return runHashCheck(o.target, true, o, hl)
		}
		return runHashComputeOrWrite(o.target, true, o, hl)
	}

	absTarget, err := normalizeInspectTarget(o.target)
	if err != nil {
		return err
	}
	targetInfo, err := inspectStat(absTarget)
	if err != nil {
		return preRunError(fmt.Errorf("hash: %q cannot be opened: %w", absTarget, err))
	}

	if !o.excludes.empty() && !targetInfo.IsDir() {
		return exitClassf(10, "--exclude-dir and --exclude-file apply to a folder; %q is a file", absTarget)
	}

	if o.expect != "" {
		if targetInfo.IsDir() {
			return exitClassf(10, "--expect compares one file against a checksum value; %q is a folder (use --check <list> for folders)", absTarget)
		}
		return runHashExpect(absTarget, o, hl)
	}
	if o.checkPath != "" {
		return runHashCheck(absTarget, targetInfo.IsDir(), o, hl)
	}
	return runHashComputeOrWrite(absTarget, targetInfo.IsDir(), o, hl)
}

func runHashExpect(absFile string, o *hashOpts, hl *HistoryLogger) error {
	runStep("hash", fmt.Sprintf("Checking %s checksum of %s", strings.ToUpper(o.algo), filepath.Base(absFile)))
	buf := make([]byte, scaledBufferSize(256<<10, 1<<20, 64<<10))
	actual, nbytes, err := computeChecksum(absFile, o.algo, buf, o.eolLF)
	if errors.Is(err, errRunStopped) {
		if guardTimeBudgetExpired() && !runStopRequested() {
			runNumber("hashedFiles", int64(0))
			runNumber("hashedBytes", nbytes)
			return guardBudgetErr(fmt.Sprintf("hashed %s of %s", formatBytesInt64(nbytes), filepath.Base(absFile)))
		}
		fmt.Println("Stopped before completion.")
		return nil
	}
	if err != nil {
		return err
	}

	matched := strings.EqualFold(actual, o.expect)
	runNumber("hashedFiles", 1)
	runNumber("hashedBytes", nbytes)
	if matched {
		runNumber("matchedFiles", 1)
		runNumber("differedFiles", 0)
	} else {
		runNumber("matchedFiles", 0)
		runNumber("differedFiles", 1)
	}
	runSetData(map[string]interface{}{
		"target":    absFile,
		"algorithm": o.algo,
		"expected":  o.expect,
		"actual":    actual,
		"match":     matched,
		"sizeBytes": nbytes,
	})

	if matched {
		fmt.Printf("MATCHES (%s): %s  %s\n", o.algo, filepath.Base(absFile), actual)
		runSummary(fmt.Sprintf("Matches (%s): %s", o.algo, filepath.Base(absFile)))
		return nil
	}

	fmt.Printf("DIFFERS (%s): %s\n  expected: %s\n  actual:   %s\n", o.algo, filepath.Base(absFile), o.expect, actual)
	runItem("differed", absFile, fmt.Sprintf("expected %s, got %s", o.expect, actual))
	runSummary(fmt.Sprintf("Differs (%s): %s", o.algo, filepath.Base(absFile)))
	return recordedDefect("checksum-mismatch",
		fmt.Sprintf("checksum differs for %s (%s): expected %s, got %s", filepath.Base(absFile), o.algo, o.expect, actual),
		map[string]interface{}{
			"path":      absFile,
			"algorithm": o.algo,
			"expected":  o.expect,
			"actual":    actual,
		})
}

type walkFileTarget struct {
	rel    string
	full   string
	online bool // found by a walk, data not on this disk
}

// hashExcludesRel reports whether a list row lies in an excluded folder or names
// an excluded file, so --check leaves out what the walk leaves out.
func hashExcludesRel(f *copyExcludeFilter, rel string) bool {
	if f.empty() {
		return false
	}
	parts := strings.Split(rel, "/")
	last := len(parts) - 1
	for i := 0; i < last; i++ {
		if f.matchesDir(parts[i], strings.Join(parts[:i+1], "/")) {
			return true
		}
	}
	return f.matchesFile(parts[last], rel)
}

func walkRegularFilesForHash(absRoot string, excludePaths []string, excludes *copyExcludeTracker) (files []walkFileTarget, unreadable []unreadableEntry, causes *causeKeeper, stopped bool) {
	causes = &causeKeeper{}
	isExcluded := func(full string) bool {
		for _, ex := range excludePaths {
			if sameCanonicalPath(full, ex) {
				return true
			}
		}
		return false
	}

	type rawUnreadable struct {
		path string
		err  error
	}
	var (
		mu             sync.Mutex
		rawUnreadables []rawUnreadable
	)

	workers := workersForPaths(WorkloadMetadataWalk, absRoot)
	werr := walkDirParallel(workers, walkDirTask{dir: absRoot, rel: ""}, inspectStopped, inspectReadDir, func(task walkDirTask, des []os.DirEntry, rerr error) ([]walkDirTask, error) {
		if rerr != nil {
			if leaveOutWindowsOwn(absRoot, task.dir) {
				return nil, nil
			}
			p := slashRel(task.rel)
			if p == "" {
				p = absRoot
			}
			mu.Lock()
			rawUnreadables = append(rawUnreadables, rawUnreadable{path: p, err: rerr})
			mu.Unlock()
			return nil, nil
		}

		var (
			subs      []walkDirTask
			localFile []walkFileTarget
			localUnr  []rawUnreadable
		)
		for _, de := range des {
			if inspectStopped() {
				return nil, errRunStopped
			}
			name := de.Name()
			full := fsx.Child(task.dir, name)
			itemRel := name
			if task.rel != "" {
				itemRel = filepath.Join(task.rel, name)
			}
			relS := slashRel(itemRel)

			if isExcluded(full) || leaveOutPagingFile(absRoot, full) {
				continue
			}
			// The folder entry is enough: a kept file is opened to be hashed.
			fi, lerr := inspectEntryInfo(de)
			if lerr != nil {
				localUnr = append(localUnr, rawUnreadable{path: relS, err: lerr})
				continue
			}
			if isInspectReparseLink(full, fi) {
				continue
			}
			if fi.IsDir() {
				if _, skip := excludes.matchDir(full, name, relS); !skip {
					subs = append(subs, walkDirTask{dir: full, rel: itemRel})
				}
				continue
			}
			if !isInspectRegularFile(full, fi) {
				continue
			}
			if _, skip := excludes.matchFile(full, name, relS); skip {
				continue
			}
			localFile = append(localFile, walkFileTarget{rel: relS, full: full, online: isOnlineOnly(fi)})
		}

		if len(localFile) > 0 || len(localUnr) > 0 {
			mu.Lock()
			files = append(files, localFile...)
			rawUnreadables = append(rawUnreadables, localUnr...)
			mu.Unlock()
		}
		return subs, nil
	})
	if errors.Is(werr, errRunStopped) {
		stopped = true
	}

	sort.Slice(files, func(i, j int) bool {
		li, lj := strings.ToLower(files[i].rel), strings.ToLower(files[j].rel)
		if li != lj {
			return li < lj
		}
		return files[i].rel < files[j].rel
	})
	sort.Slice(rawUnreadables, func(i, j int) bool {
		li, lj := strings.ToLower(rawUnreadables[i].path), strings.ToLower(rawUnreadables[j].path)
		if li != lj {
			return li < lj
		}
		return rawUnreadables[i].path < rawUnreadables[j].path
	})
	for _, u := range rawUnreadables {
		reason := u.err.Error()
		unreadable = append(unreadable, unreadableEntry{Path: u.path, Reason: reason})
		runItem("unreadable", u.path, reason)
		causes.keep(u.err)
	}
	return files, unreadable, causes, stopped
}

type hashCheckpointEntry struct {
	Rel         string          `json:"rel"`
	Hash        string          `json:"hash"`
	Fingerprint fileFingerprint `json:"fingerprint"`
}

type hashCheckpointState struct {
	Schema    string                         `json:"schema"`
	Version   int                            `json:"version"`
	Target    string                         `json:"target"`
	Algo      string                         `json:"algo"`
	Mode      string                         `json:"mode"`
	Entries   map[string]hashCheckpointEntry `json:"entries"`
	UpdatedAt time.Time                      `json:"updatedAt"`
}

const (
	hashCheckpointSchema  = "filedo.hash-checkpoint"
	hashCheckpointVersion = 1
)

func loadValidHashCheckpoint(cpPath, algo, mode string) map[string]hashCheckpointEntry {
	out := make(map[string]hashCheckpointEntry)
	if cpPath == "" {
		return out
	}
	var st hashCheckpointState
	if err := loadCheckpointJSON(cpPath, &st); err != nil {
		if !errors.Is(err, os.ErrNotExist) {
			removeCheckpoint(cpPath)
		}
		return out
	}
	if st.Schema != hashCheckpointSchema || st.Version != hashCheckpointVersion ||
		st.Algo != algo || st.Mode != mode ||
		st.UpdatedAt.IsZero() || checkpointNow().Sub(st.UpdatedAt) > checkpointRetention {
		removeCheckpoint(cpPath)
		return out
	}
	for k, v := range st.Entries {
		v.Hash = formatHashHex(algo, v.Hash)
		out[k] = v
	}
	return out
}

func runHashComputeOrWrite(absTarget string, isDir bool, o *hashOpts, hl *HistoryLogger) error {
	var entries []hashFileEntry
	var unreadable []unreadableEntry
	causes := &causeKeeper{}
	var hashedBytes int64
	var resumedFiles int64
	var absWrite string
	var excludePaths []string
	var selectionPaths map[string]string
	var excluded *copyExcludeTracker
	var onlineTally onlineOnlyTally
	if o.writePath != "" {
		var err error
		absWrite, err = normalizeInspectTarget(o.writePath)
		if err != nil {
			return err
		}
		if !isDir && sameCanonicalPath(absTarget, absWrite) {
			return exitClassf(10, "checksum list path %q cannot be the same as the input file", absWrite)
		}
		if !o.force {
			if _, serr := inspectLstat(absWrite); serr == nil {
				runNext(outcomeNext{AllowOption: "--force", Hint: "Pass --force to overwrite the existing checksum list."})
				return exitClassf(10, "checksum list %q already exists; pass --force to replace it", absWrite)
			}
		}
		excludePaths = []string{absWrite, fsx.PartialName(absWrite)}
	}

	if !isDir {
		if isDryRun() && o.writePath != "" {
			st, serr := inspectStat(absTarget)
			if serr != nil {
				return serr
			}
			runNumber("plannedFiles", int64(1))
			runNumber("plannedBytes", st.Size())
			runSetData(map[string]interface{}{
				"dryRun":       true,
				"outputPath":   absWrite,
				"algo":         o.algo,
				"undoFeasible": false,
				"undoStorage":  "none",
			})
			fmt.Printf("Dry run (hash --write): would hash 1 file (%s) and write %s; nothing written.\n",
				formatBytesInt64(st.Size()), absWrite)
			return nil
		}
		buf := make([]byte, scaledBufferSize(256<<10, 1<<20, 64<<10))
		runStep("hash", fmt.Sprintf("Computing %s checksum", strings.ToUpper(o.algo)))
		sum, nbytes, err := computeChecksum(absTarget, o.algo, buf, o.eolLF)
		if errors.Is(err, errRunStopped) {
			if guardTimeBudgetExpired() && !runStopRequested() {
				runNumber("hashedFiles", int64(0))
				runNumber("hashedBytes", nbytes)
				return guardBudgetErr(fmt.Sprintf("hashed %s of %s", formatBytesInt64(nbytes), filepath.Base(absTarget)))
			}
			fmt.Println("Stopped before completion.")
			return nil
		}
		if err != nil {
			return err
		}
		hashedBytes = nbytes
		entries = []hashFileEntry{{
			Path:      filepath.Base(absTarget),
			Hash:      sum,
			SizeBytes: nbytes,
		}}
	} else {
		resumeMode := isResumeMode()
		resetMode := isResetMode()
		if resumeMode || resetMode {
			sweepExpiredCheckpoints()
		}
		modeKey := "compute"
		if o.writePath != "" {
			modeKey = "write:" + strings.ToLower(absWrite)
		} else if o.expect != "" {
			modeKey = "expect:" + o.expect
		}
		if o.eolLF {
			modeKey += "+eol-lf"
		}
		hashCPPath, _ := checkpointPath("hash", hashTargetKey(absTarget, o.selection)+"\x00"+o.algo+"\x00"+modeKey)
		if resetMode {
			removeCheckpoint(hashCPPath)
		}
		var priorEntries map[string]hashCheckpointEntry
		if resumeMode && !resetMode {
			priorEntries = loadValidHashCheckpoint(hashCPPath, o.algo, modeKey)
		}

		runStep("scan", fmt.Sprintf("Scanning %s", absTarget))
		excluded = newCopyExcludeTracker(o.excludes)
		targets, walkUnreadable, walkCauses, stopped := hashWalkTargets(absTarget, o, excludePaths, excluded)
		if stopped {
			if guardTimeBudgetExpired() && !runStopRequested() {
				runNumber("hashedFiles", int64(0))
				runNumber("hashedBytes", int64(0))
				recordResumeNext("Re-run hash with --resume to continue from the saved checkpoint.")
				return guardBudgetErr(fmt.Sprintf("scanned %d file(s) before hashing started", len(targets)))
			}
			fmt.Println("Stopped before completion.")
			return nil
		}
		if o.skipOnline {
			targets = slices.DeleteFunc(targets, func(t walkFileTarget) bool {
				if t.online {
					onlineTally.addSkipped(t.rel)
				}
				return t.online
			})
		}
		if scope := activeGuardrails().scope(); scope.MaxFiles > 0 || scope.MaxBytes > 0 {
			if o.writePath != "" {
				var totalBytes int64
				if scope.MaxBytes > 0 {
					for _, t := range targets {
						fi, serr := inspectStat(t.full)
						if serr != nil {
							return preRunError(fmt.Errorf("cannot inspect %q: %w", t.full, serr))
						}
						totalBytes += fi.Size()
					}
				}
				if gerr := refuseGuardrailPreflight("hash --write", int64(len(targets)), totalBytes, scope); gerr != nil {
					return gerr
				}
			} else {
				if scope.MaxFiles > 0 && int64(len(targets)) > scope.MaxFiles {
					targets = targets[:scope.MaxFiles]
				}
				if scope.MaxBytes > 0 {
					var kept []walkFileTarget
					var sumBytes int64
					for _, t := range targets {
						fi, serr := inspectStat(t.full)
						if serr != nil {
							kept = append(kept, t)
							continue
						}
						if sumBytes+fi.Size() > scope.MaxBytes && len(kept) > 0 {
							break
						}
						sumBytes += fi.Size()
						kept = append(kept, t)
					}
					targets = kept
				}
			}
		}
		unreadable = append(unreadable, walkUnreadable...)
		if c := walkCauses.get(); c != nil {
			causes.keep(c)
		}
		if isDryRun() && o.writePath != "" {
			var plannedBytes int64
			for _, t := range targets {
				if fi, serr := inspectStat(t.full); serr == nil {
					plannedBytes += fi.Size()
				}
			}
			runNumber("plannedFiles", int64(len(targets)))
			runNumber("plannedBytes", plannedBytes)
			runNumber("unreadableFiles", int64(len(unreadable)))
			excluded.recordOutcome()
			onlineTally.report()
			runSetData(map[string]interface{}{
				"dryRun":       true,
				"outputPath":   absWrite,
				"algo":         o.algo,
				"undoFeasible": false,
				"undoStorage":  "none",
			})
			fmt.Printf("Dry run (hash --write): would hash %d file(s) (%s) and write %s; nothing written.\n",
				len(targets), formatBytesInt64(plannedBytes), absWrite)
			if o.selection != nil && len(unreadable) > 0 {
				return causes.classify(fmt.Errorf("hash selection incomplete: %d item(s) could not be read", len(unreadable)))
			}
			return nil
		}
		if o.selection != nil {
			selectionPaths = make(map[string]string, len(targets))
			for _, t := range targets {
				selectionPaths[t.rel] = t.full
			}
		}

		runStep("hash", fmt.Sprintf("Computing %s checksums for %d file(s)", strings.ToUpper(o.algo), len(targets)))
		type hashOneResult struct {
			sum     string
			nbytes  int64
			fp      fileFingerprint
			hasFP   bool
			resumed bool
			err     error
		}
		results := make([]hashOneResult, len(targets))
		bufSize := scaledBufferSize(256<<10, 1<<20, 64<<10)
		bufPool := sync.Pool{New: func() any { return make([]byte, bufSize) }}
		hp := planHash(absTarget, targets)
		workers := workersForPaths(WorkloadCPURead, absTarget)
		if hp.Workers > 0 {
			workers = hp.Workers
		}
		var resumedCount atomic.Int64
		parallelForEach(workers, targets, inspectStopped, func(idx int, t walkFileTarget) {
			key := strings.ToLower(t.rel)
			if len(priorEntries) > 0 {
				if ce, ok := priorEntries[key]; ok {
					if fi, serr := inspectStat(t.full); serr == nil && verifyFileFingerprint(t.full, fi, ce.Fingerprint) == "" {
						resumedCount.Add(1)
						results[idx] = hashOneResult{
							sum:     ce.Hash,
							nbytes:  ce.Fingerprint.Size,
							fp:      ce.Fingerprint,
							hasFP:   true,
							resumed: true,
						}
						return
					}
				}
			}
			b := bufPool.Get().([]byte)
			sum, nb, herr := computeChecksum(t.full, o.algo, b, o.eolLF)
			bufPool.Put(b)
			res := hashOneResult{sum: sum, nbytes: nb, err: herr}
			if herr == nil && sum != "" {
				if fi, serr := inspectStat(t.full); serr == nil {
					if fp, ferr := computeFileFingerprint(t.full, fi); ferr == nil {
						res.fp = fp
						res.hasFP = true
					}
				}
			}
			results[idx] = res
		})
		resumedFiles = resumedCount.Load()
		saveHashCheckpoint := func() {
			if hashCPPath == "" {
				return
			}
			saved := make(map[string]hashCheckpointEntry, len(targets))
			for i, t := range targets {
				res := results[i]
				if res.err == nil && res.sum != "" && res.hasFP {
					saved[strings.ToLower(t.rel)] = hashCheckpointEntry{
						Rel:         t.rel,
						Hash:        res.sum,
						Fingerprint: res.fp,
					}
				}
			}
			if len(saved) > 0 {
				_ = saveCheckpointJSON(hashCPPath, hashCheckpointState{
					Schema:    hashCheckpointSchema,
					Version:   hashCheckpointVersion,
					Target:    absTarget,
					Algo:      o.algo,
					Mode:      modeKey,
					Entries:   saved,
					UpdatedAt: checkpointNow().UTC(),
				})
			}
		}
		if inspectStopped() {
			saveHashCheckpoint()
			recordResumeNext("Re-run hash with --resume to skip already-hashed unchanged files.")
			if guardTimeBudgetExpired() && !runStopRequested() {
				var doneFiles, doneBytes int64
				for _, res := range results {
					if res.err == nil && res.sum != "" {
						doneFiles++
						doneBytes += res.nbytes
					}
				}
				runNumber("hashedFiles", doneFiles)
				runNumber("hashedBytes", doneBytes)
				if resumedFiles > 0 {
					runNumber("resumedFiles", resumedFiles)
				}
				return guardBudgetErr(fmt.Sprintf("hashed %d of %d file(s) (%s)", doneFiles, len(targets), formatBytesInt64(doneBytes)))
			}
			fmt.Println("Stopped before completion.")
			return nil
		}
		for i, t := range targets {
			res := results[i]
			if errors.Is(res.err, errRunStopped) {
				saveHashCheckpoint()
				recordResumeNext("Re-run hash with --resume to skip already-hashed unchanged files.")
				fmt.Println("Stopped before completion.")
				return nil
			}
			if res.err != nil {
				unreadable = append(unreadable, unreadableEntry{Path: t.rel, Reason: res.err.Error()})
				runItem("unreadable", t.rel, res.err.Error())
				causes.keep(res.err)
				continue
			}
			hashedBytes += res.nbytes
			if t.online && !res.resumed {
				onlineTally.addRead()
			}
			entries = append(entries, hashFileEntry{
				Path:      t.rel,
				Hash:      res.sum,
				SizeBytes: res.nbytes,
				FullPath:  selectionPaths[t.rel],
			})
		}
		if len(unreadable) > 0 {
			saveHashCheckpoint()
			recordResumeNext("Re-run hash with --resume to skip already-hashed unchanged files.")
		} else {
			removeCheckpoint(hashCPPath)
		}
	}

	if entries == nil {
		entries = []hashFileEntry{}
	}
	if unreadable == nil {
		unreadable = []unreadableEntry{}
	}
	onlineSkipped, onlineEntries := onlineTally.report()
	incomplete := len(unreadable) > 0 || onlineSkipped > 0

	if absWrite != "" && (!incomplete || o.selection == nil) {
		if err := writeChecksumListAtomic(absWrite, entries, o.force); err != nil {
			if isVerifyMismatch(err) {
				return err
			}
			if errors.Is(err, fsx.ErrDestinationExists) {
				runNext(outcomeNext{AllowOption: "--force", Hint: "Pass --force to overwrite the existing checksum list."})
				return exitClassf(10, "checksum list %q already exists; pass --force to replace it", absWrite)
			}
			return fmt.Errorf("cannot write checksum list %q: %w", absWrite, err)
		}
		runArtifact("manifest", absWrite)
		recordReceiptFileFromDisk("written", "", absWrite, isVerifiedMode())
		runReportFile(absWrite)
	}

	runNumber("hashedFiles", len(entries))
	runNumber("hashedBytes", hashedBytes)
	runNumber("unreadableEntries", len(unreadable))
	if resumedFiles > 0 {
		runNumber("resumedFiles", resumedFiles)
	}

	data := map[string]interface{}{
		"target":     absTarget,
		"algorithm":  o.algo,
		"incomplete": incomplete,
		"files":      entries,
		"unreadable": unreadable,
	}
	if resumedFiles > 0 {
		data["resumed"] = true
	}
	if onlineSkipped > 0 {
		data["onlineOnly"] = onlineEntries
	}
	if !isDir && len(entries) == 1 {
		data["hash"] = entries[0].Hash
		data["sizeBytes"] = entries[0].SizeBytes
	}
	if absWrite != "" && (!incomplete || o.selection == nil) {
		data["manifest"] = absWrite
	}
	var differed int64
	if o.expect != "" {
		for _, e := range entries {
			if !strings.EqualFold(e.Hash, o.expect) {
				differed++
				runDefect("checksum-mismatch", fmt.Sprintf("checksum differs: %s", e.Path),
					map[string]interface{}{"path": e.Path, "expected": o.expect, "actual": e.Hash})
			}
		}
		runNumber("matchedFiles", int64(len(entries))-differed)
		runNumber("differedFiles", differed)
		data["expected"] = o.expect
	}
	var unmatched int64
	if o.expectFrom != "" {
		unmatched = o.judgeExpected(entries, unreadable, selectionPaths, data)
	}
	if o.eolLF {
		data["eol"] = "lf"
	}
	excluded.recordOutcome()
	runSetData(data)
	if isReceiptEnabled() {
		for _, e := range entries {
			full := absTarget
			if e.FullPath != "" {
				full = e.FullPath
			} else if isDir {
				full = fsx.Under(absTarget, filepath.FromSlash(e.Path))
			}
			shaHex := ""
			if o.algo == "sha256" && !o.eolLF {
				shaHex = e.Hash
			}
			recordReceiptFile("hashed", "", full, e.SizeBytes, shaHex, false)
		}
	}

	lines := longText()
	for _, e := range entries {
		fmt.Fprintf(lines, "%s  %s\n", e.Hash, e.Path)
	}
	_ = lines.Flush()
	if len(unreadable) > 0 {
		fmt.Printf("\nUnreadable (%d):\n", len(unreadable))
		for _, u := range unreadable {
			fmt.Printf("  %s (%s)\n", u.Path, u.Reason)
		}
	}
	if absWrite != "" && (!incomplete || o.selection == nil) {
		fmt.Printf("\nWrote %s checksum list (%d file(s)) to %s\n", strings.ToUpper(o.algo), len(entries), absWrite)
	} else if isDir {
		suffix := ""
		if len(unreadable) > 0 {
			suffix = fmt.Sprintf(" - INCOMPLETE (%d unreadable)", len(unreadable))
		}
		if onlineSkipped > 0 {
			suffix += fmt.Sprintf(" - INCOMPLETE (%d online-only not read)", onlineSkipped)
		}
		fmt.Printf("\nTotal (%s): %d file(s), %s%s\n",
			o.algo, len(entries), formatBytesInt64(hashedBytes), suffix)
	}

	summary := fmt.Sprintf("Hashed (%s): %d file(s), %s", o.algo, len(entries), formatBytesInt64(hashedBytes))
	if len(unreadable) > 0 {
		summary += fmt.Sprintf(" (incomplete: %d unreadable)", len(unreadable))
	}
	if onlineSkipped > 0 {
		summary += fmt.Sprintf(" (incomplete: %d online-only not read)", onlineSkipped)
	}
	if excluded.active() {
		fmt.Println(excluded.summaryText())
		summary += ", " + excluded.summaryText()
	}
	runSummary(summary)

	if differed > 0 {
		return recordedDefectError{defectf("%d of %d checksums differ", differed, len(entries))}
	}
	if unmatched > 0 {
		return recordedDefectError{defectf("%d checksum(s) did not match %s", unmatched, o.expectFrom)}
	}
	if incomplete {
		return causes.classify(fmt.Errorf("hash incomplete: %d folder(s) or file(s) could not be read", len(unreadable)+onlineSkipped))
	}
	return nil
}

func writeChecksumListAtomic(dst string, entries []hashFileEntry, replace bool) error {
	parent := filepath.Dir(dst)
	if _, err := os.Stat(parent); err != nil {
		return preRunError(fmt.Errorf("output folder %q does not exist: %w", parent, err))
	}
	pf, err := fsx.CreatePartial(dst)
	if err != nil {
		return err
	}
	var sink interface{ Write([]byte) (int, error) } = pf
	var h hash.Hash
	var written int64
	if isVerifiedMode() {
		h = sha256.New()
		sink = &countingHashWriter{w: pf, h: h, n: &written}
	}
	bw := bufio.NewWriter(sink)
	for _, e := range entries {
		if _, err := fmt.Fprintf(bw, "%s  %s\n", e.Hash, e.Path); err != nil {
			pf.Abort()
			return err
		}
	}
	if err := bw.Flush(); err != nil {
		pf.Abort()
		return err
	}
	var verifyFn func(string) error
	if isVerifiedMode() {
		var sum [sha256.Size]byte
		copy(sum[:], h.Sum(nil))
		verifyFn = func(p string) error {
			return verifyWrittenFile(context.Background(), p, sum, written)
		}
	}
	return pf.CommitWithVerify(time.Time{}, replace, verifyFn)
}

func parseChecksumManifest(manifestPath string, algo string, algoExplicit bool) ([]manifestRow, string, error) {
	var f *os.File
	err := withLockRetry(nil, manifestPath, func() error {
		var oerr error
		f, oerr = inspectOpen(manifestPath)
		return oerr
	})
	if err != nil {
		return nil, algo, preRunError(fmt.Errorf("cannot open checksum list %q: %w", manifestPath, err))
	}
	defer f.Close()

	var rows []manifestRow
	seen := make(map[string]int)
	detectedAlgo := algo
	if !algoExplicit {
		detectedAlgo = ""
	}

	sc := bufio.NewScanner(f)
	sc.Buffer(make([]byte, 64*1024), 4*1024*1024)
	lineNo := 0
	for sc.Scan() {
		lineNo++
		line := strings.TrimRight(sc.Text(), "\r\n")
		if lineNo == 1 {
			line = strings.TrimPrefix(line, "\xef\xbb\xbf")
		}
		// The end of the line stays: a name may end in a space.
		trimmed := strings.TrimLeft(line, " \t")
		if strings.TrimSpace(trimmed) == "" || strings.HasPrefix(trimmed, "#") {
			continue
		}

		// Standard format: "<hex>  <path>" or "<hex> *<path>" or "<hex>\t<path>" or "<hex> <path>".
		sp := strings.IndexAny(trimmed, " \t")
		if sp <= 0 {
			return nil, detectedAlgo, exitClassf(10, "checksum list %q line %d: expected '<checksum>  <path>'", manifestPath, lineNo)
		}
		hexPart := trimmed[:sp]
		rest := trimmed[sp:]
		// Skip either two spaces, one tab, or single space + optional '*' binary marker.
		switch {
		case strings.HasPrefix(rest, "  "):
			rest = rest[2:]
		case strings.HasPrefix(rest, " *"):
			rest = rest[2:]
		case strings.HasPrefix(rest, "\t"):
			rest = rest[1:]
		case strings.HasPrefix(rest, " "):
			rest = rest[1:]
		}
		if strings.TrimSpace(rest) == "" {
			return nil, detectedAlgo, exitClassf(10, "checksum list %q line %d: missing file path", manifestPath, lineNo)
		}
		if !isHexString(hexPart) {
			return nil, detectedAlgo, exitClassf(10, "checksum list %q line %d: invalid hex checksum %q", manifestPath, lineNo, hexPart)
		}
		lineAlgo := algoFromHexLen(len(hexPart))
		if lineAlgo == "" {
			return nil, detectedAlgo, exitClassf(10, "checksum list %q line %d: unsupported checksum length %d (expected 64 for SHA-256, 96 for SHA-384, 128 for SHA-512, 40 for SHA-1, 32 for MD5, or 8 for CRC32)", manifestPath, lineNo, len(hexPart))
		}
		if detectedAlgo == "" {
			detectedAlgo = lineAlgo
		} else if detectedAlgo != lineAlgo {
			return nil, detectedAlgo, exitClassf(10, "checksum list %q line %d: checksum length %d (%s) does not match %s", manifestPath, lineNo, len(hexPart), lineAlgo, detectedAlgo)
		}

		relNorm, rerr := sanitizeManifestRelPath(rest)
		if rerr != nil {
			return nil, detectedAlgo, exitClassf(10, "checksum list %q line %d: %v", manifestPath, lineNo, rerr)
		}
		key := strings.ToLower(relNorm)
		if prev, dup := seen[key]; dup {
			return nil, detectedAlgo, exitClassf(10, "checksum list %q line %d: duplicate path %q (first on line %d)", manifestPath, lineNo, relNorm, prev)
		}
		seen[key] = lineNo
		rows = append(rows, manifestRow{
			rel:  relNorm,
			hash: formatHashHex(detectedAlgo, hexPart),
			line: lineNo,
		})
	}
	if err := sc.Err(); err != nil {
		return nil, detectedAlgo, fmt.Errorf("error reading checksum list %q: %w", manifestPath, err)
	}
	if detectedAlgo == "" {
		detectedAlgo = algo
	}
	return rows, detectedAlgo, nil
}

// trimListBlanks takes the blanks after a path as part of the line, not of the
// name, when no such file is there: a list written by hand may have them.
func trimListBlanks(rows []manifestRow, onDisk func(rel string) bool) {
	for i, r := range rows {
		if cut := strings.TrimRight(r.rel, " \t"); cut != r.rel && cut != "" && !onDisk(r.rel) {
			rows[i].rel = cut
		}
	}
}

func sanitizeManifestRelPath(raw string) (string, error) {
	s := strings.ReplaceAll(raw, `\`, `/`)
	for strings.HasPrefix(s, "./") {
		s = strings.TrimPrefix(s, "./")
	}
	if s == "" {
		return "", fmt.Errorf("empty relative path")
	}
	if strings.HasPrefix(s, "/") || (len(s) >= 2 && s[1] == ':') {
		return "", fmt.Errorf("absolute path %q is not allowed in a checksum list", raw)
	}
	parts := strings.Split(s, "/")
	clean := make([]string, 0, len(parts))
	for _, p := range parts {
		if p == "" || p == "." {
			continue
		}
		if p == ".." {
			return "", fmt.Errorf("path traversal %q is not allowed in a checksum list", raw)
		}
		clean = append(clean, p)
	}
	if len(clean) == 0 {
		return "", fmt.Errorf("invalid relative path %q", raw)
	}
	return strings.Join(clean, "/"), nil
}

func runHashCheck(absTarget string, isDir bool, o *hashOpts, hl *HistoryLogger) error {
	absManifest, err := normalizeInspectTarget(o.checkPath)
	if err != nil {
		return err
	}
	rows, algo, err := parseChecksumManifest(absManifest, o.algo, o.algoSet)
	if err != nil {
		return err
	}

	buf := make([]byte, 1024*1024)
	var matchedList []string
	var differedList []hashDiffEntry
	var missingList []string
	var newList []string
	var unreadable []unreadableEntry
	causes := &causeKeeper{}
	var hashedBytes int64
	var onlineTally onlineOnlyTally

	if !isDir {
		runStep("check", fmt.Sprintf("Checking %s against %s (%s)", filepath.Base(absTarget), filepath.Base(absManifest), strings.ToUpper(algo)))
		baseLow := strings.ToLower(filepath.Base(absTarget))
		if fsx.PlainName(filepath.Base(absTarget)) {
			trimListBlanks(rows, func(string) bool { return false })
		}
		var expected *manifestRow
		for i := range rows {
			if strings.ToLower(rows[i].rel) == baseLow || strings.ToLower(filepath.Base(filepath.FromSlash(rows[i].rel))) == baseLow {
				expected = &rows[i]
				break
			}
		}
		if expected == nil {
			newList = append(newList, filepath.Base(absTarget))
			runItem("new", filepath.Base(absTarget), "not listed in checksum manifest")
			runDefect("new-file", fmt.Sprintf("file %s is not listed in %s", filepath.Base(absTarget), filepath.Base(absManifest)), map[string]interface{}{"path": filepath.Base(absTarget)})
		} else {
			actual, nbytes, herr := computeChecksum(absTarget, algo, buf, o.eolLF)
			if errors.Is(herr, errRunStopped) {
				if guardTimeBudgetExpired() && !runStopRequested() {
					runNumber("hashedFiles", int64(0))
					runNumber("hashedBytes", nbytes)
					return guardBudgetErr(fmt.Sprintf("verified %s of %s", formatBytesInt64(nbytes), filepath.Base(absTarget)))
				}
				fmt.Println("Stopped before completion.")
				return nil
			}
			if herr != nil {
				unreadable = append(unreadable, unreadableEntry{Path: filepath.Base(absTarget), Reason: herr.Error()})
				runItem("unreadable", filepath.Base(absTarget), herr.Error())
				causes.keep(herr)
			} else {
				hashedBytes += nbytes
				if strings.EqualFold(actual, expected.hash) {
					matchedList = append(matchedList, expected.rel)
				} else {
					differedList = append(differedList, hashDiffEntry{Path: expected.rel, Expected: expected.hash, Actual: actual})
					runItem("differed", expected.rel, fmt.Sprintf("expected %s, got %s", expected.hash, actual))
					runDefect("checksum-mismatch", fmt.Sprintf("checksum differs: %s", expected.rel), map[string]interface{}{"path": expected.rel, "expected": expected.hash, "actual": actual})
				}
			}
		}
	} else {
		runStep("scan", fmt.Sprintf("Scanning %s for checksum verification", absTarget))
		excluded := newCopyExcludeTracker(o.excludes)
		diskTargets, walkUnreadable, walkCauses, stopped := hashWalkTargets(absTarget, o, []string{absManifest}, excluded)
		if stopped {
			if o.selection != nil && guardTimeBudgetExpired() && !runStopRequested() {
				return guardBudgetErr(fmt.Sprintf("scanned %d file(s) before verification started", len(diskTargets)))
			}
			fmt.Println("Stopped before completion.")
			return nil
		}
		unreadable = append(unreadable, walkUnreadable...)
		if c := walkCauses.get(); c != nil {
			causes.keep(c)
		}
		excluded.recordOutcome()
		if excluded.active() {
			fmt.Println(excluded.summaryText())
		}

		diskMap := make(map[string]walkFileTarget, len(diskTargets))
		for _, dt := range diskTargets {
			diskMap[strings.ToLower(dt.rel)] = dt
		}
		trimListBlanks(rows, func(rel string) bool { _, ok := diskMap[strings.ToLower(rel)]; return ok })
		rows = slices.DeleteFunc(rows, func(r manifestRow) bool { return hashExcludesRel(o.excludes, r.rel) })
		inManifest := make(map[string]bool, len(rows))
		for _, r := range rows {
			inManifest[strings.ToLower(r.rel)] = true
		}

		resumeMode := isResumeMode()
		resetMode := isResetMode()
		if resumeMode || resetMode {
			sweepExpiredCheckpoints()
		}
		checkModeKey := "check:" + strings.ToLower(canonicalResumePath(absManifest))
		checkCPPath, _ := checkpointPath("hash", hashTargetKey(absTarget, o.selection)+"\x00"+algo+"\x00"+checkModeKey)
		if resetMode {
			removeCheckpoint(checkCPPath)
		}
		var priorCheckEntries map[string]hashCheckpointEntry
		if resumeMode && !resetMode {
			priorCheckEntries = loadValidHashCheckpoint(checkCPPath, algo, checkModeKey)
		}

		type resolvedManifestItem struct {
			target  walkFileTarget
			exists  bool
			missing bool
			statErr error
			actual  string
			nbytes  int64
			fp      fileFingerprint
			hasFP   bool
			hashErr error
			resumed bool // taken from the checkpoint, not read by this run
		}
		resolved := make([]resolvedManifestItem, len(rows))
		metaWorkers := workersForPaths(WorkloadMetadataWalk, absTarget)
		parallelForEach(metaWorkers, rows, inspectStopped, func(idx int, r manifestRow) {
			key := strings.ToLower(r.rel)
			if dt, ok := diskMap[key]; ok {
				resolved[idx] = resolvedManifestItem{target: dt, exists: true}
				return
			}
			if o.selection != nil {
				resolved[idx] = resolvedManifestItem{missing: true}
				return
			}
			// Direct check in case an unreadable ancestor prevented listing while Windows traverse
			// checking still allows opening a named file, or stat returns a non-NotExist error.
			full := fsx.Under(absTarget, filepath.FromSlash(r.rel))
			fi, serr := inspectLstat(full)
			if serr == nil && isInspectRegularFile(full, fi) && !isInspectReparseLink(full, fi) {
				resolved[idx] = resolvedManifestItem{target: walkFileTarget{rel: r.rel, full: full, online: isOnlineOnly(fi)}, exists: true}
			} else if serr != nil && !os.IsNotExist(serr) {
				resolved[idx] = resolvedManifestItem{statErr: serr}
			} else {
				resolved[idx] = resolvedManifestItem{missing: true}
			}
		})
		if inspectStopped() {
			if guardTimeBudgetExpired() && !runStopRequested() {
				recordResumeNext("Re-run hash with --resume to continue verifying from the saved checkpoint.")
				return guardBudgetErr(fmt.Sprintf("resolved manifest entries for %d file(s)", len(rows)))
			}
			fmt.Println("Stopped before completion.")
			return nil
		}

		runStep("check", fmt.Sprintf("Verifying %d listed file(s) with %s", len(rows), strings.ToUpper(algo)))
		bufPool := sync.Pool{New: func() any { return make([]byte, 256*1024) }}
		planTargets := diskTargets
		if o.skipOnline { // the plan may read the files it is given
			planTargets = slices.DeleteFunc(slices.Clone(diskTargets), func(t walkFileTarget) bool { return t.online })
		}
		hp := planHash(absTarget, planTargets)
		hashWorkers := workersForPaths(WorkloadCPURead, absTarget)
		if hp.Workers > 0 {
			hashWorkers = hp.Workers
		}
		var checkResumedCount atomic.Int64
		parallelForEach(hashWorkers, rows, inspectStopped, func(idx int, r manifestRow) {
			if !resolved[idx].exists || (o.skipOnline && resolved[idx].target.online) {
				return
			}
			key := strings.ToLower(r.rel)
			if len(priorCheckEntries) > 0 {
				if ce, ok := priorCheckEntries[key]; ok {
					if fi, serr := inspectStat(resolved[idx].target.full); serr == nil && verifyFileFingerprint(resolved[idx].target.full, fi, ce.Fingerprint) == "" {
						checkResumedCount.Add(1)
						resolved[idx].actual = ce.Hash
						resolved[idx].nbytes = ce.Fingerprint.Size
						resolved[idx].fp = ce.Fingerprint
						resolved[idx].hasFP = true
						resolved[idx].resumed = true
						return
					}
				}
			}
			b := bufPool.Get().([]byte)
			actual, nb, herr := computeChecksum(resolved[idx].target.full, algo, b, o.eolLF)
			bufPool.Put(b)
			resolved[idx].actual = actual
			resolved[idx].nbytes = nb
			resolved[idx].hashErr = herr
			if herr == nil && actual != "" {
				if fi, serr := inspectStat(resolved[idx].target.full); serr == nil {
					if fp, ferr := computeFileFingerprint(resolved[idx].target.full, fi); ferr == nil {
						resolved[idx].fp = fp
						resolved[idx].hasFP = true
					}
				}
			}
		})
		saveCheckCheckpoint := func() {
			if checkCPPath == "" {
				return
			}
			saved := make(map[string]hashCheckpointEntry, len(rows))
			for i, r := range rows {
				it := resolved[i]
				if it.exists && it.hashErr == nil && it.actual != "" && it.hasFP {
					saved[strings.ToLower(r.rel)] = hashCheckpointEntry{
						Rel:         r.rel,
						Hash:        it.actual,
						Fingerprint: it.fp,
					}
				}
			}
			if len(saved) > 0 {
				_ = saveCheckpointJSON(checkCPPath, hashCheckpointState{
					Schema:    hashCheckpointSchema,
					Version:   hashCheckpointVersion,
					Target:    absTarget,
					Algo:      algo,
					Mode:      checkModeKey,
					Entries:   saved,
					UpdatedAt: checkpointNow().UTC(),
				})
			}
		}
		if inspectStopped() {
			saveCheckCheckpoint()
			recordResumeNext("Re-run hash with --resume to skip already-verified unchanged files.")
			if guardTimeBudgetExpired() && !runStopRequested() {
				var doneFiles, doneBytes int64
				for _, it := range resolved {
					if it.exists && it.hashErr == nil && it.actual != "" {
						doneFiles++
						doneBytes += it.nbytes
					}
				}
				runNumber("hashedFiles", doneFiles)
				runNumber("hashedBytes", doneBytes)
				if rc := checkResumedCount.Load(); rc > 0 {
					runNumber("resumedFiles", rc)
				}
				return guardBudgetErr(fmt.Sprintf("verified %d of %d file(s) (%s)", doneFiles, len(rows), formatBytesInt64(doneBytes)))
			}
			fmt.Println("Stopped before completion.")
			return nil
		}
		if rc := checkResumedCount.Load(); rc > 0 {
			runNumber("resumedFiles", rc)
			runData("resumed", true)
		}
		for _, it := range resolved {
			if errors.Is(it.hashErr, errRunStopped) {
				saveCheckCheckpoint()
				recordResumeNext("Re-run hash with --resume to skip already-verified unchanged files.")
				fmt.Println("Stopped before completion.")
				return nil
			}
		}
		if len(walkUnreadable) == 0 {
			hasErr := false
			for _, it := range resolved {
				if it.statErr != nil || it.hashErr != nil {
					hasErr = true
					break
				}
			}
			if !hasErr {
				removeCheckpoint(checkCPPath)
			} else {
				saveCheckCheckpoint()
				recordResumeNext("Re-run hash with --resume to skip already-verified unchanged files.")
			}
		} else {
			saveCheckCheckpoint()
			recordResumeNext("Re-run hash with --resume to skip already-verified unchanged files.")
		}

		for i, r := range rows {
			it := resolved[i]
			if it.statErr != nil {
				unreadable = append(unreadable, unreadableEntry{Path: r.rel, Reason: it.statErr.Error()})
				runItem("unreadable", r.rel, it.statErr.Error())
				causes.keep(it.statErr)
				continue
			}
			if it.missing {
				missingList = append(missingList, r.rel)
				runItem("missing", r.rel, "file missing from target")
				runDefect("missing-file", fmt.Sprintf("missing file: %s", r.rel), map[string]interface{}{"path": r.rel})
				continue
			}
			if errors.Is(it.hashErr, errRunStopped) {
				fmt.Println("Stopped before completion.")
				return nil
			}
			if it.hashErr != nil {
				unreadable = append(unreadable, unreadableEntry{Path: r.rel, Reason: it.hashErr.Error()})
				runItem("unreadable", r.rel, it.hashErr.Error())
				causes.keep(it.hashErr)
				continue
			}
			if it.target.online {
				if o.skipOnline {
					onlineTally.addSkipped(r.rel)
					continue
				}
				if !it.resumed {
					onlineTally.addRead()
				}
			}
			hashedBytes += it.nbytes
			if strings.EqualFold(it.actual, r.hash) {
				matchedList = append(matchedList, r.rel)
			} else {
				differedList = append(differedList, hashDiffEntry{Path: r.rel, Expected: r.hash, Actual: it.actual})
				runItem("differed", r.rel, fmt.Sprintf("expected %s, got %s", r.hash, it.actual))
				runDefect("checksum-mismatch", fmt.Sprintf("checksum differs: %s", r.rel), map[string]interface{}{
					"path":     r.rel,
					"expected": r.hash,
					"actual":   it.actual,
				})
			}
		}

		for _, dt := range diskTargets {
			if !inManifest[strings.ToLower(dt.rel)] {
				newList = append(newList, dt.rel)
				runItem("new", dt.rel, "not listed in checksum manifest")
				runDefect("new-file", fmt.Sprintf("new file: %s", dt.rel), map[string]interface{}{"path": dt.rel})
			}
		}
	}

	if matchedList == nil {
		matchedList = []string{}
	}
	if differedList == nil {
		differedList = []hashDiffEntry{}
	}
	if missingList == nil {
		missingList = []string{}
	}
	if newList == nil {
		newList = []string{}
	}
	if unreadable == nil {
		unreadable = []unreadableEntry{}
	}
	onlineSkipped, onlineEntries := onlineTally.report()
	incomplete := len(unreadable) > 0 || onlineSkipped > 0

	runNumber("matchedFiles", len(matchedList))
	runNumber("differedFiles", len(differedList))
	runNumber("missingFiles", len(missingList))
	runNumber("newFiles", len(newList))
	runNumber("unreadableEntries", len(unreadable))
	runNumber("hashedBytes", hashedBytes)
	runSetData(map[string]interface{}{
		"target":     absTarget,
		"algorithm":  algo,
		"manifest":   absManifest,
		"incomplete": incomplete,
		"matched":    matchedList,
		"differed":   differedList,
		"missing":    missingList,
		"new":        newList,
		"unreadable": unreadable,
	})
	if onlineSkipped > 0 {
		runData("onlineOnly", onlineEntries)
	}

	fmt.Printf("Checksum check (%s): %s against %s\n", algo, absTarget, absManifest)
	for _, d := range differedList {
		fmt.Printf("  DIFFERS: %s (expected %s, got %s)\n", d.Path, d.Expected, d.Actual)
	}
	for _, m := range missingList {
		fmt.Printf("  MISSING: %s\n", m)
	}
	for _, n := range newList {
		fmt.Printf("  NEW:     %s\n", n)
	}
	if len(unreadable) > 0 {
		fmt.Printf("\nUnreadable (%d):\n", len(unreadable))
		for _, u := range unreadable {
			fmt.Printf("  %s (%s)\n", u.Path, u.Reason)
		}
	}
	suffix := ""
	if len(unreadable) > 0 {
		suffix = fmt.Sprintf(", %d unreadable - INCOMPLETE", len(unreadable))
	}
	if onlineSkipped > 0 {
		suffix += fmt.Sprintf(", %d online-only not read - INCOMPLETE", onlineSkipped)
	}
	fmt.Printf("\nSummary (%s): %d matched, %d differed, %d missing, %d new%s\n",
		algo, len(matchedList), len(differedList), len(missingList), len(newList), suffix)

	runSummary(fmt.Sprintf("Matched: %d, Differed: %d, Missing: %d, New: %d",
		len(matchedList), len(differedList), len(missingList), len(newList)))

	if len(differedList) > 0 || len(missingList) > 0 || len(newList) > 0 {
		return recordedDefectError{defectf("checksum check found %d differed, %d missing, %d new file(s)",
			len(differedList), len(missingList), len(newList))}
	}
	if incomplete {
		return causes.classify(fmt.Errorf("checksum check incomplete: %d folder(s) or file(s) could not be read", len(unreadable)+onlineSkipped))
	}
	return nil
}
