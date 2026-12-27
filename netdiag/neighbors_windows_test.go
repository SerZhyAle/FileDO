//go:build windows

package netdiag

import (
	"context"
	"encoding/binary"
	"net/netip"
	"testing"
	"unsafe"

	"golang.org/x/sys/windows"
)

func TestMibIPNetRow2Layout(t *testing.T) {
	var row mibIPNetRow2
	if got := unsafe.Sizeof(row); got != mibIPNetRow2Size {
		t.Fatalf("sizeof(mibIPNetRow2) = %d, want %d", got, mibIPNetRow2Size)
	}
	checks := []struct {
		name string
		got  uintptr
		want uintptr
	}{
		{"address", unsafe.Offsetof(row.address), 0},
		{"interfaceIndex", unsafe.Offsetof(row.interfaceIndex), 28},
		{"interfaceLuid", unsafe.Offsetof(row.interfaceLuid), 32},
		{"physicalAddress", unsafe.Offsetof(row.physicalAddress), 40},
		{"physicalAddressLength", unsafe.Offsetof(row.physicalAddressLength), 72},
		{"state", unsafe.Offsetof(row.state), 76},
		{"flags", unsafe.Offsetof(row.flags), 80},
		{"reachabilityTime", unsafe.Offsetof(row.reachabilityTime), 84},
	}
	for _, c := range checks {
		if c.got != c.want {
			t.Errorf("offsetof(%s) = %d, want %d", c.name, c.got, c.want)
		}
	}
}

func makeIPv4Row(ip string, ifIndex uint32, luid uint64, mac []byte, state uint32, flags byte) mibIPNetRow2 {
	var row mibIPNetRow2
	binary.LittleEndian.PutUint16(row.address[0:2], windows.AF_INET)
	addr := netip.MustParseAddr(ip).As4()
	copy(row.address[4:8], addr[:])
	row.interfaceIndex = ifIndex
	row.interfaceLuid = luid
	row.physicalAddressLength = uint32(len(mac))
	copy(row.physicalAddress[:], mac)
	row.state = state
	row.flags = flags
	return row
}

func makeIPv6Row(ip string, ifIndex uint32, luid uint64, mac []byte, state uint32, flags byte) mibIPNetRow2 {
	var row mibIPNetRow2
	binary.LittleEndian.PutUint16(row.address[0:2], windows.AF_INET6)
	addr := netip.MustParseAddr(ip).As16()
	copy(row.address[8:24], addr[:])
	row.interfaceIndex = ifIndex
	row.interfaceLuid = luid
	row.physicalAddressLength = uint32(len(mac))
	copy(row.physicalAddress[:], mac)
	row.state = state
	row.flags = flags
	return row
}

func TestParseNeighborRowsAndFiltering(t *testing.T) {
	names := interfaceNameMap{
		byLuid:  map[uint64]string{100: "Ethernet", 200: "Wi-Fi"},
		byIndex: map[uint32]string{5: "Ethernet", 9: "Wi-Fi"},
	}
	var unknownFamily mibIPNetRow2
	binary.LittleEndian.PutUint16(unknownFamily.address[0:2], 99)

	rows := []mibIPNetRow2{
		makeIPv6Row("fe80::1", 5, 100, []byte{0xaa, 0xbb, 0xcc, 0xdd, 0xee, 0x01}, nlnsReachable, ipNetFlagIsRouter),
		makeIPv4Row("192.168.1.10", 5, 100, []byte{0x00, 0x11, 0x22, 0x33, 0x44, 0x55}, nlnsStale, 0),
		makeIPv4Row("192.168.1.2", 5, 100, nil, nlnsUnreachable, ipNetFlagUnreachable),
		makeIPv6Row("fe80::1", 9, 200, []byte{0xaa, 0xbb, 0xcc, 0xdd, 0xee, 0x02}, nlnsDelay, 0),
		unknownFamily,
	}

	all, total := parseNeighborRows(rows, names, nil)
	if total != 4 || len(all) != 4 {
		t.Fatalf("all = (%d entries, total %d), want (4, 4)", len(all), total)
	}
	// Numeric IPv4 order before IPv6.
	if all[0].Address != "192.168.1.2" || all[1].Address != "192.168.1.10" || all[2].Address != "fe80::1" || all[3].Address != "fe80::1" {
		t.Fatalf("unexpected sort order: %+v", all)
	}
	if all[0].State != "unreachable" || !all[0].IsUnreachable || all[0].MAC != "" || all[0].Family != "ipv4" {
		t.Errorf("unexpected row 0: %+v", all[0])
	}
	if all[2].Interface != "Ethernet" || !all[2].IsRouter || all[2].MAC != "aa:bb:cc:dd:ee:01" || all[2].Family != "ipv6" {
		t.Errorf("unexpected row 2: %+v", all[2])
	}

	// Filter by unmapped IPv4-in-IPv6 literal.
	filtered, total := parseNeighborRows(rows, names, normalizeNeighborFilters([]netip.Addr{netip.MustParseAddr("::ffff:192.168.1.10")}))
	if total != 4 || len(filtered) != 1 || filtered[0].Address != "192.168.1.10" {
		t.Fatalf("ipv4-mapped filter = (%+v, total %d)", filtered, total)
	}

	// Filter by IPv6 with zone index and zone alias.
	byIdx, _ := parseNeighborRows(rows, names, normalizeNeighborFilters([]netip.Addr{netip.MustParseAddr("fe80::1%9")}))
	if len(byIdx) != 1 || byIdx[0].InterfaceIndex != 9 || byIdx[0].Interface != "Wi-Fi" {
		t.Fatalf("zone index filter = %+v", byIdx)
	}
	byAlias, _ := parseNeighborRows(rows, names, normalizeNeighborFilters([]netip.Addr{netip.MustParseAddr("fe80::1%ethernet")}))
	if len(byAlias) != 1 || byAlias[0].InterfaceIndex != 5 {
		t.Fatalf("zone alias filter = %+v", byAlias)
	}

	// Unmatched filter returns empty non-nil slice.
	none, total := parseNeighborRows(rows, names, normalizeNeighborFilters([]netip.Addr{netip.MustParseAddr("10.0.0.1")}))
	if total != 4 || none == nil || len(none) != 0 {
		t.Fatalf("unmatched filter = (%#v, total %d)", none, total)
	}
}

func TestNeighborStateName(t *testing.T) {
	cases := map[uint32]string{
		nlnsUnreachable: "unreachable",
		nlnsIncomplete:  "incomplete",
		nlnsProbe:       "probe",
		nlnsDelay:       "delay",
		nlnsStale:       "stale",
		nlnsReachable:   "reachable",
		nlnsPermanent:   "permanent",
		99:              "unknown_99",
	}
	for code, want := range cases {
		if got := neighborStateName(code); got != want {
			t.Errorf("neighborStateName(%d) = %q, want %q", code, got, want)
		}
	}
}

func TestListNeighborsLiveAndCanceled(t *testing.T) {
	ctx, cancel := context.WithCancel(context.Background())
	cancel()
	if _, _, err := ListNeighbors(ctx, nil); err == nil {
		t.Fatal("expected error for canceled context")
	}

	items, total, err := ListNeighbors(context.Background(), nil)
	if err != nil {
		t.Fatalf("ListNeighbors: %v", err)
	}
	if items == nil {
		t.Fatal("expected non-nil slice")
	}
	if total != len(items) {
		t.Fatalf("total %d != len(items) %d", total, len(items))
	}
	for _, n := range items {
		if n.Address == "" || (n.Family != "ipv4" && n.Family != "ipv6") || n.State == "" {
			t.Errorf("invalid neighbor entry: %+v", n)
		}
	}
}
