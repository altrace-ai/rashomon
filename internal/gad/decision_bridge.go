package gad

import (
	"cmp"
	"fmt"
	"time"

	"github.com/altrace-ai/rashomon/v2/pkg/decision"
)

// IsUncertainDeliveryCause reports a cause under which whether the line was in
// front of the agent is not known, which is not that it was not.
func IsUncertainDeliveryCause(c Cause) bool {
	switch c {
	case CauseLossUnknown, CauseUnconfirmed, CauseUnordered:
		return true
	}
	return false
}

// DecisionOptions is what a caller states about a decision made from findings.
type DecisionOptions struct {
	Mode decision.Mode
	// Scope is required: a report names no place, and none is assumed.
	Scope decision.Scope
	// ViewerScope is Scope when zero.
	ViewerScope decision.Scope
	// AsOf is the Unix second 1 when zero. No clock is read.
	AsOf  time.Time
	Host  decision.HostCapabilities
	Claim decision.Claim
}

// ReportToDecision makes one requirement of each finding of rep.
func ReportToDecision(rep Report, opts DecisionOptions) (decision.Record, error) {
	var fs []Finding
	for _, g := range rep.Groups {
		fs = append(fs, g.Findings...)
	}
	var gaps []decision.CoverageGap
	if rep.LedgerUnchecked {
		gaps = append(gaps, decision.CoverageGap{Code: "ledger_unchecked", Scope: "report",
			Detail: "the lesson ledger did not open or did not check"})
	}
	return decide("decision:gad:report", fs, gaps, opts)
}

// FindingToDecision is the decision one finding alone supports.
func FindingToDecision(f Finding, opts DecisionOptions) (decision.Record, error) {
	return decide("decision:gad:"+findingKey(f), []Finding{f}, nil, opts)
}

func findingKey(f Finding) string {
	key := ""
	switch {
	case len(f.D) > 0:
		key = keyOf(f)
	case f.G != nil:
		key = f.G.ID
	}
	return fmt.Sprintf("finding:%q:%q:%s:%s:%q", f.Session, f.Actor, f.Bucket, f.Cause, key)
}

func decide(id string, fs []Finding, gaps []decision.CoverageGap, opts DecisionOptions) (decision.Record, error) {
	if opts.ViewerScope.IsZero() {
		opts.ViewerScope = opts.Scope
	}
	if opts.AsOf.IsZero() {
		opts.AsOf = time.Unix(1, 0).UTC()
	}
	if opts.Host.Name == "" {
		opts.Host = decision.HostClaudeCode()
	}
	opts.Claim.ID = cmp.Or(opts.Claim.ID, "claim:gad-delivery")
	opts.Claim.Kind = cmp.Or(opts.Claim.Kind, "steering")
	if opts.Claim.Scope.IsZero() {
		opts.Claim.Scope = opts.Scope
	}
	req := decision.EvalRequest{
		ID: id, Mode: opts.Mode, Scope: opts.Scope, ViewerScope: opts.ViewerScope,
		AsOf: opts.AsOf, Host: opts.Host, Claim: opts.Claim, CoverageGaps: gaps,
	}
	seen := map[string]int{}
	for _, f := range fs {
		key := findingKey(f)
		if seen[key]++; seen[key] > 1 {
			key = fmt.Sprintf("%s#%d", key, seen[key])
		}
		result, missing := readFinding(f, key)
		req.Requirements = append(req.Requirements, decision.Requirement{Key: key, Source: "gad", Kind: "steering"})
		req.Evidence = append(req.Evidence, decision.Evidence{
			ID: key, Check: key, Issuer: "gad", TrustedOrigin: true, Scope: opts.Scope, Result: result,
		})
		req.CoverageGaps = append(req.CoverageGaps, missing...)
	}
	return decision.Evaluate(req)
}

// readFinding is what a finding shows and what it leaves not known. Only a
// defiance refutes and only a compliance with delivery evidence supports.
func readFinding(f Finding, key string) (string, []decision.CoverageGap) {
	var gaps []decision.CoverageGap
	gap := func(code, why string) {
		gaps = append(gaps, decision.CoverageGap{Code: code, Scope: key, Detail: key + ": " + why})
	}
	if f.Bucket == Defiance && !IsUncertainDeliveryCause(f.Cause) {
		return decision.ResultFail, nil
	}
	var uncertain []Cause
	if IsUncertainDeliveryCause(f.Cause) {
		uncertain = append(uncertain, f.Cause)
	}
	counted := f.Confirmed
	for _, a := range f.A {
		counted = counted || a.Counted
		if IsUncertainDeliveryCause(a.Why) && a.Why != f.Cause {
			uncertain = append(uncertain, a.Why)
		}
	}
	for _, c := range uncertain {
		gap(string(c), "whether the line was in front of the agent is not known")
	}
	if len(uncertain) > 0 {
		return decision.ResultUnknown, gaps
	}
	switch f.Bucket {
	case Compliance:
		if counted {
			return decision.ResultPass, nil
		}
		gap("delivery_evidence_incomplete", "no line is counted as delivered")
	case DeliveryGap:
		gap(cmp.Or(string(f.Cause), "delivery_gap"), "known non-delivery cause")
	case Blindspot:
		gap(cmp.Or(string(f.Cause), "blindspot"), "the graph had no row to tell")
	case Unsteered:
		gap("unsteered", "it held with no line delivered, which is no steered compliance")
	default:
		gap("undecided", "the last reading could not say")
	}
	return decision.ResultUnknown, gaps
}
