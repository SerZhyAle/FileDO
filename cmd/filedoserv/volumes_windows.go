//go:build windows

package main

import (
	"context"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"runtime"
	"slices"
	"strings"
	"sync"
	"sync/atomic"
	"time"

	"filedo/diskfollow"
	"filedo/diskindex"
	"filedo/diskvolume"
	"filedo/drivehealth"
	"filedo/hvguests"
	"filedo/inspectrule"
	"filedo/servwire"

	"golang.org/x/sys/windows"
)

const volumesEvery = time.Minute

// followed is one indexed volume.
type followed struct {
	vol      diskvolume.Volume
	follower *diskfollow.Follower
	stop     context.CancelFunc
	done     chan struct{}
}

// volumeSet holds the followers by drive letter.
type volumeSet struct {
	data          string
	logf          func(format string, args ...any)
	rec           *recorder
	historyFailed bool
	questions     *questionLog // nil: no question can be noted, so none is answered
	noAdmin       bool         // install --no-admin-queries
	logs          eventLogs    // the tests replace Windows' own
	// readHealth replaces the drive reader in tests.
	readHealth func(context.Context, string) *drivehealth.Counters
	// holderFacts replaces the machine facts of "holders" in tests.
	holderFacts *holderFacts
	// The shadow copies, the files being sent from them, and the machine facts
	// of "locked-file" in tests.
	shadows     *keeper // nil: no locked file is given
	streams     atomic.Int32
	lockedFacts *lockedFacts
	// readGuests replaces the Hyper-V reader in tests.
	readGuests func(context.Context) ([]hvguests.Guest, error)
	// ownerSwitch and applyGuest replace the caller's switch and the Hyper-V
	// change in tests.
	ownerSwitch func(windows.Token) bool
	applyGuest  func(ctx context.Context, op, name string, wait time.Duration) hvguests.Outcome
	activity    *fileActivityStore
	priv        *privileged // nil: every privileged operation is refused

	mu     sync.Mutex
	byRoot map[byte]*followed
}

func (v *volumeSet) fileActivity() *fileActivityStore {
	v.mu.Lock()
	defer v.mu.Unlock()
	if v.activity == nil {
		v.activity = newFileActivityStore(time.Now)
	}
	return v.activity
}

func (v *volumeSet) handleFileActivity(req *servwire.Request) *servwire.Answer {
	if req.FileActivity == nil {
		return servwire.Refuse(servwire.RefusalBadRequest)
	}
	return &servwire.Answer{
		Protocol:     servwire.Protocol,
		OK:           true,
		FileActivity: v.fileActivity().apply(req.FileActivity),
	}
}

// run keeps the set equal to the volumes that are there, until ctx ends; then
// every follower has saved its index.
func (v *volumeSet) run(ctx context.Context) {
	tick := time.NewTicker(volumesEvery)
	defer tick.Stop()
	for {
		if list, err := diskvolume.Volumes(); err != nil {
			v.logf("volumes: %v", err)
		} else {
			v.update(ctx, list)
		}
		select {
		case <-ctx.Done():
			v.update(ctx, nil)
			return
		case <-tick.C:
		}
	}
}

func (v *volumeSet) update(ctx context.Context, list []diskvolume.Volume) {
	want := map[byte]diskvolume.Volume{}
	for _, vol := range list {
		want[vol.Root[0]] = vol
	}
	var gone []*followed
	v.mu.Lock()
	for letter, f := range v.byRoot {
		if w, ok := want[letter]; !ok || w.Serial != f.vol.Serial {
			gone = append(gone, f)
			delete(v.byRoot, letter)
		}
	}
	v.mu.Unlock()
	for _, f := range gone {
		f.stop()
	}
	for _, f := range gone {
		<-f.done
	}
	for letter, vol := range want {
		v.mu.Lock()
		_, have := v.byRoot[letter]
		v.mu.Unlock()
		if have || ctx.Err() != nil {
			continue
		}
		run, stop := context.WithCancel(ctx)
		f := &followed{vol: vol, stop: stop, done: make(chan struct{})}
		opts := diskfollow.Options{
			Path: filepath.Join(v.data, fmt.Sprintf("index-%08x.bin", vol.Serial)),
			Log:  v.logf,
		}
		if v.rec != nil {
			opts.Changes = v.rec.folderChangesFunc(vol.Root)
			opts.Lost = v.rec.folderLostFunc(vol.Root)
		}
		f.follower = diskfollow.Open(run, &diskfollow.Disk{Root: vol.Root, Number: vol.Serial}, opts)
		v.mu.Lock()
		v.byRoot[letter] = f
		v.mu.Unlock()
		go func() {
			defer close(f.done)
			f.follower.Run(run)
		}()
	}
}

// route splits a path into its indexed volume and the path below the root. Only
// the drive letter form is indexed.
func (v *volumeSet) route(path string) (*followed, string, bool) {
	if p, ok := strings.CutPrefix(path, `\\?\`); ok {
		path = p
	}
	path = filepath.Clean(path)
	if len(path) < 3 || path[1] != ':' || path[2] != '\\' {
		return nil, "", false
	}
	v.mu.Lock()
	defer v.mu.Unlock()
	f, ok := v.byRoot[strings.ToUpper(path[:1])[0]]
	if !ok {
		return nil, "", false
	}
	return f, path[3:], true
}

func (v *volumeSet) folderStates() []folderState {
	v.mu.Lock()
	defer v.mu.Unlock()
	out := make([]folderState, 0, len(v.byRoot))
	for _, f := range v.byRoot {
		out = append(out, folderState{root: f.vol.Root, state: f.follower.State()})
	}
	return out
}

func (v *volumeSet) status() *servwire.Status {
	var mem runtime.MemStats
	runtime.ReadMemStats(&mem)
	s := &servwire.Status{MemoryBytes: mem.Sys - mem.HeapReleased, Volumes: []servwire.Volume{}}
	admin := !v.noAdmin
	s.AdminQueries = &admin
	v.mu.Lock()
	for _, f := range v.byRoot {
		st := f.follower.Stats()
		s.Volumes = append(s.Volumes, servwire.Volume{
			Root: f.vol.Root, FS: f.vol.FileSystem, State: f.follower.State().String(),
			Files: st.Files, Folders: st.Folders, FilledAt: st.FilledAt, AsOf: st.AsOf, CheckedAt: st.CheckedAt,
		})
	}
	v.mu.Unlock()
	slices.SortFunc(s.Volumes, func(a, b servwire.Volume) int { return strings.Compare(a.Root, b.Root) })
	switch {
	case v.rec != nil:
		s.History = v.rec.status()
	case v.historyFailed:
		s.History = &servwire.HistoryStatus{Enabled: false, Collectors: []servwire.CollectorStatus{
			{Name: "proc", State: stateFailed},
			{Name: "load", State: stateFailed},
			{Name: "folder", State: stateFailed},
		}}
	default:
		s.History = &servwire.HistoryStatus{Enabled: false}
	}
	return s
}

// handle answers one request of the channel.
func (v *volumeSet) handle(ctx context.Context, req *servwire.Request, caller windows.Token) *servwire.Answer {
	if req.Op == servwire.OpStatus {
		return &servwire.Answer{OK: true, Status: v.status()}
	}
	if req.Op == servwire.OpFileActivity {
		return v.handleFileActivity(req)
	}
	if servwire.IsPastOp(req.Op) {
		return v.handlePast(ctx, req, caller)
	}
	if servwire.IsPrivOp(req.Op) {
		return v.privileged(ctx, req, caller) // noted in its own audit log
	}
	if servwire.IsAdminOp(req.Op) {
		return v.question(ctx, req, caller)
	}
	f, rest, ok := v.route(req.Path)
	if !ok {
		return servwire.Refuse(servwire.RefusalNotIndexed)
	}
	var a *servwire.Answer
	timing := timingOf(ctx)
	started := time.Now()
	var handed time.Time
	err := f.follower.AnswerIn(scopeOf(rest, req), func(s diskfollow.Snapshot) error {
		handed = time.Now() // the index is handed over: the wait ends here
		may := func(desc uint32) bool {
			sd, ok := s.Table.Get(desc)
			if !ok {
				return false
			}
			read, err := diskvolume.MayRead(caller, sd)
			return err == nil && read
		}
		var err error
		a, err = answer(s.Index, rest, req, may)
		if err == nil {
			a.AsOf, a.FilledAt = s.AsOf, s.FilledAt
			if timing != nil && a.List != nil {
				timing.records = a.List.ScannedFiles + a.List.ScannedFolders
			}
		}
		return err
	})
	if timing != nil && !handed.IsZero() {
		timing.timed = true
		timing.waitMs = float64(handed.Sub(started).Microseconds()) / 1000
		timing.queryMs = float64(time.Since(handed).Microseconds()) / 1000
	}
	if err != nil {
		return servwire.Refuse(refusalOf(err))
	}
	return a
}

// scopeOf is what a question reports: only the open files there have to be read.
func scopeOf(folder string, req *servwire.Request) diskfollow.Scope {
	if req.Op != servwire.OpList {
		return diskfollow.Scope{Folder: folder}
	}
	return diskfollow.Scope{Folder: folder, Depth: req.MaxDepth, NoFiles: !inspectrule.WantsFiles(req.Kind)}
}

func refusalOf(err error) string {
	switch {
	case errors.Is(err, diskfollow.ErrBehind):
		return servwire.RefusalBehind
	case errors.Is(err, diskindex.ErrNotFound), errors.Is(err, os.ErrNotExist):
		return servwire.RefusalNotFound
	case errors.Is(err, diskindex.ErrNotListed):
		return servwire.RefusalUnreadableToService
	case errors.Is(err, diskindex.ErrTooLarge):
		return servwire.RefusalTooLarge
	}
	return servwire.RefusalNotReady
}

func answer(ix *diskindex.Index, rest string, req *servwire.Request, may diskindex.Access) (*servwire.Answer, error) {
	dir, err := ix.Resolve(rest)
	if err != nil {
		return nil, err
	}
	a := &servwire.Answer{OK: true}
	if req.Op == servwire.OpSizes {
		r, err := ix.SizesBounded(dir, req.MaxDepth, servwire.MaxAnswer, true, may)
		if err != nil {
			return nil, err
		}
		a.Sizes = &servwire.Sizes{Folders: r.Folders, TotalBytes: r.Total.Bytes, TotalFiles: r.Total.Files,
			TotalFolders: r.Total.Folders, Incomplete: r.Incomplete, RootFiles: r.RootFiles, RootBytes: r.RootBytes,
			SkippedLinks: &r.SkippedLinks, Unreadable: r.Unreadable}
		return a, nil
	}
	r, err := ix.List(dir, diskindex.ListQuery{Names: req.Names, Bounds: req.Bounds(), Kind: req.Kind,
		SortBy: req.SortBy, Desc: req.Desc, Limit: req.Limit, MaxDepth: req.MaxDepth,
		MaxWireBytes: servwire.MaxAnswer, WireOnly: true}, may)
	if err != nil {
		return nil, err
	}
	a.List = &servwire.List{Shown: make([]servwire.Entry, len(r.Shown)), MatchedCount: r.MatchedCount,
		MatchedBytes: r.MatchedBytes, ScannedFiles: r.ScannedFiles, ScannedFolders: r.ScannedFolders,
		SkippedLinks: &r.SkippedLinks, Unreadable: r.Unreadable}
	for i, e := range r.Shown {
		a.List.Shown[i] = servwire.NewEntry(e)
	}
	return a, nil
}
