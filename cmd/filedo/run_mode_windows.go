//go:build windows

package main

import (
	"fmt"
	"runtime"
	"runtime/debug"
	"strings"
	"sync/atomic"
	"syscall"
	"unsafe"

	"golang.org/x/sys/windows"
)

// RunModes represents the user-selected execution mode flags for a command:
//   - Turbo (--turbo / --fastest): maximize memory, buffers, and worker concurrency.
//   - Background (--background / --bg): yield CPU, I/O, and memory priority and limit workers.
//   - Verified (--verified / --verify-write): flush written data and read back unbuffered to verify SHA-256.
type RunModes struct {
	Turbo      bool
	Background bool
	Verified   bool
}

const (
	modeBitTurbo uint32 = 1 << iota
	modeBitBackground
	modeBitVerified
)

var (
	pendingRunModes RunModes
	activeModeBits  atomic.Uint32
)

func (m RunModes) IsDefault() bool {
	return !m.Turbo && !m.Background && !m.Verified
}

func (m RunModes) Names() []string {
	var out []string
	if m.Turbo {
		out = append(out, "turbo")
	}
	if m.Background {
		out = append(out, "background")
	}
	if m.Verified {
		out = append(out, "verified")
	}
	return out
}

func (m RunModes) Label() string {
	return strings.Join(m.Names(), "+")
}

func (m RunModes) bits() uint32 {
	var b uint32
	if m.Turbo {
		b |= modeBitTurbo
	}
	if m.Background {
		b |= modeBitBackground
	}
	if m.Verified {
		b |= modeBitVerified
	}
	return b
}

func (m RunModes) ValidateConflict() error {
	if m.Turbo && m.Background {
		return &jsonRefusalError{
			code:   10,
			reason: reasonBadArgument,
			err:    fmt.Errorf("--turbo (--fastest) and --background (--bg) cannot be combined"),
		}
	}
	return nil
}

func (m RunModes) Merge(child RunModes) (RunModes, error) {
	merged := RunModes{
		Turbo:      m.Turbo || child.Turbo,
		Background: m.Background || child.Background,
		Verified:   m.Verified || child.Verified,
	}
	if err := merged.ValidateConflict(); err != nil {
		return RunModes{}, err
	}
	return merged, nil
}

func activeRunModes() RunModes {
	b := activeModeBits.Load()
	return RunModes{
		Turbo:      b&modeBitTurbo != 0,
		Background: b&modeBitBackground != 0,
		Verified:   b&modeBitVerified != 0,
	}
}

func isTurboMode() bool {
	return activeModeBits.Load()&modeBitTurbo != 0
}

func isBackgroundMode() bool {
	return activeModeBits.Load()&modeBitBackground != 0
}

func isVerifiedMode() bool {
	return activeModeBits.Load()&modeBitVerified != 0
}

func setActiveRunModes(m RunModes) RunModes {
	prev := activeRunModes()
	activeModeBits.Store(m.bits())
	return prev
}

func scaledByteLimit(defaultBytes, turboBytes, bgBytes int64) int64 {
	if isBackgroundMode() {
		return bgBytes
	}
	if isTurboMode() {
		return turboBytes
	}
	return defaultBytes
}

func scaledBufferSize(defaultBytes, turboBytes, bgBytes int) int {
	if k := activeBenchKnobs(); k != nil && k.BufferBytes > 0 {
		return clampBenchBuffer(k.BufferBytes, 4096)
	}
	if isBackgroundMode() {
		return bgBytes
	}
	if isTurboMode() {
		return turboBytes
	}
	return defaultBytes
}

// extractRunModeFlags strips --turbo/--fastest, --background/--bg, and
// --verified/--verify-write from args (stopping at "--") without touching
// unrelated flags such as `hash --verify <file>`.
func extractRunModeFlags(args []string) (filtered []string, modes RunModes, err error) {
	filtered = make([]string, 0, len(args))
	endOpts := false
	for _, arg := range args {
		if !endOpts && arg == "--" {
			endOpts = true
			filtered = append(filtered, arg)
			continue
		}
		if !endOpts {
			key, _, hasEq := splitFlagToken(arg)
			switch key {
			case "--turbo", "-turbo", "--fastest", "-fastest":
				if hasEq {
					return nil, RunModes{}, &jsonRefusalError{
						code:   10,
						reason: reasonBadArgument,
						err:    fmt.Errorf("%s does not take a value", key),
					}
				}
				modes.Turbo = true
				continue
			case "--background", "-background", "--bg", "-bg":
				if hasEq {
					return nil, RunModes{}, &jsonRefusalError{
						code:   10,
						reason: reasonBadArgument,
						err:    fmt.Errorf("%s does not take a value", key),
					}
				}
				modes.Background = true
				continue
			case "--verified", "-verified", "--verify-write", "-verify-write":
				if hasEq {
					return nil, RunModes{}, &jsonRefusalError{
						code:   10,
						reason: reasonBadArgument,
						err:    fmt.Errorf("%s does not take a value", key),
					}
				}
				modes.Verified = true
				continue
			}
		}
		filtered = append(filtered, arg)
	}
	if err := modes.ValidateConflict(); err != nil {
		return nil, RunModes{}, err
	}
	return filtered, modes, nil
}

// RunModeCaps describes which run modes make sense for an operation and the
// human reason when one does not apply.
type RunModeCaps struct {
	Turbo           bool
	Background      bool
	Verified        bool
	NoTurboWhy      string
	NoBackgroundWhy string
	NoVerifiedWhy   string
}

func runModeNoTurboWhy(key, op string) string {
	switch key {
	case "test":
		return "test uses a controlled baseline speed measurement that --turbo concurrency would skew"
	case "fill-verify", "fill verify":
		return "fill verify already uses fixed unbuffered read-back verification"
	default:
		return fmt.Sprintf("%s does not have a parallel turbo path", op)
	}
}

func runModeNoVerifiedWhy(key, op string) string {
	switch key {
	case "replace-text-dry-run":
		return "replace-text --dry-run writes nothing to disk, so --verified has nothing to read back"
	case "hash":
		return "hash is read-only unless --write <file> is given (to verify files against a saved list, use --check or --verify)"
	case "compare":
		return "compare reads existing files rather than writing data; use --by-hash to compare contents by SHA-256"
	case "check":
		return "check is a read sweep, not a write operation; use --mode deep for thorough read verification"
	case "check-duplicates", "list", "sizes", "text-info", "read-text", "find-text", "info":
		return fmt.Sprintf("%s is a read-only operation and writes no target data to verify", op)
	case "delete":
		return "delete moves entries to the Recycle Bin or removes directory entries without writing file payloads"
	case "undo":
		return "undo restores entries from the Recycle Bin by atomic rename without rewriting payloads"
	case "backup verify", "vd compact":
		return fmt.Sprintf("%s already reads or reorganizes internal archive/container structures directly", op)
	case "test":
		return "test already flushes every write and reads every file back unbuffered (FILE_FLAG_NO_BUFFERING)"
	case "fill-verify", "fill verify":
		return "fill verify is itself the unbuffered read-back verification step"
	default:
		return fmt.Sprintf("%s already verifies directly or does not write full payload copies", op)
	}
}

func runModeCapsFor(op string) RunModeCaps {
	key := strings.ToLower(strings.TrimSpace(op))
	entry, ok := catalogRunModeCaps[key]
	if !ok {
		switch key {
		case "hash-write":
			entry = catalogRunModeCaps["hash"]
			entry.Verified = true
			ok = true
		case "replace-text-dry-run":
			entry = catalogRunModeCaps["replace-text"]
			entry.Verified = false
			ok = true
		}
	}
	if !ok {
		label := strings.TrimSpace(op)
		if label == "" {
			label = "this command"
		}
		why := fmt.Sprintf("run modes (--turbo, --background, --verified) do not apply to %s", label)
		if label == "speed" {
			why = "speed measures raw sequential device speed under fixed conditions; run modes are not allowed"
		}
		return RunModeCaps{
			NoTurboWhy:      why,
			NoBackgroundWhy: why,
			NoVerifiedWhy:   why,
		}
	}
	caps := RunModeCaps{
		Turbo:      entry.Turbo,
		Background: entry.Background,
		Verified:   entry.Verified,
	}
	if !caps.Turbo {
		caps.NoTurboWhy = runModeNoTurboWhy(key, op)
	}
	if !caps.Verified {
		caps.NoVerifiedWhy = runModeNoVerifiedWhy(key, op)
	}
	return caps
}

func validateRunModes(op string, m RunModes) error {
	if err := m.ValidateConflict(); err != nil {
		return err
	}
	if m.IsDefault() {
		return nil
	}
	caps := runModeCapsFor(op)
	if m.Turbo && !caps.Turbo {
		why := caps.NoTurboWhy
		if why == "" {
			why = fmt.Sprintf("--turbo is not supported by %s", op)
		}
		return &jsonRefusalError{code: 10, reason: reasonBadArgument, err: fmt.Errorf("%s", why)}
	}
	if m.Background && !caps.Background {
		why := caps.NoBackgroundWhy
		if why == "" {
			why = fmt.Sprintf("--background is not supported by %s", op)
		}
		return &jsonRefusalError{code: 10, reason: reasonBadArgument, err: fmt.Errorf("%s", why)}
	}
	if m.Verified && !caps.Verified {
		why := caps.NoVerifiedWhy
		if why == "" {
			why = fmt.Sprintf("--verified is not supported by %s", op)
		}
		return &jsonRefusalError{code: 10, reason: reasonBadArgument, err: fmt.Errorf("%s", why)}
	}
	return nil
}

const (
	winPriorityIdle            uint32 = 0x00000040
	winPriorityNormal          uint32 = 0x00000020
	winPriorityAboveNormal     uint32 = 0x00008000
	winModeBackgroundBegin     uint32 = 0x00100000
	winModeBackgroundEnd       uint32 = 0x00200000
	winErrAlreadyBackground    uint32 = 0x192 // ERROR_PROCESS_MODE_ALREADY_BACKGROUND
	winProcessMemoryPrioClass  uint32 = 0     // ProcessMemoryPriority
	winMemoryPriorityVeryLow   uint32 = 1
	winMemoryPriorityNormal    uint32 = 5
	winNtProcessIoPriorityInfo uint32 = 33 // ProcessIoPriority
)

var (
	rmKernel32                  = windows.NewLazySystemDLL("kernel32.dll")
	rmNtdll                     = windows.NewLazySystemDLL("ntdll.dll")
	procRMGetPriorityClass      = rmKernel32.NewProc("GetPriorityClass")
	procRMSetPriorityClass      = rmKernel32.NewProc("SetPriorityClass")
	procRMGetProcessInformation = rmKernel32.NewProc("GetProcessInformation")
	procRMSetProcessInformation = rmKernel32.NewProc("SetProcessInformation")
	procRMNtQueryInfoProcess    = rmNtdll.NewProc("NtQueryInformationProcess")
)

type memoryPriorityInfo struct {
	MemoryPriority uint32
}

type processPrioritySnapshot struct {
	PriorityClass  uint32
	MemoryPriority uint32
	IOPriority     uint32
}

func queryProcessPriorityInfo() processPrioritySnapshot {
	var snap processPrioritySnapshot
	h := windows.CurrentProcess()
	if r, _, _ := procRMGetPriorityClass.Call(uintptr(h)); r != 0 {
		snap.PriorityClass = uint32(r)
	}
	var mp memoryPriorityInfo
	if err := procRMGetProcessInformation.Find(); err == nil {
		if r, _, _ := procRMGetProcessInformation.Call(
			uintptr(h),
			uintptr(winProcessMemoryPrioClass),
			uintptr(unsafe.Pointer(&mp)),
			unsafe.Sizeof(mp),
		); r != 0 {
			snap.MemoryPriority = mp.MemoryPriority
		}
	}
	if err := procRMNtQueryInfoProcess.Find(); err == nil {
		var ioPrio uint32
		var retLen uint32
		status, _, _ := procRMNtQueryInfoProcess.Call(
			uintptr(h),
			uintptr(winNtProcessIoPriorityInfo),
			uintptr(unsafe.Pointer(&ioPrio)),
			unsafe.Sizeof(ioPrio),
			uintptr(unsafe.Pointer(&retLen)),
		)
		if status == 0 {
			snap.IOPriority = ioPrio
		}
	}
	return snap
}

func setProcessMemoryPriority(h windows.Handle, prio uint32) bool {
	if err := procRMSetProcessInformation.Find(); err != nil {
		return false
	}
	mp := memoryPriorityInfo{MemoryPriority: prio}
	r, _, _ := procRMSetProcessInformation.Call(
		uintptr(h),
		uintptr(winProcessMemoryPrioClass),
		uintptr(unsafe.Pointer(&mp)),
		unsafe.Sizeof(mp),
	)
	return r != 0
}

// applyRunModeProcess applies OS scheduling priorities, GOMAXPROCS, and GC
// tuning for m and returns a restore function that puts everything back.
func applyRunModeProcess(m RunModes) func() {
	if m.IsDefault() {
		return func() {}
	}
	h := windows.CurrentProcess()
	prevProcs := runtime.GOMAXPROCS(0)
	endDeferredGC()
	prevGC := debug.SetGCPercent(-1)
	debug.SetGCPercent(prevGC)

	prevClass, _, _ := procRMGetPriorityClass.Call(uintptr(h))
	enteredBg := false
	setMemPrio := false
	changedClass := false

	if m.Background {
		cpus := runtime.NumCPU() / 4
		if cpus < 1 {
			cpus = 1
		}
		if cpus > 2 {
			cpus = 2
		}
		runtime.GOMAXPROCS(cpus)
		debug.SetGCPercent(25)

		if r, _, err := procRMSetPriorityClass.Call(uintptr(h), uintptr(winModeBackgroundBegin)); r != 0 {
			enteredBg = true
		} else {
			if errno, ok := err.(syscall.Errno); !ok || uint32(errno) != winErrAlreadyBackground {
				if r2, _, _ := procRMSetPriorityClass.Call(uintptr(h), uintptr(winPriorityIdle)); r2 != 0 {
					changedClass = true
				}
				if setProcessMemoryPriority(h, winMemoryPriorityVeryLow) {
					setMemPrio = true
				}
			}
		}
	} else if m.Turbo {
		runtime.GOMAXPROCS(runtime.NumCPU())
		debug.SetGCPercent(200)
		if r, _, _ := procRMSetPriorityClass.Call(uintptr(h), uintptr(winPriorityAboveNormal)); r != 0 {
			changedClass = true
		}
	}

	return func() {
		if enteredBg {
			_, _, _ = procRMSetPriorityClass.Call(uintptr(h), uintptr(winModeBackgroundEnd))
			// Leaving background mode can land on NORMAL, whatever the class was.
			if prevClass != 0 {
				_, _, _ = procRMSetPriorityClass.Call(uintptr(h), prevClass)
			}
		}
		if setMemPrio {
			setProcessMemoryPriority(h, winMemoryPriorityNormal)
		}
		if changedClass && prevClass != 0 {
			_, _, _ = procRMSetPriorityClass.Call(uintptr(h), prevClass)
		} else if changedClass {
			_, _, _ = procRMSetPriorityClass.Call(uintptr(h), uintptr(winPriorityNormal))
		}
		runtime.GOMAXPROCS(prevProcs)
		debug.SetGCPercent(prevGC)
	}
}

// enterRunModes validates m against op, activates the runtime/OS priority mode,
// records runData("runModes", ...) when non-default, and returns a cleanup func.
func enterRunModes(op string, m RunModes) (func(), error) {
	if err := validateRunModes(op, m); err != nil {
		return nil, err
	}
	prev := setActiveRunModes(m)
	if m.IsDefault() {
		return func() {
			setActiveRunModes(prev)
		}, nil
	}
	restoreProc := applyRunModeProcess(m)
	runData("runModes", m.Names())
	if !jsonOutputMode && prev != m {
		notef("Run mode: %s\n", m.Label())
	}
	return func() {
		restoreProc()
		setActiveRunModes(prev)
	}, nil
}

// applyPendingRunModes validates and enters pendingRunModes for op.
func applyPendingRunModes(op string) (func(), error) {
	if isDryRun() && pendingRunModes.Verified {
		return nil, &jsonRefusalError{
			code:   10,
			reason: reasonBadArgument,
			err:    fmt.Errorf("--dry-run writes nothing to disk, so --verified has nothing to read back"),
		}
	}
	return enterRunModes(op, pendingRunModes)
}

func checkAppCommandRunModes(args []string) (RunModes, []string, error) {
	filtered, modes, err := extractRunModeFlags(args)
	if err != nil {
		return RunModes{}, nil, err
	}
	return modes, filtered, nil
}
