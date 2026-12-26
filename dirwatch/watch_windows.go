//go:build windows

package dirwatch

import (
	"context"
	"encoding/binary"
	"errors"
	"fmt"
	"io/fs"
	"os"
	"path/filepath"
	"strings"
	"time"
	"unicode/utf16"

	"golang.org/x/sys/windows"

	"filedo/fsx"
)

const (
	// how often a quiet watch looks whether its folder is still there
	rootCheck = 250 * time.Millisecond

	notifyFilter = windows.FILE_NOTIFY_CHANGE_FILE_NAME | windows.FILE_NOTIFY_CHANGE_DIR_NAME |
		windows.FILE_NOTIFY_CHANGE_SIZE | windows.FILE_NOTIFY_CHANGE_LAST_WRITE |
		windows.FILE_NOTIFY_CHANGE_CREATION
)

// Watcher is a running watch.
type Watcher struct {
	o        Options
	mode     Mode
	events   chan Event
	ctx      context.Context
	cancel   context.CancelFunc
	err      error
	debounce *debouncer
	tree     tree
	// entries an overflow already reported as created, whose notification may
	// still be on its way
	reported tree
	renamed  string // the former name of a rename whose new name is not read yet

	dir     windows.Handle
	ioDone  windows.Handle
	stop    windows.Handle
	over    windows.Overlapped
	pending bool // a read is outstanding: the system owns buf and over
	buf     []byte
}

// Start begins to watch. The stream ends when ctx is canceled, Stop is called or
// the folder is gone; Events is closed after the last handle is.
func Start(ctx context.Context, o Options) (*Watcher, error) {
	root, err := filepath.Abs(o.Root)
	if err != nil {
		return nil, err
	}
	o.Root = root
	info, err := os.Stat(root)
	if err != nil {
		return nil, err
	}
	if !info.IsDir() {
		return nil, fmt.Errorf("%s is not a folder", root)
	}
	if o.PollInterval <= 0 {
		o.PollInterval = DefaultPollInterval
	}
	if o.bufSize <= 0 {
		o.bufSize = notifyBufSize
	}
	w := &Watcher{
		o: o, mode: ModePoll,
		events:   make(chan Event, 256),
		debounce: newDebouncer(o.Debounce),
		reported: tree{},
	}
	w.ctx, w.cancel = context.WithCancel(ctx)
	fail := func(err error) (*Watcher, error) {
		w.cancelRead()
		w.closeHandles()
		w.cancel()
		return nil, err
	}
	if !o.Poll && !IsNetwork(root) {
		switch err := w.openNotify(); {
		case err == nil:
			w.mode = ModeNotify
		case refused(err):
			w.closeHandles()
		default:
			return fail(err)
		}
	}
	// The snapshot is taken after the first read is pending: nothing falls between.
	first := tree{}
	if err := scan(w.ctx, &w.o, "", nil, first); err != nil {
		return fail(err)
	}
	w.tree = first
	go w.run()
	return w, nil
}

// Mode says how the folder is watched.
func (w *Watcher) Mode() Mode { return w.mode }

// Events is the stream; it is closed when the watch has ended.
func (w *Watcher) Events() <-chan Event { return w.events }

// Err is why the watch ended, valid once Events is closed; nil after a stop.
func (w *Watcher) Err() error { return w.err }

// Stop ends the watch and returns when its handles are closed. Events not read
// yet are dropped; to keep them, cancel the context and read to the end.
func (w *Watcher) Stop() {
	w.cancel()
	for range w.events {
	}
}

// IsNetwork reports a path on a network share or a mapped network drive.
func IsNetwork(path string) bool {
	volume := filepath.VolumeName(path)
	if strings.HasPrefix(strings.ToUpper(volume), `\\?\UNC\`) {
		return true
	}
	volume = strings.TrimPrefix(volume, `\\?\`)
	if strings.HasPrefix(volume, `\\`) {
		return true
	}
	ptr, err := windows.UTF16PtrFromString(volume + `\`)
	return err == nil && windows.GetDriveType(ptr) == windows.DRIVE_REMOTE
}

// refused is a file system that cannot notify.
func refused(err error) bool {
	return errors.Is(err, windows.ERROR_INVALID_FUNCTION) || errors.Is(err, windows.ERROR_NOT_SUPPORTED)
}

func (w *Watcher) openNotify() error {
	ptr, err := windows.UTF16PtrFromString(fsx.LongPath(w.o.Root))
	if err != nil {
		return err
	}
	h, err := windows.CreateFile(ptr, windows.FILE_LIST_DIRECTORY,
		windows.FILE_SHARE_READ|windows.FILE_SHARE_WRITE|windows.FILE_SHARE_DELETE, nil,
		windows.OPEN_EXISTING, windows.FILE_FLAG_BACKUP_SEMANTICS|windows.FILE_FLAG_OVERLAPPED, 0)
	if err != nil {
		return fmt.Errorf("open %s: %w", w.o.Root, err)
	}
	w.dir = h
	if w.ioDone, err = windows.CreateEvent(nil, 1, 0, nil); err != nil {
		return err
	}
	if w.stop, err = windows.CreateEvent(nil, 1, 0, nil); err != nil {
		return err
	}
	w.buf = make([]byte, w.o.bufSize)
	return w.read()
}

func (w *Watcher) read() error {
	w.over = windows.Overlapped{HEvent: w.ioDone}
	if err := windows.ResetEvent(w.ioDone); err != nil {
		return err
	}
	err := windows.ReadDirectoryChanges(w.dir, &w.buf[0], uint32(len(w.buf)), w.o.Recursive, notifyFilter, nil, &w.over, 0)
	w.pending = err == nil
	return err
}

// cancelRead ends the pending read and waits until the system has let go of the
// buffer.
func (w *Watcher) cancelRead() {
	if !w.pending {
		return
	}
	w.pending = false
	if err := windows.CancelIoEx(w.dir, &w.over); err != nil && !errors.Is(err, windows.ERROR_NOT_FOUND) {
		return
	}
	var n uint32
	_ = windows.GetOverlappedResult(w.dir, &w.over, &n, true)
}

func (w *Watcher) closeHandles() {
	for _, h := range []*windows.Handle{&w.dir, &w.ioDone, &w.stop} {
		if *h != 0 {
			_ = windows.CloseHandle(*h)
		}
		*h = 0
	}
}

func (w *Watcher) run() {
	defer close(w.events)
	defer w.cancel()
	var err error
	if w.mode == ModeNotify {
		err = w.runNotify()
		w.closeHandles()
	} else {
		err = w.runPoll()
	}
	if w.ctx.Err() != nil {
		err = nil
	}
	w.send(w.debounce.flush()...)
	if errors.Is(err, ErrRootGone) {
		w.send(Event{Kind: RootGone})
	}
	w.err = err
}

// send blocks while the reader is behind; after a stop it sends what fits.
func (w *Watcher) send(events ...Event) {
	for _, e := range events {
		select {
		case w.events <- e:
			continue
		default:
		}
		select {
		case w.events <- e:
		case <-w.ctx.Done():
			return
		}
	}
}

func (w *Watcher) accept(e Event) {
	if e, ok := w.o.filter(e); ok {
		w.send(w.debounce.add(e, time.Now())...)
	}
}

// wait is the time until the debounce window has something due, at most limit.
func (w *Watcher) wait(limit time.Duration) time.Duration {
	if at, ok := w.debounce.next(); ok {
		return max(min(time.Until(at), limit), 0)
	}
	return limit
}

func (w *Watcher) rootIsGone() bool {
	info, err := os.Stat(w.o.Root)
	if err != nil {
		return errors.Is(err, fs.ErrNotExist)
	}
	return !info.IsDir()
}

func (w *Watcher) runNotify() error {
	defer w.cancelRead()
	stop := w.stop
	signaled := make(chan struct{})
	release := context.AfterFunc(w.ctx, func() {
		_ = windows.SetEvent(stop)
		close(signaled)
	})
	defer func() {
		if !release() {
			<-signaled // the event must not be closed under SetEvent
		}
	}()

	handles := []windows.Handle{w.stop, w.ioDone}
	checked := time.Now()
	for w.ctx.Err() == nil {
		// rounded up, so that the window has passed when the wait ends
		ms := uint32((w.wait(rootCheck) + time.Millisecond - 1) / time.Millisecond)
		got, err := windows.WaitForMultipleObjects(handles, false, ms)
		switch {
		case err != nil:
			return err
		case got == windows.WAIT_OBJECT_0:
			return nil
		case got == windows.WAIT_OBJECT_0+1:
			if err := w.completed(); err != nil {
				// a removed folder refuses the read before it is gone from its parent
				time.Sleep(50 * time.Millisecond)
				if w.rootIsGone() {
					return ErrRootGone
				}
				return err
			}
		}
		w.send(w.debounce.due(time.Now())...)
		if time.Since(checked) >= rootCheck {
			if w.rootIsGone() {
				return ErrRootGone
			}
			checked = time.Now()
		}
	}
	return nil
}

// completed takes the result of a read and starts the next one.
func (w *Watcher) completed() error {
	var n uint32
	err := windows.GetOverlappedResult(w.dir, &w.over, &n, false)
	w.pending = false
	lost := errors.Is(err, windows.ERROR_NOTIFY_ENUM_DIR) || (err == nil && n == 0)
	if err != nil && !lost {
		return err
	}
	var changes []change
	if !lost {
		changes = parse(w.buf[:n])
	}
	// The next read is pending before anything that can take long.
	if err := w.read(); err != nil {
		return err
	}
	if lost {
		return w.resync()
	}
	for _, c := range changes {
		w.apply(c)
	}
	return nil
}

func (w *Watcher) resync() error {
	w.renamed = ""
	w.send(w.debounce.flush()...)
	w.send(Event{Kind: Overflow})
	now := tree{}
	if err := scan(w.ctx, &w.o, "", w.tree, now); err != nil {
		if w.ctx.Err() != nil {
			return nil
		}
		return err
	}
	events := diff(w.tree, now)
	w.tree = now
	clear(w.reported)
	for _, e := range events {
		if e.Kind == Created {
			key := strings.ToLower(e.Path)
			w.reported[key] = now[key]
		}
		w.accept(e)
	}
	return nil
}

type change struct {
	action uint32
	path   string
}

// parse reads a chain of FILE_NOTIFY_INFORMATION records.
func parse(buf []byte) []change {
	var out []change
	for len(buf) >= 12 {
		next := binary.LittleEndian.Uint32(buf)
		action := binary.LittleEndian.Uint32(buf[4:])
		size := int(binary.LittleEndian.Uint32(buf[8:]))
		if 12+size > len(buf) {
			break
		}
		name := make([]uint16, size/2)
		for i := range name {
			name[i] = binary.LittleEndian.Uint16(buf[12+2*i:])
		}
		out = append(out, change{action: action, path: string(utf16.Decode(name))})
		if next == 0 || int(next) > len(buf) {
			break
		}
		buf = buf[next:]
	}
	return out
}

// apply keeps the tree in step with one notification and reports it.
func (w *Watcher) apply(c change) {
	key := strings.ToLower(c.path)
	switch c.action {
	case windows.FILE_ACTION_ADDED:
		if w.o.excluded(c.path) {
			return
		}
		now := w.look(c.path)
		if seen, ok := w.reported[key]; ok {
			delete(w.reported, key)
			if seen == now {
				return
			}
		}
		w.accept(Event{Kind: Created, Path: c.path, IsDir: now.dir})
	case windows.FILE_ACTION_REMOVED:
		known := w.tree[key]
		delete(w.reported, key)
		w.tree.remove(key)
		w.accept(Event{Kind: Deleted, Path: c.path, IsDir: known.dir})
	case windows.FILE_ACTION_MODIFIED:
		if w.o.excluded(c.path) {
			return
		}
		if now := w.look(c.path); !now.dir {
			w.accept(Event{Kind: Modified, Path: c.path})
		}
	case windows.FILE_ACTION_RENAMED_OLD_NAME:
		w.renamed = c.path
	case windows.FILE_ACTION_RENAMED_NEW_NAME:
		w.applyRename(w.renamed, c.path)
		w.renamed = ""
	}
}

func (w *Watcher) applyRename(from, to string) {
	if from == "" {
		if !w.o.excluded(to) {
			w.accept(Event{Kind: Created, Path: to, IsDir: w.look(to).dir})
		}
		return
	}
	old, had := w.tree[strings.ToLower(from)]
	w.tree.rename(from, to)
	now := old
	if w.o.excluded(to) {
		w.tree.remove(strings.ToLower(to))
	} else {
		now = w.look(to)
		// What was hidden under its former name has never been read.
		if now.dir && w.o.Recursive && !had {
			_ = scan(w.ctx, &w.o, to, nil, w.tree)
		}
	}
	w.accept(Event{Kind: Renamed, Path: to, OldPath: from, IsDir: now.dir})
}

// look records the entry as it is now. One that is already gone stays as a
// bare name, so that its removal still has something to remove.
func (w *Watcher) look(rel string) entry {
	key := strings.ToLower(rel)
	info, err := os.Lstat(full(w.o.Root, rel))
	if err != nil {
		if _, ok := w.tree[key]; !ok {
			w.tree[key] = entry{path: rel}
		}
		return w.tree[key]
	}
	e := entryOf(rel, info)
	w.tree[key] = e
	return e
}

func (w *Watcher) runPoll() error {
	poll := time.NewTicker(w.o.PollInterval)
	defer poll.Stop()
	due := time.NewTimer(time.Hour)
	defer due.Stop()
	for {
		due.Reset(w.wait(time.Hour))
		select {
		case <-w.ctx.Done():
			return nil
		case <-due.C:
		case <-poll.C:
			now := tree{}
			if err := scan(w.ctx, &w.o, "", w.tree, now); err != nil {
				if w.rootIsGone() {
					return ErrRootGone
				}
				break // a passing failure: the next snapshot judges
			}
			for _, e := range diff(w.tree, now) {
				w.accept(e)
			}
			w.tree = now
		}
		w.send(w.debounce.due(time.Now())...)
	}
}
