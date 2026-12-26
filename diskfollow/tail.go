package diskfollow

import (
	"errors"
	"fmt"
	"slices"
	"sync"

	"filedo/diskindex"
	"filedo/diskvolume"
)

// tail are the records that were read from the journal and not settled yet.
// Several answers may read on at once; only the one that changes the index takes
// records away.
type tail struct {
	mu      sync.Mutex
	at      int64 // the journal was read up to here
	records []diskvolume.Record
}

// goneChecks limits the folders that a question looks up on the disk to learn
// whether their records concern it.
const goneChecks = 64

// restart follows the journal from the kept position.
func (f *Follower) restart() {
	f.tail.mu.Lock()
	defer f.tail.mu.Unlock()
	f.tail.at, f.tail.records, f.tally = f.mark.Position, nil, nil
}

// read takes over what the journal has gained. The caller holds mu, to read at
// least.
func (f *Follower) read() error {
	f.tail.mu.Lock()
	defer f.tail.mu.Unlock()
	j, err := f.vol.Journal()
	if err != nil {
		return err
	}
	if j.ID != f.mark.JournalID || f.tail.at < j.First || f.tail.at > j.Next {
		return fmt.Errorf("%w: journal %x %d..%d, kept %x %d", errGap, j.ID, j.First, j.Next, f.mark.JournalID, f.tail.at)
	}
	if f.tail.at == j.Next {
		return nil
	}
	had := len(f.tail.records)
	next, err := f.vol.Read(f.ctx, j.ID, f.tail.at, func(r diskvolume.Record) {
		r.Name = ""
		f.tail.records = append(f.tail.records, r)
	})
	if err != nil {
		f.tail.records = f.tail.records[:had]
		if errors.Is(err, diskvolume.ErrPositionGone) {
			err = errors.Join(errGap, err)
		}
		return err
	}
	f.tail.at = next
	return nil
}

// waiting are the records that are not settled.
func (f *Follower) waiting() []diskvolume.Record {
	f.tail.mu.Lock()
	defer f.tail.mu.Unlock()
	return f.tail.records
}

// settle applies the first n waiting records for good and tells the history what
// they changed. filling and checkOpen are those of round.apply.
func (f *Follower) settle(n int, filling bool, checkOpen func(staleFile) bool) error {
	all := f.waiting()
	n = min(n, len(all))
	// The two names of a moved folder stay together.
	for n > 0 && n < len(all) && isDir(all[n-1]) && all[n-1].Reason&diskvolume.ReasonRenameOldName != 0 {
		n++
	}
	r := &round{Follower: f, fresh: map[diskindex.ID]staleFile{}}
	t := f.expect(all)
	if t != nil && filling {
		clear(t.told) // what the walk found is not a change
	}
	err := r.apply(all[:n], all, filling, checkOpen)
	if errors.Is(err, errGap) && n < len(all) {
		// Folders that changed places fit only once all of them are listed.
		return f.settle(len(all), filling, checkOpen)
	}
	if err != nil {
		return err
	}
	if t != nil {
		r.report(t, all[:n])
	}
	f.tail.mu.Lock()
	defer f.tail.mu.Unlock()
	f.changed = f.changed || n > 0
	if f.tail.records = all[n:]; len(f.tail.records) > 0 {
		f.mark.Position = f.tail.records[0].Usn
		return nil
	}
	f.mark.Position, f.tail.records, f.tally = f.tail.at, nil, nil
	return nil
}

// replay applies the journal as far as the scopes need it, and reads the open
// files in them. A record names a folder, and the folder is listed again; files
// with a record are read by ID, because a listing can hold a stale size.
func (f *Follower) replay(filling bool, scopes []Scope) error {
	if err := f.read(); err != nil {
		return err
	}
	if slices.ContainsFunc(scopes, Scope.whole) {
		return f.settle(len(f.waiting()), filling, func(staleFile) bool { return true })
	}
	records := f.waiting()
	if near, ok := f.near(records, scopes); !ok || filling || len(near) == len(records) {
		if err := f.settle(len(records), filling, nil); err != nil {
			return err
		}
	} else if err := f.advance(near, records, f.areas(scopes, false), nil); err != nil {
		return err
	}
	// The folders are looked up now: a record may just have made or moved them.
	areas := f.areas(scopes, true)
	if !f.openIn(areas) {
		return nil
	}
	check := func(s staleFile) bool { return s.Size < 0 || f.reached(areas, s.Parents) }
	if records = f.waiting(); len(records) > 0 {
		return f.advance(nil, records, nil, check)
	}
	return f.settle(0, filling, check)
}

// advance applies the records that a question needs ahead of the others, and reads
// the open files it needs. The records stay among the waiting ones: what a record
// leads to is read from the disk, so that it may be applied twice. The history
// learns of it when they are settled. Folders outside of only wait too, unless it
// is nil: a waiting record can be about to move something out of them.
func (f *Follower) advance(near, all []diskvolume.Record, only []area, checkOpen func(staleFile) bool) error {
	r := &round{Follower: f, fresh: map[diskindex.ID]staleFile{}, only: only}
	f.expect(all)
	f.changed = f.changed || len(near) > 0
	err := r.apply(near, all, false, checkOpen)
	if errors.Is(err, errGap) {
		return f.settle(len(all), false, checkOpen)
	}
	return err
}

// area is a scope whose folder was found in the index.
type area struct {
	top   diskindex.ID
	depth int
}

// areas are the parts of the index that the scopes report, or those whose files
// they report. A folder that is not there has no files, and the question says so
// itself.
func (f *Follower) areas(scopes []Scope, files bool) []area {
	var out []area
	for _, s := range scopes {
		if files && s.NoFiles {
			continue
		}
		top, err := f.ix.Resolve(s.Folder)
		if a := (area{top, s.Depth}); err == nil && !slices.Contains(out, a) {
			out = append(out, a)
		}
	}
	return out
}

// inside reports whether a folder lies in one of the areas.
func (f *Follower) inside(areas []area, id diskindex.ID) bool {
	return slices.ContainsFunc(areas, func(a area) bool { return f.ix.Below(id, a.top, a.depth) })
}

func (f *Follower) reached(areas []area, folders []diskindex.ID) bool {
	return slices.ContainsFunc(folders, func(id diskindex.ID) bool { return f.inside(areas, id) })
}

// openIn reports whether the areas hold a file that has to be read again before an
// answer. One that was never read can have a name anywhere.
func (f *Follower) openIn(areas []area) bool {
	if len(areas) == 0 {
		return false
	}
	for _, s := range f.stale {
		if s.Open && (s.Size < 0 || f.reached(areas, s.Parents)) {
			return true
		}
	}
	return false
}

// current reports whether the index holds what the scopes ask for as it is:
// nothing that waits concerns them, and there is no open file to read and no
// folder to list again. It changes nothing but the tail.
func (f *Follower) current(scopes []Scope) bool {
	if !f.consistent || f.read() != nil {
		return false
	}
	if near, ok := f.near(f.waiting(), scopes); !ok || len(near) > 0 {
		return false
	}
	areas := f.areas(scopes, false)
	for id := range f.unlisted {
		if f.inside(areas, id) {
			return false
		}
	}
	return !f.openIn(f.areas(scopes, true))
}

// near picks from the waiting records those that can change what the scopes
// report. It is false when that cannot be told, or when a folder moves into or
// out of them. A file that is written through a name elsewhere shows its new size
// under its name here once those records are settled, a second later; until then
// it is what a listing of the folder shows too.
func (f *Follower) near(records []diskvolume.Record, scopes []Scope) ([]diskvolume.Record, bool) {
	if len(records) == 0 {
		return nil, true
	}
	areas := f.areas(scopes, false)
	for _, s := range scopes {
		if _, err := f.ix.Resolve(s.Folder); err != nil {
			return nil, false // a waiting record may be about to make it
		}
	}
	const renames = diskvolume.ReasonRenameOldName | diskvolume.ReasonRenameNewName
	made := map[diskindex.ID]diskindex.ID{} // the parents of folders that the index lacks
	for _, rec := range records {
		if _, known := made[rec.File]; !known && isDir(rec) && !f.has(rec.File) {
			made[rec.File] = rec.Parent
		}
	}
	checks, sure := 0, true
	concerns := map[diskindex.ID]bool{}
	var look func(id diskindex.ID, step int) bool
	look = func(id diskindex.ID, step int) bool {
		if in, seen := concerns[id]; seen {
			return in
		}
		in := false
		if parent, ok := made[id]; f.has(id) {
			in = f.inside(areas, id)
		} else if f.outside[id] || metadata(id) {
		} else if ok && step < resolveMaxStep {
			in = look(parent, step+1)
		} else if checks++; checks > goneChecks {
			sure = false
		} else if _, err := f.vol.File(id); !errors.Is(err, ErrGone) {
			sure = false
		}
		concerns[id] = in
		return in
	}
	var out []diskvolume.Record
	for _, rec := range records {
		in := look(rec.Parent, 0)
		if isDir(rec) {
			own := f.has(rec.File) && look(rec.File, 0)
			if rec.Reason&renames != 0 && (in || own ||
				slices.ContainsFunc(areas, func(a area) bool { return f.ix.Below(a.top, rec.File, 0) })) {
				return nil, false
			}
			in = in || own
		}
		if !sure {
			return nil, false
		}
		if in {
			out = append(out, rec)
		}
	}
	return out, true
}
