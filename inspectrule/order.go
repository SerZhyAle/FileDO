package inspectrule

import (
	"container/heap"
	"time"
)

// Entry is one listed file or folder.
type Entry struct {
	Root      string    `json:"root,omitempty"` // the folder it was found in, when several were asked
	Path      string    `json:"path"`
	Name      string    `json:"name,omitempty"`
	IsDir     bool      `json:"isDir,omitempty"`
	SizeBytes int64     `json:"sizeBytes"`
	ModTime   string    `json:"modTime"`
	Link      string    `json:"link,omitempty"`   // "junction", "symlink" or "other"; never entered
	Target    string    `json:"target,omitempty"` // where the link leads, when it says so
	Hash      string    `json:"hash,omitempty"`   // a file row of `list --hash`
	ModAt     time.Time `json:"-"`
	LowerPath string    `json:"-"`
}

// Less is the order of a listing; sortBy is "name", "size" or "mtime".
func Less(a, b Entry, sortBy string, desc bool) bool {
	var cmp int
	switch sortBy {
	case "size":
		switch {
		case a.SizeBytes < b.SizeBytes:
			cmp = -1
		case a.SizeBytes > b.SizeBytes:
			cmp = 1
		}
	case "mtime":
		switch {
		case a.ModAt.Before(b.ModAt):
			cmp = -1
		case a.ModAt.After(b.ModAt):
			cmp = 1
		}
	}
	if cmp == 0 {
		switch {
		case a.LowerPath < b.LowerPath:
			cmp = -1
		case a.LowerPath > b.LowerPath:
			cmp = 1
		case a.Path < b.Path:
			cmp = -1
		case a.Path > b.Path:
			cmp = 1
		}
		// Tie-break by name is always ascending unless sorting by name itself.
		if sortBy == "name" && desc {
			return cmp > 0
		}
		return cmp < 0
	}
	if desc {
		return cmp > 0
	}
	return cmp < 0
}

// TopN keeps the first limit entries of the order, so a limited scan stays
// bounded in RAM; limit 0 keeps every entry.
type TopN struct {
	limit int
	kept  worstFirst
}

// NewTopN returns an empty collector.
func NewTopN(limit int, sortBy string, desc bool) *TopN {
	t := &TopN{limit: limit, kept: worstFirst{sortBy: sortBy, desc: desc}}
	if limit > 0 {
		t.kept.items = make([]Entry, 0, min(limit, 4096))
	}
	return t
}

// Offer adds an entry, dropping the worst kept one when the limit is full.
func (t *TopN) Offer(e Entry) {
	switch {
	case t.limit <= 0:
		t.kept.items = append(t.kept.items, e)
	case t.kept.Len() < t.limit:
		heap.Push(&t.kept, e)
	case Less(e, t.kept.items[0], t.kept.sortBy, t.kept.desc):
		t.kept.items[0] = e
		heap.Fix(&t.kept, 0)
	}
}

// Items returns the kept entries in no particular order.
func (t *TopN) Items() []Entry { return t.kept.items }

// worstFirst is a heap with the worst kept entry at index 0.
type worstFirst struct {
	items  []Entry
	sortBy string
	desc   bool
}

func (h worstFirst) Len() int           { return len(h.items) }
func (h worstFirst) Less(i, j int) bool { return Less(h.items[j], h.items[i], h.sortBy, h.desc) }
func (h worstFirst) Swap(i, j int)      { h.items[i], h.items[j] = h.items[j], h.items[i] }
func (h *worstFirst) Push(x any)        { h.items = append(h.items, x.(Entry)) }
func (h *worstFirst) Pop() any {
	old := h.items
	n := len(old)
	item := old[n-1]
	h.items = old[:n-1]
	return item
}

// FolderRow is one row of a size summary.
type FolderRow struct {
	Path        string `json:"path"`
	Depth       int    `json:"depth"`
	SizeBytes   int64  `json:"sizeBytes"`
	FileCount   int64  `json:"fileCount"`
	FolderCount int64  `json:"folderCount"`
	Incomplete  bool   `json:"incomplete,omitempty"`
	LowerPath   string `json:"-"`
}

// FolderLess is the order of a size summary: largest first, then most files,
// then the path ascending.
func FolderLess(a, b FolderRow) bool {
	if a.SizeBytes != b.SizeBytes {
		return a.SizeBytes > b.SizeBytes
	}
	if a.FileCount != b.FileCount {
		return a.FileCount > b.FileCount
	}
	if a.LowerPath != b.LowerPath {
		return a.LowerPath < b.LowerPath
	}
	return a.Path < b.Path
}
