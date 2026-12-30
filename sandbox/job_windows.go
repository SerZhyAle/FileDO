//go:build windows

package sandbox

import (
	"errors"
	"fmt"
	"math"
	"time"
	"unsafe"

	"golang.org/x/sys/windows"
)

// SandboxUIRestrictions disables desktop switching, display/system parameter
// changes, logoff/shutdown, global atoms, foreign handles, and clipboard access
// for processes running inside a sandbox Job Object.
const SandboxUIRestrictions uint32 = windows.JOB_OBJECT_UILIMIT_DESKTOP |
	windows.JOB_OBJECT_UILIMIT_DISPLAYSETTINGS |
	windows.JOB_OBJECT_UILIMIT_EXITWINDOWS |
	windows.JOB_OBJECT_UILIMIT_GLOBALATOMS |
	windows.JOB_OBJECT_UILIMIT_HANDLES |
	windows.JOB_OBJECT_UILIMIT_READCLIPBOARD |
	windows.JOB_OBJECT_UILIMIT_SYSTEMPARAMETERS |
	windows.JOB_OBJECT_UILIMIT_WRITECLIPBOARD

const (
	jobObjectCPURateControlEnable  uint32 = 0x00000001
	jobObjectCPURateControlHardCap uint32 = 0x00000004
	defaultJobTerminateWait               = 5 * time.Second
)

// JobCPURateControlInfo mirrors Win32 JOBOBJECT_CPU_RATE_CONTROL_INFORMATION
// for hard-cap CPU rate control (CPURate in units of 1/100th of a percent).
type JobCPURateControlInfo struct {
	ControlFlags uint32
	CPURate      uint32
}

// NewJob creates a Windows Job Object configured with kill-on-close, full UI
// restrictions, and optional memory, active-process, and CPU hard-cap limits
// from cfg. It is shared by both the light and strict sandbox tiers.
func NewJob(cfg Config) (windows.Handle, error) {
	if cfg.MaxMemoryBytes < 0 {
		return 0, fmt.Errorf("%w: maxMemoryBytes must not be negative (%d)", ErrInvalidConfig, cfg.MaxMemoryBytes)
	}
	if cfg.MaxProcesses < 0 {
		return 0, fmt.Errorf("%w: maxProcesses must not be negative (%d)", ErrInvalidConfig, cfg.MaxProcesses)
	}
	if uint64(cfg.MaxProcesses) > math.MaxUint32 {
		return 0, fmt.Errorf("%w: maxProcesses exceeds uint32 maximum (%d)", ErrInvalidConfig, cfg.MaxProcesses)
	}
	if cfg.CPURatePercent < 0 || cfg.CPURatePercent > 100 {
		return 0, fmt.Errorf("%w: cpuRatePercent must be within 0..100 (%d)", ErrInvalidConfig, cfg.CPURatePercent)
	}

	job, err := windows.CreateJobObject(nil, nil)
	if err != nil {
		return 0, fmt.Errorf("create sandbox job object: %w", err)
	}

	var ext windows.JOBOBJECT_EXTENDED_LIMIT_INFORMATION
	ext.BasicLimitInformation.LimitFlags = windows.JOB_OBJECT_LIMIT_KILL_ON_JOB_CLOSE
	if cfg.MaxMemoryBytes > 0 {
		ext.BasicLimitInformation.LimitFlags |= windows.JOB_OBJECT_LIMIT_JOB_MEMORY | windows.JOB_OBJECT_LIMIT_PROCESS_MEMORY
		ext.JobMemoryLimit = uintptr(cfg.MaxMemoryBytes)
		ext.ProcessMemoryLimit = uintptr(cfg.MaxMemoryBytes)
	}
	if cfg.MaxProcesses > 0 {
		ext.BasicLimitInformation.LimitFlags |= windows.JOB_OBJECT_LIMIT_ACTIVE_PROCESS
		ext.BasicLimitInformation.ActiveProcessLimit = uint32(cfg.MaxProcesses)
	}
	if _, err := windows.SetInformationJobObject(
		job,
		windows.JobObjectExtendedLimitInformation,
		uintptr(unsafe.Pointer(&ext)),
		uint32(unsafe.Sizeof(ext)),
	); err != nil {
		_ = windows.CloseHandle(job)
		return 0, fmt.Errorf("set job extended limits: %w", err)
	}

	ui := windows.JOBOBJECT_BASIC_UI_RESTRICTIONS{
		UIRestrictionsClass: SandboxUIRestrictions,
	}
	if _, err := windows.SetInformationJobObject(
		job,
		windows.JobObjectBasicUIRestrictions,
		uintptr(unsafe.Pointer(&ui)),
		uint32(unsafe.Sizeof(ui)),
	); err != nil {
		_ = windows.CloseHandle(job)
		return 0, fmt.Errorf("set job UI restrictions: %w", err)
	}

	if cfg.CPURatePercent > 0 {
		cpu := JobCPURateControlInfo{
			ControlFlags: jobObjectCPURateControlEnable | jobObjectCPURateControlHardCap,
			CPURate:      uint32(cfg.CPURatePercent) * 100,
		}
		if _, err := windows.SetInformationJobObject(
			job,
			windows.JobObjectCpuRateControlInformation,
			uintptr(unsafe.Pointer(&cpu)),
			uint32(unsafe.Sizeof(cpu)),
		); err != nil {
			_ = windows.CloseHandle(job)
			return 0, fmt.Errorf("set job CPU rate control: %w", err)
		}
	}

	return job, nil
}

// AssignProcessToJob assigns a suspended (or running) process handle to job.
func AssignProcessToJob(job, process windows.Handle) error {
	if job == 0 || job == windows.InvalidHandle {
		return errors.New("job handle is invalid")
	}
	if process == 0 || process == windows.InvalidHandle {
		return errors.New("process handle is invalid")
	}
	if err := windows.AssignProcessToJobObject(job, process); err != nil {
		return fmt.Errorf("assign process to job: %w", err)
	}
	return nil
}

// JobProcessIDs returns the process IDs currently alive in job.
func JobProcessIDs(job windows.Handle) ([]uint32, error) {
	if job == 0 || job == windows.InvalidHandle {
		return nil, errors.New("job handle is invalid")
	}
	const headerBytes = 8 // NumberOfAssignedProcesses (uint32) + NumberOfProcessIdsInList (uint32)
	const maxCapacity = 65536
	capacity := 256
	for {
		buf := make([]byte, headerBytes+capacity*int(unsafe.Sizeof(uintptr(0))))
		err := windows.QueryInformationJobObject(
			job,
			windows.JobObjectBasicProcessIdList,
			uintptr(unsafe.Pointer(&buf[0])),
			uint32(len(buf)),
			nil,
		)
		if errors.Is(err, windows.ERROR_MORE_DATA) && capacity < maxCapacity {
			assigned := int(*(*uint32)(unsafe.Pointer(&buf[0])))
			next := capacity * 2
			if assigned > next {
				next = assigned
			}
			if next > maxCapacity {
				next = maxCapacity
			}
			capacity = next
			continue
		}
		if err != nil && !errors.Is(err, windows.ERROR_MORE_DATA) {
			return nil, fmt.Errorf("query job process IDs: %w", err)
		}
		count := int(*(*uint32)(unsafe.Pointer(&buf[4])))
		if count > capacity {
			count = capacity
		}
		if count == 0 {
			return nil, nil
		}
		ids := unsafe.Slice((*uintptr)(unsafe.Pointer(&buf[headerBytes])), count)
		out := make([]uint32, count)
		for i, id := range ids {
			out[i] = uint32(id)
		}
		return out, nil
	}
}

// TerminateJob terminates every process in job and waits up to waitTimeout
// (default 5 s when <= 0) until no active process IDs remain in the job.
func TerminateJob(job windows.Handle, exitCode uint32, waitTimeout time.Duration) error {
	if job == 0 || job == windows.InvalidHandle {
		return nil
	}
	if waitTimeout <= 0 {
		waitTimeout = defaultJobTerminateWait
	}
	if err := windows.TerminateJobObject(job, exitCode); err != nil {
		return fmt.Errorf("terminate job object: %w", err)
	}
	deadline := time.Now().Add(waitTimeout)
	for {
		pids, err := JobProcessIDs(job)
		if err != nil {
			return err
		}
		if len(pids) == 0 {
			return nil
		}
		if !time.Now().Before(deadline) {
			return fmt.Errorf("job still has %d active process(es) after %s: %v", len(pids), waitTimeout, pids)
		}
		time.Sleep(10 * time.Millisecond)
	}
}

// QueryJobPeakMemory returns PeakJobMemoryUsed in bytes for job.
func QueryJobPeakMemory(job windows.Handle) (uint64, error) {
	if job == 0 || job == windows.InvalidHandle {
		return 0, errors.New("job handle is invalid")
	}
	var info windows.JOBOBJECT_EXTENDED_LIMIT_INFORMATION
	if err := windows.QueryInformationJobObject(
		job,
		windows.JobObjectExtendedLimitInformation,
		uintptr(unsafe.Pointer(&info)),
		uint32(unsafe.Sizeof(info)),
		nil,
	); err != nil {
		return 0, fmt.Errorf("query job peak memory: %w", err)
	}
	return uint64(info.PeakJobMemoryUsed), nil
}
