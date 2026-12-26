//go:build windows

package netdiag

import (
	"encoding/binary"
	"unsafe"

	"golang.org/x/sys/windows"
)

// A dual-mode socket (IPv6 with IPV6_V6ONLY off, bound to ::) is in the IPv6
// owner-PID table and again, as 0.0.0.0, in the IPv4 one. Windows' own cmdlets
// report it once. The same two rows also describe two separate sockets on
// 0.0.0.0:P and [::]:P, so a row is dropped only on proof that no IPv4 socket
// stands behind it; when the proof cannot be read, the row stays.

const (
	stateListen = "LISTEN"

	tcpTableOwnerModuleListener = 6

	nsiActive         = 1
	nsiUDPEndpoint    = 1
	nsiUDPKeySize     = 28 // SOCKADDR_INET
	nsiUDPStaticSize  = 32 // pid, padding, create time, flags, module info
	afInetInSockaddr  = 2
	nsiModuleIDLength = 24
	nsiModuleIDGUID   = 1
)

var (
	modNSI             = windows.NewLazySystemDLL("nsi.dll")
	procNsiAllocateGet = modNSI.NewProc("NsiAllocateAndGetTable")
	procNsiFreeTable   = modNSI.NewProc("NsiFreeTable")
	npiModuleIDUDP     = npiModuleID{
		length: nsiModuleIDLength,
		kind:   nsiModuleIDGUID,
		guid: windows.GUID{Data1: 0xeb004a02, Data2: 0x9b1a, Data3: 0x11d4,
			Data4: [8]byte{0x91, 0x23, 0x00, 0x50, 0x04, 0x77, 0x59, 0xbc}},
	}
)

type npiModuleID struct {
	length uint16
	_      uint16
	kind   uint32
	guid   windows.GUID
}

type mibTCPRowOwnerModule struct {
	state      uint32
	localAddr  uint32
	localPort  uint32
	remoteAddr uint32
	remotePort uint32
	owningPID  uint32
	created    int64
	moduleInfo [16]uint64
}

type mibTCP6RowOwnerModule struct {
	localAddr     [16]byte
	localScopeID  uint32
	localPort     uint32
	remoteAddr    [16]byte
	remoteScopeID uint32
	remotePort    uint32
	state         uint32
	owningPID     uint32
	created       int64
	moduleInfo    [16]uint64
}

type socketKey struct {
	pid  uint32
	port uint16
}

// mirrorCandidates names the sockets that have both a wildcard IPv4 and a
// wildcard IPv6 row in the given state.
func mirrorCandidates(v4, v6 []PortEntry, state string) map[socketKey]bool {
	wild6 := map[socketKey]bool{}
	for _, e := range v6 {
		if e.LocalAddress == "::" && e.State == state {
			wild6[socketKey{e.PID, e.LocalPort}] = true
		}
	}
	found := map[socketKey]bool{}
	for _, e := range v4 {
		k := socketKey{e.PID, e.LocalPort}
		if e.LocalAddress == "0.0.0.0" && e.State == state && wild6[k] {
			found[k] = true
		}
	}
	return found
}

// removeRows drops, per candidate, as many wildcard IPv4 rows as drop says.
// The rows of one key are identical, so which of them goes makes no difference.
func removeRows(v4 []PortEntry, state string, drop map[socketKey]int) []PortEntry {
	if len(drop) == 0 {
		return v4
	}
	kept := v4[:0]
	for _, e := range v4 {
		k := socketKey{e.PID, e.LocalPort}
		if e.LocalAddress == "0.0.0.0" && e.State == state && drop[k] > 0 {
			drop[k]--
			continue
		}
		kept = append(kept, e)
	}
	return kept
}

// dropTCPMirrors removes the IPv4 row of each dual-mode listener. Both rows of
// one socket carry the same creation time to the 100 ns; two sockets do not.
func dropTCPMirrors(v4, v6 []PortEntry) []PortEntry {
	candidates := mirrorCandidates(v4, v6, stateListen)
	if len(candidates) == 0 {
		return v4
	}
	created, ok := listenerCreationTimes(candidates)
	if !ok {
		return v4
	}
	return removeRows(v4, stateListen, created)
}

// listenerCreationTimes counts, per candidate, the IPv4 listeners whose
// creation time is also that of an IPv6 listener.
func listenerCreationTimes(candidates map[socketKey]bool) (map[socketKey]int, bool) {
	buf4, ok4, err4 := queryIPHelperTable(procGetExtendedTcpTable, windows.AF_INET, tcpTableOwnerModuleListener)
	buf6, ok6, err6 := queryIPHelperTable(procGetExtendedTcpTable, windows.AF_INET6, tcpTableOwnerModuleListener)
	if err4 != nil || err6 != nil || !ok4 || !ok6 {
		return nil, false
	}
	type stamp struct {
		key     socketKey
		created int64
	}
	wild6 := map[stamp]int{}
	for _, r := range moduleRows[mibTCP6RowOwnerModule](buf6) {
		k := socketKey{r.owningPID, decodePort(r.localPort)}
		if candidates[k] && r.localAddr == [16]byte{} && r.created != 0 {
			wild6[stamp{k, r.created}]++
		}
	}
	mirrors := map[socketKey]int{}
	for _, r := range moduleRows[mibTCPRowOwnerModule](buf4) {
		k := socketKey{r.owningPID, decodePort(r.localPort)}
		s := stamp{k, r.created}
		if r.localAddr == 0 && wild6[s] > 0 {
			wild6[s]--
			mirrors[k]++
		}
	}
	return mirrors, true
}

// moduleRows reads an OWNER_MODULE table: a DWORD count, 4 bytes of padding up
// to the 8-byte alignment of the rows, then the rows.
func moduleRows[T any](buf []uint32) []T {
	var row T
	if len(buf) < 3 {
		return nil
	}
	count := int(min(uint64(buf[0]), uint64(len(buf)-2)*4/uint64(unsafe.Sizeof(row))))
	if count == 0 {
		return nil
	}
	return unsafe.Slice((*T)(unsafe.Pointer(&buf[2])), count)
}

// dropUDPMirrors removes the IPv4 row of each dual-mode UDP socket. The IP
// Helper creation time is too coarse to tell two UDP sockets apart, so the
// count of real IPv4 sockets comes from the NSI endpoint table, the source of
// Get-NetUDPEndpoint.
func dropUDPMirrors(v4, v6 []PortEntry) []PortEntry {
	candidates := mirrorCandidates(v4, v6, "")
	if len(candidates) == 0 {
		return v4
	}
	real4, ok := wildcardUDP4Sockets()
	if !ok {
		return v4
	}
	rows := map[socketKey]int{}
	for _, e := range v4 {
		if e.LocalAddress == "0.0.0.0" {
			rows[socketKey{e.PID, e.LocalPort}]++
		}
	}
	drop := map[socketKey]int{}
	for k := range candidates {
		if extra := rows[k] - real4[k]; extra > 0 {
			drop[k] = extra
		}
	}
	return removeRows(v4, "", drop)
}

// wildcardUDP4Sockets counts the UDP sockets bound to 0.0.0.0, per owner and
// port. A dual-mode socket is not among them: NSI lists it as IPv6 only.
func wildcardUDP4Sockets() (map[socketKey]int, bool) {
	if procNsiAllocateGet.Find() != nil || procNsiFreeTable.Find() != nil {
		return nil, false
	}
	var keys, static unsafe.Pointer
	var count uint32
	ret, _, _ := procNsiAllocateGet.Call(
		nsiActive,
		uintptr(unsafe.Pointer(&npiModuleIDUDP)),
		nsiUDPEndpoint,
		uintptr(unsafe.Pointer(&keys)), nsiUDPKeySize,
		0, 0,
		0, 0,
		uintptr(unsafe.Pointer(&static)), nsiUDPStaticSize,
		uintptr(unsafe.Pointer(&count)),
		0,
	)
	// A size this Windows does not know fails the call here.
	if ret != 0 {
		return nil, false
	}
	defer procNsiFreeTable.Call(uintptr(keys), 0, 0, uintptr(static))
	out := map[socketKey]int{}
	if count == 0 || keys == nil || static == nil {
		return out, true
	}
	keyBytes := unsafe.Slice((*byte)(keys), int(count)*nsiUDPKeySize)
	staticBytes := unsafe.Slice((*byte)(static), int(count)*nsiUDPStaticSize)
	for i := range int(count) {
		k := keyBytes[i*nsiUDPKeySize:][:nsiUDPKeySize]
		if binary.LittleEndian.Uint16(k) != afInetInSockaddr || binary.LittleEndian.Uint32(k[4:]) != 0 {
			continue
		}
		pid := binary.LittleEndian.Uint32(staticBytes[i*nsiUDPStaticSize:])
		out[socketKey{pid, binary.BigEndian.Uint16(k[2:])}]++
	}
	return out, true
}
