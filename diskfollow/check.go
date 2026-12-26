package diskfollow

import (
	"errors"
	"math/rand/v2"
	"time"

	"filedo/diskindex"
	"filedo/inspectrule"
)

// SelfCheck compares one random folder subtree of at most 2,000 entries with
// the disk. A difference that is still there after catching up again makes the
// next poll walk the volume.
func (f *Follower) SelfCheck() error {
	f.mu.Lock()
	defer f.mu.Unlock()
	if !f.consistent {
		return nil
	}
	if err := f.catchUp(Scope{}); err != nil {
		return err
	}
	for range checkPicks {
		id, ok := f.ix.At(rand.IntN(f.ix.Slots()))
		if !ok {
			continue
		}
		if t, err := f.ix.Totals(id); err != nil || t.Files+t.Folders > checkEntries {
			continue
		}
		err := f.check(id)
		if err == nil {
			s := f.Stats()
			s.CheckedAt = time.Now()
			f.stats.Store(&s)
		}
		return err
	}
	return nil
}

func (f *Follower) check(dir diskindex.ID) error {
	if f.differs(dir) == "" {
		return nil
	}
	if err := f.catchUp(Scope{}); err != nil {
		return err
	}
	if !f.has(dir) {
		return nil
	}
	if what := f.differs(dir); what != "" {
		f.consistent = false
		f.state.Store(int32(Filling))
		f.opt.Log("diskfollow: self-check: folder %x differs from the disk (%s): walking again", dir, what)
	}
	return nil
}

// differs names the first difference between the index and the disk below dir.
func (f *Follower) differs(dir diskindex.ID) string {
	r := &round{Follower: f}
	queue := []diskindex.ID{dir}
	for len(queue) > 0 {
		id := queue[len(queue)-1]
		queue = queue[:len(queue)-1]
		desc, files, folders, listed, err := f.ix.Content(id)
		if err != nil {
			return err.Error()
		}
		l, err := f.vol.List(id, f.table)
		if err != nil {
			if listed && !(id == dir && errors.Is(err, ErrGone)) {
				return err.Error()
			}
			continue
		}
		if !listed {
			return "a folder that can be listed now"
		}
		if l.Security != desc {
			return "rights"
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
					return "a file"
				}
			case inspectrule.Folder:
				h, ok := haveFolders[e.Name]
				delete(haveFolders, e.Name)
				if !ok || h.ID != e.ID {
					return "a folder"
				}
				queue = append(queue, e.ID)
			}
		}
		if len(haveFiles) > 0 || len(haveFolders) > 0 {
			return "an entry that is not on the disk"
		}
	}
	return ""
}

func byName(entries []diskindex.Entry) map[string]diskindex.Entry {
	m := make(map[string]diskindex.Entry, len(entries))
	for _, e := range entries {
		m[e.Name] = e
	}
	return m
}
