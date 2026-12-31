package archreport

import (
	"encoding/json"
	"path"
	"slices"
	"strings"
	"testing"

	"github.com/altrace-ai/rashomon/v2/internal/graph"
)

// curated is a graph written a symbol and an edge at a time.
type curated struct {
	s   *graph.Store
	rev graph.Rev
}

func newCurated() *curated { return &curated{graph.NewStore(), graph.RevCommit("c1")} }

// sym is a Scala symbol of the unit named for its file's directory, declared
// by that file.
func (c *curated) sym(file, kind, qual string) graph.ID {
	unit := path.Dir(file)
	id := graph.SymID("scala", unit, kind, qual)
	c.s.AssertNode(graph.Node{ID: graph.FileID(file), Kind: "file", Tier: graph.Algorithmic, Conf: 1, Rev: c.rev,
		Attrs: map[string]string{"lang": "scala"}})
	c.s.AssertNode(graph.Node{ID: id, Kind: "sym", Tier: graph.Algorithmic, Conf: 1, Rev: c.rev, Attrs: map[string]string{"symkind": kind}})
	c.edge(graph.FileID(file), graph.Declares, id)
	return id
}

func (c *curated) edge(src graph.ID, p graph.Pred, dst graph.ID) {
	c.tiered(src, p, dst, graph.Algorithmic)
}

func (c *curated) tiered(src graph.ID, p graph.Pred, dst graph.ID, tier graph.Tier) {
	c.s.AssertEdge(graph.Edge{Src: src, Pred: p, Dst: dst, Tier: tier, Conf: 1, Rev: c.rev})
}

func (c *curated) build(includeTests bool) Report {
	return Build(c.s, graph.Header{Repo: "example.com/x"}, c.rev, Options{IncludeTests: includeTests, MaxGodNodes: 100, MaxBridges: 100})
}

func god(rep Report, name string) (at int, g GodNode) {
	at = slices.IndexFunc(rep.GodNodes, func(g GodNode) bool { return g.Name == name })
	if at >= 0 {
		g = rep.GodNodes[at]
	}
	return at, g
}

func hasHub(rep Report, name string) bool {
	return slices.ContainsFunc(rep.DataHubs, func(h DataHub) bool { return h.Name == name })
}

// A helper only suites call is no production hub; the flag brings its callers
// back. The totals do not move. Break: count test callers in production scope.
func TestCuration_TestCallersAreNoHubEvidence(t *testing.T) {
	c := newCurated()
	temp := c.sym("core/src/main/util/Utils.scala", "method", "util.Utils.createTempDir")
	conf := c.sym("core/src/main/conf/SparkConf.scala", "method", "conf.SparkConf.get")
	for _, n := range []string{"A", "B", "C", "D"} {
		c.edge(c.sym("core/src/test/"+n+"/"+n+"Suite.scala", "method", n+"Suite.run"), graph.Calls, temp)
	}
	c.edge(c.sym("core/src/main/app/App.scala", "method", "app.App.start"), graph.Calls, conf)
	c.sym("examples/Pi.scala", "class", "Pi")

	prod, all := c.build(false), c.build(true)
	if at, _ := god(prod, "Utils.createTempDir"); at >= 0 {
		t.Errorf("createTempDir is a production hub: %+v", prod.GodNodes)
	}
	if at, _ := god(prod, "SparkConf.get"); at != 0 {
		t.Errorf("SparkConf.get at %d, want first: %+v", at, prod.GodNodes)
	}
	if at, g := god(all, "Utils.createTempDir"); at != 0 || g.FanIn != 4 {
		t.Errorf("with tests, createTempDir at %d with %+v, want first with 4", at, g)
	}
	if prod.ScopeMode != "production" || prod.ExcludedTestFiles != 4 || prod.ExcludedDocFiles != 1 {
		t.Errorf("scope = %s, %d test, %d doc", prod.ScopeMode, prod.ExcludedTestFiles, prod.ExcludedDocFiles)
	}
	if all.ScopeMode != "all" || all.ExcludedTestFiles != 0 || all.ExcludedDocFiles != 0 {
		t.Errorf("scope = %s, %d test, %d doc", all.ScopeMode, all.ExcludedTestFiles, all.ExcludedDocFiles)
	}
	if prod.TotalFiles != all.TotalFiles || prod.TotalSymbols != all.TotalSymbols || prod.TotalEdges != all.TotalEdges {
		t.Errorf("totals moved with the scope: %+v, %+v", prod, all)
	}
	const line = "production code (`4` test and `1` doc/example file(s) excluded from hubs & cycles; pass `--include-tests` to include all)"
	if md := FormatMarkdown(prod); !strings.Contains(md, line) {
		t.Errorf("no scope line:\n%s", md)
	}
	if md := FormatMarkdown(all); strings.Contains(md, "Ranking Scope") {
		t.Errorf("a scope line with every file in scope:\n%s", md)
	}
}

// A suite in a production directory is a test by what it extends, at any
// depth, and so are its methods, which no inheritance edge names.
func TestCuration_ATestSuperMakesItsSubtypesAndTheirMethodsTests(t *testing.T) {
	c := newCurated()
	target := c.sym("a/main/T.scala", "func", "T.helper")
	base := c.sym("b/main/Base.scala", "class", "Base")
	leaf := c.sym("b/main/Leaf.scala", "class", "Leaf")
	c.edge(base, graph.Inherits, graph.SymID("scala", "ext", "class", "x.SparkFunSuite"))
	c.edge(leaf, graph.Inherits, base)
	c.edge(c.sym("b/main/Leaf.scala", "method", "Leaf.check"), graph.Calls, target)
	if rep := c.build(false); len(rep.GodNodes) != 0 {
		t.Errorf("GodNodes = %+v, want none", rep.GodNodes)
	}
	if at, _ := god(c.build(true), "helper"); at < 0 {
		t.Error("with tests, helper is no hub")
	}
}

// Three types' apply are three symbols, named for their owners and ranked
// under a plain method with the same callers; unapply is not ranked.
func TestCuration_BoilerplateIsDemotedAndNamedForItsOwner(t *testing.T) {
	c := newCurated()
	caller := c.sym("app/App.scala", "func", "App.start")
	plain := c.sym("lib/Zed.scala", "method", "lib.Zed.resolve")
	c.edge(caller, graph.Calls, plain)
	for _, owner := range []string{"Row", "StructType", "Column"} {
		c.edge(caller, graph.Calls, c.sym("lib/"+owner+".scala", "method", "lib."+owner+".apply"))
	}
	c.edge(caller, graph.Calls, c.sym("lib/Row.scala", "method", "lib.Row.unapply"))

	rep := c.build(false)
	first, _ := god(rep, "Zed.resolve")
	if first != 0 {
		t.Errorf("Zed.resolve at %d, want first: %+v", first, rep.GodNodes)
	}
	for _, name := range []string{"Row.apply", "StructType.apply", "Column.apply"} {
		if at, g := god(rep, name); at <= first || g.FanIn != 1 {
			t.Errorf("%s at %d with %+v, want below the plain method with 1 caller", name, at, g)
		}
	}
	if at, _ := god(rep, "Row.unapply"); at >= 0 {
		t.Error("unapply is a hub")
	}
	for _, com := range rep.Communities {
		if slices.Contains(com.KeySymbols, "apply") || slices.Contains(com.KeySymbols, "Row.unapply") {
			t.Errorf("%s key symbols = %v", com.ID, com.KeySymbols)
		}
		// The caller joins the community it calls, and has the highest degree.
		if want := []string{"start", "Zed.resolve", "Column.apply", "Row.apply"}; com.ID == "lib" && !slices.Equal(com.KeySymbols, want) {
			t.Errorf("lib key symbols = %v, want %v", com.KeySymbols, want)
		}
	}
	if !slices.ContainsFunc(rep.Communities, func(c Community) bool { return c.ID == "lib" }) {
		t.Errorf("no community lib: %+v", rep.Communities)
	}
}

// A domain abstraction many types extend outranks a utility with as many
// callers, and a subtype that also names its base is one dependent, however
// many edges say so. A guessed edge counts for nothing.
func TestCuration_SubtypesPromoteDomainAbstractions(t *testing.T) {
	c := newCurated()
	plan := c.sym("sql/plan/SparkPlan.scala", "class", "plan.SparkPlan")
	util := c.sym("sql/util/Text.scala", "func", "util.Text.trim")
	for _, n := range []string{"A", "B", "C"} {
		sub := c.sym("sql/exec/"+n+".scala", "class", "exec."+n)
		c.edge(sub, graph.Inherits, plan)
		c.edge(sub, graph.Implements, plan)
		c.edge(sub, graph.References, plan)
		c.edge(sub, graph.Calls, util)
	}
	c.tiered(c.sym("sql/exec/G.scala", "class", "exec.G"), graph.MayCall, util, graph.Inferred)
	c.edge(c.sym("sql/exec/U.scala", "func", "exec.U.plan"), graph.References, plan)

	rep := c.build(false)
	if at, g := god(rep, "SparkPlan"); at != 0 || g.InheritFanIn != 3 || g.FanIn != 4 {
		t.Errorf("SparkPlan at %d with %+v, want first, 3 subtypes in a fan-in of 4", at, g)
	}
	if at, g := god(rep, "trim"); at <= 0 || g.FanIn != 3 || g.InheritFanIn != 0 {
		t.Errorf("trim at %d with %+v, want below, fan-in 3", at, g)
	}
}

// The score is integer: exact at a power of two, a straight line between, and
// never falling. A community counts for more than many callers of one.
func TestCuration_ScoreIsFixedPoint(t *testing.T) {
	for x, want := range map[int64]int64{1: 0, 2: 10000, 3: 15000, 4: 20000, 6: 25000, 1024: 100000} {
		if got := ilog2BP(x); got != want {
			t.Errorf("ilog2BP(%d) = %d, want %d", x, got, want)
		}
	}
	for x := int64(1); x < 5000; x++ {
		if ilog2BP(x+1) < ilog2BP(x) {
			t.Fatalf("ilog2BP falls at %d", x)
		}
	}
	spread := &hubStat{users: 2, comms: map[string]bool{"a": true, "b": true}}
	noisy := &hubStat{users: 20}
	if spread.scoreBP(oneBP) <= noisy.scoreBP(oneBP) {
		t.Errorf("two communities score %d, twenty callers of one %d", spread.scoreBP(oneBP), noisy.scoreBP(oneBP))
	}
	if got := spread.scoreBP(typeWeightBP); got != spread.scoreBP(oneBP)*5/4 {
		t.Errorf("a type's score = %d of %d, want five quarters", got, spread.scoreBP(oneBP))
	}
}

func TestCuration_ScratchTablesAreNoDataHubs(t *testing.T) {
	c := newCurated()
	reader := c.sym("app/Q.scala", "func", "Q.read")
	drop := []string{"t", "v", "t1", "tbl2", "df10", "test", "db.tmp", "foo"}
	keep := []string{"s3", "kv", "hr", "orders_ledger", "source", "sink", "temp", "sales.t1x"}
	for _, n := range slices.Concat(drop, keep) {
		c.edge(reader, graph.Reads, graph.TableID(n))
	}
	c.edge(c.sym("db/M.scala", "func", "M.up"), graph.Migrates, graph.TableID("t9"))
	c.edge(c.sym("app/src/test/S.scala", "func", "S.read"), graph.Reads, graph.TableID("fixture_rows"))
	topic := graph.ContractID("event", "?", "orders.created")
	c.edge(reader, graph.Publishes, topic)
	c.edge(c.sym("mail/L.scala", "func", "L.on"), graph.Subscribes, topic)

	rep := c.build(false)
	for _, n := range drop {
		if hasHub(rep, n) {
			t.Errorf("scratch table %s is a hub", n)
		}
	}
	for _, n := range append(keep, "t9") {
		if !hasHub(rep, n) {
			t.Errorf("table %s is no hub: %+v", n, rep.DataHubs)
		}
	}
	if hasHub(rep, "fixture_rows") || !hasHub(c.build(true), "fixture_rows") {
		t.Error("a table a test alone reads is a hub in production scope, or none with tests")
	}
	if h := rep.DataHubs[0]; h.Name != "orders.created" || h.Producers != 1 || h.Consumers != 1 {
		t.Errorf("top hub = %+v, want the event with one end on each side", h)
	}
	if h := rep.DataHubs[1]; h.Name != "t9" {
		t.Errorf("second hub = %+v, want the migrated table before the unmigrated", h)
	}
	if !slices.ContainsFunc(rep.Bridges, func(b Bridge) bool { return b.Via == "orders.created" && b.Kind == "event-contract" }) {
		t.Errorf("no event bridge: %+v", rep.Bridges)
	}
}

// A cycle only a test closes is not production's, and the report says it was
// left out in place of calling the repository acyclic.
func TestCuration_ACycleThroughATestIsHiddenAndSaid(t *testing.T) {
	c := newCurated()
	a := c.sym("alpha/x/A.scala", "func", "A.a")
	a2 := c.sym("alpha/x/A.scala", "func", "A.a2")
	b := c.sym("beta/x/B.scala", "func", "B.b")
	b2 := c.sym("beta/x/B.scala", "func", "B.b2")
	bt := c.sym("beta/x/B_test.scala", "func", "B.check")
	c.edge(b, graph.Calls, b2)
	c.edge(a2, graph.Calls, a)
	c.edge(a, graph.Calls, b)
	c.edge(bt, graph.Calls, a2)

	prod, all := c.build(false), c.build(true)
	if len(prod.Cycles) != 0 || prod.HiddenTestCycles != 1 {
		t.Errorf("production: %+v, %d hidden; want none, 1", prod.Cycles, prod.HiddenTestCycles)
	}
	if len(all.Cycles) != 1 || all.HiddenTestCycles != 0 {
		t.Errorf("all: %+v, %d hidden; want 1, none", all.Cycles, all.HiddenTestCycles)
	}
	md := FormatMarkdown(prod)
	if !strings.Contains(md, "`0` production community cycles detected (`1` test/example cycle(s) excluded).") || strings.Contains(md, "clean DAG") {
		t.Errorf("the hidden cycle is not said:\n%s", md)
	}
	if qs := synthesizeQuestions(Report{HiddenTestCycles: 1}); len(qs) != 1 || strings.Contains(qs[0], "baseline is acyclic") {
		t.Errorf("questions = %q", qs)
	}
}

// A production cycle does not hide that test code closes another.
func TestCuration_AHiddenCycleIsSaidBesideAProductionOne(t *testing.T) {
	c := newCurated()
	pair := func(x, y, back string) {
		a, a2 := c.sym(x+"/m/A.scala", "func", x+".a"), c.sym(x+"/m/A.scala", "func", x+".a2")
		b, b2 := c.sym(y+"/m/B.scala", "func", y+".b"), c.sym(y+"/m/"+back, "func", y+".b2")
		c.edge(a, graph.Calls, b)
		c.edge(b2, graph.Calls, a2)
	}
	pair("alpha", "beta", "B.scala")
	pair("gamma", "delta", "B_test.scala")
	rep := c.build(false)
	if len(rep.Cycles) != 1 || rep.HiddenTestCycles != 1 {
		t.Fatalf("cycles %+v, %d hidden; want 1 and 1", rep.Cycles, rep.HiddenTestCycles)
	}
	const line = "_Excluded 1 additional cycle(s) running through test or example code (`--include-tests` lists them)._"
	if md := FormatMarkdown(rep); !strings.Contains(md, line) {
		t.Errorf("the hidden cycle is not said:\n%s", md)
	}
}

// Examples that call one production symbol many times over do not draw it into
// their community, nor that community into production's cycles; and a test file
// stays in the community of its own symbols. Breaks: propagate a label over an
// edge out of scope; or over none a test has an end of.
func TestCuration_ExamplesDrawNoProductionSymbol(t *testing.T) {
	c := newCurated()
	session := c.sym("core/sql/Session.scala", "class", "sql.Session")
	builder := c.sym("core/sql/Session.scala", "method", "sql.Session.builder")
	run := c.sym("core/exec/Exec.scala", "func", "exec.run")
	c.edge(run, graph.Calls, builder)
	c.edge(session, graph.References, run)
	for _, n := range []string{"A", "B", "C", "D", "E", "F"} {
		ex := c.sym("examples/"+n+".scala", "func", n+".main")
		c.edge(ex, graph.Calls, builder)
		c.edge(ex, graph.Calls, session)
	}
	// Its unit is not the directory its file's label is read from.
	suite := graph.SymID("scala", "core", "class", "sql.SessionSuite")
	file := graph.FileID("core/src/test/SessionSuite.scala")
	c.s.AssertNode(graph.Node{ID: file, Kind: "file", Tier: graph.Algorithmic, Conf: 1, Rev: c.rev, Attrs: map[string]string{"lang": "scala"}})
	c.s.AssertNode(graph.Node{ID: suite, Kind: "sym", Tier: graph.Algorithmic, Conf: 1, Rev: c.rev, Attrs: map[string]string{"symkind": "class"}})
	c.edge(file, graph.Declares, suite)

	rep := c.build(false)
	if _, g := god(rep, "Session.builder"); g.Community != "core/sql" {
		t.Errorf("builder is in %q, want core/sql", g.Community)
	}
	for _, cy := range rep.Cycles {
		if slices.Contains(cy.Members, "examples") {
			t.Errorf("the examples are in a production cycle: %+v", cy)
		}
	}
	for _, com := range rep.Communities {
		if com.ID == "examples" && com.Symbols != 6 || com.ID == "core/src" {
			t.Errorf("community %+v; want the examples' own 6 symbols, and no test file by itself", com)
		}
	}
}

// The report says how many test symbols would be among its hubs, and none where
// they are.
func TestCuration_HiddenTestHubsAreSaid(t *testing.T) {
	c := newCurated()
	helper := c.sym("lib/src/test/Helper.scala", "func", "Helper.make")
	for _, n := range []string{"A", "B"} {
		c.edge(c.sym("lib/src/test/"+n+".scala", "func", n+".check"), graph.Calls, helper)
	}
	c.edge(c.sym("app/App.scala", "func", "App.start"), graph.Calls, c.sym("app/Conf.scala", "func", "Conf.load"))
	prod, all := c.build(false), c.build(true)
	if prod.HiddenTestHubs != 1 || all.HiddenTestHubs != 0 {
		t.Errorf("%d and, with tests, %d hidden hubs; want 1 and none", prod.HiddenTestHubs, all.HiddenTestHubs)
	}
	const said = "_Excluded 1 test or example symbol(s)"
	if md := FormatMarkdown(prod); !strings.Contains(md, said) {
		t.Errorf("the hidden hub is not said:\n%s", md)
	}
	if md := FormatMarkdown(all); strings.Contains(md, "_Excluded") {
		t.Errorf("a hidden hub is said with every file in scope:\n%s", md)
	}
}

func TestCuration_EntryPointsAreProductions(t *testing.T) {
	c := newCurated()
	main := c.sym("app/Main.scala", "method", "app.Main.main")
	c.sym("app/src/test/T.scala", "func", "T.run_all")
	apply := c.sym("app/F.scala", "method", "app.F.apply")
	for _, n := range []string{"x", "y", "z"} {
		dst := c.sym("lib/L.scala", "func", "L."+n)
		c.edge(main, graph.Calls, dst)
		c.edge(apply, graph.Calls, dst)
	}
	if got := c.build(false).EntryPoints; len(got) != 1 || got[0].Name != "Main.main" {
		t.Errorf("EntryPoints = %+v, want Main.main alone", got)
	}
	if got := c.build(true).EntryPoints; len(got) != 3 {
		t.Errorf("with tests, EntryPoints = %+v, want 3", got)
	}
}

// The table shows a class's methods once, and says how many it left out; hubs
// of one class alone are all shown.
func TestCuration_MarkdownShowsOneMethodPerClass(t *testing.T) {
	hub := func(id, name, kind string) GodNode { return GodNode{ID: id, Name: name, Kind: kind} }
	get, set := hub("sym:x:u:method:a.Conf.get", "Conf.get", "method"), hub("sym:x:u:method:a.Conf.set", "Conf.set", "method")
	md := FormatMarkdown(Report{GodNodes: []GodNode{get, set, hub("sym:x:u:func:a.verify", "verify", "func")}})
	if !strings.Contains(md, "`Conf.get`") || strings.Contains(md, "`Conf.set`") || !strings.Contains(md, "`verify`") ||
		!strings.Contains(md, "1 more method(s)") {
		t.Errorf("want Conf.get, verify and one left out:\n%s", md)
	}
	if md := FormatMarkdown(Report{GodNodes: []GodNode{get, set}}); !strings.Contains(md, "`Conf.set`") {
		t.Errorf("hubs of one class alone are cut:\n%s", md)
	}
}

// The place of a method left out of the table goes to the next hub, while the
// JSON holds the ranking's own first ones. Break: leave the places empty.
func TestCuration_TheTableIsFilledPastMethodsOfOneClass(t *testing.T) {
	c := newCurated()
	for i, n := range []string{"get", "set", "put"} { // the more callers, the higher
		for _, by := range []string{"A", "B", "C", "D"}[:4-i] {
			c.edge(c.sym("app/"+by+".scala", "func", by+".f"), graph.Calls, c.sym("app/Conf.scala", "method", "app.Conf."+n))
		}
	}
	for _, n := range []string{"load", "save"} {
		c.edge(c.sym("app/A.scala", "func", "A.f"), graph.Calls, c.sym("app/Io.scala", "func", "Io."+n))
	}
	rep := Build(c.s, graph.Header{}, c.rev, Options{MaxGodNodes: 3})
	if len(rep.GodNodes) != 3 || rep.GodNodes[0].Name != "Conf.get" {
		t.Fatalf("GodNodes = %+v, want 3 from Conf.get", rep.GodNodes)
	}
	rows, left := hubRows(rep)
	var names []string
	for _, g := range rows {
		names = append(names, g.Name)
	}
	if want := []string{"Conf.get", "load", "save"}; !slices.Equal(names, want) || left == 0 {
		t.Errorf("the table shows %v with %d left out; want %v", names, left, want)
	}
}

func TestCuration_TheReportIsTheSameEachRun(t *testing.T) {
	counts := func() map[bridgeKey]int {
		out := map[bridgeKey]int{}
		for _, kind := range []string{"calls", "references", "imports", "inherits", "may_call"} {
			out[bridgeKey{"a", "b", "direct", kind}] = 1
		}
		return out
	}
	want := rankBridges(nil, counts(), 3)
	for range 50 {
		if got := rankBridges(nil, counts(), 3); !slices.Equal(got, want) {
			t.Fatalf("bridges = %+v, then %+v", want, got)
		}
	}
}

func TestPolyglot_ArchReportCommunitiesGodNodesBridgesAndTarjanCycles(t *testing.T) {
	rev := graph.RevCommit("c1")
	s := graph.NewStore()

	// Two units forming a cycle (billing <-> orders) plus a shared core unit (core)
	// and a shared SQL table (tbl:orders_ledger) + HTTP contract.
	nodes := []graph.Node{
		{ID: "unit:py:core", Kind: "unit", Tier: graph.Declared, Conf: 1, Rev: rev},
		{ID: "unit:py:billing", Kind: "unit", Tier: graph.Declared, Conf: 1, Rev: rev},
		{ID: "unit:ts:orders", Kind: "unit", Tier: graph.Declared, Conf: 1, Rev: rev},
		{ID: "file:core/auth.py", Kind: "file", Tier: graph.Algorithmic, Conf: 1, Rev: rev, Attrs: map[string]string{"lang": "py"}},
		{ID: "file:billing/charge.py", Kind: "file", Tier: graph.Algorithmic, Conf: 1, Rev: rev, Attrs: map[string]string{"lang": "py"}},
		{ID: "file:orders/checkout.ts", Kind: "file", Tier: graph.Algorithmic, Conf: 1, Rev: rev, Attrs: map[string]string{"lang": "ts"}},
		{ID: "sym:py:core:func:core.auth.verify_token", Kind: "sym", Tier: graph.Algorithmic, Conf: 1, Rev: rev, Attrs: map[string]string{"name": "verify_token", "symkind": "func"}},
		{ID: "sym:py:billing:func:billing.charge.run_charge", Kind: "sym", Tier: graph.Algorithmic, Conf: 1, Rev: rev, Attrs: map[string]string{"name": "run_charge", "symkind": "func"}},
		{ID: "sym:ts:orders:func:orders.checkout.submitOrder", Kind: "sym", Tier: graph.Algorithmic, Conf: 1, Rev: rev, Attrs: map[string]string{"name": "submitOrder", "symkind": "func"}},
		{ID: "tbl:orders_ledger", Kind: "table", Tier: graph.Algorithmic, Conf: 1, Rev: rev},
		{ID: "contract:http:comp:orders:POST:/orders", Kind: "contract", Tier: graph.Algorithmic, Conf: 0.7, Rev: rev},
	}
	for _, n := range nodes {
		s.AssertNode(n)
	}
	edges := []graph.Edge{
		{Src: "file:core/auth.py", Pred: graph.Declares, Dst: "sym:py:core:func:core.auth.verify_token", Tier: graph.Algorithmic, Conf: 1, Rev: rev},
		{Src: "file:billing/charge.py", Pred: graph.Declares, Dst: "sym:py:billing:func:billing.charge.run_charge", Tier: graph.Algorithmic, Conf: 1, Rev: rev},
		{Src: "file:orders/checkout.ts", Pred: graph.Declares, Dst: "sym:ts:orders:func:orders.checkout.submitOrder", Tier: graph.Algorithmic, Conf: 1, Rev: rev},
		// Both billing and orders call core.verify_token -> God node across 2 communities!
		{Src: "sym:py:billing:func:billing.charge.run_charge", Pred: graph.Calls, Dst: "sym:py:core:func:core.auth.verify_token", Tier: graph.Algorithmic, Conf: 1, Rev: rev},
		{Src: "sym:ts:orders:func:orders.checkout.submitOrder", Pred: graph.Calls, Dst: "sym:py:core:func:core.auth.verify_token", Tier: graph.Algorithmic, Conf: 1, Rev: rev},
		// Mutual cycle between billing and orders
		{Src: "sym:py:billing:func:billing.charge.run_charge", Pred: graph.Calls, Dst: "sym:ts:orders:func:orders.checkout.submitOrder", Tier: graph.Algorithmic, Conf: 1, Rev: rev},
		{Src: "sym:ts:orders:func:orders.checkout.submitOrder", Pred: graph.Calls, Dst: "sym:py:billing:func:billing.charge.run_charge", Tier: graph.Algorithmic, Conf: 1, Rev: rev},
		// Dataflow wire via tbl:orders_ledger and HTTP route exposure
		{Src: "sym:ts:orders:func:orders.checkout.submitOrder", Pred: graph.Writes, Dst: "tbl:orders_ledger", Tier: graph.Algorithmic, Conf: 1, Rev: rev},
		{Src: "sym:py:billing:func:billing.charge.run_charge", Pred: graph.Reads, Dst: "tbl:orders_ledger", Tier: graph.Algorithmic, Conf: 1, Rev: rev},
		{Src: "sym:ts:orders:func:orders.checkout.submitOrder", Pred: graph.Exposes, Dst: "contract:http:comp:orders:POST:/orders", Tier: graph.Algorithmic, Conf: 0.7, Rev: rev},
	}
	for _, e := range edges {
		s.AssertEdge(e)
	}

	hdr := graph.Header{
		Repo:      "example.com/commerce",
		Rev:       graph.HeaderRev{Commit: "c1"},
		Producers: map[string]string{"py": "pylite/18", "ts": "treesit/7"},
	}
	rep := Build(s, hdr, rev, Options{
		SourceLabel:   "indexed commit c1",
		DirtyModified: 1,
	})

	if rep.TotalCommunities < 3 {
		t.Fatalf("TotalCommunities = %d, want >= 3 (core, billing, orders); got %+v", rep.TotalCommunities, rep.Communities)
	}
	if len(rep.GodNodes) == 0 || rep.GodNodes[0].Name != "verify_token" || rep.GodNodes[0].CallerCommunities != 2 {
		t.Errorf("top GodNode = %+v, want verify_token with CallerCommunities=2", rep.GodNodes)
	}
	if len(rep.Cycles) != 1 || len(rep.Cycles[0].Members) != 2 {
		t.Errorf("Cycles = %+v, want 1 2-way cycle [billing, orders]", rep.Cycles)
	}
	if len(rep.DataHubs) == 0 {
		t.Errorf("expected DataHubs for orders_ledger and POST:/orders, got empty")
	}

	md := FormatMarkdown(rep)
	for _, want := range []string{
		"# Repository Architecture Report",
		"```mermaid",
		"verify_token",
		"orders_ledger",
		"Circular Dependencies (Tarjan SCC)",
		"Live Working-Tree Overlay:",
	} {
		if !strings.Contains(md, want) {
			t.Errorf("Markdown missing %q:\n%s", want, md)
		}
	}

	rawJSON, err := MarshalJSON(rep)
	if err != nil {
		t.Fatalf("MarshalJSON failed: %v", err)
	}
	var roundTrip Report
	if err := json.Unmarshal(rawJSON, &roundTrip); err != nil || roundTrip.Repo != "example.com/commerce" {
		t.Errorf("JSON round-trip failed: err=%v rep=%+v", err, roundTrip)
	}
}

func TestArchReport_MethodQualificationConstructorAndDummyTableHygiene(t *testing.T) {
	rev := graph.RevCommit("c2")
	s := graph.NewStore()
	for _, n := range []graph.Node{
		{ID: "unit:scala:types", Kind: "unit", Tier: graph.Declared, Conf: 1, Rev: rev},
		{ID: "unit:scala:core", Kind: "unit", Tier: graph.Declared, Conf: 1, Rev: rev},
		{ID: "unit:py:client", Kind: "unit", Tier: graph.Declared, Conf: 1, Rev: rev},
		{ID: "file:types/StructType.scala", Kind: "file", Tier: graph.Algorithmic, Conf: 1, Rev: rev, Attrs: map[string]string{"lang": "scala"}},
		{ID: "file:core/Exec.scala", Kind: "file", Tier: graph.Algorithmic, Conf: 1, Rev: rev, Attrs: map[string]string{"lang": "scala"}},
		{ID: "file:client/df.py", Kind: "file", Tier: graph.Algorithmic, Conf: 1, Rev: rev, Attrs: map[string]string{"lang": "py"}},
		{ID: "sym:scala:types:method:types/StructType.StructType.apply", Kind: "sym", Tier: graph.Algorithmic, Conf: 1, Rev: rev, Attrs: map[string]string{"name": "apply", "symkind": "method"}},
		{ID: "sym:py:client:method:client.df.DataFrame.__init__", Kind: "sym", Tier: graph.Algorithmic, Conf: 1, Rev: rev, Attrs: map[string]string{"name": "__init__", "symkind": "method"}},
		{ID: "sym:scala:core:func:core/Exec.run", Kind: "sym", Tier: graph.Algorithmic, Conf: 1, Rev: rev, Attrs: map[string]string{"name": "run", "symkind": "func"}},
		{ID: "sym:py:client:func:client.df.query", Kind: "sym", Tier: graph.Algorithmic, Conf: 1, Rev: rev, Attrs: map[string]string{"name": "query", "symkind": "func"}},
		{ID: "tbl:t1", Kind: "table", Tier: graph.Algorithmic, Conf: 1, Rev: rev},
		{ID: "tbl:testData", Kind: "table", Tier: graph.Algorithmic, Conf: 1, Rev: rev},
		{ID: "tbl:account_balances", Kind: "table", Tier: graph.Algorithmic, Conf: 1, Rev: rev},
	} {
		s.AssertNode(n)
	}
	for _, e := range []graph.Edge{
		{Src: "file:types/StructType.scala", Pred: graph.Declares, Dst: "sym:scala:types:method:types/StructType.StructType.apply", Tier: graph.Algorithmic, Conf: 1, Rev: rev},
		{Src: "file:client/df.py", Pred: graph.Declares, Dst: "sym:py:client:method:client.df.DataFrame.__init__", Tier: graph.Algorithmic, Conf: 1, Rev: rev},
		{Src: "file:core/Exec.scala", Pred: graph.Declares, Dst: "sym:scala:core:func:core/Exec.run", Tier: graph.Algorithmic, Conf: 1, Rev: rev},
		{Src: "file:client/df.py", Pred: graph.Declares, Dst: "sym:py:client:func:client.df.query", Tier: graph.Algorithmic, Conf: 1, Rev: rev},
		{Src: "sym:scala:core:func:core/Exec.run", Pred: graph.Calls, Dst: "sym:scala:types:method:types/StructType.StructType.apply", Tier: graph.Algorithmic, Conf: 1, Rev: rev},
		{Src: "sym:py:client:func:client.df.query", Pred: graph.Calls, Dst: "sym:scala:types:method:types/StructType.StructType.apply", Tier: graph.Algorithmic, Conf: 1, Rev: rev},
		{Src: "sym:scala:core:func:core/Exec.run", Pred: graph.Calls, Dst: "sym:py:client:method:client.df.DataFrame.__init__", Tier: graph.Algorithmic, Conf: 1, Rev: rev},
		{Src: "sym:scala:core:func:core/Exec.run", Pred: graph.Writes, Dst: "tbl:t1", Tier: graph.Algorithmic, Conf: 1, Rev: rev},
		{Src: "sym:py:client:func:client.df.query", Pred: graph.Reads, Dst: "tbl:t1", Tier: graph.Algorithmic, Conf: 1, Rev: rev},
		{Src: "sym:scala:core:func:core/Exec.run", Pred: graph.Writes, Dst: "tbl:testData", Tier: graph.Algorithmic, Conf: 1, Rev: rev},
		{Src: "sym:py:client:func:client.df.query", Pred: graph.Reads, Dst: "tbl:testData", Tier: graph.Algorithmic, Conf: 1, Rev: rev},
		{Src: "sym:scala:core:func:core/Exec.run", Pred: graph.Writes, Dst: "tbl:account_balances", Tier: graph.Algorithmic, Conf: 1, Rev: rev},
		{Src: "sym:py:client:func:client.df.query", Pred: graph.Reads, Dst: "tbl:account_balances", Tier: graph.Algorithmic, Conf: 1, Rev: rev},
	} {
		s.AssertEdge(e)
	}
	rep := Build(s, graph.Header{Repo: "example.com/poly"}, rev, Options{})
	var sawQualifiedApply bool
	for _, g := range rep.GodNodes {
		if g.Name == "__init__" || g.Name == "apply" {
			t.Errorf("unqualified or boilerplate constructor leaked into GodNodes: %+v", g)
		}
		if g.Name == "StructType.apply" {
			sawQualifiedApply = true
		}
	}
	if !sawQualifiedApply {
		t.Errorf("expected StructType.apply in GodNodes, got %+v", rep.GodNodes)
	}
	for _, h := range rep.DataHubs {
		if h.Name == "t1" || h.Name == "testData" {
			t.Errorf("dummy/test SQL table leaked into DataHubs: %+v", h)
		}
	}
	if len(rep.DataHubs) != 1 || rep.DataHubs[0].Name != "account_balances" {
		t.Errorf("DataHubs = %+v, want [account_balances]", rep.DataHubs)
	}
}
