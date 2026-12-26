//go:build windows

package fileholders

import (
	"path/filepath"
	"unsafe"

	"golang.org/x/sys/windows"

	"filedo/procinfo"
)

// fileProcessIdsUsingFileInformation asks a file which processes have it open.
const fileProcessIdsUsingFileInformation = 47

// FindOpen names the programs that have the file open, without opening its
// content. Restart Manager does open it, so while a holder keeps an oplock its
// question waits as long as the operation it was to explain (FILEDO-1372). The
// open here asks for attributes only, which breaks no oplock. It gives nil when
// the file cannot be asked; the calling process is left out.
func FindOpen(path string) []Holder {
	name, err := windows.UTF16PtrFromString(path)
	if err != nil {
		return nil
	}
	h, err := windows.CreateFile(name, windows.FILE_READ_ATTRIBUTES,
		windows.FILE_SHARE_READ|windows.FILE_SHARE_WRITE|windows.FILE_SHARE_DELETE,
		nil, windows.OPEN_EXISTING, windows.FILE_FLAG_BACKUP_SEMANTICS, 0)
	if err != nil {
		return nil
	}
	defer windows.CloseHandle(h)

	// A count, then the process ids, each in a slot of the size of a pointer.
	ids := make([]uintptr, 256)
	var status windows.IO_STATUS_BLOCK
	r, _, _ := procNtQueryInformationFile.Call(uintptr(h), uintptr(unsafe.Pointer(&status)),
		uintptr(unsafe.Pointer(&ids[0])), uintptr(len(ids))*unsafe.Sizeof(ids[0]),
		fileProcessIdsUsingFileInformation)
	if r != 0 {
		return nil
	}
	count := min(int(*(*uint32)(unsafe.Pointer(&ids[0]))), len(ids)-1)

	self := windows.GetCurrentProcessId()
	var out []Holder
	for _, id := range ids[1 : 1+count] {
		pid := uint32(id)
		if pid == 0 || pid == self {
			continue
		}
		holder := Holder{PID: pid, Name: "unknown", Session: procinfo.SessionID(pid)}
		if p, err := procinfo.Open(pid); err == nil {
			if holder.Path = p.Path(); holder.Path != "" {
				holder.Name = filepath.Base(holder.Path)
			}
			p.Close()
		}
		out = append(out, holder)
	}
	return out
}

var procNtQueryInformationFile = windows.NewLazySystemDLL("ntdll.dll").NewProc("NtQueryInformationFile")
