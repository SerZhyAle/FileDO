//go:build windows

package main

import (
	"archive/zip"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"strings"

	"filedo/backupzip"
)

// Appending single files to a zip that already exists (FILEDO-0360):
//
//	filedo archive add <zip> <file>.. [--name-in-archive <path>] [--replace] [--json]
//
// `add` is a reserved first word of the archive verb, beside `list` and `extract`
// (a source literally named add is written .\add). The files are stored under
// their own names, in the order given; --name-in-archive names the one file's
// entry. A name already in the zip is refused unless --replace puts the new file
// in that entry's place. The zip is rewritten under a partial name, read back
// and compared with the plan, and only then replaces the old one; every other
// entry keeps its stored bytes.

type archiveAddOpts struct {
	zipPath string
	files   []string
	name    string
	replace bool
}

func parseArchiveAddArgs(args []string) (*archiveAddOpts, error) {
	o := &archiveAddOpts{}
	for i := 1; i < len(args); i++ {
		tok := args[i]
		low := strings.ToLower(tok)
		if low == "nohist" || low == "no_history" {
			continue
		}
		key, inlineVal, hasEq := splitFlagToken(tok)
		switch key {
		case "--name-in-archive", "-name-in-archive":
			v, err := consumeFlagValue(args, &i, key, inlineVal, hasEq)
			if err != nil {
				return nil, err
			}
			if o.name != "" {
				return nil, exitClassf(10, "archive add takes --name-in-archive once")
			}
			o.name = v
			continue
		case "--replace", "-replace":
			if hasEq {
				return nil, exitClassf(10, "%s does not take a value", key)
			}
			o.replace = true
			continue
		}
		if strings.HasPrefix(tok, "-") {
			return nil, exitClassf(10, "archive add: unknown option %q", tok)
		}
		if o.zipPath == "" {
			o.zipPath = tok
			continue
		}
		o.files = append(o.files, tok)
	}
	const usage = "filedo archive add <zip> <file>.. [--name-in-archive <path>] [--replace]"
	switch {
	case o.zipPath == "":
		return nil, exitClassf(10, "archive add needs an existing zip and the files to add: %s", usage)
	case len(o.files) == 0:
		return nil, exitClassf(10, "archive add needs at least one file to add: %s", usage)
	case o.name != "" && len(o.files) != 1:
		return nil, exitClassf(10, "--name-in-archive names the entry of one file; %d files were given - drop it to store each under its own name", len(o.files))
	}
	return o, nil
}

func handleArchiveAddCommand(args []string, hl *HistoryLogger) error {
	o, err := parseArchiveAddArgs(args)
	target := ""
	if o != nil {
		target = o.zipPath
	}
	hl.SetCommand("archive", target, "archive add")
	beginRun(runActs, "archive", target, append([]string{"archive"}, args...))
	if perr := refusePlanOutUnsupported("archive"); perr != nil {
		return perr
	}
	if err != nil {
		return err
	}
	if isAtomicMode() {
		return refuseAtomicIrreversible("archive add", "the archive is rewritten under a partial name and verified before it replaces the old one")
	}
	return runArchiveAdd(o, hl)
}

// archiveAddItems resolves the named files to entries: each a regular file, none
// a folder, a mask or a link, each entry name one Windows can create.
func archiveAddItems(o *archiveAddOpts) ([]backupzip.AppendItem, error) {
	items := make([]backupzip.AppendItem, 0, len(o.files))
	for _, raw := range o.files {
		if strings.ContainsAny(filepath.Base(raw), "*?") {
			return nil, exitClassf(10, "archive add takes the files by name, in the order they are to be stored; %q is a mask", raw)
		}
		abs, err := filepath.Abs(raw)
		if err != nil {
			return nil, preRunError(err)
		}
		st, err := os.Lstat(abs)
		if err != nil {
			return nil, preRunError(fmt.Errorf("the file %s cannot be read: %w", abs, err))
		}
		if fdsecRefusedReparse(abs) {
			return nil, backupSourceRefused("%s is a junction or a symbolic link: name the file it points to", abs)
		}
		if st.IsDir() {
			return nil, exitClassf(10, "%s is a folder: archive add takes files; pack a folder into a new zip with: filedo archive \"%s\" to <zip>", abs, abs)
		}
		if !st.Mode().IsRegular() {
			return nil, exitClassf(10, "%s is not a regular file", abs)
		}
		name := filepath.Base(abs)
		if o.name != "" {
			name = o.name
		}
		entry, nerr := backupzip.EntryName(name)
		if nerr != nil {
			return nil, backupSourceRefused("cannot store %s as the archive entry %q: %v", abs, name, nerr)
		}
		items = append(items, backupzip.AppendItem{Name: entry, Path: abs})
	}
	return items, nil
}

func runArchiveAdd(o *archiveAddOpts, hl *HistoryLogger) error {
	zipPath, err := normalizeInspectTarget(o.zipPath)
	if err != nil {
		return err
	}
	st, err := os.Stat(zipPath)
	if err != nil {
		return preRunError(fmt.Errorf("the archive %s cannot be read: %w", zipPath, err))
	}
	if st.IsDir() {
		return exitClassf(10, "%s is a folder: archive add takes an existing zip", zipPath)
	}
	if strings.EqualFold(filepath.Ext(zipPath), fdsecExtension) {
		return exitClassf(10, "%s is a sealed .fd-sec container: files cannot be added to it. Restore it, add to the zip and seal it again", zipPath)
	}
	items, err := archiveAddItems(o)
	if err != nil {
		return err
	}
	opts := backupzip.AppendOptions{
		Replace:    o.replace,
		Level:      -1,
		Stop:       guardBudgetStop(),
		BufferSize: scaledBufferSize(1<<20, 4<<20, 64<<10),
		RegisterCleanup: func(cleanup func()) func() {
			return globalInterruptHandler.AddCleanup(func() {
				if globalInterruptHandler.IsForceExit() {
					cleanup()
				}
			})
		},
	}
	runData("archive", zipPath)
	runData("format", "zip")

	plan, err := backupzip.PlanAppend(zipPath, items, opts)
	if err != nil {
		return archiveAddError(zipPath, err)
	}
	runNumber("addedFiles", len(plan.Added))
	runNumber("replacedFiles", len(plan.Replaced))
	runNumber("entryCount", plan.Total)
	runNumber("bytes", plan.AddedBytes)
	if len(plan.Added) > 0 {
		runData("added", plan.Added)
	}
	if len(plan.Replaced) > 0 {
		runData("replaced", plan.Replaced)
	}
	if isDryRun() {
		fmt.Printf("Dry run: would add %d file(s) and replace %d entr(ies) in %s (%d entr(ies) after, %s of new data); nothing was written\n",
			len(plan.Added), len(plan.Replaced), zipPath, plan.Total, formatBytesInt64(plan.AddedBytes))
		return nil
	}

	runStep("append", "Writing the new zip beside the old one")
	res, err := backupzip.Append(zipPath, items, opts)
	if err != nil {
		return archiveAddError(zipPath, err)
	}
	runNumber("addedFiles", len(res.Added))
	runNumber("replacedFiles", len(res.Replaced))
	runNumber("entryCount", res.Total)
	runNumber("bytes", res.AddedBytes)
	runNumber("archiveBytes", res.Size)
	runArtifact("archive", res.Path)
	runData("verified", true)
	for _, it := range items {
		recordReceiptFileFromDisk("archived", it.Path, res.Path, true)
	}
	hl.SetResult("archive", res.Path)
	fmt.Printf("OK added %d file(s), replaced %d, in %s (ZIP format, %d entr(ies), %s; the new zip was read back and compared before it took the place of the old one)\n",
		len(res.Added), len(res.Replaced), res.Path, res.Total, formatBytes(uint64(res.Size)))
	return nil
}

// archiveAddError gives a failure of the append its exit class: a stop is a
// stop, a zip that is not readable is a usage problem of the named archive, a
// zip that did not read back is a verification defect, and the rest keeps the
// class its error carries.
func archiveAddError(zipPath string, err error) error {
	switch {
	case errors.Is(err, backupzip.ErrStopped):
		if guardTimeBudgetExpired() && !runStopRequested() {
			return guardBudgetErr("stopped while adding files; the archive is untouched")
		}
		return backupStopped("nothing was changed; the archive is untouched")
	case errors.Is(err, backupzip.ErrVerify):
		return fmt.Errorf("archive add: the new zip did not read back as planned, so it was not put in place and %s is untouched: %w", zipPath, err)
	case errors.Is(err, backupzip.ErrChangedDuringAppend):
		return exitClassf(12, "archive add: %s changed while the new zip was being written; it was left as it is now, run the command again", zipPath)
	}
	var refused *backupzip.RefusedError
	if errors.As(err, &refused) {
		return backupDestinationRefused("archive add: %s", refused.Msg)
	}
	if errors.Is(err, zip.ErrFormat) || errors.Is(err, zip.ErrAlgorithm) || errors.Is(err, zip.ErrChecksum) {
		return preRunError(fmt.Errorf("archive: %q cannot be read as a zip archive: %w", zipPath, err))
	}
	return fmt.Errorf("archive add: %w", err)
}
