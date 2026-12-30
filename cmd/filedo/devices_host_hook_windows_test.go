//go:build windows

package main

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"filedo/statedir"
)

func testHostHookWriteSettings(t *testing.T, leasesDir, foreignPolicy string, hosts []remoteHost) string {
	t.Helper()
	stateDir := t.TempDir()
	t.Setenv(statedir.EnvOverride, stateDir)
	devices := map[string]interface{}{}
	if leasesDir != "" {
		devices["leasesDir"] = leasesDir
	}
	if foreignPolicy != "" {
		devices["foreignHostPolicy"] = foreignPolicy
	}
	cfg := map[string]interface{}{
		"devices": devices,
		"hosts":   hosts,
	}
	data, err := json.Marshal(cfg)
	if err != nil {
		t.Fatalf("marshal cli-settings.json: %v", err)
	}
	settingsPath := filepath.Join(stateDir, cliSettingsFileName)
	if err := os.WriteFile(settingsPath, data, 0o600); err != nil {
		t.Fatalf("write cli-settings.json: %v", err)
	}
	return settingsPath
}

func testHostHookWriteLease(t *testing.T, dir string, rec map[string]interface{}, key string) string {
	t.Helper()
	path := deviceLeaseFilePath(dir, key)
	raw, err := json.MarshalIndent(rec, "", "  ")
	if err != nil {
		t.Fatalf("marshal lease %s: %v", key, err)
	}
	if err := os.WriteFile(path, append(raw, '\n'), 0o600); err != nil {
		t.Fatalf("write lease %s: %v", path, err)
	}
	return path
}

func testHostHookReadLeaseMap(t *testing.T, path string) map[string]interface{} {
	t.Helper()
	raw, err := os.ReadFile(path)
	if err != nil {
		t.Fatalf("read lease %s: %v", path, err)
	}
	var out map[string]interface{}
	if err := json.Unmarshal(raw, &out); err != nil {
		t.Fatalf("unmarshal lease %s: %v", path, err)
	}
	return out
}

func testHostHookSetNow(t *testing.T, now time.Time) {
	t.Helper()
	oldNow := devicesLeaseStoreNowFn
	devicesLeaseStoreNowFn = func() time.Time { return now }
	t.Cleanup(func() { devicesLeaseStoreNowFn = oldNow })
}

func testHostHookSetProbe(t *testing.T, fn func(pid int) (deviceLeaseProcessProbe, error)) {
	t.Helper()
	oldProbe := devicesLeaseStoreProbeProcessFn
	devicesLeaseStoreProbeProcessFn = fn
	t.Cleanup(func() { devicesLeaseStoreProbeProcessFn = oldProbe })
}

func testHostHookFakePool(t *testing.T, cfg remoteHostsConfig) *remoteMCPPool {
	t.Helper()
	return newRemoteMCPPool(remoteMCPPoolOptions{
		IdleTimeout: -1,
		Lookup:      cfg.resolveHost,
		Launch: func(_ context.Context, _ remoteHost) (*remoteMCPProcess, error) {
			cmd := exec.Command(os.Args[0], "-test.run=^TestRemoteCLIHelperProcess$")
			cmd.Env = append(os.Environ(),
				"FILEDO_TEST_CLI_REMOTE_MODE=ok",
				"FILEDO_TEST_CLI_TOOLS=list,exists,compare,copy,move,wait",
			)
			return startRemoteMCPCmd(cmd, nil, false)
		},
		VersionProbe: func(context.Context, remoteHost) string { return "2612291000" },
	})
}

func TestDeviceHostHook_UnconfiguredNoOp(t *testing.T) {
	t.Setenv("FILEDO_AGENT_ID", "sess-a")
	res := runDeviceHostHook(context.Background(), deviceHostHookOptions{
		Devices: remoteDevicesConfig{LeasesDir: ""},
		Targets: []deviceHostHookTarget{{RawHost: "Box1"}},
	})
	if len(res.Renewed) != 0 || res.Warning != nil || len(res.Warnings) != 0 || res.Refused {
		t.Fatalf("expected empty no-op result, got %+v", res)
	}
}

func TestDeviceHostHook_UnleasedTargetNoOp(t *testing.T) {
	dir := t.TempDir()
	now := time.Date(2026, 12, 29, 10, 0, 0, 0, time.UTC)
	testHostHookSetNow(t, now)
	res := runDeviceHostHook(context.Background(), deviceHostHookOptions{
		Devices: remoteDevicesConfig{LeasesDir: dir},
		Caller:  DeviceLeaseCallerOptions{SessionID: "sess-a"},
		Targets: []deviceHostHookTarget{{RawHost: "Box1"}, {RawHost: "adb:SER-001"}},
	})
	if len(res.Renewed) != 0 || res.Warning != nil || len(res.Warnings) != 0 || res.Refused {
		t.Fatalf("expected empty result for unleased targets, got %+v", res)
	}
}

func TestDeviceHostHook_OwnLeaseRenewAdvancesLastSeenKeepsClaimedAtAndUnknownFields(t *testing.T) {
	dir := t.TempDir()
	claimedMs := time.Date(2026, 12, 29, 9, 50, 0, 0, time.UTC).UnixMilli()
	oldSeenMs := time.Date(2026, 12, 29, 9, 55, 0, 0, time.UTC).UnixMilli()
	now := time.Date(2026, 12, 29, 10, 5, 0, 0, time.UTC)
	testHostHookSetNow(t, now)

	winPath := testHostHookWriteLease(t, dir, map[string]interface{}{
		"schema":     1,
		"id":         "node:Box1",
		"sessionId":  "sess-me",
		"holder":     "Worker1",
		"claimedAt":  claimedMs,
		"lastSeenAt": oldSeenMs,
		"customMeta": "keep-win",
	}, "node:Box1")
	avdPath := testHostHookWriteLease(t, dir, map[string]interface{}{
		"schema":     1,
		"id":         "avd:Pixel_9",
		"sessionId":  "sess-me",
		"holder":     "Worker1",
		"claimedAt":  claimedMs,
		"lastSeenAt": oldSeenMs,
		"customMeta": "keep-avd",
	}, "avd:Pixel_9")
	adbPath := testHostHookWriteLease(t, dir, map[string]interface{}{
		"schema":     1,
		"id":         "SER-UNCFG",
		"sessionId":  "sess-me",
		"holder":     "Worker1",
		"claimedAt":  claimedMs,
		"lastSeenAt": oldSeenMs,
		"customMeta": "keep-adb",
	}, "SER-UNCFG")

	winHost := remoteHost{Name: "Box1", Kind: remoteHostKindWindows}
	androidCfgHost := remoteHost{Name: "pixel", Kind: remoteHostKindAndroid, AVD: "Pixel_9"}
	androidRawHost := remoteHost{Name: "adb:SER-UNCFG", Kind: remoteHostKindAndroid, Serial: "SER-UNCFG"}

	res := runDeviceHostHook(context.Background(), deviceHostHookOptions{
		Devices:     remoteDevicesConfig{LeasesDir: dir},
		HostsConfig: remoteHostsConfig{Hosts: []remoteHost{winHost, androidCfgHost}},
		Caller:      DeviceLeaseCallerOptions{SessionID: "sess-me", Holder: "worker1"},
		Targets: []deviceHostHookTarget{
			{Host: &winHost},
			{Host: &androidCfgHost},
			{Host: &androidRawHost},
		},
	})
	if res.Warning != nil || res.Refused {
		t.Fatalf("unexpected warning/refusal for own leases: %+v", res)
	}
	if len(res.Renewed) != 3 {
		t.Fatalf("expected 3 renewed leases, got %v", res.Renewed)
	}
	for name, path := range map[string]string{"win": winPath, "avd": avdPath, "adb": adbPath} {
		rec := testHostHookReadLeaseMap(t, path)
		if int64(rec["claimedAt"].(float64)) != claimedMs {
			t.Errorf("%s claimedAt changed: got %v, want %d", name, rec["claimedAt"], claimedMs)
		}
		if int64(rec["lastSeenAt"].(float64)) != now.UnixMilli() {
			t.Errorf("%s lastSeenAt not renewed: got %v, want %d", name, rec["lastSeenAt"], now.UnixMilli())
		}
		if rec["customMeta"] != "keep-"+name {
			t.Errorf("%s customMeta lost: got %v", name, rec["customMeta"])
		}
	}
}

func TestDeviceHostHook_OwnLeaseLockContentionDoesNotFail(t *testing.T) {
	dir := t.TempDir()
	claimedMs := time.Date(2026, 12, 29, 9, 50, 0, 0, time.UTC).UnixMilli()
	oldSeenMs := time.Date(2026, 12, 29, 9, 52, 0, 0, time.UTC).UnixMilli()
	now := time.Date(2026, 12, 29, 10, 0, 0, 0, time.UTC)
	testHostHookSetNow(t, now)

	path := testHostHookWriteLease(t, dir, map[string]interface{}{
		"schema":     1,
		"id":         "node:Box1",
		"sessionId":  "sess-me",
		"holder":     "",
		"claimedAt":  claimedMs,
		"lastSeenAt": oldSeenMs,
	}, "node:Box1")

	unlock, err := acquireDeviceLeaseStoreLock(context.Background(), dir, time.Second)
	if err != nil {
		t.Fatalf("acquire external lock: %v", err)
	}
	defer unlock()

	start := time.Now()
	res := runDeviceHostHook(context.Background(), deviceHostHookOptions{
		Devices:     remoteDevicesConfig{LeasesDir: dir},
		Caller:      DeviceLeaseCallerOptions{SessionID: "sess-me"},
		Targets:     []deviceHostHookTarget{{RawHost: "Box1"}},
		LockTimeout: 50 * time.Millisecond,
	})
	if time.Since(start) > 2*time.Second {
		t.Fatalf("hook blocked too long under lock contention: %s", time.Since(start))
	}
	if len(res.Renewed) != 0 || res.Warning != nil || res.Refused {
		t.Fatalf("expected clean skip under lock contention, got %+v", res)
	}
	rec := testHostHookReadLeaseMap(t, path)
	if int64(rec["lastSeenAt"].(float64)) != oldSeenMs {
		t.Fatalf("lastSeenAt should stay unchanged while lock was held: got %v, want %d", rec["lastSeenAt"], oldSeenMs)
	}
}

func TestDeviceHostHook_ForeignLiveSiblingAndOwnerHoldWarn(t *testing.T) {
	now := time.Date(2026, 12, 29, 10, 0, 0, 0, time.UTC)
	testHostHookSetNow(t, now)
	aliveStart := now.Add(-10 * time.Minute)
	testHostHookSetProbe(t, func(pid int) (deviceLeaseProcessProbe, error) {
		switch pid {
		case 101:
			return deviceLeaseProcessProbe{Running: true, HasStart: true, StartedAt: aliveStart, StartTicks: 777}, nil
		case 202:
			return deviceLeaseProcessProbe{Running: false}, nil
		case 303:
			return deviceLeaseProcessProbe{Running: true, HasStart: true, StartedAt: aliveStart, StartTicks: 999}, nil
		case 404:
			return deviceLeaseProcessProbe{}, errors.New("access denied")
		default:
			return deviceLeaseProcessProbe{Running: false}, nil
		}
	})

	t.Run("live foreign session warns with all fields", func(t *testing.T) {
		dir := t.TempDir()
		testHostHookWriteLease(t, dir, map[string]interface{}{
			"schema":             1,
			"id":                 "node:Box1",
			"sessionId":          "sess-other",
			"holder":             "sub-2",
			"project":            "ProjX",
			"host":               "HOST-A",
			"reason":             "ui-run",
			"ownerPid":           101,
			"ownerPidStartTicks": 777,
			"claimedAt":          now.Add(-5 * time.Minute).UnixMilli(),
			"lastSeenAt":         now.Add(-90 * time.Second).UnixMilli(),
		}, "node:Box1")
		res := runDeviceHostHook(context.Background(), deviceHostHookOptions{
			Devices: remoteDevicesConfig{LeasesDir: dir, ForeignHostPolicy: devicesForeignHostPolicyWarn},
			Caller:  DeviceLeaseCallerOptions{SessionID: "sess-me"},
			Targets: []deviceHostHookTarget{{RawHost: "Box1"}},
		})
		if res.Refused || res.Warning == nil {
			t.Fatalf("expected non-refusing warning, got %+v", res)
		}
		w := res.Warning
		if w.Key != "node:Box1" || w.SessionID != "sess-other" || w.Holder != "sub-2" ||
			w.Project != "ProjX" || w.Host != "HOST-A" || w.Reason != "ui-run" ||
			w.LastActivityAgeSeconds == nil || *w.LastActivityAgeSeconds != 90 || w.Message == "" {
			t.Fatalf("unexpected warning fields: %+v", w)
		}
	})

	t.Run("sibling holder warns without renewing", func(t *testing.T) {
		dir := t.TempDir()
		oldSeen := now.Add(-2 * time.Minute).UnixMilli()
		path := testHostHookWriteLease(t, dir, map[string]interface{}{
			"schema":     1,
			"id":         "node:Box1",
			"sessionId":  "sess-me",
			"holder":     "holder-a",
			"claimedAt":  now.Add(-3 * time.Minute).UnixMilli(),
			"lastSeenAt": oldSeen,
		}, "node:Box1")
		res := runDeviceHostHook(context.Background(), deviceHostHookOptions{
			Devices: remoteDevicesConfig{LeasesDir: dir},
			Caller:  DeviceLeaseCallerOptions{SessionID: "sess-me", Holder: "holder-b"},
			Targets: []deviceHostHookTarget{{RawHost: "Box1"}},
		})
		if res.Warning == nil || res.Refused || len(res.Renewed) != 0 {
			t.Fatalf("expected sibling warning without renew/refuse, got %+v", res)
		}
		rec := testHostHookReadLeaseMap(t, path)
		if int64(rec["lastSeenAt"].(float64)) != oldSeen {
			t.Fatalf("sibling lease should not be renewed: got %v, want %d", rec["lastSeenAt"], oldSeen)
		}
	})

	t.Run("owner-hold warns even when old and never mutated", func(t *testing.T) {
		dir := t.TempDir()
		oldClaimed := now.Add(-48 * time.Hour).UnixMilli()
		path := testHostHookWriteLease(t, dir, map[string]interface{}{
			"schema":     1,
			"id":         "node:Box1",
			"sessionId":  "owner-hold",
			"reason":     "manual maintenance",
			"claimedAt":  oldClaimed,
			"lastSeenAt": oldClaimed,
		}, "node:Box1")
		orig, _ := os.ReadFile(path)
		res := runDeviceHostHook(context.Background(), deviceHostHookOptions{
			Devices: remoteDevicesConfig{LeasesDir: dir},
			Caller:  DeviceLeaseCallerOptions{SessionID: "sess-me"},
			Targets: []deviceHostHookTarget{{RawHost: "Box1"}},
		})
		if res.Warning == nil || res.Warning.SessionID != "owner-hold" || !strings.Contains(res.Warning.Message, "owner-hold") || res.Refused {
			t.Fatalf("expected owner-hold warning, got %+v", res)
		}
		after, err := os.ReadFile(path)
		if err != nil || !bytes.Equal(orig, after) {
			t.Fatalf("owner-hold file must remain untouched")
		}
	})

	t.Run("dead exited, pid-reused, and stale legacy leases emit no warning and stay on disk", func(t *testing.T) {
		dir := t.TempDir()
		pDead := testHostHookWriteLease(t, dir, map[string]interface{}{
			"schema":     1,
			"id":         "node:Dead",
			"sessionId":  "sess-dead",
			"ownerPid":   202,
			"claimedAt":  now.Add(-5 * time.Minute).UnixMilli(),
			"lastSeenAt": now.Add(-5 * time.Minute).UnixMilli(),
		}, "node:Dead")
		pReused := testHostHookWriteLease(t, dir, map[string]interface{}{
			"schema":             1,
			"id":                 "node:Reused",
			"sessionId":          "sess-reused",
			"ownerPid":           303,
			"ownerPidStartTicks": 777,
			"claimedAt":          now.Add(-5 * time.Minute).UnixMilli(),
			"lastSeenAt":         now.Add(-5 * time.Minute).UnixMilli(),
		}, "node:Reused")
		pStale := testHostHookWriteLease(t, dir, map[string]interface{}{
			"schema":     1,
			"id":         "node:Stale",
			"sessionId":  "sess-stale",
			"claimedAt":  now.Add(-60 * time.Minute).UnixMilli(),
			"lastSeenAt": now.Add(-50 * time.Minute).UnixMilli(),
		}, "node:Stale")
		res := runDeviceHostHook(context.Background(), deviceHostHookOptions{
			Devices: remoteDevicesConfig{LeasesDir: dir},
			Caller:  DeviceLeaseCallerOptions{SessionID: "sess-me"},
			Targets: []deviceHostHookTarget{{RawHost: "Dead"}, {RawHost: "Reused"}, {RawHost: "Stale"}},
		})
		if res.Warning != nil || len(res.Warnings) != 0 || res.Refused {
			t.Fatalf("expected no warnings for dead/stale leases, got %+v", res)
		}
		for _, p := range []string{pDead, pReused, pStale} {
			if _, err := os.Stat(p); err != nil {
				t.Fatalf("host hook must not remove lease %s: %v", p, err)
			}
		}
	})

	t.Run("undetermined probe treats lease as live", func(t *testing.T) {
		dir := t.TempDir()
		testHostHookWriteLease(t, dir, map[string]interface{}{
			"schema":     1,
			"id":         "node:Box1",
			"sessionId":  "sess-unk",
			"ownerPid":   404,
			"claimedAt":  now.Add(-5 * time.Minute).UnixMilli(),
			"lastSeenAt": now.Add(-1 * time.Minute).UnixMilli(),
		}, "node:Box1")
		res := runDeviceHostHook(context.Background(), deviceHostHookOptions{
			Devices: remoteDevicesConfig{LeasesDir: dir},
			Caller:  DeviceLeaseCallerOptions{SessionID: "sess-me"},
			Targets: []deviceHostHookTarget{{RawHost: "Box1"}},
		})
		if res.Warning == nil || res.Warning.SessionID != "sess-unk" || res.Refused {
			t.Fatalf("expected warning on undetermined probe, got %+v", res)
		}
	})

	t.Run("explicit refuse policy sets Refused true", func(t *testing.T) {
		dir := t.TempDir()
		testHostHookWriteLease(t, dir, map[string]interface{}{
			"schema":     1,
			"id":         "node:Box1",
			"sessionId":  "sess-other",
			"claimedAt":  now.Add(-2 * time.Minute).UnixMilli(),
			"lastSeenAt": now.Add(-30 * time.Second).UnixMilli(),
		}, "node:Box1")
		res := runDeviceHostHook(context.Background(), deviceHostHookOptions{
			Devices: remoteDevicesConfig{LeasesDir: dir, ForeignHostPolicy: devicesForeignHostPolicyRefuse},
			Caller:  DeviceLeaseCallerOptions{SessionID: "sess-me"},
			Targets: []deviceHostHookTarget{{RawHost: "Box1"}},
		})
		if res.Warning == nil || !res.Refused {
			t.Fatalf("expected warning and Refused=true under refuse policy, got %+v", res)
		}
	})
}

func TestDeviceHostHook_CrossHostRenewOneAndWarnOther(t *testing.T) {
	dir := t.TempDir()
	claimedMs := time.Date(2026, 12, 29, 9, 45, 0, 0, time.UTC).UnixMilli()
	oldSeenMs := time.Date(2026, 12, 29, 9, 50, 0, 0, time.UTC).UnixMilli()
	now := time.Date(2026, 12, 29, 10, 0, 0, 0, time.UTC)
	testHostHookSetNow(t, now)

	ownPath := testHostHookWriteLease(t, dir, map[string]interface{}{
		"schema":     1,
		"id":         "node:Box1",
		"sessionId":  "sess-me",
		"holder":     "",
		"claimedAt":  claimedMs,
		"lastSeenAt": oldSeenMs,
	}, "node:Box1")
	testHostHookWriteLease(t, dir, map[string]interface{}{
		"schema":     1,
		"id":         "node:Box2",
		"sessionId":  "sess-foreign",
		"holder":     "",
		"reason":     "build-test",
		"claimedAt":  claimedMs,
		"lastSeenAt": oldSeenMs,
	}, "node:Box2")

	res := runDeviceHostHook(context.Background(), deviceHostHookOptions{
		Devices: remoteDevicesConfig{LeasesDir: dir},
		Caller:  DeviceLeaseCallerOptions{SessionID: "sess-me"},
		Targets: []deviceHostHookTarget{{RawHost: "Box1"}, {RawHost: "Box2"}},
	})
	if len(res.Renewed) != 1 || res.Renewed[0] != "node:Box1" {
		t.Fatalf("expected node:Box1 renewed, got %v", res.Renewed)
	}
	if res.Warning == nil || res.Warning.Key != "node:Box2" || res.Refused {
		t.Fatalf("expected non-refusing warning for node:Box2, got %+v", res)
	}
	rec := testHostHookReadLeaseMap(t, ownPath)
	if int64(rec["lastSeenAt"].(float64)) != now.UnixMilli() {
		t.Fatalf("own lease not renewed: got %v, want %d", rec["lastSeenAt"], now.UnixMilli())
	}
}

func TestDeviceHostHook_CLIIntegrationJSONAndPlainMode(t *testing.T) {
	now := time.Date(2026, 12, 29, 10, 0, 0, 0, time.UTC)
	testHostHookSetNow(t, now)
	claimedMs := now.Add(-10 * time.Minute).UnixMilli()
	oldSeenMs := now.Add(-5 * time.Minute).UnixMilli()

	leasesDir := t.TempDir()
	hostsJSON := `{"devices":{"leasesDir":` + mustJSONString(leasesDir) + `},"hosts":[{"name":"Box1","ssh":"box1-ssh"},{"name":"Box2","ssh":"box2-ssh"}]}`
	_, _ = setupRemoteCLITestEnv(t, hostsJSON, nil, "2612291000")
	t.Setenv("FILEDO_AGENT_ID", "sess-cli")

	ownPath := testHostHookWriteLease(t, leasesDir, map[string]interface{}{
		"schema":     1,
		"id":         "node:Box1",
		"sessionId":  "sess-cli",
		"claimedAt":  claimedMs,
		"lastSeenAt": oldSeenMs,
	}, "node:Box1")
	testHostHookWriteLease(t, leasesDir, map[string]interface{}{
		"schema":     1,
		"id":         "node:Box2",
		"sessionId":  "sess-other",
		"reason":     "stage-check",
		"claimedAt":  claimedMs,
		"lastSeenAt": now.Add(-30 * time.Second).UnixMilli(),
	}, "node:Box2")

	var warnBuf bytes.Buffer
	oldWarnOut := deviceHostHookWarnOut
	deviceHostHookWarnOut = &warnBuf
	t.Cleanup(func() { deviceHostHookWarnOut = oldWarnOut })

	// 1) Own lease in --json mode: renewed, no warning, exit 0.
	jOut, _, code := runRemoteCLIDispatch(t, true, "--host", "Box1", "exists", `D:\a`)
	if code != 0 {
		t.Fatalf("own lease CLI exit=%d, out=%s", code, jOut)
	}
	if strings.Contains(jOut, "deviceLeaseWarning") {
		t.Fatalf("unexpected deviceLeaseWarning for own lease: %s", jOut)
	}
	if warnBuf.Len() != 0 {
		t.Fatalf("unexpected stderr warning in --json mode: %q", warnBuf.String())
	}
	ownRec := testHostHookReadLeaseMap(t, ownPath)
	if int64(ownRec["lastSeenAt"].(float64)) != now.UnixMilli() || int64(ownRec["claimedAt"].(float64)) != claimedMs {
		t.Fatalf("own lease timestamps unexpected: %+v", ownRec)
	}

	// 2) Foreign lease in --json mode: additive deviceLeaseWarning, exact int preserved, silent stderr, exit 0.
	warnBuf.Reset()
	jOut, _, code = runRemoteCLIDispatch(t, true, "--host", "Box2", "exists", `D:\a`)
	if code != 0 {
		t.Fatalf("foreign lease CLI --json exit=%d, out=%s", code, jOut)
	}
	if !strings.Contains(jOut, `"exactInt":9007199254740993`) {
		t.Fatalf("exact integer precision lost: %s", jOut)
	}
	if warnBuf.Len() != 0 {
		t.Fatalf("stderr must stay silent in --json mode, got %q", warnBuf.String())
	}
	var parsed map[string]interface{}
	if err := json.Unmarshal([]byte(jOut), &parsed); err != nil {
		t.Fatalf("invalid JSON line: %v (%s)", err, jOut)
	}
	warnObj, ok := parsed["deviceLeaseWarning"].(map[string]interface{})
	if !ok || warnObj["key"] != "node:Box2" || warnObj["sessionId"] != "sess-other" || warnObj["reason"] != "stage-check" {
		t.Fatalf("unexpected deviceLeaseWarning JSON: %+v", parsed["deviceLeaseWarning"])
	}

	// 3) Foreign lease in plain CLI mode: one concise Warning: line on stderr, exit 0.
	warnBuf.Reset()
	_, _, code = runRemoteCLIDispatch(t, false, "--host", "Box2", "exists", `D:\a`)
	if code != 0 {
		t.Fatalf("foreign lease plain CLI exit=%d", code)
	}
	lines := strings.Split(strings.TrimSpace(warnBuf.String()), "\n")
	if len(lines) != 1 || !strings.HasPrefix(lines[0], "Warning: ") || !strings.Contains(lines[0], "node:Box2") {
		t.Fatalf("expected 1 concise Warning line on stderr, got %q", warnBuf.String())
	}

	// 4) Cross-host CLI compare with foreign lease on Box2 emits deviceLeaseWarning without refusing.
	warnBuf.Reset()
	jOut, _, code = runRemoteCLIDispatch(t, true, "compare", "--from-host", "Box1", "--to-host", "Box2", `D:\src`, `D:\dst`)
	if !strings.Contains(jOut, `"deviceLeaseWarning"`) || !strings.Contains(jOut, `"node:Box2"`) {
		t.Fatalf("expected cross-host deviceLeaseWarning for node:Box2 (exit=%d): %s", code, jOut)
	}
}

func TestDeviceHostHook_MCPIntegrationCallRemoteAndroidCrossHost(t *testing.T) {
	now := time.Date(2026, 12, 29, 10, 0, 0, 0, time.UTC)
	testHostHookSetNow(t, now)
	claimedMs := now.Add(-8 * time.Minute).UnixMilli()
	oldSeenMs := now.Add(-4 * time.Minute).UnixMilli()

	leasesDir := t.TempDir()
	hosts := []remoteHost{
		{Name: "Box1", Kind: remoteHostKindWindows, SSH: "box1-ssh"},
		{Name: "Box2", Kind: remoteHostKindWindows, SSH: "box2-ssh"},
	}
	testHostHookWriteSettings(t, leasesDir, devicesForeignHostPolicyWarn, hosts)
	t.Setenv("FILEDO_AGENT_ID", "sess-mcp")

	ownWinPath := testHostHookWriteLease(t, leasesDir, map[string]interface{}{
		"schema":     1,
		"id":         "node:Box1",
		"sessionId":  "sess-mcp",
		"claimedAt":  claimedMs,
		"lastSeenAt": oldSeenMs,
	}, "node:Box1")
	testHostHookWriteLease(t, leasesDir, map[string]interface{}{
		"schema":     1,
		"id":         "node:Box2",
		"sessionId":  "sess-foreign",
		"reason":     "e2e-lock",
		"claimedAt":  claimedMs,
		"lastSeenAt": now.Add(-20 * time.Second).UnixMilli(),
	}, "node:Box2")
	ownADBPath := testHostHookWriteLease(t, leasesDir, map[string]interface{}{
		"schema":     1,
		"id":         "SER-OWN",
		"sessionId":  "sess-mcp",
		"claimedAt":  claimedMs,
		"lastSeenAt": oldSeenMs,
	}, "SER-OWN")
	testHostHookWriteLease(t, leasesDir, map[string]interface{}{
		"schema":     1,
		"id":         "SER-FOR",
		"sessionId":  "sess-phone",
		"reason":     "phone-test",
		"claimedAt":  claimedMs,
		"lastSeenAt": now.Add(-15 * time.Second).UnixMilli(),
	}, "SER-FOR")

	cfg, err := loadRemoteHosts()
	if err != nil {
		t.Fatalf("loadRemoteHosts: %v", err)
	}
	tools, err := mcpToolList()
	if err != nil {
		t.Fatalf("mcpToolList: %v", err)
	}
	findTool := func(name string) mcpTool {
		for _, tl := range tools {
			if tl.name == name {
				return tl
			}
		}
		t.Fatalf("tool %q not found", name)
		return mcpTool{}
	}

	s := &mcpServer{
		slots:      make(chan struct{}, 2),
		remoteDone: make(chan struct{}),
		remotePoolFactory: func() *remoteMCPPool {
			return testHostHookFakePool(t, cfg)
		},
		adbRunnerFactory: func(c remoteHostsConfig) *adbRunner {
			return &adbRunner{
				Config: c,
				LookPath: func(string) (string, error) {
					return `C:\fake\adb.exe`, nil
				},
				Sentinel: func() string { return "__TEST_SENTINEL__" },
				Exec: func(_ context.Context, _ string, _ []string) (adbExecResult, error) {
					return adbExecResult{Stdout: []byte("R\x00ok\x00file\x0012 1700000000 0\x00\x00\x00__TEST_SENTINEL__:0\n"), ExitCode: 0}, nil
				},
			}
		},
	}
	defer func() {
		if s.remotePool != nil {
			_ = s.remotePool.Close()
		}
	}()

	call := &mcpCall{cancel: make(chan struct{})}
	existsTool := findTool("exists")
	compareTool := findTool("compare")

	// 1) MCP callRemote own lease -> renewed, no warning.
	res, err := s.callRemote(call, existsTool, "Box1", map[string]json.RawMessage{"paths": json.RawMessage(`["D:\\a"]`)}, false)
	if err != nil || res["isError"] == true {
		t.Fatalf("callRemote own failed: err=%v res=%+v", err, res)
	}
	if strings.Contains(string(res["structuredContent"].(json.RawMessage)), "deviceLeaseWarning") {
		t.Fatalf("unexpected warning for own lease in MCP callRemote")
	}
	if int64(testHostHookReadLeaseMap(t, ownWinPath)["lastSeenAt"].(float64)) != now.UnixMilli() {
		t.Fatalf("own Windows lease was not renewed by MCP callRemote")
	}

	// 2) MCP callRemote foreign lease -> warning attached, isError=false.
	res, err = s.callRemote(call, existsTool, "Box2", map[string]json.RawMessage{"paths": json.RawMessage(`["D:\\a"]`)}, false)
	if err != nil || res["isError"] == true {
		t.Fatalf("callRemote foreign failed: err=%v res=%+v", err, res)
	}
	scStr := string(res["structuredContent"].(json.RawMessage))
	if !strings.Contains(scStr, `"deviceLeaseWarning"`) || !strings.Contains(scStr, `"sess-foreign"`) || !strings.Contains(scStr, `"exactInt":9007199254740993`) {
		t.Fatalf("unexpected MCP callRemote foreign structuredContent: %s", scStr)
	}

	// 3) MCP callAndroid own lease -> renewed.
	ownADBHost, _ := cfg.resolveHost("adb:SER-OWN")
	res, err = s.callAndroid(call, existsTool, cfg, ownADBHost, map[string]json.RawMessage{"paths": json.RawMessage(`["/sdcard/a"]`)})
	if err != nil || res["isError"] == true {
		t.Fatalf("callAndroid own failed: err=%v res=%+v", err, res)
	}
	if int64(testHostHookReadLeaseMap(t, ownADBPath)["lastSeenAt"].(float64)) != now.UnixMilli() {
		t.Fatalf("own ADB lease was not renewed by MCP callAndroid")
	}

	// 4) MCP callAndroid foreign lease -> warning attached, isError=false.
	forADBHost, _ := cfg.resolveHost("adb:SER-FOR")
	res, err = s.callAndroid(call, existsTool, cfg, forADBHost, map[string]json.RawMessage{"paths": json.RawMessage(`["/sdcard/a"]`)})
	if err != nil || res["isError"] == true {
		t.Fatalf("callAndroid foreign failed: err=%v res=%+v", err, res)
	}
	scStr = string(res["structuredContent"].(json.RawMessage))
	if !strings.Contains(scStr, `"deviceLeaseWarning"`) || !strings.Contains(scStr, `"SER-FOR"`) {
		t.Fatalf("unexpected MCP callAndroid foreign structuredContent: %s", scStr)
	}

	// 5) MCP callCrossHost -> warning attached for Box2 without refusing.
	res, err = s.callCrossHost(call, compareTool, "Box1", "Box2", map[string]json.RawMessage{
		"source":      json.RawMessage(`"D:\\a"`),
		"destination": json.RawMessage(`"D:\\b"`),
	})
	if err != nil {
		t.Fatalf("callCrossHost failed: err=%v", err)
	}
	scStr = string(res["structuredContent"].(json.RawMessage))
	if !strings.Contains(scStr, `"deviceLeaseWarning"`) || !strings.Contains(scStr, `"node:Box2"`) {
		t.Fatalf("unexpected MCP callCrossHost structuredContent: %s", scStr)
	}

	// 6) Explicit foreignHostPolicy: "refuse" on MCP callRemote refuses with exit 10 conflict.
	testHostHookWriteSettings(t, leasesDir, devicesForeignHostPolicyRefuse, hosts)
	res, err = s.callRemote(call, existsTool, "Box2", map[string]json.RawMessage{"paths": json.RawMessage(`["D:\\a"]`)}, false)
	if err != nil {
		t.Fatalf("callRemote refuse err=%v", err)
	}
	if res["isError"] != true {
		t.Fatalf("expected isError=true under refuse policy, got %+v", res)
	}
	var ans map[string]interface{}
	if err := json.Unmarshal(res["structuredContent"].(json.RawMessage), &ans); err != nil {
		t.Fatalf("unmarshal refusal: %v", err)
	}
	if ans["status"] != "refused" || int(ans["exitCode"].(float64)) != 10 || ans["reason"] != reasonConflict || ans["deviceLeaseWarning"] == nil {
		t.Fatalf("unexpected refusal envelope: %+v", ans)
	}
}

func TestDeviceHostHook_NoHardcodedCanonOrDeviceNames(t *testing.T) {
	raw, err := os.ReadFile("devices_host_hook_windows.go")
	if err != nil {
		t.Fatalf("read devices_host_hook_windows.go: %v", err)
	}
	low := strings.ToLower(string(raw))
	for _, banned := range []string{"hw11", "staging", "w25", "szamedia", "sza-unified-rules", "canonr-", "device-lease.ps1", `p:\contracts`, ".sza"} {
		if strings.Contains(low, banned) {
			t.Errorf("devices_host_hook_windows.go must not contain hardcoded name %q", banned)
		}
	}
}

func mustJSONString(s string) string {
	b, _ := json.Marshal(s)
	return string(b)
}
