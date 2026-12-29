package main

import (
	"slices"

	"github.com/altrace-ai/rashomon/v2/internal/steer/render/slot"
	"github.com/altrace-ai/rashomon/v2/internal/verify"
)

// healVector is the structured Kitchen-Pass self-healing Stop signal derived
// from a verify.ContinueCause and StopView. Model-facing remediation uses typed
// slot fields (Gate, Rule, FailingTarget, TestedUnits, ImpactedUnits,
// UntestedSample) through ContinueCause.FindingWithHeal under STR-14 templates;
// RewardPenalty is retained solely for offline RLVR scorecard / JSON analysis
// and is never rendered to model-facing text.
type healVector struct {
	Kind           string      `json:"kind"`
	Target         string      `json:"target,omitempty"`
	Action         string      `json:"action"`
	NextCommand    string      `json:"next_command,omitempty"`
	Gate           slot.Gate   `json:"gate,omitempty"`
	Rule           slot.RuleID `json:"rule,omitempty"`
	FailingTarget  slot.Path   `json:"failing_target,omitempty"`
	TestedUnits    int         `json:"tested_units,omitempty"`
	ImpactedUnits  int         `json:"impacted_units,omitempty"`
	UntestedSample slot.Path   `json:"untested_sample,omitempty"`
	ExitCode       *int        `json:"exit_code,omitempty"`
	Seqs           []int64     `json:"seqs,omitempty"`
	RewardPenalty  float64     `json:"reward_penalty"`
}

// buildHealVector translates a verify.ContinueCause (and optional StopView)
// into a structured self-healing remediation vector.
func buildHealVector(cause verify.ContinueCause, views ...verify.StopView) healVector {
	if cause.Kind == "" {
		return healVector{}
	}
	v := healVector{
		Kind: string(cause.Kind),
		Seqs: slices.Clone(cause.Seqs),
	}
	if cause.Exit != nil {
		code := *cause.Exit
		v.ExitCode = &code
	}
	if cause.Gate != "" {
		v.Target = cause.Gate
		if g := slot.Gate(cause.Gate); g.Validate() == nil {
			v.Gate = g
		}
	} else if cause.RuleID != "" {
		v.Target = string(cause.RuleID)
		v.Rule = cause.RuleID
	}
	switch cause.Kind {
	case verify.ContinueFailed:
		v.Action = "re_run_gate"
		v.RewardPenalty = -1.0
		if v.Gate != "" {
			v.NextCommand = cause.Gate
		}
	case verify.ContinueUntested:
		v.Action = "run_gate_after_edit"
		v.RewardPenalty = -0.6
		if v.Gate != "" {
			v.NextCommand = cause.Gate
		}
	case verify.ContinueRule:
		v.Action = "revert_or_fix_rule"
		v.RewardPenalty = -1.0
	case verify.ContinueTests:
		v.Action = "remove_test_skip_or_fix_source"
		v.RewardPenalty = -0.8
	case verify.ContinueConflict:
		v.Action = "resolve_conflict"
		v.RewardPenalty = -0.8
	case verify.ContinueGuardrail:
		v.Action = "clear_guardrail"
		v.RewardPenalty = -0.8
	}
	if cause.Scoped {
		v.TestedUnits, v.ImpactedUnits = cause.Tested, cause.Total
	}
	if len(views) > 0 {
		enrichHealFromView(&v, cause, views[0])
	}
	return v
}

func enrichHealFromView(v *healVector, cause verify.ContinueCause, view verify.StopView) {
	for i := range view.Snap.Gates {
		g := &view.Snap.Gates[i]
		name := view.Programs[g.Gate]
		if g.Gate == "spec:"+cause.Gate || name == cause.Gate && cause.Gate != "" {
			if g.PartialScope() {
				v.TestedUnits, v.ImpactedUnits = g.ImpactedUnits()
				if u := g.UntestedUnits(); len(u) > 0 {
					if p := slot.Path(u[0]); p.Validate() == nil {
						v.UntestedSample = p
					}
				}
			}
			if cause.Kind == verify.ContinueFailed && g.LastWrite != nil && g.LastWrite.Path != nil {
				if p := slot.Path(*g.LastWrite.Path); p.Validate() == nil {
					v.FailingTarget = p
				}
			}
			break
		}
	}
}

func (v healVector) toCauseHeal() verify.ContinueHeal {
	return verify.ContinueHeal{
		FailingTarget:  v.FailingTarget,
		TestedUnits:    v.TestedUnits,
		ImpactedUnits:  v.ImpactedUnits,
		UntestedSample: v.UntestedSample,
	}
}
