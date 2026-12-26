//go:build windows

// Package procinfo reads one process. "filedo query processes" and the
// filedoserv service share it, so both answer with the same forms.
package procinfo

import (
	"context"
	"errors"
	"time"
	"unsafe"

	"golang.org/x/sys/windows"
)

// Process is an open process. While it is open its number is not given to
// another one.
type Process struct {
	handle windows.Handle
}

// Open opens the process with the right every read here needs.
func Open(pid uint32) (*Process, error) {
	handle, err := windows.OpenProcess(windows.PROCESS_QUERY_LIMITED_INFORMATION, false, pid)
	if err != nil {
		return nil, err
	}
	return &Process{handle: handle}, nil
}

// Close releases the process.
func (p *Process) Close() { windows.CloseHandle(p.handle) }

// Path is the full path of the image; "" when Windows does not tell it.
func (p *Process) Path() string {
	for _, n := range []int{windows.MAX_PATH, 32768} {
		buf := make([]uint16, n)
		size := uint32(n)
		err := windows.QueryFullProcessImageName(p.handle, 0, &buf[0], &size)
		if err == nil {
			return windows.UTF16ToString(buf[:size])
		}
		if !errors.Is(err, windows.ERROR_INSUFFICIENT_BUFFER) {
			break
		}
	}
	return ""
}

type memoryCounters struct {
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
}

var (
	getProcessMemoryInfo    = windows.NewLazySystemDLL("kernel32.dll").NewProc("K32GetProcessMemoryInfo")
	queryInformationProcess = windows.NewLazySystemDLL("ntdll.dll").NewProc("NtQueryInformationProcess")
)

// WorkingSet is the memory of the process in RAM, in bytes; nil when not told.
func (p *Process) WorkingSet() *uint64 {
	if getProcessMemoryInfo.Find() != nil {
		return nil
	}
	var c memoryCounters
	c.CB = uint32(unsafe.Sizeof(c))
	if ok, _, _ := getProcessMemoryInfo.Call(uintptr(p.handle), uintptr(unsafe.Pointer(&c)), uintptr(c.CB)); ok == 0 {
		return nil
	}
	ws := uint64(c.WorkingSetSize)
	return &ws
}

// Times are the start of the process ("" when not told) and its cumulative
// kernel and user processor seconds (nil when not told).
func (p *Process) Times() (startedAt string, cpuSeconds *float64) {
	startedAt, _, cpuSeconds = p.TimesDetailed()
	return startedAt, cpuSeconds
}

// StartTicks turns a creation time in Unix nanoseconds into the exact start of
// a process as 100 ns units since 0001-01-01 UTC, the value of .NET
// StartTime.ToUniversalTime().Ticks. 0 stays 0 (not told).
func StartTicks(createdUnixNano int64) int64 {
	if createdUnixNano == 0 {
		return 0
	}
	return createdUnixNano/100 + 621355968000000000
}

// TimesDetailed returns the RFC3339 UTC start time ("" when not told), the
// exact creation time in Unix nanoseconds (0 when not told), and cumulative
// kernel and user processor seconds (nil when not told).
func (p *Process) TimesDetailed() (startedAt string, createdUnixNano int64, cpuSeconds *float64) {
	startedAt, createdUnixNano, ticks, ok := p.timesRaw()
	if !ok {
		return "", 0, nil
	}
	seconds := float64(ticks) / 1e7
	return startedAt, createdUnixNano, &seconds
}

func (p *Process) timesRaw() (startedAt string, createdUnixNano int64, cpuTicks uint64, ok bool) {
	var creation, exit, kernel, user windows.Filetime
	if windows.GetProcessTimes(p.handle, &creation, &exit, &kernel, &user) != nil {
		return "", 0, 0, false
	}
	if creation.LowDateTime != 0 || creation.HighDateTime != 0 {
		createdUnixNano = creation.Nanoseconds()
		startedAt = time.Unix(0, createdUnixNano).UTC().Format(time.RFC3339)
	}
	cpuTicks = (uint64(kernel.HighDateTime)<<32 | uint64(kernel.LowDateTime)) +
		(uint64(user.HighDateTime)<<32 | uint64(user.LowDateTime))
	return startedAt, createdUnixNano, cpuTicks, true
}

// CommandLine reads the command line through ProcessCommandLineInformation
// (class 60, Windows 8.1+). "" with no error is a process that has none. The
// line is as the process holds it: whoever passes it on masks it.
func (p *Process) CommandLine() (string, error) {
	if err := queryInformationProcess.Find(); err != nil {
		return "", err
	}
	buf := make([]byte, 8192)
	for attempt := 0; attempt < 3; attempt++ {
		var need uint32
		status, _, _ := queryInformationProcess.Call(uintptr(p.handle), 60,
			uintptr(unsafe.Pointer(&buf[0])), uintptr(len(buf)), uintptr(unsafe.Pointer(&need)))
		switch uint32(status) {
		case 0:
			us := (*windows.NTUnicodeString)(unsafe.Pointer(&buf[0]))
			if us.Buffer == nil || us.Length == 0 {
				return "", nil
			}
			return windows.UTF16ToString(unsafe.Slice(us.Buffer, int(us.Length)/2)), nil
		case 0xC0000004, 0xC0000023, 0x80000005: // length mismatch / buffer too small / overflow
			if int(need) <= len(buf) {
				return "", windows.NTStatus(status)
			}
			buf = make([]byte, need)
		default:
			return "", windows.NTStatus(status)
		}
	}
	return "", errors.New("procinfo: the command line kept growing")
}

// Account is the user the process runs as, "DOMAIN\name" or the SID when it has
// no name; "" when not told.
func (p *Process) Account() string {
	var token windows.Token
	if windows.OpenProcessToken(p.handle, windows.TOKEN_QUERY, &token) != nil {
		return ""
	}
	defer token.Close()
	user, err := token.GetTokenUser()
	if err != nil {
		return ""
	}
	name, domain, _, err := user.User.Sid.LookupAccount("")
	if err != nil {
		return user.User.Sid.String()
	}
	if domain == "" {
		return name
	}
	return domain + `\` + name
}

// SessionID is the session of the process; nil when not told. It needs no open
// process.
func SessionID(pid uint32) *uint32 {
	var sid uint32
	if windows.ProcessIdToSessionId(pid, &sid) != nil {
		return nil
	}
	return &sid
}

// Names are the image names of the running processes by number.
func Names() (map[uint32]string, error) {
	raw, err := enumerateRawProcesses(context.Background())
	if err != nil {
		return nil, err
	}
	names := make(map[uint32]string, len(raw))
	for _, r := range raw {
		names[r.pid] = r.name
	}
	return names, nil
}
