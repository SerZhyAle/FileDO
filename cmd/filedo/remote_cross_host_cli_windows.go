//go:build windows

package main

import (
	"bytes"
	"encoding/json"
	"errors"
	"fmt"
	"strings"

	"filedo/fsx"
)

// CLI --from-host / --to-host dispatch and single-host remote compare (FILEDO-1811).
//
// Supported commands for --from-host / --to-host: copy (including --map-from),
// move (including --map-from), and compare. Every other command fails loudly
// with exit class 10 naming the command and supported commands, never falling
// back locally. Combining --host with --from-host or --to-host also fails
// with exit class 10.
//
// Routing rules:
//   - Both empty or "local" -> local command untouched (only for copy, move, compare).
//   - Same remote host -> existing single-host remote path (FILEDO-1780 / remote compare).
//   - Different hosts -> runCrossHostTransfer (with startJobProgress events) or runCrossHostCompare.

const crossHostCLICommandList = "copy, move, compare"

// remoteCLIXferFactory is swapped in unit tests to inject fake transfer
// processes in place of ssh.
var remoteCLIXferFactory = func() *remoteXferClientFactory {
	return newRemoteXferClientFactory(remoteXferClientFactoryOptions{})
}

type remoteCrossHostFlagOpts struct {
	Host     string
	FromHost string
	ToHost   string
	HasHost  bool
	HasFrom  bool
	HasTo    bool
}

func validateHostSelectorToken(key, raw string) (string, error) {
	val := strings.TrimSpace(raw)
	if val == "" || hasControlChar(val) {
		return "", &jsonRefusalError{
			code:   10,
			reason: reasonBadArgument,
			err:    fmt.Errorf("%s requires a valid computer name", key),
		}
	}
	if fdsecCredentialToken(val) {
		return "", &jsonRefusalError{
			code:   10,
			reason: reasonBadArgument,
			err:    fmt.Errorf("%s requires a computer name, not a credential token", key),
		}
	}
	return val, nil
}

// extractCrossHostFlags strips --from-host / --to-host (always) and --host
// (when allowHost is true), stopping at --. Combining --host with --from-host
// or --to-host is refused with exit class 10.
func extractCrossHostFlags(args []string, allowHost bool) (filtered []string, opts remoteCrossHostFlagOpts, err error) {
	filtered = make([]string, 0, len(args))
	endOpts := false
	for i := 0; i < len(args); i++ {
		arg := args[i]
		if !endOpts && arg == "--" {
			endOpts = true
			filtered = append(filtered, arg)
			continue
		}
		if !endOpts {
			key, inlineVal, hasEq := splitFlagToken(arg)
			switch key {
			case "--host", "-host":
				if allowHost {
					if opts.HasHost {
						return nil, remoteCrossHostFlagOpts{}, &jsonRefusalError{
							code:   10,
							reason: reasonBadArgument,
							err:    fmt.Errorf("%s may be specified only once", key),
						}
					}
					val, verr := consumeFlagValue(args, &i, key, inlineVal, hasEq)
					if verr != nil {
						return nil, remoteCrossHostFlagOpts{}, &jsonRefusalError{
							code:   10,
							reason: reasonBadArgument,
							err:    fmt.Errorf("%s requires a remote computer name", key),
						}
					}
					clean, cerr := validateHostSelectorToken(key, val)
					if cerr != nil {
						return nil, remoteCrossHostFlagOpts{}, cerr
					}
					opts.Host = clean
					opts.HasHost = true
					continue
				}
			case "--from-host", "-from-host":
				if opts.HasFrom {
					return nil, remoteCrossHostFlagOpts{}, &jsonRefusalError{
						code:   10,
						reason: reasonBadArgument,
						err:    fmt.Errorf("%s may be specified only once", key),
					}
				}
				val, verr := consumeFlagValue(args, &i, key, inlineVal, hasEq)
				if verr != nil {
					return nil, remoteCrossHostFlagOpts{}, &jsonRefusalError{
						code:   10,
						reason: reasonBadArgument,
						err:    fmt.Errorf("%s requires a computer name", key),
					}
				}
				clean, cerr := validateHostSelectorToken(key, val)
				if cerr != nil {
					return nil, remoteCrossHostFlagOpts{}, cerr
				}
				opts.FromHost = clean
				opts.HasFrom = true
				continue
			case "--to-host", "-to-host":
				if opts.HasTo {
					return nil, remoteCrossHostFlagOpts{}, &jsonRefusalError{
						code:   10,
						reason: reasonBadArgument,
						err:    fmt.Errorf("%s may be specified only once", key),
					}
				}
				val, verr := consumeFlagValue(args, &i, key, inlineVal, hasEq)
				if verr != nil {
					return nil, remoteCrossHostFlagOpts{}, &jsonRefusalError{
						code:   10,
						reason: reasonBadArgument,
						err:    fmt.Errorf("%s requires a computer name", key),
					}
				}
				clean, cerr := validateHostSelectorToken(key, val)
				if cerr != nil {
					return nil, remoteCrossHostFlagOpts{}, cerr
				}
				opts.ToHost = clean
				opts.HasTo = true
				continue
			}
		}
		filtered = append(filtered, arg)
	}
	if opts.HasHost && (opts.HasFrom || opts.HasTo) {
		return nil, remoteCrossHostFlagOpts{}, &jsonRefusalError{
			code:   10,
			reason: reasonBadArgument,
			err:    errors.New("--host cannot be combined with --from-host or --to-host"),
		}
	}
	return filtered, opts, nil
}

func effectiveCrossHostEndpoints(opts remoteCrossHostFlagOpts) (fromName, toName string, bothLocal, sameRemote bool) {
	fromName = opts.FromHost
	if fromName == "" {
		fromName = crossHostLocalName
	}
	toName = opts.ToHost
	if toName == "" {
		toName = crossHostLocalName
	}
	fromLocal := strings.EqualFold(fromName, crossHostLocalName)
	toLocal := strings.EqualFold(toName, crossHostLocalName)
	bothLocal = fromLocal && toLocal
	sameRemote = !fromLocal && !toLocal && strings.EqualFold(fromName, toName)
	return fromName, toName, bothLocal, sameRemote
}

func isCrossHostSupportedVerb(v string) bool {
	return v == "copy" || v == "move" || v == "compare"
}

// resolveCrossHostVerb locates the command verb in args while preserving leading
// cross-cutting flags in rest so flag parsers see them regardless of position.
func resolveCrossHostVerb(args []string) (verb, display string, rest []string) {
	if len(args) == 0 {
		return "", "unknown", nil
	}
	norm := normalizeAliasArgs(args)
	if isHelpWord(norm[0]) {
		return "help", "help", norm[1:]
	}
	if _, ok := extractCommandHelpQuery(norm); ok {
		return "help", "help", norm[1:]
	}
	verbIdx := -1
	for i := 0; i < len(norm); i++ {
		tok := norm[i]
		if tok == "--" {
			break
		}
		if isNoHistToken(tok) {
			continue
		}
		key, _, hasEq := splitFlagToken(tok)
		switch key {
		case "--dry-run", "-dry-run", "--trial", "-trial", "--preview", "-preview", "-n",
			"--yes", "-y", "--force", "/y", "--replace", "-replace",
			"--permanent", "--no-undo", "--exact", "--no-nest",
			"--strict", "--by-hash", "--no-report",
			"--create-parents", "--verify-sha256",
			"--atomic", "-atomic", "--resume", "-resume", "--reset", "-reset",
			"--turbo", "-turbo", "--background", "-background", "--verified", "-verified":
			continue
		case "--plan-out", "-plan-out", "--receipt", "-receipt",
			"--max-files", "-max-files", "--max-bytes", "-max-bytes",
			"--max-duration", "-max-duration", "--retry-locked", "-retry-locked",
			"--on-conflict", "-on-conflict":
			if !hasEq && i+1 < len(norm) {
				i++
			}
			continue
		}
		if strings.HasPrefix(tok, "-") {
			continue
		}
		verbIdx = i
		break
	}
	if verbIdx < 0 {
		return "", "unknown", norm
	}
	v := verbOf(norm[verbIdx])
	before := norm[:verbIdx]
	after := norm[verbIdx+1:]
	combined := make([]string, 0, len(before)+len(after))
	combined = append(combined, before...)
	combined = append(combined, after...)
	if v == "" {
		if len(after) > 0 && verbOf(after[0]) == "copy" {
			tail := make([]string, 0, len(before)+len(after))
			tail = append(tail, before...)
			tail = append(tail, norm[verbIdx])
			tail = append(tail, after[1:]...)
			return "copy", "copy", tail
		}
		return "", norm[verbIdx], combined
	}
	switch v {
	case "query":
		if len(after) > 0 && !strings.HasPrefix(after[0], "-") {
			return v, "query " + strings.ToLower(after[0]), combined
		}
	case "archive":
		if len(after) > 0 && !strings.HasPrefix(after[0], "-") {
			return v, "archive " + strings.ToLower(after[0]), combined
		}
	}
	return v, v, combined
}

func crossHostRefuseCommand(command, fromName, toName string, hl *HistoryLogger, args []string) error {
	if strings.TrimSpace(command) == "" {
		command = "unknown"
	}
	label := crossHostLabelFor(fromName, toName)
	setRunHost(label)
	hl.SetCommand(command, label, command)
	err := &jsonRefusalError{
		code:   10,
		reason: reasonBadArgument,
		err: fmt.Errorf(
			"--from-host/--to-host is not supported for command %q; supported commands: %s. Nothing was run locally.",
			command, crossHostCLICommandList,
		),
	}
	usageRefusal(command, args, reasonBadArgument, "%s", err.Error())
	hl.SetError(err)
	return errLineFailed
}

// dispatchCrossHostCLI routes a --from-host / --to-host invocation.
// Returns handled=false only when both endpoints are local on a supported verb
// (copy, move, compare) so dispatchLine can run the local command untouched.
func dispatchCrossHostCLI(args []string, opts remoteCrossHostFlagOpts, receiptOpts ReceiptOptions, hl *HistoryLogger, batch bool) (handled bool, err error) {
	fromName, toName, bothLocal, sameRemote := effectiveCrossHostEndpoints(opts)
	verb, display, rest := resolveCrossHostVerb(args)
	if !isCrossHostSupportedVerb(verb) {
		return true, crossHostRefuseCommand(display, fromName, toName, hl, args)
	}
	if bothLocal {
		return false, nil
	}
	if sameRemote {
		return true, dispatchRemoteCLI(args, fromName, receiptOpts, hl, batch)
	}
	if receiptOpts.Explicit {
		err := &jsonRefusalError{
			code:   10,
			reason: reasonBadArgument,
			err:    fmt.Errorf("--receipt is not supported with --from-host/--to-host on %s", verb),
		}
		return true, remoteFail(verb, crossHostLabelFor(fromName, toName), args, hl, err)
	}
	switch verb {
	case "compare":
		return true, crossHostHandleCompare(args, rest, fromName, toName, hl, batch)
	case "copy":
		return true, crossHostHandleCopyMove(false, args, rest, fromName, toName, hl, batch)
	case "move":
		return true, crossHostHandleCopyMove(true, args, rest, fromName, toName, hl, batch)
	default:
		return true, crossHostRefuseCommand(display, fromName, toName, hl, args)
	}
}

func crossHostCheckUnsupportedFlag(command, key string) error {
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
		return &jsonRefusalError{
			code:   10,
			reason: reasonBadArgument,
			err:    fmt.Errorf("%s is not supported with --from-host/--to-host on %s", key, command),
		}
	}
	return nil
}

func crossHostBadArg(format string, a ...interface{}) error {
	return &jsonRefusalError{
		code:   10,
		reason: reasonBadArgument,
		err:    fmt.Errorf(format, a...),
	}
}

func crossHostCLIFullCommand(cmd, fromName, toName string, rawArgs []string) string {
	parts := make([]string, 0, len(rawArgs)+5)
	parts = append(parts, "filedo", cmd, "--from-host", fromName, "--to-host", toName)
	parts = append(parts, rawArgs...)
	return strings.Join(redactCredentialArgs(parts), " ")
}

// --- compare (single-host --host and cross-host --from-host / --to-host) ---

func parseCompareCLIArgs(scopeLabel string, args []string) (src, dst string, byHash, strict, noHist bool, err error) {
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
				noHist = true
				continue
			}
			key, _, hasEq := splitFlagToken(tok)
			switch key {
			case "--by-hash", "-by-hash":
				if hasEq {
					return "", "", false, false, noHist, crossHostBadArg("%s does not take a value", key)
				}
				byHash = true
				continue
			case "--strict", "-strict":
				if hasEq {
					return "", "", false, false, noHist, crossHostBadArg("%s does not take a value", key)
				}
				strict = true
				continue
			case "--no-report", "-no-report":
				if hasEq {
					return "", "", false, false, noHist, crossHostBadArg("%s does not take a value", key)
				}
				continue
			case "--sync-plan", "-sync-plan", "--allow-mismatch", "-allow-mismatch",
				"--yes", "-y", "--force", "/y", "--permanent", "--no-undo",
				"--dry-run", "-dry-run", "--trial", "-trial", "--preview", "-preview",
				"--plan-out", "-plan-out", "--receipt", "-receipt",
				"--atomic", "-atomic", "--resume", "-resume", "--reset", "-reset",
				"--retry-locked", "-retry-locked",
				"--turbo", "-turbo", "--background", "-background", "--verified", "-verified":
				return "", "", false, false, noHist, crossHostBadArg("%s is not supported with %s on compare", key, scopeLabel)
			}
			if strings.HasPrefix(tok, "-") {
				return "", "", false, false, noHist, crossHostBadArg("option %q is not supported with %s on compare", tok, scopeLabel)
			}
			low := strings.ToLower(tok)
			if len(pos) >= 2 && (low == "del" || low == "delete") {
				return "", "", false, false, noHist, crossHostBadArg("compare delete/del is not supported with %s", scopeLabel)
			}
		}
		if cerr := mcpCheckRemotePath(tok, false); cerr != nil {
			return "", "", false, false, noHist, crossHostBadArg("%v", cerr)
		}
		pos = append(pos, tok)
	}
	if len(pos) != 2 {
		return "", "", false, false, noHist, crossHostBadArg("compare requires exactly two paths (source and destination)")
	}
	return pos[0], pos[1], byHash, strict, noHist, nil
}

func remoteBuildCompareArgs(command, hostName string, args []string) (map[string]json.RawMessage, bool, error) {
	src, dst, byHash, strict, noHist, err := parseCompareCLIArgs(fmt.Sprintf("--host %q", hostName), args)
	if err != nil {
		return nil, noHist, err
	}
	out := make(map[string]json.RawMessage)
	if err := remoteSetJSON(out, "source", src); err != nil {
		return nil, noHist, err
	}
	if err := remoteSetJSON(out, "destination", dst); err != nil {
		return nil, noHist, err
	}
	if byHash {
		if err := remoteSetJSON(out, "by-hash", true); err != nil {
			return nil, noHist, err
		}
	}
	if strict {
		if err := remoteSetJSON(out, "strict", true); err != nil {
			return nil, noHist, err
		}
	}
	return out, noHist, nil
}

func remoteHandleCompare(rawArgs, rest []string, hostName string, hl *HistoryLogger, batch bool) error {
	return remoteDispatchTool("compare", "compare", rawArgs, rest, hostName, hl, batch, remoteBuildCompareArgs)
}

func crossHostHandleCompare(rawArgs, rest []string, fromName, toName string, hl *HistoryLogger, batch bool) error {
	hostLabel := crossHostLabelFor(fromName, toName)
	setRunHost(hostLabel)
	src, dst, byHash, strict, noHist, err := parseCompareCLIArgs("--from-host/--to-host", rest)
	if noHist && hl != nil {
		hl.enabled = false
	}
	if err != nil {
		return remoteFail("compare", hostLabel, rawArgs, hl, err)
	}
	pool := remoteCLIClientFactory()
	defer pool.Close()

	req := crossHostCompareRequest{
		FromHost: fromName,
		ToHost:   toName,
		Source:   src,
		Target:   dst,
		ByHash:   byHash,
		Strict:   strict,
	}
	ans, _ := runCrossHostCompare(inspectContext(), pool, req)
	kind := runActs
	if strict {
		kind = runJudges
	}
	return emitCrossHostAnswer(ans, rawArgs, kind, hl, batch)
}

// --- copy / move (and --map-from) ---

func buildCrossHostTransferReq(isMove bool, fromName, toName string, rawArgs, rest []string, envNoHist bool) (crossHostTransferRequest, error) {
	cmd := "copy"
	batchCmd := "copy_batch"
	if isMove {
		cmd = "move"
		batchCmd = "move_batch"
	}
	var (
		pos           []string
		mapFrom       string
		createParents bool
		replaceFlag   bool
		verifySHA256  bool
		yesFlag       bool
		dryRun        bool
		noHist        = envNoHist
		endOpts       bool
	)
	for i := 0; i < len(rest); i++ {
		tok := rest[i]
		if !endOpts && tok == "--" {
			endOpts = true
			continue
		}
		if !endOpts {
			if isNoHistToken(tok) {
				noHist = true
				continue
			}
			if strings.ToLower(tok) == "replace" {
				replaceFlag = true
				continue
			}
			key, inlineVal, hasEq := splitFlagToken(tok)
			if uerr := crossHostCheckUnsupportedFlag(cmd, key); uerr != nil {
				return crossHostTransferRequest{}, uerr
			}
			switch key {
			case mapFromFlag, mapPairsFromFlag:
				v, err := consumeFlagValue(rest, &i, key, inlineVal, hasEq)
				if err != nil || strings.TrimSpace(v) == "" {
					return crossHostTransferRequest{}, crossHostBadArg("%s requires a manifest path", key)
				}
				if mapFrom != "" {
					return crossHostTransferRequest{}, crossHostBadArg("%s may be specified only once", mapFromFlag)
				}
				mapFrom = v
				continue
			case createParentsFlag:
				if hasEq {
					return crossHostTransferRequest{}, crossHostBadArg("%s does not take a value", key)
				}
				createParents = true
				continue
			case verifySha256Flag:
				if hasEq {
					return crossHostTransferRequest{}, crossHostBadArg("%s does not take a value", key)
				}
				verifySHA256 = true
				continue
			case "--replace", "-replace":
				if hasEq {
					return crossHostTransferRequest{}, crossHostBadArg("%s does not take a value", key)
				}
				replaceFlag = true
				continue
			case "--yes", "-y", "--force", "/y":
				if hasEq {
					return crossHostTransferRequest{}, crossHostBadArg("%s does not take a value", key)
				}
				yesFlag = true
				continue
			case "--permanent", "--no-undo":
				if hasEq {
					return crossHostTransferRequest{}, crossHostBadArg("%s does not take a value", key)
				}
				continue
			case "--exact", "--no-nest":
				if !isMove {
					return crossHostTransferRequest{}, crossHostBadArg("%s is not supported on %s", key, cmd)
				}
				if hasEq {
					return crossHostTransferRequest{}, crossHostBadArg("%s does not take a value", key)
				}
				continue
			case "--dry-run", "-dry-run", "--trial", "-trial", "--preview", "-preview":
				if hasEq {
					return crossHostTransferRequest{}, crossHostBadArg("%s does not take a value", key)
				}
				dryRun = true
				continue
			}
			if strings.HasPrefix(tok, "-") {
				return crossHostTransferRequest{}, crossHostBadArg("option %q is not supported with --from-host/--to-host on %s", tok, cmd)
			}
		}
		if err := mcpCheckRemotePath(tok, false); err != nil {
			return crossHostTransferRequest{}, crossHostBadArg("%v", err)
		}
		pos = append(pos, tok)
	}

	if mapFrom != "" {
		if len(pos) > 0 {
			return crossHostTransferRequest{}, crossHostBadArg("%s %s takes its paths from the manifest only; remove %q", cmd, mapFromFlag, pos[0])
		}
		rows, merr := readMapManifest(mapFrom)
		if merr != nil {
			return crossHostTransferRequest{}, crossHostBadArg("%v", merr)
		}
		if len(rows) == 0 {
			return crossHostTransferRequest{}, crossHostBadArg("%s manifest %q contains no pairs", cmd, mapFrom)
		}
		for i, r := range rows {
			if err := mcpCheckRemotePath(r.Src, false); err != nil {
				return crossHostTransferRequest{}, crossHostBadArg("pair %d src: %v", i+1, err)
			}
			if err := mcpCheckRemotePath(r.Dst, false); err != nil {
				return crossHostTransferRequest{}, crossHostBadArg("pair %d dst: %v", i+1, err)
			}
		}
		return crossHostTransferRequest{
			Command:       batchCmd,
			FromHost:      fromName,
			ToHost:        toName,
			Items:         rows,
			Replace:       replaceFlag,
			CreateParents: createParents,
			VerifySha256:  verifySHA256,
			Yes:           yesFlag,
			DryRun:        dryRun,
			NoHistory:     noHist,
			Origin:        "cli",
			FullCommand:   crossHostCLIFullCommand(batchCmd, fromName, toName, rawArgs),
		}, nil
	}

	if createParents || verifySHA256 {
		return crossHostTransferRequest{}, crossHostBadArg("--create-parents and --verify-sha256 require %s with --from-host/--to-host on %s", mapFromFlag, cmd)
	}
	if len(pos) < 2 {
		return crossHostTransferRequest{}, crossHostBadArg("%s requires source and destination paths", cmd)
	}
	dst := pos[len(pos)-1]
	var sources []string
	if isMove && len(pos) >= 3 && strings.EqualFold(pos[len(pos)-2], "to") {
		sources = pos[:len(pos)-2]
	} else {
		sources = pos[:len(pos)-1]
	}
	if len(sources) == 0 {
		return crossHostTransferRequest{}, crossHostBadArg("%s requires at least one source path", cmd)
	}
	dstNorm := strings.ReplaceAll(dst, "/", `\`)
	useDestination := len(sources) > 1 || fsx.HasMask(sources[0]) ||
		strings.HasSuffix(dst, `\`) || strings.HasSuffix(dst, "/") || mcpIsDevice(dstNorm)
	req := crossHostTransferRequest{
		Command:     cmd,
		FromHost:    fromName,
		ToHost:      toName,
		Sources:     sources,
		Replace:     replaceFlag,
		Yes:         yesFlag,
		DryRun:      dryRun,
		NoHistory:   noHist,
		Origin:      "cli",
		FullCommand: crossHostCLIFullCommand(cmd, fromName, toName, rawArgs),
	}
	if useDestination {
		req.Destination = dst
	} else {
		req.To = dst
	}
	return req, nil
}

func crossHostHandleCopyMove(isMove bool, rawArgs, rest []string, fromName, toName string, hl *HistoryLogger, batch bool) error {
	cmd := "copy"
	if isMove {
		cmd = "move"
	}
	hostLabel := crossHostLabelFor(fromName, toName)
	setRunHost(hostLabel)
	origHistEnabled := hl != nil && hl.enabled
	if hl != nil {
		// runCrossHostTransfer records strictly one history entry itself.
		hl.enabled = false
	}
	noHist := noHistoryFlag || !origHistEnabled
	req, err := buildCrossHostTransferReq(isMove, fromName, toName, rawArgs, rest, noHist)
	if err != nil {
		return remoteFail(cmd, hostLabel, rawArgs, hl, err)
	}

	pool := remoteCLIClientFactory()
	defer pool.Close()
	xf := remoteCLIXferFactory()
	defer xf.Close()

	var (
		jp        *jobProgress
		lastItems int64
		lastBytes int64
		prog      crossHostProgressFunc
	)
	if globalEventManager != nil {
		prog = func(doneItems, totalItems, doneBytes, totalBytes int64, msg string) {
			lastItems = doneItems
			lastBytes = doneBytes
			if jp == nil {
				jp = startJobProgress(msg, totalItems, totalBytes)
				return
			}
			jp.mu.Lock()
			jp.message = msg
			jp.pt.totalItems = totalItems
			jp.pt.totalBytes = totalBytes
			jp.mu.Unlock()
			jp.Step(doneItems, doneBytes)
		}
	}

	ans, _ := runCrossHostTransfer(inspectContext(), pool, xf, req, prog)
	if jp != nil && (lastItems > 0 || lastBytes > 0) {
		jp.Finish(lastItems, lastBytes)
	}
	return emitCrossHostAnswer(ans, rawArgs, runActs, nil, batch)
}

func emitCrossHostAnswer(ans machineAnswer, rawArgs []string, kind runKind, hl *HistoryLogger, batch bool) error {
	if ans.Command == "" {
		ans.Command = "unknown"
	}
	if ans.Verdict == "" {
		if ans.ExitCode == 0 {
			ans.Verdict = string(VerdictDone)
		} else {
			ans.Verdict = string(VerdictNotProven)
		}
	}
	meta := remoteAnswerMeta{
		Command:  ans.Command,
		Host:     ans.Host,
		Status:   ans.Status,
		Verdict:  ans.Verdict,
		ExitCode: ans.ExitCode,
		Reason:   ans.Reason,
		Message:  ans.Message,
		Numbers:  ans.Numbers,
		Data:     ans.Data,
	}
	if hl != nil {
		hl.SetCommand(ans.Command, ans.Host, ans.Command)
	}
	if batch {
		if !quietMode {
			printRemoteHumanSummary(ans.Host, meta)
		}
		if ans.ExitCode != 0 {
			err := remoteBatchError(ans.Host, meta)
			if hl != nil {
				reportRunError(err, hl)
			}
			return err
		}
		if hl != nil {
			hl.SetSuccess()
		}
		return nil
	}
	beginRun(kind, ans.Command, ans.Host, rawArgs)
	if jsonOutputMode && jsonAnswerOut != nil {
		var buf bytes.Buffer
		enc := json.NewEncoder(&buf)
		enc.SetEscapeHTML(false)
		if err := enc.Encode(ans); err == nil {
			_, _ = jsonAnswerOut.Write(buf.Bytes())
		}
	} else {
		printRemoteHumanSummary(ans.Host, meta)
	}
	currentRun.mu.Lock()
	currentRun.finished = true
	currentRun.mu.Unlock()
	EmitResultEvent(ans.Verdict, ans.Numbers, nil, nil)
	setExitCode(ans.ExitCode)
	finishRunCard(ans.Verdict, ans.ExitCode, ans.Reason)
	if ans.ExitCode != 0 {
		if hl != nil {
			hl.SetError(remoteBatchError(ans.Host, meta))
		}
		return errLineFailed
	}
	if hl != nil {
		hl.SetSuccess()
	}
	return nil
}
