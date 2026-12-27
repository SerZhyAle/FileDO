//go:build windows

package netdiag

import (
	"context"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"slices"
	"testing"

	"golang.org/x/sys/windows"
)

// fixedExeEnv marks the copy of the test binary started from the fixed path.
const fixedExeEnv = "FILEDO_NETDIAG_FIXED_EXE"

// ranAtFixedPath re-runs the calling test from one path under the user's cache
// and reports that it did. The test listens on the wildcard address, Windows
// Firewall asks about every new executable that does, and go test builds a new
// one at a new path on every run.
func ranAtFixedPath(t *testing.T) bool {
	t.Helper()
	if os.Getenv(fixedExeEnv) != "" {
		return false
	}
	self, err := os.Executable()
	if err != nil {
		t.Fatalf("executable: %v", err)
	}
	cache, err := os.UserCacheDir()
	if err != nil {
		t.Fatalf("cache folder: %v", err)
	}
	image, err := os.ReadFile(self)
	if err != nil {
		t.Fatalf("read %s: %v", self, err)
	}
	fixed := filepath.Join(cache, "FileDO-test", "netdiag.test.exe")
	if err := os.MkdirAll(filepath.Dir(fixed), 0o755); err != nil {
		t.Fatalf("fixed folder: %v", err)
	}
	// A running image can be renamed but not overwritten.
	stale, _ := filepath.Glob(fixed + ".*.old")
	for _, old := range stale {
		_ = os.Remove(old)
	}
	_ = os.Rename(fixed, fmt.Sprintf("%s.%d.old", fixed, os.Getpid()))
	if err := os.WriteFile(fixed, image, 0o755); err != nil {
		t.Fatalf("copy to %s: %v", fixed, err)
	}
	cmd := exec.Command(fixed, "-test.run=^"+t.Name()+"$", "-test.count=1", "-test.timeout=1m")
	cmd.Env = append(os.Environ(), fixedExeEnv+"=1")
	if out, err := cmd.CombinedOutput(); err != nil {
		t.Fatalf("%s: %v\n%s", fixed, err, out)
	}
	return true
}

// paritySocket binds a raw socket, so the test controls IPV6_V6ONLY and can
// leave a TCP socket bound without listening.
func paritySocket(t *testing.T, family, kind int, v6only bool, port int) (windows.Handle, uint16) {
	t.Helper()
	h, err := windows.Socket(family, kind, 0)
	if err != nil {
		t.Fatalf("socket: %v", err)
	}
	t.Cleanup(func() { _ = windows.Closesocket(h) })
	var addr windows.Sockaddr = &windows.SockaddrInet4{Port: port}
	if family == windows.AF_INET6 {
		only := 0
		if v6only {
			only = 1
		}
		if err := windows.SetsockoptInt(h, windows.IPPROTO_IPV6, windows.IPV6_V6ONLY, only); err != nil {
			t.Fatalf("IPV6_V6ONLY: %v", err)
		}
		addr = &windows.SockaddrInet6{Port: port}
	}
	if err := windows.Bind(h, addr); err != nil {
		t.Fatalf("bind: %v", err)
	}
	local, err := windows.Getsockname(h)
	if err != nil {
		t.Fatalf("getsockname: %v", err)
	}
	switch a := local.(type) {
	case *windows.SockaddrInet4:
		return h, uint16(a.Port)
	case *windows.SockaddrInet6:
		return h, uint16(a.Port)
	}
	t.Fatalf("unexpected local address %T", local)
	return 0, 0
}

func parityListen(t *testing.T, h windows.Handle) {
	t.Helper()
	if err := windows.Listen(h, 1); err != nil {
		t.Fatalf("listen: %v", err)
	}
}

// parityRows returns "address state" of the test process's rows on one port.
func parityRows(t *testing.T, proto string, port uint16, listenOnly bool) []string {
	t.Helper()
	entries, err := ListPorts(context.Background(), PortFilter{
		Protocol: proto, Port: port, PID: uint32(os.Getpid()), ListenOnly: listenOnly,
	})
	if err != nil {
		t.Fatalf("ListPorts: %v", err)
	}
	var out []string
	for _, e := range entries {
		out = append(out, e.LocalAddress+" "+e.State)
	}
	slices.Sort(out)
	return out
}

func TestPortsParityWithWindows(t *testing.T) {
	if ranAtFixedPath(t) {
		return
	}
	var data windows.WSAData
	if err := windows.WSAStartup(0x202, &data); err != nil {
		t.Fatalf("WSAStartup: %v", err)
	}
	t.Cleanup(func() { _ = windows.WSACleanup() })

	check := func(name, proto string, port uint16, listenOnly bool, want ...string) {
		t.Helper()
		if got := parityRows(t, proto, port, listenOnly); !slices.Equal(got, want) {
			t.Errorf("%s: rows = %q, want %q", name, got, want)
		}
	}

	_, bound4 := paritySocket(t, windows.AF_INET, windows.SOCK_STREAM, false, 0)
	check("bound IPv4", "tcp", bound4, false, "0.0.0.0 BOUND")
	check("bound IPv4, --listen", "tcp", bound4, true)

	_, bound6 := paritySocket(t, windows.AF_INET6, windows.SOCK_STREAM, true, 0)
	check("bound IPv6", "tcp", bound6, false, ":: BOUND")

	dual, dualPort := paritySocket(t, windows.AF_INET6, windows.SOCK_STREAM, false, 0)
	parityListen(t, dual)
	check("dual-mode listener", "tcp", dualPort, false, ":: LISTEN")

	four, pairPort := paritySocket(t, windows.AF_INET, windows.SOCK_STREAM, false, 0)
	parityListen(t, four)
	six, _ := paritySocket(t, windows.AF_INET6, windows.SOCK_STREAM, true, int(pairPort))
	parityListen(t, six)
	check("two listeners", "tcp", pairPort, false, "0.0.0.0 LISTEN", ":: LISTEN")

	_, dualUDP := paritySocket(t, windows.AF_INET6, windows.SOCK_DGRAM, false, 0)
	check("dual-mode UDP", "udp", dualUDP, false, ":: ")

	// Several pairs: the IP Helper creation times of UDP sockets made close
	// together are often equal, which must not hide the IPv4 one.
	for range 8 {
		_, port := paritySocket(t, windows.AF_INET, windows.SOCK_DGRAM, false, 0)
		paritySocket(t, windows.AF_INET6, windows.SOCK_DGRAM, true, int(port))
		check("two UDP sockets", "udp", port, false, "0.0.0.0 ", ":: ")
	}
}
