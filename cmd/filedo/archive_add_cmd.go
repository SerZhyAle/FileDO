//go:build windows

package main

import (
	"archive/zip"
	"errors"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"strings"

	"golang.org/x/term"

	"filedo/backupzip"
	"filedo/fsx"
)

// archiveAddStdin is the input stream for archive add --stdin; tests replace it.
var archiveAddStdin io.Reader = os.Stdin

// Appending files and folders to a zip that already exists (FILEDO-0360, FILEDO-0507):
//
//	filedo archive add <zip> <file|folder>.. [--name-in-archive <path>] [--create] [--replace] [--json]
//	filedo archive add <zip> --names-from <list> [--create] [--replace] [--json]
//	filedo archive add <zip> --from <other.zip> (--entry <path>.. | --entries-from <list>) [--name-in-archive <path>] [--create] [--replace] [--json]
//	filedo archive add <zip> --stdin --name-in-archive <path> [--create] [--replace] [--dry-run] [--json]
//
// `add` is a reserved first word of the archive verb, beside `list` and `extract`
// (a source literally named add is written .\add). The files are stored under
// their own names, in the order given, a folder with everything below it;
// --name-in-archive names the entry of the one source. A folder the zip already
// holds is merged into; a junction or symbolic link below a folder refuses the
// run. A file name already in the zip is refused unless --replace puts the new file
// in that entry's place. The zip is rewritten under a partial name, read back
// and compared with the plan, and only then replaces the old one; every other
// entry keeps its stored bytes. --create makes the zip when there is none, and
// --names-from takes a list with one <file>|<name in the archive> on each line
// (FILEDO-1188).

type archiveAddOpts struct {
	zipPath     string
	files       []string
	name        string
	names       []string // of the files of --names-from, in the same order
	fromZip     string
	entries     []string // --entry values when copying from --from
	entriesFrom string   // --entries-from list file when copying from --from
	stdin       bool
	replace     bool
	create      bool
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
		case "--names-from", "-names-from":
			v, err := consumeFlagValue(args, &i, key, inlineVal, hasEq)
			if err != nil {
				return nil, err
			}
			if o.names != nil {
				return nil, exitClassf(10, "archive add takes --names-from once")
			}
			lines, err := readArchiveEntriesFile(v)
			if err != nil {
				return nil, err
			}
			for _, line := range lines {
				file, name, _ := strings.Cut(line, "|")
				if file, name = strings.TrimSpace(file), strings.TrimSpace(name); file == "" || name == "" {
					return nil, exitClassf(10, "a line of %s is not <file>|<name in the archive>: %q", v, line)
				}
				o.files, o.names = append(o.files, file), append(o.names, name)
			}
			continue
		case "--from", "-from":
			v, err := consumeFlagValue(args, &i, key, inlineVal, hasEq)
			if err != nil {
				return nil, err
			}
			if o.fromZip != "" {
				return nil, exitClassf(10, "archive add takes --from once")
			}
			o.fromZip = v
			continue
		case "--entry", "-entry":
			v, err := consumeFlagValue(args, &i, key, inlineVal, hasEq)
			if err != nil {
				return nil, err
			}
			o.entries = append(o.entries, v)
			continue
		case "--entries-from", "-entries-from":
			v, err := consumeFlagValue(args, &i, key, inlineVal, hasEq)
			if err != nil {
				return nil, err
			}
			if o.entriesFrom != "" {
				return nil, exitClassf(10, "archive add takes --entries-from once")
			}
			o.entriesFrom = v
			continue
		case "--create", "-create":
			if hasEq {
				return nil, exitClassf(10, "%s does not take a value", key)
			}
			o.create = true
			continue
		case "--replace", "-replace":
			if hasEq {
				return nil, exitClassf(10, "%s does not take a value", key)
			}
			o.replace = true
			continue
		case "--stdin", "-stdin":
			if hasEq {
				return nil, exitClassf(10, "%s does not take a value", key)
			}
			o.stdin = true
			continue
		}
		if strings.HasPrefix(tok, "-") {
			return nil, exitClassf(10, "unknown option %q for archive add", tok)
		}
		if o.zipPath == "" {
			o.zipPath = tok
			continue
		}
		o.files = append(o.files, tok)
	}
	const usage = "filedo archive add <zip> <file|folder>.. [--name-in-archive <path>] [--create] [--replace], --names-from <list>, --from <other.zip> (--entry <path>.. | --entries-from <list>), or --stdin --name-in-archive <path>"
	if o.zipPath == "" {
		return nil, exitClassf(10, "archive add needs a zip and what to add: %s", usage)
	}
	if o.stdin {
		if o.fromZip != "" || len(o.entries) > 0 || o.entriesFrom != "" || len(o.files) > 0 || o.names != nil {
			return nil, exitClassf(10, "archive add --stdin reads one entry from standard input and cannot be combined with files, folders, --names-from or --from")
		}
		if strings.TrimSpace(o.name) == "" {
			return nil, exitClassf(10, "archive add --stdin needs --name-in-archive <path>")
		}
		return o, nil
	}
	if o.fromZip != "" {
		if len(o.files) > 0 || o.names != nil {
			return nil, exitClassf(10, "archive add --from copies entries from another zip and cannot be combined with disk files or --names-from")
		}
		if len(o.entries) == 0 && o.entriesFrom == "" {
			return nil, exitClassf(10, "archive add --from needs --entry <path> or --entries-from <list>")
		}
		for _, e := range o.entries {
			if strings.TrimSpace(e) == "" {
				return nil, exitClassf(10, "archive add --from: --entry cannot be empty")
			}
		}
		if o.name != "" && (len(o.entries) != 1 || o.entriesFrom != "") {
			return nil, exitClassf(10, "--name-in-archive names one entry; drop it when copying multiple entries or using --entries-from")
		}
		return o, nil
	}
	switch {
	case len(o.entries) > 0 || o.entriesFrom != "":
		return nil, exitClassf(10, "archive add: --entry and --entries-from require --from <other.zip>")
	case len(o.files) == 0:
		return nil, exitClassf(10, "archive add needs at least one file or folder to add: %s", usage)
	case o.names != nil && (o.name != "" || len(o.names) != len(o.files)):
		return nil, exitClassf(10, "--names-from names every file itself; give no other file and no --name-in-archive")
	case o.name != "" && len(o.files) != 1:
		return nil, exitClassf(10, "--name-in-archive names the entry of one file or folder; %d were given - drop it to store each under its own name", len(o.files))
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

// archiveAddItems resolves the named sources to entries: each a regular file or
// a folder with everything below it, none a mask or a link, each entry name one
// Windows can create.
func archiveAddStdinItem(o *archiveAddOpts) ([]backupzip.AppendItem, error) {
	entry, nerr := backupzip.EntryName(o.name)
	if nerr != nil {
		return nil, backupSourceRefused("cannot store standard input as the archive entry %q: %v", o.name, nerr)
	}
	return []backupzip.AppendItem{{Name: entry, Reader: archiveAddStdin, ModTime: inspectNow()}}, nil
}

func archiveAddItems(o *archiveAddOpts) ([]backupzip.AppendItem, error) {
	items := make([]backupzip.AppendItem, 0, len(o.files))
	for i, raw := range o.files {
		if strings.ContainsAny(filepath.Base(raw), "*?") {
			return nil, exitClassf(10, "archive add takes the files by name, in the order they are to be stored; %q is a mask", raw)
		}
		abs, err := fsx.Abs(raw)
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
		if !st.IsDir() && !st.Mode().IsRegular() {
			return nil, exitClassf(10, "%s is not a regular file", abs)
		}
		name := filepath.Base(abs)
		if o.name != "" {
			name = o.name
		}
		if o.names != nil {
			name = o.names[i]
		}
		entry, nerr := backupzip.EntryName(name)
		if nerr != nil {
			return nil, backupSourceRefused("cannot store %s as the archive entry %q: %v", abs, name, nerr)
		}
		items = append(items, backupzip.AppendItem{Name: entry, Path: abs, Dir: st.IsDir()})
		if !st.IsDir() {
			continue
		}
		below, err := archiveAddFolder(abs, entry)
		if err != nil {
			return nil, err
		}
		items = append(items, below...)
	}
	return items, nil
}

// archiveAddFolder lists everything below dir as entries under the folder entry.
func archiveAddFolder(dir, entry string) ([]backupzip.AppendItem, error) {
	walked, err := backupzip.Walk(dir, backupzip.WalkOptions{
		IsLink:  fdsecRefusedReparse,
		Stop:    guardBudgetStop(),
		Workers: workersForPaths(WorkloadMetadataWalk, dir),
	})
	if errors.Is(err, backupzip.ErrStopped) {
		return nil, archiveAddError(dir, err)
	}
	var linkErr *backupzip.LinkError
	if errors.As(err, &linkErr) {
		return nil, backupSourceRefused("%v", err)
	}
	var nameErr *backupzip.NameError
	if errors.As(err, &nameErr) {
		return nil, backupSourceRefused("%v", err)
	}
	if err != nil {
		return nil, preRunError(fmt.Errorf("the folder %s cannot be read: %w", dir, err))
	}
	items := make([]backupzip.AppendItem, 0, len(walked.Entries))
	for _, e := range walked.Entries {
		rel := entry + "/" + e.Rel
		name, nerr := backupzip.EntryName(rel)
		if nerr != nil {
			return nil, backupSourceRefused("cannot store %s as the archive entry %q: %v", e.Path, rel, nerr)
		}
		items = append(items, backupzip.AppendItem{Name: name, Path: e.Path, Dir: e.Dir})
	}
	return items, nil
}

// selectArchiveEntriesInOrder picks entries in the requested order, expanding
// folder names to everything below them, deduplicating overlapping requests.
func selectArchiveEntriesInOrder(files []*zip.File, names []string) (picked []*zip.File, missing []string) {
	norm := func(s string) string {
		return strings.TrimPrefix(strings.ReplaceAll(s, `\`, "/"), "/")
	}
	byName := map[string][]int{}
	below := map[string][]int{}
	for i, f := range files {
		n := norm(f.Name)
		byName[n] = append(byName[n], i)
		for j := 0; j < len(n); j++ {
			if n[j] == '/' {
				below[n[:j+1]] = append(below[n[:j+1]], i)
			}
		}
	}
	taken := make([]bool, len(files))
	for _, raw := range names {
		n := norm(raw)
		hits := byName[n]
		if len(hits) == 0 || strings.HasSuffix(n, "/") {
			hits = below[strings.TrimSuffix(n, "/")+"/"]
		}
		if len(hits) == 0 {
			missing = append(missing, raw)
			continue
		}
		for _, i := range hits {
			if !taken[i] {
				taken[i] = true
				picked = append(picked, files[i])
			}
		}
	}
	return picked, missing
}

func archiveAddFromZipItems(o *archiveAddOpts, dstZipPath string, fresh bool) ([]backupzip.AppendItem, *zip.ReadCloser, error) {
	fromPath, err := normalizeInspectTarget(o.fromZip)
	if err != nil {
		return nil, nil, err
	}
	if !fresh {
		if same, serr := fsx.SameFile(dstZipPath, fromPath); serr == nil && same {
			return nil, nil, exitClassf(10, "archive add: %s is the destination archive itself", fromPath)
		}
	}
	names := append([]string{}, o.entries...)
	if o.entriesFrom != "" {
		listed, err := readArchiveEntriesFile(o.entriesFrom)
		if err != nil {
			return nil, nil, err
		}
		names = append(names, listed...)
	}
	srcZip, err := openZipRead(fromPath)
	if err != nil {
		return nil, nil, err
	}
	picked, missing := selectArchiveEntriesInOrder(srcZip.File, names)
	if len(missing) > 0 {
		srcZip.Close()
		for _, m := range missing {
			runItem("missing", m, "not in the source archive")
		}
		return nil, nil, exitClassf(11, "archive add: %d entr(ies) are not in %s, the first is %q; nothing was written", len(missing), o.fromZip, missing[0])
	}
	if o.name != "" && (len(picked) != 1 || strings.HasSuffix(strings.ReplaceAll(picked[0].Name, `\`, "/"), "/")) {
		srcZip.Close()
		return nil, nil, exitClassf(10, "--name-in-archive applies to one file entry; %q matched %d entr(ies)", names[0], len(picked))
	}
	items := make([]backupzip.AppendItem, 0, len(picked))
	for _, f := range picked {
		rawName := strings.ReplaceAll(f.Name, `\`, "/")
		isDir := strings.HasSuffix(rawName, "/")
		targetName := strings.TrimSuffix(rawName, "/")
		if o.name != "" {
			targetName = o.name
		}
		entry, nerr := backupzip.EntryName(targetName)
		if nerr != nil {
			srcZip.Close()
			return nil, nil, backupSourceRefused("cannot store %q as the archive entry %q: %v", f.Name, targetName, nerr)
		}
		items = append(items, backupzip.AppendItem{Name: entry, Dir: isDir, From: f})
	}
	return items, srcZip, nil
}

func runArchiveAdd(o *archiveAddOpts, hl *HistoryLogger) error {
	zipPath, err := normalizeInspectTarget(o.zipPath)
	if err != nil {
		return err
	}
	st, err := os.Stat(zipPath)
	fresh := o.create && errors.Is(err, os.ErrNotExist)
	switch {
	case fresh && isTarGzPath(zipPath):
		return exitClassf(10, "archive add makes a zip, and %s is not a zip name", zipPath)
	case !fresh && err != nil:
		if errors.Is(err, os.ErrNotExist) {
			runNext(outcomeNext{AllowOption: "--create", Hint: "Add --create to make a new archive."})
		}
		return preRunError(fmt.Errorf("the archive %s cannot be read: %w", zipPath, err))
	case !fresh && st.IsDir():
		return exitClassf(10, "%s is a folder: archive add takes a zip", zipPath)
	}
	if strings.EqualFold(filepath.Ext(zipPath), fdsecExtension) {
		return exitClassf(10, "%s is a sealed .fd-sec container: nothing can be added to it. Restore it, add to the zip and seal it again", zipPath)
	}
	var items []backupzip.AppendItem
	var srcZip *zip.ReadCloser
	switch {
	case o.stdin:
		items, err = archiveAddStdinItem(o)
		if err != nil {
			return err
		}
	case o.fromZip != "":
		items, srcZip, err = archiveAddFromZipItems(o, zipPath, fresh)
		if err != nil {
			return err
		}
		defer srcZip.Close()
	default:
		items, err = archiveAddItems(o)
		if err != nil {
			return err
		}
	}
	opts := backupzip.AppendOptions{
		Replace:    o.replace,
		Create:     o.create,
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
	runData("created", fresh)

	plan, err := backupzip.PlanAppend(zipPath, items, opts)
	if err != nil {
		return archiveAddError(zipPath, err)
	}
	runNumber("addedFiles", len(plan.Added))
	runNumber("replacedFiles", len(plan.Replaced))
	runNumber("addedFolders", len(plan.AddedDirs))
	runNumber("entryCount", plan.Total)
	runNumber("bytes", plan.AddedBytes)
	if len(plan.Added) > 0 {
		runData("added", plan.Added)
	}
	if len(plan.Replaced) > 0 {
		runData("replaced", plan.Replaced)
	}
	if isDryRun() {
		if o.stdin {
			fmt.Printf("Dry run: would add %d file(s) and %d folder(s) and replace %d entr(ies) in %s (%d entr(ies) after, bytes from stdin not read); nothing was written\n",
				len(plan.Added), len(plan.AddedDirs), len(plan.Replaced), zipPath, plan.Total)
			return nil
		}
		fmt.Printf("Dry run: would add %d file(s) and %d folder(s) and replace %d entr(ies) in %s (%d entr(ies) after, %s of new data); nothing was written\n",
			len(plan.Added), len(plan.AddedDirs), len(plan.Replaced), zipPath, plan.Total, formatBytesInt64(plan.AddedBytes))
		return nil
	}
	if o.stdin && archiveAddStdin == os.Stdin && jsonOutputMode && term.IsTerminal(int(os.Stdin.Fd())) {
		return &jsonRefusalError{
			code:   10,
			reason: reasonBadArgument,
			err:    errors.New("archive add: cannot read --stdin from an interactive console in --json mode; pipe input or pass a file"),
		}
	}

	runStep("append", "Writing the new zip beside the old one")
	res, err := backupzip.Append(zipPath, items, opts)
	if err != nil {
		return archiveAddError(zipPath, err)
	}
	runNumber("addedFiles", len(res.Added))
	runNumber("replacedFiles", len(res.Replaced))
	runNumber("addedFolders", len(res.AddedDirs))
	runNumber("entryCount", res.Total)
	runNumber("bytes", res.AddedBytes)
	runNumber("archiveBytes", res.Size)
	runArtifact("archive", res.Path)
	runData("verified", true)
	for _, it := range items {
		if it.Dir || it.From != nil || it.Reader != nil {
			continue
		}
		recordReceiptFileFromDisk("archived", it.Path, res.Path, true)
	}
	hl.SetResult("archive", res.Path)
	fmt.Printf("OK added %d file(s) and %d folder(s), replaced %d, in %s (ZIP format, %d entr(ies), %s; the new zip was read back and compared before it took the place of the old one)\n",
		len(res.Added), len(res.AddedDirs), len(res.Replaced), res.Path, res.Total, formatBytes(uint64(res.Size)))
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
	if backupzip.IsCorruptZip(err) && !errors.Is(err, zip.ErrAlgorithm) {
		return zipOpenError(zipPath, err, "; it is untouched")
	}
	if errors.Is(err, zip.ErrAlgorithm) {
		return preRunError(fmt.Errorf("archive: %q cannot be read as a zip archive: %w", zipPath, err))
	}
	return fmt.Errorf("archive add: %w", err)
}
