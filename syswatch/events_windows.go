//go:build windows && (amd64 || arm64)

package syswatch

// A private real-time "system logger" session with the process flag, as probed
// for FILEDO-0984. It needs administrator rights.

import (
	"context"
	"errors"
	"fmt"
	"slices"
	"sync"
	"sync/atomic"
	"time"
	"unsafe"

	"filedo/histstore"

	"golang.org/x/sys/windows"
)

const (
	// SessionName is the fixed name of the service's session.
	SessionName = "FileDOServProcesses"

	processProvider = 0x3d6fa8d0 // first group of the GUID of the process events

	controlQuery = 0
	controlStop  = 1

	checkEvery = time.Second
	// late is how long an event may be on its way (measured: 2.2 s).
	late = 3 * time.Second
	// rundownQuiet ends the wait for the list of running processes.
	rundownQuiet = 500 * time.Millisecond
	rundownMost  = 5 * time.Second
	queueSize    = 16384
)

var (
	advapi       = windows.NewLazySystemDLL("advapi32.dll")
	startTrace   = advapi.NewProc("StartTraceW")
	controlTrace = advapi.NewProc("ControlTraceW")
	openTrace    = advapi.NewProc("OpenTraceW")
	processTrace = advapi.NewProc("ProcessTrace")
	closeTrace   = advapi.NewProc("CloseTrace")
)

// properties is EVENT_TRACE_PROPERTIES (120 bytes), then room for the name.
type properties struct {
	WnodeSize, ProviderID uint32
	Historical            uint64
	Stamp                 int64
	GUID                  windows.GUID
	Clock, WnodeFlags     uint32

	BufferKB, MinBuffers, MaxBuffers, MaxFile, LogFileMode, FlushSeconds, EnableFlags uint32
	Age                                                                               int32
	Buffers, Free, EventsLost, Written, LogLost, RealTimeLost                         uint32
	Thread                                                                            uintptr
	LogFileNameOffset, LoggerNameOffset                                               uint32
	Name                                                                              [128]uint16
}

func newProperties() *properties {
	p := &properties{Clock: 1, WnodeFlags: 0x00020000, BufferKB: 64, MinBuffers: 8, MaxBuffers: 64,
		// real time, system logger
		LogFileMode: 0x00000100 | 0x02000000, FlushSeconds: 1, EnableFlags: 1,
		LoggerNameOffset: uint32(unsafe.Offsetof(properties{}.Name))}
	p.WnodeSize = uint32(unsafe.Sizeof(*p))
	return p
}

// logFile is EVENT_TRACE_LOGFILEW (448 bytes).
type logFile struct {
	FileName, LoggerName        *uint16
	CurrentTime                 int64
	BuffersRead, Mode           uint32
	Event                       [88]byte
	Header                      [280]byte
	BufferCallback              uintptr
	BufferSize, Filled, Lost, _ uint32
	RecordCallback              uintptr
	IsKernel, _                 uint32
	Context                     uintptr
}

// record is EVENT_RECORD (112 bytes).
type record struct {
	Size, Type, Flags, Property     uint16
	Thread, Process                 uint32
	Stamp                           int64
	Provider                        windows.GUID
	ID                              uint16
	Version, Channel, Level, Opcode uint8
	Task                            uint16
	Keyword, Time                   uint64
	Activity                        windows.GUID
	Buffer                          uint32
	ExtendedCount, DataLength       uint16
	Extended                        uintptr
	Data                            unsafe.Pointer
	User                            uintptr
}

// rawEvent is the copy of one event that leaves the callback.
type rawEvent struct {
	version, op uint8
	at          int64
	data        []byte
}

type queue struct {
	events  chan rawEvent
	dropped atomic.Uint32
}

var (
	// current is the queue of the one session this process reads.
	current atomic.Pointer[queue]
	// Windows callbacks are never freed, so one is made for the whole process.
	callback = sync.OnceValue(func() uintptr { return windows.NewCallback(onRecord) })
)

// onRecord copies the event and returns: no writing, no lock, no wait.
func onRecord(r *record) uintptr {
	q := current.Load()
	if q == nil || r.Provider.Data1 != processProvider || r.Data == nil ||
		(r.Opcode != opStart && r.Opcode != opEnd && r.Opcode != opRunning) {
		return 0
	}
	e := rawEvent{version: r.Version, op: r.Opcode, at: unixMs(r.Stamp),
		data: slices.Clone(unsafe.Slice((*byte)(r.Data), int(r.DataLength)))}
	select {
	case q.events <- e:
	default:
		q.dropped.Add(1)
	}
	return 0
}

// Options are what a watcher is given.
type Options struct {
	Session string // SessionName when empty
	// Line takes the start, end and live lines, masked. Calls come one at a
	// time; it must not block and must not call the watcher.
	Line func(histstore.Line)
	// Lost takes a period in which starts and ends may have been missed.
	Lost func(from, to time.Time)
}

// Watcher gives the starts and ends of processes.
type Watcher struct {
	opt      Options
	refused  atomic.Uint64
	watching atomic.Bool

	mu    sync.Mutex // table
	table *table

	tap func(rawEvent) // for tests
}

func New(opt Options) *Watcher {
	if opt.Session == "" {
		opt.Session = SessionName
	}
	return &Watcher{opt: opt, table: newTable()}
}

// Watching says that a session is open and the running processes were listed.
func (w *Watcher) Watching() bool { return w.watching.Load() }

// Refused counts the events that could not be read.
func (w *Watcher) Refused() uint64 { return w.refused.Load() }

// Live gives a live line for every running process, for the head of a segment.
func (w *Watcher) Live() []histstore.Line {
	w.mu.Lock()
	defer w.mu.Unlock()
	return w.table.all(time.Now().UnixMilli())
}

type session struct {
	name   *uint16
	queue  *queue
	trace  uint64
	log    *logFile
	done   chan error
	closed bool
}

func control(name *uint16, code uintptr) (*properties, error) {
	p := newProperties()
	r, _, _ := controlTrace.Call(0, uintptr(unsafe.Pointer(name)), uintptr(unsafe.Pointer(p)), code)
	if r != 0 {
		return p, windows.Errno(r)
	}
	return p, nil
}

// open starts the session, replacing a leftover one of the same name.
func open(name string) (*session, error) {
	n, err := windows.UTF16PtrFromString(name)
	if err != nil {
		return nil, fmt.Errorf("syswatch: session name: %w", err)
	}
	control(n, controlStop) // none to stop is the usual case
	s := &session{name: n, queue: &queue{events: make(chan rawEvent, queueSize)}, done: make(chan error, 1)}
	current.Store(s.queue)
	var handle uint64
	p := newProperties()
	if r, _, _ := startTrace.Call(uintptr(unsafe.Pointer(&handle)), uintptr(unsafe.Pointer(n)), uintptr(unsafe.Pointer(p))); r != 0 {
		return nil, fmt.Errorf("syswatch: start the session: %w", windows.Errno(r))
	}
	s.log = &logFile{LoggerName: n, Mode: 0x100 | 0x10000000, RecordCallback: callback()}
	h, _, e := openTrace.Call(uintptr(unsafe.Pointer(s.log)))
	if uint64(h) == ^uint64(0) {
		control(n, controlStop)
		return nil, fmt.Errorf("syswatch: open the session: %w", e)
	}
	s.trace = uint64(h)
	go func() {
		trace := s.trace
		r, _, _ := processTrace.Call(uintptr(unsafe.Pointer(&trace)), 1, 0, 0)
		if r != 0 {
			s.done <- windows.Errno(r)
			return
		}
		s.done <- nil
	}()
	return s, nil
}

// close stops the session and hands what was still on its way to each.
func (s *session) close(each func(rawEvent)) {
	control(s.name, controlStop)
	deadline := time.After(3 * time.Second)
	for !s.closed {
		select {
		case e := <-s.queue.events:
			each(e)
		case <-s.done:
			s.closed = true
		case <-deadline:
			s.closed = true
		}
	}
	closeTrace.Call(uintptr(s.trace))
	for {
		select {
		case e := <-s.queue.events:
			each(e)
		default:
			return
		}
	}
}

// lost is the sum of everything that did not reach us.
func (s *session) lost() (uint64, error) {
	p, err := control(s.name, controlQuery)
	if err != nil {
		return 0, err
	}
	return uint64(p.EventsLost) + uint64(p.LogLost) + uint64(p.RealTimeLost) + uint64(s.queue.dropped.Load()), nil
}

func (w *Watcher) emit(lines []histstore.Line) {
	if w.opt.Line == nil {
		return
	}
	for _, l := range lines {
		w.opt.Line(l)
	}
}

func (w *Watcher) report(from, to time.Time) {
	if w.opt.Lost != nil {
		w.opt.Lost(from, to)
	}
}

// take reads one event. The running processes go to rundown when it is given.
func (w *Watcher) take(raw rawEvent, rundown *[]procEvent) {
	if w.tap != nil {
		w.tap(raw)
	}
	e, err := parseRecord(raw.version, raw.op, raw.at, raw.data)
	if err != nil {
		w.refused.Add(1)
		return
	}
	if e.op == opRunning {
		if rundown != nil {
			*rundown = append(*rundown, e)
		}
		return
	}
	w.mu.Lock()
	var lines []histstore.Line
	if e.op == opStart {
		lines = w.table.start(e)
	} else {
		lines = w.table.end(e)
	}
	w.mu.Unlock()
	w.emit(lines)
}

// pending is what one listing showed and is applied once the events that were
// on their way have arrived.
type pending struct {
	due     time.Time
	rundown []procEvent
	found   []listed
	gone    []histstore.Process
}

// begin reads the list of running processes of a new session.
func (w *Watcher) begin(ctx context.Context, s *session) (*pending, error) {
	found, err := listProcesses()
	if err != nil {
		return nil, err
	}
	p := &pending{found: found}
	// Starts and ends wait for the list: an end of a process that the table does
	// not hold yet would be dropped, and the list would then bring it back.
	var after []rawEvent
	quiet := time.NewTimer(rundownMost)
	defer quiet.Stop()
	most := time.After(rundownMost)
	for waiting := true; waiting; {
		select {
		case raw := <-s.queue.events:
			if raw.op != opRunning {
				after = append(after, raw)
				continue
			}
			n := len(p.rundown)
			w.take(raw, &p.rundown)
			if len(p.rundown) > n {
				quiet.Reset(rundownQuiet)
			}
		case <-quiet.C:
			waiting = false
		case <-most:
			waiting = false
		case <-ctx.Done():
			waiting = false
		}
	}
	w.mu.Lock()
	lines := w.table.live(p.rundown, p.found, time.Now().UnixMilli())
	p.gone = w.table.gone(p.found)
	w.mu.Unlock()
	w.emit(lines)
	for _, raw := range after {
		w.take(raw, nil)
	}
	p.due = time.Now().Add(late)
	return p, nil
}

func (w *Watcher) apply(p *pending) {
	now := time.Now().UnixMilli()
	w.mu.Lock()
	lines := w.table.endInGap(p.gone, now)
	lines = append(lines, w.table.live(p.rundown, p.found, now)...)
	w.mu.Unlock()
	w.emit(lines)
}

// Run watches until ctx ends. It returns an error only when the first session
// cannot be started; a session that ends later is opened again.
func (w *Watcher) Run(ctx context.Context) error {
	s, err := open(w.opt.Session)
	if err != nil {
		return err
	}
	defer current.Store(nil)
	var (
		wait    *pending
		seen    uint64
		checked = time.Now()
		since   time.Time // start of the time without a session
	)
	begin := func() bool {
		p, err := w.begin(ctx, s)
		if err != nil {
			return false
		}
		wait, seen, checked = p, 0, time.Now()
		w.watching.Store(true)
		return true
	}
	drop := func() {
		w.watching.Store(false)
		s.close(func(raw rawEvent) { w.take(raw, nil) })
		s = nil
	}
	if !begin() {
		drop()
		return errors.New("syswatch: the running processes cannot be listed")
	}
	tick := time.NewTicker(checkEvery)
	defer tick.Stop()
	for {
		var events chan rawEvent
		var done chan error
		if s != nil {
			events, done = s.queue.events, s.done
		}
		select {
		case <-ctx.Done():
			if s != nil {
				drop()
			} else {
				w.report(since, time.Now())
			}
			return nil
		case raw := <-events:
			w.take(raw, nil)
		case <-done:
			// ended from outside
			s.closed, since = true, checked.Add(-late)
			drop()
		case <-tick.C:
			if s == nil {
				if s, err = open(w.opt.Session); err != nil {
					s = nil
					continue
				}
				w.report(since, time.Now()) // watched again from here
				if !begin() {
					drop()
				}
				continue
			}
			lost, err := s.lost()
			switch {
			case err != nil:
				since = checked.Add(-late)
				drop()
				continue
			case lost > seen:
				seen = lost
				w.report(checked.Add(-late), time.Now())
				if found, err := listProcesses(); err == nil {
					w.mu.Lock()
					gone := w.table.gone(found)
					w.mu.Unlock()
					wait = &pending{due: time.Now().Add(late), found: found, gone: gone}
				}
			}
			checked = time.Now()
			if wait != nil && time.Now().After(wait.due) {
				w.apply(wait)
				wait = nil
			}
		}
	}
}
