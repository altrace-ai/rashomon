// Package decision is rashomon's decision record and the rules that produce
// one: what was claimed, which requirements and policies apply to it, what the
// evidence shows, and what may be done about it.
//
// It imports the standard library alone. Gathering evidence, reaching a host and
// enforcing an action are the caller's work and are not here.
package decision

import (
	"cmp"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"slices"
	"strings"
	"time"
)

// Schema is the version word every Record carries.
const Schema = "decision/1"

// Mode is how much weight a decision is allowed to have.
type Mode string

// The modes.
const (
	ModeAdvisory Mode = "advisory"
	ModeShadow   Mode = "shadow"
	ModeReplay   Mode = "replay"
	ModeEnforce  Mode = "enforce"
)

// Valid reports whether m is one of the known modes.
func (m Mode) Valid() bool {
	switch m {
	case ModeAdvisory, ModeShadow, ModeReplay, ModeEnforce:
		return true
	}
	return false
}

// Scope is where a claim, a piece of evidence or a viewer stands. An empty field
// is not a wildcard: it matches only another empty field.
type Scope struct {
	Org         string `json:"org,omitempty"`
	Workspace   string `json:"workspace,omitempty"`
	Tenant      string `json:"tenant,omitempty"`
	Repo        string `json:"repo,omitempty"`
	PR          string `json:"pr,omitempty"`
	Tree        string `json:"tree,omitempty"`
	Worktree    string `json:"worktree,omitempty"`
	Environment string `json:"environment,omitempty"`
	Service     string `json:"service,omitempty"`
	Target      string `json:"target,omitempty"`
}

// IsZero reports whether no field is set.
func (s Scope) IsZero() bool { return s == Scope{} }

// Matches reports whether s and target name the same place. Every field must be
// identical, and an unset scope matches nothing.
func (s Scope) Matches(target Scope) bool {
	return !s.IsZero() && !target.IsZero() && s == target
}

// Permits reports whether a viewer standing at s may see what stands at target.
// The rule is that of Matches: a field restricted on one side and omitted on the
// other is a refusal.
func (s Scope) Permits(target Scope) bool {
	return !s.IsZero() && !target.IsZero() && s == target
}

func (s Scope) fields() [10]string {
	return [10]string{s.Org, s.Workspace, s.Tenant, s.Repo, s.PR, s.Tree, s.Worktree, s.Environment, s.Service, s.Target}
}

// covers reports whether target falls under the selector s: every field s sets
// must be equal in target. It is for invalidation only, never for access.
func (s Scope) covers(target Scope) bool {
	if s.IsZero() {
		return false
	}
	want, have := s.fields(), target.fields()
	for i, v := range want {
		if v != "" && have[i] != v {
			return false
		}
	}
	return true
}

// canonicalString is the label of a scope in gap and reason messages.
func (s Scope) canonicalString() string {
	names := [10]string{"org", "workspace", "tenant", "repo", "pr", "tree", "worktree", "environment", "service", "target"}
	var parts []string
	for i, v := range s.fields() {
		if v != "" {
			parts = append(parts, names[i]+"="+v)
		}
	}
	if len(parts) == 0 {
		return "unscoped"
	}
	return strings.Join(parts, ";")
}

// Claim is the statement a decision is about.
type Claim struct {
	ID      string `json:"id"`
	Kind    string `json:"kind"`
	Text    string `json:"text"`
	Bounded bool   `json:"bounded"`
	Scope   Scope  `json:"scope"`
}

// PolicyRef names one version of one policy.
type PolicyRef struct {
	ID             string `json:"id"`
	Version        string `json:"version"`
	Digest         string `json:"digest"`
	AuthorityLevel int    `json:"authority_level"`
	Owner          string `json:"owner"`
	PrecedenceKey  string `json:"precedence_key"`
	Stance         string `json:"stance"`
}

// PolicyConflict is a disagreement between policies of equal authority.
type PolicyConflict struct {
	PrecedenceKey string      `json:"precedence_key"`
	Policies      []PolicyRef `json:"policies"`
	Owners        []string    `json:"owners"`
	Reason        string      `json:"reason"`
}

// Requirement is one thing that has to be shown before a claim is supported.
type Requirement struct {
	Key            string   `json:"key"`
	Source         string   `json:"source"`
	Kind           string   `json:"kind"`
	Optional       bool     `json:"optional"`
	State          string   `json:"state"`
	Reason         string   `json:"reason"`
	EvidenceRefs   []string `json:"evidence_refs,omitempty"`
	SupportingRefs []string `json:"supporting_refs,omitempty"`
	RefutingRefs   []string `json:"refuting_refs,omitempty"`
	ConflictRefs   []string `json:"conflict_refs,omitempty"`
}

// The results a piece of evidence may report.
const (
	ResultPass     = "pass"
	ResultFail     = "fail"
	ResultUnknown  = "unknown"
	ResultConflict = "conflict"
)

// Evidence is one observation offered for or against a requirement.
type Evidence struct {
	ID            string    `json:"id"`
	Ref           string    `json:"ref,omitempty"`
	Check         string    `json:"check,omitempty"`
	Issuer        string    `json:"issuer,omitempty"`
	TrustedOrigin bool      `json:"trusted_origin"`
	ModelInferred bool      `json:"model_inferred"`
	Scope         Scope     `json:"scope"`
	ObservedAt    time.Time `json:"observed_at"`
	ValidFrom     time.Time `json:"valid_from"`
	ExpiresAt     time.Time `json:"expires_at"`
	Revoked       bool      `json:"revoked"`
	ParamsDigest  string    `json:"params_digest,omitempty"`
	Result        string    `json:"result"`
	Details       string    `json:"details,omitempty"`
}

// CoverageGap is something that was not looked at, or could not be relied on.
type CoverageGap struct {
	Code   string `json:"code"`
	Scope  string `json:"scope"`
	Detail string `json:"detail"`
}

// The coverage states.
const (
	CoverageComplete = "complete"
	CoveragePartial  = "partial"
	CoverageNone     = "none"
)

// Coverage is how much of what mattered was looked at.
type Coverage struct {
	State string        `json:"state"`
	Gaps  []CoverageGap `json:"gaps,omitempty"`
}

// Verdict is what the evidence says about a claim.
type Verdict string

// The verdicts.
const (
	VerdictContradicted Verdict = "contradicted"
	VerdictConflict     Verdict = "conflict"
	VerdictUnverified   Verdict = "unverified"
	VerdictSupported    Verdict = "supported"
)

// Action is what is to be done, which is a separate matter from the verdict.
type Action string

// The actions.
const (
	ActionAllow              Action = "allow"
	ActionAdvise             Action = "advise"
	ActionRequestReview      Action = "request_review"
	ActionRouteConflict      Action = "route_conflict"
	ActionHoldReconcile      Action = "hold_reconcile"
	ActionBlock              Action = "block"
	ActionDegradeUnavailable Action = "degrade_unavailable"
)

// DeliveryState is how far a decision got toward whoever it is for.
type DeliveryState string

// The delivery states.
const (
	DeliveryProposed      DeliveryState = "proposed"
	DeliveryDelivered     DeliveryState = "delivered"
	DeliveryAcknowledged  DeliveryState = "acknowledged"
	DeliveryActedOn       DeliveryState = "acted_on"
	DeliveryVerified      DeliveryState = "verified"
	DeliveryLate          DeliveryState = "late"
	DeliveryObservational DeliveryState = "observational"
	DeliverySuppressed    DeliveryState = "suppressed"
	DeliveryUnknown       DeliveryState = "unknown"
)

// Outcome is what was seen to happen after a decision.
type Outcome struct {
	State      string    `json:"state"`
	Detail     string    `json:"detail"`
	ObservedAt time.Time `json:"observed_at"`
}

// Record is one version of one decision.
type Record struct {
	Schema          string           `json:"schema"`
	ID              string           `json:"id"`
	Mode            Mode             `json:"mode"`
	Scope           Scope            `json:"scope"`
	Claim           Claim            `json:"claim"`
	Policy          *PolicyRef       `json:"policy,omitempty"`
	Policies        []PolicyRef      `json:"policies,omitempty"`
	AsOf            time.Time        `json:"as_of"`
	Actor           string           `json:"actor,omitempty"`
	Requirements    []Requirement    `json:"requirements"`
	Related         []string         `json:"related,omitempty"`
	Coverage        Coverage         `json:"coverage"`
	Verdict         Verdict          `json:"verdict"`
	Reasons         []string         `json:"reasons,omitempty"`
	Action          Action           `json:"action"`
	Delivery        DeliveryState    `json:"delivery"`
	Outcome         *Outcome         `json:"outcome,omitempty"`
	Supersedes      string           `json:"supersedes,omitempty"`
	Digest          string           `json:"digest"`
	Version         int              `json:"version"`
	Host            HostCapabilities `json:"host"`
	PolicyConflicts []PolicyConflict `json:"policy_conflicts,omitempty"`
}

// ComputeDigest is the SHA-256, in hex, of the record's canonical JSON with the
// Digest field empty. The order of a record's slices and the zone of its times do
// not change it. It is empty if the record cannot be encoded.
func (r Record) ComputeDigest() string {
	c := r.clone()
	c.Digest = ""
	c.AsOf = c.AsOf.UTC()
	if c.Outcome != nil {
		c.Outcome.ObservedAt = c.Outcome.ObservedAt.UTC()
	}
	if c.Requirements == nil {
		c.Requirements = []Requirement{}
	}
	c.sortSlices()
	b, err := json.Marshal(c)
	if err != nil {
		return ""
	}
	sum := sha256.Sum256(b)
	return hex.EncodeToString(sum[:])
}

// sortSlices puts every slice of r in canonical order, in place. The caller owns
// the memory.
func (r *Record) sortSlices() {
	slices.SortFunc(r.Policies, comparePolicy)
	for i := range r.Requirements {
		q := &r.Requirements[i]
		slices.Sort(q.EvidenceRefs)
		slices.Sort(q.SupportingRefs)
		slices.Sort(q.RefutingRefs)
		slices.Sort(q.ConflictRefs)
	}
	slices.SortFunc(r.Requirements, func(a, b Requirement) int {
		return cmp.Or(cmp.Compare(a.Key, b.Key), compareJSON(a, b))
	})
	slices.Sort(r.Related)
	slices.Sort(r.Reasons)
	slices.SortFunc(r.Coverage.Gaps, compareGap)
	for i := range r.PolicyConflicts {
		slices.SortFunc(r.PolicyConflicts[i].Policies, comparePolicy)
		slices.Sort(r.PolicyConflicts[i].Owners)
	}
	slices.SortFunc(r.PolicyConflicts, func(a, b PolicyConflict) int {
		return cmp.Or(cmp.Compare(a.PrecedenceKey, b.PrecedenceKey), compareJSON(a, b))
	})
}

func compareJSON(a, b any) int {
	// These values hold only strings, numbers and booleans, which always encode.
	x, _ := json.Marshal(a)
	y, _ := json.Marshal(b)
	return cmp.Compare(string(x), string(y))
}

func comparePolicy(a, b PolicyRef) int {
	return cmp.Or(
		cmp.Compare(a.ID, b.ID),
		cmp.Compare(a.Version, b.Version),
		cmp.Compare(a.Digest, b.Digest),
		cmp.Compare(a.AuthorityLevel, b.AuthorityLevel),
		cmp.Compare(a.Owner, b.Owner),
		cmp.Compare(a.PrecedenceKey, b.PrecedenceKey),
		cmp.Compare(a.Stance, b.Stance),
	)
}

func compareGap(a, b CoverageGap) int {
	return cmp.Or(cmp.Compare(a.Code, b.Code), cmp.Compare(a.Scope, b.Scope), cmp.Compare(a.Detail, b.Detail))
}

// clone is a deep copy of r.
func (r Record) clone() Record {
	c := r
	if r.Policy != nil {
		p := *r.Policy
		c.Policy = &p
	}
	if r.Outcome != nil {
		o := *r.Outcome
		c.Outcome = &o
	}
	c.Policies = slices.Clone(r.Policies)
	c.Requirements = slices.Clone(r.Requirements)
	for i := range c.Requirements {
		q := &c.Requirements[i]
		q.EvidenceRefs = slices.Clone(q.EvidenceRefs)
		q.SupportingRefs = slices.Clone(q.SupportingRefs)
		q.RefutingRefs = slices.Clone(q.RefutingRefs)
		q.ConflictRefs = slices.Clone(q.ConflictRefs)
	}
	c.Related = slices.Clone(r.Related)
	c.Reasons = slices.Clone(r.Reasons)
	c.Coverage.Gaps = slices.Clone(r.Coverage.Gaps)
	c.PolicyConflicts = slices.Clone(r.PolicyConflicts)
	for i := range c.PolicyConflicts {
		p := &c.PolicyConflicts[i]
		p.Policies = slices.Clone(p.Policies)
		p.Owners = slices.Clone(p.Owners)
	}
	return c
}
