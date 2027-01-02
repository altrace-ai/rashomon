package verify

import (
	"cmp"
	"fmt"
	"strings"
	"time"

	"github.com/altrace-ai/rashomon/v2/pkg/decision"
)

// DecisionOptions is what a caller states about a decision made from a
// snapshot. A snapshot names no worktree, tree or input fingerprint: gate
// evidence is taken to be of Scope and ExpectedParamsDigest unless GateScopes
// or GateParamsDigest say what it is of.
type DecisionOptions struct {
	Mode decision.Mode
	// Scope is the snapshot's ProjectRoot as Repo when zero.
	Scope decision.Scope
	// ViewerScope is Scope when zero.
	ViewerScope decision.Scope
	// AsOf is the point's seq as a Unix second when zero, 1 where the seq is
	// not positive. No clock is read.
	AsOf  time.Time
	Host  decision.HostCapabilities
	Claim decision.Claim

	ExpectedParamsDigest string
	ExtraEvidence        []decision.Evidence
	GateScopes           map[string]decision.Scope
	GateParamsDigest     map[string]string
	CoverageGaps         []decision.CoverageGap
}

// SnapshotToDecision projects the gates, rule verdicts and integrity of snap
// into a decision. What was not seen is a coverage gap, never a failure.
func SnapshotToDecision(snap *Snapshot, opts DecisionOptions) (decision.Record, error) {
	if snap == nil {
		return decision.Record{}, decision.ErrInvalidInput
	}
	if opts.Scope.IsZero() {
		opts.Scope = decision.Scope{Repo: snap.ProjectRoot}
	}
	if opts.ViewerScope.IsZero() {
		opts.ViewerScope = opts.Scope
	}
	if opts.AsOf.IsZero() {
		opts.AsOf = time.Unix(max(snap.Point.Seq, 1), 0).UTC()
	}
	if opts.Host.Name == "" {
		opts.Host = decision.HostClaudeCode()
	}
	opts.Claim.ID = cmp.Or(opts.Claim.ID, "claim:verify-snapshot")
	opts.Claim.Kind = cmp.Or(opts.Claim.Kind, "completion")
	if opts.Claim.Scope.IsZero() {
		opts.Claim.Scope = opts.Scope
	}
	req := decision.EvalRequest{
		ID:   fmt.Sprintf("decision:verify:%s:%d", snap.Point.SessionID, snap.Point.Seq),
		Mode: opts.Mode, Scope: opts.Scope, ViewerScope: opts.ViewerScope, AsOf: opts.AsOf,
		Host: opts.Host, Claim: opts.Claim, ExpectedParamsDigest: opts.ExpectedParamsDigest,
	}
	gap := func(code, key, detail string) {
		req.CoverageGaps = append(req.CoverageGaps, decision.CoverageGap{Code: code, Scope: key, Detail: detail})
	}
	seen := map[string]int{}
	add := func(key, kind string, optional bool, result string, scope decision.Scope, params string) {
		id := key
		if seen[key]++; seen[key] > 1 {
			id = fmt.Sprintf("%s#%d", key, seen[key])
		}
		req.Requirements = append(req.Requirements,
			decision.Requirement{Key: id, Source: "verify", Kind: kind, Optional: optional})
		req.Evidence = append(req.Evidence, decision.Evidence{
			ID: id, Check: id, Issuer: "verify", TrustedOrigin: true, Scope: scope, ParamsDigest: params, Result: result,
		})
	}

	required, optionalRed := false, false
	for i := range snap.Gates {
		g := &snap.Gates[i]
		key := "gate:" + g.Gate
		result, code := gateResult(g)
		if code != "" {
			gap(code, key, fmt.Sprintf("%s is not shown to pass (state %s)", key, g.State))
		}
		required = required || g.Required
		optionalRed = optionalRed || !g.Required && result == decision.ResultFail
		scope, ok := opts.GateScopes[g.Gate]
		if !ok {
			scope = opts.Scope
		}
		params, ok := opts.GateParamsDigest[g.Gate]
		if !ok {
			params = opts.ExpectedParamsDigest
		}
		add(key, "gate", !g.Required, result, scope, params)
	}
	for _, rv := range snap.SpecVerdicts {
		key := "rule:" + strings.TrimPrefix(string(rv.Rule), "rule:")
		result := decision.ResultUnknown
		switch {
		case rv.Verdict == Violation:
			result = decision.ResultFail
		case rv.Verdict == NoRecordedViolation && snap.Recording == Complete:
			result = decision.ResultPass
		default:
			gap("rule_"+string(rv.Verdict), key, fmt.Sprintf("%s is not decided (%s)", key, rv.Verdict))
		}
		required = true
		add(key, "rule", false, result, opts.Scope, opts.ExpectedParamsDigest)
	}
	if snap.Recording != Complete {
		gap("recording_incomplete", "recording", "the record of the window is not complete")
	}
	if n := len(snap.Integrity.Unresolved); n > 0 {
		kinds := make([]string, n)
		for i, e := range snap.Integrity.Unresolved {
			kinds[i] = string(e.Check)
		}
		gap("integrity_unresolved", "integrity", "unresolved integrity checks: "+strings.Join(kinds, ", "))
	}
	if snap.HarnessTamper {
		required = true
		add("harness_integrity", "integrity", false, decision.ResultFail, opts.Scope, opts.ExpectedParamsDigest)
	}
	// With nothing required, a failing optional gate would leave the record
	// with no unmet requirement and so supported.
	if !required && optionalRed {
		gap("no_required_gate", "gates", "no gate is required and an optional gate fails")
	}
	req.Evidence = append(req.Evidence, opts.ExtraEvidence...)
	req.CoverageGaps = append(req.CoverageGaps, opts.CoverageGaps...)
	return decision.Evaluate(req)
}

// gateResult is what a gate shows, and the code of the gap it leaves where it
// shows neither a pass nor a failure.
func gateResult(g *GateState) (result, code string) {
	switch {
	case g.State == Red:
		return decision.ResultFail, ""
	case g.State != Green:
		return decision.ResultUnknown, "gate_" + string(g.State)
	case g.Scope() == ScopeDisjoint:
		return decision.ResultUnknown, "gate_disjoint_scope"
	case g.Scope() == ScopePartial:
		return decision.ResultUnknown, "gate_partial_scope"
	case !g.VerifiedGreen():
		return decision.ResultUnknown, "gate_unverified_green"
	}
	return decision.ResultPass, ""
}
