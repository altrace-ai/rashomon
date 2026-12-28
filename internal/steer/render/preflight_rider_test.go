package render

import (
	"strings"
	"testing"

	"github.com/altrace-ai/rashomon/v2/internal/steer/pattern"
	"github.com/altrace-ai/rashomon/v2/internal/steer/render/slot"
)

const (
	rider     = slot.Approved("go.mod declares go 1.21; the go on PATH is 1.24")
	riderLine = "toolchain constraint: 'go.mod declares go 1.21; the go on PATH is 1.24'"
)

func mustNew(t *testing.T, binding any) Message {
	t.Helper()
	m, err := New(pattern.TaskPreflight, binding)
	if err != nil {
		t.Fatalf("premise: New(%T): %v", binding, err)
	}
	return m
}

// TestC4_TheToolchainRiderIsTheNotesLastLine: the constraint alone is the
// preflight's header and one line; on a later prompt's note, the first
// prompt's and the graph brief it is one line after the note's own, whose text
// and aside do not change. A note that had only an aside gets the header and
// the constraint. Every result passes the briefing check.
func TestC4_TheToolchainRiderIsTheNotesLastLine(t *testing.T) {
	head := strings.TrimSuffix(preflightHead, "\n")
	alone, err := NewToolchainPreflight(rider)
	if err != nil {
		t.Fatal(err)
	}
	if alone.Text() != head+"\n"+riderLine || alone.Aside() != "" || alone.Template() != "task-preflight-toolchain/v1" {
		t.Errorf("alone = %q, aside %q, %s", alone.Text(), alone.Aside(), alone.Template())
	}

	later := preflightNone()
	later.Paths = slot.NewPathSet([]slot.Path{"a.go"}, 2, 1)
	later.Gates = slot.NewGateRefs([]slot.GateRef{{Words: "go test", Trust: slot.NewEnum(slot.EnumTrust, "trusted")}}, 0, -1)
	later.Evidence = slot.NewEnumList(slot.EnumEvidenceKinds, []string{"judgment_disclosed"})
	first := TaskPreflightFirstBinding{
		Instructions: slot.NewPathSet([]slot.Path{"CLAUDE.md"}, 0, 0), Manifests: slot.NewPathSet([]slot.Path{"go.mod"}, 0, 0), GoDirs: 3,
		Paths: later.Paths, Rules: later.Rules, Gates: later.Gates, Source: later.Source, Evidence: later.Evidence, Unknown: later.Unknown,
	}
	for _, tc := range []struct {
		m        Message
		template string
		before   string
	}{
		{mustNew(t, later), "task-preflight-rider/v1", ""},
		{mustNew(t, first), "task-preflight-first-rider/v1", ""},
		{mustNew(t, preflightNone()), "task-preflight-rider/v1", head},
		{mustNew(t, NewGraphBinding("C1", 4, 23, sampleGraphLines())), "task-preflight-graph-rider/v1", ""},
	} {
		got, ok := AttachToolchainRider(tc.m, rider)
		if !ok {
			t.Errorf("%s does not carry the rider", tc.m.Template())
			continue
		}
		before := tc.before
		if before == "" {
			before = tc.m.Text()
		}
		if got.Text() != before+"\n"+riderLine || got.Aside() != tc.m.Aside() || got.Template() != tc.template {
			t.Errorf("%s with the rider = %q, aside %q, %s;\nwant its own text, the rider and its aside %q", tc.m.Template(),
				got.Text(), got.Aside(), got.Template(), tc.m.Aside())
		}
		if err := ValidateBriefing(got.Text()); err != nil {
			t.Errorf("%s: %v", got.Template(), err)
		}
		if s := got.Slots(); s[len(s)-1].Name != "toolchain" {
			t.Errorf("%s: last slot %q, want toolchain", got.Template(), s[len(s)-1].Name)
		}
	}
}

// TestC4_TheToolchainRiderKeepsTheLineCap: a graph brief of five lines, the
// cap's six with its header, gives its fifth to the rider, and the first four
// stand.
func TestC4_TheToolchainRiderKeepsTheLineCap(t *testing.T) {
	var lines []slot.GraphLine
	for _, p := range []slot.RelPath{"a.py", "b.py", "c.py", "d.py", "e.py"} {
		lines = append(lines, slot.NewCodeLine(slot.CodeFact{Path: p, Names: []slot.Ident{"run"}}))
	}
	full := mustNew(t, NewGraphBinding("C1", 5, 5, lines))
	got, ok := AttachToolchainRider(full, rider)
	if !ok {
		t.Fatal("a five-line brief does not carry the rider")
	}
	own := strings.Split(full.Text(), "\n")
	if want := strings.Join(own[:5], "\n") + "\n" + riderLine; got.Text() != want {
		t.Errorf("text\n got %q\nwant %q", got.Text(), want)
	}
}

// TestGraphRules_TheRulesRideTheBrief: the spec's rules are a graph brief's last
// line in place of its fifth, the toolchain constraint then takes the fourth's,
// and the six lines pass the briefing check. A brief in its record form keeps
// its digests. No rules, another note, or a brief that has them already gives
// the zero Message.
func TestGraphRules_TheRulesRideTheBrief(t *testing.T) {
	var lines, digests []slot.GraphLine
	for _, p := range []slot.RelPath{"a.py", "b.py", "c.py", "d.py", "e.py"} {
		l := slot.NewCodeLine(slot.CodeFact{Path: p, Names: []slot.Ident{"run"}})
		lines, digests = append(lines, l), append(digests, l.Record(func(string) string { return strings.Repeat("ab", 32) }))
	}
	rules := slot.NewRuleRefs([]slot.RuleRef{{ID: "r1", Trust: slot.NewEnum(slot.EnumTrust, "trusted"), Why: "it is frozen"}}, 0, 0, 0)
	const rulesLine = "spec rules that apply: 'r1' (trusted) 'it is frozen'"
	full := mustNew(t, NewGraphBinding("C1", 5, 5, lines))
	own := strings.Split(full.Text(), "\n")

	got, rec, ok := AttachGraphRules(full, mustNew(t, NewGraphBinding("C1", 5, 5, digests)), rules)
	if want := strings.Join(own[:5], "\n") + "\n" + rulesLine; !ok || got.Text() != want || got.Template() != "task-preflight-graph-rules/v1" {
		t.Fatalf("with the rules, %v, %s:\n got %q\nwant %q", ok, got.Template(), got.Text(), want)
	}
	both, ok := AttachToolchainRider(got, rider)
	if want := strings.Join(own[:4], "\n") + "\n" + rulesLine + "\n" + riderLine; !ok || both.Text() != want || both.Template() != "task-preflight-graph-rules-rider/v1" {
		t.Errorf("with both, %v, %s:\n got %q\nwant %q", ok, both.Template(), both.Text(), want)
	}
	for _, m := range []Message{got, both} {
		if err := ValidateBriefing(m.Text()); err != nil {
			t.Errorf("%s: %v", m.Template(), err)
		}
	}
	if strings.Contains(rec.Text(), ".py") || !strings.HasSuffix(rec.Text(), "\n"+rulesLine) {
		t.Errorf("the record form with the rules: %q", rec.Text())
	}
	for name, m := range map[string]Message{"another note": mustNew(t, preflightNone()), "rules already": got, "zero": {}} {
		if _, _, ok := AttachGraphRules(m, Message{}, rules); ok {
			t.Errorf("%s took the rules", name)
		}
		if out, _, ok := AttachGraphRules(full, m, rules); m.Template() != "" && (ok || out.Template() != "") {
			t.Errorf("a brief whose record is %s took the rules", name)
		}
	}
	if _, _, ok := AttachGraphRules(full, Message{}, slot.NewRuleRefs(nil, 0, 2, 1)); ok {
		t.Error("a brief took a rules line that lists none")
	}
}

// TestGraphRules_ALineTheUnitTellsGoesFirst: of five lines, the one given up for
// the rules is the file that only declares what the unit's line says is declared
// there, and the next, for the toolchain constraint, a file that line names as a
// consumer; the caller only the last line names stands. The record form gives
// up the same lines.
func TestGraphRules_ALineTheUnitTellsGoesFirst(t *testing.T) {
	code := func(p slot.RelPath, name slot.Ident, calls ...slot.Ident) slot.GraphLine {
		return slot.NewCodeLine(slot.CodeFact{Path: p, Names: []slot.Ident{name}, Calls: calls})
	}
	lines := []slot.GraphLine{
		slot.NewUnitLine(slot.UnitFact{Path: "charge", Names: []slot.Ident{"Charge"}, Consumers: []slot.RelPath{"api/handler.go"}}),
		code("charge/charge.go", "Charge"),
		code("api/handler.go", "Handle", "Charge"),
		slot.NewTableLine(slot.TableFact{Table: "charges", Writers: []slot.Ident{"Save"}}),
		code("charge/batch.go", "Batch", "Charge"),
	}
	digest := func(p string) string { return strings.Repeat(string("0123456789abcdef"[len(p)%16]), 64) }
	var digests []slot.GraphLine
	for _, l := range lines {
		digests = append(digests, l.Record(digest))
	}
	full, rec := mustNew(t, NewGraphBinding("C1", 5, 5, lines)), mustNew(t, NewGraphBinding("C1", 5, 5, digests))
	rules := slot.NewRuleRefs([]slot.RuleRef{{ID: "r1", Trust: slot.NewEnum(slot.EnumTrust, "trusted")}}, 0, 0, 0)
	got, gotRec, ok := AttachGraphRules(full, rec, rules)
	if !ok || strings.Contains(got.Text(), "charge/charge.go") {
		t.Fatalf("with the rules, %v: %q", ok, got.Text())
	}
	both, ok := AttachToolchainRider(got, rider)
	if !ok || !strings.Contains(both.Text(), "charge/batch.go") || !strings.Contains(both.Text(), "'charges'") || strings.Contains(both.Text(), "'Handle'") {
		t.Errorf("with both, %v: %q", ok, both.Text())
	}
	r := slotReader{slots: gotRec.slots}
	for name, p := range map[string]string{"line3": "charge/batch.go", "line4": "api/handler.go"} {
		if l := slotAs[slot.GraphLine](&r, name); l.Digest() != digest(p) {
			t.Errorf("the record form's %s is keyed %q, want %s", name, l.Digest(), p)
		}
	}
}

// TestC4_AnUnfitToolchainRiderLeavesTheNote: a rider Approved refuses, a note
// that has no rider row, the zero Message, and a note the rider would take
// over the cap give the zero Message and false.
func TestC4_AnUnfitToolchainRiderLeavesTheNote(t *testing.T) {
	later := mustNew(t, preflightNone())
	for _, bad := range []slot.Approved{"", "see https://go.dev/dl", "use AKIAIOSFODNN7EXAMPLE", "a <b>"} {
		if m, ok := AttachToolchainRider(later, bad); ok || m.Template() != "" || m.Text() != "" {
			t.Errorf("rider %q = %q, %v; want none", bad, m.Text(), ok)
		}
		if m, err := NewToolchainPreflight(bad); err == nil {
			t.Errorf("NewToolchainPreflight(%q) = %q, want an error", bad, m.Text())
		}
	}
	alone, err := NewToolchainPreflight(rider)
	if err != nil {
		t.Fatal(err)
	}
	long := preflightNone()
	long.Paths = slot.NewPathSet([]slot.Path{
		slot.Path(strings.Repeat("d", 127) + "/" + strings.Repeat("a", 124) + ".go"),
		slot.Path(strings.Repeat("d", 127) + "/" + strings.Repeat("b", 124) + ".go"),
		slot.Path(strings.Repeat("d", 127) + "/" + strings.Repeat("c", 124) + ".go"),
	}, 0, 0)
	long.Rules = slot.NewRuleRefs([]slot.RuleRef{
		{ID: "r1", Trust: slot.NewEnum(slot.EnumTrust, "trusted"), Why: slot.Approved(strings.Repeat("word ", 31) + "words")},
		{ID: "r2", Trust: slot.NewEnum(slot.EnumTrust, "trusted"), Why: slot.Approved(strings.Repeat("text ", 31) + "texts")},
		{ID: "r3", Trust: slot.NewEnum(slot.EnumTrust, "trusted"), Why: slot.Approved(strings.Repeat("more ", 31) + "mores")},
	}, 0, 0, 0)
	near := mustNew(t, long)
	big := slot.Approved(strings.Repeat("pins ", 31) + "end")
	if n := len(near.Text()) + len(near.Aside()); n > MaxBriefingMessageBytes || n+len(big) <= MaxBriefingMessageBytes {
		t.Fatalf("premise: the note is %d bytes, want one the rider's %d take over %d", n, len(big), MaxBriefingMessageBytes)
	}
	for name, m := range map[string]Message{"zero": {}, "already ridden": alone} {
		if got, ok := AttachToolchainRider(m, rider); ok || got.Template() != "" {
			t.Errorf("%s: %q, %v; want none", name, got.Text(), ok)
		}
	}
	if got, ok := AttachToolchainRider(near, big); ok || got.Template() != "" {
		t.Errorf("over the cap: %d bytes, %v; want none", len(got.Text()), ok)
	}
}
