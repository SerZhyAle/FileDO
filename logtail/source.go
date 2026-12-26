//go:build windows

package logtail

import (
	"errors"
	"io"
	"os"
	"path/filepath"
	"sync"
	"time"
	"unsafe"

	"golang.org/x/sys/windows"

	"filedo/fsx"
)

// source is the followed file. It is kept open, so that nothing written ahead of a
// rotation is lost, and it steps aside when another program needs the file closed:
// Windows refuses a rename over an open file whatever its sharing mode, and an
// exclusive open too. A handle caching oplock on a second handle, the guard, makes
// Windows hold that program and tell us first. The unread rest is then taken into
// memory and the file closed, all without waiting for the reader of the lines.
//
// Where the volume grants no oplock (a network, FAT) the file just stays open.
type source struct {
	path string

	mu     sync.Mutex
	f      *os.File // nil once given up
	id     fsx.FileID
	pos    int64  // everything before it has been read
	rest   []byte // of a file given up: what was in it from restAt
	restAt int64
	guard  *guard
	closed bool
}

// maxRest is the most that is taken into memory. A file with more left to read
// stays open and the other program is refused, as it would be without the guard.
const maxRest = 16 << 20

// watchAgain is the time after which the guard is set again when a write to the file
// has taken it off. It bounds how often a busy writer meets the guard.
const watchAgain = 10 * time.Millisecond

const (
	fsctlRequestOplock = 0x00090240

	oplockLevelRead   = 1
	oplockLevelHandle = 2
	oplockRequest     = 1

	shareAll = windows.FILE_SHARE_READ | windows.FILE_SHARE_WRITE | windows.FILE_SHARE_DELETE
)

type oplockIn struct {
	Version, Length uint16
	Level, Flags    uint32
}

type oplockOut struct {
	Version, Length      uint16
	Original, New, Flags uint32
	AccessMode           uint32
	ShareMode, _         uint16
}

type guard struct {
	h    windows.Handle
	ov   windows.Overlapped
	in   oplockIn
	out  oplockOut
	done chan struct{}
}

var (
	kernel32         = windows.NewLazySystemDLL("kernel32.dll")
	procReOpenFile   = kernel32.NewProc("ReOpenFile")
	procOpenFileByID = kernel32.NewProc("OpenFileById")
)

func newSource(path string, f *os.File) (*source, error) {
	id, err := fsx.FileIDOfOpen(f)
	if err != nil {
		return nil, err
	}
	return &source{path: path, f: f, id: id}, nil
}

// info is the identity of the file and the size it has now, or had when it was given up.
func (s *source) info() (fsx.FileID, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.f == nil {
		return s.id, nil
	}
	return fsx.FileIDOfOpen(s.f)
}

func (s *source) ReadAt(b []byte, at int64) (int, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.f != nil {
		return s.f.ReadAt(b, at)
	}
	if at < s.restAt || at >= s.restAt+int64(len(s.rest)) {
		return 0, io.EOF
	}
	n := copy(b, s.rest[at-s.restAt:])
	if n < len(b) {
		return n, io.EOF
	}
	return n, nil
}

// seen says that everything before pos has been read.
func (s *source) seen(pos int64) {
	s.mu.Lock()
	s.pos = pos
	s.mu.Unlock()
}

// gone reports a file that was given up.
func (s *source) gone() bool {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.f == nil
}

func (s *source) deletePending() bool {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.f != nil && deletePending(s.f)
}

// resume goes on with f, which is the same file opened again.
func (s *source) resume(f *os.File) {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.f, s.rest = f, nil
}

// reopen opens a file given up by its ID, wherever it has been moved to on its
// volume. When it is not there any more, the rest taken from it stays.
func (s *source) reopen() {
	name, err := windows.UTF16PtrFromString(fsx.LongPath(filepath.Dir(s.path)))
	if err != nil {
		return
	}
	hint, err := windows.CreateFile(name, windows.FILE_READ_ATTRIBUTES, shareAll, nil,
		windows.OPEN_EXISTING, windows.FILE_FLAG_BACKUP_SEMANTICS, 0)
	if err != nil {
		return
	}
	defer windows.CloseHandle(hint)
	d := struct {
		Size, Type uint32
		ID         [2]uint64
	}{Size: 24, ID: [2]uint64{s.id.FileIndex}}
	r, _, _ := procOpenFileByID.Call(uintptr(hint), uintptr(unsafe.Pointer(&d)), windows.GENERIC_READ, shareAll, 0, 0)
	if windows.Handle(r) == windows.InvalidHandle {
		return
	}
	f := os.NewFile(r, s.path)
	if id, err := fsx.FileIDOfOpen(f); err != nil || id.VolSerial != s.id.VolSerial || id.FileIndex != s.id.FileIndex {
		f.Close()
		return
	}
	s.resume(f)
}

// watch sets the guard if it is not set.
func (s *source) watch() {
	s.mu.Lock()
	defer s.mu.Unlock()
	if g := s.guard; g != nil {
		if e, err := windows.WaitForSingleObject(g.ov.HEvent, 0); err == nil && e == windows.WAIT_OBJECT_0 {
			s.mu.Unlock() // called on already: it is about to go
			<-g.done
			s.mu.Lock()
		}
	}
	if s.f == nil || s.guard != nil || s.closed {
		return
	}
	r, _, _ := procReOpenFile.Call(s.f.Fd(), windows.FILE_READ_ATTRIBUTES, shareAll, windows.FILE_FLAG_OVERLAPPED)
	if windows.Handle(r) == windows.InvalidHandle {
		return
	}
	event, err := windows.CreateEvent(nil, 1, 0, nil)
	if err != nil {
		windows.CloseHandle(windows.Handle(r))
		return
	}
	g := &guard{h: windows.Handle(r), done: make(chan struct{})}
	g.ov.HEvent = event
	g.in = oplockIn{Version: 1, Length: uint16(unsafe.Sizeof(g.in)), Level: oplockLevelRead | oplockLevelHandle, Flags: oplockRequest}
	var n uint32
	err = windows.DeviceIoControl(g.h, fsctlRequestOplock, (*byte)(unsafe.Pointer(&g.in)), uint32(unsafe.Sizeof(g.in)),
		(*byte)(unsafe.Pointer(&g.out)), uint32(unsafe.Sizeof(g.out)), &n, &g.ov)
	if !errors.Is(err, windows.ERROR_IO_PENDING) { // not granted
		windows.CloseHandle(g.h)
		windows.CloseHandle(event)
		return
	}
	s.guard = g
	go s.stand(g)
}

// stand waits until the guard is called on or taken off. The other program waits
// until the guard is closed.
func (s *source) stand(g *guard) {
	defer close(g.done)
	var n uint32
	err := windows.GetOverlappedResult(g.h, &g.ov, &n, true)
	s.mu.Lock()
	defer s.mu.Unlock()
	switch {
	case err != nil: // taken off by Close
	case g.out.New == oplockLevelRead:
		s.giveUp()
	default:
		time.AfterFunc(watchAgain, s.watch)
	}
	windows.CloseHandle(g.h)
	windows.CloseHandle(g.ov.HEvent)
	s.guard = nil
}

// giveUp takes the unread rest and closes the file.
func (s *source) giveUp() {
	if s.f == nil {
		return
	}
	id, err := fsx.FileIDOfOpen(s.f)
	if err != nil {
		return
	}
	from := s.pos
	if id.Size < from { // truncated since the last look
		from = 0
	}
	if id.Size-from > maxRest {
		return
	}
	rest := make([]byte, id.Size-from)
	if n, err := s.f.ReadAt(rest, from); err != nil && !(errors.Is(err, io.EOF) && n == len(rest)) {
		return
	}
	s.id, s.rest, s.restAt = id, rest, from
	s.f.Close()
	s.f = nil
}

// Close takes the guard off and closes the file.
func (s *source) Close() error {
	s.mu.Lock()
	s.closed = true
	g := s.guard
	if g != nil {
		_ = windows.CancelIoEx(g.h, &g.ov)
	}
	s.mu.Unlock()
	if g != nil {
		<-g.done
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	s.rest = nil
	if s.f == nil {
		return nil
	}
	err := s.f.Close()
	s.f = nil
	return err
}
