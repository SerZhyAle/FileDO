//go:build windows

// Package dirwatch reports what is created, modified, deleted and renamed in a
// folder, as a stream that runs until it is stopped (FILEDO-1251, design of
// FILEDO-0962 section 3).
//
// A local folder is watched with ReadDirectoryChangesW. A network folder, or a
// file system that refuses that call, is compared snapshot to snapshot; a rename
// is then a deletion and a creation. Lost notifications are never silent: an
// Overflow event is sent and the difference from a fresh snapshot follows it.
//
// Links to other folders are reported as entries and never followed.
package dirwatch

import (
	"errors"
	"strings"
	"time"

	"filedo/fsx"
)

// Kind says what happened.
type Kind string

const (
	Created  Kind = "created"
	Modified Kind = "modified"
	Deleted  Kind = "deleted"
	Renamed  Kind = "renamed"
	Overflow Kind = "overflow" // notifications were lost; the difference follows
	RootGone Kind = "rootGone" // the watched folder is gone; the stream ends
)

// Mode says how the folder is watched.
type Mode string

const (
	ModeNotify Mode = "notify"
	ModePoll   Mode = "poll"
)

// Event is one change. Path and OldPath are relative to the watched folder and
// are empty for Overflow and RootGone.
type Event struct {
	Kind    Kind
	Path    string
	OldPath string // the former name, for Renamed only
	IsDir   bool   // as far as it is known; a folder gets no Modified event
}

const (
	// DefaultDebounce is the usual merge window.
	DefaultDebounce = 200 * time.Millisecond
	// DefaultPollInterval is the time between two snapshots in ModePoll.
	DefaultPollInterval = time.Second

	// a path that never goes quiet is still reported every maxWindows windows
	maxWindows    = 10
	notifyBufSize = 64 * 1024
)

// ErrRootGone ends a watch whose folder was removed or renamed.
var ErrRootGone = errors.New("the watched folder is gone")

// Options describes one watch.
type Options struct {
	Root      string
	Recursive bool
	// Include, when not empty, keeps only entries whose name fits one mask.
	Include []string
	// Exclude hides an entry whose name fits, and everything under it.
	Exclude []string
	// Debounce merges the changes of one path inside the window; 0 turns it off.
	Debounce time.Duration
	// Poll forces ModePoll.
	Poll         bool
	PollInterval time.Duration // 0 means DefaultPollInterval

	bufSize int // tests only: a small buffer forces an overflow
}

func matchAny(masks []string, name string) bool {
	for _, m := range masks {
		if fsx.MatchName(m, name) {
			return true
		}
	}
	return false
}

// excluded reports whether rel or a folder above it is excluded.
func (o *Options) excluded(rel string) bool {
	if len(o.Exclude) == 0 {
		return false
	}
	for _, part := range strings.Split(rel, `\`) {
		if matchAny(o.Exclude, part) {
			return true
		}
	}
	return false
}

// wanted reports whether events of rel are to be reported.
func (o *Options) wanted(rel string) bool {
	if o.excluded(rel) {
		return false
	}
	return len(o.Include) == 0 || matchAny(o.Include, rel[strings.LastIndexByte(rel, '\\')+1:])
}

// filter applies the masks. A rename across the masks becomes a creation or a
// deletion.
func (o *Options) filter(e Event) (Event, bool) {
	if e.Kind != Renamed {
		return e, o.wanted(e.Path)
	}
	was, is := o.wanted(e.OldPath), o.wanted(e.Path)
	switch {
	case was && is:
		return e, true
	case is:
		return Event{Kind: Created, Path: e.Path, IsDir: e.IsDir}, true
	case was:
		return Event{Kind: Deleted, Path: e.OldPath, IsDir: e.IsDir}, true
	}
	return e, false
}
