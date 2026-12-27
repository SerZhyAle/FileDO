package main

import (
	"bytes"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"sort"
	"strings"
	"time"
	"unicode/utf16"
	"unicode/utf8"

	"filedo/fsx"
)

// The `from` batch: a `.lst` file of FileDO command lines, run in order in one
// process (one event stream, one result).
//
// Every line goes through dispatchLine - the same dispatch as a typed command
// - so a verb cannot work interactively and fail from a file. There is no
// "run any program" path any more: a line that is not a FileDO command is a
// usage error, never an exec of whatever the first word names (CLI-13).

// maxBatchDepth bounds `from` inside `from` (CLI-15).
const maxBatchDepth = 16

// maxInlineBatchSteps bounds how many compact step summaries are embedded
// inline on stdout `--json`. Complete per-step payloads for batches of any
// size are written to `--detail-file <path>` when requested (FILEDO-0318).
const maxInlineBatchSteps = 20

// batchOptions holds batch-scoped options parsed for `from`/`batch`/`script`.
type batchOptions struct {
	detailFile  string
	overwrite   bool
	noUndo      bool
	stopOnError bool
	resume      bool
	reset       bool
}

type batchCheckpointState struct {
	Schema         string    `json:"schema"`
	Version        int       `json:"version"`
	BatchFile      string    `json:"batchFile"`
	ContentSHA256  string    `json:"contentSha256"`
	TotalSteps     int       `json:"totalSteps"`
	CompletedSteps []int     `json:"completedSteps"`
	UpdatedAt      time.Time `json:"updatedAt"`
}

const (
	batchCheckpointSchema  = "filedo.batch-checkpoint"
	batchCheckpointVersion = 1
)

// batchDetailDocument is the complete, unbounded UTF-8 JSON payload written
// atomically to the caller-named `--detail-file` path on a batch run
// (FILEDO-0318).
type batchDetailDocument struct {
	SchemaVersion int                    `json:"schemaVersion"`
	Command       string                 `json:"command"`
	BatchFile     string                 `json:"batchFile"`
	Numbers       map[string]interface{} `json:"numbers"`
	TotalSteps    int                    `json:"totalSteps"`
	Steps         []batchStepResult      `json:"steps"`
}

// batchOpen is the set of batch files being run right now, so a file that
// includes itself, directly or through another, is refused instead of
// recursing until the handles run out (CLI-15).
var (
	batchOpen  = map[string]bool{}
	batchDepth int
)

// parseBatchArgs parses the batch file path and batch-scoped options
// (`--detail-file <path>`, `--overwrite`/`--force`) after `from`/`batch`.
func parseBatchArgs(rest []string) (string, batchOptions, error) {
	var filePath string
	var opts batchOptions
	endOpts := false
	for i := 0; i < len(rest); i++ {
		arg := rest[i]
		if !endOpts && arg == "--" {
			endOpts = true
			continue
		}
		if !endOpts {
			low := strings.ToLower(arg)
			switch {
			case low == "nohist" || low == "no_history":
				continue
			case low == "--overwrite" || low == "--force":
				opts.overwrite = true
				continue
			case low == "--no-undo" || low == "--permanent":
				opts.noUndo = true
				continue
			case low == "--stop-on-error" || low == "-stop-on-error" || low == "--fail-fast" || low == "-fail-fast":
				opts.stopOnError = true
				continue
			case low == "--resume" || low == "-resume":
				opts.resume = true
				continue
			case low == "--reset" || low == "-reset":
				opts.reset = true
				continue
			case low == "--detail-file":
				if i+1 >= len(rest) || strings.TrimSpace(rest[i+1]) == "" {
					return "", opts, exitClassf(10, "--detail-file requires a file path")
				}
				opts.detailFile = strings.TrimSpace(rest[i+1])
				i++
				continue
			case strings.HasPrefix(low, "--detail-file="):
				val := strings.TrimSpace(arg[len("--detail-file="):])
				if val == "" {
					return "", opts, exitClassf(10, "--detail-file requires a file path")
				}
				opts.detailFile = val
				continue
			case strings.HasPrefix(arg, "-"):
				return "", opts, exitClassf(10, "unknown option %q for from", arg)
			}
		}
		if filePath == "" {
			filePath = arg
			continue
		}
		return "", opts, exitClassf(10, "unexpected argument %q for 'from' command", arg)
	}
	if filePath == "" {
		return "", opts, exitClassf(10, "Missing file path for 'from' command")
	}
	return filePath, opts, nil
}

// validateBatchDetailPath checks the caller-named detail-file destination
// before running any batch step so existing files are never clobbered without
// `--overwrite` and missing parent folders fail fast.
func validateBatchDetailPath(rawPath string, overwrite bool) (string, error) {
	cleaned := filepath.Clean(rawPath)
	if abs, err := fsx.Abs(cleaned); err == nil {
		cleaned = abs
	}
	if info, err := os.Lstat(cleaned); err == nil {
		if info.IsDir() {
			return "", exitClassf(10, "detail file path %q is a directory", rawPath)
		}
		if !overwrite {
			return "", &jsonRefusalError{
				code:        10,
				reason:      reasonNeedsConfirmation,
				allowOption: "--overwrite",
				err:         fmt.Errorf("detail file %q already exists; pass --overwrite to replace it", rawPath),
			}
		}
	} else if !os.IsNotExist(err) {
		return "", preRunError(fmt.Errorf("cannot inspect detail file path %q: %w", rawPath, err))
	}
	parent := filepath.Dir(cleaned)
	if pinfo, err := os.Stat(parent); err != nil {
		return "", preRunError(fmt.Errorf("detail file folder %q does not exist: %w", parent, err))
	} else if !pinfo.IsDir() {
		return "", exitClassf(10, "detail file parent %q is not a directory", parent)
	}
	return cleaned, nil
}

// writeBatchDetailFile atomically writes doc as UTF-8 JSON to detailPath using
// the shared partial-file + rename mechanism (no-replace unless overwrite).
func writeBatchDetailFile(detailPath string, overwrite bool, doc batchDetailDocument) error {
	var buf bytes.Buffer
	enc := json.NewEncoder(&buf)
	enc.SetEscapeHTML(false)
	enc.SetIndent("", "  ")
	if err := enc.Encode(doc); err != nil {
		return fmt.Errorf("cannot encode batch detail file: %w", err)
	}
	pf, err := createPartial(detailPath)
	if err != nil {
		return fmt.Errorf("cannot create detail file %q: %w", detailPath, err)
	}
	defer pf.Abort()
	if _, err := pf.Write(buf.Bytes()); err != nil {
		return fmt.Errorf("cannot write detail file %q: %w", detailPath, err)
	}
	if err := pf.Commit(time.Time{}, overwrite); err != nil {
		if !overwrite && errors.Is(err, errDestinationExists) {
			return &jsonRefusalError{
				code:        10,
				reason:      reasonNeedsConfirmation,
				allowOption: "--overwrite",
				err:         fmt.Errorf("detail file %q already exists; pass --overwrite to replace it", detailPath),
			}
		}
		return fmt.Errorf("cannot finalize detail file %q: %w", detailPath, err)
	}
	return nil
}

func appendSkippedBatchLines(lines []string, steps []batchStepResult, verdict Verdict, exitCode int, reason string) ([]batchStepResult, int) {
	added := 0
	for _, restLine := range lines {
		r := strings.TrimSpace(restLine)
		if r == "" || strings.HasPrefix(r, "#") {
			continue
		}
		remArgs := splitBatchLine(r)
		if len(remArgs) > 0 && isFiledoProgramWord(remArgs[0]) {
			remArgs = remArgs[1:]
		}
		if len(remArgs) == 0 {
			continue
		}
		added++
		steps = append(steps, batchStepResult{
			Step:      len(steps) + 1,
			Command:   strings.Join(redactCredentialArgs(remArgs), " "),
			Verb:      canonicalBatchVerb(remArgs),
			Status:    "skipped",
			Verdict:   string(verdict),
			ExitCode:  exitCode,
			Reason:    reason,
			ElapsedMs: 0,
		})
	}
	return steps, added
}

func preflightAtomicBatchLines(lines []string) error {
	for idx, rawLine := range lines {
		trimmed := strings.TrimSpace(rawLine)
		if trimmed == "" || strings.HasPrefix(trimmed, "#") {
			continue
		}
		args := splitBatchLine(trimmed)
		if len(args) > 0 && isFiledoProgramWord(args[0]) {
			args = args[1:]
		}
		if len(args) == 0 {
			continue
		}
		if err := preflightAtomicStepArgs(fmt.Sprintf("line %d", idx+1), args); err != nil {
			return err
		}
	}
	return nil
}

func preflightAtomicStepArgs(label string, args []string) error {
	// The refusal names what the user started: a chain counts steps, a batch lines.
	whole := "batch"
	if strings.HasPrefix(label, "step ") {
		whole = "chain"
	}
	for _, a := range args {
		if a == "--" {
			break
		}
		low := strings.ToLower(a)
		if low == "--permanent" || low == "--no-undo" {
			return refuseAtomicIrreversible(whole, fmt.Sprintf("%s uses %s, which cannot be rolled back", label, a))
		}
	}
	if f, _, err := extractDryRunFlags(args); err == nil {
		args = f
	}
	if f, _, err := extractLockRetryFlags(args); err == nil {
		args = f
	}
	if f, _, err := extractAtomicFlags(args); err == nil {
		args = f
	}
	if f, _, err := extractRunModeFlags(args); err == nil {
		args = f
	}
	if len(args) == 0 {
		return nil
	}
	firstLow := strings.ToLower(args[0])
	if contains(list_of_flags_for_wipe, firstLow) {
		return refuseAtomicIrreversible(whole, fmt.Sprintf("%s runs wipe, which cannot be rolled back", label))
	}
	if contains(list_of_flags_for_backup, firstLow) {
		return refuseAtomicIrreversible(whole, fmt.Sprintf("%s runs backup, which cannot be rolled back", label))
	}
	if contains(list_of_flags_for_archive, firstLow) {
		return refuseAtomicIrreversible(whole, fmt.Sprintf("%s runs archive, which cannot be rolled back", label))
	}
	if name := atomicUnsupportedVerb(firstLow, args[1:]); name != "" {
		return refuseAtomicIrreversible(whole, fmt.Sprintf("%s runs %s, which cannot be rolled back with --atomic", label, name))
	}
	if contains(list_of_flags_for_offload, firstLow) {
		return refuseAtomicIrreversible(whole, fmt.Sprintf("%s runs offload, which cannot be rolled back", label))
	}
	if contains(list_of_flags_for_duplicates, firstLow) ||
		(len(args) >= 2 && contains(list_of_flags_for_duplicates, strings.ToLower(args[1]))) ||
		(len(args) >= 3 && contains(list_of_flags_for_duplicates, strings.ToLower(args[2]))) {
		for _, a := range args {
			al := strings.ToLower(strings.TrimSpace(a))
			if al == "archive-del" || al == "--archive-del" || al == "archive-delete" || al == "--archive-delete" ||
				strings.HasPrefix(al, "archive-del=") || strings.HasPrefix(al, "--archive-del=") ||
				strings.HasPrefix(al, "archive-delete=") || strings.HasPrefix(al, "--archive-delete=") {
				return refuseAtomicIrreversible(whole, fmt.Sprintf("%s runs check-duplicates archive-del, which cannot be rolled back with --atomic", label))
			}
		}
	}
	if contains(list_of_flags_for_mirror, firstLow) {
		return refuseAtomicIrreversible(whole, fmt.Sprintf("%s runs mirror, which cannot be rolled back with --atomic", label))
	}
	if contains(list_of_flags_for_select, firstLow) {
		so, serr := parseSelectArgs(args[1:], time.Now())
		if serr != nil {
			return refuseAtomicIrreversible(whole, fmt.Sprintf("%s runs select with invalid flags (%v)", label, serr))
		}
		if aerr := selectCheckAtomicCompatibility(so); aerr != nil {
			return refuseAtomicIrreversible(whole, fmt.Sprintf("%s runs select %s, which cannot be rolled back (%v)", label, so.action, aerr))
		}
		if so.action == "archive" || so.action == "hash" || so.action == "read-text" || so.action == "text-info" {
			return refuseAtomicIrreversible(whole, fmt.Sprintf("%s runs select %s, which is not a transactional atomic mutation", label, so.action))
		}
	}
	if firstLow == "chain" {
		opts, perr := parseChainArgs(args[1:])
		if perr != nil {
			return refuseAtomicIrreversible(whole, fmt.Sprintf("%s runs chain with invalid flags (%v)", label, perr))
		}
		if opts.inputMode != "inline" {
			return refuseAtomicIrreversible(whole, fmt.Sprintf("%s runs nested %s chain, whose steps cannot be verified up front", label, opts.inputMode))
		}
		for sIdx, sb := range opts.inlineStepBuilders {
			toks, serr := splitChainLine(sb.rawLine)
			if serr != nil {
				return refuseAtomicIrreversible(whole, fmt.Sprintf("%s nested chain step %d syntax error: %v", label, sIdx+1, serr))
			}
			_, _, cmdArgs, derr := extractStepDirectives(toks)
			if derr != nil {
				return refuseAtomicIrreversible(whole, fmt.Sprintf("%s nested chain step %d directive error: %v", label, sIdx+1, derr))
			}
			if aerr := preflightAtomicStepArgs(fmt.Sprintf("%s chain step %d", label, sIdx+1), cmdArgs); aerr != nil {
				return aerr
			}
		}
		return nil
	}
	if firstLow == "fdsec" || firstLow == "fds" {
		if len(args) >= 2 {
			sub := strings.ToLower(args[1])
			if sub == "register" || sub == "unregister" {
				return refuseAtomicIrreversible(whole, fmt.Sprintf("%s runs fdsec %s, which cannot be rolled back", label, sub))
			}
		}
	}
	if firstLow == "vd" || firstLow == "vdisk" || vdClaims(args) {
		verbWord := ""
		if firstLow == "vd" || firstLow == "vdisk" {
			if len(args) >= 2 {
				verbWord = strings.ToLower(args[1])
			}
		} else if len(args) >= 2 {
			verbWord = strings.ToLower(args[1])
		}
		if v, ok := vdVerbOf(verbWord); ok {
			switch v.name {
			case "list", "status", "info", "verify", "disks":
			default:
				return refuseAtomicIrreversible(whole, fmt.Sprintf("%s runs vd %s, which cannot be rolled back", label, v.name))
			}
		}
	}
	if len(args) >= 2 {
		secondLow := strings.ToLower(args[1])
		if secondLow == "wipe" || secondLow == "w" {
			return refuseAtomicIrreversible(whole, fmt.Sprintf("%s runs wipe, which cannot be rolled back", label))
		}
		if isFdsecOp(secondLow) {
			return refuseAtomicIrreversible(whole, fmt.Sprintf("%s runs %s, which cannot be rolled back", label, secondLow))
		}
		if secondLow == "clean" || secondLow == "cln" || secondLow == "c" ||
			secondLow == "test" || secondLow == "recover" || secondLow == "repair" ||
			(secondLow == "fill" && !(len(args) >= 3 && (strings.EqualFold(args[2], "verify") || strings.EqualFold(args[2], "v")))) ||
			(secondLow == "f" && !(len(args) >= 3 && (strings.EqualFold(args[2], "verify") || strings.EqualFold(args[2], "v")))) {
			return refuseAtomicIrreversible(whole, fmt.Sprintf("%s runs %s, which cannot be rolled back", label, secondLow))
		}
		if secondLow == "probe" {
			for _, pa := range args[2:] {
				pl := strings.ToLower(pa)
				if pl == "fix" || pl == "repair" || pl == "format" {
					return refuseAtomicIrreversible(whole, fmt.Sprintf("%s runs probe %s, which cannot be rolled back", label, pl))
				}
			}
		}
	}
	return nil
}

// atomicUnsupportedVerb names the verbs that refuse --atomic when they start, so
// a run that holds one is refused before its first step instead of half way.
func atomicUnsupportedVerb(first string, rest []string) string {
	switch {
	case contains(list_of_flags_for_write_text, first):
		return "write-text"
	case contains(list_of_flags_for_prune, first):
		return "prune"
	case contains(list_of_flags_for_data, first):
		if len(rest) > 0 {
			switch sub := strings.ToLower(rest[0]); sub {
			case "append", "patch":
				return "data " + sub
			}
		}
	case contains(list_of_flags_for_fetch, first):
		if opts, err := parseFetchArgs(rest); err == nil && opts.sub == "get" {
			return "fetch get"
		}
	case contains(list_of_flags_for_delete, first):
		for _, a := range rest {
			if a == "--" {
				break
			}
			if strings.EqualFold(a, "--empty-only") {
				return "delete --empty-only"
			}
		}
	}
	return ""
}

func executeFromFile(filePath string, historyLogger *HistoryLogger) error {
	return executeFromFileWithOptions(filePath, batchOptions{}, historyLogger)
}

func executeFromFileWithOptions(filePath string, opts batchOptions, historyLogger *HistoryLogger) error {
	historyLogger.SetCommand("from", filePath, "batch")
	if err := refusePlanOutUnsupported("batch"); err != nil {
		historyLogger.SetError(err)
		return err
	}
	if opts.noUndo {
		if aerr := refuseAtomicWithPermanent("batch"); aerr != nil {
			historyLogger.SetError(aerr)
			return aerr
		}
	}

	var detailPath string
	if opts.detailFile != "" {
		var derr error
		detailPath, derr = validateBatchDetailPath(opts.detailFile, opts.overwrite)
		if derr != nil {
			historyLogger.SetError(derr)
			return derr
		}
	}

	abs, err := fsx.Abs(filePath)
	if err != nil {
		abs = filePath
	}
	key := strings.ToLower(filepath.Clean(abs))
	if batchOpen[key] {
		return usagef("%s is already running as a batch (it includes itself); refusing to run it again", filePath)
	}
	if batchDepth >= maxBatchDepth {
		return usagef("batch files nest more than %d deep; refusing %s", maxBatchDepth, filePath)
	}
	batchOpen[key] = true
	batchDepth++
	// Retention must keep every line's journal until the batch's own run pins them (FILEDO-0921).
	releaseUndoRuns := collectUndoRuns()
	defer releaseUndoRuns()
	defer func() {
		delete(batchOpen, key)
		batchDepth--
	}()

	if st, serr := os.Stat(filePath); serr == nil && st.IsDir() {
		derr := exitClassf(10, "%s is a folder, not a list of commands", filePath)
		historyLogger.SetError(derr)
		return derr
	}
	raw, err := os.ReadFile(filePath)
	if err != nil {
		historyLogger.SetError(fmt.Errorf("failed to open file: %w", err))
		return fmt.Errorf("cannot open file '%s': %w", filePath, err)
	}
	lines, err := batchLines(raw)
	if err != nil {
		return fmt.Errorf("cannot read %s: %w", filePath, err)
	}
	if isAtomicMode() && !isDryRun() {
		if perr := preflightAtomicBatchLines(lines); perr != nil {
			recordAtomicPreflightFailure(filePath, perr)
			historyLogger.SetError(perr)
			return perr
		}
	}

	if isDryRun() {
		fmt.Println("Dry run (batch): simulating commands without modifying disk.")
	}

	resumeMode := opts.resume || isResumeMode()
	resetMode := opts.reset || isResetMode()
	if resumeMode || resetMode {
		sweepExpiredCheckpoints()
	}
	contentDigest := sha256HexBytes(raw)
	cpPath, _ := checkpointPath("batch", strings.ToLower(filepath.Clean(abs)))
	if resetMode && !isDryRun() {
		removeCheckpoint(cpPath)
	}
	completedSteps := make(map[int]bool)
	if resumeMode && !resetMode && !isDryRun() && cpPath != "" {
		var st batchCheckpointState
		if lerr := loadCheckpointJSON(cpPath, &st); lerr == nil {
			if st.Schema == batchCheckpointSchema && st.Version == batchCheckpointVersion &&
				!st.UpdatedAt.IsZero() && checkpointNow().Sub(st.UpdatedAt) <= checkpointRetention {
				if st.ContentSHA256 != contentDigest {
					runNext(outcomeNext{
						AllowOption: "--reset",
						Hint:        "The batch file changed since the saved checkpoint; re-run with --reset to start cleanly from step 1.",
					})
					return exitClassf(10, "batch file %q changed since the saved checkpoint; re-run with --reset to start from step 1", filePath)
				}
				for _, s := range st.CompletedSteps {
					if s > 0 {
						completedSteps[s] = true
					}
				}
			}
		} else if !errors.Is(lerr, os.ErrNotExist) {
			removeCheckpoint(cpPath)
		}
	}
	saveBatchCheckpoint := func() {
		if isDryRun() || cpPath == "" {
			return
		}
		doneList := make([]int, 0, len(completedSteps))
		for s := range completedSteps {
			doneList = append(doneList, s)
		}
		sort.Ints(doneList)
		_ = saveCheckpointJSON(cpPath, batchCheckpointState{
			Schema:         batchCheckpointSchema,
			Version:        batchCheckpointVersion,
			BatchFile:      redactCredentialText(abs),
			ContentSHA256:  contentDigest,
			TotalSteps:     len(lines),
			CompletedSteps: doneList,
			UpdatedAt:      checkpointNow().UTC(),
		})
	}

	stopOnError := opts.stopOnError || isAtomicMode()
	executedCount := 0
	resumedSkipped := 0
	successCount := 0
	failed := 0
	stoppedCount := 0
	skipped := 0
	stoppedOnError := false
	failedStep := 0
	steps := make([]batchStepResult, 0, len(lines))

	for i, line := range lines {
		line = strings.TrimSpace(line)
		// Skip empty lines and comments
		if line == "" || strings.HasPrefix(line, "#") {
			continue
		}
		// No line starts after a stop - the stop file, Ctrl+C, the GUI's Stop.
		// A verb that never polls the handler (wipe, secure, probe) would
		// otherwise run whole after the user asked to stop (CLI-04).
		if runStopRequested() {
			var addSkipped int
			steps, addSkipped = appendSkippedBatchLines(lines[i:], steps, VerdictStopped, 16, "stopped")
			skipped += addSkipped
			break
		}
		if guardTimeBudgetExpired() {
			var addSkipped int
			steps, addSkipped = appendSkippedBatchLines(lines[i:], steps, VerdictNotProven, 2, "max-duration limit reached")
			skipped += addSkipped
			break
		}
		args := splitBatchLine(line)
		if len(args) > 0 && isFiledoProgramWord(args[0]) {
			args = args[1:]
		}
		if len(args) == 0 {
			continue
		}
		stepNum := len(steps) + 1
		// The echo repeats the command line, so the same redaction as history
		// applies (invariant 8: no credential on the console either).
		redactedLine := strings.Join(redactCredentialArgs(args), " ")
		if resumeMode && completedSteps[stepNum] {
			resumedSkipped++
			successCount++
			steps = append(steps, batchStepResult{
				Step:      stepNum,
				Command:   redactedLine,
				Verb:      canonicalBatchVerb(args),
				Status:    "resumed-skip",
				Verdict:   string(VerdictDone),
				ExitCode:  0,
				Reason:    "already-completed",
				ElapsedMs: 0,
			})
			fmt.Printf("\n[%d] Resumed (skipped, already completed): %s\n", stepNum, redactedLine)
			continue
		}
		executedCount++
		notef("\n[%d] Executing: %s\n", executedCount, redactedLine)

		step, stepErr := executeBatchStep(stepNum, args)
		steps = append(steps, step)
		if stepErr != nil {
			if step.Verdict == string(VerdictStopped) && step.ExitCode != 0 {
				stoppedCount++
				fmt.Printf("Command %d stopped\n", executedCount)
			} else {
				failed++
				failMsg := step.Message
				if failMsg == "" {
					failMsg = eventSafeErrorMessage(stepErr)
				}
				runItem("failed", redactedLine, failMsg)
				fmt.Printf("Command %d failed%s\n", executedCount, stepEndText(step.ExitCode, step.Reason))
			}
			if stopOnError {
				stoppedOnError = true
				failedStep = stepNum
				if i+1 < len(lines) {
					skipVerdict, skipCode, skipReason := VerdictNotProven, 0, "skipped-after-error"
					if runStopRequested() {
						skipVerdict, skipCode, skipReason = VerdictStopped, 16, "stopped"
					}
					var addSkipped int
					steps, addSkipped = appendSkippedBatchLines(lines[i+1:], steps, skipVerdict, skipCode, skipReason)
					skipped += addSkipped
				}
				break
			}
		} else {
			successCount++
			completedSteps[stepNum] = true
			saveBatchCheckpoint()
		}
	}

	totalCommands := executedCount + resumedSkipped + skipped
	batchNumbers := map[string]interface{}{
		"totalCommands":      totalCommands,
		"successfulCommands": successCount,
		"failedCommands":     failed,
		"skippedCommands":    skipped,
	}
	runNumber("totalCommands", totalCommands)
	runNumber("successfulCommands", successCount)
	runNumber("failedCommands", failed)
	runNumber("skippedCommands", skipped)
	if resumedSkipped > 0 {
		batchNumbers["resumedSteps"] = resumedSkipped
		runNumber("resumedSteps", resumedSkipped)
	}
	if stoppedCount > 0 {
		batchNumbers["stoppedCommands"] = stoppedCount
		runNumber("stoppedCommands", stoppedCount)
	}

	inlineCount := len(steps)
	truncated := false
	moreSteps := 0
	if inlineCount > maxInlineBatchSteps {
		moreSteps = inlineCount - maxInlineBatchSteps
		inlineCount = maxInlineBatchSteps
		truncated = true
	}
	inlineSteps := make([]batchStepResult, inlineCount)
	for i := 0; i < inlineCount; i++ {
		inlineSteps[i] = compactBatchStep(steps[i])
	}
	type batchChildUndo struct {
		runID   int64
		command string
		storage string
		files   int64
		bytes   int64
	}
	var childRuns []batchChildUndo
	var childIDs []int64
	hasNonUndoableStep := false
	if !isDryRun() {
		for _, s := range steps {
			if s.Undo == nil {
				continue
			}
			if s.Undo.Available && s.Undo.RunID > 0 {
				childRuns = append(childRuns, batchChildUndo{
					runID:   s.Undo.RunID,
					command: s.Command,
					storage: s.Undo.Storage,
				})
				childIDs = append(childIDs, s.Undo.RunID)
			} else {
				hasNonUndoableStep = true
			}
		}
	}

	var batchUndoRunID int64
	batchUndoStorage := "none"
	batchUndoable := false
	var atomicBatchReport *atomicRollbackReport
	batchHasAtomicFailure := !isDryRun() && isAtomicMode() && (failed > 0 || stoppedCount > 0 || runStopRequested())

	if batchHasAtomicFailure {
		var revertedTotal int
		var unreverted []atomicUnrevertedItem
		visited := map[int64]bool{}
		for ci := len(childRuns) - 1; ci >= 0; ci-- {
			cr := childRuns[ci]
			st, lerr := loadUndoRun(cr.runID)
			if lerr != nil {
				reason := fmt.Sprintf("cannot load undo run %d (%s): %v", cr.runID, cr.command, lerr)
				unreverted = append(unreverted, atomicUnrevertedItem{Path: cr.command, Status: "failed", Reason: reason})
				runItem("rollback-failed", cr.command, reason)
				continue
			}
			cres := executeUndoRunWithMode(cr.runID, st, visited, true)
			revertedTotal += cres.restored
			unreverted = append(unreverted, cres.unreverted...)
		}
		if hasNonUndoableStep {
			reason := "one or more executed batch steps had no undo journal"
			unreverted = append(unreverted, atomicUnrevertedItem{Path: "non-undoable batch step", Status: "not-undoable", Reason: reason})
			runItem("rollback-failed", "non-undoable batch step", reason)
		}
		clean := len(unreverted) == 0 && !hasNonUndoableStep
		atomicBatchReport = &atomicRollbackReport{
			Enabled:         true,
			RolledBack:      len(childRuns) > 0,
			RollbackClean:   clean,
			RevertedItems:   revertedTotal,
			UnrevertedCount: len(unreverted),
			Unreverted:      unreverted,
		}
		if !clean && len(childRuns) > 0 {
			batchUndoStorage = "in-place"
			var totalChildFiles, totalChildBytes, totalDisplacedBytes int64
			for idx := range childRuns {
				if childRuns[idx].storage == "recycle-bin" {
					batchUndoStorage = "recycle-bin"
				}
				if st, lerr := loadUndoRun(childRuns[idx].runID); lerr == nil {
					sum := summarizeUndoRun(st)
					childRuns[idx].files = sum.Files
					childRuns[idx].bytes = sum.Bytes
					totalChildFiles += sum.Files
					totalChildBytes += sum.Bytes
					if st.Finished != nil {
						totalDisplacedBytes += st.Finished.DisplacedBytes
					}
				}
			}
			if j, jerr := openUndoJournal(undoRunHeader{
				Operation:    "batch",
				Summary:      fmt.Sprintf("batch %s (%d step(s))", filepath.Base(abs), len(childRuns)),
				Undoable:     true,
				Storage:      batchUndoStorage,
				PlannedFiles: totalChildFiles,
				PlannedBytes: totalChildBytes,
			}); jerr == nil {
				lines := make([]undoJournalLine, len(childRuns))
				for idx, cr := range childRuns {
					lines[idx] = undoJournalLine{
						Kind:       undoJournalEntry,
						Seq:        idx + 1,
						Op:         undoOpChildRun,
						Phase:      undoPhaseDone,
						ChildRunID: cr.runID,
						Src:        cr.command,
						FileCount:  cr.files,
						Size:       cr.bytes,
					}
				}
				_ = j.recordEntries(lines)
				_ = j.closeFinish("partial", totalChildFiles, totalChildBytes, totalDisplacedBytes)
				batchUndoRunID = j.runID
				batchUndoable = true
			}
		}
	} else if !isDryRun() && len(childRuns) > 0 && !opts.noUndo {
		batchUndoStorage = "in-place"
		var totalChildFiles, totalChildBytes, totalDisplacedBytes int64
		for idx := range childRuns {
			if childRuns[idx].storage == "recycle-bin" {
				batchUndoStorage = "recycle-bin"
			}
			if st, lerr := loadUndoRun(childRuns[idx].runID); lerr == nil {
				sum := summarizeUndoRun(st)
				childRuns[idx].files = sum.Files
				childRuns[idx].bytes = sum.Bytes
				totalChildFiles += sum.Files
				totalChildBytes += sum.Bytes
				if st.Finished != nil {
					totalDisplacedBytes += st.Finished.DisplacedBytes
				}
			}
		}
		j, jerr := openUndoJournal(undoRunHeader{
			Operation:    "batch",
			Summary:      fmt.Sprintf("batch %s (%d step(s))", filepath.Base(abs), len(childRuns)),
			Undoable:     true,
			Storage:      batchUndoStorage,
			PlannedFiles: totalChildFiles,
			PlannedBytes: totalChildBytes,
		})
		if jerr == nil {
			lines := make([]undoJournalLine, len(childRuns))
			for idx, cr := range childRuns {
				lines[idx] = undoJournalLine{
					Kind:       undoJournalEntry,
					Seq:        idx + 1,
					Op:         undoOpChildRun,
					Phase:      undoPhaseDone,
					ChildRunID: cr.runID,
					Src:        cr.command,
					FileCount:  cr.files,
					Size:       cr.bytes,
				}
			}
			_ = j.recordEntries(lines)
			batchStatus := "completed"
			if stoppedCount > 0 || runStopRequested() {
				batchStatus = "stopped"
			} else if failed > 0 {
				batchStatus = "partial"
			}
			_ = j.closeFinish(batchStatus, totalChildFiles, totalChildBytes, totalDisplacedBytes)
			batchUndoRunID = j.runID
			batchUndoable = true
		}
	}

	data := map[string]interface{}{
		"batchFile":  redactCredentialText(abs),
		"steps":      inlineSteps,
		"totalSteps": len(steps),
		"truncated":  truncated,
	}
	if isDryRun() {
		data["dryRun"] = true
	}
	if resumedSkipped > 0 {
		data["resumed"] = true
	}
	if stoppedOnError {
		data["stoppedOnError"] = true
		data["failedStep"] = failedStep
	}
	if moreSteps > 0 {
		data["moreSteps"] = moreSteps
	}
	if isDryRun() && isAtomicMode() {
		data["atomic"] = map[string]interface{}{"enabled": true, "dryRun": true}
	} else if atomicBatchReport != nil {
		data["atomic"] = *atomicBatchReport
		data["artifactsRemaining"] = !atomicBatchReport.RollbackClean
	} else if !isDryRun() && isAtomicMode() && failed == 0 && stoppedCount == 0 && !runStopRequested() {
		data["atomic"] = atomicRollbackReport{Enabled: true, RolledBack: false, RollbackClean: true}
	}
	if batchUndoable && batchUndoRunID > 0 {
		data["runId"] = batchUndoRunID
		data["childUndoRunIds"] = childIDs
		data["undoable"] = true
		data["storage"] = batchUndoStorage
		if hasNonUndoableStep {
			data["partialUndo"] = true
		}
	} else if !isDryRun() && ((opts.noUndo && len(childRuns) > 0) || hasNonUndoableStep) {
		data["undoable"] = false
		data["storage"] = "none"
	}
	runSetData(data)
	runBatchSteps(steps)
	if atomicBatchReport != nil {
		if atomicBatchReport.RollbackClean {
			clearRunReceiptItems()
		}
		recordAtomicRollbackOutcome(*atomicBatchReport, batchUndoRunID, batchUndoStorage)
	} else if batchUndoable && batchUndoRunID > 0 {
		runNumber("runId", batchUndoRunID)
		runUndo(true, batchUndoStorage, batchUndoRunID)
	} else if !isDryRun() && ((opts.noUndo && len(childRuns) > 0) || hasNonUndoableStep) {
		runUndo(false, "none", 0)
	}

	if detailPath != "" {
		doc := batchDetailDocument{
			SchemaVersion: SchemaVersion,
			Command:       "batch",
			BatchFile:     redactCredentialText(abs),
			Numbers:       batchNumbers,
			TotalSteps:    len(steps),
			Steps:         steps,
		}
		if err := writeBatchDetailFile(detailPath, opts.overwrite, doc); err != nil {
			historyLogger.SetError(err)
			return err
		}
		runDetailFile(detailPath)
	}

	if skipped > 0 {
		if stoppedOnError {
			fmt.Printf("\nStopped on error at step %d: %d remaining command(s) skipped.\n", failedStep, skipped)
		} else {
			fmt.Printf("\nStopped: %d of the remaining command lines were not run.\n", skipped)
		}
		historyLogger.SetResult("skippedCommands", skipped)
	}
	fmt.Printf("\nBatch execution complete: %d/%d commands succeeded\n", successCount, totalCommands)
	if batchUndoable && batchUndoRunID > 0 {
		fmt.Printf("Batch undo run %d: links %d undoable step(s); roll back in reverse order with: filedo undo %d\n",
			batchUndoRunID, len(childRuns), batchUndoRunID)
	} else if !isDryRun() && opts.noUndo && len(childRuns) > 0 {
		fmt.Println("Batch undo handle skipped (--no-undo/--permanent).")
	}

	historyLogger.SetResult("totalCommands", totalCommands)
	historyLogger.SetResult("successfulCommands", successCount)
	historyLogger.SetResult("failedCommands", failed)

	batchIncomplete := failed > 0 || stoppedCount > 0 || skipped > 0 || runStopRequested() || guardTimeBudgetExpired()
	if !isDryRun() {
		if !batchIncomplete {
			removeCheckpoint(cpPath)
		} else if atomicBatchReport != nil && atomicBatchReport.RollbackClean {
			removeCheckpoint(cpPath)
		} else {
			if len(completedSteps) > 0 {
				saveBatchCheckpoint()
			}
			recordResumeNext("Re-run the batch with --resume to skip completed steps and continue from the first incomplete step.")
		}
	}

	if guardTimeBudgetExpired() && !runStopRequested() {
		berr := guardBudgetErr(fmt.Sprintf("ran %d of %d command(s) (%d succeeded, %d skipped)", executedCount, totalCommands, successCount, skipped))
		historyLogger.SetError(berr)
		return berr
	}
	if failed > 0 {
		// The lines recorded their own failures; this sentence is for the
		// history entry of the batch as a whole.
		historyLogger.SetError(fmt.Errorf("batch execution failed: %d out of %d commands failed", failed, totalCommands))
		return nil
	}
	historyLogger.SetSuccess()
	return nil
}

// batchLines decodes a batch file: UTF-8 with or without a byte-order mark,
// or UTF-16 (little- or big-endian) with one - the default of PowerShell 5.1's
// Out-File (CLI-14).
//
// A line in a Windows code page is kept as it is and refused where it would run
// (lineIsUTF8): a comment in such a list does no harm.
func batchLines(raw []byte) ([]string, error) {
	var text string
	switch {
	case bytes.HasPrefix(raw, []byte{0xEF, 0xBB, 0xBF}):
		text = string(raw[3:])
	case bytes.HasPrefix(raw, []byte{0xFF, 0xFE}), bytes.HasPrefix(raw, []byte{0xFE, 0xFF}):
		be := raw[0] == 0xFE
		body := raw[2:]
		if len(body)%2 != 0 {
			return nil, fmt.Errorf("a UTF-16 file with an odd number of bytes")
		}
		u := make([]uint16, len(body)/2)
		for i := range u {
			if be {
				u[i] = uint16(body[2*i])<<8 | uint16(body[2*i+1])
			} else {
				u[i] = uint16(body[2*i+1])<<8 | uint16(body[2*i])
			}
		}
		text = string(utf16.Decode(u))
	default:
		text = string(raw)
	}
	text = strings.TrimPrefix(text, "\ufeff")
	return strings.Split(strings.ReplaceAll(text, "\r\n", "\n"), "\n"), nil
}

// lineIsUTF8 says whether the names in a line can be read. Splitting it into words
// has already turned the bytes of a code page into U+FFFD.
func lineIsUTF8(line string) bool {
	return utf8.ValidString(line) && !strings.ContainsRune(line, utf8.RuneError)
}

const notUTF8Text = "the line is not UTF-8 text, so its names cannot be read; save the list as UTF-8 and run it again"

// splitBatchLine splits one line by the rules cmd.exe hands a program its
// arguments with (CommandLineToArgvW / the MSVC runtime): whitespace separates;
// double quotes group and are removed; 2n backslashes before a quote become n
// and the quote is special, 2n+1 become n and a literal quote; a doubled quote
// inside quotes is a literal quote; any other backslash is literal. So a path
// with spaces can be written, and `p:"hunter2"` seals `hunter2`, exactly as
// the same line typed at a prompt (CLI-14).
func splitBatchLine(line string) []string {
	var args []string
	var cur strings.Builder
	inArg, inQuote := false, false
	r := []rune(line)
	for i := 0; i < len(r); i++ {
		c := r[i]
		switch {
		case c == '\\':
			n := 0
			for i < len(r) && r[i] == '\\' {
				n++
				i++
			}
			if i < len(r) && r[i] == '"' {
				cur.WriteString(strings.Repeat(`\`, n/2))
				if n%2 == 1 {
					cur.WriteRune('"')
				} else {
					inQuote = !inQuote
				}
			} else {
				cur.WriteString(strings.Repeat(`\`, n))
				i--
			}
			inArg = true
		case c == '"':
			if inQuote && i+1 < len(r) && r[i+1] == '"' {
				cur.WriteRune('"')
				i++
			} else {
				inQuote = !inQuote
			}
			inArg = true
		case (c == ' ' || c == '\t') && !inQuote:
			if inArg {
				args = append(args, cur.String())
				cur.Reset()
				inArg = false
			}
		default:
			cur.WriteRune(c)
			inArg = true
		}
	}
	if inArg {
		args = append(args, cur.String())
	}
	return args
}

// isFiledoProgramWord recognises a leading program name on a batch line -
// `filedo`, `filedo.exe`, `.\filedo.exe`, `C:\Tools\FileDO.EXE` - compared by
// base name and without regard to case (CLI-14).
func isFiledoProgramWord(w string) bool {
	base := strings.ToLower(filepath.Base(strings.ReplaceAll(w, "/", `\`)))
	return base == "filedo" || base == "filedo.exe"
}
