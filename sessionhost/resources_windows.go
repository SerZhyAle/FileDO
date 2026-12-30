//go:build windows

package sessionhost

import (
	"context"
	"errors"
	"fmt"
	"math"
	"strings"
	"time"
	"unsafe"

	"golang.org/x/sys/windows"
)

const (
	// MetricStatusOK marks a successfully sampled host metric.
	MetricStatusOK = "ok"
	// MetricStatusUnknown marks a host metric that could not be reliably read.
	MetricStatusUnknown = "unknown"

	// DefaultCPUSampleWindow is the default interval for SampleCPU.
	DefaultCPUSampleWindow = 250 * time.Millisecond
	// MinCPUSampleWindow is the shortest allowed SampleCPU interval.
	MinCPUSampleWindow = 25 * time.Millisecond
	// MaxCPUSampleWindow is the longest allowed SampleCPU interval.
	MaxCPUSampleWindow = 2 * time.Second

	bytesPerMiB     = uint64(1024 * 1024)
	pdhFormatDouble = 0x00000200
	pdhNewData      = 1
)

var (
	resKernel32                     = windows.NewLazySystemDLL("kernel32.dll")
	resGlobalMemoryStatusEx         = resKernel32.NewProc("GlobalMemoryStatusEx")
	resGetActiveProcessorGroupCount = resKernel32.NewProc("GetActiveProcessorGroupCount")
	resGetSystemTimes               = resKernel32.NewProc("GetSystemTimes")

	resPDH                 = windows.NewLazySystemDLL("pdh.dll")
	resPDHOpen             = resPDH.NewProc("PdhOpenQueryW")
	resPDHClose            = resPDH.NewProc("PdhCloseQuery")
	resPDHAddEnglish       = resPDH.NewProc("PdhAddEnglishCounterW")
	resPDHCollect          = resPDH.NewProc("PdhCollectQueryData")
	resPDHFormattedCounter = resPDH.NewProc("PdhGetFormattedCounterValue")
)

// MemorySample reports host physical memory availability or an explicit
// "unknown" status with an error reason when probing fails.
type MemorySample struct {
	Status         string  `json:"status"`
	AvailableMB    *uint64 `json:"availableMB,omitempty"`
	TotalMB        *uint64 `json:"totalMB,omitempty"`
	AvailableBytes *uint64 `json:"availableBytes,omitempty"`
	TotalBytes     *uint64 `json:"totalBytes,omitempty"`
	Error          string  `json:"error,omitempty"`
}

// CPUSample reports host CPU load over a bounded window or an explicit
// "unknown" status with an error reason when probing fails.
type CPUSample struct {
	Status   string   `json:"status"`
	Percent  *float64 `json:"percent,omitempty"`
	SampleMs *int64   `json:"sampleMs,omitempty"`
	Error    string   `json:"error,omitempty"`
}

// MemoryReader returns a host physical memory reading.
type MemoryReader func() MemorySample

// MemoryFloorError is returned by CheckMemoryFloor when available physical
// memory is below the configured floor or cannot be read while a floor is set.
type MemoryFloorError struct {
	Status          string  `json:"status"`
	AvailableMB     *uint64 `json:"availableMB,omitempty"`
	TotalMB         *uint64 `json:"totalMB,omitempty"`
	MinFreeMemoryMB uint64  `json:"minFreeMemoryMB"`
	Reason          string  `json:"reason"`
}

// Error returns the structured refusal reason.
func (e *MemoryFloorError) Error() string {
	if e == nil {
		return "memory floor check failed"
	}
	return e.Reason
}

// IsMemoryFloorError reports whether err is (or wraps) a *MemoryFloorError.
func IsMemoryFloorError(err error) (*MemoryFloorError, bool) {
	var mfe *MemoryFloorError
	if errors.As(err, &mfe) {
		return mfe, true
	}
	return nil, false
}

// OKMemorySample builds a valid MemorySample from byte counts.
func OKMemorySample(availBytes, totalBytes uint64) MemorySample {
	if totalBytes == 0 {
		return UnknownMemorySample("total physical memory reported as zero")
	}
	if availBytes > totalBytes {
		return UnknownMemorySample(fmt.Sprintf("available physical memory (%d bytes) exceeds total (%d bytes)", availBytes, totalBytes))
	}
	availMB := availBytes / bytesPerMiB
	totalMB := totalBytes / bytesPerMiB
	return MemorySample{
		Status:         MetricStatusOK,
		AvailableMB:    &availMB,
		TotalMB:        &totalMB,
		AvailableBytes: &availBytes,
		TotalBytes:     &totalBytes,
	}
}

// UnknownMemorySample builds an explicit "unknown" MemorySample with no numbers.
func UnknownMemorySample(reason string) MemorySample {
	msg := strings.TrimSpace(reason)
	if msg == "" {
		msg = "physical memory could not be read"
	}
	return MemorySample{
		Status: MetricStatusUnknown,
		Error:  msg,
	}
}

// OKCPUSample builds a valid CPUSample from a percentage in [0, 100].
func OKCPUSample(percent float64, sampled time.Duration) CPUSample {
	if math.IsNaN(percent) || math.IsInf(percent, 0) || percent < 0 || percent > 100 {
		return UnknownCPUSample(fmt.Sprintf("invalid CPU utilization reading: %v", percent))
	}
	p := percent
	ms := sampled.Milliseconds()
	return CPUSample{
		Status:   MetricStatusOK,
		Percent:  &p,
		SampleMs: &ms,
	}
}

// UnknownCPUSample builds an explicit "unknown" CPUSample with no numeric fields.
func UnknownCPUSample(reason string) CPUSample {
	msg := strings.TrimSpace(reason)
	if msg == "" {
		msg = "CPU utilization could not be read"
	}
	return CPUSample{
		Status: MetricStatusUnknown,
		Error:  msg,
	}
}

type resMemoryStatus struct {
	length, load                     uint32
	totalPhysical, availablePhysical uint64
	totalPageFile, availablePageFile uint64
	totalVirtual, availableVirtual   uint64
	availableExtendedVirtual         uint64
}

func readGlobalMemoryStatusEx() (availBytes, totalBytes uint64, err error) {
	if err := resGlobalMemoryStatusEx.Find(); err != nil {
		return 0, 0, fmt.Errorf("locate GlobalMemoryStatusEx: %w", err)
	}
	var mem resMemoryStatus
	mem.length = uint32(unsafe.Sizeof(mem))
	ok, _, callErr := resGlobalMemoryStatusEx.Call(uintptr(unsafe.Pointer(&mem)))
	if ok == 0 {
		return 0, 0, fmt.Errorf("GlobalMemoryStatusEx failed: %w", callErr)
	}
	return mem.availablePhysical, mem.totalPhysical, nil
}

func sampleMemoryWith(readFn func() (availBytes, totalBytes uint64, err error)) MemorySample {
	if readFn == nil {
		return UnknownMemorySample("memory reader is unavailable")
	}
	avail, total, err := readFn()
	if err != nil {
		return UnknownMemorySample(err.Error())
	}
	return OKMemorySample(avail, total)
}

// SampleMemory reads current host physical memory using GlobalMemoryStatusEx.
// Failures return status "unknown" with an explicit error reason.
func SampleMemory() MemorySample {
	return sampleMemoryWith(readGlobalMemoryStatusEx)
}

type resCPUTimes struct{ idle, kernel, user uint64 }

type resPDHValue struct {
	status uint32
	value  float64
}

func clampCPUSampleWindow(window time.Duration) time.Duration {
	if window <= 0 {
		return DefaultCPUSampleWindow
	}
	if window < MinCPUSampleWindow {
		return MinCPUSampleWindow
	}
	if window > MaxCPUSampleWindow {
		return MaxCPUSampleWindow
	}
	return window
}

func cpuWait(ctx context.Context, window time.Duration) error {
	timer := time.NewTimer(window)
	defer timer.Stop()
	select {
	case <-ctx.Done():
		return ctx.Err()
	case <-timer.C:
		return nil
	}
}

func cpuBusyPercent(first, last resCPUTimes) (float64, error) {
	if last.idle < first.idle || last.kernel < first.kernel || last.user < first.user {
		return 0, errors.New("CPU utilization is unavailable: processor times went backwards")
	}
	idle := last.idle - first.idle
	total := (last.kernel - first.kernel) + (last.user - first.user)
	if total == 0 {
		return 0, errors.New("CPU utilization is unavailable: processor times did not move")
	}
	if idle >= total {
		return 0, nil
	}
	return float64(total-idle) / float64(total) * 100, nil
}

func readSystemTimes() (resCPUTimes, error) {
	if err := resGetSystemTimes.Find(); err != nil {
		return resCPUTimes{}, fmt.Errorf("locate GetSystemTimes: %w", err)
	}
	var t resCPUTimes
	ok, _, err := resGetSystemTimes.Call(
		uintptr(unsafe.Pointer(&t.idle)),
		uintptr(unsafe.Pointer(&t.kernel)),
		uintptr(unsafe.Pointer(&t.user)),
	)
	if ok == 0 {
		return resCPUTimes{}, fmt.Errorf("read processor times: %w", err)
	}
	return t, nil
}

func sampleCPUFromSystemTimes(ctx context.Context, window time.Duration) (float64, time.Duration, error) {
	first, err := readSystemTimes()
	if err != nil {
		return 0, 0, err
	}
	start := time.Now()
	if err := cpuWait(ctx, window); err != nil {
		return 0, 0, err
	}
	last, err := readSystemTimes()
	sampled := time.Since(start)
	if err != nil {
		return 0, 0, err
	}
	percent, err := cpuBusyPercent(first, last)
	return percent, sampled, err
}

func sampleCPUFromCounter(ctx context.Context, window time.Duration) (float64, time.Duration, error) {
	if err := resPDHOpen.Find(); err != nil {
		return 0, 0, fmt.Errorf("load Windows CPU performance counters: %w", err)
	}
	if err := resPDHClose.Find(); err != nil {
		return 0, 0, fmt.Errorf("locate PdhCloseQuery: %w", err)
	}
	if err := resPDHAddEnglish.Find(); err != nil {
		return 0, 0, fmt.Errorf("locate PdhAddEnglishCounterW: %w", err)
	}
	if err := resPDHCollect.Find(); err != nil {
		return 0, 0, fmt.Errorf("locate PdhCollectQueryData: %w", err)
	}
	if err := resPDHFormattedCounter.Find(); err != nil {
		return 0, 0, fmt.Errorf("locate PdhGetFormattedCounterValue: %w", err)
	}
	var query, counter uintptr
	status, _, _ := resPDHOpen.Call(0, 0, uintptr(unsafe.Pointer(&query)))
	if uint32(status) != 0 {
		return 0, 0, fmt.Errorf("open CPU performance query: PDH status 0x%08x", uint32(status))
	}
	defer resPDHClose.Call(query)

	path, err := windows.UTF16PtrFromString(`\Processor Information(_Total)\% Processor Time`)
	if err != nil {
		return 0, 0, err
	}
	status, _, _ = resPDHAddEnglish.Call(query, uintptr(unsafe.Pointer(path)), 0, uintptr(unsafe.Pointer(&counter)))
	if uint32(status) != 0 {
		return 0, 0, fmt.Errorf("find total CPU time counter: PDH status 0x%08x", uint32(status))
	}
	status, _, _ = resPDHCollect.Call(query)
	if uint32(status) != 0 {
		return 0, 0, fmt.Errorf("start CPU sample: PDH status 0x%08x", uint32(status))
	}
	start := time.Now()
	if err := cpuWait(ctx, window); err != nil {
		return 0, 0, err
	}
	status, _, _ = resPDHCollect.Call(query)
	sampled := time.Since(start)
	if uint32(status) != 0 {
		return 0, 0, fmt.Errorf("finish CPU sample: PDH status 0x%08x", uint32(status))
	}
	var value resPDHValue
	status, _, _ = resPDHFormattedCounter.Call(counter, pdhFormatDouble, 0, uintptr(unsafe.Pointer(&value)))
	if uint32(status) != 0 || (value.status != 0 && value.status != pdhNewData) || math.IsNaN(value.value) || math.IsInf(value.value, 0) || value.value < 0 || value.value > 100 {
		return 0, 0, fmt.Errorf("CPU utilization is unavailable: PDH status 0x%08x, data status 0x%08x", uint32(status), value.status)
	}
	return value.value, sampled, nil
}

func sampleCPUWith(ctx context.Context, window time.Duration, sampleFn func(context.Context, time.Duration) (float64, time.Duration, error)) CPUSample {
	if ctx == nil {
		ctx = context.Background()
	}
	if err := ctx.Err(); err != nil {
		return UnknownCPUSample(err.Error())
	}
	if sampleFn == nil {
		return UnknownCPUSample("CPU sampler is unavailable")
	}
	w := clampCPUSampleWindow(window)
	percent, sampled, err := sampleFn(ctx, w)
	if err != nil {
		return UnknownCPUSample(err.Error())
	}
	return OKCPUSample(percent, sampled)
}

// SampleCPU measures host CPU utilization over a bounded window using
// GetSystemTimes on single-group hosts and PDH on multi-group hosts.
// Any probe failure or cancellation returns status "unknown".
func SampleCPU(ctx context.Context, window time.Duration) CPUSample {
	sample := sampleCPUFromSystemTimes
	if resGetActiveProcessorGroupCount.Find() == nil {
		if groups, _, _ := resGetActiveProcessorGroupCount.Call(); uint16(groups) != 1 {
			sample = sampleCPUFromCounter
		}
	}
	return sampleCPUWith(ctx, window, sample)
}

// CheckMemoryFloor enforces minFreeMB using reader (defaults to SampleMemory).
// When minFreeMB is 0, the check is disabled and returns nil.
// When physical memory cannot be read while a floor is set, it refuses with
// status "unknown".
func CheckMemoryFloor(minFreeMB uint64, reader MemoryReader) error {
	if minFreeMB == 0 {
		return nil
	}
	if reader == nil {
		reader = SampleMemory
	}
	sample := reader()
	if sample.Status != MetricStatusOK || sample.AvailableMB == nil || sample.TotalMB == nil {
		reason := strings.TrimSpace(sample.Error)
		if reason == "" {
			reason = "physical memory could not be read"
		}
		return &MemoryFloorError{
			Status:          MetricStatusUnknown,
			MinFreeMemoryMB: minFreeMB,
			Reason:          fmt.Sprintf("cannot verify free memory floor (%d MB): %s", minFreeMB, reason),
		}
	}
	avail := *sample.AvailableMB
	total := *sample.TotalMB
	if avail < minFreeMB {
		return &MemoryFloorError{
			Status:          "below-floor",
			AvailableMB:     &avail,
			TotalMB:         &total,
			MinFreeMemoryMB: minFreeMB,
			Reason:          fmt.Sprintf("available physical memory %d MB of %d MB is below floor %d MB", avail, total, minFreeMB),
		}
	}
	return nil
}
