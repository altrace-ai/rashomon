package render

// The task-preflight rows that carry a last line of another source: an
// approved lesson (LEARN-RIDE1) or the project's toolchain constraint (C4).
// A rider goes on the note the prompt already gets rather than in a finding of
// its own, so it never takes the call's one note from the preflight or from
// the graph brief. Kept apart from render.go for Law 10.

import (
	"path"
	"reflect"
	"slices"

	"github.com/altrace-ai/rashomon/v2/internal/steer/pattern"
	"github.com/altrace-ai/rashomon/v2/internal/steer/render/slot"
)

// lessonRide is the line a lesson takes at the end of a preflight note: the
// words of its own learned-fact row, its text in quotes.
const lessonRide = "\nlesson {lesson}, approved for this project: {text}"

// toolchainRide is the line a toolchain constraint takes there, its text in
// quotes; toolchainLine is the same line with no note before it.
const (
	toolchainLine = "toolchain constraint: {toolchain}"
	toolchainRide = "\n" + toolchainLine
)

// TaskPreflightToolchainBinding is the toolchain constraint alone under the
// preflight's header, for a prompt with no other note to carry it.
type TaskPreflightToolchainBinding struct {
	ToolchainRider slot.Approved `slot:"toolchain"`
}

// TaskPreflightRiderBinding is TaskPreflightBinding with the toolchain
// constraint as the model's last line.
type TaskPreflightRiderBinding struct {
	Paths          slot.PathSet  `slot:"paths"`
	Rules          slot.RuleRefs `slot:"rules"`
	Gates          slot.GateRefs `slot:"gates"`
	Source         slot.Enum     `slot:"source"`
	Evidence       slot.EnumList `slot:"evidence"`
	Unknown        slot.EnumList `slot:"unknown"`
	ToolchainRider slot.Approved `slot:"toolchain"`
}

// TaskPreflightFirstRiderBinding is TaskPreflightFirstBinding with it.
type TaskPreflightFirstRiderBinding struct {
	Instructions   slot.PathSet  `slot:"instructions"`
	Manifests      slot.PathSet  `slot:"manifests"`
	GoDirs         slot.Count    `slot:"go_dirs"`
	Paths          slot.PathSet  `slot:"paths"`
	Rules          slot.RuleRefs `slot:"rules"`
	Gates          slot.GateRefs `slot:"gates"`
	Source         slot.Enum     `slot:"source"`
	Evidence       slot.EnumList `slot:"evidence"`
	Unknown        slot.EnumList `slot:"unknown"`
	ToolchainRider slot.Approved `slot:"toolchain"`
}

// TaskPreflightGraphRiderBinding is the graph brief with it: four graph lines,
// one fewer than TaskPreflightGraphBinding's, so the header, the lines and the
// rider are the briefing cap's six.
type TaskPreflightGraphRiderBinding struct {
	Rev            slot.Revision  `slot:"rev"`
	Matched        slot.Count     `slot:"matched"`
	Reached        slot.Count     `slot:"reached"`
	Line1          slot.GraphLine `slot:"line1"`
	Line2          slot.GraphLine `slot:"line2"`
	Line3          slot.GraphLine `slot:"line3"`
	Line4          slot.GraphLine `slot:"line4"`
	ToolchainRider slot.Approved  `slot:"toolchain"`
}

// TaskPreflightGraphRulesBinding is the graph brief of a session's first prompt
// with the project's spec rules as its last line: four graph lines, so with the
// header they are the briefing cap's six.
type TaskPreflightGraphRulesBinding struct {
	Rev     slot.Revision  `slot:"rev"`
	Matched slot.Count     `slot:"matched"`
	Reached slot.Count     `slot:"reached"`
	Line1   slot.GraphLine `slot:"line1"`
	Line2   slot.GraphLine `slot:"line2"`
	Line3   slot.GraphLine `slot:"line3"`
	Line4   slot.GraphLine `slot:"line4"`
	Rules   slot.RuleRefs  `slot:"rules"`
}

// TaskPreflightGraphRulesRiderBinding is that brief with the toolchain
// constraint after the rules, and one graph line fewer for it.
type TaskPreflightGraphRulesRiderBinding struct {
	Rev            slot.Revision  `slot:"rev"`
	Matched        slot.Count     `slot:"matched"`
	Reached        slot.Count     `slot:"reached"`
	Line1          slot.GraphLine `slot:"line1"`
	Line2          slot.GraphLine `slot:"line2"`
	Line3          slot.GraphLine `slot:"line3"`
	Rules          slot.RuleRefs  `slot:"rules"`
	ToolchainRider slot.Approved  `slot:"toolchain"`
}

// graphRulesRide is the line the rules take there, the words of the request
// note's own rules line.
const graphRulesRide = "\nspec rules that apply: {rules}"

// templatesRide is the task-preflight rows with a rider. The two that carry a
// lesson (LEARN-RIDE1) are the later prompts' note, with its unknowns line and
// without it; the first prompt's note has none. A row's id ends in "-rider/v1"
// where it carries the toolchain constraint and nowhere else: that is how the
// prompt path knows the session was given it.
func templatesRide() map[templateKey]template {
	return map[templateKey]template{
		{pattern.TaskPreflight, reflect.TypeOf(TaskPreflightLessonBinding{})}: {
			id:     "task-preflight-lesson/v3",
			format: preflightHead + preflightKnown + lessonRide,
			aside:  preflightEvidence + preflightUnknown,
			sparse: true,
		},
		{pattern.TaskPreflight, reflect.TypeOf(TaskPreflightLessonKnownBinding{})}: {
			id:     "task-preflight-lesson-known/v3",
			format: preflightHead + preflightKnown + lessonRide,
			aside:  preflightEvidence,
			sparse: true,
		},
		{pattern.TaskPreflight, reflect.TypeOf(TaskPreflightToolchainBinding{})}: {
			id:     "task-preflight-toolchain/v1",
			format: preflightHead + toolchainLine,
			sparse: true,
		},
		{pattern.TaskPreflight, reflect.TypeOf(TaskPreflightRiderBinding{})}: {
			id:     "task-preflight-rider/v1",
			format: preflightHead + preflightKnown + toolchainRide,
			aside:  preflightEvidence + preflightUnknown,
			sparse: true,
		},
		{pattern.TaskPreflight, reflect.TypeOf(TaskPreflightFirstRiderBinding{})}: {
			id:     "task-preflight-first-rider/v1",
			format: preflightHead + preflightKnown + toolchainRide,
			aside:  firstBrief + preflightEvidence + preflightUnknown,
			sparse: true,
		},
		{pattern.TaskPreflight, reflect.TypeOf(TaskPreflightGraphRiderBinding{})}: {
			id:     "task-preflight-graph-rider/v1",
			format: graphHead + "{line1}\n{line2}\n{line3}\n{line4}" + toolchainRide,
			sparse: true,
		},
		{pattern.TaskPreflight, reflect.TypeOf(TaskPreflightGraphRulesBinding{})}: {
			id:     "task-preflight-graph-rules/v1",
			format: graphHead + "{line1}\n{line2}\n{line3}\n{line4}" + graphRulesRide,
			sparse: true,
		},
		{pattern.TaskPreflight, reflect.TypeOf(TaskPreflightGraphRulesRiderBinding{})}: {
			id:     "task-preflight-graph-rules-rider/v1",
			format: graphHead + "{line1}\n{line2}\n{line3}" + graphRulesRide + toolchainRide,
			sparse: true,
		},
	}
}

// AttachGraphRules is the graph brief m with rules as its last line, and rec, its
// record form or the zero Message where it has none, with the same, each rebuilt
// from its own slots, and true; or zero Messages and false where rules lists
// none, either is no graph brief, or either is over the briefing cap with them.
// A brief of five lines gives up one for the rules. The lines the unit's line
// already tells (toldByUnit) are put last, so that they are what is given up,
// here and to the toolchain constraint after (AttachToolchainRider), before a
// line that alone names a caller. The order is read from m, whose lines hold
// their paths, and is rec's too.
func AttachGraphRules(m, rec Message, rules slot.RuleRefs) (Message, Message, bool) {
	order := lineOrder(m)
	out, ok := withGraphRules(m, order, rules)
	if !ok || rec.template == "" {
		return out, Message{}, ok
	}
	outRec, ok := withGraphRules(rec, order, rules)
	if !ok {
		return Message{}, Message{}, false
	}
	return out, outRec, true
}

func withGraphRules(m Message, order [GraphLineSlots]int, rules slot.RuleRefs) (Message, bool) {
	if m.template != "task-preflight-graph/v1" || !rules.Lists() {
		return Message{}, false
	}
	r := slotReader{slots: m.slots}
	lines := graphLinesOf(&r)
	binding := TaskPreflightGraphRulesBinding{
		Rev: slotAs[slot.Revision](&r, "rev"), Matched: slotAs[slot.Count](&r, "matched"), Reached: slotAs[slot.Count](&r, "reached"),
		Line1: lines[order[0]], Line2: lines[order[1]], Line3: lines[order[2]], Line4: lines[order[3]],
		Rules: rules,
	}
	if r.missing {
		return Message{}, false
	}
	out, err := New(pattern.TaskPreflight, binding)
	return out, err == nil
}

// graphLinesOf is the five line slots of a graph brief.
func graphLinesOf(r *slotReader) [GraphLineSlots]slot.GraphLine {
	return [...]slot.GraphLine{slotAs[slot.GraphLine](r, "line1"), slotAs[slot.GraphLine](r, "line2"),
		slotAs[slot.GraphLine](r, "line3"), slotAs[slot.GraphLine](r, "line4"), slotAs[slot.GraphLine](r, "line5")}
}

// lineOrder is m's lines by index: those that tell something of their own as
// they are ranked, then those of files only related to the unit, then those the
// unit's line tells, the ones that tell least last, and the empty ones after all.
func lineOrder(m Message) [GraphLineSlots]int {
	lines := graphLinesOf(&slotReader{slots: m.slots})
	var unit slot.UnitFact
	for _, l := range lines {
		if u, ok := l.Unit(); ok {
			unit = u
			break
		}
	}
	order := [GraphLineSlots]int{0, 1, 2, 3, 4}
	slices.SortStableFunc(order[:], func(a, b int) int { return toldByUnit(unit, lines[a]) - toldByUnit(unit, lines[b]) })
	return order
}

// toldByUnit is how readily l is given up beside the unit's line u: 0 for a line
// of the unit, or of a role, with something of its own to tell, 1 for a file
// outside the unit that is only related to it, 2 for a file u names among its
// consumers, 3 for a file of the unit that only declares what u says is declared
// there, 4 for no line. With no unit's line every line is 0.
func toldByUnit(u slot.UnitFact, l slot.GraphLine) int {
	if !l.Lists() {
		return 4
	}
	c, ok := l.Code()
	if !ok || u.Path == "" || len(c.Lessons) > 0 {
		return 0
	}
	more := l.More() != (slot.Counts{}) || len(c.Consts)+len(c.Writes)+len(c.Reads)+len(c.Imports) > 0
	switch inUnit := path.Dir(string(c.Path)) == string(u.Path); {
	case !more && slices.Contains(u.Consumers, c.Path):
		return 2
	case !inUnit && c.Role == "":
		return 1
	case !more && inUnit && len(c.Names) > 0 && len(c.Calls) == 0 &&
		!slices.ContainsFunc(c.Names, func(n slot.Ident) bool { return !slices.Contains(u.Names, n) }):
		return 3
	}
	return 0
}

// NewToolchainPreflight is the note for a prompt that has no other: the
// preflight's header and the toolchain constraint.
func NewToolchainPreflight(rider slot.Approved) (Message, error) {
	return New(pattern.TaskPreflight, TaskPreflightToolchainBinding{ToolchainRider: rider})
}

// AttachToolchainRider is m with the toolchain constraint as its last line,
// rebuilt from m's own slots, and true; or the zero Message and false where
// Approved refuses rider, m is not one of the four notes that carry one (the
// graph brief, alone or with the spec's rules, a later prompt's note, the first
// prompt's), or the two together are over the briefing cap, so the caller keeps
// m as it was. A graph brief of five lines gives up its fifth, the lowest
// ranked, for the rider, and one that carries the rules its fourth.
func AttachToolchainRider(m Message, rider slot.Approved) (Message, bool) {
	if rider.Validate() != nil {
		return Message{}, false
	}
	r := slotReader{slots: m.slots}
	var binding any
	switch m.template {
	case "task-preflight-graph/v1":
		binding = TaskPreflightGraphRiderBinding{
			Rev: slotAs[slot.Revision](&r, "rev"), Matched: slotAs[slot.Count](&r, "matched"), Reached: slotAs[slot.Count](&r, "reached"),
			Line1: slotAs[slot.GraphLine](&r, "line1"), Line2: slotAs[slot.GraphLine](&r, "line2"),
			Line3: slotAs[slot.GraphLine](&r, "line3"), Line4: slotAs[slot.GraphLine](&r, "line4"),
			ToolchainRider: rider,
		}
	case "task-preflight-graph-rules/v1":
		binding = TaskPreflightGraphRulesRiderBinding{
			Rev: slotAs[slot.Revision](&r, "rev"), Matched: slotAs[slot.Count](&r, "matched"), Reached: slotAs[slot.Count](&r, "reached"),
			Line1: slotAs[slot.GraphLine](&r, "line1"), Line2: slotAs[slot.GraphLine](&r, "line2"), Line3: slotAs[slot.GraphLine](&r, "line3"),
			Rules: slotAs[slot.RuleRefs](&r, "rules"), ToolchainRider: rider,
		}
	case "task-preflight/v3":
		binding = TaskPreflightRiderBinding{
			Paths: slotAs[slot.PathSet](&r, "paths"), Rules: slotAs[slot.RuleRefs](&r, "rules"), Gates: slotAs[slot.GateRefs](&r, "gates"),
			Source: slotAs[slot.Enum](&r, "source"), Evidence: slotAs[slot.EnumList](&r, "evidence"), Unknown: slotAs[slot.EnumList](&r, "unknown"),
			ToolchainRider: rider,
		}
	case "task-preflight-first/v3":
		binding = TaskPreflightFirstRiderBinding{
			Instructions: slotAs[slot.PathSet](&r, "instructions"), Manifests: slotAs[slot.PathSet](&r, "manifests"), GoDirs: slotAs[slot.Count](&r, "go_dirs"),
			Paths: slotAs[slot.PathSet](&r, "paths"), Rules: slotAs[slot.RuleRefs](&r, "rules"), Gates: slotAs[slot.GateRefs](&r, "gates"),
			Source: slotAs[slot.Enum](&r, "source"), Evidence: slotAs[slot.EnumList](&r, "evidence"), Unknown: slotAs[slot.EnumList](&r, "unknown"),
			ToolchainRider: rider,
		}
	default:
		return Message{}, false
	}
	if r.missing {
		return Message{}, false
	}
	out, err := New(pattern.TaskPreflight, binding)
	return out, err == nil
}

// slotReader reads a message's slots back by name; missing is set once one is
// absent or of another type.
type slotReader struct {
	slots   []Slot
	missing bool
}

// slotAs is the slot called name as a T.
func slotAs[T slot.Value](r *slotReader, name string) T {
	for _, s := range r.slots {
		if v, ok := s.Value.(T); ok && s.Name == name {
			return v
		}
	}
	r.missing = true
	var zero T
	return zero
}
