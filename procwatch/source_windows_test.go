//go:build windows

package procwatch

import (
	"context"
	"os"
	"testing"
	"time"
)

func TestSystem_WatchSelf(t *testing.T) {
	cfg := Config{PID: uint32(os.Getpid()), Tree: true, Interval: MinInterval, Duration: 2 * MinInterval}
	ctx, cancel := context.WithTimeout(context.Background(), 3*time.Second)
	defer cancel()
	res, err := Run(ctx, System{}, cfg)
	if err != nil {
		t.Fatal(err)
	}
	if res.Verdict != Held || res.Samples < 2 || !res.Summary.PrivateBytes.Available || *res.Summary.PrivateBytes.Peak == 0 {
		t.Fatalf("result %+v", res)
	}
}
