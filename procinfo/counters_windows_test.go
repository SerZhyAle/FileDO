//go:build windows

package procinfo

import (
	"context"
	"os"
	"testing"
)

func TestCounters_Self(t *testing.T) {
	all, err := Counters(context.Background())
	if err != nil {
		t.Fatal(err)
	}
	for _, c := range all {
		if c.PID != uint32(os.Getpid()) {
			continue
		}
		if c.CreatedUnixNano == 0 || c.WorkingSetBytes == 0 || c.PrivateBytes == 0 || c.HandleCount == 0 || c.ThreadCount == 0 {
			t.Fatalf("own counters incomplete: %+v", c)
		}
		return
	}
	t.Fatal("own process is not in the list")
}
