package graph

import (
	"reflect"
	"slices"
	"strings"
	"testing"
	"unsafe"
)

// TestHold_DeletesInPlace: Hold deletes the versions it is told to, in
// place. A node key left with no version leaves the store, one with a
// version left keeps it; an edge key left with no version leaves the store
// and its source's out list and its destination's in list, while the
// source's and destination's other keys stand. The source and destination
// are read before slices.DeleteFunc, which zeroes the elements it removes:
// read after it, they are "" and the lists keep a key the store no longer
// holds.
func TestHold_DeletesInPlace(t *testing.T) {
	c1, c2 := RevCommit("C1"), RevCommit("C2")
	s := NewStore()
	s.AssertNode(Node{ID: "les:a", Kind: "lesson", Rev: c1})
	s.AssertNode(Node{ID: "file:b", Kind: "file", Rev: c1})
	s.AssertNode(Node{ID: "file:b", Kind: "lesson", Rev: c2})
	held := Edge{Src: "les:a", Pred: AppliesTo, Dst: "file:b", Rev: c1}
	kept := Edge{Src: "les:a", Pred: Calls, Dst: "file:b", Rev: c1}
	s.AssertEdge(held)
	s.AssertEdge(kept)
	twice := Edge{Src: "file:b", Pred: AppliesTo, Dst: "file:c", Rev: c1}
	s.AssertEdge(twice)
	s.AssertEdge(Edge{Src: "file:b", Pred: AppliesTo, Dst: "file:c", Rev: c2})

	s.Hold(func(n Node) bool { return n.Kind == "lesson" },
		func(e Edge) bool { return e.Src == "les:a" && e.Pred == AppliesTo || e.Rev == c2 })

	if s.HasNode("les:a") {
		t.Error("les:a has no version left and is still in the store")
	}
	if vs := nodeVersions(s, "file:b"); len(vs) != 1 || vs[0].Kind != "file" {
		t.Errorf("file:b = %+v, want its one file version", vs)
	}
	if s.HasEdge(held.Src, held.Pred, held.Dst) {
		t.Error("the held edge's key is still in the store")
	}
	keptAt, keptOK := s.edgeSlot(kept.Src, kept.Pred, kept.Dst)
	twiceAt, twiceOK := s.edgeSlot(twice.Src, twice.Pred, twice.Dst)
	if !keptOK || !twiceOK {
		t.Fatalf("the kept edge is in the store: %v, the twice-written one: %v; want both", keptOK, twiceOK)
	}
	if out, in := chainSlots(s, s.linksOf("les:a").headOut, true), chainSlots(s, s.linksOf("file:b").headIn, false); !slices.Equal(out, []int32{keptAt}) || !slices.Equal(in, []int32{keptAt}) {
		t.Errorf("out of les:a = %v, in of file:b = %v, want the kept edge's slot %d alone in each", out, in, keptAt)
	}
	if vs := edgeVersions(s, twice); len(vs) != 1 || vs[0].Rev != c1 {
		t.Errorf("the twice-written edge = %+v, want its C1 version alone", vs)
	}
	if !slices.Contains(chainSlots(s, s.linksOf("file:b").headOut, true), twiceAt) || !slices.Contains(chainSlots(s, s.linksOf("file:c").headIn, false), twiceAt) {
		t.Error("an edge key with a version left lost its out or in entry")
	}
	if got := s.Out("les:a", c2, AppliesTo); len(got) != 0 {
		t.Errorf("Out(les:a, applies_to) = %+v after the hold, want none", got)
	}
	if got, want := s.CountRecords(c1), len(s.Nodes(c1))+len(s.Edges(c1)); got != want || got != 3 {
		t.Errorf("CountRecords = %d after the hold, Nodes and Edges hold %d; want 3 of each: file:b and the two edges left", got, want)
	}
}

func chainSlots(s *Store, head int32, outDir bool) []int32 {
	var out []int32
	for cur := head; cur != 0; {
		slot := cur - 1
		out = append(out, slot)
		if outDir {
			cur = s.edgeAt(slot).nextOut
		} else {
			cur = s.edgeAt(slot).nextIn
		}
	}
	return out
}

func liveEdgeKeys(s *Store) int {
	n := 0
	for slot := range s.edgeCount {
		if s.edgeAt(slot).meta >= 0 {
			n++
		}
	}
	return n
}

// nodeVersions is every version of id the store holds, in the order written.
func nodeVersions(s *Store, id ID) []Node {
	slot, ok := s.nodes[id]
	if !ok || s.nodeAt(slot).meta < 0 {
		return nil
	}
	out := []Node{s.unpackNode(*s.nodeAt(slot))}
	for _, v := range s.nodeMore[slot] {
		out = append(out, s.unpackNode(v))
	}
	return out
}

// edgeVersions is every version of e's key the store holds, in the order
// written.
func edgeVersions(s *Store, e Edge) []Edge {
	slot, ok := s.edgeSlot(e.Src, e.Pred, e.Dst)
	if !ok {
		return nil
	}
	out := []Edge{s.unpackEdge(s.edgeAt(slot))}
	for i := range s.edgeMore[slot] {
		out = append(out, s.unpackEdge(&s.edgeMore[slot][i]))
	}
	return out
}

// TestHold_TheFirstVersionDroppedLeavesTheNextInItsSlot: a key's first
// version lies in its slot and the ones after it beside it, so a hold of
// the first moves the next one up, the order of the rest kept, and a key
// whose every version goes leaves no list behind. The node's attributes go
// with each version. Break: leave the dropped first version in its slot,
// and file:b reads as the lesson again.
func TestHold_TheFirstVersionDroppedLeavesTheNextInItsSlot(t *testing.T) {
	c1 := RevCommit("C1")
	s := NewStore()
	for i, kind := range []string{"lesson", "file", "lesson", "sym"} {
		s.AssertNode(Node{ID: "file:b", Kind: kind, Rev: RevOverlay("C1", int64(i+1)), Attrs: map[string]string{"n": kind}})
	}
	s.AssertNode(Node{ID: "les:only", Kind: "lesson", Rev: c1})
	s.AssertNode(Node{ID: "les:only", Kind: "lesson", Rev: RevOverlay("C1", 1)})
	e := Edge{Src: "file:b", Pred: Calls, Dst: "file:c", Rev: c1}
	for i := range 3 {
		e.Rev = RevOverlay("C1", int64(i+1))
		s.AssertEdge(e)
	}
	s.Hold(func(n Node) bool { return n.Kind == "lesson" }, func(e Edge) bool { return e.Rev.Seq == 1 })

	var kinds []string
	for _, v := range nodeVersions(s, "file:b") {
		kinds = append(kinds, v.Kind+"="+v.Attrs["n"])
	}
	if !slices.Equal(kinds, []string{"file=file", "sym=sym"}) {
		t.Errorf("file:b's versions = %v, want its file and its sym version, each with its own attributes", kinds)
	}
	if s.HasNode("les:only") || len(s.nodeMore) != 1 {
		t.Errorf("les:only is in the store: %v, and %d ids hold a list of later versions; want it gone and file:b's alone", s.HasNode("les:only"), len(s.nodeMore))
	}
	if vs := edgeVersions(s, e); len(vs) != 2 || vs[0].Rev.Seq != 2 || vs[1].Rev.Seq != 3 {
		t.Errorf("the edge's versions = %+v, want those at seq 2 and 3 in that order", vs)
	}
	if n, ok := s.Node("file:b", RevOverlay("C1", 1)); ok {
		t.Errorf("file:b at seq 1 = %+v, want none: its one version there was held", n)
	}
	if n, ok := s.Node("file:b", RevOverlay("C1", 9)); !ok || n.Kind != "sym" {
		t.Errorf("file:b at seq 9 = %+v %v, want its sym version", n, ok)
	}
}

// TestHold_DropsNothingAllocatesNothing: a hold that matches no version
// writes nothing, so a repository whose index every reader trusts pays one
// pass beside its load and no allocation.
func TestHold_DropsNothingAllocatesNothing(t *testing.T) {
	c1 := RevCommit("C1")
	s := NewStore()
	for _, id := range []ID{"les:a", "file:b", "file:c"} {
		s.AssertNode(Node{ID: id, Kind: "file", Rev: c1})
	}
	s.AssertEdge(Edge{Src: "les:a", Pred: AppliesTo, Dst: "file:b", Rev: c1})
	s.AssertEdge(Edge{Src: "file:b", Pred: Calls, Dst: "file:c", Rev: c1})
	never := func(Node) bool { return false }
	neverEdge := func(Edge) bool { return false }
	if n := testing.AllocsPerRun(20, func() { s.Hold(never, neverEdge) }); n != 0 {
		t.Errorf("Hold that drops nothing allocated %v times per run, want 0", n)
	}
	if len(s.nodes) != 3 || liveEdgeKeys(s) != 2 {
		t.Errorf("store = %d nodes, %d edges after a hold that drops nothing, want 3 and 2", len(s.nodes), liveEdgeKeys(s))
	}
}

// TestStore_ARecordIsReadBackAsWritten: the store keeps a node's metadata
// once for all that share it and its attributes as pairs, and a node read
// back is the node written all the same: its Attrs equal, nil where it had
// none, its evidence the list written, and its map its own, so a reader that
// writes it changes no other reader's. An edge names its ends by the strings
// the store already holds them under. Break: share one Attrs map between two
// reads, and the second read sees the first one's write.
func TestStore_ARecordIsReadBackAsWritten(t *testing.T) {
	rev := RevCommit("C1")
	prov := Prov{Extractor: "x", Version: "1", Evidence: []string{"a", "b"}}
	want := []Node{
		{ID: "sym:a", Kind: "sym", Attrs: map[string]string{"name": "a", "line": "3"}, Tier: Algorithmic, Conf: 1, Status: Asserted, Rev: rev, Prov: prov},
		{ID: "sym:b", Kind: "sym", Tier: Algorithmic, Conf: 1, Status: Asserted, Rev: rev, Prov: prov},
		{ID: "sym:c", Kind: "sym", Attrs: map[string]string{"name": "c"}, Tier: Inferred, Conf: 0.5, Status: Unresolved, Rev: rev,
			Prov: Prov{Extractor: "x", Version: "1", Evidence: []string{"a"}}},
		{ID: "sym:d", Kind: "sym", Tier: Algorithmic, Conf: 1, Status: Asserted, Rev: rev, Prov: Prov{Extractor: "x", Version: "1", Evidence: []string{}}},
		{ID: "sym:e", Kind: "sym", Tier: Algorithmic, Conf: 1, Status: Asserted, Rev: rev, Prov: Prov{Extractor: "x", Version: "1"}},
	}
	s := NewStore()
	for _, n := range want {
		s.AssertNode(n)
	}
	if got := s.Nodes(rev); !reflect.DeepEqual(got, want) {
		t.Errorf("Nodes = %+v\nwant    %+v", got, want)
	}
	if len(s.nodeMetas) != 4 {
		t.Errorf("%d distinct metadata kept for 5 nodes; want 4: sym:a and sym:b share theirs, and each list of evidence is its own", len(s.nodeMetas))
	}
	n, _ := s.Node("sym:a", rev)
	n.Attrs["name"] = "changed"
	if again, _ := s.Node("sym:a", rev); again.Attrs["name"] != "a" {
		t.Errorf("sym:a's name reads %q after another reader wrote its own map; want a", again.Attrs["name"])
	}

	held, _ := s.Node("sym:a", rev)
	copied := ID(strings.Join([]string{"sym", "a"}, ":"))
	written := Edge{Src: copied, Pred: Calls, Dst: ID(strings.Join([]string{"sym", "z"}, ":")), Attrs: map[string]string{"via": "pointer"}, Tier: Proven, Conf: 1, Rev: rev, Prov: prov}
	s.AssertEdge(written)
	s.AssertEdge(Edge{Src: "sym:b", Pred: Calls, Dst: ID(strings.Join([]string{"sym", "z"}, ":")), Rev: rev})
	e, ok := s.Edge("sym:a", Calls, "sym:z", rev)
	written.Status, written.Certain = Asserted, true
	if !ok || !reflect.DeepEqual(e, written) {
		t.Errorf("the edge read back = %+v %v\nwant               %+v", e, ok, written)
	}
	if unsafe.StringData(string(e.Src)) != unsafe.StringData(string(held.ID)) {
		t.Error("the edge holds a copy of its source's id, not the string its node is held under")
	}
	if other, _ := s.Edge("sym:b", Calls, "sym:z", rev); unsafe.StringData(string(other.Dst)) != unsafe.StringData(string(e.Dst)) {
		t.Error("two edges to one id with no node each hold a copy of it")
	}
}

// TestStore_CountsAndFindsWithNoAllocation: CountRecords is the lengths of
// Nodes and Edges at each revision, counted with nothing allocated, and
// HasNode, HasEdge and Edge find a key with nothing allocated: no key string
// is made to look an edge up. A key is held where any version of it is, a
// retraction too, and an id only an edge names is no node. Break: look an
// edge up by Edge.Key, and each lookup allocates its string.
func TestStore_CountsAndFindsWithNoAllocation(t *testing.T) {
	s, revs := readerFixture()
	for _, at := range revs {
		if got, want := s.CountRecords(at), len(s.Nodes(at))+len(s.Edges(at)); got != want {
			t.Errorf("CountRecords(%s) = %d, Nodes and Edges hold %d", at, got, want)
		}
	}
	if !s.HasNode("file:c.go") || s.HasNode("les:gone") {
		t.Errorf("HasNode: file:c.go, retracted, %v; les:gone, an edge's end alone, %v; want true and false", s.HasNode("file:c.go"), s.HasNode("les:gone"))
	}
	if !s.HasEdge("file:a.go", Imports, "file:c.go") || s.HasEdge("file:a.go", Imports, "file:b.go") {
		t.Error("HasEdge: want the retracted import of file:c.go held, and no import of file:b.go")
	}
	c1 := revs[0]
	if n := testing.AllocsPerRun(20, func() {
		s.CountRecords(c1)
		s.HasNode("file:a.go")
		s.HasEdge("file:a.go", Calls, "file:b.go")
		s.Edge("file:a.go", Calls, "file:b.go", c1)
	}); n != 0 {
		t.Errorf("counting and finding allocated %v times a run, want 0", n)
	}
}

// TestEdgeLess_IsTheOrderOfTheKeys: edges are ordered by their parts, and
// that order is the order of their Key strings, a source that begins
// another among them, so what a reader is handed is in the order it was
// before the keys stopped being made. Break: order by destination before
// predicate, and the pairs that differ in both come out the other way.
func TestEdgeLess_IsTheOrderOfTheKeys(t *testing.T) {
	s, revs := readerFixture()
	es := s.Edges(revs[2])
	if len(es) < 6 || !slices.IsSortedFunc(es, func(a, b Edge) int { return strings.Compare(a.Key(), b.Key()) }) {
		t.Errorf("Edges holds %d edges out of the order of their keys: %+v", len(es), es)
	}
	es = append(es, Edge{Src: "a", Pred: "b", Dst: "c"}, Edge{Src: "a", Pred: "b", Dst: "b"}, Edge{Src: "a", Pred: "c", Dst: "a"},
		Edge{Src: "ab", Pred: "a", Dst: "a"}, Edge{Src: "a:", Pred: "z", Dst: "z"}, Edge{Src: "a", Pred: "bb", Dst: "a"})
	for _, a := range es {
		for _, b := range es {
			if got, want := edgeLess(a, b), a.Key() < b.Key(); got != want {
				t.Errorf("edgeLess(%q, %q) = %v, the keys order %v", a.Key(), b.Key(), got, want)
			}
		}
	}
}

// TestNodeIDs_AnyRevisionSorted: NodeIDs names an id once when any of its
// versions, at any revision, is one keep reports, in sorted order.
func TestNodeIDs_AnyRevisionSorted(t *testing.T) {
	s := NewStore()
	s.AssertNode(Node{ID: "z", Kind: "lesson", Rev: RevCommit("C1")})
	s.AssertNode(Node{ID: "a", Kind: "file", Rev: RevCommit("C1")})
	s.AssertNode(Node{ID: "a", Kind: "lesson", Rev: RevCommit("C2")})
	s.AssertNode(Node{ID: "m", Kind: "file", Rev: RevCommit("C1")})
	got := s.NodeIDs(func(n Node) bool { return n.Kind == "lesson" })
	if !slices.Equal(got, []ID{"a", "z"}) {
		t.Errorf("NodeIDs = %v, want [a z]", got)
	}
}
