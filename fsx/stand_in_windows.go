package fsx

import (
	"errors"
	"os"
	"unsafe"

	"golang.org/x/sys/windows"
)

// StandInFor makes the partial take over from old, the file it holds an edited
// version of: its access rights, named streams, creation time, attributes and
// compression. It is ReplaceOriginal for an edit that moves the old file to the
// Recycle Bin first (FILEDO-1400), so it is called while old is still in its
// place. After an error nothing has changed and the caller gives the edit up: a
// private file must not come out readable for others.
func (p *PartialFile) StandInFor(old string) error {
	if p.done || p.closed {
		return errors.New("partial file already finished")
	}
	name, err := windows.UTF16PtrFromString(LongPath(old))
	if err != nil {
		return err
	}
	var info windows.Win32FileAttributeData
	if err := windows.GetFileAttributesEx(name, windows.GetFileExInfoStandard, (*byte)(unsafe.Pointer(&info))); err != nil {
		return &os.PathError{Op: "read attributes", Path: old, Err: err}
	}
	p.keepFrom = old
	err = p.takeKept()
	p.keepFrom = ""
	if err != nil {
		return err
	}
	h := windows.Handle(p.File.Fd())
	if info.FileAttributes&windows.FILE_ATTRIBUTE_COMPRESSED != 0 {
		const fsctlSetCompression, formatDefault = 0x9C040, uint16(1)
		format, n := formatDefault, uint32(0)
		_ = windows.DeviceIoControl(h, fsctlSetCompression, (*byte)(unsafe.Pointer(&format)), 2, nil, 0, &n, nil)
	}
	_ = windows.SetFileTime(h, &info.CreationTime, nil, nil)
	if err := copyRights(old, p.partial); err != nil {
		return err
	}
	p.stoodIn = true
	return nil
}

// copyRights gives to the access list of from, entry by entry, with what was
// inherited in it and whether it inherits at all. On a share it does what the
// server allows.
func copyRights(from, to string) error {
	err := setRightsOf(from, to)
	if err != nil && onShare(to) {
		return nil
	}
	return err
}

func setRightsOf(from, to string) error {
	want, err := windows.GetNamedSecurityInfo(LongPath(from), windows.SE_FILE_OBJECT, windows.DACL_SECURITY_INFORMATION)
	if err != nil {
		if errors.Is(err, windows.ERROR_NOT_SUPPORTED) || errors.Is(err, windows.ERROR_INVALID_FUNCTION) {
			return nil // a drive without access rights
		}
		return &os.PathError{Op: "read access rights", Path: from, Err: err}
	}
	// Mostly both have just what their folder hands down.
	if have, err := windows.GetNamedSecurityInfo(LongPath(to), windows.SE_FILE_OBJECT, windows.DACL_SECURITY_INFORMATION); err == nil && have.String() == want.String() {
		return nil
	}
	name, err := windows.UTF16PtrFromString(LongPath(to))
	if err != nil {
		return err
	}
	h, err := windows.CreateFile(name, windows.WRITE_DAC,
		windows.FILE_SHARE_READ|windows.FILE_SHARE_WRITE|windows.FILE_SHARE_DELETE, nil, windows.OPEN_EXISTING, windows.FILE_FLAG_OPEN_REPARSE_POINT, 0)
	if err == nil {
		// Without the request Windows drops the mark that the list takes part in
		// inheritance.
		if control, _, cerr := want.Control(); cerr == nil && control&windows.SE_DACL_AUTO_INHERITED != 0 {
			_ = want.SetControl(windows.SE_DACL_AUTO_INHERIT_REQ, windows.SE_DACL_AUTO_INHERIT_REQ)
		}
		err = windows.SetKernelObjectSecurity(h, windows.DACL_SECURITY_INFORMATION, want)
		_ = windows.CloseHandle(h)
	}
	if err != nil {
		return &os.PathError{Op: "set access rights", Path: to, Err: err}
	}
	return nil
}
