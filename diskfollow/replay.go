package diskfollow

import (
	"context"
	"encoding/binary"
	"errors"
	"fmt"
	"slices"

	"filedo/diskindex"
	"filedo/diskvolume"
	"filedo/inspectrule"

	"golang.org/x/sys/windows"
)

// staleFile is a file whose folder listing may hold an old size: a file that is
// still open, or one with several names.
type staleFile struct {
	Open    bool
	Size    int64 // -1: not read yet
	ModTime int64
	Parents []diskindex.ID
}

// idSet keeps the order in which IDs were named.
type idSet struct {
	list []diskindex.ID
	seen map[diskindex.ID]bool
}

func (s *idSet) add(ids ...diskindex.ID) {
	for _, id := range ids {
		if !s.seen[id] {
			if s.seen == nil {
				s.seen = map[diskindex.ID]bool{}
			}
			s.seen[id] = true
			s.list = append(s.list, id)
		}
	}
}

// round is one replay or walk: the sizes read by ID in it override the listings.
type round struct {
	*Follower
	fresh map[diskindex.ID]staleFile
	only  []area // the folders that may be listed; nil is all
}

// apply brings the index to what the records lead to. all are the records that
// wait, with these among them. checkOpen picks the open files that are read without
// a record; nil is none.
func (r *round) apply(records, all []diskvolume.Record, filling bool, checkOpen func(staleFile) bool) error {
	var dirty, files idSet
	// The new parents of renamed items first, so that a moved folder is moved
	// with its content and not walked again. Its new name can wait in a later round.
	moving := map[diskindex.ID]bool{}
	for _, rec := range records {
		if rec.Reason&diskvolume.ReasonRenameNewName != 0 {
			dirty.add(rec.Parent)
		} else if isDir(rec) && rec.Reason&diskvolume.ReasonRenameOldName != 0 {
			moving[rec.File] = true
		}
	}
	if len(moving) > 0 {
		for _, rec := range all {
			if moving[rec.File] && rec.Reason&diskvolume.ReasonRenameNewName != 0 && r.has(rec.Parent) {
				dirty.add(rec.Parent)
			}
		}
	}
	last := map[diskindex.ID]diskvolume.Record{}
	reasons := map[diskindex.ID]uint32{}
	for _, rec := range records {
		dirty.add(rec.Parent)
		if rec.Attributes&windows.FILE_ATTRIBUTE_DIRECTORY == 0 {
			files.add(rec.File)
			last[rec.File] = rec
			reasons[rec.File] |= rec.Reason
		} else if r.has(rec.File) {
			dirty.add(rec.File) // its own rights
		}
	}

	// All files are read before anything changes. The end of the service does not
	// cut this short: a file left out would be taken for one that was read.
	var open []diskindex.ID
	placed := map[diskindex.ID]placement{}
	if checkOpen != nil {
		for id, s := range r.stale {
			if _, named := last[id]; !named && s.Open && checkOpen(s) {
				open = append(open, id)
				// Its names cannot have changed without a record.
				if s.Size >= 0 {
					placed[id] = placement{s.Parents, true}
				}
			}
		}
	}
	needFile := func(id diskindex.ID) bool {
		if last[id].Reason&diskvolume.ReasonFileDelete != 0 {
			return false
		}
		if reasons[id]&(dataReasons|diskvolume.ReasonHardLinkChange) != 0 {
			return true
		}
		_, inStale := r.stale[id]
		return inStale
	}
	read := slices.Clone(open)
	for _, id := range files.list {
		if !needFile(id) {
			continue
		}
		read = append(read, id)
		// The record of a name that was taken away names the folder it was in.
		at := []diskindex.ID{last[id].Parent}
		if s, known := r.stale[id]; reasons[id]&diskvolume.ReasonHardLinkChange == 0 && (!known || slices.Equal(s.Parents, at)) {
			placed[id] = placement{folders: at}
		}
	}
	reads := r.readFiles(context.Background(), read, placed)

	// A file held open grows without a new record.
	for _, id := range open {
		s, info, err := r.stale[id], reads[id].info, reads[id].err
		switch {
		case errors.Is(err, ErrGone):
			delete(r.stale, id)
			dirty.add(s.Parents...)
		case err == nil && (info.Size != s.Size || info.ModTime != s.ModTime):
			now := staleFile{Open: true, Size: info.Size, ModTime: info.ModTime, Parents: info.Parents}
			r.stale[id], r.fresh[id] = now, now
			dirty.add(s.Parents...)
			dirty.add(now.Parents...)
			r.changed = true
		}
	}

	for _, id := range files.list {
		rec := last[id]
		if rec.Reason&diskvolume.ReasonFileDelete != 0 {
			delete(r.stale, id)
			continue
		}
		if !needFile(id) {
			continue
		}
		open := rec.Reason&diskvolume.ReasonClose == 0
		info, err := reads[id].info, reads[id].err
		if errors.Is(err, ErrGone) {
			delete(r.stale, id)
			continue
		}
		if err != nil {
			// Unread: keep it, so that it is read again before the next answer.
			r.stale[id] = staleFile{Open: true, Size: -1, Parents: []diskindex.ID{rec.Parent}}
			continue
		}
		now := staleFile{Open: open, Size: info.Size, ModTime: info.ModTime, Parents: info.Parents}
		r.fresh[id] = now
		if open || info.Links > 1 {
			r.stale[id] = now
		} else {
			delete(r.stale, id)
		}
		dirty.add(info.Parents...) // a write through one name changes them all
	}

	for id := range r.unlisted {
		dirty.add(id)
	}
	if filling {
		// A folder the walk did not find is told apart now: later a growing
		// file in it would look like a gap.
		for _, s := range r.stale {
			for _, id := range s.Parents {
				if !r.has(id) {
					dirty.add(id)
				}
			}
		}
	}

	if r.tally != nil && !filling {
		for _, id := range dirty.list {
			r.note(r.tally, id)
		}
	}

	var unknown, refused []diskindex.ID
	for _, id := range dirty.list {
		if !r.has(id) {
			unknown = append(unknown, id)
			continue
		}
		if r.only != nil && !r.inside(r.only, id) {
			continue
		}
		if _, err := r.relist(id); errors.Is(err, diskindex.ErrBadListing) {
			refused = append(refused, id)
		} else if err != nil {
			return err
		}
	}
	// Folders that changed places fit once the others are listed.
	for _, id := range refused {
		if !r.has(id) {
			unknown = append(unknown, id)
		} else if _, err := r.relist(id); err != nil {
			return errors.Join(errGap, err)
		}
	}
	for _, id := range unknown {
		found, err := r.resolve(id, 0)
		if err != nil {
			return err
		}
		if found == lost {
			r.suspects = append(r.suspects, id)
			// During a fill the walk has just been there: it is not ours.
			if !filling {
				return fmt.Errorf("%w: folder %x cannot be reached through its parent", errGap, id)
			}
		}
	}
	return nil
}

// patch puts the sizes read by ID over those of a listing.
func (r *round) patch(entries []diskindex.Entry) {
	for i := range entries {
		e := &entries[i]
		if e.Attributes&windows.FILE_ATTRIBUTE_DIRECTORY != 0 {
			continue
		}
		s, ok := r.fresh[e.ID]
		if !ok {
			s, ok = r.stale[e.ID]
		}
		if ok && s.Size >= 0 {
			e.Size, e.ModTime = s.Size, s.ModTime
		}
	}
}

// put gives a folder of the index its listing, or notes that it has none.
func (r *round) put(dir diskindex.ID, l diskvolume.Listing, err error) ([]diskindex.ID, error) {
	r.touchWatch(dir)
	switch {
	case errors.Is(err, ErrGone):
		delete(r.unlisted, dir)
		if dir == r.ix.Root() {
			return nil, err
		}
		return nil, r.ix.Remove(dir)
	case err != nil:
		r.unlisted[dir] = true
		return nil, r.ix.MarkUnlisted(dir)
	}
	r.patch(l.Entries)
	added, err := r.ix.Replace(dir, l.Security, l.Entries)
	if err == nil {
		delete(r.unlisted, dir)
	}
	return added, err
}

// relist lists a folder of the index again and walks the folders new in it.
func (r *round) relist(dir diskindex.ID) (diskvolume.Listing, error) {
	l, err := r.vol.List(dir, r.table)
	added, err := r.put(dir, l, err)
	if err != nil || len(added) == 0 {
		return l, err
	}
	return l, r.walk(added)
}

// walk lists folders of the index and everything below them.
func (r *round) walk(start []diskindex.ID) error {
	var bad error
	err := r.vol.Walk(r.ctx, start, r.table, func(dir diskindex.ID, l diskvolume.Listing, err error) {
		if bad == nil && r.has(dir) {
			_, bad = r.put(dir, l, err)
		}
	})
	if err != nil {
		return err
	}
	if bad != nil {
		return errors.Join(errGap, bad)
	}
	return nil
}

type reach int

const (
	indexed reach = iota
	excluded
	lost
)

// metadata reports NTFS's own $Extend folder (file record 11), which no listing
// shows; a deleted file that is still open lives below it.
func metadata(id diskindex.ID) bool {
	return binary.LittleEndian.Uint64(id[8:]) == 0 && binary.LittleEndian.Uint64(id[:8])&(1<<48-1) == 11
}

// resolve brings a folder that a record names but the index does not hold into
// the index through its parent. It is excluded when a walk would not see it, and
// lost when that cannot be told.
func (r *round) resolve(id diskindex.ID, step int) (reach, error) {
	switch {
	case r.has(id):
		return indexed, nil
	case r.outside[id] || metadata(id):
		return excluded, nil
	case step > resolveMaxStep:
		return lost, nil
	}
	info, err := r.vol.File(id)
	if errors.Is(err, ErrGone) {
		return excluded, nil
	}
	if err != nil {
		return lost, nil
	}
	if len(info.Parents) == 0 || info.Parents[0] == id {
		return excluded, nil // the volume's root, above the indexed folder
	}
	parent := info.Parents[0]
	if found, err := r.resolve(parent, step+1); err != nil || found != indexed {
		return found, err
	}
	l, err := r.relist(parent)
	if err != nil {
		return lost, errors.Join(errGap, err)
	}
	switch {
	case r.has(id):
		return indexed, nil
	case r.unlisted[parent]:
		return excluded, nil
	}
	// A link, or a reparse point that a walk does not enter.
	if i := slices.IndexFunc(l.Entries, func(e diskindex.Entry) bool { return e.ID == id }); i >= 0 &&
		inspectrule.Classify(l.Entries[i].Attributes, l.Entries[i].ReparseTag) != inspectrule.Folder {
		return excluded, nil
	}
	return lost, nil
}
