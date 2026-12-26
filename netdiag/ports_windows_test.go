//go:build windows

package netdiag

import (
	"context"
	"net"
	"os"
	"strconv"
	"testing"
)

func TestDecodePort(t *testing.T) {
	cases := []struct {
		raw  uint32
		want uint16
	}{
		{0x0000, 0},
		{0x5000, 80},
		{0xBB01, 443},
		{0x901F, 8080},
		{0xFFFF, 65535},
		{0x00FF0050, 0x5000}, // ignores upper 16 bits
	}
	for _, tc := range cases {
		if got := decodePort(tc.raw); got != tc.want {
			t.Errorf("decodePort(%#x) = %d, want %d", tc.raw, got, tc.want)
		}
	}
}

func TestTCPStateName(t *testing.T) {
	if got := tcpStateName(2); got != "LISTEN" {
		t.Fatalf("tcpStateName(2) = %q, want LISTEN", got)
	}
	if got := tcpStateName(5); got != "ESTABLISHED" {
		t.Fatalf("tcpStateName(5) = %q, want ESTABLISHED", got)
	}
	if got := tcpStateName(11); got != "TIME_WAIT" {
		t.Fatalf("tcpStateName(11) = %q, want TIME_WAIT", got)
	}
	if got := tcpStateName(99); got != "UNKNOWN_99" {
		t.Fatalf("tcpStateName(99) = %q, want UNKNOWN_99", got)
	}
}

func TestListPortsFindsTempListenersAndFilters(t *testing.T) {
	ln, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatalf("listen tcp: %v", err)
	}
	defer ln.Close()
	tcpPort := uint16(ln.Addr().(*net.TCPAddr).Port)

	pc, err := net.ListenPacket("udp", "127.0.0.1:0")
	if err != nil {
		t.Fatalf("listen udp: %v", err)
	}
	defer pc.Close()
	udpPort := uint16(pc.LocalAddr().(*net.UDPAddr).Port)

	ctx := context.Background()
	pid := uint32(os.Getpid())

	tcpEntries, err := ListPorts(ctx, PortFilter{
		ListenOnly: true,
		Protocol:   "tcp",
		Port:       tcpPort,
		PID:        pid,
		Address:    "127.0.0.1",
	})
	if err != nil {
		t.Fatalf("ListPorts(tcp): %v", err)
	}
	if len(tcpEntries) != 1 {
		t.Fatalf("expected 1 TCP listener on port %d, got %+v", tcpPort, tcpEntries)
	}
	e := tcpEntries[0]
	if e.Protocol != "tcp" || e.LocalAddress != "127.0.0.1" || e.LocalPort != tcpPort || e.State != "LISTEN" || e.PID != pid {
		t.Fatalf("unexpected TCP entry: %+v", e)
	}

	udpEntries, err := ListPorts(ctx, PortFilter{
		Protocol: "udp",
		Port:     udpPort,
		PID:      pid,
		Address:  "127.0.0.1",
	})
	if err != nil {
		t.Fatalf("ListPorts(udp): %v", err)
	}
	if len(udpEntries) != 1 {
		t.Fatalf("expected 1 UDP socket on port %d, got %+v", udpPort, udpEntries)
	}
	if udpEntries[0].Protocol != "udp" || udpEntries[0].LocalPort != udpPort || udpEntries[0].PID != pid {
		t.Fatalf("unexpected UDP entry: %+v", udpEntries[0])
	}

	allEntries, err := ListPorts(ctx, PortFilter{PID: pid})
	if err != nil {
		t.Fatalf("ListPorts(all): %v", err)
	}
	for i := 1; i < len(allEntries); i++ {
		prev, cur := allEntries[i-1], allEntries[i]
		if prev.Protocol > cur.Protocol ||
			(prev.Protocol == cur.Protocol && prev.LocalPort > cur.LocalPort) {
			t.Fatalf("ListPorts not sorted at %d: %+v > %+v", i, prev, cur)
		}
	}
}

func TestListPortsValidationAndCancel(t *testing.T) {
	if _, err := ListPorts(context.Background(), PortFilter{Protocol: "icmp"}); err == nil {
		t.Fatal("expected error for invalid protocol")
	}
	ctx, cancel := context.WithCancel(context.Background())
	cancel()
	if _, err := ListPorts(ctx, PortFilter{}); err == nil {
		t.Fatal("expected error for canceled context")
	}
}

func TestFindFreePortEphemeralAndRange(t *testing.T) {
	ctx := context.Background()

	tcpPort, err := FindFreePort(ctx, FreePortOptions{Protocol: "tcp"})
	if err != nil {
		t.Fatalf("FindFreePort(tcp): %v", err)
	}
	if tcpPort == 0 {
		t.Fatal("expected non-zero TCP port")
	}
	// Verify zero listening socket was left open by binding the returned port immediately.
	ln, err := net.Listen("tcp", net.JoinHostPort("127.0.0.1", strconv.Itoa(int(tcpPort))))
	if err != nil {
		t.Fatalf("returned TCP port %d was not free: %v", tcpPort, err)
	}
	_ = ln.Close()

	udpPort, err := FindFreePort(ctx, FreePortOptions{Protocol: "udp"})
	if err != nil {
		t.Fatalf("FindFreePort(udp): %v", err)
	}
	if udpPort == 0 {
		t.Fatal("expected non-zero UDP port")
	}
	pc, err := net.ListenPacket("udp", net.JoinHostPort("127.0.0.1", strconv.Itoa(int(udpPort))))
	if err != nil {
		t.Fatalf("returned UDP port %d was not free: %v", udpPort, err)
	}
	_ = pc.Close()

	// Hold an ephemeral listener and pass a small range starting at its port.
	held, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatalf("listen held: %v", err)
	}
	defer held.Close()
	heldPort := uint16(held.Addr().(*net.TCPAddr).Port)
	maxPort := heldPort + 32
	if maxPort < heldPort {
		maxPort = 65535
	}
	found, err := FindFreePort(ctx, FreePortOptions{
		Host:     "127.0.0.1",
		Protocol: "tcp",
		Min:      heldPort,
		Max:      maxPort,
	})
	if err != nil {
		t.Fatalf("FindFreePort(range %d-%d): %v", heldPort, maxPort, err)
	}
	if found == heldPort || found < heldPort || found > maxPort {
		t.Fatalf("FindFreePort returned %d, want free port in (%d, %d]", found, heldPort, maxPort)
	}
	checkLn, err := net.Listen("tcp", net.JoinHostPort("127.0.0.1", strconv.Itoa(int(found))))
	if err != nil {
		t.Fatalf("range-selected TCP port %d was not free: %v", found, err)
	}
	_ = checkLn.Close()

	badRanges := []FreePortOptions{
		{Min: 0, Max: 9000},
		{Min: 9000, Max: 0},
		{Min: 9001, Max: 9000},
		{Protocol: "sctp"},
	}
	for _, opts := range badRanges {
		if _, err := FindFreePort(ctx, opts); err == nil {
			t.Errorf("FindFreePort(%+v) succeeded, want error", opts)
		}
	}
}

func TestPortConflictsHost(t *testing.T) {
	if !portConflictsHost("0.0.0.0", "127.0.0.1") {
		t.Error("expected wildcard 0.0.0.0 to conflict with 127.0.0.1")
	}
	if !portConflictsHost("::", "127.0.0.1") {
		t.Error("expected wildcard :: to conflict with 127.0.0.1")
	}
	if !portConflictsHost("::ffff:127.0.0.1", "127.0.0.1") {
		t.Error("expected mapped loopback to conflict with 127.0.0.1")
	}
	if !portConflictsHost("127.0.0.1", "localhost") {
		t.Error("expected 127.0.0.1 to conflict with localhost")
	}
	if portConflictsHost("127.0.0.1", "192.0.2.1") {
		t.Error("did not expect 127.0.0.1 to conflict with 192.0.2.1")
	}
}
