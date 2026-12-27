package diskfollow

import (
	"context"
	"errors"
	"maps"
	"slices"
	"sync"
	"sync/atomic"
	"time"

	"filedo/diskindex"
	"filedo/diskvolume"
	"filedo/histstore"
)

// State is what a followed volume can be asked.
type State int32

// The states. Only Ready answers; an index that is Behind answers again as soon
// as it has caught up.
const (
	Filling State = iota
	Ready
	Behind
	Failed
)

func (s State) String() string {
	return [...]string{"filling", "ready", "behind", "failed"}[s]
}

var (
	// ErrNotReady is an answer asked of a volume that is being filled or failed.
	ErrNotReady = errors.New("diskfollow: the index is not ready")
	// ErrBehind is an index that did not reach the journal's end in time.
	ErrBehind = errors.New("diskfollow: the index is behind the journal")

	// errGap is a change the index cannot account for: walk again.
	errGap = errors.New("diskfollow: the journal cannot be followed")
)

const (
	pollEvery      = time.Second
	saveEvery      = 10 * time.Minute
	answerLimit    = 2 * time.Second
	fillAttempts   = 3
	checkEntries   = 2000
	checkPicks     = 100
	resolveMaxStep = 1000
	fileReaders    = 8
)

// pollRecords are settled at a time, so that questions have their turn.
var pollRecords = 1000

// Options of a follower; the zero value is usable and saves nothing.
type Options struct {
	Path string                           // where the index is saved
	Log  func(format string, args ...any) // nil logs nothing
	Lag  time.Duration                    // how long an answer waits for the journal; 0 is 2 seconds
	// Changes is told what changed in a folder, Lost a time whose changes are
	// not known (reason is one of histstore's). Both are called under the
	// follower's lock and must return at once. Either may be nil; neither changes
	// the index.
	Changes func(FolderChange)
	Lost    func(from, to time.Time, reason string)
}

// Snapshot is the index as an answer may read it; it is valid only inside the
// call of the query.
type Snapshot struct {
	Index    *diskindex.Index
	Table    *diskvolume.Table
	AsOf     time.Time
	FilledAt time.Time
}

// Stats are the figures a follower last published. Reading them never waits for
// a fill that is running.
type Stats struct {
	Files     int64
	Folders   int64
	FilledAt  time.Time
	AsOf      time.Time // the journal was last read to its end
	CheckedAt time.Time // the last self-check that compared a subtree
}

// Follower keeps the index of one volume.
type Follower struct {
	ctx   context.Context
	vol   Volume
	opt   Options
	state atomic.Int32
	stats atomic.Pointer[Stats]

	// next is the catch-up that has not read the journal yet: every question
	// that comes before it does shares it.
	askMu sync.Mutex
	next  *batch

	tail tail

	saveMu    sync.Mutex // serializes Save temp file writes; never acquired while holding mu
	saveWrite func(path string, image []byte) error

	mu       hold // guards everything below
	watching []*checkWatch
	ix       *diskindex.Index
	table    *diskvolume.Table
	mark     diskindex.Mark
	// consistent: the index follows from mark; false means walk again.
	consistent bool
	changed    bool
	filledAt   time.Time
	tally      *tally // nil when nothing waits or nobody asks for changes
	// stale are the files whose folder listing may hold an old size.
	stale map[diskindex.ID]staleFile
	// unlisted are the folders whose listing failed; they are tried again.
	unlisted map[diskindex.ID]bool
	// outside are folders that a walk did not find: their changes are not ours.
	outside  map[diskindex.ID]bool
	suspects []diskindex.ID
	// opened is what was already counted of the files that are still open.
	opened map[diskindex.ID]openFile
	goodAt time.Time // the journal was last read to its end
}

// Open continues the saved index of the volume, when there is a usable one. ctx
// bounds every read of the journal and walk the follower does.
func Open(ctx context.Context, vol Volume, opt Options) *Follower {
	if opt.Lag == 0 {
		opt.Lag = answerLimit
	}
	if opt.Log == nil {
		opt.Log = func(string, ...any) {}
	}
	f := &Follower{ctx: ctx, vol: vol, opt: opt, outside: map[diskindex.ID]bool{}}
	if opt.Path != "" && f.load() {
		f.state.Store(int32(Behind))
	}
	return f
}

// State returns what the volume can be asked now.
func (f *Follower) State() State { return State(f.state.Load()) }

// Stats returns the last published figures.
func (f *Follower) Stats() Stats {
	if s := f.stats.Load(); s != nil {
		return *s
	}
	return Stats{}
}

// publish stores the figures of a consistent index; the caller holds mu.
func (f *Follower) publish(asOf time.Time) {
	s := f.Stats()
	if t, err := f.ix.Totals(f.ix.Root()); err == nil {
		s.Files, s.Folders = t.Files, t.Folders
	}
	s.FilledAt, s.AsOf = f.filledAt, asOf
	f.stats.Store(&s)
}

// Run polls the journal, saves and checks the index until ctx ends, then saves.
func (f *Follower) Run(ctx context.Context) {
	poll := time.NewTicker(pollEvery)
	defer poll.Stop()
	save := time.NewTicker(saveEvery)
	defer save.Stop()
	f.logError("poll", f.Poll())
	for {
		select {
		case <-ctx.Done():
			f.logError("save", f.Save())
			return
		case <-poll.C:
			f.logError("poll", f.Poll())
		case <-save.C:
			f.logError("self-check", f.SelfCheck())
			f.logError("save", f.Save())
		}
	}
}

func (f *Follower) logError(what string, err error) {
	if err != nil && f.ctx.Err() == nil {
		f.opt.Log("diskfollow: %s: %v", what, err)
	}
}

// Poll reads the journal to its end, or walks the volume when the index cannot
// be followed. Between the parts of a long journal the questions have their turn.
func (f *Follower) Poll() error {
	left, asOf := -1, time.Time{}
	for {
		f.mu.Lock()
		if f.consistent && left < 0 {
			asOf = time.Now()
			if err := f.read(); err != nil {
				f.broken(err)
			}
			left = len(f.waiting())
		}
		if f.consistent {
			// A question may have settled them all meanwhile.
			n := min(left, pollRecords)
			if err := f.settle(n, false, nil); err != nil {
				f.broken(err)
			} else if left -= n; left == 0 {
				f.settled(asOf)
				f.mu.Unlock()
				return nil
			}
		}
		if !f.consistent {
			err := f.fill()
			f.mu.Unlock()
			return err
		}
		f.mu.Unlock()
		f.mu.Yield()
	}
}

// Scope is the part of the volume whose file sizes an answer reports. A file that
// some program holds open grows without a journal record, so every such file in
// the scope is read before the answer; those outside it are left as they are.
// The zero value is the whole volume.
type Scope struct {
	Folder  string // below the indexed folder, as Index.Resolve takes it
	Depth   int    // levels of folders, 1 is Folder alone; 0 is no limit
	NoFiles bool   // the answer reports no file
}

func (s Scope) whole() bool { return s == Scope{} }

// Answer is AnswerIn for the whole volume.
func (f *Follower) Answer(query func(Snapshot) error) error { return f.AnswerIn(Scope{}, query) }

// AnswerIn reads the journal to its present end, and the open files of the scope,
// and then calls query. It returns ErrNotReady or ErrBehind without calling it.
func (f *Follower) AnswerIn(scope Scope, query func(Snapshot) error) error {
	if s := f.State(); s == Filling || s == Failed {
		return ErrNotReady
	}
	b := f.join(scope)
	limit := time.NewTimer(f.opt.Lag)
	defer limit.Stop()
	select {
	case <-b.done:
	case <-limit.C:
		// The catch-up is not stopped when the answer gives up: it goes on.
		if f.leave(b) {
			f.state.CompareAndSwap(int32(Ready), int32(Behind))
			return ErrBehind
		}
		<-b.done
	}
	if b.err != nil {
		return errors.Join(ErrNotReady, b.err)
	}
	defer f.mu.RUnlock()
	return query(Snapshot{Index: f.ix, Table: f.table, AsOf: b.asOf, FilledAt: f.filledAt})
}

// catchUp brings a consistent index to the journal's end. The open files of the
// scopes are also re-read by ID so answers and self-checks see growth that
// produced no journal record. Any failure leaves it unusable, to be walked again.
func (f *Follower) catchUp(scopes ...Scope) error {
	if !f.consistent {
		return ErrNotReady
	}
	if err := f.replay(false, scopes); err != nil {
		f.broken(err)
		return err
	}
	if len(f.waiting()) == 0 {
		f.settled(time.Now())
	}
	f.state.Store(int32(Ready))
	return nil
}

// broken leaves the index to be walked again.
func (f *Follower) broken(err error) {
	f.consistent = false
	if errors.Is(err, diskvolume.ErrNoJournal) {
		f.state.Store(int32(Failed))
	} else {
		f.state.Store(int32(Filling))
	}
}

// settled notes that the index holds the journal as it was at asOf.
func (f *Follower) settled(asOf time.Time) {
	f.goodAt = asOf
	f.publish(asOf)
	f.state.Store(int32(Ready))
}

// fill walks the volume into a new index and replays what changed meanwhile.
func (f *Follower) fill() error {
	f.state.Store(int32(Filling))
	f.consistent = false
	f.suspects = nil
	start := time.Now()
	var err error
	for range fillAttempts {
		if err = f.fillOnce(); !errors.Is(err, errGap) {
			break
		}
		f.opt.Log("diskfollow: walking again: %v", err)
	}
	if err != nil {
		f.ix = nil
		f.state.Store(int32(Failed))
		return err
	}
	for _, id := range f.suspects {
		if !f.has(id) {
			f.outside[id] = true
		}
	}
	f.suspects = nil
	f.consistent, f.changed, f.filledAt = true, true, time.Now()
	if f.opt.Lost != nil {
		from, reason := f.goodAt, histstore.JournalLost
		if from.IsZero() {
			from, reason = start, histstore.Filling
		}
		f.opt.Lost(from, f.filledAt, reason)
	}
	f.goodAt = f.filledAt
	f.publish(f.filledAt)
	f.state.Store(int32(Ready))
	return nil
}

func (f *Follower) fillOnce() error {
	j, err := f.vol.Journal()
	if err != nil {
		return err
	}
	top, err := f.vol.Top()
	if err != nil {
		return err
	}
	f.ix = diskindex.New(top)
	f.table = diskvolume.NewTable(nil)
	f.opened = nil // the records that would close them may be lost
	r := &round{Follower: f}
	if f.stale, r.fresh, err = f.readWritten(j, f.stale); err != nil {
		return err
	}
	f.unlisted = map[diskindex.ID]bool{}
	// The position from before the walk: what changes during it is replayed.
	f.mark = diskindex.Mark{VolumeSerial: f.vol.Serial(), JournalID: j.ID, Position: j.Next}
	f.restart()
	if err := r.walk([]diskindex.ID{top}); err != nil {
		return err
	}
	return f.replay(true, []Scope{{}})
}

// readWritten reads by ID the files whose listing may hold an old size before a
// walk: those already known, and those the kept part of the journal names. A
// file that is open grows without a record, so nothing would name it to the
// replay after the walk. stale are the files to keep reading, fresh the sizes
// that override the listings of the walk.
func (f *Follower) readWritten(j diskvolume.Journal, known map[diskindex.ID]staleFile) (stale, fresh map[diskindex.ID]staleFile, err error) {
	files := maps.Clone(known)
	if files == nil {
		files = map[diskindex.ID]staleFile{}
	}
	_, err = f.vol.Read(f.ctx, j.ID, j.First, func(rec diskvolume.Record) {
		closed := rec.Reason&diskvolume.ReasonClose != 0
		switch s, named := files[rec.File]; {
		case isDir(rec):
		case rec.Reason&diskvolume.ReasonFileDelete != 0:
			delete(files, rec.File)
		// CLOSE does not mean closed: NTFS writes it for the files still open when
		// it drops the oldest records, and leaves their listing as it is.
		case rec.Reason&dataReasons != 0:
			files[rec.File] = staleFile{Open: !closed, Size: -1, Parents: []diskindex.ID{rec.Parent}}
		case closed && named:
			s.Open = false
			files[rec.File] = s
		}
	})
	if errors.Is(err, diskvolume.ErrPositionGone) {
		err = errors.Join(errGap, err)
	}
	if err != nil {
		return nil, nil, err
	}

	stale, fresh = map[diskindex.ID]staleFile{}, map[diskindex.ID]staleFile{}
	for id, got := range f.readFiles(f.ctx, slices.Collect(maps.Keys(files)), nil) {
		if errors.Is(got.err, ErrGone) {
			continue
		}
		now := staleFile{Open: files[id].Open, Size: got.info.Size, ModTime: got.info.ModTime, Parents: got.info.Parents}
		if got.err != nil {
			// Unread: keep it, so that it is read again before the next answer.
			now = staleFile{Open: true, Size: -1, Parents: files[id].Parents}
		}
		fresh[id] = now
		if now.Open || got.info.Links > 1 {
			stale[id] = now
		}
	}
	return stale, fresh, f.ctx.Err()
}

// placement is where a file is, as known before it is read. Unless it is certain,
// it holds only for a file with one name: a record names the folder of the name
// that was used, and another name can be elsewhere.
type placement struct {
	folders []diskindex.ID
	certain bool
}

// fileRead is what reading one file by its ID gave.
type fileRead struct {
	info diskvolume.FileInfo
	err  error
}

// readFiles reads files by ID, several at a time: a busy volume has hundreds of
// open files to read before every answer. When ctx ends the rest is left out.
// Finding the folders of a file takes most of the time of reading it, so those in
// placed are taken over where they hold.
func (f *Follower) readFiles(ctx context.Context, ids []diskindex.ID, placed map[diskindex.ID]placement) map[diskindex.ID]fileRead {
	if len(ids) == 0 {
		return nil
	}
	readFile := f.vol.File
	if d, ok := f.vol.(interface {
		fileReader() (*diskvolume.FileReader, error)
	}); ok {
		if br, err := d.fileReader(); err == nil {
			defer br.Close()
			readFile = func(id diskindex.ID) (diskvolume.FileInfo, error) {
				if at, ok := placed[id]; ok {
					info, err := br.Stat(id)
					if err != nil || at.certain || info.Links == 1 {
						info.Parents = at.folders
						return info, gone(err)
					}
				}
				info, err := br.File(id)
				return info, gone(err)
			}
		}
	}
	reads := make([]fileRead, len(ids))
	var next, done atomic.Int64
	var readers sync.WaitGroup
	for range min(fileReaders, len(ids)) {
		readers.Go(func() {
			for ctx.Err() == nil {
				i := next.Add(1) - 1
				if i >= int64(len(ids)) {
					return
				}
				reads[i].info, reads[i].err = readFile(ids[i])
				done.Add(1)
			}
		})
	}
	readers.Wait()
	// Whatever was taken was read, so the first done ones are complete.
	out := make(map[diskindex.ID]fileRead, len(ids))
	for i, id := range ids[:done.Load()] {
		out[id] = reads[i]
	}
	return out
}

func (f *Follower) has(id diskindex.ID) bool {
	_, err := f.ix.Totals(id)
	return err == nil
}
