//go:build windows

package main

import (
	"os"
	"strings"
)

// envNoRecycleName opts a process (such as developer robot passes or CI
// automation) out of sending deleted or overwritten files to the Windows
// Recycle Bin across CLI verbs. Setting it to "0"/"false"/"no"/"off" forces
// Recycle Bin undo back on even inside an agent shell (for tests and proofs).
const envNoRecycleName = "FILEDO_NO_RECYCLE"

// mcpCallChild is true inside a __mcp-spare worker spawned by filedo mcp so
// even a long-lived MCP server started before this build stops sending files
// to the Recycle Bin.
var mcpCallChild bool

// agentEnvVars marks AI coding agent and robot environments that should never
// flood the user's Recycle Bin when running CLI commands without --permanent.
// Do NOT list variables set at Windows User scope on the owner's machine
// (such as SZA_OWN_PROGRAMS_GUARD, SZA_PASS_TEMP, SZA_PQ_LEAN_PLUGINS, or
// SZA_PQ_TRIAL_CONTEXT), because human shells and GUI apps inherit those.
var agentEnvVars = []string{
	"CLAUDECODE",
	"CLAUDE_CODE_ENTRYPOINT",
	"CLAUDE_CODE_SESSION_ID",
	"ANTIGRAVITY_AGENT",
	"ANTIGRAVITY_CONVERSATION_ID",
	"CODEX_SANDBOX",
	"CODEX_CI",
	"CODEX_THREAD_ID",
	"CODEX_MANAGED_BY_NPM",
	"CODEX_INTERNAL_ORIGINATOR_OVERRIDE",
	"CURSOR_AGENT",
	"GEMINI_CLI",
	"COPILOT_CLI",
	"OPENCODE",
	"SZA_AGENT_ID",
	"FMS_AGENT_ID",
	"SZA_PASS_LEASE",
}

// isAgentEnvironment reports whether the current process runs inside a known
// AI agent or developer robot session.
func isAgentEnvironment() bool {
	for _, v := range agentEnvVars {
		if strings.TrimSpace(os.Getenv(v)) != "" {
			return true
		}
	}
	return false
}

// envNoRecycle reports whether permanent (no-Recycle-Bin) mode applies to the
// current command. Precedence:
//  1. --atomic always keeps Recycle Bin rollback (never fails refuseAtomicWithPermanent).
//  2. Explicit FILEDO_NO_RECYCLE always wins ("1/true/yes/on" -> true, "0/false/no/off" -> false).
//  3. __mcp-spare workers (even under a pre-upgrade filedo mcp parent) -> true.
//  4. Explicit --origin owner / FILEDO_ORIGIN=owner -> false.
//  5. --origin agent or a detected AI agent / robot environment -> true.
func envNoRecycle() bool {
	if isAtomicMode() {
		return false
	}
	switch strings.ToLower(strings.TrimSpace(os.Getenv(envNoRecycleName))) {
	case "1", "true", "yes", "on":
		return true
	case "0", "false", "no", "off":
		return false
	}
	if mcpCallChild {
		return true
	}
	if runIdentity.originGiven && runIdentity.origin == "owner" {
		return false
	}
	if runIdentity.origin == "agent" || isAgentEnvironment() {
		return true
	}
	return false
}
