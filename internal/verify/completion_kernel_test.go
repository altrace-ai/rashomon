package verify

import (
	"testing"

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
	t2 := evaluateCompletion(&Snapshot{Recording: Complete}, TurnCounts{Writes: 1}, declWrites,
		[]gateRun{{Seq: 2, ExecSeq: ptr(int64(2)), Outcome: store.ExecOK, Program: "actionlint", Kind: "lint"}}, nil, ScopeTicketState{}, ClaimScan{}, 0, 2, false)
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
