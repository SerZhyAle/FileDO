//go:build windows

package servwire

import (
	"bytes"
	"context"
	"encoding/binary"
	"errors"
	"fmt"
	"io"
	"net"
	"time"
	"unsafe"

	winio "github.com/Microsoft/go-winio"
	"golang.org/x/sys/windows"
)

const (
	busyWait = 20 * time.Millisecond // between two looks at the context

	securitySQOSPresent    = 0x00100000
	securityIdentification = 0x00010000
)

var (
	procWaitNamedPipe = windows.NewLazySystemDLL("kernel32.dll").NewProc("WaitNamedPipeW")
	// The same call of advapi32 loads that library first, for a millisecond.
	procQuerySecurity = windows.NewLazySystemDLL("ntdll.dll").NewProc("NtQuerySecurityObject")
)

type pipeFile interface {
	io.ReadWriteCloser
	SetReadDeadline(time.Time) error
	SetWriteDeadline(time.Time) error
	Fd() uintptr
}

type pipeAddr string

func (pipeAddr) Network() string  { return "pipe" }
func (a pipeAddr) String() string { return string(a) }

// pipeConn is one connection to a pipe.
type pipeConn struct {
	pipeFile
	path string
}

func (c pipeConn) LocalAddr() net.Addr  { return pipeAddr(c.path) }
func (c pipeConn) RemoteAddr() net.Addr { return pipeAddr(c.path) }
func (c pipeConn) SetDeadline(t time.Time) error {
	return errors.Join(c.SetReadDeadline(t), c.SetWriteDeadline(t))
}

// dial connects to a pipe; the server may learn who the caller is and what the
// caller may do, and cannot act as the caller. The service has one free end of the
// pipe at a time. When another program has just taken it, Windows says when the
// next is there; go-winio sleeps 10 ms instead.
func dial(ctx context.Context, path string) (net.Conn, error) {
	name, err := windows.UTF16PtrFromString(path)
	if err != nil {
		return nil, err
	}
	for {
		if err := ctx.Err(); err != nil {
			return nil, err
		}
		h, err := windows.CreateFile(name, windows.GENERIC_READ|windows.GENERIC_WRITE, 0, nil, windows.OPEN_EXISTING,
			windows.FILE_FLAG_OVERLAPPED|securitySQOSPresent|securityIdentification, 0)
		if errors.Is(err, windows.ERROR_PIPE_BUSY) {
			// Its result says no more than the next try does.
			procWaitNamedPipe.Call(uintptr(unsafe.Pointer(name)), uintptr(busyWait.Milliseconds()))
			continue
		}
		if err != nil {
			return nil, fmt.Errorf("open %s: %w", path, err)
		}
		f, err := winio.NewOpenFile(h)
		if err != nil {
			windows.CloseHandle(h)
			return nil, err
		}
		file, ok := f.(pipeFile)
		if !ok {
			f.Close()
			return nil, errors.New("the pipe takes no deadline")
		}
		return pipeConn{file, path}, nil
	}
}

// systemOwned reports whether the pipe was made with the rights of the system or
// of an administrator: no other program can give it such an owner, and one with
// these rights could replace the service itself. The service manager takes 1.6 ms
// to name the process of the service.
func systemOwned(conn net.Conn) bool {
	f, ok := conn.(interface{ Fd() uintptr })
	if !ok {
		return false
	}
	var words [32]uint64 // aligned for the kernel
	sd := (*[256]byte)(unsafe.Pointer(&words))[:]
	var need uint32
	status, _, _ := procQuerySecurity.Call(f.Fd(), windows.OWNER_SECURITY_INFORMATION,
		uintptr(unsafe.Pointer(&words)), uintptr(len(sd)), uintptr(unsafe.Pointer(&need)))
	if status != 0 {
		return false
	}
	return ownedBySystem(sd)
}

// ownedBySystem reads the owner of a self-relative security descriptor: S-1-5-18
// is the system, S-1-5-32-544 the group of the administrators.
func ownedBySystem(sd []byte) bool {
	at := int(binary.LittleEndian.Uint32(sd[4:]))
	if at < 20 || at+16 > len(sd) {
		return false
	}
	owner := sd[at:]
	return bytes.HasPrefix(owner, []byte{1, 1, 0, 0, 0, 0, 0, 5, 18, 0, 0, 0}) ||
		bytes.HasPrefix(owner, []byte{1, 2, 0, 0, 0, 0, 0, 5, 32, 0, 0, 0, 0x20, 2, 0, 0})
}
