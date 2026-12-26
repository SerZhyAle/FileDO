//go:build windows

package netdiag

import (
	"fmt"
	"net/netip"
	"unsafe"

	"golang.org/x/sys/windows"
)

// The owner-PID tables of GetExtendedTcpTable leave out a socket that holds a
// port and neither listens nor is connected. Windows keeps those in two tables
// of their own, the ones netstat -q and Get-NetTCPConnection (state Bound) read.
var (
	procGetBoundTCP4 = modIPHlpAPI.NewProc("InternalGetBoundTcpEndpointTable")
	procGetBoundTCP6 = modIPHlpAPI.NewProc("InternalGetBoundTcp6EndpointTable")

	modKernel32        = windows.NewLazySystemDLL("kernel32.dll")
	procGetProcessHeap = modKernel32.NewProc("GetProcessHeap")
	procHeapFree       = modKernel32.NewProc("HeapFree")
)

const stateBound = "BOUND"

// MIB_TCPROW2 and MIB_TCP6ROW2: every field is 4 bytes or a byte array, so the
// rows follow the DWORD row count without padding.
type mibTCPRow2 struct {
	state        uint32
	localAddr    uint32
	localPort    uint32
	remoteAddr   uint32
	remotePort   uint32
	owningPID    uint32
	offloadState uint32
}

type mibTCP6Row2 struct {
	localAddr     [16]byte
	localScopeID  uint32
	localPort     uint32
	remoteAddr    [16]byte
	remoteScopeID uint32
	remotePort    uint32
	state         uint32
	owningPID     uint32
	offloadState  uint32
}

// withBoundTable calls read with a table that Windows allocated on the process
// heap and frees it afterwards. A Windows without the export, and an empty
// table, give no rows and no error.
func withBoundTable(proc *windows.LazyProc, read func(count uint32, rows unsafe.Pointer)) error {
	if proc.Find() != nil {
		return nil
	}
	heap, _, _ := procGetProcessHeap.Call()
	var table unsafe.Pointer
	ret, _, _ := proc.Call(uintptr(unsafe.Pointer(&table)), heap, 0)
	switch errno := windows.Errno(ret); errno {
	case 0:
	case windows.ERROR_NO_DATA, windows.ERROR_NOT_SUPPORTED, windows.WSAEAFNOSUPPORT:
		return nil
	default:
		return fmt.Errorf("%s: %w", proc.Name, errno)
	}
	if table == nil {
		return nil
	}
	defer procHeapFree.Call(heap, 0, uintptr(table))
	if count := *(*uint32)(table); count > 0 {
		read(count, unsafe.Add(table, 4))
	}
	return nil
}

func listBoundTCP4() ([]PortEntry, error) {
	var out []PortEntry
	err := withBoundTable(procGetBoundTCP4, func(count uint32, first unsafe.Pointer) {
		for _, r := range unsafe.Slice((*mibTCPRow2)(first), count) {
			out = append(out, PortEntry{
				Protocol:      "tcp",
				LocalAddress:  ipv4String(r.localAddr),
				LocalPort:     decodePort(r.localPort),
				RemoteAddress: ipv4String(r.remoteAddr),
				RemotePort:    decodePort(r.remotePort),
				State:         stateBound,
				PID:           r.owningPID,
			})
		}
	})
	return out, err
}

func listBoundTCP6() ([]PortEntry, error) {
	var out []PortEntry
	err := withBoundTable(procGetBoundTCP6, func(count uint32, first unsafe.Pointer) {
		for _, r := range unsafe.Slice((*mibTCP6Row2)(first), count) {
			out = append(out, PortEntry{
				Protocol:      "tcp",
				LocalAddress:  netip.AddrFrom16(r.localAddr).String(),
				LocalPort:     decodePort(r.localPort),
				RemoteAddress: netip.AddrFrom16(r.remoteAddr).String(),
				RemotePort:    decodePort(r.remotePort),
				State:         stateBound,
				PID:           r.owningPID,
			})
		}
	})
	return out, err
}
