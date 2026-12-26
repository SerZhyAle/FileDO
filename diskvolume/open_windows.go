package diskvolume

import (
	"errors"
	"fmt"
	"unsafe"

	"filedo/diskindex"

	"golang.org/x/sys/windows"
)

const (
	shareAll = windows.FILE_SHARE_READ | windows.FILE_SHARE_WRITE | windows.FILE_SHARE_DELETE

	classFileIDInfo    = 18
	extendedFileIDType = 2
)

var procOpenFileByID = windows.NewLazySystemDLL("kernel32.dll").NewProc("OpenFileById")

func openPath(path string, access, flags uint32) (windows.Handle, error) {
	p, err := windows.UTF16PtrFromString(path)
	if err != nil {
		return windows.InvalidHandle, err
	}
	return windows.CreateFile(p, access, shareAll, nil, windows.OPEN_EXISTING, flags, 0)
}

// openRoot opens the root folder of a volume; it serves as the volume hint of
// openByID. root is "C:\".
func openRoot(root string) (windows.Handle, error) {
	h, err := openPath(root, windows.FILE_READ_ATTRIBUTES, windows.FILE_FLAG_BACKUP_SEMANTICS)
	if err != nil {
		return h, fmt.Errorf("diskvolume: open %s: %w", root, err)
	}
	return h, nil
}

// openByID opens a file or folder of the hint's volume. A reparse point is
// opened itself, never followed.
func openByID(hint windows.Handle, id diskindex.ID, access uint32) (windows.Handle, error) {
	d := struct {
		Size uint32
		Type uint32
		ID   diskindex.ID
	}{Size: 24, Type: extendedFileIDType, ID: id}
	r, _, err := procOpenFileByID.Call(uintptr(hint), uintptr(unsafe.Pointer(&d)), uintptr(access),
		uintptr(shareAll), 0, uintptr(windows.FILE_FLAG_BACKUP_SEMANTICS|windows.FILE_FLAG_OPEN_REPARSE_POINT))
	if windows.Handle(r) == windows.InvalidHandle {
		return windows.InvalidHandle, err
	}
	return windows.Handle(r), nil
}

func idOf(h windows.Handle) (diskindex.ID, error) {
	var words [3]uint64 // FILE_ID_INFO: volume serial, then the 128-bit ID
	b := (*[24]byte)(unsafe.Pointer(&words))
	var id diskindex.ID
	if err := windows.GetFileInformationByHandleEx(h, classFileIDInfo, &b[0], uint32(len(b))); err != nil {
		return id, err
	}
	copy(id[:], b[8:])
	return id, nil
}

// FolderID returns the file ID of a folder named by its path.
func FolderID(path string) (diskindex.ID, error) {
	h, err := openPath(path, windows.FILE_READ_ATTRIBUTES, windows.FILE_FLAG_BACKUP_SEMANTICS|windows.FILE_FLAG_OPEN_REPARSE_POINT)
	if err != nil {
		return diskindex.ID{}, fmt.Errorf("diskvolume: open %s: %w", path, err)
	}
	defer windows.CloseHandle(h)
	id, err := idOf(h)
	if err != nil {
		return id, fmt.Errorf("diskvolume: ID of %s: %w", path, err)
	}
	return id, nil
}

// EnableBackupPrivilege lets the process list folders whatever their access
// lists say. It fails when the account does not hold the privilege.
func EnableBackupPrivilege() error {
	var token windows.Token
	if err := windows.OpenProcessToken(windows.CurrentProcess(), windows.TOKEN_ADJUST_PRIVILEGES|windows.TOKEN_QUERY, &token); err != nil {
		return fmt.Errorf("diskvolume: open process token: %w", err)
	}
	defer token.Close()
	name, err := windows.UTF16PtrFromString("SeBackupPrivilege")
	if err != nil {
		return err
	}
	var luid windows.LUID
	if err := windows.LookupPrivilegeValue(nil, name, &luid); err != nil {
		return fmt.Errorf("diskvolume: look up SeBackupPrivilege: %w", err)
	}
	tp := windows.Tokenprivileges{PrivilegeCount: 1, Privileges: [1]windows.LUIDAndAttributes{{Luid: luid, Attributes: windows.SE_PRIVILEGE_ENABLED}}}
	// AdjustTokenPrivileges succeeds without the privilege too, so it is looked
	// for in the token first.
	if !holds(token, luid) {
		return errors.New("diskvolume: the account does not hold SeBackupPrivilege")
	}
	if err := windows.AdjustTokenPrivileges(token, false, &tp, 0, nil, nil); err != nil {
		return fmt.Errorf("diskvolume: enable SeBackupPrivilege: %w", err)
	}
	return nil
}

func holds(token windows.Token, luid windows.LUID) bool {
	var n uint32
	_ = windows.GetTokenInformation(token, windows.TokenPrivileges, nil, 0, &n)
	if n < uint32(unsafe.Sizeof(windows.Tokenprivileges{})) {
		return false
	}
	buf := make([]byte, n)
	if err := windows.GetTokenInformation(token, windows.TokenPrivileges, &buf[0], n, &n); err != nil {
		return false
	}
	for _, p := range (*windows.Tokenprivileges)(unsafe.Pointer(&buf[0])).AllPrivileges() {
		if p.Luid == luid {
			return true
		}
	}
	return false
}
