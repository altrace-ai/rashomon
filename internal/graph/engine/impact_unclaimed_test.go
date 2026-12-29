package engine

import (
	"reflect"
	"slices"
	"testing"

	"github.com/altrace-ai/rashomon/v2/internal/figure"
	"github.com/altrace-ai/rashomon/v2/internal/graph"
)

const unsafeRow = "sym:java:common/unsafe:method:UnsafeRow.createFromByteArray"

// rowGraph is a graph whose every file was read whole, of one method of the
// language of, with callers proven callers, under a header that counts
// unclaimed.
func rowGraph(t *testing.T, of string, callers int, unclaimed ...graph.UnclaimedLang) (*impactGraph, graph.ID) {
	t.Helper()
	b := newImpactGraph(t)
	b.h.Unclaimed = unclaimed
	add := func(path, kind, name string) graph.ID {
		b.file(path, "types")
		id := graph.SymID(of, "common/unsafe", kind, name)
		b.s.AssertNode(graph.Node{ID: id, Kind: "sym", Tier: graph.Algorithmic, Conf: 1, Rev: b.rev, Attrs: map[string]string{"symkind": kind}})
		b.edge(graph.FileID(path), graph.Declares, id, graph.Algorithmic)
		return id
	}
	id := add("common/unsafe/UnsafeRow.x", "method", "UnsafeRow.createFromByteArray")
	for _, c := range []string{"A.read", "B.read", "C.read"}[:callers] {
		b.edge(add("common/unsafe/"+c+".x", "method", c), graph.Calls, id, graph.Proven)
	}
	return b, id
}

// TestImpact_AnUnclaimedPeerMakesAZeroUnknown (PF-PL11): the method of one
// language is called only from files of another that builds with it and that
// no reader claims. No caller found is then unknown, never zero; what the
// method calls is in its own file, which was read, and is a zero.
func TestImpact_AnUnclaimedPeerMakesAZeroUnknown(t *testing.T) {
	b, id := rowGraph(t, "java", 0, graph.UnclaimedLang{Ext: ".scala", Files: 6825})
	if id != unsafeRow {
		t.Fatalf("the method is %s", id)
	}
	got := b.impact(unsafeRow)
	wantFigure(t, "FanIn", got.FanIn, figure.Figure{})
	wantFigure(t, "Reach", got.Reach, figure.Figure{})
	wantFigure(t, "FanOut", got.FanOut, exact(0, 0))
	if len(got.Gaps) != 1 {
		t.Fatalf("Gaps = %+v, want one", got.Gaps)
	}
	if g := got.Gaps[0]; g.Pred != graph.Calls || g.Why != Unclaimed || g.Files != 6825 || !slices.Equal(g.Named, []string{".scala"}) {
		t.Errorf("Gap = %+v, want the calls in the 6825 .scala files", g)
	}
}

// TestImpact_AnUnclaimedPeerMakesACountTheLeast: what was found stands, as
// the least it can be, and each peer extension is a gap of its own.
func TestImpact_AnUnclaimedPeerMakesACountTheLeast(t *testing.T) {
	b, id := rowGraph(t, "java", 2, graph.UnclaimedLang{Ext: ".scala", Files: 9}, graph.UnclaimedLang{Ext: ".lua", Files: 4}, graph.UnclaimedLang{Ext: ".kt", Files: 1})
	got := b.impact(string(id))
	wantFigure(t, "FanIn", got.FanIn, atLeast(2, 2))
	wantFigure(t, "Reach", got.Reach, atLeast(2, 2))
	var named []string
	for _, g := range got.Gaps {
		named = append(named, g.Named...)
	}
	slices.Sort(named)
	if !slices.Equal(named, []string{".kt", ".scala"}) {
		t.Errorf("Gaps = %+v, want .kt and .scala alone", got.Gaps)
	}
}

// TestImpact_AnUnclaimedStrangerChangesNothing: files of an extension that
// does not build with the symbol's language, and a header that counts none,
// leave each count as it was.
func TestImpact_AnUnclaimedStrangerChangesNothing(t *testing.T) {
	for name, c := range map[string]struct {
		of        string
		unclaimed []graph.UnclaimedLang
	}{
		"a stranger's":         {"go", []graph.UnclaimedLang{{Ext: ".lua", Files: 3}, {Ext: ".scala", Files: 2}}},
		"a peer's, of no file": {"java", []graph.UnclaimedLang{{Ext: ".scala"}}},
		"none":                 {"java", nil},
	} {
		for callers := range 3 {
			b, id := rowGraph(t, c.of, callers, c.unclaimed...)
			got := b.impact(string(id))
			wantFigure(t, name+": FanIn", got.FanIn, exact(callers, callers))
			wantFigure(t, name+": Reach", got.Reach, exact(callers, callers))
			if len(got.Gaps) != 0 {
				t.Errorf("%s: Gaps = %+v, want none", name, got.Gaps)
			}
		}
	}
}

// TestCallGaps_AnUnclaimedPeer: the files no reader claims that can call the
// method are a gap in its callers, so an empty list of them is no answer;
// with none, or a stranger's alone, there is no gap.
func TestCallGaps_AnUnclaimedPeer(t *testing.T) {
	scala := graph.UnclaimedLang{Ext: ".scala", Files: 6825}
	for name, c := range map[string]struct {
		unclaimed []graph.UnclaimedLang
		want      []Gap
	}{
		"a peer's":     {[]graph.UnclaimedLang{scala, {Ext: ".lua", Files: 3}}, []Gap{{Pred: graph.Calls, Why: Unclaimed, Files: 6825, Named: []string{".scala"}}}},
		"a stranger's": {[]graph.UnclaimedLang{{Ext: ".lua", Files: 3}}, nil},
		"none":         {nil, nil},
	} {
		b, id := rowGraph(t, "java", 0, c.unclaimed...)
		if got := CallGaps(b.s, b.h, b.rev, []graph.ID{id}, impactUses()); !reflect.DeepEqual(got, c.want) {
			t.Errorf("%s: CallGaps = %+v, want %+v", name, got, c.want)
		}
	}
}

// TestUnclaimedGaps_OfWhichNeeds: a call or a reference is missed in the peer
// extensions of its language alone, and a use of a contract or a table in
// every extension that has files. An import is no use counted, and a call is
// of one language, so neither has a gap in every language.
func TestUnclaimedGaps_OfWhichNeeds(t *testing.T) {
	h := graph.Header{Unclaimed: []graph.UnclaimedLang{{Ext: ".kt", Files: 1}, {Ext: ".lua", Files: 2}, {Ext: ".dart"}}}
	for n, want := range map[need]int{
		{"java", graph.Calls}: 1, {"java", graph.MayCall}: 1, {"java", graph.References}: 1, {"java", graph.Imports}: 0,
		{"", graph.Consumes}: 2, {"", graph.Subscribes}: 2, {"", graph.Reads}: 2, {"", graph.Writes}: 2,
		{"", graph.Exposes}: 2, {"", graph.Publishes}: 2, {"", graph.Migrates}: 2,
		{"", graph.Calls}: 0, {"", graph.Imports}: 0,
	} {
		if got := unclaimedGaps(h, n); len(got) != want {
			t.Errorf("unclaimedGaps(%+v) = %+v, want %d", n, got, want)
		}
		if got := unclaimedGaps(graph.Header{}, n); got != nil {
			t.Errorf("unclaimedGaps(%+v) with none unclaimed = %+v, want nil", n, got)
		}
	}
}

// TestImpact_ACutWirePassIsAGap: an index whose pass over statements, interface
// files or bridges stopped at a bound states no whole count of who uses a table
// or a contract, nor of who depends on what provides one; a function that
// provides none is counted as before. Break: read the header's left-out root as
// a directory no one can use a table from.
func TestImpact_ACutWirePassIsAGap(t *testing.T) {
	for _, c := range []struct {
		id             graph.ID
		name           string
		provides, uses graph.Pred
	}{
		{"contract:http:comp:core:GET:/items", "GET:/items", graph.Exposes, graph.Consumes},
		{"tbl:orders", "tbl:orders", graph.Writes, graph.Reads},
	} {
		b := newImpactGraph(t)
		b.h.LeftOut, b.h.LeftOutDirs = 2, []graph.LeftDir{{Path: ".", Why: graph.WireCut}, {Path: "env", Why: "an environment"}}
		provider := b.file("app/core/h.x", "types", "provider", "plain")
		user := b.file("app/core/c.x", "types", "user")
		b.node(c.id, "joint")

		none := b.impact(c.name)
		wantFigure(t, c.name+": FanIn with no user", none.FanIn, figure.Figure{})
		if want := []Gap{{Pred: c.uses, Why: Unread, Files: 1, Named: []string{"."}}}; !reflect.DeepEqual(none.Gaps, want) {
			t.Errorf("%s: Gaps = %+v, want %+v", c.name, none.Gaps, want)
		}

		b.edge(provider, c.provides, c.id, graph.Algorithmic)
		b.edge(user, c.uses, c.id, graph.Algorithmic)
		wantFigure(t, c.name+": FanIn", b.impact(c.name).FanIn, figure.Figure{Inclusive: 2, InclusiveKnown: true, Truncated: true})
		wantFigure(t, c.name+": FanIn of its provider", b.impact("provider").FanIn, atLeast(0, 1))
		plain := b.impact("plain")
		wantFigure(t, c.name+": FanIn of one that provides none", plain.FanIn, exact(0, 0))
		if len(plain.Gaps) != 0 {
			t.Errorf("%s: Gaps of one that provides none = %+v", c.name, plain.Gaps)
		}
	}
}

// TestImpact_AnUnclaimedFileCanUseAContractOrATable: with files no reader
// claims, of whatever language, no user found of a contract or a table is
// unknown, one found is the least there are, and so it is for the function
// behind it.
func TestImpact_AnUnclaimedFileCanUseAContractOrATable(t *testing.T) {
	unclaimed := []graph.UnclaimedLang{{Ext: ".swift", Files: 3}, {Ext: ".dart", Files: 2}}
	for _, c := range []struct {
		id             graph.ID
		name           string
		provides, uses graph.Pred
	}{
		{"contract:http:comp:core:GET:/items", "GET:/items", graph.Exposes, graph.Consumes},
		{"tbl:orders", "tbl:orders", graph.Writes, graph.Reads},
	} {
		b := newImpactGraph(t)
		b.h.Unclaimed = unclaimed
		provider := b.file("app/core/h.x", "types", "provider")
		user := b.file("app/core/c.x", "types", "user")
		b.node(c.id, "joint")

		none := b.impact(c.name)
		wantFigure(t, c.name+": FanIn with no user", none.FanIn, figure.Figure{})
		wantFigure(t, c.name+": Reach with no user", none.Reach, figure.Figure{})
		want := []Gap{
			{Pred: c.uses, Why: Unclaimed, Files: 2, Named: []string{".dart"}},
			{Pred: c.uses, Why: Unclaimed, Files: 3, Named: []string{".swift"}},
		}
		if !reflect.DeepEqual(none.Gaps, want) {
			t.Errorf("%s: Gaps = %+v, want %+v", c.name, none.Gaps, want)
		}

		b.edge(provider, c.provides, c.id, graph.Algorithmic)
		wantFigure(t, c.name+": FanIn of its provider with no user", b.impact("provider").FanIn, figure.Figure{ProvenKnown: true})
		b.edge(user, c.uses, c.id, graph.Algorithmic)
		wantFigure(t, c.name+": FanIn", b.impact(c.name).FanIn, figure.Figure{Inclusive: 2, InclusiveKnown: true, Truncated: true})
		wantFigure(t, c.name+": FanIn of its provider", b.impact("provider").FanIn, atLeast(0, 1))
	}
}
