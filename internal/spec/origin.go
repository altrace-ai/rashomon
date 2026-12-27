package spec

import (
	"slices"
	"time"
)

// The kinds of RuleOrigin.SourceKind (C3, Pre-Freeze Q1). The first three are
// mined or inferred from sessions: a candidate of theirs must hit its target
// failure at least once on replay before it is promoted. The rest are
// declared by a person (a spec author, a session directive) or carried in a
// digest-sealed team pack, and need only never block clean history.
const (
	OriginCorrection = "correction" // learn corrections
	OriginEpisode    = "episode"    // learn mine
	OriginDiagnose   = "diagnose"   // rashomon diagnose
	OriginDeclared   = "declared"   // written by the spec's author
	OriginDirective  = "directive"  // a standing session directive
	OriginTeamPack   = "teampack"   // a digest-sealed altrace team pack
)

// OriginKinds is the closed list of RuleOrigin.SourceKind values. A function,
// not a package variable, so nothing is built at load (RES-2).
func OriginKinds() []string {
	return []string{OriginCorrection, OriginEpisode, OriginDiagnose, OriginDeclared, OriginDirective, OriginTeamPack}
}

// Mined reports whether a rule of this origin was mined or inferred from
// sessions, so its promotion needs TrueHits >= 1 as well as FalseBlocks == 0
// (Q1). A nil origin is a hand-written rule: declared, not mined.
func (o *RuleOrigin) Mined() bool {
	if o == nil {
		return false
	}
	switch o.SourceKind {
	case OriginCorrection, OriginEpisode, OriginDiagnose:
		return true
	}
	return false
}

// originKeys is the keys of an origin object, in RuleOrigin's order.
func originKeys() []string {
	return []string{"source_kind", "source_ref", "valid_from", "invalid_at"}
}

// origin reads a rule's or gate's origin object: source_kind from
// OriginKinds, source_ref plain text of at most MaxWhyRunes runes, and the
// two instants RFC 3339 in UTC.
func (r *reader) origin(n *node) *RuleOrigin {
	f := r.object(n, originKeys()...)
	o := &RuleOrigin{}
	o.SourceKind = field(r, f, "source_kind", true, r.oneOf(OriginKinds()))
	o.SourceRef = field(r, f, "source_ref", false, r.why)
	o.ValidFrom = field(r, f, "valid_from", false, r.instant)
	o.InvalidAt = field(r, f, "invalid_at", false, r.instant)
	return o
}

// instant reads an RFC 3339 instant written in UTC ("Z"), as a team pack's
// expiry is; any other spelling is refused as the wrong type.
func (r *reader) instant(n *node) string {
	s := r.plain(n)
	if r.err != nil {
		return ""
	}
	t, err := time.Parse(time.RFC3339, s)
	if err != nil || t.UTC().Format(time.RFC3339) != s {
		r.fail(ReasonType, 0)
		return ""
	}
	return s
}

// WithOrigin is rules with o set on every rule that has none, each a copy;
// the input is not mutated.
func WithOrigin(rules []Rule, o RuleOrigin) []Rule {
	out := slices.Clone(rules)
	for i := range out {
		if out[i].Origin == nil {
			c := o
			out[i].Origin = &c
		}
	}
	return out
}
