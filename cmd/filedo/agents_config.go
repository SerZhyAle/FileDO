package main

import (
	"bytes"
	"encoding/json"
	"errors"
	"fmt"
	"math"
	"os"
	"path/filepath"
	"strconv"
	"strings"

	"filedo/statedir"
)

// AGENT-MESSAGES rule 1: all activity roots and message store directories come
// strictly from explicit user configuration in cli-settings.json. FileDO ships
// no built-in project names, repository names, or hardcoded local paths.
const (
	defaultAgentIDEnv                 = "FILEDO_AGENT_ID"
	defaultAgentSilentMinutes         = 45
	defaultAgentRetentionMinutes      = 180
	defaultAgentQAMaxRounds           = 3
	minAgentQAMaxRounds               = 1
	maxAgentQAMaxRounds               = 20
	defaultAgentQAReplyTimeoutSeconds = 0
	minAgentQAReplyTimeoutSeconds     = 0
	maxAgentQAReplyTimeoutSeconds     = 300

	agentsStatusOK            = "ok"
	agentsStatusNotConfigured = "not-configured"
	agentsStatusUnknown       = "unknown"
)

// agentActivityRoot identifies one explicitly configured project activity folder
// containing progress/*.json records (AGENT-MESSAGES rule 2).
type agentActivityRoot struct {
	Project string `json:"project"`
	Path    string `json:"path"`
}

// agentActivityRegistry points to a generic JSON file with shape
// {"repos":[{"key":"...","path":"..."}]} used to discover per-project activity
// directories at <path>/<subDir> (AGENT-MESSAGES rule 1).
type agentActivityRegistry struct {
	Path   string `json:"path"`
	SubDir string `json:"subDir"`
}

// agentsConfig holds the validated "agents" section loaded from cli-settings.json.
type agentsConfig struct {
	Path                  string
	Configured            bool
	MessagesDir           string
	ActivityRoots         []agentActivityRoot
	ActivityRegistry      *agentActivityRegistry
	IDEnv                 []string
	ProjectEnv            string
	TicketEnv             string
	SilentMinutes         int
	RetentionMinutes      int
	QAMaxRounds           int
	QAReplyTimeoutSeconds int
}

// HasActivityConfig reports whether at least one explicit activity root or
// activity registry path is configured.
func (c agentsConfig) HasActivityConfig() bool {
	return len(c.ActivityRoots) > 0 || (c.ActivityRegistry != nil && c.ActivityRegistry.Path != "")
}

// HasMessagesConfig reports whether the sibling coordination messages directory
// is configured.
func (c agentsConfig) HasMessagesConfig() bool {
	return c.MessagesDir != ""
}

func defaultAgentsConfig(path string) agentsConfig {
	return agentsConfig{
		Path:                  path,
		IDEnv:                 []string{defaultAgentIDEnv},
		SilentMinutes:         defaultAgentSilentMinutes,
		RetentionMinutes:      defaultAgentRetentionMinutes,
		QAMaxRounds:           defaultAgentQAMaxRounds,
		QAReplyTimeoutSeconds: defaultAgentQAReplyTimeoutSeconds,
	}
}

// loadAgentsConfig reads and validates the optional top-level "agents" object
// from cli-settings.json inside FileDO's state folder (honoring FILEDO_STATE_DIR).
// A missing file or absent/null "agents" returns defaults with no error.
func loadAgentsConfig() (agentsConfig, error) {
	path, err := cliSettingsPath()
	if err != nil {
		return defaultAgentsConfig(""), err
	}
	data, err := statedir.ReadFile(path)
	if errors.Is(err, os.ErrNotExist) {
		return defaultAgentsConfig(path), nil
	}
	if err != nil {
		return defaultAgentsConfig(path), fmt.Errorf("cannot read %s: %w", path, err)
	}
	return parseAgentsConfig(data, path)
}

func parseAgentsConfig(data []byte, path string) (agentsConfig, error) {
	cfg := defaultAgentsConfig(path)
	trimmed := bytes.TrimSpace(bytes.TrimPrefix(data, []byte{0xEF, 0xBB, 0xBF}))
	if len(trimmed) == 0 || trimmed[0] != '{' {
		return cfg, fmt.Errorf("invalid settings in %s: expected a JSON object", path)
	}
	var root map[string]json.RawMessage
	if err := json.Unmarshal(trimmed, &root); err != nil {
		return cfg, fmt.Errorf("invalid settings in %s: %w", path, err)
	}
	rawAgents, ok := lookupJSONKeyFold(root, "agents")
	if !ok {
		return cfg, nil
	}
	rawAgentsTrim := bytes.TrimSpace(rawAgents)
	if len(rawAgentsTrim) == 0 || bytes.Equal(rawAgentsTrim, []byte("null")) {
		return cfg, nil
	}
	if rawAgentsTrim[0] != '{' {
		return cfg, fmt.Errorf("invalid \"agents\" in %s: expected a JSON object", path)
	}
	var fields map[string]json.RawMessage
	if err := json.Unmarshal(rawAgentsTrim, &fields); err != nil {
		return cfg, fmt.Errorf("invalid \"agents\" in %s: %w", path, err)
	}

	if rawMsgDir, has := lookupJSONKeyFold(fields, "messagesDir"); has {
		rm := bytes.TrimSpace(rawMsgDir)
		if len(rm) > 0 && !bytes.Equal(rm, []byte("null")) {
			s, err := parseJSONStringField(rm, fmt.Sprintf("agents.messagesDir in %s", path))
			if err != nil {
				return cfg, err
			}
			if hasControlChar(s) {
				return cfg, fmt.Errorf("agents.messagesDir in %s must not contain control characters", path)
			}
			s = strings.TrimSpace(s)
			if s == "" {
				return cfg, fmt.Errorf("agents.messagesDir in %s must not be empty", path)
			}
			cfg.MessagesDir = s
		}
	}

	if rawRoots, has := lookupJSONKeyFold(fields, "activityRoots"); has {
		rr := bytes.TrimSpace(rawRoots)
		if len(rr) > 0 && !bytes.Equal(rr, []byte("null")) {
			roots, err := parseAgentActivityRoots(rr, path)
			if err != nil {
				return cfg, err
			}
			cfg.ActivityRoots = roots
		}
	}

	if rawReg, has := lookupJSONKeyFold(fields, "activityRegistry"); has {
		rg := bytes.TrimSpace(rawReg)
		if len(rg) > 0 && !bytes.Equal(rg, []byte("null")) {
			reg, err := parseAgentActivityRegistry(rg, path)
			if err != nil {
				return cfg, err
			}
			cfg.ActivityRegistry = reg
		}
	}

	if rawIDEnv, has := lookupJSONKeyFold(fields, "idEnv"); has {
		ri := bytes.TrimSpace(rawIDEnv)
		if len(ri) > 0 && !bytes.Equal(ri, []byte("null")) {
			names, err := parseAgentIDEnvList(ri, path)
			if err != nil {
				return cfg, err
			}
			cfg.IDEnv = names
		}
	}

	if rawProjEnv, has := lookupJSONKeyFold(fields, "projectEnv"); has {
		rp := bytes.TrimSpace(rawProjEnv)
		if len(rp) > 0 && !bytes.Equal(rp, []byte("null")) {
			name, err := parseAgentEnvNameField(rp, fmt.Sprintf("agents.projectEnv in %s", path))
			if err != nil {
				return cfg, err
			}
			cfg.ProjectEnv = name
		}
	}

	if rawTicketEnv, has := lookupJSONKeyFold(fields, "ticketEnv"); has {
		rt := bytes.TrimSpace(rawTicketEnv)
		if len(rt) > 0 && !bytes.Equal(rt, []byte("null")) {
			name, err := parseAgentEnvNameField(rt, fmt.Sprintf("agents.ticketEnv in %s", path))
			if err != nil {
				return cfg, err
			}
			cfg.TicketEnv = name
		}
	}

	if rawSilent, has := lookupJSONKeyFold(fields, "silentMinutes"); has {
		rs := bytes.TrimSpace(rawSilent)
		if len(rs) > 0 && !bytes.Equal(rs, []byte("null")) {
			v, err := parseJSONIntField(rs, fmt.Sprintf("agents.silentMinutes in %s", path))
			if err != nil {
				return cfg, err
			}
			if v <= 0 {
				return cfg, fmt.Errorf("agents.silentMinutes in %s must be greater than 0", path)
			}
			cfg.SilentMinutes = v
		}
	}

	if rawRetention, has := lookupJSONKeyFold(fields, "retentionMinutes"); has {
		rr := bytes.TrimSpace(rawRetention)
		if len(rr) > 0 && !bytes.Equal(rr, []byte("null")) {
			v, err := parseJSONIntField(rr, fmt.Sprintf("agents.retentionMinutes in %s", path))
			if err != nil {
				return cfg, err
			}
			if v <= 0 {
				return cfg, fmt.Errorf("agents.retentionMinutes in %s must be greater than 0", path)
			}
			cfg.RetentionMinutes = v
		}
	}

	if rawQAMax, has := lookupJSONKeyFold(fields, "qaMaxRounds"); has {
		rq := bytes.TrimSpace(rawQAMax)
		if len(rq) > 0 && !bytes.Equal(rq, []byte("null")) {
			v, err := parseJSONIntField(rq, fmt.Sprintf("agents.qaMaxRounds in %s", path))
			if err != nil {
				return cfg, err
			}
			if v < minAgentQAMaxRounds || v > maxAgentQAMaxRounds {
				return cfg, fmt.Errorf("agents.qaMaxRounds in %s must be between %d and %d", path, minAgentQAMaxRounds, maxAgentQAMaxRounds)
			}
			cfg.QAMaxRounds = v
		}
	}

	if rawQATimeout, has := lookupJSONKeyFold(fields, "qaReplyTimeoutSeconds"); has {
		rt := bytes.TrimSpace(rawQATimeout)
		if len(rt) > 0 && !bytes.Equal(rt, []byte("null")) {
			v, err := parseJSONIntField(rt, fmt.Sprintf("agents.qaReplyTimeoutSeconds in %s", path))
			if err != nil {
				return cfg, err
			}
			if v < minAgentQAReplyTimeoutSeconds || v > maxAgentQAReplyTimeoutSeconds {
				return cfg, fmt.Errorf("agents.qaReplyTimeoutSeconds in %s must be between %d and %d", path, minAgentQAReplyTimeoutSeconds, maxAgentQAReplyTimeoutSeconds)
			}
			cfg.QAReplyTimeoutSeconds = v
		}
	}

	cfg.Configured = cfg.HasActivityConfig() || cfg.HasMessagesConfig()
	return cfg, nil
}

func parseAgentActivityRoots(raw json.RawMessage, path string) ([]agentActivityRoot, error) {
	if len(raw) == 0 || raw[0] != '[' {
		return nil, fmt.Errorf("invalid agents.activityRoots in %s: expected an array of {project, path} objects", path)
	}
	var items []json.RawMessage
	if err := json.Unmarshal(raw, &items); err != nil {
		return nil, fmt.Errorf("invalid agents.activityRoots in %s: %w", path, err)
	}
	if len(items) == 0 {
		return nil, nil
	}
	seen := make(map[string]string, len(items))
	roots := make([]agentActivityRoot, 0, len(items))
	for i, rawItem := range items {
		it := bytes.TrimSpace(rawItem)
		if len(it) == 0 || it[0] != '{' {
			return nil, fmt.Errorf("invalid agents.activityRoots[%d] in %s: expected a JSON object", i, path)
		}
		var obj map[string]json.RawMessage
		if err := json.Unmarshal(it, &obj); err != nil {
			return nil, fmt.Errorf("invalid agents.activityRoots[%d] in %s: %w", i, path, err)
		}
		rawProject, hasProj := lookupJSONKeyFold(obj, "project")
		if !hasProj {
			return nil, fmt.Errorf("agents.activityRoots[%d] in %s is missing required \"project\" field", i, path)
		}
		project, err := parseJSONStringField(rawProject, fmt.Sprintf("agents.activityRoots[%d].project in %s", i, path))
		if err != nil {
			return nil, err
		}
		if hasControlChar(project) {
			return nil, fmt.Errorf("agents.activityRoots[%d].project in %s must not contain control characters", i, path)
		}
		project = strings.TrimSpace(project)
		if project == "" {
			return nil, fmt.Errorf("agents.activityRoots[%d].project in %s must not be empty", i, path)
		}

		rawPath, hasPath := lookupJSONKeyFold(obj, "path")
		if !hasPath {
			return nil, fmt.Errorf("agents.activityRoots[%d] in %s is missing required \"path\" field", i, path)
		}
		dirPath, err := parseJSONStringField(rawPath, fmt.Sprintf("agents.activityRoots[%d].path in %s", i, path))
		if err != nil {
			return nil, err
		}
		if hasControlChar(dirPath) {
			return nil, fmt.Errorf("agents.activityRoots[%d].path in %s must not contain control characters", i, path)
		}
		dirPath = strings.TrimSpace(dirPath)
		if dirPath == "" {
			return nil, fmt.Errorf("agents.activityRoots[%d].path in %s must not be empty", i, path)
		}

		key := strings.ToLower(project)
		if prev, dup := seen[key]; dup {
			return nil, fmt.Errorf("duplicate project %q in agents.activityRoots[%d] in %s (conflicts with %q)", project, i, path, prev)
		}
		seen[key] = project
		roots = append(roots, agentActivityRoot{
			Project: project,
			Path:    dirPath,
		})
	}
	return roots, nil
}

func parseAgentActivityRegistry(raw json.RawMessage, path string) (*agentActivityRegistry, error) {
	if len(raw) == 0 || raw[0] != '{' {
		return nil, fmt.Errorf("invalid agents.activityRegistry in %s: expected a JSON object with \"path\" and \"subDir\"", path)
	}
	var obj map[string]json.RawMessage
	if err := json.Unmarshal(raw, &obj); err != nil {
		return nil, fmt.Errorf("invalid agents.activityRegistry in %s: %w", path, err)
	}
	rawPath, hasPath := lookupJSONKeyFold(obj, "path")
	if !hasPath {
		return nil, fmt.Errorf("agents.activityRegistry in %s is missing required \"path\" field", path)
	}
	regPath, err := parseJSONStringField(rawPath, fmt.Sprintf("agents.activityRegistry.path in %s", path))
	if err != nil {
		return nil, err
	}
	if hasControlChar(regPath) {
		return nil, fmt.Errorf("agents.activityRegistry.path in %s must not contain control characters", path)
	}
	regPath = strings.TrimSpace(regPath)
	if regPath == "" {
		return nil, fmt.Errorf("agents.activityRegistry.path in %s must not be empty", path)
	}

	rawSubDir, hasSubDir := lookupJSONKeyFold(obj, "subDir")
	if !hasSubDir {
		return nil, fmt.Errorf("agents.activityRegistry in %s is missing required \"subDir\" field", path)
	}
	subDir, err := parseJSONStringField(rawSubDir, fmt.Sprintf("agents.activityRegistry.subDir in %s", path))
	if err != nil {
		return nil, err
	}
	if err := validateRelativeSubDir(subDir, fmt.Sprintf("agents.activityRegistry.subDir in %s", path)); err != nil {
		return nil, err
	}
	subDir = strings.TrimSpace(subDir)
	return &agentActivityRegistry{
		Path:   regPath,
		SubDir: subDir,
	}, nil
}

func parseAgentIDEnvList(raw json.RawMessage, path string) ([]string, error) {
	if len(raw) == 0 || raw[0] != '[' {
		return nil, fmt.Errorf("invalid agents.idEnv in %s: expected an array of environment variable names", path)
	}
	var items []json.RawMessage
	if err := json.Unmarshal(raw, &items); err != nil {
		return nil, fmt.Errorf("invalid agents.idEnv in %s: %w", path, err)
	}
	if len(items) == 0 {
		return nil, fmt.Errorf("agents.idEnv in %s must not be empty", path)
	}
	names := make([]string, 0, len(items))
	for i, rawItem := range items {
		name, err := parseAgentEnvNameField(rawItem, fmt.Sprintf("agents.idEnv[%d] in %s", i, path))
		if err != nil {
			return nil, err
		}
		names = append(names, name)
	}
	return names, nil
}

func parseAgentEnvNameField(raw json.RawMessage, label string) (string, error) {
	s, err := parseJSONStringField(raw, label)
	if err != nil {
		return "", err
	}
	if hasControlChar(s) {
		return "", fmt.Errorf("%s must not contain control characters", label)
	}
	s = strings.TrimSpace(s)
	if !isValidAgentEnvVarName(s) {
		return "", fmt.Errorf("invalid %s %q: expected an environment variable name matching [A-Za-z_][A-Za-z0-9_]*", label, s)
	}
	return s, nil
}

func isValidAgentEnvVarName(name string) bool {
	if name == "" {
		return false
	}
	for i := 0; i < len(name); i++ {
		c := name[i]
		isAlpha := (c >= 'a' && c <= 'z') || (c >= 'A' && c <= 'Z') || c == '_'
		isDigit := c >= '0' && c <= '9'
		if i == 0 && !isAlpha {
			return false
		}
		if !isAlpha && !isDigit {
			return false
		}
	}
	return true
}

func validateRelativeSubDir(subDir, label string) error {
	if hasControlChar(subDir) {
		return fmt.Errorf("%s must not contain control characters", label)
	}
	s := strings.TrimSpace(subDir)
	if s == "" {
		return fmt.Errorf("%s must not be empty", label)
	}
	if strings.HasPrefix(s, "/") || strings.HasPrefix(s, `\`) || filepath.IsAbs(s) {
		return fmt.Errorf("%s must be a relative path", label)
	}
	if len(s) >= 2 && ((s[0] >= 'a' && s[0] <= 'z') || (s[0] >= 'A' && s[0] <= 'Z')) && s[1] == ':' {
		return fmt.Errorf("%s must be a relative path", label)
	}
	norm := strings.ReplaceAll(s, `\`, "/")
	for _, seg := range strings.Split(norm, "/") {
		if seg == ".." {
			return fmt.Errorf("%s must not contain '..' path traversal", label)
		}
	}
	return nil
}

func parseJSONIntField(raw json.RawMessage, label string) (int, error) {
	trimmed := bytes.TrimSpace(raw)
	if len(trimmed) == 0 {
		return 0, fmt.Errorf("invalid %s: expected an integer", label)
	}
	s := string(trimmed)
	if strings.ContainsAny(s, ".eE\"tfn[{") {
		return 0, fmt.Errorf("invalid %s: expected an integer", label)
	}
	v, err := strconv.ParseInt(s, 10, 64)
	if err != nil {
		return 0, fmt.Errorf("invalid %s: expected an integer", label)
	}
	if v < math.MinInt || v > math.MaxInt {
		return 0, fmt.Errorf("invalid %s: integer out of range", label)
	}
	return int(v), nil
}
