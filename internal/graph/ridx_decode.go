package graph

import (
	"encoding/binary"
)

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
func (r *RidxReader) StratumOf(id ID) Stratum {
	var out Stratum
	if !r.guardRead(func() {
		if ord, ok := r.lookupOrd(string(id)); ok {
			out = Stratum(r.strata[ord])
		}
	}) {
		return StratumUnknown
	}
	return out
}

func (r *RidxReader) unpackAttrs(lo, hi uint32) map[string]string {
	if hi <= lo {
		return nil
	}
	out := make(map[string]string, hi-lo)
	for i := lo; i < hi; i++ {
		off := uint64(i) * 8
		k := r.strAt(binary.LittleEndian.Uint32(r.attrPairs[off:]))
		v := r.strAt(binary.LittleEndian.Uint32(r.attrPairs[off+4:]))
		out[k] = v
	}
	return out
}

func (r *RidxReader) unpackNode(ord uint32, withAttrs bool) (Node, bool) {
	attrOff := uint64(ord) * 4
	mIdx := binary.LittleEndian.Uint32(r.nodeMeta[attrOff:])
	if mIdx == ridxAbsentMeta {
		return Node{}, false
	}
	m := &r.decodedNodeMetas[mIdx]
	n := Node{
		ID:     r.idAt(ord),
		Kind:   m.kind,
		Tier:   m.tier,
		Conf:   m.conf,
		Status: m.status,
		Rev:    RevCommit(r.commit),
		Prov: Prov{
			Extractor: m.ext,
			Version:   m.ver,
			Evidence:  m.evidence,
		},
	}
	if withAttrs {
		n.Attrs = r.unpackAttrs(binary.LittleEndian.Uint32(r.nodeAttr[attrOff:]), binary.LittleEndian.Uint32(r.nodeAttr[attrOff+4:]))
	}
	return n, true
}

func (r *RidxReader) unpackEdge(eOrd uint32) Edge {
	off := uint64(eOrd) * 4
	src := binary.LittleEndian.Uint32(r.edgeSrc[off:])
	dst := binary.LittleEndian.Uint32(r.edgeDst[off:])
	pIdx := r.edgePred[eOrd]
	mIdx := binary.LittleEndian.Uint32(r.edgeMeta[off:])
	m := &r.decodedEdgeMetas[mIdx]
	e := Edge{
		Src:    r.idAt(src),
		Pred:   r.preds[pIdx],
		Dst:    r.idAt(dst),
		Attrs:  r.unpackAttrs(binary.LittleEndian.Uint32(r.edgeAttr[off:]), binary.LittleEndian.Uint32(r.edgeAttr[off+4:])),
		Tier:   m.tier,
		Conf:   m.conf,
		Status: m.status,
		Rev:    RevCommit(r.commit),
		Prov: Prov{
			Extractor: m.ext,
			Version:   m.ver,
			Evidence:  m.evidence,
		},
	}
	e.Certain = certain(e)
	return e
}
