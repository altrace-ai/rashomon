package lanes

import (
	"reflect"
	"slices"
	"testing"

	"github.com/altrace-ai/rashomon/internal/graph"
)

// TestLAN1j_Overlaps: each file two or more lanes wrote is said once, with
// each of their last writes of it in each work tree, latest first, and as one
// checkout's where any two of them wrote it in one. A lane is not set against
// itself.
func TestLAN1j_Overlaps(t *testing.T) {
	lane := func(session string, files ...File) Lane { return Lane{Session: session, Files: files} }
	f := func(path, worktree string, ms int64) File { return File{Path: path, Worktree: worktree, LastMS: ms} }
	o := func(path, where string, writes ...Touch) Overlap {
		return Overlap{Path: path, Where: where, Writes: writes}
	}
	for _, c := range []struct {
		name  string
		lanes []Lane
		want  []Overlap
	}{
		{"none written", []Lane{lane("a"), lane("b")}, []Overlap{}},
		{"one lane", []Lane{lane("a", f("x", "/r", 1))}, []Overlap{}},
		{"one lane in two work trees", []Lane{lane("a", f("x", "/w", 2), f("x", "/r", 1)), lane("b")}, []Overlap{}},
		{"different files", []Lane{lane("a", f("x", "/r", 1)), lane("b", f("y", "/r", 2))}, []Overlap{}},
		{"same checkout", []Lane{lane("a", f("x", "/r", 5)), lane("b", f("x", "/r", 2))},
			[]Overlap{o("x", SameCheckout, Touch{"a", "/r", 5}, Touch{"b", "/r", 2})}},
		{"another worktree, latest first", []Lane{lane("a", f("x", "/r", 2)), lane("b", f("x", "/w", 5))},
			[]Overlap{o("x", AnotherWorktree, Touch{"b", "/w", 5}, Touch{"a", "/r", 2})}},
		{"a lane in two work trees and another", []Lane{lane("a", f("x", "/w", 9), f("x", "/r", 5)),
			lane("b", f("x", "/r", 2))},
			[]Overlap{o("x", SameCheckout, Touch{"a", "/w", 9}, Touch{"a", "/r", 5}, Touch{"b", "/r", 2})}},
		{"three lanes, one entry a file, by path", []Lane{lane("a", f("y", "/r", 3), f("x", "/r", 1)),
			lane("b", f("x", "/w", 2)), lane("c", f("y", "/r", 4), f("x", "/r", 4))},
			[]Overlap{o("x", SameCheckout, Touch{"c", "/r", 4}, Touch{"b", "/w", 2}, Touch{"a", "/r", 1}),
				o("y", SameCheckout, Touch{"c", "/r", 4}, Touch{"a", "/r", 3})}},
		{"two of three share one", []Lane{lane("a", f("x", "/u", 1)), lane("b", f("x", "/v", 1)),
			lane("c", f("x", "/w", 1))},
			[]Overlap{o("x", AnotherWorktree, Touch{"a", "/u", 1}, Touch{"b", "/v", 1}, Touch{"c", "/w", 1})}},
	} {
		if got := Overlaps(c.lanes); !reflect.DeepEqual(got, c.want) {
			t.Errorf("%s: %+v, want %+v", c.name, got, c.want)
		}
	}
}

// TestLAN1k_Holes: a session's gaps are said only where there is another
// lane, the view's always.
func TestLAN1k_Holes(t *testing.T) {
	gappy := Lane{Session: "a", ScopeHidden: 2, Unnamed: 1, Incomplete: true}
	for _, c := range []struct {
		name string
		view View
		want []Hole
	}{
		{"whole", View{Lanes: []Lane{{}, {}}}, nil},
		{"one gappy lane", View{Lanes: []Lane{gappy}}, nil},
		{"two lanes", View{Lanes: []Lane{gappy, {Session: "b"}}}, []Hole{{"a", "paths not known at this record scope"},
			{"a", "1 call may have written files not listed"}, {"a", "some of its records are lost or unreadable"}}},
		{"the view", View{Paused: true, Missing: true, Unread: 1, Unplaced: 2}, []Hole{{"", "recording is paused"},
			{"", "records of the last 30 minutes are missing"}, {"", "1 recent session could not be read"},
			{"", "2 live sessions with no recorded directory"}}},
	} {
		if got := c.view.Holes(); !slices.Equal(got, c.want) {
			t.Errorf("%s: %q, want %q", c.name, got, c.want)
		}
	}
}

// lanIndex is a graph of the files a, b, c and d: a declares S, which b
// calls (and may call, and refers to nothing else), and exposes a route c
// consumes; d's call of S is inferred, and e refers to S.
func lanIndex() Index {
	rev := graph.RevCommit("C1")
	s := graph.NewStore()
	for _, p := range []string{"a", "b", "c", "d", "e", "f", "g"} {
		s.AssertNode(graph.Node{ID: graph.FileID(p), Kind: "file", Attrs: map[string]string{"digest": "dig-" + p}, Rev: rev})
	}
	sym := func(file, name string) graph.ID {
		id := graph.SymID("go", file, "func", name)
		s.AssertNode(graph.Node{ID: id, Kind: "sym", Rev: rev})
		s.AssertEdge(graph.Edge{Src: graph.FileID(file), Pred: graph.Declares, Dst: id, Rev: rev})
		return id
	}
	of, called, inferred, refers := sym("a", "S"), sym("b", "B"), sym("d", "D"), sym("e", "E")
	edge := func(src graph.ID, pred graph.Pred, dst graph.ID, tier graph.Tier) {
		s.AssertEdge(graph.Edge{Src: src, Pred: pred, Dst: dst, Tier: tier, Rev: rev})
	}
	edge(called, graph.Calls, of, graph.Proven)
	edge(inferred, graph.Calls, of, graph.Inferred)
	edge(refers, graph.References, of, graph.Proven)
	edge(graph.FileID("g"), graph.Imports, sym("a", "mod"), graph.Proven)
	route := graph.ContractID("http", "svc", "GET:/x")
	edge(of, graph.Exposes, route, graph.Declared)
	edge(graph.FileID("c"), graph.Consumes, route, graph.Declared)
	return Index{Graph: s, Header: graph.Header{Rev: graph.HeaderRev{Commit: "C1"}}}
}

// TestLAN1l_Between: at depth 1, either way, a file that imports, calls or
// refers to a symbol the other declares, or consumes a contract it provides, depends on
// it; an inferred edge and a file on its own side do not.
func TestLAN1l_Between(t *testing.T) {
	ix := lanIndex()
	for _, c := range []struct {
		name string
		a, b []string
		want []Dependency
	}{
		{"a caller", []string{"a"}, []string{"b"}, []Dependency{{"a", "b"}}},
		{"the other way round", []string{"b"}, []string{"a"}, []Dependency{{"a", "b"}}},
		{"a consumer of its route", []string{"a"}, []string{"c"}, []Dependency{{"a", "c"}}},
		{"a reference", []string{"a"}, []string{"e"}, []Dependency{{"a", "e"}}},
		{"an import", []string{"a"}, []string{"g"}, []Dependency{{"a", "g"}}},
		{"an inferred call", []string{"a"}, []string{"d"}, []Dependency{}},
		{"two users of one file", []string{"b"}, []string{"c"}, []Dependency{}},
		{"one set", []string{"a", "b"}, []string{"f"}, []Dependency{}},
		{"itself", []string{"a"}, []string{"a"}, []Dependency{}},
		{"sorted", []string{"a"}, []string{"e", "c", "b"}, []Dependency{{"a", "b"}, {"a", "c"}, {"a", "e"}}},
	} {
		if got := ix.Between(c.a, c.b); !slices.Equal(got, c.want) {
			t.Errorf("%s: %v, want %v", c.name, got, c.want)
		}
	}
}

// TestLAN1m_Unread: a file the index does not hold, one whose bytes moved or
// could not be read, and a language with no file read for calls each keep an
// empty answer from being one.
func TestLAN1m_Unread(t *testing.T) {
	u := lanIndex().Unread(map[string]string{"a": "dig-a", "b": "moved", "c": "", "new": "dig-new"})
	if !slices.Equal(u.Absent, []string{"new"}) || !slices.Equal(u.Changed, []string{"b", "c"}) {
		t.Errorf("absent %q changed %q", u.Absent, u.Changed)
	}
	if len(u.Gaps) == 0 {
		t.Error("an index whose reader states no calls has no gap")
	}
	if u := lanIndex().Unread(map[string]string{"f": "dig-f"}); len(u.Absent)+len(u.Changed)+len(u.Gaps) != 0 {
		t.Errorf("a file read as it is, declaring nothing: %+v", u)
	}
}

// TestLAN1y_FileSessions: each file's sessions, each once however many work trees
// it wrote it in, the one that wrote it last first.
func TestLAN1y_FileSessions(t *testing.T) {
	got := FileSessions([]Lane{
		{Session: "a", Files: []File{{"x", "/w", 9}, {"x", "/r", 1}, {"y", "/r", 1}}},
		{Session: "b", Files: []File{{"x", "/r", 5}, {"y", "/r", 2}}},
	})
	want := map[string][]string{"x": {"a", "b"}, "y": {"b", "a"}}
	if !reflect.DeepEqual(got, want) {
		t.Errorf("%v, want %v", got, want)
	}
}
