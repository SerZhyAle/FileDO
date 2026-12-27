//go:build windows

package callstat

import (
	"runtime"
	"testing"
	"time"
)

// A call that ends before the sample delay starts no sampling goroutine (FILEDO-1683).
func TestSamplerShortCallStartsNoGoroutine(t *testing.T) {
	before := runtime.NumGoroutine()
	s := StartSampler()
	hot, samples := s.Stop()
	if samples != 0 || len(hot) != 0 {
		t.Errorf("a call shorter than the sample delay sampled: %d samples, %d places", samples, len(hot))
	}
	if after := runtime.NumGoroutine(); after > before {
		t.Errorf("goroutines went from %d to %d for a call shorter than the sample delay", before, after)
	}
}

// A second Stop returns whether or not the sampler ever started (FILEDO-1727).
func TestSamplerStopTwice(t *testing.T) {
	for _, c := range []struct {
		name, sample string
		run          time.Duration
	}{
		{"never started", "60000", 0},
		{"started", "1", 50 * time.Millisecond},
	} {
		t.Run(c.name, func(t *testing.T) {
			t.Setenv(EnvSample, c.sample)
			s := StartSampler()
			time.Sleep(c.run)
			done := make(chan struct{})
			go func() {
				s.Stop()
				s.Stop()
				close(done)
			}()
			select {
			case <-done:
			case <-time.After(2 * time.Second):
				t.Fatal("the second Stop did not return")
			}
		})
	}
}

// Stop waits for a sampler that the timer already started, and the sample delay still applies.
func TestSamplerStopWaitsForRunningSampler(t *testing.T) {
	t.Setenv(EnvSample, "1")
	s := StartSampler()
	time.Sleep(50 * time.Millisecond)
	_, samples := s.Stop()
	if samples == 0 {
		t.Errorf("no samples: Stop did not wait for the sampler that had started")
	}
}
