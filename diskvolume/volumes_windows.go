package diskvolume

import (
	"encoding/binary"
	"fmt"
	"strings"
	"unsafe"

	"golang.org/x/sys/windows"
)

// Bus types of STORAGE_BUS_TYPE (winioctl.h) that are inside the computer.
const (
	busSCSI  = 1
	busATAPI = 2
	busATA   = 3
	busRAID  = 8
	busSAS   = 10
	busSATA  = 11
	busNVMe  = 17
	busSCM   = 18
	busUFS   = 19
)

const ioctlStorageQueryProperty = 0x002D1400

// Volume is one volume that is indexed.
type Volume struct {
	Root       string // "C:\"
	FileSystem string // "NTFS" or "ReFS"
	Serial     uint32
	BusType    uint32
}

// indexable is the rule of which volumes are indexed: a local fixed NTFS or
// ReFS volume on an internal bus. Anything not named is left out, so a disk
// image (virtual, file-backed) stays detachable.
func indexable(driveType uint32, fileSystem string, busType uint32, removable bool) bool {
	if driveType != windows.DRIVE_FIXED || removable {
		return false
	}
	if !strings.EqualFold(fileSystem, "NTFS") && !strings.EqualFold(fileSystem, "ReFS") {
		return false
	}
	switch busType {
	case busSCSI, busATAPI, busATA, busRAID, busSAS, busSATA, busNVMe, busSCM, busUFS:
		return true
	}
	return false
}

// Volumes returns the volumes with a drive letter that are indexed now. A
// volume that cannot be asked (no media, locked, being removed) is left out.
func Volumes() ([]Volume, error) {
	mask, err := windows.GetLogicalDrives()
	if err != nil {
		return nil, fmt.Errorf("diskvolume: list drives: %w", err)
	}
	var out []Volume
	for i := range 26 {
		if mask&(1<<i) == 0 {
			continue
		}
		letter := string(rune('A' + i))
		root := letter + `:\`
		rootPtr, err := windows.UTF16PtrFromString(root)
		if err != nil {
			continue
		}
		// The type first: asking a network drive for more can take long.
		driveType := windows.GetDriveType(rootPtr)
		if driveType != windows.DRIVE_FIXED || isSubstituted(letter+":") {
			continue
		}
		var serial uint32
		var fsName [windows.MAX_PATH + 1]uint16
		if err := windows.GetVolumeInformation(rootPtr, nil, 0, &serial, nil, nil, &fsName[0], uint32(len(fsName))); err != nil {
			continue
		}
		busType, removable, err := busOf(`\\.\` + letter + ":")
		if err != nil {
			continue
		}
		fs := windows.UTF16ToString(fsName[:])
		if indexable(driveType, fs, busType, removable) {
			out = append(out, Volume{Root: root, FileSystem: fs, Serial: serial, BusType: busType})
		}
	}
	return out, nil
}

// isSubstituted reports a letter made by "subst": a folder, not a volume.
func isSubstituted(drive string) bool {
	name, err := windows.UTF16PtrFromString(drive)
	if err != nil {
		return false
	}
	var target [1024]uint16
	if _, err := windows.QueryDosDevice(name, &target[0], uint32(len(target))); err != nil {
		return false
	}
	return strings.HasPrefix(windows.UTF16ToString(target[:]), `\??\`)
}

func busOf(device string) (busType uint32, removable bool, err error) {
	h, err := openPath(device, 0, 0)
	if err != nil {
		return 0, false, err
	}
	defer windows.CloseHandle(h)
	var queryWords [2]uint64 // StorageDeviceProperty, PropertyStandardQuery
	var outWords [128]uint64
	query := (*[12]byte)(unsafe.Pointer(&queryWords))
	out := (*[1024]byte)(unsafe.Pointer(&outWords))
	var n uint32
	err = windows.DeviceIoControl(h, ioctlStorageQueryProperty, &query[0], uint32(len(query)), &out[0], uint32(len(out)), &n, nil)
	if err != nil {
		return 0, false, err
	}
	if n < 32 {
		return 0, false, fmt.Errorf("diskvolume: %s: short device descriptor", device)
	}
	return binary.LittleEndian.Uint32(out[28:]), out[10] != 0, nil
}
