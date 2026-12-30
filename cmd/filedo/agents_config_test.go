package main

import (
	"os"
	"path/filepath"
	"reflect"
	"regexp"
	"strings"
	"testing"

	"filedo/statedir"
)

func isolateAgentsState(t *testing.T) string {
	t.Helper()
	dir := t.TempDir()
	t.Setenv(statedir.EnvOverride, dir)
	return dir
}

func TestAgentsConfig_AbsentFileAndAbsentNullAgents(t *testing.T) {
	t.Run("missing file", func(t *testing.T) {
		dir := isolateAgentsState(t)
		cfg, err := loadAgentsConfig()
		if err != nil {
			t.Fatalf("loadAgentsConfig() error = %v, want nil", err)
		}
		wantPath := filepath.Join(dir, cliSettingsFileName)
		if cfg.Path != wantPath {
			t.Fatalf("cfg.Path = %q, want %q", cfg.Path, wantPath)
		}
		if cfg.Configured || cfg.HasActivityConfig() || cfg.HasMessagesConfig() {
			t.Fatalf("expected unconfigured defaults, got %+v", cfg)
		}
		if !reflect.DeepEqual(cfg.IDEnv, []string{defaultAgentIDEnv}) {
			t.Fatalf("cfg.IDEnv = %v, want [%s]", cfg.IDEnv, defaultAgentIDEnv)
		}
		if cfg.SilentMinutes != 45 || cfg.RetentionMinutes != 180 {
			t.Fatalf("unexpected defaults: silent=%d retention=%d", cfg.SilentMinutes, cfg.RetentionMinutes)
		}
		if cfg.QAMaxRounds != 3 || cfg.QAReplyTimeoutSeconds != 0 {
			t.Fatalf("unexpected QA defaults: qaMaxRounds=%d qaReplyTimeoutSeconds=%d", cfg.QAMaxRounds, cfg.QAReplyTimeoutSeconds)
		}
	})

	cases := []struct {
		name string
		json string
	}{
		{name: "absent agents", json: `{"historyLimit": 50}`},
		{name: "null agents", json: `{"agents": null}`},
		{name: "empty agents object", json: `{"agents": {}}`},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			dir := isolateAgentsState(t)
			writeCLISettings(t, dir, tc.json)
			cfg, err := loadAgentsConfig()
			if err != nil {
				t.Fatalf("loadAgentsConfig() error = %v, want nil", err)
			}
			if cfg.Configured || cfg.HasActivityConfig() || cfg.HasMessagesConfig() {
				t.Fatalf("expected unconfigured, got %+v", cfg)
			}
			if !reflect.DeepEqual(cfg.IDEnv, []string{defaultAgentIDEnv}) {
				t.Fatalf("cfg.IDEnv = %v, want [%s]", cfg.IDEnv, defaultAgentIDEnv)
			}
			if cfg.SilentMinutes != 45 || cfg.RetentionMinutes != 180 {
				t.Fatalf("unexpected defaults: silent=%d retention=%d", cfg.SilentMinutes, cfg.RetentionMinutes)
			}
			if cfg.QAMaxRounds != 3 || cfg.QAReplyTimeoutSeconds != 0 {
				t.Fatalf("unexpected QA defaults: qaMaxRounds=%d qaReplyTimeoutSeconds=%d", cfg.QAMaxRounds, cfg.QAReplyTimeoutSeconds)
			}
		})
	}
}

func TestAgentsConfig_ValidFullAndUnknownFields(t *testing.T) {
	dir := isolateAgentsState(t)
	writeCLISettings(t, dir, "\xef\xbb\xbf"+`{
		"historyLimit": 100,
		"Agents": {
			"messagesDir": "  `+strings.ReplaceAll(filepath.Join(dir, "msg-store"), `\`, `\\`)+`  ",
			"activityRoots": [
				{
					"Project": "alpha",
					"Path": "`+strings.ReplaceAll(filepath.Join(dir, "act-alpha"), `\`, `\\`)+`",
					"futureRootField": true
				}
			],
			"activityRegistry": {
				"path": "`+strings.ReplaceAll(filepath.Join(dir, "repos.json"), `\`, `\\`)+`",
				"subDir": "state/activity",
				"extra": 1
			},
			"idEnv": ["CUSTOM_AGENT_ID", "ALT_SESSION_ID"],
			"projectEnv": "CUSTOM_PROJECT",
			"ticketEnv": "CUSTOM_TICKET",
			"silentMinutes": 30,
			"retentionMinutes": 120,
			"qaMaxRounds": 5,
			"qaReplyTimeoutSeconds": 45,
			"futureAgentField": "ignored"
		}
	}`)

	cfg, err := loadAgentsConfig()
	if err != nil {
		t.Fatalf("loadAgentsConfig() error = %v", err)
	}
	if !cfg.Configured || !cfg.HasActivityConfig() || !cfg.HasMessagesConfig() {
		t.Fatalf("expected fully configured, got %+v", cfg)
	}
	if cfg.MessagesDir != filepath.Join(dir, "msg-store") {
		t.Fatalf("MessagesDir = %q", cfg.MessagesDir)
	}
	if len(cfg.ActivityRoots) != 1 || cfg.ActivityRoots[0].Project != "alpha" || cfg.ActivityRoots[0].Path != filepath.Join(dir, "act-alpha") {
		t.Fatalf("ActivityRoots = %+v", cfg.ActivityRoots)
	}
	if cfg.ActivityRegistry == nil || cfg.ActivityRegistry.Path != filepath.Join(dir, "repos.json") || cfg.ActivityRegistry.SubDir != "state/activity" {
		t.Fatalf("ActivityRegistry = %+v", cfg.ActivityRegistry)
	}
	if !reflect.DeepEqual(cfg.IDEnv, []string{"CUSTOM_AGENT_ID", "ALT_SESSION_ID"}) {
		t.Fatalf("IDEnv = %v", cfg.IDEnv)
	}
	if cfg.ProjectEnv != "CUSTOM_PROJECT" || cfg.TicketEnv != "CUSTOM_TICKET" {
		t.Fatalf("ProjectEnv=%q TicketEnv=%q", cfg.ProjectEnv, cfg.TicketEnv)
	}
	if cfg.SilentMinutes != 30 || cfg.RetentionMinutes != 120 {
		t.Fatalf("SilentMinutes=%d RetentionMinutes=%d", cfg.SilentMinutes, cfg.RetentionMinutes)
	}
	if cfg.QAMaxRounds != 5 || cfg.QAReplyTimeoutSeconds != 45 {
		t.Fatalf("QAMaxRounds=%d QAReplyTimeoutSeconds=%d", cfg.QAMaxRounds, cfg.QAReplyTimeoutSeconds)
	}

	// Boundary values for qaMaxRounds (1, 20) and qaReplyTimeoutSeconds (0, 300).
	for _, tc := range []struct {
		json        string
		wantRounds  int
		wantTimeout int
	}{
		{`{"agents":{"qaMaxRounds":1,"qaReplyTimeoutSeconds":0}}`, 1, 0},
		{`{"agents":{"qaMaxRounds":20,"qaReplyTimeoutSeconds":300}}`, 20, 300},
		{`{"agents":{"qaMaxRounds":null,"qaReplyTimeoutSeconds":null}}`, 3, 0},
	} {
		bCfg, bErr := parseAgentsConfig([]byte(tc.json), "cli-settings.json")
		if bErr != nil {
			t.Fatalf("parseAgentsConfig(%s) error = %v", tc.json, bErr)
		}
		if bCfg.QAMaxRounds != tc.wantRounds || bCfg.QAReplyTimeoutSeconds != tc.wantTimeout {
			t.Fatalf("parseAgentsConfig(%s) got rounds=%d timeout=%d, want %d/%d", tc.json, bCfg.QAMaxRounds, bCfg.QAReplyTimeoutSeconds, tc.wantRounds, tc.wantTimeout)
		}
	}
}

func TestAgentsConfig_InvalidCases(t *testing.T) {
	cases := []struct {
		name string
		json string
	}{
		{name: "malformed json", json: `{bad`},
		{name: "top level array", json: `[]`},
		{name: "agents not object", json: `{"agents": []}`},
		{name: "messagesDir not string", json: `{"agents": {"messagesDir": 123}}`},
		{name: "messagesDir empty", json: `{"agents": {"messagesDir": "   "}}`},
		{name: "messagesDir control char", json: "{\"agents\": {\"messagesDir\": \"a\\nb\"}}"},
		{name: "activityRoots not array", json: `{"agents": {"activityRoots": {}}}`},
		{name: "activityRoots item not object", json: `{"agents": {"activityRoots": ["bad"]}}`},
		{name: "activityRoots missing project", json: `{"agents": {"activityRoots": [{"path": "x"}]}}`},
		{name: "activityRoots missing path", json: `{"agents": {"activityRoots": [{"project": "alpha"}]}}`},
		{name: "activityRoots control char project", json: "{\"agents\": {\"activityRoots\": [{\"project\": \"a\\tb\", \"path\": \"x\"}]}}"},
		{name: "activityRoots control char path", json: "{\"agents\": {\"activityRoots\": [{\"project\": \"alpha\", \"path\": \"a\\u0000b\"}]}}"},
		{name: "activityRoots duplicate project fold", json: `{"agents": {"activityRoots": [{"project": "Alpha", "path": "a"}, {"project": "alpha", "path": "b"}]}}`},
		{name: "activityRegistry not object", json: `{"agents": {"activityRegistry": "x"}}`},
		{name: "activityRegistry missing path", json: `{"agents": {"activityRegistry": {"subDir": "sub"}}}`},
		{name: "activityRegistry missing subDir", json: `{"agents": {"activityRegistry": {"path": "reg.json"}}}`},
		{name: "activityRegistry subDir control char", json: "{\"agents\": {\"activityRegistry\": {\"path\": \"reg.json\", \"subDir\": \"a\\rb\"}}}"},
		{name: "activityRegistry subDir absolute slash", json: `{"agents": {"activityRegistry": {"path": "reg.json", "subDir": "/abs"}}}`},
		{name: "activityRegistry subDir drive letter", json: `{"agents": {"activityRegistry": {"path": "reg.json", "subDir": "C:\\abs"}}}`},
		{name: "activityRegistry subDir traversal", json: `{"agents": {"activityRegistry": {"path": "reg.json", "subDir": "a/../b"}}}`},
		{name: "idEnv not array", json: `{"agents": {"idEnv": "FILEDO_AGENT_ID"}}`},
		{name: "idEnv empty array", json: `{"agents": {"idEnv": []}}`},
		{name: "idEnv invalid name", json: `{"agents": {"idEnv": ["1BAD"]}}`},
		{name: "idEnv control char", json: "{\"agents\": {\"idEnv\": [\"BAD\\nVAR\"]}}"},
		{name: "projectEnv invalid name", json: `{"agents": {"projectEnv": "BAD-VAR"}}`},
		{name: "ticketEnv invalid name", json: `{"agents": {"ticketEnv": ""}}`},
		{name: "silentMinutes zero", json: `{"agents": {"silentMinutes": 0}}`},
		{name: "silentMinutes negative", json: `{"agents": {"silentMinutes": -5}}`},
		{name: "silentMinutes float", json: `{"agents": {"silentMinutes": 45.5}}`},
		{name: "silentMinutes string", json: `{"agents": {"silentMinutes": "45"}}`},
		{name: "retentionMinutes zero", json: `{"agents": {"retentionMinutes": 0}}`},
		{name: "retentionMinutes bool", json: `{"agents": {"retentionMinutes": true}}`},
		{name: "qaMaxRounds zero", json: `{"agents": {"qaMaxRounds": 0}}`},
		{name: "qaMaxRounds negative", json: `{"agents": {"qaMaxRounds": -1}}`},
		{name: "qaMaxRounds over max", json: `{"agents": {"qaMaxRounds": 21}}`},
		{name: "qaMaxRounds float", json: `{"agents": {"qaMaxRounds": 3.5}}`},
		{name: "qaMaxRounds string", json: `{"agents": {"qaMaxRounds": "3"}}`},
		{name: "qaMaxRounds bool", json: `{"agents": {"qaMaxRounds": true}}`},
		{name: "qaReplyTimeoutSeconds negative", json: `{"agents": {"qaReplyTimeoutSeconds": -1}}`},
		{name: "qaReplyTimeoutSeconds over max", json: `{"agents": {"qaReplyTimeoutSeconds": 301}}`},
		{name: "qaReplyTimeoutSeconds float", json: `{"agents": {"qaReplyTimeoutSeconds": 10.5}}`},
		{name: "qaReplyTimeoutSeconds string", json: `{"agents": {"qaReplyTimeoutSeconds": "30"}}`},
		{name: "qaReplyTimeoutSeconds bool", json: `{"agents": {"qaReplyTimeoutSeconds": false}}`},
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			if _, err := parseAgentsConfig([]byte(tc.json), "cli-settings.json"); err == nil {
				t.Fatalf("parseAgentsConfig(%s) error = nil, want error", tc.json)
			}
		})
	}
}

func TestAgentsConfig_PublicProductHygiene(t *testing.T) {
	files := []string{
		"agents_config.go",
		"agents_identity.go",
		"agents_identity_windows.go",
		"agents_activity.go",
		"agents_deliver_windows.go",
		"agents_qa.go",
	}
	forbiddenTokens := []string{
		strings.Join([]string{"sza", "unified", "rules"}, "-"),
		strings.Join([]string{"SZA", "AGENT", "ID"}, "_"),
		strings.Join([]string{"FMS", "AGENT", "ID"}, "_"),
		strings.Join([]string{"AGENT", "CHAT"}, "-"),
		strings.Join([]string{"CLAUDE", "CODE", "SESSION", "ID"}, "_"),
		strings.Join([]string{"FastMedia", "Sorter"}, ""),
		strings.Join([]string{"Streams", "Player"}, ""),
		strings.Join([]string{"Cyr", "Flip"}, ""),
		strings.Join([]string{"OneClick", "Runner"}, ""),
	}
	drivePathRx := regexp.MustCompile(`(?i)(?:^|[^a-z0-9_])[a-z]:(?:\\|/)`)

	for _, name := range files {
		raw, err := os.ReadFile(name)
		if err != nil {
			t.Fatalf("read %s: %v", name, err)
		}
		text := string(raw)
		low := strings.ToLower(text)
		for _, tok := range forbiddenTokens {
			if strings.Contains(low, strings.ToLower(tok)) {
				t.Fatalf("%s contains forbidden token %q", name, tok)
			}
		}
		if loc := drivePathRx.FindString(text); loc != "" {
			t.Fatalf("%s contains hardcoded drive path fragment %q", name, loc)
		}
	}
}
