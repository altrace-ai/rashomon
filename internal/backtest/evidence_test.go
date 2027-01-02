package backtest

import (
	"math"
	"testing"

	"github.com/altrace-ai/rashomon/v2/internal/spec/compile"
)

func TestAssessEvidence_TriStateAndConflict(t *testing.T) {
	cases := []struct {
		name       string
		score      compile.ReplayScore
		wantStatus string
		wantFPR    float64
	}{
		{
			name:       "no evidence cold start",
			score:      compile.ReplayScore{TrueHits: 0, FalseBlocks: 0, CleanSessions: 0},
			wantStatus: EvidenceNoEvidence,
			wantFPR:    1.0,
		},
		{
			name:       "unmatched target",
			score:      compile.ReplayScore{TrueHits: 0, FalseBlocks: 0, CleanSessions: 5},
			wantStatus: EvidenceUnmatchedTarget,
			wantFPR:    1.0 - math.Pow(0.05, 1.0/5.0),
		},
		{
			name:       "replay backed",
			score:      compile.ReplayScore{TrueHits: 2, FalseBlocks: 0, CleanSessions: 10},
			wantStatus: EvidenceReplayBacked,
			wantFPR:    1.0 - math.Pow(0.05, 1.0/10.0),
		},
		{
			name:       "target replayed and missed with zero clean sessions",
			score:      compile.ReplayScore{TrueHits: 0, TargetSessions: 1, FalseBlocks: 0, CleanSessions: 0},
			wantStatus: EvidenceUnmatchedTarget,
			wantFPR:    1.0,
		},
		{
			name:       "target hit with no clean control",
			score:      compile.ReplayScore{TrueHits: 1, TargetSessions: 1, FalseBlocks: 0, CleanSessions: 0},
			wantStatus: EvidenceInsufficientControls,
			wantFPR:    1.0,
		},
		{
			name:       "conflict all blocked",
			score:      compile.ReplayScore{TrueHits: 1, FalseBlocks: 3, CleanSessions: 3},
			wantStatus: EvidenceConflict,
			wantFPR:    1.0,
		},
		{
			name:       "conflict partial",
			score:      compile.ReplayScore{TrueHits: 1, FalseBlocks: 1, CleanSessions: 10},
			wantStatus: EvidenceConflict,
			wantFPR:    UpperFPR95(1, 10),
		},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			got := AssessEvidence(tc.score)
			if got.Status != tc.wantStatus {
				t.Errorf("status = %q, want %q", got.Status, tc.wantStatus)
			}
			if math.Abs(got.UpperFPR95-tc.wantFPR) > 1e-12 {
				t.Errorf("upper_fpr_95 = %.12f, want %.12f", got.UpperFPR95, tc.wantFPR)
			}
		})
	}
}

func TestUpperFPR95_ClopperPearsonValues(t *testing.T) {
	for _, n := range []int{1, 2, 5, 10, 29, 59} {
		want := 1.0 - math.Pow(0.05, 1.0/float64(n))
		got := UpperFPR95(0, n)
		if math.Abs(got-want) > 1e-12 {
			t.Errorf("UpperFPR95(0, %d) = %.12f, want %.12f", n, got, want)
		}
	}
	if got := UpperFPR95(0, 59); got >= 0.05 || got < 0.049 {
		t.Errorf("UpperFPR95(0, 59) = %.6f, want in [0.049, 0.05)", got)
	}
	for _, pair := range [][2]int{{1, 5}, {1, 10}, {2, 20}, {3, 10}} {
		k, n := pair[0], pair[1]
		p := UpperFPR95(k, n)
		if p <= float64(k)/float64(n) || p >= 1.0 {
			t.Fatalf("UpperFPR95(%d, %d) = %.6f out of (k/n, 1)", k, n, p)
		}
		if cdf := binomCDF(k, n, p); math.Abs(cdf-0.05) > 1e-9 {
			t.Errorf("binomCDF(%d, %d, %.9f) = %.12f, want 0.05", k, n, p, cdf)
		}
	}
}
