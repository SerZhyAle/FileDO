//go:build windows

package main

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"slices"
	"strings"
	"time"
	"unicode"
	"unicode/utf8"

	"filedo/supervise"
)

// Remote Windows SSH routing for `run_program`, `run_chain`, and `background_run`
// (FILEDO-1969, child 5/6 of FILEDO-1920).
//
// Targets configured remote Windows SSH computers from cli-settings.json only
// (never Android/adb or unconfigured hosts), enforces DEVICE-LEASE 0.1 fail-closed
// before any remote command starts, enforces the host's readOnly folder guard
// fail-closed against cwd / writePaths / mutating chain steps, and forwards
// structured MCP JSON-RPC calls over remoteMCPPool (never raw shell strings).

const (
	mcpMaxWritePaths  = 128
	mcpWritePathsDesc = "Optional paths the program intends to write (checked against remote read-only folders)."
)

func parseMCPWritePaths(arguments map[string]json.RawMessage) ([]string, map[string]json.RawMessage, error) {
	raw, ok := arguments["writePaths"]
	if !ok {
		return nil, arguments, nil
	}
	var paths []string
	if err := json.Unmarshal(raw, &paths); err != nil {
		return nil, nil, fmt.Errorf("%w: writePaths must be a list of strings", errMcpUnknownArgument)
	}
	stripped := make(map[string]json.RawMessage, len(arguments)-1)
	for k, v := range arguments {
		if k != "writePaths" {
			stripped[k] = v
		}
	}
	return paths, stripped, nil
}

func validateMCPWritePaths(paths []string) error {
	if len(paths) > mcpMaxWritePaths {
		return mcpProgramRefusal(10, reasonBadArgument, "%d writePaths supplied; at most %d are allowed", len(paths), mcpMaxWritePaths)
	}
	for i, p := range paths {
		if strings.TrimSpace(p) == "" {
			return mcpProgramRefusal(10, reasonBadArgument, "writePaths[%d] must not be empty", i)
		}
		if !utf8.ValidString(p) || utf8.RuneCountInString(p) > mcpProgramMaxPathChars {
			return mcpProgramRefusal(10, reasonBadArgument, "writePaths[%d] must be valid UTF-8 of at most %d characters", i, mcpProgramMaxPathChars)
		}
		if strings.ContainsRune(p, 0) {
			return mcpProgramRefusal(10, reasonBadArgument, "writePaths[%d] contains a NUL byte", i)
		}
		if strings.ContainsFunc(p, unicode.IsControl) {
			return mcpProgramRefusal(10, reasonBadArgument, "writePaths[%d] contains a control character", i)
		}
	}
	return nil
}

// collectBestEffortSecretValues collects locally present values for secretEnv
// variable names so local audit history masks them even though the remote host
// resolves secretEnv on its own side. Missing variables are ignored here.
func collectBestEffortSecretValues(names []string) []string {
	if len(names) == 0 {
		return nil
	}
	var values []string
	for _, name := range names {
		if v, ok := os.LookupEnv(name); ok && v != "" {
			values = append(values, v)
		}
	}
	return values
}

func mcpRemoteRefusalAnswer(command, hostName, reason, msg string, data map[string]interface{}, next *outcomeNext, started time.Time) map[string]interface{} {
	now := time.Now().UTC()
	if next == nil {
		next = &outcomeNext{Retryable: false}
	}
	return mcpAnswerResult(machineAnswer{
		SchemaVersion: SchemaVersion,
		Command:       command,
		Host:          hostName,
		Status:        "refused",
		Verdict:       string(VerdictNotProven),
		ExitCode:      10,
		Reason:        reason,
		Message:       msg,
		ElapsedMs:     max(time.Since(started).Milliseconds(), 0),
		StartedAt:     started.UTC().Format(time.RFC3339Nano),
		FinishedAt:    now.Format(time.RFC3339Nano),
		Next:          next,
		Data:          data,
	})
}

func mcpRemotePoolErrorResult(command, hostName string, err error, started time.Time) (map[string]interface{}, int, string, string) {
	var re *remoteMCPError
	if errors.As(err, &re) {
		switch re.Kind {
		case remoteErrUnknownHost:
			msg := re.Message + " Nothing was run remotely or locally."
			return mcpRemoteRefusalAnswer(command, hostName, reasonBadArgument, msg, map[string]interface{}{
				"host": hostName,
			}, nil, started), 10, reasonBadArgument, msg
		}
	}
	cliErr := remoteMCPErrorToCLI(hostName, err)
	code := failureExitCode(cliErr)
	if code == 0 {
		code = 2
	}
	reason := jsonRefusalReason(cliErr)
	status, normReason := machineStatusAndReason(VerdictNotProven, code, reason, "", false)
	msg := err.Error()
	return mcpAnswerResult(machineAnswer{
		SchemaVersion: SchemaVersion,
		Command:       command,
		Host:          hostName,
		Status:        status,
		Verdict:       string(VerdictNotProven),
		ExitCode:      code,
		Reason:        normReason,
		Message:       msg,
		ElapsedMs:     max(time.Since(started).Milliseconds(), 0),
		StartedAt:     started.UTC().Format(time.RFC3339Nano),
		FinishedAt:    time.Now().UTC().Format(time.RFC3339Nano),
		Next:          &outcomeNext{Retryable: false},
		Data: map[string]interface{}{
			"host": hostName,
		},
	}), code, normReason, msg
}

// resolveRemoteProgramHost validates hostName purely locally before any network I/O.
// Remote program gateway targets configured Windows SSH computers only.
func resolveRemoteProgramHost(pool *remoteMCPPool, toolName, command, hostName string, started time.Time) (remoteHost, map[string]interface{}, string) {
	if isADBHostSelector(hostName) {
		msg := fmt.Sprintf("tool %q with host targets configured remote Windows computers only; Android/adb target %q is not supported. Nothing was run remotely or locally.", toolName, hostName)
		return remoteHost{}, mcpRemoteRefusalAnswer(command, hostName, reasonBadArgument, msg, map[string]interface{}{
			"host": hostName,
			"tool": toolName,
		}, nil, started), msg
	}
	host, err := pool.lookupHost(hostName)
	if err != nil {
		msg := err.Error() + " Nothing was run remotely or locally."
		return remoteHost{}, mcpRemoteRefusalAnswer(command, hostName, reasonBadArgument, msg, map[string]interface{}{
			"host": hostName,
			"tool": toolName,
		}, nil, started), msg
	}
	if host.Kind == remoteHostKindAndroid || (host.Kind != "" && host.Kind != remoteHostKindWindows) {
		msg := fmt.Sprintf("tool %q with host targets configured remote Windows computers only; %q has kind %q. Nothing was run remotely or locally.", toolName, host.Name, host.Kind)
		return remoteHost{}, mcpRemoteRefusalAnswer(command, host.Name, reasonBadArgument, msg, map[string]interface{}{
			"host": host.Name,
			"tool": toolName,
			"kind": host.Kind,
		}, nil, started), msg
	}
	if strings.TrimSpace(host.SSH) == "" {
		msg := fmt.Sprintf("remote computer %q has no ssh target configured in cli-settings.json. Nothing was run remotely or locally.", host.Name)
		return remoteHost{}, mcpRemoteRefusalAnswer(command, host.Name, reasonBadArgument, msg, map[string]interface{}{
			"host": host.Name,
			"tool": toolName,
		}, nil, started), msg
	}
	return host, nil, ""
}

// enforceRemoteProgramDeviceLease enforces DEVICE-LEASE 0.1 fail-closed before
// starting or inspecting remote program gateway calls.
//   - Refuses on any live foreign lease or owner-hold (ignoring warn policy).
//   - Refuses on unreadable or corrupt matching lease files.
//   - When the host declares leaseKey, refuses unless the caller holds a live lease
//     and renews lastSeenAt atomically.
func enforceRemoteProgramDeviceLease(ctx context.Context, command string, host remoteHost, started time.Time) ([]string, map[string]interface{}, string) {
	cfg, cfgErr := devicesHostHookLoadConfigFn()
	if cfgErr != nil {
		msg := fmt.Sprintf("refused %s on remote computer %q: could not load device lease settings (%v); failing closed.", command, host.Name, cfgErr)
		return nil, mcpRemoteRefusalAnswer(command, host.Name, reasonConflict, msg, map[string]interface{}{
			"host":       host.Name,
			"failClosed": true,
		}, nil, started), msg
	}

	declaredLeaseKey := strings.TrimSpace(host.LeaseKey)
	for i := range cfg.Hosts {
		if strings.EqualFold(cfg.Hosts[i].Name, host.Name) {
			if declaredLeaseKey == "" {
				declaredLeaseKey = strings.TrimSpace(cfg.Hosts[i].LeaseKey)
			}
			break
		}
	}
	requireLease := declaredLeaseKey != ""

	leasesDir := strings.TrimSpace(cfg.Devices.LeasesDir)
	if leasesDir == "" {
		if requireLease {
			msg := fmt.Sprintf("refused %s on remote computer %q: lease %q is required, but devices.leasesDir is not configured in cli-settings.json.", command, host.Name, declaredLeaseKey)
			return nil, mcpRemoteRefusalAnswer(command, host.Name, reasonConflict, msg, map[string]interface{}{
				"host":          host.Name,
				"leaseKey":      declaredLeaseKey,
				"leaseRequired": true,
				"failClosed":    true,
			}, &outcomeNext{
				Retryable:        false,
				SuggestedCommand: fmt.Sprintf("filedo devices claim %s --json", declaredLeaseKey),
			}, started), msg
		}
		return nil, nil, ""
	}
	info, serr := os.Stat(leasesDir)
	if serr != nil || !info.IsDir() {
		if requireLease || (serr != nil && !errors.Is(serr, os.ErrNotExist)) {
			detail := "not a directory"
			if serr != nil {
				detail = serr.Error()
			}
			msg := fmt.Sprintf("refused %s on remote computer %q: could not inspect device leasesDir %q (%s); failing closed.", command, host.Name, leasesDir, detail)
			data := map[string]interface{}{
				"host":       host.Name,
				"failClosed": true,
			}
			if requireLease {
				data["leaseKey"] = declaredLeaseKey
				data["leaseRequired"] = true
			}
			return nil, mcpRemoteRefusalAnswer(command, host.Name, reasonConflict, msg, data, nil, started), msg
		}
		return nil, nil, ""
	}

	hostCopy := host
	keys := resolveHostHookKeys(deviceHostHookTarget{Host: &hostCopy}, cfg)
	if len(keys) == 0 {
		if requireLease {
			msg := fmt.Sprintf("refused %s on remote computer %q: leaseKey %q is invalid.", command, host.Name, declaredLeaseKey)
			return nil, mcpRemoteRefusalAnswer(command, host.Name, reasonConflict, msg, map[string]interface{}{
				"host":          host.Name,
				"leaseKey":      declaredLeaseKey,
				"leaseRequired": true,
				"failClosed":    true,
			}, nil, started), msg
		}
		return nil, nil, ""
	}

	agentsCfg, _ := devicesHostHookLoadAgentsFn()
	devicesCfg := cfg.Devices.withLeaseDefaults()
	now := devicesLeaseStoreNowFn().UTC()

	callerOpts := DeviceLeaseCallerOptions{OwnerPID: -1}
	identity, idErr := resolveDeviceLeaseIdentity(agentsCfg, devicesCfg, callerOpts)
	hasIdentity := idErr == nil

	for _, key := range keys {
		path := deviceLeaseFilePath(leasesDir, key)
		data, rerr := os.ReadFile(path)
		if rerr != nil {
			if errors.Is(rerr, os.ErrNotExist) {
				continue
			}
			msg := fmt.Sprintf("refused %s on remote computer %q: could not read device lease %q (%v); failing closed.", command, host.Name, key, rerr)
			return nil, mcpRemoteRefusalAnswer(command, host.Name, reasonConflict, msg, map[string]interface{}{
				"host":       host.Name,
				"leaseKey":   key,
				"failClosed": true,
			}, nil, started), msg
		}
		parsed := parseDeviceLeaseRecord(data)
		if parsed.rawSessionID == deviceLeaseOwnerHoldSession {
			if parsed.record.ID == "" || strings.EqualFold(parsed.record.ID, key) {
				w := makeDeviceLeaseWarning(key, parsed, now)
				return nil, mcpForeignDeviceLeaseRefusal(command, host.Name, &w), w.Message
			}
			continue
		}
		if parsed.status != leaseFileValid {
			msg := fmt.Sprintf("refused %s on remote computer %q: device lease %q is unreadable or corrupt; failing closed.", command, host.Name, key)
			return nil, mcpRemoteRefusalAnswer(command, host.Name, reasonConflict, msg, map[string]interface{}{
				"host":       host.Name,
				"leaseKey":   key,
				"failClosed": true,
			}, nil, started), msg
		}
		if !strings.EqualFold(parsed.record.ID, key) {
			continue
		}
		if hasIdentity && isSameDeviceLeaseOwner(parsed.record, identity.SessionID, identity.Holder) {
			if requireLease && !isDeviceLeaseLive(parsed, devicesCfg, now) {
				msg := fmt.Sprintf("refused %s on remote computer %q: caller lease %q is expired or inactive. Claim it before running remote commands.", command, host.Name, declaredLeaseKey)
				return nil, mcpRemoteRefusalAnswer(command, host.Name, reasonConflict, msg, map[string]interface{}{
					"host":          host.Name,
					"leaseKey":      declaredLeaseKey,
					"leaseRequired": true,
				}, &outcomeNext{
					Retryable:        true,
					SuggestedCommand: fmt.Sprintf("filedo devices claim %s --json", declaredLeaseKey),
				}, started), msg
			}
		}
	}

	hookRes := runDeviceHostHook(ctx, deviceHostHookOptions{
		Devices:     cfg.Devices,
		HostsConfig: cfg,
		Agents:      agentsCfg,
		Targets:     []deviceHostHookTarget{{Host: &hostCopy}},
	})
	if hookRes.Warning != nil {
		// Remote program gateway always enforces foreign leases fail-closed regardless of foreignHostPolicy.
		return nil, mcpForeignDeviceLeaseRefusal(command, host.Name, hookRes.Warning), hookRes.Warning.Message
	}
	if requireLease && len(hookRes.Renewed) == 0 {
		msg := fmt.Sprintf("refused %s on remote computer %q: active device lease %q is required before starting remote commands.", command, host.Name, declaredLeaseKey)
		return nil, mcpRemoteRefusalAnswer(command, host.Name, reasonConflict, msg, map[string]interface{}{
			"host":          host.Name,
			"leaseKey":      declaredLeaseKey,
			"leaseRequired": true,
		}, &outcomeNext{
			Retryable:        true,
			SuggestedCommand: fmt.Sprintf("filedo devices claim %s --json", declaredLeaseKey),
		}, started), msg
	}
	return hookRes.Renewed, nil, ""
}

func appendRemoteProgramTargets(targets []remoteReadOnlyTarget, cwd string, writePaths []string) []remoteReadOnlyTarget {
	if cwd != "" {
		targets = append(targets, remoteReadOnlyTarget{
			Path: cwd,
			Mode: remoteCheckAtOrUnder,
		})
	}
	for _, p := range writePaths {
		targetPath := p
		if cwd != "" && !filepathIsAbsWin(p) {
			targetPath = joinRemoteWindowsPath(cwd, p)
		}
		targets = append(targets, remoteReadOnlyTarget{
			Path:     targetPath,
			Mode:     remoteCheckAtOrUnder,
			Wildcard: hasRemoteWildcard(targetPath),
		})
	}
	return targets
}

func guardRemoteProgramPaths(ctx context.Context, host remoteHost, pool *remoteMCPPool, op, cwd string, writePaths []string) error {
	if len(host.ReadOnly) == 0 {
		return nil
	}
	targets := appendRemoteProgramTargets(nil, cwd, writePaths)
	if len(targets) == 0 {
		return nil
	}
	return guardRemoteReadOnly(ctx, host, pool, remoteReadOnlyRequest{
		Operation: op,
		Targets:   targets,
	})
}

func mcpJSONContainsDollarRef(raw json.RawMessage) bool {
	trimmed := bytes.TrimSpace(raw)
	if len(trimmed) == 0 {
		return false
	}
	switch trimmed[0] {
	case '{':
		var obj map[string]json.RawMessage
		if err := json.Unmarshal(trimmed, &obj); err != nil {
			return true
		}
		if _, hasRef := obj["$ref"]; hasRef {
			return true
		}
		for _, v := range obj {
			if mcpJSONContainsDollarRef(v) {
				return true
			}
		}
	case '[':
		var arr []json.RawMessage
		if err := json.Unmarshal(trimmed, &arr); err != nil {
			return true
		}
		for _, elem := range arr {
			if mcpJSONContainsDollarRef(elem) {
				return true
			}
		}
	}
	return false
}

func guardRemoteChainPaths(ctx context.Context, host remoteHost, pool *remoteMCPPool, raw mcpChainCallArgs) error {
	if len(host.ReadOnly) == 0 {
		return nil
	}
	targets := appendRemoteProgramTargets(nil, raw.Cwd, raw.WritePaths)
	for _, step := range raw.Steps {
		if step.Kind != "program" {
			continue
		}
		if step.Cwd != "" {
			targets = append(targets, remoteReadOnlyTarget{Path: step.Cwd, Mode: remoteCheckAtOrUnder})
		}
		baseCwd := firstNonEmpty(step.Cwd, raw.Cwd)
		for _, p := range step.WritePaths {
			tp := p
			if baseCwd != "" && !filepathIsAbsWin(p) {
				tp = joinRemoteWindowsPath(baseCwd, p)
			}
			targets = append(targets, remoteReadOnlyTarget{
				Path:     tp,
				Mode:     remoteCheckAtOrUnder,
				Wildcard: hasRemoteWildcard(tp),
			})
		}
	}
	if len(targets) > 0 {
		if err := guardRemoteReadOnly(ctx, host, pool, remoteReadOnlyRequest{
			Operation: mcpProgramChainCommand,
			Targets:   targets,
		}); err != nil {
			return err
		}
	}
	for i, step := range raw.Steps {
		if step.Kind != "filedo" {
			continue
		}
		var stepArgs map[string]json.RawMessage
		if len(step.Arguments) > 0 {
			if err := json.Unmarshal(step.Arguments, &stepArgs); err != nil {
				return remoteGuardFailClosed(host, mcpProgramChainCommand, fmt.Sprintf("step %d (%s) has unreadable arguments: %v", i+1, step.Tool, err), err)
			}
		}
		if !mcpRemoteIsMutating(step.Tool, stepArgs) {
			continue
		}
		if mcpJSONContainsDollarRef(step.Arguments) {
			return remoteGuardFailClosed(host, mcpProgramChainCommand, fmt.Sprintf("step %d (%s) uses dynamic $ref in mutating tool while readOnly folders are configured", i+1, step.Tool), nil)
		}
		if err := mcpRunRemoteReadOnlyGuard(ctx, host, pool, step.Tool, stepArgs); err != nil {
			return err
		}
	}
	return nil
}

func mcpProgramRemoteHistory(hostName string, req mcpProgramRequest, mode mcpProgramMode, hasStdin, bg bool, secretValues []string, results map[string]interface{}, code int, reason, summary string, started time.Time) {
	verdict := VerdictDone
	switch code {
	case 0:
	case 1:
		verdict = VerdictFailed
	default:
		verdict = VerdictNotProven
	}
	maskedSummary := maskMCPProgramText(summary, secretValues)
	rec := remoteWriteHistoryRecord{
		Host:        strings.TrimSpace(hostName),
		Command:     mcpProgramCommand,
		Target:      maskMCPProgramText(req.Program, secretValues),
		Operation:   mcpProgramToolName,
		FullCommand: "mcp " + mcpProgramLine(req.Program, req.Args, secretValues) + " --host " + strings.TrimSpace(hostName),
		Parameters:  mcpProgramHistoryParams(req, mcpProgramDecision{Mode: mode}, hasStdin, bg, secretValues),
		Results:     maskMCPProgramResults(results, secretValues),
		Summary:     maskedSummary,
		ExitCode:    code,
		Verdict:     string(verdict),
		Reason:      reason,
		ElapsedMs:   max(time.Since(started).Milliseconds(), 0),
		Origin:      "mcp",
		NoHistory:   false, // run_program is always recorded, even with `filedo mcp nohist`
	}
	if code != 0 {
		rec.ErrorMsg = maskedSummary
	}
	if err := recordRemoteWriteHistory(rec); err != nil {
		fmt.Fprintf(os.Stderr, "filedo mcp: the history of a remote program run was not written: %v\n", err)
	}
}

func mcpChainRemoteHistory(hostName string, raw mcpChainCallArgs, mode mcpProgramMode, secretValues []string, results map[string]interface{}, code int, reason, summary string, started time.Time) {
	verdict := VerdictDone
	switch code {
	case 0:
	case 1:
		verdict = VerdictFailed
	default:
		verdict = VerdictNotProven
	}
	params := map[string]interface{}{
		"steps": len(raw.Steps),
	}
	if mode != "" {
		params["mode"] = string(mode)
	}
	if raw.Cwd != "" {
		params["cwd"] = maskMCPProgramText(raw.Cwd, secretValues)
	}
	if raw.Timeout != "" {
		params["timeout"] = raw.Timeout
	}
	var stepSummaries []string
	for _, rs := range raw.Steps {
		id := firstNonEmpty(rs.ID, rs.Name)
		entry := rs.Kind
		if id != "" {
			entry = id + ":" + entry
		}
		if rs.Kind == "filedo" && rs.Tool != "" {
			entry += ":" + rs.Tool
		} else if rs.Kind == "program" && rs.Program != "" {
			entry += ":" + maskMCPProgramText(rs.Program, secretValues)
		}
		stepSummaries = append(stepSummaries, entry)
	}
	if len(stepSummaries) > 0 {
		params["stepPlan"] = stepSummaries
	}
	maskedSummary := maskMCPProgramText(summary, secretValues)
	rec := remoteWriteHistoryRecord{
		Host:        strings.TrimSpace(hostName),
		Command:     mcpProgramChainCommand,
		Target:      fmt.Sprintf("%d steps", len(raw.Steps)),
		Operation:   mcpProgramChainToolName,
		FullCommand: "mcp " + mcpChainLine(nil, raw.Steps, secretValues) + " --host " + strings.TrimSpace(hostName),
		Parameters:  params,
		Results:     maskMCPProgramResults(results, secretValues),
		Summary:     maskedSummary,
		ExitCode:    code,
		Verdict:     string(verdict),
		Reason:      reason,
		ElapsedMs:   max(time.Since(started).Milliseconds(), 0),
		Origin:      "mcp",
		NoHistory:   false, // run_chain is always recorded, even with `filedo mcp nohist`
	}
	if code != 0 {
		rec.ErrorMsg = maskedSummary
	}
	if err := recordRemoteWriteHistory(rec); err != nil {
		fmt.Fprintf(os.Stderr, "filedo mcp: the history of a remote chain run was not written: %v\n", err)
	}
}

func mcpBackgroundRemoteHistory(hostName string, args map[string]json.RawMessage, cancel bool, results map[string]interface{}, code int, reason, summary string, started time.Time) {
	verdict := VerdictDone
	switch code {
	case 0:
	case 1:
		verdict = VerdictFailed
	default:
		verdict = VerdictNotProven
	}
	var id int
	if rawID, ok := args["id"]; ok {
		_ = json.Unmarshal(rawID, &id)
	}
	params := map[string]interface{}{}
	if id > 0 {
		params["id"] = id
	}
	if cancel {
		params["cancel"] = true
	}
	target := mcpBackgroundRunToolName
	if id > 0 {
		target = fmt.Sprintf("run %d", id)
	}
	rec := remoteWriteHistoryRecord{
		Host:        strings.TrimSpace(hostName),
		Command:     mcpBackgroundRunToolName,
		Target:      target,
		Operation:   mcpBackgroundRunToolName,
		FullCommand: fmt.Sprintf("mcp %s --host %s", mcpBackgroundRunToolName, strings.TrimSpace(hostName)),
		Parameters:  params,
		Results:     results,
		Summary:     summary,
		ExitCode:    code,
		Verdict:     string(verdict),
		Reason:      reason,
		ElapsedMs:   max(time.Since(started).Milliseconds(), 0),
		Origin:      "mcp",
		NoHistory:   false,
	}
	if code != 0 {
		rec.ErrorMsg = summary
	}
	if err := recordRemoteWriteHistory(rec); err != nil {
		fmt.Fprintf(os.Stderr, "filedo mcp: the history of a remote background_run call was not written: %v\n", err)
	}
}

func extractRemoteOutcomeMeta(command string, res remoteMCPResult) remoteAnswerMeta {
	var meta remoteAnswerMeta
	if len(res.StructuredContent) > 0 {
		_ = json.Unmarshal(res.StructuredContent, &meta)
	}
	if meta.Command == "" {
		meta.Command = command
	}
	if res.IsError && meta.ExitCode == 0 {
		meta.ExitCode = 2
	}
	if meta.Message == "" && (meta.ExitCode != 0 || len(res.StructuredContent) == 0) {
		meta.Message = remoteContentText(res.Content)
	}
	return meta
}

func stripWritePathsFromChainForwardArgs(arguments map[string]json.RawMessage) (map[string]json.RawMessage, error) {
	forward := make(map[string]json.RawMessage, len(arguments))
	for k, v := range arguments {
		if k == "writePaths" {
			continue
		}
		if k == "steps" {
			var rawSteps []json.RawMessage
			if err := json.Unmarshal(v, &rawSteps); err != nil {
				return nil, fmt.Errorf("%w: steps must be a list of step objects", errMcpUnknownArgument)
			}
			cleanSteps := make([]json.RawMessage, 0, len(rawSteps))
			for _, rs := range rawSteps {
				var obj map[string]json.RawMessage
				if err := json.Unmarshal(rs, &obj); err != nil {
					return nil, err
				}
				if _, has := obj["writePaths"]; has {
					delete(obj, "writePaths")
					b, err := json.Marshal(obj)
					if err != nil {
						return nil, err
					}
					cleanSteps = append(cleanSteps, b)
				} else {
					cleanSteps = append(cleanSteps, slices.Clone(rs))
				}
			}
			b, err := json.Marshal(cleanSteps)
			if err != nil {
				return nil, err
			}
			forward[k] = b
			continue
		}
		forward[k] = slices.Clone(v)
	}
	return forward, nil
}

func validateMCPChainRemoteCwdSyntax(cwd string) error {
	if cwd == "" {
		return nil
	}
	if !utf8.ValidString(cwd) || utf8.RuneCountInString(cwd) > mcpProgramMaxPathChars {
		return mcpProgramRefusal(10, reasonBadArgument, "cwd must be valid UTF-8 of at most %d characters", mcpProgramMaxPathChars)
	}
	if strings.ContainsRune(cwd, 0) {
		return mcpProgramRefusal(10, reasonBadArgument, "cwd contains a NUL byte")
	}
	if strings.ContainsFunc(cwd, unicode.IsControl) {
		return mcpProgramRefusal(10, reasonBadArgument, "cwd contains a control character")
	}
	if !filepathIsAbsWin(cwd) {
		return mcpProgramRefusal(10, reasonBadArgument, "cwd must be an absolute path")
	}
	return nil
}

func (s *mcpServer) callRunProgramRemote(c *mcpCall, hostName string, arguments map[string]json.RawMessage) (map[string]interface{}, error) {
	started := time.Now()
	writePaths, forwardArgs, err := parseMCPWritePaths(arguments)
	if err != nil {
		return nil, err
	}
	req, stdinText, bg, err := parseMCPProgramCallArgs(forwardArgs)
	if err != nil {
		return nil, err
	}
	hasStdin := len(stdinText) > 0
	secretValues := collectBestEffortSecretValues(req.SecretEnv)

	pol := readMCPProgramPolicy()
	if pol.Mode == "" || pol.Mode == mcpProgramModeDisabled {
		refusal := mcpProgramRefusal(12, reasonSwitchOff,
			`MCP program execution is refused: policy mode is disabled (HKLM\%s, value Mode; modes: disabled, approved-list, rules, full-local); only the owner enables it with Administrator rights via scripts/mcp-programs.ps1`,
			mcpProgramKeyPath)
		mcpProgramRemoteHistory(hostName, req, pol.Mode, hasStdin, bg, secretValues, nil, 12, reasonSwitchOff, refusal.Error(), started)
		return mcpBgRefusalResult(mcpProgramCommand, hostName, refusal), nil
	}

	if err := validateMCPWritePaths(writePaths); err != nil {
		mcpProgramRemoteHistory(hostName, req, pol.Mode, hasStdin, bg, secretValues, nil, failureExitCode(err), jsonRefusalReason(err), err.Error(), started)
		return mcpBgRefusalResult(mcpProgramCommand, hostName, err), nil
	}
	if err := validateMCPProgramInputs(req); err != nil {
		mcpProgramRemoteHistory(hostName, req, pol.Mode, hasStdin, bg, secretValues, nil, failureExitCode(err), jsonRefusalReason(err), err.Error(), started)
		return mcpBgRefusalResult(mcpProgramCommand, hostName, err), nil
	}
	if int64(len(stdinText)) > supervise.MaxStdinBytes {
		refusal := mcpProgramRefusal(10, reasonBadArgument, "stdin exceeds maximum size (%d bytes)", supervise.MaxStdinBytes)
		mcpProgramRemoteHistory(hostName, req, pol.Mode, hasStdin, bg, secretValues, nil, 10, reasonBadArgument, refusal.Error(), started)
		return mcpBgRefusalResult(mcpProgramCommand, hostName, refusal), nil
	}
	maxTimeout := pol.MaxTimeout
	if maxTimeout <= 0 {
		maxTimeout = mcpProgramMaxTimeout
	}
	timeout, _, err := resolveMCPProgramTimeout(req.Timeout, req.TimeoutDur, pol.DefaultTimeout, maxTimeout, "timeout")
	if err != nil {
		mcpProgramRemoteHistory(hostName, req, pol.Mode, hasStdin, bg, secretValues, nil, failureExitCode(err), jsonRefusalReason(err), err.Error(), started)
		return mcpBgRefusalResult(mcpProgramCommand, hostName, err), nil
	}
	silenceTimeout, _, err := resolveMCPProgramTimeout(req.SilenceTimeout, req.SilenceDur, pol.DefaultSilenceTimeout, mcpProgramMaxSilenceTimeout, "silenceTimeout")
	if err != nil {
		mcpProgramRemoteHistory(hostName, req, pol.Mode, hasStdin, bg, secretValues, nil, failureExitCode(err), jsonRefusalReason(err), err.Error(), started)
		return mcpBgRefusalResult(mcpProgramCommand, hostName, err), nil
	}
	if silenceTimeout > 0 && timeout > 0 && silenceTimeout > timeout {
		refusal := mcpProgramRefusal(10, reasonBadArgument, "silenceTimeout (%s) must not exceed timeout (%s)", silenceTimeout, timeout)
		mcpProgramRemoteHistory(hostName, req, pol.Mode, hasStdin, bg, secretValues, nil, 10, reasonBadArgument, refusal.Error(), started)
		return mcpBgRefusalResult(mcpProgramCommand, hostName, refusal), nil
	}

	select {
	case s.slots <- struct{}{}:
	case <-c.cancel:
		return nil, nil
	case <-s.remoteDone:
		return mcpFailedCall("the server is stopping"), nil
	}
	defer func() { <-s.slots }()
	if c.isCancelled() {
		return nil, nil
	}

	s.mu.Lock()
	stopping := s.stopping
	s.mu.Unlock()
	if stopping {
		return mcpFailedCall("the server is stopping"), nil
	}

	pool, err := s.getRemotePool()
	if err != nil {
		mcpProgramRemoteHistory(hostName, req, pol.Mode, hasStdin, bg, secretValues, nil, 2, "", err.Error(), started)
		return mcpFailedCall(err.Error()), nil
	}
	host, hostRefusal, hostMsg := resolveRemoteProgramHost(pool, mcpProgramToolName, mcpProgramCommand, hostName, started)
	if hostRefusal != nil {
		mcpProgramRemoteHistory(hostName, req, pol.Mode, hasStdin, bg, secretValues, nil, 10, reasonBadArgument, hostMsg, started)
		return hostRefusal, nil
	}

	ctx, cancel := s.remoteContext(c)
	defer cancel()

	if _, leaseRefusal, leaseMsg := enforceRemoteProgramDeviceLease(ctx, mcpProgramCommand, host, started); leaseRefusal != nil {
		mcpProgramRemoteHistory(host.Name, req, pol.Mode, hasStdin, bg, secretValues, nil, 10, reasonConflict, leaseMsg, started)
		return leaseRefusal, nil
	}

	if gerr := guardRemoteProgramPaths(ctx, host, pool, mcpProgramCommand, req.Cwd, writePaths); gerr != nil {
		if c.isCancelled() || errors.Is(gerr, context.Canceled) {
			return nil, nil
		}
		elapsedMs := max(time.Since(started).Milliseconds(), 0)
		code := failureExitCode(gerr)
		if code == 0 {
			code = 2
		}
		reason := jsonRefusalReason(gerr)
		mcpProgramRemoteHistory(host.Name, req, pol.Mode, hasStdin, bg, secretValues, nil, code, reason, gerr.Error(), started)
		return mcpRemoteReadOnlyRefusalResult(host.Name, mcpProgramCommand, gerr, elapsedMs), nil
	}

	res, err := pool.callTool(ctx, host.Name, mcpProgramToolName, forwardArgs, false)
	if c.isCancelled() || errors.Is(err, context.Canceled) {
		return nil, nil
	}
	if err != nil {
		var re *remoteMCPError
		if errors.As(err, &re) && re.Kind == remoteErrTransportDrop {
			dropAns := remoteUnknownDropMachineAnswer(mcpProgramCommand, host.Name, re)
			dropAns.ElapsedMs = max(time.Since(started).Milliseconds(), 0)
			mcpProgramRemoteHistory(host.Name, req, pol.Mode, hasStdin, bg, secretValues, map[string]interface{}{
				"remoteState": remoteStateUnknown,
				"retried":     false,
			}, dropAns.ExitCode, dropAns.Reason, dropAns.Message, started)
			return mcpAnswerResult(dropAns), nil
		}
		errResult, code, reason, msg := mcpRemotePoolErrorResult(mcpProgramCommand, host.Name, err, started)
		mcpProgramRemoteHistory(host.Name, req, pol.Mode, hasStdin, bg, secretValues, nil, code, reason, msg, started)
		return errResult, nil
	}

	meta := extractRemoteOutcomeMeta(mcpProgramCommand, res)
	mcpProgramRemoteHistory(host.Name, req, pol.Mode, hasStdin, bg, secretValues, meta.Numbers, meta.ExitCode, meta.Reason, meta.Message, started)
	return mcpFormatRemoteResult(res, false), nil
}

func (s *mcpServer) callRunChainRemote(c *mcpCall, hostName string, arguments map[string]json.RawMessage) (map[string]interface{}, error) {
	started := time.Now()
	raw, err := parseMCPChainCallArgs(arguments)
	if err != nil {
		return nil, err
	}
	var allSecretNames []string
	for _, step := range raw.Steps {
		if step.Kind == "program" {
			allSecretNames = append(allSecretNames, step.SecretEnv...)
		}
	}
	secretValues := collectBestEffortSecretValues(allSecretNames)

	pol := readMCPProgramPolicy()
	if pol.Mode == "" || pol.Mode == mcpProgramModeDisabled {
		refusal := mcpProgramRefusal(12, reasonSwitchOff,
			`MCP program execution is refused: policy mode is disabled (HKLM\%s, value Mode; modes: disabled, approved-list, rules, full-local); only the owner enables it with Administrator rights via scripts/mcp-programs.ps1`,
			mcpProgramKeyPath)
		mcpChainRemoteHistory(hostName, raw, pol.Mode, secretValues, map[string]interface{}{"completedSteps": 0, "executedSteps": 0}, 12, reasonSwitchOff, refusal.Error(), started)
		return mcpBgRefusalResult(mcpProgramChainCommand, hostName, refusal), nil
	}

	if len(raw.Steps) == 0 || len(raw.Steps) > mcpChainMaxSteps {
		refusal := mcpProgramRefusal(10, reasonBadArgument, "steps must contain between 1 and %d steps (got %d)", mcpChainMaxSteps, len(raw.Steps))
		mcpChainRemoteHistory(hostName, raw, pol.Mode, secretValues, map[string]interface{}{"completedSteps": 0, "executedSteps": 0}, 10, reasonBadArgument, refusal.Error(), started)
		return mcpBgRefusalResult(mcpProgramChainCommand, hostName, refusal), nil
	}
	if err := validateMCPWritePaths(raw.WritePaths); err != nil {
		mcpChainRemoteHistory(hostName, raw, pol.Mode, secretValues, map[string]interface{}{"completedSteps": 0, "executedSteps": 0}, failureExitCode(err), jsonRefusalReason(err), err.Error(), started)
		return mcpBgRefusalResult(mcpProgramChainCommand, hostName, err), nil
	}
	if err := validateMCPChainRemoteCwdSyntax(raw.Cwd); err != nil {
		mcpChainRemoteHistory(hostName, raw, pol.Mode, secretValues, map[string]interface{}{"completedSteps": 0, "executedSteps": 0}, failureExitCode(err), jsonRefusalReason(err), err.Error(), started)
		return mcpBgRefusalResult(mcpProgramChainCommand, hostName, err), nil
	}
	maxTimeout := pol.MaxTimeout
	if maxTimeout <= 0 {
		maxTimeout = mcpProgramMaxTimeout
	}
	if _, _, err := resolveMCPProgramTimeout(raw.Timeout, 0, 0, maxTimeout, "timeout"); err != nil {
		mcpChainRemoteHistory(hostName, raw, pol.Mode, secretValues, map[string]interface{}{"completedSteps": 0, "executedSteps": 0}, failureExitCode(err), jsonRefusalReason(err), err.Error(), started)
		return mcpBgRefusalResult(mcpProgramChainCommand, hostName, err), nil
	}

	for i, step := range raw.Steps {
		stepNum := i + 1
		id := firstNonEmpty(step.ID, step.Name)
		switch step.Kind {
		case "filedo":
			if len(step.hasProgramFields) > 0 {
				refusal := mcpChainStepRefusal(stepNum, id, 10, reasonBadArgument, fmt.Errorf("filedo step cannot use program field(s): %s", strings.Join(step.hasProgramFields, ", ")))
				mcpChainRemoteHistory(hostName, raw, pol.Mode, secretValues, map[string]interface{}{"failedStep": stepNum}, 10, reasonBadArgument, refusal.Error(), started)
				return mcpBgRefusalResult(mcpProgramChainCommand, hostName, refusal), nil
			}
			if len(step.Arguments) > 0 {
				var stepArgs map[string]json.RawMessage
				if err := json.Unmarshal(step.Arguments, &stepArgs); err != nil {
					refusal := mcpChainStepRefusal(stepNum, id, 10, reasonBadArgument, fmt.Errorf("invalid arguments: %v", err))
					mcpChainRemoteHistory(hostName, raw, pol.Mode, secretValues, map[string]interface{}{"failedStep": stepNum}, 10, reasonBadArgument, refusal.Error(), started)
					return mcpBgRefusalResult(mcpProgramChainCommand, hostName, refusal), nil
				}
				for _, hopKey := range []string{"host", "from-host", "to-host"} {
					if _, hasHop := stepArgs[hopKey]; hasHop {
						refusal := mcpChainStepRefusal(stepNum, id, 10, reasonBadArgument, fmt.Errorf("inner filedo step cannot set %q inside a remote run_chain", hopKey))
						mcpChainRemoteHistory(hostName, raw, pol.Mode, secretValues, map[string]interface{}{"failedStep": stepNum}, 10, reasonBadArgument, refusal.Error(), started)
						return mcpBgRefusalResult(mcpProgramChainCommand, hostName, refusal), nil
					}
				}
			}
		case "program":
			if len(step.hasFileDoFields) > 0 {
				refusal := mcpChainStepRefusal(stepNum, id, 10, reasonBadArgument, fmt.Errorf("program step cannot use filedo field(s): %s", strings.Join(step.hasFileDoFields, ", ")))
				mcpChainRemoteHistory(hostName, raw, pol.Mode, secretValues, map[string]interface{}{"failedStep": stepNum}, 10, reasonBadArgument, refusal.Error(), started)
				return mcpBgRefusalResult(mcpProgramChainCommand, hostName, refusal), nil
			}
			if err := validateMCPWritePaths(step.WritePaths); err != nil {
				refusal := mcpChainStepRefusal(stepNum, id, failureExitCode(err), jsonRefusalReason(err), err)
				mcpChainRemoteHistory(hostName, raw, pol.Mode, secretValues, map[string]interface{}{"failedStep": stepNum}, failureExitCode(refusal), jsonRefusalReason(refusal), refusal.Error(), started)
				return mcpBgRefusalResult(mcpProgramChainCommand, hostName, refusal), nil
			}
			if err := validateMCPChainRemoteCwdSyntax(step.Cwd); err != nil {
				refusal := mcpChainStepRefusal(stepNum, id, failureExitCode(err), jsonRefusalReason(err), err)
				mcpChainRemoteHistory(hostName, raw, pol.Mode, secretValues, map[string]interface{}{"failedStep": stepNum}, failureExitCode(refusal), jsonRefusalReason(refusal), refusal.Error(), started)
				return mcpBgRefusalResult(mcpProgramChainCommand, hostName, refusal), nil
			}
		default:
			refusal := mcpChainStepRefusal(stepNum, id, 10, reasonBadArgument, fmt.Errorf("kind must be \"filedo\" or \"program\", got %q", step.Kind))
			mcpChainRemoteHistory(hostName, raw, pol.Mode, secretValues, map[string]interface{}{"failedStep": stepNum}, 10, reasonBadArgument, refusal.Error(), started)
			return mcpBgRefusalResult(mcpProgramChainCommand, hostName, refusal), nil
		}
	}

	forwardArgs, err := stripWritePathsFromChainForwardArgs(arguments)
	if err != nil {
		return nil, err
	}

	select {
	case s.slots <- struct{}{}:
	case <-c.cancel:
		return nil, nil
	case <-s.remoteDone:
		return mcpFailedCall("the server is stopping"), nil
	}
	defer func() { <-s.slots }()
	if c.isCancelled() {
		return nil, nil
	}

	s.mu.Lock()
	stopping := s.stopping
	s.mu.Unlock()
	if stopping {
		return mcpFailedCall("the server is stopping"), nil
	}

	pool, err := s.getRemotePool()
	if err != nil {
		mcpChainRemoteHistory(hostName, raw, pol.Mode, secretValues, nil, 2, "", err.Error(), started)
		return mcpFailedCall(err.Error()), nil
	}
	host, hostRefusal, hostMsg := resolveRemoteProgramHost(pool, mcpProgramChainToolName, mcpProgramChainCommand, hostName, started)
	if hostRefusal != nil {
		mcpChainRemoteHistory(hostName, raw, pol.Mode, secretValues, nil, 10, reasonBadArgument, hostMsg, started)
		return hostRefusal, nil
	}

	ctx, cancel := s.remoteContext(c)
	defer cancel()

	if _, leaseRefusal, leaseMsg := enforceRemoteProgramDeviceLease(ctx, mcpProgramChainCommand, host, started); leaseRefusal != nil {
		mcpChainRemoteHistory(host.Name, raw, pol.Mode, secretValues, nil, 10, reasonConflict, leaseMsg, started)
		return leaseRefusal, nil
	}

	if gerr := guardRemoteChainPaths(ctx, host, pool, raw); gerr != nil {
		if c.isCancelled() || errors.Is(gerr, context.Canceled) {
			return nil, nil
		}
		elapsedMs := max(time.Since(started).Milliseconds(), 0)
		code := failureExitCode(gerr)
		if code == 0 {
			code = 2
		}
		reason := jsonRefusalReason(gerr)
		mcpChainRemoteHistory(host.Name, raw, pol.Mode, secretValues, nil, code, reason, gerr.Error(), started)
		return mcpRemoteReadOnlyRefusalResult(host.Name, mcpProgramChainCommand, gerr, elapsedMs), nil
	}

	res, err := pool.callTool(ctx, host.Name, mcpProgramChainToolName, forwardArgs, false)
	if c.isCancelled() || errors.Is(err, context.Canceled) {
		return nil, nil
	}
	if err != nil {
		var re *remoteMCPError
		if errors.As(err, &re) && re.Kind == remoteErrTransportDrop {
			dropAns := remoteUnknownDropMachineAnswer(mcpProgramChainCommand, host.Name, re)
			dropAns.ElapsedMs = max(time.Since(started).Milliseconds(), 0)
			mcpChainRemoteHistory(host.Name, raw, pol.Mode, secretValues, map[string]interface{}{
				"remoteState": remoteStateUnknown,
				"retried":     false,
			}, dropAns.ExitCode, dropAns.Reason, dropAns.Message, started)
			return mcpAnswerResult(dropAns), nil
		}
		errResult, code, reason, msg := mcpRemotePoolErrorResult(mcpProgramChainCommand, host.Name, err, started)
		mcpChainRemoteHistory(host.Name, raw, pol.Mode, secretValues, nil, code, reason, msg, started)
		return errResult, nil
	}

	meta := extractRemoteOutcomeMeta(mcpProgramChainCommand, res)
	mcpChainRemoteHistory(host.Name, raw, pol.Mode, secretValues, meta.Numbers, meta.ExitCode, meta.Reason, meta.Message, started)
	return mcpFormatRemoteResult(res, false), nil
}

func (s *mcpServer) callBackgroundRunRemote(c *mcpCall, hostName string, forwardArgs map[string]json.RawMessage, wantCancel, wantAnswerOnce bool) (map[string]interface{}, error) {
	started := time.Now()
	select {
	case s.slots <- struct{}{}:
	case <-c.cancel:
		return nil, nil
	case <-s.remoteDone:
		return mcpFailedCall("the server is stopping"), nil
	}
	defer func() { <-s.slots }()
	if c.isCancelled() {
		return nil, nil
	}

	s.mu.Lock()
	stopping := s.stopping
	s.mu.Unlock()
	if stopping {
		return mcpFailedCall("the server is stopping"), nil
	}

	pool, err := s.getRemotePool()
	if err != nil {
		mcpBackgroundRemoteHistory(hostName, forwardArgs, wantCancel, nil, 2, "", err.Error(), started)
		return mcpFailedCall(err.Error()), nil
	}
	host, hostRefusal, hostMsg := resolveRemoteProgramHost(pool, mcpBackgroundRunToolName, mcpBackgroundRunToolName, hostName, started)
	if hostRefusal != nil {
		mcpBackgroundRemoteHistory(hostName, forwardArgs, wantCancel, nil, 10, reasonBadArgument, hostMsg, started)
		return hostRefusal, nil
	}

	ctx, cancel := s.remoteContext(c)
	defer cancel()

	if _, leaseRefusal, leaseMsg := enforceRemoteProgramDeviceLease(ctx, mcpBackgroundRunToolName, host, started); leaseRefusal != nil {
		mcpBackgroundRemoteHistory(host.Name, forwardArgs, wantCancel, nil, 10, reasonConflict, leaseMsg, started)
		return leaseRefusal, nil
	}

	res, err := pool.callTool(ctx, host.Name, mcpBackgroundRunToolName, forwardArgs, !wantCancel)
	if c.isCancelled() || errors.Is(err, context.Canceled) {
		return nil, nil
	}
	if err != nil {
		var re *remoteMCPError
		if wantCancel && errors.As(err, &re) && re.Kind == remoteErrTransportDrop {
			dropAns := remoteUnknownDropMachineAnswer(mcpBackgroundRunToolName, host.Name, re)
			dropAns.ElapsedMs = max(time.Since(started).Milliseconds(), 0)
			mcpBackgroundRemoteHistory(host.Name, forwardArgs, wantCancel, map[string]interface{}{
				"remoteState": remoteStateUnknown,
				"retried":     false,
			}, dropAns.ExitCode, dropAns.Reason, dropAns.Message, started)
			return mcpAnswerResult(dropAns), nil
		}
		errResult, code, reason, msg := mcpRemotePoolErrorResult(mcpBackgroundRunToolName, host.Name, err, started)
		mcpBackgroundRemoteHistory(host.Name, forwardArgs, wantCancel, nil, code, reason, msg, started)
		return errResult, nil
	}

	if wantCancel {
		meta := extractRemoteOutcomeMeta(mcpBackgroundRunToolName, res)
		mcpBackgroundRemoteHistory(host.Name, forwardArgs, true, meta.Numbers, meta.ExitCode, meta.Reason, meta.Message, started)
	}
	return mcpFormatRemoteResult(res, wantAnswerOnce), nil
}
