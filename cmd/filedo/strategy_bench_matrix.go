package main

// Bounded strategy matrix, noise band, per-class winners and baseline report
// comparison for `filedo strategy-bench` (FILEDO-0602).

import (
	"fmt"
	"math"
	"sort"
	"strings"
)

const (
	benchModeBaseline = "baseline"
	benchModeMatrix   = "matrix"

	benchCacheBypassLabel = "cache: bypass(no-buffering)"
	benchCacheNoneLabel   = "not evicted"

	benchNoWinnerWithinNoise = "no winner (within noise)"
	benchNoValidRuns         = "no valid runs"

	benchCompareWithinNoise = "within-noise"
	benchCompareSlower      = "slower"
	benchCompareFaster      = "faster"
)

var benchAllVerbs = []string{"copy", "compare", "hash", "move", "delete"}

// benchStrategySpec is one named candidate strategy in the bounded matrix.
type benchStrategySpec struct {
	ID    string             `json:"id"`
	Verbs []string           `json:"verbs"`
	Knobs benchStrategyKnobs `json:"knobs"`
}

func (s benchStrategySpec) supportsVerb(verb string) bool {
	for _, v := range s.Verbs {
		if v == verb {
			return true
		}
	}
	return false
}

func boolPtr(v bool) *bool { return &v }

func benchBaselineStrategy() benchStrategySpec {
	return benchStrategySpec{
		ID:    benchBaseline,
		Verbs: append([]string(nil), benchAllVerbs...),
	}
}

// benchMatrixStrategies returns the declared, bounded knob grid (not a full
// cartesian product). Every knob family from FILEDO-0602 is represented so
// FILEDO-0603 can answer workers, buffer, batching, OS copy, cache mode,
// per-size-class concurrency and probe-vs-feedback on real hardware.
func benchMatrixStrategies() []benchStrategySpec {
	all := append([]string(nil), benchAllVerbs...)
	dataVerbs := []string{"copy", "compare", "hash", "move"}
	copyMove := []string{"copy", "move"}
	batchVerbs := []string{"copy", "delete"}

	return []benchStrategySpec{
		benchBaselineStrategy(),
		{ID: "seq-w1", Verbs: all, Knobs: benchStrategyKnobs{Workers: 1, PerSizeClass: benchSizeSequential}},
		{ID: "par-w4", Verbs: all, Knobs: benchStrategyKnobs{Workers: 4, PerSizeClass: benchSizeParallel}},
		{ID: "par-w8", Verbs: all, Knobs: benchStrategyKnobs{Workers: 8, PerSizeClass: benchSizeParallel}},
		{ID: "par-w16", Verbs: all, Knobs: benchStrategyKnobs{Workers: 16, PerSizeClass: benchSizeParallel}},
		{ID: "split-size", Verbs: dataVerbs, Knobs: benchStrategyKnobs{Workers: 8, PerSizeClass: benchSizeSplit}},
		{ID: "buf-256k", Verbs: dataVerbs, Knobs: benchStrategyKnobs{BufferBytes: 256 << 10}},
		{ID: "buf-4m", Verbs: dataVerbs, Knobs: benchStrategyKnobs{BufferBytes: 4 << 20}},
		{ID: "buf-16m", Verbs: dataVerbs, Knobs: benchStrategyKnobs{BufferBytes: 16 << 20}},
		{ID: "batch-off", Verbs: batchVerbs, Knobs: benchStrategyKnobs{BatchSmallFiles: boolPtr(false)}},
		{ID: "batch-50", Verbs: batchVerbs, Knobs: benchStrategyKnobs{BatchSmallFiles: boolPtr(true), BatchSize: 50}},
		{ID: "os-copy", Verbs: copyMove, Knobs: benchStrategyKnobs{CopyMethod: benchCopyOS}},
		{ID: "cache-cached", Verbs: dataVerbs, Knobs: benchStrategyKnobs{CacheMode: benchCacheCached}},
		{ID: "cache-writethrough", Verbs: copyMove, Knobs: benchStrategyKnobs{CacheMode: benchCacheWriteThrough}},
		{ID: "sched-probe", Verbs: all, Knobs: benchStrategyKnobs{Scheduler: benchSchedProbe}},
		{ID: "sched-feedback", Verbs: all, Knobs: benchStrategyKnobs{Scheduler: benchSchedFeedback, Workers: 16}},
	}
}

func selectBenchStrategies(mode, list string) ([]benchStrategySpec, error) {
	var pool []benchStrategySpec
	switch strings.ToLower(strings.TrimSpace(mode)) {
	case "", benchModeMatrix:
		pool = benchMatrixStrategies()
	case benchModeBaseline:
		pool = []benchStrategySpec{benchBaselineStrategy()}
	default:
		return nil, fmt.Errorf("unknown mode %q (matrix or baseline)", mode)
	}
	if strings.TrimSpace(list) == "" {
		return pool, nil
	}
	byID := make(map[string]benchStrategySpec, len(pool))
	for _, s := range benchMatrixStrategies() {
		byID[s.ID] = s
	}
	seen := make(map[string]bool)
	var out []benchStrategySpec
	for _, tok := range strings.Split(list, ",") {
		id := strings.ToLower(strings.TrimSpace(tok))
		if id == "" {
			continue
		}
		s, ok := byID[id]
		if !ok {
			return nil, fmt.Errorf("unknown strategy %q", id)
		}
		if !seen[id] {
			seen[id] = true
			out = append(out, s)
		}
	}
	if len(out) == 0 {
		return nil, fmt.Errorf("no strategies selected")
	}
	return out, nil
}

func selectBenchVerbs(list string) ([]string, error) {
	if strings.TrimSpace(list) == "" {
		return append([]string(nil), benchAllVerbs...), nil
	}
	allowed := make(map[string]bool, len(benchAllVerbs))
	for _, v := range benchAllVerbs {
		allowed[v] = true
	}
	seen := make(map[string]bool)
	var out []string
	for _, tok := range strings.Split(list, ",") {
		v := strings.ToLower(strings.TrimSpace(tok))
		if v == "" {
			continue
		}
		if !allowed[v] {
			return nil, fmt.Errorf("unknown verb %q (copy, compare, hash, move, delete)", v)
		}
		if !seen[v] {
			seen[v] = true
			out = append(out, v)
		}
	}
	if len(out) == 0 {
		return nil, fmt.Errorf("no verbs selected")
	}
	return out, nil
}

// effectiveBenchKnobs merges the run's cold-cache bypass setting onto a
// strategy unless the strategy explicitly pins its own cache mode.
func effectiveBenchKnobs(s benchStrategySpec, cacheBypass bool) benchStrategyKnobs {
	k := s.Knobs
	if cacheBypass && k.CacheMode == "" {
		k.CacheMode = benchCacheNoBuffering
	}
	return k
}

// benchCellSummary aggregates all repeats of one (verb, class, strategy) cell.
type benchCellSummary struct {
	Verb                  string  `json:"verb"`
	Class                 string  `json:"class"`
	Strategy              string  `json:"strategy"`
	Repeats               int     `json:"repeats"`
	ValidRepeats          int     `json:"validRepeats"`
	Valid                 bool    `json:"valid"`
	MinMs                 float64 `json:"minMs"`
	MedianMs              float64 `json:"medianMs"`
	MaxMs                 float64 `json:"maxMs"`
	NoiseBand             float64 `json:"noiseBand"`
	MedianThroughputMiBps float64 `json:"medianThroughputMiBps"`
	MedianFilesPerSecond  float64 `json:"medianFilesPerSecond"`
}

// benchClassWinner is the winning strategy for one (verb, class) pair.
type benchClassWinner struct {
	Verb        string  `json:"verb"`
	Class       string  `json:"class"`
	Winner      string  `json:"winner"`
	Verdict     string  `json:"verdict"`
	MedianMs    float64 `json:"medianMs"`
	RunnerUp    string  `json:"runnerUp,omitempty"`
	RunnerUpMs  float64 `json:"runnerUpMs,omitempty"`
	NoiseBand   float64 `json:"noiseBand"`
	MarginRatio float64 `json:"marginRatio,omitempty"`
}

// benchComparisonCell compares one cell against a stored previous report.
type benchComparisonCell struct {
	Verb       string  `json:"verb"`
	Class      string  `json:"class"`
	Strategy   string  `json:"strategy"`
	BaselineMs float64 `json:"baselineMs"`
	CurrentMs  float64 `json:"currentMs"`
	Ratio      float64 `json:"ratio"`
	NoiseBand  float64 `json:"noiseBand"`
	Status     string  `json:"status"`
}

// benchComparison holds the result of comparing a run with a previous report.
type benchComparison struct {
	BaselinePath  string                `json:"baselinePath,omitempty"`
	BaselineSeed  uint64                `json:"baselineSeed"`
	ComparedCells int                   `json:"comparedCells"`
	SlowerCells   int                   `json:"slowerCells"`
	FasterCells   int                   `json:"fasterCells"`
	MedianRatio   float64               `json:"medianRatio"`
	Cells         []benchComparisonCell `json:"cells"`
}

func benchMedian(values []float64) float64 {
	n := len(values)
	if n == 0 {
		return 0
	}
	cp := append([]float64(nil), values...)
	sort.Float64s(cp)
	mid := n / 2
	if n%2 == 1 {
		return cp[mid]
	}
	return (cp[mid-1] + cp[mid]) / 2
}

// summarizeBenchCells computes min/median/max and noise band ((max-min)/median)
// for every (verb, class, strategy) cell in runs.
func summarizeBenchCells(runs []benchRow) []benchCellSummary {
	type key struct {
		verb, class, strategy string
	}
	grouped := make(map[key][]benchRow)
	var keys []key
	for _, row := range runs {
		k := key{row.Verb, row.Class, row.Strategy}
		if _, ok := grouped[k]; !ok {
			keys = append(keys, k)
		}
		grouped[k] = append(grouped[k], row)
	}
	sort.Slice(keys, func(i, j int) bool {
		if keys[i].class != keys[j].class {
			return keys[i].class < keys[j].class
		}
		if keys[i].verb != keys[j].verb {
			return keys[i].verb < keys[j].verb
		}
		return keys[i].strategy < keys[j].strategy
	})

	cells := make([]benchCellSummary, 0, len(keys))
	for _, k := range keys {
		rows := grouped[k]
		var walls, tputs, fps []float64
		for _, r := range rows {
			if r.ExitCode == 0 && r.ByteCheck == benchCheckOK {
				walls = append(walls, r.WallMs)
				tputs = append(tputs, r.ThroughputMiBps)
				fps = append(fps, r.FilesPerSecond)
			}
		}
		cell := benchCellSummary{
			Verb:         k.verb,
			Class:        k.class,
			Strategy:     k.strategy,
			Repeats:      len(rows),
			ValidRepeats: len(walls),
			Valid:        len(rows) > 0 && len(walls) == len(rows),
		}
		if len(walls) > 0 {
			sort.Float64s(walls)
			cell.MinMs = walls[0]
			cell.MaxMs = walls[len(walls)-1]
			cell.MedianMs = benchMedian(walls)
			if cell.MedianMs > 0 {
				cell.NoiseBand = (cell.MaxMs - cell.MinMs) / cell.MedianMs
			}
			cell.MedianThroughputMiBps = benchMedian(tputs)
			cell.MedianFilesPerSecond = benchMedian(fps)
		}
		cells = append(cells, cell)
	}
	return cells
}

// pickBenchWinners chooses a winner per (verb, class) only when the lowest
// median beats the runner-up by strictly more than the larger noise band of
// the two cells; otherwise the verdict reads "no winner (within noise)".
func pickBenchWinners(cells []benchCellSummary) []benchClassWinner {
	type key struct{ verb, class string }
	grouped := make(map[key][]benchCellSummary)
	var keys []key
	for _, c := range cells {
		k := key{c.Verb, c.Class}
		if _, ok := grouped[k]; !ok {
			keys = append(keys, k)
		}
		grouped[k] = append(grouped[k], c)
	}
	sort.Slice(keys, func(i, j int) bool {
		if keys[i].class != keys[j].class {
			return keys[i].class < keys[j].class
		}
		return keys[i].verb < keys[j].verb
	})

	winners := make([]benchClassWinner, 0, len(keys))
	for _, k := range keys {
		var valid []benchCellSummary
		for _, c := range grouped[k] {
			if c.Valid {
				valid = append(valid, c)
			}
		}
		if len(valid) == 0 {
			winners = append(winners, benchClassWinner{
				Verb:    k.verb,
				Class:   k.class,
				Verdict: benchNoValidRuns,
			})
			continue
		}
		sort.Slice(valid, func(i, j int) bool {
			if valid[i].MedianMs != valid[j].MedianMs {
				return valid[i].MedianMs < valid[j].MedianMs
			}
			return valid[i].Strategy < valid[j].Strategy
		})
		best := valid[0]
		if len(valid) == 1 {
			winners = append(winners, benchClassWinner{
				Verb:      k.verb,
				Class:     k.class,
				Winner:    best.Strategy,
				Verdict:   best.Strategy,
				MedianMs:  best.MedianMs,
				NoiseBand: best.NoiseBand,
			})
			continue
		}
		second := valid[1]
		band := math.Max(best.NoiseBand, second.NoiseBand)
		var margin float64
		decisive := false
		if best.MedianMs > 0 {
			margin = (second.MedianMs - best.MedianMs) / best.MedianMs
			decisive = margin > band+1e-9
		} else if second.MedianMs > 0 {
			margin = 1
			decisive = true
		}
		w := benchClassWinner{
			Verb:        k.verb,
			Class:       k.class,
			MedianMs:    best.MedianMs,
			RunnerUp:    second.Strategy,
			RunnerUpMs:  second.MedianMs,
			NoiseBand:   band,
			MarginRatio: margin,
		}
		if decisive {
			w.Winner = best.Strategy
			w.Verdict = best.Strategy
		} else {
			w.Verdict = benchNoWinnerWithinNoise
		}
		winners = append(winners, w)
	}
	return winners
}

// compareBenchReports compares current against prev using the median-ratio rule
// beyond the larger noise band of the two cells.
func compareBenchReports(prev, cur *benchReport, baselinePath string) *benchComparison {
	prevCells := prev.Cells
	if len(prevCells) == 0 {
		prevCells = summarizeBenchCells(prev.Runs)
	}
	curCells := cur.Cells
	if len(curCells) == 0 {
		curCells = summarizeBenchCells(cur.Runs)
	}

	type key struct{ verb, class, strategy string }
	prevMap := make(map[key]benchCellSummary, len(prevCells))
	for _, c := range prevCells {
		if c.Valid && c.MedianMs > 0 {
			prevMap[key{c.Verb, c.Class, c.Strategy}] = c
		}
	}

	comp := &benchComparison{
		BaselinePath: baselinePath,
		BaselineSeed: prev.Seed,
		Cells:        []benchComparisonCell{},
	}
	var ratios []float64
	for _, c := range curCells {
		if !c.Valid || c.MedianMs <= 0 {
			continue
		}
		p, ok := prevMap[key{c.Verb, c.Class, c.Strategy}]
		if !ok {
			continue
		}
		ratio := c.MedianMs / p.MedianMs
		band := math.Max(p.NoiseBand, c.NoiseBand)
		status := benchCompareWithinNoise
		if ratio > 1.0+band+1e-9 {
			status = benchCompareSlower
			comp.SlowerCells++
		} else if ratio < 1.0/(1.0+band)-1e-9 {
			status = benchCompareFaster
			comp.FasterCells++
		}
		ratios = append(ratios, ratio)
		comp.Cells = append(comp.Cells, benchComparisonCell{
			Verb:       c.Verb,
			Class:      c.Class,
			Strategy:   c.Strategy,
			BaselineMs: p.MedianMs,
			CurrentMs:  c.MedianMs,
			Ratio:      ratio,
			NoiseBand:  band,
			Status:     status,
		})
	}
	comp.ComparedCells = len(comp.Cells)
	comp.MedianRatio = benchMedian(ratios)
	return comp
}
