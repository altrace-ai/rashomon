package graphview

import (
	"cmp"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"maps"
	"slices"
)

// revKindOverlay is the revision kind of a record computed from an edit that
// was not committed. It is session state, and no part of an index.
const revKindOverlay = "overlay"

// wireRev is the part of a record's revision a reader judges it by.
type wireRev struct {
	Kind   string
	Commit string
}

func (r wireRev) admittedBy(commit string) bool {
	if r.Kind == revKindOverlay {
		return false
	}
	return r.Commit == "" || commit == "" || r.Commit == commit
}

// wireRecord is one line after the header: a node or an edge.
type wireRecord struct {
	Node *struct {
		Node
		Rev wireRev
	}
	Edge *struct {
		Edge
		Rev wireRev
	}
}

// edgeKey is an edge's identity: a later record of one key replaces it.
type edgeKey struct {
	src  ID
	pred Pred
	dst  ID
}

// memView is a schema-1 index: its records, sorted, and where each id's lie.
type memView struct {
	hdr    Header
	integ  Integrity
	nodes  []Node
	nodeAt map[ID]int
	edges  []Edge
	out    map[ID][]int
	in     map[ID][]int
}

// readJSONL reads every record left in dec.
//
// Each line that holds a record counts as held, also one that no answer shows:
// the header counts the lines its writer wrote. A record with no revision of
// its own is at the header's, which is all a reader of one commit's index needs
// to know. A retraction takes back an earlier record of its key, as it does in
// the store.
func readJSONL(h Header, dec *json.Decoder) (View, error) {
	nodes, edges := map[ID]Node{}, map[edgeKey]Edge{}
	held := 0
	for {
		var rec wireRecord
		err := dec.Decode(&rec)
		if errors.Is(err, io.EOF) {
			break
		}
		if err != nil {
			return nil, fmt.Errorf("graphview: record %d of the index: %w", held+1, err)
		}
		if rec.Node != nil || rec.Edge != nil {
			held++
		}
		switch {
		case rec.Node != nil && rec.Node.Rev.admittedBy(h.Rev.Commit):
			n := rec.Node.Node
			n.Status = cmp.Or(n.Status, Asserted)
			put(nodes, n.ID, n, n.Status)
		case rec.Edge != nil && rec.Edge.Rev.admittedBy(h.Rev.Commit):
			e := rec.Edge.Edge
			e.Status = cmp.Or(e.Status, Asserted)
			put(edges, edgeKey{e.Src, e.Pred, e.Dst}, e, e.Status)
		}
	}
	return newMemView(h, Integrity{RecordsNamed: h.Records, RecordsHeld: held}, nodes, edges), nil
}

// put writes the latest record of a key, or takes the key out where that
// record retracts it.
func put[K comparable, V any](m map[K]V, k K, v V, s Status) {
	if s == Retracted {
		delete(m, k)
		return
	}
	m[k] = v
}

func newMemView(h Header, integ Integrity, nodes map[ID]Node, edges map[edgeKey]Edge) *memView {
	v := &memView{hdr: h, integ: integ, nodeAt: make(map[ID]int, len(nodes)), out: map[ID][]int{}, in: map[ID][]int{}}
	v.nodes = slices.SortedFunc(maps.Values(nodes), func(a, b Node) int { return cmp.Compare(a.ID, b.ID) })
	v.edges = slices.SortedFunc(maps.Values(edges), func(a, b Edge) int {
		return cmp.Or(cmp.Compare(a.Src, b.Src), cmp.Compare(a.Pred, b.Pred), cmp.Compare(a.Dst, b.Dst))
	})
	for i := range v.nodes {
		v.nodeAt[v.nodes[i].ID] = i
	}
	for i := range v.edges {
		v.out[v.edges[i].Src] = append(v.out[v.edges[i].Src], i)
		v.in[v.edges[i].Dst] = append(v.in[v.edges[i].Dst], i)
	}
	return v
}

func (v *memView) Header() Header       { return v.hdr.clone() }
func (v *memView) Integrity() Integrity { return v.integ }
func (v *memView) Err() error           { return nil }
func (v *memView) Close() error         { return nil }

func (v *memView) Node(id ID) (Node, bool) {
	i, ok := v.nodeAt[id]
	if !ok {
		return Node{}, false
	}
	return v.node(i), true
}

func (v *memView) Out(id ID, preds ...Pred) []Edge { return v.pick(v.out[id], preds) }
func (v *memView) In(id ID, preds ...Pred) []Edge  { return v.pick(v.in[id], preds) }

func (v *memView) ForEachNode(fn func(Node)) {
	for i := range v.nodes {
		fn(v.node(i))
	}
}

func (v *memView) ForEachEdge(fn func(Edge)) {
	for i := range v.edges {
		fn(v.edge(i))
	}
}

func (v *memView) pick(at []int, preds []Pred) []Edge {
	var out []Edge
	for _, i := range at {
		if len(preds) == 0 || slices.Contains(preds, v.edges[i].Pred) {
			out = append(out, v.edge(i))
		}
	}
	return out
}

// node and edge are a record with Attrs of its own, so that a caller who
// writes to them does not write to the view.
func (v *memView) node(i int) Node {
	n := v.nodes[i]
	n.Attrs = maps.Clone(n.Attrs)
	return n
}

func (v *memView) edge(i int) Edge {
	e := v.edges[i]
	e.Attrs = maps.Clone(e.Attrs)
	return e
}
