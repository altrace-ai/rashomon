package intent

import (
	"slices"

	"github.com/altrace-ai/rashomon/v2/internal/spec"
	"github.com/altrace-ai/rashomon/v2/internal/steer/render"
	"github.com/altrace-ai/rashomon/v2/internal/steer/render/slot"
)

// OpeningRules is the project's trusted spec rules as the graph brief of a
// session's first prompt carries them, whatever paths each covers: a rule on a
// file the request does not name is one the agent is to know before its first
// edit. The rules of in, the request resolved, come first, so that what the
// request's own note would list is never what the slot's cap leaves out; in may
// be nil. A rule from an untrusted source is counted and never named (INV-2).
// The forms are the note's ladder, for the caller to print the first that fits:
// every rule with its why, every rule without, one rule and the count of the
// rest. nil when no rule is trusted.
func OpeningRules(sp *spec.Compiled, in *Intent) []slot.RuleRefs {
	if sp == nil {
		return nil
	}
	var rules []Rule
	withheld, named := 0, 0
	for _, r := range sp.Rules {
		t := trustOf(sp, r.Source)
		if !trusted(t) {
			withheld++
			continue
		}
		one := Rule{ID: r.Rule.ID, Trust: t, Why: ruleWords(r.Rule)}
		if in != nil && slices.ContainsFunc(in.Rules, func(x Rule) bool { return x.ID == one.ID }) {
			rules = slices.Insert(rules, named, one)
			named++
			continue
		}
		rules = append(rules, one)
	}
	if len(rules) == 0 {
		return nil
	}
	return []slot.RuleRefs{
		ruleRefs(rules, -1, 0, withheld, true),
		ruleRefs(rules, -1, 0, withheld, false),
		ruleRefs(rules, 1, 0, withheld, false),
	}
}

// ruleWords is what a note says of a rule: its why as written where the slot
// takes it, else its why and then its clause in the slot's charset, else "".
func ruleWords(r spec.Rule) string {
	if slot.Approved(r.Why).Validate() == nil {
		return r.Why
	}
	for _, s := range [...]string{r.Why, r.Clause} {
		if a, ok := render.SanitizeClause(s); ok {
			return string(a)
		}
	}
	return ""
}
