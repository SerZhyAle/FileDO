//go:build windows

package callstat

import (
	"os"
	"runtime"
	"slices"
	"strconv"
	"strings"
	"sync"
	"time"
	"unsafe"

	"golang.org/x/sys/windows"
)

const (
	sampleAfter  = 60 * time.Millisecond // a shorter call is not sampled
	sampleEvery  = 20 * time.Millisecond
	sampleSlowly = 250 * time.Millisecond // from slowAfter on
	slowAfter    = 5 * time.Second
	hotKept      = 12
	ownFrames    = 3
)

// Hot is one place a slow call was seen in: the innermost function, then the
// functions of FileDO that led to it. N counts samples, and several goroutines
// can be in one place at once.
type Hot struct {
	At string `json:"at"`
	N  int    `json:"n"`
}

// Sampler counts where the goroutines of this process are, waits included. It is
// a wall-clock profile: a flush or a slow open shows as well as a busy loop.
type Sampler struct {
	begun time.Time
	timer *time.Timer // fires once, after the sample delay, and starts run
	stop  chan struct{}
	done  chan struct{} // closed when run returns, if run has started
	once  sync.Once

	seen    map[string]int
	samples int
}

// StartSampler samples from sampleAfter on until Stop. The timer starts the sampling goroutine
// only when it fires, so a call that ends sooner starts none (FILEDO-1683).
func StartSampler() *Sampler {
	s := &Sampler{begun: time.Now(), stop: make(chan struct{}), done: make(chan struct{}), seen: map[string]int{}}
	after, every := sampleAfter, sampleEvery
	if n, err := strconv.Atoi(os.Getenv(EnvSample)); err == nil && n > 0 {
		after = time.Duration(n) * time.Millisecond
		every = after
	}
	s.timer = time.AfterFunc(after, func() { s.run(every) })
	return s
}

// Stop ends the sampling and returns the places seen most. A timer that Stop stops before it fires
// means no sampler ever ran; otherwise Stop waits for the sampler that did start to end.
// It is safe to call more than once: only the first call asks the timer, because a timer that
// was already stopped answers false too and nothing would ever close done (FILEDO-1727).
func (s *Sampler) Stop() ([]Hot, int) {
	s.once.Do(func() {
		close(s.stop)
		if !s.timer.Stop() {
			<-s.done
		}
	})
	hot := make([]Hot, 0, len(s.seen))
	for at, n := range s.seen {
		hot = append(hot, Hot{at, n})
	}
	slices.SortFunc(hot, func(a, b Hot) int {
		if a.N != b.N {
			return b.N - a.N
		}
		return strings.Compare(a.At, b.At)
	})
	if len(hot) > hotKept {
		hot = hot[:hotKept]
	}
	return hot, s.samples
}

// run samples until Stop. It is the timer's callback, so it runs on its own goroutine.
func (s *Sampler) run(every time.Duration) {
	defer close(s.done)
	records := make([]runtime.StackRecord, 64)
	for {
		select {
		case <-s.stop:
			return
		default:
		}
		n, ok := runtime.GoroutineProfile(records)
		next := every
		if !ok {
			records = make([]runtime.StackRecord, n+32)
			next = time.Millisecond
		} else {
			s.samples++
			for i := range records[:n] {
				if at := place(records[i].Stack()); at != "" {
					s.seen[at]++
				}
			}
			if time.Since(s.begun) > slowAfter {
				next = sampleSlowly
			}
		}
		t := time.NewTimer(next)
		select {
		case <-s.stop:
			t.Stop()
			return
		case <-t.C:
		}
	}
}

// place names a stack, "" for one that only waits for work or is not FileDO's.
func place(stack []uintptr) string {
	if len(stack) == 0 {
		return ""
	}
	frames := runtime.CallersFrames(stack)
	inner := ""
	var own []string
	for {
		f, more := frames.Next()
		switch {
		case strings.HasPrefix(f.Function, "filedo/callstat."), strings.HasPrefix(f.Function, "main.NewInterruptHandler."):
			return ""
		case strings.HasPrefix(f.Function, "main.") || strings.HasPrefix(f.Function, "filedo/"):
			if len(own) < ownFrames {
				own = append(own, strings.TrimPrefix(f.Function, "filedo/"))
			}
		case strings.HasPrefix(f.Function, "runtime."), strings.HasPrefix(f.Function, "internal/runtime"):
		case inner == "" && f.Function != "syscall.SyscallN" && f.Function != "syscall.Syscall" &&
			f.Function != "syscall.Syscall6" && f.Function != "syscall.Syscall9":
			inner = f.Function
		}
		if !more {
			break
		}
	}
	if len(own) == 0 {
		return ""
	}
	if inner != "" && len(own) > 0 {
		return inner + " < " + strings.Join(own, " < ")
	}
	return strings.Join(own, " < ")
}

type ioCounters struct {
	readOps, writeOps, otherOps       uint64
	readBytes, writeBytes, otherBytes uint64
}

type memoryCounters struct {
	cb, faults                  uint32
	peakWorkingSet, workingSet  uintptr
	peakPaged, paged            uintptr
	peakNonPaged, nonPaged      uintptr
	pagefileUsage, peakPagefile uintptr
}

func readCounters(process windows.Handle, u *Usage) {
	var c ioCounters
	if ok, _, _ := procGetIOCounters.Call(uintptr(process), uintptr(unsafe.Pointer(&c))); ok != 0 {
		u.Reads, u.ReadBytes = c.readOps, c.readBytes
		u.Writes, u.WriteBytes = c.writeOps, c.writeBytes
		u.OtherOps = c.otherOps
	}
	m := memoryCounters{cb: uint32(unsafe.Sizeof(memoryCounters{}))}
	if ok, _, _ := procGetMemoryInfo.Call(uintptr(process), uintptr(unsafe.Pointer(&m)), uintptr(m.cb)); ok != 0 {
		u.PeakMB, u.Faults = round(float64(m.peakWorkingSet)/(1<<20)), m.faults
	}
}
