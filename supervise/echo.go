package supervise

import (
	"io"
	"reflect"
	"sync"
	"sync/atomic"
	"time"
)

const (
	// echoQueueChunks bounds how many copied output chunks may wait for a slow echo writer.
	echoQueueChunks = 64
	// echoFlushGrace bounds how long Run waits for queued echo chunks to flush after pipes drain or seal.
	echoFlushGrace = 200 * time.Millisecond
)

// sameEchoWriter reports whether a and b refer to the same non-nil writer without panicking on
// uncomparable dynamic types.
func sameEchoWriter(a, b io.Writer) bool {
	if a == nil || b == nil {
		return false
	}
	ta, tb := reflect.TypeOf(a), reflect.TypeOf(b)
	return ta == tb && ta.Comparable() && a == b
}

// liveEcho forwards copied output chunks to an io.Writer on a single background goroutine so a slow,
// paused, or failing console never stalls pipe draining or log writing.
type liveEcho struct {
	w        io.Writer
	ch       chan []byte
	done     chan struct{}
	stopped  atomic.Bool // fast path: true once sealed, closed, or after a write error
	timedOut atomic.Bool // set when close exceeds grace so an unblocked write skips stale chunks

	mu     sync.Mutex
	sealed bool
	closed bool
}

func newLiveEcho(w io.Writer) *liveEcho {
	if w == nil {
		return nil
	}
	e := &liveEcho{
		w:    w,
		ch:   make(chan []byte, echoQueueChunks),
		done: make(chan struct{}),
	}
	go e.run()
	return e
}

func (e *liveEcho) run() {
	defer close(e.done)
	for chunk := range e.ch {
		if e.timedOut.Load() {
			return
		}
		n, err := e.w.Write(chunk)
		if err != nil || n != len(chunk) {
			e.stopped.Store(true)
			return
		}
	}
}

// enqueue copies p and hands it to the writer goroutine without blocking. If the queue is full or
// the echoer is sealed, closed, or failed, the chunk is dropped silently.
func (e *liveEcho) enqueue(p []byte) {
	if e == nil || len(p) == 0 || e.stopped.Load() {
		return
	}
	cp := make([]byte, len(p))
	copy(cp, p)
	e.mu.Lock()
	if !e.closed && !e.sealed && !e.stopped.Load() {
		select {
		case e.ch <- cp:
		default:
		}
	}
	e.mu.Unlock()
}

// seal stops accepting new chunks while allowing chunks already queued to flush on close.
func (e *liveEcho) seal() {
	if e == nil {
		return
	}
	e.stopped.Store(true)
	e.mu.Lock()
	e.sealed = true
	e.mu.Unlock()
}

// close stops accepting new chunks and waits up to grace for queued chunks to reach the writer.
func (e *liveEcho) close(grace time.Duration) {
	if e == nil {
		return
	}
	e.stopped.Store(true)
	e.mu.Lock()
	if !e.closed {
		e.closed = true
		close(e.ch)
	}
	e.mu.Unlock()

	if grace <= 0 {
		select {
		case <-e.done:
		default:
			e.timedOut.Store(true)
		}
		return
	}
	timer := time.NewTimer(grace)
	defer timer.Stop()
	select {
	case <-e.done:
	case <-timer.C:
		e.timedOut.Store(true)
	}
}
