package main

import (
	"os"
	"path/filepath"
	"sync"
	"sync/atomic"
	"time"

	"filedo/fsx"
)

// sharedCopyJob is the one progress stream a many-source copy (FILEDO-0413)
// hands to the engines of its items, so fifty selected items are one job with
// one percent and one time left. nil outside such a copy; the items run one
// after another, so it needs no lock.
var sharedCopyJob *copyJobProgress

// copyJobCounts is what one engine knows about its own run.
type copyJobCounts struct {
	done, doneBytes       int64 // files a worker finished and the bytes copied
	total, totalBytes     int64 // files handed to the workers so far and their size
	skipped, skippedBytes int64 // files found and left out of the totals
}

func (a copyJobCounts) plus(b copyJobCounts) copyJobCounts {
	return copyJobCounts{
		a.done + b.done, a.doneBytes + b.doneBytes,
		a.total + b.total, a.totalBytes + b.totalBytes,
		a.skipped + b.skipped, a.skippedBytes + b.skippedBytes,
	}
}

// copyJobProgress is the `progress` stream of one copy command. The engines
// copy while they walk, so their own totals stay a few files ahead of the
// copying: a percent from them reads 98 from the first second and there are
// never grounds for a time left (FILEDO-0382). With an events file open a
// second walk therefore counts the sources beside the copying; until it is
// through the events carry no time left (CLI-EVENT-STREAM rule 19). The
// console line and the copying itself do not depend on it.
type copyJobProgress struct {
	files, bytes atomic.Int64 // counted so far
	counted      atomic.Bool  // the count saw every source
	quit         atomic.Bool
	walked       chan struct{} // closed when the count ended; nil without one

	mu   sync.Mutex
	job  *jobProgress
	list bool          // several items share this stream
	base copyJobCounts // the items of a list that are over
}

// openCopyJob opens the stream, or hands out the one the list already has.
// Without an events file it is nil, and every method is safe on nil. sources
// are the paths to count; none when the caller knows its totals itself.
func openCopyJob(message string, sources ...string) *copyJobProgress {
	if sharedCopyJob != nil {
		return sharedCopyJob
	}
	job := startJobProgress(message, 0, 0)
	if job == nil {
		return nil
	}
	c := &copyJobProgress{job: job}
	if len(sources) > 0 {
		c.walked = make(chan struct{})
		go c.count(sources, copyExcludes)
	}
	return c
}

// openCopyListJob opens the stream of a many-source copy over its items.
func openCopyListJob(message string, sources []string) *copyJobProgress {
	c := openCopyJob(message, sources...)
	if c != nil {
		c.list = true
	}
	return c
}

// count adds up the files the engines will find: the same exclusions, links
// followed the same way, half-copied leftovers left out. An unreadable entry
// is the copy's to report, not the count's.
func (c *copyJobProgress) count(sources []string, filter *copyExcludeFilter) {
	defer close(c.walked)
	for _, root := range sources {
		_ = fsx.Walk(root, func(path string, info os.FileInfo, err error) error {
			if c.quit.Load() {
				return filepath.SkipAll
			}
			if fsx.WindowsOwn(root, path) {
				if info == nil || info.IsDir() {
					return filepath.SkipDir
				}
				return nil
			}
			if err != nil || info == nil {
				return nil
			}
			rel, rerr := fsx.Rel(root, path)
			if rerr != nil {
				return nil
			}
			if info.IsDir() {
				if !filter.empty() && filter.matchesDir(info.Name(), rel) {
					return filepath.SkipDir
				}
				return nil
			}
			if path == root {
				rel = info.Name()
			}
			if !filter.empty() && filter.matchesFile(info.Name(), rel) {
				return nil
			}
			if info.Mode()&os.ModeSymlink != 0 {
				if info, err = os.Stat(path); err != nil {
					return nil
				}
			}
			if !info.Mode().IsRegular() || isPartialName(filepath.Base(path)) {
				return nil
			}
			c.files.Add(1)
			c.bytes.Add(info.Size())
			return nil
		})
		if c.quit.Load() {
			return
		}
	}
	c.counted.Store(true)
}

// totals are the best known ones: the count less what was found and skipped,
// never below what the engines already took on. It runs under c.mu.
func (c *copyJobProgress) totals(n copyJobCounts) (files, bytes int64, final bool) {
	final = c.counted.Load()
	return max(c.files.Load()-n.skipped, n.total), max(c.bytes.Load()-n.skippedBytes, n.totalBytes), final
}

// Step reports the counts of the item being copied. They are read under the
// stream's lock: a worker that read them first and wrote its event last would
// make the done count go back. known says the engine has seen its whole
// source, which settles the totals of a copy of one item.
func (c *copyJobProgress) Step(item func() copyJobCounts, known bool) {
	if c == nil {
		return
	}
	c.mu.Lock()
	defer c.mu.Unlock()
	c.step(item(), known)
}

// step runs under c.mu.
func (c *copyJobProgress) step(item copyJobCounts, known bool) {
	n := c.base.plus(item)
	files, bytes, final := c.totals(n)
	if known && !c.list {
		files, bytes, final = n.total, n.totalBytes, true
	}
	if !final {
		// The count still grows: a percent of it would fall back as it does, so
		// the total is unknown until the count ends (CLI-EVENT-STREAM rule 7).
		files, bytes = 0, 0
	}
	c.job.SetTotals(files, bytes, final)
	c.job.Step(n.done, n.doneBytes)
}

// Finish ends the engine's part: the whole stream for a copy of one item, one
// more finished item for a list.
func (c *copyJobProgress) Finish(item copyJobCounts) {
	if c == nil {
		return
	}
	if !c.list {
		c.end(item)
		return
	}
	c.mu.Lock()
	defer c.mu.Unlock()
	c.base = c.base.plus(item)
	c.step(copyJobCounts{}, false)
}

// Close writes the last event of a list.
func (c *copyJobProgress) Close() {
	if c == nil {
		return
	}
	c.end(copyJobCounts{})
}

// end stops the count and writes the last event. A run that went through
// reports what it took on; a stopped one keeps the whole job as the total, so
// its percent says how far it got, and has no time left.
func (c *copyJobProgress) end(item copyJobCounts) {
	c.quit.Store(true)
	if c.walked != nil {
		select {
		case <-c.walked:
		case <-time.After(time.Second): // a share that does not answer
		}
	}
	c.mu.Lock()
	defer c.mu.Unlock()
	n := c.base.plus(item)
	files, bytes, final := n.total, n.totalBytes, true
	if runStopRequested() {
		files, bytes, _ = c.totals(n)
		final = false
	}
	c.job.SetTotals(files, bytes, final)
	c.job.Finish(n.done, n.doneBytes)
}
