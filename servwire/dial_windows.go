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

const (
	seDACLPresent  = 0x0004
	seSelfRelative = 0x8000

	aceTypeAccessAllowed = 0x00
	aceTypeAccessDenied  = 0x01

	fileCreatePipeInstance = 0x00000004
	genericWrite           = 0x40000000
	genericAll             = 0x10000000
	pipeInstanceRights     = fileCreatePipeInstance | genericWrite | genericAll
)

var (
	sidBytesSystem = []byte{1, 1, 0, 0, 0, 0, 0, 5, 18, 0, 0, 0}                  // S-1-5-18
	sidBytesAdmins = []byte{1, 2, 0, 0, 0, 0, 0, 5, 32, 0, 0, 0, 0x20, 2, 0, 0} // S-1-5-32-544
)

// PipeOwnerIs reports whether the pipe is owned by any of sids. It queries only
// OWNER_SECURITY_INFORMATION in a fixed 256-byte buffer; any error or descriptor
// that does not fit returns false.
func PipeOwnerIs(conn net.Conn, sids ...*windows.SID) bool {
	f, ok := conn.(interface{ Fd() uintptr })
	if !ok || len(sids) == 0 {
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
	return ownedBySID(sd, sids...)
}

// systemOwned reports whether the pipe was made with the rights of the system or
// of an administrator and forbids non-system accounts from creating further pipe
// instances. A descriptor that does not fit the buffer or holds an unknown allow
// ACE is not proven and falls back to the process check. The service manager
// takes 1.6 ms to name the process of the service.
func systemOwned(conn net.Conn) bool {
	f, ok := conn.(interface{ Fd() uintptr })
	if !ok {
		return false
	}
	var words [32]uint64 // aligned for the kernel
	sd := (*[256]byte)(unsafe.Pointer(&words))[:]
	var need uint32
	status, _, _ := procQuerySecurity.Call(f.Fd(),
		windows.OWNER_SECURITY_INFORMATION|windows.DACL_SECURITY_INFORMATION,
		uintptr(unsafe.Pointer(&words)), uintptr(len(sd)), uintptr(unsafe.Pointer(&need)))
	if status != 0 {
		return false
	}
	return trustedServiceDescriptor(sd)
}

func trustedServiceDescriptor(sd []byte) bool {
	return ownedBySystem(sd) && daclForbidsSecondInstance(sd)
}

func sidLength(b []byte) (int, bool) {
	if len(b) < 8 || b[0] != 1 {
		return 0, false
	}
	n := 8 + 4*int(b[1])
	if n > len(b) {
		return 0, false
	}
	return n, true
}

func isSystemSID(b []byte) bool {
	n, ok := sidLength(b)
	if !ok {
		return false
	}
	s := b[:n]
	return bytes.Equal(s, sidBytesSystem) || bytes.Equal(s, sidBytesAdmins)
}

// ownedBySystem reads the owner of a self-relative security descriptor: S-1-5-18
// is the system, S-1-5-32-544 the group of the administrators.
func ownedBySystem(sd []byte) bool {
	if len(sd) < 20 {
		return false
	}
	at := int(binary.LittleEndian.Uint32(sd[4:]))
	if at < 20 || at >= len(sd) {
		return false
	}
	return isSystemSID(sd[at:])
}

func ownedBySID(sd []byte, sids ...*windows.SID) bool {
	if len(sd) < 20 {
		return false
	}
	at := int(binary.LittleEndian.Uint32(sd[4:]))
	if at < 20 || at >= len(sd) {
		return false
	}
	n, ok := sidLength(sd[at:])
	if !ok {
		return false
	}
	owner := sd[at : at+n]
	for _, target := range sids {
		if target == nil {
			continue
		}
		tn := target.Len()
		if tn != n {
			continue
		}
		if bytes.Equal(owner, unsafe.Slice((*byte)(unsafe.Pointer(target)), tn)) {
			return true
		}
	}
	return false
}

// daclForbidsSecondInstance reports whether sd carries a self-relative DACL in
// which no non-system access-allowed ACE grants FILE_CREATE_PIPE_INSTANCE (0x4),
// GENERIC_WRITE, or GENERIC_ALL. A NULL DACL, missing DACL, truncated header, or
// unrecognized ACE type returns false (not proven).
func daclForbidsSecondInstance(sd []byte) bool {
	if len(sd) < 20 || sd[0] != 1 {
		return false
	}
	control := binary.LittleEndian.Uint16(sd[2:4])
	if control&seSelfRelative == 0 || control&seDACLPresent == 0 {
		return false
	}
	daclOff := int(binary.LittleEndian.Uint32(sd[16:20]))
	if daclOff == 0 || daclOff < 20 || daclOff+8 > len(sd) {
		return false
	}
	acl := sd[daclOff:]
	aclSize := int(binary.LittleEndian.Uint16(acl[2:4]))
	aceCount := int(binary.LittleEndian.Uint16(acl[4:6]))
	if aclSize < 8 || aclSize > len(acl) {
		return false
	}
	pos := 8
	for i := 0; i < aceCount; i++ {
		if pos+4 > aclSize {
			return false
		}
		aceType := acl[pos]
		aceSize := int(binary.LittleEndian.Uint16(acl[pos+2 : pos+4]))
		if aceSize < 4 || pos+aceSize > aclSize {
			return false
		}
		switch aceType {
		case aceTypeAccessAllowed:
			if aceSize < 8 {
				return false
			}
			mask := binary.LittleEndian.Uint32(acl[pos+4 : pos+8])
			if mask&pipeInstanceRights != 0 && !isSystemSID(acl[pos+8:pos+aceSize]) {
				return false
			}
		case aceTypeAccessDenied:
			// A deny ACE cannot grant create-instance rights.
		default:
			// Fail closed on object, callback, or unknown ACE types.
			return false
		}
		pos += aceSize
	}
	return true
}
