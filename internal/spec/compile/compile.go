// Package compile is the one place a candidate (a mined correction, a
// diagnosed failure) becomes a spec rule or gate, and the one test it must
// pass to do so (C3, Pre-Freeze Q1). It writes nothing and binds nothing: what
// it returns applies only once a person puts it in a spec and trusts it.
package compile

import (
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"io/fs"
	"slices"
	"strings"

	"github.com/altrace-ai/rashomon/v2/internal/episode"
	"github.com/altrace-ai/rashomon/v2/internal/secretshape"
	"github.com/altrace-ai/rashomon/v2/internal/spec"
	"github.com/altrace-ai/rashomon/v2/internal/trace"
)

// ReplayScore is what a candidate did when the sessions on record were
// replayed with it: TrueHits, the sessions with the failure it is for that it
// stopped; TargetSessions, how many sessions were marked as target failures;
// CleanSessions, the sessions without that failure that were replayed;
// FalseBlocks, how many of those it stopped.
type ReplayScore struct {
	TrueHits       int
	TargetSessions int
	FalseBlocks    int
	CleanSessions  int
}

// PassesGate is the promotion gate (Q1): a candidate that stopped any clean
// session never passes, one that was mined or inferred from sessions
// (spec.RuleOrigin.Mined) must also have hit its failure at least once and
// been replayed over at least one clean session (without one, no false block
// is no evidence, so the candidate stays advisory), and one a person declared,
// or a team pack carried, need have done neither. A nil origin is a
// hand-written rule.
func PassesGate(origin *spec.RuleOrigin, score ReplayScore) bool {
	if score.FalseBlocks != 0 {
		return false
	}
	if origin.Mined() {
		return score.TrueHits >= 1 && score.CleanSessions > 0
	}
	return true
}

// Candidate is a gate, a rule or both that wait for promotion, with where they
// came from and how they replayed. A nil Score is one that was not replayed,
// the zero ReplayScore.
type Candidate struct {
	Gate   *spec.Gate
	Rule   *spec.Rule
	Origin spec.RuleOrigin
	Score  *ReplayScore
}

// CorrectionRule is the rule that forbids the act rawKey, which a person
// corrected episodes times in sessions sessions on days days. shownKey is the
// key as it may print. It is nil where rawKey names no command or folder, or
// the masking hid a part of it: a rule on a masked word would match nothing.
// Its Origin is nil; CompileCorrectionCandidate says where it came from.
func CorrectionRule(rawKey, shownKey episode.Key, episodes, sessions, days int) *spec.Rule {
	r := &spec.Rule{
		Why:         fmt.Sprintf("Corrected %d times in %d sessions on %d days.", episodes, sessions, days),
		HardControl: "Ask the person before doing this, and wait for the answer.",
	}
	var words []string
	switch {
	case shownKey != rawKey:
		return nil
	case rawKey.Act.Class == trace.ActExec && rawKey.Act.Program != "":
		words = append([]string{rawKey.Act.Program}, strings.Fields(rawKey.Act.Verb)...)
		r.Kind, r.Command = string(spec.ForbidCommand), &spec.CommandMatch{Argv: words}
	case rawKey.Act.Class == trace.ActEdit && plainDir(rawKey.Scope.Dir):
		words = strings.Split(rawKey.Scope.Dir, "/")
		r.Kind, r.Paths = string(spec.ProtectPath), []string{rawKey.Scope.Dir + "/**"}
	default:
		return nil
	}
	r.ID = correctionID(words, rawKey)
	return r
}

// CompileCorrectionCandidate is CorrectionRule as a candidate of origin
// correction, not yet replayed; its Rule is nil where there is no rule.
func CompileCorrectionCandidate(rawKey, shownKey episode.Key, episodes, sessions, days int) Candidate {
	return Candidate{
		Rule:   CorrectionRule(rawKey, shownKey, episodes, sessions, days),
		Origin: spec.RuleOrigin{SourceKind: spec.OriginCorrection},
	}
}

// plainDir is a folder below the project root whose name a path pattern
// reads as itself.
func plainDir(dir string) bool {
	return dir != "." && fs.ValidPath(dir) && !strings.ContainsAny(dir, `*?[]{}\`)
}

// correctionID is an id in the spec's form: the act's words, cut to fit, and
// eight digits of the key's digest, so that no two drafts share one.
func correctionID(words []string, k episode.Key) string {
	sum := sha256.Sum256([]byte(fmt.Sprint(k)))
	tail := "-" + hex.EncodeToString(sum[:4])
	head := []byte("no")
	for _, c := range []byte(strings.ToLower("-" + strings.Join(words, "-"))) {
		if c >= 'a' && c <= 'z' || c >= '0' && c <= '9' {
			head = append(head, c)
		} else if head[len(head)-1] != '-' {
			head = append(head, '-')
		}
	}
	head = head[:min(len(head), spec.MaxIDBytes-len(tail))]
	return strings.TrimRight(string(head), "-") + tail
}

// Gone is whether redaction took a word out of words, what a gate or rule
// matches, or one of them is shaped like a secret: the first would match
// nothing, and one that holds nothing is worse than none, and the second would
// put the secret in a file. extraMarkers are the caller's own redaction marks.
func Gone(words []string, extraMarkers ...string) bool {
	return slices.ContainsFunc(words, func(w string) bool {
		return strings.Contains(w, secretshape.Redacted) || secretshape.Secretish(w) ||
			slices.ContainsFunc(extraMarkers, func(m string) bool { return strings.Contains(w, m) })
	})
}

// BuildSpec is the spec file of the candidates that may be promoted, in their
// order: each that passes PassesGate and matches no word that is Gone, each id
// once among gates and rules together, and no more than a spec holds. One with
// a SourceKind carries its origin. The candidates are not changed. The error
// is spec.Parse's of the file: a candidate no spec could state.
func BuildSpec(candidates []Candidate) (spec.File, error) {
	f := spec.File{RashomonSpec: 1}
	ids := map[string]bool{}
	fresh := func(id string) bool {
		was := ids[id]
		ids[id] = true
		return !was
	}
	for _, c := range candidates {
		var score ReplayScore
		if c.Score != nil {
			score = *c.Score
		}
		if !PassesGate(&c.Origin, score) {
			continue
		}
		if g := c.Gate; g != nil && !Gone(g.Argv) && len(f.Gates) < spec.MaxGates && fresh(g.ID) {
			gate := *g
			gate.Origin = stamped(c.Origin, g.Origin)
			f.Gates = append(f.Gates, gate)
		}
		if r := c.Rule; r != nil && !Gone(matched(r)) && len(f.Rules) < spec.MaxRules && fresh(r.ID) {
			rule := *r
			rule.Origin = stamped(c.Origin, r.Origin)
			f.Rules = append(f.Rules, rule)
		}
	}
	b, err := json.Marshal(f)
	if err != nil {
		return spec.File{}, err
	}
	if _, _, err := spec.Parse(b); err != nil {
		return spec.File{}, fmt.Errorf("compile: the candidates do not read as a spec file: %w", err)
	}
	return f, nil
}

// stamped is o as an origin of its own, or was where o names no source.
func stamped(o spec.RuleOrigin, was *spec.RuleOrigin) *spec.RuleOrigin {
	if o.SourceKind == "" {
		return was
	}
	return &o
}

// matched is the paths and command words a rule matches.
func matched(r *spec.Rule) []string {
	words := slices.Clone(r.Paths)
	if r.Command != nil {
		words = append(words, r.Command.Argv...)
	}
	return words
}
