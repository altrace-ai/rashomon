package main

import (
	"github.com/altrace-ai/rashomon/v2/internal/graph/engine"
	"github.com/altrace-ai/rashomon/v2/internal/intent"
	"github.com/altrace-ai/rashomon/v2/internal/spec"
	"github.com/altrace-ai/rashomon/v2/internal/store"
)

type promptSilenceIn struct {
	Frame      engine.Frame
	Verb       intent.Verb
	Brief      engine.Brief
	WholeIndex bool
	HasRules   bool
	OwedOrRed  bool
}

// suppressGraphPreflight returns true when UserPromptSubmit must inject 0 graph
// tokens. Never suppresses when OwedOrRed holds; never suppresses a zero-blast
// edit unless WholeIndex is proven.
func suppressGraphPreflight(in promptSilenceIn) bool {
	if in.OwedOrRed {
		return false
	}
	if in.Verb == intent.VerbDocument || in.Verb == intent.VerbQuery {
		if len(in.Frame.Verbs) == 0 || in.Frame.ReadOnly() {
			return !in.HasRules
		}
		return false
	}
	if in.Verb == "" && in.Frame.ReadOnly() {
		return !in.HasRules
	}
	if in.Brief.Empty() {
		return true
	}
	if in.WholeIndex && !briefHasCausalDelta(in.Brief) && !in.HasRules {
		return true
	}
	return false
}

// briefHasCausalDelta reports whether b carries at least one consumer, reuse
// target, contract/table hub, or knowledge obligation beyond echoing leaf files.
func briefHasCausalDelta(b engine.Brief) bool {
	n := min(b.Kept, len(b.Lines))
	for _, l := range b.Lines[:n] {
		if _, ok := l.Slot.Contract(); ok {
			return true
		}
		if _, ok := l.Slot.Table(); ok {
			return true
		}
		if _, ok := l.Slot.Knowledge(); ok {
			return true
		}
		if l.Role == engine.RoleConsumer || l.Role == engine.RoleReuse {
			return true
		}
		if u, ok := l.Slot.Unit(); ok && len(u.Consumers) > 0 {
			return true
		}
	}
	return len(b.Expanded) > 0
}

// unitBriefHasProdBlast suppresses PostToolUse UnitBriefs whose only consumers
// are tests and that carry zero knowledge, contract, or table obligations.
func unitBriefHasProdBlast(b engine.Brief, whole bool) bool {
	if !whole {
		return true
	}
	n := min(b.Kept, len(b.Lines))
	for _, l := range b.Lines[:n] {
		if _, ok := l.Slot.Knowledge(); ok {
			return true
		}
		if _, ok := l.Slot.Contract(); ok {
			return true
		}
		if _, ok := l.Slot.Table(); ok {
			return true
		}
		if c, ok := l.Slot.Code(); ok && c.Role != "" && !c.IsTestConsumer() {
			return true
		}
	}
	return false
}

// isReadOnlyPrompt reports whether prompt parses as pure document/inspect/show.
func isReadOnlyPrompt(prompt []byte, cut bool) bool {
	in := intent.Resolve(prompt, cut, intent.Project{})
	if in.Verb != "" && in.Verb != intent.VerbDocument && in.Verb != intent.VerbQuery && in.Verb != intent.VerbOther {
		return false
	}
	return engine.Parse(string(prompt)).ReadOnly()
}

// canStandFirstAt reports whether standsFirst may evaluate this prompt: either
// Turn 1 (run.LastSeq() == 0) or the first mutating prompt after an earlier
// read-only Turn 1 filed a spec_event without delivering any steer line.
func canStandFirstAt(st *store.Store, run *store.Run, session string, prompt []byte, cut bool) bool {
	if isReadOnlyPrompt(prompt, cut) {
		return false
	}
	if run.LastSeq() == 0 {
		return true
	}
	if len(run.SpecEvents) == 0 {
		return false
	}
	for _, ex := range run.Executions {
		switch ex.ToolName {
		case "Read", "Grep", "Glob", "LS", "View":
		default:
			return false
		}
	}
	lines, _, _ := st.ReadSteer(session)
	return len(lines) == 0
}

// applySilenceGate evaluates prompt-level zero-noise suppression after graph
// brief and intent resolution, returning whether the graph brief stays and
// whether the entire read-only prompt should emit 0 bytes.
func applySilenceGate(p *pendingPayload, in *intent.Intent, sp *spec.Compiled, hasLessons bool, gb indexBrief, briefed, done, graphNote bool) (keepGraph, silenceAll bool) {
	var verb intent.Verb
	hasRules := hasLessons
	if in != nil {
		verb = in.Verb
		hasRules = hasRules || len(in.Rules) > 0
	} else {
		probe := intent.Resolve(p.Prompt, p.PromptCut, intent.Project{Spec: sp})
		verb = probe.Verb
		hasRules = hasRules || len(probe.Rules) > 0
	}
	if !hasRules && sp != nil {
		for _, r := range sp.Rules {
			if spec.RuleTrust(sp.TrustOf(r.Source)) {
				hasRules = true
				break
			}
		}
	}
	keepGraph = graphNote && !suppressGraphPreflight(promptSilenceIn{
		Frame:      gb.Brief.Roles.Frame,
		Verb:       verb,
		Brief:      gb.Brief,
		WholeIndex: gb.WholeIndex,
		HasRules:   hasRules,
		OwedOrRed:  p.owed.Seq > 0 || p.unverified || briefed,
	})
	silenceAll = isReadOnlyPrompt(p.Prompt, p.PromptCut) && !hasRules && p.owed.Seq <= 0 && !p.unverified && !briefed && !done && !keepGraph
	return keepGraph, silenceAll
}
