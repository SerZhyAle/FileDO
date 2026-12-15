//go:build windows

package main

import (
	"archive/zip"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"strings"
)

// Read-only zip entry listing and single-entry extraction (FILEDO-0346). They are reserved first words of
// the archive verb (a source literally named "list" or "extract" is written .\list):
//
//	filedo archive list <zip> [--json]
//	filedo archive extract <zip> --entry <entryPath> --out <file> [--replace] [--json]
//
// `add` (archive_add_cmd.go, FILEDO-0360) is the third reserved first word.

type archiveEntryRow struct {
	Path             string `json:"path"`
	Dir              bool   `json:"dir"`
	UncompressedSize uint64 `json:"uncompressedSize"`
	CompressedSize   uint64 `json:"compressedSize"`
	CRC32            string `json:"crc32"`
	Modified         string `json:"modified"`
}

// isArchiveEntrySubcommand reports whether args start with a reserved archive subcommand.
func isArchiveEntrySubcommand(args []string) bool {
	return len(args) > 0 && (args[0] == "list" || args[0] == "extract" || args[0] == "add")
}

type archiveEntryOpts struct {
	sub     string
	zipPath string
	entry   string
	out     string
	replace bool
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
		}
		if strings.HasPrefix(tok, "-") {
			return nil, exitClassf(10, "archive %s: unknown option %q", o.sub, tok)
		}
		if o.zipPath != "" {
			return nil, exitClassf(10, "archive %s takes one archive path; a second one was given", o.sub)
		}
		o.zipPath = tok
	}
	if o.zipPath == "" {
		return nil, exitClassf(10, "archive %s needs a zip/apk/apks/jar path: filedo archive list <zip> | filedo archive extract <zip> --entry <path> --out <file> [--replace]", o.sub)
	}
	if o.sub == "list" && (o.entry != "" || o.out != "" || o.replace) {
		return nil, exitClassf(10, "archive list takes only the archive path (and --json)")
	}
	if o.sub == "extract" {
		if strings.TrimSpace(o.entry) == "" || strings.TrimSpace(o.out) == "" {
			return nil, exitClassf(10, "archive extract needs --entry <entryPath> and --out <file>")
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
	beginRun(runActs, "archive", target, append([]string{"archive"}, args...))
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
		return runArchiveList(o)
	}
	return runArchiveExtract(o)
}

func openZipRead(path string) (*zip.ReadCloser, error) {
	norm, err := normalizeInspectTarget(path)
	if err != nil {
		return nil, err
	}
	zr, zerr := zip.OpenReader(norm)
	if zerr != nil {
		return nil, preRunError(fmt.Errorf("archive: %q cannot be read as a zip archive: %w", norm, zerr))
	}
	return zr, nil
}

func runArchiveList(o *archiveEntryOpts) error {
	zr, err := openZipRead(o.zipPath)
	if err != nil {
		return err
	}
	defer zr.Close()
	rows := make([]archiveEntryRow, 0, len(zr.File))
	var total uint64
	for _, f := range zr.File {
		rows = append(rows, archiveEntryRow{
			Path:             f.Name,
			Dir:              strings.HasSuffix(f.Name, "/"),
			UncompressedSize: f.UncompressedSize64,
			CompressedSize:   f.CompressedSize64,
			CRC32:            fmt.Sprintf("%08x", f.CRC32),
			Modified:         f.Modified.UTC().Format("2006-01-02T15:04:05Z"),
		})
		total += f.UncompressedSize64
	}
	runNumber("entryCount", len(rows))
	runData("archive", o.zipPath)
	runData("entries", rows)
	fmt.Printf("Archive %s: %d entr(ies), %s uncompressed\n", o.zipPath, len(rows), formatBytesInt64(int64(total)))
	for _, r := range rows {
		fmt.Printf("  %10d %10d %s %s\n", r.UncompressedSize, r.CompressedSize, r.CRC32, r.Path)
	}
	return nil
}

func runArchiveExtract(o *archiveEntryOpts) error {
	zr, err := openZipRead(o.zipPath)
	if err != nil {
		return err
	}
	defer zr.Close()
	want := strings.TrimPrefix(strings.ReplaceAll(o.entry, `\`, "/"), "/")
	var hit *zip.File
	for _, f := range zr.File {
		if strings.TrimPrefix(f.Name, "/") == want {
			hit = f
			break
		}
	}
	if hit == nil {
		return exitClassf(10, "archive extract: entry %q is not in %s (filedo archive list shows the names)", o.entry, o.zipPath)
	}
	if strings.HasSuffix(hit.Name, "/") {
		return exitClassf(10, "archive extract: %q is a folder entry, not a file", hit.Name)
	}
	out, aerr := filepath.Abs(o.out)
	if aerr != nil {
		return preRunError(aerr)
	}
	if _, serr := os.Lstat(out); serr == nil && !o.replace {
		return exitClassf(10, "archive extract: %s already exists (add --replace to overwrite it)", out)
	}
	runData("archive", o.zipPath)
	runData("entry", hit.Name)
	runData("out", out)
	runNumber("size", int(hit.UncompressedSize64))
	if isDryRun() {
		fmt.Printf("Dry run: would extract %s (%d B) from %s to %s\n", hit.Name, hit.UncompressedSize64, o.zipPath, out)
		return nil
	}
	if merr := os.MkdirAll(filepath.Dir(out), 0o755); merr != nil {
		return preRunError(merr)
	}
	rc, oerr := hit.Open()
	if oerr != nil {
		return preRunError(oerr)
	}
	defer rc.Close()
	tmp := out + ".filedo-partial"
	tf, cerr := os.Create(tmp)
	if cerr != nil {
		return preRunError(cerr)
	}
	// zip.File reader verifies the CRC-32 at EOF and reports a checksum error from Read/Copy.
	n, copyErr := io.Copy(tf, rc)
	closeErr := tf.Close()
	if copyErr != nil || closeErr != nil || uint64(n) != hit.UncompressedSize64 {
		os.Remove(tmp)
		if copyErr == nil {
			copyErr = closeErr
		}
		if copyErr == nil {
			copyErr = fmt.Errorf("wrote %d B, archive says %d B", n, hit.UncompressedSize64)
		}
		return fmt.Errorf("archive extract: %s failed verification: %w", hit.Name, copyErr)
	}
	if o.replace {
		os.Remove(out)
	}
	if rerr := os.Rename(tmp, out); rerr != nil {
		os.Remove(tmp)
		return preRunError(rerr)
	}
	fmt.Printf("Extracted %s (%d B, CRC verified) from %s to %s\n", hit.Name, n, o.zipPath, out)
	return nil
}
