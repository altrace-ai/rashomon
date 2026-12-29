package graph

import (
	"cmp"
	"slices"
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

// NodeIDs is every id with a version keep reports, at any revision, sorted.
// keep is asked of each version without its Attrs.
func (s *Store) NodeIDs(keep func(Node) bool) []ID {
	var out []ID
	for slot := range s.nodeCount {
		if s.anyNode(slot, keep) {
			out = append(out, s.nodeAt(slot).ID)
		}
	}
	slices.Sort(out)
	return out
}

// anyNode is whether keep reports a version of the node at slot, each asked
// of without its Attrs.
func (s *Store) anyNode(slot int32, keep func(Node) bool) bool {
	first := s.nodeAt(slot)
	if first.meta < 0 {
		return false
	}
	if keep(s.peekNodeNoAttrs(*first)) {
		return true
	}
	for _, v := range s.nodeMore[slot] {
		if keep(s.peekNodeNoAttrs(v)) {
			return true
		}
	}
	return false
}

// latestNode is the version of the node at slot a reader at rev admits and
// sees last, nil for none: among versions at one revision the last written.
// It may be a retraction.
func (s *Store) latestNode(slot int32, at Rev) *storedNode {
	var best *storedNode
	if v := s.nodeAt(slot); v.meta >= 0 && at.Admits(s.nodeMetas[v.meta].Rev) {
		best = v
	}
	more := s.nodeMore[slot]
	for i := range more {
		rev := s.nodeMetas[more[i].meta].Rev
		if at.Admits(rev) && (best == nil || !later(s.nodeMetas[best.meta].Rev, rev)) {
			best = &more[i]
		}
	}
	return best
}

// Node is id's latest version a reader at rev admits, false when none, or
// when that version is a retraction.
func (s *Store) Node(id ID, at Rev) (Node, bool) {
	slot, ok := s.nodes[id]
	if !ok {
		return Node{}, false
	}
	best := s.latestNode(slot, at)
	if best == nil || s.nodeMetas[best.meta].Status == Retracted {
		return Node{}, false
	}
	return s.unpackNode(*best), true
}

// Out is the edges from id, at rev, with a predicate in preds (all when
// preds is empty), each the latest admitted version and not retracted,
// in a stable order.
func (s *Store) Out(id ID, at Rev, preds ...Pred) []Edge {
	return s.pickChain(s.linksOf(id).headOut, true, at, preds, nil)
}

// In is the edges into id, as Out.
func (s *Store) In(id ID, at Rev, preds ...Pred) []Edge {
	return s.pickChain(s.linksOf(id).headIn, false, at, preds, nil)
}

// Edge is the latest admitted version of (src, pred, dst), false when none
// or retracted.
func (s *Store) Edge(src ID, pred Pred, dst ID, at Rev) (Edge, bool) {
	slot, ok := s.edgeSlot(src, pred, dst)
	if !ok {
		return Edge{}, false
	}
	return s.edgeAtRev(slot, at, nil)
}

// edgeStatusAtRev returns the latest admitted version of slot at rev, reporting
// whether it was retracted (found=true, retracted=true) or absent (found=false).
func (s *Store) edgeStatusAtRev(slot int32, at Rev) (e Edge, retracted, found bool) {
	var best *storedEdge
	first, more := s.edgeAt(slot), s.edgeMore[slot]
	for i := -1; i < len(more); i++ {
		v := first
		if i >= 0 {
			v = &more[i]
		}
		if v.meta < 0 {
			continue
		}
		rev := s.edgeMetas[v.meta].Rev
		if !at.Admits(rev) || best != nil && later(s.edgeMetas[best.meta].Rev, rev) {
			continue
		}
		best = v
	}
	if best == nil {
		return Edge{}, false, false
	}
	if s.edgeMetas[best.meta].Status == Retracted {
		return Edge{}, true, true
	}
	return s.unpackEdge(best), false, true
}

// edgeAtRev is the version of the edge at slot a reader at rev admits and
// sees last, false when none or a retraction. A version drop reports is
// not seen; nil drops none.
func (s *Store) edgeAtRev(slot int32, at Rev, drop func(Edge) bool) (Edge, bool) {
	var best *storedEdge
	first, more := s.edgeAt(slot), s.edgeMore[slot]
	for i := -1; i < len(more); i++ {
		v := first
		if i >= 0 {
			v = &more[i]
		}
		if v.meta < 0 {
			continue
		}
		rev := s.edgeMetas[v.meta].Rev
		if !at.Admits(rev) || best != nil && later(s.edgeMetas[best.meta].Rev, rev) || drop != nil && drop(s.unpackEdge(v)) {
			continue
		}
		best = v
	}
	if best == nil || s.edgeMetas[best.meta].Status == Retracted {
		return Edge{}, false
	}
	return s.unpackEdge(best), true
}

// pickChain is pick over a 1-based outgoing or incoming intrusive chain on
// storedEdge.
func (s *Store) pickChain(head int32, outDir bool, at Rev, preds []Pred, drop func(Edge) bool) []Edge {
	var out []Edge
	for cur := head; cur != 0; {
		slot := cur - 1
		first := s.edgeAt(slot)
		if outDir {
			cur = first.nextOut
		} else {
			cur = first.nextIn
		}
		if first.meta < 0 || !wanted(s.preds[first.pred], preds) {
			continue
		}
		if e, ok := s.edgeAtRev(slot, at, drop); ok {
			out = append(out, e)
		}
	}
	slices.SortFunc(out, func(a, b Edge) int {
		switch {
		case edgeLess(a, b):
			return -1
		case edgeLess(b, a):
			return 1
		}
		return 0
	})
	return out
}

// pick is the admitted, asserted edge at each slot with a wanted predicate,
// in the order of their keys. drop is edgeAtRev's.
func (s *Store) pick(slots []int32, at Rev, preds []Pred, drop func(Edge) bool) []Edge {
	var out []Edge
	for _, slot := range slots {
		if first := s.edgeAt(slot); first.meta < 0 || !wanted(s.preds[first.pred], preds) {
			continue
		}
		if e, ok := s.edgeAtRev(slot, at, drop); ok {
			out = append(out, e)
		}
	}
	slices.SortFunc(out, func(a, b Edge) int {
		switch {
		case edgeLess(a, b):
			return -1
		case edgeLess(b, a):
			return 1
		}
		return 0
	})
	return out
}

// later reports whether a is a strictly newer revision than b: an overlay
// is newer than its commit, a higher overlay seq is newer than a lower.
// Among versions at one revision the last written wins.
func later(a, b Rev) bool {
	if a.Kind != b.Kind {
		return a.Kind == RevKindOverlay
	}
	return a.Seq > b.Seq
}

// wanted reports whether p is in preds, or preds is empty.
func wanted(p Pred, preds []Pred) bool {
	if len(preds) == 0 {
		return true
	}
	for _, q := range preds {
		if q == p {
			return true
		}
	}
	return false
}

// liveNodes is the version of each node asserted at rev, in the order of
// their ids.
func (s *Store) liveNodes(at Rev) []*storedNode {
	var live []*storedNode
	for slot := range s.nodeCount {
		if v := s.latestNode(slot, at); v != nil && s.nodeMetas[v.meta].Status != Retracted {
			live = append(live, v)
		}
	}
	slices.SortFunc(live, func(a, b *storedNode) int { return cmp.Compare(a.ID, b.ID) })
	return live
}

// Nodes is every node asserted at rev, ordered by id.
func (s *Store) Nodes(at Rev) []Node {
	live := s.liveNodes(at)
	out := make([]Node, len(live))
	for i, v := range live {
		out[i] = s.unpackNode(*v)
	}
	return out
}

// ForEachNode calls fn with every node asserted at rev, in the order of
// their ids, one at a time: a reader that keeps none of them holds one
// node's Attrs at once, where Nodes holds every node's.
func (s *Store) ForEachNode(at Rev, fn func(Node)) {
	for _, v := range s.liveNodes(at) {
		fn(s.unpackNode(*v))
	}
}

// Edges is every edge asserted at rev, ordered by key.
func (s *Store) Edges(at Rev) []Edge { return s.pick(s.edgeSlots(), at, nil, nil) }

// EdgesByPred is Edges over the keys whose predicate is in preds (all when
// preds is empty), in the store's key order: every other key is passed over
// by its predicate slot without unpacking or sorting it.
func (s *Store) EdgesByPred(at Rev, preds ...Pred) []Edge {
	if len(preds) == 0 {
		return s.Edges(at)
	}
	keep := make([]bool, len(s.preds))
	any := false
	for _, p := range preds {
		if i, ok := s.predAt[p]; ok {
			keep[i] = true
			any = true
		}
	}
	if !any {
		return nil
	}
	var slots []int32
	for slot := range s.edgeCount {
		if first := s.edgeAt(slot); first.meta >= 0 && keep[first.pred] {
			slots = append(slots, slot)
		}
	}
	return s.pick(slots, at, nil, nil)
}

// edgeSlots is the slot of every edge key the store holds, in the order of
// the keys: two edges of one source, or of one predicate, are told apart by
// their numbers before a string is compared.
func (s *Store) edgeSlots() []int32 {
	slots := make([]int32, 0, s.edgeCount)
	for slot := range s.edgeCount {
		if s.edgeAt(slot).meta >= 0 {
			slots = append(slots, slot)
		}
	}
	slices.SortFunc(slots, func(a, b int32) int {
		x, y := s.edgeAt(a), s.edgeAt(b)
		switch {
		case x.src != y.src:
			return cmp.Compare(s.nodeAt(x.src).ID, s.nodeAt(y.src).ID)
		case x.pred != y.pred:
			return cmp.Compare(s.preds[x.pred], s.preds[y.pred])
		}
		return cmp.Compare(s.nodeAt(x.dst).ID, s.nodeAt(y.dst).ID)
	})
	return slots
}

// CountRecords is how many nodes and edges are asserted at rev, the lengths
// of Nodes and Edges together, counted where they lie: it allocates nothing.
func (s *Store) CountRecords(at Rev) int {
	n := 0
	for slot := range s.nodeCount {
		if v := s.latestNode(slot, at); v != nil && s.nodeMetas[v.meta].Status != Retracted {
			n++
		}
	}
	for slot := range s.edgeCount {
		if _, ok := s.edgeAtRev(slot, at, nil); ok {
			n++
		}
	}
	return n
}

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
	Store    View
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

func (r FilteredReader) filterEdges(edges []Edge) []Edge {
	if len(edges) == 0 {
		return edges
	}
	var out []Edge
	for _, e := range edges {
		if !r.dropEdge(e) {
			out = append(out, e)
		}
	}
	return out
}

// Err returns any sticky fault/read error on the wrapped Store/View.
func (r FilteredReader) Err() error { return ViewErr(r.Store) }

// Node is Store.Node over the versions that are not hidden.
func (r FilteredReader) Node(id ID, at Rev) (Node, bool) {
	if r.plain() {
		return r.Store.Node(id, at)
	}
	if l, isLayered := r.Store.(*Layered); isLayered {
		return r.layeredNode(l, id, at)
	}
	s, isStore := r.Store.(*Store)
	if !isStore {
		n, ok := r.Store.Node(id, at)
		if !ok || ViewErr(r.Store) != nil || r.dropNode(n) {
			return Node{}, false
		}
		return n, true
	}
	slot, ok := s.nodes[id]
	if !ok {
		return Node{}, false
	}
	var best Node
	found := false
	first, more := s.nodeAt(slot), s.nodeMore[slot]
	for i := -1; i < len(more); i++ {
		v := first
		if i >= 0 {
			v = &more[i]
		}
		if v.meta < 0 {
			continue
		}
		rev := s.nodeMetas[v.meta].Rev
		if !at.Admits(rev) || found && later(best.Rev, rev) {
			continue
		}
		if n := s.unpackNode(*v); !r.dropNode(n) {
			best, found = n, true
		}
	}
	if !found || best.Status == Retracted {
		return Node{}, false
	}
	return best, true
}

func (r FilteredReader) layeredNode(l *Layered, id ID, at Rev) (Node, bool) {
	if l.Overlay != nil {
		sub := FilteredReader{Store: l.Overlay, Held: r.Held, DropNode: r.DropNode, DropEdge: r.DropEdge}
		if n, ok := sub.Node(id, at); ok {
			return n, true
		}
		if slot, ok := l.Overlay.nodes[id]; ok {
			if best := l.Overlay.latestNode(slot, at); best != nil && l.Overlay.nodeMetas[best.meta].Status == Retracted {
				if !r.dropNode(l.Overlay.unpackNode(*best)) {
					return Node{}, false
				}
			}
		}
	}
	if l.Base != nil {
		sub := FilteredReader{Store: l.Base, Held: r.Held, DropNode: r.DropNode, DropEdge: r.DropEdge}
		return sub.Node(id, at)
	}
	return Node{}, false
}

// Out is Store.Out over the versions that are not hidden: an edge all of
// whose versions are hidden is not among them, as a key Hold took out of
// the store is not.
func (r FilteredReader) Out(id ID, at Rev, preds ...Pred) []Edge {
	if r.plain() {
		return r.Store.Out(id, at, preds...)
	}
	if s, ok := r.Store.(*Store); ok {
		return s.pickChain(s.linksOf(id).headOut, true, at, preds, r.dropEdge)
	}
	out := r.Store.Out(id, at, preds...)
	if ViewErr(r.Store) != nil {
		return nil
	}
	return r.filterEdges(out)
}

// In is Store.In over the versions that are not hidden.
func (r FilteredReader) In(id ID, at Rev, preds ...Pred) []Edge {
	if r.plain() {
		return r.Store.In(id, at, preds...)
	}
	if s, ok := r.Store.(*Store); ok {
		return s.pickChain(s.linksOf(id).headIn, false, at, preds, r.dropEdge)
	}
	in := r.Store.In(id, at, preds...)
	if ViewErr(r.Store) != nil {
		return nil
	}
	return r.filterEdges(in)
}

// Edge is Store.Edge over the versions that are not hidden.
func (r FilteredReader) Edge(src ID, pred Pred, dst ID, at Rev) (Edge, bool) {
	if r.plain() {
		return r.Store.Edge(src, pred, dst, at)
	}
	if s, ok := r.Store.(*Store); ok {
		slot, ok := s.edgeSlot(src, pred, dst)
		if !ok {
			return Edge{}, false
		}
		return s.edgeAtRev(slot, at, r.dropEdge)
	}
	e, ok := r.Store.Edge(src, pred, dst, at)
	if !ok || ViewErr(r.Store) != nil || r.dropEdge(e) {
		return Edge{}, false
	}
	return e, true
}

// Nodes is Store.Nodes over the versions that are not hidden.
func (r FilteredReader) Nodes(at Rev) []Node {
	if r.plain() {
		return r.Store.Nodes(at)
	}
	out := []Node{}
	r.ForEachNode(at, func(n Node) { out = append(out, n) })
	if ViewErr(r.Store) != nil {
		return nil
	}
	return out
}

// ForEachNode is Store.ForEachNode over the versions that are not hidden.
// It is no part of Reader: a reader that has it is asked for it by name.
func (r FilteredReader) ForEachNode(at Rev, fn func(Node)) {
	if r.plain() {
		r.Store.ForEachNode(at, fn)
		return
	}
	s, ok := r.Store.(*Store)
	if !ok {
		r.Store.ForEachNode(at, func(n Node) {
			if !r.dropNode(n) {
				fn(n)
			}
		})
		return
	}
	ids := make([]ID, 0, len(s.nodes))
	for id := range s.nodes {
		ids = append(ids, id)
	}
	slices.Sort(ids)
	for _, id := range ids {
		if n, ok := r.Node(id, at); ok {
			fn(n)
		}
	}
}

// Edges is Store.Edges over the versions that are not hidden.
func (r FilteredReader) Edges(at Rev) []Edge {
	if r.plain() {
		return r.Store.Edges(at)
	}
	if s, ok := r.Store.(*Store); ok {
		return s.pick(s.edgeSlots(), at, nil, r.dropEdge)
	}
	es := r.Store.Edges(at)
	if ViewErr(r.Store) != nil {
		return nil
	}
	return r.filterEdges(es)
}

// EdgesByPred is Store.EdgesByPred over the versions that are not hidden.
func (r FilteredReader) EdgesByPred(at Rev, preds ...Pred) []Edge {
	if r.plain() {
		return r.Store.EdgesByPred(at, preds...)
	}
	es := r.Store.EdgesByPred(at, preds...)
	if ViewErr(r.Store) != nil {
		return nil
	}
	return r.filterEdges(es)
}

// HasNode reports whether the store holds a visible version of id.
func (r FilteredReader) HasNode(id ID) bool {
	if r.plain() {
		return r.Store.HasNode(id)
	}
	if ViewErr(r.Store) != nil || !r.Store.HasNode(id) {
		return false
	}
	if r.DropNode == nil {
		return !r.Held[id]
	}
	if s, ok := r.Store.(*Store); ok {
		slot, exists := s.nodes[id]
		return exists && s.anyNode(slot, func(v Node) bool { return !r.dropNode(v) })
	}
	if l, ok := r.Store.(*Layered); ok {
		if l.Overlay != nil && (FilteredReader{Store: l.Overlay, Held: r.Held, DropNode: r.DropNode, DropEdge: r.DropEdge}).HasNode(id) {
			return true
		}
		return l.Base != nil && (FilteredReader{Store: l.Base, Held: r.Held, DropNode: r.DropNode, DropEdge: r.DropEdge}).HasNode(id)
	}
	return slices.Contains(r.Store.NodeIDs(func(v Node) bool { return v.ID == id && !r.dropNode(v) }), id)
}

// NodeIDs is Store.NodeIDs over the versions that are not hidden. Like the
// store's, it asks DropNode and keep of each version without its Attrs.
func (r FilteredReader) NodeIDs(keep func(Node) bool) []ID {
	if r.plain() {
		return r.Store.NodeIDs(keep)
	}
	return r.Store.NodeIDs(func(v Node) bool { return !r.dropNode(v) && keep(v) })
}
