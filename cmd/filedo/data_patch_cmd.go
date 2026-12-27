//go:build windows

package main

import (
	"bytes"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"strings"
	"syscall"
	"time"

	"filedo/fsx"
	"filedo/structdata"
)

// Phase B structured-data CLI (FILEDO-1231):
//
//	filedo data patch <file> (--set <path>=<value> | --delete <path> | --ops <json|@file>)..
//	                  [--string] [--create] [--dry-run] [--no-undo]
//	                  [--format json|xml|ini|csv] [--encoding <name>] [--retry-locked <dur>]
//	                  [--delimiter <char|tab>] [--no-header] [--json] [nohist]

type dataPatchOpts struct {
	dataCommonOpts
	ops         []structdata.PatchOp
	forceString bool
	create      bool
	noUndo      bool
}

type rawDataPatchOpJSON struct {
	Op          string          `json:"op,omitempty"`
	Kind        string          `json:"kind,omitempty"`
	Path        string          `json:"path"`
	Value       json.RawMessage `json:"value,omitempty"`
	ForceString bool            `json:"forceString,omitempty"`
}

type rawDataPatchOpsWrapper struct {
	Ops []rawDataPatchOpJSON `json:"ops"`
}

func splitDataPatchSet(raw string) (path, val string, err error) {
	var quote byte
	escaped := false
	eqIdx := -1
	for i := 0; i < len(raw); i++ {
		ch := raw[i]
		if quote != 0 {
			if escaped {
				escaped = false
				continue
			}
			if ch == '\\' {
				escaped = true
				continue
			}
			if ch == quote {
				quote = 0
			}
			continue
		}
		if ch == '"' || ch == '\'' {
			quote = ch
			continue
		}
		if ch == '=' {
			eqIdx = i
			break
		}
	}
	if eqIdx < 0 {
		return "", "", exitClassf(10, "data patch: --set expects <path>=<value>, got %q", raw)
	}
	path = strings.TrimSpace(raw[:eqIdx])
	if path == "" {
		return "", "", exitClassf(10, "data patch: --set path cannot be empty in %q", raw)
	}
	return path, raw[eqIdx+1:], nil
}

func parseDataPatchOpsSpec(raw string) ([]structdata.PatchOp, error) {
	var payload []byte
	if strings.HasPrefix(raw, "@") {
		fileArg := strings.TrimSpace(raw[1:])
		if fileArg == "" {
			return nil, exitClassf(10, "data patch: --ops @<file> requires a file path")
		}
		opsPath, err := resolveDataFilePath(fileArg)
		if err != nil {
			return nil, err
		}
		info, serr := inspectStat(opsPath)
		if serr != nil {
			return nil, preRunError(fmt.Errorf("data patch: ops file %q cannot be opened: %w", opsPath, serr))
		}
		if info.IsDir() {
			return nil, exitClassf(10, "data patch: ops file %q is a folder", opsPath)
		}
		if info.Size() > maxStructDataDocBytes {
			return nil, &jsonRefusalError{
				code:   10,
				reason: reasonFileTooLarge,
				err:    fmt.Errorf("data patch refused ops file %q: exceeds limit %s", opsPath, formatBytesInt64(maxStructDataDocBytes)),
			}
		}
		if inspectStopped() {
			return nil, errRunStopped
		}
		b, rerr := os.ReadFile(opsPath)
		if rerr != nil {
			return nil, rerr
		}
		payload = bytes.TrimPrefix(b, []byte{0xEF, 0xBB, 0xBF})
	} else {
		payload = []byte(raw)
	}

	trimmed := bytes.TrimSpace(payload)
	if len(trimmed) == 0 {
		return nil, exitClassf(10, "data patch: --ops JSON is empty")
	}

	var items []rawDataPatchOpJSON
	switch trimmed[0] {
	case '[':
		dec := json.NewDecoder(bytes.NewReader(trimmed))
		dec.DisallowUnknownFields()
		if err := dec.Decode(&items); err != nil {
			return nil, &jsonRefusalError{code: 10, reason: reasonBadArgument, err: fmt.Errorf("data patch: invalid --ops JSON array: %w", err)}
		}
	case '{':
		var wrap rawDataPatchOpsWrapper
		dec := json.NewDecoder(bytes.NewReader(trimmed))
		dec.DisallowUnknownFields()
		if err := dec.Decode(&wrap); err != nil {
			return nil, &jsonRefusalError{code: 10, reason: reasonBadArgument, err: fmt.Errorf("data patch: invalid --ops JSON object: %w", err)}
		}
		if wrap.Ops == nil {
			return nil, &jsonRefusalError{code: 10, reason: reasonBadArgument, err: errors.New("data patch: --ops JSON object must contain an \"ops\" array")}
		}
		items = wrap.Ops
	default:
		return nil, &jsonRefusalError{code: 10, reason: reasonBadArgument, err: errors.New("data patch: --ops must be a JSON array or {\"ops\":[...]} object")}
	}
	if len(items) == 0 {
		return nil, exitClassf(10, "data patch: --ops contains no operations")
	}

	out := make([]structdata.PatchOp, 0, len(items))
	for i, it := range items {
		k1 := strings.ToLower(strings.TrimSpace(it.Op))
		k2 := strings.ToLower(strings.TrimSpace(it.Kind))
		if k1 != "" && k2 != "" && k1 != k2 {
			return nil, exitClassf(10, "data patch: --ops[%d] has conflicting op %q and kind %q", i, it.Op, it.Kind)
		}
		kind := k1
		if kind == "" {
			kind = k2
		}
		if kind != "set" && kind != "delete" {
			return nil, exitClassf(10, "data patch: --ops[%d] unsupported op %q (supported: set, delete)", i, kind)
		}
		p := strings.TrimSpace(it.Path)
		if p == "" {
			return nil, exitClassf(10, "data patch: --ops[%d] path cannot be empty", i)
		}
		op := structdata.PatchOp{Kind: kind, Path: p}
		if kind == "set" {
			vr := bytes.TrimSpace(it.Value)
			if len(vr) == 0 {
				return nil, exitClassf(10, "data patch: --ops[%d] set operation requires a \"value\" field", i)
			}
			if vr[0] == '"' {
				var s string
				if err := json.Unmarshal(vr, &s); err != nil {
					return nil, exitClassf(10, "data patch: --ops[%d] invalid string value: %v", i, err)
				}
				op.Value = s
				op.ForceString = true
			} else {
				if !json.Valid(vr) {
					return nil, exitClassf(10, "data patch: --ops[%d] invalid JSON value", i)
				}
				op.Value = string(vr)
				op.ForceString = it.ForceString
			}
		}
		out = append(out, op)
	}
	return out, nil
}

func parseDataPatchArgs(args []string) (*dataPatchOpts, error) {
	o := &dataPatchOpts{}
	var pos []string
	endOpts := false
	for i := 0; i < len(args); i++ {
		tok := args[i]
		if !endOpts && tok == "--" {
			endOpts = true
			continue
		}
		if !endOpts {
			if isNoHistToken(tok) {
				continue
			}
			key, inlineVal, hasEq := splitFlagToken(tok)
			if ok, err := parseDataCSVFlag(&o.dataCommonOpts, args, &i, key, inlineVal, hasEq); ok {
				if err != nil {
					return nil, err
				}
				continue
			}
			switch key {
			case "--set", "-set":
				v, err := consumeFlagValue(args, &i, key, inlineVal, hasEq)
				if err != nil {
					return nil, err
				}
				p, val, err := splitDataPatchSet(v)
				if err != nil {
					return nil, err
				}
				o.ops = append(o.ops, structdata.PatchOp{Kind: "set", Path: p, Value: val})
				continue
			case "--delete", "-delete":
				v, err := consumeFlagValue(args, &i, key, inlineVal, hasEq)
				if err != nil {
					return nil, err
				}
				p := strings.TrimSpace(v)
				if p == "" {
					return nil, exitClassf(10, "data patch: %s path cannot be empty", key)
				}
				o.ops = append(o.ops, structdata.PatchOp{Kind: "delete", Path: p})
				continue
			case "--ops", "-ops":
				v, err := consumeFlagValue(args, &i, key, inlineVal, hasEq)
				if err != nil {
					return nil, err
				}
				parsed, err := parseDataPatchOpsSpec(v)
				if err != nil {
					return nil, err
				}
				o.ops = append(o.ops, parsed...)
				continue
			case "--string", "-string":
				if hasEq {
					return nil, exitClassf(10, "%s does not take a value", key)
				}
				o.forceString = true
				continue
			case "--create", "-create":
				if hasEq {
					return nil, exitClassf(10, "%s does not take a value", key)
				}
				o.create = true
				continue
			case "--no-undo", "-no-undo":
				if hasEq {
					return nil, exitClassf(10, "%s does not take a value", key)
				}
				o.noUndo = true
				continue
			case "--format", "-format":
				v, err := consumeFlagValue(args, &i, key, inlineVal, hasEq)
				if err != nil {
					return nil, err
				}
				f, err := parseDataFormatFlag(v)
				if err != nil {
					return nil, err
				}
				if f == string(structdata.FormatJSONL) {
					return nil, &jsonRefusalError{
						code:   10,
						reason: reasonBadArgument,
						err:    errors.New("data patch does not support JSONL format; use 'filedo data append' instead"),
					}
				}
				o.format = f
				continue
			case "--encoding", "-encoding":
				v, err := consumeFlagValue(args, &i, key, inlineVal, hasEq)
				if err != nil {
					return nil, err
				}
				canon, _, err := resolveDataEncoding(v)
				if err != nil {
					return nil, err
				}
				if canon == "" {
					return nil, exitClassf(10, "--encoding value cannot be empty")
				}
				o.encoding = canon
				continue
			}
			if strings.HasPrefix(tok, "-") {
				return nil, exitClassf(10, "unknown option %q for data patch", tok)
			}
		}
		pos = append(pos, tok)
	}
	if err := refuseSplattedNohist(pos); err != nil {
		return nil, err
	}
	if len(pos) != 1 {
		return nil, exitClassf(10, "data patch requires one file path: filedo data patch <file> (--set <path>=<value> | --delete <path> | --ops <json|@file>).. [--string] [--create] [--dry-run] [--no-undo] [--format json|xml|ini|csv] [--encoding <name>] [--delimiter <char|tab>] [--no-header] [--retry-locked <dur>] [--json] [nohist]")
	}
	if len(o.ops) == 0 {
		return nil, exitClassf(10, "data patch requires at least one operation: --set <path>=<value>, --delete <path>, or --ops <json|@file>")
	}
	if o.forceString {
		for i := range o.ops {
			if o.ops[i].Kind == "set" {
				o.ops[i].ForceString = true
			}
		}
	}
	o.target = pos[0]
	return o, nil
}

func mapDataPatchError(err error) error {
	mapped := mapStructDataError(err)
	if mapped == nil {
		return nil
	}
	if errors.Is(mapped, errRunStopped) {
		return mapped
	}
	var jr *jsonRefusalError
	if errors.As(mapped, &jr) {
		return mapped
	}
	var ec *exitClassError
	if errors.As(mapped, &ec) {
		return mapped
	}
	var errno syscall.Errno
	if errors.Is(err, os.ErrNotExist) || errors.Is(err, os.ErrPermission) || errors.As(err, &errno) {
		return mapped
	}
	return &jsonRefusalError{code: 10, reason: reasonBadArgument, err: err}
}

// dataPatchBeforeCommitCheck is a test seam run immediately before the
// pre-commit change check to simulate an external concurrent modification.
var dataPatchBeforeCommitCheck func(path string)

func runDataPatch(o *dataPatchOpts) error {
	if inspectStopped() {
		return errRunStopped
	}
	abs, err := normalizeWriteTextTarget(o.target)
	if err != nil {
		return err
	}
	if !isDryRun() {
		releaseTurn, lerr := acquireEditTurns(inspectContext(), []string{abs})
		if lerr != nil {
			return lerr
		}
		defer releaseTurn()
	}
	if _, err := validateWriteTextTarget(o.target, abs, true); err != nil {
		return err
	}
	info, err := inspectStat(abs)
	if err != nil {
		return preRunError(fmt.Errorf("data patch: %q cannot be opened: %w", abs, err))
	}
	origMtime := fsx.ModTimeOf(info)
	if info.IsDir() {
		return exitClassf(10, "data patch: %q is a folder; pass a file path", abs)
	}
	format, err := structdata.DetectFormat(abs, o.format)
	if err != nil {
		return mapDataPatchError(err)
	}
	if format == structdata.FormatJSONL {
		return &jsonRefusalError{
			code:   10,
			reason: reasonBadArgument,
			err:    fmt.Errorf("data patch does not support JSONL files; use 'filedo data append %q' instead", abs),
		}
	}
	if format != structdata.FormatCSV && (o.delimiter != 0 || o.noHeader) {
		return &jsonRefusalError{
			code:   10,
			reason: reasonBadArgument,
			err:    fmt.Errorf("--delimiter and --no-header apply to CSV only, not %s", format),
		}
	}
	if info.Size() > maxStructDataDocBytes {
		return &jsonRefusalError{
			code:   10,
			reason: reasonFileTooLarge,
			err: fmt.Errorf("data patch refused %q: file size %s exceeds maximum limit %s",
				abs, formatBytesInt64(info.Size()), formatBytesInt64(maxStructDataDocBytes)),
		}
	}

	lr := activeLockRetry()
	retry := time.Duration(-1) // default fail fast
	if lr.Budget > 0 {
		retry = lr.Budget
	}

	runStep("plan", fmt.Sprintf("Planning patch for %s", abs))
	plan, perr := structdata.PlanPatchWithOptions(abs, format, o.encoding, o.ops, structdata.PatchOptions{
		Create:      o.create,
		RetryLocked: retry,
		CSV:         o.csvOptions(),
	})
	if perr != nil {
		var mk *structdata.MissingKeyError
		if errors.As(perr, &mk) {
			runData("missingSegment", mk.Segment)
			if len(mk.Available) > 0 {
				runData("available", mk.Available)
			}
		}
		return mapDataPatchError(perr)
	}

	diffText := ""
	if plan.Changed {
		diffText = structdata.FormatDiff(plan.Hunks)
	}

	runData("path", abs)
	runData("format", string(plan.Format))
	runData("encoding", plan.Meta.Encoding)
	runData("bom", plan.Meta.BOM)
	runData("opsApplied", plan.OpsApplied)
	runData("origBytes", plan.OrigBytes)
	runData("newBytes", plan.NewBytes)
	runNumber("opsApplied", plan.OpsApplied)
	runNumber("origBytes", plan.OrigBytes)
	runNumber("newBytes", plan.NewBytes)

	if isDryRun() {
		runData("dryRun", true)
		runData("changed", plan.Changed)
		if plan.Changed {
			runNumber("changed", 1)
			runData("diff", diffText)
			runData("hunks", plan.Hunks)
			fmt.Printf("Dry run: would patch %s (%d op(s), %d -> %d bytes)\n%s",
				abs, plan.OpsApplied, plan.OrigBytes, plan.NewBytes, diffText)
		} else {
			runNumber("changed", 0)
			fmt.Printf("No changes (dry run): %s\n", abs)
		}
		return nil
	}

	if !plan.Changed {
		runData("dryRun", false)
		runData("changed", false)
		runNumber("changed", 0)
		fmt.Printf("No changes: %s\n", abs)
		return nil
	}

	if inspectStopped() {
		return errRunStopped
	}

	runStep("apply", fmt.Sprintf("Applying patch to %s", abs))
	partial, err := fsx.CreatePartialUnique(abs)
	if err != nil {
		return err
	}
	defer partial.Abort()

	if _, werr := writeAllBytes(partial, plan.NewContent); werr != nil {
		return fmt.Errorf("cannot write staged patch for %q: %w", abs, werr)
	}
	if kerr := partial.StandInFor(abs); kerr != nil {
		return fmt.Errorf("cannot keep what belongs to %q: %w", abs, kerr)
	}
	if inspectStopped() {
		return errRunStopped
	}
	if dataPatchBeforeCommitCheck != nil {
		dataPatchBeforeCommitCheck(abs)
	}
	curInfo, cerr := os.Lstat(abs)
	if cerr != nil {
		if errors.Is(cerr, os.ErrNotExist) {
			return &jsonRefusalError{
				code:   12,
				reason: reasonSourceChanged,
				err:    fmt.Errorf("target %q disappeared during preparation; aborted without modifying the file", abs),
			}
		}
		return fmt.Errorf("target %q disappeared before commit: %w", abs, cerr)
	}
	if curInfo.Size() != info.Size() || !fsx.ModTimeOf(curInfo).Equal(origMtime) {
		return &jsonRefusalError{
			code:   12,
			reason: reasonSourceChanged,
			err:    fmt.Errorf("target %q changed on disk during preparation; aborted without modifying the file", abs),
		}
	}

	newSize := int64(len(plan.NewContent))
	origSize := int64(plan.OrigBytes)
	newSha256 := sha256HexBytes(plan.NewContent)
	volRoot, _ := volumeRootForUndoPath(abs)

	if !o.noUndo && envNoRecycle() {
		o.noUndo = true
	}
	useUndo := !o.noUndo
	if useUndo {
		ok, _, rerr := checkRecyclePreflight(map[string]int64{volRoot: origSize})
		if rerr != nil || !ok {
			useUndo = false
		}
	}

	ctx := inspectContext()
	var runID int64
	storage := "none"

	if useUndo {
		storage = "recycle-bin"
		j, jerr := openUndoJournal(undoRunHeader{
			Operation:    "data patch",
			Summary:      fmt.Sprintf("data patch %s", abs),
			Undoable:     true,
			Storage:      storage,
			PlannedFiles: 1,
			PlannedBytes: newSize,
		})
		if jerr != nil {
			return fmt.Errorf("cannot open undo journal: %w", jerr)
		}
		runID = j.runID

		if werr := j.recordEntry(undoJournalLine{
			Seq:        1,
			Op:         undoOpReplace,
			Phase:      undoPhaseIntent,
			Src:        abs,
			Dst:        abs,
			Size:       origSize,
			Mtime:      formatUndoTime(info.ModTime()),
			Mode:       uint32(info.Mode().Perm()),
			FileCount:  1,
			VolumeRoot: volRoot,
		}); werr != nil {
			_ = j.closeFinish("failed", 0, 0, 0)
			return werr
		}

		rec, rerr := recycleWithLockRetry(ctx, abs)
		if rerr != nil {
			_ = j.recordEntry(undoJournalLine{Seq: 1, Op: undoOpReplace, Phase: undoPhaseAborted})
			_ = j.closeFinish("failed", 0, 0, 0)
			return fmt.Errorf("cannot move %q to Recycle Bin: %w", abs, rerr)
		}
		_ = j.recordEntry(undoJournalLine{
			Seq:         1,
			Op:          undoOpReplace,
			Phase:       undoPhaseRecycled,
			VolumeRoot:  rec.VolumeRoot,
			RecycleInfo: rec.InfoPath,
			RecycleData: rec.DataPath,
		})

		if cerr := commitPartialPastOpenTarget(ctx, partial, abs, time.Time{}, false, nil); cerr != nil {
			partial.Abort()
			if !fileExists(abs) {
				_ = restoreRecycleWithLockRetry(ctx, rec, abs)
			}
			_ = j.closeFinish("failed", 0, 0, origSize)
			return fmt.Errorf("cannot commit %q: %w", abs, cerr)
		}

		var newMtime time.Time
		if ninfo, nerr := os.Lstat(abs); nerr == nil {
			newMtime = ninfo.ModTime()
		}
		// Recycled entry above is already on disk; with the new file in place the next start marks the item done.
		_ = j.recordCompletions([]undoJournalLine{{
			Seq:       1,
			Op:        undoOpReplace,
			Phase:     undoPhaseDone,
			NewSize:   newSize,
			NewMtime:  formatUndoTime(newMtime),
			NewSha256: newSha256,
		}})
		_ = j.closeFinish("completed", 1, newSize, origSize)
	} else {
		if rerr := replaceOriginalPastOpenTarget(ctx, partial, abs, time.Time{}); rerr != nil {
			return fmt.Errorf("cannot replace %q: %w", abs, rerr)
		}
	}

	runNumber("changed", 1)
	if useUndo {
		runNumber("runId", runID)
		runData("runId", runID)
	}
	runData("dryRun", false)
	runData("changed", true)
	runData("undoable", useUndo)
	runData("storage", storage)
	runData("diff", diffText)
	runUndo(useUndo, storage, runID)

	if useUndo {
		fmt.Printf("run %d: patched %s (%d op(s)), can be undone with: filedo undo %d\n", runID, abs, plan.OpsApplied, runID)
	} else {
		fmt.Printf("Patched %s (%d op(s))\n", abs, plan.OpsApplied)
	}
	return nil
}
