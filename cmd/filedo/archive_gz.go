//go:build windows

package main

import (
	"compress/gzip"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"strings"

	"filedo/fsx"
)

// Standalone single-file gzip (FILEDO-1857):
//
//	filedo archive extract <file>.gz to <folder-or-file> [--replace]
//
// An existing folder (or a path ending in a slash) receives the input's name without ".gz"; any other
// path is the file to write. The name stored inside the gzip header is never used. The content is
// streamed into a partial file that takes the final name only after the gzip checksum has passed.

// gzExtractRequested reports whether `archive extract` names a single .gz file. A zip that merely
// carries a .gz name keeps going to the zip reader, as before.
func gzExtractRequested(args []string) bool {
	if len(args) < 2 || args[0] != "extract" {
		return false
	}
	for _, a := range args[1:] {
		if strings.EqualFold(a, "--entry") {
			return false
		}
	}
	for _, a := range args[1:] {
		switch strings.ToLower(a) {
		case "--replace", "-replace", "--no-undo", "--permanent", "--":
			continue
		}
		if !strings.HasSuffix(strings.ToLower(a), ".gz") || isTarGzPath(a) {
			return false
		}
		return !hasZipMagic(a)
	}
	return false
}

func hasZipMagic(p string) bool {
	f, err := os.Open(p)
	if err != nil {
		return false
	}
	defer f.Close()
	var b [2]byte
	_, err = io.ReadFull(f, b[:])
	return err == nil && string(b[:]) == "PK"
}

func parseGzExtractArgs(args []string) (*tarGzOpts, error) {
	const usage = "archive extract of a .gz takes one file and a destination: filedo archive extract <file>.gz to <folder-or-file> [--replace]"
	o := &tarGzOpts{sub: "extract"}
	endOpts := false
	for i := 1; i < len(args); i++ {
		t := args[i]
		lt := strings.ToLower(t)
		switch {
		case endOpts:
			o.sources = append(o.sources, t)
		case t == "--":
			endOpts = true
		case lt == "nohist" || lt == "no_history":
		case lt == "to" || lt == "--to" || lt == "--out" || lt == "-out":
			if i+1 >= len(args) {
				return nil, exitClassf(10, "%s needs a path", t)
			}
			o.to = args[i+1]
			i++
		case lt == "--replace" || lt == "-replace" || lt == "replace":
			o.replace = true
		case lt == "--no-undo" || lt == "--permanent":
			// No undo record is kept, as for a .tar.gz; the flag is accepted like on a zip.
		case strings.HasPrefix(t, "-"):
			return nil, exitClassf(10, "unknown option %q for a .gz file", t)
		default:
			o.sources = append(o.sources, t)
		}
	}
	if len(o.sources) != 1 || strings.TrimSpace(o.to) == "" {
		return nil, exitClassf(10, usage)
	}
	o.archive = o.sources[0]
	return o, nil
}

func handleGzExtractCommand(args []string, hl *HistoryLogger) error {
	o, err := parseGzExtractArgs(args)
	target := ""
	if o != nil {
		target = o.archive
	}
	hl.SetCommand("archive", target, "archive extract")
	beginRun(runActs, "archive", target, append([]string{"archive"}, args...))
	if perr := refusePlanOutUnsupported("archive"); perr != nil {
		return perr
	}
	if err != nil {
		return err
	}
	return runGzExtract(o)
}

// gzOutputPath resolves `to` into the file to write.
func gzOutputPath(src, to string) (string, error) {
	intoFolder := strings.HasSuffix(to, `\`) || strings.HasSuffix(to, "/")
	dest, err := fsx.Abs(to)
	if err != nil {
		return "", preRunError(err)
	}
	if st, serr := os.Stat(dest); serr == nil && st.IsDir() {
		intoFolder = true
	}
	if !intoFolder {
		return dest, nil
	}
	name := filepath.Base(src)
	name = name[:len(name)-len(".gz")]
	if name == "" || name == "." || name == ".." {
		return "", exitClassf(10, "archive extract: %s gives no file name; name the output file with to", src)
	}
	return filepath.Join(dest, name), nil
}

func runGzExtract(o *tarGzOpts) error {
	src, err := normalizeInspectTarget(o.archive)
	if err != nil {
		return err
	}
	in, err := os.Open(src)
	if err != nil {
		return preRunError(err)
	}
	defer in.Close()
	inInfo, err := in.Stat()
	if err != nil {
		return preRunError(err)
	}
	gz, err := gzip.NewReader(in)
	if err != nil {
		return preRunError(fmt.Errorf("archive extract: %q cannot be read as a gzip file: %w", src, err))
	}
	out, err := gzOutputPath(src, o.to)
	if err != nil {
		return err
	}
	if file := fileInPlaceOfFolder(filepath.Dir(out)); file != "" {
		return linkRefusal(10, reasonConflict, "archive extract: %s is a file, so the target folder cannot be made; nothing was written", file)
	}
	if st, serr := os.Stat(out); serr == nil {
		switch {
		case st.IsDir():
			return linkRefusal(10, reasonConflict, "archive extract: %s is a folder; nothing was written", out)
		case os.SameFile(inInfo, st):
			return linkRefusal(10, reasonConflict, "archive extract: the output %s is the input file; nothing was written", out)
		case !o.replace:
			return exitClassf(10, "archive extract: %s already exists (add --replace to overwrite it); nothing was written", out)
		}
	}
	runData("archive", o.archive)
	runData("out", out)
	runNumber("entryCount", 1)
	if isDryRun() {
		fmt.Printf("Dry run: would decompress %s to %s\n", src, out)
		return nil
	}
	if merr := makeFolder(filepath.Dir(out)); merr != nil {
		return preRunError(merr)
	}
	tmp := fsx.PartialName(out)
	tf, err := os.OpenFile(tmp, os.O_CREATE|os.O_EXCL|os.O_WRONLY, 0o644)
	if err != nil {
		return preRunError(err)
	}
	done := false
	defer func() {
		if !done {
			tf.Close()
			os.Remove(tmp)
		}
	}()
	// The size is not known before the stream ends, so --max-bytes is checked while writing.
	caps := activeGuardrails()
	var r io.Reader = gz
	if caps.MaxBytes > 0 && caps.MaxBytes < 1<<62 {
		r = io.LimitReader(gz, caps.MaxBytes+1)
	}
	n, err := io.Copy(tf, r)
	if err != nil {
		return fmt.Errorf("archive extract: %s could not be decompressed: %w", src, err)
	}
	if gerr := refuseGuardrailPreflight("archive extract", 1, n, caps); gerr != nil {
		return gerr
	}
	if err := tf.Close(); err != nil {
		return err
	}
	mod := gz.ModTime
	if mod.IsZero() {
		mod = inInfo.ModTime()
	}
	os.Chtimes(tmp, mod, mod)
	if o.replace {
		err = renameReplace(tmp, out)
	} else {
		err = renameNoReplace(tmp, out)
	}
	if err != nil {
		return preRunError(err)
	}
	done = true
	runNumber("fileCount", 1)
	runNumber("bytes", n)
	fmt.Printf("Decompressed %s to %s, %s\n", src, out, formatBytesInt64(n))
	return nil
}
