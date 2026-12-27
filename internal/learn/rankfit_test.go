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
// decides the label, evidence gets its true slope and every other weight is
// near zero. With no intercept, authority and closeness, which are never
// near zero, take the base rate as their weight.
func TestRank12_FitKeepsTheBaseRateOutOfTheWeights(t *testing.T) {
	w, err := FitRank(interceptRows(), RankRidge)
	if err != nil {
		t.Fatal(err)
	}
	if math.Abs(w[2]-2.0/3) > 0.001 {
		t.Errorf("evidence weight %v, want the slope 2/3", w[2])
	}
	for _, i := range [...]int{0, 1, 3, 4} {
		if math.Abs(w[i]) > 1e-9 {
			t.Errorf("weight %d = %v of a feature that predicts nothing", i, w[i])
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
		if w[i] != 0 {
			t.Errorf("weight %d = %v of a constant feature", i, w[i])
		}
	}
	if !(w[2] > 0.9) {
		t.Errorf("evidence weight %v", w[2])
	}
}

// TestRank12_TwoRowsFit: the smallest fit there is, one row of each label.
// Their one difference, d in evidence, gives d/2 / (d*d/2 + lambda).
func TestRank12_TwoRowsFit(t *testing.T) {
	rows := []RankRow{rankRow("a", 1, 0, 0, "earned", 0, 0), rankRow("b", 1, 0, 1, "earned", 0, 1)}
	w, err := FitRank(rows, RankRidge)
	if err != nil {
		t.Fatal(err)
	}
	want := RankWeights{0, 0, 0.5 / (0.5 + RankRidge), 0, 0}
	for i := range w {
		if math.Abs(w[i]-want[i]) > 1e-12 {
			t.Errorf("weights %v, want %v", w, want)
			break
		}
	}
}

// TestRank12_AFitOfNothingIsRefused: rows of one label say nothing about
// what makes a fact needed, and rows alike in every feature say nothing
// about which fact it is.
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
}

// TestRank12_AConstantAddedToEveryScoreKeepsTheBrief: why the intercept is
// not kept. Rows alike in authority get the same amount from its weight,
// and the brief's lines and their order do not move with it.
func TestRank12_AConstantAddedToEveryScoreKeepsTheBrief(t *testing.T) {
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
		moved[3] += c
		if got := brief(moved); got != want {
			t.Errorf("with %v added to every score the brief is %q, was %q", 0.7*c, got, want)
		}
	}
}
