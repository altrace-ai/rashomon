package graph

import (
	"bytes"
	"encoding/binary"
	"math"
)

type ridxDecodedNodeMeta struct {
	kind     string
	tier     Tier
	conf     float64
	status   Status
	ext      string
	ver      string
	evidence []string
}

type ridxDecodedEdgeMeta struct {
	tier     Tier
	conf     float64
	status   Status
	ext      string
	ver      string
	evidence []string
}

type ridxAttrKV struct {
	k, v string
}

func (r *RidxReader) validateTables() error {
	n, e := r.hdrBin.NodeCount, r.hdrBin.EdgeCount
	if err := validateMonotonic(r.nodeAttr, n+1, r.apCount, false); err != nil {
		return err
	}
	if err := validateMonotonic(r.edgeAttr, e+1, r.apCount, false); err != nil {
		return err
	}
	if err := validateMonotonic(r.outHead, n+1, e, true); err != nil {
		return err
	}
	if err := validateMonotonic(r.inHead, n+1, e, true); err != nil {
		return err
	}
	if err := r.validateIDsAndNodes(n); err != nil {
		return err
	}
	if err := r.validateOutCSR(n, e); err != nil {
		return err
	}
	if err := r.validateInCSR(n, e); err != nil {
		return err
	}
	if err := r.validateAttrPairs(); err != nil {
		return err
	}
	if err := r.validateMetaBounds(); err != nil {
		return err
	}
	r.internMetas()
	return nil
}

func (r *RidxReader) validateIDsAndNodes(n uint32) error {
	for i := uint32(0); i < n; i++ {
		if r.idLen(i) > ridxMaxIDBytes {
			return errRidxCorrupt
		}
		if i > 0 && bytes.Compare(r.idBytesAt(i-1), r.idBytesAt(i)) >= 0 {
			return errRidxCorrupt
		}
		m := binary.LittleEndian.Uint32(r.nodeMeta[uint64(i)*4:])
		if m != ridxAbsentMeta && m >= r.nmCount {
			return errRidxCorrupt
		}
	}
	return nil
}

func (r *RidxReader) validateOutCSR(n, e uint32) error {
	maxEdgeIDBytes := max(uint64(1<<20), uint64(len(r.data))*16)
	var totalEdgeIDBytes uint64
	for u := uint32(0); u < n; u++ {
		lo := binary.LittleEndian.Uint32(r.outHead[uint64(u)*4:])
		hi := binary.LittleEndian.Uint32(r.outHead[uint64(u+1)*4:])
		var prevP uint8
		var prevDst uint32
		for eOrd := lo; eOrd < hi; eOrd++ {
			off := uint64(eOrd) * 4
			src := binary.LittleEndian.Uint32(r.edgeSrc[off:])
			dst := binary.LittleEndian.Uint32(r.edgeDst[off:])
			p := r.edgePred[eOrd]
			m := binary.LittleEndian.Uint32(r.edgeMeta[off:])
			if src != u || dst >= n || int(p) >= len(r.preds) || m >= r.emCount {
				return errRidxCorrupt
			}
			if eOrd > lo && (p < prevP || (p == prevP && dst <= prevDst)) {
				return errRidxCorrupt
			}
			prevP, prevDst = p, dst
			totalEdgeIDBytes += uint64(r.idLen(u)) + uint64(r.idLen(dst))
			if totalEdgeIDBytes > maxEdgeIDBytes {
				return errRidxCorrupt
			}
		}
	}
	return nil
}

func (r *RidxReader) validateInCSR(n, e uint32) error {
	seen := make([]uint64, (uint64(e)+63)/64)
	for v := uint32(0); v < n; v++ {
		lo := binary.LittleEndian.Uint32(r.inHead[uint64(v)*4:])
		hi := binary.LittleEndian.Uint32(r.inHead[uint64(v+1)*4:])
		var prevEOrd uint32
		for idx := lo; idx < hi; idx++ {
			eOrd := binary.LittleEndian.Uint32(r.inOrd[uint64(idx)*4:])
			if eOrd >= e || binary.LittleEndian.Uint32(r.edgeDst[uint64(eOrd)*4:]) != v {
				return errRidxCorrupt
			}
			if idx > lo && eOrd <= prevEOrd {
				return errRidxCorrupt
			}
			word, bit := eOrd/64, uint64(1)<<(eOrd%64)
			if seen[word]&bit != 0 {
				return errRidxCorrupt
			}
			seen[word] |= bit
			prevEOrd = eOrd
		}
	}
	return nil
}

func (r *RidxReader) validateAttrPairs() error {
	maxAttrBytes := max(uint64(128<<20), uint64(len(r.data))*32)
	var totalAttrBytes uint64
	for i := uint32(0); i < r.apCount; i++ {
		off := uint64(i) * 8
		k := binary.LittleEndian.Uint32(r.attrPairs[off:])
		v := binary.LittleEndian.Uint32(r.attrPairs[off+4:])
		if k >= r.strCount || v >= r.strCount {
			return errRidxCorrupt
		}
		totalAttrBytes += uint64(r.strLen(k)) + uint64(r.strLen(v))
		if totalAttrBytes > maxAttrBytes {
			return errRidxCorrupt
		}
	}
	return nil
}

func validateMonotonic(buf []byte, count, maxVal uint32, isHead bool) error {
	if count == 0 {
		return nil
	}
	prev := uint32(0)
	for i := uint32(0); i < count; i++ {
		v := binary.LittleEndian.Uint32(buf[uint64(i)*4:])
		if i == 0 && isHead && v != 0 {
			return errRidxCorrupt
		}
		if v < prev || v > maxVal {
			return errRidxCorrupt
		}
		prev = v
	}
	if isHead && prev != maxVal {
		return errRidxCorrupt
	}
	return nil
}

func (r *RidxReader) validateMetaBounds() error {
	for i := uint32(0); i < r.evCount; i++ {
		si := binary.LittleEndian.Uint32(r.evBytes[uint64(i)*4:])
		if si >= r.strCount || r.strLen(si) > ridxMaxMetaStr {
			return errRidxCorrupt
		}
	}
	seenEv := make(map[uint64]struct{})
	var totalEv uint64
	checkEv := func(evOff, evLen uint32) error {
		if evLen == ridxNilEvidence {
			return nil
		}
		if evLen > ridxMaxMetaEv || uint64(evOff)+uint64(evLen) > uint64(r.evCount) {
			return errRidxCorrupt
		}
		k := uint64(evOff)<<32 | uint64(evLen)
		if _, ok := seenEv[k]; !ok {
			seenEv[k] = struct{}{}
			totalEv += uint64(evLen)
			if totalEv > ridxMaxEvTotal {
				return errRidxCorrupt
			}
		}
		return nil
	}
	for i := uint32(0); i < r.nmCount; i++ {
		off := uint64(i) * ridxNodeMetaSize
		for _, field := range [5]uint64{8, 12, 16, 20, 24} {
			si := binary.LittleEndian.Uint32(r.nodeMetas[off+field:])
			if si >= r.strCount || r.strLen(si) > ridxMaxMetaStr {
				return errRidxCorrupt
			}
		}
		if err := checkEv(binary.LittleEndian.Uint32(r.nodeMetas[off+28:]), binary.LittleEndian.Uint32(r.nodeMetas[off+32:])); err != nil {
			return err
		}
	}
	for i := uint32(0); i < r.emCount; i++ {
		off := uint64(i) * ridxEdgeMetaSize
		for _, field := range [4]uint64{8, 12, 16, 20} {
			si := binary.LittleEndian.Uint32(r.edgeMetas[off+field:])
			if si >= r.strCount || r.strLen(si) > ridxMaxMetaStr {
				return errRidxCorrupt
			}
		}
		if err := checkEv(binary.LittleEndian.Uint32(r.edgeMetas[off+24:]), binary.LittleEndian.Uint32(r.edgeMetas[off+28:])); err != nil {
			return err
		}
	}
	return nil
}

func (r *RidxReader) internMetas() {
	strCache := make(map[uint32]string)
	internStr := func(idx uint32) string {
		if s, ok := strCache[idx]; ok {
			return s
		}
		s := r.strAt(idx)
		strCache[idx] = s
		return s
	}
	evCache := make(map[uint64][]string)
	internEv := func(evOff, evLen uint32) []string {
		if evLen == ridxNilEvidence {
			return nil
		}
		if evLen == 0 {
			return []string{}
		}
		k := uint64(evOff)<<32 | uint64(evLen)
		if ev, ok := evCache[k]; ok {
			return ev
		}
		ev := make([]string, evLen)
		for i := uint32(0); i < evLen; i++ {
			ev[i] = internStr(binary.LittleEndian.Uint32(r.evBytes[uint64(evOff+i)*4:]))
		}
		evCache[k] = ev
		return ev
	}
	r.decodedNodeMetas = make([]ridxDecodedNodeMeta, r.nmCount)
	for i := uint32(0); i < r.nmCount; i++ {
		off := uint64(i) * ridxNodeMetaSize
		r.decodedNodeMetas[i] = ridxDecodedNodeMeta{
			kind:     internStr(binary.LittleEndian.Uint32(r.nodeMetas[off+8:])),
			tier:     Tier(internStr(binary.LittleEndian.Uint32(r.nodeMetas[off+12:]))),
			conf:     math.Float64frombits(binary.LittleEndian.Uint64(r.nodeMetas[off:])),
			status:   Status(internStr(binary.LittleEndian.Uint32(r.nodeMetas[off+16:]))),
			ext:      internStr(binary.LittleEndian.Uint32(r.nodeMetas[off+20:])),
			ver:      internStr(binary.LittleEndian.Uint32(r.nodeMetas[off+24:])),
			evidence: internEv(binary.LittleEndian.Uint32(r.nodeMetas[off+28:]), binary.LittleEndian.Uint32(r.nodeMetas[off+32:])),
		}
	}
	r.decodedIDs = make([]ID, r.hdrBin.NodeCount)
	for i := uint32(0); i < r.hdrBin.NodeCount; i++ {
		r.decodedIDs[i] = ID(string(r.idBytesAt(i)))
	}
	r.decodedAttrs = make([]ridxAttrKV, r.apCount)
	for i := uint32(0); i < r.apCount; i++ {
		off := uint64(i) * 8
		r.decodedAttrs[i] = ridxAttrKV{
			k: internStr(binary.LittleEndian.Uint32(r.attrPairs[off:])),
			v: internStr(binary.LittleEndian.Uint32(r.attrPairs[off+4:])),
		}
	}
	r.decodedEdgeMetas = make([]ridxDecodedEdgeMeta, r.emCount)
	for i := uint32(0); i < r.emCount; i++ {
		off := uint64(i) * ridxEdgeMetaSize
		r.decodedEdgeMetas[i] = ridxDecodedEdgeMeta{
			tier:     Tier(internStr(binary.LittleEndian.Uint32(r.edgeMetas[off+8:]))),
			conf:     math.Float64frombits(binary.LittleEndian.Uint64(r.edgeMetas[off:])),
			status:   Status(internStr(binary.LittleEndian.Uint32(r.edgeMetas[off+12:]))),
			ext:      internStr(binary.LittleEndian.Uint32(r.edgeMetas[off+16:])),
			ver:      internStr(binary.LittleEndian.Uint32(r.edgeMetas[off+20:])),
			evidence: internEv(binary.LittleEndian.Uint32(r.edgeMetas[off+24:]), binary.LittleEndian.Uint32(r.edgeMetas[off+28:])),
		}
	}
}
