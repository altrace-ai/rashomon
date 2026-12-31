package main

import (
	"slices"
	"strings"

	"github.com/altrace-ai/rashomon/v2/internal/spec"
	"github.com/altrace-ai/rashomon/v2/internal/steer"
)

func withSessionDirectives(sp *spec.Compiled, rules []spec.DeclaredRule) *spec.Compiled {
	if len(rules) == 0 {
		return sp
	}
	out := spec.Compiled{Trust: spec.Builtin}
	if sp != nil {
		out = *sp
		out.Rules = slices.Clone(sp.Rules)
	}
	out.Rules = append(out.Rules, rules...)
	return &out
}

// policyID is a spec rule's id in the form a violation is named by
// (steer.ValidRuleID): a spec's id may hold a dot or an underscore, and one that
// reads as a secret still enforces its rule. The record holds the rule's own.
func policyID(id string) string {
	id = strings.NewReplacer(".", "-", "_", "-").Replace(id)
	if !steer.ValidRuleID(id) {
		return "spec-rule"
	}
	return id
}
