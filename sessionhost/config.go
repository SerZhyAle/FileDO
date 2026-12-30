// Package sessionhost holds the read-only configuration parser, safety guards,
// session metadata model, secret redaction helpers, and shared-access output
// log store for per-user managed process sessions.
//
// It deliberately provides no API to write or modify cli-settings.json so that
// callers cannot enable the feature or register new command profiles.
package sessionhost

import (
	"bytes"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"sort"
	"strconv"
	"strings"
	"time"
	"unicode"

	"filedo/statedir"
)

const (
	// CLISettingsFileName is the settings file inside the state directory.
	CLISettingsFileName = "cli-settings.json"

	// EnvSessionID holds the parent session identifier inside a managed session.
	EnvSessionID = "FILEDO_SESSION_ID"
	// EnvSessionDepth holds the nesting depth inside a managed session.
	EnvSessionDepth = "FILEDO_SESSION_DEPTH"
	// DefaultAgentIDEnv is the default environment variable name for agent identity.
	DefaultAgentIDEnv = "FILEDO_AGENT_ID"

	// DefaultMaxSessions is the default cap on concurrent active sessions.
	DefaultMaxSessions = 8
	// MaxAllowedSessions is the upper bound accepted for maxSessions.
	MaxAllowedSessions = 64

	// DefaultMaxDepth is the default maximum nesting depth (0 = top-level only).
	DefaultMaxDepth = 2
	// MaxAllowedDepth is the upper bound accepted for maxDepth.
	MaxAllowedDepth = 10

	// DefaultIdleShutdownSeconds is the default idle shutdown timeout.
	DefaultIdleShutdownSeconds = 300
	// MaxAllowedIdleShutdownSeconds is the upper bound accepted for idleShutdownSeconds.
	MaxAllowedIdleShutdownSeconds = 86400

	// DefaultInitTimeoutSeconds is the default per-profile initialization timeout.
	DefaultInitTimeoutSeconds = 30
	// MaxAllowedInitTimeoutSeconds is the upper bound accepted for initTimeoutSeconds.
	MaxAllowedInitTimeoutSeconds = 600

	// MaxAllowedSlotLimit is the upper bound accepted for a named slot limit.
	MaxAllowedSlotLimit = 1024
	// DefaultSlotWaitSeconds is the default wait timeout when a requested slot is full.
	DefaultSlotWaitSeconds = 0
	// DefaultMaxSlotWaitSeconds is the default cap on waiting for a full slot.
	DefaultMaxSlotWaitSeconds = 300
	// MaxAllowedSlotWaitSeconds is the upper bound accepted for slot wait settings.
	MaxAllowedSlotWaitSeconds = 300
)

// Protocol identifies how the host communicates with a session process.
type Protocol string

const (
	// ProtocolClaudeStreamJSON speaks newline-delimited JSON messages over stdio.
	ProtocolClaudeStreamJSON Protocol = "claude-stream-json"
	// ProtocolCodexAppServer speaks JSON-RPC app-server messages over stdio.
	ProtocolCodexAppServer Protocol = "codex-app-server"
	// ProtocolACPStdio speaks agent client protocol JSON-RPC over stdio.
	ProtocolACPStdio Protocol = "acp-stdio"
	// ProtocolRawStdio sends raw lines to stdin and reads raw output from stdout/stderr.
	ProtocolRawStdio Protocol = "raw-stdio"
)

// ValidProtocol reports whether p is one of the supported session protocols.
func ValidProtocol(p Protocol) bool {
	switch p {
	case ProtocolClaudeStreamJSON, ProtocolCodexAppServer, ProtocolACPStdio, ProtocolRawStdio:
		return true
	default:
		return false
	}
}

// Profile describes one user-configured session profile in cli-settings.json.
type Profile struct {
	Name               string   `json:"name"`
	Program            string   `json:"program"`
	Args               []string `json:"args,omitempty"`
	Protocol           Protocol `json:"protocol"`
	Model              string   `json:"model,omitempty"`
	EnvAllow           []string `json:"envAllow,omitempty"`
	EnvStrip           []string `json:"envStrip,omitempty"`
	Slots              []string `json:"slots,omitempty"`
	InitTimeoutSeconds int      `json:"initTimeoutSeconds,omitempty"`
}

// AllowsEnvKey reports whether key is listed in EnvAllow (case-insensitive).
func (p Profile) AllowsEnvKey(key string) bool {
	for _, allowed := range p.EnvAllow {
		if strings.EqualFold(allowed, key) {
			return true
		}
	}
	return false
}

// StripsEnvKey reports whether key is listed in EnvStrip (case-insensitive).
func (p Profile) StripsEnvKey(key string) bool {
	for _, stripped := range p.EnvStrip {
		if strings.EqualFold(stripped, key) {
			return true
		}
	}
	return false
}

// Config holds the validated "sessions" section loaded from cli-settings.json.
// Keys in Profiles are stored in lower-case for case-insensitive lookup.
type Config struct {
	Path                   string
	Present                bool
	Enabled                bool
	MaxSessions            int
	MaxDepth               int
	IdleShutdownSeconds    int
	Slots                  map[string]int
	MinFreeMemoryMB        uint64
	DefaultSlotWaitSeconds int
	MaxSlotWaitSeconds     int
	Profiles               map[string]Profile
	AgentsMessagesDir      string
	AgentsIDEnv            []string
	AgentsProjectEnv       string
	AgentsTicketEnv        string
}

// defaultDisabledConfig returns the safe default configuration with sessions off.
func defaultDisabledConfig(path string) Config {
	return Config{
		Path:                   path,
		Present:                false,
		Enabled:                false,
		MaxSessions:            DefaultMaxSessions,
		MaxDepth:               DefaultMaxDepth,
		IdleShutdownSeconds:    DefaultIdleShutdownSeconds,
		Slots:                  map[string]int{},
		MinFreeMemoryMB:        0,
		DefaultSlotWaitSeconds: DefaultSlotWaitSeconds,
		MaxSlotWaitSeconds:     DefaultMaxSlotWaitSeconds,
		Profiles:               map[string]Profile{},
		AgentsIDEnv:            []string{DefaultAgentIDEnv},
	}
}

// SettingsPath returns the path to cli-settings.json under statedir.Dir().
func SettingsPath() (string, error) {
	root, err := statedir.Dir()
	if err != nil {
		return "", err
	}
	return filepath.Join(root, CLISettingsFileName), nil
}

// LoadConfig reads and validates the optional top-level "sessions" object from
// cli-settings.json inside the state directory (honoring FILEDO_STATE_DIR).
// A missing file or missing/null "sessions" object returns a disabled default
// config with a nil error.
func LoadConfig() (Config, error) {
	path, err := SettingsPath()
	if err != nil {
		return defaultDisabledConfig(""), err
	}
	return LoadConfigFromPath(path)
}

// LoadConfigFromPath reads and validates the optional top-level "sessions"
// object from the given settings file path.
func LoadConfigFromPath(path string) (Config, error) {
	data, err := statedir.ReadFile(path)
	if errors.Is(err, os.ErrNotExist) {
		return defaultDisabledConfig(path), nil
	}
	if err != nil {
		return defaultDisabledConfig(path), fmt.Errorf("cannot read %s: %w", path, err)
	}
	return ParseConfig(data, path)
}

// ParseConfig parses and validates the optional top-level "sessions" object
// from raw cli-settings.json bytes.
func ParseConfig(data []byte, path string) (Config, error) {
	cfg := defaultDisabledConfig(path)
	trimmed := bytes.TrimSpace(bytes.TrimPrefix(data, []byte{0xEF, 0xBB, 0xBF}))
	if len(trimmed) == 0 || trimmed[0] != '{' {
		return cfg, fmt.Errorf("invalid session settings in %s: expected a JSON object", path)
	}
	var root map[string]json.RawMessage
	if err := json.Unmarshal(trimmed, &root); err != nil {
		return cfg, fmt.Errorf("invalid session settings in %s: %w", path, err)
	}
	parseAgentsSectionFailSoft(root, &cfg)
	rawSessions, ok := lookupJSONKeyFold(root, "sessions")
	if !ok {
		return cfg, nil
	}
	rawTrim := bytes.TrimSpace(rawSessions)
	if len(rawTrim) == 0 || bytes.Equal(rawTrim, []byte("null")) {
		return cfg, nil
	}
	if rawTrim[0] != '{' {
		return cfg, fmt.Errorf("invalid \"sessions\" in %s: expected a JSON object", path)
	}

	var fields map[string]json.RawMessage
	if err := json.Unmarshal(rawTrim, &fields); err != nil {
		return cfg, fmt.Errorf("invalid \"sessions\" in %s: %w", path, err)
	}
	for k := range fields {
		if isForbiddenCredentialField(k) {
			return cfg, fmt.Errorf("\"sessions\" in %s must not contain credential field %q", path, k)
		}
	}

	cfg.Present = true

	if rawEnabled, hasEnabled := lookupJSONKeyFold(fields, "enabled"); hasEnabled {
		re := bytes.TrimSpace(rawEnabled)
		if len(re) > 0 && !bytes.Equal(re, []byte("null")) {
			var enabled bool
			if err := json.Unmarshal(re, &enabled); err != nil {
				return defaultDisabledConfig(path), fmt.Errorf("invalid sessions.enabled in %s: expected a boolean", path)
			}
			cfg.Enabled = enabled
		}
	}

	if v, has, err := parseOptionalBoundedInt(fields, "maxSessions", 1, MaxAllowedSessions, path); err != nil {
		return defaultDisabledConfig(path), err
	} else if has {
		cfg.MaxSessions = v
	}

	if v, has, err := parseOptionalBoundedInt(fields, "maxDepth", 0, MaxAllowedDepth, path); err != nil {
		return defaultDisabledConfig(path), err
	} else if has {
		cfg.MaxDepth = v
	}

	if v, has, err := parseOptionalBoundedInt(fields, "idleShutdownSeconds", 0, MaxAllowedIdleShutdownSeconds, path); err != nil {
		return defaultDisabledConfig(path), err
	} else if has {
		cfg.IdleShutdownSeconds = v
	}

	if v, has, err := parseOptionalUint64(fields, "minFreeMemoryMB", path); err != nil {
		return defaultDisabledConfig(path), err
	} else if has {
		cfg.MinFreeMemoryMB = v
	}

	if v, has, err := parseOptionalBoundedInt(fields, "defaultSlotWaitSeconds", 0, MaxAllowedSlotWaitSeconds, path); err != nil {
		return defaultDisabledConfig(path), err
	} else if has {
		cfg.DefaultSlotWaitSeconds = v
	}

	if v, has, err := parseOptionalBoundedInt(fields, "maxSlotWaitSeconds", 0, MaxAllowedSlotWaitSeconds, path); err != nil {
		return defaultDisabledConfig(path), err
	} else if has {
		cfg.MaxSlotWaitSeconds = v
	}

	if cfg.DefaultSlotWaitSeconds > cfg.MaxSlotWaitSeconds {
		return defaultDisabledConfig(path), fmt.Errorf("invalid slot wait bounds in %s: defaultSlotWaitSeconds (%d) must not exceed maxSlotWaitSeconds (%d)",
			path, cfg.DefaultSlotWaitSeconds, cfg.MaxSlotWaitSeconds)
	}

	slotFold := map[string]string{}
	if rawSlots, hasSlots := lookupJSONKeyFold(fields, "slots"); hasSlots {
		rs := bytes.TrimSpace(rawSlots)
		if len(rs) > 0 && !bytes.Equal(rs, []byte("null")) {
			if rs[0] != '{' {
				return defaultDisabledConfig(path), fmt.Errorf("invalid sessions.slots in %s: expected a JSON object", path)
			}
			var slotMap map[string]json.RawMessage
			if err := json.Unmarshal(rs, &slotMap); err != nil {
				return defaultDisabledConfig(path), fmt.Errorf("invalid sessions.slots in %s: %w", path, err)
			}
			keys := make([]string, 0, len(slotMap))
			for k := range slotMap {
				keys = append(keys, k)
			}
			sort.Strings(keys)
			slots := make(map[string]int, len(slotMap))
			for _, rawName := range keys {
				if err := ValidateSlotName(rawName); err != nil {
					return defaultDisabledConfig(path), fmt.Errorf("invalid session slot name %q in %s: %w", rawName, path, err)
				}
				norm := strings.ToLower(rawName)
				if prev, dup := slotFold[norm]; dup {
					return defaultDisabledConfig(path), fmt.Errorf("duplicate session slot name %q in %s (conflicts with %q); slot names must be unique ignoring case", rawName, path, prev)
				}
				limit, err := parseStrictBoundedInt(slotMap[rawName], 1, MaxAllowedSlotLimit, fmt.Sprintf("sessions.slots[%q] in %s", rawName, path))
				if err != nil {
					return defaultDisabledConfig(path), err
				}
				slotFold[norm] = rawName
				slots[rawName] = limit
			}
			cfg.Slots = slots
		}
	}

	if rawProfiles, hasProfiles := lookupJSONKeyFold(fields, "profiles"); hasProfiles {
		rp := bytes.TrimSpace(rawProfiles)
		if len(rp) > 0 && !bytes.Equal(rp, []byte("null")) {
			if rp[0] != '{' {
				return defaultDisabledConfig(path), fmt.Errorf("invalid sessions.profiles in %s: expected a JSON object", path)
			}
			var profMap map[string]json.RawMessage
			if err := json.Unmarshal(rp, &profMap); err != nil {
				return defaultDisabledConfig(path), fmt.Errorf("invalid sessions.profiles in %s: %w", path, err)
			}
			keys := make([]string, 0, len(profMap))
			for k := range profMap {
				keys = append(keys, k)
			}
			sort.Strings(keys)
			profiles := make(map[string]Profile, len(profMap))
			seen := make(map[string]string, len(profMap))
			for _, rawName := range keys {
				prof, err := parseProfileEntry(rawName, profMap[rawName], slotFold, path)
				if err != nil {
					return defaultDisabledConfig(path), err
				}
				norm := strings.ToLower(prof.Name)
				if prev, dup := seen[norm]; dup {
					return defaultDisabledConfig(path), fmt.Errorf("duplicate session profile name %q in %s (conflicts with %q); profile names must be unique ignoring case", prof.Name, path, prev)
				}
				seen[norm] = prof.Name
				profiles[norm] = prof
			}
			cfg.Profiles = profiles
		}
	}

	return cfg, nil
}

// LookupSlot looks up a configured named slot ignoring case, returning the
// canonical configured slot name and its limit.
func (c Config) LookupSlot(name string) (canonical string, limit int, ok bool) {
	want := strings.ToLower(strings.TrimSpace(name))
	if want == "" || len(c.Slots) == 0 {
		return "", 0, false
	}
	if lim, exact := c.Slots[name]; exact {
		return name, lim, true
	}
	for k, v := range c.Slots {
		if strings.ToLower(k) == want {
			return k, v, true
		}
	}
	return "", 0, false
}

// SlotNames returns the configured slot names sorted ascending.
func (c Config) SlotNames() []string {
	if len(c.Slots) == 0 {
		return nil
	}
	names := make([]string, 0, len(c.Slots))
	for k := range c.Slots {
		names = append(names, k)
	}
	sort.Strings(names)
	return names
}

// ResolveRequestedSlots unions profile default slots and caller-supplied extra
// slots, validates every name against configured sessions.slots (ignoring case),
// deduplicates, and returns sorted canonical slot names.
func (c Config) ResolveRequestedSlots(profile Profile, extra []string) ([]string, error) {
	if len(profile.Slots) == 0 && len(extra) == 0 {
		return nil, nil
	}
	seen := make(map[string]struct{}, len(profile.Slots)+len(extra))
	out := make([]string, 0, len(profile.Slots)+len(extra))
	add := func(name string) error {
		trimmed := strings.TrimSpace(name)
		if err := ValidateSlotName(trimmed); err != nil {
			return fmt.Errorf("invalid slot name %q: %w", name, err)
		}
		canonical, _, ok := c.LookupSlot(trimmed)
		if !ok {
			configured := c.SlotNames()
			if len(configured) == 0 {
				return fmt.Errorf("unknown slot %q; no slots are configured", trimmed)
			}
			return fmt.Errorf("unknown slot %q; configured slots: %s", trimmed, strings.Join(configured, ", "))
		}
		norm := strings.ToLower(canonical)
		if _, dup := seen[norm]; dup {
			return nil
		}
		seen[norm] = struct{}{}
		out = append(out, canonical)
		return nil
	}
	for _, s := range profile.Slots {
		if err := add(s); err != nil {
			return nil, err
		}
	}
	for _, s := range extra {
		if err := add(s); err != nil {
			return nil, err
		}
	}
	sort.Strings(out)
	return out, nil
}

// ClampSlotWait resolves requestedSeconds (using DefaultSlotWaitSeconds when
// nil) and clamps it to [0, MaxSlotWaitSeconds].
func (c Config) ClampSlotWait(requestedSeconds *int) time.Duration {
	secs := c.DefaultSlotWaitSeconds
	if requestedSeconds != nil {
		secs = *requestedSeconds
	}
	if secs < 0 {
		secs = 0
	}
	maxSecs := c.MaxSlotWaitSeconds
	if maxSecs < 0 {
		maxSecs = 0
	}
	if maxSecs > MaxAllowedSlotWaitSeconds {
		maxSecs = MaxAllowedSlotWaitSeconds
	}
	if secs > maxSecs {
		secs = maxSecs
	}
	return time.Duration(secs) * time.Second
}

// LookupProfile looks up a configured profile by name ignoring case.
func (c Config) LookupProfile(name string) (Profile, bool) {
	want := strings.ToLower(strings.TrimSpace(name))
	if want == "" || len(c.Profiles) == 0 {
		return Profile{}, false
	}
	p, ok := c.Profiles[want]
	return p, ok
}

// ProfileNames returns the configured profile names sorted ascending.
func (c Config) ProfileNames() []string {
	if len(c.Profiles) == 0 {
		return nil
	}
	names := make([]string, 0, len(c.Profiles))
	for _, p := range c.Profiles {
		names = append(names, p.Name)
	}
	sort.Strings(names)
	return names
}

func parseProfileEntry(rawName string, raw json.RawMessage, slotFold map[string]string, path string) (Profile, error) {
	if err := validateProfileName(rawName); err != nil {
		return Profile{}, fmt.Errorf("invalid session profile name %q in %s: %w", rawName, path, err)
	}
	trimmed := bytes.TrimSpace(raw)
	if len(trimmed) == 0 || trimmed[0] != '{' {
		return Profile{}, fmt.Errorf("invalid sessions.profiles[%q] in %s: expected a JSON object", rawName, path)
	}
	var fields map[string]json.RawMessage
	if err := json.Unmarshal(trimmed, &fields); err != nil {
		return Profile{}, fmt.Errorf("invalid sessions.profiles[%q] in %s: %w", rawName, path, err)
	}
	for k := range fields {
		if isForbiddenCredentialField(k) {
			return Profile{}, fmt.Errorf("sessions.profiles[%q] in %s must not contain credential field %q; use envAllow to name variables without storing values", rawName, path, k)
		}
		lk := strings.ToLower(strings.TrimSpace(k))
		if lk == "env" || lk == "environment" {
			return Profile{}, fmt.Errorf("sessions.profiles[%q] in %s must not contain embedded %q values; use envAllow and envStrip instead", rawName, path, k)
		}
	}

	rawProg, hasProg := lookupJSONKeyFold(fields, "program")
	if !hasProg {
		return Profile{}, fmt.Errorf("sessions.profiles[%q] in %s is missing required \"program\" field", rawName, path)
	}
	prog, err := parseJSONStringField(rawProg, fmt.Sprintf("sessions.profiles[%q].program in %s", rawName, path))
	if err != nil {
		return Profile{}, err
	}
	prog = strings.TrimSpace(prog)
	if prog == "" {
		return Profile{}, fmt.Errorf("sessions.profiles[%q].program in %s must not be empty", rawName, path)
	}
	if hasControlChar(prog) {
		return Profile{}, fmt.Errorf("sessions.profiles[%q].program in %s must not contain control characters", rawName, path)
	}

	rawProto, hasProto := lookupJSONKeyFold(fields, "protocol")
	if !hasProto {
		return Profile{}, fmt.Errorf("sessions.profiles[%q] in %s is missing required \"protocol\" field", rawName, path)
	}
	protoStr, err := parseJSONStringField(rawProto, fmt.Sprintf("sessions.profiles[%q].protocol in %s", rawName, path))
	if err != nil {
		return Profile{}, err
	}
	proto := Protocol(strings.ToLower(strings.TrimSpace(protoStr)))
	if !ValidProtocol(proto) {
		return Profile{}, fmt.Errorf("invalid sessions.profiles[%q].protocol %q in %s; expected one of %s, %s, %s, %s",
			rawName, protoStr, path,
			ProtocolClaudeStreamJSON, ProtocolCodexAppServer, ProtocolACPStdio, ProtocolRawStdio)
	}

	var args []string
	if rawArgs, hasArgs := lookupJSONKeyFold(fields, "args"); hasArgs {
		ra := bytes.TrimSpace(rawArgs)
		if len(ra) > 0 && !bytes.Equal(ra, []byte("null")) {
			var list []json.RawMessage
			if err := json.Unmarshal(ra, &list); err != nil {
				return Profile{}, fmt.Errorf("invalid sessions.profiles[%q].args in %s: expected an array of strings", rawName, path)
			}
			args = make([]string, 0, len(list))
			for i, item := range list {
				a, err := parseJSONStringField(item, fmt.Sprintf("sessions.profiles[%q].args[%d] in %s", rawName, i, path))
				if err != nil {
					return Profile{}, err
				}
				if hasControlChar(a) {
					return Profile{}, fmt.Errorf("sessions.profiles[%q].args[%d] in %s must not contain control characters", rawName, i, path)
				}
				args = append(args, a)
			}
		}
	}

	var model string
	if rawModel, hasModel := lookupJSONKeyFold(fields, "model"); hasModel {
		rm := bytes.TrimSpace(rawModel)
		if len(rm) > 0 && !bytes.Equal(rm, []byte("null")) {
			m, err := parseJSONStringField(rm, fmt.Sprintf("sessions.profiles[%q].model in %s", rawName, path))
			if err != nil {
				return Profile{}, err
			}
			if hasControlChar(m) {
				return Profile{}, fmt.Errorf("sessions.profiles[%q].model in %s must not contain control characters", rawName, path)
			}
			model = strings.TrimSpace(m)
		}
	}

	envAllow, err := parseEnvKeyList(fields, "envAllow", rawName, path, true)
	if err != nil {
		return Profile{}, err
	}
	envStrip, err := parseEnvKeyList(fields, "envStrip", rawName, path, false)
	if err != nil {
		return Profile{}, err
	}

	slots, err := parseProfileSlots(fields, rawName, slotFold, path)
	if err != nil {
		return Profile{}, err
	}

	initTimeout := DefaultInitTimeoutSeconds
	if rawTimeout, hasTimeout := lookupJSONKeyFold(fields, "initTimeoutSeconds"); hasTimeout {
		rt := bytes.TrimSpace(rawTimeout)
		if len(rt) > 0 && !bytes.Equal(rt, []byte("null")) {
			var v int
			if err := json.Unmarshal(rt, &v); err != nil {
				return Profile{}, fmt.Errorf("invalid sessions.profiles[%q].initTimeoutSeconds in %s: expected an integer", rawName, path)
			}
			if v != 0 && (v < 1 || v > MaxAllowedInitTimeoutSeconds) {
				return Profile{}, fmt.Errorf("invalid sessions.profiles[%q].initTimeoutSeconds %d in %s: must be 0 (default %d) or between 1 and %d",
					rawName, v, path, DefaultInitTimeoutSeconds, MaxAllowedInitTimeoutSeconds)
			}
			if v > 0 {
				initTimeout = v
			}
		}
	}

	return Profile{
		Name:               rawName,
		Program:            prog,
		Args:               args,
		Protocol:           proto,
		Model:              model,
		EnvAllow:           envAllow,
		EnvStrip:           envStrip,
		Slots:              slots,
		InitTimeoutSeconds: initTimeout,
	}, nil
}

func parseProfileSlots(fields map[string]json.RawMessage, profileName string, slotFold map[string]string, path string) ([]string, error) {
	raw, ok := lookupJSONKeyFold(fields, "slots")
	if !ok {
		return nil, nil
	}
	rt := bytes.TrimSpace(raw)
	if len(rt) == 0 || bytes.Equal(rt, []byte("null")) {
		return nil, nil
	}
	var list []json.RawMessage
	if err := json.Unmarshal(rt, &list); err != nil {
		return nil, fmt.Errorf("invalid sessions.profiles[%q].slots in %s: expected an array of slot names", profileName, path)
	}
	if len(list) == 0 {
		return nil, nil
	}
	out := make([]string, 0, len(list))
	seen := make(map[string]struct{}, len(list))
	for i, item := range list {
		name, err := parseJSONStringField(item, fmt.Sprintf("sessions.profiles[%q].slots[%d] in %s", profileName, i, path))
		if err != nil {
			return nil, err
		}
		trimmed := strings.TrimSpace(name)
		if err := ValidateSlotName(trimmed); err != nil {
			return nil, fmt.Errorf("invalid sessions.profiles[%q].slots[%d] %q in %s: %w", profileName, i, name, path, err)
		}
		canonical, exists := slotFold[strings.ToLower(trimmed)]
		if !exists {
			return nil, fmt.Errorf("sessions.profiles[%q].slots[%d] references unknown slot %q in %s; define it in sessions.slots", profileName, i, trimmed, path)
		}
		norm := strings.ToLower(canonical)
		if _, dup := seen[norm]; dup {
			continue
		}
		seen[norm] = struct{}{}
		out = append(out, canonical)
	}
	sort.Strings(out)
	return out, nil
}

func parseEnvKeyList(fields map[string]json.RawMessage, fieldName, profileName, path string, rejectHostOwned bool) ([]string, error) {
	raw, ok := lookupJSONKeyFold(fields, fieldName)
	if !ok {
		return nil, nil
	}
	rt := bytes.TrimSpace(raw)
	if len(rt) == 0 || bytes.Equal(rt, []byte("null")) {
		return nil, nil
	}
	var list []json.RawMessage
	if err := json.Unmarshal(rt, &list); err != nil {
		return nil, fmt.Errorf("invalid sessions.profiles[%q].%s in %s: expected an array of environment variable names", profileName, fieldName, path)
	}
	if len(list) == 0 {
		return nil, nil
	}
	out := make([]string, 0, len(list))
	seen := make(map[string]struct{}, len(list))
	for i, item := range list {
		key, err := parseJSONStringField(item, fmt.Sprintf("sessions.profiles[%q].%s[%d] in %s", profileName, fieldName, i, path))
		if err != nil {
			return nil, err
		}
		if err := ValidateEnvKey(key); err != nil {
			return nil, fmt.Errorf("invalid sessions.profiles[%q].%s[%d] %q in %s: %w", profileName, fieldName, i, key, path, err)
		}
		if rejectHostOwned && isHostOwnedEnvKey(key) {
			return nil, fmt.Errorf("sessions.profiles[%q].%s[%d] in %s must not list host-owned variable %q", profileName, fieldName, i, path, key)
		}
		fold := strings.ToLower(key)
		if _, dup := seen[fold]; dup {
			continue
		}
		seen[fold] = struct{}{}
		out = append(out, key)
	}
	return out, nil
}

// ValidateEnvKey checks that key is a valid environment variable identifier.
func ValidateEnvKey(key string) error {
	if key == "" {
		return errors.New("must not be empty")
	}
	for i := 0; i < len(key); i++ {
		ch := key[i]
		if i == 0 {
			if !((ch >= 'A' && ch <= 'Z') || (ch >= 'a' && ch <= 'z') || ch == '_') {
				return errors.New("must start with an ASCII letter or underscore")
			}
			continue
		}
		if !((ch >= 'A' && ch <= 'Z') || (ch >= 'a' && ch <= 'z') || (ch >= '0' && ch <= '9') || ch == '_') {
			return errors.New("must contain only ASCII letters, digits, or underscores")
		}
	}
	return nil
}

func isHostOwnedEnvKey(key string) bool {
	return strings.EqualFold(key, EnvSessionID) || strings.EqualFold(key, EnvSessionDepth)
}

// ValidateSlotName checks that name is a safe identifier for a named slot.
func ValidateSlotName(name string) error {
	return validateProfileName(name)
}

func validateProfileName(name string) error {
	if name == "" {
		return errors.New("must not be empty")
	}
	if strings.HasPrefix(name, "-") {
		return errors.New("must not start with '-'")
	}
	if len(name) > 64 {
		return errors.New("must be at most 64 characters")
	}
	for i := 0; i < len(name); i++ {
		ch := name[i]
		if !((ch >= 'A' && ch <= 'Z') || (ch >= 'a' && ch <= 'z') || (ch >= '0' && ch <= '9') || ch == '.' || ch == '_' || ch == '-') {
			return errors.New("must contain only ASCII letters, digits, '.', '_', or '-'")
		}
	}
	return nil
}

func parseOptionalUint64(fields map[string]json.RawMessage, name, path string) (uint64, bool, error) {
	raw, ok := lookupJSONKeyFold(fields, name)
	if !ok {
		return 0, false, nil
	}
	rt := bytes.TrimSpace(raw)
	if len(rt) == 0 || bytes.Equal(rt, []byte("null")) {
		return 0, false, nil
	}
	v, err := strconv.ParseUint(string(rt), 10, 64)
	if err != nil {
		return 0, false, fmt.Errorf("invalid sessions.%s in %s: expected a non-negative integer", name, path)
	}
	return v, true, nil
}

func parseStrictBoundedInt(raw json.RawMessage, minVal, maxVal int, label string) (int, error) {
	rt := bytes.TrimSpace(raw)
	if len(rt) == 0 || bytes.Equal(rt, []byte("null")) {
		return 0, fmt.Errorf("invalid %s: expected an integer between %d and %d", label, minVal, maxVal)
	}
	v, err := strconv.ParseInt(string(rt), 10, 64)
	if err != nil {
		return 0, fmt.Errorf("invalid %s: expected an integer", label)
	}
	if v < int64(minVal) || v > int64(maxVal) {
		return 0, fmt.Errorf("invalid %s (%d): must be between %d and %d", label, v, minVal, maxVal)
	}
	return int(v), nil
}

func parseOptionalBoundedInt(fields map[string]json.RawMessage, name string, minVal, maxVal int, path string) (int, bool, error) {
	raw, ok := lookupJSONKeyFold(fields, name)
	if !ok {
		return 0, false, nil
	}
	rt := bytes.TrimSpace(raw)
	if len(rt) == 0 || bytes.Equal(rt, []byte("null")) {
		return 0, false, nil
	}
	var v int
	if err := json.Unmarshal(rt, &v); err != nil {
		return 0, false, fmt.Errorf("invalid sessions.%s in %s: expected an integer", name, path)
	}
	if v < minVal || v > maxVal {
		return 0, false, fmt.Errorf("invalid sessions.%s %d in %s: must be between %d and %d", name, v, path, minVal, maxVal)
	}
	return v, true, nil
}

func isForbiddenCredentialField(key string) bool {
	norm := strings.ReplaceAll(strings.ToLower(strings.TrimSpace(key)), "-", "_")
	switch norm {
	case "pass", "pwd", "token", "apikey", "api_key", "privatekey", "private_key",
		"auth", "authorization":
		return true
	}
	for _, sub := range []string{"password", "passwd", "passphrase", "secret", "credential"} {
		if strings.Contains(norm, sub) {
			return true
		}
	}
	return false
}

func lookupJSONKeyFold(m map[string]json.RawMessage, target string) (json.RawMessage, bool) {
	if v, ok := m[target]; ok {
		return v, true
	}
	for k, v := range m {
		if strings.EqualFold(k, target) {
			return v, true
		}
	}
	return nil, false
}

func parseJSONStringField(raw json.RawMessage, label string) (string, error) {
	trimmed := bytes.TrimSpace(raw)
	if len(trimmed) == 0 || trimmed[0] != '"' {
		return "", fmt.Errorf("invalid %s: expected a string", label)
	}
	var s string
	if err := json.Unmarshal(trimmed, &s); err != nil {
		return "", fmt.Errorf("invalid %s: %w", label, err)
	}
	return s, nil
}

func hasControlChar(s string) bool {
	for _, r := range s {
		if unicode.IsControl(r) {
			return true
		}
	}
	return false
}

// parseAgentsSectionFailSoft extracts optional coordination settings from the
// top-level "agents" object without failing session configuration parsing if
// "agents" is absent or contains unrelated or invalid entries.
func parseAgentsSectionFailSoft(root map[string]json.RawMessage, cfg *Config) {
	rawAgents, ok := lookupJSONKeyFold(root, "agents")
	if !ok {
		return
	}
	ra := bytes.TrimSpace(rawAgents)
	if len(ra) == 0 || ra[0] != '{' {
		return
	}
	var fields map[string]json.RawMessage
	if err := json.Unmarshal(ra, &fields); err != nil {
		return
	}
	if rawDir, has := lookupJSONKeyFold(fields, "messagesDir"); has {
		if s, err := parseJSONStringField(rawDir, "agents.messagesDir"); err == nil && !hasControlChar(s) {
			if trimmed := strings.TrimSpace(s); trimmed != "" {
				cfg.AgentsMessagesDir = trimmed
			}
		}
	}
	if rawIDEnv, has := lookupJSONKeyFold(fields, "idEnv"); has {
		ri := bytes.TrimSpace(rawIDEnv)
		if len(ri) > 0 && ri[0] == '[' {
			var items []json.RawMessage
			if err := json.Unmarshal(ri, &items); err == nil && len(items) > 0 {
				names := make([]string, 0, len(items))
				valid := true
				for _, item := range items {
					name, nerr := parseJSONStringField(item, "agents.idEnv")
					if nerr != nil || hasControlChar(name) {
						valid = false
						break
					}
					name = strings.TrimSpace(name)
					if err := ValidateEnvKey(name); err != nil {
						valid = false
						break
					}
					names = append(names, name)
				}
				if valid && len(names) > 0 {
					cfg.AgentsIDEnv = names
				}
			}
		}
	}
	if rawProjEnv, has := lookupJSONKeyFold(fields, "projectEnv"); has {
		if s, err := parseJSONStringField(rawProjEnv, "agents.projectEnv"); err == nil && !hasControlChar(s) {
			trimmed := strings.TrimSpace(s)
			if ValidateEnvKey(trimmed) == nil {
				cfg.AgentsProjectEnv = trimmed
			}
		}
	}
	if rawTktEnv, has := lookupJSONKeyFold(fields, "ticketEnv"); has {
		if s, err := parseJSONStringField(rawTktEnv, "agents.ticketEnv"); err == nil && !hasControlChar(s) {
			trimmed := strings.TrimSpace(s)
			if ValidateEnvKey(trimmed) == nil {
				cfg.AgentsTicketEnv = trimmed
			}
		}
	}
}
