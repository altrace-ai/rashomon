package recap

import (
	"encoding/json"
	"fmt"
	"path/filepath"
	"strconv"
	"strings"
	"testing"
	"time"

	"github.com/altrace-ai/rashomon/v2/internal/digest"
	"github.com/altrace-ai/rashomon/v2/internal/graph"
	"github.com/altrace-ai/rashomon/v2/internal/shape"
	"github.com/altrace-ai/rashomon/v2/internal/spec"
	"github.com/altrace-ai/rashomon/v2/internal/store"
	"github.com/altrace-ai/rashomon/v2/internal/verify"
)

// scopedKey is the install key the scoped views digest their lines under.
var scopedKey = []byte("scoped-pass-test-key-0123456789")

// scopedView is the Stop view, through the tools this package's init wires, of
// a session in root that edits each of files and then passes each of runs,
// under a trusted spec declaring gates by id. A gate's scope is verify's own to
// set, so the view is evaluated and not built by hand.
func scopedView(t *testing.T, root string, gates map[string][]string, order, files, runs []string) verify.StopView {
	t.Helper()
	prompt, masked := "p1", shape.MaskedNone
	r := &store.Run{Dir: "s1", Coverage: []store.Coverage{{Type: store.TypeCoverage, SchemaVersion: store.SessionSchemaVersion, SessionID: "s1",
		Phase: store.PhasePost, State: store.StateVerified, HookEntry: store.EntryPresentSettings, Probe: store.ProbeFresh}}}
	seq := int64(0)
	add := func(d store.Declaration, e store.Execution) {
		id, end := "t"+strconv.FormatInt(seq, 10), seq+2
		d.Type, d.SchemaVersion, d.Seq, d.ToolUseID, d.SessionID, d.PromptID, d.Project = store.TypeDeclaration, store.CallSchemaVersion, seq+1, id, "s1", &prompt, &root
		e.Type, e.SchemaVersion, e.Seq, e.ToolUseID, e.SessionID, e.ToolName = store.TypeExecution, store.CallSchemaVersion, &end, id, "s1", d.ToolName
		e.Outcome, e.RulesVersion, d.RulesVersion = store.ExecOK, shape.RulesVersion, shape.RulesVersion
		r.Declarations, r.Executions = append(r.Declarations, d), append(r.Executions, e)
		seq = end
	}
	for _, f := range files {
		d := store.Declaration{ToolName: "Edit"}
		d.FilePath, d.Shape.VerbClass = &f, shape.VerbWrite
		add(d, store.Execution{})
	}
	for _, line := range runs {
		input, err := json.Marshal(map[string]string{"command": line})
		if err != nil {
			t.Fatal(err)
		}
		declared, _, _ := shape.DeriveDeclared("Bash", input, scopedKey)
		s := shape.Derive("Bash", input, scopedKey)
		add(store.Declaration{ToolName: "Bash", Shape: declared, Launch: declared.Launch, StartShown: true, CWDDigest: shape.CWDDigest(scopedKey, filepath.Clean(root))},
			store.Execution{StatusMasked: &masked, RunnerDigest: s.RunnerDigest, RunnerKind: s.RunnerKind, RunnerName: s.RunnerName, ExecutedDigest: s.Digest})
	}
	sp := &spec.Compiled{Sources: []spec.Source{{Path: "/r/spec.json", Digest: "sha256:0", Trust: spec.Trusted}}, Trust: spec.Trusted}
	yes := true
	for _, id := range order {
		sp.Gates = append(sp.Gates, spec.Declared{ID: specPrefix + id, Gate: spec.Gate{ID: id, Kind: "test", Argv: gates[id], Match: "prefix", Required: &yes}})
	}
	v := verify.EvaluateStop(r, nil, sp, verify.Point{Kind: verify.PointStop, Seq: seq, SessionID: "s1"}, time.Time{},
		verify.StopInput{PromptID: prompt, Key: scopedKey, Root: root})
	if v.Summary.Row != verify.RowScopedPass || v.Snap.RecordGreen {
		t.Fatalf("premise: row %s, record green %v, gates %+v; want %s and false", v.Summary.Row, v.Snap.RecordGreen, v.Snap.Gates, verify.RowScopedPass)
	}
	return v
}

// TestScopedPass_AWrapKeepsTheReadClauseWhole: a sentence whose gate passed by
// its output breaks before the clause that says so, never inside it.
func TestScopedPass_AWrapKeepsTheReadClauseWhole(t *testing.T) {
	const s = "scoped pass - python -m pytest ran with other arguments and passed (read from its output; the pipe hid the exit status)"
	want := "scoped pass - python -m pytest ran with other arguments and passed\n" + continuation() + "(read from its output; the pipe hid the exit status)"
	if got := wrapScopedFit(prefix, s); got != want {
		t.Errorf("wrapped as\n%s\nwant\n%s", got, want)
	}
}

// scopedIndex writes under root an index in which each of users imports lib.
func scopedIndex(t *testing.T, root, lib string, users ...string) {
	t.Helper()
	rev, s := graph.RevCommit("c1"), graph.NewStore()
	edge := func(src graph.ID, p graph.Pred, dst graph.ID) {
		s.AssertEdge(graph.Edge{Src: src, Pred: p, Dst: dst, Tier: graph.Algorithmic, Conf: 1, Status: graph.Asserted, Rev: rev})
	}
	for _, u := range append([]string{lib}, users...) {
		unit, file := graph.UnitID("go", u), graph.FileID(u+"/x.go")
		s.AssertNode(graph.Node{ID: unit, Kind: "unit", Tier: graph.Algorithmic, Conf: 1, Status: graph.Asserted, Rev: rev})
		s.AssertNode(graph.Node{ID: file, Kind: "file", Tier: graph.Algorithmic, Conf: 1, Status: graph.Asserted, Rev: rev})
		edge(unit, graph.Contains, file)
		if u != lib {
			edge(file, graph.Imports, graph.UnitID("go", lib))
		}
	}
	if err := graph.SaveFile(root, s, graph.Header{Repo: "r", Rev: graph.HeaderRev{Commit: "c1"}}); err != nil {
		t.Fatal(err)
	}
}

// TestScopedPass_TheLineWaitsForAHuman: the value line and the end line of a
// scoped pass open with it, never say verified, name what ran, give under it
// what is still to settle, and hold every line to lineColumns. Break: the
// verified row's lead, a gate dropped to fit, or a rider past the width.
func TestScopedPass_TheLineWaitsForAHuman(t *testing.T) {
	race := []string{"go", "test", "./...", "-race"}
	plain := []string{"go", "test", "./..."}
	many := make([]string, 12)
	for i := range many {
		many[i] = fmt.Sprintf("internal/service%02d", i)
	}
	const other = " ran with other arguments and passed.\n"
	for _, c := range []struct {
		name  string
		gates map[string][]string
		order []string
		users []string // the packages that import internal/a in the index; nil for no index
		runs  []string
		want  []string // whole lines, after the prefix or the continuation
	}{
		{"flags left out", map[string][]string{"unit": race}, []string{"unit"}, nil, []string{"go test ./..."},
			[]string{"scoped pass - 'unit'" + other, "required gate flags omitted; awaits human or full suite.\n"}},
		{"nothing more is known", map[string][]string{"unit": plain}, []string{"unit"}, nil, []string{"go test -run TestX ./..."},
			[]string{"scoped pass - 'unit'" + other, "full verification awaits human or the full gate suite.\n"}},
		{"a unit untested", map[string][]string{"unit": race}, []string{"unit"}, []string{"internal/api"}, []string{"go test -race ./internal/a"},
			[]string{"scoped pass - 'unit'" + other, "untested impacted units (1/2): 'internal/api'.\n"}},
		{"more units than fit", map[string][]string{"unit": race}, []string{"unit"}, many, []string{"go test -race ./internal/a"},
			[]string{"scoped pass - 'unit'" + other, "untested impacted units (12/13): 'internal/service00', +11 more.\n"}},
		{"a unit name wider than the line", map[string][]string{"unit": race}, []string{"unit"}, []string{"internal/" + strings.Repeat("w", 70)}, []string{"go test -race ./internal/a"},
			[]string{"scoped pass - 'unit'" + other, "untested impacted units (1/2).\n"}},
		{"a 24-rune id", map[string][]string{"unit-tests-of-the-module": plain}, []string{"unit-tests-of-the-module"}, nil, []string{"go test -short ./..."},
			[]string{"scoped pass - go test" + other, "full verification awaits human or the full gate suite.\n"}},
		{"beside a gate's own words", map[string][]string{"unit": plain, "vet": {"go", "vet", "./..."}}, []string{"unit", "vet"}, nil,
			[]string{"go vet ./...", "go test -short ./..."}, []string{"scoped pass - 'vet' passed,\n", "'unit'" + other}},
	} {
		t.Run(c.name, func(t *testing.T) {
			root := t.TempDir()
			if c.users != nil {
				scopedIndex(t, root, "internal/a", c.users...)
			}
			v := scopedView(t, root, c.gates, c.order, []string{"internal/a/x.go"}, c.runs)
			p := EndParts{Digest: &digest.Digest{}, View: v, Speaks: true, Summary: true}
			p.Fill("")
			end, flag, _ := EndLine(p, "sess-1", false)
			if flag {
				t.Error("the done flag fired with no claim")
			}
			for kind, line := range map[string]string{"value line": ValueLine(v, Impact{}, "sess-1", false), "end line": end} {
				if !strings.HasPrefix(line, prefix+"scoped pass -") || strings.Contains(line, "verified") {
					t.Errorf("%s does not open with the scoped pass, or says verified:\n%s", kind, line)
				}
				for i, want := range c.want {
					lead := continuation()
					if i == 0 {
						lead = prefix
					}
					if !strings.Contains(line, lead+want) {
						t.Errorf("%s lacks %q:\n%s", kind, lead+want, line)
					}
				}
				for _, l := range strings.Split(line, "\n") {
					if n := columns(l); n > lineColumns {
						t.Errorf("%s: %d columns, want at most %d: %q", kind, n, lineColumns, l)
					}
				}
			}
			v.Scan = verify.ClaimScan{Claims: []verify.ClaimVerdict{{Class: verify.ClaimDone, Strict: true, Verdict: verify.Verdict(verify.Unknown)}}}
			flagLine, fired := DoneFlag(v, "sess-1", false)
			if !fired || !strings.HasPrefix(flagLine, prefix+doneLead+"scoped pass -") || strings.Contains(flagLine, "verified") {
				t.Errorf("done flag = %v %q, want fired scoped pass without verified", fired, flagLine)
			}
			if wantRider := c.want[len(c.want)-1]; strings.Contains(wantRider, "awaits") || strings.Contains(wantRider, "untested") {
				if !strings.Contains(flagLine, continuation()+wantRider) {
					t.Errorf("done flag lacks rider %q:\n%s", wantRider, flagLine)
				}
			}
			for _, l := range strings.Split(flagLine, "\n") {
				if n := columns(l); n > lineColumns {
					t.Errorf("done flag: %d columns, want at most %d: %q", n, lineColumns, l)
				}
			}
		})
	}
}
