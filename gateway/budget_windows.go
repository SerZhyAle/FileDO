//go:build windows

package gateway

import (
	"context"
	"fmt"
	"runtime"
	"runtime/debug"
	"sort"
	"sync"
	"time"
	"unsafe"

	"golang.org/x/sys/windows"
)

// PressureLevel classifies current memory usage relative to the soft budget.
type PressureLevel string

const (
	// PressureNormal means memory usage is below the elevated threshold.
	PressureNormal PressureLevel = "normal"
	// PressureElevated means memory usage crossed the soft elevated threshold.
	PressureElevated PressureLevel = "elevated"
	// PressureHigh means memory usage crossed the pressure threshold.
	PressureHigh PressureLevel = "pressure"

	defaultElevatedRatio = 0.75
	defaultPressureRatio = 0.90
	defaultLimitRatio    = 0.85
	bytesPerMiB          = uint64(1024 * 1024)
)

var lazyGetProcessMemoryInfo = sync.OnceValue(func() *windows.LazyProc {
	return windows.NewLazySystemDLL("kernel32.dll").NewProc("K32GetProcessMemoryInfo")
})

type processMemoryCountersEx struct {
	CB                         uint32
	PageFaultCount             uint32
	PeakWorkingSetSize         uintptr
	WorkingSetSize             uintptr
	QuotaPeakPagedPoolUsage    uintptr
	QuotaPagedPoolUsage        uintptr
	QuotaPeakNonPagedPoolUsage uintptr
	QuotaNonPagedPoolUsage     uintptr
	PagefileUsage              uintptr
	PeakPagefileUsage          uintptr
	PrivateUsage               uintptr
}

// MemorySample holds a point-in-time reading of OS and Go runtime memory.
type MemorySample struct {
	PrivateBytes        uint64
	WorkingSetBytes     uint64
	PeakWorkingSetBytes uint64
	HeapAllocBytes      uint64
	HeapInuseBytes      uint64
	HeapSysBytes        uint64
	NumGC               uint32
	SampledAt           time.Time
}

// EffectiveBytes returns the primary byte count evaluated against the soft budget.
func (s MemorySample) EffectiveBytes() uint64 {
	if s.PrivateBytes > 0 {
		return s.PrivateBytes
	}
	if s.WorkingSetBytes > 0 {
		return s.WorkingSetBytes
	}
	return s.HeapSysBytes
}

// MemorySnapshot is the JSON-serializable status view of process memory vs budget.
type MemorySnapshot struct {
	WorkingSetMB     uint64        `json:"workingSetMB"`
	PrivateMB        uint64        `json:"privateMB"`
	HeapAllocMB      uint64        `json:"heapAllocMB"`
	BudgetMB         int           `json:"budgetMB"`
	PressureLevel    PressureLevel `json:"pressureLevel"`
	TrimCount        uint64        `json:"trimCount"`
	ElevatedCount    uint64        `json:"elevatedCount,omitempty"`
	PressureCount    uint64        `json:"pressureCount,omitempty"`
	TotalEvicted     uint64        `json:"totalEvicted,omitempty"`
	MemoryLimitBytes int64         `json:"memoryLimitBytes,omitempty"`
}

// SampleProcessMemory reads current process memory via K32GetProcessMemoryInfo
// and runtime.ReadMemStats.
func SampleProcessMemory() (MemorySample, error) {
	proc := lazyGetProcessMemoryInfo()
	if err := proc.Find(); err != nil {
		return MemorySample{}, fmt.Errorf("locate K32GetProcessMemoryInfo: %w", err)
	}
	var c processMemoryCountersEx
	c.CB = uint32(unsafe.Sizeof(c))
	ok, _, err := proc.Call(uintptr(windows.CurrentProcess()), uintptr(unsafe.Pointer(&c)), uintptr(c.CB))
	if ok == 0 {
		return MemorySample{}, fmt.Errorf("K32GetProcessMemoryInfo failed: %w", err)
	}
	var ms runtime.MemStats
	runtime.ReadMemStats(&ms)
	return MemorySample{
		PrivateBytes:        uint64(c.PrivateUsage),
		WorkingSetBytes:     uint64(c.WorkingSetSize),
		PeakWorkingSetBytes: uint64(c.PeakWorkingSetSize),
		HeapAllocBytes:      ms.HeapAlloc,
		HeapInuseBytes:      ms.HeapInuse,
		HeapSysBytes:        ms.HeapSys,
		NumGC:               ms.NumGC,
		SampledAt:           time.Now(),
	}, nil
}

// TrimFunc trims cached memory or idle resources under elevated/pressure states
// and returns how many entries or workers were evicted.
type TrimFunc func(level PressureLevel) (evicted int, err error)

// BudgetOptions configures a BudgetController.
type BudgetOptions struct {
	BudgetMB         int
	ElevatedRatio    float64
	PressureRatio    float64
	LimitRatio       float64
	ApplyMemoryLimit bool
	Sampler          func() (MemorySample, error)
	SetMemoryLimit   func(int64) int64
}

type registeredTrimmer struct {
	id       uint64
	name     string
	priority int
	fn       TrimFunc
}

// BudgetController samples process memory, tracks pressure transitions, applies
// Go's soft memory limit when enabled, and invokes registered trim callbacks in
// deterministic (priority asc, registration order asc) order.
type BudgetController struct {
	budgetMB      int
	budgetBytes   uint64
	elevatedRatio float64
	pressureRatio float64
	sampler       func() (MemorySample, error)
	setLimit      func(int64) int64

	limitApplied bool
	appliedLimit int64
	prevLimit    int64
	closeOnce    sync.Once

	mu       sync.Mutex
	nextID   uint64
	trimmers []registeredTrimmer
	snapshot MemorySnapshot
}

// NewBudgetController builds a BudgetController clamping BudgetMB to
// [MinMemoryBudgetMB, MaxMemoryBudgetMB].
func NewBudgetController(opts BudgetOptions) *BudgetController {
	budgetMB := opts.BudgetMB
	if budgetMB <= 0 {
		budgetMB = DefaultMemoryBudgetMB
	}
	if budgetMB < MinMemoryBudgetMB {
		budgetMB = MinMemoryBudgetMB
	}
	if budgetMB > MaxMemoryBudgetMB {
		budgetMB = MaxMemoryBudgetMB
	}

	elevated := opts.ElevatedRatio
	if elevated <= 0 || elevated >= 1 {
		elevated = defaultElevatedRatio
	}
	pressure := opts.PressureRatio
	if pressure <= elevated || pressure > 1 {
		pressure = defaultPressureRatio
		if pressure <= elevated {
			pressure = elevated + (1-elevated)/2
		}
	}
	limitRatio := opts.LimitRatio
	if limitRatio <= 0 {
		limitRatio = defaultLimitRatio
	}
	if limitRatio < 0.5 {
		limitRatio = 0.5
	}
	if limitRatio > 1.0 {
		limitRatio = 1.0
	}

	sampler := opts.Sampler
	if sampler == nil {
		sampler = SampleProcessMemory
	}
	setLimit := opts.SetMemoryLimit
	if setLimit == nil {
		setLimit = debug.SetMemoryLimit
	}

	budgetBytes := uint64(budgetMB) * bytesPerMiB
	bc := &BudgetController{
		budgetMB:      budgetMB,
		budgetBytes:   budgetBytes,
		elevatedRatio: elevated,
		pressureRatio: pressure,
		sampler:       sampler,
		setLimit:      setLimit,
		snapshot: MemorySnapshot{
			BudgetMB:      budgetMB,
			PressureLevel: PressureNormal,
		},
	}
	if opts.ApplyMemoryLimit {
		limit := int64(float64(budgetBytes) * limitRatio)
		bc.prevLimit = setLimit(limit)
		bc.appliedLimit = limit
		bc.limitApplied = true
		bc.snapshot.MemoryLimitBytes = limit
	}
	return bc
}

// RegisterTrimmer registers fn to run when pressure is elevated or high. Lower
// priority values execute first; ties break by registration order.
func (bc *BudgetController) RegisterTrimmer(name string, priority int, fn TrimFunc) (unregister func()) {
	if fn == nil {
		return func() {}
	}
	bc.mu.Lock()
	bc.nextID++
	id := bc.nextID
	bc.trimmers = append(bc.trimmers, registeredTrimmer{
		id:       id,
		name:     name,
		priority: priority,
		fn:       fn,
	})
	sort.Slice(bc.trimmers, func(i, j int) bool {
		if bc.trimmers[i].priority != bc.trimmers[j].priority {
			return bc.trimmers[i].priority < bc.trimmers[j].priority
		}
		return bc.trimmers[i].id < bc.trimmers[j].id
	})
	bc.mu.Unlock()

	var once sync.Once
	return func() {
		once.Do(func() {
			bc.mu.Lock()
			defer bc.mu.Unlock()
			for i := range bc.trimmers {
				if bc.trimmers[i].id == id {
					bc.trimmers = append(bc.trimmers[:i], bc.trimmers[i+1:]...)
					return
				}
			}
		})
	}
}

// ClassifyPressure maps used bytes to normal, elevated, or pressure.
func (bc *BudgetController) ClassifyPressure(usedBytes uint64) PressureLevel {
	if bc.budgetBytes == 0 {
		return PressureNormal
	}
	ratio := float64(usedBytes) / float64(bc.budgetBytes)
	switch {
	case ratio >= bc.pressureRatio:
		return PressureHigh
	case ratio >= bc.elevatedRatio:
		return PressureElevated
	default:
		return PressureNormal
	}
}

// Evaluate samples memory, classifies pressure, runs registered trimmers when
// pressure is elevated or high, and updates the controller's snapshot counters.
func (bc *BudgetController) Evaluate() (MemorySnapshot, error) {
	sample, err := bc.sampler()
	if err != nil {
		return bc.Snapshot(), err
	}
	level := bc.ClassifyPressure(sample.EffectiveBytes())

	var trimmers []registeredTrimmer
	bc.mu.Lock()
	bc.snapshot.WorkingSetMB = sample.WorkingSetBytes / bytesPerMiB
	bc.snapshot.PrivateMB = sample.PrivateBytes / bytesPerMiB
	bc.snapshot.HeapAllocMB = sample.HeapAllocBytes / bytesPerMiB
	bc.snapshot.BudgetMB = bc.budgetMB
	bc.snapshot.PressureLevel = level
	if bc.limitApplied {
		bc.snapshot.MemoryLimitBytes = bc.appliedLimit
	}
	if level == PressureElevated {
		bc.snapshot.ElevatedCount++
	} else if level == PressureHigh {
		bc.snapshot.PressureCount++
	}
	if level != PressureNormal && len(bc.trimmers) > 0 {
		trimmers = make([]registeredTrimmer, len(bc.trimmers))
		copy(trimmers, bc.trimmers)
	}
	bc.mu.Unlock()

	var totalEvicted uint64
	if len(trimmers) > 0 {
		for _, tr := range trimmers {
			evicted, _ := tr.fn(level)
			if evicted > 0 {
				totalEvicted += uint64(evicted)
			}
		}
		bc.mu.Lock()
		bc.snapshot.TrimCount++
		bc.snapshot.TotalEvicted += totalEvicted
		snap := bc.snapshot
		bc.mu.Unlock()
		return snap, nil
	}
	return bc.Snapshot(), nil
}

// Snapshot returns the most recent memory snapshot.
func (bc *BudgetController) Snapshot() MemorySnapshot {
	bc.mu.Lock()
	defer bc.mu.Unlock()
	return bc.snapshot
}

// Start runs Evaluate periodically until ctx is cancelled and returns a channel
// that closes when the loop exits.
func (bc *BudgetController) Start(ctx context.Context, interval time.Duration) <-chan struct{} {
	if interval <= 0 {
		interval = 5 * time.Second
	}
	done := make(chan struct{})
	go func() {
		defer close(done)
		ticker := time.NewTicker(interval)
		defer ticker.Stop()
		for {
			select {
			case <-ctx.Done():
				return
			case <-ticker.C:
				_, _ = bc.Evaluate()
			}
		}
	}()
	return done
}

// Close restores the previous Go soft memory limit if ApplyMemoryLimit was set.
func (bc *BudgetController) Close() {
	bc.closeOnce.Do(func() {
		if bc.limitApplied {
			bc.setLimit(bc.prevLimit)
		}
	})
}
