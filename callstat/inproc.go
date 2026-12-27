//go:build windows

package callstat

import (
	"encoding/json"
	"sync/atomic"
	"time"
)

// A resident server (filedo mcp, filedo engine serve) lives for hours and answers
// many calls inside its own process (FILEDO-1682). Those answers have no process
// start, so their lines carry no process fields: no startMs, pid, parent or process
// counters. The server writes them from one background goroutine through a
// buffered queue; a full queue drops the line, so an answer never waits for the
// disk. Its sampler does not run: a resident process is not one call.

// RouteInproc marks a line of a call the resident server answered itself.
const RouteInproc = "inproc"

const (
	inprocQueue = 4096 // lines waiting for the disk; more are dropped
	inprocBatch = 256  // lines written with one open of the file
	flushWait   = 2 * time.Second
)

// inprocLine is what a resident line holds: the line of a call without the process fields.
type inprocLine struct {
	V       int       `json:"v"`
	T       time.Time `json:"t"`
	Program string    `json:"program"`
	Version string    `json:"version"`
	Verb    string    `json:"verb"`
	Options []string  `json:"options,omitempty"`
	Exit    int       `json:"exit"`
	Ms      float64   `json:"ms"`
	Route   string    `json:"route"`
}

type inprocItem struct {
	t    time.Time
	line inprocLine
}

// sink is the writer of one resident server.
type sink struct {
	ch      chan inprocItem
	stop    chan struct{}
	done    chan struct{}
	dir     string
	program string
	version string
	known   func(string) bool
}

var inproc atomic.Pointer[sink]

// BecomeResident is called when a resident server starts. It ends the process
// recorder of this process (no sampler, no line at exit) and, when the statistics
// are on, starts the writer of the in-process lines. known reports the catalog words.
func BecomeResident(program, version string, known func(string) bool) {
	if r := current.Swap(nil); r != nil {
		r.sampler.Stop()
	}
	if !SwitchedOn() {
		return
	}
	dir, err := Folder()
	if err != nil {
		return
	}
	s := &sink{
		ch: make(chan inprocItem, inprocQueue), stop: make(chan struct{}), done: make(chan struct{}),
		dir: dir, program: program, version: version, known: known,
	}
	go s.run()
	inproc.Store(s)
}

// Inproc records one call that the resident server answered itself. args is the
// command line of the call; only its catalog words are kept, never its arguments
// (rule R10). exit is 0 for an answer, 1 for an answer that says the call failed.
// It never blocks: when the queue is full the line is dropped.
func Inproc(args []string, started time.Time, exit int) {
	s := inproc.Load()
	if s == nil {
		return
	}
	verb, options := shape(args, s.known)
	it := inprocItem{t: started, line: inprocLine{
		V: 1, T: started, Program: s.program, Version: s.version,
		Verb: verb, Options: options, Exit: exit, Ms: ms(time.Since(started)), Route: RouteInproc,
	}}
	select {
	case s.ch <- it:
	default:
	}
}

// EndResident flushes the queued lines; the server calls it when its stdin ends. The
// wait is bounded, so a slow disk never holds the exit. A killed server loses its queue.
func EndResident() {
	s := inproc.Swap(nil)
	if s == nil {
		return
	}
	close(s.stop)
	select {
	case <-s.done:
	case <-time.After(flushWait):
	}
}

func (s *sink) run() {
	defer close(s.done)
	var batch []inprocItem
	for {
		select {
		case it := <-s.ch:
			batch = append(batch[:0], it)
			batch = s.take(batch)
			s.write(batch)
		case <-s.stop:
			for {
				batch = s.take(batch[:0])
				if len(batch) == 0 {
					return
				}
				s.write(batch)
			}
		}
	}
}

// take moves the lines already queued into batch, up to inprocBatch of them.
func (s *sink) take(batch []inprocItem) []inprocItem {
	for len(batch) < inprocBatch {
		select {
		case it := <-s.ch:
			batch = append(batch, it)
		default:
			return batch
		}
	}
	return batch
}

// write appends the lines, one file open for each day.
func (s *sink) write(batch []inprocItem) {
	for i := 0; i < len(batch); {
		day := batch[i].t.Format("20060102")
		var lines [][]byte
		j := i
		for ; j < len(batch) && batch[j].t.Format("20060102") == day; j++ {
			data, err := json.Marshal(batch[j].line)
			if err == nil {
				lines = append(lines, append(data, '\n'))
			}
		}
		_ = appendLines(s.dir, batch[i].t, lines)
		i = j
	}
}
