package procwatch

import "slices"

// Stats describes one metric over a watch. The figures are present only when
// every sample had the metric; Samples counts those that did.
type Stats struct {
	Samples   int      `json:"samples"`
	Available bool     `json:"available"`
	Min       *float64 `json:"min,omitempty"`
	Median    *float64 `json:"median,omitempty"`
	P95       *float64 `json:"p95,omitempty"` // nearest rank
	Peak      *float64 `json:"peak,omitempty"`
	Delta     *float64 `json:"delta,omitempty"` // last minus first
	// SlopePerSecond is the least-squares slope; it needs two moments.
	SlopePerSecond *float64 `json:"slopePerSecond,omitempty"`
}

// Summary holds the statistics of every metric.
type Summary struct {
	WorkingSetBytes Stats `json:"workingSetBytes"`
	PrivateBytes    Stats `json:"privateBytes"`
	Handles         Stats `json:"handles"`
	Threads         Stats `json:"threads"`
	GDIObjects      Stats `json:"gdiObjects"`
	UserObjects     Stats `json:"userObjects"`
}

type metric func(Sample) *uint64

func workingSetOf(s Sample) *uint64 { return s.WorkingSetBytes }
func privateOf(s Sample) *uint64    { return s.PrivateBytes }
func handlesOf(s Sample) *uint64    { return s.Handles }

func summarize(series []Sample) Summary {
	return Summary{
		WorkingSetBytes: stats(series, workingSetOf),
		PrivateBytes:    stats(series, privateOf),
		Handles:         stats(series, handlesOf),
		Threads:         stats(series, func(s Sample) *uint64 { return s.Threads }),
		GDIObjects:      stats(series, func(s Sample) *uint64 { return s.GDIObjects }),
		UserObjects:     stats(series, func(s Sample) *uint64 { return s.UserObjects }),
	}
}

func stats(series []Sample, get metric) Stats {
	seconds := make([]float64, 0, len(series))
	values := make([]float64, 0, len(series))
	for _, s := range series {
		if v := get(s); v != nil {
			seconds = append(seconds, s.Time.Sub(series[0].Time).Seconds())
			values = append(values, float64(*v))
		}
	}
	out := Stats{Samples: len(values)}
	n := len(values)
	if n == 0 || n != len(series) {
		return out
	}
	out.Available = true
	sorted := slices.Clone(values)
	slices.Sort(sorted)
	median := (sorted[(n-1)/2] + sorted[n/2]) / 2
	p95 := sorted[(95*n+99)/100-1]
	delta := values[n-1] - values[0]
	out.Min, out.Median, out.P95, out.Peak, out.Delta = &sorted[0], &median, &p95, &sorted[n-1], &delta
	out.SlopePerSecond = slope(seconds, values)
	return out
}

func slope(x, y []float64) *float64 {
	var meanX, meanY float64
	for i := range x {
		meanX += x[i] / float64(len(x))
		meanY += y[i] / float64(len(y))
	}
	var num, den float64
	for i := range x {
		num += (x[i] - meanX) * (y[i] - meanY)
		den += (x[i] - meanX) * (x[i] - meanX)
	}
	if den == 0 {
		return nil
	}
	v := num / den
	return &v
}
