// Package fileduplicates provides functionality for finding and managing duplicate files
package fileduplicates

import (
	"context"
	"errors"
	"io"
	"os"
	"runtime"
	"sync"
	"time"
)

// Constants for duplicate file processing
const (
	MIN_DUPLICATE_FILE_SIZE = 16                // Minimum file size to consider (in bytes)
	QUICK_HASH_SIZE         = 4096              // Size for quick hash sample (4KB)
	MAX_WORKERS             = 24                // Maximum concurrent hash workers
	HASH_CACHE_FILE         = "hash_cache.json" // Filename for hash cache
)

// hashAlgo names the digest every cache entry was computed with. An entry
// carrying another name (the MD5 of older builds) is never trusted.
const hashAlgo = "sha256"

// FileHashType indicates the type of hash
type FileHashType int

const (
	QuickHash FileHashType = iota
	FullHash
)

// DuplicateSelectionMode indicates how to select original files
type DuplicateSelectionMode int

const (
	OldestAsOriginal     DuplicateSelectionMode = iota // Keep oldest file as original
	NewestAsOriginal                                   // Keep newest file as original
	FirstAlphaAsOriginal                               // Keep first alphabetically as original
	LastAlphaAsOriginal                                // Keep last alphabetically as original
)

// DuplicateAction indicates what to do with duplicate files
type DuplicateAction int

const (
	NoAction            DuplicateAction = iota // Just report duplicates
	MoveAction                                 // Move duplicates to target directory
	DeleteAction                               // Delete duplicates
	ArchiveDeleteAction                        // Pack duplicates into a verified archive, then delete
)

// ArchiveSummary records the backup archive created and verified before
// deleting duplicate files under ArchiveDeleteAction (FILEDO-0332).
type ArchiveSummary struct {
	Path         string
	KeptZipPath  string
	Sealed       bool
	Verified     bool
	Level        int
	FileCount    int64
	SourceBytes  int64
	ArchiveBytes int64
}

// ConflictPolicy names how MoveAction handles an existing file at TargetDir
// (FILEDO-0323). ConflictDefault preserves the legacy name_(n).ext behavior.
type ConflictPolicy string

const (
	ConflictDefault ConflictPolicy = ""
	ConflictKeep    ConflictPolicy = "keep"
	ConflictReplace ConflictPolicy = "replace"
	ConflictNewer   ConflictPolicy = "newer"
	ConflictRename  ConflictPolicy = "rename"
	ConflictFail    ConflictPolicy = "fail"
)

// DuplicateFileInfo stores information about a file for duplicate detection
type DuplicateFileInfo struct {
	Path        string
	Size        int64
	QuickHash   string    // Hash of first few KB
	FullHash    string    // Complete file hash
	LastAccess  time.Time // When the file was last accessed
	CreatedTime time.Time // When the file was created (the creation time on Windows)
	ModTime     time.Time // When the file was last modified
	IsOriginal  bool      // Whether this file is considered the original

	// The object behind the name (DUP-05, DUP-06). Two paths with the same
	// volume serial and file index are one file - a hard link or a second
	// spelling - and never a pair of duplicates. ChangeTime moves on every
	// write, including one that restores the size and the modification time.
	VolSerial  uint32
	FileIndex  uint64
	ChangeTime time.Time
	HardLinks  uint32
	identified bool
	online     bool // the content is not on this disk (DuplicateOptions.IsOnlineOnly)
}

// HashCache stores file hashes for reuse between runs
type HashCache struct {
	Entries  map[string]CacheEntry
	mutex    sync.RWMutex
	loadedAt time.Time
}

// CacheEntry represents a single cached hash entry.
//
// The key is the absolute path. A cached hash is only valid while the file on
// disk still has the same size and modification time (the permanent
// invariant, and only its floor) and the same volume serial, file index and
// change time, and while the entry was computed with the current digest.
// Nothing is ever deleted on the strength of a cached hash alone: the files
// are compared byte for byte first.
type CacheEntry struct {
	Path       string
	Size       int64
	ModTime    time.Time
	QuickHash  string
	FullHash   string
	LastSeen   time.Time
	VolSerial  uint32
	FileIndex  uint64
	ChangeTime time.Time
	Algo       string
}

// Worker pool for parallel hash calculation
type HashWorker struct {
	jobs        chan hashJob
	results     chan hashResult
	workerCount int
	wg          sync.WaitGroup
	stop        func() bool
}

type hashJob struct {
	file DuplicateFileInfo
	mode FileHashType
}

type hashResult struct {
	file DuplicateFileInfo
	err  error
}

// Options for duplicate file processing
type DuplicateOptions struct {
	OutputPath          string                 // Path to output file
	OutputFileSpecified bool                   // Whether output file was specified
	PlanOutPath         string                 // Path to machine-readable preview plan JSON (read-only scan)
	Verbose             bool                   // Whether to print verbose output
	SelectionMode       DuplicateSelectionMode // How to select original files
	SelectionModeSet    bool                   // Whether a rule word (old/new/abc/xyz) was given
	Action              DuplicateAction        // What to do with duplicates
	TargetDir           string                 // Where to move duplicates
	ConflictPolicy      ConflictPolicy         // How MoveAction resolves collisions at TargetDir
	DryRun              bool                   // Simulate without deleting, moving, or creating target dirs
	IsDevice            bool                   // Whether root path is a device
	BatchMode           bool                   // -y / --yes: no per-file prompt
	RequireUnchanged    bool                   // --require-unchanged: apply a plan only when all of it is still current
	Permanent           bool                   // --permanent / --no-undo: bypass Recycle Bin and undo journal
	StopOnError         bool                   // stop immediately after the first failed/refused item
	WorkerCount         int                    // >0 overrides optimal hash worker count
	ExtraRoots          []string               // Additional scan roots (--root / --dir)
	PreferDirs          []string               // Preferred keep folders (--prefer-dir), in priority order
	ArchivePath         string                 // Destination folder or file path for ArchiveDeleteAction
	ArchiveSealed       bool                   // Seal the backup archive as .fd-sec (sec / --sec)
	ArchiveKeepZip      bool                   // Keep the intermediate zip when ArchiveSealed is true (keep-zip / --keep-zip)
	ArchiveLevel        int                    // Zip compression level (-1 = auto probe, 0..9 explicit)
	ArchiveCred         string                 // Credential token (p:..., pf:..., pe:..., k:...) for ArchiveSealed
	PruneEmptyDirs      bool                   // Remove directories that became empty after removing/moving duplicates

	// Optional undo/Recycle-Bin and archive hooks wired by cmd/filedo. When nil,
	// package callers fall back to os.Remove and moveNoReplace.
	PreflightFunc func(victims []DuplicateFileInfo) error
	// ProgressFunc, when set, hears every hashed candidate: the stage
	// ("quick hash" or "full hash"), files and bytes done and the stage's
	// totals. It is called from several goroutines (FILEDO-0412).
	ProgressFunc    func(stage string, done, total, doneBytes, totalBytes int64)
	ArchiveFunc     func(victims []DuplicateFileInfo, roots []string) (ArchiveSummary, error)
	DeleteFunc      func(path string, size int64) error
	DeleteBatchFunc func(items []DuplicateFileInfo) []error
	MoveFunc        func(ctx context.Context, src, dst string, size int64) error
	ReplaceMoveFunc func(ctx context.Context, src, dst string, size int64) error

	// Interactive says a person can answer a prompt on Input. The caller
	// decides it (a console, and no machine stop channel); the default is
	// false, so a deleting run with no -y and nobody to ask is refused.
	Interactive bool
	// Input is where answers are read; nil means os.Stdin.
	Input io.Reader
	// Context and Stop end the run early: both are checked in the walk, in
	// the hashing loops and before every delete or move.
	Context context.Context
	Stop    func() bool

	// SkipOnlineOnly (--skip-online-only) leaves an online-only file unopened:
	// it is in no group and is listed in the result (FILEDO-1707).
	SkipOnlineOnly bool
	// IsOnlineOnly answers from the directory listing, without opening the
	// file. The caller supplies it; nil means no file is online-only.
	IsOnlineOnly func(os.FileInfo) bool

	// Words ParseArguments could not accept, kept for Validate.
	problems []string
}

// Default options for duplicate processing
func DefaultOptions() DuplicateOptions {
	return DuplicateOptions{
		OutputPath:          "duplicates.lst",
		OutputFileSpecified: false,
		Verbose:             true,
		SelectionMode:       NewestAsOriginal,
		Action:              NoAction,
		TargetDir:           "",
		IsDevice:            false,
		BatchMode:           false,
		ArchiveLevel:        -1,
	}
}

// ErrStopped reports a run that was asked to stop before it finished. What it
// already deleted or moved is in the message and in the result.
var ErrStopped = errors.New("stopped before the work was finished")

// ErrConflict reports a destination collision under --on-conflict fail.
var ErrConflict = errors.New("destination conflict")

// UsageError is a run refused before it touched anything: the words were
// wrong, or the run would delete with nobody to ask and no -y.
type UsageError struct{ Msg string }

func (e *UsageError) Error() string { return e.Msg }

// IsUsageError reports whether err is (or wraps) a UsageError.
func IsUsageError(err error) bool {
	var ue *UsageError
	return errors.As(err, &ue)
}

// GetOptimalWorkerCount returns optimal number of workers based on CPU cores
func GetOptimalWorkerCount() int {
	cores := runtime.NumCPU()
	workers := cores - 1
	if workers < 2 {
		workers = 2
	}
	if workers > MAX_WORKERS {
		workers = MAX_WORKERS
	}
	return workers
}
