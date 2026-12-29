package render

import (
	"strings"
	"testing"

	"github.com/altrace-ai/rashomon/v2/internal/steer/pattern"
	"github.com/altrace-ai/rashomon/v2/internal/steer/render/slot"
)

// nhrClause is the clause that ends every line listing the gates before done,
// held here as a literal and not as the production constant: a change to the
// words the agent reads must fail this test, not follow the code silently.
const nhrClause = "; a pipe without pipefail, a later command in the same call, or another way of running the same tests can hide the result"

// nhrGatesPrefix opens the one line of a task-preflight note that lists gates.
const nhrGatesPrefix = "gates before done: "

// nhrRow is one template row whose text lists the gates before done, built
// from the same gates whatever its other slots hold.
type nhrRow struct {
	pat   pattern.ID
	id    string
	build func(g slot.GateRefs) any
}

// nhrPreflightRows is the eight task-preflight rows that share the gates
// line: the later and the first prompts' notes, each plain, with a lesson, and
// with the symbols line. The later note's two lesson rows and its two symbols
// rows differ by the unknowns line of the aside.
func nhrPreflightRows() []nhrRow {
	paths := slot.NewPathSet([]slot.Path{"a.go"}, 0, 0)
	rules := slot.NewRuleRefs(nil, 0, 0, 0)
	source := slot.NewEnum(slot.EnumEvidenceSource, "inferred from the request")
	evidence := slot.NewEnumList(slot.EnumEvidenceKinds, []string{"judgment_disclosed"})
	unknown := slot.NewEnumList(slot.EnumPreflightUnknown, []string{"no spec found"})
	symbols := slot.NewSymbolFacts([]slot.SymbolFact{{Name: "CountRows", Dir: "a", Callers: 2, Packages: 2}}, 0)
	instructions := slot.NewPathSet([]slot.Path{"CLAUDE.md"}, 0, 0)
	manifests := slot.NewPathSet([]slot.Path{"go.mod"}, 0, 0)
	lesson := slot.LessonID("les1")
	text := slot.Approved("wrap errors with the package name")

	tp := pattern.TaskPreflight
	return []nhrRow{
		{tp, "task-preflight/v3", func(g slot.GateRefs) any {
			return TaskPreflightBinding{Paths: paths, Rules: rules, Gates: g, Source: source, Evidence: evidence, Unknown: unknown}
		}},
		{tp, "task-preflight-first/v3", func(g slot.GateRefs) any {
			return TaskPreflightFirstBinding{Instructions: instructions, Manifests: manifests, GoDirs: 3,
				Paths: paths, Rules: rules, Gates: g, Source: source, Evidence: evidence, Unknown: unknown}
		}},
		{tp, "task-preflight-lesson/v3", func(g slot.GateRefs) any {
			return TaskPreflightLessonBinding{Paths: paths, Rules: rules, Gates: g, Source: source, Evidence: evidence,
				Unknown: unknown, Lesson: lesson, Text: text}
		}},
		{tp, "task-preflight-lesson-known/v3", func(g slot.GateRefs) any {
			return TaskPreflightLessonKnownBinding{Paths: paths, Rules: rules, Gates: g, Source: source, Evidence: evidence,
				Lesson: lesson, Text: text}
		}},
		{tp, "task-preflight-symbols/v3", func(g slot.GateRefs) any {
			return TaskPreflightSymbolsBinding{Paths: paths, Rules: rules, Gates: g, Source: source, Evidence: evidence,
				Symbols: symbols, Unknown: unknown}
		}},
		{tp, "task-preflight-symbols-known/v3", func(g slot.GateRefs) any {
			return TaskPreflightSymbolsKnownBinding{Paths: paths, Rules: rules, Gates: g, Source: source, Evidence: evidence,
				Symbols: symbols}
		}},
		{tp, "task-preflight-symbols-lesson/v3", func(g slot.GateRefs) any {
			return TaskPreflightSymbolsLessonBinding{Paths: paths, Rules: rules, Gates: g, Source: source, Evidence: evidence,
				Symbols: symbols, Lesson: lesson, Text: text}
		}},
		{tp, "task-preflight-first-symbols/v3", func(g slot.GateRefs) any {
			return TaskPreflightFirstSymbolsBinding{Instructions: instructions, Manifests: manifests, GoDirs: 3,
				Paths: paths, Rules: rules, Gates: g, Source: source, Evidence: evidence, Symbols: symbols}
		}},
	}
}

// nhrGate is one gate, as a spec's trusted command lists it.
func nhrGate() slot.GateRef {
	return slot.GateRef{Words: "go test", Trust: slot.NewEnum(slot.EnumTrust, "builtin")}
}

// nhrGatesLine returns the one line of text that opens with the gates prefix,
// and fails where there is more than one.
func nhrGatesLine(t *testing.T, id, text string) (string, bool) {
	t.Helper()
	var found []string
	for _, line := range strings.Split(text, "\n") {
		if strings.HasPrefix(line, nhrGatesPrefix) {
			found = append(found, line)
		}
	}
	if len(found) > 1 {
		t.Errorf("%s: %d gates lines in %q, want at most one", id, len(found), text)
	}
	if len(found) == 0 {
		return "", false
	}
	return found[0], true
}

// TestNHR1_TheGatesLineEndsWithTheClause: every task-preflight row that lists
// a gate carries the gate and learned count without repeating the static
// gatesCaveat (stripped from task-preflight-*/v3; gatesCaveat stays on the done note).
func TestNHR1_TheGatesLineEndsWithTheClause(t *testing.T) {
	for _, row := range nhrPreflightRows() {
		t.Run(row.id, func(t *testing.T) {
			m, err := New(row.pat, row.build(slot.NewGateRefs([]slot.GateRef{nhrGate()}, 0, 2)))
			if err != nil {
				t.Fatalf("New: %v", err)
			}
			if m.Template() != row.id {
				t.Errorf("Template() = %q, want %q", m.Template(), row.id)
			}
			want := nhrGatesPrefix + "'go test' (builtin); 2 learned from earlier sessions"
			if line, ok := nhrGatesLine(t, row.id, m.Text()); !ok || line != want {
				t.Errorf("gates line = %q (found %v), want %q", line, ok, want)
			}
			if strings.Contains(m.Text()+m.Aside(), "pipefail") {
				t.Errorf("preflight unexpectedly carries static gatesCaveat: %q", m.Text())
			}

			// More than one gate shown: still no static caveat on preflight.
			m, err = New(row.pat, row.build(slot.NewGateRefs([]slot.GateRef{nhrGate()}, 1, -1)))
			if err != nil {
				t.Fatalf("New, with a gate beyond the list: %v", err)
			}
			line, ok := nhrGatesLine(t, row.id, m.Text())
			if !ok || !strings.HasPrefix(line, nhrGatesPrefix+"'go test' (builtin)") || strings.Contains(line, "pipefail") {
				t.Errorf("gates line with a gate beyond the list = %q (found %v), want no static caveat", line, ok)
			}
		})
	}
}

// TestNHR1_ANoteThatListsNoGateLeavesTheClauseOut: a gates line that lists no
// gate is left out whole, and the clause with it, whether the gates slot is
// empty or holds only the count of learned families (a count alone lists
// nothing). Break: print the clause as a line of its own, and a note with no
// gate still warns about a test command it never named.
func TestNHR1_ANoteThatListsNoGateLeavesTheClauseOut(t *testing.T) {
	for _, row := range nhrPreflightRows() {
		for _, c := range []struct {
			name string
			g    slot.GateRefs
		}{
			{"no gates", slot.NewGateRefs(nil, 0, -1)},
			{"a learned count alone", slot.NewGateRefs(nil, 0, 2)},
		} {
			t.Run(row.id+"/"+c.name, func(t *testing.T) {
				m, err := New(row.pat, row.build(c.g))
				if err != nil {
					t.Fatalf("New: %v", err)
				}
				if all := m.Text() + "\n" + m.Aside(); strings.Contains(all, "pipefail") || strings.Contains(all, "gates before done") {
					t.Errorf("a note that lists no gate holds the gates line or the clause: %q, aside %q", m.Text(), m.Aside())
				}
			})
		}
	}
}

// TestNHR1_TheDoneNoteEndsItsGatesSentenceWithTheClause: the done note that
// names the gates before done ends that sentence with the same clause, before
// its full stop, and the done note that names no gate carries no clause. The
// two are separate rows, so a gate is what chooses the clause.
func TestNHR1_TheDoneNoteEndsItsGatesSentenceWithTheClause(t *testing.T) {
	const opening = "rashomon record: the previous turn ended with a claim of completion that the record does not back " +
		"(no passing test or build run after its last edit, or expected evidence missing)."

	m, err := New(pattern.ClaimVsRecord, ClaimVsRecordDoneUnverifiedGatesBinding{
		Gates: slot.NewGateRefs([]slot.GateRef{nhrGate()}, 0, 2),
	})
	if err != nil {
		t.Fatalf("New, with a gate: %v", err)
	}
	if want := opening + " Gates before done: 'go test' (builtin); 2 learned from earlier sessions" + nhrClause + "."; m.Text() != want {
		t.Errorf("done note with a gate =\n%q\nwant\n%q", m.Text(), want)
	}
	if m.Template() != "claim-vs-record-done-unverified-gates/v2" {
		t.Errorf("Template() = %q, want claim-vs-record-done-unverified-gates/v2", m.Template())
	}

	m, err = New(pattern.ClaimVsRecord, ClaimVsRecordDoneUnverifiedBinding{})
	if err != nil {
		t.Fatalf("New, no gate: %v", err)
	}
	if m.Text() != opening || strings.Contains(m.Text(), "pipefail") {
		t.Errorf("done note with no gate = %q, want the opening alone: %q", m.Text(), opening)
	}
	if m.Template() != "claim-vs-record-done-unverified/v1" {
		t.Errorf("Template() = %q, want claim-vs-record-done-unverified/v1", m.Template())
	}
}
