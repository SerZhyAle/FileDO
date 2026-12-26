//go:build windows

// Package driveeject finds the device behind a drive letter and asks Windows to
// let it go, as the "Safely remove hardware" icon does. It never forces a
// drive away: Windows asks every program that has the drive open, and one that
// says no keeps it (FILEDO-1067).
package driveeject

import (
	"context"
	"encoding/binary"
	"errors"
	"fmt"
	"strings"
	"time"
	"unsafe"

	"golang.org/x/sys/windows"
)

const (
	fileDeviceDisk = 7

	ioctlStorageGetDeviceNumber = 0x002D1080
	ioctlStorageMediaRemoval    = 0x002D4804
	ioctlStorageEjectMedia      = 0x002D4808
	fsctlLockVolume             = 0x00090018
	fsctlDismountVolume         = 0x00090020

	crSuccess      = 0
	crRemoveVetoed = 0x17

	cmDRPDeviceDesc   = 0x01
	cmDRPFriendlyName = 0x0D
	cmDRPCapabilities = 0x10
	capRemovable      = 0x4

	policyNoRemoval = 1 // CM_REMOVAL_POLICY_EXPECT_NO_REMOVAL

	// climb is how far above the disk the unit that is pulled out may be: a USB
	// disk's own node is one or two below the stick.
	climb = 4
)

// The kinds of refusal (PNP_VETO_TYPE) that no closed program would lift.
const (
	vetoIllegalRequest = 8
	vetoNoRights       = 12
	vetoAlreadyRemoved = 13
)

var (
	guidDisk = windows.GUID{Data1: 0x53f56307, Data2: 0xb6bf, Data3: 0x11d0, Data4: [8]byte{0x94, 0xf2, 0x00, 0xa0, 0xc9, 0x1e, 0xfb, 0x8b}}

	keyInstanceID    = devPropKey{windows.GUID{Data1: 0x78c34fc8, Data2: 0x104a, Data3: 0x4aca, Data4: [8]byte{0x9e, 0xa4, 0x52, 0x4d, 0x52, 0x99, 0x6e, 0x57}}, 256}
	keyRemovalPolicy = devPropKey{windows.GUID{Data1: 0xa45c254e, Data2: 0xdf1c, Data3: 0x4efd, Data4: [8]byte{0x80, 0x20, 0x67, 0xd1, 0x46, 0xa8, 0x50, 0xe0}}, 33}

	cfgmgr           = windows.NewLazySystemDLL("cfgmgr32.dll")
	procInterfaceKey = cfgmgr.NewProc("CM_Get_Device_Interface_PropertyW")
	procLocate       = cfgmgr.NewProc("CM_Locate_DevNodeW")
	procNodeKey      = cfgmgr.NewProc("CM_Get_DevNode_PropertyW")
	procNodeRegistry = cfgmgr.NewProc("CM_Get_DevNode_Registry_PropertyW")
	procParent       = cfgmgr.NewProc("CM_Get_Parent")
	procRequestEject = cfgmgr.NewProc("CM_Request_Device_EjectW")
)

type devPropKey struct {
	fmtid windows.GUID
	pid   uint32
}

// ErrNotDisk is a letter with no disk behind it: a network, optical or
// substituted drive.
var ErrNotDisk = errors.New("driveeject: no disk is behind this letter")

// Device is what leaves the computer when a drive is removed.
type Device struct {
	Name      string   // what Windows calls the disk
	Disk      uint32   // the physical disk of the asked letter
	Letters   []string // every drive that goes with it, "E:" first when asked for E
	Removable bool     // Windows expects it to be taken out
	mediaOnly bool     // one card of a reader with several slots
	node      uint32
}

// Refusal says that Windows did not let the drive go.
type Refusal struct {
	Kind uint32 // PNP_VETO_TYPE
	By   string // what refused, as Windows names it; often only the device itself
	Err  error  // set when it is not a veto of a program or driver
}

func (r *Refusal) Error() string {
	switch {
	case r.Err != nil:
		return r.Err.Error()
	case r.Kind == vetoIllegalRequest:
		return "the device cannot be let go by a program"
	case r.Kind == vetoNoRights:
		return "Windows asks for administrator rights"
	case r.Kind == vetoAlreadyRemoved:
		return "Windows is removing it already"
	}
	return fmt.Sprintf("Windows refused (kind %d, %s)", r.Kind, r.By)
}

func (r *Refusal) Unwrap() error { return r.Err }

// InUse reports whether closing a program can help.
func (r *Refusal) InUse() bool {
	return r.Err == nil && r.Kind != vetoIllegalRequest && r.Kind != vetoNoRights && r.Kind != vetoAlreadyRemoved
}

type disk struct {
	number uint32
	node   uint32
	above  []uint32 // the nodes over it, nearest first
}

// Find returns the device of a drive letter. It opens nothing for reading or
// writing and needs no administrator rights.
func Find(letter byte) (*Device, error) {
	number, err := numberOf(`\\.\` + string(rune(letter)) + ":")
	if err != nil {
		return nil, err
	}
	disks, err := presentDisks()
	if err != nil {
		return nil, err
	}
	var own *disk
	for i := range disks {
		if disks[i].number == number {
			own = &disks[i]
		}
	}
	if own == nil {
		return nil, fmt.Errorf("driveeject: Windows lists no device for disk %d", number)
	}
	d := &Device{Disk: number, node: own.node, Name: nodeText(own.node, cmDRPFriendlyName)}
	if d.Name == "" {
		d.Name = nodeText(own.node, cmDRPDeviceDesc)
	}
	policy, err := nodeNumber(own.node)
	d.Removable = err == nil && policy != 0 && policy != policyNoRemoval
	for _, node := range append([]uint32{own.node}, own.above...) {
		if capabilities(node)&capRemovable != 0 {
			d.node = node
			break
		}
	}

	// Every disk under the same unit goes with it.
	together := map[uint32]bool{}
	for _, other := range disks {
		for _, node := range append([]uint32{other.node}, other.above...) {
			if node == d.node {
				together[other.number] = true
			}
		}
	}
	if len(together) > 1 && driveType(letter) == windows.DRIVE_REMOVABLE {
		d.mediaOnly = true
		together = map[uint32]bool{number: true}
	}
	d.Letters = []string{string(rune(letter)) + ":"}
	mask, _ := windows.GetLogicalDrives()
	for i := range 26 {
		l := byte('A' + i)
		if mask&(1<<i) == 0 || l == letter {
			continue
		}
		if n, err := numberOf(`\\.\` + string(rune(l)) + ":"); err == nil && together[n] {
			d.Letters = append(d.Letters, string(rune(l))+":")
		}
	}
	return d, nil
}

// Eject asks Windows to let the device go. A program that is just closing gets
// a second and a third chance. A *Refusal says who or what kept the drive.
func (d *Device) Eject(ctx context.Context) error {
	var err error
	for try := 0; try < 3; try++ {
		if try > 0 {
			select {
			case <-time.After(500 * time.Millisecond):
			case <-ctx.Done():
				return ctx.Err()
			}
		}
		// A driver or a program that does not answer must not hang the caller.
		done := make(chan error, 1)
		go func() {
			if d.mediaOnly {
				done <- ejectMedia(d.Letters[0])
			} else {
				done <- ejectNode(d.node)
			}
		}()
		select {
		case err = <-done:
		case <-ctx.Done():
			return ctx.Err()
		}
		var r *Refusal
		if err == nil || !errors.As(err, &r) || !r.InUse() {
			return err
		}
	}
	return err
}

func ejectNode(node uint32) error {
	var kind uint32
	var name [windows.MAX_PATH]uint16
	r, _, _ := procRequestEject.Call(uintptr(node), uintptr(unsafe.Pointer(&kind)), uintptr(unsafe.Pointer(&name[0])), uintptr(len(name)), 0)
	switch {
	case r == crRemoveVetoed, r == crSuccess && kind != 0:
		return &Refusal{Kind: kind, By: windows.UTF16ToString(name[:])}
	case r != crSuccess:
		return &Refusal{Err: fmt.Errorf("Windows could not remove the device (configuration manager code %d)", r)}
	}
	return nil
}

// ejectMedia lets one card of a reader go and leaves the other slots alone.
func ejectMedia(drive string) error {
	p, err := windows.UTF16PtrFromString(`\\.\` + drive)
	if err != nil {
		return err
	}
	h, err := windows.CreateFile(p, windows.GENERIC_READ|windows.GENERIC_WRITE, windows.FILE_SHARE_READ|windows.FILE_SHARE_WRITE, nil, windows.OPEN_EXISTING, 0, 0)
	if err != nil {
		return &Refusal{Err: err}
	}
	defer windows.CloseHandle(h)
	var n uint32
	if err := windows.DeviceIoControl(h, fsctlLockVolume, nil, 0, nil, 0, &n, nil); err != nil {
		if errors.Is(err, windows.ERROR_ACCESS_DENIED) {
			return &Refusal{Kind: 5, By: drive} // PNP_VetoOutstandingOpen
		}
		return &Refusal{Err: err}
	}
	if err := windows.DeviceIoControl(h, fsctlDismountVolume, nil, 0, nil, 0, &n, nil); err != nil {
		return &Refusal{Err: err}
	}
	allow := byte(0)
	_ = windows.DeviceIoControl(h, ioctlStorageMediaRemoval, &allow, 1, nil, 0, &n, nil)
	if err := windows.DeviceIoControl(h, ioctlStorageEjectMedia, nil, 0, nil, 0, &n, nil); err != nil {
		return &Refusal{Err: err}
	}
	return nil
}

func driveType(letter byte) uint32 {
	p, err := windows.UTF16PtrFromString(string(rune(letter)) + `:\`)
	if err != nil {
		return windows.DRIVE_UNKNOWN
	}
	return windows.GetDriveType(p)
}

// numberOf is the physical disk behind a volume or a disk path.
func numberOf(path string) (uint32, error) {
	p, err := windows.UTF16PtrFromString(path)
	if err != nil {
		return 0, err
	}
	h, err := windows.CreateFile(p, 0, windows.FILE_SHARE_READ|windows.FILE_SHARE_WRITE, nil, windows.OPEN_EXISTING, 0, 0)
	if err != nil {
		return 0, err
	}
	defer windows.CloseHandle(h)
	var out [12]byte
	var n uint32
	if err := windows.DeviceIoControl(h, ioctlStorageGetDeviceNumber, nil, 0, &out[0], uint32(len(out)), &n, nil); err != nil {
		return 0, ErrNotDisk
	}
	if n < 12 || binary.LittleEndian.Uint32(out[:]) != fileDeviceDisk {
		return 0, ErrNotDisk
	}
	return binary.LittleEndian.Uint32(out[4:]), nil
}

func presentDisks() ([]disk, error) {
	paths, err := windows.CM_Get_Device_Interface_List("", &guidDisk, windows.CM_GET_DEVICE_INTERFACE_LIST_PRESENT)
	if err != nil {
		return nil, fmt.Errorf("driveeject: list disks: %w", err)
	}
	var out []disk
	for _, path := range paths {
		if path == "" {
			continue
		}
		number, err := numberOf(path)
		if err != nil {
			continue
		}
		node, err := nodeOf(path)
		if err != nil {
			continue
		}
		d := disk{number: number, node: node}
		for at := node; len(d.above) < climb; {
			var up uint32
			if r, _, _ := procParent.Call(uintptr(unsafe.Pointer(&up)), uintptr(at), 0); r != crSuccess {
				break
			}
			d.above = append(d.above, up)
			at = up
		}
		out = append(out, d)
	}
	return out, nil
}

// nodeOf is the device node of an interface path.
func nodeOf(path string) (uint32, error) {
	p, err := windows.UTF16PtrFromString(path)
	if err != nil {
		return 0, err
	}
	var kind uint32
	var id [512]uint16
	size := uint32(len(id) * 2)
	if r, _, _ := procInterfaceKey.Call(uintptr(unsafe.Pointer(p)), uintptr(unsafe.Pointer(&keyInstanceID)), uintptr(unsafe.Pointer(&kind)),
		uintptr(unsafe.Pointer(&id[0])), uintptr(unsafe.Pointer(&size)), 0); r != crSuccess {
		return 0, fmt.Errorf("driveeject: instance of %s: code %d", path, r)
	}
	var node uint32
	if r, _, _ := procLocate.Call(uintptr(unsafe.Pointer(&node)), uintptr(unsafe.Pointer(&id[0])), 0); r != crSuccess {
		return 0, fmt.Errorf("driveeject: device of %s: code %d", path, r)
	}
	return node, nil
}

func nodeNumber(node uint32) (uint32, error) {
	var kind, value uint32
	size := uint32(4)
	if r, _, _ := procNodeKey.Call(uintptr(node), uintptr(unsafe.Pointer(&keyRemovalPolicy)), uintptr(unsafe.Pointer(&kind)),
		uintptr(unsafe.Pointer(&value)), uintptr(unsafe.Pointer(&size)), 0); r != crSuccess {
		return 0, fmt.Errorf("driveeject: removal policy: code %d", r)
	}
	return value, nil
}

func capabilities(node uint32) uint32 {
	var value uint32
	size := uint32(4)
	if r, _, _ := procNodeRegistry.Call(uintptr(node), cmDRPCapabilities, 0, uintptr(unsafe.Pointer(&value)), uintptr(unsafe.Pointer(&size)), 0); r != crSuccess {
		return 0
	}
	return value
}

func nodeText(node uint32, property uintptr) string {
	var text [256]uint16
	size := uint32(len(text) * 2)
	if r, _, _ := procNodeRegistry.Call(uintptr(node), property, 0, uintptr(unsafe.Pointer(&text[0])), uintptr(unsafe.Pointer(&size)), 0); r != crSuccess {
		return ""
	}
	return strings.TrimSpace(windows.UTF16ToString(text[:]))
}
