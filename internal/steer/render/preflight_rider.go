package render

// The task-preflight rows that carry a last line of another source: an
// approved lesson (LEARN-RIDE1) or the project's toolchain constraint (C4).
// A rider goes on the note the prompt already gets rather than in a finding of
// its own, so it never takes the call's one note from the preflight or from
// the graph brief. Kept apart from render.go for Law 10.

import (
	"reflect"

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

// templatesRide is the task-preflight rows with a rider. The two that carry a
// lesson (LEARN-RIDE1) are the later prompts' note, with its unknowns line and
// without it; the first prompt's note has none.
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
	}
}

// NewToolchainPreflight is the note for a prompt that has no other: the
// preflight's header and the toolchain constraint.
func NewToolchainPreflight(rider slot.Approved) (Message, error) {
	return New(pattern.TaskPreflight, TaskPreflightToolchainBinding{ToolchainRider: rider})
}

// AttachToolchainRider is m with the toolchain constraint as its last line,
// rebuilt from m's own slots, and true; or the zero Message and false where
// Approved refuses rider, m is not one of the three notes that carry one (the
// graph brief, a later prompt's note, the first prompt's), or the two together
// are over the briefing cap, so the caller keeps m as it was. A graph brief of
// five lines gives up its fifth, the lowest ranked, for the rider.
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
