//go:build windows && (amd64 || arm64)

package syswatch

import (
	"errors"
	"fmt"
	"unsafe"

	"golang.org/x/sys/windows"
)

// unixMs turns a time of Windows (100 ns since 1601) into Unix milliseconds.
func unixMs(filetime int64) int64 { return (filetime - 116444736000000000) / 10000 }

// listProcesses asks once for all processes; no handle to any of them is opened.
func listProcesses() ([]listed, error) {
	size := uint32(1 << 20)
	for range 6 {
		// uint64: the structures in the buffer must be aligned.
		buf := make([]uint64, size/8)
		var need uint32
		err := windows.NtQuerySystemInformation(windows.SystemProcessInformation, unsafe.Pointer(&buf[0]), size, &need)
		if errors.Is(err, windows.STATUS_INFO_LENGTH_MISMATCH) {
			size = max(need, size) + 256<<10
			continue
		}
		if err != nil {
			return nil, fmt.Errorf("syswatch: list processes: %w", err)
		}
		var all []listed
		for at := unsafe.Pointer(&buf[0]); ; {
			p := (*windows.SYSTEM_PROCESS_INFORMATION)(at)
			if p.UniqueProcessID != 0 {
				all = append(all, listed{pid: uint32(p.UniqueProcessID), ppid: uint32(p.InheritedFromUniqueProcessID),
					start: unixMs(p.CreateTime), name: p.ImageName.String()})
			}
			if p.NextEntryOffset == 0 {
				return all, nil
			}
			at = unsafe.Add(at, p.NextEntryOffset)
		}
	}
	return nil, errors.New("syswatch: the list of processes keeps growing")
}
