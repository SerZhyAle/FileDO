//go:build windows

package netdiag

import (
	"context"
	"errors"
	"net/netip"
	"testing"
	"time"
	"unsafe"
)

func TestPingStructLayouts(t *testing.T) {
	// Verified against Windows SDK 10.0.28000.0 um/IPExport.h on amd64.
	if got := unsafe.Sizeof(ipOptionInformation{}); got != ipOptionInfoSize {
		t.Fatalf("sizeof(ipOptionInformation) = %d, want %d", got, ipOptionInfoSize)
	}
	if got := unsafe.Offsetof(ipOptionInformation{}.optionsData); got != 8 {
		t.Fatalf("offsetof(ipOptionInformation.optionsData) = %d, want 8", got)
	}

	if got := unsafe.Sizeof(icmpEchoReply{}); got != icmpEchoReplySize {
		t.Fatalf("sizeof(icmpEchoReply) = %d, want %d", got, icmpEchoReplySize)
	}
	if got := unsafe.Offsetof(icmpEchoReply{}.status); got != 4 {
		t.Fatalf("offsetof(icmpEchoReply.status) = %d, want 4", got)
	}
	if got := unsafe.Offsetof(icmpEchoReply{}.roundTripTime); got != 8 {
		t.Fatalf("offsetof(icmpEchoReply.roundTripTime) = %d, want 8", got)
	}
	if got := unsafe.Offsetof(icmpEchoReply{}.data); got != 16 {
		t.Fatalf("offsetof(icmpEchoReply.data) = %d, want 16", got)
	}
	if got := unsafe.Offsetof(icmpEchoReply{}.options); got != 24 {
		t.Fatalf("offsetof(icmpEchoReply.options) = %d, want 24", got)
	}

	if got := unsafe.Sizeof(icmpV6EchoReply{}); got != icmpV6EchoReplySize {
		t.Fatalf("sizeof(icmpV6EchoReply) = %d, want %d", got, icmpV6EchoReplySize)
	}
	if got := unsafe.Offsetof(icmpV6EchoReply{}.status); got != 28 {
		t.Fatalf("offsetof(icmpV6EchoReply.status) = %d, want 28", got)
	}
	if got := unsafe.Offsetof(icmpV6EchoReply{}.roundTripTime); got != 32 {
		t.Fatalf("offsetof(icmpV6EchoReply.roundTripTime) = %d, want 32", got)
	}

	if got := unsafe.Sizeof(rawSockaddrIn6{}); got != rawSockaddrIn6Size {
		t.Fatalf("sizeof(rawSockaddrIn6) = %d, want %d", got, rawSockaddrIn6Size)
	}
	if got := unsafe.Offsetof(rawSockaddrIn6{}.addr); got != 8 {
		t.Fatalf("offsetof(rawSockaddrIn6.addr) = %d, want 8", got)
	}
	if got := unsafe.Offsetof(rawSockaddrIn6{}.scopeID); got != 24 {
		t.Fatalf("offsetof(rawSockaddrIn6.scopeID) = %d, want 24", got)
	}
}

func TestValidatePingHost(t *testing.T) {
	valid := map[string]string{
		"127.0.0.1":    "127.0.0.1",
		" 127.0.0.1 ":  "127.0.0.1",
		"::1":          "::1",
		"[::1]":        "::1",
		"localhost":    "localhost",
		"example.com":  "example.com",
		"fe80::1%12":   "fe80::1%12",
		"[fe80::1%12]": "fe80::1%12",
	}
	for in, want := range valid {
		got, err := ValidatePingHost(in)
		if err != nil {
			t.Errorf("ValidatePingHost(%q) failed: %v", in, err)
		} else if got != want {
			t.Errorf("ValidatePingHost(%q) = %q, want %q", in, got, want)
		}
	}

	invalid := []string{
		"",
		"   ",
		"127.0.0.1:80",
		"[::1]:80",
		"http://127.0.0.1",
		"example.com/path",
		"bad host",
		"[not-an-ip]",
		"bad:ipv6:literal",
	}
	for _, in := range invalid {
		if got, err := ValidatePingHost(in); err == nil {
			t.Errorf("ValidatePingHost(%q) = %q, want error", in, got)
		}
	}
}

func TestICMPStatusVerdictAndDecode(t *testing.T) {
	cases := []struct {
		code        uint32
		wantVerdict string
	}{
		{ipSuccess, "reply"},
		{ipReqTimedOut, "timeout"},
		{ipDestHostUnreachable, "unreachable"},
		{ipDestNetUnreachable, "unreachable"},
		{errHostUnreachable, "unreachable"},
		{ipTTLExpiredTransit, "ttl-expired"},
		{ipTimeExceeded, "ttl-expired"},
		{ipGeneralFailure, "error"},
		{99999, "error"},
	}
	for _, tc := range cases {
		v, detail := icmpStatusVerdict(tc.code)
		if v != tc.wantVerdict {
			t.Errorf("icmpStatusVerdict(%d) = %q, want %q", tc.code, v, tc.wantVerdict)
		}
		if tc.code != ipSuccess && detail == "" {
			t.Errorf("icmpStatusVerdict(%d) returned empty detail", tc.code)
		}
	}

	raw4 := icmpEchoReply{
		address:       [4]byte{127, 0, 0, 1},
		status:        ipSuccess,
		roundTripTime: 3,
		options:       ipOptionInformation{ttl: 128},
	}
	r4 := decodeICMP4Reply(&raw4, 1, 99)
	if r4.Verdict != "reply" || r4.Address != "127.0.0.1" || r4.RttMs != 3 || r4.TTL != 128 {
		t.Fatalf("decodeICMP4Reply = %+v", r4)
	}

	var raw6 icmpV6EchoReply
	ip6 := netip.MustParseAddr("::1").As16()
	copy(raw6.address[6:22], ip6[:])
	raw6.status = ipSuccess
	raw6.roundTripTime = 2
	r6 := decodeICMP6Reply(&raw6, 2, 99)
	if r6.Verdict != "reply" || r6.Address != "::1" || r6.RttMs != 2 || r6.Sequence != 2 {
		t.Fatalf("decodeICMP6Reply = %+v", r6)
	}
}

func TestPingHostLiveLoopbackAndGuards(t *testing.T) {
	// Canceled context must stop before sending any traffic.
	cctx, cancel := context.WithCancel(context.Background())
	cancel()
	if _, err := PingHost(cctx, "127.0.0.1", PingOptions{Count: 1, Timeout: time.Second}); !errors.Is(err, context.Canceled) {
		t.Fatalf("canceled context: err = %v, want context.Canceled", err)
	}

	// Bounds checks.
	if _, err := PingHost(context.Background(), "127.0.0.1", PingOptions{Count: MaxPingCount + 1}); err == nil {
		t.Fatalf("expected error for count > MaxPingCount")
	}
	if _, err := PingHost(context.Background(), "127.0.0.1", PingOptions{Timeout: MaxPingTimeout + time.Second}); err == nil {
		t.Fatalf("expected error for timeout > MaxPingTimeout")
	}

	// Live IPv4 loopback without elevation.
	res4, err := PingHost(context.Background(), "127.0.0.1", PingOptions{Count: 2, Timeout: 2 * time.Second})
	if err != nil {
		t.Fatalf("PingHost(127.0.0.1): %v", err)
	}
	if !res4.Reachable || res4.Verdict != "reachable" || res4.Family != "ipv4" || res4.Address != "127.0.0.1" {
		t.Fatalf("unexpected IPv4 result: %+v", res4)
	}
	if res4.Sent != 2 || res4.Received != 2 || res4.Lost != 0 || len(res4.Replies) != 2 {
		t.Fatalf("unexpected IPv4 counts: %+v", res4)
	}
	if res4.MinRttMs == nil || res4.AvgRttMs == nil || res4.MaxRttMs == nil {
		t.Fatalf("missing RTT summary on reachable host: %+v", res4)
	}

	// Live IPv6 loopback without elevation.
	res6, err := PingHost(context.Background(), "::1", PingOptions{Count: 1, Timeout: 2 * time.Second})
	if err != nil {
		t.Fatalf("PingHost(::1): %v", err)
	}
	if !res6.Reachable || res6.Verdict != "reachable" || res6.Family != "ipv6" || res6.Address != "::1" {
		t.Fatalf("unexpected IPv6 result: %+v", res6)
	}
	if res6.Sent != 1 || res6.Received != 1 || len(res6.Replies) != 1 || res6.Replies[0].Address != "::1" {
		t.Fatalf("unexpected IPv6 replies: %+v", res6)
	}
}
