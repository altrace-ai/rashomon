package graph

import (
	"encoding/binary"
	"slices"
	"sort"
)

func (r *RidxReader) admits(at Rev) bool {
	return at.Admits(RevCommit(r.commit))
}

func (r *RidxReader) predIndex(p Pred) (uint8, bool) {
	i, ok := slices.BinarySearch(r.preds, p)
	if !ok {
		return 0, false
	}
	return uint8(i), true
}

func (r *RidxReader) predMask(preds []Pred) ([]bool, bool) {
	if len(preds) == 0 {
		return nil, true
	}
	keep := make([]bool, len(r.preds))
	any := false
	for _, p := range preds {
		if idx, ok := r.predIndex(p); ok {
			keep[idx] = true
			any = true
		}
	}
	return keep, any
}

// Node returns id's node at rev, false when absent, retracted, or rev differs.
func (r *RidxReader) Node(id ID, at Rev) (Node, bool) {
	var out Node
	var ok bool
	if !r.guardRead(func() {
		if !r.admits(at) {
			return
		}
		ord, found := r.lookupOrd(string(id))
		if !found {
			return
		}
		n, exists := r.unpackNode(ord, true)
		if exists && n.Status != Retracted {
			out, ok = n, true
		}
	}) {
		return Node{}, false
	}
	return out, ok
}

// HasNode reports whether the index holds a node version for id.
func (r *RidxReader) HasNode(id ID) bool {
	var ok bool
	if !r.guardRead(func() {
		ord, found := r.lookupOrd(string(id))
		if !found {
			return
		}
		mIdx := binary.LittleEndian.Uint32(r.nodeMeta[uint64(ord)*4:])
		ok = mIdx != ridxAbsentMeta
	}) {
		return false
	}
	return ok
}

// Out returns outgoing edges from id at rev matching preds, sorted by edgeLess.
func (r *RidxReader) Out(id ID, at Rev, preds ...Pred) []Edge {
	var out []Edge
	if !r.guardRead(func() {
		if !r.admits(at) {
			return
		}
		ord, found := r.lookupOrd(string(id))
		if !found {
			return
		}
		keep, any := r.predMask(preds)
		if !any {
			return
		}
		off := uint64(ord) * 4
		lo := binary.LittleEndian.Uint32(r.outHead[off:])
		hi := binary.LittleEndian.Uint32(r.outHead[off+4:])
		for eOrd := lo; eOrd < hi; eOrd++ {
			if keep != nil && !keep[r.edgePred[eOrd]] {
				continue
			}
			if e := r.unpackEdge(eOrd); e.Status != Retracted {
				out = append(out, e)
			}
		}
	}) {
		return nil
	}
	return out
}

// In returns incoming edges into id at rev matching preds, sorted by edgeLess.
func (r *RidxReader) In(id ID, at Rev, preds ...Pred) []Edge {
	var out []Edge
	if !r.guardRead(func() {
		if !r.admits(at) {
			return
		}
		ord, found := r.lookupOrd(string(id))
		if !found {
			return
		}
		keep, any := r.predMask(preds)
		if !any {
			return
		}
		off := uint64(ord) * 4
		lo := binary.LittleEndian.Uint32(r.inHead[off:])
		hi := binary.LittleEndian.Uint32(r.inHead[off+4:])
		for idx := lo; idx < hi; idx++ {
			eOrd := binary.LittleEndian.Uint32(r.inOrd[uint64(idx)*4:])
			if keep != nil && !keep[r.edgePred[eOrd]] {
				continue
			}
			if e := r.unpackEdge(eOrd); e.Status != Retracted {
				out = append(out, e)
			}
		}
	}) {
		return nil
	}
	return out
}

// Edge returns (src, pred, dst) at rev, false when absent or retracted.
func (r *RidxReader) Edge(src ID, pred Pred, dst ID, at Rev) (Edge, bool) {
	var out Edge
	var ok bool
	if !r.guardRead(func() {
		if !r.admits(at) {
			return
		}
		srcOrd, ok1 := r.lookupOrd(string(src))
		if !ok1 {
			return
		}
		dstOrd, ok2 := r.lookupOrd(string(dst))
		if !ok2 {
			return
		}
		predIdx, ok3 := r.predIndex(pred)
		if !ok3 {
			return
		}
		off := uint64(srcOrd) * 4
		lo := binary.LittleEndian.Uint32(r.outHead[off:])
		hi := binary.LittleEndian.Uint32(r.outHead[off+4:])
		pos := sort.Search(int(hi-lo), func(i int) bool {
			eOrd := lo + uint32(i)
			p := r.edgePred[eOrd]
			if p != predIdx {
				return p >= predIdx
			}
			return binary.LittleEndian.Uint32(r.edgeDst[uint64(eOrd)*4:]) >= dstOrd
		})
		eOrd := lo + uint32(pos)
		if eOrd >= hi || r.edgePred[eOrd] != predIdx || binary.LittleEndian.Uint32(r.edgeDst[uint64(eOrd)*4:]) != dstOrd {
			return
		}
		if e := r.unpackEdge(eOrd); e.Status != Retracted {
			out, ok = e, true
		}
	}) {
		return Edge{}, false
	}
	return out, ok
}

// ForEachNode calls fn with every node asserted at rev, ordered by ID.
func (r *RidxReader) ForEachNode(at Rev, fn func(Node)) {
	if !r.admits(at) || r.hdrBin.NodeCount == 0 {
		return
	}
	const batch = 256
	var buf [batch]Node
	for start := uint32(0); start < r.hdrBin.NodeCount; start += batch {
		nRead := 0
		end := min(start+batch, r.hdrBin.NodeCount)
		if !r.guardRead(func() {
			for ord := start; ord < end; ord++ {
				if n, exists := r.unpackNode(ord, true); exists && n.Status != Retracted {
					buf[nRead] = n
					nRead++
				}
			}
		}) {
			return
		}
		for i := 0; i < nRead; i++ {
			fn(buf[i])
			buf[i] = Node{}
		}
	}
}

// Nodes returns every node asserted at rev, ordered by ID.
func (r *RidxReader) Nodes(at Rev) []Node {
	var out []Node
	if !r.guardRead(func() {
		if !r.admits(at) {
			return
		}
		out = make([]Node, 0, r.hdrBin.NodeCount)
		for ord := uint32(0); ord < r.hdrBin.NodeCount; ord++ {
			if n, exists := r.unpackNode(ord, true); exists && n.Status != Retracted {
				out = append(out, n)
			}
		}
	}) {
		return nil
	}
	return out
}

// Edges returns every edge asserted at rev, ordered by edgeLess.
func (r *RidxReader) Edges(at Rev) []Edge {
	return r.EdgesByPred(at)
}

// EdgesByPred returns edges matching preds (all when empty) at rev, ordered by edgeLess.
func (r *RidxReader) EdgesByPred(at Rev, preds ...Pred) []Edge {
	var out []Edge
	if !r.guardRead(func() {
		if !r.admits(at) {
			return
		}
		keep, any := r.predMask(preds)
		if !any {
			return
		}
		for eOrd := uint32(0); eOrd < r.hdrBin.EdgeCount; eOrd++ {
			if keep != nil && !keep[r.edgePred[eOrd]] {
				continue
			}
			if e := r.unpackEdge(eOrd); e.Status != Retracted {
				out = append(out, e)
			}
		}
	}) {
		return nil
	}
	return out
}

// NodeIDs returns every sorted ID with a version keep reports (asked without Attrs).
func (r *RidxReader) NodeIDs(keep func(Node) bool) []ID {
	if r.hdrBin.NodeCount == 0 {
		return nil
	}
	const batch = 256
	var buf [batch]Node
	var out []ID
	for start := uint32(0); start < r.hdrBin.NodeCount; start += batch {
		nRead := 0
		end := min(start+batch, r.hdrBin.NodeCount)
		if !r.guardRead(func() {
			for ord := start; ord < end; ord++ {
				if n, exists := r.unpackNode(ord, false); exists {
					buf[nRead] = n
					nRead++
				}
			}
		}) {
			return nil
		}
		for i := 0; i < nRead; i++ {
			if keep(buf[i]) {
				out = append(out, buf[i].ID)
			}
			buf[i] = Node{}
		}
	}
	return out
}
