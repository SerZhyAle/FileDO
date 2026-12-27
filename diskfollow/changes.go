package diskfollow

import (
	"cmp"
	"errors"
	"slices"
	"time"

	"filedo/diskindex"
	"filedo/diskvolume"

	"golang.org/x/sys/windows"
)

// FolderChange is what one replay of the journal found for one folder in one
// minute. The counts are of the files and folders in it; Bytes is the change of
// the size of the files directly in it.
type FolderChange struct {
	Path string    // below the indexed folder, "/" between the names; "" is that folder
	Time time.Time // the start of the minute

	Created, Deleted, Changed, MovedIn, MovedOut, Bytes int64
}

// openFile is what was counted of a file since its first record, until CLOSE.
type openFile struct {
	counted uint32 // the reasons already counted
	moving  bool   // an old name was counted, the new one is still to come
}

const dataReasons = diskvolume.ReasonDataOverwrite | diskvolume.ReasonDataExtend | diskvolume.ReasonDataTruncation

// tally is what the index said before the waiting records changed it. It lasts
// until all of them are settled.
type tally struct {
	upTo  int64 // the records before this position are in it
	paths map[diskindex.ID]string
	// parents is the parent of every folder that a record names, for a folder
	// the index never holds.
	parents map[diskindex.ID]diskindex.ID
	// told is the size of the files directly in a folder that the history knows.
	told map[diskindex.ID]int64
}

func isDir(rec diskvolume.Record) bool {
	return rec.Attributes&windows.FILE_ATTRIBUTE_DIRECTORY != 0
}

// expect takes the waiting records into the tally before anything changes for them.
func (f *Follower) expect(waiting []diskvolume.Record) *tally {
	if f.opt.Changes == nil {
		return nil
	}
	if f.tally == nil {
		f.tally = &tally{paths: map[diskindex.ID]string{}, parents: map[diskindex.ID]diskindex.ID{}, told: map[diskindex.ID]int64{}}
	}
	t := f.tally
	for _, rec := range waiting {
		if rec.Usn < t.upTo {
			continue
		}
		t.upTo = rec.Usn + 1
		f.note(t, rec.Parent)
		if !isDir(rec) {
			continue
		}
		if _, known := t.parents[rec.File]; !known {
			t.parents[rec.File] = rec.Parent
		}
		f.note(t, rec.File)
		if _, known := t.told[rec.File]; !known && rec.Reason&diskvolume.ReasonFileCreate != 0 {
			t.told[rec.File] = 0
		}
	}
	return t
}

// note keeps the size and the path of a folder as they are before a change.
func (f *Follower) note(t *tally, dir diskindex.ID) {
	if _, known := t.told[dir]; known {
		return
	}
	if size, _, err := f.ix.Own(dir); err == nil && !f.unlisted[dir] {
		t.told[dir] = size
	}
	f.notePath(t, dir)
}

// notePath keeps the first path found for a folder.
func (f *Follower) notePath(t *tally, dir diskindex.ID) {
	if _, known := t.paths[dir]; known {
		return
	}
	if path, err := f.ix.Path(dir); err == nil {
		t.paths[dir] = path
	}
}

// nearest is the path of a folder, or of its closest parent that has one.
func (t *tally) nearest(dir diskindex.ID) (string, bool) {
	for range resolveMaxStep {
		if path, ok := t.paths[dir]; ok {
			return path, true
		}
		parent, ok := t.parents[dir]
		if !ok {
			break
		}
		dir = parent
	}
	return "", false
}

// count gives what one record adds to its parent folder.
func (f *Follower) count(rec diskvolume.Record) (c FolderChange) {
	o := f.opened[rec.File]
	add := func(bit uint32, n *int64) {
		if rec.Reason&bit != 0 && o.counted&bit == 0 {
			o.counted |= bit
			*n++
		}
	}
	add(diskvolume.ReasonFileCreate, &c.Created)
	add(diskvolume.ReasonFileDelete, &c.Deleted)
	// What this same open created is not changed by the data written to it.
	if rec.Reason&dataReasons != 0 && o.counted&(diskvolume.ReasonFileCreate|dataReasons) == 0 {
		o.counted |= dataReasons
		c.Changed++
	}
	// A new name stays in the later records of the same open; an old one does not.
	switch {
	case rec.Reason&diskvolume.ReasonRenameNewName != 0:
		if o.moving {
			o.moving = false
			c.MovedIn++
		}
	case rec.Reason&diskvolume.ReasonRenameOldName != 0:
		o.moving = true
		c.MovedOut++
	}
	if rec.Reason&diskvolume.ReasonClose != 0 || o == (openFile{}) {
		delete(f.opened, rec.File)
	} else {
		if f.opened == nil {
			f.opened = map[diskindex.ID]openFile{}
		}
		f.opened[rec.File] = o
	}
	return c
}

type folderMinute struct {
	path   string
	minute int64 // Unix seconds
}

// report tells Options.Changes what an applied replay found.
func (r *round) report(t *tally, records []diskvolume.Record) {
	for _, rec := range records {
		r.notePath(t, rec.Parent)
		if isDir(rec) {
			r.notePath(t, rec.File)
		}
	}
	sums := map[folderMinute]*FolderChange{}
	at := func(path string, when time.Time) *FolderChange {
		if when.IsZero() {
			when = time.Now()
		}
		when = when.Truncate(time.Minute)
		k := folderMinute{path, when.Unix()}
		if sums[k] == nil {
			sums[k] = &FolderChange{Path: path, Time: when}
		}
		return sums[k]
	}
	last := map[diskindex.ID]time.Time{}
	for _, rec := range records {
		last[rec.Parent] = rec.Time
		c := r.count(rec)
		if c == (FolderChange{}) {
			continue
		}
		// A folder that no record and no listing places is not below the top.
		if path, ok := t.nearest(rec.Parent); ok {
			s := at(path, rec.Time)
			s.Created += c.Created
			s.Deleted += c.Deleted
			s.Changed += c.Changed
			s.MovedIn += c.MovedIn
			s.MovedOut += c.MovedOut
		}
	}
	for id, told := range t.told {
		after, listed, err := r.ix.Own(id)
		switch {
		case err == nil && (!listed || r.unlisted[id]), err != nil && told == 0:
			continue
		case err != nil:
			// Gone from the index: deleted, or on its way with its files in it.
			if _, err := r.vol.File(id); !errors.Is(err, ErrGone) {
				continue
			}
		}
		if after == told {
			continue
		}
		t.told[id] = after
		r.notePath(t, id)
		if path, ok := t.nearest(id); ok {
			at(path, last[id]).Bytes += after - told
		}
	}
	out := make([]*FolderChange, 0, len(sums))
	for _, s := range sums {
		out = append(out, s)
	}
	slices.SortFunc(out, func(a, b *FolderChange) int {
		return cmp.Or(a.Time.Compare(b.Time), cmp.Compare(a.Path, b.Path))
	})
	for _, s := range out {
		r.opt.Changes(*s)
	}
}
