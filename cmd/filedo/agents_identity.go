package main

import (
	"fmt"
	"os"
	"strings"
)

const agentHostWalkMaxDepth = 12

// agentMCPClientInfo carries optional client identity reported by an MCP
// initialize handshake.
type agentMCPClientInfo struct {
	Name    string `json:"name,omitempty"`
	Version string `json:"version,omitempty"`
}

const (
	agentMCPClientNameEnv    = "FILEDO_MCP_CLIENT_NAME"
	agentMCPClientVersionEnv = "FILEDO_MCP_CLIENT_VERSION"
)

func mcpClientInfoFromEnv() *agentMCPClientInfo {
	name := cleanIdentityToken(os.Getenv(agentMCPClientNameEnv))
	ver := cleanIdentityToken(os.Getenv(agentMCPClientVersionEnv))
	if name == "" && ver == "" {
		return nil
	}
	return &agentMCPClientInfo{Name: name, Version: ver}
}

// agentAncestorProcess represents one ancestor process entry inspected during
// caller identity resolution.
type agentAncestorProcess struct {
	PID        uint32
	Name       string
	StartTicks int64
}

// agentIdentityOptions overrides runtime inputs for resolveCallerIdentity.
type agentIdentityOptions struct {
	ExplicitAgentID string
	ExplicitProject string
	ExplicitTicket  string
	ExplicitProgram string
	ExplicitName    string
	ClientInfo      *agentMCPClientInfo
	Getenv          func(string) string
	SelfPID         int
	Ancestors       func() ([]agentAncestorProcess, error)
}

// agentIdentity describes the resolved calling agent.
type agentIdentity struct {
	ID            string `json:"id"`
	Source        string `json:"source"`
	HostWalk      string `json:"hostWalk"`
	Program       string `json:"program"`
	ClientName    string `json:"clientName,omitempty"`
	ClientVersion string `json:"clientVersion,omitempty"`
	Project       string `json:"project,omitempty"`
	Ticket        string `json:"ticket,omitempty"`
	Name          string `json:"name"`
}

var agentHostPassThroughNames = map[string]bool{
	"pwsh":            true,
	"powershell":      true,
	"powershell_ise":  true,
	"cmd":             true,
	"conhost":         true,
	"openconsole":     true,
	"windowsterminal": true,
	"bash":            true,
	"sh":              true,
	"zsh":             true,
	"dash":            true,
	"mintty":          true,
	"git":             true,
	"winpty":          true,
	"wsl":             true,
	"wslhost":         true,
	"busybox":         true,
	"python":          true,
	"python3":         true,
	"py":              true,
	"node":            true,
	"npm":             true,
	"npx":             true,
	"env":             true,
	"sudo":            true,
	"filedo":          true,
}

var agentHostNeverNames = map[string]bool{
	"explorer":         true,
	"services":         true,
	"svchost":          true,
	"wininit":          true,
	"winlogon":         true,
	"csrss":            true,
	"smss":             true,
	"lsass":            true,
	"system":           true,
	"idle":             true,
	"[system process]": true,
	"runtimebroker":    true,
	"dllhost":          true,
	"taskhostw":        true,
	"fontdrvhost":      true,
	"sihost":           true,
}

func normalizeProcessBaseName(name string) string {
	s := strings.TrimSpace(name)
	if idx := strings.LastIndexAny(s, `/\`); idx >= 0 {
		s = s[idx+1:]
	}
	s = strings.ToLower(s)
	s = strings.TrimSuffix(s, ".exe")
	return strings.TrimSpace(s)
}

func sanitizeHostSlug(name string) string {
	base := normalizeProcessBaseName(name)
	var b strings.Builder
	b.Grow(len(base))
	lastDash := true
	for i := 0; i < len(base); i++ {
		c := base[i]
		if (c >= 'a' && c <= 'z') || (c >= '0' && c <= '9') {
			b.WriteByte(c)
			lastDash = false
		} else if !lastDash {
			b.WriteByte('-')
			lastDash = true
		}
	}
	slug := strings.Trim(b.String(), "-")
	if slug == "" {
		return "host"
	}
	return slug
}

func formatAgentHostIdentityID(proc agentAncestorProcess) string {
	return fmt.Sprintf("host-%s-%d-%d", sanitizeHostSlug(proc.Name), proc.PID, proc.StartTicks)
}

func resolveAgentHostWalk(ancestors []agentAncestorProcess) (int, string) {
	lastPassed := -1
	limit := len(ancestors)
	if limit > agentHostWalkMaxDepth {
		limit = agentHostWalkMaxDepth
	}
	for i := 0; i < limit; i++ {
		key := normalizeProcessBaseName(ancestors[i].Name)
		if key == "" {
			continue
		}
		if agentHostNeverNames[key] {
			if lastPassed >= 0 {
				return lastPassed, "adopted-below-" + key
			}
			return -1, "no-host-below-" + key
		}
		if !agentHostPassThroughNames[key] {
			return i, "resolved"
		}
		lastPassed = i
	}
	if len(ancestors) >= agentHostWalkMaxDepth {
		return -1, "no-host-depth"
	}
	return -1, "no-host-trail-lost"
}

func cleanIdentityToken(s string) string {
	if hasControlChar(s) {
		return ""
	}
	return strings.TrimSpace(s)
}

// resolveCallerIdentity resolves the calling agent identity in order:
//  1. Explicit agentId argument (when non-empty and free of control chars).
//  2. First non-empty env var from cfg.IDEnv (default ["FILEDO_AGENT_ID"]).
//  3. Ancestor-process walk (host-<slug>-<pid>-<startTicks>).
//  4. Process-scoped fallback pid-<PID>.
func resolveCallerIdentity(cfg agentsConfig, opts agentIdentityOptions) agentIdentity {
	getenv := opts.Getenv
	if getenv == nil {
		getenv = os.Getenv
	}
	selfPID := opts.SelfPID
	if selfPID <= 0 {
		selfPID = os.Getpid()
	}

	var id, source, hostWalk, hostSlug string

	if explicit := cleanIdentityToken(opts.ExplicitAgentID); explicit != "" {
		id = explicit
		source = "explicit"
		hostWalk = "not-reached"
	}

	if id == "" {
		envList := cfg.IDEnv
		if len(envList) == 0 {
			envList = []string{defaultAgentIDEnv}
		}
		for _, envName := range envList {
			if !isValidAgentEnvVarName(envName) {
				continue
			}
			if val := cleanIdentityToken(getenv(envName)); val != "" {
				id = val
				source = "env:" + envName
				hostWalk = "not-reached"
				break
			}
		}
	}

	if id == "" {
		ancestorFn := opts.Ancestors
		if ancestorFn == nil {
			ancestorFn = func() ([]agentAncestorProcess, error) {
				return defaultAgentAncestors(selfPID)
			}
		}
		ancestors, err := ancestorFn()
		if err != nil {
			hostWalk = "walk-error"
		} else {
			idx, outcome := resolveAgentHostWalk(ancestors)
			hostWalk = outcome
			if idx >= 0 {
				id = formatAgentHostIdentityID(ancestors[idx])
				source = "host-walk"
				hostSlug = sanitizeHostSlug(ancestors[idx].Name)
			}
		}
	}

	if id == "" {
		id = fmt.Sprintf("pid-%d", selfPID)
		source = "pid"
		if hostWalk == "" {
			hostWalk = "no-host-trail-lost"
		}
	}

	var clientName, clientVersion string
	if opts.ClientInfo != nil {
		clientName = cleanIdentityToken(opts.ClientInfo.Name)
		clientVersion = cleanIdentityToken(opts.ClientInfo.Version)
	}

	program := cleanIdentityToken(opts.ExplicitProgram)
	if program == "" {
		program = clientName
	}
	if program == "" && hostSlug != "" {
		program = hostSlug
	}
	if program == "" {
		program = "unknown"
	}

	project := cleanIdentityToken(opts.ExplicitProject)
	if project == "" && isValidAgentEnvVarName(cfg.ProjectEnv) {
		project = cleanIdentityToken(getenv(cfg.ProjectEnv))
	}

	ticket := cleanIdentityToken(opts.ExplicitTicket)
	if ticket == "" && isValidAgentEnvVarName(cfg.TicketEnv) {
		ticket = cleanIdentityToken(getenv(cfg.TicketEnv))
	}

	name := cleanIdentityToken(opts.ExplicitName)
	if name == "" {
		name = id
	}

	return agentIdentity{
		ID:            id,
		Source:        source,
		HostWalk:      hostWalk,
		Program:       program,
		ClientName:    clientName,
		ClientVersion: clientVersion,
		Project:       project,
		Ticket:        ticket,
		Name:          name,
	}
}
