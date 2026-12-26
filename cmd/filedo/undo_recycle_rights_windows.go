//go:build windows

package main

import (
	"encoding/binary"
	"path/filepath"
	"strings"
	"sync"
	"unsafe"

	"golang.org/x/sys/windows"

	"filedo/fsx"
)

// The shell gives an item that it takes into the bin the inherited access rights
// of the bin: its owner, SYSTEM and Administrators. Renamed back, the item would
// keep them, and whoever else the folder lets in could not open it any more
// (FILEDO-1399). Explorer resets the rights when it restores, and so does undo.
// An item that went past the shell still has its own and is left alone.

// binRights holds the rights a bin folder hands down, by the path of the folder.
var binRights sync.Map

// restoreInheritedRights gives path, which has just come out of the bin folder
// binDir, the inherited rights of the folder it is in now, if it has those of the
// bin. Rights set on the item itself stay. The item is back either way, so an
// item whose rights cannot be changed is no failed undo.
func restoreInheritedRights(binDir, path string) {
	if hasBinRights(binDir, path) {
		inheritFolderRights(path)
	}
}

// hasBinRights compares the inherited entries with those of the bin, order
// included: a file of a private folder names the same three in another order.
func hasBinRights(binDir, path string) bool {
	known, ok := binRights.Load(strings.ToLower(binDir))
	if !ok {
		given := ""
		if dacl, _ := accessList(binDir); dacl != nil {
			given = accessEntries(dacl, func(flags uint8) bool {
				return flags&windows.CONTAINER_INHERIT_ACE != 0 && flags&windows.OBJECT_INHERIT_ACE != 0
			})
		}
		known, _ = binRights.LoadOrStore(strings.ToLower(binDir), given)
	}
	if known == "" {
		return false
	}
	dacl, own := accessList(path)
	return dacl != nil && !own && known == accessEntries(dacl, func(flags uint8) bool { return flags&windows.INHERITED_ACE != 0 })
}

// inheritFolderRights lets Windows work out the inherited rights of path and of
// everything in it again. It keeps to the item: a junction inside is not followed.
func inheritFolderRights(path string) {
	dacl, own := accessList(path)
	if dacl == nil || own {
		return
	}
	_ = windows.SetNamedSecurityInfo(fsx.LongPath(path), windows.SE_FILE_OBJECT,
		windows.DACL_SECURITY_INFORMATION|windows.UNPROTECTED_DACL_SECURITY_INFORMATION, nil, nil, dacl, nil)
}

// accessList reads who may do what with path. own is set for a list that takes
// nothing from the folder above. A link has none here: the calls would go to its
// target.
func accessList(path string) (dacl *windows.ACL, own bool) {
	path = fsx.LongPath(path)
	name, err := windows.UTF16PtrFromString(path)
	if err != nil {
		return nil, false
	}
	if attrs, err := windows.GetFileAttributes(name); err != nil || attrs&windows.FILE_ATTRIBUTE_REPARSE_POINT != 0 {
		return nil, false
	}
	sd, err := windows.GetNamedSecurityInfo(path, windows.SE_FILE_OBJECT, windows.DACL_SECURITY_INFORMATION)
	if err != nil {
		return nil, false
	}
	control, _, err := sd.Control()
	if err != nil {
		return nil, false
	}
	if dacl, _, err = sd.DACL(); err != nil {
		return nil, false
	}
	return dacl, control&windows.SE_DACL_PROTECTED != 0
}

// accessEntries writes down the entries take picks by their flags: kind, rights
// and account of each, without the flags.
func accessEntries(dacl *windows.ACL, take func(flags uint8) bool) string {
	var b []byte
	for i := range uint32(dacl.AceCount) {
		var ace *windows.ACCESS_ALLOWED_ACE
		if err := windows.GetAce(dacl, i, &ace); err != nil {
			return ""
		}
		if !take(ace.Header.AceFlags) {
			continue
		}
		b = append(b, ace.Header.AceType)
		body := unsafe.Slice((*byte)(unsafe.Pointer(ace)), ace.Header.AceSize)[unsafe.Sizeof(ace.Header):]
		b = binary.LittleEndian.AppendUint16(b, uint16(len(body)))
		b = append(b, body...)
	}
	return string(b)
}

// takeFromBin renames an item out of the bin to path and puts its rights right.
func takeFromBin(rec recycleRecord, path string) error {
	if err := fsx.RenameNoReplace(rec.DataPath, path); err != nil {
		return err
	}
	restoreInheritedRights(filepath.Dir(rec.DataPath), path)
	return nil
}
