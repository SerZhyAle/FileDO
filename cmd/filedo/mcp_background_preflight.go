//go:build windows

package main

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io/fs"
	"os"
	"path/filepath"
	"slices"
	"strconv"
	"strings"
	"time"

	"filedo/fsx"
	"filedo/supervise"
)

// Synchronous preflight validation and detached CLI invocation builder for
// background MCP operations (FILEDO-1850, slice 2 of FILEDO-1843).
//
// Guarantees:
//   - Only the 9 long MCP tools are allowed; write_text, replace_text, and all
//     other tools refuse synchronously before allocating any run id.
//   - Every ordinary immediate refusal (bad argument, missing yes, missing
//     source, protected path, drive/raw-device rule, invalid regex, unsupported
//     Android tool, read-only remote host) fails synchronously with no run id
//     allocated and no files written to the run store.
//   - MCP `background: true` is stripped before argument building and is never
//     emitted as FileDO's CLI `--background` (low-priority I/O) modifier.
//   - Batch manifests (--map-from) and item lists (--items-from) are copied
//     into run-owned durable files under <runsDir>/<id>.input.* when the run
//     starts, so detached runs outlive MCP session exit and temp-dir cleanup.

const mcpBgPlaceholderPrefix = "__FILEDO_MCP_BG_INPUT_"

// mcpBackgroundTools is the exact allow-list of MCP tools permitted to run in
// the background.
var mcpBackgroundTools = []string{
	"copy",
	"move",
	"copy_batch",
	"move_batch",
	"delete",
	"compare",
	"checksum",
	"sizes",
	"find_text",
}

func isMCPBackgroundTool(name string) bool {
	return slices.Contains(mcpBackgroundTools, name)
}

// extractMCPBackground reads and strips the optional boolean "background"
// selector from MCP arguments so it never leaks into CLI or remote calls.
func extractMCPBackground(a map[string]json.RawMessage) (bg bool, stripped map[string]json.RawMessage, err error) {
	raw, ok := a["background"]
	if !ok {
		return false, a, nil
	}
	trimmed := bytes.TrimSpace(raw)
	if !bytes.Equal(trimmed, []byte("null")) {
		if err := json.Unmarshal(trimmed, &bg); err != nil {
			return false, nil, fmt.Errorf("%w: background must be true or false", errMcpUnknownArgument)
		}
	}
	stripped = make(map[string]json.RawMessage, len(a)-1)
	for k, v := range a {
		if k != "background" {
			stripped[k] = v
		}
	}
	return bg, stripped, nil
}

type mcpBgInputFile struct {
	suffix  string
	content []byte
}

// mcpBgPlan describes a validated background operation ready to be started by
// supervise.StartDetachedMCP.
type mcpBgPlan struct {
	Tool     string
	Command  string
	Host     string // single-host remote name ("" for local or cross-host)
	FromHost string // cross-host source ("" unless cross-host)
	ToHost   string // cross-host destination ("" unless cross-host)
	WorkDir  string
	NoHist   bool

	cliArgs []string
	inputs  []mcpBgInputFile
}

func mcpBgPlaceholder(index int) string {
	return mcpBgPlaceholderPrefix + strconv.Itoa(index) + "__"
}

func (p *mcpBgPlan) meta() supervise.MCPMeta {
	return supervise.MCPMeta{
		Tool:    p.Tool,
		Command: p.Command,
	}
}

// buildArgs constructs the final detached filedo CLI argument vector, child
// stop file path, and durable input file paths for the allocated run id.
func (p *mcpBgPlan) buildArgs(id int, runsDir string) (args []string, stopFile string, inputPaths []string, err error) {
	if id <= 0 {
		return nil, "", nil, fmt.Errorf("invalid run id %d", id)
	}
	if strings.TrimSpace(runsDir) == "" {
		return nil, "", nil, errors.New("runsDir is required")
	}
	stopFile = filepath.Join(runsDir, fmt.Sprintf("%d.child.stop", id))
	inputPaths = make([]string, len(p.inputs))
	for i, in := range p.inputs {
		inputPaths[i] = filepath.Join(runsDir, fmt.Sprintf("%d.input.%s", id, in.suffix))
	}

	args = make([]string, 0, len(p.cliArgs)+6)
	args = append(args, "--json")
	if p.NoHist {
		args = append(args, "--no-history")
	}
	args = append(args, "--stop-file="+stopFile)
	if p.Host != "" {
		args = append(args, "--host="+p.Host)
	} else if p.FromHost != "" || p.ToHost != "" {
		args = append(args, "--from-host="+p.FromHost, "--to-host="+p.ToHost)
	}
	for _, tok := range p.cliArgs {
		replaced := tok
		for i, path := range inputPaths {
			ph := mcpBgPlaceholder(i)
			if strings.Contains(replaced, ph) {
				replaced = strings.ReplaceAll(replaced, ph, path)
			}
		}
		args = append(args, replaced)
	}
	return args, stopFile, inputPaths, nil
}

// setup returns the supervise.StartDetachedMCP setup callback that writes
// durable input files into runsDir and returns the detached supervise.Config.
func (p *mcpBgPlan) setup(exe string) func(id int, runsDir string) (supervise.Config, []string, error) {
	return func(id int, runsDir string) (supervise.Config, []string, error) {
		args, stopFile, inputPaths, err := p.buildArgs(id, runsDir)
		if err != nil {
			return supervise.Config{}, nil, err
		}
		written := make([]string, 0, len(inputPaths))
		for i, path := range inputPaths {
			if err := os.WriteFile(path, p.inputs[i].content, 0o600); err != nil {
				for _, w := range written {
					_ = os.Remove(w)
				}
				return supervise.Config{}, nil, fmt.Errorf("write durable input file %s: %w", filepath.Base(path), err)
			}
			written = append(written, path)
		}
		cfg := supervise.Config{
			Program:      exe,
			Args:         args,
			Dir:          p.WorkDir,
			LogPath:      filepath.Join(runsDir, fmt.Sprintf("%d.log", id)),
			ErrLogPath:   filepath.Join(runsDir, fmt.Sprintf("%d.err.log", id)),
			StopFilePath: stopFile,
		}
		return cfg, written, nil
	}
}

func (s *mcpServer) bgTempDir() string {
	if s != nil && s.stopDir != "" {
		return s.stopDir
	}
	return os.TempDir()
}

func (s *mcpServer) bgNoHistory() bool {
	return s != nil && s.noHistory
}

// preflightBackground validates a background MCP call synchronously before any
// run id is allocated or supervisor spawned.
//
// Return contract matches mcpServer.callWithAnswerOnce:
//   - (plan, nil, nil): valid and ready for supervise.StartDetachedMCP.
//   - (nil, result, nil): synchronous refusal formatted like the ordinary call.
//   - (nil, nil, err): invalid/unknown MCP argument (-32602).
func (s *mcpServer) preflightBackground(ctx context.Context, t mcpTool, arguments map[string]json.RawMessage) (*mcpBgPlan, map[string]interface{}, error) {
	_, args, err := extractMCPBackground(arguments)
	if err != nil {
		return nil, nil, err
	}
	if !isMCPBackgroundTool(t.name) {
		return nil, mcpBgUnsupportedToolRefusal(t), nil
	}
	fromHost, toHost, crossArgs, hasCross, err := extractMCPCrossHost(args)
	if err != nil {
		return nil, nil, err
	}
	if hasCross {
		fromLocal := strings.EqualFold(fromHost, crossHostLocalName)
		toLocal := strings.EqualFold(toHost, crossHostLocalName)
		switch {
		case fromLocal && toLocal:
			args = crossArgs
		case !fromLocal && !toLocal && strings.EqualFold(fromHost, toHost):
			return s.preflightBackgroundRemote(ctx, t, fromHost, crossArgs)
		default:
			return s.preflightBackgroundCrossHost(ctx, t, fromHost, toHost, crossArgs)
		}
	}
	hostName, remoteArgs, hasHost, err := extractMCPHost(args)
	if err != nil {
		return nil, nil, err
	}
	if hasHost {
		return s.preflightBackgroundRemote(ctx, t, hostName, remoteArgs)
	}
	return s.preflightBackgroundLocal(t, args)
}

func (s *mcpServer) preflightBackgroundLocal(t mcpTool, args map[string]json.RawMessage) (*mcpBgPlan, map[string]interface{}, error) {
	line, cleanup, err := t.commandLine(args, s.bgTempDir())
	if errors.Is(err, errMcpUnknownArgument) {
		return nil, nil, err
	}
	if err != nil {
		return nil, mcpBgArgRefusal(t.command, "", err), nil
	}
	defer cleanup()

	var inputs []mcpBgInputFile
	var manifestBytes []byte
	cliArgs := make([]string, len(line))
	copy(cliArgs, line)
	for i, tok := range cliArgs {
		if strings.HasPrefix(tok, mapFromFlag+"=") {
			srcFile := strings.TrimPrefix(tok, mapFromFlag+"=")
			data, rerr := os.ReadFile(srcFile)
			if rerr != nil {
				return nil, mcpFailedCall(fmt.Sprintf("cannot read staged manifest: %v", rerr)), nil
			}
			manifestBytes = data
			idx := len(inputs)
			inputs = append(inputs, mcpBgInputFile{suffix: "pairs.jsonl", content: data})
			cliArgs[i] = mapFromFlag + "=" + mcpBgPlaceholder(idx)
		} else if strings.HasPrefix(tok, itemsFromFlag+"=") {
			srcFile := strings.TrimPrefix(tok, itemsFromFlag+"=")
			data, rerr := os.ReadFile(srcFile)
			if rerr != nil {
				return nil, mcpFailedCall(fmt.Sprintf("cannot read staged items list: %v", rerr)), nil
			}
			idx := len(inputs)
			inputs = append(inputs, mcpBgInputFile{suffix: "items.txt", content: data})
			cliArgs[i] = itemsFromFlag + "=" + mcpBgPlaceholder(idx)
		}
	}

	if refusal := mcpBgValidateLocalSafety(t, args, line, manifestBytes); refusal != nil {
		return nil, refusal, nil
	}

	workDir, _ := os.Getwd()
	return &mcpBgPlan{
		Tool:    t.name,
		Command: t.command,
		WorkDir: workDir,
		NoHist:  s.bgNoHistory(),
		cliArgs: cliArgs,
		inputs:  inputs,
	}, nil, nil
}

func mcpBgValidateLocalSafety(t mcpTool, args map[string]json.RawMessage, line []string, manifestBytes []byte) map[string]interface{} {
	var protection wipeProtection
	switch t.name {
	case "copy", "move":
		isMove := t.name == "move"
		sources, _ := mcpStrings(args["sources"], true)
		var absSources []string
		for _, raw := range sources {
			abs, err := mcpPathArg(raw)
			if err != nil {
				return mcpBgRefusalResult(t.command, "", err)
			}
			absSources = append(absSources, abs)
			if isMove {
				if perr := protection.checkUndoProtectedPath(abs); perr != nil {
					return mcpBgRefusalResult(t.command, "", perr)
				}
			}
		}
		// Check destination protected paths before missing-source and confirmation.
		if rawDest, ok := args["destination"]; ok {
			if dests, err := mcpStrings(rawDest, false); err == nil && len(dests) > 0 {
				if absDest, err := mcpPathArg(dests[0]); err == nil {
					if perr := protection.checkCreationProtectedPath(absDest); perr != nil {
						return mcpBgRefusalResult(t.command, "", perr)
					}
				}
			}
		}
		if rawTo, ok := args["to"]; ok {
			if tos, err := mcpStrings(rawTo, false); err == nil && len(tos) > 0 {
				if absTo, err := mcpPathArg(tos[0]); err == nil {
					if perr := protection.checkCreationProtectedPath(absTo); perr != nil {
						return mcpBgRefusalResult(t.command, "", perr)
					}
				}
			}
		}
		if resolvedDst := mcpBgResolvedCopyMoveDst(line); resolvedDst != "" {
			if perr := protection.checkCreationProtectedPath(resolvedDst); perr != nil {
				return mcpBgRefusalResult(t.command, "", perr)
			}
		}
		for _, abs := range absSources {
			if err := mcpBgCheckLocalSource(&protection, abs, isMove); err != nil {
				return mcpBgRefusalResult(t.command, "", err)
			}
		}
		if isMove {
			if refusal := mcpBgCheckConfirmation(t.command, "", t.name, args); refusal != nil {
				return refusal
			}
		}

	case "copy_batch", "move_batch":
		isMove := t.name == "move_batch"
		rows, err := parseMapManifest(manifestBytes)
		if err != nil {
			return mcpBgRefusalResult(t.command, "", err)
		}
		for i, row := range rows {
			if strings.HasSuffix(row.Dst, `\`) || strings.HasSuffix(row.Dst, "/") {
				return mcpBgRefusalResult(t.command, "", exitClassf(10, "pair %d: dst is an exact file path, not a folder", i+1))
			}
			src, err := mcpPathArg(row.Src)
			if err != nil {
				return mcpBgRefusalResult(t.command, "", err)
			}
			dst, err := mcpPathArg(row.Dst)
			if err != nil {
				return mcpBgRefusalResult(t.command, "", err)
			}
			if fsx.HasMask(src) || fsx.HasMask(dst) {
				return mcpBgRefusalResult(t.command, "", exitClassf(10, "pair %d: a pair takes no * or ?", i+1))
			}
			if isMove {
				if perr := protection.checkUndoProtectedPath(src); perr != nil {
					return mcpBgRefusalResult(t.command, "", perr)
				}
			}
			if perr := protection.checkCreationProtectedPath(dst); perr != nil {
				return mcpBgRefusalResult(t.command, "", perr)
			}
		}
		for i, row := range rows {
			src, _ := mcpPathArg(row.Src)
			if _, err := os.Lstat(src); errors.Is(err, fs.ErrNotExist) {
				return mcpBgRefusalResult(t.command, "", exitClassf(11, "pair %d: source not found: %s", i+1, src))
			} else if err != nil {
				return mcpBgRefusalResult(t.command, "", exitClassf(failureExitCode(err), "pair %d: %v", i+1, err))
			}
		}
		if isMove {
			if refusal := mcpBgCheckConfirmation(t.command, "", t.name, args); refusal != nil {
				return refusal
			}
		}

	case "delete":
		paths, _ := mcpStrings(args["paths"], true)
		allowMissing := mcpBoolOn(args["allow-missing"])
		var absPaths []string
		for _, raw := range paths {
			abs, err := mcpPathArg(raw)
			if err != nil {
				return mcpBgRefusalResult(t.command, "", err)
			}
			absPaths = append(absPaths, abs)
			if perr := protection.checkUndoProtectedPath(abs); perr != nil {
				return mcpBgRefusalResult(t.command, "", perr)
			}
		}
		for _, abs := range absPaths {
			if fsx.HasMask(abs) {
				matches, err := fsx.Glob(abs)
				if err != nil {
					return mcpBgRefusalResult(t.command, "", exitClassf(10, "invalid pattern %q: %v", abs, err))
				}
				for _, m := range matches {
					if perr := protection.checkUndoProtectedPath(m); perr != nil {
						return mcpBgRefusalResult(t.command, "", perr)
					}
				}
				if len(matches) == 0 && !allowMissing {
					return mcpBgRefusalResult(t.command, "", exitClassf(11, "no files matched pattern %q", abs))
				}
				continue
			}
			if _, err := os.Lstat(abs); errors.Is(err, fs.ErrNotExist) {
				if !allowMissing {
					return mcpBgRefusalResult(t.command, "", exitClassf(11, "target not found: %s", abs))
				}
			} else if err != nil {
				return mcpBgRefusalResult(t.command, "", exitClassf(failureExitCode(err), "%v", err))
			}
		}
		if refusal := mcpBgCheckConfirmation(t.command, "", t.name, args); refusal != nil {
			return refusal
		}

	case "compare":
		for _, key := range []string{"source", "destination"} {
			vals, _ := mcpStrings(args[key], false)
			if len(vals) == 0 {
				continue
			}
			abs, err := mcpPathArg(vals[0])
			if err != nil {
				return mcpBgRefusalResult(t.command, "", err)
			}
			if err := mcpBgCheckLocalExists(abs); err != nil {
				return mcpBgRefusalResult(t.command, "", err)
			}
		}

	case "checksum":
		var targets []string
		if raw, ok := args["path"]; ok {
			targets, _ = mcpStrings(raw, false)
		} else if raw, ok := args["paths"]; ok {
			targets, _ = mcpStrings(raw, true)
		}
		for _, raw := range targets {
			abs, err := mcpPathArg(raw)
			if err != nil {
				return mcpBgRefusalResult(t.command, "", err)
			}
			if err := mcpBgCheckLocalSource(&protection, abs, false); err != nil {
				return mcpBgRefusalResult(t.command, "", err)
			}
		}

	case "sizes":
		vals, _ := mcpStrings(args["path"], false)
		if len(vals) > 0 {
			abs, err := mcpPathArg(vals[0])
			if err != nil {
				return mcpBgRefusalResult(t.command, "", err)
			}
			if err := mcpBgCheckLocalExists(abs); err != nil {
				return mcpBgRefusalResult(t.command, "", err)
			}
		}

	case "find_text":
		paths, _ := mcpStrings(args["paths"], true)
		for _, raw := range paths {
			abs, err := mcpPathArg(raw)
			if err != nil {
				return mcpBgRefusalResult(t.command, "", err)
			}
			if err := mcpBgCheckLocalFindTextTarget(abs); err != nil {
				return mcpBgRefusalResult(t.command, "", err)
			}
		}
		if err := mcpBgValidateFindTextRegex(args); err != nil {
			return mcpBgRefusalResult(t.command, "", err)
		}
	}
	return nil
}

func mcpBgResolvedCopyMoveDst(line []string) string {
	last := ""
	for _, tok := range line[1:] {
		if strings.HasPrefix(tok, "-") || isNoHistToken(tok) {
			continue
		}
		last = tok
	}
	return last
}

func mcpBgCheckLocalExists(abs string) error {
	_, err := os.Lstat(abs)
	if errors.Is(err, fs.ErrNotExist) {
		return exitClassf(11, "target not found: %s", abs)
	}
	if err != nil {
		return exitClassf(failureExitCode(err), "%v", err)
	}
	return nil
}

func mcpBgCheckLocalSource(protection *wipeProtection, abs string, checkProtectedMatches bool) error {
	if fsx.HasMask(abs) {
		matches, err := fsx.Glob(abs)
		if err != nil {
			return exitClassf(10, "invalid pattern %q: %v", abs, err)
		}
		if len(matches) == 0 {
			return exitClassf(11, "no files matched pattern %q", abs)
		}
		if checkProtectedMatches {
			for _, m := range matches {
				if perr := protection.checkUndoProtectedPath(m); perr != nil {
					return perr
				}
			}
		}
		return nil
	}
	return mcpBgCheckLocalExists(abs)
}

func mcpBgCheckLocalFindTextTarget(abs string) error {
	if fsx.HasMask(abs) {
		matches, err := fsx.Glob(abs)
		if err != nil {
			return exitClassf(10, "invalid pattern %q: %v", abs, err)
		}
		if len(matches) == 0 {
			return exitClassf(11, "no files matched pattern %q", abs)
		}
		return nil
	}
	if !findTextTargetExists(abs) {
		return exitClassf(11, "target not found: %s", abs)
	}
	return nil
}

func mcpBgValidateFindTextRegex(args map[string]json.RawMessage) error {
	if !mcpBoolOn(args["regex"]) {
		return nil
	}
	patterns, err := mcpStrings(args["pattern"], true)
	if err != nil {
		return exitClassf(10, "pattern must be a string or list of strings")
	}
	opts := &findTextOpts{
		patterns:   patterns,
		regex:      true,
		ignoreCase: mcpBoolOn(args["ignore-case"]),
		multiline:  mcpBoolOn(args["multiline"]),
	}
	if _, err := compileFindTextRegexes(opts); err != nil {
		return exitClassf(10, "invalid regex pattern: %v", err)
	}
	return nil
}

func (s *mcpServer) preflightBackgroundRemote(ctx context.Context, t mcpTool, hostName string, args map[string]json.RawMessage) (*mcpBgPlan, map[string]interface{}, error) {
	if s.remotePoolFactory == nil {
		cfg, cfgErr := loadRemoteHosts()
		if cfgErr != nil {
			return nil, mcpFailedCall(cfgErr.Error()), nil
		}
		resolved, herr := cfg.resolveHost(hostName)
		if herr == nil && resolved.Kind == remoteHostKindAndroid {
			return s.preflightBackgroundAndroid(t, resolved, args)
		}
		if herr != nil {
			return nil, mcpFailedCall(herr.Error()), nil
		}
	}

	if err := t.validateRemoteArgs(args); err != nil {
		if errors.Is(err, errMcpUnknownArgument) {
			return nil, nil, err
		}
		return nil, mcpBgArgRefusal(t.command, hostName, err), nil
	}
	if t.name == "find_text" {
		if err := mcpBgValidateFindTextRegex(args); err != nil {
			return nil, mcpBgRefusalResult(t.command, hostName, err), nil
		}
	}

	pool, err := s.getRemotePool()
	if err != nil {
		return nil, mcpFailedCall(err.Error()), nil
	}
	host, err := pool.lookupHost(hostName)
	if err != nil {
		return nil, mcpFailedCall(err.Error()), nil
	}
	if host.Kind == remoteHostKindAndroid {
		return s.preflightBackgroundAndroid(t, host, args)
	}

	if mcpRemoteIsMutating(t.name, args) && len(host.ReadOnly) > 0 {
		started := time.Now()
		if gerr := mcpRunRemoteReadOnlyGuard(ctx, host, pool, t.name, args); gerr != nil {
			elapsedMs := max(time.Since(started).Milliseconds(), 0)
			return nil, mcpRemoteReadOnlyRefusalResult(host.Name, t.command, gerr, elapsedMs), nil
		}
	}
	if refusal := mcpBgCheckConfirmation(t.command, host.Name, t.name, args); refusal != nil {
		return nil, refusal, nil
	}

	cliArgs, inputs, err := mcpBgBuildRemoteCLIArgs(t, args, false)
	if err != nil {
		if errors.Is(err, errMcpUnknownArgument) {
			return nil, nil, err
		}
		return nil, mcpBgArgRefusal(t.command, host.Name, err), nil
	}
	workDir, _ := os.Getwd()
	return &mcpBgPlan{
		Tool:    t.name,
		Command: t.command,
		Host:    host.Name,
		WorkDir: workDir,
		NoHist:  s.bgNoHistory(),
		cliArgs: cliArgs,
		inputs:  inputs,
	}, nil, nil
}

func (s *mcpServer) preflightBackgroundAndroid(t mcpTool, host remoteHost, args map[string]json.RawMessage) (*mcpBgPlan, map[string]interface{}, error) {
	if !isAndroidSupportedMCPTool(t.name) {
		msg := fmt.Sprintf("tool %q is not supported on Android device %q; supported Android functions: %s. Nothing was run locally.",
			t.name, host.Name, androidMCPToolList)
		return nil, mcpAnswerResult(newADBMachineAnswer(t.command, host.Name, time.Now(), VerdictNotProven, 10, reasonBadArgument, msg, "", nil, map[string]interface{}{
			"host":           host.Name,
			"tool":           t.name,
			"supportedTools": androidMCPToolList,
		}, nil, 0)), nil
	}
	if err := t.validateRemoteArgsFor(args, true); err != nil {
		if errors.Is(err, errMcpUnknownArgument) {
			return nil, nil, err
		}
		return nil, mcpBgArgRefusal(t.command, host.Name, err), nil
	}
	if refusal := mcpBgCheckConfirmation(t.command, host.Name, t.name, args); refusal != nil {
		return nil, refusal, nil
	}
	cliArgs, inputs, err := mcpBgBuildRemoteCLIArgs(t, args, true)
	if err != nil {
		if errors.Is(err, errMcpUnknownArgument) {
			return nil, nil, err
		}
		return nil, mcpBgArgRefusal(t.command, host.Name, err), nil
	}
	workDir, _ := os.Getwd()
	return &mcpBgPlan{
		Tool:    t.name,
		Command: t.command,
		Host:    host.Name,
		WorkDir: workDir,
		NoHist:  s.bgNoHistory(),
		cliArgs: cliArgs,
		inputs:  inputs,
	}, nil, nil
}

func (s *mcpServer) preflightBackgroundCrossHost(ctx context.Context, t mcpTool, fromHost, toHost string, args map[string]json.RawMessage) (*mcpBgPlan, map[string]interface{}, error) {
	if t.name != "copy" && t.name != "move" && t.name != "copy_batch" && t.name != "move_batch" && t.name != "compare" {
		return nil, mcpBgRefusalResult(t.command, crossHostLabelFor(fromHost, toHost), exitClassf(10, "cross-host background execution is not supported for %s", t.name)), nil
	}
	if err := t.validateRemoteArgs(args); err != nil {
		if errors.Is(err, errMcpUnknownArgument) {
			return nil, nil, err
		}
		return nil, mcpBgArgRefusal(t.command, crossHostLabelFor(fromHost, toHost), err), nil
	}

	var pool *remoteMCPPool
	if s.remotePoolFactory != nil || (!isADBHostSelector(fromHost) && !isADBHostSelector(toHost)) {
		var perr error
		pool, perr = s.getRemotePool()
		if perr != nil {
			return nil, mcpFailedCall(perr.Error()), nil
		}
	}

	started := time.Now()
	if t.name == "compare" {
		from, to, hostLabel, err := resolveCrossHostCompareEndpoints(pool, fromHost, toHost)
		if err != nil {
			var src, dst string
			_ = json.Unmarshal(args["source"], &src)
			_ = json.Unmarshal(args["destination"], &dst)
			req := crossHostCompareRequest{FromHost: fromHost, ToHost: toHost, Source: src, Target: dst}
			return nil, mcpAnswerResult(buildCrossHostErrorAnswer(hostLabel, req, started, err)), nil
		}
		var src, dst string
		_ = json.Unmarshal(args["source"], &src)
		_ = json.Unmarshal(args["destination"], &dst)
		req := crossHostCompareRequest{
			FromHost: fromHost,
			ToHost:   toHost,
			Source:   src,
			Target:   dst,
			ByHash:   mcpBoolOn(args["by-hash"]),
			Strict:   mcpBoolOn(args["strict"]),
		}
		if err := validateCrossHostCompareRequest(req); err != nil {
			return nil, mcpAnswerResult(buildCrossHostErrorAnswer(hostLabel, req, started, err)), nil
		}
		if from.isLocal {
			if abs, aerr := mcpPathArg(src); aerr != nil {
				return nil, mcpBgRefusalResult(t.command, hostLabel, aerr), nil
			} else if lerr := mcpBgCheckLocalExists(abs); lerr != nil {
				return nil, mcpBgRefusalResult(t.command, hostLabel, lerr), nil
			}
		}
		if to.isLocal {
			if abs, aerr := mcpPathArg(dst); aerr != nil {
				return nil, mcpBgRefusalResult(t.command, hostLabel, aerr), nil
			} else if lerr := mcpBgCheckLocalExists(abs); lerr != nil {
				return nil, mcpBgRefusalResult(t.command, hostLabel, lerr), nil
			}
		}
		cliArgs, inputs, err := mcpBgBuildRemoteCLIArgs(t, args, false)
		if err != nil {
			return nil, mcpBgArgRefusal(t.command, hostLabel, err), nil
		}
		workDir, _ := os.Getwd()
		return &mcpBgPlan{
			Tool:     t.name,
			Command:  t.command,
			FromHost: from.name,
			ToHost:   to.name,
			WorkDir:  workDir,
			NoHist:   s.bgNoHistory(),
			cliArgs:  cliArgs,
			inputs:   inputs,
		}, nil, nil
	}

	cmd, isMove, isBatch, err := normalizeCrossHostTransferCommand(t.name)
	if err != nil {
		return nil, mcpBgRefusalResult(t.command, crossHostLabelFor(fromHost, toHost), err), nil
	}
	req := crossHostTransferRequest{
		Command:       t.name,
		FromHost:      fromHost,
		ToHost:        toHost,
		Replace:       mcpBoolOn(args["replace"]),
		CreateParents: mcpBoolOn(args["create-parents"]),
		VerifySha256:  mcpBoolOn(args["verify-sha256"]),
		Yes:           mcpBoolOn(args["yes"]),
		DryRun:        mcpBoolOn(args["dry-run"]),
		NoHistory:     s.bgNoHistory(),
		Origin:        "mcp",
	}
	if raw, ok := args["sources"]; ok {
		_ = json.Unmarshal(raw, &req.Sources)
	}
	if raw, ok := args["destination"]; ok {
		_ = json.Unmarshal(raw, &req.Destination)
	}
	if raw, ok := args["to"]; ok {
		_ = json.Unmarshal(raw, &req.To)
	}
	if raw, ok := args["items"]; ok {
		_ = json.Unmarshal(raw, &req.Items)
	}

	from, to, hostLabel, err := resolveCrossHostTransferEndpoints(pool, fromHost, toHost, cmd)
	if err != nil {
		return nil, mcpAnswerResult(buildCrossHostTransferErrorAnswer(cmd, hostLabel, req, started, err, nil)), nil
	}
	validatedItems, err := validateCrossHostTransferRequest(cmd, isMove, isBatch, req)
	if err != nil {
		return nil, mcpAnswerResult(buildCrossHostTransferErrorAnswer(cmd, hostLabel, req, started, err, nil)), nil
	}
	if err := guardCrossHostTransferReadOnly(ctx, pool, cmd, from, to, req, validatedItems, isMove, isBatch); err != nil {
		return nil, mcpAnswerResult(buildCrossHostTransferErrorAnswer(cmd, hostLabel, req, started, err, nil)), nil
	}

	var protection wipeProtection
	if isBatch {
		for i, row := range validatedItems {
			if from.isLocal {
				src, aerr := mcpPathArg(row.Src)
				if aerr != nil {
					return nil, mcpBgRefusalResult(cmd, hostLabel, aerr), nil
				}
				if isMove {
					if perr := protection.checkUndoProtectedPath(src); perr != nil {
						return nil, mcpBgRefusalResult(cmd, hostLabel, perr), nil
					}
				}
				if _, serr := os.Lstat(src); errors.Is(serr, fs.ErrNotExist) {
					return nil, mcpBgRefusalResult(cmd, hostLabel, exitClassf(11, "pair %d: source not found: %s", i+1, src)), nil
				} else if serr != nil {
					return nil, mcpBgRefusalResult(cmd, hostLabel, exitClassf(failureExitCode(serr), "pair %d: %v", i+1, serr)), nil
				}
			}
			if to.isLocal {
				dst, aerr := mcpPathArg(row.Dst)
				if aerr != nil {
					return nil, mcpBgRefusalResult(cmd, hostLabel, aerr), nil
				}
				if perr := protection.checkCreationProtectedPath(dst); perr != nil {
					return nil, mcpBgRefusalResult(cmd, hostLabel, perr), nil
				}
			}
		}
	} else {
		if from.isLocal {
			for _, raw := range req.Sources {
				src, aerr := mcpPathArg(raw)
				if aerr != nil {
					return nil, mcpBgRefusalResult(cmd, hostLabel, aerr), nil
				}
				if isMove {
					if perr := protection.checkUndoProtectedPath(src); perr != nil {
						return nil, mcpBgRefusalResult(cmd, hostLabel, perr), nil
					}
				}
				if lerr := mcpBgCheckLocalSource(&protection, src, isMove); lerr != nil {
					return nil, mcpBgRefusalResult(cmd, hostLabel, lerr), nil
				}
			}
		}
		if to.isLocal {
			dstRaw := firstNonEmpty(req.Destination, req.To)
			if dstRaw != "" {
				dst, aerr := mcpPathArg(dstRaw)
				if aerr != nil {
					return nil, mcpBgRefusalResult(cmd, hostLabel, aerr), nil
				}
				if perr := protection.checkCreationProtectedPath(dst); perr != nil {
					return nil, mcpBgRefusalResult(cmd, hostLabel, perr), nil
				}
			}
		}
	}

	if isMove && !req.Yes && !req.DryRun {
		err := &jsonRefusalError{
			code:        10,
			reason:      reasonNeedsConfirmation,
			allowOption: "yes",
			err:         fmt.Errorf("cross-computer %s permanently removes source files after verified transfer (without the Recycle Bin); pass yes to confirm", cmd),
		}
		return nil, mcpAnswerResult(buildCrossHostTransferErrorAnswer(cmd, hostLabel, req, started, err, nil)), nil
	}

	cliArgs, inputs, err := mcpBgBuildRemoteCLIArgs(t, args, false)
	if err != nil {
		return nil, mcpBgArgRefusal(cmd, hostLabel, err), nil
	}
	workDir, _ := os.Getwd()
	return &mcpBgPlan{
		Tool:     t.name,
		Command:  t.command,
		FromHost: from.name,
		ToHost:   to.name,
		WorkDir:  workDir,
		NoHist:   s.bgNoHistory(),
		cliArgs:  cliArgs,
		inputs:   inputs,
	}, nil, nil
}

// mcpBgBuildRemoteCLIArgs builds CLI verb + flags + verbatim paths for
// single-host remote (--host) and cross-host (--from-host / --to-host) runs.
// It never calls filepath.Abs or os.Stat on remote paths.
func mcpBgBuildRemoteCLIArgs(t mcpTool, args map[string]json.RawMessage, isAndroid bool) (cliArgs []string, inputs []mcpBgInputFile, err error) {
	cliArgs = []string{t.command}
	var pos []string

	switch t.name {
	case "copy", "move":
		sources, err := mcpStrings(args["sources"], true)
		if err != nil || len(sources) == 0 {
			return nil, nil, errors.New("sources is required")
		}
		pos = append(pos, sources...)
		if rawDest, ok := args["destination"]; ok {
			dests, derr := mcpStrings(rawDest, false)
			if derr != nil || len(dests) == 0 {
				return nil, nil, errors.New("destination must be a path")
			}
			pos = append(pos, ensureTrailingFolderSep(dests[0], isAndroid))
		} else if rawTo, ok := args["to"]; ok {
			tos, terr := mcpStrings(rawTo, false)
			if terr != nil || len(tos) == 0 {
				return nil, nil, errors.New("to must be a path")
			}
			pos = append(pos, tos[0])
		} else {
			return nil, nil, errors.New("give destination (a folder) or to (the exact target path)")
		}

	case "copy_batch", "move_batch":
		raw, ok := args["items"]
		if !ok {
			return nil, nil, errors.New("items is required")
		}
		data, err := marshalVerbatimManifestJSONL(raw)
		if err != nil {
			return nil, nil, err
		}
		idx := len(inputs)
		inputs = append(inputs, mcpBgInputFile{suffix: "pairs.jsonl", content: data})
		cliArgs = append(cliArgs, mapFromFlag+"="+mcpBgPlaceholder(idx))

	case "delete":
		paths, err := mcpStrings(args["paths"], true)
		if err != nil || len(paths) == 0 {
			return nil, nil, errors.New("paths is required")
		}
		pos = append(pos, paths...)

	case "compare":
		srcVals, err := mcpStrings(args["source"], false)
		if err != nil || len(srcVals) == 0 {
			return nil, nil, errors.New("source is required")
		}
		dstVals, err := mcpStrings(args["destination"], false)
		if err != nil || len(dstVals) == 0 {
			return nil, nil, errors.New("destination is required")
		}
		pos = append(pos, srcVals[0], dstVals[0])

	case "checksum":
		if raw, ok := args["path"]; ok {
			vals, verr := mcpStrings(raw, false)
			if verr != nil || len(vals) == 0 {
				return nil, nil, errors.New("path must be a path")
			}
			pos = append(pos, vals[0])
		} else if raw, ok := args["paths"]; ok {
			vals, verr := mcpStrings(raw, true)
			if verr != nil || len(vals) == 0 {
				return nil, nil, errors.New("paths must be a list of paths")
			}
			// remoteBuildHashArgs accepts positional paths only (not --items-from).
			pos = append(pos, vals...)
		} else {
			return nil, nil, errors.New("give path (one item) or paths (a list of items)")
		}

	case "sizes":
		vals, err := mcpStrings(args["path"], false)
		if err != nil || len(vals) == 0 {
			return nil, nil, errors.New("path is required")
		}
		pos = append(pos, vals[0])

	case "find_text":
		paths, err := mcpStrings(args["paths"], true)
		if err != nil || len(paths) == 0 {
			return nil, nil, errors.New("paths is required")
		}
		pos = append(pos, paths...)
	}

	for _, id := range t.mcpFunc.params {
		if id == "host" || id == "from-host" || id == "to-host" {
			continue
		}
		raw, ok := args[id]
		if !ok {
			if slices.Contains(t.required, id) {
				return nil, nil, fmt.Errorf("%s is required", id)
			}
			continue
		}
		words, err := t.paramWords(id, raw)
		if err != nil {
			return nil, nil, fmt.Errorf("%s: %w", id, err)
		}
		cliArgs = append(cliArgs, words...)
	}
	cliArgs = append(cliArgs, t.fixed...)
	if t.readOnly {
		cliArgs = append(cliArgs, "nohist")
	}
	if len(pos) > 0 {
		cliArgs = append(cliArgs, "--")
		cliArgs = append(cliArgs, pos...)
	}
	return cliArgs, inputs, nil
}

func ensureTrailingFolderSep(p string, isAndroid bool) string {
	if strings.HasSuffix(p, `\`) || strings.HasSuffix(p, "/") {
		return p
	}
	if isAndroid && (strings.HasPrefix(p, "/") || (len(p) >= len("run-as:") && strings.EqualFold(p[:len("run-as:")], "run-as:"))) {
		return p + "/"
	}
	return p + `\`
}

func marshalVerbatimManifestJSONL(raw json.RawMessage) ([]byte, error) {
	var items []map[string]string
	if err := json.Unmarshal(raw, &items); err != nil || len(items) == 0 {
		return nil, errors.New("items must be a list of {src, dst, expectSha256}")
	}
	var body bytes.Buffer
	for _, item := range items {
		for name := range item {
			if name != "src" && name != "dst" && name != "expectSha256" {
				return nil, fmt.Errorf("%w %q in items", errMcpUnknownArgument, name)
			}
		}
		line, err := json.Marshal(mapFromRow{
			Src:          item["src"],
			Dst:          item["dst"],
			ExpectSha256: item["expectSha256"],
		})
		if err != nil {
			return nil, err
		}
		body.Write(line)
		body.WriteByte('\n')
	}
	return body.Bytes(), nil
}

func mcpBgUnsupportedToolRefusal(t mcpTool) map[string]interface{} {
	msg := fmt.Sprintf("tool %q does not support background execution; supported background tools: %s",
		t.name, strings.Join(mcpBackgroundTools, ", "))
	return mcpAnswerResult(machineAnswer{
		SchemaVersion: SchemaVersion,
		Command:       strings.ReplaceAll(t.command, ".", " "),
		Status:        "refused",
		Verdict:       string(VerdictNotProven),
		ExitCode:      10,
		Reason:        reasonBadArgument,
		Message:       msg,
		Next:          &outcomeNext{Retryable: false},
		Data: map[string]interface{}{
			"tool":           t.name,
			"supportedTools": mcpBackgroundTools,
		},
	})
}

func mcpBgCheckConfirmation(command, host, toolName string, args map[string]json.RawMessage) map[string]interface{} {
	var action string
	switch toolName {
	case "move", "move_batch":
		action = "moving files"
	case "delete":
		action = "deleting files"
	default:
		return nil
	}
	if mcpBoolOn(args["yes"]) || mcpBoolOn(args["dry-run"]) {
		return nil
	}
	return mcpBgRefusalResult(command, host, refuseInteractivePrompt(action+" requires confirmation", "--yes"))
}

func mcpBgArgRefusal(command, host string, err error) map[string]interface{} {
	var jr *jsonRefusalError
	var ec *exitClassError
	if !errors.As(err, &jr) && !errors.As(err, &ec) {
		err = &jsonRefusalError{code: 10, reason: reasonBadArgument, err: err}
	}
	return mcpBgRefusalResult(command, host, err)
}

func mcpBgRefusalResult(command, host string, err error) map[string]interface{} {
	code := failureExitCode(err)
	if code == 0 {
		code = 10
	}
	reason := jsonRefusalReason(err)
	status, normReason := machineStatusAndReason(VerdictNotProven, code, "", reason, false)
	var next *outcomeNext
	if allow := jsonRefusalAllowOption(err); allow != "" {
		next = &outcomeNext{AllowOption: allow}
	} else {
		next = &outcomeNext{Retryable: false}
	}
	return mcpAnswerResult(machineAnswer{
		SchemaVersion: SchemaVersion,
		Command:       strings.ReplaceAll(command, ".", " "),
		Host:          host,
		Status:        status,
		Verdict:       string(VerdictNotProven),
		ExitCode:      code,
		Reason:        normReason,
		Message:       err.Error(),
		Next:          next,
	})
}
