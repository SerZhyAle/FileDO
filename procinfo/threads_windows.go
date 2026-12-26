//go:build windows

package procinfo

import (
	"context"
	"fmt"
	"slices"
	"sort"
	"unsafe"

	"golang.org/x/sys/windows"
)

// Thread is one thread of a running process from SystemProcessInformation.
type Thread struct {
	ID              uint32
	CPUSeconds      float64
	State           string
	WaitReason      string
	StartAddress    uint64
	ContextSwitches uint32
}

// systemThreadInfo matches Windows SYSTEM_THREAD_INFORMATION on amd64 (80 bytes).
type systemThreadInfo struct {
	KernelTime      int64
	UserTime        int64
	CreateTime      int64
	WaitTime        uint32
	_               uint32
	StartAddress    uintptr
	UniqueProcess   uintptr
	UniqueThread    uintptr
	Priority        int32
	BasePriority    int32
	ContextSwitches uint32
	ThreadState     uint32
	WaitReason      uint32
	_               uint32
}

const (
	kthreadStateWait             = 5
	threadQuerySetWin32StartAddr = 9
)

var queryInformationThread = windows.NewLazySystemDLL("ntdll.dll").NewProc("NtQueryInformationThread")

// threadWin32StartAddress reads the Win32 start address of a thread. Windows
// zeroes SYSTEM_THREAD_INFORMATION.StartAddress for unprivileged callers;
// ThreadQuerySetWin32StartAddress needs THREAD_QUERY_INFORMATION.
func threadWin32StartAddress(tid uint32) uint64 {
	if queryInformationThread.Find() != nil {
		return 0
	}
	h, err := windows.OpenThread(windows.THREAD_QUERY_INFORMATION, false, tid)
	if err != nil {
		return 0
	}
	defer windows.CloseHandle(h)
	var addr uintptr
	status, _, _ := queryInformationThread.Call(
		uintptr(h),
		threadQuerySetWin32StartAddr,
		uintptr(unsafe.Pointer(&addr)),
		unsafe.Sizeof(addr),
		0,
	)
	if uint32(status) != 0 {
		return 0
	}
	return uint64(addr)
}

// Threads lists the threads of one process, sorted by thread id. A gone
// process returns windows.ERROR_INVALID_PARAMETER.
func Threads(ctx context.Context, pid uint32) ([]Thread, error) {
	byPID, err := ThreadsForPIDs(ctx, []uint32{pid})
	if err != nil {
		return nil, err
	}
	threads, ok := byPID[pid]
	if !ok {
		return nil, windows.ERROR_INVALID_PARAMETER
	}
	return threads, nil
}

// ThreadsForPIDs reads the threads of every requested process in one
// SystemProcessInformation call. A requested PID absent from the snapshot is
// absent from the returned map.
func ThreadsForPIDs(ctx context.Context, pids []uint32) (map[uint32][]Thread, error) {
	result := make(map[uint32][]Thread, len(pids))
	if len(pids) == 0 {
		return result, nil
	}
	buf, err := systemProcessInformation(ctx)
	if err != nil {
		return nil, fmt.Errorf("read the thread list: %w", err)
	}
	procSize := unsafe.Sizeof(windows.SYSTEM_PROCESS_INFORMATION{})
	threadSize := unsafe.Sizeof(systemThreadInfo{})
	for offset := uintptr(0); ; {
		if ctx.Err() != nil {
			return nil, ctx.Err()
		}
		if offset+procSize > uintptr(len(buf)) {
			break
		}
		info := (*windows.SYSTEM_PROCESS_INFORMATION)(unsafe.Pointer(&buf[offset]))
		pid := uint32(info.UniqueProcessID)
		nextOffset := uintptr(len(buf))
		if info.NextEntryOffset != 0 {
			nextOffset = offset + uintptr(info.NextEntryOffset)
			if nextOffset > uintptr(len(buf)) {
				nextOffset = uintptr(len(buf))
			}
		}
		if slices.Contains(pids, pid) {
			threadsStart := offset + procSize
			count := int(info.NumberOfThreads)
			threads := make([]Thread, 0, count)
			for i := 0; i < count; i++ {
				pos := threadsStart + uintptr(i)*threadSize
				if pos+threadSize > nextOffset {
					break
				}
				ti := (*systemThreadInfo)(unsafe.Pointer(&buf[pos]))
				cpuTicks := uint64(max(ti.KernelTime, 0) + max(ti.UserTime, 0))
				tid := uint32(ti.UniqueThread)
				startAddr := threadWin32StartAddress(tid)
				if startAddr == 0 {
					startAddr = uint64(ti.StartAddress)
				}
				t := Thread{
					ID:              tid,
					CPUSeconds:      float64(cpuTicks) / 1e7,
					State:           threadStateName(ti.ThreadState),
					StartAddress:    startAddr,
					ContextSwitches: ti.ContextSwitches,
				}
				if ti.ThreadState == kthreadStateWait {
					t.WaitReason = threadWaitReasonName(ti.WaitReason)
				}
				threads = append(threads, t)
			}
			sort.Slice(threads, func(i, j int) bool { return threads[i].ID < threads[j].ID })
			result[pid] = threads
		}
		if info.NextEntryOffset == 0 {
			break
		}
		offset += uintptr(info.NextEntryOffset)
	}
	return result, nil
}

func threadStateName(state uint32) string {
	switch state {
	case 0:
		return "initialized"
	case 1:
		return "ready"
	case 2:
		return "running"
	case 3:
		return "standby"
	case 4:
		return "terminated"
	case 5:
		return "wait"
	case 6:
		return "transition"
	case 7:
		return "deferredReady"
	case 8:
		return "gateWait"
	case 9:
		return "waitingForProcessInSwap"
	default:
		return fmt.Sprintf("unknown(%d)", state)
	}
}

func threadWaitReasonName(reason uint32) string {
	switch reason {
	case 0:
		return "executive"
	case 1:
		return "freePage"
	case 2:
		return "pageIn"
	case 3:
		return "poolAllocation"
	case 4:
		return "delayExecution"
	case 5:
		return "suspended"
	case 6:
		return "userRequest"
	case 7:
		return "wrExecutive"
	case 8:
		return "wrFreePage"
	case 9:
		return "wrPageIn"
	case 10:
		return "wrPoolAllocation"
	case 11:
		return "wrDelayExecution"
	case 12:
		return "wrSuspended"
	case 13:
		return "wrUserRequest"
	case 14:
		return "wrEventPair"
	case 15:
		return "wrQueue"
	case 16:
		return "wrLpcReceive"
	case 17:
		return "wrLpcReply"
	case 18:
		return "wrVirtualMemory"
	case 19:
		return "wrPageOut"
	case 20:
		return "wrRendezvous"
	case 21:
		return "wrKeyedEvent"
	case 22:
		return "wrTerminated"
	case 23:
		return "wrProcessInSwap"
	case 24:
		return "wrCpuRateControl"
	case 25:
		return "wrCalloutStack"
	case 26:
		return "wrKernel"
	case 27:
		return "wrResource"
	case 28:
		return "wrPushLock"
	case 29:
		return "wrMutex"
	case 30:
		return "wrQuantumEnd"
	case 31:
		return "wrDispatchInt"
	case 32:
		return "wrPreempted"
	case 33:
		return "wrYieldExecution"
	case 34:
		return "wrFastMutex"
	case 35:
		return "wrGuardedMutex"
	case 36:
		return "wrRundown"
	case 37:
		return "wrAlertByThreadId"
	case 38:
		return "wrDeferredPreempt"
	case 39:
		return "wrPhysicalFault"
	default:
		return fmt.Sprintf("unknown(%d)", reason)
	}
}
