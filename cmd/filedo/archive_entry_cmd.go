//go:build windows

package main

import (
	"archive/zip"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"strconv"
	"strings"

	"filedo/fsx"
)

// Archive entry listing and extraction (FILEDO-0346, FILEDO-1797) and the archive test (FILEDO-0441). They are reserved first
// words of the archive verb (a source literally named "list", "extract" or "test" is written .\list):
//
//	filedo archive list <zip|7z|rar|cbr> [--hash[=<algo>]] [--read-entry <name-or-glob>].. [--ignore-case] [--encoding <name>] [--max-bytes <size>] [--json]
//	filedo archive extract <zip|7z|rar|cbr> --entry <entryPath> --out <file> [--replace] [--json]
//	filedo archive extract <zip|7z|rar|cbr> to <dir> [--entry <path>].. [--entries-from <list>] [--replace] (archive_extract_cmd.go)
//	filedo archive extract <zip|7z|rar|cbr> (--entry <path>.. | --entries-from <list>) --text [--encoding <name>] [--max-bytes <size>] [--json]
//	filedo archive extract <zip|7z|rar|cbr> (--entry <path>.. | --entries-from <list>) --base64 [--max-bytes <size>] [--json]
//	filedo archive test <zip|7z|rar|cbr> [--json]
//
// Every extract form keeps an undo record, and --replace sends the old file to the Recycle Bin.
// --no-undo (--permanent) keeps neither.
//
// `add` (archive_add_cmd.go, FILEDO-0360) is the third reserved first word.

type archiveEntryRow struct {
	Path             string `json:"path"`
	Dir              bool   `json:"dir"`
	UncompressedSize uint64 `json:"uncompressedSize"`
	CompressedSize   uint64 `json:"compressedSize"`
	CRC32            string `json:"crc32"`
	Modified         string `json:"modified"`

	IsLink             bool   `json:"isLink"`
	ExternalAttributes uint32 `json:"externalAttributes"`
	Encrypted          bool   `json:"encrypted"`
	Split              bool   `json:"split"`

	// Set only by `archive list --hash`.
	Hash     string `json:"hash,omitempty"`
	Sha256   string `json:"sha256,omitempty"`
	Error    string `json:"error,omitempty"`
	Reason   string `json:"reason,omitempty"`
	ExitCode int    `json:"exitCode,omitempty"`
}

// isArchiveEntrySubcommand reports whether args start with a reserved archive subcommand.
func isArchiveEntrySubcommand(args []string) bool {
	return len(args) > 0 && (args[0] == "list" || args[0] == "extract" || args[0] == "add" || args[0] == "test")
}

type archiveEntryOpts struct {
	sub     string
	zipPath string
	entry   string
	out     string
	replace bool
	noUndo  bool // --no-undo / --permanent: keep no undo record and no Recycle Bin copy

	entries     []string // every --entry, for the many-entry form
	entriesFrom string
	to          string
	text        bool
	base64      bool
	encoding    string
	maxBytes    int64
	hashAlgo    string   // list --hash
	readEntries []string // list --read-entry
	ignoreCase  bool     // list and extract
	rejectLinks bool     // extract --reject-links
	maxRatio    int64    // extract --max-ratio, 0 when not asked
}

func parseArchiveEntryArgs(args []string) (*archiveEntryOpts, error) {
	o := &archiveEntryOpts{sub: args[0]}
	for i := 1; i < len(args); i++ {
		tok := args[i]
		low := strings.ToLower(tok)
		if low == "nohist" || low == "no_history" {
			continue
		}
		key, inlineVal, hasEq := splitFlagToken(tok)
		switch key {
		case "--entry", "-entry":
			v, err := consumeFlagValue(args, &i, key, inlineVal, hasEq)
			if err != nil {
				return nil, err
			}
			o.entry = v
			o.entries = append(o.entries, v)
			continue
		case "--hash", "-hash":
			if o.sub != "list" {
				break
			}
			o.hashAlgo = "sha256"
			if hasEq {
				algo, err := normalizeHashAlgo(inlineVal)
				if err != nil {
					return nil, err
				}
				o.hashAlgo = algo
			}
			continue
		case "--read-entry", "-read-entry":
			if o.sub != "list" {
				break
			}
			v, err := consumeFlagValue(args, &i, key, inlineVal, hasEq)
			if err != nil {
				return nil, err
			}
			if strings.TrimSpace(v) == "" {
				return nil, exitClassf(10, "archive list: --read-entry cannot be empty")
			}
			o.readEntries = append(o.readEntries, v)
			continue
		case "--reject-links", "-reject-links":
			if o.sub != "extract" {
				break
			}
			if hasEq {
				return nil, exitClassf(10, "%s does not take a value", key)
			}
			o.rejectLinks = true
			continue
		case "--max-ratio", "-max-ratio":
			if o.sub != "extract" {
				break
			}
			v, err := consumeFlagValue(args, &i, key, inlineVal, hasEq)
			if err != nil {
				return nil, err
			}
			n, perr := strconv.ParseInt(v, 10, 64)
			if perr != nil || n < 1 {
				return nil, exitClassf(10, "--max-ratio takes a whole number of 1 or more, not %q", v)
			}
			o.maxRatio = n
			continue
		case "--ignore-case", "-ignore-case":
			if hasEq {
				return nil, exitClassf(10, "%s does not take a value", key)
			}
			o.ignoreCase = true
			continue
		case "--entries-from", "-entries-from":
			v, err := consumeFlagValue(args, &i, key, inlineVal, hasEq)
			if err != nil {
				return nil, err
			}
			if o.entriesFrom != "" {
				return nil, exitClassf(10, "--entries-from is given twice; put every entry into one list file")
			}
			o.entriesFrom = v
			continue
		case "to", "--to":
			// A bare "to" before the archive path is the archive's own name.
			if o.sub != "extract" || (low == "to" && o.zipPath == "") {
				break
			}
			v, err := consumeFlagValue(args, &i, key, inlineVal, hasEq)
			if err != nil {
				return nil, err
			}
			o.to = v
			continue
		case "--out", "-out":
			v, err := consumeFlagValue(args, &i, key, inlineVal, hasEq)
			if err != nil {
				return nil, err
			}
			o.out = v
			continue
		case "--replace", "-replace":
			if hasEq {
				return nil, exitClassf(10, "%s does not take a value", key)
			}
			o.replace = true
			continue
		case "--no-undo", "--permanent":
			if hasEq {
				return nil, exitClassf(10, "%s does not take a value", key)
			}
			o.noUndo = true
			continue
		case "--text", "-text":
			if hasEq {
				return nil, exitClassf(10, "%s does not take a value", key)
			}
			o.text = true
			continue
		case "--base64", "-base64":
			if hasEq {
				return nil, exitClassf(10, "%s does not take a value", key)
			}
			o.base64 = true
			continue
		case "--encoding", "-encoding":
			v, err := consumeFlagValue(args, &i, key, inlineVal, hasEq)
			if err != nil {
				return nil, err
			}
			canon, _, err := resolveExplicitEncoding(v)
			if err != nil {
				return nil, err
			}
			if canon == "" {
				return nil, exitClassf(10, "--encoding value cannot be empty")
			}
			o.encoding = canon
			continue
		case "--max-bytes", "-max-bytes":
			v, err := consumeFlagValue(args, &i, key, inlineVal, hasEq)
			if err != nil {
				return nil, err
			}
			n, perr := parseGuardBytes(v)
			if perr != nil {
				return nil, exitClassf(10, "invalid %s value: %v", key, perr)
			}
			o.maxBytes = n
			continue
		}
		if strings.HasPrefix(tok, "-") {
			return nil, exitClassf(10, "unknown option %q for archive %s", tok, o.sub)
		}
		if o.zipPath != "" {
			return nil, exitClassf(10, "archive %s takes one archive path; a second one was given", o.sub)
		}
		o.zipPath = tok
	}
	if o.zipPath == "" {
		return nil, exitClassf(10, "archive %s needs a zip/apk/apks/aab/jar/msix/appx/7z/rar/cbr path: filedo archive list <archive> | filedo archive extract <archive> --entry <path> --out <file> [--replace] | filedo archive extract <archive> to <dir> [--entry <path>].. | filedo archive extract <archive> (--entry <path>.. | --entries-from <list>) --text [--encoding <name>] [--max-bytes <size>] | filedo archive extract <archive> (--entry <path>.. | --entries-from <list>) --base64 [--max-bytes <size>] | filedo archive test <archive>", o.sub)
	}
	if (o.sub == "list" || o.sub == "test") && (o.entry != "" || o.entriesFrom != "" || o.out != "" || o.replace || o.noUndo || o.text || o.base64) {
		return nil, exitClassf(10, "archive %s does not take --entry, --out, --replace, --text, --base64 or an undo option", o.sub)
	}
	if (o.rejectLinks || o.maxRatio != 0) && (o.text || o.base64) {
		return nil, exitClassf(10, "archive extract: --reject-links and --max-ratio guard written files; they are not taken with --text or --base64")
	}
	if o.sub == "test" && (o.encoding != "" || o.ignoreCase) {
		return nil, exitClassf(10, "archive test takes only the archive path (and --json)")
	}
	if o.sub == "list" && len(o.readEntries) == 0 && (o.encoding != "" || o.ignoreCase) {
		return nil, exitClassf(10, "archive list: --encoding and --ignore-case need --read-entry <name-or-glob>")
	}
	if o.sub == "extract" && o.ignoreCase && len(o.entries) == 0 && o.entriesFrom == "" {
		return nil, exitClassf(10, "archive extract: --ignore-case needs --entry <path> or --entries-from <list>")
	}
	if o.sub == "extract" && o.text && o.base64 {
		return nil, exitClassf(10, "archive extract: --text and --base64 cannot be combined")
	}
	if o.sub == "extract" && o.base64 {
		if o.to != "" || o.out != "" || o.replace || o.noUndo || o.encoding != "" {
			return nil, exitClassf(10, "archive extract --base64 is read-only and cannot be combined with to, --out, --replace, --no-undo/--permanent or --encoding")
		}
		if len(o.entries) == 0 && o.entriesFrom == "" {
			return nil, exitClassf(10, "archive extract --base64 needs --entry <path> or --entries-from <list>")
		}
		for _, e := range o.entries {
			if strings.TrimSpace(e) == "" {
				return nil, exitClassf(10, "archive extract --base64: --entry cannot be empty")
			}
		}
	} else if o.sub == "extract" && o.text {
		if o.to != "" || o.out != "" || o.replace || o.noUndo {
			return nil, exitClassf(10, "archive extract --text is read-only and cannot be combined with to, --out, --replace or --no-undo/--permanent")
		}
		if len(o.entries) == 0 && o.entriesFrom == "" {
			return nil, exitClassf(10, "archive extract --text needs --entry <path> or --entries-from <list>")
		}
		for _, e := range o.entries {
			if strings.TrimSpace(e) == "" {
				return nil, exitClassf(10, "archive extract --text: --entry cannot be empty")
			}
		}
	} else if o.sub == "extract" && o.encoding != "" {
		return nil, exitClassf(10, "archive extract: --encoding requires --text")
	} else if o.sub == "extract" && o.to != "" {
		if o.out != "" {
			return nil, exitClassf(10, "archive extract takes to <dir> or --out <file>, not both")
		}
	} else if o.sub == "extract" {
		if len(o.entries) > 1 || o.entriesFrom != "" {
			return nil, exitClassf(10, "archive extract takes many entries only into a folder: to <dir>, or in memory with --text or --base64")
		}
		if strings.TrimSpace(o.entry) == "" || strings.TrimSpace(o.out) == "" {
			return nil, exitClassf(10, "archive extract needs --entry <entryPath> and --out <file>, or to <dir>, or --text, or --base64")
		}
	}
	return o, nil
}

func handleArchiveEntryCommand(args []string, hl *HistoryLogger) error {
	if args[0] == "add" {
		return handleArchiveAddCommand(args, hl)
	}
	o, err := parseArchiveEntryArgs(args)
	target := ""
	if o != nil {
		target = o.zipPath
	}
	hl.SetCommand("archive", target, "archive "+args[0])
	kind := runActs
	if args[0] == "test" {
		kind = runJudges
	}
	beginRun(kind, "archive", target, append([]string{"archive"}, args...))
	if perr := refusePlanOutUnsupported("archive"); perr != nil {
		return perr
	}
	if err != nil {
		return err
	}
	if o.sub == "list" {
		if isDryRun() {
			return refuseDryRunOnReadOnly("archive list", "listing archive entries is read-only")
		}
		if o.maxBytes == 0 {
			o.maxBytes = max(activeGuardrails().MaxBytes, 0)
		}
		return runArchiveList(o)
	}
	if o.sub == "test" {
		if isDryRun() {
			return refuseDryRunOnReadOnly("archive test", "testing an archive is read-only")
		}
		return runArchiveTest(o, hl)
	}
	if o.base64 {
		if isDryRun() {
			return refuseDryRunOnReadOnly("archive extract", "reading archive entries as base64 is read-only")
		}
		if isAtomicMode() {
			return refuseAtomicOnReadOnly("archive extract", "reading archive entries as base64 is read-only")
		}
		if o.maxBytes == 0 {
			if gMax := activeGuardrails().MaxBytes; gMax > 0 {
				o.maxBytes = gMax
			}
		}
		return runArchiveExtractRead(o, hl)
	}
	if o.text {
		if isDryRun() {
			return refuseDryRunOnReadOnly("archive extract", "reading archive entries as text is read-only")
		}
		if isAtomicMode() {
			return refuseAtomicOnReadOnly("archive extract", "reading archive entries as text is read-only")
		}
		if o.maxBytes == 0 {
			if gMax := activeGuardrails().MaxBytes; gMax > 0 {
				o.maxBytes = gMax
			}
		}
		return runArchiveExtractRead(o, hl)
	}
	if o.to != "" {
		if isAtomicMode() {
			return refuseAtomicIrreversible("archive extract", "every file is verified before it takes its name, and filedo undo removes the run")
		}
		return runArchiveExtractMany(o, hl)
	}
	return runArchiveExtract(o, hl)
}

func openZipRead(path string) (*zip.ReadCloser, error) {
	norm, err := normalizeInspectTarget(path)
	if err != nil {
		return nil, err
	}
	zr, zerr := openZip(norm)
	if zerr != nil {
		return nil, zipOpenError(norm, zerr, "")
	}
	return zr, nil
}

func archiveEntryWord(n int) string {
	if n == 1 {
		return "entry"
	}
	return "entries"
}

func formatArchiveList(zipPath string, rows []archiveEntryRow, total uint64) string {
	var b strings.Builder
	fmt.Fprintf(&b, "Archive %s: %d %s, %s uncompressed\n", zipPath, len(rows), archiveEntryWord(len(rows)), formatBytesInt64(int64(total)))
	if len(rows) > 0 {
		fmt.Fprintf(&b, "  %10s %10s %-8s %s\n", "Size", "Packed", "CRC32", "Name")
	}
	for _, r := range rows {
		fmt.Fprintf(&b, "  %10d %10d %s %s\n", r.UncompressedSize, r.CompressedSize, r.CRC32, r.Path)
	}
	return b.String()
}

func runArchiveList(o *archiveEntryOpts) error {
	ar, err := openArchiveRead(o.zipPath)
	if err != nil {
		return err
	}
	defer ar.Close()
	entries := ar.Entries()
	rows := make([]archiveEntryRow, 0, len(entries))
	var total uint64
	for _, e := range entries {
		crcStr := ""
		if e.HasCRC32() {
			crcStr = fmt.Sprintf("%08x", e.CRC32())
		}
		rows = append(rows, archiveEntryRow{
			Path:             e.Name(),
			Dir:              e.IsDir(),
			UncompressedSize: e.UncompressedSize(),
			CompressedSize:   e.CompressedSize(),
			CRC32:            crcStr,
			Modified:         e.Modified().UTC().Format("2006-01-02T15:04:05Z"),

			IsLink:             e.IsLink(),
			ExternalAttributes: e.ExternalAttributes(),
			Encrypted:          e.Encrypted(),
			Split:              e.Split(),
		})
		total += e.UncompressedSize()
	}
	if o.hashAlgo != "" || len(o.readEntries) > 0 {
		return runArchiveListInspect(o, ar, rows, total)
	}
	runNumber("entryCount", len(rows))
	runData("archive", o.zipPath)
	runData("entries", rows)
	fmt.Print(formatArchiveList(o.zipPath, rows, total))
	return nil
}

// findArchiveEntryItem matches a single entry path the same way as archive extract --out.
func findArchiveEntryItem(entries []archiveEntry, raw string) archiveEntry {
	want := strings.TrimPrefix(strings.ReplaceAll(raw, `\`, "/"), "/")
	for _, e := range entries {
		if strings.TrimPrefix(e.Name(), "/") == want {
			return e
		}
	}
	return nil
}

// findArchiveEntry is kept as a zip-typed wrapper for archive_session_test.go.
func findArchiveEntry(files []*zip.File, raw string) *zip.File {
	if hit := findArchiveEntryItem(wrapZipFiles(files), raw); hit != nil {
		return hit.(*zipArchiveEntry).f
	}
	return nil
}

func runArchiveExtract(o *archiveEntryOpts, hl *HistoryLogger) error {
	ar, err := openArchiveForExtract(o.zipPath)
	if err != nil {
		return err
	}
	defer ar.Close()
	hit, merr := matchArchiveEntryItem(ar.Entries(), o.entry, o.ignoreCase)
	if merr != nil {
		return merr
	}
	if hit == nil {
		return &jsonRefusalError{code: 11, reason: reasonEntryMissing,
			err: fmt.Errorf("archive extract: entry %q is not in %s (filedo archive list shows the names)", o.entry, o.zipPath)}
	}
	if hit.IsDir() {
		return exitClassf(10, "archive extract: %q is a folder entry, not a file", hit.Name())
	}
	out, aerr := fsx.Abs(o.out)
	if aerr != nil {
		return preRunError(aerr)
	}
	zipPath, err := normalizeInspectTarget(o.zipPath)
	if err != nil {
		return err
	}
	old, serr := os.Lstat(out)
	if serr != nil {
		old = nil
	} else {
		if !o.replace {
			return exitClassf(10, "archive extract: %s already exists (add --replace to overwrite it)", out)
		}
		if old.IsDir() {
			return exitClassf(10, "archive extract: %s is a folder, not a file", out)
		}
		if zipInfo, zerr := os.Stat(zipPath); zerr == nil && os.SameFile(old, zipInfo) {
			return exitClassf(10, "archive extract: %s is the archive itself", out)
		}
	}
	budget, serr := checkArchiveSafety(o, ar, zipPath, []archiveEntry{hit})
	if serr != nil {
		return serr
	}
	runData("archive", o.zipPath)
	runData("entry", hit.Name())
	runData("out", out)
	runNumber("size", int(hit.UncompressedSize()))
	if gerr := refuseGuardrailPreflight("archive extract", 1, archiveEntrySize(hit), activeGuardrails()); gerr != nil {
		return gerr
	}
	if isDryRun() {
		fmt.Printf("Dry run: would extract %s (%d B) from %s to %s\n", hit.Name(), hit.UncompressedSize(), o.zipPath, out)
		return nil
	}

	if !o.noUndo && envNoRecycle() {
		o.noUndo = true
	}
	// The write, the Recycle Bin copy and the journal are the `to <dir>` form's.
	storage := "in-place"
	if o.noUndo {
		storage = "none"
	} else if old != nil {
		vol, verr := volumeRootForUndoPath(out)
		if verr != nil {
			return preRunError(verr)
		}
		ok, reason, perr := checkRecyclePreflight(map[string]int64{vol: old.Size()})
		if perr != nil {
			return perr
		}
		if !ok {
			return undoPreflightRefusal(reason, "add --permanent to overwrite the file without an undo record")
		}
		storage = "recycle-bin"
	}
	r := &archiveExtractRun{zipPath: zipPath, dest: filepath.Dir(out), stop: guardBudgetStop(), made: map[string]bool{}, ratioBudget: budget}
	if !o.noUndo {
		r.journal, err = openUndoJournal(undoRunHeader{
			Operation:    "archive extract",
			Summary:      fmt.Sprintf("archive extract %s -> %s", zipPath, out),
			Undoable:     true,
			Storage:      storage,
			PlannedFiles: 1,
			PlannedBytes: archiveEntrySize(hit),
		})
		if err != nil {
			return preRunError(fmt.Errorf("archive extract: cannot open the undo journal: %w", err))
		}
	}
	r.progress = startJobProgress("Extracting", 1, archiveEntrySize(hit))
	runErr := r.writeFile(archiveExtractItem{entry: hit, dst: fsx.Exact(out), old: old})
	r.progress.Finish(int64(r.files), r.doneBytes)

	if r.journal != nil {
		status := "completed"
		switch {
		case errors.Is(runErr, errRunStopped):
			status = "stopped"
		case runErr != nil || r.files == 0:
			status = "partial"
		}
		_ = r.journal.closeFinish(status, int64(r.files), r.writtenBytes, r.displaced)
		if r.seq > 0 {
			runData("runId", r.journal.runID)
			runNumber("runId", r.journal.runID)
			runUndo(true, storage, r.journal.runID)
			fmt.Printf("Undo with: filedo undo %d\n", r.journal.runID)
		}
	} else {
		runData("storage", storage)
		runUndo(false, storage, 0)
	}
	hl.SetResult("archive", out)

	switch {
	case errors.Is(runErr, errRunStopped):
		if guardTimeBudgetExpired() && !runStopRequested() {
			return guardBudgetErr("no file was written")
		}
		return backupStopped("no file was written")
	case isRatioExceededErr(runErr):
		if r.ratioBudget != nil && r.ratioBudget.refusedEntry != "" {
			runItemWithReasonCode("refused", r.ratioBudget.refusedEntry, fmt.Sprintf("expanding more than %d times (--max-ratio)", o.maxRatio), reasonRatioExceeded)
			fmt.Printf("Refused: %s is expanding more than %d times (--max-ratio)\n", r.ratioBudget.refusedEntry, o.maxRatio)
		}
		runNumber("refusedEntries", 1)
		return runErr
	case runErr != nil:
		return fmt.Errorf("archive extract: %w", runErr)
	case r.broken > 0:
		return defectf("archive extract: %s failed verification; %s was not written", hit.Name(), out)
	case r.files == 0:
		return fmt.Errorf("archive extract: %s was not written: a file is in the way", out)
	}
	fmt.Printf("Extracted %s (%d B, CRC verified) from %s to %s\n", hit.Name(), r.writtenBytes, o.zipPath, out)
	return nil
}
