package sessionhost

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func TestParseConfig_MissingOrNullSessions(t *testing.T) {
	cases := []struct {
		name string
		body string
	}{
		{"empty object", `{}`},
		{"other keys only", `{"historyLimit": 25}`},
		{"null sessions", `{"sessions": null}`},
		{"utf8 bom without sessions", "\xEF\xBB\xBF" + `{"historyLimit": 5}`},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			cfg, err := ParseConfig([]byte(tc.body), "cli-settings.json")
			if err != nil {
				t.Fatalf("unexpected error: %v", err)
			}
			if cfg.Present {
				t.Fatalf("expected Present=false")
			}
			if cfg.Enabled {
				t.Fatalf("expected Enabled=false by default")
			}
			if cfg.MaxSessions != DefaultMaxSessions {
				t.Fatalf("MaxSessions = %d, want %d", cfg.MaxSessions, DefaultMaxSessions)
			}
			if cfg.MaxDepth != DefaultMaxDepth {
				t.Fatalf("MaxDepth = %d, want %d", cfg.MaxDepth, DefaultMaxDepth)
			}
			if cfg.IdleShutdownSeconds != DefaultIdleShutdownSeconds {
				t.Fatalf("IdleShutdownSeconds = %d, want %d", cfg.IdleShutdownSeconds, DefaultIdleShutdownSeconds)
			}
			if len(cfg.Profiles) != 0 {
				t.Fatalf("expected empty Profiles, got %d", len(cfg.Profiles))
			}
		})
	}
}

func TestLoadConfig_RespectsStateDirAndMissingFile(t *testing.T) {
	dir := t.TempDir()
	t.Setenv("FILEDO_STATE_DIR", dir)

	cfg, err := LoadConfig()
	if err != nil {
		t.Fatalf("missing file should return default disabled config, got err: %v", err)
	}
	wantPath := filepath.Join(dir, CLISettingsFileName)
	if !strings.EqualFold(cfg.Path, wantPath) {
		t.Fatalf("cfg.Path = %q, want %q", cfg.Path, wantPath)
	}
	if cfg.Enabled || cfg.Present {
		t.Fatalf("expected disabled/absent config, got enabled=%v present=%v", cfg.Enabled, cfg.Present)
	}

	raw := `{
		"sessions": {
			"enabled": true,
			"maxSessions": 4,
			"maxDepth": 1,
			"idleShutdownSeconds": 120,
			"profiles": {
				"worker": {
					"program": "worker.exe",
					"args": ["--mode", "stdio"],
					"protocol": "raw-stdio",
					"model": "default-model",
					"envAllow": ["LOG_LEVEL", "log_level", "FEATURE_FLAG"],
					"envStrip": ["STRIP_ME", "strip_me"],
					"initTimeoutSeconds": 45
				}
			}
		}
	}`
	if err := os.WriteFile(wantPath, []byte(raw), 0o600); err != nil {
		t.Fatalf("write settings: %v", err)
	}

	cfg, err = LoadConfig()
	if err != nil {
		t.Fatalf("LoadConfig failed: %v", err)
	}
	if !cfg.Present || !cfg.Enabled {
		t.Fatalf("expected present and enabled, got present=%v enabled=%v", cfg.Present, cfg.Enabled)
	}
	if cfg.MaxSessions != 4 || cfg.MaxDepth != 1 || cfg.IdleShutdownSeconds != 120 {
		t.Fatalf("unexpected bounds: maxSessions=%d maxDepth=%d idle=%d", cfg.MaxSessions, cfg.MaxDepth, cfg.IdleShutdownSeconds)
	}
	prof, ok := cfg.LookupProfile("WORKER")
	if !ok {
		t.Fatalf("expected case-insensitive lookup for WORKER")
	}
	if prof.Program != "worker.exe" || prof.Protocol != ProtocolRawStdio || prof.Model != "default-model" || prof.InitTimeoutSeconds != 45 {
		t.Fatalf("unexpected profile: %+v", prof)
	}
	if len(prof.EnvAllow) != 2 {
		t.Fatalf("expected deduplicated EnvAllow len 2, got %v", prof.EnvAllow)
	}
	if len(prof.EnvStrip) != 1 {
		t.Fatalf("expected deduplicated EnvStrip len 1, got %v", prof.EnvStrip)
	}
}

func TestParseConfig_AllFourProtocolsAndBOMCaseFold(t *testing.T) {
	raw := "\xEF\xBB\xBF" + `{
		"Sessions": {
			"Enabled": true,
			"Profiles": {
				"p-stream": {"Program": "a.exe", "Protocol": "CLAUDE-STREAM-JSON"},
				"p-rpc":    {"Program": "b.exe", "Protocol": "codex-app-server"},
				"p-acp":    {"Program": "c.exe", "Protocol": "acp-stdio"},
				"p-raw":    {"Program": "d.exe", "Protocol": "raw-stdio"}
			}
		}
	}`
	cfg, err := ParseConfig([]byte(raw), "settings.json")
	if err != nil {
		t.Fatalf("ParseConfig failed: %v", err)
	}
	want := map[string]Protocol{
		"p-stream": ProtocolClaudeStreamJSON,
		"p-rpc":    ProtocolCodexAppServer,
		"p-acp":    ProtocolACPStdio,
		"p-raw":    ProtocolRawStdio,
	}
	for name, proto := range want {
		p, ok := cfg.LookupProfile(name)
		if !ok {
			t.Fatalf("missing profile %q", name)
		}
		if p.Protocol != proto {
			t.Fatalf("profile %q protocol = %q, want %q", name, p.Protocol, proto)
		}
		if p.InitTimeoutSeconds != DefaultInitTimeoutSeconds {
			t.Fatalf("profile %q default initTimeoutSeconds = %d, want %d", name, p.InitTimeoutSeconds, DefaultInitTimeoutSeconds)
		}
	}
	names := cfg.ProfileNames()
	if strings.Join(names, ",") != "p-acp,p-raw,p-rpc,p-stream" {
		t.Fatalf("unexpected sorted profile names: %v", names)
	}
}

func TestParseConfig_RejectsInvalidConfigs(t *testing.T) {
	cases := []struct {
		name string
		body string
		want string
	}{
		{
			name: "invalid root",
			body: `[]`,
			want: "expected a JSON object",
		},
		{
			name: "sessions not object",
			body: `{"sessions": true}`,
			want: "expected a JSON object",
		},
		{
			name: "enabled not bool",
			body: `{"sessions": {"enabled": "yes"}}`,
			want: "expected a boolean",
		},
		{
			name: "maxSessions zero",
			body: `{"sessions": {"maxSessions": 0}}`,
			want: "maxSessions",
		},
		{
			name: "maxSessions too high",
			body: `{"sessions": {"maxSessions": 65}}`,
			want: "maxSessions",
		},
		{
			name: "maxDepth negative",
			body: `{"sessions": {"maxDepth": -1}}`,
			want: "maxDepth",
		},
		{
			name: "maxDepth too high",
			body: `{"sessions": {"maxDepth": 11}}`,
			want: "maxDepth",
		},
		{
			name: "idleShutdownSeconds negative",
			body: `{"sessions": {"idleShutdownSeconds": -5}}`,
			want: "idleShutdownSeconds",
		},
		{
			name: "idleShutdownSeconds too high",
			body: `{"sessions": {"idleShutdownSeconds": 86401}}`,
			want: "idleShutdownSeconds",
		},
		{
			name: "duplicate profile ignoring case",
			body: `{"sessions": {"profiles": {"Alpha": {"program": "a.exe", "protocol": "raw-stdio"}, "alpha": {"program": "b.exe", "protocol": "raw-stdio"}}}}`,
			want: "duplicate session profile name",
		},
		{
			name: "invalid profile name leading dash",
			body: `{"sessions": {"profiles": {"-bad": {"program": "a.exe", "protocol": "raw-stdio"}}}}`,
			want: "invalid session profile name",
		},
		{
			name: "invalid protocol",
			body: `{"sessions": {"profiles": {"p": {"program": "a.exe", "protocol": "telnet"}}}}`,
			want: "protocol",
		},
		{
			name: "missing program",
			body: `{"sessions": {"profiles": {"p": {"protocol": "raw-stdio"}}}}`,
			want: "program",
		},
		{
			name: "control char in program",
			body: `{"sessions": {"profiles": {"p": {"program": "a\nb.exe", "protocol": "raw-stdio"}}}}`,
			want: "control characters",
		},
		{
			name: "control char in args",
			body: `{"sessions": {"profiles": {"p": {"program": "a.exe", "args": ["ok\r\n"], "protocol": "raw-stdio"}}}}`,
			want: "control characters",
		},
		{
			name: "control char in model",
			body: `{"sessions": {"profiles": {"p": {"program": "a.exe", "model": "m\t1", "protocol": "raw-stdio"}}}}`,
			want: "control characters",
		},
		{
			name: "credential key in sessions",
			body: `{"sessions": {"apiKey": "nope"}}`,
			want: "credential field",
		},
		{
			name: "password key in profile",
			body: `{"sessions": {"profiles": {"p": {"program": "a.exe", "protocol": "raw-stdio", "password": "x"}}}}`,
			want: "credential field",
		},
		{
			name: "token key in profile",
			body: `{"sessions": {"profiles": {"p": {"program": "a.exe", "protocol": "raw-stdio", "token": "x"}}}}`,
			want: "credential field",
		},
		{
			name: "embedded env map in profile",
			body: `{"sessions": {"profiles": {"p": {"program": "a.exe", "protocol": "raw-stdio", "env": {"A": "1"}}}}}`,
			want: "embedded",
		},
		{
			name: "host owned envAllow session id",
			body: `{"sessions": {"profiles": {"p": {"program": "a.exe", "protocol": "raw-stdio", "envAllow": ["FILEDO_SESSION_ID"]}}}}`,
			want: "host-owned",
		},
		{
			name: "host owned envAllow session depth lowercase",
			body: `{"sessions": {"profiles": {"p": {"program": "a.exe", "protocol": "raw-stdio", "envAllow": ["filedo_session_depth"]}}}}`,
			want: "host-owned",
		},
		{
			name: "invalid envAllow key",
			body: `{"sessions": {"profiles": {"p": {"program": "a.exe", "protocol": "raw-stdio", "envAllow": ["1BAD"]}}}}`,
			want: "must start with an ASCII letter or underscore",
		},
		{
			name: "initTimeoutSeconds too high",
			body: `{"sessions": {"profiles": {"p": {"program": "a.exe", "protocol": "raw-stdio", "initTimeoutSeconds": 601}}}}`,
			want: "initTimeoutSeconds",
		},
		{
			name: "slots not object",
			body: `{"sessions": {"slots": ["all"]}}`,
			want: "sessions.slots",
		},
		{
			name: "slot limit zero",
			body: `{"sessions": {"slots": {"all": 0}}}`,
			want: "must be between 1",
		},
		{
			name: "slot limit negative",
			body: `{"sessions": {"slots": {"all": -2}}}`,
			want: "must be between 1",
		},
		{
			name: "slot limit float",
			body: `{"sessions": {"slots": {"all": 1.5}}}`,
			want: "expected an integer",
		},
		{
			name: "slot limit too high",
			body: `{"sessions": {"slots": {"all": 1025}}}`,
			want: "must be between 1",
		},
		{
			name: "duplicate slot ignoring case",
			body: `{"sessions": {"slots": {"Build": 1, "build": 2}}}`,
			want: "duplicate session slot name",
		},
		{
			name: "invalid slot name leading dash",
			body: `{"sessions": {"slots": {"-bad": 1}}}`,
			want: "invalid session slot name",
		},
		{
			name: "negative minFreeMemoryMB",
			body: `{"sessions": {"minFreeMemoryMB": -10}}`,
			want: "minFreeMemoryMB",
		},
		{
			name: "float minFreeMemoryMB",
			body: `{"sessions": {"minFreeMemoryMB": 512.5}}`,
			want: "minFreeMemoryMB",
		},
		{
			name: "defaultSlotWaitSeconds exceeds maxSlotWaitSeconds",
			body: `{"sessions": {"defaultSlotWaitSeconds": 60, "maxSlotWaitSeconds": 30}}`,
			want: "defaultSlotWaitSeconds",
		},
		{
			name: "maxSlotWaitSeconds too high",
			body: `{"sessions": {"maxSlotWaitSeconds": 301}}`,
			want: "maxSlotWaitSeconds",
		},
		{
			name: "profile references unknown slot",
			body: `{"sessions": {"slots": {"all": 2}, "profiles": {"p": {"program": "a.exe", "protocol": "raw-stdio", "slots": ["missing"]}}}}`,
			want: "unknown slot",
		},
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			cfg, err := ParseConfig([]byte(tc.body), "settings.json")
			if err == nil {
				t.Fatalf("expected error containing %q, got nil", tc.want)
			}
			if !strings.Contains(err.Error(), tc.want) {
				t.Fatalf("error = %q, want substring %q", err.Error(), tc.want)
			}
			if cfg.Enabled {
				t.Fatalf("failed parse must return Enabled=false")
			}
		})
	}
}

func TestParseConfig_SlotsMemoryFloorAndHelpers(t *testing.T) {
	raw := `{
		"sessions": {
			"enabled": true,
			"minFreeMemoryMB": 2048,
			"defaultSlotWaitSeconds": 10,
			"maxSlotWaitSeconds": 120,
			"slots": {
				"All": 4,
				"build": 1,
				"tool-a": 2
			},
			"profiles": {
				"worker": {
					"program": "worker.exe",
					"protocol": "raw-stdio",
					"slots": ["all", "TOOL-A", "All"]
				}
			}
		}
	}`
	cfg, err := ParseConfig([]byte(raw), "cli-settings.json")
	if err != nil {
		t.Fatalf("ParseConfig failed: %v", err)
	}
	if cfg.MinFreeMemoryMB != 2048 {
		t.Fatalf("MinFreeMemoryMB = %d, want 2048", cfg.MinFreeMemoryMB)
	}
	if cfg.DefaultSlotWaitSeconds != 10 || cfg.MaxSlotWaitSeconds != 120 {
		t.Fatalf("unexpected wait bounds: default=%d max=%d", cfg.DefaultSlotWaitSeconds, cfg.MaxSlotWaitSeconds)
	}
	names := cfg.SlotNames()
	if strings.Join(names, ",") != "All,build,tool-a" {
		t.Fatalf("SlotNames = %v, want [All build tool-a]", names)
	}
	canon, lim, ok := cfg.LookupSlot("ALL")
	if !ok || canon != "All" || lim != 4 {
		t.Fatalf("LookupSlot(ALL) = (%q, %d, %v), want (All, 4, true)", canon, lim, ok)
	}
	prof, ok := cfg.LookupProfile("worker")
	if !ok {
		t.Fatalf("missing profile worker")
	}
	if strings.Join(prof.Slots, ",") != "All,tool-a" {
		t.Fatalf("prof.Slots = %v, want [All tool-a]", prof.Slots)
	}
	resolved, err := cfg.ResolveRequestedSlots(prof, []string{"BUILD", "all"})
	if err != nil {
		t.Fatalf("ResolveRequestedSlots failed: %v", err)
	}
	if strings.Join(resolved, ",") != "All,build,tool-a" {
		t.Fatalf("resolved = %v, want [All build tool-a]", resolved)
	}
	if _, err := cfg.ResolveRequestedSlots(prof, []string{"nope"}); err == nil || !strings.Contains(err.Error(), "unknown slot") {
		t.Fatalf("expected unknown slot error, got %v", err)
	}

	if got := cfg.ClampSlotWait(nil); got.Seconds() != 10 {
		t.Fatalf("ClampSlotWait(nil) = %v, want 10s", got)
	}
	neg := -5
	if got := cfg.ClampSlotWait(&neg); got != 0 {
		t.Fatalf("ClampSlotWait(-5) = %v, want 0s", got)
	}
	huge := 999
	if got := cfg.ClampSlotWait(&huge); got.Seconds() != 120 {
		t.Fatalf("ClampSlotWait(999) = %v, want 120s", got)
	}
}
