// Package servwire is the local channel between "filedo" and the filedoserv
// service: one request line, one answer line, over a named pipe that only one
// account of this computer can open. It carries read requests and one change, the
// state of a Hyper-V guest and the privileged operations of privops, each typed
// and behind an owner's switch; no operation takes a shell command line.
package servwire

import (
	"encoding/hex"
	"io"
	"strings"
	"time"

	"filedo/drivehealth"
	"filedo/fileholders"
	"filedo/hvguests"
	"filedo/inspectrule"
	"filedo/privops"
	"filedo/winevents"
)

// Protocol is the number both programs compare. It is raised with any change of
// what a request or an answer means.
const Protocol = 1

const (
	// PipeName is the pipe the service listens on.
	PipeName = `\\.\pipe\FileDOServ`
	// ServiceName is the service the client accepts as the pipe's server.
	ServiceName = "FileDOServ"

	// MaxAnswer is the maximum serialized byte length of a single service answer line.
	MaxAnswer = 64 << 20

	maxRequest = 64 << 10
	maxAnswer  = MaxAnswer
	pipeBuffer = 256 << 10 // one read of a long answer; 4 KB reads cost several ms per MB
)

// The operations; there are no others.
const (
	OpStatus        = "status"
	OpSizes         = "sizes"
	OpList          = "list"
	OpFileActivity  = "file-activity"
	OpPastProcesses = "past-processes"
	OpPastLoad      = "past-load"
	OpPastFolders   = "past-folders"

	// The questions that need administrator rights; read only but for the last.
	OpHealth     = "health"
	OpProcesses  = "processes"
	OpHolders    = "holders"
	OpEvents     = "events"
	OpLockedFile = "locked-file"
	OpVMs        = "vms" // the Hyper-V guest list
	// OpVMChange changes a guest's state. The service makes it only while the
	// owner's switch of the calling account is on (FILEDO-1440).
	OpVMChange = "vm-change"
)

// MaxVMWaitSeconds bounds how long one "vm-change" waits for the new state.
const MaxVMWaitSeconds = 3600

// maxGuestName, in bytes, is above what Hyper-V lets a guest be named: 100
// characters, up to 300 bytes.
const maxGuestName = 512

// IsAdminOp reports whether op is one of the questions that need administrator
// rights; each of them is noted by the service and can be switched off.
func IsAdminOp(op string) bool {
	switch op {
	case OpHealth, OpProcesses, OpHolders, OpEvents, OpLockedFile, OpVMs, OpVMChange:
		return true
	}
	return IsPrivOp(op)
}

// IsBaseOp reports whether op is one of the operations over the index and the
// history, which are not noted.
func IsBaseOp(op string) bool {
	return op == OpStatus || op == OpSizes || op == OpList || op == OpFileActivity || IsPastOp(op)
}

// IsPastOp reports whether op is one of the read-only history operations.
func IsPastOp(op string) bool {
	return op == OpPastProcesses || op == OpPastLoad || op == OpPastFolders
}

// MaxPastLimit is the largest row limit accepted by the past-* operations.
const MaxPastLimit = 1000

// The refusals; the list is closed.
const (
	RefusalNotIndexed          = "not-indexed"
	RefusalNotReady            = "not-ready"
	RefusalBehind              = "behind"
	RefusalNotFound            = "not-found"
	RefusalTooLarge            = "too-large"
	RefusalUnreadableToService = "unreadable-to-service"
	RefusalBadRequest          = "bad-request"
	RefusalProtocol            = "protocol"
	RefusalNoHistory           = "no-history"
	RefusalNotAllowed          = "not-allowed"  // the rule of the operation says no
	RefusalSwitchedOff         = "switched-off" // installed without the administrator queries
	RefusalBusy                = "busy"
	RefusalFailed              = "failed"
)

// Request is one question. Each operation accepts only its own fields.
type Request struct {
	Protocol int    `json:"protocol"`
	Op       string `json:"op"`
	Path     string `json:"path,omitempty"`
	MaxDepth int    `json:"maxDepth,omitempty"`

	Names   []string   `json:"names,omitempty"`
	MinSize *int64     `json:"minSize,omitempty"`
	MaxSize *int64     `json:"maxSize,omitempty"`
	Newer   *time.Time `json:"newer,omitempty"`
	Older   *time.Time `json:"older,omitempty"`
	Kind    string     `json:"kind,omitempty"`   // "file", "dir", "all"
	SortBy  string     `json:"sortBy,omitempty"` // "name", "size", "mtime"
	Desc    bool       `json:"desc,omitempty"`
	Limit   int        `json:"limit,omitempty"`

	From    *time.Time `json:"from,omitempty"`
	To      *time.Time `json:"to,omitempty"`
	Program string     `json:"program,omitempty"` // exact image name, any case
	Text    string     `json:"text,omitempty"`    // part of the masked command line (past-processes only)

	Drive string `json:"drive,omitempty"` // "C:" (health only)

	Processes []ProcessRef `json:"processes,omitempty"` // processes only

	// Events only, with From, To and Limit. There is no member for query text.
	Channel  string   `json:"channel,omitempty"`
	Source   string   `json:"source,omitempty"`
	Levels   []string `json:"levels,omitempty"`
	EventIDs []uint16 `json:"eventIds,omitempty"`

	// Locked file only. The file is named by the serial number of its volume and
	// its file id, never by a path.
	Volume    uint32     `json:"volume,omitempty"`
	FileID    string     `json:"fileId,omitempty"`    // 32 hex digits
	NotBefore *time.Time `json:"notBefore,omitempty"` // the start of the caller's run

	// "vm-change" only: the guest by exact name, the change (hvguests.IsChange)
	// and how long to wait for the new state.
	Guest       string `json:"guest,omitempty"`
	Change      string `json:"change,omitempty"`
	WaitSeconds int    `json:"waitSeconds,omitempty"`

	// "file-activity" only: cross-session volatile file activity hints.
	FileActivity *FileActivityRequest `json:"fileActivity,omitempty"`

	// Each of the privileged operations carries only its own member.
	PrivService     *privops.ServiceRequest     `json:"privService,omitempty"`
	PrivEnv         *privops.EnvRequest         `json:"privEnv,omitempty"`
	PrivFirewall    *privops.FirewallRequest    `json:"privFirewall,omitempty"`
	PrivHosts       *privops.HostsRequest       `json:"privHosts,omitempty"`
	PrivInstaller   *privops.InstallerRequest   `json:"privInstaller,omitempty"`
	PrivElevatedRun *privops.ElevatedRunRequest `json:"privElevatedRun,omitempty"`
	PrivRollback    *privops.RollbackRequest    `json:"privRollback,omitempty"`
}

// LockedFile is the head of the answer of "locked-file". Size bytes follow the
// answer line, then the line of a Trailer.
type LockedFile struct {
	Size     int64     `json:"size"`
	Created  time.Time `json:"created,omitzero"`
	Modified time.Time `json:"modified,omitzero"`
	CopiedAt time.Time `json:"copiedAt"` // when the shadow copy was made
}

// Trailer is the line after the bytes of a locked file.
type Trailer struct {
	OK      bool   `json:"ok"`
	SHA256  string `json:"sha256,omitempty"`
	Refusal string `json:"refusal,omitempty"`
}

// maxFileLine bounds the answer line and the trailer of a locked file.
const maxFileLine = 64 << 10

// ParseFileID reads the 32 hex digits of a file id.
func ParseFileID(s string) (id [16]byte, ok bool) {
	if len(s) != 2*len(id) {
		return id, false
	}
	_, err := hex.Decode(id[:], []byte(s))
	return id, err == nil
}

// MaxProcesses is the largest number of processes one request may name.
const MaxProcesses = 1024

// ProcessRef names a process as the caller sees it. A number that runs another
// image by now is another process.
type ProcessRef struct {
	PID  uint32 `json:"pid"`
	Name string `json:"name"`
}

// MaxEventFilters is the largest number of levels or event numbers of a request.
const MaxEventFilters = 64

// VMs is the answer of "vms".
type VMs struct {
	Guests []hvguests.Guest `json:"guests"`
}

// MaxEventBytes bounds the entries of one events answer.
const MaxEventBytes = 4 << 20

// Events is the answer of "events", newest first.
type Events struct {
	Events    []winevents.Event `json:"events"`
	Truncated bool              `json:"truncated,omitempty"`
}

// validEvents checks the members of an events request. A channel is a name, not
// a path to a file.
func (r *Request) validEvents() bool {
	if r.Channel == "" || len(r.Channel) > 256 || strings.ContainsAny(r.Channel, `\:`) || len(r.Source) > 256 ||
		len(r.Levels) > MaxEventFilters || len(r.EventIDs) > MaxEventFilters ||
		r.From == nil || r.To == nil || r.To.Before(*r.From) || r.Limit < 1 || r.Limit > winevents.MaxLimit {
		return false
	}
	_, err := winevents.Filter{Source: r.Source, Levels: r.Levels}.Query()
	return err == nil
}

// Process is what the service read of one process; the command line is masked.
type Process struct {
	PID             uint32   `json:"pid"`
	Path            string   `json:"path,omitempty"`
	StartedAt       string   `json:"startedAt,omitempty"`
	StartTicks      int64    `json:"startTicks,omitempty"`
	SessionID       *uint32  `json:"sessionId,omitempty"`
	Account         string   `json:"account,omitempty"`
	WorkingSetBytes *uint64  `json:"workingSetBytes,omitempty"`
	CPUSeconds      *float64 `json:"cpuSeconds,omitempty"`
	CommandLine     string   `json:"commandLine,omitempty"`
	Refused         bool     `json:"refused,omitempty"` // Windows refused the service too
}

// Bounds are the size and age limits of a list request.
func (r *Request) Bounds() inspectrule.Bounds {
	var b inspectrule.Bounds
	if r.MinSize != nil {
		b.HasMinSize, b.MinSize = true, *r.MinSize
	}
	if r.MaxSize != nil {
		b.HasMaxSize, b.MaxSize = true, *r.MaxSize
	}
	if r.Newer != nil {
		b.HasNewer, b.NewerCut = true, *r.Newer
	}
	if r.Older != nil {
		b.HasOlder, b.OlderCut = true, *r.Older
	}
	return b
}

// valid reports whether the request names a known operation and carries only
// that operation's fields, with values a walk or history reader would accept.
func (r *Request) valid() bool {
	listOnly := r.Names != nil || r.MinSize != nil || r.MaxSize != nil || r.Newer != nil || r.Older != nil ||
		r.Kind != "" || r.SortBy != "" || r.Desc || r.Limit != 0
	pastOnly := r.From != nil || r.To != nil || r.Program != "" || r.Text != ""
	if r.MaxDepth < 0 || r.Limit < 0 || (r.Drive != "" && r.Op != OpHealth) || (r.Processes != nil && r.Op != OpProcesses) ||
		(r.Op != OpEvents && (r.Channel != "" || r.Source != "" || r.Levels != nil || r.EventIDs != nil)) {
		return false
	}
	if r.Op != OpLockedFile && (r.Volume != 0 || r.FileID != "" || r.NotBefore != nil) {
		return false
	}
	if r.Op != OpVMChange && (r.Guest != "" || r.Change != "" || r.WaitSeconds != 0) {
		return false
	}
	if r.Op != OpFileActivity && r.FileActivity != nil {
		return false
	}
	if IsPrivOp(r.Op) {
		return r.validPriv()
	}
	if r.hasPrivMember() {
		return false
	}
	switch r.Op {
	case OpFileActivity:
		return !listOnly && !pastOnly && r.Path == "" && r.MaxDepth == 0 && r.FileActivity.valid()
	case OpVMChange:
		return !listOnly && !pastOnly && r.Path == "" && r.MaxDepth == 0 &&
			r.Guest != "" && len(r.Guest) <= maxGuestName && hvguests.IsChange(r.Change) &&
			r.WaitSeconds >= 1 && r.WaitSeconds <= MaxVMWaitSeconds
	case OpHealth:
		return !listOnly && !pastOnly && r.Path == "" && r.MaxDepth == 0 && IsDriveName(r.Drive)
	case OpProcesses:
		if len(r.Processes) == 0 || len(r.Processes) > MaxProcesses {
			return false
		}
		for _, ref := range r.Processes {
			if ref.PID == 0 || ref.Name == "" {
				return false
			}
		}
		return !listOnly && !pastOnly && r.Path == "" && r.MaxDepth == 0
	case OpHolders:
		return !listOnly && !pastOnly && r.Path != "" && r.MaxDepth == 0
	case OpEvents:
		return r.Names == nil && r.MinSize == nil && r.MaxSize == nil && r.Newer == nil && r.Older == nil &&
			r.Kind == "" && r.SortBy == "" && !r.Desc && r.Program == "" && r.Text == "" &&
			r.Path == "" && r.MaxDepth == 0 && r.validEvents()
	case OpLockedFile:
		_, ok := ParseFileID(r.FileID)
		return !listOnly && !pastOnly && r.Path == "" && r.MaxDepth == 0 && ok &&
			r.NotBefore != nil && !r.NotBefore.IsZero()
	case OpStatus, OpVMs:
		return !listOnly && !pastOnly && r.Path == "" && r.MaxDepth == 0
	case OpSizes:
		return !listOnly && !pastOnly && r.Path != ""
	case OpList:
		return !pastOnly && r.Path != "" &&
			(r.Kind == "file" || r.Kind == "dir" || r.Kind == "all") &&
			(r.SortBy == "name" || r.SortBy == "size" || r.SortBy == "mtime")
	case OpPastProcesses, OpPastLoad, OpPastFolders:
		inspectOnly := r.Names != nil || r.MinSize != nil || r.MaxSize != nil || r.Newer != nil || r.Older != nil ||
			r.Kind != "" || r.SortBy != "" || r.Desc || r.MaxDepth != 0
		if inspectOnly || r.From == nil || r.To == nil || r.From.IsZero() || r.To.IsZero() || r.To.Before(*r.From) {
			return false
		}
		if r.Limit < 1 || r.Limit > MaxPastLimit {
			return false
		}
		switch r.Op {
		case OpPastProcesses:
			return r.Path == ""
		case OpPastLoad:
			return r.Path == "" && r.Text == ""
		case OpPastFolders:
			return r.Program == "" && r.Text == ""
		}
	}
	return false
}

// IsDriveName reports whether s is a drive letter with its colon, as "C:".
func IsDriveName(s string) bool {
	return len(s) == 2 && s[1] == ':' && (s[0] >= 'A' && s[0] <= 'Z' || s[0] >= 'a' && s[0] <= 'z')
}

// Answer is the reply to one request. When OK is false only Protocol and
// Refusal (and PrivRefusal) mean anything; otherwise the member named by the operation is set.
type Answer struct {
	Protocol int       `json:"protocol"`
	OK       bool      `json:"ok"`
	Refusal  string    `json:"refusal,omitempty"`
	AsOf     time.Time `json:"asOf,omitzero"`
	FilledAt time.Time `json:"filledAt,omitzero"`

	Status        *Status        `json:"status,omitempty"`
	Sizes         *Sizes         `json:"sizes,omitempty"`
	List          *List          `json:"list,omitempty"`
	PastProcesses *PastProcesses `json:"pastProcesses,omitempty"`
	PastLoad      *PastLoad      `json:"pastLoad,omitempty"`
	PastFolders   *PastFolders   `json:"pastFolders,omitempty"`

	Health       *drivehealth.Counters `json:"health,omitempty"`
	Processes    []Process             `json:"processes,omitempty"`
	Holders      []fileholders.Holder  `json:"holders,omitempty"`
	Events       *Events               `json:"events,omitempty"`
	File         *LockedFile           `json:"file,omitempty"`
	VMs          *VMs                  `json:"vms,omitempty"`
	VMChange     *hvguests.Outcome     `json:"vmChange,omitempty"`
	FileActivity *FileActivityAnswer   `json:"fileActivity,omitempty"`

	PrivStatus      *privops.StatusResult      `json:"privStatus,omitempty"`
	PrivService     *privops.ServiceResult     `json:"privService,omitempty"`
	PrivEnv         *privops.EnvResult         `json:"privEnv,omitempty"`
	PrivFirewall    *privops.FirewallResult    `json:"privFirewall,omitempty"`
	PrivHosts       *privops.HostsResult       `json:"privHosts,omitempty"`
	PrivInstaller   *privops.InstallerResult   `json:"privInstaller,omitempty"`
	PrivElevatedRun *privops.ElevatedRunResult `json:"privElevatedRun,omitempty"`
	PrivRollback    *privops.RollbackResult    `json:"privRollback,omitempty"`
	// PrivRefusal names the owner's switch or the reason of a refused
	// privileged operation.
	PrivRefusal *privops.RefusalError `json:"privRefusal,omitempty"`

	// Body gives the File.Size bytes of a locked file. The server sends them
	// after the answer line and closes it in every case.
	Body io.ReadCloser `json:"-"`
}

// Process states reported by past-processes.
const (
	ProcessRunning    = "running"
	ProcessEnded      = "ended"
	ProcessEndedInGap = "ended-in-gap"
)

// PastHead is the common envelope of every past-* answer.
type PastHead struct {
	From     time.Time `json:"from"`
	To       time.Time `json:"to"`
	AsOf     time.Time `json:"asOf,omitzero"`
	KeptFrom time.Time `json:"keptFrom,omitzero"`
	Gaps     []PastGap `json:"gaps"`
	Damaged  int       `json:"damaged"`
	Matched  int       `json:"matched"`
}

// PastGap is a part of the asked period that was not watched.
type PastGap struct {
	From   time.Time `json:"from"`
	To     time.Time `json:"to"`
	Reason string    `json:"reason"`
	Vol    string    `json:"vol,omitempty"`
}

// PastProcesses is the answer of "past-processes".
type PastProcesses struct {
	PastHead
	Rows []PastProcess `json:"rows"`
}

// PastProcess is one process whose life touched the asked period.
type PastProcess struct {
	PID    uint32    `json:"pid"`
	Start  time.Time `json:"start"`
	End    time.Time `json:"end,omitzero"`
	PPID   uint32    `json:"ppid,omitempty"`
	PName  string    `json:"pname,omitempty"`
	PStart time.Time `json:"pstart,omitzero"`
	Name   string    `json:"name"`
	Cmd    string    `json:"cmd,omitempty"` // masked before storage
	Cut    bool      `json:"cut,omitempty"`
	Code   *uint32   `json:"code,omitempty"`
	State  string    `json:"state"`
}

// PastLoad is the answer of "past-load".
type PastLoad struct {
	PastHead
	StepSeconds int          `json:"stepSeconds"`
	MemTotal    uint64       `json:"memTotal,omitempty"`
	CommitLimit uint64       `json:"commitLimit,omitempty"`
	Steps       []LoadStep   `json:"steps"`
	Peak        []LoadPeak   `json:"peak"`
	Grew        []LoadGrowth `json:"grew"`
}

// LoadStep summarizes one equal-length bucket of the load period.
type LoadStep struct {
	From        time.Time    `json:"from"`
	To          time.Time    `json:"to"`
	Samples     int          `json:"samples"`
	CPUMean     float64      `json:"cpuMean"`
	CPUHigh     float64      `json:"cpuHigh"`
	MemAvailMin uint64       `json:"memAvailMin"`
	CommitHigh  uint64       `json:"commitHigh"`
	TopMemory   []LoadEntity `json:"topMemory"`
	TopCPU      []LoadEntity `json:"topCPU"`
}

// LoadEntity is one process inside a load step.
type LoadEntity struct {
	PID     uint32    `json:"pid"`
	Start   time.Time `json:"start"`
	Name    string    `json:"name"`
	Private uint64    `json:"private"`
	Working uint64    `json:"ws"`
	CPU     float64   `json:"cpu"`
}

// LoadPeak is a process ranked by its highest private memory in the period.
type LoadPeak struct {
	PID     uint32    `json:"pid"`
	Start   time.Time `json:"start"`
	Name    string    `json:"name"`
	Private uint64    `json:"private"`
	Working uint64    `json:"ws"`
	At      time.Time `json:"at"`
}

// LoadGrowth is a process ranked by private memory gained across the period.
type LoadGrowth struct {
	PID       uint32    `json:"pid"`
	Start     time.Time `json:"start"`
	Name      string    `json:"name"`
	StartMem  uint64    `json:"startMem"`
	PeakMem   uint64    `json:"peakMem"`
	GrewBytes uint64    `json:"grewBytes"`
	At        time.Time `json:"at"`
}

// PastFolders is the answer of "past-folders".
type PastFolders struct {
	PastHead
	Hidden int           `json:"hidden"`
	Total  FolderChanges `json:"total"`
	Rows   []PastFolder  `json:"rows"`
}

// FolderChanges are summed folder change counts and byte delta.
type FolderChanges struct {
	Created  int64 `json:"created"`
	Deleted  int64 `json:"deleted"`
	Changed  int64 `json:"changed"`
	MovedIn  int64 `json:"movedIn"`
	MovedOut int64 `json:"movedOut"`
	Bytes    int64 `json:"bytes"`
}

// PastFolder is one folder's summed changes over the asked period.
type PastFolder struct {
	Path string `json:"path"`
	FolderChanges
}

// Refuse is the answer that refuses a request.
func Refuse(refusal string) *Answer {
	return &Answer{Protocol: Protocol, Refusal: refusal}
}

// Status says what the service holds.
type Status struct {
	Volumes     []Volume       `json:"volumes"`
	MemoryBytes uint64         `json:"memoryBytes"` // the service process
	History     *HistoryStatus `json:"history,omitempty"`
	// AdminQueries is nil when the service is older than the switch.
	AdminQueries *bool `json:"adminQueries,omitempty"`
}

// HistoryStatus describes the service's history store and collectors.
type HistoryStatus struct {
	Enabled    bool              `json:"enabled"`
	KeptFrom   time.Time         `json:"keptFrom,omitzero"`
	SizeBytes  int64             `json:"sizeBytes"`
	Collectors []CollectorStatus `json:"collectors,omitempty"`
}

// CollectorStatus is the state of one history collector.
type CollectorStatus struct {
	Name  string `json:"name"`
	State string `json:"state"`
}

// Volume is one indexed volume.
type Volume struct {
	Root  string `json:"root"`
	FS    string `json:"fs"`
	State string `json:"state"`

	Files     int64     `json:"files"`
	Folders   int64     `json:"folders"`
	FilledAt  time.Time `json:"filledAt,omitzero"`
	AsOf      time.Time `json:"asOf,omitzero"`
	CheckedAt time.Time `json:"checkedAt,omitzero"` // the last self-check
}

// Sizes is the answer of "filedo sizes"; the fields are those of
// diskindex.SizesAnswer.
type Sizes struct {
	Folders      []inspectrule.FolderRow `json:"folders"`
	TotalBytes   int64                   `json:"totalBytes"`
	TotalFiles   int64                   `json:"totalFiles"`
	TotalFolders int64                   `json:"totalFolders"`
	Incomplete   bool                    `json:"incomplete,omitempty"`
	RootFiles    int64                   `json:"rootFiles"`
	RootBytes    int64                   `json:"rootBytes"`
	SkippedLinks *int64                  `json:"skippedLinks,omitempty"` // nil from a service that does not count them
	Unreadable   []string                `json:"unreadable,omitempty"`
}

// Rows are the folder rows with the members that do not travel restored.
func (s *Sizes) Rows() []inspectrule.FolderRow {
	rows := make([]inspectrule.FolderRow, len(s.Folders))
	for i, r := range s.Folders {
		r.LowerPath = strings.ToLower(r.Path)
		rows[i] = r
	}
	return rows
}

// List is the answer of "filedo list"; the fields are those of
// diskindex.ListAnswer.
type List struct {
	Shown          []Entry  `json:"shown"`
	MatchedCount   int64    `json:"matchedCount"`
	MatchedBytes   int64    `json:"matchedBytes"`
	ScannedFiles   int64    `json:"scannedFiles"`
	ScannedFolders int64    `json:"scannedFolders"`
	SkippedLinks   *int64   `json:"skippedLinks,omitempty"` // nil from a service that does not count them
	Unreadable     []string `json:"unreadable,omitempty"`
}

// Entry is one listed file or folder. The time travels in nanoseconds: the order
// by time is finer than the printed second.
type Entry struct {
	Path      string `json:"path"`
	Name      string `json:"name,omitempty"`
	IsDir     bool   `json:"isDir,omitempty"`
	SizeBytes int64  `json:"sizeBytes"`
	ModNanos  int64  `json:"modNanos"`
}

// NewEntry is the wire form of a listed entry.
func NewEntry(e inspectrule.Entry) Entry {
	return Entry{Path: e.Path, Name: e.Name, IsDir: e.IsDir, SizeBytes: e.SizeBytes, ModNanos: e.ModAt.UnixNano()}
}

// Entry is the listed entry as a walk would have built it.
func (e Entry) Entry() inspectrule.Entry {
	at := time.Unix(0, e.ModNanos)
	return inspectrule.Entry{Path: e.Path, Name: e.Name, IsDir: e.IsDir, SizeBytes: e.SizeBytes,
		ModTime: at.Format(time.RFC3339Nano), ModAt: at, LowerPath: strings.ToLower(e.Path)}
}
