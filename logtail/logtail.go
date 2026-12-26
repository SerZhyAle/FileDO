//go:build windows

// Package logtail follows a growing text log and hands over each complete new
// line, through rotation and truncation, without ever blocking the writer
// (FILEDO-1252, design of FILEDO-0962 section 4).
//
// The log is opened with read, write and delete sharing, so it can be written,
// renamed and deleted while it is followed. When another program has to have it
// closed, to rename a file over it or to open it alone, it is let go (source.go).
// It is polled by size: change
// notifications alone miss buffered writers.
//
// A file truncated and refilled past the old position between two looks is told
// apart by its first line.
//
// Limits: such a file with the same first line is not noticed, a log rotated twice between two looks loses the
// file in the middle, and a line already half written when following starts at
// the end is reported from that point on.
package logtail

import (
	"bytes"
	"context"
	"encoding/binary"
	"errors"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"regexp"
	"strings"
	"time"
	"unicode/utf16"
	"unicode/utf8"
	"unsafe"

	"golang.org/x/sys/windows"

	"filedo/dirwatch"
	"filedo/fsx"
)

const (
	// MaxLine is the longest line handed over, in bytes of the file.
	MaxLine = 64 * 1024

	// DefaultPollInterval is the time between two looks at a local log.
	DefaultPollInterval = 200 * time.Millisecond
	// NetworkPollInterval is the same for a log on a network.
	NetworkPollInterval = time.Second

	chunkSize = 64 * 1024

	// headSize is how much of the first line of the log is remembered. It is the
	// first line and not the last bytes read, because some writers put new lines
	// over the closing tag of the file.
	headSize = 256
)

// Options say what to follow and which lines to hand over.
type Options struct {
	Path      string
	FromStart bool // hand over the lines already in the file too
	// A line is handed over when it holds any of Contains or matches any of
	// Patterns. With neither, every line is handed over.
	Contains []string
	Patterns []string      // Go regexp syntax
	Poll     time.Duration // 0 picks by where the file is
}

// Line is one line of the log without its line end.
type Line struct {
	Text      string
	Truncated bool // the line was longer than MaxLine and is cut
}

type encoding int

const (
	encUnknown encoding = iota // not enough bytes yet to see a byte order mark
	encUTF8
	encUTF16LE
	encUTF16BE
)

// Tailer follows one log. It is not safe for concurrent use.
type Tailer struct {
	path     string
	o        Options
	patterns []*regexp.Regexp
	emit     func(Line) error

	f        *source // nil while a deleted log has no successor
	pos      int64
	enc      encoding
	head     []byte // the first line of the file once it is complete, or headSize bytes of it
	held     []byte // the unfinished last line, as read
	skipping bool   // the rest of an over-long line is being passed over
	buf      []byte
}

// Open checks the patterns and opens the log. A missing file is an error that
// matches os.ErrNotExist. The position is fixed here: without FromStart, what is
// written after Open returns is new. Run closes the file; a Tailer that is never
// run must be closed.
func Open(o Options) (*Tailer, error) {
	t := &Tailer{o: o}
	for _, expr := range o.Patterns {
		re, err := regexp.Compile(expr)
		if err != nil {
			return nil, fmt.Errorf("pattern %q: %w", expr, err)
		}
		t.patterns = append(t.patterns, re)
	}
	path, err := filepath.Abs(o.Path)
	if err != nil {
		return nil, err
	}
	t.path = path
	if t.o.Poll <= 0 {
		t.o.Poll = DefaultPollInterval
		if dirwatch.IsNetwork(path) {
			t.o.Poll = NetworkPollInterval
		}
	}
	f, err := openShared(path)
	if err != nil {
		return nil, err
	}
	src, err := newSource(path, f)
	if err == nil && src.id.IsDir {
		err = fmt.Errorf("%s is a folder", path)
	}
	if err != nil {
		f.Close()
		return nil, err
	}
	t.f = src
	if !o.FromStart {
		t.pos = src.id.Size
		if err := t.detect(); err != nil {
			t.Close()
			return nil, err
		}
		t.keepHead()
		src.seen(t.pos)
	}
	src.watch()
	t.buf = make([]byte, chunkSize)
	return t, nil
}

// Close releases the log.
func (t *Tailer) Close() error {
	if t.f == nil {
		return nil
	}
	err := t.f.Close()
	t.f = nil
	return err
}

// Run hands lines to emit until ctx is done, which is a normal end and returns
// nil, or until emit or reading fails. The unfinished last line is handed over
// when ctx is done. The log is closed on return.
func (t *Tailer) Run(ctx context.Context, emit func(Line) error) error {
	defer t.Close()
	t.emit = emit
	tick := time.NewTicker(t.o.Poll)
	defer tick.Stop()
	for {
		if err := t.look(ctx); err != nil {
			if ctx.Err() != nil && errors.Is(err, ctx.Err()) {
				return nil // stopped in the middle of a backlog
			}
			return err
		}
		select {
		case <-tick.C:
		case <-ctx.Done():
			// One last look, for what was written since the previous one.
			if err := t.look(context.Background()); err != nil {
				return err
			}
			return t.flush()
		}
	}
}

// look reads what is new and follows the path to another file if it now names one.
func (t *Tailer) look(ctx context.Context) error {
	// The successor is opened before the old file is drained, so nothing written
	// to the old one ahead of the rotation is left behind.
	next, openErr := openShared(t.path)
	if next != nil {
		defer func() {
			if next != nil {
				next.Close()
			}
		}()
	}
	if t.f != nil {
		if err := t.drain(ctx); err != nil {
			return err
		}
		same := false
		if next != nil {
			var err error
			if same, err = sameFile(t.f, next); err != nil {
				return err
			}
		}
		if t.f.gone() {
			// Let go since the last look: it is still the log, or it is the old
			// one and may be written to under its new name.
			if same {
				t.f.resume(next)
				next = nil
			} else {
				t.f.reopen()
			}
			if err := t.drain(ctx); err != nil {
				return err
			}
		}
		if same || next == nil && (errors.Is(openErr, os.ErrNotExist) || !t.f.deletePending()) {
			// Absent for now, or not to be opened for now: the old one stays.
			t.f.watch()
			return nil
		}
		// Rotated, or a deleted file whose name stays taken until it is closed.
		if err := t.flush(); err != nil {
			return err
		}
		t.Close()
		t.restart()
	}
	if next == nil {
		return nil
	}
	src, err := newSource(t.path, next)
	if err != nil {
		return err
	}
	t.f, next = src, nil
	t.restart()
	if err := t.drain(ctx); err != nil {
		return err
	}
	t.f.watch()
	return nil
}

// drain reads from the position to the size the file has now.
func (t *Tailer) drain(ctx context.Context) error {
	id, err := t.f.info()
	if err != nil {
		return err
	}
	defer func() { t.f.seen(t.pos) }()
	if id.Size < t.pos || (id.Size > t.pos && t.refilled()) { // truncated
		if err := t.flush(); err != nil {
			return err
		}
		t.restart()
	}
	defer t.keepHead()
	if t.enc == encUnknown {
		if err := t.detect(); err != nil || t.enc == encUnknown {
			return ignoreLocked(err)
		}
	}
	for t.pos < id.Size {
		if err := ctx.Err(); err != nil {
			return err
		}
		n, err := t.f.ReadAt(t.buf[:min(int64(len(t.buf)), id.Size-t.pos)], t.pos)
		t.pos += int64(n)
		if feedErr := t.feed(t.buf[:n]); feedErr != nil {
			return feedErr
		}
		if errors.Is(err, io.EOF) {
			return nil
		}
		if err != nil {
			return ignoreLocked(err)
		}
	}
	return nil
}

// restart goes back to the beginning, for another file or a truncated one.
func (t *Tailer) restart() { t.pos, t.enc, t.head = 0, encUnknown, t.head[:0] }

// refilled reports a file that no longer begins the way it did.
func (t *Tailer) refilled() bool {
	if len(t.head) == 0 {
		return false
	}
	now := make([]byte, len(t.head))
	n, err := t.f.ReadAt(now, 0)
	return n == len(now) && (err == nil || errors.Is(err, io.EOF)) && !bytes.Equal(now, t.head)
}

// keepHead remembers the first line once it has been read. What it cannot read now
// it reads at the next look.
func (t *Tailer) keepHead() {
	if len(t.head) > 0 || t.pos == 0 {
		return
	}
	head := make([]byte, min(t.pos, headSize))
	n, _ := t.f.ReadAt(head, 0)
	if i := bytes.IndexByte(head[:n], '\n'); i >= 0 {
		t.head = head[:i+1]
	} else if n == headSize {
		t.head = head
	}
}

// detect reads the byte order mark at the head of the file and moves the
// position past it. It leaves the encoding unknown while the file is empty or
// holds only the beginning of a mark.
func (t *Tailer) detect() error {
	var head [3]byte
	n, err := t.f.ReadAt(head[:], 0)
	if err != nil && !errors.Is(err, io.EOF) {
		return ignoreLocked(err)
	}
	h := head[:n]
	utf8BOM := []byte{0xEF, 0xBB, 0xBF}
	var mark int64
	switch {
	case n == 0:
		return nil
	case bytes.HasPrefix(h, utf8BOM):
		t.enc, mark = encUTF8, 3
	case bytes.HasPrefix(h, []byte{0xFF, 0xFE}):
		t.enc, mark = encUTF16LE, 2
	case bytes.HasPrefix(h, []byte{0xFE, 0xFF}):
		t.enc, mark = encUTF16BE, 2
	case bytes.HasPrefix(utf8BOM, h) || (n == 1 && (h[0] == 0xFF || h[0] == 0xFE)):
		return nil
	default:
		t.enc = encUTF8
	}
	if t.unit() == 2 {
		t.pos -= t.pos % 2 // never start in the middle of a code unit
	}
	t.pos = max(t.pos, mark)
	return nil
}

func (t *Tailer) unit() int {
	if t.enc == encUTF16LE || t.enc == encUTF16BE {
		return 2
	}
	return 1
}

func (t *Tailer) order() binary.ByteOrder {
	if t.enc == encUTF16BE {
		return binary.BigEndian
	}
	return binary.LittleEndian
}

// lineEnd is the offset of the first line feed in b, or -1.
func (t *Tailer) lineEnd(b []byte) int {
	if t.unit() == 1 {
		return bytes.IndexByte(b, '\n')
	}
	for i := 0; i+1 < len(b); i += 2 {
		if t.order().Uint16(b[i:]) == '\n' {
			return i
		}
	}
	return -1
}

func (t *Tailer) trimCR(line []byte) []byte {
	u := t.unit()
	if len(line) < u {
		return line
	}
	last := line[len(line)-u:]
	if (u == 1 && last[0] == '\r') || (u == 2 && t.order().Uint16(last) == '\r') {
		return line[:len(line)-u]
	}
	return line
}

// feed adds bytes of the file and hands over every line they complete.
func (t *Tailer) feed(b []byte) error {
	t.held = append(t.held, b...)
	u, start := t.unit(), 0
	for {
		i := t.lineEnd(t.held[start:])
		if i < 0 {
			break
		}
		line := t.held[start : start+i]
		start += i + u
		if t.skipping {
			t.skipping = false
			continue
		}
		if err := t.hand(t.trimCR(line)); err != nil {
			return err
		}
	}
	t.held = t.held[:copy(t.held, t.held[start:])]
	// The extra unit leaves room for the CR of a line of exactly MaxLine.
	if !t.skipping && len(t.held) > MaxLine+u {
		if err := t.hand(t.held); err != nil {
			return err
		}
		t.skipping = true
	}
	if t.skipping { // keep only half a code unit
		t.held = t.held[:copy(t.held, t.held[len(t.held)-len(t.held)%u:])]
	}
	return nil
}

// flush hands over the unfinished last line and forgets it.
func (t *Tailer) flush() error {
	line := t.held[:len(t.held)-len(t.held)%t.unit()]
	skipping := t.skipping
	t.held, t.skipping = t.held[:0], false
	if skipping || len(line) == 0 {
		return nil
	}
	return t.hand(t.trimCR(line))
}

// hand cuts, decodes, filters and emits one line.
func (t *Tailer) hand(raw []byte) error {
	l := Line{Truncated: len(raw) > MaxLine}
	if l.Truncated {
		raw = raw[:MaxLine]
	}
	l.Text = t.decode(raw, l.Truncated)
	if !t.wanted(l.Text) {
		return nil
	}
	return t.emit(l)
}

// decode turns a line into a string. A cut line loses the character the cut split.
func (t *Tailer) decode(raw []byte, cut bool) string {
	if t.unit() == 1 {
		if cut {
			for j := 1; j <= utf8.UTFMax && j <= len(raw); j++ {
				if tail := raw[len(raw)-j:]; utf8.RuneStart(tail[0]) {
					if !utf8.FullRune(tail) {
						raw = raw[:len(raw)-j]
					}
					break
				}
			}
		}
		return strings.ToValidUTF8(string(raw), string(utf8.RuneError))
	}
	units := make([]uint16, len(raw)/2)
	for i := range units {
		units[i] = t.order().Uint16(raw[2*i:])
	}
	if n := len(units); cut && n > 0 && units[n-1] >= 0xD800 && units[n-1] < 0xDC00 {
		units = units[:n-1]
	}
	return string(utf16.Decode(units))
}

func (t *Tailer) wanted(text string) bool {
	if len(t.o.Contains) == 0 && len(t.patterns) == 0 {
		return true
	}
	for _, s := range t.o.Contains {
		if strings.Contains(text, s) {
			return true
		}
	}
	for _, re := range t.patterns {
		if re.MatchString(text) {
			return true
		}
	}
	return false
}

// openShared opens a file for reading without denying anything to others.
func openShared(path string) (*os.File, error) {
	ptr, err := windows.UTF16PtrFromString(fsx.LongPath(path))
	if err != nil {
		return nil, err
	}
	h, err := windows.CreateFile(ptr, windows.GENERIC_READ,
		shareAll, nil,
		windows.OPEN_EXISTING, windows.FILE_ATTRIBUTE_NORMAL, 0)
	if err != nil {
		return nil, &os.PathError{Op: "open", Path: path, Err: err}
	}
	return os.NewFile(uintptr(h), path), nil
}

func sameFile(a *source, b *os.File) (bool, error) {
	x, err := a.info()
	if err != nil {
		return false, err
	}
	y, err := fsx.FileIDOfOpen(b)
	if err != nil {
		return false, err
	}
	return x.VolSerial == y.VolSerial && x.FileIndex == y.FileIndex, nil
}

// deletePending reports a file that was deleted and waits for its last handle.
func deletePending(f *os.File) bool {
	var info struct {
		AllocationSize, EndOfFile int64
		NumberOfLinks             uint32
		DeletePending, Directory  bool
	}
	err := windows.GetFileInformationByHandleEx(windows.Handle(f.Fd()), windows.FileStandardInfo,
		(*byte)(unsafe.Pointer(&info)), uint32(unsafe.Sizeof(info)))
	return err == nil && info.DeletePending
}

// ignoreLocked leaves a byte range the writer has locked for the next look.
func ignoreLocked(err error) error {
	if errors.Is(err, windows.ERROR_LOCK_VIOLATION) {
		return nil
	}
	return err
}
