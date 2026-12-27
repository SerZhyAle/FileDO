// Package diskindex is the index of one volume that filedoserv keeps in memory:
// every folder with its totals and every file with its size and time. It is
// changed folder by folder, answers "filedo sizes" and "filedo list" by the
// rules of inspectrule, and can be saved and loaded. It makes no Windows call.
//
// The caller locks: any number of goroutines may read (Resolve, Totals, Sizes,
// List, Save) while nobody writes; a write needs the index to itself.
package diskindex

import (
	"errors"
	"fmt"
	"math"
	"strings"

	"filedo/inspectrule"
)

// ID is the file ID of a folder on its volume.
type ID [16]byte

var (
	// ErrNotFound is a folder, file or path the index does not hold.
	ErrNotFound = errors.New("diskindex: not found")
	// ErrNotListed is an answer that covers a folder whose content is unknown.
	ErrNotListed = errors.New("diskindex: folder is not listed")
	// ErrBadListing is a change that would break the tree.
	ErrBadListing = errors.New("diskindex: inconsistent change")
	// ErrTooLarge is an answer whose serialized form would exceed the caller's byte limit.
	ErrTooLarge = errors.New("diskindex: answer exceeds size limit")
)

// Entry is one item of a folder listing as the volume reports it. ID is read for
// folders only. ModTime is in Unix nanoseconds.
type Entry struct {
	Name       string
	ID         ID
	Attributes uint32
	ReparseTag uint32
	Size       int64
	ModTime    int64
}

// Totals are the figures of a folder's whole subtree; Folders does not count the
// folder itself.
type Totals struct {
	Bytes   int64
	Files   int64
	Folders int64
}

const (
	none = int32(-1)
	root = int32(0)

	// maxName is the longest name, in bytes, the compact form holds.
	maxName = math.MaxUint16

	flagNotListed = 1 << 0
	flagReparse   = 1 << 1
)

type file struct {
	off   uint32
	len   uint16
	size  int64
	mtime int64
}

type folder struct {
	id           ID
	parent       int32
	firstChild   int32
	nextSibling  int32
	desc         uint32
	flags        uint8
	name         string
	mtime        int64
	ownBytes     int64
	totalBytes   int64
	totalFiles   int64
	totalFolders int64
	names        []byte
	files        []file
	links        int64 // links in it: neither files nor folders of the tree
}

func (f *folder) fileName(i int) []byte {
	e := f.files[i]
	return f.names[e.off : e.off+uint32(e.len)]
}

// Index is the folder tree of one volume.
type Index struct {
	recs []folder
	byID map[ID]int32
	free []int32
}

// New returns an index that holds the volume's root folder, not listed yet.
func New(rootID ID) *Index {
	return &Index{
		recs: []folder{{id: rootID, parent: none, firstChild: none, nextSibling: none, flags: flagNotListed}},
		byID: map[ID]int32{rootID: root},
	}
}

// Root returns the ID of the volume's root folder.
func (ix *Index) Root() ID { return ix.recs[root].id }

// Folders returns how many folder records are in use, the root included.
func (ix *Index) Folders() int { return len(ix.byID) }

func (ix *Index) find(id ID) (int32, error) {
	n, ok := ix.byID[id]
	if !ok {
		return none, ErrNotFound
	}
	return n, nil
}

// addUp adds a change of totals to a folder and every folder above it.
func (ix *Index) addUp(n int32, bytes, files, folders int64) {
	if bytes == 0 && files == 0 && folders == 0 {
		return
	}
	for ; n != none; n = ix.recs[n].parent {
		f := &ix.recs[n]
		f.totalBytes += bytes
		f.totalFiles += files
		f.totalFolders += folders
	}
}

// link puts a record under a parent and adds its subtree to the totals above.
func (ix *Index) link(n, parent int32) {
	f := &ix.recs[n]
	f.parent = parent
	f.nextSibling = ix.recs[parent].firstChild
	ix.recs[parent].firstChild = n
	ix.addUp(parent, f.totalBytes, f.totalFiles, f.totalFolders+1)
}

// unlink takes a record out of its parent and its subtree out of the totals.
func (ix *Index) unlink(n int32) {
	f := &ix.recs[n]
	parent := f.parent
	p := &ix.recs[parent].firstChild
	for *p != n {
		p = &ix.recs[*p].nextSibling
	}
	*p = f.nextSibling
	f.parent, f.nextSibling = none, none
	ix.addUp(parent, -f.totalBytes, -f.totalFiles, -(f.totalFolders + 1))
}

func (ix *Index) alloc(f folder) int32 {
	var n int32
	if last := len(ix.free) - 1; last >= 0 {
		n = ix.free[last]
		ix.free = ix.free[:last]
		ix.recs[n] = f
	} else {
		n = int32(len(ix.recs))
		ix.recs = append(ix.recs, f)
	}
	ix.byID[f.id] = n
	return n
}

// release frees an unlinked record and everything below it.
func (ix *Index) release(n int32) {
	for c := ix.recs[n].firstChild; c != none; {
		next := ix.recs[c].nextSibling
		ix.release(c)
		c = next
	}
	delete(ix.byID, ix.recs[n].id)
	ix.recs[n] = folder{parent: none, firstChild: none, nextSibling: none}
	ix.free = append(ix.free, n)
}

// within reports whether n is top or lies below it.
func (ix *Index) within(n, top int32) bool {
	for ; n != none; n = ix.recs[n].parent {
		if n == top {
			return true
		}
	}
	return false
}

// Below reports whether folder id is top or lies below it, at most depth-1 levels
// down; depth 0 is no limit. These are the folders whose files a listing of top
// with that depth shows.
func (ix *Index) Below(id, top ID, depth int) bool {
	n, err := ix.find(id)
	t, topErr := ix.find(top)
	if err != nil || topErr != nil {
		return false
	}
	for level := 0; n != none && (depth == 0 || level < depth); level++ {
		if n == t {
			return true
		}
		n = ix.recs[n].parent
	}
	return false
}

func reparseFlag(attributes uint32) uint8 {
	const attrReparsePoint = 0x400
	if attributes&attrReparsePoint != 0 {
		return flagReparse
	}
	return 0
}

// Replace gives a folder a new listing and its descriptor number. A subfolder
// that stays keeps its content, one that came from another folder is moved with
// it, one that is gone is removed with its subtree. The IDs of the subfolders
// that are new, and so not listed yet, are returned. A refused change leaves the
// index as it was.
func (ix *Index) Replace(dir ID, desc uint32, entries []Entry) ([]ID, error) {
	n, err := ix.find(dir)
	if err != nil {
		return nil, err
	}
	var (
		subs      []Entry
		seen      = map[ID]bool{}
		files     int
		links     int64
		nameBytes int
	)
	for _, e := range entries {
		kind := inspectrule.Classify(e.Attributes, e.ReparseTag)
		if kind != inspectrule.Folder && kind != inspectrule.File {
			links++
			continue
		}
		if e.Name == "" || len(e.Name) > maxName {
			return nil, fmt.Errorf("%w: bad name", ErrBadListing)
		}
		if kind == inspectrule.File {
			files++
			nameBytes += len(e.Name)
			continue
		}
		if seen[e.ID] {
			return nil, fmt.Errorf("%w: a folder is listed twice", ErrBadListing)
		}
		if c, ok := ix.byID[e.ID]; ok && ix.within(n, c) {
			return nil, fmt.Errorf("%w: a folder would contain itself", ErrBadListing)
		}
		seen[e.ID] = true
		subs = append(subs, e)
	}
	if uint64(nameBytes) > math.MaxUint32 {
		return nil, fmt.Errorf("%w: names are too long", ErrBadListing)
	}

	for c := ix.recs[n].firstChild; c != none; {
		next := ix.recs[c].nextSibling
		if !seen[ix.recs[c].id] {
			ix.unlink(c)
			ix.release(c)
		}
		c = next
	}
	var added []ID
	for _, e := range subs {
		c, ok := ix.byID[e.ID]
		if !ok {
			c = ix.alloc(folder{id: e.ID, parent: none, firstChild: none, nextSibling: none, flags: flagNotListed})
			ix.link(c, n)
			added = append(added, e.ID)
		} else if ix.recs[c].parent != n {
			ix.unlink(c)
			ix.link(c, n)
		}
		f := &ix.recs[c]
		f.name = strings.Clone(e.Name)
		f.mtime = e.ModTime
		f.flags = f.flags&^flagReparse | reparseFlag(e.Attributes)
	}

	f := &ix.recs[n]
	oldBytes, oldFiles := f.ownBytes, int64(len(f.files))
	f.names, f.files, f.ownBytes, f.links = nil, nil, 0, links
	if files > 0 {
		f.names = make([]byte, 0, nameBytes)
		f.files = make([]file, 0, files)
		for _, e := range entries {
			if inspectrule.Classify(e.Attributes, e.ReparseTag) != inspectrule.File {
				continue
			}
			f.files = append(f.files, file{off: uint32(len(f.names)), len: uint16(len(e.Name)), size: e.Size, mtime: e.ModTime})
			f.names = append(f.names, e.Name...)
			f.ownBytes += e.Size
		}
	}
	f.desc = desc
	f.flags &^= flagNotListed
	ix.addUp(n, f.ownBytes-oldBytes, int64(files)-oldFiles, 0)
	return added, nil
}

// Remove drops a folder and its subtree; the root cannot be removed.
func (ix *Index) Remove(dir ID) error {
	n, err := ix.find(dir)
	if err != nil {
		return err
	}
	if n == root {
		return fmt.Errorf("%w: the root cannot be removed", ErrBadListing)
	}
	ix.unlink(n)
	ix.release(n)
	return nil
}

// Move renames a folder, moves it under another one, or both.
func (ix *Index) Move(dir, newParent ID, newName string) error {
	n, err := ix.find(dir)
	if err != nil {
		return err
	}
	p, err := ix.find(newParent)
	if err != nil {
		return err
	}
	if n == root || ix.within(p, n) {
		return fmt.Errorf("%w: folder would contain itself", ErrBadListing)
	}
	if newName == "" || len(newName) > maxName {
		return fmt.Errorf("%w: bad name", ErrBadListing)
	}
	if ix.recs[n].parent != p {
		ix.unlink(n)
		ix.link(n, p)
	}
	ix.recs[n].name = strings.Clone(newName)
	return nil
}

// SetFile changes the size and time of one file, found by its exact name.
func (ix *Index) SetFile(dir ID, name string, size, modTime int64) error {
	n, err := ix.find(dir)
	if err != nil {
		return err
	}
	f := &ix.recs[n]
	for i := range f.files {
		if string(f.fileName(i)) != name {
			continue
		}
		delta := size - f.files[i].size
		f.files[i].size, f.files[i].mtime = size, modTime
		f.ownBytes += delta
		ix.addUp(n, delta, 0, 0)
		return nil
	}
	return ErrNotFound
}

// SetFolder changes a folder's descriptor number and own modification time.
func (ix *Index) SetFolder(dir ID, desc uint32, modTime int64) error {
	n, err := ix.find(dir)
	if err != nil {
		return err
	}
	ix.recs[n].desc, ix.recs[n].mtime = desc, modTime
	return nil
}

// MarkUnlisted drops what is known of a folder's content: an answer that covers
// it is a refusal until the folder is listed again.
func (ix *Index) MarkUnlisted(dir ID) error {
	if _, err := ix.Replace(dir, 0, nil); err != nil {
		return err
	}
	ix.recs[ix.byID[dir]].flags |= flagNotListed
	return nil
}

// Resolve finds a folder by its path from the volume root; either slash
// separates and the empty path is the root. Names compare without case, an exact
// match wins. A component behind a reparse point is not found.
func (ix *Index) Resolve(path string) (ID, error) {
	n := root
	for _, part := range strings.FieldsFunc(path, func(r rune) bool { return r == '\\' || r == '/' }) {
		match := none
		for c := ix.recs[n].firstChild; c != none; c = ix.recs[c].nextSibling {
			if name := ix.recs[c].name; name == part {
				match = c
				break
			} else if match == none && strings.EqualFold(name, part) {
				match = c
			}
		}
		if match == none || ix.recs[match].flags&flagReparse != 0 {
			return ID{}, ErrNotFound
		}
		n = match
	}
	return ix.recs[n].id, nil
}

// Totals returns the kept figures of a folder's subtree, without an access check.
func (ix *Index) Totals(dir ID) (Totals, error) {
	n, err := ix.find(dir)
	if err != nil {
		return Totals{}, err
	}
	f := &ix.recs[n]
	return Totals{Bytes: f.totalBytes, Files: f.totalFiles, Folders: f.totalFolders}, nil
}
