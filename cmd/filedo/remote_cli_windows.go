//go:build windows

package main

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"strconv"
	"strings"
	"time"
)

// CLI --host routing and remote reboot wait (FILEDO-1786, FILEDO-1798).
//
// Only the 11 read-only commands and 7 single-host write/undo/power commands mapped
// to existing MCP tools may carry --host. Unsupported commands, disallowed
// flags, and unknown hosts fail loudly with exit class 10 naming the command
// and host; nothing ever falls back to running locally. Remote paths are
// forwarded verbatim without local os.Stat or filepath.Abs resolution.

const (
	defaultRemoteWaitPoll  = 1 * time.Second
	remoteReadCommandList  = "list, sizes, exists, info, read-text, find-text, archive extract, hash, compare, query processes, wait, query past"
	remoteWriteCommandList = "replace-text, write-text, copy, move, delete, undo, power"
	androidCLICommandList  = "list, sizes, exists, info, read-text, hash, copy, move, delete, query processes, wait, android log, android packages"
)

// defaultADBRunnerFactory is swapped in unit tests to inject a fake adb runner.
var defaultADBRunnerFactory = func(cfg remoteHostsConfig) *adbRunner {
	return &adbRunner{Config: cfg}
}

func isADBHostSelector(raw string) bool {
	want := strings.TrimSpace(raw)
	return strings.EqualFold(want, "adb") || (len(want) >= 4 && strings.EqualFold(want[:4], "adb:"))
}

type remoteHostFlagOpts struct {
	Name    string
	Present bool
}

// remoteCLIClientFactory is swapped in unit tests to inject a local fake child
// process in place of ssh.
var remoteCLIClientFactory = func() *remoteMCPPool {
	return newRemoteMCPPool(remoteMCPPoolOptions{})
}

// argsTargetQueryPorts reports whether args invoke `query ports` before any
// --host switch. `query ports --free --host <ip>` owns --host for local bind
// address selection and must not be intercepted as a remote computer selector.
func argsTargetQueryPorts(args []string) bool {
	var words []string
	for i := 0; i < len(args); i++ {
		tok := args[i]
		if tok == "--" {
			break
		}
		key, _, hasEq := splitFlagToken(tok)
		if key == "--host" || key == "-host" {
			return false
		}
		if strings.HasPrefix(tok, "-") {
			if !hasEq {
				switch key {
				case "--receipt", "-receipt", "--plan-out", "-plan-out",
					"--max-files", "-max-files", "--max-bytes", "-max-bytes",
					"--max-duration", "-max-duration", "--retry-locked", "-retry-locked",
					"--on-conflict", "-on-conflict":
					i++
				}
			}
			continue
		}
		if isNoHistToken(tok) {
			continue
		}
		words = append(words, strings.ToLower(tok))
		if len(words) == 2 {
			return words[0] == "query" && words[1] == "ports"
		}
	}
	return false
}

// extractHostFlags strips `--host <name>` / `--host=<name>` (and `-host`) from
// args, stopping at `--`.
func extractHostFlags(args []string) (filtered []string, opts remoteHostFlagOpts, err error) {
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
			if key == "--host" || key == "-host" {
				if opts.Present {
					return nil, remoteHostFlagOpts{}, &jsonRefusalError{
						code:   10,
						reason: reasonBadArgument,
						err:    fmt.Errorf("%s may be specified only once", key),
					}
				}
				val, verr := consumeFlagValue(args, &i, key, inlineVal, hasEq)
				if verr != nil {
					return nil, remoteHostFlagOpts{}, &jsonRefusalError{
						code:   10,
						reason: reasonBadArgument,
						err:    fmt.Errorf("%s requires a remote computer name", key),
					}
				}
				val = strings.TrimSpace(val)
				if val == "" || hasControlChar(val) {
					return nil, remoteHostFlagOpts{}, &jsonRefusalError{
						code:   10,
						reason: reasonBadArgument,
						err:    fmt.Errorf("%s requires a valid remote computer name", key),
					}
				}
				if fdsecCredentialToken(val) {
					return nil, remoteHostFlagOpts{}, &jsonRefusalError{
						code:   10,
						reason: reasonBadArgument,
						err:    fmt.Errorf("%s requires a remote computer name, not a credential token", key),
					}
				}
				opts.Name = val
				opts.Present = true
				continue
			}
		}
		filtered = append(filtered, arg)
	}
	return filtered, opts, nil
}

func remoteUsageError(command, hostName, format string, a ...interface{}) error {
	msg := fmt.Sprintf(format, a...)
	if !strings.Contains(strings.ToLower(msg), strings.ToLower(hostName)) {
		msg = fmt.Sprintf("%s (host %q)", msg, hostName)
	}
	return &jsonRefusalError{
		code:   10,
		reason: reasonBadArgument,
		err:    errors.New(msg),
	}
}

func remoteRefuseCommand(command, hostName string, hl *HistoryLogger, args []string) error {
	if strings.TrimSpace(command) == "" {
		command = "unknown"
	}
	setRunHost(hostName)
	hl.SetCommand(command, hostName, command)
	err := remoteUsageError(command, hostName,
		"--host is not supported for command %q on remote computer %q; supported read-only commands (%s) and write/undo commands (%s). Nothing was run locally.",
		command, hostName, remoteReadCommandList, remoteWriteCommandList)
	usageRefusal(command, args, reasonBadArgument, "%s", err.Error())
	hl.SetError(err)
	return errLineFailed
}

func remoteFail(command, hostName string, args []string, hl *HistoryLogger, err error) error {
	setRunHost(hostName)
	beginRun(runActs, command, hostName, args)
	hl.SetCommand(command, hostName, command)
	reportRunError(err, hl)
	return err
}

func remoteMCPErrorToCLI(hostName string, err error) error {
	if err == nil {
		return nil
	}
	if errors.Is(err, context.Canceled) || errors.Is(err, context.DeadlineExceeded) {
		return errRunStopped
	}
	var re *remoteMCPError
	if !errors.As(err, &re) {
		return exitClassf(15, "remote computer %q: %s", hostName, err.Error())
	}
	switch re.Kind {
	case remoteErrUnknownHost:
		return &jsonRefusalError{code: 10, reason: reasonBadArgument, err: errors.New(re.Message)}
	case remoteErrUnreachable, remoteErrTransportDrop:
		return exitClassf(15, "%s", re.Message)
	case remoteErrNoFileDO:
		return exitClassf(11, "%s", re.Message)
	case remoteErrNoMCP, remoteErrNoTool, remoteErrRemote, remoteErrPoolClosed:
		return exitClassf(2, "%s", re.Message)
	default:
		return exitClassf(2, "%s", re.Message)
	}
}

func isRemoteWriteVerb(v string) bool {
	switch v {
	case "replace-text", "write-text", "copy", "move", "delete", "undo", "power":
		return true
	}
	return false
}

func checkRemoteUnsupportedCrossCutting(hostName string, receiptOpts ReceiptOptions, allowDryRun bool) error {
	switch {
	case receiptOpts.Explicit:
		return remoteUsageError("unknown", hostName, "--receipt is not supported with --host %q", hostName)
	case !allowDryRun && activeDryRun().DryRun:
		return remoteUsageError("unknown", hostName, "--dry-run is not supported with --host %q", hostName)
	case activeDryRun().PlanOut != "":
		return remoteUsageError("unknown", hostName, "--plan-out is not supported with --host %q", hostName)
	case activeAtomic().Atomic:
		return remoteUsageError("unknown", hostName, "--atomic is not supported with --host %q", hostName)
	case activeLockRetry().Budget > 0:
		return remoteUsageError("unknown", hostName, "--retry-locked is not supported with --host %q", hostName)
	case activeResume().Any():
		return remoteUsageError("unknown", hostName, "--resume is not supported with --host %q", hostName)
	case !pendingRunModes.IsDefault():
		return remoteUsageError("unknown", hostName, "run mode flags (--turbo, --background, --verified) are not supported with --host %q", hostName)
	}
	return nil
}

func isRemoteInfoWord(w string) bool {
	switch strings.ToLower(w) {
	case "info", "i":
		return true
	}
	return false
}

func isRemoteInfoModifier(w string) bool {
	switch strings.ToLower(w) {
	case "short", "s", "health":
		return true
	}
	return false
}

func isRemoteTargetReadVerb(v string) bool {
	switch v {
	case "list", "sizes", "exists", "hash", "read-text", "find-text", "wait":
		return true
	}
	return false
}

func androidRefuseCommand(command, hostName string, hl *HistoryLogger, args []string) error {
	if strings.TrimSpace(command) == "" {
		command = "unknown"
	}
	setRunHost(hostName)
	hl.SetCommand(command, hostName, command)
	err := remoteUsageError(command, hostName,
		"--host is not supported for command %q on Android device %q; supported Android commands: %s. Nothing was run locally.",
		command, hostName, androidCLICommandList)
	usageRefusal(command, args, reasonBadArgument, "%s", err.Error())
	hl.SetError(err)
	return errLineFailed
}

func emitAndroidMachineAnswer(command, hostName string, rawArgs []string, ans machineAnswer, hl *HistoryLogger, batch bool, warn *deviceLeaseWarning) error {
	var buf bytes.Buffer
	enc := json.NewEncoder(&buf)
	enc.SetEscapeHTML(false)
	if err := enc.Encode(ans); err != nil {
		return remoteFail(command, hostName, rawArgs, hl, exitClassf(2, "Android device %q: cannot encode JSON answer: %v", hostName, err))
	}
	raw := bytes.TrimSpace(buf.Bytes())
	targetHost := ans.Host
	if targetHost == "" {
		targetHost = hostName
	}
	return emitRemoteToolResult(command, targetHost, rawArgs, remoteMCPResult{
		Host:              targetHost,
		StructuredContent: raw,
		IsError:           ans.ExitCode == 2 || ans.ExitCode >= 10 || ans.ExitCode < 0,
	}, hl, batch, warn)
}

func remoteDispatchAndroidRead(command, toolName string, rawArgs, rest []string, host remoteHost, cfg remoteHostsConfig, hl *HistoryLogger, batch bool, build remoteArgBuilder) error {
	toolArgs, noHist, err := build(command, host.Name, rest)
	if noHist && hl != nil {
		hl.enabled = false
	}
	if err != nil {
		return remoteFail(command, host.Name, rawArgs, hl, err)
	}
	setRunHost(host.Name)
	ctx := inspectContext()
	hookRes := runDeviceHostHookForHost(ctx, &cfg, host)
	if hookRes.Refused {
		return cliRefuseForeignDeviceLease(command, host.Name, rawArgs, hookRes.Warning, hl, batch)
	}
	runner := defaultADBRunnerFactory(cfg)
	ans, _ := dispatchADBReadTool(ctx, runner, host, toolName, toolArgs)
	hookRes = runDeviceHostHookPostADB(ctx, &cfg, host, ans.Host, hookRes)
	return emitAndroidMachineAnswer(command, host.Name, rawArgs, ans, hl, batch, hookRes.Warning)
}

func remoteDispatchAndroidWrite(command string, spec remoteWriteSpec, rawArgs []string, host remoteHost, cfg remoteHostsConfig, hl *HistoryLogger, batch bool) error {
	origHistEnabled := hl != nil && hl.enabled
	if hl != nil {
		hl.enabled = false
	}
	noHist := spec.noHist || noHistoryFlag || !origHistEnabled
	fullCmd := remoteFullHostCommand(host.Name, rawArgs)
	setRunHost(host.Name)
	ctx := inspectContext()
	hookRes := runDeviceHostHookForHost(ctx, &cfg, host)
	if hookRes.Refused {
		return cliRefuseForeignDeviceLease(command, host.Name, rawArgs, hookRes.Warning, hl, batch)
	}
	runner := defaultADBRunnerFactory(cfg)
	opt := adbWriteOptions{
		NoHistory:   noHist,
		Origin:      "cli",
		FullCommand: fullCmd,
		Command:     command,
	}
	ans, _ := dispatchADBWriteTool(ctx, runner, host, spec.toolName, spec.toolArgs, opt)
	hookRes = runDeviceHostHookPostADB(ctx, &cfg, host, ans.Host, hookRes)
	return emitAndroidMachineAnswer(command, host.Name, rawArgs, ans, hl, batch, hookRes.Warning)
}

func dispatchAndroidCLI(verb string, args, rest []string, host remoteHost, cfg remoteHostsConfig, receiptOpts ReceiptOptions, hl *HistoryLogger, batch bool) error {
	setRunHost(host.Name)
	refuseName := verb
	switch verb {
	case "archive":
		refuseName = "archive"
		if len(rest) > 0 {
			refuseName = "archive " + strings.ToLower(rest[0])
		}
		return androidRefuseCommand(refuseName, host.Name, hl, args)
	case "query":
		if len(rest) == 0 || !strings.EqualFold(rest[0], "processes") {
			refuseName = "query"
			if len(rest) > 0 {
				refuseName = "query " + strings.ToLower(rest[0])
			}
			return androidRefuseCommand(refuseName, host.Name, hl, args)
		}
	case "android":
		if len(rest) == 0 {
			return androidRefuseCommand("android", host.Name, hl, args)
		}
		sub := strings.ToLower(rest[0])
		if sub != "log" && sub != "packages" {
			return androidRefuseCommand("android "+sub, host.Name, hl, args)
		}
	case "list", "sizes", "exists", "info", "read-text", "hash", "copy", "move", "delete", "wait":
	default:
		return androidRefuseCommand(refuseName, host.Name, hl, args)
	}

	isWrite := verb == "copy" || verb == "move" || verb == "delete"
	if err := checkRemoteUnsupportedCrossCutting(host.Name, receiptOpts, isWrite); err != nil {
		usageRefusal(verb, args, reasonBadArgument, "%s", err.Error())
		hl.SetError(err)
		return errLineFailed
	}

	switch verb {
	case "list":
		return remoteDispatchAndroidRead("list", "list", args, rest, host, cfg, hl, batch, remoteBuildListArgs)
	case "sizes":
		return remoteDispatchAndroidRead("sizes", "sizes", args, rest, host, cfg, hl, batch, remoteBuildSizesArgs)
	case "exists":
		return remoteDispatchAndroidRead("exists", "exists", args, rest, host, cfg, hl, batch, remoteBuildExistsArgs)
	case "info":
		return remoteDispatchAndroidRead("info", "file_info", args, rest, host, cfg, hl, batch, remoteBuildAndroidInfoArgs)
	case "query":
		return remoteDispatchAndroidRead("query processes", "processes", args, rest[1:], host, cfg, hl, batch, remoteBuildProcessesArgs)
	case "wait":
		return remoteHandleAndroidWait(args, rest, host, cfg, hl, batch)
	case "android":
		sub := strings.ToLower(rest[0])
		switch sub {
		case "log":
			return remoteDispatchAndroidRead("android log", "android_log", args, rest[1:], host, cfg, hl, batch, remoteBuildAndroidLogArgs)
		case "packages":
			toolArgs, noHist, err := remoteBuildAndroidPackagesArgs("android packages", host.Name, rest[1:])
			if noHist && hl != nil {
				hl.enabled = false
			}
			if err != nil {
				return remoteFail("android packages", host.Name, args, hl, err)
			}
			spec := remoteWriteSpec{toolName: "android_packages", toolArgs: toolArgs, noHist: noHist}
			return remoteDispatchAndroidWrite("android packages", spec, args, host, cfg, hl, batch)
		default:
			return androidRefuseCommand("android "+sub, host.Name, hl, args)
		}
	case "read-text":
		return remoteDispatchAndroidRead("read-text", "read_text", args, rest, host, cfg, hl, batch, remoteBuildReadTextArgs)
	case "hash":
		return remoteDispatchAndroidRead("hash", "checksum", args, rest, host, cfg, hl, batch, remoteBuildHashArgs)
	case "copy":
		spec, err := remoteBuildCopyMoveSpecFor(false, true, host.Name, rest)
		if err != nil {
			return remoteFailWriteParse("copy", host.Name, args, hl, err)
		}
		return remoteDispatchAndroidWrite("copy", spec, args, host, cfg, hl, batch)
	case "move":
		spec, err := remoteBuildCopyMoveSpecFor(true, true, host.Name, rest)
		if err != nil {
			return remoteFailWriteParse("move", host.Name, args, hl, err)
		}
		return remoteDispatchAndroidWrite("move", spec, args, host, cfg, hl, batch)
	case "delete":
		spec, err := remoteBuildDeleteSpecFor(true, host.Name, rest)
		if err != nil {
			return remoteFailWriteParse("delete", host.Name, args, hl, err)
		}
		return remoteDispatchAndroidWrite("delete", spec, args, host, cfg, hl, batch)
	default:
		return androidRefuseCommand(verb, host.Name, hl, args)
	}
}

// dispatchRemoteCLI routes a --host invocation to the 11 read-only MCP tools,
// the 7 single-host write/undo/power MCP tools, or local reboot-recovery wait
// polling, and refuses everything else.
func dispatchRemoteCLI(args []string, hostName string, receiptOpts ReceiptOptions, hl *HistoryLogger, batch bool) error {
	setRunHost(hostName)
	if len(args) == 0 {
		err := remoteUsageError("unknown", hostName, "no command given for --host %q", hostName)
		usageRefusal("unknown", args, reasonBadArgument, "%s", err.Error())
		hl.SetError(err)
		return errLineFailed
	}

	args = normalizeAliasArgs(args)
	if isHelpWord(args[0]) {
		return remoteRefuseCommand("help", hostName, hl, args)
	}
	if _, ok := extractCommandHelpQuery(args); ok {
		return remoteRefuseCommand("help", hostName, hl, args)
	}

	cfg, cfgErr := loadRemoteHosts()
	var (
		androidHost remoteHost
		isAndroid   bool
	)
	if cfgErr == nil {
		if host, herr := cfg.resolveHost(hostName); herr == nil && host.Kind == remoteHostKindAndroid {
			androidHost, isAndroid = host, true
		} else if herr != nil && isADBHostSelector(hostName) {
			return remoteFail(verbOf(args[0]), hostName, args, hl, remoteUsageError(verbOf(args[0]), hostName, "%v", herr))
		}
	} else if isADBHostSelector(hostName) {
		return remoteFail(verbOf(args[0]), hostName, args, hl, remoteUsageError(verbOf(args[0]), hostName, "%v", cfgErr))
	}
	refuse := func(cmd string) error {
		if isAndroid {
			return androidRefuseCommand(cmd, androidHost.Name, hl, args)
		}
		return remoteRefuseCommand(cmd, hostName, hl, args)
	}

	// Refuse target-first unsupported modifiers/verbs without local os.Stat.
	verb := verbOf(args[0])
	rest := args[1:]
	if verb == "" {
		switch {
		case isRemoteInfoWord(args[0]):
			verb = "info"
		case len(args) >= 2 && isRemoteInfoWord(args[1]):
			verb = "info"
			rest = append([]string{args[0]}, args[2:]...)
		case len(args) >= 2 && isRemoteInfoModifier(args[1]):
			return refuse("info " + strings.ToLower(args[1]))
		case len(args) >= 2 && isRemoteTargetReadVerb(verbOf(args[1])):
			verb = verbOf(args[1])
			rest = append([]string{args[0]}, args[2:]...)
		case len(args) >= 2 && verbOf(args[1]) == "copy":
			verb = "copy"
			rest = append([]string{args[0]}, args[2:]...)
		case len(args) >= 2 && isOperationWord(args[1]) && !isNoHistToken(args[1]):
			return refuse(strings.ToLower(args[1]))
		case len(args) >= 2 && isFdsecOp(args[1]):
			return refuse(strings.ToLower(args[1]))
		default:
			return refuse(args[0])
		}
	}

	if isAndroid {
		return dispatchAndroidCLI(verb, args, rest, androidHost, cfg, receiptOpts, hl, batch)
	}

	if err := checkRemoteUnsupportedCrossCutting(hostName, receiptOpts, isRemoteWriteVerb(verb)); err != nil {
		usageRefusal(verb, args, reasonBadArgument, "%s", err.Error())
		hl.SetError(err)
		return errLineFailed
	}

	switch verb {
	case "wait":
		return remoteHandleWait(rest, hostName, hl, batch)

	case "replace-text":
		return remoteHandleReplaceText(args, rest, hostName, hl, batch)
	case "write-text":
		return remoteHandleWriteText(args, rest, hostName, hl, batch)
	case "copy":
		return remoteHandleCopyMove(false, args, rest, hostName, hl, batch)
	case "move":
		return remoteHandleCopyMove(true, args, rest, hostName, hl, batch)
	case "delete":
		return remoteHandleDelete(args, rest, hostName, hl, batch)
	case "undo":
		return remoteHandleUndo(args, rest, hostName, hl, batch)
	case "power":
		return remoteHandlePower(args, rest, hostName, hl, batch)

	case "list":
		return remoteDispatchTool("list", "list", args, rest, hostName, hl, batch, remoteBuildListArgs)
	case "sizes":
		return remoteDispatchTool("sizes", "sizes", args, rest, hostName, hl, batch, remoteBuildSizesArgs)
	case "exists":
		return remoteDispatchTool("exists", "exists", args, rest, hostName, hl, batch, remoteBuildExistsArgs)
	case "info":
		return remoteDispatchTool("info", "file_info", args, rest, hostName, hl, batch, remoteBuildInfoArgs)
	case "read-text":
		return remoteDispatchTool("read-text", "read_text", args, rest, hostName, hl, batch, remoteBuildReadTextArgs)
	case "find-text":
		return remoteDispatchTool("find-text", "find_text", args, rest, hostName, hl, batch, remoteBuildFindTextArgs)
	case "hash":
		return remoteDispatchTool("hash", "checksum", args, rest, hostName, hl, batch, remoteBuildHashArgs)
	case "compare":
		return remoteHandleCompare(args, rest, hostName, hl, batch)
	case "archive":
		if len(rest) == 0 || !strings.EqualFold(rest[0], "extract") {
			sub := "archive"
			if len(rest) > 0 {
				sub = "archive " + strings.ToLower(rest[0])
			}
			return remoteRefuseCommand(sub, hostName, hl, args)
		}
		return remoteDispatchTool("archive extract", "read_archive", args, rest[1:], hostName, hl, batch, remoteBuildArchiveArgs)
	case "query":
		if len(rest) == 0 {
			return remoteRefuseCommand("query", hostName, hl, args)
		}
		topic := strings.ToLower(rest[0])
		switch topic {
		case "processes":
			return remoteDispatchTool("query processes", "processes", args, rest[1:], hostName, hl, batch, remoteBuildProcessesArgs)
		case "past":
			return remoteDispatchTool("query past", "past", args, rest[1:], hostName, hl, batch, remoteBuildPastArgs)
		default:
			return remoteRefuseCommand("query "+topic, hostName, hl, args)
		}
	case "android":
		refuseName := "android"
		if len(rest) > 0 {
			refuseName = "android " + strings.ToLower(rest[0])
		}
		return remoteRefuseCommand(refuseName, hostName, hl, args)
	default:
		return remoteRefuseCommand(verb, hostName, hl, args)
	}
}

type remoteArgBuilder func(command, hostName string, args []string) (toolArgs map[string]json.RawMessage, noHist bool, err error)

func remoteDispatchTool(command, toolName string, rawArgs, rest []string, hostName string, hl *HistoryLogger, batch bool, build remoteArgBuilder) error {
	toolArgs, noHist, err := build(command, hostName, rest)
	if noHist && hl != nil {
		hl.enabled = false
	}
	if err != nil {
		return remoteFail(command, hostName, rawArgs, hl, err)
	}

	pool := remoteCLIClientFactory()
	defer pool.Close()

	// Validate host before opening any connection so unknown hosts fail with
	// exit class 10 immediately.
	host, herr := pool.lookupHost(hostName)
	if herr != nil {
		return remoteFail(command, hostName, rawArgs, hl, remoteMCPErrorToCLI(hostName, herr))
	}
	setRunHost(host.Name)
	if host.Kind == remoteHostKindAndroid {
		if command == "list" || command == "sizes" || command == "exists" || command == "info" || command == "read-text" || command == "hash" {
			cfg, cfgErr := loadRemoteHosts()
			if cfgErr != nil {
				return remoteFail(command, host.Name, rawArgs, hl, remoteUsageError(command, host.Name, "%v", cfgErr))
			}
			ctx := inspectContext()
			hookRes := runDeviceHostHookForHost(ctx, &cfg, host)
			if hookRes.Refused {
				return cliRefuseForeignDeviceLease(command, host.Name, rawArgs, hookRes.Warning, hl, batch)
			}
			runner := defaultADBRunnerFactory(cfg)
			ans, _ := dispatchADBReadTool(ctx, runner, host, toolName, toolArgs)
			hookRes = runDeviceHostHookPostADB(ctx, &cfg, host, ans.Host, hookRes)
			return emitAndroidMachineAnswer(command, host.Name, rawArgs, ans, hl, batch, hookRes.Warning)
		}
		return androidRefuseCommand(command, host.Name, hl, rawArgs)
	}

	ctx := inspectContext()
	hookRes := runDeviceHostHookForHost(ctx, nil, host)
	if hookRes.Refused {
		return cliRefuseForeignDeviceLease(command, host.Name, rawArgs, hookRes.Warning, hl, batch)
	}
	res, cerr := pool.callTool(ctx, host.Name, toolName, toolArgs, true)
	if cerr != nil {
		return remoteFail(command, host.Name, rawArgs, hl, remoteMCPErrorToCLI(host.Name, cerr))
	}
	return emitRemoteToolResult(command, host.Name, rawArgs, res, hl, batch, hookRes.Warning)
}

// --- Remote wait (online recovery, --absent, and remote condition forward) ---

func remoteDispatchAndroidWaitParsed(rawArgs []string, host remoteHost, cfg remoteHostsConfig, hl *HistoryLogger, batch bool, probeMode, absent bool, timeout, poll time.Duration, hasPoll bool, toolArgs map[string]json.RawMessage) error {
	if probeMode {
		toolArgs = make(map[string]json.RawMessage)
		if err := remoteSetJSON(toolArgs, "timeout", timeout.String()); err != nil {
			return remoteFail("wait", host.Name, rawArgs, hl, err)
		}
		if hasPoll {
			if err := remoteSetJSON(toolArgs, "poll", poll.String()); err != nil {
				return remoteFail("wait", host.Name, rawArgs, hl, err)
			}
		}
		if absent {
			if err := remoteSetJSON(toolArgs, "absent", true); err != nil {
				return remoteFail("wait", host.Name, rawArgs, hl, err)
			}
		}
	}
	setRunHost(host.Name)
	ctx := inspectContext()
	hookRes := runDeviceHostHookForHost(ctx, &cfg, host)
	if hookRes.Refused {
		return cliRefuseForeignDeviceLease("wait", host.Name, rawArgs, hookRes.Warning, hl, batch)
	}
	runner := defaultADBRunnerFactory(cfg)
	ans, _ := dispatchADBReadTool(ctx, runner, host, "wait", toolArgs)
	hookRes = runDeviceHostHookPostADB(ctx, &cfg, host, ans.Host, hookRes)
	return emitAndroidMachineAnswer("wait", host.Name, rawArgs, ans, hl, batch, hookRes.Warning)
}

func remoteHandleAndroidWait(rawArgs, rest []string, host remoteHost, cfg remoteHostsConfig, hl *HistoryLogger, batch bool) error {
	probeMode, absent, timeout, poll, hasPoll, noHist, toolArgs, err := parseRemoteWaitArgs(host.Name, rest)
	if noHist && hl != nil {
		hl.enabled = false
	}
	if err != nil {
		return remoteFail("wait", host.Name, rawArgs, hl, err)
	}
	return remoteDispatchAndroidWaitParsed(rawArgs, host, cfg, hl, batch, probeMode, absent, timeout, poll, hasPoll, toolArgs)
}

func remoteHandleWait(rest []string, hostName string, hl *HistoryLogger, batch bool) error {
	rawArgs := append([]string{"wait"}, rest...)
	probeMode, absent, timeout, poll, hasPoll, noHist, toolArgs, err := parseRemoteWaitArgs(hostName, rest)
	if noHist && hl != nil {
		hl.enabled = false
	}
	if err != nil {
		return remoteFail("wait", hostName, rawArgs, hl, err)
	}

	pool := remoteCLIClientFactory()
	defer pool.Close()

	host, herr := pool.lookupHost(hostName)
	if herr != nil {
		return remoteFail("wait", hostName, rawArgs, hl, remoteMCPErrorToCLI(hostName, herr))
	}
	setRunHost(host.Name)
	if host.Kind == remoteHostKindAndroid {
		cfg, cfgErr := loadRemoteHosts()
		if cfgErr != nil {
			return remoteFail("wait", host.Name, rawArgs, hl, remoteUsageError("wait", host.Name, "%v", cfgErr))
		}
		return remoteDispatchAndroidWaitParsed(rawArgs, host, cfg, hl, batch, probeMode, absent, timeout, poll, hasPoll, toolArgs)
	}

	if !probeMode {
		ctx := inspectContext()
		hookRes := runDeviceHostHookForHost(ctx, nil, host)
		if hookRes.Refused {
			return cliRefuseForeignDeviceLease("wait", host.Name, rawArgs, hookRes.Warning, hl, batch)
		}
		res, cerr := pool.callTool(ctx, host.Name, "wait", toolArgs, true)
		if cerr != nil {
			return remoteFail("wait", host.Name, rawArgs, hl, remoteMCPErrorToCLI(host.Name, cerr))
		}
		return emitRemoteToolResult("wait", host.Name, rawArgs, res, hl, batch, hookRes.Warning)
	}

	hookCtx := inspectContext()
	hookRes := runDeviceHostHookForHost(hookCtx, nil, host)
	if hookRes.Refused {
		return cliRefuseForeignDeviceLease("wait", host.Name, rawArgs, hookRes.Warning, hl, batch)
	}
	setRunDeviceLeaseWarning(hookRes.Warning)
	printDeviceLeaseWarningStderr(hookRes.Warning)

	cond := "host-online"
	if absent {
		cond = "host-absent"
	}
	hl.SetCommand("wait", host.Name, cond)
	beginRun(runActs, "wait", host.Name, rawArgs)
	runStep("wait", fmt.Sprintf("Waiting for %s on %q (timeout %s)", cond, host.Name, timeout))

	pollInterval := defaultRemoteWaitPoll
	if hasPoll {
		pollInterval = poll
	}
	ctx := inspectContext()
	start := waitNowFn()
	deadline := start.Add(timeout)
	attempts := 0
	var lastVersion string
	var lastErrMsg string

	for {
		if ctx.Err() != nil {
			return errRunStopped
		}
		now := waitNowFn()
		remaining := deadline.Sub(now)
		if attempts > 0 && remaining <= 0 {
			break
		}
		attemptCtx := ctx
		var cancel context.CancelFunc
		if remaining > 0 {
			attemptCtx, cancel = context.WithTimeout(ctx, remaining)
		}
		attempts++
		probe, perr := pool.probe(attemptCtx, host.Name)
		if cancel != nil {
			cancel()
		}
		if ctx.Err() != nil {
			return errRunStopped
		}

		elapsed := waitNowFn().Sub(start)
		if elapsed < 0 {
			elapsed = 0
		}

		if !absent {
			if perr == nil {
				runData("host", probe.Host)
				runData("condition", cond)
				runData("satisfied", true)
				runData("remoteVersion", probe.Version)
				runData("attempts", attempts)
				runData("elapsedMs", elapsed.Milliseconds())
				runNumber("attempts", attempts)
				if !jsonOutputMode && !quietMode {
					if probe.Version != "" {
						fmt.Printf("Ready: remote computer %q answered (FileDO %s) after %d attempt(s) in %s\n", probe.Host, probe.Version, attempts, formatWaitDuration(elapsed))
					} else {
						fmt.Printf("Ready: remote computer %q answered after %d attempt(s) in %s\n", probe.Host, attempts, formatWaitDuration(elapsed))
					}
				}
				hl.SetSuccess()
				return nil
			}
			var re *remoteMCPError
			if errors.As(perr, &re) && (re.Kind == remoteErrUnknownHost || re.Kind == remoteErrNoFileDO || re.Kind == remoteErrNoMCP) {
				cliErr := remoteMCPErrorToCLI(host.Name, perr)
				reportRunError(cliErr, hl)
				return cliErr
			}
			lastErrMsg = perr.Error()
		} else {
			if perr != nil {
				var re *remoteMCPError
				if errors.As(perr, &re) && (re.Kind == remoteErrUnreachable || re.Kind == remoteErrTransportDrop) {
					runData("host", host.Name)
					runData("condition", cond)
					runData("satisfied", true)
					if lastVersion != "" {
						runData("remoteVersion", lastVersion)
					}
					runData("attempts", attempts)
					runData("elapsedMs", elapsed.Milliseconds())
					runData("lastError", perr.Error())
					runNumber("attempts", attempts)
					if !jsonOutputMode && !quietMode {
						fmt.Printf("Ready: remote computer %q is unreachable after %d attempt(s) in %s\n", host.Name, attempts, formatWaitDuration(elapsed))
					}
					hl.SetSuccess()
					return nil
				}
				if errors.Is(perr, context.DeadlineExceeded) {
					lastErrMsg = perr.Error()
					break
				}
				cliErr := remoteMCPErrorToCLI(host.Name, perr)
				reportRunError(cliErr, hl)
				return cliErr
			}
			lastVersion = probe.Version
			lastErrMsg = fmt.Sprintf("remote computer %q is still responding", host.Name)
		}

		remaining = deadline.Sub(waitNowFn())
		if remaining <= 0 {
			break
		}
		sleepFor := pollInterval
		if sleepFor > remaining {
			sleepFor = remaining
		}
		if !remoteWaitSleep(ctx, sleepFor) {
			return errRunStopped
		}
	}

	elapsed := waitNowFn().Sub(start)
	if elapsed < 0 {
		elapsed = 0
	}
	runData("host", host.Name)
	runData("condition", cond)
	runData("satisfied", false)
	if lastVersion != "" {
		runData("remoteVersion", lastVersion)
	}
	runData("attempts", attempts)
	runData("elapsedMs", elapsed.Milliseconds())
	if lastErrMsg != "" {
		runData("lastError", lastErrMsg)
	}
	runNumber("attempts", attempts)
	runNext(outcomeNext{Retryable: true, AllowOption: "--timeout", Hint: "Increase --timeout or check the remote computer's SSH reachability and power state."})

	msg := fmt.Sprintf("timed out after %s waiting for remote computer %q (%s) after %d attempt(s)", formatWaitDuration(elapsed), host.Name, cond, attempts)
	if lastErrMsg != "" {
		msg += ": " + lastErrMsg
	}
	timeoutErr := &jsonRefusalError{code: 2, reason: reasonTimeout, err: errors.New(msg)}
	reportRunError(timeoutErr, hl)
	return timeoutErr
}

func remoteWaitSleep(ctx context.Context, d time.Duration) bool {
	if d <= 0 {
		return ctx.Err() == nil
	}
	t := time.NewTimer(d)
	defer t.Stop()
	select {
	case <-t.C:
		return ctx.Err() == nil
	case <-ctx.Done():
		return false
	}
}

func parseRemoteWaitArgs(hostName string, args []string) (probeMode, absent bool, timeout, poll time.Duration, hasPoll, noHist bool, toolArgs map[string]json.RawMessage, err error) {
	toolArgs = make(map[string]json.RawMessage)
	var (
		hasTimeout   bool
		hasOtherCond bool
		hasPath      bool
		pids         []int
		contains     []string
		endOpts      bool
		timeoutRaw   string
		pollRaw      string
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
			switch key {
			case "--timeout", "-timeout", "-t", "--max-wait", "-max-wait":
				v, cerr := consumeFlagValue(args, &i, key, inlineVal, hasEq)
				if cerr != nil {
					return false, false, 0, 0, false, noHist, nil, cerr
				}
				d, derr := parseWaitDuration(v)
				if derr != nil {
					return false, false, 0, 0, false, noHist, nil, remoteUsageError("wait", hostName, "%s: %v", key, derr)
				}
				timeout, timeoutRaw, hasTimeout = d, strings.TrimSpace(v), true
				continue
			case "--poll", "-poll", "--interval", "-interval":
				v, cerr := consumeFlagValue(args, &i, key, inlineVal, hasEq)
				if cerr != nil {
					return false, false, 0, 0, false, noHist, nil, cerr
				}
				d, derr := parseWaitDuration(v)
				if derr != nil {
					return false, false, 0, 0, false, noHist, nil, remoteUsageError("wait", hostName, "%s: %v", key, derr)
				}
				poll, pollRaw, hasPoll = d, strings.TrimSpace(v), true
				continue
			case "--absent", "-absent", "--gone", "-gone", "--missing", "-missing", "--not-exists", "-not-exists":
				absent = true
				if hasEq {
					if err := remoteCheckStringVal(hostName, key, inlineVal); err != nil {
						return false, false, 0, 0, false, noHist, nil, err
					}
					if hasPath {
						return false, false, 0, 0, false, noHist, nil, remoteUsageError("wait", hostName, "wait accepts one target path")
					}
					hasPath, hasOtherCond = true, true
					if err := remoteSetJSON(toolArgs, "path", inlineVal); err != nil {
						return false, false, 0, 0, false, noHist, nil, err
					}
				}
				if err := remoteSetJSON(toolArgs, "absent", true); err != nil {
					return false, false, 0, 0, false, noHist, nil, err
				}
				continue
			case "--exists", "-exists":
				hasOtherCond = true
				if hasEq {
					if err := remoteCheckStringVal(hostName, key, inlineVal); err != nil {
						return false, false, 0, 0, false, noHist, nil, err
					}
					if hasPath {
						return false, false, 0, 0, false, noHist, nil, remoteUsageError("wait", hostName, "wait accepts one target path")
					}
					hasPath = true
					if err := remoteSetJSON(toolArgs, "path", inlineVal); err != nil {
						return false, false, 0, 0, false, noHist, nil, err
					}
				}
				if err := remoteSetJSON(toolArgs, "exists", true); err != nil {
					return false, false, 0, 0, false, noHist, nil, err
				}
				continue
			case "--stable", "-stable":
				hasOtherCond = true
				val := defaultWaitStableFor.String()
				if hasEq {
					val = strings.TrimSpace(inlineVal)
				} else if i+1 < len(args) && !strings.HasPrefix(args[i+1], "-") && !strings.ContainsAny(args[i+1], `\/:`) {
					if _, derr := parseWaitDuration(args[i+1]); derr == nil {
						val = strings.TrimSpace(args[i+1])
						i++
					}
				}
				if _, derr := parseWaitDuration(val); derr != nil {
					return false, false, 0, 0, false, noHist, nil, remoteUsageError("wait", hostName, "%s: %v", key, derr)
				}
				if err := remoteSetJSON(toolArgs, "stable", val); err != nil {
					return false, false, 0, 0, false, noHist, nil, err
				}
				continue
			case "--stable-for", "-stable-for":
				hasOtherCond = true
				v, cerr := consumeFlagValue(args, &i, key, inlineVal, hasEq)
				if cerr != nil {
					return false, false, 0, 0, false, noHist, nil, cerr
				}
				if _, derr := parseWaitDuration(v); derr != nil {
					return false, false, 0, 0, false, noHist, nil, remoteUsageError("wait", hostName, "%s: %v", key, derr)
				}
				if err := remoteSetJSON(toolArgs, "stable", strings.TrimSpace(v)); err != nil {
					return false, false, 0, 0, false, noHist, nil, err
				}
				continue
			case "--unlocked", "-unlocked", "--readable", "-readable", "--free", "-free":
				hasOtherCond = true
				if hasEq {
					if err := remoteCheckStringVal(hostName, key, inlineVal); err != nil {
						return false, false, 0, 0, false, noHist, nil, err
					}
					if hasPath {
						return false, false, 0, 0, false, noHist, nil, remoteUsageError("wait", hostName, "wait accepts one target path")
					}
					hasPath = true
					if err := remoteSetJSON(toolArgs, "path", inlineVal); err != nil {
						return false, false, 0, 0, false, noHist, nil, err
					}
				}
				if err := remoteSetJSON(toolArgs, "unlocked", true); err != nil {
					return false, false, 0, 0, false, noHist, nil, err
				}
				continue
			case "--contains", "-contains", "--line", "-line", "--text", "-text", "--match", "-match", "--or", "-or":
				hasOtherCond = true
				v, cerr := consumeFlagValue(args, &i, key, inlineVal, hasEq)
				if cerr != nil {
					return false, false, 0, 0, false, noHist, nil, cerr
				}
				if err := remoteCheckStringVal(hostName, key, v); err != nil {
					return false, false, 0, 0, false, noHist, nil, err
				}
				contains = append(contains, v)
				continue
			case "--from-start", "-from-start":
				hasOtherCond = true
				if hasEq {
					return false, false, 0, 0, false, noHist, nil, remoteUsageError("wait", hostName, "%s does not take a value", key)
				}
				if err := remoteSetJSON(toolArgs, "from-start", true); err != nil {
					return false, false, 0, 0, false, noHist, nil, err
				}
				continue
			case "--pid", "-pid", "--process", "-process", "--proc", "-proc":
				hasOtherCond = true
				n, cerr := remoteConsumePositiveInt(args, &i, key, inlineVal, hasEq, hostName, "wait")
				if cerr != nil {
					return false, false, 0, 0, false, noHist, nil, cerr
				}
				pids = append(pids, n)
				continue
			case "--any", "-any":
				hasOtherCond = true
				if hasEq {
					return false, false, 0, 0, false, noHist, nil, remoteUsageError("wait", hostName, "%s does not take a value", key)
				}
				if err := remoteSetJSON(toolArgs, "any", true); err != nil {
					return false, false, 0, 0, false, noHist, nil, err
				}
				continue
			case "--all", "-all":
				hasOtherCond = true
				if hasEq {
					return false, false, 0, 0, false, noHist, nil, remoteUsageError("wait", hostName, "%s does not take a value", key)
				}
				if err := remoteSetJSON(toolArgs, "all", true); err != nil {
					return false, false, 0, 0, false, noHist, nil, err
				}
				continue
			case "--allow-missing", "-allow-missing":
				hasOtherCond = true
				if hasEq {
					return false, false, 0, 0, false, noHist, nil, remoteUsageError("wait", hostName, "%s does not take a value", key)
				}
				if err := remoteSetJSON(toolArgs, "allow-missing", true); err != nil {
					return false, false, 0, 0, false, noHist, nil, err
				}
				continue
			case "--port", "-port":
				hasOtherCond = true
				v, cerr := consumeFlagValue(args, &i, key, inlineVal, hasEq)
				if cerr != nil {
					return false, false, 0, 0, false, noHist, nil, cerr
				}
				if err := remoteCheckStringVal(hostName, key, v); err != nil {
					return false, false, 0, 0, false, noHist, nil, err
				}
				if err := remoteSetJSON(toolArgs, "port", strings.TrimSpace(v)); err != nil {
					return false, false, 0, 0, false, noHist, nil, err
				}
				continue
			case "--while-pid", "-while-pid":
				hasOtherCond = true
				n, cerr := remoteConsumePositiveInt(args, &i, key, inlineVal, hasEq, hostName, "wait")
				if cerr != nil {
					return false, false, 0, 0, false, noHist, nil, cerr
				}
				if err := remoteSetJSON(toolArgs, "while-pid", n); err != nil {
					return false, false, 0, 0, false, noHist, nil, err
				}
				continue
			case "--listen-pid", "-listen-pid":
				hasOtherCond = true
				n, cerr := remoteConsumePositiveInt(args, &i, key, inlineVal, hasEq, hostName, "wait")
				if cerr != nil {
					return false, false, 0, 0, false, noHist, nil, cerr
				}
				if err := remoteSetJSON(toolArgs, "listen-pid", n); err != nil {
					return false, false, 0, 0, false, noHist, nil, err
				}
				continue
			}
			if strings.HasPrefix(tok, "-") {
				return false, false, 0, 0, false, noHist, nil, remoteUsageError("wait", hostName, "option %q is not supported with --host %q on wait", tok, hostName)
			}
		}
		if err := remoteCheckStringVal(hostName, "path", tok); err != nil {
			return false, false, 0, 0, false, noHist, nil, err
		}
		if hasPath {
			return false, false, 0, 0, false, noHist, nil, remoteUsageError("wait", hostName, "wait accepts one target path")
		}
		hasPath, hasOtherCond = true, true
		if err := remoteSetJSON(toolArgs, "path", tok); err != nil {
			return false, false, 0, 0, false, noHist, nil, err
		}
	}

	if !hasTimeout {
		return false, false, 0, 0, false, noHist, nil, remoteUsageError("wait", hostName, "wait requires --timeout <duration> (for example --timeout 30s)")
	}
	if !hasOtherCond && !hasPath {
		return true, absent, timeout, poll, hasPoll, noHist, nil, nil
	}
	if len(contains) > 0 {
		if err := remoteSetJSON(toolArgs, "contains", contains); err != nil {
			return false, false, 0, 0, false, noHist, nil, err
		}
	}
	if len(pids) > 0 {
		if err := remoteSetJSON(toolArgs, "pid", pids); err != nil {
			return false, false, 0, 0, false, noHist, nil, err
		}
	}
	if err := remoteSetJSON(toolArgs, "timeout", timeoutRaw); err != nil {
		return false, false, 0, 0, false, noHist, nil, err
	}
	if hasPoll {
		if err := remoteSetJSON(toolArgs, "poll", pollRaw); err != nil {
			return false, false, 0, 0, false, noHist, nil, err
		}
	}
	return false, absent, timeout, poll, hasPoll, noHist, toolArgs, nil
}

// --- Argument builders for the remaining 10 read-only commands ---

func remoteBuildListArgs(command, hostName string, args []string) (map[string]json.RawMessage, bool, error) {
	out := make(map[string]json.RawMessage)
	var paths, names []string
	var noHist, endOpts bool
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
			switch key {
			case "--recursive", "-recursive", "-r":
				if hasEq {
					return nil, noHist, remoteUsageError(command, hostName, "%s does not take a value", key)
				}
				continue
			case "--name", "-name", "--glob", "-glob":
				patterns, err := remoteConsumeNameGlob(args, &i, key, inlineVal, hasEq, hostName, command)
				if err != nil {
					return nil, noHist, err
				}
				names = append(names, patterns...)
				continue
			case "--newer", "-newer", "--since", "-since":
				if err := remoteConsumeInto(out, "newer", args, &i, key, inlineVal, hasEq, hostName, command); err != nil {
					return nil, noHist, err
				}
				continue
			case "--older", "-older", "--before", "-before":
				if err := remoteConsumeInto(out, "older", args, &i, key, inlineVal, hasEq, hostName, command); err != nil {
					return nil, noHist, err
				}
				continue
			case "--min-size", "-min-size", "--larger", "-larger":
				if err := remoteConsumeInto(out, "min-size", args, &i, key, inlineVal, hasEq, hostName, command); err != nil {
					return nil, noHist, err
				}
				continue
			case "--max-size", "-max-size", "--smaller", "-smaller":
				if err := remoteConsumeInto(out, "max-size", args, &i, key, inlineVal, hasEq, hostName, command); err != nil {
					return nil, noHist, err
				}
				continue
			case "--type", "-type":
				v, err := remoteConsumeNonEmpty(args, &i, key, inlineVal, hasEq, hostName, command)
				if err != nil {
					return nil, noHist, err
				}
				if err := remoteSetJSON(out, "type", strings.ToLower(strings.TrimSpace(v))); err != nil {
					return nil, noHist, err
				}
				continue
			case "--dirs", "-dirs":
				if hasEq {
					return nil, noHist, remoteUsageError(command, hostName, "%s does not take a value", key)
				}
				if err := remoteSetJSON(out, "type", "dir"); err != nil {
					return nil, noHist, err
				}
				continue
			case "--sort", "-sort":
				v, err := remoteConsumeNonEmpty(args, &i, key, inlineVal, hasEq, hostName, command)
				if err != nil {
					return nil, noHist, err
				}
				if err := remoteSetJSON(out, "sort", strings.ToLower(strings.TrimSpace(v))); err != nil {
					return nil, noHist, err
				}
				continue
			case "--asc", "-asc":
				if err := remoteBoolInto(out, "asc", key, hasEq, hostName, command); err != nil {
					return nil, noHist, err
				}
				continue
			case "--desc", "-desc", "--reverse", "-reverse":
				if err := remoteBoolInto(out, "desc", key, hasEq, hostName, command); err != nil {
					return nil, noHist, err
				}
				continue
			case "--links", "-links":
				if err := remoteBoolInto(out, "links", key, hasEq, hostName, command); err != nil {
					return nil, noHist, err
				}
				continue
			case "--exclude-hidden", "-exclude-hidden":
				if err := remoteBoolInto(out, "exclude-hidden", key, hasEq, hostName, command); err != nil {
					return nil, noHist, err
				}
				continue
			case "--gitignore", "-gitignore":
				b, err := parseBoolFlagValue(key, inlineVal, hasEq)
				if err != nil {
					return nil, noHist, remoteUsageError(command, hostName, "%v", err)
				}
				if err := remoteSetJSON(out, "gitignore", b); err != nil {
					return nil, noHist, err
				}
				continue
			case "--summary-only", "-summary-only":
				if err := remoteBoolInto(out, "summary-only", key, hasEq, hostName, command); err != nil {
					return nil, noHist, err
				}
				continue
			case "--fingerprint", "-fingerprint":
				if err := remoteBoolInto(out, "fingerprint", key, hasEq, hostName, command); err != nil {
					return nil, noHist, err
				}
				continue
			case "--hash", "-hash":
				algo := "sha256"
				if hasEq {
					var err error
					if algo, err = normalizeHashAlgo(inlineVal); err != nil {
						return nil, noHist, remoteUsageError(command, hostName, "%v", err)
					}
				}
				if err := remoteSetJSON(out, "hash", algo); err != nil {
					return nil, noHist, err
				}
				continue
			case "--depth", "-depth", "--max-depth", "-max-depth":
				n, err := remoteConsumeNonNegInt(args, &i, key, inlineVal, hasEq, hostName, command)
				if err != nil {
					return nil, noHist, err
				}
				if err := remoteSetJSON(out, "depth", n); err != nil {
					return nil, noHist, err
				}
				continue
			case "--limit", "-limit", "--top", "-top":
				n, err := remoteConsumeNonNegInt(args, &i, key, inlineVal, hasEq, hostName, command)
				if err != nil {
					return nil, noHist, err
				}
				if err := remoteSetJSON(out, "limit", n); err != nil {
					return nil, noHist, err
				}
				continue
			}
			if strings.HasPrefix(tok, "-") {
				return nil, noHist, remoteUsageError(command, hostName, "option %q is not supported with --host %q on %s", tok, hostName, command)
			}
		}
		if err := remoteCheckStringVal(hostName, "path", tok); err != nil {
			return nil, noHist, err
		}
		paths = append(paths, tok)
	}
	if len(paths) == 0 {
		return nil, noHist, remoteUsageError(command, hostName, "list requires a folder, drive or share path")
	}
	if len(paths) == 1 {
		if err := remoteSetJSON(out, "path", paths[0]); err != nil {
			return nil, noHist, err
		}
	} else {
		if err := remoteSetJSON(out, "paths", paths); err != nil {
			return nil, noHist, err
		}
	}
	if len(names) > 0 {
		if err := remoteSetJSON(out, "name", names); err != nil {
			return nil, noHist, err
		}
	}
	return out, noHist, nil
}

func remoteBuildSizesArgs(command, hostName string, args []string) (map[string]json.RawMessage, bool, error) {
	out := make(map[string]json.RawMessage)
	var paths []string
	var noHist, endOpts bool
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
			switch key {
			case "--depth", "-depth", "--max-depth", "-max-depth":
				n, err := remoteConsumePositiveInt(args, &i, key, inlineVal, hasEq, hostName, command)
				if err != nil {
					return nil, noHist, err
				}
				if err := remoteSetJSON(out, "depth", n); err != nil {
					return nil, noHist, err
				}
				continue
			case "--limit", "-limit", "--top", "-top":
				n, err := remoteConsumeNonNegInt(args, &i, key, inlineVal, hasEq, hostName, command)
				if err != nil {
					return nil, noHist, err
				}
				if err := remoteSetJSON(out, "limit", n); err != nil {
					return nil, noHist, err
				}
				continue
			}
			if strings.HasPrefix(tok, "-") {
				return nil, noHist, remoteUsageError(command, hostName, "option %q is not supported with --host %q on %s", tok, hostName, command)
			}
		}
		if err := remoteCheckStringVal(hostName, "path", tok); err != nil {
			return nil, noHist, err
		}
		paths = append(paths, tok)
	}
	if len(paths) != 1 {
		return nil, noHist, remoteUsageError(command, hostName, "sizes requires exactly one folder path")
	}
	if err := remoteSetJSON(out, "path", paths[0]); err != nil {
		return nil, noHist, err
	}
	return out, noHist, nil
}

func remoteBuildExistsArgs(command, hostName string, args []string) (map[string]json.RawMessage, bool, error) {
	out := make(map[string]json.RawMessage)
	var paths []string
	var noHist, endOpts bool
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
			if key == "--resolve" || key == "-resolve" {
				if err := remoteBoolInto(out, "resolve", key, hasEq, hostName, command); err != nil {
					return nil, noHist, err
				}
				continue
			}
			if strings.HasPrefix(tok, "-") {
				return nil, noHist, remoteUsageError(command, hostName, "option %q is not supported with --host %q on %s", tok, hostName, command)
			}
		}
		if err := remoteCheckStringVal(hostName, "path", tok); err != nil {
			return nil, noHist, err
		}
		paths = append(paths, tok)
	}
	if len(paths) == 0 {
		return nil, noHist, remoteUsageError(command, hostName, "exists requires at least one path")
	}
	if err := remoteSetJSON(out, "paths", paths); err != nil {
		return nil, noHist, err
	}
	return out, noHist, nil
}

func remoteBuildInfoArgs(command, hostName string, args []string) (map[string]json.RawMessage, bool, error) {
	return remoteBuildInfoArgsFor(command, hostName, args, false)
}

func remoteBuildAndroidInfoArgs(command, hostName string, args []string) (map[string]json.RawMessage, bool, error) {
	out, noHist, err := remoteBuildInfoArgsFor(command, hostName, args, true)
	if err != nil {
		return nil, noHist, err
	}
	if _, hasPath := out["path"]; !hasPath {
		if _, hasPaths := out["paths"]; !hasPaths {
			if algo, _, _ := adbArgHashAlgo(out, "hash"); algo != "" {
				return nil, noHist, remoteUsageError(command, hostName, "--hash is not supported for Android device facts; provide a path")
			}
			if on, _, _ := adbArgBool(out, "text"); on {
				return nil, noHist, remoteUsageError(command, hostName, "--text is not supported for Android device facts; provide a path")
			}
			if on, _, _ := adbArgBool(out, "allow-missing"); on {
				return nil, noHist, remoteUsageError(command, hostName, "--allow-missing is not supported for Android device facts; provide a path")
			}
			if rawOnly, ok := out["only"]; ok && len(bytes.TrimSpace(rawOnly)) > 0 && !bytes.Equal(bytes.TrimSpace(rawOnly), []byte("null")) {
				return nil, noHist, remoteUsageError(command, hostName, "--only is not supported for Android device facts; provide a path")
			}
		}
	}
	return out, noHist, nil
}

func remoteBuildInfoArgsFor(command, hostName string, args []string, allowEmpty bool) (map[string]json.RawMessage, bool, error) {
	out := make(map[string]json.RawMessage)
	var paths []string
	var noHist, endOpts bool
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
			switch key {
			case "--hash", "-hash", "--checksum", "-checksum":
				algo := "sha256"
				if hasEq {
					var err error
					if algo, err = normalizeHashAlgo(inlineVal); err != nil {
						return nil, noHist, remoteUsageError(command, hostName, "%v", err)
					}
				}
				if err := remoteSetJSON(out, "hash", algo); err != nil {
					return nil, noHist, err
				}
				continue
			case "--text", "-text", "--text-info", "-text-info":
				if err := remoteBoolInto(out, "text", key, hasEq, hostName, command); err != nil {
					return nil, noHist, err
				}
				continue
			case "--only", "-only":
				if err := remoteConsumeInto(out, "only", args, &i, key, inlineVal, hasEq, hostName, command); err != nil {
					return nil, noHist, err
				}
				continue
			case "--allow-missing", "-allow-missing":
				if err := remoteBoolInto(out, "allow-missing", key, hasEq, hostName, command); err != nil {
					return nil, noHist, err
				}
				continue
			}
			if strings.HasPrefix(tok, "-") {
				return nil, noHist, remoteUsageError(command, hostName, "option %q is not supported with --host %q on %s", tok, hostName, command)
			}
			if isRemoteInfoModifier(tok) && len(paths) > 0 {
				return nil, noHist, remoteUsageError(command, hostName, "modifier %q is not supported with --host %q on %s", tok, hostName, command)
			}
		}
		if err := remoteCheckStringVal(hostName, "path", tok); err != nil {
			return nil, noHist, err
		}
		paths = append(paths, tok)
	}
	if len(paths) == 0 {
		if allowEmpty {
			return out, noHist, nil
		}
		return nil, noHist, remoteUsageError(command, hostName, "info requires at least one path")
	}
	if len(paths) == 1 {
		if err := remoteSetJSON(out, "path", paths[0]); err != nil {
			return nil, noHist, err
		}
	} else {
		if err := remoteSetJSON(out, "paths", paths); err != nil {
			return nil, noHist, err
		}
	}
	return out, noHist, nil
}

func remoteBuildReadTextArgs(command, hostName string, args []string) (map[string]json.RawMessage, bool, error) {
	out := make(map[string]json.RawMessage)
	var (
		files       []map[string]string
		fromDirs    []string
		names       []string
		excludeDirs []string
		includeLine []string
		excludeLine []string
		sharedLines string
		noHist      bool
		endOpts     bool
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
			switch key {
			case "--compact", "-compact":
				if err := remoteBoolInto(out, "compact", key, hasEq, hostName, command); err != nil {
					return nil, noHist, err
				}
				continue
			case "--lines", "-lines":
				v, err := remoteConsumeNonEmpty(args, &i, key, inlineVal, hasEq, hostName, command)
				if err != nil {
					return nil, noHist, err
				}
				if len(files) == 0 {
					sharedLines = v
				} else {
					files[len(files)-1]["lines"] = v
				}
				continue
			case "--head", "-head":
				n, err := remoteConsumePositiveInt(args, &i, key, inlineVal, hasEq, hostName, command)
				if err != nil {
					return nil, noHist, err
				}
				if err := remoteSetJSON(out, "head", n); err != nil {
					return nil, noHist, err
				}
				continue
			case "--tail", "-tail":
				n, err := remoteConsumePositiveInt(args, &i, key, inlineVal, hasEq, hostName, command)
				if err != nil {
					return nil, noHist, err
				}
				if err := remoteSetJSON(out, "tail", n); err != nil {
					return nil, noHist, err
				}
				continue
			case "--offset", "-offset":
				if err := remoteConsumeInto(out, "offset", args, &i, key, inlineVal, hasEq, hostName, command); err != nil {
					return nil, noHist, err
				}
				continue
			case "--length", "-length":
				if err := remoteConsumeInto(out, "length", args, &i, key, inlineVal, hasEq, hostName, command); err != nil {
					return nil, noHist, err
				}
				continue
			case "--max-bytes", "-max-bytes":
				if err := remoteConsumeInto(out, "max-bytes", args, &i, key, inlineVal, hasEq, hostName, command); err != nil {
					return nil, noHist, err
				}
				continue
			case "--encoding", "-encoding":
				if err := remoteConsumeInto(out, "encoding", args, &i, key, inlineVal, hasEq, hostName, command); err != nil {
					return nil, noHist, err
				}
				continue
			case "--only", "-only":
				v, err := remoteConsumeNonEmpty(args, &i, key, inlineVal, hasEq, hostName, command)
				if err != nil {
					return nil, noHist, err
				}
				if err := remoteSetJSON(out, "only", strings.ToLower(strings.TrimSpace(v))); err != nil {
					return nil, noHist, err
				}
				continue
			case "--keep-eol", "-keep-eol":
				if err := remoteBoolInto(out, "keep-eol", key, hasEq, hostName, command); err != nil {
					return nil, noHist, err
				}
				continue
			case "--base64", "-base64":
				if err := remoteBoolInto(out, "base64", key, hasEq, hostName, command); err != nil {
					return nil, noHist, err
				}
				continue
			case "--if-exists", "-if-exists", "--allow-missing", "-allow-missing":
				if err := remoteBoolInto(out, "if-exists", key, hasEq, hostName, command); err != nil {
					return nil, noHist, err
				}
				continue
			case "--include-stat", "-include-stat":
				if err := remoteBoolInto(out, "include-stat", key, hasEq, hostName, command); err != nil {
					return nil, noHist, err
				}
				continue
			case "--max-line-chars", "-max-line-chars":
				n, err := remoteConsumePositiveInt(args, &i, key, inlineVal, hasEq, hostName, command)
				if err != nil {
					return nil, noHist, err
				}
				if err := remoteSetJSON(out, "max-line-chars", n); err != nil {
					return nil, noHist, err
				}
				continue
			case "--include-line", "-include-line":
				v, err := remoteConsumeNonEmpty(args, &i, key, inlineVal, hasEq, hostName, command)
				if err != nil {
					return nil, noHist, err
				}
				includeLine = append(includeLine, v)
				continue
			case "--exclude-line", "-exclude-line":
				v, err := remoteConsumeNonEmpty(args, &i, key, inlineVal, hasEq, hostName, command)
				if err != nil {
					return nil, noHist, err
				}
				excludeLine = append(excludeLine, v)
				continue
			case "--regex", "-regex":
				if err := remoteBoolInto(out, "regex", key, hasEq, hostName, command); err != nil {
					return nil, noHist, err
				}
				continue
			case "--ignore-case", "-ignore-case", "-i":
				if err := remoteBoolInto(out, "ignore-case", key, hasEq, hostName, command); err != nil {
					return nil, noHist, err
				}
				continue
			case "--from-dir", "-from-dir":
				v, err := remoteConsumeNonEmpty(args, &i, key, inlineVal, hasEq, hostName, command)
				if err != nil {
					return nil, noHist, err
				}
				fromDirs = append(fromDirs, v)
				continue
			case "--name", "-name":
				patterns, err := remoteConsumeNameGlob(args, &i, key, inlineVal, hasEq, hostName, command)
				if err != nil {
					return nil, noHist, err
				}
				names = append(names, patterns...)
				continue
			case "--exclude-dir", "-exclude-dir":
				v, err := remoteConsumeNonEmpty(args, &i, key, inlineVal, hasEq, hostName, command)
				if err != nil {
					return nil, noHist, err
				}
				excludeDirs = append(excludeDirs, v)
				continue
			case "--max-files", "-max-files":
				n, err := remoteConsumePositiveInt(args, &i, key, inlineVal, hasEq, hostName, command)
				if err != nil {
					return nil, noHist, err
				}
				if err := remoteSetJSON(out, "max-files", n); err != nil {
					return nil, noHist, err
				}
				continue
			}
			if strings.HasPrefix(tok, "-") {
				return nil, noHist, remoteUsageError(command, hostName, "option %q is not supported with --host %q on %s", tok, hostName, command)
			}
		}
		if err := remoteCheckStringVal(hostName, "file", tok); err != nil {
			return nil, noHist, err
		}
		entry := map[string]string{"path": tok}
		if sharedLines != "" {
			entry["lines"] = sharedLines
		}
		files = append(files, entry)
	}
	if len(files) > 0 && len(fromDirs) > 0 {
		return nil, noHist, remoteUsageError(command, hostName, "read-text accepts file paths or --from-dir, not both")
	}
	if len(files) == 0 && len(fromDirs) == 0 {
		return nil, noHist, remoteUsageError(command, hostName, "read-text requires at least one file path or --from-dir")
	}
	if len(fromDirs) > 0 && sharedLines != "" {
		return nil, noHist, remoteUsageError(command, hostName, "--lines cannot be combined with --from-dir")
	}
	if len(files) > 0 {
		if err := remoteSetJSON(out, "files", files); err != nil {
			return nil, noHist, err
		}
	}
	if len(fromDirs) > 0 {
		if err := remoteSetJSON(out, "from-dir", fromDirs); err != nil {
			return nil, noHist, err
		}
	}
	if len(names) > 0 {
		if err := remoteSetJSON(out, "name", names); err != nil {
			return nil, noHist, err
		}
	}
	if len(excludeDirs) > 0 {
		if err := remoteSetJSON(out, "exclude-dir", excludeDirs); err != nil {
			return nil, noHist, err
		}
	}
	if len(includeLine) > 0 {
		if err := remoteSetJSON(out, "include-line", includeLine); err != nil {
			return nil, noHist, err
		}
	}
	if len(excludeLine) > 0 {
		if err := remoteSetJSON(out, "exclude-line", excludeLine); err != nil {
			return nil, noHist, err
		}
	}
	return out, noHist, nil
}

func remoteBuildFindTextArgs(command, hostName string, args []string) (map[string]json.RawMessage, bool, error) {
	out := make(map[string]json.RawMessage)
	var paths, patterns, types, names, excludes, excludeLines []string
	var noHist, endOpts bool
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
			switch key {
			case "--pattern", "-pattern", "--query", "-query", "--text", "-text":
				v, err := remoteConsumeNonEmpty(args, &i, key, inlineVal, hasEq, hostName, command)
				if err != nil {
					return nil, noHist, err
				}
				patterns = append(patterns, v)
				continue
			case "--max-line-chars", "-max-line-chars":
				n, err := remoteConsumePositiveInt(args, &i, key, inlineVal, hasEq, hostName, command)
				if err != nil {
					return nil, noHist, err
				}
				if err := remoteSetJSON(out, "max-line-chars", n); err != nil {
					return nil, noHist, err
				}
				continue
			case "--max-file-bytes", "-max-file-bytes":
				if err := remoteConsumeInto(out, "max-file-bytes", args, &i, key, inlineVal, hasEq, hostName, command); err != nil {
					return nil, noHist, err
				}
				continue
			case "--exclude-line", "-exclude-line":
				v, err := remoteConsumeNonEmpty(args, &i, key, inlineVal, hasEq, hostName, command)
				if err != nil {
					return nil, noHist, err
				}
				excludeLines = append(excludeLines, v)
				continue
			case "--context", "-context":
				n, err := remoteConsumeNonNegInt(args, &i, key, inlineVal, hasEq, hostName, command)
				if err != nil {
					return nil, noHist, err
				}
				if err := remoteSetJSON(out, "context", n); err != nil {
					return nil, noHist, err
				}
				continue
			case "--before", "-before", "-b":
				n, err := remoteConsumeNonNegInt(args, &i, key, inlineVal, hasEq, hostName, command)
				if err != nil {
					return nil, noHist, err
				}
				if err := remoteSetJSON(out, "before", n); err != nil {
					return nil, noHist, err
				}
				continue
			case "--after", "-after", "-a":
				n, err := remoteConsumeNonNegInt(args, &i, key, inlineVal, hasEq, hostName, command)
				if err != nil {
					return nil, noHist, err
				}
				if err := remoteSetJSON(out, "after", n); err != nil {
					return nil, noHist, err
				}
				continue
			case "--multiline", "-multiline", "-u":
				b, err := parseBoolFlagValue(key, inlineVal, hasEq)
				if err != nil {
					return nil, noHist, remoteUsageError(command, hostName, "%v", err)
				}
				if err := remoteSetJSON(out, "multiline", b); err != nil {
					return nil, noHist, err
				}
				continue
			case "--regex", "-regex":
				b, err := parseBoolFlagValue(key, inlineVal, hasEq)
				if err != nil {
					return nil, noHist, remoteUsageError(command, hostName, "%v", err)
				}
				if err := remoteSetJSON(out, "regex", b); err != nil {
					return nil, noHist, err
				}
				continue
			case "--ignore-case", "-ignore-case", "--case-insensitive", "-case-insensitive", "-i":
				b, err := parseBoolFlagValue(key, inlineVal, hasEq)
				if err != nil {
					return nil, noHist, remoteUsageError(command, hostName, "%v", err)
				}
				if err := remoteSetJSON(out, "ignore-case", b); err != nil {
					return nil, noHist, err
				}
				continue
			case "--type", "-type", "--file-type", "-file-type", "-t":
				v, err := remoteConsumeNonEmpty(args, &i, key, inlineVal, hasEq, hostName, command)
				if err != nil {
					return nil, noHist, err
				}
				types = append(types, v)
				continue
			case "--gitignore", "-gitignore":
				b, err := parseBoolFlagValue(key, inlineVal, hasEq)
				if err != nil {
					return nil, noHist, remoteUsageError(command, hostName, "%v", err)
				}
				if err := remoteSetJSON(out, "gitignore", b); err != nil {
					return nil, noHist, err
				}
				continue
			case "--name", "-name", "--glob", "-glob":
				globs, err := remoteConsumeNameGlob(args, &i, key, inlineVal, hasEq, hostName, command)
				if err != nil {
					return nil, noHist, err
				}
				names = append(names, globs...)
				continue
			case "--exclude", "-exclude":
				v, err := remoteConsumeNonEmpty(args, &i, key, inlineVal, hasEq, hostName, command)
				if err != nil {
					return nil, noHist, err
				}
				excludes = append(excludes, v)
				continue
			case "--depth", "-depth", "--max-depth", "-max-depth":
				n, err := remoteConsumeNonNegInt(args, &i, key, inlineVal, hasEq, hostName, command)
				if err != nil {
					return nil, noHist, err
				}
				if err := remoteSetJSON(out, "depth", n); err != nil {
					return nil, noHist, err
				}
				continue
			case "--newer", "-newer", "--since", "-since":
				if err := remoteConsumeInto(out, "newer", args, &i, key, inlineVal, hasEq, hostName, command); err != nil {
					return nil, noHist, err
				}
				continue
			case "--encoding", "-encoding":
				if err := remoteConsumeInto(out, "encoding", args, &i, key, inlineVal, hasEq, hostName, command); err != nil {
					return nil, noHist, err
				}
				continue
			case "--max-matches", "-max-matches", "--limit", "-limit":
				n, err := remoteConsumeNonNegInt(args, &i, key, inlineVal, hasEq, hostName, command)
				if err != nil {
					return nil, noHist, err
				}
				if err := remoteSetJSON(out, "max-matches", n); err != nil {
					return nil, noHist, err
				}
				continue
			case "--files-only", "-files-only":
				if err := remoteBoolInto(out, "files-only", key, hasEq, hostName, command); err != nil {
					return nil, noHist, err
				}
				continue
			case "--count", "-count", "-c":
				b, err := parseBoolFlagValue(key, inlineVal, hasEq)
				if err != nil {
					return nil, noHist, remoteUsageError(command, hostName, "%v", err)
				}
				if err := remoteSetJSON(out, "count", b); err != nil {
					return nil, noHist, err
				}
				continue
			case "--only-matching", "-only-matching", "-o":
				b, err := parseBoolFlagValue(key, inlineVal, hasEq)
				if err != nil {
					return nil, noHist, remoteUsageError(command, hostName, "%v", err)
				}
				if err := remoteSetJSON(out, "only-matching", b); err != nil {
					return nil, noHist, err
				}
				continue
			case "--offset", "-offset":
				n, err := remoteConsumeNonNegInt(args, &i, key, inlineVal, hasEq, hostName, command)
				if err != nil {
					return nil, noHist, err
				}
				if err := remoteSetJSON(out, "offset", n); err != nil {
					return nil, noHist, err
				}
				continue
			case "--compact", "-compact":
				if err := remoteBoolInto(out, "compact", key, hasEq, hostName, command); err != nil {
					return nil, noHist, err
				}
				continue
			case "--binary", "-binary":
				if err := remoteBoolInto(out, "binary", key, hasEq, hostName, command); err != nil {
					return nil, noHist, err
				}
				continue
			case "--in-archive", "-in-archive":
				if err := remoteBoolInto(out, "in-archive", key, hasEq, hostName, command); err != nil {
					return nil, noHist, err
				}
				continue
			}
			if strings.HasPrefix(tok, "-") {
				return nil, noHist, remoteUsageError(command, hostName, "option %q is not supported with --host %q on %s", tok, hostName, command)
			}
		}
		if err := remoteCheckStringVal(hostName, "path", tok); err != nil {
			return nil, noHist, err
		}
		paths = append(paths, tok)
	}
	if len(paths) == 0 {
		return nil, noHist, remoteUsageError(command, hostName, "find-text requires at least one path")
	}
	if len(patterns) == 0 {
		return nil, noHist, remoteUsageError(command, hostName, "find-text requires --pattern <text>")
	}
	if err := remoteSetJSON(out, "paths", paths); err != nil {
		return nil, noHist, err
	}
	if err := remoteSetJSON(out, "pattern", patterns); err != nil {
		return nil, noHist, err
	}
	if len(types) > 0 {
		if err := remoteSetJSON(out, "type", types); err != nil {
			return nil, noHist, err
		}
	}
	if len(names) > 0 {
		if err := remoteSetJSON(out, "name", names); err != nil {
			return nil, noHist, err
		}
	}
	if len(excludes) > 0 {
		if err := remoteSetJSON(out, "exclude", excludes); err != nil {
			return nil, noHist, err
		}
	}
	if len(excludeLines) > 0 {
		if err := remoteSetJSON(out, "exclude-line", excludeLines); err != nil {
			return nil, noHist, err
		}
	}
	return out, noHist, nil
}

func remoteBuildArchiveArgs(command, hostName string, args []string) (map[string]json.RawMessage, bool, error) {
	out := make(map[string]json.RawMessage)
	var paths, entries []string
	var hasText, hasBase64, noHist, endOpts bool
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
			if strings.EqualFold(tok, "to") {
				return nil, noHist, remoteUsageError(command, hostName, "archive extract to <dir> writes files and is not supported with --host %q; use --text or --base64", hostName)
			}
			key, inlineVal, hasEq := splitFlagToken(tok)
			switch key {
			case "--entry", "-entry":
				v, err := remoteConsumeNonEmpty(args, &i, key, inlineVal, hasEq, hostName, command)
				if err != nil {
					return nil, noHist, err
				}
				entries = append(entries, v)
				continue
			case "--encoding", "-encoding":
				if err := remoteConsumeInto(out, "encoding", args, &i, key, inlineVal, hasEq, hostName, command); err != nil {
					return nil, noHist, err
				}
				continue
			case "--max-bytes", "-max-bytes":
				if err := remoteConsumeInto(out, "max-bytes", args, &i, key, inlineVal, hasEq, hostName, command); err != nil {
					return nil, noHist, err
				}
				continue
			case "--text", "-text":
				if hasEq {
					return nil, noHist, remoteUsageError(command, hostName, "%s does not take a value", key)
				}
				hasText = true
				continue
			case "--base64", "-base64":
				if err := remoteBoolInto(out, "base64", key, hasEq, hostName, command); err != nil {
					return nil, noHist, err
				}
				hasBase64 = true
				continue
			}
			if strings.HasPrefix(tok, "-") {
				return nil, noHist, remoteUsageError(command, hostName, "option %q is not supported with --host %q on %s", tok, hostName, command)
			}
		}
		if err := remoteCheckStringVal(hostName, "path", tok); err != nil {
			return nil, noHist, err
		}
		paths = append(paths, tok)
	}
	if !hasText && !hasBase64 {
		return nil, noHist, remoteUsageError(command, hostName, "remote archive extract on %q is read-only and requires --text or --base64", hostName)
	}
	if len(paths) != 1 {
		return nil, noHist, remoteUsageError(command, hostName, "archive extract requires exactly one zip archive path")
	}
	if len(entries) == 0 {
		return nil, noHist, remoteUsageError(command, hostName, "archive extract requires at least one --entry <path>")
	}
	if err := remoteSetJSON(out, "path", paths[0]); err != nil {
		return nil, noHist, err
	}
	if err := remoteSetJSON(out, "entry", entries); err != nil {
		return nil, noHist, err
	}
	return out, noHist, nil
}

func remoteBuildHashArgs(command, hostName string, args []string) (map[string]json.RawMessage, bool, error) {
	out := make(map[string]json.RawMessage)
	var paths []string
	var noHist, endOpts bool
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
			switch key {
			case "--algo", "-algo", "--alg", "-alg":
				v, err := remoteConsumeNonEmpty(args, &i, key, inlineVal, hasEq, hostName, command)
				if err != nil {
					return nil, noHist, err
				}
				a, aerr := normalizeHashAlgo(v)
				if aerr != nil {
					return nil, noHist, remoteUsageError(command, hostName, "%v", aerr)
				}
				if err := remoteSetJSON(out, "algo", a); err != nil {
					return nil, noHist, err
				}
				continue
			case "--sha256", "-sha256", "--sha384", "-sha384", "--sha512", "-sha512", "--sha1", "-sha1", "--md5", "-md5", "--crc32", "-crc32":
				if hasEq {
					return nil, noHist, remoteUsageError(command, hostName, "%s does not take a value", key)
				}
				if err := remoteSetJSON(out, "algo", strings.TrimLeft(key, "-")); err != nil {
					return nil, noHist, err
				}
				continue
			case "--expect", "-expect", "--equal", "-equal":
				if err := remoteConsumeInto(out, "expect", args, &i, key, inlineVal, hasEq, hostName, command); err != nil {
					return nil, noHist, err
				}
				continue
			}
			if strings.HasPrefix(tok, "-") {
				return nil, noHist, remoteUsageError(command, hostName, "option %q is not supported with --host %q on %s", tok, hostName, command)
			}
		}
		if err := remoteCheckStringVal(hostName, "path", tok); err != nil {
			return nil, noHist, err
		}
		paths = append(paths, tok)
	}
	if len(paths) == 0 {
		return nil, noHist, remoteUsageError(command, hostName, "hash requires at least one file or folder path")
	}
	if len(paths) == 1 {
		if err := remoteSetJSON(out, "path", paths[0]); err != nil {
			return nil, noHist, err
		}
	} else {
		if err := remoteSetJSON(out, "paths", paths); err != nil {
			return nil, noHist, err
		}
	}
	return out, noHist, nil
}

func remoteBuildProcessesArgs(command, hostName string, args []string) (map[string]json.RawMessage, bool, error) {
	out := make(map[string]json.RawMessage)
	var names []string
	var pids []int
	var noHist, endOpts bool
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
			switch key {
			case "--name", "-name":
				v, err := remoteConsumeNonEmpty(args, &i, key, inlineVal, hasEq, hostName, command)
				if err != nil {
					return nil, noHist, err
				}
				names = append(names, v)
				continue
			case "--pid", "-pid":
				n, err := remoteConsumePositiveInt(args, &i, key, inlineVal, hasEq, hostName, command)
				if err != nil {
					return nil, noHist, err
				}
				pids = append(pids, n)
				continue
			case "--details", "-details":
				if err := remoteBoolInto(out, "details", key, hasEq, hostName, command); err != nil {
					return nil, noHist, err
				}
				continue
			case "--modules", "-modules":
				if err := remoteBoolInto(out, "modules", key, hasEq, hostName, command); err != nil {
					return nil, noHist, err
				}
				continue
			case "--threads", "-threads":
				if err := remoteBoolInto(out, "threads", key, hasEq, hostName, command); err != nil {
					return nil, noHist, err
				}
				continue
			}
			if strings.HasPrefix(tok, "-") {
				return nil, noHist, remoteUsageError(command, hostName, "option %q is not supported with --host %q on %s", tok, hostName, command)
			}
		}
		return nil, noHist, remoteUsageError(command, hostName, "unexpected argument %q for %s", tok, command)
	}
	if len(names) > 0 {
		if err := remoteSetJSON(out, "name", names); err != nil {
			return nil, noHist, err
		}
	}
	if len(pids) > 0 {
		if err := remoteSetJSON(out, "pid", pids); err != nil {
			return nil, noHist, err
		}
	}
	return out, noHist, nil
}

func remoteBuildAndroidLogArgs(command, hostName string, args []string) (map[string]json.RawMessage, bool, error) {
	out := make(map[string]json.RawMessage)
	var tags []string
	var contains []string
	var noHist, endOpts bool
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
			switch key {
			case "--app", "-app":
				if err := remoteConsumeInto(out, "app", args, &i, key, inlineVal, hasEq, hostName, command); err != nil {
					return nil, noHist, err
				}
				continue
			case "--tag", "-tag":
				v, err := remoteConsumeNonEmpty(args, &i, key, inlineVal, hasEq, hostName, command)
				if err != nil {
					return nil, noHist, err
				}
				tags = append(tags, v)
				continue
			case "--level", "-level":
				if err := remoteConsumeInto(out, "level", args, &i, key, inlineVal, hasEq, hostName, command); err != nil {
					return nil, noHist, err
				}
				continue
			case "--limit", "-limit":
				n, err := remoteConsumePositiveInt(args, &i, key, inlineVal, hasEq, hostName, command)
				if err != nil {
					return nil, noHist, err
				}
				if err := remoteSetJSON(out, "limit", n); err != nil {
					return nil, noHist, err
				}
				continue
			case "--timeout", "-timeout":
				if err := remoteConsumeInto(out, "timeout", args, &i, key, inlineVal, hasEq, hostName, command); err != nil {
					return nil, noHist, err
				}
				continue
			case "--contains", "-contains":
				v, err := remoteConsumeNonEmpty(args, &i, key, inlineVal, hasEq, hostName, command)
				if err != nil {
					return nil, noHist, err
				}
				contains = append(contains, v)
				continue
			case "--from-start", "-from-start":
				if err := remoteBoolInto(out, "from-start", key, hasEq, hostName, command); err != nil {
					return nil, noHist, err
				}
				continue
			case "--all", "-all":
				if err := remoteBoolInto(out, "all", key, hasEq, hostName, command); err != nil {
					return nil, noHist, err
				}
				continue
			case "--clear", "-clear":
				if err := remoteBoolInto(out, "clear", key, hasEq, hostName, command); err != nil {
					return nil, noHist, err
				}
				continue
			}
			if strings.HasPrefix(tok, "-") {
				return nil, noHist, remoteUsageError(command, hostName, "option %q is not supported with --host %q on %s", tok, hostName, command)
			}
		}
		return nil, noHist, remoteUsageError(command, hostName, "unexpected argument %q for %s", tok, command)
	}
	if len(tags) > 0 {
		if err := remoteSetJSON(out, "tag", tags); err != nil {
			return nil, noHist, err
		}
	}
	if len(contains) > 0 {
		if err := remoteSetJSON(out, "contains", contains); err != nil {
			return nil, noHist, err
		}
	}
	return out, noHist, nil
}

func remoteBuildAndroidPackagesArgs(command, hostName string, args []string) (map[string]json.RawMessage, bool, error) {
	out := make(map[string]json.RawMessage)
	var noHist, endOpts bool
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
			switch key {
			case "--name", "-name":
				if err := remoteConsumeInto(out, "name", args, &i, key, inlineVal, hasEq, hostName, command); err != nil {
					return nil, noHist, err
				}
				continue
			case "--third-party", "-third-party":
				if err := remoteBoolInto(out, "third-party", key, hasEq, hostName, command); err != nil {
					return nil, noHist, err
				}
				continue
			case "--system", "-system":
				if err := remoteBoolInto(out, "system", key, hasEq, hostName, command); err != nil {
					return nil, noHist, err
				}
				continue
			case "--limit", "-limit":
				n, err := remoteConsumePositiveInt(args, &i, key, inlineVal, hasEq, hostName, command)
				if err != nil {
					return nil, noHist, err
				}
				if err := remoteSetJSON(out, "limit", n); err != nil {
					return nil, noHist, err
				}
				continue
			case "--install", "-install":
				if err := remoteConsumeInto(out, "install", args, &i, key, inlineVal, hasEq, hostName, command); err != nil {
					return nil, noHist, err
				}
				continue
			case "--uninstall", "-uninstall", "--clear-data", "-clear-data", "--clear", "-clear":
				return nil, noHist, remoteUsageError(command, hostName, "option %q is not supported on %s; FileDO never uninstalls Android packages or clears app data", key, command)
			case "--downgrade", "-downgrade":
				return nil, noHist, remoteUsageError(command, hostName, "option %q is not supported on %s; FileDO only performs update-only APK installs (install -r without -d)", key, command)
			}
			if strings.HasPrefix(tok, "-") {
				return nil, noHist, remoteUsageError(command, hostName, "option %q is not supported with --host %q on %s", tok, hostName, command)
			}
		}
		return nil, noHist, remoteUsageError(command, hostName, "unexpected argument %q for %s", tok, command)
	}
	return out, noHist, nil
}

func remoteBuildPastArgs(command, hostName string, args []string) (map[string]json.RawMessage, bool, error) {
	out := make(map[string]json.RawMessage)
	var topic string
	var noHist, endOpts bool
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
			switch key {
			case "--last", "-last":
				if err := remoteConsumeInto(out, "last", args, &i, key, inlineVal, hasEq, hostName, command); err != nil {
					return nil, noHist, err
				}
				continue
			case "--from", "-from":
				if err := remoteConsumeInto(out, "from", args, &i, key, inlineVal, hasEq, hostName, command); err != nil {
					return nil, noHist, err
				}
				continue
			case "--to", "-to":
				if err := remoteConsumeInto(out, "to", args, &i, key, inlineVal, hasEq, hostName, command); err != nil {
					return nil, noHist, err
				}
				continue
			case "--name", "-name":
				if err := remoteConsumeInto(out, "name", args, &i, key, inlineVal, hasEq, hostName, command); err != nil {
					return nil, noHist, err
				}
				continue
			case "--text", "-text":
				if err := remoteConsumeInto(out, "text", args, &i, key, inlineVal, hasEq, hostName, command); err != nil {
					return nil, noHist, err
				}
				continue
			case "--path", "-path":
				if err := remoteConsumeInto(out, "path", args, &i, key, inlineVal, hasEq, hostName, command); err != nil {
					return nil, noHist, err
				}
				continue
			case "--limit", "-limit":
				n, err := remoteConsumePositiveInt(args, &i, key, inlineVal, hasEq, hostName, command)
				if err != nil {
					return nil, noHist, err
				}
				if err := remoteSetJSON(out, "limit", n); err != nil {
					return nil, noHist, err
				}
				continue
			}
			if strings.HasPrefix(tok, "-") {
				return nil, noHist, remoteUsageError(command, hostName, "option %q is not supported with --host %q on %s", tok, hostName, command)
			}
		}
		if topic != "" {
			return nil, noHist, remoteUsageError(command, hostName, "unexpected argument %q for %s", tok, command)
		}
		topic = strings.ToLower(tok)
	}
	if topic != "processes" && topic != "load" && topic != "folders" {
		return nil, noHist, remoteUsageError(command, hostName, "query past requires topic processes, load or folders")
	}
	if err := remoteSetJSON(out, "topic", topic); err != nil {
		return nil, noHist, err
	}
	return out, noHist, nil
}

// --- Small parsing and JSON helpers ---

func remoteSetJSON(m map[string]json.RawMessage, key string, val interface{}) error {
	b, err := json.Marshal(val)
	if err != nil {
		return err
	}
	m[key] = b
	return nil
}

func remoteCheckStringVal(hostName, key, val string) error {
	if val == "" || strings.ContainsRune(val, 0) {
		return remoteUsageError("unknown", hostName, "%s cannot be empty", key)
	}
	return nil
}

func remoteConsumeNonEmpty(args []string, idx *int, key, inlineVal string, hasEq bool, hostName, command string) (string, error) {
	v, err := consumeFlagValue(args, idx, key, inlineVal, hasEq)
	if err != nil {
		return "", remoteUsageError(command, hostName, "%v", err)
	}
	if v == "" || strings.ContainsRune(v, 0) {
		return "", remoteUsageError(command, hostName, "%s cannot be empty", key)
	}
	return v, nil
}

func remoteConsumeNameGlob(args []string, idx *int, key, inlineVal string, hasEq bool, hostName, command string) ([]string, error) {
	v, err := remoteConsumeNonEmpty(args, idx, key, inlineVal, hasEq, hostName, command)
	if err != nil {
		return nil, err
	}
	patterns, err := forwardNameGlob(key, v)
	if err != nil {
		return nil, remoteUsageError(command, hostName, "%v", err)
	}
	return patterns, nil
}

func remoteConsumeInto(out map[string]json.RawMessage, param string, args []string, idx *int, key, inlineVal string, hasEq bool, hostName, command string) error {
	v, err := remoteConsumeNonEmpty(args, idx, key, inlineVal, hasEq, hostName, command)
	if err != nil {
		return err
	}
	return remoteSetJSON(out, param, v)
}

func remoteBoolInto(out map[string]json.RawMessage, param, key string, hasEq bool, hostName, command string) error {
	if hasEq {
		return remoteUsageError(command, hostName, "%s does not take a value", key)
	}
	return remoteSetJSON(out, param, true)
}

func remoteConsumePositiveInt(args []string, idx *int, key, inlineVal string, hasEq bool, hostName, command string) (int, error) {
	v, err := consumeFlagValue(args, idx, key, inlineVal, hasEq)
	if err != nil {
		return 0, remoteUsageError(command, hostName, "%v", err)
	}
	n, perr := strconv.Atoi(strings.TrimSpace(v))
	if perr != nil || n <= 0 {
		return 0, remoteUsageError(command, hostName, "%s expects a positive integer, not %q", key, v)
	}
	return n, nil
}

func remoteConsumeNonNegInt(args []string, idx *int, key, inlineVal string, hasEq bool, hostName, command string) (int, error) {
	v, err := consumeFlagValue(args, idx, key, inlineVal, hasEq)
	if err != nil {
		return 0, remoteUsageError(command, hostName, "%v", err)
	}
	n, perr := strconv.Atoi(strings.TrimSpace(v))
	if perr != nil || n < 0 {
		return 0, remoteUsageError(command, hostName, "%s expects a non-negative integer, not %q", key, v)
	}
	return n, nil
}

// --- Result emission (preserving exact remote JSON and exit codes) ---

type remoteAnswerMeta struct {
	Command  string                 `json:"command"`
	Host     string                 `json:"host"`
	Status   string                 `json:"status"`
	Verdict  string                 `json:"verdict"`
	ExitCode int                    `json:"exitCode"`
	Reason   string                 `json:"reason"`
	Message  string                 `json:"message"`
	Numbers  map[string]interface{} `json:"numbers"`
	Data     map[string]interface{} `json:"data"`
}

func emitRemoteToolResult(command, hostName string, rawArgs []string, res remoteMCPResult, hl *HistoryLogger, batch bool, warn *deviceLeaseWarning) error {
	if len(res.StructuredContent) == 0 {
		detail := remoteContentText(res.Content)
		if detail == "" {
			detail = "remote server returned no structured answer"
		}
		return remoteFail(command, hostName, rawArgs, hl, exitClassf(2, "remote computer %q: %s", hostName, detail))
	}
	tagged, ok := tagRemoteJSONHost(res.StructuredContent, res.Host)
	if !ok {
		tagged = res.StructuredContent
	}
	var meta remoteAnswerMeta
	if err := json.Unmarshal(tagged, &meta); err != nil {
		return remoteFail(command, hostName, rawArgs, hl, exitClassf(2, "remote computer %q returned unreadable JSON: %v", hostName, err))
	}
	if meta.Command == "" {
		meta.Command = command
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

	hl.SetCommand(meta.Command, hostName, meta.Command)
	if batch {
		printDeviceLeaseWarningStderr(warn)
		if !quietMode {
			printRemoteHumanSummary(hostName, meta)
		}
		if meta.ExitCode != 0 {
			err := remoteBatchError(hostName, meta)
			reportRunError(err, hl)
			return err
		}
		hl.SetSuccess()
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
		hl.SetError(remoteBatchError(hostName, meta))
		return errLineFailed
	}
	hl.SetSuccess()
	return nil
}

func remoteBatchError(hostName string, meta remoteAnswerMeta) error {
	msg := meta.Message
	if msg == "" {
		msg = fmt.Sprintf("%s failed on remote computer %q (exit %d)", meta.Command, hostName, meta.ExitCode)
	} else if !strings.Contains(strings.ToLower(msg), strings.ToLower(hostName)) {
		msg = fmt.Sprintf("remote computer %q: %s", hostName, msg)
	}
	if meta.ExitCode == 1 {
		return defectf("%s", msg)
	}
	if meta.Reason != "" {
		return &jsonRefusalError{code: meta.ExitCode, reason: meta.Reason, err: errors.New(msg)}
	}
	return exitClassf(meta.ExitCode, "%s", msg)
}

func remoteContentText(content []map[string]interface{}) string {
	var parts []string
	for _, item := range content {
		if item["type"] == "text" {
			if s, ok := item["text"].(string); ok && strings.TrimSpace(s) != "" {
				parts = append(parts, strings.TrimSpace(s))
			}
		}
	}
	return strings.Join(parts, " ")
}

func printRemoteHumanSummary(hostName string, meta remoteAnswerMeta) {
	fmt.Printf("Host: %s\n", hostName)
	if meta.Message != "" {
		fmt.Printf("%s\n", meta.Message)
	}
	if meta.Data != nil {
		b, err := json.Marshal(meta.Data)
		if err == nil && len(b) > 2 {
			fmt.Printf("%s\n", string(b))
		}
	}
	if !quietMode {
		tail := stepEndText(meta.ExitCode, meta.Reason)
		fmt.Printf("Result: %s [host: %s] | %s%s\n", meta.Command, hostName, meta.Verdict, tail)
	}
}
