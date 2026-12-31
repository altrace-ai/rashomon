package main

import (
	"math/rand"
	"slices"
)

// bootstrapResamples is how many resamples PairedBootstrapCI draws.
const bootstrapResamples = 2000

// percentile is the p-th percentile (0 to 100) of xs, interpolated between the
// two nearest ranks, and 0 where there are none: a caller for whom no data is
// not a zero asks len first.
func percentile(xs []float64, p float64) float64 {
	if len(xs) == 0 {
		return 0
	}
	sorted := slices.Sorted(slices.Values(xs))
	at := p / 100 * float64(len(sorted)-1)
	low := int(at)
	if low+1 >= len(sorted) {
		return sorted[len(sorted)-1]
	}
	return sorted[low] + (at-float64(low))*(sorted[low+1]-sorted[low])
}

func median(xs []float64) float64 { return percentile(xs, 50) }

func mean(xs []float64) float64 {
	if len(xs) == 0 {
		return 0
	}
	sum := 0.0
	for _, x := range xs {
		sum += x
	}
	return sum / float64(len(xs))
}

// Interval is a statistic of paired differences and its 95% confidence interval.
type Interval struct {
	Pairs    int     `json:"pairs"`
	Estimate float64 `json:"estimate"`
	Low      float64 `json:"ci95_low"`
	High     float64 `json:"ci95_high"`
}

// PairedBootstrapCI is the percentile bootstrap of stat over diffs, one
// difference (arm B minus arm A) for each pair. Whole pairs are resampled, so
// what the two arms of a pair share stays shared. One seed gives one interval.
func PairedBootstrapCI(diffs []float64, stat func([]float64) float64, seed int64) Interval {
	iv := Interval{Pairs: len(diffs)}
	if len(diffs) == 0 {
		return iv
	}
	rng := rand.New(rand.NewSource(seed))
	draw, stats := make([]float64, len(diffs)), make([]float64, bootstrapResamples)
	for i := range stats {
		for j := range draw {
			draw[j] = diffs[rng.Intn(len(diffs))]
		}
		stats[i] = stat(draw)
	}
	iv.Estimate, iv.Low, iv.High = stat(diffs), percentile(stats, 2.5), percentile(stats, 97.5)
	return iv
}
