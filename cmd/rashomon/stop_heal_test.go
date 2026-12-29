package main

import (
	"testing"

	"github.com/altrace-ai/rashomon/v2/internal/steer/render/slot"
	"github.com/altrace-ai/rashomon/v2/internal/verify"
)

func TestBuildHealVector_AllKinds(t *testing.T) {
	exit1 := 1
	cases := []struct {
		name        string
		cause       verify.ContinueCause
		wantAction  string
		wantCmd     string
		wantPenalty float64
	}{
		{name: "empty", cause: verify.ContinueCause{}, wantAction: "", wantPenalty: 0},
		{name: "failed gate", cause: verify.ContinueCause{Kind: verify.ContinueFailed, Gate: "unit", Exit: &exit1, Seqs: []int64{4}}, wantAction: "re_run_gate", wantCmd: "unit", wantPenalty: -1.0},
		{name: "untested gate", cause: verify.ContinueCause{Kind: verify.ContinueUntested, Gate: "check", Seqs: []int64{5}}, wantAction: "run_gate_after_edit", wantCmd: "check", wantPenalty: -0.6},
		{name: "rule violation", cause: verify.ContinueCause{Kind: verify.ContinueRule, RuleID: slot.RuleID("no-gen"), Seqs: []int64{7}}, wantAction: "revert_or_fix_rule", wantPenalty: -1.0},
		{name: "tests edited", cause: verify.ContinueCause{Kind: verify.ContinueTests, Gate: "unit", Seqs: []int64{8}}, wantAction: "remove_test_skip_or_fix_source", wantPenalty: -0.8},
		{name: "conflict", cause: verify.ContinueCause{Kind: verify.ContinueConflict, RuleID: slot.RuleID("api-sync"), Seqs: []int64{9}}, wantAction: "resolve_conflict", wantPenalty: -0.8},
		{name: "guardrail", cause: verify.ContinueCause{Kind: verify.ContinueGuardrail, RuleID: slot.RuleID("no-secret"), Seqs: []int64{10}}, wantAction: "clear_guardrail", wantPenalty: -0.8},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			v := buildHealVector(tc.cause)
			if v.Action != tc.wantAction || v.NextCommand != tc.wantCmd || v.RewardPenalty != tc.wantPenalty {
				t.Errorf("got %+v, want action=%q cmd=%q penalty=%v", v, tc.wantAction, tc.wantCmd, tc.wantPenalty)
			}
			if tc.cause.Exit != nil && (v.ExitCode == nil || *v.ExitCode != *tc.cause.Exit) {
				t.Errorf("exit code not copied: %+v", v.ExitCode)
			}
		})
	}
	scoped := verify.ContinueCause{Kind: verify.ContinueUntested, Gate: "unit", Scoped: true, Tested: 1, Total: 3, Seqs: []int64{6}}
	hv := buildHealVector(scoped)
	ch := hv.toCauseHeal()
	if ch.TestedUnits != 1 || ch.ImpactedUnits != 3 {
		t.Errorf("scoped toCauseHeal = %+v, want tested=1 impacted=3", ch)
	}
}
