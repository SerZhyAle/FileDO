package diskfollow

import (
	"context"
	"fmt"
	"strings"
	"testing"
	"time"

	"filedo/diskvolume"
	"filedo/histstore"
)

var minute = time.Date(2026, 12, 23, 12, 0, 0, 0, time.UTC)

type watched struct {
	v    *fake
	f    *Follower
	sums *Sums
	lost []string
}

func watch(t *testing.T) *watched {
	t.Helper()
	w := &watched{v: newFake(), sums: NewSums(`X:\`)}
	w.v.now = minute
	w.f = Open(context.Background(), w.v, Options{Changes: w.sums.Add,
		Lost: func(from, to time.Time, reason string) {
			if from.IsZero() || to.Before(from) {
				t.Errorf("lost %v .. %v", from, to)
			}
			w.lost = append(w.lost, reason)
		}})
	return w
}

func (w *watched) poll(t *testing.T) { t.Helper(); must(t, w.f.Poll()) }

// told renders the lines collected since the last call, one "path created
// deleted changed movedIn movedOut bytes" per folder.
func (w *watched) told() string {
	var out []string
	for _, l := range w.sums.Take() {
		out = append(out, fmt.Sprintf("%s %d %d %d %d %d %d", l.Path,
			l.Created, l.Deleted, l.Changed, l.MovedIn, l.MovedOut, l.Bytes))
	}
	return strings.Join(out, "; ")
}

func (w *watched) want(t *testing.T, step, want string) {
	t.Helper()
	w.poll(t)
	if got := w.told(); got != want {
		t.Errorf("%s:\n got %q\nwant %q", step, got, want)
	}
}

func TestManyFiles(t *testing.T) {
	w := watch(t)
	a := w.v.mkdir(w.v.root, "a")
	w.poll(t)
	var files []*node
	for i := range 100 {
		files = append(files, w.v.create(a, fmt.Sprint(i), 10))
	}
	w.want(t, "created", `X:\a 100 0 0 0 0 1000`)
	for _, n := range files {
		w.v.remove(n, 0)
	}
	w.want(t, "deleted", `X:\a 0 100 0 0 0 -1000`)

	// A new folder with files, then the whole of it gone.
	b := w.v.mkdir(w.v.root, "b")
	w.v.create(b, "f", 7)
	w.want(t, "new folder", `X:\ 1 0 0 0 0 0; X:\b 1 0 0 0 0 7`)
	w.v.remove(b, 0)
	w.want(t, "removed folder", `X:\ 0 1 0 0 0 0; X:\b 0 1 0 0 0 -7`)
}

func TestOncePerOpen(t *testing.T) {
	w := watch(t)
	w.poll(t)
	f := w.v.create(w.v.root, "f", 10)
	w.v.write(f, 0, 30)
	w.want(t, "written and written again", `X:\ 1 0 1 0 0 30`)

	record := func(reason uint32) { w.v.log(f, w.v.root, reason) }
	f.size, f.names[0].size = 40, 40
	record(diskvolume.ReasonDataExtend)
	w.want(t, "open", `X:\ 0 0 1 0 0 10`)
	record(diskvolume.ReasonDataExtend | diskvolume.ReasonDataOverwrite)
	w.want(t, "still open", "")
	record(diskvolume.ReasonDataExtend | diskvolume.ReasonClose)
	w.want(t, "closed", "")
	record(diskvolume.ReasonDataOverwrite | diskvolume.ReasonClose)
	w.want(t, "opened again", `X:\ 0 0 1 0 0 0`)

	g := w.v.create(w.v.root, "g", 5)
	w.v.remove(g, 0)
	w.want(t, "came and went", `X:\ 1 1 0 0 0 0`)
}

func TestMoves(t *testing.T) {
	w := watch(t)
	a, b := w.v.mkdir(w.v.root, "a"), w.v.mkdir(w.v.root, "b")
	f := w.v.create(a, "f", 100)
	deep := w.v.mkdir(a, "deep")
	w.v.create(deep, "g", 20)
	w.poll(t)
	w.told()

	w.v.move(f, a, "f2")
	w.want(t, "rename", `X:\a 0 0 0 1 1 0`)
	w.v.move(f, b, "f2")
	w.want(t, "move", `X:\a 0 0 0 0 1 -100; X:\b 0 0 0 1 0 100`)
	w.v.move(deep, b, "deep")
	w.want(t, "moved folder", `X:\a 0 0 0 0 1 0; X:\b 0 0 0 1 0 0`)

	// A folder that came and went goes to its nearest known parent.
	c := w.v.mkdir(b, "c")
	d := w.v.mkdir(c, "d")
	w.v.create(d, "f", 9)
	w.v.remove(c, 0)
	w.want(t, "came and went", `X:\b 3 3 0 0 0 0`)
}

func TestNewWalkIsLostTime(t *testing.T) {
	w := watch(t)
	w.v.create(w.v.root, "old", 1)
	w.poll(t)
	w.v.create(w.v.root, "unseen", 50)
	w.v.journal.ID, w.v.records = 2, nil
	w.v.during = func() { w.v.create(w.v.root, "during", 3) }
	w.poll(t)
	if got := w.told(); got != `X:\ 1 0 0 0 0 0` {
		t.Errorf("told %q", got)
	}
	if got, want := strings.Join(w.lost, " "), histstore.Filling+" "+histstore.JournalLost; got != want {
		t.Errorf("lost %q, want %q", got, want)
	}
}

func TestSumsPerMinuteAndLeftOut(t *testing.T) {
	s := NewSums(`C:\`, `C:\ProgramData\FileDO`)
	for _, c := range []FolderChange{
		{Path: "a", Time: minute, Created: 1, Bytes: 5},
		{Path: "a", Time: minute, Created: 2, Bytes: -1},
		{Path: "a", Time: minute.Add(time.Minute), Deleted: 1},
		{Path: "programdata/filedo", Time: minute, Created: 1},
		{Path: "ProgramData/FileDO/history", Time: minute, Changed: 1},
		{Path: "ProgramData/FileDOx", Time: minute, Changed: 1},
	} {
		s.Add(c)
	}
	var got []string
	for _, l := range s.Take() {
		got = append(got, fmt.Sprintf("%s %d %s %d %d %d %d", l.K, (l.T-minute.UnixMilli())/1000, l.Path,
			l.Created, l.Deleted, l.Changed, l.Bytes))
	}
	want := `folder 0 C:\ProgramData\FileDOx 0 0 1 0|folder 0 C:\a 3 0 0 4|folder 60 C:\a 0 1 0 0`
	if strings.Join(got, "|") != want {
		t.Errorf("lines %q", got)
	}
	if len(s.Take()) != 0 {
		t.Error("taken twice")
	}
}

func TestOpenFileGrowsWithoutARecord(t *testing.T) {
	w := watch(t)
	f := w.v.create(w.v.root, "log", 1)
	w.poll(t)
	w.told()
	w.v.grow(f, 4)
	w.want(t, "first write", `X:\ 0 0 1 0 0 3`)
	w.v.grow(f, 10)
	w.poll(t)
	// Background Poll does not re-read unchanged open files.
	if got := w.told(); got != "" {
		t.Errorf("poll read open file: %q", got)
	}
	must(t, w.f.Answer(func(Snapshot) error { return nil }))
	// No record, so the minute is that of the answer that refreshed it.
	if got := w.told(); got != `X:\ 0 0 0 0 0 6` {
		t.Errorf("grown: %q", got)
	}
}

func TestOpenedDoesNotRetainUncounted(t *testing.T) {
	w := watch(t)
	f := w.v.create(w.v.root, "note.txt", 1)
	w.poll(t)
	w.v.log(f, w.v.root, diskvolume.ReasonBasicInfoChange)
	w.v.log(f, w.v.root, diskvolume.ReasonSecurityChange)
	w.poll(t)
	if len(w.f.opened) != 0 {
		t.Fatalf("opened retained %d uncounted entries: %+v", len(w.f.opened), w.f.opened)
	}
}
