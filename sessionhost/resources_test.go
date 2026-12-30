//go:build windows

package sessionhost

import (
	"context"
	"encoding/json"
	"errors"
	"strings"
	"testing"
	"time"
)

func TestSampleMemory_Live(t *testing.T) {
	sample := SampleMemory()
	if sample.Status != MetricStatusOK {
		t.Fatalf("SampleMemory status = %q, error = %q", sample.Status, sample.Error)
	}
	if sample.TotalMB == nil || *sample.TotalMB == 0 {
		t.Fatalf("expected TotalMB > 0, got %+v", sample)
	}
	if sample.AvailableMB == nil || *sample.AvailableMB > *sample.TotalMB {
		t.Fatalf("expected AvailableMB <= TotalMB, got %+v", sample)
	}
	if sample.Error != "" {
		t.Fatalf("expected empty Error on ok sample, got %q", sample.Error)
	}
}

func TestSampleCPU_Live(t *testing.T) {
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	sample := SampleCPU(ctx, 50*time.Millisecond)
	if sample.Status != MetricStatusOK {
		t.Fatalf("SampleCPU status = %q, error = %q", sample.Status, sample.Error)
	}
	if sample.Percent == nil || *sample.Percent < 0 || *sample.Percent > 100 {
		t.Fatalf("expected Percent in [0,100], got %+v", sample)
	}
	if sample.SampleMs == nil || *sample.SampleMs <= 0 {
		t.Fatalf("expected SampleMs > 0, got %+v", sample)
	}
}

func TestSampleMemory_UnreadableReturnsUnknown(t *testing.T) {
	cases := []struct {
		name string
		fn   func() (uint64, uint64, error)
	}{
		{"probe error", func() (uint64, uint64, error) { return 0, 0, errors.New("access denied") }},
		{"zero total", func() (uint64, uint64, error) { return 0, 0, nil }},
		{"avail exceeds total", func() (uint64, uint64, error) { return 2048, 1024, nil }},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			sample := sampleMemoryWith(tc.fn)
			if sample.Status != MetricStatusUnknown {
				t.Fatalf("status = %q, want unknown", sample.Status)
			}
			if sample.AvailableMB != nil || sample.TotalMB != nil || sample.AvailableBytes != nil || sample.TotalBytes != nil {
				t.Fatalf("expected nil numeric fields on unknown sample, got %+v", sample)
			}
			if sample.Error == "" {
				t.Fatalf("expected non-empty error reason")
			}
			raw, err := json.Marshal(sample)
			if err != nil {
				t.Fatalf("marshal: %v", err)
			}
			js := string(raw)
			if strings.Contains(strings.ToLower(js), "free") || strings.Contains(js, "availableMB") || strings.Contains(js, "totalMB") {
				t.Fatalf("unknown memory JSON must omit numbers and never say free: %s", js)
			}
		})
	}
}

func TestSampleCPU_UnreadableReturnsUnknown(t *testing.T) {
	cancelled, cancel := context.WithCancel(context.Background())
	cancel()

	cases := []struct {
		name string
		ctx  context.Context
		fn   func(context.Context, time.Duration) (float64, time.Duration, error)
	}{
		{"probe error", context.Background(), func(context.Context, time.Duration) (float64, time.Duration, error) {
			return 0, 0, errors.New("counter missing")
		}},
		{"backwards times", context.Background(), func(context.Context, time.Duration) (float64, time.Duration, error) {
			p, err := cpuBusyPercent(resCPUTimes{idle: 10, kernel: 20, user: 5}, resCPUTimes{idle: 9, kernel: 20, user: 5})
			return p, 50 * time.Millisecond, err
		}},
		{"zero delta", context.Background(), func(context.Context, time.Duration) (float64, time.Duration, error) {
			p, err := cpuBusyPercent(resCPUTimes{idle: 10, kernel: 20, user: 5}, resCPUTimes{idle: 10, kernel: 20, user: 5})
			return p, 50 * time.Millisecond, err
		}},
		{"cancelled ctx", cancelled, func(context.Context, time.Duration) (float64, time.Duration, error) {
			return 12.5, 50 * time.Millisecond, nil
		}},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			sample := sampleCPUWith(tc.ctx, 50*time.Millisecond, tc.fn)
			if sample.Status != MetricStatusUnknown {
				t.Fatalf("status = %q, want unknown", sample.Status)
			}
			if sample.Percent != nil || sample.SampleMs != nil {
				t.Fatalf("expected nil numeric fields on unknown CPU sample, got %+v", sample)
			}
			if sample.Error == "" {
				t.Fatalf("expected non-empty error reason")
			}
			raw, err := json.Marshal(sample)
			if err != nil {
				t.Fatalf("marshal: %v", err)
			}
			js := string(raw)
			if strings.Contains(strings.ToLower(js), "free") || strings.Contains(js, "percent") {
				t.Fatalf("unknown CPU JSON must omit percent and never say free: %s", js)
			}
		})
	}
}

func TestCheckMemoryFloor(t *testing.T) {
	unknownReader := func() MemorySample {
		return UnknownMemorySample("GlobalMemoryStatusEx failed")
	}
	if err := CheckMemoryFloor(0, unknownReader); err != nil {
		t.Fatalf("floor 0 must disable check even when unreadable, got %v", err)
	}

	okReader := func(availMB, totalMB uint64) MemoryReader {
		return func() MemorySample {
			return OKMemorySample(availMB*bytesPerMiB, totalMB*bytesPerMiB)
		}
	}

	if err := CheckMemoryFloor(2048, okReader(2048, 16384)); err != nil {
		t.Fatalf("exact boundary available==floor should pass, got %v", err)
	}
	if err := CheckMemoryFloor(2048, okReader(4096, 16384)); err != nil {
		t.Fatalf("available>floor should pass, got %v", err)
	}

	err := CheckMemoryFloor(4096, okReader(1536, 16384))
	mfe, ok := IsMemoryFloorError(err)
	if !ok {
		t.Fatalf("expected *MemoryFloorError below floor, got %v", err)
	}
	if mfe.Status != "below-floor" {
		t.Fatalf("Status = %q, want below-floor", mfe.Status)
	}
	if mfe.AvailableMB == nil || *mfe.AvailableMB != 1536 || mfe.TotalMB == nil || *mfe.TotalMB != 16384 || mfe.MinFreeMemoryMB != 4096 {
		t.Fatalf("unexpected MemoryFloorError numbers: %+v", mfe)
	}
	msg := mfe.Error()
	for _, want := range []string{"1536", "16384", "4096"} {
		if !strings.Contains(msg, want) {
			t.Fatalf("error message %q missing %q", msg, want)
		}
	}

	err = CheckMemoryFloor(1024, unknownReader)
	mfe, ok = IsMemoryFloorError(err)
	if !ok {
		t.Fatalf("expected *MemoryFloorError for unknown memory with floor set, got %v", err)
	}
	if mfe.Status != MetricStatusUnknown {
		t.Fatalf("Status = %q, want unknown", mfe.Status)
	}
	if mfe.AvailableMB != nil || mfe.TotalMB != nil || mfe.MinFreeMemoryMB != 1024 {
		t.Fatalf("unexpected unknown MemoryFloorError: %+v", mfe)
	}
	if strings.Contains(strings.ToLower(mfe.Error()), "free") && !strings.Contains(strings.ToLower(mfe.Error()), "free memory floor") {
		t.Fatalf("unknown memory floor error misleadingly says free: %q", mfe.Error())
	}
}
