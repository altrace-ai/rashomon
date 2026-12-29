package main

import (
	"slices"
	"sort"

	"github.com/altrace-ai/rashomon/v2/internal/intent"
	"github.com/altrace-ai/rashomon/v2/internal/spec"
	"github.com/altrace-ai/rashomon/v2/internal/steer"
	"github.com/altrace-ai/rashomon/v2/internal/steer/pattern"
	"github.com/altrace-ai/rashomon/v2/internal/steer/render"
	"github.com/altrace-ai/rashomon/v2/internal/steer/render/slot"
)

// maxPromptRules caps prompt-rendered negative/spec rules at 4 (CSE compliance
// threshold); excess SevHardControl rules enforce at 0 tokens in PreToolUse/Stop.
const maxPromptRules = 4

func withOpeningRules(found []steer.Finding, opening bool, sp *spec.Compiled, in *intent.Intent) []steer.Finding {
	at := slices.IndexFunc(found, func(f steer.Finding) bool { return f.Pattern == pattern.TaskPreflight && f.Key == keyGraph })
	if !opening || at < 0 {
		return found
	}
	for _, rules := range cappedOpeningRules(sp, in) {
		f := found[at]
		m, rec, ok := render.AttachGraphRules(f.Message, f.Record, rules)
		if !ok {
			continue
		}
		f.Message, f.Record = m, rec
		found[at] = f
		if n := slices.IndexFunc(found, rulesOnlyNote); n >= 0 {
			found[n].MaxLevel = steer.LevelFlag
			found = slices.Insert(slices.Delete(found, at, at+1), 0, f)
		}
		return found
	}
	return found
}

// capPromptRules orders in.Rules by (TouchesNamedPath DESC, IsHardControl ASC, ID ASC)
// and caps prompt-rendered rules at maxPromptRules, offloading excess hard controls.
func capPromptRules(sp *spec.Compiled, in *intent.Intent) {
	if in == nil || len(in.Rules) <= maxPromptRules {
		return
	}
	byID := compiledRulesByID(sp)
	sort.SliceStable(in.Rules, func(i, j int) bool {
		ri, rj := byID[in.Rules[i].ID], byID[in.Rules[j].ID]
		ti, tj := touchesNamedPath(ri, in.Paths), touchesNamedPath(rj, in.Paths)
		if ti != tj {
			return ti
		}
		hi, hj := isHardControlRule(ri), isHardControlRule(rj)
		if hi != hj {
			return !hi
		}
		return in.Rules[i].ID < in.Rules[j].ID
	})
	in.Rules = in.Rules[:maxPromptRules]
}

func cappedOpeningRules(sp *spec.Compiled, in *intent.Intent) []slot.RuleRefs {
	candidates := intent.OpeningRules(sp, in)
	if len(candidates) == 0 || sp == nil {
		return candidates
	}
	byID := compiledRulesByID(sp)
	var namedPaths []string
	if in != nil {
		namedPaths = in.Paths
	}
	first := candidates[0].Items()
	if len(first)+candidates[0].More() <= maxPromptRules {
		return candidates
	}
	ordered := orderedTrustedRules(sp, byID, namedPaths)
	if len(ordered) == 0 {
		return candidates
	}
	if len(ordered) > maxPromptRules {
		ordered = ordered[:maxPromptRules]
	}
	withheld := candidates[0].Withheld()
	withWhy := make([]slot.RuleRef, len(ordered))
	noWhy := make([]slot.RuleRef, len(ordered))
	for i, dr := range ordered {
		trust := slot.NewEnum(slot.EnumTrust, string(sp.TrustOf(dr.Source)))
		why, _ := render.SanitizeClause(dr.Rule.Why)
		if why == "" {
			why, _ = render.SanitizeClause(dr.Rule.Clause)
		}
		withWhy[i] = slot.RuleRef{ID: dr.Rule.ID, Trust: trust, Why: why}
		noWhy[i] = slot.RuleRef{ID: dr.Rule.ID, Trust: trust}
	}
	return []slot.RuleRefs{
		slot.NewRuleRefs(withWhy, 0, 0, withheld),
		slot.NewRuleRefs(noWhy, 0, 0, withheld),
		slot.NewRuleRefs(noWhy[:1], max(0, len(noWhy)-1), 0, withheld),
	}
}

func orderedTrustedRules(sp *spec.Compiled, byID map[string]spec.Rule, namedPaths []string) []spec.DeclaredRule {
	var out []spec.DeclaredRule
	for _, dr := range sp.Rules {
		switch sp.TrustOf(dr.Source) {
		case spec.Trusted, spec.Managed, spec.Builtin:
			out = append(out, dr)
		}
	}
	sort.SliceStable(out, func(i, j int) bool {
		ri, rj := out[i].Rule, out[j].Rule
		ti, tj := touchesNamedPath(ri, namedPaths), touchesNamedPath(rj, namedPaths)
		if ti != tj {
			return ti
		}
		hi, hj := isHardControlRule(ri), isHardControlRule(rj)
		if hi != hj {
			return !hi
		}
		return ri.ID < rj.ID
	})
	_ = byID
	return out
}

func compiledRulesByID(sp *spec.Compiled) map[string]spec.Rule {
	if sp == nil {
		return nil
	}
	out := make(map[string]spec.Rule, len(sp.Rules))
	for _, dr := range sp.Rules {
		out[dr.Rule.ID] = dr.Rule
	}
	return out
}

func touchesNamedPath(r spec.Rule, paths []string) bool {
	return len(r.Paths) > 0 && slices.ContainsFunc(paths, r.Covers)
}

func isHardControlRule(r spec.Rule) bool {
	if r.HardControl != "" {
		return true
	}
	switch r.Kind {
	case "protect", "forbid_pattern", "command_rule":
		return true
	}
	return false
}

func attached(f steer.Finding, attach func(render.Message) (render.Message, bool)) (steer.Finding, bool) {
	m, ok := attach(f.Message)
	if !ok {
		return f, false
	}
	if f.Record.Template() != "" {
		rec, ok := attach(f.Record)
		if !ok {
			return f, false
		}
		f.Record = rec
	}
	f.Message = m
	return f, true
}

func rulesOnlyNote(f steer.Finding) bool {
	return f.Pattern == pattern.TaskPreflight && f.Message.Template() == "task-preflight/v3" &&
		!slices.ContainsFunc(f.Message.Slots(), func(s render.Slot) bool {
			g, ok := s.Value.(slot.GateRefs)
			return ok && g.Lists()
		})
}
