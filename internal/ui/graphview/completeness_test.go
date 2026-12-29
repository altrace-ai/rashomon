package graphview

import (
	"bytes"
	"encoding/json"
	"fmt"
	"slices"
	"strings"
	"testing"

	"github.com/altrace-ai/rashomon/v2/internal/graph"
	"github.com/altrace-ai/rashomon/v2/internal/trace"
)

const wideRev = "0123456789012345678901234567890123456789"

// The summary of the code alone says what the index covers, by language and by
// contract, and carries what the index left out and what the disk showed.
func TestTheSummarySaysWhatTheIndexCovers(t *testing.T) {
	st, rev := orders(t)
	hdr := graph.Header{Refused: 2, RefusedFiles: []graph.Refusal{{Path: "api/big.py", Line: 7, Reason: "over the cap"}}, LeftOut: 1, LeftOutDirs: []graph.LeftDir{{Path: "docs/js", Why: "in no project"}}}
	seen := &Completeness{SourceFiles: 30, UnclaimedFiles: 4, UnclaimedExts: []ExtCount{{".zz", 4}}, ScanTruncated: true, Preflight: "a floor",
		Runtimes: []RuntimeInfo{{Name: "Rt", Floor: "3.8", Source: "pins", Disagree: []string{"a 1", "b 2", "c 3", "d 4"}}}, LangName: strings.ToUpper}
	in := Input{Name: "orders", Store: st, Rev: rev, Header: hdr, Completeness: seen}
	s := Build(in).Summary
	c := s.Completeness
	if want := []LangCount{{Lang: "PY", Units: 4, Files: 8}}; !slices.Equal(c.Langs, want) {
		t.Errorf("languages %+v, want %+v, the tests apart", c.Langs, want)
	}
	if len(s.Hubs) <= maxHotspots-1 || s.Hubs[0].Path != "store" || !slices.Equal(s.Hubs[:len(s.Hotspots)], s.Hotspots) {
		t.Errorf("hubs %+v, want the hotspots and on", s.Hubs)
	}
	var names []string
	for _, x := range c.Contracts {
		names = append(names, x.Kind+" "+x.Name+" "+strings.Join(x.In, ","))
	}
	if want := []string{"table orders store", "topic order.created events", "route GET /orders/{} api", "route POST /orders api"}; !slices.Equal(names, want) {
		t.Errorf("contracts %q, want %q, each kind in turn", names, want)
	}
	if c.CrossUnit != 0 || c.IndexedFiles == 0 {
		t.Errorf("%d contracts across units and %d files, want none and some", c.CrossUnit, c.IndexedFiles)
	}
	if c.Refused != 2 || !slices.Equal(c.RefusedSample, []RefusalNote{{"api/big.py", 7, "over the cap"}}) || c.LeftOut != 1 || !slices.Equal(c.LeftOutSample, []LeftDirNote{{"docs/js", "in no project"}}) {
		t.Errorf("refused %d %+v, left out %d %+v", c.Refused, c.RefusedSample, c.LeftOut, c.LeftOutSample)
	}
	if !c.ScanTruncated || c.SourceFiles != 30 || c.UnclaimedFiles != 4 || !slices.Equal(c.UnclaimedExts, []ExtCount{{".zz", 4}}) || c.Preflight != "a floor" {
		t.Errorf("what the disk showed is not carried: %+v", c)
	}
	if r := c.Runtimes; len(r) != 1 || r[0].Floor != "3.8" || len(r[0].Disagree) != maxDisagree || r[0].MoreDisagree != 1 {
		t.Errorf("runtimes %+v", r)
	}
	if len(seen.Runtimes[0].Disagree) != 4 {
		t.Error("what was seen on disk is changed, and a second page made from it would differ")
	}
	in.History = [][]trace.Step{ran("make check", false, false)}
	if v := Build(in); v.Summary != nil {
		t.Errorf("a view with sessions has the summary %+v", v.Summary)
	}
}

// A table two units use is one contract of both and leads; a route each of two
// units serves is two.
func TestWhatUnitsShareComesFirst(t *testing.T) {
	route, table := Contract{Kind: "route", Name: "GET /health", How: "serves"}, Contract{Kind: "table", Name: "z", How: "reads"}
	f := Facts{contracts: map[string][]Contract{"a": {route, table}, "b": {route, table, {Kind: "table", Name: "z", How: "writes"}}, "test/c": {table}},
		deps: Deps{Units: map[string]bool{"a": true, "b": true, "test/c": true}}}
	c := Complete(f, graph.Header{}, nil)
	if c.CrossUnit != 1 || len(c.Contracts) != 3 || c.Contracts[0].Name != "z" || !slices.Equal(c.Contracts[0].In, []string{"a", "b"}) || c.Contracts[1].Units != 1 {
		t.Errorf("%d across units, contracts %+v", c.CrossUnit, c.Contracts)
	}
}

// A migration is a use of its table, and a remote method, which is no route, is
// none of the kinds the page lists.
func TestContractOf_AMigrationAndARemoteMethod(t *testing.T) {
	made := graph.Edge{Src: "file:db/up.py", Pred: graph.Migrates, Dst: graph.TableID("orders")}
	if c, ok := contractOf(made); !ok || c != (Contract{Kind: "table", Name: "orders", How: "migrates"}) {
		t.Errorf("a migration is %+v, %v", c, ok)
	}
	for _, p := range []graph.Pred{graph.Exposes, graph.Consumes, graph.Migrates} {
		if c, ok := contractOf(graph.Edge{Src: "file:a.py", Pred: p, Dst: graph.ContractID("rpc", graph.UnknownScope, "acme.Billing/Charge")}); ok {
			t.Errorf("%s of a remote method is %+v, want none", p, c)
		}
	}
}

// wide is an index of n units that each call the first, and use a table of
// their own, with n files refused and n folders left out, every one named by
// word.
func wide(n int, word func(kind string, i int) string) Input {
	rev, st := graph.RevCommit(wideRev), graph.NewStore()
	unit := func(i int) string { return "svc/" + word("unit", i) }
	hdr := graph.Header{Refused: n, LeftOut: n}
	seen := &Completeness{SourceFiles: n, UnclaimedFiles: n, Preflight: word("note", 0)}
	edge := func(src graph.ID, p graph.Pred, dst graph.ID) {
		st.AssertEdge(graph.Edge{Src: src, Pred: p, Dst: dst, Tier: graph.Algorithmic, Conf: .9, Rev: rev})
	}
	for i := range n {
		id := graph.UnitID("l"+fmt.Sprint(i%50), unit(i))
		sym := graph.SymID("l"+fmt.Sprint(i%50), unit(i), "func", "f")
		st.AssertNode(graph.Node{ID: id, Kind: "unit", Tier: graph.Declared, Conf: 1, Rev: rev})
		st.AssertNode(graph.Node{ID: sym, Kind: "func", Tier: graph.Declared, Conf: 1, Rev: rev})
		for j := range min(i, 20) {
			edge(sym, graph.Calls, graph.SymID("l"+fmt.Sprint(j), unit(j), "func", "f"))
		}
		edge(sym, graph.Reads, graph.TableID(word("table", i)))
		edge(sym, graph.Exposes, graph.ContractID("http", graph.UnknownScope, "GET:/"+word("route", i)))
		hdr.RefusedFiles = append(hdr.RefusedFiles, graph.Refusal{Path: word("path", i), Line: i, Reason: word("reason", i)})
		hdr.LeftOutDirs = append(hdr.LeftOutDirs, graph.LeftDir{Path: word("dir", i), Why: word("why", i)})
		seen.UnclaimedExts = append(seen.UnclaimedExts, ExtCount{Ext: "." + word("ext", i), Files: 1})
		seen.Runtimes = append(seen.Runtimes, RuntimeInfo{Name: word("rt", i), Floor: "1", Source: word("source", i), Disagree: []string{word("pin", i)}})
	}
	return Input{Name: "wide", Store: st, Rev: rev, Header: hdr, Completeness: seen}
}

// However large the repository, each list keeps to its bound, says how much it
// leaves out, and the page grows by a few KiB.
func TestTheSummaryOfALargeRepositoryIsBounded(t *testing.T) {
	in := wide(500, func(kind string, i int) string { return fmt.Sprintf("%s%03d-%s", kind, i, strings.Repeat("x", 300)) })
	v := Build(in)
	c := v.Summary.Completeness
	for name, n := range map[string][3]int{
		"hubs": {len(v.Summary.Hubs), maxHubs}, "languages": {len(c.Langs), maxLangs, c.MoreLangs - (50 - maxLangs)},
		"contracts": {len(c.Contracts), maxShared, c.MoreContracts - (1000 - maxShared)}, "endings": {len(c.UnclaimedExts), maxUnclaimed, c.MoreExts - (500 - maxUnclaimed)},
		"refused": {len(c.RefusedSample), maxRefusedSample, c.Refused - 500}, "left out": {len(c.LeftOutSample), maxLeftOutSample, c.LeftOut - 500},
		"runtimes": {len(c.Runtimes), maxRuntimes},
	} {
		if n[0] != n[1] || n[2] != 0 {
			t.Errorf("%s: %d listed, want %d, and the count of the rest is off by %d", name, n[0], n[1], n[2])
		}
	}
	b, err := json.Marshal(c)
	if err != nil {
		t.Fatal(err)
	}
	if len(b) > 20<<10 {
		t.Errorf("the longest names there are add %d bytes to a page, want 20 KiB at most", len(b))
	}
	b, err = json.Marshal(Build(wide(500, func(kind string, i int) string { return fmt.Sprintf("%s/some/ordinary/%03d", kind, i) })).Summary)
	if err != nil {
		t.Fatal(err)
	}
	if len(b) > 9<<10 {
		t.Errorf("ordinary names add %d bytes to a page, want 9 KiB at most", len(b))
	}
}

// No word of a repository can end the page's data or open an element in it.
func TestNoWordOfTheRepositoryIsMarkup(t *testing.T) {
	bad := []string{`<script>alert(1)</script>`, `"><img src=x onerror=alert(1)>`, `</script>`}
	v := Build(wide(6, func(kind string, i int) string { return fmt.Sprint(bad[i%3], kind, i) }))
	html, err := Render(v)
	if err != nil {
		t.Fatal(err)
	}
	for _, s := range []string{"<script>alert", "<img src=x"} {
		if bytes.Contains(html, []byte(s)) {
			t.Errorf("the page holds %q", s)
		}
	}
	_, data, _ := strings.Cut(string(html), `id="data">`)
	data, _, _ = strings.Cut(data, "</script>") // the first there is: one in a word would cut the data short
	var got View
	if err := json.Unmarshal([]byte(data), &got); err != nil {
		t.Fatalf("the page's data does not read: %v", err)
	}
	c := got.Summary.Completeness
	if len(c.RefusedSample) != 6 || !strings.Contains(c.RefusedSample[0].Path, bad[0]) || !strings.Contains(c.LeftOutSample[2].Why, bad[2]) || len(c.Contracts) == 0 {
		t.Errorf("the words are not carried as they are: %+v", c)
	}
	for _, call := range []string{"innerHTML", "outerHTML", "insertAdjacentHTML", "document.write"} {
		if strings.Contains(page, call) {
			t.Errorf("the page builds markup from text with %s", call)
		}
	}
}
