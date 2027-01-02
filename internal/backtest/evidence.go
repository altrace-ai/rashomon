package backtest

import (
	"fmt"
	"math"

	"github.com/altrace-ai/rashomon/v2/internal/spec/compile"
)

// Epistemic evidence statuses for spec backtest results (Audit 5B).
const (
	EvidenceReplayBacked    = "replay_backed"
	EvidenceNoEvidence      = "no_evidence"
	EvidenceUnmatchedTarget = "unmatched_target"
	EvidenceConflict        = "conflict"
	// EvidenceInsufficientControls is a candidate that stopped its failure
	// with no clean session replayed, so nothing shows it spares good work.
	EvidenceInsufficientControls = "insufficient_clean_controls"
)

// EvidenceAssessment is the epistemic status and one-sided 95% Clopper-Pearson
// upper bound on the false-positive rate derived from a ReplayScore.
type EvidenceAssessment struct {
	Status     string
	UpperFPR95 float64
}

// AssessEvidence classifies score into its epistemic status and computes the
// one-sided 95% Clopper-Pearson upper FPR bound over clean sessions.
func AssessEvidence(score compile.ReplayScore) EvidenceAssessment {
	return EvidenceAssessment{
		Status:     evidenceStatus(score),
		UpperFPR95: UpperFPR95(score.FalseBlocks, score.CleanSessions),
	}
}

func evidenceStatus(score compile.ReplayScore) string {
	switch {
	case score.FalseBlocks > 0:
		return EvidenceConflict
	case score.TrueHits >= 1 && score.CleanSessions == 0:
		return EvidenceInsufficientControls
	case score.TrueHits >= 1:
		return EvidenceReplayBacked
	case score.TargetSessions >= 1:
		return EvidenceUnmatchedTarget
	case score.CleanSessions == 0:
		return EvidenceNoEvidence
	default:
		return EvidenceUnmatchedTarget
	}
}

// UpperFPR95 returns the exact one-sided 95% Clopper-Pearson upper confidence
// bound on the false-positive rate given falseBlocks out of cleanSessions:
//   - 1.0 when cleanSessions <= 0 or falseBlocks >= cleanSessions
//   - 1 - 0.05^(1/cleanSessions) when falseBlocks == 0 and cleanSessions > 0
//   - exact binomial inversion of P(X <= falseBlocks | n=cleanSessions, p) = 0.05 otherwise
func UpperFPR95(falseBlocks, cleanSessions int) float64 {
	if cleanSessions <= 0 || falseBlocks >= cleanSessions {
		return 1.0
	}
	if falseBlocks <= 0 {
		return 1.0 - math.Pow(0.05, 1.0/float64(cleanSessions))
	}
	lo := float64(falseBlocks) / float64(cleanSessions)
	hi := 1.0
	for range 64 {
		mid := 0.5 * (lo + hi)
		if binomCDF(falseBlocks, cleanSessions, mid) > 0.05 {
			lo = mid
		} else {
			hi = mid
		}
	}
	return 0.5 * (lo + hi)
}

// MatureCleanSessions is how many clean sessions with no false block hold the
// upper bound (UpperFPR95) under 10%.
const MatureCleanSessions = 30

// FormatSampleMaturity says how much a count of false blocks over cleanSessions
// is worth, for the line beside the upper bound.
func FormatSampleMaturity(falseBlocks, cleanSessions int) string {
	switch {
	case cleanSessions <= 0:
		return fmt.Sprintf("0 / 0 false blocks (cold-start: n=0/%d clean sessions; no clean replay history yet)", MatureCleanSessions)
	case falseBlocks > 0:
		return fmt.Sprintf("%d / %d false blocks (conflict observed on clean history)", falseBlocks, cleanSessions)
	case cleanSessions < MatureCleanSessions:
		return fmt.Sprintf("0 / %d false blocks (gathering statistical power: n=%d/%d clean sessions for <10%% 95%%-CI)",
			cleanSessions, cleanSessions, MatureCleanSessions)
	}
	return fmt.Sprintf("0 / %d false blocks (statistically mature: n=%d/>=%d clean sessions, <10%% 95%%-CI)",
		cleanSessions, cleanSessions, MatureCleanSessions)
}

// binomCDF returns P(X <= k) for X ~ Binomial(n, p), computed in log-space to
// avoid overflow/underflow for larger session counts.
func binomCDF(k, n int, p float64) float64 {
	if p <= 0 {
		return 1.0
	}
	if p >= 1 {
		if k >= n {
			return 1.0
		}
		return 0.0
	}
	lgN, _ := math.Lgamma(float64(n + 1))
	logP := math.Log(p)
	logQ := math.Log1p(-p)
	sum := 0.0
	for i := 0; i <= k; i++ {
		lgI, _ := math.Lgamma(float64(i + 1))
		lgNI, _ := math.Lgamma(float64(n - i + 1))
		logTerm := lgN - lgI - lgNI + float64(i)*logP + float64(n-i)*logQ
		sum += math.Exp(logTerm)
	}
	return min(sum, 1.0)
}
