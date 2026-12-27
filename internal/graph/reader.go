package graph

import (
	"slices"
	"sort"
)

// Reader is the read side of a Store at a revision: what the engine, the
// lexicon and the command read a graph through, so one loaded store serves
// every reader of a call and a reader that may not see some of it
// (FilteredReader) hides that without writing the store.
type Reader interface {
	Node(id ID, at Rev) (Node, bool)
	Out(id ID, at Rev, preds ...Pred) []Edge
	In(id ID, at Rev, preds ...Pred) []Edge
	Edge(src ID, pred Pred, dst ID, at Rev) (Edge, bool)
	Nodes(at Rev) []Node
	Edges(at Rev) []Edge
	NodeIDs(keep func(Node) bool) []ID
}

var _ Reader = (*Store)(nil)
var _ Reader = FilteredReader{}

// FilteredReader reads Store as Hold would leave it, and writes nothing: a
// version Hold would delete is skipped where it is read, so the store stays
// the one every other reader of the process shares and no copy is made. A
// node version is hidden where DropNode reports it, an edge version where
// DropEdge does. With neither set, Held is the ids hidden: every node
// version of a held id, and every version of an applies_to edge a held id is
// the source of. A caller that holds knowledge by kind sets both functions,
// as hook.HoldKnowledge's are, so a code node's own version under a held id
// stands. The zero filter (no Held id, no function) is the store itself.
type FilteredReader struct {
	Store    *Store
	Held     map[ID]bool
	DropNode func(Node) bool
	DropEdge func(Edge) bool
}

// plain is whether r hides nothing, so every read is the store's own.
func (r FilteredReader) plain() bool {
	return len(r.Held) == 0 && r.DropNode == nil && r.DropEdge == nil
}

// dropNode is whether the node version v is hidden.
func (r FilteredReader) dropNode(v Node) bool {
	if r.DropNode != nil {
		return r.DropNode(v)
	}
	return r.Held[v.ID]
}

// dropEdge is whether the edge version v is hidden.
func (r FilteredReader) dropEdge(v Edge) bool {
	if r.DropEdge != nil {
		return r.DropEdge(v)
	}
	return v.Pred == AppliesTo && r.Held[v.Src]
}

// Node is Store.Node over the versions that are not hidden.
func (r FilteredReader) Node(id ID, at Rev) (Node, bool) {
	if r.plain() {
		return r.Store.Node(id, at)
	}
	var best Node
	found := false
	for _, v := range r.Store.nodes[id] {
		if !r.dropNode(v) && at.Admits(v.Rev) && (!found || !later(best.Rev, v.Rev)) {
			best, found = v, true
		}
	}
	if !found || best.Status == Retracted {
		return Node{}, false
	}
	return best, true
}

// Out is Store.Out over the versions that are not hidden.
func (r FilteredReader) Out(id ID, at Rev, preds ...Pred) []Edge {
	if r.plain() {
		return r.Store.Out(id, at, preds...)
	}
	return r.pick(r.Store.out[id], at, preds)
}

// In is Store.In over the versions that are not hidden.
func (r FilteredReader) In(id ID, at Rev, preds ...Pred) []Edge {
	if r.plain() {
		return r.Store.In(id, at, preds...)
	}
	return r.pick(r.Store.in[id], at, preds)
}

// Edge is Store.Edge over the versions that are not hidden.
func (r FilteredReader) Edge(src ID, pred Pred, dst ID, at Rev) (Edge, bool) {
	if r.plain() {
		return r.Store.Edge(src, pred, dst, at)
	}
	es := r.pick([]string{Edge{Src: src, Pred: pred, Dst: dst}.Key()}, at, nil)
	if len(es) == 0 {
		return Edge{}, false
	}
	return es[0], true
}

// Nodes is Store.Nodes over the versions that are not hidden.
func (r FilteredReader) Nodes(at Rev) []Node {
	if r.plain() {
		return r.Store.Nodes(at)
	}
	out := make([]Node, 0, len(r.Store.nodes))
	for id := range r.Store.nodes {
		if n, ok := r.Node(id, at); ok {
			out = append(out, n)
		}
	}
	sort.Slice(out, func(i, j int) bool { return out[i].ID < out[j].ID })
	return out
}

// Edges is Store.Edges over the versions that are not hidden.
func (r FilteredReader) Edges(at Rev) []Edge {
	if r.plain() {
		return r.Store.Edges(at)
	}
	keys := make([]string, 0, len(r.Store.edges))
	for k := range r.Store.edges {
		keys = append(keys, k)
	}
	sort.Strings(keys)
	return r.pick(keys, at, nil)
}

// NodeIDs is Store.NodeIDs over the versions that are not hidden.
func (r FilteredReader) NodeIDs(keep func(Node) bool) []ID {
	if r.plain() {
		return r.Store.NodeIDs(keep)
	}
	var out []ID
	for id, vs := range r.Store.nodes {
		if slices.ContainsFunc(vs, func(v Node) bool { return !r.dropNode(v) && keep(v) }) {
			out = append(out, id)
		}
	}
	slices.Sort(out)
	return out
}

// pick is Store.pick over the versions that are not hidden: a key all of
// whose versions are hidden gives no edge, as a key Hold took out of the
// store gives none.
func (r FilteredReader) pick(keys []string, at Rev, preds []Pred) []Edge {
	var out []Edge
	for _, k := range keys {
		var best Edge
		found := false
		for _, v := range r.Store.edges[k] {
			if !r.dropEdge(v) && at.Admits(v.Rev) && (!found || !later(best.Rev, v.Rev)) {
				best, found = v, true
			}
		}
		if !found || best.Status == Retracted || !wanted(best.Pred, preds) {
			continue
		}
		out = append(out, best)
	}
	sort.SliceStable(out, func(i, j int) bool { return out[i].Key() < out[j].Key() })
	return out
}
