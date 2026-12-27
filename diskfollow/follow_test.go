package diskfollow

import (
	"context"
	"errors"
	"fmt"
	"io/fs"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"filedo/diskindex"
	"filedo/diskvolume"

	"golang.org/x/sys/windows"
)

func must(t *testing.T, err error) {
	t.Helper()
	if err != nil {
		t.Fatal(err)
	}
}

// answer renders everything an index says, in a fixed order. A folder with the
// descriptor "secret" may not be listed.
func answer(t *testing.T, ix *diskindex.Index, table *diskvolume.Table) string {
	t.Helper()
	may := func(desc uint32) bool {
		sd, _ := table.Get(desc)
		return string(sd) != "secret"
	}
	sizes, err := ix.Sizes(ix.Root(), 100, may)
	must(t, err)
	list, err := ix.List(ix.Root(), diskindex.ListQuery{Kind: "all", SortBy: "name"}, may)
	must(t, err)
	var lines []string
	for _, f := range sizes.Folders {
		lines = append(lines, fmt.Sprintf("folder %s %d %d %d", f.Path, f.SizeBytes, f.FileCount, f.FolderCount))
	}
	for _, e := range list.Shown {
		lines = append(lines, fmt.Sprintf("entry %s %v %d", e.Path, e.IsDir, e.SizeBytes))
	}
	for _, p := range list.Unreadable {
		lines = append(lines, "unreadable "+p)
	}
	slices.Sort(lines)
	return fmt.Sprintf("total %+v root %d %d\n%s", sizes.Total, sizes.RootFiles, sizes.RootBytes, strings.Join(lines, "\n"))
}

// walked is the answer of the disk as it is, with the true size of every file.
func walked(t *testing.T, v *fake) string {
	t.Helper()
	table := diskvolume.NewTable(nil)
	ix := diskindex.New(v.root.id)
	queue := []*node{v.root}
	for len(queue) > 0 {
		dir := queue[0]
		queue = queue[1:]
		l := v.listing(dir, table, true)
		_, err := ix.Replace(dir.id, l.Security, l.Entries)
		must(t, err)
		for _, c := range v.children(dir) {
			if c.n.dir {
				queue = append(queue, c.n)
			}
		}
	}
	return answer(t, ix, table)
}

func asked(f *Follower) (got string, err error, ran bool) {
	err = f.Answer(func(s Snapshot) error {
		ran = true
		may := func(desc uint32) bool {
			sd, _ := s.Table.Get(desc)
			return string(sd) != "secret"
		}
		_, err := s.Index.Sizes(s.Index.Root(), 1, may)
		return err
	})
	return got, err, ran
}

func same(t *testing.T, f *Follower, v *fake, step string) {
	t.Helper()
	var got string
	must(t, f.Answer(func(s Snapshot) error {
		got = answer(t, s.Index, s.Table)
		return nil
	}))
	if want := walked(t, v); got != want {
		t.Errorf("%s:\nindex: %s\nwalk:  %s", step, got, want)
	}
}

type tree struct{ a, deep, b, f, g *node }

func sample(v *fake) tree {
	var s tree
	s.a = v.mkdir(v.root, "a")
	s.deep = v.mkdir(s.a, "deep")
	s.b = v.mkdir(v.root, "b")
	s.f = v.create(s.a, "f", 100)
	s.g = v.create(s.deep, "g", 20)
	return s
}

func open(t *testing.T, v *fake, opt Options) *Follower {
	t.Helper()
	opt.Log = t.Logf
	return Open(context.Background(), v, opt)
}

func filled(t *testing.T, v *fake, opt Options) *Follower {
	t.Helper()
	f := open(t, v, opt)
	must(t, f.Poll())
	return f
}

func TestNotReadyBeforeTheFill(t *testing.T) {
	v := newFake()
	f := open(t, v, Options{})
	if _, err, ran := asked(f); !errors.Is(err, ErrNotReady) || ran || f.State() != Filling {
		t.Errorf("err=%v ran=%v state=%v", err, ran, f.State())
	}
}

func TestChanges(t *testing.T) {
	v := newFake()
	s := sample(v)
	f := filled(t, v, Options{})
	same(t, f, v, "fill")

	n := v.create(s.b, "new", 5)
	sub := v.mkdir(s.b, "sub")
	v.create(v.mkdir(sub, "inner"), "x", 7)
	same(t, f, v, "create")
	v.write(n, 0, 5000)
	same(t, f, v, "grow")
	v.move(n, s.b, "renamed")
	same(t, f, v, "rename a file")
	v.move(n, s.deep, "moved")
	same(t, f, v, "move a file")
	v.move(s.deep, s.b, "deep2")
	same(t, f, v, "move a folder")
	v.move(s.a, s.a.names[0].parent, "a2")
	same(t, f, v, "rename a folder")
	v.move(s.b, s.a, "under") // b holds deep2 and sub
	same(t, f, v, "move a tree")
	v.remove(n, 0)
	v.remove(sub, 0)
	same(t, f, v, "delete")
	if v.walks > 4 {
		t.Errorf("%d walks: a change was answered by walking the volume again", v.walks)
	}

	v.link(s.f, s.b, "second")
	same(t, f, v, "hard link")
	v.write(s.f, 1, 900)
	same(t, f, v, "write through the second name")
	v.write(s.f, 0, 40)
	v.create(s.b, "z", 1) // relists a folder that holds a stale size
	same(t, f, v, "write through the first name")

	v.grow(s.g, 1000)
	same(t, f, v, "open file")
	v.grow(s.g, 3000)
	same(t, f, v, "open file grown without a record")
	v.create(s.b.names[0].parent, "other", 1)
	same(t, f, v, "open file after another change")

	v.rights(s.b, "secret")
	same(t, f, v, "rights taken")
	v.rights(s.b, "everyone")
	same(t, f, v, "rights given")
}

func TestChangesDuringTheFill(t *testing.T) {
	v := newFake()
	s := sample(v)
	v.during = func() {
		// The root has been listed, the folders in it not yet.
		v.create(v.root, "late", 3)
		v.write(s.f, 0, 777)
		v.move(s.deep, s.b, "gone over")
		v.create(v.mkdir(v.root, "born"), "c", 4)
	}
	f := filled(t, v, Options{})
	same(t, f, v, "after the fill")
}

func TestFileOpenBeforeTheFill(t *testing.T) {
	for _, trimmed := range []bool{false, true} {
		t.Run(fmt.Sprintf("trimmed=%v", trimmed), func(t *testing.T) {
			v := newFake()
			s := sample(v)
			v.grow(s.g, 1000)
			v.grow(s.g, 2000)
			if trimmed {
				v.trim()
			}
			f := filled(t, v, Options{})
			same(t, f, v, "after the fill")
			v.grow(s.g, 3000)
			same(t, f, v, "grown after the fill")
			v.grow(s.g, 4000)
			same(t, f, v, "grown again")
			v.create(s.deep, "beside", 1) // lists the folder of the open file again
			same(t, f, v, "after another change")
			v.write(s.g, 0, 5000)
			same(t, f, v, "closed")
			if len(f.stale) != 0 {
				t.Errorf("%d files are still read again and again", len(f.stale))
			}
			if v.walks != 1 {
				t.Errorf("%d walks", v.walks)
			}
		})
	}
}

// Only a file with written data can have an old size: one opened for something
// else is not read at every answer.
func TestFilesTouchedBeforeTheFillAreNotKept(t *testing.T) {
	v := newFake()
	s := sample(v)
	v.log(s.f, s.a, diskvolume.ReasonBasicInfoChange)
	v.log(s.f, s.a, diskvolume.ReasonBasicInfoChange|diskvolume.ReasonClose)
	v.log(s.g, s.deep, diskvolume.ReasonDataExtend)
	v.log(s.g, s.deep, diskvolume.ReasonDataExtend|diskvolume.ReasonClose)
	v.log(s.g, s.deep, diskvolume.ReasonBasicInfoChange)
	f := filled(t, v, Options{})
	same(t, f, v, "fill")
	if len(f.stale) != 0 {
		t.Errorf("%d files are kept", len(f.stale))
	}
}

// refusing cannot read one file by ID until it is told to.
type refusing struct {
	*fake
	id diskindex.ID
}

func (v *refusing) File(id diskindex.ID) (diskvolume.FileInfo, error) {
	if id == v.id {
		return diskvolume.FileInfo{}, windows.ERROR_ACCESS_DENIED
	}
	return v.fake.File(id)
}

func TestOpenFileNotReadDuringTheFillIsReadLater(t *testing.T) {
	v := newFake()
	s := sample(v)
	v.grow(s.g, 1000)
	vol := &refusing{v, s.g.id}
	f := Open(context.Background(), vol, Options{Log: t.Logf})
	must(t, f.Poll())
	vol.id = diskindex.ID{}
	same(t, f, v, "once it can be read")
}

func TestGapsWalkAgain(t *testing.T) {
	gaps := map[string]func(v *fake){
		"wrapped":   func(v *fake) { v.journal.First, v.journal.Next, v.records = v.journal.Next+10, v.journal.Next+20, nil },
		"recreated": func(v *fake) { v.journal.ID, v.records = 2, nil },
		"beyond":    func(v *fake) { v.journal.Next, v.records = v.journal.First, nil },
		"deleted": func(v *fake) {
			v.broken, v.records = diskvolume.ErrNoJournal, nil
		},
	}
	for label, gap := range gaps {
		t.Run(label, func(t *testing.T) {
			v := newFake()
			s := sample(v)
			f := filled(t, v, Options{})
			same(t, f, v, "fill")
			walks := v.walks
			s.f.size, s.f.names[0].size = 12345, 12345 // no record tells it
			gap(v)
			if _, err, ran := asked(f); !errors.Is(err, ErrNotReady) || ran {
				t.Fatalf("answered from the old index: err=%v", err)
			}
			if v.broken != nil {
				if err := f.Poll(); err == nil || f.State() != Failed {
					t.Fatalf("without a journal: err=%v state=%v", err, f.State())
				}
				v.broken, v.journal.ID = nil, 3
			}
			must(t, f.Poll())
			if v.walks == walks {
				t.Error("no new walk")
			}
			same(t, f, v, "after the new walk")
		})
	}
}

func TestSavedIndexContinues(t *testing.T) {
	v := newFake()
	s := sample(v)
	v.link(s.f, s.b, "second")
	path := filepath.Join(t.TempDir(), "index")
	f := filled(t, v, Options{Path: path})
	v.write(s.f, 1, 900) // the listing of a keeps the old size
	v.rights(s.deep, "secret")
	same(t, f, v, "before the save")
	must(t, f.Save())

	v.create(s.a, "while stopped", 11)
	walks := v.walks
	again := open(t, v, Options{Path: path})
	if again.State() != Behind {
		t.Errorf("state %v", again.State())
	}
	same(t, again, v, "after the restart")
	if v.walks != walks {
		t.Error("the saved index was walked again")
	}

	// A saved position that the journal no longer holds.
	v.journal.ID = 9
	v.records = nil
	stale := open(t, v, Options{Path: path})
	if _, err, ran := asked(stale); !errors.Is(err, ErrNotReady) || ran {
		t.Errorf("answered from a saved index of another journal: %v", err)
	}
	must(t, stale.Poll())
	same(t, stale, v, "walked again")
}

func TestSelfCheckFindsAPlantedDifference(t *testing.T) {
	v := newFake()
	s := sample(v)
	f := filled(t, v, Options{})
	for range 50 {
		must(t, f.SelfCheck())
	}
	if f.State() != Ready {
		t.Fatalf("a true index was walked again: %v", f.State())
	}
	s.g.size, s.g.names[0].size = 4444, 4444 // no record tells it
	for range 500 {
		must(t, f.SelfCheck())
		if f.State() != Ready {
			break
		}
	}
	if f.State() != Filling {
		t.Fatalf("not found: %v", f.State())
	}
	must(t, f.Poll())
	same(t, f, v, "after the new walk")
}

func TestSlowJournalIsBehind(t *testing.T) {
	v := newFake()
	sample(v)
	f := filled(t, v, Options{Lag: 20 * time.Millisecond})
	v.create(v.root, "new", 1) // something to read
	v.slow = 200 * time.Millisecond
	if _, err, ran := asked(f); !errors.Is(err, ErrBehind) || ran || f.State() != Behind {
		t.Errorf("err=%v ran=%v state=%v", err, ran, f.State())
	}
	must(t, f.Poll()) // waits for the abandoned read, then reads again
	v.slow = 0
	same(t, f, v, "caught up")
}

// A folder that no walk can reach costs one walk, not one per record.
func TestUnreachableFolderIsWalkedOnce(t *testing.T) {
	v := newFake()
	s := sample(v)
	f := filled(t, v, Options{})
	hidden := v.newNode(true)
	hidden.names = []*name{{parent: hidden, name: "hidden"}}
	lost := v.newNode(true)
	lost.names = []*name{{parent: s.a, name: "lost"}}
	// Its own record names s.a, whose listing does not show it.
	delete(v.nodes, lost.id)
	orphan := v.newNode(true)
	orphan.names = []*name{{parent: lost, name: "orphan"}}
	v.nodes[lost.id] = lost
	lost.names[0].parent = hidden
	hidden.names[0].parent = s.a
	v.log(orphan, lost, diskvolume.ReasonFileCreate)
	walks := v.walks
	for range 3 {
		if err := f.Poll(); err != nil {
			t.Fatal(err)
		}
		v.log(orphan, lost, diskvolume.ReasonClose)
	}
	if v.walks > walks+3 {
		t.Errorf("%d new walks", v.walks-walks)
	}
	if f.State() != Ready {
		t.Errorf("state %v", f.State())
	}
}

// A file that was open before the fill, in a folder no walk can reach, costs no
// new walk when it grows.
func TestOpenFileInAnUnreachableFolder(t *testing.T) {
	v := newFake()
	s := sample(v)
	hidden := v.newNode(true)
	hidden.names = []*name{{parent: s.a, name: "hidden"}}
	held := v.create(hidden, "held", 1)
	v.grow(held, 10)
	delete(v.nodes, hidden.id) // no listing shows it
	vol := &unlisted{v, hidden}
	f := Open(context.Background(), vol, Options{Log: t.Logf})
	must(t, f.Poll())
	for size := int64(100); size < 400; size += 100 {
		v.grow(held, size)
		must(t, f.Poll())
	}
	if v.walks != 1 || f.State() != Ready {
		t.Errorf("%d walks, state %v", v.walks, f.State())
	}
}

// unlisted answers for a folder that no listing shows.
type unlisted struct {
	*fake
	folder *node
}

func (v *unlisted) File(id diskindex.ID) (diskvolume.FileInfo, error) {
	if id == v.folder.id {
		return diskvolume.FileInfo{Links: 1, Parents: []diskindex.ID{v.folder.names[0].parent.id}}, nil
	}
	return v.fake.File(id)
}

// onFolder is a real folder; what cannot be asked elsewhere on the volume is
// left alone, as it is not below the folder.
type onFolder struct{ *Disk }

func (d onFolder) File(id diskindex.ID) (diskvolume.FileInfo, error) {
	f, err := d.Disk.File(id)
	if err != nil {
		err = errors.Join(ErrGone, err)
	}
	return f, err
}

func TestRealFolderEqualsAWalk(t *testing.T) {
	dir := t.TempDir()
	root := filepath.VolumeName(dir) + `\`
	disk := onFolder{&Disk{Root: root, Number: 1, Folder: dir, Workers: 4}}
	if _, err := disk.Journal(); errors.Is(err, diskvolume.ErrNoJournal) || errors.Is(err, windows.ERROR_INVALID_FUNCTION) {
		t.Skipf("no change journal: %v", err)
	}
	at := func(p string) string { return filepath.Join(dir, p) }
	write := func(p string, size int) { must(t, os.WriteFile(at(p), make([]byte, size), 0o644)) }
	must(t, os.MkdirAll(at(`a\deep`), 0o755))
	must(t, os.Mkdir(at("b"), 0o755))
	write(`a\f`, 10)
	write(`a\deep\g`, 20)
	early, err := os.Create(at("early")) // open before the fill
	must(t, err)
	defer early.Close()
	_, err = early.Write(make([]byte, 100))
	must(t, err)

	f := Open(context.Background(), disk, Options{Log: t.Logf})
	if err := f.Poll(); err != nil {
		t.Skipf("the journal cannot be read here: %v", err)
	}

	write(`b\new`, 500)
	must(t, os.MkdirAll(at(`b\tree\leaf`), 0o755))
	write(`b\tree\leaf\h`, 30)
	write(`a\f`, 4000)
	must(t, os.Rename(at(`a\deep`), at(`b\deep`)))
	must(t, os.Rename(at(`b\new`), at(`a\renamed`)))
	must(t, os.Remove(at(`b\deep\g`)))
	must(t, os.Link(at(`a\f`), at(`b\second`)))
	must(t, os.WriteFile(at(`b\second`), make([]byte, 6000), 0o644))
	held, err := os.Create(at("held"))
	must(t, err)
	defer held.Close()
	for range 3 {
		_, err := held.Write(make([]byte, 100))
		must(t, err)
	}

	compare := func(step string) {
		t.Helper()
		var want, got []string
		must(t, filepath.WalkDir(dir, func(path string, e fs.DirEntry, err error) error {
			if err != nil || path == dir {
				return err
			}
			rel := filepath.ToSlash(strings.TrimPrefix(path, dir+`\`))
			size := int64(0)
			if !e.IsDir() {
				info, err := os.Lstat(path)
				if err != nil {
					return err
				}
				size = info.Size()
			}
			want = append(want, fmt.Sprintf("%s %v %d", rel, e.IsDir(), size))
			return nil
		}))
		must(t, f.Answer(func(s Snapshot) error {
			list, err := s.Index.List(s.Index.Root(), diskindex.ListQuery{Kind: "all", SortBy: "name"}, nil)
			if err != nil {
				return err
			}
			for _, e := range list.Shown {
				got = append(got, fmt.Sprintf("%s %v %d", e.Path, e.IsDir, e.SizeBytes))
			}
			return nil
		}))
		slices.Sort(want)
		slices.Sort(got)
		if !slices.Equal(got, want) {
			t.Errorf("%s:\nindex: %q\nwalk:  %q", step, got, want)
		}
	}
	compare("after the burst")
	for _, open := range []*os.File{held, early} {
		_, err = open.Write(make([]byte, 100))
		must(t, err)
	}
	compare("the open file grown")
	must(t, held.Close())
	must(t, early.Close())
	compare("closed")

	// The name that a file was written through is taken away.
	write(`a\two`, 10)
	must(t, os.Link(at(`a\two`), at(`b\two`)))
	compare("a second name")
	write(`a\two`, 7000)
	must(t, os.Remove(at(`a\two`)))
	compare("written and one name removed")
	write(`a\one`, 10)
	must(t, os.Link(at(`a\one`), at(`b\one`)))
	write(`a\one`, 8000)
	must(t, os.Remove(at(`a\one`)))
	write(`b\one`, 9000)
	must(t, os.Rename(at(`b\one`), at(`a\deeper`)))
	compare("all of it at once")
}

// stopping is a volume whose reads end the context after a few files.
type stopping struct {
	*fake
	left atomic.Int64
	stop context.CancelFunc
}

func (v *stopping) File(id diskindex.ID) (diskvolume.FileInfo, error) {
	if v.left.Add(-1) == 0 {
		v.stop()
	}
	return v.fake.File(id)
}

func TestReadFiles(t *testing.T) {
	v := newFake()
	var ids []diskindex.ID
	for i := range 500 {
		ids = append(ids, v.create(v.root, fmt.Sprint(i), int64(i)).id)
	}
	for _, left := range []int64{0, 100} { // 0 never stops
		ctx, stop := context.WithCancel(context.Background())
		vol := &stopping{fake: v, stop: stop}
		vol.left.Store(left)
		f := &Follower{vol: vol}
		got := f.readFiles(ctx, ids, nil)
		stop()
		if whole := len(got) == len(ids); whole != (left == 0) || len(got) < int(left) {
			t.Errorf("stop after %d: %d of %d files", left, len(got), len(ids))
		}
		for id, r := range got {
			if want, _ := v.File(id); r.err != nil || r.info.Size != want.Size {
				t.Fatalf("file %x: %d (%v), want %d", id, r.info.Size, r.err, want.Size)
			}
		}
	}
}

type counting struct {
	*fake
	calls atomic.Int64
}

func (v *counting) File(id diskindex.ID) (diskvolume.FileInfo, error) {
	v.calls.Add(1)
	return v.fake.File(id)
}

func TestPollSkipsUnchangedOpenAndRedundantFiles(t *testing.T) {
	v := &counting{fake: newFake()}
	s := sample(v.fake)
	v.grow(s.g, 1000)
	f := Open(context.Background(), v, Options{Log: t.Logf})
	must(t, f.Poll())

	// Repeated background polls must not re-read an unchanged open file.
	v.calls.Store(0)
	must(t, f.Poll())
	must(t, f.Poll())
	if got := v.calls.Load(); got != 0 {
		t.Errorf("background Poll called File %d times for unchanged open file, want 0", got)
	}

	// Answer must refresh open files and report the exact size.
	v.grow(s.g, 2500)
	same(t, f, v.fake, "answer refreshes open file")
	if got := v.calls.Load(); got == 0 {
		t.Error("Answer did not call File for open file")
	}

	// Created-and-deleted and metadata-only files do not need File calls.
	v.calls.Store(0)
	temp := v.create(s.a, "tmp", 12)
	v.log(temp, s.a, diskvolume.ReasonDataExtend)
	v.remove(temp, 0)
	v.log(s.f, s.a, diskvolume.ReasonBasicInfoChange|diskvolume.ReasonClose)
	v.log(s.f, s.a, diskvolume.ReasonSecurityChange|diskvolume.ReasonClose)
	must(t, f.Poll())
	if got := v.calls.Load(); got != 0 {
		t.Errorf("Poll called File %d times for transient/metadata-only files, want 0", got)
	}

	// Data writes and hard links still call File and keep exact sizes and parents.
	v.calls.Store(0)
	v.link(s.f, s.b, "second")
	v.write(s.f, 1, 777)
	must(t, f.Poll())
	if got := v.calls.Load(); got == 0 {
		t.Error("Poll did not call File for hard-linked write")
	}
	same(t, f, v.fake, "after hard-linked write")
}

func TestAnswerAndPollDuringSave(t *testing.T) {
	v := newFake()
	s := sample(v)
	path := filepath.Join(t.TempDir(), "index")
	f := filled(t, v, Options{Path: path})
	entered, release := make(chan struct{}), make(chan struct{})
	var once sync.Once
	writeErr := errors.New("disk full")
	f.saveWrite = func(p string, img []byte) error {
		once.Do(func() { close(entered) })
		<-release
		return writeErr
	}

	saveDone := make(chan error, 1)
	go func() { saveDone <- f.Save() }()
	select {
	case <-entered:
	case <-time.After(2 * time.Second):
		t.Fatal("Save did not reach disk write")
	}

	// While Save writes to disk, both Answer and Poll (write lock) proceed.
	done := make(chan error, 1)
	go func() {
		done <- f.Answer(func(Snapshot) error { return nil })
	}()
	select {
	case err := <-done:
		must(t, err)
	case <-time.After(200 * time.Millisecond):
		t.Fatal("Answer blocked while Save wrote to disk")
	}

	v.mu.Lock()
	v.create(s.b, "during-save", 9)
	v.mu.Unlock()
	go func() { done <- f.Poll() }()
	select {
	case err := <-done:
		must(t, err)
	case <-time.After(200 * time.Millisecond):
		t.Fatal("Poll blocked while Save wrote to disk")
	}

	close(release)
	if err := <-saveDone; !errors.Is(err, writeErr) {
		t.Fatalf("Save err=%v, want %v", err, writeErr)
	}
	f.mu.Lock()
	changed := f.changed
	f.mu.Unlock()
	if !changed {
		t.Fatal("failed Save did not restore changed=true")
	}

	f.saveWrite = nil
	must(t, f.Save())
	again := open(t, v, Options{Path: path})
	same(t, again, v, "reloaded after save")
}

type blockingListVol struct {
	*fake
	block   atomic.Bool
	entered chan struct{}
	release chan struct{}
}

func (v *blockingListVol) List(dir diskindex.ID, table *diskvolume.Table) (diskvolume.Listing, error) {
	if v.block.CompareAndSwap(true, false) {
		close(v.entered)
		<-v.release
	}
	v.fake.mu.Lock()
	defer v.fake.mu.Unlock()
	return v.fake.List(dir, table)
}

func (v *blockingListVol) Walk(ctx context.Context, start []diskindex.ID, table *diskvolume.Table, visit diskvolume.Visit) error {
	v.fake.mu.Lock()
	defer v.fake.mu.Unlock()
	return v.fake.Walk(ctx, start, table, visit)
}

func (v *blockingListVol) File(id diskindex.ID) (diskvolume.FileInfo, error) {
	v.fake.mu.Lock()
	defer v.fake.mu.Unlock()
	return v.fake.File(id)
}

func TestAnswerAndPollDuringSelfCheck(t *testing.T) {
	base := newFake()
	s := sample(base)
	vol := &blockingListVol{
		fake:    base,
		entered: make(chan struct{}),
		release: make(chan struct{}),
	}
	f := Open(context.Background(), vol, Options{Log: t.Logf})
	must(t, f.Poll())
	walks := base.walks

	vol.block.Store(true)

	checkDone := make(chan error, 1)
	go func() { checkDone <- f.SelfCheck() }()
	select {
	case <-vol.entered:
	case <-time.After(2 * time.Second):
		t.Fatal("SelfCheck did not call List")
	}

	// While SelfCheck lists from disk, both Answer and Poll proceed.
	done := make(chan error, 1)
	go func() { done <- f.Answer(func(Snapshot) error { return nil }) }()
	select {
	case err := <-done:
		must(t, err)
	case <-time.After(200 * time.Millisecond):
		t.Fatal("Answer blocked while SelfCheck listed from disk")
	}

	base.mu.Lock()
	base.create(s.a, "during-check", 13)
	base.create(s.deep, "during-check-deep", 17)
	base.create(s.b, "during-check-b", 19)
	base.create(base.root, "during-check-root", 23)
	base.mu.Unlock()
	go func() { done <- f.Poll() }()
	select {
	case err := <-done:
		must(t, err)
	case <-time.After(200 * time.Millisecond):
		t.Fatal("Poll blocked while SelfCheck listed from disk")
	}

	close(vol.release)
	must(t, <-checkDone)
	if f.State() != Ready {
		t.Fatalf("SelfCheck triggered state=%v instead of discarding", f.State())
	}
	if base.walks != walks {
		t.Fatalf("SelfCheck walked again: got %d walks, want %d", base.walks, walks)
	}
	if !f.Stats().CheckedAt.IsZero() {
		t.Fatal("discarded SelfCheck updated CheckedAt")
	}
}

func TestSelfCheckComparesDescriptorBytesAndFindsRightsDrift(t *testing.T) {
	v := newFake()
	s := sample(v)
	v.rights(s.a, "alpha")
	v.rights(s.b, "beta")
	f := filled(t, v, Options{})
	walks := v.walks

	// Checking b directly puts "beta" at number 1 in the local table while the
	// shared table assigns it a higher number.
	f.mu.Lock()
	checked, err := f.check(s.b.id)
	f.mu.Unlock()
	must(t, err)
	if !checked {
		t.Fatal("clean check was unexpectedly discarded")
	}
	if f.State() != Ready || v.walks != walks {
		t.Fatalf("descriptor numbering mismatch caused state=%v walks=%d (want Ready, %d)", f.State(), v.walks, walks)
	}

	// An unrecorded rights change must still be detected by byte comparison.
	s.b.sd = "secret"
	f.mu.Lock()
	checked, err = f.check(s.b.id)
	f.mu.Unlock()
	must(t, err)
	if !checked || f.State() != Filling {
		t.Fatalf("rights drift not detected: checked=%v state=%v", checked, f.State())
	}
	must(t, f.Poll())
	same(t, f, v, "after rights drift walk")
}
