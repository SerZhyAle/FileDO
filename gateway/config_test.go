package gateway

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"filedo/statedir"
)

func TestConfigDefaultsAndMissingFile(t *testing.T) {
	dir := t.TempDir()
	path := filepath.Join(dir, CLISettingsFileName)

	cfg, err := LoadConfigFromPath(path)
	if err != nil {
		t.Fatalf("LoadConfigFromPath(missing) unexpected error: %v", err)
	}
	if cfg.Enabled || cfg.Present {
		t.Fatalf("expected disabled absent config, got %+v", cfg)
	}
	if cfg.MemoryBudgetMB != DefaultMemoryBudgetMB ||
		cfg.MaxCacheEntries != DefaultMaxCacheEntries ||
		cfg.MaxIdleSpares != DefaultMaxIdleSpares ||
		cfg.MaxConcurrentCalls != DefaultMaxConcurrentCalls ||
		cfg.IdleShutdownSeconds != DefaultIdleShutdownSeconds {
		t.Fatalf("unexpected defaults: %+v", cfg)
	}
	if cfg.MemoryBudgetBytes() != uint64(DefaultMemoryBudgetMB)*1024*1024 {
		t.Fatalf("unexpected MemoryBudgetBytes: %d", cfg.MemoryBudgetBytes())
	}
	if cfg.IdleShutdown() != time.Duration(DefaultIdleShutdownSeconds)*time.Second {
		t.Fatalf("unexpected IdleShutdown: %v", cfg.IdleShutdown())
	}

	for name, body := range map[string]string{
		"absent gateway": `{"sessions":{"enabled":false},"hosts":[]}`,
		"null gateway":   `{"gateway":null}`,
	} {
		t.Run(name, func(t *testing.T) {
			got, err := ParseConfig([]byte(body), path)
			if err != nil {
				t.Fatalf("ParseConfig(%s) unexpected error: %v", name, err)
			}
			if got.Enabled || got.Present {
				t.Fatalf("expected disabled absent config for %s, got %+v", name, got)
			}
		})
	}
}

func TestConfigValidParsingBOMAndBounds(t *testing.T) {
	raw := append([]byte{0xEF, 0xBB, 0xBF}, []byte(`{
		"hosts": [{"name":"box"}],
		"Gateway": {
			"Enabled": true,
			"memorybudgetmb": 64,
			"MAXCACHEENTRIES": 262144,
			"maxIdleSpares": 0,
			"maxConcurrentCalls": 128,
			"idleShutdownSeconds": 0
		}
	}`)...)
	cfg, err := ParseConfig(raw, "cli-settings.json")
	if err != nil {
		t.Fatalf("ParseConfig unexpected error: %v", err)
	}
	if !cfg.Present || !cfg.Enabled {
		t.Fatalf("expected Present=true Enabled=true, got %+v", cfg)
	}
	if cfg.MemoryBudgetMB != 64 ||
		cfg.MaxCacheEntries != 262144 ||
		cfg.MaxIdleSpares != 0 ||
		cfg.MaxConcurrentCalls != 128 ||
		cfg.IdleShutdownSeconds != 0 {
		t.Fatalf("unexpected parsed bounds: %+v", cfg)
	}
	if cfg.IdleShutdown() != 0 {
		t.Fatalf("expected IdleShutdown()==0 when idleShutdownSeconds==0, got %v", cfg.IdleShutdown())
	}

	snap := cfg.Snapshot()
	if !snap.Enabled || snap.MemoryBudgetMB != 64 || snap.MaxCacheEntries != 262144 {
		t.Fatalf("unexpected snapshot: %+v", snap)
	}
	if snap.IdleShutdownSeconds != 0 || snap.MaxIdleSpares != 0 || snap.MaxConcurrentCalls != 128 {
		t.Fatalf("unexpected snapshot fields: %+v", snap)
	}
}

func TestConfigNullFieldsKeepDefaults(t *testing.T) {
	raw := []byte(`{"gateway":{"enabled":null,"memoryBudgetMB":null,"maxCacheEntries":null,"maxIdleSpares":null,"maxConcurrentCalls":null,"idleShutdownSeconds":null}}`)
	cfg, err := ParseConfig(raw, "cli-settings.json")
	if err != nil {
		t.Fatalf("unexpected error: %v", err)
	}
	if !cfg.Present || cfg.Enabled {
		t.Fatalf("expected Present=true Enabled=false, got %+v", cfg)
	}
	if cfg.MemoryBudgetMB != DefaultMemoryBudgetMB || cfg.MaxCacheEntries != DefaultMaxCacheEntries ||
		cfg.MaxIdleSpares != DefaultMaxIdleSpares || cfg.MaxConcurrentCalls != DefaultMaxConcurrentCalls ||
		cfg.IdleShutdownSeconds != DefaultIdleShutdownSeconds {
		t.Fatalf("expected defaults for null fields, got %+v", cfg)
	}
}

func TestConfigFailClosedCases(t *testing.T) {
	cases := []struct {
		name string
		body string
		want string
	}{
		{"invalid json", `{broken`, "invalid gateway settings"},
		{"empty", `   `, "expected a JSON object"},
		{"array root", `[]`, "expected a JSON object"},
		{"non-object gateway", `{"gateway":true}`, "expected a JSON object"},
		{"dup top-level gateway", `{"gateway":{},"Gateway":{}}`, "duplicate top-level key"},
		{"dup folded field", `{"gateway":{"enabled":true,"Enabled":false}}`, "duplicate key"},
		{"enabled string", `{"gateway":{"enabled":"true"}}`, "gateway.enabled"},
		{"enabled int", `{"gateway":{"enabled":1}}`, "gateway.enabled"},
		{"memoryBudget float", `{"gateway":{"enabled":true,"memoryBudgetMB":512.0}}`, "memoryBudgetMB"},
		{"memoryBudget exp", `{"gateway":{"enabled":true,"memoryBudgetMB":1e3}}`, "memoryBudgetMB"},
		{"memoryBudget string", `{"gateway":{"enabled":true,"memoryBudgetMB":"512"}}`, "memoryBudgetMB"},
		{"memoryBudget too low", `{"gateway":{"enabled":true,"memoryBudgetMB":63}}`, "between 64 and 16384"},
		{"memoryBudget too high", `{"gateway":{"enabled":true,"memoryBudgetMB":16385}}`, "between 64 and 16384"},
		{"maxCacheEntries too low", `{"gateway":{"enabled":true,"maxCacheEntries":127}}`, "between 128 and 262144"},
		{"maxCacheEntries too high", `{"gateway":{"enabled":true,"maxCacheEntries":262145}}`, "between 128 and 262144"},
		{"maxIdleSpares too low", `{"gateway":{"enabled":true,"maxIdleSpares":-1}}`, "between 0 and 16"},
		{"maxIdleSpares too high", `{"gateway":{"enabled":true,"maxIdleSpares":17}}`, "between 0 and 16"},
		{"maxConcurrentCalls too low", `{"gateway":{"enabled":true,"maxConcurrentCalls":0}}`, "between 1 and 128"},
		{"maxConcurrentCalls too high", `{"gateway":{"enabled":true,"maxConcurrentCalls":129}}`, "between 1 and 128"},
		{"idleShutdownSeconds too low", `{"gateway":{"enabled":true,"idleShutdownSeconds":-1}}`, "between 0 and 86400"},
		{"idleShutdownSeconds too high", `{"gateway":{"enabled":true,"idleShutdownSeconds":86401}}`, "between 0 and 86400"},
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			cfg, err := ParseConfig([]byte(tc.body), "cli-settings.json")
			if err == nil {
				t.Fatalf("expected error for %s, got cfg=%+v", tc.name, cfg)
			}
			if !strings.Contains(err.Error(), tc.want) {
				t.Fatalf("error %q does not contain %q", err.Error(), tc.want)
			}
			if cfg.Enabled {
				t.Fatalf("fail-closed violated: Enabled must be false on error, got %+v", cfg)
			}
			if cfg.MemoryBudgetMB != DefaultMemoryBudgetMB {
				t.Fatalf("expected defaults on error, got %+v", cfg)
			}
		})
	}
}

func TestLoadConfigHonorsStateDirOverride(t *testing.T) {
	dir := t.TempDir()
	t.Setenv(statedir.EnvOverride, dir)

	p := filepath.Join(dir, CLISettingsFileName)
	if err := os.WriteFile(p, []byte(`{"gateway":{"enabled":true,"memoryBudgetMB":1024,"maxIdleSpares":4}}`), 0o600); err != nil {
		t.Fatalf("write cli-settings.json: %v", err)
	}
	cfg, err := LoadConfig()
	if err != nil {
		t.Fatalf("LoadConfig unexpected error: %v", err)
	}
	if !cfg.Enabled || cfg.MemoryBudgetMB != 1024 || cfg.MaxIdleSpares != 4 {
		t.Fatalf("unexpected loaded config: %+v", cfg)
	}
	if filepath.Clean(cfg.Path) != filepath.Clean(p) {
		t.Fatalf("expected path %q, got %q", p, cfg.Path)
	}
}
