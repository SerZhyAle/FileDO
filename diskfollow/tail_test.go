package diskfollow

import (
	"context"
	"fmt"
	"maps"
	"math/rand/v2"
	"slices"
	"strings"
	"testing"
	"time"

	"filedo/diskindex"
	"filedo/histstore"
)

// path is where the first name of a folder is, "" for the root.
func (v *fake) path(n *node) string {
	if n == v.root {
		return ""
	}
	return strings.TrimPrefix(v.path(n.names[0].parent)+"/"+n.names[0].name, "/")
}

func (v *fake) under(n, top *node) bool {
	for ; n != v.root; n = n.names[0].parent {
		if n == top {
			return true
		}
	}
	return top == v.root
}

// shown is what the disk holds in dir, as a listing down to depth reports it.
func (v *fake) shown(dir *node, rel string, level, depth int) []string {
	var out []string
	for _, c := range v.children(dir) {
		p := strings.TrimPrefix(rel+"/"+c.n.names[c.at].name, "/")
		out = append(out, fmt.Sprintf("%s %v %d", p, c.n.dir, c.n.size))
		if c.n.dir && (depth == 0 || level < depth) {
			out = append(out, v.shown(c.n, p, level+1, depth)...)
		}
	}
	slices.Sort(out)
	return out
}

func listed(f *Follower, folder string, depth int) (out []string, err error) {
	err = f.AnswerIn(Scope{Folder: folder, Depth: depth}, func(s Snapshot) error {
		dir, err := s.Index.Resolve(folder)
		if err != nil {
			return err
		}
		list, err := s.Index.List(dir, diskindex.ListQuery{Kind: "all", SortBy: "name", MaxDepth: depth}, nil)
		if err != nil {
			return err
		}
		for _, e := range list.Shown {
			out = append(out, fmt.Sprintf("%s %v %d", e.Path, e.IsDir, e.SizeBytes))
		}
		return nil
	})
	slices.Sort(out)
	return out, err
}

func added(s *Sums) map[string]histstore.Changes {
	out := map[string]histstore.Changes{}
	for _, l := range s.Take() {
		c := out[l.Path]
		c.Created += l.Created
		c.Deleted += l.Deleted
		c.Changed += l.Changed
		c.MovedIn += l.MovedIn
		c.MovedOut += l.MovedOut
		c.Bytes += l.Bytes
		if c != (histstore.Changes{}) {
			out[l.Path] = c
		}
	}
	return out
}

func summed(m map[string]histstore.Changes) map[string]histstore.Changes {
	var sum histstore.Changes
	for _, c := range m {
		sum.Created += c.Created
		sum.Deleted += c.Deleted
		sum.Changed += c.Changed
		sum.MovedIn += c.MovedIn
		sum.MovedOut += c.MovedOut
		sum.Bytes += c.Bytes
	}
	return map[string]histstore.Changes{"": sum}
}

// Whatever happens on the disk, a question about one folder gets what is there
// now, the whole index is right after the next poll, and the history is that of a
// follower nobody asked.
func TestQuestionsAheadOfTheJournal(t *testing.T) {
	defer func(n int) { pollRecords = n }(pollRecords)
	for seed := range uint64(300) {
		r := rand.New(rand.NewPCG(seed, 7))
		pollRecords = 1 + r.IntN(12)
		v := newFake()
		v.now = minute
		dirs := []*node{v.root}
		var files []*node
		serial := 0
		label := func() string { serial++; return fmt.Sprint("n", serial) }
		live := func(list []*node) *node {
			for range 50 {
				if n := list[r.IntN(len(list))]; n == v.root || v.nodes[n.id] == n {
					return n
				}
			}
			return nil
		}
		moved := false
		change := func() {
			parent := live(dirs)
			if parent == nil {
				return
			}
			var file *node
			if len(files) > 0 {
				file = live(files)
			}
			switch k := r.IntN(20); {
			case k < 5:
				dirs = append(dirs, v.mkdir(parent, label()))
			case k < 10 || file == nil:
				files = append(files, v.create(parent, label(), int64(r.IntN(100))))
			case k < 13:
				if !file.open { // a write closes it
					v.write(file, 0, int64(r.IntN(1000)))
				}
			case k < 14:
				v.grow(file, file.size+10)
			case k < 16:
				if !file.open {
					v.move(file, parent, label())
				}
			case k < 17:
				v.remove(file, 0)
			case k < 18:
				if parent != v.root {
					v.remove(parent, 0)
				}
			default:
				if to := live(dirs); parent != v.root && to != nil && !v.under(to, parent) {
					v.move(parent, to, label())
					moved = true
				}
			}
		}
		for range 30 {
			change()
		}
		again := func(who string) func(time.Time, time.Time, string) {
			return func(_, _ time.Time, reason string) {
				if reason != histstore.Filling {
					t.Errorf("seed %d: %s walked the volume again", seed, who)
				}
			}
		}
		asked, quiet := NewSums(`X:\`), NewSums(`X:\`)
		f := Open(context.Background(), v, Options{Changes: asked.Add, Lag: time.Minute, Log: t.Logf, Lost: again("asked")})
		g := Open(context.Background(), v, Options{Changes: quiet.Add, Lag: time.Minute, Log: t.Logf, Lost: again("not asked")})
		must(t, f.Poll())
		must(t, g.Poll())
		asked.Take()
		quiet.Take()
		moved = false
		all := func() (sum int64) {
			for _, n := range v.nodes {
				if !n.dir {
					sum += n.size
				}
			}
			return sum
		}
		start := all()
		for step := range 12 {
			for range 1 + r.IntN(4) {
				for range r.IntN(8) {
					change()
				}
				dir, depth := live(dirs), r.IntN(3)
				if dir == nil {
					continue
				}
				got, err := listed(f, v.path(dir), depth)
				if want := v.shown(dir, "", 1, depth); err != nil || !slices.Equal(got, want) {
					t.Errorf("seed %d step %d, %q down to %d: %v\n got %q\nwant %q", seed, step, v.path(dir), depth, err, got, want)
				}
			}
			must(t, f.Poll())
			must(t, g.Poll())
		}
		same(t, f, v, fmt.Sprint("seed ", seed))
		same(t, g, v, fmt.Sprint("seed ", seed, " not asked"))
		a, b := added(asked), added(quiet)
		if moved {
			// What a folder gained in the second of its move goes to either path.
			a, b = summed(a), summed(b)
		}
		if !maps.Equal(a, b) {
			t.Errorf("seed %d, moved %v: history %+v\nnot asked %+v\non the disk %d", seed, moved, a, b, all()-start)
		}
	}
}
