//go:build windows

package main

import (
	"context"
	"errors"
	"path/filepath"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"
)

func TestAcquireEditTurns_SerializesSameFileAndNormalizesCase(t *testing.T) {
	dir := t.TempDir()
	pathA := filepath.Join(dir, "Shared.txt")
	pathB := filepath.Join(dir, "shared.TXT")

	if editTurnKey(pathA) != editTurnKey(pathB) {
		t.Fatalf("expected identical turn keys for different casing: %q vs %q", editTurnKey(pathA), editTurnKey(pathB))
	}

	const workers = 6
	var active atomic.Int32
	var maxActive atomic.Int32
	var total atomic.Int32
	var wg sync.WaitGroup
	errs := make(chan error, workers)

	for i := range workers {
		wg.Add(1)
		p := pathA
		if i%2 == 1 {
			p = pathB
		}
		go func(target string) {
			defer wg.Done()
			rel, err := acquireEditTurns(context.Background(), []string{target})
			if err != nil {
				errs <- err
				return
			}
			defer rel()
			cur := active.Add(1)
			for {
				prev := maxActive.Load()
				if cur <= prev || maxActive.CompareAndSwap(prev, cur) {
					break
				}
			}
			time.Sleep(5 * time.Millisecond)
			total.Add(1)
			active.Add(-1)
		}(p)
	}
	wg.Wait()
	close(errs)

	for err := range errs {
		t.Fatalf("acquireEditTurns failed: %v", err)
	}
	if got := maxActive.Load(); got != 1 {
		t.Fatalf("max concurrent holders = %d, want 1", got)
	}
	if got := total.Load(); got != workers {
		t.Fatalf("completed turns = %d, want %d", got, workers)
	}
}

func TestAcquireEditTurns_OppositeOrderDoesNotDeadlock(t *testing.T) {
	dir := t.TempDir()
	a := filepath.Join(dir, "a.txt")
	b := filepath.Join(dir, "b.txt")

	const rounds = 20
	var wg sync.WaitGroup
	errs := make(chan error, 2)

	run := func(order []string) {
		defer wg.Done()
		for range rounds {
			rel, err := acquireEditTurns(context.Background(), order)
			if err != nil {
				errs <- err
				return
			}
			time.Sleep(time.Millisecond)
			rel()
		}
	}

	wg.Add(2)
	go run([]string{a, b})
	go run([]string{b, a})
	wg.Wait()
	close(errs)

	for err := range errs {
		t.Fatalf("opposite-order lock failed: %v", err)
	}
}

func TestAcquireEditTurns_TimeoutAndCancel(t *testing.T) {
	dir := t.TempDir()
	target := filepath.Join(dir, "busy.txt")

	rel, err := acquireEditTurns(context.Background(), []string{target})
	if err != nil {
		t.Fatal(err)
	}
	defer rel()

	prevWait := editTurnWaitOverride
	editTurnWaitOverride = 120 * time.Millisecond
	t.Cleanup(func() { editTurnWaitOverride = prevWait })

	_, err = acquireEditTurns(context.Background(), []string{target})
	if err == nil {
		t.Fatal("expected timeout error while another holder owns the turn")
	}
	if failureExitCode(err) != 12 || jsonRefusalReason(err) != reasonFileInUse {
		t.Fatalf("expected exit 12 %s, got code=%d reason=%q err=%v", reasonFileInUse, failureExitCode(err), jsonRefusalReason(err), err)
	}

	ctx, cancel := context.WithTimeout(context.Background(), 40*time.Millisecond)
	defer cancel()
	editTurnWaitOverride = 5 * time.Second
	_, err = acquireEditTurns(ctx, []string{target})
	if !errors.Is(err, errRunStopped) {
		t.Fatalf("expected errRunStopped on cancelled context, got %v", err)
	}
	if !strings.Contains(editTurnMutexName(editTurnKey(target)), editTurnMutexPrefix) {
		t.Fatalf("unexpected mutex name prefix")
	}
}
