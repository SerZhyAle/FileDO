package main

import (
	"os"
	"path/filepath"
	"strings"
	"testing"

	"filedo/statedir"
)

func isolateRemoteHostsState(t *testing.T) string {
	t.Helper()
	dir := t.TempDir()
	t.Setenv(statedir.EnvOverride, dir)
	return dir
}

func writeCLISettings(t *testing.T, dir, content string) string {
	t.Helper()
	p := filepath.Join(dir, cliSettingsFileName)
	if err := os.WriteFile(p, []byte(content), 0o600); err != nil {
		t.Fatal(err)
	}
	return p
}

func TestRemoteHosts_AbsentSettingsFile(t *testing.T) {
	dir := isolateRemoteHostsState(t)
	cfg, err := loadRemoteHosts()
	if err != nil {
		t.Fatalf("loadRemoteHosts() error = %v, want nil", err)
	}
	if len(cfg.Hosts) != 0 {
		t.Fatalf("got %d hosts, want 0", len(cfg.Hosts))
	}
	wantPath := filepath.Join(dir, cliSettingsFileName)
	if cfg.Path != wantPath {
		t.Fatalf("cfg.Path = %q, want %q", cfg.Path, wantPath)
	}
	_, err = lookupRemoteHost("box1")
	if err == nil {
		t.Fatal("lookupRemoteHost() error = nil, want error for empty config")
	}
	msg := err.Error()
	if !strings.Contains(msg, "no remote computers are configured") || !strings.Contains(msg, wantPath) || !strings.Contains(msg, "box1") {
		t.Fatalf("unexpected empty-config error: %q", msg)
	}
}

func TestRemoteHosts_AbsentNullAndEmptyHosts(t *testing.T) {
	cases := []struct {
		name string
		json string
	}{
		{name: "absent", json: `{"historyLimit": 50}`},
		{name: "null", json: `{"historyLimit": 50, "hosts": null}`},
		{name: "empty", json: `{"hosts": []}`},
		{name: "bom", json: "\xef\xbb\xbf" + `{"hosts": []}`},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			dir := isolateRemoteHostsState(t)
			writeCLISettings(t, dir, tc.json)
			cfg, err := loadRemoteHosts()
			if err != nil {
				t.Fatalf("loadRemoteHosts() error = %v, want nil", err)
			}
			if len(cfg.Hosts) != 0 {
				t.Fatalf("got %d hosts, want 0", len(cfg.Hosts))
			}
		})
	}
}

func TestRemoteHosts_ValidListAndCaseInsensitiveLookup(t *testing.T) {
	dir := isolateRemoteHostsState(t)
	writeCLISettings(t, dir, `{
		"historyLimit": 250,
		"hosts": [
			{
				"name": "BuildBox",
				"ssh": "admin@build-box.local",
				"readOnly": ["C:\\Windows", "D:\\Archive"]
			},
			{
				"name": "phone1",
				"serial": "emulator-5554",
				"kind": "Android",
				"readOnly": ["/sdcard/DCIM"],
				"futureField": "ignored-for-compat"
			}
		]
	}`)

	cfg, err := loadRemoteHosts()
	if err != nil {
		t.Fatalf("loadRemoteHosts() error = %v, want nil", err)
	}
	if len(cfg.Hosts) != 2 {
		t.Fatalf("got %d hosts, want 2", len(cfg.Hosts))
	}
	if cfg.Hosts[0].Kind != remoteHostKindWindows {
		t.Fatalf("default kind = %q, want %q", cfg.Hosts[0].Kind, remoteHostKindWindows)
	}
	if cfg.Hosts[1].Kind != remoteHostKindAndroid {
		t.Fatalf("explicit kind = %q, want %q", cfg.Hosts[1].Kind, remoteHostKindAndroid)
	}

	got, err := lookupRemoteHost("buildbox")
	if err != nil {
		t.Fatalf("lookupRemoteHost(buildbox) error = %v", err)
	}
	if got.Name != "BuildBox" || got.SSH != "admin@build-box.local" || len(got.ReadOnly) != 2 || got.ReadOnly[0] != `C:\Windows` || got.ReadOnly[1] != `D:\Archive` {
		t.Fatalf("unexpected host: %+v", got)
	}
}

func TestRemoteHosts_UnknownHostListsConfiguredNames(t *testing.T) {
	dir := isolateRemoteHostsState(t)
	p := writeCLISettings(t, dir, `{
		"hosts": [
			{"name": "zeta", "ssh": "zeta-host"},
			{"name": "alpha", "ssh": "alpha-host"}
		]
	}`)
	_, err := lookupRemoteHost("missing-box")
	if err == nil {
		t.Fatal("lookupRemoteHost(missing-box) error = nil, want error")
	}
	msg := err.Error()
	for _, want := range []string{"missing-box", "alpha", "zeta", "adb:<serial>", p} {
		if !strings.Contains(msg, want) {
			t.Fatalf("error %q missing %q", msg, want)
		}
	}
	if strings.Index(msg, "alpha") > strings.Index(msg, "zeta") {
		t.Fatalf("expected deterministic sorted host names in %q", msg)
	}
}

func TestRemoteHosts_NameValidation(t *testing.T) {
	cases := []struct {
		name string
		json string
		want string
	}{
		{name: "missing", json: `{"hosts": [{"ssh": "box"}]}`, want: "missing required \"name\""},
		{name: "empty", json: `{"hosts": [{"name": "   ", "ssh": "box"}]}`, want: "must not be empty"},
		{name: "control", json: `{"hosts": [{"name": "box\n1", "ssh": "box"}]}`, want: "control characters"},
		{name: "duplicate exact", json: `{"hosts": [{"name": "box", "ssh": "a"}, {"name": "box", "ssh": "b"}]}`, want: "duplicate remote host name"},
		{name: "duplicate case", json: `{"hosts": [{"name": "BuildBox", "ssh": "a"}, {"name": "buildbox", "ssh": "b"}]}`, want: "duplicate remote host name"},
		{name: "non-string", json: `{"hosts": [{"name": 42, "ssh": "a"}]}`, want: "expected a string"},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			dir := isolateRemoteHostsState(t)
			writeCLISettings(t, dir, tc.json)
			_, err := loadRemoteHosts()
			if err == nil {
				t.Fatalf("expected error containing %q, got nil", tc.want)
			}
			if !strings.Contains(err.Error(), tc.want) {
				t.Fatalf("error %q does not contain %q", err.Error(), tc.want)
			}
		})
	}
}

func TestRemoteHosts_SSHValidation(t *testing.T) {
	cases := []struct {
		name string
		ssh  string
		want string
	}{
		{name: "empty", ssh: "", want: "must not be empty"},
		{name: "whitespace only", ssh: "   ", want: "must not be empty"},
		{name: "leading dash", ssh: "-oProxyCommand=calc", want: "option injection"},
		{name: "double dash", ssh: "--", want: "option injection"},
		{name: "embedded space", ssh: "box -p 2222", want: "whitespace"},
		{name: "leading space", ssh: " box", want: "whitespace"},
		{name: "embedded tab", ssh: "box\targ", want: "control characters"},
		{name: "embedded newline", ssh: "box\nwhoami", want: "control characters"},
		{name: "embedded password", ssh: "user:hunter2@box", want: "embedded password"},
		{name: "uri embedded password", ssh: "ssh://user:hunter2@box", want: "embedded password"},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			if err := validateRemoteSSHTarget(tc.ssh); err == nil {
				t.Fatalf("validateRemoteSSHTarget(%q) = nil, want error containing %q", tc.ssh, tc.want)
			} else if !strings.Contains(err.Error(), tc.want) {
				t.Fatalf("error %q does not contain %q", err.Error(), tc.want)
			} else if strings.Contains(err.Error(), "hunter2") {
				t.Fatalf("error %q leaked password", err.Error())
			}
		})
	}

	valid := []string{"box", "user@box.example.com", "user@[::1]", "ssh://user@box.example.com:2222", "box_01-lab"}
	for _, s := range valid {
		if err := validateRemoteSSHTarget(s); err != nil {
			t.Fatalf("validateRemoteSSHTarget(%q) unexpected error: %v", s, err)
		}
	}
}

func TestRemoteHosts_RejectsPasswordAndCredentialFields(t *testing.T) {
	forbidden := []string{
		"password",
		"Password",
		"passwd",
		"passphrase",
		"pass",
		"pwd",
		"secret",
		"credential",
		"credentials",
		"token",
		"apiKey",
		"api-key",
		"privateKey",
		"private-key",
		"sshPassword",
		"sshpass",
		"auth",
	}
	for _, field := range forbidden {
		t.Run(field, func(t *testing.T) {
			dir := isolateRemoteHostsState(t)
			writeCLISettings(t, dir, `{"hosts":[{"name":"box","ssh":"box","`+field+`":"top-secret-value"}]}`)
			_, err := loadRemoteHosts()
			if err == nil {
				t.Fatalf("expected error rejecting credential field %q, got nil", field)
			}
			msg := err.Error()
			if !strings.Contains(msg, "key sign-in only") || strings.Contains(msg, "top-secret-value") {
				t.Fatalf("unexpected credential rejection error for %q: %q", field, msg)
			}
		})
	}
}

func TestRemoteHosts_KindAndReadOnlyAndMalformedValidation(t *testing.T) {
	cases := []struct {
		name string
		json string
		want string
	}{
		{name: "invalid kind", json: `{"hosts":[{"name":"box","ssh":"box","kind":"linux"}]}`, want: "invalid kind"},
		{name: "non-string kind", json: `{"hosts":[{"name":"box","ssh":"box","kind":123}]}`, want: "expected a string"},
		{name: "readOnly string", json: `{"hosts":[{"name":"box","ssh":"box","readOnly":"C:\\data"}]}`, want: "expected an array"},
		{name: "readOnly empty entry", json: `{"hosts":[{"name":"box","ssh":"box","readOnly":["  "]}]}`, want: "must not be empty"},
		{name: "readOnly control char", json: `{"hosts":[{"name":"box","ssh":"box","readOnly":["C:\\a\nb"]}]}`, want: "control characters"},
		{name: "hosts not array", json: `{"hosts":{}}`, want: "expected an array"},
		{name: "entry not object", json: `{"hosts":["box"]}`, want: "expected a JSON object"},
		{name: "root not object", json: `[]`, want: "expected a JSON object"},
		{name: "broken json", json: `{"hosts":[`, want: "invalid remote host settings"},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			dir := isolateRemoteHostsState(t)
			writeCLISettings(t, dir, tc.json)
			_, err := loadRemoteHosts()
			if err == nil {
				t.Fatalf("expected error containing %q, got nil", tc.want)
			}
			if !strings.Contains(err.Error(), tc.want) {
				t.Fatalf("error %q does not contain %q", err.Error(), tc.want)
			}
		})
	}
}

func TestRemoteHosts_StateDirIsolation(t *testing.T) {
	dirA := t.TempDir()
	dirB := t.TempDir()
	writeCLISettings(t, dirA, `{"hosts":[{"name":"boxA","ssh":"alias-a"}]}`)
	writeCLISettings(t, dirB, `{"hosts":[{"name":"boxB","ssh":"alias-b"}]}`)

	t.Setenv(statedir.EnvOverride, dirA)
	hA, err := lookupRemoteHost("boxA")
	if err != nil || hA.SSH != "alias-a" {
		t.Fatalf("dirA lookup(boxA) = (%+v, %v), want alias-a", hA, err)
	}
	if _, err := lookupRemoteHost("boxB"); err == nil {
		t.Fatal("dirA unexpectedly saw boxB from dirB")
	}

	t.Setenv(statedir.EnvOverride, dirB)
	hB, err := lookupRemoteHost("boxB")
	if err != nil || hB.SSH != "alias-b" {
		t.Fatalf("dirB lookup(boxB) = (%+v, %v), want alias-b", hB, err)
	}
	if _, err := lookupRemoteHost("boxA"); err == nil {
		t.Fatal("dirB unexpectedly saw boxA from dirA")
	}
}

func TestRemoteHosts_ADBPathValidation(t *testing.T) {
	dir := isolateRemoteHostsState(t)
	writeCLISettings(t, dir, `{"adbPath": "  C:\\Tools\\platform-tools\\adb.exe  "}`)
	cfg, err := loadRemoteHosts()
	if err != nil {
		t.Fatalf("loadRemoteHosts() error = %v", err)
	}
	if cfg.ADBPath != `C:\Tools\platform-tools\adb.exe` {
		t.Fatalf("ADBPath = %q, want trimmed path", cfg.ADBPath)
	}

	cases := []struct {
		name string
		json string
		want string
	}{
		{name: "null", json: `{"adbPath": null}`, want: ""},
		{name: "empty", json: `{"adbPath": "   "}`, want: ""},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			writeCLISettings(t, dir, tc.json)
			got, err := loadRemoteHosts()
			if err != nil {
				t.Fatalf("loadRemoteHosts() error = %v", err)
			}
			if got.ADBPath != tc.want {
				t.Fatalf("ADBPath = %q, want %q", got.ADBPath, tc.want)
			}
		})
	}

	bad := []struct {
		name string
		json string
		want string
	}{
		{name: "non-string", json: `{"adbPath": 42}`, want: "expected a string"},
		{name: "control char", json: `{"adbPath": "C:\\adb.exe\n--bad"}`, want: "control characters"},
	}
	for _, tc := range bad {
		t.Run(tc.name, func(t *testing.T) {
			writeCLISettings(t, dir, tc.json)
			if _, err := loadRemoteHosts(); err == nil || !strings.Contains(err.Error(), tc.want) {
				t.Fatalf("got err=%v, want containing %q", err, tc.want)
			}
		})
	}
}

func TestRemoteHosts_AndroidEntriesAndValidation(t *testing.T) {
	dir := isolateRemoteHostsState(t)
	writeCLISettings(t, dir, `{
		"hosts": [
			{"name": "pixel", "kind": "android"},
			{"name": "tablet", "kind": "Android", "serial": "192.168.1.20:5555", "readOnly": ["/sdcard/DCIM", "/sdcard/Documents"]},
			{"name": "winbox", "ssh": "win-alias"}
		]
	}`)
	cfg, err := loadRemoteHosts()
	if err != nil {
		t.Fatalf("loadRemoteHosts() error = %v", err)
	}
	if len(cfg.Hosts) != 3 {
		t.Fatalf("got %d hosts, want 3", len(cfg.Hosts))
	}
	if cfg.Hosts[0].Kind != remoteHostKindAndroid || cfg.Hosts[0].Serial != "" || cfg.Hosts[0].SSH != "" {
		t.Fatalf("unexpected pixel entry: %+v", cfg.Hosts[0])
	}
	if cfg.Hosts[1].Kind != remoteHostKindAndroid || cfg.Hosts[1].Serial != "192.168.1.20:5555" || len(cfg.Hosts[1].ReadOnly) != 2 {
		t.Fatalf("unexpected tablet entry: %+v", cfg.Hosts[1])
	}

	bad := []struct {
		name string
		json string
		want string
	}{
		{name: "android forbids ssh", json: `{"hosts":[{"name":"p","kind":"android","ssh":"alias"}]}`, want: "must not contain \"ssh\""},
		{name: "android forbids empty ssh key", json: `{"hosts":[{"name":"p","kind":"android","ssh":""}]}`, want: "must not contain \"ssh\""},
		{name: "windows forbids serial", json: `{"hosts":[{"name":"w","ssh":"alias","serial":"abc"}]}`, want: "must not contain \"serial\""},
		{name: "explicit windows forbids serial", json: `{"hosts":[{"name":"w","kind":"windows","ssh":"alias","serial":"abc"}]}`, want: "must not contain \"serial\""},
		{name: "android serial empty", json: `{"hosts":[{"name":"p","kind":"android","serial":""}]}`, want: "must not be empty"},
		{name: "android serial leading dash", json: `{"hosts":[{"name":"p","kind":"android","serial":"-s"}]}`, want: "must not start with '-'"},
		{name: "android serial whitespace", json: `{"hosts":[{"name":"p","kind":"android","serial":"abc def"}]}`, want: "whitespace"},
		{name: "android serial control", json: `{"hosts":[{"name":"p","kind":"android","serial":"abc\tdef"}]}`, want: "control characters"},
		{name: "android serial non-string", json: `{"hosts":[{"name":"p","kind":"android","serial":123}]}`, want: "expected a string"},
		{name: "android readOnly relative", json: `{"hosts":[{"name":"p","kind":"android","readOnly":["sdcard/DCIM"]}]}`, want: "must start with \"/\""},
		{name: "android readOnly windows path", json: `{"hosts":[{"name":"p","kind":"android","readOnly":["C:\\DCIM"]}]}`, want: "must start with \"/\""},
	}
	for _, tc := range bad {
		t.Run(tc.name, func(t *testing.T) {
			writeCLISettings(t, dir, tc.json)
			if _, err := loadRemoteHosts(); err == nil || !strings.Contains(err.Error(), tc.want) {
				t.Fatalf("got err=%v, want containing %q", err, tc.want)
			}
		})
	}
}

func TestRemoteHosts_ResolveRemoteTarget(t *testing.T) {
	dir := isolateRemoteHostsState(t)
	writeCLISettings(t, dir, `{
		"hosts": [
			{"name": "PhoneA", "kind": "android", "serial": "SER-1", "readOnly": ["/sdcard/DCIM", "/sdcard/Backups"]},
			{"name": "PhoneADup", "kind": "android", "serial": "SER-1", "readOnly": ["/sdcard/Backups", "/sdcard/Keys"]},
			{"name": "BuildBox", "ssh": "build-alias"}
		]
	}`)

	// adb:<serial> merges ReadOnly from every matching Android settings entry.
	got, err := resolveRemoteTarget("ADB:SER-1")
	if err != nil {
		t.Fatalf("resolveRemoteTarget(ADB:SER-1) error = %v", err)
	}
	if got.Kind != remoteHostKindAndroid || got.Serial != "SER-1" || got.Name != "adb:SER-1" {
		t.Fatalf("unexpected adb:<serial> host: %+v", got)
	}
	wantRO := "/sdcard/DCIM,/sdcard/Backups,/sdcard/Keys"
	if strings.Join(got.ReadOnly, ",") != wantRO {
		t.Fatalf("ReadOnly = %v, want %s", got.ReadOnly, wantRO)
	}

	// Unconfigured serial still resolves as Android with empty ReadOnly.
	got, err = resolveRemoteTarget("adb:emulator-5554")
	if err != nil {
		t.Fatalf("resolveRemoteTarget(adb:emulator-5554) error = %v", err)
	}
	if got.Kind != remoteHostKindAndroid || got.Serial != "emulator-5554" || len(got.ReadOnly) != 0 {
		t.Fatalf("unexpected unconfigured adb:<serial> host: %+v", got)
	}

	// Bare adb (case-insensitive) resolves with empty Serial.
	for _, raw := range []string{"adb", "ADB", "  Adb  "} {
		got, err = resolveRemoteTarget(raw)
		if err != nil {
			t.Fatalf("resolveRemoteTarget(%q) error = %v", raw, err)
		}
		if got.Kind != remoteHostKindAndroid || got.Serial != "" || got.Name != "adb" {
			t.Fatalf("resolveRemoteTarget(%q) = %+v", raw, got)
		}
	}

	// Named host lookup works for both Android and Windows entries.
	got, err = resolveRemoteTarget("phonea")
	if err != nil || got.Name != "PhoneA" || got.Kind != remoteHostKindAndroid || got.Serial != "SER-1" {
		t.Fatalf("resolveRemoteTarget(phonea) = (%+v, %v)", got, err)
	}
	got, err = resolveRemoteTarget("buildbox")
	if err != nil || got.Name != "BuildBox" || got.Kind != remoteHostKindWindows || got.SSH != "build-alias" {
		t.Fatalf("resolveRemoteTarget(buildbox) = (%+v, %v)", got, err)
	}

	// Invalid adb:<serial> values are rejected.
	for _, bad := range []string{"adb:", "adb:-s", "adb:a b", "adb:a\tb", "adb:a\nb"} {
		if _, err := resolveRemoteTarget(bad); err == nil {
			t.Fatalf("resolveRemoteTarget(%q) = nil, want error", bad)
		}
	}

	// Unknown named host mentions configured names, cli-settings.json, and adb:<serial>.
	_, err = resolveRemoteTarget("unknown-phone")
	if err == nil {
		t.Fatal("resolveRemoteTarget(unknown-phone) = nil, want error")
	}
	for _, want := range []string{"unknown-phone", "BuildBox", "PhoneA", "cli-settings.json", "adb:<serial>"} {
		if !strings.Contains(err.Error(), want) {
			t.Fatalf("error %q missing %q", err.Error(), want)
		}
	}
}

func TestRemoteHosts_DevicesConfigDefaultsAndWithoutHosts(t *testing.T) {
	// Absent settings file returns defaults.
	dir := isolateRemoteHostsState(t)
	cfg, err := loadRemoteHosts()
	if err != nil {
		t.Fatalf("loadRemoteHosts() error = %v", err)
	}
	if cfg.Devices.LeasesDir != "" || cfg.Devices.ProbeTimeoutMs != 2500 || cfg.Devices.CacheTTLSeconds != 5 {
		t.Fatalf("unexpected default devices config: %+v", cfg.Devices)
	}
	if cfg.Devices.HolderEnv != "FILEDO_DEVICE_HOLDER" ||
		cfg.Devices.DeadOwnerGraceSeconds != 0 ||
		cfg.Devices.LegacyDeadOwnerGraceMinutes != 10 ||
		cfg.Devices.SessionStaleMinutes != 45 ||
		cfg.Devices.LeaseCeilingMinutes != 120 ||
		cfg.Devices.ForeignHostPolicy != "warn" {
		t.Fatalf("unexpected default lease devices config: %+v", cfg.Devices)
	}

	// Absent, null, and empty devices objects return defaults.
	for _, tc := range []struct {
		name string
		json string
	}{
		{name: "absent", json: `{"hosts": []}`},
		{name: "null", json: `{"devices": null}`},
		{name: "empty", json: `{"devices": {}}`},
	} {
		t.Run(tc.name, func(t *testing.T) {
			writeCLISettings(t, dir, tc.json)
			got, err := loadRemoteHosts()
			if err != nil {
				t.Fatalf("loadRemoteHosts() error = %v", err)
			}
			if got.Devices.LeasesDir != "" || got.Devices.ProbeTimeoutMs != 2500 || got.Devices.CacheTTLSeconds != 5 {
				t.Fatalf("got %+v, want defaults", got.Devices)
			}
			if got.Devices.HolderEnv != "FILEDO_DEVICE_HOLDER" ||
				got.Devices.DeadOwnerGraceSeconds != 0 ||
				got.Devices.LegacyDeadOwnerGraceMinutes != 10 ||
				got.Devices.SessionStaleMinutes != 45 ||
				got.Devices.LeaseCeilingMinutes != 120 ||
				got.Devices.ForeignHostPolicy != "warn" {
				t.Fatalf("got lease defaults %+v, want defaults", got.Devices)
			}
		})
	}

	// Devices parses even when hosts is absent, and trims leasesDir.
	writeCLISettings(t, dir, `{
		"devices": {
			"leasesDir": "  C:\\leases\\store  ",
			"probeTimeoutMs": 4000,
			"cacheTtlSeconds": 12
		}
	}`)
	cfg, err = loadRemoteHosts()
	if err != nil {
		t.Fatalf("loadRemoteHosts() error = %v", err)
	}
	if cfg.Devices.LeasesDir != `C:\leases\store` || cfg.Devices.ProbeTimeoutMs != 4000 || cfg.Devices.CacheTTLSeconds != 12 {
		t.Fatalf("unexpected devices config: %+v", cfg.Devices)
	}
}

func TestRemoteHosts_DevicesConfigClampingAndValidation(t *testing.T) {
	dir := isolateRemoteHostsState(t)

	clampCases := []struct {
		name    string
		json    string
		wantDir string
		wantMs  int
		wantTTL int
	}{
		{name: "below min", json: `{"devices":{"probeTimeoutMs":100,"cacheTtlSeconds":-5}}`, wantMs: 500, wantTTL: 0},
		{name: "exact min", json: `{"devices":{"probeTimeoutMs":500,"cacheTtlSeconds":0}}`, wantMs: 500, wantTTL: 0},
		{name: "exact max", json: `{"devices":{"probeTimeoutMs":15000,"cacheTtlSeconds":60}}`, wantMs: 15000, wantTTL: 60},
		{name: "above max", json: `{"devices":{"probeTimeoutMs":99000,"cacheTtlSeconds":999}}`, wantMs: 15000, wantTTL: 60},
		{name: "null fields", json: `{"devices":{"leasesDir":null,"probeTimeoutMs":null,"cacheTtlSeconds":null}}`, wantMs: 2500, wantTTL: 5},
		{name: "case insensitive keys", json: `{"Devices":{"LeasesDir":"D:\\ld","ProbeTimeoutMS":1200,"CacheTTLSeconds":8}}`, wantDir: `D:\ld`, wantMs: 1200, wantTTL: 8},
	}
	for _, tc := range clampCases {
		t.Run(tc.name, func(t *testing.T) {
			writeCLISettings(t, dir, tc.json)
			cfg, err := loadRemoteHosts()
			if err != nil {
				t.Fatalf("loadRemoteHosts() error = %v", err)
			}
			if cfg.Devices.LeasesDir != tc.wantDir || cfg.Devices.ProbeTimeoutMs != tc.wantMs || cfg.Devices.CacheTTLSeconds != tc.wantTTL {
				t.Fatalf("got %+v, want dir=%q ms=%d ttl=%d", cfg.Devices, tc.wantDir, tc.wantMs, tc.wantTTL)
			}
		})
	}

	badCases := []struct {
		name string
		json string
		want string
	}{
		{name: "devices not object", json: `{"devices": []}`, want: "expected a JSON object"},
		{name: "leasesDir empty", json: `{"devices":{"leasesDir":"   "}}`, want: "must not be empty"},
		{name: "leasesDir control", json: `{"devices":{"leasesDir":"C:\\a\nb"}}`, want: "control characters"},
		{name: "leasesDir non-string", json: `{"devices":{"leasesDir":123}}`, want: "expected a string"},
		{name: "timeout string", json: `{"devices":{"probeTimeoutMs":"2500"}}`, want: "expected an integer"},
		{name: "timeout float", json: `{"devices":{"probeTimeoutMs":2500.5}}`, want: "expected an integer"},
		{name: "timeout sci", json: `{"devices":{"probeTimeoutMs":1e3}}`, want: "expected an integer"},
		{name: "timeout bool", json: `{"devices":{"probeTimeoutMs":true}}`, want: "expected an integer"},
		{name: "ttl string", json: `{"devices":{"cacheTtlSeconds":"5"}}`, want: "expected an integer"},
		{name: "ttl float", json: `{"devices":{"cacheTtlSeconds":5.2}}`, want: "expected an integer"},
		{name: "credential field", json: `{"devices":{"token":"top-secret-val"}}`, want: "key sign-in only"},
	}
	for _, tc := range badCases {
		t.Run(tc.name, func(t *testing.T) {
			writeCLISettings(t, dir, tc.json)
			_, err := loadRemoteHosts()
			if err == nil {
				t.Fatalf("expected error containing %q, got nil", tc.want)
			}
			msg := err.Error()
			if !strings.Contains(msg, tc.want) {
				t.Fatalf("error %q does not contain %q", msg, tc.want)
			}
			if strings.Contains(msg, "top-secret-val") {
				t.Fatalf("error %q leaked credential value", msg)
			}
		})
	}
}

func TestRemoteHosts_LeaseKeyAndAVDValidation(t *testing.T) {
	dir := isolateRemoteHostsState(t)
	writeCLISettings(t, dir, `{
		"hosts": [
			{"name": "box1", "ssh": "box1-alias", "leaseKey": "  node:custom-box  "},
			{"name": "phone1", "kind": "android", "serial": "SER-9", "leaseKey": "  custom-phone  ", "avd": "  Test_API_34  "},
			{"name": "phone2", "kind": "android", "leaseKey": null, "avd": null}
		]
	}`)
	cfg, err := loadRemoteHosts()
	if err != nil {
		t.Fatalf("loadRemoteHosts() error = %v", err)
	}
	if cfg.Hosts[0].LeaseKey != "node:custom-box" || cfg.Hosts[0].AVD != "" {
		t.Fatalf("unexpected box1: %+v", cfg.Hosts[0])
	}
	if cfg.Hosts[1].LeaseKey != "custom-phone" || cfg.Hosts[1].AVD != "Test_API_34" {
		t.Fatalf("unexpected phone1: %+v", cfg.Hosts[1])
	}
	if cfg.Hosts[2].LeaseKey != "" || cfg.Hosts[2].AVD != "" {
		t.Fatalf("unexpected phone2: %+v", cfg.Hosts[2])
	}

	bad := []struct {
		name string
		json string
		want string
	}{
		{name: "windows forbids avd implicit", json: `{"hosts":[{"name":"w","ssh":"a","avd":"MyAvd"}]}`, want: "must not contain \"avd\""},
		{name: "windows forbids avd explicit", json: `{"hosts":[{"name":"w","kind":"windows","ssh":"a","avd":"MyAvd"}]}`, want: "must not contain \"avd\""},
		{name: "leaseKey empty", json: `{"hosts":[{"name":"w","ssh":"a","leaseKey":"   "}]}`, want: "must not be empty"},
		{name: "leaseKey control", json: `{"hosts":[{"name":"w","ssh":"a","leaseKey":"k\t1"}]}`, want: "control characters"},
		{name: "leaseKey non-string", json: `{"hosts":[{"name":"w","ssh":"a","leaseKey":99}]}`, want: "expected a string"},
		{name: "avd empty", json: `{"hosts":[{"name":"p","kind":"android","avd":"  "}]}`, want: "must not be empty"},
		{name: "avd control", json: `{"hosts":[{"name":"p","kind":"android","avd":"a\nb"}]}`, want: "control characters"},
		{name: "avd non-string", json: `{"hosts":[{"name":"p","kind":"android","avd":true}]}`, want: "expected a string"},
	}
	for _, tc := range bad {
		t.Run(tc.name, func(t *testing.T) {
			writeCLISettings(t, dir, tc.json)
			if _, err := loadRemoteHosts(); err == nil || !strings.Contains(err.Error(), tc.want) {
				t.Fatalf("got err=%v, want containing %q", err, tc.want)
			}
		})
	}
}

func TestRemoteHosts_DevicesLeaseConfigClampingAndValidation(t *testing.T) {
	dir := isolateRemoteHostsState(t)

	clampCases := []struct {
		name        string
		json        string
		wantHolder  string
		wantDeadSec int
		wantLegacy  int
		wantStale   int
		wantCeiling int
		wantPolicy  string
	}{
		{
			name:        "below min",
			json:        `{"devices":{"deadOwnerGraceSeconds":-10,"legacyDeadOwnerGraceMinutes":0,"sessionStaleMinutes":1,"leaseCeilingMinutes":5}}`,
			wantHolder:  "FILEDO_DEVICE_HOLDER",
			wantDeadSec: 0,
			wantLegacy:  1,
			wantStale:   5,
			wantCeiling: 15,
			wantPolicy:  "warn",
		},
		{
			name:        "exact min",
			json:        `{"devices":{"holderEnv":"MY_HOLDER","deadOwnerGraceSeconds":0,"legacyDeadOwnerGraceMinutes":1,"sessionStaleMinutes":5,"leaseCeilingMinutes":15,"foreignHostPolicy":"WARN"}}`,
			wantHolder:  "MY_HOLDER",
			wantDeadSec: 0,
			wantLegacy:  1,
			wantStale:   5,
			wantCeiling: 15,
			wantPolicy:  "warn",
		},
		{
			name:        "exact max",
			json:        `{"devices":{"deadOwnerGraceSeconds":3600,"legacyDeadOwnerGraceMinutes":120,"sessionStaleMinutes":480,"leaseCeilingMinutes":1440,"foreignHostPolicy":" refuse "}}`,
			wantHolder:  "FILEDO_DEVICE_HOLDER",
			wantDeadSec: 3600,
			wantLegacy:  120,
			wantStale:   480,
			wantCeiling: 1440,
			wantPolicy:  "refuse",
		},
		{
			name:        "above max",
			json:        `{"devices":{"deadOwnerGraceSeconds":9999,"legacyDeadOwnerGraceMinutes":999,"sessionStaleMinutes":999,"leaseCeilingMinutes":9999}}`,
			wantHolder:  "FILEDO_DEVICE_HOLDER",
			wantDeadSec: 3600,
			wantLegacy:  120,
			wantStale:   480,
			wantCeiling: 1440,
			wantPolicy:  "warn",
		},
		{
			name:        "null fields",
			json:        `{"devices":{"holderEnv":null,"deadOwnerGraceSeconds":null,"legacyDeadOwnerGraceMinutes":null,"sessionStaleMinutes":null,"leaseCeilingMinutes":null,"foreignHostPolicy":null}}`,
			wantHolder:  "FILEDO_DEVICE_HOLDER",
			wantDeadSec: 0,
			wantLegacy:  10,
			wantStale:   45,
			wantCeiling: 120,
			wantPolicy:  "warn",
		},
		{
			name:        "case insensitive keys",
			json:        `{"devices":{"HOLDERENV":"CUSTOM_ENV","DEADOWNERGRACESECONDS":45,"LEGACYDEADOWNERGRACEMINUTES":12,"SESSIONSTALEMINUTES":60,"LEASECEILINGMINUTES":240,"FOREIGNHOSTPOLICY":"refuse"}}`,
			wantHolder:  "CUSTOM_ENV",
			wantDeadSec: 45,
			wantLegacy:  12,
			wantStale:   60,
			wantCeiling: 240,
			wantPolicy:  "refuse",
		},
	}
	for _, tc := range clampCases {
		t.Run(tc.name, func(t *testing.T) {
			writeCLISettings(t, dir, tc.json)
			cfg, err := loadRemoteHosts()
			if err != nil {
				t.Fatalf("loadRemoteHosts() error = %v", err)
			}
			d := cfg.Devices
			if d.HolderEnv != tc.wantHolder || d.DeadOwnerGraceSeconds != tc.wantDeadSec ||
				d.LegacyDeadOwnerGraceMinutes != tc.wantLegacy || d.SessionStaleMinutes != tc.wantStale ||
				d.LeaseCeilingMinutes != tc.wantCeiling || d.ForeignHostPolicy != tc.wantPolicy {
				t.Fatalf("got %+v, want holder=%q dead=%d legacy=%d stale=%d ceiling=%d policy=%q",
					d, tc.wantHolder, tc.wantDeadSec, tc.wantLegacy, tc.wantStale, tc.wantCeiling, tc.wantPolicy)
			}
		})
	}

	badCases := []struct {
		name string
		json string
		want string
	}{
		{name: "holderEnv empty", json: `{"devices":{"holderEnv":"   "}}`, want: "invalid devices.holderEnv"},
		{name: "holderEnv bad chars", json: `{"devices":{"holderEnv":"1BAD-ENV"}}`, want: "invalid devices.holderEnv"},
		{name: "holderEnv control", json: `{"devices":{"holderEnv":"A\nB"}}`, want: "control characters"},
		{name: "holderEnv non-string", json: `{"devices":{"holderEnv":42}}`, want: "expected a string"},
		{name: "deadOwnerGraceSeconds string", json: `{"devices":{"deadOwnerGraceSeconds":"10"}}`, want: "expected an integer"},
		{name: "deadOwnerGraceSeconds float", json: `{"devices":{"deadOwnerGraceSeconds":1.5}}`, want: "expected an integer"},
		{name: "legacyDeadOwnerGraceMinutes bool", json: `{"devices":{"legacyDeadOwnerGraceMinutes":true}}`, want: "expected an integer"},
		{name: "sessionStaleMinutes string", json: `{"devices":{"sessionStaleMinutes":"45"}}`, want: "expected an integer"},
		{name: "leaseCeilingMinutes float", json: `{"devices":{"leaseCeilingMinutes":120.5}}`, want: "expected an integer"},
		{name: "foreignHostPolicy invalid", json: `{"devices":{"foreignHostPolicy":"block"}}`, want: "invalid devices.foreignHostPolicy"},
		{name: "foreignHostPolicy control", json: `{"devices":{"foreignHostPolicy":"warn\n"}}`, want: "control characters"},
		{name: "foreignHostPolicy non-string", json: `{"devices":{"foreignHostPolicy":true}}`, want: "expected a string"},
	}
	for _, tc := range badCases {
		t.Run(tc.name, func(t *testing.T) {
			writeCLISettings(t, dir, tc.json)
			if _, err := loadRemoteHosts(); err == nil || !strings.Contains(err.Error(), tc.want) {
				t.Fatalf("got err=%v, want containing %q", err, tc.want)
			}
		})
	}

	// withLeaseDefaults fills zero-valued structs safely while preserving explicit 0 grace.
	filled := (remoteDevicesConfig{}).withLeaseDefaults()
	if filled.HolderEnv != "FILEDO_DEVICE_HOLDER" || filled.DeadOwnerGraceSeconds != 0 ||
		filled.LegacyDeadOwnerGraceMinutes != 10 || filled.SessionStaleMinutes != 45 ||
		filled.LeaseCeilingMinutes != 120 || filled.ForeignHostPolicy != "warn" {
		t.Fatalf("unexpected withLeaseDefaults(): %+v", filled)
	}
}
