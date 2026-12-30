//go:build windows

package main

import (
	"bytes"
	"context"
	"crypto/sha256"
	"encoding/json"
	"io"
	"os"
	"path/filepath"
	"strings"
	"sync/atomic"
	"testing"
	"time"
)

func runDevicesJSONForTest(t *testing.T, args ...string) (machineAnswer, int) {
	t.Helper()
	resetRunOutcome()
	oldJSON, oldOut, oldIH := jsonOutputMode, jsonAnswerOut, globalInterruptHandler
	var buf bytes.Buffer
	jsonOutputMode, jsonAnswerOut = true, &buf
	globalInterruptHandler = newInterruptHandlerNoSignals()
	defer func() {
		jsonOutputMode, jsonAnswerOut, globalInterruptHandler = oldJSON, oldOut, oldIH
		resetRunOutcome()
	}()

	line := append([]string{"devices"}, args...)
	hl := NewHistoryLogger(append([]string{"filedo"}, line...))
	_ = dispatchLine(line, hl, false)
	finishRun()

	raw := strings.TrimSpace(buf.String())
	if raw == "" {
		t.Fatalf("expected one JSON line on stdout, got empty output")
	}
	if strings.Contains(raw, "\n") {
		t.Fatalf("expected exactly one JSON line, got multiple:\n%s", raw)
	}
	var ans machineAnswer
	if err := json.Unmarshal([]byte(raw), &ans); err != nil {
		t.Fatalf("invalid JSON %q: %v", raw, err)
	}
	return ans, globalExitCode
}

func runDevicesTextForTest(t *testing.T, args ...string) (string, int) {
	t.Helper()
	resetRunOutcome()
	oldJSON, oldStdout, oldIH := jsonOutputMode, os.Stdout, globalInterruptHandler
	jsonOutputMode = false
	globalInterruptHandler = newInterruptHandlerNoSignals()
	r, w, err := os.Pipe()
	if err != nil {
		t.Fatal(err)
	}
	os.Stdout = w
	defer func() {
		jsonOutputMode, os.Stdout, globalInterruptHandler = oldJSON, oldStdout, oldIH
		resetRunOutcome()
	}()

	line := append([]string{"devices"}, args...)
	hl := NewHistoryLogger(append([]string{"filedo"}, line...))
	_ = dispatchLine(line, hl, false)
	finishRun()
	_ = w.Close()
	out, rerr := io.ReadAll(r)
	_ = r.Close()
	if rerr != nil {
		t.Fatal(rerr)
	}
	return string(out), globalExitCode
}

func TestDevicesCmd_ParseArgs(t *testing.T) {
	for _, bad := range [][]string{
		{"--bogus"},
		{"box-a"},
		{"--kind"},
		{"--kind", ""},
		{"--kind", "linux"},
		{"--name"},
		{"--name", "   "},
		{"--name", "bad\nname"},
		{"--timeout"},
		{"--timeout", "0s"},
		{"--timeout", "-1s"},
		{"--timeout", "61s"},
		{"--timeout", "nope"},
		{"--fresh=maybe"},
		{"--", "box-a"},
	} {
		if _, _, err := parseDevicesArgs(bad); failureExitCode(err) != 10 {
			t.Fatalf("%v: want exit 10, got %v", bad, err)
		}
	}

	opts, sawNoHist, err := parseDevicesArgs([]string{"--fresh", "--kind", "ANDROID", "--name", "dev-a", "--timeout", "500ms", "nohist"})
	if err != nil {
		t.Fatalf("valid args failed: %v", err)
	}
	if !opts.Fresh || opts.Kind != "android" || opts.Name != "dev-a" || opts.Timeout != 500*time.Millisecond || !sawNoHist {
		t.Fatalf("unexpected opts=%+v sawNoHist=%v", opts, sawNoHist)
	}

	opts2, sawNoHist2, err := parseDevicesArgs([]string{"--fresh=false", "-kind", "windows", "-name=box-b", "-timeout=2s"})
	if err != nil {
		t.Fatalf("short/inline args failed: %v", err)
	}
	if opts2.Fresh || opts2.Kind != "windows" || opts2.Name != "box-b" || opts2.Timeout != 2*time.Second || sawNoHist2 {
		t.Fatalf("unexpected opts2=%+v sawNoHist2=%v", opts2, sawNoHist2)
	}
}

func TestDevicesCmd_JSONAndHumanOutputFullSnapshot(t *testing.T) {
	setupDevicesProbeTestSeams(t)
	leasesDir := t.TempDir()
	now := time.Date(2026, 12, 29, 8, 0, 0, 0, time.UTC)
	devicesProbeNowFn = func() time.Time { return now }
	devicesLeaseNowFn = func() time.Time { return now }
	devicesLeaseProbeProcessFn = func(pid int) (leaseProcessProbeResult, error) {
		return leaseProcessProbeResult{
			running:   true,
			hasStart:  true,
			startedAt: now.Add(-10 * time.Minute),
		}, nil
	}

	leasePayload := map[string]any{
		"schema":     1,
		"id":         "node:win-alpha",
		"sessionId":  "sess-101",
		"holder":     "agent-one",
		"project":    "proj-a",
		"pid":        4242,
		"reason":     "run smoke\tchecks on\nthe box with a very long reason description exceeding limit",
		"claimedAt":  now.Add(-5 * time.Minute).UnixMilli(),
		"lastSeenAt": now.Add(-90 * time.Second).UnixMilli(),
	}
	rawLease, err := json.MarshalIndent(leasePayload, "", "  ")
	if err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(leasesDir, "win-alpha.json"), rawLease, 0o600); err != nil {
		t.Fatal(err)
	}

	devicesLoadConfigFn = func() (remoteHostsConfig, error) {
		return remoteHostsConfig{
			Devices: remoteDevicesConfig{
				LeasesDir:       leasesDir,
				ProbeTimeoutMs:  1500,
				CacheTTLSeconds: 5,
			},
			Hosts: []remoteHost{
				{Name: "win-alpha", Kind: remoteHostKindWindows, SSH: "win-alpha"},
				{Name: "phone-beta", Kind: remoteHostKindAndroid, Serial: "SER-100"},
			},
		}, nil
	}
	devicesSSHProbeFn = func(ctx context.Context, host remoteHost, timeout time.Duration) (bool, string) {
		return true, devicesConnConnected
	}
	defaultADBRunnerFactory = makeFakeADBFactory(func(ctx context.Context, binary string, args []string) (adbExecResult, error) {
		return adbExecResult{Stdout: []byte("List of devices attached\nSER-100\tdevice model:ModelA product:ProdA\nSER-200\toffline model:ModelB\n")}, nil
	})

	ans, code := runDevicesJSONForTest(t, "nohist")
	if code != 0 {
		t.Fatalf("devices --json exited %d: %+v", code, ans)
	}
	if ans.Data["leasesStatus"] != devicesLeasesStatusOK || ans.Data["adbStatus"] != devicesADBStatusOK {
		t.Fatalf("unexpected statuses: %+v", ans.Data)
	}
	if ans.Data["probeCached"] != false || ans.Data["probeAgeMs"] != float64(0) {
		t.Fatalf("unexpected cache metadata: %+v", ans.Data)
	}
	if ans.Data["checkedAt"] == "" {
		t.Fatalf("missing checkedAt in data: %+v", ans.Data)
	}

	rawDevs, err := json.Marshal(ans.Data["devices"])
	if err != nil {
		t.Fatal(err)
	}
	var devs []DeviceStatus
	if err := json.Unmarshal(rawDevs, &devs); err != nil {
		t.Fatalf("unmarshal devices failed: %v", err)
	}
	if len(devs) != 3 {
		t.Fatalf("len(devs) = %d, want 3: %+v", len(devs), devs)
	}
	byName := mapDevicesByName(devs)
	win := byName["win-alpha"]
	if !win.Configured || !win.Connected || win.ConnectionState != devicesConnConnected || win.Use != devicesUseInUse || win.Lease == nil {
		t.Fatalf("unexpected win-alpha: %+v", win)
	}
	if win.Lease.SessionID != "sess-101" || win.Lease.Holder != "agent-one" || win.Lease.Project != "proj-a" || win.Lease.OwnerProcessAlive != devicesOwnerAliveYes {
		t.Fatalf("unexpected win-alpha lease: %+v", win.Lease)
	}
	if win.Lease.LastActivityAt == "" || win.Lease.LastActivityAgeSeconds == nil || *win.Lease.LastActivityAgeSeconds != 90 {
		t.Fatalf("unexpected lease activity: %+v", win.Lease)
	}
	ph := byName["phone-beta"]
	if !ph.Configured || !ph.Connected || ph.Use != devicesUseFree {
		t.Fatalf("unexpected phone-beta: %+v", ph)
	}
	extra := byName["SER-200"]
	if extra.Configured || extra.Connected || extra.ConnectionState != devicesConnOffline || extra.Use != devicesUseFree {
		t.Fatalf("unexpected SER-200: %+v", extra)
	}

	// Human-readable output hits the warm cache without mutating lease state.
	now = now.Add(2 * time.Second)
	text, textCode := runDevicesTextForTest(t, "nohist")
	if textCode != 0 {
		t.Fatalf("devices text exited %d: %s", textCode, text)
	}
	for _, want := range []string{
		"NAME", "KIND", "CONFIG", "CONN", "USE", "HOLDER", "REASON", "ACTIVITY",
		"win-alpha", "agent-one/sess-101 (proj-a)", "1m", "..",
		"phone-beta", "SER-200", "offline",
		"Total: 3 device(s) (2 connected, 1 in-use) | leases: ok | adb: ok | probe: cached (2000ms)",
	} {
		if !strings.Contains(text, want) {
			t.Fatalf("human table missing %q:\n%s", want, text)
		}
	}
}

func TestDevicesCmd_FiltersFreshAndTimeout(t *testing.T) {
	setupDevicesProbeTestSeams(t)
	now := time.Date(2026, 12, 29, 8, 5, 0, 0, time.UTC)
	devicesProbeNowFn = func() time.Time { return now }
	devicesLoadConfigFn = func() (remoteHostsConfig, error) {
		return remoteHostsConfig{
			Devices: remoteDevicesConfig{ProbeTimeoutMs: 5000, CacheTTLSeconds: 10},
			Hosts: []remoteHost{
				{Name: "win-1", Kind: remoteHostKindWindows, SSH: "win-1"},
				{Name: "and-1", Kind: remoteHostKindAndroid, Serial: "SER-1"},
			},
		}, nil
	}

	var observedTimeout atomic.Int64
	var sshCalls atomic.Int32
	devicesSSHProbeFn = func(ctx context.Context, host remoteHost, timeout time.Duration) (bool, string) {
		sshCalls.Add(1)
		observedTimeout.Store(int64(timeout))
		return true, devicesConnConnected
	}
	defaultADBRunnerFactory = makeFakeADBFactory(func(ctx context.Context, binary string, args []string) (adbExecResult, error) {
		return adbExecResult{Stdout: []byte("List of devices attached\nSER-1\tdevice\n")}, nil
	})

	// Populate cache via unfiltered call with --timeout.
	ans1, code1 := runDevicesJSONForTest(t, "--timeout", "250ms", "nohist")
	if code1 != 0 || ans1.Data["probeCached"] != false || observedTimeout.Load() != int64(250*time.Millisecond) {
		t.Fatalf("call 1 failed: code=%d data=%+v timeout=%v", code1, ans1.Data, time.Duration(observedTimeout.Load()))
	}

	// Warm cache hit reports cached=true and age.
	now = now.Add(1500 * time.Millisecond)
	ans2, code2 := runDevicesJSONForTest(t, "--kind", "windows", "nohist")
	if code2 != 0 || ans2.Data["probeCached"] != true || ans2.Data["probeAgeMs"] != float64(1500) || sshCalls.Load() != 1 {
		t.Fatalf("call 2 expected warm cache hit: code=%d data=%+v sshCalls=%d", code2, ans2.Data, sshCalls.Load())
	}

	// --fresh bypasses warm cache.
	ans3, code3 := runDevicesJSONForTest(t, "--fresh", "--kind", "android", "nohist")
	if code3 != 0 || ans3.Data["probeCached"] != false || ans3.Data["probeAgeMs"] != float64(0) {
		t.Fatalf("call 3 expected fresh bypass: code=%d data=%+v", code3, ans3.Data)
	}

	// --name matches by serial.
	ans4, code4 := runDevicesJSONForTest(t, "--name", "SER-1", "nohist")
	if code4 != 0 {
		t.Fatalf("call 4 failed: code=%d data=%+v", code4, ans4.Data)
	}
	rawDevs, _ := json.Marshal(ans4.Data["devices"])
	var devs []DeviceStatus
	if err := json.Unmarshal(rawDevs, &devs); err != nil {
		t.Fatal(err)
	}
	if len(devs) != 1 || devs[0].Name != "and-1" {
		t.Fatalf("name filter by serial got %+v, want [and-1]", devs)
	}
}

func TestDevicesCmd_UnconfiguredAndMissingLeaseDirUnknownNotFree(t *testing.T) {
	setupDevicesProbeTestSeams(t)
	devicesSSHProbeFn = func(ctx context.Context, host remoteHost, timeout time.Duration) (bool, string) {
		return true, devicesConnConnected
	}
	defaultADBRunnerFactory = makeFakeADBFactory(func(ctx context.Context, binary string, args []string) (adbExecResult, error) {
		return adbExecResult{Stdout: []byte("List of devices attached\n")}, nil
	})

	corruptDir := t.TempDir()
	if err := os.WriteFile(filepath.Join(corruptDir, "bad.json"), []byte("{not json"), 0o600); err != nil {
		t.Fatal(err)
	}
	missingDir := filepath.Join(t.TempDir(), "does-not-exist")

	for _, tc := range []struct {
		name       string
		leasesDir  string
		wantStatus string
	}{
		{"unconfigured", "", devicesLeasesStatusNotConfigured},
		{"missing", missingDir, devicesLeasesStatusUnknown},
		{"corrupt", corruptDir, devicesLeasesStatusUnknown},
	} {
		t.Run(tc.name, func(t *testing.T) {
			devicesLoadConfigFn = func() (remoteHostsConfig, error) {
				return remoteHostsConfig{
					Devices: remoteDevicesConfig{LeasesDir: tc.leasesDir, ProbeTimeoutMs: 500, CacheTTLSeconds: 0},
					Hosts:   []remoteHost{{Name: "win-1", Kind: remoteHostKindWindows, SSH: "win-1"}},
				}, nil
			}
			ans, code := runDevicesJSONForTest(t, "nohist")
			if code != 0 {
				t.Fatalf("exit = %d, want 0 (%+v)", code, ans)
			}
			if ans.Data["leasesStatus"] != tc.wantStatus {
				t.Fatalf("leasesStatus = %v, want %q", ans.Data["leasesStatus"], tc.wantStatus)
			}
			rawDevs, _ := json.Marshal(ans.Data["devices"])
			var devs []DeviceStatus
			if err := json.Unmarshal(rawDevs, &devs); err != nil {
				t.Fatal(err)
			}
			if len(devs) != 1 || devs[0].Use != devicesUseUnknown {
				t.Fatalf("device use = %+v, want %q (never free)", devs, devicesUseUnknown)
			}
		})
	}
}

func TestDevicesCmd_LeaseFilesByteForByteImmutable(t *testing.T) {
	setupDevicesProbeTestSeams(t)
	leasesDir := t.TempDir()
	leasePath := filepath.Join(leasesDir, "node_box-1.json")
	orig := []byte("{\n  \"schema\": 1,\n  \"id\": \"node:box-1\",\n  \"sessionId\": \"sess-ro\",\n  \"reason\": \"hold\",\n  \"claimedAt\": 1700000000000\n}\n")
	if err := os.WriteFile(leasePath, orig, 0o600); err != nil {
		t.Fatal(err)
	}
	infoBefore, err := os.Stat(leasePath)
	if err != nil {
		t.Fatal(err)
	}
	hashBefore := sha256.Sum256(orig)

	devicesLoadConfigFn = func() (remoteHostsConfig, error) {
		return remoteHostsConfig{
			Devices: remoteDevicesConfig{LeasesDir: leasesDir, ProbeTimeoutMs: 500, CacheTTLSeconds: 5},
			Hosts:   []remoteHost{{Name: "box-1", Kind: remoteHostKindWindows, SSH: "box-1"}},
		}, nil
	}
	devicesSSHProbeFn = func(ctx context.Context, host remoteHost, timeout time.Duration) (bool, string) {
		return true, devicesConnConnected
	}
	defaultADBRunnerFactory = makeFakeADBFactory(func(ctx context.Context, binary string, args []string) (adbExecResult, error) {
		return adbExecResult{Stdout: []byte("List of devices attached\n")}, nil
	})

	if ans, code := runDevicesJSONForTest(t, "nohist"); code != 0 {
		t.Fatalf("json run failed: code=%d %+v", code, ans)
	}
	if ans, code := runDevicesJSONForTest(t, "--fresh", "nohist"); code != 0 {
		t.Fatalf("fresh json run failed: code=%d %+v", code, ans)
	}
	if txt, code := runDevicesTextForTest(t, "--fresh", "nohist"); code != 0 {
		t.Fatalf("fresh text run failed: code=%d %s", code, txt)
	}

	entries, err := os.ReadDir(leasesDir)
	if err != nil || len(entries) != 1 || entries[0].Name() != "node_box-1.json" {
		t.Fatalf("leasesDir entries changed: %v (err=%v)", entries, err)
	}
	after, err := os.ReadFile(leasePath)
	if err != nil {
		t.Fatal(err)
	}
	if sha256.Sum256(after) != hashBefore {
		t.Fatal("lease file bytes changed after devices command runs")
	}
	infoAfter, err := os.Stat(leasePath)
	if err != nil {
		t.Fatal(err)
	}
	if !infoAfter.ModTime().Equal(infoBefore.ModTime()) {
		t.Fatalf("lease file modtime changed: before=%v after=%v", infoBefore.ModTime(), infoAfter.ModTime())
	}
}

func TestDevicesCmd_GuardsDispatchAndNoHist(t *testing.T) {
	setupDevicesProbeTestSeams(t)
	if verbOf("devices") != "devices" {
		t.Fatalf("verbOf(devices) = %q, want devices", verbOf("devices"))
	}
	if verbOf("device") != "device" {
		t.Fatalf("verbOf(device) = %q, want device", verbOf("device"))
	}
	if queryCollectors["devices"] == nil {
		t.Fatal("query devices collector must remain registered and distinct from filedo devices")
	}

	for _, args := range [][]string{
		{"--dry-run"},
		{"--atomic"},
		{"--plan-out", "plan.json"},
		{"--max-files", "1"},
		{"--resume"},
	} {
		ans, code := runDevicesJSONForTest(t, args...)
		if code != 10 {
			t.Fatalf("%v: want exit 10, got %d (%+v)", args, code, ans)
		}
	}

	// Verify nohist disables HistoryLogger.
	devicesLoadConfigFn = func() (remoteHostsConfig, error) {
		return remoteHostsConfig{Devices: defaultRemoteDevicesConfig()}, nil
	}
	defaultADBRunnerFactory = makeFakeADBFactory(func(ctx context.Context, binary string, args []string) (adbExecResult, error) {
		return adbExecResult{Stdout: []byte("List of devices attached\n")}, nil
	})
	resetRunOutcome()
	oldJSON, oldOut, oldIH := jsonOutputMode, jsonAnswerOut, globalInterruptHandler
	var buf bytes.Buffer
	jsonOutputMode, jsonAnswerOut = true, &buf
	globalInterruptHandler = newInterruptHandlerNoSignals()
	defer func() {
		jsonOutputMode, jsonAnswerOut, globalInterruptHandler = oldJSON, oldOut, oldIH
		resetRunOutcome()
	}()
	hl := NewHistoryLogger([]string{"filedo", "devices", "nohist"})
	if err := dispatchLine([]string{"devices", "nohist"}, hl, false); err != nil {
		t.Fatalf("devices nohist failed: %v", err)
	}
	if hl.enabled {
		t.Fatal("expected HistoryLogger.enabled == false with nohist")
	}
}

func setupDevicesMutationTestSeams(t *testing.T) (string, time.Time) {
	t.Helper()
	setupDevicesProbeTestSeams(t)
	t.Setenv("SZA_AGENT_ID", "")
	t.Setenv("FILEDO_DEVICE_HOLDER", "")

	oldAgents := devicesLoadAgentsConfigFn
	oldStoreNow := devicesLeaseStoreNowFn
	oldStoreProbe := devicesLeaseStoreProbeProcessFn
	t.Cleanup(func() {
		devicesLoadAgentsConfigFn = oldAgents
		devicesLeaseStoreNowFn = oldStoreNow
		devicesLeaseStoreProbeProcessFn = oldStoreProbe
	})

	now := time.Date(2026, 12, 29, 9, 0, 0, 0, time.UTC)
	leasesDir := t.TempDir()
	devicesLeaseStoreNowFn = func() time.Time { return now }
	devicesLeaseNowFn = func() time.Time { return now }
	devicesProbeNowFn = func() time.Time { return now }
	devicesLeaseStoreProbeProcessFn = func(pid int) (deviceLeaseProcessProbe, error) {
		if pid == 999999 {
			return deviceLeaseProcessProbe{Running: false}, nil
		}
		return deviceLeaseProcessProbe{
			Running:    true,
			HasStart:   true,
			StartedAt:  now.Add(-15 * time.Minute),
			StartTicks: int64(pid) * 1000,
		}, nil
	}
	devicesLeaseProbeProcessFn = func(pid int) (leaseProcessProbeResult, error) {
		if pid == 999999 {
			return leaseProcessProbeResult{running: false}, nil
		}
		return leaseProcessProbeResult{
			running:   true,
			hasStart:  true,
			startedAt: now.Add(-15 * time.Minute),
		}, nil
	}
	devicesLoadAgentsConfigFn = func() (agentsConfig, error) {
		return defaultAgentsConfig(""), nil
	}
	devicesLoadConfigFn = func() (remoteHostsConfig, error) {
		dcfg := defaultRemoteDevicesConfig().withLeaseDefaults()
		dcfg.LeasesDir = leasesDir
		dcfg.ProbeTimeoutMs = 500
		dcfg.CacheTTLSeconds = 0
		return remoteHostsConfig{
			Devices: dcfg,
			Hosts: []remoteHost{
				{Name: "win-a", Kind: remoteHostKindWindows, SSH: "win-a"},
				{Name: "win-b", Kind: remoteHostKindWindows, SSH: "win-b"},
				{Name: "phone-1", Kind: remoteHostKindAndroid, Serial: "SER-1"},
			},
		}, nil
	}
	devicesSSHProbeFn = func(ctx context.Context, host remoteHost, timeout time.Duration) (bool, string) {
		return true, devicesConnConnected
	}
	defaultADBRunnerFactory = makeFakeADBFactory(func(ctx context.Context, binary string, args []string) (adbExecResult, error) {
		return adbExecResult{Stdout: []byte("List of devices attached\nSER-1\tdevice\n")}, nil
	})
	return leasesDir, now
}

func TestDevicesCmd_ListBackwardCompatibleAndReadOnly(t *testing.T) {
	leasesDir, now := setupDevicesMutationTestSeams(t)
	leasePath := filepath.Join(leasesDir, "node_win-a.json")
	orig := []byte("{\n  \"schema\": 1,\n  \"id\": \"node:win-a\",\n  \"sessionId\": \"sess-ro\",\n  \"claimedAt\": 1700000000000\n}\n")
	if err := os.WriteFile(leasePath, orig, 0o600); err != nil {
		t.Fatal(err)
	}
	hashBefore := sha256.Sum256(orig)

	bareAns, bareCode := runDevicesJSONForTest(t, "nohist")
	listAns, listCode := runDevicesJSONForTest(t, "list", "nohist")
	if bareCode != 0 || listCode != 0 {
		t.Fatalf("codes bare=%d list=%d", bareCode, listCode)
	}
	bareRaw, _ := json.Marshal(bareAns.Data)
	listRaw, _ := json.Marshal(listAns.Data)
	if string(bareRaw) != string(listRaw) {
		t.Fatalf("devices list differs from bare devices:\nbare=%s\nlist=%s", bareRaw, listRaw)
	}

	listText, listTextCode := runDevicesTextForTest(t, "list", "--kind", "windows", "nohist")
	if listTextCode != 0 || !strings.Contains(listText, "win-a") || !strings.Contains(listText, "sess-ro") {
		t.Fatalf("unexpected list text (code=%d):\n%s", listTextCode, listText)
	}
	if _, _, err := parseDevicesArgs([]string{"list"}); failureExitCode(err) != 10 {
		t.Fatalf("parseDevicesArgs itself must stay unchanged for FILEDO-1911: got %v", err)
	}

	// Ensure no file mutation occurred.
	_ = now
	after, err := os.ReadFile(leasePath)
	if err != nil {
		t.Fatal(err)
	}
	if sha256.Sum256(after) != hashBefore {
		t.Fatal("devices list modified lease bytes")
	}
	entries, err := os.ReadDir(leasesDir)
	if err != nil || len(entries) != 1 {
		t.Fatalf("devices list changed directory entries: %v (err=%v)", entries, err)
	}
}

func TestDevicesCmd_ClaimAlreadyMineBusyRollbackAndAny(t *testing.T) {
	leasesDir, now := setupDevicesMutationTestSeams(t)

	// Single claim with full metadata.
	ans, code := runDevicesJSONForTest(t, "claim", "win-a", "--reason", "smoke", "--holder", "sub-1", "--session", "sess-a", "--project", "proj-x", "--owner-pid", "1234", "--transcript", "C:/logs/t.jsonl", "nohist")
	if code != 0 || ans.Status != "done" || ans.Data["outcome"] != deviceLeaseOutcomeClaimed || ans.Data["claimed"] != true {
		t.Fatalf("claim failed: code=%d ans=%+v", code, ans)
	}
	rawFile, err := os.ReadFile(filepath.Join(leasesDir, "node_win-a.json"))
	if err != nil {
		t.Fatal(err)
	}
	var rec deviceLeaseRecord
	if err := json.Unmarshal(rawFile, &rec); err != nil {
		t.Fatal(err)
	}
	if rec.ID != "node:win-a" || rec.SessionID != "sess-a" || rec.Holder != "sub-1" || rec.Project != "proj-x" || rec.Reason != "smoke" || rec.OwnerPID != 1234 || rec.TranscriptPath != "C:/logs/t.jsonl" {
		t.Fatalf("unexpected written lease: %+v", rec)
	}
	origClaimedAt := rec.ClaimedAt

	// Idempotent re-claim keeps claimedAt frozen.
	now = now.Add(2 * time.Minute)
	devicesLeaseStoreNowFn = func() time.Time { return now }
	ans2, code2 := runDevicesJSONForTest(t, "claim", "win-a", "--holder", "SUB-1", "--session", "sess-a", "--owner-pid", "1234", "nohist")
	if code2 != 0 || ans2.Status != "done" || ans2.Data["outcome"] != deviceLeaseOutcomeAlreadyMine || ans2.Data["claimed"] != true {
		t.Fatalf("re-claim failed: code=%d ans=%+v", code2, ans2)
	}
	rawFile2, _ := os.ReadFile(filepath.Join(leasesDir, "node_win-a.json"))
	var rec2 deviceLeaseRecord
	_ = json.Unmarshal(rawFile2, &rec2)
	if rec2.ClaimedAt != origClaimedAt {
		t.Fatalf("re-claim changed claimedAt: before=%d after=%d", origClaimedAt, rec2.ClaimedAt)
	}

	// Foreign claim gets normal exit-0 busy answer with claimed=false.
	busyAns, busyCode := runDevicesJSONForTest(t, "claim", "win-a", "--session", "sess-b", "--holder", "other", "--owner-pid", "5678", "nohist")
	if busyCode != 0 || busyAns.Status != "done" || busyAns.Data["outcome"] != deviceLeaseOutcomeBusy || busyAns.Data["claimed"] != false {
		t.Fatalf("busy claim unexpected: code=%d ans=%+v", busyCode, busyAns)
	}
	busyRaw, _ := json.Marshal(busyAns.Data["busy"])
	if !strings.Contains(string(busyRaw), "sess-a") || !strings.Contains(string(busyRaw), "sub-1") || !strings.Contains(string(busyRaw), "smoke") {
		t.Fatalf("busy holder details missing: %s", busyRaw)
	}

	// Multi-key claim rolls back newly created win-b when win-a is busy.
	rbAns, rbCode := runDevicesJSONForTest(t, "claim", "win-b", "win-a", "--session", "sess-b", "--owner-pid", "5678", "nohist")
	if rbCode != 0 || rbAns.Data["outcome"] != deviceLeaseOutcomeBusy || rbAns.Data["claimed"] != false {
		t.Fatalf("rollback claim unexpected: code=%d ans=%+v", rbCode, rbAns)
	}
	if _, err := os.Stat(filepath.Join(leasesDir, "node_win-b.json")); !os.IsNotExist(err) {
		t.Fatalf("expected win-b rollback deletion, stat err=%v", err)
	}

	// --any picks first free (win-b).
	anyAns, anyCode := runDevicesJSONForTest(t, "claim", "win-a", "win-b", "--any", "--session", "sess-b", "--owner-pid", "5678", "nohist")
	if anyCode != 0 || anyAns.Data["outcome"] != deviceLeaseOutcomeClaimed || anyAns.Data["claimed"] != true {
		t.Fatalf("--any claim failed: code=%d ans=%+v", anyCode, anyAns)
	}
	keysRaw, _ := json.Marshal(anyAns.Data["keys"])
	if string(keysRaw) != `["node:win-b"]` {
		t.Fatalf("--any keys = %s, want [\"node:win-b\"]", keysRaw)
	}

	// Human output works for both claimed and busy.
	claimText, claimTextCode := runDevicesTextForTest(t, "claim", "phone-1", "--session", "sess-b", "--owner-pid", "5678", "nohist")
	if claimTextCode != 0 || !strings.Contains(claimText, "claimed: SER-1") {
		t.Fatalf("claim text unexpected (code=%d): %q", claimTextCode, claimText)
	}
	busyText, busyTextCode := runDevicesTextForTest(t, "claim", "win-a", "--session", "sess-b", "--owner-pid", "5678", "nohist")
	if busyTextCode != 0 || !strings.Contains(busyText, "busy:") || !strings.Contains(busyText, "sess-a") {
		t.Fatalf("busy text unexpected (code=%d): %q", busyTextCode, busyText)
	}
}

func TestDevicesCmd_ReleaseRenewAndSweep(t *testing.T) {
	leasesDir, now := setupDevicesMutationTestSeams(t)

	// Claim two leases under sess-a/sub-1 and one owner-hold + one dead + one corrupt + one unknown schema.
	if ans, code := runDevicesJSONForTest(t, "claim", "win-a", "win-b", "--session", "sess-a", "--holder", "sub-1", "--owner-pid", "2222", "nohist"); code != 0 || ans.Data["claimed"] != true {
		t.Fatalf("seed claim failed: code=%d ans=%+v", code, ans)
	}
	origRaw, _ := os.ReadFile(filepath.Join(leasesDir, "node_win-a.json"))
	var origRec deviceLeaseRecord
	_ = json.Unmarshal(origRaw, &origRec)

	// Foreign and sibling release refused (exit 10, reason conflict).
	for _, tc := range []struct {
		name string
		args []string
	}{
		{"foreign", []string{"release", "win-a", "--session", "sess-other", "nohist"}},
		{"sibling", []string{"release", "win-a", "--session", "sess-a", "--holder", "sub-2", "nohist"}},
	} {
		t.Run(tc.name+"-release-refused", func(t *testing.T) {
			ans, code := runDevicesJSONForTest(t, tc.args...)
			if code != 10 || ans.Status != "refused" || ans.Reason != reasonConflict || ans.Data["outcome"] != deviceLeaseOutcomeRefused {
				t.Fatalf("expected conflict refusal: code=%d ans=%+v", code, ans)
			}
		})
	}

	// Foreign and sibling renew refused (exit 10, reason conflict).
	for _, tc := range []struct {
		name string
		args []string
	}{
		{"foreign", []string{"renew", "win-a", "--session", "sess-other", "nohist"}},
		{"sibling", []string{"renew", "win-a", "--session", "sess-a", "--holder", "sub-2", "nohist"}},
	} {
		t.Run(tc.name+"-renew-refused", func(t *testing.T) {
			ans, code := runDevicesJSONForTest(t, tc.args...)
			if code != 10 || ans.Status != "refused" || ans.Reason != reasonConflict || ans.Data["outcome"] != deviceLeaseOutcomeRefused {
				t.Fatalf("expected renew conflict refusal: code=%d ans=%+v", code, ans)
			}
		})
	}

	// Renew own target advances lastSeenAt while keeping claimedAt frozen.
	now = now.Add(3 * time.Minute)
	devicesLeaseStoreNowFn = func() time.Time { return now }
	renAns, renCode := runDevicesJSONForTest(t, "renew", "win-a", "--session", "sess-a", "--holder", "sub-1", "nohist")
	if renCode != 0 || renAns.Status != "done" || renAns.Data["outcome"] != deviceLeaseOutcomeRenewed {
		t.Fatalf("renew failed: code=%d ans=%+v", renCode, renAns)
	}
	renRaw, _ := os.ReadFile(filepath.Join(leasesDir, "node_win-a.json"))
	var renRec deviceLeaseRecord
	_ = json.Unmarshal(renRaw, &renRec)
	if renRec.ClaimedAt != origRec.ClaimedAt || renRec.LastSeenAt != now.UnixMilli() {
		t.Fatalf("renew timestamps wrong: before=%+v after=%+v wantLastSeen=%d", origRec, renRec, now.UnixMilli())
	}

	// Renew --all and absent.
	renAllText, renAllCode := runDevicesTextForTest(t, "renew", "--all", "--session", "sess-a", "--holder", "sub-1", "nohist")
	if renAllCode != 0 || !strings.Contains(renAllText, "renewed:") {
		t.Fatalf("renew --all text unexpected (code=%d): %q", renAllCode, renAllText)
	}
	renAbsAns, renAbsCode := runDevicesJSONForTest(t, "renew", "phone-1", "--session", "sess-a", "--holder", "sub-1", "nohist")
	if renAbsCode != 0 || renAbsAns.Data["outcome"] != deviceLeaseOutcomeAbsent {
		t.Fatalf("renew absent unexpected: code=%d ans=%+v", renAbsCode, renAbsAns)
	}

	// Seed owner-hold, dead ownerPid, corrupt (>60s), and unknown schema.
	holdPath := filepath.Join(leasesDir, "node_hold.json")
	if err := os.WriteFile(holdPath, []byte(`{"schema":1,"id":"node:hold","sessionId":"owner-hold","claimedAt":1700000000000}`), 0o600); err != nil {
		t.Fatal(err)
	}
	deadPath := filepath.Join(leasesDir, "node_dead.json")
	if err := os.WriteFile(deadPath, []byte(`{"schema":1,"id":"node:dead","sessionId":"sess-dead","claimedAt":1700000000000,"lastSeenAt":1700000000000,"ownerPid":999999,"ownerPidStartTicks":1}`), 0o600); err != nil {
		t.Fatal(err)
	}
	corruptPath := filepath.Join(leasesDir, "corrupt.json")
	if err := os.WriteFile(corruptPath, []byte("{bad"), 0o600); err != nil {
		t.Fatal(err)
	}
	oldMod := now.Add(-2 * time.Minute)
	if err := os.Chtimes(corruptPath, oldMod, oldMod); err != nil {
		t.Fatal(err)
	}
	unknownPath := filepath.Join(leasesDir, "future.json")
	if err := os.WriteFile(unknownPath, []byte(`{"schema":99,"id":"node:future"}`), 0o600); err != nil {
		t.Fatal(err)
	}

	// owner-hold release and --owner-session owner-hold are refused.
	if ans, code := runDevicesJSONForTest(t, "release", "node:hold", "--session", "sess-a", "nohist"); code != 10 || ans.Reason != reasonConflict {
		t.Fatalf("owner-hold release not refused: code=%d ans=%+v", code, ans)
	}
	if ans, code := runDevicesJSONForTest(t, "release", "--owner-session", "owner-hold", "nohist"); code != 10 || ans.Reason != reasonConflict {
		t.Fatalf("--owner-session owner-hold not refused: code=%d ans=%+v", code, ans)
	}

	// Sweep removes dead + old corrupt, keeps live (win-a, win-b) + owner-hold, skips unknown schema.
	swAns, swCode := runDevicesJSONForTest(t, "sweep", "nohist")
	if swCode != 0 || swAns.Status != "done" || swAns.Data["outcome"] != "swept" {
		t.Fatalf("sweep failed: code=%d ans=%+v", swCode, swAns)
	}
	if swAns.Numbers["removed"] != float64(2) || swAns.Numbers["kept"] != float64(3) || swAns.Numbers["skippedUnknown"] != float64(1) {
		t.Fatalf("sweep numbers unexpected: %+v", swAns.Numbers)
	}
	if _, err := os.Stat(deadPath); !os.IsNotExist(err) {
		t.Fatal("dead lease should have been swept")
	}
	if _, err := os.Stat(corruptPath); !os.IsNotExist(err) {
		t.Fatal("old corrupt lease should have been swept")
	}
	if _, err := os.Stat(holdPath); err != nil {
		t.Fatalf("owner-hold must stay: %v", err)
	}
	if _, err := os.Stat(unknownPath); err != nil {
		t.Fatalf("unknown schema must stay: %v", err)
	}
	swText, swTextCode := runDevicesTextForTest(t, "sweep", "nohist")
	if swTextCode != 0 || !strings.Contains(swText, "swept: removed=0") {
		t.Fatalf("sweep text unexpected (code=%d): %q", swTextCode, swText)
	}

	// Release single own target, absent target, then --all, then --owner-session.
	relAns, relCode := runDevicesJSONForTest(t, "release", "win-a", "--session", "sess-a", "--holder", "sub-1", "nohist")
	if relCode != 0 || relAns.Data["outcome"] != deviceLeaseOutcomeReleased {
		t.Fatalf("release own failed: code=%d ans=%+v", relCode, relAns)
	}
	absAns, absCode := runDevicesJSONForTest(t, "release", "win-a", "--session", "sess-a", "--holder", "sub-1", "nohist")
	if absCode != 0 || absAns.Data["outcome"] != deviceLeaseOutcomeAbsent {
		t.Fatalf("release absent failed: code=%d ans=%+v", absCode, absAns)
	}
	allText, allCode := runDevicesTextForTest(t, "release", "--all", "--session", "sess-a", "--holder", "sub-1", "nohist")
	if allCode != 0 || !strings.Contains(allText, "released: node:win-b") {
		t.Fatalf("release --all text unexpected (code=%d): %q", allCode, allText)
	}

	// Finished-session cleanup via --owner-session skips liveness checks.
	if _, code := runDevicesJSONForTest(t, "claim", "phone-1", "--session", "sess-done", "--owner-pid", "3333", "nohist"); code != 0 {
		t.Fatalf("claim for owner-session failed: %d", code)
	}
	forceAns, forceCode := runDevicesJSONForTest(t, "release", "--owner-session", "sess-done", "nohist")
	if forceCode != 0 || forceAns.Data["outcome"] != deviceLeaseOutcomeReleased {
		t.Fatalf("--owner-session release failed: code=%d ans=%+v", forceCode, forceAns)
	}
}

func TestDevicesCmd_NotConfiguredAndUnreadableErrors(t *testing.T) {
	setupDevicesMutationTestSeams(t)
	regularFile := filepath.Join(t.TempDir(), "not-a-dir")
	if err := os.WriteFile(regularFile, []byte("x"), 0o600); err != nil {
		t.Fatal(err)
	}

	cases := []struct {
		name string
		args []string
	}{
		{"claim", []string{"claim", "win-a", "--session", "s", "nohist"}},
		{"release", []string{"release", "win-a", "--session", "s", "nohist"}},
		{"renew", []string{"renew", "win-a", "--session", "s", "nohist"}},
		{"sweep", []string{"sweep", "nohist"}},
	}

	for _, tc := range cases {
		t.Run("not-configured-"+tc.name, func(t *testing.T) {
			devicesLoadConfigFn = func() (remoteHostsConfig, error) {
				return remoteHostsConfig{Devices: defaultRemoteDevicesConfig().withLeaseDefaults()}, nil
			}
			ans, code := runDevicesJSONForTest(t, tc.args...)
			if code != 10 || ans.Status != "refused" || ans.Reason != reasonNotConfigured {
				t.Fatalf("%s not-configured: code=%d ans=%+v", tc.name, code, ans)
			}
		})
		t.Run("unreadable-"+tc.name, func(t *testing.T) {
			devicesLoadConfigFn = func() (remoteHostsConfig, error) {
				dcfg := defaultRemoteDevicesConfig().withLeaseDefaults()
				dcfg.LeasesDir = regularFile
				return remoteHostsConfig{Devices: dcfg}, nil
			}
			ans, code := runDevicesJSONForTest(t, tc.args...)
			if code != 15 || ans.Reason != reasonUnreadable {
				t.Fatalf("%s unreadable: code=%d ans=%+v", tc.name, code, ans)
			}
		})
	}
}

func TestDevicesCmd_MutatingArgValidationAndGuards(t *testing.T) {
	setupDevicesMutationTestSeams(t)

	for _, bad := range [][]string{
		{"claim"},
		{"claim", "--bogus", "win-a"},
		{"claim", "win-a", "--any=maybe"},
		{"claim", "win-a", "--holder", "-bad"},
		{"claim", "win-a", "--session", "  "},
		{"claim", "win-a", "--project", "bad\nproj"},
		{"claim", "win-a", "--owner-pid", "-2"},
		{"claim", "win-a", "--owner-pid", "abc"},
		{"claim", "win-a", "--reason", "bad\treason"},
		{"claim", "win-a", "--transcript", " "},
		{"release"},
		{"release", "win-a", "--all"},
		{"release", "win-a", "--owner-session", "s1"},
		{"release", "--bogus", "win-a"},
		{"renew"},
		{"renew", "win-a", "--all"},
		{"renew", "--bogus", "win-a"},
		{"sweep", "extra"},
		{"sweep", "--bogus"},
		{"claim", "win-a", "--dry-run"},
		{"claim", "win-a", "--atomic"},
		{"claim", "win-a", "--plan-out", "p.json"},
		{"release", "win-a", "--dry-run"},
		{"renew", "win-a", "--dry-run"},
		{"sweep", "--dry-run"},
	} {
		ans, code := runDevicesJSONForTest(t, bad...)
		if code != 10 {
			t.Fatalf("%v: want exit 10, got %d (%+v)", bad, code, ans)
		}
	}

	// Verify nohist disables HistoryLogger on mutating subcommands too.
	resetRunOutcome()
	oldJSON, oldOut, oldIH := jsonOutputMode, jsonAnswerOut, globalInterruptHandler
	var buf bytes.Buffer
	jsonOutputMode, jsonAnswerOut = true, &buf
	globalInterruptHandler = newInterruptHandlerNoSignals()
	defer func() {
		jsonOutputMode, jsonAnswerOut, globalInterruptHandler = oldJSON, oldOut, oldIH
		resetRunOutcome()
	}()
	hl := NewHistoryLogger([]string{"filedo", "devices", "sweep", "nohist"})
	if err := dispatchLine([]string{"devices", "sweep", "nohist"}, hl, false); err != nil {
		t.Fatalf("devices sweep nohist failed: %v", err)
	}
	if hl.enabled {
		t.Fatal("expected HistoryLogger.enabled == false on devices sweep nohist")
	}
}

func TestDevicesCmd_NoHardcodedCanonOrDeviceNames(t *testing.T) {
	data, err := os.ReadFile("devices_cmd_windows.go")
	if err != nil {
		t.Fatal(err)
	}
	text := strings.ToLower(string(data))
	for _, banned := range []string{
		"hw11", "staging", "w25", "szamedia",
		"sza-unified-rules", "canonr-", "device-lease.ps1", `p:\contracts`, ".sza",
	} {
		if strings.Contains(text, banned) {
			t.Fatalf("devices_cmd_windows.go contains banned hardcoded token %q", banned)
		}
	}
}
