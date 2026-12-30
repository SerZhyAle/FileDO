package main

import (
	"bufio"
	"bytes"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"os"
	"path/filepath"
	"strings"
	"unicode/utf8"

	"filedo/fsx"
)

// The pair manifest of copy and move (FILEDO-1606): `--map-from <manifest.jsonl|->`
// names every file and its exact destination, one JSON object per line. It
// replaces loops of single mkdir, copy or move, and hash calls. The whole
// manifest is checked before the first write; then each pair goes through the
// verb's own engine, and all of them share one undo run.

const (
	mapFromFlag       = "--map-from"
	mapPairsFromFlag  = "--pairs-from"
	createParentsFlag = "--create-parents"
	verifySha256Flag  = "--verify-sha256"
)

type mapFromRow struct {
	Src          string `json:"src"`
	Dst          string `json:"dst"`
	ExpectSha256 string `json:"expectSha256,omitempty"`
}

// mapFromResult is one entry of data.files.
type mapFromResult struct {
	Src       string `json:"src"`
	Dst       string `json:"dst"`
	SizeBytes int64  `json:"sizeBytes"`
	Sha256    string `json:"sha256,omitempty"`
	Status    string `json:"status"` // copied, moved, planned, missing, refused, failed, not-run
	Error     string `json:"error,omitempty"`
}

type mapFromOptions struct {
	manifest      string
	createParents bool
	replace       bool
	permanent     bool
	verify        bool
	yes           bool
}

func mapFromRequested(args []string) bool {
	for _, a := range args {
		if a == "--" {
			return false
		}
		key, _, _ := splitFlagToken(a)
		if key == mapFromFlag || key == mapPairsFromFlag {
			return true
		}
	}
	return false
}

// parseMapFromArgs reads the words behind copy or move. It is a closed list:
// a path, or an option the manifest form does not have, is refused.
func parseMapFromArgs(verb string, rest []string) (mapFromOptions, error) {
	var o mapFromOptions
	refuse := func(format string, a ...interface{}) (mapFromOptions, error) {
		return o, exitClassf(10, format, a...)
	}
	for i := 0; i < len(rest); i++ {
		arg := rest[i]
		key, inline, hasEq := splitFlagToken(arg)
		if key == mapFromFlag || key == mapPairsFromFlag {
			if o.manifest != "" {
				return refuse("%s is given twice; put every pair into one manifest", mapFromFlag)
			}
			if !hasEq && i+1 < len(rest) {
				i++
				inline = rest[i]
			}
			if inline == "" {
				return refuse("%s needs a manifest: %s <manifest.jsonl|->", mapFromFlag, mapFromFlag)
			}
			o.manifest = inline
			continue
		}
		if key == copyIntoFlag || key == "-into" || key == copyToFlag || key == "-to" {
			return refuse("%s cannot be combined with %s; each manifest row already names its exact dst", key, mapFromFlag)
		}
		switch strings.ToLower(arg) {
		case createParentsFlag:
			o.createParents = true
		case "--replace", "replace":
			o.replace = true
		case "--permanent", "--no-undo":
			o.permanent = true
		case verifySha256Flag:
			o.verify = true
		case "nohist", "no_history":
		case "--yes", "-y", "--force", "/y":
			if verb != "move" {
				return refuse("%s %s does not take %s", verb, mapFromFlag, arg)
			}
			o.yes = true
		default:
			if strings.HasPrefix(arg, "-") {
				return refuse("%s %s does not take %q (supported: %s, --replace, --permanent, --no-undo, %s, --dry-run, --json)", verb, mapFromFlag, arg, createParentsFlag, verifySha256Flag)
			}
			return refuse("%s %s takes its paths from the manifest only; remove %q", verb, mapFromFlag, arg)
		}
	}
	return o, nil
}

func readMapManifest(path string) ([]mapFromRow, error) {
	var data []byte
	if path == "-" {
		b, err := io.ReadAll(io.LimitReader(os.Stdin, itemsFileMaxBytes+1))
		if err != nil {
			return nil, fmt.Errorf("cannot read the manifest from standard input: %w", err)
		}
		data = b
	} else {
		info, err := os.Stat(path)
		if err != nil {
			if os.IsNotExist(err) {
				return nil, exitClassf(11, "the manifest %s was not found", path)
			}
			return nil, fmt.Errorf("cannot read the manifest %s: %w", path, err)
		}
		if info.IsDir() {
			return nil, exitClassf(10, "%s names a folder, not a manifest: %s", mapFromFlag, path)
		}
		if info.Size() > itemsFileMaxBytes {
			return nil, exitClassf(10, "the manifest %s is larger than %s", path, formatBytesInt64(itemsFileMaxBytes))
		}
		if data, err = os.ReadFile(path); err != nil {
			return nil, fmt.Errorf("cannot read the manifest %s: %w", path, err)
		}
	}
	return parseMapManifest(data)
}

func parseMapManifest(data []byte) ([]mapFromRow, error) {
	if int64(len(data)) > itemsFileMaxBytes {
		return nil, exitClassf(10, "the manifest is larger than %s", formatBytesInt64(itemsFileMaxBytes))
	}
	data = bytes.TrimPrefix(data, []byte{0xEF, 0xBB, 0xBF})
	if !utf8.Valid(data) {
		return nil, exitClassf(10, "the manifest is not UTF-8 text; save it as UTF-8, one JSON object per line")
	}
	var rows []mapFromRow
	sc := bufio.NewScanner(bytes.NewReader(data))
	sc.Buffer(make([]byte, 64<<10), 1<<20)
	n := 0
	for sc.Scan() {
		n++
		line := bytes.TrimSpace(sc.Bytes())
		if len(line) == 0 {
			continue
		}
		var row mapFromRow
		dec := json.NewDecoder(bytes.NewReader(line))
		dec.DisallowUnknownFields()
		if err := dec.Decode(&row); err != nil {
			return nil, exitClassf(10, "manifest line %d is not {\"src\":..,\"dst\":..,\"expectSha256\":..}: %v", n, err)
		}
		if _, err := dec.Token(); err != io.EOF {
			return nil, exitClassf(10, "manifest line %d holds more than one JSON object", n)
		}
		if row.Src == "" || row.Dst == "" || strings.ContainsRune(row.Src+row.Dst, 0) {
			return nil, exitClassf(10, "manifest line %d needs a non-empty src and dst", n)
		}
		if row.ExpectSha256 != "" {
			if b, err := hex.DecodeString(row.ExpectSha256); err != nil || len(b) != 32 {
				return nil, exitClassf(10, "manifest line %d: expectSha256 is not 64 hex digits", n)
			}
			row.ExpectSha256 = strings.ToLower(row.ExpectSha256)
		}
		if len(rows) >= itemsFileMaxItems {
			return nil, exitClassf(10, "the manifest holds more than %d pairs", itemsFileMaxItems)
		}
		rows = append(rows, row)
	}
	if err := sc.Err(); err != nil {
		return nil, exitClassf(10, "cannot read the manifest at line %d: %v", n+1, err)
	}
	if len(rows) == 0 {
		return nil, exitClassf(10, "the manifest holds no pairs (one JSON object per line)")
	}
	return rows, nil
}

// mapFromProblem is why a pair stops the whole run before it starts.
type mapFromProblem struct {
	status string
	code   int
	reason string
}

func mapHashFile(path string) (string, error) {
	sum, err := hashFileSHA256(path)
	if err != nil {
		return "", err
	}
	return hex.EncodeToString(sum), nil
}

// preflightMapFrom resolves every pair and names everything wrong with it,
// writing nothing. results[i] belongs to rows[i]; a clean pair has an empty
// status.
func preflightMapFrom(verb string, o mapFromOptions, rows []mapFromRow) (results []mapFromResult, problems int, code int) {
	results = make([]mapFromResult, len(rows))
	found := make([]*mapFromProblem, len(rows))
	mark := func(i int, status string, c int, format string, a ...interface{}) {
		if found[i] == nil {
			found[i] = &mapFromProblem{status, c, fmt.Sprintf(format, a...)}
		}
	}
	absolute := func(p string) (string, error) {
		p = filepath.FromSlash(p)
		if err := refuseRawDeviceOrAbs(p); err != nil {
			return p, err
		}
		return fsx.Abs(p)
	}
	srcAt := make(map[string]int, len(rows))
	dstAt := make(map[string]int, len(rows))
	var protection wipeProtection
	for i, row := range rows {
		results[i] = mapFromResult{Src: row.Src, Dst: row.Dst}
		if strings.HasSuffix(row.Dst, `\`) || strings.HasSuffix(row.Dst, "/") {
			mark(i, "refused", 10, "dst is an exact file path, not a folder")
		}
		src, err := absolute(row.Src)
		if err != nil {
			mark(i, "refused", failureExitCode(err), "src: %v", err)
			continue
		}
		dst, err := absolute(row.Dst)
		if err != nil {
			mark(i, "refused", failureExitCode(err), "dst: %v", err)
			continue
		}
		results[i].Src, results[i].Dst = src, dst
		if fsx.HasMask(src) || fsx.HasMask(dst) {
			mark(i, "refused", 10, "a pair takes no * or ?")
			continue
		}
		srcKey, dstKey := strings.ToLower(src), strings.ToLower(dst)
		if prev, dup := dstAt[dstKey]; dup {
			mark(i, "refused", 10, "pair %d already writes this destination", prev+1)
		} else {
			dstAt[dstKey] = i
		}
		if prev, dup := srcAt[srcKey]; dup && verb == "move" {
			mark(i, "refused", 10, "pair %d already moves this source", prev+1)
		} else if !dup {
			srcAt[srcKey] = i
		}

		info, err := os.Lstat(src)
		switch {
		case errors.Is(err, fs.ErrNotExist):
			mark(i, "missing", 11, "source not found")
		case err != nil:
			mark(i, "refused", failureExitCode(err), "source: %s", eventSafeErrorMessage(err))
		case !info.Mode().IsRegular():
			mark(i, "refused", 10, "source is not a plain file; a pair names files, copy or move a folder with its own command")
		default:
			results[i].SizeBytes = info.Size()
		}
		if srcKey == dstKey {
			mark(i, "refused", 10, "src and dst are the same path")
		}
		dstInfo, derr := os.Lstat(dst)
		switch {
		case derr == nil && err == nil && sameFileOrNot(src, dst):
			mark(i, "refused", 10, "src and dst are the same file")
		case derr == nil && !dstInfo.Mode().IsRegular():
			mark(i, "refused", 10, "destination exists and is not a plain file")
		case derr == nil && !o.replace:
			mark(i, "refused", 10, "destination already exists; pass --replace to replace it")
		case derr != nil && !errors.Is(derr, fs.ErrNotExist):
			mark(i, "refused", failureExitCode(derr), "destination: %s", eventSafeErrorMessage(derr))
		}
		if perr := protection.checkUndoProtectedPath(dst); perr != nil {
			mark(i, "refused", 12, "%v", perr)
		}
		if verb == "move" {
			if perr := protection.checkUndoProtectedPath(src); perr != nil {
				mark(i, "refused", 12, "%v", perr)
			}
		}
		// The nearest existing ancestor must be a folder.
		parent := filepath.Dir(dst)
		for cur := parent; ; cur = filepath.Dir(cur) {
			pi, perr := os.Stat(cur)
			if perr == nil {
				if !pi.IsDir() {
					mark(i, "refused", 10, "%s is a file, not a folder", cur)
				} else if cur != parent && !o.createParents {
					mark(i, "refused", 11, "destination folder %s does not exist; pass %s", parent, createParentsFlag)
				}
				break
			}
			if filepath.Dir(cur) == cur {
				mark(i, "refused", 11, "destination drive or share is not reachable: %s", cur)
				break
			}
		}
	}
	// A pair that writes what another reads, or a file where another needs a
	// folder, would make the result depend on the order.
	for i := range results {
		dstKey := strings.ToLower(results[i].Dst)
		if j, ok := srcAt[dstKey]; ok && j != i {
			mark(i, "refused", 10, "dst is the source of pair %d", j+1)
		}
		for cur := filepath.Dir(dstKey); cur != filepath.Dir(cur); cur = filepath.Dir(cur) {
			if j, ok := dstAt[cur]; ok {
				mark(i, "refused", 10, "pair %d writes a file where this pair needs a folder", j+1)
				break
			}
		}
	}
	// Hashes are read only when everything else is in order.
	for i, row := range rows {
		if found[i] != nil || row.ExpectSha256 == "" || runStopRequested() {
			continue
		}
		sum, err := mapHashFile(results[i].Src)
		switch {
		case err != nil:
			mark(i, "refused", failureExitCode(err), "cannot hash the source: %s", eventSafeErrorMessage(err))
		case sum != row.ExpectSha256:
			results[i].Sha256 = sum
			mark(i, "refused", 10, "source SHA-256 %s does not match expectSha256 %s", sum, row.ExpectSha256)
		default:
			results[i].Sha256 = sum
		}
	}
	for i, p := range found {
		if p == nil {
			continue
		}
		results[i].Status, results[i].Error = p.status, p.reason
		problems++
		if code == 0 {
			code = p.code
		}
	}
	return results, problems, code
}

func sameFileOrNot(a, b string) bool {
	same, err := sameFilePaths(a, b)
	return err == nil && same
}

// mapFromItem is one pair's run through the verb's own engine.
func mapFromItem(verb string, o mapFromOptions, src, dst string, hl *HistoryLogger) error {
	if verb == "move" {
		words := []string{src, dst}
		if o.replace {
			words = append(words, "--replace")
		} else {
			words = append(words, "--on-conflict=fail")
		}
		if o.permanent {
			words = append(words, "--permanent")
		}
		return handleMoveCommand(append(words, "--yes"), hl)
	}
	words := []string{"--on-conflict=fail"}
	if o.replace {
		words = []string{"--replace"}
	}
	if o.permanent {
		words = append(words, "--permanent")
	}
	defer allowShadowRead()()
	return runTwoPathCopy("copy", src, dst, words, handleAutoCopyCommand)
}

// runMapFrom is `filedo copy|move --map-from <manifest>`.
func runMapFrom(verb string, rest, args []string, hl *HistoryLogger) error {
	op := "move"
	if verb == "copy" {
		op = "auto-copy"
	}
	o, err := parseMapFromArgs(verb, rest)
	hl.SetCommand(op, o.manifest, op)
	beginRun(runActs, op, o.manifest, args)
	if err != nil {
		return err
	}
	switch {
	case verb != "copy" && verb != "move":
		return exitClassf(10, "%s does not take %s; use copy or move", verb, mapFromFlag)
	case itemsFromRequested(args):
		return exitClassf(10, "%s and %s exclude each other", mapFromFlag, itemsFromFlag)
	case isAtomicMode():
		return exitClassf(10, "--atomic is not available with %s; the batch is undone with filedo undo", mapFromFlag)
	case activeDryRun().PlanOut != "":
		return exitClassf(10, "--plan-out is not available with %s", mapFromFlag)
	case activeResume().Resume || activeResume().Reset:
		return exitClassf(10, "--resume and --reset are not available with %s; re-run with the pairs that were not done", mapFromFlag)
	}
	rows, err := readMapManifest(o.manifest)
	if err != nil {
		return err
	}
	if verb == "copy" {
		restoreModes, rmErr := applyPendingRunModes(op)
		if rmErr != nil {
			return rmErr
		}
		defer restoreModes()
		var words []string
		if o.permanent {
			words = append(words, "--permanent")
		}
		if err := parseCopyFlags(verb, words); err != nil {
			return err
		}
	}
	dry := isDryRun()
	results, problems, code := preflightMapFrom(verb, o, rows)
	if runStopRequested() {
		return errRunStopped
	}
	var totalBytes int64
	for _, r := range results {
		totalBytes += r.SizeBytes
	}
	publish := func() {
		var done, missing, refused, failed, notRun int
		for i := range results {
			switch results[i].Status {
			case "copied", "moved", "planned":
				done++
			case "missing":
				missing++
			case "refused":
				refused++
			case "failed":
				failed++
			default:
				results[i].Status = "not-run"
				notRun++
			}
		}
		runNumber("items", len(results))
		if !dry {
			if verb == "copy" {
				runNumber("itemsCopied", done)
			} else {
				runNumber("itemsMoved", done)
			}
		}
		runNumber("itemsMissing", missing)
		runNumber("itemsRefused", refused)
		runNumber("itemsFailed", failed)
		if notRun > 0 {
			runNumber("itemsNotRun", notRun)
		}
		runData("files", results)
	}
	if problems > 0 {
		for _, r := range results {
			if r.Error != "" {
				runItem(r.Status, r.Src, r.Error)
				fmt.Printf("%s: %s -> %s - %s\n", r.Status, r.Src, r.Dst, r.Error)
			}
		}
		publish()
		return exitClassf(code, "%d of %d pair(s) cannot be done; nothing was written - the answer lists them", problems, len(rows))
	}
	if scope := activeGuardrails().scope(); scope.MaxFiles > 0 || scope.MaxBytes > 0 {
		if gerr := refuseGuardrailPreflight(verb, int64(len(rows)), totalBytes, scope); gerr != nil {
			return gerr
		}
	}
	if verb == "move" && !dry {
		summary := fmt.Sprintf("Move: %d file(s) (%s) from the manifest", len(rows), formatBytesInt64(totalBytes))
		if err := confirmUndoableOp("moving files", summary, o.yes); err != nil {
			return err
		}
	}

	stopCollect := collectUndoRunsWithSummaries()
	var shared *copyUndoRecorder
	if !dry && verb == "copy" {
		shared = newCopyUndoRecorder(op, fmt.Sprintf("%d pair(s)", len(rows)), o.manifest, o.permanent)
		shared.held = true
		sharedCopyUndo = shared
		defer func() { sharedCopyUndo = nil }()
		sources := make([]string, len(results))
		for i := range results {
			sources[i] = results[i].Src
		}
		sharedCopyJob = openCopyListJob(verb, sources)
		defer func() { sharedCopyJob = nil }()
	}
	counts := copyManyCounts{}
	clearCopyManyCounts()
	var (
		preview      dryRunPreviewCollector
		undoFeasible = !o.permanent
		undoStorage  = "in-place"
		undoReason   string
		firstErr     error
		done, failed int
		stopped      bool
	)
	for i := range results {
		r := &results[i]
		if runStopRequested() {
			stopped = true
			break
		}
		runStep(op, fmt.Sprintf("Pair %d of %d: %s", i+1, len(results), filepath.Base(r.Src)))
		itemErr := func() error {
			if (o.verify || rows[i].ExpectSha256 != "") && !dry {
				sum, herr := mapHashFile(r.Src)
				if herr != nil {
					return fmt.Errorf("cannot hash the source: %w", herr)
				}
				if want := rows[i].ExpectSha256; want != "" && sum != want {
					return exitClassf(10, "source SHA-256 %s does not match expectSha256 %s; the file changed", sum, want)
				}
				r.Sha256 = sum
			}
			// Folders made here are part of the copy's undo run; move records its own.
			if shared != nil {
				if err := shared.mkdirAll(filepath.Dir(r.Dst)); err != nil {
					return err
				}
			}
			// What appeared at the destination since the check would be written
			// over, or take the file inside it.
			if fi, lerr := os.Lstat(r.Dst); lerr == nil && !dry && (!o.replace || !fi.Mode().IsRegular()) {
				return exitClassf(10, "%s appeared after the check; nothing was written over it", r.Dst)
			}
			if err := mapFromItem(verb, o, r.Src, r.Dst, hl); err != nil {
				return err
			}
			if r.Sha256 != "" && !dry {
				sum, herr := mapHashFile(r.Dst)
				if herr != nil {
					return fmt.Errorf("written, but the destination cannot be read back: %w", herr)
				}
				if sum != r.Sha256 {
					return fmt.Errorf("destination SHA-256 %s does not match the source %s", sum, r.Sha256)
				}
			}
			return nil
		}()
		counts.take()
		if dry {
			takeCopyManyDryData(&preview, &undoFeasible, &undoStorage, &undoReason)
		}
		if runStopRequested() || isStopError(itemErr) {
			stopped = true
			break
		}
		if itemErr != nil {
			failed++
			if firstErr == nil {
				firstErr = itemErr
			}
			r.Status, r.Error = "failed", eventSafeErrorMessage(itemErr)
			runItem("failed", r.Src, r.Error)
			fmt.Printf("Failed: %s -> %s - %v\n", r.Src, r.Dst, itemErr)
			continue
		}
		done++
		switch {
		case dry:
			r.Status = "planned"
		case verb == "move":
			r.Status = "moved"
		default:
			r.Status = "copied"
		}
	}
	sharedCopyJob.Close()
	sharedCopyJob = nil
	var folderRun int64 // the shared undo run, which holds the folders made above
	if shared != nil {
		sharedCopyUndo = nil
		returnCopyMemory()
		shared.mu.Lock()
		shared.held = false
		filesDone := shared.copiedFiles
		if !shared.disabled {
			shared.drainPendingDirsLocked()
			_ = shared.flushLocked()
		}
		if shared.journal != nil {
			folderRun = shared.journal.runID
		}
		shared.mu.Unlock()
		status := "completed"
		if stopped {
			status = "stopped"
		} else if failed > 0 {
			status = "partial"
		}
		shared.finish(status, filesDone)
	}
	ids, summaries := stopCollect()
	// The shared run holds the folders made above, and a file writes its own run.
	// Children are undone last first, so the folders go to the front.
	for k, id := range ids {
		if id == folderRun {
			copy(ids[1:k+1], ids[:k])
			ids[0] = id
			break
		}
	}
	hl.SetCommand(op, o.manifest, op)
	counts.publish()
	publish()
	if dry {
		if !undoFeasible {
			undoStorage = "none"
		}
		data := map[string]interface{}{
			"dryRun":               true,
			"verb":                 verb,
			"replace":              o.replace,
			"undoFeasible":         undoFeasible,
			"undoStorage":          undoStorage,
			"requiresConfirmation": verb == "move" && !o.yes,
		}
		if undoReason != "" {
			data["undoReason"] = undoReason
		}
		preview.publish(data)
		runSetData(data)
	} else {
		finishCopyManyUndo(op, o.manifest, ids, summaries, stopped, failed > 0)
	}
	switch {
	case stopped:
		return errRunStopped
	case failed > 0:
		return exitClassf(failureExitCode(firstErr), "%d of %d pair(s) failed; %d done - the answer lists them", failed, len(results), done)
	}
	fmt.Printf("%d pair(s) done.\n", done)
	return nil
}
