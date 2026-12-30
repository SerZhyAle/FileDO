//go:build windows

package gateway

import (
	"context"
	"math"
	"reflect"
	"runtime/debug"
	"sync/atomic"
	"testing"
	"time"
)

func TestSampleProcessMemoryLive(t *testing.T) {
	sample, err := SampleProcessMemory()
	if err != nil {
		t.Fatalf("SampleProcessMemory failed: %v", err)
	}
	if sample.PrivateBytes == 0 || sample.WorkingSetBytes == 0 {
		t.Fatalf("expected non-zero Win32 memory counters, got %+v", sample)
	}
	if sample.HeapAllocBytes == 0 || sample.HeapSysBytes == 0 {
		t.Fatalf("expected non-zero Go heap counters, got %+v", sample)
	}
	if sample.EffectiveBytes() != sample.PrivateBytes {
		t.Fatalf("expected EffectiveBytes()==PrivateBytes (%d), got %d", sample.PrivateBytes, sample.EffectiveBytes())
	}
}

func TestBudgetPressureAndDeterministicTrimmers(t *testing.T) {
	var used uint64
	bc := NewBudgetController(BudgetOptions{
		BudgetMB: 100,
		Sampler: func() (MemorySample, error) {
			return MemorySample{
				PrivateBytes:    used,
				WorkingSetBytes: used,
				HeapAllocBytes:  used / 2,
			}, nil
		},
	})
	defer bc.Close()

	var order []string
	var levels []PressureLevel
	bc.RegisterTrimmer("low-first", 20, func(level PressureLevel) (int, error) {
		order = append(order, "low-first")
		levels = append(levels, level)
		return 3, nil
	})
	bc.RegisterTrimmer("high-first", 10, func(level PressureLevel) (int, error) {
		order = append(order, "high-first")
		levels = append(levels, level)
		return 5, nil
	})
	unregisterMid := bc.RegisterTrimmer("high-second", 10, func(level PressureLevel) (int, error) {
		order = append(order, "high-second")
		levels = append(levels, level)
		return 2, nil
	})

	// Normal (<75%): zero trim calls.
	used = 50 * bytesPerMiB
	snap, err := bc.Evaluate()
	if err != nil {
		t.Fatalf("Evaluate(normal) failed: %v", err)
	}
	if snap.PressureLevel != PressureNormal || snap.TrimCount != 0 || len(order) != 0 {
		t.Fatalf("unexpected normal state: snap=%+v order=%v", snap, order)
	}

	// Elevated (>=75%, <90%): deterministic order (priority asc, seq asc).
	used = 80 * bytesPerMiB
	snap, err = bc.Evaluate()
	if err != nil {
		t.Fatalf("Evaluate(elevated) failed: %v", err)
	}
	wantOrder := []string{"high-first", "high-second", "low-first"}
	if !reflect.DeepEqual(order, wantOrder) {
		t.Fatalf("order=%v, want %v", order, wantOrder)
	}
	if snap.PressureLevel != PressureElevated || snap.TrimCount != 1 || snap.ElevatedCount != 1 || snap.TotalEvicted != 10 {
		t.Fatalf("unexpected elevated snapshot: %+v", snap)
	}

	// Unregister removes callback; pressure (>=90%) triggers remaining trimmers.
	unregisterMid()
	order = nil
	levels = nil
	used = 95 * bytesPerMiB
	snap, err = bc.Evaluate()
	if err != nil {
		t.Fatalf("Evaluate(pressure) failed: %v", err)
	}
	wantOrder2 := []string{"high-first", "low-first"}
	if !reflect.DeepEqual(order, wantOrder2) {
		t.Fatalf("order after unregister=%v, want %v", order, wantOrder2)
	}
	if levels[0] != PressureHigh || levels[1] != PressureHigh {
		t.Fatalf("expected PressureHigh levels, got %v", levels)
	}
	if snap.PressureLevel != PressureHigh || snap.TrimCount != 2 || snap.PressureCount != 1 || snap.TotalEvicted != 18 {
		t.Fatalf("unexpected pressure snapshot: %+v", snap)
	}

	// Back to normal: TrimCount does not advance.
	order = nil
	used = 20 * bytesPerMiB
	snap, err = bc.Evaluate()
	if err != nil {
		t.Fatalf("Evaluate(recovery) failed: %v", err)
	}
	if snap.PressureLevel != PressureNormal || snap.TrimCount != 2 || len(order) != 0 {
		t.Fatalf("unexpected recovery snapshot: %+v order=%v", snap, order)
	}
}

func TestBudgetMemoryLimitIntegrationAndRestore(t *testing.T) {
	// Mock setter verification.
	var calls []int64
	current := int64(999999)
	bc := NewBudgetController(BudgetOptions{
		BudgetMB:         200,
		LimitRatio:       0.80,
		ApplyMemoryLimit: true,
		SetMemoryLimit: func(limit int64) int64 {
			calls = append(calls, limit)
			prev := current
			current = limit
			return prev
		},
	})
	wantLimit := int64(160 * bytesPerMiB)
	if len(calls) != 1 || calls[0] != wantLimit {
		t.Fatalf("expected initial SetMemoryLimit(%d), got %v", wantLimit, calls)
	}
	if bc.Snapshot().MemoryLimitBytes != wantLimit {
		t.Fatalf("expected snapshot MemoryLimitBytes=%d, got %d", wantLimit, bc.Snapshot().MemoryLimitBytes)
	}
	bc.Close()
	bc.Close() // idempotent
	if len(calls) != 2 || calls[1] != 999999 {
		t.Fatalf("expected single restore to 999999, got %v", calls)
	}

	// Real debug.SetMemoryLimit round-trip and restore.
	orig := debug.SetMemoryLimit(-1)
	defer debug.SetMemoryLimit(orig)
	realBC := NewBudgetController(BudgetOptions{
		BudgetMB:         128,
		ApplyMemoryLimit: true,
	})
	got := debug.SetMemoryLimit(-1)
	if got == orig || got <= 0 || got == math.MaxInt64 {
		t.Fatalf("expected real debug.SetMemoryLimit to change from %d, got %d", orig, got)
	}
	realBC.Close()
	if restored := debug.SetMemoryLimit(-1); restored != orig {
		t.Fatalf("expected debug.SetMemoryLimit restored to %d, got %d", orig, restored)
	}
}

func TestBudgetStartAndCancel(t *testing.T) {
	var ticks atomic.Int32
	bc := NewBudgetController(BudgetOptions{
		BudgetMB: 128,
		Sampler: func() (MemorySample, error) {
			ticks.Add(1)
			return MemorySample{PrivateBytes: 10 * bytesPerMiB}, nil
		},
	})
	ctx, cancel := context.WithCancel(context.Background())
	done := bc.Start(ctx, 10*time.Millisecond)
	deadline := time.Now().Add(2 * time.Second)
	for ticks.Load() < 2 && time.Now().Before(deadline) {
		time.Sleep(5 * time.Millisecond)
	}
	cancel()
	select {
	case <-done:
	case <-time.After(2 * time.Second):
		t.Fatal("BudgetController.Start loop did not stop after cancel")
	}
	if ticks.Load() < 2 {
		t.Fatalf("expected >= 2 periodic evaluations, got %d", ticks.Load())
	}
}
