//go:build windows

package supervise

import (
	"errors"
	"io/fs"
	"os"
	"path/filepath"
	"strings"
	"time"
)

// Retention is how long the files of a finished run are kept.
const Retention = 14 * 24 * time.Hour

// ForegroundLogPrefix starts the name of a log that a foreground run keeps in the store. It has no record, so it
// expires by its own modification time.
const ForegroundLogPrefix = "fg-"

func isInsideDir(dir, path string) bool {
	if path == "" {
		return false
	}
	absDir, err := filepath.Abs(dir)
	if err != nil {
		return false
	}
	absPath, err := filepath.Abs(path)
	if err != nil {
		return false
	}
	if !filepath.IsAbs(absDir) || !filepath.IsAbs(absPath) {
		return false
	}
	rel, err := filepath.Rel(strings.ToLower(filepath.Clean(absDir)), strings.ToLower(filepath.Clean(absPath)))
	if err != nil {
		return false
	}
	return rel != "." && rel != ".." && !strings.HasPrefix(rel, ".."+string(filepath.Separator))
}

func removeInsideDir(dir string, paths []string) {
	for _, p := range paths {
		if isInsideDir(dir, p) {
			_ = os.Remove(p)
		}
	}
}

// PruneExpired removes the record, default logs, stop files, and any run-owned MCP input files inside dir for every
// run that ended more than maxAge before now. A running run is never touched, and neither is any file outside dir.
// A run whose supervisor died is recorded as ended first, so its files expire too. A damaged record is left alone.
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
			recordPath := runFile(dir, id, ".json")
			targets := []string{
				runFile(dir, id, ".log"),
				runFile(dir, id, ".err.log"),
				runFile(dir, id, ".stop"),
				runFile(dir, id, ".child.stop"),
				runFile(dir, id, ".stdin"),
			}
			for _, p := range []string{rec.Config.ErrLogPath, rec.Config.StopFilePath, rec.Config.StdinPath} {
				if isInsideDir(dir, p) && !samePath(p, recordPath) {
					targets = append(targets, p)
				}
			}
			if rec.MCP != nil {
				for _, p := range rec.MCP.InputFiles {
					if isInsideDir(dir, p) && !samePath(p, recordPath) {
						targets = append(targets, p)
					}
				}
			}
			// The record goes last: while it is there, a later pass tries the others again.
			targets = append(targets, recordPath)
			for _, path := range targets {
				if err := os.Remove(path); err != nil && !errors.Is(err, fs.ErrNotExist) {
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
