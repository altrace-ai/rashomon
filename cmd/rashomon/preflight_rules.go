package main

import (
	"slices"

	"github.com/altrace-ai/rashomon/v2/internal/intent"
	"github.com/altrace-ai/rashomon/v2/internal/spec"
	"github.com/altrace-ai/rashomon/v2/internal/steer"
	"github.com/altrace-ai/rashomon/v2/internal/steer/pattern"
	"github.com/altrace-ai/rashomon/v2/internal/steer/render"
	"github.com/altrace-ai/rashomon/v2/internal/steer/render/slot"
)

// withOpeningRules is the first prompt's findings with the project's trusted
// spec rules on the graph brief (intent.OpeningRules, render.AttachGraphRules).
// The prompt is told one note, and at the first one the agent needs both who
// uses the code it is about to change and what the project does not allow. The
// request's note, where rules were all it had to say, then has nothing the
// brief does not: it becomes a flag behind the brief, as a note that lists only
// paths is (card RV1, item 4). A note that lists a gate or carries a lesson
// keeps its place, and so does every note where the rules do not fit the brief.
// At a later prompt (opening false: the session has a recorded call or a steer
// line) found stands as it is: there a rule's note holds its place over the
// brief.
func withOpeningRules(found []steer.Finding, opening bool, sp *spec.Compiled, in *intent.Intent) []steer.Finding {
	at := slices.IndexFunc(found, func(f steer.Finding) bool { return f.Pattern == pattern.TaskPreflight && f.Key == keyGraph })
	if !opening || at < 0 {
		return found
	}
	for _, rules := range intent.OpeningRules(sp, in) {
		f := found[at]
		m, rec, ok := render.AttachGraphRules(f.Message, f.Record, rules)
		if !ok {
			continue
		}
		f.Message, f.Record = m, rec
		found[at] = f
		if n := slices.IndexFunc(found, rulesOnlyNote); n >= 0 {
			found[n].MaxLevel = steer.LevelFlag
			// The brief is the note delivered, so it is first in line for the
			// toolchain constraint too (withToolchainNote).
			found = slices.Insert(slices.Delete(found, at, at+1), 0, f)
		}
		return found
	}
	return found
}

// attached is f with attach done to its message and, where the record scope
// keeps digests (f.Record set), to its record form from that form's own slots,
// so the steer line never holds the paths the message prints; false, and f is
// to stand as it was, where either refuses.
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

// rulesOnlyNote reports whether f is the request's note with no gate on it and
// no lesson: a note with a lesson is of another template.
func rulesOnlyNote(f steer.Finding) bool {
	return f.Pattern == pattern.TaskPreflight && f.Message.Template() == "task-preflight/v3" &&
		!slices.ContainsFunc(f.Message.Slots(), func(s render.Slot) bool {
			g, ok := s.Value.(slot.GateRefs)
			return ok && g.Lists()
		})
}
