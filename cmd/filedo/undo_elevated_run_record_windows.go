//go:build windows

package main

import (
	"crypto/sha256"
	"encoding/hex"
	"fmt"
	"hash"
	"path/filepath"
	"strconv"
	"strings"
	"time"

	"filedo/sysfolders"
)

// Elevated run records (FILEDO-1677).
//
// Some verbs (a plain copy, compare with delete, the duplicate finder) may work
// inside a protected folder, and their elevated undo has to keep working. The journal itself
// proves nothing, so an elevated run that wrote such a path leaves the length
// and SHA-256 of the bytes it wrote itself under HKLM, which only another
// elevated process can change. The sum is taken from the written buffers and
// never read back from the file, so a line added by anyone else breaks it.

const (
	elevatedUndoRunsRegKey     = `Software\FileDO\ElevatedUndoRuns`
	elevatedUndoRunValuePrefix = elevatedUndoTaskValuePrefix // the prefix the shared pruning keeps to
)

type elevatedRunTrustStore interface {
	Write(name, meta string) error
	Read(name string) (meta string, ok bool, err error)
	Delete(name string) error
}

var elevatedRunTrust elevatedRunTrustStore = hklmTrustKey(elevatedUndoRunsRegKey)

// elevatedRunRecordName names the record: run numbers repeat across state folders.
func elevatedRunRecordName(logPath string) string {
	sum := sha256.Sum256([]byte(strings.ToLower(filepath.Clean(logPath))))
	return elevatedUndoRunValuePrefix + hex.EncodeToString(sum[:])
}

// elevatedRecordScope lists the places where an elevated run may be trusted.
func elevatedRecordScope() []string {
	dirs := append(sysfolders.WindowsDirs(), sysfolders.ProgramFilesDirs()...)
	for _, lad := range sysfolders.LocalAppDataDirs() {
		dirs = append(dirs, filepath.Join(lad, "FileDO"))
	}
	if exe := runningFileDOExecutable(); exe != "" {
		dirs = append(dirs, filepath.Dir(exe))
	}
	return dirs
}

func inElevatedRecordScope(dirs []string, path string) bool {
	if strings.TrimSpace(path) == "" {
		return false
	}
	clean := filepath.Clean(path)
	for _, dir := range dirs {
		if canonicalWithin(clean, dir) {
			return true
		}
	}
	return false
}

// elevatedRunSum follows the bytes one elevated journal writer puts on disk.
type elevatedRunSum struct {
	sum       hash.Hash
	length    int64
	scope     []string
	protected bool
}

func newElevatedRunSum() *elevatedRunSum {
	return &elevatedRunSum{sum: sha256.New(), scope: elevatedRecordScope()}
}

// add takes the lines just written and their exact bytes.
func (s *elevatedRunSum) add(lines []undoJournalLine, written []byte) {
	if s == nil {
		return
	}
	s.sum.Write(written)
	s.length += int64(len(written))
	for i := 0; i < len(lines) && !s.protected; i++ {
		s.protected = lines[i].Kind == undoJournalEntry &&
			(inElevatedRecordScope(s.scope, lines[i].Src) || inElevatedRecordScope(s.scope, lines[i].Dst))
	}
}

// record is best effort: without it the undo of the protected paths is refused.
func (s *elevatedRunSum) record(logPath string, runID int64) {
	if s == nil || !s.protected {
		return
	}
	_ = elevatedRunTrust.Write(elevatedRunRecordName(logPath), fmt.Sprintf("run=%d;len=%d;sha256=%x;at=%s",
		runID, s.length, s.sum.Sum(nil), time.Now().UTC().Format(time.RFC3339)))
}

// recordedElevatedLength is how many leading bytes of the journal an elevated
// run is proven to have written; 0 when nothing is proven.
func recordedElevatedLength(logPath string, data []byte) int64 {
	meta, ok, err := elevatedRunTrust.Read(elevatedRunRecordName(logPath))
	if err != nil || !ok {
		return 0
	}
	var length int64
	var want string
	for _, part := range strings.Split(meta, ";") {
		if v, found := strings.CutPrefix(part, "len="); found {
			length, _ = strconv.ParseInt(v, 10, 64)
		} else if v, found := strings.CutPrefix(part, "sha256="); found {
			want = v
		}
	}
	if length <= 0 || length > int64(len(data)) {
		return 0
	}
	if sum := sha256.Sum256(data[:length]); hex.EncodeToString(sum[:]) != want {
		return 0
	}
	return length
}

// forgetElevatedRun drops the record of a run that was undone whole.
func forgetElevatedRun(logPath string, entries []*undoEntryState) {
	for _, e := range entries {
		if e.elevatedRecorded {
			_ = elevatedRunTrust.Delete(elevatedRunRecordName(logPath))
			return
		}
	}
}
