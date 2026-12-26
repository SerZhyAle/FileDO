package fsx

import (
	"errors"
	"os"
	"strings"
	"sync"
	"unsafe"

	"golang.org/x/sys/windows"
)

// A file that is written over keeps its access rights and its creation time in
// Windows, whatever program copies: CopyFileEx, robocopy (the rights) and
// Explorer all do so. Here the new file is written beside the old one, and the
// old one usually goes to the Recycle Bin before the new one gets its name. So
// the new file takes both over at the last moment the old one is in its place
// (FILEDO-1402): BeforeDisplaced is called for each file on its way to the bin,
// and a commit that replaces does it itself.

var (
	livePartialsMu sync.Mutex
	livePartials   = map[string]*PartialFile{}
)

func livePartialKey(final string) string { return strings.ToLower(LongPath(final)) }

// newPartial notes an open partial under the name it will get.
func newPartial(f *os.File, final, partial string) *PartialFile {
	p := &PartialFile{File: f, final: final, partial: partial, key: livePartialKey(final)}
	livePartialsMu.Lock()
	livePartials[p.key] = p
	livePartialsMu.Unlock()
	return p
}

func (p *PartialFile) finish() {
	p.done = true
	livePartialsMu.Lock()
	if livePartials[p.key] == p {
		delete(livePartials, p.key)
	}
	livePartialsMu.Unlock()
}

// BeforeDisplaced tells that the file path is about to leave its place. When a
// partial of this process waits for that name, it takes over what a file keeps
// when it is written over. After an error the file must stay: its replacement
// could be open to more people than it was.
func BeforeDisplaced(path string) error {
	livePartialsMu.Lock()
	none := len(livePartials) == 0
	livePartialsMu.Unlock()
	if none {
		return nil
	}
	livePartialsMu.Lock()
	p := livePartials[livePartialKey(path)]
	livePartialsMu.Unlock()
	if p == nil {
		return nil
	}
	return KeepWhenReplaced(path, p.partial)
}

// AfterLost tells that the file path was destroyed on its way to the bin. A
// partial that waits for the name gets it when its command gives up, instead of
// being removed: it is the only version left. waits says whether there is one.
func AfterLost(path string) (waits bool) {
	livePartialsMu.Lock()
	defer livePartialsMu.Unlock()
	p := livePartials[livePartialKey(path)]
	if p != nil {
		p.lastCopy = true
	}
	return p != nil
}

// KeepWhenReplaced gives the file to, which is about to take the place of old,
// the access rights and the creation time of old. An old that is no file has
// nothing to hand over.
func KeepWhenReplaced(old, to string) error {
	name, err := windows.UTF16PtrFromString(LongPath(old))
	if err != nil {
		return err
	}
	var info windows.Win32FileAttributeData
	if err := windows.GetFileAttributesEx(name, windows.GetFileExInfoStandard, (*byte)(unsafe.Pointer(&info))); err != nil {
		if errors.Is(err, os.ErrNotExist) {
			return nil
		}
		return &os.PathError{Op: "read attributes", Path: old, Err: err}
	}
	if info.FileAttributes&(windows.FILE_ATTRIBUTE_DIRECTORY|windows.FILE_ATTRIBUTE_REPARSE_POINT) != 0 {
		return nil
	}
	if err := copyRights(old, to); err != nil {
		return err
	}
	if name, err = windows.UTF16PtrFromString(LongPath(to)); err != nil {
		return err
	}
	h, err := windows.CreateFile(name, windows.FILE_WRITE_ATTRIBUTES,
		windows.FILE_SHARE_READ|windows.FILE_SHARE_WRITE|windows.FILE_SHARE_DELETE, nil, windows.OPEN_EXISTING, windows.FILE_FLAG_OPEN_REPARSE_POINT, 0)
	if err == nil { // a date is no reason to refuse a copy
		_ = windows.SetFileTime(h, &info.CreationTime, nil, nil)
		_ = windows.CloseHandle(h)
	}
	return nil
}

// onShare says a path is on another computer. There the server decides about
// access rights, and many refuse to have them read or set.
func onShare(path string) bool {
	path = LongPath(path)
	if rest, ok := strings.CutPrefix(path, `\\?\`); ok {
		if strings.HasPrefix(strings.ToUpper(rest), `UNC\`) {
			return true
		}
		path = rest
	}
	if strings.HasPrefix(path, `\\`) {
		return true
	}
	if len(path) < 3 || path[1] != ':' {
		return false
	}
	root, err := windows.UTF16PtrFromString(path[:2] + `\`)
	return err == nil && windows.GetDriveType(root) == windows.DRIVE_REMOTE
}
