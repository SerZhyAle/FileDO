package hvguests

import (
	"context"
	"encoding/json"
	"os"
	"slices"
	"testing"
	"time"
)

// TestLiveGuests compares the direct reader with the script on this computer's
// own guests and gives the time of both. It only reads. It needs an account that
// may manage Hyper-V and FILEDO_HYPERV_LIVE=1.
func TestLiveGuests(t *testing.T) {
	if os.Getenv("FILEDO_HYPERV_LIVE") != "1" {
		t.Skip("FILEDO_HYPERV_LIVE is not set")
	}
	timed := func(what string, n int, read func(context.Context) ([]Guest, error)) ([]Guest, time.Duration) {
		var last []Guest
		var took []time.Duration
		for range n {
			start := time.Now()
			guests, err := read(context.Background())
			if err != nil {
				t.Fatalf("%s: %v", what, err)
			}
			last, took = guests, append(took, time.Since(start))
		}
		first := took[0]
		slices.Sort(took)
		t.Logf("%s: %d reads, first %v, median %v, max %v", what, n, first, took[n/2], took[n-1])
		return last, took[n/2]
	}
	want, _ := timed("script", 3, readScript)
	got, median := timed("direct", 21, readDirect)
	if median >= 300*time.Millisecond {
		t.Errorf("direct median %v, want under 300ms", median)
	}
	if len(got) != len(want) {
		t.Fatalf("direct %d guests, script %d", len(got), len(want))
	}
	for i, w := range want {
		g := got[i]
		t.Logf("%s: uptime %d, script %d; memory %d, script %d; %d addresses, %d disks", g.State,
			g.UptimeSeconds, w.UptimeSeconds, g.MemoryBytes, w.MemoryBytes, len(g.Addresses), len(g.Disks))
		// The uptime and the dynamic memory of a running guest move between the reads.
		if up := g.UptimeSeconds - w.UptimeSeconds; up < 0 || up > 60 || (g.UptimeSeconds == 0) != (w.UptimeSeconds == 0) {
			t.Errorf("uptime %d, script %d", g.UptimeSeconds, w.UptimeSeconds)
		}
		if (g.MemoryBytes == 0) != (w.MemoryBytes == 0) {
			t.Errorf("memory %d, script %d", g.MemoryBytes, w.MemoryBytes)
		}
		g.UptimeSeconds, g.MemoryBytes = w.UptimeSeconds, w.MemoryBytes
		a, _ := json.Marshal(g)
		b, _ := json.Marshal(w)
		if string(a) != string(b) {
			t.Errorf("direct %s\nscript %s", a, b)
		}
	}
}
