package diskfollow

import (
	"context"
	"errors"
	"slices"
	"sync"
	"time"

	"filedo/diskindex"
	"filedo/diskvolume"

	"golang.org/x/sys/windows"
)

// The replaced volume. As NTFS does, its folder listing keeps an old size for
// the other names of a hard link and for a file that is still open.

type name struct {
	parent *node
	name   string
	size   int64 // what a listing of parent shows
}

type node struct {
	id    diskindex.ID
	dir   bool
	size  int64 // the file's own record
	mtime int64
	sd    string
	open  bool
	names []*name
}

type fake struct {
	mu      sync.Mutex
	nodes   map[diskindex.ID]*node
	root    *node
	last    int
	journal diskvolume.Journal
	records []diskvolume.Record
	broken  error // what the journal calls return
	walks   int
	during  func() // runs once, in the middle of the next walk
	slow    time.Duration
	now     time.Time // the time of the records; zero is none
}

func newFake() *fake {
	v := &fake{nodes: map[diskindex.ID]*node{}, journal: diskvolume.Journal{ID: 1, First: 100, Next: 100}}
	v.root = v.newNode(true)
	return v
}

func (v *fake) newNode(dir bool) *node {
	v.last++
	// The high bytes keep a test ID apart from NTFS's $Extend.
	n := &node{id: diskindex.ID{byte(v.last), byte(v.last >> 8), 0, 0, 0, 0, 1}, dir: dir, mtime: int64(v.last) * 1e9, sd: "everyone"}
	v.nodes[n.id] = n
	return n
}

func (v *fake) log(n, parent *node, reason uint32) {
	attributes := uint32(windows.FILE_ATTRIBUTE_NORMAL)
	if n.dir {
		attributes = windows.FILE_ATTRIBUTE_DIRECTORY
	}
	v.records = append(v.records, diskvolume.Record{Usn: v.journal.Next, File: n.id, Parent: parent.id, Reason: reason, Attributes: attributes, Time: v.now})
	v.journal.Next++
}

func (v *fake) add(parent *node, label string, dir bool, size int64) *node {
	n := v.newNode(dir)
	n.size = size
	n.names = []*name{{parent: parent, name: label, size: size}}
	v.log(n, parent, diskvolume.ReasonFileCreate|diskvolume.ReasonClose)
	return n
}

func (v *fake) mkdir(parent *node, label string) *node { return v.add(parent, label, true, 0) }

func (v *fake) create(parent *node, label string, size int64) *node {
	return v.add(parent, label, false, size)
}

// remove takes away one name of a file, or a folder with all that is in it.
func (v *fake) remove(n *node, at int) {
	for _, c := range v.children(n) {
		v.remove(c.n, c.at)
	}
	gone := n.names[at]
	n.names = slices.Delete(n.names, at, at+1)
	reason := uint32(diskvolume.ReasonHardLinkChange)
	if len(n.names) == 0 {
		delete(v.nodes, n.id)
		reason = diskvolume.ReasonFileDelete
	}
	v.log(n, gone.parent, reason|diskvolume.ReasonClose)
}

func (v *fake) move(n *node, parent *node, label string) {
	old := n.names[0].parent
	v.log(n, old, diskvolume.ReasonRenameOldName)
	n.names[0].parent, n.names[0].name = parent, label
	v.log(n, parent, diskvolume.ReasonRenameNewName|diskvolume.ReasonClose)
}

// write changes a file through one of its names.
func (v *fake) write(n *node, at int, size int64) {
	n.size, n.names[at].size = size, size
	n.mtime++
	v.log(n, n.names[at].parent, diskvolume.ReasonDataExtend|diskvolume.ReasonClose)
}

// grow writes to a file that stays open: only the first write makes a record,
// and no listing changes.
func (v *fake) grow(n *node, size int64) {
	n.size = size
	n.mtime++
	if !n.open {
		n.open = true
		v.log(n, n.names[0].parent, diskvolume.ReasonDataExtend)
	}
}

// trim drops the records kept so far. As NTFS does, it writes CLOSE for the
// files that are still open, and no listing changes.
func (v *fake) trim() {
	v.records, v.journal.First = nil, v.journal.Next
	for _, n := range v.nodes {
		if n.open {
			n.open = false // the next write makes a record again
			v.log(n, n.names[0].parent, diskvolume.ReasonDataExtend|diskvolume.ReasonClose)
		}
	}
}

func (v *fake) link(n, parent *node, label string) {
	n.names = append(n.names, &name{parent: parent, name: label, size: n.size})
	v.log(n, parent, diskvolume.ReasonHardLinkChange|diskvolume.ReasonClose)
}

func (v *fake) rights(n *node, sd string) {
	n.sd = sd
	v.log(n, n.names[0].parent, diskvolume.ReasonSecurityChange|diskvolume.ReasonClose)
}

type child struct {
	n  *node
	at int
}

func (v *fake) children(dir *node) []child {
	var out []child
	for _, n := range v.nodes {
		for i, l := range n.names {
			if l.parent == dir {
				out = append(out, child{n, i})
			}
		}
	}
	slices.SortFunc(out, func(a, b child) int { return slices.Compare(a.n.id[:], b.n.id[:]) })
	return out
}

func (v *fake) listing(dir *node, table *diskvolume.Table, truth bool) diskvolume.Listing {
	l := diskvolume.Listing{Security: table.Add([]byte(dir.sd)), ModTime: dir.mtime}
	for _, c := range v.children(dir) {
		e := diskindex.Entry{Name: c.n.names[c.at].name, ID: c.n.id, Attributes: windows.FILE_ATTRIBUTE_NORMAL, ModTime: c.n.mtime}
		switch {
		case c.n.dir:
			e.Attributes = windows.FILE_ATTRIBUTE_DIRECTORY
		case truth:
			e.Size = c.n.size
		default:
			e.Size = c.n.names[c.at].size
		}
		l.Entries = append(l.Entries, e)
	}
	return l
}

func (v *fake) Serial() uint64             { return 7 }
func (v *fake) Top() (diskindex.ID, error) { return v.root.id, nil }

func (v *fake) Journal() (diskvolume.Journal, error) {
	v.mu.Lock()
	defer v.mu.Unlock()
	return v.journal, v.broken
}

func (v *fake) Read(_ context.Context, id uint64, from int64, fn func(diskvolume.Record)) (int64, error) {
	time.Sleep(v.slow)
	v.mu.Lock()
	defer v.mu.Unlock()
	if v.broken != nil || id != v.journal.ID {
		return from, errors.Join(diskvolume.ErrNoJournal, v.broken)
	}
	for _, r := range v.records {
		if r.Usn >= from {
			fn(r)
		}
	}
	return v.journal.Next, nil
}

func (v *fake) List(dir diskindex.ID, table *diskvolume.Table) (diskvolume.Listing, error) {
	n := v.nodes[dir]
	if n == nil || !n.dir {
		return diskvolume.Listing{}, ErrGone
	}
	return v.listing(n, table, false), nil
}

func (v *fake) Walk(_ context.Context, start []diskindex.ID, table *diskvolume.Table, visit diskvolume.Visit) error {
	v.walks++
	queue := slices.Clone(start)
	for len(queue) > 0 {
		id := queue[0]
		queue = queue[1:]
		l, err := v.List(id, table)
		visit(id, l, err)
		for _, e := range l.Entries {
			if e.Attributes == windows.FILE_ATTRIBUTE_DIRECTORY {
				queue = append(queue, e.ID)
			}
		}
		if during := v.during; during != nil {
			v.during = nil
			during()
		}
	}
	return nil
}

func (v *fake) File(id diskindex.ID) (diskvolume.FileInfo, error) {
	n := v.nodes[id]
	if n == nil {
		return diskvolume.FileInfo{}, ErrGone
	}
	f := diskvolume.FileInfo{Size: n.size, ModTime: n.mtime, Links: uint32(len(n.names))}
	for _, l := range n.names {
		if !slices.Contains(f.Parents, l.parent.id) {
			f.Parents = append(f.Parents, l.parent.id)
		}
	}
	if n == v.root {
		f.Parents = []diskindex.ID{n.id}
	}
	return f, nil
}
