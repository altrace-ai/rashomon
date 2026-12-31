package graph

import "slices"

const (
	attrChunkBytes   = 64 << 10
	attrInternMaxLen = 80
	attrInternCap    = 8192
	bigEdgeThreshold = 64
)

// links is the 1-based head and tail slots of the outgoing and incoming edge
// chains for the node at one slot (0 means empty), plus outLen for promoting
// high-degree nodes into bigEdges.
type links struct {
	headOut, tailOut int32
	headIn, tailIn   int32
	outLen           int32
}

// Seal freezes any buffered attribute bytes into an immutable string chunk and
// releases the build-time scratch buffer and short-string intern table before
// the store is shared across concurrent readers.
func (s *Store) Seal() {
	if len(s.attrBuf) > 0 {
		s.attrChunks[s.attrBufChunk] = string(s.attrBuf)
		s.attrBuf = nil
	}
	s.attrShort = nil
	s.attrKeys = slices.Clip(s.attrKeys)
	s.attrSpans = slices.Clip(s.attrSpans)
	s.attrChunks = slices.Clip(s.attrChunks)
}

func (s *Store) attrValAt(off, pairs uint32, want string) string {
	if pairs == 0 {
		return ""
	}
	keys := s.attrKeys[off : off+pairs]
	spans := s.attrSpans[off : off+pairs]
	for i, k := range keys {
		if s.attrKeyNames[k] != want {
			continue
		}
		span := spans[i]
		length := uint32(span & 0x3ffffff)
		if length == 0 {
			return ""
		}
		chunk := uint32(span >> 42)
		start := uint32((span >> 26) & 0xffff)
		if chunkStr := s.attrChunks[chunk]; chunkStr != "" {
			return chunkStr[start : start+length]
		}
		return string(s.attrBuf[start : start+length])
	}
	return ""
}

// ForEachNodeLookup visits every node asserted at rev in ID order without
// allocating an Attrs map per node; attr looks up an attribute value directly
// from the store's packed attribute slabs.
func (s *Store) ForEachNodeLookup(at Rev, fn func(n Node, attr func(string) string)) {
	var cur storedNode
	lookup := func(key string) string { return s.attrValAt(cur.attrOff, cur.attrPairs, key) }
	for _, v := range s.liveNodes(at) {
		cur = *v
		fn(s.peekNodeNoAttrs(cur), lookup)
	}
}

// FirstInSrc returns the alphabetically smallest Src among live incoming edges
// of pred into id at rev without unpacking or allocating an Edge slice.
func (s *Store) FirstInSrc(id ID, at Rev, pred Pred) (ID, bool) {
	want, ok := s.predAt[pred]
	if !ok {
		return "", false
	}
	var best ID
	found := false
	for cur := s.linksOf(id).headIn; cur != 0; {
		slot := cur - 1
		first := s.edgeAt(slot)
		cur = first.nextIn
		if first.meta < 0 || first.pred != want || !s.edgeLiveAtRev(slot, at) {
			continue
		}
		src := s.nodeAt(first.src).ID
		if !found || src < best {
			best, found = src, true
		}
	}
	return best, found
}

func (s *Store) edgeLiveAtRev(slot int32, at Rev) bool {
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
	return best != nil && s.edgeMetas[best.meta].Status != Retracted
}

// ForEachNodeLookup is Store.ForEachNodeLookup over visible versions.
func (r FilteredReader) ForEachNodeLookup(at Rev, fn func(n Node, attr func(string) string)) {
	if r.plain() {
		if lk, ok := r.Store.(interface {
			ForEachNodeLookup(Rev, func(Node, func(string) string))
		}); ok {
			lk.ForEachNodeLookup(at, fn)
			return
		}
	}
	if rx, ok := r.Store.(*RidxReader); ok {
		rx.ForEachNodeLookup(at, func(n Node, attr func(string) string) {
			if !r.dropNode(n) {
				fn(n, attr)
			}
		})
		return
	}
	if r.DropNode == nil {
		if lk, ok := r.Store.(interface {
			ForEachNodeLookup(Rev, func(Node, func(string) string))
		}); ok {
			lk.ForEachNodeLookup(at, fn)
			return
		}
	}
	r.ForEachNode(at, func(n Node) {
		fn(n, func(k string) string { return n.Attrs[k] })
	})
}

// FirstInSrc returns the smallest Src among visible incoming edges of pred into id.
func (r FilteredReader) FirstInSrc(id ID, at Rev, pred Pred) (ID, bool) {
	if r.plain() {
		if fi, ok := r.Store.(interface {
			FirstInSrc(ID, Rev, Pred) (ID, bool)
		}); ok {
			return fi.FirstInSrc(id, at, pred)
		}
	}
	if rx, ok := r.Store.(*RidxReader); ok {
		return rx.firstInSrcFiltered(id, at, pred, r.DropNode, r.DropEdge)
	}
	for _, e := range r.In(id, at, pred) {
		return e.Src, true
	}
	return "", false
}

func (s *Store) attrKeyOf(k string) uint16 {
	for i, name := range s.attrKeyNames {
		if name == k {
			return uint16(i)
		}
	}
	i := uint16(len(s.attrKeyNames))
	s.attrKeyNames = append(s.attrKeyNames, k)
	return i
}

func (s *Store) putAttrVal(v string) uint64 {
	if len(v) == 0 {
		return 0
	}
	if len(v) <= attrInternMaxLen && s.attrShort != nil {
		if span, ok := s.attrShort[v]; ok {
			return span
		}
	}
	if len(v) > attrChunkBytes {
		idx := uint32(len(s.attrChunks))
		s.attrChunks = append(s.attrChunks, v)
		return (uint64(idx) << 42) | uint64(len(v))
	}
	if len(s.attrBuf) == 0 && (len(s.attrChunks) == 0 || s.attrChunks[s.attrBufChunk] != "") {
		s.attrBufChunk = uint32(len(s.attrChunks))
		s.attrChunks = append(s.attrChunks, "")
	} else if len(s.attrBuf)+len(v) > attrChunkBytes {
		s.attrChunks[s.attrBufChunk] = string(s.attrBuf)
		s.attrBuf = s.attrBuf[:0]
		s.attrBufChunk = uint32(len(s.attrChunks))
		s.attrChunks = append(s.attrChunks, "")
	}
	off := uint16(len(s.attrBuf))
	s.attrBuf = append(s.attrBuf, v...)
	span := (uint64(s.attrBufChunk) << 42) | (uint64(off) << 26) | uint64(len(v))
	if len(v) <= attrInternMaxLen {
		if s.attrShort == nil {
			s.attrShort = map[string]uint64{}
		}
		if len(s.attrShort) < attrInternCap {
			s.attrShort[v] = span
		}
	}
	return span
}

func (s *Store) putAttrsMap(attrs map[string]string) (off, pairs uint32) {
	if len(attrs) == 0 {
		return 0, 0
	}
	off = uint32(len(s.attrKeys))
	for k, v := range attrs {
		s.attrKeys = append(s.attrKeys, s.attrKeyOf(k))
		s.attrSpans = append(s.attrSpans, s.putAttrVal(v))
	}
	return off, uint32(len(attrs))
}

func (s *Store) putAttrsKV(kv []string) (off, pairs uint32) {
	n := len(kv) / 2
	if n == 0 {
		return 0, 0
	}
	off = uint32(len(s.attrKeys))
	for i := 0; i+1 < len(kv); i += 2 {
		s.attrKeys = append(s.attrKeys, s.attrKeyOf(kv[i]))
		s.attrSpans = append(s.attrSpans, s.putAttrVal(kv[i+1]))
	}
	return off, uint32(n)
}

func (s *Store) unpackAttrs(off, pairs uint32) map[string]string {
	if pairs == 0 {
		return nil
	}
	out := make(map[string]string, pairs)
	keys := s.attrKeys[off : off+pairs]
	spans := s.attrSpans[off : off+pairs]
	for i, k := range keys {
		span := spans[i]
		length := uint32(span & 0x3ffffff)
		if length == 0 {
			out[s.attrKeyNames[k]] = ""
			continue
		}
		chunk := uint32(span >> 42)
		start := uint32((span >> 26) & 0xffff)
		if chunkStr := s.attrChunks[chunk]; chunkStr != "" {
			out[s.attrKeyNames[k]] = chunkStr[start : start+length]
		} else {
			out[s.attrKeyNames[k]] = string(s.attrBuf[start : start+length])
		}
	}
	return out
}

func (s *Store) findEdgeKey(k edgeKey) (int32, bool) {
	from := s.linkAt(k.src)
	if from.outLen >= bigEdgeThreshold {
		slot, ok := s.bigEdges[k]
		return slot, ok
	}
	for cur := from.headOut; cur != 0; {
		slot := cur - 1
		e := s.edgeAt(slot)
		if e.pred == k.pred && e.dst == k.dst {
			return slot, true
		}
		cur = e.nextOut
	}
	return 0, false
}

func (s *Store) linkEdge(slot int32, k edgeKey) {
	raw := slot + 1
	from := s.linkAt(k.src)
	if from.tailOut == 0 {
		from.headOut, from.tailOut = raw, raw
	} else {
		s.edgeAt(from.tailOut - 1).nextOut = raw
		from.tailOut = raw
	}
	from.outLen++
	if from.outLen == bigEdgeThreshold {
		if s.bigEdges == nil {
			s.bigEdges = map[edgeKey]int32{}
		}
		for cur := from.headOut; cur != 0; {
			es := cur - 1
			ee := s.edgeAt(es)
			s.bigEdges[ee.edgeKey] = es
			cur = ee.nextOut
		}
	} else if from.outLen > bigEdgeThreshold {
		s.bigEdges[k] = slot
	}

	to := s.linkAt(k.dst)
	if to.tailIn == 0 {
		to.headIn, to.tailIn = raw, raw
	} else {
		s.edgeAt(to.tailIn - 1).nextIn = raw
		to.tailIn = raw
	}
}

func (s *Store) unlinkEdge(slot int32, k edgeKey) {
	raw := slot + 1
	from := s.linkAt(k.src)
	var prevOut int32
	for cur := from.headOut; cur != 0; {
		e := s.edgeAt(cur - 1)
		next := e.nextOut
		if cur == raw {
			if prevOut == 0 {
				from.headOut = next
			} else {
				s.edgeAt(prevOut - 1).nextOut = next
			}
			if from.tailOut == raw {
				from.tailOut = prevOut
			}
			e.nextOut = 0
			from.outLen--
			break
		}
		prevOut, cur = cur, next
	}
	if s.bigEdges != nil {
		delete(s.bigEdges, k)
	}

	to := s.linkAt(k.dst)
	var prevIn int32
	for cur := to.headIn; cur != 0; {
		e := s.edgeAt(cur - 1)
		next := e.nextIn
		if cur == raw {
			if prevIn == 0 {
				to.headIn = next
			} else {
				s.edgeAt(prevIn - 1).nextIn = next
			}
			if to.tailIn == raw {
				to.tailIn = prevIn
			}
			e.nextIn = 0
			break
		}
		prevIn, cur = cur, next
	}
}
