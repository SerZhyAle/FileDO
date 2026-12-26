//go:build windows

package netdiag

import (
	"context"
	"errors"
	"fmt"
	"net"
	"sort"
	"strings"
	"syscall"
	"unsafe"

	"golang.org/x/sys/windows"
)

const (
	maxAdapterRetries       = 8
	mibIfTableNormal        = 0
	ifFlagHardwareInterface = 0x01
	ifFlagFilterInterface   = 0x02
	mibIfRow2Size           = 1352
	mibIfTable2HeaderSize   = 8
)

var (
	procGetIfTable2Ex = modIPHlpAPI.NewProc("GetIfTable2Ex")
	procFreeMibTable  = modIPHlpAPI.NewProc("FreeMibTable")
)

// mibIfRow2 mirrors Windows MIB_IF_ROW2 on amd64 (1352 bytes).
type mibIfRow2 struct {
	interfaceLuid               uint64
	interfaceIndex              uint32
	interfaceGuid               windows.GUID
	alias                       [257]uint16
	description                 [257]uint16
	physicalAddressLength       uint32
	physicalAddress             [32]byte
	permanentPhysicalAddress    [32]byte
	mtu                         uint32
	ifType                      uint32
	tunnelType                  uint32
	mediaType                   uint32
	physicalMediumType          uint32
	accessType                  uint32
	directionType               uint32
	interfaceAndOperStatusFlags byte
	operStatus                  uint32
	adminStatus                 uint32
	mediaConnectState           uint32
	networkGuid                 windows.GUID
	connectionType              uint32
	transmitLinkSpeed           uint64
	receiveLinkSpeed            uint64
	stats                       [18]uint64
}

type hardwareAdapterRow struct {
	ifIndex uint32
	guid    string
	entry   AdapterEntry
}

type adapterSeen struct {
	indexes map[uint32]bool
	guids   map[string]bool
}

func newAdapterSeen() adapterSeen {
	return adapterSeen{
		indexes: make(map[uint32]bool),
		guids:   make(map[string]bool),
	}
}

func normalizeGUID(s string) string {
	return strings.Trim(strings.ToLower(strings.TrimSpace(s)), "{}")
}

func (s adapterSeen) mark(ifIndex, ipv6IfIndex uint32, guid string) {
	if ifIndex != 0 {
		s.indexes[ifIndex] = true
	}
	if ipv6IfIndex != 0 {
		s.indexes[ipv6IfIndex] = true
	}
	if g := normalizeGUID(guid); g != "" {
		s.guids[g] = true
	}
}

func (s adapterSeen) has(ifIndex uint32, guid string) bool {
	if ifIndex != 0 && s.indexes[ifIndex] {
		return true
	}
	if g := normalizeGUID(guid); g != "" && s.guids[g] {
		return true
	}
	return false
}

// AdapterEntry describes a local network adapter from GetAdaptersAddresses.
type AdapterEntry struct {
	Name        string   `json:"name"`
	Description string   `json:"description,omitempty"`
	Status      string   `json:"status"`
	Type        string   `json:"type"`
	MAC         string   `json:"mac,omitempty"`
	MTU         uint32   `json:"mtu"`
	IPv4        []string `json:"ipv4,omitempty"`
	IPv6        []string `json:"ipv6,omitempty"`
	Gateways    []string `json:"gateways,omitempty"`
	DNSServers  []string `json:"dnsServers,omitempty"`
	IsLoopback  bool     `json:"isLoopback"`
	IsUp        bool     `json:"isUp"`
}

// AdapterFilter narrows the entries returned by ListAdapters.
type AdapterFilter struct {
	All   bool   // false keeps active non-loopback adapters only
	Match string // case-insensitive substring match against Name, Description, or IP strings
}

// ListAdapters queries Windows GetAdaptersAddresses with prefix and gateway
// flags, supplements it with unbound hardware non-filter interfaces from
// GetIfTable2Ex (for example physical NICs bound to a Hyper-V external switch),
// applies filter, and returns adapters in deterministic order.
func ListAdapters(ctx context.Context, filter AdapterFilter) ([]AdapterEntry, error) {
	if err := ctx.Err(); err != nil {
		return nil, err
	}
	const flags = windows.GAA_FLAG_INCLUDE_PREFIX | windows.GAA_FLAG_INCLUDE_GATEWAYS

	bufSize := uint32(32768)
	var buf []byte
	for attempt := range maxAdapterRetries {
		if err := ctx.Err(); err != nil {
			return nil, err
		}
		buf = make([]byte, bufSize)
		size := bufSize
		first := (*windows.IpAdapterAddresses)(unsafe.Pointer(&buf[0]))
		err := windows.GetAdaptersAddresses(windows.AF_UNSPEC, flags, 0, first, &size)
		if err == nil {
			entries, seen := parseAdapters(first, filter)
			hwRows, herr := listHardwareAdapters()
			if herr != nil {
				return nil, herr
			}
			entries = mergeUnboundHardwareAdapters(entries, seen, hwRows, filter)
			sortAdapters(entries)
			return entries, nil
		}
		if errors.Is(err, windows.ERROR_NO_DATA) {
			hwRows, herr := listHardwareAdapters()
			if herr != nil {
				return nil, herr
			}
			entries := mergeUnboundHardwareAdapters(make([]AdapterEntry, 0), newAdapterSeen(), hwRows, filter)
			sortAdapters(entries)
			return entries, nil
		}
		if errors.Is(err, windows.ERROR_BUFFER_OVERFLOW) {
			if size > maxTableBytes {
				return nil, fmt.Errorf("GetAdaptersAddresses requested buffer %d bytes exceeding limit", size)
			}
			if size > bufSize {
				bufSize = size + 4096
			} else {
				bufSize *= 2
			}
			continue
		}
		return nil, fmt.Errorf("GetAdaptersAddresses (attempt %d): %w", attempt+1, err)
	}
	return nil, fmt.Errorf("GetAdaptersAddresses: exceeded %d buffer retries", maxAdapterRetries)
}

func parseAdapters(first *windows.IpAdapterAddresses, filter AdapterFilter) ([]AdapterEntry, adapterSeen) {
	match := strings.ToLower(strings.TrimSpace(filter.Match))
	entries := make([]AdapterEntry, 0)
	seen := newAdapterSeen()

	for aa := first; aa != nil; aa = aa.Next {
		adapterGUID := windows.BytePtrToString(aa.AdapterName)
		seen.mark(aa.IfIndex, aa.Ipv6IfIndex, adapterGUID)

		name := windows.UTF16PtrToString(aa.FriendlyName)
		if name == "" {
			name = adapterGUID
		}
		status, isUp := adapterStatus(aa.OperStatus)
		isLoopback := aa.IfType == windows.IF_TYPE_SOFTWARE_LOOPBACK

		if !filter.All && (!isUp || isLoopback) {
			continue
		}

		entry := AdapterEntry{
			Name:        name,
			Description: windows.UTF16PtrToString(aa.Description),
			Status:      status,
			Type:        adapterTypeName(aa.IfType),
			MAC:         formatMAC(aa.PhysicalAddress[:], aa.PhysicalAddressLength),
			MTU:         aa.Mtu,
			IsLoopback:  isLoopback,
			IsUp:        isUp,
		}

		for u := aa.FirstUnicastAddress; u != nil; u = u.Next {
			ip := socketAddrIP(u.Address)
			if ip == nil {
				continue
			}
			if v4 := ip.To4(); v4 != nil {
				entry.IPv4 = appendUnique(entry.IPv4, v4.String())
			} else if len(ip) == net.IPv6len {
				entry.IPv6 = appendUnique(entry.IPv6, ip.String())
			}
		}

		for g := aa.FirstGatewayAddress; g != nil; g = g.Next {
			if s := socketAddrIPString(g.Address); s != "" {
				entry.Gateways = appendUnique(entry.Gateways, s)
			}
		}

		for d := aa.FirstDnsServerAddress; d != nil; d = d.Next {
			if s := socketAddrIPString(d.Address); s != "" {
				entry.DNSServers = appendUnique(entry.DNSServers, s)
			}
		}

		if match != "" && !adapterMatches(entry, match) {
			continue
		}
		entries = append(entries, entry)
	}

	return entries, seen
}

func listHardwareAdapters() ([]hardwareAdapterRow, error) {
	var table uintptr
	r1, _, _ := procGetIfTable2Ex.Call(uintptr(mibIfTableNormal), uintptr(unsafe.Pointer(&table)))
	if r1 != 0 {
		err := syscall.Errno(r1)
		if errors.Is(err, windows.ERROR_NO_DATA) {
			return nil, nil
		}
		return nil, fmt.Errorf("GetIfTable2Ex: %w", err)
	}
	if table == 0 {
		return nil, nil
	}
	defer procFreeMibTable.Call(table)

	numEntries := *(*uint32)(unsafe.Pointer(table))
	if uint64(numEntries) > uint64(maxTableBytes/mibIfRow2Size) {
		return nil, fmt.Errorf("GetIfTable2Ex returned %d entries exceeding limit", numEntries)
	}
	if numEntries == 0 {
		return nil, nil
	}
	rows := unsafe.Slice((*mibIfRow2)(unsafe.Pointer(table+mibIfTable2HeaderSize)), int(numEntries))
	out := make([]hardwareAdapterRow, 0, len(rows))
	for i := range rows {
		if hw, ok := adapterFromIfRow2(&rows[i]); ok {
			out = append(out, hw)
		}
	}
	return out, nil
}

func adapterFromIfRow2(row *mibIfRow2) (hardwareAdapterRow, bool) {
	if row.interfaceAndOperStatusFlags&ifFlagHardwareInterface == 0 {
		return hardwareAdapterRow{}, false
	}
	if row.interfaceAndOperStatusFlags&ifFlagFilterInterface != 0 {
		return hardwareAdapterRow{}, false
	}
	desc := windows.UTF16ToString(row.description[:])
	guid := row.interfaceGuid.String()
	name := windows.UTF16ToString(row.alias[:])
	if name == "" {
		name = desc
	}
	if name == "" {
		name = guid
	}
	status, isUp := adapterStatus(row.operStatus)
	return hardwareAdapterRow{
		ifIndex: row.interfaceIndex,
		guid:    guid,
		entry: AdapterEntry{
			Name:        name,
			Description: desc,
			Status:      status,
			Type:        adapterTypeName(row.ifType),
			MAC:         formatMAC(row.physicalAddress[:], row.physicalAddressLength),
			MTU:         row.mtu,
			IsLoopback:  row.ifType == windows.IF_TYPE_SOFTWARE_LOOPBACK,
			IsUp:        isUp,
		},
	}, true
}

func mergeUnboundHardwareAdapters(entries []AdapterEntry, seen adapterSeen, rows []hardwareAdapterRow, filter AdapterFilter) []AdapterEntry {
	match := strings.ToLower(strings.TrimSpace(filter.Match))
	for _, row := range rows {
		if seen.has(row.ifIndex, row.guid) {
			continue
		}
		seen.mark(row.ifIndex, 0, row.guid)
		if !filter.All && (!row.entry.IsUp || row.entry.IsLoopback) {
			continue
		}
		if match != "" && !adapterMatches(row.entry, match) {
			continue
		}
		entries = append(entries, row.entry)
	}
	return entries
}

func sortAdapters(entries []AdapterEntry) {
	sort.Slice(entries, func(i, j int) bool {
		a, b := entries[i], entries[j]
		if a.Name != b.Name {
			return a.Name < b.Name
		}
		if a.Description != b.Description {
			return a.Description < b.Description
		}
		return a.MAC < b.MAC
	})
}

func adapterMatches(e AdapterEntry, lowerMatch string) bool {
	if strings.Contains(strings.ToLower(e.Name), lowerMatch) {
		return true
	}
	if strings.Contains(strings.ToLower(e.Description), lowerMatch) {
		return true
	}
	for _, ip := range e.IPv4 {
		if strings.Contains(strings.ToLower(ip), lowerMatch) {
			return true
		}
	}
	for _, ip := range e.IPv6 {
		if strings.Contains(strings.ToLower(ip), lowerMatch) {
			return true
		}
	}
	return false
}

func socketAddrIP(sa windows.SocketAddress) net.IP {
	if sa.Sockaddr == nil {
		return nil
	}
	return sa.IP()
}

func socketAddrIPString(sa windows.SocketAddress) string {
	ip := socketAddrIP(sa)
	if ip == nil {
		return ""
	}
	if v4 := ip.To4(); v4 != nil {
		return v4.String()
	}
	return ip.String()
}

func formatMAC(raw []byte, length uint32) string {
	if length == 0 {
		return ""
	}
	n := int(length)
	if n > len(raw) {
		n = len(raw)
	}
	return net.HardwareAddr(raw[:n]).String()
}

func appendUnique(dst []string, val string) []string {
	for _, existing := range dst {
		if existing == val {
			return dst
		}
	}
	return append(dst, val)
}

func adapterStatus(oper uint32) (string, bool) {
	switch oper {
	case windows.IfOperStatusUp:
		return "up", true
	case windows.IfOperStatusDown:
		return "down", false
	case windows.IfOperStatusTesting:
		return "testing", false
	case windows.IfOperStatusUnknown:
		return "unknown", false
	case windows.IfOperStatusDormant:
		return "dormant", false
	case windows.IfOperStatusNotPresent:
		return "not-present", false
	case windows.IfOperStatusLowerLayerDown:
		return "lower-layer-down", false
	default:
		return fmt.Sprintf("unknown_%d", oper), false
	}
}

func adapterTypeName(ifType uint32) string {
	switch ifType {
	case windows.IF_TYPE_ETHERNET_CSMACD:
		return "ethernet"
	case windows.IF_TYPE_IEEE80211:
		return "wifi"
	case windows.IF_TYPE_SOFTWARE_LOOPBACK:
		return "loopback"
	case windows.IF_TYPE_PPP:
		return "ppp"
	case windows.IF_TYPE_TUNNEL:
		return "tunnel"
	case windows.IF_TYPE_ATM:
		return "atm"
	case windows.IF_TYPE_IEEE1394:
		return "firewire"
	case windows.IF_TYPE_OTHER:
		return "other"
	default:
		return fmt.Sprintf("type_%d", ifType)
	}
}
