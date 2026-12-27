package diskindex

import (
	"slices"
	"strings"
	"sync"
	"sync/atomic"
	"time"
	"unicode/utf8"
	"unsafe"

	"filedo/inspectrule"
)

// Access reports whether the caller may list a folder with this descriptor
// number. An answer asks once per distinct number; nil allows every folder.
type Access func(desc uint32) bool

// Paths in an answer are relative to the asked folder and separated by slashes,
// as a walk prints them. Unreadable holds the folders the caller may not list,
// "" for the asked folder itself. Nothing is in output order.

// SizesAnswer is what "filedo sizes" reports. A row's Incomplete and the
// answer's Incomplete mean that a folder of that subtree was refused.
type SizesAnswer struct {
	Folders      []inspectrule.FolderRow
	Total        Totals
	Incomplete   bool
	RootFiles    int64
	RootBytes    int64
	SkippedLinks int64 // links in the summed folders: not entered and not counted
	Unreadable   []string
}

// ListQuery is what "filedo list" asks for. Names are lower-case, slash separated
// patterns; MaxDepth 0 is no limit.
type ListQuery struct {
	Names        []string
	Bounds       inspectrule.Bounds
	Kind         string // "file", "dir", "all"
	SortBy       string // "name", "size", "mtime"
	Desc         bool
	Limit        int
	MaxDepth     int
	MaxWireBytes int  // when > 0, abort early with ErrTooLarge once minimum JSON bytes exceed it
	WireOnly     bool // omit ModTime (and LowerPath when Limit <= 0) for wire callers
}

func intDigits(n int64) int {
	digits := 1
	if n < 0 {
		digits = 2
		// Avoid overflowing math.MinInt64.
		if n <= -10 {
			u := uint64(-(n + 1)) + 1
			digits = 1
			for u >= 10 {
				u /= 10
				digits++
			}
			return digits + 1
		}
		return digits
	}
	for n >= 10 {
		n /= 10
		digits++
	}
	return digits
}

// minListEntryWireBytes returns a strict lower bound on the JSON byte length of
// one servwire.Entry object inside "shown":[...].
func minListEntryWireBytes(path, name string, isDir bool, size, mtime int64) int64 {
	n := int64(36 + len(path) + intDigits(size) + intDigits(mtime))
	if name != "" {
		n += int64(10 + len(name))
	}
	if isDir {
		n += 13
	}
	return n
}

// ListAnswer is what "filedo list" reports.
type ListAnswer struct {
	Shown          []inspectrule.Entry
	MatchedCount   int64
	MatchedBytes   int64
	ScannedFiles   int64
	ScannedFolders int64
	SkippedLinks   int64 // links in the listed folders: not entered and not matched
	Unreadable     []string
}

// asked remembers the access answers of one request.
func asked(may Access) Access {
	if may == nil {
		return func(uint32) bool { return true }
	}
	known := map[uint32]bool{}
	return func(desc uint32) bool {
		ok, seen := known[desc]
		if !seen {
			ok = may(desc)
			known[desc] = ok
		}
		return ok
	}
}

func child(rel, name string) string {
	if rel == "" {
		return name
	}
	return rel + "/" + name
}

// rel is the path of n below top, "" for top itself.
func (ix *Index) rel(top, n int32) string {
	var parts []string
	for ; n != top; n = ix.recs[n].parent {
		parts = append(parts, ix.recs[n].name)
	}
	slices.Reverse(parts)
	return strings.Join(parts, "/")
}

// Sizes sums a folder; folders down to maxDepth get their own row.
func (ix *Index) Sizes(dir ID, maxDepth int, may Access) (*SizesAnswer, error) {
	return ix.SizesBounded(dir, maxDepth, 0, false, may)
}

// SizesBounded sums a folder like Sizes, optionally omitting LowerPath for wire
// callers and aborting with ErrTooLarge once minimum row JSON bytes exceed
// maxWireBytes.
func (ix *Index) SizesBounded(dir ID, maxDepth, maxWireBytes int, wireOnly bool, may Access) (*SizesAnswer, error) {
	top, err := ix.find(dir)
	if err != nil {
		return nil, err
	}
	may = asked(may)
	a := &SizesAnswer{}
	var wireBytes int64
	// depth is the folder's own: 0 is the asked folder.
	var sum func(n int32, depth int) (Totals, bool, error)
	sum = func(n int32, depth int) (Totals, bool, error) {
		f := &ix.recs[n]
		if f.flags&flagNotListed != 0 {
			return Totals{}, false, ErrNotListed
		}
		if !may(f.desc) {
			a.Unreadable = append(a.Unreadable, ix.rel(top, n))
			return Totals{}, true, nil
		}
		a.SkippedLinks += f.links
		t := Totals{Bytes: f.ownBytes, Files: int64(len(f.files))}
		if depth == 0 {
			a.RootFiles, a.RootBytes = t.Files, t.Bytes
		}
		incomplete := false
		for c := f.firstChild; c != none; c = ix.recs[c].nextSibling {
			sub, bad, err := sum(c, depth+1)
			if err != nil {
				return Totals{}, false, err
			}
			t.Bytes += sub.Bytes
			t.Files += sub.Files
			t.Folders += sub.Folders + 1
			incomplete = incomplete || bad
			// A path is built only for a row or a refusal.
			if inspectrule.SizesShows(depth+1, maxDepth) {
				childRel := ix.rel(top, c)
				if maxWireBytes > 0 {
					wireBytes += int64(61 + len(childRel) + intDigits(int64(depth+1)) +
						intDigits(sub.Bytes) + intDigits(sub.Files) + intDigits(sub.Folders))
					if bad {
						wireBytes += 18
					}
					if wireBytes > int64(maxWireBytes) {
						return Totals{}, false, ErrTooLarge
					}
				}
				var lowPath string
				if !wireOnly {
					lowPath = strings.ToLower(childRel)
				}
				a.Folders = append(a.Folders, inspectrule.FolderRow{
					Path: childRel, Depth: depth + 1,
					SizeBytes: sub.Bytes, FileCount: sub.Files, FolderCount: sub.Folders,
					Incomplete: bad, LowerPath: lowPath,
				})
			}
		}
		return t, incomplete, nil
	}
	if a.Total, a.Incomplete, err = sum(top, 0); err != nil {
		return nil, err
	}
	return a, nil
}

// List collects the files and folders below a folder that match the query.
// Several goroutines share a large tree; may is still asked by one at a time.
func (ix *Index) List(dir ID, q ListQuery, may Access) (*ListAnswer, error) {
	top, err := ix.find(dir)
	if err != nil {
		return nil, err
	}
	// No more than everything can be kept, whatever limit was asked.
	limit := q.Limit
	if all := ix.recs[top].totalFiles + ix.recs[top].totalFolders; int64(limit) > all {
		limit = 0
	}
	l := &listing{ix: ix, q: q, limit: limit, top: top, may: shared(asked(may)), idle: make(chan *lister, listWorkers)}
	workers := make([]*lister, listWorkers)
	for i := range workers {
		workers[i] = &lister{listing: l}
		l.idle <- workers[i]
	}
	l.start(<-l.idle, top, "", 1)
	l.running.Wait()
	if p := l.panicked.Load(); p != nil {
		panic(*p) // in the caller's goroutine, where it can be recovered
	}
	if l.notListed.Load() {
		return nil, ErrNotListed
	}
	if l.tooLarge.Load() {
		return nil, ErrTooLarge
	}
	a := &ListAnswer{}
	if limit <= 0 {
		total := 0
		active := 0
		var only []inspectrule.Entry
		var totalWire int64
		if q.MaxWireBytes > 0 {
			totalWire = l.wireBytes.Load()
		}
		for _, w := range workers {
			if !w.used {
				continue
			}
			if q.MaxWireBytes > 0 {
				totalWire += w.wireBytes
			}
			a.MatchedCount += w.answer.MatchedCount
			a.MatchedBytes += w.answer.MatchedBytes
			a.ScannedFiles += w.answer.ScannedFiles
			a.ScannedFolders += w.answer.ScannedFolders
			a.SkippedLinks += w.answer.SkippedLinks
			a.Unreadable = append(a.Unreadable, w.answer.Unreadable...)
			if len(w.items) > 0 {
				total += len(w.items)
				only = w.items
				active++
			}
		}
		if q.MaxWireBytes > 0 && totalWire > int64(q.MaxWireBytes) {
			return nil, ErrTooLarge
		}
		switch {
		case active == 1:
			a.Shown = only
		case total > 0:
			shown := make([]inspectrule.Entry, 0, total)
			for _, w := range workers {
				if len(w.items) > 0 {
					shown = append(shown, w.items...)
				}
			}
			a.Shown = shown
		}
		return a, nil
	}
	found := inspectrule.NewTopN(limit, q.SortBy, q.Desc)
	for _, w := range workers {
		if !w.used {
			continue
		}
		a.MatchedCount += w.answer.MatchedCount
		a.MatchedBytes += w.answer.MatchedBytes
		a.ScannedFiles += w.answer.ScannedFiles
		a.ScannedFolders += w.answer.ScannedFolders
		a.SkippedLinks += w.answer.SkippedLinks
		a.Unreadable = append(a.Unreadable, w.answer.Unreadable...)
		for _, e := range w.found.Items() {
			found.Offer(e)
		}
	}
	a.Shown = found.Items()
	if q.MaxWireBytes > 0 {
		var totalWire int64
		for _, e := range a.Shown {
			totalWire += minListEntryWireBytes(e.Path, e.Name, e.IsDir, e.SizeBytes, e.ModAt.UnixNano())
			if totalWire > int64(q.MaxWireBytes) {
				return nil, ErrTooLarge
			}
		}
	}
	return a, nil
}

const (
	listWorkers       = 8
	wireFlushChunk    = 64 * 1024
	matchedFlushChunk = 1024
	arenaChunk        = 64 * 1024
)

// listShare is how many entries a subtree needs to be worth another goroutine.
var listShare int64 = 4096

// strArena packs immutable strings for one worker into fixed chunks so a large
// listing makes a few hundred allocations instead of several per match. A chunk
// is never resized once strings point into it.
type strArena struct {
	buf []byte
}

func (a *strArena) alloc(n int) []byte {
	if n > arenaChunk {
		return make([]byte, n)
	}
	if len(a.buf) < n {
		a.buf = make([]byte, arenaChunk)
	}
	b := a.buf[:n:n]
	a.buf = a.buf[n:]
	return b
}

func (a *strArena) join(rel, name string) string {
	if rel == "" {
		if name == "" {
			return ""
		}
		b := a.alloc(len(name))
		copy(b, name)
		return unsafe.String(unsafe.SliceData(b), len(b))
	}
	n := len(rel) + 1 + len(name)
	b := a.alloc(n)
	copy(b, rel)
	b[len(rel)] = '/'
	copy(b[len(rel)+1:], name)
	return unsafe.String(unsafe.SliceData(b), n)
}

func (a *strArena) formatTime(at time.Time) string {
	const need = 32
	if len(a.buf) < need {
		a.buf = make([]byte, arenaChunk)
	}
	b := a.buf[:0:need]
	out := at.AppendFormat(b, time.RFC3339)
	if len(out) > 0 && unsafe.SliceData(out) == unsafe.SliceData(b) {
		a.buf = a.buf[len(out):]
		return unsafe.String(unsafe.SliceData(out), len(out))
	}
	return string(out)
}

func (a *strArena) lower(s string) string {
	for i := range len(s) {
		c := s[i]
		if c >= utf8.RuneSelf {
			return strings.ToLower(s)
		}
		if 'A' <= c && c <= 'Z' {
			n := len(s)
			var b []byte
			inArena := n <= arenaChunk
			if inArena {
				if len(a.buf) < n {
					a.buf = make([]byte, arenaChunk)
				}
				b = a.buf[:n:n]
			} else {
				b = make([]byte, n)
			}
			copy(b[:i], s[:i])
			b[i] = c + ('a' - 'A')
			for j := i + 1; j < n; j++ {
				d := s[j]
				if d >= utf8.RuneSelf {
					return strings.ToLower(s)
				}
				if 'A' <= d && d <= 'Z' {
					d += 'a' - 'A'
				}
				b[j] = d
			}
			if inArena {
				a.buf = a.buf[n:]
			}
			return unsafe.String(unsafe.SliceData(b), n)
		}
	}
	return s
}

// listing is one List that is running.
type listing struct {
	ix        *Index
	q         ListQuery
	limit     int
	top       int32
	may       Access
	idle      chan *lister // the workers that have nothing to do
	running   sync.WaitGroup
	abort     atomic.Bool
	notListed atomic.Bool
	tooLarge  atomic.Bool
	wireBytes atomic.Int64
	matched   atomic.Int64
	panicked  atomic.Pointer[any]
}

// lister is one worker of a listing with what it found.
type lister struct {
	*listing
	used      bool
	answer    ListAnswer
	items     []inspectrule.Entry // kept directly when limit <= 0
	found     *inspectrule.TopN   // kept when limit > 0
	names     *inspectrule.Matcher
	known     map[uint32]bool // the access answers, so that few of them need the lock
	parts     []string        // scratch for rel()
	arena     strArena        // packed strings when limit <= 0
	wireBytes int64           // unflushed minimum wire bytes when limit <= 0
	matched   int64           // unflushed match count when limit > maxEntries
}

// start gives a subtree to an idle worker.
func (l *listing) start(w *lister, n int32, rel string, depth int) {
	l.running.Go(func() {
		defer func() {
			if p := recover(); p != nil {
				l.panicked.Store(&p)
			}
			l.idle <- w
		}()
		if !w.used {
			w.used = true
			if l.limit > 0 {
				w.found = inspectrule.NewTopN(l.limit, l.q.SortBy, l.q.Desc)
			}
			w.names = inspectrule.NewMatcher(l.q.Names)
			w.known = map[uint32]bool{}
		}
		w.walk(n, rel, depth)
	})
}

// shared lets one goroutine at a time ask.
func shared(may Access) Access {
	var mu sync.Mutex
	return func(desc uint32) bool {
		mu.Lock()
		defer mu.Unlock()
		return may(desc)
	}
}

func (w *lister) allowed(desc uint32) bool {
	ok, seen := w.known[desc]
	if !seen {
		ok = w.may(desc)
		w.known[desc] = ok
	}
	return ok
}

func (w *lister) rel(n int32) string {
	if n == w.top {
		return ""
	}
	parts := w.parts[:0]
	total := 0
	for cur := n; cur != w.top; cur = w.ix.recs[cur].parent {
		name := w.ix.recs[cur].name
		parts = append(parts, name)
		total += len(name)
	}
	w.parts = parts
	total += len(parts) - 1
	var b []byte
	if w.limit <= 0 {
		b = w.arena.alloc(total)
	} else {
		b = make([]byte, total)
	}
	pos := 0
	for i := len(parts) - 1; i >= 0; i-- {
		if i < len(parts)-1 {
			b[pos] = '/'
			pos++
		}
		pos += copy(b[pos:], parts[i])
	}
	return unsafe.String(unsafe.SliceData(b), total)
}

func (w *lister) offer(e inspectrule.Entry, mtime int64) {
	at := time.Unix(0, mtime)
	if !w.q.Bounds.TimeFits(at) {
		return
	}
	e.ModAt = at
	w.answer.MatchedCount++
	w.answer.MatchedBytes += e.SizeBytes
	if w.limit <= 0 {
		if w.q.MaxWireBytes > 0 {
			w.wireBytes += minListEntryWireBytes(e.Path, e.Name, e.IsDir, e.SizeBytes, mtime)
			flushAt := min(int64(wireFlushChunk), int64(w.q.MaxWireBytes)+1)
			if w.wireBytes >= flushAt {
				total := w.listing.wireBytes.Add(w.wireBytes)
				w.wireBytes = 0
				if total > int64(w.q.MaxWireBytes) {
					w.tooLarge.Store(true)
					w.abort.Store(true)
					return
				}
			}
		}
		if !w.q.WireOnly {
			e.ModTime = w.arena.formatTime(at)
			e.LowerPath = w.arena.lower(e.Path)
		}
		w.items = append(w.items, e)
		return
	}
	if w.q.MaxWireBytes > 0 {
		// Even an empty-path entry plus its array comma takes at least 39 bytes.
		maxEntries := int64(w.q.MaxWireBytes / 39)
		if int64(w.limit) > maxEntries {
			w.matched++
			flushAt := min(int64(matchedFlushChunk), maxEntries+1)
			if w.matched >= flushAt {
				total := w.listing.matched.Add(w.matched)
				w.matched = 0
				if total > maxEntries {
					w.tooLarge.Store(true)
					w.abort.Store(true)
					return
				}
			}
		}
	}
	if !w.q.WireOnly {
		e.ModTime = at.Format(time.RFC3339)
	}
	e.LowerPath = strings.ToLower(e.Path)
	w.found.Offer(e)
}

// walk lists the folder n and what is below it. rel is its path when a pattern
// needs the path of every folder, else "": the path is then built only for a
// match, because most folders have none. depth is that of the folder's
// children: 1 for the asked folder.
func (w *lister) walk(n int32, rel string, depth int) {
	ix, f := w.ix, &w.ix.recs[n]
	if w.abort.Load() {
		return
	}
	if f.flags&flagNotListed != 0 {
		w.notListed.Store(true)
		w.abort.Store(true)
		return
	}
	if !w.allowed(f.desc) {
		w.answer.Unreadable = append(w.answer.Unreadable, w.rel(n))
		return
	}
	w.answer.SkippedLinks += f.links
	byPath := w.names.WantsPath()
	built := byPath
	path := func() string {
		if !built {
			rel, built = w.rel(n), true
		}
		return rel
	}
	wantsFolders, descends := inspectrule.WantsFolders(w.q.Kind), inspectrule.ListDescends(depth, w.q.MaxDepth)
	for c := f.firstChild; c != none; c = ix.recs[c].nextSibling {
		sub := &ix.recs[c]
		w.answer.ScannedFolders++
		if wantsFolders && (w.names.Name(sub.name) || byPath && w.names.Path(rel, sub.name)) {
			var p string
			if r := path(); r == "" {
				p = sub.name
			} else if w.limit <= 0 {
				p = w.arena.join(r, sub.name)
			} else {
				p = r + "/" + sub.name
			}
			w.offer(inspectrule.Entry{Path: p, Name: sub.name, IsDir: true}, sub.mtime)
			if w.abort.Load() {
				return
			}
		}
		if !descends {
			continue
		}
		subRel := ""
		if byPath {
			subRel = child(rel, sub.name)
		}
		if sub.totalFiles+sub.totalFolders >= listShare {
			select {
			case other := <-w.idle:
				w.start(other, c, subRel, depth+1)
				continue
			default:
			}
		}
		w.walk(c, subRel, depth+1)
	}
	if !inspectrule.WantsFiles(w.q.Kind) {
		return
	}
	w.answer.ScannedFiles += int64(len(f.files))
	for i := range f.files {
		size := f.files[i].size
		if !w.q.Bounds.SizeFits(size) {
			continue
		}
		// Millions of names are asked: nothing is copied for one that does not
		// match, and a listing's names are never changed in place.
		b := f.fileName(i)
		name := unsafe.String(unsafe.SliceData(b), len(b))
		if w.names.Name(name) || byPath && w.names.Path(rel, name) {
			var p string
			if w.limit <= 0 {
				p = w.arena.join(path(), name)
			} else if r := path(); r == "" {
				p = strings.Clone(name)
			} else {
				p = r + "/" + name
			}
			w.offer(inspectrule.Entry{Path: p, SizeBytes: size}, f.files[i].mtime)
			if w.abort.Load() {
				return
			}
		}
	}
}
