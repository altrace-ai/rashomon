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
		mIdx := binary.LittleEndian.Uint32(r.nodeMeta[ord*4:])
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
		lo := binary.LittleEndian.Uint32(r.outHead[ord*4:])
		hi := binary.LittleEndian.Uint32(r.outHead[ord*4+4:])
		if lo > hi || hi > r.hdrBin.EdgeCount {
			panic(errRidxCorrupt)
		}
		for eOrd := lo; eOrd < hi; eOrd++ {
			if binary.LittleEndian.Uint32(r.edgeSrc[uint64(eOrd)*4:]) != ord || int(r.edgePred[eOrd]) >= len(r.preds) {
				panic(errRidxCorrupt)
			}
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
		lo := binary.LittleEndian.Uint32(r.inHead[ord*4:])
		hi := binary.LittleEndian.Uint32(r.inHead[ord*4+4:])
		if lo > hi || hi > r.hdrBin.EdgeCount {
			panic(errRidxCorrupt)
		}
		for idx := lo; idx < hi; idx++ {
			eOrd := binary.LittleEndian.Uint32(r.inOrd[idx*4:])
			if eOrd >= r.hdrBin.EdgeCount || binary.LittleEndian.Uint32(r.edgeDst[uint64(eOrd)*4:]) != ord || int(r.edgePred[eOrd]) >= len(r.preds) {
				panic(errRidxCorrupt)
			}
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
		lo := binary.LittleEndian.Uint32(r.outHead[srcOrd*4:])
		hi := binary.LittleEndian.Uint32(r.outHead[srcOrd*4+4:])
		pos := sort.Search(int(hi-lo), func(i int) bool {
			eOrd := lo + uint32(i)
			p := r.edgePred[eOrd]
			if p != predIdx {
				return p >= predIdx
			}
			return binary.LittleEndian.Uint32(r.edgeDst[eOrd*4:]) >= dstOrd
		})
		eOrd := lo + uint32(pos)
		if eOrd >= hi || r.edgePred[eOrd] != predIdx || binary.LittleEndian.Uint32(r.edgeDst[eOrd*4:]) != dstOrd {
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

const ridxScanChunk = 256

// ForEachNode calls fn with every node asserted at rev, ordered by ID.
// Nodes are decoded in bounded batches under the reader lock and fault guard;
// fn runs outside both so caller panics propagate and re-entrant reads never
// deadlock with Close.
func (r *RidxReader) ForEachNode(at Rev, fn func(Node)) {
	var total uint32
	var admitted bool
	if !r.guardRead(func() {
		if r.admits(at) {
			admitted = true
			total = r.hdrBin.NodeCount
		}
	}) || !admitted {
		return
	}
	buf := make([]Node, 0, min(int(total), ridxScanChunk))
	for base := uint32(0); base < total; base += ridxScanChunk {
		end := min(total, base+ridxScanChunk)
		buf = buf[:0]
		if !r.guardRead(func() {
			for ord := base; ord < end; ord++ {
				if n, exists := r.unpackNode(ord, true); exists && n.Status != Retracted {
					buf = append(buf, n)
				}
			}
		}) {
			return
		}
		for i := range buf {
			fn(buf[i])
		}
	}
}

// ForEachNodeLookup calls fn with every node asserted at rev without allocating
// an Attrs map per node; attr looks up attribute values directly from the index.
func (r *RidxReader) ForEachNodeLookup(at Rev, fn func(Node, func(string) string)) {
	var total uint32
	var admitted bool
	if !r.guardRead(func() {
		if r.admits(at) {
			admitted = true
			total = r.hdrBin.NodeCount
		}
	}) || !admitted {
		return
	}
	type pair struct {
		n   Node
		ord uint32
	}
	buf := make([]pair, 0, min(int(total), ridxScanChunk))
	var curOrd uint32
	lookup := func(key string) string {
		var val string
		r.guardRead(func() { val = r.nodeAttrAt(curOrd, key) })
		return val
	}
	for base := uint32(0); base < total; base += ridxScanChunk {
		end := min(total, base+ridxScanChunk)
		buf = buf[:0]
		if !r.guardRead(func() {
			for ord := base; ord < end; ord++ {
				if n, exists := r.unpackNode(ord, false); exists && n.Status != Retracted {
					buf = append(buf, pair{n: n, ord: ord})
				}
			}
		}) {
			return
		}
		for i := range buf {
			curOrd = buf[i].ord
			fn(buf[i].n, lookup)
		}
	}
}

func (r *RidxReader) nodeAttrAt(ord uint32, key string) string {
	if ord >= r.hdrBin.NodeCount {
		panic(errRidxCorrupt)
	}
	lo := binary.LittleEndian.Uint32(r.nodeAttr[uint64(ord)*4:])
	hi := binary.LittleEndian.Uint32(r.nodeAttr[uint64(ord)*4+4:])
	if hi < lo || hi > r.apCount || hi-lo > ridxMaxAttrsPerRecord {
		panic(errRidxCorrupt)
	}
	for i := lo; i < hi; i++ {
		if int(i) < len(r.decodedAttrs) {
			if r.decodedAttrs[i].k == key {
				return r.decodedAttrs[i].v
			}
			continue
		}
		if r.checkedStrAt(binary.LittleEndian.Uint32(r.attrPairs[uint64(i)*8:]), 0) == key {
			return r.checkedStrAt(binary.LittleEndian.Uint32(r.attrPairs[uint64(i)*8+4:]), 0)
		}
	}
	return ""
}

// FirstInSrc returns the alphabetically smallest Src among live incoming edges
// of pred into id at rev without allocating an Edge slice.
func (r *RidxReader) FirstInSrc(id ID, at Rev, pred Pred) (ID, bool) {
	return r.firstInSrcFiltered(id, at, pred, nil, nil)
}

func (r *RidxReader) firstInSrcFiltered(id ID, at Rev, pred Pred, dropNode func(Node) bool, dropEdge func(Edge) bool) (ID, bool) {
	var best ID
	var found bool
	if !r.guardRead(func() {
		if !r.admits(at) {
			return
		}
		ord, ok1 := r.lookupOrd(string(id))
		pIdx, ok2 := r.predIndex(pred)
		if !ok1 || !ok2 {
			return
		}
		if dropNode != nil {
			if dstN, exists := r.unpackNode(ord, false); !exists || dropNode(dstN) {
				return
			}
		}
		lo := binary.LittleEndian.Uint32(r.inHead[ord*4:])
		hi := binary.LittleEndian.Uint32(r.inHead[ord*4+4:])
		if lo > hi || hi > r.hdrBin.EdgeCount {
			panic(errRidxCorrupt)
		}
		bestOrd := ^uint32(0)
		for idx := lo; idx < hi; idx++ {
			eOrd := binary.LittleEndian.Uint32(r.inOrd[idx*4:])
			if eOrd >= r.hdrBin.EdgeCount || binary.LittleEndian.Uint32(r.edgeDst[uint64(eOrd)*4:]) != ord || int(r.edgePred[eOrd]) >= len(r.preds) {
				panic(errRidxCorrupt)
			}
			if r.edgePred[eOrd] != pIdx {
				continue
			}
			srcOrd := binary.LittleEndian.Uint32(r.edgeSrc[uint64(eOrd)*4:])
			if srcOrd >= bestOrd {
				continue
			}
			e := r.unpackEdge(eOrd)
			if e.Status == Retracted || (dropEdge != nil && dropEdge(e)) {
				continue
			}
			if dropNode != nil {
				if srcN, exists := r.unpackNode(srcOrd, false); !exists || dropNode(srcN) {
					continue
				}
			}
			bestOrd, best, found = srcOrd, e.Src, true
		}
	}) {
		return "", false
	}
	return best, found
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
// keep runs outside the reader lock and fault guard so caller panics propagate
// and re-entrant reads never deadlock with Close.
func (r *RidxReader) NodeIDs(keep func(Node) bool) []ID {
	var total uint32
	if !r.guardRead(func() {
		total = r.hdrBin.NodeCount
	}) || total == 0 {
		return nil
	}
	var out []ID
	buf := make([]Node, 0, min(int(total), ridxScanChunk))
	for base := uint32(0); base < total; base += ridxScanChunk {
		end := min(total, base+ridxScanChunk)
		buf = buf[:0]
		if !r.guardRead(func() {
			for ord := base; ord < end; ord++ {
				if n, exists := r.unpackNode(ord, false); exists {
					buf = append(buf, n)
				}
			}
		}) {
			return nil
		}
		for i := range buf {
			if keep(buf[i]) {
				out = append(out, buf[i].ID)
			}
		}
	}
	return out
}

func (r FilteredReader) hasVisibleNode(v View, id ID) bool {
	if v == nil || ViewErr(v) != nil {
		return false
	}
	switch x := v.(type) {
	case *Store:
		slot, ok := x.nodes[id]
		if !ok {
			return false
		}
		return x.anyNode(slot, func(n Node) bool { return !r.dropNode(n) })
	case *RidxReader:
		return x.hasNodeMatching(id, r.dropNode)
	case *Layered:
		if x.Overlay != nil && r.hasVisibleNode(x.Overlay, id) {
			return true
		}
		return r.hasVisibleNode(x.Base, id)
	default:
		if !v.HasNode(id) {
			return false
		}
		return slices.Contains(v.NodeIDs(func(n Node) bool { return n.ID == id && !r.dropNode(n) }), id)
	}
}
