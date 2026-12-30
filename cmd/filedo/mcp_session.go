//go:build windows

package main

import (
	"bytes"
	"encoding/json"
	"errors"
	"fmt"
	"maps"
	"math"
	"os"
	"slices"
	"strconv"
	"strings"
	"unicode/utf8"

	"filedo/sessionhost"
)

// Composite MCP tool `session` (parent FILEDO-1916, ticket FILEDO-1939).
//
// Dispatches to `filedo --json --origin=agent session <action> ...` so MCP and
// CLI share identical schema, safety refusals, secret masking, and exit codes.
// Every call runs as origin=agent so MCP callers can never spoof the owner.

const (
	mcpSessionToolName  = "session"
	mcpSessionMaxSender = 128
)

var mcpSessionActions = []string{"start", "list", "status", "output", "message", "interrupt", "stop", "resources"}

func mcpSessionTool() mcpTool {
	return mcpTool{
		mcpFunc: mcpFunc{
			name:        mcpSessionToolName,
			title:       "Managed sessions",
			description: "Start, list, inspect, read output, message, interrupt, stop managed sessions or query host resources.",
		},
		inputSchema: map[string]interface{}{
			"type": "object",
			"properties": map[string]interface{}{
				"action":      map[string]interface{}{"type": "string", "enum": mcpSessionActions, "description": "Operation."},
				"id":          map[string]interface{}{"type": "string", "description": "Session id."},
				"profile":     map[string]interface{}{"type": "string", "description": "Profile name (start)."},
				"cwd":         map[string]interface{}{"type": "string", "description": "Working folder (start)."},
				"prompt":      map[string]interface{}{"type": "string", "description": "Initial prompt (start)."},
				"title":       map[string]interface{}{"type": "string", "description": "Display title (start)."},
				"model":       map[string]interface{}{"type": "string", "description": "Model override (start)."},
				"env":         map[string]interface{}{"type": "object", "additionalProperties": map[string]interface{}{"type": "string"}, "description": "Extra env map (start)."},
				"slots":       map[string]interface{}{"type": "array", "items": map[string]interface{}{"type": "string"}, "description": "Named slots (start)."},
				"waitSeconds": map[string]interface{}{"type": "integer", "minimum": 0, "maximum": sessionhost.MaxAllowedSlotWaitSeconds, "description": "Slot wait sec (start)."},
				"all":         map[string]interface{}{"type": "boolean", "description": "Include ended (list)."},
				"offset":      map[string]interface{}{"type": "integer", "minimum": 0, "description": "Byte offset (output)."},
				"max-bytes":   map[string]interface{}{"type": "integer", "minimum": 1, "description": "Max bytes (output)."},
				"follow":      map[string]interface{}{"type": "string", "description": "Follow wait, e.g. 5s (output)."},
				"text":        map[string]interface{}{"type": "string", "description": "Message text (message)."},
				"sender":      map[string]interface{}{"type": "string", "description": "Caller id (start, message)."},
				"agent-id":    map[string]interface{}{"type": "string", "description": "Agent id (start)."},
				"project":     map[string]interface{}{"type": "string", "description": "Project key (start)."},
				"ticket":      map[string]interface{}{"type": "string", "description": "Ticket id (start)."},
				"grace":       map[string]interface{}{"type": "string", "description": "Stop grace, e.g. 5s (stop)."},
			},
			"required":             []string{"action"},
			"additionalProperties": false,
		},
	}
}

func mcpSessionTruncateSender(s string) string {
	if len(s) <= mcpSessionMaxSender {
		return s
	}
	b := []byte(s)[:mcpSessionMaxSender]
	for len(b) > 0 && !utf8.Valid(b) {
		b = b[:len(b)-1]
	}
	return strings.TrimSpace(string(b))
}

func mcpSessionSender(explicit string, clientInfo *agentMCPClientInfo) string {
	if strings.TrimSpace(explicit) != "" {
		return explicit
	}
	if sid := cleanIdentityToken(os.Getenv(sessionhost.EnvSessionID)); sid != "" {
		if clientInfo != nil {
			if name := cleanIdentityToken(clientInfo.Name); name != "" {
				return mcpSessionTruncateSender(name + ":" + sid)
			}
		}
		return mcpSessionTruncateSender(sid)
	}
	ident := resolveCallerIdentity(defaultAgentsConfig(""), agentIdentityOptions{ClientInfo: clientInfo})
	if ident.ClientName != "" {
		label := ident.ClientName
		if ident.ClientVersion != "" {
			label += "/" + ident.ClientVersion
		}
		if ident.ID != "" {
			label += " (" + ident.ID + ")"
		}
		if out := mcpSessionTruncateSender(label); out != "" {
			return out
		}
	}
	if ident.ID != "" {
		return mcpSessionTruncateSender(ident.ID)
	}
	return string(sessionhost.SenderRoleAgent)
}

func mcpSessionParseString(a map[string]json.RawMessage, key string) (string, bool, error) {
	raw, ok := a[key]
	if !ok {
		return "", false, nil
	}
	var s string
	if err := json.Unmarshal(raw, &s); err != nil {
		return "", false, fmt.Errorf("%w: %s must be a string", errMcpUnknownArgument, key)
	}
	if strings.ContainsRune(s, 0) {
		return "", false, fmt.Errorf("%s must not contain NUL bytes", key)
	}
	return s, true, nil
}

func mcpSessionParseInt(a map[string]json.RawMessage, key string, minVal, maxVal int64) (int64, bool, error) {
	raw, ok := a[key]
	if !ok {
		return 0, false, nil
	}
	trimmed := bytes.TrimSpace(raw)
	if len(trimmed) == 0 || (trimmed[0] != '-' && (trimmed[0] < '0' || trimmed[0] > '9')) {
		return 0, false, fmt.Errorf("%w: %s must be a whole number", errMcpUnknownArgument, key)
	}
	dec := json.NewDecoder(bytes.NewReader(trimmed))
	dec.UseNumber()
	var num json.Number
	if err := dec.Decode(&num); err != nil {
		return 0, false, fmt.Errorf("%w: %s must be a whole number", errMcpUnknownArgument, key)
	}
	var trailing interface{}
	if dec.Decode(&trailing) == nil {
		return 0, false, fmt.Errorf("%w: %s must be a whole number", errMcpUnknownArgument, key)
	}
	v, err := num.Int64()
	if err != nil {
		return 0, false, fmt.Errorf("%w: %s must be a whole number between %d and %d", errMcpUnknownArgument, key, minVal, maxVal)
	}
	if v < minVal || v > maxVal {
		return 0, false, fmt.Errorf("%w: %s must be between %d and %d", errMcpUnknownArgument, key, minVal, maxVal)
	}
	return v, true, nil
}

func mcpSessionCommandLine(a map[string]json.RawMessage, clientInfo *agentMCPClientInfo) ([]string, error) {
	action, hasAction, err := mcpSessionParseString(a, "action")
	if err != nil {
		return nil, err
	}
	if !hasAction || !slices.Contains(mcpSessionActions, action) {
		return nil, fmt.Errorf("%w: action must be one of %s", errMcpUnknownArgument, strings.Join(mcpSessionActions, ", "))
	}

	line := []string{"session", action}
	switch action {
	case "list", "status", "output", "resources":
		line = append(line, "nohist")
	}

	for _, key := range []string{"profile", "prompt", "title", "model", "follow", "text", "grace", "agent-id", "project", "ticket"} {
		val, ok, perr := mcpSessionParseString(a, key)
		if perr != nil {
			return nil, perr
		}
		if ok {
			line = append(line, "--"+key+"="+val)
		}
	}

	if cwd, ok, perr := mcpSessionParseString(a, "cwd"); perr != nil {
		return nil, perr
	} else if ok {
		abs, aerr := mcpPathArg(cwd)
		if aerr != nil {
			return nil, fmt.Errorf("cwd: %w", aerr)
		}
		line = append(line, "--cwd="+abs)
	}

	if rawEnv, ok := a["env"]; ok {
		var envMap map[string]string
		if uerr := json.Unmarshal(rawEnv, &envMap); uerr != nil || envMap == nil {
			return nil, fmt.Errorf("%w: env must be an object of string values", errMcpUnknownArgument)
		}
		for _, k := range slices.Sorted(maps.Keys(envMap)) {
			v := envMap[k]
			if strings.ContainsRune(k, 0) || strings.ContainsRune(v, 0) {
				return nil, errors.New("env entries must not contain NUL bytes")
			}
			line = append(line, "--env="+k+"="+v)
		}
	}

	if rawSlots, ok := a["slots"]; ok {
		var slots []string
		if uerr := json.Unmarshal(rawSlots, &slots); uerr != nil || slots == nil {
			return nil, fmt.Errorf("%w: slots must be a list of strings", errMcpUnknownArgument)
		}
		for _, slot := range slots {
			if strings.ContainsRune(slot, 0) {
				return nil, errors.New("slots entries must not contain NUL bytes")
			}
			line = append(line, "--slot="+slot)
		}
	}

	if waitSecs, ok, perr := mcpSessionParseInt(a, "waitSeconds", 0, sessionhost.MaxAllowedSlotWaitSeconds); perr != nil {
		return nil, perr
	} else if ok {
		line = append(line, "--wait="+strconv.FormatInt(waitSecs, 10)+"s")
	}

	if all, perr := mcpStrictBool(a, "all"); perr != nil {
		return nil, perr
	} else if all {
		line = append(line, "--all")
	}

	if off, ok, perr := mcpSessionParseInt(a, "offset", 0, math.MaxInt64); perr != nil {
		return nil, perr
	} else if ok {
		line = append(line, "--offset="+strconv.FormatInt(off, 10))
	}

	if maxBytes, ok, perr := mcpSessionParseInt(a, "max-bytes", 1, math.MaxInt32); perr != nil {
		return nil, perr
	} else if ok {
		line = append(line, "--max-bytes="+strconv.FormatInt(maxBytes, 10))
	}

	explicitSender, hasSender, err := mcpSessionParseString(a, "sender")
	if err != nil {
		return nil, err
	}
	if action == "start" || action == "message" {
		line = append(line, "--sender="+mcpSessionSender(explicitSender, clientInfo))
	} else if hasSender {
		line = append(line, "--sender="+explicitSender)
	}

	id, hasID, err := mcpSessionParseString(a, "id")
	if err != nil {
		return nil, err
	}
	if hasID && id != "" {
		line = append(line, "--", id)
	}

	return line, nil
}

func (s *mcpServer) callSessionTool(c *mcpCall, arguments map[string]json.RawMessage) (map[string]interface{}, error) {
	line, err := mcpSessionCommandLine(arguments, c.clientInfo)
	if errors.Is(err, errMcpUnknownArgument) {
		return nil, err
	}
	if err != nil {
		return mcpFailedCall(err.Error()), nil
	}

	select {
	case s.slots <- struct{}{}:
	case <-c.cancel:
		return nil, nil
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

	words := []string{"--json", "--origin=agent", "--stop-file", c.stopFile}
	if s.noHistory {
		words = append(words, "--no-history")
	}
	if c.eventsFile != "" {
		words = append(words, "--events", c.eventsFile)
	}
	endProgress := s.followProgress(c)
	out, code, err := s.runChild(append(words, line...), c.cancel)
	endProgress()
	if err != nil {
		return mcpFailedCall(fmt.Sprintf("filedo did not run: %v", err)), nil
	}
	answer := bytes.TrimSpace(out)
	if i := bytes.LastIndexByte(answer, '\n'); i >= 0 {
		answer = bytes.TrimSpace(answer[i+1:])
	}
	if !bytes.HasPrefix(answer, []byte("{")) || !json.Valid(answer) {
		return mcpFailedCall(fmt.Sprintf("filedo exited with code %d and gave no JSON answer", code)), nil
	}
	return map[string]interface{}{
		"content":           mcpText(string(answer)),
		"structuredContent": json.RawMessage(answer),
		"isError":           code == 2 || code >= 10 || code < 0,
	}, nil
}
