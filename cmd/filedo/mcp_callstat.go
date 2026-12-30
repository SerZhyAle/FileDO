//go:build windows

package main

import (
	"encoding/json"
	"slices"
	"strings"
	"time"

	"filedo/callstat"
)

func mcpStringArg(args map[string]json.RawMessage, key string) string {
	raw, ok := args[key]
	if !ok {
		return ""
	}
	var s string
	if json.Unmarshal(raw, &s) != nil {
		return ""
	}
	return strings.TrimSpace(s)
}

func mcpRawAction(t mcpTool, raw json.RawMessage) string {
	if len(raw) == 0 {
		return mcpCallAction(t, nil)
	}
	var args map[string]json.RawMessage
	if json.Unmarshal(raw, &args) != nil {
		return ""
	}
	return mcpCallAction(t, args)
}

// mcpCallAction extracts only an allow-listed canonical action name for call
// statistics (FILEDO-2054). Unknown or malformed actions return "".
func mcpCallAction(t mcpTool, args map[string]json.RawMessage) string {
	if t.group != nil {
		act := mcpStringArg(args, "action")
		if act == "" {
			return ""
		}
		if strings.EqualFold(act, mcpGroupHelpWord) {
			return mcpGroupHelpWord
		}
		if v := t.group.find(act); v != nil {
			return v.name
		}
		return ""
	}
	switch t.name {
	case "power":
		act := mcpStringArg(args, "action")
		if act == "" {
			return ""
		}
		if p, ok := t.params["action"]; ok {
			for _, v := range p.values {
				if strings.EqualFold(act, v) {
					return v
				}
			}
		}
		return ""
	case "devices":
		if _, ok := args["action"]; !ok {
			return "list"
		}
		act := strings.ToLower(mcpStringArg(args, "action"))
		switch act {
		case "list", "claim", "release", "renew", "sweep":
			return act
		}
		return ""
	case "agents":
		act := strings.ToLower(mcpStringArg(args, "action"))
		switch act {
		case "list", "send", "read", "confirm", "ask", "answer", "exchanges":
			return act
		}
		return ""
	case "session":
		act := strings.ToLower(mcpStringArg(args, "action"))
		if slices.Contains(mcpSessionActions, act) {
			return act
		}
		return ""
	case mcpPrivOpsToolName:
		op := strings.ToLower(mcpStringArg(args, "operation"))
		act := strings.ToLower(mcpStringArg(args, "action"))
		switch op {
		case "status", "installer", "elevated_run":
			return op
		case "service":
			if act == "startup" {
				act = "set-startup"
			}
			switch act {
			case "start", "stop", "restart", "set-startup", "restore":
				return "service." + act
			}
			return "service"
		case "env":
			switch act {
			case "set", "remove", "restore":
				return "env." + act
			}
			return "env"
		case "firewall":
			switch act {
			case "add", "remove", "list":
				return "firewall." + act
			}
			return "firewall"
		case "hosts":
			switch act {
			case "set", "remove", "restore":
				return "hosts." + act
			}
			return "hosts"
		case "rollback":
			if act == "" {
				if mcpStringArg(args, "snapshotId") != "" {
					act = "restore"
				} else {
					act = "list"
				}
			}
			switch act {
			case "list", "restore":
				return "rollback." + act
			}
			return "rollback"
		}
		return ""
	case mcpScriptToolName:
		act := mcpStringArg(args, "action")
		if act == "" {
			return ""
		}
		if on, actions := mcpScriptList(); on {
			if _, ok := actions[act]; ok {
				return act
			}
		}
		return ""
	default:
		return ""
	}
}

func (s *mcpServer) recordMCPCallStat(tool, action string, ci *agentMCPClientInfo, inprocLine []string, started time.Time, exit int) {
	var client, clientVer string
	if ci != nil {
		client = ci.Name
		clientVer = ci.Version
	}
	callstat.MCP(callstat.MCPCall{
		Tool:          tool,
		Action:        action,
		Client:        client,
		ClientVersion: clientVer,
		Args:          inprocLine,
		Started:       started,
		Exit:          exit,
	})
}
