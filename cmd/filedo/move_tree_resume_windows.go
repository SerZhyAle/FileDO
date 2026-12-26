//go:build windows

package main

// The note a folder move to another drive keeps while it runs. Such a move
// fills its destination file by file. Cut off, it leaves a destination folder
// that exists, and "move <folder> <existing folder>" means "put it inside" -
// so the repeated command, with --resume as FileDO itself advises, tore the
// tree in two. The note says that this folder is the target itself.

import (
	"fmt"
	"os"
	"strings"
	"time"
)

const (
	moveTreeSchema  = "filedo-move-tree"
	moveTreeVersion = 1
	// moveTreeBirthWindow is how long after the note the move may have made its
	// destination folder. A folder made outside it is somebody else's.
	moveTreeBirthWindow = 30 * time.Second
)

// runOwner names the process that works on something, so that a second run
// never takes the work of a living one for the rest of an interrupted one.
type runOwner struct {
	PID      int   `json:"pid,omitempty"`
	PIDStart int64 `json:"pidStart,omitempty"`
}

func thisRunOwner() runOwner {
	return runOwner{PID: os.Getpid(), PIDStart: ownProcessStartTime()}
}

// otherAlive reports whether another process owns the work and still runs.
func (o runOwner) otherAlive() bool {
	return o.PID > 0 && o.PID != os.Getpid() && o.PIDStart != 0 &&
		processStartTime(o.PID) == o.PIDStart && isWindowsProcessAlive(o.PID)
}

func (o runOwner) refusal(what, dst string) error {
	return &jsonRefusalError{
		code:   10,
		reason: reasonConflict,
		err:    fmt.Errorf("another filedo (process %d) is still %s %s; nothing was changed", o.PID, what, dst),
	}
}

type moveTreeMark struct {
	checkpointEnvelope
	runOwner
	Source      string    `json:"source"`
	Destination string    `json:"destination"`
	StartedAt   time.Time `json:"startedAt"`
}

func moveTreeMarkPath(src, dst string) (string, error) {
	return checkpointPath("movetree", strings.ToLower(canonicalResumePath(src))+"\x00"+strings.ToLower(canonicalResumePath(dst)))
}

// markMoveTree notes that the move of folder src to dst begins. A continued
// move keeps the time of its first start, which the folder's age is read by.
// The move goes on when the note cannot be written.
func markMoveTree(src, dst string, continued bool) {
	p, err := moveTreeMarkPath(src, dst)
	if err != nil {
		return
	}
	now := checkpointNow()
	m := moveTreeMark{runOwner: thisRunOwner(), Source: src, Destination: dst, StartedAt: now}
	if continued {
		var old moveTreeMark
		if loadCheckpointJSON(p, &old) == nil && !old.StartedAt.IsZero() {
			m.StartedAt = old.StartedAt
		}
	}
	m.Schema, m.Version, m.UpdatedAt = moveTreeSchema, moveTreeVersion, now
	sweepExpiredCheckpoints()
	_ = saveCheckpointJSON(p, m)
}

func removeMoveTreeMark(src, dst string) {
	if p, err := moveTreeMarkPath(src, dst); err == nil {
		removeCheckpoint(p)
	}
}

// unfinishedMoveTree reports whether dst is the unfinished destination of an
// interrupted move of src, and when that move began. With --resume the note is
// enough; without it the folder must also be the one that move made, not one
// of the same name made later (after an undo, for example).
// A move that still runs is an error.
func unfinishedMoveTree(src, dst string, dstInfo os.FileInfo, resume bool) (time.Time, bool, error) {
	p, err := moveTreeMarkPath(src, dst)
	if err != nil {
		return time.Time{}, false, nil
	}
	var m moveTreeMark
	if loadCheckpointJSON(p, &m) != nil || m.Schema != moveTreeSchema || m.Version != moveTreeVersion ||
		checkpointNow().Sub(m.UpdatedAt) > checkpointRetention {
		return time.Time{}, false, nil
	}
	if m.otherAlive() {
		return time.Time{}, false, m.refusal("moving this folder to", dst)
	}
	if resume {
		return m.StartedAt, true, nil
	}
	born := getCreationTime(dstInfo)
	if born.Before(m.StartedAt.Add(-3*time.Second)) || born.After(m.StartedAt.Add(moveTreeBirthWindow)) {
		return time.Time{}, false, nil
	}
	return m.StartedAt, true, nil
}
