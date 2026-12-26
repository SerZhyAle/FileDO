package procwatch

import (
	"context"
	"encoding/json"
	"errors"
	"math"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

// fake answers one listing per sample and repeats the last one.
type fake struct {
	steps [][]Process
	next  int
	noGUI bool
}

func (f *fake) Processes(context.Context) ([]Process, error) {
	i := min(f.next, len(f.steps)-1)
	f.next++
	return f.steps[i], nil
}

func (f *fake) GUIObjects(uint32) (*uint64, *uint64) {
	if f.noGUI {
		return nil, nil
	}
	return n(1), n(2)
}

func n(v uint64) *uint64 { return &v }

func proc(pid, parent uint32, created int64, private uint64) Process {
	return Process{PID: pid, ParentPID: parent, Name: "a.exe", CreatedUnixNano: created,
		WorkingSetBytes: n(private * 2), PrivateBytes: n(private), Handles: n(10), Threads: n(1)}
}

// clocked is a configuration whose clock moves only when the watch waits.
func clocked(samples int) Config {
	at := time.Date(2026, 1, 1, 0, 0, 0, 0, time.UTC)
	return Config{
		PID: 5, Interval: time.Second, Duration: time.Duration(samples-1) * time.Second,
		Now: func() time.Time { return at },
		Wait: func(_ context.Context, d time.Duration) error {
			at = at.Add(d)
			return nil
		},
	}
}

func series(private ...uint64) *fake {
	f := &fake{}
	for _, v := range private {
		f.steps = append(f.steps, []Process{proc(5, 1, 100, v)})
	}
	return f
}

func run(t *testing.T, src Source, cfg Config) *Result {
	t.Helper()
	res, err := Run(context.Background(), src, cfg)
	if err != nil {
		t.Fatal(err)
	}
	return res
}

func TestRun_HeldBudgetAndStatistics(t *testing.T) {
	cfg := clocked(4)
	cfg.Budgets = Budgets{MaxPrivate: n(40), MaxWorkingSet: n(80), MaxHandles: n(10), MaxGrowth: &Growth{Bytes: 600, Per: time.Minute}}
	res := run(t, series(10, 20, 30, 40), cfg)
	if res.Verdict != Held || res.End != EndDuration || res.Samples != 4 || len(res.Budgets) != 4 {
		t.Fatalf("result %+v", res)
	}
	st := res.Summary.PrivateBytes
	got := []float64{*st.Min, *st.Median, *st.P95, *st.Peak, *st.Delta, *st.SlopePerSecond}
	for i, want := range []float64{10, 25, 40, 40, 30, 10} {
		if math.Abs(got[i]-want) > 1e-9 {
			t.Errorf("statistic %d = %v, want %v", i, got[i], want)
		}
	}
}

func TestRun_ExceededNamesMetricAndPeak(t *testing.T) {
	cfg := clocked(3)
	cfg.Budgets = Budgets{MaxPrivate: n(50), MaxGrowth: &Growth{Bytes: 1, Per: time.Second}}
	res := run(t, series(10, 90, 20), cfg)
	b := res.Budgets[0]
	if res.Verdict != Exceeded || b.Metric != MetricPrivate || b.Verdict != Exceeded || *b.Observed != 90 {
		t.Fatalf("result %+v, budget %+v", res, b)
	}
	if g := res.Budgets[1]; g.Verdict != Exceeded || *g.Observed != 5 {
		t.Fatalf("growth %+v", g)
	}
}

func TestRun_ProcessEndsEarly(t *testing.T) {
	src := series(10)
	src.steps = append(src.steps, []Process{})
	cfg := clocked(5)
	cfg.Budgets = Budgets{MaxGrowth: &Growth{Bytes: 1, Per: time.Second}}
	res := run(t, src, cfg)
	if res.End != EndExited || res.Samples != 1 || res.Verdict != Unjudged || res.Budgets[0].Verdict != Unjudged {
		t.Fatalf("result %+v", res)
	}
}

func TestRun_UnavailableMetricIsNotZero(t *testing.T) {
	src := series(10, 20, 30)
	src.steps[1][0].PrivateBytes = nil
	src.noGUI = true
	cfg := clocked(3)
	cfg.Budgets = Budgets{MaxPrivate: n(1000)}
	res := run(t, src, cfg)
	st := res.Summary.PrivateBytes
	if res.Verdict != Unjudged || st.Available || st.Samples != 2 || st.Min != nil {
		t.Fatalf("result %+v", res)
	}
	if g := res.Summary.GDIObjects; g.Available || g.Samples != 0 || g.Peak != nil {
		t.Fatalf("GDI %+v", g)
	}
}

func TestRun_RecycledNumberNeverJoins(t *testing.T) {
	src := &fake{steps: [][]Process{
		{proc(5, 1, 100, 1), proc(6, 5, 110, 2), proc(7, 6, 120, 4)},
		// 6 ended and its number went to a stranger; 7 stays a member.
		{proc(5, 1, 100, 1), proc(6, 1, 200, 1000), proc(7, 6, 120, 4), proc(8, 6, 210, 1000), proc(9, 5, 50, 1000)},
		// The root's number is someone else's now.
		{proc(5, 1, 300, 1000), proc(7, 6, 120, 4)},
	}}
	cfg := clocked(5)
	cfg.Tree = true
	res := run(t, src, cfg)
	if res.End != EndExited || res.Samples != 2 || res.Verdict != Held {
		t.Fatalf("result %+v", res)
	}
	if st := res.Summary.PrivateBytes; *st.Peak != 7 || *st.Min != 5 {
		t.Fatalf("private min %v peak %v, want 5 and 7", *st.Min, *st.Peak)
	}
}

func TestRun_Refusals(t *testing.T) {
	path := filepath.Join(t.TempDir(), "s.csv")
	cfg := clocked(2)
	cfg.SamplePath, cfg.PID = path, 99
	if _, err := Run(context.Background(), series(1), cfg); !errors.Is(err, ErrNoProcess) {
		t.Fatalf("err = %v", err)
	}
	if _, err := os.Stat(path); !os.IsNotExist(err) {
		t.Fatal("a sample file was left for a process that is not there")
	}
	cfg = clocked(2)
	cfg.Duration = MaxSamples * time.Second
	if cfg.Validate() == nil {
		t.Fatal("too many samples accepted")
	}
	cfg = clocked(2)
	cfg.SamplePath = path
	if err := os.WriteFile(path, []byte("keep"), 0o644); err != nil {
		t.Fatal(err)
	}
	res, err := Run(context.Background(), series(1), cfg)
	if err == nil || res.Verdict != Unjudged {
		t.Fatalf("res %+v err %v", res, err)
	}
	if data, _ := os.ReadFile(path); string(data) != "keep" {
		t.Fatalf("existing file replaced: %q", data)
	}
}

func TestRun_StoppedKeepsSummary(t *testing.T) {
	ctx, cancel := context.WithCancel(context.Background())
	cfg := clocked(1)
	cfg.Duration = 0
	cfg.Wait = func(context.Context, time.Duration) error { cancel(); return ctx.Err() }
	res, err := Run(ctx, series(10), cfg)
	if err != nil || res.End != EndStopped || res.Samples != 1 || res.Verdict != Held {
		t.Fatalf("res %+v err %v", res, err)
	}
}

func TestRun_SampleFiles(t *testing.T) {
	for _, name := range []string{"s.csv", "s.jsonl"} {
		src := series(10, 20)
		src.noGUI = true
		cfg := clocked(2)
		cfg.SamplePath = filepath.Join(t.TempDir(), name)
		run(t, src, cfg)
		data, err := os.ReadFile(cfg.SamplePath)
		if err != nil {
			t.Fatal(err)
		}
		lines := strings.Split(strings.TrimSpace(string(data)), "\n")
		if name == "s.csv" {
			if len(lines) != 3 || lines[1] != "2026-01-01T00:00:00Z,1,20,10,10,1,," {
				t.Fatalf("csv %q", lines)
			}
			continue
		}
		var s Sample
		if len(lines) != 2 || json.Unmarshal([]byte(lines[1]), &s) != nil || *s.PrivateBytes != 20 || strings.Contains(lines[1], "gdi") {
			t.Fatalf("jsonl %q", lines)
		}
	}
}
