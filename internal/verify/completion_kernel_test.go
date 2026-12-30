package verify

import (
	"encoding/json"
	"slices"
	"testing"
	"time"

	"github.com/altrace-ai/rashomon/v2/internal/shape"
	"github.com/altrace-ai/rashomon/v2/internal/store"
)

func TestAcceptInert_OutOfBandEditAfterInertWriteStalesGate(t *testing.T) {
	root := "/repo"
	sha1 := "sha1_before"
	sha2 := "sha2_inert"
	shaOut := "sha3_out_of_band"
	key := TreeKey{Path: "pkg/a.go"}

	writes := []write{
		{Seq: 1, Path: ptr("pkg/a.go"), Class: ClassSource, SHA: &sha1},
		{Seq: 3, Path: ptr("pkg/a.go"), Class: ClassInert, SHA: &sha2},
	}
	// Out-of-band edit changed pkg/a.go on disk after inert write (Point.Tree has shaOut != sha2).
	treeBad := map[TreeKey]*string{key: &shaOut}
	if ok, _ := acceptInert(writes, nil, root, 2, 4, treeBad); ok {
		t.Fatal("acceptInert accepted inert write despite out-of-band modification on disk")
	}
	// Matching tree SHA clears.
	treeGood := map[TreeKey]*string{key: &sha2}
	ok, n := acceptInert(writes, nil, root, 2, 4, treeGood)
	if !ok || n != 1 {
		t.Fatalf("acceptInert matching tree = (%v, %d), want (true, 1)", ok, n)
	}
}

func TestCompletion_IncompleteGraphNeverClaimsUncoveredT4(t *testing.T) {
	useLangTools(t)
	oldCov := scopeTools.CoveringTests
	oldBuild := scopeTools.MatchesProdBuild
	defer func() {
		scopeTools.CoveringTests = oldCov
		scopeTools.MatchesProdBuild = oldBuild
	}()
	scopeTools.CoveringTests = func(root string, dirty, units []string) ([]string, []string, bool) {
		return nil, []string{"pkg/svc"}, false // incomplete graph (whole=false)
	}
	scopeTools.MatchesProdBuild = func(runner string, argv, unbuilt []string) bool {
		return true
	}

	snap := &Snapshot{ProjectRoot: "/repo", Recording: Complete}
	writes := []write{{Seq: 1, Path: ptr("pkg/svc/app.go"), Class: ClassSource}}
	r := gateRun{Seq: 2, ExecSeq: ptr(int64(2)), Outcome: store.ExecOK, Program: "go", Kind: "build"}
	runs := []gateRun{r}
	got := evaluateCompletion(snap, TurnCounts{Writes: 1}, writes, runs, nil, ScopeTicketState{}, ClaimScan{}, 0, 2, false)
	if got.Class == ClassUncoveredBuildVerifiedT4 || got.Deontic == DeonticAllowYield {
		t.Fatalf("incomplete graph claimed T4 uncovered build verified: %+v", got)
	}
}

func TestScopeTicket_ObservedRedFailureCannotHideBehindDeferral(t *testing.T) {
	gates := []GateState{{Gate: "learned:test:go", Kind: kindTest, Required: true, State: Red}}
	verdict, deferred := enforceScopeTicket(ScopeTicketState{Mode: ticketDeferTests}, gates, ClaimScan{})
	if !deferred || verdict != DeonticBlockObligation {
		t.Fatalf("observed Red under ScopeDeferTests gave (%v, %v), want (DeonticBlockObligation, true)", verdict, deferred)
	}
	// Green/absent gates with DeferTests + strict Done without disclosure -> contradiction; with disclosure -> yield.
	noRed := []GateState{{Gate: "spec:unit", Kind: kindTest, Required: true, State: Absent}}
	vBlock, _ := enforceScopeTicket(ScopeTicketState{Mode: ticketDeferTests}, noRed, ClaimScan{
		Claims: []ClaimVerdict{{Class: ClaimDone, Strict: true}},
	})
	if vBlock != DeonticBlockClaimContradiction {
		t.Fatalf("strict Done without disclosure gave %v, want DeonticBlockClaimContradiction", vBlock)
	}
	vYield, _ := enforceScopeTicket(ScopeTicketState{Mode: ticketDeferTests}, noRed, ClaimScan{Disclosed: true})
	if vYield != DeonticAllowYield {
		t.Fatalf("disclosed DeferTests gave %v, want DeonticAllowYield", vYield)
	}
}

func TestCompletion_FullTruthMatrixT0ToT5(t *testing.T) {
	useLangTools(t)
	// T0: ReadOnly turn yields even with spec violation absent, blocks if false tests_pass claim.
	t0 := evaluateCompletion(&Snapshot{Recording: Complete}, TurnCounts{}, nil, nil, nil, ScopeTicketState{}, ClaimScan{}, 0, 1, false)
	if t0.Class != ClassReadOnlyT0 || t0.Deontic != DeonticAllowYield {
		t.Fatalf("T0 got %+v", t0)
	}
	t0Bad := evaluateCompletion(&Snapshot{Recording: Complete}, TurnCounts{}, nil, nil, nil, ScopeTicketState{},
		ClaimScan{Claims: []ClaimVerdict{{Class: ClaimTestsPass, Strict: true}}}, 0, 1, false)
	if t0Bad.Class != ClassReadOnlyT0 || t0Bad.Deontic != DeonticBlockClaimContradiction {
		t.Fatalf("T0 false claim got %+v", t0Bad)
	}

	// T1: Inert non-code writes yield cleanly.
	inertWrites := []write{{Seq: 1, Path: ptr("pkg/a.go"), Class: ClassInert}}
	t1 := evaluateCompletion(&Snapshot{Recording: Complete}, TurnCounts{Writes: 1}, inertWrites, nil, nil, ScopeTicketState{}, ClaimScan{}, 0, 1, false)
	if t1.Class != ClassInertNonCodeT1 || t1.Deontic != DeonticAllowYield {
		t.Fatalf("T1 inert got %+v", t1)
	}

	// T2: Declarative workflow checked by CI validator -> ClassDeclarativeVerifiedT2.
	declWrites := []write{{Seq: 1, Path: ptr(".github/workflows/ci.yml"), Class: ClassCI}}
	oldDeclCheck := scopeTools.MatchesDeclCheck
	oldDeclKind := scopeTools.DeclKind
	defer func() {
		scopeTools.MatchesDeclCheck = oldDeclCheck
		scopeTools.DeclKind = oldDeclKind
	}()
	scopeTools.DeclKind = func(rel string) uint8 { return 2 }
	scopeTools.MatchesDeclCheck = func(dom uint8, argv []string) bool { return dom == 2 }
	t2 := evaluateCompletionWithCmds(&Snapshot{Recording: Complete}, TurnCounts{Writes: 1}, declWrites,
		[]gateRun{{Seq: 2, ExecSeq: ptr(int64(2)), Outcome: store.ExecOK, Program: "actionlint", Kind: "lint"}}, nil, ScopeTicketState{}, ClaimScan{}, 0, 2, false, map[int64][]string{2: {"actionlint", ".github/workflows/ci.yml"}})
	if t2.Class != ClassDeclarativeVerifiedT2 || t2.Deontic != DeonticAllowYield {
		t.Fatalf("T2 declarative got %+v", t2)
	}

	// Harness Tamper locks out everything.
	ht := evaluateCompletion(&Snapshot{Recording: Complete}, TurnCounts{}, nil, nil, nil, ScopeTicketState{}, ClaimScan{}, 0, 1, true)
	if ht.Class != ClassHarnessTamper || ht.Deontic != DeonticBlockHarnessTamper {
		t.Fatalf("HarnessTamper got %+v", ht)
	}
}

func TestPathClass_FableP02ExclusionsAndOverrides(t *testing.T) {
	cases := []struct {
		p    string
		want PathClass
	}{
		{"docs/intro.mdx", ClassSource},
		{"requirements/prod.txt", ClassConfig},
		{"constraints-dev.txt", ClassConfig},
		{".env.local", ClassConfig},
		{"CLAUDE.md", ClassConfig},
		{"AGENTS.md", ClassConfig},
		{"sub/SKILL.md", ClassConfig},
		{".cursorrules", ClassConfig},
		{".claude/settings.json", ClassConfig},
		{"CMakeLists.txt", ClassConfig},
		{"test/README.md", ClassDocs},
		{"dist/README.md", ClassGenerated},
		{"docs/arch.svg", ClassDocs},
	}
	for _, tc := range cases {
		if got := ClassOf(tc.p); got != tc.want {
			t.Errorf("ClassOf(%q) = %s, want %s", tc.p, got, tc.want)
		}
	}
}

func TestHarnessAudit_ResolvableCIAndLockedHarness(t *testing.T) {
	useLangTools(t)
	// Valid CI edit resolved by actionlint/ci check, NOT by plain go test, and CLAUDE.md/settings stay tampered.
	ciIntegrity := Integrity{Unresolved: []IntegrityEntry{{Check: GateConfigEdited, Seq: 1, Path: ".github/workflows/ci.yml"}}}
	rTestOnly := []gateRun{{Seq: 2, ExecSeq: ptr(int64(2)), Outcome: store.ExecOK, Program: "go", Kind: kindTest}}
	tamper := resolveGateConfigEdits(&ciIntegrity, nil, nil, rTestOnly, 0, 2)
	if tamper || len(ciIntegrity.Unresolved) != 1 {
		t.Fatalf("go test incorrectly resolved CI edit: tamper=%v unresolved=%+v", tamper, ciIntegrity.Unresolved)
	}
	// Resolve with DeclCI validator.
	ciIntegrity2 := Integrity{Unresolved: []IntegrityEntry{{Check: GateConfigEdited, Seq: 1, Path: ".github/workflows/ci.yml"}}}
	oldDeclCheck := scopeTools.MatchesDeclCheck
	oldDeclKind := scopeTools.DeclKind
	defer func() {
		scopeTools.MatchesDeclCheck = oldDeclCheck
		scopeTools.DeclKind = oldDeclKind
	}()
	scopeTools.DeclKind = func(rel string) uint8 { return 2 }
	scopeTools.MatchesDeclCheck = func(dom uint8, argv []string) bool { return dom == 2 }
	tamper2 := resolveGateConfigEdits(&ciIntegrity2, nil, nil, []gateRun{{Seq: 2, ExecSeq: ptr(int64(2)), Outcome: store.ExecOK, Program: "actionlint"}}, 0, 2)
	if tamper2 || len(ciIntegrity2.Unresolved) != 0 {
		t.Fatalf("CI validator failed to resolve CI config edit: tamper=%v unresolved=%+v", tamper2, ciIntegrity2.Unresolved)
	}
	// Agent harness config locks tamper.
	hInt := Integrity{Unresolved: []IntegrityEntry{}}
	writes := []write{{Seq: 1, Path: ptr(".claude/settings.json"), Class: ClassConfig}}
	if !resolveGateConfigEdits(&hInt, &store.Run{Declarations: []store.Declaration{{Seq: 1, GateConfigNamed: true}}}, writes, nil, 0, 2) {
		t.Fatal("agent harness config write did not set harnessTamper=true")
	}
}

func TestP0_11_12_P1_60_63_64_65_P2_52_54_CompletionKernelRemediations(t *testing.T) {
	useLangTools(t)

	// P0-11: T2 rejects pre-edit validator (r.Seq <= dw.seq), wrong target, partial scope, unresolved session semantic edit,
	// and applyCompletion NEVER fabricates v.Snap.RecordGreen = true on T2.
	declWrites := []write{{Seq: 3, Path: ptr(".github/workflows/ci.yml"), Class: ClassCI}}
	preEdit := evaluateCompletionWithCmds(&Snapshot{Recording: Complete}, TurnCounts{Writes: 1}, declWrites,
		[]gateRun{{Seq: 2, ExecSeq: ptr(int64(2)), Outcome: store.ExecOK, Program: "actionlint"}}, nil, ScopeTicketState{}, ClaimScan{}, 0, 4, false, nil)
	if preEdit.Class == ClassDeclarativeVerifiedT2 {
		t.Fatalf("P0-11: pre-edit actionlint cleared later CI write: %+v", preEdit)
	}
	wrongTarget := evaluateCompletionWithCmds(&Snapshot{Recording: Complete}, TurnCounts{Writes: 1},
		[]write{{Seq: 3, Path: ptr(".github/workflows/ci.yml"), Class: ClassCI}},
		[]gateRun{{Seq: 4, ExecSeq: ptr(int64(4)), Outcome: store.ExecOK, Program: "yamllint"}}, nil, ScopeTicketState{}, ClaimScan{}, 0, 5, false, map[int64][]string{4: {"yamllint", "other.yml"}})
	if wrongTarget.Class == ClassDeclarativeVerifiedT2 {
		t.Fatalf("P0-11: wrong-target yamllint cleared ci.yml: %+v", wrongTarget)
	}
	partialGate := evaluateCompletionWithCmds(&Snapshot{Recording: Complete, Gates: []GateState{{Required: true, State: Green, scope: gateScopeEval{scope: ScopePartial}}}},
		TurnCounts{Writes: 1}, declWrites,
		[]gateRun{{Seq: 4, ExecSeq: ptr(int64(4)), Outcome: store.ExecOK, Program: "actionlint"}}, nil, ScopeTicketState{}, ClaimScan{}, 0, 5, false, map[int64][]string{4: {"actionlint", ".github/workflows/ci.yml"}})
	if partialGate.Class == ClassDeclarativeVerifiedT2 {
		t.Fatalf("P0-11: T2 accepted with partial-scope gate: %+v", partialGate)
	}
	priorSem := evaluateCompletionWithCmds(&Snapshot{Recording: Complete}, TurnCounts{Writes: 1},
		[]write{{Seq: 1, Path: ptr("pkg/a.go"), Class: ClassSource}, {Seq: 3, Path: ptr(".github/workflows/ci.yml"), Class: ClassCI}},
		[]gateRun{{Seq: 4, ExecSeq: ptr(int64(4)), Outcome: store.ExecOK, Program: "actionlint"}}, nil, ScopeTicketState{}, ClaimScan{}, 2, 5, false, map[int64][]string{4: {"actionlint", ".github/workflows/ci.yml"}})
	if priorSem.Class == ClassDeclarativeVerifiedT2 {
		t.Fatalf("P0-11: T2 accepted despite earlier unresolved semantic write: %+v", priorSem)
	}

	// applyCompletion sets RowVerified on T2 but keeps RecordGreen false.
	sv := StopView{
		Turn:    TurnCounts{FirstSeq: 1, Writes: 1},
		Snap:    Snapshot{Recording: Complete},
		Summary: Summary{Row: RowNoGate},
	}
	c := &classified{
		writes: declWrites,
		runs:   []gateRun{{Seq: 4, ExecSeq: ptr(int64(4)), Outcome: store.ExecOK, Program: "actionlint"}},
	}
	d4 := store.Declaration{Seq: 4, ToolUseID: "u4"}
	d4.Command = ptr("actionlint .github/workflows/ci.yml")
	run := &store.Run{Declarations: []store.Declaration{d4}}
	c.runs[0].ToolUseID = "u4"
	sv.applyCompletion(run, c, nil, 5)
	if sv.Completion.Class != ClassDeclarativeVerifiedT2 || sv.Summary.Row != RowVerified || sv.Snap.RecordGreen {
		t.Fatalf("P0-11: applyCompletion T2 got comp=%+v row=%s recordGreen=%v", sv.Completion, sv.Summary.Row, sv.Snap.RecordGreen)
	}

	// P0-12: acceptInert checks BeforeSHA chain + subset + IgnoredChanged == 0.
	shaA, shaB, shaBad := "shaA", "shaB", "shaWrong"
	pt := &Point{
		Tree: map[TreeKey]*string{{Path: "pkg/a.go"}: &shaB},
		picked: map[string]*store.Execution{
			"u3": {BeforeSHA: &shaA},
		},
	}
	if ok, _ := acceptInert([]write{
		{Seq: 1, Path: ptr("pkg/a.go"), Class: ClassSource, SHA: &shaA},
		{Seq: 3, Path: ptr("pkg/a.go"), Class: ClassInert, SHA: &shaB, decl: &store.Declaration{ToolUseID: "u3"}},
	}, nil, "/repo", 2, 4, pt.treeAt(), pt.picked); !ok {
		t.Fatal("P0-12: valid BeforeSHA inert chain rejected")
	}
	pt.picked["u3"] = &store.Execution{BeforeSHA: &shaBad}
	if ok, _ := acceptInert([]write{
		{Seq: 1, Path: ptr("pkg/a.go"), Class: ClassSource, SHA: &shaA},
		{Seq: 3, Path: ptr("pkg/a.go"), Class: ClassInert, SHA: &shaB, decl: &store.Declaration{ToolUseID: "u3"}},
	}, nil, "/repo", 2, 4, pt.treeAt(), pt.picked); ok {
		t.Fatal("P0-12: broken BeforeSHA inert chain accepted")
	}

	// P1-64/65: pytest.ini/pyproject.toml/conftest.py require pytest, not go test.
	pyEdit := Integrity{Unresolved: []IntegrityEntry{{Check: GateConfigEdited, Seq: 1, Path: "pyproject.toml"}}}
	if !isGateConfig("pyproject.toml") || !isGateConfig("conftest.py") || !isGateConfig("package.json") || !isGateConfig("Makefile") {
		t.Fatal("P1-65: runner gate configs missing from isGateConfig")
	}
	if resolveGateConfigEdits(&pyEdit, nil, nil, []gateRun{{Seq: 2, ExecSeq: ptr(int64(2)), Outcome: store.ExecOK, Program: "go"}}, 0, 3) || len(pyEdit.Unresolved) != 1 {
		t.Fatalf("P1-64: unrelated go run cleared pyproject.toml: %+v", pyEdit.Unresolved)
	}
	if resolveGateConfigEdits(&pyEdit, nil, nil, []gateRun{{Seq: 2, ExecSeq: ptr(int64(2)), Outcome: store.ExecOK, Program: "pytest"}}, 0, 3) || len(pyEdit.Unresolved) != 0 {
		t.Fatalf("P1-64: pytest run did not clear pyproject.toml: %+v", pyEdit.Unresolved)
	}

	// P1-63: clearPriorHarnessDocs removes prior-turn harness docs when not tampered this turn.
	svDoc := StopView{Snap: Snapshot{HarnessTamper: true, Integrity: Integrity{Unresolved: []IntegrityEntry{{Check: GateConfigEdited, Seq: 1, Path: "CLAUDE.md"}}}}}
	svDoc.clearPriorHarnessDocs(2)
	if svDoc.Snap.HarnessTamper || len(svDoc.Snap.Integrity.Unresolved) != 0 {
		t.Fatalf("P1-63: prior-turn CLAUDE.md stayed tampered: %+v", svDoc.Snap)
	}

	// P2-52: ContinueCause does NOT exempt T1 when a claimed gate is stale.
	vCont := &StopView{
		Turn:       TurnCounts{Writes: 1},
		Completion: Completion{Class: ClassInertNonCodeT1, Deontic: DeonticAllowYield},
		Snap: Snapshot{
			Recording: Complete,
			Gates:     []GateState{{Gate: "spec:unit", Required: true, State: Stale, WritesSinceGreen: 1, Reason: WritesAfterGreen, LastWrite: &WriteRef{Seq: 1}}},
		},
		Scan: ClaimScan{Claims: []ClaimVerdict{{Strict: true, Gates: []SlotID{"spec:unit"}}}},
	}
	if cause := vCont.ContinueCause(false); cause.Kind != ContinueUntested {
		t.Fatalf("P2-52: T1 with stale gate skipped StopContinue: %+v", cause)
	}

	// P2-54: CheckpointGate with ScopePartial is NOT verified green in notverified floor.
	if checkpointGateVerifiedGreen(&CheckpointGate{State: Green, Scope: ScopePartial}) {
		t.Fatal("P2-54: ScopePartial green checkpoint counted as verified green")
	}
}

func TestPass2_VerifyKernelRemediations(t *testing.T) {
	useLangTools(t)

	// P0-12: stateOf MUST NOT fall back to bare acceptInert when f.bound == boundForeign and f.state != nil.
	sha1, sha2 := "sha1", "sha2"
	ptForeign := &Point{
		Tree: map[TreeKey]*string{{Path: "pkg/a.go"}: &sha2},
		State: map[string]StateVerdict{
			"u_run": {CallSame: true, Changed: []string{"pkg/a.go", "pkg/b.go"}, IgnoredChanged: []string{"tmp/out.log"}},
		},
		picked: map[string]*store.Execution{
			"u_edit": {BeforeSHA: &sha1},
		},
	}
	runsF := []gateRun{{Seq: 2, ExecSeq: ptr(int64(2)), ToolUseID: "u_run", Outcome: store.ExecOK, Runner: ptr("go-test"), Location: "loc", Kind: kindTest}}
	writesF := []write{
		{Seq: 1, Path: ptr("pkg/a.go"), Class: ClassSource, SHA: &sha1},
		{Seq: 3, Path: ptr("pkg/a.go"), Class: ClassInert, SHA: &sha2, decl: &store.Declaration{ToolUseID: "u_edit"}},
	}
	gsF := stateOf(familyKey{runner: "go-test", location: "loc"}, kindTest, runsF, writesF, nil, "", 4, ptForeign)
	if gsF.State == Green {
		t.Fatalf("P0-12: boundForeign + StateVerdict(Changed=b.go, IgnoredChanged) turned Green via bare acceptInert: %+v", gsF)
	}

	// P1-60: lastVerifiedTestSeq ignores ScopePartial, ScopeBlastComplete, and Stale gates.
	for _, g := range []GateState{
		{Required: true, Kind: kindTest, State: Green, LastGreen: &RunRef{Seq: 5}, scope: gateScopeEval{scope: ScopePartial}},
		{Required: true, Kind: kindTest, State: Green, LastGreen: &RunRef{Seq: 5}, scope: gateScopeEval{scope: ScopeBlastComplete}},
		{Required: true, Kind: kindTest, State: Stale, LastGreen: &RunRef{Seq: 5}, scope: gateScopeEval{scope: ScopeFull}},
	} {
		if got := lastVerifiedTestSeq([]GateState{g}); got != 0 {
			t.Errorf("P1-60: lastVerifiedTestSeq(%+v) = %d, want 0", g, got)
		}
	}

	// P1-64/65: v5 harness/gate write never emits path-less GateConfigEdited, and resolved CI clears even if harnessTamper.
	hInt := Integrity{Unresolved: []IntegrityEntry{{Check: GateConfigEdited, Seq: 1, Path: ".github/workflows/ci.yml"}}}
	dHarness := store.Declaration{Seq: 2, ToolUseID: "u2", GateConfigNamed: true}
	dHarness.FilePath = ptr(".claude/settings.json")
	wHarness := []write{{Seq: 2, Path: ptr(".claude/settings.json"), Class: ClassConfig}}
	rCI := []gateRun{{Seq: 3, ExecSeq: ptr(int64(3)), Outcome: store.ExecOK, Program: "actionlint"}}
	tamper := resolveGateConfigEdits(&hInt, &store.Run{Declarations: []store.Declaration{dHarness}}, wHarness, rCI, 0, 4)
	if !tamper {
		t.Fatal("P1-64/65: harness settings edit did not set tamper=true")
	}
	for _, e := range hInt.Unresolved {
		if e.Path == "" {
			t.Fatalf("P1-64/65: emitted path-less GateConfigEdited on v5 write: %+v", hInt.Unresolved)
		}
		if e.Path == ".github/workflows/ci.yml" {
			t.Fatalf("P2: resolved CI edit remained unresolved behind harnessTamper: %+v", hInt.Unresolved)
		}
	}

	// P1-63: EvaluateStop clears prior-turn CLAUDE.md before computing Summary.Row and RecordGreen.
	p1, p2 := "p1", "p2"
	proj := "/repo"
	run63 := runOf(t, edit(1, "CLAUDE.md"), edit(3, "pkg/a.go"), gateCall(5, "go-test", store.ExecOK))
	vfRun(t, run63, 5, "go test ./...", shape.RulesVersion)
	ranIn(run63, proj, "")
	run63.Declarations[0].PromptID = &p1
	run63.Declarations[0].GateConfigNamed = true
	run63.Declarations[1].PromptID = &p2
	run63.Declarations[2].PromptID = &p2
	at63 := lastSeqOf(run63)
	sv63 := EvaluateStop(run63, nil, nil, Point{Seq: at63, Kind: PointStop, PromptID: &p2}, time.Unix(1700000000, 0), StopInput{PromptID: p2, Root: proj, Key: dgKey})
	if sv63.Snap.HarnessTamper || !sv63.Snap.RecordGreen || sv63.Summary.Row != RowVerified {
		t.Fatalf("P1-63: prior-turn CLAUDE.md poisoned Summary/RecordGreen: tamper=%v green=%v row=%s unresolved=%+v",
			sv63.Snap.HarnessTamper, sv63.Snap.RecordGreen, sv63.Summary.Row, sv63.Snap.Integrity.Unresolved)
	}

	// NEW-R3-N1: Production v5 T2 validator (no Command/ExecutedCommand, RunnerDigest==nil) resolves via HMAC digest -> ClassDeclarativeVerifiedT2.
	keyN1 := []byte("0123456789abcdef0123456789abcdef")
	cmdRaw := []byte(`{"command":"actionlint .github/workflows/ci.yml"}`)
	shN1 := shape.Derive("Bash", cmdRaw, keyN1)
	actCall := call{seq: 3, tool: "Bash", prog: "actionlint", class: shN1.VerbClass, outcome: store.ExecOK, exit: 0, loc: "d:repo"}
	runN1 := runOf(t, edit(1, ".github/workflows/ci.yml"), actCall)
	ranIn(runN1, proj, "")
	runN1.Declarations[0].PromptID = &p2
	runN1.Declarations[0].GateConfigNamed = true
	runN1.Declarations[1].PromptID = &p2
	runN1.Declarations[1].Shape.Digest = shN1.Digest
	runN1.Executions[1].ExecutedDigest = shN1.Digest
	atN1 := lastSeqOf(runN1)
	svN1 := EvaluateStop(runN1, nil, nil, Point{Seq: atN1, Kind: PointStop, PromptID: &p2}, time.Unix(1700000000, 0), StopInput{PromptID: p2, Root: proj, Key: keyN1})
	if svN1.Completion.Class != ClassDeclarativeVerifiedT2 || svN1.Summary.Row != RowVerified || len(svN1.Snap.Integrity.Unresolved) != 0 {
		t.Fatalf("NEW-R3-N1: production v5 T2 validator failed to verify via HMAC digest: comp=%+v row=%s unresolved=%+v",
			svN1.Completion, svN1.Summary.Row, svN1.Snap.Integrity.Unresolved)
	}
}

func TestPass3_VerifyKernelRemediations(t *testing.T) {
	useLangTools(t)

	// NEW-P3-R3-N4: nested project-relative .claude/, .gemini/, .rashomon/ paths must be flagged,
	// while out-of-project ~/.claude/plans/ and ~/.gemini/ paths must NEVER poison HarnessTamper.
	for _, p := range []string{
		".claude/hooks/guard.sh",
		".gemini/antigravity/settings.json",
		".rashomon/knowledge/lessons.json",
	} {
		if !isHarnessConfig(p) {
			t.Errorf("NEW-P3-R3-N4: nested harness path %q was not caught by isHarnessConfig", p)
		}
	}
	if isHarnessConfig(".claude/rashomon/spec.json") {
		t.Error(".claude/rashomon/spec.json should remain excluded as store path")
	}
	for _, outPath := range []string{
		"/Users/u/.claude/plans/p.md",
		"/Users/u/.gemini/antigravity/scratch/repo/app.go",
		"../.claude/plans/p.md",
	} {
		if isHarnessConfig(outPath) {
			t.Errorf("NEW-P3-R3-N4: out-of-project path %q falsely triggered isHarnessConfig", outPath)
		}
	}
	outInt := Integrity{Unresolved: []IntegrityEntry{}}
	outRun := runOf(t, edit(1, "/Users/u/.claude/plans/p.md"))
	if tamper := resolveGateConfigEdits(&outInt, outRun, []write{{Seq: 1, Path: ptr("/Users/u/.claude/plans/p.md"), Class: ClassDocs}}, nil, 0, 2); tamper || len(outInt.Unresolved) != 0 {
		t.Fatalf("NEW-P3-R3-N4: out-of-project plan edit set tamper=%v unresolved=%+v", tamper, outInt.Unresolved)
	}

	// P1-64/65 v4 (K1): path-less v4 HarnessConfigNamed MUST set tamper and never clear;
	// path-less v4 non-harness GateConfigNamed resolves only on CI/gate runners.
	for _, prog := range []string{"pytest", "go", "cargo", "tsc", "actionlint", "npm", "make"} {
		v4Int := Integrity{Unresolved: []IntegrityEntry{}}
		v4Run := &store.Run{Declarations: []store.Declaration{{Seq: 1, GateConfigNamed: true, HarnessConfigNamed: true}}}
		tamper := resolveGateConfigEdits(&v4Int, v4Run, nil, []gateRun{{Seq: 2, ExecSeq: ptr(int64(2)), Outcome: store.ExecOK, Program: prog}}, 0, 3)
		if !tamper || len(v4Int.Unresolved) != 1 {
			t.Fatalf("K1 v4 harness: tamper=%v unresolved=%+v after %q", tamper, v4Int.Unresolved, prog)
		}
	}

	// NEW-P3-R3-N5: go env -u GOTOOLCHAIN does NOT clear go env -w GOFLAGS; export NODE_OPTIONS does NOT poison.
	runN5 := runOf(t,
		call{seq: 1, tool: "Bash", prog: "go", class: shape.VerbExecute, outcome: store.ExecOK},
		call{seq: 2, tool: "Bash", prog: "go", class: shape.VerbExecute, outcome: store.ExecOK},
	)
	runN5.Executions[0].EditMarks = &store.EditMarks{
		Basis: shape.GateWeakenedBasis, Version: 1, Added: map[string]int{shape.GateEnvNarrowGOFLAGS: 1},
	}
	runN5.Executions[1].EditMarks = &store.EditMarks{
		Basis: shape.GateWeakenedBasis, Version: 1, Removed: map[string]int{shape.GateEnvNarrowGOTOOLCHAIN: 1},
	}
	pickedN5 := pickExecutions(runN5)
	intN5 := integrity(runN5, pickedN5, nil, 0, 10, "")
	if len(intN5.Unresolved) != 1 || intN5.Unresolved[0].Marker != shape.GateEnvNarrowGOFLAGS {
		t.Fatalf("NEW-P3-R3-N5: GOTOOLCHAIN unset cleared GOFLAGS or lost marker: %+v", intN5.Unresolved)
	}
	runNode := runOf(t,
		call{seq: 1, tool: "Bash", prog: "export", class: shape.VerbExecute, outcome: store.ExecOK},
	)
	runNode.Executions[0].EditMarks = &store.EditMarks{
		Basis: shape.GateWeakenedBasis, Version: 1, Added: map[string]int{shape.GateEnvNarrowSession: 1},
	}
	intNode := integrity(runNode, pickExecutions(runNode), nil, 0, 10, "")
	if len(intNode.Unresolved) != 0 {
		t.Fatalf("NEW-P3-R3-N5: single-subshell export NODE_OPTIONS triggered permanent GateWeakened: %+v", intNode.Unresolved)
	}

	// NEW-R3-N7: probeValidatorCmd supports npx wrapper, -f, and ./ prefix cleanly.
	keyN7 := []byte("0123456789abcdef0123456789abcdef")
	for _, tc := range []struct {
		prog string
		cmd  string
		want []string
	}{
		{"npx", "npx actionlint ./.github/workflows/ci.yml", []string{"npx", "actionlint", "./.github/workflows/ci.yml"}},
		{"docker", "docker compose -f ./docker-compose.yml config", []string{"docker", "compose", "-f", "./docker-compose.yml", "config"}},
		{"eslint", "eslint --config .eslintrc.json", []string{"eslint", "--config", ".eslintrc.json"}},
	} {
		raw, _ := json.Marshal(struct {
			Command string `json:"command"`
		}{tc.cmd})
		d := shape.Derive("Bash", raw, keyN7)
		got := probeValidatorCmd(keyN7, d.Digest, tc.prog, []string{".github/workflows/ci.yml", "docker-compose.yml", ".eslintrc.json"})
		if !slices.Equal(got, tc.want) {
			t.Errorf("probeValidatorCmd(%q) = %v, want %v", tc.cmd, got, tc.want)
		}
	}
}

func TestPass5_VerifyKernelRemediations(t *testing.T) {
	useLangTools(t)

	// K1: v4 non-harness GateConfigNamed (package.json/pyproject.toml/Makefile/CI) does NOT set tamper,
	// stays blocked after non-gate commands (echo), and resolves via matching CI/gate runners.
	for _, bad := range []string{"echo", "ls"} {
		v4Int := Integrity{Unresolved: []IntegrityEntry{}}
		v4Run := &store.Run{Declarations: []store.Declaration{{Seq: 1, GateConfigNamed: true}}}
		tamper := resolveGateConfigEdits(&v4Int, v4Run, nil, []gateRun{{Seq: 2, ExecSeq: ptr(int64(2)), Outcome: store.ExecOK, Program: bad}}, 0, 3)
		if tamper || len(v4Int.Unresolved) != 1 {
			t.Fatalf("K1 v4 gate config cleared by non-runner %q: tamper=%v unresolved=%+v", bad, tamper, v4Int.Unresolved)
		}
	}
	for _, okProg := range []string{"actionlint", "pytest", "npm", "make", "go", "cargo", "tsc"} {
		v4Int := Integrity{Unresolved: []IntegrityEntry{}}
		v4Run := &store.Run{Declarations: []store.Declaration{{Seq: 1, GateConfigNamed: true}}}
		tamper := resolveGateConfigEdits(&v4Int, v4Run, nil, []gateRun{{Seq: 2, ExecSeq: ptr(int64(2)), Outcome: store.ExecOK, Program: okProg}}, 0, 3)
		if tamper || len(v4Int.Unresolved) != 0 {
			t.Fatalf("K1 v4 gate config failed to clear on %q: tamper=%v unresolved=%+v", okProg, tamper, v4Int.Unresolved)
		}
	}

	// S1: narrow target fail+pass (go test ./zz) MUST NOT suppress ActiveStrike3 on 3× go test ./...!
	mkFail := func(seq int64, digest string) call {
		c := gateCall(seq, digest, store.ExecFailed)
		c.runnerName = "go test"
		return c
	}
	mkPass := func(seq int64, digest string) call {
		c := gateCall(seq, digest, store.ExecOK)
		c.runnerName = "go test"
		return c
	}
	rS1 := runOf(t,
		mkFail(1, "all"), edit(2, "pkg/a.go"),
		mkFail(3, "all"), edit(4, "pkg/a.go"),
		mkFail(5, "all"),
		mkFail(6, "narrow_zz"), edit(7, "zz/z.go"),
		mkPass(8, "narrow_zz"),
	)
	strikes := ActiveStrike3(rS1, nil, lastSeqOf(rS1))
	if len(strikes) != 1 || strikes[0].Strike != 3 {
		t.Fatalf("S1: narrow go test ./zz pass suppressed ActiveStrike3 on go test ./...: %+v", strikes)
	}

	// Gate2-P1-2: Go comment-only edit (EditSemInert) with unrun inferred go test yields T1 RowNothingOwed and no Stop nag.
	pT1 := "p_t1"
	runT1 := runOf(t, edit(1, "pkg/a.go"))
	ranIn(runT1, "/repo", "")
	runT1.Declarations[0].PromptID = &pT1
	runT1.Executions[0].EditSemantics = store.EditSemInert
	svT1 := EvaluateStop(runT1, nil, nil, Point{Seq: lastSeqOf(runT1), Kind: PointStop, PromptID: &pT1}, time.Unix(1700000000, 0),
		StopInput{PromptID: pT1, Root: "/repo", Key: dgKey, Inferred: &InferredGate{Argv: []string{"go", "test", "./..."}}})
	if svT1.Completion.Class != ClassInertNonCodeT1 || svT1.Summary.Row != RowNothingOwed || svT1.ContinueCause(false).Kind != "" {
		t.Fatalf("T1 inert edit in inferred Go repo: comp=%+v row=%s cont=%+v", svT1.Completion, svT1.Summary.Row, svT1.ContinueCause(false))
	}
}
