//go:build windows

package sessionhost

import (
	"context"
	"encoding/json"
	"errors"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"sync"
	"testing"
	"time"

	"filedo/statedir"
)

func intPtr(v int) *int { return &v }

func stubMemReader(availMB, totalMB uint64) MemoryReader {
	return func() MemorySample {
		return OKMemorySample(availMB*bytesPerMiB, totalMB*bytesPerMiB)
	}
}

func stubCPUReader(percent float64, sampleMs time.Duration) func(context.Context, time.Duration) CPUSample {
	return func(_ context.Context, _ time.Duration) CPUSample {
		return OKCPUSample(percent, sampleMs)
	}
}

func TestHostIPC_SimultaneousStartLastSlotRace(t *testing.T) {
	stateDir := t.TempDir()
	sessionsDir := filepath.Join(stateDir, "sessions")
	t.Setenv(statedir.EnvOverride, stateDir)

	writeTestSettings(t, stateDir, map[string]any{
		"enabled":                true,
		"maxSessions":            8,
		"maxDepth":               2,
		"defaultSlotWaitSeconds": 0,
		"maxSlotWaitSeconds":     5,
		"slots": map[string]any{
			"all":   1,
			"build": 1,
		},
		"profiles": map[string]any{
			"worker": map[string]any{
				"program":  os.Args[0],
				"args":     []string{"-test.run=^TestHelperProcess$"},
				"protocol": string(ProtocolRawStdio),
				"envAllow": []string{helperEnvVar},
				"slots":    []string{"all"},
			},
		},
	})

	host, _, _ := startTestHost(t, HostOptions{
		SessionsDir:  sessionsDir,
		MemoryReader: stubMemReader(8192, 16384),
		CPUReader:    stubCPUReader(12.5, 50*time.Millisecond),
	})
	client := testClient(t, host.PipePath(), host.MutexName(), sessionsDir)

	ctx, cancel := context.WithTimeout(context.Background(), 4*time.Second)
	defer cancel()

	// Unknown slot is refused without claiming any slot.
	if _, err := client.StartDetailed(ctx, StartRequest{
		Profile: "worker",
		Slots:   []string{"missing-slot"},
		Env:     map[string]string{helperEnvVar: "raw-fake"},
	}, "owner", SenderRoleOwner); RefusalReasonOf(err) != ReasonUnknownSlot {
		t.Fatalf("unknown slot err = %v, want reason %q", err, ReasonUnknownSlot)
	}
	resSnap, err := client.Resources(ctx, IPCResourcesParams{})
	if err != nil {
		t.Fatalf("Resources after unknown slot failed: %v", err)
	}
	for _, s := range resSnap.Slots {
		if s.Used != 0 {
			t.Fatalf("slot %q unexpectedly claimed (%d used) after unknown slot refusal", s.Name, s.Used)
		}
	}

	// Two simultaneous start requests racing for the single "all" slot.
	type outcome struct {
		title string
		res   IPCStartResult
		err   error
	}
	gate := make(chan struct{})
	outcomes := make(chan outcome, 2)
	var wg sync.WaitGroup
	for _, title := range []string{"racer-a", "racer-b"} {
		wg.Add(1)
		go func(ttl string) {
			defer wg.Done()
			<-gate
			r, rerr := client.StartDetailed(ctx, StartRequest{
				Profile: "worker",
				Title:   ttl,
				Env:     map[string]string{helperEnvVar: "raw-fake"},
			}, "owner", SenderRoleOwner)
			outcomes <- outcome{title: ttl, res: r, err: rerr}
		}(title)
	}
	close(gate)
	wg.Wait()
	close(outcomes)

	var winners, full []outcome
	for o := range outcomes {
		if o.err != nil {
			t.Fatalf("racer %q returned unexpected error: %v", o.title, o.err)
		}
		switch o.res.Status {
		case StartStatusStarted:
			winners = append(winners, o)
		case StartStatusSlotFull:
			full = append(full, o)
		default:
			t.Fatalf("racer %q returned unexpected status %q: %+v", o.title, o.res.Status, o.res)
		}
	}
	if len(winners) != 1 || len(full) != 1 {
		t.Fatalf("expected 1 winner and 1 slot-full, got winners=%d full=%d", len(winners), len(full))
	}

	winner := winners[0].res.Session
	defer func() {
		_, _ = client.Stop(ctx, winner.ID, 300*time.Millisecond)
	}()

	if strings.Join(winner.Slots, ",") != "all" {
		t.Fatalf("winner.Slots = %v, want [all]", winner.Slots)
	}
	sfe := full[0].res.SlotFull
	if sfe == nil || len(sfe.FullSlots) != 1 || sfe.FullSlots[0].Name != "all" {
		t.Fatalf("unexpected SlotFull detail: %+v", sfe)
	}
	holders := sfe.FullSlots[0].Holders
	if len(holders) != 1 || holders[0].SessionID != winner.ID || holders[0].Profile != "worker" || holders[0].Title != winner.Title {
		t.Fatalf("SlotFull holders = %+v, want winner %s (%s/%s)", holders, winner.ID, winner.Profile, winner.Title)
	}

	// Client.Start returns *SlotFullError directly for callers expecting an error.
	if _, err := client.Start(ctx, StartRequest{
		Profile: "worker",
		Slots:   []string{"build"},
		Env:     map[string]string{helperEnvVar: "raw-fake"},
	}, "owner", SenderRoleOwner); err == nil {
		t.Fatalf("expected SlotFullError from Client.Start while 'all' is held")
	} else if got, ok := IsSlotFull(err); !ok || len(got.FullSlots) != 1 || got.FullSlots[0].Name != "all" {
		t.Fatalf("Client.Start err = %v, want *SlotFullError for slot 'all'", err)
	}
	// Failed union acquisition (all + build) must NOT have claimed 'build'.
	resSnap, err = client.Resources(ctx, IPCResourcesParams{})
	if err != nil {
		t.Fatalf("Resources failed: %v", err)
	}
	for _, s := range resSnap.Slots {
		if s.Name == "build" && s.Used != 0 {
			t.Fatalf("slot 'build' was leaked on partial conflict: %+v", s)
		}
	}
}

func TestHostIPC_SlotReleaseOnKillStopExitAndLaunchFailure(t *testing.T) {
	stateDir := t.TempDir()
	sessionsDir := filepath.Join(stateDir, "sessions")
	t.Setenv(statedir.EnvOverride, stateDir)

	missingExe := filepath.Join(stateDir, "does-not-exist-binary.exe")
	writeTestSettings(t, stateDir, map[string]any{
		"enabled":                true,
		"maxSessions":            4,
		"maxDepth":               2,
		"defaultSlotWaitSeconds": 0,
		"maxSlotWaitSeconds":     1,
		"slots": map[string]any{
			"all": 1,
		},
		"profiles": map[string]any{
			"worker": map[string]any{
				"program":  os.Args[0],
				"args":     []string{"-test.run=^TestHelperProcess$"},
				"protocol": string(ProtocolRawStdio),
				"envAllow": []string{helperEnvVar},
				"slots":    []string{"all"},
			},
			"broken": map[string]any{
				"program":  missingExe,
				"protocol": string(ProtocolRawStdio),
				"slots":    []string{"all"},
			},
		},
	})

	host, cancelHost, hostDone := startTestHost(t, HostOptions{
		SessionsDir:  sessionsDir,
		MemoryReader: stubMemReader(8192, 16384),
		CPUReader:    stubCPUReader(5.0, 50*time.Millisecond),
		StopGrace:    100 * time.Millisecond,
	})
	client := testClient(t, host.PipePath(), host.MutexName(), sessionsDir)

	ctx, cancel := context.WithTimeout(context.Background(), 4*time.Second)
	defer cancel()

	// 1. Failed process launch after slot acquisition releases slot immediately.
	if _, err := client.StartDetailed(ctx, StartRequest{Profile: "broken"}, "owner", SenderRoleOwner); err == nil {
		t.Fatalf("expected launch error for missing binary")
	}
	snap, err := client.Resources(ctx, IPCResourcesParams{})
	if err != nil || len(snap.Slots) != 1 || snap.Slots[0].Used != 0 {
		t.Fatalf("slot leaked after launch failure: err=%v snap=%+v", err, snap)
	}

	// 2. Normal process exit releases slot automatically.
	exitSess, err := client.StartDetailed(ctx, StartRequest{
		Profile: "worker",
		Title:   "short-lived",
		Env:     map[string]string{helperEnvVar: "env-dump"},
	}, "owner", SenderRoleOwner)
	if err != nil || exitSess.Status != StartStatusStarted {
		t.Fatalf("start env-dump failed: err=%v res=%+v", err, exitSess)
	}
	freed := false
	deadline := time.Now().Add(2 * time.Second)
	for time.Now().Before(deadline) {
		snap, err = client.Resources(ctx, IPCResourcesParams{})
		if err == nil && len(snap.Slots) == 1 && snap.Slots[0].Used == 0 {
			freed = true
			break
		}
		time.Sleep(25 * time.Millisecond)
	}
	if !freed {
		t.Fatalf("slot not released after normal exit: %+v", snap)
	}

	// 3. Forced Job Object tree kill unblocks a waiting caller.
	treeRes, err := client.StartDetailed(ctx, StartRequest{
		Profile: "worker",
		Title:   "tree-holder",
		Env:     map[string]string{helperEnvVar: "spawn-grandchild"},
	}, "owner", SenderRoleOwner)
	if err != nil || treeRes.Status != StartStatusStarted {
		t.Fatalf("start spawn-grandchild failed: err=%v res=%+v", err, treeRes)
	}
	var childPID, grandPID uint32
	deadline = time.Now().Add(2 * time.Second)
	for time.Now().Before(deadline) {
		out, oerr := client.Output(ctx, IPCOutputParams{ID: treeRes.Session.ID, Offset: 0, FollowMs: 250})
		if oerr == nil {
			for _, line := range strings.Split(out.Data, "\n") {
				if idx := strings.Index(line, "CHILD_PID="); idx >= 0 {
					if v, perr := strconv.ParseUint(strings.TrimSpace(line[idx+len("CHILD_PID="):]), 10, 32); perr == nil {
						childPID = uint32(v)
					}
				}
				if idx := strings.Index(line, "GRANDCHILD_PID="); idx >= 0 {
					if v, perr := strconv.ParseUint(strings.TrimSpace(line[idx+len("GRANDCHILD_PID="):]), 10, 32); perr == nil {
						grandPID = uint32(v)
					}
				}
			}
			if childPID != 0 && grandPID != 0 {
				break
			}
		}
	}
	if childPID == 0 || grandPID == 0 {
		t.Fatalf("did not capture PIDs (child=%d grand=%d)", childPID, grandPID)
	}

	waiterCh := make(chan struct {
		res IPCStartResult
		err error
	}, 1)
	go func() {
		r, rerr := client.StartDetailed(ctx, StartRequest{
			Profile:     "worker",
			Title:       "waiter-after-kill",
			WaitSeconds: intPtr(10), // clamped to maxSlotWaitSeconds=1
			Env:         map[string]string{helperEnvVar: "raw-fake"},
		}, "owner", SenderRoleOwner)
		waiterCh <- struct {
			res IPCStartResult
			err error
		}{res: r, err: rerr}
	}()
	time.Sleep(120 * time.Millisecond)

	stopped, err := client.Stop(ctx, treeRes.Session.ID, 100*time.Millisecond)
	if err != nil {
		t.Fatalf("Stop tree-holder failed: %v", err)
	}
	if stopped.StopReason != "terminated" {
		t.Fatalf("StopReason = %q, want terminated", stopped.StopReason)
	}
	if !waitProcessDead(childPID, 2*time.Second) || !waitProcessDead(grandPID, 2*time.Second) {
		t.Fatalf("tree kill left live processes (child=%d grand=%d)", childPID, grandPID)
	}

	waiter := <-waiterCh
	if waiter.err != nil || waiter.res.Status != StartStatusStarted {
		t.Fatalf("waiter did not win after tree kill: err=%v res=%+v", waiter.err, waiter.res)
	}

	// 4. Bounded wait timeout clamped to maxSlotWaitSeconds=1 returns SlotFull with TimedOut=true.
	startWait := time.Now()
	timeoutRes, err := client.StartDetailed(ctx, StartRequest{
		Profile:     "worker",
		Title:       "will-timeout",
		WaitSeconds: intPtr(60), // clamped to 1s
		Env:         map[string]string{helperEnvVar: "raw-fake"},
	}, "owner", SenderRoleOwner)
	elapsed := time.Since(startWait)
	if err != nil {
		t.Fatalf("bounded wait returned error instead of normal slot-full: %v", err)
	}
	if timeoutRes.Status != StartStatusSlotFull || timeoutRes.SlotFull == nil || !timeoutRes.SlotFull.TimedOut {
		t.Fatalf("expected timed-out slot-full result, got %+v", timeoutRes)
	}
	if elapsed > 2200*time.Millisecond {
		t.Fatalf("bounded wait took %s, expected clamp around 1s", elapsed)
	}
	if timeoutRes.SlotFull.Waited <= 0 {
		t.Fatalf("expected Waited duration restored on client, got %v", timeoutRes.SlotFull.Waited)
	}

	// 5. External process kill releases the slot so the next start succeeds.
	sessID := waiter.res.Session.ID
	holder, ok := host.lookupSession(sessID)
	if !ok {
		t.Fatalf("host missing session %s", sessID)
	}
	killProcessByPID(holder.PID())
	deadline = time.Now().Add(2 * time.Second)
	freed = false
	for time.Now().Before(deadline) {
		snap, err = client.Resources(ctx, IPCResourcesParams{})
		if err == nil && len(snap.Slots) == 1 && snap.Slots[0].Used == 0 {
			freed = true
			break
		}
		time.Sleep(25 * time.Millisecond)
	}
	if !freed {
		t.Fatalf("slot not released after external kill: %+v", snap)
	}

	afterKill, err := client.StartDetailed(ctx, StartRequest{
		Profile: "worker",
		Title:   "after-external-kill",
		Env:     map[string]string{helperEnvVar: "raw-fake"},
	}, "owner", SenderRoleOwner)
	if err != nil || afterKill.Status != StartStatusStarted {
		t.Fatalf("start after external kill failed: err=%v res=%+v", err, afterKill)
	}

	// 6. Host shutdown wakes a waiting caller promptly.
	shutdownWaiter := make(chan error, 1)
	go func() {
		_, rerr := client.StartDetailed(ctx, StartRequest{
			Profile:     "worker",
			Title:       "waiter-during-shutdown",
			WaitSeconds: intPtr(1),
			Env:         map[string]string{helperEnvVar: "raw-fake"},
		}, "owner", SenderRoleOwner)
		shutdownWaiter <- rerr
	}()
	time.Sleep(100 * time.Millisecond)
	cancelHost()
	select {
	case werr := <-shutdownWaiter:
		if werr == nil {
			t.Fatalf("expected waiting caller to abort on host shutdown")
		}
	case <-time.After(2 * time.Second):
		t.Fatalf("waiting caller did not wake on host shutdown")
	}
	select {
	case err := <-hostDone:
		if err != nil {
			t.Fatalf("Host.Run returned error on shutdown: %v", err)
		}
	case <-time.After(2 * time.Second):
		t.Fatalf("host did not shut down cleanly")
	}
}

func TestHostIPC_MemoryFloorGate(t *testing.T) {
	stateDir := t.TempDir()
	sessionsDir := filepath.Join(stateDir, "sessions")
	t.Setenv(statedir.EnvOverride, stateDir)

	writeSettings := func(floorMB uint64) {
		writeTestSettings(t, stateDir, map[string]any{
			"enabled":         true,
			"maxSessions":     4,
			"maxDepth":        2,
			"minFreeMemoryMB": floorMB,
			"slots": map[string]any{
				"all": 1,
			},
			"profiles": map[string]any{
				"worker": map[string]any{
					"program":  os.Args[0],
					"args":     []string{"-test.run=^TestHelperProcess$"},
					"protocol": string(ProtocolRawStdio),
					"envAllow": []string{helperEnvVar},
					"slots":    []string{"all"},
				},
			},
		})
	}
	writeSettings(4096)

	var mu sync.Mutex
	memSample := OKMemorySample(2048*bytesPerMiB, 16384*bytesPerMiB)
	host, _, _ := startTestHost(t, HostOptions{
		SessionsDir: sessionsDir,
		MemoryReader: func() MemorySample {
			mu.Lock()
			defer mu.Unlock()
			return memSample
		},
		CPUReader: stubCPUReader(10.0, 50*time.Millisecond),
	})
	client := testClient(t, host.PipePath(), host.MutexName(), sessionsDir)
	ctx, cancel := context.WithTimeout(context.Background(), 4*time.Second)
	defer cancel()

	// Below floor -> refused with exact numbers, claiming no slot.
	_, err := client.StartDetailed(ctx, StartRequest{
		Profile: "worker",
		Env:     map[string]string{helperEnvVar: "raw-fake"},
	}, "owner", SenderRoleOwner)
	if RefusalReasonOf(err) != ReasonMemoryFloor {
		t.Fatalf("below-floor err = %v, want reason %q", err, ReasonMemoryFloor)
	}
	mfe, ok := IsMemoryFloorError(err)
	if !ok || mfe.Status != "below-floor" || mfe.AvailableMB == nil || *mfe.AvailableMB != 2048 || mfe.TotalMB == nil || *mfe.TotalMB != 16384 || mfe.MinFreeMemoryMB != 4096 {
		t.Fatalf("unexpected MemoryFloorError: %+v (ok=%v)", mfe, ok)
	}
	snap, rerr := client.Resources(ctx, IPCResourcesParams{})
	if rerr != nil || len(snap.Slots) != 1 || snap.Slots[0].Used != 0 {
		t.Fatalf("below-floor refusal must claim no slot: err=%v snap=%+v", rerr, snap)
	}

	// Unreadable memory -> refused as "unknown", claiming no slot.
	mu.Lock()
	memSample = UnknownMemorySample("sensor unavailable")
	mu.Unlock()
	_, err = client.StartDetailed(ctx, StartRequest{
		Profile: "worker",
		Env:     map[string]string{helperEnvVar: "raw-fake"},
	}, "owner", SenderRoleOwner)
	if RefusalReasonOf(err) != ReasonMemoryFloor {
		t.Fatalf("unknown-memory err = %v, want reason %q", err, ReasonMemoryFloor)
	}
	mfe, ok = IsMemoryFloorError(err)
	if !ok || mfe.Status != MetricStatusUnknown || mfe.AvailableMB != nil || mfe.TotalMB != nil || mfe.MinFreeMemoryMB != 4096 {
		t.Fatalf("unexpected unknown MemoryFloorError: %+v (ok=%v)", mfe, ok)
	}
	snap, rerr = client.Resources(ctx, IPCResourcesParams{})
	if rerr != nil || len(snap.Slots) != 1 || snap.Slots[0].Used != 0 {
		t.Fatalf("unknown-memory refusal must claim no slot: err=%v snap=%+v", rerr, snap)
	}

	// At floor after live settings reload -> allowed.
	mu.Lock()
	memSample = OKMemorySample(2048*bytesPerMiB, 16384*bytesPerMiB)
	mu.Unlock()
	writeSettings(2048)

	res, err := client.StartDetailed(ctx, StartRequest{
		Profile: "worker",
		Title:   "at-floor",
		Env:     map[string]string{helperEnvVar: "raw-fake"},
	}, "owner", SenderRoleOwner)
	if err != nil || res.Status != StartStatusStarted {
		t.Fatalf("at-floor start after reload failed: err=%v res=%+v", err, res)
	}
	_, _ = client.Stop(ctx, res.Session.ID, 300*time.Millisecond)
}

func TestHostIPC_ResourcesSnapshotAndUnknownMetrics(t *testing.T) {
	stateDir := t.TempDir()
	sessionsDir := filepath.Join(stateDir, "sessions")
	t.Setenv(statedir.EnvOverride, stateDir)

	writeTestSettings(t, stateDir, map[string]any{
		"enabled":         true,
		"maxSessions":     4,
		"maxDepth":        2,
		"minFreeMemoryMB": 1024,
		"slots": map[string]any{
			"all":   2,
			"build": 1,
		},
		"profiles": map[string]any{
			"worker": map[string]any{
				"program":  os.Args[0],
				"args":     []string{"-test.run=^TestHelperProcess$"},
				"protocol": string(ProtocolRawStdio),
				"envAllow": []string{helperEnvVar},
				"slots":    []string{"all"},
			},
		},
	})

	var mu sync.Mutex
	memSample := OKMemorySample(4096*bytesPerMiB, 16384*bytesPerMiB)
	cpuSample := OKCPUSample(37.5, 75*time.Millisecond)
	host, _, _ := startTestHost(t, HostOptions{
		SessionsDir: sessionsDir,
		MemoryReader: func() MemorySample {
			mu.Lock()
			defer mu.Unlock()
			return memSample
		},
		CPUReader: func(_ context.Context, _ time.Duration) CPUSample {
			mu.Lock()
			defer mu.Unlock()
			return cpuSample
		},
	})
	client := testClient(t, host.PipePath(), host.MutexName(), sessionsDir)
	ctx, cancel := context.WithTimeout(context.Background(), 4*time.Second)
	defer cancel()

	// Start a session holding "all" + "build".
	started, err := client.StartDetailed(ctx, StartRequest{
		Profile: "worker",
		Title:   "holder-one",
		Slots:   []string{"build"},
		Env:     map[string]string{helperEnvVar: "raw-fake"},
	}, "owner", SenderRoleOwner)
	if err != nil || started.Status != StartStatusStarted {
		t.Fatalf("start holder-one failed: err=%v res=%+v", err, started)
	}
	defer func() {
		_, _ = client.Stop(ctx, started.Session.ID, 300*time.Millisecond)
	}()

	snap, err := client.Resources(ctx, IPCResourcesParams{CPUSampleMs: 50})
	if err != nil {
		t.Fatalf("Resources failed: %v", err)
	}
	if !snap.HostRunning || snap.HostPID != os.Getpid() || snap.SlotsStatus != MetricStatusOK {
		t.Fatalf("unexpected host/slots status: %+v", snap)
	}
	if snap.Memory.Status != MetricStatusOK || snap.Memory.AvailableMB == nil || *snap.Memory.AvailableMB != 4096 || snap.Memory.TotalMB == nil || *snap.Memory.TotalMB != 16384 || snap.Memory.MinFreeMemoryMB != 1024 {
		t.Fatalf("unexpected Memory snapshot: %+v", snap.Memory)
	}
	if snap.CPU.Status != MetricStatusOK || snap.CPU.Percent == nil || *snap.CPU.Percent != 37.5 || snap.CPU.SampleMs == nil || *snap.CPU.SampleMs != 75 {
		t.Fatalf("unexpected CPU snapshot: %+v", snap.CPU)
	}
	if len(snap.Slots) != 2 || snap.Slots[0].Name != "all" || snap.Slots[0].Used != 1 || snap.Slots[0].Free != 1 || snap.Slots[1].Name != "build" || snap.Slots[1].Used != 1 || snap.Slots[1].Free != 0 {
		t.Fatalf("unexpected Slots snapshot: %+v", snap.Slots)
	}
	if len(snap.Slots[0].Holders) != 1 || snap.Slots[0].Holders[0].SessionID != started.Session.ID || snap.Slots[0].Holders[0].Title != "holder-one" {
		t.Fatalf("unexpected holder info: %+v", snap.Slots[0].Holders)
	}

	// Unreadable RAM and CPU report "unknown" with no numeric fields.
	mu.Lock()
	memSample = UnknownMemorySample("ram read error")
	cpuSample = UnknownCPUSample("cpu counter error")
	mu.Unlock()
	snap, err = client.Resources(ctx, IPCResourcesParams{})
	if err != nil {
		t.Fatalf("Resources with unknown metrics failed: %v", err)
	}
	if snap.Memory.Status != MetricStatusUnknown || snap.Memory.AvailableMB != nil || snap.Memory.TotalMB != nil || !strings.Contains(snap.Memory.Error, "ram read error") {
		t.Fatalf("expected unknown memory without numbers, got %+v", snap.Memory)
	}
	if snap.CPU.Status != MetricStatusUnknown || snap.CPU.Percent != nil || snap.CPU.SampleMs != nil || !strings.Contains(snap.CPU.Error, "cpu counter error") {
		t.Fatalf("expected unknown CPU without numbers, got %+v", snap.CPU)
	}
	rawJSON, _ := json.Marshal(snap)
	if strings.Contains(string(rawJSON), `"availableMB"`) || strings.Contains(string(rawJSON), `"totalMB"`) || strings.Contains(string(rawJSON), `"percent"`) {
		t.Fatalf("unknown metrics JSON leaked numeric fields: %s", string(rawJSON))
	}

	// Corrupt cli-settings.json reports SlotsStatus="unknown".
	settingsPath := filepath.Join(stateDir, CLISettingsFileName)
	if err := os.WriteFile(settingsPath, []byte("{corrupt"), 0o600); err != nil {
		t.Fatalf("write corrupt settings: %v", err)
	}
	snap, err = client.Resources(ctx, IPCResourcesParams{})
	if err != nil {
		t.Fatalf("Resources with corrupt settings failed: %v", err)
	}
	if snap.SlotsStatus != MetricStatusUnknown || snap.SlotsError == "" {
		t.Fatalf("expected SlotsStatus=unknown on corrupt settings, got %+v", snap)
	}

	// Stopped host returns ErrHostNotRunning without auto-starting.
	deadPipe, deadMutex := uniqueIPCNames(t)
	deadClient := testClient(t, deadPipe, deadMutex, sessionsDir)
	if _, err := deadClient.Resources(ctx, IPCResourcesParams{}); !errors.Is(err, ErrHostNotRunning) {
		t.Fatalf("Resources on stopped host err = %v, want ErrHostNotRunning", err)
	}
}
