package main

import (
	"maps"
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
	// Status is statusNotMeasured where there was nothing to measure, and the
	// numbers above are then no result.
	Status string `json:"status,omitempty"`
}

// ClusterBootstrapCI is the percentile bootstrap of stat over clusters of
// differences, one cluster for each bug. Whole clusters are resampled, so the
// repetitions of a bug are not taken for independent draws. Keys are read in
// sorted order, so one seed gives one interval; empty clusters are left out.
// Pairs is the number of differences.
func ClusterBootstrapCI(clusters map[string][]float64, stat func([]float64) float64, seed int64) Interval {
	var groups [][]float64
	var all []float64
	for _, key := range slices.Sorted(maps.Keys(clusters)) {
		if len(clusters[key]) > 0 {
			groups = append(groups, clusters[key])
			all = append(all, clusters[key]...)
		}
	}
	iv := Interval{Pairs: len(all)}
	if len(all) == 0 {
		iv.Status = statusNotMeasured
		return iv
	}
	iv.Estimate = stat(all)
	rng := rand.New(rand.NewSource(seed))
	stats := make([]float64, bootstrapResamples)
	var draw []float64
	for i := range stats {
		draw = draw[:0]
		for range groups {
			draw = append(draw, groups[rng.Intn(len(groups))]...)
		}
		stats[i] = stat(draw)
	}
	iv.Low, iv.High = percentile(stats, 2.5), percentile(stats, 97.5)
	return iv
}

// PairedBootstrapCI is the percentile bootstrap of stat over diffs, one
// difference (arm B minus arm A) for each pair. Whole pairs are resampled, so
// what the two arms of a pair share stays shared. One seed gives one interval.
func PairedBootstrapCI(diffs []float64, stat func([]float64) float64, seed int64) Interval {
	iv := Interval{Pairs: len(diffs)}
	if len(diffs) == 0 {
		iv.Status = statusNotMeasured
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
