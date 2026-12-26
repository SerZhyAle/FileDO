// Package histstore keeps the history of filedoserv: lines in segments, what was
// watched and what was not, and the limits of age and size. It makes no Windows
// call and knows nothing of processes or folders beyond the members of its lines.
// The clock is passed in.
package histstore

// Version is the format of the segments this package writes. A reader is kept for
// every version that was ever written.
const Version = 1

// The streams of the history.
const (
	Proc   = "proc"
	Load   = "load"
	Folder = "folder"
)

// The kinds of lines.
const (
	KindHead   = "head"
	KindStart  = "start"
	KindEnd    = "end"
	KindLive   = "live"
	KindLoad   = "load"
	KindFolder = "folder"
	KindCover  = "cover"
	KindGap    = "gap"
)

// The reasons of a gap. The list is closed.
const (
	NotRunning  = "not-running"
	Paused      = "paused"
	EventsLost  = "events-lost"
	JournalLost = "journal-lost"
	Filling     = "filling"
	Erased      = "erased"
)

// EndedInGap is the state of an end line of a process that was gone after a gap.
const EndedInGap = "ended-in-gap"

// Line is one line of a stream. K says which members are used. All times are Unix
// milliseconds.
type Line struct {
	K string `json:"k"`
	T int64  `json:"t"`

	Process
	Sample
	Changes
	Span
}

// Process is a start, live or end line. A process is known by PID and Start.
type Process struct {
	PID    uint32 `json:"pid,omitempty"`
	Start  int64  `json:"start,omitempty"`
	PPID   uint32 `json:"ppid,omitempty"`
	PName  string `json:"pname,omitempty"`
	PStart int64  `json:"pstart,omitempty"`
	Name   string `json:"name,omitempty"`
	Cmd    string `json:"cmd,omitempty"` // masked before the line is made
	Cut    bool   `json:"cut,omitempty"`
	Code   uint32 `json:"code,omitempty"`
	State  string `json:"state,omitempty"`
}

// Sample is a load line.
type Sample struct {
	CPU         float64    `json:"cpu,omitempty"`
	MemTotal    uint64     `json:"memTotal,omitempty"`
	MemAvail    uint64     `json:"memAvail,omitempty"`
	Commit      uint64     `json:"commit,omitempty"`
	CommitLimit uint64     `json:"commitLimit,omitempty"`
	Procs       []LoadProc `json:"procs,omitempty"`
}

// LoadProc is one of the heaviest programs of a load line.
type LoadProc struct {
	PID     uint32  `json:"pid"`
	Start   int64   `json:"start"`
	Name    string  `json:"name"`
	Private uint64  `json:"private"`
	Working uint64  `json:"ws"`
	CPU     float64 `json:"cpu"`
}

// Changes is a folder line: the sums of one folder and minute.
type Changes struct {
	Path     string `json:"path,omitempty"`
	Created  int64  `json:"created,omitempty"`
	Deleted  int64  `json:"deleted,omitempty"`
	Changed  int64  `json:"changed,omitempty"`
	MovedIn  int64  `json:"movedIn,omitempty"`
	MovedOut int64  `json:"movedOut,omitempty"`
	Bytes    int64  `json:"bytes,omitempty"`
}

// Span is a cover or gap line. Vol is set in the folder stream only.
type Span struct {
	From   int64  `json:"from,omitempty"`
	To     int64  `json:"to,omitempty"`
	Reason string `json:"reason,omitempty"`
	Vol    string `json:"vol,omitempty"`
}

type head struct {
	K      string `json:"k"`
	V      int    `json:"v"`
	Stream string `json:"stream"`
}

// times returns the earliest and the latest moment a line speaks of.
func (l *Line) times() (first, last int64) {
	first, last = l.T, l.T
	if l.K == KindCover || l.K == KindGap {
		first, last = min(first, l.From), max(last, l.To)
	}
	return first, last
}
