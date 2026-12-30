// Command report counts the lines of the call statistics for scripts/call-statistics.ps1 (FILEDO-1273). A busy day is
// 600 MB of lines: they are read in parallel, and a file of a day before -since is not opened.
package main

import (
	"bufio"
	"bytes"
	"cmp"
	"compress/gzip"
	"encoding/json"
	"flag"
	"fmt"
	"io"
	"os"
	"path"
	"path/filepath"
	"runtime"
	"slices"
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
	Hot           []callstat.Hot `json:"hot"`
	Spare         bool           `json:"spare"`
	Console       string         `json:"console"`
	Route         string         `json:"route"`
	Tool          string         `json:"tool"`
	Action        string         `json:"action"`
	Client        string         `json:"client"`
	ClientVersion string         `json:"clientVersion"`
}

func clientLabel(name, ver string) string {
	if name == "" {
		return "(unknown)"
	}
	if ver != "" {
		return name + " " + ver
	}
	return name
}

// launch is how the call was started. Only a line that says so is counted as a
// real start or a spare: an older build wrote neither.
func (l *line) launch() string {
	switch {
	case l.Spare:
		return "spare"
	case l.Console != "":
		return "real"
	}
	return "unknown"
}

type options struct {
	path     string
	verb     string
	client   string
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
	flag.StringVar(&o.client, "client", "*", "wildcard of the MCP client")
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
// Supports both legacy uncompressed calls-*.jsonl and rotated calls-*.jsonl.gz files.
func files(o options) ([]string, error) {
	if st, err := os.Stat(o.path); err != nil {
		return nil, err
	} else if !st.IsDir() {
		return []string{o.path}, nil
	}
	entries, err := os.ReadDir(o.path)
	if err != nil {
		return nil, err
	}
	first := o.since.Local().Format("20060102")
	var out []string
	for _, e := range entries {
		if e.IsDir() {
			continue
		}
		name := e.Name()
		if !strings.HasPrefix(name, "calls-") || (!strings.HasSuffix(name, ".jsonl") && !strings.HasSuffix(name, ".jsonl.gz")) {
			continue
		}
		rest := strings.TrimPrefix(name, "calls-")
		day, _, _ := strings.Cut(rest, ".")
		if !o.since.IsZero() && len(day) == len(first) && isDigits(day) && day < first {
			continue
		}
		out = append(out, filepath.Join(o.path, name))
	}
	return out, nil
}

func isDigits(s string) bool {
	if len(s) == 0 {
		return false
	}
	for i := range len(s) {
		if s[i] < '0' || s[i] > '9' {
			return false
		}
	}
	return true
}

func (o options) wants(l *line) bool {
	if o.service {
		if l.Op == "load" {
			return !l.T.Before(o.since)
		}
		match, _ := path.Match(strings.ToLower(o.verb), strings.ToLower(l.Op))
		return match && !l.T.Before(o.since)
	}
	if l.T.Before(o.since) || (len(o.versions) > 0 && !slices.Contains(o.versions, l.Version)) {
		return false
	}
	isMCP := l.Route == callstat.RouteMCP || l.Tool != ""
	if o.client != "" && o.client != "*" {
		if !isMCP {
			return false
		}
		cpat := strings.ToLower(o.client)
		m1, _ := path.Match(cpat, strings.ToLower(l.Client))
		m2, _ := path.Match(cpat, strings.ToLower(clientLabel(l.Client, l.ClientVersion)))
		if !m1 && !m2 {
			return false
		}
	}
	pat := strings.ToLower(o.verb)
	match, _ := path.Match(pat, strings.ToLower(l.Verb))
	if !match && isMCP {
		match, _ = path.Match(pat, strings.ToLower(l.Tool))
		if !match && l.Action != "" {
			match, _ = path.Match(pat, strings.ToLower(l.Tool+" "+l.Action))
		}
	}
	return match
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
	fileCh := make(chan string, len(names))
	for _, name := range names {
		fileCh <- name
	}
	close(fileCh)
	readerCount := min(len(names), max(1, runtime.NumCPU()/2))
	var errMu sync.Mutex
	var firstErr error
	var readers sync.WaitGroup
	for range readerCount {
		readers.Go(func() {
			for name := range fileCh {
				if err := split(name, blocks); err != nil {
					errMu.Lock()
					if firstErr == nil {
						firstErr = err
					}
					errMu.Unlock()
					return
				}
			}
		})
	}
	readers.Wait()
	close(blocks)
	workers.Wait()
	return firstErr
}

// split sends the file in blocks of whole lines, transparently decompressing .gz segments.
// The programs append to active .jsonl files while this reads.
func split(name string, blocks chan<- []byte) error {
	f, err := os.Open(name)
	if err != nil {
		return err
	}
	defer f.Close()
	var r io.Reader = f
	if strings.HasSuffix(strings.ToLower(name), ".gz") {
		gz, err := gzip.NewReader(f)
		if err == io.EOF {
			return nil
		}
		if err != nil {
			return err
		}
		defer gz.Close()
		r = gz
	}
	const size = 4 << 20
	var rest []byte
	for {
		block := make([]byte, len(rest)+size)
		copy(block, rest)
		n, err := io.ReadFull(r, block[len(rest):])
		block = block[:len(rest)+n]
		if err == io.EOF || err == io.ErrUnexpectedEOF {
			if len(block) > 0 {
				blocks <- block
			}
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
	starts   []float64 // process start of the calls of this row
	real     []float64 // whole time of the calls that were real starts
	spare    []float64 // and of those a spare answered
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
	mcpFuncs, mcpClients := table{}, table{}
	launches, consoles := table{}, table{}
	var load []*line
	var n, verbN int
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
		if !o.service && (l.Route == callstat.RouteMCP || l.Tool != "") {
			fnName := l.Tool
			if fnName == "" {
				fnName = "(unknown)"
			}
			if l.Action != "" {
				fnName += " " + l.Action
			}
			if len(o.versions) > 1 {
				fnName += " " + l.Version
			}
			fs := mcpFuncs.row(fnName)
			fs.add(l.Ms)
			cs := mcpClients.row(clientLabel(l.Client, l.ClientVersion))
			cs.add(l.Ms)
			if l.Exit != 0 || l.Refusal != "" {
				fs.bad++
				cs.bad++
			}
			if l.Verb != "" {
				verbName := l.Verb
				if len(o.versions) > 1 {
					verbName += " " + l.Version
				}
				verbName += " (mcp)"
				s := calls.row(verbName)
				s.add(l.Ms)
				if l.Exit != 0 || l.Refusal != "" {
					s.bad++
				}
				verbN++
			}
			return
		}
		name := l.Verb
		if o.service {
			name = l.Op
		} else if len(o.versions) > 1 {
			name += " " + l.Version
		}
		// An answer a resident server gave itself (FILEDO-1682, FILEDO-2054) has no process: its own rows, no process start.
		inproc := l.Route == callstat.RouteInproc
		engine := l.Route == callstat.RouteEngine
		if inproc {
			name += " (inproc)"
		} else if engine {
			name += " (engine)"
		}
		s := calls.row(name)
		s.add(l.Ms)
		if !inproc && !engine {
			s.cpu += l.Process.UserMs + l.Process.KernelMs
		}
		if l.Exit != 0 || l.Refusal != "" {
			s.bad++
		}
		if o.service {
			return
		}
		verbN++
		if inproc || engine {
			return
		}
		// A stage without a dot is a part of the call; a name with a dot is a detail inside one.
		total += l.Ms
		named += l.StartMs
		kind := l.launch()
		row := launches.row(kind)
		row.add(l.Ms)
		row.starts = append(row.starts, l.StartMs)
		switch kind {
		case "real":
			s.real = append(s.real, l.Ms)
			row = consoles.row(l.Console)
			row.add(l.Ms)
			row.starts = append(row.starts, l.StartMs)
		case "spare":
			s.spare = append(s.spare, l.Ms)
		}
		// The wait of a spare is no process start, and an older line cannot say which it was.
		if kind != "spare" {
			name := "process start"
			if kind == "unknown" {
				name += ", unknown"
			}
			start := stages.row(name)
			start.add(l.StartMs)
			start.times++
		}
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
		callTables(o, out, calls, stages, verbN, total, named)
		mcpTable(out, "mcp function", mcpFuncs)
		mcpTable(out, "mcp client", mcpClients)
		launchTable(out, "launch", launches)
		launchTable(out, "console of real starts", consoles)
		if len(hot) > 0 || len(calls) > 0 {
			fmt.Fprintln(out, "\nslow calls were seen in (samples):")
		}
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

func callTables(o options, out io.Writer, calls, stages table, verbN int, total, named float64) {
	if len(calls) > 0 {
		order := bySum
		if len(o.versions) > 1 {
			order = func(a, b *series) int { return strings.Compare(a.name, b.name) }
		}
		fmt.Fprintf(out, "%-34s %6s %9s %8s %8s %9s %7s %5s %8s %9s\n", "verb", "n", "sum s", "median", "p95", "max ms", "cpu ms", "fail", "real med", "spare med")
		rows := calls.sorted(order)
		for _, s := range rows[:min(o.top, len(rows))] {
			count := float64(len(s.all))
			fmt.Fprintf(out, "%-34s %6d %9.2f %8.1f %8.1f %9.1f %7.0f %5d %8s %9s\n",
				s.name, len(s.all), s.sum/1000, s.part(.5), s.part(.95), s.max, s.cpu/count, s.bad, median(s.real), median(s.spare))
		}
	}
	if len(stages) > 0 && total > 0 {
		// p95 is over the calls (all runs of the stage in one call together), the maximum over the single runs.
		order := bySum
		if o.tail {
			order = func(a, b *series) int { return cmp.Compare(b.part(.95), a.part(.95)) }
		}
		fmt.Fprintf(out, "\n%-24s %8s %10s %9s %8s %9s %6s\n", "stage", "times", "sum ms", "per call", "p95 call", "max once", "%")
		rows := stages.sorted(order)
		for _, s := range rows[:min(o.top+5, len(rows))] {
			per := float64(verbN)
			if strings.HasPrefix(s.name, "process start") {
				per = float64(s.times) // of the calls that had one
			}
			fmt.Fprintf(out, "%-24s %8d %10.1f %9.2f %8.1f %9.1f %6.1f\n",
				s.name, s.times, s.sum, s.sum/per, s.part(.95), s.max, 100*s.sum/total)
		}
		fmt.Fprintf(out, "%-24s %8s %10.1f %9.2f %8s %9s %6.1f\n",
			"outside every stage", "", total-named, (total-named)/float64(verbN), "", "", 100*(total-named)/total)
	}
}

func mcpTable(out io.Writer, title string, t table) {
	if len(t) == 0 {
		return
	}
	fmt.Fprintf(out, "\n%-34s %6s %9s %8s %8s %9s %5s\n", title, "n", "sum s", "median", "p95", "max ms", "fail")
	rows := t.sorted(func(a, b *series) int {
		return cmp.Or(cmp.Compare(len(b.all), len(a.all)), cmp.Compare(b.sum, a.sum))
	})
	for _, s := range rows {
		fmt.Fprintf(out, "%-34s %6d %9.2f %8.1f %8.1f %9.1f %5d\n",
			s.name, len(s.all), s.sum/1000, s.part(.5), s.part(.95), s.max, s.bad)
	}
}

// median sorts v; "-" says that no call was of this kind.
func median(v []float64) string {
	if len(v) == 0 {
		return "-"
	}
	slices.Sort(v)
	return fmt.Sprintf("%.1f", v[int(float64(len(v)-1)*.5)])
}

func launchTable(out io.Writer, title string, t table) {
	if len(t) == 0 {
		return
	}
	fmt.Fprintf(out, "\n%-24s %8s %9s %8s %8s\n", title, "n", "start med", "median", "p95")
	for _, s := range t.sorted(func(a, b *series) int { return cmp.Compare(len(b.all), len(a.all)) }) {
		fmt.Fprintf(out, "%-24s %8d %9s %8.1f %8.1f\n", s.name, len(s.all), median(s.starts), s.part(.5), s.part(.95))
	}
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
