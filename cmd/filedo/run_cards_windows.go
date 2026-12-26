package main

import (
	"os"
	"sync"

	"golang.org/x/sys/windows"
)

// processStartTime is the creation time of a process (100 ns ticks since
// 1601), 0 when it cannot be read. A run card keeps it beside the process id,
// so a later process that got the same id is never taken for the run
// (FILEDO-0415).
func processStartTime(pid int) int64 {
	if pid <= 0 {
		return 0
	}
	h, err := windows.OpenProcess(windows.PROCESS_QUERY_LIMITED_INFORMATION, false, uint32(pid))
	if err != nil {
		return 0
	}
	defer windows.CloseHandle(h)
	var created, exited, kernel, user windows.Filetime
	if err := windows.GetProcessTimes(h, &created, &exited, &kernel, &user); err != nil {
		return 0
	}
	return int64(created.HighDateTime)<<32 | int64(created.LowDateTime)
}

var (
	ownStartOnce sync.Once
	ownStart     int64
)

func ownProcessStartTime() int64 {
	ownStartOnce.Do(func() { ownStart = processStartTime(os.Getpid()) })
	return ownStart
}
