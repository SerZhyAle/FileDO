//go:build windows

package main

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"strings"
	"time"

	"filedo/supervise"
)

// Background execution dispatch and `background_run` inspection tool
// (FILEDO-1851, slice 3 of FILEDO-1843).
//
// `background: true` on the 9 allow-listed tools validates synchronously via
// preflightBackground (FILEDO-1850) and starts a detached supervisor via
// supervise.StartDetachedMCP (FILEDO-1849). `background_run` inspects, waits
// for, reads the final JSON answer of, or cancels an existing run in the
// supervise store; it never starts arbitrary external commands.

const (
	mcpBackgroundRunToolName = "background_run"
	mcpBackgroundParamText   = "Run detached; return run id."

	mcpBgMaxWait           = 5 * time.Minute
	mcpBgDefaultCancelWait = 15 * time.Second
	mcpBgErrSnippetMax     = 500
)

func mcpBackgroundRunTool() mcpTool {
	return mcpTool{
		mcpFunc: mcpFunc{
			name:        mcpBackgroundRunToolName,
			title:       "Background run",
			description: "Inspect, wait for, read result of, or cancel a background run.",
		},
		inputSchema: map[string]interface{}{
			"type": "object",
			"properties": map[string]interface{}{
				"id":     map[string]interface{}{"type": "integer", "minimum": 1, "description": "Run id."},
				"wait":   map[string]interface{}{"type": "string", "description": "Max wait (up to 5m)."},
				"result": map[string]interface{}{"type": "boolean", "description": "Return final answer."},
				"cancel": map[string]interface{}{"type": "boolean", "description": "Cancel run."},
			},
			"required":             []string{"id"},
			"additionalProperties": false,
		},
	}
}

func (s *mcpServer) startBackground(c *mcpCall, t mcpTool, arguments map[string]json.RawMessage) (map[string]interface{}, error) {
	ctx, cancel := s.remoteContext(c)
	defer cancel()

	plan, refusal, err := s.preflightBackground(ctx, t, arguments)
	if err != nil {
		return nil, err
	}
	if c.isCancelled() || errors.Is(ctx.Err(), context.Canceled) {
		return nil, nil
	}
	if refusal != nil {
		return refusal, nil
	}

	s.mu.Lock()
	stopping := s.stopping
	s.mu.Unlock()
	if stopping {
		return mcpFailedCall("the server is stopping"), nil
	}

	rec, err := supervise.StartDetachedMCP(plan.meta(), plan.setup(s.exe))
	if err != nil {
		return mcpFailedCall(fmt.Sprintf("cannot start background run: %v", err)), nil
	}

	payload := map[string]interface{}{
		"id":        rec.ID,
		"status":    string(rec.Status),
		"tool":      plan.Tool,
		"createdAt": rec.CreatedAt.UTC().Format(time.RFC3339Nano),
		"logPath":   rec.Config.LogPath,
	}
	return mcpBgJSONResult(payload, false, false), nil
}

func (s *mcpServer) callBackgroundRun(c *mcpCall, args map[string]json.RawMessage, wantAnswerOnce bool) (map[string]interface{}, error) {
	id, err := mcpParseRunID(args)
	if err != nil {
		return nil, err
	}
	waitDur, hasWait, err := mcpParseBgWait(args)
	if err != nil {
		return nil, err
	}
	wantResult, err := mcpStrictBool(args, "result")
	if err != nil {
		return nil, err
	}
	wantCancel, err := mcpStrictBool(args, "cancel")
	if err != nil {
		return nil, err
	}

	rec, err := supervise.LoadRun(id)
	if err != nil {
		if errors.Is(err, supervise.ErrUnknownRun) {
			return mcpFailedCall(fmt.Sprintf("unknown background run %d", id)), nil
		}
		return mcpFailedCall(fmt.Sprintf("cannot load background run %d: %v", id, err)), nil
	}

	timedOut := false
	cancelRequested := false
	if wantCancel {
		baseCtx, baseCancel := s.remoteContext(c)
		defer baseCancel()
		timeout := mcpBgDefaultCancelWait
		if hasWait {
			timeout = waitDur
		}
		cancelCtx, cancelTimeout := context.WithTimeout(baseCtx, timeout)
		defer cancelTimeout()

		rec, err = supervise.CancelRun(cancelCtx, id)
		if c.isCancelled() {
			return nil, nil
		}
		if err != nil {
			switch {
			case errors.Is(err, supervise.ErrUnknownRun):
				return mcpFailedCall(fmt.Sprintf("unknown background run %d", id)), nil
			case errors.Is(err, context.DeadlineExceeded):
				cancelRequested = true
				timedOut = true
			case errors.Is(err, context.Canceled):
				return nil, nil
			default:
				return mcpFailedCall(fmt.Sprintf("cannot cancel background run %d: %v", id, err)), nil
			}
		}
		if rec.Status == supervise.StatusCancelled {
			return mcpBgStatusResult(rec, false, false, wantAnswerOnce), nil
		}
		if rec.Status == supervise.StatusRunning {
			return mcpBgStatusResult(rec, timedOut, cancelRequested, wantAnswerOnce), nil
		}
		if !wantResult {
			return mcpBgStatusResult(rec, false, false, wantAnswerOnce), nil
		}
	} else if hasWait && rec.Status == supervise.StatusRunning {
		baseCtx, baseCancel := s.remoteContext(c)
		defer baseCancel()
		waitCtx, cancelWait := context.WithTimeout(baseCtx, waitDur)
		defer cancelWait()

		rec, err = supervise.WaitRun(waitCtx, id)
		if c.isCancelled() {
			return nil, nil
		}
		if err != nil {
			switch {
			case errors.Is(err, supervise.ErrUnknownRun):
				return mcpFailedCall(fmt.Sprintf("unknown background run %d", id)), nil
			case errors.Is(err, context.DeadlineExceeded):
				timedOut = true
			case errors.Is(err, context.Canceled):
				return nil, nil
			default:
				return mcpFailedCall(fmt.Sprintf("cannot wait for background run %d: %v", id, err)), nil
			}
		}
	}

	if rec.Status == supervise.StatusCancelled {
		return mcpBgStatusResult(rec, false, false, wantAnswerOnce), nil
	}
	if wantResult && rec.Status != supervise.StatusRunning {
		if rec.Status == supervise.StatusDidNotStart {
			if rec.Error != "" {
				return mcpFailedCall(fmt.Sprintf("background run %d did not start: %s", rec.ID, rec.Error)), nil
			}
			return mcpFailedCall(fmt.Sprintf("background run %d did not start", rec.ID)), nil
		}
		return mcpBgReadResult(rec, wantAnswerOnce), nil
	}
	return mcpBgStatusResult(rec, timedOut, cancelRequested, wantAnswerOnce), nil
}

func mcpParseRunID(args map[string]json.RawMessage) (int, error) {
	raw, ok := args["id"]
	if !ok {
		return 0, fmt.Errorf("%w: id is required", errMcpUnknownArgument)
	}
	var id int
	if err := json.Unmarshal(raw, &id); err != nil || id <= 0 {
		return 0, fmt.Errorf("%w: id must be a positive integer", errMcpUnknownArgument)
	}
	return id, nil
}

func mcpParseBgWait(args map[string]json.RawMessage) (time.Duration, bool, error) {
	raw, ok := args["wait"]
	if !ok {
		return 0, false, nil
	}
	var s string
	if err := json.Unmarshal(raw, &s); err != nil {
		return 0, false, fmt.Errorf("%w: wait must be a duration string", errMcpUnknownArgument)
	}
	d, err := parseWaitDuration(s)
	if err != nil {
		return 0, false, fmt.Errorf("%w: wait: %v", errMcpUnknownArgument, err)
	}
	if d > mcpBgMaxWait {
		return 0, false, fmt.Errorf("%w: wait must not exceed %s", errMcpUnknownArgument, mcpBgMaxWait)
	}
	return d, true, nil
}

func mcpStrictBool(args map[string]json.RawMessage, key string) (bool, error) {
	raw, ok := args[key]
	if !ok {
		return false, nil
	}
	var v bool
	if err := json.Unmarshal(raw, &v); err != nil {
		return false, fmt.Errorf("%w: %s must be true or false", errMcpUnknownArgument, key)
	}
	return v, nil
}

func mcpBgStatusResult(rec supervise.Record, timedOut, cancelRequested, wantAnswerOnce bool) map[string]interface{} {
	payload := map[string]interface{}{
		"id":        rec.ID,
		"status":    string(rec.Status),
		"createdAt": rec.CreatedAt.UTC().Format(time.RFC3339Nano),
		"logPath":   rec.Config.LogPath,
	}
	if rec.MCP != nil && rec.MCP.Tool != "" {
		payload["tool"] = rec.MCP.Tool
	}
	if !rec.FinishedAt.IsZero() {
		payload["finishedAt"] = rec.FinishedAt.UTC().Format(time.RFC3339Nano)
	}
	if rec.Config.ErrLogPath != "" {
		payload["errLogPath"] = rec.Config.ErrLogPath
	}
	if rec.Result != nil {
		payload["exitCode"] = rec.Result.ExitCode
		payload["durationMs"] = rec.Result.DurationMs
	}
	if rec.Error != "" {
		payload["error"] = rec.Error
	}
	if timedOut {
		payload["timedOut"] = true
	}
	if cancelRequested {
		payload["cancelRequested"] = true
	}
	if rec.Status == supervise.StatusCancelled {
		payload["cancelled"] = true
		payload["message"] = "run was cancelled"
	}
	return mcpBgJSONResult(payload, false, wantAnswerOnce)
}

func mcpBgReadResult(rec supervise.Record, wantAnswerOnce bool) map[string]interface{} {
	if rec.MCP != nil && rec.MCP.Tool == mcpScriptToolName && rec.Result != nil {
		// A script prints what it likes; its answer is built here (FILEDO-1905).
		var runErr error
		if rec.Error != "" {
			runErr = errors.New(rec.Error)
		}
		res := mcpAnswerResult(mcpScriptAnswer(*rec.Result, runErr, rec.CreatedAt))
		if wantAnswerOnce {
			mcpAnswerOnce(res)
		}
		return res
	}
	code := -1
	if rec.Result != nil {
		code = rec.Result.ExitCode
	}
	out, err := os.ReadFile(rec.Config.LogPath)
	if err != nil {
		return mcpFailedCall(mcpBgNoJSONMessage(rec, code, fmt.Sprintf("cannot read log %s: %v", rec.Config.LogPath, err)))
	}
	answer := bytes.TrimSpace(out)
	if i := bytes.LastIndexByte(answer, '\n'); i >= 0 {
		answer = bytes.TrimSpace(answer[i+1:])
	}
	if !bytes.HasPrefix(answer, []byte("{")) || !json.Valid(answer) {
		return mcpFailedCall(mcpBgNoJSONMessage(rec, code, "produced no valid JSON answer"))
	}
	res := map[string]interface{}{
		"content":           mcpText(string(answer)),
		"structuredContent": json.RawMessage(answer),
		"isError":           code == 2 || code >= 10 || code < 0,
	}
	if wantAnswerOnce {
		mcpAnswerOnce(res)
	}
	return res
}

func mcpBgNoJSONMessage(rec supervise.Record, code int, detail string) string {
	var parts []string
	parts = append(parts, fmt.Sprintf("background run %d (%s, exit %d) %s", rec.ID, rec.Status, code, detail))
	if rec.Error != "" {
		parts = append(parts, rec.Error)
	}
	if snippet := mcpBgErrSnippet(rec.Config.ErrLogPath); snippet != "" {
		parts = append(parts, "stderr: "+snippet)
	}
	return strings.Join(parts, "; ")
}

func mcpBgErrSnippet(path string) string {
	if path == "" {
		return ""
	}
	data, err := os.ReadFile(path)
	if err != nil {
		return ""
	}
	s := strings.TrimSpace(string(data))
	if len(s) > mcpBgErrSnippetMax {
		s = s[len(s)-mcpBgErrSnippetMax:]
	}
	return s
}

func mcpBgJSONResult(payload map[string]interface{}, isError, wantAnswerOnce bool) map[string]interface{} {
	var b bytes.Buffer
	enc := json.NewEncoder(&b)
	enc.SetEscapeHTML(false)
	if err := enc.Encode(payload); err != nil {
		return mcpFailedCall(fmt.Sprintf("cannot encode JSON answer: %v", err))
	}
	raw := bytes.TrimSpace(b.Bytes())
	res := map[string]interface{}{
		"content":           mcpText(string(raw)),
		"structuredContent": json.RawMessage(raw),
		"isError":           isError,
	}
	if wantAnswerOnce {
		mcpAnswerOnce(res)
	}
	return res
}
