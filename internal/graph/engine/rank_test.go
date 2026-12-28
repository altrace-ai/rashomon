package engine

import (
	"testing"

	"github.com/altrace-ai/rashomon/v2/internal/graph"
)

// TestIsKnowledge_EveryJudgmentKind (W-M1.6): the seven row kinds of the
// knowledge schema are knowledge to Scope and Rank, so a flow or an
// objective never seeds a traversal; a structure kind is not.
func TestIsKnowledge_EveryJudgmentKind(t *testing.T) {
	for _, k := range []string{"lesson", "decision", "incident", "convention", "exception", "flow", "objective"} {
		if !IsKnowledge(k) {
			t.Errorf("IsKnowledge(%q) = false", k)
		}
	}
	for _, k := range []string{"sym", "file", "unit", "repo", "tbl", "contract", ""} {
		if IsKnowledge(k) {
			t.Errorf("IsKnowledge(%q) = true", k)
		}
	}
}

// TestRank_TheInterceptIsWeighedByTheRole: the intercept is in the sum before
// the role weighs it. A test at the seed is closer than the production file
// three steps off and leads it with no intercept; the base rate a fit found
// puts production first, since the test keeps only its share of it. Below zero
// the role divides, so production leads there too. Small weights below zero
// change neither. Break: leave the intercept out, add it after the role's
// weight, or multiply a loss by the role.
func TestRank_TheInterceptIsWeighedByTheRole(t *testing.T) {
	prod, test := graph.FileID("web/app.x"), graph.FileID("web/tests/app.x")
	for name, c := range map[string]struct {
		w              RankWeights
		first          graph.ID
		atProd, atTest float64
	}{
		"no intercept":               {RankWeights{W: [5]float64{1}}, test, 0.25, 1 * weightTest},
		"above zero":                 {RankWeights{W: [5]float64{1}, B: 2}, prod, 2.25, 3 * weightTest},
		"above zero, weights below":  {RankWeights{W: [5]float64{-0.1, -0.1}, B: 2}, prod, 1.875, 1.8 * weightTest},
		"below zero":                 {RankWeights{W: [5]float64{1}, B: -3}, prod, -2.75, -2 / weightTest},
		"below zero, weights below":  {RankWeights{W: [5]float64{-0.1}, B: -1}, prod, -1.025, -1.1 / weightTest},
		"the weights take it to one": {RankWeights{W: [5]float64{0, 3}, B: -2}, prod, 1, weightTest},
	} {
		cands := ranked(newFx(), map[graph.ID]int{prod: 3, test: 0}, nil, inReach, &c.w)
		if len(cands) != 2 || cands[0].ID != c.first {
			t.Errorf("%s: %+v, want %s first", name, cands, c.first)
			continue
		}
		at := map[graph.ID]float64{cands[0].ID: cands[0].Score, cands[1].ID: cands[1].Score}
		if !near(at[prod], c.atProd) || !near(at[test], c.atTest) {
			t.Errorf("%s: scores %v, want production at %v and the test at %v", name, at, c.atProd, c.atTest)
		}
	}
}
