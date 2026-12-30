//go:build windows

package supervise

import (
	"errors"
	"fmt"
	"io"
	"io/fs"
	"os"
	"strings"
	"unicode/utf8"

	"golang.org/x/sys/windows"
)

// MaxOutputChunkBytes is the hard upper bound for one cursor output chunk (64 KiB).
const MaxOutputChunkBytes = 64 * 1024

var (
	// ErrInvalidStream marks a stream selector other than "", "stdout", or "stderr".
	ErrInvalidStream = errors.New("invalid output stream")
	// ErrInvalidOffset marks a negative byte offset.
	ErrInvalidOffset = errors.New("invalid output offset")
)

// OutputChunk is one bounded, UTF-8-safe slice of a run's stdout or stderr log.
type OutputChunk struct {
	Stream     string `json:"stream"`
	Chunk      string `json:"chunk"`
	Offset     int64  `json:"offset"`
	NextOffset int64  `json:"nextOffset"`
	SizeBytes  int64  `json:"sizeBytes"`
	EOF        bool   `json:"eof"`
	HasMore    bool   `json:"hasMore"`
	Running    bool   `json:"running"`
	Truncated  bool   `json:"truncated"`
}

func normalizeStream(stream string) (string, error) {
	switch strings.ToLower(strings.TrimSpace(stream)) {
	case "", "stdout":
		return "stdout", nil
	case "stderr":
		return "stderr", nil
	default:
		return "", fmt.Errorf("%w %q", ErrInvalidStream, stream)
	}
}

// ReadOutputChunk reads up to maxBytes (clamped to MaxOutputChunkBytes) from a recorded run's stdout or stderr
// log starting at byte offset. Files are opened with full Windows sharing so active writers are never blocked.
func ReadOutputChunk(id int, stream string, offset int64, maxBytes int) (OutputChunk, error) {
	norm, err := normalizeStream(stream)
	if err != nil {
		return OutputChunk{}, err
	}
	if offset < 0 {
		return OutputChunk{}, fmt.Errorf("%w %d", ErrInvalidOffset, offset)
	}
	if maxBytes <= 0 || maxBytes > MaxOutputChunkBytes {
		maxBytes = MaxOutputChunkBytes
	}
	rec, err := LoadRun(id)
	if err != nil {
		return OutputChunk{}, err
	}
	running := rec.Status == StatusRunning
	truncated := rec.Result != nil && rec.Result.LogTruncated
	path := rec.Config.LogPath
	if norm == "stderr" {
		path = rec.Config.ErrLogPath
	}
	if path == "" {
		return OutputChunk{
			Stream:     norm,
			Offset:     offset,
			NextOffset: offset,
			SizeBytes:  0,
			EOF:        !running,
			HasMore:    false,
			Running:    running,
			Truncated:  false,
		}, nil
	}
	return ReadLogChunk(path, norm, offset, maxBytes, running, truncated)
}

// ReadLogChunk reads up to maxBytes (clamped to MaxOutputChunkBytes) from path starting at byte offset using
// Windows shared read access (FILE_SHARE_READ | FILE_SHARE_WRITE | FILE_SHARE_DELETE).
func ReadLogChunk(path, stream string, offset int64, maxBytes int, running, logTruncated bool) (OutputChunk, error) {
	norm, err := normalizeStream(stream)
	if err != nil {
		return OutputChunk{}, err
	}
	if offset < 0 {
		return OutputChunk{}, fmt.Errorf("%w %d", ErrInvalidOffset, offset)
	}
	if maxBytes <= 0 || maxBytes > MaxOutputChunkBytes {
		maxBytes = MaxOutputChunkBytes
	}

	empty := func(size int64) OutputChunk {
		return OutputChunk{
			Stream:     norm,
			Offset:     offset,
			NextOffset: offset,
			SizeBytes:  size,
			EOF:        !running,
			HasMore:    false,
			Running:    running,
			Truncated:  logTruncated,
		}
	}

	f, err := openSharedRead(path)
	if err != nil {
		if errors.Is(err, fs.ErrNotExist) {
			return empty(0), nil
		}
		return OutputChunk{}, err
	}
	defer f.Close()

	info, err := f.Stat()
	if err != nil {
		return OutputChunk{}, err
	}
	sizeBytes := info.Size()
	if offset >= sizeBytes {
		return empty(sizeBytes), nil
	}

	if _, err := f.Seek(offset, io.SeekStart); err != nil {
		return OutputChunk{}, err
	}

	toRead := min(int64(maxBytes), sizeBytes-offset)
	buf := make([]byte, int(toRead))
	total := 0
	for total < len(buf) {
		n, rerr := f.Read(buf[total:])
		total += n
		if rerr != nil {
			if errors.Is(rerr, io.EOF) {
				break
			}
			return OutputChunk{}, rerr
		}
	}
	data := buf[:total]

	if postInfo, serr := f.Stat(); serr == nil {
		sizeBytes = max(sizeBytes, postInfo.Size())
	}
	sizeBytes = max(sizeBytes, offset+int64(total))

	if offset+int64(total) < sizeBytes || running {
		trimmed := trimIncompleteUTF8Tail(data)
		if len(trimmed) > 0 || (running && offset+int64(total) >= sizeBytes) {
			data = trimmed
		}
	}

	nextOffset := offset + int64(len(data))
	chunk := string(data)
	if !utf8.Valid(data) {
		chunk = strings.ToValidUTF8(chunk, "\uFFFD")
	}
	hasMore := nextOffset < sizeBytes
	eof := !running && !hasMore
	return OutputChunk{
		Stream:     norm,
		Chunk:      chunk,
		Offset:     offset,
		NextOffset: nextOffset,
		SizeBytes:  sizeBytes,
		EOF:        eof,
		HasMore:    hasMore,
		Running:    running,
		Truncated:  logTruncated,
	}, nil
}

// openSharedRead opens an existing file for reading with FILE_SHARE_READ | FILE_SHARE_WRITE | FILE_SHARE_DELETE
// so readers never block active writers or deletion of finished logs.
func openSharedRead(path string) (*os.File, error) {
	ptr, err := windows.UTF16PtrFromString(path)
	if err != nil {
		return nil, &os.PathError{Op: "open", Path: path, Err: err}
	}
	const share = windows.FILE_SHARE_READ | windows.FILE_SHARE_WRITE | windows.FILE_SHARE_DELETE
	h, err := windows.CreateFile(ptr, windows.GENERIC_READ, share, nil, windows.OPEN_EXISTING, windows.FILE_ATTRIBUTE_NORMAL, 0)
	if err != nil {
		if errors.Is(err, windows.ERROR_FILE_NOT_FOUND) || errors.Is(err, windows.ERROR_PATH_NOT_FOUND) {
			return nil, &os.PathError{Op: "open", Path: path, Err: fs.ErrNotExist}
		}
		return nil, &os.PathError{Op: "open", Path: path, Err: err}
	}
	return os.NewFile(uintptr(h), path), nil
}

// trimIncompleteUTF8Tail drops a trailing partial multi-byte UTF-8 rune so cursor reads continue on a rune boundary.
// Already-invalid byte sequences are left intact so the cursor never stalls.
func trimIncompleteUTF8Tail(b []byte) []byte {
	n := len(b)
	if n == 0 {
		return b
	}
	cont := 0
	for i := n - 1; i >= 0 && cont < 3; i-- {
		c := b[i]
		if c < 0x80 {
			return b
		}
		if c&0xC0 == 0x80 {
			cont++
			continue
		}
		var want int
		switch {
		case c >= 0xC2 && c <= 0xDF:
			want = 2
		case c >= 0xE0 && c <= 0xEF:
			want = 3
		case c >= 0xF0 && c <= 0xF4:
			want = 4
		default:
			return b
		}
		if n-i < want {
			return b[:i]
		}
		return b
	}
	// If the last byte itself is a standalone valid multi-byte starter with 0 continuation bytes,
	// the loop above already returned b[:i] when cont == 0. Reached here means 3 continuation bytes
	// preceded by no lead byte within 3 bytes (either invalid or a 4-byte lead at n-4).
	if cont == 3 && n >= 4 {
		lead := b[n-4]
		if lead >= 0xF0 && lead <= 0xF4 {
			return b
		}
	}
	return b
}
