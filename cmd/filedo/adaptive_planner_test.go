//go:build windows

package main

import (
	"os"
	"path/filepath"
	"testing"
	"time"
)

func TestDecideAdaptivePlan(t *testing.T) {
	cases := []struct {
		name           string
		in             adaptiveProbeInput
		wantOSLarge    bool
		wantOSSmall    bool
		wantWorkers    int
		wantFeedback   bool
		wantSkipTuning bool
		wantFallback   string
	}{
		{
			name: "same-volume move skips tuning",
			in: adaptiveProbeInput{
				Verb:       "move",
				SameVolume: true,
				SrcMedia:   OpDriveNVMe,
				DstMedia:   OpDriveNVMe,
			},
			wantSkipTuning: true,
			wantFallback:   "same-volume-move",
		},
		{
			name: "nvme copy few files uses os-copy large and 4 workers",
			in: adaptiveProbeInput{
				Verb:       "copy",
				SameVolume: false,
				SrcMedia:   OpDriveNVMe,
				DstMedia:   OpDriveNVMe,
				SmallCount: 2,
				LargeCount: 2,
			},
			wantOSLarge:  true,
			wantOSSmall:  false,
			wantWorkers:  4,
			wantFeedback: true,
		},
		{
			name: "nvme copy many files uses os-copy large and 8 workers",
			in: adaptiveProbeInput{
				Verb:       "copy",
				SameVolume: true,
				SrcMedia:   OpDriveNVMe,
				DstMedia:   OpDriveNVMe,
				SmallCount: 40,
				LargeCount: 0,
			},
			wantOSLarge:  true,
			wantOSSmall:  false,
			wantWorkers:  8,
			wantFeedback: true,
		},
		{
			name: "cross-volume nvme move uses streaming loop not os-copy",
			in: adaptiveProbeInput{
				Verb:       "move",
				SameVolume: false,
				SrcMedia:   OpDriveNVMe,
				DstMedia:   OpDriveNVMe,
				SmallCount: 10,
				LargeCount: 5,
			},
			wantOSLarge:  false,
			wantOSSmall:  false,
			wantWorkers:  4,
			wantFeedback: true,
		},
		{
			name: "hdd or usb falls back to unmeasured-media",
			in: adaptiveProbeInput{
				Verb:       "copy",
				SameVolume: false,
				SrcMedia:   OpDriveNVMe,
				DstMedia:   OpDriveHDD,
				SmallCount: 5,
				LargeCount: 5,
			},
			wantFallback: "unmeasured-media",
		},
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			got := decideAdaptivePlan(tc.in)
			if got.UseOSCopyLarge != tc.wantOSLarge ||
				got.UseOSCopySmall != tc.wantOSSmall ||
				got.Workers != tc.wantWorkers ||
				got.EnableFeedback != tc.wantFeedback ||
				got.SkipTuning != tc.wantSkipTuning ||
				got.FallbackReason != tc.wantFallback {
				t.Fatalf("decideAdaptivePlan(%+v) = %+v, want osLarge=%v osSmall=%v workers=%d feedback=%v skip=%v fallback=%q",
					tc.in, got, tc.wantOSLarge, tc.wantOSSmall, tc.wantWorkers, tc.wantFeedback, tc.wantSkipTuning, tc.wantFallback)
			}
		})
	}
}

func TestSameVolumePaths(t *testing.T) {
	if !sameVolumePaths(`C:\foo\bar`, `c:\baz`) {
		t.Fatal("expected C: paths to be same volume")
	}
	if sameVolumePaths(`C:\foo`, `D:\bar`) {
		t.Fatal("expected C: and D: to be different volumes")
	}
}

func TestProbeSizeHistogram_AndBudgetFallback(t *testing.T) {
	dir := t.TempDir()
	smallFile := filepath.Join(dir, "small.bin")
	if err := os.WriteFile(smallFile, []byte("abc"), 0o644); err != nil {
		t.Fatal(err)
	}
	small, large, ok := probeSizeHistogram(dir, time.Now(), time.Second)
	if !ok || small != 1 || large != 0 {
		t.Fatalf("probeSizeHistogram = (%d, %d, %v), want (1, 0, true)", small, large, ok)
	}

	// Zero budget forces timeout fallback.
	_, _, ok = probeSizeHistogram(dir, time.Now().Add(-time.Second), 0)
	if ok {
		t.Fatal("expected probeSizeHistogram to fail on expired budget")
	}
}

func TestDecideDeletePlan(t *testing.T) {
	cases := []struct {
		name         string
		in           deleteProbeInput
		wantWorkers  int
		wantWave     int
		wantFeedback bool
		wantFallback string
	}{
		{
			name: "nvme recycle <= 200 files keeps default",
			in: deleteProbeInput{
				FileCount: 150,
				CanUndo:   true,
				Media:     OpDriveNVMe,
			},
			wantFallback: "nvme-small-no-winner",
		},
		{
			name: "nvme recycle boundary 200 files keeps default",
			in: deleteProbeInput{
				FileCount: 200,
				CanUndo:   true,
				Media:     OpDriveNVMe,
			},
			wantFallback: "nvme-small-no-winner",
		},
		{
			name: "nvme recycle > 200 files keeps default until measured",
			in: deleteProbeInput{
				FileCount: 5000,
				CanUndo:   true,
				Media:     OpDriveNVMe,
			},
			wantFallback: "unmeasured-high-count",
		},
		{
			name: "permanent delete keeps default until measured",
			in: deleteProbeInput{
				FileCount: 50,
				CanUndo:   false,
				Media:     OpDriveNVMe,
			},
			wantFallback: "permanent-delete",
		},
		{
			name: "hdd media keeps default until measured",
			in: deleteProbeInput{
				FileCount: 50,
				CanUndo:   true,
				Media:     OpDriveHDD,
			},
			wantFallback: "unmeasured-media",
		},
		{
			name: "removable usb media keeps default until measured",
			in: deleteProbeInput{
				FileCount: 50,
				CanUndo:   true,
				Media:     OpDriveRemovable,
			},
			wantFallback: "unmeasured-media",
		},
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			got := decideDeletePlan(tc.in)
			if got.Workers != tc.wantWorkers ||
				got.WaveSize != tc.wantWave ||
				got.EnableFeedback != tc.wantFeedback ||
				got.FallbackReason != tc.wantFallback {
				t.Fatalf("decideDeletePlan(%+v) = %+v, want workers=%d wave=%d feedback=%v fallback=%q",
					tc.in, got, tc.wantWorkers, tc.wantWave, tc.wantFeedback, tc.wantFallback)
			}
		})
	}
}

func TestPlanDelete_BudgetFallback(t *testing.T) {
	got := planDeleteWithBudget(10, true, []string{`C:\`}, time.Now().Add(-time.Second), 0)
	if got.FallbackReason != "probe-budget-exceeded" || got.Workers != 0 || got.WaveSize != 0 {
		t.Fatalf("planDeleteWithBudget expired = %+v, want probe-budget-exceeded with zero overrides", got)
	}
}

func TestDecideHashPlan(t *testing.T) {
	cases := []struct {
		name         string
		in           hashProbeInput
		wantBuffered bool
		wantWorkers  int
		wantFeedback bool
		wantFallback string
	}{
		{
			name: "nvme few files uses buffered IO and 4 workers",
			in: hashProbeInput{
				Media:      OpDriveNVMe,
				SmallCount: 4,
				LargeCount: 2,
			},
			wantBuffered: true,
			wantWorkers:  4,
			wantFeedback: true,
		},
		{
			name: "nvme 32 files uses buffered IO and 8 workers",
			in: hashProbeInput{
				Media:      OpDriveNVMe,
				SmallCount: 30,
				LargeCount: 2,
			},
			wantBuffered: true,
			wantWorkers:  8,
			wantFeedback: true,
		},
		{
			name: "hdd keeps default until measured",
			in: hashProbeInput{
				Media:      OpDriveHDD,
				SmallCount: 10,
			},
			wantFallback: "unmeasured-media",
		},
		{
			name: "removable usb keeps default until measured",
			in: hashProbeInput{
				Media:      OpDriveRemovable,
				SmallCount: 10,
			},
			wantFallback: "unmeasured-media",
		},
		{
			name: "unknown media keeps default until measured",
			in: hashProbeInput{
				Media:      OpDriveUnknown,
				SmallCount: 10,
			},
			wantFallback: "unmeasured-media",
		},
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			got := decideHashPlan(tc.in)
			if got.UseBufferedIO != tc.wantBuffered ||
				got.Workers != tc.wantWorkers ||
				got.EnableFeedback != tc.wantFeedback ||
				got.FallbackReason != tc.wantFallback {
				t.Fatalf("decideHashPlan(%+v) = %+v, want buffered=%v workers=%d feedback=%v fallback=%q",
					tc.in, got, tc.wantBuffered, tc.wantWorkers, tc.wantFeedback, tc.wantFallback)
			}
		})
	}
}

func TestPlanHash_BudgetFallback(t *testing.T) {
	got := planHashWithBudget(`C:\`, nil, time.Now().Add(-time.Second), 0)
	if got.FallbackReason != "probe-budget-exceeded" || got.Workers != 0 || got.UseBufferedIO {
		t.Fatalf("planHashWithBudget expired = %+v, want probe-budget-exceeded with zero overrides", got)
	}
}

func TestPlanHash_UsesTargetCountWithoutStat(t *testing.T) {
	dir := t.TempDir()
	makeMissingTargets := func(n int) []walkFileTarget {
		out := make([]walkFileTarget, n)
		for i := range n {
			name := filepath.Join(dir, "missing-"+string(rune('a'+i%26)))
			out[i] = walkFileTarget{rel: filepath.Base(name), full: name}
		}
		return out
	}

	media := detectOpDriveKind(dir)
	if media != OpDriveNVMe {
		got := planHashWithBudget(dir, makeMissingTargets(40), time.Now(), time.Second)
		if got.FallbackReason != "unmeasured-media" || got.Workers != 0 {
			t.Fatalf("planHashWithBudget non-NVMe = %+v, want unmeasured-media with 0 workers", got)
		}
		return
	}

	small := planHashWithBudget(dir, makeMissingTargets(31), time.Now(), time.Second)
	if small.Workers != 4 || !small.UseBufferedIO || !small.EnableFeedback || small.FallbackReason != "" {
		t.Fatalf("planHashWithBudget(31 missing) = %+v, want buffered workers=4 feedback=true", small)
	}
	large := planHashWithBudget(dir, makeMissingTargets(40), time.Now(), time.Second)
	if large.Workers != 8 || !large.UseBufferedIO || !large.EnableFeedback || large.FallbackReason != "" {
		t.Fatalf("planHashWithBudget(40 missing) = %+v, want buffered workers=8 feedback=true", large)
	}
}

func TestDecideComparePlan(t *testing.T) {
	cases := []struct {
		name           string
		in             compareProbeInput
		wantBuffered   bool
		wantWorkers    int
		wantFeedback   bool
		wantSkipTuning bool
		wantFallback   string
	}{
		{
			name: "metadata-only skips tuning",
			in: compareProbeInput{
				ByHash:     false,
				SrcMedia:   OpDriveNVMe,
				DstMedia:   OpDriveNVMe,
				SmallCount: 100,
			},
			wantSkipTuning: true,
			wantFallback:   "metadata-only",
		},
		{
			name: "by-hash nvme few files delegates to hash planner with 4 workers",
			in: compareProbeInput{
				ByHash:     true,
				SrcMedia:   OpDriveNVMe,
				DstMedia:   OpDriveNVMe,
				SmallCount: 4,
				LargeCount: 2,
			},
			wantBuffered: true,
			wantWorkers:  4,
			wantFeedback: true,
		},
		{
			name: "by-hash nvme 32 files delegates to hash planner with 8 workers",
			in: compareProbeInput{
				ByHash:     true,
				SrcMedia:   OpDriveNVMe,
				DstMedia:   OpDriveNVMe,
				SmallCount: 30,
				LargeCount: 2,
			},
			wantBuffered: true,
			wantWorkers:  8,
			wantFeedback: true,
		},
		{
			name: "by-hash mixed nvme and hdd keeps default until measured",
			in: compareProbeInput{
				ByHash:     true,
				SrcMedia:   OpDriveNVMe,
				DstMedia:   OpDriveHDD,
				SmallCount: 10,
			},
			wantFallback: "unmeasured-media",
		},
		{
			name: "by-hash removable usb keeps default until measured",
			in: compareProbeInput{
				ByHash:     true,
				SrcMedia:   OpDriveRemovable,
				DstMedia:   OpDriveNVMe,
				SmallCount: 10,
			},
			wantFallback: "unmeasured-media",
		},
		{
			name: "by-hash unknown media keeps default until measured",
			in: compareProbeInput{
				ByHash:     true,
				SrcMedia:   OpDriveUnknown,
				DstMedia:   OpDriveUnknown,
				SmallCount: 10,
			},
			wantFallback: "unmeasured-media",
		},
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			got := decideComparePlan(tc.in)
			if got.UseBufferedIO != tc.wantBuffered ||
				got.Workers != tc.wantWorkers ||
				got.EnableFeedback != tc.wantFeedback ||
				got.SkipTuning != tc.wantSkipTuning ||
				got.FallbackReason != tc.wantFallback {
				t.Fatalf("decideComparePlan(%+v) = %+v, want buffered=%v workers=%d feedback=%v skip=%v fallback=%q",
					tc.in, got, tc.wantBuffered, tc.wantWorkers, tc.wantFeedback, tc.wantSkipTuning, tc.wantFallback)
			}
		})
	}
}

func TestPlanCompare_MetadataAndBudgetFallback(t *testing.T) {
	meta := planCompareWithBudget(false, `C:\`, `C:\`, 10, 0, time.Now().Add(-time.Second), 0)
	if !meta.SkipTuning || meta.FallbackReason != "metadata-only" || meta.Workers != 0 || meta.UseBufferedIO {
		t.Fatalf("planCompareWithBudget metadata-only = %+v, want SkipTuning with metadata-only", meta)
	}

	expired := planCompareWithBudget(true, `C:\`, `C:\`, 10, 0, time.Now().Add(-time.Second), 0)
	if expired.FallbackReason != "probe-budget-exceeded" || expired.Workers != 0 || expired.UseBufferedIO {
		t.Fatalf("planCompareWithBudget expired = %+v, want probe-budget-exceeded with zero overrides", expired)
	}
}
