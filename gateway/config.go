// Package gateway holds the pure-Go foundation for FileDO's resident per-user
// MCP/engine gateway: read-only opt-in configuration, private local Windows
// named pipe naming and verification, versioned NDJSON IPC framing, and soft
// memory budget monitoring with deterministic cache trimming.
//
// It deliberately provides no API to write cli-settings.json or enable the
// gateway programmatically so callers cannot opt in on the owner's behalf.
package gateway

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
	"time"

	"filedo/statedir"
)

const (
	// CLISettingsFileName is the settings file inside FileDO's state directory.
	CLISettingsFileName = "cli-settings.json"

	// DefaultMemoryBudgetMB is the default soft process memory budget in MiB.
	DefaultMemoryBudgetMB = 512
	// MinMemoryBudgetMB is the lower bound accepted for memoryBudgetMB.
	MinMemoryBudgetMB = 64
	// MaxMemoryBudgetMB is the upper bound accepted for memoryBudgetMB.
	MaxMemoryBudgetMB = 16384

	// DefaultMaxCacheEntries is the default shared cache entry ceiling.
	DefaultMaxCacheEntries = 4096
	// MinMaxCacheEntries is the lower bound accepted for maxCacheEntries.
	MinMaxCacheEntries = 128
	// MaxMaxCacheEntries is the upper bound accepted for maxCacheEntries.
	MaxMaxCacheEntries = 262144

	// DefaultMaxIdleSpares is the default idle spare worker ceiling.
	DefaultMaxIdleSpares = 2
	// MinMaxIdleSpares is the lower bound accepted for maxIdleSpares.
	MinMaxIdleSpares = 0
	// MaxMaxIdleSpares is the upper bound accepted for maxIdleSpares.
	MaxMaxIdleSpares = 16

	// DefaultMaxConcurrentCalls is the default concurrent gateway call ceiling.
	DefaultMaxConcurrentCalls = 32
	// MinMaxConcurrentCalls is the lower bound accepted for maxConcurrentCalls.
	MinMaxConcurrentCalls = 1
	// MaxMaxConcurrentCalls is the upper bound accepted for maxConcurrentCalls.
	MaxMaxConcurrentCalls = 128

	// DefaultIdleShutdownSeconds is the default idle shutdown timeout in seconds.
	DefaultIdleShutdownSeconds = 300
	// MinIdleShutdownSeconds is the lower bound accepted for idleShutdownSeconds (0 = disabled).
	MinIdleShutdownSeconds = 0
	// MaxIdleShutdownSeconds is the upper bound accepted for idleShutdownSeconds.
	MaxIdleShutdownSeconds = 86400
)

// Config holds the validated read-only "gateway" section loaded from
// cli-settings.json.
type Config struct {
	Path                string
	Present             bool
	Enabled             bool
	MemoryBudgetMB      int
	MaxCacheEntries     int
	MaxIdleSpares       int
	MaxConcurrentCalls  int
	IdleShutdownSeconds int
}

// ConfigSnapshot is the JSON-safe summary of gateway configuration reported in
// status payloads.
type ConfigSnapshot struct {
	Enabled             bool `json:"enabled"`
	MemoryBudgetMB      int  `json:"memoryBudgetMB"`
	MaxCacheEntries     int  `json:"maxCacheEntries"`
	MaxIdleSpares       int  `json:"maxIdleSpares"`
	MaxConcurrentCalls  int  `json:"maxConcurrentCalls"`
	IdleShutdownSeconds int  `json:"idleShutdownSeconds"`
}

// Snapshot returns a JSON-serializable view of c.
func (c Config) Snapshot() ConfigSnapshot {
	return ConfigSnapshot{
		Enabled:             c.Enabled,
		MemoryBudgetMB:      c.MemoryBudgetMB,
		MaxCacheEntries:     c.MaxCacheEntries,
		MaxIdleSpares:       c.MaxIdleSpares,
		MaxConcurrentCalls:  c.MaxConcurrentCalls,
		IdleShutdownSeconds: c.IdleShutdownSeconds,
	}
}

// MemoryBudgetBytes returns the configured soft memory budget in bytes.
func (c Config) MemoryBudgetBytes() uint64 {
	mb := c.MemoryBudgetMB
	if mb <= 0 {
		mb = DefaultMemoryBudgetMB
	}
	return uint64(mb) * 1024 * 1024
}

// IdleShutdown returns the configured idle shutdown duration, or 0 when disabled.
func (c Config) IdleShutdown() time.Duration {
	if c.IdleShutdownSeconds <= 0 {
		return 0
	}
	return time.Duration(c.IdleShutdownSeconds) * time.Second
}

// DefaultConfig returns the safe default configuration with the gateway off.
func DefaultConfig(path string) Config {
	return Config{
		Path:                path,
		Present:             false,
		Enabled:             false,
		MemoryBudgetMB:      DefaultMemoryBudgetMB,
		MaxCacheEntries:     DefaultMaxCacheEntries,
		MaxIdleSpares:       DefaultMaxIdleSpares,
		MaxConcurrentCalls:  DefaultMaxConcurrentCalls,
		IdleShutdownSeconds: DefaultIdleShutdownSeconds,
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

// LoadConfig reads and validates the optional top-level "gateway" object from
// cli-settings.json inside FileDO's state directory (honoring FILEDO_STATE_DIR).
// A missing file or missing/null "gateway" object returns disabled defaults with
// a nil error. Any read or parse failure fails closed with Enabled=false.
func LoadConfig() (Config, error) {
	path, err := SettingsPath()
	if err != nil {
		return DefaultConfig(""), err
	}
	return LoadConfigFromPath(path)
}

// LoadConfigFromPath reads and validates the optional top-level "gateway"
// object from path. Failures always return DefaultConfig(path) with Enabled=false.
func LoadConfigFromPath(path string) (Config, error) {
	data, err := statedir.ReadFile(path)
	if errors.Is(err, os.ErrNotExist) {
		return DefaultConfig(path), nil
	}
	if err != nil {
		return DefaultConfig(path), fmt.Errorf("cannot read %s: %w", path, err)
	}
	return ParseConfig(data, path)
}

// ParseConfig parses and validates the optional top-level "gateway" object from
// raw cli-settings.json bytes. It fails closed on malformed JSON, invalid types,
// duplicate folded keys within "gateway", or out-of-range bounds, returning
// DefaultConfig(path) (Enabled=false) alongside the error.
func ParseConfig(data []byte, path string) (Config, error) {
	cfg := DefaultConfig(path)
	trimmed := bytes.TrimSpace(bytes.TrimPrefix(data, []byte{0xEF, 0xBB, 0xBF}))
	if len(trimmed) == 0 || trimmed[0] != '{' {
		return cfg, fmt.Errorf("invalid gateway settings in %s: expected a JSON object", path)
	}
	var root map[string]json.RawMessage
	if err := json.Unmarshal(trimmed, &root); err != nil {
		return cfg, fmt.Errorf("invalid gateway settings in %s: %w", path, err)
	}
	if err := ensureSingleFoldedKey(root, "gateway", path); err != nil {
		return DefaultConfig(path), err
	}
	rawGateway, ok := lookupJSONKeyFold(root, "gateway")
	if !ok {
		return cfg, nil
	}
	rawTrim := bytes.TrimSpace(rawGateway)
	if len(rawTrim) == 0 || bytes.Equal(rawTrim, []byte("null")) {
		return cfg, nil
	}
	if rawTrim[0] != '{' {
		return DefaultConfig(path), fmt.Errorf("invalid \"gateway\" in %s: expected a JSON object", path)
	}

	var fields map[string]json.RawMessage
	if err := json.Unmarshal(rawTrim, &fields); err != nil {
		return DefaultConfig(path), fmt.Errorf("invalid \"gateway\" in %s: %w", path, err)
	}
	seen := make(map[string]string, len(fields))
	for k := range fields {
		norm := strings.ToLower(k)
		if prev, dup := seen[norm]; dup {
			return DefaultConfig(path), fmt.Errorf("duplicate key %q in \"gateway\" of %s (conflicts with %q)", k, path, prev)
		}
		seen[norm] = k
	}

	cfg.Present = true

	if rawEnabled, has := lookupJSONKeyFold(fields, "enabled"); has {
		re := bytes.TrimSpace(rawEnabled)
		if len(re) > 0 && !bytes.Equal(re, []byte("null")) {
			if !bytes.Equal(re, []byte("true")) && !bytes.Equal(re, []byte("false")) {
				return DefaultConfig(path), fmt.Errorf("invalid gateway.enabled in %s: expected a boolean", path)
			}
			cfg.Enabled = bytes.Equal(re, []byte("true"))
		}
	}

	if v, has, err := parseOptionalBoundedInt(fields, "memoryBudgetMB", MinMemoryBudgetMB, MaxMemoryBudgetMB, path); err != nil {
		return DefaultConfig(path), err
	} else if has {
		cfg.MemoryBudgetMB = v
	}

	if v, has, err := parseOptionalBoundedInt(fields, "maxCacheEntries", MinMaxCacheEntries, MaxMaxCacheEntries, path); err != nil {
		return DefaultConfig(path), err
	} else if has {
		cfg.MaxCacheEntries = v
	}

	if v, has, err := parseOptionalBoundedInt(fields, "maxIdleSpares", MinMaxIdleSpares, MaxMaxIdleSpares, path); err != nil {
		return DefaultConfig(path), err
	} else if has {
		cfg.MaxIdleSpares = v
	}

	if v, has, err := parseOptionalBoundedInt(fields, "maxConcurrentCalls", MinMaxConcurrentCalls, MaxMaxConcurrentCalls, path); err != nil {
		return DefaultConfig(path), err
	} else if has {
		cfg.MaxConcurrentCalls = v
	}

	if v, has, err := parseOptionalBoundedInt(fields, "idleShutdownSeconds", MinIdleShutdownSeconds, MaxIdleShutdownSeconds, path); err != nil {
		return DefaultConfig(path), err
	} else if has {
		cfg.IdleShutdownSeconds = v
	}

	return cfg, nil
}

func ensureSingleFoldedKey(m map[string]json.RawMessage, target, path string) error {
	var first string
	for k := range m {
		if strings.EqualFold(k, target) {
			if first != "" {
				return fmt.Errorf("duplicate top-level key %q in %s (conflicts with %q)", k, path, first)
			}
			first = k
		}
	}
	return nil
}

func lookupJSONKeyFold(m map[string]json.RawMessage, key string) (json.RawMessage, bool) {
	if v, ok := m[key]; ok {
		return v, true
	}
	for k, v := range m {
		if strings.EqualFold(k, key) {
			return v, true
		}
	}
	return nil, false
}

func parseOptionalBoundedInt(fields map[string]json.RawMessage, key string, minVal, maxVal int, path string) (int, bool, error) {
	raw, ok := lookupJSONKeyFold(fields, key)
	if !ok {
		return 0, false, nil
	}
	trimmed := bytes.TrimSpace(raw)
	if len(trimmed) == 0 || bytes.Equal(trimmed, []byte("null")) {
		return 0, false, nil
	}
	v, err := parseStrictInt(trimmed, minVal, maxVal, fmt.Sprintf("gateway.%s in %s", key, path))
	if err != nil {
		return 0, false, err
	}
	return v, true, nil
}

func parseStrictInt(raw []byte, minVal, maxVal int, label string) (int, error) {
	s := string(bytes.TrimSpace(raw))
	if s == "" || strings.ContainsAny(s, ".eE\"tfn[{") {
		return 0, fmt.Errorf("invalid %s: expected an integer", label)
	}
	v, err := strconv.ParseInt(s, 10, 64)
	if err != nil {
		return 0, fmt.Errorf("invalid %s: expected an integer", label)
	}
	if v < math.MinInt || v > math.MaxInt {
		return 0, fmt.Errorf("invalid %s: integer out of range", label)
	}
	n := int(v)
	if n < minVal || n > maxVal {
		return 0, fmt.Errorf("invalid %s: value %d must be between %d and %d", label, n, minVal, maxVal)
	}
	return n, nil
}
