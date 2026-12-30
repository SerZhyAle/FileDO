//go:build windows

package main

import (
	"encoding/json"
	"errors"
	"fmt"
	"io/fs"
	"os"
	"slices"
	"sort"
	"strings"
	"time"

	"filedo/cmdmask"
	"filedo/supervise"
)

// Local policy-gated MCP tool `run_program` (FILEDO-1967, child 3/6 of FILEDO-1920).
//
// Reads HKLM\Software\FileDO\McpPrograms (FILEDO-1965) before any process starts:
// - Omitted from tools/list while policy mode is disabled.
// - Always recognized in tools/call so disabled calls return switch-off (exit 12).
// - Runs foreground commands with supervise.Run (Job Object, stdin, separate stdout/stderr logs,
//   timeout and silence timeout) and detached runs with supervise.StartDetachedMCP.
// - Always writes start, refusal, and completion verdicts to FileDO history (even with nohist),
//   masking both cmdmask.Mask patterns and every resolved secretEnv value.

const (
	mcpProgramToolName = "run_program"
	mcpProgramCommand  = "run-program"

	reasonWentSilent       = "went-silent"
	reasonDidNotStart      = "did-not-start"
	reasonPermissionDenied = "permission-denied"
)

func mcpProgramTool() mcpTool {
	return mcpTool{
		mcpFunc: mcpFunc{
			name:  mcpProgramToolName,
			title: "Run program",
			description: "Run a local or remote Windows external program under FileDO supervision when enabled by the owner. " +
				"Arguments pass literally (no shell), with optional host, writePaths, stdin, env, secretEnv, timeout, silenceTimeout, and background. " +
				"data.exitCode is the program's exit code; with background: true, stream output or cancel via background_run.",
		},
		inputSchema: map[string]interface{}{
			"type": "object",
			"properties": map[string]interface{}{
				"program":        map[string]interface{}{"type": "string", "description": "Program name or full path."},
				"args":           map[string]interface{}{"type": "array", "items": map[string]interface{}{"type": "string"}, "description": "Arguments passed literally (no shell)."},
				"cwd":            map[string]interface{}{"type": "string", "description": "Working folder (absolute path)."},
				"writePaths":     map[string]interface{}{"type": "array", "items": map[string]interface{}{"type": "string"}, "description": mcpWritePathsDesc},
				"host":           map[string]interface{}{"type": "string", "description": mcpHostParamText},
				"stdin":          map[string]interface{}{"type": "string", "description": "Standard input text (EOF sent after write)."},
				"env":            map[string]interface{}{"type": "object", "additionalProperties": map[string]interface{}{"type": "string"}, "description": "Non-secret environment variables."},
				"secretEnv":      map[string]interface{}{"type": "array", "items": map[string]interface{}{"type": "string"}, "description": "Host env var names to pass through (masked in history)."},
				"timeout":        map[string]interface{}{"type": "string", "description": "Wall-clock timeout (e.g. 30s, 2m)."},
				"silenceTimeout": map[string]interface{}{"type": "string", "description": "Silence timeout (e.g. 15s)."},
				"background":     map[string]interface{}{"type": "boolean", "description": mcpBackgroundParamText},
			},
			"required":             []string{"program"},
			"additionalProperties": false,
		},
	}
}

// mcpListedProgramTools appends run_program and run_chain to tools/list only while policy mode is enabled.
func mcpListedProgramTools(tools []mcpTool) []mcpTool {
	if !mcpProgramEnabled() {
		return tools
	}
	return append(slices.Clone(tools), mcpProgramTool(), mcpProgramChainTool())
}

// mcpCallableProgramTools always includes run_program and run_chain in tools/call so disabled calls return switch-off.
func mcpCallableProgramTools(tools []mcpTool) []mcpTool {
	return append(slices.Clone(tools), mcpProgramTool(), mcpProgramChainTool())
}

func parseMCPProgramCallArgs(arguments map[string]json.RawMessage) (req mcpProgramRequest, stdinText string, bg bool, err error) {
	bg, arguments, err = extractMCPBackground(arguments)
	if err != nil {
		return req, "", false, err
	}
	rawProg, ok := arguments["program"]
	if !ok {
		return req, "", false, fmt.Errorf("%w: program must be a string", errMcpUnknownArgument)
	}
	if err := json.Unmarshal(rawProg, &req.Program); err != nil {
		return req, "", false, fmt.Errorf("%w: program must be a string", errMcpUnknownArgument)
	}
	if raw, ok := arguments["args"]; ok {
		if err := json.Unmarshal(raw, &req.Args); err != nil {
			return req, "", false, fmt.Errorf("%w: args must be a list of strings", errMcpUnknownArgument)
		}
	}
	if raw, ok := arguments["cwd"]; ok {
		if err := json.Unmarshal(raw, &req.Cwd); err != nil {
			return req, "", false, fmt.Errorf("%w: cwd must be a string", errMcpUnknownArgument)
		}
	}
	if raw, ok := arguments["stdin"]; ok {
		if err := json.Unmarshal(raw, &stdinText); err != nil {
			return req, "", false, fmt.Errorf("%w: stdin must be a string", errMcpUnknownArgument)
		}
	}
	if raw, ok := arguments["env"]; ok {
		if err := json.Unmarshal(raw, &req.Env); err != nil {
			return req, "", false, fmt.Errorf("%w: env must be an object mapping strings to strings", errMcpUnknownArgument)
		}
	}
	if raw, ok := arguments["secretEnv"]; ok {
		if err := json.Unmarshal(raw, &req.SecretEnv); err != nil {
			return req, "", false, fmt.Errorf("%w: secretEnv must be a list of variable names", errMcpUnknownArgument)
		}
	}
	if raw, ok := arguments["timeout"]; ok {
		if err := json.Unmarshal(raw, &req.Timeout); err != nil {
			return req, "", false, fmt.Errorf("%w: timeout must be a duration string", errMcpUnknownArgument)
		}
	}
	if raw, ok := arguments["silenceTimeout"]; ok {
		if err := json.Unmarshal(raw, &req.SilenceTimeout); err != nil {
			return req, "", false, fmt.Errorf("%w: silenceTimeout must be a duration string", errMcpUnknownArgument)
		}
	}
	return req, stdinText, bg, nil
}

// maskMCPProgramText masks recognized secret patterns via cmdmask.Mask and replaces every resolved secretEnv value.
func maskMCPProgramText(text string, secretValues []string) string {
	out := cmdmask.Mask(text)
	if len(secretValues) == 0 || out == "" {
		return out
	}
	seen := make(map[string]struct{}, len(secretValues))
	unique := make([]string, 0, len(secretValues))
	for _, v := range secretValues {
		if v == "" {
			continue
		}
		if _, ok := seen[v]; ok {
			continue
		}
		seen[v] = struct{}{}
		unique = append(unique, v)
	}
	sort.Slice(unique, func(i, j int) bool {
		return len(unique[i]) > len(unique[j])
	})
	for _, v := range unique {
		out = strings.ReplaceAll(out, v, "***")
	}
	return out
}

func mcpProgramLine(program string, args []string, secretValues []string) string {
	return maskMCPProgramText(strings.Join(slices.Concat([]string{mcpProgramToolName, program}, args), " "), secretValues)
}

func mcpProgramHistoryParams(req mcpProgramRequest, dec mcpProgramDecision, hasStdin, bg bool, secretValues []string) map[string]interface{} {
	params := make(map[string]interface{})
	if dec.Mode != "" {
		params["mode"] = string(dec.Mode)
	}
	if dec.MatchedRule != "" {
		params["matchedRule"] = dec.MatchedRule
	}
	if req.Cwd != "" {
		params["cwd"] = maskMCPProgramText(req.Cwd, secretValues)
	}
	if bg {
		params["background"] = true
	}
	if dec.Timeout > 0 {
		params["timeout"] = dec.Timeout.String()
	}
	if dec.SilenceTimeout > 0 {
		params["silenceTimeout"] = dec.SilenceTimeout.String()
	}
	if hasStdin {
		params["hasStdin"] = true
	}
	if len(req.Env) > 0 {
		keys := make([]string, 0, len(req.Env))
		for k := range req.Env {
			keys = append(keys, k)
		}
		sort.Strings(keys)
		params["envKeys"] = keys
	}
	if len(req.SecretEnv) > 0 {
		params["secretEnv"] = slices.Clone(req.SecretEnv)
	}
	return params
}

func maskMCPProgramResults(results map[string]interface{}, secretValues []string) map[string]interface{} {
	if len(results) == 0 {
		return nil
	}
	out := make(map[string]interface{}, len(results))
	for k, v := range results {
		if s, ok := v.(string); ok {
			out[k] = maskMCPProgramText(s, secretValues)
		} else {
			out[k] = v
		}
	}
	return out
}

func mcpProgramHistory(req mcpProgramRequest, dec mcpProgramDecision, hasStdin, bg bool, secretValues []string, results map[string]interface{}, code int, reason, summary string, started time.Time) {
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
		Command:     mcpProgramCommand,
		Target:      maskMCPProgramText(req.Program, secretValues),
		Operation:   mcpProgramToolName,
		FullCommand: "mcp " + mcpProgramLine(req.Program, req.Args, secretValues),
		Parameters:  mcpProgramHistoryParams(req, dec, hasStdin, bg, secretValues),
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
		fmt.Fprintf(os.Stderr, "filedo mcp: the history of a program run was not written: %v\n", err)
	}
}

func (s *mcpServer) callRunProgram(c *mcpCall, arguments map[string]json.RawMessage) (map[string]interface{}, error) {
	started := time.Now()
	hostName, remoteArgs, hasHost, err := extractMCPHost(arguments)
	if err != nil {
		return nil, err
	}
	if hasHost {
		return s.callRunProgramRemote(c, hostName, remoteArgs)
	}
	writePaths, localArgs, err := parseMCPWritePaths(arguments)
	if err != nil {
		return nil, err
	}
	req, stdinText, bg, err := parseMCPProgramCallArgs(localArgs)
	if err != nil {
		return nil, err
	}
	hasStdin := len(stdinText) > 0

	dec, err := evaluateMCPProgramRequest(req)
	if err != nil {
		mcpProgramHistory(req, dec, hasStdin, bg, nil, nil, failureExitCode(err), jsonRefusalReason(err), err.Error(), started)
		return mcpBgRefusalResult(mcpProgramCommand, "", err), nil
	}
	if err := validateMCPWritePaths(writePaths); err != nil {
		mcpProgramHistory(req, dec, hasStdin, bg, nil, nil, failureExitCode(err), jsonRefusalReason(err), err.Error(), started)
		return mcpBgRefusalResult(mcpProgramCommand, "", err), nil
	}

	if int64(len(stdinText)) > supervise.MaxStdinBytes {
		refusal := mcpProgramRefusal(10, reasonBadArgument, "stdin exceeds maximum size (%d bytes)", supervise.MaxStdinBytes)
		mcpProgramHistory(req, dec, hasStdin, bg, nil, nil, 10, reasonBadArgument, refusal.Error(), started)
		return mcpBgRefusalResult(mcpProgramCommand, "", refusal), nil
	}

	if dec.Cwd != "" {
		info, serr := os.Stat(dec.Cwd)
		if serr != nil {
			refusal := exitClassf(11, "working folder not found: %s", dec.Cwd)
			mcpProgramHistory(req, dec, hasStdin, bg, nil, nil, 11, "", refusal.Error(), started)
			return mcpBgRefusalResult(mcpProgramCommand, "", refusal), nil
		}
		if !info.IsDir() {
			refusal := mcpProgramRefusal(10, reasonBadArgument, "working folder is not a directory: %s", dec.Cwd)
			mcpProgramHistory(req, dec, hasStdin, bg, nil, nil, 10, reasonBadArgument, refusal.Error(), started)
			return mcpBgRefusalResult(mcpProgramCommand, "", refusal), nil
		}
	}

	var (
		childEnv     []string
		secretValues []string
	)
	if len(dec.Env) > 0 || len(dec.SecretEnv) > 0 {
		childEnv, secretValues, err = supervise.MergeEnv(nil, dec.Env, dec.SecretEnv)
		if err != nil {
			refusal := mcpProgramRefusal(10, reasonBadArgument, "%v", err)
			mcpProgramHistory(req, dec, hasStdin, bg, secretValues, nil, 10, reasonBadArgument, refusal.Error(), started)
			return mcpBgRefusalResult(mcpProgramCommand, "", refusal), nil
		}
	}

	select {
	case s.slots <- struct{}{}:
	case <-c.cancel:
		return nil, nil
	}
	defer func() { <-s.slots }()

	s.mu.Lock()
	stopping := s.stopping
	s.mu.Unlock()
	if stopping {
		return mcpFailedCall("the server is stopping"), nil
	}

	ctx, done := s.remoteContext(c)
	defer done()
	if ctx.Err() != nil {
		return nil, nil
	}

	cfg := supervise.Config{
		Program:        dec.Program,
		Args:           dec.Args,
		Dir:            dec.Cwd,
		Env:            childEnv,
		Timeout:        dec.Timeout,
		SilenceTimeout: dec.SilenceTimeout,
		NoWindow:       true,
		StopGrace:      time.Millisecond,
	}
	if hasStdin {
		cfg.StdinData = []byte(stdinText)
	}

	if bg {
		rec, startErr := supervise.StartDetachedMCP(
			supervise.MCPMeta{Tool: mcpProgramToolName, Command: mcpProgramLine(dec.Program, dec.Args, secretValues)},
			func(int, string) (supervise.Config, []string, error) {
				return cfg, nil, nil
			},
		)
		if startErr != nil {
			msg := fmt.Sprintf("cannot start background run: %v", startErr)
			mcpProgramHistory(req, dec, hasStdin, true, secretValues, map[string]interface{}{"background": true}, 11, reasonDidNotStart, msg, started)
			return mcpBgRefusalResult(mcpProgramCommand, "", &jsonRefusalError{code: 11, reason: reasonDidNotStart, err: errors.New(msg)}), nil
		}
		mcpProgramHistory(req, dec, hasStdin, true, secretValues, map[string]interface{}{"background": true, "run": rec.ID}, 0, "", fmt.Sprintf("started as background run %d", rec.ID), started)
		return mcpBgStatusResult(rec, false, false, false), nil
	}

	cfg.LogPath, err = foregroundLog()
	if err != nil {
		msg := fmt.Sprintf("cannot make a log: %v", err)
		mcpProgramHistory(req, dec, hasStdin, false, secretValues, nil, 11, reasonDidNotStart, msg, started)
		return mcpFailedCall(msg), nil
	}
	cfg.ErrLogPath = strings.TrimSuffix(cfg.LogPath, ".log") + ".err.log"

	res, runErr := supervise.Run(ctx, cfg)
	ans := mcpProgramAnswer(res, runErr, started, dec)
	histResults := map[string]interface{}{"status": string(res.Status)}
	if res.Status == supervise.StatusPassed || res.Status == supervise.StatusFailed {
		histResults["exitCode"] = res.ExitCode
	}
	mcpProgramHistory(req, dec, hasStdin, false, secretValues, histResults, ans.ExitCode, ans.Reason, ans.Message, started)
	if c.isCancelled() {
		return nil, nil
	}
	return mcpAnswerResult(ans), nil
}

// mcpProgramAnswer builds the structured machineAnswer separating FileDO execution verdicts from child exit codes.
func mcpProgramAnswer(res supervise.Result, runErr error, started time.Time, dec mcpProgramDecision) machineAnswer {
	ans := machineAnswer{
		SchemaVersion: SchemaVersion,
		Command:       mcpProgramCommand,
		Status:        "not-proven",
		Verdict:       string(VerdictNotProven),
		ExitCode:      2,
		Reason:        "run-" + string(res.Status),
		ElapsedMs:     res.DurationMs,
		StartedAt:     started.UTC().Format(time.RFC3339Nano),
	}
	switch res.Status {
	case supervise.StatusPassed:
		ans.Status, ans.Verdict, ans.ExitCode, ans.Reason = "done", string(VerdictDone), 0, ""
	case supervise.StatusFailed:
		ans.Status, ans.Verdict, ans.ExitCode, ans.Reason = "defect", string(VerdictFailed), 1, "run-failed"
		ans.Message = fmt.Sprintf("the program ended with exit code %d", res.ExitCode)
	case supervise.StatusTimedOut:
		ans.Reason, ans.Message = reasonTimeout, "the program was stopped at the time limit"
	case supervise.StatusWentSilent:
		ans.Reason, ans.Message = reasonWentSilent, "the program was stopped after printing nothing for the silence limit"
	case supervise.StatusDidNotStart:
		if errors.Is(runErr, fs.ErrPermission) {
			ans.Status, ans.ExitCode, ans.Reason = "refused", 12, reasonPermissionDenied
		} else {
			ans.ExitCode, ans.Reason = 11, reasonDidNotStart
		}
		ans.Message = "the program did not start"
	default:
		ans.Reason, ans.Message = "run-cancelled", "the program was stopped"
	}
	if runErr != nil {
		ans.Message = strings.TrimPrefix(ans.Message+"; "+runErr.Error(), "; ")
	}

	var outChunk, errChunk supervise.OutputChunk
	if res.LogPath != "" {
		if ch, err := supervise.ReadLogChunk(res.LogPath, "stdout", 0, supervise.MaxOutputChunkBytes, false, res.LogTruncated); err == nil {
			outChunk = ch
		}
	}
	if res.ErrLogPath != "" {
		if ch, err := supervise.ReadLogChunk(res.ErrLogPath, "stderr", 0, supervise.MaxOutputChunkBytes, false, res.LogTruncated); err == nil {
			errChunk = ch
		}
	}

	data := map[string]interface{}{
		"output":     outChunk.Chunk,
		"nextOffset": outChunk.NextOffset,
		"sizeBytes":  outChunk.SizeBytes,
		"hasMore":    outChunk.HasMore,
		"eof":        outChunk.EOF,
		"logPath":    res.LogPath,
		"status":     string(res.Status),
		"durationMs": res.DurationMs,
	}
	if res.ErrLogPath != "" {
		data["errLogPath"] = res.ErrLogPath
	}
	if errChunk.SizeBytes > 0 || errChunk.Chunk != "" {
		data["errorOutput"] = errChunk.Chunk
		data["errNextOffset"] = errChunk.NextOffset
		data["errSizeBytes"] = errChunk.SizeBytes
		data["errHasMore"] = errChunk.HasMore
	}
	if outChunk.HasMore || errChunk.HasMore || res.LogTruncated {
		data["outputTruncated"] = true
	}
	if res.Status == supervise.StatusPassed || res.Status == supervise.StatusFailed {
		data["exitCode"] = res.ExitCode
	}
	if dec.Mode != "" {
		data["mode"] = string(dec.Mode)
	}
	if dec.MatchedRule != "" {
		data["matchedRule"] = dec.MatchedRule
	}
	ans.Data = data
	return ans
}
