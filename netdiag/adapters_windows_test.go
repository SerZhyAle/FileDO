//go:build windows

package netdiag

import (
	"context"
	"strings"
	"testing"
	"unsafe"

	"golang.org/x/sys/windows"
)

func TestListAdaptersAllAndDefaultFiltering(t *testing.T) {
	ctx := context.Background()
	all, err := ListAdapters(ctx, AdapterFilter{All: true})
	if err != nil {
		t.Fatalf("ListAdapters(all): %v", err)
	}
	if len(all) == 0 {
		t.Fatal("expected at least one adapter with All=true")
	}
	foundLoopback := false
	for _, a := range all {
		if a.Name == "" {
			t.Errorf("adapter with empty Name: %+v", a)
		}
		if a.Status == "" || a.Type == "" {
			t.Errorf("adapter missing Status or Type: %+v", a)
		}
		if a.IsLoopback {
			foundLoopback = true
		}
	}
	if !foundLoopback {
		t.Fatalf("expected loopback adapter in All=true result: %+v", all)
	}

	active, err := ListAdapters(ctx, AdapterFilter{})
	if err != nil {
		t.Fatalf("ListAdapters(default): %v", err)
	}
	for _, a := range active {
		if a.IsLoopback {
			t.Errorf("default filter leaked loopback adapter: %+v", a)
		}
		if !a.IsUp {
			t.Errorf("default filter leaked non-up adapter: %+v", a)
		}
	}
}

func TestListAdaptersMatchFilter(t *testing.T) {
	ctx := context.Background()
	all, err := ListAdapters(ctx, AdapterFilter{All: true})
	if err != nil {
		t.Fatalf("ListAdapters(all): %v", err)
	}
	if len(all) == 0 {
		t.Fatal("no adapters available")
	}
	needle := strings.ToUpper(all[0].Name)
	matched, err := ListAdapters(ctx, AdapterFilter{All: true, Match: needle})
	if err != nil {
		t.Fatalf("ListAdapters(match=%q): %v", needle, err)
	}
	if len(matched) == 0 {
		t.Fatalf("expected match for %q", needle)
	}

	none, err := ListAdapters(ctx, AdapterFilter{All: true, Match: "__no_such_filedo_adapter_xyz__"})
	if err != nil {
		t.Fatalf("ListAdapters(no match): %v", err)
	}
	if none == nil || len(none) != 0 {
		t.Fatalf("expected non-nil empty slice for unmatched filter, got %#v", none)
	}
}

func TestListAdaptersCanceledContext(t *testing.T) {
	ctx, cancel := context.WithCancel(context.Background())
	cancel()
	if _, err := ListAdapters(ctx, AdapterFilter{}); err == nil {
		t.Fatal("expected error for canceled context")
	}
}

func TestAdapterHelpers(t *testing.T) {
	if got := formatMAC([]byte{0x00, 0x1a, 0x2b, 0x3c, 0x4d, 0x5e}, 6); got != "00:1a:2b:3c:4d:5e" {
		t.Errorf("formatMAC = %q", got)
	}
	if got := formatMAC([]byte{0x01, 0x02}, 10); got != "01:02" {
		t.Errorf("formatMAC clamped = %q", got)
	}
	if got := formatMAC(nil, 0); got != "" {
		t.Errorf("formatMAC empty = %q", got)
	}
	if s, up := adapterStatus(windows.IfOperStatusUp); s != "up" || !up {
		t.Errorf("adapterStatus(up) = (%q, %v)", s, up)
	}
	if s, up := adapterStatus(windows.IfOperStatusDown); s != "down" || up {
		t.Errorf("adapterStatus(down) = (%q, %v)", s, up)
	}
	if got := adapterTypeName(windows.IF_TYPE_SOFTWARE_LOOPBACK); got != "loopback" {
		t.Errorf("adapterTypeName(loopback) = %q", got)
	}
	uniq := appendUnique(nil, "a")
	uniq = appendUnique(uniq, "a")
	uniq = appendUnique(uniq, "b")
	if len(uniq) != 2 || uniq[0] != "a" || uniq[1] != "b" {
		t.Errorf("appendUnique = %v", uniq)
	}
}

func makeTestIfRow2(index uint32, guid windows.GUID, alias, desc string, flags byte, oper, ifType uint32, mac []byte, mtu uint32) mibIfRow2 {
	var row mibIfRow2
	row.interfaceIndex = index
	row.interfaceGuid = guid
	copy(row.alias[:], windows.StringToUTF16(alias))
	copy(row.description[:], windows.StringToUTF16(desc))
	row.interfaceAndOperStatusFlags = flags
	row.operStatus = oper
	row.ifType = ifType
	row.mtu = mtu
	row.physicalAddressLength = uint32(len(mac))
	copy(row.physicalAddress[:], mac)
	return row
}

func TestMibIfRow2Layout(t *testing.T) {
	var row mibIfRow2
	if got := unsafe.Sizeof(row); got != mibIfRow2Size {
		t.Fatalf("sizeof(mibIfRow2) = %d, want %d", got, mibIfRow2Size)
	}
	checks := []struct {
		name string
		got  uintptr
		want uintptr
	}{
		{"interfaceIndex", unsafe.Offsetof(row.interfaceIndex), 8},
		{"interfaceGuid", unsafe.Offsetof(row.interfaceGuid), 12},
		{"alias", unsafe.Offsetof(row.alias), 28},
		{"description", unsafe.Offsetof(row.description), 542},
		{"physicalAddressLength", unsafe.Offsetof(row.physicalAddressLength), 1056},
		{"physicalAddress", unsafe.Offsetof(row.physicalAddress), 1060},
		{"mtu", unsafe.Offsetof(row.mtu), 1124},
		{"ifType", unsafe.Offsetof(row.ifType), 1128},
		{"interfaceAndOperStatusFlags", unsafe.Offsetof(row.interfaceAndOperStatusFlags), 1152},
		{"operStatus", unsafe.Offsetof(row.operStatus), 1156},
		{"networkGuid", unsafe.Offsetof(row.networkGuid), 1168},
		{"transmitLinkSpeed", unsafe.Offsetof(row.transmitLinkSpeed), 1192},
	}
	for _, c := range checks {
		if c.got != c.want {
			t.Errorf("offsetof(%s) = %d, want %d", c.name, c.got, c.want)
		}
	}
}

func TestMergeHardwareAdaptersWithoutIP(t *testing.T) {
	gEth := windows.GUID{Data1: 0x1d10866e, Data2: 0xc217, Data3: 0x4e07, Data4: [8]byte{0xae, 0x2a, 0xc5, 0xad, 0x35, 0x23, 0xc3, 0x12}}
	gSeenIdx := windows.GUID{Data1: 0x00000002}
	gSeenGUID := windows.GUID{Data1: 0x00000003}
	gDown := windows.GUID{Data1: 0x00000004}

	rows := []mibIfRow2{
		// Unbound physical NIC (e.g. Hyper-V switch uplink) -> must be included.
		makeTestIfRow2(5, gEth, "Ethernet", "Realtek Gaming 2.5GbE Family Controller", ifFlagHardwareInterface|0x04, windows.IfOperStatusUp, windows.IF_TYPE_ETHERNET_CSMACD, []byte{0x04, 0x7c, 0x16, 0x45, 0x65, 0x0c}, 1500),
		// Duplicate of the same unbound NIC -> must not appear twice.
		makeTestIfRow2(5, gEth, "Ethernet", "Realtek Gaming 2.5GbE Family Controller", ifFlagHardwareInterface|0x04, windows.IfOperStatusUp, windows.IF_TYPE_ETHERNET_CSMACD, []byte{0x04, 0x7c, 0x16, 0x45, 0x65, 0x0c}, 1500),
		// Already seen by ifIndex -> skipped.
		makeTestIfRow2(16, gSeenIdx, "Wi-Fi", "Intel Wi-Fi", ifFlagHardwareInterface, windows.IfOperStatusUp, windows.IF_TYPE_IEEE80211, []byte{0x70, 0x1a, 0xb8, 0xe7, 0x8f, 0x7e}, 1500),
		// Already seen by GUID (different casing/braces) -> skipped.
		makeTestIfRow2(99, gSeenGUID, "Other", "Other NIC", ifFlagHardwareInterface, windows.IfOperStatusUp, windows.IF_TYPE_ETHERNET_CSMACD, nil, 1500),
		// Down physical NIC -> included only with All=true.
		makeTestIfRow2(21, gDown, "Ethernet 2", "Backup NIC", ifFlagHardwareInterface, windows.IfOperStatusDown, windows.IF_TYPE_ETHERNET_CSMACD, nil, 1500),
		// Non-hardware virtual switch adapter -> excluded.
		makeTestIfRow2(19, windows.GUID{Data1: 0x00000005}, "vSwitch (ext25)", "Hyper-V Virtual Switch Extension Adapter #2", 0, windows.IfOperStatusUp, windows.IF_TYPE_ETHERNET_CSMACD, nil, 1500),
		// Filter pseudo-interface -> excluded.
		makeTestIfRow2(20, windows.GUID{Data1: 0x00000006}, "Ethernet-WFP", "WFP Filter", ifFlagHardwareInterface|ifFlagFilterInterface, windows.IfOperStatusUp, windows.IF_TYPE_ETHERNET_CSMACD, nil, 1500),
	}

	candidates := make([]hardwareAdapterRow, 0, len(rows))
	for i := range rows {
		if hw, ok := adapterFromIfRow2(&rows[i]); ok {
			candidates = append(candidates, hw)
		}
	}
	if len(candidates) != 5 {
		t.Fatalf("adapterFromIfRow2 kept %d rows, want 5", len(candidates))
	}

	makeSeen := func() adapterSeen {
		s := newAdapterSeen()
		s.mark(16, 0, "")
		s.mark(0, 0, strings.ToUpper(gSeenGUID.String()))
		return s
	}

	all := mergeUnboundHardwareAdapters(nil, makeSeen(), candidates, AdapterFilter{All: true})
	if len(all) != 2 || all[0].Name != "Ethernet" || all[1].Name != "Ethernet 2" {
		t.Fatalf("All=true merged = %+v, want [Ethernet, Ethernet 2]", all)
	}
	eth := all[0]
	if eth.Description != "Realtek Gaming 2.5GbE Family Controller" || eth.Status != "up" || eth.Type != "ethernet" || eth.MAC != "04:7c:16:45:65:0c" || eth.MTU != 1500 || !eth.IsUp || eth.IsLoopback {
		t.Errorf("unexpected Ethernet entry: %+v", eth)
	}
	if len(eth.IPv4) != 0 || len(eth.IPv6) != 0 {
		t.Errorf("unbound Ethernet unexpectedly has IPs: %+v", eth)
	}

	active := mergeUnboundHardwareAdapters(nil, makeSeen(), candidates, AdapterFilter{})
	if len(active) != 1 || active[0].Name != "Ethernet" {
		t.Fatalf("All=false merged = %+v, want [Ethernet]", active)
	}

	matched := mergeUnboundHardwareAdapters(nil, makeSeen(), candidates, AdapterFilter{All: true, Match: "realtek"})
	if len(matched) != 1 || matched[0].Name != "Ethernet" {
		t.Fatalf("Match=realtek merged = %+v, want [Ethernet]", matched)
	}
}

func TestListAdaptersIncludesHardwareAdapters(t *testing.T) {
	hwRows, err := listHardwareAdapters()
	if err != nil {
		t.Fatalf("listHardwareAdapters: %v", err)
	}
	all, err := ListAdapters(context.Background(), AdapterFilter{All: true})
	if err != nil {
		t.Fatalf("ListAdapters(all): %v", err)
	}
	present := make(map[string]bool, len(all))
	for _, a := range all {
		present[a.Name+"\x00"+a.Description] = true
	}
	for _, hw := range hwRows {
		key := hw.entry.Name + "\x00" + hw.entry.Description
		if !present[key] {
			t.Errorf("ListAdapters(all) omitted hardware adapter %q (%q)", hw.entry.Name, hw.entry.Description)
		}
	}
}
