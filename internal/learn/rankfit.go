package learn

import (
	"errors"
	"fmt"
	"math"
	"slices"
)

// RankRidge is the ridge penalty of the fit: it keeps the system solvable and
// the weights small where rows are few or two features move together.
const RankRidge = 0.1

// rankNoWeight is the size under which a fitted weight is rounding and not a
// weight.
const rankNoWeight = 1e-9

// FitRank fits the weights by ridge-regularised least squares over labelled
// rows (Label 1: the fact was later needed), with an intercept the ridge does
// not penalise, so that a feature that is never near zero does not take the
// base rate as its weight. It solves (X'X + lambda I) w = X'y over features
// measured from their means, which is that fit with the intercept solved out,
// by Gaussian elimination with partial pivoting; the intercept is then what
// takes the mean row to the mean label. It is kept: it orders no two rows
// under Score, and the prompt brief keeps a share of a test's or a document's
// score (engine's weighRole), so there it counts between those and other
// code. No randomness: the same rows give the same weights.
//
// Rows of one label, alike in every feature, or whose features do not go with
// the label are refused: there is nothing in them to fit.
func FitRank(rows []RankRow, lambda float64) (RankWeights, error) {
	var w RankWeights
	if len(rows) == 0 {
		return w, errors.New("learn: no labelled rows to fit")
	}
	if !(lambda > 0) || math.IsInf(lambda, 0) {
		return w, errors.New("learn: the ridge penalty must be positive")
	}
	if !slices.ContainsFunc(rows, func(r RankRow) bool { return r.Label != rows[0].Label }) {
		return w, fmt.Errorf("learn: every row is labelled %d; a fit needs rows labelled 0 and 1", rows[0].Label)
	}
	mean, varies := rankMeans(rows)
	if !varies {
		return w, errors.New("learn: no feature differs between rows, so there is nothing to fit")
	}
	first := rows[0].Features()
	labels := 0.0
	var a [RankFeatures][RankFeatures + 1]float64
	for _, r := range rows {
		f := r.Features()
		for i := range f {
			f[i] = f[i] - first[i] - mean[i]
		}
		for i := range f {
			for j := range f {
				a[i][j] += f[i] * f[j]
			}
			a[i][RankFeatures] += f[i] * float64(r.Label)
		}
		labels += float64(r.Label)
	}
	for i := range a {
		a[i][i] += lambda
	}
	w, err := solveRank(a)
	if err != nil {
		return RankWeights{}, err
	}
	if !slices.ContainsFunc(w.W[:], func(x float64) bool { return math.Abs(x) >= rankNoWeight }) {
		return RankWeights{}, errors.New("learn: the features do not separate the labels, so there is nothing to fit")
	}
	w.B = labels / float64(len(rows))
	for i := range w.W {
		w.B -= w.W[i] * (first[i] + mean[i])
	}
	if outOfRange(w.B) {
		return RankWeights{}, errors.New("learn: the fit is out of range")
	}
	return w, nil
}

// rankMeans is each feature's mean, measured from the first row's value so
// that a feature no row changes is exactly zero away from it and gets a
// weight of exactly zero, and whether any feature of any row differs.
func rankMeans(rows []RankRow) (mean [RankFeatures]float64, varies bool) {
	first := rows[0].Features()
	for _, r := range rows {
		f := r.Features()
		for i := range f {
			d := f[i] - first[i]
			mean[i] += d
			varies = varies || d != 0
		}
	}
	for i := range mean {
		mean[i] /= float64(len(rows))
	}
	return mean, varies
}

// solveRank is Gaussian elimination with partial pivoting on the augmented
// matrix, then back substitution. It gives the weights and no intercept.
func solveRank(a [RankFeatures][RankFeatures + 1]float64) (RankWeights, error) {
	var w RankWeights
	const n = RankFeatures
	for c := 0; c < n; c++ {
		p := c
		for r := c + 1; r < n; r++ {
			if math.Abs(a[r][c]) > math.Abs(a[p][c]) {
				p = r
			}
		}
		if math.Abs(a[p][c]) < 1e-12 {
			return w, errors.New("learn: the fit is singular")
		}
		a[c], a[p] = a[p], a[c]
		for r := c + 1; r < n; r++ {
			k := a[r][c] / a[c][c]
			for j := c; j <= n; j++ {
				a[r][j] -= k * a[c][j]
			}
		}
	}
	for i := n - 1; i >= 0; i-- {
		s := a[i][n]
		for j := i + 1; j < n; j++ {
			s -= a[i][j] * w.W[j]
		}
		w.W[i] = s / a[i][i]
		if outOfRange(w.W[i]) {
			return RankWeights{}, errors.New("learn: the fit is out of range")
		}
	}
	return w, nil
}
