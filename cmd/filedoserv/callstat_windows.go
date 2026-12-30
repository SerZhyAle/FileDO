//go:build windows

package main

import (
	"context"
	"os"
	"path/filepath"
	"runtime"
	"sync/atomic"
	"time"

	"filedo/callstat"
	"filedo/servwire"

	"golang.org/x/sys/windows"
)

// callStatsOn is the switch of the diagnostic statistics (FILEDO-1156): a file of
// this name in the data folder, where only administrators write. Its lines go to
// callStatsFolder and hold no path and no part of an answer.
const (
	callStatsOn     = "call-statistics.on"
	callStatsFolder = "callstat"
)

// answerLine is one question as the service saw it.
type answerLine struct {
	V       int            `json:"v"`
	T       time.Time      `json:"t"`
	Op      string         `json:"op"`
	Client  uint32         `json:"client,omitempty"` // process number of the caller, the pid of its own line
	Refusal string         `json:"refusal,omitempty"`
	Ms      float64        `json:"ms"`
	Running int64          `json:"running"` // questions at work when this one came, itself included
	Hot     []callstat.Hot `json:"hot,omitempty"`
	Samples int            `json:"samples,omitempty"`
	// WaitMs is the time from the question to the index handed over (FILEDO-1684).
	// QueryMs is the query on it, and Records the index records it scanned. Only a
	// journal question that reached its query carries them; absent means not measured.
	WaitMs  *float64 `json:"waitMs,omitempty"`
	QueryMs *float64 `json:"queryMs,omitempty"`
	Records *int64   `json:"records,omitempty"`
}

// answerTiming is what the answer measured about itself. It travels in the context
// so the wire answer keeps its shape (FILEDO-1684).
type answerTiming struct {
	timed   bool
	waitMs  float64
	queryMs float64
	records int64
}

type timingKey struct{}

// withTiming returns a context that carries a timing for the answer to fill in.
func withTiming(ctx context.Context) (context.Context, *answerTiming) {
	t := &answerTiming{}
	return context.WithValue(ctx, timingKey{}, t), t
}

// timingOf is the timing of the answer in ctx, or nil when none is measured.
func timingOf(ctx context.Context) *answerTiming {
	t, _ := ctx.Value(timingKey{}).(*answerTiming)
	return t
}

// loadLine is what the service itself has used since its start, once a minute.
type loadLine struct {
	V          int            `json:"v"`
	T          time.Time      `json:"t"`
	Op         string         `json:"op"` // "load"
	Version    string         `json:"version"`
	Goroutines int            `json:"goroutines"`
	Process    callstat.Usage `json:"process"`
}

type callStats struct {
	data    string
	on      atomic.Bool
	running atomic.Int64
}

func newCallStats(data string) *callStats {
	c := &callStats{data: data}
	c.look()
	return c
}

func (c *callStats) look() {
	_, err := os.Stat(filepath.Join(c.data, callStatsOn))
	c.on.Store(err == nil)
}

func (c *callStats) append(t time.Time, line any) {
	_ = callstat.Append(filepath.Join(c.data, callStatsFolder), t, line)
}

func (c *callStats) run(ctx context.Context) {
	tick := time.NewTicker(time.Minute)
	defer tick.Stop()
	for {
		if c.on.Load() {
			now := time.Now()
			c.append(now, loadLine{V: 1, T: now, Op: "load", Version: version, Goroutines: runtime.NumGoroutine(),
				Process: callstat.ReadUsage()})
		}
		select {
		case <-ctx.Done():
			return
		case <-tick.C:
			c.look()
		}
	}
}

// measured is next with one line a question while the mode is on.
func (c *callStats) measured(next servwire.Handler) servwire.Handler {
	return func(ctx context.Context, req *servwire.Request, caller windows.Token) *servwire.Answer {
		if !c.on.Load() || (req != nil && req.Op == servwire.OpFileActivity) {
			return next(ctx, req, caller)
		}
		l := answerLine{V: 1, T: time.Now(), Op: req.Op, Client: servwire.ClientPID(ctx), Running: c.running.Add(1)}
		defer c.running.Add(-1)
		sampler := callstat.StartSampler()
		defer sampler.Stop() // also when next panics
		ctx, timing := withTiming(ctx)
		a := next(ctx, req, caller)
		l.Ms = float64(time.Since(l.T).Microseconds()) / 1000
		l.Hot, l.Samples = sampler.Stop()
		if timing.timed {
			w, q, r := timing.waitMs, timing.queryMs, timing.records
			l.WaitMs, l.QueryMs, l.Records = &w, &q, &r
		}
		if a != nil && !a.OK {
			l.Refusal = a.Refusal
		}
		go c.append(l.T, l) // the caller does not wait for the statistics
		return a
	}
}
