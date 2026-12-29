//go:build windows

package netdiag

import (
	"context"
	"fmt"
	"net/netip"
	"strings"
	"sync"
	"syscall"
	"unsafe"

	"golang.org/x/sys/windows"
)

const (
	niMaxHost  = 1025
	niNameReqd = 0x04
)

var (
	modWs2_32        = windows.NewLazySystemDLL("ws2_32.dll")
	procGetNameInfoW = modWs2_32.NewProc("GetNameInfoW")

	wsaInitOnce sync.Once
	wsaInitErr  error
)

// dnsRawSockaddrIn mirrors Windows SOCKADDR_IN (16 bytes).
type dnsRawSockaddrIn struct {
	family uint16
	port   uint16
	addr   [4]byte
	zero   [8]byte
}

// dnsRawSockaddrIn6 mirrors Windows SOCKADDR_IN6 (28 bytes).
type dnsRawSockaddrIn6 struct {
	family   uint16
	port     uint16
	flowinfo uint32
	addr     [16]byte
	scopeID  uint32
}

func ensureWinsock() error {
	wsaInitOnce.Do(func() {
		var data windows.WSAData
		wsaInitErr = windows.WSAStartup(0x0202, &data)
	})
	return wsaInitErr
}

// lookupPrimaryAddrWindows resolves the single primary host name for an IP
// address via Windows GetNameInfoW(NI_NAMEREQD), matching the system reverse
// lookup used by Win32 getnameinfo and .NET Dns.GetHostEntry.
func lookupPrimaryAddrWindows(ctx context.Context, addr string) (string, error) {
	if err := ctx.Err(); err != nil {
		return "", err
	}
	ip, err := netip.ParseAddr(strings.TrimSpace(addr))
	if err != nil {
		return "", err
	}
	if err := ensureWinsock(); err != nil {
		return "", err
	}

	type result struct {
		name string
		err  error
	}
	ch := make(chan result, 1)
	go func() {
		name, err := getNameInfoW(ip)
		ch <- result{name: name, err: err}
	}()
	select {
	case r := <-ch:
		return r.name, r.err
	case <-ctx.Done():
		return "", ctx.Err()
	}
}

func getNameInfoW(ip netip.Addr) (string, error) {
	hostBuf := make([]uint16, niMaxHost)
	var r1 uintptr
	if ip.Is4() {
		sa := dnsRawSockaddrIn{
			family: windows.AF_INET,
			addr:   ip.As4(),
		}
		r1, _, _ = procGetNameInfoW.Call(
			uintptr(unsafe.Pointer(&sa)),
			unsafe.Sizeof(sa),
			uintptr(unsafe.Pointer(&hostBuf[0])),
			uintptr(len(hostBuf)),
			0,
			0,
			niNameReqd,
		)
	} else {
		sa := dnsRawSockaddrIn6{
			family: windows.AF_INET6,
			addr:   ip.As16(),
		}
		r1, _, _ = procGetNameInfoW.Call(
			uintptr(unsafe.Pointer(&sa)),
			unsafe.Sizeof(sa),
			uintptr(unsafe.Pointer(&hostBuf[0])),
			uintptr(len(hostBuf)),
			0,
			0,
			niNameReqd,
		)
	}
	if r1 != 0 {
		return "", syscall.Errno(r1)
	}
	name := strings.TrimSpace(windows.UTF16ToString(hostBuf))
	if name == "" {
		return "", fmt.Errorf("no primary name for %s", ip)
	}
	if _, parseErr := netip.ParseAddr(name); parseErr == nil {
		return "", fmt.Errorf("no primary name for %s", ip)
	}
	return name, nil
}
