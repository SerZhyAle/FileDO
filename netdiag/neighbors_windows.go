//go:build windows

package netdiag

import (
	"context"
	"encoding/binary"
	"errors"
	"fmt"
	"net/netip"
	"sort"
	"strconv"
	"strings"
	"syscall"
	"unsafe"

	"golang.org/x/sys/windows"
)

const (
	mibIPNetRow2Size      = 88
	mibIPNetTable2HdrSize = 8

	nlnsUnreachable = 0
	nlnsIncomplete  = 1
	nlnsProbe       = 2
	nlnsDelay       = 3
	nlnsStale       = 4
	nlnsReachable   = 5
	nlnsPermanent   = 6

	ipNetFlagIsRouter    = 0x01
	ipNetFlagUnreachable = 0x02
)

var procGetIpNetTable2 = modIPHlpAPI.NewProc("GetIpNetTable2")

// mibIPNetRow2 mirrors Windows MIB_IPNET_ROW2 on amd64 (88 bytes).
type mibIPNetRow2 struct {
	address               [28]byte // SOCKADDR_INET
	interfaceIndex        uint32
	interfaceLuid         uint64
	physicalAddress       [32]byte
	physicalAddressLength uint32
	state                 uint32
	flags                 byte
	_                     [3]byte
	reachabilityTime      uint32
}

// NeighborEntry describes a single IPv4 or IPv6 neighbor (ARP/ND) cache entry
// from Windows GetIpNetTable2.
type NeighborEntry struct {
	Address        string `json:"address"`
	Family         string `json:"family"`
	MAC            string `json:"mac,omitempty"`
	State          string `json:"state"`
	Interface      string `json:"interface,omitempty"`
	InterfaceIndex uint32 `json:"interfaceIndex"`
	IsRouter       bool   `json:"isRouter,omitempty"`
	IsUnreachable  bool   `json:"isUnreachable,omitempty"`
}

type interfaceNameMap struct {
	byLuid  map[uint64]string
	byIndex map[uint32]string
}

func (m interfaceNameMap) lookup(luid uint64, index uint32) string {
	if luid != 0 {
		if name, ok := m.byLuid[luid]; ok && name != "" {
			return name
		}
	}
	if index != 0 {
		if name, ok := m.byIndex[index]; ok && name != "" {
			return name
		}
	}
	return ""
}

// ListNeighbors reads the local IPv4/IPv6 neighbor (ARP/ND) table via
// GetIpNetTable2(AF_UNSPEC) without sending traffic or requiring administrator
// rights. When filters is non-empty, only matching addresses are returned. It
// returns the matched entries (never nil) and the total count in the OS table
// before filtering.
func ListNeighbors(ctx context.Context, filters []netip.Addr) ([]NeighborEntry, int, error) {
	if err := ctx.Err(); err != nil {
		return nil, 0, err
	}
	names, err := listInterfaceNames()
	if err != nil {
		return nil, 0, err
	}
	if err := ctx.Err(); err != nil {
		return nil, 0, err
	}

	var table uintptr
	r1, _, _ := procGetIpNetTable2.Call(uintptr(windows.AF_UNSPEC), uintptr(unsafe.Pointer(&table)))
	if r1 != 0 {
		syserr := syscall.Errno(r1)
		if errors.Is(syserr, windows.ERROR_NO_DATA) || errors.Is(syserr, windows.ERROR_NOT_FOUND) {
			return make([]NeighborEntry, 0), 0, nil
		}
		return nil, 0, fmt.Errorf("GetIpNetTable2: %w", syserr)
	}
	if table == 0 {
		return make([]NeighborEntry, 0), 0, nil
	}
	defer procFreeMibTable.Call(table)

	numEntries := *(*uint32)(unsafe.Pointer(table))
	if uint64(numEntries) > uint64(maxTableBytes/mibIPNetRow2Size) {
		return nil, 0, fmt.Errorf("GetIpNetTable2 returned %d entries exceeding limit", numEntries)
	}
	if numEntries == 0 {
		return make([]NeighborEntry, 0), 0, nil
	}

	rows := unsafe.Slice((*mibIPNetRow2)(unsafe.Pointer(table+mibIPNetTable2HdrSize)), int(numEntries))
	normFilters := normalizeNeighborFilters(filters)
	entries, total := parseNeighborRows(rows, names, normFilters)
	return entries, total, nil
}

func listInterfaceNames() (interfaceNameMap, error) {
	names := interfaceNameMap{
		byLuid:  make(map[uint64]string),
		byIndex: make(map[uint32]string),
	}
	var table uintptr
	r1, _, _ := procGetIfTable2Ex.Call(uintptr(mibIfTableNormal), uintptr(unsafe.Pointer(&table)))
	if r1 != 0 {
		err := syscall.Errno(r1)
		if errors.Is(err, windows.ERROR_NO_DATA) {
			return names, nil
		}
		return names, fmt.Errorf("GetIfTable2Ex: %w", err)
	}
	if table == 0 {
		return names, nil
	}
	defer procFreeMibTable.Call(table)

	numEntries := *(*uint32)(unsafe.Pointer(table))
	if uint64(numEntries) > uint64(maxTableBytes/mibIfRow2Size) {
		return names, fmt.Errorf("GetIfTable2Ex returned %d entries exceeding limit", numEntries)
	}
	if numEntries == 0 {
		return names, nil
	}
	rows := unsafe.Slice((*mibIfRow2)(unsafe.Pointer(table+mibIfTable2HeaderSize)), int(numEntries))
	for i := range rows {
		row := &rows[i]
		name := windows.UTF16ToString(row.alias[:])
		if name == "" {
			name = windows.UTF16ToString(row.description[:])
		}
		if name == "" {
			continue
		}
		if row.interfaceLuid != 0 {
			names.byLuid[row.interfaceLuid] = name
		}
		if row.interfaceIndex != 0 {
			names.byIndex[row.interfaceIndex] = name
		}
	}
	return names, nil
}

type parsedNeighbor struct {
	addr  netip.Addr
	entry NeighborEntry
}

func normalizeNeighborFilters(filters []netip.Addr) []netip.Addr {
	if len(filters) == 0 {
		return nil
	}
	out := make([]netip.Addr, 0, len(filters))
	for _, f := range filters {
		if !f.IsValid() {
			continue
		}
		zone := f.Zone()
		unmapped := f.WithZone("").Unmap()
		if zone != "" {
			unmapped = unmapped.WithZone(zone)
		}
		out = append(out, unmapped)
	}
	return out
}

func parseNeighborRows(rows []mibIPNetRow2, names interfaceNameMap, filters []netip.Addr) ([]NeighborEntry, int) {
	matched := make([]parsedNeighbor, 0)
	total := 0
	for i := range rows {
		row := &rows[i]
		addr, family := sockaddrInetAddr(row.address)
		if !addr.IsValid() {
			continue
		}
		total++
		entry := NeighborEntry{
			Address:        addr.String(),
			Family:         family,
			MAC:            formatMAC(row.physicalAddress[:], row.physicalAddressLength),
			State:          neighborStateName(row.state),
			Interface:      names.lookup(row.interfaceLuid, row.interfaceIndex),
			InterfaceIndex: row.interfaceIndex,
			IsRouter:       row.flags&ipNetFlagIsRouter != 0,
			IsUnreachable:  row.flags&ipNetFlagUnreachable != 0,
		}
		if !neighborMatchesFilter(entry, addr, filters) {
			continue
		}
		matched = append(matched, parsedNeighbor{addr: addr, entry: entry})
	}
	sort.Slice(matched, func(i, j int) bool {
		a, b := matched[i], matched[j]
		if cmp := a.addr.Compare(b.addr); cmp != 0 {
			return cmp < 0
		}
		if a.entry.InterfaceIndex != b.entry.InterfaceIndex {
			return a.entry.InterfaceIndex < b.entry.InterfaceIndex
		}
		if a.entry.Interface != b.entry.Interface {
			return a.entry.Interface < b.entry.Interface
		}
		if a.entry.MAC != b.entry.MAC {
			return a.entry.MAC < b.entry.MAC
		}
		return a.entry.State < b.entry.State
	})
	out := make([]NeighborEntry, len(matched))
	for i := range matched {
		out[i] = matched[i].entry
	}
	return out, total
}

func neighborMatchesFilter(entry NeighborEntry, addr netip.Addr, filters []netip.Addr) bool {
	if len(filters) == 0 {
		return true
	}
	for _, f := range filters {
		if f.WithZone("") != addr {
			continue
		}
		if z := f.Zone(); z != "" && z != strconv.FormatUint(uint64(entry.InterfaceIndex), 10) && !strings.EqualFold(z, entry.Interface) {
			continue
		}
		return true
	}
	return false
}

func sockaddrInetAddr(raw [28]byte) (netip.Addr, string) {
	family := binary.LittleEndian.Uint16(raw[0:2])
	switch family {
	case windows.AF_INET:
		var b [4]byte
		copy(b[:], raw[4:8])
		return netip.AddrFrom4(b), "ipv4"
	case windows.AF_INET6:
		var b [16]byte
		copy(b[:], raw[8:24])
		return netip.AddrFrom16(b), "ipv6"
	default:
		return netip.Addr{}, ""
	}
}

func neighborStateName(state uint32) string {
	switch state {
	case nlnsUnreachable:
		return "unreachable"
	case nlnsIncomplete:
		return "incomplete"
	case nlnsProbe:
		return "probe"
	case nlnsDelay:
		return "delay"
	case nlnsStale:
		return "stale"
	case nlnsReachable:
		return "reachable"
	case nlnsPermanent:
		return "permanent"
	default:
		return fmt.Sprintf("unknown_%d", state)
	}
}
