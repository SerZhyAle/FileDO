package diskvolume

import (
	"errors"
	"fmt"
	"strings"
	"unsafe"

	"filedo/diskindex"

	"golang.org/x/sys/windows"
)

// FixedRoot gives the root ("C:\") of the fixed local NTFS or ReFS volume with
// this serial number. Two volumes with one number (a cloned disk) give none:
// which of them is meant is not known. The bus is not asked, a Dev Drive in a
// file counts too.
func FixedRoot(serial uint32) (string, error) {
	mask, err := windows.GetLogicalDrives()
	if err != nil {
		return "", fmt.Errorf("diskvolume: list drives: %w", err)
	}
	var found []string
	for i := range 26 {
		if mask&(1<<i) == 0 {
			continue
		}
		letter := string(rune('A' + i))
		root := letter + `:\`
		rootPtr, err := windows.UTF16PtrFromString(root)
		if err != nil || windows.GetDriveType(rootPtr) != windows.DRIVE_FIXED || isSubstituted(letter+":") {
			continue
		}
		var got uint32
		var fsName [windows.MAX_PATH + 1]uint16
		if windows.GetVolumeInformation(rootPtr, nil, 0, &got, nil, nil, &fsName[0], uint32(len(fsName))) != nil || got != serial {
			continue
		}
		if fs := windows.UTF16ToString(fsName[:]); strings.EqualFold(fs, "NTFS") || strings.EqualFold(fs, "ReFS") {
			found = append(found, root)
		}
	}
	if len(found) != 1 {
		return "", fmt.Errorf("diskvolume: %d fixed volumes with serial %08x", len(found), serial)
	}
	return found[0], nil
}

// IDOf returns the file id of an open file.
func IDOf(h windows.Handle) (diskindex.ID, error) { return idOf(h) }

// OpenByID opens a file of the volume whose root folder is root, such as "C:\"
// or the root of a shadow copy. A reparse point is opened itself.
func OpenByID(root string, id diskindex.ID, access uint32) (windows.Handle, error) {
	hint, err := openRoot(root)
	if err != nil {
		return windows.InvalidHandle, err
	}
	defer windows.CloseHandle(hint)
	return openByID(hint, id, access)
}

// OpenInCopy opens the file with this id inside a shadow copy. device is the
// device of the copy without a backslash, rel the path of the file below the
// volume root ("\a\b"). Where the file system refuses ids there, the path is
// used, and the file found must have the id.
func OpenInCopy(device, rel string, id diskindex.ID, access uint32) (windows.Handle, error) {
	if h, err := OpenByID(device+`\`, id, access); err == nil {
		return h, nil
	}
	return openPathWithID(device+rel, id, access)
}

func openPathWithID(path string, id diskindex.ID, access uint32) (windows.Handle, error) {
	h, err := openPath(path, access, windows.FILE_FLAG_BACKUP_SEMANTICS|windows.FILE_FLAG_OPEN_REPARSE_POINT)
	if err != nil {
		return windows.InvalidHandle, err
	}
	got, err := idOf(h)
	if err == nil && got != id {
		err = errors.New("diskvolume: another file is at this path")
	}
	if err != nil {
		windows.CloseHandle(h)
		return windows.InvalidHandle, err
	}
	return h, nil
}

// Descriptor reads owner, group, access list and integrity label of an open
// file, in the form MayRead takes. The handle needs READ_CONTROL.
func Descriptor(h windows.Handle) ([]byte, error) {
	sd, err := windows.GetSecurityInfo(h, windows.SE_FILE_OBJECT, windows.OWNER_SECURITY_INFORMATION|
		windows.GROUP_SECURITY_INFORMATION|windows.DACL_SECURITY_INFORMATION|windows.LABEL_SECURITY_INFORMATION)
	if err != nil {
		return nil, fmt.Errorf("diskvolume: security descriptor: %w", err)
	}
	return unsafe.Slice((*byte)(unsafe.Pointer(sd)), sd.Length()), nil
}

// Names returns every name of an open file as a path from the volume root
// ("\a\b"), the name the handle was found by last; root is the root of its
// volume.
func Names(h windows.Handle, root string) ([]string, error) {
	var info windows.ByHandleFileInformation
	if err := windows.GetFileInformationByHandle(h, &info); err != nil {
		return nil, err
	}
	name := make([]uint16, longPath)
	n, err := windows.GetFinalPathNameByHandle(h, &name[0], uint32(len(name)), volumeNameNone)
	if err != nil || n >= uint32(len(name)) {
		return nil, fmt.Errorf("diskvolume: path of an open file: %v", err)
	}
	path := windows.UTF16ToString(name[:n])
	if info.NumberOfLinks <= 1 {
		return []string{path}, nil
	}
	links, err := linkNames(strings.TrimSuffix(root, `\`) + path)
	if err != nil {
		return nil, err
	}
	return append(links, path), nil
}
