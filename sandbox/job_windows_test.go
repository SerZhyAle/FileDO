//go:build windows

package sandbox

import (
	"testing"
	"unsafe"

	"golang.org/x/sys/windows"
)

func TestJob_AppliesAllConfiguredLimits(t *testing.T) {
	cfg := Config{
		Tier:           TierLight,
		MaxMemoryBytes: 64 << 20,
		MaxProcesses:   3,
		CPURatePercent: 50,
	}
	job, err := NewJob(cfg)
	if err != nil {
		t.Fatalf("NewJob: %v", err)
	}
	defer windows.CloseHandle(job)

	var ext windows.JOBOBJECT_EXTENDED_LIMIT_INFORMATION
	if err := windows.QueryInformationJobObject(
		job,
		windows.JobObjectExtendedLimitInformation,
		uintptr(unsafe.Pointer(&ext)),
		uint32(unsafe.Sizeof(ext)),
		nil,
	); err != nil {
		t.Fatalf("QueryInformationJobObject(ExtendedLimit): %v", err)
	}
	wantFlags := uint32(windows.JOB_OBJECT_LIMIT_KILL_ON_JOB_CLOSE |
		windows.JOB_OBJECT_LIMIT_JOB_MEMORY |
		windows.JOB_OBJECT_LIMIT_PROCESS_MEMORY |
		windows.JOB_OBJECT_LIMIT_ACTIVE_PROCESS)
	if ext.BasicLimitInformation.LimitFlags != wantFlags {
		t.Fatalf("LimitFlags = %#x, want %#x", ext.BasicLimitInformation.LimitFlags, wantFlags)
	}
	if ext.JobMemoryLimit != uintptr(cfg.MaxMemoryBytes) {
		t.Fatalf("JobMemoryLimit = %d, want %d", ext.JobMemoryLimit, cfg.MaxMemoryBytes)
	}
	if ext.ProcessMemoryLimit != uintptr(cfg.MaxMemoryBytes) {
		t.Fatalf("ProcessMemoryLimit = %d, want %d", ext.ProcessMemoryLimit, cfg.MaxMemoryBytes)
	}
	if ext.BasicLimitInformation.ActiveProcessLimit != uint32(cfg.MaxProcesses) {
		t.Fatalf("ActiveProcessLimit = %d, want %d", ext.BasicLimitInformation.ActiveProcessLimit, cfg.MaxProcesses)
	}

	var ui windows.JOBOBJECT_BASIC_UI_RESTRICTIONS
	if err := windows.QueryInformationJobObject(
		job,
		windows.JobObjectBasicUIRestrictions,
		uintptr(unsafe.Pointer(&ui)),
		uint32(unsafe.Sizeof(ui)),
		nil,
	); err != nil {
		t.Fatalf("QueryInformationJobObject(BasicUIRestrictions): %v", err)
	}
	if ui.UIRestrictionsClass != SandboxUIRestrictions {
		t.Fatalf("UIRestrictionsClass = %#x, want %#x", ui.UIRestrictionsClass, SandboxUIRestrictions)
	}

	var cpu JobCPURateControlInfo
	if err := windows.QueryInformationJobObject(
		job,
		windows.JobObjectCpuRateControlInformation,
		uintptr(unsafe.Pointer(&cpu)),
		uint32(unsafe.Sizeof(cpu)),
		nil,
	); err != nil {
		t.Fatalf("QueryInformationJobObject(CpuRateControl): %v", err)
	}
	wantCPUFlags := jobObjectCPURateControlEnable | jobObjectCPURateControlHardCap
	if cpu.ControlFlags != wantCPUFlags {
		t.Fatalf("CPU ControlFlags = %#x, want %#x", cpu.ControlFlags, wantCPUFlags)
	}
	if cpu.CPURate != 5000 {
		t.Fatalf("CPU Rate = %d, want 5000", cpu.CPURate)
	}

	pids, err := JobProcessIDs(job)
	if err != nil || len(pids) != 0 {
		t.Fatalf("JobProcessIDs = (%v, %v), want empty", pids, err)
	}
	if err := TerminateJob(job, 1, 0); err != nil {
		t.Fatalf("TerminateJob empty: %v", err)
	}
	if _, err := QueryJobPeakMemory(job); err != nil {
		t.Fatalf("QueryJobPeakMemory: %v", err)
	}
}

func TestJob_ZeroOptionalLimitsOmitsFlags(t *testing.T) {
	job, err := NewJob(Config{Tier: TierLight})
	if err != nil {
		t.Fatalf("NewJob: %v", err)
	}
	defer windows.CloseHandle(job)

	var ext windows.JOBOBJECT_EXTENDED_LIMIT_INFORMATION
	if err := windows.QueryInformationJobObject(
		job,
		windows.JobObjectExtendedLimitInformation,
		uintptr(unsafe.Pointer(&ext)),
		uint32(unsafe.Sizeof(ext)),
		nil,
	); err != nil {
		t.Fatalf("QueryInformationJobObject(ExtendedLimit): %v", err)
	}
	if ext.BasicLimitInformation.LimitFlags != windows.JOB_OBJECT_LIMIT_KILL_ON_JOB_CLOSE {
		t.Fatalf("LimitFlags = %#x, want only KILL_ON_JOB_CLOSE (%#x)",
			ext.BasicLimitInformation.LimitFlags, windows.JOB_OBJECT_LIMIT_KILL_ON_JOB_CLOSE)
	}

	var ui windows.JOBOBJECT_BASIC_UI_RESTRICTIONS
	if err := windows.QueryInformationJobObject(
		job,
		windows.JobObjectBasicUIRestrictions,
		uintptr(unsafe.Pointer(&ui)),
		uint32(unsafe.Sizeof(ui)),
		nil,
	); err != nil {
		t.Fatalf("QueryInformationJobObject(BasicUIRestrictions): %v", err)
	}
	if ui.UIRestrictionsClass != SandboxUIRestrictions {
		t.Fatalf("UIRestrictionsClass = %#x, want %#x", ui.UIRestrictionsClass, SandboxUIRestrictions)
	}
}
