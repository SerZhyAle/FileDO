//go:build windows

package main

import (
	"bytes"
	"context"
	"encoding/base64"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"time"
	"unicode/utf8"

	"filedo/fsx"
)

// CLI --host write and undo routing (FILEDO-1798).
//
// Routes replace-text, write-text, copy (and --map-from -> copy_batch), move
// (and --map-from -> move_batch), delete, and undo (list and restore) to the
// configured remote computer's MCP tools.
//
// Guarantees:
//   - Remote target paths are forwarded verbatim without local os.Stat or Abs.
//   - The shared read-only folder guard (FILEDO-1794) runs before every
//     mutating remote call (including undo <run-id> restore) regardless of any
//     flag (--yes, -y, --force, --replace, --permanent, --dry-run,
//     --allow-missing, --create-parents).
//   - Mutating calls and undo restore use retryOnDrop=false; mid-change drops
//     emit FILEDO-1796's structured unknown-state answer (status: "unknown",
//     exitCode: 15, retried: false, never "done", never retried).
//   - Local history records strictly one entry per call via
//     recordRemoteWriteHistory with Host and actual remote target summary.

type remoteWriteSpec struct {
	command       string
	historyOp     string
	toolName      string
	toolArgs      map[string]json.RawMessage
	targetSummary string
	paramsSummary map[string]interface{}
	retryOnDrop   bool
	noHist        bool
	guard         func(ctx context.Context, host remoteHost, pool *remoteMCPPool) error
	postGuardErr  error
}

func remoteCheckUnsupportedCrossCuttingFlag(command, hostName, key string) error {
	switch key {
	case "--plan-out", "-plan-out",
		"--receipt", "-receipt",
		"--atomic", "-atomic",
		"--resume", "-resume",
		"--reset", "-reset",
		"--retry-locked", "-retry-locked",
		"--turbo", "-turbo",
		"--background", "-background",
		"--verified", "-verified":
		return remoteUsageError(command, hostName, "%s is not supported with --host %q on %s", key, hostName, command)
	}
	return nil
}

func remoteFullHostCommand(hostName string, rawArgs []string) string {
	parts := make([]string, 0, len(rawArgs)+3)
	parts = append(parts, "filedo", "--host", hostName)
	parts = append(parts, rawArgs...)
	return strings.Join(redactCredentialArgs(parts), " ")
}

func remoteRecordWriteEntry(hostName string, spec remoteWriteSpec, fullCmd string, elapsedMs int64, exitCode int, verdict, reason, errMsg, summary string, results map[string]interface{}, noHist bool) {
	_ = recordRemoteWriteHistory(remoteWriteHistoryRecord{
		Host:        hostName,
		Command:     spec.command,
		Target:      spec.targetSummary,
		Operation:   spec.historyOp,
		FullCommand: fullCmd,
		Parameters:  spec.paramsSummary,
		Results:     results,
		Summary:     summary,
		ExitCode:    exitCode,
		Verdict:     verdict,
		Reason:      reason,
		ErrorMsg:    errMsg,
		ElapsedMs:   elapsedMs,
		NoHistory:   noHist,
	})
}

func remoteWriteErrorMeta(err error) (exitCode int, reason string) {
	exitCode = failureExitCode(err)
	if exitCode == 0 {
		exitCode = 2
	}
	reason = jsonRefusalReason(err)
	return exitCode, reason
}

func remoteDispatchWrite(spec remoteWriteSpec, rawArgs []string, hostName string, hl *HistoryLogger, batch bool) error {
	started := time.Now()
	// Disable HistoryLogger before any remoteFail/SetCommand call so hl.Finish()
	// leaves hl.touched false even after dispatch.go restores hl.enabled.
	origHistEnabled := hl != nil && hl.enabled
	if hl != nil {
		hl.enabled = false
	}
	noHist := spec.noHist || noHistoryFlag || !origHistEnabled
	if spec.historyOp == "" {
		spec.historyOp = spec.command
	}
	fullCmd := remoteFullHostCommand(hostName, rawArgs)

	pool := remoteCLIClientFactory()
	defer pool.Close()

	// Validate host before opening any connection so unknown hosts fail with
	// exit class 10 immediately and make zero remote calls.
	host, herr := pool.lookupHost(hostName)
	if herr != nil {
		cliErr := remoteMCPErrorToCLI(hostName, herr)
		return remoteFail(spec.command, hostName, rawArgs, hl, cliErr)
	}
	setRunHost(host.Name)
	fullCmd = remoteFullHostCommand(host.Name, rawArgs)
	if host.Kind == remoteHostKindAndroid {
		if spec.command == "copy" || spec.command == "move" || spec.command == "delete" {
			cfg, cfgErr := loadRemoteHosts()
			if cfgErr != nil {
				return remoteFail(spec.command, host.Name, rawArgs, hl, remoteUsageError(spec.command, host.Name, "%v", cfgErr))
			}
			ctx := inspectContext()
			hookRes := runDeviceHostHookForHost(ctx, &cfg, host)
			if hookRes.Refused {
				return cliRefuseForeignDeviceLease(spec.command, host.Name, rawArgs, hookRes.Warning, hl, batch)
			}
			runner := defaultADBRunnerFactory(cfg)
			opt := adbWriteOptions{
				NoHistory:   noHist,
				Origin:      "cli",
				FullCommand: fullCmd,
				Command:     spec.command,
			}
			ans, _ := dispatchADBWriteTool(ctx, runner, host, spec.toolName, spec.toolArgs, opt)
			hookRes = runDeviceHostHookPostADB(ctx, &cfg, host, ans.Host, hookRes)
			return emitAndroidMachineAnswer(spec.command, host.Name, rawArgs, ans, hl, batch, hookRes.Warning)
		}
		return androidRefuseCommand(spec.command, host.Name, hl, rawArgs)
	}

	ctx := inspectContext()

	// Run the shared read-only folder guard unconditionally before any remote
	// mutating call (no flag lifts a refusal).
	if spec.guard != nil {
		if gerr := spec.guard(ctx, host, pool); gerr != nil {
			elapsedMs := time.Since(started).Milliseconds()
			code, reason := remoteWriteErrorMeta(gerr)
			remoteRecordWriteEntry(host.Name, spec, fullCmd, elapsedMs, code, string(VerdictNotProven), reason, gerr.Error(), "", nil, noHist)
			return remoteFail(spec.command, host.Name, rawArgs, hl, gerr)
		}
	}

	if spec.postGuardErr != nil {
		elapsedMs := time.Since(started).Milliseconds()
		code, reason := remoteWriteErrorMeta(spec.postGuardErr)
		remoteRecordWriteEntry(host.Name, spec, fullCmd, elapsedMs, code, string(VerdictNotProven), reason, spec.postGuardErr.Error(), "", nil, noHist)
		return remoteFail(spec.command, host.Name, rawArgs, hl, spec.postGuardErr)
	}

	hookRes := runDeviceHostHookForHost(ctx, nil, host)
	if hookRes.Refused {
		elapsedMs := time.Since(started).Milliseconds()
		remoteRecordWriteEntry(host.Name, spec, fullCmd, elapsedMs, 10, string(VerdictNotProven), reasonConflict, hookRes.Warning.Message, "", nil, noHist)
		return cliRefuseForeignDeviceLease(spec.command, host.Name, rawArgs, hookRes.Warning, nil, batch)
	}

	res, cerr := pool.callTool(ctx, host.Name, spec.toolName, spec.toolArgs, spec.retryOnDrop)
	elapsedMs := time.Since(started).Milliseconds()
	if cerr != nil {
		var re *remoteMCPError
		if !spec.retryOnDrop && errors.As(cerr, &re) && re.Kind == remoteErrTransportDrop {
			ans := remoteUnknownDropMachineAnswer(spec.command, host.Name, re)
			if elapsedMs >= 0 {
				ans.ElapsedMs = elapsedMs
			}
			remoteRecordWriteEntry(host.Name, spec, fullCmd, elapsedMs, ans.ExitCode, ans.Verdict, ans.Reason, ans.Message, ans.Message, map[string]interface{}{
				"remoteState": remoteStateUnknown,
				"retried":     false,
			}, noHist)
			return emitRemoteUnknownDrop(spec.command, host.Name, rawArgs, ans, batch, hookRes.Warning)
		}
		cliErr := remoteMCPErrorToCLI(host.Name, cerr)
		code, reason := remoteWriteErrorMeta(cliErr)
		remoteRecordWriteEntry(host.Name, spec, fullCmd, elapsedMs, code, string(VerdictNotProven), reason, cliErr.Error(), "", nil, noHist)
		return remoteFail(spec.command, host.Name, rawArgs, hl, cliErr)
	}

	return emitRemoteWriteToolResult(spec, host.Name, fullCmd, rawArgs, res, elapsedMs, noHist, batch, hookRes.Warning)
}

func emitRemoteUnknownDrop(command, hostName string, rawArgs []string, ans machineAnswer, batch bool, warn *deviceLeaseWarning) error {
	if batch {
		printDeviceLeaseWarningStderr(warn)
		if !quietMode {
			fmt.Printf("Host: %s\n%s\nResult: %s [host: %s] | %s%s\n", hostName, ans.Message, command, hostName, ans.Verdict, stepEndText(ans.ExitCode, ans.Reason))
		}
		return exitClassf(ans.ExitCode, "%s", ans.Message)
	}
	beginRun(runActs, command, hostName, rawArgs)
	if jsonOutputMode && jsonAnswerOut != nil {
		ans.DeviceLeaseWarning = warn
		b, err := json.Marshal(ans)
		if err == nil {
			b = append(b, '\n')
			_, _ = jsonAnswerOut.Write(b)
		}
	} else {
		printDeviceLeaseWarningStderr(warn)
		fmt.Printf("Host: %s\n", hostName)
		fmt.Printf("%s\n", ans.Message)
		if !quietMode {
			fmt.Printf("Result: %s [host: %s] | %s%s\n", command, hostName, ans.Verdict, stepEndText(ans.ExitCode, ans.Reason))
		}
	}
	currentRun.mu.Lock()
	currentRun.finished = true
	currentRun.mu.Unlock()
	EmitResultEvent(ans.Verdict, nil, nil, nil)
	setExitCode(ans.ExitCode)
	finishRunCard(ans.Verdict, ans.ExitCode, ans.Reason)
	return errLineFailed
}

func emitRemoteWriteToolResult(spec remoteWriteSpec, hostName, fullCmd string, rawArgs []string, res remoteMCPResult, elapsedMs int64, noHist, batch bool, warn *deviceLeaseWarning) error {
	if len(res.StructuredContent) == 0 {
		detail := remoteContentText(res.Content)
		if detail == "" {
			detail = "remote server returned no structured answer"
		}
		cliErr := exitClassf(2, "remote computer %q: %s", hostName, detail)
		remoteRecordWriteEntry(hostName, spec, fullCmd, elapsedMs, 2, string(VerdictNotProven), "", cliErr.Error(), "", nil, noHist)
		return remoteFail(spec.command, hostName, rawArgs, nil, cliErr)
	}
	tagged, ok := tagRemoteJSONHost(res.StructuredContent, res.Host)
	if !ok {
		tagged = res.StructuredContent
	}
	var meta remoteAnswerMeta
	if err := json.Unmarshal(tagged, &meta); err != nil {
		cliErr := exitClassf(2, "remote computer %q returned unreadable JSON: %v", hostName, err)
		remoteRecordWriteEntry(hostName, spec, fullCmd, elapsedMs, 2, string(VerdictNotProven), "", cliErr.Error(), "", nil, noHist)
		return remoteFail(spec.command, hostName, rawArgs, nil, cliErr)
	}
	if meta.Command == "" {
		meta.Command = spec.command
	}
	if res.IsError && meta.ExitCode == 0 {
		meta.ExitCode = 2
	}
	if meta.Verdict == "" {
		if meta.ExitCode == 0 {
			meta.Verdict = string(VerdictDone)
		} else {
			meta.Verdict = string(VerdictNotProven)
		}
	}
	errMsg := ""
	if meta.ExitCode != 0 {
		errMsg = meta.Message
	}
	remoteRecordWriteEntry(hostName, spec, fullCmd, elapsedMs, meta.ExitCode, meta.Verdict, meta.Reason, errMsg, meta.Message, meta.Numbers, noHist)

	if batch {
		printDeviceLeaseWarningStderr(warn)
		if !quietMode {
			printRemoteHumanSummary(hostName, meta)
		}
		if meta.ExitCode != 0 {
			return remoteBatchError(hostName, meta)
		}
		return nil
	}

	beginRun(runActs, meta.Command, hostName, rawArgs)
	if jsonOutputMode && jsonAnswerOut != nil {
		outJSON := tagged
		if warn != nil {
			if withWarn, wok := attachDeviceLeaseWarningJSON(outJSON, warn); wok {
				outJSON = withWarn
			}
		}
		line := bytes.TrimSpace(outJSON)
		var buf bytes.Buffer
		buf.Write(line)
		buf.WriteByte('\n')
		_, _ = jsonAnswerOut.Write(buf.Bytes())
	} else {
		printDeviceLeaseWarningStderr(warn)
		printRemoteHumanSummary(hostName, meta)
	}
	currentRun.mu.Lock()
	currentRun.finished = true
	currentRun.mu.Unlock()
	EmitResultEvent(meta.Verdict, meta.Numbers, nil, nil)
	setExitCode(meta.ExitCode)
	finishRunCard(meta.Verdict, meta.ExitCode, meta.Reason)
	if meta.ExitCode != 0 {
		return errLineFailed
	}
	return nil
}

// --- replace-text ---

func remoteHandleReplaceText(rawArgs, rest []string, hostName string, hl *HistoryLogger, batch bool) error {
	spec, err := remoteBuildReplaceTextSpec(hostName, rest)
	if err != nil {
		return remoteFailWriteParse("replace-text", hostName, rawArgs, hl, err)
	}
	return remoteDispatchWrite(spec, rawArgs, hostName, hl, batch)
}

func remoteFailWriteParse(command, hostName string, rawArgs []string, hl *HistoryLogger, err error) error {
	if hl != nil {
		hl.enabled = false
	}
	return remoteFail(command, hostName, rawArgs, hl, err)
}

func remoteBuildReplaceTextSpec(hostName string, args []string) (remoteWriteSpec, error) {
	const cmd = "replace-text"
	var (
		targets   []string
		oldText   string
		hasOld    bool
		oldFile   string
		newText   string
		hasNew    bool
		newFile   string
		pairsArg  string
		regex     bool
		expect    textExpectRule
		expectSet bool
		dryRun    = activeDryRun().DryRun
		encoding  string
		endings   string
		noHist    bool
		endOpts   bool
	)
	for i := 0; i < len(args); i++ {
		tok := args[i]
		if !endOpts && tok == "--" {
			endOpts = true
			continue
		}
		if !endOpts {
			if isNoHistToken(tok) {
				noHist = true
				continue
			}
			key, inlineVal, hasEq := splitFlagToken(tok)
			if uerr := remoteCheckUnsupportedCrossCuttingFlag(cmd, hostName, key); uerr != nil {
				return remoteWriteSpec{}, uerr
			}
			switch key {
			case "--pairs", "-pairs", "--pairs-file", "-pairs-file":
				v, err := remoteConsumeNonEmpty(args, &i, key, inlineVal, hasEq, hostName, cmd)
				if err != nil {
					return remoteWriteSpec{}, err
				}
				pairsArg = v
				continue
			case "--old", "-old":
				v, err := consumeFlagValue(args, &i, key, inlineVal, hasEq)
				if err != nil {
					return remoteWriteSpec{}, remoteUsageError(cmd, hostName, "%v", err)
				}
				oldText, hasOld = v, true
				continue
			case "--old-file", "-old-file":
				v, err := remoteConsumeNonEmpty(args, &i, key, inlineVal, hasEq, hostName, cmd)
				if err != nil {
					return remoteWriteSpec{}, err
				}
				oldFile = v
				continue
			case "--new", "-new":
				v, err := consumeFlagValue(args, &i, key, inlineVal, hasEq)
				if err != nil {
					return remoteWriteSpec{}, remoteUsageError(cmd, hostName, "%v", err)
				}
				newText, hasNew = v, true
				continue
			case "--new-file", "-new-file":
				v, err := remoteConsumeNonEmpty(args, &i, key, inlineVal, hasEq, hostName, cmd)
				if err != nil {
					return remoteWriteSpec{}, err
				}
				newFile = v
				continue
			case "--regex", "-regex", "--pattern", "-pattern":
				if hasEq {
					return remoteWriteSpec{}, remoteUsageError(cmd, hostName, "%s does not take a value", key)
				}
				regex = true
				continue
			case "--expect", "-expect", "--count", "-count":
				v, err := remoteConsumeNonEmpty(args, &i, key, inlineVal, hasEq, hostName, cmd)
				if err != nil {
					return remoteWriteSpec{}, err
				}
				r, rerr := parseExpectValue(v)
				if rerr != nil {
					return remoteWriteSpec{}, remoteUsageError(cmd, hostName, "%v", rerr)
				}
				expect, expectSet = r, true
				continue
			case "--all", "-all", "--every", "-every":
				if hasEq {
					return remoteWriteSpec{}, remoteUsageError(cmd, hostName, "%s does not take a value", key)
				}
				expect, expectSet = textExpectRule{Every: true}, true
				continue
			case "--dry-run", "-dry-run", "--trial", "-trial", "--preview", "-preview", "-n":
				if hasEq {
					return remoteWriteSpec{}, remoteUsageError(cmd, hostName, "%s does not take a value", key)
				}
				dryRun = true
				continue
			case "--encoding", "-encoding":
				v, err := remoteConsumeNonEmpty(args, &i, key, inlineVal, hasEq, hostName, cmd)
				if err != nil {
					return remoteWriteSpec{}, err
				}
				canon, _, eerr := resolveExplicitEncoding(v)
				if eerr != nil {
					return remoteWriteSpec{}, remoteUsageError(cmd, hostName, "%v", eerr)
				}
				encoding = canon
				continue
			case "--line-endings", "-line-endings":
				v, err := remoteConsumeLineEndings(args, &i, key, inlineVal, hasEq, hostName, cmd)
				if err != nil {
					return remoteWriteSpec{}, err
				}
				endings = v
				continue
			case "--no-undo", "-no-undo", "--permanent", "-permanent":
				if hasEq {
					return remoteWriteSpec{}, remoteUsageError(cmd, hostName, "%s does not take a value", key)
				}
				// Remote MCP replace_text always runs with --no-undo.
				continue
			}
			if strings.HasPrefix(tok, "-") {
				return remoteWriteSpec{}, remoteUsageError(cmd, hostName, "option %q is not supported with --host %q on %s", tok, hostName, cmd)
			}
		}
		if err := mcpCheckRemotePath(tok, false); err != nil {
			return remoteWriteSpec{}, remoteUsageError(cmd, hostName, "%v", err)
		}
		targets = append(targets, tok)
	}
	if len(targets) == 0 {
		return remoteWriteSpec{}, remoteUsageError(cmd, hostName, "replace-text requires at least one target file or wildcard pattern")
	}

	fallbackExpect := textExpectRule{Count: 1}
	if expectSet {
		fallbackExpect = expect
	}
	var (
		pairs    []map[string]interface{}
		allRegex bool
	)
	if endings == "" || pairsArg != "" || hasOld || oldFile != "" || hasNew || newFile != "" {
		var perr error
		pairs, allRegex, perr = remoteLoadReplacePairs(hostName, pairsArg, hasOld, oldText, oldFile, hasNew, newText, newFile, encoding, regex, fallbackExpect)
		if perr != nil {
			return remoteWriteSpec{}, perr
		}
	}
	toolArgs := make(map[string]json.RawMessage)
	if err := remoteSetJSON(toolArgs, "paths", targets); err != nil {
		return remoteWriteSpec{}, err
	}
	if len(pairs) > 0 {
		if err := remoteSetJSON(toolArgs, "pairs", pairs); err != nil {
			return remoteWriteSpec{}, err
		}
	}
	if endings != "" {
		if err := remoteSetJSON(toolArgs, "line-endings", endings); err != nil {
			return remoteWriteSpec{}, err
		}
	}
	if allRegex {
		if err := remoteSetJSON(toolArgs, "regex", true); err != nil {
			return remoteWriteSpec{}, err
		}
	}
	if dryRun {
		if err := remoteSetJSON(toolArgs, "dry-run", true); err != nil {
			return remoteWriteSpec{}, err
		}
	}
	params := map[string]interface{}{"pairCount": len(pairs)}
	if endings != "" {
		params["lineEndings"] = endings
	}
	if allRegex {
		params["regex"] = true
	}
	if dryRun {
		params["dryRun"] = true
	}
	return remoteWriteSpec{
		command:       cmd,
		historyOp:     cmd,
		toolName:      "replace_text",
		toolArgs:      toolArgs,
		targetSummary: summarizeTargetList(targets),
		paramsSummary: params,
		retryOnDrop:   false,
		noHist:        noHist,
		guard: func(ctx context.Context, host remoteHost, pool *remoteMCPPool) error {
			return guardRemoteWildcardTargets(ctx, host, pool, cmd, false, targets...)
		},
	}, nil
}

// remoteConsumeLineEndings reads the value of --line-endings of a --host call.
func remoteConsumeLineEndings(args []string, i *int, key, inlineVal string, hasEq bool, hostName, cmd string) (string, error) {
	v, err := remoteConsumeNonEmpty(args, i, key, inlineVal, hasEq, hostName, cmd)
	if err != nil {
		return "", err
	}
	choice, err := parseLineEndings(v)
	if err != nil {
		return "", remoteUsageError(cmd, hostName, "%v", err)
	}
	return choice, nil
}

func remoteLoadReplacePairs(hostName, pairsArg string, hasOld bool, oldText, oldFile string, hasNew bool, newText, newFile, encoding string, regex bool, fallback textExpectRule) ([]map[string]interface{}, bool, error) {
	const cmd = "replace-text"
	if pairsArg == "" {
		if !hasOld && oldFile == "" {
			return nil, false, remoteUsageError(cmd, hostName, "replace-text requires --pairs or --old/--new")
		}
		if !hasNew && newFile == "" {
			return nil, false, remoteUsageError(cmd, hostName, "replace-text requires --new or --new-file")
		}
		resolvedOld := oldText
		if !hasOld {
			var err error
			if resolvedOld, err = decodeOptionTextFile("--old-file", oldFile, encoding); err != nil {
				return nil, false, remoteUsageError(cmd, hostName, "%v", err)
			}
		}
		if resolvedOld == "" {
			return nil, false, remoteUsageError(cmd, hostName, "--old text must not be empty")
		}
		resolvedNew := newText
		if !hasNew {
			var err error
			if resolvedNew, err = decodeOptionTextFile("--new-file", newFile, encoding); err != nil {
				return nil, false, remoteUsageError(cmd, hostName, "%v", err)
			}
		}
		pair := map[string]interface{}{"old": resolvedOld, "new": resolvedNew}
		if fallback.Every {
			pair["expect"] = "all"
		} else if fallback.Count != 1 {
			pair["expect"] = fallback.Count
		}
		return []map[string]interface{}{pair}, regex, nil
	}

	if hasOld || oldFile != "" || hasNew || newFile != "" {
		return nil, false, remoteUsageError(cmd, hostName, "do not combine --pairs with --old/--new/--old-file/--new-file")
	}
	var (
		rawPairs []rawTextPairJSON
		baseDir  string
	)
	if info, statErr := os.Lstat(pairsArg); statErr == nil {
		if info.IsDir() {
			return nil, false, remoteUsageError(cmd, hostName, "pairs path %q is a folder, expected a JSON file", pairsArg)
		}
		if info.Size() > maxTextReplaceFileBytes {
			return nil, false, remoteUsageError(cmd, hostName, "pairs file %q is too large", pairsArg)
		}
		raw, rerr := os.ReadFile(pairsArg)
		if rerr != nil {
			return nil, false, rerr
		}
		var perr error
		if rawPairs, perr = remoteParsePairsJSON(hostName, pairsArg, raw); perr != nil {
			return nil, false, perr
		}
		baseDir = filepath.Dir(pairsArg)
	} else {
		trimmed := strings.TrimSpace(strings.TrimPrefix(pairsArg, "\xef\xbb\xbf"))
		if len(trimmed) == 0 || (trimmed[0] != '[' && trimmed[0] != '{') {
			return nil, false, remoteUsageError(cmd, hostName, "cannot read pairs file %q: %v", pairsArg, statErr)
		}
		var perr error
		if rawPairs, perr = remoteParsePairsJSON(hostName, "inline --pairs", []byte(trimmed)); perr != nil {
			return nil, false, perr
		}
		baseDir, _ = os.Getwd()
	}

	out := make([]map[string]interface{}, 0, len(rawPairs))
	for i, rp := range rawPairs {
		m := strings.ToLower(strings.TrimSpace(rp.Mode))
		if m != "" && m != "literal" && m != "exact" && m != "regex" && m != "pattern" {
			return nil, false, remoteUsageError(cmd, hostName, "pairs[%d]: mode %q is not supported with --host %q on replace-text", i, rp.Mode, hostName)
		}
		if rp.Line != nil || rp.Lines != "" || rp.From != nil || rp.To != nil {
			return nil, false, remoteUsageError(cmd, hostName, "pairs[%d]: line operations are not supported with --host %q on replace-text", i, hostName)
		}
		pairRegex := regex || rp.Regex || m == "regex" || m == "pattern"
		if pairRegex != regex && i > 0 {
			return nil, false, remoteUsageError(cmd, hostName, "mixed literal and regex pairs are not supported with --host %q on replace-text", hostName)
		}
		if i == 0 && pairRegex && !regex {
			regex = true
		}
		expRule, err := parseJSONExpect(rp.Expect, fallback)
		if err != nil {
			return nil, false, remoteUsageError(cmd, hostName, "pairs[%d]: %v", i, err)
		}
		oVal, hasO, err := resolvePairTextField(i, "old", rp.Old, rp.OldFile, baseDir, encoding)
		if err != nil || !hasO || oVal == "" {
			if err != nil {
				return nil, false, remoteUsageError(cmd, hostName, "%v", err)
			}
			return nil, false, remoteUsageError(cmd, hostName, "pairs[%d]: non-empty \"old\" text is required", i)
		}
		nVal, hasN, err := resolvePairTextField(i, "new", rp.New, rp.NewFile, baseDir, encoding)
		if err != nil || !hasN {
			if err != nil {
				return nil, false, remoteUsageError(cmd, hostName, "%v", err)
			}
			return nil, false, remoteUsageError(cmd, hostName, "pairs[%d]: \"new\" text is required", i)
		}
		pair := map[string]interface{}{"old": oVal, "new": nVal}
		if expRule.Every {
			pair["expect"] = "all"
		} else if expRule.Count != 1 {
			pair["expect"] = expRule.Count
		}
		out = append(out, pair)
	}
	return out, regex, nil
}

func remoteParsePairsJSON(hostName, label string, raw []byte) ([]rawTextPairJSON, error) {
	trimmed := bytes.TrimSpace(bytes.TrimPrefix(raw, []byte{0xEF, 0xBB, 0xBF}))
	if len(trimmed) == 0 {
		return nil, remoteUsageError("replace-text", hostName, "%s is empty", label)
	}
	var pairs []rawTextPairJSON
	switch trimmed[0] {
	case '[':
		if err := json.Unmarshal(trimmed, &pairs); err != nil {
			return nil, remoteUsageError("replace-text", hostName, "%s is not a valid JSON array: %v", label, err)
		}
	case '{':
		var obj map[string]json.RawMessage
		if err := json.Unmarshal(trimmed, &obj); err != nil {
			return nil, remoteUsageError("replace-text", hostName, "%s is not a valid JSON object: %v", label, err)
		}
		if _, hasPairs := obj["pairs"]; hasPairs {
			var wrap rawTextPairsWrapper
			if err := json.Unmarshal(trimmed, &wrap); err != nil {
				return nil, remoteUsageError("replace-text", hostName, "%s is not a valid pairs object: %v", label, err)
			}
			pairs = wrap.Pairs
		} else if hasAnyInlinePairKey(obj) {
			var single rawTextPairJSON
			if err := json.Unmarshal(trimmed, &single); err != nil {
				return nil, remoteUsageError("replace-text", hostName, "%s is not a valid pair object: %v", label, err)
			}
			pairs = []rawTextPairJSON{single}
		} else {
			return nil, remoteUsageError("replace-text", hostName, "%s must be a JSON array or {\"pairs\":[...]}", label)
		}
	default:
		return nil, remoteUsageError("replace-text", hostName, "%s must be a JSON array or {\"pairs\":[...]}", label)
	}
	if len(pairs) == 0 {
		return nil, remoteUsageError("replace-text", hostName, "%s contains no replacement pairs", label)
	}
	return pairs, nil
}

// --- write-text ---

func remoteHandleWriteText(rawArgs, rest []string, hostName string, hl *HistoryLogger, batch bool) error {
	spec, err := remoteBuildWriteTextSpec(hostName, rest)
	if err != nil {
		return remoteFailWriteParse("write-text", hostName, rawArgs, hl, err)
	}
	return remoteDispatchWrite(spec, rawArgs, hostName, hl, batch)
}

func remoteBuildWriteTextSpec(hostName string, args []string) (remoteWriteSpec, error) {
	const cmd = "write-text"
	var (
		targets       []string
		hasText       bool
		textVal       string
		fromStdin     bool
		replaceFlag   bool
		appendFlag    bool
		encoding      string
		bomFlag       bool
		base64Flag    bool
		createParents bool
		ifChanged     bool
		expectVersion string
		endings       string
		writesFrom    string
		dryRun        = activeDryRun().DryRun
		noHist        bool
		endOpts       bool
	)
	for i := 0; i < len(args); i++ {
		tok := args[i]
		if !endOpts && tok == "--" {
			endOpts = true
			continue
		}
		if !endOpts {
			if isNoHistToken(tok) {
				noHist = true
				continue
			}
			key, inlineVal, hasEq := splitFlagToken(tok)
			if uerr := remoteCheckUnsupportedCrossCuttingFlag(cmd, hostName, key); uerr != nil {
				return remoteWriteSpec{}, uerr
			}
			switch key {
			case "--text", "-text":
				v, err := consumeFlagValue(args, &i, key, inlineVal, hasEq)
				if err != nil {
					return remoteWriteSpec{}, remoteUsageError(cmd, hostName, "%v", err)
				}
				hasText, textVal = true, v
				continue
			case "--writes-from", "-writes-from":
				v, err := remoteConsumeNonEmpty(args, &i, key, inlineVal, hasEq, hostName, cmd)
				if err != nil {
					return remoteWriteSpec{}, err
				}
				writesFrom = v
				continue
			case "--stdin", "-stdin":
				if hasEq {
					return remoteWriteSpec{}, remoteUsageError(cmd, hostName, "%s does not take a value", key)
				}
				fromStdin = true
				continue
			case "--replace", "-replace":
				if hasEq {
					return remoteWriteSpec{}, remoteUsageError(cmd, hostName, "%s does not take a value", key)
				}
				replaceFlag = true
				continue
			case "--append", "-append":
				if hasEq {
					return remoteWriteSpec{}, remoteUsageError(cmd, hostName, "%s does not take a value", key)
				}
				appendFlag = true
				continue
			case "--encoding", "-encoding":
				v, err := remoteConsumeNonEmpty(args, &i, key, inlineVal, hasEq, hostName, cmd)
				if err != nil {
					return remoteWriteSpec{}, err
				}
				canon, _, eerr := resolveExplicitEncoding(v)
				if eerr != nil {
					return remoteWriteSpec{}, remoteUsageError(cmd, hostName, "%v", eerr)
				}
				encoding = canon
				continue
			case "--bom", "-bom":
				if hasEq {
					return remoteWriteSpec{}, remoteUsageError(cmd, hostName, "%s does not take a value", key)
				}
				bomFlag = true
				continue
			case "--base64", "-base64":
				if hasEq {
					return remoteWriteSpec{}, remoteUsageError(cmd, hostName, "%s does not take a value", key)
				}
				base64Flag = true
				continue
			case "--create-parents", "-create-parents", "--mkdir", "-p":
				if hasEq {
					return remoteWriteSpec{}, remoteUsageError(cmd, hostName, "%s does not take a value", key)
				}
				createParents = true
				continue
			case "--if-changed", "-if-changed":
				if hasEq {
					return remoteWriteSpec{}, remoteUsageError(cmd, hostName, "%s does not take a value", key)
				}
				ifChanged = true
				continue
			case "--line-endings", "-line-endings":
				v, err := remoteConsumeLineEndings(args, &i, key, inlineVal, hasEq, hostName, cmd)
				if err != nil {
					return remoteWriteSpec{}, err
				}
				endings = v
				continue
			case "--expect-version", "-expect-version":
				if expectVersion != "" {
					return remoteWriteSpec{}, remoteUsageError(cmd, hostName, "%s cannot be specified more than once", key)
				}
				v, err := remoteConsumeNonEmpty(args, &i, key, inlineVal, hasEq, hostName, cmd)
				if err != nil {
					return remoteWriteSpec{}, err
				}
				normVer, verr := parseExpectVersion(v)
				if verr != nil {
					return remoteWriteSpec{}, remoteUsageError(cmd, hostName, "%v", verr)
				}
				expectVersion = normVer
				continue
			case "--dry-run", "-dry-run", "--trial", "-trial", "--preview", "-preview":
				if hasEq {
					return remoteWriteSpec{}, remoteUsageError(cmd, hostName, "%s does not take a value", key)
				}
				dryRun = true
				continue
			case "--at", "-at", "--truncate", "-truncate":
				return remoteWriteSpec{}, remoteUsageError(cmd, hostName, "%s is not supported with --host %q on %s", key, hostName, cmd)
			}
			if strings.HasPrefix(tok, "-") {
				return remoteWriteSpec{}, remoteUsageError(cmd, hostName, "option %q is not supported with --host %q on %s", tok, hostName, cmd)
			}
		}
		if err := mcpCheckRemotePath(tok, false); err != nil {
			return remoteWriteSpec{}, remoteUsageError(cmd, hostName, "%v", err)
		}
		targets = append(targets, tok)
	}

	toolArgs := make(map[string]json.RawMessage)
	var guardPaths []string
	params := make(map[string]interface{})

	if writesFrom != "" {
		if len(targets) > 0 || hasText || fromStdin || appendFlag || base64Flag || expectVersion != "" {
			return remoteWriteSpec{}, remoteUsageError(cmd, hostName, "--writes-from cannot be combined with a target path, --text, --stdin, --append, --base64, or --expect-version")
		}
		writes, paths, werr := remoteLoadWriteManifest(hostName, writesFrom, replaceFlag, encoding, bomFlag)
		if werr != nil {
			return remoteWriteSpec{}, werr
		}
		if err := remoteSetJSON(toolArgs, "writes", writes); err != nil {
			return remoteWriteSpec{}, err
		}
		guardPaths = paths
		params["itemCount"] = len(writes)
	} else {
		if len(targets) != 1 {
			return remoteWriteSpec{}, remoteUsageError(cmd, hostName, "write-text requires exactly one target file path or --writes-from")
		}
		if hasText == fromStdin {
			return remoteWriteSpec{}, remoteUsageError(cmd, hostName, "write-text requires exactly one of --text or --stdin")
		}
		if replaceFlag && appendFlag {
			return remoteWriteSpec{}, remoteUsageError(cmd, hostName, "write-text: --replace and --append cannot be used together")
		}
		if base64Flag && endings != "" {
			return remoteWriteSpec{}, remoteUsageError(cmd, hostName, "write-text: --base64 writes bytes as they are and cannot be combined with --line-endings")
		}
		target := targets[0]
		if strings.HasSuffix(target, `\`) || strings.HasSuffix(target, "/") {
			return remoteWriteSpec{}, remoteUsageError(cmd, hostName, "write-text target %q ends with a path separator", target)
		}
		mode := "create"
		if replaceFlag {
			mode = "replace"
		} else if appendFlag {
			mode = "append"
		}
		payloadText := textVal
		sendBase64 := base64Flag
		if fromStdin {
			raw, _, rerr := readWriteTextPayload(&writeTextOpts{fromStdin: true, base64: base64Flag}, maxWriteTextBytes)
			if rerr != nil {
				return remoteWriteSpec{}, remoteUsageError(cmd, hostName, "%v", rerr)
			}
			if base64Flag {
				payloadText = base64.StdEncoding.EncodeToString(raw)
			} else if utf8.Valid(raw) {
				payloadText = string(raw)
			} else {
				return remoteWriteSpec{}, remoteUsageError(cmd, hostName, "stdin is not valid UTF-8; pass --base64 for raw bytes")
			}
		}
		if encoding != "" || bomFlag {
			// Single-item writes[] carries encoding/bom through mcp_write_text.go cleanly.
			item := map[string]interface{}{"path": target, "mode": mode}
			if sendBase64 {
				item["base64"] = payloadText
			} else {
				item["text"] = payloadText
			}
			if encoding != "" {
				item["encoding"] = encoding
			}
			if bomFlag {
				item["bom"] = true
			}
			if expectVersion != "" {
				item["expect-version"] = expectVersion
			}
			if err := remoteSetJSON(toolArgs, "writes", []map[string]interface{}{item}); err != nil {
				return remoteWriteSpec{}, err
			}
		} else {
			if err := remoteSetJSON(toolArgs, "path", target); err != nil {
				return remoteWriteSpec{}, err
			}
			if sendBase64 {
				if err := remoteSetJSON(toolArgs, "base64", payloadText); err != nil {
					return remoteWriteSpec{}, err
				}
			} else {
				if err := remoteSetJSON(toolArgs, "text", payloadText); err != nil {
					return remoteWriteSpec{}, err
				}
			}
			if err := remoteSetJSON(toolArgs, "mode", mode); err != nil {
				return remoteWriteSpec{}, err
			}
			if expectVersion != "" {
				if err := remoteSetJSON(toolArgs, "expect-version", expectVersion); err != nil {
					return remoteWriteSpec{}, err
				}
			}
		}
		guardPaths = []string{target}
		params["mode"] = mode
		if expectVersion != "" {
			params["expectVersion"] = expectVersion
		}
	}
	if createParents {
		if err := remoteSetJSON(toolArgs, "create-parents", true); err != nil {
			return remoteWriteSpec{}, err
		}
		params["createParents"] = true
	}
	if ifChanged {
		if err := remoteSetJSON(toolArgs, "if-changed", true); err != nil {
			return remoteWriteSpec{}, err
		}
		params["ifChanged"] = true
	}
	if endings != "" {
		if err := remoteSetJSON(toolArgs, "line-endings", endings); err != nil {
			return remoteWriteSpec{}, err
		}
		params["lineEndings"] = endings
	}
	var postGuardErr error
	if dryRun {
		postGuardErr = remoteUsageError(cmd, hostName, "--dry-run is not supported with --host %q on %s", hostName, cmd)
	}
	return remoteWriteSpec{
		command:       cmd,
		historyOp:     cmd,
		toolName:      "write_text",
		toolArgs:      toolArgs,
		targetSummary: summarizeTargetList(guardPaths),
		paramsSummary: params,
		retryOnDrop:   false,
		noHist:        noHist,
		postGuardErr:  postGuardErr,
		guard: func(ctx context.Context, host remoteHost, pool *remoteMCPPool) error {
			return guardRemoteWriteTargets(ctx, host, pool, cmd, guardPaths...)
		},
	}, nil
}

func remoteLoadWriteManifest(hostName, source string, defaultReplace bool, defaultEncoding string, defaultBOM bool) ([]map[string]interface{}, []string, error) {
	const cmd = "write-text"
	raw, err := readWriteManifest(source)
	if err != nil {
		return nil, nil, remoteUsageError(cmd, hostName, "%v", err)
	}
	var writes []map[string]interface{}
	var paths []string
	for lineIdx, rawLine := range bytes.Split(raw, []byte{'\n'}) {
		trimmed := bytes.TrimSpace(rawLine)
		if len(trimmed) == 0 {
			continue
		}
		row, perr := parseWriteManifestLine(trimmed)
		if perr != nil {
			return nil, nil, remoteUsageError(cmd, hostName, "manifest line %d: %v", lineIdx+1, perr)
		}
		if cerr := mcpCheckRemotePath(row.path, false); cerr != nil {
			return nil, nil, remoteUsageError(cmd, hostName, "manifest line %d: %v", lineIdx+1, cerr)
		}
		item := map[string]interface{}{"path": row.path}
		if row.isDir {
			item["kind"] = "dir"
		} else {
			if row.isBase64 {
				item["base64"] = row.content
			} else {
				item["text"] = row.content
			}
			mode := row.mode
			if mode == "" && defaultReplace {
				mode = "replace"
			}
			if mode != "" {
				item["mode"] = mode
			}
			enc := row.encoding
			if enc == "" {
				enc = defaultEncoding
			}
			if enc != "" {
				item["encoding"] = enc
			}
			if row.bom != nil {
				item["bom"] = *row.bom
			} else if defaultBOM {
				item["bom"] = true
			}
			if row.expectVersion != "" {
				item["expect-version"] = row.expectVersion
			}
		}
		writes = append(writes, item)
		paths = append(paths, row.path)
	}
	if len(writes) == 0 {
		return nil, nil, remoteUsageError(cmd, hostName, "write-text manifest %q contains no entries", source)
	}
	return writes, paths, nil
}

// --- copy / move (and --map-from -> copy_batch / move_batch) ---

func remoteHandleCopyMove(isMove bool, rawArgs, rest []string, hostName string, hl *HistoryLogger, batch bool) error {
	spec, err := remoteBuildCopyMoveSpec(isMove, hostName, rest)
	if err != nil {
		cmd := "copy"
		if isMove {
			cmd = "move"
		}
		return remoteFailWriteParse(cmd, hostName, rawArgs, hl, err)
	}
	return remoteDispatchWrite(spec, rawArgs, hostName, hl, batch)
}

func remoteBuildCopyMoveSpec(isMove bool, hostName string, args []string) (remoteWriteSpec, error) {
	return remoteBuildCopyMoveSpecFor(isMove, false, hostName, args)
}

func remoteBuildCopyMoveSpecFor(isMove, isAndroid bool, hostName string, args []string) (remoteWriteSpec, error) {
	checkPath := func(p string) error {
		if isAndroid {
			return mcpCheckAndroidPath(p, !isMove)
		}
		return mcpCheckRemotePath(p, false)
	}
	cmd := "copy"
	toolName := "copy"
	batchTool := "copy_batch"
	if isMove {
		cmd = "move"
		toolName = "move"
		batchTool = "move_batch"
	}
	var (
		pos           []string
		mapFrom       string
		createParents bool
		replaceFlag   bool
		verifySHA256  bool
		yesFlag       bool
		dryRun        = activeDryRun().DryRun
		targetMode    copyTargetMode
		explicitDst   string
		noHist        bool
		endOpts       bool
	)
	for i := 0; i < len(args); i++ {
		tok := args[i]
		if !endOpts && tok == "--" {
			endOpts = true
			continue
		}
		if !endOpts {
			if isNoHistToken(tok) {
				noHist = true
				continue
			}
			low := strings.ToLower(tok)
			if low == "replace" {
				replaceFlag = true
				continue
			}
			key, inlineVal, hasEq := splitFlagToken(tok)
			if uerr := remoteCheckUnsupportedCrossCuttingFlag(cmd, hostName, key); uerr != nil {
				return remoteWriteSpec{}, uerr
			}
			switch key {
			case mapFromFlag, mapPairsFromFlag:
				v, err := remoteConsumeNonEmpty(args, &i, key, inlineVal, hasEq, hostName, cmd)
				if err != nil {
					return remoteWriteSpec{}, err
				}
				if mapFrom != "" {
					return remoteWriteSpec{}, remoteUsageError(cmd, hostName, "%s may be specified only once", mapFromFlag)
				}
				mapFrom = v
				continue
			case createParentsFlag:
				if hasEq {
					return remoteWriteSpec{}, remoteUsageError(cmd, hostName, "%s does not take a value", key)
				}
				createParents = true
				continue
			case verifySha256Flag:
				if hasEq {
					return remoteWriteSpec{}, remoteUsageError(cmd, hostName, "%s does not take a value", key)
				}
				verifySHA256 = true
				continue
			case "--replace", "-replace":
				if hasEq {
					return remoteWriteSpec{}, remoteUsageError(cmd, hostName, "%s does not take a value", key)
				}
				replaceFlag = true
				continue
			case "--yes", "-y", "--force", "/y":
				if hasEq {
					return remoteWriteSpec{}, remoteUsageError(cmd, hostName, "%s does not take a value", key)
				}
				yesFlag = true
				continue
			case "--permanent", "--no-undo":
				if hasEq {
					return remoteWriteSpec{}, remoteUsageError(cmd, hostName, "%s does not take a value", key)
				}
				// Remote MCP copy/move tools already run with --permanent.
				continue
			case copyIntoFlag, "-into":
				if isMove {
					return remoteWriteSpec{}, remoteUsageError(cmd, hostName, "%s is not supported with --host %q on move; end the destination folder with a trailing backslash instead", key, hostName)
				}
				on, val, perr := parseCopyTargetFlagValue(key, inlineVal, hasEq)
				if perr != nil {
					return remoteWriteSpec{}, remoteUsageError(cmd, hostName, "%v", perr)
				}
				if on {
					if targetMode == copyTargetExact {
						return remoteWriteSpec{}, remoteUsageError(cmd, hostName, "--into and --to cannot be combined; use --into for a destination folder or --to for an exact target path")
					}
					if val != "" {
						if explicitDst != "" {
							return remoteWriteSpec{}, remoteUsageError(cmd, hostName, "%s may specify a destination path only once", key)
						}
						if err := checkPath(val); err != nil {
							return remoteWriteSpec{}, remoteUsageError(cmd, hostName, "%v", err)
						}
						explicitDst = val
					}
					targetMode = copyTargetInto
				}
				continue
			case copyToFlag, "-to":
				if isMove {
					return remoteWriteSpec{}, remoteUsageError(cmd, hostName, "%s is not supported with --host %q on move; use '<src> to <dst>' or '--exact'", key, hostName)
				}
				on, val, perr := parseCopyTargetFlagValue(key, inlineVal, hasEq)
				if perr != nil {
					return remoteWriteSpec{}, remoteUsageError(cmd, hostName, "%v", perr)
				}
				if on {
					if targetMode == copyTargetInto {
						return remoteWriteSpec{}, remoteUsageError(cmd, hostName, "--into and --to cannot be combined; use --into for a destination folder or --to for an exact target path")
					}
					if val != "" {
						if explicitDst != "" {
							return remoteWriteSpec{}, remoteUsageError(cmd, hostName, "%s may specify a destination path only once", key)
						}
						if err := checkPath(val); err != nil {
							return remoteWriteSpec{}, remoteUsageError(cmd, hostName, "%v", err)
						}
						explicitDst = val
					}
					targetMode = copyTargetExact
				}
				continue
			case "--exact", "--no-nest":
				if !isMove {
					return remoteWriteSpec{}, remoteUsageError(cmd, hostName, "%s is not supported on copy; use --to for an exact target path", key)
				}
				if hasEq {
					return remoteWriteSpec{}, remoteUsageError(cmd, hostName, "%s does not take a value", key)
				}
				continue
			case "--dry-run", "-dry-run", "--trial", "-trial", "--preview", "-preview":
				if hasEq {
					return remoteWriteSpec{}, remoteUsageError(cmd, hostName, "%s does not take a value", key)
				}
				dryRun = true
				continue
			}
			if strings.HasPrefix(tok, "-") {
				return remoteWriteSpec{}, remoteUsageError(cmd, hostName, "option %q is not supported with --host %q on %s", tok, hostName, cmd)
			}
		}
		if err := checkPath(tok); err != nil {
			return remoteWriteSpec{}, remoteUsageError(cmd, hostName, "%v", err)
		}
		pos = append(pos, tok)
	}

	toolArgs := make(map[string]json.RawMessage)
	params := make(map[string]interface{})
	if replaceFlag {
		if err := remoteSetJSON(toolArgs, "replace", true); err != nil {
			return remoteWriteSpec{}, err
		}
		params["replace"] = true
	}
	if dryRun {
		if err := remoteSetJSON(toolArgs, "dry-run", true); err != nil {
			return remoteWriteSpec{}, err
		}
		params["dryRun"] = true
	}
	if isMove && yesFlag {
		if err := remoteSetJSON(toolArgs, "yes", true); err != nil {
			return remoteWriteSpec{}, err
		}
		params["yes"] = true
	}

	if mapFrom != "" {
		if targetMode != copyTargetAuto {
			return remoteWriteSpec{}, remoteUsageError(cmd, hostName, "--into/--to cannot be combined with %s; each manifest row already names its exact dst", mapFromFlag)
		}
		if len(pos) > 0 {
			return remoteWriteSpec{}, remoteUsageError(cmd, hostName, "%s %s takes its paths from the manifest only; remove %q", cmd, mapFromFlag, pos[0])
		}
		rows, merr := readMapManifest(mapFrom)
		if merr != nil {
			return remoteWriteSpec{}, remoteUsageError(cmd, hostName, "%v", merr)
		}
		if len(rows) == 0 {
			return remoteWriteSpec{}, remoteUsageError(cmd, hostName, "%s manifest %q contains no pairs", cmd, mapFrom)
		}
		items := make([]map[string]string, 0, len(rows))
		for i, r := range rows {
			if err := checkPath(r.Src); err != nil {
				return remoteWriteSpec{}, remoteUsageError(cmd, hostName, "pair %d src: %v", i+1, err)
			}
			if err := checkPath(r.Dst); err != nil {
				return remoteWriteSpec{}, remoteUsageError(cmd, hostName, "pair %d dst: %v", i+1, err)
			}
			it := map[string]string{"src": r.Src, "dst": r.Dst}
			if r.ExpectSha256 != "" {
				it["expectSha256"] = r.ExpectSha256
			}
			items = append(items, it)
		}
		if err := remoteSetJSON(toolArgs, "items", items); err != nil {
			return remoteWriteSpec{}, err
		}
		if createParents {
			if err := remoteSetJSON(toolArgs, "create-parents", true); err != nil {
				return remoteWriteSpec{}, err
			}
			params["createParents"] = true
		}
		if verifySHA256 {
			if err := remoteSetJSON(toolArgs, "verify-sha256", true); err != nil {
				return remoteWriteSpec{}, err
			}
			params["verifySha256"] = true
		}
		summary := fmt.Sprintf("%s -> %s", rows[0].Src, rows[0].Dst)
		if len(rows) > 1 {
			summary = fmt.Sprintf("%d pair(s): %s -> %s", len(rows), rows[0].Src, rows[0].Dst)
		}
		params["pairCount"] = len(rows)
		return remoteWriteSpec{
			command:       cmd,
			historyOp:     cmd,
			toolName:      batchTool,
			toolArgs:      toolArgs,
			targetSummary: summary,
			paramsSummary: params,
			retryOnDrop:   false,
			noHist:        noHist,
			guard: func(ctx context.Context, host remoteHost, pool *remoteMCPPool) error {
				if len(host.ReadOnly) == 0 {
					return nil
				}
				targets := make([]remoteReadOnlyTarget, 0, len(rows)*3)
				for _, r := range rows {
					if isMove {
						targets = append(targets, remoteReadOnlyTarget{
							Path: r.Src,
							Mode: remoteCheckAtOrUnderAndParent,
						})
					}
					targets = append(targets, remoteReadOnlyTarget{
						Path: r.Dst,
						Mode: remoteCheckAtOrUnder,
					})
					if strings.HasSuffix(r.Dst, `\`) || strings.HasSuffix(r.Dst, "/") {
						if base := remoteWindowsBase(r.Src); base != "" {
							targets = append(targets, remoteReadOnlyTarget{
								Path: joinRemoteWindowsPath(r.Dst, base),
								Mode: remoteCheckAtOrUnder,
							})
						}
					}
				}
				return guardRemoteReadOnly(ctx, host, pool, remoteReadOnlyRequest{
					Operation: cmd,
					Targets:   targets,
				})
			},
		}, nil
	}

	if createParents || verifySHA256 {
		return remoteWriteSpec{}, remoteUsageError(cmd, hostName, "--create-parents and --verify-sha256 require %s with --host %q on %s", mapFromFlag, hostName, cmd)
	}
	if explicitDst != "" {
		pos = append(pos, explicitDst)
	}
	if len(pos) < 2 {
		return remoteWriteSpec{}, remoteUsageError(cmd, hostName, "%s requires source and destination paths", cmd)
	}
	var sources []string
	dst := pos[len(pos)-1]
	if isMove && len(pos) >= 3 && strings.EqualFold(pos[len(pos)-2], "to") {
		sources = pos[:len(pos)-2]
	} else {
		sources = pos[:len(pos)-1]
	}
	if len(sources) == 0 {
		return remoteWriteSpec{}, remoteUsageError(cmd, hostName, "%s requires at least one source path", cmd)
	}
	if err := remoteSetJSON(toolArgs, "sources", sources); err != nil {
		return remoteWriteSpec{}, err
	}
	dstNorm := strings.ReplaceAll(dst, "/", `\`)
	isAndroidDst := isAndroid && (strings.HasPrefix(dst, "/") || (len(dst) >= len("run-as:") && strings.EqualFold(dst[:len("run-as:")], "run-as:")))
	useDestination := len(sources) > 1 || fsx.HasMask(sources[0]) ||
		strings.HasSuffix(dst, `\`) || strings.HasSuffix(dst, "/") || (!isAndroidDst && mcpIsDevice(dstNorm))
	switch targetMode {
	case copyTargetInto:
		useDestination = true
	case copyTargetExact:
		if len(sources) != 1 {
			return remoteWriteSpec{}, remoteUsageError(cmd, hostName, "%s --to takes a single source; use --into for a destination folder", cmd)
		}
		if fsx.HasMask(sources[0]) {
			return remoteWriteSpec{}, remoteUsageError(cmd, hostName, "%s --to does not take wildcard patterns; use --into for a destination folder", cmd)
		}
		if strings.HasSuffix(dst, `\`) || strings.HasSuffix(dst, "/") {
			return remoteWriteSpec{}, remoteUsageError(cmd, hostName, "%s --to takes an exact target path, not a folder; use --into for a destination folder", cmd)
		}
		if !isAndroidDst && mcpIsDevice(dstNorm) {
			return remoteWriteSpec{}, remoteUsageError(cmd, hostName, "%s --to takes an exact target path, not a drive; use --into for a destination folder", cmd)
		}
		useDestination = false
	}
	if useDestination {
		if err := remoteSetJSON(toolArgs, "destination", dst); err != nil {
			return remoteWriteSpec{}, err
		}
		params["destination"] = dst
	} else {
		if err := remoteSetJSON(toolArgs, "to", dst); err != nil {
			return remoteWriteSpec{}, err
		}
		params["to"] = dst
	}
	return remoteWriteSpec{
		command:       cmd,
		historyOp:     cmd,
		toolName:      toolName,
		toolArgs:      toolArgs,
		targetSummary: fmt.Sprintf("%s -> %s", summarizeTargetList(sources), dst),
		paramsSummary: params,
		retryOnDrop:   false,
		noHist:        noHist,
		guard: func(ctx context.Context, host remoteHost, pool *remoteMCPPool) error {
			// Pass destination=dst even when forwarding MCP `to` so an existing
			// remote folder containing a read-only child matching basename(src)
			// is caught before invoking the remote command.
			return guardRemoteCopyMove(ctx, host, pool, cmd, sources, dst, "", isMove)
		},
	}, nil
}

// --- delete ---

func remoteHandleDelete(rawArgs, rest []string, hostName string, hl *HistoryLogger, batch bool) error {
	spec, err := remoteBuildDeleteSpec(hostName, rest)
	if err != nil {
		return remoteFailWriteParse("delete", hostName, rawArgs, hl, err)
	}
	return remoteDispatchWrite(spec, rawArgs, hostName, hl, batch)
}

func remoteBuildDeleteSpec(hostName string, args []string) (remoteWriteSpec, error) {
	return remoteBuildDeleteSpecFor(false, hostName, args)
}

func remoteBuildDeleteSpecFor(isAndroid bool, hostName string, args []string) (remoteWriteSpec, error) {
	checkPath := func(p string) error {
		if isAndroid {
			return mcpCheckAndroidPath(p, false)
		}
		return mcpCheckRemotePath(p, false)
	}
	const cmd = "delete"
	var (
		targets      []string
		yesFlag      bool
		allowMissing bool
		dryRun       = activeDryRun().DryRun
		noHist       bool
		endOpts      bool
	)
	for i := 0; i < len(args); i++ {
		tok := args[i]
		if !endOpts && tok == "--" {
			endOpts = true
			continue
		}
		if !endOpts {
			if isNoHistToken(tok) {
				noHist = true
				continue
			}
			key, _, hasEq := splitFlagToken(tok)
			if uerr := remoteCheckUnsupportedCrossCuttingFlag(cmd, hostName, key); uerr != nil {
				return remoteWriteSpec{}, uerr
			}
			switch key {
			case "--yes", "-y", "--force", "/y":
				if hasEq {
					return remoteWriteSpec{}, remoteUsageError(cmd, hostName, "%s does not take a value", key)
				}
				yesFlag = true
				continue
			case "--permanent", "--no-undo":
				if hasEq {
					return remoteWriteSpec{}, remoteUsageError(cmd, hostName, "%s does not take a value", key)
				}
				// Remote MCP delete is always permanent.
				continue
			case "--allow-missing", "--if-exists", "--ignore-missing":
				if hasEq {
					return remoteWriteSpec{}, remoteUsageError(cmd, hostName, "%s does not take a value", key)
				}
				allowMissing = true
				continue
			case "--dry-run", "-dry-run", "--trial", "-trial", "--preview", "-preview":
				if hasEq {
					return remoteWriteSpec{}, remoteUsageError(cmd, hostName, "%s does not take a value", key)
				}
				dryRun = true
				continue
			}
			if strings.HasPrefix(tok, "-") {
				return remoteWriteSpec{}, remoteUsageError(cmd, hostName, "option %q is not supported with --host %q on %s", tok, hostName, cmd)
			}
		}
		if err := checkPath(tok); err != nil {
			return remoteWriteSpec{}, remoteUsageError(cmd, hostName, "%v", err)
		}
		targets = append(targets, tok)
	}
	if len(targets) == 0 {
		return remoteWriteSpec{}, remoteUsageError(cmd, hostName, "delete requires at least one file, folder or pattern")
	}

	toolArgs := make(map[string]json.RawMessage)
	if err := remoteSetJSON(toolArgs, "paths", targets); err != nil {
		return remoteWriteSpec{}, err
	}
	params := make(map[string]interface{})
	if yesFlag {
		if err := remoteSetJSON(toolArgs, "yes", true); err != nil {
			return remoteWriteSpec{}, err
		}
		params["yes"] = true
	}
	if allowMissing {
		if err := remoteSetJSON(toolArgs, "allow-missing", true); err != nil {
			return remoteWriteSpec{}, err
		}
		params["allowMissing"] = true
	}
	if dryRun {
		if err := remoteSetJSON(toolArgs, "dry-run", true); err != nil {
			return remoteWriteSpec{}, err
		}
		params["dryRun"] = true
	}
	return remoteWriteSpec{
		command:       cmd,
		historyOp:     cmd,
		toolName:      "delete",
		toolArgs:      toolArgs,
		targetSummary: summarizeTargetList(targets),
		paramsSummary: params,
		retryOnDrop:   false,
		noHist:        noHist,
		guard: func(ctx context.Context, host remoteHost, pool *remoteMCPPool) error {
			return guardRemoteWildcardTargets(ctx, host, pool, cmd, true, targets...)
		},
	}, nil
}

// --- undo (list & restore) ---

func remoteHandleUndo(rawArgs, rest []string, hostName string, hl *HistoryLogger, batch bool) error {
	spec, err := remoteBuildUndoSpec(hostName, rest)
	if err != nil {
		return remoteFailWriteParse("undo", hostName, rawArgs, hl, err)
	}
	return remoteDispatchWrite(spec, rawArgs, hostName, hl, batch)
}

func remoteBuildUndoSpec(hostName string, args []string) (remoteWriteSpec, error) {
	const cmd = "undo"
	var (
		listOnly     bool
		includeAll   bool
		hasLimit     bool
		limit        int
		dryRun       = activeDryRun().DryRun
		targetRunStr string
		noHist       bool
		endOpts      bool
	)
	for i := 0; i < len(args); i++ {
		tok := args[i]
		if !endOpts && tok == "--" {
			endOpts = true
			continue
		}
		if !endOpts {
			if isNoHistToken(tok) {
				noHist = true
				continue
			}
			key, inlineVal, hasEq := splitFlagToken(tok)
			if uerr := remoteCheckUnsupportedCrossCuttingFlag(cmd, hostName, key); uerr != nil {
				return remoteWriteSpec{}, uerr
			}
			switch key {
			case "list", "--list":
				if hasEq {
					return remoteWriteSpec{}, remoteUsageError(cmd, hostName, "%s does not take a value", key)
				}
				listOnly = true
				continue
			case "--all", "-a":
				if hasEq {
					return remoteWriteSpec{}, remoteUsageError(cmd, hostName, "%s does not take a value", key)
				}
				includeAll = true
				continue
			case "--limit", "-n":
				n, err := remoteConsumePositiveInt(args, &i, key, inlineVal, hasEq, hostName, cmd)
				if err != nil {
					return remoteWriteSpec{}, err
				}
				limit, hasLimit = n, true
				continue
			case "--dry-run", "-dry-run", "--trial", "-trial", "--preview", "-preview":
				if hasEq {
					return remoteWriteSpec{}, remoteUsageError(cmd, hostName, "%s does not take a value", key)
				}
				dryRun = true
				continue
			}
			if strings.HasPrefix(tok, "-") {
				return remoteWriteSpec{}, remoteUsageError(cmd, hostName, "option %q is not supported with --host %q on %s", tok, hostName, cmd)
			}
		}
		if targetRunStr != "" {
			return remoteWriteSpec{}, remoteUsageError(cmd, hostName, "unexpected argument %q; usage: filedo undo [list | <run-id>] --host %s", tok, hostName)
		}
		targetRunStr = tok
	}

	toolArgs := make(map[string]json.RawMessage)
	params := make(map[string]interface{})

	if targetRunStr == "" || listOnly {
		if targetRunStr != "" && listOnly {
			return remoteWriteSpec{}, remoteUsageError(cmd, hostName, "undo list does not take a run id %q", targetRunStr)
		}
		if dryRun {
			return remoteWriteSpec{}, remoteUsageError(cmd, hostName, "--dry-run is not supported on undo list with --host %q", hostName)
		}
		if hasLimit {
			if err := remoteSetJSON(toolArgs, "limit", limit); err != nil {
				return remoteWriteSpec{}, err
			}
			params["limit"] = limit
		}
		if includeAll {
			if err := remoteSetJSON(toolArgs, "all", true); err != nil {
				return remoteWriteSpec{}, err
			}
			params["all"] = true
		}
		return remoteWriteSpec{
			command:       cmd,
			historyOp:     "undo-list",
			toolName:      "undo",
			toolArgs:      toolArgs,
			targetSummary: "list",
			paramsSummary: params,
			retryOnDrop:   true,
			noHist:        noHist,
		}, nil
	}

	runID, perr := strconv.ParseInt(targetRunStr, 10, 64)
	if perr != nil || runID <= 0 {
		return remoteWriteSpec{}, remoteUsageError(cmd, hostName, "undo expects a positive run id, not %q", targetRunStr)
	}
	if err := remoteSetJSON(toolArgs, "run-id", runID); err != nil {
		return remoteWriteSpec{}, err
	}
	params["runId"] = runID
	if dryRun {
		if err := remoteSetJSON(toolArgs, "dry-run", true); err != nil {
			return remoteWriteSpec{}, err
		}
		params["dryRun"] = true
	}
	return remoteWriteSpec{
		command:       cmd,
		historyOp:     cmd,
		toolName:      "undo",
		toolArgs:      toolArgs,
		targetSummary: fmt.Sprintf("run %d", runID),
		paramsSummary: params,
		retryOnDrop:   false,
		noHist:        noHist,
		guard: func(ctx context.Context, host remoteHost, pool *remoteMCPPool) error {
			return guardRemoteUndoRestore(ctx, host, pool, runID)
		},
	}, nil
}

// --- power (FILEDO-1906) ---

func remoteHandlePower(rawArgs, rest []string, hostName string, hl *HistoryLogger, batch bool) error {
	spec, err := remoteBuildPowerSpec(hostName, rest)
	if err != nil {
		return remoteFailWriteParse("power", hostName, rawArgs, hl, err)
	}
	return remoteDispatchWrite(spec, rawArgs, hostName, hl, batch)
}

// remoteBuildPowerSpec reads the words as the command itself does. The other
// computer always carries a change out after its answer, so --no-wait says nothing
// new there.
func remoteBuildPowerSpec(hostName string, args []string) (remoteWriteSpec, error) {
	const cmd = "power"
	if isDryRun() {
		return remoteWriteSpec{}, remoteUsageError(cmd, hostName, "--dry-run does not apply to power: it changes the state of the computer and has no preview")
	}
	for _, tok := range args {
		key, _, _ := splitFlagToken(tok)
		if uerr := remoteCheckUnsupportedCrossCuttingFlag(cmd, hostName, key); uerr != nil {
			return remoteWriteSpec{}, uerr
		}
	}
	p, err := parsePowerArgs(args)
	if err != nil {
		return remoteWriteSpec{}, remoteUsageError(cmd, hostName, "%v", err)
	}
	values := map[string]any{"action": p.action}
	params := map[string]interface{}{"action": p.action}
	add := func(key, param string, on bool, value any) {
		if on {
			values[key], params[param] = value, value
		}
	}
	add("delay", "delay", p.hasDelay, p.delay.String())
	add("wake-after", "wakeAfter", p.wakeAfter > 0, p.wakeAfter.String())
	add("mac", "mac", p.mac != nil, p.mac.String())
	add("reopen-apps", "reopenApps", p.reopenApps, true)
	add("force", "force", p.force, true)
	add("yes", "yes", p.yes, true)
	toolArgs := make(map[string]json.RawMessage, len(values))
	for key, value := range values {
		if err := remoteSetJSON(toolArgs, key, value); err != nil {
			return remoteWriteSpec{}, err
		}
	}
	return remoteWriteSpec{
		command:       cmd,
		historyOp:     cmd,
		toolName:      "power",
		toolArgs:      toolArgs,
		targetSummary: p.action,
		paramsSummary: params,
		retryOnDrop:   p.action == "status",
		noHist:        p.noHist || p.action == "status",
	}, nil
}
