package main

import "slices"

// A sample counts as quiet below these loads. The limits and the percentile are
// heuristics, not measured constants.
const (
	quietCPU    = 15.0 // percent of all processors
	quietGPU    = 10.0 // summed GPU engine percentage points
	quietWarmup = 15
	quietWindow = 600
)

// baseline estimates a component's idle power from quiet samples. It is used
// until the user sets a value, and only ever moves down so that a busy start is
// corrected by the first calmer period.
type baseline struct {
	samples []float64
	w       *float64
}

func (b *baseline) observe(w float64) {
	b.samples = append(b.samples, w)
	if len(b.samples) > quietWindow {
		b.samples = b.samples[1:]
	}
	if len(b.samples) < quietWarmup {
		return
	}
	sorted := slices.Clone(b.samples)
	slices.Sort(sorted)
	if low := sorted[len(sorted)/5]; b.w == nil || low < *b.w {
		b.w = number(low)
	}
}

type baselines struct{ cpu, gpu baseline }

// idleFor returns the value in use and whether it was estimated.
func idleFor(set *float64, auto baseline) (*float64, bool) {
	if set != nil {
		return set, false
	}
	return auto.w, auto.w != nil
}
