package main

import (
	"runtime"
	"runtime/debug"
	"sync"
	"time"
)

// A short call over a folder of small files spent about a quarter of its time
// in garbage collection: with the saving target the first collection comes at
// 2 MB of heap and the next ones right after it (FILEDO-1124). So the first
// collection waits until the heap is about 64 MB. A run that gets there is a
// big one, and from then on it saves memory as before.

const (
	savingGCPercent    = 50               // the usual target of a FileDO process
	startGCPercent     = 1600             // of the runtime's 4 MB minimum heap: 64 MB
	sessionGCPercent   = 400              // active resident sessions (mcp, engine serve): ~16 MB first goal
	sessionGCIdleAfter = 10 * time.Minute // quiet time before a session returns to savingGCPercent
)

var startGC struct {
	sync.Mutex
	waiting bool
}

// gcSentinel is garbage from birth: its finalizer runs after the first collection.
type gcSentinel struct{ self *gcSentinel }

// deferFirstGC is for a process that answers one call and ends, not for one
// that stays (the disk server, the MCP server).
func deferFirstGC() {
	startGC.Lock()
	defer startGC.Unlock()
	startGC.waiting = true
	debug.SetGCPercent(startGCPercent)
	runtime.SetFinalizer(new(gcSentinel), func(*gcSentinel) { endDeferredGC() })
}

// endDeferredGC goes back to the saving target, once. Whoever sets a target of
// their own calls it first, so a late finalizer cannot undo that.
func endDeferredGC() {
	startGC.Lock()
	defer startGC.Unlock()
	if startGC.waiting {
		startGC.waiting = false
		debug.SetGCPercent(savingGCPercent)
	}
}

// sessionGC keeps a resident session (mcp, engine serve) on sessionGCPercent
// while requests arrive, and returns to savingGCPercent with a collection and
// memory release after idleAfter without activity (FILEDO-1700).
type sessionGC struct {
	mu        sync.Mutex
	idleAfter time.Duration
	setGC     func(int) int
	reclaim   func()
	active    bool
	stopped   bool
	gen       uint64
	timer     *time.Timer
}

func startSessionGC(idleAfter time.Duration) *sessionGC {
	return newSessionGC(idleAfter, debug.SetGCPercent, func() {
		runtime.GC()
		debug.FreeOSMemory()
	})
}

func newSessionGC(idleAfter time.Duration, setGC func(int) int, reclaim func()) *sessionGC {
	g := &sessionGC{
		idleAfter: idleAfter,
		setGC:     setGC,
		reclaim:   reclaim,
	}
	g.noteActivity()
	return g
}

func (g *sessionGC) noteActivity() {
	if g == nil {
		return
	}
	g.mu.Lock()
	defer g.mu.Unlock()
	if g.stopped {
		return
	}
	if !g.active {
		g.active = true
		if g.setGC != nil {
			g.setGC(sessionGCPercent)
		}
	}
	g.gen++
	if g.timer != nil {
		g.timer.Stop()
		g.timer = nil
	}
	if g.idleAfter > 0 {
		gen := g.gen
		g.timer = time.AfterFunc(g.idleAfter, func() { g.onIdle(gen) })
	}
}

func (g *sessionGC) onIdle(gen uint64) {
	g.mu.Lock()
	if g.stopped || !g.active || gen != g.gen {
		g.mu.Unlock()
		return
	}
	g.active = false
	g.timer = nil
	setGC := g.setGC
	reclaim := g.reclaim
	if setGC != nil {
		setGC(savingGCPercent)
	}
	g.mu.Unlock()
	if reclaim != nil {
		reclaim()
	}
}

func (g *sessionGC) stop() {
	if g == nil {
		return
	}
	g.mu.Lock()
	if g.stopped {
		g.mu.Unlock()
		return
	}
	g.stopped = true
	g.gen++
	if g.timer != nil {
		g.timer.Stop()
		g.timer = nil
	}
	wasActive := g.active
	g.active = false
	setGC := g.setGC
	if wasActive && setGC != nil {
		setGC(savingGCPercent)
	}
	g.mu.Unlock()
}
