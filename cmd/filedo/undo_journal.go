//go:build windows

package main

import (
	"bufio"
	"bytes"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"sort"
	"strconv"
	"strings"
	"sync"
	"sync/atomic"
	"time"

	"filedo/callstat"
	"filedo/fsx"
	"filedo/statedir"

	"golang.org/x/sys/windows"
)

// Crash-safe write-ahead journal for undoable replace, move and delete runs (FILEDO-0299).

const (
	undoJournalHeader    = "header"
	undoJournalEntry     = "entry"
	undoJournalFinish    = "finish"
	undoJournalUndoEntry = "undo_entry"
	undoJournalUndoDone  = "undo_done"
)

const (
	undoPhaseIntent   = "intent"
	undoPhaseRecycled = "recycled"
	undoPhaseCopied   = "copied"
	undoPhaseDone     = "done"
	undoPhaseAborted  = "aborted"
)

const (
	undoOpDelete      = "delete"
	undoOpDeleteDir   = "delete_dir"
	undoOpMove        = "move"
	undoOpMoveReplace = "move_replace"
	undoOpMoveCross   = "move_cross"
	undoOpReplace     = "replace"
	undoOpCreate      = "create"
	undoOpCreateDir   = "create_dir"
	undoOpChildRun    = "child_run"
	undoOpRemoveDir   = "remove_dir" // an emptied source folder of a cross-volume move
	// undoOpSetMeta records the attributes and dates an attrib or touch run
	// changed in place; undo writes the old values back (FILEDO-0398).
	undoOpSetMeta = "set_meta"
	// undoOpCreateLink is a junction or symbolic link the link verb made: Dst
	// is the link, Src its target; undo removes the link only (FILEDO-1049).
	undoOpCreateLink = "create_link"
	// undoOpDeleteLink is a junction or symbolic link delete removed: Src is
	// the link, Dst its target as written, Mark its reparse data; undo makes
	// the link again (FILEDO-1361).
	undoOpDeleteLink = "delete_link"
	// undoOpUnblock is a download mark the unblock verb removed: Mark holds the
	// bytes of the stream, which are private and never printed (FILEDO-1048).
	undoOpUnblock = "unblock"
	// undoOpDeleteTask is a scheduled task `task remove` deleted: Src is its
	// path, TaskXML its registration; undo registers it again (FILEDO-1500).
	undoOpDeleteTask = "delete_task"
	// undoOpCreateTask is a task `task register` made: TaskXML is what the
	// scheduler read back; undo removes the task only while it still reads so.
	// undoOpReplaceTask is one `--replace` overwrote: TaskXML is the old
	// registration, NewTaskXML the new one (FILEDO-1501).
	undoOpCreateTask  = "create_task"
	undoOpReplaceTask = "replace_task"
)

type undoJournalLine struct {
	Kind string `json:"kind"`

	// Header fields
	RunID        int64     `json:"runId,omitempty"`
	Operation    string    `json:"operation,omitempty"`
	CreatedAt    time.Time `json:"createdAt,omitzero"`
	Summary      string    `json:"summary,omitempty"`
	Undoable     bool      `json:"undoable,omitempty"`
	Storage      string    `json:"storage,omitempty"`
	PlannedFiles int64     `json:"plannedFiles,omitempty"`
	PlannedBytes int64     `json:"plannedBytes,omitempty"`

	// Entry fields
	Seq            int    `json:"seq,omitempty"`
	Op             string `json:"op,omitempty"`
	Phase          string `json:"phase,omitempty"`
	Src            string `json:"src,omitempty"`
	Dst            string `json:"dst,omitempty"`
	IsDir          bool   `json:"isDir,omitempty"`
	Size           int64  `json:"size,omitempty"`
	Mtime          string `json:"mtime,omitempty"`
	Mode           uint32 `json:"mode,omitempty"`
	FileCount      int64  `json:"fileCount,omitempty"`
	VolumeRoot     string `json:"volumeRoot,omitempty"`
	RecycleInfo    string `json:"recycleInfo,omitempty"`
	RecycleData    string `json:"recycleData,omitempty"`
	DstVolumeRoot  string `json:"dstVolumeRoot,omitempty"`
	DstRecycleInfo string `json:"dstRecycleInfo,omitempty"`
	DstRecycleData string `json:"dstRecycleData,omitempty"`
	CopyBack       bool   `json:"copyBack,omitempty"` // move_cross: the original is deleted, undo copies it back
	NewSize        int64  `json:"newSize,omitempty"`
	NewMtime       string `json:"newMtime,omitempty"`
	NewSha256      string `json:"newSha256,omitempty"`
	PlannedData    string `json:"plannedData,omitempty"` // intent only: the bin file the old version will become
	PartialPath    string `json:"partialPath,omitempty"` // intent only: unique staged partial owned by this run
	EmptyMtime     string `json:"emptyMtime,omitempty"`  // create: an empty file of this time was there and was filled
	ChildRunID     int64  `json:"childRunId,omitempty"`
	Attrs          uint32 `json:"attrs,omitempty"`
	NewAttrs       uint32 `json:"newAttrs,omitempty"`
	Ctime          string `json:"ctime,omitempty"`
	Atime          string `json:"atime,omitempty"`
	LinkKind       string `json:"linkKind,omitempty"`
	Mark           []byte `json:"mark,omitempty"`
	TaskXML        string `json:"taskXml,omitempty"`    // task ops: the registration XML
	NewTaskXML     string `json:"newTaskXml,omitempty"` // replace_task: the XML that took its place

	// Finish fields
	FinishedAt     time.Time `json:"finishedAt,omitzero"`
	Status         string    `json:"status,omitempty"`
	AffectedFiles  int64     `json:"affectedFiles,omitempty"`
	AffectedBytes  int64     `json:"affectedBytes,omitempty"`
	DisplacedBytes int64     `json:"displacedBytes,omitempty"`

	// Undo fields
	UndoStatus string    `json:"undoStatus,omitempty"`
	Reason     string    `json:"reason,omitempty"`
	UndoneAt   time.Time `json:"undoneAt,omitzero"`
	Restored   int       `json:"restored,omitempty"`
	Conflicts  int       `json:"conflicts,omitempty"`
	Lost       int       `json:"lost,omitempty"`
	Failed     int       `json:"failed,omitempty"`
}

type undoRunHeader struct {
	RunID        int64     `json:"runId"`
	Operation    string    `json:"operation"`
	CreatedAt    time.Time `json:"createdAt"`
	Summary      string    `json:"summary"`
	Undoable     bool      `json:"undoable"`
	Storage      string    `json:"storage"`
	PlannedFiles int64     `json:"plannedFiles"`
	PlannedBytes int64     `json:"plannedBytes"`
}

type undoEntryState struct {
	Seq            int
	Op             string
	Phase          string
	Src            string
	Dst            string
	IsDir          bool
	Size           int64
	Mtime          time.Time
	Mode           uint32
	FileCount      int64
	VolumeRoot     string
	RecycleInfo    string
	RecycleData    string
	DstVolumeRoot  string
	DstRecycleInfo string
	DstRecycleData string
	CopyBack       bool
	NewSize        int64
	NewMtime       time.Time
	NewSha256      string
	PlannedData    string
	PartialPath    string
	EmptyMtime     time.Time
	ChildRunID     int64
	Attrs          uint32
	NewAttrs       uint32
	Ctime          time.Time
	Atime          time.Time
	Mark           []byte
	LinkKind       string
	TaskXML        string
	NewTaskXML     string
	UndoStatus     string
	UndoReason     string
	// elevatedRecorded: an elevated run is proven to have written every line of
	// this entry (FILEDO-1677).
	elevatedRecorded bool
}

type undoFinishState struct {
	FinishedAt     time.Time
	Status         string
	AffectedFiles  int64
	AffectedBytes  int64
	DisplacedBytes int64
}

type undoDoneState struct {
	UndoneAt  time.Time
	Status    string
	Restored  int
	Conflicts int
	Lost      int
	Failed    int
}

type undoRunState struct {
	Header   undoRunHeader
	Entries  []*undoEntryState
	Finished *undoFinishState
	Undone   *undoDoneState
	Path     string
}

type undoRunSummary struct {
	RunID          int64     `json:"runId"`
	CreatedAt      time.Time `json:"createdAt"`
	Operation      string    `json:"operation"`
	Summary        string    `json:"summary"`
	Status         string    `json:"status"`
	Availability   string    `json:"availability"`
	Undoable       bool      `json:"undoable"`
	Storage        string    `json:"storage"`
	Files          int64     `json:"files"`
	Bytes          int64     `json:"bytes"`
	HeldBytes      int64     `json:"heldBytes"`
	AvailableItems int       `json:"availableItems"`
	LostItems      int       `json:"lostItems"`
}

type undoMetaFile struct {
	NextRunID int64 `json:"nextRunId"`
}

func undoJournalDir() (string, error) {
	base, err := statedir.Dir()
	if err != nil {
		return "", err
	}
	dir := filepath.Join(base, "undo")
	if err := os.MkdirAll(dir, 0o700); err != nil {
		return "", err
	}
	return dir, nil
}

func undoJournalDirNoCreate() (string, bool) {
	if override := os.Getenv(statedir.EnvOverride); override != "" {
		dir := filepath.Join(override, "undo")
		_, err := os.Stat(dir)
		return dir, err == nil
	}
	base, err := statedir.Dir()
	if err != nil {
		return "", false
	}
	dir := filepath.Join(base, "undo")
	_, serr := os.Stat(dir)
	return dir, serr == nil
}

func undoRunLogPath(dir string, runID int64) string {
	return filepath.Join(dir, fmt.Sprintf("run-%d.jsonl", runID))
}

func undoActivePath(dir string, runID int64) string {
	return filepath.Join(dir, fmt.Sprintf("active-%d", runID))
}

func allocateUndoRunID(dir string) (int64, error) {
	metaPath := filepath.Join(dir, "meta.json")
	unlock, err := statedir.Lock(metaPath, 5*time.Second)
	if err != nil {
		return 0, err
	}
	defer unlock()

	var meta undoMetaFile
	if raw, rerr := statedir.ReadFile(metaPath); rerr == nil && len(raw) > 0 {
		_ = json.Unmarshal(raw, &meta)
	}
	if meta.NextRunID < 1 {
		meta.NextRunID = 1
	}

	// Guard against meta.json loss by never reusing an existing run-<id>.jsonl.
	if entries, rerr := os.ReadDir(dir); rerr == nil {
		for _, e := range entries {
			if id, ok := parseUndoRunFilename(e.Name()); ok && id >= meta.NextRunID {
				meta.NextRunID = id + 1
			}
		}
	}

	id := meta.NextRunID
	meta.NextRunID = id + 1
	data, err := json.MarshalIndent(meta, "", "  ")
	if err != nil {
		return 0, err
	}
	// Written in place and not flushed: writers hold the lock, a reader that meets half
	// of it takes the lowest number, and the scan above rebuilds one that is lost.
	if err := statedir.WriteFileInPlace(metaPath, data, 0o644); err != nil {
		return 0, err
	}
	return id, nil
}

func parseUndoRunFilename(name string) (int64, bool) {
	if !strings.HasPrefix(name, "run-") || !strings.HasSuffix(name, ".jsonl") {
		return 0, false
	}
	mid := strings.TrimSuffix(strings.TrimPrefix(name, "run-"), ".jsonl")
	id, err := strconv.ParseInt(mid, 10, 64)
	if err != nil || id <= 0 {
		return 0, false
	}
	return id, true
}

func parseUndoActiveFilename(name string) (int64, bool) {
	if !strings.HasPrefix(name, "active-") || strings.HasSuffix(name, ".lock") {
		return 0, false
	}
	id, err := strconv.ParseInt(strings.TrimPrefix(name, "active-"), 10, 64)
	if err != nil || id <= 0 {
		return 0, false
	}
	return id, true
}

type undoJournalWriter struct {
	mu         sync.Mutex
	runID      int64
	dir        string
	logPath    string
	activePath string
	file       *os.File
	undoable   bool
	storage    string
	// afterFact: the run already did what the lines describe, so no line has to
	// be on disk before anything else happens, and none is flushed.
	afterFact bool
	// elevatedSum is set in an elevated run only.
	elevatedSum   *elevatedRunSum
	skipCollector bool
}

// openUndoJournal opens a write-ahead journal: recordEntry and recordEntries
// return with their lines on disk, so the item they name may be touched next.
func openUndoJournal(header undoRunHeader) (*undoJournalWriter, error) {
	return openUndoJournalWithCollector(header, false, false)
}

// openAfterFactUndoJournal opens a journal for a run that is recorded only once
// it is over and whose own changes are not flushed either (mkdir). A power cut
// can lose its last moments, exactly like the changes it describes.
func openAfterFactUndoJournal(header undoRunHeader) (*undoJournalWriter, error) {
	return openUndoJournalWithCollector(header, true, false)
}

func openUndoJournalWriter(header undoRunHeader, afterFact bool) (*undoJournalWriter, error) {
	return openUndoJournalWithCollector(header, afterFact, false)
}

func openUndoJournalWithCollector(header undoRunHeader, afterFact, skipCollector bool) (*undoJournalWriter, error) {
	dir, err := undoJournalDir()
	if err != nil {
		return nil, err
	}
	id, err := allocateUndoRunID(dir)
	if err != nil {
		return nil, err
	}
	header.RunID = id
	if header.CreatedAt.IsZero() {
		header.CreatedAt = time.Now()
	}

	// Neither the marker nor the header is flushed here. Nothing has been touched
	// yet, and the flush of the first intent line takes both to disk: the header
	// is in the same file, and the marker's name is in the volume's log ahead of
	// it. A marker that comes back empty reads as "its process is gone".
	activePath := undoActivePath(dir, id)
	if err := statedir.WriteFileAtomicUnsynced(activePath, []byte(fmt.Sprintf("%d\n", os.Getpid())), 0o600); err != nil {
		return nil, err
	}

	logPath := undoRunLogPath(dir, id)
	f, err := os.OpenFile(logPath, os.O_CREATE|os.O_WRONLY|os.O_APPEND, 0o644)
	if err != nil {
		_ = os.Remove(activePath)
		return nil, err
	}

	w := &undoJournalWriter{
		runID:         id,
		dir:           dir,
		logPath:       logPath,
		activePath:    activePath,
		file:          f,
		undoable:      header.Undoable,
		storage:       header.Storage,
		afterFact:     afterFact,
		skipCollector: skipCollector,
	}
	if header.Undoable && undoProcessElevated() {
		w.elevatedSum = newElevatedRunSum()
	}
	if err := w.writeLinesLocked([]undoJournalLine{{
		Kind:         undoJournalHeader,
		RunID:        header.RunID,
		Operation:    header.Operation,
		CreatedAt:    header.CreatedAt,
		Summary:      header.Summary,
		Undoable:     header.Undoable,
		Storage:      header.Storage,
		PlannedFiles: header.PlannedFiles,
		PlannedBytes: header.PlannedBytes,
	}}); err != nil {
		_ = f.Close()
		_ = os.Remove(activePath)
		return nil, err
	}
	if !skipCollector {
		noteCollectedUndoRun(id)
	}
	return w, nil
}

type collectedUndoRunSummary struct {
	RunID          int64
	Undoable       bool
	Storage        string
	Files          int64
	Bytes          int64
	DisplacedBytes int64
}

// undoRunCollector gathers the undo runs one many-item run opens, item by item,
// so they end under one parent run and one `filedo undo <id>` (FILEDO-0413).
var undoRunCollector struct {
	sync.Mutex
	depth     int
	ids       []int64
	summaries map[int64]collectedUndoRunSummary
	release   func()
}

func noteCollectedUndoRun(id int64) {
	undoRunCollector.Lock()
	if undoRunCollector.depth > 0 {
		undoRunCollector.ids = append(undoRunCollector.ids, id)
	}
	undoRunCollector.Unlock()
}

func noteCollectedUndoRunSummary(sum collectedUndoRunSummary) {
	undoRunCollector.Lock()
	if undoRunCollector.depth > 0 {
		if undoRunCollector.summaries == nil {
			undoRunCollector.summaries = make(map[int64]collectedUndoRunSummary)
		}
		undoRunCollector.summaries[sum.RunID] = sum
	}
	undoRunCollector.Unlock()
}

// collectUndoRuns starts collecting; the returned function stops it and gives
// the run ids opened meanwhile, in order. While it is open, retention removes
// none of those runs (FILEDO-0921): their parent journal is not written yet.
func collectUndoRuns() func() []int64 {
	stop := collectUndoRunsWithSummaries()
	return func() []int64 {
		ids, _ := stop()
		return ids
	}
}

// collectUndoRunsWithSummaries starts collecting run ids and in-memory summaries
// of finished non-undoable runs whose journals are removed on closeFinish.
func collectUndoRunsWithSummaries() func() ([]int64, map[int64]collectedUndoRunSummary) {
	undoRunCollector.Lock()
	if undoRunCollector.depth == 0 {
		undoRunCollector.ids = nil
		undoRunCollector.summaries = make(map[int64]collectedUndoRunSummary)
		undoRunCollector.release = holdUndoRuns()
	}
	undoRunCollector.depth++
	start := len(undoRunCollector.ids)
	undoRunCollector.Unlock()
	return func() ([]int64, map[int64]collectedUndoRunSummary) {
		undoRunCollector.Lock()
		defer undoRunCollector.Unlock()
		ids := append([]int64(nil), undoRunCollector.ids[start:]...)
		var summaries map[int64]collectedUndoRunSummary
		if len(undoRunCollector.summaries) > 0 && len(ids) > 0 {
			summaries = make(map[int64]collectedUndoRunSummary)
			for _, id := range ids {
				if sum, ok := undoRunCollector.summaries[id]; ok {
					summaries[id] = sum
				}
			}
		}
		undoRunCollector.depth--
		if undoRunCollector.depth == 0 {
			undoRunCollector.ids = nil
			undoRunCollector.summaries = nil
			undoRunCollector.release()
		}
		return ids, summaries
	}
}

// holdUndoRuns writes hold-<pid> with the first run id this process may open, so
// another FileDO process pruning the journals keeps everything from it on. The
// returned function removes the marker.
func holdUndoRuns() func() {
	dir, err := undoJournalDir()
	if err != nil {
		return func() {}
	}
	floor := int64(1)
	var meta undoMetaFile
	if raw, rerr := statedir.ReadFile(filepath.Join(dir, "meta.json")); rerr == nil && json.Unmarshal(raw, &meta) == nil && meta.NextRunID > floor {
		floor = meta.NextRunID
	}
	path := filepath.Join(dir, fmt.Sprintf("hold-%d", os.Getpid()))
	// Unsynced: the readers are live processes that see the file through the
	// cache, and after a power cut no process holds anything, so the marker
	// need not survive it (as active-<id> does not either).
	if err := statedir.WriteFileAtomicUnsynced(path, []byte(fmt.Sprintf("%d\n", floor)), 0o600); err != nil {
		return func() {}
	}
	return func() { _ = os.Remove(path) }
}

// undoHoldFloor returns the lowest run id held by a live process, or 0 for none.
// Markers of dead processes, and ones older than maxAge (a reused PID), are removed.
func undoHoldFloor(dir string, maxAge time.Duration) int64 {
	entries, err := os.ReadDir(dir)
	if err != nil {
		return 0
	}
	var floor int64
	for _, e := range entries {
		rest, ok := strings.CutPrefix(e.Name(), "hold-")
		if !ok {
			continue
		}
		pid, perr := strconv.Atoi(rest)
		if perr != nil || pid <= 0 {
			continue
		}
		path := filepath.Join(dir, e.Name())
		fi, ierr := e.Info()
		if ierr != nil {
			continue
		}
		if (maxAge > 0 && undoNow().Sub(fi.ModTime()) > maxAge) || (pid != os.Getpid() && !isWindowsProcessAlive(pid)) {
			_ = os.Remove(path)
			continue
		}
		raw, rerr := statedir.ReadFile(path)
		if rerr != nil {
			continue
		}
		id, cerr := strconv.ParseInt(strings.TrimSpace(string(raw)), 10, 64)
		if cerr == nil && id > 0 && (floor == 0 || id < floor) {
			floor = id
		}
	}
	return floor
}

// flushUndoJournal makes a journal line durable before the file it describes is
// touched. It is a variable so the delete scaling test can measure FileDO's own
// per-file work instead of the disk's flush latency.
var flushUndoJournal = func(f *os.File) error {
	return callstat.Sync("flush.journal", f)
}

func (w *undoJournalWriter) appendLinesLocked(lines []undoJournalLine) error {
	if err := w.writeLinesLocked(lines); err != nil || len(lines) == 0 || w.afterFact {
		return err
	}
	return flushUndoJournal(w.file)
}

// writeLinesLocked appends without a flush: the lines survive this process, not
// a power cut. The next flush of the journal takes them along.
func (w *undoJournalWriter) writeLinesLocked(lines []undoJournalLine) error {
	if w == nil || w.file == nil {
		return errors.New("undo journal is closed")
	}
	if len(lines) == 0 {
		return nil
	}
	var buf []byte
	for _, line := range lines {
		b, err := json.Marshal(line)
		if err != nil {
			return err
		}
		buf = append(buf, b...)
		buf = append(buf, '\n')
	}
	if _, err := w.file.Write(buf); err != nil {
		w.elevatedSum = nil // what is in the file is no longer known
		return err
	}
	w.elevatedSum.add(lines, buf)
	return nil
}

func (w *undoJournalWriter) appendLine(line undoJournalLine) error {
	if w == nil {
		return errors.New("undo journal is closed")
	}
	w.mu.Lock()
	defer w.mu.Unlock()
	return w.appendLinesLocked([]undoJournalLine{line})
}

func (w *undoJournalWriter) recordEntry(line undoJournalLine) error {
	line.Kind = undoJournalEntry
	return w.appendLine(line)
}

func (w *undoJournalWriter) recordEntries(lines []undoJournalLine) error {
	return w.recordEntryLines(lines, (*undoJournalWriter).appendLinesLocked)
}

// recordCompletions records what became of items whose intent is already on
// disk. It does not flush: until the next flush, and closeFinish makes one
// before the active marker goes, a power cut leaves the intent, and the next
// start finds the outcome from it (reconcileInterruptedEntry).
func (w *undoJournalWriter) recordCompletions(lines []undoJournalLine) error {
	return w.recordEntryLines(lines, (*undoJournalWriter).writeLinesLocked)
}

func (w *undoJournalWriter) recordEntryLines(lines []undoJournalLine, write func(*undoJournalWriter, []undoJournalLine) error) error {
	if w == nil {
		return errors.New("undo journal is closed")
	}
	if len(lines) == 0 {
		return nil
	}
	stamped := make([]undoJournalLine, len(lines))
	for i, l := range lines {
		l.Kind = undoJournalEntry
		stamped[i] = l
	}
	w.mu.Lock()
	defer w.mu.Unlock()
	return write(w, stamped)
}

func (w *undoJournalWriter) closeFinish(status string, affectedFiles, affectedBytes, displacedBytes int64) error {
	if w == nil {
		return nil
	}
	w.mu.Lock()
	defer w.mu.Unlock()
	if w.file == nil {
		return nil
	}
	err := w.appendLinesLocked([]undoJournalLine{{
		Kind:           undoJournalFinish,
		FinishedAt:     time.Now(),
		Status:         status,
		AffectedFiles:  affectedFiles,
		AffectedBytes:  affectedBytes,
		DisplacedBytes: displacedBytes,
	}})
	cerr := w.file.Close()
	w.file = nil
	_ = os.Remove(w.activePath)
	if !w.undoable {
		if !w.skipCollector {
			noteCollectedUndoRunSummary(collectedUndoRunSummary{
				RunID:          w.runID,
				Undoable:       false,
				Storage:        w.storage,
				Files:          affectedFiles,
				Bytes:          affectedBytes,
				DisplacedBytes: displacedBytes,
			})
		}
		_ = os.Remove(w.logPath)
	} else {
		w.elevatedSum.record(w.logPath, w.runID)
		maybePruneUndoJournals(w.dir)
	}
	if err != nil {
		return err
	}
	return cerr
}

func appendUndoLineToRun(logPath string, line undoJournalLine) error {
	return appendUndoLinesToRun(logPath, []undoJournalLine{line})
}

func appendUndoLinesToRun(logPath string, lines []undoJournalLine) error {
	if len(lines) == 0 {
		return nil
	}
	var buf []byte
	for _, line := range lines {
		b, err := json.Marshal(line)
		if err != nil {
			return err
		}
		buf = append(buf, b...)
		buf = append(buf, '\n')
	}
	f, err := os.OpenFile(logPath, os.O_CREATE|os.O_WRONLY|os.O_APPEND, 0o644)
	if err != nil {
		return err
	}
	defer f.Close()
	if _, err := f.Write(buf); err != nil {
		return err
	}
	defer callstat.Start("flush.undo")()
	return f.Sync()
}

func loadUndoRun(runID int64) (*undoRunState, error) {
	dir, ok := undoJournalDirNoCreate()
	if !ok {
		return nil, os.ErrNotExist
	}
	return loadUndoRunFromPath(undoRunLogPath(dir, runID))
}

func loadUndoRunFromPath(logPath string) (*undoRunState, error) {
	f, err := os.Open(logPath)
	if err != nil {
		return nil, err
	}
	defer f.Close()

	state := &undoRunState{Path: logPath}
	bySeq := make(map[int]*undoEntryState)
	var seqOrder []int

	// An elevated reader checks and parses the same bytes, so a change of the
	// file in between cannot pass.
	var src io.Reader = f
	var proven, offset int64
	if undoProcessElevated() {
		data, rerr := io.ReadAll(f)
		if rerr != nil {
			return nil, rerr
		}
		proven = recordedElevatedLength(logPath, data)
		src = bytes.NewReader(data)
	}

	scanner := bufio.NewScanner(src)
	scanner.Buffer(make([]byte, 0, 64*1024), 8*1024*1024)
	scanner.Split(func(data []byte, atEOF bool) (int, []byte, error) {
		n, token, serr := bufio.ScanLines(data, atEOF)
		offset += int64(n)
		return n, token, serr
	})
	for scanner.Scan() {
		raw := strings.TrimSpace(scanner.Text())
		if raw == "" {
			continue
		}
		var line undoJournalLine
		if uerr := json.Unmarshal([]byte(raw), &line); uerr != nil {
			// Tolerate a truncated trailing line left by a power cut.
			continue
		}
		switch line.Kind {
		case undoJournalHeader:
			state.Header = undoRunHeader{
				RunID:        line.RunID,
				Operation:    line.Operation,
				CreatedAt:    line.CreatedAt,
				Summary:      line.Summary,
				Undoable:     line.Undoable,
				Storage:      line.Storage,
				PlannedFiles: line.PlannedFiles,
				PlannedBytes: line.PlannedBytes,
			}
		case undoJournalEntry:
			e, exists := bySeq[line.Seq]
			if !exists {
				e = &undoEntryState{Seq: line.Seq, elevatedRecorded: true}
				bySeq[line.Seq] = e
				seqOrder = append(seqOrder, line.Seq)
			}
			applyEntryLine(e, line)
			e.elevatedRecorded = e.elevatedRecorded && offset <= proven
		case undoJournalFinish:
			state.Finished = &undoFinishState{
				FinishedAt:     line.FinishedAt,
				Status:         line.Status,
				AffectedFiles:  line.AffectedFiles,
				AffectedBytes:  line.AffectedBytes,
				DisplacedBytes: line.DisplacedBytes,
			}
		case undoJournalUndoEntry:
			if e, ok := bySeq[line.Seq]; ok {
				e.UndoStatus = line.UndoStatus
				e.UndoReason = line.Reason
			}
		case undoJournalUndoDone:
			state.Undone = &undoDoneState{
				UndoneAt:  line.UndoneAt,
				Status:    line.Status,
				Restored:  line.Restored,
				Conflicts: line.Conflicts,
				Lost:      line.Lost,
				Failed:    line.Failed,
			}
		}
	}
	if err := scanner.Err(); err != nil {
		return nil, err
	}
	if state.Header.RunID == 0 {
		return nil, fmt.Errorf("undo journal %s has no header", logPath)
	}
	sort.Ints(seqOrder)
	state.Entries = make([]*undoEntryState, 0, len(seqOrder))
	for _, seq := range seqOrder {
		state.Entries = append(state.Entries, bySeq[seq])
	}
	return state, nil
}

func applyEntryLine(e *undoEntryState, line undoJournalLine) {
	if line.Op != "" {
		e.Op = line.Op
	}
	if line.Phase != "" {
		e.Phase = line.Phase
	}
	if line.Src != "" {
		e.Src = line.Src
	}
	if line.Dst != "" {
		e.Dst = line.Dst
	}
	if line.IsDir {
		e.IsDir = true
	}
	if line.Size > 0 {
		e.Size = line.Size
	}
	if line.Mtime != "" {
		if t, err := time.Parse(time.RFC3339Nano, line.Mtime); err == nil {
			e.Mtime = t
		}
	}
	if line.Mode != 0 {
		e.Mode = line.Mode
	}
	if line.FileCount > 0 {
		e.FileCount = line.FileCount
	}
	if line.VolumeRoot != "" {
		e.VolumeRoot = line.VolumeRoot
	}
	if line.RecycleInfo != "" {
		e.RecycleInfo = line.RecycleInfo
	}
	if line.RecycleData != "" {
		e.RecycleData = line.RecycleData
	}
	if line.DstVolumeRoot != "" {
		e.DstVolumeRoot = line.DstVolumeRoot
	}
	if line.DstRecycleInfo != "" {
		e.DstRecycleInfo = line.DstRecycleInfo
	}
	if line.CopyBack {
		e.CopyBack = true
	}
	if line.DstRecycleData != "" {
		e.DstRecycleData = line.DstRecycleData
	}
	if line.NewSize > 0 {
		e.NewSize = line.NewSize
	}
	if line.NewMtime != "" {
		if t, err := time.Parse(time.RFC3339Nano, line.NewMtime); err == nil {
			e.NewMtime = t
		}
	}
	if line.NewSha256 != "" {
		e.NewSha256 = line.NewSha256
	}
	if line.PlannedData != "" {
		e.PlannedData = line.PlannedData
	}
	if line.PartialPath != "" {
		e.PartialPath = line.PartialPath
	}
	if line.EmptyMtime != "" {
		if t, err := time.Parse(time.RFC3339Nano, line.EmptyMtime); err == nil {
			e.EmptyMtime = t
		}
	}
	if line.ChildRunID > 0 {
		e.ChildRunID = line.ChildRunID
	}
	if line.Attrs != 0 {
		e.Attrs = line.Attrs
	}
	if len(line.Mark) > 0 {
		e.Mark = line.Mark
	}
	if line.TaskXML != "" {
		e.TaskXML = line.TaskXML
	}
	if line.NewTaskXML != "" {
		e.NewTaskXML = line.NewTaskXML
	}
	if line.LinkKind != "" {
		e.LinkKind = line.LinkKind
	}
	if line.NewAttrs != 0 {
		e.NewAttrs = line.NewAttrs
	}
	if line.Ctime != "" {
		if t, err := time.Parse(time.RFC3339Nano, line.Ctime); err == nil {
			e.Ctime = t
		}
	}
	if line.Atime != "" {
		if t, err := time.Parse(time.RFC3339Nano, line.Atime); err == nil {
			e.Atime = t
		}
	}
}

// reconcileInterruptedUndoRuns finishes any active-<id> journal left behind by
// a crash or power cut so every item is either cleanly finished, aborted or
// ready for undo on the next FileDO start.
func reconcileInterruptedUndoRuns() {
	dir, ok := undoJournalDirNoCreate()
	if !ok {
		return
	}
	entries, err := os.ReadDir(dir)
	if err != nil {
		return
	}
	reconciledAny := false
	hasRuns := false
	for _, e := range entries {
		if _, ok := parseUndoRunFilename(e.Name()); ok {
			hasRuns = true
			continue
		}
		id, ok := parseUndoActiveFilename(e.Name())
		if !ok {
			continue
		}
		activePath := filepath.Join(dir, e.Name())
		unlock, lerr := statedir.Lock(activePath, 1*time.Second)
		if lerr != nil {
			continue
		}
		reconcileActiveRun(dir, id, activePath)
		reconciledAny = true
		unlock()
	}
	if reconciledAny {
		entries = nil // the folder has changed since it was read
	}
	if reconciledAny || hasRuns {
		pruneUndoJournalsWithSlack(dir, true, entries)
	}
}

// findUndoActiveMarkers returns active-<id> marker filenames using a single
// FindFirstFile scan for the active-* pattern.
func findUndoActiveMarkers(dir string) []string {
	var names []string
	for _, fd := range findByPrefix(filepath.Join(dir, "active-")) {
		name := windows.UTF16ToString(fd.FileName[:])
		if _, ok := parseUndoActiveFilename(name); ok {
			names = append(names, name)
		}
	}
	return names
}

// reconcileActiveUndoRuns checks only for active-<id> markers left by dead
// processes and reconciles them immediately, without listing the whole undo
// folder or running the prune check.
func reconcileActiveUndoRuns() {
	dir, ok := undoJournalDirNoCreate()
	if !ok {
		return
	}
	names := findUndoActiveMarkers(dir)
	for _, name := range names {
		id, ok := parseUndoActiveFilename(name)
		if !ok {
			continue
		}
		activePath := filepath.Join(dir, name)
		unlock, lerr := statedir.Lock(activePath, 1*time.Second)
		if lerr != nil {
			continue
		}
		reconcileActiveRun(dir, id, activePath)
		unlock()
	}
}

func reconcileActiveRun(dir string, id int64, activePath string) {
	rawPID, err := os.ReadFile(activePath)
	if err != nil {
		return
	}
	pid, _ := strconv.Atoi(strings.TrimSpace(string(rawPID)))
	if pid > 0 && pid != os.Getpid() && isWindowsProcessAlive(pid) {
		return
	}

	logPath := undoRunLogPath(dir, id)
	st, err := loadUndoRunFromPath(logPath)
	if err != nil {
		_ = os.Remove(activePath)
		return
	}
	if st.Finished != nil {
		_ = os.Remove(activePath)
		if !st.Header.Undoable {
			_ = os.Remove(logPath)
		}
		return
	}

	var open []*undoEntryState
	for _, e := range st.Entries {
		if e.Phase != undoPhaseDone && e.Phase != undoPhaseAborted {
			open = append(open, e)
		}
	}
	// Written together, with one flush: a start that ends in between leaves the
	// run to the next one, which finds the same outcomes.
	var notes []undoJournalLine
	elevated := undoProcessElevated()
	var protection wipeProtection
	find := newRecycledFinder(open, st.Header.CreatedAt)
	for _, e := range open {
		reconcileInterruptedEntryWithContext(find, func(line undoJournalLine) { notes = append(notes, line) }, e, &protection, elevated)
	}

	var affectedFiles, affectedBytes, displacedBytes int64
	for _, e := range st.Entries {
		if e.Phase == undoPhaseAborted {
			continue
		}
		if e.FileCount > 0 {
			affectedFiles += e.FileCount
		} else {
			affectedFiles++
		}
		affectedBytes += e.Size
		if e.RecycleData != "" || e.DstRecycleData != "" {
			displacedBytes += e.Size
		}
	}
	_ = appendUndoLinesToRun(logPath, append(notes, undoJournalLine{
		Kind:           undoJournalFinish,
		FinishedAt:     time.Now(),
		Status:         "interrupted",
		AffectedFiles:  affectedFiles,
		AffectedBytes:  affectedBytes,
		DisplacedBytes: displacedBytes,
	}))
	_ = os.Remove(activePath)
	if !st.Header.Undoable {
		_ = os.Remove(logPath)
	}
}

func entryPartialPath(e *undoEntryState) string {
	if e != nil && e.PartialPath != "" {
		return e.PartialPath
	}
	if e != nil && e.Dst != "" {
		return fsx.PartialName(e.Dst)
	}
	return ""
}

// recycledFinder finds the item a path left in the Recycle Bin during one run.
type recycledFinder func(path string) (recycleRecord, bool)

// newRecycledFinder reads the bin once for all the entries an interrupted run
// left open. One look for each of them took minutes with a full bin (FILEDO-1405).
func newRecycledFinder(open []*undoEntryState, since time.Time) recycledFinder {
	all, ok := undoRecycle.(interface {
		FindRecycledAll(paths []string, since time.Time) map[string]recycleRecord
	})
	if !ok || len(open) < 2 {
		return func(path string) (recycleRecord, bool) { return undoRecycle.FindRecycled(path, since) }
	}
	var found map[string]recycleRecord
	return func(path string) (recycleRecord, bool) {
		if found == nil {
			var paths []string
			for _, e := range open {
				for _, p := range []string{e.Src, e.Dst} {
					if p != "" {
						paths = append(paths, p)
					}
				}
			}
			found = all.FindRecycledAll(paths, since)
		}
		rec, ok := found[recycledKey(path)]
		return rec, ok
	}
}

func reconcileInterruptedEntry(find recycledFinder, note func(undoJournalLine), e *undoEntryState) {
	reconcileInterruptedEntryWithContext(find, note, e, &wipeProtection{}, undoProcessElevated())
}

func reconcileInterruptedEntryWithContext(find recycledFinder, note func(undoJournalLine), e *undoEntryState, protection *wipeProtection, elevated bool) {
	if elevated {
		if _, reason := checkElevatedReconcileEntry(protection, e); reason != "" {
			e.Phase = undoPhaseAborted
			note(undoJournalLine{
				Kind:  undoJournalEntry,
				Seq:   e.Seq,
				Op:    e.Op,
				Phase: undoPhaseAborted,
			})
			return
		}
	}
	switch e.Op {
	case undoOpDelete, undoOpDeleteDir:
		if _, err := os.Lstat(e.Src); err == nil {
			e.Phase = undoPhaseAborted
			note(undoJournalLine{
				Kind:  undoJournalEntry,
				Seq:   e.Seq,
				Op:    e.Op,
				Phase: undoPhaseAborted,
			})
			return
		}
		rec, ok := find(e.Src)
		e.Phase = undoPhaseDone
		line := undoJournalLine{
			Kind:  undoJournalEntry,
			Seq:   e.Seq,
			Op:    e.Op,
			Phase: undoPhaseDone,
		}
		if ok {
			e.VolumeRoot = rec.VolumeRoot
			e.RecycleInfo = rec.InfoPath
			e.RecycleData = rec.DataPath
			line.VolumeRoot = rec.VolumeRoot
			line.RecycleInfo = rec.InfoPath
			line.RecycleData = rec.DataPath
		}
		note(line)

	case undoOpReplace:
		partial := entryPartialPath(e)
		if e.Phase == undoPhaseIntent {
			if e.PartialPath != "" && e.NewSha256 == "" && e.PlannedData == "" {
				removeSafeUndoPartial(e)
				e.Phase = undoPhaseAborted
				note(undoJournalLine{
					Kind:  undoJournalEntry,
					Seq:   e.Seq,
					Op:    e.Op,
					Phase: undoPhaseAborted,
				})
				return
			}
			rec, ok := plannedBinRecord(e)
			if !ok {
				rec, ok = find(e.Dst)
			}
			if ok {
				e.VolumeRoot = rec.VolumeRoot
				e.RecycleInfo = rec.InfoPath
				e.RecycleData = rec.DataPath
				if _, derr := os.Lstat(e.Dst); derr == nil && !fileExists(partial) {
					e.Phase = undoPhaseDone
				} else {
					removeSafeUndoPartial(e)
					e.Phase = undoPhaseRecycled
				}
				note(undoJournalLine{
					Kind:        undoJournalEntry,
					Seq:         e.Seq,
					Op:          e.Op,
					Phase:       e.Phase,
					VolumeRoot:  rec.VolumeRoot,
					RecycleInfo: rec.InfoPath,
					RecycleData: rec.DataPath,
				})
				return
			}
			removeSafeUndoPartial(e)
			e.Phase = undoPhaseAborted
			note(undoJournalLine{
				Kind:  undoJournalEntry,
				Seq:   e.Seq,
				Op:    e.Op,
				Phase: undoPhaseAborted,
			})
			return
		}
		// e.Phase == undoPhaseRecycled
		if _, derr := os.Lstat(e.Dst); derr == nil && !fileExists(partial) {
			e.Phase = undoPhaseDone
			note(undoJournalLine{
				Kind:  undoJournalEntry,
				Seq:   e.Seq,
				Op:    e.Op,
				Phase: undoPhaseDone,
			})
			return
		}
		removeSafeUndoPartial(e)

	case undoOpCreate:
		partial := entryPartialPath(e)
		hadPartial := fileExists(partial)
		removeSafeUndoPartial(e)
		if !hadPartial && !(e.PartialPath != "" && e.NewSha256 == "") {
			if _, derr := os.Lstat(e.Dst); derr == nil {
				e.Phase = undoPhaseDone
			} else {
				e.Phase = undoPhaseAborted
			}
		} else {
			e.Phase = undoPhaseAborted
		}
		note(undoJournalLine{
			Kind:  undoJournalEntry,
			Seq:   e.Seq,
			Op:    e.Op,
			Phase: e.Phase,
		})

	case undoOpCreateDir:
		if _, derr := os.Lstat(e.Dst); derr == nil {
			e.Phase = undoPhaseDone
		} else {
			e.Phase = undoPhaseAborted
		}
		note(undoJournalLine{
			Kind:  undoJournalEntry,
			Seq:   e.Seq,
			Op:    e.Op,
			Phase: e.Phase,
		})

	case undoOpSetMeta:
		cur, err := readMetaState(e.Dst)
		if err != nil {
			return
		}
		matchesNew := cur.attrs&metaAttrMask == e.NewAttrs&metaAttrMask && (e.NewMtime.IsZero() || metaSameInstant(cur.times.modified, e.NewMtime))
		matchesOld := cur.attrs&metaAttrMask == e.Attrs&metaAttrMask && (e.Mtime.IsZero() || metaSameInstant(cur.times.modified, e.Mtime))
		switch {
		case matchesNew:
			// Recorded new values equal old ones for touch --created/--accessed;
			// marking done lets undo restore the recorded old values harmlessly.
			e.Phase = undoPhaseDone
		case matchesOld:
			e.Phase = undoPhaseAborted
		default:
			return
		}
		note(undoJournalLine{
			Kind:  undoJournalEntry,
			Seq:   e.Seq,
			Op:    e.Op,
			Phase: e.Phase,
		})

	case undoOpUnblock:
		// The mark still there means it was never removed.
		_, present, err := readDownloadMarkBytes(e.Dst)
		if err != nil {
			return
		}
		e.Phase = undoPhaseDone
		if present {
			e.Phase = undoPhaseAborted
		}
		note(undoJournalLine{
			Kind:  undoJournalEntry,
			Seq:   e.Seq,
			Op:    e.Op,
			Phase: e.Phase,
		})

	case undoOpDeleteTask:
		present, err := taskPresence(e.Src)
		if err != nil {
			return
		}
		e.Phase = undoPhaseDone
		if present {
			e.Phase = undoPhaseAborted
		}
		note(undoJournalLine{
			Kind:  undoJournalEntry,
			Seq:   e.Seq,
			Op:    e.Op,
			Phase: e.Phase,
		})

	case undoOpCreateTask, undoOpReplaceTask:
		// Only "nothing happened" can be told: a task that is there may be
		// someone else's, so the entry then stays an intent.
		current, present, err := currentTaskXML(e.Src)
		if err != nil {
			return
		}
		if e.Op == undoOpCreateTask && present || e.Op == undoOpReplaceTask && current != e.TaskXML {
			return
		}
		e.Phase = undoPhaseAborted
		note(undoJournalLine{
			Kind:  undoJournalEntry,
			Seq:   e.Seq,
			Op:    e.Op,
			Phase: e.Phase,
		})

	case undoOpDeleteLink:
		e.Phase = undoPhaseDone
		if fileExists(e.Src) {
			e.Phase = undoPhaseAborted
		}
		note(undoJournalLine{
			Kind:  undoJournalEntry,
			Seq:   e.Seq,
			Op:    e.Op,
			Phase: e.Phase,
		})

	case undoOpCreateLink:
		if fileExists(e.Dst) && linkStillOurs(e) == "" {
			e.Phase = undoPhaseDone
		} else {
			e.Phase = undoPhaseAborted
		}
		note(undoJournalLine{
			Kind:  undoJournalEntry,
			Seq:   e.Seq,
			Op:    e.Op,
			Phase: e.Phase,
		})

	case undoOpChildRun:
		if e.ChildRunID > 0 {
			e.Phase = undoPhaseDone
		} else {
			e.Phase = undoPhaseAborted
		}
		note(undoJournalLine{
			Kind:  undoJournalEntry,
			Seq:   e.Seq,
			Op:    e.Op,
			Phase: e.Phase,
		})

	case undoOpMove:
		_, srcErr := os.Lstat(e.Src)
		_, dstErr := os.Lstat(e.Dst)
		if errors.Is(srcErr, os.ErrNotExist) && dstErr == nil {
			e.Phase = undoPhaseDone
		} else {
			e.Phase = undoPhaseAborted
		}
		note(undoJournalLine{
			Kind:  undoJournalEntry,
			Seq:   e.Seq,
			Op:    e.Op,
			Phase: e.Phase,
		})

	case undoOpMoveReplace:
		if e.DstRecycleData == "" {
			if rec, ok := find(e.Dst); ok {
				e.DstVolumeRoot = rec.VolumeRoot
				e.DstRecycleInfo = rec.InfoPath
				e.DstRecycleData = rec.DataPath
			}
		}
		_, srcErr := os.Lstat(e.Src)
		_, dstErr := os.Lstat(e.Dst)
		if errors.Is(srcErr, os.ErrNotExist) && dstErr == nil {
			e.Phase = undoPhaseDone
		} else if srcErr == nil && errors.Is(dstErr, os.ErrNotExist) && e.DstRecycleData != "" {
			e.Phase = undoPhaseRecycled
		} else {
			e.Phase = undoPhaseAborted
		}
		note(undoJournalLine{
			Kind:           undoJournalEntry,
			Seq:            e.Seq,
			Op:             e.Op,
			Phase:          e.Phase,
			DstVolumeRoot:  e.DstVolumeRoot,
			DstRecycleInfo: e.DstRecycleInfo,
			DstRecycleData: e.DstRecycleData,
		})

	case undoOpMoveCross:
		removeSafeUndoPartial(e)
		_, srcErr := os.Lstat(e.Src)
		_, dstErr := os.Lstat(e.Dst)
		if e.DstRecycleData == "" {
			if rec, ok := find(e.Dst); ok {
				e.DstVolumeRoot = rec.VolumeRoot
				e.DstRecycleInfo = rec.InfoPath
				e.DstRecycleData = rec.DataPath
			}
		}
		// A copyBack original is deleted only after "copied" is on disk, so a
		// missing one proves nothing earlier than that.
		if errors.Is(srcErr, os.ErrNotExist) && (!e.CopyBack || e.Phase == undoPhaseCopied) {
			var rec recycleRecord
			ok := false
			if !e.CopyBack {
				rec, ok = find(e.Src)
			}
			e.Phase = undoPhaseDone
			line := undoJournalLine{
				Kind:           undoJournalEntry,
				Seq:            e.Seq,
				Op:             e.Op,
				Phase:          undoPhaseDone,
				DstVolumeRoot:  e.DstVolumeRoot,
				DstRecycleInfo: e.DstRecycleInfo,
				DstRecycleData: e.DstRecycleData,
			}
			if ok {
				e.VolumeRoot = rec.VolumeRoot
				e.RecycleInfo = rec.InfoPath
				e.RecycleData = rec.DataPath
				line.VolumeRoot = rec.VolumeRoot
				line.RecycleInfo = rec.InfoPath
				line.RecycleData = rec.DataPath
			}
			note(line)
			return
		}
		if dstErr == nil && e.Phase == undoPhaseCopied {
			// New destination exists and source is still present: keep copied so undo removes dst copy.
			return
		}
		if e.DstRecycleData != "" && errors.Is(dstErr, os.ErrNotExist) {
			e.Phase = undoPhaseRecycled
		} else {
			e.Phase = undoPhaseAborted
		}
		note(undoJournalLine{
			Kind:           undoJournalEntry,
			Seq:            e.Seq,
			Op:             e.Op,
			Phase:          e.Phase,
			DstVolumeRoot:  e.DstVolumeRoot,
			DstRecycleInfo: e.DstRecycleInfo,
			DstRecycleData: e.DstRecycleData,
		})
	}
}

func fileExists(p string) bool {
	_, err := os.Lstat(p)
	return err == nil
}

func summarizeUndoRun(st *undoRunState) undoRunSummary {
	return summarizeUndoRunWithVisited(st, map[int64]bool{})
}

func summarizeUndoRunWithVisited(st *undoRunState, visited map[int64]bool) undoRunSummary {
	if st.Header.RunID > 0 {
		visited[st.Header.RunID] = true
	}
	status := "in-progress"
	if st.Finished != nil {
		status = st.Finished.Status
	}
	if st.Undone != nil && st.Undone.Status != "" {
		status = st.Undone.Status
	}

	var files, totalBytes, heldBytes int64
	var availableItems, lostItems, undoneChildren int

	for _, e := range st.Entries {
		if e.Phase == undoPhaseAborted || e.Phase == undoPhaseIntent {
			continue
		}
		if e.Op == undoOpRemoveDir {
			if e.UndoStatus != "restored" {
				availableItems++
			}
			continue
		}
		if e.Op == undoOpCreateDir {
			if e.UndoStatus != "restored" && fileExists(e.Dst) {
				availableItems++
			}
			continue
		}
		if e.Op == undoOpChildRun {
			if e.ChildRunID <= 0 || visited[e.ChildRunID] {
				continue
			}
			childSt, cerr := loadUndoRun(e.ChildRunID)
			if cerr != nil {
				if e.FileCount > 0 {
					files += e.FileCount
				}
				totalBytes += e.Size
				if e.UndoStatus != "restored" {
					lostItems++
				}
				continue
			}
			cs := summarizeUndoRunWithVisited(childSt, visited)
			files += cs.Files
			totalBytes += cs.Bytes
			if e.UndoStatus == "restored" {
				undoneChildren++
				continue
			}
			switch cs.Availability {
			case "undone":
				undoneChildren++
			case "available":
				availableItems++
				heldBytes += cs.HeldBytes
			case "partial":
				availableItems++
				lostItems++
				heldBytes += cs.HeldBytes
			default:
				lostItems++
			}
			continue
		}
		if e.FileCount > 0 {
			files += e.FileCount
		} else {
			files++
		}
		totalBytes += e.Size

		if e.UndoStatus == "restored" {
			continue
		}
		if isEntryRecoverable(e) {
			availableItems++
			if e.RecycleData != "" || e.DstRecycleData != "" {
				heldBytes += e.Size
			}
		} else {
			lostItems++
		}
	}

	avail := "empty"
	switch {
	case st.Undone != nil && st.Undone.Status == "undone":
		avail = "undone"
	case !st.Header.Undoable:
		avail = "not-undoable"
	case availableItems > 0 && lostItems == 0:
		avail = "available"
	case availableItems > 0 && lostItems > 0:
		avail = "partial"
	case lostItems > 0:
		avail = "lost"
	case undoneChildren > 0:
		avail = "undone"
	}

	return undoRunSummary{
		RunID:          st.Header.RunID,
		CreatedAt:      st.Header.CreatedAt,
		Operation:      st.Header.Operation,
		Summary:        st.Header.Summary,
		Status:         status,
		Availability:   avail,
		Undoable:       st.Header.Undoable,
		Storage:        st.Header.Storage,
		Files:          files,
		Bytes:          totalBytes,
		HeldBytes:      heldBytes,
		AvailableItems: availableItems,
		LostItems:      lostItems,
	}
}

func isChildRunRecoverable(childRunID int64, visited map[int64]bool) bool {
	if childRunID <= 0 || visited[childRunID] {
		return false
	}
	visited[childRunID] = true
	st, err := loadUndoRun(childRunID)
	if err != nil {
		return false
	}
	sum := summarizeUndoRunWithVisited(st, visited)
	return sum.Availability == "available" || sum.Availability == "partial"
}

func isEntryRecoverable(e *undoEntryState) bool {
	switch e.Op {
	case undoOpDelete, undoOpDeleteDir, undoOpReplace:
		return undoRecycle.Exists(recycleRecord{InfoPath: e.RecycleInfo, DataPath: e.RecycleData})
	case undoOpCreate, undoOpCreateDir, undoOpRemoveDir, undoOpCreateLink, undoOpDeleteLink, undoOpUnblock:
		return true
	case undoOpDeleteTask:
		return e.TaskXML != ""
	case undoOpCreateTask:
		return e.TaskXML != ""
	case undoOpReplaceTask:
		return e.TaskXML != "" && e.NewTaskXML != ""
	case undoOpChildRun:
		return isChildRunRecoverable(e.ChildRunID, map[int64]bool{})
	case undoOpMove, undoOpSetMeta:
		return fileExists(e.Dst)
	case undoOpMoveReplace:
		if fileExists(e.Dst) {
			return true
		}
		return e.DstRecycleData != "" && undoRecycle.Exists(recycleRecord{InfoPath: e.DstRecycleInfo, DataPath: e.DstRecycleData})
	case undoOpMoveCross:
		if e.CopyBack {
			return fileExists(e.Dst) || looksLikeBefore(e, e.Src)
		}
		if e.Phase == undoPhaseCopied {
			return fileExists(e.Dst)
		}
		if undoRecycle.Exists(recycleRecord{InfoPath: e.RecycleInfo, DataPath: e.RecycleData}) {
			return true
		}
		return e.DstRecycleData != "" && undoRecycle.Exists(recycleRecord{InfoPath: e.DstRecycleInfo, DataPath: e.DstRecycleData})
	default:
		return false
	}
}

func listUndoRuns(limit int, includeAll bool) ([]undoRunSummary, int64, int, error) {
	reconcileInterruptedUndoRuns()
	dir, ok := undoJournalDirNoCreate()
	if !ok {
		return nil, 0, 0, nil
	}
	entries, err := os.ReadDir(dir)
	if err != nil {
		if errors.Is(err, os.ErrNotExist) {
			return nil, 0, 0, nil
		}
		return nil, 0, 0, err
	}

	type runFile struct {
		id   int64
		path string
	}
	var runFiles []runFile
	for _, e := range entries {
		if id, ok := parseUndoRunFilename(e.Name()); ok {
			runFiles = append(runFiles, runFile{id: id, path: filepath.Join(dir, e.Name())})
		}
	}
	sort.Slice(runFiles, func(i, j int) bool {
		return runFiles[i].id > runFiles[j].id
	})

	var out []undoRunSummary
	var totalHeld int64
	var hiddenCount int
	for _, rf := range runFiles {
		st, err := loadUndoRunFromPath(rf.path)
		if err != nil {
			continue
		}
		sum := summarizeUndoRun(st)
		if !includeAll && (sum.Availability != "available" && sum.Availability != "partial") {
			hiddenCount++
			continue
		}
		totalHeld += sum.HeldBytes
		out = append(out, sum)
		if limit > 0 && len(out) >= limit {
			break
		}
	}
	return out, totalHeld, hiddenCount, nil
}

// Undo journal retention bounds (FILEDO-0824): defaults mirror runCardMaxDone
// (200) and hash_cache cacheMaxAge (30 days), capped at 16 MiB total metadata.
// Configurable in cli-settings.json ("undoMaxRuns", "undoMaxMB", "undoMaxDays")
// with FILEDO_UNDO_MAX_RUNS, FILEDO_UNDO_MAX_MB, and FILEDO_UNDO_MAX_DAYS over it.
const (
	undoMaxRunsDefault = 200
	undoMaxRunsMin     = 10
	undoMaxRunsMax     = 10000

	undoMaxMBDefault = 16
	undoMaxMBMin     = 1
	undoMaxMBMax     = 1024

	undoMaxDaysDefault = 30
	undoMaxDaysMin     = 1
	undoMaxDaysMax     = 365
)

// undoNow is a test seam for advancing time in undo retention tests.
var undoNow = time.Now

// undoRetentionTestOverride lets unit tests set small exact bounds without clamping floors.
var undoRetentionTestOverride *undoRetentionPolicy

type undoRetentionPolicy struct {
	MaxRuns  int
	MaxBytes int64
	MaxAge   time.Duration
}

type undoRunMeta struct {
	id      int64
	path    string
	size    int64
	modTime time.Time
}

func clampUndoInt(n, minVal, maxVal int) int {
	if n < minVal {
		return minVal
	}
	if n > maxVal {
		return maxVal
	}
	return n
}

func loadUndoRetentionPolicy() undoRetentionPolicy {
	if undoRetentionTestOverride != nil {
		return *undoRetentionTestOverride
	}
	pol := undoRetentionPolicy{
		MaxRuns:  undoMaxRunsDefault,
		MaxBytes: int64(undoMaxMBDefault) << 20,
		MaxAge:   time.Duration(undoMaxDaysDefault) * 24 * time.Hour,
	}
	if root, err := statedir.Dir(); err == nil {
		data, rerr := statedir.ReadFile(filepath.Join(root, "cli-settings.json"))
		known := rerr == nil || errors.Is(rerr, os.ErrNotExist)
		if rerr == nil {
			var s struct {
				UndoMaxRuns int `json:"undoMaxRuns"`
				UndoMaxMB   int `json:"undoMaxMB"`
				UndoMaxDays int `json:"undoMaxDays"`
			}
			if known = json.Unmarshal(data, &s) == nil; known {
				if s.UndoMaxRuns > 0 {
					pol.MaxRuns = clampUndoInt(s.UndoMaxRuns, undoMaxRunsMin, undoMaxRunsMax)
				}
				if s.UndoMaxMB > 0 {
					pol.MaxBytes = int64(clampUndoInt(s.UndoMaxMB, undoMaxMBMin, undoMaxMBMax)) << 20
				}
				if s.UndoMaxDays > 0 {
					pol.MaxAge = time.Duration(clampUndoInt(s.UndoMaxDays, undoMaxDaysMin, undoMaxDaysMax)) * 24 * time.Hour
				}
			}
		}
		if !known { // the owner's limits are unknown: remove no journal by a guess
			pol.MaxRuns, pol.MaxBytes, pol.MaxAge = undoMaxRunsMax, int64(undoMaxMBMax)<<20, undoMaxDaysMax*24*time.Hour
		}
	}
	if v := strings.TrimSpace(os.Getenv("FILEDO_UNDO_MAX_RUNS")); v != "" {
		if n, err := strconv.Atoi(v); err == nil {
			pol.MaxRuns = clampUndoInt(n, undoMaxRunsMin, undoMaxRunsMax)
		}
	}
	if v := strings.TrimSpace(os.Getenv("FILEDO_UNDO_MAX_MB")); v != "" {
		if n, err := strconv.Atoi(v); err == nil {
			pol.MaxBytes = int64(clampUndoInt(n, undoMaxMBMin, undoMaxMBMax)) << 20
		}
	}
	if v := strings.TrimSpace(os.Getenv("FILEDO_UNDO_MAX_DAYS")); v != "" {
		if n, err := strconv.Atoi(v); err == nil {
			pol.MaxAge = time.Duration(clampUndoInt(n, undoMaxDaysMin, undoMaxDaysMax)) * 24 * time.Hour
		}
	}
	return pol
}

func isUndoRunCollectorActive() bool {
	undoRunCollector.Lock()
	active := undoRunCollector.depth > 0
	undoRunCollector.Unlock()
	return active
}

// readUndoChildRunIDs returns child run IDs referenced by a parent run journal.
// Non-parent journals exit after inspecting their first entry line.
func readUndoChildRunIDs(path string) []int64 {
	f, err := os.Open(path)
	if err != nil {
		return nil
	}
	defer f.Close()

	scanner := bufio.NewScanner(f)
	scanner.Buffer(make([]byte, 0, 16*1024), 4*1024*1024)
	lineNo := 0
	var ids []int64
	for scanner.Scan() {
		raw := strings.TrimSpace(scanner.Text())
		if raw == "" {
			continue
		}
		lineNo++
		if lineNo == 1 {
			continue
		}
		if lineNo == 2 && !strings.Contains(raw, `"childRunId"`) && !strings.Contains(raw, `"child_run"`) {
			return nil
		}
		if !strings.Contains(raw, `"childRunId"`) {
			continue
		}
		var ref struct {
			ChildRunID int64 `json:"childRunId"`
		}
		if json.Unmarshal([]byte(raw), &ref) == nil && ref.ChildRunID > 0 {
			ids = append(ids, ref.ChildRunID)
		}
	}
	return ids
}

// readAllUndoChildRunIDs does the same for many journals, side by side: hundreds of
// small files opened one after another held a command up for seconds.
func readAllUndoChildRunIDs(paths []string) [][]int64 {
	found := make([][]int64, len(paths))
	var next atomic.Int64
	var wg sync.WaitGroup
	for range min(16, len(paths)) {
		wg.Go(func() {
			for i := int(next.Add(1)) - 1; i < len(paths); i = int(next.Add(1)) - 1 {
				found[i] = readUndoChildRunIDs(paths[i])
			}
		})
	}
	wg.Wait()
	return found
}

// pruneUndoJournals enforces undo journal retention strictly to policy bounds.
func pruneUndoJournals(dir string) {
	pruneUndoJournalsWithSlack(dir, false, nil)
}

// maybePruneUndoJournals enforces undo journal retention with 10% hysteresis
// so steady-state runs do not take the prune lock on every operation.
func maybePruneUndoJournals(dir string) {
	pruneUndoJournalsWithSlack(dir, true, nil)
}

// pruneUndoJournalsWithSlack first decides whether there is anything to remove; listed is the folder
// as the caller has just read it for that, or nil. What is removed is decided on a new read.
func pruneUndoJournalsWithSlack(dir string, allowSlack bool, listed []os.DirEntry) {
	if dir == "" || isUndoRunCollectorActive() {
		return
	}
	pol := loadUndoRetentionPolicy()
	now := undoNow()

	scanDir := func() (runs []undoRunMeta, activeIDs map[int64]bool, nonActiveCount int, totalBytes int64, anyExpired bool, err error) {
		entries := listed
		listed = nil
		if entries == nil {
			if entries, err = os.ReadDir(dir); err != nil {
				return nil, nil, 0, 0, false, err
			}
		}
		activeIDs = make(map[int64]bool)
		for _, e := range entries {
			if id, ok := parseUndoActiveFilename(e.Name()); ok {
				activeIDs[id] = true
			}
		}
		for _, e := range entries {
			id, ok := parseUndoRunFilename(e.Name())
			if !ok {
				continue
			}
			fi, ierr := e.Info()
			if ierr != nil {
				continue
			}
			meta := undoRunMeta{
				id:      id,
				path:    filepath.Join(dir, e.Name()),
				size:    fi.Size(),
				modTime: fi.ModTime(),
			}
			runs = append(runs, meta)
			totalBytes += meta.size
			if !activeIDs[id] {
				nonActiveCount++
				if pol.MaxAge > 0 && now.Sub(meta.modTime) > pol.MaxAge {
					anyExpired = true
				}
			}
		}
		return runs, activeIDs, nonActiveCount, totalBytes, anyExpired, nil
	}

	runs, _, nonActiveCount, totalBytes, anyExpired, err := scanDir()
	if err != nil || len(runs) == 0 {
		return
	}
	slackRuns := 0
	if allowSlack && pol.MaxRuns >= 50 {
		slackRuns = pol.MaxRuns / 10
	}
	slackBytes := int64(0)
	if allowSlack && pol.MaxBytes >= 4<<20 {
		slackBytes = pol.MaxBytes / 10
	}
	if !anyExpired && (pol.MaxRuns <= 0 || nonActiveCount <= pol.MaxRuns+slackRuns) && (pol.MaxBytes <= 0 || totalBytes <= pol.MaxBytes+slackBytes) {
		return
	}
	wait := 50 * time.Millisecond
	if allowSlack {
		if left, ok := readUndoPruneLeft(dir, now); ok && nonActiveCount <= left.Runs+slackRuns && totalBytes <= left.Bytes+slackBytes {
			return
		}
		wait = -1 // another process is at it already
	}

	unlock, lerr := statedir.Lock(filepath.Join(dir, "prune"), wait)
	if lerr != nil {
		return
	}
	defer unlock()

	runs, activeIDs, nonActiveCount, totalBytes, anyExpired, err := scanDir()
	if err != nil || len(runs) == 0 {
		return
	}
	if !anyExpired && (pol.MaxRuns <= 0 || nonActiveCount <= pol.MaxRuns) && (pol.MaxBytes <= 0 || totalBytes <= pol.MaxBytes) {
		return
	}

	byID := make(map[int64]undoRunMeta, len(runs))
	for _, r := range runs {
		byID[r.id] = r
	}
	sort.Slice(runs, func(i, j int) bool { return runs[i].id > runs[j].id })

	keep := make(map[int64]bool, len(runs))
	keptNonActive := 0
	var keptBytes int64
	stoppedByBudget := false
	holdFloor := undoHoldFloor(dir, pol.MaxAge)

	for _, r := range runs {
		if activeIDs[r.id] || (holdFloor > 0 && r.id >= holdFloor) {
			keep[r.id] = true
			keptBytes += r.size
			continue
		}
		if pol.MaxAge > 0 && now.Sub(r.modTime) > pol.MaxAge {
			continue
		}
		if stoppedByBudget {
			continue
		}
		if keptNonActive == 0 {
			keep[r.id] = true
			keptNonActive++
			keptBytes += r.size
			continue
		}
		if (pol.MaxRuns > 0 && keptNonActive >= pol.MaxRuns) || (pol.MaxBytes > 0 && keptBytes+r.size > pol.MaxBytes) {
			stoppedByBudget = true
			continue
		}
		keep[r.id] = true
		keptNonActive++
		keptBytes += r.size
	}

	level := make([]int64, 0, len(keep))
	for id := range keep {
		level = append(level, id)
	}
	visited := make(map[int64]bool, len(keep))
	for len(level) > 0 {
		paths := make([]string, 0, len(level))
		for _, id := range level {
			if meta, ok := byID[id]; ok && !visited[id] {
				paths = append(paths, meta.path)
			}
			visited[id] = true
		}
		level = level[:0]
		for _, children := range readAllUndoChildRunIDs(paths) {
			for _, childID := range children {
				keep[childID] = true
				if !visited[childID] {
					level = append(level, childID)
				}
			}
		}
	}

	var left undoPruneLeft
	expiredLeft := false
	for _, r := range runs {
		if keep[r.id] || fileExists(undoActivePath(dir, r.id)) || os.Remove(r.path) != nil {
			left.Bytes += r.size
			if !activeIDs[r.id] {
				left.Runs++
				expiredLeft = expiredLeft || pol.MaxAge > 0 && now.Sub(r.modTime) > pol.MaxAge
			}
		}
	}
	if expiredLeft || (pol.MaxRuns > 0 && left.Runs > pol.MaxRuns) || (pol.MaxBytes > 0 && left.Bytes > pol.MaxBytes) {
		if data, err := json.Marshal(left); err == nil {
			_ = statedir.WriteFileAtomic(filepath.Join(dir, undoPruneLeftName), data, 0o644)
		}
	}
}

// undoPruneLeft is what a prune could not remove although it is over the limits:
// the steps of a long chain, the runs of a live process. Without it every start
// of filedo pruned again, for nothing, until the chain itself was removed.
type undoPruneLeft struct {
	Runs  int   `json:"runs"`
	Bytes int64 `json:"bytes"`
}

const (
	undoPruneLeftName = "prune.left"
	undoPruneRetry    = time.Hour // by then a holder may have ended, a run expired
)

func readUndoPruneLeft(dir string, now time.Time) (left undoPruneLeft, ok bool) {
	path := filepath.Join(dir, undoPruneLeftName)
	fi, err := os.Stat(path)
	if err != nil {
		return left, false
	}
	if age := now.Sub(fi.ModTime()); age > undoPruneRetry || age < -time.Minute {
		return left, false
	}
	data, err := statedir.ReadFile(path)
	return left, err == nil && json.Unmarshal(data, &left) == nil
}
