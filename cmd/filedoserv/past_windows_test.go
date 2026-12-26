//go:build windows

package main

import (
	"context"
	"errors"
	"fmt"
	"path/filepath"
	"reflect"
	"strings"
	"testing"
	"time"

	"filedo/diskfollow"
	"filedo/diskindex"
	"filedo/histstore"
	"filedo/servwire"
)

func openTestStore(t *testing.T, now func() time.Time, opt histstore.Options) *histstore.Store {
	t.Helper()
	s, err := histstore.Open(filepath.Join(t.TempDir(), "history"), now, opt)
	if err != nil {
		t.Fatal(err)
	}
	return s
}

func coverRange(t *testing.T, s *histstore.Store, clock *time.Time, stream, vol string, from, to time.Time) {
	t.Helper()
	for cur := from; !cur.After(to); cur = cur.Add(10 * time.Second) {
		*clock = cur
		s.Cover(stream, vol)
	}
}

func allowAll(_ context.Context, paths []string) ([]bool, error) {
	out := make([]bool, len(paths))
	for i := range out {
		out[i] = true
	}
	return out, nil
}

func TestPastProcessTenSecondsAskedADayLater(t *testing.T) {
	base := time.Date(2026, 12, 22, 10, 0, 0, 0, time.UTC)
	clock := base
	s := openTestStore(t, func() time.Time { return clock }, histstore.Options{})

	parentStart := base.Add(-time.Hour).UnixMilli()
	procStart := base.Add(time.Minute)
	procEnd := procStart.Add(10 * time.Second)

	coverRange(t, s, &clock, histstore.Proc, "", base, base.Add(3*time.Minute))
	if err := s.Add(histstore.Proc,
		histstore.Line{K: histstore.KindStart, T: procStart.UnixMilli(), Process: histstore.Process{
			PID: 200, Start: procStart.UnixMilli(), PPID: 100, PName: "parent.exe", PStart: parentStart,
			Name: "short.exe", Cmd: "short.exe --arg",
		}},
		histstore.Line{K: histstore.KindEnd, T: procEnd.UnixMilli(), Process: histstore.Process{
			PID: 200, Start: procStart.UnixMilli(), Code: 7,
		}},
	); err != nil {
		t.Fatal(err)
	}
	if err := s.Flush(); err != nil {
		t.Fatal(err)
	}

	// Move forward one day into a new segment.
	clock = base.Add(24 * time.Hour)
	coverRange(t, s, &clock, histstore.Proc, "", clock, clock.Add(time.Minute))
	if err := s.Flush(); err != nil {
		t.Fatal(err)
	}

	res, err := queryPastProcesses(context.Background(), s, base, base.Add(3*time.Minute), "SHORT", "--arg", 10)
	if err != nil {
		t.Fatal(err)
	}
	if res.Matched != 1 || len(res.Rows) != 1 {
		t.Fatalf("got matched=%d rows=%+v", res.Matched, res.Rows)
	}
	got := res.Rows[0]
	if got.PID != 200 || !got.Start.Equal(procStart) || !got.End.Equal(procEnd) ||
		got.PPID != 100 || got.PName != "parent.exe" || !got.PStart.Equal(time.UnixMilli(parentStart)) ||
		got.Code == nil || *got.Code != 7 || got.State != servwire.ProcessEnded {
		t.Fatalf("unexpected process row: %+v", got)
	}
}

func TestPastProcessOlderThanPeriodAndKeptSegment(t *testing.T) {
	base := time.Date(2026, 12, 22, 8, 0, 0, 0, time.UTC)
	clock := base
	s := openTestStore(t, func() time.Time { return clock }, histstore.Options{})

	oldStart := base.Add(-6 * time.Hour)
	gapStart := base.Add(20 * time.Minute)
	gapEnd := base.Add(30 * time.Minute)

	// Only write the second segment (simulating the first segment having been pruned):
	// it begins with live lines for processes started before KeptFrom.
	clock = base.Add(10 * time.Minute)
	if err := s.Add(histstore.Proc,
		histstore.Line{K: histstore.KindLive, T: clock.UnixMilli(), Process: histstore.Process{
			PID: 50, Start: oldStart.UnixMilli(), Name: "daemon.exe", Cmd: "daemon.exe",
		}},
		histstore.Line{K: histstore.KindLive, T: clock.UnixMilli(), Process: histstore.Process{
			PID: 60, Start: oldStart.Add(time.Minute).UnixMilli(), Name: "vanished.exe",
		}},
	); err != nil {
		t.Fatal(err)
	}
	coverRange(t, s, &clock, histstore.Proc, "", clock, gapStart)
	clock = gapEnd
	if err := s.Add(histstore.Proc,
		histstore.Line{K: histstore.KindEnd, T: gapEnd.UnixMilli(), Process: histstore.Process{
			PID: 60, Start: oldStart.Add(time.Minute).UnixMilli(), State: histstore.EndedInGap,
		}},
	); err != nil {
		t.Fatal(err)
	}
	coverRange(t, s, &clock, histstore.Proc, "", gapEnd, base.Add(40*time.Minute))
	if err := s.Flush(); err != nil {
		t.Fatal(err)
	}

	res, err := queryPastProcesses(context.Background(), s, base.Add(15*time.Minute), base.Add(40*time.Minute), "", "", 10)
	if err != nil {
		t.Fatal(err)
	}
	if res.Matched != 2 || len(res.Rows) != 2 {
		t.Fatalf("expected both older processes, got matched=%d rows=%+v", res.Matched, res.Rows)
	}
	// Newest start first: vanished.exe started 1 minute after daemon.exe.
	if res.Rows[0].Name != "vanished.exe" || res.Rows[0].State != servwire.ProcessEndedInGap || !res.Rows[0].End.IsZero() || res.Rows[0].Code != nil {
		t.Fatalf("unexpected ended-in-gap row: %+v", res.Rows[0])
	}
	if res.Rows[1].Name != "daemon.exe" || !res.Rows[1].Start.Equal(oldStart) || res.Rows[1].State != servwire.ProcessRunning {
		t.Fatalf("unexpected running row: %+v", res.Rows[1])
	}
	if !res.Rows[1].Start.Before(res.KeptFrom) {
		t.Fatalf("expected start %v before keptFrom %v", res.Rows[1].Start, res.KeptFrom)
	}
}

func TestPastLoadSpikeIsHeaviestOfItsMinute(t *testing.T) {
	base := time.Date(2026, 12, 23, 12, 0, 0, 0, time.UTC)
	clock := base
	s := openTestStore(t, func() time.Time { return clock }, histstore.Options{})

	const (
		steadyMem = 500 << 20
		spikeMem  = 1 << 30
	)
	end := base.Add(time.Hour)
	spikeFrom := base.Add(10 * time.Minute)
	spikeTo := spikeFrom.Add(time.Minute)
	for cur := base; cur.Before(end); cur = cur.Add(time.Minute) {
		clock = cur
		procs := []histstore.LoadProc{{PID: 10, Start: base.UnixMilli(), Name: "steady.exe", Private: steadyMem, Working: steadyMem, CPU: 10}}
		if !cur.Before(spikeFrom) && cur.Before(spikeTo) {
			procs = append(procs, histstore.LoadProc{PID: 20, Start: spikeFrom.UnixMilli(), Name: "spike.exe", Private: spikeMem, Working: spikeMem, CPU: 40})
		} else if cur.Equal(spikeFrom.Add(-time.Minute)) {
			procs = append(procs, histstore.LoadProc{PID: 20, Start: spikeFrom.UnixMilli(), Name: "spike.exe", Private: 100 << 20, Working: 100 << 20, CPU: 5})
		}
		if err := s.Add(histstore.Load, histstore.Line{
			K: histstore.KindLoad, T: cur.UnixMilli(),
			Sample: histstore.Sample{CPU: 25, MemTotal: 16 << 30, MemAvail: 8 << 30, Commit: 6 << 30, CommitLimit: 24 << 30, Procs: procs},
		}); err != nil {
			t.Fatal(err)
		}
		s.Cover(histstore.Load, "")
	}
	if err := s.Flush(); err != nil {
		t.Fatal(err)
	}

	res, err := queryPastLoad(context.Background(), s, base, end, "", 10)
	if err != nil {
		t.Fatal(err)
	}
	if res.StepSeconds != 60 || len(res.Steps) != 60 {
		t.Fatalf("got stepSeconds=%d len(steps)=%d", res.StepSeconds, len(res.Steps))
	}
	if got := res.Steps[9].TopMemory[0].Name; got != "steady.exe" {
		t.Fatalf("minute before spike: got %s, want steady.exe", got)
	}
	if got := res.Steps[10].TopMemory[0]; got.Name != "spike.exe" || got.Private != spikeMem {
		t.Fatalf("spike minute: got %+v", got)
	}
	if got := res.Steps[11].TopMemory[0].Name; got != "steady.exe" {
		t.Fatalf("minute after spike: got %s, want steady.exe", got)
	}
	if len(res.Peak) == 0 || res.Peak[0].Name != "spike.exe" || res.Peak[0].Private != spikeMem || !res.Peak[0].At.Equal(spikeFrom) {
		t.Fatalf("unexpected peak: %+v", res.Peak)
	}
	if len(res.Grew) == 0 || res.Grew[0].Name != "spike.exe" || res.Grew[0].GrewBytes != spikeMem-(100<<20) {
		t.Fatalf("unexpected grew: %+v", res.Grew)
	}
	if res.Matched != 2 {
		t.Fatalf("matched=%d, want 2", res.Matched)
	}
}

func TestPastFoldersTopFilterTotalAndAccess(t *testing.T) {
	base := time.Date(2026, 12, 23, 2, 0, 0, 0, time.UTC)
	clock := base
	s := openTestStore(t, func() time.Time { return clock }, histstore.Options{})

	lines := []histstore.Line{
		{K: histstore.KindFolder, T: base.UnixMilli(), Changes: histstore.Changes{Path: `C:\Night\Burst`, Created: 60, Bytes: 6000}},
		{K: histstore.KindFolder, T: base.Add(time.Minute).UnixMilli(), Changes: histstore.Changes{Path: `C:\Night\Burst`, Created: 40, Bytes: 4000}},
		{K: histstore.KindFolder, T: base.UnixMilli(), Changes: histstore.Changes{Path: `C:\Night\Small`, Changed: 5, Bytes: 50}},
		{K: histstore.KindFolder, T: base.UnixMilli(), Changes: histstore.Changes{Path: `C:\Other\Noise`, Created: 20, Bytes: 200}},
		{K: histstore.KindFolder, T: base.UnixMilli(), Changes: histstore.Changes{Path: `C:\Secret\Deleted\Sub`, Created: 500, Bytes: 50000}},
	}
	if err := s.Add(histstore.Folder, lines...); err != nil {
		t.Fatal(err)
	}
	coverRange(t, s, &clock, histstore.Folder, `C:\`, base, base.Add(5*time.Minute))
	if err := s.Flush(); err != nil {
		t.Fatal(err)
	}

	// Build a real diskindex to exercise nearest-existing-folder access check.
	ix := diskindex.New(diskindex.ID{1})
	if _, err := ix.Replace(diskindex.ID{1}, 1, []diskindex.Entry{
		{Name: "Night", ID: diskindex.ID{2}, Attributes: 0x10},
		{Name: "Other", ID: diskindex.ID{3}, Attributes: 0x10},
		{Name: "Secret", ID: diskindex.ID{4}, Attributes: 0x10},
	}); err != nil {
		t.Fatal(err)
	}
	if err := ix.SetFolder(diskindex.ID{2}, 1, 0); err != nil {
		t.Fatal(err)
	}
	if err := ix.SetFolder(diskindex.ID{3}, 1, 0); err != nil {
		t.Fatal(err)
	}
	if err := ix.SetFolder(diskindex.ID{4}, 2, 0); err != nil {
		t.Fatal(err)
	}
	may := func(desc uint32) bool { return desc == 1 } // desc 2 (Secret) is denied
	check := func(_ context.Context, paths []string) ([]bool, error) {
		out := make([]bool, len(paths))
		for i, p := range paths {
			out[i] = allowedByNearest(ix, p[3:], may)
		}
		return out, nil
	}

	// Full query with limit=1: Secret\Deleted\Sub is hidden; matched=3; total includes all 3 allowed rows.
	res, err := queryPastFolders(context.Background(), s, base, base.Add(5*time.Minute), "", 1, check)
	if err != nil {
		t.Fatal(err)
	}
	if res.Hidden != 1 || res.Matched != 3 || len(res.Rows) != 1 {
		t.Fatalf("got hidden=%d matched=%d rows=%+v", res.Hidden, res.Matched, res.Rows)
	}
	if res.Rows[0].Path != `C:\Night\Burst` || res.Rows[0].Created != 100 {
		t.Fatalf("unexpected top folder: %+v", res.Rows[0])
	}
	wantTotal := servwire.FolderChanges{Created: 120, Changed: 5, Bytes: 10250}
	if res.Total != wantTotal {
		t.Fatalf("total=%+v, want %+v", res.Total, wantTotal)
	}

	// Folder filter leaves only C:\Night and below.
	filtered, err := queryPastFolders(context.Background(), s, base, base.Add(5*time.Minute), `C:\Night`, 10, check)
	if err != nil {
		t.Fatal(err)
	}
	if filtered.Matched != 2 || filtered.Hidden != 0 || len(filtered.Rows) != 2 {
		t.Fatalf("filtered got %+v", filtered)
	}
	if filtered.Rows[0].Path != `C:\Night\Burst` || filtered.Rows[1].Path != `C:\Night\Small` {
		t.Fatalf("unexpected filtered rows: %+v", filtered.Rows)
	}

	// An unready index surfaces as ErrNotReady.
	_, err = queryPastFolders(context.Background(), s, base, base.Add(5*time.Minute), "", 10, func(context.Context, []string) ([]bool, error) {
		return nil, diskfollow.ErrNotReady
	})
	if !errors.Is(err, diskfollow.ErrNotReady) {
		t.Fatalf("expected ErrNotReady, got %v", err)
	}

	// Deleted folder under an allowed parent is allowed; deleted under a denied parent is refused.
	if !allowedByNearest(ix, `Night\Deleted\Deep`, may) {
		t.Fatal("deleted folder under allowed parent was refused")
	}
	if allowedByNearest(ix, `Secret\Deleted\Deep`, may) {
		t.Fatal("deleted folder under denied parent was allowed")
	}
	// Unindexed volume fails closed (hidden) in checkFolders.
	vs := &volumeSet{byRoot: map[byte]*followed{}}
	gotAllowed, err := vs.checkFolders(0)(context.Background(), []string{`Z:\Unindexed`})
	if err != nil || len(gotAllowed) != 1 || gotAllowed[0] {
		t.Fatalf("unindexed volume must fail closed: %v %v", gotAllowed, err)
	}
}

func TestPastGapsWithNoRowsInAllThreeAnswers(t *testing.T) {
	base := time.Date(2026, 12, 23, 12, 0, 0, 0, time.UTC)
	clock := base
	s := openTestStore(t, func() time.Time { return clock }, histstore.Options{})

	gapFrom := base.Add(5 * time.Minute)
	gapTo := base.Add(15 * time.Minute)
	end := base.Add(20 * time.Minute)
	for _, stream := range []string{histstore.Proc, histstore.Load, histstore.Folder} {
		vol := ""
		if stream == histstore.Folder {
			vol = `C:\`
		}
		coverRange(t, s, &clock, stream, vol, base, gapFrom)
		coverRange(t, s, &clock, stream, vol, gapTo, end)
	}
	if err := s.Flush(); err != nil {
		t.Fatal(err)
	}
	wantGap := servwire.PastGap{From: gapFrom, To: gapTo, Reason: histstore.NotRunning}
	wantFolderGap := servwire.PastGap{From: gapFrom, To: gapTo, Reason: histstore.NotRunning, Vol: `C:\`}

	pr, err := queryPastProcesses(context.Background(), s, base, end, "", "", 10)
	if err != nil || pr.Matched != 0 || len(pr.Rows) != 0 || !reflect.DeepEqual(pr.Gaps, []servwire.PastGap{wantGap}) {
		t.Fatalf("proc: err=%v res=%+v", err, pr)
	}
	lr, err := queryPastLoad(context.Background(), s, base, end, "", 10)
	if err != nil || lr.Matched != 0 || len(lr.Steps) != 0 || !reflect.DeepEqual(lr.Gaps, []servwire.PastGap{wantGap}) {
		t.Fatalf("load: err=%v res=%+v", err, lr)
	}
	fr, err := queryPastFolders(context.Background(), s, base, end, "", 10, allowAll)
	if err != nil || fr.Matched != 0 || len(fr.Rows) != 0 || !reflect.DeepEqual(fr.Gaps, []servwire.PastGap{wantFolderGap}) {
		t.Fatalf("folder: err=%v res=%+v", err, fr)
	}
}

func TestPastBeforeKeptHistoryReportsGapInAllThreeAnswers(t *testing.T) {
	keptFrom := time.Date(2026, 12, 23, 5, 44, 0, 0, time.UTC)
	clock := keptFrom
	s := openTestStore(t, func() time.Time { return clock }, histstore.Options{})

	for _, stream := range []string{histstore.Proc, histstore.Load, histstore.Folder} {
		vol := ""
		if stream == histstore.Folder {
			vol = `C:\`
		}
		coverRange(t, s, &clock, stream, vol, keptFrom, keptFrom.Add(2*time.Minute))
	}
	if err := s.Flush(); err != nil {
		t.Fatal(err)
	}

	askFrom := time.Date(2026, 12, 22, 9, 0, 0, 0, time.UTC)
	askTo := time.Date(2026, 12, 22, 10, 0, 0, 0, time.UTC)
	wantGap := []servwire.PastGap{{From: askFrom, To: askTo, Reason: histstore.NotRunning}}
	wantFolderGap := []servwire.PastGap{{From: askFrom, To: askTo, Reason: histstore.NotRunning, Vol: `C:\`}}

	pr, err := queryPastProcesses(context.Background(), s, askFrom, askTo, "", "", 10)
	if err != nil || !pr.From.Equal(askFrom) || !pr.To.Equal(askTo) || !pr.KeptFrom.Equal(keptFrom) ||
		pr.Matched != 0 || !reflect.DeepEqual(pr.Gaps, wantGap) {
		t.Fatalf("proc before kept: err=%v res=%+v", err, pr)
	}
	lr, err := queryPastLoad(context.Background(), s, askFrom, askTo, "", 10)
	if err != nil || !lr.From.Equal(askFrom) || !lr.To.Equal(askTo) || !lr.KeptFrom.Equal(keptFrom) ||
		lr.Matched != 0 || !reflect.DeepEqual(lr.Gaps, wantGap) {
		t.Fatalf("load before kept: err=%v res=%+v", err, lr)
	}
	fr, err := queryPastFolders(context.Background(), s, askFrom, askTo, "", 10, allowAll)
	if err != nil || !fr.From.Equal(askFrom) || !fr.To.Equal(askTo) || !fr.KeptFrom.Equal(keptFrom) ||
		fr.Matched != 0 || !reflect.DeepEqual(fr.Gaps, wantFolderGap) {
		t.Fatalf("folder before kept: err=%v res=%+v", err, fr)
	}
}

func TestPastMatchedCountsEverythingOverLimit(t *testing.T) {
	base := time.Date(2026, 12, 23, 12, 0, 0, 0, time.UTC)
	clock := base
	s := openTestStore(t, func() time.Time { return clock }, histstore.Options{})

	for i := 1; i <= 5; i++ {
		if err := s.Add(histstore.Proc, histstore.Line{
			K: histstore.KindStart, T: base.Add(time.Duration(i) * time.Second).UnixMilli(),
			Process: histstore.Process{PID: uint32(i), Start: base.Add(time.Duration(i) * time.Second).UnixMilli(), Name: "p.exe"},
		}); err != nil {
			t.Fatal(err)
		}
		if err := s.Add(histstore.Folder, histstore.Line{
			K: histstore.KindFolder, T: base.UnixMilli(),
			Changes: histstore.Changes{Path: fmt.Sprintf(`C:\Dir\%d`, i), Created: int64(i)},
		}); err != nil {
			t.Fatal(err)
		}
	}
	var lps []histstore.LoadProc
	for i := 1; i <= 5; i++ {
		lps = append(lps, histstore.LoadProc{PID: uint32(i), Start: base.UnixMilli(), Name: "p.exe", Private: uint64(i) << 20})
	}
	if err := s.Add(histstore.Load, histstore.Line{K: histstore.KindLoad, T: base.UnixMilli(), Sample: histstore.Sample{Procs: lps}}); err != nil {
		t.Fatal(err)
	}
	if err := s.Flush(); err != nil {
		t.Fatal(err)
	}

	pr, err := queryPastProcesses(context.Background(), s, base, base.Add(time.Minute), "", "", 2)
	if err != nil || pr.Matched != 5 || len(pr.Rows) != 2 {
		t.Fatalf("proc: %v %+v", err, pr)
	}
	lr, err := queryPastLoad(context.Background(), s, base, base.Add(time.Minute), "", 2)
	if err != nil || lr.Matched != 5 || len(lr.Peak) != 2 {
		t.Fatalf("load: %v %+v", err, lr)
	}
	fr, err := queryPastFolders(context.Background(), s, base, base.Add(time.Minute), "", 2, allowAll)
	if err != nil || fr.Matched != 5 || len(fr.Rows) != 2 || fr.Total.Created != 15 {
		t.Fatalf("folder: %v %+v", err, fr)
	}
}

func TestPastCanceledContextStopsReading(t *testing.T) {
	base := time.Date(2026, 12, 23, 12, 0, 0, 0, time.UTC)
	clock := base
	s := openTestStore(t, func() time.Time { return clock }, histstore.Options{})
	if err := s.Add(histstore.Proc, histstore.Line{
		K: histstore.KindStart, T: base.UnixMilli(),
		Process: histstore.Process{PID: 1, Start: base.UnixMilli(), Name: "a.exe"},
	}); err != nil {
		t.Fatal(err)
	}
	if err := s.Flush(); err != nil {
		t.Fatal(err)
	}
	ctx, cancel := context.WithCancel(context.Background())
	cancel()
	if _, err := queryPastProcesses(ctx, s, base, base.Add(time.Minute), "", "", 10); !errors.Is(err, context.Canceled) {
		t.Fatalf("proc: got %v, want context.Canceled", err)
	}
	if _, err := queryPastLoad(ctx, s, base, base.Add(time.Minute), "", 10); !errors.Is(err, context.Canceled) {
		t.Fatalf("load: got %v, want context.Canceled", err)
	}
	if _, err := queryPastFolders(ctx, s, base, base.Add(time.Minute), "", 10, allowAll); !errors.Is(err, context.Canceled) {
		t.Fatalf("folder: got %v, want context.Canceled", err)
	}
}

func TestPastHandleNoHistory(t *testing.T) {
	t0 := time.Date(2026, 12, 23, 10, 0, 0, 0, time.UTC)
	t1 := t0.Add(time.Hour)
	v := &volumeSet{byRoot: map[byte]*followed{}}
	for _, op := range []string{servwire.OpPastProcesses, servwire.OpPastLoad, servwire.OpPastFolders} {
		a := v.handle(context.Background(), &servwire.Request{Op: op, From: &t0, To: &t1, Limit: 10}, 0)
		if a == nil || a.OK || a.Refusal != servwire.RefusalNoHistory {
			t.Fatalf("%s without recorder: got %+v", op, a)
		}
	}
}

// BenchmarkPastFullStore14Days builds a 500 MB store spanning 14 days and times
// one query of each kind. Optional (run by hand):
// go test ./cmd/filedoserv/ -run ^$ -bench PastFullStore14Days -benchtime 1x
func BenchmarkPastFullStore14Days(b *testing.B) {
	base := time.Date(2026, 12, 9, 0, 0, 0, 0, time.UTC)
	end := base.Add(14 * 24 * time.Hour)
	clock := base
	dir := filepath.Join(b.TempDir(), "history")
	s, err := histstore.Open(dir, func() time.Time { return clock }, histstore.Options{MaxBytes: 500 << 20})
	if err != nil {
		b.Fatal(err)
	}
	const (
		totalTicks  = 120_000
		targetBytes = 500 << 20
	)
	step := (14 * 24 * time.Hour) / totalTicks
	cmd := "tool.exe --work=" + strings.Repeat("a", 500)
	var written int64
	for i := 0; i < totalTicks && written < targetBytes; i++ {
		clock = base.Add(time.Duration(i) * step)
		ts := clock.UnixMilli()
		if err := s.Add(histstore.Proc, histstore.Line{
			K: histstore.KindStart, T: ts,
			Process: histstore.Process{PID: uint32(i%60000 + 1), Start: ts, Name: "tool.exe", Cmd: cmd},
		}); err != nil {
			b.Fatal(err)
		}
		written += 600
		if i%10 == 0 {
			if err := s.Add(histstore.Load, histstore.Line{
				K: histstore.KindLoad, T: ts,
				Sample: histstore.Sample{CPU: 25, MemTotal: 16 << 30, MemAvail: 8 << 30,
					Procs: []histstore.LoadProc{{PID: uint32(i%60000 + 1), Start: ts, Name: "tool.exe", Private: 128 << 20, CPU: 10}}},
			}); err != nil {
				b.Fatal(err)
			}
			written += 220
		}
		if i%6 == 0 {
			if err := s.Add(histstore.Folder, histstore.Line{
				K: histstore.KindFolder, T: clock.Truncate(time.Minute).UnixMilli(),
				Changes: histstore.Changes{Path: fmt.Sprintf(`C:\Work\Dir%d`, i%200), Created: 1, Bytes: 1024},
			}); err != nil {
				b.Fatal(err)
			}
			written += 110
		}
		if i%2000 == 1999 {
			if err := s.Flush(); err != nil {
				b.Fatal(err)
			}
		}
	}
	if err := s.Flush(); err != nil {
		b.Fatal(err)
	}
	b.ResetTimer()
	for b.Loop() {
		t0 := time.Now()
		if _, err := queryPastProcesses(context.Background(), s, base, end, "tool.exe", "", 100); err != nil {
			b.Fatal(err)
		}
		b.ReportMetric(time.Since(t0).Seconds(), "proc-s")
		t1 := time.Now()
		if _, err := queryPastLoad(context.Background(), s, base, end, "", 100); err != nil {
			b.Fatal(err)
		}
		b.ReportMetric(time.Since(t1).Seconds(), "load-s")
		t2 := time.Now()
		if _, err := queryPastFolders(context.Background(), s, base, end, "", 100, allowAll); err != nil {
			b.Fatal(err)
		}
		b.ReportMetric(time.Since(t2).Seconds(), "folder-s")
	}
}
