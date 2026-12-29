//go:build windows

package netdiag

import (
	"context"
	"encoding/binary"
	"errors"
	"fmt"
	"net"
	"net/netip"
	"runtime"
	"strconv"
	"strings"
	"sync"
	"syscall"
	"time"
	"unsafe"

	"golang.org/x/sys/windows"
)

const (
	// DefaultPingCount is the default number of ICMP echo requests sent by PingHost.
	DefaultPingCount = 1
	// MaxPingCount caps the number of ICMP echo requests sent in one call.
	MaxPingCount = 100
	// DefaultPingTimeout is the default per-echo timeout for PingHost.
	DefaultPingTimeout = 3 * time.Second
	// MinPingTimeout is the minimum allowed per-echo timeout.
	MinPingTimeout = 1 * time.Millisecond
	// MaxPingTimeout is the maximum allowed per-echo timeout.
	MaxPingTimeout = 60 * time.Second

	icmpEchoReplySize   = 40 // sizeof(ICMP_ECHO_REPLY) on amd64
	icmpV6EchoReplySize = 36 // sizeof(ICMPV6_ECHO_REPLY_LH) on amd64
	ipOptionInfoSize    = 16 // sizeof(IP_OPTION_INFORMATION) on amd64
	rawSockaddrIn6Size  = 28 // sizeof(SOCKADDR_IN6)

	// Windows IP_STATUS values from Windows SDK um/IPExport.h.
	ipSuccess               = 0
	ipBufTooSmall           = 11001
	ipDestNetUnreachable    = 11002
	ipDestHostUnreachable   = 11003
	ipDestProtUnreachable   = 11004
	ipDestPortUnreachable   = 11005
	ipNoResources           = 11006
	ipBadOption             = 11007
	ipHwError               = 11008
	ipPacketTooBig          = 11009
	ipReqTimedOut           = 11010
	ipBadReq                = 11011
	ipBadRoute              = 11012
	ipTTLExpiredTransit     = 11013
	ipTTLExpiredReassem     = 11014
	ipParamProblem          = 11015
	ipSourceQuench          = 11016
	ipOptionTooBig          = 11017
	ipBadDestination        = 11018
	ipDestUnreachable       = 11040
	ipTimeExceeded          = 11041
	ipBadHeader             = 11042
	ipUnrecognizedNextHdr   = 11043
	ipICMPError             = 11044
	ipDestScopeMismatch     = 11045
	ipGeneralFailure        = 11050
	errNetworkUnreachable   = 1231 // ERROR_NETWORK_UNREACHABLE
	errHostUnreachable      = 1232 // ERROR_HOST_UNREACHABLE
	errInvalidHandleValue   = ^uintptr(0)
	icmpReplyBufferHeadroom = 128
)

var (
	procIcmpCreateFile  = modIPHlpAPI.NewProc("IcmpCreateFile")
	procIcmp6CreateFile = modIPHlpAPI.NewProc("Icmp6CreateFile")
	procIcmpCloseHandle = modIPHlpAPI.NewProc("IcmpCloseHandle")
	procIcmpSendEcho    = modIPHlpAPI.NewProc("IcmpSendEcho")
	procIcmp6SendEcho2  = modIPHlpAPI.NewProc("Icmp6SendEcho2")

	pingEchoPayload = []byte("FileDO ICMP echo request payload")
)

// ipOptionInformation mirrors Windows IP_OPTION_INFORMATION on amd64 (16 bytes).
type ipOptionInformation struct {
	ttl         uint8
	tos         uint8
	flags       uint8
	optionsSize uint8
	_           [4]byte
	optionsData uintptr
}

// icmpEchoReply mirrors Windows ICMP_ECHO_REPLY on amd64 (40 bytes).
type icmpEchoReply struct {
	address       [4]byte
	status        uint32
	roundTripTime uint32
	dataSize      uint16
	reserved      uint16
	data          uintptr
	options       ipOptionInformation
}

// icmpV6EchoReply mirrors Windows ICMPV6_ECHO_REPLY_LH on amd64 (36 bytes):
// IPV6_ADDRESS_EX is #pragma pack(1) (26 bytes: port[2], flowinfo[4], addr[16], scope_id[4]),
// followed by 2 bytes of alignment padding before ULONG Status and unsigned int RoundTripTime.
type icmpV6EchoReply struct {
	address       [26]byte
	_             [2]byte
	status        uint32
	roundTripTime uint32
}

// rawSockaddrIn6 mirrors WinSock SOCKADDR_IN6 (28 bytes).
type rawSockaddrIn6 struct {
	family   uint16
	port     uint16
	flowinfo uint32
	addr     [16]byte
	scopeID  uint32
}

// PingOptions configures PingHost.
type PingOptions struct {
	Count   int           // number of echo requests (1..MaxPingCount, default DefaultPingCount)
	Timeout time.Duration // per-echo timeout (MinPingTimeout..MaxPingTimeout, default DefaultPingTimeout)
}

// PingReply describes a single ICMP echo request attempt.
type PingReply struct {
	Sequence int    `json:"sequence"`
	Verdict  string `json:"verdict"` // reply|timeout|unreachable|ttl-expired|error
	Address  string `json:"address,omitempty"`
	RttMs    int64  `json:"rttMs"`
	TTL      int    `json:"ttl,omitempty"`
	Error    string `json:"error,omitempty"`
}

// PingResult reports the aggregate reachability verdict and round-trip timings for one host.
type PingResult struct {
	Host      string      `json:"host"`
	Address   string      `json:"address,omitempty"`
	Family    string      `json:"family,omitempty"` // ipv4|ipv6
	Reachable bool        `json:"reachable"`
	Verdict   string      `json:"verdict"` // reachable|timeout|unreachable|ttl-expired|dns-error|error
	Sent      int         `json:"sent"`
	Received  int         `json:"received"`
	Lost      int         `json:"lost"`
	MinRttMs  *int64      `json:"minRttMs,omitempty"`
	AvgRttMs  *int64      `json:"avgRttMs,omitempty"`
	MaxRttMs  *int64      `json:"maxRttMs,omitempty"`
	ElapsedMs int64       `json:"elapsedMs"`
	Error     string      `json:"error,omitempty"`
	Replies   []PingReply `json:"replies"`
}

// ValidatePingHost trims and validates a host or IP target for ICMP ping.
// It accepts IPv4 literals, IPv6 literals (with optional brackets or %zone),
// and hostnames, and rejects empty strings, URLs, paths, whitespace, and host:port.
func ValidatePingHost(raw string) (string, error) {
	s := strings.TrimSpace(raw)
	if s == "" {
		return "", fmt.Errorf("host must not be empty")
	}
	for _, r := range s {
		if r <= 0x20 || r == 0x7f {
			return "", fmt.Errorf("invalid host %q: must not contain whitespace or control characters", raw)
		}
	}
	if strings.Contains(s, "://") || strings.ContainsAny(s, `/\`) {
		return "", fmt.Errorf("invalid host %q: pass a hostname or IP address, not a URL or path", raw)
	}
	if strings.HasPrefix(s, "[") && strings.HasSuffix(s, "]") {
		inner := s[1 : len(s)-1]
		if _, err := netip.ParseAddr(inner); err != nil {
			return "", fmt.Errorf("invalid bracketed IP address %q: %w", raw, err)
		}
		return inner, nil
	}
	if _, err := netip.ParseAddr(s); err == nil {
		return s, nil
	}
	if _, _, err := net.SplitHostPort(s); err == nil {
		return "", fmt.Errorf("invalid host %q: ping takes a host or IP without a port (use probe-port for TCP ports)", raw)
	}
	if strings.Contains(s, ":") {
		return "", fmt.Errorf("invalid host %q: not a valid IPv6 address", raw)
	}
	return s, nil
}

// PingHost sends ICMPv4 or ICMPv6 echo requests to a single named host using
// Windows iphlpapi.dll without requiring administrator elevation. Traffic is
// sent only to the named host (zero DNS lookup when host is an IP literal).
func PingHost(ctx context.Context, host string, opts PingOptions) (PingResult, error) {
	cleanHost, err := ValidatePingHost(host)
	if err != nil {
		return PingResult{}, err
	}
	count := opts.Count
	if count == 0 {
		count = DefaultPingCount
	}
	if count < 1 || count > MaxPingCount {
		return PingResult{}, fmt.Errorf("count must be between 1 and %d, got %d", MaxPingCount, count)
	}
	timeout := opts.Timeout
	if timeout == 0 {
		timeout = DefaultPingTimeout
	}
	if timeout < MinPingTimeout || timeout > MaxPingTimeout {
		return PingResult{}, fmt.Errorf("timeout must be between %s and %s, got %s", MinPingTimeout, MaxPingTimeout, timeout)
	}

	res := PingResult{
		Host:    cleanHost,
		Replies: make([]PingReply, 0, count),
	}
	if err := ctx.Err(); err != nil {
		return res, err
	}

	start := time.Now()
	addr, resolveErr := resolvePingTarget(ctx, cleanHost, timeout)
	if resolveErr != nil {
		res.ElapsedMs = time.Since(start).Milliseconds()
		if ctx.Err() != nil {
			return res, ctx.Err()
		}
		res.Verdict = "dns-error"
		res.Error = resolveErr.Error()
		return res, nil
	}

	if addr.Is4In6() {
		addr = addr.Unmap()
	}
	res.Address = addr.String()
	if addr.Is4() {
		res.Family = "ipv4"
	} else {
		res.Family = "ipv6"
	}

	handle, openErr := openICMPHandle(addr.Is6())
	if openErr != nil {
		res.ElapsedMs = time.Since(start).Milliseconds()
		return res, openErr
	}
	defer procIcmpCloseHandle.Call(uintptr(handle))

	var sumRtt int64
	var minRtt int64
	var maxRtt int64
	for seq := 1; seq <= count; seq++ {
		if err := ctx.Err(); err != nil {
			res.ElapsedMs = time.Since(start).Milliseconds()
			return res, err
		}
		var reply PingReply
		var callErr error
		if addr.Is4() {
			reply, callErr = sendICMPEcho4(ctx, handle, addr, seq, timeout)
		} else {
			reply, callErr = sendICMPEcho6(ctx, handle, addr, seq, timeout)
		}
		if callErr != nil {
			res.ElapsedMs = time.Since(start).Milliseconds()
			if ctx.Err() != nil {
				return res, ctx.Err()
			}
			return res, callErr
		}
		res.Sent++
		res.Replies = append(res.Replies, reply)
		if reply.Verdict == "reply" {
			res.Received++
			sumRtt += reply.RttMs
			if res.Received == 1 || reply.RttMs < minRtt {
				minRtt = reply.RttMs
			}
			if res.Received == 1 || reply.RttMs > maxRtt {
				maxRtt = reply.RttMs
			}
		} else {
			res.Lost++
		}
	}

	res.ElapsedMs = time.Since(start).Milliseconds()
	if res.Received > 0 {
		avgRtt := sumRtt / int64(res.Received)
		res.Reachable = true
		res.Verdict = "reachable"
		res.MinRttMs = &minRtt
		res.AvgRttMs = &avgRtt
		res.MaxRttMs = &maxRtt
	} else {
		res.Reachable = false
		res.Verdict, res.Error = summarizeUnreachable(res.Replies)
	}
	return res, nil
}

func resolvePingTarget(ctx context.Context, host string, timeout time.Duration) (netip.Addr, error) {
	if addr, err := netip.ParseAddr(host); err == nil {
		return addr, nil
	}
	rctx, cancel := context.WithTimeout(ctx, timeout)
	defer cancel()
	addrs, err := net.DefaultResolver.LookupNetIP(rctx, "ip", host)
	if err != nil {
		return netip.Addr{}, err
	}
	if len(addrs) == 0 {
		return netip.Addr{}, fmt.Errorf("no IP addresses found for %s", host)
	}
	for _, a := range addrs {
		if a.Is4() || a.Is4In6() {
			return a.Unmap(), nil
		}
	}
	return addrs[0], nil
}

func openICMPHandle(ipv6 bool) (windows.Handle, error) {
	proc := procIcmpCreateFile
	name := "IcmpCreateFile"
	if ipv6 {
		proc = procIcmp6CreateFile
		name = "Icmp6CreateFile"
	}
	r1, _, lastErr := proc.Call()
	if r1 == 0 || r1 == errInvalidHandleValue {
		if lastErr != nil && !errors.Is(lastErr, syscall.Errno(0)) {
			return 0, fmt.Errorf("%s: %w", name, lastErr)
		}
		return 0, fmt.Errorf("%s returned invalid handle", name)
	}
	return windows.Handle(r1), nil
}

func timeoutMillis(d time.Duration) uint32 {
	ms := d.Milliseconds()
	if ms < 1 {
		return 1
	}
	if maxMs := MaxPingTimeout.Milliseconds(); ms > maxMs {
		return uint32(maxMs)
	}
	return uint32(ms)
}

func armCancelIoEx(ctx context.Context, handle windows.Handle) func() {
	if ctx.Done() == nil {
		return func() {}
	}
	var wg sync.WaitGroup
	wg.Add(1)
	stop := context.AfterFunc(ctx, func() {
		defer wg.Done()
		_ = windows.CancelIoEx(handle, nil)
	})
	return func() {
		if stop() {
			wg.Done()
		}
		wg.Wait()
	}
}

func sendICMPEcho4(ctx context.Context, handle windows.Handle, addr netip.Addr, seq int, timeout time.Duration) (PingReply, error) {
	ip4 := addr.As4()
	dest := binary.LittleEndian.Uint32(ip4[:])
	replyBuf := make([]byte, icmpEchoReplySize+len(pingEchoPayload)+icmpReplyBufferHeadroom)
	ms := timeoutMillis(timeout)

	probeStart := time.Now()
	disarm := armCancelIoEx(ctx, handle)
	r1, _, lastErr := procIcmpSendEcho.Call(
		uintptr(handle),
		uintptr(dest),
		uintptr(unsafe.Pointer(&pingEchoPayload[0])),
		uintptr(len(pingEchoPayload)),
		0,
		uintptr(unsafe.Pointer(&replyBuf[0])),
		uintptr(len(replyBuf)),
		uintptr(ms),
	)
	disarm()
	runtime.KeepAlive(replyBuf)
	elapsedMs := time.Since(probeStart).Milliseconds()

	if r1 == 0 {
		if ctx.Err() != nil || errors.Is(lastErr, windows.ERROR_OPERATION_ABORTED) {
			if ctx.Err() != nil {
				return PingReply{}, ctx.Err()
			}
			return PingReply{}, context.Canceled
		}
		code := errnoCode(lastErr)
		verdict, detail := icmpStatusVerdict(code)
		return PingReply{
			Sequence: seq,
			Verdict:  verdict,
			RttMs:    elapsedMs,
			Error:    detail,
		}, nil
	}

	raw := (*icmpEchoReply)(unsafe.Pointer(&replyBuf[0]))
	return decodeICMP4Reply(raw, seq, elapsedMs), nil
}

func decodeICMP4Reply(raw *icmpEchoReply, seq int, fallbackMs int64) PingReply {
	from := netip.AddrFrom4(raw.address).String()
	if raw.status == ipSuccess {
		return PingReply{
			Sequence: seq,
			Verdict:  "reply",
			Address:  from,
			RttMs:    int64(raw.roundTripTime),
			TTL:      int(raw.options.ttl),
		}
	}
	verdict, detail := icmpStatusVerdict(raw.status)
	reply := PingReply{
		Sequence: seq,
		Verdict:  verdict,
		RttMs:    fallbackMs,
		Error:    detail,
	}
	if raw.address != ([4]byte{}) {
		reply.Address = from
	}
	return reply
}

func resolveIPv6ScopeID(zone string) uint32 {
	if zone == "" {
		return 0
	}
	if n, err := strconv.ParseUint(zone, 10, 32); err == nil {
		return uint32(n)
	}
	if iface, err := net.InterfaceByName(zone); err == nil && iface.Index > 0 {
		return uint32(iface.Index)
	}
	return 0
}

func sendICMPEcho6(ctx context.Context, handle windows.Handle, addr netip.Addr, seq int, timeout time.Duration) (PingReply, error) {
	src := rawSockaddrIn6{family: windows.AF_INET6}
	dst := rawSockaddrIn6{
		family:  windows.AF_INET6,
		addr:    addr.As16(),
		scopeID: resolveIPv6ScopeID(addr.Zone()),
	}
	replyBuf := make([]byte, icmpV6EchoReplySize+len(pingEchoPayload)+icmpReplyBufferHeadroom)
	ms := timeoutMillis(timeout)

	probeStart := time.Now()
	disarm := armCancelIoEx(ctx, handle)
	r1, _, lastErr := procIcmp6SendEcho2.Call(
		uintptr(handle),
		0,
		0,
		0,
		uintptr(unsafe.Pointer(&src)),
		uintptr(unsafe.Pointer(&dst)),
		uintptr(unsafe.Pointer(&pingEchoPayload[0])),
		uintptr(len(pingEchoPayload)),
		0,
		uintptr(unsafe.Pointer(&replyBuf[0])),
		uintptr(len(replyBuf)),
		uintptr(ms),
	)
	disarm()
	runtime.KeepAlive(&src)
	runtime.KeepAlive(&dst)
	runtime.KeepAlive(replyBuf)
	elapsedMs := time.Since(probeStart).Milliseconds()

	if r1 == 0 {
		if ctx.Err() != nil || errors.Is(lastErr, windows.ERROR_OPERATION_ABORTED) {
			if ctx.Err() != nil {
				return PingReply{}, ctx.Err()
			}
			return PingReply{}, context.Canceled
		}
		code := errnoCode(lastErr)
		verdict, detail := icmpStatusVerdict(code)
		return PingReply{
			Sequence: seq,
			Verdict:  verdict,
			RttMs:    elapsedMs,
			Error:    detail,
		}, nil
	}

	raw := (*icmpV6EchoReply)(unsafe.Pointer(&replyBuf[0]))
	return decodeICMP6Reply(raw, seq, elapsedMs), nil
}

func decodeICMP6Reply(raw *icmpV6EchoReply, seq int, fallbackMs int64) PingReply {
	var b [16]byte
	copy(b[:], raw.address[6:22])
	from := netip.AddrFrom16(b).String()
	if raw.status == ipSuccess {
		return PingReply{
			Sequence: seq,
			Verdict:  "reply",
			Address:  from,
			RttMs:    int64(raw.roundTripTime),
		}
	}
	verdict, detail := icmpStatusVerdict(raw.status)
	reply := PingReply{
		Sequence: seq,
		Verdict:  verdict,
		RttMs:    fallbackMs,
		Error:    detail,
	}
	if b != ([16]byte{}) {
		reply.Address = from
	}
	return reply
}

func errnoCode(err error) uint32 {
	var errno syscall.Errno
	if errors.As(err, &errno) {
		return uint32(errno)
	}
	return ipGeneralFailure
}

func icmpStatusVerdict(code uint32) (string, string) {
	switch code {
	case ipSuccess:
		return "reply", ""
	case ipReqTimedOut:
		return "timeout", "request timed out"
	case ipDestNetUnreachable:
		return "unreachable", "destination network unreachable"
	case ipDestHostUnreachable:
		return "unreachable", "destination host unreachable"
	case ipDestProtUnreachable:
		return "unreachable", "destination protocol unreachable"
	case ipDestPortUnreachable:
		return "unreachable", "destination port unreachable"
	case ipBadRoute:
		return "unreachable", "bad route"
	case ipBadDestination:
		return "unreachable", "bad destination"
	case ipDestUnreachable:
		return "unreachable", "destination unreachable"
	case ipDestScopeMismatch:
		return "unreachable", "destination scope mismatch"
	case errNetworkUnreachable:
		return "unreachable", "network unreachable"
	case errHostUnreachable:
		return "unreachable", "host unreachable"
	case ipTTLExpiredTransit:
		return "ttl-expired", "TTL expired in transit"
	case ipTTLExpiredReassem:
		return "ttl-expired", "TTL expired during reassembly"
	case ipTimeExceeded:
		return "ttl-expired", "time exceeded"
	case ipPacketTooBig:
		return "error", "packet too big"
	case ipNoResources:
		return "error", "no resources"
	case ipBadOption:
		return "error", "bad IP option"
	case ipHwError:
		return "error", "hardware error"
	case ipBadReq:
		return "error", "bad request"
	case ipParamProblem:
		return "error", "parameter problem"
	case ipSourceQuench:
		return "error", "source quench"
	case ipOptionTooBig:
		return "error", "IP option too big"
	case ipBufTooSmall:
		return "error", "reply buffer too small"
	case ipBadHeader:
		return "error", "bad IPv6 header"
	case ipUnrecognizedNextHdr:
		return "error", "unrecognized IPv6 next header"
	case ipICMPError:
		return "error", "ICMP error"
	case ipGeneralFailure:
		return "error", "general failure"
	default:
		return "error", fmt.Sprintf("ICMP status %d", code)
	}
}

func summarizeUnreachable(replies []PingReply) (string, string) {
	if len(replies) == 0 {
		return "error", "no echo replies"
	}
	for _, want := range []string{"unreachable", "ttl-expired", "timeout", "error"} {
		for _, r := range replies {
			if r.Verdict == want {
				return r.Verdict, r.Error
			}
		}
	}
	return replies[0].Verdict, replies[0].Error
}
