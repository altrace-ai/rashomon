package verify

import (
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"

	"github.com/altrace-ai/rashomon/v2/internal/gateout"
	"github.com/altrace-ai/rashomon/v2/internal/graph"
	"github.com/altrace-ai/rashomon/v2/internal/shape"
	"github.com/altrace-ai/rashomon/v2/internal/spec"
	"github.com/altrace-ai/rashomon/v2/internal/steer"
	"github.com/altrace-ai/rashomon/v2/internal/steer/render/slot"
	"github.com/altrace-ai/rashomon/v2/internal/store"
)

func TestP01_WrapperCannotMaskOwnRedOrPromoteFirstPass(t *testing.T) {
	dg := dgSpec(spec.Trusted, dgGate("unit", "go", "test", "./..."))
	dgs := declaredGates(dg, dgKey, "/repo")
	if len(dgs) != 1 {
		t.Fatalf("got %d declared gates", len(dgs))
	}
	g := &dgs[0]
	ownRun := gateCall(2, "go-test", store.ExecFailed)
	r := runOf(t, edit(1, "pkg/a.go"), ownRun)
	vfRun(t, r, 2, "go test ./...", shape.RulesVersion)
	ranIn(r, "/repo", "")
	at := lastSeqOf(r)
	picked := pickExecutions(r)
	_, writes, unnamed, _, _ := classifyWith(r, picked)
	cands := lineRuns(r, picked)
	var fr []gateRun
	for _, c := range cands {
		if g.matches(&c) {
			fr = append(fr, c.gateRun)
		}
	}
	if len(fr) != 1 {
		t.Fatalf("expected 1 matched own run, got %d", len(fr))
	}
	// Append a WrapRead green run.
	exec := at + 2
	wrapPass := wrapped(gateRun{Seq: at + 1, ExecSeq: &exec, ToolUseID: "toolu_wrap", Outcome: store.ExecOK,
		Output: &store.GateOutput{Kind: outSummaryPass, Parser: "go"}})
	fr = append(fr, wrapPass)

	if g.ownGreen(fr) {
		t.Fatal("ownGreen returned true on wrapped green run")
	}
	s := stateOf(familyKey{runner: g.id}, g.kind, fr, writes, unnamed, "/repo", exec, nil)
	s = g.ownRed(s, fr, writes, unnamed, "/repo", exec, nil)
	if s.State != Red {
		t.Fatalf("ownRed state = %s, want Red (wrapper must not mask ownRed)", s.State)
	}
}

func TestFV21AB_LearnedScopeAndYield(t *testing.T) {
	useLangTools(t)
	root := t.TempDir()
	scopeIndex(t, root, graph.Header{})
	r := inPrompt(scopeRun(t, root, "edit pkgA/x.go", "go test -race ./pkgA"), "p1")
	ranIn(r, root, "")

	testUnit := func(rel string) string {
		if dir, ok := strings.CutSuffix(rel, "/x_test.go"); ok {
			return "r#unit:go:" + dir
		}
		return ""
	}
	// FV-2.1A: learned narrowed run must read ScopePartial & RecordGreen == false.
	in := StopInput{PromptID: "p1", Key: dgKey, ProjectKey: root, Root: root, UnitOf: testUnit}
	v := EvaluateStop(r, nil, nil, Point{Kind: PointStop, Seq: lastSeqOf(r), SessionID: "s1"}, stopNow, in)
	if v.Snap.RecordGreen || v.Summary.Row != RowScopedPass {
		t.Fatalf("learned narrowed run: RecordGreen=%v Row=%s, want false, %s", v.Snap.RecordGreen, v.Summary.Row, RowScopedPass)
	}
	_ = testUnit

	// FV-2.1B: nativeGreen refuses PartialScope, so delegate inferred gate does NOT yield.
	in.Inferred = &InferredGate{Argv: []string{"make", "test"}, From: "Makefile", Declared: true}
	v2 := EvaluateStop(r, nil, nil, Point{Kind: PointStop, Seq: lastSeqOf(r), SessionID: "s1"}, stopNow, in)
	for _, g := range v2.Snap.Gates {
		if g.Gate == InferredGateID && !g.Required {
			t.Fatal("make test yielded Required to partial-scope learned go test")
		}
	}
}

func TestFV21C_CISmokeWorkflowCaughtByDefaultGateArgv(t *testing.T) {
	useLangTools(t)
	root := t.TempDir()
	scopeIndex(t, root, graph.Header{})
	// Simulate CI workflow inferred gate that only had narrowed smoke check `go test ./pkgA`.
	r := inPrompt(scopeRun(t, root, "edit pkgA/x.go", "go test ./pkgA"), "p1")
	ranIn(r, root, "")
	in := StopInput{
		PromptID:   "p1",
		Key:        dgKey,
		ProjectKey: root,
		Root:       root,
		Inferred:   &InferredGate{Argv: []string{"go", "test", "./pkgA"}, From: ".github/workflows/00-smoke.yml", Declared: true},
	}
	v := EvaluateStop(r, nil, nil, Point{Kind: PointStop, Seq: lastSeqOf(r), SessionID: "s1"}, stopNow, in)
	if v.Snap.RecordGreen {
		t.Fatalf("narrowed CI smoke check earned RecordGreen=true on multi-unit blast cone")
	}
}

func TestFV282_SameForClearRejectsEnvMutation(t *testing.T) {
	s := StateVerdict{Changed: nil, Gone: 0, IgnoredChanged: []string{".env"}}
	if !s.Same() {
		t.Fatal("Same() unexpectedly rejected IgnoredChanged")
	}
	if s.SameForClear() {
		t.Fatal("SameForClear() accepted .env in IgnoredChanged")
	}
}

func TestP12_SevenConsumersVerifiedGreen(t *testing.T) {
	useLangTools(t)
	root := t.TempDir()
	scopeIndex(t, root, graph.Header{})
	v, g := scopeStop(t, root, nil, "edit pkgA/x.go", "go test -race ./pkgA")
	if !g.PartialScope() || g.VerifiedGreen() {
		t.Fatalf("expected PartialScope=true VerifiedGreen=false, got partial=%v verified=%v", g.PartialScope(), g.VerifiedGreen())
	}

	// 1. evidenceTri -> triNo
	if got := evidenceTri("unit", v.Snap.Gates); got != triNo {
		t.Errorf("evidenceTri = %v, want triNo", got)
	}
	// 2. gateAfterWrite -> ObligationOpen (turns ObligationUnmet atStop)
	if got := gateAfterWrite(v.Snap, g.Gate); got != ObligationOpen {
		t.Errorf("gateAfterWrite = %s, want %s", got, ObligationOpen)
	}
	// 3. obligations.evidenceBound -> ObligationUnmet
	obs := obligations(v.Snap, nil, nil)
	for _, o := range obs {
		if (o.Kind == GateAfterWrite || o.Kind == EvidenceBound) && o.State == ObligationMet {
			t.Errorf("obligation %s unexpectedly ObligationMet on PartialScope", o.Kind)
		}
	}
	// 4. claimsPassed catches Unknown
	if !claimsPassed([]byte("All checks pass."), dgKey, v.Snap.Gates, true) {
		t.Error("claimsPassed missed Unknown claim over PartialScope")
	}
	// 5. StopContinue scopedCause triggers ContinueUntested
	v.Scan = ClaimScan{Claims: []ClaimVerdict{{Gates: []SlotID{SlotID(g.Gate)}, Strict: true, Verdict: Verdict(Unknown)}}}
	cause := v.ContinueCause(true)
	if cause.Kind != ContinueUntested || !cause.Scoped {
		t.Errorf("ContinueCause = %+v, want Scoped ContinueUntested", cause)
	}
	// 6. FindingWithHeal renders Scoped template and keeps Record path-free
	f, err := cause.FindingWithHeal(v.Snap.Point.Seq, slot.SelfName, ContinueHeal{TestedUnits: 1, ImpactedUnits: 2, UntestedSample: "pkgB"})
	if err != nil {
		t.Fatalf("FindingWithHeal: %v", err)
	}
	if !strings.Contains(f.Message.Text(), "covered 1 of 2 impacted units ('pkgB' untested)") {
		t.Errorf("heal ContinueScoped text = %q", f.Message.Text())
	}
	if strings.Contains(f.Record.Text(), "pkgB") {
		t.Errorf("heal Record leaked path: %q", f.Record.Text())
	}
	// 7. AtBoundary renders BoundaryPartialBinding
	br := inPrompt(scopeRun(t, root, "edit pkgA/x.go", "go test -race ./pkgA"), "p1")
	findings := AtBoundary(br, nil, scopeSpec(), dgKey, root,
		Point{Kind: PointCommit, Seq: lastSeqOf(br), SessionID: "s1"}, stopNow, Boundary{Commit: true})
	if len(findings) != 1 || !strings.Contains(findings[0].Message.Text(), "covered 1 of 2 impacted units") {
		t.Errorf("AtBoundary findings = %+v", findings)
	}
}

func TestStrike_PipedFailureSubagentParityAndHeal(t *testing.T) {
	// Piped failure via GateOutput joins FailedLoop & ActiveStrike3 across [2,3] including subagent
	sub := "sub-1"
	pipedFailCall := func(seq int64, agent string) call {
		c := call{seq: seq, tool: "Bash", prog: "go", class: shape.VerbExecute, outcome: store.ExecOK,
			gateOutput: &store.GateOutput{Kind: outSummaryFail, Parser: gateout.ProgramFor("", "go test")}, agent: agent}
		return c
	}
	r := runOf(t,
		edit(1, "pkg/a.go"), pipedFailCall(2, ""),
		edit(3, "pkg/a.go"), pipedFailCall(4, ""),
		edit(5, "pkg/a.go"), pipedFailCall(6, sub),
	)
	for _, idx := range []int{1, 3, 5} {
		r.Declarations[idx].Shape.Digest, r.Executions[idx].ExecutedDigest = "d1d1", "d1d1"
	}
	f2 := FailedLoop(r, Point{Seq: *r.Executions[3].Seq, SessionID: "s1"}, r.Declarations[3].ToolUseID, "scripts/check.py")
	if len(f2) != 1 || f2[0].Kind != steer.KindFailedLoop {
		t.Fatalf("Strike 2 piped failure findings = %+v", f2)
	}
	f3 := FailedLoop(r, Point{Seq: lastSeqOf(r), SessionID: "s1", AgentID: &sub}, r.Declarations[5].ToolUseID, "scripts/check.py")
	if len(f3) != 1 || f3[0].Kind != steer.KindFailedAgain || !strings.Contains(f3[0].Message.Text(), "paused awaiting human review") {
		t.Fatalf("Strike 3 subagent piped failure findings = %+v", f3)
	}
	strikes := ActiveStrike3(r, nil, lastSeqOf(r))
	if len(strikes) != 1 || strikes[0].Strike != 3 {
		t.Fatalf("ActiveStrike3 = %+v, want 1 strike-3 chain", strikes)
	}

	// Partial allowlist discrepancy + EvaluateStrike at Strike 2
	tmp := t.TempDir()
	allow := filepath.Join(tmp, "api", "approved.txt")
	if err := os.MkdirAll(filepath.Dir(allow), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(allow, []byte("SymbolFoo\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	r.Declarations[0].Project, r.Declarations[1].Project = &tmp, &tmp
	r.Declarations[2].Project, r.Declarations[3].Project = &tmp, &tmp
	sp := &spec.Compiled{
		Sources: []spec.Source{{Trust: spec.Trusted}},
		Rules: []spec.DeclaredRule{{ID: "spec:compat", Rule: spec.Rule{
			ID: "compat", Kind: string(spec.FactRule), Paths: []string{"api/approved.txt"},
			Clause: "entries must match the exact output line",
		}}},
	}
	picked := pickExecutions(r)
	runs := bashRunsPicked(r, picked, *r.Executions[3].Seq)
	chain := failureChain(r, picked, runs, 1, func(*store.Declaration) bool { return false })
	s2 := EvaluateStrike(r, sp, chain, []slot.Path{"api/approved.txt"}, 1, Point{Seq: *r.Executions[3].Seq}, "scripts/check.py",
		"MISSING: SymbolFoo(int, string)\n")
	if len(s2) != 1 || !slices.Contains([]string{"failed-strike2-expected/v1", "failed-strike2-partial/v1"}, s2[0].Message.Template()) {
		t.Fatalf("EvaluateStrike strike 2 = %+v", s2)
	}
	if err := s2[0].Check(); err != nil {
		t.Fatalf("Strike 2 finding Check() error: %v", err)
	}
}
