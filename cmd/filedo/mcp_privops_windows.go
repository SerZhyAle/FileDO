//go:build windows

package main

import (
	"bytes"
	"encoding/json"
	"errors"
	"fmt"
	"slices"
	"strings"
	"time"

	"filedo/privops"
	"filedo/servwire"
)

// Gated MCP tool `privileged` (FILEDO-2021).
//
// - Omitted from tools/list while every privileged category switch for the
//   calling account is OFF so mcpListBytesLimit is unchanged for default users.
// - Always recognized in tools/call so calls while switched off return a clear
//   exit 12 `switch-off` refusal naming the exact controlling owner switch.
// - Accepts strictly typed structured inputs (never shell strings) and routes
//   exclusively through filedoserv over servwire.

const (
	mcpPrivOpsToolName = "privileged"
	mcpPrivOpsCommand  = "priv"
)

var mcpPrivOpsAllowedKeys = map[string]bool{
	"operation":      true,
	"action":         true,
	"name":           true,
	"mode":           true,
	"value":          true,
	"expand":         true,
	"direction":      true,
	"ruleAction":     true,
	"protocol":       true,
	"localPorts":     true,
	"remotePorts":    true,
	"profile":        true,
	"blockId":        true,
	"entries":        true,
	"path":           true,
	"program":        true,
	"args":           true,
	"cwd":            true,
	"sha256":         true,
	"timeoutSeconds": true,
	"snapshotId":     true,
}

func mcpPrivOpsEnabled() bool {
	sid, err := privCallerSIDFn()
	if err != nil {
		return false
	}
	return privPolicySource.ReadUser(sid).AnyEnabled()
}

func mcpPrivOpsTool() mcpTool {
	return mcpTool{
		mcpFunc: mcpFunc{
			name:  mcpPrivOpsToolName,
			title: "Privileged operations",
			description: "Run owner-enabled, audited privileged operations through the FileDO background service " +
				"(status, service, env, firewall, hosts, installer, elevated_run, rollback). " +
				"Uses typed parameters only; never accepts shell command lines. Each category starts switched off.",
		},
		inputSchema: map[string]interface{}{
			"type": "object",
			"properties": map[string]interface{}{
				"operation": map[string]interface{}{
					"type":        "string",
					"enum":        []string{"status", "service", "env", "firewall", "hosts", "installer", "elevated_run", "rollback"},
					"description": "Privileged operation family.",
				},
				"action": map[string]interface{}{
					"type":        "string",
					"description": "Typed action within the operation family (for example start, stop, restart, set-startup, set, remove, add, list, install, run, restore).",
				},
				"name":        map[string]interface{}{"type": "string", "description": "Service name, environment variable name, or firewall rule name."},
				"mode":        map[string]interface{}{"type": "string", "enum": []string{"automatic", "manual", "disabled"}, "description": "Service startup mode for service set-startup."},
				"value":       map[string]interface{}{"type": "string", "description": "Environment variable value for env set."},
				"expand":      map[string]interface{}{"type": "boolean", "description": "Store environment variable as REG_EXPAND_SZ."},
				"direction":   map[string]interface{}{"type": "string", "enum": []string{"in", "out"}, "description": "Firewall rule direction."},
				"ruleAction":  map[string]interface{}{"type": "string", "enum": []string{"allow", "block"}, "description": "Firewall rule action."},
				"protocol":    map[string]interface{}{"type": "string", "enum": []string{"tcp", "udp", "any"}, "description": "Firewall rule protocol."},
				"localPorts":  map[string]interface{}{"type": "string", "description": "Firewall local port list or range."},
				"remotePorts": map[string]interface{}{"type": "string", "description": "Firewall remote port list or range."},
				"profile":     map[string]interface{}{"type": "string", "enum": []string{"domain", "private", "public", "any"}, "description": "Firewall profile."},
				"blockId":     map[string]interface{}{"type": "string", "description": "Managed hosts block identifier."},
				"entries": map[string]interface{}{
					"type": "array",
					"items": map[string]interface{}{
						"type": "object",
						"properties": map[string]interface{}{
							"ip":        map[string]interface{}{"type": "string"},
							"hostnames": map[string]interface{}{"type": "array", "items": map[string]interface{}{"type": "string"}},
						},
						"required":             []string{"ip", "hostnames"},
						"additionalProperties": false,
					},
					"description": "Hosts entries for hosts set.",
				},
				"path":           map[string]interface{}{"type": "string", "description": "Absolute local path to .msi or .exe installer."},
				"program":        map[string]interface{}{"type": "string", "description": "Absolute local executable path for firewall rule or elevated_run."},
				"args":           map[string]interface{}{"type": "array", "items": map[string]interface{}{"type": "string"}, "description": "Literal arguments passed without a shell."},
				"cwd":            map[string]interface{}{"type": "string", "description": "Working folder for elevated_run."},
				"sha256":         map[string]interface{}{"type": "string", "description": "64-hex SHA-256 checksum."},
				"timeoutSeconds": map[string]interface{}{"type": "integer", "minimum": 0, "maximum": privops.MaxElevatedTimeoutSeconds, "description": "Timeout in seconds."},
				"snapshotId":     map[string]interface{}{"type": "string", "description": "Rollback snapshot identifier."},
			},
			"required":             []string{"operation"},
			"additionalProperties": false,
		},
	}
}

// mcpListedPrivOpsTools appends `privileged` to tools/list only while at least
// one privileged category switch is enabled for the calling user.
func mcpListedPrivOpsTools(tools []mcpTool) []mcpTool {
	if !mcpPrivOpsEnabled() {
		return tools
	}
	return append(slices.Clone(tools), mcpPrivOpsTool())
}

// mcpCallablePrivOpsTools always includes `privileged` in tools/call so calls
// while switched off return a clear switch-off refusal (exit 12).
func mcpCallablePrivOpsTools(tools []mcpTool) []mcpTool {
	return append(slices.Clone(tools), mcpPrivOpsTool())
}

func decodePrivStrictString(arguments map[string]json.RawMessage, key string) (string, error) {
	raw, ok := arguments[key]
	if !ok {
		return "", nil
	}
	trimmed := bytes.TrimSpace(raw)
	if len(trimmed) == 0 || bytes.Equal(trimmed, []byte("null")) {
		return "", nil
	}
	var s string
	if err := json.Unmarshal(trimmed, &s); err != nil {
		return "", fmt.Errorf("%w: %s must be a string", errMcpUnknownArgument, key)
	}
	return s, nil
}

func decodePrivStrictBool(arguments map[string]json.RawMessage, key string) (bool, error) {
	raw, ok := arguments[key]
	if !ok {
		return false, nil
	}
	trimmed := bytes.TrimSpace(raw)
	if len(trimmed) == 0 || bytes.Equal(trimmed, []byte("null")) {
		return false, nil
	}
	var b bool
	if err := json.Unmarshal(trimmed, &b); err != nil {
		return false, fmt.Errorf("%w: %s must be a boolean", errMcpUnknownArgument, key)
	}
	return b, nil
}

func decodePrivStrictInt(arguments map[string]json.RawMessage, key string) (int, error) {
	raw, ok := arguments[key]
	if !ok {
		return 0, nil
	}
	trimmed := bytes.TrimSpace(raw)
	if len(trimmed) == 0 || bytes.Equal(trimmed, []byte("null")) {
		return 0, nil
	}
	var n int
	if err := json.Unmarshal(trimmed, &n); err != nil {
		return 0, fmt.Errorf("%w: %s must be an integer", errMcpUnknownArgument, key)
	}
	return n, nil
}

func decodePrivStrictStrings(arguments map[string]json.RawMessage, key string) ([]string, error) {
	raw, ok := arguments[key]
	if !ok {
		return nil, nil
	}
	trimmed := bytes.TrimSpace(raw)
	if len(trimmed) == 0 || bytes.Equal(trimmed, []byte("null")) {
		return nil, nil
	}
	var list []string
	if err := json.Unmarshal(trimmed, &list); err != nil {
		return nil, fmt.Errorf("%w: %s must be a list of strings", errMcpUnknownArgument, key)
	}
	return list, nil
}

func parseMCPPrivOpsRequest(arguments map[string]json.RawMessage) (servwire.Request, string, error) {
	for k := range arguments {
		if !mcpPrivOpsAllowedKeys[k] {
			return servwire.Request{}, "", fmt.Errorf("%w: unknown argument %q", errMcpUnknownArgument, k)
		}
	}
	op, err := decodePrivStrictString(arguments, "operation")
	if err != nil {
		return servwire.Request{}, "", err
	}
	op = strings.ToLower(strings.TrimSpace(op))
	if op == "" {
		return servwire.Request{}, "", fmt.Errorf("%w: operation is required", errMcpUnknownArgument)
	}
	action, err := decodePrivStrictString(arguments, "action")
	if err != nil {
		return servwire.Request{}, "", err
	}
	name, err := decodePrivStrictString(arguments, "name")
	if err != nil {
		return servwire.Request{}, "", err
	}
	mode, err := decodePrivStrictString(arguments, "mode")
	if err != nil {
		return servwire.Request{}, "", err
	}
	value, err := decodePrivStrictString(arguments, "value")
	if err != nil {
		return servwire.Request{}, "", err
	}
	expand, err := decodePrivStrictBool(arguments, "expand")
	if err != nil {
		return servwire.Request{}, "", err
	}
	direction, err := decodePrivStrictString(arguments, "direction")
	if err != nil {
		return servwire.Request{}, "", err
	}
	ruleAction, err := decodePrivStrictString(arguments, "ruleAction")
	if err != nil {
		return servwire.Request{}, "", err
	}
	protocol, err := decodePrivStrictString(arguments, "protocol")
	if err != nil {
		return servwire.Request{}, "", err
	}
	localPorts, err := decodePrivStrictString(arguments, "localPorts")
	if err != nil {
		return servwire.Request{}, "", err
	}
	remotePorts, err := decodePrivStrictString(arguments, "remotePorts")
	if err != nil {
		return servwire.Request{}, "", err
	}
	profile, err := decodePrivStrictString(arguments, "profile")
	if err != nil {
		return servwire.Request{}, "", err
	}
	blockID, err := decodePrivStrictString(arguments, "blockId")
	if err != nil {
		return servwire.Request{}, "", err
	}
	path, err := decodePrivStrictString(arguments, "path")
	if err != nil {
		return servwire.Request{}, "", err
	}
	program, err := decodePrivStrictString(arguments, "program")
	if err != nil {
		return servwire.Request{}, "", err
	}
	args, err := decodePrivStrictStrings(arguments, "args")
	if err != nil {
		return servwire.Request{}, "", err
	}
	cwd, err := decodePrivStrictString(arguments, "cwd")
	if err != nil {
		return servwire.Request{}, "", err
	}
	sha256Hex, err := decodePrivStrictString(arguments, "sha256")
	if err != nil {
		return servwire.Request{}, "", err
	}
	timeoutSeconds, err := decodePrivStrictInt(arguments, "timeoutSeconds")
	if err != nil {
		return servwire.Request{}, "", err
	}
	snapshotID, err := decodePrivStrictString(arguments, "snapshotId")
	if err != nil {
		return servwire.Request{}, "", err
	}
	var entries []privops.HostsEntry
	if raw, ok := arguments["entries"]; ok {
		trimmed := bytes.TrimSpace(raw)
		if len(trimmed) > 0 && !bytes.Equal(trimmed, []byte("null")) {
			dec := json.NewDecoder(bytes.NewReader(trimmed))
			dec.DisallowUnknownFields()
			if err := dec.Decode(&entries); err != nil {
				return servwire.Request{}, "", fmt.Errorf("%w: entries must be a list of {ip, hostnames} objects", errMcpUnknownArgument)
			}
		}
	}

	switch op {
	case "status":
		return servwire.Request{Op: servwire.OpPrivStatus}, "priv status", nil
	case "service":
		act := strings.ToLower(strings.TrimSpace(action))
		if act == "startup" {
			act = "set-startup"
		}
		if act == "" {
			return servwire.Request{}, "", exitClassf(10, "service operation requires action (start, stop, restart, set-startup, restore)")
		}
		return servwire.Request{
			Op: servwire.OpPrivService,
			PrivService: &privops.ServiceRequest{
				Action:     act,
				Name:       name,
				Mode:       mode,
				SnapshotID: snapshotID,
			},
		}, "priv service", nil
	case "env":
		act := strings.ToLower(strings.TrimSpace(action))
		if act == "" {
			return servwire.Request{}, "", exitClassf(10, "env operation requires action (set, remove, restore)")
		}
		return servwire.Request{
			Op: servwire.OpPrivEnv,
			PrivEnv: &privops.EnvRequest{
				Action:     act,
				Name:       name,
				Value:      value,
				Expand:     expand,
				SnapshotID: snapshotID,
			},
		}, "priv env", nil
	case "firewall":
		act := strings.ToLower(strings.TrimSpace(action))
		if act == "" {
			return servwire.Request{}, "", exitClassf(10, "firewall operation requires action (add, remove, list)")
		}
		return servwire.Request{
			Op: servwire.OpPrivFirewall,
			PrivFirewall: &privops.FirewallRequest{
				Action:      act,
				Name:        name,
				Direction:   direction,
				RuleAction:  ruleAction,
				Protocol:    protocol,
				LocalPorts:  localPorts,
				RemotePorts: remotePorts,
				Program:     program,
				Profile:     profile,
			},
		}, "priv firewall", nil
	case "hosts":
		act := strings.ToLower(strings.TrimSpace(action))
		if act == "" {
			return servwire.Request{}, "", exitClassf(10, "hosts operation requires action (set, remove, restore)")
		}
		return servwire.Request{
			Op: servwire.OpPrivHosts,
			PrivHosts: &privops.HostsRequest{
				Action:     act,
				BlockID:    blockID,
				Entries:    entries,
				SnapshotID: snapshotID,
			},
		}, "priv hosts", nil
	case "installer":
		if path == "" || sha256Hex == "" {
			return servwire.Request{}, "", exitClassf(10, "installer operation requires path and sha256")
		}
		return servwire.Request{
			Op: servwire.OpPrivInstaller,
			PrivInstaller: &privops.InstallerRequest{
				Path:           path,
				SHA256:         sha256Hex,
				Args:           args,
				TimeoutSeconds: timeoutSeconds,
			},
		}, "priv installer", nil
	case "elevated_run":
		if program == "" {
			return servwire.Request{}, "", exitClassf(10, "elevated_run operation requires program")
		}
		return servwire.Request{
			Op: servwire.OpPrivElevatedRun,
			PrivElevatedRun: &privops.ElevatedRunRequest{
				Program:        program,
				Args:           args,
				Cwd:            cwd,
				SHA256:         sha256Hex,
				TimeoutSeconds: timeoutSeconds,
			},
		}, "priv run", nil
	case "rollback":
		act := strings.ToLower(strings.TrimSpace(action))
		if act == "" {
			if snapshotID != "" {
				act = "restore"
			} else {
				act = "list"
			}
		}
		return servwire.Request{
			Op: servwire.OpPrivRollback,
			PrivRollback: &privops.RollbackRequest{
				Action:     act,
				SnapshotID: snapshotID,
			},
		}, "priv rollback", nil
	default:
		return servwire.Request{}, "", fmt.Errorf("%w: unsupported operation %q", errMcpUnknownArgument, op)
	}
}

func (s *mcpServer) callPrivileged(c *mcpCall, arguments map[string]json.RawMessage) (map[string]interface{}, error) {
	started := time.Now()
	req, command, err := parseMCPPrivOpsRequest(arguments)
	if errors.Is(err, errMcpUnknownArgument) {
		return nil, err
	}
	if err != nil {
		return mcpBgRefusalResult(mcpPrivOpsCommand, "", err), nil
	}

	select {
	case s.slots <- struct{}{}:
	case <-c.cancel:
		return nil, nil
	}
	defer func() { <-s.slots }()
	ctx, done := s.remoteContext(c)
	defer done()
	if ctx.Err() != nil {
		return nil, nil
	}

	a, callErr := privCallService(ctx, privRequestTimeout(req), req)
	elapsed := max(time.Since(started).Milliseconds(), 0)
	if callErr != nil {
		ref, mapped := privMapServiceError(req, a, callErr)
		code := failureExitCode(mapped)
		reason := jsonRefusalReason(mapped)
		status, normReason := machineStatusAndReason(VerdictNotProven, code, "", reason, false)
		if code == 12 && reason != "" {
			status, normReason = "refused", reason
		}
		ans := machineAnswer{
			SchemaVersion: SchemaVersion,
			Command:       command,
			Status:        status,
			Verdict:       string(VerdictNotProven),
			ExitCode:      code,
			Reason:        normReason,
			Message:       mapped.Error(),
			ElapsedMs:     elapsed,
			StartedAt:     started.UTC().Format(time.RFC3339Nano),
		}
		if ref != nil {
			ans.Data = map[string]interface{}{"privRefusal": privRefusalData(ref)}
		}
		if c.isCancelled() {
			return nil, nil
		}
		return mcpAnswerResult(ans), nil
	}

	data, summary, postErr := formatPrivAnswer(req, a)
	if c.isCancelled() {
		return nil, nil
	}
	ans := machineAnswer{
		SchemaVersion: SchemaVersion,
		Command:       command,
		Status:        "done",
		Verdict:       string(VerdictDone),
		ExitCode:      0,
		Message:       summary,
		ElapsedMs:     elapsed,
		StartedAt:     started.UTC().Format(time.RFC3339Nano),
		Data:          data,
	}
	if postErr != nil {
		if errors.Is(postErr, errDefect) {
			ans.Status = "defect"
			ans.Verdict = string(VerdictFailed)
			ans.ExitCode = 1
			ans.Reason = "defect"
			ans.Message = postErr.Error()
		} else {
			code := failureExitCode(postErr)
			reason := jsonRefusalReason(postErr)
			ans.Status, ans.Reason = machineStatusAndReason(VerdictNotProven, code, "", reason, false)
			ans.Verdict = string(VerdictNotProven)
			ans.ExitCode = code
			ans.Message = postErr.Error()
		}
	}
	return mcpAnswerResult(ans), nil
}
