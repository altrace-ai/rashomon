package main

import (
	"errors"
	"fmt"
	"io/fs"

	"github.com/altrace-ai/rashomon/v2/internal/backtest"
	"github.com/altrace-ai/rashomon/v2/internal/spec"
	"github.com/altrace-ai/rashomon/v2/internal/spec/compile"
)

// specBacktestDoc is `rashomon spec backtest --json`, extended with the
// epistemic evidence status and one-sided 95% Clopper-Pearson upper FPR bound.
type specBacktestDoc struct {
	FalseBlocks    int     `json:"false_blocks"`
	TrueHits       int     `json:"true_hits"`
	TargetSessions int     `json:"target_sessions,omitempty"`
	CleanSessions  int     `json:"clean_sessions"`
	Passed         bool    `json:"passed"`
	EvidenceStatus string  `json:"evidence_status"`
	UpperFPR95     float64 `json:"upper_fpr_95"`
}

// buildBacktestDoc converts a ReplayScore and promotion verdict into the JSON
// document emitted by `rashomon spec backtest --json`.
func buildBacktestDoc(score compile.ReplayScore, ok bool) specBacktestDoc {
	a := backtest.AssessEvidence(score)
	return specBacktestDoc{
		FalseBlocks:    score.FalseBlocks,
		TrueHits:       score.TrueHits,
		TargetSessions: score.TargetSessions,
		CleanSessions:  score.CleanSessions,
		Passed:         ok,
		EvidenceStatus: a.Status,
		UpperFPR95:     a.UpperFPR95,
	}
}

// formatBacktestLine formats the single-line summary for `rashomon spec backtest`.
func formatBacktestLine(path string, totalSessions int, doc specBacktestDoc) string {
	return fmt.Sprintf("%s: replayed over %d recorded sessions; it stops %d of %d clean ones, and %d with the failure it is for [evidence_status=%s, upper_fpr_95=%.3f]\n",
		shown(path), totalSessions, doc.FalseBlocks, doc.CleanSessions, doc.TrueHits, doc.EvidenceStatus, doc.UpperFPR95)
}

// readSpecFile is the spec file at path, parsed. Its errors name the path as
// it may print, not as the file system's error spells it.
func readSpecFile(path string) (*spec.File, error) {
	data, err := spec.OSFS{}.ReadFile(path)
	if err != nil {
		if pe := (*fs.PathError)(nil); errors.As(err, &pe) {
			err = pe.Err
		}
		return nil, fmt.Errorf("%s: %w", shown(path), err)
	}
	f, _, err := spec.Parse(data)
	if err != nil {
		return nil, fmt.Errorf("%s: %w", shown(path), err)
	}
	return f, nil
}

// gateOrigin is the origin the spec at path is held to: the first mined one
// among its gates and rules, which must hit its target failure (Q1: TrueHits >= 1,
// so 0 sessions fails). A proactive author-declared spec, a team pack's and the
// local spec need only stop no clean session (FalseBlocks == 0).
func gateOrigin(path string, f *spec.File) *spec.RuleOrigin {
	if !spec.IsLocalPath(path) {
		for _, g := range f.Gates {
			if g.Origin.Mined() {
				return g.Origin
			}
		}
		for _, r := range f.Rules {
			if r.Origin.Mined() {
				return r.Origin
			}
		}
	}
	return &spec.RuleOrigin{SourceKind: spec.OriginTeamPack}
}
