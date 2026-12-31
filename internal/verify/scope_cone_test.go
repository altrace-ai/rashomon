package verify

import (
	"encoding/json"
	"os"
	"path/filepath"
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
		Edges: lang.ScopeEdges, EdgesWithOverlay: lang.ScopeEdgesWithOverlay, UnitRel: lang.UnitRelFromID, RunsUnit: lang.RunnerTestsUnit,
		GlobalConfig: lang.IsGlobalGateConfig, RequiresFlags: lang.GateRequiresFlags, RequiredRunFlags: lang.RequiredRunFlags,
		IsRepoWide: lang.IsRepoWide, IsKnownNarrowed: lang.IsKnownNarrowed, FileMatchesRunner: lang.FileMatchesRunner, ForeignToRunner: lang.ForeignToRunner, FileMatchesRunnerAt: lang.FileMatchesRunnerAt, DefaultGateArgv: lang.DefaultGateArgv,
		IsExtraGateConfig: lang.IsExtraGateConfig, IsDeclValidator: lang.IsDeclValidatorProgram,
		DeclProbeSpec: lang.DeclProbeSpec, GateConfigRunners: lang.GateConfigRunners,
		DeclKind: lang.DeclKind, IsHarnessFile: lang.IsHarnessFile,
		MatchesDeclCheck: lang.MatchesDeclarativeCheck, MatchesDeclFileCheck: lang.MatchesDeclarativeFileCheck,
		MatchesProdBuild: lang.MatchesProdBuild, CoveringTests: lang.CoveringTests,
		Whole: lang.RepoWideEquivArgvs, WholeBare: lang.RepoWideOmittedFlagsArgvs, Narrow: lang.CommonNarrowProbeArgvs,
		Units: lang.BlastCompleteEquivArgvs, UnitsBare: lang.BlastOmittedFlagsArgvs, Unit: lang.SingleUnitProbeArgvs,
		Compare: func(gr string, g []string, r string, run, units []string, whole bool) TargetVerdict {
			return TargetVerdict(lang.CompareGateTargets(gr, g, r, run, units, whole))
		},
		CompareWithReqs: func(gr string, g []string, r string, run, units []string, whole bool, extraReqFlags, foreignUnits []string) TargetVerdict {
			return TargetVerdict(lang.CompareGateTargetsWithReqs(gr, g, r, run, units, whole, extraReqFlags, foreignUnits))
		},
	})
}

// scopeHead is the commit the work tree under a scopeIndex is on. An index
// names a commit by its first twelve digits.
const scopeHead = "0123456789abcdef0123456789abcdef01234567"

// scopeIndex writes the index of pkgA, pkgB, which imports it, and pkgC, which
// stands alone, under root, a work tree on scopeHead, with h's gaps. It is of
// that commit and by the current Go reader unless h says otherwise.
func scopeIndex(t *testing.T, root string, h graph.Header) {
	t.Helper()
	if h.Rev.Commit == "" {
		h.Rev.Commit = scopeHead[:12]
	}
	if h.Producers == nil {
		h.Producers = map[string]string{"go": "gosource/v2"}
	}
	if err := os.MkdirAll(filepath.Join(root, ".git"), 0o700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(root, ".git", "HEAD"), []byte(scopeHead+"\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	rev, s := graph.RevCommit(h.Rev.Commit), graph.NewStore()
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
	h.Repo = "r"
	if err := graph.SaveFile(root, s, h); err != nil {
		t.Fatal(err)
	}
}

// scopeSpec declares the gate `go test ./... -count=1 -race`.
func scopeSpec() *spec.Compiled {
	return dgSpec(spec.Trusted, dgGate("unit", "go", "test", "./...", "-count=1", "-race"))
}

// scopeRun is the record of steps, in order: "edit <path>", "run?" for a call
// that may have written any file, "! <command>" for a failed run, "in a
// wrapper <command>" for one whose output go's own passing summary is read
// from, else a passing command.
func scopeRun(t *testing.T, root string, steps ...string) *store.Run {
	t.Helper()
	const inWrapper = "in a wrapper "
	var calls []call
	for i, s := range steps {
		seq := int64(i + 1)
		p, isEdit := strings.CutPrefix(s, "edit ")
		switch {
		case isEdit:
			calls = append(calls, edit(seq, p))
		case s == "run?":
			calls = append(calls, call{seq: seq, tool: "Bash", prog: "sh", class: shape.VerbExecute, outcome: store.ExecOK, mayWrite: true})
		case strings.HasPrefix(s, inWrapper):
			calls = append(calls, call{seq: seq, tool: "Bash", prog: "./test.sh", class: shape.VerbExecute, outcome: store.ExecOK, loc: "d:repo",
				gateOutput: &store.GateOutput{Kind: outSummaryPass, Parser: "go"}})
		case strings.HasPrefix(s, "! "):
			calls = append(calls, gateCall(seq, "go-test", store.ExecFailed))
		default:
			calls = append(calls, gateCall(seq, "go-test", store.ExecOK))
		}
	}
	r := runOf(t, calls...)
	for i, s := range steps {
		if line, ok := strings.CutPrefix(s, inWrapper); ok {
			recorded(t, r, int64(i+1), line)
		} else if line := strings.TrimPrefix(s, "! "); strings.HasPrefix(line, "go test") {
			vfRun(t, r, int64(i+1), line, shape.RulesVersion)
		}
	}
	ranIn(r, root, "")
	return inPrompt(r, "p1")
}

// scopeStop is the Stop view and the row of scopeSpec's gate after steps
// (scopeRun).
func scopeStop(t *testing.T, root string, unitOf UnitOf, steps ...string) (StopView, GateState) {
	t.Helper()
	v := EvaluateStop(scopeRun(t, root, steps...), nil, scopeSpec(), dgPoint(100),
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
// the edits reach since the gate was last established, by an index of the
// commit the work tree is on, from the readers this build has. A green read
// from a wrapper's output is never more than partial, since the record does
// not hold what the wrapper ran. Break: drop PartialScope from allGreen,
// establish the gate by a partial run or a wrapper's, or read a cone with a
// gap, or an index out of date, as whole.
func TestScope_AGreenBacksThePointOnlyWhereItCoversTheEdits(t *testing.T) {
	useLangTools(t)
	gap := func(h graph.Header) *graph.Header { return &h }
	whole := gap(graph.Header{})
	by := func(producers map[string]string) *graph.Header { return &graph.Header{Producers: producers} }
	testUnit := func(rel string) string {
		if dir, ok := strings.CutSuffix(rel, "/x_test.go"); ok {
			return "r#unit:go:" + dir
		}
		if rel == "test/helpers/extra.go" {
			return "r#unit:go:test/helpers"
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
		{"no index, a narrower pass after the gate's own words", nil, []string{"edit pkgA/x.go", "go test ./... -count=1 -race", "go test ./pkgA"},
			ScopeBlastComplete, 0, 0, "", nil},
		{"no index, an edit between the two", nil, []string{"edit pkgA/x.go", "go test ./... -count=1 -race", "edit pkgA/x.go", "go test ./pkgA"},
			ScopePartial, 0, 0, "omitted", nil},
		{"no index, an unnamed write between the two", nil, []string{"edit pkgA/x.go", "go test ./... -count=1 -race", "run?", "go test ./pkgA"},
			ScopePartial, 0, 0, "", nil},
		{"no index, a failed run between the two", nil, []string{"edit pkgA/x.go", "go test ./... -count=1 -race", "! go test ./pkgA", "go test ./pkgA"},
			ScopePartial, 0, 0, "", nil},
		{"a wrapper's pass", whole, []string{"edit pkgA/x.go", "in a wrapper ./test.sh"}, ScopePartial, 0, 0, "", nil},
		{"a wrapper's pass establishes nothing", whole,
			[]string{"edit pkgA/x.go", "in a wrapper ./test.sh", "edit pkgC/x.go", "go test -race ./pkgC"},
			ScopePartial, 1, 3, "ok", []string{"pkgA", "pkgB"}},
		{"a failed run since holds it back", whole, []string{"edit pkgC/x.go", "! go test -race ./pkgA", "edit pkgC/x.go", "go test -race ./pkgC"},
			ScopePartial, 1, 1, "ok", nil},
		{"a file refused", gap(graph.Header{Refused: 1}), []string{"edit pkgB/x.go", "go test -race ./pkgB"}, ScopePartial, 1, 1, "ok", nil},
		{"a folder left out", gap(graph.Header{LeftOut: 1}), []string{"edit pkgB/x.go", "go test -race ./pkgB"}, ScopePartial, 1, 1, "ok", nil},
		{"a language not claimed", gap(graph.Header{Unclaimed: []graph.UnclaimedLang{{Ext: ".zig", Files: 1}}}), []string{"edit pkgB/x.go", "go test -race ./pkgB"}, ScopePartial, 1, 1, "ok", nil},
		{"the index of another commit", gap(graph.Header{Rev: graph.HeaderRev{Commit: "fedcba987654"}}), []string{"edit pkgB/x.go", "go test -race ./pkgB"}, ScopePartial, 1, 1, "ok", nil},
		{"the index of no commit", gap(graph.Header{Rev: graph.HeaderRev{Commit: "C1"}}), []string{"edit pkgB/x.go", "go test -race ./pkgB"}, ScopePartial, 1, 1, "ok", nil},
		{"both by the synced reader", by(map[string]string{"go": "pgraph/v1", "py": "pylite/17"}), []string{"edit pkgB/x.go", "go test -race ./pkgB"}, ScopeBlastComplete, 1, 1, "ok", nil},
		{"an older reader of Go", by(map[string]string{"go": "gosource/v1"}), []string{"edit pkgB/x.go", "go test -race ./pkgB"}, ScopePartial, 1, 1, "ok", nil},
		{"an older reader of another language", by(map[string]string{"go": "gosource/v2", "py": "pylite/16"}), []string{"edit pkgB/x.go", "go test -race ./pkgB"}, ScopePartial, 1, 1, "ok", nil},
		{"no reader named", by(map[string]string{}), []string{"edit pkgB/x.go", "go test -race ./pkgB"}, ScopePartial, 1, 1, "ok", nil},
		{"an unnamed write before the run", whole, []string{"edit pkgB/x.go", "run?", "go test -race ./pkgB"}, ScopePartial, 1, 1, "ok", nil},
		{"a file the index does not hold", whole, []string{"edit pkgB/new.go", "go test -race ./pkgB"}, ScopePartial, 0, 0, "ok", nil},
		{"a test file only its unit runs", whole, []string{"edit pkgB/x_test.go", "go test -race ./pkgB"}, ScopeBlastComplete, 1, 1, "ok", nil},
		{"a test file of a unit another imports", whole, []string{"edit pkgA/x_test.go", "go test -race ./pkgA"}, ScopePartial, 1, 2, "ok", []string{"pkgB"}},
		{"no index, a test file", nil, []string{"edit pkgB/x_test.go", "go test -race ./pkgB"}, ScopePartial, 1, 1, "ok", nil},
		{"a helper in a test folder", whole, []string{"edit test/helpers/extra.go", "go test -race ./test/helpers"}, ScopePartial, 0, 0, "ok", nil},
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

// TestScope_AnIndexWithNoWorkTreeIsNotWhole: with no .git beside the index
// there is no commit to hold it to, so a leaf's own run is partial. Control:
// a linked work tree, whose .git is a file, is on the commit its own HEAD
// names. Break: read a missing HEAD as a match, or .git as a folder alone.
func TestScope_AnIndexWithNoWorkTreeIsNotWhole(t *testing.T) {
	useLangTools(t)
	for name, c := range map[string]struct {
		linked bool
		scope  GateScope
	}{"no .git": {false, ScopePartial}, "a linked work tree": {true, ScopeBlastComplete}} {
		t.Run(name, func(t *testing.T) {
			root, own := t.TempDir(), t.TempDir()
			scopeIndex(t, root, graph.Header{})
			git := filepath.Join(root, ".git")
			if c.linked {
				if err := os.Rename(filepath.Join(git, "HEAD"), filepath.Join(own, "HEAD")); err != nil {
					t.Fatal(err)
				}
			}
			if err := os.RemoveAll(git); err != nil {
				t.Fatal(err)
			}
			if c.linked {
				if err := os.WriteFile(git, []byte("gitdir: "+own+"\n"), 0o600); err != nil {
					t.Fatal(err)
				}
			}
			if _, g := scopeStop(t, root, nil, "edit pkgB/x.go", "go test -race ./pkgB"); g.Scope() != c.scope {
				t.Errorf("scope %q, want %q", g.Scope(), c.scope)
			}
		})
	}
}

// TestScope_WithNoToolsARunWithOtherArgumentsIsPartial: the wiring fails
// closed, and so does every point but a Stop's and a boundary's, which read no
// index. Break: a default of full.
func TestScope_WithNoToolsARunWithOtherArgumentsIsPartial(t *testing.T) {
	was := scopeTools
	t.Cleanup(func() { scopeTools = was })
	UseScopeTools(ScopeTools{})
	v, g := scopeStop(t, t.TempDir(), nil, "edit pkgA/x.go", "go test ./...")
	if g.Scope() != ScopePartial || v.Snap.RecordGreen || v.Summary.Row != RowScopedPass {
		t.Errorf("scope %q, record green %v, row %s, want partial, false, %s", g.Scope(), v.Snap.RecordGreen, v.Summary.Row, RowScopedPass)
	}
}

// TestScope_ARunUnderGOFLAGSIsNoRunOfTheGate: GOFLAGS on the line may hold a
// -run or a -short, which the record does not, so a go test behind it names no
// runner and the gate stands as if nothing ran. Control: the same line under
// another variable is the gate's own run. Break: drop go from refusesRun's
// reading of the words before the runner.
func TestScope_ARunUnderGOFLAGSIsNoRunOfTheGate(t *testing.T) {
	useLangTools(t)
	for _, c := range []struct {
		line  string
		green bool
	}{
		{"GOFLAGS=-run=TestOne go test ./... -count=1 -race", false},
		{"GOFLAGS=-short go test ./...", false},
		{"env GOFLAGS=-short go test ./... -count=1 -race", false},
		{"export GOFLAGS=-short && go test ./... -count=1 -race", false},
		{"GOMAXPROCS=2 go test ./... -count=1 -race", true},
	} {
		t.Run(c.line, func(t *testing.T) {
			root := t.TempDir()
			scopeIndex(t, root, graph.Header{})
			r := runOf(t, edit(1, "pkgA/x.go"), call{seq: 2, tool: "Bash", prog: "go", class: shape.VerbExecute, outcome: store.ExecOK, loc: "d:repo"})
			if c.green {
				vfRun(t, r, 2, c.line, shape.RulesVersion)
			} else {
				recorded(t, r, 2, c.line)
			}
			ranIn(r, root, "")
			v := EvaluateStop(inPrompt(r, "p1"), nil, scopeSpec(), dgPoint(100), time.Time{}, StopInput{PromptID: "p1", Key: dgKey, Root: root})
			g, ok := gateNamed(v.Snap.Gates, "spec:unit")
			if !ok || (g.State == Green) != c.green || v.Snap.RecordGreen != c.green || (v.Summary.Row == RowVerified) != c.green {
				t.Errorf("gate %+v (present %v), record green %v, row %s, want green %v", g, ok, v.Snap.RecordGreen, v.Summary.Row, c.green)
			}
		})
	}
}

// TestScope_APartialGreenBacksNoClaimAndNoBoundary: the readers beside the
// Stop's row hold the same law. After a run of part of the gate, or one in a
// wrapper, a claim of a pass is unknown, the gate keeps the done mark off, it
// is no evidence a rule asks for, and a commit, a push and a pull request are
// each told the gate is owed. After the whole suite none of that holds.
// Break: read a gate's own state in claimState, leave a green out of
// openGates, or evaluate a boundary with no index.
func TestScope_APartialGreenBacksNoClaimAndNoBoundary(t *testing.T) {
	useLangTools(t)
	for _, c := range []struct {
		name, run string
		backs     bool
	}{
		{"one folder", "go test ./pkgA", false},
		{"one of the two units reached", "go test -race ./pkgA", false},
		{"a wrapper", "in a wrapper ./test.sh", false},
		{"both units reached", "go test -race ./pkgA ./pkgB", true},
		{"the whole suite", "go test -race ./...", true},
		{"the gate's own words", "go test ./... -count=1 -race", true},
	} {
		t.Run(c.name, func(t *testing.T) {
			root := t.TempDir()
			scopeIndex(t, root, graph.Header{})
			steps := []string{"edit pkgA/x.go", c.run}
			v, g := scopeStop(t, root, nil, steps...)
			state, evidence, open := Unknown, triNo, 1
			if c.backs {
				state, evidence, open = Green, triYes, 0
			}
			if got := claimState(&g); got != state {
				t.Errorf("a claim reads the gate %s, want %s", got, state)
			}
			if got := RequiredNotGreen(v.Snap.Gates); got == c.backs {
				t.Errorf("a required gate not green: %v, want %v", got, !c.backs)
			}
			scan := Claims([]byte("All tests pass."), nil, dgKey, v.Snap.Gates, true, SourceFinalMessage, nil)
			if len(scan.Claims) == 0 || slices.ContainsFunc(scan.Claims, func(c ClaimVerdict) bool { return State(c.Verdict) != state }) {
				t.Errorf("claims %+v, want one, of verdict %s", scan.Claims, state)
			}
			for _, ev := range []string{"unit", "kind:test"} {
				if got := evidenceTri(ev, v.Snap.Gates); got != evidence {
					t.Errorf("evidence %s reads %v, want %v", ev, got, evidence)
				}
			}
			for _, b := range []Boundary{{Commit: true}, {}, {PullRequest: true}} {
				found := AtBoundary(scopeRun(t, root, steps...), nil, scopeSpec(), dgKey, root, Point{Seq: 100, SessionID: "s1"}, stopNow, b)
				if len(found) != open {
					t.Fatalf("before a %s: %+v, want %d findings", b.PointKind(), found, open)
				}
				if open > 0 && !strings.Contains(found[0].Message.Text(), "unit") {
					t.Errorf("before a %s: %q, want it to name the gate owed", b.PointKind(), found[0].Message.Text())
				}
			}
		})
	}
}

func TestP0_13_17_P1_71_NarrowedRepeatAndLearnedScope(t *testing.T) {
	useLangTools(t)

	// P0-13: repeating a narrowed inferred/CI command must NEVER advance `from` and promote to ScopeFull.
	r := runOf(t,
		edit(1, "pkgA/a.go"),
		call{seq: 2, tool: "Bash", prog: "go", class: shape.VerbExecute, outcome: store.ExecOK, loc: "d:repo"},
		call{seq: 3, tool: "Bash", prog: "go", class: shape.VerbExecute, outcome: store.ExecOK, loc: "d:repo"},
	)
	recorded(t, r, 2, "go test -run TestFoo ./pkgA")
	recorded(t, r, 3, "go test -run TestFoo ./pkgA")
	root := t.TempDir()
	scopeIndex(t, root, graph.Header{})
	ranIn(r, root, "")
	v := EvaluateStop(inPrompt(r, "p1"), nil, scopeSpec(), dgPoint(100), time.Time{}, StopInput{PromptID: "p1", Key: dgKey, Root: root})
	g, ok := gateNamed(v.Snap.Gates, "spec:unit")
	if !ok || g.VerifiedGreen() {
		t.Fatalf("P0-13: repeated narrowed test promoted to VerifiedGreen: %+v (present=%v)", g, ok)
	}

	// P0-17: learned gate run with empty runnerName ("") must evaluate ScopePartial.
	lg := []GateState{{Kind: kindTest, Source: sourceLearned, State: Green, LastRun: &RunRef{Seq: 2}}}
	lruns := []gateRun{{Seq: 2, ExecSeq: ptr(int64(2)), Outcome: store.ExecOK, Program: "zig", Location: "d:repo"}}
	evaluateLearnedScopes(lg, lruns, dgKey, root, 10, &classified{checkScope: true})
	if lg[0].scope.scope != ScopePartial {
		t.Fatalf("P0-17: unmapped learned run got %s, want ScopePartial", lg[0].scope.scope)
	}

	// P1-71: unknown CI/inferred runner with no narrowing flags verifies on 1 honest green run.
	if lang.IsKnownNarrowed("", []string{"zig", "test"}) {
		t.Fatal("P1-71: bare zig test flagged as IsKnownNarrowed")
	}
	rZig := runOf(t, edit(1, "src/main.zig"), call{seq: 2, tool: "Bash", prog: "zig", class: shape.VerbExecute, outcome: store.ExecOK, loc: "d:repo"})
	recorded(t, rZig, 2, "zig test")
	spZig := dgSpec(spec.Trusted, dgGate("zig", "zig", "test"))
	ranIn(rZig, root, "")
	vZig := EvaluateStop(inPrompt(rZig, "p1"), nil, spZig, dgPoint(100), time.Time{}, StopInput{PromptID: "p1", Key: dgKey, Root: root})
	gz, ok := gateNamed(vZig.Snap.Gates, "spec:zig")
	if !ok || !gz.VerifiedGreen() {
		t.Fatalf("P1-71: honest unknown CI run did not verify: %+v (present=%v)", gz, ok)
	}
}
