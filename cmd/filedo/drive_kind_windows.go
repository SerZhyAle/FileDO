//go:build windows

package main

import (
	"path/filepath"
	"runtime"
	"strings"
	"sync"

	"filedo/fsx"

	"golang.org/x/sys/windows"
)

// OpDriveKind classifies a storage target by its real I/O concurrency profile
// so parallel operations speed up NVMe/SSD/RAM/network paths without thrashing
// rotating disks or slow removable flash.
type OpDriveKind int

const (
	OpDriveUnknown OpDriveKind = iota
	OpDriveNVMe
	OpDriveSSD
	OpDriveRAM
	OpDriveNetwork
	OpDriveHDD
	OpDriveRemovable
	OpDriveOptical
)

func (k OpDriveKind) String() string {
	switch k {
	case OpDriveNVMe:
		return "NVMe"
	case OpDriveSSD:
		return "SSD"
	case OpDriveRAM:
		return "RAM"
	case OpDriveNetwork:
		return "Network"
	case OpDriveHDD:
		return "HDD"
	case OpDriveRemovable:
		return "Removable"
	case OpDriveOptical:
		return "Optical"
	default:
		return "Unknown"
	}
}

// OpWorkload selects the worker-sizing policy for a specific phase of work.
type OpWorkload int

const (
	WorkloadCPURead OpWorkload = iota
	WorkloadMetadataWalk
	WorkloadWriteModify
	WorkloadBackupCPU
)

// Storage property constants not already declared in drive_health_windows.go / vdisk_disk_windows.go.
const (
	storagePropertyDeviceSeekPenalty = 7

	busTypeSpaces = 16
	busTypeNVMe   = 17
	busTypeSCM    = 18
)

var (
	// detectOpDriveKindFn is a test seam allowing unit tests to pin drive kinds deterministically.
	detectOpDriveKindFn = detectOpDriveKindReal
	// volumePathNameFn is a test seam for per-path VolumePathName caching tests.
	volumePathNameFn = fsx.VolumePathName
	opDriveKindCache sync.Map // uppercase volume root -> OpDriveKind
	opVolPathCache   struct {
		sync.Mutex
		byPath map[string]string // uppercase abs path -> volume root
	}
)

const opVolPathCacheLimit = 4096

func cachedVolumePathName(abs string) (string, error) {
	key := strings.ToUpper(abs)
	opVolPathCache.Lock()
	if vol, ok := opVolPathCache.byPath[key]; ok {
		opVolPathCache.Unlock()
		return vol, nil
	}
	opVolPathCache.Unlock()

	volRoot, err := volumePathNameFn(abs)
	if err != nil || volRoot == "" {
		return volRoot, err
	}
	opVolPathCache.Lock()
	if opVolPathCache.byPath == nil || len(opVolPathCache.byPath) >= opVolPathCacheLimit {
		opVolPathCache.byPath = make(map[string]string)
	}
	opVolPathCache.byPath[key] = volRoot
	opVolPathCache.Unlock()
	return volRoot, nil
}

// detectOpDriveKind classifies the storage backing path without requiring elevation.
func detectOpDriveKind(path string) OpDriveKind {
	return detectOpDriveKindFn(path)
}

func detectOpDriveKindReal(path string) OpDriveKind {
	p := strings.TrimSpace(path)
	if p == "" {
		return OpDriveUnknown
	}
	if strings.HasPrefix(p, `\\?\UNC\`) || strings.HasPrefix(p, `\\?\unc\`) {
		return OpDriveNetwork
	}
	if (strings.HasPrefix(p, `\\`) || strings.HasPrefix(p, "//")) && !strings.HasPrefix(p, `\\?\`) && !strings.HasPrefix(p, `\\.\`) {
		return OpDriveNetwork
	}

	abs := p
	if a, err := filepath.Abs(p); err == nil {
		abs = a
	}
	volRoot, err := cachedVolumePathName(abs)
	if err != nil || volRoot == "" {
		if letter := healthDriveLetter(abs); letter != 0 {
			volRoot = string(letter) + `:\`
		}
	}
	if volRoot == "" {
		return OpDriveUnknown
	}
	if strings.HasPrefix(volRoot, `\\`) || strings.HasPrefix(volRoot, "//") {
		if !strings.HasPrefix(volRoot, `\\?\`) {
			return OpDriveNetwork
		}
	}

	cacheKey := strings.ToUpper(volRoot)
	if v, ok := opDriveKindCache.Load(cacheKey); ok {
		return v.(OpDriveKind)
	}

	kind := probeVolumeDriveKind(volRoot)
	opDriveKindCache.Store(cacheKey, kind)
	return kind
}

func probeVolumeDriveKind(volRoot string) OpDriveKind {
	ptr, err := windows.UTF16PtrFromString(volRoot)
	if err != nil {
		return OpDriveUnknown
	}
	switch windows.GetDriveType(ptr) {
	case windows.DRIVE_REMOTE:
		return OpDriveNetwork
	case windows.DRIVE_RAMDISK:
		return OpDriveRAM
	case windows.DRIVE_CDROM:
		return OpDriveOptical
	case windows.DRIVE_REMOVABLE:
		return OpDriveRemovable
	case windows.DRIVE_FIXED:
		return probeFixedDriveKind(volRoot)
	default:
		return OpDriveUnknown
	}
}

func probeFixedDriveKind(volRoot string) OpDriveKind {
	letter := healthDriveLetter(volRoot)
	if letter == 0 {
		return OpDriveUnknown
	}

	volDev := `\\.\` + string(letter) + ":"
	h, err := vdOpen0(volDev)
	var physHandle windows.Handle
	if err != nil {
		if diskNum, derr := resolvePhysicalDriveNumber(letter); derr == nil && diskNum >= 0 {
			physHandle, _ = vdOpen0(formatPhysicalDrivePath(diskNum))
			h = physHandle
		}
	} else {
		defer windows.CloseHandle(h)
	}
	if physHandle != 0 {
		defer windows.CloseHandle(physHandle)
	}
	if h == 0 {
		return OpDriveUnknown
	}

	var bus uint32
	if desc, derr := vdStorageProperty(h, storagePropertyDeviceProperty, 4096); derr == nil && len(desc) >= 32 {
		removable := desc[10] != 0
		bus = le32(desc, 28)
		if removable || bus == busTypeUSB || bus == busTypeSD || bus == busTypeMMC {
			return OpDriveRemovable
		}
		if bus == busTypeNVMe || bus == busTypeSCM {
			return OpDriveNVMe
		}
	}

	// Query seek penalty on the volume handle first, then fall back to PhysicalDriveN.
	if sp, serr := vdStorageProperty(h, storagePropertyDeviceSeekPenalty, 32); serr == nil && len(sp) >= 9 {
		if sp[8] != 0 {
			return OpDriveHDD
		}
		return OpDriveSSD
	}
	if physHandle == 0 {
		if n, derr := resolvePhysicalDriveNumber(letter); derr == nil && n >= 0 {
			if ph, perr := vdOpen0(formatPhysicalDrivePath(n)); perr == nil {
				defer windows.CloseHandle(ph)
				if sp, serr := vdStorageProperty(ph, storagePropertyDeviceSeekPenalty, 32); serr == nil && len(sp) >= 9 {
					if sp[8] != 0 {
						return OpDriveHDD
					}
					return OpDriveSSD
				}
			}
		}
	}

	if bus == busTypeVirtual || bus == busTypeFileBackedVirtual || bus == busTypeSpaces {
		return OpDriveSSD
	}
	return OpDriveUnknown
}

func formatPhysicalDrivePath(diskNum int) string {
	// Avoid fmt import just for one small formatting helper.
	if diskNum < 10 {
		return `\\.\PhysicalDrive` + string(rune('0'+diskNum))
	}
	var buf [20]byte
	i := len(buf)
	n := diskNum
	for n > 0 {
		i--
		buf[i] = byte('0' + n%10)
		n /= 10
	}
	return `\\.\PhysicalDrive` + string(buf[i:])
}

func clampWorkers(v, lo, hi int) int {
	if v < lo {
		v = lo
	}
	if v > hi {
		v = hi
	}
	if v < 1 {
		return 1
	}
	return v
}

// workersForDriveKind returns the recommended worker count for a drive kind and workload.
func workersForDriveKind(kind OpDriveKind, workload OpWorkload, numCPU int) int {
	if isBackgroundMode() {
		return 1
	}
	if numCPU < 1 {
		numCPU = 1
	}
	if isTurboMode() {
		return workersForDriveKindTurbo(kind, workload, numCPU)
	}
	if workload == WorkloadBackupCPU {
		switch kind {
		case OpDriveHDD, OpDriveRemovable, OpDriveOptical:
			return clampWorkers(numCPU/2, 1, 4)
		default:
			return clampWorkers(numCPU, 1, 8)
		}
	}

	switch kind {
	case OpDriveNVMe, OpDriveRAM:
		switch workload {
		case WorkloadCPURead:
			return clampWorkers(numCPU, 2, 16)
		case WorkloadMetadataWalk:
			return clampWorkers(numCPU, 2, 8)
		case WorkloadWriteModify:
			return clampWorkers(numCPU/2, 2, 8)
		}
	case OpDriveSSD:
		switch workload {
		case WorkloadCPURead:
			return clampWorkers(numCPU, 2, 8)
		case WorkloadMetadataWalk:
			return clampWorkers(numCPU/2, 2, 8)
		case WorkloadWriteModify:
			return clampWorkers(numCPU/2, 2, 4)
		}
	case OpDriveNetwork:
		switch workload {
		case WorkloadCPURead, WorkloadMetadataWalk:
			return 4
		case WorkloadWriteModify:
			return 2
		}
	case OpDriveHDD, OpDriveRemovable, OpDriveOptical:
		return 1
	case OpDriveUnknown:
		switch workload {
		case WorkloadCPURead:
			return clampWorkers(numCPU/2, 1, 4)
		case WorkloadMetadataWalk:
			return 2
		case WorkloadWriteModify:
			return 1
		}
	}
	return 1
}

func workersForDriveKindTurbo(kind OpDriveKind, workload OpWorkload, numCPU int) int {
	if workload == WorkloadBackupCPU {
		switch kind {
		case OpDriveHDD, OpDriveRemovable, OpDriveOptical:
			return clampWorkers(numCPU, 2, 16)
		default:
			return clampWorkers(numCPU*2, 4, 32)
		}
	}

	switch kind {
	case OpDriveNVMe, OpDriveRAM:
		switch workload {
		case WorkloadCPURead:
			return clampWorkers(numCPU*2, 4, 32)
		case WorkloadMetadataWalk:
			return clampWorkers(numCPU*2, 4, 24)
		case WorkloadWriteModify:
			return clampWorkers(numCPU, 4, 16)
		}
	case OpDriveSSD:
		switch workload {
		case WorkloadCPURead:
			return clampWorkers(numCPU*2, 4, 24)
		case WorkloadMetadataWalk:
			return clampWorkers(numCPU, 4, 16)
		case WorkloadWriteModify:
			return clampWorkers(numCPU, 2, 12)
		}
	case OpDriveNetwork:
		switch workload {
		case WorkloadCPURead, WorkloadMetadataWalk:
			return 8
		case WorkloadWriteModify:
			return 4
		}
	case OpDriveHDD, OpDriveRemovable, OpDriveOptical:
		return 1
	case OpDriveUnknown:
		switch workload {
		case WorkloadCPURead:
			return clampWorkers(numCPU, 2, 12)
		case WorkloadMetadataWalk:
			return 4
		case WorkloadWriteModify:
			return 2
		}
	}
	return 1
}

// workersForPaths returns the most conservative worker count across all supplied paths.
func workersForPaths(workload OpWorkload, paths ...string) int {
	if k := activeBenchKnobs(); k != nil {
		if k.PerSizeClass == benchSizeSequential {
			return 1
		}
		if k.Workers > 0 {
			return k.Workers
		}
	}
	cpus := runtime.NumCPU()
	best := 0
	for _, p := range paths {
		if strings.TrimSpace(p) == "" {
			continue
		}
		w := workersForDriveKind(detectOpDriveKind(p), workload, cpus)
		if best == 0 || w < best {
			best = w
		}
	}
	if best <= 0 {
		return workersForDriveKind(OpDriveUnknown, workload, cpus)
	}
	return best
}

// workersPairForPaths returns the most conservative worker counts for two workloads
// while probing each supplied path's drive kind only once.
func workersPairForPaths(w1, w2 OpWorkload, paths ...string) (int, int) {
	if k := activeBenchKnobs(); k != nil {
		if k.PerSizeClass == benchSizeSequential {
			return 1, 1
		}
		if k.Workers > 0 {
			return k.Workers, k.Workers
		}
	}
	cpus := runtime.NumCPU()
	best1, best2 := 0, 0
	for _, p := range paths {
		if strings.TrimSpace(p) == "" {
			continue
		}
		kind := detectOpDriveKind(p)
		n1 := workersForDriveKind(kind, w1, cpus)
		n2 := workersForDriveKind(kind, w2, cpus)
		if best1 == 0 || n1 < best1 {
			best1 = n1
		}
		if best2 == 0 || n2 < best2 {
			best2 = n2
		}
	}
	if best1 <= 0 {
		best1 = workersForDriveKind(OpDriveUnknown, w1, cpus)
	}
	if best2 <= 0 {
		best2 = workersForDriveKind(OpDriveUnknown, w2, cpus)
	}
	return best1, best2
}
