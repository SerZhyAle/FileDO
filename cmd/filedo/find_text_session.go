//go:build windows

package main

import (
	"errors"
	"io/fs"
	"os"
	"strings"
	"sync/atomic"
	"syscall"
	"time"
)

// `find-text` of a small local folder or file, answered inside a resident process (`filedo mcp`,
// `filedo engine serve`) without a child (FILEDO-1998). The search is the command's own (searchFindText); what differs
// is the host: where the paths come from, who says stop, how much may be read and where the answer goes.
//
// Only a complete success is answered here. A missing, unreadable, online-only, remote, linked or drive-root target,
// anything over the bounds, an option that writes or unpacks, every error and every panic go to a child, so those
// answers are the command's own and a stuck read can be killed.

// findTextHost is where one search takes its world from and gives its answer to.
type findTextHost struct {
	resolve func(raw string) (string, error)
	readDir func(dir string) ([]os.DirEntry, error)
	stopped func() bool
	number  func(key string, value interface{})
	data    func(key string, value interface{})
	// console is false for a caller that takes numbers and data only: no text, no events, no progress.
	console bool
	// memory is the bytes of files the parallel readers may hold at once.
	memory func() int64
	budget *findTextBudget // nil: the search has no bound
}

// findTextCommandHost is the command: the state of this process.
func findTextCommandHost() *findTextHost {
	return &findTextHost{resolve: normalizeInspectTarget, readDir: inspectReadDir, stopped: inspectStopped, number: runNumber,
		data: runData, console: true, memory: func() int64 { return scaledByteLimit(64<<20, 256<<20, 16<<20) }}
}

func (h *findTextHost) eventsOf(hits []findTextMatch) []findTextMatch {
	if !h.console {
		return nil
	}
	return hits
}

// findTextLimits bound one search inside a resident process; a test lowers them. They keep the growth of its heap
// small and the answer short; a larger search is a child's.
type findTextLimits struct {
	entries, bytes, file, hits int64
}

var sessionFindLimits = findTextLimits{entries: 4000, bytes: 16 << 20, file: 4 << 20, hits: 5000}

// sessionFindCancelPoll is how often a running search is asked about its caller.
const sessionFindCancelPoll = 10 * time.Millisecond

var errFindTextLeftToChild = errors.New("the search is left to a child")

// findTextBudget counts what a bounded search takes. Once over, or once something only a child may judge was met, the
// search ends and its answer is dropped. A nil budget bounds nothing.
type findTextBudget struct {
	limits               findTextLimits
	entries, bytes, hits atomic.Int64
	over                 atomic.Bool
}

func (b *findTextBudget) giveUp() {
	if b != nil {
		b.over.Store(true)
	}
}

func (b *findTextBudget) gaveUp() bool { return b != nil && b.over.Load() }

func (b *findTextBudget) within(sum *atomic.Int64, add, limit int64) bool {
	if sum.Add(add) > limit {
		b.over.Store(true)
	}
	return !b.over.Load()
}

func (b *findTextBudget) takeEntries(n int) bool {
	return b == nil || b.within(&b.entries, int64(n), b.limits.entries)
}

func (b *findTextBudget) takeHits(n int) bool {
	return b == nil || b.within(&b.hits, int64(n), b.limits.hits)
}

func (b *findTextBudget) takeFile(size int64) bool {
	if b != nil && size > b.limits.file {
		b.over.Store(true)
	}
	return b == nil || b.within(&b.bytes, size, b.limits.bytes)
}

// leaves reports a file whose content is not on this computer: reading it may wait for the network.
func (b *findTextBudget) leaves(fi fs.FileInfo) bool {
	if b == nil {
		return false
	}
	if d, ok := fi.Sys().(*syscall.Win32FileAttributeData); ok && d.FileAttributes&sessionRemoteContent != 0 {
		b.over.Store(true)
		return true
	}
	return false
}

// catch, deferred, keeps a panic of a bounded search inside the call: a child meets it again and reports it. The
// command (a nil budget) panics as before.
func (b *findTextBudget) catch() {
	if b == nil {
		return
	}
	if recover() != nil {
		b.over.Store(true)
	}
}

// findTextPatternNamed reports a pattern given by its option. The positional form asks the disk what the last word is,
// from the current folder of the process, so only a child may read it.
func findTextPatternNamed(args []string) bool {
	for _, a := range args {
		if a == "--" {
			break
		}
		switch key, _, _ := splitFlagToken(a); key {
		case "--pattern", "-pattern", "--query", "-query", "--text", "-text":
			return true
		}
	}
	return false
}

// sessionFindTarget is the folder or file a child started in workDir would search, when the resident process may
// search it itself, and whether it is one file.
func sessionFindTarget(raw, workDir string) (path string, file, ok bool) {
	p, ok := sessionPath(raw, workDir)
	if !ok || len(strings.TrimRight(p, `\`)) <= 2 {
		return "", false, false // the files Windows keeps in a drive root are recorded by the run itself
	}
	if plainLocalFolder(p) {
		return p, false, true
	}
	if _, ok := sessionLocalFile(p); ok {
		return p, true, true
	}
	return "", false, false
}

// sessionFindText answers `find-text <args>` as a child run with no history does.
func sessionFindText(args []string, workDir string, cancelled func() bool) (ans machineAnswer, answered, wasStopped bool) {
	defer leaveToChild(&ans, &answered, &wasStopped)
	startedAt := time.Now()
	child := func() (machineAnswer, bool, bool) { return machineAnswer{}, false, false }

	if !findTextPatternNamed(args) {
		return child()
	}
	o, err := parseFindTextArgs(args, inspectNow())
	if err != nil || o.listOut != "" || o.inArchive {
		return child()
	}
	paths := make(map[string]string, len(o.targets))
	oneFile := false
	for _, raw := range o.targets {
		path, file, ok := sessionFindTarget(raw, workDir)
		if !ok {
			return child()
		}
		paths[raw], oneFile = path, file && len(o.targets) == 1
	}
	if cancelled() {
		return machineAnswer{}, true, true
	}

	// The search runs beside this function, so that a cancel is answered at once, as a killed child's is. What is left
	// of it ends at its next look at stopped, within the bounds.
	var abandoned atomic.Bool
	numbers, data := map[string]interface{}{}, map[string]interface{}{}
	budget := &findTextBudget{limits: sessionFindLimits}
	host := &findTextHost{
		resolve: func(raw string) (string, error) { return paths[raw], nil },
		// One folder is read no further than the entry bound, so a huge one is never held whole.
		readDir: func(dir string) ([]os.DirEntry, error) { return readFolderBounded(dir, int(budget.limits.entries)) },
		stopped: abandoned.Load,
		number:  func(key string, value interface{}) { numbers[key] = value },
		data:    func(key string, value interface{}) { data[key] = value },
		memory:  func() int64 { return 32 << 20 },
		budget:  budget,
	}
	done := make(chan error, 1)
	go func() {
		defer func() {
			if recover() != nil {
				done <- errFindTextLeftToChild
			}
		}()
		done <- searchFindText(o, host)
	}()
	tick := time.NewTicker(sessionFindCancelPoll)
	defer tick.Stop()
	for waiting := true; waiting; {
		select {
		case err = <-done:
			waiting = false
		case <-tick.C:
		}
		if cancelled() {
			abandoned.Store(true)
			return machineAnswer{}, true, true
		}
	}
	if err != nil || budget.gaveUp() {
		return child()
	}
	// Which matches --max-matches keeps of several files read at once is not fixed.
	if cut, _ := data["truncated"].(bool); cut && !oneFile && o.maxMatches > 0 && !o.paged && !o.countOnly && o.maxAnswerBytes == 0 {
		return child()
	}
	return sessionDone("find-text", startedAt, numbers, data), true, false
}
