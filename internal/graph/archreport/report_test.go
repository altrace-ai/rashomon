package archreport

import (
	"encoding/json"
	"strings"
	"testing"

	"github.com/altrace-ai/rashomon/v2/internal/graph"
)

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
		Producers: map[string]string{"py": "pylite/17", "ts": "treesit/6"},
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
