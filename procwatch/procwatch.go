// Package procwatch samples one process, or its whole tree, at an interval and
// judges the figures against budgets. A figure Windows did not tell is absent
// (nil), never zero.
package procwatch

import (
	"context"
	"errors"
	"fmt"
	"math"
	"time"
)

const (
	MinInterval = 100 * time.Millisecond
	MaxInterval = time.Hour
	// MaxSamples bounds the series held in memory.
	MaxSamples = 100_000
)

// ErrNoProcess is returned when the process to watch is not running.
var ErrNoProcess = errors.New("no such process")

// Process is one row of a process listing.
type Process struct {
	PID             uint32
	ParentPID       uint32
	Name            string
	CreatedUnixNano int64 // 0 when not told
	WorkingSetBytes *uint64
	PrivateBytes    *uint64
	Handles         *uint64
	Threads         *uint64
}

// Source is where the figures come from.
type Source interface {
	// Processes lists every running process.
	Processes(ctx context.Context) ([]Process, error)
	// GUIObjects counts the GDI and USER objects of one process; a count that
	// could not be read is nil.
	GUIObjects(pid uint32) (gdi, user *uint64)
}

// Sample is the sum over the watched members at one moment.
type Sample struct {
	Time            time.Time `json:"time"`
	Members         int       `json:"members"`
	WorkingSetBytes *uint64   `json:"workingSetBytes,omitempty"`
	PrivateBytes    *uint64   `json:"privateBytes,omitempty"`
	Handles         *uint64   `json:"handles,omitempty"`
	Threads         *uint64   `json:"threads,omitempty"`
	GDIObjects      *uint64   `json:"gdiObjects,omitempty"`
	UserObjects     *uint64   `json:"userObjects,omitempty"`
}

// Config describes one watch.
type Config struct {
	PID uint32
	// RootCreated pins the process the caller chose; 0 takes the one the first
	// listing shows under PID.
	RootCreated int64
	Tree        bool
	Interval    time.Duration
	Duration    time.Duration // 0: until the process ends or ctx is cancelled
	Budgets     Budgets
	// SamplePath, when set, receives one row per sample (.csv or .jsonl). An
	// existing file is never replaced.
	SamplePath string

	// Now and Wait replace the clock in tests.
	Now  func() time.Time
	Wait func(ctx context.Context, d time.Duration) error
}

// End tells why a watch finished.
type End string

const (
	EndDuration End = "duration"
	EndExited   End = "processEnded"
	EndStopped  End = "stopped"
	EndLimit    End = "sampleLimit"
)

// Result is what one watch saw.
type Result struct {
	PID     uint32         `json:"pid"`
	Name    string         `json:"name"`
	Tree    bool           `json:"tree"`
	Samples int            `json:"samples"`
	End     End            `json:"end"`
	Summary Summary        `json:"summary"`
	Budgets []BudgetResult `json:"budgets,omitempty"`
	Verdict Verdict        `json:"verdict"`
}

// Validate refuses a configuration before anything is read or written.
func (c Config) Validate() error {
	if c.PID == 0 {
		return errors.New("no process to watch")
	}
	if c.Interval < MinInterval || c.Interval > MaxInterval {
		return fmt.Errorf("interval %v is outside %v..%v", c.Interval, MinInterval, MaxInterval)
	}
	if c.Duration < 0 {
		return errors.New("duration is negative")
	}
	if c.Duration/c.Interval >= MaxSamples {
		return fmt.Errorf("duration %v at interval %v is more than %d samples", c.Duration, c.Interval, MaxSamples)
	}
	if g := c.Budgets.MaxGrowth; g != nil && g.Per <= 0 {
		return errors.New("growth budget needs a positive time")
	}
	if c.SamplePath != "" {
		if _, err := sampleFormat(c.SamplePath); err != nil {
			return err
		}
	}
	return nil
}

// Run watches until the duration passes, the root process ends or ctx is
// cancelled. A cancelled watch is not an error: it returns the summary of the
// samples taken. When reading or writing fails later, the result so far is
// returned together with the error, with an unjudged verdict.
func Run(ctx context.Context, src Source, cfg Config) (res *Result, err error) {
	if err := cfg.Validate(); err != nil {
		return nil, err
	}
	now, wait := cfg.Now, cfg.Wait
	if now == nil {
		now = time.Now
	}
	if wait == nil {
		wait = sleep
	}

	res = &Result{PID: cfg.PID, Tree: cfg.Tree}
	set := members{root: cfg.PID, tree: cfg.Tree}
	var series []Sample
	var file *sampleFile
	defer func() {
		if file != nil {
			if cerr := file.Close(); cerr != nil && err == nil {
				err = cerr
			}
		}
		if res == nil {
			return
		}
		res.Samples = len(series)
		res.Summary = summarize(series)
		res.Budgets = cfg.Budgets.judge(series, res.Summary)
		res.Verdict = verdict(res.Budgets, res.End, len(series))
		if err != nil && res.Verdict == Held {
			res.Verdict = Unjudged
		}
	}()

	start := now()
	next := start
	for {
		if ctx.Err() != nil {
			res.End = EndStopped
			return res, nil
		}
		list, lerr := src.Processes(ctx)
		if lerr != nil {
			if ctx.Err() != nil {
				res.End = EndStopped
				return res, nil
			}
			return res, fmt.Errorf("read the process list: %w", lerr)
		}
		at := now()
		if set.created == nil {
			root, ok := find(list, cfg.PID)
			if !ok || (cfg.RootCreated != 0 && root.CreatedUnixNano != cfg.RootCreated) {
				res = nil
				return nil, fmt.Errorf("process %d: %w", cfg.PID, ErrNoProcess)
			}
			res.Name = root.Name
			set.created = map[uint32]int64{root.PID: root.CreatedUnixNano}
			set.rootCreated = root.CreatedUnixNano
		}
		live, alive := set.update(list)
		if !alive {
			res.End = EndExited
			return res, nil
		}
		s := measure(src, at, live)
		if cfg.SamplePath != "" {
			if file == nil {
				if file, err = createSampleFile(cfg.SamplePath); err != nil {
					return res, err
				}
			}
			if werr := file.Write(s); werr != nil {
				return res, fmt.Errorf("write %s: %w", cfg.SamplePath, werr)
			}
		}
		series = append(series, s)
		if len(series) >= MaxSamples {
			res.End = EndLimit
			return res, nil
		}

		// A tick that a slow reading overran is skipped, not made up.
		next = next.Add(cfg.Interval)
		current := now()
		if late := current.Sub(next); late > 0 {
			next = next.Add(time.Duration(math.Ceil(float64(late)/float64(cfg.Interval))) * cfg.Interval)
		}
		if cfg.Duration > 0 && next.Sub(start) > cfg.Duration {
			res.End = EndDuration
			return res, nil
		}
		if werr := wait(ctx, next.Sub(current)); werr != nil {
			res.End = EndStopped
			return res, nil
		}
	}
}

func sleep(ctx context.Context, d time.Duration) error {
	t := time.NewTimer(d)
	defer t.Stop()
	select {
	case <-ctx.Done():
		return ctx.Err()
	case <-t.C:
		return nil
	}
}

func find(list []Process, pid uint32) (Process, bool) {
	for _, p := range list {
		if p.PID == pid {
			return p, true
		}
	}
	return Process{}, false
}
