package statedir

import (
	"path/filepath"
	"testing"
	"time"
)

// A waiter on a lock held for a few ms takes it within a few ms of the release,
// not after a fixed 25 ms sleep (FILEDO-1692).
func TestContendedLockIsTakenAfterShortRelease(t *testing.T) {
	path := filepath.Join(t.TempDir(), "s.json")
	first, err := Lock(path, time.Second)
	if err != nil {
		t.Fatal(err)
	}
	released := make(chan time.Time, 1)
	go func() {
		time.Sleep(3 * time.Millisecond)
		released <- time.Now()
		first()
	}()
	second, err := Lock(path, 2*time.Second)
	taken := time.Now()
	if err != nil {
		t.Fatal(err)
	}
	defer second()
	rel := <-released
	if delay := taken.Sub(rel); delay > 10*time.Millisecond {
		t.Fatalf("contended lock taken %v after its release, want within a few ms", delay)
	} else {
		t.Logf("contended lock taken %v after its release", delay)
	}
}

// The back-off sleeps 1, 2, 4, 8, 16 ms and then 25 ms, and never longer.
func TestLockWaitSchedule(t *testing.T) {
	want := []time.Duration{1, 2, 4, 8, 16, 25, 25}
	for i, w := range want {
		if got := lockWait(i); got != w*time.Millisecond {
			t.Errorf("lockWait(%d) = %v, want %v", i, got, w*time.Millisecond)
		}
	}
}
