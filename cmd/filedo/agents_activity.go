package main

import (
	"bytes"
	"encoding/json"
	"errors"
	"fmt"
	"math"
	"os"
	"path/filepath"
	"sort"
	"strings"
	"time"
)

// AGENT-MESSAGES rule 2: filename grammar for schema-1 activity files.
var agentProgressFileRegex = newLazyRegexp(`^(\d{8}T\d{9})Z_([a-z]+)_([A-Za-z0-9\-]+)_([0-9a-f]{4})\.json$`)

type agentActivityDetail struct {
	Kind    string   `json:"kind"`
	Phase   string   `json:"phase,omitempty"`
	Note    string   `json:"note,omitempty"`
	Domains []string `json:"domains,omitempty"`
}

type agentActivityRecord struct {
	Name       string              `json:"name"`
	ID         string              `json:"id"`
	Program    string              `json:"program"`
	Model      string              `json:"model,omitempty"`
	Instance   string              `json:"instance,omitempty"`
	Project    string              `json:"project"`
	Ticket     string              `json:"ticket,omitempty"`
	Activity   agentActivityDetail `json:"activity"`
	At         string              `json:"at"`
	AgeSeconds int64               `json:"ageSeconds"`
	AgeMinutes float64             `json:"ageMinutes"`
	State      string              `json:"state"`
}

type agentActivityRootStatus struct {
	Project      string `json:"project"`
	Path         string `json:"path"`
	Status       string `json:"status"`
	AgentCount   int    `json:"agentCount"`
	SkippedFiles int    `json:"skippedFiles,omitempty"`
	Error        string `json:"error,omitempty"`
}

type agentActivityListResult struct {
	Status           string                    `json:"status"`
	Message          string                    `json:"message,omitempty"`
	SilentMinutes    int                       `json:"silentMinutes"`
	RetentionMinutes int                       `json:"retentionMinutes"`
	UnknownRoots     int                       `json:"unknownRoots"`
	Agents           []agentActivityRecord     `json:"agents"`
	Roots            []agentActivityRootStatus `json:"roots,omitempty"`
}

type discoveredActivityRoot struct {
	Project  string
	Path     string
	RepoPath string
	Explicit bool
}

type rawActivityProgress struct {
	Schema  int              `json:"schema"`
	Stream  string           `json:"stream"`
	At      string           `json:"at"`
	Agent   rawActivityAgent `json:"agent"`
	Kind    string           `json:"kind"`
	Ticket  string           `json:"ticket"`
	Phase   string           `json:"phase"`
	Domains []string         `json:"domains"`
	Note    string           `json:"note"`
}

type rawActivityAgent struct {
	ID       string `json:"id"`
	Name     string `json:"name"`
	Runtime  string `json:"runtime"`
	Model    string `json:"model"`
	Instance string `json:"instance"`
}

type rawAgentNameRecord struct {
	ID   string `json:"id"`
	Name string `json:"name"`
}

// ListAgents reads schema-1 progress/*.json files across all configured
// activity roots (strictly read-only: zero writes, sweeps, or deletions) and
// returns one newest record per agent across projects.
func ListAgents(cfg agentsConfig) agentActivityListResult {
	return listAgentsAt(cfg, time.Now().UTC())
}

func listAgentsAt(cfg agentsConfig, now time.Time) agentActivityListResult {
	silentMin := cfg.SilentMinutes
	if silentMin <= 0 {
		silentMin = defaultAgentSilentMinutes
	}
	retentionMin := cfg.RetentionMinutes
	if retentionMin <= 0 {
		retentionMin = defaultAgentRetentionMinutes
	}
	res := agentActivityListResult{
		SilentMinutes:    silentMin,
		RetentionMinutes: retentionMin,
		Agents:           []agentActivityRecord{},
	}
	if !cfg.HasActivityConfig() {
		res.Status = agentsStatusNotConfigured
		res.Message = fmt.Sprintf("agent activity roots are not configured; add \"agents.activityRoots\" or \"agents.activityRegistry\" in %s", cliSettingsLabel(cfg.Path))
		return res
	}

	roots, regStatuses, regUnknown := discoverActivityRoots(cfg)
	res.Roots = append(res.Roots, regStatuses...)
	res.UnknownRoots += regUnknown

	silentThreshold := time.Duration(silentMin) * time.Minute
	retentionLimit := time.Duration(retentionMin) * time.Minute

	for _, root := range roots {
		rootStatus, rootAgents := readActivityRoot(root, now, silentThreshold, retentionLimit)
		res.Roots = append(res.Roots, rootStatus)
		if rootStatus.Status == agentsStatusUnknown {
			res.UnknownRoots++
			continue
		}
		res.Agents = append(res.Agents, rootAgents...)
	}

	sort.Slice(res.Agents, func(i, j int) bool {
		if res.Agents[i].AgeSeconds != res.Agents[j].AgeSeconds {
			return res.Agents[i].AgeSeconds < res.Agents[j].AgeSeconds
		}
		pi := strings.ToLower(res.Agents[i].Project)
		pj := strings.ToLower(res.Agents[j].Project)
		if pi != pj {
			return pi < pj
		}
		return res.Agents[i].ID < res.Agents[j].ID
	})

	if res.UnknownRoots > 0 {
		res.Status = agentsStatusUnknown
		res.Message = fmt.Sprintf("%d activity root(s) could not be read; results may be incomplete", res.UnknownRoots)
	} else {
		res.Status = agentsStatusOK
	}
	return res
}

func cliSettingsLabel(path string) string {
	if path != "" {
		return path
	}
	return cliSettingsFileName
}

func discoverActivityRoots(cfg agentsConfig) ([]discoveredActivityRoot, []agentActivityRootStatus, int) {
	var roots []discoveredActivityRoot
	var extraStatuses []agentActivityRootStatus
	unknown := 0
	seenProject := make(map[string]bool)
	seenPath := make(map[string]bool)

	addRoot := func(r discoveredActivityRoot) {
		pk := strings.ToLower(r.Project)
		cleanPath := strings.ToLower(filepath.Clean(r.Path))
		if seenProject[pk] || seenPath[cleanPath] {
			return
		}
		seenProject[pk] = true
		seenPath[cleanPath] = true
		roots = append(roots, r)
	}

	for _, r := range cfg.ActivityRoots {
		addRoot(discoveredActivityRoot{
			Project:  r.Project,
			Path:     r.Path,
			Explicit: true,
		})
	}

	if cfg.ActivityRegistry != nil && cfg.ActivityRegistry.Path != "" {
		regRoots, regErrs, regUnknown := readActivityRegistry(cfg.ActivityRegistry)
		extraStatuses = append(extraStatuses, regErrs...)
		unknown += regUnknown
		for _, r := range regRoots {
			addRoot(r)
		}
	}

	return roots, extraStatuses, unknown
}

func readActivityRegistry(reg *agentActivityRegistry) ([]discoveredActivityRoot, []agentActivityRootStatus, int) {
	data, err := os.ReadFile(reg.Path)
	if err != nil {
		return nil, []agentActivityRootStatus{{
			Project: "(registry)",
			Path:    reg.Path,
			Status:  agentsStatusUnknown,
			Error:   err.Error(),
		}}, 1
	}
	trimmed := bytes.TrimSpace(bytes.TrimPrefix(data, []byte{0xEF, 0xBB, 0xBF}))
	if len(trimmed) == 0 || trimmed[0] != '{' {
		return nil, []agentActivityRootStatus{{
			Project: "(registry)",
			Path:    reg.Path,
			Status:  agentsStatusUnknown,
			Error:   "activity registry must be a JSON object",
		}}, 1
	}
	var root map[string]json.RawMessage
	if err := json.Unmarshal(trimmed, &root); err != nil {
		return nil, []agentActivityRootStatus{{
			Project: "(registry)",
			Path:    reg.Path,
			Status:  agentsStatusUnknown,
			Error:   fmt.Sprintf("invalid activity registry JSON: %v", err),
		}}, 1
	}
	rawRepos, hasRepos := lookupJSONKeyFold(root, "repos")
	if !hasRepos {
		return nil, []agentActivityRootStatus{{
			Project: "(registry)",
			Path:    reg.Path,
			Status:  agentsStatusUnknown,
			Error:   "activity registry is missing \"repos\" array",
		}}, 1
	}
	rr := bytes.TrimSpace(rawRepos)
	if len(rr) == 0 || rr[0] != '[' {
		return nil, []agentActivityRootStatus{{
			Project: "(registry)",
			Path:    reg.Path,
			Status:  agentsStatusUnknown,
			Error:   "activity registry \"repos\" must be an array",
		}}, 1
	}
	var items []json.RawMessage
	if err := json.Unmarshal(rr, &items); err != nil {
		return nil, []agentActivityRootStatus{{
			Project: "(registry)",
			Path:    reg.Path,
			Status:  agentsStatusUnknown,
			Error:   fmt.Sprintf("invalid activity registry \"repos\": %v", err),
		}}, 1
	}

	var roots []discoveredActivityRoot
	var statuses []agentActivityRootStatus
	unknown := 0
	subRel := filepath.FromSlash(reg.SubDir)

	for i, rawItem := range items {
		it := bytes.TrimSpace(rawItem)
		if len(it) == 0 || it[0] != '{' {
			unknown++
			statuses = append(statuses, agentActivityRootStatus{
				Project: fmt.Sprintf("(registry[%d])", i),
				Path:    reg.Path,
				Status:  agentsStatusUnknown,
				Error:   "registry entry must be a JSON object",
			})
			continue
		}
		var obj map[string]json.RawMessage
		if err := json.Unmarshal(it, &obj); err != nil {
			unknown++
			statuses = append(statuses, agentActivityRootStatus{
				Project: fmt.Sprintf("(registry[%d])", i),
				Path:    reg.Path,
				Status:  agentsStatusUnknown,
				Error:   err.Error(),
			})
			continue
		}
		rawKey, hasKey := lookupJSONKeyFold(obj, "key")
		rawPath, hasPath := lookupJSONKeyFold(obj, "path")
		if !hasKey || !hasPath {
			unknown++
			statuses = append(statuses, agentActivityRootStatus{
				Project: fmt.Sprintf("(registry[%d])", i),
				Path:    reg.Path,
				Status:  agentsStatusUnknown,
				Error:   "registry entry must contain \"key\" and \"path\"",
			})
			continue
		}
		key, kerr := parseJSONStringField(rawKey, fmt.Sprintf("repos[%d].key", i))
		repoPath, perr := parseJSONStringField(rawPath, fmt.Sprintf("repos[%d].path", i))
		if kerr != nil || perr != nil || hasControlChar(key) || hasControlChar(repoPath) {
			unknown++
			statuses = append(statuses, agentActivityRootStatus{
				Project: fmt.Sprintf("(registry[%d])", i),
				Path:    reg.Path,
				Status:  agentsStatusUnknown,
				Error:   "registry entry has invalid \"key\" or \"path\"",
			})
			continue
		}
		key = strings.TrimSpace(key)
		repoPath = strings.TrimSpace(repoPath)
		if key == "" || repoPath == "" {
			unknown++
			statuses = append(statuses, agentActivityRootStatus{
				Project: fmt.Sprintf("(registry[%d])", i),
				Path:    reg.Path,
				Status:  agentsStatusUnknown,
				Error:   "registry entry \"key\" and \"path\" must not be empty",
			})
			continue
		}
		roots = append(roots, discoveredActivityRoot{
			Project:  key,
			RepoPath: repoPath,
			Path:     filepath.Join(repoPath, subRel),
			Explicit: false,
		})
	}
	return roots, statuses, unknown
}

func readActivityRoot(root discoveredActivityRoot, now time.Time, silentThreshold, retentionLimit time.Duration) (agentActivityRootStatus, []agentActivityRecord) {
	status := agentActivityRootStatus{
		Project: root.Project,
		Path:    root.Path,
	}
	progressDir := filepath.Join(root.Path, "progress")

	if !root.Explicit {
		repoInfo, err := os.Stat(root.RepoPath)
		if err != nil {
			status.Status = agentsStatusUnknown
			status.Error = err.Error()
			return status, nil
		}
		if !repoInfo.IsDir() {
			status.Status = agentsStatusUnknown
			status.Error = "repository path is not a directory"
			return status, nil
		}
	}

	rootInfo, err := os.Stat(root.Path)
	if err != nil {
		if !root.Explicit && errors.Is(err, os.ErrNotExist) {
			status.Status = agentsStatusOK
			return status, nil
		}
		status.Status = agentsStatusUnknown
		status.Error = err.Error()
		return status, nil
	}
	if !rootInfo.IsDir() {
		status.Status = agentsStatusUnknown
		status.Error = "activity root is not a directory"
		return status, nil
	}

	entries, err := os.ReadDir(progressDir)
	if err != nil {
		if !root.Explicit && errors.Is(err, os.ErrNotExist) {
			status.Status = agentsStatusOK
			return status, nil
		}
		status.Status = agentsStatusUnknown
		status.Error = err.Error()
		return status, nil
	}

	type matchedFile struct {
		name  string
		stamp string
	}
	var matched []matchedFile
	re := agentProgressFileRegex.Get()
	for _, entry := range entries {
		if entry.IsDir() {
			continue
		}
		name := entry.Name()
		m := re.FindStringSubmatch(name)
		if m == nil {
			continue
		}
		matched = append(matched, matchedFile{name: name, stamp: m[1]})
	}
	sort.Slice(matched, func(i, j int) bool {
		if matched[i].stamp != matched[j].stamp {
			return matched[i].stamp > matched[j].stamp
		}
		return matched[i].name > matched[j].name
	})

	type newestEntry struct {
		at     time.Time
		file   string
		record agentActivityRecord
	}
	byAgent := make(map[string]newestEntry)

	for _, mf := range matched {
		full := filepath.Join(progressDir, mf.name)
		raw, err := os.ReadFile(full)
		if err != nil {
			status.SkippedFiles++
			continue
		}
		rec, at, ok := parseActivityProgressFile(raw, root, now, silentThreshold, retentionLimit)
		if !ok {
			if shouldCountSkippedProgress(raw) {
				status.SkippedFiles++
			}
			continue
		}
		if prev, exists := byAgent[rec.ID]; exists {
			if at.Before(prev.at) || (at.Equal(prev.at) && mf.name <= prev.file) {
				continue
			}
		}
		byAgent[rec.ID] = newestEntry{at: at, file: mf.name, record: rec}
	}

	out := make([]agentActivityRecord, 0, len(byAgent))
	for _, ne := range byAgent {
		out = append(out, ne.record)
	}
	status.Status = agentsStatusOK
	status.AgentCount = len(out)
	return status, out
}

func shouldCountSkippedProgress(raw []byte) bool {
	trimmed := bytes.TrimSpace(bytes.TrimPrefix(raw, []byte{0xEF, 0xBB, 0xBF}))
	if len(trimmed) == 0 {
		return true
	}
	var p rawActivityProgress
	if err := json.Unmarshal(trimmed, &p); err != nil {
		return true
	}
	if p.Schema != 1 || p.Stream != "progress" || strings.TrimSpace(p.Agent.ID) == "" {
		return true
	}
	if _, err := parseActivityTimestamp(p.At); err != nil {
		return true
	}
	return false
}

func parseActivityProgressFile(raw []byte, root discoveredActivityRoot, now time.Time, silentThreshold, retentionLimit time.Duration) (agentActivityRecord, time.Time, bool) {
	trimmed := bytes.TrimSpace(bytes.TrimPrefix(raw, []byte{0xEF, 0xBB, 0xBF}))
	if len(trimmed) == 0 {
		return agentActivityRecord{}, time.Time{}, false
	}
	var p rawActivityProgress
	if err := json.Unmarshal(trimmed, &p); err != nil {
		return agentActivityRecord{}, time.Time{}, false
	}
	if p.Schema != 1 || p.Stream != "progress" {
		return agentActivityRecord{}, time.Time{}, false
	}
	agentID := strings.TrimSpace(p.Agent.ID)
	if agentID == "" {
		return agentActivityRecord{}, time.Time{}, false
	}
	at, err := parseActivityTimestamp(p.At)
	if err != nil {
		return agentActivityRecord{}, time.Time{}, false
	}
	age := now.Sub(at)
	if age < 0 {
		age = 0
	}
	if age > retentionLimit {
		return agentActivityRecord{}, time.Time{}, false
	}

	name := strings.TrimSpace(p.Agent.Name)
	if name == "" {
		name = lookupAgentNameReadOnly(root.Path, agentID)
	}
	if name == "" {
		if len(agentID) > 8 {
			name = agentID[:8]
		} else {
			name = agentID
		}
	}

	program := strings.TrimSpace(p.Agent.Runtime)
	if program == "" {
		program = "unknown"
	}

	state := "alive"
	if age > silentThreshold {
		state = "silent"
	}

	ageSeconds := int64(age / time.Second)
	ageMinutes := math.Round((age.Seconds()/60.0)*10) / 10

	return agentActivityRecord{
		Name:     name,
		ID:       agentID,
		Program:  program,
		Model:    strings.TrimSpace(p.Agent.Model),
		Instance: strings.TrimSpace(p.Agent.Instance),
		Project:  root.Project,
		Ticket:   strings.TrimSpace(p.Ticket),
		Activity: agentActivityDetail{
			Kind:    strings.TrimSpace(p.Kind),
			Phase:   strings.TrimSpace(p.Phase),
			Note:    strings.TrimSpace(p.Note),
			Domains: p.Domains,
		},
		At:         at.UTC().Format(time.RFC3339Nano),
		AgeSeconds: ageSeconds,
		AgeMinutes: ageMinutes,
		State:      state,
	}, at, true
}

func parseActivityTimestamp(raw string) (time.Time, error) {
	s := strings.TrimSpace(raw)
	if s == "" {
		return time.Time{}, errors.New("empty timestamp")
	}
	if t, err := time.Parse(time.RFC3339Nano, s); err == nil {
		return t.UTC(), nil
	}
	t, err := time.Parse(time.RFC3339, s)
	if err != nil {
		return time.Time{}, err
	}
	return t.UTC(), nil
}

func sanitizeAgentFileToken(value string) string {
	var b strings.Builder
	b.Grow(len(value))
	for i := 0; i < len(value); i++ {
		c := value[i]
		if (c >= 'a' && c <= 'z') || (c >= 'A' && c <= 'Z') || (c >= '0' && c <= '9') || c == '-' {
			b.WriteByte(c)
		} else {
			b.WriteByte('-')
		}
	}
	safe := strings.Trim(b.String(), "-")
	if safe == "" {
		return "unknown"
	}
	return safe
}

func lookupAgentNameReadOnly(rootPath, agentID string) string {
	namePath := filepath.Join(rootPath, "names", sanitizeAgentFileToken(agentID)+".json")
	raw, err := os.ReadFile(namePath)
	if err != nil {
		return ""
	}
	trimmed := bytes.TrimSpace(bytes.TrimPrefix(raw, []byte{0xEF, 0xBB, 0xBF}))
	if len(trimmed) == 0 {
		return ""
	}
	var rec rawAgentNameRecord
	if err := json.Unmarshal(trimmed, &rec); err != nil {
		return ""
	}
	return strings.TrimSpace(rec.Name)
}
