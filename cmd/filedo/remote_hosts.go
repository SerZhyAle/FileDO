package main

import (
	"bytes"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"sort"
	"strings"
	"unicode"

	"filedo/statedir"
)

const (
	cliSettingsFileName   = "cli-settings.json"
	remoteHostKindWindows = "windows"
	remoteHostKindAndroid = "android"

	defaultDevicesProbeTimeoutMs  = 2500
	minDevicesProbeTimeoutMs      = 500
	maxDevicesProbeTimeoutMs      = 15000
	defaultDevicesCacheTTLSeconds = 5
	minDevicesCacheTTLSeconds     = 0
	maxDevicesCacheTTLSeconds     = 60

	defaultDevicesHolderEnv                   = "FILEDO_DEVICE_HOLDER"
	defaultDevicesDeadOwnerGraceSeconds       = 0
	minDevicesDeadOwnerGraceSeconds           = 0
	maxDevicesDeadOwnerGraceSeconds           = 3600
	defaultDevicesLegacyDeadOwnerGraceMinutes = 10
	minDevicesLegacyDeadOwnerGraceMinutes     = 1
	maxDevicesLegacyDeadOwnerGraceMinutes     = 120
	defaultDevicesSessionStaleMinutes         = 45
	minDevicesSessionStaleMinutes             = 5
	maxDevicesSessionStaleMinutes             = 480
	defaultDevicesLeaseCeilingMinutes         = 120
	minDevicesLeaseCeilingMinutes             = 15
	maxDevicesLeaseCeilingMinutes             = 1440
	devicesForeignHostPolicyWarn              = "warn"
	devicesForeignHostPolicyRefuse            = "refuse"
)

// remoteDevicesConfig holds optional device-discovery and lease-store settings
// from the top-level "devices" object in cli-settings.json.
type remoteDevicesConfig struct {
	LeasesDir                   string `json:"leasesDir,omitempty"`
	ProbeTimeoutMs              int    `json:"probeTimeoutMs"`
	CacheTTLSeconds             int    `json:"cacheTtlSeconds"`
	HolderEnv                   string `json:"holderEnv,omitempty"`
	DeadOwnerGraceSeconds       int    `json:"deadOwnerGraceSeconds"`
	LegacyDeadOwnerGraceMinutes int    `json:"legacyDeadOwnerGraceMinutes"`
	SessionStaleMinutes         int    `json:"sessionStaleMinutes"`
	LeaseCeilingMinutes         int    `json:"leaseCeilingMinutes"`
	ForeignHostPolicy           string `json:"foreignHostPolicy"`
}

func defaultRemoteDevicesConfig() remoteDevicesConfig {
	return remoteDevicesConfig{
		ProbeTimeoutMs:              defaultDevicesProbeTimeoutMs,
		CacheTTLSeconds:             defaultDevicesCacheTTLSeconds,
		HolderEnv:                   defaultDevicesHolderEnv,
		DeadOwnerGraceSeconds:       defaultDevicesDeadOwnerGraceSeconds,
		LegacyDeadOwnerGraceMinutes: defaultDevicesLegacyDeadOwnerGraceMinutes,
		SessionStaleMinutes:         defaultDevicesSessionStaleMinutes,
		LeaseCeilingMinutes:         defaultDevicesLeaseCeilingMinutes,
		ForeignHostPolicy:           devicesForeignHostPolicyWarn,
	}
}

func (c remoteDevicesConfig) withLeaseDefaults() remoteDevicesConfig {
	if strings.TrimSpace(c.HolderEnv) == "" {
		c.HolderEnv = defaultDevicesHolderEnv
	}
	c.DeadOwnerGraceSeconds = clampInt(c.DeadOwnerGraceSeconds, minDevicesDeadOwnerGraceSeconds, maxDevicesDeadOwnerGraceSeconds)
	if c.LegacyDeadOwnerGraceMinutes <= 0 {
		c.LegacyDeadOwnerGraceMinutes = defaultDevicesLegacyDeadOwnerGraceMinutes
	} else {
		c.LegacyDeadOwnerGraceMinutes = clampInt(c.LegacyDeadOwnerGraceMinutes, minDevicesLegacyDeadOwnerGraceMinutes, maxDevicesLegacyDeadOwnerGraceMinutes)
	}
	if c.SessionStaleMinutes <= 0 {
		c.SessionStaleMinutes = defaultDevicesSessionStaleMinutes
	} else {
		c.SessionStaleMinutes = clampInt(c.SessionStaleMinutes, minDevicesSessionStaleMinutes, maxDevicesSessionStaleMinutes)
	}
	if c.LeaseCeilingMinutes <= 0 {
		c.LeaseCeilingMinutes = defaultDevicesLeaseCeilingMinutes
	} else {
		c.LeaseCeilingMinutes = clampInt(c.LeaseCeilingMinutes, minDevicesLeaseCeilingMinutes, maxDevicesLeaseCeilingMinutes)
	}
	policy := strings.ToLower(strings.TrimSpace(c.ForeignHostPolicy))
	if policy != devicesForeignHostPolicyRefuse {
		policy = devicesForeignHostPolicyWarn
	}
	c.ForeignHostPolicy = policy
	return c
}

// remoteHost describes one user-configured remote computer or Android device
// in cli-settings.json. FileDO ships no built-in host names and never stores
// or accepts passwords.
type remoteHost struct {
	Name     string   `json:"name"`
	SSH      string   `json:"ssh,omitempty"`
	Serial   string   `json:"serial,omitempty"`
	AVD      string   `json:"avd,omitempty"`
	LeaseKey string   `json:"leaseKey,omitempty"`
	ReadOnly []string `json:"readOnly,omitempty"`
	Kind     string   `json:"kind,omitempty"`
}

// remoteHostsConfig holds the validated settings loaded from one cli-settings.json path.
type remoteHostsConfig struct {
	Path    string
	ADBPath string
	Devices remoteDevicesConfig
	Hosts   []remoteHost
}

func cliSettingsPath() (string, error) {
	root, err := statedir.Dir()
	if err != nil {
		return "", err
	}
	return filepath.Join(root, cliSettingsFileName), nil
}

// loadRemoteHosts reads and validates the "hosts" array from cli-settings.json
// inside FileDO's state folder (honoring FILEDO_STATE_DIR). A missing file or
// absent/empty "hosts" returns an empty list with no error.
func loadRemoteHosts() (remoteHostsConfig, error) {
	path, err := cliSettingsPath()
	if err != nil {
		return remoteHostsConfig{}, err
	}
	data, err := statedir.ReadFile(path)
	if errors.Is(err, os.ErrNotExist) {
		return remoteHostsConfig{Path: path, Devices: defaultRemoteDevicesConfig()}, nil
	}
	if err != nil {
		return remoteHostsConfig{Path: path, Devices: defaultRemoteDevicesConfig()}, fmt.Errorf("cannot read %s: %w", path, err)
	}
	return parseRemoteHosts(data, path)
}

// lookupRemoteHost loads cli-settings.json and looks up name case-insensitively.
func lookupRemoteHost(name string) (remoteHost, error) {
	cfg, err := loadRemoteHosts()
	if err != nil {
		return remoteHost{}, err
	}
	return cfg.lookup(name)
}

// resolveRemoteTarget loads cli-settings.json and resolves rawHost as
// "adb:<serial>", bare "adb", or a configured host name.
func resolveRemoteTarget(rawHost string) (remoteHost, error) {
	cfg, err := loadRemoteHosts()
	if err != nil {
		return remoteHost{}, err
	}
	return cfg.resolveHost(rawHost)
}

// resolveHost resolves rawHost against this config:
//   - "adb:<serial>" (case-insensitive prefix): returns an Android target for
//     that serial and merges ReadOnly folders from any matching Android entry.
//   - "adb" (case-insensitive exact): returns an Android target with empty
//     Serial for single-device selection.
//   - Anything else: case-insensitive lookup among configured host names.
func (c remoteHostsConfig) resolveHost(rawHost string) (remoteHost, error) {
	want := strings.TrimSpace(rawHost)
	if len(want) >= 4 && strings.EqualFold(want[:4], "adb:") {
		serial := want[4:]
		if err := validateADBSerial(serial); err != nil {
			return remoteHost{}, fmt.Errorf("invalid Android serial in %q: %w", want, err)
		}
		return remoteHost{
			Name:     "adb:" + serial,
			Kind:     remoteHostKindAndroid,
			Serial:   serial,
			ReadOnly: c.mergeAndroidReadOnly(serial, nil),
		}, nil
	}
	if strings.EqualFold(want, "adb") {
		return remoteHost{
			Name: "adb",
			Kind: remoteHostKindAndroid,
		}, nil
	}
	return c.lookup(want)
}

// mergeAndroidReadOnly returns the deduplicated union of base and every
// configured kind:"android" entry's ReadOnly list whose Serial matches serial.
func (c remoteHostsConfig) mergeAndroidReadOnly(serial string, base []string) []string {
	var out []string
	var seen map[string]struct{}
	add := func(dir string) {
		if seen == nil {
			seen = make(map[string]struct{}, len(base)+4)
		}
		if _, exists := seen[dir]; exists {
			return
		}
		seen[dir] = struct{}{}
		out = append(out, dir)
	}
	for _, dir := range base {
		add(dir)
	}
	if serial != "" {
		for _, h := range c.Hosts {
			if h.Kind == remoteHostKindAndroid && h.Serial != "" && h.Serial == serial {
				for _, dir := range h.ReadOnly {
					add(dir)
				}
			}
		}
	}
	return out
}

// lookup finds a configured host by name (case-insensitive) or returns a clear
// error naming the requested host and listing all configured names (or stating
// that none are configured and naming cli-settings.json and adb:<serial>).
func (c remoteHostsConfig) lookup(name string) (remoteHost, error) {
	want := strings.TrimSpace(name)
	if len(c.Hosts) == 0 {
		if want == "" {
			return remoteHost{}, fmt.Errorf("no remote computers are configured; add a \"hosts\" entry in %s (or use \"adb:<serial>\" for an Android device)", c.Path)
		}
		return remoteHost{}, fmt.Errorf("no remote computers are configured (requested %q); add a \"hosts\" entry in %s (or use \"adb:<serial>\" for an Android device)", want, c.Path)
	}
	if want == "" {
		return remoteHost{}, fmt.Errorf("remote computer name must not be empty; configured hosts in %s: %s (or use \"adb:<serial>\" for an Android device)", c.Path, c.sortedNames())
	}
	for _, h := range c.Hosts {
		if strings.EqualFold(h.Name, want) {
			return h, nil
		}
	}
	return remoteHost{}, fmt.Errorf("unknown remote computer %q; configured hosts in %s: %s (or use \"adb:<serial>\" for an Android device)", want, c.Path, c.sortedNames())
}

func (c remoteHostsConfig) sortedNames() string {
	names := make([]string, len(c.Hosts))
	for i, h := range c.Hosts {
		names[i] = h.Name
	}
	sort.Strings(names)
	return strings.Join(names, ", ")
}

func parseRemoteHosts(data []byte, path string) (remoteHostsConfig, error) {
	cfg := remoteHostsConfig{
		Path:    path,
		Devices: defaultRemoteDevicesConfig(),
	}
	trimmed := bytes.TrimSpace(bytes.TrimPrefix(data, []byte{0xEF, 0xBB, 0xBF}))
	if len(trimmed) == 0 || trimmed[0] != '{' {
		return cfg, fmt.Errorf("invalid remote host settings in %s: expected a JSON object", path)
	}
	var root map[string]json.RawMessage
	if err := json.Unmarshal(trimmed, &root); err != nil {
		return cfg, fmt.Errorf("invalid remote host settings in %s: %w", path, err)
	}
	if rawADBPath, hasADBPath := lookupJSONKeyFold(root, "adbPath"); hasADBPath {
		ra := bytes.TrimSpace(rawADBPath)
		if len(ra) > 0 && !bytes.Equal(ra, []byte("null")) {
			adbPath, err := parseJSONStringField(ra, fmt.Sprintf("adbPath in %s", path))
			if err != nil {
				return cfg, err
			}
			if hasControlChar(adbPath) {
				return cfg, fmt.Errorf("adbPath in %s must not contain control characters", path)
			}
			cfg.ADBPath = strings.TrimSpace(adbPath)
		}
	}
	if rawDevices, hasDevices := lookupJSONKeyFold(root, "devices"); hasDevices {
		devicesCfg, err := parseRemoteDevicesConfig(rawDevices, path)
		if err != nil {
			return cfg, err
		}
		cfg.Devices = devicesCfg
	}
	rawHosts, ok := lookupJSONKeyFold(root, "hosts")
	if !ok {
		return cfg, nil
	}
	rawHostsTrim := bytes.TrimSpace(rawHosts)
	if len(rawHostsTrim) == 0 || bytes.Equal(rawHostsTrim, []byte("null")) {
		return cfg, nil
	}
	var items []json.RawMessage
	if err := json.Unmarshal(rawHostsTrim, &items); err != nil {
		return cfg, fmt.Errorf("invalid \"hosts\" in %s: expected an array of host objects", path)
	}
	if len(items) == 0 {
		return cfg, nil
	}
	seen := make(map[string]string, len(items))
	hosts := make([]remoteHost, 0, len(items))
	for i, rawItem := range items {
		h, err := parseRemoteHostEntry(rawItem, i, path)
		if err != nil {
			return cfg, err
		}
		key := strings.ToLower(h.Name)
		if prev, dup := seen[key]; dup {
			return cfg, fmt.Errorf("duplicate remote host name %q in %s (hosts[%d] conflicts with %q); host names must be unique ignoring case", h.Name, path, i, prev)
		}
		seen[key] = h.Name
		hosts = append(hosts, h)
	}
	cfg.Hosts = hosts
	return cfg, nil
}

func parseRemoteHostEntry(raw json.RawMessage, index int, path string) (remoteHost, error) {
	trimmed := bytes.TrimSpace(raw)
	if len(trimmed) == 0 || trimmed[0] != '{' {
		return remoteHost{}, fmt.Errorf("invalid hosts[%d] in %s: expected a JSON object", index, path)
	}
	var fields map[string]json.RawMessage
	if err := json.Unmarshal(trimmed, &fields); err != nil {
		return remoteHost{}, fmt.Errorf("invalid hosts[%d] in %s: %w", index, path, err)
	}
	// Reject any password or credential-bearing key before reading values so
	// secrets are never stored, used, or echoed in error messages.
	for k := range fields {
		if isForbiddenRemoteHostField(k) {
			return remoteHost{}, fmt.Errorf("hosts[%d] in %s must not contain credential field %q; key sign-in only", index, path, k)
		}
	}

	rawName, hasName := lookupJSONKeyFold(fields, "name")
	if !hasName {
		return remoteHost{}, fmt.Errorf("hosts[%d] in %s is missing required \"name\" field", index, path)
	}
	name, err := parseJSONStringField(rawName, fmt.Sprintf("hosts[%d].name in %s", index, path))
	if err != nil {
		return remoteHost{}, err
	}
	name = strings.TrimSpace(name)
	if name == "" {
		return remoteHost{}, fmt.Errorf("hosts[%d].name in %s must not be empty", index, path)
	}
	if hasControlChar(name) {
		return remoteHost{}, fmt.Errorf("hosts[%d].name in %s must not contain control characters", index, path)
	}

	kind := remoteHostKindWindows
	if rawKind, hasKind := lookupJSONKeyFold(fields, "kind"); hasKind {
		rk := bytes.TrimSpace(rawKind)
		if len(rk) > 0 && !bytes.Equal(rk, []byte("null")) {
			ks, err := parseJSONStringField(rk, fmt.Sprintf("host %q kind in %s", name, path))
			if err != nil {
				return remoteHost{}, err
			}
			ks = strings.ToLower(strings.TrimSpace(ks))
			if ks != "" {
				if ks != remoteHostKindWindows && ks != remoteHostKindAndroid {
					return remoteHost{}, fmt.Errorf("invalid kind %q for host %q in %s; expected %q or %q", ks, name, path, remoteHostKindWindows, remoteHostKindAndroid)
				}
				kind = ks
			}
		}
	}

	rawSSH, hasSSH := lookupJSONKeyFold(fields, "ssh")
	rawSerial, hasSerial := lookupJSONKeyFold(fields, "serial")
	rawAVD, hasAVD := lookupJSONKeyFold(fields, "avd")
	rawLeaseKey, hasLeaseKey := lookupJSONKeyFold(fields, "leaseKey")

	var sshTarget string
	var serial string
	var avd string
	var leaseKey string
	if hasLeaseKey {
		rl := bytes.TrimSpace(rawLeaseKey)
		if len(rl) > 0 && !bytes.Equal(rl, []byte("null")) {
			parsed, err := parseJSONStringField(rl, fmt.Sprintf("host %q leaseKey in %s", name, path))
			if err != nil {
				return remoteHost{}, err
			}
			if hasControlChar(parsed) {
				return remoteHost{}, fmt.Errorf("host %q leaseKey in %s must not contain control characters", name, path)
			}
			parsed = strings.TrimSpace(parsed)
			if parsed == "" {
				return remoteHost{}, fmt.Errorf("host %q leaseKey in %s must not be empty when set", name, path)
			}
			leaseKey = parsed
		}
	}
	if kind == remoteHostKindAndroid {
		if hasSSH {
			return remoteHost{}, fmt.Errorf("host %q (hosts[%d]) in %s has kind %q and must not contain \"ssh\"; use optional \"serial\" instead", name, index, path, remoteHostKindAndroid)
		}
		if hasSerial {
			rs := bytes.TrimSpace(rawSerial)
			if len(rs) > 0 && !bytes.Equal(rs, []byte("null")) {
				s, err := parseJSONStringField(rs, fmt.Sprintf("host %q serial in %s", name, path))
				if err != nil {
					return remoteHost{}, err
				}
				if err := validateADBSerial(s); err != nil {
					return remoteHost{}, fmt.Errorf("invalid serial for host %q in %s: %w", name, path, err)
				}
				serial = s
			}
		}
		if hasAVD {
			ra := bytes.TrimSpace(rawAVD)
			if len(ra) > 0 && !bytes.Equal(ra, []byte("null")) {
				parsed, err := parseJSONStringField(ra, fmt.Sprintf("host %q avd in %s", name, path))
				if err != nil {
					return remoteHost{}, err
				}
				if hasControlChar(parsed) {
					return remoteHost{}, fmt.Errorf("host %q avd in %s must not contain control characters", name, path)
				}
				parsed = strings.TrimSpace(parsed)
				if parsed == "" {
					return remoteHost{}, fmt.Errorf("host %q avd in %s must not be empty when set", name, path)
				}
				avd = parsed
			}
		}
	} else {
		if hasSerial {
			return remoteHost{}, fmt.Errorf("host %q (hosts[%d]) in %s has kind %q and must not contain \"serial\"; \"serial\" is only valid for kind %q", name, index, path, remoteHostKindWindows, remoteHostKindAndroid)
		}
		if hasAVD {
			return remoteHost{}, fmt.Errorf("host %q (hosts[%d]) in %s has kind %q and must not contain \"avd\"; \"avd\" is only valid for kind %q", name, index, path, remoteHostKindWindows, remoteHostKindAndroid)
		}
		if !hasSSH {
			return remoteHost{}, fmt.Errorf("host %q (hosts[%d]) in %s is missing required \"ssh\" field", name, index, path)
		}
		parsedSSH, err := parseJSONStringField(rawSSH, fmt.Sprintf("host %q ssh in %s", name, path))
		if err != nil {
			return remoteHost{}, err
		}
		if err := validateRemoteSSHTarget(parsedSSH); err != nil {
			return remoteHost{}, fmt.Errorf("invalid ssh target for host %q in %s: %w", name, path, err)
		}
		sshTarget = parsedSSH
	}

	var readOnly []string
	if rawRO, hasRO := lookupJSONKeyFold(fields, "readOnly"); hasRO {
		rr := bytes.TrimSpace(rawRO)
		if len(rr) > 0 && !bytes.Equal(rr, []byte("null")) {
			var list []json.RawMessage
			if err := json.Unmarshal(rr, &list); err != nil {
				return remoteHost{}, fmt.Errorf("invalid readOnly for host %q in %s: expected an array of folder path strings", name, path)
			}
			if len(list) > 0 {
				readOnly = make([]string, 0, len(list))
				for j, rawDir := range list {
					dir, err := parseJSONStringField(rawDir, fmt.Sprintf("host %q readOnly[%d] in %s", name, j, path))
					if err != nil {
						return remoteHost{}, err
					}
					if hasControlChar(dir) {
						return remoteHost{}, fmt.Errorf("host %q readOnly[%d] in %s must not contain control characters", name, j, path)
					}
					dir = strings.TrimSpace(dir)
					if dir == "" {
						return remoteHost{}, fmt.Errorf("host %q readOnly[%d] in %s must not be empty", name, j, path)
					}
					if kind == remoteHostKindAndroid && !strings.HasPrefix(dir, "/") {
						return remoteHost{}, fmt.Errorf("host %q readOnly[%d] in %s must start with \"/\" for kind %q", name, j, path, remoteHostKindAndroid)
					}
					readOnly = append(readOnly, dir)
				}
			}
		}
	}

	return remoteHost{
		Name:     name,
		SSH:      sshTarget,
		Serial:   serial,
		AVD:      avd,
		LeaseKey: leaseKey,
		ReadOnly: readOnly,
		Kind:     kind,
	}, nil
}

func parseRemoteDevicesConfig(raw json.RawMessage, path string) (remoteDevicesConfig, error) {
	cfg := defaultRemoteDevicesConfig()
	trimmed := bytes.TrimSpace(raw)
	if len(trimmed) == 0 || bytes.Equal(trimmed, []byte("null")) {
		return cfg, nil
	}
	if trimmed[0] != '{' {
		return cfg, fmt.Errorf("invalid \"devices\" in %s: expected a JSON object", path)
	}
	var fields map[string]json.RawMessage
	if err := json.Unmarshal(trimmed, &fields); err != nil {
		return cfg, fmt.Errorf("invalid \"devices\" in %s: %w", path, err)
	}
	for k := range fields {
		if isForbiddenRemoteHostField(k) {
			return cfg, fmt.Errorf("\"devices\" in %s must not contain credential field %q; key sign-in only", path, k)
		}
	}
	if rawDir, hasDir := lookupJSONKeyFold(fields, "leasesDir"); hasDir {
		rd := bytes.TrimSpace(rawDir)
		if len(rd) > 0 && !bytes.Equal(rd, []byte("null")) {
			dir, err := parseJSONStringField(rd, fmt.Sprintf("devices.leasesDir in %s", path))
			if err != nil {
				return cfg, err
			}
			if hasControlChar(dir) {
				return cfg, fmt.Errorf("devices.leasesDir in %s must not contain control characters", path)
			}
			dir = strings.TrimSpace(dir)
			if dir == "" {
				return cfg, fmt.Errorf("devices.leasesDir in %s must not be empty when set", path)
			}
			cfg.LeasesDir = dir
		}
	}
	if rawTimeout, hasTimeout := lookupJSONKeyFold(fields, "probeTimeoutMs"); hasTimeout {
		rt := bytes.TrimSpace(rawTimeout)
		if len(rt) > 0 && !bytes.Equal(rt, []byte("null")) {
			val, err := parseJSONIntField(rt, fmt.Sprintf("devices.probeTimeoutMs in %s", path))
			if err != nil {
				return cfg, err
			}
			cfg.ProbeTimeoutMs = clampInt(val, minDevicesProbeTimeoutMs, maxDevicesProbeTimeoutMs)
		}
	}
	if rawTTL, hasTTL := lookupJSONKeyFold(fields, "cacheTtlSeconds"); hasTTL {
		rt := bytes.TrimSpace(rawTTL)
		if len(rt) > 0 && !bytes.Equal(rt, []byte("null")) {
			val, err := parseJSONIntField(rt, fmt.Sprintf("devices.cacheTtlSeconds in %s", path))
			if err != nil {
				return cfg, err
			}
			cfg.CacheTTLSeconds = clampInt(val, minDevicesCacheTTLSeconds, maxDevicesCacheTTLSeconds)
		}
	}
	if rawHolderEnv, hasHolderEnv := lookupJSONKeyFold(fields, "holderEnv"); hasHolderEnv {
		rh := bytes.TrimSpace(rawHolderEnv)
		if len(rh) > 0 && !bytes.Equal(rh, []byte("null")) {
			name, err := parseAgentEnvNameField(rh, fmt.Sprintf("devices.holderEnv in %s", path))
			if err != nil {
				return cfg, err
			}
			cfg.HolderEnv = name
		}
	}
	if rawGrace, hasGrace := lookupJSONKeyFold(fields, "deadOwnerGraceSeconds"); hasGrace {
		rg := bytes.TrimSpace(rawGrace)
		if len(rg) > 0 && !bytes.Equal(rg, []byte("null")) {
			val, err := parseJSONIntField(rg, fmt.Sprintf("devices.deadOwnerGraceSeconds in %s", path))
			if err != nil {
				return cfg, err
			}
			cfg.DeadOwnerGraceSeconds = clampInt(val, minDevicesDeadOwnerGraceSeconds, maxDevicesDeadOwnerGraceSeconds)
		}
	}
	if rawLegacy, hasLegacy := lookupJSONKeyFold(fields, "legacyDeadOwnerGraceMinutes"); hasLegacy {
		rl := bytes.TrimSpace(rawLegacy)
		if len(rl) > 0 && !bytes.Equal(rl, []byte("null")) {
			val, err := parseJSONIntField(rl, fmt.Sprintf("devices.legacyDeadOwnerGraceMinutes in %s", path))
			if err != nil {
				return cfg, err
			}
			cfg.LegacyDeadOwnerGraceMinutes = clampInt(val, minDevicesLegacyDeadOwnerGraceMinutes, maxDevicesLegacyDeadOwnerGraceMinutes)
		}
	}
	if rawStale, hasStale := lookupJSONKeyFold(fields, "sessionStaleMinutes"); hasStale {
		rs := bytes.TrimSpace(rawStale)
		if len(rs) > 0 && !bytes.Equal(rs, []byte("null")) {
			val, err := parseJSONIntField(rs, fmt.Sprintf("devices.sessionStaleMinutes in %s", path))
			if err != nil {
				return cfg, err
			}
			cfg.SessionStaleMinutes = clampInt(val, minDevicesSessionStaleMinutes, maxDevicesSessionStaleMinutes)
		}
	}
	if rawCeiling, hasCeiling := lookupJSONKeyFold(fields, "leaseCeilingMinutes"); hasCeiling {
		rc := bytes.TrimSpace(rawCeiling)
		if len(rc) > 0 && !bytes.Equal(rc, []byte("null")) {
			val, err := parseJSONIntField(rc, fmt.Sprintf("devices.leaseCeilingMinutes in %s", path))
			if err != nil {
				return cfg, err
			}
			cfg.LeaseCeilingMinutes = clampInt(val, minDevicesLeaseCeilingMinutes, maxDevicesLeaseCeilingMinutes)
		}
	}
	if rawPolicy, hasPolicy := lookupJSONKeyFold(fields, "foreignHostPolicy"); hasPolicy {
		rp := bytes.TrimSpace(rawPolicy)
		if len(rp) > 0 && !bytes.Equal(rp, []byte("null")) {
			policy, err := parseJSONStringField(rp, fmt.Sprintf("devices.foreignHostPolicy in %s", path))
			if err != nil {
				return cfg, err
			}
			if hasControlChar(policy) {
				return cfg, fmt.Errorf("devices.foreignHostPolicy in %s must not contain control characters", path)
			}
			policy = strings.ToLower(strings.TrimSpace(policy))
			if policy != devicesForeignHostPolicyWarn && policy != devicesForeignHostPolicyRefuse {
				return cfg, fmt.Errorf("invalid devices.foreignHostPolicy %q in %s; expected %q or %q", policy, path, devicesForeignHostPolicyWarn, devicesForeignHostPolicyRefuse)
			}
			cfg.ForeignHostPolicy = policy
		}
	}
	return cfg, nil
}

func clampInt(val, lo, hi int) int {
	if val < lo {
		return lo
	}
	if val > hi {
		return hi
	}
	return val
}

func validateADBSerial(serial string) error {
	if serial == "" {
		return errors.New("must not be empty")
	}
	if strings.HasPrefix(serial, "-") {
		return errors.New("must not start with '-' (adb option injection is refused)")
	}
	for _, r := range serial {
		if unicode.IsControl(r) {
			return errors.New("must not contain control characters")
		}
		if unicode.IsSpace(r) {
			return errors.New("must not contain whitespace")
		}
	}
	return nil
}

func validateRemoteSSHTarget(target string) error {
	if target == "" || strings.TrimSpace(target) == "" {
		return errors.New("must not be empty")
	}
	if strings.HasPrefix(target, "-") {
		return errors.New("must not start with '-' (SSH option injection is refused)")
	}
	for _, r := range target {
		if unicode.IsControl(r) {
			return errors.New("must not contain control characters")
		}
		if unicode.IsSpace(r) {
			return errors.New("must not contain whitespace or embedded arguments")
		}
	}
	check := target
	if strings.HasPrefix(strings.ToLower(check), "ssh://") {
		check = check[len("ssh://"):]
	}
	if at := strings.IndexByte(check, '@'); at >= 0 && strings.ContainsRune(check[:at], ':') {
		return errors.New("must not contain an embedded password; key sign-in only")
	}
	return nil
}

func isForbiddenRemoteHostField(key string) bool {
	norm := strings.ReplaceAll(strings.ToLower(strings.TrimSpace(key)), "-", "_")
	switch norm {
	case "pass", "pwd", "token", "apikey", "api_key", "privatekey", "private_key",
		"auth", "authorization", "ssh_pass", "ssh_key_pass":
		return true
	}
	for _, sub := range []string{"password", "passwd", "passphrase", "secret", "credential", "sshpass"} {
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
