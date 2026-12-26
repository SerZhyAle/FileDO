package diskfollow

import (
	"sync"
	"time"
)

// hold is the lock over the index: one changes it or many read it. Unlike
// sync.RWMutex the one that changed it can hand it to a number of readers at once,
// with no other change in between.
type hold struct {
	mu      sync.Mutex
	free    *sync.Cond // made by the first use
	writing bool
	readers int
	waiting int // callers that wait for their turn
	granted int // callers that waited and had it
}

func (h *hold) wait(until func() bool) {
	if h.free == nil {
		h.free = sync.NewCond(&h.mu)
	}
	if until() {
		return
	}
	h.waiting++
	for !until() {
		h.free.Wait()
	}
	h.waiting--
	h.granted++
	h.free.Broadcast()
}

// Yield lets those that wait now go first. The caller holds nothing.
func (h *hold) Yield() {
	h.mu.Lock()
	defer h.mu.Unlock()
	for until := h.granted + h.waiting; h.waiting > 0 && h.granted < until; {
		h.free.Wait()
	}
}

func (h *hold) wake() {
	if h.free != nil {
		h.free.Broadcast()
	}
}

// Lock takes the index to change it.
func (h *hold) Lock() {
	h.mu.Lock()
	defer h.mu.Unlock()
	h.wait(func() bool { return !h.writing && h.readers == 0 })
	h.writing = true
}

// Unlock gives back what Lock took.
func (h *hold) Unlock() { h.Share(0) }

// Share turns what Lock took into n readers, each of which ends with RUnlock.
func (h *hold) Share(n int) {
	h.mu.Lock()
	defer h.mu.Unlock()
	if !h.writing {
		panic("diskfollow: the index is not locked")
	}
	h.writing, h.readers = false, n
	h.wake()
}

// RLock takes the index to read it. It waits only for a change that is under way.
func (h *hold) RLock() {
	h.mu.Lock()
	defer h.mu.Unlock()
	h.wait(func() bool { return !h.writing })
	h.readers++
}

// more adds n readers to the caller's own.
func (h *hold) more(n int) {
	h.mu.Lock()
	defer h.mu.Unlock()
	h.readers += n
}

// RUnlock ends one reader.
func (h *hold) RUnlock() {
	h.mu.Lock()
	defer h.mu.Unlock()
	h.readers--
	if h.readers == 0 {
		h.wake()
	}
}

// batch is one catch-up and the questions that share it. They came before it read
// the journal, so what it finds is as new as each of them asks for.
type batch struct {
	scopes  []Scope
	waiting int  // questions that have not given up; guarded by askMu
	handed  bool // each of them has its hold; guarded by askMu
	done    chan struct{}
	err     error     // set before done closes; no question has a hold then
	asOf    time.Time // the journal was read to its end
}

// join adds a question to the next catch-up and starts one when there is none.
func (f *Follower) join(scope Scope) *batch {
	f.askMu.Lock()
	defer f.askMu.Unlock()
	b := f.next
	if b == nil {
		b = &batch{done: make(chan struct{})}
		f.next = b
		go f.serve(b)
	}
	b.scopes = append(b.scopes, scope)
	b.waiting++
	return b
}

// leave takes back a question that waited too long. It is false when the answer
// came at the same moment: the question then holds the index.
func (f *Follower) leave(b *batch) bool {
	f.askMu.Lock()
	defer f.askMu.Unlock()
	if !b.handed {
		b.waiting--
	}
	return !b.handed
}

// closed ends the time in which a question can join b, and returns the scopes of
// those that did.
func (f *Follower) closed(b *batch) []Scope {
	f.askMu.Lock()
	defer f.askMu.Unlock()
	if f.next == b {
		f.next = nil
	}
	return b.scopes
}

// reopened lets questions join b again, unless another batch has begun.
func (f *Follower) reopened(b *batch) {
	f.askMu.Lock()
	defer f.askMu.Unlock()
	if f.next == nil {
		f.next = b
	}
}

// hand is the number of questions that still wait; from now on none can leave.
func (f *Follower) hand(b *batch) int {
	f.askMu.Lock()
	defer f.askMu.Unlock()
	b.handed = true
	return b.waiting
}

// serve brings the index to the present for the questions of b and hands it to
// all of them.
func (f *Follower) serve(b *batch) {
	defer close(b.done)
	// Most questions find nothing new in the journal. They need no change, and so
	// do not wait for the answers that are being read.
	f.mu.RLock()
	scopes, asOf := f.closed(b), time.Now()
	if f.current(scopes) {
		b.asOf = asOf
		f.state.CompareAndSwap(int32(Behind), int32(Ready))
		f.mu.more(f.hand(b))
		f.mu.RUnlock()
		return
	}
	f.reopened(b)
	f.mu.RUnlock()

	f.mu.Lock()
	scopes = f.closed(b)
	b.err = f.catchUp(scopes...)
	b.asOf = time.Now()
	n := f.hand(b)
	if b.err != nil {
		n = 0
	}
	f.mu.Share(n)
}
