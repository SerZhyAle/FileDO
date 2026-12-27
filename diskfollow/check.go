package diskfollow

import (
	"bytes"
	"errors"
	"math/rand/v2"
	"slices"
	"time"

	"filedo/diskindex"
	"filedo/diskvolume"
	"filedo/inspectrule"
)

// checkWatch tracks whether any folder in an in-flight SelfCheck subtree was
// mutated in the index while the lock was released for disk reads.
type checkWatch struct {
	dirs    map[diskindex.ID]struct{}
	touched bool
}

type diskListing struct {
	listing diskvolume.Listing
	err     error
}

// SelfCheck compares one random folder subtree of at most 2,000 entries with
// the disk. Disk listings are read outside the lock with a separate descriptor
// table and compared by descriptor bytes under the lock; a check touched by a
// concurrent index or journal update is discarded. A difference that is still
// there after catching up again makes the next poll walk the volume.
func (f *Follower) SelfCheck() error {
	f.mu.Lock()
	defer f.mu.Unlock()
	if !f.consistent {
		return nil
	}
	if err := f.catchUp(Scope{}); err != nil {
		return err
	}
	dir, ok := f.pickCheckDir()
	if !ok {
		return nil
	}
	checked, err := f.check(dir)
	if checked && err == nil {
		s := f.Stats()
		s.CheckedAt = time.Now()
		f.stats.Store(&s)
	}
	return err
}

func (f *Follower) pickCheckDir() (diskindex.ID, bool) {
	for range checkPicks {
		id, ok := f.ix.At(rand.IntN(f.ix.Slots()))
		if !ok {
			continue
		}
		if t, err := f.ix.Totals(id); err != nil || t.Files+t.Folders > checkEntries {
			continue
		}
		return id, true
	}
	return diskindex.ID{}, false
}

// check compares dir's subtree with the disk. Caller holds f.mu on entry and
// still holds it on return.
func (f *Follower) check(dir diskindex.ID) (checked bool, err error) {
	what, _, discarded := f.checkOnce(dir)
	if discarded {
		return false, nil
	}
	if what == "" {
		return true, nil
	}
	if err := f.catchUp(Scope{}); err != nil {
		return false, err
	}
	if !f.has(dir) {
		return true, nil
	}
	what, dirs, discarded := f.checkOnce(dir)
	if discarded {
		return false, nil
	}
	if what != "" {
		touched, err := f.journalTouched(dirs)
		if err != nil {
			return false, err
		}
		if touched {
			return false, nil
		}
		f.consistent = false
		f.state.Store(int32(Filling))
		f.opt.Log("diskfollow: self-check: folder %x differs from the disk (%s): walking again", dir, what)
	}
	return true, nil
}

// checkOnce reads dir's subtree from disk outside f.mu using a private
// descriptor table, then compares under f.mu by descriptor bytes. Caller holds
// f.mu on entry and still holds it on return.
func (f *Follower) checkOnce(dir diskindex.ID) (what string, dirs map[diskindex.ID]struct{}, discarded bool) {
	ids, set, ok := f.collectSubtree(dir)
	if !ok {
		return "", nil, true
	}
	ix := f.ix
	w := &checkWatch{dirs: set}
	f.watching = append(f.watching, w)
	f.mu.Unlock()

	localTable := diskvolume.NewTable(nil)
	listings := make(map[diskindex.ID]diskListing, len(ids))
	for _, id := range ids {
		l, err := f.vol.List(id, localTable)
		listings[id] = diskListing{listing: l, err: err}
	}

	f.mu.Lock()
	f.dropWatch(w)
	if !f.consistent || f.ix != ix || w.touched {
		return "", nil, true
	}
	what, ok = f.differsFrom(dir, listings, localTable)
	if !ok {
		return "", nil, true
	}
	return what, set, false
}

func (f *Follower) collectSubtree(dir diskindex.ID) ([]diskindex.ID, map[diskindex.ID]struct{}, bool) {
	var ids []diskindex.ID
	set := map[diskindex.ID]struct{}{}
	queue := []diskindex.ID{dir}
	for len(queue) > 0 {
		id := queue[len(queue)-1]
		queue = queue[:len(queue)-1]
		if _, seen := set[id]; seen {
			continue
		}
		_, _, folders, _, err := f.ix.Content(id)
		if err != nil {
			return nil, nil, false
		}
		set[id] = struct{}{}
		ids = append(ids, id)
		for _, sub := range folders {
			queue = append(queue, sub.ID)
		}
	}
	return ids, set, true
}

func (f *Follower) dropWatch(w *checkWatch) {
	for i, cur := range f.watching {
		if cur == w {
			f.watching = slices.Delete(f.watching, i, i+1)
			return
		}
	}
}

func (f *Follower) touchWatch(dir diskindex.ID) {
	for _, w := range f.watching {
		if _, ok := w.dirs[dir]; ok {
			w.touched = true
		}
	}
}

// journalTouched reports whether any journal record not yet settled touches a
// folder in dirs. Caller holds f.mu.
func (f *Follower) journalTouched(dirs map[diskindex.ID]struct{}) (bool, error) {
	if err := f.read(); err != nil {
		f.broken(err)
		return false, err
	}
	for _, rec := range f.waiting() {
		if _, ok := dirs[rec.Parent]; ok {
			return true, nil
		}
		if isDir(rec) {
			if _, ok := dirs[rec.File]; ok {
				return true, nil
			}
		}
	}
	return false, nil
}

// differsFrom names the first difference between the index and listings read
// from disk below dir. It returns ok=false if the index changed shape so the
// check must be discarded. Caller holds f.mu.
func (f *Follower) differsFrom(dir diskindex.ID, listings map[diskindex.ID]diskListing, localTable *diskvolume.Table) (what string, ok bool) {
	r := &round{Follower: f}
	queue := []diskindex.ID{dir}
	for len(queue) > 0 {
		id := queue[len(queue)-1]
		queue = queue[:len(queue)-1]
		desc, files, folders, listed, err := f.ix.Content(id)
		if err != nil {
			if errors.Is(err, diskindex.ErrNotFound) {
				return "", false
			}
			return err.Error(), true
		}
		got, have := listings[id]
		if !have {
			return "", false
		}
		l, err := got.listing, got.err
		if err != nil {
			if listed && !(id == dir && errors.Is(err, ErrGone)) {
				return err.Error(), true
			}
			continue
		}
		if !listed {
			return "a folder that can be listed now", true
		}
		wantSD, wantOK := f.table.Get(desc)
		gotSD, gotOK := localTable.Get(l.Security)
		if wantOK != gotOK || !bytes.Equal(wantSD, gotSD) {
			return "rights", true
		}
		r.patch(l.Entries)
		haveFiles, haveFolders := byName(files), byName(folders)
		for _, e := range l.Entries {
			switch inspectrule.Classify(e.Attributes, e.ReparseTag) {
			case inspectrule.File:
				h, ok := haveFiles[e.Name]
				delete(haveFiles, e.Name)
				// An open file may grow between the two reads.
				if !ok || !f.stale[e.ID].Open && (h.Size != e.Size || h.ModTime != e.ModTime) {
					return "a file", true
				}
			case inspectrule.Folder:
				h, ok := haveFolders[e.Name]
				delete(haveFolders, e.Name)
				if !ok || h.ID != e.ID {
					return "a folder", true
				}
				queue = append(queue, e.ID)
			}
		}
		if len(haveFiles) > 0 || len(haveFolders) > 0 {
			return "an entry that is not on the disk", true
		}
	}
	return "", true
}

func byName(entries []diskindex.Entry) map[string]diskindex.Entry {
	m := make(map[string]diskindex.Entry, len(entries))
	for _, e := range entries {
		m[e.Name] = e
	}
	return m
}
