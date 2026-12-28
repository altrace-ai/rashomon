package graph

import (
	"maps"
	"reflect"
	"slices"
	"testing"
)

// readerFixture is a store with what a hold reads apart: a lesson the reader
// may not see and one it may, a file whose id a lesson's version also
// stands under, an applies_to edge from each lesson and from a source with
// no node, a code edge beside them, a version at an overlay and a
// retraction.
func readerFixture() (*Store, []Rev) {
	c1, c2 := RevCommit("C1"), RevCommit("C2")
	ov := RevOverlay("C1", 7)
	s := NewStore()
	s.AssertNode(Node{ID: "les:held", Kind: "lesson", Rev: c1, Attrs: map[string]string{"title": "held"}})
	s.AssertNode(Node{ID: "les:kept", Kind: "lesson", Rev: c1})
	s.AssertNode(Node{ID: "file:a.go", Kind: "file", Rev: c1})
	s.AssertNode(Node{ID: "file:a.go", Kind: "lesson", Rev: ov})
	s.AssertNode(Node{ID: "file:b.go", Kind: "file", Rev: c1})
	s.AssertNode(Node{ID: "file:b.go", Kind: "file", Rev: ov, Attrs: map[string]string{"digest": "d2"}})
	s.AssertNode(Node{ID: "file:c.go", Kind: "file", Rev: c1})
	s.RetractNode("file:c.go", ov)
	s.AssertNode(Node{ID: "sym:go:p:func:F", Kind: "sym", Rev: c2})
	for _, e := range []Edge{
		{Src: "les:held", Pred: AppliesTo, Dst: "file:a.go", Rev: c1},
		{Src: "les:held", Pred: AppliesTo, Dst: "file:b.go", Rev: c1},
		{Src: "les:kept", Pred: AppliesTo, Dst: "file:a.go", Rev: c1},
		{Src: "les:gone", Pred: AppliesTo, Dst: "file:b.go", Rev: c1},
		{Src: "les:held", Pred: References, Dst: "file:b.go", Rev: c1},
		{Src: "file:a.go", Pred: Calls, Dst: "file:b.go", Rev: c1},
		{Src: "file:a.go", Pred: Calls, Dst: "file:b.go", Rev: ov},
		{Src: "file:a.go", Pred: Imports, Dst: "file:c.go", Rev: c1},
		{Src: "les:kept", Pred: AppliesTo, Dst: "file:b.go", Rev: ov},
	} {
		s.AssertEdge(e)
	}
	s.RetractEdge("file:a.go", Imports, "file:c.go", ov)
	return s, []Rev{c1, c2, ov, RevOverlay("C1", 3), RevCommit("C0")}
}

// cloneStore is every version of s in a store of its own, slot for slot and
// in the order written, so a Hold on it leaves s as it was and the two are
// deeply equal until one is written.
func cloneStore(s *Store) *Store {
	dst := *s
	dst.nodes, dst.bigEdges = maps.Clone(s.nodes), maps.Clone(s.bigEdges)
	dst.predAt, dst.metaAt = maps.Clone(s.predAt), maps.Clone(s.metaAt)
	dst.nodeMetas, dst.edgeMetas, dst.preds = slices.Clone(s.nodeMetas), slices.Clone(s.edgeMetas), slices.Clone(s.preds)
	dst.attrKeyNames = slices.Clone(s.attrKeyNames)
	dst.attrKeys, dst.attrSpans = slices.Clone(s.attrKeys), slices.Clone(s.attrSpans)
	dst.attrChunks, dst.attrBuf = slices.Clone(s.attrChunks), slices.Clone(s.attrBuf)
	dst.attrShort = maps.Clone(s.attrShort)
	dst.overlays = slices.Clone(s.overlays)
	dst.nodeSlabs = make([]*[nodeSlab]storedNode, len(s.nodeSlabs))
	dst.linkSlabs = make([]*[nodeSlab]links, len(s.linkSlabs))
	for i := range s.nodeSlabs {
		nodes, ls := *s.nodeSlabs[i], *s.linkSlabs[i]
		dst.nodeSlabs[i], dst.linkSlabs[i] = &nodes, &ls
	}
	dst.edgeSlabs = make([]*[edgeSlab]storedEdge, len(s.edgeSlabs))
	for i, slab := range s.edgeSlabs {
		c := *slab
		dst.edgeSlabs[i] = &c
	}
	dst.nodeMore, dst.edgeMore = cloneLists(s.nodeMore), cloneLists(s.edgeMore)
	return &dst
}

// cloneLists is m with a copy of each of its lists, nil for nil.
func cloneLists[K comparable, V any](m map[K][]V) map[K][]V {
	if m == nil {
		return nil
	}
	out := make(map[K][]V, len(m))
	for k, vs := range m {
		out[k] = slices.Clone(vs)
	}
	return out
}

// sameReads fails the test unless got and want answer every read alike, at
// each of revs and over every id and edge the fixture holds.
func sameReads(t *testing.T, name string, got, want Reader, base *Store, revs []Rev) {
	t.Helper()
	preds := [][]Pred{nil, {AppliesTo}, {Calls, Imports}, {References}}
	for _, at := range revs {
		if g, w := got.Nodes(at), want.Nodes(at); !reflect.DeepEqual(g, w) {
			t.Errorf("%s: Nodes(%s) = %+v, want %+v", name, at, g, w)
		}
		if g, w := got.Edges(at), want.Edges(at); !reflect.DeepEqual(g, w) {
			t.Errorf("%s: Edges(%s) = %+v, want %+v", name, at, g, w)
		}
		// One node at a time is the same nodes in the same order, and the
		// count is of what Nodes and Edges hold.
		for which, rd := range map[string]Reader{"got": got, "want": want} {
			each, ok := rd.(interface{ ForEachNode(Rev, func(Node)) })
			if !ok {
				t.Fatalf("%s: the %s reader has no ForEachNode", name, which)
			}
			one := []Node{}
			each.ForEachNode(at, func(n Node) { one = append(one, n) })
			if all := rd.Nodes(at); !reflect.DeepEqual(one, all) {
				t.Errorf("%s: %s.ForEachNode(%s) = %+v, Nodes %+v", name, which, at, one, all)
			}
			if s, ok := rd.(*Store); ok && s.CountRecords(at) != len(rd.Nodes(at))+len(rd.Edges(at)) {
				t.Errorf("%s: %s.CountRecords(%s) = %d, Nodes and Edges hold %d", name, which, at, s.CountRecords(at), len(rd.Nodes(at))+len(rd.Edges(at)))
			}
		}
		for id := range base.nodes {
			gn, gok := got.Node(id, at)
			wn, wok := want.Node(id, at)
			if gok != wok || !reflect.DeepEqual(gn, wn) {
				t.Errorf("%s: Node(%s, %s) = %+v %v, want %+v %v", name, id, at, gn, gok, wn, wok)
			}
			for _, ps := range preds {
				if g, w := got.Out(id, at, ps...), want.Out(id, at, ps...); !reflect.DeepEqual(g, w) {
					t.Errorf("%s: Out(%s, %s, %v) = %+v, want %+v", name, id, at, ps, g, w)
				}
				if g, w := got.In(id, at, ps...), want.In(id, at, ps...); !reflect.DeepEqual(g, w) {
					t.Errorf("%s: In(%s, %s, %v) = %+v, want %+v", name, id, at, ps, g, w)
				}
			}
		}
		for slot := range base.edgeCount {
			if base.edgeAt(slot).meta < 0 {
				continue
			}
			k := base.unpackEdge(base.edgeAt(slot))
			ge, gok := got.Edge(k.Src, k.Pred, k.Dst, at)
			we, wok := want.Edge(k.Src, k.Pred, k.Dst, at)
			if gok != wok || !reflect.DeepEqual(ge, we) {
				t.Errorf("%s: Edge(%s) at %s = %+v %v, want %+v %v", name, k.Key(), at, ge, gok, we, wok)
			}
		}
	}
	for kind, keep := range map[string]func(Node) bool{
		"lesson": func(n Node) bool { return n.Kind == "lesson" },
		"file":   func(n Node) bool { return n.Kind == "file" },
		"any":    func(Node) bool { return true },
	} {
		if g, w := got.NodeIDs(keep), want.NodeIDs(keep); !slices.Equal(g, w) {
			t.Errorf("%s: NodeIDs(%s) = %v, want %v", name, kind, g, w)
		}
	}
}

// TestFilteredReader_ReadsAsAHeldCloneAndWritesNothing (C2 item 1): a
// FilteredReader over a store answers every read as a copy of that store
// does after Hold deleted what the reader hides, under the two functions
// hook.HoldKnowledge holds by (a knowledge version of an id not trusted, an
// applies_to edge whose source is not trusted) and under the held ids alone;
// and the store it reads is left as it was, version for version. So the code
// node's own version under a held id stands, and a held lesson is seen by no
// read. Break: skip a held id's every version whatever the function says,
// and file:a.go's file version is hidden with the lesson's.
func TestFilteredReader_ReadsAsAHeldCloneAndWritesNothing(t *testing.T) {
	base, revs := readerFixture()
	before := cloneStore(base)
	trusted := map[ID]bool{"les:kept": true}
	dropNode := func(n Node) bool { return n.Kind == "lesson" && !trusted[n.ID] }
	dropEdge := func(e Edge) bool { return e.Pred == AppliesTo && !trusted[e.Src] }

	held := cloneStore(base)
	held.Hold(dropNode, dropEdge)
	rd := FilteredReader{Store: base, Held: map[ID]bool{"les:held": true, "file:a.go": true}, DropNode: dropNode, DropEdge: dropEdge}
	sameReads(t, "by function", rd, held, base, revs)
	if n, ok := rd.Node("file:a.go", RevOverlay("C1", 7)); !ok || n.Kind != "file" {
		t.Errorf("file:a.go under a held lesson's version = %+v %v, want its file version", n, ok)
	}
	if _, ok := rd.Node("les:held", RevCommit("C1")); ok {
		t.Error("the held lesson is read")
	}
	if es := rd.In("file:b.go", RevCommit("C1"), AppliesTo); len(es) != 0 {
		t.Errorf("applies_to into file:b.go = %+v, want none: its sources are not trusted", es)
	}

	ids := map[ID]bool{"les:held": true}
	byID := cloneStore(base)
	byID.Hold(func(n Node) bool { return ids[n.ID] }, func(e Edge) bool { return e.Pred == AppliesTo && ids[e.Src] })
	sameReads(t, "by held id", FilteredReader{Store: base, Held: ids}, byID, base, revs)

	sameReads(t, "no filter", FilteredReader{Store: base}, base, base, revs)

	if !reflect.DeepEqual(base, before) {
		t.Error("a read through the filter wrote the store")
	}
	// The control: the comparison sees a write of any part of the store.
	before.AssertEdge(Edge{Src: "les:kept", Pred: AppliesTo, Dst: "file:b.go", Rev: RevOverlay("C1", 9)})
	if reflect.DeepEqual(base, before) {
		t.Error("the comparison does not see a second version of an edge the store holds")
	}
}

// TestFilteredReader_NoFilterIsTheStoresOwnRead: with no held id and no
// function a read is the store's, so a repository whose index every reader
// trusts pays nothing for the filter. Break: take the filtered path
// whatever the filter holds, and the read allocates its own walk.
func TestFilteredReader_NoFilterIsTheStoresOwnRead(t *testing.T) {
	base, _ := readerFixture()
	c1 := RevCommit("C1")
	rd := FilteredReader{Store: base}
	own := testing.AllocsPerRun(20, func() { base.Out("file:a.go", c1) })
	got := testing.AllocsPerRun(20, func() { rd.Out("file:a.go", c1) })
	if got != own {
		t.Errorf("Out through an empty filter allocated %v times a call, the store's own %v", got, own)
	}
	if n := testing.AllocsPerRun(20, func() { rd.Node("file:a.go", c1) }); n != 0 {
		t.Errorf("Node through an empty filter allocated %v times a call, want 0", n)
	}
}
