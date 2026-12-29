package main

import (
	"fmt"
	"slices"

	"github.com/altrace-ai/rashomon/v2/internal/steer/render/slot"
	"github.com/altrace-ai/rashomon/v2/internal/verify"
)

// healVector is the structured Kitchen-Pass self-healing Stop signal derived
// from a verify.ContinueCause. It carries the deterministic remediation action
// and RLVR reward penalty without mutating existing Stop golden text.
// continued.heal retains this vector for Stop diagnostics and future callers;
// NextCommand is populated only when cause.Gate validates as a slot.Gate name
// (a runner/gate ID, not an arbitrary shell command line).
type healVector struct {
	Kind          string  `json:"kind"`
	Target        string  `json:"target,omitempty"`
	Action        string  `json:"action"`
	NextCommand   string  `json:"next_command,omitempty"`
	ExitCode      *int    `json:"exit_code,omitempty"`
	Seqs          []int64 `json:"seqs,omitempty"`
	RewardPenalty float64 `json:"reward_penalty"`
}

// buildHealVector translates a verify.ContinueCause into a structured
// self-healing remediation vector. Zero value when cause.Kind is empty.
func buildHealVector(cause verify.ContinueCause) healVector {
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
	} else if cause.RuleID != "" {
		v.Target = string(cause.RuleID)
	}
	switch cause.Kind {
	case verify.ContinueFailed:
		v.Action = "re_run_gate"
		v.RewardPenalty = -1.0
		if cause.Gate != "" && slot.Gate(cause.Gate).Validate() == nil {
			v.NextCommand = cause.Gate
		}
	case verify.ContinueUntested:
		v.Action = "run_gate_after_edit"
		v.RewardPenalty = -0.6
		if cause.Gate != "" && slot.Gate(cause.Gate).Validate() == nil {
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
	return v
}

// healVector returns the Kitchen-Pass self-healing vector for s's current turn.
func (s stopTurn) healVector() healVector {
	if !s.stops || !s.summary {
		return healVector{}
	}
	return buildHealVector(s.view.ContinueCause(s.named))
}

// formatHealHint renders a concise deterministic Kitchen-Pass remediation hint.
func formatHealHint(v healVector) string {
	if v.Kind == "" {
		return ""
	}
	if v.NextCommand != "" {
		return fmt.Sprintf("heal[%s]: %s via %q (penalty=%.1f)", v.Kind, v.Action, v.NextCommand, v.RewardPenalty)
	}
	if v.Target != "" {
		return fmt.Sprintf("heal[%s]: %s for %s (penalty=%.1f)", v.Kind, v.Action, v.Target, v.RewardPenalty)
	}
	return fmt.Sprintf("heal[%s]: %s (penalty=%.1f)", v.Kind, v.Action, v.RewardPenalty)
}
