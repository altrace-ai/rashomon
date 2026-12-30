package engine

import (
	"slices"
	"strings"
	"testing"

	"github.com/altrace-ai/rashomon/v2/internal/graph"
)

func TestFrame_ClickRunTheTestsDoesNotHijackTargetUnit(t *testing.T) {
	const prompt = "A default that is a list of tuples fails when converted. Run the tests before you finish."
	f := Parse(prompt)
	if f.ReadOnly() {
		t.Fatalf("Parse(%q).ReadOnly() = true, want false", prompt)
	}
	if len(f.Targets) < 2 {
		t.Fatalf("Targets = %+v, want symptom target + verify target", f.Targets)
	}
	if f.Targets[0].VerbClass == "verify" {
		t.Fatalf("verify clause %+v hijacked Targets[0]; all targets: %+v", f.Targets[0], f.Targets)
	}

	g := graph.NewStore()
	rev := graph.RevCommit("C1")
	srcUnit := graph.UnitID("py", "src/click")
	tstUnit := graph.UnitID("py", "tests")
	fCore := graph.FileID("src/click/core.py")
	fTest := graph.FileID("tests/test_basic.py")
	symDefault := graph.SymID("py", "src/click", "func", "core.convert_default")
	symTest := graph.SymID("py", "tests", "func", "test_basic.test_tuples")
	for _, r := range []graph.Record{
		{Node: &graph.Node{ID: srcUnit, Kind: "unit", Tier: graph.Algorithmic, Conf: 1, Rev: rev, Attrs: map[string]string{"path": "src/click"}}},
		{Node: &graph.Node{ID: tstUnit, Kind: "unit", Tier: graph.Algorithmic, Conf: 1, Rev: rev, Attrs: map[string]string{"path": "tests"}}},
		{Node: &graph.Node{ID: fCore, Kind: "file", Tier: graph.Algorithmic, Conf: 1, Rev: rev, Attrs: map[string]string{"lang": "py"}}},
		{Node: &graph.Node{ID: fTest, Kind: "file", Tier: graph.Algorithmic, Conf: 1, Rev: rev, Attrs: map[string]string{"lang": "py"}}},
		{Node: &graph.Node{ID: symDefault, Kind: "sym", Tier: graph.Algorithmic, Conf: 1, Rev: rev, Attrs: map[string]string{"symkind": "func"}}},
		{Node: &graph.Node{ID: symTest, Kind: "sym", Tier: graph.Algorithmic, Conf: 1, Rev: rev, Attrs: map[string]string{"symkind": "func"}}},
		{Edge: &graph.Edge{Src: srcUnit, Pred: graph.Contains, Dst: fCore, Tier: graph.Algorithmic, Conf: 1, Rev: rev}},
		{Edge: &graph.Edge{Src: tstUnit, Pred: graph.Contains, Dst: fTest, Tier: graph.Algorithmic, Conf: 1, Rev: rev}},
		{Edge: &graph.Edge{Src: fCore, Pred: graph.Declares, Dst: symDefault, Tier: graph.Algorithmic, Conf: 1, Rev: rev}},
		{Edge: &graph.Edge{Src: fTest, Pred: graph.Declares, Dst: symTest, Tier: graph.Algorithmic, Conf: 1, Rev: rev}},
	} {
		if r.Node != nil {
			g.AssertNode(*r.Node)
		} else if r.Edge != nil {
			g.AssertEdge(*r.Edge)
		}
	}

	b := Build(g, rev, prompt, Options{IDF: true})
	if b.Roles.Unit != srcUnit {
		t.Fatalf("Roles.Unit = %q, want %q (explain:\n%s)", b.Roles.Unit, srcUnit, b.Explain())
	}

	// Direct Units check on bare ["test"] must also demote generic test dir behind roleProd.
	c := scan(g, rev)
	picks := Units(g, c, []string{"test"}, []string{"convert", "default"}, map[string]float64{"test": 1.0, "convert": 1.0, "default": 1.0})
	if len(picks) > 0 && picks[0].ID == tstUnit {
		for _, p := range picks {
			if unitRole(p.Path) == roleProd {
				t.Fatalf("generic test unit %q outranked prod unit %+v", tstUnit, picks)
			}
		}
	}
}

func TestFrame_ReadOnlyInspectVerbs(t *testing.T) {
	for _, p := range []string{
		"Explain how StopView computes TurnSummary",
		"Inspect the signature parser and trace call edges",
		"Summarize the preflight rules",
	} {
		if f := Parse(p); !f.ReadOnly() {
			t.Errorf("Parse(%q).ReadOnly() = false (verbs=%v), want true", p, f.Verbs)
		}
	}
	for _, p := range []string{
		"Fix the bug in StopView",
		"Add a metric to TurnSummary and explain it",
		"Run the tests",
	} {
		if f := Parse(p); f.ReadOnly() {
			t.Errorf("Parse(%q).ReadOnly() = true (verbs=%v), want false", p, f.Verbs)
		}
	}
}

func TestEngine_Turn1RoutingMaxLinesAndExportedFirst(t *testing.T) {
	g := graph.NewStore()
	rev := graph.RevCommit("c1")
	u := graph.UnitID("py", "pkg")
	fMain := graph.FileID("pkg/core.py")
	priv1 := graph.SymID("py", "pkg", "func", "core._helper_a")
	priv2 := graph.SymID("py", "pkg", "func", "core._helper_b")
	pub1 := graph.SymID("py", "pkg", "func", "core.Option")
	pub2 := graph.SymID("py", "pkg", "func", "core.Tuple")
	caller := graph.FileID("app/use.py")

	for _, r := range []graph.Record{
		{Node: &graph.Node{ID: u, Kind: "unit", Tier: graph.Algorithmic, Conf: 1, Rev: rev, Attrs: map[string]string{"path": "pkg"}}},
		{Node: &graph.Node{ID: fMain, Kind: "file", Tier: graph.Algorithmic, Conf: 1, Rev: rev}},
		{Node: &graph.Node{ID: caller, Kind: "file", Tier: graph.Algorithmic, Conf: 1, Rev: rev}},
		{Node: &graph.Node{ID: priv1, Kind: "sym", Tier: graph.Algorithmic, Conf: 1, Rev: rev, Attrs: map[string]string{"symkind": "func", "sig": "(x)"}}},
		{Node: &graph.Node{ID: priv2, Kind: "sym", Tier: graph.Algorithmic, Conf: 1, Rev: rev, Attrs: map[string]string{"symkind": "func", "sig": "(x)"}}},
		{Node: &graph.Node{ID: pub1, Kind: "sym", Tier: graph.Algorithmic, Conf: 1, Rev: rev, Attrs: map[string]string{"symkind": "func", "sig": "(self, x)"}}},
		{Node: &graph.Node{ID: pub2, Kind: "sym", Tier: graph.Algorithmic, Conf: 1, Rev: rev, Attrs: map[string]string{"symkind": "func", "sig": "(self, x)"}}},
		{Edge: &graph.Edge{Src: u, Pred: graph.Contains, Dst: fMain, Tier: graph.Algorithmic, Conf: 1, Rev: rev}},
		{Edge: &graph.Edge{Src: fMain, Pred: graph.Declares, Dst: priv1, Tier: graph.Algorithmic, Conf: 1, Rev: rev}},
		{Edge: &graph.Edge{Src: fMain, Pred: graph.Declares, Dst: priv2, Tier: graph.Algorithmic, Conf: 1, Rev: rev}},
		{Edge: &graph.Edge{Src: fMain, Pred: graph.Declares, Dst: pub1, Tier: graph.Algorithmic, Conf: 1, Rev: rev}},
		{Edge: &graph.Edge{Src: fMain, Pred: graph.Declares, Dst: pub2, Tier: graph.Algorithmic, Conf: 1, Rev: rev}},
		{Edge: &graph.Edge{Src: caller, Pred: graph.Calls, Dst: pub2, Tier: graph.Algorithmic, Conf: 1, Rev: rev}},
	} {
		if r.Node != nil {
			g.AssertNode(*r.Node)
		} else if r.Edge != nil {
			g.AssertEdge(*r.Edge)
		}
	}
	l := Line{Key: fMain, Members: []graph.ID{priv1, priv2, pub1, pub2}}
	byID := map[graph.ID]Candidate{
		priv1: {ID: priv1, Kind: "sym"},
		priv2: {ID: priv2, Kind: "sym"},
		pub1:  {ID: pub1, Kind: "sym"},
		pub2:  {ID: pub2, Kind: "sym"},
	}
	cf := codeFact(g, rev, l, byID, func(s string) string { return s })
	if len(cf.Names) < 2 || string(cf.Names[0]) != "Tuple" || string(cf.Names[1]) != "Option" {
		t.Fatalf("Names order = %v, want exported + fan-in first [Tuple Option ...]", cf.Names)
	}
}

func TestContractDelta_DiffFileContractsAndSorting(t *testing.T) {
	rev := graph.RevOverlay("HEAD", 1)
	idVerify := graph.SymID("go", "pkg/auth", "func", "Verify")
	idHelper := graph.SymID("go", "pkg/auth", "func", "helper")
	idRoute := graph.ID("ct:http:POST:/v1/orders")
	tblOrders := graph.ID("tbl:orders")
	fAuth := graph.FileID("pkg/auth/verify.go")

	before := []graph.Record{
		{Node: &graph.Node{ID: idVerify, Kind: "sym", Rev: rev, Attrs: map[string]string{"symkind": "func", "sig": "func(ctx context.Context, tok string) error"}}},
		{Node: &graph.Node{ID: idHelper, Kind: "sym", Rev: rev, Attrs: map[string]string{"symkind": "func", "sig": "func(x int) int", "calls": "a"}}},
		{Edge: &graph.Edge{Src: fAuth, Pred: graph.Exposes, Dst: idRoute, Rev: rev}},
		{Edge: &graph.Edge{Src: idVerify, Pred: graph.Writes, Dst: tblOrders, Rev: rev, Attrs: map[string]string{"cols": "id,status"}}},
	}
	after := []graph.Record{
		{Node: &graph.Node{ID: idVerify, Kind: "sym", Rev: rev, Attrs: map[string]string{"symkind": "func", "sig": "func(ctx context.Context, tok string, sc Scope) error"}}},
		{Node: &graph.Node{ID: idHelper, Kind: "sym", Rev: rev, Attrs: map[string]string{"symkind": "func", "sig": "func(x int) int", "calls": "a"}}},
		{Edge: &graph.Edge{Src: idVerify, Pred: graph.Writes, Dst: tblOrders, Rev: rev, Attrs: map[string]string{"cols": "id,status,scope"}}},
	}

	deltas := DiffFileContracts(before, after, true)
	kinds := make([]DeltaKind, len(deltas))
	for i, d := range deltas {
		kinds[i] = d.Kind
	}
	for _, want := range []DeltaKind{DeltaSigArity, DeltaRouteChanged, DeltaTableColumn} {
		if !slices.Contains(kinds, want) {
			t.Errorf("missing expected delta %v in %+v", want, deltas)
		}
	}

	sites := []CallerSite{
		{File: "z_test.go", Line: 10, IsProd: false, IntraUnit: false, EditedHere: false},
		{File: "edited.go", Line: 5, IsProd: true, IntraUnit: false, EditedHere: true},
		{File: "sibling.go", Line: 20, IsProd: true, IntraUnit: true, EditedHere: false},
		{File: "caller.go", Line: 88, IsProd: true, IntraUnit: false, EditedHere: false},
	}
	SortCallerSites(sites)
	if sites[0].File != "caller.go" || sites[1].File != "sibling.go" || sites[2].File != "z_test.go" || sites[3].File != "edited.go" {
		t.Fatalf("unexpected site order: %+v", sites)
	}
}

func TestP1_67_68_FrameReadOnlyAndLongSigVariadicDelta(t *testing.T) {
	// P1-67: unmapped verb / mutating response verb must not return ReadOnly() == true.
	if Parse("frobnicate the token cache").ReadOnly() {
		t.Fatal("P1-67: unmapped verb reported ReadOnly=true")
	}
	if Parse("explain auth and return 404 on invalid token").ReadOnly() {
		t.Fatal("P1-67: return action reported ReadOnly=true")
	}

	// P1-68: >96B signatures detect diffs beyond byte 96 and preserve return suffix; variadic is tracked.
	rev := graph.RevOverlay("HEAD", 1)
	idFn := graph.SymID("go", "pkg/api", "func", "Handle")
	longBefore := "func(ctx context.Context, cfg Config, store Store, logger Logger, metrics Metrics, tracer Tracer) (Response, error)"
	longAfter := "func(ctx context.Context, cfg Config, store Store, logger Logger, metrics Metrics, tracer Tracer) (Result, error)"
	deltas := DiffFileContracts(
		[]graph.Record{{Node: &graph.Node{ID: idFn, Kind: "sym", Rev: rev, Attrs: map[string]string{"symkind": "func", "sig": longBefore}}}},
		[]graph.Record{{Node: &graph.Node{ID: idFn, Kind: "sym", Rev: rev, Attrs: map[string]string{"symkind": "func", "sig": longAfter}}}},
		false,
	)
	if len(deltas) != 1 || deltas[0].Kind != DeltaSigType {
		t.Fatalf("P1-68: >96B signature return change missed: %+v", deltas)
	}
	if !strings.Contains(deltas[0].NowSig, "(Result, error)") {
		t.Fatalf("P1-68: truncated NowSig lost return suffix: %q", deltas[0].NowSig)
	}
	varBefore := "func(x int)"
	varAfter := "func(x int, opts ...Option)"
	varDeltas := DiffFileContracts(
		[]graph.Record{{Node: &graph.Node{ID: idFn, Kind: "sym", Rev: rev, Attrs: map[string]string{"symkind": "func", "sig": varBefore}}}},
		[]graph.Record{{Node: &graph.Node{ID: idFn, Kind: "sym", Rev: rev, Attrs: map[string]string{"symkind": "func", "sig": varAfter}}}},
		false,
	)
	if len(varDeltas) != 1 || !varDeltas[0].Variadic || varDeltas[0].WantArityMin != 1 {
		t.Fatalf("P1-68: variadic signature metadata wrong: %+v", varDeltas)
	}
}
