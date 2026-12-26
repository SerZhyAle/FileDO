package backupzip

import (
	"errors"
	"io"
	"io/fs"
	"os"
	"time"

	"filedo/fsx"
)

// A backup of a working folder meets files that build daemons and agents hold
// open or rewrite while it runs (CLI-EVENT-STREAM 0.21 item P, FILEDO-0528).
// Under PackOptions.LeaveOut every file is read whole before its entry is
// written, so a file that cannot be read whole never leaves half an entry in
// the zip: it is tried once more after a pause, and then left out and listed.

// ErrChanged is a file whose size or modification time moved while it was
// being packed. The grew and shrank errors of Pack satisfy errors.Is with it.
var ErrChanged = errors.New("backupzip: a file changed while it was being packed")

// changedError keeps the sentence the packer always printed and adds the
// sentinel, so a caller can tell a changing file from a broken disk.
type changedError struct{ path, msg string }

func (e *changedError) Error() string        { return e.msg }
func (e *changedError) Is(target error) bool { return target == ErrChanged }

// ChangedPath is the file an ErrChanged in err's chain is about, or "".
func ChangedPath(err error) string {
	var ce *changedError
	if errors.As(err, &ce) {
		return ce.path
	}
	return ""
}

// LeftOut is a file a LeaveOut pack could not read whole on either try.
type LeftOut struct {
	Rel    string // the path below the source, '/'-separated
	Path   string // the absolute path on disk
	Reason string // LeftOutInUse, LeftOutChanged or, from Walk, LeftOutName
}

// The reasons a file is left out.
const (
	LeftOutInUse   = "in use by another program"
	LeftOutChanged = "changed while it was being packed"
	LeftOutName    = "a name ending in a dot or a space cannot be restored from an archive"
)

// leaveOutMemoryLimit is the largest file read whole into memory. A larger
// file is streamed from a handle that denies writers; one that a writer holds
// open cannot be streamed without risking a torn entry and is left out as busy.
const leaveOutMemoryLimit = 64 << 20

type tryKind int

const (
	tryOK tryKind = iota
	tryBusy
	tryChanged
	tryGone
	tryHard
)

// acquired is one file ready to be written: its content in data, or an open
// handle in rc that cannot change while it is read (a large file), and the
// entry with the size and time it has now. kind says it was left out or gone.
type acquired struct {
	e      Entry
	data   []byte
	rc     io.ReadCloser
	gone   bool
	reason string // non-empty: left out for this reason
}

func (a *acquired) close() {
	if a.rc != nil {
		a.rc.Close()
		a.rc = nil
	}
}

type statter interface {
	Stat() (os.FileInfo, error)
}

func statOf(r io.Reader) (os.FileInfo, bool) {
	if s, ok := r.(statter); ok {
		if fi, err := s.Stat(); err == nil {
			return fi, true
		}
	}
	return nil, false
}

// classifyReadErr sorts a read error into the outcomes a retry may cure and
// the ones that end the pack.
func classifyReadErr(err error) tryKind {
	switch {
	case errors.Is(err, ErrStopped):
		return tryHard
	case errors.Is(err, fs.ErrNotExist):
		return tryGone
	case isBusy(err):
		return tryBusy
	case errors.Is(err, ErrChanged):
		return tryChanged
	}
	return tryHard
}

// readExact reads exactly size bytes from r and proves there is no more.
func readExact(r io.Reader, path string, size int64, stop func() bool) ([]byte, error) {
	buf := make([]byte, size+1)
	var n int64
	for {
		if stop != nil && stop() {
			return nil, ErrStopped
		}
		if n >= int64(len(buf)) {
			return nil, &changedError{path, path + " grew while it was being packed; run the backup again when nothing writes to it"}
		}
		k, rerr := r.Read(buf[n:])
		if k > 0 {
			n += int64(k)
			if n > size {
				return nil, &changedError{path, path + " grew while it was being packed; run the backup again when nothing writes to it"}
			}
		}
		if rerr == io.EOF {
			break
		}
		if rerr != nil {
			return nil, rerr
		}
	}
	if n != size {
		return nil, &changedError{path, path + " shrank while it was being packed; run the backup again when nothing writes to it"}
	}
	return buf[:n], nil
}

// tryAcquire is one try at e. A file is opened denying writers where Windows
// allows it; one that a writer holds open is read shared, whole, with its size
// and time compared before and after the read. memory forces the content into
// memory (the parallel packer compresses from memory).
func tryAcquire(e Entry, o PackOptions, memory bool, stop func() bool) (acquired, tryKind, error) {
	var rc io.ReadCloser
	var err error
	shared := false
	if o.Open != nil {
		rc, err = o.Open(e)
	} else {
		rc, err = openDenyWrite(e.Path)
		if err != nil && isBusy(err) {
			var f *os.File
			if f, err = os.Open(e.Path); err == nil {
				rc = f
			}
			shared = true
		}
	}
	if err != nil {
		return acquired{}, classifyReadErr(err), err
	}
	before, haveStat := statOf(rc)
	if haveStat {
		// The file as it is now, not as the walk saw it: a change before the
		// read is not a change during it.
		e.Size, e.ModTime, e.Attrs = before.Size(), fsx.ModTimeOf(before), fsx.AttrsOf(before)
	}
	if shared && e.Size > leaveOutMemoryLimit {
		rc.Close()
		return acquired{}, tryBusy, nil
	}
	if !memory && !shared && e.Size > leaveOutMemoryLimit {
		return acquired{e: e, rc: rc}, tryOK, nil
	}
	data, rerr := readExact(rc, e.Path, e.Size, stop)
	if rerr == nil && haveStat {
		if after, ok := statOf(rc); ok && (after.Size() != before.Size() || !fsx.ModTimeOf(after).Equal(fsx.ModTimeOf(before))) {
			rerr = &changedError{e.Path, e.Path + " changed while it was being packed"}
		}
	}
	rc.Close()
	if rerr != nil {
		return acquired{}, classifyReadErr(rerr), rerr
	}
	return acquired{e: e, data: data}, tryOK, nil
}

// acquireEntry tries e twice, RetryDelay apart. It returns the file ready to
// write, or the file marked gone or left out; an error only for what no retry
// cures (a stop, an unreadable disk, a refused permission).
func acquireEntry(e Entry, o PackOptions, memory bool, stop func() bool) (acquired, error) {
	delay := o.RetryDelay
	if delay <= 0 {
		delay = time.Second
	}
	last := tryOK
	for attempt := 0; attempt < 2; attempt++ {
		if attempt > 0 && sleepOrStop(delay, stop) {
			return acquired{}, ErrStopped
		}
		a, kind, err := tryAcquire(e, o, memory, stop)
		switch kind {
		case tryOK:
			return a, nil
		case tryHard:
			return acquired{}, err
		}
		last = kind
	}
	switch last {
	case tryGone:
		return acquired{e: e, gone: true}, nil
	case tryBusy:
		return acquired{e: e, reason: LeftOutInUse}, nil
	default:
		return acquired{e: e, reason: LeftOutChanged}, nil
	}
}

// sleepOrStop waits d, asking stop every 50 ms; true when a stop came.
func sleepOrStop(d time.Duration, stop func() bool) bool {
	deadline := time.Now().Add(d)
	for {
		if stop != nil && stop() {
			return true
		}
		left := time.Until(deadline)
		if left <= 0 {
			return false
		}
		if left > 50*time.Millisecond {
			left = 50 * time.Millisecond
		}
		time.Sleep(left)
	}
}
