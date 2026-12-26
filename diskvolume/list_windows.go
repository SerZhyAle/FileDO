package diskvolume

import (
	"encoding/binary"
	"fmt"
	"unsafe"

	"filedo/diskindex"
	"filedo/inspectrule"

	"golang.org/x/sys/windows"
)

const (
	classIDExtdDirInfo    = 19
	classIDExtdDirRestart = 20
	dirBufferSize         = 64 << 10

	// Fixed part of FILE_ID_EXTD_DIR_INFO; the name follows.
	dirRecordHeader = 88
)

// Listing is the content of one folder.
type Listing struct {
	Entries []diskindex.Entry
	// Security is the number of the folder's security descriptor in the table
	// given to the call.
	Security uint32
	// ModTime is the folder's own modification time in Unix nanoseconds.
	ModTime int64
}

// List returns the content of the folder with the given ID on the volume root
// ("C:\"). The descriptor of the folder is added to table.
func List(root string, dir diskindex.ID, table *Table) (Listing, error) {
	hint, err := openRoot(root)
	if err != nil {
		return Listing{}, err
	}
	defer windows.CloseHandle(hint)
	return list(hint, dir, table, newDirBuffer())
}

// newDirBuffer returns a listing buffer aligned to 8 bytes.
func newDirBuffer() []byte {
	b := make([]uint64, dirBufferSize/8)
	return unsafe.Slice((*byte)(unsafe.Pointer(&b[0])), dirBufferSize)
}

func list(hint windows.Handle, dir diskindex.ID, table *Table, buf []byte) (Listing, error) {
	var l Listing
	h, err := openByID(hint, dir, windows.FILE_LIST_DIRECTORY|windows.READ_CONTROL)
	if err != nil {
		return l, fmt.Errorf("diskvolume: open folder %x: %w", dir, err)
	}
	defer windows.CloseHandle(h)

	var info windows.ByHandleFileInformation
	if err := windows.GetFileInformationByHandle(h, &info); err != nil {
		return l, fmt.Errorf("diskvolume: folder %x: %w", dir, err)
	}
	if info.FileAttributes&windows.FILE_ATTRIBUTE_DIRECTORY == 0 {
		return l, fmt.Errorf("diskvolume: %x is not a folder: %w", dir, windows.ERROR_DIRECTORY)
	}
	l.ModTime = info.LastWriteTime.Nanoseconds()

	// The descriptor before the content: a change of rights during the listing
	// is a journal record and refreshes both.
	sd, err := windows.GetSecurityInfo(h, windows.SE_FILE_OBJECT,
		windows.OWNER_SECURITY_INFORMATION|windows.GROUP_SECURITY_INFORMATION|windows.DACL_SECURITY_INFORMATION)
	if err != nil {
		return l, fmt.Errorf("diskvolume: descriptor of folder %x: %w", dir, err)
	}
	l.Security = table.Add(unsafe.Slice((*byte)(unsafe.Pointer(sd)), sd.Length()))

	class := uint32(classIDExtdDirRestart)
	for {
		err := windows.GetFileInformationByHandleEx(h, class, &buf[0], uint32(len(buf)))
		if err == windows.ERROR_NO_MORE_FILES {
			dropStaleReparse(l.Entries, func(id diskindex.ID) (uint32, bool) { return ownAttributes(hint, id) })
			return l, nil
		}
		if err != nil {
			return l, fmt.Errorf("diskvolume: list folder %x: %w", dir, err)
		}
		class = classIDExtdDirInfo
		l.Entries = appendEntries(l.Entries, buf)
	}
}

// dropStaleReparse corrects the entries a listing calls a reparse point while
// the item itself says it is none. The items of a container's base layer
// (Windows Sandbox) are known by their tag and never opened; own is asked about
// any other entry that would not be counted by its listing.
func dropStaleReparse(entries []diskindex.Entry, own func(diskindex.ID) (attributes uint32, ok bool)) {
	for i := range entries {
		e := &entries[i]
		if e.Attributes&windows.FILE_ATTRIBUTE_REPARSE_POINT == 0 || inspectrule.DataReparseTag(e.ReparseTag) {
			continue
		}
		if inspectrule.ContainerLayerTag(e.ReparseTag) {
			e.Attributes &^= windows.FILE_ATTRIBUTE_REPARSE_POINT
			e.ReparseTag = 0
			continue
		}
		if attributes, ok := own(e.ID); ok && attributes&windows.FILE_ATTRIBUTE_REPARSE_POINT == 0 {
			e.Attributes &^= windows.FILE_ATTRIBUTE_REPARSE_POINT
			e.ReparseTag = 0
		}
	}
}

// ownAttributes reads the attributes of the item itself.
func ownAttributes(hint windows.Handle, id diskindex.ID) (uint32, bool) {
	h, err := openByID(hint, id, windows.FILE_READ_ATTRIBUTES)
	if err != nil {
		return 0, false
	}
	defer windows.CloseHandle(h)
	var info windows.ByHandleFileInformation
	if windows.GetFileInformationByHandle(h, &info) != nil {
		return 0, false
	}
	return info.FileAttributes, true
}

// appendEntries reads the chain of FILE_ID_EXTD_DIR_INFO records of one buffer.
func appendEntries(out []diskindex.Entry, b []byte) []diskindex.Entry {
	le := binary.LittleEndian
	for off := 0; off+dirRecordHeader <= len(b); {
		r := b[off:]
		nameLen := int(le.Uint32(r[60:]))
		if nameLen < 0 || nameLen > len(r)-dirRecordHeader {
			break
		}
		name := unsafe.Slice((*uint16)(unsafe.Pointer(&r[dirRecordHeader])), nameLen/2)
		dot := len(name) == 1 && name[0] == '.'
		dotDot := len(name) == 2 && name[0] == '.' && name[1] == '.'
		if !dot && !dotDot {
			written := le.Uint64(r[24:])
			ft := windows.Filetime{LowDateTime: uint32(written), HighDateTime: uint32(written >> 32)}
			e := diskindex.Entry{
				Name:       windows.UTF16ToString(name), // as os does, lone surrogates kept
				Attributes: le.Uint32(r[56:]),
				Size:       int64(le.Uint64(r[40:])),
				ModTime:    ft.Nanoseconds(),
			}
			if e.Attributes&windows.FILE_ATTRIBUTE_REPARSE_POINT != 0 {
				e.ReparseTag = le.Uint32(r[68:])
			}
			copy(e.ID[:], r[72:88])
			out = append(out, e)
		}
		next := int(le.Uint32(r))
		if next == 0 {
			break
		}
		off += next
	}
	return out
}
