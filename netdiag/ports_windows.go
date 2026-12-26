//go:build windows

// Package netdiag provides read-only local network diagnostics: Windows IP
// Helper port and adapter listings, free local port discovery, DNS lookups,
// and bounded parallel TCP reachability probes.
package netdiag

import (
	"context"
	"errors"
	"fmt"
	"net"
	"net/netip"
	"sort"
	"strconv"
	"strings"
	"unsafe"

	"golang.org/x/sys/windows"
)

const (
	tcpTableOwnerPIDAll = 5
	udpTableOwnerPID    = 1
	maxTableRetries     = 8
	maxTableBytes       = 1 << 28 // 256 MiB sanity cap
)

var (
	modIPHlpAPI             = windows.NewLazySystemDLL("iphlpapi.dll")
	procGetExtendedTcpTable = modIPHlpAPI.NewProc("GetExtendedTcpTable")
	procGetExtendedUdpTable = modIPHlpAPI.NewProc("GetExtendedUdpTable")
)

// PortEntry describes a single TCP or UDP socket entry from Windows IP Helper.
type PortEntry struct {
	Protocol      string `json:"protocol"`
	LocalAddress  string `json:"localAddress"`
	LocalPort     uint16 `json:"localPort"`
	RemoteAddress string `json:"remoteAddress,omitempty"`
	RemotePort    uint16 `json:"remotePort,omitempty"`
	State         string `json:"state,omitempty"`
	PID           uint32 `json:"pid"`
}

// PortFilter narrows the entries returned by ListPorts.
type PortFilter struct {
	ListenOnly bool
	Protocol   string // "tcp", "udp", or "all" (default "all")
	Port       uint16 // 0 matches all local ports
	PID        uint32 // 0 matches all owning PIDs
	Address    string // empty matches all local addresses
}

// FreePortOptions configures FindFreePort.
type FreePortOptions struct {
	Host     string // default "127.0.0.1"
	Protocol string // "tcp" or "udp" (default "tcp")
	Min      uint16 // 0 with Max == 0 uses the OS ephemeral range
	Max      uint16
}

type mibTCPRowOwnerPID struct {
	state      uint32
	localAddr  uint32
	localPort  uint32
	remoteAddr uint32
	remotePort uint32
	owningPID  uint32
}

type mibTCP6RowOwnerPID struct {
	localAddr     [16]byte
	localScopeID  uint32
	localPort     uint32
	remoteAddr    [16]byte
	remoteScopeID uint32
	remotePort    uint32
	state         uint32
	owningPID     uint32
}

type mibUDPRowOwnerPID struct {
	localAddr uint32
	localPort uint32
	owningPID uint32
}

type mibUDP6RowOwnerPID struct {
	localAddr    [16]byte
	localScopeID uint32
	localPort    uint32
	owningPID    uint32
}

// ListPorts queries Windows IP Helper owner-PID tables for IPv4 and IPv6
// TCP/UDP sockets, applies filter, and returns entries in deterministic order.
func ListPorts(ctx context.Context, filter PortFilter) ([]PortEntry, error) {
	if err := ctx.Err(); err != nil {
		return nil, err
	}
	proto, err := normalizeListProtocol(filter.Protocol)
	if err != nil {
		return nil, err
	}

	var filterAddr netip.Addr
	filterAddrRaw := strings.TrimSpace(filter.Address)
	filterAddrValid := false
	if filterAddrRaw != "" {
		if a, parseErr := netip.ParseAddr(filterAddrRaw); parseErr == nil {
			filterAddr = a.Unmap()
			filterAddrValid = true
		}
	}

	entries := make([]PortEntry, 0)
	wantTCP := proto == "all" || proto == "tcp"
	wantUDP := proto == "all" || proto == "udp"

	if wantTCP {
		if err := ctx.Err(); err != nil {
			return nil, err
		}
		v4, err := listTCP4()
		if err != nil {
			return nil, err
		}

		if err := ctx.Err(); err != nil {
			return nil, err
		}
		v6, err := listTCP6()
		if err != nil {
			return nil, err
		}
		v4 = dropTCPMirrors(v4, v6)
		entries = appendMatchingPorts(entries, v4, filter, filterAddrRaw, filterAddr, filterAddrValid)
		entries = appendMatchingPorts(entries, v6, filter, filterAddrRaw, filterAddr, filterAddrValid)

		for _, bound := range []func() ([]PortEntry, error){listBoundTCP4, listBoundTCP6} {
			if err := ctx.Err(); err != nil {
				return nil, err
			}
			rows, err := bound()
			if err != nil {
				return nil, err
			}
			entries = appendMatchingPorts(entries, rows, filter, filterAddrRaw, filterAddr, filterAddrValid)
		}
	}

	if wantUDP {
		if err := ctx.Err(); err != nil {
			return nil, err
		}
		v4, err := listUDP4()
		if err != nil {
			return nil, err
		}

		if err := ctx.Err(); err != nil {
			return nil, err
		}
		v6, err := listUDP6()
		if err != nil {
			return nil, err
		}
		v4 = dropUDPMirrors(v4, v6)
		entries = appendMatchingPorts(entries, v4, filter, filterAddrRaw, filterAddr, filterAddrValid)
		entries = appendMatchingPorts(entries, v6, filter, filterAddrRaw, filterAddr, filterAddrValid)
	}

	sort.Slice(entries, func(i, j int) bool {
		a, b := entries[i], entries[j]
		if a.Protocol != b.Protocol {
			return a.Protocol < b.Protocol
		}
		if a.LocalPort != b.LocalPort {
			return a.LocalPort < b.LocalPort
		}
		if a.LocalAddress != b.LocalAddress {
			return a.LocalAddress < b.LocalAddress
		}
		if a.PID != b.PID {
			return a.PID < b.PID
		}
		if a.RemotePort != b.RemotePort {
			return a.RemotePort < b.RemotePort
		}
		if a.RemoteAddress != b.RemoteAddress {
			return a.RemoteAddress < b.RemoteAddress
		}
		return a.State < b.State
	})
	return entries, nil
}

// FindFreePort selects an unused local TCP or UDP port and closes its probe
// socket before returning, guaranteeing zero listening socket remains open.
func FindFreePort(ctx context.Context, opts FreePortOptions) (uint16, error) {
	if err := ctx.Err(); err != nil {
		return 0, err
	}
	host := strings.TrimSpace(opts.Host)
	if host == "" {
		host = "127.0.0.1"
	}
	proto, err := normalizeBindProtocol(opts.Protocol)
	if err != nil {
		return 0, err
	}

	if opts.Min == 0 && opts.Max == 0 {
		return probeBindPort(ctx, proto, host, 0)
	}
	if opts.Min == 0 || opts.Max == 0 || opts.Min > opts.Max {
		return 0, fmt.Errorf("invalid port range: %d-%d (both must be in 1..65535 with min <= max)", opts.Min, opts.Max)
	}

	entries, err := ListPorts(ctx, PortFilter{Protocol: proto})
	if err != nil {
		return 0, err
	}
	busy := make(map[uint16]bool, len(entries))
	for _, e := range entries {
		if e.LocalPort < opts.Min || e.LocalPort > opts.Max {
			continue
		}
		if portConflictsHost(e.LocalAddress, host) {
			busy[e.LocalPort] = true
		}
	}

	for port := int(opts.Min); port <= int(opts.Max); port++ {
		if err := ctx.Err(); err != nil {
			return 0, err
		}
		if busy[uint16(port)] {
			continue
		}
		bound, bindErr := probeBindPort(ctx, proto, host, uint16(port))
		if bindErr == nil {
			return bound, nil
		}
		if errors.Is(bindErr, windows.WSAEADDRINUSE) || errors.Is(bindErr, windows.WSAEACCES) {
			continue
		}
		return 0, bindErr
	}
	return 0, fmt.Errorf("no free %s port available on %s in range %d-%d", proto, host, opts.Min, opts.Max)
}

func probeBindPort(ctx context.Context, proto, host string, port uint16) (uint16, error) {
	addr := net.JoinHostPort(host, strconv.Itoa(int(port)))
	var lc net.ListenConfig
	if proto == "tcp" {
		ln, err := lc.Listen(ctx, "tcp", addr)
		if err != nil {
			return 0, err
		}
		bound := ln.Addr().(*net.TCPAddr).Port
		closeErr := ln.Close()
		if closeErr != nil {
			return 0, fmt.Errorf("close probed tcp port %d: %w", bound, closeErr)
		}
		return uint16(bound), nil
	}
	pc, err := lc.ListenPacket(ctx, "udp", addr)
	if err != nil {
		return 0, err
	}
	bound := pc.LocalAddr().(*net.UDPAddr).Port
	closeErr := pc.Close()
	if closeErr != nil {
		return 0, fmt.Errorf("close probed udp port %d: %w", bound, closeErr)
	}
	return uint16(bound), nil
}

func portConflictsHost(entryAddr, targetHost string) bool {
	t := strings.TrimSpace(targetHost)
	if t == "" || t == "0.0.0.0" || t == "::" {
		return true
	}
	if entryAddr == "0.0.0.0" || entryAddr == "::" {
		return true
	}
	if strings.EqualFold(t, "localhost") {
		return entryAddr == "127.0.0.1" || entryAddr == "::1"
	}
	ea, errE := netip.ParseAddr(entryAddr)
	ta, errT := netip.ParseAddr(t)
	if errE == nil && errT == nil {
		return ea.Unmap() == ta.Unmap()
	}
	return strings.EqualFold(entryAddr, t)
}

func normalizeListProtocol(raw string) (string, error) {
	p := strings.ToLower(strings.TrimSpace(raw))
	if p == "" {
		return "all", nil
	}
	switch p {
	case "tcp", "udp", "all":
		return p, nil
	default:
		return "", fmt.Errorf("invalid protocol %q (expected tcp, udp, or all)", raw)
	}
}

func normalizeBindProtocol(raw string) (string, error) {
	p := strings.ToLower(strings.TrimSpace(raw))
	if p == "" {
		return "tcp", nil
	}
	switch p {
	case "tcp", "udp":
		return p, nil
	default:
		return "", fmt.Errorf("invalid protocol %q (expected tcp or udp)", raw)
	}
}

func appendMatchingPorts(dst, src []PortEntry, filter PortFilter, addrRaw string, addrParsed netip.Addr, addrValid bool) []PortEntry {
	for _, e := range src {
		if filter.ListenOnly && e.Protocol == "tcp" && e.State != "LISTEN" {
			continue
		}
		if filter.Port != 0 && e.LocalPort != filter.Port {
			continue
		}
		if filter.PID != 0 && e.PID != filter.PID {
			continue
		}
		if addrRaw != "" {
			if addrValid {
				ea, err := netip.ParseAddr(e.LocalAddress)
				if err != nil || ea.Unmap() != addrParsed {
					continue
				}
			} else if !strings.EqualFold(e.LocalAddress, addrRaw) {
				continue
			}
		}
		dst = append(dst, e)
	}
	return dst
}

func queryIPHelperTable(proc *windows.LazyProc, family uint32, tableClass uint32) ([]uint32, bool, error) {
	if err := proc.Find(); err != nil {
		return nil, false, err
	}
	// Allocate uint32 slices so every MIB_*TABLE_OWNER_PID header and row is 4-byte aligned.
	bufLen := 16384 // 64 KiB
	for range maxTableRetries {
		buf := make([]uint32, bufLen)
		size := uint32(len(buf) * 4)
		ret, _, _ := proc.Call(
			uintptr(unsafe.Pointer(&buf[0])),
			uintptr(unsafe.Pointer(&size)),
			1, // bOrder = TRUE
			uintptr(family),
			uintptr(tableClass),
			0,
		)
		errno := windows.Errno(ret)
		switch errno {
		case 0:
			return buf, true, nil
		case windows.ERROR_NO_DATA:
			return nil, false, nil
		case windows.ERROR_INSUFFICIENT_BUFFER:
			if size > maxTableBytes {
				return nil, false, fmt.Errorf("%s requested buffer %d bytes exceeding limit", proc.Name, size)
			}
			needed := uint32(len(buf) * 4)
			if size > needed {
				needed = size
			}
			needed += 4096
			if needed > maxTableBytes {
				needed = maxTableBytes
			}
			bufLen = int((needed + 3) / 4)
			continue
		default:
			if family == windows.AF_INET6 && (errno == windows.WSAEAFNOSUPPORT || errno == windows.ERROR_NOT_SUPPORTED) {
				return nil, false, nil
			}
			return nil, false, fmt.Errorf("%s (af=%d): %w", proc.Name, family, errno)
		}
	}
	return nil, false, fmt.Errorf("%s (af=%d): exceeded %d buffer retries", proc.Name, family, maxTableRetries)
}

func listTCP4() ([]PortEntry, error) {
	buf, ok, err := queryIPHelperTable(procGetExtendedTcpTable, windows.AF_INET, tcpTableOwnerPIDAll)
	if err != nil || !ok {
		return nil, err
	}
	count := tableRowCount(buf, unsafe.Sizeof(mibTCPRowOwnerPID{}))
	if count == 0 {
		return nil, nil
	}
	rows := unsafe.Slice((*mibTCPRowOwnerPID)(unsafe.Pointer(&buf[1])), count)
	out := make([]PortEntry, count)
	for i, r := range rows {
		out[i] = PortEntry{
			Protocol:      "tcp",
			LocalAddress:  ipv4String(r.localAddr),
			LocalPort:     decodePort(r.localPort),
			RemoteAddress: ipv4String(r.remoteAddr),
			RemotePort:    decodePort(r.remotePort),
			State:         tcpStateName(r.state),
			PID:           r.owningPID,
		}
	}
	return out, nil
}

func listTCP6() ([]PortEntry, error) {
	buf, ok, err := queryIPHelperTable(procGetExtendedTcpTable, windows.AF_INET6, tcpTableOwnerPIDAll)
	if err != nil || !ok {
		return nil, err
	}
	count := tableRowCount(buf, unsafe.Sizeof(mibTCP6RowOwnerPID{}))
	if count == 0 {
		return nil, nil
	}
	rows := unsafe.Slice((*mibTCP6RowOwnerPID)(unsafe.Pointer(&buf[1])), count)
	out := make([]PortEntry, count)
	for i, r := range rows {
		out[i] = PortEntry{
			Protocol:      "tcp",
			LocalAddress:  netip.AddrFrom16(r.localAddr).String(),
			LocalPort:     decodePort(r.localPort),
			RemoteAddress: netip.AddrFrom16(r.remoteAddr).String(),
			RemotePort:    decodePort(r.remotePort),
			State:         tcpStateName(r.state),
			PID:           r.owningPID,
		}
	}
	return out, nil
}

func listUDP4() ([]PortEntry, error) {
	buf, ok, err := queryIPHelperTable(procGetExtendedUdpTable, windows.AF_INET, udpTableOwnerPID)
	if err != nil || !ok {
		return nil, err
	}
	count := tableRowCount(buf, unsafe.Sizeof(mibUDPRowOwnerPID{}))
	if count == 0 {
		return nil, nil
	}
	rows := unsafe.Slice((*mibUDPRowOwnerPID)(unsafe.Pointer(&buf[1])), count)
	out := make([]PortEntry, count)
	for i, r := range rows {
		out[i] = PortEntry{
			Protocol:     "udp",
			LocalAddress: ipv4String(r.localAddr),
			LocalPort:    decodePort(r.localPort),
			PID:          r.owningPID,
		}
	}
	return out, nil
}

func listUDP6() ([]PortEntry, error) {
	buf, ok, err := queryIPHelperTable(procGetExtendedUdpTable, windows.AF_INET6, udpTableOwnerPID)
	if err != nil || !ok {
		return nil, err
	}
	count := tableRowCount(buf, unsafe.Sizeof(mibUDP6RowOwnerPID{}))
	if count == 0 {
		return nil, nil
	}
	rows := unsafe.Slice((*mibUDP6RowOwnerPID)(unsafe.Pointer(&buf[1])), count)
	out := make([]PortEntry, count)
	for i, r := range rows {
		out[i] = PortEntry{
			Protocol:     "udp",
			LocalAddress: netip.AddrFrom16(r.localAddr).String(),
			LocalPort:    decodePort(r.localPort),
			PID:          r.owningPID,
		}
	}
	return out, nil
}

func tableRowCount(buf []uint32, rowSize uintptr) int {
	if len(buf) < 1 || rowSize == 0 {
		return 0
	}
	n := uint64(buf[0])
	availBytes := uint64(len(buf)-1) * 4
	maxRows := availBytes / uint64(rowSize)
	if n > maxRows {
		n = maxRows
	}
	return int(n)
}

func decodePort(raw uint32) uint16 {
	p := uint16(raw)
	return (p >> 8) | ((p & 0xff) << 8)
}

func ipv4String(raw uint32) string {
	return netip.AddrFrom4([4]byte{
		byte(raw),
		byte(raw >> 8),
		byte(raw >> 16),
		byte(raw >> 24),
	}).String()
}

func tcpStateName(state uint32) string {
	switch state {
	case 1:
		return "CLOSED"
	case 2:
		return "LISTEN"
	case 3:
		return "SYN_SENT"
	case 4:
		return "SYN_RCVD"
	case 5:
		return "ESTABLISHED"
	case 6:
		return "FIN_WAIT1"
	case 7:
		return "FIN_WAIT2"
	case 8:
		return "CLOSE_WAIT"
	case 9:
		return "CLOSING"
	case 10:
		return "LAST_ACK"
	case 11:
		return "TIME_WAIT"
	case 12:
		return "DELETE_TCB"
	default:
		return fmt.Sprintf("UNKNOWN_%d", state)
	}
}
