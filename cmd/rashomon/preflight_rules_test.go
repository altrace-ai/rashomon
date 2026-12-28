package main

import (
	"strings"
	"testing"

	"github.com/altrace-ai/rashomon/v2/internal/steer"
	"github.com/altrace-ai/rashomon/v2/internal/steer/pattern"
	"github.com/altrace-ai/rashomon/v2/internal/steer/render"
	"github.com/altrace-ai/rashomon/v2/internal/steer/render/slot"
)

// openingGraphed is a session over the graph specimen with specText trusted and
// no prompt or call yet, so the next prompt opens it.
func openingGraphed(t *testing.T, specText string) (*lessonEnv, string) {
	t.Helper()
	e := rv1Graphed(t, specText, nil)
	e.start("s2")
	return e, "s2"
}

// TestOpeningRules_TheBriefCarriesTheProjectsRules: a session's first prompt is
// told the graph brief with every trusted rule of the spec on it, those that
// cover the file it names and those that do not, and the request's own note is a
// flag left a candidate. The rules count as given: a later prompt on the same
// file is not told them again. Where the note lists a gate it keeps its place.
func TestOpeningRules_TheBriefCarriesTheProjectsRules(t *testing.T) {
	e, s := openingGraphed(t, rv1Spec("", rv1RuleSessions))
	out := e.prompt(s, "p1", rv1GraphAsks[1].text)
	note, graphed := e.rv1Lines(s, "p1")
	if note == nil || graphed == nil {
		t.Fatalf("premise: note %s, graph %s", note.row(), graphed.row())
	}
	rv1Is(t, "graph line", graphed, steer.LineStateDelivered, "", steer.LevelNudge)
	rv1Is(t, "note line", note, steer.LineStateCandidate, "", steer.LevelFlag)
	// The rule on the named file leads, though the spec has it second.
	if !strings.HasPrefix(out.context, rv1GraphHead) || !strings.Contains(out.context, "\nspec rules that apply: 'r1' (trusted) 'w'; 'p0' (trusted) 'w'") {
		t.Errorf("the first prompt is not told the brief with both rules:\n%s", out.context)
	}
	e.call(s, "p1", "tu2")
	if again := e.prompt(s, "p2", rv1GraphAsks[1].text); strings.Contains(again.context, "'r1' (trusted)") {
		t.Errorf("a later prompt is told the rule again:\n%s", again.context)
	}

	e, s = openingGraphed(t, rv1Spec(rv1Gate, rv1RuleSessions))
	e.prompt(s, "p1", rv1GraphAsks[1].text)
	note, graphed = e.rv1Lines(s, "p1")
	rv1Is(t, "note line with a gate", note, steer.LineStateDelivered, "", steer.LevelNudge)
	rv1Is(t, "graph line beside a gate", graphed, steer.LineStateSuperseded, string(steer.SuppressedByBudgetBatch), steer.LevelNudge)
}

// TestOpeningRules_ARiderKeepsTheRecordForm: a finding whose steer line holds
// digests is given a rider in both its forms, each from its own slots; where one
// refuses, the finding stands as it was.
func TestOpeningRules_ARiderKeepsTheRecordForm(t *testing.T) {
	brief := func(l slot.GraphLine) render.Message {
		m, err := render.New(pattern.TaskPreflight, render.NewGraphBinding("C1", 1, 1, []slot.GraphLine{l}))
		if err != nil {
			t.Fatal(err)
		}
		return m
	}
	l := slot.NewCodeLine(slot.CodeFact{Path: "a.py", Names: []slot.Ident{"run"}})
	f := steer.Finding{Message: brief(l), Record: brief(l.Record(func(string) string { return strings.Repeat("ab", 32) }))}
	ride := func(m render.Message) (render.Message, bool) {
		return render.AttachToolchainRider(m, "go.mod declares go 1.21")
	}
	got, ok := attached(f, ride)
	if !ok || !strings.Contains(got.Message.Text(), "a.py") || strings.Contains(got.Record.Text(), "a.py") || !strings.Contains(got.Record.Text(), "go 1.21") {
		t.Errorf("attached, %v:\nmessage %q\nrecord %q", ok, got.Message.Text(), got.Record.Text())
	}
	ridden, _ := ride(f.Record)
	f.Record = ridden // takes no second rider
	if got, ok := attached(f, ride); ok || got.Message.Text() != f.Message.Text() {
		t.Errorf("a finding whose record refuses the rider took it: %q", got.Message.Text())
	}
}
