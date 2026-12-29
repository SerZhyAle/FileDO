package histstore

// A segment is <stream>-<start>.jsonl, packed <stream>-<start>.jsonl.gz. The name
// holds the earliest time of its lines, the modification time of the file holds the
// latest one, so a period and the age are decided without opening a file.

import (
	"bytes"
	"compress/gzip"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"os"
	"path/filepath"
	"slices"
	"strconv"
	"strings"
	"sync"
	"time"
)

const (
	plainExt  = ".jsonl"
	packedExt = ".jsonl.gz"
	tempExt   = ".tmp"

	// maxSilence is the longest pause between two calls of Cover that still counts as watched.
	maxSilence = 30 * time.Second
	// lag is how far a line may be older than the start of its segment (sums per minute).
	lag = int64(time.Minute / time.Millisecond)
	// maxPending bounds the lines kept in memory while the disk refuses them.
	maxPending = 200_000
)

var streams = []string{Proc, Load, Folder}

// Options are the limits of a store. A zero value takes the default.
type Options struct {
	SegmentBytes int64         // 16 MB
	MaxBytes     int64         // 500 MB for the folder as a whole
	MaxAge       time.Duration // 14 days
	// Head gives the lines every new segment of a stream begins with. It is called
	// during Flush and Close and must not call them or Read.
	Head func(stream string) []Line
}

// Store is an open history folder. It is safe for concurrent use: Add, Cover and
// Gap never wait for the disk.
type Store struct {
	dir string
	now func() time.Time
	opt Options

	mu      sync.Mutex // pending, marks
	pending map[string][]Line
	marks   map[[2]string]int64 // stream and volume: watched up to this time

	io      sync.Mutex       // the files, current
	current map[string]int64 // stream: start of the plain segment being written
}

type segment struct {
	stream        string
	start, latest int64
	size          int64
	packed        bool
}

func (s *Store) path(g segment) string {
	ext := plainExt
	if g.packed {
		ext = packedExt
	}
	return filepath.Join(s.dir, g.stream+"-"+strconv.FormatInt(g.start, 10)+ext)
}

// Open opens or makes the folder, repairs what a stop left behind and applies the limits.
func Open(dir string, now func() time.Time, opt Options) (*Store, error) {
	opt = opt.withDefaults()
	if err := os.MkdirAll(dir, 0o700); err != nil {
		return nil, err
	}
	s := &Store{dir: dir, now: now, opt: opt,
		pending: map[string][]Line{}, marks: map[[2]string]int64{}, current: map[string]int64{}}
	if err := s.repair(); err != nil {
		return nil, err
	}
	return s, nil
}

func (o Options) withDefaults() Options {
	if o.SegmentBytes <= 0 {
		o.SegmentBytes = 16 << 20
	}
	if o.MaxBytes <= 0 {
		o.MaxBytes = 500 << 20
	}
	if o.MaxAge <= 0 {
		o.MaxAge = 14 * 24 * time.Hour
	}
	return o
}

// Expire applies the age and size limits to a folder nobody records into. It
// writes nothing, and a folder that is not there is not made.
func Expire(dir string, now func() time.Time, opt Options) error {
	s := &Store{dir: dir, now: now, opt: opt.withDefaults(), current: map[string]int64{}}
	err := s.removeTemp()
	if errors.Is(err, fs.ErrNotExist) {
		return nil
	}
	return errors.Join(err, s.limit())
}

// removeTemp removes the half-packed files a stop left behind.
func (s *Store) removeTemp() error {
	entries, err := os.ReadDir(s.dir)
	if err != nil {
		return err
	}
	for _, e := range entries {
		if strings.HasSuffix(e.Name(), tempExt) {
			if err := os.Remove(filepath.Join(s.dir, e.Name())); err != nil {
				return err
			}
		}
	}
	return nil
}

func (s *Store) repair() error {
	if err := s.removeTemp(); err != nil {
		return err
	}
	all, err := s.list()
	if err != nil {
		return err
	}
	for _, g := range all { // oldest first: the newest plain one of a stream stays current
		if g.packed {
			// Packed and plain both there: the packed one is complete.
			plain := g
			plain.packed = false
			if err := os.Remove(s.path(plain)); err != nil && !errors.Is(err, fs.ErrNotExist) {
				return err
			}
			continue
		}
		empty, err := cutUnfinished(s.path(g))
		if err != nil {
			return err
		}
		if empty {
			if err := os.Remove(s.path(g)); err != nil {
				return err
			}
			continue
		}
		s.current[g.stream] = g.start
	}
	if err := s.packClosed(); err != nil {
		return err
	}
	return s.limit()
}

// cutUnfinished removes a last line that has no end and keeps the file time.
func cutUnfinished(path string) (empty bool, err error) {
	info, err := os.Stat(path)
	if err != nil {
		return false, err
	}
	data, err := os.ReadFile(path)
	if err != nil {
		return false, err
	}
	keep := bytes.LastIndexByte(data, '\n') + 1
	if keep == len(data) {
		return keep == 0, nil
	}
	if err := os.Truncate(path, int64(keep)); err != nil {
		return false, err
	}
	return keep == 0, os.Chtimes(path, time.Time{}, info.ModTime())
}

// list returns the segments, oldest start first. Of a packed and a plain one of the
// same name only the packed one is returned.
func (s *Store) list() ([]segment, error) {
	entries, err := os.ReadDir(s.dir)
	if err != nil {
		return nil, err
	}
	var all []segment
	for _, e := range entries {
		name, packed := strings.CutSuffix(e.Name(), packedExt)
		if !packed {
			var plain bool
			if name, plain = strings.CutSuffix(e.Name(), plainExt); !plain {
				continue
			}
		}
		stream, number, ok := strings.Cut(name, "-")
		start, err := strconv.ParseInt(number, 10, 64)
		if !ok || err != nil || !slices.Contains(streams, stream) {
			continue
		}
		info, err := e.Info()
		if err != nil {
			if errors.Is(err, fs.ErrNotExist) {
				continue
			}
			return nil, err
		}
		all = append(all, segment{stream, start, info.ModTime().UnixMilli(), info.Size(), packed})
	}
	slices.SortFunc(all, func(a, b segment) int {
		switch {
		case a.start != b.start:
			return int(min(max(a.start-b.start, -1), 1))
		case a.stream != b.stream:
			return strings.Compare(a.stream, b.stream)
		case a.packed == b.packed:
			return 0
		case a.packed:
			return -1
		}
		return 1
	})
	return slices.CompactFunc(all, func(a, b segment) bool { return a.stream == b.stream && a.start == b.start }), nil
}

// Add takes lines for a stream. They reach the disk with the next Flush.
func (s *Store) Add(stream string, lines ...Line) error {
	if !slices.Contains(streams, stream) {
		return fmt.Errorf("histstore: unknown stream %q", stream)
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	s.pending[stream] = append(s.pending[stream], lines...)
	return nil
}

// Cover says that a collector has worked up to now. The first call, and a call more
// than 30 s after the one before, only sets the mark: that time is not covered.
func (s *Store) Cover(stream, vol string) {
	s.mu.Lock()
	defer s.mu.Unlock()
	now := s.now().UnixMilli()
	key := [2]string{stream, vol}
	if last, ok := s.marks[key]; ok && now > last && now-last <= maxSilence.Milliseconds() {
		s.pending[stream] = append(s.pending[stream],
			Line{K: KindCover, T: now, Span: Span{From: last, To: now, Vol: vol}})
	}
	s.marks[key] = now
}

// Gap says why a period was not watched. A later Cover does not reach back into it.
func (s *Store) Gap(stream, vol string, from, to time.Time, reason string) {
	s.mu.Lock()
	defer s.mu.Unlock()
	f, t := from.UnixMilli(), to.UnixMilli()
	key := [2]string{stream, vol}
	if last, ok := s.marks[key]; ok {
		if f > last && f-last <= maxSilence.Milliseconds() {
			s.pending[stream] = append(s.pending[stream],
				Line{K: KindCover, T: f, Span: Span{From: last, To: f, Vol: vol}})
		}
		s.marks[key] = max(last, t)
	}
	s.pending[stream] = append(s.pending[stream],
		Line{K: KindGap, T: t, Span: Span{From: f, To: t, Reason: reason, Vol: vol}})
}

// Flush writes the collected lines. Lines that could not be written stay for the next call.
func (s *Store) Flush() error {
	s.io.Lock()
	defer s.io.Unlock()
	s.mu.Lock()
	batches := s.pending
	s.pending = map[string][]Line{}
	s.mu.Unlock()

	var errs []error
	for _, stream := range streams {
		lines := batches[stream]
		if len(lines) == 0 {
			continue
		}
		rest, err := s.write(stream, lines)
		if err == nil {
			continue
		}
		errs = append(errs, err)
		if rest {
			s.mu.Lock()
			s.pending[stream] = append(lines, s.pending[stream]...)
			if len(s.pending[stream]) > maxPending {
				// Dropped lines must show as a gap: nothing is covered across them.
				delete(s.pending, stream)
				for key := range s.marks {
					if key[0] == stream {
						delete(s.marks, key)
					}
				}
			}
			s.mu.Unlock()
		}
	}
	return errors.Join(errs...)
}

// Close writes the collected lines. The store needs nothing else to be released.
func (s *Store) Close() error { return s.Flush() }

// write appends a batch to the current segment or begins a new one. keep says that
// the lines did not reach the disk.
func (s *Store) write(stream string, lines []Line) (keep bool, err error) {
	now := s.now()
	body, first, last, err := encode(lines)
	if err != nil {
		return false, err
	}

	g := segment{stream: stream}
	open := false
	if start, ok := s.current[stream]; ok {
		g.start = start
		info, err := os.Stat(s.path(g))
		switch {
		case errors.Is(err, fs.ErrNotExist):
		case err != nil:
			return true, err
		default:
			g.size, g.latest = info.Size(), info.ModTime().UnixMilli()
			open = sameDay(g.latest, now.UnixMilli()) && first >= g.start-lag &&
				g.size+int64(len(body)) <= s.opt.SegmentBytes
		}
	}

	var errAfter error
	if !open {
		delete(s.current, stream)
		errAfter = errors.Join(s.packClosed(), s.limit())
		lead := []byte(nil)
		if s.opt.Head != nil {
			b, f, l, err := encode(s.opt.Head(stream))
			if err != nil {
				return false, err
			}
			if len(b) > 0 {
				lead, first, last = b, min(first, f), max(last, l)
			}
		}
		h, err := json.Marshal(head{KindHead, Version, stream})
		if err != nil {
			return false, err
		}
		body = slices.Concat(h, []byte{'\n'}, lead, body)
		g = segment{stream: stream, start: first}
		for s.taken(g) {
			g.start-- // still not later than any line of the segment
		}
		g.latest = last
	}

	if err := appendFile(s.path(g), body, g.size); err != nil {
		return true, errors.Join(err, errAfter)
	}
	s.current[stream] = g.start
	stamp := time.UnixMilli(max(g.latest, last))
	return false, errors.Join(errAfter, os.Chtimes(s.path(g), time.Time{}, stamp))
}

func (s *Store) taken(g segment) bool {
	for _, packed := range []bool{false, true} {
		g.packed = packed
		if _, err := os.Lstat(s.path(g)); err == nil {
			return true
		}
	}
	return false
}

// appendFile writes body after size bytes and takes back a part that was written only.
func appendFile(path string, body []byte, size int64) error {
	f, err := os.OpenFile(path, os.O_WRONLY|os.O_CREATE|os.O_APPEND, 0o600)
	if err != nil {
		return err
	}
	_, err = f.Write(body)
	if err != nil {
		err = errors.Join(err, f.Truncate(size))
	}
	return errors.Join(err, f.Close())
}

func encode(lines []Line) (body []byte, first, last int64, err error) {
	var out bytes.Buffer
	enc := json.NewEncoder(&out)
	enc.SetEscapeHTML(false)
	for i := range lines {
		f, l := lines[i].times()
		if i == 0 {
			first, last = f, l
		}
		first, last = min(first, f), max(last, l)
		if err := enc.Encode(&lines[i]); err != nil {
			return nil, 0, 0, fmt.Errorf("histstore: %w", err)
		}
	}
	return out.Bytes(), first, last, nil
}

func sameDay(a, b int64) bool {
	const day = int64(24 * time.Hour / time.Millisecond)
	return a/day == b/day
}

// packClosed packs every plain segment that is not being written.
func (s *Store) packClosed() error {
	all, err := s.list()
	if err != nil {
		return err
	}
	now := s.now().UnixMilli()
	var errs []error
	for _, g := range all {
		if g.packed {
			continue
		}
		if start, ok := s.current[g.stream]; ok && start == g.start {
			if sameDay(g.latest, now) && g.size < s.opt.SegmentBytes {
				continue
			}
			delete(s.current, g.stream)
		}
		errs = append(errs, s.pack(g))
	}
	return errors.Join(errs...)
}

// pack writes the packed file under a temporary name, renames it and removes the plain one.
func (s *Store) pack(g segment) (err error) {
	plain := s.path(g)
	g.packed = true
	packed := s.path(g)
	temp := packed + tempExt

	in, err := os.Open(plain)
	if err != nil {
		return err
	}
	defer in.Close()
	out, err := os.OpenFile(temp, os.O_WRONLY|os.O_CREATE|os.O_TRUNC, 0o600)
	if err != nil {
		return err
	}
	zip := gzip.NewWriter(out)
	_, err = io.Copy(zip, in)
	err = errors.Join(err, zip.Close(), out.Sync(), out.Close())
	if err == nil {
		err = os.Chtimes(temp, time.Time{}, time.UnixMilli(g.latest))
	}
	if err == nil {
		err = os.Rename(temp, packed)
	}
	if err != nil {
		os.Remove(temp)
		return err
	}
	in.Close()
	return os.Remove(plain)
}

// limit removes the segments that are too old, then the oldest ones over the size.
func (s *Store) limit() error {
	all, err := s.list()
	if err != nil {
		return err
	}
	slices.SortStableFunc(all, func(a, b segment) int { return int(min(max(a.latest-b.latest, -1), 1)) })
	var total int64
	for _, g := range all {
		total += g.size
	}
	cutoff := s.cutoff()
	var errs []error
	for _, g := range all {
		if g.latest >= cutoff && total <= s.opt.MaxBytes {
			break
		}
		// A packed segment may still have its plain file beside it.
		for _, packed := range []bool{false, true} {
			g.packed = packed
			if err := os.Remove(s.path(g)); err != nil && !errors.Is(err, fs.ErrNotExist) {
				errs = append(errs, err)
			}
		}
		if start, ok := s.current[g.stream]; ok && start == g.start {
			delete(s.current, g.stream)
		}
		total -= g.size
	}
	return errors.Join(errs...)
}

// cutoff is the oldest moment an answer may reach back to.
func (s *Store) cutoff() int64 { return s.now().Add(-s.opt.MaxAge).UnixMilli() }
