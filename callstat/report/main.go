// Command report counts the lines of the call statistics for scripts/call-statistics.ps1 (FILEDO-1273). A busy day is
// 600 MB of lines: they are read in parallel, and a file of a day before -since is not opened.
package main

import (
	"bufio"
	"bytes"
	"cmp"
	"encoding/json"
	"flag"
	"fmt"
	"io"
	"os"
	"path"
	"path/filepath"
	"runtime"
	"slices"
	"strconv"
	"strings"
	"sync"
	"time"

	"filedo/callstat"
)

// line is what the report needs of a line of filedo or of filedoserv.
type line struct {
	T          time.Time                 `json:"t"`
	Version    string                    `json:"version"`
	Verb       string                    `json:"verb"`
	Op         string                    `json:"op"`
	Exit       int                       `json:"exit"`
	Refusal    string                    `json:"refusal"`
	StartMs    float64                   `json:"startMs"`
	Ms         float64                   `json:"ms"`
	Stages     map[string]callstat.Stage `json:"stages"`
	Goroutines int                       `json:"goroutines"`
	Process    struct {
		UserMs   float64 `json:"userMs"`
		KernelMs float64 `json:"kernelMs"`
		PeakMB   float64 `json:"peakMB"`
	} `json:"process"`
	Hot []callstat.Hot `json:"hot"`
}

type options struct {
	path     string
	verb     string
	versions []string
	since    time.Time
	top      int
	tail     bool
	service  bool
}

func main() {
	var o options
	var versions, since, sortBy string
	flag.StringVar(&o.path, "path", "", "file or folder of lines")
	flag.StringVar(&o.verb, "verb", "*", "wildcard of the verb")
	flag.StringVar(&versions, "version", "", "builds, separated by commas")
	flag.StringVar(&since, "since", "", "earliest time, RFC 3339")
	flag.StringVar(&sortBy, "sort", "sum", "sum or tail")
	flag.IntVar(&o.top, "top", 15, "rows of a table")
	flag.BoolVar(&o.service, "service", false, "lines of filedoserv")
	flag.Parse()
	if versions != "" {
		o.versions = strings.Split(versions, ",")
	}
	o.tail = sortBy == "tail"
	if since != "" {
		t, err := time.Parse(time.RFC3339Nano, since)
		if err != nil {
			fmt.Fprintln(os.Stderr, "report:", err)
			os.Exit(2)
		}
		o.since = t
	}
	out := bufio.NewWriter(os.Stdout)
	ok, err := report(o, out)
	out.Flush()
	if err != nil {
		fmt.Fprintln(os.Stderr, "report:", err)
	}
	if err != nil || !ok {
		os.Exit(2)
	}
}

// files are the lines asked for: one file, or the days of a folder that can hold a line after since.
func files(o options) ([]string, error) {
	if st, err := os.Stat(o.path); err != nil {
		return nil, err
	} else if !st.IsDir() {
		return []string{o.path}, nil
	}
	all, err := filepath.Glob(filepath.Join(o.path, "calls-*.jsonl"))
	first := o.since.Local().Format("20060102")
	return slices.DeleteFunc(all, func(f string) bool {
		day := strings.TrimSuffix(strings.TrimPrefix(filepath.Base(f), "calls-"), ".jsonl")
		_, notADay := strconv.Atoi(day)
		return !o.since.IsZero() && notADay == nil && len(day) == len(first) && day < first
	}), err
}

func (o options) wants(l *line) bool {
	name := l.Verb
	if o.service {
		if l.Op == "load" {
			return !l.T.Before(o.since)
		}
		name = l.Op
	}
	match, _ := path.Match(strings.ToLower(o.verb), strings.ToLower(name))
	return match && !l.T.Before(o.since) && (o.service || len(o.versions) == 0 || slices.Contains(o.versions, l.Version))
}

// read hands every wanted line to add, one at a time, in any order. A line that is cut or foreign is left out.
func read(o options, add func(*line)) error {
	names, err := files(o)
	if err != nil {
		return err
	}
	blocks := make(chan []byte, runtime.NumCPU())
	var mu sync.Mutex
	var workers sync.WaitGroup
	for range runtime.NumCPU() {
		workers.Go(func() {
			for block := range blocks {
				var wanted []*line
				for text := range bytes.Lines(block) {
					l := new(line)
					if json.Unmarshal(text, l) == nil && o.wants(l) {
						wanted = append(wanted, l)
					}
				}
				mu.Lock()
				for _, l := range wanted {
					add(l)
				}
				mu.Unlock()
			}
		})
	}
	for _, name := range names {
		if err = split(name, blocks); err != nil {
			break
		}
	}
	close(blocks)
	workers.Wait()
	return err
}

// split sends the file in blocks of whole lines. The programs append while this reads.
func split(name string, blocks chan<- []byte) error {
	f, err := os.Open(name)
	if err != nil {
		return err
	}
	defer f.Close()
	const size = 4 << 20
	var rest []byte
	for {
		block := make([]byte, len(rest)+size)
		copy(block, rest)
		n, err := io.ReadFull(f, block[len(rest):])
		block = block[:len(rest)+n]
		if err == io.EOF || err == io.ErrUnexpectedEOF {
			blocks <- block
			return nil
		}
		if err != nil {
			return err
		}
		end := bytes.LastIndexByte(block, '\n') + 1
		rest = block[end:]
		if end > 0 {
			blocks <- block[:end]
		}
	}
}

// series is one row of a table.
type series struct {
	name     string
	all      []float64
	sum, max float64
	cpu      float64
	bad      int
	times    int64
}

func (s *series) add(ms float64) {
	s.all = append(s.all, ms)
	s.sum += ms
	s.max = max(s.max, ms)
}

// part expects the values sorted.
func (s *series) part(p float64) float64 { return s.all[int(float64(len(s.all)-1)*p)] }

type table map[string]*series

func (t table) row(name string) *series {
	s := t[name]
	if s == nil {
		s = &series{name: name}
		t[name] = s
	}
	return s
}

func (t table) sorted(order func(a, b *series) int) []*series {
	var rows []*series
	for _, s := range t {
		slices.Sort(s.all)
		rows = append(rows, s)
	}
	slices.SortFunc(rows, func(a, b *series) int { return cmp.Or(order(a, b), strings.Compare(a.name, b.name)) })
	return rows
}

func bySum(a, b *series) int { return cmp.Compare(b.sum, a.sum) }

func report(o options, out io.Writer) (bool, error) {
	calls, stages, hot := table{}, table{}, map[string]int{}
	var load []*line
	var n int
	var total, named float64
	err := read(o, func(l *line) {
		if o.service && l.Op == "load" {
			load = append(load, l)
			return
		}
		n++
		for _, h := range l.Hot {
			hot[h.At] += h.N
		}
		name := l.Verb
		if o.service {
			name = l.Op
		} else if len(o.versions) > 1 {
			name += " " + l.Version
		}
		s := calls.row(name)
		s.add(l.Ms)
		s.cpu += l.Process.UserMs + l.Process.KernelMs
		if l.Exit != 0 || l.Refusal != "" {
			s.bad++
		}
		if o.service {
			return
		}
		// A stage without a dot is a part of the call; a name with a dot is a detail inside one.
		total += l.Ms
		named += l.StartMs
		start := stages.row("process start")
		start.add(l.StartMs)
		start.times++
		for name, st := range l.Stages {
			row := stages.row(name)
			row.all = append(row.all, st.Ms)
			row.sum += st.Ms
			row.max = max(row.max, st.Max)
			row.times += st.N
			if !strings.Contains(name, ".") {
				named += st.Ms
			}
		}
	})
	if err != nil {
		return false, err
	}
	if n == 0 {
		fmt.Fprintln(out, "no lines")
		return false, nil
	}
	if o.service {
		serviceTables(out, calls, load)
		fmt.Fprintln(out, "\nslow questions were seen in (samples):")
	} else {
		callTables(o, out, calls, stages, n, total, named)
		fmt.Fprintln(out, "\nslow calls were seen in (samples):")
	}
	places := make([]string, 0, len(hot))
	for at := range hot {
		places = append(places, at)
	}
	slices.SortFunc(places, func(a, b string) int { return cmp.Or(hot[b]-hot[a], strings.Compare(a, b)) })
	for _, at := range places[:min(o.top, len(places))] {
		fmt.Fprintf(out, "%8d  %s\n", hot[at], at)
	}
	return true, nil
}

func callTables(o options, out io.Writer, calls, stages table, n int, total, named float64) {
	order := bySum
	if len(o.versions) > 1 {
		order = func(a, b *series) int { return strings.Compare(a.name, b.name) }
	}
	fmt.Fprintf(out, "%-34s %6s %9s %8s %8s %9s %7s %5s\n", "verb", "n", "sum s", "median", "p95", "max ms", "cpu ms", "fail")
	rows := calls.sorted(order)
	for _, s := range rows[:min(o.top, len(rows))] {
		count := float64(len(s.all))
		fmt.Fprintf(out, "%-34s %6d %9.2f %8.1f %8.1f %9.1f %7.0f %5d\n",
			s.name, len(s.all), s.sum/1000, s.part(.5), s.part(.95), s.max, s.cpu/count, s.bad)
	}
	// p95 is over the calls (all runs of the stage in one call together), the maximum over the single runs.
	order = bySum
	if o.tail {
		order = func(a, b *series) int { return cmp.Compare(b.part(.95), a.part(.95)) }
	}
	fmt.Fprintf(out, "\n%-24s %8s %10s %9s %8s %9s %6s\n", "stage", "times", "sum ms", "per call", "p95 call", "max once", "%")
	rows = stages.sorted(order)
	for _, s := range rows[:min(o.top+5, len(rows))] {
		fmt.Fprintf(out, "%-24s %8d %10.1f %9.2f %8.1f %9.1f %6.1f\n",
			s.name, s.times, s.sum, s.sum/float64(n), s.part(.95), s.max, 100*s.sum/total)
	}
	fmt.Fprintf(out, "%-24s %8s %10.1f %9.2f %8s %9s %6.1f\n",
		"outside every stage", "", total-named, (total-named)/float64(n), "", "", 100*(total-named)/total)
}

func serviceTables(out io.Writer, calls table, load []*line) {
	fmt.Fprintf(out, "%-18s %6s %9s %8s %8s %8s %7s\n", "question", "n", "sum s", "median", "p95", "max ms", "refused")
	for _, s := range calls.sorted(bySum) {
		fmt.Fprintf(out, "%-18s %6d %9.2f %8.1f %8.1f %8.1f %7d\n",
			s.name, len(s.all), s.sum/1000, s.part(.5), s.part(.95), s.max, s.bad)
	}
	slices.SortFunc(load, func(a, b *line) int { return a.T.Compare(b.T) })
	// The figures count from the start of the service: a smaller one means that it was started again.
	var cpu float64
	var span time.Duration
	for i := 1; i < len(load); i++ {
		a, b := load[i-1], load[i]
		if used := b.Process.UserMs + b.Process.KernelMs - a.Process.UserMs - a.Process.KernelMs; used >= 0 {
			cpu += used
			span += b.T.Sub(a.T)
		}
	}
	if span > 0 {
		last := load[len(load)-1]
		fmt.Fprintf(out, "\nload: %.2f %% of one processor over %.0f min, peak %.0f MB, %d goroutines\n",
			100*cpu/float64(span.Milliseconds()), span.Minutes(), last.Process.PeakMB, last.Goroutines)
	}
}
