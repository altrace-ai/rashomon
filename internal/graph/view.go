package graph

import (
	"cmp"
	"io"
	"slices"
)

// View is the full read interface implemented by *Store, *RidxReader,
// FilteredReader, and *Layered. Builders keep *Store; read-only callers take View.
type View interface {
	Reader
	ForEachNode(at Rev, fn func(Node))
	EdgesByPred(at Rev, preds ...Pred) []Edge
	HasNode(id ID) bool
}

var _ View = (*Store)(nil)
var _ View = FilteredReader{}
var _ View = (*Layered)(nil)

// CloseView closes v if it holds an underlying OS resource (such as *RidxReader
// or *Layered wrapping one). No-op for *Store or nil.
func CloseView(v View) error {
	if c, ok := v.(io.Closer); ok {
		return c.Close()
	}
	return nil
}

// ViewErr returns any sticky read/fault error recorded on v (such as an mmap
// fault on *RidxReader, *Layered, or FilteredReader).
func ViewErr(v View) error {
	if e, ok := v.(interface{ Err() error }); ok {
		return e.Err()
	}
	return nil
}

// Layered overlays an in-memory *Store (typically holding session overlays)
// over a read-only Base View (such as *RidxReader). For any node or edge with
// an admitted version in Overlay at the requested revision (including
// retractions), Overlay's latest admitted version wins; otherwise Base is read.
type Layered struct {
	Base    View
	Overlay *Store
}

// Err returns any sticky fault/read error from Base.
func (l *Layered) Err() error {
	if l == nil {
		return nil
	}
	return ViewErr(l.Base)
}

// Close closes Base if it implements io.Closer.
func (l *Layered) Close() error {
	if l == nil {
		return nil
	}
	return CloseView(l.Base)
}

func (l *Layered) overlayNodeAt(id ID, at Rev) (n Node, retracted, found bool) {
	if l.Overlay == nil {
		return Node{}, false, false
	}
	slot, ok := l.Overlay.nodes[id]
	if !ok {
		return Node{}, false, false
	}
	best := l.Overlay.latestNode(slot, at)
	if best == nil {
		return Node{}, false, false
	}
	if l.Overlay.nodeMetas[best.meta].Status == Retracted {
		return Node{}, true, true
	}
	return l.Overlay.unpackNode(*best), false, true
}

// Node returns id's latest admitted version, giving Overlay priority over Base
// (including retractions).
func (l *Layered) Node(id ID, at Rev) (Node, bool) {
	if n, ret, found := l.overlayNodeAt(id, at); found {
		if ret {
			return Node{}, false
		}
		return n, true
	}
	if l.Base != nil {
		return l.Base.Node(id, at)
	}
	return Node{}, false
}

// Edge returns (src, pred, dst)'s latest admitted version, giving Overlay priority.
func (l *Layered) Edge(src ID, pred Pred, dst ID, at Rev) (Edge, bool) {
	if l.Overlay != nil {
		if slot, ok := l.Overlay.edgeSlot(src, pred, dst); ok {
			if e, ret, found := l.Overlay.edgeStatusAtRev(slot, at); found {
				if ret {
					return Edge{}, false
				}
				return e, true
			}
		}
	}
	if l.Base != nil {
		return l.Base.Edge(src, pred, dst, at)
	}
	return Edge{}, false
}

// Out returns outgoing edges from id at rev matching preds, merging Overlay over Base.
func (l *Layered) Out(id ID, at Rev, preds ...Pred) []Edge {
	var base []Edge
	if l.Base != nil {
		base = l.Base.Out(id, at, preds...)
		if ViewErr(l.Base) != nil {
			return nil
		}
	}
	if l.Overlay == nil {
		return base
	}
	return l.mergeChain(base, l.Overlay.linksOf(id).headOut, true, at, preds)
}

// In returns incoming edges to id at rev matching preds, merging Overlay over Base.
func (l *Layered) In(id ID, at Rev, preds ...Pred) []Edge {
	var base []Edge
	if l.Base != nil {
		base = l.Base.In(id, at, preds...)
		if ViewErr(l.Base) != nil {
			return nil
		}
	}
	if l.Overlay == nil {
		return base
	}
	return l.mergeChain(base, l.Overlay.linksOf(id).headIn, false, at, preds)
}

type layeredEdgeEntry struct {
	edge      Edge
	retracted bool
}

func (l *Layered) mergeChain(base []Edge, head int32, outDir bool, at Rev, preds []Pred) []Edge {
	if head == 0 {
		return base
	}
	var ov map[edgeTuple]layeredEdgeEntry
	for cur := head; cur != 0; {
		slot := cur - 1
		first := l.Overlay.edgeAt(slot)
		if outDir {
			cur = first.nextOut
		} else {
			cur = first.nextIn
		}
		if first.meta < 0 || !wanted(l.Overlay.preds[first.pred], preds) {
			continue
		}
		e, ret, found := l.Overlay.edgeStatusAtRev(slot, at)
		if !found {
			continue
		}
		if ov == nil {
			ov = map[edgeTuple]layeredEdgeEntry{}
		}
		k := edgeTuple{src: l.Overlay.nodeAt(first.src).ID, pred: l.Overlay.preds[first.pred], dst: l.Overlay.nodeAt(first.dst).ID}
		ov[k] = layeredEdgeEntry{edge: e, retracted: ret}
	}
	return mergeEdgeSlices(base, ov)
}

type edgeTuple struct {
	src  ID
	pred Pred
	dst  ID
}

func mergeEdgeSlices(base []Edge, ov map[edgeTuple]layeredEdgeEntry) []Edge {
	if len(ov) == 0 {
		return base
	}
	out := make([]Edge, 0, len(base)+len(ov))
	for _, e := range base {
		if _, overridden := ov[edgeTuple{src: e.Src, pred: e.Pred, dst: e.Dst}]; !overridden {
			out = append(out, e)
		}
	}
	for _, entry := range ov {
		if !entry.retracted {
			out = append(out, entry.edge)
		}
	}
	slices.SortFunc(out, compareEdges)
	return out
}

func compareEdges(a, b Edge) int {
	switch {
	case edgeLess(a, b):
		return -1
	case edgeLess(b, a):
		return 1
	}
	return 0
}

type layeredNodeEntry struct {
	id        ID
	node      Node
	retracted bool
}

// ForEachNode calls fn with every node asserted at rev in sorted ID order.
func (l *Layered) ForEachNode(at Rev, fn func(Node)) {
	if l.Overlay == nil {
		if l.Base != nil {
			l.Base.ForEachNode(at, fn)
		}
		return
	}
	var ov []layeredNodeEntry
	for slot := range l.Overlay.nodeCount {
		best := l.Overlay.latestNode(slot, at)
		if best == nil {
			continue
		}
		id := l.Overlay.nodeAt(slot).ID
		if l.Overlay.nodeMetas[best.meta].Status == Retracted {
			ov = append(ov, layeredNodeEntry{id: id, retracted: true})
		} else {
			ov = append(ov, layeredNodeEntry{id: id, node: l.Overlay.unpackNode(*best)})
		}
	}
	if len(ov) == 0 {
		if l.Base != nil {
			l.Base.ForEachNode(at, fn)
		}
		return
	}
	slices.SortFunc(ov, func(a, b layeredNodeEntry) int { return cmp.Compare(a.id, b.id) })
	idx := 0
	if l.Base != nil {
		l.Base.ForEachNode(at, func(bn Node) {
			for idx < len(ov) && ov[idx].id < bn.ID {
				if !ov[idx].retracted {
					fn(ov[idx].node)
				}
				idx++
			}
			if idx < len(ov) && ov[idx].id == bn.ID {
				if !ov[idx].retracted {
					fn(ov[idx].node)
				}
				idx++
				return
			}
			fn(bn)
		})
		if ViewErr(l.Base) != nil {
			return
		}
	}
	for ; idx < len(ov); idx++ {
		if !ov[idx].retracted {
			fn(ov[idx].node)
		}
	}
}

// Nodes returns every node asserted at rev in sorted ID order.
func (l *Layered) Nodes(at Rev) []Node {
	var out []Node
	l.ForEachNode(at, func(n Node) { out = append(out, n) })
	if ViewErr(l.Base) != nil {
		return nil
	}
	return out
}

// Edges returns every edge asserted at rev in edgeLess order.
func (l *Layered) Edges(at Rev) []Edge {
	return l.EdgesByPred(at)
}

// EdgesByPred returns edges matching preds (all when preds is empty) at rev.
func (l *Layered) EdgesByPred(at Rev, preds ...Pred) []Edge {
	var base []Edge
	if l.Base != nil {
		base = l.Base.EdgesByPred(at, preds...)
		if ViewErr(l.Base) != nil {
			return nil
		}
	}
	if l.Overlay == nil {
		return base
	}
	var ov map[edgeTuple]layeredEdgeEntry
	for slot := range l.Overlay.edgeCount {
		first := l.Overlay.edgeAt(slot)
		if first.meta < 0 || !wanted(l.Overlay.preds[first.pred], preds) {
			continue
		}
		e, ret, found := l.Overlay.edgeStatusAtRev(slot, at)
		if !found {
			continue
		}
		if ov == nil {
			ov = map[edgeTuple]layeredEdgeEntry{}
		}
		k := edgeTuple{src: l.Overlay.nodeAt(first.src).ID, pred: l.Overlay.preds[first.pred], dst: l.Overlay.nodeAt(first.dst).ID}
		ov[k] = layeredEdgeEntry{edge: e, retracted: ret}
	}
	return mergeEdgeSlices(base, ov)
}

// HasNode reports whether either Overlay or Base holds a version of id.
func (l *Layered) HasNode(id ID) bool {
	return (l.Overlay != nil && l.Overlay.HasNode(id)) || (l.Base != nil && l.Base.HasNode(id))
}

// NodeIDs returns every sorted ID with a version matching keep.
func (l *Layered) NodeIDs(keep func(Node) bool) []ID {
	var ids []ID
	if l.Base != nil {
		ids = append(ids, l.Base.NodeIDs(keep)...)
		if ViewErr(l.Base) != nil {
			return nil
		}
	}
	if l.Overlay != nil {
		ids = append(ids, l.Overlay.NodeIDs(keep)...)
	}
	slices.Sort(ids)
	return slices.Compact(ids)
}
