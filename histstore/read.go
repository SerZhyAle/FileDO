package histstore

import (
	"bufio"
	"bytes"
	"compress/gzip"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"os"
	"runtime"
	"slices"
	"strings"
	"sync"
	"time"
)

// Gap is a part of the asked period that was not watched.
type Gap struct {
	From, To int64
	Reason   string
	Vol      string
}

// Result says what of the asked period an answer can speak for.
type Result struct {
	From, To int64 // the period answered; clamped to the age limit when it reaches into it
	AsOf     int64 // end of what was watched, 0 when nothing was
	KeptFrom int64 // start of the oldest line kept of the stream, 0 when there is none
	Gaps     []Gap
	Damaged  int // lines that could not be read
}

type interval struct {
	from, to int64
	reason   string
}

// Read gives each every data line of the segments that touch the period, oldest
// segment first. That includes lines before From and after To: a process that
// lives through the period is known only from them. Cover and gap lines are not
// given; they are the Gaps of the result. each must not call Flush, Close or Read.
func (s *Store) Read(ctx context.Context, stream string, from, to time.Time, each func(Line)) (Result, error) {
	var res Result
	if !slices.Contains(streams, stream) {
		return res, fmt.Errorf("histstore: unknown stream %q", stream)
	}
	s.io.Lock()
	defer s.io.Unlock()

	all, err := s.list()
	if err != nil {
		return res, err
	}
	cutoff := s.cutoff()
	fromMs, toMs := from.UnixMilli(), to.UnixMilli()
	if toMs < cutoff {
		res.From, res.To = fromMs, toMs
	} else {
		res.From, res.To = max(fromMs, cutoff), toMs
	}

	var mine []segment
	var latest int64 // the latest moment any line of the stream speaks of
	for _, g := range all {
		if g.stream != stream || g.latest < cutoff {
			continue
		}
		if len(mine) == 0 {
			res.KeptFrom = max(g.start, cutoff) // all is sorted by start
		}
		mine = append(mine, g)
		latest = max(latest, g.latest)
	}

	covered := map[string][]interval{}
	named := map[string][]interval{}
	take := func(l Line) {
		switch l.K {
		case KindCover:
			covered[l.Vol] = append(covered[l.Vol], interval{from: l.From, to: l.To})
			res.AsOf = max(res.AsOf, l.To)
		case KindGap:
			named[l.Vol] = append(named[l.Vol], interval{l.From, l.To, l.Reason})
		default:
			if l.T >= cutoff && each != nil {
				each(l)
			}
		}
	}
	var wanted []segment
	sinks := map[segment]func(Line){}
	for _, g := range mine {
		// The latest segment is always opened: it tells how far the watching reached.
		inPeriod := toMs >= cutoff && g.latest >= res.From && g.start-lag <= res.To
		newest := g.latest == latest
		if !inPeriod && !newest {
			continue
		}
		sink := take
		if !inPeriod {
			sink = func(l Line) {
				if l.K == KindCover {
					res.AsOf = max(res.AsOf, l.To)
					covered[l.Vol] = covered[l.Vol] // the volume is known
				}
			}
		}
		wanted, sinks[g] = append(wanted, g), sink
	}
	if err := s.scanAll(ctx, wanted, func(p part) {
		res.Damaged += p.damaged
		for i := range p.lines {
			sinks[p.of](p.lines[i])
		}
	}); err != nil {
		return res, err
	}

	// The time after the last coverage is no gap only while nothing later is kept:
	// with later lines the period lies in the past and its uncovered end is a gap.
	end := res.To
	if res.AsOf > 0 && latest <= res.To {
		end = min(end, res.AsOf)
	}
	vols := map[string]bool{}
	for v := range covered {
		vols[v] = true
	}
	for v := range named {
		vols[v] = true
	}
	if len(vols) == 0 {
		vols[""] = true
	}
	for v := range vols {
		res.Gaps = append(res.Gaps, gaps(res.From, end, v, covered[v], named[v])...)
	}
	slices.SortFunc(res.Gaps, func(a, b Gap) int {
		if a.From != b.From {
			return int(min(max(a.From-b.From, -1), 1))
		}
		return strings.Compare(a.Vol, b.Vol)
	})
	return res, nil
}

// partLines is how many lines are handed over at once; partsAhead is how many such
// parts of a segment wait for their turn at most.
const (
	partLines  = 2000
	partsAhead = 16
)

// part is some lines of one segment in their order, and how many could not be read.
type part struct {
	of      segment
	lines   []Line
	damaged int
}

// scanAll reads the segments side by side and hands over their lines in order.
func (s *Store) scanAll(ctx context.Context, segments []segment, take func(part)) error {
	ctx, cancel := context.WithCancel(ctx)
	var running sync.WaitGroup
	defer running.Wait()
	defer cancel() // before the wait: an early end stops the readers
	type reader struct {
		parts chan part
		err   chan error
	}
	start := func(g segment) reader {
		r := reader{make(chan part, partsAhead), make(chan error, 1)}
		running.Add(1)
		go func() {
			defer running.Done()
			r.err <- s.scan(ctx, g, r.parts)
			close(r.parts)
		}()
		return r
	}
	var open []reader
	for next := 0; next < len(segments) || len(open) > 0; {
		for next < len(segments) && len(open) < max(2, min(runtime.GOMAXPROCS(0)/2, 6)) {
			open = append(open, start(segments[next]))
			next++
		}
		for p := range open[0].parts {
			take(p)
		}
		if err := <-open[0].err; err != nil {
			return err
		}
		open = open[1:]
	}
	return nil
}

// scan reads one segment. A line that cannot be read is counted and skipped.
func (s *Store) scan(ctx context.Context, g segment, to chan<- part) (err error) {
	p := part{of: g}
	hand := func() bool {
		if len(p.lines) == 0 && p.damaged == 0 {
			return true
		}
		select {
		case to <- p:
			p = part{of: g, lines: make([]Line, 0, partLines)}
			return true
		case <-ctx.Done():
			return false
		}
	}
	defer func() {
		if err == nil && !hand() {
			err = ctx.Err()
		}
	}()
	f, err := os.Open(s.path(g))
	if errors.Is(err, fs.ErrNotExist) {
		return nil
	}
	if err != nil {
		return err
	}
	defer f.Close()
	var in io.Reader = f
	if g.packed {
		zip, err := gzip.NewReader(f)
		if err != nil {
			p.damaged++
			return nil
		}
		in = zip
	}
	r := bufio.NewReaderSize(in, 1<<18)
	var read lineReader
	for first := true; ; first = false {
		if err := ctx.Err(); err != nil {
			return err
		}
		data, err := r.ReadSlice('\n')
		if errors.Is(err, bufio.ErrBufferFull) {
			begin := bytes.Clone(data)
			data, err = r.ReadBytes('\n')
			data = append(begin, data...)
		}
		if err != nil {
			// A last line without an end is still being written or was cut by a stop.
			if err != io.EOF {
				p.damaged++
			}
			return nil
		}
		if first {
			var h head
			if json.Unmarshal(data, &h) == nil && h.K == KindHead {
				if h.V != Version {
					p.damaged++
					return nil
				}
				continue
			}
		}
		l, ok := read.line(data)
		if !ok || l.K == "" || l.K == KindHead {
			p.damaged++
			continue
		}
		if p.lines = append(p.lines, l); len(p.lines) == partLines && !hand() {
			return ctx.Err()
		}
	}
}

// gaps returns the parts of [from, to] that no cover line covers, each with the
// reason a gap line names for it, else not-running.
func gaps(from, to int64, vol string, covered, named []interval) []Gap {
	byStart := func(a, b interval) int { return int(min(max(a.from-b.from, -1), 1)) }
	slices.SortFunc(covered, byStart)
	slices.SortFunc(named, byStart)

	var out []Gap
	put := func(a, b int64, reason string) {
		if b <= a {
			return
		}
		if n := len(out); n > 0 && out[n-1].To == a && out[n-1].Reason == reason {
			out[n-1].To = b
			return
		}
		out = append(out, Gap{a, b, reason, vol})
	}
	hole := func(a, b int64) {
		for _, n := range named {
			lo, hi := max(a, n.from), min(b, n.to)
			if hi <= lo {
				continue
			}
			put(a, lo, NotRunning)
			put(lo, hi, n.reason)
			a = hi
		}
		put(a, b, NotRunning)
	}
	at := from
	for _, c := range covered {
		if c.from > at {
			hole(at, min(c.from, to))
		}
		at = max(at, c.to)
		if at >= to {
			return out
		}
	}
	hole(at, to)
	return out
}
