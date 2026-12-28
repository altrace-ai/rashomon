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

// TestUnclaimedGaps_OnlyOfCallsAndReferences: a contract's users are of every
// language and an import is no use counted, so neither has such a gap.
func TestUnclaimedGaps_OnlyOfCallsAndReferences(t *testing.T) {
	h := graph.Header{Unclaimed: []graph.UnclaimedLang{{Ext: ".kt", Files: 1}}}
	for n, want := range map[need]int{
		{"java", graph.Calls}: 1, {"java", graph.MayCall}: 1, {"java", graph.References}: 1,
		{"java", graph.Imports}: 0, {"", graph.Consumes}: 0, {"", graph.Calls}: 0,
	} {
		if got := unclaimedGaps(h, n); len(got) != want {
			t.Errorf("unclaimedGaps(%+v) = %+v, want %d", n, got, want)
		}
	}
}
