package diskfollow

import (
	"bytes"
	"encoding/gob"
	"time"

	"filedo/diskindex"
	"filedo/diskvolume"
)

// kept is what has to survive a restart beside the index itself.
type kept struct {
	FilledAt    time.Time
	Descriptors [][]byte
	Stale       map[diskindex.ID]staleFile
	Unlisted    map[diskindex.ID]bool
	Outside     map[diskindex.ID]bool
}

// Save writes the index when it changed since the last save. An index that
// cannot be followed is not written. Questions are answered while the image is
// made, and nothing waits for the disk.
func (f *Follower) Save() error {
	f.mu.Lock()
	if f.opt.Path == "" || !f.consistent || !f.changed {
		f.mu.Unlock()
		return nil
	}
	f.changed = false
	f.mu.Share(1)
	image, err := f.image()
	f.mu.RUnlock()
	if err == nil {
		err = diskindex.WriteImage(f.opt.Path, image)
	}
	if err != nil {
		f.mu.Lock()
		f.changed = true
		f.mu.Unlock()
	}
	return err
}

// image is the index as Save writes it.
func (f *Follower) image() ([]byte, error) {
	var extra bytes.Buffer
	if err := gob.NewEncoder(&extra).Encode(kept{f.filledAt, f.table.All(), f.stale, f.unlisted, f.outside}); err != nil {
		return nil, err
	}
	return f.ix.Image(f.mark, extra.Bytes()), nil
}

// load takes over a saved index; the first catch-up checks that the journal
// still reaches back to it.
func (f *Follower) load() bool {
	ix, mark, extra, err := diskindex.Load(f.opt.Path, f.vol.Serial())
	if err != nil {
		f.opt.Log("diskfollow: no saved index: %v", err)
		return false
	}
	var k kept
	if err := gob.NewDecoder(bytes.NewReader(extra)).Decode(&k); err != nil {
		f.opt.Log("diskfollow: saved index: %v", err)
		return false
	}
	if top, err := f.vol.Top(); err != nil || top != ix.Root() {
		f.opt.Log("diskfollow: saved index is of another folder: %v", err)
		return false
	}
	f.ix, f.mark, f.filledAt = ix, mark, k.FilledAt
	f.table = diskvolume.NewTable(k.Descriptors)
	f.stale, f.unlisted = k.Stale, k.Unlisted
	if f.stale == nil {
		f.stale = map[diskindex.ID]staleFile{}
	}
	if f.unlisted == nil {
		f.unlisted = map[diskindex.ID]bool{}
	}
	if k.Outside != nil {
		f.outside = k.Outside
	}
	f.consistent = true
	f.restart()
	return true
}
