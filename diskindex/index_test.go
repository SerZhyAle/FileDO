package diskindex

import (
	"bytes"
	"errors"
	"fmt"
	"math/rand/v2"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"
	"time"

	"filedo/inspectrule"
)

const (
	aDir   = 0x10
	aFile  = 0x20
	aLink  = 0x400
	tagSym = 0xA000000C
)

func id(n int) ID { return ID{byte(n), byte(n >> 8), byte(n >> 16)} }

// The model: every folder by number, its path found by going up.
type mFile struct{ size, mtime int64 }

type mDir struct {
	parent   *mDir
	num      int
	name     string
	mtime    int64
	desc     uint32
	unlisted bool
	files    map[string]mFile
	subs     map[int]*mDir
}

func newDir(num int, name string) *mDir {
	return &mDir{num: num, name: name, unlisted: true, files: map[string]mFile{}, subs: map[int]*mDir{}}
}

func (d *mDir) all(out []*mDir) []*mDir {
	out = append(out, d)
	keys := make([]int, 0, len(d.subs))
	for k := range d.subs {
		keys = append(keys, k)
	}
	slices.Sort(keys)
	for _, k := range keys {
		out = d.subs[k].all(out)
	}
	return out
}

func (d *mDir) holds(o *mDir) bool {
	for ; o != nil; o = o.parent {
		if o == d {
			return true
		}
	}
	return false
}

func attach(d, parent *mDir) {
	if d.parent != nil {
		delete(d.parent.subs, d.num)
	}
	d.parent = parent
	parent.subs[d.num] = d
}

// listing is what a volume would report for the model folder, with a link and
// an irregular file that must be left out.
func (d *mDir) listing() []Entry {
	out := []Entry{
		{Name: "junction", ID: id(1 << 20), Attributes: aDir | aLink, ReparseTag: 0xA0000003},
		{Name: "symlink", Attributes: aFile | aLink, ReparseTag: tagSym, Size: 999},
	}
	for _, s := range d.subs {
		out = append(out, Entry{Name: s.name, ID: id(s.num), Attributes: aDir, ModTime: s.mtime})
	}
	for name, f := range d.files {
		out = append(out, Entry{Name: name, Attributes: aFile, Size: f.size, ModTime: f.mtime})
	}
	return out
}

func wantSizes(top *mDir, maxDepth int, may Access) (*SizesAnswer, error) {
	a := &SizesAnswer{}
	var sum func(d *mDir, rel string, depth int) (Totals, bool, error)
	sum = func(d *mDir, rel string, depth int) (t Totals, bad bool, err error) {
		if d.unlisted {
			return t, false, ErrNotListed
		}
		if !may(d.desc) {
			a.Unreadable = append(a.Unreadable, rel)
			return t, true, nil
		}
		a.SkippedLinks += 2 // mDir.listing adds one junction and one symlink per readable folder
		for _, f := range d.files {
			t.Bytes += f.size
			t.Files++
		}
		if depth == 0 {
			a.RootBytes, a.RootFiles = t.Bytes, t.Files
		}
		for _, s := range d.subs {
			p := child(rel, s.name)
			st, sb, err := sum(s, p, depth+1)
			if err != nil {
				return t, false, err
			}
			t.Bytes, t.Files, t.Folders, bad = t.Bytes+st.Bytes, t.Files+st.Files, t.Folders+st.Folders+1, bad || sb
			if depth+1 <= maxDepth {
				a.Folders = append(a.Folders, inspectrule.FolderRow{Path: p, Depth: depth + 1, SizeBytes: st.Bytes,
					FileCount: st.Files, FolderCount: st.Folders, Incomplete: sb, LowerPath: strings.ToLower(p)})
			}
		}
		return t, bad, nil
	}
	var err error
	a.Total, a.Incomplete, err = sum(top, "", 0)
	return a, err
}

func wantList(top *mDir, q ListQuery, may Access) (*ListAnswer, error) {
	a := &ListAnswer{}
	found := inspectrule.NewTopN(q.Limit, q.SortBy, q.Desc)
	offer := func(path, name string, isDir bool, size, mtime int64) {
		at := time.Unix(0, mtime)
		base := path[strings.LastIndex(path, "/")+1:]
		if !inspectrule.MatchName(q.Names, base, path) || !q.Bounds.TimeFits(at) || (!isDir && !q.Bounds.SizeFits(size)) {
			return
		}
		a.MatchedCount++
		a.MatchedBytes += size
		found.Offer(inspectrule.Entry{Path: path, Name: name, IsDir: isDir, SizeBytes: size,
			ModTime: at.Format(time.RFC3339), ModAt: at, LowerPath: strings.ToLower(path)})
	}
	var walk func(d *mDir, rel string, depth int) error
	walk = func(d *mDir, rel string, depth int) error {
		if d.unlisted {
			return ErrNotListed
		}
		if !may(d.desc) {
			a.Unreadable = append(a.Unreadable, rel)
			return nil
		}
		for _, s := range d.subs {
			p := child(rel, s.name)
			a.ScannedFolders++
			if inspectrule.WantsFolders(q.Kind) {
				offer(p, s.name, true, 0, s.mtime)
			}
			if inspectrule.ListDescends(depth, q.MaxDepth) {
				if err := walk(s, p, depth+1); err != nil {
					return err
				}
			}
		}
		if inspectrule.WantsFiles(q.Kind) {
			for name, f := range d.files {
				a.ScannedFiles++
				offer(child(rel, name), "", false, f.size, f.mtime)
			}
		}
		return nil
	}
	err := walk(top, "", 1)
	a.Shown = found.Items()
	return a, err
}

func sorted(a any) string {
	switch v := a.(type) {
	case *SizesAnswer:
		slices.SortFunc(v.Folders, func(x, y inspectrule.FolderRow) int { return strings.Compare(x.Path, y.Path) })
		slices.Sort(v.Unreadable)
		return fmt.Sprintf("%+v", *v)
	case *ListAnswer:
		slices.SortFunc(v.Shown, func(x, y inspectrule.Entry) int { return strings.Compare(x.Path, y.Path) })
		slices.Sort(v.Unreadable)
		out := fmt.Sprintf("%d %d %d %d %q", v.MatchedCount, v.MatchedBytes, v.ScannedFiles, v.ScannedFolders, v.Unreadable)
		for _, e := range v.Shown {
			out += fmt.Sprintf("\n%q %q %v %d %s", e.Path, e.Name, e.IsDir, e.SizeBytes, e.ModTime)
		}
		return out
	}
	return ""
}

// compare checks every total and a random sizes and list answer.
func compare(t *testing.T, r *rand.Rand, ix *Index, top *mDir, where string) {
	t.Helper()
	dirs := top.all(nil)
	if ix.Folders() != len(dirs) {
		t.Fatalf("%s: %d folders, want %d", where, ix.Folders(), len(dirs))
	}
	for _, d := range dirs {
		var want Totals
		for i, s := range d.all(nil) {
			if i > 0 {
				want.Folders++
			}
			for _, f := range s.files {
				want.Files++
				want.Bytes += f.size
			}
		}
		if got, err := ix.Totals(id(d.num)); err != nil || got != want {
			t.Fatalf("%s: totals of %d = %+v (%v), want %+v", where, d.num, got, err, want)
		}
	}
	allowAll := r.IntN(2) == 0
	may := func(desc uint32) bool { return allowAll || desc != 3 }
	for _, d := range []*mDir{top, dirs[r.IntN(len(dirs))]} {
		depth := 1 + r.IntN(3)
		want, wantErr := wantSizes(d, depth, may)
		got, err := ix.Sizes(id(d.num), depth, may)
		if !errors.Is(err, wantErr) || (err == nil && sorted(got) != sorted(want)) {
			t.Fatalf("%s: sizes of %d depth %d\n got %v %s\nwant %v %s", where, d.num, depth, err, sorted(got), wantErr, sorted(want))
		}
		q := ListQuery{
			Kind:     []string{"file", "dir", "all"}[r.IntN(3)],
			SortBy:   []string{"name", "size", "mtime"}[r.IntN(3)],
			Desc:     r.IntN(2) == 0,
			Limit:    r.IntN(3) * 5,
			MaxDepth: r.IntN(4),
		}
		if r.IntN(2) == 0 {
			q.Names = []string{[]string{"*1*", "f*", "*/f*", "**/f{1,2}.dat", "**/dir*/**/f3.dat", "{dir1*/**,f4.dat}"}[r.IntN(6)]}
		}
		if r.IntN(2) == 0 {
			q.Bounds = inspectrule.Bounds{HasMinSize: true, MinSize: 20, HasNewer: true, NewerCut: time.Unix(0, 100)}
		}
		wl, wantErr := wantList(d, q, may)
		gl, err := ix.List(id(d.num), q, may)
		if !errors.Is(err, wantErr) || (err == nil && sorted(gl) != sorted(wl)) {
			t.Fatalf("%s: list of %d %+v\n got %v %s\nwant %v %s", where, d.num, q, err, sorted(gl), wantErr, sorted(wl))
		}
	}
}

func TestRandomChanges(t *testing.T) {
	// These trees are small: let the workers of a list share them all the same.
	defer func(n int64) { listShare = n }(listShare)
	listShare = 2
	const seed = 1005
	r := rand.New(rand.NewPCG(seed, seed))
	top := newDir(0, "")
	ix := New(id(0))
	next := 1
	relist := func(d *mDir) {
		if _, err := ix.Replace(id(d.num), d.desc, d.listing()); err != nil {
			t.Fatalf("seed %d: replace %d: %v", seed, d.num, err)
		}
		d.unlisted = false
	}
	relist(top)
	for batch := range 120 {
		for range 40 {
			dirs := top.all(nil)
			d := dirs[r.IntN(len(dirs))]
			other := dirs[r.IntN(len(dirs))]
			switch op := r.IntN(10); {
			case op < 4: // change the listing
				for range r.IntN(5) {
					switch r.IntN(4) {
					case 0:
						if len(dirs) < 150 {
							s := newDir(next, fmt.Sprintf("Dir%d", next))
							s.mtime = int64(r.IntN(1000))
							attach(s, d)
							next++
						}
					case 1:
						d.files[fmt.Sprintf("F%d.dat", r.IntN(12))] = mFile{int64(r.IntN(100)), int64(r.IntN(1000))}
					case 2:
						delete(d.files, fmt.Sprintf("F%d.dat", r.IntN(12)))
					case 3: // a folder that moved in shows up in this listing
						if !other.holds(d) {
							attach(other, d)
						}
					}
				}
				d.desc = uint32(r.IntN(4))
				relist(d)
			case op == 4:
				if d != top && r.IntN(3) == 0 {
					delete(d.parent.subs, d.num)
					if err := ix.Remove(id(d.num)); err != nil {
						t.Fatalf("seed %d: remove: %v", seed, err)
					}
				}
			case op == 5:
				if d != top && !d.holds(other) {
					d.name = fmt.Sprintf("Moved%d_%d", d.num, r.IntN(100))
					attach(d, other)
					if err := ix.Move(id(d.num), id(other.num), d.name); err != nil {
						t.Fatalf("seed %d: move: %v", seed, err)
					}
				}
			case op == 6:
				for name := range d.files {
					// The smallest name, so that the seed decides the run.
					for n := range d.files {
						name = min(name, n)
					}
					f := mFile{int64(r.IntN(100)), int64(r.IntN(1000))}
					d.files[name] = f
					if err := ix.SetFile(id(d.num), name, f.size, f.mtime); err != nil {
						t.Fatalf("seed %d: set file: %v", seed, err)
					}
					break
				}
			case op == 7:
				if r.IntN(8) == 0 {
					for _, s := range d.subs {
						s.parent = nil
					}
					d.subs, d.files, d.unlisted, d.desc = map[int]*mDir{}, map[string]mFile{}, true, 0
					if err := ix.MarkUnlisted(id(d.num)); err != nil {
						t.Fatalf("seed %d: mark unlisted: %v", seed, err)
					}
				}
			default: // list a folder that is not listed yet
				for _, u := range dirs {
					if u.unlisted {
						relist(u)
						break
					}
				}
			}
		}
		if batch%2 == 0 {
			for _, u := range top.all(nil) {
				if u.unlisted {
					relist(u)
				}
			}
		}
		compare(t, r, ix, top, fmt.Sprintf("seed %d batch %d", seed, batch))
		if batch%20 == 0 {
			path := filepath.Join(t.TempDir(), "index")
			mark := Mark{VolumeSerial: 7, JournalID: 8, Position: 9}
			if err := ix.Save(path, mark, []byte("kept")); err != nil {
				t.Fatal(err)
			}
			loaded, got, _, err := Load(path, 7)
			if err != nil || got != mark {
				t.Fatalf("seed %d: load: %+v %v", seed, got, err)
			}
			compare(t, r, loaded, top, fmt.Sprintf("seed %d batch %d loaded", seed, batch))
			ix = loaded
		}
	}
}

func TestResolveAndRefusedChanges(t *testing.T) {
	ix := New(id(0))
	if _, err := ix.Sizes(id(0), 1, nil); !errors.Is(err, ErrNotListed) {
		t.Fatalf("a new index answered: %v", err)
	}
	must := func(dir int, entries ...Entry) {
		t.Helper()
		if _, err := ix.Replace(id(dir), 0, entries); err != nil {
			t.Fatal(err)
		}
	}
	must(0, Entry{Name: "Users", ID: id(1), Attributes: aDir},
		Entry{Name: "Cloud", ID: id(2), Attributes: aDir | aLink, ReparseTag: 0x9000001A})
	must(1, Entry{Name: "Ärger", ID: id(3), Attributes: aDir})
	for path, want := range map[string]int{"": 0, `\`: 0, `users\äRGER`: 3, "USERS/": 1} {
		if got, err := ix.Resolve(path); err != nil || got != id(want) {
			t.Errorf("Resolve(%q) = %v %v, want %d", path, got, err, want)
		}
	}
	for _, path := range []string{"none", "cloud", `Users\none`} {
		if _, err := ix.Resolve(path); !errors.Is(err, ErrNotFound) {
			t.Errorf("Resolve(%q): %v", path, err)
		}
	}
	if _, err := ix.Replace(id(3), 0, []Entry{{Name: "loop", ID: id(1), Attributes: aDir}}); !errors.Is(err, ErrBadListing) {
		t.Errorf("a cycle: %v", err)
	}
	if err := ix.Move(id(1), id(3), "x"); !errors.Is(err, ErrBadListing) {
		t.Errorf("a move into itself: %v", err)
	}
	if err := ix.Remove(id(0)); !errors.Is(err, ErrBadListing) {
		t.Errorf("removing the root: %v", err)
	}
	asks := 0
	if _, err := ix.List(id(1), ListQuery{Kind: "dir", MaxDepth: 1}, func(uint32) bool { asks++; return true }); err != nil || asks != 1 {
		t.Errorf("a not listed folder below the depth: %v, asked %d times", err, asks)
	}
}

func TestLoadRefuses(t *testing.T) {
	ix := New(id(0))
	if _, err := ix.Replace(id(0), 0, []Entry{{Name: "a", ID: id(1), Attributes: aDir}, {Name: "f", Attributes: aFile, Size: 5}}); err != nil {
		t.Fatal(err)
	}
	path := filepath.Join(t.TempDir(), "index")
	if err := ix.Save(path, Mark{VolumeSerial: 7}, []byte("kept")); err != nil {
		t.Fatal(err)
	}
	good, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	refused := func(name string, data []byte, serial uint64) {
		t.Helper()
		if err := os.WriteFile(path, data, 0o600); err != nil {
			t.Fatal(err)
		}
		if got, _, _, err := Load(path, serial); got != nil || !errors.Is(err, ErrNoIndex) {
			t.Errorf("%s: %v", name, err)
		}
	}
	flip := func(at int) []byte {
		b := slices.Clone(good)
		b[at] ^= 1
		return b
	}
	refused("magic", flip(0), 7)
	refused("layout version", flip(len(magic)), 7)
	refused("volume serial", good, 8)
	refused("checksum", flip(len(good)-1), 7)
	refused("data after the end", append(slices.Clone(good), 0), 7)
	for n := range good {
		refused(fmt.Sprintf("cut to %d", n), good[:n], 7)
		refused(fmt.Sprintf("byte %d changed", n), flip(n), 7)
	}
}

// The service recovers a failed answer in the goroutine that asked for it.
func TestListPanicReachesTheCaller(t *testing.T) {
	ix := New(id(0))
	defer func() {
		if p := recover(); p != "broken" {
			t.Errorf("recovered %v", p)
		}
	}()
	if _, err := ix.Replace(id(0), 1, nil); err != nil {
		t.Fatal(err)
	}
	ix.List(id(0), ListQuery{Kind: "all"}, func(uint32) bool { panic("broken") })
	t.Error("the panic was lost")
}

func TestListFieldsAndOrder(t *testing.T) {
	defer func(n int64) { listShare = n }(listShare)
	listShare = 1

	ix := New(id(0))
	must := func(dir int, entries ...Entry) {
		t.Helper()
		if _, err := ix.Replace(id(dir), 0, entries); err != nil {
			t.Fatal(err)
		}
	}
	t0 := time.Unix(0, 0).UnixNano()
	t1 := time.Date(2024, 1, 15, 8, 30, 45, 123, time.UTC).UnixNano()
	t2 := time.Date(2024, 7, 15, 22, 10, 5, 0, time.UTC).UnixNano()
	t3 := time.Date(2026, 12, 23, 14, 0, 0, 0, time.UTC).UnixNano()
	t4 := time.Date(2025, 11, 2, 1, 30, 0, 0, time.UTC).UnixNano()

	must(0,
		Entry{Name: "RootUpper.GO", Attributes: aFile, Size: 30, ModTime: t1},
		Entry{Name: "rootlower.go", Attributes: aFile, Size: 10, ModTime: t0},
		Entry{Name: "DirA", ID: id(1), Attributes: aDir, ModTime: t2},
		Entry{Name: "dirb", ID: id(2), Attributes: aDir, ModTime: t3},
		Entry{Name: "AbC", ID: id(3), Attributes: aDir, ModTime: t1},
	)
	must(1,
		Entry{Name: "SubB", ID: id(4), Attributes: aDir, ModTime: t1},
		Entry{Name: "Same.go", Attributes: aFile, Size: 20, ModTime: t2},
	)
	must(4,
		Entry{Name: "FileC.GO", Attributes: aFile, Size: 20, ModTime: t4},
		Entry{Name: "lower.go", Attributes: aFile, Size: 40, ModTime: t3},
	)
	must(2,
		Entry{Name: "plain.go", Attributes: aFile, Size: 5, ModTime: t1},
	)
	// Mixed ASCII uppercase followed by non-ASCII UTF-8 exercises lower() fallback.
	must(3,
		Entry{Name: "Ärger.GO", Attributes: aFile, Size: 15, ModTime: t2},
		Entry{Name: "CAFÉ.go", Attributes: aFile, Size: 15, ModTime: t2},
	)

	want := map[string]inspectrule.Entry{}
	add := func(path, name string, isDir bool, size, mtime int64) {
		at := time.Unix(0, mtime)
		want[path] = inspectrule.Entry{
			Path:      path,
			Name:      name,
			IsDir:     isDir,
			SizeBytes: size,
			ModTime:   at.Format(time.RFC3339),
			ModAt:     at,
			LowerPath: strings.ToLower(path),
		}
	}
	add("RootUpper.GO", "", false, 30, t1)
	add("rootlower.go", "", false, 10, t0)
	add("DirA", "DirA", true, 0, t2)
	add("dirb", "dirb", true, 0, t3)
	add("AbC", "AbC", true, 0, t1)
	add("DirA/SubB", "SubB", true, 0, t1)
	add("DirA/Same.go", "", false, 20, t2)
	add("DirA/SubB/FileC.GO", "", false, 20, t4)
	add("DirA/SubB/lower.go", "", false, 40, t3)
	add("dirb/plain.go", "", false, 5, t1)
	add("AbC/Ärger.GO", "", false, 15, t2)
	add("AbC/CAFÉ.go", "", false, 15, t2)

	for _, limit := range []int{0, -1, len(want) + 10, 4} {
		for _, sortBy := range []string{"name", "size", "mtime"} {
			for _, desc := range []bool{false, true} {
				q := ListQuery{Kind: "all", SortBy: sortBy, Desc: desc, Limit: limit}
				got, err := ix.List(id(0), q, nil)
				if err != nil {
					t.Fatalf("limit=%d sort=%s desc=%v: %v", limit, sortBy, desc, err)
				}
				if got.MatchedCount != int64(len(want)) {
					t.Fatalf("limit=%d: matched=%d want %d", limit, got.MatchedCount, len(want))
				}
				wantLen := len(want)
				if limit > 0 && limit < wantLen {
					wantLen = limit
				}
				if len(got.Shown) != wantLen {
					t.Fatalf("limit=%d: shown=%d want %d", limit, len(got.Shown), wantLen)
				}
				// Compare every field against the reference entries.
				for _, e := range got.Shown {
					w, ok := want[e.Path]
					if !ok {
						t.Fatalf("limit=%d: unexpected entry %+v", limit, e)
					}
					if e.Name != w.Name || e.IsDir != w.IsDir || e.SizeBytes != w.SizeBytes ||
						e.ModTime != w.ModTime || !e.ModAt.Equal(w.ModAt) || e.LowerPath != w.LowerPath {
						t.Fatalf("limit=%d: entry %q = %+v, want %+v", limit, e.Path, e, w)
					}
				}
				// Check exact sort order against reference TopN.
				refTop := inspectrule.NewTopN(limit, sortBy, desc)
				for _, w := range want {
					refTop.Offer(w)
				}
				refItems := refTop.Items()
				slices.SortFunc(refItems, func(a, b inspectrule.Entry) int {
					if inspectrule.Less(a, b, sortBy, desc) {
						return -1
					}
					if inspectrule.Less(b, a, sortBy, desc) {
						return 1
					}
					return 0
				})
				slices.SortFunc(got.Shown, func(a, b inspectrule.Entry) int {
					if inspectrule.Less(a, b, sortBy, desc) {
						return -1
					}
					if inspectrule.Less(b, a, sortBy, desc) {
						return 1
					}
					return 0
				})
				for i := range got.Shown {
					if got.Shown[i] != refItems[i] {
						t.Fatalf("limit=%d sort=%s desc=%v pos=%d: got %+v want %+v",
							limit, sortBy, desc, i, got.Shown[i], refItems[i])
					}
				}
			}
		}
	}

	// Verify arena.formatTime fallback directly for >32-byte RFC3339 output.
	var a strArena
	longTime := time.Date(100000000, 1, 1, 0, 0, 0, 0, time.FixedZone("UTC+2", 2*3600))
	if got, ref := a.formatTime(longTime), longTime.Format(time.RFC3339); got != ref {
		t.Fatalf("formatTime far future = %q, want %q", got, ref)
	}
	// Verify arena.lower handles non-ASCII after ASCII uppercase without advancing arena.
	mixed := "AbC/Ärger.GO"
	before := len(a.buf)
	if got, ref := a.lower(mixed), strings.ToLower(mixed); got != ref {
		t.Fatalf("lower(%q) = %q, want %q", mixed, got, ref)
	}
	if before > 0 && len(a.buf) != before {
		t.Fatalf("lower fallback consumed arena bytes: before=%d after=%d", before, len(a.buf))
	}
}

func TestListMaxWireBytesAbortsEarly(t *testing.T) {
	const (
		numDirs = 40
		perDir  = 50
	)
	ix := New(id(0))
	var rootEntries []Entry
	for d := 1; d <= numDirs; d++ {
		rootEntries = append(rootEntries, Entry{Name: fmt.Sprintf("dir-%02d", d), ID: id(d), Attributes: aDir})
	}
	if _, err := ix.Replace(id(0), 1000, rootEntries); err != nil {
		t.Fatal(err)
	}
	for d := 1; d <= numDirs; d++ {
		var files []Entry
		for f := range perDir {
			files = append(files, Entry{
				Name:       fmt.Sprintf("item-%03d.dat", f),
				Attributes: aFile,
				Size:       int64(f + 1),
				ModTime:    int64(f+1) * 1e9,
			})
		}
		if _, err := ix.Replace(id(d), uint32(d), files); err != nil {
			t.Fatal(err)
		}
	}

	// Small MaxWireBytes aborts early without visiting every folder.
	asks := 0
	may := func(uint32) bool { asks++; return true }
	if _, err := ix.List(id(0), ListQuery{Kind: "file", SortBy: "name", MaxWireBytes: 1500, WireOnly: true}, may); !errors.Is(err, ErrTooLarge) {
		t.Fatalf("small limit: got %v, want ErrTooLarge", err)
	}
	if asks >= numDirs+1 {
		t.Fatalf("expected early abort before scanning all %d folders, asked %d", numDirs, asks)
	}

	// Generous MaxWireBytes succeeds and WireOnly omits ModTime/LowerPath when Limit == 0.
	got, err := ix.List(id(0), ListQuery{Kind: "file", SortBy: "name", MaxWireBytes: 1 << 20, WireOnly: true}, nil)
	if err != nil {
		t.Fatalf("large limit: %v", err)
	}
	if got.MatchedCount != numDirs*perDir || len(got.Shown) != numDirs*perDir {
		t.Fatalf("large limit: matched=%d shown=%d, want %d", got.MatchedCount, len(got.Shown), numDirs*perDir)
	}
	for _, e := range got.Shown {
		if e.ModTime != "" || e.LowerPath != "" {
			t.Fatalf("WireOnly limit=0 populated ModTime=%q LowerPath=%q", e.ModTime, e.LowerPath)
		}
		if e.Path == "" || e.ModAt.IsZero() {
			t.Fatalf("WireOnly dropped Path or ModAt: %+v", e)
		}
	}

	// Limit > 10_000 (former workerLimit) with small MaxWireBytes aborts early.
	asks = 0
	if _, err := ix.List(id(0), ListQuery{Kind: "file", SortBy: "name", Limit: 12_000, MaxWireBytes: 1500, WireOnly: true}, may); !errors.Is(err, ErrTooLarge) {
		t.Fatalf("large Limit + small MaxWireBytes: got %v, want ErrTooLarge", err)
	}
	if asks >= numDirs+1 {
		t.Fatalf("large Limit expected early abort, asked %d", asks)
	}

	// Bounded Limit that fits returns exact count with WireOnly omitting ModTime.
	top, err := ix.List(id(0), ListQuery{Kind: "file", SortBy: "size", Desc: true, Limit: 5, MaxWireBytes: 4096, WireOnly: true}, nil)
	if err != nil {
		t.Fatalf("top-5: %v", err)
	}
	if len(top.Shown) != 5 {
		t.Fatalf("top-5: got %d, want 5", len(top.Shown))
	}
	if top.Shown[0].ModTime != "" {
		t.Fatalf("top-5 WireOnly populated ModTime=%q", top.Shown[0].ModTime)
	}
}

func TestSizesBoundedAbortsEarly(t *testing.T) {
	ix := New(id(0))
	var entries []Entry
	for d := 1; d <= 30; d++ {
		entries = append(entries, Entry{Name: fmt.Sprintf("Folder-%02d", d), ID: id(d), Attributes: aDir})
	}
	if _, err := ix.Replace(id(0), 1, entries); err != nil {
		t.Fatal(err)
	}
	for d := 1; d <= 30; d++ {
		if _, err := ix.Replace(id(d), 1, []Entry{{Name: "a.bin", Attributes: aFile, Size: 10}}); err != nil {
			t.Fatal(err)
		}
	}
	if _, err := ix.SizesBounded(id(0), 1, 500, true, nil); !errors.Is(err, ErrTooLarge) {
		t.Fatalf("small SizesBounded: got %v, want ErrTooLarge", err)
	}
	got, err := ix.SizesBounded(id(0), 1, 1<<20, true, nil)
	if err != nil {
		t.Fatalf("large SizesBounded: %v", err)
	}
	if len(got.Folders) != 30 {
		t.Fatalf("large SizesBounded: got %d folders, want 30", len(got.Folders))
	}
	for _, row := range got.Folders {
		if row.LowerPath != "" {
			t.Fatalf("wireOnly SizesBounded populated LowerPath=%q", row.LowerPath)
		}
	}
}

func TestWriteToMatchesImage(t *testing.T) {
	ix := New(id(0))
	if _, err := ix.Replace(id(0), 1, []Entry{
		{Name: "sub", ID: id(1), Attributes: aDir, ModTime: 100},
		{Name: "root.txt", Attributes: aFile, Size: 42, ModTime: 200},
	}); err != nil {
		t.Fatal(err)
	}
	if _, err := ix.Replace(id(1), 2, []Entry{
		{Name: "nested.bin", Attributes: aFile, Size: 99, ModTime: 300},
	}); err != nil {
		t.Fatal(err)
	}
	mark := Mark{VolumeSerial: 7, JournalID: 11, Position: 13}
	extra := []byte("descriptors-payload")
	want := ix.Image(mark, extra)

	var buf bytes.Buffer
	if err := ix.WriteTo(&buf, mark, extra); err != nil {
		t.Fatalf("WriteTo: %v", err)
	}
	if !bytes.Equal(buf.Bytes(), want) {
		t.Fatalf("WriteTo differed from Image: got %d bytes, want %d bytes", buf.Len(), len(want))
	}

	path := filepath.Join(t.TempDir(), "index.bin")
	if err := ix.Save(path, mark, extra); err != nil {
		t.Fatalf("Save: %v", err)
	}
	disk, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	if !bytes.Equal(disk, want) {
		t.Fatalf("Save differed from Image: got %d bytes, want %d bytes", len(disk), len(want))
	}
	loaded, gotMark, gotExtra, err := Load(path, 7)
	if err != nil {
		t.Fatalf("Load: %v", err)
	}
	if gotMark != mark || !bytes.Equal(gotExtra, extra) || loaded.Folders() != 2 {
		t.Fatalf("Load mismatch: mark=%+v extra=%q folders=%d", gotMark, gotExtra, loaded.Folders())
	}
}
