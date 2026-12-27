package main

import (
	"sync"
	"testing"
	"time"
)

func TestSessionGCStartAndIdleReturn(t *testing.T) {
	var mu sync.Mutex
	var targets []int
	reclaimed := make(chan struct{}, 2)

	g := newSessionGC(30*time.Millisecond, func(p int) int {
		mu.Lock()
		targets = append(targets, p)
		mu.Unlock()
		return p
	}, func() {
		reclaimed <- struct{}{}
	})
	defer g.stop()

	select {
	case <-reclaimed:
	case <-time.After(time.Second):
		t.Fatal("timed out waiting for idle GC reclaim")
	}

	mu.Lock()
	defer mu.Unlock()
	if len(targets) != 2 || targets[0] != sessionGCPercent || targets[1] != savingGCPercent {
		t.Fatalf("targets = %v, want [%d %d]", targets, sessionGCPercent, savingGCPercent)
	}
}

func TestSessionGCActivityResetsIdleTimer(t *testing.T) {
	var mu sync.Mutex
	var targets []int
	reclaimed := make(chan struct{}, 4)

	g := newSessionGC(60*time.Millisecond, func(p int) int {
		mu.Lock()
		targets = append(targets, p)
		mu.Unlock()
		return p
	}, func() {
		reclaimed <- struct{}{}
	})
	defer g.stop()

	for i := 0; i < 4; i++ {
		time.Sleep(25 * time.Millisecond)
		g.noteActivity()
	}

	select {
	case <-reclaimed:
		t.Fatal("idle reclaim fired while session was active")
	default:
	}

	select {
	case <-reclaimed:
	case <-time.After(time.Second):
		t.Fatal("timed out waiting for idle reclaim after activity stopped")
	}

	mu.Lock()
	defer mu.Unlock()
	if len(targets) != 2 || targets[0] != sessionGCPercent || targets[1] != savingGCPercent {
		t.Fatalf("targets = %v, want [%d %d]", targets, sessionGCPercent, savingGCPercent)
	}
}

func TestSessionGCWakeFromIdle(t *testing.T) {
	var mu sync.Mutex
	var targets []int
	reclaimed := make(chan struct{}, 4)

	g := newSessionGC(25*time.Millisecond, func(p int) int {
		mu.Lock()
		targets = append(targets, p)
		mu.Unlock()
		return p
	}, func() {
		reclaimed <- struct{}{}
	})
	defer g.stop()

	select {
	case <-reclaimed:
	case <-time.After(time.Second):
		t.Fatal("first idle reclaim did not fire")
	}

	g.noteActivity()

	select {
	case <-reclaimed:
	case <-time.After(time.Second):
		t.Fatal("second idle reclaim did not fire")
	}

	mu.Lock()
	defer mu.Unlock()
	want := []int{sessionGCPercent, savingGCPercent, sessionGCPercent, savingGCPercent}
	if len(targets) != len(want) {
		t.Fatalf("targets = %v, want %v", targets, want)
	}
	for i := range want {
		if targets[i] != want[i] {
			t.Fatalf("targets = %v, want %v", targets, want)
		}
	}
}

func TestSessionGCStopCancelsIdleTimer(t *testing.T) {
	var mu sync.Mutex
	var targets []int
	reclaimed := make(chan struct{}, 2)

	g := newSessionGC(40*time.Millisecond, func(p int) int {
		mu.Lock()
		targets = append(targets, p)
		mu.Unlock()
		return p
	}, func() {
		reclaimed <- struct{}{}
	})
	g.stop()
	g.noteActivity() // must be ignored after stop
	g.stop()         // idempotent

	time.Sleep(80 * time.Millisecond)
	select {
	case <-reclaimed:
		t.Fatal("reclaim fired after stop")
	default:
	}

	mu.Lock()
	defer mu.Unlock()
	if len(targets) != 2 || targets[0] != sessionGCPercent || targets[1] != savingGCPercent {
		t.Fatalf("targets = %v, want [%d %d]", targets, sessionGCPercent, savingGCPercent)
	}
}

func TestSessionGCNilSafe(t *testing.T) {
	var g *sessionGC
	g.noteActivity()
	g.stop()
}

func TestSessionGCConcurrentActivity(t *testing.T) {
	g := newSessionGC(20*time.Millisecond, func(p int) int { return p }, func() {})
	var wg sync.WaitGroup
	for i := 0; i < 8; i++ {
		wg.Add(1)
		go func() {
			defer wg.Done()
			for j := 0; j < 20; j++ {
				g.noteActivity()
			}
		}()
	}
	wg.Wait()
	g.stop()
}
