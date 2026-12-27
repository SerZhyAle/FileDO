package main

import (
	"fmt"
	"math"
	"sync"
	"sync/atomic"
	"time"
)

type ProgressTracker struct {
	startTime      time.Time
	totalItems     int64
	currentItem    int64
	totalBytes     int64
	currentBytes   int64
	lastUpdate     time.Time
	updateInterval time.Duration
	// completionShown records that the line for reaching totalItems was
	// printed; see PrintProgress.
	completionShown bool
}

func NewProgressTracker(totalItems, totalBytes int64) *ProgressTracker {
	return &ProgressTracker{
		startTime:      time.Now(),
		totalItems:     totalItems,
		totalBytes:     totalBytes,
		lastUpdate:     time.Now(),
		updateInterval: time.Second,
	}
}

// NewProgressTrackerWithInterval creates a new progress tracker with custom update interval
func NewProgressTrackerWithInterval(totalItems, totalBytes int64, interval time.Duration) *ProgressTracker {
	return &ProgressTracker{
		startTime:      time.Now(),
		totalItems:     totalItems,
		totalBytes:     totalBytes,
		lastUpdate:     time.Now(),
		updateInterval: interval,
	}
}

// SetUpdateInterval changes the update interval
func (pt *ProgressTracker) SetUpdateInterval(interval time.Duration) {
	pt.updateInterval = interval
}

func (pt *ProgressTracker) Update(itemsDone, bytesDone int64) {
	pt.currentItem = itemsDone
	pt.currentBytes = bytesDone
}

func (pt *ProgressTracker) ShouldUpdate() bool {
	return time.Since(pt.lastUpdate) >= pt.updateInterval
}

// GetTimeSinceLastUpdate returns time since last update
func (pt *ProgressTracker) GetTimeSinceLastUpdate() time.Duration {
	return time.Since(pt.lastUpdate)
}

func (pt *ProgressTracker) GetETA() time.Duration {
	if pt.currentItem == 0 {
		return 0
	}

	elapsed := time.Since(pt.startTime)
	itemsRemaining := pt.totalItems - pt.currentItem

	if itemsRemaining <= 0 {
		return 0
	}

	avgTimePerItem := elapsed / time.Duration(pt.currentItem)
	return avgTimePerItem * time.Duration(itemsRemaining)
}

func (pt *ProgressTracker) GetCurrentSpeed() float64 {
	if pt.currentBytes == 0 {
		return 0
	}

	elapsed := time.Since(pt.startTime)
	if elapsed.Seconds() <= 0 {
		return 0
	}

	return float64(pt.currentBytes) / (1024 * 1024) / elapsed.Seconds()
}

func (pt *ProgressTracker) PrintProgress(operation string) {
	// The throttle holds, with one exception: the first time the count
	// reaches its total, so the bar ends on its last value. Only the first
	// time - a total that is an estimate (the container's chunk count) can be
	// passed by every later call, and each of those used to print a line and
	// emit an event, unthrottled (AUD-29-F4).
	if !pt.ShouldUpdate() && (pt.currentItem < pt.totalItems || pt.completionShown) {
		return
	}
	if pt.currentItem >= pt.totalItems {
		pt.completionShown = true
	}

	pt.lastUpdate = time.Now()

	speedMBps := pt.GetCurrentSpeed()
	eta := pt.GetETA()
	gbProcessed := float64(pt.currentBytes) / (1024 * 1024 * 1024)

	var etaStr string
	if eta > 0 && pt.currentItem < pt.totalItems {
		etaStr = "ETA: " + formatETA(eta)
	} else {
		etaStr = "ETA: --"
	}

	progressf("%s: %d/%d (%6.1f MB/s) - %6.2f GB %s\r",
		operation, pt.currentItem, pt.totalItems, speedMBps, gbProcessed, etaStr)

	// The same tick, on the machine channel. Every long loop in the program -
	// fill, the capacity test, pack and unpack - already draws its bar through
	// this tracker, so wiring the `progress` event here is what gives them all
	// one without thirteen call sites drifting apart. It sits after the
	// throttle above on purpose: the console line and the event are the same
	// beat (CLI-EVENT-STREAM rule 7; speedBps is bytes per second, which is
	// what the contract names, not the megabytes the console line shows).
	left, ok := pt.SecondsLeft()
	if !ok {
		left = -1
	}
	emitProgressEventLeft(pt.currentItem, pt.totalItems, pt.currentBytes, pt.totalBytes,
		speedMBps*1024*1024, left, operation, nil, 0)
}

// SecondsLeft is the tracker's own estimate of the rest of the run, in whole
// seconds (CLI-EVENT-STREAM rule 19). It has grounds only with a known total
// and something already done: bytes when the total size is known, else items.
// Reaching the total is 0. ok is false when there are no grounds.
func (pt *ProgressTracker) SecondsLeft() (float64, bool) {
	if pt.totalItems <= 0 && pt.totalBytes <= 0 {
		return 0, false
	}
	itemsDone := pt.totalItems <= 0 || pt.currentItem >= pt.totalItems
	bytesDone := pt.totalBytes <= 0 || pt.currentBytes >= pt.totalBytes
	if itemsDone && bytesDone {
		return 0, true
	}
	elapsed := time.Since(pt.startTime).Seconds()
	if elapsed <= 0 {
		return 0, false
	}
	var left float64
	switch {
	case pt.totalBytes > 0 && pt.currentBytes > 0:
		left = float64(pt.totalBytes-pt.currentBytes) / (float64(pt.currentBytes) / elapsed)
	case pt.totalItems > 0 && pt.currentItem > 0:
		left = float64(pt.totalItems-pt.currentItem) / (float64(pt.currentItem) / elapsed)
	default:
		return 0, false
	}
	if left < 0 {
		left = 0
	}
	return math.Ceil(left), true
}

// jobProgressInterval is how often a jobProgress writes a `progress` event
// between its forced first and last ones; tests set it to zero.
var jobProgressInterval = time.Second

// jobProgress writes the CLI-EVENT-STREAM `progress` event, time left
// included, for verbs that draw their own console line or none - the copy
// family, move, delete, offload, mirror, compare and check-duplicates
// (FILEDO-0412). It runs on the shared ProgressTracker, never beside it, and
// prints nothing: the console stays as each verb draws it. Every method is
// safe on a nil receiver and from several goroutines; with no events file
// open startJobProgress returns nil and the rest costs one nil check.
type jobProgress struct {
	mu          sync.Mutex
	pt          *ProgressTracker
	message     string
	totalsFinal bool
	files       progressFiles // per-file entries; empty unless a producer lists them
}

// startJobProgress opens the stream for one run and writes its first event.
func startJobProgress(message string, totalItems, totalBytes int64) *jobProgress {
	if globalEventManager == nil {
		return nil
	}
	j := &jobProgress{
		pt:          NewProgressTrackerWithInterval(totalItems, totalBytes, jobProgressInterval),
		message:     message,
		totalsFinal: true,
	}
	j.emit(true)
	return j
}

// SetTotals changes the totals. final=false says the walk is still finding
// them: such an event carries no time left (rule 19 - no grounds).
func (j *jobProgress) SetTotals(totalItems, totalBytes int64, final bool) {
	if j == nil {
		return
	}
	j.mu.Lock()
	j.pt.totalItems, j.pt.totalBytes, j.totalsFinal = totalItems, totalBytes, final
	j.mu.Unlock()
}

// Stage starts a new phase with its own message and totals: the counts, the
// speed and the time left start again from zero, so each phase's done count
// only grows under its own message.
func (j *jobProgress) Stage(message string, totalItems, totalBytes int64) {
	if j == nil {
		return
	}
	j.mu.Lock()
	defer j.mu.Unlock()
	j.message, j.totalsFinal = message, true
	j.pt.totalItems, j.pt.totalBytes = totalItems, totalBytes
	j.pt.currentItem, j.pt.currentBytes = 0, 0
	j.pt.startTime = time.Now()
	j.emit(true)
}

// Step records the done counts and writes an event once the interval passed.
func (j *jobProgress) Step(doneItems, doneBytes int64) {
	if j == nil {
		return
	}
	j.mu.Lock()
	defer j.mu.Unlock()
	j.pt.Update(doneItems, doneBytes)
	j.emit(false)
}

// Advance adds to the done counts - for workers that finish items in any
// order - and writes an event once the interval passed.
func (j *jobProgress) Advance(items, bytes int64) {
	if j == nil {
		return
	}
	j.mu.Lock()
	defer j.mu.Unlock()
	j.pt.Update(j.pt.currentItem+items, j.pt.currentBytes+bytes)
	j.emit(false)
}

// Done writes the last event with the counts reached so far.
func (j *jobProgress) Done() {
	if j == nil {
		return
	}
	j.mu.Lock()
	defer j.mu.Unlock()
	j.emit(true)
}

// Finish writes the last event with the final counts, whatever the interval.
func (j *jobProgress) Finish(doneItems, doneBytes int64) {
	if j == nil {
		return
	}
	j.mu.Lock()
	defer j.mu.Unlock()
	j.pt.Update(doneItems, doneBytes)
	j.emit(true)
}

// emit runs under j.mu, or before j is shared.
func (j *jobProgress) emit(force bool) {
	if !force && !j.pt.ShouldUpdate() {
		return
	}
	j.pt.lastUpdate = time.Now()
	left := -1.0
	if j.totalsFinal {
		if l, ok := j.pt.SecondsLeft(); ok {
			left = l
		}
	}
	files, omitted := j.files.take()
	emitProgressEventLeft(j.pt.currentItem, j.pt.totalItems, j.pt.currentBytes, j.pt.totalBytes,
		j.pt.GetCurrentSpeed()*1024*1024, left, j.message, files, omitted)
}

// maxProgressFiles bounds `progress.data.files`; the rest of the entries is
// counted in filesOmitted (CLI-EVENT-STREAM rule 20).
const maxProgressFiles = 100

// progressFiles holds what the next `progress` event says about single files:
// the ones being copied and the ones that ended since the previous event.
type progressFiles struct {
	mu      sync.Mutex
	active  []*fileProgress
	ended   []progressFile // at most maxProgressFiles
	omitted int            // endings the next event leaves out
}

// fileProgress is one file being copied. Every method is safe on nil, which is
// what a run without an events file has.
type fileProgress struct {
	table  *progressFiles
	name   string
	total  int64
	done   atomic.Int64
	hidden bool // rule 13: the name is a value the product hides
}

func (t *progressFiles) newFile(name string, total int64) *fileProgress {
	return &fileProgress{table: t, name: name, total: total, hidden: redactCredentialText(name) != name}
}

// start lists a file as being copied until end or drop.
func (t *progressFiles) start(name string, total int64) *fileProgress {
	f := t.newFile(name, total)
	t.mu.Lock()
	defer t.mu.Unlock()
	t.active = append(t.active, f)
	return f
}

// uncopied lists a file that ended without ever being copied.
func (t *progressFiles) uncopied(name string, total int64, state string) {
	f := t.newFile(name, total)
	t.mu.Lock()
	defer t.mu.Unlock()
	t.addEnded(f, state)
}

// addEnded runs under t.mu.
func (t *progressFiles) addEnded(f *fileProgress, state string) {
	if f.hidden || len(t.ended) >= maxProgressFiles {
		t.omitted++
		return
	}
	t.ended = append(t.ended, f.entry(state))
}

// remove runs under t.mu.
func (t *progressFiles) remove(f *fileProgress) {
	for i, a := range t.active {
		if a == f {
			t.active = append(t.active[:i], t.active[i+1:]...)
			return
		}
	}
}

func (f *fileProgress) entry(state string) progressFile {
	done := f.done.Load()
	if f.total > 0 && done > f.total {
		done = f.total
	}
	return progressFile{Name: f.name, DoneBytes: done, TotalBytes: f.total, State: state}
}

// advance adds bytes copied.
func (f *fileProgress) advance(n int64) {
	if f != nil {
		f.done.Add(n)
	}
}

// end gives the file its one ending. A file that is done has size bytes.
func (f *fileProgress) end(state string, size int64) {
	if f == nil {
		return
	}
	t := f.table
	t.mu.Lock()
	defer t.mu.Unlock()
	t.remove(f)
	if state == "done" {
		f.total = size
		f.done.Store(size)
	}
	t.addEnded(f, state)
}

// drop takes a file off the list without an ending: the run was stopped, or a
// later attempt of the same run reports it.
func (f *fileProgress) drop() {
	if f == nil {
		return
	}
	t := f.table
	t.mu.Lock()
	defer t.mu.Unlock()
	t.remove(f)
}

// take builds the list of one event and forgets the endings it covered.
func (t *progressFiles) take() ([]progressFile, int) {
	t.mu.Lock()
	defer t.mu.Unlock()
	omitted := t.omitted
	var out []progressFile
	for _, f := range t.active {
		if f.hidden || len(out) >= maxProgressFiles {
			omitted++
			continue
		}
		out = append(out, f.entry("copying"))
	}
	for _, e := range t.ended {
		if len(out) >= maxProgressFiles {
			omitted++
			continue
		}
		out = append(out, e)
	}
	t.ended, t.omitted = t.ended[:0], 0
	return out, omitted
}

// PrintProgressCustom prints custom progress format without ETA (for network operations)
func (pt *ProgressTracker) PrintProgressCustom(format string, args ...interface{}) {
	if !pt.ShouldUpdate() {
		return
	}

	pt.lastUpdate = time.Now()
	fmt.Printf(format, args...)
}

// ForceUpdate marks the tracker for immediate update
func (pt *ProgressTracker) ForceUpdate() {
	pt.lastUpdate = time.Now().Add(-pt.updateInterval)
}

func (pt *ProgressTracker) Finish(operation string) {
	elapsed := time.Since(pt.startTime)
	avgSpeedMBps := float64(pt.currentBytes) / (1024 * 1024) / elapsed.Seconds()
	gbProcessed := float64(pt.currentBytes) / (1024 * 1024 * 1024)

	fmt.Printf("\n\n%s Statistics:\n", operation)
	fmt.Printf("Items processed: %d\n", pt.currentItem)
	fmt.Printf("Total data: %.2f GB\n", gbProcessed)
	fmt.Printf("Total time: %s\n", formatDuration(elapsed))
	if elapsed.Seconds() > 0 {
		fmt.Printf("Average speed: %.2f MB/s\n", avgSpeedMBps)
	}
}
