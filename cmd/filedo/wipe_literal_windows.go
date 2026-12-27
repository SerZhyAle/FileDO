//go:build windows

package main

// os.Root cleans every name it is given the way Windows cleans a typed path:
// `trailing.` becomes `trailing`, which is another file or none, and a device
// name such as NUL is refused as an escape. A delete has to remove the entry the
// folder listed, so for such a name the operations below hand it to the kernel
// as it is, relative to an open folder handle (FILEDO-1723). What FILEDO-1670
// secured stays: nothing is resolved by a path, and no step goes through a
// junction or a link.

import (
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"unsafe"

	"filedo/fsx"

	"golang.org/x/sys/windows"
)

// rootKeepsName reports whether os.Root takes every component of rel as it is.
func rootKeepsName(rel string) bool {
	for _, name := range strings.Split(rel, `\`) {
		if strings.HasSuffix(name, ".") || strings.HasSuffix(name, " ") || !filepath.IsLocal(name) {
			return false
		}
	}
	return true
}

func ntErrno(err error) error {
	var status windows.NTStatus
	if errors.As(err, &status) {
		return status.Errno()
	}
	return err
}

// openAt opens the one entry name of the folder dir: the entry itself, never
// what it points at.
func openAt(dir windows.Handle, name string, access uint32) (windows.Handle, error) {
	if name == "" || name == "." || name == ".." || strings.ContainsAny(name, `\/:`) {
		return windows.InvalidHandle, windows.ERROR_INVALID_NAME
	}
	objectName, err := windows.NewNTUnicodeString(name)
	if err != nil {
		return windows.InvalidHandle, err
	}
	attrs := &windows.OBJECT_ATTRIBUTES{
		RootDirectory: dir,
		ObjectName:    objectName,
		Attributes:    windows.OBJ_CASE_INSENSITIVE,
	}
	attrs.Length = uint32(unsafe.Sizeof(*attrs))
	var h windows.Handle
	var iosb windows.IO_STATUS_BLOCK
	err = windows.NtCreateFile(&h, access|windows.SYNCHRONIZE, attrs, &iosb, nil, 0,
		windows.FILE_SHARE_READ|windows.FILE_SHARE_WRITE|windows.FILE_SHARE_DELETE,
		windows.FILE_OPEN,
		windows.FILE_OPEN_REPARSE_POINT|windows.FILE_OPEN_FOR_BACKUP_INTENT|windows.FILE_SYNCHRONOUS_IO_NONALERT,
		0, 0)
	if err != nil {
		return windows.InvalidHandle, ntErrno(err)
	}
	return h, nil
}

// openBelow opens the entry rel under root: one name, or several separated by
// `\`, each read from a folder listing. Every folder on the way is opened by
// itself relative to the one before it and must be a real folder.
func openBelow(root *os.Root, rel string, access uint32) (windows.Handle, error) {
	rf, err := root.Open(".")
	if err != nil {
		return windows.InvalidHandle, err
	}
	defer rf.Close()

	names := strings.Split(rel, `\`)
	dir := windows.Handle(rf.Fd())
	held := windows.InvalidHandle
	defer func() {
		if held != windows.InvalidHandle {
			_ = windows.CloseHandle(held)
		}
	}()
	for _, name := range names[:len(names)-1] {
		next, err := openAt(dir, name, windows.FILE_READ_ATTRIBUTES|windows.FILE_TRAVERSE)
		if err != nil {
			return windows.InvalidHandle, err
		}
		if held != windows.InvalidHandle {
			_ = windows.CloseHandle(held)
		}
		held, dir = next, next
		var info windows.ByHandleFileInformation
		if err := windows.GetFileInformationByHandle(next, &info); err != nil {
			return windows.InvalidHandle, err
		}
		if info.FileAttributes&windows.FILE_ATTRIBUTE_DIRECTORY == 0 || info.FileAttributes&windows.FILE_ATTRIBUTE_REPARSE_POINT != 0 {
			return windows.InvalidHandle, fmt.Errorf("%s changed identity or became a reparse point before delete", rel)
		}
	}
	return openAt(dir, names[len(names)-1], access)
}

// lstatInRoot is root.Lstat for any name a folder can hold.
func lstatInRoot(root *os.Root, rel string) (os.FileInfo, error) {
	if rootKeepsName(rel) {
		return root.Lstat(rel)
	}
	h, err := openBelow(root, rel, windows.FILE_READ_ATTRIBUTES)
	if err != nil {
		return nil, &os.PathError{Op: "lstat", Path: rel, Err: explainUNCDeviceRefusal(filepath.Join(root.Name(), rel), err)}
	}
	f := os.NewFile(uintptr(h), rel)
	defer f.Close()
	return f.Stat()
}

// removeInRoot is root.Remove for any name a folder can hold: a file, an empty
// folder, or a link itself.
func removeInRoot(root *os.Root, rel string) error {
	if rootKeepsName(rel) {
		return root.Remove(rel)
	}
	if err := removeLiteral(root, rel); err != nil {
		return &os.PathError{Op: "remove", Path: rel, Err: explainUNCDeviceRefusal(filepath.Join(root.Name(), rel), err)}
	}
	return nil
}

func removeLiteral(root *os.Root, rel string) error {
	h, err := openBelow(root, rel, windows.DELETE|windows.FILE_READ_ATTRIBUTES)
	if errors.Is(err, windows.ERROR_ACCESS_DENIED) {
		// The right to delete can come from the parent alone.
		h, err = openBelow(root, rel, windows.DELETE)
	}
	if err != nil {
		return err
	}
	flags := uint32(windows.FILE_DISPOSITION_DELETE | windows.FILE_DISPOSITION_POSIX_SEMANTICS | windows.FILE_DISPOSITION_IGNORE_READONLY_ATTRIBUTE)
	var iosb windows.IO_STATUS_BLOCK
	err = windows.NtSetInformationFile(h, &iosb, (*byte)(unsafe.Pointer(&flags)), uint32(unsafe.Sizeof(flags)), windows.FileDispositionInformationEx)
	_ = windows.CloseHandle(h)
	switch err {
	case nil:
		return nil
	case windows.STATUS_INVALID_INFO_CLASS, windows.STATUS_INVALID_PARAMETER, windows.STATUS_NOT_SUPPORTED:
		// FAT and older systems: the plain disposition, which a read-only entry refuses.
	default:
		return ntErrno(err)
	}
	h, err = openBelow(root, rel, windows.DELETE|windows.FILE_READ_ATTRIBUTES|windows.FILE_WRITE_ATTRIBUTES)
	if err != nil {
		return err
	}
	defer windows.CloseHandle(h)
	if err := clearReadOnlyByHandle(h); err != nil {
		return err
	}
	del := byte(1)
	return windows.SetFileInformationByHandle(h, windows.FileDispositionInfo, &del, 1)
}

// makeWritableInRoot clears the read-only attribute of the entry rel; info is
// what lstatInRoot said about it.
func makeWritableInRoot(root *os.Root, rel string, info os.FileInfo) error {
	if rootKeepsName(rel) {
		return root.Chmod(rel, info.Mode().Perm()|0o200)
	}
	h, err := openBelow(root, rel, windows.FILE_READ_ATTRIBUTES|windows.FILE_WRITE_ATTRIBUTES)
	if err != nil {
		return &os.PathError{Op: "chmod", Path: rel, Err: err}
	}
	defer windows.CloseHandle(h)
	return clearReadOnlyByHandle(h)
}

func clearReadOnlyByHandle(h windows.Handle) error {
	var info windows.ByHandleFileInformation
	if err := windows.GetFileInformationByHandle(h, &info); err != nil {
		return err
	}
	if info.FileAttributes&windows.FILE_ATTRIBUTE_READONLY == 0 {
		return nil
	}
	basic := planFileBasicInfo{FileAttributes: info.FileAttributes &^ windows.FILE_ATTRIBUTE_READONLY}
	if basic.FileAttributes == 0 {
		basic.FileAttributes = windows.FILE_ATTRIBUTE_NORMAL // zero means "leave as it is"
	}
	return windows.SetFileInformationByHandle(h, windows.FileBasicInfo, (*byte)(unsafe.Pointer(&basic)), uint32(unsafe.Sizeof(basic)))
}

// openRootOfChild opens the child folder name of parent as a root. A name
// os.Root does not take as it is goes by its literal path; the caller accepts
// the result only when it is the very object the parent holds under that name.
func openRootOfChild(parent *os.Root, name string) (*os.Root, error) {
	if rootKeepsName(name) {
		return parent.OpenRoot(name)
	}
	dir, err := fsx.Abs(parent.Name())
	if err != nil {
		return nil, err
	}
	return os.OpenRoot(fsx.Exact(fsx.Child(dir, name)))
}

// removeAllLiteralInRoot is parent.RemoveAll for a name os.Root does not take
// as it is.
func removeAllLiteralInRoot(parent *os.Root, fullPath, name string) error {
	info, err := lstatInRoot(parent, name)
	if errors.Is(err, os.ErrNotExist) {
		return nil
	}
	if err != nil {
		return pathErrWithFullPath(fullPath, err)
	}
	if info.IsDir() && !isReparseFileInfo(info) {
		sub, err := openVerifiedSubRoot(parent, name, fullPath, info)
		if errors.Is(err, os.ErrNotExist) {
			return nil
		}
		if err != nil {
			return err
		}
		err = removeAllClearingReadOnlyRootContents(sub, fullPath)
		_ = sub.Close()
		if err != nil {
			return err
		}
	}
	return removeEntryInRoot(parent, fullPath, name, isReadOnlyFileInfo(info))
}
