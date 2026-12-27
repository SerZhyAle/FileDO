//go:build windows

package main

import (
	"fmt"
	"runtime"
	"strings"
	"testing"
)

func pinCopyDriveSeams(t *testing.T, kinds map[string]OpDriveKind, drives map[string]*DriveInfo) {
	t.Helper()
	prevKind := detectOpDriveKindFn
	prevAnalyze := copyAnalyzeDriveFn
	detectOpDriveKindFn = func(p string) OpDriveKind {
		letter := extractDriveLetter(p)
		if k, ok := kinds[letter]; ok {
			return k
		}
		return OpDriveUnknown
	}
	copyAnalyzeDriveFn = func(letter string) (*DriveInfo, error) {
		info, ok := drives[strings.ToUpper(letter)]
		if !ok {
			return nil, fmt.Errorf("missing stub drive %s", letter)
		}
		cp := *info
		return &cp, nil
	}
	t.Cleanup(func() {
		detectOpDriveKindFn = prevKind
		copyAnalyzeDriveFn = prevAnalyze
	})
}

func makeStubDriveInfo(letter string, fileSystem string, totalGB uint64) *DriveInfo {
	info := &DriveInfo{
		DriveLetter: strings.ToUpper(letter),
		FileSystem:  fileSystem,
		ClusterSize: 4096,
		TotalSize:   totalGB * 1024 * 1024 * 1024,
		FreeSize:    (totalGB / 2) * 1024 * 1024 * 1024,
		IsReady:     true,
	}
	info.DriveType = classifyDriveType(DRIVE_FIXED, info)
	return info
}

func TestOptimalFastCopyConfigForceFlushForAllRemovableKinds(t *testing.T) {
	restore := setBenchKnobsForTest(nil)
	defer restore()

	ssd := &DriveInfo{DriveLetter: "C", DriveType: DriveTypeSSD, ClusterSize: 4096}
	cases := []struct {
		name      string
		target    *DriveInfo
		wantFlush bool
	}{
		{name: "usb", target: &DriveInfo{DriveLetter: "E", DriveType: DriveTypeUSB, ClusterSize: 4096}, wantFlush: true},
		{name: "usb-flagged", target: &DriveInfo{DriveLetter: "E", DriveType: DriveTypeUSB, IsRemovable: true, ClusterSize: 4096}, wantFlush: true},
		{name: "removable", target: &DriveInfo{DriveLetter: "E", DriveType: DriveTypeRemovable, ClusterSize: 4096}, wantFlush: true},
		{name: "removable-flagged", target: &DriveInfo{DriveLetter: "E", DriveType: DriveTypeRemovable, IsRemovable: true, ClusterSize: 4096}, wantFlush: true},
		{name: "unknown-with-is-removable", target: &DriveInfo{DriveLetter: "E", DriveType: DriveTypeUnknown, IsRemovable: true, ClusterSize: 4096}, wantFlush: true},
		{name: "ssd-fixed", target: &DriveInfo{DriveLetter: "D", DriveType: DriveTypeSSD, ClusterSize: 4096}, wantFlush: false},
		{name: "hdd-fixed", target: &DriveInfo{DriveLetter: "D", DriveType: DriveTypeHDD, ClusterSize: 4096}, wantFlush: false},
		{name: "network", target: &DriveInfo{DriveLetter: "Z", DriveType: DriveTypeNetwork, ClusterSize: 4096}, wantFlush: false},
		{name: "ram", target: &DriveInfo{DriveLetter: "R", DriveType: DriveTypeRAM, ClusterSize: 4096}, wantFlush: false},
		{name: "optical", target: &DriveInfo{DriveLetter: "F", DriveType: DriveTypeOptical, ClusterSize: 4096}, wantFlush: false},
		{name: "unknown-fixed", target: &DriveInfo{DriveLetter: "D", DriveType: DriveTypeUnknown, ClusterSize: 4096}, wantFlush: false},
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			opt := GetOptimalCopyConfig(ssd, tc.target)
			cfg := optimalFastCopyConfig(&opt)
			if cfg.ForceFlush != tc.wantFlush {
				t.Fatalf("target=%s (IsRemovable=%v): ForceFlush=%v, want %v",
					tc.target.DriveType, tc.target.IsRemovable, cfg.ForceFlush, tc.wantFlush)
			}
		})
	}
}

func TestApplyCopyDriveKindDoesNotMutateInput(t *testing.T) {
	orig := &DriveInfo{DriveLetter: "D", DriveType: DriveTypeHDD, IsRemovable: false, ClusterSize: 4096}
	got := applyCopyDriveKind(orig, OpDriveRemovable)
	if orig.DriveType != DriveTypeHDD || orig.IsRemovable {
		t.Fatalf("input mutated: %+v", orig)
	}
	if got.DriveType != DriveTypeUSB || !got.IsRemovable {
		t.Fatalf("got=%+v, want DriveTypeUSB and IsRemovable=true", got)
	}
	if same := applyCopyDriveKind(orig, OpDriveUnknown); same != orig || same.DriveType != DriveTypeHDD {
		t.Fatalf("OpDriveUnknown should preserve original DriveInfo, got %+v", same)
	}
}

func TestCopyStrategyUsesRealDriveKind(t *testing.T) {
	restore := setBenchKnobsForTest(nil)
	defer restore()

	hddWorkers := workersForDriveKind(OpDriveHDD, WorkloadWriteModify, runtime.NumCPU())
	usbWorkers := workersForDriveKind(OpDriveRemovable, WorkloadWriteModify, runtime.NumCPU())

	smallRemovable := &DriveInfo{
		DriveLetter: "E",
		FileSystem:  "FAT32",
		ClusterSize: 4096,
		TotalSize:   1 * 1024 * 1024 * 1024,
		FreeSize:    512 * 1024 * 1024,
		IsReady:     true,
	}
	smallRemovable.DriveType = classifyDriveType(DRIVE_REMOVABLE, smallRemovable)

	drives := map[string]*DriveInfo{
		"C": makeStubDriveInfo("C", "NTFS", 512),
		"D": makeStubDriveInfo("D", "NTFS", 512),
		"E": smallRemovable,
	}

	cases := []struct {
		name         string
		src          string
		dst          string
		kinds        map[string]OpDriveKind
		wantSrcType  DriveType
		wantDstType  DriveType
		wantDstRemov bool
		wantWorkers  int
		wantDirectIO bool
		wantFlush    bool
		wantStrategy CopyStrategy
	}{
		{
			name:         "sata-ssd-on-D-gets-ssd-plan",
			src:          `D:\src`,
			dst:          `D:\dst`,
			kinds:        map[string]OpDriveKind{"D": OpDriveSSD},
			wantSrcType:  DriveTypeSSD,
			wantDstType:  DriveTypeSSD,
			wantWorkers:  16,
			wantDirectIO: false,
			wantFlush:    false,
			wantStrategy: StrategyMax,
		},
		{
			name:         "nvme-on-D-maps-to-ssd-plan",
			src:          `D:\src`,
			dst:          `D:\dst`,
			kinds:        map[string]OpDriveKind{"D": OpDriveNVMe},
			wantSrcType:  DriveTypeSSD,
			wantDstType:  DriveTypeSSD,
			wantWorkers:  16,
			wantDirectIO: false,
			wantFlush:    false,
			wantStrategy: StrategyMax,
		},
		{
			name:         "hdd-as-C-gets-hdd-plan-and-1-worker",
			src:          `C:\src`,
			dst:          `C:\dst`,
			kinds:        map[string]OpDriveKind{"C": OpDriveHDD},
			wantSrcType:  DriveTypeHDD,
			wantDstType:  DriveTypeHDD,
			wantWorkers:  hddWorkers,
			wantDirectIO: true,
			wantFlush:    false,
			wantStrategy: StrategyBalanced,
		},
		{
			name:         "ssd-to-hdd-uses-hdd-worker-policy",
			src:          `C:\src`,
			dst:          `D:\dst`,
			kinds:        map[string]OpDriveKind{"C": OpDriveSSD, "D": OpDriveHDD},
			wantSrcType:  DriveTypeSSD,
			wantDstType:  DriveTypeHDD,
			wantWorkers:  hddWorkers,
			wantDirectIO: true,
			wantFlush:    false,
			wantStrategy: StrategyFast,
		},
		{
			name:         "hdd-to-ssd-uses-hdd-worker-policy",
			src:          `C:\src`,
			dst:          `D:\dst`,
			kinds:        map[string]OpDriveKind{"C": OpDriveHDD, "D": OpDriveSSD},
			wantSrcType:  DriveTypeHDD,
			wantDstType:  DriveTypeSSD,
			wantWorkers:  hddWorkers,
			wantDirectIO: true,
			wantFlush:    false,
			wantStrategy: StrategyFast,
		},
		{
			name:         "ssd-to-removable-maps-to-usb-with-flush",
			src:          `C:\src`,
			dst:          `E:\dst`,
			kinds:        map[string]OpDriveKind{"C": OpDriveSSD, "E": OpDriveRemovable},
			wantSrcType:  DriveTypeSSD,
			wantDstType:  DriveTypeUSB,
			wantDstRemov: true,
			wantWorkers:  usbWorkers,
			wantDirectIO: false,
			wantFlush:    true,
			wantStrategy: StrategyFast,
		},
		{
			name:         "removable-to-removable-maps-to-usb-with-flush",
			src:          `E:\src`,
			dst:          `E:\dst`,
			kinds:        map[string]OpDriveKind{"E": OpDriveRemovable},
			wantSrcType:  DriveTypeUSB,
			wantDstType:  DriveTypeUSB,
			wantDstRemov: true,
			wantWorkers:  usbWorkers,
			wantDirectIO: false,
			wantFlush:    true,
			wantStrategy: StrategySync,
		},
		{
			name:         "unknown-C-falls-back-to-ssd-guess",
			src:          `C:\src`,
			dst:          `C:\dst`,
			kinds:        map[string]OpDriveKind{"C": OpDriveUnknown},
			wantSrcType:  DriveTypeSSD,
			wantDstType:  DriveTypeSSD,
			wantWorkers:  16,
			wantDirectIO: false,
			wantFlush:    false,
			wantStrategy: StrategyMax,
		},
		{
			name:         "unknown-D-falls-back-to-hdd-guess",
			src:          `D:\src`,
			dst:          `D:\dst`,
			kinds:        map[string]OpDriveKind{"D": OpDriveUnknown},
			wantSrcType:  DriveTypeHDD,
			wantDstType:  DriveTypeHDD,
			wantWorkers:  4,
			wantDirectIO: true,
			wantFlush:    false,
			wantStrategy: StrategyBalanced,
		},
		{
			name:         "unknown-C-to-D-keeps-legacy-guess",
			src:          `C:\src`,
			dst:          `D:\dst`,
			kinds:        map[string]OpDriveKind{"C": OpDriveUnknown, "D": OpDriveUnknown},
			wantSrcType:  DriveTypeSSD,
			wantDstType:  DriveTypeHDD,
			wantWorkers:  8,
			wantDirectIO: true,
			wantFlush:    false,
			wantStrategy: StrategyFast,
		},
		{
			name:         "unknown-small-removable-keeps-flush",
			src:          `C:\src`,
			dst:          `E:\dst`,
			kinds:        map[string]OpDriveKind{"C": OpDriveSSD, "E": OpDriveUnknown},
			wantSrcType:  DriveTypeSSD,
			wantDstType:  DriveTypeRemovable,
			wantDstRemov: true,
			wantWorkers:  4,
			wantDirectIO: false,
			wantFlush:    true,
			wantStrategy: StrategyFast,
		},
		{
			name:         "network-ram-optical-mapping",
			src:          `C:\src`,
			dst:          `D:\dst`,
			kinds:        map[string]OpDriveKind{"C": OpDriveNetwork, "D": OpDriveRAM},
			wantSrcType:  DriveTypeNetwork,
			wantDstType:  DriveTypeRAM,
			wantWorkers:  6,
			wantDirectIO: false,
			wantFlush:    false,
			wantStrategy: StrategySync,
		},
		{
			name:         "optical-mapping",
			src:          `C:\src`,
			dst:          `D:\dst`,
			kinds:        map[string]OpDriveKind{"C": OpDriveOptical, "D": OpDriveSSD},
			wantSrcType:  DriveTypeOptical,
			wantDstType:  DriveTypeSSD,
			wantWorkers:  4,
			wantDirectIO: false,
			wantFlush:    false,
			wantStrategy: StrategyFast,
		},
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			pinCopyDriveSeams(t, tc.kinds, drives)
			analysis, err := analyzeCopyStrategyAdvancedWithOutput(tc.src, tc.dst, false)
			if err != nil {
				t.Fatalf("analyzeCopyStrategyAdvancedWithOutput returned error: %v", err)
			}
			if analysis.SourceDriveInfo.DriveType != tc.wantSrcType {
				t.Errorf("src DriveType = %s, want %s", analysis.SourceDriveInfo.DriveType, tc.wantSrcType)
			}
			if analysis.TargetDriveInfo.DriveType != tc.wantDstType {
				t.Errorf("dst DriveType = %s, want %s", analysis.TargetDriveInfo.DriveType, tc.wantDstType)
			}
			if analysis.TargetDriveInfo.IsRemovable != tc.wantDstRemov {
				t.Errorf("dst IsRemovable = %v, want %v", analysis.TargetDriveInfo.IsRemovable, tc.wantDstRemov)
			}
			if analysis.OptimalConfig.OptimalThreadCount != tc.wantWorkers {
				t.Errorf("OptimalThreadCount = %d, want %d", analysis.OptimalConfig.OptimalThreadCount, tc.wantWorkers)
			}
			if analysis.Strategy != tc.wantStrategy {
				t.Errorf("Strategy = %v (%s), want %v", analysis.Strategy, analysis.StrategyName, tc.wantStrategy)
			}
			cfg := optimalFastCopyConfig(analysis.OptimalConfig)
			if cfg.DirectIO != tc.wantDirectIO {
				t.Errorf("DirectIO = %v, want %v", cfg.DirectIO, tc.wantDirectIO)
			}
			if cfg.ForceFlush != tc.wantFlush {
				t.Errorf("ForceFlush = %v, want %v", cfg.ForceFlush, tc.wantFlush)
			}
		})
	}
}

func TestAnalyzeDriveTypeForPath(t *testing.T) {
	prev := detectOpDriveKindFn
	t.Cleanup(func() { detectOpDriveKindFn = prev })

	cases := []struct {
		letter string
		kind   OpDriveKind
		want   string
	}{
		{"D", OpDriveSSD, "Drive D: (SSD)"},
		{"D", OpDriveNVMe, "Drive D: (SSD)"},
		{"C", OpDriveHDD, "Drive C: (HDD)"},
		{"E", OpDriveRemovable, "External Drive E: (USB)"},
		{"Z", OpDriveNetwork, "Network Drive Z: (Network)"},
		{"R", OpDriveRAM, "RAM Drive R: (RAM)"},
		{"F", OpDriveOptical, "Optical Drive F: (Optical)"},
		{"C", OpDriveUnknown, guessDriveTypeByLetter("C")},
		{"D", OpDriveUnknown, guessDriveTypeByLetter("D")},
		{"I", OpDriveUnknown, guessDriveTypeByLetter("I")},
	}

	for _, tc := range cases {
		detectOpDriveKindFn = func(string) OpDriveKind { return tc.kind }
		if got := analyzeDriveTypeForPath(tc.letter, tc.letter+`:\dir`); got != tc.want {
			t.Errorf("%s/%s: got %q, want %q", tc.letter, tc.kind, got, tc.want)
		}
	}
}

func TestSharedClassifyFixedDriveUnchanged(t *testing.T) {
	c := makeStubDriveInfo("C", "NTFS", 512)
	d := makeStubDriveInfo("D", "NTFS", 512)
	if c.DriveType != DriveTypeSSD {
		t.Fatalf("shared classifyFixedDrive(C:) = %s, want SSD", c.DriveType)
	}
	if d.DriveType != DriveTypeHDD {
		t.Fatalf("shared classifyFixedDrive(D:) = %s, want HDD", d.DriveType)
	}
}
