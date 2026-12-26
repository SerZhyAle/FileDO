package main

import (
	"runtime"
	"runtime/debug"
	"sync"
)

// A short call over a folder of small files spent about a quarter of its time
// in garbage collection: with the saving target the first collection comes at
// 2 MB of heap and the next ones right after it (FILEDO-1124). So the first
// collection waits until the heap is about 64 MB. A run that gets there is a
// big one, and from then on it saves memory as before.

const (
	savingGCPercent = 50   // the usual target of a FileDO process
	startGCPercent  = 1600 // of the runtime's 4 MB minimum heap: 64 MB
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
