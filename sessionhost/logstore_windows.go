//go:build windows

package sessionhost

import (
	"errors"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"sync"

	"golang.org/x/sys/windows"

	"filedo/fsx"
	"filedo/statedir"
)

const (
	sessionsDirName = "sessions"
	logFileExt      = ".log"
	defaultMaxBytes = 64 * 1024
	shareAll        = windows.FILE_SHARE_READ | windows.FILE_SHARE_WRITE | windows.FILE_SHARE_DELETE
)

// SessionsDir returns <stateDir>/sessions, creating it on first use.
func SessionsDir() (string, error) {
	root, err := statedir.Dir()
	if err != nil {
		return "", err
	}
	dir := filepath.Join(root, sessionsDirName)
	if err := os.MkdirAll(dir, 0o700); err != nil {
		return "", err
	}
	return filepath.Abs(dir)
}

// LogPath returns <stateDir>/sessions/<sessionID>.log after validating sessionID.
func LogPath(sessionID string) (string, error) {
	dir, err := SessionsDir()
	if err != nil {
		return "", err
	}
	return LogPathInDir(dir, sessionID)
}

// LogPathInDir returns <sessionsDir>/<sessionID>.log after validating sessionID.
func LogPathInDir(sessionsDir, sessionID string) (string, error) {
	if err := ValidateSessionID(sessionID); err != nil {
		return "", err
	}
	return filepath.Join(sessionsDir, sessionID+logFileExt), nil
}

// LogWriter appends output bytes to a session log opened with shared read,
// write, and delete access so multiple readers can follow it live.
type LogWriter struct {
	mu     sync.Mutex
	path   string
	f      *os.File
	size   int64
	closed bool
}

// OpenSessionLogWriter opens <stateDir>/sessions/<sessionID>.log for append.
func OpenSessionLogWriter(sessionID string) (*LogWriter, error) {
	p, err := LogPath(sessionID)
	if err != nil {
		return nil, err
	}
	return OpenLogWriter(p)
}

// OpenLogWriter opens path for append-only writing with shared access
// (FILE_SHARE_READ | FILE_SHARE_WRITE | FILE_SHARE_DELETE).
func OpenLogWriter(path string) (*LogWriter, error) {
	abs, err := filepath.Abs(path)
	if err != nil {
		return nil, err
	}
	if err := os.MkdirAll(filepath.Dir(abs), 0o700); err != nil {
		return nil, err
	}
	ptr, err := windows.UTF16PtrFromString(fsx.LongPath(abs))
	if err != nil {
		return nil, err
	}
	access := uint32(windows.FILE_APPEND_DATA | windows.FILE_READ_ATTRIBUTES | windows.SYNCHRONIZE)
	h, err := windows.CreateFile(
		ptr,
		access,
		shareAll,
		nil,
		windows.OPEN_ALWAYS,
		windows.FILE_ATTRIBUTE_NORMAL,
		0,
	)
	if err != nil {
		return nil, &os.PathError{Op: "open", Path: abs, Err: err}
	}
	f := os.NewFile(uintptr(h), abs)
	var size int64
	if fi, serr := f.Stat(); serr == nil {
		size = fi.Size()
	}
	return &LogWriter{
		path: abs,
		f:    f,
		size: size,
	}, nil
}

// Write appends p to the log file.
func (w *LogWriter) Write(p []byte) (int, error) {
	w.mu.Lock()
	defer w.mu.Unlock()
	if w.closed || w.f == nil {
		return 0, os.ErrClosed
	}
	n, err := w.f.Write(p)
	w.size += int64(n)
	return n, err
}

// WriteString appends s to the log file.
func (w *LogWriter) WriteString(s string) (int, error) {
	return w.Write([]byte(s))
}

// Sync flushes buffered log data to the underlying file.
func (w *LogWriter) Sync() error {
	w.mu.Lock()
	defer w.mu.Unlock()
	if w.closed || w.f == nil {
		return os.ErrClosed
	}
	return w.f.Sync()
}

// Size returns the tracked byte length written so far.
func (w *LogWriter) Size() int64 {
	w.mu.Lock()
	defer w.mu.Unlock()
	return w.size
}

// Path returns the absolute log file path.
func (w *LogWriter) Path() string {
	return w.path
}

// Close closes the writer handle. Calling Close more than once is safe.
func (w *LogWriter) Close() error {
	w.mu.Lock()
	defer w.mu.Unlock()
	if w.closed {
		return nil
	}
	w.closed = true
	if w.f == nil {
		return nil
	}
	err := w.f.Close()
	w.f = nil
	return err
}

// LogChunk holds bytes read from a session log starting at Offset.
type LogChunk struct {
	Data       []byte
	Offset     int64
	NextOffset int64
	TotalSize  int64
	EOF        bool
}

// LogReader reads a session log from arbitrary byte offsets with shared access
// so multiple readers can run simultaneously during live writes and after close.
type LogReader struct {
	mu     sync.Mutex
	path   string
	f      *os.File
	closed bool
}

// OpenSessionLogReader opens <stateDir>/sessions/<sessionID>.log for shared reading.
func OpenSessionLogReader(sessionID string) (*LogReader, error) {
	p, err := LogPath(sessionID)
	if err != nil {
		return nil, err
	}
	return OpenLogReader(p)
}

// OpenLogReader opens path for reading with shared access
// (FILE_SHARE_READ | FILE_SHARE_WRITE | FILE_SHARE_DELETE).
func OpenLogReader(path string) (*LogReader, error) {
	abs, err := filepath.Abs(path)
	if err != nil {
		return nil, err
	}
	ptr, err := windows.UTF16PtrFromString(fsx.LongPath(abs))
	if err != nil {
		return nil, err
	}
	h, err := windows.CreateFile(
		ptr,
		windows.GENERIC_READ,
		shareAll,
		nil,
		windows.OPEN_EXISTING,
		windows.FILE_ATTRIBUTE_NORMAL,
		0,
	)
	if err != nil {
		return nil, &os.PathError{Op: "open", Path: abs, Err: err}
	}
	return &LogReader{
		path: abs,
		f:    os.NewFile(uintptr(h), abs),
	}, nil
}

// ReadAtOffset reads up to maxBytes starting at offset. When maxBytes <= 0,
// defaultMaxBytes is used.
func (r *LogReader) ReadAtOffset(offset int64, maxBytes int) (LogChunk, error) {
	if offset < 0 {
		return LogChunk{}, fmt.Errorf("negative offset %d", offset)
	}
	if maxBytes <= 0 {
		maxBytes = defaultMaxBytes
	}

	r.mu.Lock()
	defer r.mu.Unlock()
	if r.closed || r.f == nil {
		return LogChunk{}, os.ErrClosed
	}

	fi, err := r.f.Stat()
	if err != nil {
		return LogChunk{}, err
	}
	total := fi.Size()
	if offset >= total {
		return LogChunk{
			Offset:     offset,
			NextOffset: offset,
			TotalSize:  total,
			EOF:        true,
		}, nil
	}

	remaining := total - offset
	toRead := int64(maxBytes)
	if remaining < toRead {
		toRead = remaining
	}
	buf := make([]byte, toRead)
	n, rerr := r.f.ReadAt(buf, offset)
	if rerr != nil && !errors.Is(rerr, io.EOF) {
		return LogChunk{}, rerr
	}
	next := offset + int64(n)
	return LogChunk{
		Data:       buf[:n],
		Offset:     offset,
		NextOffset: next,
		TotalSize:  total,
		EOF:        next >= total,
	}, nil
}

// Size returns the current file size on disk.
func (r *LogReader) Size() (int64, error) {
	r.mu.Lock()
	defer r.mu.Unlock()
	if r.closed || r.f == nil {
		return 0, os.ErrClosed
	}
	fi, err := r.f.Stat()
	if err != nil {
		return 0, err
	}
	return fi.Size(), nil
}

// Path returns the absolute log file path.
func (r *LogReader) Path() string {
	return r.path
}

// Close closes the reader handle. Calling Close more than once is safe.
func (r *LogReader) Close() error {
	r.mu.Lock()
	defer r.mu.Unlock()
	if r.closed {
		return nil
	}
	r.closed = true
	if r.f == nil {
		return nil
	}
	err := r.f.Close()
	r.f = nil
	return err
}

// ReadLogChunk opens path with shared access, reads one chunk from offset, and closes it.
func ReadLogChunk(path string, offset int64, maxBytes int) (LogChunk, error) {
	r, err := OpenLogReader(path)
	if err != nil {
		return LogChunk{}, err
	}
	defer r.Close()
	return r.ReadAtOffset(offset, maxBytes)
}
