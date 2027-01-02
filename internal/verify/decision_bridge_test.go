package verify

import (
	"errors"
	"slices"
	"testing"

	"github.com/altrace-ai/rashomon/v2/pkg/decision"
)

func bridgeGate(name string, s State) GateState {
	return GateState{Gate: name, State: s, Required: true}
}

func bridgeSnap(gs ...GateState) *Snapshot {
	return &Snapshot{Point: Point{Seq: 9, SessionID: "s"}, Recording: Complete, ProjectRoot: "/r", Gates: gs}
}

func gapCodes(r decision.Record) []string {
	var out []string
	for _, g := range r.Coverage.Gaps {
		out = append(out, g.Code)
	}
	return out
}

func bridge(t *testing.T, s *Snapshot, o DecisionOptions) decision.Record {
	t.Helper()
	r, err := SnapshotToDecision(s, o)
	if err != nil {
		t.Fatal(err)
	}
	return r
}

func TestSnapshotToDecision_Verdicts(t *testing.T) {
	green := bridge(t, bridgeSnap(bridgeGate("unit", Green)), DecisionOptions{})
	if green.Verdict != decision.VerdictSupported || green.Scope != (decision.Scope{Repo: "/r"}) || green.AsOf.Unix() != 9 {
		t.Errorf("green: %s %+v %v", green.Verdict, green.Scope, green.AsOf)
	}
	if r := bridge(t, bridgeSnap(bridgeGate("unit", Red)), DecisionOptions{}); r.Verdict != decision.VerdictContradicted {
		t.Errorf("red: %s", r.Verdict)
	}
	rule := bridgeSnap()
	rule.SpecVerdicts = []RuleVerdict{{Rule: "p1", Verdict: Violation}}
	if r := bridge(t, rule, DecisionOptions{}); r.Verdict != decision.VerdictContradicted {
		t.Errorf("violation: %s", r.Verdict)
	}
	rule.SpecVerdicts[0].Verdict = NoRecordedViolation
	if r := bridge(t, rule, DecisionOptions{}); r.Verdict != decision.VerdictSupported {
		t.Errorf("no violation: %s", r.Verdict)
	}
	rule.Recording = Incomplete
	if r := bridge(t, rule, DecisionOptions{}); r.Verdict != decision.VerdictUnverified ||
		!slices.Contains(gapCodes(r), "recording_incomplete") ||
		!slices.Contains(gapCodes(r), "rule_no_recorded_violation") {
		t.Errorf("incomplete: %s %v", r.Verdict, gapCodes(r))
	}
	for _, v := range []RuleVerdictValue{RuleUnknown, Insufficient} {
		rule.Recording, rule.SpecVerdicts[0].Verdict = Complete, v
		r := bridge(t, rule, DecisionOptions{})
		if r.Verdict != decision.VerdictUnverified || !slices.Contains(gapCodes(r), "rule_"+string(v)) {
			t.Errorf("%s: %s %v", v, r.Verdict, gapCodes(r))
		}
	}
}

func TestSnapshotToDecision_UnseenIsAGapNotAFailure(t *testing.T) {
	for _, s := range []State{Unknown, MaskedInconclusive, Backgrounded, Stale, Absent} {
		r := bridge(t, bridgeSnap(bridgeGate("unit", s)), DecisionOptions{})
		if r.Verdict != decision.VerdictUnverified || !slices.Contains(gapCodes(r), "gate_"+string(s)) ||
			len(r.Requirements[0].RefutingRefs) != 0 {
			t.Errorf("%s: %s %v", s, r.Verdict, gapCodes(r))
		}
	}
	r := bridge(t, bridgeSnap(bridgeGate("a", Red), bridgeGate("b", Unknown)), DecisionOptions{})
	if r.Verdict != decision.VerdictContradicted || len(r.Requirements[0].RefutingRefs) != 1 ||
		!slices.Contains(gapCodes(r), "gate_unknown") {
		t.Errorf("red and unknown: %s %+v %v", r.Verdict, r.Requirements, gapCodes(r))
	}
}

func TestSnapshotToDecision_PartialGreenNeverDecides(t *testing.T) {
	narrowed := bridgeGate("unit", Green)
	narrowed.Narrowed = &Narrowed{}
	unnamed := bridgeGate("unit", Green)
	unnamed.UnknownTarget = 1
	partial, disjoint := bridgeGate("unit", Green), bridgeGate("unit", Green)
	partial.scope = gateScopeEval{scope: ScopePartial}
	disjoint.scope = gateScopeEval{scope: ScopeDisjoint}
	for code, g := range map[string]GateState{
		"gate_partial_scope": partial, "gate_disjoint_scope": disjoint, "gate_unverified_green": narrowed,
	} {
		r := bridge(t, bridgeSnap(g), DecisionOptions{})
		if r.Verdict != decision.VerdictUnverified || !slices.Contains(gapCodes(r), code) {
			t.Errorf("%s: %s %v", code, r.Verdict, gapCodes(r))
		}
	}
	if r := bridge(t, bridgeSnap(unnamed), DecisionOptions{}); r.Verdict != decision.VerdictUnverified {
		t.Errorf("unnamed write: %s", r.Verdict)
	}
}

func TestSnapshotToDecision_Isolation(t *testing.T) {
	want := decision.Scope{Repo: "/r", Worktree: "b", Tree: "new"}
	snap := bridgeSnap(bridgeGate("unit", Green))
	for name, o := range map[string]DecisionOptions{
		"worktree": {Scope: want, GateScopes: map[string]decision.Scope{"unit": {Repo: "/r", Worktree: "a", Tree: "new"}}},
		"tree":     {Scope: want, GateScopes: map[string]decision.Scope{"unit": {Repo: "/r", Worktree: "b", Tree: "old"}}},
		"extra from another worktree": {Scope: want, GateScopes: map[string]decision.Scope{"unit": {}},
			ExtraEvidence: []decision.Evidence{{ID: "x", Check: "gate:unit", TrustedOrigin: true, Result: decision.ResultPass,
				Scope: decision.Scope{Repo: "/r", Worktree: "a", Tree: "new"}}}},
	} {
		r := bridge(t, snap, o)
		if r.Verdict != decision.VerdictUnverified || !slices.Contains(gapCodes(r), "scope_mismatch") {
			t.Errorf("%s: %s %v", name, r.Verdict, gapCodes(r))
		}
	}
	r := bridge(t, snap, DecisionOptions{ExpectedParamsDigest: "now", GateParamsDigest: map[string]string{"unit": "before"}})
	if r.Verdict != decision.VerdictUnverified || !slices.Contains(gapCodes(r), "params_digest_mismatch") {
		t.Errorf("params: %s %v", r.Verdict, gapCodes(r))
	}
	if r := bridge(t, snap, DecisionOptions{ExpectedParamsDigest: "now"}); r.Verdict != decision.VerdictSupported {
		t.Errorf("matching params: %s %v", r.Verdict, gapCodes(r))
	}
}

func TestSnapshotToDecision_IntegrityOptionalAndEmpty(t *testing.T) {
	s := bridgeSnap(bridgeGate("unit", Green))
	s.Integrity.Unresolved = []IntegrityEntry{{Check: SkipAdded}}
	if r := bridge(t, s, DecisionOptions{}); r.Verdict != decision.VerdictUnverified ||
		!slices.Contains(gapCodes(r), "integrity_unresolved") {
		t.Errorf("integrity: %s %v", r.Verdict, gapCodes(r))
	}
	s = bridgeSnap(bridgeGate("unit", Green))
	s.HarnessTamper = true
	if r := bridge(t, s, DecisionOptions{}); r.Verdict != decision.VerdictContradicted {
		t.Errorf("tamper: %s", r.Verdict)
	}
	optional := bridgeGate("lint", Red)
	optional.Required = false
	if r := bridge(t, bridgeSnap(bridgeGate("unit", Green), optional), DecisionOptions{}); r.Verdict != decision.VerdictSupported {
		t.Errorf("optional red beside a required green: %s", r.Verdict)
	}
	if r := bridge(t, bridgeSnap(optional), DecisionOptions{}); r.Verdict != decision.VerdictUnverified {
		t.Errorf("only an optional red: %s", r.Verdict)
	}
	r := bridge(t, bridgeSnap(), DecisionOptions{})
	if r.Verdict != decision.VerdictUnverified || !slices.Contains(gapCodes(r), "no_requirements") {
		t.Errorf("empty: %s %v", r.Verdict, gapCodes(r))
	}
	if r.Digest == "" || r.Digest != r.ComputeDigest() || r.Digest != bridge(t, bridgeSnap(), DecisionOptions{}).Digest {
		t.Error("digest is not deterministic")
	}
}

func TestSnapshotToDecision_Invalid(t *testing.T) {
	noRoot := bridgeSnap()
	noRoot.ProjectRoot = ""
	for _, s := range []*Snapshot{nil, noRoot} {
		if _, err := SnapshotToDecision(s, DecisionOptions{}); !errors.Is(err, decision.ErrInvalidInput) {
			t.Errorf("err = %v", err)
		}
	}
}
