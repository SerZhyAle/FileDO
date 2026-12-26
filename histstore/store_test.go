package histstore

import (
	"context"
	"fmt"
	"os"
	"path/filepath"
	"reflect"
	"strings"
	"sync"
	"testing"
	"time"
)

type clock struct {
	mu sync.Mutex
	t  time.Time
}

func (c *clock) now() time.Time { c.mu.Lock(); defer c.mu.Unlock(); return c.t }
func (c *clock) move(d time.Duration) {
	c.mu.Lock()
	defer c.mu.Unlock()
	c.t = c.t.Add(d)
}

func newClock() *clock { return &clock{t: time.Date(2026, 6, 1, 12, 0, 0, 0, time.UTC)} }

func open(t *testing.T, dir string, c *clock, opt Options) *Store {
	t.Helper()
	s, err := Open(dir, c.now, opt)
	if err != nil {
		t.Fatal(err)
	}
	return s
}

func add(t *testing.T, s *Store, c *clock, stream string, pid int) {
	t.Helper()
	l := Line{K: KindStart, T: c.now().UnixMilli(), Process: Process{PID: uint32(pid), Name: "a.exe"}}
	if err := s.Add(stream, l); err != nil {
		t.Fatal(err)
	}
	if err := s.Flush(); err != nil {
		t.Fatal(err)
	}
}

func read(t *testing.T, s *Store, stream string, from, to time.Time) (Result, []uint32) {
	t.Helper()
	var pids []uint32
	res, err := s.Read(context.Background(), stream, from, to, func(l Line) { pids = append(pids, l.PID) })
	if err != nil {
		t.Fatal(err)
	}
	return res, pids
}

func files(t *testing.T, dir, pattern string) []string {
	t.Helper()
	m, err := filepath.Glob(filepath.Join(dir, pattern))
	if err != nil {
		t.Fatal(err)
	}
	return m
}

func TestAllMembersReadBack(t *testing.T) {
	c, dir := newClock(), t.TempDir()
	s := open(t, dir, c, Options{})
	now := c.now().UnixMilli()
	want := []Line{
		{K: KindStart, T: now, Process: Process{1, 2, 3, "p", 4, "n", "c <&>", true, 5, EndedInGap}},
		{K: KindLoad, T: now, Sample: Sample{1.5, 2, 3, 4, 5, []LoadProc{{1, 2, "x", 3, 4, 5}}}},
		{K: KindFolder, T: now, Changes: Changes{`c:\x`, 1, 2, 3, 4, 5, -6}, Span: Span{Vol: "C"}},
	}
	if err := s.Add(Proc, want...); err != nil {
		t.Fatal(err)
	}
	if err := s.Close(); err != nil {
		t.Fatal(err)
	}
	var got []Line
	if _, err := s.Read(context.Background(), Proc, c.now(), c.now(), func(l Line) { got = append(got, l) }); err != nil {
		t.Fatal(err)
	}
	if !reflect.DeepEqual(got, want) {
		t.Fatalf("got %+v", got)
	}
	if s.Add("nothing", Line{}) == nil {
		t.Fatal("unknown stream taken")
	}
}

func TestSegmentsPackedAndPlain(t *testing.T) {
	c, dir := newClock(), t.TempDir()
	s := open(t, dir, c, Options{SegmentBytes: 200})
	start := c.now()
	for i := 1; i <= 8; i++ {
		add(t, s, c, Proc, i)
		c.move(time.Second)
	}
	if len(files(t, dir, "*.gz")) == 0 || len(files(t, dir, "*.jsonl")) != 1 {
		t.Fatal(files(t, dir, "*"))
	}
	res, pids := read(t, s, Proc, start, c.now())
	if len(pids) != 8 || pids[0] != 1 || pids[7] != 8 || res.Damaged != 0 || res.KeptFrom != start.UnixMilli() {
		t.Fatal(pids, res)
	}
}

func TestDayChangePacksAndOutsideSegmentsStayClosed(t *testing.T) {
	c, dir := newClock(), t.TempDir()
	s := open(t, dir, c, Options{})
	first := c.now()
	add(t, s, c, Proc, 1)
	c.move(24 * time.Hour)
	second := c.now()
	add(t, s, c, Proc, 2)
	c.move(24 * time.Hour)
	add(t, s, c, Proc, 3)
	packed := files(t, dir, "*.gz")
	if len(packed) != 2 {
		t.Fatal(files(t, dir, "*"))
	}
	// Were the first segment opened, its damage would be counted.
	stamp, _ := os.Stat(packed[0])
	os.WriteFile(packed[0], []byte("not gzip"), 0o600)
	os.Chtimes(packed[0], time.Time{}, stamp.ModTime())
	res, pids := read(t, s, Proc, second, second.Add(time.Hour))
	if res.Damaged != 0 || !reflect.DeepEqual(pids, []uint32{2}) {
		t.Fatal(pids, res)
	}
	if res, _ := read(t, s, Proc, first, second); res.Damaged != 1 {
		t.Fatal(res)
	}
}

func TestUnfinishedAndDamagedLines(t *testing.T) {
	c, dir := newClock(), t.TempDir()
	s := open(t, dir, c, Options{})
	add(t, s, c, Proc, 1)
	plain := files(t, dir, "*.jsonl")[0]
	f, err := os.OpenFile(plain, os.O_APPEND|os.O_WRONLY, 0)
	if err != nil {
		t.Fatal(err)
	}
	fmt.Fprintf(f, "{broken\n{\"k\":\"start\",\"t\":%d,\"pid\":2}\n{\"k\":\"sta", c.now().UnixMilli())
	f.Close()
	os.Chtimes(plain, time.Time{}, c.now())

	s = open(t, dir, c, Options{})
	add(t, s, c, Proc, 3)
	res, pids := read(t, s, Proc, c.now(), c.now())
	if res.Damaged != 1 || !reflect.DeepEqual(pids, []uint32{1, 2, 3}) {
		t.Fatal(pids, res)
	}
}

func TestStopBetweenPackingAndDeleting(t *testing.T) {
	c, dir := newClock(), t.TempDir()
	s := open(t, dir, c, Options{})
	add(t, s, c, Proc, 1)
	plain := files(t, dir, "*.jsonl")[0]
	data, err := os.ReadFile(plain)
	if err != nil {
		t.Fatal(err)
	}
	c.move(24 * time.Hour)
	s = open(t, dir, c, Options{}) // packs the segment of the day before
	os.WriteFile(plain, data, 0o600)
	os.WriteFile(plain+".gz.tmp", []byte("half"), 0o600)
	if _, pids := read(t, s, Proc, c.now().Add(-48*time.Hour), c.now()); len(pids) != 1 {
		t.Fatal("before the restart", pids)
	}
	s = open(t, dir, c, Options{})
	_, pids := read(t, s, Proc, c.now().Add(-48*time.Hour), c.now())
	if len(pids) != 1 || len(files(t, dir, "*.jsonl")) != 0 || len(files(t, dir, "*.tmp")) != 0 {
		t.Fatal(pids, files(t, dir, "*"))
	}
}

func TestAgeLimit(t *testing.T) {
	c, dir := newClock(), t.TempDir()
	s := open(t, dir, c, Options{})
	start := c.now()
	add(t, s, c, Proc, 1)
	c.move(24 * time.Hour)
	add(t, s, c, Proc, 2)
	c.move(14 * 24 * time.Hour) // 15 days after line 1
	res, pids := read(t, s, Proc, start, c.now())
	if !reflect.DeepEqual(pids, []uint32{2}) || res.From < c.now().Add(-14*24*time.Hour).UnixMilli() {
		t.Fatal(pids, res)
	}
	open(t, dir, c, Options{})
	if got := files(t, dir, "*"); len(got) != 1 {
		t.Fatal(got)
	}
}

func TestSizeLimitTakesOldestOfAnyStream(t *testing.T) {
	c, dir := newClock(), t.TempDir()
	s := open(t, dir, c, Options{SegmentBytes: 1, MaxBytes: 600})
	add(t, s, c, Load, 1)
	c.move(time.Second)
	add(t, s, c, Proc, 2)
	before, _ := read(t, s, Proc, c.now(), c.now())
	for i := 3; i < 20; i++ {
		c.move(time.Second)
		add(t, s, c, Proc, i)
		if i == 3 && len(files(t, dir, "load-*")) != 1 {
			t.Fatal("removed below the limit")
		}
	}
	after, _ := read(t, s, Proc, c.now(), c.now())
	if len(files(t, dir, "load-*")) != 0 || after.KeptFrom <= before.KeptFrom {
		t.Fatal(files(t, dir, "*"), before.KeptFrom, after.KeptFrom)
	}
}

func TestCoverage(t *testing.T) {
	c, dir := newClock(), t.TempDir()
	s := open(t, dir, c, Options{})
	start := c.now()
	work := func(d time.Duration) {
		for end := c.now().Add(d); c.now().Before(end); {
			c.move(10 * time.Second)
			s.Cover(Proc, "")
		}
		if err := s.Flush(); err != nil {
			t.Fatal(err)
		}
	}
	at := func(d time.Duration) int64 { return start.Add(d).UnixMilli() }
	s.Cover(Proc, "")
	work(time.Minute)
	c.move(10 * time.Minute) // silence
	s.Cover(Proc, "")
	work(time.Minute)
	c.move(31 * time.Second)
	s.Cover(Proc, "")
	work(time.Minute)
	lost := c.now()
	c.move(10 * time.Second)
	s.Gap(Proc, "", lost, c.now(), EventsLost)
	work(time.Minute)
	c.move(20 * time.Second) // not yet written

	res, _ := read(t, s, Proc, start, c.now())
	m, sec := time.Minute, time.Second
	want := []Gap{
		{at(m), at(11 * m), NotRunning, ""},
		{at(12 * m), at(12*m + 31*sec), NotRunning, ""},
		{at(13*m + 31*sec), at(13*m + 41*sec), EventsLost, ""},
	}
	if !reflect.DeepEqual(res.Gaps, want) || res.AsOf != at(14*m+41*sec) {
		t.Fatal(res.Gaps, res.AsOf-at(0))
	}
}

func TestPastPeriodEndsInAGap(t *testing.T) {
	c, dir := newClock(), t.TempDir()
	s := open(t, dir, c, Options{})
	start := c.now()
	work := func() {
		s.Cover(Proc, "")
		c.move(10 * time.Second)
		s.Cover(Proc, "")
		if err := s.Flush(); err != nil {
			t.Fatal(err)
		}
	}
	work()
	c.move(24 * time.Hour)
	work()
	res, _ := read(t, s, Proc, start, start.Add(time.Hour))
	want := []Gap{{start.Add(10 * time.Second).UnixMilli(), start.Add(time.Hour).UnixMilli(), NotRunning, ""}}
	if !reflect.DeepEqual(res.Gaps, want) {
		t.Fatal(res.Gaps)
	}
}

func TestPeriodBeforeKeptHistoryIsAGap(t *testing.T) {
	c, dir := newClock(), t.TempDir()
	s := open(t, dir, c, Options{})
	keptFrom := c.now()
	s.Cover(Proc, "")
	s.Cover(Folder, `C:\`)
	c.move(10 * time.Second)
	s.Cover(Proc, "")
	s.Cover(Folder, `C:\`)
	if err := s.Flush(); err != nil {
		t.Fatal(err)
	}

	// Wholly before KeptFrom (within the 14-day cutoff): From/To stay uncollapsed and full period is a gap.
	earlyFrom := keptFrom.Add(-24 * time.Hour)
	earlyTo := earlyFrom.Add(time.Hour)
	res, pids := read(t, s, Proc, earlyFrom, earlyTo)
	if len(pids) != 0 || res.From != earlyFrom.UnixMilli() || res.To != earlyTo.UnixMilli() || res.KeptFrom != keptFrom.UnixMilli() {
		t.Fatalf("proc before kept: pids=%v res=%+v", pids, res)
	}
	wantProcGap := []Gap{{earlyFrom.UnixMilli(), earlyTo.UnixMilli(), NotRunning, ""}}
	if !reflect.DeepEqual(res.Gaps, wantProcGap) {
		t.Fatalf("proc gaps = %+v, want %+v", res.Gaps, wantProcGap)
	}

	fres, _ := read(t, s, Folder, earlyFrom, earlyTo)
	wantFolderGap := []Gap{{earlyFrom.UnixMilli(), earlyTo.UnixMilli(), NotRunning, `C:\`}}
	if fres.From != earlyFrom.UnixMilli() || fres.To != earlyTo.UnixMilli() || !reflect.DeepEqual(fres.Gaps, wantFolderGap) {
		t.Fatalf("folder before kept: res=%+v", fres)
	}

	// Straddling KeptFrom: [from, KeptFrom] is reported as a gap; watched part after KeptFrom is covered.
	straddleFrom := keptFrom.Add(-time.Hour)
	straddleTo := keptFrom.Add(10 * time.Second)
	sres, _ := read(t, s, Proc, straddleFrom, straddleTo)
	wantStraddleGap := []Gap{{straddleFrom.UnixMilli(), keptFrom.UnixMilli(), NotRunning, ""}}
	if sres.From != straddleFrom.UnixMilli() || sres.To != straddleTo.UnixMilli() || !reflect.DeepEqual(sres.Gaps, wantStraddleGap) {
		t.Fatalf("straddling kept: res=%+v", sres)
	}

	// Wholly before the 14-day age cutoff: From/To stay uncollapsed/uninverted and full period is a gap.
	ancientFrom := keptFrom.Add(-20 * 24 * time.Hour)
	ancientTo := ancientFrom.Add(time.Hour)
	ares, apids := read(t, s, Proc, ancientFrom, ancientTo)
	wantAncientGap := []Gap{{ancientFrom.UnixMilli(), ancientTo.UnixMilli(), NotRunning, ""}}
	if len(apids) != 0 || ares.From != ancientFrom.UnixMilli() || ares.To != ancientTo.UnixMilli() || !reflect.DeepEqual(ares.Gaps, wantAncientGap) {
		t.Fatalf("before cutoff: pids=%v res=%+v", apids, ares)
	}
}

func TestHeadBeginsEverySegment(t *testing.T) {
	c, dir := newClock(), t.TempDir()
	s := open(t, dir, c, Options{SegmentBytes: 1, Head: func(string) []Line {
		return []Line{{K: KindLive, T: c.now().UnixMilli(), Process: Process{PID: 9}}}
	}})
	add(t, s, c, Proc, 1)
	c.move(time.Second)
	add(t, s, c, Proc, 2)
	_, pids := read(t, s, Proc, c.now(), c.now())
	if !strings.HasSuffix(fmt.Sprint(pids), "9 2]") {
		t.Fatal(pids)
	}
}

// go test -race needs CGO, which this repository does not have. This test runs
// readers and writers together; the locking itself was checked by reading.
func TestReadWhileAdding(t *testing.T) {
	c, dir := newClock(), t.TempDir()
	s := open(t, dir, c, Options{SegmentBytes: 2000})
	start := c.now()
	const n = 100
	var wg sync.WaitGroup
	wg.Add(1)
	go func() {
		defer wg.Done()
		for i := 1; i <= n; i++ {
			s.Add(Proc, Line{K: KindStart, T: c.now().UnixMilli(), Process: Process{PID: uint32(i)}})
			s.Cover(Proc, "")
			if i%5 == 0 {
				if err := s.Flush(); err != nil {
					t.Error(err)
				}
			}
			c.move(time.Millisecond)
		}
	}()
	for range 20 {
		if res, _ := read(t, s, Proc, start, start.Add(time.Hour)); res.Damaged != 0 {
			t.Error(res)
		}
	}
	wg.Wait()
	if _, pids := read(t, s, Proc, start, c.now()); len(pids) != n {
		t.Fatal(len(pids))
	}
}
