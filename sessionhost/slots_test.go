package sessionhost

import (
	"context"
	"errors"
	"strings"
	"sync"
	"testing"
	"time"
)

func TestSlotManager_SimultaneousLastSlotRace(t *testing.T) {
	mgr, err := NewSlotManager(map[string]int{"all": 1}, 30*time.Second)
	if err != nil {
		t.Fatalf("NewSlotManager failed: %v", err)
	}

	started := time.Date(2026, 12, 29, 7, 0, 0, 0, time.UTC)
	holders := []SlotHolder{
		{SessionID: "sess-winner-a", Profile: "worker", Title: "job-a", StartedAt: started},
		{SessionID: "sess-winner-b", Profile: "worker", Title: "job-b", StartedAt: started},
	}

	ready := make(chan struct{})
	var wg sync.WaitGroup
	errs := make([]error, len(holders))
	for i, h := range holders {
		wg.Add(1)
		go func(idx int, holder SlotHolder) {
			defer wg.Done()
			<-ready
			errs[idx] = mgr.Acquire(context.Background(), holder, []string{"all"}, 0)
		}(i, h)
	}
	close(ready)
	wg.Wait()

	var winnerIdx = -1
	var loserErr error
	for i, err := range errs {
		if err == nil {
			if winnerIdx >= 0 {
				t.Fatalf("expected exactly 1 winner, got both %d and %d", winnerIdx, i)
			}
			winnerIdx = i
		} else {
			loserErr = err
		}
	}
	if winnerIdx < 0 {
		t.Fatalf("expected 1 winner, got errors: %v", errs)
	}
	winner := holders[winnerIdx]
	sfe, ok := IsSlotFull(loserErr)
	if !ok {
		t.Fatalf("expected *SlotFullError for loser, got %T: %v", loserErr, loserErr)
	}
	if len(sfe.FullSlots) != 1 {
		t.Fatalf("expected 1 full slot detail, got %+v", sfe.FullSlots)
	}
	detail := sfe.FullSlots[0]
	if detail.Name != "all" || detail.Limit != 1 || detail.Used != 1 {
		t.Fatalf("unexpected full slot detail: %+v", detail)
	}
	if len(detail.Holders) != 1 || detail.Holders[0].SessionID != winner.SessionID ||
		detail.Holders[0].Profile != winner.Profile || detail.Holders[0].Title != winner.Title ||
		!detail.Holders[0].StartedAt.Equal(winner.StartedAt) {
		t.Fatalf("holder mismatch: got %+v, want %+v", detail.Holders, winner)
	}
	msg := sfe.Error()
	if !strings.Contains(msg, winner.SessionID) || !strings.Contains(msg, "1/1") {
		t.Fatalf("SlotFullError.Error() missing winner or capacity: %q", msg)
	}
}

func TestSlotManager_MultiSlotAtomicRollback(t *testing.T) {
	mgr, err := NewSlotManager(map[string]int{"all": 2, "build": 1}, 10*time.Second)
	if err != nil {
		t.Fatalf("NewSlotManager failed: %v", err)
	}

	if err := mgr.Acquire(context.Background(), SlotHolder{SessionID: "sess-1", Profile: "builder", Title: "first"}, []string{"build"}, 0); err != nil {
		t.Fatalf("first acquire failed: %v", err)
	}

	err = mgr.Acquire(context.Background(), SlotHolder{SessionID: "sess-2", Profile: "builder", Title: "second"}, []string{"all", "BUILD"}, 0)
	sfe, ok := IsSlotFull(err)
	if !ok {
		t.Fatalf("expected *SlotFullError on partial conflict, got %v", err)
	}
	if len(sfe.FullSlots) != 1 || sfe.FullSlots[0].Name != "build" {
		t.Fatalf("expected only build slot full, got %+v", sfe.FullSlots)
	}
	if held := mgr.HeldSlots("sess-2"); len(held) != 0 {
		t.Fatalf("partial conflict leaked slots to sess-2: %v", held)
	}

	snap := mgr.Snapshot()
	if len(snap) != 2 {
		t.Fatalf("Snapshot len = %d, want 2", len(snap))
	}
	if snap[0].Name != "all" || snap[0].Used != 0 || snap[0].Free != 2 {
		t.Fatalf("slot 'all' should remain free after rollback, got %+v", snap[0])
	}
	if snap[1].Name != "build" || snap[1].Used != 1 || snap[1].Free != 0 {
		t.Fatalf("slot 'build' should remain held by sess-1, got %+v", snap[1])
	}
}

func TestSlotManager_BoundedWaitSucceedsOnRelease(t *testing.T) {
	mgr, err := NewSlotManager(map[string]int{"gpu": 1}, 5*time.Second)
	if err != nil {
		t.Fatalf("NewSlotManager failed: %v", err)
	}
	if err := mgr.Acquire(context.Background(), SlotHolder{SessionID: "sess-1", Profile: "a"}, []string{"gpu"}, 0); err != nil {
		t.Fatalf("initial acquire failed: %v", err)
	}

	done := make(chan error, 1)
	go func() {
		done <- mgr.Acquire(context.Background(), SlotHolder{SessionID: "sess-2", Profile: "b"}, []string{"gpu"}, 2*time.Second)
	}()

	time.Sleep(40 * time.Millisecond)
	if !mgr.Release("sess-1") {
		t.Fatalf("expected Release(sess-1) to return true")
	}

	select {
	case err := <-done:
		if err != nil {
			t.Fatalf("waiting acquire failed: %v", err)
		}
	case <-time.After(1500 * time.Millisecond):
		t.Fatalf("waiting acquire did not wake up after Release")
	}

	if held := mgr.HeldSlots("sess-2"); strings.Join(held, ",") != "gpu" {
		t.Fatalf("expected sess-2 to hold gpu, got %v", held)
	}
}

func TestSlotManager_BoundedWaitTimeoutAndClamp(t *testing.T) {
	mgr, err := NewSlotManager(map[string]int{"build": 1}, 60*time.Millisecond)
	if err != nil {
		t.Fatalf("NewSlotManager failed: %v", err)
	}
	if err := mgr.Acquire(context.Background(), SlotHolder{SessionID: "sess-hold", Profile: "ci", Title: "compile"}, []string{"build"}, 0); err != nil {
		t.Fatalf("initial acquire failed: %v", err)
	}

	start := time.Now()
	err = mgr.Acquire(context.Background(), SlotHolder{SessionID: "sess-wait"}, []string{"build"}, 5*time.Second)
	elapsed := time.Since(start)
	if elapsed > 1*time.Second {
		t.Fatalf("wait was not clamped to maxWait=60ms: elapsed=%v", elapsed)
	}
	sfe, ok := IsSlotFull(err)
	if !ok {
		t.Fatalf("expected *SlotFullError on timeout, got %v", err)
	}
	if !sfe.TimedOut {
		t.Fatalf("expected TimedOut=true, got %+v", sfe)
	}
	if !strings.Contains(sfe.Error(), "sess-hold") || !strings.Contains(sfe.Error(), "timed out") {
		t.Fatalf("unexpected timeout message: %q", sfe.Error())
	}
}

func TestSlotManager_WaitContextCancelled(t *testing.T) {
	mgr, err := NewSlotManager(map[string]int{"all": 1}, 5*time.Second)
	if err != nil {
		t.Fatalf("NewSlotManager failed: %v", err)
	}
	if err := mgr.Acquire(context.Background(), SlotHolder{SessionID: "sess-1"}, []string{"all"}, 0); err != nil {
		t.Fatalf("initial acquire failed: %v", err)
	}
	ctx, cancel := context.WithCancel(context.Background())
	go func() {
		time.Sleep(30 * time.Millisecond)
		cancel()
	}()
	err = mgr.Acquire(ctx, SlotHolder{SessionID: "sess-2"}, []string{"all"}, 5*time.Second)
	if !errors.Is(err, context.Canceled) {
		t.Fatalf("expected context.Canceled, got %v", err)
	}
}

func TestSlotManager_ReleaseIdempotentAndSnapshotCopy(t *testing.T) {
	mgr, err := NewSlotManager(map[string]int{"all": 2, "build": 1}, 5*time.Second)
	if err != nil {
		t.Fatalf("NewSlotManager failed: %v", err)
	}
	if mgr.Release("sess-unknown") {
		t.Fatalf("releasing unknown session must return false")
	}
	if err := mgr.Acquire(context.Background(), SlotHolder{SessionID: "sess-1", Profile: "p", Title: "t"}, []string{"all", "build"}, 0); err != nil {
		t.Fatalf("acquire failed: %v", err)
	}
	snap := mgr.Snapshot()
	snap[0].Holders[0].Title = "mutated"
	snap2 := mgr.Snapshot()
	if snap2[0].Holders[0].Title != "t" {
		t.Fatalf("Snapshot did not return a deep copy of holders")
	}
	if !mgr.Release("sess-1") {
		t.Fatalf("first Release(sess-1) must return true")
	}
	if mgr.Release("sess-1") {
		t.Fatalf("second Release(sess-1) must return false")
	}
	snap3 := mgr.Snapshot()
	for _, s := range snap3 {
		if s.Used != 0 || s.Free != s.Limit || len(s.Holders) != 0 {
			t.Fatalf("expected slot %q empty after release, got %+v", s.Name, s)
		}
	}
}

func TestSlotManager_ReconfigureWakesWaitersAndPrunesRemoved(t *testing.T) {
	mgr, err := NewSlotManager(map[string]int{"all": 1, "temp": 1}, 5*time.Second)
	if err != nil {
		t.Fatalf("NewSlotManager failed: %v", err)
	}
	if err := mgr.Acquire(context.Background(), SlotHolder{SessionID: "sess-1"}, []string{"all", "temp"}, 0); err != nil {
		t.Fatalf("initial acquire failed: %v", err)
	}
	done := make(chan error, 1)
	go func() {
		done <- mgr.Acquire(context.Background(), SlotHolder{SessionID: "sess-2"}, []string{"all"}, 2*time.Second)
	}()

	time.Sleep(30 * time.Millisecond)
	if err := mgr.Reconfigure(map[string]int{"all": 2}, 5*time.Second); err != nil {
		t.Fatalf("Reconfigure failed: %v", err)
	}
	select {
	case err := <-done:
		if err != nil {
			t.Fatalf("waiting acquire failed after Reconfigure limit increase: %v", err)
		}
	case <-time.After(1 * time.Second):
		t.Fatalf("Reconfigure did not wake waiter")
	}
	snap := mgr.Snapshot()
	if len(snap) != 1 || snap[0].Name != "all" || snap[0].Limit != 2 || snap[0].Used != 2 {
		t.Fatalf("unexpected Snapshot after Reconfigure: %+v", snap)
	}
	if !mgr.Release("sess-1") {
		t.Fatalf("Release(sess-1) failed")
	}
	if err := mgr.Acquire(context.Background(), SlotHolder{SessionID: "sess-3"}, []string{"temp"}, 0); err == nil {
		t.Fatalf("expected error acquiring removed slot 'temp'")
	}
}
