package learn

import (
	"math"
	"strconv"
	"strings"
	"testing"
)

// interceptRows is every combination of the features' values, each six
// times, with the label decided by evidence alone over a base rate: of the
// six rows at evidence level i of 0..4, i+1 are needed, so the share needed
// is 1/6 + (2/3)*evidence. The other features are spread evenly over every
// label, so they predict nothing.
func interceptRows() []RankRow {
	var rows []RankRow
	for hops := 0; hops < 4; hops++ {
		for _, age := range [...]float64{0, 30, 90} {
			for i := 0; i < 5; i++ {
				for _, auth := range [...]string{"declared", "earned", "inferred"} {
					for _, useful := range [...]float64{0, 0.5, 1} {
						for k := 0; k < 6; k++ {
							label := 0
							if k <= i {
								label = 1
							}
							rows = append(rows, rankRow(strconv.Itoa(len(rows)), hops, age, float64(i)/4, auth, useful, label))
						}
					}
				}
			}
		}
	}
	return rows
}

// TestRank12_FitKeepsTheBaseRateOutOfTheWeights: where evidence alone
// decides the label, evidence gets its true slope, every other weight is
// near zero and the base rate is the intercept. With no intercept, authority
// and closeness, which are never near zero, take the base rate as their
// weight.
func TestRank12_FitKeepsTheBaseRateOutOfTheWeights(t *testing.T) {
	w, err := FitRank(interceptRows(), RankRidge)
	if err != nil {
		t.Fatal(err)
	}
	if math.Abs(w.W[2]-2.0/3) > 0.001 || math.Abs(w.B-1.0/6) > 0.001 {
		t.Errorf("evidence weight %v and intercept %v, want the slope 2/3 and the base rate 1/6", w.W[2], w.B)
	}
	for _, i := range [...]int{0, 1, 3, 4} {
		if math.Abs(w.W[i]) > 1e-9 {
			t.Errorf("weight %d = %v of a feature that predicts nothing", i, w.W[i])
		}
	}
}

// solveSix is the solution of a 6 by 6 system given with its right side, by
// Gauss-Jordan elimination on the largest pivot.
func solveSix(t *testing.T, a [6][7]float64) (x [6]float64) {
	t.Helper()
	for c := range a {
		p := c
		for r := c; r < 6; r++ {
			if math.Abs(a[r][c]) > math.Abs(a[p][c]) {
				p = r
			}
		}
		a[c], a[p] = a[p], a[c]
		if a[c][c] == 0 {
			t.Fatal("premise: the system is singular")
		}
		for r := range a {
			if r == c {
				continue
			}
			k := a[r][c] / a[c][c]
			for j := range a[r] {
				a[r][j] -= k * a[c][j]
			}
		}
	}
	for i := range x {
		x[i] = a[i][6] / a[i][i]
	}
	return x
}

// TestRank12_TheFitIsTheSixUnknownOne: the fit is ridge least squares over the
// five features and a column of ones the ridge leaves alone. Solved whole, as
// six equations with nothing measured from a mean, that gives the same five
// weights and the same intercept. Break: penalise the intercept, or take it
// from the wrong mean.
func TestRank12_TheFitIsTheSixUnknownOne(t *testing.T) {
	var rows []RankRow
	for i := 0; i < 60; i++ {
		label := 0
		if i*i%7 < 3 {
			label = 1
		}
		rows = append(rows, rankRow(strconv.Itoa(i), i%5, float64(i*13%97), float64(i*7%11)/10,
			[]string{"declared", "earned", "inferred"}[i*5%3], float64(i%7)/6, label))
	}
	for _, lambda := range [...]float64{RankRidge, 0.01, 3} {
		var a [6][7]float64
		for _, r := range rows {
			x := [6]float64{1}
			f := r.Features()
			copy(x[1:], f[:])
			for i := range x {
				for j := range x {
					a[i][j] += x[i] * x[j]
				}
				a[i][6] += x[i] * float64(r.Label)
			}
		}
		for i := 1; i < 6; i++ {
			a[i][i] += lambda
		}
		want := solveSix(t, a)
		w, err := FitRank(rows, lambda)
		if err != nil {
			t.Fatal(err)
		}
		got := [6]float64{w.B, w.W[0], w.W[1], w.W[2], w.W[3], w.W[4]}
		for i := range want {
			if math.Abs(got[i]-want[i]) > 1e-11 {
				t.Errorf("lambda %v: intercept and weights %v, want %v", lambda, got, want)
				break
			}
		}
	}
}

// TestRank12_AFeatureThatNeverChangesGetsNoWeight: a constant column is the
// intercept's twin. The ridge on the features alone keeps the system
// solvable, and the column's weight is exactly zero, at a value (inferred,
// 0.3) whose mean in floating point need not be itself.
func TestRank12_AFeatureThatNeverChangesGetsNoWeight(t *testing.T) {
	var rows []RankRow
	for i := 0; i < 7; i++ {
		rows = append(rows, rankRow(strconv.Itoa(i), 2, 45, float64(i%2), "inferred", 0.1, i%2))
	}
	w, err := FitRank(rows, RankRidge)
	if err != nil {
		t.Fatal(err)
	}
	for _, i := range [...]int{0, 1, 3, 4} {
		if w.W[i] != 0 {
			t.Errorf("weight %d = %v of a constant feature", i, w.W[i])
		}
	}
	if !(w.W[2] > 0.9) {
		t.Errorf("evidence weight %v", w.W[2])
	}
}

// TestRank12_TwoRowsFit: the smallest fit there is, one row of each label.
// Their one difference, d in evidence, gives d/2 / (d*d/2 + lambda), and the
// line goes through the mean row at the mean label.
func TestRank12_TwoRowsFit(t *testing.T) {
	rows := []RankRow{rankRow("a", 1, 0, 0, "earned", 0, 0), rankRow("b", 1, 0, 1, "earned", 0, 1)}
	w, err := FitRank(rows, RankRidge)
	if err != nil {
		t.Fatal(err)
	}
	slope := 0.5 / (0.5 + RankRidge)
	want := RankWeights{W: [RankFeatures]float64{2: slope}, B: 0.5 - slope/2}
	for i := range w.W {
		if math.Abs(w.W[i]-want.W[i]) > 1e-12 || math.Abs(w.B-want.B) > 1e-12 {
			t.Errorf("weights %v, want %v", w, want)
			break
		}
	}
}

// TestRank12_AFitOfNothingIsRefused: rows of one label say nothing about
// what makes a fact needed, rows alike in every feature say nothing about
// which fact it is, and features spread evenly over both labels fit weights
// that are only rounding.
func TestRank12_AFitOfNothingIsRefused(t *testing.T) {
	a, b := rankRow("a", 0, 0, 0, "declared", 0, 0), rankRow("b", 3, 90, 1, "inferred", 1, 0)
	refused := func(want string, rows ...RankRow) {
		t.Helper()
		w, err := FitRank(rows, RankRidge)
		if err == nil || !strings.Contains(err.Error(), want) || w != (RankWeights{}) {
			t.Errorf("%+v: weights %v, err %v; want %q", rows, w, err, want)
		}
	}
	refused("every row is labelled 0", a, b)
	refused("every row is labelled 0", a)
	a.Label, b.Label = 1, 1
	refused("every row is labelled 1", a, b)
	c := a
	c.ID, c.Label = "c", 0
	refused("no feature differs between rows", a, c)
	var even []RankRow
	for i := 0; i < 12; i++ {
		even = append(even, rankRow(strconv.Itoa(i), i/2%3, float64(i/2%3)*30, float64(i/2%3)/3, "earned", 0.1*float64(i/2%3), i%2))
	}
	refused("the features do not separate the labels", even...)
}

// TestRank12_TheInterceptMovesEveryScoreAlike: under Score the intercept is
// the same for every row, so the brief's lines and their order do not move
// with it, and each score does.
func TestRank12_TheInterceptMovesEveryScoreAlike(t *testing.T) {
	var rows []RankRow
	for i := 0; i < 9; i++ {
		rows = append(rows, rankRow(strconv.Itoa(i), i%3, float64(i*11%40), float64(i%4)/3, "earned", float64(i%2), 0))
	}
	brief := func(w RankWeights) string {
		var ids []string
		for _, r := range SelectBrief(RankRows(rows, w)) {
			ids = append(ids, r.ID)
		}
		return strings.Join(ids, " ")
	}
	w := DefaultRankWeights()
	want := brief(w)
	for _, c := range [...]float64{-8, 8} {
		moved := w
		moved.B += c
		if got := brief(moved); got != want {
			t.Errorf("with %v added to every score the brief is %q, was %q", c, got, want)
		}
		if got := moved.Score(rows[0]) - w.Score(rows[0]); math.Abs(got-c) > 1e-12 {
			t.Errorf("an intercept of %v moved a score by %v", c, got)
		}
	}
}

// TestRank12_AWeightsFileOfEitherVersionReads: version 1 held five weights and
// no intercept, which is 0; version 2 holds one, under the same bounds. A file
// that says one version and holds the other's numbers is refused.
func TestRank12_AWeightsFileOfEitherVersionReads(t *testing.T) {
	five := [RankFeatures]float64{1, 2, 3, 4, 5}
	for text, want := range map[string]RankWeights{
		`{"v":1,"w":[1,2,3,4,5]}`:                {W: five},
		`{"v":2,"w":[1,2,3,4,5],"b":0}`:          {W: five},
		`{"v":2,"w":[1,2,3,4,5],"b":-0.25}`:      {W: five, B: -0.25},
		`{"v":2,"w":[1,2,3,4,5],"b":1000000}`:    {W: five, B: 1e6},
		`{"v":2,"w":[1,2,3,4,5],"b":-1000000.0}`: {W: five, B: -1e6},
	} {
		if w, err := ParseRankWeights([]byte(text)); err != nil || w != want {
			t.Errorf("%s reads as %v, %v; want %v", text, w, err, want)
		}
	}
	for _, text := range []string{
		`{"v":2,"w":[1,2,3,4,5]}`, `{"v":2,"w":[1,2,3,4,5],"b":null}`, `{"v":1,"w":[1,2,3,4,5],"b":0}`, `{"v":3,"w":[1,2,3,4,5],"b":0}`,
		`{"v":2,"w":[1,2,3,4],"b":0}`, `{"v":2,"w":[1,2,3,4,5],"b":1000001}`, `{"v":2,"w":[1,2,3,4,5],"b":-1000001}`,
		`{"v":2,"w":[1,2,3,4,5],"b":"0"}`,
	} {
		if w, err := ParseRankWeights([]byte(text)); err == nil || w != (RankWeights{}) {
			t.Errorf("%s was read as %v, %v", text, w, err)
		}
	}
	if err := WriteRankWeightsTo(t.TempDir()+"/w.json", RankWeights{B: math.NaN()}); err == nil {
		t.Error("an intercept that is no number was written")
	}
}
