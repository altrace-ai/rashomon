package decision

import (
	"cmp"
	"fmt"
	"slices"
	"strings"
	"time"
)

const (
	paramsPrefix  = "params_digest:"
	expiresPrefix = "expires_at:"
)

// The coverage gap codes this package writes. The rejection codes are also used
// as gap codes.
const (
	gapMissingSessionStart = "missing_session_start"
	gapNoRequirements      = "no_requirements"
	gapInvalidated         = "invalidated"
	gapRevoked             = "revoked"
)

// Why a piece of evidence was not accepted.
const (
	rejectModelInferred   = "model_inferred"
	rejectUntrustedOrigin = "untrusted_origin"
	rejectRevoked         = "evidence_revoked"
	rejectScopeMismatch   = "scope_mismatch"
	rejectNotYetValid     = "not_yet_valid"
	rejectExpired         = "evidence_expired"
	rejectParamsMismatch  = "params_digest_mismatch"
	rejectNoIdentity      = "missing_identity"
)

// EvalRequest is everything Evaluate looks at.
type EvalRequest struct {
	ID                   string
	Mode                 Mode
	Scope                Scope
	ViewerScope          Scope
	SourceRevoked        bool
	Claim                Claim
	Policy               *PolicyRef
	Policies             []PolicyRef
	AsOf                 time.Time
	Actor                string
	Host                 HostCapabilities
	Requirements         []Requirement
	Evidence             []Evidence
	CoverageGaps         []CoverageGap
	Related              []string
	ExpectedParamsDigest string
	TimedOut             bool
	IndeterminateWrite   bool
	Version              int
	Supersedes           string
	Outcome              *Outcome
}

// InvalidationEvent is a change that earlier decisions may no longer survive.
type InvalidationEvent struct {
	ID            string
	AffectedScope Scope
	SourceID      string
	ParamsDigest  string
	Reason        string
	Actor         string
	ObservedAt    time.Time
}

// Evaluate selects what the viewer may see, filters out evidence that cannot be
// relied on, resolves requirements and policies, and responds with a record. It
// reads no clock and changes nothing in req.
func Evaluate(req EvalRequest) (Record, error) {
	mode := cmp.Or(req.Mode, ModeAdvisory)
	if !mode.Valid() || req.Scope.IsZero() || req.AsOf.IsZero() {
		return Record{}, ErrInvalidInput
	}
	version := req.Version
	if version <= 0 {
		version = 1
	}

	// Select.
	if req.SourceRevoked || !req.ViewerScope.Permits(req.Scope) {
		return Record{}, ErrAccessDenied
	}
	label := req.Scope.canonicalString()
	gaps := slices.Clone(req.CoverageGaps)
	if req.Host.Recording && !req.Host.SessionStartObserved {
		gaps = append(gaps, CoverageGap{Code: gapMissingSessionStart, Scope: label, Detail: "host recording active without observed session start"})
	}
	policies := consolidatePolicies(req.Policy, req.Policies)

	// Filter.
	type rejection struct {
		ev   Evidence
		code string
	}
	var accepted []Evidence
	var rejected []rejection
	var reasons []string
	for _, ev := range req.Evidence {
		if code := rejectionCode(ev, req); code != "" {
			rejected = append(rejected, rejection{ev, code})
			reasons = append(reasons, fmt.Sprintf("%s: evidence %q was not accepted", code, evidenceName(ev)))
			continue
		}
		accepted = append(accepted, ev)
	}

	// Resolve.
	conflicts := policyConflicts(policies)
	for _, c := range conflicts {
		reasons = append(reasons, c.Reason)
	}
	requirements := make([]Requirement, 0, len(req.Requirements))
	var earliest time.Time
	var contradicted, conflicted, unverified, hasRequired bool
	for _, in := range req.Requirements {
		r, used := resolveRequirement(in, accepted)
		for _, ev := range used {
			if !ev.ExpiresAt.IsZero() && (earliest.IsZero() || ev.ExpiresAt.Before(earliest)) {
				earliest = ev.ExpiresAt
			}
		}
		if len(used) == 0 {
			for _, x := range rejected {
				if relevant(x.ev, in) {
					gaps = append(gaps, CoverageGap{
						Code:   x.code,
						Scope:  label,
						Detail: fmt.Sprintf("requirement %q: evidence %q was not accepted", in.Key, evidenceName(x.ev)),
					})
				}
			}
		}
		if r.State != string(VerdictSupported) {
			reasons = append(reasons, fmt.Sprintf("requirement %q: %s", r.Key, r.Reason))
		}
		if !r.Optional {
			hasRequired = true
			switch Verdict(r.State) {
			case VerdictContradicted:
				contradicted = true
			case VerdictConflict:
				conflicted = true
			case VerdictUnverified:
				unverified = true
			}
		}
		requirements = append(requirements, r)
	}

	coverage := Coverage{State: CoverageComplete}
	switch {
	case len(requirements) == 0 || !hasRequired:
		coverage.State = CoverageNone
		if !slices.ContainsFunc(gaps, func(g CoverageGap) bool { return g.Code == gapNoRequirements }) {
			detail := "no requirements were supplied"
			if len(requirements) > 0 {
				detail = "only optional requirements were supplied"
			}
			gaps = append(gaps, CoverageGap{Code: gapNoRequirements, Scope: label, Detail: detail})
		}
		reasons = append(reasons, "empty_requirements: undiscovered set never implies success")
	case len(gaps) > 0:
		coverage.State = CoveragePartial
	}
	if coverage.State != CoverageComplete {
		reasons = append(reasons, "coverage_incomplete: material gap prevents full support")
	}
	slices.SortFunc(gaps, compareGap)
	coverage.Gaps = slices.Compact(gaps)

	verdict := VerdictSupported
	switch {
	case contradicted:
		verdict = VerdictContradicted
	case conflicted || len(conflicts) > 0:
		verdict = VerdictConflict
	case len(requirements) == 0 || !hasRequired || unverified || coverage.State != CoverageComplete:
		verdict = VerdictUnverified
	}

	// Respond.
	var action Action
	delivery := selectDelivery(mode, req.Host)
	controls := mode == ModeEnforce && req.Host.PreCallControl
	switch {
	case verdict == VerdictContradicted:
		action = ActionAdvise
		if controls {
			action = ActionBlock
		}
	case req.TimedOut:
		action = ActionDegradeUnavailable
		if verdict == VerdictSupported {
			verdict = VerdictUnverified
		}
		reasons = append(reasons, "timed_out: degraded unavailable without certifying success")
		switch {
		case req.Host.PreCallControl:
			delivery = DeliveryUnknown
		case req.Host.EndOfTurnCheck:
			delivery = DeliveryLate
		default:
			delivery = DeliveryObservational
		}
	case len(conflicts) > 0:
		action = ActionRouteConflict
	case req.IndeterminateWrite:
		action = ActionHoldReconcile
		reasons = append(reasons, "indeterminate_write: hold until the write is reconciled")
	case verdict == VerdictConflict:
		action = ActionRouteConflict
	case verdict == VerdictUnverified:
		action = ActionAdvise
		if controls {
			action = ActionRequestReview
		}
	default:
		action = ActionAllow
	}
	if !req.Host.PreCallControl && action == ActionBlock {
		action = ActionAdvise
		reasons = append(reasons, "host_without_precall_control: downgraded block to advise")
	}

	related := slices.Clone(req.Related)
	if req.ExpectedParamsDigest != "" {
		related = append(related, paramsPrefix+req.ExpectedParamsDigest)
	}
	if !earliest.IsZero() {
		related = append(related, expiresPrefix+earliest.UTC().Format(time.RFC3339Nano))
	}

	rec := Record{
		Schema:          Schema,
		ID:              req.ID,
		Mode:            mode,
		Scope:           req.Scope,
		Claim:           req.Claim,
		Policy:          req.Policy,
		Policies:        policies,
		AsOf:            req.AsOf.UTC(),
		Actor:           req.Actor,
		Requirements:    requirements,
		Related:         uniqueSorted(related),
		Coverage:        coverage,
		Verdict:         verdict,
		Reasons:         uniqueSorted(reasons),
		Action:          action,
		Delivery:        delivery,
		Outcome:         req.Outcome,
		Supersedes:      req.Supersedes,
		Version:         version,
		Host:            req.Host,
		PolicyConflicts: conflicts,
	}.clone()
	rec.sortSlices()
	if rec.Digest = rec.ComputeDigest(); rec.Digest == "" {
		return Record{}, ErrInvalidInput
	}
	return rec, nil
}

func rejectionCode(ev Evidence, req EvalRequest) string {
	switch {
	case ev.ModelInferred:
		return rejectModelInferred
	case !ev.TrustedOrigin:
		return rejectUntrustedOrigin
	case ev.Revoked:
		return rejectRevoked
	case !ev.Scope.Matches(req.Scope):
		return rejectScopeMismatch
	case !ev.ValidFrom.IsZero() && req.AsOf.Before(ev.ValidFrom):
		return rejectNotYetValid
	case !ev.ExpiresAt.IsZero() && !req.AsOf.Before(ev.ExpiresAt):
		return rejectExpired
	case req.ExpectedParamsDigest != "" && ev.ParamsDigest != req.ExpectedParamsDigest:
		return rejectParamsMismatch
	case evidenceName(ev) == "":
		return rejectNoIdentity
	}
	return ""
}

func evidenceName(ev Evidence) string { return cmp.Or(ev.Ref, ev.ID) }

// relevant reports whether ev was offered for r.
func relevant(ev Evidence, r Requirement) bool {
	return r.Key != "" && ev.Check == r.Key ||
		ev.ID != "" && slices.Contains(r.EvidenceRefs, ev.ID) ||
		ev.Ref != "" && slices.Contains(r.EvidenceRefs, ev.Ref)
}

// resolveRequirement states r from the accepted evidence alone: whatever state
// and result refs the caller put on it are discarded.
func resolveRequirement(r Requirement, accepted []Evidence) (Requirement, []Evidence) {
	var used []Evidence
	var supporting, refuting, conflicting []string
	refs := slices.Clone(r.EvidenceRefs)
	var unknown int
	for _, ev := range accepted {
		if !relevant(ev, r) {
			continue
		}
		used = append(used, ev)
		name := evidenceName(ev)
		refs = append(refs, name)
		switch ev.Result {
		case ResultPass:
			supporting = append(supporting, name)
		case ResultFail:
			refuting = append(refuting, name)
		case ResultConflict:
			conflicting = append(conflicting, name)
		default:
			unknown++
		}
	}
	r.EvidenceRefs = uniqueSorted(refs)
	r.SupportingRefs = uniqueSorted(supporting)
	r.RefutingRefs = uniqueSorted(refuting)
	r.ConflictRefs = uniqueSorted(conflicting)
	switch {
	case len(supporting) > 0 && len(refuting) > 0 || len(conflicting) > 0:
		r.State = string(VerdictConflict)
		r.ConflictRefs = uniqueSorted(slices.Concat(conflicting, supporting, refuting))
		r.Reason = "conflict: trusted evidence disagrees"
	case len(refuting) > 0:
		r.State = string(VerdictContradicted)
		r.Reason = "contradicted: trusted evidence reports failure"
	case unknown > 0:
		r.State = string(VerdictUnverified)
		r.Reason = "unverified: accepted evidence is unknown or unrecognized"
	case len(supporting) > 0:
		r.State = string(VerdictSupported)
		r.Reason = "supported: trusted evidence reports a pass"
	default:
		r.State = string(VerdictUnverified)
		r.Reason = "unverified: no accepted evidence reports a pass or a failure"
	}
	return r, used
}

func consolidatePolicies(one *PolicyRef, many []PolicyRef) []PolicyRef {
	all := slices.Clone(many)
	if one != nil {
		all = append(all, *one)
	}
	slices.SortFunc(all, comparePolicy)
	return slices.Compact(all)
}

// policyConflicts finds the precedence keys whose highest authority level holds
// more than one stance. policies must be in canonical order.
func policyConflicts(policies []PolicyRef) []PolicyConflict {
	groups := map[string][]PolicyRef{}
	var keys []string
	for _, p := range policies {
		if p.PrecedenceKey == "" {
			continue
		}
		g, seen := groups[p.PrecedenceKey]
		if !seen {
			keys = append(keys, p.PrecedenceKey)
		}
		switch {
		case len(g) == 0 || p.AuthorityLevel > g[0].AuthorityLevel:
			groups[p.PrecedenceKey] = []PolicyRef{p}
		case p.AuthorityLevel == g[0].AuthorityLevel:
			groups[p.PrecedenceKey] = append(g, p)
		}
	}
	slices.Sort(keys)
	var out []PolicyConflict
	for _, key := range keys {
		top := groups[key]
		var stances, owners []string
		for _, p := range top {
			if s := strings.ToLower(strings.TrimSpace(p.Stance)); s != "" {
				stances = append(stances, s)
			}
			if p.Owner != "" {
				owners = append(owners, p.Owner)
			}
		}
		stances = uniqueSorted(stances)
		if len(stances) < 2 {
			continue
		}
		out = append(out, PolicyConflict{
			PrecedenceKey: key,
			Policies:      top,
			Owners:        uniqueSorted(owners),
			Reason: fmt.Sprintf("policy_conflict: precedence key %q at authority level %d has incompatible stances %q",
				key, top[0].AuthorityLevel, stances),
		})
	}
	return out
}

func selectDelivery(mode Mode, host HostCapabilities) DeliveryState {
	switch {
	case mode == ModeShadow || mode == ModeReplay:
		return DeliveryObservational
	case !host.PreCallControl:
		if host.EndOfTurnCheck {
			return DeliveryLate
		}
		return DeliveryObservational
	case mode == ModeEnforce:
		return DeliveryProposed
	}
	return DeliveryDelivered
}

// uniqueSorted is a sorted copy of in without repeats, nil when in is empty.
func uniqueSorted(in []string) []string {
	if len(in) == 0 {
		return nil
	}
	out := slices.Clone(in)
	slices.Sort(out)
	return slices.Compact(out)
}

// InvalidateCone reconciles records with a change. The result has one entry per
// input, in order: a superseding version where the change or the passage of time
// reaches the record, and an unchanged copy where it does not.
func InvalidateCone(records []Record, ev InvalidationEvent, asOf time.Time) []Record {
	out := make([]Record, len(records))
	for i, prev := range records {
		cause := invalidationCause(prev, ev, asOf)
		if cause == "" {
			out[i] = prev.clone()
			continue
		}
		reason := "invalidated: " + cause
		if ev.Reason != "" {
			reason += ": " + ev.Reason
		}
		next := prev.clone()
		next.ID = fmt.Sprintf("%s-v%d", prev.ID, prev.Version+1)
		next.Supersedes = prev.ID
		next.Version = prev.Version + 1
		next.AsOf = asOf.UTC()
		next.Actor = cmp.Or(ev.Actor, prev.Actor)
		if next.Verdict != VerdictContradicted {
			next.Verdict = VerdictUnverified
			next.Action = ActionRequestReview
		}
		next.Delivery = selectDelivery(next.Mode, next.Host)
		next.Coverage.State = CoveragePartial
		next.Coverage.Gaps = append(next.Coverage.Gaps, CoverageGap{Code: gapInvalidated, Scope: prev.Scope.canonicalString(), Detail: reason})
		next.Reasons = append(next.Reasons, reason)
		next.sortSlices()
		next.Digest = next.ComputeDigest()
		out[i] = next
	}
	return out
}

// invalidationCause names why r no longer stands, or is empty if it does.
func invalidationCause(r Record, ev InvalidationEvent, asOf time.Time) string {
	if !ev.AffectedScope.IsZero() && ev.AffectedScope.covers(r.Scope) {
		return "affected scope"
	}
	if ev.SourceID != "" && referencesSource(r, ev.SourceID) {
		return "source changed"
	}
	if d := ev.ParamsDigest; d != "" {
		if r.Policy != nil && r.Policy.Digest == d ||
			slices.ContainsFunc(r.Policies, func(p PolicyRef) bool { return p.Digest == d }) ||
			slices.Contains(r.Related, d) || slices.Contains(r.Related, paramsPrefix+d) {
			return "params digest changed"
		}
	}
	if !asOf.IsZero() && expiredAt(r, asOf) {
		return "evidence or approval expired"
	}
	return ""
}

func referencesSource(r Record, id string) bool {
	for _, q := range r.Requirements {
		if q.Source == id ||
			slices.Contains(q.EvidenceRefs, id) ||
			slices.Contains(q.SupportingRefs, id) ||
			slices.Contains(q.RefutingRefs, id) ||
			slices.Contains(q.ConflictRefs, id) {
			return true
		}
	}
	return r.Policy != nil && r.Policy.ID == id ||
		slices.ContainsFunc(r.Policies, func(p PolicyRef) bool { return p.ID == id }) ||
		slices.Contains(r.Related, id)
}

func expiredAt(r Record, asOf time.Time) bool {
	return slices.ContainsFunc(r.Related, func(s string) bool {
		stamp, ok := strings.CutPrefix(s, expiresPrefix)
		if !ok {
			return false
		}
		exp, err := time.Parse(time.RFC3339Nano, stamp)
		return err == nil && !asOf.Before(exp)
	})
}

// HistoricalView is the records as they stood at asOf: those dated no later, less
// those that another of them supersedes, ordered by date, version and ID.
func HistoricalView(records []Record, asOf time.Time) []Record {
	superseded := map[string]bool{}
	for _, r := range records {
		if !r.AsOf.After(asOf) && r.Supersedes != "" && r.Supersedes != r.ID {
			superseded[r.Supersedes] = true
		}
	}
	var out []Record
	for _, r := range records {
		if !r.AsOf.After(asOf) && !superseded[r.ID] {
			out = append(out, r.clone())
		}
	}
	slices.SortFunc(out, compareHistory)
	return out
}

func compareHistory(a, b Record) int {
	return cmp.Or(a.AsOf.Compare(b.AsOf), cmp.Compare(a.Version, b.Version), cmp.Compare(a.ID, b.ID))
}
