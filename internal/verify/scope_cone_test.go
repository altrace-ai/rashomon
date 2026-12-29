package verify

import (
	"encoding/json"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/altrace-ai/rashomon/v2/internal/graph"
	"github.com/altrace-ai/rashomon/v2/internal/graph/lang"
	"github.com/altrace-ai/rashomon/v2/internal/shape"
	"github.com/altrace-ai/rashomon/v2/internal/spec"
	"github.com/altrace-ai/rashomon/v2/internal/store"
)

// useLangTools wires the tools the recap package wires in the binary, for one
// test: this package's tests cannot import recap.
func useLangTools(t *testing.T) {
	t.Helper()
	was := scopeTools
	t.Cleanup(func() { scopeTools = was })
	UseScopeTools(ScopeTools{
		Edges: lang.ScopeEdges, UnitRel: lang.UnitRelFromID, RunsUnit: lang.RunnerTestsUnit,
		GlobalConfig: lang.IsGlobalGateConfig, RequiresFlags: lang.GateRequiresFlags,
		Whole: lang.RepoWideEquivArgvs, WholeBare: lang.RepoWideOmittedFlagsArgvs, Narrow: lang.CommonNarrowProbeArgvs,
		Units: lang.BlastCompleteEquivArgvs, UnitsBare: lang.BlastOmittedFlagsArgvs, Unit: lang.SingleUnitProbeArgvs,
		Compare: func(gr string, g []string, r string, run, units []string, whole bool) TargetVerdict {
			return TargetVerdict(lang.CompareGateTargets(gr, g, r, run, units, whole))
		},
	})
}

// scopeIndex writes the index of pkgA, pkgB, which imports it, and pkgC, which
// stands alone, under root, with h's gaps.
func scopeIndex(t *testing.T, root string, h graph.Header) {
	t.Helper()
	rev, s := graph.RevCommit("c1"), graph.NewStore()
	edge := func(src graph.ID, p graph.Pred, dst graph.ID) {
		s.AssertEdge(graph.Edge{Src: src, Pred: p, Dst: dst, Tier: graph.Algorithmic, Conf: 1, Status: graph.Asserted, Rev: rev})
	}
	for _, pkg := range []string{"pkgA", "pkgB", "pkgC"} {
		unit, file := graph.UnitID("go", pkg), graph.FileID(pkg+"/x.go")
		s.AssertNode(graph.Node{ID: unit, Kind: "unit", Tier: graph.Algorithmic, Conf: 1, Status: graph.Asserted, Rev: rev})
		s.AssertNode(graph.Node{ID: file, Kind: "file", Tier: graph.Algorithmic, Conf: 1, Status: graph.Asserted, Rev: rev})
		edge(unit, graph.Contains, file)
	}
	edge(graph.FileID("pkgB/x.go"), graph.Imports, graph.UnitID("go", "pkgA"))
	h.Repo, h.Rev = "r", graph.HeaderRev{Commit: "c1"}
	if err := graph.SaveFile(root, s, h); err != nil {
		t.Fatal(err)
	}
}

// scopeStop is the Stop view and the row of the gate `go test ./... -count=1
// -race` after steps, in order: "edit <path>", "run?" for a call that may have
// written any file, "! <command>" for a failed run, else a passing command.
func scopeStop(t *testing.T, root string, unitOf UnitOf, steps ...string) (StopView, GateState) {
	t.Helper()
	var calls []call
	for i, s := range steps {
		seq := int64(i + 1)
		p, isEdit := strings.CutPrefix(s, "edit ")
		switch {
		case isEdit:
			calls = append(calls, edit(seq, p))
		case s == "run?":
			calls = append(calls, call{seq: seq, tool: "Bash", prog: "sh", class: shape.VerbExecute, outcome: store.ExecOK, mayWrite: true})
		case strings.HasPrefix(s, "! "):
			calls = append(calls, gateCall(seq, "go-test", store.ExecFailed))
		default:
			calls = append(calls, gateCall(seq, "go-test", store.ExecOK))
		}
	}
	r := runOf(t, calls...)
	for i, s := range steps {
		if line := strings.TrimPrefix(s, "! "); strings.HasPrefix(line, "go test") {
			vfRun(t, r, int64(i+1), line, shape.RulesVersion)
		}
	}
	ranIn(r, root, "")
	v := EvaluateStop(inPrompt(r, "p1"), nil, dgSpec(spec.Trusted, dgGate("unit", "go", "test", "./...", "-count=1", "-race")), dgPoint(100),
		time.Time{}, StopInput{PromptID: "p1", Key: dgKey, Root: root, UnitOf: unitOf})
	g, ok := gateNamed(v.Snap.Gates, "spec:unit")
	if !ok || g.State != Green {
		t.Fatalf("premise: after %q the gate is %+v, want green", steps, g)
	}
	return v, g
}

// TestScope_AGreenBacksThePointOnlyWhereItCoversTheEdits is the human-waiting
// law: a green run with other arguments is verified, and the record green,
// only where it is the whole suite with the gate's flags or covers every unit
// the edits reach since the gate was last established. Break: drop
// PartialScope from allGreen, establish the gate by a partial run, or read a
// cone with a gap as whole.
func TestScope_AGreenBacksThePointOnlyWhereItCoversTheEdits(t *testing.T) {
	useLangTools(t)
	gap := func(h graph.Header) *graph.Header { return &h }
	whole := gap(graph.Header{})
	testUnit := func(rel string) string {
		if dir, ok := strings.CutSuffix(rel, "/x_test.go"); ok {
			return "r#unit:go:" + dir
		}
		return ""
	}
	for _, c := range []struct {
		name          string
		index         *graph.Header
		steps         []string
		scope         GateScope
		tested, total int
		flags         string // "ok", "omitted", "" for not known
		untested      []string
	}{
		{"no index, a folder without -race", nil, []string{"edit pkgA/x.go", "go test ./pkgA"}, ScopePartial, 0, 0, "omitted", nil},
		{"no index, the suite with -race alone", nil, []string{"edit pkgA/x.go", "go test -race ./..."}, ScopeFull, 0, 0, "ok", nil},
		{"the gate's own words", nil, []string{"edit pkgA/x.go", "go test ./... -count=1 -race"}, "", 0, 0, "", nil},
		{"no index, the suite without -race", nil, []string{"edit pkgA/x.go", "go test ./..."}, ScopePartial, 0, 0, "omitted", nil},
		{"one of the two units reached", whole, []string{"edit pkgA/x.go", "go test -race ./pkgA"}, ScopePartial, 1, 2, "ok", []string{"pkgB"}},
		{"both", whole, []string{"edit pkgA/x.go", "go test -race ./pkgA ./pkgB"}, ScopeBlastComplete, 2, 2, "ok", nil},
		{"both, the other way round", whole, []string{"edit pkgA/x.go", "go test ./pkgB ./pkgA -race"}, ScopeBlastComplete, 2, 2, "ok", nil},
		{"both without -race", whole, []string{"edit pkgA/x.go", "go test ./pkgA ./pkgB"}, ScopePartial, 2, 2, "omitted", nil},
		{"both under -run", whole, []string{"edit pkgA/x.go", "go test -race -run TestOne ./pkgA ./pkgB"}, ScopePartial, 0, 2, "", nil},
		{"a leaf alone", whole, []string{"edit pkgB/x.go", "go test -race ./pkgB"}, ScopeBlastComplete, 1, 1, "ok", nil},
		{"another unit", whole, []string{"edit pkgB/x.go", "go test -race ./pkgA"}, ScopeDisjoint, 0, 1, "ok", []string{"pkgB"}},
		{"a partial pass establishes nothing", whole, []string{"edit pkgA/x.go", "go test -race ./pkgA", "edit pkgC/x.go", "go test -race ./pkgC"},
			ScopePartial, 1, 3, "ok", []string{"pkgA", "pkgB"}},
		{"a blast-complete pass does", whole, []string{"edit pkgA/x.go", "go test -race ./pkgA ./pkgB", "edit pkgC/x.go", "go test -race ./pkgC"},
			ScopeBlastComplete, 1, 1, "ok", nil},
		{"the gate's own words do", whole, []string{"edit pkgA/x.go", "go test ./... -count=1 -race", "edit pkgC/x.go", "go test -race ./pkgC"},
			ScopeBlastComplete, 1, 1, "ok", nil},
		{"a failed run since holds it back", whole, []string{"edit pkgC/x.go", "! go test -race ./pkgA", "edit pkgC/x.go", "go test -race ./pkgC"},
			ScopePartial, 1, 1, "ok", nil},
		{"a file refused", gap(graph.Header{Refused: 1}), []string{"edit pkgB/x.go", "go test -race ./pkgB"}, ScopePartial, 1, 1, "ok", nil},
		{"a folder left out", gap(graph.Header{LeftOut: 1}), []string{"edit pkgB/x.go", "go test -race ./pkgB"}, ScopePartial, 1, 1, "ok", nil},
		{"a language not claimed", gap(graph.Header{Unclaimed: []graph.UnclaimedLang{{Ext: ".zig", Files: 1}}}), []string{"edit pkgB/x.go", "go test -race ./pkgB"}, ScopePartial, 1, 1, "ok", nil},
		{"an unnamed write before the run", whole, []string{"edit pkgB/x.go", "run?", "go test -race ./pkgB"}, ScopePartial, 1, 1, "ok", nil},
		{"a file the index does not hold", whole, []string{"edit pkgB/new.go", "go test -race ./pkgB"}, ScopePartial, 0, 0, "ok", nil},
		{"a test file only its unit runs", whole, []string{"edit pkgA/x_test.go", "go test -race ./pkgA"}, ScopeBlastComplete, 1, 1, "ok", nil},
		{"the module file", whole, []string{"edit pkgB/x.go", "edit go.mod", "go test -race ./pkgB"}, ScopePartial, 1, 1, "ok", nil},
	} {
		t.Run(c.name, func(t *testing.T) {
			root := t.TempDir()
			if c.index != nil {
				scopeIndex(t, root, *c.index)
			}
			v, g := scopeStop(t, root, testUnit, c.steps...)
			tested, total := g.ImpactedUnits()
			flags := ""
			if ok, known := g.RequiredFlagsOK(); known {
				flags = map[bool]string{true: "ok", false: "omitted"}[ok]
			}
			if g.Scope() != c.scope || tested != c.tested || total != c.total || flags != c.flags || !slices.Equal(g.UntestedUnits(), c.untested) {
				t.Errorf("scope %q, %d of %d units, flags %q, untested %v\nwant  %q, %d of %d, %q, %v", g.Scope(), tested, total, flags, g.UntestedUnits(),
					c.scope, c.tested, c.total, c.flags, c.untested)
			}
			green, row := true, RowVerified
			if c.scope == ScopePartial || c.scope == ScopeDisjoint {
				green, row = false, RowScopedPass
			}
			if v.Snap.RecordGreen != green || v.Summary.Row != row {
				t.Errorf("record green %v, row %s, want %v, %s", v.Snap.RecordGreen, v.Summary.Row, green, row)
			}
			cp := Cut(v.Snap, time.Time{})
			if len(cp.Gates) != 1 || cp.Gates[0].Scope != c.scope || cp.Gates[0].ImpactedUnitsTotal != c.total || cp.RecordGreen != green {
				t.Errorf("checkpoint gates %+v, record green %v, want scope %q over %d units and %v", cp.Gates, cp.RecordGreen, c.scope, c.total, green)
			}
			b, err := json.Marshal(cp.Gates)
			if err != nil {
				t.Fatal(err)
			}
			for _, word := range []string{"pkgA", "pkgB", "pkgC", "-race", "TestOne"} {
				if strings.Contains(string(b), word) {
					t.Errorf("the checkpoint holds %q: %s", word, b)
				}
			}
		})
	}
}

// TestScope_WithNoToolsARunWithOtherArgumentsIsPartial: the wiring fails
// closed, and so does every point but a Stop's, which reads no index. Break: a
// default of full.
func TestScope_WithNoToolsARunWithOtherArgumentsIsPartial(t *testing.T) {
	was := scopeTools
	t.Cleanup(func() { scopeTools = was })
	UseScopeTools(ScopeTools{})
	v, g := scopeStop(t, t.TempDir(), nil, "edit pkgA/x.go", "go test ./...")
	if g.Scope() != ScopePartial || v.Snap.RecordGreen || v.Summary.Row != RowScopedPass {
		t.Errorf("scope %q, record green %v, row %s, want partial, false, %s", g.Scope(), v.Snap.RecordGreen, v.Summary.Row, RowScopedPass)
	}
}
