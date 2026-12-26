//go:build windows && (amd64 || arm64)

package syswatch

import (
	"errors"
	"fmt"
	"runtime"
	"unsafe"

	"filedo/histstore"

	"golang.org/x/sys/windows"
)

var (
	procGetPerformanceInfo = windows.NewLazySystemDLL("psapi.dll").NewProc("GetPerformanceInfo")
	procGetSystemTimes     = windows.NewLazySystemDLL("kernel32.dll").NewProc("GetSystemTimes")
)

// performanceInformation is PERFORMANCE_INFORMATION. The counts are in pages.
type performanceInformation struct {
	cb                                                                     uint32
	commitTotal, commitLimit, commitPeak, physicalTotal, physicalAvailable uintptr
	systemCache, kernelTotal, kernelPaged, kernelNonpaged, pageSize        uintptr
	handleCount, processCount, threadCount                                 uint32
}

// Sampler makes one load line per call. It keeps the listing buffer between samples and
// what the previous sample says of each process. It is not safe for concurrent use.
type Sampler struct {
	buf  []uint64
	st   loadState
	ncpu int
}

// NewSampler returns a sampler that has not taken a sample yet. The first line has no
// earlier sample to measure from: its processor use counts from boot and from each start.
func NewSampler() *Sampler { return &Sampler{ncpu: runtime.NumCPU()} }

// Sample takes one listing of the processes, the processor times and the memory at now
// (Unix ms) and returns it as a load line. No handle to any process is opened.
func (s *Sampler) Sample(now int64) (histstore.Line, error) {
	cur, err := listLoad(&s.buf)
	if err != nil {
		return histstore.Line{}, err
	}
	sys, err := systemTimes()
	if err != nil {
		return histstore.Line{}, err
	}
	mem, err := memoryNow()
	if err != nil {
		return histstore.Line{}, err
	}
	return histstore.Line{K: histstore.KindLoad, T: now, Sample: build(now, mem, sys, cur, &s.st, s.ncpu)}, nil
}

// listLoad asks once for all processes into the buffer, which grows when Windows asks for
// more and then stays that big.
func listLoad(buf *[]uint64) ([]loadProc, error) {
	if len(*buf) == 0 {
		*buf = make([]uint64, 1<<17) // 1 MB
	}
	for range 6 {
		size := uint32(len(*buf) * 8)
		var need uint32
		// uint64 slots: the structures in the buffer must be aligned.
		err := windows.NtQuerySystemInformation(windows.SystemProcessInformation, unsafe.Pointer(&(*buf)[0]), size, &need)
		if errors.Is(err, windows.STATUS_INFO_LENGTH_MISMATCH) {
			grow := max(need, size) + 256<<10
			*buf = make([]uint64, (grow+7)/8)
			continue
		}
		if err != nil {
			return nil, fmt.Errorf("syswatch: sample processes: %w", err)
		}
		var all []loadProc
		for at := unsafe.Pointer(&(*buf)[0]); ; {
			p := (*windows.SYSTEM_PROCESS_INFORMATION)(at)
			if p.UniqueProcessID != 0 {
				// CreateTime goes through unixMs like the start times of the watcher, so one
				// process has the same start in both.
				all = append(all, loadProc{
					loadKey: loadKey{pid: uint32(p.UniqueProcessID), start: unixMs(p.CreateTime)},
					name:    p.ImageName.String(),
					private: uint64(p.PrivatePageCount),
					working: uint64(p.WorkingSetSize),
					cpuTime: uint64(p.UserTime + p.KernelTime),
				})
			}
			if p.NextEntryOffset == 0 {
				return all, nil
			}
			at = unsafe.Add(at, p.NextEntryOffset)
		}
	}
	return nil, errors.New("syswatch: the list of processes keeps growing")
}

// systemTimes returns the processor times of the computer since boot.
func systemTimes() (loadSys, error) {
	var idle, kernel, user windows.Filetime
	r, _, err := procGetSystemTimes.Call(uintptr(unsafe.Pointer(&idle)), uintptr(unsafe.Pointer(&kernel)), uintptr(unsafe.Pointer(&user)))
	if r == 0 {
		return loadSys{}, fmt.Errorf("syswatch: GetSystemTimes: %w", err)
	}
	ft := func(f windows.Filetime) uint64 { return uint64(f.HighDateTime)<<32 | uint64(f.LowDateTime) }
	return loadSys{idle: ft(idle), kernel: ft(kernel), user: ft(user)}, nil
}

// memoryNow returns the physical memory and the commit charge of the computer.
func memoryNow() (loadMem, error) {
	var pi performanceInformation
	pi.cb = uint32(unsafe.Sizeof(pi))
	r, _, err := procGetPerformanceInfo.Call(uintptr(unsafe.Pointer(&pi)), uintptr(pi.cb))
	if r == 0 {
		return loadMem{}, fmt.Errorf("syswatch: GetPerformanceInfo: %w", err)
	}
	page := uint64(pi.pageSize)
	return loadMem{
		total:  uint64(pi.physicalTotal) * page,
		avail:  uint64(pi.physicalAvailable) * page,
		commit: uint64(pi.commitTotal) * page,
		limit:  uint64(pi.commitLimit) * page,
	}, nil
}
