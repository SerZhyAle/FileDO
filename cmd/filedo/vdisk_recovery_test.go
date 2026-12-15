package main

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"filedo/fdsec"
	"filedo/vdisk"
)

func TestVD_RecoverySidecarRoundTrip(t *testing.T) {
	_ = vdTestEnv(t)
	const id = "11111111-2222-4333-8444-555555555555"
	want := vdSnapRecovery{
		Kind:     vdRecoveryKindUncleanRO,
		State:    vdRecoveryStateMountedRO,
		Check:    vdRecoveryCheckProblems,
		At:       vdStamp(time.Date(2026, 12, 12, 1, 2, 3, 0, time.UTC)),
		Attempts: 2,
		Reason:   "chkdsk found problems",
	}
	if err := vdWriteRecovery(id, want); err != nil {
		t.Fatalf("vdWriteRecovery: %v", err)
	}
	got, ok := vdReadRecovery(id)
	if !ok || got == nil {
		t.Fatal("vdReadRecovery returned not ok")
	}
	if got.Kind != want.Kind || got.State != want.State || got.Check != want.Check || got.Attempts != want.Attempts || got.Reason != want.Reason {
		t.Fatalf("round-trip mismatch: got %+v, want %+v", got, want)
	}
	vdClearRecovery(id)
	if _, ok := vdReadRecovery(id); ok {
		t.Fatal("vdReadRecovery still ok after vdClearRecovery")
	}
}

func TestVD_RecoveryFilterStale(t *testing.T) {
	cleanTrue := true
	cleanFalse := false

	uncleanRec := &vdSnapRecovery{Kind: vdRecoveryKindUncleanRO, State: vdRecoveryStateMountedRO}
	if got := vdFilterRecovery(&vdSnapContainer{Clean: &cleanTrue}, uncleanRec); got != nil {
		t.Errorf("unclean_ro should be filtered when container is clean: %+v", got)
	}
	if got := vdFilterRecovery(&vdSnapContainer{Clean: &cleanFalse}, uncleanRec); got == nil {
		t.Error("unclean_ro should be kept while container is unclean")
	}

	remountRecovered := &vdSnapRecovery{Kind: vdRecoveryKindRemount, State: vdRecoveryStateRecovered}
	if got := vdFilterRecovery(&vdSnapContainer{Mount: nil}, remountRecovered); got != nil {
		t.Errorf("remount recovered should be filtered when unmounted: %+v", got)
	}
	if got := vdFilterRecovery(&vdSnapContainer{Mount: &vdSnapMount{ServerAlive: true}}, remountRecovered); got == nil {
		t.Error("remount recovered should be kept while alive")
	}

	remountRetrying := &vdSnapRecovery{Kind: vdRecoveryKindRemount, State: vdRecoveryStateRetrying}
	if got := vdFilterRecovery(&vdSnapContainer{Mount: &vdSnapMount{ServerAlive: true}}, remountRetrying); got != nil {
		t.Errorf("remount retrying should be filtered when server alive: %+v", got)
	}

	reconnRetrying := &vdSnapRecovery{Kind: vdRecoveryKindReconnect, State: vdRecoveryStateRetrying}
	if got := vdFilterRecovery(&vdSnapContainer{File: "ok"}, reconnRetrying); got != nil {
		t.Errorf("reconnect retrying should be filtered once file is ok: %+v", got)
	}
	reconnRecovered := &vdSnapRecovery{Kind: vdRecoveryKindReconnect, State: vdRecoveryStateRecovered}
	if got := vdFilterRecovery(&vdSnapContainer{File: "missing"}, reconnRecovered); got != nil {
		t.Errorf("reconnect recovered should be filtered when file is missing again: %+v", got)
	}
}

func TestVD_KeepWithRO(t *testing.T) {
	got := vdKeepWithRO([]string{"work", "as", "M:"})
	if len(got) != 4 || got[3] != "ro" {
		t.Fatalf("vdKeepWithRO appended = %v", got)
	}
	got2 := vdKeepWithRO([]string{"work", "RO"})
	if len(got2) != 2 {
		t.Fatalf("vdKeepWithRO duplicated ro = %v", got2)
	}
}

func TestVD_KeepMountUnclean_ReadOnlyOnly(t *testing.T) {
	var events []vdSnapRecovery
	var mountedArgs []string
	cleared := false
	err := vdKeepMountUnclean(
		`C:\work.fdd`,
		[]string{`C:\work.fdd`, "as", "W:"},
		1,
		func() time.Time { return time.Date(2026, 12, 12, 2, 0, 0, 0, time.UTC) },
		func() error { cleared = true; return nil },
		func(string) error { return fmt.Errorf("%w: volume has errors", vdisk.ErrDamaged) },
		func(args []string) error { mountedArgs = append([]string(nil), args...); return nil },
		func(rec vdSnapRecovery) { events = append(events, rec) },
	)
	if err != nil {
		t.Fatalf("vdKeepMountUnclean: %v", err)
	}
	if !cleared {
		t.Error("stale mount was not cleared before scan")
	}
	if len(mountedArgs) == 0 || mountedArgs[len(mountedArgs)-1] != "ro" {
		t.Errorf("unclean mount did not force ro: %v", mountedArgs)
	}
	if len(events) != 2 || events[0].State != vdRecoveryStateRetrying || events[1].State != vdRecoveryStateMountedRO || events[1].Check != vdRecoveryCheckProblems {
		t.Fatalf("unexpected recovery events: %+v", events)
	}
}

func TestVD_KeepLoop_RecordsRemountAndReconnect(t *testing.T) {
	s := &keepSim{}
	env := s.env()
	resolves := 0
	env.resolve = func() error {
		resolves++
		if resolves < 2 {
			return keepNotThere()
		}
		return nil
	}
	var records []vdSnapRecovery
	env.record = func(r vdSnapRecovery) { records = append(records, r) }
	s.onWait = func(s *keepSim, n int) bool {
		if n == 2 {
			s.alive = false
		}
		return n < 12
	}
	if err := vdKeepLoop(env); err != nil {
		t.Fatalf("vdKeepLoop: %v", err)
	}
	sawReconnRetry, sawReconnOK, sawRemountRetry, sawRemountOK := false, false, false, false
	for _, r := range records {
		switch {
		case r.Kind == vdRecoveryKindReconnect && r.State == vdRecoveryStateRetrying:
			sawReconnRetry = true
		case r.Kind == vdRecoveryKindReconnect && r.State == vdRecoveryStateRecovered:
			sawReconnOK = true
		case r.Kind == vdRecoveryKindRemount && r.State == vdRecoveryStateRetrying:
			sawRemountRetry = true
		case r.Kind == vdRecoveryKindRemount && r.State == vdRecoveryStateRecovered:
			sawRemountOK = true
		}
	}
	if !sawReconnRetry || !sawReconnOK || !sawRemountRetry || !sawRemountOK {
		t.Fatalf("missing expected recovery transitions: reconn=(%v,%v) remount=(%v,%v) records=%+v",
			sawReconnRetry, sawReconnOK, sawRemountRetry, sawRemountOK, records)
	}
}

func TestVD_StatusJSON_IncludesRecoveryAndResetsPartCache(t *testing.T) {
	dir := vdTestEnv(t)
	p := filepath.Join(dir, "unclean.fdd")
	vdTestContainer(t, p, 1<<20, vdisk.ProfilePlain, "")
	// The record below is about a container that was not closed cleanly; the
	// snapshot drops it for a clean one, so this one is left unclean.
	c, err := vdisk.Open(context.Background(), p, fdsec.Credential{}, vdisk.OpenWrite)
	if err != nil {
		t.Fatal(err)
	}
	if err := c.Abandon(); err != nil {
		t.Fatal(err)
	}
	info, err := vdisk.Inspect(p)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := vdTestRun(t, false, "add", p, "as", "unclean"); err != nil {
		t.Fatal(err)
	}
	if err := vdWriteRecovery(info.ContainerID, vdSnapRecovery{
		Kind:     vdRecoveryKindUncleanRO,
		State:    vdRecoveryStateMountedRO,
		Check:    vdRecoveryCheckProblems,
		At:       vdStamp(time.Now()),
		Attempts: 1,
	}); err != nil {
		t.Fatal(err)
	}
	oldPartFn := vdSnapPartFn
	oldTasks := vdSnapshotTasks
	oldTransport := vdSnapshotTransport
	oldShare := vdShareProbe
	defer func() {
		vdSnapPartFn = oldPartFn
		vdSnapshotTasks = oldTasks
		vdSnapshotTransport = oldTransport
		vdShareProbe = oldShare
	}()
	vdSnapshotTasks = func() map[string]bool { return map[string]bool{} }
	vdSnapshotTransport = func() vdSnapTransport { return vdSnapTransport{Ready: true, InitiatorService: "running"} }
	vdShareProbe = func(time.Duration) vdShareLiveResult { return vdShareLiveResult{Err: errors.New("unavailable")} }

	out, err := vdTestRun(t, false, "status", "json")
	if err != nil {
		t.Fatal(err)
	}
	var snap struct {
		Disks []struct {
			Name     string          `json:"name"`
			Recovery *vdSnapRecovery `json:"recovery"`
		} `json:"disks"`
	}
	if err := json.Unmarshal([]byte(out), &snap); err != nil {
		t.Fatal(err)
	}
	if len(snap.Disks) != 1 || snap.Disks[0].Recovery == nil || snap.Disks[0].Recovery.Kind != vdRecoveryKindUncleanRO {
		t.Fatalf("expected recovery object in snapshot, got: %s", out)
	}
	vdSnapDisksMu.Lock()
	vdSnapDisksReady = true
	vdSnapDisksMu.Unlock()
	vdSnapDisksReset()
	vdSnapDisksMu.Lock()
	readyAfter := vdSnapDisksReady
	vdSnapDisksMu.Unlock()
	if readyAfter {
		t.Error("vdSnapDisksReset did not reset vdSnapDisksReady")
	}
	if !strings.Contains(out, `"recovery"`) {
		t.Error("snapshot output missing recovery key")
	}
}
