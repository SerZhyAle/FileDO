package procwatch

import (
	"fmt"
	"time"
)

// Growth is the most private bytes may grow in a given time.
type Growth struct {
	Bytes uint64
	Per   time.Duration
}

// Budgets are the limits of a watch; nil is no limit.
type Budgets struct {
	MaxWorkingSet *uint64
	MaxPrivate    *uint64
	MaxHandles    *uint64
	MaxGrowth     *Growth
}

// Verdict is the judgement of one budget or of a whole watch.
type Verdict string

const (
	Held     Verdict = "held"
	Exceeded Verdict = "exceeded"
	Unjudged Verdict = "unjudged"
)

// Budget names, as BudgetResult.Metric tells them.
const (
	MetricWorkingSet = "workingSetBytes"
	MetricPrivate    = "privateBytes"
	MetricHandles    = "handles"
	MetricGrowth     = "privateBytesGrowthPerSecond"
)

// minGrowthSamples is the fewest samples a slope is judged from.
const minGrowthSamples = 3

// BudgetResult is one budget judged.
type BudgetResult struct {
	Metric  string  `json:"metric"`
	Limit   float64 `json:"limit"`
	Verdict Verdict `json:"verdict"`
	// Observed is the peak, or the slope for growth; absent when not measured.
	Observed *float64 `json:"observed,omitempty"`
	Reason   string   `json:"reason,omitempty"`
}

func (b Budgets) judge(series []Sample, sum Summary) []BudgetResult {
	var out []BudgetResult
	value := func(name string, limit *uint64, get metric) {
		if limit != nil {
			out = append(out, judgePeak(name, *limit, series, get))
		}
	}
	value(MetricWorkingSet, b.MaxWorkingSet, workingSetOf)
	value(MetricPrivate, b.MaxPrivate, privateOf)
	value(MetricHandles, b.MaxHandles, handlesOf)

	if g := b.MaxGrowth; g != nil {
		r := BudgetResult{Metric: MetricGrowth, Limit: float64(g.Bytes) / g.Per.Seconds(), Verdict: Unjudged}
		st := sum.PrivateBytes
		switch {
		case len(series) < minGrowthSamples:
			r.Reason = fmt.Sprintf("growth needs %d samples, %d taken", minGrowthSamples, len(series))
		case !st.Available:
			r.Reason = missing(st.Samples, len(series))
		case st.SlopePerSecond == nil:
			r.Reason = "the samples carry no time difference"
		default:
			r.Observed = st.SlopePerSecond
			r.Verdict = Held
			if *r.Observed > r.Limit {
				r.Verdict = Exceeded
			}
		}
		out = append(out, r)
	}
	return out
}

// judgePeak fails on any sample above the limit. A metric some sample lacks
// cannot be called held.
func judgePeak(name string, limit uint64, series []Sample, get metric) BudgetResult {
	r := BudgetResult{Metric: name, Limit: float64(limit), Verdict: Unjudged}
	var peak uint64
	had := 0
	for _, s := range series {
		if v := get(s); v != nil {
			peak = max(peak, *v)
			had++
		}
	}
	if had > 0 {
		observed := float64(peak)
		r.Observed = &observed
	}
	switch {
	case had > 0 && peak > limit:
		r.Verdict = Exceeded
	case had == 0 || had < len(series):
		r.Reason = missing(had, len(series))
	default:
		r.Verdict = Held
	}
	return r
}

func missing(had, taken int) string {
	return fmt.Sprintf("metric read in %d of %d samples", had, taken)
}

// verdict is the whole watch: a proven excess wins, then anything that could
// not be judged, including a process that ended before the second sample.
func verdict(budgets []BudgetResult, end End, samples int) Verdict {
	out := Held
	if samples == 0 || (end == EndExited && samples < 2) {
		out = Unjudged
	}
	for _, b := range budgets {
		switch b.Verdict {
		case Exceeded:
			return Exceeded
		case Unjudged:
			out = Unjudged
		}
	}
	return out
}
