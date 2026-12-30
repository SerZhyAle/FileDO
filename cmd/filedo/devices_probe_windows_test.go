//go:build windows

package main

import (
	"context"
	"crypto/sha256"
	"encoding/json"
	"errors"
	"os"
	"os/exec"
	"path/filepath"
	"reflect"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"filedo/statedir"
)

func setupDevicesProbeTestSeams(t *testing.T) string {
	t.Helper()
	stateDir := t.TempDir()
	t.Setenv(statedir.EnvOverride, stateDir)

	savedNow := devicesProbeNowFn
	savedLoadCfg := devicesLoadConfigFn
	savedLoadLeases := devicesLoadLeasesFn
	savedSSHLook := devicesSSHLookPathFn
	savedSSHExec := devicesSSHExecFn
	savedSSHProbe := devicesSSHProbeFn
	savedADBFactory := defaultADBRunnerFactory
	savedLeaseNow := devicesLeaseNowFn
	savedLeaseProbe := devicesLeaseProbeProcessFn

	t.Cleanup(func() {
		devicesProbeNowFn = savedNow
		devicesLoadConfigFn = savedLoadCfg
		devicesLoadLeasesFn = savedLoadLeases
		devicesSSHLookPathFn = savedSSHLook
		devicesSSHExecFn = savedSSHExec
		devicesSSHProbeFn = savedSSHProbe
		defaultADBRunnerFactory = savedADBFactory
		devicesLeaseNowFn = savedLeaseNow
		devicesLeaseProbeProcessFn = savedLeaseProbe
	})
	return stateDir
}

func makeFakeADBFactory(fn func(ctx context.Context, binary string, args []string) (adbExecResult, error)) func(remoteHostsConfig) *adbRunner {
	return func(cfg remoteHostsConfig) *adbRunner {
		return &adbRunner{
			Config:   cfg,
			LookPath: func(string) (string, error) { return `C:\fake\adb.exe`, nil },
			Stat:     func(string) (os.FileInfo, error) { return nil, os.ErrNotExist },
			Exec:     fn,
		}
	}
}

func TestDevicesProbe_SSHArgsAndValidation(t *testing.T) {
	args, err := buildSSHProbeArgs(remoteHost{Name: "alpha", SSH: "user@box-a"}, 2500*time.Millisecond)
	if err != nil {
		t.Fatalf("unexpected error: %v", err)
	}
	want := []string{"-T", "-o", "BatchMode=yes", "-o", "ConnectTimeout=3", "-o", "ConnectionAttempts=1", "--", "user@box-a", "exit", "0"}
	if !reflect.DeepEqual(args, want) {
		t.Fatalf("args = %v, want %v", args, want)
	}

	argsShort, err := buildSSHProbeArgs(remoteHost{Name: "alpha", SSH: "box-a"}, 150*time.Millisecond)
	if err != nil {
		t.Fatalf("unexpected error for short timeout: %v", err)
	}
	if argsShort[4] != "ConnectTimeout=1" {
		t.Fatalf("ConnectTimeout arg = %q, want ConnectTimeout=1", argsShort[4])
	}

	if _, err := buildSSHProbeArgs(remoteHost{Name: "bad", SSH: "-oProxyCommand=calc"}, time.Second); err == nil {
		t.Fatal("expected error for option-injecting ssh target")
	}
}

func TestDevicesProbe_ConcurrentSSHBoundedTimeout(t *testing.T) {
	setupDevicesProbeTestSeams(t)
	devicesLoadConfigFn = func() (remoteHostsConfig, error) {
		return remoteHostsConfig{
			Devices: remoteDevicesConfig{ProbeTimeoutMs: 500, CacheTTLSeconds: 0},
			Hosts: []remoteHost{
				{Name: "fast-1", Kind: remoteHostKindWindows, SSH: "fast-1"},
				{Name: "hung-1", Kind: remoteHostKindWindows, SSH: "hung-1"},
				{Name: "fast-2", Kind: remoteHostKindWindows, SSH: "fast-2"},
			},
		}, nil
	}
	defaultADBRunnerFactory = makeFakeADBFactory(func(ctx context.Context, binary string, args []string) (adbExecResult, error) {
		return adbExecResult{Stdout: []byte("List of devices attached\n")}, nil
	})

	var fastDone atomic.Int32
	fastFinishedAt := make(chan time.Time, 2)
	start := time.Now()

	devicesSSHProbeFn = func(ctx context.Context, host remoteHost, timeout time.Duration) (bool, string) {
		if host.Name == "hung-1" {
			<-ctx.Done()
			return false, devicesConnDisconnected
		}
		time.Sleep(25 * time.Millisecond)
		fastDone.Add(1)
		fastFinishedAt <- time.Now()
		return true, devicesConnConnected
	}

	snap, err := CollectDevicesSnapshot(context.Background(), DevicesSnapshotOptions{Timeout: 250 * time.Millisecond})
	elapsed := time.Since(start)
	if err != nil {
		t.Fatalf("CollectDevicesSnapshot error: %v", err)
	}
	if elapsed > 2*time.Second {
		t.Fatalf("snapshot took %s, expected bounded concurrent completion", elapsed)
	}
	if fastDone.Load() != 2 {
		t.Fatalf("fast hosts finished = %d, want 2", fastDone.Load())
	}
	for i := 0; i < 2; i++ {
		ts := <-fastFinishedAt
		if ts.Sub(start) >= 200*time.Millisecond {
			t.Fatalf("fast host %d delayed by hung host: %s", i, ts.Sub(start))
		}
	}

	byName := mapDevicesByName(snap.Devices)
	if !byName["fast-1"].Connected || byName["fast-1"].ConnectionState != devicesConnConnected {
		t.Fatalf("fast-1 = %+v, want connected", byName["fast-1"])
	}
	if !byName["fast-2"].Connected || byName["fast-2"].ConnectionState != devicesConnConnected {
		t.Fatalf("fast-2 = %+v, want connected", byName["fast-2"])
	}
	if byName["hung-1"].Connected || byName["hung-1"].ConnectionState != devicesConnDisconnected {
		t.Fatalf("hung-1 = %+v, want disconnected", byName["hung-1"])
	}
}

func TestDevicesProbe_HelperProcess(t *testing.T) {
	if os.Getenv("FILEDO_TEST_SSH_PROBE_HELPER") != "1" {
		return
	}
	time.Sleep(30 * time.Second)
	os.Exit(0)
}

func TestDevicesProbe_SSHRealProcessKilledOnTimeout(t *testing.T) {
	t.Setenv("FILEDO_TEST_SSH_PROBE_HELPER", "1")
	ctx, cancel := context.WithTimeout(context.Background(), 200*time.Millisecond)
	defer cancel()

	start := time.Now()
	connected, state := defaultSSHProbeExec(ctx, os.Args[0], []string{"-test.run=^TestDevicesProbe_HelperProcess$"})
	elapsed := time.Since(start)
	if connected || state != devicesConnDisconnected {
		t.Fatalf("got (%v, %q), want (false, %q)", connected, state, devicesConnDisconnected)
	}
	if elapsed > 3*time.Second {
		t.Fatalf("timed-out process took %s to terminate, expected quick kill", elapsed)
	}
}

func TestDevicesProbe_SSHMissingBinary(t *testing.T) {
	setupDevicesProbeTestSeams(t)
	devicesLoadConfigFn = func() (remoteHostsConfig, error) {
		return remoteHostsConfig{
			Devices: remoteDevicesConfig{ProbeTimeoutMs: 500, CacheTTLSeconds: 0},
			Hosts:   []remoteHost{{Name: "node-a", Kind: remoteHostKindWindows, SSH: "node-a"}},
		}, nil
	}
	devicesSSHLookPathFn = func(string) (string, error) { return "", exec.ErrNotFound }
	defaultADBRunnerFactory = makeFakeADBFactory(func(ctx context.Context, binary string, args []string) (adbExecResult, error) {
		return adbExecResult{Stdout: []byte("List of devices attached\n")}, nil
	})

	snap, err := CollectDevicesSnapshot(context.Background(), DevicesSnapshotOptions{})
	if err != nil {
		t.Fatalf("unexpected error: %v", err)
	}
	if len(snap.Devices) != 1 || snap.Devices[0].Connected || snap.Devices[0].ConnectionState != devicesConnUnknown {
		t.Fatalf("devices = %+v, want single unknown node", snap.Devices)
	}
}

func TestDevicesProbe_ADBMergeConfiguredAndUnconfigured(t *testing.T) {
	setupDevicesProbeTestSeams(t)
	devicesLoadConfigFn = func() (remoteHostsConfig, error) {
		return remoteHostsConfig{
			Devices: remoteDevicesConfig{ProbeTimeoutMs: 500, CacheTTLSeconds: 0},
			Hosts: []remoteHost{
				{Name: "phone-online", Kind: remoteHostKindAndroid, Serial: "SER-1"},
				{Name: "phone-offline", Kind: remoteHostKindAndroid, Serial: "SER-2"},
				{Name: "phone-unauth", Kind: remoteHostKindAndroid, Serial: "SER-3"},
				{Name: "phone-absent", Kind: remoteHostKindAndroid, Serial: "SER-4"},
			},
		}, nil
	}
	var seenArgs []string
	defaultADBRunnerFactory = makeFakeADBFactory(func(ctx context.Context, binary string, args []string) (adbExecResult, error) {
		seenArgs = append([]string(nil), args...)
		out := strings.Join([]string{
			"List of devices attached",
			"SER-1\tdevice usb:1-1 product:p1 model:ModelOne transport_id:1",
			"SER-2\toffline usb:1-2 transport_id:2",
			"SER-3\tunauthorized usb:1-3 transport_id:3",
			"SER-Z\tdevice usb:1-4 product:pz model:ModelZ transport_id:4",
			"SER-A\tdevice usb:1-5 product:pa model:ModelA transport_id:5",
		}, "\n")
		return adbExecResult{Stdout: []byte(out)}, nil
	})

	snap, err := CollectDevicesSnapshot(context.Background(), DevicesSnapshotOptions{})
	if err != nil {
		t.Fatalf("unexpected error: %v", err)
	}
	if !reflect.DeepEqual(seenArgs, []string{"devices", "-l"}) {
		t.Fatalf("adb args = %v, want [devices -l]", seenArgs)
	}
	if snap.ADBStatus != devicesADBStatusOK {
		t.Fatalf("adbStatus = %q, want ok", snap.ADBStatus)
	}
	if len(snap.Devices) != 6 {
		t.Fatalf("got %d devices, want 6: %+v", len(snap.Devices), snap.Devices)
	}

	// Configured hosts retain config order; unconfigured ADB devices are sorted ascending after them.
	wantOrder := []string{"phone-online", "phone-offline", "phone-unauth", "phone-absent", "SER-A", "SER-Z"}
	for i, name := range wantOrder {
		if snap.Devices[i].Name != name {
			t.Fatalf("device[%d].Name = %q, want %q", i, snap.Devices[i].Name, name)
		}
	}

	byName := mapDevicesByName(snap.Devices)
	if !byName["phone-online"].Connected || byName["phone-online"].ConnectionState != devicesConnConnected || !byName["phone-online"].Configured {
		t.Fatalf("phone-online = %+v", byName["phone-online"])
	}
	if byName["phone-online"].Model != "ModelOne" || byName["phone-online"].Product != "p1" {
		t.Fatalf("phone-online metadata = %+v", byName["phone-online"])
	}
	if byName["phone-offline"].Connected || byName["phone-offline"].ConnectionState != devicesConnOffline {
		t.Fatalf("phone-offline = %+v", byName["phone-offline"])
	}
	if byName["phone-unauth"].Connected || byName["phone-unauth"].ConnectionState != devicesConnUnauthorized {
		t.Fatalf("phone-unauth = %+v", byName["phone-unauth"])
	}
	if byName["phone-absent"].Connected || byName["phone-absent"].ConnectionState != devicesConnDisconnected {
		t.Fatalf("phone-absent = %+v", byName["phone-absent"])
	}
	if byName["SER-A"].Configured || !byName["SER-A"].Connected || byName["SER-A"].Model != "ModelA" {
		t.Fatalf("SER-A = %+v", byName["SER-A"])
	}
	if byName["SER-Z"].Configured || !byName["SER-Z"].Connected || byName["SER-Z"].Product != "pz" {
		t.Fatalf("SER-Z = %+v", byName["SER-Z"])
	}
}

func TestDevicesProbe_ADBStatusesMissingErrorTimeout(t *testing.T) {
	cases := []struct {
		name       string
		execFn     func(ctx context.Context, binary string, args []string) (adbExecResult, error)
		wantStatus string
	}{
		{
			name: "missing",
			execFn: func(ctx context.Context, binary string, args []string) (adbExecResult, error) {
				return adbExecResult{}, &adbError{Kind: adbErrNotFound, Message: "missing"}
			},
			wantStatus: devicesADBStatusNotFound,
		},
		{
			name: "exit-nonzero",
			execFn: func(ctx context.Context, binary string, args []string) (adbExecResult, error) {
				return adbExecResult{ExitCode: 1, Stderr: []byte("daemon failure")}, nil
			},
			wantStatus: devicesADBStatusError,
		},
		{
			name: "exec-error",
			execFn: func(ctx context.Context, binary string, args []string) (adbExecResult, error) {
				return adbExecResult{}, errors.New("boom")
			},
			wantStatus: devicesADBStatusError,
		},
		{
			name: "timeout",
			execFn: func(ctx context.Context, binary string, args []string) (adbExecResult, error) {
				<-ctx.Done()
				return adbExecResult{}, ctx.Err()
			},
			wantStatus: devicesADBStatusTimeout,
		},
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			setupDevicesProbeTestSeams(t)
			devicesLoadConfigFn = func() (remoteHostsConfig, error) {
				return remoteHostsConfig{
					Devices: remoteDevicesConfig{ProbeTimeoutMs: 500, CacheTTLSeconds: 0},
					Hosts:   []remoteHost{{Name: "phone-1", Kind: remoteHostKindAndroid, Serial: "SER-1"}},
				}, nil
			}
			defaultADBRunnerFactory = makeFakeADBFactory(tc.execFn)

			snap, err := CollectDevicesSnapshot(context.Background(), DevicesSnapshotOptions{Timeout: 80 * time.Millisecond})
			if err != nil {
				t.Fatalf("unexpected error: %v", err)
			}
			if snap.ADBStatus != tc.wantStatus {
				t.Fatalf("adbStatus = %q, want %q", snap.ADBStatus, tc.wantStatus)
			}
			if len(snap.Devices) != 1 || snap.Devices[0].Connected || snap.Devices[0].ConnectionState != devicesConnUnknown {
				t.Fatalf("device = %+v, want unknown/disconnected=false", snap.Devices)
			}
		})
	}
}

func TestDevicesProbe_UnpluggedPhoneFlipsOnFreshCall(t *testing.T) {
	setupDevicesProbeTestSeams(t)
	now := time.Date(2026, 12, 29, 12, 0, 0, 0, time.UTC)
	devicesProbeNowFn = func() time.Time { return now }
	devicesLoadConfigFn = func() (remoteHostsConfig, error) {
		return remoteHostsConfig{
			Devices: remoteDevicesConfig{ProbeTimeoutMs: 500, CacheTTLSeconds: 5},
			Hosts:   []remoteHost{{Name: "phone-1", Kind: remoteHostKindAndroid, Serial: "SER-1"}},
		}, nil
	}

	var plugged atomic.Bool
	plugged.Store(true)
	var adbCalls atomic.Int32
	defaultADBRunnerFactory = makeFakeADBFactory(func(ctx context.Context, binary string, args []string) (adbExecResult, error) {
		adbCalls.Add(1)
		if plugged.Load() {
			return adbExecResult{Stdout: []byte("List of devices attached\nSER-1\tdevice\n")}, nil
		}
		return adbExecResult{Stdout: []byte("List of devices attached\n")}, nil
	})

	s1, err := CollectDevicesSnapshot(context.Background(), DevicesSnapshotOptions{})
	if err != nil {
		t.Fatal(err)
	}
	if s1.ProbeCached || !s1.Devices[0].Connected || s1.Devices[0].ConnectionState != devicesConnConnected {
		t.Fatalf("initial snapshot = %+v", s1)
	}

	// Unplug phone; cached call still reports connected with age.
	plugged.Store(false)
	now = now.Add(1500 * time.Millisecond)
	s2, err := CollectDevicesSnapshot(context.Background(), DevicesSnapshotOptions{})
	if err != nil {
		t.Fatal(err)
	}
	if !s2.ProbeCached || s2.ProbeAgeMs != 1500 || !s2.Devices[0].Connected {
		t.Fatalf("cached snapshot = %+v", s2)
	}

	// Fresh call bypasses cache and flips state to disconnected.
	s3, err := CollectDevicesSnapshot(context.Background(), DevicesSnapshotOptions{Fresh: true})
	if err != nil {
		t.Fatal(err)
	}
	if s3.ProbeCached || s3.ProbeAgeMs != 0 || s3.Devices[0].Connected || s3.Devices[0].ConnectionState != devicesConnDisconnected {
		t.Fatalf("fresh snapshot = %+v", s3)
	}
	if adbCalls.Load() != 2 {
		t.Fatalf("adb calls = %d, want 2", adbCalls.Load())
	}
}

func TestDevicesProbe_CacheTTLZeroExpiryFingerprintAndErrors(t *testing.T) {
	stateDir := setupDevicesProbeTestSeams(t)
	now := time.Date(2026, 12, 29, 12, 0, 0, 0, time.UTC)
	devicesProbeNowFn = func() time.Time { return now }

	cfg := remoteHostsConfig{
		Devices: remoteDevicesConfig{ProbeTimeoutMs: 500, CacheTTLSeconds: 5},
		Hosts:   []remoteHost{{Name: "box-1", Kind: remoteHostKindWindows, SSH: "box-1"}},
	}
	devicesLoadConfigFn = func() (remoteHostsConfig, error) { return cfg, nil }
	defaultADBRunnerFactory = makeFakeADBFactory(func(ctx context.Context, binary string, args []string) (adbExecResult, error) {
		return adbExecResult{Stdout: []byte("List of devices attached\n")}, nil
	})
	var sshCalls atomic.Int32
	devicesSSHProbeFn = func(ctx context.Context, host remoteHost, timeout time.Duration) (bool, string) {
		sshCalls.Add(1)
		return true, devicesConnConnected
	}

	// First call populates cache; verify zero lease fields in cache JSON.
	s1, err := CollectDevicesSnapshot(context.Background(), DevicesSnapshotOptions{})
	if err != nil {
		t.Fatal(err)
	}
	if s1.ProbeCached || s1.ProbeAgeMs != 0 {
		t.Fatalf("s1 = %+v, want uncached age 0", s1)
	}
	cachePath := filepath.Join(stateDir, devicesProbeCacheFileName)
	rawCache, err := os.ReadFile(cachePath)
	if err != nil {
		t.Fatalf("cache file missing: %v", err)
	}
	cacheText := strings.ToLower(string(rawCache))
	for _, forbidden := range []string{"lease", "sessionid", "holder", "leasesstatus", "reason"} {
		if strings.Contains(cacheText, forbidden) {
			t.Fatalf("cache JSON must not contain %q: %s", forbidden, string(rawCache))
		}
	}

	// Warm hit reports age.
	now = now.Add(2 * time.Second)
	s2, err := CollectDevicesSnapshot(context.Background(), DevicesSnapshotOptions{})
	if err != nil {
		t.Fatal(err)
	}
	if !s2.ProbeCached || s2.ProbeAgeMs != 2000 || s2.Devices[0].ProbeAgeMs != 2000 || !s2.Devices[0].ProbeCached {
		t.Fatalf("s2 = %+v, want cached age 2000", s2)
	}

	// Config change invalidates fingerprint.
	cfg.Hosts[0].SSH = "box-1-new"
	s3, err := CollectDevicesSnapshot(context.Background(), DevicesSnapshotOptions{})
	if err != nil {
		t.Fatal(err)
	}
	if s3.ProbeCached || sshCalls.Load() != 2 {
		t.Fatalf("fingerprint change should miss cache: s3=%+v calls=%d", s3, sshCalls.Load())
	}

	// Expiry triggers re-probe.
	now = now.Add(6 * time.Second)
	s4, err := CollectDevicesSnapshot(context.Background(), DevicesSnapshotOptions{})
	if err != nil {
		t.Fatal(err)
	}
	if s4.ProbeCached || sshCalls.Load() != 3 {
		t.Fatalf("expired cache should miss: s4=%+v calls=%d", s4, sshCalls.Load())
	}

	// Corrupt cache falls back cleanly to fresh probe.
	if err := os.WriteFile(cachePath, []byte("{corrupt"), 0o600); err != nil {
		t.Fatal(err)
	}
	s5, err := CollectDevicesSnapshot(context.Background(), DevicesSnapshotOptions{})
	if err != nil {
		t.Fatal(err)
	}
	if s5.ProbeCached || sshCalls.Load() != 4 {
		t.Fatalf("corrupt cache should fall back: s5=%+v calls=%d", s5, sshCalls.Load())
	}

	// cacheTtlSeconds == 0 always bypasses cache.
	cfg.Devices.CacheTTLSeconds = 0
	s6, err := CollectDevicesSnapshot(context.Background(), DevicesSnapshotOptions{})
	if err != nil {
		t.Fatal(err)
	}
	if s6.ProbeCached || sshCalls.Load() != 5 {
		t.Fatalf("ttl 0 should bypass cache: s6=%+v calls=%d", s6, sshCalls.Load())
	}
}

func TestDevicesProbe_LeasesAlwaysFreshAndByteForByteImmutable(t *testing.T) {
	setupDevicesProbeTestSeams(t)
	now := time.Date(2026, 12, 29, 12, 0, 0, 0, time.UTC)
	devicesProbeNowFn = func() time.Time { return now }
	devicesLeaseNowFn = func() time.Time { return now }
	devicesLeaseProbeProcessFn = func(pid int) (leaseProcessProbeResult, error) {
		return leaseProcessProbeResult{
			running:   true,
			hasStart:  true,
			startedAt: now.Add(-10 * time.Minute),
		}, nil
	}

	leasesDir := t.TempDir()
	devicesLoadConfigFn = func() (remoteHostsConfig, error) {
		return remoteHostsConfig{
			Devices: remoteDevicesConfig{LeasesDir: leasesDir, ProbeTimeoutMs: 500, CacheTTLSeconds: 10},
			Hosts:   []remoteHost{{Name: "box-1", Kind: remoteHostKindWindows, SSH: "box-1"}},
		}, nil
	}
	defaultADBRunnerFactory = makeFakeADBFactory(func(ctx context.Context, binary string, args []string) (adbExecResult, error) {
		return adbExecResult{Stdout: []byte("List of devices attached\n")}, nil
	})
	var sshCalls atomic.Int32
	devicesSSHProbeFn = func(ctx context.Context, host remoteHost, timeout time.Duration) (bool, string) {
		sshCalls.Add(1)
		return true, devicesConnConnected
	}

	// Initial call: clean empty leases dir -> free.
	s1, err := CollectDevicesSnapshot(context.Background(), DevicesSnapshotOptions{})
	if err != nil {
		t.Fatal(err)
	}
	if s1.LeasesStatus != devicesLeasesStatusOK || s1.Devices[0].Use != devicesUseFree {
		t.Fatalf("s1 = %+v, want free lease", s1)
	}

	// Add lease file while connectivity cache is warm; next call must hit cache for
	// connectivity AND still see the new lease immediately without modifying it.
	leasePath := filepath.Join(leasesDir, "node_box-1.json")
	leaseBytes, err := json.MarshalIndent(map[string]any{
		"schema":     1,
		"id":         "node:box-1",
		"sessionId":  "sess-live",
		"holder":     "agent-b",
		"project":    "proj-x",
		"pid":        4321,
		"reason":     "smoke test",
		"claimedAt":  now.Add(-2 * time.Minute).UnixMilli(),
		"lastSeenAt": now.Add(-30 * time.Second).UnixMilli(),
	}, "", "  ")
	if err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(leasePath, leaseBytes, 0o600); err != nil {
		t.Fatal(err)
	}
	hashBefore := sha256.Sum256(leaseBytes)

	now = now.Add(1 * time.Second)
	s2, err := CollectDevicesSnapshot(context.Background(), DevicesSnapshotOptions{})
	if err != nil {
		t.Fatal(err)
	}
	if !s2.ProbeCached || sshCalls.Load() != 1 {
		t.Fatalf("expected connectivity cache hit on s2: cached=%v sshCalls=%d", s2.ProbeCached, sshCalls.Load())
	}
	if s2.Devices[0].Use != devicesUseInUse || s2.Devices[0].Lease == nil || s2.Devices[0].Lease.SessionID != "sess-live" {
		t.Fatalf("expected fresh lease on cached snapshot: %+v", s2.Devices[0])
	}

	afterBytes, err := os.ReadFile(leasePath)
	if err != nil {
		t.Fatalf("lease file unreadable after call: %v", err)
	}
	if sha256.Sum256(afterBytes) != hashBefore {
		t.Fatal("lease file changed after CollectDevicesSnapshot")
	}
	entries, err := os.ReadDir(leasesDir)
	if err != nil || len(entries) != 1 {
		t.Fatalf("leasesDir entries = %v (err=%v), want exactly 1 original file", entries, err)
	}
}

func TestDevicesProbe_FiltersKindAndName(t *testing.T) {
	setupDevicesProbeTestSeams(t)
	devicesLoadConfigFn = func() (remoteHostsConfig, error) {
		return remoteHostsConfig{
			Devices: remoteDevicesConfig{ProbeTimeoutMs: 500, CacheTTLSeconds: 0},
			Hosts: []remoteHost{
				{Name: "win-a", Kind: remoteHostKindWindows, SSH: "win-a"},
				{Name: "phone-a", Kind: remoteHostKindAndroid, Serial: "SER-1"},
			},
		}, nil
	}
	var mu sync.Mutex
	var adbCalls int
	var probedWin []string
	defaultADBRunnerFactory = makeFakeADBFactory(func(ctx context.Context, binary string, args []string) (adbExecResult, error) {
		mu.Lock()
		adbCalls++
		mu.Unlock()
		return adbExecResult{Stdout: []byte("List of devices attached\nSER-1\tdevice\nSER-2\tdevice\n")}, nil
	})
	devicesSSHProbeFn = func(ctx context.Context, host remoteHost, timeout time.Duration) (bool, string) {
		mu.Lock()
		probedWin = append(probedWin, host.Name)
		mu.Unlock()
		return true, devicesConnConnected
	}

	// Kind=windows skips ADB.
	sWin, err := CollectDevicesSnapshot(context.Background(), DevicesSnapshotOptions{Kind: "windows"})
	if err != nil {
		t.Fatal(err)
	}
	if sWin.ADBStatus != devicesADBStatusSkipped || adbCalls != 0 {
		t.Fatalf("windows filter should skip adb: status=%q calls=%d", sWin.ADBStatus, adbCalls)
	}
	if len(sWin.Devices) != 1 || sWin.Devices[0].Name != "win-a" {
		t.Fatalf("sWin.Devices = %+v", sWin.Devices)
	}

	// Kind=android skips Windows SSH probes.
	probedWin = nil
	sAnd, err := CollectDevicesSnapshot(context.Background(), DevicesSnapshotOptions{Kind: "android"})
	if err != nil {
		t.Fatal(err)
	}
	if len(probedWin) != 0 || len(sAnd.Devices) != 2 {
		t.Fatalf("android filter mismatch: probedWin=%v devices=%+v", probedWin, sAnd.Devices)
	}

	// Name filter matches unconfigured adb:<serial>.
	sSerial, err := CollectDevicesSnapshot(context.Background(), DevicesSnapshotOptions{Name: "adb:SER-2"})
	if err != nil {
		t.Fatal(err)
	}
	if len(sSerial.Devices) != 1 || sSerial.Devices[0].Serial != "SER-2" || sSerial.Devices[0].Configured {
		t.Fatalf("serial filter mismatch: %+v", sSerial.Devices)
	}

	// Invalid kind filter fails loudly.
	if _, err := CollectDevicesSnapshot(context.Background(), DevicesSnapshotOptions{Kind: "toaster"}); err == nil {
		t.Fatal("expected error for invalid kind filter")
	}
	// Negative timeout fails loudly.
	if _, err := CollectDevicesSnapshot(context.Background(), DevicesSnapshotOptions{Timeout: -time.Second}); err == nil {
		t.Fatal("expected error for negative timeout")
	}
}

func mapDevicesByName(list []DeviceStatus) map[string]DeviceStatus {
	out := make(map[string]DeviceStatus, len(list))
	for _, d := range list {
		out[d.Name] = d
	}
	return out
}
