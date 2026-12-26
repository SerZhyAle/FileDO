//go:build windows

package supervise

import (
	"errors"
	"io/fs"
	"os"
	"path/filepath"
	"time"
)

// Retention is how long the files of a finished run are kept.
const Retention = 14 * 24 * time.Hour

// ForegroundLogPrefix starts the name of a log that a foreground run keeps in the store. It has no record, so it
// expires by its own modification time.
const ForegroundLogPrefix = "fg-"

// PruneExpired removes the record, default log and stop file of every run in dir that ended more than maxAge before
// now. A running run is never touched, and neither is a log outside dir. A run whose supervisor died is recorded as
// ended first, so its files expire too. A damaged record is left alone.
func PruneExpired(dir string, maxAge time.Duration, now time.Time) error {
	return withLock(dir, func() error {
		ids, err := runIDs(dir)
		if err != nil {
			return err
		}
		var failed []error
		for _, id := range ids {
			rec, err := loadLocked(dir, id)
			if err != nil || rec.Status == StatusRunning || rec.FinishedAt.IsZero() || now.Sub(rec.FinishedAt) <= maxAge {
				continue
			}
			// The record goes last: while it is there, a later pass tries the others again.
			for _, ext := range []string{".log", ".stop", ".json"} {
				if err := os.Remove(runFile(dir, id, ext)); err != nil && !errors.Is(err, fs.ErrNotExist) {
					failed = append(failed, err)
					break
				}
			}
		}
		logs, err := filepath.Glob(filepath.Join(dir, ForegroundLogPrefix+"*.log"))
		if err != nil {
			return err
		}
		for _, path := range logs {
			// A running program holds its log open, so Windows refuses the removal.
			if info, err := os.Stat(path); err == nil && now.Sub(info.ModTime()) > maxAge {
				_ = os.Remove(path)
			}
		}
		return errors.Join(failed...)
	})
}
