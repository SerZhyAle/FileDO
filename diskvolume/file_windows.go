package diskvolume

import (
	"fmt"
	"path/filepath"
	"slices"
	"strings"
	"sync"
	"unsafe"

	"filedo/diskindex"

	"golang.org/x/sys/windows"
)

var (
	modKernel32       = windows.NewLazySystemDLL("kernel32.dll")
	procFindFirstName = modKernel32.NewProc("FindFirstFileNameW")
	procFindNextName  = modKernel32.NewProc("FindNextFileNameW")
)

const (
	volumeNameNone = 0x4 // GetFinalPathNameByHandle: the path from the volume root
	longPath       = 32 << 10
)

var pathBufPool = sync.Pool{
	New: func() any {
		b := make([]uint16, longPath)
		return &b
	},
}

// FileReader reads files by ID while reusing a single volume root handle.
// Its methods are safe for concurrent use until Close is called.
type FileReader struct {
	hint   windows.Handle
	volume string
}

// OpenFileReader opens the volume root handle for batched File calls.
func OpenFileReader(root string) (*FileReader, error) {
	hint, err := openRoot(root)
	if err != nil {
		return nil, err
	}
	return &FileReader{hint: hint, volume: strings.TrimSuffix(root, `\`)}, nil
}

// File reads the file with the given ID using the reader's volume handle.
func (r *FileReader) File(id diskindex.ID) (FileInfo, error) {
	return fileWithHint(r.hint, r.volume, id)
}

// Close releases the volume root handle.
func (r *FileReader) Close() error {
	if r.hint == 0 || r.hint == windows.InvalidHandle {
		return nil
	}
	err := windows.CloseHandle(r.hint)
	r.hint = windows.InvalidHandle
	return err
}

// FileInfo is what a file's own record says, which a folder listing may not:
// the listing holds a stale size for an open file and for the other names of a
// hard link.
type FileInfo struct {
	Size       int64
	ModTime    int64 // Unix nanoseconds
	Attributes uint32
	Links      uint32
	// Parents are the folders that hold a name of the file, each once.
	Parents []diskindex.ID
}

// File reads the file with the given ID on the volume root ("C:\").
func File(root string, id diskindex.ID) (FileInfo, error) {
	hint, err := openRoot(root)
	if err != nil {
		return FileInfo{}, err
	}
	defer windows.CloseHandle(hint)
	return fileWithHint(hint, strings.TrimSuffix(root, `\`), id)
}

// Stat is File without Parents: finding them takes most of the time of File.
func (r *FileReader) Stat(id diskindex.ID) (FileInfo, error) {
	h, f, err := openInfo(r.hint, id)
	if err == nil {
		windows.CloseHandle(h)
	}
	return f, err
}

// openInfo opens a file by its ID and reads its own record.
func openInfo(hint windows.Handle, id diskindex.ID) (windows.Handle, FileInfo, error) {
	h, err := openByID(hint, id, windows.FILE_READ_ATTRIBUTES)
	if err != nil {
		return h, FileInfo{}, fmt.Errorf("diskvolume: open file %x: %w", id, err)
	}
	var info windows.ByHandleFileInformation
	if err := windows.GetFileInformationByHandle(h, &info); err != nil {
		windows.CloseHandle(h)
		return h, FileInfo{}, fmt.Errorf("diskvolume: file %x: %w", id, err)
	}
	return h, FileInfo{
		Size:       int64(info.FileSizeHigh)<<32 | int64(info.FileSizeLow),
		ModTime:    info.LastWriteTime.Nanoseconds(),
		Attributes: info.FileAttributes,
		Links:      info.NumberOfLinks,
	}, nil
}

func fileWithHint(hint windows.Handle, volume string, id diskindex.ID) (FileInfo, error) {
	h, f, err := openInfo(hint, id)
	if err != nil {
		return f, err
	}
	defer windows.CloseHandle(h)

	bp := pathBufPool.Get().(*[]uint16)
	name := *bp
	n, err := windows.GetFinalPathNameByHandle(h, &name[0], uint32(len(name)), volumeNameNone)
	if err != nil || n >= uint32(len(name)) {
		pathBufPool.Put(bp)
		return f, fmt.Errorf("diskvolume: path of file %x: %v", id, err)
	}
	paths := []string{windows.UTF16ToString(name[:n])}
	pathBufPool.Put(bp)
	if f.Links > 1 {
		if paths, err = linkNames(volume + paths[0]); err != nil {
			return f, fmt.Errorf("diskvolume: links of file %x: %w", id, err)
		}
	}
	for _, p := range paths {
		parent, err := FolderID(volume + filepath.Dir(p))
		if err != nil {
			return f, err
		}
		if !slices.Contains(f.Parents, parent) {
			f.Parents = append(f.Parents, parent)
		}
	}
	return f, nil
}

// linkNames returns every name of a file as a path from the volume root.
func linkNames(path string) ([]string, error) {
	p, err := windows.UTF16PtrFromString(path)
	if err != nil {
		return nil, err
	}
	bp := pathBufPool.Get().(*[]uint16)
	defer pathBufPool.Put(bp)
	buf := *bp
	n := uint32(len(buf))
	r, _, err := procFindFirstName.Call(uintptr(unsafe.Pointer(p)), 0, uintptr(unsafe.Pointer(&n)), uintptr(unsafe.Pointer(&buf[0])))
	h := windows.Handle(r)
	if h == windows.InvalidHandle {
		return nil, err
	}
	defer windows.FindClose(h)
	var out []string
	for {
		end := min(int(n), len(buf))
		out = append(out, windows.UTF16ToString(buf[:end]))
		n = uint32(len(buf))
		ok, _, err := procFindNextName.Call(uintptr(h), uintptr(unsafe.Pointer(&n)), uintptr(unsafe.Pointer(&buf[0])))
		if ok == 0 {
			if err == windows.ERROR_HANDLE_EOF {
				return out, nil
			}
			return nil, err
		}
	}
}
