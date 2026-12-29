package graph

import (
	"encoding/binary"
	"math"
	"strings"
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
	r.guardRead(func() {
		if ord, ok := r.lookupOrd(string(id)); ok {
			out = Stratum(r.strata[ord])
		}
	})
	return out
}

func (r *RidxReader) unpackEvidence(evOff, evLen uint32) []string {
	if evLen == ridxNilEvidence {
		return nil
	}
	out := make([]string, evLen)
	for i := uint32(0); i < evLen; i++ {
		out[i] = r.strAt(binary.LittleEndian.Uint32(r.evBytes[(evOff+i)*4:]))
	}
	return out
}

func (r *RidxReader) unpackAttrs(lo, hi uint32) map[string]string {
	if hi <= lo {
		return nil
	}
	out := make(map[string]string, hi-lo)
	for i := lo; i < hi; i++ {
		k := r.strAt(binary.LittleEndian.Uint32(r.attrPairs[i*8:]))
		v := r.strAt(binary.LittleEndian.Uint32(r.attrPairs[i*8+4:]))
		out[k] = v
	}
	return out
}

func (r *RidxReader) unpackNode(ord uint32, withAttrs bool) (Node, bool) {
	mIdx := binary.LittleEndian.Uint32(r.nodeMeta[ord*4:])
	if mIdx == ridxAbsentMeta {
		return Node{}, false
	}
	off := uint64(mIdx) * ridxNodeMetaSize
	n := Node{
		ID:     r.idAt(ord),
		Kind:   r.strAt(binary.LittleEndian.Uint32(r.nodeMetas[off+8:])),
		Tier:   Tier(r.strAt(binary.LittleEndian.Uint32(r.nodeMetas[off+12:]))),
		Conf:   math.Float64frombits(binary.LittleEndian.Uint64(r.nodeMetas[off:])),
		Status: Status(r.strAt(binary.LittleEndian.Uint32(r.nodeMetas[off+16:]))),
		Rev:    RevCommit(r.commit),
		Prov: Prov{
			Extractor: r.strAt(binary.LittleEndian.Uint32(r.nodeMetas[off+20:])),
			Version:   r.strAt(binary.LittleEndian.Uint32(r.nodeMetas[off+24:])),
			Evidence:  r.unpackEvidence(binary.LittleEndian.Uint32(r.nodeMetas[off+28:]), binary.LittleEndian.Uint32(r.nodeMetas[off+32:])),
		},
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
	off := uint64(mIdx) * ridxEdgeMetaSize
	e := Edge{
		Src:    r.idAt(src),
		Pred:   Pred(strings.Clone(string(r.preds[pIdx]))),
		Dst:    r.idAt(dst),
		Attrs:  r.unpackAttrs(binary.LittleEndian.Uint32(r.edgeAttr[eOrd*4:]), binary.LittleEndian.Uint32(r.edgeAttr[eOrd*4+4:])),
		Tier:   Tier(r.strAt(binary.LittleEndian.Uint32(r.edgeMetas[off+8:]))),
		Conf:   math.Float64frombits(binary.LittleEndian.Uint64(r.edgeMetas[off:])),
		Status: Status(r.strAt(binary.LittleEndian.Uint32(r.edgeMetas[off+12:]))),
		Rev:    RevCommit(r.commit),
		Prov: Prov{
			Extractor: r.strAt(binary.LittleEndian.Uint32(r.edgeMetas[off+16:])),
			Version:   r.strAt(binary.LittleEndian.Uint32(r.edgeMetas[off+20:])),
			Evidence:  r.unpackEvidence(binary.LittleEndian.Uint32(r.edgeMetas[off+24:]), binary.LittleEndian.Uint32(r.edgeMetas[off+28:])),
		},
	}
	e.Certain = certain(e)
	return e
}
