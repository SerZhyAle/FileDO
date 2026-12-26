//go:build windows

package procinfo

import (
	"context"
	"errors"
	"fmt"
	"sync"
	"unsafe"

	"golang.org/x/sys/windows"
)

// HostMemoryInfo is the memory state of the machine. A figure whose source
// failed or was refused is nil (and left out of JSON), never zero.
type HostMemoryInfo struct {
	TotalPhysicalBytes     *uint64 `json:"totalPhysicalBytes,omitempty"`
	AvailablePhysicalBytes *uint64 `json:"availablePhysicalBytes,omitempty"`
	LoadPercent            *uint32 `json:"loadPercent,omitempty"`

	CommitTotalBytes     *uint64 `json:"commitTotalBytes,omitempty"`
	CommitLimitBytes     *uint64 `json:"commitLimitBytes,omitempty"`
	CommitAvailableBytes *uint64 `json:"commitAvailableBytes,omitempty"`
	CommitPeakBytes      *uint64 `json:"commitPeakBytes,omitempty"`

	KernelPagedBytes    *uint64 `json:"kernelPagedBytes,omitempty"`
	KernelNonPagedBytes *uint64 `json:"kernelNonPagedBytes,omitempty"`
	SystemCacheBytes    *uint64 `json:"systemCacheBytes,omitempty"`

	ProcessCount *uint32 `json:"processCount,omitempty"`
	ThreadCount  *uint32 `json:"threadCount,omitempty"`
	HandleCount  *uint32 `json:"handleCount,omitempty"`

	// PageFileTotals is nil when the page files could not be listed; a machine
	// without a page file has totals of zero and no entry in PageFiles.
	PageFiles      []PageFile      `json:"pageFiles,omitempty"`
	PageFileTotals *PageFileTotals `json:"pageFileTotals,omitempty"`
}

// PageFile is the real use of one page file.
type PageFile struct {
	Path       string `json:"path"`
	SizeBytes  uint64 `json:"sizeBytes"`
	InUseBytes uint64 `json:"inUseBytes"`
	PeakBytes  uint64 `json:"peakBytes"`
}

// PageFileTotals sums every page file.
type PageFileTotals struct {
	SizeBytes  uint64 `json:"sizeBytes"`
	InUseBytes uint64 `json:"inUseBytes"`
	PeakBytes  uint64 `json:"peakBytes"`
}

type memoryStatusEx struct {
	Length               uint32
	MemoryLoad           uint32
	TotalPhys            uint64
	AvailPhys            uint64
	TotalPageFile        uint64
	AvailPageFile        uint64
	TotalVirtual         uint64
	AvailVirtual         uint64
	AvailExtendedVirtual uint64
}

// performanceInformation is PERFORMANCE_INFORMATION; the memory figures are in
// pages of PageSize bytes.
type performanceInformation struct {
	CB                uint32
	CommitTotal       uintptr
	CommitLimit       uintptr
	CommitPeak        uintptr
	PhysicalTotal     uintptr
	PhysicalAvailable uintptr
	SystemCache       uintptr
	KernelTotal       uintptr
	KernelPaged       uintptr
	KernelNonpaged    uintptr
	PageSize          uintptr
	HandleCount       uint32
	ProcessCount      uint32
	ThreadCount       uint32
}

// enumPageFileInformation is ENUM_PAGE_FILE_INFORMATION; sizes are in pages.
type enumPageFileInformation struct {
	CB         uint32
	Reserved   uint32
	TotalSize  uintptr
	TotalInUse uintptr
	PeakUsage  uintptr
}

var (
	globalMemoryStatusEx = windows.NewLazySystemDLL("kernel32.dll").NewProc("GlobalMemoryStatusEx")
	getPerformanceInfo   = windows.NewLazySystemDLL("kernel32.dll").NewProc("K32GetPerformanceInfo")
	enumPageFiles        = windows.NewLazySystemDLL("kernel32.dll").NewProc("K32EnumPageFilesW")
)

// memorySources are the three system calls behind HostMemory.
type memorySources struct {
	status      func() (memoryStatusEx, error)
	performance func() (performanceInformation, error)
	// pageFiles answers in pages.
	pageFiles func() ([]PageFile, error)
}

// HostMemory reads the memory state of the machine. When a source fails, the
// result holds what the others told and the error names the failed reading; the
// result is nil only when ctx is done.
func HostMemory(ctx context.Context) (*HostMemoryInfo, error) {
	if err := ctx.Err(); err != nil {
		return nil, err
	}
	return readHostMemory(memorySources{readMemoryStatus, readPerformance, readPageFiles})
}

func readHostMemory(src memorySources) (*HostMemoryInfo, error) {
	info := &HostMemoryInfo{}
	var failed []error

	if s, err := src.status(); err != nil {
		failed = append(failed, fmt.Errorf("physical memory: %w", err))
	} else {
		info.TotalPhysicalBytes, info.AvailablePhysicalBytes, info.LoadPercent = &s.TotalPhys, &s.AvailPhys, &s.MemoryLoad
	}

	// The page files are told in pages too, so they need this even when the
	// performance figures fail.
	pageSize := uint64(windows.Getpagesize())
	if p, err := src.performance(); err != nil {
		failed = append(failed, fmt.Errorf("commit, kernel pools and system totals: %w", err))
	} else {
		pageSize = uint64(p.PageSize)
		size := func(pages uintptr) *uint64 {
			v := uint64(pages) * pageSize
			return &v
		}
		info.CommitTotalBytes = size(p.CommitTotal)
		info.CommitLimitBytes = size(p.CommitLimit)
		info.CommitPeakBytes = size(p.CommitPeak)
		var free uintptr
		if p.CommitLimit > p.CommitTotal {
			free = p.CommitLimit - p.CommitTotal
		}
		info.CommitAvailableBytes = size(free)
		info.KernelPagedBytes = size(p.KernelPaged)
		info.KernelNonPagedBytes = size(p.KernelNonpaged)
		info.SystemCacheBytes = size(p.SystemCache)
		info.ProcessCount, info.ThreadCount, info.HandleCount = &p.ProcessCount, &p.ThreadCount, &p.HandleCount
	}

	if files, err := src.pageFiles(); err != nil {
		failed = append(failed, fmt.Errorf("page files: %w", err))
	} else {
		totals := &PageFileTotals{}
		for _, f := range files {
			f.SizeBytes *= pageSize
			f.InUseBytes *= pageSize
			f.PeakBytes *= pageSize
			totals.SizeBytes += f.SizeBytes
			totals.InUseBytes += f.InUseBytes
			totals.PeakBytes += f.PeakBytes
			info.PageFiles = append(info.PageFiles, f)
		}
		info.PageFileTotals = totals
	}
	return info, errors.Join(failed...)
}

func readMemoryStatus() (memoryStatusEx, error) {
	var s memoryStatusEx
	if err := globalMemoryStatusEx.Find(); err != nil {
		return s, err
	}
	s.Length = uint32(unsafe.Sizeof(s))
	if ok, _, err := globalMemoryStatusEx.Call(uintptr(unsafe.Pointer(&s))); ok == 0 {
		return s, err
	}
	return s, nil
}

func readPerformance() (performanceInformation, error) {
	var p performanceInformation
	if err := getPerformanceInfo.Find(); err != nil {
		return p, err
	}
	p.CB = uint32(unsafe.Sizeof(p))
	if ok, _, err := getPerformanceInfo.Call(uintptr(unsafe.Pointer(&p)), uintptr(p.CB)); ok == 0 {
		return p, err
	}
	return p, nil
}

// The callback is made once: Go never frees one and allows only a fixed number.
var (
	pageFileMu       sync.Mutex
	pageFileFound    []PageFile
	pageFileCallback = sync.OnceValue(func() uintptr {
		return windows.NewCallback(func(_ uintptr, info *enumPageFileInformation, name *uint16) uintptr {
			pageFileFound = append(pageFileFound, PageFile{
				Path:       windows.UTF16PtrToString(name),
				SizeBytes:  uint64(info.TotalSize),
				InUseBytes: uint64(info.TotalInUse),
				PeakBytes:  uint64(info.PeakUsage),
			})
			return 1
		})
	})
)

func readPageFiles() ([]PageFile, error) {
	if err := enumPageFiles.Find(); err != nil {
		return nil, err
	}
	pageFileMu.Lock()
	defer pageFileMu.Unlock()
	pageFileFound = nil
	if ok, _, err := enumPageFiles.Call(pageFileCallback(), 0); ok == 0 {
		return nil, err
	}
	return pageFileFound, nil
}
