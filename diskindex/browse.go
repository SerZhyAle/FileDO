package diskindex

// What a self-check needs: any folder of the index, and what the index holds of
// it.

// Slots returns how many folder records there are, freed ones included.
func (ix *Index) Slots() int { return len(ix.recs) }

// At returns the folder in record i, false for a freed record.
func (ix *Index) At(i int) (ID, bool) {
	if i < 0 || i >= len(ix.recs) || (int32(i) != root && ix.recs[i].parent == none) {
		return ID{}, false
	}
	return ix.recs[i].id, true
}

// Content returns a folder's descriptor number, its files (name, size, time) and
// its folders (name, ID, time). listed is false while the content is unknown.
func (ix *Index) Content(dir ID) (desc uint32, files, folders []Entry, listed bool, err error) {
	n, err := ix.find(dir)
	if err != nil {
		return 0, nil, nil, false, err
	}
	f := &ix.recs[n]
	for i := range f.files {
		files = append(files, Entry{Name: string(f.fileName(i)), Size: f.files[i].size, ModTime: f.files[i].mtime})
	}
	for c := f.firstChild; c != none; c = ix.recs[c].nextSibling {
		sub := &ix.recs[c]
		folders = append(folders, Entry{Name: sub.name, ID: sub.id, ModTime: sub.mtime})
	}
	return f.desc, files, folders, f.flags&flagNotListed == 0, nil
}

// Path returns the path of a folder below the root, with "/" between the names;
// "" is the root.
func (ix *Index) Path(dir ID) (string, error) {
	n, err := ix.find(dir)
	if err != nil {
		return "", err
	}
	return ix.rel(root, n), nil
}

// Own returns the size of the files directly in a folder; listed is false while
// the content is unknown.
func (ix *Index) Own(dir ID) (bytes int64, listed bool, err error) {
	n, err := ix.find(dir)
	if err != nil {
		return 0, false, err
	}
	return ix.recs[n].ownBytes, ix.recs[n].flags&flagNotListed == 0, nil
}
