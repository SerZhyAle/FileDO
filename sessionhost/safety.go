package sessionhost

import (
	"errors"
	"fmt"
	"os"
	"sort"
	"strconv"
	"strings"
	"time"
)

// RefusalReason classifies why a session start request was refused by safety guards.
type RefusalReason string

const (
	ReasonDisabled       RefusalReason = "disabled"
	ReasonUnknownProfile RefusalReason = "unknown-profile"
	ReasonCustomCommand  RefusalReason = "custom-command"
	ReasonEnvNotAllowed  RefusalReason = "env-not-allowed"
	ReasonEnvInvalid     RefusalReason = "env-invalid"
	ReasonDepthLimit     RefusalReason = "depth-limit"
	ReasonSessionLimit   RefusalReason = "session-limit"
	ReasonUnknownSlot    RefusalReason = "unknown-slot"
	ReasonMemoryFloor    RefusalReason = "memory-floor"
	ReasonInvalidInput   RefusalReason = "invalid-input"
)

// RefusalError represents a policy or safety refusal on a session start request.
// It never embeds caller-supplied secret environment values.
type RefusalError struct {
	Reason  RefusalReason
	Message string
	Cause   error
}

func (e *RefusalError) Error() string {
	return e.Message
}

// Unwrap lets errors.As inspect structured refusal details such as *MemoryFloorError.
func (e *RefusalError) Unwrap() error {
	return e.Cause
}

// IsRefusal reports whether err is (or wraps) a RefusalError.
func IsRefusal(err error) bool {
	var re *RefusalError
	return errors.As(err, &re)
}

// RefusalReasonOf returns the RefusalReason if err wraps a RefusalError, else "".
func RefusalReasonOf(err error) RefusalReason {
	var re *RefusalError
	if errors.As(err, &re) {
		return re.Reason
	}
	return ""
}

func refusef(reason RefusalReason, format string, args ...any) error {
	return &RefusalError{
		Reason:  reason,
		Message: fmt.Sprintf(format, args...),
	}
}

// StartRequest describes a caller request to start a managed session.
// Command, Program, and Args exist strictly so validators can refuse
// caller-supplied command lines explicitly.
type StartRequest struct {
	Profile         string
	Command         string
	Program         string
	Args            []string
	Cwd             string
	Prompt          string
	Title           string
	Model           string
	Env             map[string]string
	Slots           []string
	WaitSeconds     *int
	ParentSessionID string
	ParentDepth     *int
	AgentID         string
	Project         string
	Ticket          string
	// CallerEnv optionally supplies the caller environment slice ("KEY=VALUE")
	// for testing or IPC forwarding. When nil, os.LookupEnv is used.
	CallerEnv []string
}

// Lineage records parent session identity and nesting depth for a new session.
type Lineage struct {
	ParentSessionID string
	Depth           int
}

// ValidatedStart is the sanitized, policy-checked start specification produced
// by ValidateStart. AllowedEnv carries only profile-allowlisted overrides for
// immediate process creation and must never be persisted or returned in metadata.
type ValidatedStart struct {
	Profile         Profile
	Model           string
	Cwd             string
	Title           string
	Prompt          string
	ParentSessionID string
	Depth           int
	Slots           []string
	SlotWait        time.Duration
	AllowedEnv      map[string]string
	AllowedEnvKeys  []string
	AgentID         string
	Project         string
	Ticket          string
}

// ResolveLineage computes the parent session id and nesting depth for a child
// session from FILEDO_SESSION_ID / FILEDO_SESSION_DEPTH (using callerEnv when
// non-nil, otherwise the current process environment) and any explicit request
// fields. It fails closed on malformed or negative depth values and never lets
// an explicit ParentDepth lower an environment-derived depth.
func ResolveLineage(reqParentID string, reqParentDepth *int, callerEnv []string) (Lineage, error) {
	lookup := os.LookupEnv
	if callerEnv != nil {
		envMap := parseEnvMap(callerEnv)
		lookup = func(k string) (string, bool) {
			v, ok := envMap[strings.ToLower(k)]
			return v, ok
		}
	}

	envParentID, _ := lookup(EnvSessionID)
	envParentID = strings.TrimSpace(envParentID)
	if hasControlChar(envParentID) {
		return Lineage{}, refusef(ReasonInvalidInput, "invalid %s: must not contain control characters", EnvSessionID)
	}
	if envParentID != "" {
		if err := ValidateSessionID(envParentID); err != nil {
			return Lineage{}, refusef(ReasonInvalidInput, "invalid %s: %v", EnvSessionID, err)
		}
	}

	parentID := envParentID
	trimmedReqParent := strings.TrimSpace(reqParentID)
	if hasControlChar(trimmedReqParent) {
		return Lineage{}, refusef(ReasonInvalidInput, "invalid parentSessionId: must not contain control characters")
	}
	if trimmedReqParent != "" {
		if err := ValidateSessionID(trimmedReqParent); err != nil {
			return Lineage{}, refusef(ReasonInvalidInput, "invalid parentSessionId: %v", err)
		}
		if parentID == "" {
			parentID = trimmedReqParent
		}
	}

	envDepthRaw, hasEnvDepth := lookup(EnvSessionDepth)
	depth := 0
	if hasEnvDepth && strings.TrimSpace(envDepthRaw) != "" {
		parsed, err := strconv.Atoi(strings.TrimSpace(envDepthRaw))
		if err != nil || parsed < 0 || parsed > MaxAllowedDepth+1000 {
			return Lineage{}, refusef(ReasonDepthLimit, "invalid %s value: must be a non-negative integer", EnvSessionDepth)
		}
		depth = parsed + 1
	} else if envParentID != "" {
		// Parent session id is present without depth; treat caller as depth 0 so
		// the child starts at depth 1.
		depth = 1
	}

	if reqParentDepth != nil {
		if *reqParentDepth < 0 || *reqParentDepth > MaxAllowedDepth+1000 {
			return Lineage{}, refusef(ReasonDepthLimit, "invalid parentDepth value: must be a non-negative integer")
		}
		reqDerived := *reqParentDepth + 1
		if reqDerived > depth {
			depth = reqDerived
		}
	}

	return Lineage{
		ParentSessionID: parentID,
		Depth:           depth,
	}, nil
}

// ValidateStart enforces all session start safety guards against cfg and
// activeSessions. On failure it returns a *RefusalError that never echoes
// environment variable values.
func ValidateStart(cfg Config, req StartRequest, activeSessions int) (ValidatedStart, error) {
	if !cfg.Enabled {
		if cfg.Path != "" {
			return ValidatedStart{}, refusef(ReasonDisabled, "sessions are disabled; set \"sessions.enabled\": true in %s", cfg.Path)
		}
		return ValidatedStart{}, refusef(ReasonDisabled, "sessions are disabled in %s", CLISettingsFileName)
	}

	if strings.TrimSpace(req.Command) != "" || strings.TrimSpace(req.Program) != "" || len(req.Args) > 0 {
		return ValidatedStart{}, refusef(ReasonCustomCommand, "caller-supplied command lines are refused; select a configured profile name")
	}

	if hasControlChar(req.Profile) {
		return ValidatedStart{}, refusef(ReasonUnknownProfile, "profile name must not contain control characters")
	}
	profName := strings.TrimSpace(req.Profile)
	if profName == "" {
		return ValidatedStart{}, refusef(ReasonUnknownProfile, "profile name is required")
	}
	prof, ok := cfg.LookupProfile(profName)
	if !ok {
		configured := cfg.ProfileNames()
		if len(configured) == 0 {
			return ValidatedStart{}, refusef(ReasonUnknownProfile, "unknown session profile %q; no profiles are configured", profName)
		}
		return ValidatedStart{}, refusef(ReasonUnknownProfile, "unknown session profile %q; configured profiles: %s", profName, strings.Join(configured, ", "))
	}

	if activeSessions < 0 {
		return ValidatedStart{}, refusef(ReasonInvalidInput, "active session count must not be negative")
	}
	if activeSessions >= cfg.MaxSessions {
		return ValidatedStart{}, refusef(ReasonSessionLimit, "session limit reached (%d/%d active)", activeSessions, cfg.MaxSessions)
	}

	lineage, err := ResolveLineage(req.ParentSessionID, req.ParentDepth, req.CallerEnv)
	if err != nil {
		return ValidatedStart{}, err
	}
	if lineage.Depth > cfg.MaxDepth {
		return ValidatedStart{}, refusef(ReasonDepthLimit, "session nesting depth %d exceeds maxDepth %d", lineage.Depth, cfg.MaxDepth)
	}

	if hasControlChar(req.Cwd) {
		return ValidatedStart{}, refusef(ReasonInvalidInput, "cwd must not contain control characters")
	}
	if hasControlChar(req.Title) {
		return ValidatedStart{}, refusef(ReasonInvalidInput, "title must not contain control characters")
	}
	if hasControlChar(req.Model) {
		return ValidatedStart{}, refusef(ReasonInvalidInput, "model must not contain control characters")
	}
	if hasControlChar(req.AgentID) {
		return ValidatedStart{}, refusef(ReasonInvalidInput, "agentId must not contain control characters")
	}
	if hasControlChar(req.Project) {
		return ValidatedStart{}, refusef(ReasonInvalidInput, "project must not contain control characters")
	}
	if hasControlChar(req.Ticket) {
		return ValidatedStart{}, refusef(ReasonInvalidInput, "ticket must not contain control characters")
	}
	agentID := strings.TrimSpace(req.AgentID)
	project := strings.TrimSpace(req.Project)
	ticket := strings.TrimSpace(req.Ticket)
	if len(agentID) > 128 {
		return ValidatedStart{}, refusef(ReasonInvalidInput, "agentId must be at most 128 characters")
	}
	if len(project) > 128 {
		return ValidatedStart{}, refusef(ReasonInvalidInput, "project must be at most 128 characters")
	}
	if len(ticket) > 128 {
		return ValidatedStart{}, refusef(ReasonInvalidInput, "ticket must be at most 128 characters")
	}
	if strings.ContainsRune(req.Prompt, 0) {
		return ValidatedStart{}, refusef(ReasonInvalidInput, "prompt must not contain NUL bytes")
	}
	if req.WaitSeconds != nil && *req.WaitSeconds < 0 {
		return ValidatedStart{}, refusef(ReasonInvalidInput, "waitSeconds must not be negative")
	}
	for _, rawSlot := range req.Slots {
		if hasControlChar(rawSlot) {
			return ValidatedStart{}, refusef(ReasonInvalidInput, "slot name must not contain control characters")
		}
		if err := ValidateSlotName(strings.TrimSpace(rawSlot)); err != nil {
			return ValidatedStart{}, refusef(ReasonInvalidInput, "invalid slot name %q: %v", rawSlot, err)
		}
	}
	resolvedSlots, err := cfg.ResolveRequestedSlots(prof, req.Slots)
	if err != nil {
		return ValidatedStart{}, refusef(ReasonUnknownSlot, "%s", err.Error())
	}
	slotWait := cfg.ClampSlotWait(req.WaitSeconds)

	var allowedEnv map[string]string
	var allowedKeys []string
	if len(req.Env) > 0 {
		keys := make([]string, 0, len(req.Env))
		for k := range req.Env {
			keys = append(keys, k)
		}
		sort.Strings(keys)

		allowedEnv = make(map[string]string, len(keys))
		allowedKeys = make([]string, 0, len(keys))
		for _, k := range keys {
			if err := ValidateEnvKey(k); err != nil {
				return ValidatedStart{}, refusef(ReasonEnvInvalid, "invalid environment variable name %q: %v", k, err)
			}
			if isHostOwnedEnvKey(k) {
				return ValidatedStart{}, refusef(ReasonEnvNotAllowed, "environment variable %q is host-owned and cannot be overridden", k)
			}
			if !prof.AllowsEnvKey(k) {
				return ValidatedStart{}, refusef(ReasonEnvNotAllowed, "environment variable %q is not permitted by profile %q envAllow", k, prof.Name)
			}
			val := req.Env[k]
			if hasControlChar(val) {
				return ValidatedStart{}, refusef(ReasonEnvInvalid, "environment variable %q value must not contain control characters", k)
			}
			allowedEnv[k] = val
			allowedKeys = append(allowedKeys, k)
		}
	}

	model := strings.TrimSpace(req.Model)
	if model == "" {
		model = prof.Model
	}
	if agentID == "" && len(allowedEnv) > 0 {
		idEnvKeys := cfg.AgentsIDEnv
		if len(idEnvKeys) == 0 {
			idEnvKeys = []string{DefaultAgentIDEnv}
		}
		for _, k := range idEnvKeys {
			if v, ok := lookupEnvFold(allowedEnv, k); ok {
				if trimmed := strings.TrimSpace(v); trimmed != "" && len(trimmed) <= 128 && !hasControlChar(trimmed) {
					agentID = trimmed
					break
				}
			}
		}
	}
	if project == "" && cfg.AgentsProjectEnv != "" && len(allowedEnv) > 0 {
		if v, ok := lookupEnvFold(allowedEnv, cfg.AgentsProjectEnv); ok {
			if trimmed := strings.TrimSpace(v); trimmed != "" && len(trimmed) <= 128 && !hasControlChar(trimmed) {
				project = trimmed
			}
		}
	}
	if ticket == "" && cfg.AgentsTicketEnv != "" && len(allowedEnv) > 0 {
		if v, ok := lookupEnvFold(allowedEnv, cfg.AgentsTicketEnv); ok {
			if trimmed := strings.TrimSpace(v); trimmed != "" && len(trimmed) <= 128 && !hasControlChar(trimmed) {
				ticket = trimmed
			}
		}
	}

	return ValidatedStart{
		Profile:         prof,
		Model:           model,
		Cwd:             strings.TrimSpace(req.Cwd),
		Title:           strings.TrimSpace(req.Title),
		Prompt:          req.Prompt,
		ParentSessionID: lineage.ParentSessionID,
		Depth:           lineage.Depth,
		Slots:           resolvedSlots,
		SlotWait:        slotWait,
		AllowedEnv:      allowedEnv,
		AllowedEnvKeys:  allowedKeys,
		AgentID:         agentID,
		Project:         project,
		Ticket:          ticket,
	}, nil
}

func lookupEnvFold(env map[string]string, key string) (string, bool) {
	if v, ok := env[key]; ok {
		return v, true
	}
	for k, v := range env {
		if strings.EqualFold(k, key) {
			return v, true
		}
	}
	return "", false
}

// BuildProcessEnv builds the child process environment from baseEnv by removing
// all keys listed in profile.EnvStrip (case-insensitive), removing any existing
// entries for overridden or host-owned lineage keys, appending allowlisted
// overrides in deterministic sorted key order, and injecting FILEDO_SESSION_ID
// and FILEDO_SESSION_DEPTH.
func BuildProcessEnv(baseEnv []string, profile Profile, allowedOverrides map[string]string, sessionID string, depth int) []string {
	overrideFold := make(map[string]struct{}, len(allowedOverrides))
	overrideKeys := make([]string, 0, len(allowedOverrides))
	for k := range allowedOverrides {
		if isHostOwnedEnvKey(k) || !profile.AllowsEnvKey(k) {
			continue
		}
		overrideFold[strings.ToLower(k)] = struct{}{}
		overrideKeys = append(overrideKeys, k)
	}
	sort.Strings(overrideKeys)

	out := make([]string, 0, len(baseEnv)+len(overrideKeys)+2)
	for _, entry := range baseEnv {
		eq := strings.IndexByte(entry, '=')
		if eq <= 0 {
			continue
		}
		key := entry[:eq]
		if isHostOwnedEnvKey(key) || profile.StripsEnvKey(key) {
			continue
		}
		if _, replaced := overrideFold[strings.ToLower(key)]; replaced {
			continue
		}
		out = append(out, entry)
	}
	for _, k := range overrideKeys {
		out = append(out, k+"="+allowedOverrides[k])
	}
	out = append(out, EnvSessionID+"="+sessionID)
	out = append(out, EnvSessionDepth+"="+strconv.Itoa(depth))
	return out
}

func parseEnvMap(env []string) map[string]string {
	m := make(map[string]string, len(env))
	for _, entry := range env {
		eq := strings.IndexByte(entry, '=')
		if eq <= 0 {
			continue
		}
		m[strings.ToLower(entry[:eq])] = entry[eq+1:]
	}
	return m
}
