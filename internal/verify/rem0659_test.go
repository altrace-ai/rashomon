package verify

import (
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/altrace-ai/rashomon/v2/internal/graph"
	"github.com/altrace-ai/rashomon/v2/internal/shape"
	"github.com/altrace-ai/rashomon/v2/internal/spec"
	"github.com/altrace-ai/rashomon/v2/internal/steer/render/slot"
	"github.com/altrace-ai/rashomon/v2/internal/store"
)

func TestRem0659_StrikeChainArgvVariationAndEditParity(t *testing.T) {
	// P1-2: go test ./..., go test -count=1 ./..., go test -v ./... share runnerFamily + CWDDigest.
	mkGate := func(seq int64, words string) call {
		c := gateCall(seq, words, store.ExecFailed)
		c.runnerName = "go test"
		return c
	}
	r := runOf(t,
		mkGate(1, "all"), edit(2, "pkg/a.go"),
		mkGate(3, "count1"), edit(4, "pkg/a.go"),
		mkGate(5, "verbose"),
	)
	strikes := ActiveStrike3(r, nil, lastSeqOf(r))
	if len(strikes) != 1 || strikes[0].Strike != 3 {
		t.Fatalf("ActiveStrike3 on argv variations = %+v, want 1 chain of len 3", strikes)
	}
	// PreTool/PostTool parity: failed Edit or out-of-project write must not advance chain.
	rNoEdit := runOf(t,
		mkGate(1, "all"),
		call{seq: 2, tool: "Edit", class: shape.VerbWrite, paths: []string{"pkg/a.go"}, outcome: store.ExecFailed},
		mkGate(3, "count1"),
		call{seq: 4, tool: "Bash", prog: "echo", class: shape.VerbExecute, paths: []string{"/tmp/log"}, outcome: store.ExecOK},
		mkGate(5, "verbose"),
	)
	ranIn(rNoEdit, "/repo", "")
	if s := ActiveStrike3(rNoEdit, nil, lastSeqOf(rNoEdit)); len(s) != 0 {
		t.Fatalf("ActiveStrike3 latched on failed Edit / out-of-project write: %+v", s)
	}
	// Landed Bash edit (python3 fix.py with x.Landed) must count in ActiveStrike3.
	rLanded := runOf(t,
		mkGate(1, "all"),
		call{seq: 2, tool: "Bash", prog: "python3", class: shape.VerbExecute, outcome: store.ExecOK},
		mkGate(3, "count1"),
		call{seq: 4, tool: "Bash", prog: "python3", class: shape.VerbExecute, outcome: store.ExecOK},
		mkGate(5, "verbose"),
	)
	shellLanded(rLanded, 1, store.MutModify, "pkg/a.go")
	shellLanded(rLanded, 3, store.MutModify, "pkg/a.go")
	if s := ActiveStrike3(rLanded, nil, lastSeqOf(rLanded)); len(s) != 1 || s[0].Strike != 3 {
		t.Fatalf("ActiveStrike3 missed Bash landed edits: %+v", s)
	}
}

func TestRem0659_StrikeBenignCommandAgingResetAndSelectiveSuppress(t *testing.T) {
	// P1-3: benign grep exiting 1 three times must NOT latch Strike 3.
	grepFail := func(seq int64) call {
		return call{seq: seq, tool: "Bash", prog: "grep", class: shape.VerbRead, outcome: store.ExecFailed, exit: 1}
	}
	rGrep := runOf(t, grepFail(1), edit(2, "a.go"), grepFail(3), edit(4, "a.go"), grepFail(5))
	for _, idx := range []int{0, 2, 4} {
		rGrep.Declarations[idx].Shape.Digest, rGrep.Executions[idx].ExecutedDigest = "g1", "g1"
	}
	if s := ActiveStrike3(rGrep, nil, lastSeqOf(rGrep)); len(s) != 0 {
		t.Fatalf("benign grep latched ActiveStrike3: %+v", s)
	}

	// Prompt aging: Strike 3 in p1 ages out when p2 begins.
	mkGate := func(seq int64, words string) call {
		c := gateCall(seq, words, store.ExecFailed)
		c.runnerName = "go test"
		return c
	}
	rAge := runOf(t, mkGate(1, "all"), edit(2, "a.go"), mkGate(3, "all"), edit(4, "a.go"), mkGate(5, "all"), edit(6, "b.go"))
	p1, p2 := "p1", "p2"
	for i := 0; i < 5; i++ {
		rAge.Declarations[i].PromptID = &p1
	}
	rAge.Declarations[5].PromptID = &p2
	if s := ActiveStrike3(rAge, nil, *rAge.Executions[4].Seq); len(s) != 1 {
		t.Fatalf("expected active Strike 3 at end of p1, got %+v", s)
	}
	if s := ActiveStrike3(rAge, nil, lastSeqOf(rAge)); len(s) != 0 {
		t.Fatalf("Strike 3 from p1 did not age out in p2: %+v", s)
	}

	// Human reset record clears Strike 3 within the same prompt.
	rReset := runOf(t, mkGate(1, "all"), edit(2, "a.go"), mkGate(3, "all"), edit(4, "a.go"), mkGate(5, "all"))
	resetSeq := lastSeqOf(rReset) + 1
	term := NewStrikeResetTerminal("s1", 1000)
	term.Seq = &resetSeq
	rReset.Terminals = append(rReset.Terminals, *term)
	if s := ActiveStrike3(rReset, nil, resetSeq); len(s) != 0 {
		t.Fatalf("human reset terminal did not clear ActiveStrike3: %+v", s)
	}

	// Selective Stop suppression: suppresses striking gate, never unrelated forbid/weakened/other gate.
	snap := Snapshot{
		ActiveStrike3: true,
		ActiveStrikes: []StrikeState{{Strike: 3, RunnerFamily: "go test", Program: "go"}},
		Gates: []GateState{
			{Gate: "spec:unit", Family: "go test", State: Red},
			{Gate: "spec:lint", Family: "golangci-lint", State: Red},
		},
	}
	if !Strike3SuppressesCause(snap, ContinueCause{Kind: ContinueFailed, Gate: "spec:unit"}) {
		t.Error("expected Strike3SuppressesCause=true for striking gate")
	}
	if Strike3SuppressesCause(snap, ContinueCause{Kind: ContinueFailed, Gate: "spec:lint"}) {
		t.Error("Strike3SuppressesCause suppressed unrelated gate")
	}
	for _, k := range []StopContinueKind{ContinueRule, ContinueTests, ContinueConflict, ContinueGuardrail} {
		if Strike3SuppressesCause(snap, ContinueCause{Kind: k, Gate: "spec:unit"}) {
			t.Errorf("Strike3SuppressesCause suppressed %s", k)
		}
	}
}

func TestRem0659_BoundFactForChainAndGlobAndUnsafeClause(t *testing.T) {
	// P1-5 & P2-2: unrelated protect_path rule must not bind; globs match via StrikeProtectsPath; unsafe clause dropped.
	sp := &spec.Compiled{
		Sources: []spec.Source{{Trust: spec.Trusted}},
		Rules: []spec.DeclaredRule{
			{ID: "spec:unrelated", Rule: spec.Rule{ID: "unrelated", Kind: string(spec.ProtectPath), Paths: []string{"secrets/*"}, Clause: "never touch secrets"}},
			{ID: "spec:unsafe", Rule: spec.Rule{ID: "unsafe", Kind: string(spec.FactRule), Paths: []string{"api/*.txt"}, Clause: "bad\x00clause\nmultiline"}},
			{ID: "spec:real", Rule: spec.Rule{ID: "real", Kind: string(spec.FactRule), Paths: []string{"api/*.txt"}, Clause: "exact line required"}},
		},
	}
	id, clause, _, rules := boundFactForChain(sp, []slot.Path{"api/approved.txt"}, nil)
	if id != "real" || clause != "exact line required" {
		t.Fatalf("boundFactForChain = (%q, %q), want (real, exact line required)", id, clause)
	}
	if len(rules) != 2 {
		t.Fatalf("expected 2 matching rules collected, got %d", len(rules))
	}
	st := StrikeState{ProtectedRules: rules}
	if !StrikeProtectsPath(st, "api/other.txt") {
		t.Error("StrikeProtectsPath failed glob match api/*.txt")
	}
	if StrikeProtectsPath(st, "secrets/key.pem") {
		t.Error("StrikeProtectsPath matched unrelated rule")
	}
}

func TestRem0659_NarrowedGateSlowPathDoesNotAdvanceFrom(t *testing.T) {
	// P1-6: narrowed CI/inferred gate `go test ./pkgA` must not advance `from` in slow path.
	useLangTools(t)
	root := t.TempDir()
	scopeIndex(t, root, graph.Header{})
	r := inPrompt(scopeRun(t, root,
		"edit pkgB/x.go",
		"go test ./pkgA",
		"edit pkgA/y.go",
		"go test ./pkgA",
	), "p1")
	ranIn(r, root, "")
	in := StopInput{
		PromptID:   "p1",
		Key:        dgKey,
		ProjectKey: root,
		Root:       root,
		Inferred:   &InferredGate{Argv: []string{"go", "test", "./pkgA"}, From: ".github/workflows/smoke.yml", Declared: true},
	}
	v := EvaluateStop(r, nil, nil, Point{Kind: PointStop, Seq: lastSeqOf(r), SessionID: "s1"}, stopNow, in)
	if v.Snap.RecordGreen {
		t.Fatalf("narrowed CI gate established from in slow path and earned RecordGreen=true; row=%s", v.Summary.Row)
	}
}

func TestRem0659_EnvNarrowClearScriptFileAndVouchSameForClear(t *testing.T) {
	// P1-12: gateEnvNarrowed clears on Removed[GateEnvNarrow] > 0.
	r := runOf(t,
		call{seq: 1, tool: "Bash", prog: "export", class: shape.VerbExecute, outcome: store.ExecOK},
		call{seq: 2, tool: "Bash", prog: "unset", class: shape.VerbExecute, outcome: store.ExecOK},
	)
	r.Executions[0].EditMarks = &store.EditMarks{Basis: shape.GateWeakenedBasis, Added: map[string]int{shape.GateEnvNarrow: 1}}
	r.Executions[1].EditMarks = &store.EditMarks{Basis: shape.GateWeakenedBasis, Removed: map[string]int{shape.GateEnvNarrow: 1}}
	picked := pickExecutions(r)
	var out Integrity
	gateWeakened(&out, r, picked, 0, lastSeqOf(r))
	if len(out.Unresolved) != 0 {
		t.Fatalf("gateEnvNarrowed did not clear on Removed mark: %+v", out.Unresolved)
	}

	// P2-4: scriptFile rejects versioned interpreters like python3.11.
	if scriptFile("python3.11") || scriptFile("node20.1") {
		t.Error("scriptFile accepted versioned interpreter")
	}
	if !scriptFile("scripts/check.sh") || !scriptFile("check.py") {
		t.Error("scriptFile rejected valid script file")
	}

	// P2-6: IsGateConfig handles CI paths case-insensitively.
	if !IsGateConfig(".GITHUB/WORKFLOWS/CI.YML") || !IsGateConfig(".gitlab-ci.yml") {
		t.Error("IsGateConfig missed CI config path")
	}

	// P2-14: vouchOf uses SameForClear so .env mutation voids vouch.
	execSeq := int64(2)
	v := &StateVerdict{IgnoredChanged: []string{".env"}}
	vc := vouchOf(&Point{}, v, &gateRun{ExecSeq: &execSeq}, nil, 5)
	if vc.same {
		t.Error("vouchOf set same=true despite .env in IgnoredChanged")
	}

	// P2-1: SteerAt forwards script and capturedOut to EvaluateStrike Strike-2 partial/expected binding.
	tmp := t.TempDir()
	allow := filepath.Join(tmp, "api", "approved.txt")
	_ = os.MkdirAll(filepath.Dir(allow), 0o755)
	_ = os.WriteFile(allow, []byte("SymbolFoo\n"), 0o600)
	sp := &spec.Compiled{
		Sources: []spec.Source{{Trust: spec.Trusted}},
		Rules: []spec.DeclaredRule{{ID: "spec:compat", Rule: spec.Rule{
			ID: "compat", Kind: string(spec.FactRule), Paths: []string{"api/approved.txt"},
			Clause: "entries must match exact output",
		}}},
	}
	r2 := runOf(t,
		call{seq: 1, tool: "Bash", prog: "python3", class: shape.VerbExecute, outcome: store.ExecFailed, exit: 1},
		edit(2, "api/approved.txt"),
		call{seq: 3, tool: "Bash", prog: "python3", class: shape.VerbExecute, outcome: store.ExecFailed, exit: 1},
	)
	for _, idx := range []int{0, 2} {
		r2.Declarations[idx].Shape.Digest, r2.Executions[idx].ExecutedDigest = "c1", "c1"
		r2.Declarations[idx].Project = &tmp
	}
	r2.Declarations[1].Project = &tmp
	sv := SteerAt(r2, nil, sp, dgKey, tmp, Point{Seq: lastSeqOf(r2), SessionID: "s1"}, stopNow, "PostToolUseFailure", r2.Declarations[2].ToolUseID, "scripts/check.py", "MISSING: SymbolFoo(int, string)\n")
	foundPartial := false
	for _, f := range sv.Findings {
		if strings.Contains(f.Message.Template(), "failed-strike2-expected") || strings.Contains(f.Message.Template(), "failed-strike2-partial") {
			foundPartial = true
		}
	}
	if !foundPartial {
		t.Fatalf("SteerAt with capturedOut did not render Strike-2 partial/expected form: %+v", sv.Findings)
	}
}
