package servwire

import (
	"strings"
	"time"
	"unicode"
)

// File activity actions reported across sessions via OpFileActivity.
const (
	FileActivityActionRead    = "read"
	FileActivityActionWrite   = "write"
	FileActivityActionReplace = "replace"
	FileActivityActionDelete  = "delete"
	FileActivityActionMove    = "move"
)

// Field and batch bounds for OpFileActivity requests.
const (
	MaxFileActivitySessionBytes = 128
	MaxFileActivityProgramBytes = 64
	MaxFileActivityVersionBytes = 80
	MaxFileActivityPathBytes    = 4096
	MaxFileActivityBatch        = 64
)

// FileActivityRequest records and/or queries recent cross-session file activity.
// At least one of Record or Query must be non-empty.
type FileActivityRequest struct {
	Session string              `json:"session"`
	Program string              `json:"program,omitempty"`
	Record  []FileActivityEvent `json:"record,omitempty"`
	Query   []string            `json:"query,omitempty"`
}

// FileActivityEvent is one file activity touch to record for the caller session.
type FileActivityEvent struct {
	Path    string `json:"path"`
	Action  string `json:"action"`
	Version string `json:"version,omitempty"`
}

// FileActivityAnswer returns peer activity hints for queried paths.
// Only queried paths with at least one peer from another session are included.
type FileActivityAnswer struct {
	AsOf  time.Time              `json:"asOf"`
	Files []FileActivitySnapshot `json:"files,omitempty"`
}

// FileActivitySnapshot lists other sessions that recently touched Path.
type FileActivitySnapshot struct {
	Path   string             `json:"path"`
	Others []FileActivityPeer `json:"others"`
}

// FileActivityPeer describes another session's latest recorded touch of a file.
type FileActivityPeer struct {
	Session    string    `json:"session"`
	Program    string    `json:"program,omitempty"`
	Action     string    `json:"action"`
	Version    string    `json:"version,omitempty"`
	At         time.Time `json:"at"`
	AgoSeconds int64     `json:"agoSeconds"`
}

// IsFileActivityAction reports whether action is in the closed set of activity actions.
func IsFileActivityAction(action string) bool {
	switch action {
	case FileActivityActionRead, FileActivityActionWrite, FileActivityActionReplace,
		FileActivityActionDelete, FileActivityActionMove:
		return true
	}
	return false
}

func hasControlChar(s string) bool {
	for _, r := range s {
		if unicode.IsControl(r) {
			return true
		}
	}
	return false
}

func validFileActivityText(s string, maxBytes int, required bool) bool {
	if len(s) > maxBytes || hasControlChar(s) {
		return false
	}
	if required && (len(s) == 0 || strings.TrimSpace(s) == "") {
		return false
	}
	return true
}

func (r *FileActivityRequest) valid() bool {
	if r == nil {
		return false
	}
	if !validFileActivityText(r.Session, MaxFileActivitySessionBytes, true) {
		return false
	}
	if !validFileActivityText(r.Program, MaxFileActivityProgramBytes, false) {
		return false
	}
	if len(r.Record) > MaxFileActivityBatch || len(r.Query) > MaxFileActivityBatch {
		return false
	}
	if len(r.Record) == 0 && len(r.Query) == 0 {
		return false
	}
	for _, ev := range r.Record {
		if !validFileActivityText(ev.Path, MaxFileActivityPathBytes, true) ||
			!IsFileActivityAction(ev.Action) ||
			!validFileActivityText(ev.Version, MaxFileActivityVersionBytes, false) {
			return false
		}
	}
	for _, p := range r.Query {
		if !validFileActivityText(p, MaxFileActivityPathBytes, true) {
			return false
		}
	}
	return true
}
