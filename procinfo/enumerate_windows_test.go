//go:build windows

package procinfo

import (
	"context"
	"testing"
	"unsafe"

	"golang.org/x/sys/windows"
)

// toolhelpProcesses is the list as the earlier reader gave it, the reference
// for the system information call (FILEDO-1115).
func toolhelpProcesses(t *testing.T) map[uint32]rawProcess {
	t.Helper()
	snapshot, err := windows.CreateToolhelp32Snapshot(windows.TH32CS_SNAPPROCESS, 0)
	if err != nil {
		t.Fatal(err)
	}
	defer windows.CloseHandle(snapshot)

	out := map[uint32]rawProcess{}
	entry := windows.ProcessEntry32{Size: uint32(unsafe.Sizeof(windows.ProcessEntry32{}))}
	for err = windows.Process32First(snapshot, &entry); err == nil; err = windows.Process32Next(snapshot, &entry) {
		out[entry.ProcessID] = rawProcess{
			pid:       entry.ProcessID,
			parentPID: entry.ParentProcessID,
			name:      windows.UTF16ToString(entry.ExeFile[:]),
		}
	}
	return out
}

// Processes start and end while the test runs, so only the ones both readers of
// the reference saw, before and after, are compared.
func TestEnumerateRawProcessesMatchesToolhelp(t *testing.T) {
	before := toolhelpProcesses(t)
	raw, err := enumerateRawProcesses(context.Background())
	if err != nil {
		t.Fatal(err)
	}
	after := toolhelpProcesses(t)

	got := make(map[uint32]rawProcess, len(raw))
	for _, r := range raw {
		got[r.pid] = r
	}
	compared := 0
	for pid, want := range before {
		if after[pid] != want {
			continue
		}
		compared++
		// Toolhelp tells only the identity; the measured fields are not compared.
		have := got[pid]
		if have.pid != want.pid || have.parentPID != want.parentPID || have.name != want.name {
			t.Errorf("pid %d: got %+v, want %+v", pid, have, want)
		}
	}
	if compared < 10 {
		t.Fatalf("only %d processes compared", compared)
	}
	t.Logf("compared %d processes", compared)
}
