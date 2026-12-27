package engine

import (
	"slices"
	"testing"

	"github.com/altrace-ai/rashomon/v2/internal/graph"
	"github.com/altrace-ai/rashomon/v2/internal/spec"
)

const rulesRID = "github.com/example/rules"

// rulesSpec is a compiled spec with one source of the given trust.
func rulesSpec(trust spec.Trust, rules ...spec.Rule) *spec.Compiled {
	sp := &spec.Compiled{Sources: []spec.Source{{Path: "spec.json", Trust: trust}}}
	for _, r := range rules {
		sp.Rules = append(sp.Rules, spec.DeclaredRule{ID: r.ID, Source: 0, Rule: r})
	}
	return sp
}

// rulesDecision is a paths_untouched decision over applies.
func rulesDecision(applies ...graph.ID) spec.Rule {
	return spec.Rule{ID: "d7", Kind: string(spec.Decision), Why: "w", HardControl: "h",
		Predicate: spec.PredicatePathsUntouched, AppliesTo: strs(applies...)}
}

// TestRules_SpecDecisionReachesConflicts (C3): a trusted spec's decision rule
// becomes a rule whose AppliesTo is the local id at rev, and Conflicts raises
// on it. Controls: the same rule from an untrusted source gives none; an id of
// another repository is dropped, never matched by name; an id the index lacks
// at rev is dropped.
func TestRules_SpecDecisionReachesConflicts(t *testing.T) {
	f := newFx()
	file := f.file("hookio", "hookio/h.lx", fxC1)
	d := Diff{Rev: fxC1, Files: []graph.ID{file}}
	of := func(trust spec.Trust, id graph.ID) []spec.Rule {
		return SpecRulesFor(rulesSpec(trust, rulesDecision(id)), f.s, rulesRID, fxC1)
	}

	rules := of(spec.Trusted, graph.GlobalID(rulesRID, file))
	if len(rules) != 1 || rules[0].Kind != "decision" || rules[0].Predicate != spec.PredicatePathsUntouched ||
		!slices.Equal(rules[0].AppliesTo, strs(file)) {
		t.Fatalf("rules = %+v, want one decision on %s", rules, file)
	}
	if got := Conflicts(f.s, d, rules); len(got) != 1 || got[0].Kind != ConflictDecisionContradicted || got[0].Subject != file {
		t.Errorf("conflicts = %s, want one decision_contradicted on %s", cstr(got), file)
	}
	if held := of(spec.Untrusted, graph.GlobalID(rulesRID, file)); len(held) != 0 {
		t.Errorf("untrusted: %+v, want withheld", held)
	}
	foreign := of(spec.Trusted, graph.GlobalID("github.com/other/repo", file))
	if got := Conflicts(f.s, d, foreign); len(got) != 0 || len(foreign) != 1 || len(foreign[0].AppliesTo) != 0 {
		t.Errorf("foreign repo: rules %+v conflicts %s, want the rule with no target and none raised", foreign, cstr(got))
	}
	absent := of(spec.Trusted, graph.GlobalID(rulesRID, "file:nope.lx"))
	if len(absent) != 1 || len(absent[0].AppliesTo) != 0 {
		t.Errorf("absent id kept: %+v", absent)
	}
	if got := Conflicts(f.s, d, of(spec.Trusted, file)); len(got) != 1 {
		t.Errorf("local form: %s, want one (passes through unchanged)", cstr(got))
	}
}

// TestRules_SpecProtectPathReachesConflicts: a trusted spec's protect_path
// rule carries its Paths into the rule and fires on a planned new file under
// the pattern; an untrusted source's rule is withheld, and so is a rule
// whose source is out of range. One the tool implies needs no source.
func TestRules_SpecProtectPathReachesConflicts(t *testing.T) {
	f := newFx()
	rule := spec.Rule{ID: "p1", Kind: string(spec.ProtectPath), Why: "w", HardControl: "h", Paths: []string{"secrets"}}
	d := Diff{Rev: fxC1, Files: []graph.ID{graph.FileID("secrets/new.txt")}}

	rules := SpecRulesFor(rulesSpec(spec.Trusted, rule), f.s, rulesRID, fxC1)
	if got := Conflicts(f.s, d, rules); len(got) != 1 || got[0].Kind != ConflictProtectedPath {
		t.Errorf("trusted: rules %+v conflicts %s, want one protected_path", rules, cstr(got))
	}
	if rules := SpecRulesFor(rulesSpec(spec.Untrusted, rule), f.s, rulesRID, fxC1); len(rules) != 0 {
		t.Errorf("untrusted: %+v, want withheld", rules)
	}
	for source, want := range map[int]int{5: 0, -2: 0, spec.SourceImplied: 1} {
		stray := rulesSpec(spec.Managed, rule)
		stray.Rules[0].Source = source
		if rules := SpecRulesFor(stray, f.s, rulesRID, fxC1); len(rules) != want {
			t.Errorf("source %d: %+v, want %d rules", source, rules, want)
		}
	}
	if rules := SpecRulesFor(nil, f.s, rulesRID, fxC1); len(rules) != 0 {
		t.Errorf("no spec: %+v, want none", rules)
	}
}

// TestRules_ManagedBoundaryRuleReachesCaution: a boundary rule whose source
// is Managed reaches the plan-time caution; the same rule from an Untrusted
// source gives none.
func TestRules_ManagedBoundaryRuleReachesCaution(t *testing.T) {
	f := newFx()
	x, y := fxUnit("a"), fxUnit("b")
	rule := spec.Rule{ID: "b1", Kind: string(spec.Boundary), Why: "w", HardControl: "h", From: []string{string(x)}, To: []string{string(y)}}

	rules := SpecRulesFor(rulesSpec(spec.Managed, rule), f.s, rulesRID, fxC1)
	got := BoundaryCautions([]graph.ID{x, y}, rules)
	if len(got) != 1 || got[0] != (Caution{RuleID: "b1", From: x, To: y}) {
		t.Errorf("managed: %+v, want one b1 a into b", got)
	}
	rules = SpecRulesFor(rulesSpec(spec.Untrusted, rule), f.s, rulesRID, fxC1)
	if got := BoundaryCautions([]graph.ID{x, y}, rules); len(got) != 0 {
		t.Errorf("untrusted: %+v, want none", got)
	}
}

// TestRules_ExcludePathsTakesAFileOut (C3): a file a pattern of exclude_paths
// matches raises nothing under a rule whose paths match it too, for both kinds
// that read paths; the files beside it still raise. Break: drop ExcludePaths
// from SpecRulesFor's copy or from underPaths, and the left-out file is raised.
func TestRules_ExcludePathsTakesAFileOut(t *testing.T) {
	f := newFx()
	in, out := graph.FileID("db/one.sql"), graph.FileID("db/generated/two.sql")
	paths, exclude := []string{"db/**"}, []string{"db/generated/**"}
	d := Diff{Rev: fxC1, Files: []graph.ID{in, out}}
	for _, r := range []spec.Rule{
		{ID: "p1", Kind: string(spec.ProtectPath), Paths: paths, ExcludePaths: exclude},
		{ID: "d1", Kind: string(spec.Decision), Predicate: spec.PredicatePathsUntouched, Paths: paths, ExcludePaths: exclude},
	} {
		got := Conflicts(f.s, d, SpecRulesFor(rulesSpec(spec.Trusted, r), f.s, rulesRID, fxC1))
		if len(got) != 1 || got[0].Subject != in {
			t.Errorf("%s: %s, want one on %s", r.Kind, cstr(got), in)
		}
	}
}

// TestRules_SpecIsNotChanged (R9): localising works on a copy. The spec's rule
// keeps its global ids, and writing to a rule given does not reach the spec.
func TestRules_SpecIsNotChanged(t *testing.T) {
	f := newFx()
	global := graph.GlobalID(rulesRID, f.file("hookio", "hookio/h.lx", fxC1))
	rule := rulesDecision(global)
	rule.Paths, rule.ExcludePaths = []string{"a"}, []string{"b"}
	sp := rulesSpec(spec.Trusted, rule)
	rules := SpecRulesFor(sp, f.s, rulesRID, fxC1)
	if len(rules) != 1 {
		t.Fatalf("rules = %+v, want one", rules)
	}
	rules[0].Paths[0], rules[0].ExcludePaths[0], rules[0].AppliesTo[0] = "x", "x", "x"
	held := sp.Rules[0].Rule
	if !slices.Equal(held.AppliesTo, strs(global)) || held.Paths[0] != "a" || held.ExcludePaths[0] != "b" {
		t.Errorf("the spec's rule is now %+v", held)
	}
}

// TestRules_OtherKindsAreWithheld: a rule of a kind no conflict check reads is
// not among the rules given.
func TestRules_OtherKindsAreWithheld(t *testing.T) {
	f := newFx()
	for _, k := range spec.RuleKinds {
		want := 0
		if k == spec.Boundary || k == spec.ProtectPath || k == spec.Decision {
			want = 1
		}
		if got := SpecRulesFor(rulesSpec(spec.Trusted, spec.Rule{ID: "r", Kind: string(k)}), f.s, rulesRID, fxC1); len(got) != want {
			t.Errorf("%s: %d rules, want %d", k, len(got), want)
		}
	}
}
