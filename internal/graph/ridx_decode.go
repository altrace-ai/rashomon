package graph

import (
	"encoding/binary"
	"math"
	"os"
	"slices"

	"github.com/altrace-ai/rashomon/v2/internal/regfile"
)

// OpenRidxLazy is OpenRidx without the upfront caches, for a caller that makes
// a few point reads (Node, In, Out, StratumOf) and closes: each read decodes
// what it returns from the mapping. The checks and the errors are OpenRidx's.
// The intern maps stay empty and are only ever read after the open, so
// concurrent reads are safe. A scan of the whole graph decodes every repeated
// string again; OpenRidx is the reader for that.
func OpenRidxLazy(path string, maxBytes int64) (*RidxReader, error) {
	if maxBytes <= 0 {
		maxBytes = MaxRidxFileBytes
	}
	f, err := regfile.Open(path)
	if err != nil {
		return nil, err
	}
	r, err := mapRidxLazy(f, maxBytes)
	if err != nil {
		_ = f.Close()
		return nil, err
	}
	if err := guardFaultErr(r.initLazy); err != nil {
		_ = r.Close()
		return nil, err
	}
	return r, nil
}

// mapRidxLazy maps f, refusing a file over maxBytes. On an error f is still
// the caller's to close; on success the reader owns it.
func mapRidxLazy(f *os.File, maxBytes int64) (*RidxReader, error) {
	fi, err := f.Stat()
	if err != nil {
		return nil, err
	}
	if fi.Size() > maxBytes {
		return nil, &regfile.OverCapError{Size: fi.Size(), Max: maxBytes}
	}
	data, unmap, err := mmapRidxFile(f, fi.Size())
	if err != nil {
		return nil, err
	}
	return &RidxReader{
		file: f, unmap: unmap, data: data,
		strIntern: make(map[uint32]string), evIntern: make(map[uint64][]string),
	}, nil
}

// initLazy is init's validation with no cache built after it.
func (r *RidxReader) initLazy() error {
	h, err := decodeRidxHeader(r.data)
	if err != nil {
		return err
	}
	if uint64(len(r.data)) != h.FileSize || h.NodeCount >= ridxMaxCount || h.EdgeCount >= ridxMaxCount {
		return errRidxCorrupt
	}
	r.hdrBin = h
	secs, err := parseSectionTable(r.data, h)
	if err != nil {
		return err
	}
	if err := r.bindSections(secs); err != nil {
		return err
	}
	return r.validateTables()
}

func (r *RidxReader) lookupOrd(key string) (uint32, bool) {
	if r.hdrBin.NodeCount == 0 || !xor8Contains(r.xorSeed, r.xorBlock, r.xorFps, key) {
		return 0, false
	}
	ord, ok := chdLookup(r.chdSeed, r.chdBkt, r.hdrBin.NodeCount, r.chdDisp, r.chdSlots, key)
	if !ok {
		return 0, false
	}
	if string(r.idBytesAt(ord)) != key {
		return 0, false
	}
	return ord, true
}

// StratumOf returns the Stratum stored for id (StratumUnknown if absent).
// If the index was written by a different stratum classifier version, it
// recomputes the stratum from the node so .ridx and JSONL views agree.
func (r *RidxReader) StratumOf(id ID) Stratum {
	var out Stratum
	if !r.guardRead(func() {
		ord, ok := r.lookupOrd(string(id))
		if !ok {
			return
		}
		if (r.hdrBin.Flags & ridxFlagStratumMask) == StratumClassifierVersion {
			out = Stratum(r.strata[ord])
			return
		}
		if n, exists := r.unpackNode(ord, true); exists {
			out = DefaultNodeStratum(n)
		} else {
			out = DefaultNodeStratum(Node{ID: id})
		}
	}) {
		return StratumUnknown
	}
	return out
}

func (r *RidxReader) internStr(idx uint32) string {
	if s, ok := r.strIntern[idx]; ok {
		return s
	}
	s := r.strAt(idx)
	if len(r.strIntern) < 1<<18 || len(s) > 64 {
		r.strIntern[idx] = s
	}
	return s
}

func (r *RidxReader) internEv(evOff, evLen uint32) []string {
	if evLen == ridxNilEvidence {
		return nil
	}
	if evLen == 0 {
		return []string{}
	}
	k := uint64(evOff)<<32 | uint64(evLen)
	if ev, ok := r.evIntern[k]; ok {
		return ev
	}
	ev := make([]string, evLen)
	for i := uint32(0); i < evLen; i++ {
		ev[i] = r.internStr(binary.LittleEndian.Uint32(r.evBytes[uint64(evOff+i)*4:]))
	}
	if len(r.evIntern) < 1<<16 {
		r.evIntern[k] = ev
	}
	return ev
}

func (r *RidxReader) buildCaches() {
	r.strIntern = make(map[uint32]string)
	r.evIntern = make(map[uint64][]string)
	r.buildNodeMetaCache()
	r.buildEdgeMetaAndIDCache()
}

func (r *RidxReader) buildNodeMetaCache() {
	if r.nmCount == 0 {
		return
	}
	if r.nmCount > ridxMaxMetaCacheCount {
		for mIdx := uint32(0); mIdx < r.nmCount; mIdx++ {
			off := uint64(mIdx) * ridxNodeMetaSize
			for _, field := range [5]uint64{8, 12, 16, 20, 24} {
				r.internStr(binary.LittleEndian.Uint32(r.nodeMetas[off+field:]))
			}
			r.internEv(binary.LittleEndian.Uint32(r.nodeMetas[off+28:]), binary.LittleEndian.Uint32(r.nodeMetas[off+32:]))
		}
		return
	}
	cache := make([]Node, r.nmCount)
	for mIdx := uint32(0); mIdx < r.nmCount; mIdx++ {
		off := uint64(mIdx) * ridxNodeMetaSize
		cache[mIdx] = Node{
			Kind:   r.internStr(binary.LittleEndian.Uint32(r.nodeMetas[off+8:])),
			Tier:   Tier(r.internStr(binary.LittleEndian.Uint32(r.nodeMetas[off+12:]))),
			Conf:   math.Float64frombits(binary.LittleEndian.Uint64(r.nodeMetas[off:])),
			Status: Status(r.internStr(binary.LittleEndian.Uint32(r.nodeMetas[off+16:]))),
			Rev:    RevCommit(r.commit),
			Prov: Prov{
				Extractor: r.internStr(binary.LittleEndian.Uint32(r.nodeMetas[off+20:])),
				Version:   r.internStr(binary.LittleEndian.Uint32(r.nodeMetas[off+24:])),
				Evidence:  r.internEv(binary.LittleEndian.Uint32(r.nodeMetas[off+28:]), binary.LittleEndian.Uint32(r.nodeMetas[off+32:])),
			},
		}
	}
	r.nodeMetaCache = cache
}

func (r *RidxReader) buildEdgeMetaAndIDCache() {
	if r.emCount > 0 && r.emCount <= ridxMaxMetaCacheCount {
		cache := make([]Edge, r.emCount)
		for mIdx := uint32(0); mIdx < r.emCount; mIdx++ {
			off := uint64(mIdx) * ridxEdgeMetaSize
			cache[mIdx] = Edge{
				Tier:   Tier(r.internStr(binary.LittleEndian.Uint32(r.edgeMetas[off+8:]))),
				Conf:   math.Float64frombits(binary.LittleEndian.Uint64(r.edgeMetas[off:])),
				Status: Status(r.internStr(binary.LittleEndian.Uint32(r.edgeMetas[off+12:]))),
				Rev:    RevCommit(r.commit),
				Prov: Prov{
					Extractor: r.internStr(binary.LittleEndian.Uint32(r.edgeMetas[off+16:])),
					Version:   r.internStr(binary.LittleEndian.Uint32(r.edgeMetas[off+20:])),
					Evidence:  r.internEv(binary.LittleEndian.Uint32(r.edgeMetas[off+24:]), binary.LittleEndian.Uint32(r.edgeMetas[off+28:])),
				},
			}
		}
		r.edgeMetaCache = cache
	} else if r.emCount > 0 {
		for mIdx := uint32(0); mIdx < r.emCount; mIdx++ {
			off := uint64(mIdx) * ridxEdgeMetaSize
			for _, field := range [4]uint64{8, 12, 16, 20} {
				r.internStr(binary.LittleEndian.Uint32(r.edgeMetas[off+field:]))
			}
			r.internEv(binary.LittleEndian.Uint32(r.edgeMetas[off+24:]), binary.LittleEndian.Uint32(r.edgeMetas[off+28:]))
		}
	}
	if n := r.hdrBin.NodeCount; n > 0 && n <= ridxMaxIDCacheCount {
		ids := make([]ID, n)
		for ord := uint32(0); ord < n; ord++ {
			ids[ord] = ID(string(r.idBytesAt(ord)))
		}
		r.idCache = ids
	}
	if r.apCount > 0 && r.apCount <= ridxMaxIDCacheCount {
		attrs := make([]ridxAttrKV, r.apCount)
		for i := uint32(0); i < r.apCount; i++ {
			off := uint64(i) * 8
			attrs[i] = ridxAttrKV{
				k: r.internStr(binary.LittleEndian.Uint32(r.attrPairs[off:])),
				v: r.internStr(binary.LittleEndian.Uint32(r.attrPairs[off+4:])),
			}
		}
		r.decodedAttrs = attrs
	} else if r.apCount > 0 {
		for i := uint32(0); i < r.apCount; i++ {
			off := uint64(i) * 8
			r.internStr(binary.LittleEndian.Uint32(r.attrPairs[off:]))
			r.internStr(binary.LittleEndian.Uint32(r.attrPairs[off+4:]))
		}
	}
}

// hasNodeMatching reports in O(1) whether id exists and is not dropped by drop.
func (r *RidxReader) hasNodeMatching(id ID, drop func(Node) bool) bool {
	var n Node
	var exists bool
	if !r.guardRead(func() {
		ord, found := r.lookupOrd(string(id))
		if !found {
			return
		}
		n, exists = r.unpackNode(ord, false)
	}) {
		return false
	}
	return exists && !drop(n)
}

func (r *RidxReader) unpackEvidence(evOff, evLen uint32) []string {
	if evLen == ridxNilEvidence {
		return nil
	}
	if ev, ok := r.evIntern[uint64(evOff)<<32|uint64(evLen)]; ok {
		return ev
	}
	out := make([]string, evLen)
	for i := uint32(0); i < evLen; i++ {
		out[i] = r.internedStrAt(binary.LittleEndian.Uint32(r.evBytes[(evOff+i)*4:]))
	}
	return out
}

func (r *RidxReader) unpackAttrs(lo, hi uint32) map[string]string {
	if hi <= lo {
		return nil
	}
	out := make(map[string]string, hi-lo)
	for i := lo; i < hi; i++ {
		if int(i) < len(r.decodedAttrs) {
			kv := r.decodedAttrs[i]
			out[kv.k] = kv.v
			continue
		}
		k := r.internedStrAt(binary.LittleEndian.Uint32(r.attrPairs[uint64(i)*8:]))
		v := r.internedStrAt(binary.LittleEndian.Uint32(r.attrPairs[uint64(i)*8+4:]))
		out[k] = v
	}
	return out
}

func (r *RidxReader) unpackNode(ord uint32, withAttrs bool) (Node, bool) {
	mIdx := binary.LittleEndian.Uint32(r.nodeMeta[ord*4:])
	if mIdx == ridxAbsentMeta {
		return Node{}, false
	}
	var n Node
	if int(mIdx) < len(r.nodeMetaCache) {
		n = r.nodeMetaCache[mIdx]
		n.ID = r.idAt(ord)
		if withAttrs && len(n.Prov.Evidence) > 0 {
			n.Prov.Evidence = slices.Clone(n.Prov.Evidence)
		}
	} else {
		off := uint64(mIdx) * ridxNodeMetaSize
		n = Node{
			ID:     r.idAt(ord),
			Kind:   r.internedStrAt(binary.LittleEndian.Uint32(r.nodeMetas[off+8:])),
			Tier:   Tier(r.internedStrAt(binary.LittleEndian.Uint32(r.nodeMetas[off+12:]))),
			Conf:   math.Float64frombits(binary.LittleEndian.Uint64(r.nodeMetas[off:])),
			Status: Status(r.internedStrAt(binary.LittleEndian.Uint32(r.nodeMetas[off+16:]))),
			Rev:    RevCommit(r.commit),
			Prov: Prov{
				Extractor: r.internedStrAt(binary.LittleEndian.Uint32(r.nodeMetas[off+20:])),
				Version:   r.internedStrAt(binary.LittleEndian.Uint32(r.nodeMetas[off+24:])),
				Evidence:  r.unpackEvidence(binary.LittleEndian.Uint32(r.nodeMetas[off+28:]), binary.LittleEndian.Uint32(r.nodeMetas[off+32:])),
			},
		}
	}
	if withAttrs {
		n.Attrs = r.unpackAttrs(binary.LittleEndian.Uint32(r.nodeAttr[ord*4:]), binary.LittleEndian.Uint32(r.nodeAttr[ord*4+4:]))
	}
	return n, true
}

func (r *RidxReader) unpackEdge(eOrd uint32) Edge {
	src := binary.LittleEndian.Uint32(r.edgeSrc[eOrd*4:])
	dst := binary.LittleEndian.Uint32(r.edgeDst[eOrd*4:])
	pIdx := r.edgePred[eOrd]
	mIdx := binary.LittleEndian.Uint32(r.edgeMeta[eOrd*4:])
	var e Edge
	if int(mIdx) < len(r.edgeMetaCache) {
		e = r.edgeMetaCache[mIdx]
		e.Src = r.idAt(src)
		e.Pred = r.preds[pIdx]
		e.Dst = r.idAt(dst)
		e.Attrs = r.unpackAttrs(binary.LittleEndian.Uint32(r.edgeAttr[eOrd*4:]), binary.LittleEndian.Uint32(r.edgeAttr[eOrd*4+4:]))
	} else {
		off := uint64(mIdx) * ridxEdgeMetaSize
		e = Edge{
			Src:    r.idAt(src),
			Pred:   r.preds[pIdx],
			Dst:    r.idAt(dst),
			Attrs:  r.unpackAttrs(binary.LittleEndian.Uint32(r.edgeAttr[eOrd*4:]), binary.LittleEndian.Uint32(r.edgeAttr[eOrd*4+4:])),
			Tier:   Tier(r.internedStrAt(binary.LittleEndian.Uint32(r.edgeMetas[off+8:]))),
			Conf:   math.Float64frombits(binary.LittleEndian.Uint64(r.edgeMetas[off:])),
			Status: Status(r.internedStrAt(binary.LittleEndian.Uint32(r.edgeMetas[off+12:]))),
			Rev:    RevCommit(r.commit),
			Prov: Prov{
				Extractor: r.internedStrAt(binary.LittleEndian.Uint32(r.edgeMetas[off+16:])),
				Version:   r.internedStrAt(binary.LittleEndian.Uint32(r.edgeMetas[off+20:])),
				Evidence:  r.unpackEvidence(binary.LittleEndian.Uint32(r.edgeMetas[off+24:]), binary.LittleEndian.Uint32(r.edgeMetas[off+28:])),
			},
		}
	}
	e.Certain = certain(e)
	return e
}
