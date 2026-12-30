//go:build windows

package main

import (
	"context"
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"filedo/gateway"
)

func TestGatewayDeviceProbeCacheIntegrationAndFreshLeases(t *testing.T) {
	setupDevicesProbeTestSeams(t)
	now := time.Date(2026, 12, 29, 12, 0, 0, 0, time.UTC)
	devicesProbeNowFn = func() time.Time { return now }
	devicesLeaseNowFn = func() time.Time { return now }
	devicesLeaseProbeProcessFn = func(pid int) (leaseProcessProbeResult, error) {
		return leaseProcessProbeResult{
			running:   true,
			hasStart:  true,
			startedAt: now.Add(-5 * time.Minute),
		}, nil
	}

	leasesDir := t.TempDir()
	cfg := remoteHostsConfig{
		Devices: remoteDevicesConfig{LeasesDir: leasesDir, ProbeTimeoutMs: 500, CacheTTLSeconds: 10},
		Hosts:   []remoteHost{{Name: "box-1", Kind: remoteHostKindWindows, SSH: "box-1"}},
	}
	devicesLoadConfigFn = func() (remoteHostsConfig, error) { return cfg, nil }
	defaultADBRunnerFactory = makeFakeADBFactory(func(ctx context.Context, binary string, args []string) (adbExecResult, error) {
		return adbExecResult{Stdout: []byte("List of devices attached\nSER-1\tdevice\n")}, nil
	})
	var sshCalls atomic.Int32
	devicesSSHProbeFn = func(ctx context.Context, host remoteHost, timeout time.Duration) (bool, string) {
		sshCalls.Add(1)
		return true, devicesConnConnected
	}

	memCache := newGatewayDeviceProbeCache(8)
	prev := setActiveGatewayDeviceProbeCache(memCache)
	t.Cleanup(func() { setActiveGatewayDeviceProbeCache(prev) })

	// 1. Initial call misses cache and probes once.
	s1, err := CollectDevicesSnapshot(context.Background(), DevicesSnapshotOptions{})
	if err != nil {
		t.Fatal(err)
	}
	if s1.ProbeCached || sshCalls.Load() != 1 {
		t.Fatalf("s1 = %+v sshCalls=%d, want miss and 1 call", s1, sshCalls.Load())
	}
	if s1.Devices[0].Use != devicesUseFree {
		t.Fatalf("s1 lease use = %q, want free", s1.Devices[0].Use)
	}

	// 2. Add a live lease while connectivity cache is warm: must hit cache AND see fresh lease.
	leasePath := filepath.Join(leasesDir, "node_box-1.json")
	leaseJSON, err := json.Marshal(map[string]any{
		"schema":     1,
		"id":         "node:box-1",
		"sessionId":  "sess-fresh",
		"holder":     "agent-x",
		"project":    "proj-z",
		"pid":        1234,
		"reason":     "cache test",
		"claimedAt":  now.Add(-1 * time.Minute).UnixMilli(),
		"lastSeenAt": now.Add(-10 * time.Second).UnixMilli(),
	})
	if err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(leasePath, leaseJSON, 0o600); err != nil {
		t.Fatal(err)
	}
	now = now.Add(2 * time.Second)
	s2, err := CollectDevicesSnapshot(context.Background(), DevicesSnapshotOptions{})
	if err != nil {
		t.Fatal(err)
	}
	if !s2.ProbeCached || s2.ProbeAgeMs != 2000 || sshCalls.Load() != 1 {
		t.Fatalf("s2 expected in-memory cache hit: %+v sshCalls=%d", s2, sshCalls.Load())
	}
	if s2.Devices[0].Use != devicesUseInUse || s2.Devices[0].Lease == nil || s2.Devices[0].Lease.SessionID != "sess-fresh" {
		t.Fatalf("s2 expected fresh lease on cache hit: %+v", s2.Devices[0])
	}

	// 3. Fresh: true bypasses in-memory cache and re-probes.
	s3, err := CollectDevicesSnapshot(context.Background(), DevicesSnapshotOptions{Fresh: true})
	if err != nil {
		t.Fatal(err)
	}
	if s3.ProbeCached || sshCalls.Load() != 2 {
		t.Fatalf("s3 Fresh=true should re-probe: %+v sshCalls=%d", s3, sshCalls.Load())
	}

	// 4. Expiry evicts entry and re-probes.
	now = now.Add(15 * time.Second)
	s4, err := CollectDevicesSnapshot(context.Background(), DevicesSnapshotOptions{})
	if err != nil {
		t.Fatal(err)
	}
	if s4.ProbeCached || sshCalls.Load() != 3 {
		t.Fatalf("s4 expired entry should re-probe: %+v sshCalls=%d", s4, sshCalls.Load())
	}

	// 5. Clear() forces fresh probe and increments eviction/trim counters.
	if removed := memCache.Clear(); removed != 1 {
		t.Fatalf("Clear() = %d, want 1", removed)
	}
	s5, err := CollectDevicesSnapshot(context.Background(), DevicesSnapshotOptions{})
	if err != nil {
		t.Fatal(err)
	}
	if s5.ProbeCached || sshCalls.Load() != 4 {
		t.Fatalf("s5 after Clear should re-probe: %+v sshCalls=%d", s5, sshCalls.Load())
	}

	// 6. CacheTTLSeconds == 0 bypasses cache.
	cfg.Devices.CacheTTLSeconds = 0
	s6, err := CollectDevicesSnapshot(context.Background(), DevicesSnapshotOptions{})
	if err != nil {
		t.Fatal(err)
	}
	if s6.ProbeCached || sshCalls.Load() != 5 {
		t.Fatalf("s6 TTL=0 should bypass cache: %+v sshCalls=%d", s6, sshCalls.Load())
	}

	stats := memCache.Stats()
	if stats.Hits != 1 || stats.Misses < 3 || stats.Evictions < 2 || stats.Trims != 1 {
		t.Fatalf("unexpected device cache stats: %+v", stats)
	}
}

func TestGatewayDeviceProbeCacheDeepCopyTrimAndBudget(t *testing.T) {
	c := newGatewayDeviceProbeCache(4)
	base := time.Date(2026, 12, 29, 12, 0, 0, 0, time.UTC)
	for i := 0; i < 6; i++ {
		c.Put(`C:\State`, fmt.Sprintf("fp-%d", i), devicesProbeCache{
			Schema:          devicesProbeCacheSchema,
			CheckedAtUnixMs: base.UnixMilli(),
			CheckedAt:       base.Format(time.RFC3339),
			ADBStatus:       devicesADBStatusOK,
			ADBDevices:      []cachedADBDevice{{Serial: fmt.Sprintf("SER-%d", i), State: "device"}},
			WindowsProbes:   map[string]cachedWindowsProbe{"box": {Connected: true, ConnectionState: devicesConnConnected}},
		})
	}
	if c.Len() != 4 {
		t.Fatalf("Len() = %d, want 4", c.Len())
	}

	// Mutating returned snapshot must not affect cached value.
	got, _, ok := c.Get(`c:\state\`, "fp-5", 10*time.Second, base.Add(time.Second))
	if !ok {
		t.Fatal("expected fp-5 hit")
	}
	got.ADBDevices[0].Serial = "MUTATED"
	got.WindowsProbes["box"] = cachedWindowsProbe{Connected: false}
	again, _, ok := c.Get(`c:\state`, "fp-5", 10*time.Second, base.Add(time.Second))
	if !ok || again.ADBDevices[0].Serial != "SER-5" || !again.WindowsProbes["box"].Connected {
		t.Fatalf("cached entry mutated by caller: %+v", again)
	}

	// BudgetController trim integration.
	used := uint64(80) * 1024 * 1024
	bc := gateway.NewBudgetController(gateway.BudgetOptions{
		BudgetMB: 100,
		Sampler: func() (gateway.MemorySample, error) {
			return gateway.MemorySample{PrivateBytes: used}, nil
		},
	})
	bc.RegisterTrimmer("devices", 10, c.TrimForPressure)
	if snap, err := bc.Evaluate(); err != nil || snap.PressureLevel != gateway.PressureElevated || c.Len() != 2 {
		t.Fatalf("elevated evaluate = (%+v, %v), len=%d", snap, err, c.Len())
	}
	used = uint64(95) * 1024 * 1024
	if snap, err := bc.Evaluate(); err != nil || snap.PressureLevel != gateway.PressureHigh || c.Len() != 0 {
		t.Fatalf("pressure evaluate = (%+v, %v), len=%d", snap, err, c.Len())
	}
}

func TestRemoteMCPPoolStatsAndTrimIdle(t *testing.T) {
	var launches atomic.Int32
	pool := newRemoteMCPPool(remoteMCPPoolOptions{
		Lookup: func(name string) (remoteHost, error) {
			return remoteHost{Name: name, Kind: remoteHostKindWindows, SSH: name}, nil
		},
		Launch: func(ctx context.Context, host remoteHost) (*remoteMCPProcess, error) {
			launches.Add(1)
			env := []string{
				"FILEDO_TEST_REMOTE_MODE=ok",
				"FILEDO_TEST_REMOTE_HOST_TAG=" + host.Name,
				"FILEDO_TEST_REMOTE_TOOLS=exists,list",
			}
			if host.Name == "busy-box" {
				env = append(env, "FILEDO_TEST_REMOTE_SLOW_MS=250")
			}
			return startHelperProcess(env...)
		},
		IdleTimeout: -1,
	})
	t.Cleanup(func() { _ = pool.Close() })

	ctx := context.Background()
	// Concurrent calls to the same host share one dialed session.
	var wg sync.WaitGroup
	for i := 0; i < 4; i++ {
		wg.Add(1)
		go func() {
			defer wg.Done()
			if _, err := pool.callTool(ctx, "idle-a", "list", map[string]json.RawMessage{}, true); err != nil {
				t.Errorf("idle-a callTool: %v", err)
			}
		}()
	}
	wg.Wait()
	if _, err := pool.callTool(ctx, "idle-b", "list", map[string]json.RawMessage{}, true); err != nil {
		t.Fatalf("idle-b callTool: %v", err)
	}
	if _, err := pool.callTool(ctx, "idle-c", "list", map[string]json.RawMessage{}, true); err != nil {
		t.Fatalf("idle-c callTool: %v", err)
	}

	st := pool.Stats()
	if st.Dials != 3 || st.Reuses < 3 || st.TotalCalls != 6 || st.ActiveSessions != 3 || st.IdleSessions != 3 || st.BusySessions != 0 {
		t.Fatalf("unexpected pool stats before trim: %+v", st)
	}

	// Start a slow in-flight call on busy-box while idle-a/b/c are idle.
	callDone := make(chan error, 1)
	go func() {
		_, err := pool.callTool(ctx, "busy-box", "list", map[string]json.RawMessage{}, true)
		callDone <- err
	}()
	deadline := time.Now().Add(2 * time.Second)
	for pool.Stats().BusySessions == 0 && time.Now().Before(deadline) {
		time.Sleep(10 * time.Millisecond)
	}
	if pool.Stats().BusySessions != 1 {
		t.Fatalf("expected busy-box to be in-flight, stats=%+v", pool.Stats())
	}

	// Elevated pressure closes oldest half of idle sessions ((3+1)/2 = 2) and leaves busy-box alive.
	trimmed, err := pool.TrimForPressure(gateway.PressureElevated)
	if err != nil || trimmed != 2 {
		t.Fatalf("PressureElevated trim = (%d, %v), want (2, nil)", trimmed, err)
	}
	stMid := pool.Stats()
	if stMid.ActiveSessions != 2 || stMid.BusySessions != 1 || stMid.IdleSessions != 1 || stMid.IdleTrims != 2 {
		t.Fatalf("unexpected pool stats mid-trim: %+v", stMid)
	}

	// TrimIdle closes remaining idle session while busy-box finishes cleanly.
	if n := pool.TrimIdle(); n != 1 {
		t.Fatalf("TrimIdle() = %d, want 1", n)
	}
	if err := <-callDone; err != nil {
		t.Fatalf("busy-box in-flight call failed during TrimIdle: %v", err)
	}
	if n := pool.TrimIdle(); n != 1 {
		t.Fatalf("second TrimIdle() after busy finished = %d, want 1", n)
	}
	stAfter := pool.Stats()
	if stAfter.ActiveSessions != 0 || stAfter.IdleTrims != 4 {
		t.Fatalf("unexpected pool stats after full trim: %+v", stAfter)
	}

	// Subsequent call lazily re-dials.
	if _, err := pool.callTool(ctx, "idle-a", "list", map[string]json.RawMessage{}, true); err != nil {
		t.Fatalf("re-dial after TrimIdle failed: %v", err)
	}
	if pool.Stats().Dials != 5 {
		t.Fatalf("expected 5 total dials after re-dial, got %d", pool.Stats().Dials)
	}

	// Aggregate status snapshot marshals cleanly to JSON.
	snap := collectGatewayCachesSnapshot(newMCPVersionCache(8), newGatewayDeviceProbeCache(4), pool, nil)
	raw, err := json.Marshal(snap)
	if err != nil || !json.Valid(raw) {
		t.Fatalf("collectGatewayCachesSnapshot JSON failed: %v (%s)", err, raw)
	}
}
