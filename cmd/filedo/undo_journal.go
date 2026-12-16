//go:build windows

package main

import (
	"bufio"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"sort"
	"strconv"
	"strings"
	"sync"
	"time"

	"filedo/fsx"
	"filedo/statedir"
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
)

type undoJournalLine struct {
	Kind string `json:"kind"`

	// Header fields
	RunID        int64     `json:"runId,omitempty"`
	Operation    string    `json:"operation,omitempty"`
	CreatedAt    time.Time `json:"createdAt,omitempty"`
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
	NewSize        int64  `json:"newSize,omitempty"`
	NewMtime       string `json:"newMtime,omitempty"`
	NewSha256      string `json:"newSha256,omitempty"`
	ChildRunID     int64  `json:"childRunId,omitempty"`

	// Finish fields
	FinishedAt     time.Time `json:"finishedAt,omitempty"`
	Status         string    `json:"status,omitempty"`
	AffectedFiles  int64     `json:"affectedFiles,omitempty"`
	AffectedBytes  int64     `json:"affectedBytes,omitempty"`
	DisplacedBytes int64     `json:"displacedBytes,omitempty"`

	// Undo fields
	UndoStatus string    `json:"undoStatus,omitempty"`
	Reason     string    `json:"reason,omitempty"`
	UndoneAt   time.Time `json:"undoneAt,omitempty"`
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
	NewSize        int64
	NewMtime       time.Time
	NewSha256      string
	ChildRunID     int64
	UndoStatus     string
	UndoReason     string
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
	if raw, rerr := os.ReadFile(metaPath); rerr == nil && len(raw) > 0 {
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
	if err := statedir.WriteFileAtomic(metaPath, data, 0o644); err != nil {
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
}

func openUndoJournal(header undoRunHeader) (*undoJournalWriter, error) {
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

	activePath := undoActivePath(dir, id)
	if err := statedir.WriteFileAtomic(activePath, []byte(fmt.Sprintf("%d\n", os.Getpid())), 0o600); err != nil {
		return nil, err
	}

	logPath := undoRunLogPath(dir, id)
	f, err := os.OpenFile(logPath, os.O_CREATE|os.O_WRONLY|os.O_APPEND, 0o644)
	if err != nil {
		_ = os.Remove(activePath)
		return nil, err
	}

	w := &undoJournalWriter{
		runID:      id,
		dir:        dir,
		logPath:    logPath,
		activePath: activePath,
		file:       f,
	}
	if err := w.appendLine(undoJournalLine{
		Kind:         undoJournalHeader,
		RunID:        header.RunID,
		Operation:    header.Operation,
		CreatedAt:    header.CreatedAt,
		Summary:      header.Summary,
		Undoable:     header.Undoable,
		Storage:      header.Storage,
		PlannedFiles: header.PlannedFiles,
		PlannedBytes: header.PlannedBytes,
	}); err != nil {
		_ = f.Close()
		_ = os.Remove(activePath)
		return nil, err
	}
	return w, nil
}

// flushUndoJournal makes a journal line durable before the file it describes is
// touched. It is a variable so the delete scaling test can measure FileDO's own
// per-file work instead of the disk's flush latency.
var flushUndoJournal = (*os.File).Sync

func (w *undoJournalWriter) appendLinesLocked(lines []undoJournalLine) error {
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
		return err
	}
	return flushUndoJournal(w.file)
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
	return w.appendLinesLocked(stamped)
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

	scanner := bufio.NewScanner(f)
	scanner.Buffer(make([]byte, 0, 64*1024), 8*1024*1024)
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
				e = &undoEntryState{Seq: line.Seq}
				bySeq[line.Seq] = e
				seqOrder = append(seqOrder, line.Seq)
			}
			applyEntryLine(e, line)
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
	if line.ChildRunID > 0 {
		e.ChildRunID = line.ChildRunID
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
	for _, e := range entries {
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
		return
	}

	for _, e := range st.Entries {
		if e.Phase == undoPhaseDone || e.Phase == undoPhaseAborted {
			continue
		}
		reconcileInterruptedEntry(logPath, st.Header.CreatedAt, e)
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
	_ = appendUndoLineToRun(logPath, undoJournalLine{
		Kind:           undoJournalFinish,
		FinishedAt:     time.Now(),
		Status:         "interrupted",
		AffectedFiles:  affectedFiles,
		AffectedBytes:  affectedBytes,
		DisplacedBytes: displacedBytes,
	})
	_ = os.Remove(activePath)
}

func reconcileInterruptedEntry(logPath string, createdAt time.Time, e *undoEntryState) {
	switch e.Op {
	case undoOpDelete, undoOpDeleteDir:
		if _, err := os.Lstat(e.Src); err == nil {
			e.Phase = undoPhaseAborted
			_ = appendUndoLineToRun(logPath, undoJournalLine{
				Kind:  undoJournalEntry,
				Seq:   e.Seq,
				Op:    e.Op,
				Phase: undoPhaseAborted,
			})
			return
		}
		rec, ok := undoRecycle.FindRecycled(e.Src, createdAt)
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
		_ = appendUndoLineToRun(logPath, line)

	case undoOpReplace:
		partial := e.Dst + fsx.PartialSuffix
		if e.Phase == undoPhaseIntent {
			if rec, ok := undoRecycle.FindRecycled(e.Dst, createdAt); ok {
				e.VolumeRoot = rec.VolumeRoot
				e.RecycleInfo = rec.InfoPath
				e.RecycleData = rec.DataPath
				if _, derr := os.Lstat(e.Dst); derr == nil && !fileExists(partial) {
					e.Phase = undoPhaseDone
				} else {
					_ = os.Remove(partial)
					e.Phase = undoPhaseRecycled
				}
				_ = appendUndoLineToRun(logPath, undoJournalLine{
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
			_ = os.Remove(partial)
			e.Phase = undoPhaseAborted
			_ = appendUndoLineToRun(logPath, undoJournalLine{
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
			_ = appendUndoLineToRun(logPath, undoJournalLine{
				Kind:  undoJournalEntry,
				Seq:   e.Seq,
				Op:    e.Op,
				Phase: undoPhaseDone,
			})
			return
		}
		_ = os.Remove(partial)

	case undoOpCreate:
		_ = os.Remove(e.Dst + fsx.PartialSuffix)
		if _, derr := os.Lstat(e.Dst); derr == nil {
			e.Phase = undoPhaseDone
		} else {
			e.Phase = undoPhaseAborted
		}
		_ = appendUndoLineToRun(logPath, undoJournalLine{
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
		_ = appendUndoLineToRun(logPath, undoJournalLine{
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
		_ = appendUndoLineToRun(logPath, undoJournalLine{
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
		_ = appendUndoLineToRun(logPath, undoJournalLine{
			Kind:  undoJournalEntry,
			Seq:   e.Seq,
			Op:    e.Op,
			Phase: e.Phase,
		})

	case undoOpMoveReplace:
		if e.DstRecycleData == "" {
			if rec, ok := undoRecycle.FindRecycled(e.Dst, createdAt); ok {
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
		_ = appendUndoLineToRun(logPath, undoJournalLine{
			Kind:           undoJournalEntry,
			Seq:            e.Seq,
			Op:             e.Op,
			Phase:          e.Phase,
			DstVolumeRoot:  e.DstVolumeRoot,
			DstRecycleInfo: e.DstRecycleInfo,
			DstRecycleData: e.DstRecycleData,
		})

	case undoOpMoveCross:
		_ = os.Remove(e.Dst + fsx.PartialSuffix)
		_, srcErr := os.Lstat(e.Src)
		_, dstErr := os.Lstat(e.Dst)
		if e.DstRecycleData == "" {
			if rec, ok := undoRecycle.FindRecycled(e.Dst, createdAt); ok {
				e.DstVolumeRoot = rec.VolumeRoot
				e.DstRecycleInfo = rec.InfoPath
				e.DstRecycleData = rec.DataPath
			}
		}
		if errors.Is(srcErr, os.ErrNotExist) {
			rec, ok := undoRecycle.FindRecycled(e.Src, createdAt)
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
			_ = appendUndoLineToRun(logPath, line)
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
		_ = appendUndoLineToRun(logPath, undoJournalLine{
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
	case undoOpCreate, undoOpCreateDir:
		return true
	case undoOpChildRun:
		return isChildRunRecoverable(e.ChildRunID, map[int64]bool{})
	case undoOpMove:
		return fileExists(e.Dst)
	case undoOpMoveReplace:
		if fileExists(e.Dst) {
			return true
		}
		return e.DstRecycleData != "" && undoRecycle.Exists(recycleRecord{InfoPath: e.DstRecycleInfo, DataPath: e.DstRecycleData})
	case undoOpMoveCross:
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
