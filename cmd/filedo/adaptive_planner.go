//go:build windows

package main

import (
	"io/fs"
	"os"
	"path/filepath"
	"strings"
	"time"
)

const (
	adaptivePlannerBudget         = 12 * time.Millisecond
	adaptiveDeletePlannerBudget   = 5 * time.Millisecond
	adaptiveHashPlannerBudget     = 5 * time.Millisecond
	adaptiveComparePlannerBudget  = 5 * time.Millisecond
	adaptiveDeleteSmallCountLimit = 200
	adaptiveLargeFileThreshold    = 4 << 20 // 4 MiB
)

// adaptivePlan holds the up-front copy/move strategy selected by planCopyMove.
// Zero values mean "keep existing shipped defaults".
type adaptivePlan struct {
	UseOSCopyLarge bool
	UseOSCopySmall bool
	Workers        int
	EnableFeedback bool
	SkipTuning     bool
	FallbackReason string
}

// adaptiveProbeInput captures the probed inputs for the pure decision table.
type adaptiveProbeInput struct {
	Verb       string
	SameVolume bool
	SrcMedia   OpDriveKind
	DstMedia   OpDriveKind
	SmallCount int
	LargeCount int
}

// decideAdaptivePlan applies the FILEDO-0623 decision table to probed inputs.
func decideAdaptivePlan(in adaptiveProbeInput) adaptivePlan {
	if in.Verb == "move" && in.SameVolume {
		return adaptivePlan{
			SkipTuning:     true,
			FallbackReason: "same-volume-move",
		}
	}

	// Only NVMe<->NVMe was measured in FILEDO-0603; keep existing defaults for HDD/USB/unmeasured.
	if in.SrcMedia != OpDriveNVMe || in.DstMedia != OpDriveNVMe {
		return adaptivePlan{
			FallbackReason: "unmeasured-media",
		}
	}

	workers := 4
	if in.SmallCount+in.LargeCount >= 32 {
		workers = 8
	}

	if in.Verb == "move" {
		// Cross-volume NVMe move: streaming read/write loop with inline SHA-256
		// (avoid os-copy re-read penalty) and par-w4..par-w8.
		return adaptivePlan{
			UseOSCopyLarge: false,
			UseOSCopySmall: false,
			Workers:        workers,
			EnableFeedback: true,
		}
	}

	// NVMe copy: os-copy (CopyFileExW) for > 4 MiB; cached par-w4..par-w8 for <= 4 MiB.
	return adaptivePlan{
		UseOSCopyLarge: true,
		UseOSCopySmall: false,
		Workers:        workers,
		EnableFeedback: true,
	}
}

// planCopyMove probes volume identity, cached drive media class, and a bounded
// file-size histogram within adaptivePlannerBudget, falling back to defaults
// if the budget is exceeded or media is unmeasured.
func planCopyMove(verb, src, dst string) adaptivePlan {
	if activeBenchKnobs() != nil {
		return adaptivePlan{FallbackReason: "bench-knobs-active"}
	}
	switch verb {
	case "copy", "move":
	case "fastcopy", "maxcopy":
		verb = "copy" // the same files on the same drives (FILEDO-0924)
	default:
		return adaptivePlan{FallbackReason: "unsupported-verb"}
	}

	start := time.Now()
	sameVol := sameVolumePaths(src, dst)
	if verb == "move" && sameVol {
		return decideAdaptivePlan(adaptiveProbeInput{
			Verb:       verb,
			SameVolume: true,
		})
	}

	if time.Since(start) > adaptivePlannerBudget {
		return adaptivePlan{FallbackReason: "probe-budget-exceeded"}
	}

	srcMedia := detectOpDriveKind(src)
	dstMedia := detectOpDriveKind(dst)
	if srcMedia != OpDriveNVMe || dstMedia != OpDriveNVMe {
		return decideAdaptivePlan(adaptiveProbeInput{
			Verb:       verb,
			SameVolume: sameVol,
			SrcMedia:   srcMedia,
			DstMedia:   dstMedia,
		})
	}

	smallCount, largeCount, ok := probeSizeHistogram(src, start, adaptivePlannerBudget)
	if !ok {
		return adaptivePlan{FallbackReason: "probe-budget-exceeded"}
	}

	return decideAdaptivePlan(adaptiveProbeInput{
		Verb:       verb,
		SameVolume: sameVol,
		SrcMedia:   srcMedia,
		DstMedia:   dstMedia,
		SmallCount: smallCount,
		LargeCount: largeCount,
	})
}

func sameVolumePaths(src, dst string) bool {
	srcVol := filepath.VolumeName(filepath.Clean(src))
	dstVol := filepath.VolumeName(filepath.Clean(dst))
	if srcVol == "" || dstVol == "" {
		return false
	}
	return strings.EqualFold(srcVol, dstVol)
}

func probeSizeHistogram(root string, start time.Time, budget time.Duration) (smallCount, largeCount int, ok bool) {
	info, err := os.Stat(root)
	if err != nil {
		return 0, 0, false
	}
	if !info.IsDir() {
		if info.Size() > adaptiveLargeFileThreshold {
			return 0, 1, true
		}
		return 1, 0, true
	}

	errStop := fs.SkipAll
	_ = filepath.WalkDir(root, func(_ string, d fs.DirEntry, err error) error {
		if time.Since(start) > budget {
			ok = false
			return errStop
		}
		if err != nil || d.IsDir() {
			return nil
		}
		fi, err := d.Info()
		if err != nil {
			return nil
		}
		if fi.Size() > adaptiveLargeFileThreshold {
			largeCount++
		} else {
			smallCount++
		}
		return nil
	})
	if time.Since(start) > budget {
		return 0, 0, false
	}
	return smallCount, largeCount, true
}

// deletePlan holds the up-front delete strategy selected by planDelete.
// Zero values mean "keep existing shipped defaults" (workersForPaths / deleteRecycleWaveSize).
type deletePlan struct {
	Workers        int
	WaveSize       int
	EnableFeedback bool
	FallbackReason string
}

// deleteProbeInput captures the probed inputs for the FILEDO-0624 decision table.
type deleteProbeInput struct {
	FileCount int64
	CanUndo   bool
	Media     OpDriveKind
}

// decideDeletePlan applies the FILEDO-0624 decision table.
// FILEDO-0603 recorded 0/12 decisive winners for <= 200 files on NVMe and did not
// measure > 200 files, permanent delete, or HDD/USB media; every branch therefore
// keeps shipped defaults until its own bench run beats baseline beyond noise.
func decideDeletePlan(in deleteProbeInput) deletePlan {
	if !in.CanUndo {
		return deletePlan{FallbackReason: "permanent-delete"}
	}
	if in.Media != OpDriveNVMe {
		return deletePlan{FallbackReason: "unmeasured-media"}
	}
	if in.FileCount > adaptiveDeleteSmallCountLimit {
		return deletePlan{FallbackReason: "unmeasured-high-count"}
	}
	return deletePlan{FallbackReason: "nvme-small-no-winner"}
}

// planDelete evaluates the FILEDO-0624 decision table within the 5 ms budget
// using already-collected walk counts and cached drive media classification.
func planDelete(totalFiles int64, canUndo bool, workerPaths []string) deletePlan {
	return planDeleteWithBudget(totalFiles, canUndo, workerPaths, time.Now(), adaptiveDeletePlannerBudget)
}

func planDeleteWithBudget(totalFiles int64, canUndo bool, workerPaths []string, start time.Time, budget time.Duration) deletePlan {
	if activeBenchKnobs() != nil {
		return deletePlan{FallbackReason: "bench-knobs-active"}
	}
	if time.Since(start) > budget {
		return deletePlan{FallbackReason: "probe-budget-exceeded"}
	}

	media := OpDriveUnknown
	if len(workerPaths) > 0 {
		media = detectOpDriveKind(workerPaths[0])
		for _, p := range workerPaths[1:] {
			if time.Since(start) > budget {
				return deletePlan{FallbackReason: "probe-budget-exceeded"}
			}
			if detectOpDriveKind(p) != media {
				media = OpDriveUnknown
				break
			}
		}
	}
	if time.Since(start) > budget {
		return deletePlan{FallbackReason: "probe-budget-exceeded"}
	}

	return decideDeletePlan(deleteProbeInput{
		FileCount: totalFiles,
		CanUndo:   canUndo,
		Media:     media,
	})
}

// hashPlan holds the up-front hash strategy selected by planHash.
// Zero values mean "keep existing shipped defaults" (workersForPaths / inspectOpen).
type hashPlan struct {
	UseBufferedIO  bool
	Workers        int
	EnableFeedback bool
	FallbackReason string
}

// hashProbeInput captures the probed inputs for the FILEDO-0625 decision table.
type hashProbeInput struct {
	Media      OpDriveKind
	SmallCount int
	LargeCount int
}

// decideHashPlan applies the FILEDO-0625 decision table.
// FILEDO-0603 measured decisive wins for buffered OS I/O (cache-cached) with
// multi-worker concurrency (par-w4..par-w8; never seq-w1) on NVMe. HDD/USB and
// unknown media keep shipped defaults until measured.
func decideHashPlan(in hashProbeInput) hashPlan {
	if in.Media != OpDriveNVMe {
		return hashPlan{FallbackReason: "unmeasured-media"}
	}
	workers := 4
	if in.SmallCount+in.LargeCount >= 32 {
		workers = 8
	}
	return hashPlan{
		UseBufferedIO:  true,
		Workers:        workers,
		EnableFeedback: true,
	}
}

// planHash evaluates the FILEDO-0625 decision table within the 5 ms budget
// using cached drive media classification and the already-walked target list
// (avoiding a second directory walk).
func planHash(root string, targets []walkFileTarget) hashPlan {
	return planHashWithBudget(root, targets, time.Now(), adaptiveHashPlannerBudget)
}

func planHashWithBudget(root string, targets []walkFileTarget, start time.Time, budget time.Duration) hashPlan {
	if activeBenchKnobs() != nil {
		return hashPlan{FallbackReason: "bench-knobs-active"}
	}
	if time.Since(start) > budget {
		return hashPlan{FallbackReason: "probe-budget-exceeded"}
	}

	media := detectOpDriveKind(root)
	if media != OpDriveNVMe {
		return decideHashPlan(hashProbeInput{Media: media})
	}

	smallCount, largeCount, ok := probeTargetsHistogram(targets, start, budget)
	if !ok {
		return hashPlan{FallbackReason: "probe-budget-exceeded"}
	}

	return decideHashPlan(hashProbeInput{
		Media:      media,
		SmallCount: smallCount,
		LargeCount: largeCount,
	})
}

func probeTargetsHistogram(targets []walkFileTarget, start time.Time, budget time.Duration) (smallCount, largeCount int, ok bool) {
	for _, t := range targets {
		if time.Since(start) > budget {
			return 0, 0, false
		}
		fi, err := os.Stat(t.full)
		if err != nil || fi.IsDir() {
			continue
		}
		if fi.Size() > adaptiveLargeFileThreshold {
			largeCount++
		} else {
			smallCount++
		}
	}
	if time.Since(start) > budget {
		return 0, 0, false
	}
	return smallCount, largeCount, true
}

// comparePlan holds the up-front compare strategy selected by planCompare.
// Zero values mean "keep existing shipped defaults" (workersForPaths / compareScans).
type comparePlan struct {
	UseBufferedIO  bool
	Workers        int
	EnableFeedback bool
	SkipTuning     bool
	FallbackReason string
}

// compareProbeInput captures the probed inputs for the FILEDO-0626 decision table.
type compareProbeInput struct {
	ByHash     bool
	SrcMedia   OpDriveKind
	DstMedia   OpDriveKind
	SmallCount int
	LargeCount int
}

// decideComparePlan applies the FILEDO-0626 decision table.
// Metadata-only compare (default without --by-hash) skips I/O strategy tuning.
// Content-compare (--by-hash) delegates to decideHashPlan when both roots are NVMe;
// HDD/USB and unknown media keep shipped defaults until measured.
func decideComparePlan(in compareProbeInput) comparePlan {
	if !in.ByHash {
		return comparePlan{
			SkipTuning:     true,
			FallbackReason: "metadata-only",
		}
	}
	if in.SrcMedia != OpDriveNVMe || in.DstMedia != OpDriveNVMe {
		return comparePlan{
			FallbackReason: "unmeasured-media",
		}
	}
	hp := decideHashPlan(hashProbeInput{
		Media:      OpDriveNVMe,
		SmallCount: in.SmallCount,
		LargeCount: in.LargeCount,
	})
	return comparePlan{
		UseBufferedIO:  hp.UseBufferedIO,
		Workers:        hp.Workers,
		EnableFeedback: hp.EnableFeedback,
		FallbackReason: hp.FallbackReason,
	}
}

// planCompare evaluates the FILEDO-0626 decision table with 0 ms overhead for
// metadata-only compare and a bounded 5 ms budget for --by-hash, reusing
// already-collected file counts without re-walking or re-statting the filesystem.
func planCompare(byHash bool, srcRoot, dstRoot string, smallCount, largeCount int) comparePlan {
	if !byHash {
		return decideComparePlan(compareProbeInput{ByHash: false})
	}
	return planCompareWithBudget(byHash, srcRoot, dstRoot, smallCount, largeCount, time.Now(), adaptiveComparePlannerBudget)
}

func planCompareWithBudget(byHash bool, srcRoot, dstRoot string, smallCount, largeCount int, start time.Time, budget time.Duration) comparePlan {
	if !byHash {
		return decideComparePlan(compareProbeInput{ByHash: false})
	}
	if activeBenchKnobs() != nil {
		return comparePlan{FallbackReason: "bench-knobs-active"}
	}
	if time.Since(start) > budget {
		return comparePlan{FallbackReason: "probe-budget-exceeded"}
	}
	srcMedia := detectOpDriveKind(srcRoot)
	dstMedia := detectOpDriveKind(dstRoot)
	if time.Since(start) > budget {
		return comparePlan{FallbackReason: "probe-budget-exceeded"}
	}
	return decideComparePlan(compareProbeInput{
		ByHash:     true,
		SrcMedia:   srcMedia,
		DstMedia:   dstMedia,
		SmallCount: smallCount,
		LargeCount: largeCount,
	})
}
