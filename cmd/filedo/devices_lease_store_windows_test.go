//go:build windows

package main

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"sync"
	"testing"
	"time"

	"golang.org/x/sys/windows"
)

func TestDeviceLeaseStore_HelperProcess(t *testing.T) {
	if os.Getenv("FILEDO_LEASE_TEST_HELPER") != "1" {
		return
	}
	time.Sleep(30 * time.Second)
	os.Exit(0)
}

func startLeaseHelperProcess(t *testing.T) *exec.Cmd {
	t.Helper()
	cmd := exec.Command(os.Args[0], "-test.run=^TestDeviceLeaseStore_HelperProcess$")
	cmd.Env = append(os.Environ(), "FILEDO_LEASE_TEST_HELPER=1")
	if err := cmd.Start(); err != nil {
		t.Fatalf("start helper process: %v", err)
	}
	t.Cleanup(func() {
		if cmd.Process != nil {
			_ = cmd.Process.Kill()
			_, _ = cmd.Process.Wait()
		}
	})
	return cmd
}

func testLeaseDevicesCfg(dir string) remoteDevicesConfig {
	cfg := defaultRemoteDevicesConfig()
	cfg.LeasesDir = dir
	return cfg
}

func TestDeviceLeaseStore_ConcurrentClaimRace(t *testing.T) {
	dir := t.TempDir()
	const workers = 12

	type outcome struct {
		res DeviceLeaseClaimResult
		err error
	}
	results := make([]outcome, workers)
	start := make(chan struct{})
	var wg sync.WaitGroup
	wg.Add(workers)
	for i := 0; i < workers; i++ {
		i := i
		go func() {
			defer wg.Done()
			<-start
			res, err := ClaimDeviceLeases(context.Background(), DeviceLeaseClaimOptions{
				Devices: testLeaseDevicesCfg(dir),
				Caller: DeviceLeaseCallerOptions{
					SessionID: fmt.Sprintf("sess-%02d", i),
					Holder:    fmt.Sprintf("w-%02d", i),
					Project:   "demo",
					Host:      "pc-test",
					Reason:    "race",
					OwnerPID:  -1,
				},
				Targets:   []string{"avd:RaceEmu"},
				SkipSweep: true,
			})
			results[i] = outcome{res: res, err: err}
		}()
	}
	close(start)
	wg.Wait()

	winners := 0
	losers := 0
	winnerSession := ""
	for i, o := range results {
		if o.err != nil {
			t.Fatalf("worker %d error: %v", i, o.err)
		}
		switch o.res.Outcome {
		case deviceLeaseOutcomeClaimed:
			winners++
			winnerSession = o.res.Identity.SessionID
		case deviceLeaseOutcomeBusy:
			losers++
			if len(o.res.Busy) != 1 || o.res.Busy[0].SessionID == "" {
				t.Fatalf("worker %d busy answer missing holder: %+v", i, o.res.Busy)
			}
		default:
			t.Fatalf("worker %d unexpected outcome: %+v", i, o.res)
		}
	}
	if winners != 1 || losers != workers-1 {
		t.Fatalf("winners=%d losers=%d, want 1/%d", winners, losers, workers-1)
	}
	for _, o := range results {
		if o.res.Outcome == deviceLeaseOutcomeBusy && o.res.Busy[0].SessionID != winnerSession {
			t.Fatalf("loser saw holder %q, want %q", o.res.Busy[0].SessionID, winnerSession)
		}
	}
}

func TestDeviceLeaseStore_MultiKeyRollbackAndIdempotentReclaim(t *testing.T) {
	dir := t.TempDir()
	now := time.Date(2026, 12, 29, 10, 0, 0, 0, time.UTC)
	savedNow := devicesLeaseStoreNowFn
	t.Cleanup(func() { devicesLeaseStoreNowFn = savedNow })
	devicesLeaseStoreNowFn = func() time.Time { return now }

	// Caller A owns key1.
	res1, err := ClaimDeviceLeases(context.Background(), DeviceLeaseClaimOptions{
		Devices: testLeaseDevicesCfg(dir),
		Caller:  DeviceLeaseCallerOptions{SessionID: "sess-a", Holder: "h1", OwnerPID: -1, Reason: "first"},
		Targets: []string{"node:box1"},
	})
	if err != nil || res1.Outcome != deviceLeaseOutcomeClaimed {
		t.Fatalf("claim box1 = (%+v, %v)", res1, err)
	}
	initialClaimedAt := now.UnixMilli()

	// Caller B owns key3.
	resB, err := ClaimDeviceLeases(context.Background(), DeviceLeaseClaimOptions{
		Devices: testLeaseDevicesCfg(dir),
		Caller:  DeviceLeaseCallerOptions{SessionID: "sess-b", Holder: "h2", OwnerPID: -1, Reason: "busy"},
		Targets: []string{"node:box3"},
	})
	if err != nil || resB.Outcome != deviceLeaseOutcomeClaimed {
		t.Fatalf("claim box3 = (%+v, %v)", resB, err)
	}

	// Caller A requests [box1 (already-mine), box2 (new), box3 (busy)].
	// box2 must roll back; box1 must stay intact!
	now = now.Add(2 * time.Minute)
	resMix, err := ClaimDeviceLeases(context.Background(), DeviceLeaseClaimOptions{
		Devices: testLeaseDevicesCfg(dir),
		Caller:  DeviceLeaseCallerOptions{SessionID: "sess-a", Holder: "H1", OwnerPID: -1, Reason: "mix"},
		Targets: []string{"node:box1", "node:box2", "node:box3"},
	})
	if err != nil || resMix.Outcome != deviceLeaseOutcomeBusy {
		t.Fatalf("mixed claim = (%+v, %v), want busy", resMix, err)
	}
	if len(resMix.Busy) != 1 || resMix.Busy[0].SessionID != "sess-b" {
		t.Fatalf("unexpected busy info: %+v", resMix.Busy)
	}
	if _, err := os.Stat(deviceLeaseFilePath(dir, "node:box2")); !errors.Is(err, os.ErrNotExist) {
		t.Fatalf("box2 was not rolled back: stat err=%v", err)
	}
	if _, err := os.Stat(deviceLeaseFilePath(dir, "node:box1")); err != nil {
		t.Fatalf("pre-existing box1 was deleted on rollback: %v", err)
	}

	// Idempotent re-claim with case-insensitive holder keeps claimedAt frozen.
	resAgain, err := ClaimDeviceLeases(context.Background(), DeviceLeaseClaimOptions{
		Devices: testLeaseDevicesCfg(dir),
		Caller:  DeviceLeaseCallerOptions{SessionID: "sess-a", Holder: "H1", OwnerPID: -1},
		Targets: []string{"node:box1"},
	})
	if err != nil || resAgain.Outcome != deviceLeaseOutcomeAlreadyMine {
		t.Fatalf("re-claim box1 = (%+v, %v), want already-mine", resAgain, err)
	}
	data, err := os.ReadFile(deviceLeaseFilePath(dir, "node:box1"))
	if err != nil {
		t.Fatal(err)
	}
	parsed := parseDeviceLeaseRecord(data)
	if parsed.status != leaseFileValid || parsed.record.ClaimedAt != initialClaimedAt {
		t.Fatalf("claimedAt changed on re-claim: got %d, want %d", parsed.record.ClaimedAt, initialClaimedAt)
	}
}

func TestDeviceLeaseStore_AnyModeTargetResolutionAndFilenameCollision(t *testing.T) {
	dir := t.TempDir()
	hostsCfg := remoteHostsConfig{
		Hosts: []remoteHost{
			{Name: "WinA", Kind: remoteHostKindWindows},
			{Name: "WinCustom", Kind: remoteHostKindWindows, LeaseKey: "node:custom-win"},
			{Name: "Phone1", Kind: remoteHostKindAndroid, Serial: "SER-1"},
			{Name: "Phone2", Kind: remoteHostKindAndroid, AVD: "Pixel_9"},
			{Name: "PhoneCustom", Kind: remoteHostKindAndroid, Serial: "SER-2", LeaseKey: "custom-phone"},
		},
	}

	// Resolve tests.
	cases := []struct {
		raw  string
		want string
	}{
		{"wina", "node:WinA"},
		{"wincustom", "node:custom-win"},
		{"phone1", "SER-1"},
		{"phone2", "avd:Pixel_9"},
		{"adb:SER-2", "custom-phone"},
		{"adb:SER-99", "SER-99"},
		{"browser:chrome-test", "browser:chrome-test"},
	}
	for _, tc := range cases {
		got, err := resolveDeviceLeaseTargetKey(tc.raw, hostsCfg)
		if err != nil || got != tc.want {
			t.Fatalf("resolveDeviceLeaseTargetKey(%q) = (%q, %v), want %q", tc.raw, got, err, tc.want)
		}
	}

	// Occupy WinA first.
	_, err := ClaimDeviceLeases(context.Background(), DeviceLeaseClaimOptions{
		Devices:     testLeaseDevicesCfg(dir),
		HostsConfig: hostsCfg,
		Caller:      DeviceLeaseCallerOptions{SessionID: "sess-1", OwnerPID: -1},
		Targets:     []string{"WinA"},
	})
	if err != nil {
		t.Fatal(err)
	}

	// Any picks second free target (WinCustom -> node:custom-win).
	resAny, err := ClaimDeviceLeases(context.Background(), DeviceLeaseClaimOptions{
		Devices:     testLeaseDevicesCfg(dir),
		HostsConfig: hostsCfg,
		Caller:      DeviceLeaseCallerOptions{SessionID: "sess-2", OwnerPID: -1},
		Targets:     []string{"WinA", "WinCustom", "Phone1"},
		Any:         true,
	})
	if err != nil || resAny.Outcome != deviceLeaseOutcomeClaimed || len(resAny.Claimed) != 1 || resAny.Claimed[0] != "node:custom-win" {
		t.Fatalf("any claim = (%+v, %v), want claimed node:custom-win", resAny, err)
	}

	// Any with all busy returns busy listing all holders.
	resAllBusy, err := ClaimDeviceLeases(context.Background(), DeviceLeaseClaimOptions{
		Devices:     testLeaseDevicesCfg(dir),
		HostsConfig: hostsCfg,
		Caller:      DeviceLeaseCallerOptions{SessionID: "sess-3", OwnerPID: -1},
		Targets:     []string{"WinA", "WinCustom"},
		Any:         true,
	})
	if err != nil || resAllBusy.Outcome != deviceLeaseOutcomeBusy || len(resAllBusy.Busy) != 2 {
		t.Fatalf("all-busy any = (%+v, %v), want busy with 2 holders", resAllBusy, err)
	}

	// Filename collision: "a:b" and "a_b" both map to a_b.json.
	_, err = ClaimDeviceLeases(context.Background(), DeviceLeaseClaimOptions{
		Devices: testLeaseDevicesCfg(dir),
		Caller:  DeviceLeaseCallerOptions{SessionID: "sess-1", OwnerPID: -1},
		Targets: []string{"a:b"},
	})
	if err != nil {
		t.Fatal(err)
	}
	resCol, err := ClaimDeviceLeases(context.Background(), DeviceLeaseClaimOptions{
		Devices: testLeaseDevicesCfg(dir),
		Caller:  DeviceLeaseCallerOptions{SessionID: "sess-2", OwnerPID: -1},
		Targets: []string{"a_b"},
	})
	if err != nil || resCol.Outcome != deviceLeaseOutcomeBusy || !strings.Contains(resCol.Busy[0].Message, "collides") {
		t.Fatalf("collision claim = (%+v, %v), want busy collision", resCol, err)
	}
}

func TestDeviceLeaseStore_KilledAndLiveProcessSweep(t *testing.T) {
	dir := t.TempDir()
	liveCmd := startLeaseHelperProcess(t)
	deadCmd := startLeaseHelperProcess(t)

	// Verify ancestorStartTicksToFiletime matches probeDeviceLeaseProcessWindows ticks for self.
	anc, err := defaultAgentAncestors(os.Getpid())
	if err == nil && len(anc) > 0 && anc[0].StartTicks > 0 {
		probe, perr := probeDeviceLeaseProcessWindows(int(anc[0].PID))
		if perr == nil && probe.Running && probe.HasStart {
			if got := ancestorStartTicksToFiletime(anc[0].StartTicks); got != probe.StartTicks {
				t.Fatalf("ancestor ticks mismatch: converted=%d probe=%d", got, probe.StartTicks)
			}
		}
	}

	// Claim for live child process.
	_, err = ClaimDeviceLeases(context.Background(), DeviceLeaseClaimOptions{
		Devices: testLeaseDevicesCfg(dir),
		Caller:  DeviceLeaseCallerOptions{SessionID: "sess-live", OwnerPID: liveCmd.Process.Pid},
		Targets: []string{"dev-live"},
	})
	if err != nil {
		t.Fatal(err)
	}

	// Claim for soon-to-be-killed child process.
	_, err = ClaimDeviceLeases(context.Background(), DeviceLeaseClaimOptions{
		Devices: testLeaseDevicesCfg(dir),
		Caller:  DeviceLeaseCallerOptions{SessionID: "sess-dead", OwnerPID: deadCmd.Process.Pid},
		Targets: []string{"dev-dead"},
	})
	if err != nil {
		t.Fatal(err)
	}

	if err := deadCmd.Process.Kill(); err != nil {
		t.Fatal(err)
	}
	_, _ = deadCmd.Process.Wait()

	sweepRes, err := SweepDeviceLeases(context.Background(), DeviceLeaseSweepOptions{
		Devices: testLeaseDevicesCfg(dir),
	})
	if err != nil {
		t.Fatal(err)
	}
	if len(sweepRes.Removed) != 1 || sweepRes.Removed[0].ID != "dev-dead" || sweepRes.Removed[0].Reason != "owner-dead" {
		t.Fatalf("unexpected sweep removed: %+v", sweepRes.Removed)
	}
	if _, err := os.Stat(deviceLeaseFilePath(dir, "dev-live")); err != nil {
		t.Fatalf("live child lease was removed: %v", err)
	}

	// Test PID reuse (ownerPidStartTicks mismatch), +1m skew fallback, grace, and ceiling via seam.
	savedNow := devicesLeaseStoreNowFn
	savedProbe := devicesLeaseStoreProbeProcessFn
	t.Cleanup(func() {
		devicesLeaseStoreNowFn = savedNow
		devicesLeaseStoreProbeProcessFn = savedProbe
	})
	now := time.Now().UTC()
	devicesLeaseStoreNowFn = func() time.Time { return now }

	writeRaw := func(key string, body string) {
		if err := os.WriteFile(deviceLeaseFilePath(dir, key), []byte(body), 0o600); err != nil {
			t.Fatal(err)
		}
	}
	writeRaw("reused-ticks", fmt.Sprintf(`{"schema":1,"id":"reused-ticks","sessionId":"s1","claimedAt":%d,"lastSeenAt":%d,"ownerPid":5001,"ownerPidStartTicks":1000}`, now.Add(-2*time.Minute).UnixMilli(), now.Add(-1*time.Minute).UnixMilli()))
	writeRaw("reused-skew", fmt.Sprintf(`{"schema":1,"id":"reused-skew","sessionId":"s2","claimedAt":%d,"lastSeenAt":%d,"ownerPid":5002}`, now.Add(-10*time.Minute).UnixMilli(), now.Add(-1*time.Minute).UnixMilli()))
	writeRaw("alive-ceiling", fmt.Sprintf(`{"schema":1,"id":"alive-ceiling","sessionId":"s3","claimedAt":%d,"lastSeenAt":%d,"ownerPid":5003,"ownerPidStartTicks":3000}`, now.Add(-121*time.Minute).UnixMilli(), now.Add(-1*time.Minute).UnixMilli()))
	writeRaw("dead-grace", fmt.Sprintf(`{"schema":1,"id":"dead-grace","sessionId":"s4","claimedAt":%d,"lastSeenAt":%d,"ownerPid":5004,"ownerPidStartTicks":4000}`, now.Add(-2*time.Minute).UnixMilli(), now.Add(-10*time.Second).UnixMilli()))

	devicesLeaseStoreProbeProcessFn = func(pid int) (deviceLeaseProcessProbe, error) {
		switch pid {
		case 5001:
			return deviceLeaseProcessProbe{Running: true, HasStart: true, StartTicks: 2000}, nil
		case 5002:
			return deviceLeaseProcessProbe{Running: true, HasStart: true, StartedAt: now.Add(-5 * time.Minute)}, nil
		case 5003:
			return deviceLeaseProcessProbe{Running: true, HasStart: true, StartTicks: 3000}, nil
		case 5004:
			return deviceLeaseProcessProbe{Running: false}, nil
		default:
			return probeDeviceLeaseProcessWindows(pid)
		}
	}

	cfgGrace := testLeaseDevicesCfg(dir)
	cfgGrace.DeadOwnerGraceSeconds = 30
	sr2, err := SweepDeviceLeases(context.Background(), DeviceLeaseSweepOptions{Devices: cfgGrace})
	if err != nil {
		t.Fatal(err)
	}
	removed := map[string]string{}
	for _, r := range sr2.Removed {
		removed[r.ID] = r.Reason
	}
	if removed["alive-ceiling"] != "lease-ceiling" || removed["reused-ticks"] != "owner-pid-reused" || removed["reused-skew"] != "owner-pid-reused" {
		t.Fatalf("unexpected grace sweep results (quiet 60s > 30s grace): %+v", removed)
	}
	if _, ok := removed["dead-grace"]; ok {
		t.Fatalf("dead-grace swept before 30s grace elapsed: %+v", removed)
	}

	// Now with grace 0, dead-grace sweeps immediately while dev-live remains.
	sr3, err := SweepDeviceLeases(context.Background(), DeviceLeaseSweepOptions{Devices: testLeaseDevicesCfg(dir)})
	if err != nil {
		t.Fatal(err)
	}
	removed = map[string]string{}
	for _, r := range sr3.Removed {
		removed[r.ID] = r.Reason
	}
	if removed["dead-grace"] != "owner-dead" || len(removed) != 1 {
		t.Fatalf("unexpected immediate sweep results: %+v", removed)
	}
	if _, err := os.Stat(deviceLeaseFilePath(dir, "dev-live")); err != nil {
		t.Fatalf("live child lease was removed on later sweep: %v", err)
	}
}

func TestDeviceLeaseStore_UnknownOwnerHoldCorruptAndUnknownSchemaSweep(t *testing.T) {
	dir := t.TempDir()
	now := time.Date(2026, 12, 29, 12, 0, 0, 0, time.UTC)
	savedNow := devicesLeaseStoreNowFn
	savedProbe := devicesLeaseStoreProbeProcessFn
	t.Cleanup(func() {
		devicesLeaseStoreNowFn = savedNow
		devicesLeaseStoreProbeProcessFn = savedProbe
	})
	devicesLeaseStoreNowFn = func() time.Time { return now }
	devicesLeaseStoreProbeProcessFn = func(pid int) (deviceLeaseProcessProbe, error) {
		return deviceLeaseProcessProbe{}, windows.ERROR_ACCESS_DENIED
	}

	// owner-hold past ceiling must never be touched by anything.
	holdPath := deviceLeaseFilePath(dir, "node:held")
	holdBody := fmt.Sprintf(`{"schema":1,"id":"node:held","sessionId":"owner-hold","holder":"","claimedAt":%d,"lastSeenAt":%d}`, now.Add(-24*time.Hour).UnixMilli(), now.Add(-24*time.Hour).UnixMilli())
	if err := os.WriteFile(holdPath, []byte(holdBody), 0o600); err != nil {
		t.Fatal(err)
	}

	// Undetermined ownerPid probe must stay.
	unkPath := deviceLeaseFilePath(dir, "unk-dev")
	unkBody := fmt.Sprintf(`{"schema":1,"id":"unk-dev","sessionId":"sess-u","claimedAt":%d,"lastSeenAt":%d,"ownerPid":7777}`, now.Add(-1*time.Minute).UnixMilli(), now.Add(-1*time.Minute).UnixMilli())
	if err := os.WriteFile(unkPath, []byte(unkBody), 0o600); err != nil {
		t.Fatal(err)
	}

	// Fresh corrupt (<60s) must stay; old corrupt (>60s) must be swept.
	freshCorrupt := filepath.Join(dir, "fresh-corrupt.json")
	oldCorrupt := filepath.Join(dir, "old-corrupt.json")
	if err := os.WriteFile(freshCorrupt, []byte(""), 0o600); err != nil {
		t.Fatal(err)
	}
	if err := os.Chtimes(freshCorrupt, now.Add(-30*time.Second), now.Add(-30*time.Second)); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(oldCorrupt, []byte("{bad"), 0o600); err != nil {
		t.Fatal(err)
	}
	if err := os.Chtimes(oldCorrupt, now.Add(-90*time.Second), now.Add(-90*time.Second)); err != nil {
		t.Fatal(err)
	}

	// Unknown schema 99 must be skipped untouched.
	schema99 := filepath.Join(dir, "future.json")
	if err := os.WriteFile(schema99, []byte(`{"schema":99,"id":"future","sessionId":"s99"}`), 0o600); err != nil {
		t.Fatal(err)
	}
	if err := os.Chtimes(schema99, now.Add(-24*time.Hour), now.Add(-24*time.Hour)); err != nil {
		t.Fatal(err)
	}

	// Non-JSON temp file ignored.
	tmpFile := filepath.Join(dir, ".tmp-123-abcdef")
	if err := os.WriteFile(tmpFile, []byte("partial"), 0o600); err != nil {
		t.Fatal(err)
	}

	sr, err := SweepDeviceLeases(context.Background(), DeviceLeaseSweepOptions{Devices: testLeaseDevicesCfg(dir)})
	if err != nil {
		t.Fatal(err)
	}
	if len(sr.Removed) != 1 || sr.Removed[0].File != "old-corrupt.json" || sr.Removed[0].Reason != "corrupt" {
		t.Fatalf("unexpected removed: %+v", sr.Removed)
	}
	if sr.SkippedUnknown != 1 {
		t.Fatalf("skippedUnknown=%d, want 1", sr.SkippedUnknown)
	}
	for _, keep := range []string{holdPath, unkPath, freshCorrupt, schema99, tmpFile} {
		if _, err := os.Stat(keep); err != nil {
			t.Fatalf("expected %s to remain: %v", keep, err)
		}
	}

	// owner-hold protected on claim, release, --all, forced session, and renew.
	cr, err := ClaimDeviceLeases(context.Background(), DeviceLeaseClaimOptions{
		Devices: testLeaseDevicesCfg(dir),
		Caller:  DeviceLeaseCallerOptions{SessionID: "sess-x", OwnerPID: -1},
		Targets: []string{"node:held"},
	})
	if err != nil || cr.Outcome != deviceLeaseOutcomeBusy {
		t.Fatalf("claim owner-hold = (%+v, %v), want busy", cr, err)
	}
	rr, err := ReleaseDeviceLeases(context.Background(), DeviceLeaseReleaseOptions{
		Devices: testLeaseDevicesCfg(dir),
		Caller:  DeviceLeaseCallerOptions{SessionID: "sess-x", OwnerPID: -1},
		Targets: []string{"node:held"},
	})
	if err != nil || rr.Outcome != deviceLeaseOutcomeRefused {
		t.Fatalf("release owner-hold = (%+v, %v), want refused", rr, err)
	}
	rf, err := ReleaseDeviceLeases(context.Background(), DeviceLeaseReleaseOptions{
		Devices:             testLeaseDevicesCfg(dir),
		ForceOwnerSessionID: "owner-hold",
	})
	if err != nil || rf.Outcome != deviceLeaseOutcomeRefused {
		t.Fatalf("force release owner-hold = (%+v, %v), want refused", rf, err)
	}
	rn, err := RenewDeviceLeases(context.Background(), DeviceLeaseRenewOptions{
		Devices: testLeaseDevicesCfg(dir),
		Caller:  DeviceLeaseCallerOptions{SessionID: "sess-x", OwnerPID: -1},
		Targets: []string{"node:held"},
	})
	if err != nil || rn.Outcome != deviceLeaseOutcomeRefused {
		t.Fatalf("renew owner-hold = (%+v, %v), want refused", rn, err)
	}
	if _, err := os.Stat(holdPath); err != nil {
		t.Fatalf("owner-hold disappeared: %v", err)
	}
}

// An owner hold stays an owner hold whatever else its file lacks (DEVICE-LEASE
// rules 4 and 7): earlier writers left out schema.
func TestDeviceLeaseStore_IncompleteOwnerHoldIsStillProtected(t *testing.T) {
	bodies := map[string]string{
		"no-schema":    `{"id":"node:HOLD","sessionId":"owner-hold","reason":"r","claimedAt":1798000000000,"project":"owner"}`,
		"null-schema":  `{"schema":null,"id":"node:HOLD","sessionId":"owner-hold"}`,
		"text-schema":  `{"schema":"1","id":"node:HOLD","sessionId":"owner-hold"}`,
		"other-schema": `{"schema":2,"id":"node:HOLD","sessionId":"owner-hold"}`,
		"no-id":        `{"schema":1,"sessionId":"owner-hold"}`,
	}
	for name, body := range bodies {
		t.Run(name, func(t *testing.T) {
			dir := t.TempDir()
			cfg := testLeaseDevicesCfg(dir)
			caller := DeviceLeaseCallerOptions{SessionID: "sess-x", OwnerPID: -1}
			path := deviceLeaseFilePath(dir, "node:HOLD")
			if err := os.WriteFile(path, []byte(body), 0o600); err != nil {
				t.Fatal(err)
			}
			old := time.Now().Add(-24 * time.Hour)
			if err := os.Chtimes(path, old, old); err != nil {
				t.Fatal(err)
			}
			ctx := context.Background()

			sr, err := SweepDeviceLeases(ctx, DeviceLeaseSweepOptions{Devices: cfg})
			if err != nil || len(sr.Removed) != 0 || sr.Kept != 1 {
				t.Fatalf("sweep = (%+v, %v), want the hold kept", sr, err)
			}
			cr, err := ClaimDeviceLeases(ctx, DeviceLeaseClaimOptions{Devices: cfg, Caller: caller, Targets: []string{"node:HOLD"}})
			if err != nil || cr.Outcome != deviceLeaseOutcomeBusy || len(cr.Busy) != 1 || cr.Busy[0].SessionID != deviceLeaseOwnerHoldSession {
				t.Fatalf("claim = (%+v, %v), want busy naming owner-hold", cr, err)
			}
			rr, err := ReleaseDeviceLeases(ctx, DeviceLeaseReleaseOptions{Devices: cfg, Caller: caller, Targets: []string{"node:HOLD"}})
			if err != nil || rr.Outcome != deviceLeaseOutcomeRefused {
				t.Fatalf("release = (%+v, %v), want refused", rr, err)
			}
			if _, err := ReleaseDeviceLeases(ctx, DeviceLeaseReleaseOptions{Devices: cfg, Caller: caller, All: true}); err != nil {
				t.Fatal(err)
			}
			if _, err := ReleaseDeviceLeases(ctx, DeviceLeaseReleaseOptions{Devices: cfg, ForceOwnerSessionID: deviceLeaseOwnerHoldSession}); err != nil {
				t.Fatal(err)
			}
			got, err := os.ReadFile(path)
			if err != nil || string(got) != body {
				t.Fatalf("hold file changed: %q, %v", got, err)
			}
		})
	}
}

// A lease file that cannot be removed is still held, so the answer must not be
// "absent".
func TestDeviceLeaseStore_ReleaseAllReportsAFileItCannotRemove(t *testing.T) {
	dir := t.TempDir()
	cfg := testLeaseDevicesCfg(dir)
	caller := DeviceLeaseCallerOptions{SessionID: "sess-a", OwnerPID: -1}
	if res, err := ClaimDeviceLeases(context.Background(), DeviceLeaseClaimOptions{Devices: cfg, Caller: caller, Targets: []string{"dev1"}}); err != nil || res.Outcome != deviceLeaseOutcomeClaimed {
		t.Fatalf("claim = (%+v, %v)", res, err)
	}
	path := deviceLeaseFilePath(dir, "dev1")
	ptr, err := windows.UTF16PtrFromString(path)
	if err != nil {
		t.Fatal(err)
	}
	// Another reader has the file open without delete sharing.
	h, err := windows.CreateFile(ptr, windows.GENERIC_READ, windows.FILE_SHARE_READ|windows.FILE_SHARE_WRITE, nil, windows.OPEN_EXISTING, windows.FILE_ATTRIBUTE_NORMAL, 0)
	if err != nil {
		t.Fatal(err)
	}
	defer windows.CloseHandle(h)

	for name, opts := range map[string]DeviceLeaseReleaseOptions{
		"all":           {Devices: cfg, Caller: caller, All: true},
		"owner-session": {Devices: cfg, ForceOwnerSessionID: "sess-a"},
	} {
		if res, err := ReleaseDeviceLeases(context.Background(), opts); err == nil {
			t.Errorf("%s: outcome %q with no error while the lease file is still there", name, res.Outcome)
		}
	}
}

func TestDeviceLeaseStore_ReleaseOwnerChecksAllAndForceSession(t *testing.T) {
	dir := t.TempDir()
	claim := func(sess, holder, key string) {
		res, err := ClaimDeviceLeases(context.Background(), DeviceLeaseClaimOptions{
			Devices: testLeaseDevicesCfg(dir),
			Caller:  DeviceLeaseCallerOptions{SessionID: sess, Holder: holder, OwnerPID: -1},
			Targets: []string{key},
		})
		if err != nil || res.Outcome != deviceLeaseOutcomeClaimed {
			t.Fatalf("claim(%s,%s,%s) = (%+v, %v)", sess, holder, key, res, err)
		}
	}
	claim("sess-a", "worker-1", "dev1")
	claim("sess-a", "worker-2", "dev2")
	claim("sess-b", "", "dev3")

	// Foreign release refused.
	r1, err := ReleaseDeviceLeases(context.Background(), DeviceLeaseReleaseOptions{
		Devices: testLeaseDevicesCfg(dir),
		Caller:  DeviceLeaseCallerOptions{SessionID: "sess-c", OwnerPID: -1},
		Targets: []string{"dev1"},
	})
	if err != nil || r1.Outcome != deviceLeaseOutcomeRefused || len(r1.Refused) != 1 {
		t.Fatalf("foreign release = (%+v, %v), want refused", r1, err)
	}

	// Sibling holder release refused.
	r2, err := ReleaseDeviceLeases(context.Background(), DeviceLeaseReleaseOptions{
		Devices: testLeaseDevicesCfg(dir),
		Caller:  DeviceLeaseCallerOptions{SessionID: "sess-a", Holder: "worker-2", OwnerPID: -1},
		Targets: []string{"dev1"},
	})
	if err != nil || r2.Outcome != deviceLeaseOutcomeRefused {
		t.Fatalf("sibling release = (%+v, %v), want refused", r2, err)
	}

	// Absent release is idempotent.
	rAbs, err := ReleaseDeviceLeases(context.Background(), DeviceLeaseReleaseOptions{
		Devices: testLeaseDevicesCfg(dir),
		Caller:  DeviceLeaseCallerOptions{SessionID: "sess-a", OwnerPID: -1},
		Targets: []string{"does-not-exist"},
	})
	if err != nil || rAbs.Outcome != deviceLeaseOutcomeAbsent || len(rAbs.Absent) != 1 {
		t.Fatalf("absent release = (%+v, %v), want absent", rAbs, err)
	}

	// Case-insensitive holder match releases dev1 only under --all for worker-1.
	rAll, err := ReleaseDeviceLeases(context.Background(), DeviceLeaseReleaseOptions{
		Devices: testLeaseDevicesCfg(dir),
		Caller:  DeviceLeaseCallerOptions{SessionID: "sess-a", Holder: "WORKER-1", OwnerPID: -1},
		All:     true,
	})
	if err != nil || rAll.Outcome != deviceLeaseOutcomeReleased || len(rAll.Released) != 1 || rAll.Released[0] != "dev1" {
		t.Fatalf("all release = (%+v, %v), want [dev1]", rAll, err)
	}

	// Forced finished-session cleanup removes sess-a's remaining dev2 while keeping sess-b's dev3.
	rForce, err := ReleaseDeviceLeases(context.Background(), DeviceLeaseReleaseOptions{
		Devices:             testLeaseDevicesCfg(dir),
		ForceOwnerSessionID: "sess-a",
	})
	if err != nil || rForce.Outcome != deviceLeaseOutcomeReleased || len(rForce.Released) != 1 || rForce.Released[0] != "dev2" {
		t.Fatalf("force release = (%+v, %v), want [dev2]", rForce, err)
	}
	if _, err := os.Stat(deviceLeaseFilePath(dir, "dev3")); err != nil {
		t.Fatalf("unrelated sess-b dev3 removed: %v", err)
	}
}

func TestDeviceLeaseStore_RenewPreservesClaimedAtAndUnknownFields(t *testing.T) {
	dir := t.TempDir()
	now := time.Date(2026, 12, 29, 10, 0, 0, 0, time.UTC)
	savedNow := devicesLeaseStoreNowFn
	t.Cleanup(func() { devicesLeaseStoreNowFn = savedNow })
	devicesLeaseStoreNowFn = func() time.Time { return now }

	p := deviceLeaseFilePath(dir, "node:renew1")
	initialClaimed := now.Add(-15 * time.Minute).UnixMilli()
	initialLastSeen := now.Add(-10 * time.Minute).UnixMilli()
	body := fmt.Sprintf(`{"schema":1,"id":"node:renew1","sessionId":"sess-r","holder":"sub1","claimedAt":%d,"lastSeenAt":%d,"customFutureField":"keep-me"}`, initialClaimed, initialLastSeen)
	if err := os.WriteFile(p, []byte(body), 0o600); err != nil {
		t.Fatal(err)
	}

	// Foreign renew refused.
	rnBad, err := RenewDeviceLeases(context.Background(), DeviceLeaseRenewOptions{
		Devices: testLeaseDevicesCfg(dir),
		Caller:  DeviceLeaseCallerOptions{SessionID: "other", OwnerPID: -1},
		Targets: []string{"node:renew1"},
	})
	if err != nil || rnBad.Outcome != deviceLeaseOutcomeRefused {
		t.Fatalf("foreign renew = (%+v, %v), want refused", rnBad, err)
	}

	// Owner renew advances lastSeenAt, keeps claimedAt and customFutureField.
	rnOK, err := RenewDeviceLeases(context.Background(), DeviceLeaseRenewOptions{
		Devices: testLeaseDevicesCfg(dir),
		Caller:  DeviceLeaseCallerOptions{SessionID: "sess-r", Holder: "SUB1", OwnerPID: -1},
		Targets: []string{"node:renew1"},
	})
	if err != nil || rnOK.Outcome != deviceLeaseOutcomeRenewed {
		t.Fatalf("owner renew = (%+v, %v), want renewed", rnOK, err)
	}
	raw, err := os.ReadFile(p)
	if err != nil {
		t.Fatal(err)
	}
	var m map[string]any
	if err := json.Unmarshal(raw, &m); err != nil {
		t.Fatal(err)
	}
	if int64(m["claimedAt"].(float64)) != initialClaimed {
		t.Fatalf("claimedAt changed: got %v, want %d", m["claimedAt"], initialClaimed)
	}
	if int64(m["lastSeenAt"].(float64)) != now.UnixMilli() {
		t.Fatalf("lastSeenAt = %v, want %d", m["lastSeenAt"], now.UnixMilli())
	}
	if m["customFutureField"] != "keep-me" {
		t.Fatalf("unknown field lost: %+v", m)
	}
}

func TestDeviceLeaseStore_LegacySchema1InteropAndConformanceValidation(t *testing.T) {
	dir := t.TempDir()
	now := time.Date(2026, 12, 29, 12, 0, 0, 0, time.UTC)
	savedNow := devicesLeaseStoreNowFn
	savedProbe := devicesLeaseStoreProbeProcessFn
	savedRONow := devicesLeaseNowFn
	t.Cleanup(func() {
		devicesLeaseStoreNowFn = savedNow
		devicesLeaseStoreProbeProcessFn = savedProbe
		devicesLeaseNowFn = savedRONow
	})
	devicesLeaseStoreNowFn = func() time.Time { return now }
	devicesLeaseNowFn = func() time.Time { return now }
	devicesLeaseStoreProbeProcessFn = func(pid int) (deviceLeaseProcessProbe, error) {
		if pid == 9001 {
			return deviceLeaseProcessProbe{Running: false}, nil
		}
		return deviceLeaseProcessProbe{Running: true, HasStart: true, StartedAt: now.Add(-2 * time.Hour)}, nil
	}

	// Write a legacy schema-1 lease with RFC3339 claimedAt, Unix-seconds lastSeenAt, and omitted holder.
	legacyPath := deviceLeaseFilePath(dir, "node:legacy-alive")
	legacyBody := fmt.Sprintf(`{"schema":1,"id":"node:legacy-alive","sessionId":"sess-l","pid":9002,"claimedAt":"2026-12-29T11:30:00Z","lastSeenAt":%d,"transcriptPath":null}`, now.Add(-5*time.Minute).Unix())
	if err := os.WriteFile(legacyPath, []byte(legacyBody), 0o600); err != nil {
		t.Fatal(err)
	}

	// FileDO claim on another key is immediately readable by read-only loadDeviceLeases.
	_, err := ClaimDeviceLeases(context.Background(), DeviceLeaseClaimOptions{
		Devices: testLeaseDevicesCfg(dir),
		Caller:  DeviceLeaseCallerOptions{SessionID: "sess-new", Holder: "h1", Reason: "interop", OwnerPID: -1},
		Targets: []string{"avd:Interop_API_35"},
	})
	if err != nil {
		t.Fatal(err)
	}
	ro := loadDeviceLeases(dir)
	if ro.Status != devicesLeasesStatusOK {
		t.Fatalf("read-only loadDeviceLeases status=%q unreadable=%d, want ok", ro.Status, ro.UnreadableCount)
	}
	if _, ok := ro.ByID["avd:interop_api_35"]; !ok {
		t.Fatalf("read-only store missing newly claimed key: %+v", ro.ByID)
	}
	if _, ok := ro.ByID["node:legacy-alive"]; !ok {
		t.Fatalf("read-only store missing legacy key: %+v", ro.ByID)
	}

	// Legacy dead owner >10m sweeps; legacy quiet >45m sweeps; legacy age >120m sweeps.
	deadLegacy := fmt.Sprintf(`{"schema":1,"id":"leg-dead","sessionId":"sd","pid":9001,"claimedAt":%d,"lastSeenAt":%d}`, now.Add(-20*time.Minute).UnixMilli(), now.Add(-11*time.Minute).UnixMilli())
	staleLegacy := fmt.Sprintf(`{"schema":1,"id":"leg-stale","sessionId":"ss","pid":9002,"claimedAt":%d,"lastSeenAt":%d}`, now.Add(-50*time.Minute).UnixMilli(), now.Add(-46*time.Minute).UnixMilli())
	ceilingLegacy := fmt.Sprintf(`{"schema":1,"id":"leg-ceil","sessionId":"sc","pid":9002,"claimedAt":%d,"lastSeenAt":%d}`, now.Add(-121*time.Minute).UnixMilli(), now.Add(-1*time.Minute).UnixMilli())
	for k, b := range map[string]string{"leg-dead": deadLegacy, "leg-stale": staleLegacy, "leg-ceil": ceilingLegacy} {
		if err := os.WriteFile(deviceLeaseFilePath(dir, k), []byte(b), 0o600); err != nil {
			t.Fatal(err)
		}
	}

	sr, err := SweepDeviceLeases(context.Background(), DeviceLeaseSweepOptions{Devices: testLeaseDevicesCfg(dir)})
	if err != nil {
		t.Fatal(err)
	}
	reasons := map[string]string{}
	for _, item := range sr.Removed {
		reasons[item.ID] = item.Reason
	}
	if reasons["leg-dead"] != "legacy-dead-owner" || reasons["leg-stale"] != "session-stale" || reasons["leg-ceil"] != "lease-ceiling" {
		t.Fatalf("unexpected legacy sweep reasons: %+v", reasons)
	}
	if _, err := os.Stat(legacyPath); err != nil {
		t.Fatalf("alive legacy lease was removed: %v", err)
	}

	// Negative key/holder grammar checks matching DEVICE-LEASE rule 2.
	for _, badKey := range []string{"", "-bad", strings.Repeat("k", 97), "avd:bad/name"} {
		if isValidDeviceLeaseKey(badKey) {
			t.Fatalf("expected invalid key %q", badKey)
		}
	}
	for _, badHolder := range []string{strings.Repeat("h", 65), "worker 1", "-h"} {
		if isValidDeviceLeaseHolder(badHolder) {
			t.Fatalf("expected invalid holder %q", badHolder)
		}
	}
}

func TestDeviceLeaseStore_LockTimeoutAndNotConfigured(t *testing.T) {
	if _, err := ClaimDeviceLeases(context.Background(), DeviceLeaseClaimOptions{
		Caller:  DeviceLeaseCallerOptions{SessionID: "s1", OwnerPID: -1},
		Targets: []string{"dev1"},
	}); !errors.Is(err, ErrDeviceLeasesNotConfigured) {
		t.Fatalf("unconfigured err=%v, want ErrDeviceLeasesNotConfigured", err)
	}

	fileAsDir := filepath.Join(t.TempDir(), "not-a-dir")
	if err := os.WriteFile(fileAsDir, []byte("x"), 0o600); err != nil {
		t.Fatal(err)
	}
	if _, err := SweepDeviceLeases(context.Background(), DeviceLeaseSweepOptions{
		Devices: testLeaseDevicesCfg(fileAsDir),
	}); !errors.Is(err, ErrDeviceLeasesUnreadable) {
		t.Fatalf("file-as-dir err=%v, want ErrDeviceLeasesUnreadable", err)
	}

	dir := t.TempDir()
	unlock, err := acquireDeviceLeaseStoreLock(context.Background(), dir, time.Second)
	if err != nil {
		t.Fatal(err)
	}
	defer unlock()

	_, err = ClaimDeviceLeases(context.Background(), DeviceLeaseClaimOptions{
		Devices:     testLeaseDevicesCfg(dir),
		Caller:      DeviceLeaseCallerOptions{SessionID: "s1", OwnerPID: -1},
		Targets:     []string{"dev1"},
		LockTimeout: 80 * time.Millisecond,
	})
	if !errors.Is(err, ErrDeviceLeaseLockTimeout) {
		t.Fatalf("lock contention err=%v, want ErrDeviceLeaseLockTimeout", err)
	}
}

func TestDeviceLeaseStore_NoHardcodedCanonOrDeviceNames(t *testing.T) {
	forbidden := []string{
		"HW11",
		"STAGING",
		"W25",
		"SZAMEDIA",
		"sza-unified-rules",
		"CANONR-",
		"device-lease.ps1",
		`P:\Contracts`,
		".sza",
	}
	for _, file := range []string{"devices_lease_store_windows.go", "remote_hosts.go"} {
		data, err := os.ReadFile(file)
		if err != nil {
			t.Fatalf("read %s: %v", file, err)
		}
		lower := strings.ToLower(string(data))
		for _, needle := range forbidden {
			if strings.Contains(lower, strings.ToLower(needle)) {
				t.Fatalf("%s contains forbidden hardcoded string %q", file, needle)
			}
		}
	}
}
